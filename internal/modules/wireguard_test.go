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

func TestParseWGShowAll(t *testing.T) {
	out := `interface: wg0
  public key: HUBPUBKEY
  private key: (hidden)
  listening port: 51820

peer: SPOKE1
  preshared key: (hidden)
  endpoint: 1.2.3.4:1111
  allowed ips: 10.0.0.2/32
  latest handshake: 1 minute ago
  transfer: 1.2 KiB received, 3.4 KiB sent
  persistent keepalive: every 25 seconds
`
	ifaces := parseWGShowAll(redactSecrets(out))
	if len(ifaces) != 1 {
		t.Fatalf("interfaces = %d", len(ifaces))
	}
	got := ifaces[0]
	if got.Name != "wg0" || got.PublicKey != "HUBPUBKEY" || got.ListenPort != 51820 {
		t.Fatalf("interface = %+v", got)
	}
	if len(got.Peers) != 1 {
		t.Fatalf("peers = %d", len(got.Peers))
	}
	peer := got.Peers[0]
	if peer.PublicKey != "SPOKE1" || peer.Endpoint != "1.2.3.4:1111" || peer.AllowedIPs != "10.0.0.2/32" {
		t.Fatalf("peer = %+v", peer)
	}
}

func TestRedactNeverExposesSecrets(t *testing.T) {
	out := "interface: wg0\n  public key: PUB\n  private key: LEAKED_PRIVATE\npeer: PEER\n  preshared key: LEAKED_PSK\n"
	redacted := redactSecrets(out)
	if strings.Contains(redacted, "LEAKED_PRIVATE") || strings.Contains(redacted, "LEAKED_PSK") {
		t.Fatal("secrets were not redacted")
	}
	body, err := json.Marshal(parseWGShowAll(redacted))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "LEAKED") {
		t.Fatalf("secret leaked into parsed output: %s", body)
	}
}

func TestWGScriptRunsInterfaceDiscovery(t *testing.T) {
	if strings.Contains(wgScript, `echo "$WG" show interfaces`) {
		t.Fatal("interface discovery must run wg, not echo the command")
	}
}

func hostWith(name string, ifaces ...WGInterface) HostResult {
	return HostResult{HostName: name, OK: true, WGAvailable: true, Interfaces: ifaces}
}

func TestInferTopologyStar(t *testing.T) {
	hosts := []HostResult{
		hostWith("hub", WGInterface{PublicKey: "H", Peers: []WGPeer{{PublicKey: "S1"}, {PublicKey: "S2"}}}),
		hostWith("s1", WGInterface{PublicKey: "S1", Peers: []WGPeer{{PublicKey: "H"}}}),
		hostWith("s2", WGInterface{PublicKey: "S2", Peers: []WGPeer{{PublicKey: "H"}}}),
	}
	topo := InferTopology(hosts)
	if topo.Kind != "star" || topo.Confidence != "high" {
		t.Fatalf("topology = %+v", topo)
	}
	if len(topo.Nodes) != 3 || len(topo.Links) != 2 {
		t.Fatalf("nodes/links = %d/%d", len(topo.Nodes), len(topo.Links))
	}
}

func TestInferTopologyMesh(t *testing.T) {
	hosts := []HostResult{
		hostWith("a", WGInterface{PublicKey: "A", Peers: []WGPeer{{PublicKey: "B"}, {PublicKey: "C"}}}),
		hostWith("b", WGInterface{PublicKey: "B", Peers: []WGPeer{{PublicKey: "A"}, {PublicKey: "C"}}}),
		hostWith("c", WGInterface{PublicKey: "C", Peers: []WGPeer{{PublicKey: "A"}, {PublicKey: "B"}}}),
	}
	topo := InferTopology(hosts)
	if topo.Kind != "mesh" || topo.Confidence != "high" {
		t.Fatalf("topology = %+v", topo)
	}
	if len(topo.Links) != 3 {
		t.Fatalf("links = %d, want 3", len(topo.Links))
	}
}

func TestInferTopologyExternalPeer(t *testing.T) {
	hosts := []HostResult{
		hostWith("hub", WGInterface{PublicKey: "HUB", Peers: []WGPeer{{PublicKey: "PHONE", AllowedIPs: "10.9.0.50/32", Endpoint: "1.2.3.4:51820"}}}),
	}
	topo := InferTopology(hosts)
	if topo.ExternalNodes != 1 {
		t.Fatalf("externalNodes = %d", topo.ExternalNodes)
	}
	found := false
	for _, n := range topo.Nodes {
		if n.External && n.Label == "10.9.0.50" {
			found = true
			if n.Endpoint != "1.2.3.4:51820" || n.AllowedIPs != "10.9.0.50/32" {
				t.Fatalf("external node fields = %+v", n)
			}
		}
	}
	if !found {
		t.Fatalf("external node not found: %+v", topo.Nodes)
	}
	if len(topo.Links) != 1 || topo.Links[0].Via != "key" {
		t.Fatalf("links = %+v", topo.Links)
	}
}

func TestInferTopologyIPLink(t *testing.T) {
	hosts := []HostResult{
		{
			HostID: "1", HostName: "a", Address: "10.0.0.1", OK: true,
			Interfaces: []WGInterface{{
				Name: "wg0", PublicKey: "A", Addresses: []string{"10.9.0.1/24"},
				Peers: []WGPeer{{PublicKey: "DIFFERENT", AllowedIPs: "10.0.0.2/32"}},
			}},
		},
		{
			HostID: "2", HostName: "b", Address: "10.0.0.2", OK: true,
			Interfaces: []WGInterface{{Name: "wg0", PublicKey: "B", Addresses: []string{"10.9.0.2/24"}}},
		},
	}
	topo := InferTopology(hosts)
	found := false
	for _, l := range topo.Links {
		if ((l.From == "A" && l.To == "B") || (l.From == "B" && l.To == "A")) && l.Via == "ip" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected an IP-based link, got %+v", topo.Links)
	}
}

func TestInferTopologyUnknownWhenEmpty(t *testing.T) {
	topo := InferTopology(nil)
	if topo.Kind != "unknown" {
		t.Fatalf("topology = %+v", topo)
	}
	if topo.Nodes == nil || topo.Links == nil {
		t.Fatal("nodes/links should be empty slices, not nil")
	}
}

func TestDetectLocalIPsSkipsVirtualAndWG(t *testing.T) {
	addrs := map[string][]string{
		"lo":       {"127.0.0.1/8"},
		"wg0":      {"10.1.0.1/32"},
		"eth0":     {"192.168.1.50/24", "fe80::1/64"},
		"docker0":  {"172.17.0.1/16"},
		"veth1234": {"169.254.1.1/16"},
	}
	got := detectLocalIPs(addrs, map[string]bool{"wg0": true})
	if len(got) != 1 || got[0] != "192.168.1.50" {
		t.Fatalf("local IPs = %v", got)
	}
}

func TestInferTopologyUsesLocalIP(t *testing.T) {
	hosts := []HostResult{{
		HostID: "1", HostName: "h", Address: "10.1.0.1",
		LocalIPs:   []string{"192.168.1.50"},
		Interfaces: []WGInterface{{Name: "wg0", PublicKey: "H", Addresses: []string{"10.1.0.1/32"}}},
	}}
	topo := InferTopology(hosts)
	if len(topo.Nodes) != 1 {
		t.Fatalf("nodes = %d", len(topo.Nodes))
	}
	n := topo.Nodes[0]
	if n.Address != "192.168.1.50" || n.ManagementAddress != "10.1.0.1" {
		t.Fatalf("node = %+v", n)
	}
	if len(n.WGAddresses) != 1 || n.WGAddresses[0] != "10.1.0.1" {
		t.Fatalf("wg addresses = %v", n.WGAddresses)
	}
}

func TestParseWGPeerEndpoints(t *testing.T) {
	raw := `@@PEERIFACE wg0
[Peer]
PublicKey = ABC=
Endpoint = vpn.example.com:51820
[Peer]
PublicKey = DEF=
Endpoint = 203.0.113.5:51820
@@PEERIFACE wg1
[Peer]
PublicKey = GHI=
`
	eps := parseWGPeerEndpoints(raw)
	if eps["wg0"]["ABC="] != "vpn.example.com:51820" {
		t.Fatalf("literal endpoint = %q", eps["wg0"]["ABC="])
	}
	if eps["wg0"]["DEF="] != "203.0.113.5:51820" {
		t.Fatalf("ip endpoint = %q", eps["wg0"]["DEF="])
	}
	if _, ok := eps["wg1"]["GHI="]; ok {
		t.Fatal("peer without an endpoint should be absent")
	}
}

func TestParseWGShowAllEndpointNone(t *testing.T) {
	ifaces := parseWGShowAll("interface: wg0\n  public key: X\n  listening port: 1\n\npeer: Y\n  endpoint: (none)\n  allowed ips: 10.0.0.2/32\n")
	if len(ifaces) != 1 || len(ifaces[0].Peers) != 1 {
		t.Fatalf("interfaces = %+v", ifaces)
	}
	if ifaces[0].Peers[0].Endpoint != "" {
		t.Fatalf("(none) endpoint = %q", ifaces[0].Peers[0].Endpoint)
	}
}

func TestParseWGHooks(t *testing.T) {
	raw := `@@IFACE wg0
PostUp = nft -f /a.nft
PostUp = sysctl -w net.ipv4.ip_forward=1
PostDown = nft delete table inet metronome_wg0
@@IFACE wg1
PostUp = true
`
	hooks := parseWGHooks(raw)
	if len(hooks["wg0"].PostUp) != 2 || len(hooks["wg0"].PostDown) != 1 {
		t.Fatalf("wg0 hooks = %+v", hooks["wg0"])
	}
	if hooks["wg0"].PostUp[0] != "nft -f /a.nft" || hooks["wg0"].PostDown[0] != "nft delete table inet metronome_wg0" {
		t.Fatalf("wg0 hooks = %+v", hooks["wg0"])
	}
	if len(hooks["wg1"].PostUp) != 1 || len(hooks["wg1"].PostDown) != 0 {
		t.Fatalf("wg1 hooks = %+v", hooks["wg1"])
	}
}

func TestValidateHookLines(t *testing.T) {
	if err := validateHookLines([]string{"nft -f /a.nft"}); err != nil {
		t.Fatalf("valid hooks rejected: %v", err)
	}
	if err := validateHookLines([]string{"bad\nline"}); err == nil {
		t.Fatal("expected newline to be rejected")
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = "true"
	}
	if err := validateHookLines(many); err == nil {
		t.Fatal("expected too many lines to be rejected")
	}
}

func TestFindWGKeyHook(t *testing.T) {
	line, path, ok := findWGKeyHook([]string{
		"nft -f /a.nft",
		"wg set %i private-key /etc/wireguard/priv.key",
	})
	if !ok || path != "/etc/wireguard/priv.key" || line != "wg set %i private-key /etc/wireguard/priv.key" {
		t.Fatalf("got %q %q %v", line, path, ok)
	}

	_, path, ok = findWGKeyHook([]string{"PostUp = /usr/bin/wg set wg0 private-key \"/etc/wireguard/priv key\""})
	if !ok || path != "/etc/wireguard/priv key" {
		t.Fatalf("quoted path = %q (ok=%v)", path, ok)
	}

	if _, _, ok := findWGKeyHook([]string{"sysctl -w net.ipv4.ip_forward=1"}); ok {
		t.Fatal("non-key hook matched")
	}
}

func TestIsPlainKeyPath(t *testing.T) {
	valid := []string{"/etc/wireguard/priv.key", "/run/secrets/wg0+key"}
	for _, p := range valid {
		if !isPlainKeyPath(p) {
			t.Fatalf("valid path rejected: %q", p)
		}
	}
	invalid := []string{"relative.key", "/etc/wire guard.key", "/etc/$secret.key", "/etc/<(cmd)", "/etc/*.key", ""}
	for _, p := range invalid {
		if isPlainKeyPath(p) {
			t.Fatalf("dynamic/unsafe path accepted: %q", p)
		}
	}
}

func TestFilterWGKeyHooks(t *testing.T) {
	out := filterWGKeyHooks([]string{"nft -f /a.nft", "wg set %i private-key /etc/wireguard/priv.key", "true"})
	if len(out) != 2 || out[0] != "nft -f /a.nft" || out[1] != "true" {
		t.Fatalf("filtered hooks = %v", out)
	}
}

func TestParseKeyFileStats(t *testing.T) {
	raw := `@@KEY /etc/wireguard/priv.key
@@STAT 600 0 0 32
@@KEY /etc/wireguard/loose.key
@@STAT 644 0 0 32
@@KEY /etc/wireguard/user.key
@@STAT 600 1000 1000 32
@@KEY /etc/wireguard/missing.key
@@STAT missing
@@KEY /etc/wireguard/dyn.key
@@STAT unknown
`
	stats := parseKeyFileStats(raw)
	if kf := stats["/etc/wireguard/priv.key"]; !kf.Exists || !kf.RootOnly || kf.Mode != "600" {
		t.Fatalf("root-only key = %+v", kf)
	}
	if kf := stats["/etc/wireguard/loose.key"]; !kf.Exists || kf.RootOnly {
		t.Fatalf("loose key = %+v", kf)
	}
	if kf := stats["/etc/wireguard/user.key"]; !kf.Exists || kf.RootOnly || kf.UID != 1000 {
		t.Fatalf("user key = %+v", kf)
	}
	if kf := stats["/etc/wireguard/missing.key"]; kf.Exists || kf.Error == "" {
		t.Fatalf("missing key = %+v", kf)
	}
	if kf := stats["/etc/wireguard/dyn.key"]; kf.Error == "" {
		t.Fatalf("unknown stat = %+v", kf)
	}
}

func TestWGConfigPersistence(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.ModuleConfig()
	cfg["other"] = json.RawMessage(`{"keep":true}`)
	if err := st.SetModuleConfig(cfg); err != nil {
		t.Fatal(err)
	}
	seedHost(t, st, "h1")

	if err := saveWireGuardConfig(st, wireguardConfig{
		"h1/wg0": {PostUp: []string{"a"}, PostDown: []string{"b"}},
	}); err != nil {
		t.Fatal(err)
	}
	got := loadWireGuardConfig(st)["h1/wg0"]
	if len(got.PostUp) != 1 || got.PostUp[0] != "a" || len(got.PostDown) != 1 || got.PostDown[0] != "b" {
		t.Fatalf("hooks = %+v", got)
	}
	if string(st.ModuleConfig()["other"]) != `{"keep":true}` {
		t.Fatalf("unrelated module config was clobbered")
	}
}

func TestLegacyWireGuardConfigRejected(t *testing.T) {
	raw := json.RawMessage(`{
		"hooks":{"h1":{"wg0":{"postUp":["nft -f x"]}}},
		"interfaces":{"h1":{"wg0":{"addresses":["10.0.0.1/24"]}}}
	}`)
	if _, err := decodeWireGuardConfig(raw); err == nil {
		t.Fatal("legacy shape must be rejected")
	}
}

func TestWGHooksScriptRewritesOnlyHooks(t *testing.T) {
	dir := t.TempDir()
	conf := `[Interface]
PrivateKey = SUPERSECRETKEY
Address = 10.1.0.1/24
PostUp = old up
PostUp = wg set %i private-key /etc/wireguard/priv.key
PostDown = old down

[Peer]
PublicKey = PEERPUB
AllowedIPs = 10.1.0.2/32
PostUp = peer-level-hook
`
	path := filepath.Join(dir, "wg0.conf")
	if err := os.WriteFile(path, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}

	script := wgHooksScriptAt(dir, "wg0", WGHooks{
		PostUp:   []string{"nft -f /etc/nftables.d/90-metronome-wg0.nft"},
		PostDown: []string{"nft delete table inet metronome_wg0 2>/dev/null || true"},
	})
	// Stand in for wg-quick, which derives the interface name from the config
	// file name. A temp file that is not <iface>.conf must be rejected.
	binDir := t.TempDir()
	stub := "#!/bin/sh\n" +
		"case \"$2\" in\n" +
		"  */wg0.conf) echo \"$2\" > \"$WG_STRIP_LOG\"; exit 0 ;;\n" +
		"  *) echo \"bad interface name: $2\" >&2; exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(binDir, "wg-quick"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	stripLog := filepath.Join(t.TempDir(), "strip.log")
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"WG_STRIP_LOG="+stripLog,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("script failed: %v\n%s", err, out)
	}
	stripArg, err := os.ReadFile(stripLog)
	if err != nil || strings.TrimSpace(string(stripArg)) == "" {
		t.Fatalf("wg-quick was not called on the temp config: %v", err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, "wg0.conf.d.*")); len(leftovers) != 0 {
		t.Fatalf("temp validation dir was not cleaned up: %v", leftovers)
	}
	if strings.Contains(string(out), "SUPERSECRETKEY") {
		t.Fatal("private key leaked to stdout")
	}
	if !strings.Contains(string(out), "saved") {
		t.Fatalf("unexpected output: %s", out)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, "PrivateKey = SUPERSECRETKEY") {
		t.Fatalf("private key not preserved:\n%s", got)
	}
	if !strings.Contains(got, "[Peer]") || !strings.Contains(got, "AllowedIPs = 10.1.0.2/32") {
		t.Fatalf("peer section not preserved:\n%s", got)
	}
	if strings.Contains(got, "old up") || strings.Contains(got, "old down") || strings.Contains(got, "peer-level-hook") {
		t.Fatalf("old hooks were not removed:\n%s", got)
	}
	if !strings.Contains(got, "PostUp = nft -f /etc/nftables.d/90-metronome-wg0.nft") {
		t.Fatalf("new PostUp missing:\n%s", got)
	}
	if !strings.Contains(got, "PostDown = nft delete table inet metronome_wg0") {
		t.Fatalf("new PostDown missing:\n%s", got)
	}
	if n := strings.Count(got, "PostUp = wg set %i private-key /etc/wireguard/priv.key"); n != 1 {
		t.Fatalf("private-key loader should be preserved exactly once, got %d:\n%s", n, got)
	}
	if strings.Index(got, "PostUp = nft") < strings.Index(got, "[Interface]") {
		t.Fatalf("hooks not inside the interface section:\n%s", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
}
