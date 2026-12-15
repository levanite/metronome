package store

import (
	"sort"
	"strings"
)

// Host is the API shape: declarative fields plus runtime state and flags derived
// from the vault.
type Host struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Address         string   `json:"address"`
	Port            int      `json:"port"`
	Username        string   `json:"username"`
	AuthMethod      string   `json:"authMethod"`
	KeyID           string   `json:"keyId,omitempty"`
	GroupName       string   `json:"groupName,omitempty"`
	Tags            []string `json:"tags"`
	HasSSHPassword  bool     `json:"hasSshPassword"`
	HasSudoPassword bool     `json:"hasSudoPassword"`
	Status          string   `json:"status"`
	LatencyMs       *int     `json:"latencyMs"`
	StatusDetail    string   `json:"statusDetail,omitempty"`
	Distro          string   `json:"distro,omitempty"`
	DistroName      string   `json:"distroName,omitempty"`
	CheckedAt       string   `json:"checkedAt,omitempty"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
}

// HostPatch uses pointers so "field absent" is distinct from "set to empty".
type HostPatch struct {
	Name       *string
	Address    *string
	Port       *int
	Username   *string
	AuthMethod *string
	KeyID      *string
	GroupName  *string
	Tags       *[]string
}

type HostCredentials struct {
	SSHPasswordEnc  string `json:"sshPasswordEnc,omitempty"`
	SudoPasswordEnc string `json:"sudoPasswordEnc,omitempty"`
}

// hostRecord is what state.json stores.
type hostRecord struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthMethod string   `json:"authMethod"`
	KeyID      string   `json:"keyId,omitempty"`
	GroupName  string   `json:"groupName,omitempty"`
	Tags       []string `json:"tags"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
}

// HostRuntime is what runtime.json stores.
type HostRuntime struct {
	Status       string `json:"status,omitempty"`
	LatencyMs    *int   `json:"latencyMs,omitempty"`
	StatusDetail string `json:"statusDetail,omitempty"`
	Distro       string `json:"distro,omitempty"`
	DistroName   string `json:"distroName,omitempty"`
	CheckedAt    string `json:"checkedAt,omitempty"`
}

// --- hosts ----------------------------------------------------------------

func (s *Store) ListHosts() []Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Host, 0, len(s.state.Hosts))
	for _, h := range s.state.Hosts {
		out = append(out, s.decorateLocked(h))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Store) GetHost(id string) (Host, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.state.Hosts {
		if h.ID == id {
			return s.decorateLocked(h), true
		}
	}
	return Host{}, false
}

func (s *Store) decorateLocked(h hostRecord) Host {
	rt := s.runtime.Hosts[h.ID]
	if rt.Status == "" {
		rt.Status = "unknown"
	}
	creds := s.vault.Credentials[h.ID]
	return Host{
		ID:              h.ID,
		Name:            h.Name,
		Address:         h.Address,
		Port:            h.Port,
		Username:        h.Username,
		AuthMethod:      h.AuthMethod,
		KeyID:           h.KeyID,
		GroupName:       h.GroupName,
		Tags:            append([]string{}, h.Tags...),
		HasSSHPassword:  creds.SSHPasswordEnc != "",
		HasSudoPassword: creds.SudoPasswordEnc != "",
		Status:          rt.Status,
		LatencyMs:       rt.LatencyMs,
		StatusDetail:    rt.StatusDetail,
		Distro:          rt.Distro,
		DistroName:      rt.DistroName,
		CheckedAt:       rt.CheckedAt,
		CreatedAt:       h.CreatedAt,
		UpdatedAt:       h.UpdatedAt,
	}
}

// normalizeAddress stores IPv6 literals without brackets so net.JoinHostPort
// does not double-bracket them; ssh accepts the plain form too.
func normalizeAddress(address string) string {
	address = strings.TrimSpace(address)
	if strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]") {
		address = address[1 : len(address)-1]
	}
	return address
}

func (s *Store) CreateHost(input Host) (Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, h := range s.state.Hosts {
		if strings.EqualFold(h.Name, input.Name) {
			return Host{}, ErrConflict
		}
	}

	now := timestamp()
	h := hostRecord{
		ID:         newID(),
		Name:       input.Name,
		Address:    normalizeAddress(input.Address),
		Port:       input.Port,
		Username:   input.Username,
		AuthMethod: input.AuthMethod,
		KeyID:      input.KeyID,
		GroupName:  input.GroupName,
		Tags:       input.Tags,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if h.Port == 0 {
		h.Port = 22
	}
	if h.AuthMethod == "" {
		h.AuthMethod = "key"
	}
	if h.Tags == nil {
		h.Tags = []string{}
	}

	next := s.cloneStateLocked()
	next.Hosts = append(next.Hosts, h)
	if err := s.commitStateLocked(next, nil); err != nil {
		return Host{}, err
	}
	return s.decorateLocked(h), nil
}

func (s *Store) UpdateHost(id string, p HostPatch) (Host, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := s.cloneStateLocked()
	for i := range next.Hosts {
		h := &next.Hosts[i]
		if h.ID != id {
			continue
		}

		if p.Name != nil {
			for _, other := range next.Hosts {
				if other.ID != id && strings.EqualFold(other.Name, *p.Name) {
					return Host{}, true, ErrConflict
				}
			}
			h.Name = *p.Name
		}
		if p.Address != nil {
			h.Address = normalizeAddress(*p.Address)
		}
		if p.Port != nil {
			h.Port = *p.Port
		}
		if p.Username != nil {
			h.Username = *p.Username
		}
		if p.AuthMethod != nil {
			h.AuthMethod = *p.AuthMethod
		}
		if p.KeyID != nil {
			h.KeyID = *p.KeyID
		}
		if p.GroupName != nil {
			h.GroupName = *p.GroupName
		}
		if p.Tags != nil {
			h.Tags = *p.Tags
		}
		h.UpdatedAt = timestamp()

		updated := s.decorateLocked(*h)
		if err := s.commitStateLocked(next, nil); err != nil {
			return Host{}, true, err
		}
		return updated, true, nil
	}
	return Host{}, false, nil
}

func (s *Store) DeleteHost(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	for i := range next.Hosts {
		if next.Hosts[i].ID != id {
			continue
		}
		next.Hosts = append(next.Hosts[:i], next.Hosts[i+1:]...)
		nextVault := s.cloneVaultLocked()
		delete(nextVault.Credentials, id)
		nextRuntime := s.cloneRuntimeLocked()
		delete(nextRuntime.Hosts, id)
		if err := s.commitRuntimeLocked(nextRuntime); err != nil {
			return false, err
		}
		return true, s.commitStateLocked(next, &nextVault)
	}
	return false, nil
}

// SetCredentials stores vault ciphertext for a host. A nil pointer leaves the
// value unchanged; an empty string clears it. Values must already be encrypted.
func (s *Store) SetCredentials(hostID string, sshEnc, sudoEnc *string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	found := false
	for _, h := range s.state.Hosts {
		if h.ID == hostID {
			found = true
			break
		}
	}
	if !found {
		return false, nil
	}

	next := s.cloneVaultLocked()
	creds := next.Credentials[hostID]
	if sshEnc != nil {
		creds.SSHPasswordEnc = *sshEnc
	}
	if sudoEnc != nil {
		creds.SudoPasswordEnc = *sudoEnc
	}
	if creds.SSHPasswordEnc == "" && creds.SudoPasswordEnc == "" {
		delete(next.Credentials, hostID)
	} else {
		next.Credentials[hostID] = creds
	}
	return true, s.commitVaultLocked(next)
}

// GetCredentials returns a host's encrypted credentials for internal use only.
func (s *Store) GetCredentials(hostID string) (HostCredentials, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creds, ok := s.vault.Credentials[hostID]
	return creds, ok
}

func (s *Store) RecordStatus(id, status string, latencyMs int, detail string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, h := range s.state.Hosts {
		if h.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false, nil
	}
	latency := latencyMs
	next := s.cloneRuntimeLocked()
	rt := next.Hosts[id]
	// Merge: a status probe must not discard the distro data read separately.
	rt.Status = status
	rt.LatencyMs = &latency
	rt.StatusDetail = detail
	rt.CheckedAt = timestamp()
	next.Hosts[id] = rt
	return true, s.commitRuntimeLocked(next)
}

// SetHostDistro records the OS detected over SSH. It leaves the probe status
// untouched because reading os-release is best-effort.
func (s *Store) SetHostDistro(id, distro, name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, h := range s.state.Hosts {
		if h.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false, nil
	}
	next := s.cloneRuntimeLocked()
	rt := next.Hosts[id]
	rt.Distro = distro
	rt.DistroName = name
	next.Hosts[id] = rt
	return true, s.commitRuntimeLocked(next)
}
