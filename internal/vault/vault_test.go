package vault_test

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"metronome/internal/store"
	"metronome/internal/vault"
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

func TestWrongPassphraseRejectedAtStartup(t *testing.T) {
	v, st := newVault(t, "pw")
	if _, err := v.Encrypt("secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.New(st, "different"); err == nil {
		t.Fatal("expected the wrong passphrase to be rejected")
	}
}

func TestMalformedNonceReturnsError(t *testing.T) {
	v, _ := newVault(t, "pw")
	blob, err := v.Encrypt("secret")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(blob, ":")
	parts[1] = base64.StdEncoding.EncodeToString([]byte("short"))
	if _, err := v.Decrypt(strings.Join(parts, ":")); err == nil {
		t.Fatal("expected malformed nonce to be rejected")
	}
	parts[1] = base64.StdEncoding.EncodeToString(make([]byte, 12))
	parts[2] = base64.StdEncoding.EncodeToString([]byte("short"))
	if _, err := v.Decrypt(strings.Join(parts, ":")); err == nil {
		t.Fatal("expected truncated ciphertext to be rejected")
	}
}

func TestLegacyVaultWithoutVerifierMigrates(t *testing.T) {
	v, st := newVault(t, "pw")
	blob, err := v.Encrypt("secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetVaultVerifier(""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateKey(store.KeyRecord{Name: "legacy", Type: "ed25519", PublicKey: "ssh-ed25519 AAAA", PrivateKeyEnc: blob}); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.New(st, "wrong"); err == nil {
		t.Fatal("expected legacy vault to reject the wrong passphrase")
	}
	if _, err := vault.New(st, "pw"); err != nil {
		t.Fatalf("legacy vault should migrate with the right passphrase: %v", err)
	}
	if st.VaultVerifier() == "" {
		t.Fatal("verifier was not written")
	}
}
