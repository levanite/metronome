package remote

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const pingRequest = "GET /_ping HTTP/1.0\r\nHost: localhost\r\nConnection: close\r\n\r\n"

// Tunnel exposes a remote Unix socket as a local Unix socket. Each local
// connection is bridged to the daemon through an SSH session whose remote
// command runs the socket proxy in the login user's shell.
//
// This avoids sshd opening the daemon socket itself: with SELinux enforcing,
// sshd_session_t is not allowed to write the Podman socket, while the user's
// shell is.
type Tunnel struct {
	Path string

	dir    string
	keyDir string
	target Target
	proxy  string
	ln     net.Listener

	mu      sync.Mutex
	cmds    map[*exec.Cmd]struct{}
	lastErr string
	once    sync.Once
}

// ForwardUnix opens a local Unix socket that proxies to remoteSocket on the
// target. It probes the daemon through the proxy before returning, so an
// unreachable or denied socket fails with the remote error instead of a reset
// later. Call Stop when done.
func ForwardUnix(t Target, remoteSocket string, timeout time.Duration) (*Tunnel, error) {
	if t.PrivateKey == "" && t.Password == "" {
		return nil, errors.New("no SSH key or password configured")
	}
	if !strings.HasPrefix(remoteSocket, "/") {
		return nil, errors.New("remote socket must be an absolute path")
	}
	dir, err := os.MkdirTemp("", "metronome-fwd-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }

	keyDir := ""
	if t.PrivateKey != "" {
		if err := os.WriteFile(filepath.Join(dir, "id"), []byte(t.PrivateKey), 0o600); err != nil {
			cleanup()
			return nil, err
		}
		keyDir = dir
	}

	path := filepath.Join(dir, "engine.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		cleanup()
		return nil, err
	}

	tun := &Tunnel{
		Path:   path,
		dir:    dir,
		keyDir: keyDir,
		target: t,
		proxy:  socketProxyCommand(remoteSocket),
		ln:     ln,
		cmds:   map[*exec.Cmd]struct{}{},
	}
	go tun.serve()

	start := time.Now()
	if err := tun.probe(timeout); err != nil {
		tun.Stop()
		return nil, err
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		log.Printf("ssh forward setup took %s", elapsed.Round(100*time.Millisecond))
	}
	return tun, nil
}

// Stop closes the listener and any active proxy sessions.
func (t *Tunnel) Stop() {
	t.once.Do(func() {
		_ = t.ln.Close()
		t.mu.Lock()
		cmds := make([]*exec.Cmd, 0, len(t.cmds))
		for cmd := range t.cmds {
			cmds = append(cmds, cmd)
		}
		t.mu.Unlock()
		for _, cmd := range cmds {
			killGroup(cmd)
		}
		_ = os.RemoveAll(t.dir)
	})
}

func (t *Tunnel) serve() {
	for {
		conn, err := t.ln.Accept()
		if err != nil {
			return
		}
		go t.handle(conn)
	}
}

func (t *Tunnel) handle(conn net.Conn) {
	defer conn.Close()

	name, args, env := sshInvocation(t.target, t.keyDir)
	args = append(args, "--", t.target.Username+"@"+t.target.Address, t.proxy)
	cmd := exec.Command(name, args...)
	cmd.Env = env
	cmd.Stdin = conn
	cmd.Stdout = conn
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		t.setErr(err.Error())
		return
	}
	t.track(cmd)
	err := cmd.Wait()
	t.untrack(cmd)
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			t.setErr(msg)
		}
	}
}

// probe sends a Docker API ping through the proxy to confirm the daemon is
// reachable before callers start using the tunnel.
func (t *Tunnel) probe(timeout time.Duration) error {
	t.setErr("")
	conn, err := net.DialTimeout("unix", t.Path, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	if _, err := io.WriteString(conn, pingRequest); err != nil {
		return err
	}
	if _, err := io.WriteString(conn, pingRequest); err != nil {
		return err
	}
	// Read only the status line. Waiting for EOF holds the probe open until the
	// read deadline because the daemon may keep the connection alive.
	line, readErr := bufio.NewReader(io.LimitReader(conn, 4096)).ReadString('\n')
	text := string(line)
	if strings.Contains(text, " 200 ") || strings.Contains(text, "OK") {
		return nil
	}
	if msg := t.takeErr(); msg != "" {
		return errors.New(msg)
	}
	if readErr != nil {
		return readErr
	}
	return errors.New("daemon did not answer the socket probe")
}

func (t *Tunnel) track(cmd *exec.Cmd) {
	t.mu.Lock()
	t.cmds[cmd] = struct{}{}
	t.mu.Unlock()
}

func (t *Tunnel) untrack(cmd *exec.Cmd) {
	t.mu.Lock()
	delete(t.cmds, cmd)
	t.mu.Unlock()
}

func (t *Tunnel) setErr(msg string) {
	t.mu.Lock()
	t.lastErr = msg
	t.mu.Unlock()
}

func (t *Tunnel) takeErr() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	msg := t.lastErr
	t.lastErr = ""
	return msg
}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// socketProxyCommand bridges stdio to the daemon socket from the login shell.
// socat is tried first, then the engine's own dial-stdio helper.
func socketProxyCommand(socketPath string) string {
	q := ShellQuote(socketPath)
	return `if command -v socat >/dev/null 2>&1; then exec socat - UNIX-CONNECT:` + q + `; fi
if command -v podman >/dev/null 2>&1; then exec env CONTAINER_HOST=unix://` + q + ` podman system dial-stdio; fi
if command -v docker >/dev/null 2>&1; then exec env DOCKER_HOST=unix://` + q + ` docker system dial-stdio; fi
echo "no socket proxy on the target (need socat, podman, or docker)" >&2
exit 1`
}
