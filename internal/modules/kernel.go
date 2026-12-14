package modules

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/remote"
	"metronome/internal/store"
	"metronome/internal/vault"
)

// Kernel parameters live in two managed drop-ins. The group file has a lower
// number, so sysctl --system applies it first and the per-host file overrides
// it. Only these files are read or written; vendor drop-ins are untouched.
const (
	kernelDir       = "/etc/sysctl.d"
	kernelFile      = "90-metronome-kernel.conf"
	kernelGroupFile = "80-metronome-group.conf"
)

type KernelParam struct {
	Key      string `json:"key"`
	Category string `json:"category"`
	Type     string `json:"type"`
	Default  string `json:"default"`
	Desc     string `json:"description,omitempty"`
}

var kernelCatalog = []KernelParam{
	{"net.ipv4.ip_forward", "network", "bool", "0", "Route IPv4 packets between interfaces"},
	{"net.ipv6.conf.all.forwarding", "network", "bool", "0", "Route IPv6 packets between interfaces"},
	{"net.ipv4.conf.all.rp_filter", "network", "int", "2", "Reverse-path filtering (1 strict, 2 loose)"},
	{"net.ipv4.tcp_syncookies", "network", "bool", "1", "SYN flood protection"},
	{"net.ipv4.tcp_fastopen", "network", "int", "1", "TCP Fast Open client/server bits"},
	{"net.ipv4.tcp_congestion_control", "network", "string", "cubic", "Default TCP congestion control algorithm"},
	{"net.ipv4.ip_local_port_range", "network", "string", "32768 60999", "Ephemeral port range (low high)"},
	{"net.core.somaxconn", "network", "int", "4096", "Maximum listen backlog"},
	{"net.core.rmem_max", "network", "int", "212992", "Maximum socket receive buffer"},
	{"net.core.wmem_max", "network", "int", "212992", "Maximum socket send buffer"},
	{"net.bridge.bridge-nf-call-iptables", "network", "bool", "1", "Pass bridged IPv4 to iptables (needs br_netfilter)"},
	{"fs.file-max", "fs", "int", "1048576", "System-wide open file limit"},
	{"fs.inotify.max_user_watches", "fs", "int", "8192", "Maximum inotify watches per user"},
	{"vm.swappiness", "vm", "int", "60", "Kernel swap tendency (0-100)"},
	{"vm.max_map_count", "vm", "int", "65530", "Maximum memory map areas per process"},
	{"vm.overcommit_memory", "vm", "int", "0", "Memory overcommit policy (0/1/2)"},
	{"kernel.pid_max", "kernel", "int", "4194304", "Maximum PID value"},
	{"kernel.sysrq", "kernel", "int", "176", "Magic SysRq key mask"},
}

type KernelEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type KernelHost struct {
	HostID       string            `json:"hostId"`
	HostName     string            `json:"hostName"`
	Address      string            `json:"address"`
	Username     string            `json:"username"`
	OK           bool              `json:"ok"`
	Error        string            `json:"error,omitempty"`
	Dir          string            `json:"dir"`
	GroupName    string            `json:"groupName,omitempty"`
	GroupFile    string            `json:"groupFile,omitempty"`
	Values       map[string]string `json:"values"`
	Missing      []string          `json:"missing"`
	Entries      []KernelEntry     `json:"entries"`
	GroupEntries []KernelEntry     `json:"groupEntries"`
}

// KernelGroup is the lower-priority default set applied to every host in a
// host group. Entries come from the definitive config.
type KernelGroup struct {
	Name      string        `json:"name"`
	HostCount int           `json:"hostCount"`
	File      string        `json:"file"`
	Entries   []KernelEntry `json:"entries"`
}

// KernelGroupApply reports the per-host outcome of writing a group file.
type KernelGroupApply struct {
	HostID   string `json:"hostId"`
	HostName string `json:"hostName"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Output   string `json:"output,omitempty"`
}

type KernelDiscovery struct {
	ReadOnly  bool          `json:"readOnly"`
	Notice    string        `json:"notice"`
	Dir       string        `json:"dir"`
	GroupFile string        `json:"groupFile"`
	Catalog   []KernelParam `json:"catalog"`
	Hosts     []KernelHost  `json:"hosts"`
	Groups    []KernelGroup `json:"groups"`
}

func Kernel() *Module {
	return &Module{
		ID:             "kernel",
		Name:           "Kernel parameters",
		Description:    "Set sysctl kernel parameters on a host.",
		Category:       "system",
		Requires:       []string{"ssh"},
		ConfigSchema:   []Field{},
		ValidateConfig: validateKernelConfig,
		RemapHostIDs:   remapKernelHostIDs,
		Actions: []Action{
			{
				ID:          "discover",
				Name:        "Scan",
				Description: "Read the current parameters (read-only).",
				InputSchema: []Field{{Name: "hostId", Type: "string", Label: "Host (optional)"}},
				Background:  true,
				Run:         discoverKernel,
			},
			{
				ID:          "adopt",
				Name:        "Save discovered config",
				Description: "Copy this host's current parameters into the definitive config.",
				InputSchema: []Field{{Name: "hostId", Type: "string", Label: "Host", Required: true}},
				Run:         adoptKernel,
			},
			{
				ID:          "apply",
				Name:        "Save",
				Description: "Write and apply the parameter list.",
				InputSchema: []Field{{Name: "hostId", Type: "string", Label: "Host", Required: true}},
				Run:         applyKernel,
			},
			{
				ID:          "adopt-group",
				Name:        "Save discovered group",
				Description: "Copy the group file currently on the hosts into the definitive config.",
				InputSchema: []Field{{Name: "group", Type: "string", Label: "Group", Required: true}},
				Run:         adoptKernelGroup,
			},
			{
				ID:          "apply-group",
				Name:        "Save group",
				Description: "Write the lower-priority group defaults to every host in the group.",
				InputSchema: []Field{{Name: "group", Type: "string", Label: "Group", Required: true}},
				Run:         applyKernelGroup,
			},
		},
	}
}

func discoverKernel(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	hosts := selectHosts(ctx.Store, hostID)
	results := scanHosts(hosts, 6, func(h store.Host) KernelHost {
		return scanKernelHost(h, ctx.Store, ctx.Vault)
	})

	return KernelDiscovery{
		ReadOnly:  true,
		Notice:    "Read-only. Only the managed 80-metronome-group.conf and 90-metronome-kernel.conf files are read.",
		Dir:       kernelDir,
		GroupFile: kernelGroupFile,
		Catalog:   kernelCatalog,
		Hosts:     results,
		Groups:    buildKernelGroups(ctx.Store),
	}, nil
}

func scanKernelHost(host store.Host, st *store.Store, v *vault.Vault) KernelHost {
	res := KernelHost{
		HostID:       host.ID,
		HostName:     host.Name,
		Address:      host.Address,
		Username:     host.Username,
		Dir:          kernelDir,
		GroupName:    host.GroupName,
		GroupFile:    kernelGroupFile,
		Values:       map[string]string{},
		Missing:      []string{},
		Entries:      []KernelEntry{},
		GroupEntries: []KernelEntry{},
	}

	target, err := sshTarget(host, st, v)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	out, err := remote.RunUser(target, kernelDiscoverScript())
	if err != nil {
		res.Error = err.Error()
		return res
	}

	values, missing, hostContent, groupContent := parseKernelOutput(out)
	res.Values = values
	res.Missing = missing
	res.Entries = parseKernelEntries(hostContent)
	res.GroupEntries = parseKernelEntries(groupContent)
	res.OK = true
	return res
}

func kernelDiscoverScript() string {
	keys := make([]string, 0, len(kernelCatalog))
	for _, p := range kernelCatalog {
		keys = append(keys, p.Key)
	}
	return fmt.Sprintf(`host=%s/%s
group=%s/%s
echo @@FILE
[ -e "$host" ] && cat "$host" 2>/dev/null || true
echo @@GROUPFILE
[ -e "$group" ] && cat "$group" 2>/dev/null || true
echo @@VALUES
for k in %s; do
  if v=$(sysctl -n "$k" 2>/dev/null); then
    printf '@@KV %%s=%%s\n' "$k" "$v"
  else
    printf '@@MISSING %%s\n' "$k"
  fi
done
echo @@END
`, kernelDir, kernelFile, kernelDir, kernelGroupFile, strings.Join(keys, " "))
}

func parseKernelOutput(raw string) (map[string]string, []string, string, string) {
	values := map[string]string{}
	missing := []string{}
	hostContent := ""
	groupContent := ""
	for _, s := range splitByMarkers(raw) {
		switch {
		case s.header == "@@FILE":
			hostContent = strings.TrimRight(s.body, "\n")
		case s.header == "@@GROUPFILE":
			groupContent = strings.TrimRight(s.body, "\n")
		case strings.HasPrefix(s.header, "@@KV "):
			kv := strings.TrimPrefix(s.header, "@@KV ")
			if i := strings.Index(kv, "="); i > 0 {
				values[kv[:i]] = kv[i+1:]
			}
		case strings.HasPrefix(s.header, "@@MISSING "):
			missing = append(missing, strings.TrimSpace(strings.TrimPrefix(s.header, "@@MISSING ")))
		}
	}
	return values, missing, hostContent, groupContent
}

// parseKernelEntries reads active "key = value" lines, preserving file order.
func parseKernelEntries(content string) []KernelEntry {
	entries := []KernelEntry{}
	for _, line := range strings.Split(content, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		i := strings.Index(t, "=")
		if i <= 0 {
			continue
		}
		entries = append(entries, KernelEntry{
			Key:   strings.TrimSpace(t[:i]),
			Value: strings.TrimSpace(t[i+1:]),
		})
	}
	return entries
}

func applyKernel(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	host, ok := ctx.Store.GetHost(hostID)
	if !ok {
		return nil, apperr.New(404, "host not found")
	}

	values, err := parseSysctlValues(input["values"])
	if err != nil {
		return nil, err
	}

	if err := saveKernelHostValues(ctx.Store, host.ID, values); err != nil {
		return nil, apperr.New(500, "save config: %v", err)
	}

	target, err := sshTarget(host, ctx.Store, ctx.Vault)
	if err != nil {
		return nil, apperr.New(400, "%v", err)
	}
	content := renderKernelEntries(values)
	out, err := remote.Run(target, kernelApplyScript(kernelFile, content, false))
	if err != nil {
		return nil, apperr.New(502, "save failed: %v", err)
	}
	if !strings.Contains(out, "@@OK") {
		return nil, apperr.New(502, "host did not confirm the kernel update")
	}

	updated := scanKernelHost(host, ctx.Store, ctx.Vault)
	_ = ctx.Store.Audit("kernel.apply", host.Name, kernelFile, "system")
	return map[string]any{
		"host":   updated,
		"file":   kernelFile,
		"output": strings.TrimSpace(out),
	}, nil
}

// parseSysctlValues normalizes and validates an action's key/value map, dropping
// empty rows so a cleared input removes the parameter.
func parseSysctlValues(raw any) (map[string]string, error) {
	values := map[string]string{}
	m, ok := raw.(map[string]any)
	if !ok {
		return values, nil
	}
	for k, v := range m {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(fmt.Sprint(v))
		if key == "" || val == "" {
			continue
		}
		if err := validateSysctl(key, val); err != nil {
			return nil, err
		}
		values[key] = val
	}
	return values, nil
}

var kernelGroupRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// applyKernelGroup persists the group defaults (the config is the source of
// truth) and writes the lower-priority file to every host in the group.
func adoptKernel(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	host, ok := ctx.Store.GetHost(hostID)
	if !ok {
		return nil, apperr.New(404, "host not found")
	}
	scanned := scanKernelHost(host, ctx.Store, ctx.Vault)
	if !scanned.OK {
		return nil, apperr.New(502, "scan failed: %s", scanned.Error)
	}
	if err := saveKernelHostValues(ctx.Store, host.ID, kernelEntriesMap(scanned.Entries)); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("kernel.adopt", host.Name, kernelFile, "system")
	return map[string]any{"host": scanned, "file": kernelFile}, nil
}

func adoptKernelGroup(ctx *Context, input map[string]any) (any, error) {
	group, _ := input["group"].(string)
	group = strings.TrimSpace(group)
	if !kernelGroupRe.MatchString(group) {
		return nil, apperr.New(400, "invalid group name")
	}
	hosts := hostsInGroup(ctx.Store, group)
	if len(hosts) == 0 {
		return nil, apperr.New(404, "no hosts in group")
	}
	results := scanHosts(hosts, 6, func(h store.Host) KernelHost {
		return scanKernelHost(h, ctx.Store, ctx.Vault)
	})
	entries := []KernelEntry{}
	found := false
	for _, r := range results {
		if r.OK {
			entries = r.GroupEntries
			found = true
			break
		}
	}
	if !found {
		return nil, apperr.New(502, "could not read the group file from any host")
	}
	if err := saveKernelGroup(ctx.Store, group, kernelEntriesMap(entries)); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("kernel.group.adopt", group, kernelGroupFile, "system")
	return map[string]any{"group": group, "file": kernelGroupFile, "hosts": results}, nil
}

func kernelEntriesMap(entries []KernelEntry) map[string]string {
	out := map[string]string{}
	for _, e := range entries {
		if e.Key != "" {
			out[e.Key] = e.Value
		}
	}
	return out
}

func applyKernelGroup(ctx *Context, input map[string]any) (any, error) {
	group, _ := input["group"].(string)
	group = strings.TrimSpace(group)
	if !kernelGroupRe.MatchString(group) {
		return nil, apperr.New(400, "invalid group name")
	}
	values, err := parseSysctlValues(input["values"])
	if err != nil {
		return nil, err
	}

	if err := saveKernelGroup(ctx.Store, group, values); err != nil {
		return nil, err
	}

	hosts := hostsInGroup(ctx.Store, group)
	ctx.report(fmt.Sprintf("Applying group %s to %d host(s)", group, len(hosts)), 0, len(hosts))
	var completed atomic.Int64
	results := scanHosts(hosts, 6, func(h store.Host) KernelGroupApply {
		res := applyKernelGroupHost(h, values, ctx.Store, ctx.Vault)
		if res.OK {
			ctx.report(h.Name+" updated", int(completed.Add(1)), len(hosts))
		} else {
			ctx.report(h.Name+": "+res.Error, int(completed.Add(1)), len(hosts))
		}
		return res
	})

	_ = ctx.Store.Audit("kernel.group.apply", group, kernelGroupFile, "system")
	return map[string]any{
		"group": group,
		"file":  kernelGroupFile,
		"hosts": results,
	}, nil
}

func applyKernelGroupHost(host store.Host, values map[string]string, st *store.Store, v *vault.Vault) KernelGroupApply {
	res := KernelGroupApply{HostID: host.ID, HostName: host.Name}
	target, err := sshTarget(host, st, v)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	content := renderKernelEntries(values)
	out, err := remote.Run(target, kernelApplyScript(kernelGroupFile, content, true))
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if !strings.Contains(out, "@@OK") {
		res.Error = "host did not confirm the kernel update"
		return res
	}
	res.OK = true
	res.Output = strings.TrimSpace(out)
	return res
}

// kernelConfig stores desired state: group defaults and per-host values keyed by
// host id, mirroring WireGuard's per-host hooks.
type kernelConfig struct {
	Groups map[string]map[string]string `json:"groups,omitempty"`
	Hosts  map[string]map[string]string `json:"hosts,omitempty"`
}

func parseKernelConfig(raw json.RawMessage) kernelConfig {
	kc := kernelConfig{
		Groups: map[string]map[string]string{},
		Hosts:  map[string]map[string]string{},
	}
	if len(raw) == 0 {
		return kc
	}
	if err := json.Unmarshal(raw, &kc); err != nil {
		return kernelConfig{Groups: map[string]map[string]string{}, Hosts: map[string]map[string]string{}}
	}
	if kc.Groups == nil {
		kc.Groups = map[string]map[string]string{}
	}
	if kc.Hosts == nil {
		kc.Hosts = map[string]map[string]string{}
	}
	return kc
}

func loadKernelConfig(st *store.Store) kernelConfig {
	return parseKernelConfig(st.ModuleConfig()["kernel"])
}

func saveKernelConfig(st *store.Store, kc kernelConfig) error {
	raw, err := json.Marshal(kc)
	if err != nil {
		return err
	}
	return st.UpdateModuleConfig("kernel", func(json.RawMessage) (json.RawMessage, error) {
		return raw, nil
	})
}

func loadKernelGroups(st *store.Store) map[string]map[string]string {
	return loadKernelConfig(st).Groups
}

func saveKernelGroups(st *store.Store, groups map[string]map[string]string) error {
	return st.UpdateModuleConfig("kernel", func(raw json.RawMessage) (json.RawMessage, error) {
		kc := parseKernelConfig(raw)
		kc.Groups = groups
		return json.Marshal(kc)
	})
}

// saveKernelGroup updates one group inside the locked read-modify-write so a
// concurrent group change is not lost.
func saveKernelGroup(st *store.Store, group string, values map[string]string) error {
	return st.UpdateModuleConfig("kernel", func(raw json.RawMessage) (json.RawMessage, error) {
		kc := parseKernelConfig(raw)
		if values == nil {
			delete(kc.Groups, group)
		} else {
			kc.Groups[group] = values
		}
		return json.Marshal(kc)
	})
}

// saveKernelHostValues records a host's parameters as desired state so they
// appear in the definitive config. Empty values remove the entry.
func saveKernelHostValues(st *store.Store, hostID string, values map[string]string) error {
	return st.UpdateModuleConfig("kernel", func(raw json.RawMessage) (json.RawMessage, error) {
		kc := parseKernelConfig(raw)
		if len(values) == 0 {
			delete(kc.Hosts, hostID)
		} else {
			kc.Hosts[hostID] = values
		}
		return json.Marshal(kc)
	})
}

func validateKernelConfig(hosts []store.Host, raw json.RawMessage) error {
	var cfg kernelConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return apperr.New(400, "kernel: %v", err)
	}
	hostIDs := hostIDSet(hosts)
	for group, values := range cfg.Groups {
		if !kernelGroupRe.MatchString(group) {
			return apperr.New(400, "kernel: invalid group name %q", group)
		}
		for key, value := range values {
			if err := validateSysctl(key, value); err != nil {
				return apperr.New(400, "kernel group %q: %v", group, err)
			}
		}
	}
	for hostID, values := range cfg.Hosts {
		if hostID == "" {
			return apperr.New(400, "kernel: host id is required")
		}
		if !hostIDs[hostID] {
			return apperr.New(400, "kernel: unknown host id %q", hostID)
		}
		for key, value := range values {
			if err := validateSysctl(key, value); err != nil {
				return apperr.New(400, "kernel host %q: %v", hostID, err)
			}
		}
	}
	return nil
}

// remapKernelHostIDs rewrites kernel.hosts keys after an import. Entries whose
// host was not imported are dropped.
func remapKernelHostIDs(raw json.RawMessage, ids map[string]string) (json.RawMessage, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	hostsRaw, ok := top["hosts"]
	if !ok {
		return raw, nil
	}
	var hosts map[string]json.RawMessage
	if err := json.Unmarshal(hostsRaw, &hosts); err != nil {
		return nil, err
	}
	remapped := make(map[string]json.RawMessage, len(hosts))
	for oldID, values := range hosts {
		newID, ok := ids[oldID]
		if !ok {
			continue
		}
		// Keep the first entry on a collision rather than overwriting.
		if _, exists := remapped[newID]; !exists {
			remapped[newID] = values
		}
	}
	if len(remapped) == 0 {
		delete(top, "hosts")
	} else {
		encoded, err := json.Marshal(remapped)
		if err != nil {
			return nil, err
		}
		top["hosts"] = encoded
	}
	return json.Marshal(top)
}

func buildKernelGroups(st *store.Store) []KernelGroup {
	configured := loadKernelGroups(st)
	counts := map[string]int{}
	for _, h := range st.ListHosts() {
		if h.GroupName != "" {
			counts[h.GroupName]++
		}
	}
	names := map[string]bool{}
	for name := range configured {
		names[name] = true
	}
	for name := range counts {
		names[name] = true
	}

	out := make([]KernelGroup, 0, len(names))
	for name := range names {
		out = append(out, KernelGroup{
			Name:      name,
			HostCount: counts[name],
			File:      kernelGroupFile,
			Entries:   entriesFromMap(configured[name]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func entriesFromMap(values map[string]string) []KernelEntry {
	keys := slices.Sorted(maps.Keys(values))
	out := make([]KernelEntry, 0, len(keys))
	for _, k := range keys {
		out = append(out, KernelEntry{Key: k, Value: values[k]})
	}
	return out
}

func renderKernelEntries(values map[string]string) string {
	keys := slices.Sorted(maps.Keys(values))

	var b strings.Builder
	b.WriteString("# Managed by Metronome. Edits are overwritten on save.\n")
	b.WriteString("# Generated: " + time.Now().UTC().Format(time.RFC3339) + "\n")
	b.WriteString("\n")
	for _, k := range keys {
		b.WriteString(k + " = " + values[k] + "\n")
	}
	return b.String()
}

var kernelKeyRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-/]*$`)

func validateSysctl(key, val string) error {
	if !kernelKeyRe.MatchString(key) {
		return apperr.New(400, "invalid parameter name: %s", key)
	}
	if val == "" || strings.ContainsAny(val, "\r\n") || len(val) > 4096 {
		return apperr.New(400, "invalid value for %s", key)
	}
	return nil
}

func kernelApplyScript(filename, content string, reloadSystem bool) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(content))
	reload := ""
	if reloadSystem {
		// The group file is lower priority: after applying it, re-run the whole
		// sysctl.d stack so the per-host file still wins.
		reload = fmt.Sprintf(`sysctl --system >/dev/null 2>&1 || true
[ -e "%s/%s" ] && sysctl -p "%s/%s" >/dev/null 2>&1 || true`, kernelDir, kernelFile, kernelDir, kernelFile)
	}
	return fmt.Sprintf(`set -e
DIR=%s
FILE="$DIR/%s"
mkdir -p "$DIR"
TMP="$FILE.metronome-tmp"
BAK="$FILE.metronome-bak"
had=0
if [ -e "$FILE" ]; then cp -p "$FILE" "$BAK"; had=1; fi
printf '%%s' '%s' | base64 -d > "$TMP"
mv "$TMP" "$FILE"
chmod 644 "$FILE"
if ! out=$(sysctl -p "$FILE" 2>&1); then
  if [ "$had" = 1 ]; then mv "$BAK" "$FILE"; else rm -f "$FILE"; fi
  sysctl --system >/dev/null 2>&1 || true
  printf '%%s\n' "$out" >&2
  exit 1
fi
%s
rm -f "$BAK"
echo "saved %s"
echo @@OK
`, kernelDir, filename, b64, reload, filename)
}
