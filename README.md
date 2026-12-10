# Homelab Automation Platform

A desired-state automation platform for homelabs, built to sit on top of Ansible.
This repository is the **minimal core**: host management, SSH key/secret
management, up/down status, and the module framework everything else plugs into.

> Status: early scaffold. No Ansible execution yet. The controller is Go
> (standard library only) with an embedded web UI.

## Requirements

- **Go 1.24+** (uses `crypto/pbkdf2`, `http.ServeMux` patterns, `embed`).
  Dev here uses the flatpak Go 1.27 extension.
- `ssh-keygen` / `ssh` for key generation and login testing.

No external Go modules — the backend builds offline and produces a static
binary.

## Run

```sh
./dev.sh
# -> homelab listening on http://127.0.0.1:8080
```

`dev.sh` uses a local `go` if present, otherwise `host-spawn` + the flatpak SDK
Go extension. Open <http://127.0.0.1:8080>.

Build a standalone binary:

```sh
go build -o .homelab/homelab ./cmd/homelab
```

### Container (Podman or Docker)

```sh
./scripts/docker-up.sh
```

Builds `localhost/homelab:latest`, (re)creates a container named `homelab`
bound to `127.0.0.1:8080`, and persists state in the `homelab-data` volume.
On first run it generates credentials into `.homelab/instance.env` (mode 600) —
read `HOMELAB_TOKEN` there to log in. Set `HOMELAB_BIND_HOST=0.0.0.0` to expose
on the LAN. Uses `docker` if present, else `podman`.

### Configuration

| Variable | Default | Notes |
|---|---|---|
| `HOMELAB_PORT` | `8080` | HTTP port |
| `HOMELAB_BIND` | `127.0.0.1` | Bind address |
| `HOMELAB_DB` | `./.homelab/state.json` | State file (audit log lives beside it) |
| `HOMELAB_PASSPHRASE` | dev passphrase (warns) | Vault KDF passphrase — **set this in real use** |
| `HOMELAB_TOKEN` | unset (auth disabled) | Bearer token required on `/api/*` when set |
| `HOMELAB_CHECK_INTERVAL` | `3m` | Host auto-check interval (Go duration: `2m`, `5m`, ...) |

## UI

Left sidebar: **Overview** → enabled **modules** → **Hosts** / **Secrets** →
**Settings** (footer). See `docs/ui.md` for the layout rationale.

Appearance is under **Settings → Appearance**: pick a base palette (neutral,
sand, coffee, green, ocean, plum) and light/dark. Every colour token is derived
from those two choices at runtime, so the whole UI - including modules added
later - follows the theme.

## API

JSON in/out. `POST`/`PATCH` bodies are JSON.

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/health` | Liveness (auth-exempt) |
| GET | `/api/capabilities` | Which tools are installed |
| GET | `/api/hosts` | List hosts + latest status |
| POST | `/api/hosts` | Create host |
| GET | `/api/hosts/{id}` | Get host |
| PATCH | `/api/hosts/{id}` | Update host |
| DELETE | `/api/hosts/{id}` | Delete host |
| POST | `/api/hosts/{id}/check` | Probe up/down (delegates to probe module) |
| POST | `/api/hosts/{id}/test-login` | Try an SSH login with the assigned key |
| PUT | `/api/hosts/{id}/credentials` | Set/clear SSH + sudo passwords (encrypted) |
| POST | `/api/hosts/{id}/rotate-key` | Rotate the host's SSH key (install → verify → remove old) |
| GET | `/api/keys` | List secrets (public material only) |
| POST | `/api/keys` | Generate a keypair (`{name, type}`) |
| PATCH | `/api/keys/{id}` | Rename a key (`{name}`) |
| DELETE | `/api/keys/{id}` | Delete a secret |
| GET | `/api/modules` | List modules + availability |
| POST | `/api/modules/{moduleId}/actions/{actionId}` | Run a module action |
| GET | `/api/audit?limit=` | Recent audit entries |

## Security notes

- **Private keys never leave the vault.** The API returns public keys only.
  Private keys are encrypted at rest with PBKDF2-SHA256 + AES-256-GCM
  (`internal/vault`). Test-login decrypts in memory and uses it immediately.
- **Per-host SSH and sudo passwords** are encrypted the same way and never
  returned; the API only exposes `hasSshPassword` / `hasSudoPassword`. They are
  managed under **Secrets → Host credentials**. Password SSH auth is allowed for
  beginners but discouraged in the UI.
- **SSH key rotation** (`POST /api/hosts/{id}/rotate-key`) generates a new
  keypair on the controller, installs only the **public** key, verifies login
  with the new key, then removes the old public key before storing the new
  private key in the vault. If verification fails it rolls back and leaves the
  old key intact. Only public keys are sent to hosts. The new key keeps the
  existing key name (or gets a `-2` suffix if the old key is still shared). The
  same endpoint bootstraps a key for a host that has none, using its SSH
  password.
- **WireGuard discovery never reads private or preshared keys.** It uses only
  `wg show` (which prints `(hidden)`), `ip`, and unit state; see
  `docs/wireguard.md`.
- This is an **interim vault container**, not the final interop story. The
  `full` build is expected to add `ansible-vault` / `age` (SOPS) import-export.
- Auth is a single bearer token today; RBAC + per-secret ACLs + richer audit are
  the next security milestone.
- Server sets CSP / `nosniff` / `DENY` frame headers and binds to localhost by
  default.
- State is a JSON file written atomically; audit is append-only JSONL. This
  keeps the binary dependency-free. A `store` interface is the seam for moving
  to SQLite later.

## Layout

```
cmd/homelab/        entrypoint (env -> store -> vault -> server)
internal/
  config/           env config + version
  apperr/           errors carrying an HTTP status
  capabilities/     tool detection (gates modules)
  store/            JSON state + JSONL audit (atomic writes)
  vault/            PBKDF2 + AES-256-GCM encrypt-at-rest
  remote/           ssh-keygen / ssh login helpers
  modules/          module framework + probe module
  server/           HTTP server, routing, auth, static, handlers
web/                embedded UI (index.html, app.js, styles.css, js/, fonts/, icons/)
docs/               ideas, execution model, UI
scripts/smoke.sh    live smoke test against the built binary
```

## Modules

A module declares `id`, `name`, `category`, `Requires` (capabilities),
`ConfigSchema`, and `Actions`. The registry marks a module unavailable when a
required tool is missing, so `minimal` and `full` can share one codebase.

Built-in modules:
- **probe** — TCP up/down checks (auto-run every `HOMELAB_CHECK_INTERVAL`).
- **wireguard** — read-only discovery of existing WireGuard interfaces/peers,
  with a star/mesh/hybrid topology graph (IP-based link matching, external
  peers shown as leaves). Never reads or transfers private or preshared keys.
  See `docs/wireguard.md`.

## Test

```sh
go test ./...      # unit + HTTP integration (httptest)
go vet ./...
```

## Next

- Authentication: sessions/RBAC + per-secret ACL.
- First real catalog module and the Ansible render/export path.
- Security module: SSH posture checks + guided remediation (see `docs/ideas.md`).
