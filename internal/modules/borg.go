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

// Borg scans repositories over SSH as the host's login user. It reads metadata
// only: `borg info --json` and `borg list --short`. It never creates, prunes,
// or modifies archives.
const (
	borgConfigKey     = "borg"
	borgSecretPrefix  = "borg-repo-passphrase/"
	borgScanTimeout   = 60 * time.Second
	borgMaxStaleHours = 24 * 365
)

var borgRepoIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// borgRepoLocks serializes scans of the same repository. Borg takes an exclusive
// lock on its local cache, so two scans of one repository must not overlap.
var borgRepoLocks sync.Map

func lockBorgRepository(id string) func() {
	value, _ := borgRepoLocks.LoadOrStore(id, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// BorgRepository is one monitored repository. The host runs borg; the path is
// whatever `borg info` accepts there, including an SSH location.
type BorgRepository struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	HostID     string `json:"hostId"`
	Path       string `json:"path"`
	StaleHours int    `json:"staleHours,omitempty"`
}

// BorgConfig is the module config stored in modules/borg.json.
type BorgConfig struct {
	StaleHours   int              `json:"staleHours,omitempty"`
	Repositories []BorgRepository `json:"repositories,omitempty"`
}

type BorgRepositoryStatus struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	HostID          string   `json:"hostId"`
	HostName        string   `json:"hostName"`
	Address         string   `json:"address"`
	Username        string   `json:"username"`
	Path            string   `json:"path"`
	OK              bool     `json:"ok"`
	Error           string   `json:"error,omitempty"`
	BorgVersion     string   `json:"borgVersion,omitempty"`
	Encryption      string   `json:"encryption,omitempty"`
	ArchiveCount    int      `json:"archiveCount"`
	LastBackup      string   `json:"lastBackup,omitempty"`
	LastArchive     string   `json:"lastArchive,omitempty"`
	AgeHours        *float64 `json:"ageHours,omitempty"`
	Stale           bool     `json:"stale"`
	StaleHours      int      `json:"staleHours"`
	PassphraseSet   bool     `json:"passphraseSet"`
	OriginalBytes   uint64   `json:"originalBytes"`
	CompressedBytes uint64   `json:"compressedBytes"`
	StoredBytes     uint64   `json:"storedBytes"`
	DiskTotalBytes  *uint64  `json:"diskTotalBytes,omitempty"`
	DiskUsedBytes   *uint64  `json:"diskUsedBytes,omitempty"`
	DiskAvailBytes  *uint64  `json:"diskAvailBytes,omitempty"`
	Local           bool     `json:"local"`
	TotalChunks     uint64   `json:"totalChunks"`
	UniqueChunks    uint64   `json:"uniqueChunks"`
	Warnings        []string `json:"warnings"`
}

type BorgDiscovery struct {
	ReadOnly     bool                   `json:"readOnly"`
	Notice       string                 `json:"notice"`
	Repositories []BorgRepositoryStatus `json:"repositories"`
	Warnings     int                    `json:"warnings"`
}

func Borg() *Module {
	return &Module{
		ID:          borgConfigKey,
		Name:        "Borg backups",
		Description: "Monitor borg repositories on hosts: size, archive count, last backup, and staleness.",
		Category:    "backup",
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
				Name:        "Save repository",
				Description: "Add or update a monitored repository.",
				InputSchema: []Field{
					{Name: "repoId", Type: "string", Label: "Repository ID"},
					{Name: "name", Type: "string", Label: "Name", Required: true},
					{Name: "hostId", Type: "string", Label: "Host", Required: true},
					{Name: "path", Type: "string", Label: "Repository path", Required: true},
					{Name: "staleHours", Type: "number", Label: "Warn when older than (hours)"},
				},
				Run: saveBorgRepository,
			},
			{
				ID:          "delete-repo",
				Name:        "Delete repository",
				Description: "Stop monitoring a repository and remove its stored passphrase.",
				InputSchema: []Field{{Name: "repoId", Type: "string", Label: "Repository ID", Required: true}},
				Run:         deleteBorgRepository,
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
	repos := make([]BorgRepository, 0, len(cfg.Repositories))
	for _, repo := range cfg.Repositories {
		if hostFilter != "" && repo.HostID != hostFilter {
			continue
		}
		repos = append(repos, repo)
	}

	statuses := mapConcurrent(repos, 4, func(repo BorgRepository) BorgRepositoryStatus {
		return scanBorgRepository(ctx, repo, cfg.StaleHours)
	})
	disc := BorgDiscovery{
		ReadOnly:     true,
		Notice:       "Read-only. Runs borg as the host's SSH user; passphrases stay encrypted in the vault.",
		Repositories: statuses,
	}
	for _, status := range statuses {
		if !status.OK {
			disc.Warnings++
		}
		disc.Warnings += len(status.Warnings)
	}
	return disc, nil
}

func scanBorgRepository(ctx *Context, repo BorgRepository, defaultStale int) BorgRepositoryStatus {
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
func parseBorgScan(raw string, repo BorgRepository, defaultStale int, passphraseSet bool, now time.Time) BorgRepositoryStatus {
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
	if hasSection(sections, "@@NOBORG") {
		res.Error = "borg is not installed for the SSH user"
		return res
	}
	if hasSection(sections, "@@TMPFAIL") {
		res.Error = "cannot create a temporary directory on the host"
		return res
	}
	res.BorgVersion = strings.TrimSpace(sectionBody(sections, "@@VERSION"))
	res.Local = borgPathIsLocal(repo.Path)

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
	b.WriteString("export BORG_LOCK_WAIT=20\n")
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
		repo := &cfg.Repositories[i]
		repo.ID = strings.TrimSpace(repo.ID)
		repo.Name = strings.TrimSpace(repo.Name)
		repo.HostID = strings.TrimSpace(repo.HostID)
		repo.Path = strings.TrimSpace(repo.Path)
	}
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
	for _, repo := range cfg.Repositories {
		if err := checkBorgRepository(known, repo); err != nil {
			return err
		}
		if seen[repo.ID] {
			return apperr.New(400, "borg: duplicate repository id %q", repo.ID)
		}
		seen[repo.ID] = true
	}
	return nil
}

func checkBorgRepository(hostIDs map[string]bool, repo BorgRepository) error {
	if !borgRepoIDRe.MatchString(repo.ID) {
		return apperr.New(400, "borg: invalid repository id %q", repo.ID)
	}
	if repo.Name == "" || len(repo.Name) > 80 || strings.ContainsAny(repo.Name, "\r\n\t") {
		return apperr.New(400, "borg: repository %q needs a name of 1-80 printable characters", repo.ID)
	}
	if !hostIDs[repo.HostID] {
		return apperr.New(400, "borg: repository %q points at unknown host %q", repo.ID, repo.HostID)
	}
	if repo.Path == "" || len(repo.Path) > 1024 || strings.HasPrefix(repo.Path, "-") || strings.ContainsAny(repo.Path, "\r\n\t\x00") {
		return apperr.New(400, "borg: repository %q needs a valid path", repo.ID)
	}
	if repo.StaleHours < 0 || repo.StaleHours > borgMaxStaleHours {
		return apperr.New(400, "borg: repository %q staleHours must be between 0 and %d", repo.ID, borgMaxStaleHours)
	}
	return nil
}

func remapBorgHostIDs(raw json.RawMessage, ids map[string]string) (json.RawMessage, error) {
	var cfg BorgConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return nil, err
	}
	normalizeBorgConfig(&cfg)
	out := make([]BorgRepository, 0, len(cfg.Repositories))
	for _, repo := range cfg.Repositories {
		mapped, ok := ids[repo.HostID]
		if !ok {
			continue
		}
		repo.HostID = mapped
		out = append(out, repo)
	}
	cfg.Repositories = out
	return json.Marshal(cfg)
}

func saveBorgRepository(ctx *Context, input map[string]any) (any, error) {
	id := inputID(input, "repoId")
	name := inputID(input, "name")
	hostID := inputID(input, "hostId")
	path := inputID(input, "path")
	staleHours := intInput(input["staleHours"], 0)
	editing := id != ""
	if !editing {
		id = slugifyBorgName(name)
	}
	repo := BorgRepository{ID: id, Name: name, HostID: hostID, Path: path, StaleHours: staleHours}

	hosts := ctx.Store.ListHosts()
	if err := checkBorgRepository(hostIDSet(hosts), repo); err != nil {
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
		return nil, apperr.New(404, "repository not found")
	}
	if !editing && index >= 0 {
		return nil, apperr.New(409, "repository id %q already exists", id)
	}
	if index >= 0 {
		cfg.Repositories[index] = repo
	} else {
		cfg.Repositories = append(cfg.Repositories, repo)
	}
	if err := validateBorgConfig(hosts, mustMarshalBorg(cfg)); err != nil {
		return nil, err
	}
	if err := ctx.Store.UpdateModuleConfig(borgConfigKey, func(json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(cfg)
	}); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("borg.repo.save", repo.Name, repo.ID, "system")
	return map[string]any{"repository": repo}, nil
}

func deleteBorgRepository(ctx *Context, input map[string]any) (any, error) {
	id := inputID(input, "repoId")
	if !borgRepoIDRe.MatchString(id) {
		return nil, apperr.New(400, "invalid repository id")
	}
	cfg, err := LoadBorg(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "borg config: %v", err)
	}
	kept := cfg.Repositories[:0]
	found := false
	for _, repo := range cfg.Repositories {
		if repo.ID == id {
			found = true
			continue
		}
		kept = append(kept, repo)
	}
	if !found {
		return nil, apperr.New(404, "repository not found")
	}
	cfg.Repositories = kept
	if err := ctx.Store.UpdateModuleConfig(borgConfigKey, func(json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(cfg)
	}); err != nil {
		return nil, err
	}
	_ = ctx.Store.DeleteSecret(borgSecretKey(id))
	_ = ctx.Store.Audit("borg.repo.delete", id, "", "system")
	return map[string]any{"ok": true, "repositoryId": id}, nil
}

func saveBorgPassphrase(ctx *Context, input map[string]any) (any, error) {
	id := inputID(input, "repoId")
	if err := requireBorgRepository(ctx.Store, id); err != nil {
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
	id := inputID(input, "repoId")
	if err := requireBorgRepository(ctx.Store, id); err != nil {
		return nil, err
	}
	if err := ctx.Store.DeleteSecret(borgSecretKey(id)); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("borg.passphrase.clear", id, "", "system")
	return map[string]any{"ok": true, "passphraseSet": false}, nil
}

func requireBorgRepository(st *store.Store, id string) error {
	if !borgRepoIDRe.MatchString(id) {
		return apperr.New(400, "invalid repository id")
	}
	cfg, err := LoadBorg(st)
	if err != nil {
		return apperr.New(400, "borg config: %v", err)
	}
	for _, repo := range cfg.Repositories {
		if repo.ID == id {
			return nil
		}
	}
	return apperr.New(404, "repository not found")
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
