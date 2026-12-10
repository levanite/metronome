package store

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrConflict signals a uniqueness violation (e.g. duplicate host name).
var ErrConflict = errors.New("already exists")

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
	PrivateKeyEnc string `json:"privateKeyEnc"` // vault ciphertext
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

type diskState struct {
	Hosts       []Host                     `json:"hosts"`
	Credentials map[string]HostCredentials `json:"credentials,omitempty"`
	Keys        []KeyRecord                `json:"keys"`
	Meta        map[string]string          `json:"meta"`
	// Config holds per-module desired-state JSON. It is the definitive config
	// that modules reconcile hosts against.
	Config map[string]json.RawMessage `json:"config,omitempty"`
}

// Store is a small, dependency-free JSON-backed store. Writes are serialized
// and saved atomically (temp file + rename); the audit log is append-only JSONL.
type Store struct {
	mu        sync.Mutex
	path      string
	auditPath string
	state     diskState
	auditSeq  int
}

func Open(path string) (*Store, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	s := &Store{path: path, auditPath: filepath.Join(dir, "audit.log")}

	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &s.state); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if s.state.Meta == nil {
		s.state.Meta = map[string]string{}
	}
	if s.state.Credentials == nil {
		s.state.Credentials = map[string]HostCredentials{}
	}
	if s.state.Config == nil {
		s.state.Config = map[string]json.RawMessage{}
	}

	if audit, err := os.ReadFile(s.auditPath); err == nil {
		s.auditSeq = strings.Count(string(audit), "\n")
	}
	return s, nil
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// --- meta -----------------------------------------------------------------

func (s *Store) GetMeta(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Meta[key]
}

func (s *Store) SetMeta(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Meta[key] = value
	return s.saveLocked()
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

func (s *Store) decorateLocked(h Host) Host {
	creds := s.state.Credentials[h.ID]
	h.HasSSHPassword = creds.SSHPasswordEnc != ""
	h.HasSudoPassword = creds.SudoPasswordEnc != ""
	return h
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
	h := input
	h.ID = newID()
	h.Status = "unknown"
	if h.Port == 0 {
		h.Port = 22
	}
	if h.AuthMethod == "" {
		h.AuthMethod = "key"
	}
	if h.Tags == nil {
		h.Tags = []string{}
	}
	h.CreatedAt = now
	h.UpdatedAt = now

	s.state.Hosts = append(s.state.Hosts, h)
	if err := s.saveLocked(); err != nil {
		return Host{}, err
	}
	return h, nil
}

func (s *Store) UpdateHost(id string, p HostPatch) (Host, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.state.Hosts {
		h := &s.state.Hosts[i]
		if h.ID != id {
			continue
		}

		if p.Name != nil {
			for _, other := range s.state.Hosts {
				if other.ID != id && strings.EqualFold(other.Name, *p.Name) {
					return Host{}, true, ErrConflict
				}
			}
			h.Name = *p.Name
		}
		if p.Address != nil {
			h.Address = *p.Address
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
		if err := s.saveLocked(); err != nil {
			return Host{}, true, err
		}
		return updated, true, nil
	}
	return Host{}, false, nil
}

func (s *Store) DeleteHost(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Hosts {
		if s.state.Hosts[i].ID == id {
			s.state.Hosts = append(s.state.Hosts[:i], s.state.Hosts[i+1:]...)
			delete(s.state.Credentials, id)
			return true, s.saveLocked()
		}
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

	creds := s.state.Credentials[hostID]
	if sshEnc != nil {
		creds.SSHPasswordEnc = *sshEnc
	}
	if sudoEnc != nil {
		creds.SudoPasswordEnc = *sudoEnc
	}
	if creds.SSHPasswordEnc == "" && creds.SudoPasswordEnc == "" {
		delete(s.state.Credentials, hostID)
	} else {
		s.state.Credentials[hostID] = creds
	}
	return true, s.saveLocked()
}

// GetCredentials returns a host's encrypted credentials for internal use only.
func (s *Store) GetCredentials(hostID string) (HostCredentials, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, ok := s.state.Credentials[hostID]
	return creds, ok
}

func (s *Store) RecordStatus(id, status string, latencyMs int, detail string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Hosts {
		h := &s.state.Hosts[i]
		if h.ID != id {
			continue
		}
		latency := latencyMs
		h.Status = status
		h.LatencyMs = &latency
		h.StatusDetail = detail
		h.CheckedAt = timestamp()
		return true, s.saveLocked()
	}
	return false, nil
}

// --- keys -----------------------------------------------------------------

// ListKeys returns public key metadata (never private material).
func (s *Store) ListKeys() []PublicKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PublicKey, 0, len(s.state.Keys))
	for _, k := range s.state.Keys {
		out = append(out, k.Public())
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

// SetModuleConfig replaces the persisted per-module config.
func (s *Store) SetModuleConfig(cfg map[string]json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg == nil {
		cfg = map[string]json.RawMessage{}
	}
	s.state.Config = cfg
	return s.saveLocked()
}

// GetKey returns the full record (including ciphertext). Callers must never
// serialize it directly; use KeyRecord.Public() for responses.
func (s *Store) GetKey(id string) (KeyRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.state.Keys {
		if k.ID == id {
			return k, true
		}
	}
	return KeyRecord{}, false
}

func (s *Store) CreateKey(rec KeyRecord) (PublicKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.ID = newID()
	rec.CreatedAt = timestamp()
	s.state.Keys = append(s.state.Keys, rec)
	if err := s.saveLocked(); err != nil {
		return PublicKey{}, err
	}
	return rec.Public(), nil
}

func (s *Store) DeleteKey(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Keys {
		if s.state.Keys[i].ID == id {
			s.state.Keys = append(s.state.Keys[:i], s.state.Keys[i+1:]...)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

func (s *Store) RenameKey(id, name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Keys {
		if s.state.Keys[i].ID == id {
			s.state.Keys[i].Name = name
			return true, s.saveLocked()
		}
	}
	return false, nil
}

// UpdateKeyMeta edits user-facing key metadata (name/comment) without touching
// key material. A nil pointer leaves that field unchanged.
func (s *Store) UpdateKeyMeta(id string, name, comment *string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Keys {
		if s.state.Keys[i].ID != id {
			continue
		}
		if name != nil {
			s.state.Keys[i].Name = *name
		}
		if comment != nil {
			s.state.Keys[i].Comment = *comment
		}
		return true, s.saveLocked()
	}
	return false, nil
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

	f, err := os.OpenFile(s.auditPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func (s *Store) ListAudit(limit int) []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries := []AuditEntry{}
	data, err := os.ReadFile(s.auditPath)
	if err != nil {
		return entries
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var e AuditEntry
		if json.Unmarshal([]byte(line), &e) == nil {
			entries = append(entries, e)
		}
	}
	// Newest first.
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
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
