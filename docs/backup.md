# Import and export

**Settings → Configuration** has the config editor and whole-instance
import/export.

An export contains every host, every SSH key (including private keys), SSH and
sudo passwords, Compose variable values, the per-module config, and the
instance's vault passphrase and API token.

The download is a ZIP that mirrors the data directory:

- `state.json`, `hosts.json`, `keys.json`, `modules/*.json`, `stacks/*/compose.yaml`,
  and `stacks/*/*.env` are the declarative config and files in plaintext. They
  contain no private keys, passwords, or Compose variable values. Compose and env
  files are plaintext config, so keep secrets in Compose variables instead.
- `payload.enc` holds the private keys, SSH/sudo passwords, Compose variable
  values, and instance settings, encrypted with AES-256-GCM. The key comes from
  a password (PBKDF2-SHA256, 310k iterations), sent once per request and never
  stored.
- `manifest.json` identifies the archive and needs no password.

Treat the archive as a credential: the plaintext files include host addresses,
usernames, Compose files, and env-file content, and the payload contains private
key material, passwords, and Compose variable values.

On import, the encrypted payload is authoritative; the plaintext files are a
readable snapshot for manual recovery. The whole bundle is validated first
(format, version, keys, hosts, known module config, and safe file paths). Secrets
are re-encrypted with the destination vault, objects get new IDs, existing keys
are reused, and hosts with the same name are skipped. A failed import rolls back
hosts, keys, and Compose variable values created or changed by that request.
Host-keyed module config (`kernel.hosts`, WireGuard interfaces, Compose stack
targets) is remapped to the destination host IDs; entries for hosts that were
not imported are dropped, and peer links to those hosts are cleared. Module
config and `stacks/` files are replaced together when "Replace module
config" is selected. Compose variable values are imported only when that option
is selected.
Importing the same archive twice is safe. Import does not change the destination
instance's `HOMELAB_PASSPHRASE` or `HOMELAB_TOKEN`; the exported `settings` are
for restoring the same deployment manually.

Because exports include private keys, only export from a real instance when you
mean to download those credentials.
