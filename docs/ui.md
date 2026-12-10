# UI

Plain ES modules, no bundler, embedded in the Go binary. `docs/design-directions.md`
records the reasoning behind the visual system; this file documents how it is
built.

## Shell

A persistent left sidebar plus a content area. The header is an eyebrow (mono
small caps naming the sidebar group), the page title, a one-line summary, and
the page actions. The summary is live data, not static copy - e.g.
`12 hosts · 8 online · 2 down`.

## Theme

The theme has exactly two inputs:

1. **Base preset** - `neutral`, `sand`, `coffee`, `green`, `ocean`, `plum`.
2. **Mode** - `light` or `dark`.

`web/js/theme.js` derives every colour token from those two, in OKLCH, and
writes them as CSS custom properties on `:root`. The choice persists in
`localStorage["homelab.theme"]`; a first visit follows
`prefers-color-scheme`. Pick one under **Settings → Appearance**.

Each preset carries a surface hue plus a chroma **per mode**. Light surfaces
need roughly twice the chroma of dark ones before the tint reads, because
chroma has less perceptual effect near white. Light surfaces also sit a step
below white (cards at L 0.982, canvas 0.956) so the canvas can carry the hue
while cards stay bright.

Adding a preset is one entry in `PRESETS` (surface hue + chroma per mode, accent
hue + chroma + lightness per mode). No component CSS changes, and a module
written today is correct in every palette.

To preview palettes outside the browser:

```sh
node docs/mockups/dump-tokens.mjs && python3 docs/mockups/palettes.py
```

Because the ramp is generated, `styles.css` contains no colour literals outside
the fallback block in `:root` (which exists so the first paint is styled before
`theme.js` runs).

### Tokens

| Token | Role |
|---|---|
| `--bg-rail`, `--bg` | sidebar / canvas |
| `--card`, `--card-2`, `--card-hi` | surface, raised surface, top-edge highlight |
| `--line`, `--line-2` | hairline, stronger hairline |
| `--ink-1..3` | primary, secondary, tertiary text |
| `--accent`, `--accent-ink`, `--accent-ring` | interaction, label on accent, focus ring |
| `--state-up/warn/down/unknown` | state only |
| `--input`, `--danger-bg`, `--danger-line`, `--off` | derived support colours |

Contrast targets, verified per palette on the card surface: body >= 9:1,
secondary >= 6:1, tertiary >= 4.5:1, accent-fill label >= 4.5:1.

## Layout system

Page content is built from a small set of primitives so sections look and behave
the same everywhere. CSS lives in `styles.css`; JS helpers in `js/layout.js`.

- **Section** - `<div class="card"><h2>Title</h2>…</div>`, or
  `section(title, body, { note, action, cls })` when a subtitle or action is
  needed. The head is `.section-head`.
- **Split** - `splitList(list, detail)` (320px + detail, for pick-a-host pages)
  and `splitSide(main, side)` (main + 360px aside). Both render `.split` +
  `.split-col` + `.split-aside` (sticky, scrolls internally).
- **Panel** - `panel(body)` / `panelEmpty(title, note)` for the detail card
  beside a split.
- **Fleet meter** - `.fleet` + `.meter` + `.legend`: state counts as a segmented
  bar. One object answers "how is the fleet" instead of six equal stat cards.
- **Tiles** - `.tiles` + `.tile` for module summaries. Values must be facts we
  actually have; do not invent metrics.
- **Table conventions** - a leading `<td class="rail">` with `.rail-bar.<state>`
  carries the state as a non-colour cue; `.addr` and `.lat` are mono;
  `.state-cell` pairs the dot with its label.
- **Pick list** - `.pick` + `.pick-item`; the selected row adds `.active`.

Rule of thumb: a new page is a stack of `section(...)`s, or a `splitList` /
`splitSide` when it has a master list and detail. Extend these primitives rather
than adding new `*-layout` grids.

## Icons

Two sources, with a hard rule about where each is used:

- **Affordances** (search, plus, refresh, chevrons, disks, sliders) are inline
  stroke glyphs in `js/util.js`. Simple Icons has no generic UI shapes, so there
  is no second icon library.
- **Product marks** (WireGuard today; distros and services next) are vendored
  from Simple Icons (CC0) into `web/icons/mark/`, drawn through a CSS mask so
  they inherit `currentColor`. See `web/icons/NOTICE.md`.

Each module declares its own rail glyph in `js/registry.js`, falling back to a
generic cube. Adding a mark is a file copy plus one `.mark-<name>` rule.

**CSP constraint:** the server sends `style-src 'self'`, which blocks inline
`style` attributes. Anything computed at render time (theme swatches, disk usage
bars) uses `data-bg` / `data-w` attributes and is applied through the CSSOM by
`paintDynamic()` in `js/render.js`. Do not reintroduce `style="…"` in view code -
it fails silently.

## Fonts

Inter (UI) and JetBrains Mono (identifiers) are self-hosted variable woff2 in
`web/fonts/`, both OFL-1.1, preloaded from `index.html` and referenced by the
`--font` / `--mono` tokens.

## Sidebar order (top to bottom)

1. **Overview** - fleet summary, host table, recent activity, module tiles.
2. **Modules** - one entry per *enabled* module, with its own glyph and a state
   dot for availability.
3. **Config** - **Hosts**, **Secrets**.
4. **Settings** - pinned to the footer: Modules, Appearance, Configuration,
   Audit log, Session, About.

Labels collapse to icons below 760px.

## Authentication flow

Auth is a login gate, not a settings menu. When the controller requires a token
and the browser has none - or the token is rejected - the app shows a centered
"Connect" card. Settings → Session is only for rotating the token or signing
out, because the token is effectively the password.

## Secrets

Host-centric, like WireGuard: a host list on the left, a detail panel on the
right. The panel shows the host's public key (with Copy), a stacked SSH/sudo
password editor, and **Rotate key** - or **Generate & install key** when no key
is assigned. Values are encrypted at rest and never returned. Rotating keeps the
key's name, suffixing `-2` if the name is still shared by another host.

## Decision: Hosts and Secrets stay top-level

Hosts and Secrets are primary, high-frequency resources. Settings is for
configuration *about the app* - appearance, module visibility, token, audit,
about - which keeps the common workflows one click away and stops Settings from
becoming a junk drawer.

## Module UI

Modules render through one pipeline, so the router has no per-module cases:

- `MODULE_UI` in `js/registry.js` maps a module id to `{ glyph, view,
  autoAction, onStart, onResult, refresh }`. WireGuard (topology), Storage
  (host/pool tables), and Probe (host table) register custom views; everything
  else uses `viewModuleGeneric`.
- Action inputs are generated from `inputSchema`; results render as JSON unless
  a custom view exists.
- `runModuleAction(id, action, input)` owns loading/error/result state.
- Discovery for background modules is cached server-side; pages read
  `GET /api/modules/{id}/state` instead of scanning on open.

Adding a module with actions needs no frontend change.

## Source layout

- `js/util.js` - escaping, formatting, time, copy, stroke icons, `mark()`.
- `js/theme.js` - presets, OKLCH derivation, persistence, `presetOptions()`.
- `js/dom.js` - `el`, `toast`.
- `js/state.js` - shared state and module UI state.
- `js/layout.js` - section/panel/split primitives.
- `js/api.js` - token + fetch wrapper.
- `js/views/` - overview, hosts, secrets, settings, generic module page.
- `js/modules/` - wireguard, disks, kernel custom views.
- `js/registry.js` - module presentation registry.
- `js/render.js` - routing, nav, shell, `paintDynamic`.
- `js/actions.js` - data loading, error handling, action runner.
- `js/events.js` - DOM event delegation.
- `js/main.js` - boot and polling. `app.js` applies the theme first.

The dependency graph is acyclic: `render` depends on views + registry; `actions`
depends on `render`; `main`/`events` depend on both. `render` receives the module
loader through `setModuleLoader` so it never imports `actions`.

## Notes

- Enabled modules live in `localStorage` for now; a server-side per-user
  preference is future work.
- Routing is hash-based (`#/overview`, `#/hosts`, `#/secrets`, `#/settings`,
  `#/module/<id>`), so links are shareable and back/forward work.
