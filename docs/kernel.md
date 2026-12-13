# Kernel parameters

Set sysctl values per group and per host, applied immediately.

Each scope is a drop-in file read by `sysctl --system`:

- `/etc/sysctl.d/80-metronome-group.conf` for a group (lower priority).
- `/etc/sysctl.d/90-metronome-kernel.conf` for a host (wins).

Only these files are touched. A host's group is set under **Hosts**.

The UI lists groups and hosts; select one to edit its parameters, using presets
grouped by network, VM, filesystem, and kernel, or custom `key = value` rows.
Saving a group writes every host in it and reports each result.

Group values live in the instance config (`kernel.groups.<group>`) and per-host
values under `kernel.hosts.<hostId>`, so both appear in the definitive config and
exports. Saving a host writes its file over SSH under sudo, backs up the old
file, and runs `sysctl -p`. On failure it restores the backup. A removed
parameter stops being managed and returns to the system default on the next
reload or reboot.
