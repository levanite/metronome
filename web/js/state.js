const state = {
  hosts: [],
  keys: [],
  modules: [],
  stacks: [],
  containers: { templates: [], envFiles: [], deployments: [] },
  configDoc: null,
  configFiles: [],
  configFile: null,
  configRevision: 0,
  maintenance: false,
  audit: [],
  operations: [],
  caps: {},
  health: { version: "" },
  unauthorized: false,
  authError: null,
  settingsTab: "modules",
  secHostId: null,
  renameKeyId: null,
  moduleData: Object.create(null),
  collapsedGroups: loadCollapsedGroups(),
  moduleUi: Object.assign(Object.create(null), {
    wireguard: { selected: null, topology: localStorage.getItem("metronome.wgTopology") || "auto" },
    disks: { selected: null },
    kernel: { selected: null, selectedGroup: null },
    stacks: { tab: "overview", runResult: null },
    borg: { selected: null, runResult: null },
  }),
  disabled: loadDisabled(),
};

function loadDisabled() {
  try {
    return new Set(JSON.parse(localStorage.getItem("metronome.disabledModules") || "[]"));
  } catch {
    return new Set();
  }
}

function loadCollapsedGroups() {
  try {
    return new Set(JSON.parse(localStorage.getItem("metronome.collapsedGroups") || "[]"));
  } catch {
    return new Set();
  }
}

function isGroupCollapsed(id) {
  return state.collapsedGroups.has(id);
}

function setGroupCollapsed(id, collapsed) {
  if (!id || isGroupCollapsed(id) === collapsed) return;
  if (collapsed) state.collapsedGroups.add(id);
  else state.collapsedGroups.delete(id);
  localStorage.setItem("metronome.collapsedGroups", JSON.stringify([...state.collapsedGroups]));
}

function isEnabled(id) {
  return !state.disabled.has(id);
}

function toggleModule(id) {
  if (state.disabled.has(id)) state.disabled.delete(id);
  else state.disabled.add(id);
  localStorage.setItem("metronome.disabledModules", JSON.stringify([...state.disabled]));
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

export { state, isEnabled, toggleModule, modState, modUi, isGroupCollapsed, setGroupCollapsed };
