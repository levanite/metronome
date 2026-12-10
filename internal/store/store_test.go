package store_test

import (
	"path/filepath"
	"testing"

	"homelab/internal/store"
)

func TestPersistAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")

	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMeta("k", "v"); err != nil {
		t.Fatal(err)
	}
	h, err := st.CreateHost(store.Host{Name: "a", Address: "1.2.3.4", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if h.Port != 22 || h.Status != "unknown" {
		t.Fatalf("unexpected defaults: %+v", h)
	}

	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.GetMeta("k") != "v" {
		t.Fatal("meta not persisted")
	}
	got, ok := reopened.GetHost(h.ID)
	if !ok || got.Name != "a" {
		t.Fatal("host not persisted")
	}
	if _, err := reopened.CreateHost(store.Host{Name: "A", Address: "x", Username: "y"}); err == nil {
		t.Fatal("expected duplicate-name conflict")
	}
}
