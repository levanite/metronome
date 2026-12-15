# Borg backups

The Borg backups module has two entry types, chosen with the type dropdown when
you add an entry:

- **Monitor** reads an existing repository.
- **Backup** runs a scheduled backup from a source host to a repository on a
  destination host.

Both types run borg over SSH and report the repository's archive count, newest
archive, stored size, encryption mode, borg version, and the filesystem used and
total size for a local path.

## Monitor entries

Add a name, host, repository path, and an optional stale threshold. The host is
the machine that runs borg. The path is whatever borg accepts there, for example
`/srv/borg/repo` or `user@backup.example:/repo`.

The scan runs as the host's SSH user, so that user must be able to run borg and
read the repository. It runs `borg info --json --last 1` and
`borg list --short`; it never writes to the repository. Borg keeps a local cache
and locks it while updating it, so scans use a dedicated cache under
`~/.cache/metronome-borg` instead of the user's normal borg cache.

## Backup entries

A backup entry runs on the source host as its SSH login user and writes to a
repository on the destination host:

- Source host and destination host.
- Source paths, one per line. The source SSH user must be able to read them.
- Optional ignore patterns, one per line. They are passed to `borg create` as
  `--exclude`.
- An absolute repository path on the destination.
- A five-field cron schedule (`minute hour day month weekday`), evaluated in the
  controller's local time.
- Optional encryption mode, compression, retention counts, prune/compact, and a
  disabled switch.

Borg runs on the source and reaches the destination over SSH as the destination
host's configured username. The source login user must therefore be able to SSH
to the destination, and borg must be runnable by the destination login user.
The repository is initialized on the first run with the selected encryption
mode. Use a repokey mode (or `none`); keyfile modes keep the key on the source
and would make the destination unreadable to the monitoring scan.

If any retention count is set, `borg prune` runs after the archive is created.
If **Compact after pruning** is enabled, `borg compact` runs last. Leaving all
retention counts at zero skips pruning.

## Config

The module config lives in `modules/borg.json`. Old monitor-only entries still
load; `type` defaults to `monitor`.

```json
{
  "staleHours": 48,
  "repositories": [
    {
      "id": "nas",
      "name": "Nightly NAS",
      "type": "monitor",
      "hostId": "host-id",
      "path": "/srv/borg/nas",
      "staleHours": 24
    },
    {
      "id": "home",
      "name": "Home to NAS",
      "type": "backup",
      "requires": ["borg"],
      "backup": {
        "sourceHostId": "source-host-id",
        "destinationHostId": "destination-host-id",
        		"sourcePaths": ["/home", "/etc"],
        		"excludePatterns": ["sh:/home/*/.cache", "*.tmp"],
        		"repositoryPath": "/srv/borg/home",
        "schedule": "0 2 * * *",
        "encryption": "repokey-blake2",
        "compression": "zstd,3",
        "keepDaily": 7,
        "keepWeekly": 4,
        "keepMonthly": 6,
        "compact": true
      }
    }
  ]
}
```

`staleHours` is the module default and can be overridden per entry. `0` disables
the stale warning; the age is still reported.

Backup entries add `borg` to `requires`. Discovery checks the required packages
on the source and destination hosts. A missing package is drift and is shown on
the entry; the module does not install packages. The source's `ssh` client is
checked separately for the source-to-destination path.

## Passphrases

Store an encrypted repository's passphrase on the entry panel. It is encrypted
in the vault, never returned by the API, and sent to the host over SSH stdin
rather than the command line. Unencrypted repositories need no passphrase.

## Status

A repository shows as a failure when borg is missing, the host is unreachable,
the repository is unreadable, or the stored passphrase is wrong. A repository
with no archives is a warning. When a stale threshold is set, a newest archive
older than the threshold is reported as stale.

For a local repository path, the scan runs `df -Pk` and reports the filesystem's
used and total size, so a compressed or deduplicating filesystem is not reported
as larger than the disk. A remote borg location cannot be measured from the
client.

Backup entries also show the schedule, next run, last run result, and
source-to-destination SSH status. Scheduled runs happen while the controller is
running; a run missed because the controller was stopped is not replayed.

Passphrases and entry config are included in an encrypted export and restored on
import. Removing an entry also removes its stored passphrase.
