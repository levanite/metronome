package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	StateVersion   = 2
	VaultVersion   = 1
	RuntimeVersion = 1
)

// Audit files rotate at 10 MiB. ListAudit reads the tail of both files, which
// is enough for the UI's capped page without parsing the whole history.
var auditRotateBytes int64 = 10 << 20

const auditTailBytes int64 = 1 << 20

// ErrConflict signals a uniqueness violation (e.g. duplicate host name).
var ErrConflict = errors.New("already exists")

// ErrRevision means the submitted document was based on an older revision.
var ErrRevision = errors.New("config revision is stale")

// Host is the API shape: declarative fields plus runtime state and flags derived
// from the vault.
type Host struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Address         string   `json:"address"`
	Port            int      `json:"port"`
	Username        string   `json:"username"`
	AuthMethod      string   `json:"authMethod"`
	KeyID           string   `json:"keyId,omitempty"`
	GroupName       string   `json:"groupName,omitempty"`
	Tags            []string `json:"tags"`
	HasSSHPassword  bool     `json:"hasSshPassword"`
	HasSudoPassword bool     `json:"hasSudoPassword"`
	Status          string   `json:"status"`
	LatencyMs       *int     `json:"latencyMs"`
	StatusDetail    string   `json:"statusDetail,omitempty"`
	Distro          string   `json:"distro,omitempty"`
	DistroName      string   `json:"distroName,omitempty"`
	CheckedAt       string   `json:"checkedAt,omitempty"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
}

// HostPatch uses pointers so "field absent" is distinct from "set to empty".
type HostPatch struct {
	Name       *string
	Address    *string
	Port       *int
	Username   *string
	AuthMethod *string
	KeyID      *string
	GroupName  *string
	Tags       *[]string
}

type KeyRecord struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	PublicKey     string `json:"publicKey"`
	Comment       string `json:"comment,omitempty"`
	PrivateKeyEnc string `json:"privateKeyEnc"` // vault ciphertext, never stored in state.json
	CreatedAt     string `json:"createdAt"`
}

// PublicKey is the only key shape handlers may return: it omits private material.
type PublicKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	PublicKey string `json:"publicKey"`
	Comment   string `json:"comment,omitempty"`
	CreatedAt string `json:"createdAt"`
}

func (k KeyRecord) Public() PublicKey {
	return PublicKey{
		ID:        k.ID,
		Name:      k.Name,
		Type:      k.Type,
		PublicKey: k.PublicKey,
		Comment:   k.Comment,
		CreatedAt: k.CreatedAt,
	}
}

type AuditEntry struct {
	ID     int    `json:"id"`
	TS     string `json:"ts"`
	Actor  string `json:"actor"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type HostCredentials struct {
	SSHPasswordEnc  string `json:"sshPasswordEnc,omitempty"`
	SudoPasswordEnc string `json:"sudoPasswordEnc,omitempty"`
}

// hostRecord is what state.json stores.
type hostRecord struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthMethod string   `json:"authMethod"`
	KeyID      string   `json:"keyId,omitempty"`
	GroupName  string   `json:"groupName,omitempty"`
	Tags       []string `json:"tags"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
}

// keyRecord is what state.json stores; private material lives in vault.json.
type keyRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	PublicKey string `json:"publicKey"`
	Comment   string `json:"comment,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// HostRuntime is what runtime.json stores.
type HostRuntime struct {
	Status       string `json:"status,omitempty"`
	LatencyMs    *int   `json:"latencyMs,omitempty"`
	StatusDetail string `json:"statusDetail,omitempty"`
	Distro       string `json:"distro,omitempty"`
	DistroName   string `json:"distroName,omitempty"`
	CheckedAt    string `json:"checkedAt,omitempty"`
}

type diskState struct {
	SchemaVersion int                        `json:"schemaVersion"`
	Revision      int                        `json:"revision"`
	Hosts         []hostRecord               `json:"hosts"`
	Keys          []keyRecord                `json:"keys"`
	Config        map[string]json.RawMessage `json:"config"`
}

type vaultState struct {
	Version     int                        `json:"version"`
	Salt        string                     `json:"salt,omitempty"`
	Verifier    string                     `json:"verifier,omitempty"`
	Keys        map[string]string          `json:"keys,omitempty"`
	Credentials map[string]HostCredentials `json:"credentials,omitempty"`
}

type runtimeState struct {
	Version int                    `json:"version"`
	Hosts   map[string]HostRuntime `json:"hosts,omitempty"`
}

// txnFile makes the state.json + vault.json pair recoverable across a crash.
type txnFile struct {
	State json.RawMessage `json:"state"`
	Vault json.RawMessage `json:"vault"`
}

// Store is a small, dependency-free JSON-backed store. state.json is the
// declarative config, vault.json holds encrypted secrets, and runtime.json holds
// probe results. Writes are serialized; state+vault are written through a
// journal so they cannot drift apart.
type Store struct {
	mu          sync.Mutex
	path        string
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

	s := &Store{
		path:        path,
		vaultPath:   filepath.Join(dir, "vault.json"),
		runtimePath: filepath.Join(dir, "runtime.json"),
		auditPath:   filepath.Join(dir, "audit.log"),
		txnPath:     filepath.Join(dir, "state.txn.json"),
		lockPath:    filepath.Join(dir, "state.lock"),
		state: diskState{
			SchemaVersion: StateVersion,
			Hosts:         []hostRecord{},
			Keys:          []keyRecord{},
			Config:        map[string]json.RawMessage{},
		},
		vault: vaultState{
			Version:     VaultVersion,
			Keys:        map[string]string{},
			Credentials: map[string]HostCredentials{},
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
	if data, err := os.ReadFile(s.path); err == nil {
		var loaded diskState
		if err := json.Unmarshal(data, &loaded); err != nil {
			return nil, fmt.Errorf("state.json: %w", err)
		}
		if loaded.SchemaVersion != StateVersion {
			return nil, fmt.Errorf("state.json: schemaVersion %d is not supported (want %d); run the one-off migration", loaded.SchemaVersion, StateVersion)
		}
		s.state = loaded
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
		if err := s.saveStateLocked(); err != nil {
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

	if s.vault.Salt != "" {
		salt, err := hex.DecodeString(s.vault.Salt)
		if err != nil || len(salt) != 16 {
			return errors.New("vault.json: invalid salt")
		}
	}
	return nil
}

// --- persistence ----------------------------------------------------------

func (s *Store) saveStateLocked() error {
	s.state.Revision++
	return writeJSONAtomic(s.path, s.state)
}

func (s *Store) saveVaultLocked() error {
	return writeJSONAtomic(s.vaultPath, s.vault)
}

func (s *Store) saveRuntimeLocked() error {
	return writeJSONAtomic(s.runtimePath, s.runtime)
}

// saveStateAndVaultLocked writes both files through a journal so a crash cannot
// leave state.json and vault.json from different revisions.
func (s *Store) saveStateAndVaultLocked() error {
	s.state.Revision++
	stateData, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	vaultData, err := json.MarshalIndent(s.vault, "", "  ")
	if err != nil {
		return err
	}
	txnData, err := json.Marshal(txnFile{State: stateData, Vault: vaultData})
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.txnPath, txnData); err != nil {
		return err
	}
	if err := writeFileAtomic(s.path, stateData); err != nil {
		return err
	}
	if err := writeFileAtomic(s.vaultPath, vaultData); err != nil {
		return err
	}
	return os.Remove(s.txnPath)
}

func (s *Store) cloneStateLocked() diskState {
	next := s.state
	next.Hosts = append([]hostRecord(nil), s.state.Hosts...)
	for i := range next.Hosts {
		next.Hosts[i].Tags = append([]string(nil), s.state.Hosts[i].Tags...)
	}
	next.Keys = append([]keyRecord(nil), s.state.Keys...)
	next.Config = make(map[string]json.RawMessage, len(s.state.Config))
	for k, v := range s.state.Config {
		next.Config[k] = append(json.RawMessage(nil), v...)
	}
	return next
}

func (s *Store) cloneVaultLocked() vaultState {
	next := s.vault
	next.Keys = make(map[string]string, len(s.vault.Keys))
	for k, v := range s.vault.Keys {
		next.Keys[k] = v
	}
	next.Credentials = make(map[string]HostCredentials, len(s.vault.Credentials))
	for k, v := range s.vault.Credentials {
		next.Credentials[k] = v
	}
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
		err = s.saveStateAndVaultLocked()
	} else {
		err = s.saveStateLocked()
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
	if err := writeFileAtomic(s.path, txn.State); err != nil {
		return err
	}
	if err := writeFileAtomic(s.vaultPath, txn.Vault); err != nil {
		return err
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

// Document returns state.json exactly as stored: hosts, public key metadata,
// module config, schemaVersion, and revision. No secrets or runtime state.
func (s *Store) Document() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, _ := json.MarshalIndent(s.state, "", "  ")
	return data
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

	if doc.Hosts == nil {
		doc.Hosts = []hostRecord{}
	}
	if doc.Keys == nil {
		doc.Keys = []keyRecord{}
	}
	if doc.Config == nil {
		doc.Config = map[string]json.RawMessage{}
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
	if err := s.saveStateAndVaultLocked(); err != nil {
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

// --- vault ----------------------------------------------------------------

// VaultSalt returns the salt stored in vault.json. It is empty until the vault
// is initialized for the first time.
func (s *Store) VaultSalt() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vault.Salt
}

func (s *Store) SetVaultSalt(salt string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vault.Salt = salt
	return s.saveVaultLocked()
}

// VaultVerifier returns the ciphertext of a fixed value encrypted with the
// current passphrase. It lets startup prove the passphrase before accepting
// writes under a different key.
func (s *Store) VaultVerifier() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vault.Verifier
}

func (s *Store) SetVaultVerifier(blob string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vault.Verifier = blob
	return s.saveVaultLocked()
}

// VaultCiphertextSamples returns a few stored ciphertexts so a vault created
// before verifiers existed can be checked once and then upgraded.
func (s *Store) VaultCiphertextSamples() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, 8)
	for _, blob := range s.vault.Keys {
		if blob != "" {
			out = append(out, blob)
			if len(out) == 8 {
				return out
			}
		}
	}
	for _, creds := range s.vault.Credentials {
		for _, blob := range []string{creds.SSHPasswordEnc, creds.SudoPasswordEnc} {
			if blob != "" {
				out = append(out, blob)
				if len(out) == 8 {
					return out
				}
			}
		}
	}
	return out
}

// --- hosts ----------------------------------------------------------------

func (s *Store) ListHosts() []Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Host, 0, len(s.state.Hosts))
	for _, h := range s.state.Hosts {
		out = append(out, s.decorateLocked(h))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Store) GetHost(id string) (Host, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.state.Hosts {
		if h.ID == id {
			return s.decorateLocked(h), true
		}
	}
	return Host{}, false
}

func (s *Store) decorateLocked(h hostRecord) Host {
	rt := s.runtime.Hosts[h.ID]
	if rt.Status == "" {
		rt.Status = "unknown"
	}
	creds := s.vault.Credentials[h.ID]
	return Host{
		ID:              h.ID,
		Name:            h.Name,
		Address:         h.Address,
		Port:            h.Port,
		Username:        h.Username,
		AuthMethod:      h.AuthMethod,
		KeyID:           h.KeyID,
		GroupName:       h.GroupName,
		Tags:            append([]string{}, h.Tags...),
		HasSSHPassword:  creds.SSHPasswordEnc != "",
		HasSudoPassword: creds.SudoPasswordEnc != "",
		Status:          rt.Status,
		LatencyMs:       rt.LatencyMs,
		StatusDetail:    rt.StatusDetail,
		Distro:          rt.Distro,
		DistroName:      rt.DistroName,
		CheckedAt:       rt.CheckedAt,
		CreatedAt:       h.CreatedAt,
		UpdatedAt:       h.UpdatedAt,
	}
}

// normalizeAddress stores IPv6 literals without brackets so net.JoinHostPort
// does not double-bracket them; ssh accepts the plain form too.
func normalizeAddress(address string) string {
	address = strings.TrimSpace(address)
	if strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]") {
		address = address[1 : len(address)-1]
	}
	return address
}

func (s *Store) CreateHost(input Host) (Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, h := range s.state.Hosts {
		if strings.EqualFold(h.Name, input.Name) {
			return Host{}, ErrConflict
		}
	}

	now := timestamp()
	h := hostRecord{
		ID:         newID(),
		Name:       input.Name,
		Address:    normalizeAddress(input.Address),
		Port:       input.Port,
		Username:   input.Username,
		AuthMethod: input.AuthMethod,
		KeyID:      input.KeyID,
		GroupName:  input.GroupName,
		Tags:       input.Tags,
		CreatedAt:  now,
		UpdatedAt:  now,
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

	next := s.cloneStateLocked()
	next.Hosts = append(next.Hosts, h)
	if err := s.commitStateLocked(next, nil); err != nil {
		return Host{}, err
	}
	return s.decorateLocked(h), nil
}

func (s *Store) UpdateHost(id string, p HostPatch) (Host, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := s.cloneStateLocked()
	for i := range next.Hosts {
		h := &next.Hosts[i]
		if h.ID != id {
			continue
		}

		if p.Name != nil {
			for _, other := range next.Hosts {
				if other.ID != id && strings.EqualFold(other.Name, *p.Name) {
					return Host{}, true, ErrConflict
				}
			}
			h.Name = *p.Name
		}
		if p.Address != nil {
			h.Address = normalizeAddress(*p.Address)
		}
		if p.Port != nil {
			h.Port = *p.Port
		}
		if p.Username != nil {
			h.Username = *p.Username
		}
		if p.AuthMethod != nil {
			h.AuthMethod = *p.AuthMethod
		}
		if p.KeyID != nil {
			h.KeyID = *p.KeyID
		}
		if p.GroupName != nil {
			h.GroupName = *p.GroupName
		}
		if p.Tags != nil {
			h.Tags = *p.Tags
		}
		h.UpdatedAt = timestamp()

		updated := s.decorateLocked(*h)
		if err := s.commitStateLocked(next, nil); err != nil {
			return Host{}, true, err
		}
		return updated, true, nil
	}
	return Host{}, false, nil
}

func (s *Store) DeleteHost(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	for i := range next.Hosts {
		if next.Hosts[i].ID != id {
			continue
		}
		next.Hosts = append(next.Hosts[:i], next.Hosts[i+1:]...)
		nextVault := s.cloneVaultLocked()
		delete(nextVault.Credentials, id)
		nextRuntime := s.cloneRuntimeLocked()
		delete(nextRuntime.Hosts, id)
		if err := s.commitRuntimeLocked(nextRuntime); err != nil {
			return false, err
		}
		return true, s.commitStateLocked(next, &nextVault)
	}
	return false, nil
}

// SetCredentials stores vault ciphertext for a host. A nil pointer leaves the
// value unchanged; an empty string clears it. Values must already be encrypted.
func (s *Store) SetCredentials(hostID string, sshEnc, sudoEnc *string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	found := false
	for _, h := range s.state.Hosts {
		if h.ID == hostID {
			found = true
			break
		}
	}
	if !found {
		return false, nil
	}

	next := s.cloneVaultLocked()
	creds := next.Credentials[hostID]
	if sshEnc != nil {
		creds.SSHPasswordEnc = *sshEnc
	}
	if sudoEnc != nil {
		creds.SudoPasswordEnc = *sudoEnc
	}
	if creds.SSHPasswordEnc == "" && creds.SudoPasswordEnc == "" {
		delete(next.Credentials, hostID)
	} else {
		next.Credentials[hostID] = creds
	}
	return true, s.commitVaultLocked(next)
}

// GetCredentials returns a host's encrypted credentials for internal use only.
func (s *Store) GetCredentials(hostID string) (HostCredentials, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, ok := s.vault.Credentials[hostID]
	return creds, ok
}

func (s *Store) RecordStatus(id, status string, latencyMs int, detail string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, h := range s.state.Hosts {
		if h.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false, nil
	}
	latency := latencyMs
	next := s.cloneRuntimeLocked()
	rt := next.Hosts[id]
	// Merge: a status probe must not discard the distro data read separately.
	rt.Status = status
	rt.LatencyMs = &latency
	rt.StatusDetail = detail
	rt.CheckedAt = timestamp()
	next.Hosts[id] = rt
	return true, s.commitRuntimeLocked(next)
}

// SetHostDistro records the OS detected over SSH. It leaves the probe status
// untouched because reading os-release is best-effort.
func (s *Store) SetHostDistro(id, distro, name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, h := range s.state.Hosts {
		if h.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false, nil
	}
	next := s.cloneRuntimeLocked()
	rt := next.Hosts[id]
	rt.Distro = distro
	rt.DistroName = name
	next.Hosts[id] = rt
	return true, s.commitRuntimeLocked(next)
}

// --- keys -----------------------------------------------------------------

// ListKeys returns public key metadata (never private material).
func (s *Store) ListKeys() []PublicKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PublicKey, 0, len(s.state.Keys))
	for _, k := range s.state.Keys {
		out = append(out, k.public())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// ModuleConfig returns a copy of the persisted per-module config.
func (s *Store) ModuleConfig() map[string]json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]json.RawMessage, len(s.state.Config))
	for k, v := range s.state.Config {
		out[k] = append(json.RawMessage(nil), v...)
	}
	return out
}

// SetModuleConfig replaces the persisted per-module config. Prefer
// UpdateModuleConfig for read-modify-write so concurrent writers do not clobber
// each other.
func (s *Store) SetModuleConfig(cfg map[string]json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	next.Config = make(map[string]json.RawMessage, len(cfg))
	for name, raw := range cfg {
		if !json.Valid(raw) {
			return fmt.Errorf("module config %q is not valid JSON", name)
		}
		next.Config[name] = append(json.RawMessage(nil), raw...)
	}
	return s.commitStateLocked(next, nil)
}

// UpdateModuleConfig runs a read-modify-write under the store lock. The
// mutator receives a copy of the module's current raw config.
func (s *Store) UpdateModuleConfig(name string, mutate func(raw json.RawMessage) (json.RawMessage, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	saved, err := mutate(append(json.RawMessage(nil), next.Config[name]...))
	if err != nil {
		return err
	}
	if !json.Valid(saved) {
		return fmt.Errorf("module config %q is not valid JSON", name)
	}
	next.Config[name] = saved
	return s.commitStateLocked(next, nil)
}

// GetKey returns the full record (including ciphertext). Callers must never
// serialize it directly; use KeyRecord.Public() for responses.
func (s *Store) GetKey(id string) (KeyRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.state.Keys {
		if k.ID == id {
			return k.record(s.vault.Keys[id]), true
		}
	}
	return KeyRecord{}, false
}

func (s *Store) CreateKey(rec KeyRecord) (PublicKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.PrivateKeyEnc == "" {
		return PublicKey{}, errors.New("private key material is required")
	}
	if strings.TrimSpace(rec.PublicKey) == "" {
		return PublicKey{}, errors.New("public key is required")
	}
	rec.ID = newID()
	rec.CreatedAt = timestamp()
	next := s.cloneStateLocked()
	next.Keys = append(next.Keys, keyRecord{
		ID:        rec.ID,
		Name:      rec.Name,
		Type:      rec.Type,
		PublicKey: rec.PublicKey,
		Comment:   rec.Comment,
		CreatedAt: rec.CreatedAt,
	})
	nextVault := s.cloneVaultLocked()
	nextVault.Keys[rec.ID] = rec.PrivateKeyEnc
	if err := s.commitStateLocked(next, &nextVault); err != nil {
		return PublicKey{}, err
	}
	return rec.Public(), nil
}

func (s *Store) DeleteKey(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	for i := range next.Keys {
		if next.Keys[i].ID != id {
			continue
		}
		next.Keys = append(next.Keys[:i], next.Keys[i+1:]...)
		nextVault := s.cloneVaultLocked()
		delete(nextVault.Keys, id)
		for j := range next.Hosts {
			if next.Hosts[j].KeyID == id {
				next.Hosts[j].KeyID = ""
				next.Hosts[j].UpdatedAt = timestamp()
			}
		}
		return true, s.commitStateLocked(next, &nextVault)
	}
	return false, nil
}

func (s *Store) RenameKey(id, name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	for i := range next.Keys {
		if next.Keys[i].ID == id {
			next.Keys[i].Name = name
			return true, s.commitStateLocked(next, nil)
		}
	}
	return false, nil
}

// UpdateKeyMeta edits user-facing key metadata (name/comment) without touching
// key material. A nil pointer leaves that field unchanged.
func (s *Store) UpdateKeyMeta(id string, name, comment *string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	for i := range next.Keys {
		if next.Keys[i].ID != id {
			continue
		}
		if name != nil {
			next.Keys[i].Name = *name
		}
		if comment != nil {
			next.Keys[i].Comment = *comment
		}
		return true, s.commitStateLocked(next, nil)
	}
	return false, nil
}

func (k keyRecord) public() PublicKey {
	return PublicKey{
		ID:        k.ID,
		Name:      k.Name,
		Type:      k.Type,
		PublicKey: k.PublicKey,
		Comment:   k.Comment,
		CreatedAt: k.CreatedAt,
	}
}

func (k keyRecord) record(privateKeyEnc string) KeyRecord {
	return KeyRecord{
		ID:            k.ID,
		Name:          k.Name,
		Type:          k.Type,
		PublicKey:     k.PublicKey,
		Comment:       k.Comment,
		PrivateKeyEnc: privateKeyEnc,
		CreatedAt:     k.CreatedAt,
	}
}

// --- audit ----------------------------------------------------------------

func (s *Store) Audit(action, target, detail, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.auditSeq++
	entry := AuditEntry{
		ID:     s.auditSeq,
		TS:     timestamp(),
		Actor:  actor,
		Action: action,
		Target: target,
		Detail: detail,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}

	if info, err := os.Stat(s.auditPath); err == nil && info.Size() >= auditRotateBytes {
		_ = os.Rename(s.auditPath, s.auditPath+".1")
	}
	f, err := os.OpenFile(s.auditPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func auditSeqFromFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i] == "" {
			continue
		}
		var e AuditEntry
		if json.Unmarshal([]byte(lines[i]), &e) == nil && e.ID > 0 {
			return e.ID
		}
	}
	return 0
}

func readTail(path string, limit int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	start := info.Size() - limit
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil
	}
	return data
}

func (s *Store) ListAudit(limit int) []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries := []AuditEntry{}
	for _, path := range []string{s.auditPath + ".1", s.auditPath} {
		for _, line := range strings.Split(string(readTail(path, auditTailBytes)), "\n") {
			if line == "" {
				continue
			}
			var e AuditEntry
			if json.Unmarshal([]byte(line), &e) == nil && e.ID > 0 {
				entries = append(entries, e)
			}
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	if limit > 0 && len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	// Newest first.
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	return entries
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
