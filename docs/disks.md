# Storage module (read-only)

The Storage module scans block devices, filesystems, SMART counters, and
RAID/pool state across managed hosts. It is **read-only**.

## Privacy invariant

**Serial numbers, WWNs, and keys are never read or transferred.**

The remote script is deliberately narrow:

- `lsblk -J` with an explicit column list: `NAME,TYPE,SIZE,ROTA,MODEL,FSTYPE,MOUNTPOINT,PKNAME`
  — note there is no `SERIAL`, `WWN`, or `UUID` column.
- `/proc/mounts` and `df -B1 -P` for mountpoints and usage.
- `/proc/mdstat`, `btrfs filesystem show`, `btrfs device stats`, `zpool list`, `zpool status -P`.
- `tune2fs -l` filtered to `Filesystem state`, `Last checked`, `Mount count`, `Errors behavior`.
- `smartctl -H -A -l selftest -l error` — deliberately **without `-i`**, so the
  identity section (serial number, WWN, device model strings) is never fetched.

`smartctl` needs root, so the script runs through the host's privilege
escalation the same way other modules do.

## What is reported

Per host, storage is grouped into pools/arrays and standalone disks:

- **RAID** (`mdadm`, from `/proc/mdstat`): level, state (clean/degraded/
  resyncing/inactive), member devices, size.
- **ZFS pools** (`zpool list`/`zpool status`): health, alloc/size, members.
- **btrfs pools** (`btrfs filesystem show`): label, member devices, and
  per-device error counters from `btrfs device stats`.
- **Standalone disks**: model, size, rotational, and SMART.
- **Filesystems**: mountpoint, device, type, size/used/available, use %, plus
  ext4 state/last-checked/mount count and btrfs error counts.

SMART fields shown: overall health, power-on hours, temperature, error-log
entry count, reallocated/pending/uncorrectable sector counts, media errors,
CRC errors, and the latest self-test result with its lifetime hours.

## Health and warnings

A group is `failing` when a disk's SMART health is `FAILED` (or a ZFS pool is
faulted), `degraded` when a RAID array is degraded/inactive, a ZFS pool is
degraded, a disk reports reallocated/pending/uncorrectable/media errors or a bad
self-test, a filesystem is ≥90% full, an ext4 state is not `clean`, or btrfs has
device errors. Otherwise it is `ok` (or `unknown` when there is no data).

## Excluded virtual devices

RAM-backed and virtual block devices (`zram`, `ram`, `loop`, `nbd`, `rbd`, `sr`,
`fd`) are skipped in the disk list, filesystem totals, and SMART scan. They have
no SMART data and their capacity is not disk space; zram swap belongs to a
memory view, not storage.

Zero-size disks are also skipped. Empty multi-card-reader slots (e.g. `sdh`
"MS/MS-Pro") report no media and `0` bytes; once a card is inserted the size is
non-zero and the slot appears normally.

## Grouping

Hosts are listed top to bottom. Within a host, storage is sub-grouped by pool
or RAID array; disks not claimed by a pool appear as their own `disk` groups.
Any mount that cannot be tied to a known device is collected under
`Other mounts` so nothing silently disappears.
