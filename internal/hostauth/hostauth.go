package hostauth

import (
	"errors"

	"metronome/internal/remote"
	"metronome/internal/store"
	"metronome/internal/vault"
)

// Sentinel errors identify which credential step failed so callers can keep
// their own user-facing wording.
var (
	ErrMissingKey      = errors.New("assigned key no longer exists")
	ErrDecryptKey      = errors.New("cannot decrypt SSH key")
	ErrDecryptPassword = errors.New("cannot decrypt SSH password")
	ErrDecryptSudo     = errors.New("cannot decrypt sudo password")
	ErrNoCredentials   = errors.New("no SSH key or password configured for this host")
)

// Target returns a host's connection fields without credentials.
func Target(host store.Host) remote.Target {
	return remote.Target{Address: host.Address, Port: host.Port, Username: host.Username}
}

// AssignedKey returns the key assigned to a host and its decrypted private
// material. Private material stays in memory only.
func AssignedKey(host store.Host, st *store.Store, v *vault.Vault) (store.KeyRecord, string, error) {
	key, ok := st.GetKey(host.KeyID)
	if !ok {
		return store.KeyRecord{}, "", ErrMissingKey
	}
	priv, err := DecryptKey(key, v)
	if err != nil {
		return store.KeyRecord{}, "", err
	}
	return key, priv, nil
}

// DecryptKey returns a key's private material, decrypted in memory only.
func DecryptKey(key store.KeyRecord, v *vault.Vault) (string, error) {
	priv, err := v.Decrypt(key.PrivateKeyEnc)
	if err != nil {
		return "", ErrDecryptKey
	}
	return priv, nil
}

// Password returns the host's stored SSH password, if any.
func Password(st *store.Store, v *vault.Vault, hostID string) (string, bool, error) {
	creds, _ := st.GetCredentials(hostID)
	if creds.SSHPasswordEnc == "" {
		return "", false, nil
	}
	pw, err := v.Decrypt(creds.SSHPasswordEnc)
	if err != nil {
		return "", false, ErrDecryptPassword
	}
	return pw, true, nil
}

// SudoPassword returns the host's stored sudo password, if any.
func SudoPassword(st *store.Store, v *vault.Vault, hostID string) (string, bool, error) {
	creds, _ := st.GetCredentials(hostID)
	if creds.SudoPasswordEnc == "" {
		return "", false, nil
	}
	pw, err := v.Decrypt(creds.SudoPasswordEnc)
	if err != nil {
		return "", false, ErrDecryptSudo
	}
	return pw, true, nil
}

// Resolve builds a host's SSH target, including sudo credentials. A stale keyId
// falls back to the stored password; callers that must report a missing
// assigned key should use AssignedKey directly.
func Resolve(host store.Host, st *store.Store, v *vault.Vault) (remote.Target, error) {
	t := Target(host)
	if host.KeyID != "" {
		_, priv, err := AssignedKey(host, st, v)
		if err == nil {
			t.PrivateKey = priv
		} else if !errors.Is(err, ErrMissingKey) {
			return t, err
		}
	}
	if t.PrivateKey == "" {
		pw, ok, err := Password(st, v, host.ID)
		if err != nil {
			return t, err
		}
		if ok {
			t.Password = pw
		}
	}
	sudo, ok, err := SudoPassword(st, v, host.ID)
	if err != nil {
		return t, err
	}
	if ok {
		t.SudoPassword = sudo
	}
	if t.PrivateKey == "" && t.Password == "" {
		return t, ErrNoCredentials
	}
	return t, nil
}
