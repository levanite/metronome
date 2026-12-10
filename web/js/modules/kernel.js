import { state, modState, modUi } from "../state.js";
import { asArray, esc, timeAgo } from "../util.js";
import { section, panel, panelEmpty, splitList, driftRow, driftList } from "../layout.js";

export function viewKernel(mod) {
  const ms = modState("kernel");
  const updated = ms.updatedAt ? ` · updated ${timeAgo(ms.updatedAt)}` : "";
  const header = section(mod.name, "", {
    note: `Per-host values go to <span class="mono">/etc/sysctl.d/90-homelab-kernel.conf</span>. Group defaults go to the lower-priority <span class="mono">80-homelab-group.conf</span>.${esc(updated)}`,
    action: `<button class="btn primary" data-action="module-run" data-module="kernel" data-module-action="discover" ${ms.loading ? "disabled" : ""}>${ms.loading ? "Scanning..." : "Re-scan"}</button>`,
  });

  if (ms.loading && !ms.data) return header + `<div class="card"><p class="muted">Scanning...</p></div>`;
  if (ms.error && !ms.data) return header + `<div class="card"><div class="warnbox">${esc(ms.error)}</div></div>`;
  if (!ms.data) return header + `<div class="card"><p class="empty">No data yet.</p></div>`;

  const errBox = ms.error ? section("Last action", `<div class="warnbox">${esc(ms.error)}</div>`) : "";
  return header + errBox + kernelDrift(ms.data) + splitList(kernelListView(ms.data), kernelMain(ms.data));
}

export function kernelEntryValues(form) {
  const values = {};
  form.querySelectorAll(".kernel-entry").forEach((row) => {
    const key = row.getAttribute("data-key");
    const input = row.querySelector(".kernel-val");
    if (key && input) values[key] = input.value.trim();
  });
  return values;
}

// One list column: groups first, then hosts, separated by a labelled divider.
function entriesMap(entries) {
  const out = {};
  for (const e of entries || []) {
    if (e && e.key) out[e.key] = e.value;
  }
  return out;
}

function diffKernel(desired, actual) {
  const missing = [];
  const changed = [];
  const extra = [];
  for (const key of Object.keys(desired)) {
    if (!(key in actual)) missing.push(key);
    else if (actual[key] !== desired[key]) changed.push(key);
  }
  for (const key of Object.keys(actual)) {
    if (!(key in desired)) extra.push(key);
  }
  return { missing, changed, extra, total: missing.length + changed.length + extra.length };
}

function kernelDrift(data) {
  const cfg = state.configDoc && state.configDoc.config && state.configDoc.config.kernel;
  if (!cfg || typeof cfg !== "object") return "";
  const desiredHosts = cfg.hosts || {};
  const desiredGroups = cfg.groups || {};
  const hostIDs = Object.keys(desiredHosts);
  const groupNames = Object.keys(desiredGroups);
  if (!hostIDs.length && !groupNames.length) return "";

  const byHost = new Map((data.hosts || []).map((h) => [h.hostId, h]));
  const groupActual = new Map();
  for (const h of data.hosts || []) {
    if (h.ok && h.groupName && !groupActual.has(h.groupName)) groupActual.set(h.groupName, h.groupEntries || []);
  }

  const rows = [];
  for (const id of hostIDs) {
    const desired = desiredHosts[id] || {};
    const host = byHost.get(id);
    if (!host) {
      rows.push(kernelDriftRow("host", id, "host not found", null));
      continue;
    }
    if (!host.ok) {
      rows.push(kernelDriftRow("host", id, host.error || "scan failed", null));
      continue;
    }
    const diff = diffKernel(desired, entriesMap(host.entries));
    if (diff.total) rows.push(kernelDriftRow("host", id, host.hostName || id, diff));
  }
  for (const name of groupNames) {
    const desired = desiredGroups[name] || {};
    const entries = groupActual.get(name);
    if (!entries) {
      rows.push(kernelDriftRow("group", name, "no reachable host in group", null));
      continue;
    }
    const diff = diffKernel(desired, entriesMap(entries));
    if (diff.total) rows.push(kernelDriftRow("group", name, name, diff));
  }

  if (!rows.length) return driftList(rows, { empty: "Saved kernel config matches the hosts." });
  return driftList(rows, { hint: `${rows.length} scope${rows.length === 1 ? "" : "s"} differ from the saved config.` });
}

function kernelDriftRow(scope, id, label, diff) {
  const detail = diff
    ? [
        diff.missing.length ? `missing: ${diff.missing.join(", ")}` : "",
        diff.changed.length ? `changed: ${diff.changed.join(", ")}` : "",
        diff.extra.length ? `extra: ${diff.extra.join(", ")}` : "",
      ].filter(Boolean).join(" · ")
    : "could not compare";
  const actions = diff
    ? `<button class="btn xs" data-action="kernel-drift-apply" data-scope="${scope}" data-id="${esc(id)}">Apply saved</button><button class="btn xs ghost" data-action="kernel-drift-adopt" data-scope="${scope}" data-id="${esc(id)}">Save actual</button>`
    : "";
  return driftRow({ label, tag: scope, detail, actions });
}

function kernelListView(data) {
  const ui = modUi("kernel");
  const groups = asArray(data.groups).slice().sort((a, b) => a.name.localeCompare(b.name));
  const hosts = asArray(data.hosts);
  const groupRows = groups.length
    ? groups.map((g) => kernelGroupRow(g, ui.selectedGroup)).join("")
    : `<p class="empty small">No groups.</p>`;
  const hostRows = hosts.length
    ? hosts.map((h) => kernelHostRow(h, ui.selected)).join("")
    : `<p class="empty small">No hosts.</p>`;

  return section("", `<div class="list-head">Groups</div>
    <div class="pick">${groupRows}</div>
    <div class="list-head">Hosts</div>
    <div class="pick">${hostRows}</div>`, { cls: "kernel-list" });
}

function kernelMain(data) {
  const ui = modUi("kernel");
  const catalog = data.catalog || [];
  const group = (data.groups || []).find((g) => g.name === ui.selectedGroup);
  if (group) return kernelGroupEditor(group, catalog);
  const host = (data.hosts || []).find((h) => h.hostId === ui.selected);
  if (host) return kernelEditor(host, catalog);
  return panelEmpty("Select a host or group to edit its parameters.");
}

function kernelHostRow(h, selectedId) {
  const selected = h.hostId === selectedId;
  const count = (h.entries || []).length;
  const meta = h.ok ? `${count} parameter${count === 1 ? "" : "s"}` : "scan failed";
  const group = h.groupName ? `<span class="tag">${esc(h.groupName)}</span>` : "";
  return `<button class="pick-item kernel-host ${selected ? "active" : ""}" data-kernel-host="${esc(h.hostId)}">
    <div class="disk-host-row-top">
      <span class="strong">${esc(h.hostName)}</span>
      <span class="muted small mono">${h.ok ? count : "err"}</span>
    </div>
    <div class="disk-host-row-sub mono small">${esc(h.username)}@${esc(h.address)}</div>
    <div class="disk-host-row-meta small ${h.ok ? "muted" : "bad"}">${meta} ${group}</div>
  </button>`;
}

function kernelGroupRow(g, selectedName) {
  const selected = g.name === selectedName;
  const count = g.hostCount || 0;
  const defaults = (g.entries || []).length;
  return `<button class="pick-item kernel-host ${selected ? "active" : ""}" data-kernel-group="${esc(g.name)}">
    <div class="disk-host-row-top">
      <span class="strong">${esc(g.name)}</span>
      <span class="muted small mono">${defaults}</span>
    </div>
    <div class="disk-host-row-sub mono small">${esc(g.file || "80-homelab-group.conf")}</div>
    <div class="disk-host-row-meta small muted">${count} host${count === 1 ? "" : "s"} &middot; ${defaults} default${defaults === 1 ? "" : "s"}</div>
  </button>`;
}

function kernelEditor(host, catalog) {
  catalog = asArray(catalog);
  if (!host.ok) {
    return panel(`<div class="panel-head"><div class="panel-title">${esc(host.hostName)}</div></div>
      <div class="warnbox">${esc(host.error || "scan failed")}</div>`);
  }

  const info = new Map(catalog.map((p) => [p.key, p]));
  const entries = host.entries || [];
  const rows = entries.length
    ? entries.map((e) => kernelEntryRow(e, info.get(e.key))).join("")
    : `<p class="muted small kernel-empty">No parameters set.</p>`;

  const groupNote = host.groupName
    ? `<div class="muted small">group <span class="tag">${esc(host.groupName)}</span> &middot; ${(host.groupEntries || []).length} group default${(host.groupEntries || []).length === 1 ? "" : "s"}</div>`
    : "";

  const head = `<div class="panel-head">
    <div class="grow">
      <div class="panel-title">${esc(host.hostName)}</div>
      <div class="muted small mono">${esc(host.dir)}/90-homelab-kernel.conf</div>
      ${groupNote}
    </div>
  </div>`;

  return panel(`${head}
    <form class="kernel-form" data-host="${esc(host.hostId)}">
      <div class="kernel-entries" id="kernel-entries">${rows}</div>
      ${kernelAddControls(host.values || {}, catalog)}
      <div class="form-actions action-row"><button class="btn primary" type="submit">Save</button></div>
    </form>`);
}

function kernelGroupEditor(group, catalog) {
  catalog = asArray(catalog);
  const info = new Map(catalog.map((p) => [p.key, p]));
  const entries = group.entries || [];
  const rows = entries.length
    ? entries.map((e) => kernelEntryRow(e, info.get(e.key))).join("")
    : `<p class="muted small kernel-empty">No group defaults.</p>`;
  const values = Object.fromEntries(entries.map((e) => [e.key, e.value]));
  const count = group.hostCount || 0;

  const head = `<div class="panel-head">
    <div class="grow">
      <div class="panel-title">${esc(group.name)} <span class="tag">${count} host${count === 1 ? "" : "s"}</span></div>
      <div class="muted small mono">${esc(group.file || "80-homelab-group.conf")}</div>
      <div class="muted small">Lower priority than the per-host 90 file, so host values win.</div>
    </div>
  </div>`;

  return panel(`${head}
    ${kernelGroupResult(modUi("kernel").groupResult, group.name)}
    <form class="kernel-group-form" data-group="${esc(group.name)}">
      <div class="kernel-entries">${rows}</div>
      ${kernelAddControls(values, catalog)}
      <div class="form-actions action-row"><button class="btn primary" type="submit">Save group</button></div>
    </form>`);
}

function kernelAddControls(values, catalog) {
  return `<div class="kernel-add">
      <div class="kernel-add-row">
        <select class="kernel-add-select" aria-label="Add a parameter">
          <option value="">Add a parameter…</option>
          ${kernelOptions(values, catalog)}
          <option value="__custom__">Custom parameter…</option>
        </select>
        <button class="btn kernel-add-btn" type="button" data-action="kernel-add" disabled>Add</button>
      </div>
      <div class="kernel-add-preview muted small" hidden></div>
      <div class="kernel-custom-add" hidden>
        <input class="kernel-custom-key" placeholder="net.core.example" spellcheck="false" aria-label="Parameter name">
        <input class="kernel-custom-value" placeholder="value" spellcheck="false" aria-label="Parameter value">
        <p class="hint kernel-add-hint">Custom keys are written as-is. Use dotted sysctl names.</p>
      </div>
    </div>`;
}

function kernelGroupResult(result, groupName) {
  if (!result || result.group !== groupName) return "";
  const hosts = result.hosts || [];
  const rows = hosts.length
    ? hosts.map((h) => `<div class="kv"><span>${esc(h.hostName)}</span><span class="${h.ok ? "muted" : "bad"}">${h.ok ? "saved" : esc(h.error || "failed")}</span></div>`).join("")
    : `<p class="muted small">No hosts are in this group.</p>`;
  return `<div class="kernel-group-result"><div class="muted small">Last save: ${esc(result.group)} &rarr; ${esc(result.file || "")}</div>${rows}</div>`;
}

function kernelEntryRow(entry, param) {
  const info = param && param.description
    ? `<span class="kernel-info" title="${esc(param.description)}">i</span>`
    : "";
  return `<div class="kernel-entry" data-key="${esc(entry.key)}">
    <span class="kernel-key mono">${esc(entry.key)}</span>
    <span class="kernel-info-cell">${info}</span>
    <input class="kernel-val" value="${esc(entry.value)}" spellcheck="false" aria-label="${esc(entry.key)}">
    <button class="btn xs ghost kernel-remove" type="button" data-action="kernel-remove" title="Remove">&times;</button>
  </div>`;
}

function kernelOptions(values, catalog) {
  const order = [];
  const byCat = new Map();
  for (const p of catalog) {
    if (!byCat.has(p.category)) { byCat.set(p.category, []); order.push(p.category); }
    byCat.get(p.category).push(p);
  }
  const vals = values || {};
  return order.map((cat) => {
    const opts = byCat.get(cat).map((p) => {
      const current = vals[p.key];
      const val = current !== undefined ? current : p.default;
      return `<option value="${esc(p.key)}" data-value="${esc(val)}" data-desc="${esc(p.description || "")}">${esc(p.key)}</option>`;
    }).join("");
    return `<optgroup label="${esc(cat)}">${opts}</optgroup>`;
  }).join("");
}
