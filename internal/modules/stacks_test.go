package modules

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"metronome/internal/store"
	"metronome/internal/vault"
)

func TestDeploymentStopSetsStoppedBit(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(st, "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.CreateHost(store.Host{Name: "edge", Address: "127.0.0.1", Port: 1, Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	err = SaveStacksWithFiles(st, func(cfg *StacksConfig) error {
		*cfg = StacksConfig{
			Templates: map[string]Template{"app": {Name: "App"}},
			Deployments: map[string]Deployment{"app": {
				Name:     "App",
				Template: "app",
				Targets:  []StackTarget{{Type: "host", ID: host.ID}},
			}},
		}
		return nil
	}, map[string]string{StackComposePath("app"): "services:\n  web:\n    image: nginx\n"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &Context{Store: st, Vault: v}

	if _, err := downStack(ctx, map[string]any{"deploymentId": "app"}); err != nil {
		t.Fatalf("down: %v", err)
	}
	cfg, err := LoadStacks(st)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Deployments["app"].Stopped {
		t.Fatal("stop action did not set the stopped bit")
	}

	if _, err := deployStack(ctx, map[string]any{"deploymentId": "app"}); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	cfg, err = LoadStacks(st)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Deployments["app"].Stopped {
		t.Fatal("deploy action did not clear the stopped bit")
	}
}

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

func TestComposeUpArgs(t *testing.T) {
	if got := strings.Join(composeUpArgs(Deployment{}, false), " "); got != "up -d --remove-orphans" {
		t.Fatalf("default args = %q", got)
	}
	if got := strings.Join(composeUpArgs(Deployment{PullAlways: true}, false), " "); got != "up -d --remove-orphans --pull always" {
		t.Fatalf("pull args = %q", got)
	}
	if got := strings.Join(composeUpArgs(Deployment{PullAlways: true}, true), " "); got != "up -d --remove-orphans" {
		t.Fatalf("pre-pulled args = %q", got)
	}
}

func TestSplitImageRef(t *testing.T) {
	cases := []struct {
		ref, from, tag string
	}{
		{"nginx", "nginx", ""},
		{"nginx:latest", "nginx", "latest"},
		{"ghcr.io/org/app:1.2", "ghcr.io/org/app", "1.2"},
		{"registry:5000/org/app", "registry:5000/org/app", ""},
		{"registry:5000/org/app:v1", "registry:5000/org/app", "v1"},
		{"app@sha256:abc", "app", "sha256:abc"},
	}
	for _, tc := range cases {
		from, tag := splitImageRef(tc.ref)
		if from != tc.from || tag != tc.tag {
			t.Errorf("splitImageRef(%q) = %q, %q; want %q, %q", tc.ref, from, tag, tc.from, tc.tag)
		}
	}
}

func TestParseComposeImages(t *testing.T) {
	data := []byte(`{"services":{
		"web":{"image":"nginx:latest"},
		"db":{"image":"postgres:16"},
		"misc":{"image":"nginx:latest"},
		"builder":{"build":{"context":"."}}
	}}`)
	images, err := parseComposeImages(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(images, ","); got != "postgres:16,nginx:latest" {
		t.Fatalf("images = %q", got)
	}
}

func TestParseDaemonContainersComposeLabels(t *testing.T) {
	data := []byte(`[
		{"Id":"abc","Names":["/web-1"],"Image":"nginx","State":"running","Status":"Up 2m","Labels":{"com.docker.compose.project":"app","com.docker.compose.service":"web"}},
		{"Id":"def","Names":["/scratch"],"Image":"alpine","State":"exited","Labels":{}}
	]`)
	containers, err := parseDaemonContainers(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(containers) != 2 {
		t.Fatalf("containers = %#v", containers)
	}
	if containers[0].Name != "scratch" || containers[0].Project != "" {
		t.Fatalf("sorted first = %#v", containers[0])
	}
	if containers[1].Name != "web-1" || containers[1].Project != "app" || containers[1].Service != "web" {
		t.Fatalf("compose container = %#v", containers[1])
	}
}

func TestParseDaemonImages(t *testing.T) {
	data := []byte(`[
		{"Id":"sha256:bb","RepoTags":["nginx:latest"],"Size":100,"Created":20},
		{"Id":"sha256:aa","RepoTags":["<none>:<none>"],"Size":50}
	]`)
	images, err := parseDaemonImages(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 {
		t.Fatalf("images = %#v", images)
	}
	if images[0].RepoTags[0] != "nginx:latest" || images[0].Size != 100 {
		t.Fatalf("tagged image first = %#v", images[0])
	}
	if images[1].ID != "sha256:aa" || len(images[1].RepoTags) != 0 {
		t.Fatalf("untagged image = %#v", images[1])
	}
}

func TestPullProgressSummary(t *testing.T) {
	p := newPullProgress()
	p.update(imagePullEvent{Status: "Downloading", ID: "layer1", ProgressDetail: struct {
		Current int64 `json:"current"`
		Total   int64 `json:"total"`
	}{Current: 5 << 20, Total: 10 << 20}})
	got := p.summary()
	if !strings.Contains(got, "Downloading") || !strings.Contains(got, "5.0 MiB / 10 MiB") {
		t.Fatalf("summary = %q", got)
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
		Templates: map[string]Template{
			"app": {Name: "App"},
		},
		EnvFiles: map[string]EnvFile{
			"app.env": {Name: "app.env"},
		},
		Deployments: map[string]Deployment{
			"app": {
				Name:     "App",
				Template: "app",
				EnvFiles: []string{"app.env"},
				Targets:  []StackTarget{{Type: "host", ID: "h1"}},
			},
		},
	}
	if err := ValidateStacks(hosts, valid); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	badName := valid
	badName.EnvFiles = map[string]EnvFile{"not-a-file": {Name: "not-a-file"}}
	badName.Deployments = map[string]Deployment{"app": {Name: "App", Template: "app"}}
	if err := ValidateStacks(hosts, badName); err == nil {
		t.Fatal("invalid env file name accepted")
	}

	dupeEnv := valid
	dupeEnv.EnvFiles = map[string]EnvFile{"app.env": {Name: "app.env"}, "APP.ENV": {Name: "APP.ENV"}}
	if err := ValidateStacks(hosts, dupeEnv); err == nil {
		t.Fatal("duplicate env file name accepted")
	}

	badHost := valid
	badHost.Deployments = map[string]Deployment{
		"app": {Name: "App", Template: "app", Targets: []StackTarget{{Type: "host", ID: "nope"}}},
	}
	if err := ValidateStacks(hosts, badHost); err == nil {
		t.Fatal("unknown host target accepted")
	}

	badTemplate := valid
	badTemplate.Deployments = map[string]Deployment{
		"app": {Name: "App", Template: "missing"},
	}
	if err := ValidateStacks(hosts, badTemplate); err == nil {
		t.Fatal("unknown template accepted")
	}

	badEnv := valid
	badEnv.Deployments = map[string]Deployment{
		"app": {Name: "App", Template: "app", EnvFiles: []string{"missing.env"}},
	}
	if err := ValidateStacks(hosts, badEnv); err == nil {
		t.Fatal("unknown env file reference accepted")
	}

	dupeName := valid
	dupeName.Deployments = map[string]Deployment{
		"a": {Name: "Same Name", Template: "app"},
		"b": {Name: "same name", Template: "app"},
	}
	if err := ValidateStacks(hosts, dupeName); err == nil {
		t.Fatal("duplicate deployment name accepted")
	}
}

func TestRemapStacksHostIDs(t *testing.T) {
	raw := json.RawMessage(`{
		"templates": {"app": {"name": "App"}},
		"envFiles": {"app.env": {"name": "app.env"}},
		"deployments": {
			"app": {
				"name": "App",
				"template": "app",
				"envFiles": ["app.env"],
				"targets": [
					{"type": "host", "id": "old"},
					{"type": "group", "name": "edge"}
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
	targets := cfg.Deployments["app"].Targets
	if len(targets) != 2 || targets[0].ID != "new" || targets[1].Name != "edge" {
		t.Fatalf("deployment targets = %#v", targets)
	}
}

func TestParseStackSockets(t *testing.T) {
	raw := "rootless\tdocker\t/run/user/1000/docker.sock\t1\nrootful\tpodman\t/run/podman/podman.sock\t0\nbroken\n"
	got := parseStackSockets(raw)
	if len(got) != 2 {
		t.Fatalf("sockets = %#v", got)
	}
	if got[0].Scope != "rootless" || got[0].Engine != "docker" || !got[0].Ready {
		t.Fatalf("first socket = %#v", got[0])
	}
	if got[1].Path != "/run/podman/podman.sock" || got[1].Ready {
		t.Fatalf("second socket = %#v", got[1])
	}
}

func TestPickStackSocket(t *testing.T) {
	socks := []stackSocket{
		{Scope: "rootful", Engine: "docker", Path: "/var/run/docker.sock", Ready: true},
		{Scope: "rootless", Engine: "podman", Path: "/run/user/1000/podman/podman.sock", Ready: true},
	}
	if got, ok := pickStackSocket(socks); !ok || got.Scope != "rootless" {
		t.Fatalf("rootless should win: %#v ok=%v", got, ok)
	}

	// A usable rootful socket beats an unusable rootless one.
	socks[1].Ready = false
	if got, _ := pickStackSocket(socks); got.Scope != "rootful" {
		t.Fatalf("usable socket should win: %#v", got)
	}

	// Docker wins within the same scope.
	socks = []stackSocket{
		{Scope: "rootful", Engine: "podman", Path: "/run/podman/podman.sock", Ready: true},
		{Scope: "rootful", Engine: "docker", Path: "/var/run/docker.sock", Ready: true},
	}
	if got, _ := pickStackSocket(socks); got.Engine != "docker" {
		t.Fatalf("docker should win within a scope: %#v", got)
	}
}

func TestComposeForHostMergesEnv(t *testing.T) {
	envs := []stackEnvFile{
		{name: "base.env", content: "A=1\n"},
		{name: "shared.env", content: "B=${B}\n"},
	}
	vars := map[string]string{"B": "bee"}
	compose, files, _ := composeForHost("services:\n  web:\n    image: ${IMAGE}\n", envs, vars)
	if !strings.Contains(compose, "image: ${IMAGE}") {
		t.Fatalf("unknown placeholder should stay: %q", compose)
	}
	if !strings.Contains(files["base.env"], "A=1") || !strings.Contains(files["shared.env"], "B=bee") {
		t.Fatalf("per-file env = %#v", files)
	}
	for _, name := range []string{".env", "stack.env"} {
		merged := files[name]
		if !strings.Contains(merged, "A=1") || !strings.Contains(merged, "B=bee") {
			t.Fatalf("merged %s = %q", name, merged)
		}
	}
}

func TestValidEnvSecretKey(t *testing.T) {
	if !ValidEnvSecretKey("stack-env-secret/0123456789abcdef") {
		t.Fatal("valid name rejected")
	}
	for _, bad := range []string{"app-env", "stack-var/db-pass", "stack-env-secret/", "stack-env-secret/XYZ", "other/0123456789abcdef"} {
		if ValidEnvSecretKey(bad) {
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

func TestValidateEnvSecrets(t *testing.T) {
	hosts := []store.Host{{ID: "h1"}}
	valid := StacksConfig{
		Templates: map[string]Template{"app": {Name: "App"}},
		EnvFiles: map[string]EnvFile{
			"app.env": {Name: "app.env", Secrets: []EnvSecret{{ID: "0123456789abcdef", Name: "DB_PASSWORD", Description: "Postgres"}}},
		},
		Deployments: map[string]Deployment{
			"app": {Name: "App", Template: "app", EnvFiles: []string{"app.env"}, Targets: []StackTarget{{Type: "host", ID: "h1"}}},
		},
	}
	if err := ValidateStacks(hosts, valid); err != nil {
		t.Fatalf("valid env secrets rejected: %v", err)
	}
	badName := valid
	badName.EnvFiles = map[string]EnvFile{"app.env": {Name: "app.env", Secrets: []EnvSecret{{ID: "0123456789abcdef", Name: "not valid"}}}}
	if err := ValidateStacks(hosts, badName); err == nil {
		t.Fatal("invalid secret name accepted")
	}
	dupeName := valid
	dupeName.EnvFiles = map[string]EnvFile{"app.env": {Name: "app.env", Secrets: []EnvSecret{
		{ID: "0123456789abcdef", Name: "DB_PASSWORD"},
		{ID: "fedcba9876543210", Name: "db_password"},
	}}}
	if err := ValidateStacks(hosts, dupeName); err == nil {
		t.Fatal("duplicate secret name accepted")
	}
	dupeID := valid
	dupeID.EnvFiles = map[string]EnvFile{"app.env": {Name: "app.env", Secrets: []EnvSecret{
		{ID: "0123456789abcdef", Name: "A"},
		{ID: "0123456789abcdef", Name: "B"},
	}}}
	if err := ValidateStacks(hosts, dupeID); err == nil {
		t.Fatal("duplicate secret id accepted")
	}
	badID := valid
	badID.EnvFiles = map[string]EnvFile{"app.env": {Name: "app.env", Secrets: []EnvSecret{{ID: "nope", Name: "A"}}}}
	if err := ValidateStacks(hosts, badID); err == nil {
		t.Fatal("invalid secret id accepted")
	}
}

func TestNormalizeAssignsSecretIDs(t *testing.T) {
	cfg := StacksConfig{EnvFiles: map[string]EnvFile{
		"app.env": {Name: "app.env", Secrets: []EnvSecret{{Name: "DB_PASSWORD"}}},
	}}
	normalizeStacksConfig(&cfg)
	id := cfg.EnvFiles["app.env"].Secrets[0].ID
	if !envSecretIDRe.MatchString(id) {
		t.Fatalf("generated secret id = %q", id)
	}
}

func TestEnvSecretsInject(t *testing.T) {
	envs := []stackEnvFile{
		{name: "base.env", content: "A=1\n", secrets: map[string]string{"B": "bee"}},
		{name: "shared.env", content: "C=${C}\nB=manual\n", secrets: map[string]string{"B": "ignored", "C": "see"}},
	}
	vars := map[string]string{"B": "bee", "C": "see"}
	_, files, _ := composeForHost("services: {}\n", envs, vars)
	if !strings.Contains(files["base.env"], "B=bee") {
		t.Fatalf("secret not injected into its file: %q", files["base.env"])
	}
	if !strings.Contains(files["shared.env"], "C=see") || !strings.Contains(files["shared.env"], "B=manual") {
		t.Fatalf("explicit line should win: %q", files["shared.env"])
	}
	if strings.Contains(files["shared.env"], "B=ignored") {
		t.Fatalf("secret should not override an explicit line: %q", files["shared.env"])
	}
	merged := files["stack.env"]
	if !strings.Contains(merged, "A=1") || !strings.Contains(merged, "C=see") || !strings.Contains(merged, "B=manual") {
		t.Fatalf("merged env = %q", merged)
	}
}

func TestEnvSecretValues(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/state.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(st, "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	id := "0123456789abcdef"
	if err := SaveEnvSecretValue(st, v, id, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if !HasEnvSecretValue(st, id) {
		t.Fatal("stored secret not reported")
	}
	if err := DeleteEnvSecretValue(st, id); err != nil {
		t.Fatal(err)
	}
	if HasEnvSecretValue(st, id) {
		t.Fatal("deleted secret still present")
	}
}
