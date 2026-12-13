package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeyIdentityIgnoresComment(t *testing.T) {
	a := keyIdentity("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc metronome:old")
	b := keyIdentity("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc metronome:new")
	if a != b {
		t.Fatalf("identity should ignore comment: %q != %q", a, b)
	}
	if keyIdentity("ssh-rsa AAAAB3 x") == keyIdentity("ssh-ed25519 AAAAC3 x") {
		t.Fatal("different key types should differ")
	}
}

func TestAuthKeyScriptsEmbedKey(t *testing.T) {
	pub := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc metronome:x"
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

func runAuthScript(t *testing.T, home, script string) string {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("script failed: %v\n%s", err, out)
	}
	return string(out)
}

func TestAuthKeyRemoveHandlesOptions(t *testing.T) {
	pub := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc comment"
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sshDir, "authorized_keys")
	line := `no-pty,command="echo hi" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc old` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	out := runAuthScript(t, home, authKeyRemoveScript(pub))
	if !strings.Contains(out, "@@OK") {
		t.Fatalf("missing confirmation: %q", out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "AAAAC3NzaC1lZDI1NTE5AAAAIabc") {
		t.Fatalf("key with options was not removed: %s", data)
	}
}

func TestAuthKeyRemovePreservesSymlink(t *testing.T) {
	pub := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc comment"
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "dotfiles_authorized_keys")
	if err := os.WriteFile(target, []byte(pub+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(sshDir, "authorized_keys")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	runAuthScript(t, home, authKeyRemoveScript(pub))
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("authorized_keys symlink was replaced")
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "AAAAC3NzaC1lZDI1NTE5AAAAIabc") {
		t.Fatalf("symlink target still contains the key: %s", data)
	}
}

func TestAuthKeyAddWithOptionsPresentDoesNotDuplicate(t *testing.T) {
	pub := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc comment"
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sshDir, "authorized_keys")
	line := `from="192.0.2.0/24" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc old` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	runAuthScript(t, home, authKeyAddScript(pub))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "AAAAC3NzaC1lZDI1NTE5AAAAIabc") != 1 {
		t.Fatalf("key was duplicated: %s", data)
	}
}

func TestAuthKeyScriptsEmbedIdentity(t *testing.T) {
	pub := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIabc metronome:x"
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
