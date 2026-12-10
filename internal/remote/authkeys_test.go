package remote

import (
	"strings"
	"testing"
)

func TestKeyIdentityIgnoresComment(t *testing.T) {
	a := keyIdentity("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc homelab:old")
	b := keyIdentity("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc homelab:new")
	if a != b {
		t.Fatalf("identity should ignore comment: %q != %q", a, b)
	}
	if keyIdentity("ssh-rsa AAAAB3 x") == keyIdentity("ssh-ed25519 AAAAC3 x") {
		t.Fatal("different key types should differ")
	}
}

func TestAuthKeyScriptsEmbedKey(t *testing.T) {
	pub := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc homelab:x"
	b64 := keyB64(pub)

	add := authKeyAddScript(pub)
	if !strings.Contains(add, b64) || !strings.Contains(add, "authorized_keys") {
		t.Fatal("add script missing key or path")
	}

	remove := authKeyRemoveScript(pub)
	if !strings.Contains(remove, b64) || !strings.Contains(remove, "authorized_keys") {
		t.Fatal("remove script missing key or path")
	}
}

func TestAuthKeyScriptsEmbedIdentity(t *testing.T) {
	pub := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc homelab:x"
	id := keyIDB64(pub)
	if id == "" {
		t.Fatal("identity is empty")
	}
	for _, script := range []string{authKeyAddScript(pub), authKeyRemoveScript(pub)} {
		if !strings.Contains(script, id) {
			t.Fatal("script does not embed the key identity")
		}
	}
}
