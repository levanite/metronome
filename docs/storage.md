# Storage

The controller keeps its declarative config in a few JSON files next to
`METRONOME_DB` (default `.metronome/state.json`), plus `vault.json`, `runtime.json`,
and an append-only `audit.log`.

- `state.json` is the manifest: `schemaVersion` and `revision` only. It is
  managed by the controller.
- `hosts.json` is the host list.
- `keys.json` is public key metadata. Private material lives in the vault.
- `modules/<name>.json` holds one module's config, for example
  `modules/wireguard.json`. Adding or removing a file adds or removes that
  module's config on the next start.
- `stacks/<id>/compose.yaml` and `stacks/env/<name>.env` are module-owned
  declarative attachments. They are written through the same journal as the
  JSON config.
- `vault.json` holds the encryption salt and ciphertext for SSH/sudo passwords,
  private keys, and module-managed secrets such as env secret values.
  Mode 0600. Values are encrypted with `METRONOME_PASSPHRASE`; the file is never
  returned by the API.
- `runtime.json` holds host status, latency, detected distro, and check
  timestamps. It is safe to delete; the next probe repopulates it. It is not
  exported.

Writes are atomic (temp file plus rename). The declarative files, attachments,
and `vault.json` are written through one journal, so a crash cannot leave a
multi-file update half-applied or from mixed revisions. Only files that actually
change are written, so saving a module leaves `hosts.json` and the other module
files alone; the `state.json` manifest is rewritten on every commit to advance
the revision.

The store validates on startup: unique host names and IDs, valid ports,
`host.keyId` references, a vault secret for every key, a valid salt, and safe
module file names. An unsupported `schemaVersion` stops the server with a
migration error; a v2 monolithic `state.json` is split into the files above on
first start.

The Definitive config editor lists `hosts.json`, `keys.json`, `modules/*.json`,
and module attachments not already edited in the owning module's UI (the
Containers module hides `stacks/*`). Saving writes them together, so per-file
edits are still one atomic, validated write.
`state.json` is not editable. The editor is read-only until maintenance mode is
on. Maintenance pauses probes, collectors, and module actions, blocks other
mutations, and accepts only validated config writes. A write must carry the
current `revision`; a stale config is rejected with `409`. Every state write
advances the revision. The mode is recorded in `maintenance.flag` next to these
files so a restart stays paused.

Adding or rotating key material is not possible from the config editor; it still
happens on the Secrets page. Removing a host or key from the config also prunes
its encrypted material from `vault.json` and its entry in `runtime.json`.
Removing an env secret from the config prunes its encrypted value as well.

Module config is validated against the hosts in the config: `kernel.hosts`,
`wireguard.<hostId>/<iface>` entries, managed peer references, and Compose stack
and env-file targets must point at host IDs that exist. Deleting a host also
removes its module config entries.

Only one process may open a data directory. The store takes an advisory lock on
`state.lock` beside `state.json`, so a second instance sharing the volume fails to
start instead of overwriting the first.

Exports read the declarative config, module attachments, and `vault.json`;
runtime state is excluded.
