package store

import (
	"errors"
	"sort"
	"strings"
)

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

// keyRecord is what state.json stores; private material lives in vault.json.
type keyRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	PublicKey string `json:"publicKey"`
	Comment   string `json:"comment,omitempty"`
	CreatedAt string `json:"createdAt"`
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
