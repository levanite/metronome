package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	StateVersion   = 3
	VaultVersion   = 1
	RuntimeVersion = 1
)

// maxAttachmentBytes caps one declarative attachment (for example a Compose
// file or an env file) so a bad write cannot exhaust the data directory.
const maxAttachmentBytes = 1 << 20

// Declarative config is split across files so each concern can be edited on its
// own; state.json is the manifest and controller-managed revision. Vault and
// runtime stay separate because they are not hand-edited.
const (
	stateFile   = "state.json"
	hostsFile   = "hosts.json"
	keysFile    = "keys.json"
	modulesDir  = "modules"
	vaultFile   = "vault.json"
	runtimeFile = "runtime.json"
	auditFile   = "audit.log"
	txnFileName = "state.txn.json"
	lockFile    = "state.lock"
)

// ErrConflict signals a uniqueness violation (e.g. duplicate host name).
var ErrConflict = errors.New("already exists")

// ErrRevision means the submitted document was based on an older revision.
var ErrRevision = errors.New("config revision is stale")

type diskState struct {
	SchemaVersion int                        `json:"schemaVersion"`
	Revision      int                        `json:"revision"`
	Hosts         []hostRecord               `json:"hosts"`
	Keys          []keyRecord                `json:"keys"`
	Config        map[string]json.RawMessage `json:"config"`
	// Attachments are module-owned declarative files, keyed by a safe relative
	// path such as stacks/<id>/compose.yaml. They are written through the same
	// journal as the JSON config.
	Attachments map[string]string `json:"attachments,omitempty"`
}

// manifestState is what state.json stores: only controller-managed fields.
type manifestState struct {
	SchemaVersion int `json:"schemaVersion"`
	Revision      int `json:"revision"`
}

type runtimeState struct {
	Version int                    `json:"version"`
	Hosts   map[string]HostRuntime `json:"hosts,omitempty"`
}

// txnFile makes a multi-file commit recoverable across a crash. Files are keyed
// by slash-separated paths relative to the data directory; Remove lists module
// files dropped by the new state. The legacy State/Vault pair is still replayed
// so an upgrade cannot strand a half-applied v2 journal.
type txnFile struct {
	Files       map[string]json.RawMessage `json:"files,omitempty"`
	Attachments map[string]string          `json:"attachments,omitempty"`
	Remove      []string                   `json:"remove,omitempty"`
	State       json.RawMessage            `json:"state,omitempty"`
	Vault       json.RawMessage            `json:"vault,omitempty"`
}

// Store is a small, dependency-free JSON-backed store. Declarative config is
// split across state.json (manifest), hosts.json, keys.json, and modules/;
// vault.json holds encrypted secrets and runtime.json holds probe results.
// Writes are serialized and every declarative file plus the vault is written
// through one journal so a crash cannot leave them from mixed revisions.
type Store struct {
	mu          sync.Mutex
	path        string
	dir         string
	modulesPath string
	vaultPath   string
	runtimePath string
	auditPath   string
	txnPath     string
	lockPath    string
	lock        *os.File
	state       diskState
	vault       vaultState
	runtime     runtimeState
	auditSeq    int
}

func Open(path string) (*Store, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	modulesPath := filepath.Join(dir, modulesDir)
	if err := os.MkdirAll(modulesPath, 0o700); err != nil {
		return nil, err
	}

	s := &Store{
		path:        path,
		dir:         dir,
		modulesPath: modulesPath,
		vaultPath:   filepath.Join(dir, vaultFile),
		runtimePath: filepath.Join(dir, runtimeFile),
		auditPath:   filepath.Join(dir, auditFile),
		txnPath:     filepath.Join(dir, txnFileName),
		lockPath:    filepath.Join(dir, lockFile),
		state: diskState{
			SchemaVersion: StateVersion,
			Hosts:         []hostRecord{},
			Keys:          []keyRecord{},
			Config:        map[string]json.RawMessage{},
			Attachments:   map[string]string{},
		},
		vault: vaultState{
			Version:     VaultVersion,
			Keys:        map[string]string{},
			Credentials: map[string]HostCredentials{},
			Secrets:     map[string]string{},
		},
		runtime: runtimeState{Version: RuntimeVersion, Hosts: map[string]HostRuntime{}},
	}

	// One process per data directory: two instances sharing a volume would
	// overwrite each other's state and vault.
	lock, err := os.OpenFile(s.lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	locked, err := tryLock(lock)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	if !locked {
		_ = lock.Close()
		return nil, fmt.Errorf("%s is in use by another instance", s.lockPath)
	}
	s.lock = lock
	ok := false
	defer func() {
		if !ok {
			s.releaseLock()
		}
	}()

	if err := s.recoverTxn(); err != nil {
		return nil, err
	}

	stateExists := true
	migrate := false
	stateComplete := true
	if data, err := os.ReadFile(s.path); err == nil {
		var manifest manifestState
		if err := json.Unmarshal(data, &manifest); err != nil {
			return nil, fmt.Errorf("state.json: %w", err)
		}
		switch manifest.SchemaVersion {
		case StateVersion:
			s.state.SchemaVersion = manifest.SchemaVersion
			s.state.Revision = manifest.Revision
			complete, err := s.loadSplitLocked()
			if err != nil {
				return nil, err
			}
			stateComplete = complete
		case 2:
			// Upgrade the old monolithic document to split files on first open.
			var loaded diskState
			if err := json.Unmarshal(data, &loaded); err != nil {
				return nil, fmt.Errorf("state.json: %w", err)
			}
			loaded.SchemaVersion = StateVersion
			s.state = loaded
			migrate = true
		default:
			return nil, fmt.Errorf("state.json: schemaVersion %d is not supported (want %d)", manifest.SchemaVersion, StateVersion)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		stateExists = false
	} else {
		return nil, err
	}

	vaultExists := true
	if data, err := os.ReadFile(s.vaultPath); err == nil {
		var loaded vaultState
		if err := json.Unmarshal(data, &loaded); err != nil {
			return nil, fmt.Errorf("vault.json: %w", err)
		}
		if loaded.Version != 0 && loaded.Version != VaultVersion {
			return nil, fmt.Errorf("vault.json: version %d is not supported (want %d)", loaded.Version, VaultVersion)
		}
		s.vault = loaded
	} else if errors.Is(err, os.ErrNotExist) {
		vaultExists = false
	} else {
		return nil, err
	}

	runtimeExists := true
	if data, err := os.ReadFile(s.runtimePath); err == nil {
		var loaded runtimeState
		if err := json.Unmarshal(data, &loaded); err != nil {
			return nil, fmt.Errorf("runtime.json: %w", err)
		}
		if loaded.Version != 0 && loaded.Version != RuntimeVersion {
			return nil, fmt.Errorf("runtime.json: version %d is not supported (want %d)", loaded.Version, RuntimeVersion)
		}
		s.runtime = loaded
	} else if errors.Is(err, os.ErrNotExist) {
		runtimeExists = false
	} else {
		return nil, err
	}

	s.normalizeLocked()
	if err := s.validateLocked(); err != nil {
		return nil, err
	}
	if !stateExists {
		if err := s.saveStateLocked(diskState{}); err != nil {
			return nil, err
		}
	} else if migrate || !stateComplete {
		// Write the split layout after validation so a failed migration leaves the
		// old document untouched.
		if err := s.persistLocked(diskState{}, false); err != nil {
			return nil, err
		}
	}
	if !vaultExists {
		if err := s.saveVaultLocked(); err != nil {
			return nil, err
		}
	}
	if !runtimeExists {
		if err := s.saveRuntimeLocked(); err != nil {
			return nil, err
		}
	}

	s.auditSeq = auditSeqFromFile(s.auditPath + ".1")
	if seq := auditSeqFromFile(s.auditPath); seq > s.auditSeq {
		s.auditSeq = seq
	}
	ok = true
	return s, nil
}

// loadSplitLocked fills hosts, keys, and per-module config from the split files.
// It reports whether hosts.json and keys.json were both present so Open can
// materialise missing defaults.
func (s *Store) loadSplitLocked() (bool, error) {
	complete := true
	if data, err := os.ReadFile(filepath.Join(s.dir, hostsFile)); err == nil {
		var hosts []hostRecord
		if err := json.Unmarshal(data, &hosts); err != nil {
			return false, fmt.Errorf("hosts.json: %w", err)
		}
		s.state.Hosts = hosts
	} else if errors.Is(err, os.ErrNotExist) {
		complete = false
	} else {
		return false, err
	}

	if data, err := os.ReadFile(filepath.Join(s.dir, keysFile)); err == nil {
		var keys []keyRecord
		if err := json.Unmarshal(data, &keys); err != nil {
			return false, fmt.Errorf("keys.json: %w", err)
		}
		s.state.Keys = keys
	} else if errors.Is(err, os.ErrNotExist) {
		complete = false
	} else {
		return false, err
	}

	entries, err := os.ReadDir(s.modulesPath)
	if errors.Is(err, os.ErrNotExist) {
		return complete, nil
	}
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if !moduleNameRe.MatchString(name) {
			return false, fmt.Errorf("modules/%s: invalid module file name", entry.Name())
		}
		data, err := os.ReadFile(filepath.Join(s.modulesPath, entry.Name()))
		if err != nil {
			return false, err
		}
		if !json.Valid(data) {
			return false, fmt.Errorf("modules/%s: invalid JSON", entry.Name())
		}
		s.state.Config[name] = data
	}
	if err := s.loadAttachmentsLocked(); err != nil {
		return false, err
	}
	return complete, nil
}

// loadAttachmentsLocked reads module-owned declarative files from the stacks
// folder. Files that do not match the managed layout are ignored so a stray
// editor file does not stop the controller.
func (s *Store) loadAttachmentsLocked() error {
	for _, root := range []string{"stacks"} {
		base := filepath.Join(s.dir, root)
		entries, err := os.ReadDir(base)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			dir := filepath.Join(base, entry.Name())
			files, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			for _, file := range files {
				if file.IsDir() || file.Type()&os.ModeSymlink != 0 {
					continue
				}
				rel := root + "/" + entry.Name() + "/" + file.Name()
				if !validAttachmentPath(rel) {
					continue
				}
				info, err := file.Info()
				if err != nil {
					return err
				}
				if info.Size() > maxAttachmentBytes {
					return fmt.Errorf("%s: file is too large", rel)
				}
				data, err := os.ReadFile(filepath.Join(dir, file.Name()))
				if err != nil {
					return err
				}
				s.state.Attachments[rel] = string(data)
			}
		}
	}
	return nil
}

// Close releases the data-directory lock. The in-memory state is already
// persisted; closing only allows another process to open the directory.
func (s *Store) Close() error {
	return s.releaseLock()
}

func (s *Store) releaseLock() error {
	if s.lock == nil {
		return nil
	}
	unlockFile(s.lock)
	err := s.lock.Close()
	s.lock = nil
	return err
}

func (s *Store) normalizeLocked() {
	if s.state.Hosts == nil {
		s.state.Hosts = []hostRecord{}
	}
	if s.state.Keys == nil {
		s.state.Keys = []keyRecord{}
	}
	if s.state.Config == nil {
		s.state.Config = map[string]json.RawMessage{}
	}
	if s.state.Attachments == nil {
		s.state.Attachments = map[string]string{}
	}
	for i := range s.state.Hosts {
		if s.state.Hosts[i].Tags == nil {
			s.state.Hosts[i].Tags = []string{}
		}
	}
	if s.vault.Version == 0 {
		s.vault.Version = VaultVersion
	}
	if s.vault.Keys == nil {
		s.vault.Keys = map[string]string{}
	}
	if s.vault.Credentials == nil {
		s.vault.Credentials = map[string]HostCredentials{}
	}
	if s.vault.Secrets == nil {
		s.vault.Secrets = map[string]string{}
	}
	if s.runtime.Version == 0 {
		s.runtime.Version = RuntimeVersion
	}
	if s.runtime.Hosts == nil {
		s.runtime.Hosts = map[string]HostRuntime{}
	}
}

func (s *Store) validateLocked() error {
	if s.state.SchemaVersion != StateVersion {
		return fmt.Errorf("state.json: schemaVersion %d is not supported (want %d)", s.state.SchemaVersion, StateVersion)
	}

	hostIDs := map[string]bool{}
	hostNames := map[string]bool{}
	for _, h := range s.state.Hosts {
		if h.ID == "" {
			return errors.New("state.json: host id is required")
		}
		if hostIDs[h.ID] {
			return fmt.Errorf("state.json: duplicate host id %q", h.ID)
		}
		hostIDs[h.ID] = true
		if strings.TrimSpace(h.Name) == "" {
			return errors.New("state.json: host name is required")
		}
		name := strings.ToLower(h.Name)
		if hostNames[name] {
			return fmt.Errorf("state.json: duplicate host name %q", h.Name)
		}
		hostNames[name] = true
		if h.Port < 1 || h.Port > 65535 {
			return fmt.Errorf("state.json: host %q has invalid port %d", h.Name, h.Port)
		}
		if strings.TrimSpace(h.Address) == "" {
			return fmt.Errorf("state.json: host %q has no address", h.Name)
		}
		if strings.TrimSpace(h.Username) == "" {
			return fmt.Errorf("state.json: host %q has no username", h.Name)
		}
		if h.AuthMethod != "key" && h.AuthMethod != "password" {
			return fmt.Errorf("state.json: host %q has invalid authMethod %q", h.Name, h.AuthMethod)
		}
	}

	keyIDs := map[string]bool{}
	for _, k := range s.state.Keys {
		if k.ID == "" {
			return errors.New("state.json: key id is required")
		}
		if keyIDs[k.ID] {
			return fmt.Errorf("state.json: duplicate key id %q", k.ID)
		}
		keyIDs[k.ID] = true
		if k.PublicKey == "" {
			return fmt.Errorf("state.json: key %q has no public key", k.ID)
		}
		if s.vault.Keys[k.ID] == "" {
			return fmt.Errorf("vault.json: missing private key for %q", k.ID)
		}
	}
	for _, h := range s.state.Hosts {
		if h.KeyID != "" && !keyIDs[h.KeyID] {
			return fmt.Errorf("state.json: host %q references unknown key %q", h.Name, h.KeyID)
		}
	}

	for name, raw := range s.state.Config {
		if !moduleNameRe.MatchString(name) {
			return fmt.Errorf("module config %q: invalid name", name)
		}
		if !json.Valid(raw) {
			return fmt.Errorf("module config %q is not valid JSON", name)
		}
	}
	for path, content := range s.state.Attachments {
		if !validAttachmentPath(path) {
			return fmt.Errorf("attachment %q: invalid path", path)
		}
		if len(content) > maxAttachmentBytes {
			return fmt.Errorf("attachment %q is too large", path)
		}
	}

	if s.vault.Salt != "" {
		salt, err := hex.DecodeString(s.vault.Salt)
		if err != nil || len(salt) != 16 {
			return errors.New("vault.json: invalid salt")
		}
	}
	return nil
}

// --- persistence ----------------------------------------------------------

// saveStateLocked advances the revision and persists only the files that
// changed since old. Untouched files are left on disk as they are.
func (s *Store) saveStateLocked(old diskState) error {
	s.state.Revision++
	return s.persistLocked(old, false)
}

// saveStateAndVaultLocked advances the revision and persists the changed files
// plus vault.json through one journal, so a crash cannot leave them from
// different revisions.
func (s *Store) saveStateAndVaultLocked(old diskState) error {
	s.state.Revision++
	return s.persistLocked(old, true)
}

func (s *Store) saveVaultLocked() error {
	return writeJSONAtomic(s.vaultPath, s.vault)
}

func (s *Store) saveRuntimeLocked() error {
	return writeJSONAtomic(s.runtimePath, s.runtime)
}

// persistLocked writes the files that differ from old (plus vault.json when
// asked) as one transaction. Only changed files are touched, so editing one
// module does not rewrite hosts.json or another module's file. The manifest is
// always written because the revision advances.
func (s *Store) persistLocked(old diskState, includeVault bool) error {
	if err := os.MkdirAll(s.modulesPath, 0o700); err != nil {
		return err
	}

	files := make(map[string]json.RawMessage, 4)
	attachments := make(map[string]string)
	manifest, err := json.MarshalIndent(manifestState{
		SchemaVersion: s.state.SchemaVersion,
		Revision:      s.state.Revision,
	}, "", "  ")
	if err != nil {
		return err
	}
	files[stateFile] = manifest

	if !reflect.DeepEqual(old.Hosts, s.state.Hosts) {
		hosts, err := json.MarshalIndent(s.state.Hosts, "", "  ")
		if err != nil {
			return err
		}
		files[hostsFile] = hosts
	}
	if !reflect.DeepEqual(old.Keys, s.state.Keys) {
		keys, err := json.MarshalIndent(s.state.Keys, "", "  ")
		if err != nil {
			return err
		}
		files[keysFile] = keys
	}

	for name, raw := range s.state.Config {
		if !moduleNameRe.MatchString(name) {
			return fmt.Errorf("module config %q: invalid name", name)
		}
		if prev, ok := old.Config[name]; ok && bytes.Equal(prev, raw) {
			continue
		}
		files[path.Join(modulesDir, name+".json")] = prettyJSON(raw)
	}

	for rel, content := range s.state.Attachments {
		if !validAttachmentPath(rel) {
			return fmt.Errorf("attachment %q: invalid path", rel)
		}
		if prev, ok := old.Attachments[rel]; ok && prev == content {
			continue
		}
		attachments[rel] = content
	}

	var remove []string
	for name := range old.Config {
		if _, keep := s.state.Config[name]; keep || !moduleNameRe.MatchString(name) {
			continue
		}
		remove = append(remove, path.Join(modulesDir, name+".json"))
	}
	for rel := range old.Attachments {
		if _, keep := s.state.Attachments[rel]; !keep {
			remove = append(remove, rel)
		}
	}
	sort.Strings(remove)

	if includeVault {
		vault, err := json.MarshalIndent(s.vault, "", "  ")
		if err != nil {
			return err
		}
		files[vaultFile] = vault
	}

	txnData, err := json.Marshal(txnFile{Files: files, Attachments: attachments, Remove: remove})
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.txnPath, txnData); err != nil {
		return err
	}
	if err := applyFiles(s.dir, files, attachments, remove); err != nil {
		return err
	}
	return os.Remove(s.txnPath)
}

// validRelFile limits journal paths to files the store owns, so a tampered
func applyFiles(dir string, files map[string]json.RawMessage, attachments map[string]string, remove []string) error {
	for rel, raw := range files {
		if !validRelFile(rel) {
			return fmt.Errorf("transaction contains invalid path %q", rel)
		}
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := writeFileAtomic(target, raw); err != nil {
			return err
		}
	}
	for rel, content := range attachments {
		if !validRelFile(rel) {
			return fmt.Errorf("transaction contains invalid path %q", rel)
		}
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := writeFileAtomic(target, []byte(content)); err != nil {
			return err
		}
	}
	for _, rel := range remove {
		if !validRelFile(rel) {
			return fmt.Errorf("transaction contains invalid path %q", rel)
		}
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// validRelFile limits journal paths to files the store owns, so a tampered
// journal cannot write outside the data directory.
func validRelFile(rel string) bool {
	switch rel {
	case stateFile, hostsFile, keysFile, vaultFile:
		return true
	}
	if validAttachmentPath(rel) {
		return true
	}
	if !strings.HasPrefix(rel, modulesDir+"/") {
		return false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(rel, modulesDir+"/"), ".json")
	return moduleNameRe.MatchString(name)
}

// validAttachmentPath limits module-owned declarative files to the folders the
// store knows how to manage.
func validAttachmentPath(rel string) bool {
	parts := strings.Split(rel, "/")
	if len(parts) != 3 || !moduleNameRe.MatchString(parts[1]) {
		return false
	}
	switch parts[0] {
	case "stacks":
		return parts[2] == "compose.yaml" || validEnvAttachmentName(parts[2])
	}
	return false
}

// ValidAttachmentPath reports whether rel is a declarative attachment path the
// store owns.
func ValidAttachmentPath(rel string) bool {
	return validAttachmentPath(rel)
}

func prettyJSON(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return raw
	}
	return buf.Bytes()
}

func (s *Store) cloneStateLocked() diskState {
	next := s.state
	next.Hosts = slices.Clone(s.state.Hosts)
	for i := range next.Hosts {
		next.Hosts[i].Tags = slices.Clone(s.state.Hosts[i].Tags)
	}
	next.Keys = slices.Clone(s.state.Keys)
	next.Config = make(map[string]json.RawMessage, len(s.state.Config))
	for k, v := range s.state.Config {
		next.Config[k] = append(json.RawMessage(nil), v...)
	}
	next.Attachments = maps.Clone(s.state.Attachments)
	return next
}

func (s *Store) cloneVaultLocked() vaultState {
	next := s.vault
	next.Keys = maps.Clone(s.vault.Keys)
	next.Credentials = maps.Clone(s.vault.Credentials)
	next.Secrets = maps.Clone(s.vault.Secrets)
	return next
}

func (s *Store) cloneRuntimeLocked() runtimeState {
	next := s.runtime
	next.Hosts = make(map[string]HostRuntime, len(s.runtime.Hosts))
	for k, v := range s.runtime.Hosts {
		if v.LatencyMs != nil {
			latency := *v.LatencyMs
			v.LatencyMs = &latency
		}
		next.Hosts[k] = v
	}
	return next
}

// commitStateLocked swaps in a candidate document, validates it, and persists
// it. Memory is restored on any failure so a 500 never leaves a phantom change.
func (s *Store) commitStateLocked(next diskState, nextVault *vaultState) error {
	oldState, oldVault := s.state, s.vault
	s.state = next
	if nextVault != nil {
		s.vault = *nextVault
	}
	if err := s.validateLocked(); err != nil {
		s.state, s.vault = oldState, oldVault
		return err
	}
	var err error
	if nextVault != nil {
		err = s.saveStateAndVaultLocked(oldState)
	} else {
		err = s.saveStateLocked(oldState)
	}
	if err != nil {
		s.state, s.vault = oldState, oldVault
	}
	return err
}

func (s *Store) commitVaultLocked(next vaultState) error {
	old := s.vault
	s.vault = next
	if err := s.saveVaultLocked(); err != nil {
		s.vault = old
		return err
	}
	return nil
}

func (s *Store) commitRuntimeLocked(next runtimeState) error {
	old := s.runtime
	s.runtime = next
	if err := s.saveRuntimeLocked(); err != nil {
		s.runtime = old
		return err
	}
	return nil
}

func (s *Store) recoverTxn() error {
	data, err := os.ReadFile(s.txnPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var txn txnFile
	if err := json.Unmarshal(data, &txn); err != nil {
		return fmt.Errorf("recover state transaction: %w", err)
	}
	if err := applyFiles(s.dir, txn.Files, txn.Attachments, txn.Remove); err != nil {
		return err
	}
	// Legacy v2 journal: replay the monolithic pair, then let Open migrate it.
	if len(txn.State) > 0 {
		if err := writeFileAtomic(s.path, txn.State); err != nil {
			return err
		}
	}
	if len(txn.Vault) > 0 {
		if err := writeFileAtomic(s.vaultPath, txn.Vault); err != nil {
			return err
		}
	}
	return os.Remove(s.txnPath)
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	// Best effort: make the rename durable too. Some filesystems reject dir sync.
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

// --- helpers --------------------------------------------------------------

func timestamp() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
