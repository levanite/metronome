import { isEnabled, modState, modUi, state } from "./state.js";
import { icon, mark, timeAgo } from "./util.js";
import { viewModuleGeneric, probeTable } from "./views/module.js";
import { viewWireGuard } from "./modules/wireguard.js";
import { viewDisks } from "./modules/disks.js";
import { viewKernel } from "./modules/kernel.js";
import { viewStacks, deploymentActivityKey, imagesActivityKey } from "./modules/stacks.js";
import { viewBorg } from "./modules/borg.js";

// Each module owns its rail glyph: a product mark where one exists, an inline
// stroke glyph otherwise, so the sidebar never repeats a generic cube.

const CATEGORY_ORDER = ["storage", "network", "containers", "system", "monitoring"];
const CATEGORY_LABELS = {
  storage: "Storage",
  network: "Network",
  containers: "Containers",
  system: "System",
  monitoring: "Monitoring",
};

function moduleCategory(mod) {
  const key = String((mod && mod.category) || "").trim().toLowerCase();
  return key || "other";
}

function categoryLabel(category) {
  const key = String(category || "").trim().toLowerCase();
  if (!key) return "Other";
  return CATEGORY_LABELS[key] || key.charAt(0).toUpperCase() + key.slice(1);
}

function categoryRank(category) {
  const index = CATEGORY_ORDER.indexOf(String(category || "").trim().toLowerCase());
  return index === -1 ? CATEGORY_ORDER.length : index;
}

// withHost replaces one host in a discovery snapshot, preserving the rest.
function withHost(prev, host) {
  if (!prev || !Array.isArray(prev.hosts) || !host) return prev;
  return { ...prev, hosts: prev.hosts.map((h) => (h.hostId === host.hostId ? host : h)) };
}

// withProject applies a deploy/down outcome to the cached discovery snapshot so
// the row and drift state update before the next full scan completes.
function withProject(prev, hostId, project, present) {
  if (!prev || !Array.isArray(prev.hosts) || !project) return prev;
  return {
    ...prev,
    hosts: prev.hosts.map((h) => {
      if (h.hostId !== hostId) return h;
      const projects = Array.isArray(h.projects) ? h.projects.filter((p) => p && p.name !== project) : [];
      if (present) projects.push({ name: project, status: "running" });
      const next = { ...h, projects };
      if (present) {
        next.ok = true;
        next.error = "";
      }
      return next;
    }),
  };
}

// Extra page-header content for a module. The standard Refresh button already
// re-runs discovery, so this only carries the last scan time and any
// module-specific action that is not a refresh.
function pageInfo(moduleId, extra = "") {
  const ms = modState(moduleId);
  const updated = ms.updatedAt ? `<span class="muted small">updated ${timeAgo(ms.updatedAt)}</span>` : "";
  return `${updated}${extra}`;
}

const MODULE_UI = {
  wireguard: {
    glyph: () => mark("wireguard"),
    autoAction: "discover",
    view: viewWireGuard,
    pageActions: () => pageInfo("wireguard", `<button class="btn" type="button" data-action="wg-adopt-open">Add existing network</button>`),
    onStart: (actionId) => {
      if (actionId === "discover") {
        modUi("wireguard").selected = null;
        modUi("wireguard").editingHooks = false;
        modUi("wireguard").hookDraft = null;
        modUi("wireguard").provision = null;
      }
    },
    onResult(prev, result, actionId) {
      if (actionId === "save-hooks" && result && result.host && prev && Array.isArray(prev.hosts)) {
        modUi("wireguard").editingHooks = false;
        modUi("wireguard").hookDraft = null;
        return withHost(prev, result.host);
      }
      return result;
    },
  },
  disks: { glyph: () => icon("disk"), autoAction: "discover", view: viewDisks, pageActions: () => pageInfo("disks") },
  kernel: {
    glyph: () => icon("sliders"),
    autoAction: "discover",
    view: viewKernel,
    pageActions: () => pageInfo("kernel"),
    onResult(prev, result, actionId) {
      if ((actionId === "apply" || actionId === "adopt") && result && result.host && prev && Array.isArray(prev.hosts)) {
        return withHost(prev, result.host);
      }
      if (actionId === "apply-group" || actionId === "adopt-group") {
        // Keep the discovery snapshot; record the per-host outcome for the UI.
        modUi("kernel").groupResult = result;
        return prev;
      }
      return result;
    },
  },
  stacks: {
    autoAction: "discover",
    view: viewStacks,
    pageActions: () => pageInfo("stacks"),
    operationItemKey(op) {
      const target = op && op.target && typeof op.target === "object" ? op.target : {};
      if ((op.actionId === "deploy" || op.actionId === "down") && target.deploymentId) {
        return deploymentActivityKey(target.deploymentId);
      }
      if (op.actionId === "pull-image" && target.hostId) {
        return imagesActivityKey(target.hostId);
      }
      return "";
    },
    onStart: (actionId) => {
      if (actionId === "deploy" || actionId === "down") {
        modUi("stacks").runResult = null;
        modUi("stacks").running = actionId;
      }
    },
    onFinish: () => {
      modUi("stacks").running = null;
    },
    onResult(prev, result, actionId) {
      if (actionId === "deploy" || actionId === "down") {
        // Keep the discovery snapshot and record the run for the selected stack.
        modUi("stacks").runResult = { ...(result && typeof result === "object" ? result : {}), action: actionId };
        const project = result && typeof result === "object" ? result.project || result.deployment : "";
        const deployments = state.containers && state.containers.deployments;
        if (project && Array.isArray(deployments)) {
          const dep = deployments.find((d) => d && d.id === project);
          if (dep) dep.stopped = actionId === "down";
        }
        let next = prev;
        if (project && Array.isArray(result.hosts)) {
          for (const host of result.hosts) {
            if (host && host.ok) next = withProject(next, host.hostId, project, actionId === "deploy");
          }
        }
        return next;
      }
      if (actionId === "discover") return result;
      return prev;
    },
  },
  probe: { glyph: () => icon("activity"), view: () => probeTable(), refresh: "hosts" },
  borg: {
    glyph: () => icon("archive"),
    autoAction: "discover",
    view: viewBorg,
    pageActions: () => pageInfo("borg"),
    onStart: (actionId) => {
      if (actionId === "run-backup") modUi("borg").runResult = null;
    },
    onResult(prev, result, actionId) {
      if (actionId === "discover") return result;
      if (actionId === "run-backup") modUi("borg").runResult = result;
      return prev;
    },
  },
};

function moduleView(mod) {
  const ui = MODULE_UI[mod.id];
  return ui && ui.view ? ui.view(mod) : viewModuleGeneric(mod);
}

function modulePageActions(id) {
  const ui = MODULE_UI[id];
  return ui && ui.pageActions ? ui.pageActions() : "";
}

function moduleGlyph(id) {
  const ui = MODULE_UI[id];
  return ui && ui.glyph ? ui.glyph() : icon("module");
}

// Modules can contribute a secrets panel to the Secrets page without the page
// knowing anything about their data.
function moduleSecretPanels() {
  return state.modules
    .filter((m) => isEnabled(m.id) && MODULE_UI[m.id] && MODULE_UI[m.id].secretsView)
    .map((m) => MODULE_UI[m.id].secretsView(m))
    .join("");
}

export { MODULE_UI, moduleView, moduleGlyph, modulePageActions, moduleSecretPanels, moduleCategory, categoryLabel, categoryRank };
