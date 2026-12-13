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

// keyBlob is the base64 key body. Matching on it ignores options and comments,
// which are common in authorized_keys lines.
func keyBlob(publicKey string) string {
	fields := strings.Fields(strings.TrimSpace(publicKey))
	if len(fields) >= 2 {
		return fields[1]
	}
	return strings.TrimSpace(publicKey)
}

func keyIDB64(publicKey string) string {
	return base64.StdEncoding.EncodeToString([]byte(keyBlob(publicKey)))
}

const keyLineMatch = `{for(i=1;i<=NF;i++) if($i==id){f=1}} END{exit f?0:1}`

func authKeyAddScript(publicKey string) string {
	return fmt.Sprintf(`set -e
KEY=$(printf '%%s' '%s' | base64 -d)
ID=$(printf '%%s' '%s' | base64 -d)
AK="$HOME/.ssh/authorized_keys"
mkdir -p "$HOME/.ssh"
chmod 700 "$HOME/.ssh"
touch "$AK"
chmod 600 "$AK"
if ! awk -v id="$ID" '%s' "$AK"; then
  printf '%%s\n' "$KEY" >> "$AK"
fi
echo @@OK
`, keyB64(publicKey), keyIDB64(publicKey), keyLineMatch)
}

func authKeyRemoveScript(publicKey string) string {
	return fmt.Sprintf(`set -e
KEY=$(printf '%%s' '%s' | base64 -d)
ID=$(printf '%%s' '%s' | base64 -d)
AK="$HOME/.ssh/authorized_keys"
if [ -f "$AK" ]; then
  TMP=$(mktemp "$AK.metronome.XXXXXX")
  trap 'rm -f "$TMP"' EXIT
  awk -v id="$ID" '{keep=1; for(i=1;i<=NF;i++) if($i==id) keep=0; if(keep) print}' "$AK" > "$TMP"
  cat "$TMP" > "$AK"
  chmod 600 "$AK"
  if awk -v id="$ID" '%s' "$AK"; then
    echo "key is still present after removal" >&2
    exit 1
  fi
fi
echo @@OK
`, keyB64(publicKey), keyIDB64(publicKey), keyLineMatch)
}
