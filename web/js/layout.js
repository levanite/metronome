import { esc } from "./util.js";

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

function panel(body, cls = "") {
  return `<div class="card panel ${cls}">${body}</div>`;
}

function panelEmpty(title, note = "") {
  return panel(`<div class="panel-empty"><p class="muted">${esc(title)}</p>${note ? `<p class="muted small">${esc(note)}</p>` : ""}</div>`);
}

function driftRow({ label, tag = "", detail = "", actions = "" }) {
  return `<div class="drift-row">
    <div class="grow"><div class="strong">${esc(label)}${tag ? ` <span class="tag">${esc(tag)}</span>` : ""}</div><div class="muted small">${esc(detail)}</div></div>
    ${actions ? `<div class="action-row">${actions}</div>` : ""}
  </div>`;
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

export { section, panel, panelEmpty, splitList, splitSide, driftRow, driftList };
