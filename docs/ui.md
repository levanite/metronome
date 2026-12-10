# UI layout

The shell is a persistent left sidebar plus a content area. It is deliberately
similar in feel to Uptime Kuma (dark, status-forward) without copying it.

## Sidebar order (top to bottom)

1. **Overview** — always first. Homelab stats: host counts (total / up / down /
   unknown), secrets, enabled modules, a host status list, and recent activity.
2. **Modules** — one entry per *enabled* module, listed dynamically. Each opens
   the module's page (description, capabilities, actions).
3. **Config**
   - **Hosts**
   - **Secrets** (SSH keys / login material)
4. **Settings** — pinned to the sidebar footer. Contains tabs:
   - Modules (show/hide in the sidebar)
   - Audit log
   - Session (rotate the API token / sign out)
   - About

Icons accompany every item; labels collapse to icons on narrow screens.

## Authentication flow

Auth is a **login gate**, not a settings menu. When the controller requires a
token (`HOMELAB_TOKEN`) and the browser has none — or the token is rejected —
the app shows a centered "Connect" card over a blank shell. Settings > Session
is only for rotating the token or signing out.

Rationale: the token is effectively the password, so it must be front-and-center
on first run. Burying it in Settings turned connecting into a scavenger hunt.

## Secrets

The Secrets page is host-centric, like the WireGuard page: a **host list on the
left**, and a **detail panel on the right** that stays blank until you select a
host. The panel shows the host's current SSH public key (with Copy), a stacked
SSH/sudo password editor, and **Rotate key** — or **Generate & install key** when
no key is assigned. There is no separate edit button or standalone key-generation
section.

Values are encrypted at rest and never returned. Password SSH auth is allowed for
beginners but the UI warns that keys are safer.

Rotating keeps the key's existing name. If that name is still used by another
host (shared key), the new key gets a `name-2` suffix so entries stay distinct.
Keys can be **renamed** from the host panel; a rename applies to every host using
that key.

## Decision: Hosts and Secrets stay top-level

Hosts and Secrets are primary, high-frequency resources and should not be buried
inside Settings. Settings is for configuration *about the app* — notably
show/hide modules, auth token, audit, and about. This keeps the common workflows
one click away and stops Settings from becoming a junk drawer.

If the sidebar later grows too long, the fallback is to nest rarely used tooling
under Settings — not the core resources.

## Layout system

All page content is built from a small set of primitives so sections look and
behave the same everywhere. The CSS lives near the top of `styles.css` under
"Layout system"; the matching JS helpers are in `app.js`.

- **Section** — a card with an optional head. Plain sections are just
  `<div class="card"><h2>Title</h2>…</div>`; when a section needs a subtitle
  and/or an action, use `section(title, body, { note, action, cls })`. The head
  is `.section-head` (title in `.grow`, actions in `.section-actions`). `cls`
  adds a modifier (e.g. `disk-head` stacks the head in a narrow column).
- **Split** — two-pane pages use one grid: `splitList(list, detail)` (narrow
  320px list + detail) and `splitSide(main, side)` (main + 360px side). Both
  render `.split` + `.split-col` (vertical stack with gap) + `.split-aside`
  (sticky, scrollable). Use these instead of bespoke `*-layout` grids.
- **Panel** — the detail card beside a split: `panel(body)` and
  `panelEmpty(title, note)`. A panel's header is `.panel-head` with
  `.panel-title`; the empty state is `.panel-empty`.
- **Pick list** — selectable list rows (host pickers in Secrets and Storage)
  share `.pick` + `.pick-item`; the selected row adds `.active`. Row-specific
  content stays in its own class (e.g. `.sec-host`, `.disk-host-row`).

Rule of thumb: a new page is a stack of `section(...)`s, or a
`splitList`/`splitSide` when it has a master list/map plus a detail panel. Don't
add new `*-layout`/`*-panel` grids — extend these primitives instead.

## Module UI

Modules are rendered through one pipeline, so the router has no per-module
special cases:

- `MODULE_UI` is a small registry keyed by module id. A module that needs a
  bespoke presentation registers `{ view, autoAction?, onStart?, afterRun? }`.
  Today that is WireGuard (topology map), Storage (host/pool tables), and Probe
  (a host status table appended to the generic view).
- Everything else uses `viewModuleGeneric(mod)`, which renders the module's
  `requires`, description, and one runnable section per action. Action inputs are
  generated from `inputSchema` (`hostId` → host picker, `number` → number input,
  otherwise text) and the result is shown as JSON.
- `runModuleAction(id, action, input)` owns loading/error/result state in
  `state.moduleData[id]`; `onStart`/`afterRun` cover quirks such as clearing a
  selection before discover or refreshing hosts after a probe.
- Per-module ephemeral UI state (e.g. selected WireGuard node, disk host) lives
  in `state.moduleUi[id]`.

Adding a module with actions therefore needs no frontend change; add a custom
view only when the raw result is not a good enough presentation.

Discovery is collected in the background. Actions marked `Background`
(WireGuard, Storage, Kernel) run once at startup and then every
`HOMELAB_COLLECT_INTERVAL` (default 5m), and their results are cached. Pages load
the cached snapshot from `GET /api/modules/{id}/state` instead of scanning on
open; the **Re-scan** button runs the action immediately and refreshes the cache.

## Source layout

The UI is plain ES modules under `web/` (no bundler). `app.js` is a thin entry
that imports `js/main.js`; the rest is grouped by concern:

- `js/util.js` — pure helpers (escaping, formatting, time, copy, icons).
- `js/dom.js` — `el` and `toast`.
- `js/state.js` — shared state, module data/UI state, enable/disable.
- `js/layout.js` — section/panel/split primitives.
- `js/api.js` — token + fetch wrapper.
- `js/views/` — non-module pages (overview, hosts, secrets, settings).
- `js/views/module.js` — generic schema-driven module page.
- `js/modules/wireguard.js`, `js/modules/disks.js` — bespoke module views.
- `js/registry.js` — `MODULE_UI` registry + module view dispatch.
- `js/render.js` — routing, nav, and shell rendering.
- `js/actions.js` — data loading, error handling, module action runner.
- `js/events.js` — DOM event delegation.
- `js/main.js` — wires the runner, boots, and polls.

The dependency graph is acyclic: `render` depends on views + registry; `actions`
depends on `render`; `main`/`events` depend on both. `render` receives the module
runner through `setModuleRunner` so it never imports `actions`.

## Notes

- "Enabled modules" toggled in Settings drives the sidebar module list
  (persisted client-side for now; a server-side per-user preference is future
  work).
- Routing is hash-based (`#/overview`, `#/hosts`, `#/secrets`, `#/settings`,
  `#/module/<id>`) so links are shareable and back/forward work.
