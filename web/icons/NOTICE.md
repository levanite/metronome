# Vendored third-party assets

Only the assets the UI actually renders are vendored here. Nothing is fetched
at build time, so `go build` stays offline and the binary is self-contained.

## web/icons/mark/

Product and service marks from [Simple Icons](https://github.com/simple-icons/simple-icons).

- Licence: **CC0-1.0** (no attribution required). The underlying logos remain
  the trademarks of their owners; they are used only to identify the software
  they represent, which is nominative use.
- Retrieved: 2026-12-09 from `https://cdn.simpleicons.org/<slug>`.
- `fill` is rewritten to `currentColor` so the mark follows the theme, and the
  file is drawn through a CSS mask (`styles.css`), so no per-theme copies.
- Slug spelling differs between icon sets: Simple Icons uses `pihole`, whereas
  selfh.st and dashboard-icons use `pi-hole`. Validate slugs when adding one.

Currently vendored: `wireguard`.

Adding a mark: copy the SVG to `web/icons/mark/`, add one `.mark-<name>` rule to
`web/styles.css`, and reference it from the module's `glyph` in
`web/js/registry.js`. It then appears in the sidebar at 16px.

## web/icons/distro/

Distro marks from [Simple Icons](https://github.com/simple-icons/simple-icons),
retrieved 2026-12-10 from `https://cdn.simpleicons.org/<slug>`. Same CC0 licence
and trademark caveat as above.

Unlike `mark/`, these keep the brand fill (the CDN default) and are drawn with
`<img>` in the host distro chip. Vendored slugs: `ubuntu`, `debian`, `fedora`,
`alpinelinux`, `archlinux`, `rockylinux`, `centos`, `almalinux`, `redhat`,
`opensuse`, `nixos`, `gentoo`, `linuxmint`, `raspberrypi`, `manjaro`, `proxmox`,
`popos`, `kalilinux`, `voidlinux`, `zorin`, `openwrt`, `truenas`, `unraid`,
`freebsd`. The os-release ID to slug mapping lives in `DISTRO_ICONS` in
`web/js/util.js`; add both a file and a mapping entry for a new distro.

## web/fonts/

- **Inter** — variable, Latin subset, via `@fontsource-variable/inter` 5.x.
  Licence: SIL Open Font License 1.1 (`LICENSE-inter.txt`).
- **JetBrains Mono** — variable, Latin subset, via
  `@fontsource-variable/jetbrains-mono` 5.x. Licence: SIL OFL 1.1
  (`LICENSE-jetbrains-mono.txt`).

Both licences permit self-hosting and bundling. Sizes: ~48 KB and ~40 KB.
