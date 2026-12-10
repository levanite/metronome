# Import and export

**Settings → Configuration** has the config editor and whole-instance
import/export.

An export contains every host, every SSH key (including private keys), SSH and
sudo passwords, the per-module config, and the instance's vault passphrase and
API token. The last two live under `settings` inside the encrypted payload, so
they are only as safe as the archive password. Treat the file as a credential.

The download is a ZIP with a plaintext `manifest.json` and a `payload.enc` that
holds the data encrypted with AES-256-GCM. The key comes from a password
(PBKDF2-SHA256, 310k iterations), sent once per request and never stored.

On import, the whole bundle is validated first (format, version, keys, hosts, and
known module config). Secrets are re-encrypted with the destination vault,
objects get new IDs, existing keys are reused, and hosts with the same name are
skipped. A failed import rolls back hosts and keys created by that request.
Host-keyed module config (`kernel.hosts`, WireGuard hooks/interfaces) is remapped
to the destination host IDs; entries for hosts that were not imported are
dropped, and peer links to those hosts are cleared. Importing the same archive
twice is safe. Import does not change the destination instance's
`HOMELAB_PASSPHRASE` or `HOMELAB_TOKEN`; the exported `settings` are for restoring
the same deployment manually.

Because exports include private keys, only export from a real instance when you
mean to download those credentials.
