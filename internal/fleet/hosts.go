package fleet

import (
	"encoding/json"
	"fmt"
	"strings"

	"metronome/internal/apperr"
	"metronome/internal/modules"
	"metronome/internal/remote"
	"metronome/internal/store"
	"metronome/internal/vault"
)

// Ops runs the host and key operations that span the store, the vault, and SSH.
// It has no HTTP knowledge so the API layer only parses input and maps errors.
type Ops struct {
	Store    *store.Store
	Vault    *vault.Vault
	Registry *modules.Registry
}

type HostInput struct {
	Name        string
	Address     string
	Port        int
	Username    string
	AuthMethod  string
	KeyID       string
	GenerateKey bool
	GroupName   string
	Tags        []string
}

type HostPatchInput struct {
	Name       *string
	Address    *string
	Port       *int
	Username   *string
	AuthMethod *string
	KeyID      *string
	GroupName  *string
	Tags       *[]string
}

type CredentialsInput struct {
	SSHPassword  *string
	SudoPassword *string
}

type RotateKeyResult struct {
	Host      store.Host `json:"host"`
	PublicKey string     `json:"publicKey"`
	Warning   string     `json:"warning"`
}

func (o *Ops) CreateHost(in HostInput) (store.Host, error) {
	keyID := in.KeyID
	auth := in.AuthMethod
	generatedKeyID := ""
	if in.GenerateKey {
		auth = "key"
		keyName := UniqueKeyName(o.Store, in.Name, "")
		privateKey, publicKey, err := remote.GenerateKeypair(keyName, "ed25519")
		if err != nil {
			return store.Host{}, apperr.New(500, "generate key: %v", err)
		}
		enc, err := o.Vault.Encrypt(privateKey)
		if err != nil {
			return store.Host{}, err
		}
		key, err := o.Store.CreateKey(store.KeyRecord{
			Name:          keyName,
			Type:          "ed25519",
			PublicKey:     publicKey,
			Comment:       "metronome:" + in.Name,
			PrivateKeyEnc: enc,
		})
		if err != nil {
			return store.Host{}, err
		}
		generatedKeyID = key.ID
		keyID = key.ID
		_ = o.Store.Audit("key.created", keyName, "type=ed25519", "system")
	} else if keyID != "" {
		if _, ok := o.Store.GetKey(keyID); !ok {
			return store.Host{}, apperr.New(400, "keyId does not reference an existing key")
		}
	}

	host, err := o.Store.CreateHost(store.Host{
		Name:       in.Name,
		Address:    in.Address,
		Port:       in.Port,
		Username:   in.Username,
		AuthMethod: auth,
		KeyID:      keyID,
		GroupName:  in.GroupName,
		Tags:       in.Tags,
	})
	if err != nil {
		if generatedKeyID != "" {
			_, _ = o.Store.DeleteKey(generatedKeyID)
		}
		return store.Host{}, err
	}
	_ = o.Store.Audit("host.created", host.Name, fmt.Sprintf("%s:%d", host.Address, host.Port), "system")

	// Kick off an immediate status check so a new host shows up/down quickly
	// rather than waiting for the next scheduled cycle.
	if o.Registry != nil {
		go func(id string) {
			_, _ = o.Registry.Run("probe", "check", &modules.Context{Store: o.Store, Vault: o.Vault}, map[string]any{"hostId": id})
		}(host.ID)
	}
	return host, nil
}

func (o *Ops) PatchHost(id string, in HostPatchInput) (store.Host, error) {
	if in.KeyID != nil && *in.KeyID != "" {
		if _, ok := o.Store.GetKey(*in.KeyID); !ok {
			return store.Host{}, apperr.New(400, "keyId does not reference an existing key")
		}
	}
	host, found, err := o.Store.UpdateHost(id, store.HostPatch{
		Name:       in.Name,
		Address:    in.Address,
		Port:       in.Port,
		Username:   in.Username,
		AuthMethod: in.AuthMethod,
		KeyID:      in.KeyID,
		GroupName:  in.GroupName,
		Tags:       in.Tags,
	})
	if err != nil {
		return store.Host{}, err
	}
	if !found {
		return store.Host{}, apperr.New(404, "host not found")
	}
	_ = o.Store.Audit("host.updated", host.Name, "", "system")
	return host, nil
}

func (o *Ops) DeleteHost(id string) error {
	host, ok := o.Store.GetHost(id)
	if !ok {
		return apperr.New(404, "host not found")
	}
	if _, err := o.Store.DeleteHost(host.ID); err != nil {
		return err
	}
	o.pruneModuleHostRefs()
	_ = o.Store.Audit("host.deleted", host.Name, "", "system")
	return nil
}

// pruneModuleHostRefs drops module config entries that point at hosts which no
// longer exist. Each module's import remapper already knows how to do this, so
// it is reused with an identity map of the remaining hosts.
func (o *Ops) pruneModuleHostRefs() {
	known := modules.HostIDs(o.Store)
	ids := make(map[string]string, len(known))
	for id := range known {
		ids[id] = id
	}
	if o.Registry != nil {
		for name := range o.Store.ModuleConfig() {
			m, ok := o.Registry.Get(name)
			if !ok || m.RemapHostIDs == nil {
				continue
			}
			_ = o.Store.UpdateModuleConfig(name, func(raw json.RawMessage) (json.RawMessage, error) {
				return m.RemapHostIDs(raw, ids)
			})
		}
	}
	modules.PruneBorgSecrets(o.Store)
}

func (o *Ops) TestLogin(hostID string) (remote.LoginResult, error) {
	host, ok := o.Store.GetHost(hostID)
	if !ok {
		return remote.LoginResult{}, apperr.New(404, "host not found")
	}
	if host.KeyID == "" {
		creds, _ := o.Store.GetCredentials(host.ID)
		if creds.SSHPasswordEnc == "" {
			return remote.LoginResult{}, apperr.New(400, "host has no SSH key or password assigned")
		}
		password, err := o.Vault.Decrypt(creds.SSHPasswordEnc)
		if err != nil {
			return remote.LoginResult{}, apperr.New(500, "cannot decrypt SSH password")
		}
		_ = o.Store.Audit("host.password_accessed", host.Name, "test-login", "system")
		return remote.TestLoginPassword(host.Address, host.Port, host.Username, password), nil
	}
	key, err := o.assignedKey(host)
	if err != nil {
		return remote.LoginResult{}, err
	}
	privateKey, err := o.decryptPrivate(key, "key")
	if err != nil {
		return remote.LoginResult{}, err
	}
	_ = o.Store.Audit("key.private_accessed", key.Name, "test-login "+host.Name, "system")
	return remote.TestLogin(host.Address, host.Port, host.Username, privateKey), nil
}

func (o *Ops) SetCredentials(hostID string, in CredentialsInput) (store.Host, error) {
	host, ok := o.Store.GetHost(hostID)
	if !ok {
		return store.Host{}, apperr.New(404, "host not found")
	}

	// nil = unchanged, "" = clear, otherwise encrypt.
	encrypt := func(value *string) (*string, error) {
		if value == nil {
			return nil, nil
		}
		if *value == "" {
			empty := ""
			return &empty, nil
		}
		blob, err := o.Vault.Encrypt(*value)
		if err != nil {
			return nil, err
		}
		return &blob, nil
	}

	sshEnc, err := encrypt(in.SSHPassword)
	if err != nil {
		return store.Host{}, err
	}
	sudoEnc, err := encrypt(in.SudoPassword)
	if err != nil {
		return store.Host{}, err
	}

	found, err := o.Store.SetCredentials(host.ID, sshEnc, sudoEnc)
	if err != nil {
		return store.Host{}, err
	}
	if !found {
		return store.Host{}, apperr.New(404, "host not found")
	}

	updated, _ := o.Store.GetHost(host.ID)
	_ = o.Store.Audit("host.credentials_updated", host.Name, "", "system")
	return updated, nil
}

func (o *Ops) RotateKey(hostID string) (RotateKeyResult, error) {
	host, ok := o.Store.GetHost(hostID)
	if !ok {
		return RotateKeyResult{}, apperr.New(404, "host not found")
	}

	authTarget := remote.Target{Address: host.Address, Port: host.Port, Username: host.Username}
	baseName := host.Name
	var oldKey *store.KeyRecord

	if host.KeyID != "" {
		key, err := o.assignedKey(host)
		if err != nil {
			return RotateKeyResult{}, err
		}
		privateKey, err := o.decryptPrivate(key, "current key")
		if err != nil {
			return RotateKeyResult{}, err
		}
		authTarget.PrivateKey = privateKey
		baseName = key.Name
		oldKey = &key
	} else {
		creds, _ := o.Store.GetCredentials(host.ID)
		if creds.SSHPasswordEnc == "" {
			return RotateKeyResult{}, apperr.New(400, "host has no SSH key or password to authenticate with")
		}
		password, err := o.Vault.Decrypt(creds.SSHPasswordEnc)
		if err != nil {
			return RotateKeyResult{}, apperr.New(500, "cannot decrypt SSH password")
		}
		authTarget.Password = password
	}

	newPrivate, newPublic, err := remote.GenerateKeypair(host.Name, "ed25519")
	if err != nil {
		return RotateKeyResult{}, apperr.New(500, "generate new key: %v", err)
	}

	// 1) Install the new public key using the current credential.
	if err := remote.AuthKeyAdd(authTarget, newPublic); err != nil {
		return RotateKeyResult{}, apperr.New(502, "failed to install new key: %v", err)
	}

	// 2) Prove the new key works before removing anything.
	check := remote.TestLogin(host.Address, host.Port, host.Username, newPrivate)
	if !check.OK {
		_ = remote.AuthKeyRemove(authTarget, newPublic) // roll back
		msg := check.Output
		if msg == "" {
			msg = "new key failed to authenticate"
		}
		return RotateKeyResult{}, apperr.New(502, "key install rolled back: %s", msg)
	}

	newKeyTarget := remote.Target{
		Address:    host.Address,
		Port:       host.Port,
		Username:   host.Username,
		PrivateKey: newPrivate,
	}

	warning := ""
	if oldKey != nil {
		if err := remote.AuthKeyRemove(newKeyTarget, oldKey.PublicKey); err != nil {
			warning = "old key may still be present: " + err.Error()
		}
	}

	// 3) Store the new key, reusing a clean name when possible.
	excludeID := ""
	if oldKey != nil {
		stillUsed := false
		for _, h := range o.Store.ListHosts() {
			if h.ID != host.ID && h.KeyID == oldKey.ID {
				stillUsed = true
				break
			}
		}
		if !stillUsed {
			excludeID = oldKey.ID
		}
	}
	name := UniqueKeyName(o.Store, baseName, excludeID)

	enc, err := o.Vault.Encrypt(newPrivate)
	if err != nil {
		return RotateKeyResult{}, err
	}
	newKey, err := o.Store.CreateKey(store.KeyRecord{
		Name:          name,
		Type:          "ed25519",
		PublicKey:     newPublic,
		Comment:       "metronome:" + host.Name,
		PrivateKeyEnc: enc,
	})
	if err != nil {
		return RotateKeyResult{}, err
	}

	keyID := newKey.ID
	authMethod := "key"
	if _, found, err := o.Store.UpdateHost(host.ID, store.HostPatch{KeyID: &keyID, AuthMethod: &authMethod}); err != nil || !found {
		// Restore the old key before removing the new one so a failed update does
		// not leave the host with no working credential.
		if oldKey != nil {
			_ = remote.AuthKeyAdd(newKeyTarget, oldKey.PublicKey)
		}
		_ = remote.AuthKeyRemove(newKeyTarget, newPublic)
		_, _ = o.Store.DeleteKey(newKey.ID)
		if !found {
			return RotateKeyResult{}, apperr.New(409, "host was removed during key rotation")
		}
		return RotateKeyResult{}, err
	}

	if oldKey != nil && excludeID == oldKey.ID {
		_, _ = o.Store.DeleteKey(oldKey.ID)
	}

	action := "host.key_installed"
	detail := "new=" + newKey.ID
	if oldKey != nil {
		action = "host.key_rotated"
		detail = "old=" + oldKey.ID + " new=" + newKey.ID
	}
	_ = o.Store.Audit(action, host.Name, detail, "system")
	updated, _ := o.Store.GetHost(host.ID)
	return RotateKeyResult{Host: updated, PublicKey: newPublic, Warning: warning}, nil
}

// UniqueKeyName returns base if it is free (ignoring excludeID), else base-2, ...
func UniqueKeyName(st *store.Store, base, excludeID string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "key"
	}
	if len(base) > 100 {
		base = base[:100]
	}
	taken := map[string]bool{}
	for _, k := range st.ListKeys() {
		if k.ID == excludeID {
			continue
		}
		taken[k.Name] = true
	}
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		suffix := fmt.Sprintf("-%d", i)
		prefix := base
		if len(prefix)+len(suffix) > 100 {
			prefix = prefix[:100-len(suffix)]
		}
		candidate := prefix + suffix
		if !taken[candidate] {
			return candidate
		}
	}
}

// assignedKey returns the host's key record. A stale reference is a client
// error, so every caller reports it the same way.
func (o *Ops) assignedKey(host store.Host) (store.KeyRecord, error) {
	key, ok := o.Store.GetKey(host.KeyID)
	if !ok {
		return store.KeyRecord{}, apperr.New(400, "assigned key no longer exists")
	}
	return key, nil
}

// decryptPrivate returns the key's private material, decrypted in memory only.
// The format completes "cannot decrypt ..." so each caller keeps its wording.
func (o *Ops) decryptPrivate(key store.KeyRecord, format string, args ...any) (string, error) {
	priv, err := o.Vault.Decrypt(key.PrivateKeyEnc)
	if err != nil {
		return "", apperr.New(500, "cannot decrypt "+format, args...)
	}
	return priv, nil
}
