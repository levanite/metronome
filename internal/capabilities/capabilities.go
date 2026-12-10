package capabilities

import "os/exec"

// Tools the platform can shell out to. Modules declare which of these they
// need; the registry marks a module unavailable when a dependency is missing.
// This lets "minimal" and "full" be the same codebase with different toolchains.
var Tools = []string{
	"ssh",
	"ssh-keygen",
	"sshpass",
	"ansible",
	"ansible-playbook",
	"ansible-vault",
	"sops",
	"wg",
	"docker",
	"smartctl",
	"ipmitool",
}

func Detect() map[string]bool {
	present := make(map[string]bool, len(Tools))
	for _, tool := range Tools {
		if _, err := exec.LookPath(tool); err == nil {
			present[tool] = true
		}
	}
	return present
}
