# Import / export

Settings → **Configuration** contains the definitive config editor plus export/import for the whole instance.

## What is in an export

The plaintext document sealed inside an archive contains:

- every host (address, port, user, auth method, group, tags, key reference),
- every SSH key record **including the private key**,
- SSH and sudo passwords (when set),
- the per-module definitive config.

The public SSH keys are also included so a migration preserves them. Because
private material is present, treat the file as a credential.

## Format

The download is a standard ZIP container:

```
manifest.json   plaintext identity: format, version, createdAt, encryption
payload.enc     AES-256-GCM ciphertext; key derived from the password
```

The password is stretched with PBKDF2-SHA256 (310,000 iterations, 16-byte
random salt); the ciphertext is authenticated with AES-256-GCM. `unzip` will
extract `payload.enc` as opaque bytes — decrypting it is the controller's job.
The password is sent once per request and is never stored or logged.

This is deliberately stdlib-only: Go's `archive/zip` cannot write WinZip AES
entries, so the archive is a regular ZIP wrapping an encrypted payload rather
than ZIP-level password protection.

## Import semantics

- Secrets are re-encrypted with the **destination** instance's vault; the
  destination passphrase may differ from the source.
- Keys and hosts are created with new local IDs; host key references are
  remapped.
- A key whose public key already exists locally is reused instead of duplicated.
- A host whose name already exists is skipped (counts are reported). The raw
  config editor never deletes records.
- "Replace module config" overwrites the destination's per-module config.
- Re-importing the same archive is idempotent: hosts are skipped and keys are
  reused.

## Verification

`internal/server/archive_test.go` exports from one instance and imports into a
second store with a different vault, asserting that private keys, passwords,
key metadata, and module config all survive re-encryption. API/route checks
that do not touch real secrets live in `.homelab/verify-archive.sh`.

Note: because export includes private keys, do not exercise it against a real
instance unless you intend to download those credentials.
