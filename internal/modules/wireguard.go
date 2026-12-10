package modules

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"homelab/internal/apperr"
	"homelab/internal/remote"
	"homelab/internal/store"
	"homelab/internal/vault"
)

// The remote script only reads non-secret state:
//   - `wg show all` / `wg show interfaces` print "(hidden)" for private and
//     preshared keys.
//   - `ip -brief addr` and systemd unit status carry no key material.
//   - The interface config is grepped only for PostUp/PostDown and peer
//     PublicKey/Endpoint lines, so literal endpoint hostnames survive even
//     though `wg show` reports the resolved IP.
//
// It deliberately avoids `wg showconf`, `wg dump`, `private-key`, and
// `preshared-keys`, and never cats config files.
const wgScript = `if command -v wg >/dev/null 2>&1; then WG=wg; elif [ -x /usr/bin/wg ]; then WG=/usr/bin/wg; else echo @@NOWG; exit 0; fi
if ! WG_OUT=$("$WG" show all 2>&1); then echo @@WGERR; printf '%s\n' "$WG_OUT"; exit 0; fi
echo @@WG
printf '%s\n' "$WG_OUT"
if ! IF_OUT=$("$WG" show interfaces 2>&1); then echo @@IFERR; printf '%s\n' "$IF_OUT"; exit 0; fi
echo @@IFACES
printf '%s\n' "$IF_OUT"
echo @@CONF
for i in $("$WG" show interfaces 2>/dev/null); do
  f="/etc/wireguard/$i.conf"
  [ -e "$f" ] || continue
  echo "@@IFACE $i"
  grep -E '^[[:space:]]*(PostUp|PostDown)[[:space:]]*=' "$f" 2>/dev/null || true
done
echo @@PEERCONF
for i in $("$WG" show interfaces 2>/dev/null); do
  f="/etc/wireguard/$i.conf"
  [ -e "$f" ] || continue
  echo "@@PEERIFACE $i"
  grep -E '^[[:space:]]*\[Peer\]|^[[:space:]]*PublicKey[[:space:]]*=|^[[:space:]]*Endpoint[[:space:]]*=' "$f" 2>/dev/null || true
done
echo @@ADDRS
ADDR_OUT=$(ip -brief addr show 2>&1) || ADDR_OUT=$(ip addr show 2>&1) || true
printf '%s\n' "$ADDR_OUT"
echo @@UNITS
for i in $("$WG" show interfaces 2>/dev/null); do
  e=$(systemctl is-enabled "wg-quick@$i" 2>/dev/null || echo unknown)
  a=$(systemctl is-active "wg-quick@$i" 2>/dev/null || echo unknown)
  echo "$i $e $a"
done
echo @@END
`

type WGPeer struct {
	PublicKey           string `json:"publicKey"`
	Endpoint            string `json:"endpoint,omitempty"`
	AllowedIPs          string `json:"allowedIPs,omitempty"`
	LatestHandshake     string `json:"latestHandshake,omitempty"`
	Transfer            string `json:"transfer,omitempty"`
	PersistentKeepalive string `json:"persistentKeepalive,omitempty"`
}

type WGInterface struct {
	Name        string   `json:"name"`
	PublicKey   string   `json:"publicKey"`
	ListenPort  int      `json:"listenPort"`
	Addresses   []string `json:"addresses"`
	UnitEnabled string   `json:"unitEnabled,omitempty"`
	UnitActive  string   `json:"unitActive,omitempty"`
	Peers       []WGPeer `json:"peers"`
	// PostUp/PostDown are read with grep from the interface config; the private
	// key is never read or returned.
	PostUp   []string `json:"postUp"`
	PostDown []string `json:"postDown"`
	// ConfigFile is /etc/wireguard/<name>.conf when it exists. Empty means the
	// interface runs without a wg-quick config (for example it is owned by
	// NetworkManager), so its config and key are preserved.
	ConfigFile string `json:"configFile,omitempty"`
	// KeyHook is a PostUp line that loads the private key from a file, e.g.
	// `wg set %i private-key /etc/wireguard/priv.key`. It is shown separately and
	// preserved when other hooks are edited. KeyFile is stat metadata only.
	KeyHook string     `json:"keyHook,omitempty"`
	KeyFile *WGKeyFile `json:"keyFile,omitempty"`
}

// WGKeyFile is permission metadata for a private-key file. Contents are never
// read; RootOnly is true when the file is owned by root and not group/other
// accessible.
type WGKeyFile struct {
	Path     string `json:"path"`
	Exists   bool   `json:"exists"`
	Regular  bool   `json:"regular"`
	Mode     string `json:"mode,omitempty"`
	UID      int    `json:"uid"`
	GID      int    `json:"gid"`
	RootOnly bool   `json:"rootOnly"`
	Error    string `json:"error,omitempty"`
}

// WGHooks is the desired hook set stored in the definitive config.
type WGHooks struct {
	PostUp   []string `json:"postUp"`
	PostDown []string `json:"postDown"`
}

type HostResult struct {
	HostID      string        `json:"hostId"`
	HostName    string        `json:"hostName"`
	Address     string        `json:"address"`
	LocalIPs    []string      `json:"localIPs,omitempty"`
	Username    string        `json:"username"`
	OK          bool          `json:"ok"`
	WGAvailable bool          `json:"wgAvailable"`
	Error       string        `json:"error,omitempty"`
	Interfaces  []WGInterface `json:"interfaces"`
}

// WGNode is a node in the topology graph: an interface on a registered host or
// an external peer such as a phone or laptop.
type WGNode struct {
	ID                string   `json:"id"`
	HostID            string   `json:"hostId,omitempty"`
	HostName          string   `json:"hostName,omitempty"`
	Interface         string   `json:"interface,omitempty"`
	PublicKey         string   `json:"publicKey,omitempty"`
	Address           string   `json:"address,omitempty"`
	LocalIPs          []string `json:"localIPs,omitempty"`
	ManagementAddress string   `json:"managementAddress,omitempty"`
	WGAddresses       []string `json:"wgAddresses,omitempty"`
	External          bool     `json:"external,omitempty"`
	// ReadOnly means the interface has no wg-quick config; the controller observes
	// it but does not own its config or key.
	ReadOnly        bool   `json:"readOnly,omitempty"`
	Label           string `json:"label"`
	Endpoint        string `json:"endpoint,omitempty"`
	AllowedIPs      string `json:"allowedIPs,omitempty"`
	LatestHandshake string `json:"latestHandshake,omitempty"`
	Transfer        string `json:"transfer,omitempty"`
}

// WGLink is an undirected link between two nodes.
type WGLink struct {
	From string `json:"from"`
	To   string `json:"to"`
	Via  string `json:"via,omitempty"` // "key" (public key) or "ip"
}

type Topology struct {
	Kind          string   `json:"kind"`
	Confidence    string   `json:"confidence"`
	Reason        string   `json:"reason"`
	ManagedNodes  int      `json:"managedNodes"`
	ExternalNodes int      `json:"externalNodes"`
	Edges         int      `json:"edges"`
	Nodes         []WGNode `json:"nodes"`
	Links         []WGLink `json:"links"`
}

type Discovery struct {
	ReadOnly bool         `json:"readOnly"`
	Notice   string       `json:"notice"`
	Topology Topology     `json:"topology"`
	Hosts    []HostResult `json:"hosts"`
}

func WireGuard() *Module {
	return &Module{
		ID:             "wireguard",
		Name:           "WireGuard",
		Description:    "Discover and provision WireGuard interfaces and peers.",
		Category:       "network",
		Requires:       []string{"ssh"},
		ConfigSchema:   []Field{},
		ValidateConfig: validateWireGuardConfig,
		RemapHostIDs:   remapWireGuardHostIDs,
		Actions: []Action{
			{
				ID:          "discover",
				Name:        "Discover",
				Description: "Inspect WireGuard state on hosts over SSH (read-only).",
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host (optional)"},
				},
				Background: true,
				Run: func(ctx *Context, input map[string]any) (any, error) {
					hostID, _ := input["hostId"].(string)
					hosts := selectHosts(ctx.Store, hostID)
					results := scanHosts(hosts, 6, func(h store.Host) HostResult {
						return discoverHost(h, ctx.Store, ctx.Vault)
					})

					return Discovery{
						ReadOnly: true,
						Notice:   "Read-only discovery. Private and preshared keys are never read or transferred.",
						Topology: InferTopology(results),
						Hosts:    results,
					}, nil
				},
			},
			{
				ID:          "save-hooks",
				Name:        "Save hooks",
				Description: "Rewrite PostUp/PostDown lines in the interface config. Takes effect on the next restart.",
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host", Required: true},
					{Name: "interface", Type: "string", Label: "Interface", Required: true},
				},
				Run: saveWGHooks,
			},
			{
				ID:          "adopt-preview",
				Name:        "Preview existing network",
				Description: "Find every registered interface in the selected network without changing anything (read-only).",
				ReadOnly:    true,
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host", Required: true},
					{Name: "interface", Type: "string", Label: "Interface", Required: true},
				},
				Run: adoptWGPreview,
			},
			{
				ID:          "adopt",
				Name:        "Add existing network",
				Description: "Copy discovered interfaces into the definitive config without overwriting existing entries.",
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host", Required: true},
					{Name: "interface", Type: "string", Label: "Interface", Required: true},
					{Name: "externalizeKey", Type: "string", Label: "Move inline private keys to key files"},
				},
				Run: adoptWG,
			},
			{
				ID:          "provision-target",
				Name:        "Check provisioning target",
				Description: "Inspect a host and test reachability to other hosts (read-only).",
				ReadOnly:    true,
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host", Required: true},
				},
				Run: provisionTarget,
			},
			{
				ID:          "provision",
				Name:        "Provision host",
				Description: "Create a new WireGuard interface and link it to selected hosts.",
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host", Required: true},
					{Name: "interface", Type: "string", Label: "Interface", Required: true},
					{Name: "address", Type: "string", Label: "Address (CIDR)", Required: true},
					{Name: "listenPort", Type: "number", Label: "Listen port", Default: wgDefaultPort},
					{Name: "linkTo", Type: "string", Label: "Link to host IDs"},
				},
				Run: provisionWG,
			},
		},
	}
}

func discoverHost(host store.Host, st *store.Store, v *vault.Vault) HostResult {
	res := HostResult{
		HostID:     host.ID,
		HostName:   host.Name,
		Address:    host.Address,
		Username:   host.Username,
		Interfaces: []WGInterface{},
	}

	target, err := sshTarget(host, st, v)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	out, err := remote.Run(target, wgScript)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	sections := splitSections(out)
	if _, missing := sections["@@NOWG"]; missing {
		res.Error = "wireguard tools (wg) not found on host"
		return res
	}
	res.WGAvailable = true
	if msg := strings.TrimSpace(sections["@@WGERR"]); msg != "" {
		res.Error = "wg show failed: " + msg
		return res
	}
	if msg := strings.TrimSpace(sections["@@IFERR"]); msg != "" {
		res.Error = "wg show interfaces failed: " + msg
		return res
	}

	ifaces := parseWGShowAll(redactSecrets(sections["@@WG"]))
	addresses := parseAddresses(sections["@@ADDRS"])
	units := parseUnits(sections["@@UNITS"])
	wgIfaces := parseWGInterfaces(sections["@@IFACES"])
	hooks := parseWGHooks(sections["@@CONF"])
	peerEndpoints := parseWGPeerEndpoints(sections["@@PEERCONF"])
	res.LocalIPs = detectLocalIPs(addresses, wgIfaces)
	for i := range ifaces {
		ifaces[i].Addresses = addresses[ifaces[i].Name]
		if ifaces[i].Addresses == nil {
			ifaces[i].Addresses = []string{}
		}
		if ifaces[i].Peers == nil {
			ifaces[i].Peers = []WGPeer{}
		}
		if eps, ok := peerEndpoints[ifaces[i].Name]; ok {
			for j := range ifaces[i].Peers {
				if literal := eps[ifaces[i].Peers[j].PublicKey]; literal != "" {
					ifaces[i].Peers[j].Endpoint = literal
				}
			}
		}
		if h, ok := hooks[ifaces[i].Name]; ok {
			ifaces[i].ConfigFile = wgDir + "/" + ifaces[i].Name + ".conf"
			ifaces[i].PostUp = h.PostUp
			ifaces[i].PostDown = h.PostDown
		}
		if ifaces[i].PostUp == nil {
			ifaces[i].PostUp = []string{}
		}
		if ifaces[i].PostDown == nil {
			ifaces[i].PostDown = []string{}
		}
		if unit, ok := units[ifaces[i].Name]; ok {
			ifaces[i].UnitEnabled = unit[0]
			ifaces[i].UnitActive = unit[1]
		}
	}

	// A private-key PostUp hook is shown separately and preserved on save. Only
	// file metadata is collected here; the key file is never read.
	keyPaths := map[string]bool{}
	for i := range ifaces {
		line, path, ok := findWGKeyHook(ifaces[i].PostUp)
		if !ok {
			continue
		}
		ifaces[i].KeyHook = line
		if isPlainKeyPath(path) {
			keyPaths[path] = true
		} else {
			ifaces[i].KeyFile = &WGKeyFile{Path: path, Error: "key is loaded from a dynamic path; cannot check permissions"}
		}
	}
	if len(keyPaths) > 0 {
		paths := make([]string, 0, len(keyPaths))
		for p := range keyPaths {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		stats := statKeyFiles(target, paths)
		for i := range ifaces {
			if ifaces[i].KeyHook == "" || ifaces[i].KeyFile != nil {
				continue
			}
			_, path, _ := findWGKeyHook(ifaces[i].PostUp)
			if kf, ok := stats[path]; ok {
				copy := kf
				ifaces[i].KeyFile = &copy
			}
		}
	}

	res.Interfaces = ifaces
	res.OK = true
	return res
}

// disallow any interface name that could escape /etc/wireguard.
var wgIfaceRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_=+.-]{0,14}$`)

// wireguardConfig is keyed by "<hostId>/<iface>". Each entry is the desired
// state for that interface, including its hooks.
type wireguardConfig map[string]wgDesiredInterface

// wgConfigKey builds the flat config key for a host interface.
func wgConfigKey(hostID, iface string) string {
	return hostID + "/" + iface
}

// splitWGConfigKey splits a flat key into host id and interface.
func splitWGConfigKey(key string) (string, string, bool) {
	hostID, iface, ok := strings.Cut(key, "/")
	if !ok || hostID == "" || iface == "" || !wgIfaceRe.MatchString(iface) {
		return "", "", false
	}
	return hostID, iface, true
}

// wgHasDesiredState reports whether an entry carries anything beyond hooks. A
// hooks-only entry is kept so saved hooks survive, but adoption still fills in
// the interface state from discovery.
func wgHasDesiredState(i wgDesiredInterface) bool {
	return i.PublicKey != "" || len(i.Addresses) > 0 || i.ListenPort != 0 ||
		i.PrivateKeyFile != "" || i.PreservePrivateKey || len(i.Peers) > 0
}

// wgDesiredInterface is the desired state for one interface. Private key
// material is never stored, only the path to a key file.
type wgDesiredInterface struct {
	PublicKey          string   `json:"publicKey,omitempty"`
	Addresses          []string `json:"addresses,omitempty"`
	ListenPort         int      `json:"listenPort,omitempty"`
	PrivateKeyFile     string   `json:"privateKeyFile,omitempty"`
	PreservePrivateKey bool     `json:"preservePrivateKey,omitempty"`
	PostUp             []string `json:"postUp,omitempty"`
	PostDown           []string `json:"postDown,omitempty"`
	// ReadOnly marks an interface the controller can observe and record but must
	// not render or overwrite. It runs without a wg-quick config, so its config
	// and key are owned elsewhere.
	ReadOnly bool            `json:"readOnly,omitempty"`
	Peers    []wgDesiredPeer `json:"peers,omitempty"`
}

// wgDesiredPeer is one peer block. HostID/Interface are set for managed peers;
// external peers only have publicKey and allowedIPs.
type wgDesiredPeer struct {
	HostID              string   `json:"hostId,omitempty"`
	Interface           string   `json:"interface,omitempty"`
	PublicKey           string   `json:"publicKey"`
	AllowedIPs          []string `json:"allowedIPs,omitempty"`
	Endpoint            string   `json:"endpoint,omitempty"`
	PersistentKeepalive int      `json:"persistentKeepalive,omitempty"`
}

func validateWireGuardConfig(hostIDs map[string]bool, raw json.RawMessage) error {
	cfg, err := decodeWireGuardConfig(raw)
	if err != nil {
		return apperr.New(400, "wireguard: %v", err)
	}
	for key, i := range cfg {
		hostID, iface, ok := splitWGConfigKey(key)
		if !ok {
			return apperr.New(400, "wireguard: invalid interface key %q (want \"<hostId>/<iface>\")", key)
		}
		if !hostIDs[hostID] {
			return apperr.New(400, "wireguard: unknown host id %q", hostID)
		}
		prefix := fmt.Sprintf("wireguard interface %s/%s", hostID, iface)
		if i.PublicKey != "" && !wgPubKeyRe.MatchString(i.PublicKey) {
			return apperr.New(400, "%s: invalid publicKey", prefix)
		}
		if i.ListenPort < 0 || i.ListenPort > 65535 {
			return apperr.New(400, "%s: listenPort must be 0-65535", prefix)
		}
		for _, addr := range i.Addresses {
			if _, _, err := net.ParseCIDR(addr); err != nil {
				return apperr.New(400, "%s: invalid address %q", prefix, addr)
			}
		}
		if i.PrivateKeyFile != "" && (!filepath.IsAbs(i.PrivateKeyFile) || strings.ContainsAny(i.PrivateKeyFile, "\r\n")) {
			return apperr.New(400, "%s: privateKeyFile must be an absolute path", prefix)
		}
		if err := validateHookLines(i.PostUp); err != nil {
			return apperr.New(400, "%s: %v", prefix, err)
		}
		if err := validateHookLines(i.PostDown); err != nil {
			return apperr.New(400, "%s: %v", prefix, err)
		}
		for _, peer := range i.Peers {
			if !wgPubKeyRe.MatchString(peer.PublicKey) {
				return apperr.New(400, "%s: invalid peer publicKey", prefix)
			}
			if peer.HostID != "" && !hostIDs[peer.HostID] {
				return apperr.New(400, "%s: unknown peer host id %q", prefix, peer.HostID)
			}
			if peer.Interface != "" && !wgIfaceRe.MatchString(peer.Interface) {
				return apperr.New(400, "%s: invalid peer interface", prefix)
			}
			for _, addr := range peer.AllowedIPs {
				if _, _, err := net.ParseCIDR(addr); err != nil {
					return apperr.New(400, "%s: invalid allowedIPs entry %q", prefix, addr)
				}
			}
			if peer.Endpoint != "" {
				host, port, err := net.SplitHostPort(peer.Endpoint)
				if err != nil || host == "" {
					return apperr.New(400, "%s: invalid peer endpoint %q", prefix, peer.Endpoint)
				}
				if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
					return apperr.New(400, "%s: invalid peer endpoint port", prefix)
				}
			}
			if peer.PersistentKeepalive < 0 || peer.PersistentKeepalive > 65535 {
				return apperr.New(400, "%s: persistentKeepalive must be 0-65535", prefix)
			}
		}
	}
	return nil
}

// decodeWireGuardConfig parses the flat "<hostId>/<iface>" shape. Unknown or
// legacy keys are rejected so an old {hooks, interfaces} document must be
// converted before use.
func decodeWireGuardConfig(raw json.RawMessage) (wireguardConfig, error) {
	cfg := wireguardConfig{}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return cfg, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil, err
	}
	for key, entryRaw := range top {
		if _, _, ok := splitWGConfigKey(key); !ok {
			return nil, fmt.Errorf("invalid interface key %q (want \"<hostId>/<iface>\")", key)
		}
		var entry wgDesiredInterface
		if err := decodeConfig(entryRaw, &entry); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		cfg[key] = entry
	}
	return cfg, nil
}

func parseWireGuardConfig(raw json.RawMessage) wireguardConfig {
	cfg, err := decodeWireGuardConfig(raw)
	if err != nil {
		return wireguardConfig{}
	}
	return cfg
}

func loadWireGuardConfig(st *store.Store) wireguardConfig {
	return parseWireGuardConfig(st.ModuleConfig()["wireguard"])
}

func saveWireGuardConfig(st *store.Store, cfg wireguardConfig) error {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := validateWireGuardConfig(HostIDs(st), raw); err != nil {
		return err
	}
	return st.UpdateModuleConfig("wireguard", func(json.RawMessage) (json.RawMessage, error) {
		return raw, nil
	})
}

func saveWGHooks(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	iface, _ := input["interface"].(string)
	if !wgIfaceRe.MatchString(iface) {
		return nil, apperr.New(400, "invalid interface name")
	}
	host, ok := ctx.Store.GetHost(hostID)
	if !ok {
		return nil, apperr.New(404, "host not found")
	}

	hooks := WGHooks{
		// The private-key loader is managed separately and preserved on the host.
		PostUp:   filterWGKeyHooks(hookLines(input["postUp"])),
		PostDown: hookLines(input["postDown"]),
	}
	if err := validateHookLines(hooks.PostUp); err != nil {
		return nil, err
	}
	if err := validateHookLines(hooks.PostDown); err != nil {
		return nil, err
	}

	// Config is the source of truth; persist before touching the host. The
	// read-modify-write runs under the store lock so concurrent hook saves for
	// different interfaces do not drop each other.
	ids := HostIDs(ctx.Store)
	if err := ctx.Store.UpdateModuleConfig("wireguard", func(raw json.RawMessage) (json.RawMessage, error) {
		cfg := parseWireGuardConfig(raw)
		key := wgConfigKey(hostID, iface)
		desired := cfg[key]
		desired.PostUp = hooks.PostUp
		desired.PostDown = hooks.PostDown
		cfg[key] = desired
		out, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		if err := validateWireGuardConfig(ids, out); err != nil {
			return nil, err
		}
		return out, nil
	}); err != nil {
		return nil, err
	}

	target, err := sshTarget(host, ctx.Store, ctx.Vault)
	if err != nil {
		return nil, apperr.New(400, "%v", err)
	}
	out, err := remote.Run(target, wgHooksScriptAt("/etc/wireguard", iface, hooks))
	if err != nil {
		return nil, apperr.New(502, "save hooks failed: %v", err)
	}
	if !strings.Contains(out, "@@OK") {
		return nil, apperr.New(502, "host did not confirm the hook update")
	}

	updated := discoverHost(host, ctx.Store, ctx.Vault)
	_ = ctx.Store.Audit("wireguard.hooks", host.Name+"/"+iface, "postUp+postDown", "system")
	return map[string]any{
		"host":      updated,
		"interface": iface,
		"file":      "/etc/wireguard/" + iface + ".conf",
	}, nil
}

func hookLines(v any) []string {
	out := []string{}
	arr, ok := v.([]any)
	if !ok {
		if s, ok := v.(string); ok {
			arr = []any{s}
		} else {
			return out
		}
	}
	for _, item := range arr {
		line := strings.TrimSpace(fmt.Sprint(item))
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func validateHookLines(lines []string) error {
	if len(lines) > 20 {
		return apperr.New(400, "too many hook lines (max 20)")
	}
	for _, line := range lines {
		if strings.ContainsAny(line, "\r\n") || len(line) > 4096 {
			return apperr.New(400, "invalid hook line")
		}
	}
	return nil
}

// remapWireGuardHostIDs rewrites host-id keys and peer references after an
// import. Interfaces for hosts that were not imported are dropped; peer links
// to such hosts are cleared but the peer itself is kept.
func remapWireGuardHostIDs(raw json.RawMessage, ids map[string]string) (json.RawMessage, error) {
	cfg, err := decodeWireGuardConfig(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]wgDesiredInterface, len(cfg))
	for key, entry := range cfg {
		hostID, iface, ok := splitWGConfigKey(key)
		if !ok {
			continue
		}
		newID, ok := ids[hostID]
		if !ok {
			continue
		}
		for i := range entry.Peers {
			peerHost := entry.Peers[i].HostID
			if peerHost == "" {
				continue
			}
			if mapped, ok := ids[peerHost]; ok {
				entry.Peers[i].HostID = mapped
			} else {
				entry.Peers[i].HostID = ""
				entry.Peers[i].Interface = ""
			}
		}
		newKey := wgConfigKey(newID, iface)
		if _, exists := out[newKey]; exists {
			continue
		}
		out[newKey] = entry
	}
	return json.Marshal(out)
}

// wgHooksScriptAt rewrites only PostUp/PostDown lines in the interface config.
// The config is never printed: awk reads it on the host and writes a temp file,
// so private key material never leaves the machine.
func wgHooksScriptAt(dir, iface string, hooks WGHooks) string {
	var block strings.Builder
	for _, line := range hooks.PostUp {
		block.WriteString("PostUp = " + line + "\n")
	}
	for _, line := range hooks.PostDown {
		block.WriteString("PostDown = " + line + "\n")
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(block.String()))
	return fmt.Sprintf(`set -e
DIR="%s"
IFACE="%s"
FILE="$DIR/$IFACE.conf"
[ -e "$FILE" ] || { echo "missing $FILE" >&2; exit 1; }
BAK="$FILE.homelab-bak"
# wg-quick derives the interface name from the file name, so the temp copy must
# still be called <iface>.conf or validation fails on a perfectly good config.
TMPDIR="$(mktemp -d "$FILE.d.XXXXXX")"
TMP="$TMPDIR/$IFACE.conf"
HOOKS="$TMPDIR/hooks"
KEYLINE="$TMPDIR/keyline"
trap 'rm -rf "$TMPDIR"' EXIT
cp -p "$FILE" "$BAK"
# Preserve any PostUp line that loads the private key; it is not editable here.
grep -E '^[[:space:]]*PostUp[[:space:]]*=.*private-key[[:space:]]' "$FILE" > "$KEYLINE" 2>/dev/null || true
printf '%%s' '%s' | base64 -d > "$HOOKS"
if [ -s "$KEYLINE" ]; then cat "$KEYLINE" >> "$HOOKS"; fi
awk -v hooks="$HOOKS" '
  /^[[:space:]]*\[Interface\][[:space:]]*$/ {
    print
    while ((getline l < hooks) > 0) print l
    close(hooks)
    next
  }
  /^[[:space:]]*(PostUp|PostDown)[[:space:]]*=/ { next }
  { print }
' "$FILE" > "$TMP"
if ! grep -Eq '^[[:space:]]*\[Interface\][[:space:]]*$' "$TMP"; then
  mv "$BAK" "$FILE"
  echo "config has no [Interface]; restored" >&2; exit 1
fi
if command -v wg-quick >/dev/null 2>&1 && ! wg-quick strip "$TMP" >/dev/null 2>&1; then
  mv "$BAK" "$FILE"
  echo "invalid wireguard config; restored" >&2; exit 1
fi
chmod 600 "$TMP"
mv "$TMP" "$FILE"
rm -f "$BAK"
echo saved
echo @@OK
`, dir, iface, b64)
}

func splitSections(raw string) map[string]string {
	markers := map[string]bool{
		"@@NOWG": true, "@@WG": true, "@@WGERR": true, "@@IFACES": true, "@@IFERR": true,
		"@@CONF": true, "@@PEERCONF": true, "@@ADDRS": true, "@@UNITS": true, "@@QUICK": true,
		"@@CONFIGS": true, "@@END": true,
	}
	out := map[string]string{}
	var current string
	var buf strings.Builder
	for _, line := range strings.Split(raw, "\n") {
		if markers[line] {
			if current != "" {
				out[current] = buf.String()
			}
			buf.Reset()
			current = line
			continue
		}
		buf.WriteString(line)
		buf.WriteString("\n")
	}
	if current != "" {
		out[current] = buf.String()
	}
	return out
}

// redactSecrets is defence-in-depth: if any private/preshared key value ever
// appears (it should always be "(hidden)"), it is replaced before the data is
// parsed or returned.
func redactSecrets(out string) string {
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "private key:") && !strings.HasSuffix(lower, "(hidden)") {
			lines[i] = "  private key: (hidden)"
		}
		if strings.HasPrefix(lower, "preshared key:") && !strings.HasSuffix(lower, "(hidden)") {
			lines[i] = "  preshared key: (hidden)"
		}
	}
	return strings.Join(lines, "\n")
}

func parseWGShowAll(out string) []WGInterface {
	ifaces := []WGInterface{}
	var cur *WGInterface
	var peer *WGPeer

	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)

		switch {
		case strings.HasPrefix(line, "interface: "):
			name := strings.TrimSpace(strings.TrimPrefix(line, "interface: "))
			ifaces = append(ifaces, WGInterface{Name: name, Addresses: []string{}, Peers: []WGPeer{}})
			cur = &ifaces[len(ifaces)-1]
			peer = nil
		case strings.HasPrefix(trimmed, "peer: "):
			if cur == nil {
				continue
			}
			cur.Peers = append(cur.Peers, WGPeer{PublicKey: strings.TrimSpace(strings.TrimPrefix(trimmed, "peer: "))})
			peer = &cur.Peers[len(cur.Peers)-1]
		case peer == nil && strings.HasPrefix(lower, "public key:"):
			if cur != nil {
				cur.PublicKey = strings.TrimSpace(strings.TrimPrefix(trimmed, "public key:"))
			}
		case peer == nil && strings.HasPrefix(lower, "listening port:"):
			if cur != nil {
				if port, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(trimmed, "listening port:"))); err == nil {
					cur.ListenPort = port
				}
			}
		case peer == nil && (strings.HasPrefix(lower, "private key:") || strings.HasPrefix(lower, "preshared key:")):
			// Never captured.
		case peer != nil && strings.HasPrefix(lower, "preshared key:"):
			// Never captured.
		case peer != nil && strings.HasPrefix(lower, "endpoint:"):
			v := strings.TrimSpace(strings.TrimPrefix(trimmed, "endpoint:"))
			if v == "(none)" {
				v = ""
			}
			peer.Endpoint = v
		case peer != nil && strings.HasPrefix(lower, "allowed ips:"):
			peer.AllowedIPs = strings.TrimSpace(strings.TrimPrefix(trimmed, "allowed ips:"))
		case peer != nil && strings.HasPrefix(lower, "latest handshake:"):
			peer.LatestHandshake = strings.TrimSpace(strings.TrimPrefix(trimmed, "latest handshake:"))
		case peer != nil && strings.HasPrefix(lower, "transfer:"):
			peer.Transfer = strings.TrimSpace(strings.TrimPrefix(trimmed, "transfer:"))
		case peer != nil && strings.HasPrefix(lower, "persistent keepalive:"):
			peer.PersistentKeepalive = strings.TrimSpace(strings.TrimPrefix(trimmed, "persistent keepalive:"))
		}
	}
	return ifaces
}

func parseAddresses(out string) map[string][]string {
	result := map[string][]string{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		name := fields[0]
		for _, f := range fields[2:] {
			if strings.Contains(f, "/") {
				result[name] = append(result[name], f)
			}
		}
	}
	return result
}

func parseUnits(out string) map[string][2]string {
	result := map[string][2]string{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			result[fields[0]] = [2]string{fields[1], fields[2]}
		}
	}
	return result
}

// InferTopology builds a node/link graph. Managed interfaces are nodes; peers
// that don't match a managed interface are shown as external (unmanaged) nodes.
// A peer is matched to a managed host by public key first, then by IP (allowed
// IPs or endpoint host vs. the host's management/WG addresses).
//
// Shape classification (star/mesh/hybrid) uses managed-node links only, so
// external clients don't distort it.
func InferTopology(hosts []HostResult) Topology {
	managed := map[string]WGNode{}
	registeredIPs := map[string]string{}
	ifaceCount := map[string]int{}
	for _, h := range hosts {
		for _, ifc := range h.Interfaces {
			if ifc.PublicKey != "" {
				ifaceCount[h.HostID]++
			}
		}
	}

	registerIP := func(ip, id string) {
		ip = strings.ToLower(strings.TrimSpace(ip))
		if ip == "" {
			return
		}
		if _, exists := registeredIPs[ip]; !exists {
			registeredIPs[ip] = id
		}
	}

	for _, h := range hosts {
		multi := ifaceCount[h.HostID] > 1
		for _, ifc := range h.Interfaces {
			if ifc.PublicKey == "" {
				continue
			}
			label := h.HostName
			if multi && ifc.Name != "" {
				label = h.HostName + " (" + ifc.Name + ")"
			}
			wgAddrs := make([]string, 0, len(ifc.Addresses))
			for _, a := range ifc.Addresses {
				if stripped := stripPrefix(a); stripped != "" {
					wgAddrs = append(wgAddrs, stripped)
				}
			}
			primary := h.Address
			if len(h.LocalIPs) > 0 {
				primary = h.LocalIPs[0]
			}
			node := WGNode{
				ID:                ifc.PublicKey,
				HostID:            h.HostID,
				HostName:          h.HostName,
				Interface:         ifc.Name,
				PublicKey:         ifc.PublicKey,
				Address:           primary,
				LocalIPs:          h.LocalIPs,
				ManagementAddress: h.Address,
				WGAddresses:       wgAddrs,
				Label:             label,
				ReadOnly:          ifc.ConfigFile == "",
			}
			if _, exists := managed[node.ID]; !exists {
				managed[node.ID] = node
			}
			registerIP(h.Address, node.ID)
			for _, ip := range h.LocalIPs {
				registerIP(ip, node.ID)
			}
			for _, a := range wgAddrs {
				registerIP(a, node.ID)
			}
		}
	}

	external := map[string]WGNode{}
	links := []WGLink{}
	linkSeen := map[string]bool{}
	addLink := func(from, to, via string) {
		if from == "" || to == "" || from == to {
			return
		}
		key := from + "\x00" + to
		reverse := to + "\x00" + from
		if linkSeen[key] || linkSeen[reverse] {
			return
		}
		linkSeen[key] = true
		links = append(links, WGLink{From: from, To: to, Via: via})
	}

	for _, h := range hosts {
		for _, ifc := range h.Interfaces {
			from := ifc.PublicKey
			if from == "" {
				continue
			}
			for _, peer := range ifc.Peers {
				if peer.PublicKey == "" {
					continue
				}
				if _, ok := managed[peer.PublicKey]; ok {
					addLink(from, peer.PublicKey, "key")
					continue
				}

				matched := ""
				for _, ip := range splitAllowedIPs(peer.AllowedIPs) {
					if id, ok := registeredIPs[strings.ToLower(ip)]; ok {
						matched = id
						break
					}
				}
				if matched == "" {
					if hostIP := endpointHost(peer.Endpoint); hostIP != "" {
						if id, ok := registeredIPs[strings.ToLower(hostIP)]; ok {
							matched = id
						}
					}
				}
				if matched != "" {
					addLink(from, matched, "ip")
					continue
				}

				id := "ext:" + peer.PublicKey
				if _, ok := external[id]; !ok {
					label := firstAllowedIP(peer.AllowedIPs)
					if label == "" {
						label = endpointHost(peer.Endpoint)
					}
					if label == "" {
						label = shortKey(peer.PublicKey)
					}
					external[id] = WGNode{
						ID: id, PublicKey: peer.PublicKey, External: true, Label: label,
						Endpoint: peer.Endpoint, AllowedIPs: peer.AllowedIPs,
						LatestHandshake: peer.LatestHandshake, Transfer: peer.Transfer,
					}
				}
				addLink(from, id, "key")
			}
		}
	}

	nodes := make([]WGNode, 0, len(managed)+len(external))
	for _, node := range managed {
		nodes = append(nodes, node)
	}
	for _, node := range external {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].External != nodes[j].External {
			return !nodes[i].External
		}
		if nodes[i].Label != nodes[j].Label {
			return nodes[i].Label < nodes[j].Label
		}
		return nodes[i].ID < nodes[j].ID
	})

	adj := map[string]map[string]bool{}
	for id := range managed {
		adj[id] = map[string]bool{}
	}
	for _, l := range links {
		if _, ok := managed[l.From]; !ok {
			continue
		}
		if _, ok := managed[l.To]; !ok {
			continue
		}
		adj[l.From][l.To] = true
		adj[l.To][l.From] = true
	}

	nodeCount := len(adj)
	managedEdges := 0
	degree := map[string]int{}
	for id, set := range adj {
		degree[id] = len(set)
		managedEdges += len(set)
	}
	managedEdges /= 2

	topo := Topology{
		Kind:          "unknown",
		Confidence:    "low",
		ManagedNodes:  nodeCount,
		ExternalNodes: len(external),
		Edges:         managedEdges,
		Nodes:         nodes,
		Links:         links,
	}

	if nodeCount < 2 {
		topo.Reason = "not enough managed WireGuard interfaces to infer a shape"
		return topo
	}
	if nodeCount == 2 {
		if managedEdges == 1 {
			topo.Kind = "star"
			topo.Confidence = "low"
			topo.Reason = "two managed nodes connected directly (point-to-point)"
		} else {
			topo.Reason = "two managed nodes with no managed link"
		}
		return topo
	}

	full := true
	for _, d := range degree {
		if d < nodeCount-1 {
			full = false
			break
		}
	}
	if full {
		topo.Kind = "mesh"
		topo.Confidence = "high"
		topo.Reason = "every managed node is linked to every other"
		return topo
	}

	hubs, leaves := 0, 0
	for _, d := range degree {
		switch d {
		case nodeCount - 1:
			hubs++
		case 1:
			leaves++
		}
	}
	if hubs == 1 && leaves == nodeCount-1 {
		topo.Kind = "star"
		topo.Confidence = "high"
		topo.Reason = "one hub is linked to all spokes"
		return topo
	}

	topo.Kind = "hybrid"
	topo.Confidence = "medium"
	topo.Reason = "partial connectivity or multiple hubs"
	return topo
}

// --- helpers -------------------------------------------------------------

// --- private-key source ---------------------------------------------------

// wgKeyHookRe matches `wg set <iface/%i> private-key <path>` and captures the
// path (quoted or bare).
var wgKeyHookRe = regexp.MustCompile(`(?i)\bwg\s+set\s+\S+\s+private-key\s+("[^"]*"|'[^']*'|\S+)`)

func findWGKeyHook(lines []string) (line, path string, ok bool) {
	for _, l := range lines {
		m := wgKeyHookRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		p := strings.Trim(m[1], `"'`)
		p = strings.TrimSuffix(p, ";")
		return l, p, true
	}
	return "", "", false
}

func filterWGKeyHooks(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if wgKeyHookRe.MatchString(l) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// isPlainKeyPath restricts permission checks to an absolute path with no shell
// metacharacters. Anything else is dynamic (process substitution, variables,
// globs) and cannot be stat'ed meaningfully.
func isPlainKeyPath(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 4096 {
		return false
	}
	return !strings.ContainsAny(p, " \t\r\n\"'$`<>|&;()*?[]{}!\\")
}

// statKeyFiles returns permission metadata for key files. It never reads the
// file contents.
func statKeyFiles(target remote.Target, paths []string) map[string]WGKeyFile {
	out := make(map[string]WGKeyFile, len(paths))
	if len(paths) == 0 {
		return out
	}
	raw, err := remote.Run(target, statKeyFilesScript(paths))
	if err != nil {
		for _, p := range paths {
			out[p] = WGKeyFile{Path: p, Error: "cannot stat key file"}
		}
		return out
	}
	return parseKeyFileStats(raw)
}

func statKeyFilesScript(paths []string) string {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = remote.ShellQuote(p)
	}
	return fmt.Sprintf(`for p in %s; do
  printf '@@KEY %%s\n' "$p"
  if [ -f "$p" ]; then
    if m=$(stat -c '%%a %%u %%g %%s' "$p" 2>/dev/null); then
      printf '@@STAT %%s\n' "$m"
    elif m=$(stat -f '%%Lp %%u %%g %%z' "$p" 2>/dev/null); then
      printf '@@STAT %%s\n' "$m"
    else
      printf '@@STAT unknown\n'
    fi
  else
    printf '@@STAT missing\n'
  fi
done
echo @@END
`, strings.Join(quoted, " "))
}

func parseKeyFileStats(raw string) map[string]WGKeyFile {
	out := map[string]WGKeyFile{}
	var cur string
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "@@KEY "):
			cur = strings.TrimSpace(strings.TrimPrefix(line, "@@KEY "))
			out[cur] = WGKeyFile{Path: cur}
		case cur == "":
			continue
		case strings.HasPrefix(line, "@@STAT "):
			v := strings.TrimSpace(strings.TrimPrefix(line, "@@STAT "))
			kf := out[cur]
			switch v {
			case "missing":
				kf.Error = "file not found"
			case "unknown":
				kf.Error = "cannot stat file"
			default:
				fields := strings.Fields(v)
				if len(fields) < 3 {
					kf.Error = "unexpected stat output"
					break
				}
				kf.Exists = true
				kf.Regular = true
				kf.Mode = fields[0]
				kf.UID, _ = strconv.Atoi(fields[1])
				kf.GID, _ = strconv.Atoi(fields[2])
				if mode, err := strconv.ParseInt(fields[0], 8, 32); err == nil {
					kf.RootOnly = kf.UID == 0 && (mode&0o077) == 0
				}
			}
			out[cur] = kf
		}
	}
	return out
}

func stripPrefix(addr string) string {
	if i := strings.IndexByte(addr, '/'); i >= 0 {
		return addr[:i]
	}
	return addr
}

func parseWGInterfaces(out string) map[string]bool {
	set := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name != "" {
			set[name] = true
		}
	}
	return set
}

// parseWGHooks reads the grep output from the @@CONF section. Only PostUp and
// PostDown lines are ever requested from the host.
func parseWGHooks(raw string) map[string]WGHooks {
	out := map[string]WGHooks{}
	var cur string
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "@@IFACE ") {
			cur = strings.TrimSpace(strings.TrimPrefix(line, "@@IFACE "))
			if _, ok := out[cur]; !ok {
				out[cur] = WGHooks{PostUp: []string{}, PostDown: []string{}}
			}
			continue
		}
		if cur == "" {
			continue
		}
		i := strings.Index(line, "=")
		if i <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		val := strings.TrimSpace(line[i+1:])
		h := out[cur]
		switch key {
		case "PostUp":
			h.PostUp = append(h.PostUp, val)
		case "PostDown":
			h.PostDown = append(h.PostDown, val)
		}
		out[cur] = h
	}
	return out
}

// parseWGPeerEndpoints reads the @@PEERCONF grep: each [Peer] block's
// PublicKey and literal Endpoint. The config file keeps a configured hostname
// where `wg show` reports the resolved IP.
func parseWGPeerEndpoints(raw string) map[string]map[string]string {
	out := map[string]map[string]string{}
	iface := ""
	pub := ""
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "@@PEERIFACE ") {
			iface = strings.TrimSpace(strings.TrimPrefix(line, "@@PEERIFACE "))
			if _, ok := out[iface]; !ok {
				out[iface] = map[string]string{}
			}
			pub = ""
			continue
		}
		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lower, "[peer]"):
			pub = ""
		case strings.HasPrefix(lower, "publickey"):
			if _, v, ok := strings.Cut(line, "="); ok {
				pub = strings.TrimSpace(v)
			}
		case strings.HasPrefix(lower, "endpoint"):
			if _, v, ok := strings.Cut(line, "="); ok && pub != "" {
				if ep := strings.TrimSpace(v); ep != "" && ep != "(none)" {
					out[iface][pub] = ep
				}
			}
		}
	}
	return out
}

// detectLocalIPs returns the host's non-WireGuard, non-virtual addresses,
// IPv4 first. This is the machine's real LAN address, distinct from the WG
// tunnel address.
func detectLocalIPs(addrs map[string][]string, wgIfaces map[string]bool) []string {
	var v4, v6 []string
	seen := map[string]bool{}
	for iface, list := range addrs {
		if wgIfaces[iface] || skipIface(iface) {
			continue
		}
		for _, addr := range list {
			ipStr := stripPrefix(addr)
			ip := net.ParseIP(ipStr)
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			if seen[ipStr] {
				continue
			}
			seen[ipStr] = true
			if ip.To4() != nil {
				v4 = append(v4, ipStr)
			} else {
				v6 = append(v6, ipStr)
			}
		}
	}
	sort.Strings(v4)
	sort.Strings(v6)
	return append(v4, v6...)
}

func skipIface(name string) bool {
	if name == "lo" {
		return true
	}
	for _, prefix := range []string{
		"wg", "tun", "tap", "docker", "veth", "br-", "virbr", "cni",
		"flannel", "podman", "vxlan", "dummy", "tailscale", "zt",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func splitAllowedIPs(allowed string) []string {
	out := []string{}
	for _, part := range strings.Split(allowed, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, stripPrefix(part))
	}
	return out
}

func firstAllowedIP(allowed string) string {
	for _, ip := range splitAllowedIPs(allowed) {
		if ip == "0.0.0.0" || ip == "::" {
			continue
		}
		return ip
	}
	return ""
}

func endpointHost(endpoint string) string {
	e := strings.TrimSpace(endpoint)
	if e == "" {
		return ""
	}
	if strings.HasPrefix(e, "[") {
		if i := strings.Index(e, "]"); i > 0 {
			return e[1:i]
		}
	}
	if i := strings.LastIndex(e, ":"); i > 0 {
		return e[:i]
	}
	return e
}

func shortKey(key string) string {
	if len(key) > 16 {
		return key[:16] + "..."
	}
	return key
}
