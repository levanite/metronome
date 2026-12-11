const state = {
  hosts: [],
  keys: [],
  modules: [],
  stacks: [],
  stackVars: [],
  stackSettings: { remoteDir: "", hostDirs: {} },
  configDoc: null,
  configFiles: [],
  configFile: null,
  configRevision: 0,
  maintenance: false,
  audit: [],
  caps: {},
  health: { version: "" },
  unauthorized: false,
  authError: null,
  settingsTab: "modules",
  secHostId: null,
  renameKeyId: null,
  moduleData: Object.create(null),
  moduleUi: Object.assign(Object.create(null), {
    wireguard: { selected: null, topology: localStorage.getItem("homelab.wgTopology") || "auto" },
    disks: { selected: null },
    kernel: { selected: null, selectedGroup: null },
    stacks: { selected: null, selectedEnv: null, envMenu: false, editing: null, formError: null, envContent: "", envError: null, envLoading: false, runResult: null, varEditing: null, varError: null, varTargets: [], varStacks: [] },
  }),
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
  if (!Object.prototype.hasOwnProperty.call(state.moduleData, id)) {
    state.moduleData[id] = { data: null, loading: false, error: null, autoRan: false, updatedAt: null, polls: 0 };
  }
  return state.moduleData[id];
}

function modUi(id) {
  if (!Object.prototype.hasOwnProperty.call(state.moduleUi, id)) state.moduleUi[id] = Object.create(null);
  return state.moduleUi[id];
}

export { state, isEnabled, toggleModule, modState, modUi };
