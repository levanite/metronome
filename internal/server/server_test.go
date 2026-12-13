package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"metronome/internal/capabilities"
	"metronome/internal/modules"
	"metronome/internal/server"
	"metronome/internal/store"
	"metronome/internal/vault"
)

func newTestServer(t *testing.T, token string) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(st, "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	caps := capabilities.Detect()
	srv := server.New(server.Options{
		Store:      st,
		Vault:      v,
		Registry:   modules.Build(caps),
		Caps:       caps,
		Token:      token,
		Passphrase: "test-passphrase",
		Version:    "test",
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts, st
}

func call(t *testing.T, ts *httptest.Server, method, path string, body any, token string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, ts.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("content-type", "application/json")
	if token != "" {
		req.Header.Set("authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	var out map[string]any
	if len(data) > 0 {
		_ = json.Unmarshal(data, &out)
	}
	return res.StatusCode, out
}

func TestHealthStaticAndModules(t *testing.T) {
	ts, _ := newTestServer(t, "")

	status, body := call(t, ts, "GET", "/api/health", nil, "")
	if status != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("health: %d %v", status, body)
	}

	res, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	page, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(page), "<title>Metronome</title>") {
		t.Fatal("UI not served")
	}
	if !strings.Contains(string(page), `id="nav-modules"`) {
		t.Fatal("sidebar shell missing")
	}
	if !strings.Contains(string(page), `id="login"`) {
		t.Fatal("login gate missing")
	}
	if res.Header.Get("x-content-type-options") != "nosniff" {
		t.Fatal("missing security header")
	}

	jsRes, err := http.Get(ts.URL + "/app.js")
	if err != nil {
		t.Fatal(err)
	}
	defer jsRes.Body.Close()
	jsBody, _ := io.ReadAll(jsRes.Body)
	if jsRes.StatusCode != http.StatusOK || !strings.Contains(string(jsBody), "./js/main.js") {
		t.Fatal("app.js entry not served")
	}
	if ct := jsRes.Header.Get("content-type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("unexpected app.js content-type: %s", ct)
	}

	stacksRes, err := http.Get(ts.URL + "/js/modules/stacks.js")
	if err != nil {
		t.Fatal(err)
	}
	defer stacksRes.Body.Close()
	stacksBody, _ := io.ReadAll(stacksRes.Body)
	if stacksRes.StatusCode != http.StatusOK || !strings.Contains(string(stacksBody), "viewStacks") {
		t.Fatal("containers module view not served")
	}

	modRes, err := http.Get(ts.URL + "/js/render.js")
	if err != nil {
		t.Fatal(err)
	}
	defer modRes.Body.Close()
	modBody, _ := io.ReadAll(modRes.Body)
	if modRes.StatusCode != http.StatusOK || !strings.Contains(string(modBody), "renderNav") || !strings.Contains(string(modBody), "renderLogin") {
		t.Fatal("js modules not served")
	}
	if ct := modRes.Header.Get("content-type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("unexpected module content-type: %s", ct)
	}

	_, mods := call(t, ts, "GET", "/api/modules", nil, "")
	list, _ := mods["modules"].([]any)
	var probe map[string]any
	var stacks map[string]any
	for _, m := range list {
		if mm, ok := m.(map[string]any); ok && mm["id"] == "probe" {
			probe = mm
		}
		if mm, ok := m.(map[string]any); ok && mm["id"] == "stacks" {
			stacks = mm
		}
	}
	if probe == nil || probe["available"] != true {
		t.Fatalf("probe module missing or unavailable: %v", probe)
	}
	if stacks == nil {
		t.Fatal("containers module not registered")
	}
}

func TestKeyGenerationKeepsPrivateKeySecret(t *testing.T) {
	ts, st := newTestServer(t, "")

	status, key := call(t, ts, "POST", "/api/keys", map[string]any{"name": "edge-key"}, "")
	if status != http.StatusCreated {
		t.Fatalf("create key: %d %v", status, key)
	}
	if _, leaked := key["privateKey"]; leaked {
		t.Fatal("private key leaked in response")
	}
	if _, leaked := key["privateKeyEnc"]; leaked {
		t.Fatal("ciphertext leaked in response")
	}
	if pub, _ := key["publicKey"].(string); !strings.HasPrefix(pub, "ssh-ed25519") {
		t.Fatalf("unexpected public key: %q", pub)
	}

	id, _ := key["id"].(string)
	rec, ok := st.GetKey(id)
	if !ok || !strings.HasPrefix(rec.PrivateKeyEnc, "v1:") {
		t.Fatal("key not encrypted at rest")
	}
	if strings.Contains(rec.PrivateKeyEnc, "PRIVATE KEY") {
		t.Fatal("plaintext private key stored")
	}
}

func TestHostLifecycleAndProbe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	ts, _ := newTestServer(t, "")

	status, up := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": "up-host", "address": "127.0.0.1", "port": port, "username": "root",
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("create up-host: %d %v", status, up)
	}
	if up["status"] != "unknown" {
		t.Fatalf("expected unknown status, got %v", up["status"])
	}
	upID, _ := up["id"].(string)

	status, check := call(t, ts, "POST", "/api/hosts/"+upID+"/check", nil, "")
	if status != http.StatusOK || check["status"] != "up" {
		t.Fatalf("probe up: %d %v", status, check)
	}

	_, got := call(t, ts, "GET", "/api/hosts/"+upID, nil, "")
	if got["status"] != "up" {
		t.Fatalf("status not persisted: %v", got)
	}

	_, down := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": "down-host", "address": "127.0.0.1", "port": 1, "username": "root",
	}, "")
	downID, _ := down["id"].(string)
	_, downCheck := call(t, ts, "POST", "/api/hosts/"+downID+"/check", nil, "")
	if downCheck["status"] != "down" {
		t.Fatalf("probe down: %v", downCheck)
	}

	if status, _ := call(t, ts, "POST", "/api/hosts", map[string]any{"name": "bad name"}, ""); status != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad name, got %d", status)
	}

	_, patched := call(t, ts, "PATCH", "/api/hosts/"+upID, map[string]any{"groupName": "edge"}, "")
	if patched["groupName"] != "edge" {
		t.Fatalf("patch failed: %v", patched)
	}

	if status, _ := call(t, ts, "DELETE", "/api/hosts/"+upID, nil, ""); status != http.StatusOK {
		t.Fatalf("delete: %d", status)
	}
	if status, _ := call(t, ts, "GET", "/api/hosts/"+upID, nil, ""); status != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", status)
	}
}

func TestHostCredentialsEncryptedAndNotReturned(t *testing.T) {
	ts, st := newTestServer(t, "")

	_, host := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": "credhost", "address": "127.0.0.1", "port": 22, "username": "root",
	}, "")
	id, _ := host["id"].(string)
	if host["hasSshPassword"] != false || host["hasSudoPassword"] != false {
		t.Fatalf("expected no credentials initially: %v", host)
	}

	status, updated := call(t, ts, "PUT", "/api/hosts/"+id+"/credentials", map[string]any{
		"sshPassword": "ssh-secret", "sudoPassword": "sudo-secret",
	}, "")
	if status != http.StatusOK {
		t.Fatalf("set credentials: %d %v", status, updated)
	}
	if updated["hasSshPassword"] != true || updated["hasSudoPassword"] != true {
		t.Fatalf("flags not set: %v", updated)
	}
	if _, leaked := updated["sshPassword"]; leaked {
		t.Fatal("ssh password leaked in response")
	}
	if _, leaked := updated["sudoPassword"]; leaked {
		t.Fatal("sudo password leaked in response")
	}

	creds, ok := st.GetCredentials(id)
	if !ok {
		t.Fatal("credentials not stored")
	}
	if !strings.HasPrefix(creds.SSHPasswordEnc, "v1:") || !strings.HasPrefix(creds.SudoPasswordEnc, "v1:") {
		t.Fatal("credentials not encrypted at rest")
	}
	if strings.Contains(creds.SSHPasswordEnc, "ssh-secret") || strings.Contains(creds.SudoPasswordEnc, "sudo-secret") {
		t.Fatal("plaintext credentials stored")
	}

	_, cleared := call(t, ts, "PUT", "/api/hosts/"+id+"/credentials", map[string]any{"sudoPassword": ""}, "")
	if cleared["hasSudoPassword"] != false || cleared["hasSshPassword"] != true {
		t.Fatalf("clear sudo failed: %v", cleared)
	}
}

func TestRenameKey(t *testing.T) {
	ts, _ := newTestServer(t, "")

	_, first := call(t, ts, "POST", "/api/keys", map[string]any{"name": "alpha"}, "")
	call(t, ts, "POST", "/api/keys", map[string]any{"name": "beta"}, "")
	id, _ := first["id"].(string)

	status, updated := call(t, ts, "PATCH", "/api/keys/"+id, map[string]any{"name": "renamed"}, "")
	if status != http.StatusOK || updated["name"] != "renamed" {
		t.Fatalf("rename: %d %v", status, updated)
	}
	if _, leaked := updated["privateKeyEnc"]; leaked {
		t.Fatal("private material leaked in response")
	}

	if status, _ := call(t, ts, "PATCH", "/api/keys/"+id, map[string]any{"name": "beta"}, ""); status != http.StatusConflict {
		t.Fatalf("expected 409 for duplicate name, got %d", status)
	}
	if status, _ := call(t, ts, "PATCH", "/api/keys/nope", map[string]any{"name": "x"}, ""); status != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", status)
	}
}

func TestAuthToken(t *testing.T) {
	ts, _ := newTestServer(t, "secret-token")

	if status, _ := call(t, ts, "GET", "/api/hosts", nil, ""); status != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", status)
	}
	if status, _ := call(t, ts, "GET", "/api/hosts", nil, "secret-token"); status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	if status, _ := call(t, ts, "GET", "/api/health", nil, ""); status != http.StatusOK {
		t.Fatalf("health should be exempt, got %d", status)
	}
}

func TestHostInputRejectsSSHOptionInjection(t *testing.T) {
	ts, _ := newTestServer(t, "")
	cases := []map[string]any{
		{"name": "bad-user", "address": "127.0.0.1", "username": "-oProxyCommand=id"},
		{"name": "bad-addr", "address": "-oProxyCommand=id", "username": "root"},
	}
	for _, body := range cases {
		status, resp := call(t, ts, "POST", "/api/hosts", body, "")
		if status != http.StatusBadRequest {
			t.Fatalf("expected 400 for %v, got %d %v", body, status, resp)
		}
	}
}

func TestTestLoginDecryptsAndAudits(t *testing.T) {
	ts, _ := newTestServer(t, "")

	_, key := call(t, ts, "POST", "/api/keys", map[string]any{"name": "login-key"}, "")
	keyID, _ := key["id"].(string)
	_, host := call(t, ts, "POST", "/api/hosts", map[string]any{
		"name": "unreachable", "address": "127.0.0.1", "port": 1, "username": "root", "keyId": keyID,
	}, "")
	hostID, _ := host["id"].(string)

	status, result := call(t, ts, "POST", "/api/hosts/"+hostID+"/test-login", nil, "")
	if status != http.StatusOK {
		t.Fatalf("test-login: %d %v", status, result)
	}
	if result["ok"] != false {
		t.Fatalf("expected login failure to unreachable host: %v", result)
	}

	_, audit := call(t, ts, "GET", "/api/audit", nil, "")
	entries, _ := audit["entries"].([]any)
	found := false
	for _, e := range entries {
		if m, ok := e.(map[string]any); ok && m["action"] == "key.private_accessed" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected key.private_accessed audit entry")
	}
}
