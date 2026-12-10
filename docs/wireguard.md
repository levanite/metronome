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

## Desired state

Provisioning and adoption write interfaces into the definitive config keyed by
`"<hostId>/<iface>"`:

```json
{
  "<hostId>/wg0": {
    "addresses": ["10.10.0.1/24"],
    "listenPort": 51820,
    "privateKeyFile": "/etc/wireguard/wg0.key",
    "preservePrivateKey": false,
    "postUp": ["nft -f /etc/nftables.d/90-homelab-wg0.nft"],
    "postDown": ["nft delete table inet homelab_wg0 2>/dev/null || true"],
    "peers": [
      {
        "hostId": "<peerHostId>",
        "interface": "wg0",
        "publicKey": "<peerPublicKey=>",
        "allowedIPs": ["10.10.0.2/32"],
        "endpoint": "192.168.1.20:51820",
        "persistentKeepalive": 25
      }
    ]
  }
}
```

Hooks live in the same interface entry. There is no separate `hooks` map and no
`interfaces` wrapper. Only this flat shape is accepted; a pre-flat document must
be converted (a one-off conversion was run for the existing deployment).

Private key material is never stored. `privateKeyFile` is a path only.
`preservePrivateKey` means the key is inline or owned outside the controller; a
renderer must keep the existing key line. Peers with a `hostId` are registered
interfaces; external peers have only a public key and allowed IPs.

### Partially managed interfaces

An interface with no `/etc/wireguard/<iface>.conf` (for example one owned by
NetworkManager or systemd-networkd) is **partially managed**. Discovery still
reports it and its peers, and adoption records its state with
`"partiallyManaged": true`, but the controller never renders, rewrites, or moves
its config or key. Hooks are read-only for it. Any future convergence run must
skip these entries.

## Adding an existing network

**Add existing network** discovers the connected component containing the
selected interface (linked by public keys), previews what will happen, and then
copies it into the config.

- Missing interfaces are created from discovery.
- Existing interfaces are kept; only missing peers are added.
- Peer conflicts (same public key, different allowed IPs) are reported and the
existing entry wins.
- Unreachable hosts are skipped.

If an interface keeps its private key inline (`PrivateKey =` in the config), the
preview offers to move it to `/etc/wireguard/<iface>.key` (mode 0600) and add the
`PostUp` key hook. That script runs on the host; the key is never sent to the
controller. Declining stores `preservePrivateKey: true` instead. Partially
managed interfaces are skipped; their key is left where it is.

Provisioning writes the same desired state after the interface and links are
created.

## Hooks

Hooks are shown per interface and edited inline. Saving stores them in that
interface's entry and rewrites only those lines on the host, with a backup and
mode 600. It does not restart the interface, so tunnels keep running; hooks
apply on the next up.

A `wg set … private-key <file>` line is shown separately as the private key
source and is preserved. Discovery only `stat`s that file and reports its
permissions; it never opens it.
