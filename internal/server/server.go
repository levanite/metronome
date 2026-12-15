package server

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"

	"metronome/internal/actions"
	"metronome/internal/apperr"
	"metronome/internal/backup"
	"metronome/internal/collector"
	"metronome/internal/configdoc"
	"metronome/internal/fleet"
	"metronome/internal/modules"
	"metronome/internal/operations"
	"metronome/internal/stacks"
	"metronome/internal/store"
	"metronome/internal/vault"
	"metronome/web"
)

type Options struct {
	Store           *store.Store
	Vault           *vault.Vault
	Registry        *modules.Registry
	Collector       *collector.Collector
	Caps            map[string]bool
	Token           string
	Passphrase      string
	MaintenancePath string
	Version         string
}

type Server struct {
	opts          Options
	mux           *http.ServeMux
	maintenance   atomic.Bool
	maintenanceMu sync.Mutex
	stacksOnce    sync.Once
	stacksSvc     *stacks.Ops
	hostLocks     keyedLocks
	ops           *operations.Manager
}

// keyedLocks serializes work per host (rotation, provisioning, etc.) without
// blocking unrelated hosts.
type keyedLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (l *keyedLocks) lock(key string) func() {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[string]*sync.Mutex{}
	}
	mu := l.locks[key]
	if mu == nil {
		mu = &sync.Mutex{}
		l.locks[key] = mu
	}
	l.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func New(opts Options) *Server {
	s := &Server{opts: opts, mux: http.NewServeMux(), ops: operations.New()}
	if readMaintenanceFlag(opts.MaintenancePath) {
		s.maintenance.Store(true)
		if opts.Registry != nil {
			opts.Registry.SetMaintenance(true)
		}
		log.Printf("maintenance mode is active; probes, collectors, and module actions are paused")
	}
	s.routes()
	return s
}

// backup returns the export/import service over the server's instance state.
func (s *Server) backup() *backup.Ops {
	return &backup.Ops{
		Store:      s.opts.Store,
		Vault:      s.opts.Vault,
		Registry:   s.opts.Registry,
		Passphrase: s.opts.Passphrase,
		Token:      s.opts.Token,
		Version:    s.opts.Version,
	}
}

// actions returns the module action runner over the server's shared state.
func (s *Server) actions() *actions.Runner {
	return &actions.Runner{
		Store:     s.opts.Store,
		Vault:     s.opts.Vault,
		Registry:  s.opts.Registry,
		Collector: s.opts.Collector,
		Ops:       s.ops,
	}
}

// configDoc returns the config document service over the server's store and registry.
func (s *Server) configDoc() *configdoc.Ops {
	return &configdoc.Ops{Store: s.opts.Store, Registry: s.opts.Registry}
}

// fleet returns the host/key service over the server's store, vault, and modules.
func (s *Server) fleet() *fleet.Ops {
	return &fleet.Ops{Store: s.opts.Store, Vault: s.opts.Vault, Registry: s.opts.Registry}
}

// stacks returns the shared stacks service so its mutex serializes mutations.
func (s *Server) stacks() *stacks.Ops {
	s.stacksOnce.Do(func() {
		s.stacksSvc = stacks.New(s.opts.Store, s.opts.Vault)
	})
	return s.stacksSvc
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handle(s.health))
	s.mux.HandleFunc("GET /api/capabilities", s.handle(s.capabilities))
	s.mux.HandleFunc("GET /api/audit", s.handle(s.audit))

	s.mux.HandleFunc("GET /api/hosts", s.handle(s.listHosts))
	s.mux.HandleFunc("POST /api/hosts", s.handle(s.createHost))
	s.mux.HandleFunc("GET /api/hosts/{id}", s.handle(s.getHost))
	s.mux.HandleFunc("PATCH /api/hosts/{id}", s.handle(s.patchHost))
	s.mux.HandleFunc("DELETE /api/hosts/{id}", s.handle(s.deleteHost))
	s.mux.HandleFunc("POST /api/hosts/{id}/check", s.handle(s.checkHost))
	s.mux.HandleFunc("POST /api/hosts/{id}/test-login", s.handle(s.testLogin))
	s.mux.HandleFunc("PUT /api/hosts/{id}/credentials", s.handle(s.setCredentials))
	s.mux.HandleFunc("POST /api/hosts/{id}/rotate-key", s.handle(s.rotateKey))

	s.mux.HandleFunc("GET /api/keys", s.handle(s.listKeys))
	s.mux.HandleFunc("POST /api/keys", s.handle(s.createKey))
	s.mux.HandleFunc("PATCH /api/keys/{id}", s.handle(s.updateKey))
	s.mux.HandleFunc("DELETE /api/keys/{id}", s.handle(s.deleteKey))

	s.mux.HandleFunc("GET /api/modules", s.handle(s.listModules))
	s.mux.HandleFunc("GET /api/stacks", s.handle(s.listStacks))
	s.mux.HandleFunc("POST /api/stacks/templates", s.handle(s.createTemplate))
	s.mux.HandleFunc("PUT /api/stacks/templates/{id}", s.handle(s.updateTemplate))
	s.mux.HandleFunc("DELETE /api/stacks/templates/{id}", s.handle(s.deleteTemplate))
	s.mux.HandleFunc("POST /api/stacks/envs", s.handle(s.createEnv))
	s.mux.HandleFunc("GET /api/stacks/envs/{name}", s.handle(s.getEnv))
	s.mux.HandleFunc("PUT /api/stacks/envs/{name}", s.handle(s.updateEnv))
	s.mux.HandleFunc("DELETE /api/stacks/envs/{name}", s.handle(s.deleteEnv))
	s.mux.HandleFunc("POST /api/stacks/deployments", s.handle(s.createDeployment))
	s.mux.HandleFunc("PUT /api/stacks/deployments/{id}", s.handle(s.updateDeployment))
	s.mux.HandleFunc("DELETE /api/stacks/deployments/{id}", s.handle(s.deleteDeployment))
	s.mux.HandleFunc("POST /api/stacks/resources/networks", s.handle(s.createNetwork))
	s.mux.HandleFunc("POST /api/stacks/resources/networks/delete", s.handle(s.deleteNetwork))
	s.mux.HandleFunc("POST /api/stacks/resources/volumes", s.handle(s.createVolume))
	s.mux.HandleFunc("POST /api/stacks/resources/volumes/delete", s.handle(s.deleteVolume))
	s.mux.HandleFunc("POST /api/stacks/resources/images/delete", s.handle(s.deleteImage))
	s.mux.HandleFunc("POST /api/stacks/resources/images/prune", s.handle(s.pruneImages))
	s.mux.HandleFunc("POST /api/stacks/resources/containers/action", s.handle(s.containerAction))
	s.mux.HandleFunc("GET /api/stacks/resources/containers/logs", s.handle(s.containerLogs))
	s.mux.HandleFunc("GET /api/config", s.handle(s.getConfig))
	s.mux.HandleFunc("PUT /api/config", s.handle(s.putConfig))
	s.mux.HandleFunc("GET /api/config/files", s.handle(s.getConfigFiles))
	s.mux.HandleFunc("PUT /api/config/files", s.handle(s.putConfigFiles))
	s.mux.HandleFunc("GET /api/maintenance", s.handle(s.getMaintenance))
	s.mux.HandleFunc("PUT /api/maintenance", s.handle(s.setMaintenance))
	s.mux.HandleFunc("POST /api/export", s.handleRaw(s.exportArchive))
	s.mux.HandleFunc("POST /api/import", s.handle(s.importArchive))
	s.mux.HandleFunc("GET /api/modules/{moduleId}/state", s.handle(s.moduleState))
	s.mux.HandleFunc("GET /api/operations", s.handle(s.listOperations))
	s.mux.HandleFunc("GET /api/operations/{id}", s.handle(s.getOperation))
	s.mux.HandleFunc("POST /api/modules/{moduleId}/actions/{actionId}", s.handle(s.runAction))
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)

	if strings.HasPrefix(r.URL.Path, "/api/") {
		if s.opts.Token != "" && r.URL.Path != "/api/health" && !authorized(r, s.opts.Token) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if s.MaintenanceActive() && !maintenanceAllowed(r) {
			writeJSON(w, http.StatusLocked, map[string]string{"error": "maintenance mode"})
			return
		}
		s.mux.ServeHTTP(w, r)
		return
	}

	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		s.serveStatic(w, r)
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
}

type apiFn func(r *http.Request) (int, any, error)

func (s *Server) handle(fn apiFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status, body, err := fn(r)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		if status == 0 {
			status = http.StatusOK
		}
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, status, body)
	}
}

// rawResponse is a non-JSON API result, used for file downloads.
type rawResponse struct {
	Status      int
	ContentType string
	Filename    string
	Body        []byte
}

type rawFn func(r *http.Request) (*rawResponse, error)

func (s *Server) handleRaw(fn rawFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := fn(r)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		if resp == nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
			return
		}
		status := resp.Status
		if status == 0 {
			status = http.StatusOK
		}
		if resp.ContentType != "" {
			w.Header().Set("content-type", resp.ContentType)
		}
		if resp.Filename != "" {
			w.Header().Set("content-disposition", `attachment; filename="`+resp.Filename+`"`)
		}
		w.Header().Set("cache-control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(resp.Body)
	}
}

func writeAPIError(w http.ResponseWriter, err error) {
	var ae *apperr.Error
	switch {
	case errors.As(err, &ae):
		writeJSON(w, ae.Code, map[string]any{"error": ae.Msg})
	case errors.Is(err, store.ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]any{"error": "already exists"})
	default:
		log.Printf("error: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("content-type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		return apperr.New(400, "cannot read request body")
	}
	if len(data) > 1<<20 {
		return apperr.New(413, "request body is too large (max 1 MiB)")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return apperr.New(400, "JSON body is required")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apperr.New(400, "invalid JSON body")
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return apperr.New(400, "invalid JSON body")
	}
	return nil
}

func authorized(r *http.Request, token string) bool {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	provided := strings.TrimPrefix(header, prefix)
	return subtle.ConstantTimeCompare([]byte(provided), []byte(token)) == 1
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}

	data, err := fs.ReadFile(web.FS, name)
	if err != nil {
		data, err = fs.ReadFile(web.FS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}

	w.Header().Set("content-type", contentType(name))
	w.Header().Set("cache-control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

func contentType(name string) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	default:
		return "application/octet-stream"
	}
}

const csp = "default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; base-uri 'none'; frame-ancestors 'none'"

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("x-content-type-options", "nosniff")
	w.Header().Set("x-frame-options", "DENY")
	w.Header().Set("referrer-policy", "no-referrer")
	w.Header().Set("content-security-policy", csp)
}
