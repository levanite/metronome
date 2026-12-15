import { state, isEnabled, modState, isGroupCollapsed, setGroupCollapsed } from "./state.js";
import { esc, icon, asArray, durationSince } from "./util.js";
import { el } from "./dom.js";
import { section } from "./layout.js";
import { viewOverview } from "./views/overview.js";
import { viewHosts } from "./views/hosts.js";
import { viewSecrets } from "./views/secrets.js";
import { viewSettings } from "./views/settings.js";
import { MODULE_UI, moduleView, moduleGlyph, modulePageActions, moduleCategory, categoryLabel, categoryRank } from "./registry.js";
import { closeModal } from "./modal.js";

let moduleLoader = null;
export function setModuleLoader(fn) { moduleLoader = fn; }
let lastRouteKey = "";
let lastSettingsTab = "";

// Controls that only read data or change local UI state. Every other control is
// disabled while maintenance mode is on, so a new mutating action fails closed
// instead of needing to be remembered here. The server rejects mutations too.
const IDLE_ACTIONS = new Set([
  "refresh", "copy-value",
  "settings-tab", "config-file", "theme-base", "theme-mode", "toggle-module",
  "select-secret-host", "clear-secret-host", "open-config", "sign-out", "cancel-rename-key",
  "maintenance-enter", "maintenance-leave",
  "wg-clear", "wg-edit-hooks", "wg-cancel-hooks",
  "kernel-add", "kernel-remove",
  "container-tab",
  "container-template-new", "container-template-edit",
  "container-env-new", "container-env-edit",
  "container-deployment-new", "container-deployment-edit",
  "container-deployment-containers", "container-clear-stack",
  "container-logs-refresh",
  "container-image-pull",
  "host-new",
]);

// Selection controls that only change which item a panel shows.
const IDLE_SELECTORS = "[data-node], [data-disk-host], [data-kernel-host], [data-kernel-group], [data-container-host], [data-container-log-tail], [data-container-filter]";

function applyMaintenanceGate(root) {
  if (!state.maintenance) return;
  root.querySelectorAll("button, input, select, textarea").forEach((node) => {
    const action = node.getAttribute("data-action");
    if (node.closest("[data-maintenance-ok]") || node.closest(IDLE_SELECTORS)) return;
    if (action && IDLE_ACTIONS.has(action)) return;
    node.disabled = true;
  });
}

// Re-trigger a CSS animation that may already be applied to a persistent node.
// A fresh node just gets the class; only a node that already carries it needs
// the remove/reflow/add dance to restart.
function restartAnimation(node, cls) {
  if (!node) return;
  if (!node.classList.contains(cls)) {
    node.classList.add(cls);
    return;
  }
  node.classList.remove(cls);
  void node.offsetWidth; // force reflow so the animation restarts
  node.classList.add(cls);
}

function currentRoute() {
  const hash = location.hash.replace(/^#\/?/, "");
  const parts = hash.split("/").filter(Boolean);
  if (parts[0] === "module" && parts[1]) {
    let id = "";
    try {
      id = decodeURIComponent(parts[1]);
    } catch {
      return { name: "overview" };
    }
    if (!/^[A-Za-z0-9._-]{1,64}$/.test(id) || ["__proto__", "constructor", "prototype"].includes(id)) {
      return { name: "overview" };
    }
    return { name: "module", id };
  }
  if (["overview", "hosts", "secrets", "settings"].includes(parts[0])) return { name: parts[0] };
  return { name: "overview" };
}

// Small caps context line above the page title, mirroring the sidebar groups.
const EYEBROW = { overview: "Fleet", module: "Modules", hosts: "Config", secrets: "Config", settings: "App" };

function navItem({ route, glyph, label, active, dot }) {
  return `<a class="nav-item ${active ? "active" : ""}" href="#/${route}">
    ${glyph}
    <span class="label">${esc(label)}</span>
    ${dot ? `<span class="dot ${esc(dot)}"></span>` : ""}
  </a>`;
}

function moduleGroups(modules) {
  const groups = new Map();
  for (const m of modules) {
    const key = moduleCategory(m);
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(m);
  }
  return [...groups.entries()]
    .map(([key, mods]) => ({ key, label: categoryLabel(key), modules: mods }))
    .sort((a, b) => categoryRank(a.key) - categoryRank(b.key) || a.label.localeCompare(b.label));
}

let navGroupsBound = false;
function bindNavGroups() {
  if (navGroupsBound) return;
  const node = el("nav-modules");
  if (!node) return;
  navGroupsBound = true;
  node.addEventListener("toggle", (event) => {
    const group = event.target;
    if (!group || !group.classList || !group.classList.contains("nav-group")) return;
    setGroupCollapsed(group.dataset.group, !group.open);
  }, true);
}

function renderNav() {
  const route = currentRoute();
  el("nav-main").innerHTML = navItem({
    route: "overview", glyph: icon("overview"), label: "Overview", active: route.name === "overview",
  });

  const enabled = state.modules
    .filter((m) => isEnabled(m.id))
    .sort((a, b) => String(a.name || a.id).localeCompare(String(b.name || b.id)));
  bindNavGroups();
  const item = (m) => navItem({
    route: `module/${encodeURIComponent(m.id)}`,
    glyph: moduleGlyph(m.id),
    label: m.name,
    active: route.name === "module" && route.id === m.id,
    dot: m.available ? "up" : "unknown",
  });
  el("nav-modules").innerHTML = enabled.length
    ? moduleGroups(enabled).map((group) => group.modules.length === 1
        ? item(group.modules[0])
        : `<details class="nav-group" data-group="${esc(group.key)}"${isGroupCollapsed(group.key) ? "" : " open"}>
            <summary class="nav-group-head"><span class="nav-group-label">${esc(group.label)}</span><span class="nav-group-count">${group.modules.length}</span></summary>
            <div class="nav-group-items">${group.modules.map(item).join("")}</div>
          </details>`).join("")
    : `<div class="nav-empty">No modules enabled</div>`;

  el("nav-config").innerHTML =
    navItem({ route: "hosts", glyph: icon("hosts"), label: "Hosts", active: route.name === "hosts" }) +
    navItem({ route: "secrets", glyph: icon("secrets"), label: "Secrets", active: route.name === "secrets" });

  el("nav-footer").innerHTML = navItem({
    route: "settings", glyph: icon("settings"), label: "Settings", active: route.name === "settings",
  });
}

// One-line fleet summary used as the page subtitle.
function fleetSummary() {
  const hosts = state.hosts;
  if (!hosts.length) return "No hosts yet";
  const up = hosts.filter((h) => h.status === "up").length;
  const down = hosts.filter((h) => h.status === "down").length;
  const unknown = hosts.length - up - down;
  const parts = [`${hosts.length} host${hosts.length === 1 ? "" : "s"}`, `${up} online`];
  if (down) parts.push(`${down} down`);
  if (unknown) parts.push(`${unknown} unknown`);
  return parts.join(" · ");
}

// The CSP forbids inline style attributes, so values that must be computed at
// render time (theme swatches, usage bars) are applied through the CSSOM.
function paintDynamic(root) {
  root.querySelectorAll("[data-bg]").forEach((node) => {
    node.style.background = node.getAttribute("data-bg");
  });
  root.querySelectorAll("[data-w]").forEach((node) => {
    node.style.width = `${node.getAttribute("data-w")}%`;
  });
}

function renderMaintenanceBanner() {
  const node = el("maintenance-banner");
  if (!state.maintenance) {
    node.hidden = true;
    node.innerHTML = "";
    return;
  }
  node.hidden = false;
  node.innerHTML = `<div><strong>Maintenance mode</strong><div class="muted small">Probes, discovery, and module actions are paused. Only the definitive config editor can write.</div></div><button class="btn xs" data-action="open-config">Open config</button>`;
}

function operationName(op) {
  const mod = state.modules.find((m) => m.id === op.moduleId);
  const action = mod && (mod.actions || []).find((a) => a.id === op.actionId);
  return `${mod ? mod.name : op.moduleId} · ${action ? action.name : op.actionId}`;
}

// Loading state lives next to the refresh control: the button spins and a short
// status line shows the server-owned operation. Nothing is inserted into the
// page, so running work does not shift the layout.
function inlineOperationHTML(op) {
  const progress = op.progress || {};
  const message = progress.message && progress.message !== "Starting" ? progress.message : operationName(op);
  const count = progress.total ? `<span class="op-count">${Math.min(progress.done || 0, progress.total)}/${progress.total}</span>` : "";
  const elapsed = `<span class="op-elapsed" data-op-started="${esc(op.startedAt || "")}">${esc(durationSince(op.startedAt))}</span>`;
  const seen = new Set();
  const steps = [];
  for (const step of asArray(op.steps)) {
    const text = step && step.message ? step.message : "";
    if (!text || text === message || seen.has(text)) continue;
    seen.add(text);
    steps.push(text);
  }
  const recent = steps.slice(-4).reverse();
  const history = recent.length
    ? `<ul class="inline-op-steps">${recent.map((text) => `<li>${esc(text)}</li>`).join("")}</ul>`
    : "";
  return `<div class="inline-op-row">
    <span class="inline-op-spinner" aria-hidden="true"></span>
    <div class="grow">
      <div class="inline-op-head"><span class="strong small">${esc(operationName(op))}</span>${count}${elapsed}</div>
      <div class="inline-op-msg">${esc(message)}</div>
      ${history}
    </div>
  </div>`;
}

function renderInlineOperations(running) {
  document.querySelectorAll("[data-op-inline]").forEach((node) => {
    const moduleId = node.getAttribute("data-op-inline");
    const ops = running.filter((op) => op.moduleId === moduleId);
    if (!ops.length) {
      node.hidden = true;
      node.innerHTML = "";
      return;
    }
    node.hidden = false;
    node.innerHTML = ops.map(inlineOperationHTML).join("");
  });
}

function renderOperations() {
  const status = el("op-status");
  const button = document.querySelector('#head-right [data-action="refresh"]');
  const running = asArray(state.operations)
    .filter((op) => op.status === "running")
    .sort((a, b) => new Date(b.startedAt || 0) - new Date(a.startedAt || 0));
  if (button) button.classList.toggle("spinning", running.length > 0);
  renderInlineOperations(running);
  if (!status) return;
  if (!running.length) {
    status.hidden = true;
    status.innerHTML = "";
    return;
  }
  const op = running[0];
  const progress = op.progress || {};
  const message = progress.message && progress.message !== "Starting" ? progress.message : operationName(op);
  const count = progress.total ? ` <span class="op-count">${Math.min(progress.done || 0, progress.total)}/${progress.total}</span>` : "";
  const extra = running.length > 1 ? ` <span class="op-count">+${running.length - 1}</span>` : "";
  status.hidden = false;
  status.innerHTML = `<span class="op-status-text">${esc(message)}</span>${count}${extra} <span class="op-elapsed" data-op-started="${esc(op.startedAt || "")}">${esc(durationSince(op.startedAt))}</span>`;
}

function tickOperations() {
  document.querySelectorAll("[data-op-started]").forEach((node) => {
    const started = node.getAttribute("data-op-started");
    if (started) node.textContent = durationSince(started);
  });
}

function renderPage() {
  if (state.unauthorized) {
    renderLogin(state.authError);
    return;
  }
  el("app").hidden = false;
  el("login").hidden = true;

  const route = currentRoute();
  let title = "Overview";
  let sub = "";
  let html = "";

  try {
    switch (route.name) {
      case "module": {
        const m = state.modules.find((x) => x.id === route.id);
        title = m ? m.name : "Module";
        sub = m ? m.description : "Unknown module";
        html = m ? moduleView(m) : section("Module", `<p class="empty">Module not found.</p>`);
        break;
      }
      case "hosts":
        title = "Hosts";
        sub = fleetSummary();
        html = viewHosts();
        break;
      case "secrets":
        title = "Secrets";
        sub = "SSH keys, login material, and module secrets";
        html = viewSecrets();
        break;
      case "settings":
        title = "Settings";
        sub = "Appearance, modules, audit, and this controller";
        html = viewSettings();
        break;
      default:
        title = "Overview";
        sub = fleetSummary();
        html = viewOverview();
    }
  } catch (err) {
    console.error("render failed", err);
    title = "Render error";
    sub = "";
    html = section("Render error", `<div class="warnbox">${esc(err && err.message ? err.message : String(err))}</div><p class="muted small">The API returned data this view did not expect. Refresh to retry.</p>`);
  }

  el("page-eyebrow").textContent = EYEBROW[route.name] || "";
  el("page-title").textContent = title;
  el("page-sub").textContent = sub;

  const moduleUi = route.name === "module" ? MODULE_UI[route.id] : null;
  const autoAction = moduleUi && moduleUi.autoAction
    ? ` data-module="${esc(route.id)}" data-module-action="${esc(moduleUi.autoAction)}"`
    : "";
  const refresh = `<button class="btn ghost icon-btn" data-action="refresh"${autoAction} title="Refresh" aria-label="Refresh">${icon("refresh", 16)}</button>`;
  const pageActions = route.name === "hosts"
    ? `<button class="btn primary" type="button" data-action="host-new">Add host</button>`
    : route.name === "overview"
      ? `<a class="btn primary" href="#/hosts">Add host</a>`
      : "";
  const moduleActions = route.name === "module" ? modulePageActions(route.id) : "";
  const headRight = el("head-right");
  headRight.innerHTML = `<span id="op-status" class="op-status" role="status" aria-live="polite" hidden></span>` + refresh + moduleActions + pageActions;
  applyMaintenanceGate(headRight);

  // Module side panels scroll internally; keep that position across re-renders
  // so editing a section near the bottom does not jump back to the top.
  const viewNode = el("view");
  const prevSide = viewNode.querySelector(".split-aside > .card");
  const routeKey = route.name + (route.id ? `/${route.id}` : "");
  const prevTitle = prevSide ? (prevSide.querySelector(".panel-title")?.textContent || "") : "";
  const sideScroll = prevSide ? prevSide.scrollTop : 0;
  const routeChanged = routeKey !== lastRouteKey;
  const tabChanged = route.name === "settings" && state.settingsTab !== lastSettingsTab;

  // Animate the whole page when the route or settings tab changes; otherwise
  // animate the detail panel only when its subject changed (e.g. picking a
  // host). Plain data refreshes leave both alone. Start the view animation
  // before swapping the markup so its first frame is the hidden one.
  const animateView = routeChanged || tabChanged;
  if (animateView) restartAnimation(viewNode, "view-enter");

  viewNode.innerHTML = html;
  paintDynamic(viewNode);
  applyMaintenanceGate(viewNode);
  const nextSide = viewNode.querySelector(".split-aside > .card");
  const nextTitle = nextSide ? (nextSide.querySelector(".panel-title")?.textContent || "") : "";
  if (nextSide && sideScroll && !routeChanged && nextTitle === prevTitle) {
    nextSide.scrollTop = sideScroll;
  }
  if (!animateView && nextSide && nextTitle !== prevTitle) {
    restartAnimation(nextSide, "panel-enter");
  }
  lastRouteKey = routeKey;
  lastSettingsTab = state.settingsTab;
  el("version").textContent = state.health.version ? `v${state.health.version}` : "";
  renderNav();
  renderMaintenanceBanner();
  renderOperations();

  if (route.name === "module") {
    const ui = MODULE_UI[route.id];
    const ms = modState(route.id);
    if (ui && ui.autoAction && !ms.autoRan && moduleLoader) {
      ms.autoRan = true;
      moduleLoader(route.id);
    }
  }
}

function renderLogin(message) {
  closeModal();
  el("app").hidden = true;
  const box = el("login");
  box.hidden = false;
  box.innerHTML = `
    <div class="login-card">
      <div class="login-brand"><span class="brand-mark" aria-hidden="true"></span> Metronome</div>
      <p class="muted">One tempo for the whole fleet.</p>
      <p class="muted">Connect to this controller with your API token.</p>
      ${message ? `<div class="login-error">${esc(message)}</div>` : ""}
      <form id="login-form">
        <label>API token<input id="login-token" type="password" autocomplete="off" placeholder="METRONOME_TOKEN"></label>
        <button class="btn primary" type="submit">Connect</button>
      </form>
      <p class="hint">Set by <span class="mono">METRONOME_TOKEN</span> on the server.</p>
    </div>`;
  const input = el("login-token");
  if (input) input.focus();
}

export { currentRoute, renderPage, renderOperations, tickOperations };
