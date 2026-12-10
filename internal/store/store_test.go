package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"homelab/internal/store"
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

	stateJSON := readFile(t, path)
	if !strings.Contains(stateJSON, `"schemaVersion": 2`) {
		t.Fatalf("state missing schemaVersion:\n%s", stateJSON)
	}
	for _, unwanted := range []string{"privateKeyEnc", "credentials", `"status"`, `"salt"`} {
		if strings.Contains(stateJSON, unwanted) {
			t.Fatalf("state.json contains %q:\n%s", unwanted, stateJSON)
		}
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

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
