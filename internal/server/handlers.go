package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"homelab/internal/apperr"
	"homelab/internal/capabilities"
	"homelab/internal/modules"
	"homelab/internal/remote"
	"homelab/internal/store"
)

var hostNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

var (
	sshUserRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
	sshAddressRe = regexp.MustCompile(`^[A-Za-z0-9._:%\[\]][A-Za-z0-9._:%\[\]%-]{0,254}$`)
)

// validSSHUser and validHostAddress keep user-supplied fields from being parsed
// as ssh options (for example a username like "-oProxyCommand=...").
func validSSHUser(s string) bool     { return sshUserRe.MatchString(s) }
func validHostAddress(s string) bool { return sshAddressRe.MatchString(s) }

// validKeyName rejects control characters and overlong names. A key name becomes
// an ssh-keygen comment, so an embedded newline could inject an extra
// authorized_keys line when the key is installed.
func validKeyName(name string) bool {
	if name == "" || len(name) > 100 {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *Server) health(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"status": "ok", "name": "homelab", "version": s.opts.Version}, nil
}

func (s *Server) capabilities(*http.Request) (int, any, error) {
	tools := make(map[string]bool, len(capabilities.Tools))
	for _, tool := range capabilities.Tools {
		tools[tool] = s.opts.Caps[tool]
	}
	return http.StatusOK, map[string]any{"tools": tools}, nil
}

func (s *Server) audit(r *http.Request) (int, any, error) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	return http.StatusOK, map[string]any{"entries": s.opts.Store.ListAudit(limit)}, nil
}

// --- hosts ---------------------------------------------------------------

func (s *Server) listHosts(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"hosts": s.opts.Store.ListHosts()}, nil
}

type hostInput struct {
	Name        string    `json:"name"`
	Address     string    `json:"address"`
	Port        *int      `json:"port"`
	Username    string    `json:"username"`
	AuthMethod  *string   `json:"authMethod"`
	KeyID       *string   `json:"keyId"`
	GenerateKey bool      `json:"generateKey"`
	GroupName   *string   `json:"groupName"`
	Tags        *[]string `json:"tags"`
}

func (s *Server) createHost(r *http.Request) (int, any, error) {
	var in hostInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}

	name := strings.TrimSpace(in.Name)
	if !hostNameRe.MatchString(name) {
		return 0, nil, apperr.New(400, "name may contain letters, digits, '.', '-', '_'")
	}
	address := strings.TrimSpace(in.Address)
	if address == "" {
		return 0, nil, apperr.New(400, "address is required")
	}
	if !validHostAddress(address) {
		return 0, nil, apperr.New(400, "address is invalid")
	}
	username := strings.TrimSpace(in.Username)
	if username == "" {
		return 0, nil, apperr.New(400, "username is required")
	}
	if !validSSHUser(username) {
		return 0, nil, apperr.New(400, "username is invalid")
	}

	port := 22
	if in.Port != nil {
		port = *in.Port
	}
	if port < 1 || port > 65535 {
		return 0, nil, apperr.New(400, "port must be an integer 1-65535")
	}

	auth := "key"
	if in.AuthMethod != nil {
		auth = *in.AuthMethod
	}
	if auth != "key" && auth != "password" {
		return 0, nil, apperr.New(400, "authMethod must be 'key' or 'password'")
	}

	keyID := ""
	if in.KeyID != nil {
		keyID = *in.KeyID
	}
	if in.GenerateKey && keyID != "" {
		return 0, nil, apperr.New(400, "provide either keyId or generateKey, not both")
	}

	generatedKeyID := ""
	if in.GenerateKey {
		auth = "key"
		keyName := uniqueKeyName(s.opts.Store, name, "")
		privateKey, publicKey, err := remote.GenerateKeypair(keyName, "ed25519")
		if err != nil {
			return 0, nil, apperr.New(500, "generate key: %v", err)
		}
		enc, err := s.opts.Vault.Encrypt(privateKey)
		if err != nil {
			return 0, nil, err
		}
		key, err := s.opts.Store.CreateKey(store.KeyRecord{
			Name:          keyName,
			Type:          "ed25519",
			PublicKey:     publicKey,
			Comment:       "homelab:" + name,
			PrivateKeyEnc: enc,
		})
		if err != nil {
			return 0, nil, err
		}
		generatedKeyID = key.ID
		keyID = key.ID
		_ = s.opts.Store.Audit("key.created", keyName, "type=ed25519", "system")
	} else if keyID != "" {
		if _, ok := s.opts.Store.GetKey(keyID); !ok {
			return 0, nil, apperr.New(400, "keyId does not reference an existing key")
		}
	}

	group := ""
	if in.GroupName != nil {
		group = *in.GroupName
	}
	tags := []string{}
	if in.Tags != nil {
		tags = *in.Tags
	}

	host, err := s.opts.Store.CreateHost(store.Host{
		Name:       name,
		Address:    address,
		Port:       port,
		Username:   username,
		AuthMethod: auth,
		KeyID:      keyID,
		GroupName:  group,
		Tags:       tags,
	})
	if err != nil {
		if generatedKeyID != "" {
			_, _ = s.opts.Store.DeleteKey(generatedKeyID)
		}
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("host.created", host.Name, fmt.Sprintf("%s:%d", host.Address, host.Port), "system")

	// Kick off an immediate status check so a new host shows up/down quickly
	// rather than waiting for the next scheduled cycle.
	go func(id string) {
		_, _ = s.opts.Registry.Run("probe", "check", &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}, map[string]any{"hostId": id})
	}(host.ID)

	return http.StatusCreated, host, nil
}

func (s *Server) getHost(r *http.Request) (int, any, error) {
	host, ok := s.opts.Store.GetHost(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "host not found")
	}
	return http.StatusOK, host, nil
}

type hostPatch struct {
	Name       *string   `json:"name"`
	Address    *string   `json:"address"`
	Port       *int      `json:"port"`
	Username   *string   `json:"username"`
	AuthMethod *string   `json:"authMethod"`
	KeyID      *string   `json:"keyId"`
	GroupName  *string   `json:"groupName"`
	Tags       *[]string `json:"tags"`
}

func (s *Server) patchHost(r *http.Request) (int, any, error) {
	id := r.PathValue("id")
	if _, ok := s.opts.Store.GetHost(id); !ok {
		return 0, nil, apperr.New(404, "host not found")
	}

	var in hostPatch
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}

	p := store.HostPatch{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if !hostNameRe.MatchString(name) {
			return 0, nil, apperr.New(400, "name may contain letters, digits, '.', '-', '_'")
		}
		p.Name = &name
	}
	if in.Address != nil {
		address := strings.TrimSpace(*in.Address)
		if address == "" {
			return 0, nil, apperr.New(400, "address is required")
		}
		if !validHostAddress(address) {
			return 0, nil, apperr.New(400, "address is invalid")
		}
		p.Address = &address
	}
	if in.Port != nil {
		if *in.Port < 1 || *in.Port > 65535 {
			return 0, nil, apperr.New(400, "port must be an integer 1-65535")
		}
		p.Port = in.Port
	}
	if in.Username != nil {
		username := strings.TrimSpace(*in.Username)
		if username == "" {
			return 0, nil, apperr.New(400, "username is required")
		}
		if !validSSHUser(username) {
			return 0, nil, apperr.New(400, "username is invalid")
		}
		p.Username = &username
	}
	if in.AuthMethod != nil {
		if *in.AuthMethod != "key" && *in.AuthMethod != "password" {
			return 0, nil, apperr.New(400, "authMethod must be 'key' or 'password'")
		}
		p.AuthMethod = in.AuthMethod
	}
	if in.KeyID != nil {
		if *in.KeyID != "" {
			if _, ok := s.opts.Store.GetKey(*in.KeyID); !ok {
				return 0, nil, apperr.New(400, "keyId does not reference an existing key")
			}
		}
		p.KeyID = in.KeyID
	}
	if in.GroupName != nil {
		p.GroupName = in.GroupName
	}
	if in.Tags != nil {
		p.Tags = in.Tags
	}

	host, found, err := s.opts.Store.UpdateHost(id, p)
	if err != nil {
		return 0, nil, err
	}
	if !found {
		return 0, nil, apperr.New(404, "host not found")
	}
	_ = s.opts.Store.Audit("host.updated", host.Name, "", "system")
	return http.StatusOK, host, nil
}

func (s *Server) deleteHost(r *http.Request) (int, any, error) {
	host, ok := s.opts.Store.GetHost(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "host not found")
	}
	if _, err := s.opts.Store.DeleteHost(host.ID); err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("host.deleted", host.Name, "", "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) checkHost(r *http.Request) (int, any, error) {
	result, err := s.opts.Registry.Run("probe", "check",
		&modules.Context{Store: s.opts.Store, Vault: s.opts.Vault},
		map[string]any{"hostId": r.PathValue("id")},
	)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, result, nil
}

func (s *Server) testLogin(r *http.Request) (int, any, error) {
	host, ok := s.opts.Store.GetHost(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "host not found")
	}
	if host.KeyID == "" {
		return 0, nil, apperr.New(400, "host has no SSH key assigned")
	}
	key, ok := s.opts.Store.GetKey(host.KeyID)
	if !ok {
		return 0, nil, apperr.New(400, "assigned key no longer exists")
	}
	privateKey, err := s.opts.Vault.Decrypt(key.PrivateKeyEnc)
	if err != nil {
		return 0, nil, apperr.New(500, "cannot decrypt key")
	}
	_ = s.opts.Store.Audit("key.private_accessed", key.Name, "test-login "+host.Name, "system")
	return http.StatusOK, remote.TestLogin(host.Address, host.Port, host.Username, privateKey), nil
}

func (s *Server) setCredentials(r *http.Request) (int, any, error) {
	host, ok := s.opts.Store.GetHost(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "host not found")
	}

	var in struct {
		SSHPassword  *string `json:"sshPassword"`
		SudoPassword *string `json:"sudoPassword"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if in.SSHPassword == nil && in.SudoPassword == nil {
		return 0, nil, apperr.New(400, "nothing to update")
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
		blob, err := s.opts.Vault.Encrypt(*value)
		if err != nil {
			return nil, err
		}
		return &blob, nil
	}

	sshEnc, err := encrypt(in.SSHPassword)
	if err != nil {
		return 0, nil, err
	}
	sudoEnc, err := encrypt(in.SudoPassword)
	if err != nil {
		return 0, nil, err
	}

	found, err := s.opts.Store.SetCredentials(host.ID, sshEnc, sudoEnc)
	if err != nil {
		return 0, nil, err
	}
	if !found {
		return 0, nil, apperr.New(404, "host not found")
	}

	updated, _ := s.opts.Store.GetHost(host.ID)
	_ = s.opts.Store.Audit("host.credentials_updated", host.Name, "", "system")
	return http.StatusOK, updated, nil
}

func (s *Server) rotateKey(r *http.Request) (int, any, error) {
	host, ok := s.opts.Store.GetHost(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "host not found")
	}

	authTarget := remote.Target{Address: host.Address, Port: host.Port, Username: host.Username}
	baseName := host.Name
	var oldKey *store.KeyRecord

	if host.KeyID != "" {
		key, ok := s.opts.Store.GetKey(host.KeyID)
		if !ok {
			return 0, nil, apperr.New(400, "assigned key no longer exists")
		}
		privateKey, err := s.opts.Vault.Decrypt(key.PrivateKeyEnc)
		if err != nil {
			return 0, nil, apperr.New(500, "cannot decrypt current key")
		}
		authTarget.PrivateKey = privateKey
		baseName = key.Name
		oldKey = &key
	} else {
		creds, _ := s.opts.Store.GetCredentials(host.ID)
		if creds.SSHPasswordEnc == "" {
			return 0, nil, apperr.New(400, "host has no SSH key or password to authenticate with")
		}
		password, err := s.opts.Vault.Decrypt(creds.SSHPasswordEnc)
		if err != nil {
			return 0, nil, apperr.New(500, "cannot decrypt SSH password")
		}
		authTarget.Password = password
	}

	newPrivate, newPublic, err := remote.GenerateKeypair(host.Name, "ed25519")
	if err != nil {
		return 0, nil, apperr.New(500, "generate new key: %v", err)
	}

	// 1) Install the new public key using the current credential.
	if err := remote.AuthKeyAdd(authTarget, newPublic); err != nil {
		return 0, nil, apperr.New(502, "failed to install new key: %v", err)
	}

	// 2) Prove the new key works before removing anything.
	check := remote.TestLogin(host.Address, host.Port, host.Username, newPrivate)
	if !check.OK {
		_ = remote.AuthKeyRemove(authTarget, newPublic) // roll back
		msg := check.Output
		if msg == "" {
			msg = "new key failed to authenticate"
		}
		return 0, nil, apperr.New(502, "key install rolled back: %s", msg)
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
		for _, h := range s.opts.Store.ListHosts() {
			if h.ID != host.ID && h.KeyID == oldKey.ID {
				stillUsed = true
				break
			}
		}
		if !stillUsed {
			excludeID = oldKey.ID
		}
	}
	name := uniqueKeyName(s.opts.Store, baseName, excludeID)

	enc, err := s.opts.Vault.Encrypt(newPrivate)
	if err != nil {
		return 0, nil, err
	}
	newKey, err := s.opts.Store.CreateKey(store.KeyRecord{
		Name:          name,
		Type:          "ed25519",
		PublicKey:     newPublic,
		Comment:       "homelab:" + host.Name,
		PrivateKeyEnc: enc,
	})
	if err != nil {
		return 0, nil, err
	}

	keyID := newKey.ID
	authMethod := "key"
	if _, _, err := s.opts.Store.UpdateHost(host.ID, store.HostPatch{KeyID: &keyID, AuthMethod: &authMethod}); err != nil {
		_, _ = s.opts.Store.DeleteKey(newKey.ID)
		return 0, nil, err
	}

	if oldKey != nil && excludeID == oldKey.ID {
		_, _ = s.opts.Store.DeleteKey(oldKey.ID)
	}

	action := "host.key_installed"
	detail := "new=" + newKey.ID
	if oldKey != nil {
		action = "host.key_rotated"
		detail = "old=" + oldKey.ID + " new=" + newKey.ID
	}
	_ = s.opts.Store.Audit(action, host.Name, detail, "system")
	updated, _ := s.opts.Store.GetHost(host.ID)
	return http.StatusOK, map[string]any{
		"host":      updated,
		"publicKey": newPublic,
		"warning":   warning,
	}, nil
}

// uniqueKeyName returns base if it is free (ignoring excludeID), else base-2, ...
func uniqueKeyName(st *store.Store, base, excludeID string) string {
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
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !taken[candidate] {
			return candidate
		}
	}
}

// --- secrets (SSH keys) --------------------------------------------------

func (s *Server) listKeys(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"keys": s.opts.Store.ListKeys()}, nil
}

func (s *Server) createKey(r *http.Request) (int, any, error) {
	var in struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}

	name := strings.TrimSpace(in.Name)
	if !validKeyName(name) {
		return 0, nil, apperr.New(400, "name must be 1-100 printable characters")
	}
	keyType := in.Type
	if keyType == "" {
		keyType = "ed25519"
	}
	if keyType != "ed25519" && keyType != "rsa" {
		return 0, nil, apperr.New(400, "type must be 'ed25519' or 'rsa'")
	}

	privateKey, publicKey, err := remote.GenerateKeypair(name, keyType)
	if err != nil {
		return 0, nil, err
	}
	enc, err := s.opts.Vault.Encrypt(privateKey)
	if err != nil {
		return 0, nil, err
	}
	key, err := s.opts.Store.CreateKey(store.KeyRecord{
		Name:          name,
		Type:          keyType,
		PublicKey:     publicKey,
		Comment:       "homelab:" + name,
		PrivateKeyEnc: enc,
	})
	if err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("key.created", name, "type="+keyType, "system")
	return http.StatusCreated, key, nil
}

func (s *Server) updateKey(r *http.Request) (int, any, error) {
	id := r.PathValue("id")
	if _, ok := s.opts.Store.GetKey(id); !ok {
		return 0, nil, apperr.New(404, "key not found")
	}

	var in struct {
		Name *string `json:"name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if in.Name == nil {
		return 0, nil, apperr.New(400, "name is required")
	}
	name := strings.TrimSpace(*in.Name)
	if !validKeyName(name) {
		return 0, nil, apperr.New(400, "name must be 1-100 printable characters")
	}
	for _, k := range s.opts.Store.ListKeys() {
		if k.ID != id && strings.EqualFold(k.Name, name) {
			return 0, nil, apperr.New(409, "a key with that name already exists")
		}
	}

	found, err := s.opts.Store.RenameKey(id, name)
	if err != nil {
		return 0, nil, err
	}
	if !found {
		return 0, nil, apperr.New(404, "key not found")
	}

	updated, _ := s.opts.Store.GetKey(id)
	_ = s.opts.Store.Audit("key.renamed", name, "", "system")
	return http.StatusOK, updated.Public(), nil
}

func (s *Server) deleteKey(r *http.Request) (int, any, error) {
	key, ok := s.opts.Store.GetKey(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "key not found")
	}
	if _, err := s.opts.Store.DeleteKey(key.ID); err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("key.deleted", key.Name, "", "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

// --- modules -------------------------------------------------------------

func (s *Server) listModules(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"modules": s.opts.Registry.List()}, nil
}

// getConfig returns the definitive state: hosts, key metadata, and per-module
// desired-state config. Secrets (private keys, passwords) are never included.
func (s *Server) getConfig(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{
		"hosts":  s.opts.Store.ListHosts(),
		"keys":   s.opts.Store.ListKeys(),
		"config": s.opts.Store.ModuleConfig(),
	}, nil
}

// configHostPatch is the mutable subset of a host accepted in the definitive
// config document. Fields absent from the document are left unchanged.
type configHostPatch struct {
	ID         string    `json:"id"`
	Name       *string   `json:"name"`
	Address    *string   `json:"address"`
	Port       *int      `json:"port"`
	Username   *string   `json:"username"`
	AuthMethod *string   `json:"authMethod"`
	KeyID      *string   `json:"keyId"`
	GroupName  *string   `json:"groupName"`
	Tags       *[]string `json:"tags"`
}

type configKeyPatch struct {
	ID        string  `json:"id"`
	Name      *string `json:"name"`
	Comment   *string `json:"comment"`
	PublicKey *string `json:"publicKey"`
}

// putConfig writes the definitive config document: per-module desired state plus
// the editable fields of hosts and key metadata. Private material never appears
// in the document, so it cannot be created or changed here; public keys may only
// be changed by rotating them from the Secrets page.
func (s *Server) putConfig(r *http.Request) (int, any, error) {
	var in struct {
		Config map[string]json.RawMessage `json:"config"`
		Hosts  []configHostPatch          `json:"hosts"`
		Keys   []configKeyPatch           `json:"keys"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}

	// Validate the entire document before writing anything so a bad field cannot
	// leave a partially applied change behind.
	if in.Config != nil {
		total := 0
		for name, raw := range in.Config {
			if !json.Valid(raw) {
				return 0, nil, apperr.New(400, "config %q is not valid JSON", name)
			}
			if m, ok := s.opts.Registry.Get(name); ok && m.ValidateConfig != nil {
				if err := m.ValidateConfig(s.opts.Store, raw); err != nil {
					return 0, nil, err
				}
			}
			total += len(name) + len(raw)
		}
		if total > 256*1024 {
			return 0, nil, apperr.New(400, "config too large")
		}
	}

	patched := make(map[string]bool, len(in.Hosts))
	for _, p := range in.Hosts {
		if p.ID == "" {
			return 0, nil, apperr.New(400, "host entry is missing id")
		}
		if _, ok := s.opts.Store.GetHost(p.ID); !ok {
			return 0, nil, apperr.New(400, "host %q does not exist", p.ID)
		}
		patched[p.ID] = true
		if p.Name != nil {
			name := strings.TrimSpace(*p.Name)
			if !hostNameRe.MatchString(name) {
				return 0, nil, apperr.New(400, "host %q: invalid name", p.ID)
			}
		}
		if p.Address != nil {
			address := strings.TrimSpace(*p.Address)
			if address == "" {
				return 0, nil, apperr.New(400, "host %q: address is required", p.ID)
			}
			if !validHostAddress(address) {
				return 0, nil, apperr.New(400, "host %q: address is invalid", p.ID)
			}
		}
		if p.Username != nil {
			username := strings.TrimSpace(*p.Username)
			if username == "" {
				return 0, nil, apperr.New(400, "host %q: username is required", p.ID)
			}
			if !validSSHUser(username) {
				return 0, nil, apperr.New(400, "host %q: username is invalid", p.ID)
			}
		}
		if p.Port != nil && (*p.Port < 1 || *p.Port > 65535) {
			return 0, nil, apperr.New(400, "host %q: port must be 1-65535", p.ID)
		}
		if p.AuthMethod != nil && *p.AuthMethod != "key" && *p.AuthMethod != "password" {
			return 0, nil, apperr.New(400, "host %q: authMethod must be 'key' or 'password'", p.ID)
		}
		if p.KeyID != nil && *p.KeyID != "" {
			if _, ok := s.opts.Store.GetKey(*p.KeyID); !ok {
				return 0, nil, apperr.New(400, "host %q: keyId does not reference a key", p.ID)
			}
		}
	}

	// Reject a rename that collides with a host outside the edited set.
	hosts := s.opts.Store.ListHosts()
	for _, p := range in.Hosts {
		if p.Name == nil {
			continue
		}
		proposed := strings.TrimSpace(*p.Name)
		for _, h := range hosts {
			if patched[h.ID] {
				continue
			}
			if strings.EqualFold(h.Name, proposed) {
				return 0, nil, apperr.New(400, "duplicate host name %q", proposed)
			}
		}
	}

	for _, p := range in.Keys {
		if p.ID == "" {
			return 0, nil, apperr.New(400, "key entry is missing id")
		}
		key, ok := s.opts.Store.GetKey(p.ID)
		if !ok {
			return 0, nil, apperr.New(400, "key %q does not exist", p.ID)
		}
		if p.PublicKey != nil && *p.PublicKey != key.PublicKey {
			return 0, nil, apperr.New(400, "key %q: publicKey is managed by rotation and cannot be edited", p.ID)
		}
		if p.Name != nil {
			name := strings.TrimSpace(*p.Name)
			if name == "" {
				return 0, nil, apperr.New(400, "key %q: name is required", p.ID)
			}
			if !validKeyName(name) {
				return 0, nil, apperr.New(400, "key %q: name must be 1-100 printable characters", p.ID)
			}
		}
	}

	for _, p := range in.Hosts {
		patch := store.HostPatch{
			Address:    p.Address,
			Port:       p.Port,
			AuthMethod: p.AuthMethod,
			KeyID:      p.KeyID,
			GroupName:  p.GroupName,
			Tags:       p.Tags,
		}
		if p.Name != nil {
			v := strings.TrimSpace(*p.Name)
			patch.Name = &v
		}
		if p.Address != nil {
			v := strings.TrimSpace(*p.Address)
			patch.Address = &v
		}
		if p.Username != nil {
			v := strings.TrimSpace(*p.Username)
			patch.Username = &v
		}
		if _, _, err := s.opts.Store.UpdateHost(p.ID, patch); err != nil {
			return 0, nil, err
		}
	}

	for _, p := range in.Keys {
		var name, comment *string
		if p.Name != nil {
			v := strings.TrimSpace(*p.Name)
			name = &v
		}
		if p.Comment != nil {
			v := *p.Comment
			comment = &v
		}
		if name != nil || comment != nil {
			if _, err := s.opts.Store.UpdateKeyMeta(p.ID, name, comment); err != nil {
				return 0, nil, err
			}
		}
	}

	if in.Config != nil {
		if err := s.opts.Store.SetModuleConfig(in.Config); err != nil {
			return 0, nil, err
		}
	}

	// The config is the source of truth for some discovery snapshots (e.g. kernel
	// group defaults) and hosts feed group membership, so refresh affected
	// modules in the background rather than waiting for the next cycle.
	if s.opts.Collector != nil {
		for id := range in.Config {
			if s.opts.Collector.Has(id) {
				s.opts.Collector.Refresh(id)
			}
		}
		if len(in.Hosts) > 0 && s.opts.Collector.Has("kernel") {
			s.opts.Collector.Refresh("kernel")
		}
	}

	_ = s.opts.Store.Audit("config.update", "definitive-config", "", "system")
	return http.StatusOK, map[string]any{
		"config": s.opts.Store.ModuleConfig(),
		"hosts":  s.opts.Store.ListHosts(),
		"keys":   s.opts.Store.ListKeys(),
	}, nil
}

// moduleState returns the background collector's cached snapshot for a module.
func (s *Server) moduleState(r *http.Request) (int, any, error) {
	id := r.PathValue("moduleId")
	if _, ok := s.opts.Registry.Get(id); !ok {
		return 0, nil, apperr.New(404, "module not found")
	}
	resp := map[string]any{
		"moduleId":  id,
		"data":      nil,
		"updatedAt": nil,
		"running":   false,
		"error":     "",
	}
	if s.opts.Collector != nil {
		e := s.opts.Collector.Snapshot(id)
		resp["data"] = e.Data
		resp["running"] = e.Running
		resp["error"] = e.Error
		if !e.UpdatedAt.IsZero() {
			resp["updatedAt"] = e.UpdatedAt
		}
	}
	return http.StatusOK, resp, nil
}

func (s *Server) runAction(r *http.Request) (int, any, error) {
	moduleID := r.PathValue("moduleId")
	actionID := r.PathValue("actionId")

	var input map[string]any
	if err := decodeJSON(r, &input); err != nil {
		return 0, nil, err
	}
	result, err := s.opts.Registry.Run(moduleID, actionID, &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}, input)
	if err != nil {
		return 0, nil, err
	}
	if s.opts.Collector != nil {
		if s.opts.Collector.IsBackgroundAction(moduleID, actionID) {
			s.opts.Collector.Record(moduleID, result)
		} else if s.opts.Collector.Has(moduleID) && !s.opts.Registry.IsReadOnlyAction(moduleID, actionID) {
			// A mutating action (e.g. apply) invalidates cached discovery; refresh
			// it in the background. Read-only checks do not.
			s.opts.Collector.Refresh(moduleID)
		}
	}
	_ = s.opts.Store.Audit("module.action", moduleID+"/"+actionID, "", "system")
	return http.StatusOK, map[string]any{"result": result}, nil
}
