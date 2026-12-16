package operations

import (
	"errors"
	"testing"
	"time"
)

func TestStartRunsAndReportsProgress(t *testing.T) {
	m := New()
	release := make(chan struct{})
	started := make(chan struct{})

	h := m.Start("demo", "run", func(report func(Progress)) (any, error) {
		report(Progress{Message: "step one", Done: 1, Total: 2})
		close(started)
		<-release
		report(Progress{Message: "step two", Done: 2, Total: 2})
		return "done", nil
	})

	<-started
	op, ok := m.Get(h.ID())
	if !ok || op.Status != Running {
		t.Fatalf("operation not running: %+v", op)
	}
	if op.Progress.Message != "step one" || op.Progress.Done != 1 || op.Progress.Total != 2 {
		t.Fatalf("unexpected progress: %+v", op.Progress)
	}

	close(release)
	result, err := h.Wait()
	if err != nil || result != "done" {
		t.Fatalf("Wait = %v, %v", result, err)
	}

	op, _ = m.Get(h.ID())
	if op.Status != Done || op.FinishedAt == nil {
		t.Fatalf("operation not done: %+v", op)
	}
	if len(op.Steps) != 2 || op.Steps[1].Message != "step two" {
		t.Fatalf("steps not recorded: %+v", op.Steps)
	}
}

func TestStartWithTargetKeepsMetadata(t *testing.T) {
	m := New()
	target := map[string]string{"deploymentId": "app"}
	h := m.StartWithTarget("stacks", "deploy", target, func(func(Progress)) (any, error) {
		return nil, nil
	})
	target["deploymentId"] = "changed"
	op, ok := m.Get(h.ID())
	if !ok || op.Target["deploymentId"] != "app" {
		t.Fatalf("target metadata = %+v, %v", op.Target, ok)
	}
}

func TestWaitReturnsActionErrorAndSnapshot(t *testing.T) {
	m := New()
	h := m.Start("demo", "fail", func(func(Progress)) (any, error) {
		return nil, errors.New("boom")
	})
	if _, err := h.Wait(); err == nil || err.Error() != "boom" {
		t.Fatalf("Wait error = %v", err)
	}
	op := h.Snapshot()
	if op.Status != Error || op.Error != "boom" || op.FinishedAt == nil {
		t.Fatalf("unexpected snapshot: %+v", op)
	}
}

func TestListKeepsRunningAndBoundedHistory(t *testing.T) {
	m := New()
	release := make(chan struct{})
	running := m.Start("demo", "long", func(func(Progress)) (any, error) {
		<-release
		return nil, nil
	})

	for i := 0; i < m.keep+5; i++ {
		h := m.Start("demo", "quick", func(func(Progress)) (any, error) {
			return i, nil
		})
		if _, err := h.Wait(); err != nil {
			t.Fatal(err)
		}
	}

	all := m.List(false)
	if len(all) != m.keep+1 {
		t.Fatalf("List len = %d, want %d", len(all), m.keep+1)
	}
	onlyRunning := m.List(true)
	if len(onlyRunning) != 1 || onlyRunning[0].ID != running.ID() {
		t.Fatalf("running filter = %+v", onlyRunning)
	}

	close(release)
	if _, err := running.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestGetOperationProfile(t *testing.T) {
	m := New()
	h := m.Start("demo", "wait", func(func(Progress)) (any, error) {
		time.Sleep(10 * time.Millisecond)
		return 42, nil
	})
	if _, err := h.Wait(); err != nil {
		t.Fatal(err)
	}
	op, ok := m.Get(h.ID())
	if !ok || op.Result != 42 {
		t.Fatalf("Get = %+v, %v", op, ok)
	}
}
