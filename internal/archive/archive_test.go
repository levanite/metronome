package archive

import (
	"archive/zip"
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	payload := []byte(`{"hosts":[{"name":"a"}],"keys":[{"privateKey":"secret"}],"config":{}}`)
	zipData, err := Build(payload, "correct horse battery", "2026-01-02T03:04:05Z")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if !bytes.HasPrefix(zipData, []byte("PK")) {
		t.Fatalf("output is not a zip")
	}

	got, createdAt, err := Extract(zipData, "correct horse battery")
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch")
	}
	if createdAt != "2026-01-02T03:04:05Z" {
		t.Fatalf("createdAt = %q", createdAt)
	}
}

func TestWrongPassword(t *testing.T) {
	zipData, err := Build([]byte("data"), "password-one", "now")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if _, _, err := Extract(zipData, "password-two"); err != ErrWrongPassword {
		t.Fatalf("want ErrWrongPassword, got %v", err)
	}
}

func TestNotAnArchive(t *testing.T) {
	if _, _, err := Extract([]byte("not a zip"), "x"); err != ErrBadArchive {
		t.Fatalf("want ErrBadArchive, got %v", err)
	}
}

func TestManifestTamperRejected(t *testing.T) {
	// A zip with a manifest that does not identify a Homelab export must be
	// rejected before any decryption is attempted.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mw, _ := zw.Create(manifestName)
	_, _ = mw.Write([]byte(`{"format":"something-else","version":1}`))
	pw, _ := zw.Create(payloadName)
	_, _ = pw.Write([]byte("HLE1"))
	if err := zw.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, _, err := Extract(buf.Bytes(), "password"); err != ErrBadArchive {
		t.Fatalf("want ErrBadArchive, got %v", err)
	}
}

func TestDecryptRejectsShortBlob(t *testing.T) {
	if _, err := Decrypt([]byte("HLE1"), "password"); err != ErrBadArchive {
		t.Fatalf("want ErrBadArchive, got %v", err)
	}
}
