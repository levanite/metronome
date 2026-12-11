package modules

import (
	"encoding/json"
	"strings"
	"testing"

	"homelab/internal/store"
)

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Home Assistant":    "home-assistant",
		"  my_app  ":        "my-app",
		"":                  "stack",
		"---":               "stack",
		"A/B:C":             "a-b-c",
		"traefik (public)":  "traefik-public",
		"already--dashed":   "already-dashed",
		"UPPER_and lower 9": "upper-and-lower-9",
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMergeEnvFilesLastWins(t *testing.T) {
	content, warnings := mergeEnvFiles([]string{
		"# base\nA=1\nB=2\nexport C=3\n",
		"B=20\nD=4\n",
	})
	want := "# base\nA=1\nexport C=3\nB=20\nD=4\n"
	if content != want {
		t.Fatalf("merged content = %q, want %q", content, want)
	}
	if len(warnings) != 1 || warnings[0] != "B" {
		t.Fatalf("warnings = %v, want [B]", warnings)
	}
}

func TestParseEnvKey(t *testing.T) {
	cases := map[string]string{
		"A=1":          "A",
		" export B=2":  "B",
		"# C=3":        "",
		"":             "",
		"not a pair":   "",
		"1BAD=4":       "",
		"SPACED = ok":  "SPACED",
		"lower_case=1": "lower_case",
	}
	for in, want := range cases {
		if got := parseEnvKey(in); got != want {
			t.Errorf("parseEnvKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidateStacksConfigReferencesAndNames(t *testing.T) {
	hosts := []store.Host{{ID: "h1"}}
	valid := StacksConfig{
		Stacks: map[string]Stack{
			"app": {
				Name: "App",
				EnvFiles: []StackEnv{
					{Name: "app-edge-1.env", Label: "app", Targets: []StackTarget{{Type: "host", ID: "h1"}}},
				},
				Targets: []StackTarget{{Type: "host", ID: "h1"}},
			},
		},
	}
	if err := ValidateStacks(hosts, valid); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	badName := valid
	badName.Stacks = map[string]Stack{
		"app": {Name: "App", EnvFiles: []StackEnv{{Name: "not-a-file"}}},
	}
	if err := ValidateStacks(hosts, badName); err == nil {
		t.Fatal("invalid env file name accepted")
	}

	dupeEnv := valid
	dupeEnv.Stacks = map[string]Stack{
		"app": {
			Name: "App",
			EnvFiles: []StackEnv{
				{Name: "app.env"},
				{Name: "APP.ENV"},
			},
		},
	}
	if err := ValidateStacks(hosts, dupeEnv); err == nil {
		t.Fatal("duplicate env file name accepted")
	}

	badHost := valid
	badHost.Stacks = map[string]Stack{
		"app": {Name: "App", Targets: []StackTarget{{Type: "host", ID: "nope"}}},
	}
	if err := ValidateStacks(hosts, badHost); err == nil {
		t.Fatal("unknown host target accepted")
	}

	dupeName := valid
	dupeName.Stacks = map[string]Stack{
		"a": {Name: "Same Name"},
		"b": {Name: "same name"},
	}
	if err := ValidateStacks(hosts, dupeName); err == nil {
		t.Fatal("duplicate stack name accepted")
	}
}

func TestValidateStackEnvScope(t *testing.T) {
	hosts := []store.Host{
		{ID: "h1", Name: "edge1", GroupName: "edge"},
		{ID: "h2", Name: "edge2", GroupName: "edge"},
		{ID: "h3", Name: "media1", GroupName: "media"},
	}
	config := func(stackTargets, envTargets []StackTarget) StacksConfig {
		return StacksConfig{Stacks: map[string]Stack{
			"app": {
				Name:     "App",
				Targets:  stackTargets,
				EnvFiles: []StackEnv{{Name: "app.env", Targets: envTargets}},
			},
		}}
	}
	host := func(id string) StackTarget { return StackTarget{Type: "host", ID: id} }
	group := func(name string) StackTarget { return StackTarget{Type: "group", Name: name} }

	valid := []struct {
		name  string
		stack []StackTarget
		env   []StackTarget
	}{
		{"same host", []StackTarget{host("h1")}, []StackTarget{host("h1")}},
		{"host inside stack group", []StackTarget{group("edge")}, []StackTarget{host("h2")}},
		{"group inside stack group", []StackTarget{group("edge")}, []StackTarget{group("edge")}},
		{"no env targets applies to every stack host", []StackTarget{host("h1")}, nil},
	}
	for _, tc := range valid {
		if err := ValidateStacks(hosts, config(tc.stack, tc.env)); err != nil {
			t.Errorf("%s: valid config rejected: %v", tc.name, err)
		}
	}

	invalid := []struct {
		name  string
		stack []StackTarget
		env   []StackTarget
	}{
		{"env host outside stack host", []StackTarget{host("h1")}, []StackTarget{host("h2")}},
		{"env group partly outside stack host", []StackTarget{host("h1")}, []StackTarget{group("edge")}},
		{"env host outside stack group", []StackTarget{group("edge")}, []StackTarget{host("h3")}},
	}
	for _, tc := range invalid {
		if err := ValidateStacks(hosts, config(tc.stack, tc.env)); err == nil {
			t.Errorf("%s: out-of-scope env target accepted", tc.name)
		}
	}
}

func TestRemapStacksHostIDs(t *testing.T) {
	raw := json.RawMessage(`{
		"stacks": {
			"app": {
				"name": "App",
				"targets": [
					{"type": "host", "id": "old"},
					{"type": "group", "name": "edge"}
				],
				"envFiles": [{
					"name": "app.env",
					"label": "app",
					"targets": [
						{"type": "host", "id": "old"},
						{"type": "host", "id": "gone"}
					]
				}]
			}
		},
		"hostDirs": {"old": "/data/old", "gone": "/data/gone"},
		"variables": {
			"db-pass": {
				"name": "DB_PASSWORD",
				"targets": [
					{"type": "host", "id": "old"},
					{"type": "host", "id": "gone"}
				]
			}
		}
	}`)
	out, err := remapStacksHostIDs(raw, map[string]string{"old": "new"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg StacksConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	targets := cfg.Stacks["app"].Targets
	if len(targets) != 2 || targets[0].ID != "new" || targets[1].Name != "edge" {
		t.Fatalf("stack targets = %#v", targets)
	}
	envTargets := cfg.Stacks["app"].EnvFiles[0].Targets
	if len(envTargets) != 1 || envTargets[0].ID != "new" {
		t.Fatalf("env targets = %#v", envTargets)
	}
	if cfg.HostDirs["new"] != "/data/old" || len(cfg.HostDirs) != 1 {
		t.Fatalf("host dirs = %#v", cfg.HostDirs)
	}
	varTargets := cfg.Variables["db-pass"].Targets
	if len(varTargets) != 1 || varTargets[0].ID != "new" {
		t.Fatalf("variable targets = %#v", varTargets)
	}
}

func TestEnvFileName(t *testing.T) {
	names := map[string]string{"h1": "edge-1", "h2": "media"}
	lookup := func(id string) string { return names[id] }
	cases := []struct {
		label   string
		targets []StackTarget
		want    string
	}{
		{"app", []StackTarget{{Type: "group", Name: "media"}}, "app-media.env"},
		{"app", []StackTarget{{Type: "host", ID: "h1"}}, "app-edge-1.env"},
		{"app", []StackTarget{{Type: "host", ID: "h1"}, {Type: "group", Name: "media"}}, "app-edge-1-media.env"},
		{"App", []StackTarget{{Type: "group", Name: "Media"}}, "app-media.env"},
		{"app", nil, "app.env"},
	}
	for _, c := range cases {
		if got := EnvFileName(c.label, c.targets, lookup); got != c.want {
			t.Errorf("EnvFileName(%q, %#v) = %q, want %q", c.label, c.targets, got, c.want)
		}
	}
}

func TestRemoteDirResolution(t *testing.T) {
	cfg := StacksConfig{}
	if got := cfg.RemoteDirFor("h1"); got != defaultStacksDir {
		t.Fatalf("default dir = %q", got)
	}
	cfg.RemoteDir = "/srv/stacks"
	if got := cfg.RemoteDirFor("h1"); got != "/srv/stacks" {
		t.Fatalf("module dir = %q", got)
	}
	cfg.HostDirs = map[string]string{"h1": "/data/h1", "h2": " "}
	if got := cfg.RemoteDirFor("h1"); got != "/data/h1" {
		t.Fatalf("host override = %q", got)
	}
	if got := cfg.RemoteDirFor("h2"); got != "/srv/stacks" {
		t.Fatalf("blank override should fall back: %q", got)
	}
}

func TestValidateRemoteDir(t *testing.T) {
	hosts := []store.Host{{ID: "h1"}}
	valid := StacksConfig{
		RemoteDir: "/srv/homelab/stacks",
		HostDirs:  map[string]string{"h1": "/data/stacks"},
		Stacks:    map[string]Stack{},
		Variables: map[string]StackVariable{},
	}
	if err := ValidateStacks(hosts, valid); err != nil {
		t.Fatalf("valid dirs rejected: %v", err)
	}
	for name, cfg := range map[string]StacksConfig{
		"relative": {RemoteDir: "srv/stacks"},
		"trailing": {RemoteDir: "/srv/stacks/"},
		"dotdot":   {RemoteDir: "/srv/../etc"},
		"root":     {RemoteDir: "/"},
		"unknown":  {HostDirs: map[string]string{"nope": "/data"}},
	} {
		cfg.Stacks, cfg.Variables = map[string]Stack{}, map[string]StackVariable{}
		if err := ValidateStacks(hosts, cfg); err == nil {
			t.Errorf("%s remote dir accepted", name)
		}
	}
}

func TestStackScriptsQuoteContent(t *testing.T) {
	script := stackDeployScript("/srv/stacks", "app", "app", "services:\n  web:\n    image: nginx\n", "SECRET=value\n")
	for _, want := range []string{"@@OK", "docker compose", "docker-compose", "podman compose", "podman-compose", "compose.yaml", ".env", "base64 -d", "/srv/stacks/app"} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy script missing %q", want)
		}
	}
	if strings.Contains(script, "SECRET=value") {
		t.Error("deploy script contains plaintext env content")
	}
	down := stackDownScript("/srv/stacks", "app", "app")
	for _, want := range []string{"@@OK", "podman compose", "podman-compose", "down --remove-orphans", "/srv/stacks/app"} {
		if !strings.Contains(down, want) {
			t.Errorf("down script missing %q", want)
		}
	}
}

func TestValidStackSecretName(t *testing.T) {
	if !ValidStackSecretName("stack-var/db-pass") {
		t.Fatal("valid name rejected")
	}
	for _, bad := range []string{"app-env", "stack-var/", "stack-var/Bad", "stack-env/app-env", "other/app"} {
		if ValidStackSecretName(bad) {
			t.Errorf("invalid name %q accepted", bad)
		}
	}
}

func TestResolveStackPlaceholders(t *testing.T) {
	vars := map[string]string{"DB_PASSWORD": "p@ss word", "USER": "app", "DOLLAR": "pa$$word"}
	compose := "environment:\n  PGPASSWORD: ${DB_PASSWORD}\n  PRICE: ${DOLLAR}\n  UNKNOWN: ${NOPE}\n"
	got := resolveComposePlaceholders(compose, vars)
	if !strings.Contains(got, "PGPASSWORD: p@ss word") {
		t.Fatalf("compose placeholder not resolved: %q", got)
	}
	if !strings.Contains(got, "PRICE: pa$$$$word") {
		t.Fatalf("compose dollar not escaped for interpolation: %q", got)
	}
	if !strings.Contains(got, "${NOPE}") {
		t.Fatalf("unknown placeholder should be left alone: %q", got)
	}

	env := "DB_PASSWORD=${DB_PASSWORD}\nUSER=${USER}\nURL=postgres://${USER}:${DB_PASSWORD}@db\n"
	gotEnv := resolveStackEnvContent(env, vars)
	if !strings.Contains(gotEnv, "DB_PASSWORD='p@ss word'") {
		t.Fatalf("whole-value secret should be quoted: %q", gotEnv)
	}
	if !strings.Contains(gotEnv, "USER=app") {
		t.Fatalf("safe value should not be quoted: %q", gotEnv)
	}
	if !strings.Contains(gotEnv, "URL=postgres://app:p@ss word@db") {
		t.Fatalf("embedded placeholder not resolved: %q", gotEnv)
	}
}

func TestValidateStacksVariables(t *testing.T) {
	hosts := []store.Host{
		{ID: "h1", Name: "edge-1", GroupName: "edge"},
		{ID: "h2", Name: "edge-2", GroupName: "edge"},
	}
	valid := StacksConfig{
		Stacks: map[string]Stack{
			"app":   {Name: "App", Targets: []StackTarget{{Type: "host", ID: "h1"}}},
			"other": {Name: "Other", Targets: []StackTarget{{Type: "host", ID: "h2"}}},
		},
		Variables: map[string]StackVariable{
			"db-pass": {Name: "DB_PASSWORD", Description: "Postgres password", Targets: []StackTarget{{Type: "host", ID: "h1"}}, Stacks: []string{"app"}},
		},
	}
	if err := ValidateStacks(hosts, valid); err != nil {
		t.Fatalf("valid variables rejected: %v", err)
	}
	badName := valid
	badName.Variables = map[string]StackVariable{"db-pass": {Name: "not valid", Targets: []StackTarget{{Type: "host", ID: "h1"}}}}
	if err := ValidateStacks(hosts, badName); err == nil {
		t.Fatal("invalid variable name accepted")
	}
	duplicate := valid
	duplicate.Variables = map[string]StackVariable{
		"a": {Name: "DB_PASSWORD", Targets: []StackTarget{{Type: "host", ID: "h1"}}},
		"b": {Name: "DB_PASSWORD", Targets: []StackTarget{{Type: "host", ID: "h1"}}},
	}
	if err := ValidateStacks(hosts, duplicate); err == nil {
		t.Fatal("duplicate variable name accepted")
	}
	global := valid
	global.Variables = map[string]StackVariable{"db-pass": {Name: "DB_PASSWORD"}}
	if err := ValidateStacks(hosts, global); err != nil {
		t.Fatalf("variable with no targets should apply to all hosts: %v", err)
	}
	badTarget := valid
	badTarget.Variables = map[string]StackVariable{"db-pass": {Name: "DB_PASSWORD", Targets: []StackTarget{{Type: "host", ID: "nope"}}}}
	if err := ValidateStacks(hosts, badTarget); err == nil {
		t.Fatal("variable with unknown host accepted")
	}
	emptyGroup := valid
	emptyGroup.Variables = map[string]StackVariable{"db-pass": {Name: "DB_PASSWORD", Targets: []StackTarget{{Type: "group", Name: "media"}}}}
	if err := ValidateStacks(hosts, emptyGroup); err == nil {
		t.Fatal("variable targeting no hosts accepted")
	}
	badStack := valid
	badStack.Variables = map[string]StackVariable{"db-pass": {Name: "DB_PASSWORD", Targets: []StackTarget{{Type: "host", ID: "h1"}}, Stacks: []string{"nope"}}}
	if err := ValidateStacks(hosts, badStack); err == nil {
		t.Fatal("variable with unknown stack accepted")
	}
	notApplicable := valid
	notApplicable.Variables = map[string]StackVariable{"db-pass": {Name: "DB_PASSWORD", Targets: []StackTarget{{Type: "host", ID: "h1"}}, Stacks: []string{"other"}}}
	if err := ValidateStacks(hosts, notApplicable); err == nil {
		t.Fatal("variable with a stack outside the host scope accepted")
	}
}

func TestStackVariablesForHost(t *testing.T) {
	vars := []ScopedStackVariable{
		{Name: "A", Value: "1", Hosts: map[string]bool{"h1": true}, Stacks: map[string]bool{"app": true}},
		{Name: "B", Value: "2", Hosts: map[string]bool{"h1": true}},
		{Name: "C", Value: "3", Hosts: map[string]bool{"h2": true}},
	}
	got := StackVariablesForHost(vars, "h1", "app")
	if len(got) != 2 || got["A"] != "1" || got["B"] != "2" {
		t.Fatalf("h1/app vars = %#v", got)
	}
	got = StackVariablesForHost(vars, "h1", "other")
	if len(got) != 1 || got["B"] != "2" {
		t.Fatalf("h1/other vars = %#v", got)
	}
	got = StackVariablesForHost(vars, "h2", "app")
	if len(got) != 1 || got["C"] != "3" {
		t.Fatalf("h2/app vars = %#v", got)
	}
	if got := StackVariablesForHost(vars, "h3", "app"); len(got) != 0 {
		t.Fatalf("h3 vars = %#v", got)
	}
}
