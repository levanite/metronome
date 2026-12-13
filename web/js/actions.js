import { api, getToken } from "./api.js";
import { state, modState } from "./state.js";
import { MODULE_UI } from "./registry.js";
import { toast } from "./dom.js";
import { asArray } from "./util.js";
import { renderPage } from "./render.js";

async function loadAll() {
  try {
    const [health, caps, hosts, keys, modules, audit, cfg, cfgFiles, maint, stacks] = await Promise.all([
      api("/api/health"),
      api("/api/capabilities"),
      api("/api/hosts"),
      api("/api/keys"),
      api("/api/modules"),
      api("/api/audit?limit=100"),
      api("/api/config"),
      api("/api/config/files"),
      api("/api/maintenance"),
      api("/api/stacks"),
    ]);
	    state.health = health && typeof health === "object" ? health : { version: "" };
	    state.caps = caps && typeof caps.tools === "object" && caps.tools ? caps.tools : {};
	    state.hosts = asArray(hosts.hosts).filter((h) => typeof h === "object");
	    state.keys = asArray(keys.keys).filter((k) => typeof k === "object");
	    state.modules = asArray(modules.modules).filter((m) => m && typeof m.id === "string" && typeof m.name === "string");
	    state.audit = asArray(audit.entries).filter((e) => e && typeof e === "object");
	    state.configDoc = cfg && typeof cfg === "object" ? cfg : null;
	    applyConfigFiles(cfgFiles);
	    applyStacks(stacks);
	    state.maintenance = Boolean(maint && maint.active);
    state.unauthorized = false;
  } catch (err) {
    if (err.code === "unauthorized") {
      state.unauthorized = true;
      state.authError = getToken() ? "Token rejected. Check METRONOME_TOKEN on the server." : null;
      try { state.health = await api("/api/health"); } catch { /* ignore */ }
    } else {
      toast(err.message, "error");
    }
  }
  renderPage();
}

function applyConfigFiles(doc) {
  state.configRevision = doc && typeof doc.revision === "number" ? doc.revision : 0;
  state.configFiles = asArray(doc && doc.files)
    .filter((f) => f && typeof f.path === "string" && typeof f.content === "string")
    .map((f) => ({ path: f.path, content: f.content }));
  if (!state.configFiles.some((f) => f.path === state.configFile)) {
    state.configFile = state.configFiles.length ? state.configFiles[0].path : null;
  }
}

function applyStacks(doc) {
  state.containers = {
    templates: asArray(doc && doc.templates).filter((t) => t && typeof t.id === "string"),
    envFiles: asArray(doc && doc.envFiles).filter((e) => e && typeof e.name === "string"),
    deployments: asArray(doc && doc.deployments).filter((d) => d && typeof d.id === "string"),
  };
}

async function loadConfig() {
  try {
    const [doc, files] = await Promise.all([api("/api/config"), api("/api/config/files")]);
    state.configDoc = doc && typeof doc === "object" ? doc : null;
    applyConfigFiles(files);
  } catch (err) {
    await handleError(err);
  }
}

async function handleError(err) {
  if (err.code === "unauthorized") {
    state.unauthorized = true;
    state.authError = getToken() ? "Token rejected. Check METRONOME_TOKEN on the server." : null;
    renderPage();
  } else {
    toast(err.message, "error");
  }
}

async function runModuleAction(moduleId, actionId, input = {}, opts = {}) {
  if (state.maintenance) {
    toast("Maintenance mode is active; module actions are paused", "error");
    return;
  }
  const ui = MODULE_UI[moduleId];
  if (ui && ui.onStart) ui.onStart(actionId);
  const ms = modState(moduleId);
  ms.loading = true;
  ms.error = null;
  // Forms that submit in place pass startRender:false so their fields are not
  // rebuilt from stale state while the request is in flight.
  	if (opts.startRender !== false) renderPage();
  try {
    const res = await api(`/api/modules/${moduleId}/actions/${actionId}`, { method: "POST", body: input });
    ms.data = ui && ui.onResult ? ui.onResult(ms.data, res.result, actionId) : res.result;
    ms.polls = 0;
    if (ui && ui.autoAction === actionId) ms.updatedAt = new Date().toISOString();
    if (ui && ui.refresh === "hosts") await loadAll();
    else {
      // Mutating actions can write module config (e.g. kernel apply, WG hooks),
      // so keep the definitive config view in sync without a reload.
      const mod = state.modules.find((m) => m.id === moduleId);
      const action = mod && (mod.actions || []).find((a) => a.id === actionId);
      if (!action || !action.readOnly) await loadConfig();
    }
    if (ui && ui.autoAction && actionId !== ui.autoAction) {
      // Mutating actions invalidate the cached snapshot; the server refreshes it
      // in the background, so re-read shortly after to pick up the new state.
      setTimeout(() => loadModuleSnapshot(moduleId), 1200);
    }
    return res;
  } catch (err) {
    if (err.code === "unauthorized") {
      await handleError(err);
      return null;
    }
    ms.error = err.message;
    return null;
  } finally {
    ms.loading = false;
    if (ui && ui.onFinish) ui.onFinish(actionId);
    renderPage();
  }
}

export { loadAll, handleError, runModuleAction, loadModuleSnapshot, applyConfigFiles };

// Load the collector's cached snapshot for a module. If the cache is still
// empty (server just started), poll briefly until the first collection lands.
async function loadModuleSnapshot(moduleId) {
  const ms = modState(moduleId);
  try {
    const snap = await api(`/api/modules/${moduleId}/state`);
	    const hasData = snap.data !== null && snap.data !== undefined && typeof snap.data === "object";
	    if (hasData) {
	      ms.data = snap.data;
	      ms.error = typeof snap.error === "string" ? snap.error : null;
      ms.loading = false;
      ms.polls = 0;
    } else {
      ms.loading = !!snap.running || (ms.polls || 0) < 15;
      if (snap.error) ms.error = snap.error;
    }
    if (snap.updatedAt) ms.updatedAt = snap.updatedAt;
    renderPage();
    if (!hasData && (snap.running || (ms.polls || 0) < 15)) {
      ms.polls = (ms.polls || 0) + 1;
      setTimeout(() => loadModuleSnapshot(moduleId), 2000);
    }
  } catch (err) {
    if (err.code === "unauthorized") {
      await handleError(err);
      return;
    }
    ms.error = err.message;
    ms.loading = false;
    renderPage();
  }
}
