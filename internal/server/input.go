package server

import (
	"net"
	"net/http"
	"regexp"
	"strings"

	"metronome/internal/apperr"
	"metronome/internal/fleet"
)

var (
	hostNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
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

func parseHostCreate(r *http.Request) (fleet.HostInput, error) {
	var in hostInput
	if err := decodeJSON(r, &in); err != nil {
		return fleet.HostInput{}, err
	}

	name := strings.TrimSpace(in.Name)
	if !hostNameRe.MatchString(name) {
		return fleet.HostInput{}, apperr.New(400, "name may contain letters, digits, '.', '-', '_'")
	}
	address := strings.TrimSpace(in.Address)
	if address == "" {
		return fleet.HostInput{}, apperr.New(400, "address is required")
	}
	if !validHostAddress(address) {
		return fleet.HostInput{}, apperr.New(400, "address is invalid")
	}
	username := strings.TrimSpace(in.Username)
	if username == "" {
		return fleet.HostInput{}, apperr.New(400, "username is required")
	}
	if !validSSHUser(username) {
		return fleet.HostInput{}, apperr.New(400, "username is invalid")
	}

	port := 22
	if in.Port != nil {
		port = *in.Port
	}
	if port < 1 || port > 65535 {
		return fleet.HostInput{}, apperr.New(400, "port must be an integer 1-65535")
	}

	auth := "key"
	if in.AuthMethod != nil {
		auth = *in.AuthMethod
	}
	if auth != "key" && auth != "password" {
		return fleet.HostInput{}, apperr.New(400, "authMethod must be 'key' or 'password'")
	}

	keyID := ""
	if in.KeyID != nil {
		keyID = *in.KeyID
	}
	if in.GenerateKey && keyID != "" {
		return fleet.HostInput{}, apperr.New(400, "provide either keyId or generateKey, not both")
	}

	group := ""
	if in.GroupName != nil {
		group = *in.GroupName
	}
	if !validGroupName(group) {
		return fleet.HostInput{}, apperr.New(400, "groupName must be at most 64 characters")
	}
	tags := []string{}
	if in.Tags != nil {
		tags = *in.Tags
	}
	if !validTags(tags) {
		return fleet.HostInput{}, apperr.New(400, "tags are too many or too long")
	}

	return fleet.HostInput{
		Name:        name,
		Address:     address,
		Port:        port,
		Username:    username,
		AuthMethod:  auth,
		KeyID:       keyID,
		GenerateKey: in.GenerateKey,
		GroupName:   group,
		Tags:        tags,
	}, nil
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

func parseHostPatch(r *http.Request) (fleet.HostPatchInput, error) {
	var in hostPatch
	if err := decodeJSON(r, &in); err != nil {
		return fleet.HostPatchInput{}, err
	}

	p := fleet.HostPatchInput{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if !hostNameRe.MatchString(name) {
			return fleet.HostPatchInput{}, apperr.New(400, "name may contain letters, digits, '.', '-', '_'")
		}
		p.Name = &name
	}
	if in.Address != nil {
		address := strings.TrimSpace(*in.Address)
		if address == "" {
			return fleet.HostPatchInput{}, apperr.New(400, "address is required")
		}
		if !validHostAddress(address) {
			return fleet.HostPatchInput{}, apperr.New(400, "address is invalid")
		}
		p.Address = &address
	}
	if in.Port != nil {
		if *in.Port < 1 || *in.Port > 65535 {
			return fleet.HostPatchInput{}, apperr.New(400, "port must be an integer 1-65535")
		}
		p.Port = in.Port
	}
	if in.Username != nil {
		username := strings.TrimSpace(*in.Username)
		if username == "" {
			return fleet.HostPatchInput{}, apperr.New(400, "username is required")
		}
		if !validSSHUser(username) {
			return fleet.HostPatchInput{}, apperr.New(400, "username is invalid")
		}
		p.Username = &username
	}
	if in.AuthMethod != nil {
		if *in.AuthMethod != "key" && *in.AuthMethod != "password" {
			return fleet.HostPatchInput{}, apperr.New(400, "authMethod must be 'key' or 'password'")
		}
		p.AuthMethod = in.AuthMethod
	}
	p.KeyID = in.KeyID
	if in.GroupName != nil {
		if !validGroupName(*in.GroupName) {
			return fleet.HostPatchInput{}, apperr.New(400, "groupName must be at most 64 characters")
		}
		p.GroupName = in.GroupName
	}
	if in.Tags != nil {
		if !validTags(*in.Tags) {
			return fleet.HostPatchInput{}, apperr.New(400, "tags are too many or too long")
		}
		p.Tags = in.Tags
	}
	return p, nil
}

func parseCredentials(r *http.Request) (fleet.CredentialsInput, error) {
	var in struct {
		SSHPassword  *string `json:"sshPassword"`
		SudoPassword *string `json:"sudoPassword"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return fleet.CredentialsInput{}, err
	}
	if in.SSHPassword == nil && in.SudoPassword == nil {
		return fleet.CredentialsInput{}, apperr.New(400, "nothing to update")
	}
	return fleet.CredentialsInput{SSHPassword: in.SSHPassword, SudoPassword: in.SudoPassword}, nil
}

func parseKeyCreate(r *http.Request) (fleet.KeyInput, error) {
	var in struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return fleet.KeyInput{}, err
	}
	name := strings.TrimSpace(in.Name)
	if !validKeyName(name) {
		return fleet.KeyInput{}, apperr.New(400, "name must be 1-100 printable characters")
	}
	keyType := in.Type
	if keyType == "" {
		keyType = "ed25519"
	}
	if keyType != "ed25519" && keyType != "rsa" {
		return fleet.KeyInput{}, apperr.New(400, "type must be 'ed25519' or 'rsa'")
	}
	return fleet.KeyInput{Name: name, Type: keyType}, nil
}

func parseKeyRename(r *http.Request) (string, error) {
	var in struct {
		Name *string `json:"name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return "", err
	}
	if in.Name == nil {
		return "", apperr.New(400, "name is required")
	}
	name := strings.TrimSpace(*in.Name)
	if !validKeyName(name) {
		return "", apperr.New(400, "name must be 1-100 printable characters")
	}
	return name, nil
}
