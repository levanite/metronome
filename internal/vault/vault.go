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

	"metronome/internal/store"
)

// Encrypt-at-rest for secrets held by the controller. Uses stdlib primitives
// (PBKDF2-SHA256 KDF + AES-256-GCM). The salt lives in vault.json; ciphertext
// lives in vault.json as well. This is an interim container format; SOPS or age
// import-export may be added later.
//
// Format: v1:<nonce-b64>:<sealed-b64>   (sealed includes the GCM tag)
const iterations = 210_000

// verifierValue is encrypted once and stored in vault.json. Startup decrypts it
// to prove the configured passphrase matches the existing secrets.
const verifierValue = "metronome:vault-verifier:v1"

type Vault struct {
	key []byte
}

func New(st *store.Store, passphrase string) (*Vault, error) {
	if passphrase == "" {
		return nil, errors.New("vault passphrase is required")
	}

	saltHex := st.VaultSalt()
	salt := make([]byte, 16)
	if saltHex == "" {
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
		if err := st.SetVaultSalt(hex.EncodeToString(salt)); err != nil {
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
	v := &Vault{key: key}

	if verifier := st.VaultVerifier(); verifier != "" {
		if _, err := v.Decrypt(verifier); err != nil {
			return nil, errors.New("vault passphrase does not match the existing vault")
		}
		return v, nil
	}

	// Vaults created before verifiers existed: prove the passphrase against an
	// existing ciphertext, then write a verifier for future startups.
	samples := st.VaultCiphertextSamples()
	verified := len(samples) == 0
	for _, sample := range samples {
		if _, err := v.Decrypt(sample); err == nil {
			verified = true
			break
		}
	}
	if !verified {
		return nil, errors.New("vault passphrase does not match the existing vault (or the vault is corrupt)")
	}
	verifier, err := v.Encrypt(verifierValue)
	if err != nil {
		return nil, err
	}
	if err := st.SetVaultVerifier(verifier); err != nil {
		return nil, err
	}
	return v, nil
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
	if len(nonce) != gcm.NonceSize() {
		return "", errors.New("unsupported vault payload")
	}
	if len(sealed) < gcm.Overhead() {
		return "", errors.New("unsupported vault payload")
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
