package modules

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"homelab/internal/apperr"
	"homelab/internal/remote"
	"homelab/internal/store"
	"homelab/internal/vault"
)

const (
	defaultStacksDir     = "/var/lib/homelab/stacks"
	stackComposeName     = "compose.yaml"
	stackEnvName         = ".env"
	stackVarSecretPrefix = "stack-var/"
	StackComposeMax      = 128_000
	StackEnvMax          = 128_000
	stackConfigMax       = 220_000
	StackVarValueMax     = 8_192
	stackDeployTimeout   = 4 * time.Minute
)

var (
	stackIDRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	stackEnvNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	stackEnvKeyRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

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

// Stack is one Compose project. Compose is a declarative attachment under
// stacks/<id>/compose.yaml; EnvFiles are owned by the stack and stored beside
// it as stacks/<id>/<name>. They are merged in list order (later files win).
type Stack struct {
	Name     string        `json:"name"`
	EnvFiles []StackEnv    `json:"envFiles,omitempty"`
	Targets  []StackTarget `json:"targets,omitempty"`
}

// StackEnv is an environment file owned by a stack. Name is the generated file
// name (<label>-<targets>.env); Label is the base the user picked. Content is a
// declarative attachment; use a Compose variable for a secret value.
type StackEnv struct {
	Name    string        `json:"name"`
	Label   string        `json:"label,omitempty"`
	Targets []StackTarget `json:"targets,omitempty"`
}

// StackVariable is a named value stored encrypted in the vault. Its value is
// never returned by the API; the UI copies a ${NAME} placeholder instead.
type StackVariable struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Targets     []StackTarget `json:"targets,omitempty"`
	Stacks      []string      `json:"stacks,omitempty"`
}

// StacksConfig is the module config shape stored in modules/stacks.json.
type StacksConfig struct {
	Stacks    map[string]Stack         `json:"stacks,omitempty"`
	Variables map[string]StackVariable `json:"variables,omitempty"`
	// RemoteDir is the default remote base directory for stack folders. Empty
	// uses defaultStacksDir; HostDirs overrides it per host id.
	RemoteDir string            `json:"remoteDir,omitempty"`
	HostDirs  map[string]string `json:"hostDirs,omitempty"`
}

// StackProject is one project reported by `docker compose ls`.
type StackProject struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	ConfigFiles string `json:"configFiles,omitempty"`
}

// StackHost is one host's Compose discovery result.
type StackHost struct {
	HostID         string         `json:"hostId"`
	HostName       string         `json:"hostName"`
	Address        string         `json:"address"`
	Username       string         `json:"username"`
	GroupName      string         `json:"groupName,omitempty"`
	OK             bool           `json:"ok"`
	Error          string         `json:"error,omitempty"`
	BaseDir        string         `json:"dir,omitempty"`
	Engine         string         `json:"engine,omitempty"`
	Compose        string         `json:"compose,omitempty"`
	ComposeVersion string         `json:"composeVersion,omitempty"`
	Stacks         []string       `json:"stacks"`
	Projects       []StackProject `json:"projects"`
}

// StackDiscovery is the read-only snapshot shown on the module page.
type StackDiscovery struct {
	ReadOnly bool        `json:"readOnly"`
	Notice   string      `json:"notice"`
	Dir      string      `json:"dir"`
	Hosts    []StackHost `json:"hosts"`
}

// StackHostResult is one host's deploy or down outcome.
type StackHostResult struct {
	HostID      string   `json:"hostId"`
	HostName    string   `json:"hostName"`
	Address     string   `json:"address"`
	Username    string   `json:"username"`
	Dir         string   `json:"dir,omitempty"`
	OK          bool     `json:"ok"`
	Error       string   `json:"error,omitempty"`
	Output      string   `json:"output,omitempty"`
	EnvWarnings []string `json:"envWarnings,omitempty"`
}

// Stacks registers the Compose stacks module.
func Stacks() *Module {
	return &Module{
		ID:             "stacks",
		Name:           "Compose stacks",
		Description:    "Manage Docker or Podman Compose stacks and their environment files, then deploy to hosts and groups.",
		Category:       "containers",
		Requires:       []string{"ssh"},
		ConfigSchema:   []Field{},
		ValidateConfig: validateStacksConfig,
		RemapHostIDs:   remapStacksHostIDs,
		Actions: []Action{
			{
				ID:          "discover",
				Name:        "Scan hosts",
				Description: "Check Docker and Compose availability and list managed stacks (read-only).",
				InputSchema: []Field{{Name: "hostId", Type: "string", Label: "Host (optional)"}},
				Background:  true,
				ReadOnly:    true,
				Run:         discoverStacks,
			},
			{
				ID:          "deploy",
				Name:        "Deploy",
				Description: "Write the Compose file and merged env, validate it, and run docker compose up -d.",
				InputSchema: []Field{
					{Name: "stackId", Type: "string", Label: "Stack", Required: true},
					{Name: "hostId", Type: "string", Label: "Host (optional)"},
				},
				Run: deployStack,
			},
			{
				ID:          "down",
				Name:        "Stop",
				Description: "Run docker compose down --remove-orphans for a stack. Volumes are kept.",
				InputSchema: []Field{
					{Name: "stackId", Type: "string", Label: "Stack", Required: true},
					{Name: "hostId", Type: "string", Label: "Host (optional)"},
				},
				Run: downStack,
			},
		},
	}
}

// ValidStackID reports whether id is a safe stack config key and remote
// directory name.
func ValidStackID(id string) bool {
	return stackIDRe.MatchString(id)
}

// ValidStackSecretName reports whether name is a vault key owned by the Stacks
// module, so imports cannot write arbitrary secrets.
func ValidStackSecretName(name string) bool {
	if !strings.HasPrefix(name, stackVarSecretPrefix) {
		return false
	}
	return ValidStackID(strings.TrimPrefix(name, stackVarSecretPrefix))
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

// StackComposePath is the declarative attachment path for a stack's compose
// file.
func StackComposePath(id string) string {
	return "stacks/" + id + "/compose.yaml"
}

// StackEnvPath is the declarative attachment path for an env file owned by a
// stack.
func StackEnvPath(stackID, name string) string {
	return "stacks/" + stackID + "/" + name
}

// StackCompose returns a stack's compose content from the declarative files.
func StackCompose(st *store.Store, id string) string {
	content, _ := st.Attachment(StackComposePath(id))
	return content
}

// StackEnvContent returns an env file's content from the declarative files.
func StackEnvContent(st *store.Store, stackID, name string) string {
	content, _ := st.Attachment(StackEnvPath(stackID, name))
	return content
}

// EnvFileName builds the standard env file name from a label and assignments,
// e.g. ("app", group media) -> "app-media.env". Parts are sorted and
// de-duplicated so the name is stable regardless of selection order.
func EnvFileName(label string, targets []StackTarget, hostName func(string) string) string {
	base := Slugify(label)
	parts := make([]string, 0, len(targets))
	seen := make(map[string]bool, len(targets))
	for _, t := range targets {
		var part string
		switch t.Type {
		case "group":
			part = slugMaybe(t.Name)
		case "host":
			if hostName != nil {
				part = slugMaybe(hostName(t.ID))
			}
		}
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		parts = append(parts, part)
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return base + ".env"
	}
	return base + "-" + strings.Join(parts, "-") + ".env"
}

func slugMaybe(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	return Slugify(value)
}

// DefaultRemoteDir returns the configured default remote base directory.
func (c StacksConfig) DefaultRemoteDir() string {
	if dir := strings.TrimSpace(c.RemoteDir); dir != "" {
		return dir
	}
	return defaultStacksDir
}

// RemoteDirFor returns the base directory for one host, honoring a per-host
// override before the module default.
func (c StacksConfig) RemoteDirFor(hostID string) string {
	if dir := strings.TrimSpace(c.HostDirs[hostID]); dir != "" {
		return dir
	}
	return c.DefaultRemoteDir()
}

// LoadStacks decodes the module config into a normalized value. A missing or
// null config is an empty config, not an error.
func LoadStacks(st *store.Store) (StacksConfig, error) {
	return parseStacksConfig(st.ModuleConfig()["stacks"])
}

func parseStacksConfig(raw json.RawMessage) (StacksConfig, error) {
	cfg := StacksConfig{
		Stacks:    map[string]Stack{},
		Variables: map[string]StackVariable{},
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

func stackVarSecretKey(id string) string {
	return stackVarSecretPrefix + id
}

// HasStackVariableValue reports whether a Compose variable has a stored value.
func HasStackVariableValue(st *store.Store, id string) bool {
	_, ok := st.GetSecret(stackVarSecretKey(id))
	return ok
}

// LoadStackVariableValue decrypts a Compose variable. A missing value is not an
// error; the bool reports whether a value was stored.
func LoadStackVariableValue(st *store.Store, v *vault.Vault, id string) (string, bool, error) {
	enc, ok := st.GetSecret(stackVarSecretKey(id))
	if !ok {
		return "", false, nil
	}
	plain, err := v.Decrypt(enc)
	if err != nil {
		return "", true, err
	}
	return plain, true, nil
}

// SaveStackVariableValue encrypts and stores a Compose variable. An empty value
// removes it.
func SaveStackVariableValue(st *store.Store, v *vault.Vault, id, value string) error {
	if value == "" {
		return st.DeleteSecret(stackVarSecretKey(id))
	}
	enc, err := v.Encrypt(value)
	if err != nil {
		return err
	}
	return st.SetSecret(stackVarSecretKey(id), enc)
}

// DeleteStackVariableValue removes a Compose variable's stored value.
func DeleteStackVariableValue(st *store.Store, id string) error {
	return st.DeleteSecret(stackVarSecretKey(id))
}

// ScopedStackVariable is a decrypted Compose variable plus the hosts its value
// applies to.
type ScopedStackVariable struct {
	Name   string
	Value  string
	Hosts  map[string]bool
	Stacks map[string]bool
}

// StackVariableScopes decrypts every variable that has a value and resolves its
// targets to host ids.
func StackVariableScopes(st *store.Store, v *vault.Vault) ([]ScopedStackVariable, error) {
	cfg, err := LoadStacks(st)
	if err != nil {
		return nil, err
	}
	hosts := st.ListHosts()
	out := make([]ScopedStackVariable, 0, len(cfg.Variables))
	for id, variable := range cfg.Variables {
		enc, ok := st.GetSecret(stackVarSecretKey(id))
		if !ok {
			continue
		}
		plain, err := v.Decrypt(enc)
		if err != nil {
			return nil, fmt.Errorf("variable %q: %w", variable.Name, err)
		}
		hostSet := resolveTargetSet(hosts, variable.Targets)
		if len(variable.Targets) == 0 {
			hostSet = allHostSet(hosts)
		}
		out = append(out, ScopedStackVariable{
			Name:   variable.Name,
			Value:  plain,
			Hosts:  hostSet,
			Stacks: stringSet(variable.Stacks),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// StackVariablesForHost returns the values whose scope covers hostID and
// stackID. An empty stack set means every stack.
func StackVariablesForHost(vars []ScopedStackVariable, hostID, stackID string) map[string]string {
	out := make(map[string]string, len(vars))
	for _, v := range vars {
		if !v.Hosts[hostID] {
			continue
		}
		if len(v.Stacks) > 0 && !v.Stacks[stackID] {
			continue
		}
		out[v.Name] = v.Value
	}
	return out
}

func allHostSet(hosts []store.Host) map[string]bool {
	out := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		out[h.ID] = true
	}
	return out
}

func stringSet(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			out[v] = true
		}
	}
	return out
}

// PruneStackVariableSecrets deletes values whose metadata is no longer in the
// config, for example after the definitive config editor removes a variable.
func PruneStackVariableSecrets(st *store.Store) {
	cfg, err := LoadStacks(st)
	if err != nil {
		return
	}
	for name := range st.ListSecrets() {
		if !strings.HasPrefix(name, stackVarSecretPrefix) {
			continue
		}
		id := strings.TrimPrefix(name, stackVarSecretPrefix)
		if _, ok := cfg.Variables[id]; !ok {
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
	if err := validateRemoteDir(cfg.RemoteDir, "default remote directory"); err != nil {
		return err
	}
	for id, dir := range cfg.HostDirs {
		if !hostIDs[id] {
			return apperr.New(400, "stacks: remote directory set for unknown host %q", id)
		}
		if err := validateRemoteDir(dir, fmt.Sprintf("host %q remote directory", id)); err != nil {
			return err
		}
	}
	names := map[string]string{}
	stackIDs := slices.Sorted(maps.Keys(cfg.Stacks))
	for _, id := range stackIDs {
		s := cfg.Stacks[id]
		if !ValidStackID(id) {
			return apperr.New(400, "stacks: invalid stack id %q", id)
		}
		s.Name = strings.TrimSpace(s.Name)
		if s.Name == "" || len(s.Name) > 80 || strings.ContainsAny(s.Name, "\r\n\t") {
			return apperr.New(400, "stacks: stack %q needs a name of 1-80 printable characters", id)
		}
		lower := strings.ToLower(s.Name)
		if prev, ok := names[lower]; ok {
			return apperr.New(400, "stacks: stack name %q is already used by %q", s.Name, prev)
		}
		names[lower] = id

		if err := validateStackTargets(hostIDs, s.Targets, fmt.Sprintf("stack %q", s.Name)); err != nil {
			return err
		}
		stackHosts := resolveTargetSet(hosts, s.Targets)
		seenEnv := map[string]bool{}
		for _, env := range s.EnvFiles {
			if err := validateStackEnv(hostIDs, env, fmt.Sprintf("stack %q", s.Name)); err != nil {
				return err
			}
			if err := validateEnvScope(hosts, stackHosts, s.Name, env); err != nil {
				return err
			}
			key := strings.ToLower(strings.TrimSpace(env.Name))
			if seenEnv[key] {
				return apperr.New(400, "stacks: stack %q has a duplicate env file %q", s.Name, env.Name)
			}
			seenEnv[key] = true
		}
	}

	varNames := map[string]string{}
	varIDs := slices.Sorted(maps.Keys(cfg.Variables))
	for _, id := range varIDs {
		variable := cfg.Variables[id]
		if !ValidStackID(id) {
			return apperr.New(400, "stacks: invalid variable id %q", id)
		}
		variable.Name = strings.TrimSpace(variable.Name)
		if !stackEnvKeyRe.MatchString(variable.Name) || len(variable.Name) > 128 {
			return apperr.New(400, "stacks: variable %q needs an env-style name", id)
		}
		if prev, ok := varNames[variable.Name]; ok {
			return apperr.New(400, "stacks: variable name %q is already used by %q", variable.Name, prev)
		}
		varNames[variable.Name] = id
		variable.Description = strings.TrimSpace(variable.Description)
		if len(variable.Description) > 256 || strings.ContainsAny(variable.Description, "\r\n") {
			return apperr.New(400, "stacks: variable %q description is too long", variable.Name)
		}
		if len(variable.Targets) > 0 {
			if err := validateStackTargets(hostIDs, variable.Targets, fmt.Sprintf("variable %q", variable.Name)); err != nil {
				return err
			}
			if len(resolveTargetSet(hosts, variable.Targets)) == 0 {
				return apperr.New(400, "stacks: variable %q targets no hosts", variable.Name)
			}
		}
		if len(variable.Stacks) > 0 {
			varHosts := resolveTargetSet(hosts, variable.Targets)
			for _, stackID := range variable.Stacks {
				stack, ok := cfg.Stacks[stackID]
				if !ok {
					return apperr.New(400, "stacks: variable %q references unknown stack %q", variable.Name, stackID)
				}
				if len(variable.Targets) > 0 {
					stackHosts := resolveTargetSet(hosts, stack.Targets)
					overlap := false
					for hostID := range varHosts {
						if stackHosts[hostID] {
							overlap = true
							break
						}
					}
					if !overlap {
						return apperr.New(400, "stacks: variable %q: stack %q does not deploy to the selected hosts", variable.Name, stackID)
					}
				}
			}
		}
	}
	return nil
}

// validateRemoteDir accepts an empty value (meaning "use the default") or a
// clean, absolute path without control characters.
func validateRemoteDir(dir, where string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if !strings.HasPrefix(dir, "/") {
		return apperr.New(400, "stacks: %s must be an absolute path", where)
	}
	if path.Clean(dir) != dir {
		return apperr.New(400, "stacks: %s must be a clean path without trailing, double, or . segments", where)
	}
	if dir == "/" {
		return apperr.New(400, "stacks: %s cannot be the root directory", where)
	}
	if len(dir) > 200 {
		return apperr.New(400, "stacks: %s is too long", where)
	}
	if strings.ContainsAny(dir, "\r\n\x00") {
		return apperr.New(400, "stacks: %s contains invalid characters", where)
	}
	return nil
}

func validateStackEnv(hostIDs map[string]bool, env StackEnv, where string) error {
	if !stackEnvNameRe.MatchString(env.Name) || env.Name == "." || env.Name == ".." || !strings.HasSuffix(strings.ToLower(env.Name), ".env") {
		return apperr.New(400, "stacks: %s: env file %q needs a name like app-media.env", where, env.Name)
	}
	if env.Label != "" && (len(env.Label) > 64 || strings.ContainsAny(env.Label, "\r\n")) {
		return apperr.New(400, "stacks: %s: env file %q has an invalid label", where, env.Name)
	}
	return validateStackTargets(hostIDs, env.Targets, fmt.Sprintf("%s env file %q", where, env.Name))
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

func validateEnvScope(hosts []store.Host, stackHosts map[string]bool, stackName string, env StackEnv) error {
	if len(env.Targets) == 0 {
		return nil
	}
	envHosts := resolveTargetSet(hosts, env.Targets)
	outside := []string{}
	for _, h := range hosts {
		if !envHosts[h.ID] || stackHosts[h.ID] {
			continue
		}
		name := strings.TrimSpace(h.Name)
		if name == "" {
			name = h.ID
		}
		outside = append(outside, name)
	}
	if len(outside) > 0 {
		return apperr.New(400, "stacks: stack %q: env file %q targets hosts outside the stack: %s", stackName, env.Name, strings.Join(outside, ", "))
	}
	return nil
}

func normalizeStacksConfig(cfg *StacksConfig) {
	cfg.RemoteDir = strings.TrimSpace(cfg.RemoteDir)
	if len(cfg.HostDirs) > 0 {
		dirs := make(map[string]string, len(cfg.HostDirs))
		for id, dir := range cfg.HostDirs {
			id = strings.TrimSpace(id)
			dir = strings.TrimSpace(dir)
			if id == "" || dir == "" {
				continue
			}
			dirs[id] = dir
		}
		cfg.HostDirs = dirs
	}
	if len(cfg.HostDirs) == 0 {
		cfg.HostDirs = nil
	}
	if cfg.Stacks == nil {
		cfg.Stacks = map[string]Stack{}
	}
	for id, s := range cfg.Stacks {
		s.Name = strings.TrimSpace(s.Name)
		s.Targets = normalizeStackTargets(s.Targets)
		envs := make([]StackEnv, 0, len(s.EnvFiles))
		for _, env := range s.EnvFiles {
			env.Name = strings.TrimSpace(env.Name)
			env.Label = strings.TrimSpace(env.Label)
			env.Targets = normalizeStackTargets(env.Targets)
			envs = append(envs, env)
		}
		s.EnvFiles = envs
		if len(s.EnvFiles) == 0 {
			s.EnvFiles = nil
		}
		cfg.Stacks[id] = s
	}
	if cfg.Variables == nil {
		cfg.Variables = map[string]StackVariable{}
	}
	for id, variable := range cfg.Variables {
		variable.Name = strings.TrimSpace(variable.Name)
		variable.Description = strings.TrimSpace(variable.Description)
		variable.Targets = normalizeStackTargets(variable.Targets)
		variable.Stacks = normalizeStackIDs(variable.Stacks)
		cfg.Variables[id] = variable
	}
}

func normalizeStackIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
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
	for id, s := range cfg.Stacks {
		s.Targets = remapStackTargets(s.Targets, ids)
		for i, env := range s.EnvFiles {
			env.Targets = remapStackTargets(env.Targets, ids)
			s.EnvFiles[i] = env
		}
		cfg.Stacks[id] = s
	}
	if len(cfg.HostDirs) > 0 {
		dirs := make(map[string]string, len(cfg.HostDirs))
		for id, dir := range cfg.HostDirs {
			if mapped, ok := ids[id]; ok {
				dirs[mapped] = dir
			}
		}
		cfg.HostDirs = dirs
	}
	for id, variable := range cfg.Variables {
		variable.Targets = remapStackTargets(variable.Targets, ids)
		cfg.Variables[id] = variable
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
	cfg, err := LoadStacks(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "stack config: %v", err)
	}
	hosts := selectHosts(ctx.Store, hostID)
	results := scanHosts(hosts, 6, func(h store.Host) StackHost {
		return scanStackHost(h, cfg.RemoteDirFor(h.ID), ctx.Store, ctx.Vault)
	})
	return StackDiscovery{
		ReadOnly: true,
		Notice:   "Read-only. Only Docker/Compose versions, the managed stack directory, and compose project names are read.",
		Dir:      cfg.DefaultRemoteDir(),
		Hosts:    results,
	}, nil
}

func scanStackHost(host store.Host, baseDir string, st *store.Store, v *vault.Vault) StackHost {
	res := StackHost{
		HostID:    host.ID,
		HostName:  host.Name,
		Address:   host.Address,
		Username:  host.Username,
		GroupName: host.GroupName,
		BaseDir:   baseDir,
		Stacks:    []string{},
		Projects:  []StackProject{},
	}
	target, err := sshTarget(host, st, v)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	out, err := remote.Run(target, stackDiscoverScript(baseDir))
	if err != nil {
		res.Error = err.Error()
		return res
	}
	sections := map[string]string{}
	for _, section := range splitOutput(out, func(line string) bool {
		return strings.HasPrefix(line, "@@")
	}) {
		sections[section.header] = strings.TrimSpace(section.body)
	}
	res.Engine = strings.TrimSpace(sections["@@ENGINE"])
	res.Compose = firstLine(sections["@@COMPOSE"])
	res.ComposeVersion = secondLine(sections["@@COMPOSE"])
	if res.Compose == "missing" {
		res.Compose = ""
	}
	for _, line := range strings.Split(sections["@@STACKS"], "\n") {
		if name := strings.TrimSpace(line); name != "" {
			res.Stacks = append(res.Stacks, name)
		}
	}
	res.Projects = parseStackProjects(sections["@@PROJECTS"])
	res.OK = true
	return res
}

func firstLine(value string) string {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[0])
}

func secondLine(value string) string {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	if len(lines) < 2 {
		return ""
	}
	return strings.TrimSpace(lines[1])
}

func parseStackProjects(raw string) []StackProject {
	out := []StackProject{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var rows []struct {
		Name        string `json:"Name"`
		Status      string `json:"Status"`
		ConfigFiles string `json:"ConfigFiles"`
	}
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return out
	}
	for _, row := range rows {
		if strings.TrimSpace(row.Name) == "" {
			continue
		}
		out = append(out, StackProject{Name: row.Name, Status: row.Status, ConfigFiles: row.ConfigFiles})
	}
	return out
}

func stackDiscoverScript(dir string) string {
	return `set -u
base=` + remote.ShellQuote(dir) + `
compose_cmd=''
validate=0
echo @@ENGINE
if command -v docker >/dev/null 2>&1; then
  docker --version 2>/dev/null || true
fi
if command -v podman >/dev/null 2>&1; then
  podman --version 2>/dev/null || true
fi
echo @@COMPOSE
if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
  compose_cmd='docker compose'; validate=1
elif command -v docker-compose >/dev/null 2>&1; then
  compose_cmd='docker-compose'; validate=1
elif command -v podman >/dev/null 2>&1 && podman compose version >/dev/null 2>&1; then
  compose_cmd='podman compose'
elif command -v podman-compose >/dev/null 2>&1; then
  compose_cmd='podman-compose'
fi
if [ -n "$compose_cmd" ]; then
  echo "$compose_cmd"
  $compose_cmd version 2>/dev/null | head -n 1 || true
else
  echo missing
  echo missing
fi
echo @@STACKS
if [ -d "$base" ]; then
  for d in "$base"/*/; do
    [ -d "$d" ] && basename "$d"
  done
fi
echo @@PROJECTS
if [ -n "$compose_cmd" ]; then
  $compose_cmd ls --all --format json 2>/dev/null || echo "[]"
else
  echo "[]"
fi`
}

func stackDeployScript(baseDir, stackID, project, compose, envContent string) string {
	composeB64 := base64.StdEncoding.EncodeToString([]byte(compose))
	envB64 := base64.StdEncoding.EncodeToString([]byte(envContent))
	dir := path.Join(baseDir, stackID)
	return fmt.Sprintf(`set -eu
dir=%s
umask 077
mkdir -p "$dir"
chmod 700 "$dir"
if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
  compose_cmd='docker compose'; validate=1
elif command -v docker-compose >/dev/null 2>&1; then
  compose_cmd='docker-compose'; validate=1
elif command -v podman >/dev/null 2>&1 && podman compose version >/dev/null 2>&1; then
  compose_cmd='podman compose'; validate=0
elif command -v podman-compose >/dev/null 2>&1; then
  compose_cmd='podman-compose'; validate=0
else
  echo "no compose provider found (docker compose, docker-compose, podman compose, or podman-compose)" >&2
  exit 3
fi
printf '%%s' %s | base64 -d > "$dir/%s.tmp"
mv "$dir/%s.tmp" "$dir/%s"
printf '%%s' %s | base64 -d > "$dir/%s.tmp"
mv "$dir/%s.tmp" "$dir/%s"
chmod 600 "$dir/%s" "$dir/%s"
cd "$dir"
if [ "$validate" = 1 ]; then
  $compose_cmd -p %s -f %s config -q
fi
$compose_cmd -p %s -f %s up -d --remove-orphans
echo @@OK`,
		remote.ShellQuote(dir),
		remote.ShellQuote(composeB64), stackComposeName, stackComposeName, stackComposeName,
		remote.ShellQuote(envB64), stackEnvName, stackEnvName, stackEnvName,
		stackComposeName, stackEnvName,
		remote.ShellQuote(project), stackComposeName,
		remote.ShellQuote(project), stackComposeName,
	)
}

func stackDownScript(baseDir, stackID, project string) string {
	dir := path.Join(baseDir, stackID)
	return fmt.Sprintf(`set -eu
dir=%s
if [ ! -f "$dir/%s" ]; then
  echo "compose file not found under $dir; nothing to stop" >&2
  exit 4
fi
if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
  compose_cmd='docker compose'
elif command -v docker-compose >/dev/null 2>&1; then
  compose_cmd='docker-compose'
elif command -v podman >/dev/null 2>&1 && podman compose version >/dev/null 2>&1; then
  compose_cmd='podman compose'
elif command -v podman-compose >/dev/null 2>&1; then
  compose_cmd='podman-compose'
else
  echo "no compose provider found (docker compose, docker-compose, podman compose, or podman-compose)" >&2
  exit 3
fi
cd "$dir"
$compose_cmd -p %s -f %s down --remove-orphans
echo @@OK`,
		remote.ShellQuote(dir), stackComposeName,
		remote.ShellQuote(project), stackComposeName,
	)
}

func deployStack(ctx *Context, input map[string]any) (any, error) {
	stackID, _ := input["stackId"].(string)
	hostID, _ := input["hostId"].(string)
	stackID = strings.TrimSpace(stackID)
	if !ValidStackID(stackID) {
		return nil, apperr.New(400, "invalid stack id")
	}
	cfg, err := LoadStacks(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "stack config: %v", err)
	}
	stack, ok := cfg.Stacks[stackID]
	if !ok {
		return nil, apperr.New(404, "stack not found")
	}
	rawCompose := StackCompose(ctx.Store, stackID)
	if strings.TrimSpace(rawCompose) == "" {
		return nil, apperr.New(400, "stack has no compose file")
	}
	hosts, err := stackRunHosts(ctx, cfg, stack, hostID)
	if err != nil {
		return nil, err
	}
	scopedVars, err := StackVariableScopes(ctx.Store, ctx.Vault)
	if err != nil {
		return nil, apperr.New(500, "cannot decrypt Compose variables")
	}

	type envFile struct {
		name    string
		content string          // raw; variables are resolved per host
		allowed map[string]bool // nil means every stack host
	}
	envs := make([]envFile, 0, len(stack.EnvFiles))
	for _, env := range stack.EnvFiles {
		var allowed map[string]bool
		if len(env.Targets) > 0 {
			allowed = cfg.targetHostSet(ctx.Store, env.Targets)
		}
		envs = append(envs, envFile{
			name:    env.Name,
			content: StackEnvContent(ctx.Store, stackID, env.Name),
			allowed: allowed,
		})
	}

	// The Compose project is the immutable stack slug.
	project := stackID
	deadline := time.Now().Add(stackDeployTimeout)
	results := scanHosts(hosts, 4, func(h store.Host) StackHostResult {
		res := StackHostResult{
			HostID:   h.ID,
			HostName: h.Name,
			Address:  h.Address,
			Username: h.Username,
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			res.Error = "deployment budget exhausted before this host started"
			return res
		}
		vars := StackVariablesForHost(scopedVars, h.ID, stackID)
		compose := resolveComposePlaceholders(rawCompose, vars)
		contents := make([]string, 0, len(envs))
		for _, env := range envs {
			if env.allowed == nil || env.allowed[h.ID] {
				contents = append(contents, resolveStackEnvContent(env.content, vars))
			}
		}
		merged, warnings := mergeEnvFiles(contents)
		res.EnvWarnings = warnings
		baseDir := cfg.RemoteDirFor(h.ID)
		res.Dir = path.Join(baseDir, stackID)
		target, err := sshTarget(h, ctx.Store, ctx.Vault)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		out, err := remote.RunTimeout(target, stackDeployScript(baseDir, stackID, project, compose, merged), remaining)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		if !strings.Contains(out, "@@OK") {
			res.Error = "host did not confirm the deployment"
			return res
		}
		res.OK = true
		res.Output = strings.TrimSpace(out)
		return res
	})

	_ = ctx.Store.Audit("stack.deploy", stack.Name, path.Join(cfg.DefaultRemoteDir(), stackID), "system")
	return map[string]any{
		"stack":   stackID,
		"name":    stack.Name,
		"project": project,
		"dir":     path.Join(cfg.DefaultRemoteDir(), stackID),
		"hosts":   results,
	}, nil
}

func downStack(ctx *Context, input map[string]any) (any, error) {
	stackID, _ := input["stackId"].(string)
	hostID, _ := input["hostId"].(string)
	stackID = strings.TrimSpace(stackID)
	if !ValidStackID(stackID) {
		return nil, apperr.New(400, "invalid stack id")
	}
	cfg, err := LoadStacks(ctx.Store)
	if err != nil {
		return nil, apperr.New(400, "stack config: %v", err)
	}
	stack, ok := cfg.Stacks[stackID]
	if !ok {
		return nil, apperr.New(404, "stack not found")
	}
	hosts, err := stackRunHosts(ctx, cfg, stack, hostID)
	if err != nil {
		return nil, err
	}
	// The Compose project is the immutable stack slug.
	project := stackID
	deadline := time.Now().Add(stackDeployTimeout)
	results := scanHosts(hosts, 4, func(h store.Host) StackHostResult {
		res := StackHostResult{
			HostID:   h.ID,
			HostName: h.Name,
			Address:  h.Address,
			Username: h.Username,
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			res.Error = "stop budget exhausted before this host started"
			return res
		}
		baseDir := cfg.RemoteDirFor(h.ID)
		res.Dir = path.Join(baseDir, stackID)
		target, err := sshTarget(h, ctx.Store, ctx.Vault)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		out, err := remote.RunTimeout(target, stackDownScript(baseDir, stackID, project), remaining)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		if !strings.Contains(out, "@@OK") {
			res.Error = "host did not confirm the stop"
			return res
		}
		res.OK = true
		res.Output = strings.TrimSpace(out)
		return res
	})

	_ = ctx.Store.Audit("stack.down", stack.Name, path.Join(cfg.DefaultRemoteDir(), stackID), "system")
	return map[string]any{
		"stack":   stackID,
		"name":    stack.Name,
		"project": project,
		"dir":     path.Join(cfg.DefaultRemoteDir(), stackID),
		"hosts":   results,
	}, nil
}

func stackRunHosts(ctx *Context, cfg StacksConfig, stack Stack, hostID string) ([]store.Host, error) {
	hosts := cfg.targetHosts(ctx.Store, stack.Targets)
	if hostID == "" {
		if len(hosts) == 0 {
			return nil, apperr.New(400, "stack has no assigned hosts")
		}
		return hosts, nil
	}
	for _, h := range hosts {
		if h.ID == hostID {
			return []store.Host{h}, nil
		}
	}
	if _, ok := ctx.Store.GetHost(hostID); ok {
		return nil, apperr.New(400, "host is not assigned to this stack")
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
