package modules

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/remote"
	"metronome/internal/store"
	"metronome/internal/vault"
)

const (
	// composeBinary is the controller-side Compose client. The image ships the
	// standalone binary; the module is gated on it in capabilities.
	composeBinary         = "docker-compose"
	stackComposeName      = "compose.yaml"
	stackEnvName          = ".env"
	staticEnvName         = "stack.env"
	sharedEnvDir          = "env"
	envSecretPrefix       = "stack-env-secret/"
	StackComposeMax       = 128_000
	StackEnvMax           = 128_000
	stackConfigMax        = 220_000
	EnvSecretValueMax     = 8_192
	stackDeployTimeout    = 4 * time.Minute
	stackCleanupTimeout   = 90 * time.Second
	stackProbeTTL         = 60 * time.Second
	stackProbeErrorTTL    = 30 * time.Second
	stackProbeTimeout     = 8 * time.Second
	stackDiscoveryTimeout = 10 * time.Second
	stackRequestTimeout   = 10 * time.Second
)

var (
	stackIDRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	stackEnvNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	stackEnvKeyRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	envSecretIDRe  = regexp.MustCompile(`^[a-f0-9]{16,64}$`)

	stackPlaceholderRe         = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
	stackEnvWholePlaceholderRe = regexp.MustCompile(`^([ \t]*(?:export[ \t]+)?[A-Za-z_][A-Za-z0-9_]*[ \t]*=[ \t]*)\$\{([A-Za-z_][A-Za-z0-9_]*)\}[ \t]*$`)
	stackEnvSafeValueRe        = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)
)

// StackTarget is one assignment: a single host or every host in a group.
type StackTarget struct {
	Type string `json:"type"`           // "host" or "group"
	ID   string `json:"id,omitempty"`   // host id when Type is "host"
	Name string `json:"name,omitempty"` // group name when Type is "group"
}

// Template is a named Compose file. Deployments reference it; the file is a
// declarative attachment at stacks/<id>/compose.yaml.
type Template struct {
	Name string `json:"name"`
}

// EnvSecret is one value attached to an env file. The value lives in the vault
// under the secret id; the metadata is declarative config.
type EnvSecret struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// EnvFile is a shared, user-named env file. Secrets attached to it are injected
// as values at deploy time, so the stored file stays plaintext.
type EnvFile struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Secrets     []EnvSecret `json:"secrets,omitempty"`
}

// Deployment is one named run of a template: a Compose project on a set of
// hosts with selected env files. Rerunning it is idempotent.
type Deployment struct {
	Name       string        `json:"name"`
	Template   string        `json:"template"`
	EnvFiles   []string      `json:"envFiles,omitempty"`
	Targets    []StackTarget `json:"targets,omitempty"`
	PullAlways bool          `json:"pullAlways,omitempty"`
	// Stopped records an explicit Stop so a missing project is not reported as drift.
	Stopped bool `json:"stopped,omitempty"`
}

// StacksConfig is the module config shape stored in modules/stacks.json.
type StacksConfig struct {
	Templates   map[string]Template   `json:"templates,omitempty"`
	EnvFiles    map[string]EnvFile    `json:"envFiles,omitempty"`
	Deployments map[string]Deployment `json:"deployments,omitempty"`
}

// StackProject is one project reported by `docker compose ls`.
type StackProject struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	ConfigFiles string `json:"configFiles,omitempty"`
}

// StackHost is one host's daemon discovery result.
type StackHost struct {
	HostID       string         `json:"hostId"`
	HostName     string         `json:"hostName"`
	Address      string         `json:"address"`
	Username     string         `json:"username"`
	GroupName    string         `json:"groupName,omitempty"`
	OK           bool           `json:"ok"`
	Error        string         `json:"error,omitempty"`
	Engine       string         `json:"engine,omitempty"`
	Socket       string         `json:"socket,omitempty"`
	SocketScope  string         `json:"socketScope,omitempty"`
	SocketEngine string         `json:"socketEngine,omitempty"`
	Projects     []StackProject `json:"projects"`
}

// StackDiscovery is the read-only snapshot shown on the module page.
type StackDiscovery struct {
	ReadOnly  bool             `json:"readOnly"`
	Notice    string           `json:"notice"`
	Compose   string           `json:"compose,omitempty"`
	Hosts     []StackHost      `json:"hosts"`
	Resources []StackResources `json:"resources"`
}

// StackHostResult is one host's deploy or down outcome.
type StackHostResult struct {
	HostID      string   `json:"hostId"`
	HostName    string   `json:"hostName"`
	Address     string   `json:"address"`
	Username    string   `json:"username"`
	OK          bool     `json:"ok"`
	Error       string   `json:"error,omitempty"`
	Output      string   `json:"output,omitempty"`
	EnvWarnings []string `json:"envWarnings,omitempty"`
}

// Stacks registers the containers module. Compose stacks are its current
// feature; the module ID stays "stacks" so saved config and API routes keep
// working.
func Stacks() *Module {
	return &Module{
		ID:             "stacks",
		Name:           "Containers",
		Description:    "Manage Compose templates, shared env files, and deployments on hosts and groups.",
		Category:       "containers",
		Requires:       []string{"ssh", "docker-compose"},
		ConfigSchema:   []Field{},
		ValidateConfig: validateStacksConfig,
		// Template and env files have their own editors in the Containers module.
		HiddenConfigFiles: store.ValidAttachmentPath,
		RemapHostIDs:      remapStacksHostIDs,
		Actions: []Action{
			{
				ID:          "discover",
				Name:        "Scan hosts",
				Description: "Detect each host's daemon socket, list Compose projects, networks, and volumes through it (read-only).",
				InputSchema: []Field{{Name: "hostId", Type: "string", Label: "Host (optional)"}},
				Background:  true,
				ReadOnly:    true,
				Run:         discoverStacks,
			},
			{
				ID:          "deploy",
				Name:        "Deploy",
				Description: "Run Compose from the controller against each host's daemon socket.",
				InputSchema: []Field{
					{Name: "deploymentId", Type: "string", Label: "Deployment", Required: true},
					{Name: "hostId", Type: "string", Label: "Host (optional)"},
				},
				Run: deployStack,
			},
			{
				ID:          "down",
				Name:        "Stop",
				Description: "Run compose down --remove-orphans for a deployment. Volumes are kept.",
				InputSchema: []Field{
					{Name: "deploymentId", Type: "string", Label: "Deployment", Required: true},
					{Name: "hostId", Type: "string", Label: "Host (optional)"},
				},
				Run: downStack,
			},
			{
				ID:          "pull-image",
				Name:        "Pull image",
				Description: "Pull a container image onto one host's daemon and report progress.",
				InputSchema: []Field{
					{Name: "hostId", Type: "string", Label: "Host", Required: true},
					{Name: "image", Type: "string", Label: "Image", Required: true},
				},
				Run: pullStackImageAction,
			},
		},
	}
}

// ValidStackID reports whether id is a safe stack config key and remote
// directory name.
func ValidStackID(id string) bool {
	return stackIDRe.MatchString(id)
}

// ValidEnvSecretKey reports whether name is a vault key owned by the
// Containers module, so imports cannot write arbitrary secrets.
func ValidEnvSecretKey(name string) bool {
	if !strings.HasPrefix(name, envSecretPrefix) {
		return false
	}
	return envSecretIDRe.MatchString(strings.TrimPrefix(name, envSecretPrefix))
}

// NewEnvSecretID returns a random id for an env secret.
func NewEnvSecretID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return fmt.Sprintf("%x", buf)
}

// Slugify turns a display name into a stable-looking id. Callers still check
// for collisions; the result is limited to 48 characters.
func Slugify(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "stack"
	}
	return out
}

// StackComposePath is the declarative attachment path for a template's
// Compose file.
func StackComposePath(id string) string {
	return "stacks/" + id + "/compose.yaml"
}

// SharedEnvPath is the declarative attachment path for a shared env file.
func SharedEnvPath(name string) string {
	return "stacks/" + sharedEnvDir + "/" + name
}

// StackCompose returns a template's compose content from the declarative
// files.
func StackCompose(st *store.Store, id string) string {
	content, _ := st.Attachment(StackComposePath(id))
	return content
}

// StackEnvContent returns a shared env file's content.
func StackEnvContent(st *store.Store, name string) string {
	content, _ := st.Attachment(SharedEnvPath(name))
	return content
}

// EnvAttachmentPaths lists the declarative path for an env file.
func EnvAttachmentPaths(st *store.Store, name string) []string {
	return []string{SharedEnvPath(name)}
}

// LoadStacks decodes the module config into a normalized value. A missing or
// null config is an empty config, not an error.
func LoadStacks(st *store.Store) (StacksConfig, error) {
	return parseStacksConfig(st.ModuleConfig()["stacks"])
}

func parseStacksConfig(raw json.RawMessage) (StacksConfig, error) {
	cfg := StacksConfig{
		Templates:   map[string]Template{},
		EnvFiles:    map[string]EnvFile{},
		Deployments: map[string]Deployment{},
	}
	if len(strings.TrimSpace(string(raw))) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return cfg, nil
	}
	if err := decodeConfig(raw, &cfg); err != nil {
		return cfg, err
	}
	normalizeStacksConfig(&cfg)
	return cfg, nil
}

// SaveStacks validates and persists the metadata. Callers that also write a
// compose or env attachment should use SaveStacksWithFiles so both land in one
// commit.
func SaveStacks(st *store.Store, cfg StacksConfig) error {
	normalizeStacksConfig(&cfg)
	if err := ValidateStacks(st.ListHosts(), cfg); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if len(raw) > stackConfigMax {
		return apperr.New(400, "stacks: config is too large (max 220 KB)")
	}
	return st.UpdateModuleConfig("stacks", func(json.RawMessage) (json.RawMessage, error) {
		return raw, nil
	})
}

// SaveStacksWithFiles runs a read-modify-write of the stacks metadata and
// upserts or removes declarative files in the same commit.
func SaveStacksWithFiles(st *store.Store, mutate func(*StacksConfig) error, upsert map[string]string, remove []string) error {
	hosts := st.ListHosts()
	return st.UpdateModuleConfigWithFiles("stacks", func(raw json.RawMessage) (json.RawMessage, error) {
		cfg, err := parseStacksConfig(raw)
		if err != nil {
			return nil, apperr.New(400, "stacks: %v", err)
		}
		if err := mutate(&cfg); err != nil {
			return nil, err
		}
		normalizeStacksConfig(&cfg)
		if err := ValidateStacks(hosts, cfg); err != nil {
			return nil, err
		}
		saved, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		if len(saved) > stackConfigMax {
			return nil, apperr.New(400, "stacks: config is too large (max 220 KB)")
		}
		return saved, nil
	}, upsert, remove)
}

// ResolveHostIDs returns the ids of hosts covered by targets, in host list
// order. Unknown hosts and empty groups contribute nothing.
func (c StacksConfig) ResolveHostIDs(st *store.Store, targets []StackTarget) []string {
	set := c.targetHostSet(st, targets)
	out := []string{}
	for _, h := range st.ListHosts() {
		if set[h.ID] {
			out = append(out, h.ID)
		}
	}
	return out
}

func (c StacksConfig) targetHostSet(st *store.Store, targets []StackTarget) map[string]bool {
	return resolveTargetSet(st.ListHosts(), targets)
}

// resolveTargetSet resolves host and group targets to a host id set. Unknown
// host ids still enter the set; callers use ResolveHostIDs to filter them.
func resolveTargetSet(hosts []store.Host, targets []StackTarget) map[string]bool {
	set := map[string]bool{}
	for _, t := range targets {
		switch t.Type {
		case "host":
			if t.ID != "" {
				set[t.ID] = true
			}
		case "group":
			for _, h := range hosts {
				if h.GroupName == t.Name {
					set[h.ID] = true
				}
			}
		}
	}
	return set
}

func (c StacksConfig) targetHosts(st *store.Store, targets []StackTarget) []store.Host {
	set := c.targetHostSet(st, targets)
	out := []store.Host{}
	for _, h := range st.ListHosts() {
		if set[h.ID] {
			out = append(out, h)
		}
	}
	return out
}

func envSecretKey(id string) string {
	return envSecretPrefix + id
}

// HasEnvSecretValue reports whether an env secret has a stored value.
func HasEnvSecretValue(st *store.Store, id string) bool {
	_, ok := st.GetSecret(envSecretKey(id))
	return ok
}

// SaveEnvSecretValue encrypts and stores an env secret. An empty value removes
// it.
func SaveEnvSecretValue(st *store.Store, v *vault.Vault, id, value string) error {
	if value == "" {
		return st.DeleteSecret(envSecretKey(id))
	}
	enc, err := v.Encrypt(value)
	if err != nil {
		return err
	}
	return st.SetSecret(envSecretKey(id), enc)
}

// DeleteEnvSecretValue removes an env secret's stored value.
func DeleteEnvSecretValue(st *store.Store, id string) error {
	return st.DeleteSecret(envSecretKey(id))
}

// PruneEnvSecrets deletes values no longer referenced by an env file, for
// example after the definitive config editor removes a secret.
func PruneEnvSecrets(st *store.Store) {
	cfg, err := LoadStacks(st)
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, env := range cfg.EnvFiles {
		for _, secret := range env.Secrets {
			keep[envSecretKey(secret.ID)] = true
		}
	}
	for name := range st.ListSecrets() {
		if !strings.HasPrefix(name, envSecretPrefix) {
			continue
		}
		if !keep[name] {
			_ = st.DeleteSecret(name)
		}
	}
}

func validateStacksConfig(hosts []store.Host, raw json.RawMessage) error {
	var cfg StacksConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return apperr.New(400, "stacks: %v", err)
	}
	normalizeStacksConfig(&cfg)
	return ValidateStacks(hosts, cfg)
}

// ValidateStacks checks ids, names, references, and targets. It is called both
// for hand-edited config and for API writes.
func ValidateStacks(hosts []store.Host, cfg StacksConfig) error {
	hostIDs := hostIDSet(hosts)
	templateNames := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(cfg.Templates)) {
		t := cfg.Templates[id]
		if !ValidStackID(id) || id == sharedEnvDir {
			return apperr.New(400, "stacks: invalid template id %q", id)
		}
		t.Name = strings.TrimSpace(t.Name)
		if t.Name == "" || len(t.Name) > 80 || strings.ContainsAny(t.Name, "\r\n\t") {
			return apperr.New(400, "stacks: template %q needs a name of 1-80 printable characters", id)
		}
		lower := strings.ToLower(t.Name)
		if prev, ok := templateNames[lower]; ok {
			return apperr.New(400, "stacks: template name %q is already used by %q", t.Name, prev)
		}
		templateNames[lower] = id
	}

	envNames := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(cfg.EnvFiles)) {
		e := cfg.EnvFiles[name]
		if !stackEnvNameRe.MatchString(name) || name == "." || name == ".." || !strings.HasSuffix(strings.ToLower(name), ".env") {
			return apperr.New(400, "stacks: env file %q needs a name like app.env", name)
		}
		lower := strings.ToLower(name)
		if lower == staticEnvName || lower == stackEnvName {
			return apperr.New(400, "stacks: env file name %q is reserved", name)
		}
		if prev, ok := envNames[lower]; ok {
			return apperr.New(400, "stacks: env file name %q is already used by %q", name, prev)
		}
		envNames[lower] = name
		if len(e.Description) > 256 || strings.ContainsAny(e.Description, "\r\n") {
			return apperr.New(400, "stacks: env file %q description is too long", name)
		}
		secretNames := map[string]bool{}
		secretIDs := map[string]bool{}
		for _, secret := range e.Secrets {
			if !envSecretIDRe.MatchString(secret.ID) {
				return apperr.New(400, "stacks: env file %q has an invalid secret id", name)
			}
			if secretIDs[secret.ID] {
				return apperr.New(400, "stacks: env file %q has a duplicate secret id", name)
			}
			secretIDs[secret.ID] = true
			if !stackEnvKeyRe.MatchString(secret.Name) || len(secret.Name) > 128 {
				return apperr.New(400, "stacks: env file %q secret %q needs an env-style name", name, secret.Name)
			}
			key := strings.ToLower(secret.Name)
			if secretNames[key] {
				return apperr.New(400, "stacks: env file %q has a duplicate secret %q", name, secret.Name)
			}
			secretNames[key] = true
			if len(secret.Description) > 256 || strings.ContainsAny(secret.Description, "\r\n") {
				return apperr.New(400, "stacks: env file %q secret %q description is too long", name, secret.Name)
			}
		}
	}

	deploymentNames := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(cfg.Deployments)) {
		d := cfg.Deployments[id]
		if !ValidStackID(id) {
			return apperr.New(400, "stacks: invalid deployment id %q", id)
		}
		d.Name = strings.TrimSpace(d.Name)
		if d.Name == "" || len(d.Name) > 80 || strings.ContainsAny(d.Name, "\r\n\t") {
			return apperr.New(400, "stacks: deployment %q needs a name of 1-80 printable characters", id)
		}
		lower := strings.ToLower(d.Name)
		if prev, ok := deploymentNames[lower]; ok {
			return apperr.New(400, "stacks: deployment name %q is already used by %q", d.Name, prev)
		}
		deploymentNames[lower] = id
		if _, ok := cfg.Templates[d.Template]; !ok {
			return apperr.New(400, "stacks: deployment %q references unknown template %q", d.Name, d.Template)
		}
		for _, name := range d.EnvFiles {
			if _, ok := cfg.EnvFiles[name]; !ok {
				return apperr.New(400, "stacks: deployment %q references unknown env file %q", d.Name, name)
			}
		}
		if err := validateStackTargets(hostIDs, d.Targets, fmt.Sprintf("deployment %q", d.Name)); err != nil {
			return err
		}
	}
	return nil
}

func validateStackTargets(hostIDs map[string]bool, targets []StackTarget, where string) error {
	for _, t := range targets {
		switch t.Type {
		case "host":
			if t.ID == "" {
				return apperr.New(400, "stacks: %s: host target needs an id", where)
			}
			if !hostIDs[t.ID] {
				return apperr.New(400, "stacks: %s: unknown host id %q", where, t.ID)
			}
		case "group":
			name := strings.TrimSpace(t.Name)
			if !kernelGroupRe.MatchString(name) {
				return apperr.New(400, "stacks: %s: invalid group name %q", where, name)
			}
		default:
			return apperr.New(400, "stacks: %s: target type must be 'host' or 'group'", where)
		}
	}
	return nil
}

func normalizeStacksConfig(cfg *StacksConfig) {
	if cfg.Templates == nil {
		cfg.Templates = map[string]Template{}
	}
	for id, t := range cfg.Templates {
		t.Name = strings.TrimSpace(t.Name)
		cfg.Templates[id] = t
	}
	if cfg.EnvFiles == nil {
		cfg.EnvFiles = map[string]EnvFile{}
	}
	for name, e := range cfg.EnvFiles {
		e.Name = strings.TrimSpace(e.Name)
		e.Description = strings.TrimSpace(e.Description)
		secrets := make([]EnvSecret, 0, len(e.Secrets))
		seen := map[string]bool{}
		for _, secret := range e.Secrets {
			secret.ID = strings.TrimSpace(secret.ID)
			if secret.ID == "" {
				secret.ID = NewEnvSecretID()
			}
			secret.Name = strings.TrimSpace(secret.Name)
			secret.Description = strings.TrimSpace(secret.Description)
			if seen[secret.ID] {
				continue
			}
			seen[secret.ID] = true
			secrets = append(secrets, secret)
		}
		if len(secrets) == 0 {
			e.Secrets = nil
		} else {
			e.Secrets = secrets
		}
		cfg.EnvFiles[name] = e
	}
	if cfg.Deployments == nil {
		cfg.Deployments = map[string]Deployment{}
	}
	for id, d := range cfg.Deployments {
		d.Name = strings.TrimSpace(d.Name)
		d.Template = strings.TrimSpace(d.Template)
		d.Targets = normalizeStackTargets(d.Targets)
		envs := make([]string, 0, len(d.EnvFiles))
		seen := map[string]bool{}
		for _, name := range d.EnvFiles {
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			envs = append(envs, name)
		}
		if len(envs) == 0 {
			d.EnvFiles = nil
		} else {
			d.EnvFiles = envs
		}
		cfg.Deployments[id] = d
	}
}

func normalizeStackTargets(targets []StackTarget) []StackTarget {
	out := make([]StackTarget, 0, len(targets))
	seen := map[string]bool{}
	for _, t := range targets {
		t.Type = strings.TrimSpace(t.Type)
		t.ID = strings.TrimSpace(t.ID)
		t.Name = strings.TrimSpace(t.Name)
		switch t.Type {
		case "host":
			t.Name = ""
		case "group":
			t.ID = ""
		}
		key := t.Type + "\x00" + t.ID + "\x00" + t.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	return out
}

func remapStacksHostIDs(raw json.RawMessage, ids map[string]string) (json.RawMessage, error) {
	var cfg StacksConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return nil, err
	}
	normalizeStacksConfig(&cfg)
	for id, d := range cfg.Deployments {
		d.Targets = remapStackTargets(d.Targets, ids)
		cfg.Deployments[id] = d
	}
	return json.Marshal(cfg)
}

func remapStackTargets(targets []StackTarget, ids map[string]string) []StackTarget {
	out := make([]StackTarget, 0, len(targets))
	for _, t := range targets {
		if t.Type != "host" {
			out = append(out, t)
			continue
		}
		if mapped, ok := ids[t.ID]; ok {
			t.ID = mapped
			out = append(out, t)
		}
	}
	return out
}

func discoverStacks(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	hosts := selectHosts(ctx.Store, hostID)
	results := make([]StackHost, 0, len(hosts))
	resources := make([]StackResources, 0, len(hosts))
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		results = scanHosts(hosts, 6, func(h store.Host) StackHost {
			return scanStackHost(h, ctx.Store, ctx.Vault)
		})
	}()
	go func() {
		defer wg.Done()
		resources = scanHosts(hosts, 6, func(h store.Host) StackResources {
			return scanHostResources(h, ctx.Store, ctx.Vault)
		})
	}()
	wg.Wait()
	return StackDiscovery{
		ReadOnly:  true,
		Notice:    "Read-only. Detects each host's daemon socket, Compose projects, networks, and volumes through it.",
		Compose:   composeVersion(),
		Hosts:     results,
		Resources: resources,
	}, nil
}

func scanHostResources(host store.Host, st *store.Store, v *vault.Vault) StackResources {
	res := StackResources{
		HostID:     host.ID,
		HostName:   host.Name,
		Networks:   []DaemonNetwork{},
		Volumes:    []DaemonVolume{},
		Images:     []DaemonImage{},
		Containers: []DaemonContainer{},
	}
	target, err := sshTarget(host, st, v)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	sock, err := stackHostSocket(host, target)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	found, err := readHostResources(target, sock.Path, stackDiscoveryTimeout)
	res.Networks = found.Networks
	res.Volumes = found.Volumes
	res.Images = found.Images
	res.Containers = found.Containers
	if err != nil {
		res.Error = err.Error()
	}
	return res
}

func scanStackHost(host store.Host, st *store.Store, v *vault.Vault) StackHost {
	res := StackHost{
		HostID:    host.ID,
		HostName:  host.Name,
		Address:   host.Address,
		Username:  host.Username,
		GroupName: host.GroupName,
		Projects:  []StackProject{},
	}
	target, err := sshTarget(host, st, v)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	engine, sockets, err := probeStackHostCached(host, target)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Engine = engine
	res.OK = true
	sock, ok := pickStackSocket(sockets)
	if !ok {
		return res
	}
	res.Socket = sock.Path
	res.SocketScope = sock.Scope
	res.SocketEngine = sock.Engine
	if !sock.Ready {
		res.Error = "daemon socket is not accessible to the SSH user"
		return res
	}
	projects, err := listStackProjects(target, sock.Path, stackDiscoveryTimeout)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Projects = projects
	return res
}

// stackSocket is one daemon socket found on a target host.
type stackSocket struct {
	Scope  string // "rootless" or "rootful"
	Engine string // "docker" or "podman"
	Path   string
	Ready  bool // readable and writable by the SSH user
}

func parseStackSockets(raw string) []stackSocket {
	out := []stackSocket{}
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) != 4 || fields[2] == "" {
			continue
		}
		out = append(out, stackSocket{
			Scope:  fields[0],
			Engine: fields[1],
			Path:   fields[2],
			Ready:  fields[3] == "1",
		})
	}
	return out
}

// pickStackSocket prefers a usable rootless socket over a rootful one, and
// Docker over Podman within the same scope.
func pickStackSocket(socks []stackSocket) (stackSocket, bool) {
	var best stackSocket
	found := false
	for _, s := range socks {
		if !found {
			best, found = s, true
			continue
		}
		if s.Ready != best.Ready {
			if s.Ready {
				best = s
			}
			continue
		}
		if stackSocketRank(s) > stackSocketRank(best) {
			best = s
		}
	}
	return best, found
}

func stackSocketRank(s stackSocket) int {
	rank := 0
	if s.Scope == "rootless" {
		rank += 2
	}
	if s.Engine == "docker" {
		rank++
	}
	return rank
}

// probeStackHost reads the engine versions and daemon sockets as the SSH login
// user, because the socket forward also runs as that user.
func probeStackHost(target remote.Target) (string, []stackSocket, error) {
	out, err := remote.RunUserTimeout(target, stackSocketScript(), stackProbeTimeout)
	if err != nil {
		return "", nil, err
	}
	sections := map[string]string{}
	for _, section := range splitOutput(out, func(line string) bool {
		return strings.HasPrefix(line, "@@")
	}) {
		sections[section.header] = strings.TrimSpace(section.body)
	}
	return strings.TrimSpace(sections["@@ENGINE"]), parseStackSockets(sections["@@SOCKETS"]), nil
}

// stackProbeEntry caches one host's daemon probe. Discovery, deploy, and stop all
// need it, and repeating the probe costs a full SSH round trip.
type stackProbeEntry struct {
	engine  string
	sockets []stackSocket
	err     error
	at      time.Time
}

var stackProbeCache sync.Map
var stackProbeLocks sync.Map

func stackProbeKey(h store.Host) string {
	return fmt.Sprintf("%s\x00%s\x00%d\x00%s", h.ID, h.Address, h.Port, h.Username)
}

func stackProbeCached(key string) (string, []stackSocket, error, bool) {
	value, ok := stackProbeCache.Load(key)
	if !ok {
		return "", nil, nil, false
	}
	entry := value.(stackProbeEntry)
	ttl := stackProbeTTL
	if entry.err != nil {
		ttl = stackProbeErrorTTL
	}
	if time.Since(entry.at) >= ttl {
		return "", nil, nil, false
	}
	return entry.engine, entry.sockets, entry.err, true
}

func stackProbeLock(key string) *sync.Mutex {
	if value, ok := stackProbeLocks.Load(key); ok {
		return value.(*sync.Mutex)
	}
	actual, _ := stackProbeLocks.LoadOrStore(key, &sync.Mutex{})
	return actual.(*sync.Mutex)
}

// probeStackHostCached returns the probe from the short-lived cache, or probes
// the host and stores the result. Per-host locking keeps discovery's two scans
// from probing the same host at once. Errors are cached for less time than
// success, so a host that comes back online is retried soon.
func probeStackHostCached(h store.Host, target remote.Target) (string, []stackSocket, error) {
	key := stackProbeKey(h)
	if engine, sockets, err, ok := stackProbeCached(key); ok {
		return engine, sockets, err
	}
	mu := stackProbeLock(key)
	mu.Lock()
	defer mu.Unlock()
	if engine, sockets, err, ok := stackProbeCached(key); ok {
		return engine, sockets, err
	}
	engine, sockets, err := probeStackHost(target)
	stackProbeCache.Store(key, stackProbeEntry{engine: engine, sockets: sockets, err: err, at: time.Now()})
	return engine, sockets, err
}

func forgetStackProbe(h store.Host) {
	stackProbeCache.Delete(stackProbeKey(h))
}

func stackSocketScript() string {
	return `set -u
echo @@ENGINE
if command -v docker >/dev/null 2>&1; then
  docker --version 2>/dev/null || true
fi
if command -v podman >/dev/null 2>&1; then
  podman --version 2>/dev/null || true
fi
echo @@SOCKETS
rt="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
emit_socket() {
  scope="$1"; engine="$2"; sock="$3"
  if [ -S "$sock" ]; then
    if [ -r "$sock" ] && [ -w "$sock" ]; then ok=1; else ok=0; fi
    printf '%s\t%s\t%s\t%s\n' "$scope" "$engine" "$sock" "$ok"
  fi
}
emit_socket rootless docker "$rt/docker.sock"
emit_socket rootless podman "$rt/podman/podman.sock"
emit_socket rootful docker /var/run/docker.sock
emit_socket rootful podman /run/podman/podman.sock`
}

// composeVersion is the controller-side Compose client version, shown once in
// discovery.
func composeVersion() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, composeBinary, "version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

// listStackProjects groups the target daemon's containers by Compose project
// through the daemon API.
func listStackProjects(target remote.Target, socketPath string, timeout time.Duration) ([]StackProject, error) {
	tun, err := remote.ForwardUnix(target, socketPath, timeout)
	if err != nil {
		return nil, err
	}
	defer tun.Stop()
	client := daemonHTTP(tun.Path)
	client.Timeout = stackRequestTimeout

	data, err := daemonRequest(client, http.MethodGet, "/containers/json?all=1", nil)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Labels map[string]string `json:"Labels"`
		State  string            `json:"State"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("containers: %w", err)
	}

	type project struct {
		total       int
		running     int
		configFiles string
	}
	byName := map[string]*project{}
	for _, row := range rows {
		name := strings.TrimSpace(row.Labels["com.docker.compose.project"])
		if name == "" {
			continue
		}
		p := byName[name]
		if p == nil {
			p = &project{}
			byName[name] = p
		}
		p.total++
		if strings.EqualFold(row.State, "running") {
			p.running++
		}
		if p.configFiles == "" {
			p.configFiles = row.Labels["com.docker.compose.project.config_files"]
		}
	}

	out := make([]StackProject, 0, len(byName))
	for name, p := range byName {
		status := fmt.Sprintf("exited(%d)", p.total)
		if p.running > 0 {
			status = fmt.Sprintf("running(%d)", p.running)
		}
		out = append(out, StackProject{Name: name, Status: status, ConfigFiles: p.configFiles})
	}
	slices.SortFunc(out, func(a, b StackProject) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// writeStackProject writes the Compose file and every env file into a private
// temp directory. The merged env is also written as .env for interpolation, so
// service-level env_file references and ${VAR} lookups both resolve.
func writeStackProject(compose string, files map[string]string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "metronome-stack-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := os.WriteFile(filepath.Join(dir, stackComposeName), []byte(compose), 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	for name, content := range files {
		if name == "" || name == "." || name == ".." || name == stackComposeName || strings.ContainsAny(name, "/\\") {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return dir, cleanup, nil
}

// runCompose forwards a host's daemon socket and runs the local Compose client
// against it. Bind mounts in the Compose file are resolved by the controller, so
// they must be absolute paths that exist on the target host.
func runCompose(target remote.Target, socketPath, project, dir string, deadline time.Time, args ...string) (string, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return "", errors.New("deployment budget exhausted")
	}
	tun, err := remote.ForwardUnix(target, socketPath, shortest(remaining, 30*time.Second))
	if err != nil {
		return "", err
	}
	defer tun.Stop()
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	base := []string{"--project-name", project, "--file", stackComposeName}
	cmd := exec.CommandContext(ctx, composeBinary, append(base, args...)...)
	cmd.Dir = dir
	cmd.Env = remote.LocalEnv("DOCKER_HOST=unix://" + tun.Path)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return text, errors.New(text)
		}
		return text, err
	}
	return text, nil
}

// stackProjectRunning reports whether a Compose project exists and has running
// containers on the target daemon.
func stackProjectRunning(target remote.Target, socketPath, project string) (bool, error) {
	projects, err := listStackProjects(target, socketPath, stackDiscoveryTimeout)
	if err != nil {
		return false, err
	}
	for _, p := range projects {
		if p.Name == project {
			return strings.Contains(strings.ToLower(p.Status), "running"), nil
		}
	}
	return false, nil
}

func shortest(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// runComposeDown removes a project by name. It deliberately does not read the
// Compose file: down must work when env values or bind mounts are incomplete,
// which is common while removing a deployment.
func runComposeDown(target remote.Target, socketPath, project string, deadline time.Time) (string, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return "", errors.New("deployment budget exhausted")
	}
	tun, err := remote.ForwardUnix(target, socketPath, shortest(remaining, 30*time.Second))
	if err != nil {
		return "", err
	}
	defer tun.Stop()
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, composeBinary, "--project-name", project, "down", "--remove-orphans")
	cmd.Dir = os.TempDir()
	cmd.Env = remote.LocalEnv("DOCKER_HOST=unix://" + tun.Path)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return text, errors.New(text)
		}
		return text, err
	}
	return text, nil
}

// inputID reads the first non-empty string among keys. It keeps the old
// stackId action input working while the UI moves to deploymentId.
func inputID(input map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, _ := input[key].(string); strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// composeUpArgs is the Compose command for a deployment. When images were
// already pulled explicitly, Compose does not need --pull always; otherwise it
// stays as a fallback for when the image list could not be read.
func composeUpArgs(dep Deployment, prePulled bool) []string {
	args := []string{"up", "-d", "--remove-orphans"}
	if dep.PullAlways && !prePulled {
		args = append(args, "--pull", "always")
	}
	return args
}

func parseComposeImages(data []byte) ([]string, error) {
	var doc struct {
		Services map[string]struct {
			Image string `json:"image"`
		} `json:"services"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	images := []string{}
	for _, name := range slices.Sorted(maps.Keys(doc.Services)) {
		image := strings.TrimSpace(doc.Services[name].Image)
		if image == "" || seen[image] {
			continue
		}
		seen[image] = true
		images = append(images, image)
	}
	return images, nil
}

// deployImageRefs asks Compose for the resolved image list so interpolation and
// project defaults match what Compose will actually run.
func deployImageRefs(project, compose string, files map[string]string) []string {
	dir, cleanup, err := writeStackProject(compose, files)
	if err != nil {
		log.Printf("stack %s: cannot stage compose for image list: %v", project, err)
		return nil
	}
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, composeBinary, "--project-name", project, "--file", stackComposeName, "config", "--format", "json")
	cmd.Dir = dir
	cmd.Env = remote.LocalEnv()
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && len(exitErr.Stderr) > 0 {
			log.Printf("stack %s: cannot list images: %s", project, strings.TrimSpace(string(exitErr.Stderr)))
		} else {
			log.Printf("stack %s: cannot list images: %v", project, err)
		}
		return nil
	}
	images, err := parseComposeImages(out)
	if err != nil {
		log.Printf("stack %s: cannot parse compose config: %v", project, err)
		return nil
	}
	return images
}

// prepareHostImages pulls missing images, or every image for pullAlways, before
// Compose runs. Pull time is deliberately outside the deploy deadline.
func prepareHostImages(ctx *Context, completed *atomic.Int64, total int, h store.Host, target remote.Target, socketPath string, images []string, pullAlways bool) error {
	tun, err := remote.ForwardUnix(target, socketPath, daemonTimeout)
	if err != nil {
		return fmt.Errorf("image pull: %w", err)
	}
	defer tun.Stop()
	client := daemonHTTP(tun.Path)
	client.Timeout = 0
	report := func(msg string) {
		ctx.report(msg, int(completed.Load()), total)
	}
	for i, image := range images {
		if !pullAlways {
			present, err := imageExists(client, image)
			if err != nil {
				log.Printf("stack deploy: cannot inspect image %s on %s: %v", image, h.Name, err)
				continue
			}
			if present {
				continue
			}
		}
		report(fmt.Sprintf("%s: pulling %s (%d/%d)", h.Name, image, i+1, len(images)))
		progress := newPullProgress()
		throttle := reportThrottle{interval: 350 * time.Millisecond}
		err := pullImageStream(client, image, func(ev imagePullEvent) {
			progress.update(ev)
			if summary := progress.summary(); summary != "" {
				msg := fmt.Sprintf("%s: pulling %s (%d/%d) · %s", h.Name, image, i+1, len(images), summary)
				throttle.emit(msg, report)
			}
		})
		if err != nil {
			return fmt.Errorf("pull %s: %w", image, err)
		}
		report(fmt.Sprintf("%s: pulled %s (%d/%d)", h.Name, image, i+1, len(images)))
	}
	return nil
}

func deployStack(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	deploymentID := inputID(input, "deploymentId", "stackId")
	if !ValidStackID(deploymentID) {
		return nil, apperr.New(400, "invalid deployment id")
	}
	cfg, err := LoadStacks(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "stack config: %v", err)
	}
	dep, ok := cfg.Deployments[deploymentID]
	if !ok {
		return nil, apperr.New(404, "deployment not found")
	}
	if err := PreflightDeployment(ctx.Store, cfg, dep); err != nil {
		return nil, err
	}
	rawCompose := StackCompose(ctx.Store, dep.Template)
	hosts, err := deploymentRunHosts(ctx, cfg, dep, hostID)
	if err != nil {
		return nil, err
	}
	envs, vars, err := envFilesForDeployment(ctx, cfg, dep)
	if err != nil {
		return nil, apperr.New(500, "cannot decrypt env secrets")
	}

	// The Compose project is the immutable deployment slug.
	project := deploymentID
	compose, files, warnings := composeForHost(rawCompose, envs, vars)
	images := deployImageRefs(project, compose, files)
	ctx.report(fmt.Sprintf("Deploying %s to %d host(s)", dep.Name, len(hosts)), 0, len(hosts))
	var completed atomic.Int64
	if err := setDeploymentStopped(ctx.Store, deploymentID, false); err != nil {
		return nil, err
	}
	results := scanHosts(hosts, 4, func(h store.Host) (res StackHostResult) {
		res = StackHostResult{
			HostID:   h.ID,
			HostName: h.Name,
			Address:  h.Address,
			Username: h.Username,
		}
		defer func() {
			n := int(completed.Add(1))
			if res.OK {
				ctx.report(h.Name+" deployed", n, len(hosts))
			} else {
				ctx.report(h.Name+": "+res.Error, n, len(hosts))
			}
		}()
		target, err := sshTarget(h, ctx.Store, ctx.Vault)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		sock, err := stackHostSocket(h, target)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		if len(images) > 0 {
			if err := prepareHostImages(ctx, &completed, len(hosts), h, target, sock.Path, images, dep.PullAlways); err != nil {
				forgetStackProbe(h)
				log.Printf("stack deploy %s on %s failed: %v", project, h.Name, err)
				res.Error = err.Error()
				return res
			}
		}
		// Image pulls do not consume the deploy budget; the compose step gets
		// its own four-minute window after pulling finishes.
		deadline := time.Now().Add(stackDeployTimeout)
		res.EnvWarnings = warnings
		dir, cleanup, err := writeStackProject(compose, files)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		defer cleanup()
		out, err := runCompose(target, sock.Path, project, dir, deadline, composeUpArgs(dep, len(images) > 0)...)
		if err != nil {
			// Podman Compose can exit non-zero after the containers were created
			// and started. Verify the project before declaring the host failed.
			if time.Until(deadline) > 5*time.Second {
				if running, checkErr := stackProjectRunning(target, sock.Path, project); checkErr == nil && running {
					log.Printf("stack deploy %s on %s: compose reported an error but the project is running: %v", project, h.Name, err)
					res.OK = true
					res.Output = out
					return res
				}
			}
			forgetStackProbe(h)
			log.Printf("stack deploy %s on %s failed: %v", project, h.Name, err)
			res.Error = err.Error()
			return res
		}

		res.OK = true
		res.Output = out
		return res
	})

	_ = ctx.Store.Audit("stack.deploy", dep.Name, deploymentID, "system")
	return map[string]any{
		"deployment": deploymentID,
		"name":       dep.Name,
		"project":    project,
		"hosts":      results,
	}, nil
}

func pullStackImageAction(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	hostID = strings.TrimSpace(hostID)
	image, _ := input["image"].(string)
	if hostID == "" {
		return nil, apperr.New(400, "host is required")
	}
	ref, err := normalizeImageRef(image)
	if err != nil {
		return nil, err
	}
	if err := PullStackImage(ctx, hostID, ref); err != nil {
		return nil, err
	}
	_ = ctx.Store.Audit("container.image.pull", ref, hostID, "system")
	return map[string]any{"hostId": hostID, "image": ref}, nil
}

func downStack(ctx *Context, input map[string]any) (any, error) {
	hostID, _ := input["hostId"].(string)
	deploymentID := inputID(input, "deploymentId", "stackId")
	if !ValidStackID(deploymentID) {
		return nil, apperr.New(400, "invalid deployment id")
	}
	cfg, err := LoadStacks(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "stack config: %v", err)
	}
	dep, ok := cfg.Deployments[deploymentID]
	if !ok {
		return nil, apperr.New(404, "deployment not found")
	}
	hosts, err := deploymentRunHosts(ctx, cfg, dep, hostID)
	if err != nil {
		return nil, err
	}
	ctx.report(fmt.Sprintf("Stopping %s on %d host(s)", dep.Name, len(hosts)), 0, len(hosts))
	results := stopProjectOnHosts(ctx, deploymentID, hosts, time.Now().Add(stackDeployTimeout), nil)
	if err := setDeploymentStopped(ctx.Store, deploymentID, true); err != nil {
		return nil, err
	}
	ctx.report("Stopped "+dep.Name, len(results), len(results))
	_ = ctx.Store.Audit("stack.down", dep.Name, deploymentID, "system")
	return map[string]any{
		"deployment": deploymentID,
		"name":       dep.Name,
		"project":    deploymentID,
		"hosts":      results,
	}, nil
}

// setDeploymentStopped records whether the user explicitly stopped a deployment.
func setDeploymentStopped(st *store.Store, deploymentID string, stopped bool) error {
	return SaveStacksWithFiles(st, func(cfg *StacksConfig) error {
		dep, ok := cfg.Deployments[deploymentID]
		if !ok {
			return apperr.New(404, "deployment not found")
		}
		dep.Stopped = stopped
		cfg.Deployments[deploymentID] = dep
		return nil
	}, nil, nil)
}

// StopProjectOnHosts stops a Compose project on specific host ids, whether or
// not they are still targets of the deployment. The server uses it to clean up
// hosts that were removed from a deployment's targets.
func StopProjectOnHosts(ctx *Context, project string, hostIDs []string) []StackHostResult {
	return stopProjectOnHosts(ctx, project, hostsByID(ctx, hostIDs), time.Now().Add(stackDeployTimeout), nil)
}

// CleanupDeletedProject stops a deleted deployment's project on its former
// targets. It skips the remaining hosts if a deployment with the same id is
// recreated while cleanup is running. The caller runs it in the background so
// deleting a definition does not wait on slow or unreachable hosts.
func CleanupDeletedProject(ctx *Context, project string, hostIDs []string) []StackHostResult {
	skip := func() bool {
		cfg, err := LoadStacks(ctx.Store)
		if err != nil {
			return false
		}
		_, ok := cfg.Deployments[project]
		return ok
	}
	return stopProjectOnHosts(ctx, project, hostsByID(ctx, hostIDs), time.Now().Add(stackCleanupTimeout), skip)
}

func hostsByID(ctx *Context, hostIDs []string) []store.Host {
	hosts := make([]store.Host, 0, len(hostIDs))
	for _, id := range hostIDs {
		if h, ok := ctx.Store.GetHost(id); ok {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

func stopProjectOnHosts(ctx *Context, project string, hosts []store.Host, deadline time.Time, skip func() bool) []StackHostResult {
	return scanHosts(hosts, 4, func(h store.Host) StackHostResult {
		res := StackHostResult{
			HostID:   h.ID,
			HostName: h.Name,
			Address:  h.Address,
			Username: h.Username,
		}
		if skip != nil && skip() {
			res.OK = true
			res.Output = "skipped: deployment was recreated"
			return res
		}
		if time.Until(deadline) <= 0 {
			res.Error = "stop budget exhausted before this host started"
			return res
		}
		target, err := sshTarget(h, ctx.Store, ctx.Vault)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		sock, err := stackHostSocket(h, target)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		out, err := runComposeDown(target, sock.Path, project, deadline)
		if err != nil {
			forgetStackProbe(h)
			res.Error = err.Error()
			return res
		}
		res.OK = true
		res.Output = out
		return res
	})
}

// stackHostSocket returns a host's preferred usable socket, using the cached
// probe when it is still fresh.
func stackHostSocket(h store.Host, target remote.Target) (stackSocket, error) {
	_, sockets, err := probeStackHostCached(h, target)
	if err != nil {
		return stackSocket{}, err
	}
	sock, ok := pickStackSocket(sockets)
	if !ok {
		return stackSocket{}, errors.New("no Docker or Podman daemon socket found")
	}
	if !sock.Ready {
		return stackSocket{}, errors.New("daemon socket is not accessible to the SSH user")
	}
	return sock, nil
}

type stackEnvFile struct {
	name    string
	content string
	secrets map[string]string
}

// envFilesForDeployment loads the selected env files and decrypts the secrets
// attached to each one. The returned vars map covers every attached secret so
// ${NAME} placeholders in the Compose file resolve too.
func envFilesForDeployment(ctx *Context, cfg StacksConfig, dep Deployment) ([]stackEnvFile, map[string]string, error) {
	envs := make([]stackEnvFile, 0, len(dep.EnvFiles))
	vars := map[string]string{}
	for _, name := range dep.EnvFiles {
		entry := cfg.EnvFiles[name]
		secrets := map[string]string{}
		for _, secret := range entry.Secrets {
			enc, ok := ctx.Store.GetSecret(envSecretKey(secret.ID))
			if !ok {
				continue
			}
			plain, err := ctx.Vault.Decrypt(enc)
			if err != nil {
				return nil, nil, fmt.Errorf("secret %q: %w", secret.Name, err)
			}
			secrets[secret.Name] = plain
			vars[secret.Name] = plain
		}
		envs = append(envs, stackEnvFile{
			name:    name,
			content: StackEnvContent(ctx.Store, name),
			secrets: secrets,
		})
	}
	return envs, vars, nil
}

// composeForHost resolves secrets and returns the Compose file plus the files
// to materialize: each selected env file under its own name, the merged content
// as stack.env (the stable name templates inject), and the same content as .env
// for interpolation.
func composeForHost(rawCompose string, envs []stackEnvFile, vars map[string]string) (string, map[string]string, []string) {
	compose := resolveComposePlaceholders(rawCompose, vars)
	files := map[string]string{}
	contents := make([]string, 0, len(envs))
	for _, env := range envs {
		resolved := resolveStackEnvContent(env.content, vars)
		resolved = appendEnvSecrets(resolved, env.secrets)
		if env.name != "" {
			files[env.name] = resolved
		}
		contents = append(contents, resolved)
	}
	merged, warnings := mergeEnvFiles(contents)
	files[stackEnvName] = merged
	files[staticEnvName] = merged
	return compose, files, warnings
}

// appendEnvSecrets adds attached values as env lines. Keys already present in
// the file are left alone, so a placeholder written by hand still wins.
func appendEnvSecrets(content string, secrets map[string]string) string {
	if len(secrets) == 0 {
		return content
	}
	present := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		if key := parseEnvKey(line); key != "" {
			present[key] = true
		}
	}
	names := slices.Sorted(maps.Keys(secrets))
	var b strings.Builder
	b.WriteString(content)
	if content != "" && !strings.HasSuffix(content, "\n") {
		b.WriteByte('\n')
	}
	for _, name := range names {
		if present[name] {
			continue
		}
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(dotenvQuote(secrets[name]))
		b.WriteByte('\n')
	}
	return b.String()
}

// PreflightDeployment checks that a deployment can run at all: its template has
// a Compose file and its targets resolve to at least one known host. It does not
// open SSH connections; deploy reports per-host reachability failures.
func PreflightDeployment(st *store.Store, cfg StacksConfig, dep Deployment) error {
	if _, ok := cfg.Templates[dep.Template]; !ok {
		return apperr.New(400, "deployment references unknown template %q", dep.Template)
	}
	if strings.TrimSpace(StackCompose(st, dep.Template)) == "" {
		return apperr.New(400, "template is empty; edit it in the Templates tab")
	}
	if len(dep.Targets) == 0 {
		return apperr.New(400, "deployment has no targets; select at least one host or group")
	}
	if len(cfg.ResolveHostIDs(st, dep.Targets)) == 0 {
		return apperr.New(400, "deployment targets no known hosts")
	}
	return nil
}

func deploymentRunHosts(ctx *Context, cfg StacksConfig, dep Deployment, hostID string) ([]store.Host, error) {
	hosts := cfg.targetHosts(ctx.Store, dep.Targets)
	if hostID == "" {
		if len(hosts) == 0 {
			return nil, apperr.New(400, "deployment has no target hosts")
		}
		return hosts, nil
	}
	for _, h := range hosts {
		if h.ID == hostID {
			return []store.Host{h}, nil
		}
	}
	if _, ok := ctx.Store.GetHost(hostID); ok {
		return nil, apperr.New(400, "host is not a target of this deployment")
	}
	return nil, apperr.New(404, "host not found")
}

// mergeEnvFiles concatenates env files in order. Later values win, matching
// Compose's repeated --env-file behavior, while keeping comments and unknown
// lines. It returns the keys that were overridden for UI warnings.
// resolveComposePlaceholders replaces ${NAME} and escapes $ in the value so
// Compose interpolation returns the secret unchanged.
func resolveComposePlaceholders(content string, vars map[string]string) string {
	if len(vars) == 0 {
		return content
	}
	return stackPlaceholderRe.ReplaceAllStringFunc(content, func(match string) string {
		name := match[2 : len(match)-1]
		if value, ok := vars[name]; ok {
			return strings.ReplaceAll(value, "$", "$$")
		}
		return match
	})
}

// resolveStackPlaceholders replaces ${NAME} for variables that have a value.
// Unknown placeholders are left for Compose to resolve or report. This is used
// for embedded env-file placeholders; the value is inserted literally.
func resolveStackPlaceholders(content string, vars map[string]string) string {
	if len(vars) == 0 {
		return content
	}
	return stackPlaceholderRe.ReplaceAllStringFunc(content, func(match string) string {
		name := match[2 : len(match)-1]
		if value, ok := vars[name]; ok {
			return value
		}
		return match
	})
}

// resolveStackEnvContent resolves placeholders in an env file. A value that is
// exactly one placeholder is quoted for dotenv, so spaces and quotes in the
// secret do not break the file.
func resolveStackEnvContent(content string, vars map[string]string) string {
	if len(vars) == 0 {
		return content
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if match := stackEnvWholePlaceholderRe.FindStringSubmatch(line); match != nil {
			if value, ok := vars[match[2]]; ok {
				lines[i] = match[1] + dotenvQuote(value)
				continue
			}
		}
		lines[i] = resolveStackPlaceholders(line, vars)
	}
	return strings.Join(lines, "\n")
}

func dotenvQuote(value string) string {
	if stackEnvSafeValueRe.MatchString(value) {
		return value
	}
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `'`, `\'`)
	return "'" + value + "'"
}

func mergeEnvFiles(contents []string) (string, []string) {
	type envLine struct {
		key  string
		text string
	}
	lines := []envLine{}
	last := map[string]int{}
	seen := map[string]bool{}
	warnings := []string{}
	for _, content := range contents {
		content = strings.ReplaceAll(content, "\r\n", "\n")
		content = strings.TrimSuffix(content, "\n")
		if content == "" {
			continue
		}
		for _, text := range strings.Split(content, "\n") {
			key := parseEnvKey(text)
			if key != "" {
				if seen[key] {
					warnings = append(warnings, key)
				}
				seen[key] = true
				last[key] = len(lines)
			}
			lines = append(lines, envLine{key: key, text: text})
		}
	}
	var b strings.Builder
	for i, line := range lines {
		if line.key != "" && last[line.key] != i {
			continue
		}
		b.WriteString(line.text)
		b.WriteByte('\n')
	}
	return b.String(), uniqueStrings(warnings)
}

func parseEnvKey(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return ""
	}
	if strings.HasPrefix(trimmed, "export ") {
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
	}
	eq := strings.IndexByte(trimmed, '=')
	if eq <= 0 {
		return ""
	}
	key := strings.TrimSpace(trimmed[:eq])
	if !stackEnvKeyRe.MatchString(key) {
		return ""
	}
	return key
}
