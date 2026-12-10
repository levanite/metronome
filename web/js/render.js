import { state, isEnabled, modState } from "./state.js";
import { esc, icon } from "./util.js";
import { el } from "./dom.js";
import { section } from "./layout.js";
import { viewOverview } from "./views/overview.js";
import { viewHosts } from "./views/hosts.js";
import { viewSecrets } from "./views/secrets.js";
import { viewSettings } from "./views/settings.js";
import { MODULE_UI, moduleView } from "./registry.js";

let moduleLoader = null;
export function setModuleLoader(fn) { moduleLoader = fn; }

function currentRoute() {
  const hash = location.hash.replace(/^#\/?/, "");
  const parts = hash.split("/").filter(Boolean);
  if (parts[0] === "module" && parts[1]) return { name: "module", id: decodeURIComponent(parts[1]) };
  if (["overview", "hosts", "secrets", "settings"].includes(parts[0])) return { name: parts[0] };
  return { name: "overview" };
}

function navItem({ route, iconName, label, active, dot }) {
  return `<a class="nav-item ${active ? "active" : ""}" href="#/${route}">
    ${icon(iconName)}
    <span class="label">${esc(label)}</span>
    ${dot ? `<span class="dot ${esc(dot)}"></span>` : ""}
  </a>`;
}

function renderNav() {
  const route = currentRoute();
  el("nav-main").innerHTML = navItem({
    route: "overview", iconName: "overview", label: "Overview", active: route.name === "overview",
  });

  const enabled = state.modules.filter((m) => isEnabled(m.id));
  el("nav-modules").innerHTML = enabled.length
    ? enabled.map((m) => navItem({
        route: `module/${encodeURIComponent(m.id)}`,
        iconName: "module",
        label: m.name,
        active: route.name === "module" && route.id === m.id,
        dot: m.available ? "up" : "unknown",
      })).join("")
    : `<div class="nav-empty">No modules enabled</div>`;

  el("nav-config").innerHTML =
    navItem({ route: "hosts", iconName: "hosts", label: "Hosts", active: route.name === "hosts" }) +
    navItem({ route: "secrets", iconName: "secrets", label: "Secrets", active: route.name === "secrets" });

  el("nav-footer").innerHTML = navItem({
    route: "settings", iconName: "settings", label: "Settings", active: route.name === "settings",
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
      sub = "Machines this controller manages";
      html = viewHosts();
      break;
    case "secrets":
      title = "Secrets";
      sub = "SSH keys and login material";
      html = viewSecrets();
      break;
    case "settings":
      title = "Settings";
      sub = "Modules, audit, and this controller";
      html = viewSettings();
      break;
    default:
      title = "Overview";
      sub = "Homelab at a glance";
      html = viewOverview();
  }

  el("page-title").textContent = title;
  el("page-sub").textContent = sub;
  el("head-right").innerHTML = `<button class="btn ghost" data-action="refresh">${icon("refresh")} Refresh</button>`;
  el("view").innerHTML = html;
  el("version").textContent = state.health.version ? `v${state.health.version}` : "";
  renderNav();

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
  el("app").hidden = true;
  const box = el("login");
  box.hidden = false;
  box.innerHTML = `
    <div class="login-card">
      <div class="login-brand"><span class="brand-mark">&#9672;</span> homelab</div>
      <p class="muted">Connect to this controller with your API token.</p>
      ${message ? `<div class="login-error">${esc(message)}</div>` : ""}
      <form id="login-form">
        <label>API token<input id="login-token" type="password" autocomplete="off" placeholder="HOMELAB_TOKEN"></label>
        <button class="btn primary" type="submit">Connect</button>
      </form>
      <p class="hint">Set by <span class="mono">HOMELAB_TOKEN</span> on the server.</p>
    </div>`;
  const input = el("login-token");
  if (input) input.focus();
}

export { currentRoute, renderPage };
