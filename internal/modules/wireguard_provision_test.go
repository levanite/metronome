package modules

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func mustCIDR(t *testing.T, raw string) *net.IPNet {
	t.Helper()
	_, n, err := net.ParseCIDR(raw)
	if err != nil {
		t.Fatalf("bad CIDR %q: %v", raw, err)
	}
	return n
}

func TestValidateProvisionAddress(t *testing.T) {
	networks := []*net.IPNet{mustCIDR(t, "10.1.0.0/24"), mustCIDR(t, "10.2.0.0/24")}
	addr, err := validateProvisionAddress("10.1.0.6/24", networks)
	if err != nil {
		t.Fatalf("valid address rejected: %v", err)
	}
	if addr.CIDR != "10.1.0.6/24" || addr.IP.String() != "10.1.0.6" {
		t.Fatalf("address = %+v", addr)
	}

	for _, raw := range []string{"", "nope", "10.1.0.0/24", "10.1.0.255/24", "10.3.0.6/24", "10.1.0.6/16"} {
		if _, err := validateProvisionAddress(raw, networks); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}

	if _, err := validateProvisionAddress("192.168.10.2/24", nil); err != nil {
		t.Fatalf("address without links rejected: %v", err)
	}

	if _, err := validateProvisionAddress("2001:db8::5/64", nil); err != nil {
		t.Fatalf("valid IPv6 address rejected: %v", err)
	}
	for _, raw := range []string{"::/64", "2001:db8::/64", "2001:db8::/127"} {
		if _, err := validateProvisionAddress(raw, nil); err == nil {
			t.Fatalf("expected IPv6 address %q to be rejected", raw)
		}
	}
}

func TestWGInterfaceNameValidation(t *testing.T) {
	for _, name := range []string{"wg0", "wg-1", "a", "_x", "wg.0"} {
		if !wgIfaceRe.MatchString(name) {
			t.Fatalf("interface %q should be valid", name)
		}
	}
	for _, name := range []string{"", "-x", ".", "..", "a/b", "a b", "abcdefghijklmnop"} {
		if wgIfaceRe.MatchString(name) {
			t.Fatalf("interface %q should be rejected", name)
		}
	}
}

func TestProvisionLockSerializes(t *testing.T) {
	var active, overlapped int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock := lockProvision("host/wg0")
			defer unlock()
			if atomic.AddInt32(&active, 1) > 1 {
				atomic.StoreInt32(&overlapped, 1)
			}
			time.Sleep(time.Millisecond)
			atomic.AddInt32(&active, -1)
		}()
	}
	wg.Wait()
	if overlapped != 0 {
		t.Fatal("provision lock allowed overlapping critical sections")
	}
}

func TestSuggestWGInterfaceDoesNotCollide(t *testing.T) {
	used := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		used = append(used, fmt.Sprintf("wg%d", i))
	}
	if got := suggestWGInterface(used, nil); got != "wg100" {
		t.Fatalf("suggested %q, want wg100", got)
	}
}

func TestWGDiscoveryScriptSurfacesErrors(t *testing.T) {
	for _, marker := range []string{"@@WGERR", "@@IFERR", "ip addr show"} {
		if !strings.Contains(wgScript, marker) {
			t.Fatalf("wg script missing %q", marker)
		}
	}
}

func TestSuggestWGAddress(t *testing.T) {
	results := []HostResult{
		{Interfaces: []WGInterface{{Name: "wg0", Addresses: []string{"10.1.0.1/24"}}}},
		{Interfaces: []WGInterface{{Name: "wg0", Addresses: []string{"10.1.0.5/24"}}}},
	}
	if got := suggestWGAddress(results); got != "10.1.0.2/24" {
		t.Fatalf("suggested = %q, want 10.1.0.2/24", got)
	}
	if got := suggestWGAddress(nil); got != "10.10.0.2/24" {
		t.Fatalf("empty suggested = %q", got)
	}
	small := []HostResult{{Interfaces: []WGInterface{{Name: "wg0", Addresses: []string{"10.9.9.1/30"}}}}}
	if got := suggestWGAddress(small); got != "10.9.9.2/30" {
		t.Fatalf("small subnet suggested = %q, want 10.9.9.2/30", got)
	}
}

func TestRenderWGProvisionConfig(t *testing.T) {
	addr := provisionAddress{IP: net.ParseIP("10.1.0.6"), Net: mustCIDR(t, "10.1.0.0/24"), CIDR: "10.1.0.6/24"}
	config := renderWGProvisionConfig("wg1", addr, 51821, WGHooks{
		PostUp:   []string{"nft -f /etc/nftables.d/90-metronome-wg1.nft"},
		PostDown: []string{"nft delete table inet metronome_wg1"},
	}, []provisionPeer{{
		PublicKey:  "PEERPUBLICKEY",
		AllowedIPs: "10.1.0.1/32",
		Endpoint:   "10.0.0.1:51820",
	}})
	for _, want := range []string{
		"Address = 10.1.0.6/24",
		"ListenPort = 51821",
		"PostUp = wg set %i private-key /etc/wireguard/wg1.key",
		"PostUp = nft -f /etc/nftables.d/90-metronome-wg1.nft",
		"PostDown = nft delete table inet metronome_wg1",
		"PublicKey = PEERPUBLICKEY",
		"AllowedIPs = 10.1.0.1/32",
		"Endpoint = 10.0.0.1:51820",
		"PersistentKeepalive = 25",
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
	if strings.Contains(config, "PrivateKey =") {
		t.Fatalf("private key must not be written to the config:\n%s", config)
	}
}

func TestWGProvisionLinkScriptAppendsPeer(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExecutable(t, filepath.Join(bin, "id"), "#!/bin/sh\necho 0\n")
	writeExecutable(t, filepath.Join(bin, "wg"), `#!/bin/sh
case "$1" in
  show) exit 0 ;;
  set) exit 0 ;;
esac
exit 0
`)
	conf := "[Interface]\nAddress = 10.1.0.1/24\n"
	path := filepath.Join(dir, "wg0.conf")
	if err := os.WriteFile(path, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}

	script := wgProvisionLinkScriptAt(dir, "wg0", "NEWPUB", "10.1.0.6/32")
	run := func() string {
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("link script failed: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := run(); !strings.Contains(out, "@@DONE") {
		t.Fatalf("unexpected output: %s", out)
	}
	run()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if strings.Count(got, "PublicKey = NEWPUB") != 1 {
		t.Fatalf("peer should be appended exactly once:\n%s", got)
	}
	if !strings.Contains(got, "AllowedIPs = 10.1.0.6/32") {
		t.Fatalf("allowed IPs missing:\n%s", got)
	}
}

func TestProvisionScriptsParse(t *testing.T) {
	scripts := map[string]string{
		"status": wgProvisionStatusScript,
		"create": wgProvisionCreateScriptAt("/etc/wireguard", "wg0", "[Interface]\nAddress = 10.1.0.2/24\n"),
		"link":   wgProvisionLinkScriptAt("/etc/wireguard", "wg0", "PUB", "10.1.0.2/32"),
	}
	for name, script := range scripts {
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("%s script failed to parse: %v\n%s", name, err, out)
		}
	}
}

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}
