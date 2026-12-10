# Execution model (draft)

How the platform turns user intent into changes on hosts. This is the agreed
direction, not a final spec.

## Mental model

- **Config (desired state)** is the source code.
- **Rendered playbook + vars** is the compiled artifact.
- **`ansible-playbook`** is the runtime.

The user configures desired state in the UI (or edits a file); the platform
converges hosts toward it and detects drift.

## Non-negotiables

1. **No monolithic output.** Do not emit one giant `site.yml` that runs against
   everything. Scope per module/entity and limit to affected hosts.
2. **A module is a parameterized role + a variable schema**, not bespoke YAML.
   "Generation" means composing roles with vars and inventory — not
   string-templating YAML. The same schema renders the UI form (form → vars →
   role).
3. **Idempotency is the foundation.** Roles must use declarative Ansible modules
   (`apt`, `copy`, `template`, `systemd`, ...) and never `shell`/`command` for
   work a module can do.
4. **One source of truth for config.** UI and file edits write the same store.
   Never let a DB copy and a git copy silently diverge.
5. **The rendered project is exportable.** A user can export the generated
   Ansible project (inventory, vars, roles, playbooks) and run it elsewhere.
   This is also the raw-escape-hatch artifact.

## Pipeline

```
edit config
  -> validate against module schemas
  -> persist desired state (single source of truth)
  -> compute affected hosts (from what changed)
  -> render inventory + per-host vars + playbook from the role library
  -> ansible-playbook --limit <affected>   (idempotent)
  -> stream logs -> DB
  -> record last-applied / changed / failed per host
  -> update drift state -> notify on failure/drift
```

## "Only update what needs it" has two layers

- **Task-level idempotency** — free from Ansible when roles are declarative.
- **Host selection** — needs either change-tracking or a drift pass. Layer them:
  change-tracking (cheap) → periodic drift check (medium) → idempotency
  (always-on backstop).

`--check` is for **reporting/planning only**; many modules don't support check
mode. Do not gate correctness on it.

## Drift

Track `desired` vs `actual` vs `last_applied`. Drift = desired ≠ actual. Default
policy is report + alert; auto-revert is opt-in and gated behind approval.

## Open decisions

- Canonical config store: file (GitOps) vs DB, and the mirror/sync rule.
- Config granularity: per-host, group-with-host-overrides, or both.
- Drift policy defaults (report / alert / auto-revert).
- Unit of a "run": one config change, one module×hosts, or one host.
- Where the export boundary sits (always exportable, or on demand).
