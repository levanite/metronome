package modules

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/remote"
	"metronome/internal/store"
	"metronome/internal/vault"
)

// Monitor scans read metadata over SSH as the host's login user: `borg info
// --json` and `borg list --short`. Managed backup actions are separate and run
// create, prune, and compact on the destination repository.
const (
	borgConfigKey         = "borg"
	borgSecretPrefix      = "borg-repo-passphrase/"
	borgDefaultEncryption = "repokey-blake2"
	borgScanTimeout       = 60 * time.Second
	borgBackupTimeout     = 12 * time.Hour
	borgMaxStaleHours     = 24 * 365
)

var (
	borgRepoIDRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	borgCompressionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9,=:._-]{0,63}$`)
)

// borgRepoLocks serializes scans of the same repository. Borg takes an exclusive
// lock on its local cache, so two scans of one repository must not overlap.
var borgRepoLocks sync.Map

func lockBorgRepository(id string) func() {
	value, _ := borgRepoLocks.LoadOrStore(id, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// BorgEntry is either a read-only monitor or a managed source-to-destination
// backup. Type is empty on older configs and means monitor.
type BorgEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
	// Requires lists packages the participating hosts need. Borg is always added.
	Requires []string `json:"requires,omitempty"`

	// Monitor fields.
	HostID     string `json:"hostId,omitempty"`
	Path       string `json:"path,omitempty"`
	StaleHours int    `json:"staleHours,omitempty"`

	// Backup fields.
	Backup *BorgBackup `json:"backup,omitempty"`
}

// BorgBackup describes a scheduled backup from a source host to a repository
// on a destination host. Borg runs on the source and writes through SSH.
type BorgBackup struct {
	SourceHostID      string   `json:"sourceHostId"`
	DestinationHostID string   `json:"destinationHostId"`
	SourcePaths       []string `json:"sourcePaths"`
	ExcludePatterns   []string `json:"excludePatterns,omitempty"`
	RepositoryPath    string   `json:"repositoryPath"`
	Schedule          string   `json:"schedule"`
	Encryption        string   `json:"encryption,omitempty"`
	Compression       string   `json:"compression,omitempty"`
	KeepDaily         int      `json:"keepDaily,omitempty"`
	KeepWeekly        int      `json:"keepWeekly,omitempty"`
	KeepMonthly       int      `json:"keepMonthly,omitempty"`
	Compact           bool     `json:"compact,omitempty"`
	Disabled          bool     `json:"disabled,omitempty"`
}

// BorgConfig is the module config stored in modules/borg.json. Repositories is
// kept as the JSON key so existing monitor entries load unchanged.
type BorgConfig struct {
	StaleHours   int         `json:"staleHours,omitempty"`
	Repositories []BorgEntry `json:"repositories,omitempty"`
}

type BorgRepositoryStatus struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	HostID          string          `json:"hostId"`
	HostName        string          `json:"hostName"`
	Address         string          `json:"address"`
	Username        string          `json:"username"`
	Path            string          `json:"path"`
	OK              bool            `json:"ok"`
	Error           string          `json:"error,omitempty"`
	BorgVersion     string          `json:"borgVersion,omitempty"`
	Encryption      string          `json:"encryption,omitempty"`
	ArchiveCount    int             `json:"archiveCount"`
	LastBackup      string          `json:"lastBackup,omitempty"`
	LastArchive     string          `json:"lastArchive,omitempty"`
	AgeHours        *float64        `json:"ageHours,omitempty"`
	Stale           bool            `json:"stale"`
	StaleHours      int             `json:"staleHours"`
	PassphraseSet   bool            `json:"passphraseSet"`
	OriginalBytes   uint64          `json:"originalBytes"`
	CompressedBytes uint64          `json:"compressedBytes"`
	StoredBytes     uint64          `json:"storedBytes"`
	DiskTotalBytes  *uint64         `json:"diskTotalBytes,omitempty"`
	DiskUsedBytes   *uint64         `json:"diskUsedBytes,omitempty"`
	DiskAvailBytes  *uint64         `json:"diskAvailBytes,omitempty"`
	Local           bool            `json:"local"`
	Tools           map[string]bool `json:"tools,omitempty"`
	TotalChunks     uint64          `json:"totalChunks"`
	UniqueChunks    uint64          `json:"uniqueChunks"`
	Warnings        []string        `json:"warnings"`
}

// BorgRequirementStatus is one host's package check. Missing holds required
// tools that command -v could not find; that state is drift.
type BorgRequirementStatus struct {
	HostID   string   `json:"hostId"`
	HostName string   `json:"hostName"`
	Address  string   `json:"address"`
	Username string   `json:"username"`
	Required []string `json:"required"`
	Missing  []string `json:"missing"`
	OK       bool     `json:"ok"`
	Error    string   `json:"error,omitempty"`
}

// BorgEntryStatus is the union of a monitor repository's scan and a managed
// backup's host, schedule, and run state. Repository fields are flattened for
// both types; for a backup they describe the destination repository.
type BorgEntryStatus struct {
	BorgRepositoryStatus
	Type string `json:"type"`

	Requirements []BorgRequirementStatus `json:"requirements,omitempty"`
	Drift        bool                    `json:"drift"`

	SourceHostID        string `json:"sourceHostId,omitempty"`
	SourceHostName      string `json:"sourceHostName,omitempty"`
	DestinationHostID   string `json:"destinationHostId,omitempty"`
	DestinationHostName string `json:"destinationHostName,omitempty"`
	SSHReady            bool   `json:"sshReady"`
	SSHError            string `json:"sshError,omitempty"`
	Schedule            string `json:"schedule,omitempty"`
	NextRun             string `json:"nextRun,omitempty"`
	LastRunAt           string `json:"lastRunAt,omitempty"`
	LastRunOK           bool   `json:"lastRunOk"`
	LastRunError        string `json:"lastRunError,omitempty"`
	LastRunArchive      string `json:"lastRunArchive,omitempty"`
	Running             bool   `json:"running"`
}

type BorgDiscovery struct {
	ReadOnly bool              `json:"readOnly"`
	Notice   string            `json:"notice"`
	Entries  []BorgEntryStatus `json:"entries"`
	Warnings int               `json:"warnings"`
	Drift    int               `json:"drift"`
}

func Borg() *Module {
	return &Module{
		ID:          borgConfigKey,
		Name:        "Borg backups",
		Description: "Monitor borg repositories and run scheduled source-to-destination backups.",
		Category:    "storage",
		Requires:    []string{"ssh"},
		ConfigSchema: []Field{
			{Name: "staleHours", Type: "number", Label: "Warn when the newest archive is older than (hours)", Default: 0},
		},
		ValidateConfig: validateBorgConfig,
		RemapHostIDs:   remapBorgHostIDs,
		Actions: []Action{
			{
				ID:          "discover",
				Name:        "Scan repositories",
				Description: "Run borg info and borg list on each repository over SSH (read-only).",
				InputSchema: []Field{{Name: "hostId", Type: "string", Label: "Host (optional)"}},
				Background:  true,
				ReadOnly:    true,
				Run:         discoverBorg,
			},
			{
				ID:          "save-repo",
				Name:        "Save entry",
				Description: "Add or update a monitor or managed backup entry.",
				InputSchema: []Field{
					{Name: "repoId", Type: "string", Label: "Entry ID"},
					{Name: "type", Type: "string", Label: "Type (monitor or backup)"},
					{Name: "name", Type: "string", Label: "Name", Required: true},
					{Name: "hostId", Type: "string", Label: "Monitor host"},
					{Name: "path", Type: "string", Label: "Monitor repository path"},
					{Name: "staleHours", Type: "number", Label: "Warn when older than (hours)"},
					{Name: "sourceHostId", Type: "string", Label: "Backup source host"},
					{Name: "destinationHostId", Type: "string", Label: "Backup destination host"},
					{Name: "sourcePaths", Type: "string", Label: "Backup source paths (one per line)"},
					{Name: "excludePatterns", Type: "string", Label: "Ignore patterns (one per line)"},
					{Name: "repositoryPath", Type: "string", Label: "Destination repository path"},
					{Name: "schedule", Type: "string", Label: "Cron schedule"},
					{Name: "encryption", Type: "string", Label: "Repository encryption mode"},
					{Name: "compression", Type: "string", Label: "Compression spec"},
					{Name: "keepDaily", Type: "number", Label: "Keep daily archives"},
					{Name: "keepWeekly", Type: "number", Label: "Keep weekly archives"},
					{Name: "keepMonthly", Type: "number", Label: "Keep monthly archives"},
					{Name: "compact", Type: "boolean", Label: "Compact after pruning"},
					{Name: "disabled", Type: "boolean", Label: "Disable the schedule"},
				},
				Run: saveBorgEntry,
			},
			{
				ID:          "delete-repo",
				Name:        "Delete entry",
				Description: "Stop monitoring or backing up and remove the stored passphrase.",
				InputSchema: []Field{{Name: "repoId", Type: "string", Label: "Entry ID", Required: true}},
				Run:         deleteBorgEntry,
			},
			{
				ID:          "run-backup",
				Name:        "Run backup now",
				Description: "Run a managed backup immediately.",
				InputSchema: []Field{{Name: "backupId", Type: "string", Label: "Backup entry ID", Required: true}},
				Run:         runBorgBackup,
			},
			{
				ID:          "save-passphrase",
				Name:        "Store passphrase",
				Description: "Encrypt and store a repository passphrase in the vault.",
				InputSchema: []Field{
					{Name: "repoId", Type: "string", Label: "Repository ID", Required: true},
					{Name: "passphrase", Type: "password", Label: "Passphrase", Required: true},
				},
				Run: saveBorgPassphrase,
			},
			{
				ID:          "clear-passphrase",
				Name:        "Clear passphrase",
				Description: "Remove a repository's stored passphrase.",
				InputSchema: []Field{{Name: "repoId", Type: "string", Label: "Repository ID", Required: true}},
				Run:         clearBorgPassphrase,
			},
		},
	}
}

func discoverBorg(ctx *Context, input map[string]any) (any, error) {
	cfg, err := LoadBorg(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "borg config: %v", err)
	}
	hostFilter, _ := input["hostId"].(string)
	entries := make([]BorgEntry, 0, len(cfg.Repositories))
	for _, entry := range cfg.Repositories {
		if borgEntryMatchesHost(entry, hostFilter) {
			entries = append(entries, entry)
		}
	}

	statuses := mapConcurrent(entries, 4, func(entry BorgEntry) BorgEntryStatus {
		return scanBorgEntry(ctx, entry, cfg.StaleHours)
	})
	disc := BorgDiscovery{
		ReadOnly: true,
		Notice:   "Read-only scans. Managed backups run borg on the source host; passphrases stay encrypted in the vault.",
		Entries:  statuses,
	}
	for _, status := range statuses {
		if !status.OK {
			disc.Warnings++
		}
		disc.Warnings += len(status.Warnings)
		if status.Drift {
			disc.Drift++
		}
	}
	return disc, nil
}

func borgEntryType(entry BorgEntry) string {
	typ := strings.ToLower(strings.TrimSpace(entry.Type))
	if typ == "" {
		return "monitor"
	}
	return typ
}

func borgEntryMatchesHost(entry BorgEntry, hostID string) bool {
	if hostID == "" {
		return true
	}
	if borgEntryType(entry) == "backup" && entry.Backup != nil {
		return entry.Backup.SourceHostID == hostID || entry.Backup.DestinationHostID == hostID
	}
	return entry.HostID == hostID
}

func scanBorgRepository(ctx *Context, repo BorgEntry, defaultStale int) BorgRepositoryStatus {
	unlock := lockBorgRepository(repo.ID)
	defer unlock()

	res := BorgRepositoryStatus{
		ID:           repo.ID,
		Name:         repo.Name,
		HostID:       repo.HostID,
		Path:         repo.Path,
		ArchiveCount: -1,
		Warnings:     []string{},
	}
	host, ok := ctx.Store.GetHost(repo.HostID)
	if !ok {
		res.Error = "host not found"
		return res
	}
	res.HostName = host.Name
	res.Address = host.Address
	res.Username = host.Username
	res.PassphraseSet = HasBorgPassphrase(ctx.Store, repo.ID)

	pass := ""
	if res.PassphraseSet {
		var err error
		pass, err = borgPassphrase(ctx.Store, ctx.Vault, repo.ID)
		if err != nil {
			res.Error = "cannot decrypt the stored passphrase"
			return res
		}
	}

	target, err := sshTarget(host, ctx.Store, ctx.Vault)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if strings.ContainsAny(pass, "\r\n") {
		res.Error = "the stored passphrase must be a single line"
		return res
	}
	stdin := ""
	if pass != "" {
		// The passphrase travels over SSH stdin, not the remote command line.
		stdin = pass + "\n"
	}
	out, err := remote.RunUserStdinTimeout(target, borgScanScript(repo.Path), stdin, borgScanTimeout)
	if err != nil {
		res.Error = redactBorg(pass, err.Error())
		return res
	}

	parsed := parseBorgScan(redactBorg(pass, out), repo, defaultStale, res.PassphraseSet, time.Now().UTC())
	parsed.HostName = res.HostName
	parsed.Address = res.Address
	parsed.Username = res.Username
	return parsed
}

// parseBorgScan turns the marker-delimited remote output into a status. It is
// separate from the SSH call so the parsing rules can be tested directly.
func parseBorgScan(raw string, repo BorgEntry, defaultStale int, passphraseSet bool, now time.Time) BorgRepositoryStatus {
	res := BorgRepositoryStatus{
		ID:            repo.ID,
		Name:          repo.Name,
		HostID:        repo.HostID,
		Path:          repo.Path,
		ArchiveCount:  -1,
		Warnings:      []string{},
		PassphraseSet: passphraseSet,
	}
	threshold := repo.StaleHours
	if threshold <= 0 {
		threshold = defaultStale
	}
	res.StaleHours = threshold

	sections := splitByMarkers(raw)
	res.BorgVersion = strings.TrimSpace(sectionBody(sections, "@@VERSION"))
	res.Local = borgPathIsLocal(repo.Path)
	res.Tools = map[string]bool{}
	for _, line := range strings.Split(sectionBody(sections, "@@TOOLS"), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			res.Tools[key] = value == "1"
		}
	}
	if hasSection(sections, "@@NOBORG") {
		res.Error = "borg is not installed for the SSH user"
		return res
	}
	if hasSection(sections, "@@TMPFAIL") {
		res.Error = "cannot create a temporary directory on the host"
		return res
	}

	if hasSection(sections, "@@INFOFAIL") {
		res.Error = strings.TrimSpace(sectionBody(sections, "@@INFOFAIL"))
		if res.Error == "" {
			res.Error = "borg info failed"
		}
		if !passphraseSet && strings.Contains(strings.ToLower(res.Error), "passphrase") {
			res.Warnings = append(res.Warnings, "the repository is encrypted; store its passphrase to monitor it")
		}
		return res
	}
	if !hasSection(sections, "@@INFOOK") {
		res.Error = "borg info produced no output"
		return res
	}

	doc, err := parseBorgInfo(sectionBody(sections, "@@INFOOK"))
	if err != nil {
		res.Error = "cannot parse borg info output: " + err.Error()
		return res
	}
	res.OK = true
	res.Encryption = doc.Encryption.Mode
	stats := doc.stats()
	res.OriginalBytes = nonNegative(stats.TotalSize)
	res.CompressedBytes = nonNegative(stats.TotalCSize)
	res.StoredBytes = nonNegative(stats.UniqueCSize)
	res.TotalChunks = nonNegative(stats.TotalChunks)
	res.UniqueChunks = nonNegative(stats.TotalUniqueChunks)

	if n, err := strconv.Atoi(strings.TrimSpace(sectionBody(sections, "@@COUNT"))); err == nil && n >= 0 {
		res.ArchiveCount = n
	}
	fields := strings.Fields(sectionBody(sections, "@@DF"))
	if len(fields) == 3 {
		res.DiskTotalBytes = kilobytes(fields[0])
		res.DiskUsedBytes = kilobytes(fields[1])
		res.DiskAvailBytes = kilobytes(fields[2])
	}

	lastRaw, lastName := newestBorgArchive(doc)
	res.LastArchive = lastName
	if lastRaw != "" {
		if t, ok := parseBorgTime(lastRaw); ok {
			res.LastBackup = t.UTC().Format(time.RFC3339)
			age := now.Sub(t).Hours()
			if age < 0 {
				age = 0
			}
			res.AgeHours = &age
			if threshold > 0 && age > float64(threshold) {
				res.Stale = true
				res.Warnings = append(res.Warnings, fmt.Sprintf("last backup is %.0f h old (threshold %d h)", age, threshold))
			}
		} else {
			res.LastBackup = lastRaw
		}
	}

	switch {
	case res.ArchiveCount == 0:
		res.Warnings = append(res.Warnings, "the repository has no archives")
	case res.ArchiveCount < 0:
		res.Warnings = append(res.Warnings, "archive count unavailable")
	}
	return res
}

type borgStats struct {
	TotalSize         int64 `json:"total_size"`
	TotalCSize        int64 `json:"total_csize"`
	UniqueSize        int64 `json:"unique_size"`
	UniqueCSize       int64 `json:"unique_csize"`
	TotalChunks       int64 `json:"total_chunks"`
	TotalUniqueChunks int64 `json:"total_unique_chunks"`
}

type borgInfo struct {
	Repository struct {
		LastModified string     `json:"last_modified"`
		Stats        *borgStats `json:"stats"`
	} `json:"repository"`
	Cache struct {
		Stats *borgStats `json:"stats"`
	} `json:"cache"`
	Encryption struct {
		Mode string `json:"mode"`
	} `json:"encryption"`
	Archives []struct {
		Name  string `json:"name"`
		Start string `json:"start"`
		Time  string `json:"time"`
	} `json:"archives"`
}

// stats returns the repository statistics. Borg puts them under cache.stats in
// its JSON output; repository.stats is a fallback for older/alternate shapes.
func (d borgInfo) stats() borgStats {
	if d.Cache.Stats != nil {
		return *d.Cache.Stats
	}
	if d.Repository.Stats != nil {
		return *d.Repository.Stats
	}
	return borgStats{}
}

func parseBorgInfo(raw string) (borgInfo, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return borgInfo{}, errors.New("empty output")
	}
	var doc borgInfo
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return borgInfo{}, err
	}
	return doc, nil
}

// newestBorgArchive returns the newest archive's raw timestamp and name. Borg
// emits a naive timestamp in older versions and an aware one in newer ones, so
// both parse paths are handled by parseBorgTime.
func newestBorgArchive(doc borgInfo) (string, string) {
	var raw, name string
	var best time.Time
	for _, archive := range doc.Archives {
		candidate := archive.Time
		if candidate == "" {
			candidate = archive.Start
		}
		if candidate == "" {
			continue
		}
		if t, ok := parseBorgTime(candidate); ok {
			if raw == "" || t.After(best) {
				best = t
				raw = candidate
				name = archive.Name
			}
			continue
		}
		if raw == "" {
			raw = candidate
			name = archive.Name
		}
	}
	if raw == "" {
		raw = doc.Repository.LastModified
	}
	return raw, name
}

var borgTimeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04:05",
	"2006-01-02T15:04:05.999999999-0700",
}

func parseBorgTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	for _, layout := range borgTimeLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func borgScanScript(path string) string {
	var b strings.Builder
	b.WriteString("if IFS= read -r BORG_PASSPHRASE; then export BORG_PASSPHRASE; fi\n")
	// Borg keeps a local cache and locks it exclusively when it updates it.
	// Use a dedicated cache so a running backup (which uses the user's normal
	// cache) does not block monitoring, and wait briefly on transient locks.
	b.WriteString("cache_root=\"${XDG_CACHE_HOME:-}\"\n")
	b.WriteString("[ -n \"$cache_root\" ] || cache_root=\"${HOME:+$HOME/.cache}\"\n")
	b.WriteString("[ -n \"$cache_root\" ] || cache_root=/tmp/metronome-borg-cache\n")
	b.WriteString("export BORG_CACHE_DIR=\"$cache_root/metronome-borg\"\n")
	b.WriteString("export BORG_SECURITY_DIR=\"$cache_root/metronome-borg-security\"\n")
	b.WriteString("export BORG_LOCK_WAIT=20\n")
	b.WriteString("echo @@TOOLS\n")
	b.WriteString("if command -v borg >/dev/null 2>&1 || [ -x /usr/bin/borg ] || [ -x /usr/local/bin/borg ] || [ -x /opt/borg/borg ]; then echo borg=1; else echo borg=0; fi\n")
	b.WriteString("if command -v ssh >/dev/null 2>&1; then echo ssh=1; else echo ssh=0; fi\n")
	b.WriteString("BORG=\"\"\n")
	b.WriteString("if command -v borg >/dev/null 2>&1; then BORG=$(command -v borg); fi\n")
	b.WriteString("if [ -z \"$BORG\" ]; then\n")
	b.WriteString("  for p in /usr/bin/borg /usr/local/bin/borg /opt/borg/borg; do\n")
	b.WriteString("    if [ -x \"$p\" ]; then BORG=\"$p\"; break; fi\n")
	b.WriteString("  done\n")
	b.WriteString("fi\n")
	b.WriteString("if [ -z \"$BORG\" ]; then echo @@NOBORG; exit 0; fi\n")
	b.WriteString("echo @@VERSION\n")
	b.WriteString("\"$BORG\" --version 2>&1 | head -n 1\n")
	b.WriteString("export BORG_UNKNOWN_UNENCRYPTED_REPO_ACCESS_IS_OK=yes\n")
	b.WriteString("export BORG_RELOCATED_REPO_ACCESS_IS_OK=no\n")
	b.WriteString("base=$(mktemp -d 2>/dev/null) || { echo @@TMPFAIL; exit 0; }\n")
	b.WriteString("trap 'rm -rf \"$base\"' EXIT\n")
	b.WriteString("echo @@INFO\n")
	fmt.Fprintf(&b, "if \"$BORG\" info --json --last 1 %s >\"$base/info\" 2>\"$base/err\"; then\n", remote.ShellQuote(path))
	b.WriteString("  echo @@INFOOK\n  cat \"$base/info\"\n")
	b.WriteString("else\n  echo @@INFOFAIL\n  head -n 5 \"$base/err\" 2>/dev/null\nfi\n")
	b.WriteString("echo @@ENDINFO\n")
	b.WriteString("echo @@COUNT\n")
	fmt.Fprintf(&b, "if \"$BORG\" list --short %s >\"$base/list\" 2>/dev/null; then\n", remote.ShellQuote(path))
	b.WriteString("  wc -l <\"$base/list\"\nelse\n  echo -1\nfi\n")
	if borgPathIsLocal(path) {
		// Capacity and usage of the filesystem holding a local repository. df
		// reflects the physical pool, unlike du, which can report logical size on
		// compressed or deduplicating filesystems.
		b.WriteString("echo @@DF\n")
		fmt.Fprintf(&b, "df -Pk %s 2>/dev/null | awk 'NR==2{print $2, $3, $4}' || true\n", remote.ShellQuote(path))
	}
	b.WriteString("echo @@END\n")
	return b.String()
}

func LoadBorg(st *store.Store) (BorgConfig, error) {
	raw := st.ModuleConfig()[borgConfigKey]
	if len(raw) == 0 {
		return BorgConfig{}, nil
	}
	var cfg BorgConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return BorgConfig{}, err
	}
	normalizeBorgConfig(&cfg)
	return cfg, nil
}

func normalizeBorgConfig(cfg *BorgConfig) {
	for i := range cfg.Repositories {
		normalizeBorgEntry(&cfg.Repositories[i])
	}
}

func normalizeBorgEntry(entry *BorgEntry) {
	entry.ID = strings.TrimSpace(entry.ID)
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Type = strings.ToLower(strings.TrimSpace(entry.Type))
	if entry.Type == "" {
		if entry.Backup != nil {
			entry.Type = "backup"
		} else {
			entry.Type = "monitor"
		}
	}
	entry.HostID = strings.TrimSpace(entry.HostID)
	entry.Path = strings.TrimSpace(entry.Path)
	entry.Requires = normalizeBorgRequires(entry.Requires)
	if entry.Backup != nil {
		backup := entry.Backup
		backup.SourceHostID = strings.TrimSpace(backup.SourceHostID)
		backup.DestinationHostID = strings.TrimSpace(backup.DestinationHostID)
		backup.RepositoryPath = strings.TrimSpace(backup.RepositoryPath)
		backup.Schedule = strings.TrimSpace(backup.Schedule)
		backup.Compression = strings.TrimSpace(backup.Compression)
		backup.Encryption = strings.TrimSpace(backup.Encryption)
		if backup.Encryption == "" {
			backup.Encryption = borgDefaultEncryption
		}
		backup.SourcePaths = cleanBorgList(backup.SourcePaths)
		backup.ExcludePatterns = cleanBorgList(backup.ExcludePatterns)
	}
}

func cleanBorgList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := map[string]bool{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func normalizeBorgRequires(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, item := range append([]string{"borg"}, in...) {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func validateBorgConfig(hosts []store.Host, raw json.RawMessage) error {
	var cfg BorgConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return apperr.New(400, "borg: %v", err)
	}
	normalizeBorgConfig(&cfg)
	if cfg.StaleHours < 0 || cfg.StaleHours > borgMaxStaleHours {
		return apperr.New(400, "borg: staleHours must be between 0 and %d", borgMaxStaleHours)
	}
	known := hostIDSet(hosts)
	seen := map[string]bool{}
	repositories := map[string]string{}
	for _, entry := range cfg.Repositories {
		if err := checkBorgEntry(known, entry); err != nil {
			return err
		}
		if seen[entry.ID] {
			return apperr.New(400, "borg: duplicate entry id %q", entry.ID)
		}
		seen[entry.ID] = true
		if borgEntryType(entry) == "backup" && entry.Backup != nil {
			key := entry.Backup.DestinationHostID + "\x00" + entry.Backup.RepositoryPath
			if other, exists := repositories[key]; exists {
				return apperr.New(400, "borg: entries %q and %q share a destination repository; use separate repositories so pruning cannot remove each other's archives", other, entry.ID)
			}
			repositories[key] = entry.ID
		}
	}
	return nil
}

func checkBorgEntry(hostIDs map[string]bool, entry BorgEntry) error {
	if !borgRepoIDRe.MatchString(entry.ID) {
		return apperr.New(400, "borg: invalid entry id %q", entry.ID)
	}
	if entry.Name == "" || len(entry.Name) > 80 || strings.ContainsAny(entry.Name, "\r\n\t") {
		return apperr.New(400, "borg: entry %q needs a name of 1-80 printable characters", entry.ID)
	}
	for _, required := range entry.Requires {
		if required != "borg" && required != "ssh" {
			return apperr.New(400, "borg: entry %q requires unknown package %q", entry.ID, required)
		}
	}
	if entry.StaleHours < 0 || entry.StaleHours > borgMaxStaleHours {
		return apperr.New(400, "borg: entry %q staleHours must be between 0 and %d", entry.ID, borgMaxStaleHours)
	}

	switch borgEntryType(entry) {
	case "monitor":
		if entry.Backup != nil {
			return apperr.New(400, "borg: monitor entry %q cannot have backup settings", entry.ID)
		}
		if !hostIDs[entry.HostID] {
			return apperr.New(400, "borg: monitor entry %q points at unknown host %q", entry.ID, entry.HostID)
		}
		if !validBorgMonitorPath(entry.Path) {
			return apperr.New(400, "borg: monitor entry %q needs a valid repository path", entry.ID)
		}
	case "backup":
		if entry.Backup == nil {
			return apperr.New(400, "borg: backup entry %q needs backup settings", entry.ID)
		}
		backup := entry.Backup
		if !hostIDs[backup.SourceHostID] {
			return apperr.New(400, "borg: backup entry %q points at unknown source host %q", entry.ID, backup.SourceHostID)
		}
		if !hostIDs[backup.DestinationHostID] {
			return apperr.New(400, "borg: backup entry %q points at unknown destination host %q", entry.ID, backup.DestinationHostID)
		}
		if len(backup.SourcePaths) == 0 || len(backup.SourcePaths) > 256 {
			return apperr.New(400, "borg: backup entry %q needs 1-256 source paths", entry.ID)
		}
		for _, path := range backup.SourcePaths {
			if !validBorgSourcePath(path) {
				return apperr.New(400, "borg: backup entry %q has an invalid source path", entry.ID)
			}
		}
		if len(backup.ExcludePatterns) > 256 {
			return apperr.New(400, "borg: backup entry %q has too many ignore patterns", entry.ID)
		}
		for _, pattern := range backup.ExcludePatterns {
			if !validBorgExcludePattern(pattern) {
				return apperr.New(400, "borg: backup entry %q has an invalid ignore pattern", entry.ID)
			}
		}
		if !validBorgRepositoryPath(backup.RepositoryPath) {
			return apperr.New(400, "borg: backup entry %q needs an absolute destination repository path", entry.ID)
		}
		if _, err := parseCron(backup.Schedule); err != nil {
			return apperr.New(400, "borg: backup entry %q schedule: %v", entry.ID, err)
		}
		if !validBorgEncryption(backup.Encryption) {
			return apperr.New(400, "borg: backup entry %q has an unsupported encryption mode", entry.ID)
		}
		if backup.Compression != "" && !borgCompressionRe.MatchString(backup.Compression) {
			return apperr.New(400, "borg: backup entry %q has an invalid compression spec", entry.ID)
		}
		for _, keep := range []int{backup.KeepDaily, backup.KeepWeekly, backup.KeepMonthly} {
			if keep < 0 || keep > 9999 {
				return apperr.New(400, "borg: backup entry %q keep counts must be between 0 and 9999", entry.ID)
			}
		}
	default:
		return apperr.New(400, "borg: entry %q has unknown type %q", entry.ID, entry.Type)
	}
	return nil
}

func validBorgMonitorPath(path string) bool {
	return path != "" && len(path) <= 1024 && !strings.HasPrefix(path, "-") && !strings.ContainsAny(path, "\r\n\t\x00")
}

func validBorgSourcePath(path string) bool {
	return path != "" && len(path) <= 1024 && !strings.HasPrefix(path, "-") && !strings.ContainsAny(path, "\r\n\t\x00")
}

func validBorgExcludePattern(pattern string) bool {
	return pattern != "" && len(pattern) <= 1024 && !strings.ContainsAny(pattern, "\r\n\t\x00")
}

func validBorgRepositoryPath(path string) bool {
	return strings.HasPrefix(path, "/") && len(path) <= 1024 && !strings.ContainsAny(path, "\r\n\t\x00")
}

func validBorgEncryption(mode string) bool {
	// Keyfile modes keep the key on the source client, which would make the
	// destination repository unreadable to the monitoring scan.
	switch mode {
	case "repokey-blake2", "repokey", "none":
		return true
	default:
		return false
	}
}

func remapBorgHostIDs(raw json.RawMessage, ids map[string]string) (json.RawMessage, error) {
	var cfg BorgConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return nil, err
	}
	normalizeBorgConfig(&cfg)
	out := make([]BorgEntry, 0, len(cfg.Repositories))
	for _, entry := range cfg.Repositories {
		if borgEntryType(entry) == "backup" && entry.Backup != nil {
			backup := *entry.Backup
			source, okSource := ids[backup.SourceHostID]
			destination, okDestination := ids[backup.DestinationHostID]
			if !okSource || !okDestination {
				continue
			}
			backup.SourceHostID = source
			backup.DestinationHostID = destination
			entry.Backup = &backup
		} else {
			mapped, ok := ids[entry.HostID]
			if !ok {
				continue
			}
			entry.HostID = mapped
		}
		out = append(out, entry)
	}
	cfg.Repositories = out
	return json.Marshal(cfg)
}

func saveBorgEntry(ctx *Context, input map[string]any) (any, error) {
	id := inputID(input, "repoId", "entryId")
	typ := strings.ToLower(inputID(input, "type"))
	if typ == "" {
		typ = "monitor"
	}
	name := inputID(input, "name")
	editing := id != ""
	if !editing {
		id = slugifyBorgName(name)
	}
	entry := BorgEntry{ID: id, Name: name, Type: typ, StaleHours: intInput(input["staleHours"], 0)}

	switch typ {
	case "monitor":
		entry.HostID = inputID(input, "hostId")
		entry.Path = inputID(input, "path")
	case "backup":
		entry.Backup = &BorgBackup{
			SourceHostID:      inputID(input, "sourceHostId"),
			DestinationHostID: inputID(input, "destinationHostId"),
			SourcePaths:       borgPathsInput(input["sourcePaths"]),
			ExcludePatterns:   borgPathsInput(input["excludePatterns"]),
			RepositoryPath:    inputID(input, "repositoryPath"),
			Schedule:          inputID(input, "schedule"),
			Encryption:        inputID(input, "encryption"),
			Compression:       inputID(input, "compression"),
			KeepDaily:         intInput(input["keepDaily"], 0),
			KeepWeekly:        intInput(input["keepWeekly"], 0),
			KeepMonthly:       intInput(input["keepMonthly"], 0),
			Compact:           boolInput(input["compact"]),
			Disabled:          boolInput(input["disabled"]),
		}
	default:
		return nil, apperr.New(400, "borg: unknown entry type %q", typ)
	}
	normalizeBorgEntry(&entry)

	hosts := ctx.Store.ListHosts()
	if err := checkBorgEntry(hostIDSet(hosts), entry); err != nil {
		return nil, err
	}
	cfg, err := LoadBorg(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "borg config: %v", err)
	}
	index := -1
	for i := range cfg.Repositories {
		if cfg.Repositories[i].ID == id {
			index = i
			break
		}
	}
	if editing && index < 0 {
		return nil, apperr.New(404, "entry not found")
	}
	if !editing && index >= 0 {
		return nil, apperr.New(409, "entry id %q already exists", id)
	}
	if index >= 0 {
		cfg.Repositories[index] = entry
	} else {
		cfg.Repositories = append(cfg.Repositories, entry)
	}
	if err := validateBorgConfig(hosts, mustMarshalBorg(cfg)); err != nil {
		return nil, err
	}
	if err := ctx.Store.UpdateModuleConfig(borgConfigKey, func(json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(cfg)
	}); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("borg.entry.save", entry.Name, entry.ID, "system")
	return map[string]any{"entry": entry}, nil
}

func deleteBorgEntry(ctx *Context, input map[string]any) (any, error) {
	id := inputID(input, "repoId", "entryId")
	if !borgRepoIDRe.MatchString(id) {
		return nil, apperr.New(400, "invalid entry id")
	}
	cfg, err := LoadBorg(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "borg config: %v", err)
	}
	kept := cfg.Repositories[:0]
	found := false
	for _, entry := range cfg.Repositories {
		if entry.ID == id {
			found = true
			continue
		}
		kept = append(kept, entry)
	}
	if !found {
		return nil, apperr.New(404, "entry not found")
	}
	cfg.Repositories = kept
	if err := ctx.Store.UpdateModuleConfig(borgConfigKey, func(json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(cfg)
	}); err != nil {
		return nil, err
	}
	_ = ctx.Store.DeleteSecret(borgSecretKey(id))
	_ = ctx.Store.Audit("borg.entry.delete", id, "", "system")
	return map[string]any{"ok": true, "entryId": id}, nil
}

func borgPathsInput(value any) []string {
	switch v := value.(type) {
	case string:
		out := []string{}
		for _, line := range strings.Split(v, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				out = append(out, line)
			}
		}
		return out
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func saveBorgPassphrase(ctx *Context, input map[string]any) (any, error) {
	id := inputID(input, "repoId", "entryId")
	if err := requireBorgEntry(ctx.Store, id); err != nil {
		return nil, err
	}
	pass, _ := input["passphrase"].(string)
	if pass == "" {
		return nil, apperr.New(400, "passphrase is required")
	}
	if strings.ContainsAny(pass, "\r\n") {
		return nil, apperr.New(400, "passphrase must be a single line")
	}
	if len(pass) > 8192 {
		return nil, apperr.New(400, "passphrase is too long")
	}
	enc, err := ctx.Vault.Encrypt(pass)
	if err != nil {
		return nil, apperr.New(500, "cannot encrypt passphrase")
	}
	if err := ctx.Store.SetSecret(borgSecretKey(id), enc); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("borg.passphrase.save", id, "", "system")
	return map[string]any{"ok": true, "passphraseSet": true}, nil
}

func clearBorgPassphrase(ctx *Context, input map[string]any) (any, error) {
	id := inputID(input, "repoId", "entryId")
	if err := requireBorgEntry(ctx.Store, id); err != nil {
		return nil, err
	}
	if err := ctx.Store.DeleteSecret(borgSecretKey(id)); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("borg.passphrase.clear", id, "", "system")
	return map[string]any{"ok": true, "passphraseSet": false}, nil
}

func requireBorgEntry(st *store.Store, id string) error {
	if !borgRepoIDRe.MatchString(id) {
		return apperr.New(400, "invalid entry id")
	}
	cfg, err := LoadBorg(st)
	if err != nil {
		return apperr.New(400, "borg config: %v", err)
	}
	for _, entry := range cfg.Repositories {
		if entry.ID == id {
			return nil
		}
	}
	return apperr.New(404, "entry not found")
}

func borgSecretKey(id string) string {
	return borgSecretPrefix + id
}

// ValidBorgSecretKey reports whether name is a vault key owned by the Borg
// module, so an import cannot write arbitrary secrets.
func ValidBorgSecretKey(name string) bool {
	if !strings.HasPrefix(name, borgSecretPrefix) {
		return false
	}
	return borgRepoIDRe.MatchString(strings.TrimPrefix(name, borgSecretPrefix))
}

func HasBorgPassphrase(st *store.Store, id string) bool {
	_, ok := st.GetSecret(borgSecretKey(id))
	return ok
}

func borgPassphrase(st *store.Store, v *vault.Vault, id string) (string, error) {
	enc, ok := st.GetSecret(borgSecretKey(id))
	if !ok {
		return "", nil
	}
	return v.Decrypt(enc)
}

// PruneBorgSecrets deletes passphrases for repositories no longer in config.
func PruneBorgSecrets(st *store.Store) {
	cfg, err := LoadBorg(st)
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, repo := range cfg.Repositories {
		keep[borgSecretKey(repo.ID)] = true
	}
	for name := range st.ListSecrets() {
		if !strings.HasPrefix(name, borgSecretPrefix) {
			continue
		}
		if !keep[name] {
			_ = st.DeleteSecret(name)
		}
	}
}

// borgPathIsLocal mirrors borg's location parsing: a colon before the first
// slash means a remote location such as user@host:path.
func borgPathIsLocal(path string) bool {
	if strings.Contains(path, "://") {
		return false
	}
	colon := strings.IndexByte(path, ':')
	if colon < 0 {
		return true
	}
	slash := strings.IndexByte(path, '/')
	return slash >= 0 && slash < colon
}

func kilobytes(value string) *uint64 {
	n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return nil
	}
	bytes := n * 1024
	return &bytes
}

func redactBorg(secret, text string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[redacted]")
}

func slugifyBorgName(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 48 {
		out = strings.Trim(out[:48], "-")
	}
	if out == "" {
		return "repository"
	}
	return out
}

func nonNegative(n int64) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n)
}

func mustMarshalBorg(cfg BorgConfig) json.RawMessage {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}
