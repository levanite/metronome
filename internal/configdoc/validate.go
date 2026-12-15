package configdoc

import (
	"net"
	"regexp"
	"strings"
)

var (
	hostNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	sshUserRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
	sshAddressRe = regexp.MustCompile(`^[A-Za-z0-9._:%\[\]][A-Za-z0-9._:%\[\]%-]{0,254}$`)
	hostIDRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	keyTypeRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

// MaxConfigDepth keeps module config shallow enough for the config editor's
// JSON.stringify and for predictable validation.
const MaxConfigDepth = 64

func JSONDepth(raw []byte) int {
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

func ValidHostName(s string) bool { return hostNameRe.MatchString(s) }

func ValidHostID(s string) bool { return hostIDRe.MatchString(s) }

// ValidSSHUser and ValidHostAddress keep user-supplied fields from being parsed
// as ssh options (for example a username like "-oProxyCommand=...").
func ValidSSHUser(s string) bool { return sshUserRe.MatchString(s) }

func ValidHostAddress(s string) bool {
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

func ValidKeyType(s string) bool { return keyTypeRe.MatchString(strings.TrimSpace(s)) }

func ValidGroupName(s string) bool { return len(s) <= 64 }

func ValidTags(tags []string) bool {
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

// ValidKeyName rejects control characters and overlong names. A key name becomes
// an ssh-keygen comment, so an embedded newline could inject an extra
// authorized_keys line when the key is installed.
func ValidKeyName(name string) bool {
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
