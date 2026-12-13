package modules

import (
	"encoding/json"
	"strings"
	"testing"

	"metronome/internal/store"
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
		{"kernel unknown host", Kernel(), `{"hosts":{"nope":{"net.ipv4.ip_forward":"1"}}}`, true},

		{"wireguard hooks valid", WireGuard(), `{"h1/wg0":{"postUp":["nft -f x"],"postDown":[]}}`, false},
		{"wireguard hook newline", WireGuard(), `{"h1/wg0":{"postUp":["a\nb"]}}`, true},
		{"wireguard hook unknown host", WireGuard(), `{"nope/wg0":{}}`, true},
		{"wireguard interface valid", WireGuard(),
			`{"h1/wg0":{"addresses":["10.0.0.1/24"],"listenPort":51820,"privateKeyFile":"/etc/wireguard/wg0.key","peers":[{"publicKey":"` + pub + `","allowedIPs":["10.0.0.2/32"],"endpoint":"192.168.1.2:51820","persistentKeepalive":25}]}}`, false},
		{"wireguard bad address", WireGuard(), `{"h1/wg0":{"addresses":["10.0.0.1"]}}`, true},
		{"wireguard bad public key", WireGuard(), `{"h1/wg0":{"publicKey":"nope"}}`, true},
		{"wireguard bad endpoint", WireGuard(), `{"h1/wg0":{"peers":[{"publicKey":"` + pub + `","endpoint":"nope"}]}}`, true},
		{"wireguard unknown interface host", WireGuard(), `{"nope/wg0":{}}`, true},
		{"wireguard unknown peer host", WireGuard(), `{"h1/wg0":{"peers":[{"publicKey":"` + pub + `","hostId":"nope"}]}}`, true},
		{"wireguard bad private key path", WireGuard(), `{"h1/wg0":{"privateKeyFile":"relative.key"}}`, true},
		{"wireguard unknown field", WireGuard(), `{"h1/wg0":{"foo":1}}`, true},
		{"wireguard bad key", WireGuard(), `{"h1":{"wg0":{}}}`, true},
		{"wireguard legacy shape rejected", WireGuard(),
			`{"hooks":{"h1":{"wg0":{"postUp":["nft -f x"]}}},"interfaces":{"h1":{"wg0":{"addresses":["10.0.0.1/24"]}}}}`, true},
	}

	hosts := []store.Host{{ID: "h1"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.mod.ValidateConfig(hosts, json.RawMessage(tc.raw))
			if tc.wantErr && err == nil {
				t.Fatal("expected validation error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}
