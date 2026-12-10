package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"homelab/internal/apperr"
	"homelab/internal/archive"
	"homelab/internal/store"
)

// exportBundle is the plaintext document sealed inside an export archive. It is
// the only place private key material and passwords leave the controller, and
// only after being encrypted with the user's password.
type exportBundle struct {
	Format    string                     `json:"format"`
	Version   int                        `json:"version"`
	CreatedAt string                     `json:"createdAt"`
	Instance  string                     `json:"instanceVersion,omitempty"`
	Hosts     []exportHost               `json:"hosts"`
	Keys      []exportKey                `json:"keys"`
	Config    map[string]json.RawMessage `json:"config"`
	Settings  *exportSettings            `json:"settings,omitempty"`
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

// exportArchive builds an encrypted ZIP of the full instance, including private
// keys and SSH/sudo passwords. The password is supplied per request and never
// stored or logged.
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
	data, err := archive.Build(payload, in.Password, bundle.CreatedAt)
	if err != nil {
		return nil, apperr.New(500, "build archive: %v", err)
	}

	name := "homelab-export-" + time.Now().UTC().Format("20060102-150405") + ".zip"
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
		Format:    archive.Format,
		Version:   archive.Version,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Instance:  s.opts.Version,
		Hosts:     []exportHost{},
		Keys:      []exportKey{},
		Config:    s.opts.Store.ModuleConfig(),
	}
	if s.opts.Passphrase != "" || s.opts.Token != "" {
		b.Settings = &exportSettings{
			VaultPassphrase: s.opts.Passphrase,
			APIToken:        s.opts.Token,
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
func (s *Server) importArchive(r *http.Request) (int, any, error) {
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

	password := r.FormValue("password")
	if password == "" {
		return 0, nil, apperr.New(400, "password is required")
	}

	payload, exportedAt, err := archive.Extract(data, password)
	if err != nil {
		if errors.Is(err, archive.ErrWrongPassword) {
			return 0, nil, apperr.New(400, "wrong password or corrupt archive")
		}
		return 0, nil, apperr.New(400, "not a Homelab export archive")
	}

	var bundle exportBundle
	if err := json.Unmarshal(payload, &bundle); err != nil || bundle.Format != archive.Format {
		return 0, nil, apperr.New(400, "archive payload is invalid")
	}

	// Map imported key ids to local ids. Identical public keys reuse an existing
	// local key so repeated imports do not pile up duplicates.
	keyMap := make(map[string]string, len(bundle.Keys))
	existingByPub := make(map[string]string)
	for _, k := range s.opts.Store.ListKeys() {
		existingByPub[k.PublicKey] = k.ID
	}
	keysCreated, keysSkipped := 0, 0
	for _, k := range bundle.Keys {
		if !validKeyName(strings.TrimSpace(k.Name)) {
			keysSkipped++
			continue
		}
		if id, ok := existingByPub[k.PublicKey]; ok && k.PublicKey != "" {
			keyMap[k.ID] = id
			keysSkipped++
			continue
		}
		enc, err := s.opts.Vault.Encrypt(k.PrivateKey)
		if err != nil {
			return 0, nil, apperr.New(500, "cannot encrypt key %q", k.Name)
		}
		pub, err := s.opts.Store.CreateKey(store.KeyRecord{
			Name:          k.Name,
			Type:          k.Type,
			PublicKey:     k.PublicKey,
			Comment:       k.Comment,
			PrivateKeyEnc: enc,
		})
		if err != nil {
			return 0, nil, err
		}
		keyMap[k.ID] = pub.ID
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
		if !hostNameRe.MatchString(name) {
			hostsSkipped++
			continue
		}
		if id, ok := existingHostIDs[strings.ToLower(name)]; ok {
			hostMap[h.ID] = id
			hostsSkipped++
			continue
		}
		if !validHostAddress(address) || !validSSHUser(username) {
			hostsSkipped++
			continue
		}
		keyID := ""
		if mapped, ok := keyMap[h.KeyID]; ok {
			keyID = mapped
		}
		auth := h.AuthMethod
		if auth != "key" && auth != "password" {
			auth = "key"
		}
		port := h.Port
		if port < 1 || port > 65535 {
			port = 22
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
			// Name race or validation failure: skip rather than abort the import.
			hostsSkipped++
			continue
		}
		if err := s.importCredentials(host.ID, h.SSHPassword, h.SudoPassword); err != nil {
			return 0, nil, err
		}
		hostMap[h.ID] = host.ID
		existingHostIDs[strings.ToLower(name)] = host.ID
		hostsCreated++
	}

	configApplied := false
	overwrite := r.FormValue("overwriteConfig")
	if (overwrite == "true" || overwrite == "on" || overwrite == "1") && bundle.Config != nil {
		cfg := make(map[string]json.RawMessage, len(bundle.Config))
		for name, raw := range bundle.Config {
			if m, ok := s.opts.Registry.Get(name); ok && m.RemapHostIDs != nil {
				remapped, err := m.RemapHostIDs(raw, hostMap)
				if err != nil {
					return 0, nil, apperr.New(400, "config %q: %v", name, err)
				}
				raw = remapped
			}
			cfg[name] = raw
		}
		if err := s.opts.Store.SetModuleConfig(cfg); err != nil {
			return 0, nil, err
		}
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
