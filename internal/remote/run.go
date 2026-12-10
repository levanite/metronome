package remote

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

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
	return runWithTimeout(t, script, true, timeout)
}

func run(t Target, script string, useSudo bool) (string, error) {
	return runWithTimeout(t, script, useSudo, 25*time.Second)
}

func runWithTimeout(t Target, script string, useSudo bool, timeout time.Duration) (string, error) {
	if t.PrivateKey == "" && t.Password == "" {
		return "", errors.New("no SSH key or password configured")
	}

	remoteCmd := buildRemoteCommand(t, script, useSudo)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	base := []string{
		"-p", strconv.Itoa(t.Port),
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=5",
	}

	var cmd *exec.Cmd
	var stdin string

	if t.PrivateKey != "" {
		dir, err := os.MkdirTemp("", "homelab-run-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)

		keyPath := filepath.Join(dir, "id")
		if err := os.WriteFile(keyPath, []byte(t.PrivateKey), 0o600); err != nil {
			return "", err
		}

		args := append([]string{"-i", keyPath, "-o", "BatchMode=yes"}, base...)
		args = append(args, "--", t.Username+"@"+t.Address, remoteCmd)
		cmd = exec.CommandContext(ctx, "ssh", args...)
	} else {
		// Password auth via sshpass; the password travels in SSHPASS, not argv.
		args := append([]string{
			"-o", "PreferredAuthentications=password",
			"-o", "PubkeyAuthentication=no",
		}, base...)
		args = append(args, "--", t.Username+"@"+t.Address, remoteCmd)
		cmd = exec.CommandContext(ctx, "sshpass", append([]string{"-e", "ssh"}, args...)...)
		cmd.Env = append(os.Environ(), "SSHPASS="+t.Password)
	}

	if useSudo && t.Username != "root" && t.SudoPassword != "" {
		stdin = t.SudoPassword + "\n"
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}

	out, err := cmd.CombinedOutput()
	text := string(out)
	if err != nil {
		return text, errors.New(strings.TrimSpace(text) + " " + err.Error())
	}
	return text, nil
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
