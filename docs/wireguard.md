# WireGuard

Discovers existing WireGuard interfaces and peers and lets you edit
`PostUp`/`PostDown` hooks.

## Security

Private keys and preshared keys are never read or sent. Discovery uses only
`wg show` (which prints `(hidden)`), `ip`, unit state, and the `PostUp`/`PostDown`
lines from the config. It never runs commands that reveal keys and never reads
`/etc/wireguard/*.conf`.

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

## Hooks

Hooks are shown per interface and edited inline. Saving stores them in the config
and rewrites only those lines on the host, with a backup and mode 600. It does
not restart the interface, so tunnels keep running; hooks apply on the next up.

A `wg set … private-key <file>` line is shown separately as the private key
source and is preserved. Discovery only `stat`s that file and reports its
permissions; it never opens it.
