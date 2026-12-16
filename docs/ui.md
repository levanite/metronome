# UI

Plain ES modules, no bundler, embedded in the Go binary.

## Layout

A fixed sidebar and a content area. The sidebar has Overview, enabled modules
grouped into collapsible category sections (Storage, Network, Containers,
System, Monitoring) with modules sorted by name inside each; a category with one
module shows that module directly, Hosts, Secrets, and Settings at the bottom. A
category's collapsed state is saved in the browser.
Page headers show a group label, the title, a live summary, and the page actions.
Labels collapse to icons below 760px.

Interactive lists use individual bordered rows with a small gap, and the
selected row is filled with the accent so the choice is obvious. The active nav
row uses a faint accent wash, and section titles carry a short accent tick.

Pages use a few primitives from `js/layout.js`: `section()` for cards,
`splitList()` / `splitSide()` for a list plus detail, `panel()` for the detail
card, `row()` / `tabBar()` for shared list and tab markup, and `.fleet` /
`.tiles` for summaries. Reuse these instead of adding new grids.

## Interaction conventions

- **Action rows** use `row()`: the main area is a full click box and the
actions sit outside it as flush, full-height segments (`[ contents ][ Stop ]
[ Delete ]`). Clicking a deployment or config row opens its edit modal; the
rail holds the surviving actions. Networks, volumes, and images use the same
shell with a static main area.
- **Selection rows** use `.pick-item` and remain full click boxes for
master-detail pages (Disks, Kernel, Borg, Secrets, WireGuard nodes, and
container selection).
- **Buttons**: `btn` for page, section, modal, and form actions; `btn xs` for
compact controls inside detail panels and dense toolbars; `row-action` for
row rails. `primary` marks the main action, `ghost` secondary, `danger`
destructive.
- **Create and edit flows** use modals; inspection and configuration use the
master-detail split layout. Confirmations always use the shared modal (a
confirm opened from inside another modal stacks above it).
- **Tabs** use `tabBar()`. A module's last-scan time and page actions live in
the page header, not inside the view.
- **Module errors** render through `errorSection()` as a "Last action" card at
the top of the view.
- **Loading states** stay where the user is looking: a section's loading state is
centered in that section (for example, container log loading), and each action
shows one indicator. 
- **Settings switches**: the whole module row is the click target, not only
the toggle.

## Theme

Every colour is derived from a base preset (neutral, sand, coffee, green, ocean,
plum) and light or dark mode, in OKLCH (`js/theme.js`). Components read semantic
tokens, so modules follow the theme without knowing colour values. Adding a
preset is one `PRESETS` entry. Clickable list rows and cards use the neutral
`--clickable` surface (one step brighter than cards, same low-chroma surface
tint) with `--clickable-hover` for hover; selected rows still use the accent.

Contrast targets on the card surface: body 9:1, secondary 6:1, tertiary 4.5:1.

## Icons

- Generic UI glyphs are inline strokes in `js/util.js`.
- Product marks come from Simple Icons (CC0) in `web/icons/mark/` and are drawn
  through a CSS mask, so they inherit `currentColor`. See
  `web/icons/NOTICE.md`.
- Distro marks in `web/icons/distro/` are vendored in their brand colour and
  drawn as plain images for the host chip.

Marks are monochrome in the sidebar; colour is only for the host identity chip.

## Hosts

The Hosts table shows a distro chip next to each host name. **Add host** is a
page-header action that opens a modal. The probe reads `/etc/os-release` over
SSH after a successful TCP check, stores `ID` and `NAME` in `runtime.json`, and
the UI maps `ID` to a vendored mark. Unknown distros show a text-only chip, and
a host without SSH credentials simply has no chip.

## Fonts

Inter and JetBrains Mono, self-hosted as variable woff2 (OFL-1.1).

## Authentication and secrets

Auth is a login gate: a missing or rejected token shows a "Connect" card. The
token works like a password.

Secrets are host-centric: pick a host, then copy its public key, set SSH and sudo
passwords, or rotate its key. Values are encrypted and never returned.

Modules can contribute a panel to the Secrets page through
`MODULE_UI[id].secretsView` when they own secrets that do not belong on their
own page.

Deleting a host or a key opens a confirmation modal that requires typing the
resource name. Before deleting a key, the server revokes it from every host that
references it. It refuses to delete a key while it is the only credential for a
host that has no SSH password, or when revocation fails (the UI then offers a
second, explicit force delete).

## Modules

All modules render through one pipeline (`js/registry.js`), with custom views
only where needed (WireGuard topology, storage tables, probe, borg monitor and
backup entries, and the Compose stacks editor). Action inputs come from the
module schema, so adding a module with actions needs no frontend change.

## Long-running operations

Module actions run as server-owned operations. The page starts the run and then
follows it; the work continues if the tab is closed or reloaded. A run shows one
status: when it has an affected item (deployment, container, image, or resource)
that item shows the spinner and latest message, and the header stays quiet.
Runs without an item use the header refresh control and the short status line
beside it. Item status lasts through the follow-up scan, so indicators do not
switch or disappear early.

`GET /api/operations` lists running work and a short finished history. On load
the UI reattaches to anything still running, so a reload shows the real status
rather than treating the run as cancelled. A synchronous run is still available
for callers that need the result in the same request.

## Maintenance mode

Maintenance mode pauses probes, collectors, and module actions at the server and
blocks mutations other than the config editor. A banner across the top says so
on every page; module, host, and secret controls are disabled.

The Definitive config editor lists the split config files (`hosts.json`,
`keys.json`, `modules/*.json`, and module files not already edited in a
module's own UI) and saves them together. `state.json` is not editable. The editor is read-only
until maintenance is on, then saves go through validation and a revision check.
Leaving maintenance resumes collectors immediately and probes on the next check
cycle.

## Drift

Kernel and WireGuard pages compare the saved module config against the latest
discovery. Kernel drift can apply the saved values or copy the actual values back
into config. WireGuard drift can add missing peers to config; other differences
link to the config editor. Read-only WireGuard interfaces are not compared.
Containers compares each deployment with discovery: a missing Compose project
on a reachable target is drift and offers **Re-deploy broken**; stopped or
unhealthy containers are not drift. This is a shallow check, not the planned
convergence engine.

## Implementation notes

- Any component shows the shared spinner by carrying the `loading` class. The
  spinner is generated in CSS, so new loading states add no spinner markup.
- The CSP blocks inline `style`, so dynamic styles use `data-bg` / `data-w` and
  `paintDynamic()`.
- Routing is hash-based; enabled modules are stored in `localStorage`.
- Source lives in `web/js/` (`views/`, `modules/`, `registry.js`, `render.js`,
  `actions.js`).
