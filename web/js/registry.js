import { modUi } from "./state.js";
import { viewModuleGeneric, probeTable } from "./views/module.js";
import { viewWireGuard } from "./modules/wireguard.js";
import { viewDisks } from "./modules/disks.js";
import { viewKernel } from "./modules/kernel.js";

const MODULE_UI = {
  wireguard: {
    autoAction: "discover",
    view: viewWireGuard,
    onStart: (actionId) => {
      if (actionId === "discover") {
        modUi("wireguard").selected = null;
        modUi("wireguard").editingHooks = false;
      }
    },
    onResult(prev, result, actionId) {
      if (actionId === "save-hooks" && result && result.host && prev && Array.isArray(prev.hosts)) {
        modUi("wireguard").editingHooks = false;
        return { ...prev, hosts: prev.hosts.map((h) => (h.hostId === result.host.hostId ? result.host : h)) };
      }
      return result;
    },
  },
  disks: { autoAction: "discover", view: viewDisks },
  kernel: {
    autoAction: "discover",
    view: viewKernel,
    onResult(prev, result, actionId) {
      if (actionId === "apply" && result && result.host && prev && Array.isArray(prev.hosts)) {
        return { ...prev, hosts: prev.hosts.map((h) => (h.hostId === result.host.hostId ? result.host : h)) };
      }
      if (actionId === "apply-group") {
        // Keep the discovery snapshot; record the per-host outcome for the UI.
        modUi("kernel").groupResult = result;
        return prev;
      }
      return result;
    },
  },
  probe: { view: (mod) => viewModuleGeneric(mod) + probeTable(), refresh: "hosts" },
};

function moduleView(mod) {
  const ui = MODULE_UI[mod.id];
  return ui && ui.view ? ui.view(mod) : viewModuleGeneric(mod);
}

export { MODULE_UI, moduleView };
