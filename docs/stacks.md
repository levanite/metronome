# Compose stacks

Manage Docker or Podman Compose projects and deploy them to hosts or whole
groups. It is the Docker/Podman equivalent of a small Portainer: define a stack
once, assign it, and deploy over SSH.

## Controller layout

A stack owns everything it needs, in one folder:

```
modules/stacks.json                          names, assignments, remote dirs
stacks/<stack-id>/compose.yaml               the Compose file
stacks/<stack-id>/<label>-<target>.env       an env file owned by the stack
```

`vault.json` holds Compose variable values. The definitive config editor lists
the JSON and the files under `stacks/`, so they can be edited like any other
declarative config.

## Model

- **Stacks** own their Compose file and their env files.
- **Env files** are owned by a stack. Their content is normal declarative config,
  so it appears in config exports in the clear. Use a Compose variable for
  anything secret.
- **Compose variables** are named values stored encrypted in `vault.json`.
  Their metadata is in the config; the value is never returned by the API.

Assignments describe scope:

- A stack's `targets` are where it deploys.
- An env file's `targets` refine which of those hosts receive it. They must
  resolve to a subset of the stack's targets, and an env file with no targets
  applies to every host the stack deploys to.

A group match uses the host's `groupName`; there is no separate group record, so
adding a host to a group automatically includes it.

Env files are named by the program as `<label>-<target>.env`. Enter a base label
and pick hosts/groups, and the target part is appended. Label `app` with group
`media` becomes `app-media.env`; a host target uses that host's display name.
Targets are sorted and de-duplicated, so the name is deterministic. The file
name identifies the env file inside the stack; editing its label or targets
renames it. The stack slug is derived from the name and is used as the folder
name.

```json
{
  "stacks": {
    "app": {
      "name": "App",
      "targets": [{ "type": "group", "name": "media" }],
      "envFiles": [
        {
          "name": "app-media.env",
          "label": "app",
          "targets": [{ "type": "group", "name": "media" }]
        },
        {
          "name": "app-edge1.env",
          "label": "app",
          "targets": [{ "type": "host", "id": "h-abc123" }]
        }
      ]
    }
  },
  "variables": {
    "db-password": {
      "name": "DB_PASSWORD",
      "description": "Postgres password",
      "targets": [{ "type": "group", "name": "media" }],
      "stacks": ["app"]
    }
  }
}
```

The Compose content is in `stacks/app/compose.yaml`; the env content is in
`stacks/app/app-media.env`.

The Compose project name is the stack slug, the same value used for the
`stacks/` folder and the remote directory. It cannot be customized, so renaming
a stack never changes the project name on a host.

## Deploy

Deploying a stack copies the managed files to each assigned host under a base
directory:

```
<base>/<stack-id>/compose.yaml
<base>/<stack-id>/.env
```

The default base is `/var/lib/homelab/stacks`. Set a different default or a
per-host override under **Location** on the Stacks page; blank host overrides
use the default. Paths must be absolute and clean (no trailing slash, `..`, or
`.` segments). The chosen directory is shown per host in the stack panel.

`/var/lib` is writable and persistent on immutable systems such as Fedora
Kinoite and Silverblue, where `/` and `/opt` are read-only. For rootless Podman,
set a per-host directory the SSH user can write to, for example
`/home/<user>/.local/share/homelab/stacks`.

The controller layout is the portable artifact: copy `stacks/<id>/` to move the
stack and its env files. The deployed remote folder is already runnable as-is
(`compose.yaml` and `.env`).

The remote files are overwritten in place on each deploy. They are not run from
the controller or from a git checkout. One SSH script writes both files, then
runs the detected Compose provider. Env files whose targets cover the host are
merged in their configured order; comments and unknown lines are kept, and a
later value wins. The UI reports which keys were overridden.

The provider is detected in this order:

1. `docker compose`
2. `docker-compose`
3. `podman compose`
4. `podman-compose`

If multiple are installed, the first match wins. `config -q` validation runs for
Docker Compose providers; Podman providers skip it because not all implement the
`config` command. Then the target runs:

```sh
<provider> -p <project> -f compose.yaml up -d --remove-orphans
```

Files are written with `umask 077` and mode `0600`. **Stop** runs
`<provider> -p <project> -f compose.yaml down --remove-orphans` and keeps
volumes. Deleting a stack removes the controller files and definition only;
remote files and containers are left in place.

Deploy and stop are synchronous and capped at four minutes for the whole run, so
they fit inside the controller's HTTP timeout. Large image pulls that exceed
that should be pre-pulled on the host.

## Compose variables

Values are set under **Secrets → Compose variables** when the Stacks module is
enabled. Each variable is scoped to hosts and stacks: pick the hosts or groups
first, then the stacks that run on them. Hosts default to all; stacks default to
all applicable. A value is substituted only when both scopes match. The table
lists each variable, its scope, and whether it has a value. The value field is
write-only: it is never returned, and a blank field on edit keeps the current
value. **Clear value** removes it.

Copy the placeholder button to get `${NAME}`. Put it in an env file or Compose
file:

```dotenv
DB_PASSWORD=${DB_PASSWORD}
```

At deploy time the controller looks up variables that have a value and are
assigned to the host, then replaces matching `${NAME}` tokens. Unknown
placeholders are left alone for Compose to resolve or report. A whole-value env
line like `DB_PASSWORD=${DB_PASSWORD}` is written as a quoted dotenv value when
needed. Embedded placeholders are substituted literally, so quote them in YAML
when the value could contain YAML syntax. Values are limited to one line and
8 KB.

Every stack can reference a variable, but a value is substituted only when the
deploying host is in the variable's host scope and the stack is in its stack
scope. Empty scopes mean all hosts and all applicable stacks. Host assignments
use the same host and group targets as stacks. Removing a variable deletes its
encrypted value and leaves any placeholders unresolved. Renaming a variable
changes its placeholder, so update any stack or env file that uses it.

## Environment files

Env files are managed from a stack's Env files view (open the stack, then
Env files); selecting one opens its editor. They are stored as
`stacks/<id>/<label>-<target>.env`. The program owns the file name; changing the
label or targets moves the stored content.
Renaming or removing a host does not rename existing env files; re-save the env
file to regenerate the name. It is included in plaintext config exports, so do
not put a secret directly in an env file. Reference a Compose variable instead.

An env file with no assignments applies to every host the stack deploys to,
which is useful for shared defaults. A host must be in the stack's targets to be
deployed at all, so an env file cannot target a host outside the stack: the
editor disables those hosts and the server rejects the assignment.

Compose files themselves are declarative config, so avoid putting secrets
directly in the Compose YAML; reference `${VAR}` from an env file or a Compose
variable instead.

## Discovery

The Stacks page scans each host over SSH for Docker/Podman, the detected Compose
provider, the managed stack directories, and the provider's project list. It is
read-only and does not start, stop, or inspect containers beyond the project
list. A provider that does not implement `ls --format json` simply reports no
projects; the managed stack directories are still listed.

## Limits

- Compose file: 128 KB per stack.
- Total stacks metadata: 220 KB.
- Env file content: 128 KB per file.
- Compose variable value: 8 KB, single line.
- The stack slug is derived from the name and cannot be changed by renaming.
- A stack cannot be deployed until it has a Compose file and at least one
  assigned host.
