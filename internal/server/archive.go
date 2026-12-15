package server

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/archive"
	"metronome/internal/configdoc"
	"metronome/internal/modules"
	"metronome/internal/store"
)

// exportBundle is the plaintext document sealed inside an export archive. It is
// the only place private key material and passwords leave the controller, and
// only after being encrypted with the user's password.
type exportBundle struct {
	Format       string                     `json:"format"`
	Version      int                        `json:"version"`
	CreatedAt    string                     `json:"createdAt"`
	Instance     string                     `json:"instanceVersion,omitempty"`
	Hosts        []exportHost               `json:"hosts"`
	Keys         []exportKey                `json:"keys"`
	Config       map[string]json.RawMessage `json:"config"`
	Attachments  map[string]string          `json:"attachments,omitempty"`
	ExtraSecrets map[string]string          `json:"extraSecrets,omitempty"`
	Settings     *exportSettings            `json:"settings,omitempty"`
}

// exportSettings carries the instance credentials needed to restore the same
// deployment. It only ever appears inside the encrypted payload.
type exportSettings struct {
	VaultPassphrase string `json:"vaultPassphrase,omitempty"`
	APIToken        string `json:"apiToken,omitempty"`
}

type exportHost struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Address      string   `json:"address"`
	Port         int      `json:"port"`
	Username     string   `json:"username"`
	AuthMethod   string   `json:"authMethod"`
	KeyID        string   `json:"keyId,omitempty"`
	GroupName    string   `json:"groupName,omitempty"`
	Tags         []string `json:"tags"`
	SSHPassword  string   `json:"sshPassword,omitempty"`
	SudoPassword string   `json:"sudoPassword,omitempty"`
	CreatedAt    string   `json:"createdAt,omitempty"`
	UpdatedAt    string   `json:"updatedAt,omitempty"`
}

type exportKey struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	PublicKey  string `json:"publicKey"`
	Comment    string `json:"comment,omitempty"`
	PrivateKey string `json:"privateKey"`
	CreatedAt  string `json:"createdAt,omitempty"`
}

// exportArchive builds an encrypted ZIP of the full instance. It contains the
// declarative config files in their folders (state.json, hosts.json, keys.json,
// modules/*.json) plus payload.enc, which holds private keys, SSH/sudo
// passwords, and instance settings encrypted with the request password.
func (s *Server) exportArchive(r *http.Request) (*rawResponse, error) {
	var in struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return nil, err
	}
	if len(in.Password) < 8 {
		return nil, apperr.New(400, "password must be at least 8 characters")
	}

	bundle, err := s.buildExport()
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(bundle)
	if err != nil {
		return nil, err
	}

	declarative := s.opts.Store.DeclarativeFiles()
	paths := slices.Sorted(maps.Keys(declarative))
	files := make([]archive.File, 0, len(paths))
	for _, p := range paths {
		files = append(files, archive.File{Name: p, Data: declarative[p]})
	}

	data, err := archive.Build(payload, in.Password, bundle.CreatedAt, files)
	if err != nil {
		return nil, apperr.New(500, "build archive: %v", err)
	}

	name := "metronome-export-" + time.Now().UTC().Format("20060102-150405") + ".zip"
	_ = s.opts.Store.Audit("archive.export", name, "", "system")
	return &rawResponse{
		Status:      http.StatusOK,
		ContentType: "application/zip",
		Filename:    name,
		Body:        data,
	}, nil
}

func (s *Server) buildExport() (exportBundle, error) {
	b := exportBundle{
		Format:      archive.Format,
		Version:     archive.Version,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		Instance:    s.opts.Version,
		Hosts:       []exportHost{},
		Keys:        []exportKey{},
		Config:      s.opts.Store.ModuleConfig(),
		Attachments: s.opts.Store.AttachmentFiles(),
	}
	if s.opts.Passphrase != "" || s.opts.Token != "" {
		b.Settings = &exportSettings{
			VaultPassphrase: s.opts.Passphrase,
			APIToken:        s.opts.Token,
		}
	}

	if secrets := s.opts.Store.ListSecrets(); len(secrets) > 0 {
		b.ExtraSecrets = make(map[string]string, len(secrets))
		for name, enc := range secrets {
			// Export only secrets the current model owns. Older or unknown
			// prefixes are left in the local vault so an export stays importable.
			if !modules.ValidEnvSecretKey(name) && !modules.ValidBorgSecretKey(name) {
				continue
			}
			plain, err := s.opts.Vault.Decrypt(enc)
			if err != nil {
				return exportBundle{}, apperr.New(500, "cannot decrypt secret %q", name)
			}
			b.ExtraSecrets[name] = plain
		}
	}

	for _, pub := range s.opts.Store.ListKeys() {
		key, ok := s.opts.Store.GetKey(pub.ID)
		if !ok {
			continue
		}
		priv, err := s.opts.Vault.Decrypt(key.PrivateKeyEnc)
		if err != nil {
			return exportBundle{}, apperr.New(500, "cannot decrypt key %q", key.Name)
		}
		b.Keys = append(b.Keys, exportKey{
			ID:         key.ID,
			Name:       key.Name,
			Type:       key.Type,
			PublicKey:  key.PublicKey,
			Comment:    key.Comment,
			PrivateKey: priv,
			CreatedAt:  key.CreatedAt,
		})
	}

	for _, h := range s.opts.Store.ListHosts() {
		eh := exportHost{
			ID:         h.ID,
			Name:       h.Name,
			Address:    h.Address,
			Port:       h.Port,
			Username:   h.Username,
			AuthMethod: h.AuthMethod,
			KeyID:      h.KeyID,
			GroupName:  h.GroupName,
			Tags:       h.Tags,
			CreatedAt:  h.CreatedAt,
			UpdatedAt:  h.UpdatedAt,
		}
		if creds, ok := s.opts.Store.GetCredentials(h.ID); ok {
			if creds.SSHPasswordEnc != "" {
				pw, err := s.opts.Vault.Decrypt(creds.SSHPasswordEnc)
				if err != nil {
					return exportBundle{}, apperr.New(500, "cannot decrypt SSH password for %q", h.Name)
				}
				eh.SSHPassword = pw
			}
			if creds.SudoPasswordEnc != "" {
				pw, err := s.opts.Vault.Decrypt(creds.SudoPasswordEnc)
				if err != nil {
					return exportBundle{}, apperr.New(500, "cannot decrypt sudo password for %q", h.Name)
				}
				eh.SudoPassword = pw
			}
		}
		b.Hosts = append(b.Hosts, eh)
	}
	return b, nil
}

// importArchive restores an export into this instance. It re-encrypts imported
// secrets with the local vault, creates new records (never overwrites existing
// hosts by name), and optionally replaces the module config.
func (s *Server) importArchive(r *http.Request) (status int, body any, err error) {
	defer func() {
		if err != nil {
			_ = s.opts.Store.Audit("archive.import_failed", "", err.Error(), "system")
		}
	}()
	// Cap the whole request so a huge upload cannot exhaust the controller.
	r.Body = io.NopCloser(io.LimitReader(r.Body, 40<<20))
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return 0, nil, apperr.New(400, "invalid upload")
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		return 0, nil, apperr.New(400, "archive file is required")
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, (25<<20)+1))
	if err != nil {
		return 0, nil, apperr.New(400, "cannot read archive")
	}
	if len(data) > 25<<20 {
		return 0, nil, apperr.New(400, "archive too large")
	}

	password := r.PostFormValue("password")
	if password == "" {
		return 0, nil, apperr.New(400, "password is required")
	}

	payload, exportedAt, err := archive.Extract(data, password)
	if err != nil {
		if errors.Is(err, archive.ErrWrongPassword) {
			return 0, nil, apperr.New(400, "wrong password or corrupt archive")
		}
		return 0, nil, apperr.New(400, "not a Metronome export archive")
	}

	var bundle exportBundle
	if err := json.Unmarshal(payload, &bundle); err != nil || bundle.Format != archive.Format {
		return 0, nil, apperr.New(400, "archive payload is invalid")
	}
	if bundle.Version != archive.Version {
		return 0, nil, apperr.New(400, "archive version %d is not supported", bundle.Version)
	}

	// Map imported key ids to local ids. Identical public keys reuse an existing
	// local key so repeated imports do not pile up duplicates.
	keyMap := make(map[string]string, len(bundle.Keys))
	existingByPub := make(map[string]string)
	for _, k := range s.opts.Store.ListKeys() {
		existingByPub[k.PublicKey] = k.ID
	}
	createdKeys := []string{}
	createdHosts := []string{}
	secretBackup := map[string]string{}
	secretTouched := []string{}
	rollback := func() {
		for _, id := range createdHosts {
			_, _ = s.opts.Store.DeleteHost(id)
		}
		for _, id := range createdKeys {
			_, _ = s.opts.Store.DeleteKey(id)
		}
		for _, name := range secretTouched {
			if old, ok := secretBackup[name]; ok && old != "" {
				_ = s.opts.Store.SetSecret(name, old)
			} else {
				_ = s.opts.Store.DeleteSecret(name)
			}
		}
	}

	keysCreated, keysSkipped := 0, 0
	for _, k := range bundle.Keys {
		name := strings.TrimSpace(k.Name)
		if !configdoc.ValidKeyName(name) || !configdoc.ValidKeyType(k.Type) || strings.TrimSpace(k.PublicKey) == "" || k.PrivateKey == "" || len(k.Comment) > 1024 {
			rollback()
			return 0, nil, apperr.New(400, "archive key %q is invalid", name)
		}
		if id, ok := existingByPub[k.PublicKey]; ok {
			keyMap[k.ID] = id
			keysSkipped++
			continue
		}
		enc, err := s.opts.Vault.Encrypt(k.PrivateKey)
		if err != nil {
			rollback()
			return 0, nil, apperr.New(500, "cannot encrypt key %q", name)
		}
		pub, err := s.opts.Store.CreateKey(store.KeyRecord{
			Name:          name,
			Type:          k.Type,
			PublicKey:     k.PublicKey,
			Comment:       k.Comment,
			PrivateKeyEnc: enc,
		})
		if err != nil {
			rollback()
			return 0, nil, err
		}
		keyMap[k.ID] = pub.ID
		existingByPub[k.PublicKey] = pub.ID
		createdKeys = append(createdKeys, pub.ID)
		keysCreated++
	}

	existingHostIDs := make(map[string]string)
	for _, h := range s.opts.Store.ListHosts() {
		existingHostIDs[strings.ToLower(h.Name)] = h.ID
	}
	hostMap := make(map[string]string, len(bundle.Hosts))
	hostsCreated, hostsSkipped := 0, 0
	for _, h := range bundle.Hosts {
		name := strings.TrimSpace(h.Name)
		address := strings.TrimSpace(h.Address)
		username := strings.TrimSpace(h.Username)
		if !configdoc.ValidHostName(name) || !configdoc.ValidHostAddress(address) || !configdoc.ValidSSHUser(username) {
			rollback()
			return 0, nil, apperr.New(400, "archive host %q is invalid", name)
		}
		if id, ok := existingHostIDs[strings.ToLower(name)]; ok {
			hostMap[h.ID] = id
			hostsSkipped++
			continue
		}
		keyID := ""
		if mapped, ok := keyMap[h.KeyID]; ok {
			keyID = mapped
		} else if _, ok := s.opts.Store.GetKey(h.KeyID); ok {
			keyID = h.KeyID
		}
		auth := h.AuthMethod
		if auth == "" {
			auth = "key"
		}
		if auth != "key" && auth != "password" {
			rollback()
			return 0, nil, apperr.New(400, "archive host %q has invalid authMethod", name)
		}

		port := h.Port
		if port == 0 {
			port = 22
		}
		if port < 1 || port > 65535 {
			rollback()
			return 0, nil, apperr.New(400, "archive host %q has an invalid port", name)
		}
		if !configdoc.ValidGroupName(h.GroupName) || !configdoc.ValidTags(h.Tags) {
			rollback()
			return 0, nil, apperr.New(400, "archive host %q has oversized metadata", name)
		}
		host, err := s.opts.Store.CreateHost(store.Host{
			Name:       name,
			Address:    address,
			Port:       port,
			Username:   username,
			AuthMethod: auth,
			KeyID:      keyID,
			GroupName:  h.GroupName,
			Tags:       h.Tags,
		})
		if err != nil {
			rollback()
			return 0, nil, err
		}
		createdHosts = append(createdHosts, host.ID)
		if err := s.importCredentials(host.ID, h.SSHPassword, h.SudoPassword); err != nil {
			rollback()
			return 0, nil, err
		}
		hostMap[h.ID] = host.ID
		existingHostIDs[strings.ToLower(name)] = host.ID
		hostsCreated++
	}

	configApplied := false
	overwrite := r.PostFormValue("overwriteConfig")
	if (overwrite == "true" || overwrite == "on" || overwrite == "1") && bundle.Config != nil {
		localHosts := s.opts.Store.ListHosts()
		cfg := make(map[string]json.RawMessage, len(bundle.Config))
		for name, raw := range bundle.Config {
			if !json.Valid(raw) {
				rollback()
				return 0, nil, apperr.New(400, "config %q is not valid JSON", name)
			}
			if configdoc.JSONDepth(raw) > configdoc.MaxConfigDepth {
				rollback()
				return 0, nil, apperr.New(400, "config %q is nested too deeply", name)
			}
			m, known := s.opts.Registry.Get(name)
			if known && m.RemapHostIDs != nil {
				remapped, err := m.RemapHostIDs(raw, hostMap)
				if err != nil {
					rollback()
					return 0, nil, apperr.New(400, "config %q: %v", name, err)
				}
				raw = remapped
			}
			if known && m.ValidateConfig != nil {
				if err := m.ValidateConfig(localHosts, raw); err != nil {
					rollback()
					return 0, nil, err
				}
			}
			cfg[name] = raw
		}
		for path, content := range bundle.Attachments {
			if strings.HasSuffix(path, "/compose.yaml") && len(content) > modules.StackComposeMax {
				rollback()
				return 0, nil, apperr.New(400, "%s is too large", path)
			}
			if strings.HasSuffix(path, ".env") && len(content) > modules.StackEnvMax {
				rollback()
				return 0, nil, apperr.New(400, "%s is too large", path)
			}
		}
		for name, plain := range bundle.ExtraSecrets {
			if !modules.ValidEnvSecretKey(name) && !modules.ValidBorgSecretKey(name) {
				rollback()
				return 0, nil, apperr.New(400, "archive contains an invalid secret name")
			}
			if plain == "" {
				continue
			}
			if _, seen := secretBackup[name]; !seen {
				if old, ok := s.opts.Store.GetSecret(name); ok {
					secretBackup[name] = old
				} else {
					secretBackup[name] = ""
				}
				secretTouched = append(secretTouched, name)
			}
			enc, err := s.opts.Vault.Encrypt(plain)
			if err != nil {
				rollback()
				return 0, nil, apperr.New(500, "cannot encrypt secret %q", name)
			}
			if err := s.opts.Store.SetSecret(name, enc); err != nil {
				rollback()
				return 0, nil, err
			}
		}
		if err := s.opts.Store.SetModuleConfigAndAttachments(cfg, bundle.Attachments); err != nil {
			rollback()
			return 0, nil, err
		}
		modules.PruneEnvSecrets(s.opts.Store)
		modules.PruneBorgSecrets(s.opts.Store)
		configApplied = true
	}

	_ = s.opts.Store.Audit("archive.import", "definitive-config",
		"hosts+keys+config", "system")
	return http.StatusOK, map[string]any{
		"hostsCreated":  hostsCreated,
		"hostsSkipped":  hostsSkipped,
		"keysCreated":   keysCreated,
		"keysSkipped":   keysSkipped,
		"configApplied": configApplied,
		"exportedAt":    exportedAt,
	}, nil
}

func (s *Server) importCredentials(hostID, sshPassword, sudoPassword string) error {
	var sshEnc, sudoEnc *string
	if sshPassword != "" {
		v, err := s.opts.Vault.Encrypt(sshPassword)
		if err != nil {
			return err
		}
		sshEnc = &v
	}
	if sudoPassword != "" {
		v, err := s.opts.Vault.Encrypt(sudoPassword)
		if err != nil {
			return err
		}
		sudoEnc = &v
	}
	if sshEnc == nil && sudoEnc == nil {
		return nil
	}
	_, err := s.opts.Store.SetCredentials(hostID, sshEnc, sudoEnc)
	return err
}
