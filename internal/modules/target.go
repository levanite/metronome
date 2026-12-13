package modules

import (
	"errors"

	"metronome/internal/remote"
	"metronome/internal/store"
	"metronome/internal/vault"
)

// sshTarget resolves a host's stored auth into a remote.Target. Private material
// is decrypted locally and never logged or returned. Errors are phrased for
// display in per-host module results.
func sshTarget(host store.Host, st *store.Store, v *vault.Vault) (remote.Target, error) {
	t := remote.Target{Address: host.Address, Port: host.Port, Username: host.Username}

	if host.KeyID != "" {
		if key, ok := st.GetKey(host.KeyID); ok {
			priv, err := v.Decrypt(key.PrivateKeyEnc)
			if err != nil {
				return t, errors.New("cannot decrypt SSH key")
			}
			t.PrivateKey = priv
		}
	}

	creds, _ := st.GetCredentials(host.ID)
	if t.PrivateKey == "" && creds.SSHPasswordEnc != "" {
		pw, err := v.Decrypt(creds.SSHPasswordEnc)
		if err != nil {
			return t, errors.New("cannot decrypt SSH password")
		}
		t.Password = pw
	}
	if creds.SudoPasswordEnc != "" {
		pw, err := v.Decrypt(creds.SudoPasswordEnc)
		if err != nil {
			return t, errors.New("cannot decrypt sudo password")
		}
		t.SudoPassword = pw
	}

	if t.PrivateKey == "" && t.Password == "" {
		return t, errors.New("no SSH key or password configured for this host")
	}
	return t, nil
}
