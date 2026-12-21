# Metronome

> One tempo for the whole fleet.

A self-hosted tool for managing a homelab from one place: hosts, SSH keys,
secrets, health checks, and modules.

It borrows Ansible's idea of declaring desired state and converging hosts toward
it, but does not use Ansible. The controller is a single Go binary that talks to
hosts over SSH, with an embedded web UI.

> Status: early. Hosts, secrets, health checks, and the modules for WireGuard,
> storage, kernel parameters, containers, and Borg backups work. Planned work is
> tracked in `AGENTS.md`.

This project was made with vibe coding over a few weeks, but it is fairly polished,
and in a relitively good state. Don't trust it not to crash and burn with all your
data in it, but the chance of such event happening is slim.

## Requirements

Go 1.24+ and `ssh` / `ssh-keygen`. There are no external Go modules, so it builds
offline into a static binary.

## Run

```sh
./dev.sh                                # http://127.0.0.1:8080
go build -o .metronome/metronome ./cmd/metronome
./scripts/docker-up.sh                  # container; token in .metronome/instance.env
```

The main settings are `METRONOME_PORT`, `METRONOME_BIND`, `METRONOME_DB`,
`METRONOME_PASSPHRASE`, `METRONOME_TOKEN`, and `METRONOME_CHECK_INTERVAL`. Defaults are
fine for local use; set a passphrase and token for anything real.

## Modules

A module declares the tools it needs, so unavailable ones are hidden. Built in modules include:

- **probe** checks whether hosts are up over TCP. The timeout comes from
  `probe.timeoutMs` in the definitive config (default 3000).
- **wireguard** discovers interfaces and peers, draws the topology, and provisions
  a new interface linked to existing hosts. It never reads private or preshared
  keys (see `docs/wireguard.md`).
- **disks** reports storage, filesystems, and SMART health, read-only (see
  `docs/disks.md`).
- **kernel** manages sysctl parameters per group and host (see
  `docs/kernel.md`).
- **containers** manages Compose templates, shared env files, and deployments to
  hosts or groups, and deploys them over SSH (see `docs/containers.md`).
- **borg** monitors borg repositories and runs scheduled source-to-destination
  backups, reporting missing packages as drift (see `docs/borg.md`).

## Security

- Private keys and host passwords are encrypted at rest (PBKDF2-SHA256 +
  AES-256-GCM) and never returned by the API. Env secret values and borg
  repository passphrases are also encrypted at rest and never returned; env
  file content and Compose files are plaintext config.
- Key rotation installs only the public key and verifies login before replacing
  the old key.
- Deleting a host or key requires a typed confirmation. A key is revoked from
  the hosts that reference it before deletion, and deletion is blocked if that
  revocation fails or it is the only credential for a host without an SSH
  password.
- Discovery modules never read key material, serial numbers, or WWNs.
- Auth is a single bearer token.
- The server binds to localhost and sends strict CSP and frame headers.

## API

JSON over `/api/*`. The main resources are `hosts`, `keys`, `modules`, `stacks`
(templates, env files, and deployments), `config`, `maintenance`,
`export`/`import`, and `audit`; only `health` needs no auth, every other API
route requires the token.
Routes are defined in `internal/server/server.go`. `GET /api/config` returns the
composed declarative document; `GET /api/config/files` returns the editable split
files; both PUT routes are accepted only in maintenance mode and validate the
whole config.

## Docs

- `ui.md`: UI design and implementation.
- `storage.md`: state, vault, and runtime files.
- `wireguard.md`, `disks.md`, `kernel.md`: modules.
- `containers.md`: container deployments, Compose files, and env files.
- `borg.md`: borg repository monitoring.
- `backup.md`: import and export.
- `AGENTS.md`: repo conventions and planned work.

## Test

```sh
go test ./...
go vet ./...
```
