package server_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"homelab/internal/archive"
	"homelab/internal/capabilities"
	"homelab/internal/modules"
	"homelab/internal/server"
	"homelab/internal/store"
	"homelab/internal/vault"
)

func newInstance(t *testing.T, passphrase string) (*store.Store, *vault.Vault, *httptest.Server) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(st, passphrase)
	if err != nil {
		t.Fatal(err)
	}
	caps := capabilities.Detect()
	srv := server.New(server.Options{
		Store:      st,
		Vault:      v,
		Registry:   modules.Build(caps),
		Caps:       caps,
		Passphrase: passphrase,
		Version:    "test",
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return st, v, ts
}

func postJSONBlob(t *testing.T, ts *httptest.Server, path string, body any) (int, []byte) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Post(ts.URL+path, "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, data
}

func postImport(t *testing.T, ts *httptest.Server, zipData []byte, password string, overwrite bool) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("password", password); err != nil {
		t.Fatal(err)
	}
	if overwrite {
		_ = mw.WriteField("overwriteConfig", "true")
	}
	fw, err := mw.CreateFormFile("file", "export.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(zipData); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	res, err := http.Post(ts.URL+"/api/import", mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestExportImportMovesSecretsAndConfig(t *testing.T) {
	st1, v1, ts1 := newInstance(t, "vault-one")

	priv1, err := v1.Encrypt("PRIVATE-KEY-MATERIAL")
	if err != nil {
		t.Fatal(err)
	}
	key, err := st1.CreateKey(store.KeyRecord{
		Name: "k1", Type: "ed25519", PublicKey: "PUB1", Comment: "primary", PrivateKeyEnc: priv1,
	})
	if err != nil {
		t.Fatal(err)
	}
	host, err := st1.CreateHost(store.Host{
		Name: "edge", Address: "10.0.0.5", Port: 22, Username: "root",
		AuthMethod: "key", KeyID: key.ID, Tags: []string{"a", "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sshEnc, _ := v1.Encrypt("ssh-pass")
	sudoEnc, _ := v1.Encrypt("sudo-pass")
	if _, err := st1.SetCredentials(host.ID, &sshEnc, &sudoEnc); err != nil {
		t.Fatal(err)
	}
	if err := st1.SetModuleConfig(map[string]json.RawMessage{
		"wireguard": json.RawMessage(`{"hooks":{"` + host.ID + `":{"wg0":{"postUp":["nft -f x"]}}}}`),
	}); err != nil {
		t.Fatal(err)
	}

	code, zipData := postJSONBlob(t, ts1, "/api/export", map[string]any{"password": "export-pass"})
	if code != http.StatusOK {
		t.Fatalf("export status = %d", code)
	}
	if !bytes.HasPrefix(zipData, []byte("PK")) {
		t.Fatalf("export is not a zip")
	}

	// Import into a different instance with a different vault.
	st2, v2, ts2 := newInstance(t, "vault-two")
	code, out := postImport(t, ts2, zipData, "export-pass", true)
	if code != http.StatusOK {
		t.Fatalf("import status = %d (%v)", code, out)
	}
	if out["hostsCreated"].(float64) != 1 || out["keysCreated"].(float64) != 1 || out["configApplied"] != true {
		t.Fatalf("unexpected import summary: %v", out)
	}

	hosts := st2.ListHosts()
	if len(hosts) != 1 {
		t.Fatalf("hosts in destination = %d", len(hosts))
	}
	got := hosts[0]
	if got.Name != "edge" || got.Address != "10.0.0.5" || got.KeyID == "" {
		t.Fatalf("host not restored: %+v", got)
	}
	if got.KeyID == key.ID {
		t.Fatalf("key id should be remapped in the destination")
	}

	importedKey, ok := st2.GetKey(got.KeyID)
	if !ok {
		t.Fatalf("imported key missing")
	}
	priv2, err := v2.Decrypt(importedKey.PrivateKeyEnc)
	if err != nil {
		t.Fatalf("destination cannot decrypt imported key: %v", err)
	}
	if priv2 != "PRIVATE-KEY-MATERIAL" {
		t.Fatalf("private key did not round-trip")
	}
	if importedKey.PublicKey != "PUB1" || importedKey.Comment != "primary" {
		t.Fatalf("key metadata not restored: %+v", importedKey)
	}

	creds, ok := st2.GetCredentials(got.ID)
	if !ok {
		t.Fatalf("credentials missing")
	}
	if pw, err := v2.Decrypt(creds.SSHPasswordEnc); err != nil || pw != "ssh-pass" {
		t.Fatalf("ssh password did not round-trip")
	}
	if pw, err := v2.Decrypt(creds.SudoPasswordEnc); err != nil || pw != "sudo-pass" {
		t.Fatalf("sudo password did not round-trip")
	}

	cfg := st2.ModuleConfig()
	if !strings.Contains(string(cfg["wireguard"]), "wg0") {
		t.Fatalf("module config not restored: %s", cfg["wireguard"])
	}

	// Wrong password must be rejected and must not mutate the destination.
	code, _ = postImport(t, ts2, zipData, "wrong-password", false)
	if code != http.StatusBadRequest {
		t.Fatalf("wrong password status = %d", code)
	}
	if len(st2.ListHosts()) != 1 {
		t.Fatalf("failed import changed destination hosts")
	}

	// Re-import is idempotent: existing host name is skipped, public key reused.
	code, out = postImport(t, ts2, zipData, "export-pass", false)
	if code != http.StatusOK {
		t.Fatalf("re-import status = %d", code)
	}
	if out["hostsCreated"].(float64) != 0 || out["hostsSkipped"].(float64) != 1 || out["keysSkipped"].(float64) != 1 {
		t.Fatalf("re-import not idempotent: %v", out)
	}
}

func TestExportRequiresStrongPassword(t *testing.T) {
	_, _, ts := newInstance(t, "vault")
	code, _ := postJSONBlob(t, ts, "/api/export", map[string]any{"password": "short"})
	if code != http.StatusBadRequest {
		t.Fatalf("weak password status = %d", code)
	}
}

func TestExportIncludesInstanceSecrets(t *testing.T) {
	ts, _ := newTestServer(t, "tok-secret")

	payload, err := json.Marshal(map[string]any{"password": "export-pass"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/export", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("authorization", "Bearer tok-secret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("export status = %d", res.StatusCode)
	}
	zipData, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}

	flat, _, err := archive.Extract(zipData, "export-pass")
	if err != nil {
		t.Fatal(err)
	}

	entries := zipEntries(t, zipData)
	for _, want := range []string{"manifest.json", "payload.enc", "state.json", "hosts.json", "keys.json"} {
		if _, ok := entries[want]; !ok {
			t.Fatalf("export missing %s", want)
		}
	}
	var manifest struct {
		SchemaVersion int `json:"schemaVersion"`
	}
	if err := json.Unmarshal(entries["state.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.SchemaVersion != store.StateVersion {
		t.Fatalf("state.json schemaVersion = %d", manifest.SchemaVersion)
	}
	var bundle struct {
		Settings *struct {
			VaultPassphrase string `json:"vaultPassphrase"`
			APIToken        string `json:"apiToken"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(flat, &bundle); err != nil {
		t.Fatal(err)
	}
	if bundle.Settings == nil {
		t.Fatal("export settings missing")
	}
	if bundle.Settings.VaultPassphrase != "test-passphrase" || bundle.Settings.APIToken != "tok-secret" {
		t.Fatalf("unexpected settings: %+v", bundle.Settings)
	}
}

func zipEntries(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = body
	}
	return out
}

func bundleZip(t *testing.T, bundle map[string]any, password string) []byte {
	t.Helper()
	payload, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	data, err := archive.Build(payload, password, "2026-01-01T00:00:00Z", nil)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestImportRejectsUnsupportedVersion(t *testing.T) {
	st, _, ts := newInstance(t, "vault")
	zipData := bundleZip(t, map[string]any{
		"format": archive.Format, "version": 999, "createdAt": "2026-01-01T00:00:00Z",
		"hosts": []any{}, "keys": []any{}, "config": map[string]any{},
	}, "export-pass")
	code, _ := postImport(t, ts, zipData, "export-pass", false)
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d", code)
	}
	if len(st.ListHosts()) != 0 {
		t.Fatal("version-mismatched import mutated state")
	}
}

func TestImportRejectsInvalidBundleKey(t *testing.T) {
	st, _, ts := newInstance(t, "vault")
	zipData := bundleZip(t, map[string]any{
		"format": archive.Format, "version": archive.Version, "createdAt": "2026-01-01T00:00:00Z",
		"hosts": []any{},
		"keys": []any{map[string]any{
			"id": "k1", "name": "bad", "type": "ed25519", "publicKey": "", "privateKey": "x",
		}},
		"config": map[string]any{},
	}, "export-pass")
	code, _ := postImport(t, ts, zipData, "export-pass", false)
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d", code)
	}
	if len(st.ListKeys()) != 0 {
		t.Fatal("invalid key was imported")
	}
}

func TestImportRollsBackOnInvalidConfig(t *testing.T) {
	st, _, ts := newInstance(t, "vault")
	zipData := bundleZip(t, map[string]any{
		"format": archive.Format, "version": archive.Version, "createdAt": "2026-01-01T00:00:00Z",
		"hosts": []any{map[string]any{
			"id": "h1", "name": "edge", "address": "10.0.0.5", "port": 22, "username": "root", "authMethod": "password",
		}},
		"keys": []any{},
		"config": map[string]any{"wireguard": map[string]any{
			"interfaces": map[string]any{"h1": map[string]any{"wg0": map[string]any{"addresses": 5}}},
		}},
	}, "export-pass")
	code, out := postImport(t, ts, zipData, "export-pass", true)
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d (%v)", code, out)
	}
	if len(st.ListHosts()) != 0 {
		t.Fatal("failed import left a host behind")
	}
}

func TestImportRejectsNonArchive(t *testing.T) {
	_, _, ts := newInstance(t, "vault")
	code, _ := postImport(t, ts, []byte("not a zip"), "password", false)
	if code != http.StatusBadRequest {
		t.Fatalf("non-archive status = %d", code)
	}
}

func TestImportRemapsHostIDsInModuleConfig(t *testing.T) {
	st1, _, ts1 := newInstance(t, "vault-one")

	hostA, err := st1.CreateHost(store.Host{
		Name: "a", Address: "10.0.0.1", Port: 22, Username: "root", AuthMethod: "key",
	})
	if err != nil {
		t.Fatal(err)
	}
	hostB, err := st1.CreateHost(store.Host{
		Name: "b", Address: "10.0.0.2", Port: 22, Username: "root", AuthMethod: "key",
	})
	if err != nil {
		t.Fatal(err)
	}

	pub := strings.Repeat("A", 43) + "="
	cfg := st1.ModuleConfig()
	cfg["kernel"] = json.RawMessage(`{"hosts":{"` + hostA.ID + `":{"vm.swappiness":"10"},"missing":{"vm.swappiness":"1"}}}`)
	cfg["wireguard"] = json.RawMessage(`{"hooks":{"` + hostA.ID + `":{"wg0":{"postUp":["nft -f x"]}}},"interfaces":{"` + hostA.ID + `":{"wg0":{"addresses":["10.10.0.1/24"],"peers":[{"hostId":"` + hostB.ID + `","publicKey":"` + pub + `","allowedIPs":["10.10.0.2/32"]},{"hostId":"missing","publicKey":"` + pub + `","allowedIPs":["10.10.0.3/32"]}]}}}}`)
	if err := st1.SetModuleConfig(cfg); err != nil {
		t.Fatal(err)
	}

	code, zipData := postJSONBlob(t, ts1, "/api/export", map[string]any{"password": "export-pass"})
	if code != http.StatusOK {
		t.Fatalf("export status = %d", code)
	}

	st2, _, ts2 := newInstance(t, "vault-two")
	// "a" already exists here, so the import must map old A to this host.
	existingA, err := st2.CreateHost(store.Host{
		Name: "a", Address: "10.9.9.1", Port: 22, Username: "root", AuthMethod: "key",
	})
	if err != nil {
		t.Fatal(err)
	}

	code, out := postImport(t, ts2, zipData, "export-pass", true)
	if code != http.StatusOK {
		t.Fatalf("import status = %d (%v)", code, out)
	}

	var newB store.Host
	for _, h := range st2.ListHosts() {
		if h.Name == "b" {
			newB = h
		}
	}
	if newB.ID == "" {
		t.Fatal("host b was not imported")
	}

	cfg2 := st2.ModuleConfig()
	var kernel struct {
		Hosts map[string]map[string]string `json:"hosts"`
	}
	if err := json.Unmarshal(cfg2["kernel"], &kernel); err != nil {
		t.Fatal(err)
	}
	if _, ok := kernel.Hosts[existingA.ID]; !ok {
		t.Fatalf("kernel config not remapped to existing host: %v", kernel.Hosts)
	}
	if _, ok := kernel.Hosts[hostA.ID]; ok {
		t.Fatalf("kernel config still has the old host id: %v", kernel.Hosts)
	}
	if _, ok := kernel.Hosts["missing"]; ok {
		t.Fatalf("kernel config kept an entry for a host that was not imported")
	}

	var wg struct {
		Hooks      map[string]map[string]json.RawMessage `json:"hooks"`
		Interfaces map[string]map[string]struct {
			Peers []struct {
				HostID string `json:"hostId"`
			} `json:"peers"`
		} `json:"interfaces"`
	}
	if err := json.Unmarshal(cfg2["wireguard"], &wg); err != nil {
		t.Fatal(err)
	}
	if _, ok := wg.Hooks[existingA.ID]; !ok {
		t.Fatalf("wireguard hooks not remapped: %v", wg.Hooks)
	}
	if _, ok := wg.Interfaces[existingA.ID]; !ok {
		t.Fatalf("wireguard interfaces not remapped: %v", wg.Interfaces)
	}
	peers := wg.Interfaces[existingA.ID]["wg0"].Peers
	if len(peers) != 2 {
		t.Fatalf("peers = %+v", peers)
	}
	if peers[0].HostID != newB.ID {
		t.Fatalf("peer host id = %q, want %q", peers[0].HostID, newB.ID)
	}
	if peers[1].HostID != "" {
		t.Fatalf("peer link to a skipped host should be cleared, got %q", peers[1].HostID)
	}
}
