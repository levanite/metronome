const ICONS = {
  overview: '<rect x="3" y="3" width="7" height="9" rx="1"/><rect x="14" y="3" width="7" height="5" rx="1"/><rect x="14" y="12" width="7" height="9" rx="1"/><rect x="3" y="16" width="7" height="5" rx="1"/>',
  module: '<path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><path d="M3.3 7 12 12l8.7-5"/><path d="M12 22V12"/>',
  hosts: '<rect x="2" y="3" width="20" height="7" rx="2"/><rect x="2" y="14" width="20" height="7" rx="2"/><path d="M6 6.5h.01M6 17.5h.01"/>',
  secrets: '<circle cx="7.5" cy="15.5" r="4.5"/><path d="M10.7 12.3 21 2"/><path d="M16 6l2 2"/><path d="M18 4l2 2"/>',
  settings: '<path d="M4 21v-7M4 10V3M12 21v-9M12 8V3M20 21v-5M20 12V3M1 14h6M9 8h6M17 16h6"/>',
  refresh: '<path d="M21 12a9 9 0 1 1-3-6.7"/><path d="M21 3v6h-6"/>',
  disk: '<rect x="3" y="3" width="18" height="5" rx="1.5"/><rect x="3" y="9.5" width="18" height="5" rx="1.5"/><rect x="3" y="16" width="18" height="5" rx="1.5"/>',
  sliders: '<path d="M4 6h16M4 12h16M4 18h16"/><circle cx="9" cy="6" r="2.2"/><circle cx="15" cy="12" r="2.2"/><circle cx="8" cy="18" r="2.2"/>',
  activity: '<path d="M3 12h3.5l2.5-6 4 12 2.5-6H21"/>',
  archive: '<rect x="3" y="4" width="18" height="4" rx="1"/><path d="M5 8v11a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V8"/><path d="M10 12h4"/>',
  chevron: '<path d="m9 6 6 6-6 6"/>',
  search: '<circle cx="11" cy="11" r="7"/><path d="m20 20-3.4-3.4"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
};

function icon(name, size = 18) {
  return `<svg class="icon" viewBox="0 0 24 24" width="${size}" height="${size}" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${ICONS[name] ?? ICONS.module}</svg>`;
}

// Product marks (Simple Icons, CC0) are drawn as a CSS mask so they take
// currentColor and need no per-theme copy. The mask URL lives in styles.css
// (one rule per mark) because the CSP forbids inline style attributes.
function mark(name) {
  return `<span class="mark mark-${name}" aria-hidden="true"></span>`;
}

// os-release ID -> vendored brand-coloured SVG. Unknown ids render a text-only
// chip so a host is never hidden.
const DISTRO_ICONS = {
  ubuntu: "ubuntu",
  debian: "debian",
  fedora: "fedora",
  alpine: "alpinelinux",
  arch: "archlinux",
  archarm: "archlinux",
  rocky: "rockylinux",
  centos: "centos",
  almalinux: "almalinux",
  rhel: "redhat",
  "opensuse-leap": "opensuse",
  "opensuse-tumbleweed": "opensuse",
  opensuse: "opensuse",
  sles: "opensuse",
  nixos: "nixos",
  gentoo: "gentoo",
  linuxmint: "linuxmint",
  raspbian: "raspberrypi",
  manjaro: "manjaro",
  proxmox: "proxmox",
  pop: "popos",
  kali: "kalilinux",
  void: "voidlinux",
  zorin: "zorin",
  openwrt: "openwrt",
  truenas: "truenas",
  unraid: "unraid",
  freebsd: "freebsd",
};

function distroChip(id, name) {
  const label = String(name || id || "").trim();
  if (!label) return "";
  const slug = DISTRO_ICONS[String(id || "").toLowerCase()];
  const glyph = slug
    ? `<img class="distro-icon" src="/icons/distro/${slug}.svg" alt="" aria-hidden="true">`
    : "";
  return `<span class="distro-chip" title="${esc(label)}">${glyph}<span>${esc(label)}</span></span>`;
}

function esc(value) {
  return String(value ?? "").replace(/[&<>"']/g, (c) => (
    { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]
  ));
}

function copyButton(value, label = "Copy") {
  return `<button class="btn xs ghost" data-action="copy-value" data-value="${esc(value)}">${esc(label)}</button>`;
}

// API payloads are untrusted input. Use this instead of `value || []` so an
// object or null never reaches .map/.filter and blanks the page.
function asArray(value) {
  return Array.isArray(value) ? value.filter((item) => item !== null && item !== undefined) : [];
}

// options renders <option> elements. value and label are a key or a function of
// the item; blank adds a leading option with an empty value.
function options(items, opts = {}) {
  const { value = "id", label = "name", selected, blank = "" } = opts;
  const pick = (src, item) => (typeof src === "function" ? src(item) : item[src]);
  const head = blank ? `<option value="">${esc(blank)}</option>` : "";
  const rows = asArray(items).map((item) => {
    const v = pick(value, item);
    const sel = selected !== undefined && String(v) === String(selected) ? " selected" : "";
    return `<option value="${esc(v)}"${sel}>${esc(pick(label, item))}</option>`;
  }).join("");
  return head + rows;
}

// emptyRow is the full-width "nothing here" row for a table body.
function emptyRow(cols, text) {
  return `<tr><td colspan="${cols}" class="empty">${esc(text)}</td></tr>`;
}

function short(text, n = 44) {
  const s = String(text ?? "");
  return s.length > n ? `${s.slice(0, n)}...` : s;
}

function timeAgo(iso) {
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) return "";
  const s = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (s < 60) return `${s}s ago`;
  const m = Math.round(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.round(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.round(h / 24)}d ago`;
}

// durationSince formats elapsed time for a running operation (0:07, 3:41).
function durationSince(iso) {
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) return "";
  const total = Math.max(0, Math.floor((Date.now() - then) / 1000));
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

async function copyText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // fall through to the legacy path
  }
  try {
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.className = "offscreen";
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(area);
    return ok;
  } catch {
    return false;
  }
}

function fmtBytes(n) {
  n = Number(n) || 0;
  if (n <= 0) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${i === 0 || v >= 10 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
}

export { ICONS, icon, mark, distroChip, esc, copyButton, short, timeAgo, durationSince, copyText, fmtBytes, asArray, options, emptyRow };
