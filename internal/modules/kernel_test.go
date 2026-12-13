package modules

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"metronome/internal/store"
)

func TestRenderKernelEntries(t *testing.T) {
	out := renderKernelEntries(map[string]string{
		"net.ipv4.ip_forward": "1",
		"vm.swappiness":       "10",
	})
	if !strings.Contains(out, "net.ipv4.ip_forward = 1") || !strings.Contains(out, "vm.swappiness = 10") {
		t.Fatalf("missing entries:\n%s", out)
	}
	if !strings.Contains(out, "# Managed by Metronome") {
		t.Fatalf("missing header:\n%s", out)
	}
	if strings.Contains(out, "# vm.swappiness") {
		t.Fatalf("entries should be active, not comments:\n%s", out)
	}
	// Sorted deterministically.
	if strings.Index(out, "net.ipv4.ip_forward") > strings.Index(out, "vm.swappiness") {
		t.Fatalf("entries not sorted:\n%s", out)
	}
}

func TestParseKernelEntries(t *testing.T) {
	content := "# Managed by Metronome\n\nnet.ipv4.ip_forward = 1\nvm.swappiness = 10\n"
	entries := parseKernelEntries(content)
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Key != "net.ipv4.ip_forward" || entries[0].Value != "1" {
		t.Fatalf("first = %+v", entries[0])
	}
	if entries[1].Key != "vm.swappiness" || entries[1].Value != "10" {
		t.Fatalf("second = %+v", entries[1])
	}
}

func TestParseKernelOutput(t *testing.T) {
	raw := `@@FILE
# Managed by Metronome
net.ipv4.ip_forward = 1

@@GROUPFILE
# Managed by Metronome
vm.swappiness = 10
@@VALUES
@@KV net.ipv4.ip_forward=1
@@MISSING kernel.not_a_real_key
@@END
`
	values, missing, hostContent, groupContent := parseKernelOutput(raw)
	if values["net.ipv4.ip_forward"] != "1" {
		t.Fatalf("values = %v", values)
	}
	if len(missing) != 1 || missing[0] != "kernel.not_a_real_key" {
		t.Fatalf("missing = %v", missing)
	}
	if !strings.Contains(hostContent, "net.ipv4.ip_forward = 1") {
		t.Fatalf("hostContent = %q", hostContent)
	}
	if !strings.Contains(groupContent, "vm.swappiness = 10") || strings.Contains(groupContent, "ip_forward") {
		t.Fatalf("groupContent = %q", groupContent)
	}
}

func TestEntriesFromMapSorted(t *testing.T) {
	entries := entriesFromMap(map[string]string{"vm.swappiness": "10", "net.ipv4.ip_forward": "1"})
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Key != "net.ipv4.ip_forward" || entries[1].Key != "vm.swappiness" {
		t.Fatalf("entries not sorted: %+v", entries)
	}
}

func TestParseSysctlValues(t *testing.T) {
	values, err := parseSysctlValues(map[string]any{
		"net.ipv4.ip_forward": "1",
		"vm.swappiness":       float64(10),
		"empty":               "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if values["net.ipv4.ip_forward"] != "1" || values["vm.swappiness"] != "10" {
		t.Fatalf("values = %v", values)
	}
	if _, ok := values["empty"]; ok {
		t.Fatalf("empty value should be dropped: %v", values)
	}
	if _, err := parseSysctlValues(map[string]any{"bad key": "1"}); err == nil {
		t.Fatal("expected invalid key to be rejected")
	}
}

func TestValidateSysctl(t *testing.T) {
	for _, key := range []string{"net.ipv4.ip_forward", "vm.swappiness", "net/ipv4/ip_forward", "custom.thing"} {
		if err := validateSysctl(key, "1"); err != nil {
			t.Fatalf("valid key %q rejected: %v", key, err)
		}
	}
	for _, key := range []string{"bad key", "bad\nkey", ""} {
		if err := validateSysctl(key, "1"); err == nil {
			t.Fatalf("expected rejection for key %q", key)
		}
	}
	if err := validateSysctl("vm.swappiness", "1\n2"); err == nil {
		t.Fatal("expected rejection for newline value")
	}
}

func TestCatalogIncludesForwarding(t *testing.T) {
	found := false
	for _, p := range kernelCatalog {
		if p.Key == "net.ipv4.ip_forward" {
			found = true
			if p.Desc == "" {
				t.Fatal("net.ipv4.ip_forward has no description")
			}
		}
	}
	if !found {
		t.Fatal("catalog missing net.ipv4.ip_forward")
	}
}

func TestKernelGroupsPersistence(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}

	// Keep an unrelated module's config while writing kernel groups.
	cfg := st.ModuleConfig()
	cfg["other"] = json.RawMessage(`{"keep":true}`)
	if err := st.SetModuleConfig(cfg); err != nil {
		t.Fatal(err)
	}

	if err := saveKernelGroups(st, map[string]map[string]string{
		"edge": {"vm.swappiness": "10"},
	}); err != nil {
		t.Fatal(err)
	}
	got := loadKernelGroups(st)
	if got["edge"]["vm.swappiness"] != "10" {
		t.Fatalf("groups = %v", got)
	}
	if string(st.ModuleConfig()["other"]) != `{"keep":true}` {
		t.Fatalf("unrelated module config was clobbered")
	}

	// A host in a group with no defaults still appears in the group list.
	if _, err := st.CreateHost(store.Host{
		Name: "db1", Address: "10.0.0.9", Port: 22, Username: "root", GroupName: "db",
	}); err != nil {
		t.Fatal(err)
	}
	groups := buildKernelGroups(st)
	byName := map[string]KernelGroup{}
	for _, g := range groups {
		byName[g.Name] = g
	}
	if g, ok := byName["db"]; !ok || g.HostCount != 1 || len(g.Entries) != 0 {
		t.Fatalf("db group = %+v (ok=%v)", g, ok)
	}
	if g, ok := byName["edge"]; !ok || g.HostCount != 0 || len(g.Entries) != 1 {
		t.Fatalf("edge group = %+v (ok=%v)", g, ok)
	}
}

func TestKernelHostConfigPersistence(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.ModuleConfig()
	cfg["other"] = json.RawMessage(`{"keep":true}`)
	if err := st.SetModuleConfig(cfg); err != nil {
		t.Fatal(err)
	}

	if err := saveKernelGroups(st, map[string]map[string]string{
		"edge": {"vm.swappiness": "10"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveKernelHostValues(st, "host-1", map[string]string{
		"net.ipv4.ip_forward": "1",
	}); err != nil {
		t.Fatal(err)
	}

	kc := loadKernelConfig(st)
	if kc.Groups["edge"]["vm.swappiness"] != "10" {
		t.Fatalf("groups = %v", kc.Groups)
	}
	if kc.Hosts["host-1"]["net.ipv4.ip_forward"] != "1" {
		t.Fatalf("hosts = %v", kc.Hosts)
	}
	// The definitive config reads the raw module value, so both maps must be present.
	raw := string(st.ModuleConfig()["kernel"])
	if !strings.Contains(raw, `"hosts":{"host-1"`) || !strings.Contains(raw, `"groups":{"edge"`) {
		t.Fatalf("kernel config = %s", raw)
	}

	// Saving groups again must not drop host values.
	if err := saveKernelGroups(st, map[string]map[string]string{
		"db": {"vm.swappiness": "60"},
	}); err != nil {
		t.Fatal(err)
	}
	if loadKernelConfig(st).Hosts["host-1"]["net.ipv4.ip_forward"] != "1" {
		t.Fatalf("host values were dropped by a group save: %v", loadKernelConfig(st).Hosts)
	}

	// Clearing a host's values removes its config entry.
	if err := saveKernelHostValues(st, "host-1", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadKernelConfig(st).Hosts["host-1"]; ok {
		t.Fatalf("empty host values should be removed: %v", loadKernelConfig(st).Hosts)
	}
	if string(st.ModuleConfig()["other"]) != `{"keep":true}` {
		t.Fatalf("unrelated module config was clobbered")
	}
}
