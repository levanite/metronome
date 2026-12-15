package store

import (
	"errors"
	"strings"
)

type vaultState struct {
	Version     int                        `json:"version"`
	Salt        string                     `json:"salt,omitempty"`
	Verifier    string                     `json:"verifier,omitempty"`
	Keys        map[string]string          `json:"keys,omitempty"`
	Credentials map[string]HostCredentials `json:"credentials,omitempty"`
	// Secrets holds encrypted module-managed secrets (for example Compose
	// variable values). Names are namespaced by the module that owns them.
	Secrets map[string]string `json:"secrets,omitempty"`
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
	for _, blob := range s.vault.Secrets {
		if blob != "" {
			out = append(out, blob)
			if len(out) == 8 {
				return out
			}
		}
	}
	return out
}

// GetSecret returns the encrypted value stored under name for internal use only.
// Callers decrypt it with the vault and must not return ciphertext to clients.
func (s *Store) GetSecret(name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.vault.Secrets[name]
	return value, ok
}

// SetSecret stores an encrypted value. An empty value removes the entry.
func (s *Store) SetSecret(name, ciphertext string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("secret name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneVaultLocked()
	if ciphertext == "" {
		delete(next.Secrets, name)
	} else {
		next.Secrets[name] = ciphertext
	}
	return s.commitVaultLocked(next)
}

// DeleteSecret removes an encrypted value. Removing a missing entry is a no-op.
func (s *Store) DeleteSecret(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.vault.Secrets[name]; !ok {
		return nil
	}
	next := s.cloneVaultLocked()
	delete(next.Secrets, name)
	return s.commitVaultLocked(next)
}

// ListSecrets returns a copy of every encrypted module secret.
func (s *Store) ListSecrets() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.vault.Secrets))
	for name, value := range s.vault.Secrets {
		out[name] = value
	}
	return out
}
