# Storage

The controller keeps its data in three JSON files next to `HOMELAB_DB` (default
`.homelab/state.json`), plus an append-only `audit.log`.

- `state.json` is the declarative config: hosts, public key metadata, per-module
  config, `schemaVersion`, and `revision`. It contains no secrets and no runtime
  state.
- `vault.json` holds the encryption salt and ciphertext for SSH/sudo passwords
  and private keys. Mode 0600. Values are encrypted with
  `HOMELAB_PASSPHRASE`; the file is never returned by the API.
- `runtime.json` holds host status, latency, and check timestamps. It is safe to
  delete; the next probe repopulates it. It is not exported.

Writes are atomic (temp file plus rename). `state.json` and `vault.json` are
written through a small journal so a crash cannot leave them from different
revisions.

The store validates on startup: unique host names and IDs, valid ports,
`host.keyId` references, a vault secret for every key, and a valid salt. An
unsupported `schemaVersion` stops the server with a migration error.

Editing `state.json` by hand is possible while the server is stopped; the server
validates it on the next start. The web config editor currently shows a
projection of this file, not the raw document.

Exports read `state.json` and `vault.json`; runtime state is excluded.
