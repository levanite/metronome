package modules

import (
	"path/filepath"
	"testing"

	"metronome/internal/store"
)

func TestSelectHosts(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.CreateHost(store.Host{Name: "a", Address: "10.0.0.1", Username: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateHost(store.Host{Name: "b", Address: "10.0.0.2", Username: "u"}); err != nil {
		t.Fatal(err)
	}

	if got := selectHosts(st, ""); len(got) != 2 {
		t.Fatalf("all hosts = %d, want 2", len(got))
	}
	got := selectHosts(st, a.ID)
	if len(got) != 1 || got[0].ID != a.ID {
		t.Fatalf("selected hosts = %+v, want %s", got, a.ID)
	}
	if got := selectHosts(st, "missing"); len(got) != 0 {
		t.Fatalf("unknown host = %d, want 0", len(got))
	}
}

func TestScanHostsPreservesOrder(t *testing.T) {
	hosts := []store.Host{{ID: "1"}, {ID: "2"}, {ID: "3"}}
	got := scanHosts(hosts, 2, func(h store.Host) string { return h.ID })
	for i, want := range []string{"1", "2", "3"} {
		if got[i] != want {
			t.Fatalf("results[%d] = %q, want %q", i, got[i], want)
		}
	}
}
