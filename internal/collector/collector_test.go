package collector

import (
	"testing"
	"time"

	"metronome/internal/modules"
)

func demoRegistry(called *int) *modules.Registry {
	reg := modules.NewRegistry(map[string]bool{})
	reg.Register(&modules.Module{
		ID:   "demo",
		Name: "Demo",
		Actions: []modules.Action{{
			ID:         "discover",
			Background: true,
			Run: func(*modules.Context, map[string]any) (any, error) {
				*called++
				return map[string]string{"ok": "yes"}, nil
			},
		}},
	})
	return reg
}

func TestRunCachesSnapshot(t *testing.T) {
	called := 0
	reg := demoRegistry(&called)
	if len(reg.Collectors()) != 1 {
		t.Fatalf("collectors = %d", len(reg.Collectors()))
	}
	actionID, ok := reg.BackgroundAction("demo")
	if !ok || actionID != "discover" || !reg.IsBackgroundAction("demo", "discover") {
		t.Fatalf("background action = %q %v", actionID, ok)
	}

	c := New(reg, &modules.Context{}, time.Hour)
	c.run("demo", "discover")

	snap := c.Snapshot("demo")
	if snap.Data == nil || snap.UpdatedAt.IsZero() || snap.Running || snap.Error != "" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if called != 1 {
		t.Fatalf("called = %d", called)
	}
}

func TestRecordAndEmptySnapshot(t *testing.T) {
	c := New(modules.NewRegistry(map[string]bool{}), &modules.Context{}, time.Hour)
	if snap := c.Snapshot("missing"); snap.Data != nil || !snap.UpdatedAt.IsZero() {
		t.Fatalf("empty snapshot = %+v", snap)
	}
	c.Record("demo", "value")
	snap := c.Snapshot("demo")
	if snap.Data != "value" || snap.UpdatedAt.IsZero() {
		t.Fatalf("recorded snapshot = %+v", snap)
	}
	if c.Has("demo") {
		t.Fatal("demo has no background action")
	}
}
