package modules_test

import (
	"encoding/json"
	"strings"
	"testing"

	"homelab/internal/modules"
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
