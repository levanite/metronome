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

type LoginResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Code   int    `json:"code,omitempty"`
}

// GenerateKeypair runs ssh-keygen in a temp dir, reads the result, then deletes
// the on-disk copy. The caller must encrypt the private key; it is never
// returned to a client.
func GenerateKeypair(name, keyType string) (privateKey, publicKey string, err error) {
	dir, err := os.MkdirTemp("", "homelab-key-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(dir)

	keyPath := filepath.Join(dir, "id")
	args := []string{"-t", keyType, "-N", "", "-C", "homelab:" + name, "-f", keyPath}
	if keyType == "rsa" {
		args = append(args, "-b", "4096")
	}
	cmd := exec.Command("ssh-keygen", args...)
	cmd.Env = childEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", "", errors.New(strings.TrimSpace(string(out)) + ": " + err.Error())
	}

	priv, err := os.ReadFile(keyPath)
	if err != nil {
		return "", "", err
	}
	pub, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		return "", "", err
	}
	return string(priv), strings.TrimSpace(string(pub)), nil
}

// TestLogin attempts a non-interactive SSH login with the given private key.
func TestLoginPassword(address string, port int, username, password string) LoginResult {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	args := []string{
		"-F", "/dev/null",
		"-p", strconv.Itoa(port),
		// BatchMode disables password prompting, so it cannot be used with
		// sshpass here.
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=5",
		"-o", "PreferredAuthentications=password",
		"-o", "PubkeyAuthentication=no",
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none",
		"-o", "ForwardAgent=no",
		"-o", "LogLevel=ERROR",
		"--",
		username + "@" + address,
		"true",
	}
	cmd := exec.CommandContext(ctx, "sshpass", append([]string{"-e", "ssh"}, args...)...)
	cmd.Env = childEnv("SSHPASS=" + password)
	out, err := cmd.CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return LoginResult{Output: "login timed out", Code: -1}
	}
	if err != nil {
		code := 0
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		}
		return LoginResult{Output: strings.TrimSpace(string(out)), Code: code}
	}
	return LoginResult{OK: true, Output: strings.TrimSpace(string(out))}
}

func TestLogin(address string, port int, username, privateKey string) LoginResult {
	dir, err := os.MkdirTemp("", "homelab-ssh-")
	if err != nil {
		return LoginResult{Output: err.Error()}
	}
	defer os.RemoveAll(dir)

	keyPath := filepath.Join(dir, "id")
	if err := os.WriteFile(keyPath, []byte(privateKey), 0o600); err != nil {
		return LoginResult{Output: err.Error()}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	args := []string{
		"-F", "/dev/null",
		"-i", keyPath,
		"-p", strconv.Itoa(port),
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=5",
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none",
		"-o", "ForwardAgent=no",
		"-o", "LogLevel=ERROR",
		"--",
		username + "@" + address,
		"true",
	}
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Env = childEnv()
	out, err := cmd.CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return LoginResult{Output: "login timed out", Code: -1}
	}
	if err != nil {
		code := 0
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		}
		return LoginResult{Output: strings.TrimSpace(string(out)), Code: code}
	}
	return LoginResult{OK: true, Output: strings.TrimSpace(string(out))}
}
