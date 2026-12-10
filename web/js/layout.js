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

function splitList(left, right) {
  return `<div class="split split-list"><div class="split-col">${left}</div><div class="split-aside">${right}</div></div>`;
}

function splitSide(main, side) {
  return `<div class="split split-side"><div class="split-col">${main}</div><div class="split-aside">${side}</div></div>`;
}

export { section, panel, panelEmpty, splitList, splitSide };
