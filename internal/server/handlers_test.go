package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"homelab/internal/modules"
	"homelab/internal/store"
)

func TestPutConfigValidatesModuleSettings(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}

	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"valid probe", `{"config":{"probe":{"timeoutMs":500}},"hosts":[],"keys":[]}`, false},
		{"bad probe value", `{"config":{"probe":{"timeoutMs":-1}},"hosts":[],"keys":[]}`, true},
		{"probe typo", `{"config":{"probe":{"timeout":500}},"hosts":[],"keys":[]}`, true},
		{"bad kernel key", `{"config":{"kernel":{"hosts":{"h1":{"bad key":"1"}}}},"hosts":[],"keys":[]}`, true},
		{"bad wireguard field", `{"config":{"wireguard":{"nope":1}},"hosts":[],"keys":[]}`, true},
		{"unknown module allowed", `{"config":{"future":{"x":1}},"hosts":[],"keys":[]}`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(tc.body))
			_, _, err := s.putConfig(req)
			if tc.wantErr && err == nil {
				t.Fatal("expected validation error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidSSHInput(t *testing.T) {
	for _, name := range []string{"root", "pi", "user-name", "user.name", "_svc"} {
		if !validSSHUser(name) {
			t.Fatalf("username %q should be valid", name)
		}
	}
	for _, name := range []string{"", "-oProxyCommand=id", "user@host", "user name", "user\nname"} {
		if validSSHUser(name) {
			t.Fatalf("username %q should be rejected", name)
		}
	}
	for _, addr := range []string{"192.168.1.10", "host.example", "::1", "fe80::1%eth0", "[::1]"} {
		if !validHostAddress(addr) {
			t.Fatalf("address %q should be valid", addr)
		}
	}
	for _, addr := range []string{"", "-oProxyCommand=id", "user@host", "host name", "host\nname"} {
		if validHostAddress(addr) {
			t.Fatalf("address %q should be rejected", addr)
		}
	}
}

func TestValidKeyName(t *testing.T) {
	for _, name := range []string{"laptop", "my key", "prod-1"} {
		if !validKeyName(name) {
			t.Fatalf("%q should be valid", name)
		}
	}
	for _, name := range []string{"", "a\nb", "a\rb", "a\tb", strings.Repeat("a", 101)} {
		if validKeyName(name) {
			t.Fatalf("%q should be rejected", name)
		}
	}
}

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
