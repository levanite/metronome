package fleet

import (
	"sort"
	"strings"

	"metronome/internal/apperr"
	"metronome/internal/hostauth"
	"metronome/internal/remote"
	"metronome/internal/store"
)

type KeyInput struct {
	Name string
	Type string
}

type DeleteKeyResult struct {
	OK      bool     `json:"ok"`
	Revoked []string `json:"revoked"`
}

func (o *Ops) CreateKey(in KeyInput) (store.PublicKey, error) {
	for _, k := range o.Store.ListKeys() {
		if strings.EqualFold(k.Name, in.Name) {
			return store.PublicKey{}, apperr.New(409, "a key with that name already exists")
		}
	}
	privateKey, publicKey, err := remote.GenerateKeypair(in.Name, in.Type)
	if err != nil {
		return store.PublicKey{}, err
	}
	enc, err := o.Vault.Encrypt(privateKey)
	if err != nil {
		return store.PublicKey{}, err
	}
	key, err := o.Store.CreateKey(store.KeyRecord{
		Name:          in.Name,
		Type:          in.Type,
		PublicKey:     publicKey,
		Comment:       "metronome:" + in.Name,
		PrivateKeyEnc: enc,
	})
	if err != nil {
		return store.PublicKey{}, err
	}
	_ = o.Store.Audit("key.created", in.Name, "type="+in.Type, "system")
	return key, nil
}

func (o *Ops) RenameKey(id, name string) (store.PublicKey, error) {
	if _, ok := o.Store.GetKey(id); !ok {
		return store.PublicKey{}, apperr.New(404, "key not found")
	}
	for _, k := range o.Store.ListKeys() {
		if k.ID != id && strings.EqualFold(k.Name, name) {
			return store.PublicKey{}, apperr.New(409, "a key with that name already exists")
		}
	}
	found, err := o.Store.RenameKey(id, name)
	if err != nil {
		return store.PublicKey{}, err
	}
	if !found {
		return store.PublicKey{}, apperr.New(404, "key not found")
	}
	updated, _ := o.Store.GetKey(id)
	_ = o.Store.Audit("key.renamed", name, "", "system")
	return updated.Public(), nil
}

func (o *Ops) DeleteKey(id string, force bool) (DeleteKeyResult, error) {
	key, ok := o.Store.GetKey(id)
	if !ok {
		return DeleteKeyResult{}, apperr.New(404, "key not found")
	}
	// A host has one key at a time, so deleting an assigned key leaves it with
	// no key. If it also has no SSH password, the host becomes unreachable.
	blocked := []string{}
	for _, host := range o.Store.ListHosts() {
		if host.KeyID == key.ID && !host.HasSSHPassword {
			blocked = append(blocked, host.Name)
		}
	}
	if len(blocked) > 0 {
		sort.Strings(blocked)
		_ = o.Store.Audit("key.delete_blocked", key.Name, strings.Join(blocked, ","), "system")
		return DeleteKeyResult{}, apperr.New(409, "cannot delete key %q: it is the only credential for %s; set an SSH password or assign a different key first", key.Name, strings.Join(blocked, ", "))
	}

	revoked := []string{}
	if !force {
		for _, host := range o.Store.ListHosts() {
			if host.KeyID != key.ID {
				continue
			}
			privateKey, err := hostauth.DecryptKey(key, o.Vault)
			if err != nil {
				return DeleteKeyResult{}, apperr.New(500, "cannot decrypt key %q for revocation", key.Name)
			}
			target := hostauth.Target(host)
			target.PrivateKey = privateKey
			if err := remote.AuthKeyRemove(target, key.PublicKey); err != nil {
				return DeleteKeyResult{}, apperr.New(502, "could not revoke key from %s: %v (retry with force=1 to delete anyway)", host.Name, err)
			}
			revoked = append(revoked, host.Name)
		}
		sort.Strings(revoked)
	}

	if _, err := o.Store.DeleteKey(key.ID); err != nil {
		return DeleteKeyResult{}, err
	}
	_ = o.Store.Audit("key.deleted", key.Name, strings.Join(revoked, ","), "system")
	return DeleteKeyResult{OK: true, Revoked: revoked}, nil
}
