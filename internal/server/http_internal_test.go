package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"metronome/internal/apperr"
	"metronome/internal/store"
)

func TestDecodeJSONIsStrict(t *testing.T) {
	type input struct {
		Name string `json:"name"`
	}
	cases := []struct {
		name string
		body string
		code int
	}{
		{"empty", "", http.StatusBadRequest},
		{"trailing", `{"name":"a"}junk`, http.StatusBadRequest},
		{"second value", `{"name":"a"}{"name":"b"}`, http.StatusBadRequest},
		{"unknown field", `{"name":"a","bogus":1}`, http.StatusBadRequest},
		{"oversize", strings.Repeat(" ", (1<<20)+1), http.StatusRequestEntityTooLarge},
		{"valid", `{"name":"a"}`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var in input
			err := decodeJSON(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)), &in)
			if tc.code == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			apiErr, ok := err.(*apperr.Error)
			if !ok || apiErr.Code != tc.code {
				t.Fatalf("expected %d, got %#v", tc.code, err)
			}
		})
	}
}

func TestMaintenanceFlagFailsClosed(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		content string
		dir     bool
		active  bool
	}{
		{"missing", "", false, false},
		{"active", `{"active":true}`, false, true},
		{"inactive", `{"active":false}`, false, true},
		{"null", `null`, false, true},
		{"empty object", `{}`, false, true},
		{"garbage", `not json`, false, true},
		{"directory", "", true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-")+".flag")
			if tc.name == "missing" {
				path = filepath.Join(dir, "absent.flag")
			} else if tc.dir {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := readMaintenanceFlag(path); got != tc.active {
				t.Fatalf("readMaintenanceFlag = %v, want %v", got, tc.active)
			}
		})
	}
}

func TestMaintenanceTransitionsAreSerialized(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "maintenance.flag")
	s := &Server{opts: Options{Store: st, MaintenancePath: path}}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(active bool) {
			defer wg.Done()
			body := `{"active":false}`
			if active {
				body = `{"active":true}`
			}
			req := httptest.NewRequest(http.MethodPut, "/api/maintenance", strings.NewReader(body))
			if _, _, err := s.setMaintenance(req); err != nil {
				t.Errorf("setMaintenance: %v", err)
			}
		}(i%2 == 0)
	}
	wg.Wait()

	_, statErr := os.Stat(path)
	flagExists := statErr == nil
	if s.MaintenanceActive() != flagExists {
		t.Fatalf("maintenance=%v but flag exists=%v", s.MaintenanceActive(), flagExists)
	}
}

func TestEmptyBodyDoesNotExitMaintenance(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Store: st}}
	s.maintenance.Store(true)

	req := httptest.NewRequest(http.MethodPut, "/api/maintenance", strings.NewReader(""))
	if _, _, err := s.setMaintenance(req); err == nil {
		t.Fatal("empty body should be rejected")
	}
	if !s.MaintenanceActive() {
		t.Fatal("empty body cleared maintenance")
	}
}
