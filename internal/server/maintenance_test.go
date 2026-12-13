package server_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"metronome/internal/capabilities"
	"metronome/internal/modules"
	"metronome/internal/server"
	"metronome/internal/store"
)

func TestMaintenanceModeBlocksMutations(t *testing.T) {
	ts, _ := newTestServer(t, "")

	status, out := call(t, ts, http.MethodPut, "/api/maintenance", map[string]any{"active": true}, "")
	if status != http.StatusOK || out["active"] != true {
		t.Fatalf("enter maintenance: %d %v", status, out)
	}

	status, out = call(t, ts, http.MethodGet, "/api/health", nil, "")
	if status != http.StatusOK || out["maintenance"] != true {
		t.Fatalf("health maintenance flag: %d %v", status, out)
	}

	status, _ = call(t, ts, http.MethodPost, "/api/hosts", map[string]any{"name": "x"}, "")
	if status != http.StatusLocked {
		t.Fatalf("host mutation status = %d, want %d", status, http.StatusLocked)
	}

	status, _ = call(t, ts, http.MethodPost, "/api/modules/kernel/actions/apply", map[string]any{}, "")
	if status != http.StatusLocked {
		t.Fatalf("module action status = %d, want %d", status, http.StatusLocked)
	}

	status, doc := call(t, ts, http.MethodGet, "/api/config", nil, "")
	if status != http.StatusOK {
		t.Fatalf("get config status = %d", status)
	}
	status, _ = call(t, ts, http.MethodPut, "/api/config", doc, "")
	if status != http.StatusOK {
		t.Fatalf("put config in maintenance status = %d", status)
	}

	status, out = call(t, ts, http.MethodPut, "/api/maintenance", map[string]any{"active": false}, "")
	if status != http.StatusOK || out["active"] != false {
		t.Fatalf("leave maintenance: %d %v", status, out)
	}

	status, _ = call(t, ts, http.MethodPost, "/api/hosts", map[string]any{"name": "x"}, "")
	if status == http.StatusLocked {
		t.Fatal("host mutation still blocked after leaving maintenance")
	}
}

func TestPutConfigRequiresMaintenance(t *testing.T) {
	ts, _ := newTestServer(t, "")
	status, doc := call(t, ts, http.MethodGet, "/api/config", nil, "")
	if status != http.StatusOK {
		t.Fatalf("get config status = %d", status)
	}
	status, _ = call(t, ts, http.MethodPut, "/api/config", doc, "")
	if status != http.StatusLocked {
		t.Fatalf("put config status = %d, want %d", status, http.StatusLocked)
	}
}

func TestMaintenanceFlagSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	caps := capabilities.Detect()
	reg := modules.Build(caps)
	path := filepath.Join(dir, "maintenance.flag")

	first := server.New(server.Options{
		Store:           st,
		Registry:        reg,
		Caps:            caps,
		MaintenancePath: path,
		Version:         "test",
	})
	ts := httptest.NewServer(first)
	defer ts.Close()
	status, out := call(t, ts, http.MethodPut, "/api/maintenance", map[string]any{"active": true}, "")
	if status != http.StatusOK || out["active"] != true {
		t.Fatalf("enter maintenance: %d %v", status, out)
	}

	second := server.New(server.Options{
		Store:           st,
		Registry:        reg,
		Caps:            caps,
		MaintenancePath: path,
		Version:         "test",
	})
	if !second.MaintenanceActive() {
		t.Fatal("new server did not start in maintenance")
	}
}
