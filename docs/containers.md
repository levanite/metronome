# Containers

Manage Docker or Podman Compose projects and deploy them to hosts or groups.
Compose runs on the controller; each target host only needs its Docker or Podman
daemon. No Compose package is installed on the host.

## Model

Three separate things:

- **Templates** own a Compose file. They are reusable and are not deployed on
  their own.
- **Env files** are shared, user-named files. They are not owned by a template or
  deployment, so two deployments can apply the same file.
- **Deployments** are a template plus selected env files (with their secrets)
  and one or more targets. A deployment is the Compose project. Creating one
  deploys it immediately, and deploying again is idempotent.

Secrets belong to env files: each env file can carry encrypted values that are
injected as env lines when a deployment selects it.

## Controller layout

```
modules/stacks.json                    templates, env files, deployments
stacks/<template-id>/compose.yaml      the Compose file
stacks/env/<name>.env                  a shared env file
```

`vault.json` holds env secret values. Compose and env files have their own
editors in this module, so the definitive config editor omits them. Env file
content is plaintext config and appears in exports; attached secrets stay
encrypted in the vault.

```json
{
  "templates": {
    "immich": { "name": "Immich" }
  },
  "envFiles": {
    "immich.env": {
      "name": "immich.env",
      "description": "Shared Immich values",
      "secrets": [
        { "id": "0123456789abcdef", "name": "DB_PASSWORD", "description": "Postgres password" }
      ]
    },
    "immich-edge.env": { "name": "immich-edge.env" }
  },
  "deployments": {
    "immich": {
      "name": "Immich",
      "template": "immich",
      "envFiles": ["immich.env", "immich-edge.env"],
      "pullAlways": true,
      "targets": [{ "type": "group", "name": "media" }]
    }
  }
}
```

Template and deployment ids are slugs of their names and are used as the Compose
project name. Renaming a deployment changes its display name only; the project
keeps the original id.

Targets may be hosts or groups. A group match uses the host's `groupName`; there
is no separate group record, so adding a host to a group includes it
automatically.

Env files are applied in the order listed on the deployment. Later files
override earlier keys. The UI lists them in name order when you build a
deployment.

## Pages

- **Overview** shows deployments with per-host status and any Compose projects on
  the hosts that no deployment manages. Clicking a deployment opens its edit
  modal; **Stop** or **Start**, **Fix**, **Manage containers**, and **Delete** sit in
  the action rail outside it. **Deploy new** saves the deployment and deploys it
  in one step. A deployment whose Compose project is missing from a reachable
  target shows **Drifted** with a **Fix** button next to **Stop**.
- **Containers** lists every container on each host. Selecting one opens a
  management panel with its state, image, Compose project, and start, stop,
  restart, and delete actions. The container shows one spinner, in its detail
  panel when selected or in its row otherwise, while an action runs. Deleting a
  container that belongs to a Compose project is refused; delete it from its
  deployment instead.
- **Images** lists what each host's daemon reports. Pull image asks for a host and
  image reference and streams pull progress next to the host. Prune unused
  removes every image not used by a container on that host, and Delete removes one
  image; each affected image row shows a spinner while it runs. The daemon
  refuses to delete an image in use.
- **Templates** lists Compose templates and shared env files. Clicking a row opens
  its editor modal; **Delete** sits in the action rail outside it. A template
  that is used by a deployment cannot be deleted; deleting an env file removes it
  from every deployment that used it.
- **Networks** and **Volumes** list what each host's daemon reports, with add and
  delete actions. The daemon refuses to delete one that is still in use; the
  engine's built-in networks are hidden.
- **Settings** shows discovery details.

Discovery is automatic: it runs when the page opens, after a change, and every
five minutes.

## Deploy

**Deploy new** takes a name, template, env files, and hosts or groups. Before
saving, it checks that the template has a Compose file and that at least one
target resolves to a known host. If the check passes, the deployment is saved
and deployed to every target; there is no separate first deploy. Editing a
deployment offers **Save only** and **Save & redeploy**.

**Force re-pull images** (`pullAlways`) pulls every image on every deploy, so a
moved tag such as `latest` is fetched again. Without it, only images missing on
the host are pulled. Images are pulled through the host daemon's API before
Compose runs, and pull progress is shown on the deployment row while it runs.
Image pulling does not count toward the deploy time limit.

Removing a host or group from the targets stops and removes the Compose project
on the hosts that are no longer covered, after the UI asks for confirmation.
This applies on any save, including **Save only**. Volumes are kept, and stop
failures are reported without undoing the config change. Only current targets are
deployed, so adding a host or group takes effect on the next deploy.

The controller runs Compose against each target host's daemon. It finds a socket
as the SSH login user, preferring rootless over rootful and Docker over Podman
within a scope:

1. `$XDG_RUNTIME_DIR/docker.sock` (rootless Docker)
2. `$XDG_RUNTIME_DIR/podman/podman.sock` (rootless Podman)
3. `/var/run/docker.sock` (rootful Docker)
4. `/run/podman/podman.sock` (rootful Podman)

The chosen socket must be readable and writable by the SSH user. Rootless
sockets belong to that user. A rootful socket usually requires membership in the
`docker` group.

For each host the controller:

1. Writes the Compose file and every selected env file to a private temp
   directory, plus the merged content as `.env`.
2. Opens an SSH connection and runs a small proxy in the login user's shell
   (`socat`, or the engine's `system dial-stdio`) that bridges the daemon socket
   to the SSH stream. A local Unix socket accepts connections and carries each
   one over its own SSH session.
3. Runs the local Compose client with `DOCKER_HOST` pointing at that socket:
   `docker-compose --project-name <deployment> --file compose.yaml up -d
   --remove-orphans`.
4. Closes the sessions and deletes the temp files.

The proxy runs in the user's shell rather than having sshd open the socket, so
SELinux policy does not need to grant `sshd_session_t` access to the daemon
socket.

The socket probe and each daemon connection use a direct SSH session, with unused
auth methods disabled. The probe reads only the daemon's status line, so it does
not wait for the connection to close. The probe result is cached for 60 seconds
(30 seconds for a failure), and the project and resource scans run concurrently
with a 10-second forward bound and a 10-second daemon request bound. Projects are
read from the daemon API (`/containers/json`), not the Compose CLI.

Nothing is copied to the host. Container images are pulled by the host's daemon,
not by the controller.

Because Compose runs on the controller, **volume and bind-mount sources in the
Compose file must be absolute paths that exist on the target host.** A relative
path such as `./data` is resolved on the controller and will not point at the
host. `build:` contexts are read by the controller, so their files must be in the
template's folder.

Each selected env file is written into the project directory under its own name,
so a Compose file can reference it with `env_file: <name>.env`. The files are
also merged in deployment order into **`stack.env`** and **`.env`**. `stack.env`
is the stable name a generic template can inject; `.env` is what Compose reads
for interpolation automatically. Comments and unknown lines are kept, and a
later value wins. The UI reports which keys were overridden.

The two mechanisms do different things:

- The merged `.env` only feeds Compose interpolation (`${VAR}` in `compose.yaml`).
  It does not set the container's environment.
- A container receives the values only through `env_file:` in the service, or
  through `environment:` entries that reference `${VAR}`.

An env file is present in the project directory only when the deployment selects
it, so `env_file: app.env` fails if `app.env` is not checked on that deployment.

This matches Compose: `.env` is for interpolation, `env_file:` is for container
environment. To use the same selection for both, list the files in the service,
or use the generated `stack.env`:

```yaml
services:
  app:
    image: example/app:${TAG}
    env_file:
      - stack.env
```

`stack.env` is always the merged set of selected files. Selecting an env file
never forces it into a container. Templates that only need interpolation (image
tags, bind-mount paths, ports) should not add `env_file:`, and templates that use
`environment: - NAME=${NAME}` do not need it either.

**Stop** runs `docker-compose --project-name <deployment> down
--remove-orphans` and records the deployment as manually stopped in its config,
so it shows **Start** instead of **Stop** and is not reported as drift. It does
not read the Compose file, so it still works when env values or bind mounts are
incomplete. Volumes are kept. **Start** runs the normal deploy and clears the
stopped bit.

**Delete** asks for confirmation and removes the definition immediately. It then
stops the deployment on its former targets in the background, with a 90-second
cleanup budget. Cleanup failures (an unreachable host, or no running containers)
are logged and do not affect the deletion. The template, env files, and volumes
are kept.

Deleting a deployment leaves its template, env files, and secret values in place.
The env files can be used by another deployment; delete them explicitly to
remove their secrets.

Deploy and stop run as server-owned operations. Each host's compose step has a
four-minute budget; image pulling runs first and is not counted against it. The
page follows the operation, shows per-host and pull progress on the deployment
row through the follow-up scan, and keeps the last scan visible; closing or
reloading the page does not stop the run. Delete returns immediately; remote
cleanup runs in the background.

## Drift

The Overview compares each deployment with the latest discovery. A deployment is
drifted when its Compose project (the deployment id) is missing on a target host
that is reachable and has a usable daemon socket. A project that exists but is
stopped, restarting, or unhealthy is not drift. Hosts that were not scanned or
are unreachable are shown as not checked, not as drift.

A drifted deployment shows **Drifted** in its row with a **Fix** button next to
**Stop**. That runs the normal deploy, so Compose leaves unchanged containers in
place. A deployment stopped with **Stop** carries a stopped bit in config, so a
missing project is shown as **stopped** rather than drift and offers **Start**
(which redeploys and clears the bit) instead of **Fix**. Drift follows the
periodic discovery; after a deploy the page refreshes discovery instead of
waiting for the next interval.

## Secrets

Secrets belong to an env file, not to the whole module. Add them in the env file
editor in the **Templates** tab; each has a name (the env key), an optional
description, and a value.

- The value is encrypted in `vault.json` and never returned by the API.
- The stored env content stays plaintext. At deploy time each secret is added as
  a `NAME=value` line, as if it had always been in the file.
- A line in the content with the same name wins, so an explicit value or
  placeholder in the file is respected.
- Different env files can hold the same key with different values. A deployment
  selects env files, so per-host differences come from selecting different
  files.
- Removing a secret from an env file deletes its value. Deleting an env file
  deletes all of its secret values.
- Values are limited to one line and 8 KB.

The value field is write-only. On edit, leaving it blank keeps the current value;
tick **Clear** to remove it. Secret metadata (id, name, description) is
non-secret config; only the value is in the vault.

## Env files

Env files are edited in the **Templates** tab. A name must end in `.env` and is
unique across the module. `stack.env` and `.env` are reserved for the generated
merged file. Renaming updates every deployment that references the file.

Env files are applied only when a deployment selects them, so a shared file that
is not selected has no effect. Content is included in plaintext config exports,
so put secrets in the env file's secret list instead of writing them in the
content.

Compose files themselves are declarative config, so avoid putting secrets
directly in the Compose YAML; attach them to an env file and use `${VAR}` where
the value is needed.

## Networks and volumes

The Networks and Volumes tabs list what each scanned host's daemon reports. The
Networks tab hides the engine's built-in networks (`bridge`, `host`, `none`,
`podman`). Add and delete use the daemon's Docker-compatible API over the
forwarded socket, so no extra CLI is needed on the controller or the host.

Deleting a network or volume that is still in use fails with the daemon's error.
Volumes are never removed by Stop or by deleting a deployment.

## Discovery

The module scans each host over SSH for Docker/Podman versions and daemon
sockets, lists Compose projects through a forwarded socket, and reads networks,
volumes, images, and containers through the same daemon. It is read-only except
for the explicit resource, image, and container actions. A host with no
accessible socket reports the reason and no projects.

## Requirements

- The controller image includes the Compose client. A build without it hides the
  Containers module.
- Each target host needs Docker or Podman running with a daemon socket.
- The SSH login user must be able to use that socket.
- The target needs `socat`, or a Podman/Docker CLI with `system dial-stdio`
  (both are standard).

## Limits

- Compose file: 128 KB per template.
- Total Containers metadata: 220 KB.
- Env file content: 128 KB per file.
- Env secret value: 8 KB, single line.
- Template and deployment ids are slugs of the name and cannot be changed by
  renaming.
- Creating a deployment requires a template with a Compose file and at least
  one target that resolves to a known host. A hand-edited deployment without
  them is saved but cannot deploy.
