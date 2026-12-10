import { state, isEnabled } from "../state.js";
import { esc, timeAgo } from "../util.js";
import { section } from "../layout.js";

function viewOverview() {
  const hosts = state.hosts;
  const up = hosts.filter((h) => h.status === "up").length;
  const down = hosts.filter((h) => h.status === "down").length;
  const unknown = hosts.length - up - down;
  const enabledMods = state.modules.filter((m) => isEnabled(m.id));

  const stats = `<div class="stats">
    <div class="stat"><div class="n">${hosts.length}</div><div class="k">Hosts</div></div>
    <div class="stat good"><div class="n">${up}</div><div class="k">Online</div></div>
    <div class="stat bad"><div class="n">${down}</div><div class="k">Offline</div></div>
    <div class="stat"><div class="n">${unknown}</div><div class="k">Unknown</div></div>
    <div class="stat"><div class="n">${state.keys.length}</div><div class="k">Secrets</div></div>
    <div class="stat"><div class="n">${enabledMods.length}</div><div class="k">Modules</div></div>
  </div>`;

  const hostList = hosts.length
    ? `<div class="list">${hosts.map((h) => `
        <div class="list-row">
          <span class="dot ${esc(h.status)}"></span>
          <div class="grow"><div class="strong">${esc(h.name)}</div><div class="muted mono">${esc(h.address)}:${h.port}</div></div>
          <span class="pill ${esc(h.status)}">${esc(h.status)}</span>
        </div>`).join("")}</div>`
    : `<p class="empty">No hosts yet. Add one under Hosts.</p>`;

  const activity = state.audit.length
    ? `<div class="list">${state.audit.slice(0, 6).map((e) => `
        <div class="list-row">
          <span class="tag">${esc(e.action)}</span>
          <div class="grow muted">${esc(e.target ?? "-")}</div>
          <span class="muted small">${timeAgo(e.ts)}</span>
        </div>`).join("")}</div>`
    : `<p class="empty">No activity yet.</p>`;

  return `${stats}
    <div class="cols">
      ${section("Host status", hostList)}
      ${section("Recent activity", activity)}
    </div>`;
}

export { viewOverview };
