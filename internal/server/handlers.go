package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"metronome/internal/apperr"
	"metronome/internal/capabilities"
	"metronome/internal/modules"
	"metronome/internal/operations"
	"metronome/internal/remote"
	"metronome/internal/store"
)

var hostNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// maxConfigDepth keeps module config shallow enough for the config editor's
// JSON.stringify and for predictable validation.
const maxConfigDepth = 64

func jsonDepth(raw []byte) int {
	depth, max := 0, 0
	inString, escaped := false, false
	for _, c := range raw {
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{', '[':
			depth++
			if depth > max {
				max = depth
			}
		case '}', ']':
			if depth > 0 {
				depth--
			}
		}
	}
	return max
}

var (
	sshUserRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
	sshAddressRe = regexp.MustCompile(`^[A-Za-z0-9._:%\[\]][A-Za-z0-9._:%\[\]%-]{0,254}$`)
	hostIDRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	keyTypeRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

// validSSHUser and validHostAddress keep user-supplied fields from being parsed
// as ssh options (for example a username like "-oProxyCommand=...").
func validSSHUser(s string) bool { return sshUserRe.MatchString(s) }
func validHostAddress(s string) bool {
	if !sshAddressRe.MatchString(s) {
		return false
	}
	if !strings.Contains(s, ":") {
		return true
	}
	host := strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	host = strings.SplitN(host, "%", 2)[0]
	return net.ParseIP(host) != nil
}
func validKeyType(s string) bool { return keyTypeRe.MatchString(strings.TrimSpace(s)) }

func validGroupName(s string) bool { return len(s) <= 64 }

func validTags(tags []string) bool {
	if len(tags) > 1000 {
		return false
	}
	for _, tag := range tags {
		if len(tag) > 256 {
			return false
		}
	}
	return true
}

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
	return http.StatusOK, map[string]any{
		"status":      "ok",
		"name":        "metronome",
		"version":     s.opts.Version,
		"maintenance": s.MaintenanceActive(),
	}, nil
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
			Comment:       "metronome:" + name,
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
	if !validGroupName(group) {
		return 0, nil, apperr.New(400, "groupName must be at most 64 characters")
	}
	tags := []string{}
	if in.Tags != nil {
		tags = *in.Tags
	}
	if !validTags(tags) {
		return 0, nil, apperr.New(400, "tags are too many or too long")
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
		if !validGroupName(*in.GroupName) {
			return 0, nil, apperr.New(400, "groupName must be at most 64 characters")
		}
		p.GroupName = in.GroupName
	}
	if in.Tags != nil {
		if !validTags(*in.Tags) {
			return 0, nil, apperr.New(400, "tags are too many or too long")
		}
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
	s.pruneModuleHostRefs()
	_ = s.opts.Store.Audit("host.deleted", host.Name, "", "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

// pruneModuleHostRefs drops module config entries that point at hosts which no
// longer exist. Each module's import remapper already knows how to do this, so
// it is reused with an identity map of the remaining hosts.
func (s *Server) pruneModuleHostRefs() {
	known := modules.HostIDs(s.opts.Store)
	ids := make(map[string]string, len(known))
	for id := range known {
		ids[id] = id
	}
	for name := range s.opts.Store.ModuleConfig() {
		m, ok := s.opts.Registry.Get(name)
		if !ok || m.RemapHostIDs == nil {
			continue
		}
		_ = s.opts.Store.UpdateModuleConfig(name, func(raw json.RawMessage) (json.RawMessage, error) {
			return m.RemapHostIDs(raw, ids)
		})
	}
	modules.PruneBorgSecrets(s.opts.Store)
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

// assignedKey returns the host's key record. A stale reference is a client
// error, so every caller reports it the same way.
func (s *Server) assignedKey(host store.Host) (store.KeyRecord, error) {
	key, ok := s.opts.Store.GetKey(host.KeyID)
	if !ok {
		return store.KeyRecord{}, apperr.New(400, "assigned key no longer exists")
	}
	return key, nil
}

// decryptPrivate returns the key's private material, decrypted in memory only.
// The format completes "cannot decrypt ..." so each caller keeps its wording.
func (s *Server) decryptPrivate(key store.KeyRecord, format string, args ...any) (string, error) {
	priv, err := s.opts.Vault.Decrypt(key.PrivateKeyEnc)
	if err != nil {
		return "", apperr.New(500, "cannot decrypt "+format, args...)
	}
	return priv, nil
}

func (s *Server) testLogin(r *http.Request) (int, any, error) {
	host, ok := s.opts.Store.GetHost(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "host not found")
	}
	if host.KeyID == "" {
		creds, _ := s.opts.Store.GetCredentials(host.ID)
		if creds.SSHPasswordEnc == "" {
			return 0, nil, apperr.New(400, "host has no SSH key or password assigned")
		}
		password, err := s.opts.Vault.Decrypt(creds.SSHPasswordEnc)
		if err != nil {
			return 0, nil, apperr.New(500, "cannot decrypt SSH password")
		}
		_ = s.opts.Store.Audit("host.password_accessed", host.Name, "test-login", "system")
		return http.StatusOK, remote.TestLoginPassword(host.Address, host.Port, host.Username, password), nil
	}
	key, err := s.assignedKey(host)
	if err != nil {
		return 0, nil, err
	}
	privateKey, err := s.decryptPrivate(key, "key")
	if err != nil {
		return 0, nil, err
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
	hostID := r.PathValue("id")
	unlock := s.hostLocks.lock(hostID)
	defer unlock()
	host, ok := s.opts.Store.GetHost(hostID)
	if !ok {
		return 0, nil, apperr.New(404, "host not found")
	}

	authTarget := remote.Target{Address: host.Address, Port: host.Port, Username: host.Username}
	baseName := host.Name
	var oldKey *store.KeyRecord

	if host.KeyID != "" {
		key, err := s.assignedKey(host)
		if err != nil {
			return 0, nil, err
		}
		privateKey, err := s.decryptPrivate(key, "current key")
		if err != nil {
			return 0, nil, err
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
		Comment:       "metronome:" + host.Name,
		PrivateKeyEnc: enc,
	})
	if err != nil {
		return 0, nil, err
	}

	keyID := newKey.ID
	authMethod := "key"
	if _, found, err := s.opts.Store.UpdateHost(host.ID, store.HostPatch{KeyID: &keyID, AuthMethod: &authMethod}); err != nil || !found {
		// Restore the old key before removing the new one so a failed update does
		// not leave the host with no working credential.
		if oldKey != nil {
			_ = remote.AuthKeyAdd(newKeyTarget, oldKey.PublicKey)
		}
		_ = remote.AuthKeyRemove(newKeyTarget, newPublic)
		_, _ = s.opts.Store.DeleteKey(newKey.ID)
		if !found {
			return 0, nil, apperr.New(409, "host was removed during key rotation")
		}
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
	for _, k := range s.opts.Store.ListKeys() {
		if strings.EqualFold(k.Name, name) {
			return 0, nil, apperr.New(409, "a key with that name already exists")
		}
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
		Comment:       "metronome:" + name,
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
	// A host has one key at a time, so deleting an assigned key leaves it with
	// no key. If it also has no SSH password, the host becomes unreachable.
	blocked := []string{}
	for _, host := range s.opts.Store.ListHosts() {
		if host.KeyID == key.ID && !host.HasSSHPassword {
			blocked = append(blocked, host.Name)
		}
	}
	if len(blocked) > 0 {
		sort.Strings(blocked)
		_ = s.opts.Store.Audit("key.delete_blocked", key.Name, strings.Join(blocked, ","), "system")
		return 0, nil, apperr.New(409, "cannot delete key %q: it is the only credential for %s; set an SSH password or assign a different key first", key.Name, strings.Join(blocked, ", "))
	}

	force := r.URL.Query().Get("force") == "1"
	revoked := []string{}
	if !force {
		for _, host := range s.opts.Store.ListHosts() {
			if host.KeyID != key.ID {
				continue
			}
			privateKey, err := s.decryptPrivate(key, "key %q for revocation", key.Name)
			if err != nil {
				return 0, nil, err
			}
			target := remote.Target{Address: host.Address, Port: host.Port, Username: host.Username, PrivateKey: privateKey}
			if err := remote.AuthKeyRemove(target, key.PublicKey); err != nil {
				return 0, nil, apperr.New(502, "could not revoke key from %s: %v (retry with force=1 to delete anyway)", host.Name, err)
			}
			revoked = append(revoked, host.Name)
		}
		sort.Strings(revoked)
	}

	if _, err := s.opts.Store.DeleteKey(key.ID); err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("key.deleted", key.Name, strings.Join(revoked, ","), "system")
	return http.StatusOK, map[string]any{"ok": true, "revoked": revoked}, nil
}

// --- modules -------------------------------------------------------------

func (s *Server) listModules(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"modules": s.opts.Registry.List()}, nil
}

// getConfig returns the composed declarative config: hosts, public key metadata,
// module config, schemaVersion, and revision. Secrets and runtime state live
// elsewhere.
func (s *Server) getConfig(*http.Request) (int, any, error) {
	return http.StatusOK, s.opts.Store.Document(), nil
}

type configHostInput struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthMethod string   `json:"authMethod"`
	KeyID      string   `json:"keyId"`
	GroupName  string   `json:"groupName"`
	Tags       []string `json:"tags"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
}

type configKeyInput struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	PublicKey string `json:"publicKey"`
	Comment   string `json:"comment"`
	CreatedAt string `json:"createdAt"`
}

type configFileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type configFilesInput struct {
	Revision int               `json:"revision"`
	Files    []configFileInput `json:"files"`
}

// putConfig replaces the declarative config. It is only accepted in maintenance
// mode; the body is the composed document (see Store.Document), not the split
// files.
func (s *Server) putConfig(r *http.Request) (int, any, error) {
	if !s.MaintenanceActive() {
		return 0, nil, apperr.New(423, "enter maintenance mode to edit the config")
	}
	body, err := readConfigBody(r)
	if err != nil {
		return 0, nil, err
	}
	return s.applyConfig(body)
}

func readConfigBody(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		return nil, apperr.New(400, "cannot read config body")
	}
	if len(body) == 0 {
		return nil, apperr.New(400, "config body is required")
	}
	if len(body) > 1<<20 {
		return nil, apperr.New(413, "config body is too large (max 1 MiB)")
	}
	return body, nil
}

// getConfigFiles returns the editable declarative files (hosts.json, keys.json,
// modules/*.json) and the current revision.
func (s *Server) getConfigFiles(*http.Request) (int, any, error) {
	revision, files := s.opts.Store.ConfigFiles()
	paths := slices.Sorted(maps.Keys(files))
	out := make([]configFileInput, 0, len(paths))
	for _, p := range paths {
		if s.opts.Registry.HiddenConfigFile(p) {
			continue
		}
		out = append(out, configFileInput{Path: p, Content: string(files[p])})
	}
	return http.StatusOK, map[string]any{
		"schemaVersion": store.StateVersion,
		"revision":      revision,
		"files":         out,
	}, nil
}

// putConfigFiles replaces the editable files. It composes them into one document
// and applies it atomically, so per-file editing cannot half-save the config.
func (s *Server) putConfigFiles(r *http.Request) (int, any, error) {
	if !s.MaintenanceActive() {
		return 0, nil, apperr.New(423, "enter maintenance mode to edit the config")
	}
	body, err := readConfigBody(r)
	if err != nil {
		return 0, nil, err
	}
	var in configFilesInput
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return 0, nil, apperr.New(400, "invalid JSON body: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return 0, nil, apperr.New(400, "invalid JSON body: trailing data")
	}
	if in.Files == nil {
		return 0, nil, apperr.New(400, `"files" is required`)
	}

	var hosts []configHostInput
	var keys []configKeyInput
	config := map[string]json.RawMessage{}
	attachments := map[string]string{}
	seen := map[string]bool{}
	sawHosts, sawKeys := false, false
	for _, f := range in.Files {
		rel := strings.TrimSpace(f.Path)
		if rel == "" {
			return 0, nil, apperr.New(400, "file path is required")
		}
		if seen[rel] {
			return 0, nil, apperr.New(400, "duplicate file %q", rel)
		}
		seen[rel] = true
		content := []byte(f.Content)
		if store.ValidAttachmentPath(rel) {
			attachments[rel] = f.Content
			continue
		}
		if !json.Valid(content) {
			return 0, nil, apperr.New(400, "file %q is not valid JSON", rel)
		}
		switch {
		case rel == "hosts.json":
			if err := json.Unmarshal(content, &hosts); err != nil {
				return 0, nil, apperr.New(400, "hosts.json must be a JSON array of hosts")
			}
			sawHosts = true
		case rel == "keys.json":
			if err := json.Unmarshal(content, &keys); err != nil {
				return 0, nil, apperr.New(400, "keys.json must be a JSON array of keys")
			}
			sawKeys = true
		case strings.HasPrefix(rel, "modules/") && strings.HasSuffix(rel, ".json"):
			name := strings.TrimSuffix(strings.TrimPrefix(rel, "modules/"), ".json")
			if !store.ValidModuleName(name) {
				return 0, nil, apperr.New(400, "module file %q has an invalid name", rel)
			}
			config[name] = json.RawMessage(content)
		default:
			return 0, nil, apperr.New(400, "unknown config file %q", rel)
		}
	}
	// Files a module edits elsewhere are hidden from this editor, so they are not
	// submitted. Keep the stored copy instead of dropping it.
	for rel, content := range s.opts.Store.AttachmentFiles() {
		if _, ok := attachments[rel]; ok || !s.opts.Registry.HiddenConfigFile(rel) {
			continue
		}
		attachments[rel] = content
	}
	if !sawHosts || !sawKeys {
		return 0, nil, apperr.New(400, "files must include hosts.json and keys.json")
	}

	doc := struct {
		SchemaVersion int                        `json:"schemaVersion"`
		Revision      int                        `json:"revision"`
		Hosts         []configHostInput          `json:"hosts"`
		Keys          []configKeyInput           `json:"keys"`
		Config        map[string]json.RawMessage `json:"config"`
		Attachments   map[string]string          `json:"attachments"`
	}{store.StateVersion, in.Revision, hosts, keys, config, attachments}
	composed, err := json.Marshal(doc)
	if err != nil {
		return 0, nil, apperr.New(400, "cannot build config: %v", err)
	}
	if _, _, err := s.applyConfig(composed); err != nil {
		return 0, nil, err
	}
	return s.getConfigFiles(r)
}

// applyConfig validates a composed document and replaces the declarative state.
func (s *Server) applyConfig(body []byte) (int, any, error) {
	var rawDoc map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawDoc); err != nil {
		return 0, nil, apperr.New(400, "invalid JSON body")
	}
	for _, field := range []string{"schemaVersion", "hosts", "keys", "config"} {
		raw, ok := rawDoc[field]
		if !ok {
			return 0, nil, apperr.New(400, "config must include %q; PUT replaces the whole document", field)
		}
		if string(bytes.TrimSpace(raw)) == "null" {
			return 0, nil, apperr.New(400, "%q cannot be null; use [] or {}", field)
		}
	}

	var doc struct {
		SchemaVersion int                        `json:"schemaVersion"`
		Revision      int                        `json:"revision"`
		Hosts         []configHostInput          `json:"hosts"`
		Keys          []configKeyInput           `json:"keys"`
		Config        map[string]json.RawMessage `json:"config"`
		Attachments   map[string]string          `json:"attachments"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return 0, nil, apperr.New(400, "invalid JSON body: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return 0, nil, apperr.New(400, "invalid JSON body: trailing data")
	}
	if doc.SchemaVersion != store.StateVersion {
		return 0, nil, apperr.New(400, "schemaVersion must be %d", store.StateVersion)
	}

	hostIDs := make(map[string]bool, len(doc.Hosts))
	hostNames := make(map[string]bool, len(doc.Hosts))
	hosts := make([]store.Host, 0, len(doc.Hosts))
	for _, h := range doc.Hosts {
		name := strings.TrimSpace(h.Name)
		if !hostNameRe.MatchString(name) {
			return 0, nil, apperr.New(400, "host %q: invalid name", name)
		}
		lowerName := strings.ToLower(name)
		if hostNames[lowerName] {
			return 0, nil, apperr.New(400, "host %q: duplicate name", name)
		}
		hostNames[lowerName] = true
		address := strings.TrimSpace(h.Address)
		if !validHostAddress(address) {
			return 0, nil, apperr.New(400, "host %q: invalid address", name)
		}
		username := strings.TrimSpace(h.Username)
		if !validSSHUser(username) {
			return 0, nil, apperr.New(400, "host %q: invalid username", name)
		}
		if h.Port < 0 || h.Port > 65535 {
			return 0, nil, apperr.New(400, "host %q: port must be 0-65535", name)
		}
		if h.AuthMethod != "" && h.AuthMethod != "key" && h.AuthMethod != "password" {
			return 0, nil, apperr.New(400, "host %q: authMethod must be 'key' or 'password'", name)
		}
		if len(h.GroupName) > 64 {
			return 0, nil, apperr.New(400, "host %q: groupName must be at most 64 characters", name)
		}
		if len(h.Tags) > 1000 {
			return 0, nil, apperr.New(400, "host %q: too many tags", name)
		}
		for _, tag := range h.Tags {
			if len(tag) > 256 {
				return 0, nil, apperr.New(400, "host %q: tag is too long", name)
			}
		}
		if id := strings.TrimSpace(h.ID); id != "" {
			if !hostIDRe.MatchString(id) {
				return 0, nil, apperr.New(400, "host %q: invalid id", name)
			}
			if hostIDs[id] {
				return 0, nil, apperr.New(400, "host %q: duplicate id", name)
			}
			hostIDs[id] = true
			hosts = append(hosts, store.Host{ID: id, Name: name, GroupName: strings.TrimSpace(h.GroupName)})
		}
	}

	keyIDs := make(map[string]bool, len(doc.Keys))
	keyNames := make(map[string]bool, len(doc.Keys))
	for _, k := range doc.Keys {
		name := strings.TrimSpace(k.Name)
		if !validKeyName(name) {
			return 0, nil, apperr.New(400, "key %q: name must be 1-100 printable characters", name)
		}
		lowerName := strings.ToLower(name)
		if keyNames[lowerName] {
			return 0, nil, apperr.New(400, "key %q: duplicate name", name)
		}
		keyNames[lowerName] = true
		if !validKeyType(k.Type) {
			return 0, nil, apperr.New(400, "key %q: invalid type", name)
		}
		if strings.TrimSpace(k.PublicKey) == "" {
			return 0, nil, apperr.New(400, "key %q: publicKey is required", name)
		}
		if len(k.Comment) > 1024 {
			return 0, nil, apperr.New(400, "key %q: comment is too long", name)
		}
		if id := strings.TrimSpace(k.ID); id != "" {
			if keyIDs[id] {
				return 0, nil, apperr.New(400, "key %q: duplicate id", name)
			}
			keyIDs[id] = true
		}
		if existing, ok := s.opts.Store.GetKey(k.ID); ok && k.PublicKey != existing.PublicKey {
			return 0, nil, apperr.New(400, "key %q: publicKey is managed by rotation", name)
		}
	}

	total := 0
	for name, raw := range doc.Config {
		if !json.Valid(raw) {
			return 0, nil, apperr.New(400, "config %q is not valid JSON", name)
		}
		if jsonDepth(raw) > maxConfigDepth {
			return 0, nil, apperr.New(400, "config %q is nested too deeply", name)
		}
		if m, ok := s.opts.Registry.Get(name); ok && m.ValidateConfig != nil {
			if err := m.ValidateConfig(hosts, raw); err != nil {
				return 0, nil, err
			}
		}
		total += len(name) + len(raw)
	}
	if total > 256*1024 {
		return 0, nil, apperr.New(400, "config too large")
	}
	for path, content := range doc.Attachments {
		if strings.HasSuffix(path, "/compose.yaml") && len(content) > modules.StackComposeMax {
			return 0, nil, apperr.New(400, "%s is too large (max %d KB)", path, modules.StackComposeMax/1024)
		}
		if strings.HasSuffix(path, ".env") && len(content) > modules.StackEnvMax {
			return 0, nil, apperr.New(400, "%s is too large (max %d KB)", path, modules.StackEnvMax/1024)
		}
	}

	updated, err := s.opts.Store.ApplyDocument(body)
	if err != nil {
		if errors.Is(err, store.ErrRevision) {
			return 0, nil, apperr.New(409, "config changed since it was loaded; reload and retry")
		}
		return 0, nil, apperr.New(400, "%v", err)
	}
	modules.PruneEnvSecrets(s.opts.Store)
	modules.PruneBorgSecrets(s.opts.Store)

	_ = s.opts.Store.Audit("config.update", "maintenance", "", "system")
	return http.StatusOK, updated, nil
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

// listOperations returns running work and a short finished history. The client
// uses it to reattach after a reload instead of assuming a local state.
func (s *Server) listOperations(r *http.Request) (int, any, error) {
	runningOnly := r.URL.Query().Get("running") == "1"
	return http.StatusOK, map[string]any{"operations": s.ops.List(runningOnly)}, nil
}

func (s *Server) getOperation(r *http.Request) (int, any, error) {
	op, ok := s.ops.Get(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "operation not found")
	}
	return http.StatusOK, map[string]any{"operation": op}, nil
}

func (s *Server) runAction(r *http.Request) (int, any, error) {
	moduleID := r.PathValue("moduleId")
	actionID := r.PathValue("actionId")

	var input map[string]any
	if err := decodeJSON(r, &input); err != nil {
		return 0, nil, err
	}

	// async=1 starts the action as a server-owned operation and returns at once.
	// The run is not tied to the request, so closing the tab does not stop it.
	if r.URL.Query().Get("async") == "1" {
		if err := s.opts.Registry.Check(moduleID, actionID); err != nil {
			return 0, nil, err
		}
		ctx := &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}
		handle := s.ops.Start(moduleID, actionID, func(report func(operations.Progress)) (any, error) {
			ctx.Report = func(p modules.Progress) {
				report(operations.Progress{Message: p.Message, Done: p.Done, Total: p.Total})
			}
			result, err := s.opts.Registry.Run(moduleID, actionID, ctx, input)
			if err != nil {
				return nil, err
			}
			s.afterAction(moduleID, actionID, result)
			return result, nil
		})
		return http.StatusAccepted, map[string]any{"operation": handle.Snapshot()}, nil
	}

	result, err := s.opts.Registry.Run(moduleID, actionID, &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}, input)
	if err != nil {
		return 0, nil, err
	}
	s.afterAction(moduleID, actionID, result)
	return http.StatusOK, map[string]any{"result": result}, nil
}

// afterAction keeps the cache and audit log consistent with a finished run,
// whether it was started synchronously or as a background operation.
func (s *Server) afterAction(moduleID, actionID string, result any) {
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
}
