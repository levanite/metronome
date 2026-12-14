# Borg backups

The Borg backups module monitors borg repositories from the controller over
SSH. It is read-only: it runs `borg info --json --last 1` and
`borg list --short` on the repository's host and reports archive count, the
newest archive, logical and stored size, encryption mode, and the borg version.
It never creates, prunes, or changes archives.

## Repositories

Add a repository on the module page with a name, host, path, and an optional
stale threshold. The host is the machine that runs borg. The path is whatever
borg accepts there, for example `/srv/borg/repo` or
`user@backup.example:/repo`.

The scan runs as the host's SSH user, so that user must be able to run borg and
read the repository. Borg keeps a local cache and locks it while updating it;
scans use a dedicated cache under `~/.cache/metronome-borg` so they do not
contend with a running backup that uses the user's normal borg cache. The
repository itself is only read. The repository id is derived from the name when
it is created and does not change when the name is edited.

The module config lives in `modules/borg.json`:

```json
{
  "staleHours": 48,
  "repositories": [
    {
      "id": "nas",
      "name": "Nightly NAS",
      "hostId": "host-id",
      "path": "/srv/borg/nas",
      "staleHours": 24
    }
  ]
}
```

`staleHours` is the module default. A repository's own value overrides it. `0`
or an omitted value disables the stale warning; the age is still reported.

## Passphrases

Encrypted repositories need their passphrase to be read. Store it on the
repository panel; it is encrypted in the vault and never returned by the API.
Use **Clear** when the passphrase changes or the repository is removed. A
passphrase is sent to the host only for the scan command and is redacted from
errors.

## Status

A repository shows as a failure when borg is missing, the host is unreachable,
the repository is unreadable, or the stored passphrase is wrong. A repository
with no archives is a warning. When a stale threshold is set, a newest archive
older than the threshold is reported as stale.

Stored size is borg's deduplicated compressed chunk data. For a local repository
path, the scan also runs `df -Pk` and reports the filesystem's used and total
size, so a compressed or deduplicating filesystem is not reported as larger than
the disk. A remote borg location cannot be measured from the client.

Passphrases and repository config are included in an encrypted export and
restored on import. Removing a repository also removes its stored passphrase.
Scans never write to the repository; the dedicated borg cache is the only thing
they create on the host.
