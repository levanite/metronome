package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"metronome/internal/apperr"
	"metronome/internal/capabilities"
	"metronome/internal/modules"
	"metronome/internal/operations"
	"metronome/internal/store"
)

// maxConfigDepth keeps module config shallow enough for the config editor's
// JSON.stringify and for predictable validation.
const maxConfigDepth = 64

func jsonDepth(raw []byte) int {
	depth, max := 0, 0
	inString, escaped := false, false
	for _, c := range raw {
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{', '[':
			depth++
			if depth > max {
				max = depth
			}
		case '}', ']':
			if depth > 0 {
				depth--
			}
		}
	}
	return max
}

func (s *Server) health(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{
		"status":      "ok",
		"name":        "metronome",
		"version":     s.opts.Version,
		"maintenance": s.MaintenanceActive(),
	}, nil
}

func (s *Server) capabilities(*http.Request) (int, any, error) {
	tools := make(map[string]bool, len(capabilities.Tools))
	for _, tool := range capabilities.Tools {
		tools[tool] = s.opts.Caps[tool]
	}
	return http.StatusOK, map[string]any{"tools": tools}, nil
}

func (s *Server) audit(r *http.Request) (int, any, error) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	return http.StatusOK, map[string]any{"entries": s.opts.Store.ListAudit(limit)}, nil
}

// --- modules -------------------------------------------------------------

func (s *Server) listModules(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"modules": s.opts.Registry.List()}, nil
}

// getConfig returns the composed declarative config: hosts, public key metadata,
// module config, schemaVersion, and revision. Secrets and runtime state live
// elsewhere.
func (s *Server) getConfig(*http.Request) (int, any, error) {
	return http.StatusOK, s.opts.Store.Document(), nil
}

type configHostInput struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthMethod string   `json:"authMethod"`
	KeyID      string   `json:"keyId"`
	GroupName  string   `json:"groupName"`
	Tags       []string `json:"tags"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
}

type configKeyInput struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	PublicKey string `json:"publicKey"`
	Comment   string `json:"comment"`
	CreatedAt string `json:"createdAt"`
}

type configFileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type configFilesInput struct {
	Revision int               `json:"revision"`
	Files    []configFileInput `json:"files"`
}

// putConfig replaces the declarative config. It is only accepted in maintenance
// mode; the body is the composed document (see Store.Document), not the split
// files.
func (s *Server) putConfig(r *http.Request) (int, any, error) {
	if !s.MaintenanceActive() {
		return 0, nil, apperr.New(423, "enter maintenance mode to edit the config")
	}
	body, err := readConfigBody(r)
	if err != nil {
		return 0, nil, err
	}
	return s.applyConfig(body)
}

func readConfigBody(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		return nil, apperr.New(400, "cannot read config body")
	}
	if len(body) == 0 {
		return nil, apperr.New(400, "config body is required")
	}
	if len(body) > 1<<20 {
		return nil, apperr.New(413, "config body is too large (max 1 MiB)")
	}
	return body, nil
}

// getConfigFiles returns the editable declarative files (hosts.json, keys.json,
// modules/*.json) and the current revision.
func (s *Server) getConfigFiles(*http.Request) (int, any, error) {
	revision, files := s.opts.Store.ConfigFiles()
	paths := slices.Sorted(maps.Keys(files))
	out := make([]configFileInput, 0, len(paths))
	for _, p := range paths {
		if s.opts.Registry.HiddenConfigFile(p) {
			continue
		}
		out = append(out, configFileInput{Path: p, Content: string(files[p])})
	}
	return http.StatusOK, map[string]any{
		"schemaVersion": store.StateVersion,
		"revision":      revision,
		"files":         out,
	}, nil
}

// putConfigFiles replaces the editable files. It composes them into one document
// and applies it atomically, so per-file editing cannot half-save the config.
func (s *Server) putConfigFiles(r *http.Request) (int, any, error) {
	if !s.MaintenanceActive() {
		return 0, nil, apperr.New(423, "enter maintenance mode to edit the config")
	}
	body, err := readConfigBody(r)
	if err != nil {
		return 0, nil, err
	}
	var in configFilesInput
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return 0, nil, apperr.New(400, "invalid JSON body: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return 0, nil, apperr.New(400, "invalid JSON body: trailing data")
	}
	if in.Files == nil {
		return 0, nil, apperr.New(400, `"files" is required`)
	}

	var hosts []configHostInput
	var keys []configKeyInput
	config := map[string]json.RawMessage{}
	attachments := map[string]string{}
	seen := map[string]bool{}
	sawHosts, sawKeys := false, false
	for _, f := range in.Files {
		rel := strings.TrimSpace(f.Path)
		if rel == "" {
			return 0, nil, apperr.New(400, "file path is required")
		}
		if seen[rel] {
			return 0, nil, apperr.New(400, "duplicate file %q", rel)
		}
		seen[rel] = true
		content := []byte(f.Content)
		if store.ValidAttachmentPath(rel) {
			attachments[rel] = f.Content
			continue
		}
		if !json.Valid(content) {
			return 0, nil, apperr.New(400, "file %q is not valid JSON", rel)
		}
		switch {
		case rel == "hosts.json":
			if err := json.Unmarshal(content, &hosts); err != nil {
				return 0, nil, apperr.New(400, "hosts.json must be a JSON array of hosts")
			}
			sawHosts = true
		case rel == "keys.json":
			if err := json.Unmarshal(content, &keys); err != nil {
				return 0, nil, apperr.New(400, "keys.json must be a JSON array of keys")
			}
			sawKeys = true
		case strings.HasPrefix(rel, "modules/") && strings.HasSuffix(rel, ".json"):
			name := strings.TrimSuffix(strings.TrimPrefix(rel, "modules/"), ".json")
			if !store.ValidModuleName(name) {
				return 0, nil, apperr.New(400, "module file %q has an invalid name", rel)
			}
			config[name] = json.RawMessage(content)
		default:
			return 0, nil, apperr.New(400, "unknown config file %q", rel)
		}
	}
	// Files a module edits elsewhere are hidden from this editor, so they are not
	// submitted. Keep the stored copy instead of dropping it.
	for rel, content := range s.opts.Store.AttachmentFiles() {
		if _, ok := attachments[rel]; ok || !s.opts.Registry.HiddenConfigFile(rel) {
			continue
		}
		attachments[rel] = content
	}
	if !sawHosts || !sawKeys {
		return 0, nil, apperr.New(400, "files must include hosts.json and keys.json")
	}

	doc := struct {
		SchemaVersion int                        `json:"schemaVersion"`
		Revision      int                        `json:"revision"`
		Hosts         []configHostInput          `json:"hosts"`
		Keys          []configKeyInput           `json:"keys"`
		Config        map[string]json.RawMessage `json:"config"`
		Attachments   map[string]string          `json:"attachments"`
	}{store.StateVersion, in.Revision, hosts, keys, config, attachments}
	composed, err := json.Marshal(doc)
	if err != nil {
		return 0, nil, apperr.New(400, "cannot build config: %v", err)
	}
	if _, _, err := s.applyConfig(composed); err != nil {
		return 0, nil, err
	}
	return s.getConfigFiles(r)
}

// applyConfig validates a composed document and replaces the declarative state.
func (s *Server) applyConfig(body []byte) (int, any, error) {
	var rawDoc map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawDoc); err != nil {
		return 0, nil, apperr.New(400, "invalid JSON body")
	}
	for _, field := range []string{"schemaVersion", "hosts", "keys", "config"} {
		raw, ok := rawDoc[field]
		if !ok {
			return 0, nil, apperr.New(400, "config must include %q; PUT replaces the whole document", field)
		}
		if string(bytes.TrimSpace(raw)) == "null" {
			return 0, nil, apperr.New(400, "%q cannot be null; use [] or {}", field)
		}
	}

	var doc struct {
		SchemaVersion int                        `json:"schemaVersion"`
		Revision      int                        `json:"revision"`
		Hosts         []configHostInput          `json:"hosts"`
		Keys          []configKeyInput           `json:"keys"`
		Config        map[string]json.RawMessage `json:"config"`
		Attachments   map[string]string          `json:"attachments"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return 0, nil, apperr.New(400, "invalid JSON body: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return 0, nil, apperr.New(400, "invalid JSON body: trailing data")
	}
	if doc.SchemaVersion != store.StateVersion {
		return 0, nil, apperr.New(400, "schemaVersion must be %d", store.StateVersion)
	}

	hostIDs := make(map[string]bool, len(doc.Hosts))
	hostNames := make(map[string]bool, len(doc.Hosts))
	hosts := make([]store.Host, 0, len(doc.Hosts))
	for _, h := range doc.Hosts {
		name := strings.TrimSpace(h.Name)
		if !hostNameRe.MatchString(name) {
			return 0, nil, apperr.New(400, "host %q: invalid name", name)
		}
		lowerName := strings.ToLower(name)
		if hostNames[lowerName] {
			return 0, nil, apperr.New(400, "host %q: duplicate name", name)
		}
		hostNames[lowerName] = true
		address := strings.TrimSpace(h.Address)
		if !validHostAddress(address) {
			return 0, nil, apperr.New(400, "host %q: invalid address", name)
		}
		username := strings.TrimSpace(h.Username)
		if !validSSHUser(username) {
			return 0, nil, apperr.New(400, "host %q: invalid username", name)
		}
		if h.Port < 0 || h.Port > 65535 {
			return 0, nil, apperr.New(400, "host %q: port must be 0-65535", name)
		}
		if h.AuthMethod != "" && h.AuthMethod != "key" && h.AuthMethod != "password" {
			return 0, nil, apperr.New(400, "host %q: authMethod must be 'key' or 'password'", name)
		}
		if len(h.GroupName) > 64 {
			return 0, nil, apperr.New(400, "host %q: groupName must be at most 64 characters", name)
		}
		if len(h.Tags) > 1000 {
			return 0, nil, apperr.New(400, "host %q: too many tags", name)
		}
		for _, tag := range h.Tags {
			if len(tag) > 256 {
				return 0, nil, apperr.New(400, "host %q: tag is too long", name)
			}
		}
		if id := strings.TrimSpace(h.ID); id != "" {
			if !hostIDRe.MatchString(id) {
				return 0, nil, apperr.New(400, "host %q: invalid id", name)
			}
			if hostIDs[id] {
				return 0, nil, apperr.New(400, "host %q: duplicate id", name)
			}
			hostIDs[id] = true
			hosts = append(hosts, store.Host{ID: id, Name: name, GroupName: strings.TrimSpace(h.GroupName)})
		}
	}

	keyIDs := make(map[string]bool, len(doc.Keys))
	keyNames := make(map[string]bool, len(doc.Keys))
	for _, k := range doc.Keys {
		name := strings.TrimSpace(k.Name)
		if !validKeyName(name) {
			return 0, nil, apperr.New(400, "key %q: name must be 1-100 printable characters", name)
		}
		lowerName := strings.ToLower(name)
		if keyNames[lowerName] {
			return 0, nil, apperr.New(400, "key %q: duplicate name", name)
		}
		keyNames[lowerName] = true
		if !validKeyType(k.Type) {
			return 0, nil, apperr.New(400, "key %q: invalid type", name)
		}
		if strings.TrimSpace(k.PublicKey) == "" {
			return 0, nil, apperr.New(400, "key %q: publicKey is required", name)
		}
		if len(k.Comment) > 1024 {
			return 0, nil, apperr.New(400, "key %q: comment is too long", name)
		}
		if id := strings.TrimSpace(k.ID); id != "" {
			if keyIDs[id] {
				return 0, nil, apperr.New(400, "key %q: duplicate id", name)
			}
			keyIDs[id] = true
		}
		if existing, ok := s.opts.Store.GetKey(k.ID); ok && k.PublicKey != existing.PublicKey {
			return 0, nil, apperr.New(400, "key %q: publicKey is managed by rotation", name)
		}
	}

	total := 0
	for name, raw := range doc.Config {
		if !json.Valid(raw) {
			return 0, nil, apperr.New(400, "config %q is not valid JSON", name)
		}
		if jsonDepth(raw) > maxConfigDepth {
			return 0, nil, apperr.New(400, "config %q is nested too deeply", name)
		}
		if m, ok := s.opts.Registry.Get(name); ok && m.ValidateConfig != nil {
			if err := m.ValidateConfig(hosts, raw); err != nil {
				return 0, nil, err
			}
		}
		total += len(name) + len(raw)
	}
	if total > 256*1024 {
		return 0, nil, apperr.New(400, "config too large")
	}
	for path, content := range doc.Attachments {
		if strings.HasSuffix(path, "/compose.yaml") && len(content) > modules.StackComposeMax {
			return 0, nil, apperr.New(400, "%s is too large (max %d KB)", path, modules.StackComposeMax/1024)
		}
		if strings.HasSuffix(path, ".env") && len(content) > modules.StackEnvMax {
			return 0, nil, apperr.New(400, "%s is too large (max %d KB)", path, modules.StackEnvMax/1024)
		}
	}

	updated, err := s.opts.Store.ApplyDocument(body)
	if err != nil {
		if errors.Is(err, store.ErrRevision) {
			return 0, nil, apperr.New(409, "config changed since it was loaded; reload and retry")
		}
		return 0, nil, apperr.New(400, "%v", err)
	}
	modules.PruneEnvSecrets(s.opts.Store)
	modules.PruneBorgSecrets(s.opts.Store)

	_ = s.opts.Store.Audit("config.update", "maintenance", "", "system")
	return http.StatusOK, updated, nil
}

// moduleState returns the background collector's cached snapshot for a module.
func (s *Server) moduleState(r *http.Request) (int, any, error) {
	id := r.PathValue("moduleId")
	if _, ok := s.opts.Registry.Get(id); !ok {
		return 0, nil, apperr.New(404, "module not found")
	}
	resp := map[string]any{
		"moduleId":  id,
		"data":      nil,
		"updatedAt": nil,
		"running":   false,
		"error":     "",
	}
	if s.opts.Collector != nil {
		e := s.opts.Collector.Snapshot(id)
		resp["data"] = e.Data
		resp["running"] = e.Running
		resp["error"] = e.Error
		if !e.UpdatedAt.IsZero() {
			resp["updatedAt"] = e.UpdatedAt
		}
	}
	return http.StatusOK, resp, nil
}

// listOperations returns running work and a short finished history. The client
// uses it to reattach after a reload instead of assuming a local state.
func (s *Server) listOperations(r *http.Request) (int, any, error) {
	runningOnly := r.URL.Query().Get("running") == "1"
	return http.StatusOK, map[string]any{"operations": s.ops.List(runningOnly)}, nil
}

func (s *Server) getOperation(r *http.Request) (int, any, error) {
	op, ok := s.ops.Get(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "operation not found")
	}
	return http.StatusOK, map[string]any{"operation": op}, nil
}

func (s *Server) runAction(r *http.Request) (int, any, error) {
	moduleID := r.PathValue("moduleId")
	actionID := r.PathValue("actionId")

	var input map[string]any
	if err := decodeJSON(r, &input); err != nil {
		return 0, nil, err
	}

	// async=1 starts the action as a server-owned operation and returns at once.
	// The run is not tied to the request, so closing the tab does not stop it.
	if r.URL.Query().Get("async") == "1" {
		if err := s.opts.Registry.Check(moduleID, actionID); err != nil {
			return 0, nil, err
		}
		ctx := &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}
		handle := s.ops.Start(moduleID, actionID, func(report func(operations.Progress)) (any, error) {
			ctx.Report = func(p modules.Progress) {
				report(operations.Progress{Message: p.Message, Done: p.Done, Total: p.Total})
			}
			result, err := s.opts.Registry.Run(moduleID, actionID, ctx, input)
			if err != nil {
				return nil, err
			}
			s.afterAction(moduleID, actionID, result)
			return result, nil
		})
		return http.StatusAccepted, map[string]any{"operation": handle.Snapshot()}, nil
	}

	result, err := s.opts.Registry.Run(moduleID, actionID, &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}, input)
	if err != nil {
		return 0, nil, err
	}
	s.afterAction(moduleID, actionID, result)
	return http.StatusOK, map[string]any{"result": result}, nil
}

// afterAction keeps the cache and audit log consistent with a finished run,
// whether it was started synchronously or as a background operation.
func (s *Server) afterAction(moduleID, actionID string, result any) {
	if s.opts.Collector != nil {
		if s.opts.Collector.IsBackgroundAction(moduleID, actionID) {
			s.opts.Collector.Record(moduleID, result)
		} else if s.opts.Collector.Has(moduleID) && !s.opts.Registry.IsReadOnlyAction(moduleID, actionID) {
			// A mutating action (e.g. apply) invalidates cached discovery; refresh
			// it in the background. Read-only checks do not.
			s.opts.Collector.Refresh(moduleID)
		}
	}
	_ = s.opts.Store.Audit("module.action", moduleID+"/"+actionID, "", "system")
}
