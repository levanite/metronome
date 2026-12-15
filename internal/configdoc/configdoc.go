package configdoc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"

	"metronome/internal/apperr"
	"metronome/internal/modules"
	"metronome/internal/store"
)

// Ops validates and applies the composed declarative config document and the
// split files the editor works with.
type Ops struct {
	Store    *store.Store
	Registry *modules.Registry
}

type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type FilesView struct {
	SchemaVersion int    `json:"schemaVersion"`
	Revision      int    `json:"revision"`
	Files         []File `json:"files"`
}

type docHost struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthMethod string   `json:"authMethod"`
	KeyID      string   `json:"keyId"`
	GroupName  string   `json:"groupName"`
	Tags       []string `json:"tags"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
}

type docKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	PublicKey string `json:"publicKey"`
	Comment   string `json:"comment"`
	CreatedAt string `json:"createdAt"`
}

type document struct {
	SchemaVersion int                        `json:"schemaVersion"`
	Revision      int                        `json:"revision"`
	Hosts         []docHost                  `json:"hosts"`
	Keys          []docKey                   `json:"keys"`
	Config        map[string]json.RawMessage `json:"config"`
	Attachments   map[string]string          `json:"attachments"`
}

// Files returns the editable declarative files (hosts.json, keys.json,
// modules/*.json) and the current revision.
func (o *Ops) Files() FilesView {
	revision, files := o.Store.ConfigFiles()
	paths := slices.Sorted(maps.Keys(files))
	out := make([]File, 0, len(paths))
	for _, p := range paths {
		if o.Registry != nil && o.Registry.HiddenConfigFile(p) {
			continue
		}
		out = append(out, File{Path: p, Content: string(files[p])})
	}
	return FilesView{
		SchemaVersion: store.StateVersion,
		Revision:      revision,
		Files:         out,
	}
}

// SaveFiles composes the editable files into one document and applies it
// atomically, so per-file editing cannot half-save the config.
func (o *Ops) SaveFiles(revision int, files []File) (json.RawMessage, error) {
	var hosts []docHost
	var keys []docKey
	config := map[string]json.RawMessage{}
	attachments := map[string]string{}
	seen := map[string]bool{}
	sawHosts, sawKeys := false, false
	for _, f := range files {
		rel := strings.TrimSpace(f.Path)
		if rel == "" {
			return nil, apperr.New(400, "file path is required")
		}
		if seen[rel] {
			return nil, apperr.New(400, "duplicate file %q", rel)
		}
		seen[rel] = true
		content := []byte(f.Content)
		if store.ValidAttachmentPath(rel) {
			attachments[rel] = f.Content
			continue
		}
		if !json.Valid(content) {
			return nil, apperr.New(400, "file %q is not valid JSON", rel)
		}
		switch {
		case rel == "hosts.json":
			if err := json.Unmarshal(content, &hosts); err != nil {
				return nil, apperr.New(400, "hosts.json must be a JSON array of hosts")
			}
			sawHosts = true
		case rel == "keys.json":
			if err := json.Unmarshal(content, &keys); err != nil {
				return nil, apperr.New(400, "keys.json must be a JSON array of keys")
			}
			sawKeys = true
		case strings.HasPrefix(rel, "modules/") && strings.HasSuffix(rel, ".json"):
			name := strings.TrimSuffix(strings.TrimPrefix(rel, "modules/"), ".json")
			if !store.ValidModuleName(name) {
				return nil, apperr.New(400, "module file %q has an invalid name", rel)
			}
			config[name] = json.RawMessage(content)
		default:
			return nil, apperr.New(400, "unknown config file %q", rel)
		}
	}
	// Files a module edits elsewhere are hidden from this editor, so they are not
	// submitted. Keep the stored copy instead of dropping it.
	for rel, content := range o.Store.AttachmentFiles() {
		if _, ok := attachments[rel]; ok || o.Registry == nil || !o.Registry.HiddenConfigFile(rel) {
			continue
		}
		attachments[rel] = content
	}
	if !sawHosts || !sawKeys {
		return nil, apperr.New(400, "files must include hosts.json and keys.json")
	}

	doc := document{
		SchemaVersion: store.StateVersion,
		Revision:      revision,
		Hosts:         hosts,
		Keys:          keys,
		Config:        config,
		Attachments:   attachments,
	}
	composed, err := json.Marshal(doc)
	if err != nil {
		return nil, apperr.New(400, "cannot build config: %v", err)
	}
	return o.Apply(composed)
}

// Apply validates a composed document and replaces the declarative state.
func (o *Ops) Apply(body []byte) (json.RawMessage, error) {
	var rawDoc map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawDoc); err != nil {
		return nil, apperr.New(400, "invalid JSON body")
	}
	for _, field := range []string{"schemaVersion", "hosts", "keys", "config"} {
		raw, ok := rawDoc[field]
		if !ok {
			return nil, apperr.New(400, "config must include %q; PUT replaces the whole document", field)
		}
		if string(bytes.TrimSpace(raw)) == "null" {
			return nil, apperr.New(400, "%q cannot be null; use [] or {}", field)
		}
	}

	var doc document
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, apperr.New(400, "invalid JSON body: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, apperr.New(400, "invalid JSON body: trailing data")
	}
	if doc.SchemaVersion != store.StateVersion {
		return nil, apperr.New(400, "schemaVersion must be %d", store.StateVersion)
	}

	hostIDs := make(map[string]bool, len(doc.Hosts))
	hostNames := make(map[string]bool, len(doc.Hosts))
	hosts := make([]store.Host, 0, len(doc.Hosts))
	for _, h := range doc.Hosts {
		name := strings.TrimSpace(h.Name)
		if !ValidHostName(name) {
			return nil, apperr.New(400, "host %q: invalid name", name)
		}
		lowerName := strings.ToLower(name)
		if hostNames[lowerName] {
			return nil, apperr.New(400, "host %q: duplicate name", name)
		}
		hostNames[lowerName] = true
		address := strings.TrimSpace(h.Address)
		if !ValidHostAddress(address) {
			return nil, apperr.New(400, "host %q: invalid address", name)
		}
		username := strings.TrimSpace(h.Username)
		if !ValidSSHUser(username) {
			return nil, apperr.New(400, "host %q: invalid username", name)
		}
		if h.Port < 0 || h.Port > 65535 {
			return nil, apperr.New(400, "host %q: port must be 0-65535", name)
		}
		if h.AuthMethod != "" && h.AuthMethod != "key" && h.AuthMethod != "password" {
			return nil, apperr.New(400, "host %q: authMethod must be 'key' or 'password'", name)
		}
		if len(h.GroupName) > 64 {
			return nil, apperr.New(400, "host %q: groupName must be at most 64 characters", name)
		}
		if len(h.Tags) > 1000 {
			return nil, apperr.New(400, "host %q: too many tags", name)
		}
		for _, tag := range h.Tags {
			if len(tag) > 256 {
				return nil, apperr.New(400, "host %q: tag is too long", name)
			}
		}
		if id := strings.TrimSpace(h.ID); id != "" {
			if !ValidHostID(id) {
				return nil, apperr.New(400, "host %q: invalid id", name)
			}
			if hostIDs[id] {
				return nil, apperr.New(400, "host %q: duplicate id", name)
			}
			hostIDs[id] = true
			hosts = append(hosts, store.Host{ID: id, Name: name, GroupName: strings.TrimSpace(h.GroupName)})
		}
	}

	keyIDs := make(map[string]bool, len(doc.Keys))
	keyNames := make(map[string]bool, len(doc.Keys))
	for _, k := range doc.Keys {
		name := strings.TrimSpace(k.Name)
		if !ValidKeyName(name) {
			return nil, apperr.New(400, "key %q: name must be 1-100 printable characters", name)
		}
		lowerName := strings.ToLower(name)
		if keyNames[lowerName] {
			return nil, apperr.New(400, "key %q: duplicate name", name)
		}
		keyNames[lowerName] = true
		if !ValidKeyType(k.Type) {
			return nil, apperr.New(400, "key %q: invalid type", name)
		}
		if strings.TrimSpace(k.PublicKey) == "" {
			return nil, apperr.New(400, "key %q: publicKey is required", name)
		}
		if len(k.Comment) > 1024 {
			return nil, apperr.New(400, "key %q: comment is too long", name)
		}
		if id := strings.TrimSpace(k.ID); id != "" {
			if keyIDs[id] {
				return nil, apperr.New(400, "key %q: duplicate id", name)
			}
			keyIDs[id] = true
		}
		if existing, ok := o.Store.GetKey(k.ID); ok && k.PublicKey != existing.PublicKey {
			return nil, apperr.New(400, "key %q: publicKey is managed by rotation", name)
		}
	}

	total := 0
	for name, raw := range doc.Config {
		if !json.Valid(raw) {
			return nil, apperr.New(400, "config %q is not valid JSON", name)
		}
		if JSONDepth(raw) > MaxConfigDepth {
			return nil, apperr.New(400, "config %q is nested too deeply", name)
		}
		if o.Registry != nil {
			if m, ok := o.Registry.Get(name); ok && m.ValidateConfig != nil {
				if err := m.ValidateConfig(hosts, raw); err != nil {
					return nil, err
				}
			}
		}
		total += len(name) + len(raw)
	}
	if total > 256*1024 {
		return nil, apperr.New(400, "config too large")
	}
	for path, content := range doc.Attachments {
		if strings.HasSuffix(path, "/compose.yaml") && len(content) > modules.StackComposeMax {
			return nil, apperr.New(400, "%s is too large (max %d KB)", path, modules.StackComposeMax/1024)
		}
		if strings.HasSuffix(path, ".env") && len(content) > modules.StackEnvMax {
			return nil, apperr.New(400, "%s is too large (max %d KB)", path, modules.StackEnvMax/1024)
		}
	}

	updated, err := o.Store.ApplyDocument(body)
	if err != nil {
		if errors.Is(err, store.ErrRevision) {
			return nil, apperr.New(409, "config changed since it was loaded; reload and retry")
		}
		return nil, apperr.New(400, "%v", err)
	}
	modules.PruneEnvSecrets(o.Store)
	modules.PruneBorgSecrets(o.Store)

	_ = o.Store.Audit("config.update", "maintenance", "", "system")
	return updated, nil
}
