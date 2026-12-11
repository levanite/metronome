package remote

import (
	"strings"
	"testing"
)

func TestSocketProxyCommandQuotesPath(t *testing.T) {
	got := socketProxyCommand("/run/user/1000/podman/podman.sock")
	for _, want := range []string{
		"socat - UNIX-CONNECT:'/run/user/1000/podman/podman.sock'",
		"CONTAINER_HOST=unix://'/run/user/1000/podman/podman.sock'",
		"DOCKER_HOST=unix://'/run/user/1000/podman/podman.sock'",
		"podman system dial-stdio",
		"docker system dial-stdio",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("proxy command missing %q:\n%s", want, got)
		}
	}
}
