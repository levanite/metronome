# AGENTS.md

Repo notes for coding agents. User-facing behavior lives in `docs/`; this file
covers conventions and work that is **planned but not built**.

> **Keep this file honest.** Everything under "Not built yet" is a plan, not
> code. When an item ships, document it in `docs/` and delete it from here.

## Conventions

- Go 1.24+, standard library only. Do not add external Go modules.
- Build and test: `./dev.sh` runs the server,
  `go build -o .homelab/homelab ./cmd/homelab`, `go test ./...`, `go vet ./...`.
- Modules declare required tools in `Requires`. The registry hides a module when
  a tool is missing; do not add separate tool checks elsewhere.
- Preserve the security invariants: private keys and host passwords are
  encrypted at rest and never returned; discovery never reads WireGuard private
  or preshared keys, or disk serial numbers, WWNs, or keys.
- The UI is plain ES modules with no bundler. CSP blocks inline styles, so
  dynamic styles use `data-*` attributes and `paintDynamic()`. Routing is
  hash-based.
- State is a JSON file plus a JSONL audit log, written atomically. Keep the
  `store` interface as the seam for a future database.
- Put shipped behavior in `docs/`. Pending work belongs here.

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

- Config keyed by host and interface is the source of truth.
- Render one namespaced table per interface at
  `/etc/nftables.d/90-homelab-<iface>.nft`. Never edit `/etc/nftables.conf` or
  flush unmanaged rules; delete only its own table.
- Generate hooks through the existing WireGuard hook editor. Kernel forwarding
  stays in the kernel module.
- Preview before applying, validate with `nft -c`, and never restart WireGuard
  automatically.
- External `.nft` files are co-loaded from `PostUp` and never parsed or
  rewritten. Including only works for fragments, not standalone tables.
- Open questions: manage an input chain? Does Save also load the rules? Is scope
  WireGuard interfaces only?

### Two builds: minimal and full

A small pure-Go build for native modules and a larger build with optional
external tools, from one codebase. The registry already checks tools at runtime.
Open question: define what "minimal" is for (image size, attack surface, or no
extra runtimes) and keep both builds' docs aligned.

### Mobile server discovery

Let the mobile app find the server on the LAN.

- Advertise mDNS/DNS-SD (`_homelab._tcp`) with the name, server ID, version, and
  TLS fingerprint.
- A logged-out app lists what it finds and offers to connect; login is still
  required.
- Needs native modules (iOS `NWBrowser`, Android `NsdManager`), manual entry or
  QR pairing as a fallback for blocked multicast, and fingerprint verification
  because mDNS can be spoofed.

### WireGuard gaps

No interface or peer creation, and no key rotation.

### UI follow-ups

- Distro icon chip in the Hosts list, reading `/etc/os-release` over SSH in the
  probe.
- `scripts/icons.sh` to refresh vendored Simple Icons marks from a pinned
  release and fail on unknown slugs.
- Server-side per-user module preferences; enabled modules currently live in
  `localStorage`.
- Revisit sidebar collapse below 900px if the module list grows.
