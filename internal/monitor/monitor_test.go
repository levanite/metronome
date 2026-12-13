package monitor_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"metronome/internal/monitor"
	"metronome/internal/store"
)

func TestRunChecksImmediatelyAndPeriodically(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "a", Address: "127.0.0.1", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	checks := make(chan string, 16)
	probe := func(_ context.Context, hostID string) error {
		checks <- hostID
		return nil
	}
	go monitor.Run(ctx, st, probe, 20*time.Millisecond, nil)

	select {
	case got := <-checks:
		if got != host.ID {
			t.Fatalf("checked %q, want %q", got, host.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("no immediate check")
	}

	select {
	case <-checks:
	case <-time.After(time.Second):
		t.Fatal("no periodic check")
	}

	cancel()
}

func TestSlowHostDoesNotBlockOthers(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	slow, err := st.CreateHost(store.Host{Name: "slow", Address: "127.0.0.1", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	fast, err := st.CreateHost(store.Host{Name: "fast", Address: "127.0.0.2", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	checked := make(chan string, 4)
	probe := func(_ context.Context, hostID string) error {
		if hostID == slow.ID {
			<-release
		}
		checked <- hostID
		return nil
	}
	go monitor.Run(ctx, st, probe, time.Hour, nil)

	select {
	case got := <-checked:
		if got != fast.ID {
			t.Fatalf("first checked %q, want fast host", got)
		}
	case <-time.After(time.Second):
		t.Fatal("slow host blocked the healthy one")
	}
	close(release)
}

func TestPausedSkipsChecks(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "a", Address: "127.0.0.1", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var paused atomic.Bool
	paused.Store(true)
	checks := make(chan string, 16)
	probe := func(_ context.Context, hostID string) error {
		checks <- hostID
		return nil
	}
	go monitor.Run(ctx, st, probe, 10*time.Millisecond, paused.Load)

	select {
	case <-checks:
		t.Fatal("checked while paused")
	case <-time.After(100 * time.Millisecond):
	}

	paused.Store(false)
	select {
	case got := <-checks:
		if got != host.ID {
			t.Fatalf("checked %q, want %q", got, host.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("did not resume after pause")
	}
}
