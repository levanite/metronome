import { esc } from "./util.js";

function row(main, actions = "", opts = {}) {
  const { clickable = false, attrs = "", cls = "", itemKey = "" } = opts;
  const content = clickable
    ? `<button type="button" class="row-main" ${attrs}>${main}</button>`
    : `<div class="row-main">${main}</div>`;
  const rail = actions ? `<div class="row-actions">${actions}</div>` : "";
  const key = itemKey ? ` data-item-key="${esc(itemKey)}"` : "";
  return `<div class="row${cls ? ` ${cls}` : ""}"${key}>${content}${rail}</div>`;
}

// Flush, full-height segment for a row's action rail.
function rowAction(label, attrs = "", cls = "") {
  return `<button class="row-action${cls ? ` ${cls}` : ""}" type="button" ${attrs}>${esc(label)}</button>`;
}

function tabBar(items, active, action) {
  return `<div class="subtabs">${items
    .map(([id, label]) => `<button class="subtab ${id === active ? "active" : ""}" type="button" data-action="${esc(action)}" data-tab="${esc(id)}">${esc(label)}</button>`)
    .join("")}</div>`;
}

function errorSection(message) {
  return section("Last action", `<div class="warnbox">${esc(message)}</div>`);
}

function section(title, body, opts = {}) {
  const { note = "", action = "", cls = "" } = opts;
  const head = (title || note || action)
    ? `<div class="section-head">
         <div class="grow">
           ${title ? `<h2>${esc(title)}</h2>` : ""}
           ${note ? `<p class="muted small">${note}</p>` : ""}
         </div>
         ${action ? `<div class="section-actions">${action}</div>` : ""}
       </div>`
    : "";
  return `<div class="card section ${cls}">${head}${body}</div>`;
}

function panel(body, cls = "", itemKey = "") {
  const key = itemKey ? ` data-item-key="${esc(itemKey)}"` : "";
  return `<div class="card panel ${cls}"${key}>${body}</div>`;
}

function panelEmpty(title, note = "") {
  return panel(`<div class="panel-empty"><p class="muted">${esc(title)}</p>${note ? `<p class="muted small">${esc(note)}</p>` : ""}</div>`);
}

function driftRow({ label, tag = "", detail = "", actions = "" }) {
  const main = `<div class="strong">${esc(label)}${tag ? ` <span class="tag">${esc(tag)}</span>` : ""}</div><div class="muted small">${esc(detail)}</div>`;
  return row(main, actions);
}

function driftList(rows, opts = {}) {
  const { empty = "", hint = "", cls = "" } = opts;
  if (!rows.length) return section("Drift", `<p class="hint">${empty}</p>`, { cls });
  return section("Drift", `<p class="hint">${hint}</p><div class="drift-list">${rows.join("")}</div>`, { cls });
}

function splitList(left, right) {
  return `<div class="split split-list"><div class="split-col">${left}</div><div class="split-aside">${right}</div></div>`;
}

function splitSide(main, side) {
  return `<div class="split split-side"><div class="split-col">${main}</div><div class="split-aside">${side}</div></div>`;
}

export { section, panel, panelEmpty, splitList, splitSide, driftRow, driftList, row, rowAction, tabBar, errorSection };
