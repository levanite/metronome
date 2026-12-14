package modules

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/remote"
	"metronome/internal/store"
)

const (
	wgDir         = "/etc/wireguard"
	wgDefaultPort = 51820
)

var wgPubKeyRe = regexp.MustCompile(`^[A-Za-z0-9+/]{43}=$`)

// ProvisionReach is the result of pinging one address from the target host.
type ProvisionReach struct {
	IP string `json:"ip"`
	OK bool   `json:"ok"`
}

// ProvisionLink is another host the user can link the new interface to.
type ProvisionLink struct {
	HostID       string           `json:"hostId"`
	HostName     string           `json:"hostName"`
	Address      string           `json:"address"`
	LocalIPs     []string         `json:"localIPs"`
	WGAddresses  []string         `json:"wgAddresses"`
	HasWireGuard bool             `json:"hasWireGuard"`
	Error        string           `json:"error,omitempty"`
	Reachable    []ProvisionReach `json:"reachable"`
}

// ProvisionTarget describes a host before it is provisioned.
type ProvisionTarget struct {
	Error              string          `json:"error,omitempty"`
	WGAvailable        bool            `json:"wgAvailable"`
	WGQuickAvailable   bool            `json:"wgQuickAvailable"`
	ExistingConfigs    []string        `json:"existingConfigs"`
	Interfaces         []WGInterface   `json:"interfaces"`
	LocalIPs           []string        `json:"localIPs"`
	SuggestedInterface string          `json:"suggestedInterface"`
	SuggestedAddress   string          `json:"suggestedAddress"`
	SuggestedPort      int             `json:"suggestedPort"`
	ReachabilityError  string          `json:"reachabilityError,omitempty"`
	Links              []ProvisionLink `json:"links"`
}

type ProvisionLinkResult struct {
	HostID   string `json:"hostId"`
	HostName string `json:"hostName"`
	OK       bool   `json:"ok"`
	Warning  string `json:"warning,omitempty"`
	Error    string `json:"error,omitempty"`
}

// ProvisionResult reports the created interface and link outcomes.
type ProvisionResult struct {
	Interface         string                `json:"interface"`
	Links             []ProvisionLinkResult `json:"links"`
	DesiredStateError string                `json:"desiredStateError,omitempty"`
}

type provisionStatus struct {
	WG      bool
	Quick   bool
	Configs []string
}

type provisionAddress struct {
	IP   net.IP
	Net  *net.IPNet
	CIDR string
}

type provisionPeer struct {
	HostID     string
	HostName   string
	Interface  string
	PublicKey  string
	ListenPort int
	AllowedIPs string
	Endpoint   string
	Networks   []*net.IPNet
	Warning    string
}

const wgProvisionStatusScript = `echo @@WG
if command -v wg >/dev/null 2>&1; then echo yes; else echo no; fi
echo @@QUICK
if command -v wg-quick >/dev/null 2>&1; then echo yes; else echo no; fi
echo @@CONFIGS
for f in /etc/wireguard/*.conf; do [ -e "$f" ] && echo "${f##*/}"; done
echo @@END
`

func wgProvisionStatus(t remote.Target) (provisionStatus, error) {
	out, err := remote.Run(t, wgProvisionStatusScript)
	if err != nil {
		return provisionStatus{}, err
	}
	sections := splitSections(out)
	st := provisionStatus{
		WG:      strings.TrimSpace(sections["@@WG"]) == "yes",
		Quick:   strings.TrimSpace(sections["@@QUICK"]) == "yes",
		Configs: []string{},
	}
	for _, line := range strings.Split(sections["@@CONFIGS"], "\n") {
		if line = strings.TrimSpace(line); line != "" {
			st.Configs = append(st.Configs, line)
		}
	}
	sort.Strings(st.Configs)
	return st, nil
}

// provisionTarget inspects a host, lists possible link targets, and tests
// reachability from the target to the other hosts' management and local IPs.
func provisionTarget(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	if hostID == "" {
		return nil, apperr.New(400, "host is required")
	}
	host, ok := ctx.Store.GetHost(hostID)
	if !ok {
		return nil, apperr.New(404, "host not found")
	}
	target, err := sshTarget(host, ctx.Store, ctx.Vault)
	if err != nil {
		return nil, apperr.New(400, "%v", err)
	}

	status, err := wgProvisionStatus(target)
	if err != nil {
		return nil, apperr.New(502, "check WireGuard tools failed: %v", err)
	}
	disc := discoverHost(host, ctx.Store, ctx.Vault)

	otherHosts := []store.Host{}
	for _, h := range ctx.Store.ListHosts() {
		if h.ID != host.ID {
			otherHosts = append(otherHosts, h)
		}
	}
	otherResults := scanHosts(otherHosts, 6, func(h store.Host) HostResult {
		return discoverHost(h, ctx.Store, ctx.Vault)
	})

	res := ProvisionTarget{
		Error:            disc.Error,
		WGAvailable:      status.WG,
		WGQuickAvailable: status.Quick,
		ExistingConfigs:  status.Configs,
		Interfaces:       nonNil(disc.Interfaces),
		LocalIPs:         nonNil(disc.LocalIPs),
		Links:            []ProvisionLink{},
	}
	res.SuggestedInterface = suggestWGInterface(status.Configs, disc.Interfaces)
	res.SuggestedPort = suggestWGPort(disc.Interfaces)
	res.SuggestedAddress = suggestWGAddress(append([]HostResult{disc}, otherResults...))

	for i, h := range otherHosts {
		r := otherResults[i]
		link := ProvisionLink{
			HostID:      h.ID,
			HostName:    h.Name,
			Address:     h.Address,
			LocalIPs:    nonNil(r.LocalIPs),
			WGAddresses: []string{},
			Error:       r.Error,
			Reachable:   []ProvisionReach{},
		}
		for _, iface := range r.Interfaces {
			if iface.PublicKey == "" || len(iface.Addresses) == 0 {
				continue
			}
			link.HasWireGuard = true
			link.WGAddresses = nonNil(iface.Addresses)
			break
		}
		res.Links = append(res.Links, link)
	}

	rr := reachHosts(target, otherHosts, otherResults, excludeIPs(host.Address, res.LocalIPs))
	res.ReachabilityError = rr.Err
	for i := range res.Links {
		res.Links[i].Reachable = rr.Reach[i]
	}
	return res, nil
}

// provisionLocks serializes creation per host+interface so two requests cannot
// share the rollback trap and delete the winner's config and key.
var provisionLocks sync.Map

func lockProvision(key string) func() {
	value, _ := provisionLocks.LoadOrStore(key, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// provisionWG creates a new interface on the target and links it to the
// selected hosts. It never overwrites an existing config or key.
func provisionWG(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	iface, _ := input["interface"].(string)
	addressRaw, _ := input["address"].(string)
	linkIDs := uniqueStrings(stringList(input["linkTo"]))
	listenPort := intInput(input["listenPort"], wgDefaultPort)

	if hostID == "" {
		return nil, apperr.New(400, "host is required")
	}
	if !wgIfaceRe.MatchString(iface) {
		return nil, apperr.New(400, "invalid interface name")
	}
	unlock := lockProvision(hostID + "/" + iface)
	defer unlock()
	if listenPort < 1 || listenPort > 65535 {
		return nil, apperr.New(400, "listen port must be between 1 and 65535")
	}
	hooks, err := hooksFromInput(input)
	if err != nil {
		return nil, err
	}

	host, ok := ctx.Store.GetHost(hostID)
	if !ok {
		return nil, apperr.New(404, "host not found")
	}
	target, err := sshTarget(host, ctx.Store, ctx.Vault)
	if err != nil {
		return nil, apperr.New(400, "%v", err)
	}
	ctx.report("Checking WireGuard on "+host.Name, 0, 0)
	status, err := wgProvisionStatus(target)
	if err != nil {
		return nil, apperr.New(502, "check target failed: %v", err)
	}
	if !status.WG || !status.Quick {
		return nil, apperr.New(409, "wireguard-tools (wg and wg-quick) is required on the target")
	}
	if hasConfig(status.Configs, iface) {
		return nil, apperr.New(409, "config %s.conf already exists on the target", iface)
	}

	allHosts := ctx.Store.ListHosts()
	ctx.report(fmt.Sprintf("Discovering WireGuard on %d host(s)", len(allHosts)), 0, 0)
	allResults := scanHosts(allHosts, 6, func(h store.Host) HostResult {
		return discoverHost(h, ctx.Store, ctx.Vault)
	})
	byID := map[string]HostResult{}
	hostsByID := map[string]store.Host{}
	for i, h := range allHosts {
		byID[h.ID] = allResults[i]
		hostsByID[h.ID] = h
	}
	targetRes, ok := byID[hostID]
	if !ok {
		return nil, apperr.New(404, "host not found")
	}
	if hasInterface(targetRes.Interfaces, iface) {
		return nil, apperr.New(409, "interface %s is already active on the target", iface)
	}
	if portInUse(targetRes.Interfaces, listenPort) {
		return nil, apperr.New(409, "listen port %d is already used on the target", listenPort)
	}

	linkHosts := []store.Host{}
	linkResults := []HostResult{}
	for _, id := range linkIDs {
		if id == hostID {
			return nil, apperr.New(400, "cannot link a host to itself")
		}
		h, ok := hostsByID[id]
		if !ok {
			return nil, apperr.New(404, "link host not found")
		}
		r := byID[id]
		if chooseLinkInterface(r, nil).Name == "" {
			return nil, apperr.New(400, "host %s has no active WireGuard interface", h.Name)
		}
		linkHosts = append(linkHosts, h)
		linkResults = append(linkResults, r)
	}

	allNetworks := []*net.IPNet{}
	for _, r := range linkResults {
		for _, iface := range r.Interfaces {
			if iface.PublicKey == "" {
				continue
			}
			_, nets := ifaceAddrs(iface)
			for _, n := range nets {
				if usableSubnet(n) {
					allNetworks = append(allNetworks, n)
				}
			}
		}
	}
	addr, err := validateProvisionAddress(addressRaw, allNetworks)
	if err != nil {
		return nil, err
	}
	if addressInUse(allResults, addr.IP) {
		return nil, apperr.New(409, "address %s is already used by a managed host", addr.IP)
	}

	rr := reachHosts(target, linkHosts, linkResults, excludeIPs(host.Address, targetRes.LocalIPs))
	ctx.report("Testing reachability from "+host.Name, 0, 0)

	peers := []provisionPeer{}
	for i, h := range linkHosts {
		iface := chooseLinkInterface(linkResults[i], addr.Net)
		if !wgIfaceRe.MatchString(iface.Name) {
			return nil, apperr.New(400, "host %s has an unsupported WireGuard interface name", h.Name)
		}
		if iface.PublicKey == "" || !wgPubKeyRe.MatchString(iface.PublicKey) {
			return nil, apperr.New(400, "host %s has an invalid WireGuard public key", h.Name)
		}
		allowed, nets := ifaceAddrs(iface)
		port := iface.ListenPort
		if port == 0 {
			port = wgDefaultPort
		}
		endpointHost := h.Address
		warning := ""
		if ip := pickReachable(rr.Candidates[i], rr.OK); ip != "" {
			endpointHost = ip
		} else if rr.Err != "" {
			warning = "could not test reachability; using the management address"
		} else {
			warning = "host was not reachable from the target; using the management address"
		}
		peers = append(peers, provisionPeer{
			HostID:     h.ID,
			HostName:   h.Name,
			Interface:  iface.Name,
			PublicKey:  iface.PublicKey,
			ListenPort: port,
			AllowedIPs: allowed,
			Endpoint:   net.JoinHostPort(endpointHost, strconv.Itoa(port)),
			Networks:   nets,
			Warning:    warning,
		})
	}

	config := renderWGProvisionConfig(iface, addr, listenPort, hooks, peers)
	ctx.report("Creating "+iface+" on "+host.Name, 0, 0)
	out, err := remote.RunTimeout(target, wgProvisionCreateScriptAt(wgDir, iface, config), 90*time.Second)
	if err != nil {
		return nil, apperr.New(502, "provision failed: %v", err)
	}
	pub := markerValue(out, "@@PUB")
	if !wgPubKeyRe.MatchString(pub) {
		return nil, apperr.New(502, "provision succeeded but the public key was not reported")
	}
	if !strings.Contains(out, "@@DONE") {
		return nil, apperr.New(502, "host did not confirm the interface creation")
	}

	linkOut := []ProvisionLinkResult{}
	ctx.report(fmt.Sprintf("Linking %d peer(s)", len(peers)), 0, len(peers))
	for i, peer := range peers {
		linkTarget, err := sshTarget(hostsByID[peer.HostID], ctx.Store, ctx.Vault)
		if err != nil {
			linkOut = append(linkOut, ProvisionLinkResult{HostID: peer.HostID, HostName: peer.HostName, Error: err.Error()})
			ctx.report("Link failed: "+peer.HostName, i+1, len(peers))
			continue
		}
		script := wgProvisionLinkScriptAt(wgDir, peer.Interface, pub, hostRoute(addr.IP))
		out, err := remote.RunTimeout(linkTarget, script, 45*time.Second)
		result := ProvisionLinkResult{HostID: peer.HostID, HostName: peer.HostName}
		if err != nil {
			result.Error = strings.TrimSpace(err.Error())
		} else if !strings.Contains(out, "@@DONE") && !strings.Contains(out, "@@LIVEONLY") &&
			!strings.Contains(out, "@@NOTRUNNING") && !strings.Contains(out, "@@EXISTS") &&
			!strings.Contains(out, "@@EXISTSCONFIG") {
			result.Error = "host did not confirm the link update"
		} else {
			result.OK = true
			switch {
			case strings.Contains(out, "@@LIVEONLY"):
				result.Warning = "peer applied live; no config file was found"
			case strings.Contains(out, "@@NOTRUNNING"):
				result.Warning = "peer added to config; the interface is not running"
			case strings.Contains(out, "@@EXISTS"):
				result.Warning = "peer was already linked"
			}
		}
		linkOut = append(linkOut, result)
		if result.OK {
			ctx.report("Linked "+peer.HostName, i+1, len(peers))
		} else {
			ctx.report("Link failed: "+peer.HostName, i+1, len(peers))
		}
	}

	_ = ctx.Store.Audit("wireguard.provision", host.Name+"/"+iface, addr.CIDR, "system")
	if _, err := adoptWG(ctx, map[string]any{
		"hostId":         hostID,
		"interface":      iface,
		"externalizeKey": false,
	}); err != nil {
		return nil, apperr.New(502, "interface was created but could not be verified: %v", err)
	}
	return ProvisionResult{
		Interface: iface,
		Links:     linkOut,
	}, nil
}

func validateProvisionAddress(raw string, networks []*net.IPNet) (provisionAddress, error) {
	raw = strings.TrimSpace(raw)
	ip, ipnet, err := net.ParseCIDR(raw)
	if err != nil {
		return provisionAddress{}, apperr.New(400, "address must be a CIDR such as 10.1.0.6/24")
	}
	ones, _ := ipnet.Mask.Size()
	network := ip.Mask(ipnet.Mask)
	if ip.To4() != nil {
		if ones > 30 {
			return provisionAddress{}, apperr.New(400, "IPv4 subnet must be /30 or larger")
		}
		if ip.Equal(network) {
			return provisionAddress{}, apperr.New(400, "address cannot be the network address")
		}
		broadcast := make(net.IP, len(network))
		copy(broadcast, network)
		for i := range broadcast {
			broadcast[i] |= ^ipnet.Mask[i]
		}
		if ip.Equal(broadcast) {
			return provisionAddress{}, apperr.New(400, "address cannot be the broadcast address")
		}
	} else {
		if ones > 126 {
			return provisionAddress{}, apperr.New(400, "IPv6 subnet is too small")
		}
		if ip.Equal(network) {
			return provisionAddress{}, apperr.New(400, "address cannot be the network address")
		}
	}
	addr := provisionAddress{
		IP:   ip,
		Net:  &net.IPNet{IP: network, Mask: ipnet.Mask},
		CIDR: fmt.Sprintf("%s/%d", ip.String(), ones),
	}
	if len(networks) > 0 {
		available := []string{}
		ok := false
		for _, n := range networks {
			available = append(available, n.String())
			if n.String() == addr.Net.String() {
				ok = true
			}
		}
		if !ok {
			available = uniqueStrings(available)
			sort.Strings(available)
			return provisionAddress{}, apperr.New(400, "address is not in a linked host's WireGuard subnet (use one of: %s)", strings.Join(available, ", "))
		}
	}
	return addr, nil
}

func renderWGProvisionConfig(iface string, addr provisionAddress, listenPort int, hooks WGHooks, peers []provisionPeer) string {
	var b strings.Builder
	b.WriteString("[Interface]\n")
	b.WriteString("Address = " + addr.CIDR + "\n")
	b.WriteString("ListenPort = " + strconv.Itoa(listenPort) + "\n")
	b.WriteString("PostUp = wg set %i private-key " + wgDir + "/" + iface + ".key\n")
	for _, line := range hooks.PostUp {
		b.WriteString("PostUp = " + line + "\n")
	}
	for _, line := range hooks.PostDown {
		b.WriteString("PostDown = " + line + "\n")
	}
	for _, peer := range peers {
		b.WriteString("\n[Peer]\n")
		b.WriteString("PublicKey = " + peer.PublicKey + "\n")
		b.WriteString("AllowedIPs = " + peer.AllowedIPs + "\n")
		b.WriteString("Endpoint = " + peer.Endpoint + "\n")
		b.WriteString("PersistentKeepalive = 25\n")
	}
	return b.String()
}

// wgProvisionCreateScriptAt creates the key and config, validates them, brings
// the interface up, and rolls back on failure. The private key is generated on
// the host and never printed.
func wgProvisionCreateScriptAt(dir, iface, config string) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(config))
	return fmt.Sprintf(`set -e
umask 077
DIR=%s
IFACE=%s
FILE="$DIR/$IFACE.conf"
KEY="$DIR/$IFACE.key"
[ "$(id -u)" -eq 0 ] || { echo "root required" >&2; exit 1; }
command -v wg >/dev/null 2>&1 || { echo "wg is not installed" >&2; exit 1; }
command -v wg-quick >/dev/null 2>&1 || { echo "wg-quick is not installed" >&2; exit 1; }
mkdir -p "$DIR"
if [ -e "$FILE" ]; then echo "config $FILE already exists" >&2; exit 1; fi
if [ -e "$KEY" ]; then echo "key $KEY already exists" >&2; exit 1; fi
trap 'rm -f "$FILE" "$KEY"' EXIT
wg genkey > "$KEY"
chmod 600 "$KEY"
PUB=$(wg pubkey < "$KEY")
printf '%%s' '%s' | base64 -d > "$FILE"
chmod 600 "$FILE"
if ! wg-quick strip "$FILE" >/dev/null 2>&1; then
  echo "generated config did not validate" >&2
  exit 1
fi
UP=$(mktemp)
if ! wg-quick up "$IFACE" >"$UP" 2>&1; then
  cat "$UP" >&2
  rm -f "$UP"
  wg-quick down "$IFACE" >/dev/null 2>&1 || true
  echo "wg-quick up failed" >&2
  exit 1
fi
rm -f "$UP"
if command -v systemctl >/dev/null 2>&1; then
  systemctl enable "wg-quick@$IFACE" >/dev/null 2>&1 || true
fi
trap - EXIT
echo "@@PUB $PUB"
echo "@@DONE"
`, remote.ShellQuote(dir), remote.ShellQuote(iface), b64)
}

// wgProvisionLinkScriptAt appends the new peer to an existing config and
// applies it with wg set, without restarting the interface.
func wgProvisionLinkScriptAt(dir, iface, pub, allowedIP string) string {
	return fmt.Sprintf(`set -e
umask 077
DIR=%s
IFACE=%s
PUB=%s
IP=%s
FILE="$DIR/$IFACE.conf"
[ "$(id -u)" -eq 0 ] || { echo "root required" >&2; exit 1; }
command -v wg >/dev/null 2>&1 || { echo "wg is not installed" >&2; exit 1; }
if [ ! -e "$FILE" ]; then
  if wg show "$IFACE" >/dev/null 2>&1; then
    wg set "$IFACE" peer "$PUB" allowed-ips "$IP"
    echo "@@LIVEONLY"
    exit 0
  fi
  echo "config $FILE not found" >&2
  exit 1
fi
if grep -qF "PublicKey = $PUB" "$FILE"; then
  if ! wg show "$IFACE" >/dev/null 2>&1; then
    echo "@@NOTRUNNING"
    exit 0
  fi
  if wg show "$IFACE" allowed-ips 2>/dev/null | grep -qF "$PUB"; then
    echo "@@EXISTS"
  elif ! wg set "$IFACE" peer "$PUB" allowed-ips "$IP"; then
    echo "live apply failed" >&2
    exit 1
  else
    echo "@@EXISTSCONFIG"
  fi
  exit 0
fi
BAK="$FILE.metronome-bak"
cp -p "$FILE" "$BAK"
printf '\n[Peer]\nPublicKey = %%s\nAllowedIPs = %%s\n' "$PUB" "$IP" >> "$FILE"
if command -v wg-quick >/dev/null 2>&1 && ! wg-quick strip "$FILE" >/dev/null 2>&1; then
  mv "$BAK" "$FILE"
  echo "generated peer did not validate; restored" >&2
  exit 1
fi
if wg show "$IFACE" >/dev/null 2>&1; then
  if ! wg set "$IFACE" peer "$PUB" allowed-ips "$IP"; then
    mv "$BAK" "$FILE"
    echo "live apply failed; restored" >&2
    exit 1
  fi
else
  echo "@@NOTRUNNING"
fi
rm -f "$BAK"
echo "@@DONE"
`, remote.ShellQuote(dir), remote.ShellQuote(iface), remote.ShellQuote(pub), remote.ShellQuote(allowedIP))
}

func pingTargets(t remote.Target, ips []string) (map[string]bool, error) {
	if len(ips) == 0 {
		return map[string]bool{}, nil
	}
	payload := strings.Join(ips, "\n") + "\n"
	b64 := base64.StdEncoding.EncodeToString([]byte(payload))
	script := fmt.Sprintf(`if ! command -v ping >/dev/null 2>&1; then echo "@@NOPING"; exit 0; fi
printf '%%s' '%s' | base64 -d | while IFS= read -r ip; do
  [ -n "$ip" ] || continue
  (ping -c 1 -W 1 "$ip" >/dev/null 2>&1 && echo "OK $ip" || echo "NO $ip") &
done
wait
`, b64)
	out, err := remote.RunTimeout(t, script, 30*time.Second)
	if strings.Contains(out, "@@NOPING") {
		return nil, errors.New("ping is not available on the target host")
	}
	if err != nil {
		return nil, err
	}
	reach := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && (fields[0] == "OK" || fields[0] == "NO") {
			reach[fields[1]] = fields[0] == "OK"
		}
	}
	return reach, nil
}

func reachCandidates(address string, localIPs []string, exclude map[string]bool) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, raw := range append([]string{address}, localIPs...) {
		ip := net.ParseIP(strings.TrimSpace(raw))
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		s := ip.String()
		if exclude[s] || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func pickReachable(candidates []string, reach map[string]bool) string {
	for _, ip := range candidates {
		if reach[ip] {
			return ip
		}
	}
	return ""
}

type reachResult struct {
	Candidates [][]string
	Reach      [][]ProvisionReach
	OK         map[string]bool
	Err        string
}

// reachHosts tests the target's management and local IPs from the target host.
// Candidates are kept even when the test fails, so endpoint selection can fall
// back to the management address.
func reachHosts(target remote.Target, hosts []store.Host, results []HostResult, exclude map[string]bool) reachResult {
	rr := reachResult{
		Candidates: make([][]string, len(hosts)),
		Reach:      make([][]ProvisionReach, len(hosts)),
		OK:         map[string]bool{},
	}
	all := []string{}
	seen := map[string]bool{}
	for i := range hosts {
		rr.Candidates[i] = reachCandidates(hosts[i].Address, results[i].LocalIPs, exclude)
		rr.Reach[i] = []ProvisionReach{}
		for _, ip := range rr.Candidates[i] {
			if !seen[ip] {
				seen[ip] = true
				all = append(all, ip)
			}
		}
	}
	reach, err := pingTargets(target, all)
	if err != nil {
		rr.Err = err.Error()
		return rr
	}
	rr.OK = reach
	for i := range hosts {
		for _, ip := range rr.Candidates[i] {
			rr.Reach[i] = append(rr.Reach[i], ProvisionReach{IP: ip, OK: reach[ip]})
		}
	}
	return rr
}

func excludeIPs(address string, localIPs []string) map[string]bool {
	set := map[string]bool{}
	for _, raw := range append([]string{address}, localIPs...) {
		if ip := net.ParseIP(strings.TrimSpace(raw)); ip != nil {
			set[ip.String()] = true
		}
	}
	return set
}

func suggestWGAddress(results []HostResult) string {
	counts := map[string]int{}
	used := map[string]bool{}
	for _, r := range results {
		for _, iface := range r.Interfaces {
			for _, a := range iface.Addresses {
				ip, n, err := net.ParseCIDR(a)
				if err != nil {
					continue
				}
				used[ip.String()] = true
				if ip.To4() == nil {
					continue
				}
				if ones, _ := n.Mask.Size(); ones > 30 {
					continue
				}
				counts[n.String()]++
			}
			for _, peer := range iface.Peers {
				for _, a := range splitAllowedIPs(peer.AllowedIPs) {
					ip, n, err := net.ParseCIDR(a)
					if err == nil && hostRouteNet(n) {
						used[ip.String()] = true
					}
				}
			}
		}
	}
	if len(counts) == 0 {
		return "10.10.0.2/24"
	}
	best := ""
	bestCount := -1
	for n, count := range counts {
		if count > bestCount || (count == bestCount && n < best) {
			best = n
			bestCount = count
		}
	}
	_, ipnet, err := net.ParseCIDR(best)
	if err != nil {
		return "10.10.0.2/24"
	}
	base := ipnet.IP.To4()
	ones, bits := ipnet.Mask.Size()
	if base == nil || bits != 32 {
		return "10.10.0.2/24"
	}
	network := ipnet.IP.Mask(ipnet.Mask)
	broadcast := make(net.IP, len(network))
	copy(broadcast, network)
	for i := range broadcast {
		broadcast[i] |= ^ipnet.Mask[i]
	}
	for i := 2; i <= 254; i++ {
		ip := net.IPv4(base[0], base[1], base[2], byte(i))
		if !ipnet.Contains(ip) || ip.Equal(network) || ip.Equal(broadcast) || used[ip.String()] {
			continue
		}
		return fmt.Sprintf("%s/%d", ip.String(), ones)
	}
	return "10.10.0.2/24"
}

func suggestWGInterface(configs []string, ifaces []WGInterface) string {
	used := map[string]bool{}
	for _, c := range configs {
		used[strings.TrimSuffix(c, ".conf")] = true
	}
	for _, iface := range ifaces {
		used[iface.Name] = true
	}
	for i := 0; i < 10000; i++ {
		name := fmt.Sprintf("wg%d", i)
		if !used[name] {
			return name
		}
	}
	return ""
}

func suggestWGPort(ifaces []WGInterface) int {
	used := map[int]bool{}
	for _, iface := range ifaces {
		if iface.ListenPort > 0 {
			used[iface.ListenPort] = true
		}
	}
	for port := wgDefaultPort; port < wgDefaultPort+100; port++ {
		if !used[port] {
			return port
		}
	}
	return wgDefaultPort
}

func hasConfig(configs []string, iface string) bool {
	for _, c := range configs {
		if strings.TrimSuffix(c, ".conf") == iface {
			return true
		}
	}
	return false
}

func hasInterface(ifaces []WGInterface, name string) bool {
	for _, iface := range ifaces {
		if iface.Name == name {
			return true
		}
	}
	return false
}

func portInUse(ifaces []WGInterface, port int) bool {
	for _, iface := range ifaces {
		if iface.ListenPort == port {
			return true
		}
	}
	return false
}

func chooseLinkInterface(r HostResult, want *net.IPNet) WGInterface {
	var fallback *WGInterface
	for i := range r.Interfaces {
		iface := &r.Interfaces[i]
		if iface.PublicKey == "" || len(iface.Addresses) == 0 {
			continue
		}
		if fallback == nil {
			fallback = iface
		}
		_, nets := ifaceAddrs(*iface)
		for _, n := range nets {
			if want != nil && n.String() == want.String() {
				return *iface
			}
		}
	}
	if fallback != nil {
		return *fallback
	}
	return WGInterface{}
}

func ifaceAddrs(iface WGInterface) (string, []*net.IPNet) {
	allowed := []string{}
	nets := []*net.IPNet{}
	for _, a := range iface.Addresses {
		ip, n, err := net.ParseCIDR(a)
		if err != nil {
			continue
		}
		allowed = append(allowed, hostRoute(ip))
		nets = append(nets, n)
	}
	return strings.Join(allowed, ", "), nets
}

func hostRoute(ip net.IP) string {
	if ip.To4() != nil {
		return ip.String() + "/32"
	}
	return ip.String() + "/128"
}

func addressInUse(results []HostResult, ip net.IP) bool {
	for _, r := range results {
		for _, iface := range r.Interfaces {
			for _, a := range iface.Addresses {
				if used, _, err := net.ParseCIDR(a); err == nil && used.Equal(ip) {
					return true
				}
			}
			for _, peer := range iface.Peers {
				for _, a := range splitAllowedIPs(peer.AllowedIPs) {
					if _, n, err := net.ParseCIDR(a); err == nil && hostRouteNet(n) && n.Contains(ip) {
						return true
					}
				}
			}
		}
	}
	return false
}

func usableSubnet(n *net.IPNet) bool {
	if n == nil {
		return false
	}
	ones, bits := n.Mask.Size()
	return (bits == 32 && ones <= 30) || (bits == 128 && ones <= 126)
}

func hostRouteNet(n *net.IPNet) bool {
	if n == nil {
		return false
	}
	ones, bits := n.Mask.Size()
	return (bits == 32 && ones >= 30) || (bits == 128 && ones >= 126)
}

func markerValue(out, marker string) string {
	prefix := marker + " "
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return ""
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range in {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func stringList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return []string{s}
		}
		return []string{}
	}
	out := []string{}
	for _, item := range arr {
		if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func intInput(v any, def int) int {
	switch n := v.(type) {
	case float64:
		if n > 0 {
			return int(n)
		}
	case int:
		if n > 0 {
			return n
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil && parsed > 0 {
			return parsed
		}
	}
	return def
}

func nonNil[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}
