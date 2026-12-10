const state = {
  hosts: [],
  keys: [],
  modules: [],
  configDoc: null,
  maintenance: false,
  audit: [],
  caps: {},
  health: { version: "" },
  unauthorized: false,
  authError: null,
  settingsTab: "modules",
  secHostId: null,
  renameKeyId: null,
  moduleData: {},
  moduleUi: {
    wireguard: { selected: null, topology: localStorage.getItem("homelab.wgTopology") || "auto" },
    disks: { selected: null },
    kernel: { selected: null, selectedGroup: null },
  },
  disabled: loadDisabled(),
};

function loadDisabled() {
  try {
    return new Set(JSON.parse(localStorage.getItem("homelab.disabledModules") || "[]"));
  } catch {
    return new Set();
  }
}

function isEnabled(id) {
  return !state.disabled.has(id);
}

function toggleModule(id) {
  if (state.disabled.has(id)) state.disabled.delete(id);
  else state.disabled.add(id);
  localStorage.setItem("homelab.disabledModules", JSON.stringify([...state.disabled]));
}

function modState(id) {
  if (!state.moduleData[id]) state.moduleData[id] = { data: null, loading: false, error: null, autoRan: false, updatedAt: null, polls: 0 };
  return state.moduleData[id];
}

function modUi(id) {
  if (!state.moduleUi[id]) state.moduleUi[id] = {};
  return state.moduleUi[id];
}

export { state, isEnabled, toggleModule, modState, modUi };
