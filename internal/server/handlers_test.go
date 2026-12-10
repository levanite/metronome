package server

import (
	"path/filepath"
	"testing"

	"homelab/internal/store"
)

func TestUniqueKeyName(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateKey(store.KeyRecord{
		Name: "laptop", Type: "ed25519", PublicKey: "ssh-ed25519 AAAA", PrivateKeyEnc: "v1:x:y",
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := uniqueKeyName(st, "laptop", ""); got != "laptop-2" {
		t.Fatalf("got %q, want laptop-2", got)
	}
	if got := uniqueKeyName(st, "laptop", key.ID); got != "laptop" {
		t.Fatalf("got %q, want laptop (old key excluded)", got)
	}
	if got := uniqueKeyName(st, "desktop", ""); got != "desktop" {
		t.Fatalf("got %q, want desktop", got)
	}
}
