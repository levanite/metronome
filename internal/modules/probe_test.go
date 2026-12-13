package modules

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"metronome/internal/store"
)

func TestParseOSReleaseCapsValues(t *testing.T) {
	id, name := parseOSRelease("ID=" + strings.Repeat("a", 500) + "\nNAME=\"" + strings.Repeat("b", 500) + "\x01\"\n")
	if len(id) != 64 || len(name) != 128 {
		t.Fatalf("lengths id=%d name=%d", len(id), len(name))
	}
	if strings.ContainsRune(name, 0x01) {
		t.Fatal("control character survived")
	}
}

func TestParseOSRelease(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantID   string
		wantName string
	}{
		{
			name:     "quoted values",
			input:    "NAME=\"Ubuntu\"\nID=ubuntu\nVERSION_ID=\"24.04\"\n",
			wantID:   "ubuntu",
			wantName: "Ubuntu",
		},
		{
			name:     "single quotes and mixed case id",
			input:    "NAME='Fedora Linux'\nID=Fedora\n",
			wantID:   "fedora",
			wantName: "Fedora Linux",
		},
		{name: "missing name falls back to id", input: "ID=alpine\n", wantID: "alpine", wantName: "alpine"},
		{name: "empty", input: "", wantID: "", wantName: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, name := parseOSRelease(tc.input)
			if id != tc.wantID || name != tc.wantName {
				t.Fatalf("parseOSRelease = (%q, %q), want (%q, %q)", id, name, tc.wantID, tc.wantName)
			}
		})
	}
}

func TestProbeTimeoutFromConfig(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}

	if got := probeTimeout(st); got != probeDefaultTimeout {
		t.Fatalf("default timeout = %v", got)
	}

	set := func(v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		cfg := st.ModuleConfig()
		cfg["probe"] = raw
		if err := st.SetModuleConfig(cfg); err != nil {
			t.Fatal(err)
		}
	}

	set(probeConfig{TimeoutMs: 750})
	if got := probeTimeout(st); got != 750*time.Millisecond {
		t.Fatalf("configured timeout = %v", got)
	}

	set(probeConfig{TimeoutMs: -1})
	if got := probeTimeout(st); got != probeDefaultTimeout {
		t.Fatalf("invalid timeout = %v, want default", got)
	}

	set(probeConfig{TimeoutMs: 120000})
	if got := probeTimeout(st); got != probeMaxTimeout {
		t.Fatalf("clamped timeout = %v, want %v", got, probeMaxTimeout)
	}

	cfg := st.ModuleConfig()
	cfg["probe"] = json.RawMessage(`{"timeoutMs":"fast"}`)
	if err := st.SetModuleConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got := probeTimeout(st); got != probeDefaultTimeout {
		t.Fatalf("malformed config timeout = %v, want default", got)
	}
}
