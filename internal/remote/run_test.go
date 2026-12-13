package remote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeSSH(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "ssh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestRunIgnoresMarkersFromStderr(t *testing.T) {
	fakeSSH(t, "printf '@@PUB evil\\n' >&2\nprintf '@@PUB real\\n@@DONE\\n'\n")
	out, err := Run(Target{Address: "example", Port: 22, Username: "root", PrivateKey: "key"}, "true")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "evil") {
		t.Fatalf("stderr marker leaked into stdout: %q", out)
	}
	if !strings.Contains(out, "@@PUB real") || !strings.Contains(out, "@@DONE") {
		t.Fatalf("stdout markers missing: %q", out)
	}
}

func TestRunRedactsPasswords(t *testing.T) {
	// The fake ssh echoes stdin, which contains the sudo password.
	fakeSSH(t, "while IFS= read -r line; do echo \"$line\"; done\n")
	out, err := Run(Target{Address: "example", Port: 22, Username: "ubuntu", PrivateKey: "key", SudoPassword: "hunter2-secret"}, "true")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "hunter2-secret") {
		t.Fatalf("sudo password was not redacted: %q", out)
	}
	if !strings.Contains(out, "[redacted]") {
		t.Fatalf("expected redaction marker: %q", out)
	}
}

func TestChildEnvDropsSecrets(t *testing.T) {
	t.Setenv("METRONOME_TOKEN", "token-secret")
	t.Setenv("METRONOME_PASSPHRASE", "passphrase-secret")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	for _, entry := range childEnv() {
		if strings.Contains(entry, "token-secret") || strings.Contains(entry, "passphrase-secret") || strings.Contains(entry, "agent.sock") {
			t.Fatalf("child env leaked controller state: %q", entry)
		}
	}
}

func TestSSHInvocationHasNoControlMaster(t *testing.T) {
	_, keyArgs, _ := sshInvocation(Target{Address: "host", Port: 22, Username: "user", PrivateKey: "key"}, "/tmp")
	_, passArgs, _ := sshInvocation(Target{Address: "host", Port: 22, Username: "user", Password: "pass"}, "/tmp")
	for _, args := range [][]string{keyArgs, passArgs} {
		if strings.Contains(strings.Join(args, " "), "ControlMaster") {
			t.Fatalf("plain invocation should not multiplex: %q", strings.Join(args, " "))
		}
	}
}

func TestCappedBufferTruncates(t *testing.T) {
	var b cappedBuffer
	b.limit = 4
	if n, err := b.Write([]byte("abcdef")); err != nil || n != 6 {
		t.Fatalf("write = %d, %v", n, err)
	}
	got := b.String()
	if !strings.HasPrefix(got, "abcd") || !strings.Contains(got, "truncated") {
		t.Fatalf("unexpected capped output: %q", got)
	}
}
