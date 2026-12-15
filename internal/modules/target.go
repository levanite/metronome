package modules

import (
	"metronome/internal/hostauth"
	"metronome/internal/remote"
	"metronome/internal/store"
	"metronome/internal/vault"
)

// sshTarget resolves a host's stored auth into a remote.Target. Private material
// is decrypted locally and never logged or returned. Errors are phrased for
// display in per-host module results.
func sshTarget(host store.Host, st *store.Store, v *vault.Vault) (remote.Target, error) {
	return hostauth.Resolve(host, st, v)
}
