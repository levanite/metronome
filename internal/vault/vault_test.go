package vault_test

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"homelab/internal/store"
	"homelab/internal/vault"
)

func newVault(t *testing.T, pass string) (*vault.Vault, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(st, pass)
	if err != nil {
		t.Fatal(err)
	}
	return v, st
}

func TestEncryptDecrypt(t *testing.T) {
	v, _ := newVault(t, "pw")
	blob, err := v.Encrypt("secret")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(blob, "v1:") {
		t.Fatalf("unexpected format: %s", blob)
	}
	got, err := v.Decrypt(blob)
	if err != nil {
		t.Fatal(err)
	}
	if got != "secret" {
		t.Fatalf("got %q", got)
	}
}

func TestTamperedCiphertextFails(t *testing.T) {
	v, _ := newVault(t, "pw")
	blob, _ := v.Encrypt("secret")
	parts := strings.Split(blob, ":")
	raw, _ := base64.StdEncoding.DecodeString(parts[2])
	raw[0] ^= 0xff
	parts[2] = base64.StdEncoding.EncodeToString(raw)
	if _, err := v.Decrypt(strings.Join(parts, ":")); err == nil {
		t.Fatal("expected tamper error")
	}
}

func TestWrongPassphraseFails(t *testing.T) {
	v, st := newVault(t, "pw")
	blob, _ := v.Encrypt("secret")
	other, err := vault.New(st, "different")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Decrypt(blob); err == nil {
		t.Fatal("expected wrong-passphrase error")
	}
}
