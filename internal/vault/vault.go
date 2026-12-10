package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"homelab/internal/store"
)

// Encrypt-at-rest for secrets held by the controller. Uses stdlib primitives
// (PBKDF2-SHA256 KDF + AES-256-GCM). This is an interim container format; the
// full build is expected to add ansible-vault / age import-export.
//
// Format: v1:<nonce-b64>:<sealed-b64>   (sealed includes the GCM tag)
const (
	saltMetaKey = "vault_salt"
	iterations  = 210_000
)

type Vault struct {
	key []byte
}

func New(st *store.Store, passphrase string) (*Vault, error) {
	if passphrase == "" {
		return nil, errors.New("vault passphrase is required")
	}

	saltHex := st.GetMeta(saltMetaKey)
	salt := make([]byte, 16)
	if saltHex == "" {
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
		if err := st.SetMeta(saltMetaKey, hex.EncodeToString(salt)); err != nil {
			return nil, err
		}
	} else {
		decoded, err := hex.DecodeString(saltHex)
		if err != nil {
			return nil, err
		}
		salt = decoded
	}

	key, err := pbkdf2.Key(sha256.New, passphrase, salt, iterations, 32)
	if err != nil {
		return nil, err
	}
	return &Vault{key: key}, nil
}

func (v *Vault) Encrypt(plaintext string) (string, error) {
	gcm, err := v.aead()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	return "v1:" + base64.StdEncoding.EncodeToString(nonce) + ":" + base64.StdEncoding.EncodeToString(sealed), nil
}

func (v *Vault) Decrypt(blob string) (string, error) {
	parts := strings.Split(blob, ":")
	if len(parts) != 3 || parts[0] != "v1" {
		return "", errors.New("unsupported vault payload")
	}
	nonce, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	sealed, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return "", err
	}
	gcm, err := v.aead()
	if err != nil {
		return "", err
	}
	plaintext, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

func (v *Vault) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
