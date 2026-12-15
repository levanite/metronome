package modules

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/remote"
	"metronome/internal/store"
)

type BorgBackupResult struct {
	ID              string `json:"id"`
	Archive         string `json:"archive"`
	Repository      string `json:"repository"`
	SourceHost      string `json:"sourceHost"`
	DestinationHost string `json:"destinationHost"`
	StartedAt       string `json:"startedAt"`
	FinishedAt      string `json:"finishedAt"`
	Output          string `json:"output"`
}

type borgRunState struct {
	Running    bool
	StartedAt  string
	FinishedAt string
	Archive    string
	Error      string
	OK         bool
}

var borgRuns = struct {
	sync.Mutex
	m map[string]borgRunState
}{m: map[string]borgRunState{}}

func borgRunStart(id string) bool {
	borgRuns.Lock()
	defer borgRuns.Unlock()
	state := borgRuns.m[id]
	if state.Running {
		return false
	}
	state = borgRunState{Running: true, StartedAt: time.Now().UTC().Format(time.RFC3339)}
	borgRuns.m[id] = state
	return true
}

func borgRunFinish(id, archive string, err error) {
	borgRuns.Lock()
	defer borgRuns.Unlock()
	state := borgRuns.m[id]
	state.Running = false
	state.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	state.Archive = archive
	state.OK = err == nil
	if err != nil {
		state.Error = err.Error()
	} else {
		state.Error = ""
	}
	borgRuns.m[id] = state
}

func borgRunSnapshot(id string) borgRunState {
	borgRuns.Lock()
	defer borgRuns.Unlock()
	return borgRuns.m[id]
}

func scanBorgEntry(ctx *Context, entry BorgEntry, defaultStale int) BorgEntryStatus {
	if borgEntryType(entry) == "backup" && entry.Backup != nil {
		return scanBorgBackupEntry(ctx, entry, defaultStale)
	}
	repo := scanBorgRepository(ctx, entry, defaultStale)
	status := BorgEntryStatus{BorgRepositoryStatus: repo, Type: "monitor"}
	host, ok := ctx.Store.GetHost(entry.HostID)
	if !ok {
		status.Requirements = []BorgRequirementStatus{{
			HostID: entry.HostID, Required: entry.Requires, Missing: []string{}, Error: "host not found",
		}}
	} else {
		checkErr := ""
		if len(repo.Tools) == 0 {
			checkErr = repo.Error
			if checkErr == "" {
				checkErr = "host tools not checked"
			}
		}
		status.Requirements = []BorgRequirementStatus{borgRequirement(host, entry.Requires, repo.Tools, checkErr)}
	}
	status.Drift = borgDrift(status.Requirements)
	return status
}

func scanBorgBackupEntry(ctx *Context, entry BorgEntry, defaultStale int) BorgEntryStatus {
	status := BorgEntryStatus{
		Type:              "backup",
		SourceHostID:      entry.Backup.SourceHostID,
		DestinationHostID: entry.Backup.DestinationHostID,
		Schedule:          entry.Backup.Schedule,
	}
	source, sourceOK := ctx.Store.GetHost(entry.Backup.SourceHostID)
	destination, destinationOK := ctx.Store.GetHost(entry.Backup.DestinationHostID)
	if sourceOK {
		status.SourceHostName = source.Name
	}
	if destinationOK {
		status.DestinationHostName = destination.Name
	}

	repoEntry := BorgEntry{
		ID:         entry.ID,
		Name:       entry.Name,
		Type:       "monitor",
		HostID:     entry.Backup.DestinationHostID,
		Path:       entry.Backup.RepositoryPath,
		StaleHours: entry.StaleHours,
	}
	status.BorgRepositoryStatus = scanBorgRepository(ctx, repoEntry, defaultStale)

	if sourceOK {
		tools, err := checkBorgHostTools(ctx, source)
		checkErr := ""
		if err != nil {
			checkErr = err.Error()
			status.SSHError = "source host tools could not be checked: " + checkErr
		}
		status.Requirements = append(status.Requirements, borgRequirement(source, entry.Requires, tools, checkErr))
		if err == nil && destinationOK {
			if tools["ssh"] {
				status.SSHReady, status.SSHError = checkBorgSSH(ctx, source, destination)
			} else {
				status.SSHError = "ssh client is not installed on the source host"
			}
		} else if err == nil && !destinationOK {
			status.SSHError = "destination host not found"
		}
	} else {
		status.Requirements = append(status.Requirements, BorgRequirementStatus{
			HostID: entry.Backup.SourceHostID, Required: entry.Requires, Missing: []string{}, Error: "source host not found",
		})
		status.SSHError = "source host not found"
	}

	if destinationOK {
		checkErr := ""
		if len(status.Tools) == 0 {
			checkErr = status.Error
			if checkErr == "" {
				checkErr = "host tools not checked"
			}
		}
		status.Requirements = append(status.Requirements, borgRequirement(destination, entry.Requires, status.Tools, checkErr))
	} else {
		status.Requirements = append(status.Requirements, BorgRequirementStatus{
			HostID: entry.Backup.DestinationHostID, Required: entry.Requires, Missing: []string{}, Error: "destination host not found",
		})
	}

	status.Drift = borgDrift(status.Requirements)
	if status.Drift {
		status.Warnings = append(status.Warnings, "required packages are missing")
	}

	run := borgRunSnapshot(entry.ID)
	status.Running = run.Running
	status.LastRunAt = run.FinishedAt
	status.LastRunOK = run.OK
	status.LastRunError = run.Error
	status.LastRunArchive = run.Archive
	if run.Running && run.StartedAt != "" {
		status.LastRunAt = run.StartedAt
	}
	if !entry.Backup.Disabled {
		if next, ok := nextBorgRun(entry.Backup.Schedule, time.Now()); ok {
			status.NextRun = next.UTC().Format(time.RFC3339)
		}
	}
	return status
}

func borgRequirement(host store.Host, required []string, tools map[string]bool, checkErr string) BorgRequirementStatus {
	res := BorgRequirementStatus{
		HostID:   host.ID,
		HostName: host.Name,
		Address:  host.Address,
		Username: host.Username,
		Required: required,
		Missing:  []string{},
	}
	if tools == nil {
		res.Error = checkErr
		if res.Error == "" {
			res.Error = "host tools not checked"
		}
		return res
	}
	for _, tool := range required {
		if !tools[tool] {
			res.Missing = append(res.Missing, tool)
		}
	}
	res.OK = len(res.Missing) == 0
	return res
}

func borgDrift(requirements []BorgRequirementStatus) bool {
	for _, req := range requirements {
		if len(req.Missing) > 0 {
			return true
		}
	}
	return false
}

func checkBorgHostTools(ctx *Context, host store.Host) (map[string]bool, error) {
	target, err := sshTarget(host, ctx.Store, ctx.Vault)
	if err != nil {
		return nil, err
	}
	out, err := remote.RunUserTimeout(target, borgToolsScript(), 15*time.Second)
	if err != nil {
		return nil, err
	}
	tools := map[string]bool{}
	for _, line := range strings.Split(sectionBody(splitByMarkers(out), "@@TOOLS"), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			tools[key] = value == "1"
		}
	}
	if len(tools) == 0 {
		return nil, errors.New("host did not report installed tools")
	}
	return tools, nil
}

func borgToolsScript() string {
	return `echo @@TOOLS
if command -v borg >/dev/null 2>&1 || [ -x /usr/bin/borg ] || [ -x /usr/local/bin/borg ] || [ -x /opt/borg/borg ]; then echo borg=1; else echo borg=0; fi
if command -v ssh >/dev/null 2>&1; then echo ssh=1; else echo ssh=0; fi
echo @@END
`
}

func checkBorgSSH(ctx *Context, source, destination store.Host) (bool, string) {
	target, err := sshTarget(source, ctx.Store, ctx.Vault)
	if err != nil {
		return false, err.Error()
	}
	out, err := remote.RunUserTimeout(target, borgSSHCheckScript(destination), 20*time.Second)
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		if msg == "" {
			msg = "ssh check failed"
		}
		return false, msg
	}
	return true, ""
}

func borgSSHCheckScript(destination store.Host) string {
	return fmt.Sprintf(`command -v ssh >/dev/null 2>&1 || { echo 'ssh client is not installed' >&2; exit 1; }
ssh -p %d -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=8 %s true
`, destination.Port, remote.ShellQuote(borgSSHTarget(destination)))
}

func borgSSHTarget(host store.Host) string {
	address := host.Address
	if strings.Contains(address, ":") && !strings.HasPrefix(address, "[") {
		address = "[" + address + "]"
	}
	return host.Username + "@" + address
}

func runBorgBackup(ctx *Context, input map[string]any) (any, error) {
	id := inputID(input, "backupId", "repoId", "entryId")
	cfg, err := LoadBorg(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "borg config: %v", err)
	}
	entry, ok := findBorgEntry(cfg, id)
	if !ok {
		return nil, apperr.New(404, "backup entry not found")
	}
	if borgEntryType(entry) != "backup" || entry.Backup == nil {
		return nil, apperr.New(400, "entry is not a managed backup")
	}
	if !borgRunStart(id) {
		return nil, apperr.New(409, "backup is already running")
	}
	fail := func(err error) (any, error) {
		borgRunFinish(id, "", err)
		_ = ctx.Store.Audit("borg.backup.fail", entry.Name, entry.ID, "system")
		return nil, err
	}

	source, ok := ctx.Store.GetHost(entry.Backup.SourceHostID)
	if !ok {
		return fail(apperr.New(400, "source host not found"))
	}
	destination, ok := ctx.Store.GetHost(entry.Backup.DestinationHostID)
	if !ok {
		return fail(apperr.New(400, "destination host not found"))
	}

	sourceTools, err := checkBorgHostTools(ctx, source)
	if err != nil {
		return fail(apperr.New(400, "source host: %v", err))
	}
	if !sourceTools["borg"] {
		return fail(apperr.New(400, "borg is not installed on the source host"))
	}
	if !sourceTools["ssh"] {
		return fail(apperr.New(400, "ssh client is not installed on the source host"))
	}
	destinationTools, err := checkBorgHostTools(ctx, destination)
	if err != nil {
		return fail(apperr.New(400, "destination host: %v", err))
	}
	if !destinationTools["borg"] {
		return fail(apperr.New(400, "borg is not installed on the destination host"))
	}
	if ready, message := checkBorgSSH(ctx, source, destination); !ready {
		return fail(apperr.New(400, "source host cannot reach the destination over SSH: %s", message))
	}

	pass := ""
	if HasBorgPassphrase(ctx.Store, entry.ID) {
		pass, err = borgPassphrase(ctx.Store, ctx.Vault, entry.ID)
		if err != nil {
			return fail(apperr.New(400, "cannot decrypt the stored passphrase"))
		}
	}
	if strings.ContainsAny(pass, "\r\n") {
		return fail(apperr.New(400, "the stored passphrase must be a single line"))
	}
	stdin := ""
	if pass != "" {
		stdin = pass + "\n"
	}

	archive := entry.ID + "-" + time.Now().UTC().Format("2006-01-02T15-04-05")
	startedAt := time.Now().UTC()
	ctx.report("Backing up "+source.Name+" to "+destination.Name, 0, 1)
	sourceTarget, err := sshTarget(source, ctx.Store, ctx.Vault)
	if err != nil {
		return fail(apperr.New(400, "source host: %v", err))
	}
	out, err := remote.RunUserStdinTimeout(sourceTarget, borgBackupScript(entry, destination, archive), stdin, borgBackupTimeout)
	if err != nil {
		message := redactBorg(pass, err.Error())
		return fail(apperr.New(502, "backup failed: %s", message))
	}
	borgRunFinish(id, archive, nil)
	ctx.report("Backup finished", 1, 1)
	_ = ctx.Store.Audit("borg.backup.run", entry.Name, entry.ID, "system")
	return BorgBackupResult{
		ID:              entry.ID,
		Archive:         archive,
		Repository:      borgRemoteRepo(destination, entry.Backup.RepositoryPath),
		SourceHost:      source.Name,
		DestinationHost: destination.Name,
		StartedAt:       startedAt.Format(time.RFC3339),
		FinishedAt:      time.Now().UTC().Format(time.RFC3339),
		Output:          truncateBorgOutput(redactBorg(pass, out)),
	}, nil
}

func borgBackupScript(entry BorgEntry, destination store.Host, archive string) string {
	backup := entry.Backup
	var b strings.Builder
	b.WriteString("if IFS= read -r BORG_PASSPHRASE; then export BORG_PASSPHRASE; fi\n")
	b.WriteString("cache_root=\"${XDG_CACHE_HOME:-}\"\n")
	b.WriteString("[ -n \"$cache_root\" ] || cache_root=\"${HOME:+$HOME/.cache}\"\n")
	b.WriteString("[ -n \"$cache_root\" ] || cache_root=/tmp/metronome-borg-cache\n")
	b.WriteString("export BORG_CACHE_DIR=\"$cache_root/metronome-borg-backup\"\n")
	b.WriteString("export BORG_SECURITY_DIR=\"$cache_root/metronome-borg-backup-security\"\n")
	b.WriteString("export BORG_LOCK_WAIT=20\n")
	b.WriteString("BORG=\"\"\n")
	b.WriteString("if command -v borg >/dev/null 2>&1; then BORG=$(command -v borg); fi\n")
	b.WriteString("if [ -z \"$BORG\" ]; then\n")
	b.WriteString("  for p in /usr/bin/borg /usr/local/bin/borg /opt/borg/borg; do\n")
	b.WriteString("    if [ -x \"$p\" ]; then BORG=\"$p\"; break; fi\n")
	b.WriteString("  done\n")
	b.WriteString("fi\n")
	b.WriteString("if [ -z \"$BORG\" ]; then echo 'borg is not installed' >&2; exit 1; fi\n")
	b.WriteString("command -v ssh >/dev/null 2>&1 || { echo 'ssh client is not installed' >&2; exit 1; }\n")
	rsh := fmt.Sprintf("ssh -p %d -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10", destination.Port)
	b.WriteString("export BORG_RSH=" + remote.ShellQuote(rsh) + "\n")
	b.WriteString("export BORG_UNKNOWN_UNENCRYPTED_REPO_ACCESS_IS_OK=yes\n")
	b.WriteString("export BORG_RELOCATED_REPO_ACCESS_IS_OK=no\n")
	b.WriteString("REPO=" + remote.ShellQuote(borgRemoteRepo(destination, backup.RepositoryPath)) + "\n")
	b.WriteString("ARCHIVE=" + remote.ShellQuote(archive) + "\n")
	b.WriteString("tmp=$(mktemp -d 2>/dev/null) || { echo 'cannot create a temporary directory' >&2; exit 1; }\n")
	b.WriteString("trap 'rm -rf \"$tmp\"' EXIT\n")
	b.WriteString("if ! \"$BORG\" info --json \"$REPO\" >/dev/null 2>\"$tmp/err\"; then\n")
	b.WriteString("  if grep -qiE 'does not exist|not a valid repository' \"$tmp/err\"; then\n")
	b.WriteString("    echo 'Initializing repository'\n")
	fmt.Fprintf(&b, "    \"$BORG\" init --encryption=%s \"$REPO\" || { cat \"$tmp/err\" >&2; exit 1; }\n", remote.ShellQuote(backup.Encryption))
	b.WriteString("  else\n    cat \"$tmp/err\" >&2; exit 1\n  fi\nfi\n")
	b.WriteString("\"$BORG\" create --stats")
	if backup.Compression != "" {
		b.WriteString(" --compression " + remote.ShellQuote(backup.Compression))
	}
	for _, pattern := range backup.ExcludePatterns {
		b.WriteString(" --exclude " + remote.ShellQuote(pattern))
	}
	b.WriteString(" \"$REPO::$ARCHIVE\"")
	for _, path := range backup.SourcePaths {
		b.WriteString(" " + remote.ShellQuote(path))
	}
	b.WriteString("\n")
	if backup.KeepDaily > 0 || backup.KeepWeekly > 0 || backup.KeepMonthly > 0 {
		b.WriteString("\"$BORG\" prune --stats")
		if backup.KeepDaily > 0 {
			fmt.Fprintf(&b, " --keep-daily %d", backup.KeepDaily)
		}
		if backup.KeepWeekly > 0 {
			fmt.Fprintf(&b, " --keep-weekly %d", backup.KeepWeekly)
		}
		if backup.KeepMonthly > 0 {
			fmt.Fprintf(&b, " --keep-monthly %d", backup.KeepMonthly)
		}
		b.WriteString(" \"$REPO\"\n")
	}
	if backup.Compact {
		b.WriteString("\"$BORG\" compact \"$REPO\"\n")
	}
	return b.String()
}

func borgRemoteRepo(host store.Host, path string) string {
	return borgSSHTarget(host) + ":" + path
}

func findBorgEntry(cfg BorgConfig, id string) (BorgEntry, bool) {
	for _, entry := range cfg.Repositories {
		if entry.ID == id {
			return entry, true
		}
	}
	return BorgEntry{}, false
}

func truncateBorgOutput(text string) string {
	const limit = 16_000
	text = strings.TrimSpace(text)
	if len(text) > limit {
		return text[:limit] + "\n[output truncated]"
	}
	return text
}

// RunBorgScheduler runs due managed backups. The callback should execute the
// run-backup action, and is invoked in its own goroutine.
func RunBorgScheduler(ctx context.Context, st *store.Store, run func(id string), paused func() bool) {
	last := map[string]string{}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if paused != nil && paused() {
				continue
			}
			cfg, err := LoadBorg(st)
			if err != nil {
				continue
			}
			key := now.Format("2006-01-02T15:04")
			for _, entry := range cfg.Repositories {
				if borgEntryType(entry) != "backup" || entry.Backup == nil || entry.Backup.Disabled {
					continue
				}
				spec, err := parseCron(entry.Backup.Schedule)
				if err != nil || !spec.matches(now) {
					continue
				}
				if last[entry.ID] == key || borgRunSnapshot(entry.ID).Running {
					continue
				}
				last[entry.ID] = key
				go run(entry.ID)
			}
		}
	}
}
