import { state, modState } from "../state.js";
import { asArray, esc } from "../util.js";
import { section } from "../layout.js";

function moduleField(field) {
  const label = esc(field.label || field.name);
  const req = field.required ? " required" : "";
  const def = field.default ?? "";
  if (field.type === "number") {
    return `<label>${label}<input name="${esc(field.name)}" type="number" value="${esc(def)}"${req}></label>`;
  }
  if (field.name === "hostId") {
    const opts = state.hosts.map((h) => `<option value="${esc(h.id)}">${esc(h.name)}</option>`).join("");
    const all = field.required ? "" : `<option value="">(all hosts)</option>`;
    return `<label>${label}<select name="hostId"${req}>${all}${opts}</select></label>`;
  }
  return `<label>${label}<input name="${esc(field.name)}" value="${esc(def)}"${req}></label>`;
}

function moduleActionForm(mod, action, ms) {
  const fields = asArray(action.inputSchema).map(moduleField).join("");
  return `<form class="module-action-form" data-module="${esc(mod.id)}" data-module-action="${esc(action.id)}">
    ${fields ? `<div class="formgrid">${fields}</div>` : ""}
    <div class="form-actions action-row"><button class="btn primary" type="submit" ${ms.loading ? "disabled" : ""}>${ms.loading ? "Running..." : esc(action.name)}</button></div>
  </form>`;
}

function viewModuleGeneric(mod) {
  const ms = modState(mod.id);
  const reqList = asArray(mod.requires);
  const caps = reqList.length
    ? reqList.map((r) => `<span class="cap ${state.caps[r] ? "on" : ""}">${esc(r)}</span>`).join("")
    : `<span class="cap on">no external tools</span>`;
  const status = `<div class="caps">${caps}</div>
    <div class="muted small">${mod.available ? "Available" : "Unavailable - missing tools"} &middot; category: ${esc(mod.category)}</div>`;
  const header = section(mod.name, status, { note: esc(mod.description) });

  const actions = asArray(mod.actions).map((a) =>
    section(a.name, `${a.description ? `<p class="muted small">${esc(a.description)}</p>` : ""}${moduleActionForm(mod, a, ms)}`));

  let result = "";
  if (ms.error) {
    result = section("Result", `<div class="warnbox">${esc(ms.error)}</div>`);
  } else if (ms.data !== null && ms.data !== undefined) {
    result = section("Result", `<pre class="module-result">${esc(JSON.stringify(ms.data, null, 2))}</pre>`);
  }

  return header + (actions.length ? actions.join("") : section("Actions", `<p class="empty">No actions.</p>`)) + result;
}

function probeTable() {
  const rows = state.hosts.length
    ? state.hosts.map((h) => `
        <tr>
          <td><span class="dot ${esc(h.status)}"></span> <span class="strong">${esc(h.name)}</span></td>
          <td class="mono">${esc(h.address)}:${esc(h.port)}</td>
          <td><span class="pill ${esc(h.status)}">${esc(h.status)}</span>${h.latencyMs != null ? ` <span class="muted small">${esc(h.latencyMs)}ms</span>` : ""}</td>
          <td class="actions-cell"><button class="btn xs" data-action="check" data-id="${esc(h.id)}">Check</button></td>
        </tr>`).join("")
    : `<tr><td colspan="4" class="empty">No hosts yet.</td></tr>`;
  return section("Hosts", `<table>
    <thead><tr><th>Host</th><th>Address</th><th>Status</th><th></th></tr></thead>
    <tbody>${rows}</tbody></table>`);
}

export { viewModuleGeneric, probeTable };
