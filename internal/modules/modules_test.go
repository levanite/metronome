package modules_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"metronome/internal/modules"
)

func TestListEmitsEmptySlicesNotNull(t *testing.T) {
	reg := modules.Build(map[string]bool{})
	list := reg.List()
	if len(list) == 0 {
		t.Fatal("no modules registered")
	}

	body, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(body)

	for _, bad := range []string{
		`"requires":null`,
		`"configSchema":null`,
		`"inputSchema":null`,
		`"missing":null`,
		`"actions":null`,
	} {
		if strings.Contains(encoded, bad) {
			t.Fatalf("found %s in module JSON: %s", bad, encoded)
		}
	}
}

func TestRunRejectsUnknownModule(t *testing.T) {
	reg := modules.Build(map[string]bool{})
	if _, err := reg.Run("does-not-exist", "check", &modules.Context{}, nil); err == nil {
		t.Fatal("expected error for unknown module")
	}
}

func TestReadOnlyActions(t *testing.T) {
	reg := modules.Build(map[string]bool{})
	if !reg.IsReadOnlyAction("wireguard", "provision-target") {
		t.Fatal("provision-target should be read-only")
	}
	if reg.IsReadOnlyAction("wireguard", "provision") {
		t.Fatal("provision must not be read-only")
	}
}

func TestMaintenanceGate(t *testing.T) {
	reg := modules.Build(map[string]bool{})
	reg.SetMaintenance(true)
	if !reg.Maintenance() {
		t.Fatal("maintenance flag not set")
	}
	if _, err := reg.Run("probe", "check", &modules.Context{}, nil); err == nil {
		t.Fatal("expected module run to be blocked in maintenance")
	}
	if err := reg.WaitIdle(time.Second); err != nil {
		t.Fatalf("idle wait: %v", err)
	}
	reg.SetMaintenance(false)
	if reg.Maintenance() {
		t.Fatal("maintenance flag not cleared")
	}
}

// The UI refreshes the definitive config after actions that are not read-only,
// so the flag must be part of the module list response.
func TestListExposesReadOnly(t *testing.T) {
	reg := modules.Build(map[string]bool{})
	seen := map[string]bool{}
	for _, m := range reg.List() {
		for _, a := range m.Actions {
			if m.ID == "wireguard" {
				seen[a.ID] = a.ReadOnly
			}
		}
	}
	if ro, ok := seen["provision-target"]; !ok || !ro {
		t.Fatalf("provision-target readOnly = %v (present=%v)", ro, ok)
	}
	if ro, ok := seen["provision"]; !ok || ro {
		t.Fatalf("provision readOnly = %v (present=%v)", ro, ok)
	}
}
