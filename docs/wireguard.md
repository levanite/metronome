# WireGuard module

The WireGuard module discovers existing WireGuard setup across managed hosts and
can edit each interface's `PostUp`/`PostDown` hooks. It does not yet create
interfaces, peers, or rotate keys.

## Hard security invariant

**Private keys and preshared keys are never read or transferred.**

Discovery relies only on non-secret sources:

- `wg show all` / `wg show interfaces` — these print `(hidden)` for the interface
  private key and each peer's preshared key.
- `ip -brief addr show` — interface addresses.
- `systemctl is-enabled/is-active wg-quick@<iface>` — unit state.
- `grep` for `PostUp`/`PostDown` lines only, from `/etc/wireguard/<iface>.conf`.
- `stat` metadata (mode/uid/gid) for a private-key file referenced by a
  `wg set … private-key <file>` hook — the file contents are never read.

It deliberately does **not** run any of the commands that reveal key material:
`wg showconf`, `wg show <iface> dump`, `wg show <iface> private-key`,
`wg show <iface> preshared-keys`, and never `cat`s `/etc/wireguard/*.conf`.

As defence-in-depth, `redactSecrets` replaces any `private key:` / `preshared
key:` value that is not `(hidden)` before the output is parsed or returned.

## How discovery works

For each host (optionally scoped to one), the controller:

1. Resolves SSH auth: an assigned key if present, else the host's SSH password
   (via `sshpass`). If a sudo password is set, it is supplied to `sudo -S` over
   stdin — never on the command line.
2. Runs a small read-only script remotely and parses the result.
3. Aggregates all hosts and infers a topology.

Hosts missing both a key and a password, or without `wg` installed, are reported
per-host with an error rather than failing the whole discovery.

## Topology detection

The shape is inferred from **managed interface ↔ interface links only**
(public keys that match another managed interface). Unmanaged peers — phones,
laptops — are ignored for the shape.

- **star** — one managed hub linked to every other managed node.
- **mesh** — every managed node linked to every other.
- **hybrid** — partial connectivity / multiple hubs.
- **unknown** — not enough managed interfaces to tell.

Detection includes a confidence and a reason. Because real setups are often
ambiguous (many unmanaged clients, one-sided peer entries), the UI also offers a
manual **override** (auto / star / mesh / hybrid), stored in the browser.

Peers are matched to managed hosts by **public key first, then by IP** — a
peer's allowed IPs or endpoint host is compared against each managed host's
management address and WireGuard addresses. These weaker matches are drawn as
dashed "linked by IP" edges. Peers that match nothing are shown as **external**
leaf nodes (phones, laptops) so the map reflects reality.

## Visualization

A node/link map (like Home Assistant's Bluetooth page) is rendered from the
server-provided nodes/links, so detection and drawing always agree:

- **star** — the hub is centered and spokes radiate outward (symmetric as the
  spoke count grows).
- **mesh / hybrid** — nodes sit on a circle with chords for the detected links.

Managed nodes are blue, the hub teal, external peers gray, and IP-matched links
dashed. Each node shows its host name and local IP; hover shows the WG
addresses and public key.

Clicking a node opens a detail **side panel** (blank until you click) instead of
listing every host below the map, keeping the page compact. The panel shows a
managed host's management/WG addresses, interface, unit state, and peers, or an
external peer's endpoint, allowed IPs, handshake, and transfer.

"Local IP" is the host's real LAN address, detected from its non-WireGuard,
non-virtual interfaces (loopback, docker, veth, tailscale, etc. are excluded).
The management address and WG tunnel addresses are shown as separate rows — so a
host reachable at its WG IP still shows its actual LAN IP.

## PostUp / PostDown hooks

Each managed interface's hooks are shown in the node detail panel and can be
edited inline (one shell command per line).

- **Discovery** reads only the `PostUp`/`PostDown` lines with `grep`; the rest of
  the config, including `PrivateKey`, is never read.
- **Save** persists the desired hooks in the definitive config under
  `wireguard.hooks.<hostId>.<iface>`, then rewrites only those lines on the host
  with `awk`. The config is never printed or transferred; a temp file is written
  next to it and moved into place with mode `600` after a `[Interface]` sanity
  check (and `wg-quick strip` validation when available). A backup is kept until
  the rewrite succeeds.
- **No restart:** saving does not bounce the interface, so an active tunnel is
  not interrupted. Hooks take effect on the next `wg-quick down/up` or reboot.

This is the hook point for firewall/routing integration: generate the hooks from
the firewall module (see `docs/firewall.md`) and they will run when the
interface comes up.

### Private key loaded from a file

Some setups keep the private key out of the config and load it at up time:

```
PostUp = wg set %i private-key /etc/wireguard/private.key
```

The panel shows this line separately as **Private key source**, and the hook
editor excludes it so it cannot be accidentally removed. Saving other hooks
automatically preserves the loader line.

Discovery `stat`s the referenced path and reports its mode/owner:

- **root-only** — owner uid 0 and no group/other permission bits (e.g. `600`).
- **warning** — group/other readable, non-root owner, missing, or not a regular
  file.
- **unverifiable** — the path uses shell metacharacters or process substitution
  (e.g. `<(pass …)`), so it is not stat'ed.

The key file is never opened or read; only metadata is collected.

## Limitations / next

- Requires SSH access and usually root/sudo on the host (`wg show` needs it).
- No peer creation, key rotation, or interface creation yet.
- Topology uses public keys to match nodes; if peer entries are one-sided or
  peers aren't managed hosts, detection may fall back to `unknown`.
