package modules

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"metronome/internal/store"
)

func TestWireGuardConfigPreservesFieldsWhenHooksSaved(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	seedHost(t, st, "h1")
	pub := strings.Repeat("A", 43) + "="
	if err := saveWireGuardConfig(st, wireguardConfig{
		"h1/wg0": {
			Addresses:      []string{"10.0.0.1/24"},
			PrivateKeyFile: "/etc/wireguard/wg0.key",
			PostUp:         []string{"nft -f x"},
			Peers:          []wgDesiredPeer{{PublicKey: pub}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Same read-modify-write saveWGHooks uses: replace only the hooks.
	if err := st.UpdateModuleConfig("wireguard", func(raw json.RawMessage) (json.RawMessage, error) {
		cfg := parseWireGuardConfig(raw)
		entry := cfg["h1/wg0"]
		entry.PostUp = []string{"nft -f y"}
		cfg["h1/wg0"] = entry
		return json.Marshal(cfg)
	}); err != nil {
		t.Fatal(err)
	}

	got := loadWireGuardConfig(st)["h1/wg0"]
	if len(got.Addresses) != 1 || got.Addresses[0] != "10.0.0.1/24" || got.PrivateKeyFile != "/etc/wireguard/wg0.key" || len(got.Peers) != 1 {
		t.Fatalf("fields were dropped by hook save: %+v", got)
	}
	if len(got.PostUp) != 1 || got.PostUp[0] != "nft -f y" {
		t.Fatalf("hooks not updated: %+v", got)
	}
}

func TestDesiredPeersForMapsManagedPeers(t *testing.T) {
	pub := strings.Repeat("A", 43) + "="
	byKey := map[string]wgIfaceRef{pub: {HostID: "h2", Interface: "wg0"}}
	iface := WGInterface{Peers: []WGPeer{{
		PublicKey:           pub,
		AllowedIPs:          "10.0.0.2/32, fd00::2/128",
		Endpoint:            "192.168.1.2:51820",
		PersistentKeepalive: "every 25 seconds",
	}}}

	peers := desiredPeersFor(iface, byKey)
	if len(peers) != 1 {
		t.Fatalf("peers = %+v", peers)
	}
	p := peers[0]
	if p.HostID != "h2" || p.Interface != "wg0" {
		t.Fatalf("managed reference missing: %+v", p)
	}
	if len(p.AllowedIPs) != 2 || p.AllowedIPs[0] != "10.0.0.2/32" || p.AllowedIPs[1] != "fd00::2/128" {
		t.Fatalf("allowed IPs = %v", p.AllowedIPs)
	}
	if p.PersistentKeepalive != 25 {
		t.Fatalf("keepalive = %d", p.PersistentKeepalive)
	}
}

func TestMergeDesiredPeersKeepsExisting(t *testing.T) {
	dst := wgDesiredInterface{Peers: []wgDesiredPeer{{
		PublicKey:  "a",
		AllowedIPs: []string{"10.0.0.1/32"},
	}}}
	added, conflicts := mergeDesiredPeers(&dst, []wgDesiredPeer{
		{PublicKey: "a", AllowedIPs: []string{"10.0.0.9/32"}},
		{PublicKey: "b", AllowedIPs: []string{"10.0.0.2/32"}},
	})
	if added != 1 || len(conflicts) != 1 {
		t.Fatalf("added=%d conflicts=%d", added, len(conflicts))
	}
	if len(dst.Peers) != 2 {
		t.Fatalf("peers = %+v", dst.Peers)
	}
	if dst.Peers[0].AllowedIPs[0] != "10.0.0.1/32" {
		t.Fatalf("existing peer was overwritten: %+v", dst.Peers[0])
	}
}

func TestWGExternalizeRefusesDifferentKey(t *testing.T) {
	dir := t.TempDir()
	inline := strings.Repeat("A", 43) + "="
	existing := strings.Repeat("C", 43) + "="
	conf := "[Interface]\nPrivateKey = " + inline + "\nAddress = 10.0.0.1/24\n"
	confPath := filepath.Join(dir, "wg0.conf")
	if err := os.WriteFile(confPath, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "wg0.key")
	if err := os.WriteFile(keyPath, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	script := wgExternalizeScript(dir, "wg0", keyPath)
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err == nil {
		t.Fatalf("expected refusal, output: %s", out)
	}
	if !strings.Contains(string(out), "refusing to overwrite") {
		t.Fatalf("missing refusal message: %s", out)
	}
	gotKey, _ := os.ReadFile(keyPath)
	if strings.TrimSpace(string(gotKey)) != existing {
		t.Fatalf("existing key was overwritten: %q", gotKey)
	}
	gotConf, _ := os.ReadFile(confPath)
	if !strings.Contains(string(gotConf), "PrivateKey = "+inline) {
		t.Fatalf("config was not restored: %s", gotConf)
	}
}

func TestMergeDesiredPeersRefreshesEndpoint(t *testing.T) {
	dst := wgDesiredInterface{Peers: []wgDesiredPeer{{
		PublicKey:  "K",
		Endpoint:   "203.0.113.5:51820",
		AllowedIPs: []string{"10.0.0.2/32"},
	}}}
	added, conflicts := mergeDesiredPeers(&dst, []wgDesiredPeer{{
		PublicKey:  "K",
		Endpoint:   "vpn.example.com:51820",
		AllowedIPs: []string{"10.0.0.2/32"},
	}})
	if added != 0 || len(conflicts) != 0 {
		t.Fatalf("added=%d conflicts=%v", added, conflicts)
	}
	if dst.Peers[0].Endpoint != "vpn.example.com:51820" {
		t.Fatalf("endpoint = %q", dst.Peers[0].Endpoint)
	}
}

func TestWGInterfaceKeyMode(t *testing.T) {
	if mode, _, _ := wgInterfaceKeyMode(WGInterface{}); mode != "readonly" {
		t.Fatalf("no-config mode = %q", mode)
	}
	conf := "/etc/wireguard/wg0.conf"
	if mode, _, _ := wgInterfaceKeyMode(WGInterface{ConfigFile: conf}); mode != "inline" {
		t.Fatalf("empty key mode = %q", mode)
	}
	file := &WGKeyFile{Path: "/etc/wireguard/wg0.key", Exists: true, Regular: true, RootOnly: true}
	if mode, path, warning := wgInterfaceKeyMode(WGInterface{ConfigFile: conf, KeyFile: file}); mode != "file" || path != file.Path || warning != "" {
		t.Fatalf("file mode = %q %q %q", mode, path, warning)
	}
	if mode, _, _ := wgInterfaceKeyMode(WGInterface{ConfigFile: conf, KeyHook: "wg set %i private-key /etc/wireguard/priv.key"}); mode != "external" {
		t.Fatalf("hook mode = %q", mode)
	}
}

func TestWGExternalizeScript(t *testing.T) {
	dir := t.TempDir()
	key := strings.Repeat("A", 43) + "="
	peer := strings.Repeat("B", 43) + "="
	conf := "[Interface]\nPrivateKey = " + key + "\nAddress = 10.0.0.1/24\nListenPort = 51820\n\n[Peer]\nPublicKey = " + peer + "\nAllowedIPs = 10.0.0.2/32\n"
	confPath := filepath.Join(dir, "wg0.conf")
	if err := os.WriteFile(confPath, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}

	keyPath := filepath.Join(dir, "wg0.key")
	script := wgExternalizeScript(dir, "wg0", keyPath)
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("script: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "@@OK") {
		t.Fatalf("missing marker: %s", out)
	}

	gotKey, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(gotKey)) != key {
		t.Fatalf("key mismatch: %q", gotKey)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key mode = %o", info.Mode().Perm())
	}

	gotConf, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(gotConf)
	if strings.Contains(text, "PrivateKey") {
		t.Fatalf("PrivateKey still present:\n%s", text)
	}
	if !strings.Contains(text, "PostUp = wg set %i private-key "+keyPath) {
		t.Fatalf("key hook missing:\n%s", text)
	}
	if !strings.Contains(text, "AllowedIPs = 10.0.0.2/32") {
		t.Fatalf("peer dropped:\n%s", text)
	}
}
