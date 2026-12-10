# UI design spec (working)

Status: **implemented** on `feat-ui-overhaul`. Palette is a base preset x
light/dark. Neutral/green/coffee came from the mockups (Stone/Standard,
Sage/Fern, Latte/Espresso); sand, ocean and plum were added after implementation
and are derived rather than mocked up - preview them with
`node docs/mockups/dump-tokens.mjs && python3 docs/mockups/palettes.py`.
`docs/ui.md` documents the built result.

Mockups are review artifacts rendered by `docs/mockups/render.py` and
`docs/mockups/icons.py`; nothing here is implemented yet.

## Decisions

| # | Decision | Notes |
|---|---|---|
| 1 | **Simple Icons (CC0) only**, vendored subset — no submodule | Brand/product marks. WireGuard vendored now; distro/service marks added with the hosts chip. |
| 2 | Generic UI glyphs stay as the inline stroke set in `web/js/util.js` | Simple Icons has no affordances (search, plus, refresh, chevrons). Extend that map rather than adding a second icon library. |
| 3 | Distro icons as a **coloured chip in the Hosts list** | Needs `/etc/os-release` over SSH from the probe — backend work, not UI-only. |
| 4 | Self-host **Inter + JetBrains Mono** (both OFL-1.1) | Report real woff2 sizes when vendored; subset to Latin if heavy. |
| 5 | Command palette (`Ctrl/⌘K`) | Deferred. |
| 6 | Scope: **restyle first**, structural changes only where they earn it | Exceptions listed below. |
| 7 | Palette | **Resolved:** base preset (neutral, sand, coffee, green, ocean, plum) + light/dark, derived in `web/js/theme.js`. Surface chroma is per-mode; light needs more to read. |

## Icon policy

- Files: `web/icons/mark/*.svg`, rewritten to `fill="currentColor"` at vendor
  time so icons follow theme tokens and never need per-theme copies.
- Provenance: `web/icons/NOTICE.md` records upstream repo, tag/sha, and the slug
  alias table. Slugs differ between sets — Simple Icons uses `pihole`, the
  homelab sets use `pi-hole`.
- Refresh: `scripts/icons.sh` with a pinned ref, reading `web/icons/icons.txt`.
  It must fail loudly on a 404 instead of shipping a blank icon.
- `web/embed.go` currently embeds `index.html app.js styles.css js`; the icon
  directory must be added or the binary silently ships without icons.
- **Colour rule:** monochrome ink in the rail; colour allowed only in the host
  identity chip; never a colour mark next to a coloured status pill on the same
  row.
- Fallback: module wraps a known product → its mark; otherwise an inline glyph.

Verified present in Simple Icons (HTTP 200): wireguard, ubuntu, debian,
archlinux, fedora, raspberrypi, docker, kubernetes, homeassistant, pihole,
proxmox, truenas, jellyfin, portainer, synology, openwrt, tailscale.

## Structural changes that earn their keep

- **Overview** — one fleet meter (segmented state counts) replaces six
  equal-weight stat cards.
- **Hosts** — distro identity chip plus a row-click detail drawer, reusing the
  existing `splitList` pattern instead of a separate flow.
- **Modules** — per-module mark instead of one repeated cube glyph.

Everything else is restyle-only: same markup, new tokens.

## Token contract

Components read semantic names only, so a theme is a block that redefines them
and a module page is styled correctly without knowing colour values.

```css
--surface-0..3      /* rail, canvas, card, raised */
--line, --line-strong
--text-1..3         /* primary, secondary, tertiary */
--accent, --accent-ink
--state-up, --state-warn, --state-down, --state-unknown
--radius-control: 7px;  --radius-card: 10px;  --step: 4px;
```

Palette requirements, measured on the card surface: body >= 9:1, secondary
>= 6:1, tertiary >= 4.5:1, accent-fill label >= 4.5:1. All five candidates meet
these.

## Principles

1. State owns saturation; chrome accent is quieter than any status colour.
2. Ramps generated at equal lightness steps, near-zero chroma in surfaces.
3. 1px rules, never shadows; one top-edge highlight per card.
4. Six type sizes: 21 / 14 / 13 / 12.5 / 9-mono / 10.5-mono. Tabular numerals.
5. State is never hue-only: dot + label, plus a row rail on host rows.
6. Density over airiness: 40px rows, 8px rhythm.
7. One metaphor: a rack — LEDs, rails, platters, fleet meter.

## Legacy mockups

The six renders (sage, stone, latte, fern, espresso, standard) were the palette
decision aid. They are reproduced by `docs/mockups/render.py`, which needs PIL and
local fonts and is not part of the build.

## Follow-ups

1. Host distro chip: read `/etc/os-release` in the probe over SSH, then vendor
   the distro marks and render a coloured chip in the Hosts list.
2. `scripts/icons.sh` to refresh the vendored marks from a pinned Simple Icons
   release, failing on unknown slugs.
3. Full-colour marks (selfh.st CC-BY-4.0 / dashboard-icons Apache-2.0) remain an
   option for a module catalog page, where there is no status to compete with.
4. Rail collapse behaviour below 900px is currently icons-only at 760px; revisit
   if the module list grows.
