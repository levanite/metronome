package modules

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseMdstat(t *testing.T) {
	raw := `Personalities : [raid1] [raid5] 
md0 : active raid1 sdb1[1] sda1[0]
      976630464 blocks super 1.2 [2/2] [UU]
      
md1 : active raid5 sdc1[2] sdd1[3] sde1[1]
      2929893888 blocks super 1.2 level 5, 512k chunk, algorithm 2 [3/2] [UU_]
`
	arrs := parseMdstat(raw)
	if len(arrs) != 2 {
		t.Fatalf("arrays = %d", len(arrs))
	}
	a := arrs[0]
	if a.Name != "md0" || a.Level != "raid1" || a.State != "clean" || a.DisksTotal != 2 || a.DisksActive != 2 {
		t.Fatalf("md0 = %+v", a)
	}
	if a.SizeBytes != 976630464*1024 {
		t.Fatalf("md0 size = %d", a.SizeBytes)
	}
	if len(a.Members) != 2 || a.Members[0] != "sdb1" || a.Members[1] != "sda1" {
		t.Fatalf("md0 members = %v", a.Members)
	}
	if arrs[1].State != "degraded" {
		t.Fatalf("md1 state = %q, want degraded", arrs[1].State)
	}
}

func TestParseSmartATA(t *testing.T) {
	raw := `=== START OF READ SMART DATA SECTION ===
SMART overall-health self-assessment test result: PASSED
ID# ATTRIBUTE_NAME          FLAG     VALUE WORST THRESH TYPE      UPDATED  WHEN_FAILED RAW_VALUE
  5 Reallocated_Sector_Ct   0x0033   100   100   010    Pre-fail  Always       -       2
  9 Power_On_Hours          0x0032   090   090   000    Old_age   Always       -       12345
194 Temperature_Celsius     0x0022   120   097   000    Old_age   Always       -       35 (Min/Max 18/45)
197 Current_Pending_Sector  0x0012   100   100   000    Old_age   Always       -       0
198 Offline_Uncorrectable   0x0010   100   100   000    Old_age   Offline      -       0
199 UDMA_CRC_Error_Count    0x003e   200   200   000    Old_age   Always       -       1
SMART Error Log Version: 1
No Errors Logged

SMART Self-test log structure revision number 1
Num  Test_Description    Status                  Remaining  LifeTime(hours)  LBA_of_first_error
# 1  Extended offline    Completed without error       00%      12000         -
`
	sm := parseSmart(raw)
	if !sm.Available || sm.Health != "PASSED" {
		t.Fatalf("smart = %+v", sm)
	}
	if sm.Reallocated == nil || *sm.Reallocated != 2 {
		t.Fatalf("reallocated = %v", sm.Reallocated)
	}
	if sm.PowerOnHours == nil || *sm.PowerOnHours != 12345 {
		t.Fatalf("power on hours = %v", sm.PowerOnHours)
	}
	if sm.TemperatureC == nil || *sm.TemperatureC != 35 {
		t.Fatalf("temperature = %v", sm.TemperatureC)
	}
	if sm.CRCCount == nil || *sm.CRCCount != 1 {
		t.Fatalf("crc = %v", sm.CRCCount)
	}
	if sm.ErrorLogCount == nil || *sm.ErrorLogCount != 0 {
		t.Fatalf("error log = %v", sm.ErrorLogCount)
	}
	if sm.SelfTest != "Completed without error" || sm.SelfTestHours == nil || *sm.SelfTestHours != 12000 {
		t.Fatalf("selftest = %q %v", sm.SelfTest, sm.SelfTestHours)
	}
}

func TestParseSmartNVMe(t *testing.T) {
	raw := `SMART overall-health self-assessment test result: PASSED
Temperature:                        38 Celsius
Available Spare:                    100%
Percentage Used:                    3%
Power On Hours:                     1,234
Media and Data Integrity Errors:    0
Error Information Log Entries:      12
Self-test Log (NVMe Log 0x06)
1    Short               Completed without error 1234
`
	sm := parseSmart(raw)
	if sm.Health != "PASSED" {
		t.Fatalf("health = %q", sm.Health)
	}
	if sm.TemperatureC == nil || *sm.TemperatureC != 38 {
		t.Fatalf("temperature = %v", sm.TemperatureC)
	}
	if sm.PowerOnHours == nil || *sm.PowerOnHours != 1234 {
		t.Fatalf("hours = %v", sm.PowerOnHours)
	}
	if sm.MediaErrors == nil || *sm.MediaErrors != 0 {
		t.Fatalf("media errors = %v", sm.MediaErrors)
	}
	if sm.ErrorLogCount == nil || *sm.ErrorLogCount != 12 {
		t.Fatalf("error log = %v", sm.ErrorLogCount)
	}
	if sm.SelfTest != "Completed without error" {
		t.Fatalf("selftest = %q", sm.SelfTest)
	}
}

func TestParseSmartNeverKeepsIdentity(t *testing.T) {
	raw := `Device Model:     WDC TEST
Serial Number:    SN_SECRET_VALUE
LU WWN Device Id: 5 abc def
SMART overall-health self-assessment test result: PASSED
`
	body, err := json.Marshal(parseSmart(raw))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "SN_SECRET_VALUE") || strings.Contains(string(body), "5 abc def") {
		t.Fatalf("identity leaked: %s", body)
	}
}

func TestParseProcMountsFiltersPseudo(t *testing.T) {
	raw := `/dev/sda1 / ext4 rw,relatime 0 0
proc /proc proc rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/mapper/vg-data /data ext4 rw 0 0
//nas/share /mnt/nas cifs rw 0 0
`
	mounts := parseProcMounts(raw)
	if len(mounts) != 2 {
		t.Fatalf("mounts = %v", mounts)
	}
	if mounts[0].Mount != "/" || mounts[0].FSType != "ext4" {
		t.Fatalf("first mount = %+v", mounts[0])
	}
	if mounts[1].Mount != "/data" || mounts[1].Device != "/dev/mapper/vg-data" {
		t.Fatalf("second mount = %+v", mounts[1])
	}
}

func TestParseLSBLKAndBuildGroups(t *testing.T) {
	raw := `{"blockdevices":[
  {"name":"sda","type":"disk","size":1000,"rota":true,"model":"Disk A","fstype":null,"mountpoint":null,"pkname":null,
   "children":[{"name":"sda1","type":"part","size":999,"rota":true,"model":null,"fstype":"linux_raid_member","mountpoint":null,"pkname":"sda"}]},
  {"name":"sdb","type":"disk","size":1000,"rota":true,"model":"Disk B","fstype":null,"mountpoint":null,"pkname":null,
   "children":[{"name":"sdb1","type":"part","size":999,"rota":true,"model":null,"fstype":"linux_raid_member","mountpoint":null,"pkname":"sdb"}]},
  {"name":"md0","type":"raid1","size":999,"rota":true,"model":null,"fstype":null,"mountpoint":null,"pkname":null,
   "children":[{"name":"md0p1","type":"part","size":999,"rota":true,"model":null,"fstype":"ext4","mountpoint":"/","pkname":"md0"}]},
  {"name":"sdc","type":"disk","size":2000,"rota":false,"model":"Disk C","fstype":null,"mountpoint":null,"pkname":null,
   "children":[{"name":"sdc1","type":"part","size":2000,"rota":false,"model":null,"fstype":"ext4","mountpoint":"/data","pkname":"sdc"}]}
]}`
	blocks := parseLSBLK(raw)
	if len(blocks) != 8 {
		t.Fatalf("blocks = %d", len(blocks))
	}
	if blocks["sdc"].Rotational {
		t.Fatal("sdc should be non-rotational")
	}

	fs := []FilesystemInfo{
		{Device: "/dev/md0", Mount: "/", FSType: "ext4", TotalBytes: 999, UsedBytes: 400, UsePercent: 40},
		{Device: "/dev/sdc1", Mount: "/data", FSType: "ext4", TotalBytes: 2000, UsedBytes: 200, UsePercent: 10},
	}
	smart := map[string]SmartInfo{
		"sda": {Available: true, Health: "PASSED"},
		"sdb": {Available: true, Health: "PASSED"},
		"sdc": {Available: true, Health: "PASSED"},
	}
	mds := []mdArray{{
		Name: "md0", Level: "raid1", State: "clean", Active: true,
		Members: []string{"sda1", "sdb1"}, SizeBytes: 999, DisksTotal: 2, DisksActive: 2,
	}}

	groups := buildGroups(blocks, fs, mds, nil, nil, nil, smart)
	sortGroups(groups)

	if len(groups) != 2 {
		t.Fatalf("groups = %d: %+v", len(groups), groups)
	}
	raid := groups[0]
	if raid.Kind != "raid" || raid.Name != "md0" {
		t.Fatalf("first group = %+v", raid)
	}
	if len(raid.Disks) != 2 || raid.Disks[0].Name != "sda" || raid.Disks[1].Name != "sdb" {
		t.Fatalf("raid disks = %+v", raid.Disks)
	}
	if len(raid.Filesystems) != 1 || raid.Filesystems[0].Mount != "/" {
		t.Fatalf("raid fs = %+v", raid.Filesystems)
	}
	if raid.Health != "ok" {
		t.Fatalf("raid health = %q", raid.Health)
	}

	disk := groups[1]
	if disk.Kind != "disk" || disk.Name != "sdc" {
		t.Fatalf("second group = %+v", disk)
	}
	if len(disk.Filesystems) != 1 || disk.Filesystems[0].Mount != "/data" {
		t.Fatalf("disk fs = %+v", disk.Filesystems)
	}
}

func TestGroupWarnings(t *testing.T) {
	realloc := uint64(3)
	g := RaidGroup{
		Kind:        "disk",
		Name:        "sda",
		Disks:       []DiskInfo{{Name: "sda", Smart: SmartInfo{Available: true, Health: "PASSED", Reallocated: &realloc}}},
		Filesystems: []FilesystemInfo{{Mount: "/", UsePercent: 95}},
	}
	w := groupWarnings(g)
	if len(w) != 2 {
		t.Fatalf("warnings = %v", w)
	}
	joined := strings.Join(w, "|")
	if !strings.Contains(joined, "reallocated") || !strings.Contains(joined, "95%") {
		t.Fatalf("warnings = %v", w)
	}
	if h := groupHealth(g); h != "degraded" {
		t.Fatalf("health = %q, want degraded", h)
	}
}

func TestIsVirtualDevice(t *testing.T) {
	for _, name := range []string{"zram0", "ram0", "loop0", "nbd0", "rbd0", "sr0", "fd0"} {
		if !isVirtualDevice(name) {
			t.Fatalf("%s should be virtual", name)
		}
	}
	for _, name := range []string{"sda", "nvme0n1", "vda", "md0", "dm-0", "mmcblk0"} {
		if isVirtualDevice(name) {
			t.Fatalf("%s should not be virtual", name)
		}
	}
}

func TestBuildGroupsSkipsVirtualDisks(t *testing.T) {
	blocks := map[string]blockNode{
		"sda":   {Name: "sda", Type: "disk", Size: 1000},
		"zram0": {Name: "zram0", Type: "disk", Size: 8000},
		"loop0": {Name: "loop0", Type: "loop", Size: 10},
	}
	groups := buildGroups(blocks, nil, nil, nil, nil, nil, nil)
	if len(groups) != 1 || groups[0].Name != "sda" {
		t.Fatalf("groups = %+v", groups)
	}
}

func TestBuildGroupsSkipsEmptySlots(t *testing.T) {
	blocks := map[string]blockNode{
		"sda": {Name: "sda", Type: "disk", Size: 1000},
		"sdh": {Name: "sdh", Type: "disk", Size: 0, Model: "MS/MS-Pro"},
	}
	groups := buildGroups(blocks, nil, nil, nil, nil, nil, nil)
	if len(groups) != 1 || groups[0].Name != "sda" {
		t.Fatalf("groups = %+v", groups)
	}
}

func TestBuildFilesystemsSkipsVirtualDevices(t *testing.T) {
	mounts := []mountEntry{
		{Device: "/dev/sda1", Mount: "/", FSType: "ext4"},
		{Device: "/dev/zram0", Mount: "/mnt/ram", FSType: "ext4"},
	}
	df := map[string]dfUsage{
		"/":        {Total: 100, Used: 10},
		"/mnt/ram": {Total: 50, Used: 5},
	}
	fs := buildFilesystems(mounts, df, nil, nil)
	if len(fs) != 1 || fs[0].Mount != "/" {
		t.Fatalf("filesystems = %+v", fs)
	}
}
