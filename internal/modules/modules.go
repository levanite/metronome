package modules

import (
	"encoding/json"
	"errors"
	"sync"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/store"
	"metronome/internal/vault"
)

type Field struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Label    string `json:"label"`
	Required bool   `json:"required"`
	Default  any    `json:"default,omitempty"`
}

// Progress is an optional status update from a long-running action. Actions
// that report progress keep the UI useful without changing their result.
type Progress struct {
	Message string
	Done    int
	Total   int
}

// Context is handed to module actions. Modules only see what they need.
type Context struct {
	Store *store.Store
	Vault *vault.Vault
	// Report is nil for background collectors and on-demand sync requests. The
	// server sets it for actions tracked as an operation.
	Report func(Progress)
}

func (c *Context) report(message string, done, total int) {
	if c != nil && c.Report != nil {
		c.Report(Progress{Message: message, Done: done, Total: total})
	}
}

type Action struct {
	ID          string
	Name        string
	Description string
	InputSchema []Field
	// Background marks a read-only discovery action that a background collector
	// runs periodically and caches, so pages can read a snapshot instead of
	// scanning on load.
	Background bool
	// ReadOnly marks an on-demand action that does not change state. The server
	// skips the post-action snapshot refresh for these.
	ReadOnly bool
	Run      func(ctx *Context, input map[string]any) (any, error)
}

type Module struct {
	ID             string
	Name           string
	Description    string
	Category       string
	Requires       []string
	ConfigSchema   []Field
	ValidateConfig func(hosts []store.Host, raw json.RawMessage) error
	// HiddenConfigFiles reports whether a declarative file is edited through
	// this module's own UI, so the raw config editor omits it.
	HiddenConfigFiles func(path string) bool
	// RemapHostIDs rewrites host-id keys in imported module config. Entries for
	// ids absent from the map are dropped so a restore cannot point at hosts that
	// were not imported.
	RemapHostIDs func(raw json.RawMessage, ids map[string]string) (json.RawMessage, error)
	Actions      []Action
}

type ActionInfo struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	InputSchema []Field `json:"inputSchema"`
	ReadOnly    bool    `json:"readOnly"`
}

type Info struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	Category     string       `json:"category"`
	Requires     []string     `json:"requires"`
	Available    bool         `json:"available"`
	Missing      []string     `json:"missing"`
	ConfigSchema []Field      `json:"configSchema"`
	Actions      []ActionInfo `json:"actions"`
}

type Registry struct {
	order []*Module
	byID  map[string]*Module
	caps  map[string]bool

	mu          sync.Mutex
	active      int
	maintenance bool
}

func NewRegistry(caps map[string]bool) *Registry {
	return &Registry{byID: map[string]*Module{}, caps: caps}
}

// HostIDs returns the set of known host IDs.
func HostIDs(st *store.Store) map[string]bool {
	return hostIDSet(st.ListHosts())
}

func hostIDSet(hosts []store.Host) map[string]bool {
	ids := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		ids[h.ID] = true
	}
	return ids
}

// HostNames maps host ids to their display names.
func HostNames(st *store.Store) map[string]string {
	names := map[string]string{}
	for _, h := range st.ListHosts() {
		names[h.ID] = h.Name
	}
	return names
}

func (r *Registry) Register(m *Module) {
	r.order = append(r.order, m)
	r.byID[m.ID] = m
}

func (r *Registry) Get(id string) (*Module, bool) {
	m, ok := r.byID[id]
	return m, ok
}

// HiddenConfigFile reports whether a module edits the declarative file through
// its own UI, so the raw config editor should omit it.
func (r *Registry) HiddenConfigFile(path string) bool {
	if r == nil {
		return false
	}
	for _, m := range r.order {
		if m.HiddenConfigFiles != nil && m.HiddenConfigFiles(path) {
			return true
		}
	}
	return false
}

// Check validates an action without running it, so a request can fail before
// it starts a background operation.
func (r *Registry) Check(moduleID, actionID string) error {
	r.mu.Lock()
	maintenance := r.maintenance
	r.mu.Unlock()
	if maintenance {
		return apperr.New(423, "maintenance mode")
	}
	mod, _, err := r.lookup(moduleID, actionID)
	if err != nil {
		return err
	}
	for _, req := range mod.Requires {
		if !r.caps[req] {
			return apperr.New(409, "module unavailable; missing: %s", req)
		}
	}
	return nil
}

func (r *Registry) lookup(moduleID, actionID string) (*Module, *Action, error) {
	mod, ok := r.byID[moduleID]
	if !ok {
		return nil, nil, apperr.New(404, "module not found")
	}
	for i := range mod.Actions {
		if mod.Actions[i].ID == actionID {
			return mod, &mod.Actions[i], nil
		}
	}
	return nil, nil, apperr.New(404, "action not found")
}

// Run executes a module action, enforcing capability gating and maintenance
// mode. Active runs are counted so entering maintenance can wait for them.
func (r *Registry) Run(moduleID, actionID string, ctx *Context, input map[string]any) (any, error) {
	r.mu.Lock()
	if r.maintenance {
		r.mu.Unlock()
		return nil, apperr.New(423, "maintenance mode")
	}
	r.active++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.active--
		r.mu.Unlock()
	}()

	mod, action, err := r.lookup(moduleID, actionID)
	if err != nil {
		return nil, err
	}
	for _, req := range mod.Requires {
		if !r.caps[req] {
			return nil, apperr.New(409, "module unavailable; missing: %s", req)
		}
	}
	return action.Run(ctx, input)
}

// SetMaintenance blocks or allows new module runs. Runs already in progress are
// allowed to finish.
func (r *Registry) SetMaintenance(active bool) {
	r.mu.Lock()
	r.maintenance = active
	r.mu.Unlock()
}

// Maintenance reports whether module runs are blocked.
func (r *Registry) Maintenance() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.maintenance
}

// WaitIdle waits up to timeout for active module runs to finish.
func (r *Registry) WaitIdle(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		r.mu.Lock()
		n := r.active
		r.mu.Unlock()
		if n == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("module actions still running")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// CollectorSpec identifies a background discovery action.
type CollectorSpec struct {
	ModuleID string
	ActionID string
}

// Collectors returns the registered background discovery actions in order.
func (r *Registry) Collectors() []CollectorSpec {
	out := []CollectorSpec{}
	for _, m := range r.order {
		for _, a := range m.Actions {
			if a.Background {
				out = append(out, CollectorSpec{ModuleID: m.ID, ActionID: a.ID})
			}
		}
	}
	return out
}

// BackgroundAction returns the background discovery action for a module.
func (r *Registry) BackgroundAction(moduleID string) (string, bool) {
	if m, ok := r.byID[moduleID]; ok {
		for _, a := range m.Actions {
			if a.Background {
				return a.ID, true
			}
		}
	}
	return "", false
}

// IsBackgroundAction reports whether a specific action is a background one.
func (r *Registry) IsBackgroundAction(moduleID, actionID string) bool {
	if m, ok := r.byID[moduleID]; ok {
		for _, a := range m.Actions {
			if a.ID == actionID {
				return a.Background
			}
		}
	}
	return false
}

// IsReadOnlyAction reports whether a specific action leaves the store and hosts
// unchanged.
func (r *Registry) IsReadOnlyAction(moduleID, actionID string) bool {
	if m, ok := r.byID[moduleID]; ok {
		for _, a := range m.Actions {
			if a.ID == actionID {
				return a.ReadOnly
			}
		}
	}
	return false
}

func (r *Registry) List() []Info {
	out := make([]Info, 0, len(r.order))
	for _, m := range r.order {
		// Coerce nil slices to empty so JSON emits [] rather than null; the UI
		// treats these as arrays.
		requires := m.Requires
		if requires == nil {
			requires = []string{}
		}
		configSchema := m.ConfigSchema
		if configSchema == nil {
			configSchema = []Field{}
		}

		missing := []string{}
		for _, req := range requires {
			if !r.caps[req] {
				missing = append(missing, req)
			}
		}

		actions := make([]ActionInfo, 0, len(m.Actions))
		for _, a := range m.Actions {
			inputSchema := a.InputSchema
			if inputSchema == nil {
				inputSchema = []Field{}
			}
			actions = append(actions, ActionInfo{
				ID:          a.ID,
				Name:        a.Name,
				Description: a.Description,
				InputSchema: inputSchema,
				ReadOnly:    a.ReadOnly,
			})
		}

		out = append(out, Info{
			ID:           m.ID,
			Name:         m.Name,
			Description:  m.Description,
			Category:     m.Category,
			Requires:     requires,
			Available:    len(missing) == 0,
			Missing:      missing,
			ConfigSchema: configSchema,
			Actions:      actions,
		})
	}
	return out
}

// Build registers the built-in modules.
func Build(caps map[string]bool) *Registry {
	r := NewRegistry(caps)
	r.Register(Probe())
	r.Register(WireGuard())
	r.Register(Disks())
	r.Register(Kernel())
	r.Register(Stacks())
	r.Register(Borg())
	return r
}
