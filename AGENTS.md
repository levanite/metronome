# AGENTS.md

Repo notes for coding agents. User-facing behavior lives in `docs/`; this file
covers conventions and work that is **planned but not built**.

> **Keep this file honest.** Everything under "Not built yet" is a plan, not
> code. When an item ships, document it in `docs/` and delete it from here.

every time you make a change, run this: host-spawn /var/home/evan/Documents/Business/Source/Metronome/scripts/docker-up.sh

## Conventions

- Go 1.24+, standard library only. Do not add external Go modules.
- Build and test: `./dev.sh` runs the server,
  `go build -o .metronome/metronome ./cmd/metronome`, `go test ./...`, `go vet ./...`.
- Layering: `internal/server` parses input (`input*.go`), calls one service method,
  and responds. Services (`fleet`, `stacks`, `actions`, `configdoc`, `backup`,
  `hostauth`) own orchestration across store, vault, modules, and SSH; keep
  `net/http` out of them. SSH transport stays in `internal/remote`.
- Modules declare required tools in `Requires`. The registry hides a module when
  a tool is missing; do not add separate tool checks elsewhere.
- Preserve the security invariants: private keys and host passwords are
  encrypted at rest and never returned; env secret values are encrypted at rest
  and never returned; Compose and env files are plaintext config;
  discovery never reads WireGuard private or preshared keys, private-key file
  contents (metadata only), or disk serial numbers, WWNs, or keys.
- The UI is plain ES modules with no bundler. CSP blocks inline styles, so
  dynamic styles use `data-*` attributes and `paintDynamic()`. Routing is
  hash-based.
- Place loading and status indicators where the user is looking. A section's
  loading state is centered in that section (for example, container log loading),
  and each action shows one indicator.
- The definitive config editor reads and writes the split declarative files
  (`hosts.json`, `keys.json`, `modules/*.json`) plus module attachments
  (`stacks/*/compose.yaml`, `stacks/env/*.env`) through `/api/config/files`.
  A module can hide files it edits itself (`Module.HiddenConfigFiles`); hidden
  attachments are omitted from the editor and preserved on save. `state.json`
  is a controller-managed manifest (`schemaVersion`, `revision`).
  Everything is recomposed into one document for validation and written
  atomically. The editor is read-only until maintenance mode is on; maintenance
  pauses probes, collectors, and module runs, and blocks other mutations at the
  server, not just the UI.
- State lives in `state.json` (manifest), `hosts.json`, `keys.json`,
  `modules/<name>.json`, module attachments under `stacks/`,
  `vault.json` (encrypted secrets), and `runtime.json` (probe results), plus a
  JSONL audit log. Writes are atomic; every declarative file, attachment, and the
  vault are written through one journal. Keep the `store` interface as the seam
  for a future database.
- Put shipped behavior in `docs/`. Pending work belongs here.

### WireGuard provisioning

- Creating an interface is additive: never overwrite an existing
  `/etc/wireguard/*.conf` or key. Pick the next free `wg<number>`.
- Generate the private key on the target with `wg genkey`, write it root-only
  (0600), and load it from `PostUp`; never read or return it.
- A new address must sit in a linked host's WireGuard subnet. Add the peer to
  both sides; append to existing configs and apply with `wg set`, not a restart.
- Test reachability from the target to each other host's management and local
  IPs; use a reachable address as the peer endpoint.
- `wg-quick up` brings the new interface up and systemd enables it when present.
  If creation fails, remove the new config and key.

## Not built yet

### Convergence engine

Turn configured desired state into changes on hosts. The model is inspired by
Ansible (declarative, idempotent) but the controller renders and applies changes
itself over SSH; there is no Ansible dependency.

- Flow: desired state -> plan (per-host difference) -> idempotent apply.
- Scope every run to the module and affected hosts, never one giant run.
- A module is an action set plus a settings schema that drives the form and
  validation. Applying the same state twice changes nothing.
- UI and file edits must write the same store.
- Pipeline: config -> validate -> save -> find affected hosts -> build plan ->
  apply over SSH -> log results -> update drift -> notify.
- Change detection: step idempotency is the backstop, change tracking sits above
  it, and a periodic drift check catches the rest. Dry runs are for planning
  only.
- Drift: track desired, actual, and last applied. Report and alert by default;
  auto-revert is opt-in with approval.
- Open decisions: where config lives (file, database, or both), granularity,
  default drift policy, what counts as one run, and when plans are exportable.

### Authentication and access control

A single bearer token ships today. Sessions, roles, per-secret ACLs, and richer
audit are still to do.

### Security monitoring module

Surfaces insecure host settings and offers guided fixes.

- First check: SSH password login. Read the effective config (`sshd -T` when
  available), raise a finding, and offer to disable password login only after
  confirming key login works and getting explicit confirmation.
- Findings are `open`, `acknowledged`, or `resolved`. Acknowledging keeps the
  record; fixing resolves it.
- Capability-gated on `ssh`. Never apply on a schedule; propose and confirm.
- Future checks: root login, firewalls, fail2ban, key permissions, certificates,
  and sudo settings.

### Firewall module

Manages firewall and NAT rules for WireGuard interfaces. WireGuard hook editing
(`PostUp`/`PostDown`) already works; the firewall module does not exist yet.

- Config keyed by host and interface is the source of truth:
  `firewall.rules.<hostId>.<iface>` with `uplink`, `masquerade`, `forward`,
  optional `input`, `inputPolicy`, `sshPort`, `inputRules`, `extraRules`, and
  external `.nft` paths.
- Render one namespaced table per interface at
  `/etc/nftables.d/90-metronome-<iface>.nft`: `table inet metronome_<iface>` with a
  `forward` chain, a `postrouting` NAT chain, and an optional `input` chain.
  Never edit `/etc/nftables.conf`, flush a ruleset, or touch other tables;
  removal deletes only this table.
- Generate hooks through the existing WireGuard hook editor:
  `PostUp = nft -f <file>` and
  `PostDown = nft delete table inet metronome_<iface> 2>/dev/null || true`.
  Kernel forwarding stays in the kernel module.
- External `.nft` files are co-loaded by recording the path and adding
  `nft -f <path>` to `PostUp`; never parse, rewrite, or flush them. An
  `include` inside the managed file only works for table fragments, not
  standalone tables.
- Requires `nft` on the target; install it through the package abstraction below.
- Preview before applying, validate with `nft -c -f`, and never restart
  WireGuard automatically.
- Input chain off by default. If enabled, default to policy `accept` and always
  allow established/related plus the host's SSH port; `drop` is an explicit
  opt-in with a warning.
- UI: a Firewall module with a host list, interface selector, rule editor,
  generated nft + hook preview, and explicit Save / Load now. WireGuard's node
  panel links **Edit routing / firewall** to it with host and interface
  preselected.
- Phases: discovery (nft, interfaces, managed/external files) -> renderer and
  preview -> validate/write/load -> drift.
- Open questions: co-load vs include vs leave the external file untouched;
  whether to manage an input chain; does Save also load the rules; is scope
  WireGuard interfaces only.

### Two builds: minimal and full

A small pure-Go build for native modules and a larger build with optional
external tools, from one codebase. The registry already checks tools at runtime.
Open question: define what "minimal" is for (image size, attack surface, or no
extra runtimes) and keep both builds' docs aligned.

### Mobile server discovery

Let the mobile app find the server on the LAN.

- Advertise mDNS/DNS-SD (`_metronome._tcp`) with the name, server ID, version, and
  TLS fingerprint.
- A logged-out app lists what it finds and offers to connect; login is still
  required.
- Needs native modules (iOS `NWBrowser`, Android `NsdManager`), manual entry or
  QR pairing as a fallback for blocked multicast, and fingerprint verification
  because mDNS can be spoofed.

### WireGuard provisioning and node management

Creating a new interface and linking it to existing managed hosts ships (see
`docs/wireguard.md`). Remaining:

- **Join** an existing local WireGuard interface on the target instead of always
  creating a new one. Detect the interface and subnet first; disable join when
  the subnet differs.
- **Migrate**: once the tunnel is up, verify SSH over the new WG address before
  changing the host's management address. Roll back on failure.
- Edit a managed node: change its WG address, rotate WireGuard keys, and remove
  it. SSH key rotation stays under Secrets.
- Remove offers two scopes: remove from other peers only (restorable) and full
  removal from everywhere (warn that it cannot be undone).
- Config is the source of truth: compare each host's WireGuard public key with
  config and offer rotation when they drift (same pattern for other modules).
- A host whose management address is itself over WireGuard is unreachable once
  the tunnel is removed; removal must account for the management link.
- Install `wireguard-tools` through the package abstraction below; provisioning
  currently reports it missing instead of installing it.

### Package / install abstraction

Modules that require tools on managed hosts should declare packages and share
one installer: detect the package manager (apt, dnf, yum, apk, pacman), check
what is missing, install only that, and return clear errors. Do not add
per-module install scripts or duplicate checks.

### Containers follow-ups

- Per-deployment export/download (a zip of `compose.yaml` plus selected env
  files). The controller layout is already portable for manual copying.
- Image update/rollback and a pull policy beyond the force re-pull toggle.
- Full deploy output stream; the header status shows per-host progress only.
- Live container status per deployment; discovery only reports project presence.
- Offer an explicit volume-removal scope when deleting a deployment.
- Warn on save when a Compose file uses a relative bind mount, which resolves on
  the controller rather than the host.
- Report socket-scope drift when a host's preferred rootless/rootful daemon
  socket changes between scans.
- Install `docker`/`podman` through the shared package abstraction.

### UI follow-ups

- Unify target selection. Deployment and resource forms use slightly different
  chip layouts; pick one pattern and reuse it.
- Align action rows and empty states across the Containers and Secrets pages.
- Promote module secret panels to a server-provided registry if a second module
  needs one; today the Secrets page hook is `MODULE_UI[id].secretsView`.
- Distro icon chip in the Hosts list, reading `/etc/os-release` over SSH in the
  probe.
- `scripts/icons.sh` to refresh vendored Simple Icons marks from a pinned
  release and fail on unknown slugs.
- Server-side per-user module preferences; enabled modules currently live in
  `localStorage`.
- Revisit sidebar collapse below 900px if the module list grows.
