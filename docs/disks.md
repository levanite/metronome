# Storage

Read-only reports of block devices, filesystems, SMART health, and RAID, ZFS, and
btrfs state.

## Privacy

Serial numbers, WWNs, and keys are never read or sent. `lsblk` omits identity
columns, `smartctl` runs without `-i`, and only health and error counters are
collected.

## Reported

- RAID and pools: level, health, members, usage, and btrfs device errors.
- Disks: model, size, rotational flag, SMART health, power-on hours,
  temperature, sector and media errors, and the latest self-test.
- Filesystems: mountpoint, type, usage, and ext4 state.

## Health

A group is **failing** when SMART reports FAILED or a pool is faulted, and
**degraded** when an array or pool is degraded, a disk reports errors, a
filesystem is at least 90% full, or ext4 or btrfs reports problems. Otherwise it
is **ok**.

## Exclusions

Virtual and RAM-backed devices (`zram`, `loop`, `nbd`, `rbd`, and similar) and
zero-size slots are skipped. They have no SMART data and are not disk space.
