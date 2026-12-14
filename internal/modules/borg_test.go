package modules

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"metronome/internal/store"
)

func TestParseBorgScan(t *testing.T) {
	raw := `@@TOOLS
borg=1
ssh=1
@@VERSION
borg 1.4.0
@@INFO
@@INFOOK
{"repository":{"last_modified":"2024-06-02T03:30:00.000000"},"cache":{"stats":{"total_size":1000,"total_csize":400,"unique_size":800,"unique_csize":300,"total_chunks":10,"total_unique_chunks":8}},"encryption":{"mode":"repokey"},"archives":[{"name":"home-2024-06-02","start":"2024-06-02T03:00:00.000000","time":"2024-06-02T03:30:00.000000"}]}
@@ENDINFO
@@COUNT
12
@@DF
1000000 400000 600000
@@END
`
	now := time.Date(2024, 6, 3, 0, 0, 0, 0, time.UTC)
	repo := BorgEntry{ID: "nas", Name: "NAS", HostID: "h1", Path: "/srv/borg"}
	res := parseBorgScan(raw, repo, 0, true, now)
	if !res.OK || res.Error != "" {
		t.Fatalf("scan = %+v", res)
	}
	if res.BorgVersion != "borg 1.4.0" || res.Encryption != "repokey" {
		t.Fatalf("version/encryption = %q/%q", res.BorgVersion, res.Encryption)
	}
	if !res.Tools["borg"] || !res.Tools["ssh"] {
		t.Fatalf("tools = %v", res.Tools)
	}
	if res.ArchiveCount != 12 || res.LastArchive != "home-2024-06-02" {
		t.Fatalf("count/last = %d/%q", res.ArchiveCount, res.LastArchive)
	}
	if res.LastBackup != "2024-06-02T03:30:00Z" {
		t.Fatalf("last backup = %q", res.LastBackup)
	}
	if res.AgeHours == nil || !about(*res.AgeHours, 20.5) {
		t.Fatalf("age = %v", res.AgeHours)
	}
	if res.OriginalBytes != 1000 || res.CompressedBytes != 400 || res.StoredBytes != 300 {
		t.Fatalf("sizes = %d/%d/%d", res.OriginalBytes, res.CompressedBytes, res.StoredBytes)
	}
	if res.TotalChunks != 10 || res.UniqueChunks != 8 {
		t.Fatalf("chunks = %d/%d", res.TotalChunks, res.UniqueChunks)
	}
	if res.DiskTotalBytes == nil || *res.DiskTotalBytes != 1000000*1024 {
		t.Fatalf("disk total = %v", res.DiskTotalBytes)
	}
	if res.DiskUsedBytes == nil || *res.DiskUsedBytes != 400000*1024 {
		t.Fatalf("disk used = %v", res.DiskUsedBytes)
	}
	if res.DiskAvailBytes == nil || *res.DiskAvailBytes != 600000*1024 {
		t.Fatalf("disk avail = %v", res.DiskAvailBytes)
	}
	if !res.Local {
		t.Fatal("local path not detected")
	}
	if res.Stale || len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings = %v stale=%v", res.Warnings, res.Stale)
	}
}

func TestParseBorgScanStale(t *testing.T) {
	raw := `@@INFOOK
{"archives":[{"name":"a","time":"2024-06-02T00:00:00.000000"}],"repository":{"stats":{}}}
@@COUNT
1
@@END
`
	now := time.Date(2024, 6, 4, 0, 0, 0, 0, time.UTC)
	res := parseBorgScan(raw, BorgEntry{ID: "r", StaleHours: 24}, 0, false, now)
	if !res.OK || !res.Stale {
		t.Fatalf("expected stale status: %+v", res)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "threshold 24 h") {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

func TestParseBorgScanFailures(t *testing.T) {
	noborg := parseBorgScan("@@NOBORG\n", BorgEntry{ID: "r"}, 0, false, time.Now())
	if noborg.OK || !strings.Contains(noborg.Error, "not installed") {
		t.Fatalf("noborg = %+v", noborg)
	}
	noborgTools := parseBorgScan("@@TOOLS\nborg=0\nssh=1\n@@NOBORG\n", BorgEntry{ID: "r"}, 0, false, time.Now())
	if noborgTools.Tools["borg"] || !noborgTools.Tools["ssh"] {
		t.Fatalf("noborg tools = %v", noborgTools.Tools)
	}

	locked := `@@INFOFAIL
Passphrase supplied in BORG_PASSPHRASE is incorrect
@@END
`
	res := parseBorgScan(locked, BorgEntry{ID: "r"}, 0, false, time.Now())
	if res.OK || !strings.Contains(strings.ToLower(res.Error), "passphrase") {
		t.Fatalf("failure = %+v", res)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "encrypted") {
		t.Fatalf("warnings = %v", res.Warnings)
	}

	empty := parseBorgScan("@@INFOOK\nnot json\n@@COUNT\n0\n@@END\n", BorgEntry{ID: "r"}, 0, false, time.Now())
	if empty.OK || !strings.Contains(empty.Error, "cannot parse") {
		t.Fatalf("bad json = %+v", empty)
	}

	noarch := `@@INFOOK
{"repository":{"stats":{}}}
@@COUNT
0
@@END
`
	res = parseBorgScan(noarch, BorgEntry{ID: "r"}, 0, false, time.Now())
	if !res.OK || res.ArchiveCount != 0 {
		t.Fatalf("empty repo = %+v", res)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "no archives") {
		t.Fatalf("empty repo warnings = %v", res.Warnings)
	}
}

func TestParseBorgTime(t *testing.T) {
	cases := []string{
		"2024-01-02T03:04:05.123456",
		"2024-01-02T03:04:05",
		"2024-01-02T03:04:05Z",
		"2024-01-02T03:04:05+02:00",
	}
	for _, value := range cases {
		if _, ok := parseBorgTime(value); !ok {
			t.Fatalf("did not parse %q", value)
		}
	}
	if _, ok := parseBorgTime("not a time"); ok {
		t.Fatal("parsed a bad time")
	}
}

func TestValidateBorgConfig(t *testing.T) {
	hosts := []store.Host{{ID: "h1"}}
	good := BorgConfig{
		StaleHours: 48,
		Repositories: []BorgEntry{
			{ID: "nas", Name: "NAS", HostID: "h1", Path: "/srv/borg", StaleHours: 24},
		},
	}
	if err := validateBorgConfig(hosts, mustMarshalBorg(good)); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	badHost := good
	badHost.Repositories = []BorgEntry{{ID: "nas", Name: "NAS", HostID: "nope", Path: "/srv/borg"}}
	if err := validateBorgConfig(hosts, mustMarshalBorg(badHost)); err == nil {
		t.Fatal("unknown host accepted")
	}

	dup := good
	dup.Repositories = []BorgEntry{
		{ID: "nas", Name: "A", HostID: "h1", Path: "/a"},
		{ID: "nas", Name: "B", HostID: "h1", Path: "/b"},
	}
	if err := validateBorgConfig(hosts, mustMarshalBorg(dup)); err == nil {
		t.Fatal("duplicate id accepted")
	}

	badPath := good
	badPath.Repositories = []BorgEntry{{ID: "nas", Name: "NAS", HostID: "h1", Path: "-rf"}}
	if err := validateBorgConfig(hosts, mustMarshalBorg(badPath)); err == nil {
		t.Fatal("leading dash path accepted")
	}
}

func TestRemapBorgHostIDs(t *testing.T) {
	cfg := BorgConfig{Repositories: []BorgEntry{
		{ID: "a", Name: "A", HostID: "old", Path: "/a"},
		{ID: "b", Name: "B", HostID: "gone", Path: "/b"},
	}}
	raw, err := remapBorgHostIDs(mustMarshalBorg(cfg), map[string]string{"old": "new"})
	if err != nil {
		t.Fatal(err)
	}
	var got BorgConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Repositories) != 1 || got.Repositories[0].HostID != "new" || got.Repositories[0].ID != "a" {
		t.Fatalf("remapped = %+v", got.Repositories)
	}
}

func TestSlugifyBorgName(t *testing.T) {
	cases := map[string]string{
		"Nightly NAS":        "nightly-nas",
		"  Home / Backups  ": "home-backups",
		"---":                "repository",
		"ÄÖÜ":                "repository",
	}
	for in, want := range cases {
		if got := slugifyBorgName(in); got != want {
			t.Fatalf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseBorgInfoStatsFallback(t *testing.T) {
	doc, err := parseBorgInfo(`{"repository":{"stats":{"total_size":10,"unique_csize":4}}}`)
	if err != nil {
		t.Fatal(err)
	}
	stats := doc.stats()
	if stats.TotalSize != 10 || stats.UniqueCSize != 4 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestBorgScanScriptIsolatesCache(t *testing.T) {
	script := borgScanScript("/srv/borg")
	for _, want := range []string{"read -r BORG_PASSPHRASE", "BORG_CACHE_DIR", "BORG_LOCK_WAIT", "df -Pk", "@@TOOLS"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "BORG_PASSPHRASE='") {
		t.Fatal("script embeds a passphrase literal")
	}
	if remote := borgScanScript("user@host:/repo"); strings.Contains(remote, "df -Pk") {
		t.Fatal("remote repository should not be measured with df")
	}
}

func TestBorgPathIsLocal(t *testing.T) {
	for _, path := range []string{"/srv/borg", "./repo", "/mnt/repo:backup"} {
		if !borgPathIsLocal(path) {
			t.Fatalf("%q should be local", path)
		}
	}
	for _, path := range []string{"user@host:/repo", "host:repo", "ssh://user@host/./repo"} {
		if borgPathIsLocal(path) {
			t.Fatalf("%q should be remote", path)
		}
	}
}

func TestValidBorgSecretKey(t *testing.T) {
	if !ValidBorgSecretKey("borg-repo-passphrase/nas") {
		t.Fatal("valid key rejected")
	}
	for _, bad := range []string{"borg-repo-passphrase/", "borg-repo-passphrase/NAS", "stack-env-secret/0123456789abcdef", "borg-repo-passphrase/a b"} {
		if ValidBorgSecretKey(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func about(value, want float64) bool {
	diff := value - want
	return diff < 0.01 && diff > -0.01
}
