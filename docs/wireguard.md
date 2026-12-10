# WireGuard

Discovers existing WireGuard interfaces and peers, provisions new interfaces,
and lets you edit `PostUp`/`PostDown` hooks.

## Security

Private keys and preshared keys are never read or sent. Discovery uses only
`wg show` (which prints `(hidden)`), `ip`, unit state, and a grep of the
`PostUp`/`PostDown` lines. It never cats config files and never runs commands
that reveal keys.

## Discovery

The controller runs a small read-only script over SSH on each host and combines
the results, so it needs SSH access and usually sudo. A host with no key or
password, or without `wg`, is reported with an error instead of failing the
whole run.

## Topology

The shape comes from links between managed interfaces (matching public keys):

- **star:** one hub links to every other node.
- **mesh:** every node links to every other.
- **hybrid:** partial or multiple hubs.
- **unknown:** too few interfaces to tell.

Detection reports a confidence and can be overridden. Peers are matched by public
key, then by IP (drawn dashed); unmatched peers appear as external leaf nodes.

The map renders the server's own nodes and links, so detection and drawing always
agree. Clicking a node opens a side panel with addresses, interface, unit state,
and peers, or an external peer's endpoint and transfer.

Matching relies on public keys, so one-sided peer entries can leave the topology
unknown.

## Provisioning

**Provision host** in the Nodes panel creates a new interface on a host and
optionally links it to existing hosts.

1. Pick a host. The controller checks whether `wg` and `wg-quick` are installed
   and lists any existing `/etc/wireguard/*.conf` files. It never overwrites a
   config or key; it suggests the next free interface name.
2. Enter an address in the subnet of a host you link to, plus an optional listen
   port and `PostUp`/`PostDown` hooks.
3. The **Link to** list shows every other host, with a reachability test from the
   target to each host's management and local IPs.

On apply, the target gets `/etc/wireguard/<iface>.conf` and a root-only
`/etc/wireguard/<iface>.key`. The private key is generated on the target, never
read, and loaded with `PostUp = wg set %i private-key …`. The interface is
brought up with `wg-quick up` and enabled at boot when systemd is available.

Each linked host gets a peer block appended to its config and applied with
`wg set`; its interface is not restarted. If creating the new interface fails,
the new config and key are removed.

## Hooks

Hooks are shown per interface and edited inline. Saving stores them in the config
and rewrites only those lines on the host, with a backup and mode 600. It does
not restart the interface, so tunnels keep running; hooks apply on the next up.

A `wg set … private-key <file>` line is shown separately as the private key
source and is preserved. Discovery only `stat`s that file and reports its
permissions; it never opens it.
