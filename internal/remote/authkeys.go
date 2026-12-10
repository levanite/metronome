package remote

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// AuthKeyAdd appends a public key to the login user's authorized_keys if its
// identity (type + key, ignoring the comment) is not already present.
//
// Only the public key is sent; the private key never leaves the controller.
func AuthKeyAdd(t Target, publicKey string) error {
	out, err := RunUser(t, authKeyAddScript(publicKey))
	if err != nil {
		return err
	}
	if !strings.Contains(out, "@@OK") {
		return fmt.Errorf("remote host did not confirm the authorized_keys update")
	}
	return nil
}

// AuthKeyRemove deletes authorized_keys lines whose identity matches the given
// public key (comment-insensitive).
func AuthKeyRemove(t Target, publicKey string) error {
	out, err := RunUser(t, authKeyRemoveScript(publicKey))
	if err != nil {
		return err
	}
	if !strings.Contains(out, "@@OK") {
		return fmt.Errorf("remote host did not confirm the authorized_keys update")
	}
	return nil
}

// keyIdentity is the "type base64blob" pair, without the trailing comment.
func keyIdentity(publicKey string) string {
	fields := strings.Fields(strings.TrimSpace(publicKey))
	if len(fields) >= 2 {
		return fields[0] + " " + fields[1]
	}
	return strings.TrimSpace(publicKey)
}

func keyB64(publicKey string) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(publicKey)))
}

func keyIDB64(publicKey string) string {
	return base64.StdEncoding.EncodeToString([]byte(keyIdentity(publicKey)))
}

func authKeyAddScript(publicKey string) string {
	return fmt.Sprintf(`set -e
KEY=$(printf '%%s' '%s' | base64 -d)
ID=$(printf '%%s' '%s' | base64 -d)
AK="$HOME/.ssh/authorized_keys"
mkdir -p "$HOME/.ssh"
chmod 700 "$HOME/.ssh"
touch "$AK"
chmod 600 "$AK"
if ! awk -v id="$ID" '($1" "$2)==id{f=1} END{exit f?0:1}' "$AK"; then
  printf '%%s\n' "$KEY" >> "$AK"
fi
echo @@OK
`, keyB64(publicKey), keyIDB64(publicKey))
}

func authKeyRemoveScript(publicKey string) string {
	return fmt.Sprintf(`set -e
KEY=$(printf '%%s' '%s' | base64 -d)
ID=$(printf '%%s' '%s' | base64 -d)
AK="$HOME/.ssh/authorized_keys"
if [ -f "$AK" ]; then
  awk -v id="$ID" '($1" "$2)!=id' "$AK" > "$AK.homelab-tmp"
  mv "$AK.homelab-tmp" "$AK"
  chmod 600 "$AK"
fi
echo @@OK
`, keyB64(publicKey), keyIDB64(publicKey))
}
