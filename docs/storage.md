# Storage

The controller keeps its data in three JSON files next to `HOMELAB_DB` (default
`.homelab/state.json`), plus an append-only `audit.log`.

- `state.json` is the declarative config: hosts, public key metadata, per-module
  config, `schemaVersion`, and `revision`. It contains no secrets and no runtime
  state.
- `vault.json` holds the encryption salt and ciphertext for SSH/sudo passwords
  and private keys. Mode 0600. Values are encrypted with
  `HOMELAB_PASSPHRASE`; the file is never returned by the API.
- `runtime.json` holds host status, latency, detected distro, and check
  timestamps. It is safe to delete; the next probe repopulates it. It is not
  exported.

Writes are atomic (temp file plus rename). `state.json` and `vault.json` are
written through a small journal so a crash cannot leave them from different
revisions.

The store validates on startup: unique host names and IDs, valid ports,
`host.keyId` references, a vault secret for every key, and a valid salt. An
unsupported `schemaVersion` stops the server with a migration error.

The Definitive config editor reads `state.json` verbatim. It is read-only until
maintenance mode is on. Maintenance pauses probes, collectors, and module
actions, blocks other mutations, and accepts only validated config writes. A
write must carry the current `revision`; a stale document is rejected with `409`.
Every state write advances the revision. The mode is recorded in
`maintenance.flag` next to these files so a restart stays paused.

Adding or rotating key material is not possible from the config editor; it still
happens on the Secrets page. Removing a host or key from the document also prunes
its encrypted material from `vault.json` and its entry in `runtime.json`.

Module config is validated against the hosts in the document: `kernel.hosts`,
`wireguard.hooks`, `wireguard.interfaces`, and managed peer references must point
at host IDs that exist. Deleting a host also removes its module config entries.

Only one process may open a data directory. The store takes an advisory lock on
`state.lock` beside `state.json`, so a second instance sharing the volume fails to
start instead of overwriting the first.

Exports read `state.json` and `vault.json`; runtime state is excluded.
