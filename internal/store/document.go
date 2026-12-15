package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
)

var moduleNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// attachmentEnvNameRe matches a safe env filename inside stacks/<id>/.
var attachmentEnvNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func validEnvAttachmentName(name string) bool {
	if name == "." || name == ".." || !strings.HasSuffix(strings.ToLower(name), ".env") {
		return false
	}
	return attachmentEnvNameRe.MatchString(name)
}

// ValidModuleName reports whether name is a safe module identifier and file
// name under modules/.
func ValidModuleName(name string) bool {
	return moduleNameRe.MatchString(name)
}

// Document returns the composed declarative config: hosts, public key metadata,
// module config, schemaVersion, and revision. It is the same logical document
// whether it is stored as one file or split; no secrets or runtime state.
func (s *Store) Document() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, _ := json.MarshalIndent(s.state, "", "  ")
	return data
}

// ConfigFiles returns the editable declarative files and the current revision:
// hosts.json, keys.json, and one modules/<name>.json per configured module. The
// manifest (state.json) is controller-managed and not included.
func (s *Store) ConfigFiles() (int, map[string]json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files := s.declarativeFilesLocked()
	delete(files, stateFile)
	return s.state.Revision, files
}

// DeclarativeFiles returns every declarative file, including the state.json
// manifest, for exports and backups. It contains no secrets.
func (s *Store) DeclarativeFiles() map[string]json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.declarativeFilesLocked()
}

func (s *Store) declarativeFilesLocked() map[string]json.RawMessage {
	files := make(map[string]json.RawMessage, len(s.state.Config)+3)
	manifest, _ := json.MarshalIndent(manifestState{
		SchemaVersion: s.state.SchemaVersion,
		Revision:      s.state.Revision,
	}, "", "  ")
	files[stateFile] = manifest
	hosts, _ := json.MarshalIndent(s.state.Hosts, "", "  ")
	files[hostsFile] = hosts
	keys, _ := json.MarshalIndent(s.state.Keys, "", "  ")
	files[keysFile] = keys
	for name, raw := range s.state.Config {
		files[path.Join(modulesDir, name+".json")] = prettyJSON(raw)
	}
	for rel, content := range s.state.Attachments {
		files[rel] = []byte(content)
	}
	return files
}

// ApplyDocument replaces the declarative state with a validated document. The
// submitted revision must match the current one. Secrets and runtime entries for
// hosts or keys that are no longer in the document are pruned.
func (s *Store) ApplyDocument(raw json.RawMessage) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var doc diskState
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("unexpected trailing data")
	}
	if doc.SchemaVersion != StateVersion {
		return nil, fmt.Errorf("schemaVersion must be %d", StateVersion)
	}
	if doc.Revision != s.state.Revision {
		return nil, ErrRevision
	}

	// Older clients do not know about attachments. An absent or null field keeps
	// the current files; an explicit object replaces them.
	var head struct {
		Attachments json.RawMessage `json:"attachments"`
	}
	_ = json.Unmarshal(raw, &head)
	preserveAttachments := len(bytes.TrimSpace(head.Attachments)) == 0 || string(bytes.TrimSpace(head.Attachments)) == "null"

	if doc.Hosts == nil {
		doc.Hosts = []hostRecord{}
	}
	if doc.Keys == nil {
		doc.Keys = []keyRecord{}
	}
	if doc.Config == nil {
		doc.Config = map[string]json.RawMessage{}
	}
	if doc.Attachments == nil {
		if preserveAttachments {
			doc.Attachments = s.state.Attachments
		} else {
			doc.Attachments = map[string]string{}
		}
	}
	now := timestamp()
	for i := range doc.Hosts {
		h := &doc.Hosts[i]
		h.Name = strings.TrimSpace(h.Name)
		h.Address = normalizeAddress(h.Address)
		h.Username = strings.TrimSpace(h.Username)
		h.AuthMethod = strings.TrimSpace(h.AuthMethod)
		h.KeyID = strings.TrimSpace(h.KeyID)
		h.GroupName = strings.TrimSpace(h.GroupName)
		if h.ID == "" {
			h.ID = newID()
		}
		if h.Port == 0 {
			h.Port = 22
		}
		if h.AuthMethod == "" {
			h.AuthMethod = "key"
		}
		if h.Tags == nil {
			h.Tags = []string{}
		}
		for j := range h.Tags {
			h.Tags[j] = strings.TrimSpace(h.Tags[j])
		}
		if h.CreatedAt == "" {
			h.CreatedAt = now
		}
		if h.UpdatedAt == "" {
			h.UpdatedAt = now
		}
	}
	for i := range doc.Keys {
		k := &doc.Keys[i]
		k.Name = strings.TrimSpace(k.Name)
		k.Type = strings.TrimSpace(k.Type)
		k.PublicKey = strings.TrimSpace(k.PublicKey)
		if k.ID == "" {
			k.ID = newID()
		}
		if k.CreatedAt == "" {
			k.CreatedAt = now
		}
	}

	old := s.state
	oldVault := s.vault
	oldRuntime := s.runtime
	s.state = doc
	s.pruneOrphansLocked()
	if err := s.validateLocked(); err != nil {
		s.state = old
		s.vault = oldVault
		s.runtime = oldRuntime
		return nil, err
	}
	if err := s.saveStateAndVaultLocked(old); err != nil {
		s.state = old
		s.vault = oldVault
		s.runtime = oldRuntime
		return nil, err
	}
	// Runtime state for removed hosts is harmless to leave on disk, but pruning
	// it keeps runtime.json from growing forever.
	if err := s.saveRuntimeLocked(); err != nil {
		return nil, err
	}
	data, _ := json.MarshalIndent(s.state, "", "  ")
	return data, nil
}

// pruneOrphansLocked drops vault entries and runtime status for hosts or keys
// that are no longer in the document. It assumes s.state is already the new
// document.
func (s *Store) pruneOrphansLocked() {
	hostIDs := make(map[string]bool, len(s.state.Hosts))
	for _, h := range s.state.Hosts {
		hostIDs[h.ID] = true
	}
	keyIDs := make(map[string]bool, len(s.state.Keys))
	for _, k := range s.state.Keys {
		keyIDs[k.ID] = true
	}

	vault := s.vault
	vault.Keys = make(map[string]string, len(s.vault.Keys))
	for id, enc := range s.vault.Keys {
		if keyIDs[id] {
			vault.Keys[id] = enc
		}
	}
	vault.Credentials = make(map[string]HostCredentials, len(s.vault.Credentials))
	for id, creds := range s.vault.Credentials {
		if hostIDs[id] {
			vault.Credentials[id] = creds
		}
	}
	s.vault = vault

	runtime := s.runtime
	runtime.Hosts = make(map[string]HostRuntime, len(s.runtime.Hosts))
	for id, rt := range s.runtime.Hosts {
		if hostIDs[id] {
			runtime.Hosts[id] = rt
		}
	}
	s.runtime = runtime
}
