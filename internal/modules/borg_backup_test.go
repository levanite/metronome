package modules

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"metronome/internal/store"
	"metronome/internal/vault"
)

func TestParseCron(t *testing.T) {
	spec, err := parseCron("0 2 * * *")
	if err != nil {
		t.Fatal(err)
	}
	morning := time.Date(2024, 1, 1, 2, 0, 0, 0, time.Local)
	if !spec.matches(morning) {
		t.Fatal("02:00 should match")
	}
	if spec.matches(morning.Add(time.Minute)) {
		t.Fatal("02:01 should not match")
	}

	quarter, err := parseCron("*/15 * * * *")
	if err != nil {
		t.Fatal(err)
	}
	for _, minute := range []int{0, 15, 30, 45} {
		if !quarter.matches(time.Date(2024, 1, 1, 5, minute, 0, 0, time.Local)) {
			t.Fatalf("minute %d should match", minute)
		}
	}
	if quarter.matches(time.Date(2024, 1, 1, 5, 7, 0, 0, time.Local)) {
		t.Fatal("minute 7 should not match")
	}

	// 7 is Sunday in cron.
	sunday, err := parseCron("0 0 * * 7")
	if err != nil {
		t.Fatal(err)
	}
	if !sunday.matches(time.Date(2024, 1, 7, 0, 0, 0, 0, time.Local)) {
		t.Fatal("Sunday should match weekday 7")
	}
}

func TestParseCronDomDowOr(t *testing.T) {
	spec, err := parseCron("0 0 13 * 5")
	if err != nil {
		t.Fatal(err)
	}
	// Friday the 5th matches on weekday.
	if !spec.matches(time.Date(2024, 1, 5, 0, 0, 0, 0, time.Local)) {
		t.Fatal("Friday should match")
	}
	// Saturday the 13th matches on day-of-month.
	if !spec.matches(time.Date(2024, 1, 13, 0, 0, 0, 0, time.Local)) {
		t.Fatal("13th should match")
	}
	// Saturday the 6th matches neither.
	if spec.matches(time.Date(2024, 1, 6, 0, 0, 0, 0, time.Local)) {
		t.Fatal("Saturday the 6th should not match")
	}
}

func TestParseCronRejectsBadSchedules(t *testing.T) {
	for _, expr := range []string{
		"",
		"* * * *",
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * * 13 *",
		"* * * * 8",
		"*/0 * * * *",
		"a * * * *",
	} {
		if _, err := parseCron(expr); err == nil {
			t.Fatalf("accepted %q", expr)
		}
	}
}

func TestNextBorgRun(t *testing.T) {
	after := time.Date(2024, 6, 1, 12, 30, 0, 0, time.Local)
	next, ok := nextBorgRun("0 2 * * *", after)
	if !ok {
		t.Fatal("no next run")
	}
	want := time.Date(2024, 6, 2, 2, 0, 0, 0, time.Local)
	if !next.Equal(want) {
		t.Fatalf("next = %v, want %v", next, want)
	}
}

func TestValidateBorgBackupConfig(t *testing.T) {
	hosts := []store.Host{{ID: "h1"}, {ID: "h2"}}
	valid := BorgConfig{Repositories: []BorgEntry{{
		ID:   "home",
		Name: "Home",
		Type: "backup",
		Backup: &BorgBackup{
			SourceHostID:      "h1",
			DestinationHostID: "h2",
			SourcePaths:       []string{"/home", "/etc"},
			RepositoryPath:    "/srv/borg/home",
			Schedule:          "0 2 * * *",
		},
	}}}
	if err := validateBorgConfig(hosts, mustMarshalBorg(valid)); err != nil {
		t.Fatalf("valid backup rejected: %v", err)
	}

	bad := []BorgConfig{
		{Repositories: []BorgEntry{{ID: "x", Name: "X", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "nope", DestinationHostID: "h2", SourcePaths: []string{"/"}, RepositoryPath: "/r", Schedule: "0 2 * * *",
		}}}},
		{Repositories: []BorgEntry{{ID: "x", Name: "X", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "h1", DestinationHostID: "h2", SourcePaths: []string{"/"}, RepositoryPath: "relative", Schedule: "0 2 * * *",
		}}}},
		{Repositories: []BorgEntry{{ID: "x", Name: "X", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "h1", DestinationHostID: "h2", SourcePaths: nil, RepositoryPath: "/r", Schedule: "0 2 * * *",
		}}}},
		{Repositories: []BorgEntry{{ID: "x", Name: "X", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "h1", DestinationHostID: "h2", SourcePaths: []string{"/"}, RepositoryPath: "/r", Schedule: "bad",
		}}}},
		{Repositories: []BorgEntry{{ID: "x", Name: "X", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "h1", DestinationHostID: "h2", SourcePaths: []string{"/"}, ExcludePatterns: []string{"bad\npattern"}, RepositoryPath: "/r", Schedule: "0 2 * * *",
		}}}},
		{Repositories: []BorgEntry{{ID: "x", Name: "X", Type: "monitor", HostID: "h1", Path: "/r", Backup: &BorgBackup{}}}},
		{Repositories: []BorgEntry{{ID: "x", Name: "X", Type: "other", HostID: "h1", Path: "/r"}}},
	}
	for i, cfg := range bad {
		if err := validateBorgConfig(hosts, mustMarshalBorg(cfg)); err == nil {
			t.Fatalf("bad config %d accepted", i)
		}
	}

	shared := BorgConfig{Repositories: []BorgEntry{
		{ID: "a", Name: "A", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "h1", DestinationHostID: "h2", SourcePaths: []string{"/a"}, RepositoryPath: "/srv/borg", Schedule: "0 2 * * *",
		}},
		{ID: "b", Name: "B", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "h1", DestinationHostID: "h2", SourcePaths: []string{"/b"}, RepositoryPath: "/srv/borg", Schedule: "0 3 * * *",
		}},
	}}
	if err := validateBorgConfig(hosts, mustMarshalBorg(shared)); err == nil {
		t.Fatal("shared destination repository accepted")
	}
}

func TestNormalizeBorgEntryAddsBorgRequirement(t *testing.T) {
	entry := BorgEntry{ID: "x", Name: "X", Type: "", HostID: "h1", Path: "/r"}
	normalizeBorgEntry(&entry)
	if entry.Type != "monitor" {
		t.Fatalf("type = %q", entry.Type)
	}
	if len(entry.Requires) != 1 || entry.Requires[0] != "borg" {
		t.Fatalf("requires = %v", entry.Requires)
	}

	backup := BorgEntry{ID: "b", Name: "B", Type: "backup", Backup: &BorgBackup{
		SourceHostID: "h1", DestinationHostID: "h2", SourcePaths: []string{" /a ", ""}, RepositoryPath: "/r", Schedule: "0 2 * * *",
	}}
	normalizeBorgEntry(&backup)
	if backup.Backup.Encryption != borgDefaultEncryption {
		t.Fatalf("encryption = %q", backup.Backup.Encryption)
	}
	if len(backup.Backup.SourcePaths) != 1 {
		t.Fatalf("paths = %v", backup.Backup.SourcePaths)
	}
}

func TestBorgBackupScript(t *testing.T) {
	entry := BorgEntry{
		ID:   "home",
		Name: "Home",
		Type: "backup",
		Backup: &BorgBackup{
			SourceHostID:      "h1",
			DestinationHostID: "h2",
			SourcePaths:       []string{"/home", "/etc"},
			ExcludePatterns:   []string{"sh:/home/*/.cache", "*.tmp"},
			RepositoryPath:    "/srv/borg/home",
			Schedule:          "0 2 * * *",
			Encryption:        "repokey-blake2",
			Compression:       "zstd,3",
			KeepDaily:         7,
			KeepWeekly:        4,
			KeepMonthly:       6,
			Compact:           true,
		},
	}
	destination := store.Host{Address: "10.0.0.2", Port: 2222, Username: "backup"}
	script := borgBackupScript(entry, destination, "home-2024-01-01T02-00-00")
	for _, want := range []string{
		"init --encryption='repokey-blake2'",
		"\"$BORG\" create --stats --compression 'zstd,3' --exclude 'sh:/home/*/.cache' --exclude '*.tmp'",
		"\"$REPO::$ARCHIVE\" '/home' '/etc'",
		"\"$BORG\" prune --stats --keep-daily 7 --keep-weekly 4 --keep-monthly 6 \"$REPO\"",
		"\"$BORG\" compact \"$REPO\"",
		"BORG_RSH='ssh -p 2222",
		"backup@10.0.0.2:/srv/borg/home",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "BORG_PASSPHRASE='") {
		t.Fatal("script embeds a passphrase literal")
	}
}

func TestBorgRemoteRepo(t *testing.T) {
	host := store.Host{Address: "backup.example", Username: "root"}
	if got := borgRemoteRepo(host, "/srv/borg"); got != "root@backup.example:/srv/borg" {
		t.Fatalf("repo = %q", got)
	}
	host.Address = "::1"
	if got := borgRemoteRepo(host, "/srv/borg"); got != "root@[::1]:/srv/borg" {
		t.Fatalf("ipv6 repo = %q", got)
	}
}

func TestBorgRequirementsAndDrift(t *testing.T) {
	host := store.Host{ID: "h1", Name: "one"}
	missing := borgRequirement(host, []string{"borg"}, map[string]bool{"borg": false}, "")
	if !borgDrift([]BorgRequirementStatus{missing}) {
		t.Fatal("missing borg should be drift")
	}
	if len(missing.Missing) != 1 || missing.Missing[0] != "borg" {
		t.Fatalf("missing = %v", missing.Missing)
	}
	present := borgRequirement(host, []string{"borg"}, map[string]bool{"borg": true}, "")
	if !present.OK || borgDrift([]BorgRequirementStatus{present}) {
		t.Fatal("present borg should not be drift")
	}
	unchecked := borgRequirement(host, []string{"borg"}, nil, "host unreachable")
	if unchecked.Error != "host unreachable" || borgDrift([]BorgRequirementStatus{unchecked}) {
		t.Fatalf("unreachable host should be an error, not drift: %+v", unchecked)
	}
}

func TestBorgEntryMatchesHost(t *testing.T) {
	monitor := BorgEntry{HostID: "h1"}
	if !borgEntryMatchesHost(monitor, "h1") || borgEntryMatchesHost(monitor, "h2") {
		t.Fatal("monitor host filter failed")
	}
	backup := BorgEntry{Type: "backup", Backup: &BorgBackup{SourceHostID: "h1", DestinationHostID: "h2"}}
	if !borgEntryMatchesHost(backup, "h1") || !borgEntryMatchesHost(backup, "h2") || borgEntryMatchesHost(backup, "h3") {
		t.Fatal("backup host filter failed")
	}
}

func TestSaveBorgBackupEntry(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(st, "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	source, err := st.CreateHost(store.Host{Name: "source", Address: "10.0.0.1", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	destination, err := st.CreateHost(store.Host{Name: "destination", Address: "10.0.0.2", Username: "backup"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := &Context{Store: st, Vault: v}
	if _, err := saveBorgEntry(ctx, map[string]any{
		"type":              "backup",
		"name":              "Home backup",
		"sourceHostId":      source.ID,
		"destinationHostId": destination.ID,
		"sourcePaths":       "/home\n/etc",
		"excludePatterns":   "*.tmp\nsh:/home/*/.cache",
		"repositoryPath":    "/srv/borg/home",
		"schedule":          "0 2 * * *",
		"keepDaily":         float64(7),
		"compact":           true,
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadBorg(st)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Repositories) != 1 {
		t.Fatalf("entries = %+v", cfg.Repositories)
	}
	entry := cfg.Repositories[0]
	if entry.Type != "backup" || entry.Backup == nil {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.ID != "home-backup" || entry.Backup.RepositoryPath != "/srv/borg/home" {
		t.Fatalf("entry = %+v", entry)
	}
	if len(entry.Backup.SourcePaths) != 2 || len(entry.Backup.ExcludePatterns) != 2 || entry.Backup.KeepDaily != 7 || !entry.Backup.Compact {
		t.Fatalf("backup = %+v", entry.Backup)
	}
	if len(entry.Requires) != 1 || entry.Requires[0] != "borg" {
		t.Fatalf("requires = %v", entry.Requires)
	}
	if raw := st.ModuleConfig()["borg"]; !strings.Contains(string(raw), `"requires":["borg"]`) {
		t.Fatalf("config does not persist requires: %s", raw)
	}

	if _, err := saveBorgPassphrase(ctx, map[string]any{"repoId": entry.ID, "passphrase": "secret"}); err != nil {
		t.Fatal(err)
	}
	if !HasBorgPassphrase(st, entry.ID) {
		t.Fatal("passphrase was not stored")
	}
}

func TestDiscoverBorgBackupShape(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(st, "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	source, err := st.CreateHost(store.Host{Name: "source", Address: "10.0.0.1", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	destination, err := st.CreateHost(store.Host{Name: "destination", Address: "10.0.0.2", Username: "backup"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := BorgConfig{Repositories: []BorgEntry{{ID: "home", Name: "Home", Type: "backup", Backup: &BorgBackup{
		SourceHostID: source.ID, DestinationHostID: destination.ID, SourcePaths: []string{"/home"},
		RepositoryPath: "/srv/borg/home", Schedule: "0 2 * * *",
	}}}}
	if err := st.UpdateModuleConfig("borg", func(json.RawMessage) (json.RawMessage, error) {
		return mustMarshalBorg(cfg), nil
	}); err != nil {
		t.Fatal(err)
	}
	result, err := discoverBorg(&Context{Store: st, Vault: v}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	disc, ok := result.(BorgDiscovery)
	if !ok || len(disc.Entries) != 1 {
		t.Fatalf("discovery = %#v", result)
	}
	entry := disc.Entries[0]
	if entry.Type != "backup" || len(entry.Requirements) != 2 {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.NextRun == "" || entry.SourceHostName != "source" || entry.DestinationHostName != "destination" {
		t.Fatalf("entry = %+v", entry)
	}
}

func TestRemapBorgBackupHosts(t *testing.T) {
	cfg := BorgConfig{Repositories: []BorgEntry{
		{ID: "keep", Name: "Keep", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "old", DestinationHostID: "new", SourcePaths: []string{"/"}, RepositoryPath: "/r", Schedule: "0 2 * * *",
		}},
		{ID: "drop", Name: "Drop", Type: "backup", Backup: &BorgBackup{
			SourceHostID: "old", DestinationHostID: "gone", SourcePaths: []string{"/"}, RepositoryPath: "/r", Schedule: "0 2 * * *",
		}},
		{ID: "mon", Name: "Mon", Type: "monitor", HostID: "old", Path: "/r"},
	}}
	raw, err := remapBorgHostIDs(mustMarshalBorg(cfg), map[string]string{"old": "new", "new": "new"})
	if err != nil {
		t.Fatal(err)
	}
	var got BorgConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Repositories) != 2 {
		t.Fatalf("entries = %+v", got.Repositories)
	}
	for _, entry := range got.Repositories {
		if entry.ID == "drop" {
			t.Fatal("entry pointing at a removed host was kept")
		}
		if entry.ID == "keep" && (entry.Backup.SourceHostID != "new" || entry.Backup.DestinationHostID != "new") {
			t.Fatalf("backup hosts = %+v", entry.Backup)
		}
	}
}

func TestBorgBackupEntrySerialization(t *testing.T) {
	cfg := BorgConfig{Repositories: []BorgEntry{{ID: "b", Name: "B", Type: "backup", Backup: &BorgBackup{
		SourceHostID: "h1", DestinationHostID: "h2", SourcePaths: []string{"/a"}, RepositoryPath: "/r", Schedule: "0 2 * * *",
	}}}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"sourceHostId":"h1"`) || !strings.Contains(string(raw), `"schedule":"0 2 * * *"`) {
		t.Fatalf("serialized config = %s", raw)
	}
}
