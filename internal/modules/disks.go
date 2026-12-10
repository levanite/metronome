package modules

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homelab/internal/remote"
	"homelab/internal/store"
	"homelab/internal/vault"
)

// The remote script collects only the fields this module uses:
//   - lsblk with an explicit column list (no SERIAL/WWN/UUID columns).
//   - /proc/mounts, `df`, /proc/mdstat, btrfs/zfs status.
//   - `tune2fs -l` filtered to four state lines.
//   - `smartctl -H -A -l selftest -l error` (deliberately without `-i`, so
//     serial numbers, WWNs, and device identity strings are never transmitted).
//
// Nothing here reads keys or credentials. smartctl needs root, so the whole
// script runs under the host's privilege escalation like other modules.
const diskScript = `echo @@LSBLK
lsblk -J -b -o NAME,TYPE,SIZE,ROTA,MODEL,FSTYPE,MOUNTPOINT,PKNAME 2>/dev/null || echo '{}'
echo @@MOUNTS
cat /proc/mounts 2>/dev/null || true
echo @@DF
df -B1 -P 2>/dev/null | awk 'NR>1{ mp=$6; for(i=7;i<=NF;i++) mp=mp" "$i; printf "%s\t%s\t%s\t%s\t%s\t%s\n",$1,$2,$3,$4,$5,mp }'
echo @@MDSTAT
cat /proc/mdstat 2>/dev/null || true
echo @@BTRFS
if command -v btrfs >/dev/null 2>&1; then
  btrfs filesystem show 2>/dev/null || true
  for m in $(awk '$3=="btrfs"{print $2}' /proc/mounts 2>/dev/null | sort -u); do
    echo "@@BTRFSMNT $m"
    btrfs device stats "$m" 2>/dev/null || true
  done
fi
echo @@ZPOOL
if command -v zpool >/dev/null 2>&1; then
  zpool list -H -p -o name,size,alloc,free,health 2>/dev/null || true
  echo "@@ZSTATUS"
  zpool status -P 2>/dev/null || true
fi
echo @@TUNE2FS
for d in $(awk '$3 ~ /^ext[234]$/ && $1 ~ /^\/dev\//{print $1}' /proc/mounts 2>/dev/null | sort -u); do
  echo "@@TDEV $d"
  tune2fs -l "$d" 2>/dev/null | grep -Ei '^(Filesystem state|Last checked|Mount count|Errors behavior)' || true
done
echo @@SMART
if command -v smartctl >/dev/null 2>&1; then
  for d in $(lsblk -dno NAME,TYPE,SIZE -b 2>/dev/null | awk '$2=="disk" && $3>0 && $1 !~ /^(zram|ram|loop|nbd|rbd|sr|fd)/ {print $1}'); do
    echo "@@DEV $d"
    smartctl -H -A -l selftest -l error "/dev/$d" 2>/dev/null || true
  done
fi
echo @@END
`

type SmartInfo struct {
	Available     bool    `json:"available"`
	Health        string  `json:"health,omitempty"`
	TemperatureC  *int    `json:"temperatureC,omitempty"`
	PowerOnHours  *uint64 `json:"powerOnHours,omitempty"`
	ErrorLogCount *int    `json:"errorLogCount,omitempty"`
	SelfTest      string  `json:"selfTest,omitempty"`
	SelfTestHours *uint64 `json:"selfTestHours,omitempty"`
	Reallocated   *uint64 `json:"reallocated,omitempty"`
	Pending       *uint64 `json:"pending,omitempty"`
	Uncorrectable *uint64 `json:"uncorrectable,omitempty"`
	CRCCount      *uint64 `json:"crcErrors,omitempty"`
	MediaErrors   *uint64 `json:"mediaErrors,omitempty"`
}

type DiskInfo struct {
	Name       string    `json:"name"`
	Model      string    `json:"model,omitempty"`
	SizeBytes  uint64    `json:"sizeBytes"`
	Rotational bool      `json:"rotational"`
	Smart      SmartInfo `json:"smart"`
}

type FilesystemInfo struct {
	Device      string `json:"device"`
	Mount       string `json:"mount"`
	FSType      string `json:"fsType"`
	TotalBytes  uint64 `json:"totalBytes"`
	UsedBytes   uint64 `json:"usedBytes"`
	AvailBytes  uint64 `json:"availBytes"`
	UsePercent  int    `json:"usePercent"`
	State       string `json:"state,omitempty"`
	LastChecked string `json:"lastChecked,omitempty"`
	MountCount  string `json:"mountCount,omitempty"`
	BtrfsErrors int    `json:"btrfsErrors,omitempty"`
}

// RaidGroup is a pool/array (RAID, ZFS, btrfs) or a standalone disk. Hosts are
// grouped by these so the UI can show storage under its owning pool.
type RaidGroup struct {
	Kind        string           `json:"kind"` // raid | zfs | btrfs | disk | other
	Name        string           `json:"name"`
	Level       string           `json:"level,omitempty"`
	State       string           `json:"state,omitempty"`
	Health      string           `json:"health"` // ok | degraded | failing | unknown
	SizeBytes   uint64           `json:"sizeBytes"`
	UsedBytes   uint64           `json:"usedBytes"`
	Devices     []string         `json:"devices"`
	Disks       []DiskInfo       `json:"disks"`
	Filesystems []FilesystemInfo `json:"filesystems"`
	Warnings    []string         `json:"warnings"`
}

type DiskHost struct {
	HostID     string      `json:"hostId"`
	HostName   string      `json:"hostName"`
	Address    string      `json:"address"`
	Username   string      `json:"username"`
	OK         bool        `json:"ok"`
	Error      string      `json:"error,omitempty"`
	Groups     []RaidGroup `json:"groups"`
	Warnings   []string    `json:"warnings"`
	TotalBytes uint64      `json:"totalBytes"`
	UsedBytes  uint64      `json:"usedBytes"`
}

type DiskDiscovery struct {
	ReadOnly   bool       `json:"readOnly"`
	Notice     string     `json:"notice"`
	Hosts      []DiskHost `json:"hosts"`
	TotalDisks int        `json:"totalDisks"`
	Warnings   int        `json:"warnings"`
}

func Disks() *Module {
	return &Module{
		ID:           "disks",
		Name:         "Storage",
		Description:  "Read-only disk, filesystem, SMART, and RAID/pool health.",
		Category:     "storage",
		Requires:     []string{"ssh"},
		ConfigSchema: []Field{},
		Actions: []Action{
			{
				ID:          "discover",
				Name:        "Scan storage",
				Description: "Inspect block devices, filesystems, SMART, and RAID/pool state over SSH (read-only).",
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host (optional)"},
				},
				Background: true,
				Run: func(ctx *Context, input map[string]any) (any, error) {
					hostID, _ := input["hostId"].(string)
					hosts := ctx.Store.ListHosts()
					if hostID != "" {
						filtered := make([]store.Host, 0, 1)
						for _, h := range hosts {
							if h.ID == hostID {
								filtered = append(filtered, h)
							}
						}
						hosts = filtered
					}

					results := make([]DiskHost, len(hosts))
					var wg sync.WaitGroup
					sem := make(chan struct{}, 4)
					for i, h := range hosts {
						wg.Add(1)
						sem <- struct{}{}
						go func(i int, h store.Host) {
							defer wg.Done()
							defer func() { <-sem }()
							results[i] = scanHostDisks(h, ctx.Store, ctx.Vault)
						}(i, h)
					}
					wg.Wait()

					disc := DiskDiscovery{
						ReadOnly: true,
						Notice:   "Read-only. Serial numbers, WWNs, and keys are never read or shown.",
						Hosts:    results,
					}
					for _, h := range results {
						disc.Warnings += len(h.Warnings)
						for _, g := range h.Groups {
							disc.TotalDisks += len(g.Disks)
						}
					}
					return disc, nil
				},
			},
		},
	}
}

func scanHostDisks(host store.Host, st *store.Store, v *vault.Vault) DiskHost {
	res := DiskHost{
		HostID:   host.ID,
		HostName: host.Name,
		Address:  host.Address,
		Username: host.Username,
		Groups:   []RaidGroup{},
		Warnings: []string{},
	}

	target, err := sshTarget(host, st, v)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	// smartctl can be slow on spinning disks; allow more than the default.
	out, err := remote.RunTimeout(target, diskScript, 60*time.Second)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	groups, warnings, total, used, _ := analyzeDiskOutput(out)
	res.Groups = groups
	res.Warnings = warnings
	res.TotalBytes = total
	res.UsedBytes = used
	res.OK = true
	return res
}

// --- remote output parsing ------------------------------------------------

type rawSection struct {
	header string
	body   string
}

// splitByMarkers turns "@@HEADER" lines into sections. Unlike wireguard's fixed
// marker set this accepts dynamic headers such as "@@DEV sda".
func splitByMarkers(raw string) []rawSection {
	out := []rawSection{}
	var cur *rawSection
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "@@") {
			out = append(out, rawSection{header: strings.TrimSpace(line)})
			cur = &out[len(out)-1]
			continue
		}
		if cur != nil {
			cur.body += line + "\n"
		}
	}
	return out
}

func sectionBody(sections []rawSection, header string) string {
	for _, s := range sections {
		if s.header == header {
			return s.body
		}
	}
	return ""
}

func sectionsWithPrefix(sections []rawSection, prefix string) []rawSection {
	out := []rawSection{}
	for _, s := range sections {
		if strings.HasPrefix(s.header, prefix) {
			out = append(out, s)
		}
	}
	return out
}

type blockNode struct {
	Name       string
	Type       string
	Model      string
	FSType     string
	Mountpoint string
	Parent     string
	Size       uint64
	Rotational bool
}

type lsblkNode struct {
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Size       json.Number     `json:"size"`
	Rota       json.RawMessage `json:"rota"`
	Model      *string         `json:"model"`
	FSType     *string         `json:"fstype"`
	Mountpoint *string         `json:"mountpoint"`
	PKName     *string         `json:"pkname"`
	Children   []lsblkNode     `json:"children"`
}

type lsblkDoc struct {
	BlockDevices []lsblkNode `json:"blockdevices"`
}

func parseLSBLK(raw string) map[string]blockNode {
	out := map[string]blockNode{}
	var doc lsblkDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return out
	}
	var walk func(n lsblkNode)
	walk = func(n lsblkNode) {
		bn := blockNode{
			Name:       n.Name,
			Type:       n.Type,
			Size:       parseUint(string(n.Size)),
			Rotational: parseRota(n.Rota),
		}
		if n.Model != nil {
			bn.Model = strings.TrimSpace(*n.Model)
		}
		if n.FSType != nil {
			bn.FSType = *n.FSType
		}
		if n.Mountpoint != nil {
			bn.Mountpoint = *n.Mountpoint
		}
		if n.PKName != nil {
			bn.Parent = *n.PKName
		}
		out[n.Name] = bn
		for _, c := range n.Children {
			walk(c)
		}
	}
	for _, n := range doc.BlockDevices {
		walk(n)
	}
	return out
}

func parseRota(raw json.RawMessage) bool {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	return s == "true" || s == "1"
}

func parseUint(s string) uint64 {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" {
		return 0
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func firstUint(s string) uint64 {
	m := firstUintRe.FindString(strings.ReplaceAll(s, ",", ""))
	return parseUint(m)
}

var firstUintRe = regexp.MustCompile(`\d+`)

func baseName(p string) string {
	p = strings.TrimSuffix(strings.TrimSpace(p), "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// virtualDiskPrefixes are RAM-backed or virtual block devices. They have no
// SMART data and their capacity is not disk space, so they are omitted from the
// storage view (zram swap, ramdisks, loop mounts, network/optical devices).
var virtualDiskPrefixes = []string{"zram", "ram", "loop", "nbd", "rbd", "sr", "fd"}

func isVirtualDevice(name string) bool {
	for _, p := range virtualDiskPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// rootDisk walks PKNAME links until it reaches a whole disk. This handles
// partitions, LVM, dm-crypt, and similar stacks.
func rootDisk(name string, blocks map[string]blockNode) string {
	seen := map[string]bool{}
	cur := name
	for {
		if seen[cur] {
			return cur
		}
		seen[cur] = true
		n, ok := blocks[cur]
		if !ok || n.Type == "disk" || n.Parent == "" {
			return cur
		}
		cur = n.Parent
	}
}

type mountEntry struct {
	Device string
	Mount  string
	FSType string
}

var pseudoFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true,
	"cgroup": true, "cgroup2": true, "securityfs": true, "pstore": true,
	"debugfs": true, "tracefs": true, "configfs": true, "fusectl": true,
	"mqueue": true, "hugetlbfs": true, "bpf": true, "autofs": true,
	"binfmt_misc": true, "efivarfs": true, "ramfs": true, "overlay": true,
	"squashfs": true, "nsfs": true, "rpc_pipefs": true, "9p": true,
	"virtiofs": true, "nfs": true, "nfs4": true, "cifs": true, "smb3": true,
	"smbfs": true, "sshfs": true, "fuseblk": true, "fuse.gvfsd-fuse": true,
	"fuse.portal": true, "swap": true,
}

func parseProcMounts(raw string) []mountEntry {
	out := []mountEntry{}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		fs := f[2]
		if pseudoFSTypes[fs] || strings.HasPrefix(fs, "fuse.") {
			continue
		}
		out = append(out, mountEntry{
			Device: f[0],
			Mount:  unescapeMount(f[1]),
			FSType: fs,
		})
	}
	return out
}

func unescapeMount(s string) string {
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}

type dfUsage struct {
	Total uint64
	Used  uint64
	Avail uint64
	Pct   int
}

func parseDF(raw string) map[string]dfUsage {
	out := map[string]dfUsage{}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 6 {
			continue
		}
		mp := strings.TrimSpace(f[5])
		if mp == "" {
			continue
		}
		out[mp] = dfUsage{
			Total: parseUint(f[1]),
			Used:  parseUint(f[2]),
			Avail: parseUint(f[3]),
			Pct:   int(parseUint(strings.TrimSuffix(strings.TrimSpace(f[4]), "%"))),
		}
	}
	return out
}

type extHealth struct {
	State       string
	LastChecked string
	MountCount  string
}

func parseTune2fs(sections []rawSection) map[string]extHealth {
	out := map[string]extHealth{}
	for _, s := range sectionsWithPrefix(sections, "@@TDEV ") {
		dev := strings.TrimSpace(strings.TrimPrefix(s.header, "@@TDEV "))
		var h extHealth
		for _, line := range strings.Split(s.body, "\n") {
			key, val := splitKV(line)
			switch strings.ToLower(key) {
			case "filesystem state":
				h.State = val
			case "last checked":
				h.LastChecked = val
			case "mount count":
				h.MountCount = val
			}
		}
		if dev != "" {
			out[dev] = h
		}
	}
	return out
}

func parseBtrfsStats(sections []rawSection) map[string]int {
	out := map[string]int{}
	for _, s := range sectionsWithPrefix(sections, "@@BTRFSMNT ") {
		mount := strings.TrimSpace(strings.TrimPrefix(s.header, "@@BTRFSMNT "))
		total := 0
		for _, m := range btrfsErrRe.FindAllStringSubmatch(s.body, -1) {
			total += int(parseUint(m[1]))
		}
		out[mount] = total
	}
	return out
}

var btrfsErrRe = regexp.MustCompile(`_errs\s+(\d+)`)

func buildFilesystems(mounts []mountEntry, df map[string]dfUsage, ext map[string]extHealth, btrfsErrs map[string]int) []FilesystemInfo {
	out := make([]FilesystemInfo, 0, len(mounts))
	for _, m := range mounts {
		if isVirtualDevice(baseName(m.Device)) {
			continue
		}
		u := df[m.Mount]
		fi := FilesystemInfo{
			Device:     m.Device,
			Mount:      m.Mount,
			FSType:     m.FSType,
			TotalBytes: u.Total,
			UsedBytes:  u.Used,
			AvailBytes: u.Avail,
			UsePercent: u.Pct,
		}
		if strings.HasPrefix(m.FSType, "ext") {
			if h, ok := ext[m.Device]; ok {
				fi.State = h.State
				fi.LastChecked = h.LastChecked
				fi.MountCount = h.MountCount
			}
		}
		if m.FSType == "btrfs" {
			fi.BtrfsErrors = btrfsErrs[m.Mount]
		}
		out = append(out, fi)
	}
	return out
}

// --- RAID / pools ---------------------------------------------------------

type mdArray struct {
	Name        string
	Level       string
	State       string
	Active      bool
	Members     []string
	SizeBytes   uint64
	DisksTotal  int
	DisksActive int
}

var (
	mdNameRe   = regexp.MustCompile(`^md\d+$`)
	raidLvlRe  = regexp.MustCompile(`\b(raid\d+|linear|multipath)\b`)
	mdMemberRe = regexp.MustCompile(`[A-Za-z0-9._-]+\[\d+\]`)
	mdBlocksRe = regexp.MustCompile(`(\d+)\s+blocks`)
	mdCountRe  = regexp.MustCompile(`\[(\d+)/(\d+)\]`)
)

func parseMdstat(raw string) []mdArray {
	arrs := []mdArray{}
	lines := strings.Split(raw, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		idx := strings.Index(line, " : ")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if !mdNameRe.MatchString(name) {
			continue
		}
		rest := strings.TrimSpace(line[idx+3:])
		a := mdArray{
			Name:    name,
			Members: []string{},
			Active:  strings.Contains(rest, "active"),
		}
		if lv := raidLvlRe.FindString(rest); lv != "" {
			a.Level = lv
		}
		for _, m := range mdMemberRe.FindAllString(rest, -1) {
			member := strings.TrimSuffix(m, "]")
			if p := strings.Index(member, "["); p >= 0 {
				member = member[:p]
			}
			if member != "" {
				a.Members = append(a.Members, member)
			}
		}

		var detail strings.Builder
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "" || strings.HasPrefix(lines[j], "md") {
				break
			}
			detail.WriteString(lines[j])
			detail.WriteString("\n")
		}
		d := detail.String()
		if bm := mdBlocksRe.FindStringSubmatch(d); bm != nil {
			a.SizeBytes = parseUint(bm[1]) * 1024
		}
		if cm := mdCountRe.FindStringSubmatch(d); cm != nil {
			a.DisksTotal = int(parseUint(cm[1]))
			a.DisksActive = int(parseUint(cm[2]))
		}
		switch {
		case strings.Contains(d, "resync"):
			a.State = "resyncing"
		case strings.Contains(d, "recovery"):
			a.State = "recovering"
		case a.DisksTotal > 0 && a.DisksActive < a.DisksTotal:
			a.State = "degraded"
		case a.Active:
			a.State = "clean"
		default:
			a.State = "inactive"
		}
		arrs = append(arrs, a)
	}
	return arrs
}

type btrfsPool struct {
	Label   string
	Devices []string
}

var (
	btrfsLabelRe = regexp.MustCompile(`Label:\s*'([^']*)'`)
	btrfsDevRe   = regexp.MustCompile(`path\s+(/\S+)\s*$`)
)

func parseBtrfsShow(raw string) []btrfsPool {
	pools := []btrfsPool{}
	var cur *btrfsPool
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Label:") {
			p := btrfsPool{Devices: []string{}}
			if m := btrfsLabelRe.FindStringSubmatch(trimmed); m != nil {
				p.Label = m[1]
			}
			pools = append(pools, p)
			cur = &pools[len(pools)-1]
			continue
		}
		if cur == nil {
			continue
		}
		if m := btrfsDevRe.FindStringSubmatch(trimmed); m != nil {
			cur.Devices = append(cur.Devices, m[1])
		}
	}
	return pools
}

type zfsPool struct {
	Name    string
	Health  string
	Size    uint64
	Alloc   uint64
	Members []string
}

var (
	zfsStateRe = regexp.MustCompile(`^(ONLINE|DEGRADED|FAULTED|OFFLINE|UNAVAIL|REMOVED)$`)
	diskishRe  = regexp.MustCompile(`^(sd[a-z]+\d*|nvme\d+n\d+(p\d+)?|vd[a-z]+\d*|hd[a-z]+\d*|xvd[a-z]+\d*|md\d+|dm-\d+)$`)
)

func parseZpoolList(raw string) []zfsPool {
	pools := []zfsPool{}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) < 5 || f[0] == "" {
			continue
		}
		pools = append(pools, zfsPool{
			Name:    f[0],
			Size:    parseUint(f[1]),
			Alloc:   parseUint(f[2]),
			Health:  f[4],
			Members: []string{},
		})
	}
	return pools
}

func parseZpoolStatus(raw string) map[string][]string {
	out := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "pool:") {
			cur = strings.TrimSpace(strings.TrimPrefix(t, "pool:"))
			if _, ok := out[cur]; !ok {
				out[cur] = []string{}
			}
			continue
		}
		if cur == "" {
			continue
		}
		f := strings.Fields(t)
		if len(f) < 2 {
			continue
		}
		if !zfsStateRe.MatchString(strings.ToUpper(f[1])) {
			continue
		}
		name := f[0]
		switch {
		case strings.HasPrefix(name, "mirror"), strings.HasPrefix(name, "raidz"),
			strings.HasPrefix(name, "draid"), name == "NAME":
			continue
		}
		if strings.HasPrefix(name, "/dev/") {
			name = baseName(name)
		}
		if diskishRe.MatchString(name) {
			out[cur] = append(out[cur], name)
		}
	}
	return out
}

// --- SMART ----------------------------------------------------------------

var (
	smartHealthRe = regexp.MustCompile(`(?i)(?:overall-health self-assessment test result|SMART Health Status):\s*([A-Za-z]+)`)
	ataAttrRe     = regexp.MustCompile(`^\s*(\d{1,3})\s+(\S+)\s+0x[0-9a-fA-F]+\s+\d+\s+\d+\s+\d+\s+\S+\s+\S+\s+\S+\s+(.+)$`)
	nvmeKVRe      = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z0-9 _/()\-]*?):\s+(\S.*)$`)
	selftestPctRe = regexp.MustCompile(`(\d+)%\s+(\d+)`)
	nvmeTestRe    = regexp.MustCompile(`(?i)^\d+\s+(Short|Extended|Background|Offline|Reserved)\b`)
	ataErrRe      = regexp.MustCompile(`^Error \d+ \[`)
	allIntRe      = regexp.MustCompile(`\d+`)
)

var selftestPhrases = []struct {
	needle string
	canon  string
}{
	{"completed without error", "Completed without error"},
	{"completed: read failure", "Completed: read failure"},
	{"completed: unknown failure", "Completed: unknown failure"},
	{"completed: fatal", "Completed: fatal error"},
	{"fatal error", "Fatal error"},
	{"aborted", "Aborted"},
	{"interrupted", "Interrupted"},
	{"in progress", "In progress"},
}

func parseSmartSections(sections []rawSection) map[string]SmartInfo {
	out := map[string]SmartInfo{}
	for _, s := range sectionsWithPrefix(sections, "@@DEV ") {
		dev := strings.TrimSpace(strings.TrimPrefix(s.header, "@@DEV "))
		if dev != "" {
			out[dev] = parseSmart(s.body)
		}
	}
	return out
}

func parseSmart(body string) SmartInfo {
	sm := SmartInfo{Health: "UNKNOWN"}
	got := false
	errEntries := 0
	sawNoErrors := false

	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)

		if m := smartHealthRe.FindStringSubmatch(t); m != nil {
			sm.Health = strings.ToUpper(m[1])
			got = true
		}

		if m := ataAttrRe.FindStringSubmatch(line); m != nil {
			id := m[1]
			raw := firstUint(m[3])
			switch id {
			case "5":
				sm.Reallocated = u64Ptr(raw)
			case "9":
				sm.PowerOnHours = u64Ptr(raw)
			case "190", "194":
				sm.TemperatureC = intPtr(int(raw))
			case "197":
				sm.Pending = u64Ptr(raw)
			case "198":
				sm.Uncorrectable = u64Ptr(raw)
			case "199":
				sm.CRCCount = u64Ptr(raw)
			}
			got = true
			continue
		}

		if m := nvmeKVRe.FindStringSubmatch(t); m != nil {
			key := strings.ToLower(m[1])
			val := firstUint(m[2])
			switch {
			case strings.Contains(key, "power on hours"):
				sm.PowerOnHours = u64Ptr(val)
			case strings.Contains(key, "media and data integrity errors"):
				sm.MediaErrors = u64Ptr(val)
			case strings.Contains(key, "error information log entries"):
				sm.ErrorLogCount = intPtr(int(val))
			case strings.Contains(key, "temperature"):
				sm.TemperatureC = intPtr(int(val))
			}
		}

		if status, hours, ok := parseSelfTestLine(t); ok {
			sm.SelfTest = status
			if hours >= 0 {
				sm.SelfTestHours = u64Ptr(uint64(hours))
			}
			got = true
		}

		if strings.Contains(t, "No Errors Logged") {
			sawNoErrors = true
			got = true
		}
		if ataErrRe.MatchString(t) {
			errEntries++
		}
	}

	if sm.ErrorLogCount == nil && (sawNoErrors || errEntries > 0) {
		sm.ErrorLogCount = intPtr(errEntries)
	}
	sm.Available = got
	return sm
}

func parseSelfTestLine(t string) (string, int, bool) {
	low := strings.ToLower(t)
	status := ""
	for _, p := range selftestPhrases {
		if strings.Contains(low, p.needle) {
			status = p.canon
			break
		}
	}
	if status == "" {
		return "", 0, false
	}
	isATA := strings.HasPrefix(t, "#")
	isNVMe := nvmeTestRe.MatchString(t)
	if !isATA && !isNVMe {
		return "", 0, false
	}
	if isATA {
		if m := selftestPctRe.FindStringSubmatch(t); m != nil {
			return status, int(parseUint(m[2])), true
		}
	}
	if nums := allIntRe.FindAllString(t, -1); len(nums) > 0 {
		return status, int(parseUint(nums[len(nums)-1])), true
	}
	return status, -1, true
}

// --- grouping -------------------------------------------------------------

func analyzeDiskOutput(raw string) ([]RaidGroup, []string, uint64, uint64, int) {
	sections := splitByMarkers(raw)

	blocks := parseLSBLK(sectionBody(sections, "@@LSBLK"))
	mounts := parseProcMounts(sectionBody(sections, "@@MOUNTS"))
	df := parseDF(sectionBody(sections, "@@DF"))
	ext := parseTune2fs(sections)
	btrfsErrs := parseBtrfsStats(sections)
	filesystems := buildFilesystems(mounts, df, ext, btrfsErrs)

	mds := parseMdstat(sectionBody(sections, "@@MDSTAT"))
	btrfsPools := parseBtrfsShow(sectionBody(sections, "@@BTRFS"))
	zfsPools := parseZpoolList(sectionBody(sections, "@@ZPOOL"))
	zfsMembers := parseZpoolStatus(sectionBody(sections, "@@ZSTATUS"))
	smart := parseSmartSections(sections)

	groups := buildGroups(blocks, filesystems, mds, btrfsPools, zfsPools, zfsMembers, smart)
	sortGroups(groups)

	total, used := hostTotals(filesystems)
	diskCount := 0
	hostWarnings := []string{}
	for _, g := range groups {
		diskCount += len(g.Disks)
		hostWarnings = append(hostWarnings, g.Warnings...)
	}
	if len(sectionsWithPrefix(sections, "@@DEV ")) == 0 {
		hostWarnings = append(hostWarnings, "SMART data unavailable (smartctl missing or no physical disks)")
	}
	return groups, hostWarnings, total, used, diskCount
}

func buildGroups(blocks map[string]blockNode, fs []FilesystemInfo, mds []mdArray, btrfsPools []btrfsPool, zfsPools []zfsPool, zfsMembers map[string][]string, smart map[string]SmartInfo) []RaidGroup {
	groups := []RaidGroup{}
	consumed := map[string]bool{}
	attached := make([]bool, len(fs))

	// RAID (mdadm)
	for _, a := range mds {
		g := RaidGroup{
			Kind:        "raid",
			Name:        a.Name,
			Level:       a.Level,
			State:       a.State,
			SizeBytes:   a.SizeBytes,
			Devices:     []string{},
			Disks:       []DiskInfo{},
			Filesystems: []FilesystemInfo{},
			Warnings:    []string{},
		}
		seenDisk := map[string]bool{}
		for _, mem := range a.Members {
			rd := rootDisk(mem, blocks)
			if seenDisk[rd] {
				continue
			}
			seenDisk[rd] = true
			if n, ok := blocks[rd]; ok && n.Type == "disk" {
				g.Devices = append(g.Devices, rd)
				g.Disks = append(g.Disks, diskInfo(rd, blocks, smart))
				consumed[rd] = true
			} else {
				g.Devices = append(g.Devices, mem)
			}
		}
		for i := range fs {
			if baseName(fs[i].Device) == a.Name {
				g.Filesystems = append(g.Filesystems, fs[i])
				attached[i] = true
			}
		}
		g.UsedBytes = sumUsed(g.Filesystems)
		if g.SizeBytes == 0 {
			g.SizeBytes = sumTotal(g.Filesystems)
		}
		g.Health = groupHealth(g)
		g.Warnings = groupWarnings(g)
		groups = append(groups, g)
	}

	// ZFS pools
	for _, p := range zfsPools {
		g := RaidGroup{
			Kind:        "zfs",
			Name:        p.Name,
			State:       strings.ToLower(p.Health),
			SizeBytes:   p.Size,
			Devices:     []string{},
			Disks:       []DiskInfo{},
			Filesystems: []FilesystemInfo{},
			Warnings:    []string{},
		}
		if g.State == "" {
			g.State = "unknown"
		}
		seenDisk := map[string]bool{}
		for _, mem := range zfsMembers[p.Name] {
			rd := rootDisk(mem, blocks)
			if seenDisk[rd] {
				continue
			}
			seenDisk[rd] = true
			if n, ok := blocks[rd]; ok && n.Type == "disk" {
				g.Devices = append(g.Devices, rd)
				g.Disks = append(g.Disks, diskInfo(rd, blocks, smart))
				consumed[rd] = true
			} else {
				g.Devices = append(g.Devices, mem)
			}
		}
		for i := range fs {
			if fs[i].FSType != "zfs" {
				continue
			}
			if fs[i].Device == p.Name || strings.HasPrefix(fs[i].Device, p.Name+"/") || strings.HasPrefix(fs[i].Device, p.Name+"@") {
				g.Filesystems = append(g.Filesystems, fs[i])
				attached[i] = true
			}
		}
		if p.Alloc > 0 {
			g.UsedBytes = p.Alloc
		} else {
			g.UsedBytes = sumUsed(g.Filesystems)
		}
		g.Health = groupHealth(g)
		g.Warnings = groupWarnings(g)
		groups = append(groups, g)
	}

	// btrfs pools
	for idx, p := range btrfsPools {
		name := strings.TrimSpace(p.Label)
		if name == "" || name == "none" {
			name = fmt.Sprintf("btrfs-%d", idx+1)
		}
		g := RaidGroup{
			Kind:        "btrfs",
			Name:        name,
			Devices:     []string{},
			Disks:       []DiskInfo{},
			Filesystems: []FilesystemInfo{},
			Warnings:    []string{},
		}
		devSet := map[string]bool{}
		seenDisk := map[string]bool{}
		for _, dev := range p.Devices {
			base := baseName(dev)
			devSet[base] = true
			rd := rootDisk(base, blocks)
			if seenDisk[rd] {
				continue
			}
			seenDisk[rd] = true
			if n, ok := blocks[rd]; ok && n.Type == "disk" {
				g.Devices = append(g.Devices, rd)
				g.Disks = append(g.Disks, diskInfo(rd, blocks, smart))
				consumed[rd] = true
			} else {
				g.Devices = append(g.Devices, base)
			}
		}
		for i := range fs {
			if fs[i].FSType != "btrfs" {
				continue
			}
			if devSet[baseName(fs[i].Device)] {
				g.Filesystems = append(g.Filesystems, fs[i])
				attached[i] = true
			}
		}
		g.SizeBytes = sumTotal(g.Filesystems)
		g.UsedBytes = sumUsed(g.Filesystems)
		g.Health = groupHealth(g)
		g.Warnings = groupWarnings(g)
		groups = append(groups, g)
	}

	// Standalone physical disks not claimed by a pool/array. Zero-size devices
	// (e.g. empty card-reader slots) are skipped: no media, no info.
	diskNames := make([]string, 0, len(blocks))
	for name, n := range blocks {
		if n.Type == "disk" && n.Size > 0 && !consumed[name] && !isVirtualDevice(name) {
			diskNames = append(diskNames, name)
		}
	}
	sort.Strings(diskNames)
	for _, name := range diskNames {
		g := RaidGroup{
			Kind:        "disk",
			Name:        name,
			Devices:     []string{name},
			Disks:       []DiskInfo{diskInfo(name, blocks, smart)},
			Filesystems: []FilesystemInfo{},
			Warnings:    []string{},
		}
		for i := range fs {
			if attached[i] {
				continue
			}
			if rootDisk(baseName(fs[i].Device), blocks) == name && strings.HasPrefix(fs[i].Device, "/dev/") {
				g.Filesystems = append(g.Filesystems, fs[i])
				attached[i] = true
			}
		}
		g.SizeBytes = sumTotal(g.Filesystems)
		g.UsedBytes = sumUsed(g.Filesystems)
		g.Health = groupHealth(g)
		g.Warnings = groupWarnings(g)
		groups = append(groups, g)
	}

	// Anything still unattached (e.g. an unusual stacked device) so nothing
	// silently disappears.
	other := RaidGroup{
		Kind:        "other",
		Name:        "Other mounts",
		Devices:     []string{},
		Disks:       []DiskInfo{},
		Filesystems: []FilesystemInfo{},
		Warnings:    []string{},
	}
	for i := range fs {
		if !attached[i] {
			other.Filesystems = append(other.Filesystems, fs[i])
		}
	}
	if len(other.Filesystems) > 0 {
		other.SizeBytes = sumTotal(other.Filesystems)
		other.UsedBytes = sumUsed(other.Filesystems)
		other.Health = groupHealth(other)
		other.Warnings = groupWarnings(other)
		groups = append(groups, other)
	}

	return groups
}

func diskInfo(name string, blocks map[string]blockNode, smart map[string]SmartInfo) DiskInfo {
	n := blocks[name]
	d := DiskInfo{
		Name:       name,
		Model:      n.Model,
		SizeBytes:  n.Size,
		Rotational: n.Rotational,
		Smart:      SmartInfo{Health: "UNKNOWN"},
	}
	if sm, ok := smart[name]; ok {
		d.Smart = sm
	}
	return d
}

func sumTotal(list []FilesystemInfo) uint64 {
	seen := map[string]bool{}
	var total uint64
	for _, f := range list {
		if seen[f.Device] {
			continue
		}
		seen[f.Device] = true
		total += f.TotalBytes
	}
	return total
}

func sumUsed(list []FilesystemInfo) uint64 {
	seen := map[string]bool{}
	var used uint64
	for _, f := range list {
		if seen[f.Device] {
			continue
		}
		seen[f.Device] = true
		used += f.UsedBytes
	}
	return used
}

func hostTotals(fs []FilesystemInfo) (total, used uint64) {
	return sumTotal(fs), sumUsed(fs)
}

func groupHealth(g RaidGroup) string {
	failing := false
	degraded := false
	for _, d := range g.Disks {
		if strings.EqualFold(d.Smart.Health, "FAILED") {
			failing = true
		}
		if d.Smart.SelfTest != "" && selftestBad(d.Smart.SelfTest) {
			degraded = true
		}
	}
	switch g.Kind {
	case "raid":
		if g.State == "inactive" || g.State == "degraded" {
			degraded = true
		}
	case "zfs":
		switch g.State {
		case "faulted":
			failing = true
		case "degraded", "unavail", "offline", "removed":
			degraded = true
		}
	}
	if failing {
		return "failing"
	}
	if degraded || len(groupWarnings(g)) > 0 {
		return "degraded"
	}
	if len(g.Disks) == 0 && len(g.Filesystems) == 0 {
		return "unknown"
	}
	return "ok"
}

func groupWarnings(g RaidGroup) []string {
	w := []string{}
	switch g.Kind {
	case "raid":
		if g.State == "degraded" || g.State == "inactive" {
			w = append(w, fmt.Sprintf("RAID %s is %s", g.Name, g.State))
		}
	case "zfs":
		if g.State == "degraded" || g.State == "faulted" || g.State == "offline" || g.State == "unavail" {
			w = append(w, fmt.Sprintf("ZFS pool %s is %s", g.Name, g.State))
		}
	}
	for _, d := range g.Disks {
		s := d.Smart
		if !s.Available {
			continue
		}
		if strings.EqualFold(s.Health, "FAILED") {
			w = append(w, fmt.Sprintf("%s: SMART health FAILED", d.Name))
		}
		if s.Reallocated != nil && *s.Reallocated > 0 {
			w = append(w, fmt.Sprintf("%s: %d reallocated sectors", d.Name, *s.Reallocated))
		}
		if s.Pending != nil && *s.Pending > 0 {
			w = append(w, fmt.Sprintf("%s: %d pending sectors", d.Name, *s.Pending))
		}
		if s.Uncorrectable != nil && *s.Uncorrectable > 0 {
			w = append(w, fmt.Sprintf("%s: %d uncorrectable sectors", d.Name, *s.Uncorrectable))
		}
		if s.MediaErrors != nil && *s.MediaErrors > 0 {
			w = append(w, fmt.Sprintf("%s: %d media errors", d.Name, *s.MediaErrors))
		}
		if s.SelfTest != "" && selftestBad(s.SelfTest) {
			w = append(w, fmt.Sprintf("%s: self-test %s", d.Name, strings.ToLower(s.SelfTest)))
		}
	}
	for _, f := range g.Filesystems {
		if f.UsePercent >= 90 {
			w = append(w, fmt.Sprintf("%s is %d%% full", f.Mount, f.UsePercent))
		}
		if f.State != "" && !strings.EqualFold(f.State, "clean") {
			w = append(w, fmt.Sprintf("%s: filesystem state %s", f.Mount, f.State))
		}
		if f.BtrfsErrors > 0 {
			w = append(w, fmt.Sprintf("%s: %d btrfs device errors", f.Mount, f.BtrfsErrors))
		}
	}
	return w
}

func selftestBad(status string) bool {
	s := strings.ToLower(status)
	return strings.Contains(s, "failure") || strings.Contains(s, "fatal") ||
		strings.Contains(s, "aborted") || strings.Contains(s, "interrupted")
}

func sortGroups(groups []RaidGroup) {
	order := map[string]int{"raid": 0, "zfs": 1, "btrfs": 2, "disk": 3, "other": 4}
	sort.SliceStable(groups, func(i, j int) bool {
		oi, oj := order[groups[i].Kind], order[groups[j].Kind]
		if oi != oj {
			return oi < oj
		}
		return groups[i].Name < groups[j].Name
	})
	for i := range groups {
		sort.SliceStable(groups[i].Disks, func(a, b int) bool {
			return groups[i].Disks[a].Name < groups[i].Disks[b].Name
		})
		sort.Strings(groups[i].Devices)
	}
}

// --- small helpers --------------------------------------------------------

func splitKV(line string) (string, string) {
	idx := strings.Index(line, ":")
	if idx < 0 {
		return strings.TrimSpace(line), ""
	}
	return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+1:])
}

func u64Ptr(v uint64) *uint64 { return &v }
func intPtr(v int) *int       { return &v }
