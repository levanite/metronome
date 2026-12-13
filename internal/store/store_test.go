package store_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"metronome/internal/store"
)

func TestPersistAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetVaultSalt("00112233445566778899aabbccddeeff"); err != nil {
		t.Fatal(err)
	}
	h, err := st.CreateHost(store.Host{Name: "a", Address: "1.2.3.4", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if h.Port != 22 || h.Status != "unknown" {
		t.Fatalf("unexpected defaults: %+v", h)
	}
	key, err := st.CreateKey(store.KeyRecord{
		Name: "k1", Type: "ed25519", PublicKey: "pub", PrivateKeyEnc: "v1:key",
	})
	if err != nil {
		t.Fatal(err)
	}
	ssh, sudo := "v1:ssh", "v1:sudo"
	if _, err := st.SetCredentials(h.ID, &ssh, &sudo); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordStatus(h.ID, "up", 12, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetModuleConfig(map[string]json.RawMessage{"wireguard": []byte(`{"x":1}`)}); err != nil {
		t.Fatal(err)
	}

	stateJSON := readFile(t, path)
	if !strings.Contains(stateJSON, fmt.Sprintf(`"schemaVersion": %d`, store.StateVersion)) {
		t.Fatalf("state missing schemaVersion:\n%s", stateJSON)
	}
	for _, unwanted := range []string{"privateKeyEnc", "credentials", `"status"`, `"salt"`, `"hosts"`} {
		if strings.Contains(stateJSON, unwanted) {
			t.Fatalf("state.json contains %q:\n%s", unwanted, stateJSON)
		}
	}
	if hostsJSON := readFile(t, filepath.Join(dir, "hosts.json")); !strings.Contains(hostsJSON, `"name": "a"`) {
		t.Fatalf("hosts.json missing host:\n%s", hostsJSON)
	}
	if keysJSON := readFile(t, filepath.Join(dir, "keys.json")); !strings.Contains(keysJSON, `"name": "k1"`) || strings.Contains(keysJSON, "privateKeyEnc") {
		t.Fatalf("keys.json wrong contents:\n%s", keysJSON)
	}
	if modJSON := readFile(t, filepath.Join(dir, "modules", "wireguard.json")); !strings.Contains(modJSON, `"x": 1`) {
		t.Fatalf("modules/wireguard.json missing config:\n%s", modJSON)
	}
	vaultJSON := readFile(t, filepath.Join(dir, "vault.json"))
	for _, want := range []string{"00112233445566778899aabbccddeeff", "v1:key", "v1:ssh"} {
		if !strings.Contains(vaultJSON, want) {
			t.Fatalf("vault.json missing %q:\n%s", want, vaultJSON)
		}
	}
	runtimeJSON := readFile(t, filepath.Join(dir, "runtime.json"))
	for _, want := range []string{`"status": "up"`, `"latencyMs": 12`} {
		if !strings.Contains(runtimeJSON, want) {
			t.Fatalf("runtime.json missing %q:\n%s", want, runtimeJSON)
		}
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.VaultSalt() != "00112233445566778899aabbccddeeff" {
		t.Fatal("salt not persisted")
	}
	got, ok := reopened.GetHost(h.ID)
	if !ok || got.Name != "a" {
		t.Fatal("host not persisted")
	}
	if got.Status != "up" || got.LatencyMs == nil || *got.LatencyMs != 12 || got.CheckedAt == "" {
		t.Fatalf("runtime not merged: %+v", got)
	}
	if !got.HasSSHPassword || !got.HasSudoPassword {
		t.Fatalf("credential flags not derived: %+v", got)
	}
	rec, ok := reopened.GetKey(key.ID)
	if !ok || rec.PrivateKeyEnc != "v1:key" {
		t.Fatalf("key ciphertext not restored: %+v", rec)
	}
	if cfg := reopened.ModuleConfig(); string(cfg["wireguard"]) == "" {
		t.Fatalf("module config not restored: %+v", cfg)
	}
	if _, err := reopened.CreateHost(store.Host{Name: "A", Address: "x", Username: "y"}); err == nil {
		t.Fatal("expected duplicate-name conflict")
	}
}

func TestOpenRejectsLegacyState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"hosts":[],"keys":[],"meta":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(path); err == nil || !strings.Contains(err.Error(), "schemaVersion") {
		t.Fatalf("legacy state error = %v", err)
	}
}

func TestOpenMigratesMonolithicState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	old := `{
	  "schemaVersion": 2,
	  "revision": 7,
	  "hosts": [{"id":"h1","name":"a","address":"1.2.3.4","port":22,"username":"root","authMethod":"key","tags":[],"createdAt":"t","updatedAt":"t"}],
	  "keys": [{"id":"k1","name":"k","type":"ed25519","publicKey":"pub","createdAt":"t"}],
	  "config": {"wireguard": {"x": 1}}
	}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vault.json"), []byte(`{"version":1,"keys":{"k1":"v1:key"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, ok := st.GetHost("h1"); !ok {
		t.Fatal("host not migrated")
	}
	if cfg := st.ModuleConfig(); string(cfg["wireguard"]) == "" {
		t.Fatal("module config not migrated")
	}
	if body := readFile(t, filepath.Join(dir, "hosts.json")); !strings.Contains(body, "h1") {
		t.Fatalf("hosts.json not written:\n%s", body)
	}
	if body := readFile(t, filepath.Join(dir, "modules", "wireguard.json")); !strings.Contains(body, `"x": 1`) {
		t.Fatalf("module file not written:\n%s", body)
	}
	var manifest struct {
		SchemaVersion int `json:"schemaVersion"`
		Revision      int `json:"revision"`
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.SchemaVersion != store.StateVersion || manifest.Revision != 7 {
		t.Fatalf("manifest = %+v", manifest)
	}
}

func TestRecoverSplitJournal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	txn := map[string]any{"files": map[string]json.RawMessage{
		"state.json": json.RawMessage(`{"schemaVersion":3,"revision":4}`),
		"hosts.json": json.RawMessage(`[{"id":"h1","name":"a","address":"1.2.3.4","port":22,"username":"root","authMethod":"key","tags":[],"createdAt":"t","updatedAt":"t"}]`),
		"keys.json":  json.RawMessage(`[]`),
	}}
	raw, err := json.Marshal(txn)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.txn.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, ok := st.GetHost("h1"); !ok {
		t.Fatal("journaled state was not replayed")
	}
	if _, err := os.Stat(filepath.Join(dir, "state.txn.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal not removed: %v", err)
	}
}

func TestRecoverLegacyV2Journal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	txn := map[string]any{
		"state": json.RawMessage(`{"schemaVersion":2,"revision":2,"hosts":[{"id":"h1","name":"a","address":"1.2.3.4","port":22,"username":"root","authMethod":"key","tags":[],"createdAt":"t","updatedAt":"t"}],"keys":[],"config":{}}`),
		"vault": json.RawMessage(`{"version":1}`),
	}
	raw, err := json.Marshal(txn)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.txn.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, ok := st.GetHost("h1"); !ok {
		t.Fatal("legacy journal was not replayed and migrated")
	}
	if _, err := os.Stat(filepath.Join(dir, "hosts.json")); err != nil {
		t.Fatalf("migration did not write hosts.json: %v", err)
	}
}

func TestModuleFileRemovedWhenConfigDropped(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetModuleConfig(map[string]json.RawMessage{"wireguard": []byte(`{"x":1}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "modules", "wireguard.json")); err != nil {
		t.Fatal(err)
	}
	if err := st.SetModuleConfig(map[string]json.RawMessage{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "modules", "wireguard.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("module file not removed: %v", err)
	}
}

func TestModuleSaveLeavesOtherFilesAlone(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.CreateHost(store.Host{Name: "a", Address: "1.2.3.4", Username: "root"}); err != nil {
		t.Fatal(err)
	}

	hostsPath := filepath.Join(dir, "hosts.json")
	keysPath := filepath.Join(dir, "keys.json")
	hostsBefore, err := os.Stat(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	keysBefore, err := os.Stat(keysPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.SetModuleConfig(map[string]json.RawMessage{"wireguard": []byte(`{"x":1}`)}); err != nil {
		t.Fatal(err)
	}

	hostsAfter, err := os.Stat(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	keysAfter, err := os.Stat(keysPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(hostsBefore, hostsAfter) {
		t.Fatal("module save rewrote hosts.json")
	}
	if !os.SameFile(keysBefore, keysAfter) {
		t.Fatal("module save rewrote keys.json")
	}

	wirePath := filepath.Join(dir, "modules", "wireguard.json")
	wireBefore, err := os.Stat(wirePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetModuleConfig(map[string]json.RawMessage{"wireguard": []byte(`{"x":2}`)}); err != nil {
		t.Fatal(err)
	}
	wireAfter, err := os.Stat(wirePath)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(wireBefore, wireAfter) {
		t.Fatal("module file was not rewritten when its config changed")
	}
	if hostsFinal, err := os.Stat(hostsPath); err != nil || !os.SameFile(hostsBefore, hostsFinal) {
		t.Fatalf("second module save rewrote hosts.json: %v", err)
	}
}

func TestConfigRejectsUnsafeModuleName(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetModuleConfig(map[string]json.RawMessage{"../evil": []byte(`{}`)}); err == nil {
		t.Fatal("expected unsafe module name to be rejected")
	}
}

type testDoc struct {
	SchemaVersion int              `json:"schemaVersion"`
	Revision      int              `json:"revision"`
	Hosts         []map[string]any `json:"hosts"`
	Keys          []map[string]any `json:"keys"`
	Config        map[string]any   `json:"config"`
}

func parseDoc(t *testing.T, raw []byte) testDoc {
	t.Helper()
	var doc testDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestApplyDocumentRevisionAndValidation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateKey(store.KeyRecord{
		Name: "k1", Type: "ed25519", PublicKey: "pub", PrivateKeyEnc: "v1:key",
	})
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{
		Name: "a", Address: "1.2.3.4", Username: "root", KeyID: key.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	base := st.Document()
	doc := parseDoc(t, base)
	doc.Hosts[0]["name"] = "b"
	doc.Config = map[string]any{"probe": map[string]any{"timeoutMs": 500}}
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := st.ApplyDocument(body)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := st.GetHost(host.ID)
	if !ok || got.Name != "b" {
		t.Fatalf("host not updated: %+v", got)
	}
	if string(st.ModuleConfig()["probe"]) == "" {
		t.Fatal("module config not updated")
	}
	if parseDoc(t, updated).Revision <= doc.Revision {
		t.Fatalf("revision did not advance: %d -> %d", doc.Revision, parseDoc(t, updated).Revision)
	}

	// The old document is now stale.
	if _, err := st.ApplyDocument(body); !errors.Is(err, store.ErrRevision) {
		t.Fatalf("stale apply error = %v", err)
	}

	// Unknown fields are rejected.
	current := parseDoc(t, st.Document())
	current.Hosts[0]["bogus"] = 1
	bad, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyDocument(bad); err == nil {
		t.Fatal("expected unknown field to be rejected")
	}

	// Unsupported schema versions are rejected.
	current = parseDoc(t, st.Document())
	current.SchemaVersion = 1
	bad, err = json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyDocument(bad); err == nil {
		t.Fatal("expected schemaVersion to be rejected")
	}
}

func TestApplyDocumentPrunesOrphans(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateKey(store.KeyRecord{
		Name: "k1", Type: "ed25519", PublicKey: "pub", PrivateKeyEnc: "v1:key",
	})
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{
		Name: "a", Address: "1.2.3.4", Username: "root", KeyID: key.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	ssh := "v1:ssh"
	if _, err := st.SetCredentials(host.ID, &ssh, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordStatus(host.ID, "up", 5, ""); err != nil {
		t.Fatal(err)
	}

	doc := parseDoc(t, st.Document())
	doc.Hosts = []map[string]any{}
	doc.Keys = []map[string]any{}
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyDocument(body); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.GetHost(host.ID); ok {
		t.Fatal("host not removed")
	}
	if _, ok := st.GetKey(key.ID); ok {
		t.Fatal("key not removed")
	}
	if _, ok := st.GetCredentials(host.ID); ok {
		t.Fatal("credentials not pruned")
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if body := readFile(t, filepath.Join(dir, "vault.json")); strings.Contains(body, "v1:key") || strings.Contains(body, "v1:ssh") {
		t.Fatalf("vault retains orphaned secrets: %s", body)
	}
	if body := readFile(t, filepath.Join(dir, "runtime.json")); strings.Contains(body, host.ID) {
		t.Fatalf("runtime retains removed host: %s", body)
	}
}

func TestOpenLocksDataDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(path); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("second open error = %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if second, err := store.Open(path); err != nil {
		t.Fatalf("reopen after close failed: %v", err)
	} else {
		_ = second.Close()
	}
}

func TestCreateHostFailedWriteDoesNotLeakState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// A directory at the temp path makes the atomic write fail after the
	// candidate state was built.
	blocker := path + ".tmp"
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateHost(store.Host{Name: "phantom", Address: "192.0.2.5", Username: "root"}); err == nil {
		t.Fatal("expected the write to fail")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateHost(store.Host{Name: "real", Address: "192.0.2.6", Username: "root"}); err != nil {
		t.Fatal(err)
	}
	hosts := st.ListHosts()
	if len(hosts) != 1 || hosts[0].Name != "real" {
		t.Fatalf("failed write leaked state: %+v", hosts)
	}
}

func TestInvalidUpdateDoesNotPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "edge", Address: "192.0.2.7", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	badPort := 70000
	if _, _, err := st.UpdateHost(host.ID, store.HostPatch{Port: &badPort}); err == nil {
		t.Fatal("expected invalid port to be rejected")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatalf("invalid state was persisted: %v", err)
	}
	_ = reopened.Close()
}

func TestIPv6AddressIsNormalized(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "v6", Address: "[::1]", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if host.Address != "::1" {
		t.Fatalf("stored address = %q, want ::1", host.Address)
	}
	addr := "[2001:db8::5]"
	updated, found, err := st.UpdateHost(host.ID, store.HostPatch{Address: &addr})
	if err != nil || !found {
		t.Fatalf("update: found=%v err=%v", found, err)
	}
	if updated.Address != "2001:db8::5" {
		t.Fatalf("updated address = %q", updated.Address)
	}
}

func TestUpdateModuleConfigSerializesWriters(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	const writers = 32
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			err := st.UpdateModuleConfig("probe", func(raw json.RawMessage) (json.RawMessage, error) {
				values := map[string]int{}
				if len(raw) > 0 {
					if err := json.Unmarshal(raw, &values); err != nil {
						return nil, err
					}
				}
				values[fmt.Sprint(i)] = i
				return json.Marshal(values)
			})
			if err != nil {
				t.Errorf("writer %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	var values map[string]int
	if err := json.Unmarshal(st.ModuleConfig()["probe"], &values); err != nil {
		t.Fatal(err)
	}
	if len(values) != writers {
		t.Fatalf("lost updates: got %d of %d", len(values), writers)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
