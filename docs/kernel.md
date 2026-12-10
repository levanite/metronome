# Kernel parameters module (sysctl)

Set sysctl kernel parameters per host and per host group. Each scope is a
managed drop-in, applied immediately.

## Files and priority

| File | Scope | Priority |
|---|---|---|
| `/etc/sysctl.d/80-homelab-group.conf` | every host in a group | lower |
| `/etc/sysctl.d/90-homelab-kernel.conf` | one host | higher |

`sysctl --system` reads drop-ins in lexical order, so `80-…` is applied first and
`90-…` overrides it. A group value is therefore a default that a host-specific
value wins over. Only these two files are read or written; vendor drop-ins are
never touched.

Each file contains a managed header and active `key = value` lines, sorted by
key. Removing a row removes its line.

## UI

The page uses one list column and one editor pane:

- The list has **Groups** on top and **Hosts** below, each sorted, separated by a
  labelled divider.
- Selecting a group opens its `80-…` defaults editor in the main pane; selecting
  a host opens its `90-…` editor. Both use the same add/edit/remove controls.
- Saving a group writes the file to every host in that group and reports the
  per-host result.
- **Add** appends a parameter: choose one from the preset list (grouped by
  network / vm / fs / kernel) or **Custom parameter…** and type any
  `key`/`value`.
- Preset rows show a small **i** marker; hover it for a description. The preset
  list pre-fills the current value when known, otherwise the suggested default.
- Edit values inline, remove rows with **×**, then **Save**.

## Source of truth

Group defaults are stored in the definitive config under the `kernel` module:

```json
{
  "kernel": {
    "groups": {
      "edge": { "net.ipv4.ip_forward": "1", "vm.swappiness": "10" }
    }
  }
}
```

Saving a group writes this config first, then reconciles the hosts in the group.
A host's `GroupName` (set under **Hosts**) decides membership.

## Apply

1. The controller renders the list locally.
2. Writes it over SSH (under sudo) via a temp file after backing up the previous
   file.
3. Runs `sysctl -p` to validate and apply.
4. On failure, restores the backup (or removes the new file), reloads with
   `sysctl --system`, and returns the error.
5. For group saves, re-runs `sysctl --system` and then re-applies the host file so
   `90-…` keeps priority over the freshly written `80-…`.
6. Re-scans the host and returns the updated list.

Reading is done as the login user; only saving needs privilege escalation.

## Notes

- Parameter names are validated (`letters, digits, `.`, `-`, `_`, `/``); values
  must be non-empty single lines.
- Removing a parameter stops managing it; the running value returns to the
  system default on the next reload/reboot — `sysctl -p` does not unset an
  already-applied value.
- A host belongs to at most one group (`GroupName`).
