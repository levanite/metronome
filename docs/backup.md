# Import and export

**Settings → Configuration** has the config editor and whole-instance
import/export.

An export contains every host, every SSH key (including private keys), SSH and
sudo passwords, and the per-module config. Treat the file as a credential.

The download is a ZIP with a plaintext `manifest.json` and a `payload.enc` that
holds the data encrypted with AES-256-GCM. The key comes from a password
(PBKDF2-SHA256, 310k iterations), sent once per request and never stored.

On import, secrets are re-encrypted with the destination vault, objects get new
IDs, existing keys are reused, and hosts with the same name are skipped.
Importing the same archive twice is safe.

Because exports include private keys, only export from a real instance when you
mean to download those credentials.
