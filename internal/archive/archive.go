// Package archive builds and reads encrypted Metronome export archives. The
// container is a standard ZIP so it can be moved like any other file, but the
// contents are a single AES-256-GCM payload whose key is derived from a
// user-supplied password (PBKDF2-SHA256). Only the standard library is used.
package archive

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

const (
	Format  = "metronome-export"
	Version = 1

	iterations   = 310_000
	manifestName = "manifest.json"
	payloadName  = "payload.enc"
	magic        = "HLE1"
	saltSize     = 16
	maxPayload   = 64 << 20
)

var (
	// ErrWrongPassword means the archive authenticated but did not open with the
	// supplied password.
	ErrWrongPassword = errors.New("wrong password or corrupt archive")
	// ErrBadArchive means the file is not a Metronome export at all.
	ErrBadArchive = errors.New("not a Metronome export archive")
)

// Manifest is stored in the clear so a tool can identify the archive without
// the password. It carries no secret or identifying data beyond the timestamp.
type Manifest struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	CreatedAt  string `json:"createdAt"`
	Encryption string `json:"encryption"`
	Payload    string `json:"payload"`
}

// File is a plaintext config file stored in the archive beside the encrypted
// payload. Name is a slash-separated path relative to the data directory, such
// as hosts.json or modules/wireguard.json.
type File struct {
	Name string
	Data []byte
}

// Build encrypts payload and returns a ZIP archive containing the manifest, the
// encrypted payload, and any plaintext config files. This is the file offered
// for download.
func Build(payload []byte, password, createdAt string, files []File) ([]byte, error) {
	enc, err := Encrypt(payload, password)
	if err != nil {
		return nil, err
	}
	manifest := Manifest{
		Format:     Format,
		Version:    Version,
		CreatedAt:  createdAt,
		Encryption: "aes-256-gcm/pbkdf2-sha256",
		Payload:    payloadName,
	}
	mb, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if err := writeEntry(zw, manifestName, mb, zip.Deflate); err != nil {
		return nil, err
	}
	seen := map[string]bool{manifestName: true, payloadName: true}
	for _, f := range files {
		if !validEntryName(f.Name) {
			return nil, fmt.Errorf("archive: invalid file name %q", f.Name)
		}
		if seen[f.Name] {
			return nil, fmt.Errorf("archive: duplicate file %q", f.Name)
		}
		seen[f.Name] = true
		if err := writeEntry(zw, f.Name, f.Data, zip.Deflate); err != nil {
			return nil, err
		}
	}
	// Ciphertext is incompressible, so store it as-is.
	if err := writeEntry(zw, payloadName, enc, zip.Store); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func validEntryName(name string) bool {
	if name == "" || path.IsAbs(name) || strings.Contains(name, "\\") {
		return false
	}
	clean := path.Clean(name)
	return clean == name && clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

// Extract validates the archive, decrypts it with password, and returns the
// plaintext payload plus the export timestamp.
func Extract(zipData []byte, password string) ([]byte, string, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return nil, "", ErrBadArchive
	}

	var manifest Manifest
	var haveManifest bool
	var payloadFile *zip.File
	for _, f := range zr.File {
		switch f.Name {
		case manifestName:
			rc, err := f.Open()
			if err != nil {
				return nil, "", ErrBadArchive
			}
			err = json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&manifest)
			rc.Close()
			if err != nil {
				return nil, "", ErrBadArchive
			}
			haveManifest = true
		case payloadName:
			payloadFile = f
		}
	}
	if !haveManifest || manifest.Format != Format || manifest.Version != Version || payloadFile == nil {
		return nil, "", ErrBadArchive
	}

	rc, err := payloadFile.Open()
	if err != nil {
		return nil, "", ErrBadArchive
	}
	defer rc.Close()
	blob, err := io.ReadAll(io.LimitReader(rc, maxPayload+1))
	if err != nil {
		return nil, "", ErrBadArchive
	}
	if len(blob) > maxPayload {
		return nil, "", errors.New("archive payload too large")
	}
	out, err := Decrypt(blob, password)
	if err != nil {
		return nil, "", err
	}
	return out, manifest.CreatedAt, nil
}

// Encrypt seals payload with a key derived from password. Layout:
// magic(4) | salt(16) | nonce(12) | ciphertext+tag.
func Encrypt(payload []byte, password string) ([]byte, error) {
	gcm, salt, err := newGCM(password)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	out := make([]byte, 0, len(magic)+len(salt)+len(nonce)+len(payload)+gcm.Overhead())
	out = append(out, magic...)
	out = append(out, salt...)
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, payload, nil), nil
}

// Decrypt reverses Encrypt.
func Decrypt(blob []byte, password string) ([]byte, error) {
	min := len(magic) + saltSize + 12 + 16
	if len(blob) < min || string(blob[:len(magic)]) != magic {
		return nil, ErrBadArchive
	}
	rest := blob[len(magic):]
	salt := rest[:saltSize]
	nonce := rest[saltSize : saltSize+12]
	sealed := rest[saltSize+12:]

	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, ErrWrongPassword
	}
	return out, nil
}

func newGCM(password string) (cipher.AEAD, []byte, error) {
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	return gcm, salt, nil
}

func writeEntry(zw *zip.Writer, name string, data []byte, method uint16) error {
	h := &zip.FileHeader{Name: name, Method: method}
	h.Modified = time.Now().UTC()
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
