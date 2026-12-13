package modules

import (
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/remote"
	"metronome/internal/store"
)

// AdoptMember is one interface in a previewed or adopted network.
type AdoptMember struct {
	HostID     string   `json:"hostId"`
	HostName   string   `json:"hostName"`
	Interface  string   `json:"interface"`
	Addresses  []string `json:"addresses"`
	ListenPort int      `json:"listenPort"`
	PublicKey  string   `json:"publicKey,omitempty"`
	Exists     bool     `json:"exists"`
	Peers      int      `json:"peers"`
	NewPeers   int      `json:"newPeers"`
	Conflicts  []string `json:"conflicts,omitempty"`
	KeyMode    string   `json:"keyMode"`
	KeyFile    string   `json:"keyFile,omitempty"`
	KeyWarning string   `json:"keyWarning,omitempty"`
	ReadOnly   bool     `json:"readOnly,omitempty"`
}

// AdoptPreview is returned by both the preview and adopt actions.
type AdoptPreview struct {
	Members      []AdoptMember `json:"members"`
	Create       int           `json:"create"`
	Merge        int           `json:"merge"`
	InlineKeys   int           `json:"inlineKeys"`
	Externalized []string      `json:"externalized,omitempty"`
}

type wgNetworkNode struct {
	Host      store.Host
	HostName  string
	Interface WGInterface
}

type wgIfaceRef struct {
	HostID    string
	Interface string
}

func adoptWGPreview(ctx *Context, input map[string]any) (any, error) {
	hostID, iface, err := adoptInput(input)
	if err != nil {
		return nil, err
	}
	nodes, err := scanWGNetwork(ctx, hostID, iface)
	if err != nil {
		return nil, err
	}
	cfg := loadWireGuardConfig(ctx.Store)
	byKey := interfaceKeyMap(nodes)
	preview := AdoptPreview{Members: []AdoptMember{}}
	for _, n := range nodes {
		mode, path, warning := wgInterfaceKeyMode(n.Interface)
		readOnly := mode == "readonly"
		existing, exists := cfg[wgConfigKey(n.Host.ID, n.Interface.Name)]
		hasState := exists && (readOnly || wgHasDesiredState(existing))
		var newPeers int
		var conflicts []string
		peerCount := 0
		if !readOnly {
			newPeers, conflicts = countNewPeers(existing, desiredPeersFor(n.Interface, byKey))
			peerCount = len(n.Interface.Peers)
		}
		if hasState {
			preview.Merge++
		} else {
			preview.Create++
		}
		if mode == "inline" {
			preview.InlineKeys++
		}
		preview.Members = append(preview.Members, AdoptMember{
			HostID:     n.Host.ID,
			HostName:   n.HostName,
			Interface:  n.Interface.Name,
			Addresses:  n.Interface.Addresses,
			ListenPort: n.Interface.ListenPort,
			PublicKey:  n.Interface.PublicKey,
			Exists:     hasState,
			Peers:      peerCount,
			NewPeers:   newPeers,
			Conflicts:  conflicts,
			KeyMode:    mode,
			KeyFile:    path,
			KeyWarning: warning,
			ReadOnly:   readOnly,
		})
	}
	return preview, nil
}

func adoptWG(ctx *Context, input map[string]any) (any, error) {
	hostID, iface, err := adoptInput(input)
	if err != nil {
		return nil, err
	}
	externalize := boolInput(input["externalizeKey"])
	nodes, err := scanWGNetwork(ctx, hostID, iface)
	if err != nil {
		return nil, err
	}

	type nodeState struct {
		wgNetworkNode
		mode string
		path string
	}
	states := make([]nodeState, 0, len(nodes))
	preview := AdoptPreview{Members: []AdoptMember{}}
	for _, n := range nodes {
		mode, path, warning := wgInterfaceKeyMode(n.Interface)
		if mode == "inline" {
			preview.InlineKeys++
			if externalize {
				// Moving a key is a convenience, not a requirement. A host whose
				// config lives outside /etc/wireguard must not abort the whole
				// network adoption.
				if target, err := sshTarget(n.Host, ctx.Store, ctx.Vault); err != nil {
					warning = "key left inline: " + err.Error()
				} else if keyPath, err := externalizeWGKey(target, n.Interface.Name); err != nil {
					warning = "key left inline: " + err.Error()
				} else {
					mode = "file"
					path = keyPath
					warning = ""
					preview.Externalized = append(preview.Externalized, n.HostName+"/"+n.Interface.Name)
				}
			}
		}
		states = append(states, nodeState{wgNetworkNode: n, mode: mode, path: path})
		preview.Members = append(preview.Members, AdoptMember{
			HostID:     n.Host.ID,
			HostName:   n.HostName,
			Interface:  n.Interface.Name,
			Addresses:  n.Interface.Addresses,
			ListenPort: n.Interface.ListenPort,
			PublicKey:  n.Interface.PublicKey,
			KeyMode:    mode,
			KeyFile:    path,
			KeyWarning: warning,
			ReadOnly:   mode == "readonly",
		})
	}

	cfg := loadWireGuardConfig(ctx.Store)
	byKey := interfaceKeyMap(nodes)
	for i, st := range states {
		key := wgConfigKey(st.Host.ID, st.Interface.Name)
		existing, exists := cfg[key]
		if st.mode == "readonly" {
			// The interface is owned outside wg-quick, so store only the marker.
			// Nothing here is rendered or drift-tracked by the controller.
			cfg[key] = wgDesiredInterface{ReadOnly: true}
			if exists {
				preview.Merge++
			} else {
				preview.Create++
			}
			preview.Members[i].Exists = exists
			continue
		}
		peers := desiredPeersFor(st.Interface, byKey)
		if exists && wgHasDesiredState(existing) {
			added, conflicts := mergeDesiredPeers(&existing, peers)
			existing.ReadOnly = false
			if st.mode != "file" {
				existing.PreservePrivateKey = true
			}
			cfg[key] = existing
			preview.Merge++
			preview.Members[i].Exists = true
			preview.Members[i].Peers = len(existing.Peers)
			preview.Members[i].NewPeers = added
			preview.Members[i].Conflicts = conflicts
		} else {
			desired := wgDesiredInterface{
				PublicKey:          st.Interface.PublicKey,
				Addresses:          st.Interface.Addresses,
				ListenPort:         st.Interface.ListenPort,
				PrivateKeyFile:     st.path,
				PreservePrivateKey: st.mode != "file",
				PostUp:             filterWGKeyHooks(st.Interface.PostUp),
				PostDown:           st.Interface.PostDown,
				Peers:              peers,
			}
			if exists {
				// Keep hooks saved for a discovered-only interface.
				desired.PostUp = existing.PostUp
				desired.PostDown = existing.PostDown
			}
			cfg[key] = desired
			preview.Create++
			preview.Members[i].Peers = len(peers)
			preview.Members[i].NewPeers = len(peers)
		}
		if st.mode == "file" && st.path != "" {
			preview.Members[i].KeyFile = st.path
		}
	}

	if err := saveWireGuardConfig(ctx.Store, cfg); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("wireguard.adopt", hostID+"/"+iface, fmt.Sprintf("%d interfaces", len(states)), "system")
	return preview, nil
}

func adoptInput(input map[string]any) (string, string, error) {
	hostID, _ := input["hostId"].(string)
	iface, _ := input["interface"].(string)
	if hostID == "" {
		return "", "", apperr.New(400, "host is required")
	}
	if !wgIfaceRe.MatchString(iface) {
		return "", "", apperr.New(400, "invalid interface name")
	}
	return hostID, iface, nil
}

// scanWGNetwork finds the connected component containing the selected
// interface. Managed interfaces are linked when one side has the other's public
// key as a peer.
func scanWGNetwork(ctx *Context, hostID, iface string) ([]wgNetworkNode, error) {
	hosts := selectHosts(ctx.Store, "")
	byID := make(map[string]store.Host, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h
	}
	results := scanHosts(hosts, 6, func(h store.Host) HostResult {
		return discoverHost(h, ctx.Store, ctx.Vault)
	})

	type node struct {
		host     store.Host
		hostName string
		iface    WGInterface
	}
	nodes := []node{}
	for _, r := range results {
		if !r.OK {
			continue
		}
		host, ok := byID[r.HostID]
		if !ok {
			continue
		}
		for _, i := range r.Interfaces {
			nodes = append(nodes, node{host: host, hostName: r.HostName, iface: i})
		}
	}
	selected := -1
	for i, n := range nodes {
		if n.host.ID == hostID && n.iface.Name == iface {
			selected = i
			break
		}
	}
	if selected < 0 {
		return nil, apperr.New(404, "interface not found on host")
	}

	hasPeer := func(n node, key string) bool {
		if key == "" {
			return false
		}
		for _, p := range n.iface.Peers {
			if p.PublicKey == key {
				return true
			}
		}
		return false
	}
	linked := func(i, j int) bool {
		a, b := nodes[i], nodes[j]
		if a.iface.PublicKey == "" || b.iface.PublicKey == "" {
			return false
		}
		return hasPeer(a, b.iface.PublicKey) || hasPeer(b, a.iface.PublicKey)
	}

	seen := map[int]bool{selected: true}
	queue := []int{selected}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for i := range nodes {
			if seen[i] || !linked(cur, i) {
				continue
			}
			seen[i] = true
			queue = append(queue, i)
		}
	}

	out := []wgNetworkNode{}
	for i := range nodes {
		if seen[i] {
			out = append(out, wgNetworkNode{Host: nodes[i].host, HostName: nodes[i].hostName, Interface: nodes[i].iface})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HostName != out[j].HostName {
			return out[i].HostName < out[j].HostName
		}
		return out[i].Interface.Name < out[j].Interface.Name
	})
	if len(out) == 0 {
		return nil, apperr.New(404, "interface not found")
	}
	return out, nil
}

func interfaceKeyMap(nodes []wgNetworkNode) map[string]wgIfaceRef {
	out := map[string]wgIfaceRef{}
	for _, n := range nodes {
		if n.Interface.PublicKey == "" {
			continue
		}
		out[n.Interface.PublicKey] = wgIfaceRef{HostID: n.Host.ID, Interface: n.Interface.Name}
	}
	return out
}

func desiredPeersFor(iface WGInterface, byKey map[string]wgIfaceRef) []wgDesiredPeer {
	out := []wgDesiredPeer{}
	for _, p := range iface.Peers {
		if !wgPubKeyRe.MatchString(p.PublicKey) {
			continue
		}
		keepalive := parseKeepalive(p.PersistentKeepalive)
		peer := wgDesiredPeer{
			PublicKey:           p.PublicKey,
			AllowedIPs:          splitCidrs(p.AllowedIPs),
			Endpoint:            p.Endpoint,
			PersistentKeepalive: keepalive,
		}
		if ref, ok := byKey[p.PublicKey]; ok {
			peer.HostID = ref.HostID
			peer.Interface = ref.Interface
		}
		out = append(out, peer)
	}
	return out
}

func parseKeepalive(s string) int {
	for _, field := range strings.Fields(s) {
		if n, err := strconv.Atoi(field); err == nil {
			return n
		}
	}
	return 0
}

func splitCidrs(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(part); err != nil {
			continue
		}
		out = append(out, part)
	}
	return out
}

func countNewPeers(existing wgDesiredInterface, peers []wgDesiredPeer) (int, []string) {
	have := map[string]wgDesiredPeer{}
	for _, p := range existing.Peers {
		have[p.PublicKey] = p
	}
	added := 0
	conflicts := []string{}
	for _, p := range peers {
		if old, ok := have[p.PublicKey]; ok {
			if !sameStrings(old.AllowedIPs, p.AllowedIPs) {
				conflicts = append(conflicts, p.PublicKey)
			}
			continue
		}
		added++
	}
	return added, conflicts
}

func mergeDesiredPeers(dst *wgDesiredInterface, peers []wgDesiredPeer) (int, []string) {
	have := map[string]int{}
	for i, p := range dst.Peers {
		have[p.PublicKey] = i
	}
	added := 0
	conflicts := []string{}
	for _, p := range peers {
		if i, ok := have[p.PublicKey]; ok {
			if !sameStrings(dst.Peers[i].AllowedIPs, p.AllowedIPs) {
				conflicts = append(conflicts, p.PublicKey)
			}
			// Endpoint and keepalive are refreshed from discovery, so a literal
			// hostname replaces an IP that wg show had resolved.
			if p.Endpoint != "" {
				dst.Peers[i].Endpoint = p.Endpoint
			}
			dst.Peers[i].PersistentKeepalive = p.PersistentKeepalive
			if p.HostID != "" {
				dst.Peers[i].HostID = p.HostID
				dst.Peers[i].Interface = p.Interface
			}
			continue
		}
		dst.Peers = append(dst.Peers, p)
		have[p.PublicKey] = len(dst.Peers) - 1
		added++
	}
	return added, conflicts
}

func boolInput(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "true") || strings.TrimSpace(x) == "1"
	case float64:
		return x != 0
	default:
		return false
	}
}

func sameStrings(a, b []string) bool {
	x := slices.Clone(a)
	y := slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// wgInterfaceKeyMode reports how the private key is supplied. "file" means a
// checked key file, "external" means a key hook whose file could not be
// verified, and "inline" means no key hook was found.
func wgInterfaceKeyMode(iface WGInterface) (mode, path, warning string) {
	if iface.ConfigFile == "" {
		return "readonly", "", "no wg-quick config; managed outside wg-quick (e.g. NetworkManager)"
	}
	if iface.KeyFile != nil {
		if iface.KeyFile.Exists && iface.KeyFile.Regular {
			if !iface.KeyFile.RootOnly {
				return "file", iface.KeyFile.Path, "key file is readable beyond root"
			}
			return "file", iface.KeyFile.Path, ""
		}
		return "external", iface.KeyFile.Path, iface.KeyFile.Error
	}
	if iface.KeyHook != "" {
		_, p, _ := findWGKeyHook(iface.PostUp)
		return "external", p, ""
	}
	return "inline", "", "private key is inline in the interface config"
}

// externalizeWGKey moves an inline PrivateKey to /etc/wireguard/<iface>.key and
// replaces it with a PostUp key hook. The key is written on the host and never
// returned to the controller.
func externalizeWGKey(target remote.Target, iface string) (string, error) {
	return runExternalizeWGKey(target, "/etc/wireguard", iface)
}

func runExternalizeWGKey(target remote.Target, dir, iface string) (string, error) {
	keyPath := filepath.Join(dir, iface+".key")
	script := wgExternalizeScript(dir, iface, keyPath)
	out, err := remote.RunTimeout(target, script, 45*time.Second)
	if err != nil {
		return "", err
	}
	if !strings.Contains(out, "@@OK") {
		return "", fmt.Errorf("unexpected output")
	}
	return keyPath, nil
}

func wgExternalizeScript(dir, iface, keyPath string) string {
	conf := filepath.Join(dir, iface+".conf")
	return fmt.Sprintf(`set -e
FILE=%s
KEY=%s
[ -e "$FILE" ] || { echo "missing $FILE" >&2; exit 1; }
if ! grep -qE '^[[:space:]]*PrivateKey[[:space:]]*=' "$FILE"; then
  echo @@OK
  exit 0
fi
TMP="$FILE.tmp"
BAK="$FILE.bak"
cp -p "$FILE" "$BAK"
trap 'if [ -e "$BAK" ]; then mv "$BAK" "$FILE"; fi' EXIT
umask 077
INLINE=$(sed -n 's/^[[:space:]]*PrivateKey[[:space:]]*=[[:space:]]*//p' "$FILE" | awk '{print $1; exit}')
[ -n "$INLINE" ] || { echo "cannot read inline private key" >&2; exit 1; }
if [ -e "$KEY" ]; then
  EXISTING=$(cat "$KEY" 2>/dev/null || true)
  if [ "$EXISTING" != "$INLINE" ]; then
    echo "key file $KEY already exists with a different key; refusing to overwrite" >&2
    exit 1
  fi
else
  printf '%%s\n' "$INLINE" > "$KEY"
  chmod 600 "$KEY"
fi
grep -vE '^[[:space:]]*PrivateKey[[:space:]]*=' "$FILE" > "$TMP"
if ! grep -qE '^[[:space:]]*PostUp[[:space:]]*=.*private-key[[:space:]]' "$TMP"; then
  awk -v hook="PostUp = wg set %%i private-key $KEY" '
    BEGIN { done=0 }
    /^\[Interface\]/ { print; if (!done) { print hook; done=1 } next }
    { print }
    END { if (!done) print hook }
  ' "$TMP" > "$TMP.2"
  mv "$TMP.2" "$TMP"
fi
chmod 600 "$TMP"
mv "$TMP" "$FILE"
rm -f "$BAK"
trap - EXIT
echo @@OK
`, conf, keyPath)
}
