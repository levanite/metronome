// Package collector runs read-only discovery actions in the background and
// caches their latest result, so pages read a snapshot instead of scanning on
// demand.
package collector

import (
	"context"
	"sync"
	"time"

	"metronome/internal/modules"
)

// Entry is the cached snapshot for one module.
type Entry struct {
	Data      any
	UpdatedAt time.Time
	Error     string
	Running   bool
}

type Collector struct {
	reg      *modules.Registry
	ctx      *modules.Context
	interval time.Duration

	mu      sync.RWMutex
	entries map[string]*Entry
}

func New(reg *modules.Registry, ctx *modules.Context, interval time.Duration) *Collector {
	return &Collector{
		reg:      reg,
		ctx:      ctx,
		interval: interval,
		entries:  map[string]*Entry{},
	}
}

// Start runs every background action once immediately, then repeats on the
// interval until ctx is cancelled.
func (c *Collector) Start(ctx context.Context) {
	c.runAll()
	if c.interval <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(c.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				c.runAll()
			}
		}
	}()
}

func (c *Collector) runAll() {
	if c.reg.Maintenance() {
		return
	}
	for _, spec := range c.reg.Collectors() {
		go c.run(spec.ModuleID, spec.ActionID)
	}
}

// run executes one action, skipping if the same module is already running or
// maintenance mode is active.
func (c *Collector) run(moduleID, actionID string) {
	if c.reg.Maintenance() {
		return
	}
	c.mu.Lock()
	e := c.entryLocked(moduleID)
	if e.Running {
		c.mu.Unlock()
		return
	}
	e.Running = true
	c.mu.Unlock()

	data, err := c.reg.Run(moduleID, actionID, c.ctx, map[string]any{})

	c.mu.Lock()
	if err != nil {
		e.Error = err.Error()
	} else {
		e.Data = data
		e.Error = ""
		e.UpdatedAt = time.Now().UTC()
	}
	e.Running = false
	c.mu.Unlock()
}

func (c *Collector) entryLocked(id string) *Entry {
	e, ok := c.entries[id]
	if !ok {
		e = &Entry{}
		c.entries[id] = e
	}
	return e
}

// Snapshot returns a copy of the cached entry for a module.
func (c *Collector) Snapshot(moduleID string) Entry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if e, ok := c.entries[moduleID]; ok {
		return *e
	}
	return Entry{}
}

// Record stores a result produced by an on-demand run (e.g. the Re-scan
// button), keeping the cache warm.
func (c *Collector) Record(moduleID string, data any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entryLocked(moduleID)
	e.Data = data
	e.Error = ""
	e.UpdatedAt = time.Now().UTC()
}

// Refresh starts an asynchronous re-collection for a module, if it has a
// background action. Used after a mutating action so the cache catches up.
func (c *Collector) Refresh(moduleID string) {
	if c.reg.Maintenance() {
		return
	}
	if actionID, ok := c.reg.BackgroundAction(moduleID); ok {
		go c.run(moduleID, actionID)
	}
}

// RefreshAll re-runs every background collector. Used when leaving maintenance.
func (c *Collector) RefreshAll() {
	c.runAll()
}

func (c *Collector) IsBackgroundAction(moduleID, actionID string) bool {
	return c.reg.IsBackgroundAction(moduleID, actionID)
}

func (c *Collector) Has(moduleID string) bool {
	_, ok := c.reg.BackgroundAction(moduleID)
	return ok
}
