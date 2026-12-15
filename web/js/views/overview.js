import { state, isEnabled, modState } from "../state.js";
import { asArray, esc, timeAgo, emptyRow } from "../util.js";
import { section } from "../layout.js";
import { categoryLabel } from "../registry.js";

function hostRows(hosts) {
  if (!hosts.length) return emptyRow(6, "No hosts yet. Add one under Hosts.");
  return hosts.map((h) => `
    <tr>
      <td class="rail"><span class="rail-bar ${esc(h.status)}"></span></td>
      <td><span class="host-name">${esc(h.name)}</span></td>
      <td class="addr">${esc(h.address)}:${esc(h.port)}</td>
      <td>${h.groupName ? `<span class="tag">${esc(h.groupName)}</span>` : `<span class="muted">-</span>`}</td>
      <td class="lat">${h.latencyMs != null ? `${esc(h.latencyMs)} ms` : "-"}</td>
      <td><span class="state-cell"><span class="dot ${esc(h.status)}"></span>${esc(h.status)}</span></td>
    </tr>`).join("");
}

function fleet(hosts) {
  const up = hosts.filter((h) => h.status === "up").length;
  const down = hosts.filter((h) => h.status === "down").length;
  const unknown = hosts.length - up - down;
  const segments = [
    ...Array(up).fill("up"),
    ...Array(down).fill("down"),
    ...Array(unknown).fill("unknown"),
  ].map((s) => `<i class="${s}"></i>`).join("");

  const lastCheck = hosts.map((h) => h.checkedAt).filter(Boolean).sort().pop();
  const legend = [["online", up, "up"], ["down", down, "down"], ["unknown", unknown, "unknown"]]
    .filter(([, n]) => n > 0)
    .map(([label, n, cls]) => `<span><i class="dot ${cls}"></i>${label} <b>${n}</b></span>`)
    .join("");

  return `<div class="card fleet">
    <div>
      <div><span class="fleet-n">${up}</span><span class="fleet-of">/ ${hosts.length}</span></div>
      <div class="fleet-k">hosts online</div>
    </div>
    <div class="meter">${segments || `<i class="unknown"></i>`}</div>
    <div>
      <div class="legend">${legend}</div>
      <div class="sweep">${lastCheck ? `checked ${timeAgo(lastCheck)}` : "not checked yet"}</div>
    </div>
  </div>`;
}

function activity() {
  if (!state.audit.length) return `<p class="empty">No activity yet.</p>`;
  return `<div class="feed">${state.audit.slice(0, 7).map((e) => `
    <div class="feed-row">
      <span class="tag">${esc(e.action)}</span>
      <span class="grow muted" title="${esc(e.target ?? "")}">${esc(e.target ?? "-")}</span>
      <span class="feed-time">${timeAgo(e.ts)}</span>
    </div>`).join("")}</div>`;
}

// Enabled modules as summary tiles. Values are status facts we actually have
// (availability + last cached scan), not invented metrics.
function moduleTiles(mods) {
  if (!mods.length) return "";
  return `<div class="tiles">${mods.slice(0, 3).map((m) => {
    const ms = modState(m.id);
    const foot = ms.updatedAt ? `scanned ${timeAgo(ms.updatedAt)}` : "not scanned yet";
    const requires = asArray(m.requires);
    const needs = requires.length ? `needs ${requires.map(esc).join(", ")}` : "no external tools";
    return `<article class="tile">
      <div class="tile-label">${esc(m.name)}</div>
      <div class="tile-value">${m.available ? "Available" : "Unavailable"}</div>
      <div class="tile-sub">${esc(categoryLabel(m.category))} · ${needs}</div>
      <div class="tile-foot"><span class="dot ${m.available ? "up" : "unknown"}"></span>${esc(foot)}</div>
    </article>`;
  }).join("")}</div>`;
}

function viewOverview() {
  const hosts = state.hosts;
  const enabledMods = state.modules.filter((m) => isEnabled(m.id));

  return `${fleet(hosts)}
    <div class="cols">
      ${section("Hosts", `<table>
        <thead><tr><th></th><th>Host</th><th>Address</th><th>Group</th><th class="num">Latency</th><th>State</th></tr></thead>
        <tbody>${hostRows(hosts)}</tbody>
      </table>`)}
      ${section("Activity", activity())}
    </div>
    ${enabledMods.length ? moduleTiles(enabledMods) : ""}`;
}

export { viewOverview };
