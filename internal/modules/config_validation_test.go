package modules

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"homelab/internal/store"
)

func TestValidateModuleConfigs(t *testing.T) {
	pub := strings.Repeat("A", 43) + "="
	cases := []struct {
		name    string
		mod     *Module
		raw     string
		wantErr bool
	}{
		{"probe valid", Probe(), `{"timeoutMs":500}`, false},
		{"probe empty", Probe(), `{}`, false},
		{"probe negative", Probe(), `{"timeoutMs":-1}`, true},
		{"probe too large", Probe(), `{"timeoutMs":60001}`, true},
		{"probe typo", Probe(), `{"timeout":500}`, true},
		{"probe wrong type", Probe(), `{"timeoutMs":"fast"}`, true},

		{"kernel valid", Kernel(), `{"groups":{"edge":{"vm.swappiness":"10"}},"hosts":{"h1":{"net.ipv4.ip_forward":"1"}}}`, false},
		{"kernel bad group", Kernel(), `{"groups":{"bad group":{}}}`, true},
		{"kernel bad key", Kernel(), `{"hosts":{"h1":{"bad key":"1"}}}`, true},
		{"kernel typo", Kernel(), `{"host":{"h1":{}}}`, true},

		{"wireguard hooks valid", WireGuard(), `{"hooks":{"h1":{"wg0":{"postUp":["nft -f x"],"postDown":[]}}}}`, false},
		{"wireguard hook newline", WireGuard(), `{"hooks":{"h1":{"wg0":{"postUp":["a\nb"]}}}}`, true},
		{"wireguard interface valid", WireGuard(),
			`{"interfaces":{"h1":{"wg0":{"addresses":["10.0.0.1/24"],"listenPort":51820,"privateKeyFile":"/etc/wireguard/wg0.key","peers":[{"publicKey":"` + pub + `","allowedIPs":["10.0.0.2/32"],"endpoint":"192.168.1.2:51820","persistentKeepalive":25}]}}}}`, false},
		{"wireguard bad address", WireGuard(), `{"interfaces":{"h1":{"wg0":{"addresses":["10.0.0.1"]}}}}`, true},
		{"wireguard bad public key", WireGuard(), `{"interfaces":{"h1":{"wg0":{"publicKey":"nope"}}}}`, true},
		{"wireguard bad endpoint", WireGuard(), `{"interfaces":{"h1":{"wg0":{"peers":[{"publicKey":"` + pub + `","endpoint":"nope"}]}}}}`, true},
		{"wireguard bad private key path", WireGuard(), `{"interfaces":{"h1":{"wg0":{"privateKeyFile":"relative.key"}}}}`, true},
		{"wireguard unknown field", WireGuard(), `{"interfaces":{"h1":{"wg0":{"foo":1}}}}`, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			err = tc.mod.ValidateConfig(st, json.RawMessage(tc.raw))
			if tc.wantErr && err == nil {
				t.Fatal("expected validation error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}
