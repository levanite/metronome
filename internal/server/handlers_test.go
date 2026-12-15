package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"metronome/internal/apperr"
	"metronome/internal/configdoc"
	"metronome/internal/fleet"
	"metronome/internal/modules"
	"metronome/internal/store"
	"metronome/internal/vault"
)

func TestPutConfigValidatesModuleSettings(t *testing.T) {
	cases := []struct {
		name    string
		config  string
		wantErr bool
	}{
		{"valid probe", `{"probe":{"timeoutMs":500}}`, false},
		{"bad probe value", `{"probe":{"timeoutMs":-1}}`, true},
		{"probe typo", `{"probe":{"timeout":500}}`, true},
		{"bad kernel key", `{"kernel":{"hosts":{"h1":{"bad key":"1"}}}}`, true},
		{"bad wireguard field", `{"wireguard":{"nope":1}}`, true},
		{"unknown module allowed", `{"future":{"x":1}}`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Revision int `json:"revision"`
			}
			if err := json.Unmarshal(st.Document(), &doc); err != nil {
				t.Fatal(err)
			}
			s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
			s.maintenance.Store(true)

			body := fmt.Sprintf(`{"schemaVersion":%d,"revision":%d,"hosts":[],"keys":[],"config":%s}`, store.StateVersion, doc.Revision, tc.config)
			req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body))
			_, _, err = s.putConfig(req)
			if tc.wantErr && err == nil {
				t.Fatal("expected validation error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestPutConfigValidatesHostReferences(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Revision int `json:"revision"`
	}
	if err := json.Unmarshal(st.Document(), &doc); err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
	s.maintenance.Store(true)

	body := func(hosts, cfg string) string {
		return fmt.Sprintf(`{"schemaVersion":%d,"revision":%d,"hosts":%s,"keys":[],"config":%s}`, store.StateVersion, doc.Revision, hosts, cfg)
	}
	cfg := `{"kernel":{"hosts":{"h1":{"vm.swappiness":"10"}}}}`

	req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body(`[]`, cfg)))
	if _, _, err := s.putConfig(req); err == nil {
		t.Fatal("expected unknown host reference to be rejected")
	}

	hosts := `[{"id":"h1","name":"h1","address":"10.0.0.1","port":22,"username":"root","authMethod":"password"}]`
	req = httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body(hosts, cfg)))
	if _, _, err := s.putConfig(req); err != nil {
		t.Fatalf("host included in document should be accepted: %v", err)
	}
}

func TestPutConfigRejectsUnsafeIDsAndDuplicateKeys(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Revision int `json:"revision"`
	}
	if err := json.Unmarshal(st.Document(), &doc); err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
	s.maintenance.Store(true)

	cases := []struct {
		name  string
		hosts string
		keys  string
	}{
		{"unsafe host id", `[{"id":"\"><img src=x>","name":"a","address":"192.0.2.1","username":"root"}]`, `[]`},
		{"duplicate key names", `[]`, `[{"id":"k1","name":"same","type":"ed25519","publicKey":"a"},{"id":"k2","name":"same","type":"ed25519","publicKey":"b"}]`},
		{"bad key type", `[]`, `[{"id":"k1","name":"k","type":"banana!","publicKey":"a"}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"schemaVersion":%d,"revision":%d,"hosts":%s,"keys":%s,"config":{}}`, store.StateVersion, doc.Revision, tc.hosts, tc.keys)
			req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body))
			if _, _, err := s.putConfig(req); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestPutConfigRejectsOversizeBody(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
	s.maintenance.Store(true)
	req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(strings.Repeat(" ", (1<<20)+1)))
	_, _, err = s.putConfig(req)
	apiErr, ok := err.(*apperr.Error)
	if !ok || apiErr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %#v", err)
	}
}

func TestCreateHostRejectsOversizedMetadata(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
	cases := []string{
		`{"name":"a","address":"192.0.2.1","username":"root","groupName":"` + strings.Repeat("g", 65) + `"}`,
		`{"name":"a","address":"192.0.2.1","username":"root","tags":["` + strings.Repeat("t", 257) + `"]}`,
	}
	for _, body := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/hosts", strings.NewReader(body))
		if _, _, err := s.createHost(req); err == nil {
			t.Fatal("expected oversized metadata to be rejected")
		}
	}
}

func TestPutConfigRequiresFullDocument(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
	s.maintenance.Store(true)
	for _, body := range []string{
		fmt.Sprintf(`{"schemaVersion":%d,"hosts":[],"keys":[]}`, store.StateVersion),
		fmt.Sprintf(`{"schemaVersion":%d,"hosts":null,"keys":[],"config":{}}`, store.StateVersion),
		fmt.Sprintf(`{"schemaVersion":%d,"hosts":[],"keys":null,"config":{}}`, store.StateVersion),
		fmt.Sprintf(`{"schemaVersion":%d,"hosts":[],"keys":[],"config":null}`, store.StateVersion),
	} {
		req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body))
		if _, _, err := s.putConfig(req); err == nil {
			t.Fatalf("expected %s to be rejected", body)
		}
	}
}

func TestConfigFilesRoundTrip(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.CreateHost(store.Host{Name: "edge", Address: "192.0.2.5", Username: "root"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
	s.maintenance.Store(true)

	_, body, err := s.getConfigFiles(nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := body.(configdoc.FilesView)
	revision := resp.Revision
	files := resp.Files
	var hosts []map[string]any
	for _, f := range files {
		if f.Path == "hosts.json" {
			if err := json.Unmarshal([]byte(f.Content), &hosts); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(hosts) != 1 {
		t.Fatalf("hosts = %d", len(hosts))
	}
	hosts = append(hosts, map[string]any{
		"id": "h2", "name": "second", "address": "192.0.2.6", "port": 22,
		"username": "root", "authMethod": "key", "tags": []string{},
	})
	hostsJSON, err := json.Marshal(hosts)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"revision": revision,
		"files": []map[string]string{
			{"path": "hosts.json", "content": string(hostsJSON)},
			{"path": "keys.json", "content": "[]"},
		},
	})
	req := httptest.NewRequest(http.MethodPut, "/api/config/files", bytes.NewReader(payload))
	if _, _, err := s.putConfigFiles(req); err != nil {
		t.Fatal(err)
	}
	if got := len(st.ListHosts()); got != 2 {
		t.Fatalf("hosts after save = %d", got)
	}
}

func TestPutConfigFilesRejectsUnsafePath(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
	s.maintenance.Store(true)
	body := `{"revision":1,"files":[{"path":"hosts.json","content":"[]"},{"path":"keys.json","content":"[]"},{"path":"../evil.json","content":"{}"}]}`
	req := httptest.NewRequest(http.MethodPut, "/api/config/files", strings.NewReader(body))
	if _, _, err := s.putConfigFiles(req); err == nil {
		t.Fatal("expected unsafe path to be rejected")
	}
}

func TestDeleteKeyBlocksOnlyCredential(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateKey(store.KeyRecord{Name: "only-key", Type: "ed25519", PublicKey: "ssh-ed25519 AAAA", PrivateKeyEnc: "enc"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "edge", Address: "192.0.2.10", Username: "root", AuthMethod: "key", KeyID: key.ID})
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{opts: Options{Store: st}}
	req := httptest.NewRequest(http.MethodDelete, "/api/keys/"+key.ID, nil)
	req.SetPathValue("id", key.ID)
	_, _, err = s.deleteKey(req)
	if err == nil {
		t.Fatal("expected delete to be blocked")
	}
	apiErr, ok := err.(*apperr.Error)
	if !ok || apiErr.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %#v", err)
	}
	if _, ok := st.GetKey(key.ID); !ok {
		t.Fatal("key was deleted despite the guard")
	}
	got, ok := st.GetHost(host.ID)
	if !ok || got.KeyID != key.ID {
		t.Fatal("host key reference changed despite the guard")
	}
}

func TestDeleteKeyForceAllowsPasswordFallbackExists(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateKey(store.KeyRecord{Name: "rotate-me", Type: "ed25519", PublicKey: "ssh-ed25519 AAAA", PrivateKeyEnc: "enc"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "edge", Address: "192.0.2.11", Username: "root", AuthMethod: "key", KeyID: key.ID})
	if err != nil {
		t.Fatal(err)
	}
	password := "ssh-password-ciphertext"
	if found, err := st.SetCredentials(host.ID, &password, nil); err != nil || !found {
		t.Fatalf("set credentials: found=%v err=%v", found, err)
	}

	s := &Server{opts: Options{Store: st}}
	req := httptest.NewRequest(http.MethodDelete, "/api/keys/"+key.ID+"?force=1", nil)
	req.SetPathValue("id", key.ID)
	if _, _, err := s.deleteKey(req); err != nil {
		t.Fatalf("forced delete should be allowed with a password fallback: %v", err)
	}
	if _, ok := st.GetKey(key.ID); ok {
		t.Fatal("key was not deleted")
	}
	got, ok := st.GetHost(host.ID)
	if !ok || got.KeyID != "" {
		t.Fatal("host key reference was not cleared")
	}
}

func TestDeleteKeyBlocksWhenRevocationFails(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(st, "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := v.Encrypt("dummy-private-key")
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateKey(store.KeyRecord{Name: "offline", Type: "ed25519", PublicKey: "ssh-ed25519 AAAA", PrivateKeyEnc: enc})
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "offline", Address: "127.0.0.1", Port: 1, Username: "root", AuthMethod: "key", KeyID: key.ID})
	if err != nil {
		t.Fatal(err)
	}
	password, err := v.Encrypt("fallback")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetCredentials(host.ID, &password, nil); err != nil {
		t.Fatal(err)
	}

	s := &Server{opts: Options{Store: st, Vault: v}}
	req := httptest.NewRequest(http.MethodDelete, "/api/keys/"+key.ID, nil)
	req.SetPathValue("id", key.ID)
	_, _, err = s.deleteKey(req)
	if err == nil {
		t.Fatal("expected revocation failure to block deletion")
	}
	if apiErr, ok := err.(*apperr.Error); !ok || apiErr.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %#v", err)
	}
	if _, ok := st.GetKey(key.ID); !ok {
		t.Fatal("key was deleted after a failed revocation")
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/keys/"+key.ID+"?force=1", nil)
	req.SetPathValue("id", key.ID)
	if _, _, err := s.deleteKey(req); err != nil {
		t.Fatalf("forced delete failed: %v", err)
	}
	if _, ok := st.GetKey(key.ID); ok {
		t.Fatal("forced delete kept the key")
	}
}

func TestDeleteHostPrunesModuleConfig(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "a", Address: "1.2.3.4", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	kernelCfg := fmt.Sprintf(`{"hosts":{%q:{"vm.swappiness":"10"}}}`, host.ID)
	if err := st.SetModuleConfig(map[string]json.RawMessage{"kernel": json.RawMessage(kernelCfg)}); err != nil {
		t.Fatal(err)
	}

	s := &Server{opts: Options{Store: st, Registry: modules.Build(map[string]bool{})}}
	req := httptest.NewRequest(http.MethodDelete, "/api/hosts/"+host.ID, nil)
	req.SetPathValue("id", host.ID)
	if _, _, err := s.deleteHost(req); err != nil {
		t.Fatal(err)
	}

	var cfg struct {
		Hosts map[string]map[string]string `json:"hosts"`
	}
	if err := json.Unmarshal(st.ModuleConfig()["kernel"], &cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Hosts[host.ID]; ok {
		t.Fatal("module config still references deleted host")
	}
}

func TestValidSSHInput(t *testing.T) {
	for _, name := range []string{"root", "pi", "user-name", "user.name", "_svc"} {
		if !configdoc.ValidSSHUser(name) {
			t.Fatalf("username %q should be valid", name)
		}
	}
	for _, name := range []string{"", "-oProxyCommand=id", "user@host", "user name", "user\nname"} {
		if configdoc.ValidSSHUser(name) {
			t.Fatalf("username %q should be rejected", name)
		}
	}
	for _, addr := range []string{"192.168.1.10", "host.example", "::1", "fe80::1%eth0", "[::1]"} {
		if !configdoc.ValidHostAddress(addr) {
			t.Fatalf("address %q should be valid", addr)
		}
	}
	for _, addr := range []string{"", "-oProxyCommand=id", "user@host", "host name", "host\nname", "host:22", "[::1]:22"} {
		if configdoc.ValidHostAddress(addr) {
			t.Fatalf("address %q should be rejected", addr)
		}
	}
}

func TestValidKeyName(t *testing.T) {
	for _, name := range []string{"laptop", "my key", "prod-1"} {
		if !configdoc.ValidKeyName(name) {
			t.Fatalf("%q should be valid", name)
		}
	}
	for _, name := range []string{"", "a\nb", "a\rb", "a\tb", strings.Repeat("a", 101)} {
		if configdoc.ValidKeyName(name) {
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

	if got := fleet.UniqueKeyName(st, "laptop", ""); got != "laptop-2" {
		t.Fatalf("got %q, want laptop-2", got)
	}
	if got := fleet.UniqueKeyName(st, "laptop", key.ID); got != "laptop" {
		t.Fatalf("got %q, want laptop (old key excluded)", got)
	}
	if got := fleet.UniqueKeyName(st, "desktop", ""); got != "desktop" {
		t.Fatalf("got %q, want desktop", got)
	}
}
