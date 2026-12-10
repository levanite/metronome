package modules

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"homelab/internal/store"
)

func TestProbeTimeoutFromConfig(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}

	if got := probeTimeout(st); got != probeDefaultTimeout {
		t.Fatalf("default timeout = %v", got)
	}

	set := func(v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		cfg := st.ModuleConfig()
		cfg["probe"] = raw
		if err := st.SetModuleConfig(cfg); err != nil {
			t.Fatal(err)
		}
	}

	set(probeConfig{TimeoutMs: 750})
	if got := probeTimeout(st); got != 750*time.Millisecond {
		t.Fatalf("configured timeout = %v", got)
	}

	set(probeConfig{TimeoutMs: -1})
	if got := probeTimeout(st); got != probeDefaultTimeout {
		t.Fatalf("invalid timeout = %v, want default", got)
	}

	set(probeConfig{TimeoutMs: 120000})
	if got := probeTimeout(st); got != probeMaxTimeout {
		t.Fatalf("clamped timeout = %v, want %v", got, probeMaxTimeout)
	}

	cfg := st.ModuleConfig()
	cfg["probe"] = json.RawMessage(`{"timeoutMs":"fast"}`)
	if err := st.SetModuleConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got := probeTimeout(st); got != probeDefaultTimeout {
		t.Fatalf("malformed config timeout = %v, want default", got)
	}
}
