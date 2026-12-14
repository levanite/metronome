package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// maxRemoteOutput caps what a host can make the controller buffer. Command
// output is also the only channel markers are read from.
const maxRemoteOutput = 1 << 20

// Target describes how to reach a host. Private material is used locally and
// never logged.
type Target struct {
	Address      string
	Port         int
	Username     string
	PrivateKey   string // decrypted SSH key (used locally for auth)
	Password     string // SSH password (only if no key)
	SudoPassword string // privilege-escalation password (fed on stdin)
}

// Run executes a shell script with privilege escalation (sudo) when needed.
func Run(t Target, script string) (string, error) {
	return run(t, script, true)
}

// RunUser executes a script as the SSH login user, without sudo (e.g. editing
// that user's own authorized_keys).
func RunUser(t Target, script string) (string, error) {
	return run(t, script, false)
}

// RunTimeout is Run with an explicit timeout, for scripts that may take longer
// than the default (e.g. SMART queries on spinning disks).
func RunTimeout(t Target, script string, timeout time.Duration) (string, error) {
	return runWithTimeout(t, script, true, timeout, "")
}

// RunUserTimeout is RunUser with an explicit timeout.
func RunUserTimeout(t Target, script string, timeout time.Duration) (string, error) {
	return runWithTimeout(t, script, false, timeout, "")
}

// RunUserStdinTimeout is RunUserTimeout with extra bytes written to the remote
// command's stdin. It lets a script read a secret without placing it in argv.
func RunUserStdinTimeout(t Target, script, stdin string, timeout time.Duration) (string, error) {
	return runWithTimeout(t, script, false, timeout, stdin)
}

func run(t Target, script string, useSudo bool) (string, error) {
	return runWithTimeout(t, script, useSudo, 25*time.Second, "")
}

func runWithTimeout(t Target, script string, useSudo bool, timeout time.Duration, stdin string) (string, error) {
	if t.PrivateKey == "" && t.Password == "" {
		return "", errors.New("no SSH key or password configured")
	}

	remoteCmd := buildRemoteCommand(t, script, useSudo)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	keyDir := ""
	if t.PrivateKey != "" {
		dir, err := os.MkdirTemp("", "metronome-run-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
		if err := os.WriteFile(filepath.Join(dir, "id"), []byte(t.PrivateKey), 0o600); err != nil {
			return "", err
		}
		keyDir = dir
	}

	name, args, env := sshInvocation(t, keyDir)
	args = append(args, "--", t.Username+"@"+t.Address, remoteCmd)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env

	if stdin == "" && useSudo && t.Username != "root" && t.SudoPassword != "" {
		stdin = t.SudoPassword + "\n"
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}

	var stdout, stderr cappedBuffer
	stdout.limit = maxRemoteOutput
	stderr.limit = maxRemoteOutput
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := redact(stdout.String(), t)
	if err != nil {
		msg := strings.TrimSpace(redact(stderr.String(), t))
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		if msg == "" {
			return out, err
		}
		return out, fmt.Errorf("%s: %w", msg, err)
	}
	return out, nil
}

// cappedBuffer keeps at most limit bytes but reports the full write so the
// child sees a successful write. Markers are parsed from stdout only.
type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else {
		b.truncated = true
	}
	return n, nil
}

func (b *cappedBuffer) String() string {
	if !b.truncated {
		return b.buf.String()
	}
	return b.buf.String() + "\n[output truncated]"
}

// childEnv keeps the controller's token, passphrase, and agent socket out of
// the ssh process while preserving what ssh needs to work.
func childEnv(extra ...string) []string {
	env := []string{"LC_ALL=C", "TERM=dumb"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		env = append(env, "HOME="+home)
	}
	if path := os.Getenv("PATH"); path != "" {
		env = append(env, "PATH="+path)
	}
	return append(env, extra...)
}

// sshInvocation returns the local command that opens an SSH connection to t.
// keyDir holds the private key file "id" when key auth is used; password auth
// goes through sshpass with the password in SSHPASS, never in argv.
func sshInvocation(t Target, keyDir string) (name string, args []string, env []string) {
	base := []string{
		"-F", "/dev/null",
		"-p", strconv.Itoa(t.Port),
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=5",
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none",
		"-o", "ForwardAgent=no",
		"-o", "LogLevel=ERROR",
	}
	if t.PrivateKey != "" {
		args = append([]string{"-i", filepath.Join(keyDir, "id"), "-o", "BatchMode=yes"}, base...)
		return "ssh", args, childEnv()
	}
	args = append([]string{
		"-o", "PreferredAuthentications=password",
		"-o", "PubkeyAuthentication=no",
	}, base...)
	return "sshpass", append([]string{"-e", "ssh"}, args...), childEnv("SSHPASS=" + t.Password)
}

// LocalEnv is the filtered environment for helper processes the controller runs
// itself, plus any extra KEY=VALUE entries.
func LocalEnv(extra ...string) []string {
	return childEnv(extra...)
}

func redact(text string, t Target) string {
	for _, secret := range []string{t.SudoPassword, t.Password} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}

func buildRemoteCommand(t Target, script string, useSudo bool) string {
	quoted := ShellQuote(script)
	if !useSudo || t.Username == "root" {
		return "sh -c " + quoted
	}
	if t.SudoPassword != "" {
		return "sudo -S -p '' sh -c " + quoted
	}
	return "sudo -n sh -c " + quoted
}

// ShellQuote wraps a script in single quotes, escaping any embedded quotes.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
