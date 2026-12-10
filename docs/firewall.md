# Firewall / routing integration (design)

This is a design for tying WireGuard interface lifecycle into a firewall/routing
manager. The `PostUp`/`PostDown` management layer is implemented; the firewall
module below is the proposed next phase.

## Goals

- Manage WireGuard `PostUp`/`PostDown` from a rule model instead of free-form
  shell (free-form remains available as an escape hatch).
- Manage a host's firewall/NAT rules for a specific interface.
- Coexist with an external `.nft` file without owning or rewriting it.
- Always preview; never flush unmanaged rules or the whole ruleset.

## Data model (definitive config)

```json
{
  "firewall": {
    "rules": {
      "<hostId>": {
        "wg0": {
          "enabled": true,
          "uplink": "eth0",
          "masquerade": true,
          "forward": true,
          "input": false,
          "inputPolicy": "accept",
          "sshPort": 22,
          "inputRules": ["tcp dport 22 accept"],
          "extraRules": []
        }
      }
    }
  }
}
```

As with the kernel module, the config is the source of truth; the firewall
module renders host state from it.

## Managed artifact

One file per interface:

```
/etc/nftables.d/90-homelab-<iface>.nft
```

containing a **namespaced** table:

```nft
table inet homelab_wg0 {
  chain forward {
    type filter hook forward priority 0; policy accept;
    iifname "wg0" oifname "eth0" accept
    iifname "eth0" oifname "wg0" ct state established,related accept
  }
  chain postrouting {
    type nat hook postrouting priority 100; policy accept;
    ip saddr 10.1.0.0/24 oifname "eth0" masquerade
  }
  # optional input chain, policy accept by default
}
```

The module never edits `/etc/nftables.conf`, never flushes a ruleset, and only
deletes its own table on removal.

## WireGuard tie-in

The firewall module generates the interface hooks:

```
PostUp   = nft -f /etc/nftables.d/90-homelab-wg0.nft
PostDown = nft delete table inet homelab_wg0 2>/dev/null || true
```

Those are written through the WireGuard hook editor (already implemented) so the
tables exist only while the tunnel is up. Kernel forwarding
(`net.ipv4.ip_forward=1`) is set through the kernel module, not here.

## External `.nft` file

The user's existing file is not owned by the platform. Options, safest first:

1. **Co-load (recommended).** Keep the external file as-is and add it to the
   generated `PostUp` list:
   `nft -f /etc/whatever/external.nft`. We only record its path; we never read,
   rewrite, or flush it. Removal deletes our table only.
2. **Managed include.** If the external file is a *fragment* (chains/rules that
   belong inside a table), the managed file can `include "/path/external.nft"`.
   This does not work for standalone `table … { }` files, so it must be an
   explicit, documented choice.
3. **Adopt/edit.** Not recommended: parsing arbitrary nftables reliably is out of
   scope and risks clobbering rules.

The module should store `externalFiles: ["/path/external.nft"]` in the rule
config and expose it in the UI, so the integration point is visible.

## Safety rules

- Namespaced table; `destroy table inet homelab_<iface>` for idempotent reload,
  scoped to that table only.
- Run `nft -c -f <file>` before loading; refuse to load an invalid file.
- `input` chain is off by default. If enabled, the policy defaults to `accept`
  and always allows `ct state established,related` plus the host's SSH port;
  `drop` is an explicit opt-in with a warning.
- No automatic WireGuard restart. Rules are applied to the live firewall on
  **Load now**, and hooks take effect on the next interface up.
- Apply is explicit and shows the rendered nft + hooks first.

## UI

New **Firewall** module (category `network`), using the same list/editor split as
Hosts and Kernel:

- Left: hosts.
- Main:
  - interface selector (WireGuard interfaces + physical uplinks),
  - uplink selector and NAT/forward toggles,
  - optional input chain + rule rows,
  - generated nft preview and generated `PostUp`/`PostDown`,
  - external `.nft` path field,
  - actions: **Save config**, **Save & validate**, **Load now** (with warning),
  - **Use these hooks in WireGuard** (writes the generated hooks via the
    WireGuard module).

Cross-navigation:

- The WireGuard node panel gets **Edit routing / firewall**. It sets
  `modUi("firewall") = { selectedHost, selectedInterface }` and navigates to
  `#/module/firewall`, so the user lands on the right host/interface.

## Phases

1. **Done:** PostUp/PostDown discovery and safe editing.
2. Firewall discovery: `nft` availability, interfaces, managed/external files.
3. Rule model, nft renderer, preview, config persistence.
4. Validate → write → load, generated hooks, Delete managed table.
5. Drift: compare the host file with config and show pending changes.

## Open decisions

- External file: co-load, include-fragment, or leave untouched?
- Manage an input chain at all, or forward/NAT only?
- Should **Save** also run `nft -f`, or require a separate **Load now**?
- Scope: one ruleset per WireGuard interface only, or any interface?
