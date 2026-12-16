// Package operations tracks work that outlives one HTTP request. A run keeps
// going after the client disconnects, so a reload can ask the server for its
// real status instead of cancelling it.
package operations

import (
	"crypto/rand"
	"encoding/hex"
	"maps"
	"sync"
	"time"
)

type Status string

const (
	Running Status = "running"
	Done    Status = "done"
	Error   Status = "error"
)

// Progress is the latest status update from a running action.
type Progress struct {
	Message string `json:"message"`
	Done    int    `json:"done,omitempty"`
	Total   int    `json:"total,omitempty"`
}

// Step is one recorded progress update, newest last.
type Step struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
	Done    int       `json:"done,omitempty"`
	Total   int       `json:"total,omitempty"`
}

// Snapshot is the JSON-visible state of an operation.
type Snapshot struct {
	ID         string            `json:"id"`
	ModuleID   string            `json:"moduleId"`
	ActionID   string            `json:"actionId"`
	Target     map[string]string `json:"target,omitempty"`
	Status     Status            `json:"status"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Progress   Progress   `json:"progress"`
	Steps      []Step     `json:"steps"`
	Result     any        `json:"result,omitempty"`
	Error      string     `json:"error,omitempty"`
}

type operation struct {
	Snapshot
	result any
	err    error
	done   chan struct{}
}

func (o *operation) snapshot() Snapshot {
	s := o.Snapshot
	s.Steps = append([]Step(nil), o.Steps...)
	return s
}

// Manager keeps running operations and a bounded history of finished ones.
type Manager struct {
	mu    sync.Mutex
	ops   map[string]*operation
	order []string
	keep  int
}

func New() *Manager {
	return &Manager{ops: map[string]*operation{}, keep: 32}
}

// Start runs fn in the background and returns a handle for its state. fn is not
// tied to a request context, so disconnecting a client does not stop it.
func (m *Manager) Start(moduleID, actionID string, fn func(report func(Progress)) (any, error)) *Handle {
	return m.StartWithTarget(moduleID, actionID, nil, fn)
}

// StartWithTarget is Start with non-secret identifiers for the affected item,
// so the UI can place progress next to it.
func (m *Manager) StartWithTarget(moduleID, actionID string, target map[string]string, fn func(report func(Progress)) (any, error)) *Handle {
	o := &operation{
		Snapshot: Snapshot{
			ID:        newID(),
			ModuleID:  moduleID,
			ActionID:  actionID,
			Target:    maps.Clone(target),
			Status:    Running,
			StartedAt: time.Now().UTC(),
			Progress:  Progress{Message: "Starting"},
			Steps:     []Step{},
		},
		done: make(chan struct{}),
	}

	m.mu.Lock()
	m.ops[o.ID] = o
	m.order = append(m.order, o.ID)
	m.pruneLocked()
	m.mu.Unlock()

	report := func(p Progress) {
		if p.Message == "" {
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		o.Progress = p
		o.Steps = append(o.Steps, Step{
			At:      time.Now().UTC(),
			Message: p.Message,
			Done:    p.Done,
			Total:   p.Total,
		})
		if len(o.Steps) > 100 {
			o.Steps = o.Steps[len(o.Steps)-100:]
		}
	}

	go func() {
		result, err := fn(report)
		m.mu.Lock()
		finished := time.Now().UTC()
		o.FinishedAt = &finished
		o.result = result
		o.err = err
		if err != nil {
			o.Status = Error
			o.Error = err.Error()
			o.Progress = Progress{Message: "Failed"}
		} else {
			o.Status = Done
			o.Result = result
			o.Progress = Progress{Message: "Done"}
		}
		close(o.done)
		m.pruneLocked()
		m.mu.Unlock()
	}()

	return &Handle{m: m, id: o.ID}
}

// Get returns a snapshot of one operation.
func (m *Manager) Get(id string) (Snapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.ops[id]
	if !ok {
		return Snapshot{}, false
	}
	return o.snapshot(), true
}

// List returns running operations first, then finished ones, newest first.
func (m *Manager) List(runningOnly bool) []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Snapshot{}
	for i := len(m.order) - 1; i >= 0; i-- {
		o, ok := m.ops[m.order[i]]
		if !ok {
			continue
		}
		if runningOnly && o.Status != Running {
			continue
		}
		out = append(out, o.snapshot())
	}
	return out
}

// pruneLocked keeps every running operation and only the newest finished ones.
func (m *Manager) pruneLocked() {
	finished := 0
	for _, id := range m.order {
		if o, ok := m.ops[id]; ok && o.Status != Running {
			finished++
		}
	}
	drop := finished - m.keep
	if drop <= 0 {
		return
	}
	kept := m.order[:0]
	for _, id := range m.order {
		o, ok := m.ops[id]
		if drop > 0 && ok && o.Status != Running {
			delete(m.ops, id)
			drop--
			continue
		}
		kept = append(kept, id)
	}
	m.order = kept
}

// Handle points at one operation.
type Handle struct {
	m  *Manager
	id string
}

func (h *Handle) ID() string { return h.id }

func (h *Handle) Snapshot() Snapshot {
	s, _ := h.m.Get(h.id)
	return s
}

// Wait blocks until the operation finishes and returns its result.
func (h *Handle) Wait() (any, error) {
	h.m.mu.Lock()
	o, ok := h.m.ops[h.id]
	h.m.mu.Unlock()
	if !ok {
		return nil, errNotFound
	}
	<-o.done
	return o.result, o.err
}

var errNotFound = &notFoundError{}

type notFoundError struct{}

func (*notFoundError) Error() string { return "operation not found" }

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().UTC().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(b[:])
}
