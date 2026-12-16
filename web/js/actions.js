import { api, getToken } from "./api.js";
import { state, modState } from "./state.js";
import { MODULE_UI } from "./registry.js";
import { toast } from "./dom.js";
import { asArray } from "./util.js";
import { renderPage, renderOperations } from "./render.js";

const watchers = new Map();

async function loadAll() {
  try {
    const [health, caps, hosts, keys, modules, audit, cfg, cfgFiles, maint, stacks, ops] = await Promise.all([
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
      api("/api/operations?running=1"),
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
    applyOperations(ops);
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
  attachRunningOperations();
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

// Operations are owned by the server. Reattaching keeps their real status
// visible after a page reload instead of treating the run as cancelled.
function applyOperations(doc) {
  state.operations = asArray(doc && doc.operations)
    .filter((op) => op && typeof op.id === "string" && op.status === "running");
}

function attachRunningOperations() {
  for (const op of state.operations) {
    modState(op.moduleId).loading = true;
    watchOperation(op);
  }
}

function runningOperation(moduleId) {
  return state.operations.find((op) => op.moduleId === moduleId && op.status === "running") || null;
}

function upsertOperation(op) {
  const list = state.operations.filter((o) => o.id !== op.id);
  if (op.status === "running") list.push(op);
  state.operations = list;
}

function applyOperationProgress(op) {
  // Keep the latest snapshot for item/header progress without re-rendering the page.
  modState(op.moduleId).loading = true;
  upsertOperation(op);
  renderOperations();
}

async function refreshOperations() {
  try {
    const doc = await api("/api/operations?running=1");
    applyOperations(doc);
    attachRunningOperations();
    renderOperations();
  } catch {
    // Keep the last known status; a later poll retries.
  }
}

function getOperation(id) {
  return api(`/api/operations/${encodeURIComponent(id)}`)
    .then((res) => (res && res.operation ? res.operation : null));
}

function watchOperation(op) {
  if (!watchers.has(op.id)) watchers.set(op.id, followOperation(op));
  return watchers.get(op.id);
}

async function followOperation(op) {
  let delay = 400;
  let misses = 0;
  try {
    let current = op;
    while (current && current.status === "running") {
      applyOperationProgress(current);
      await new Promise((resolve) => setTimeout(resolve, delay));
      delay = Math.min(1500, Math.round(delay * 1.5));
      try {
        current = await getOperation(current.id);
        misses = 0;
      } catch (err) {
        if (err.code === "unauthorized") throw err;
        if (err.status === 404) {
          current = null;
          break;
        }
        // The run lives on the server; a transient poll failure is not a
        // reason to hide it. Retry briefly, then report the lost contact.
        misses += 1;
        if (misses >= 8) throw err;
      }
    }
    if (!current) {
      const ms = modState(op.moduleId);
      ms.loading = false;
      upsertOperation({ id: op.id, status: "done" });
      renderOperations();
      renderPage();
      return null;
    }
    upsertOperation(current);
    await finishOperation(current);
    return current;
  } catch (err) {
    const ms = modState(op.moduleId);
    ms.loading = false;
    if (err.code === "unauthorized") {
      await handleError(err);
      return null;
    }
    ms.error = err.message;
    renderPage();
    return null;
  } finally {
    watchers.delete(op.id);
  }
}

async function finishOperation(op) {
  const ms = modState(op.moduleId);
  const ui = MODULE_UI[op.moduleId];
  ms.loading = false;
  if (op.status === "error") {
    ms.error = op.error || "Action failed";
  } else {
    ms.error = null;
    ms.data = ui && ui.onResult ? ui.onResult(ms.data, op.result, op.actionId) : op.result;
    ms.polls = 0;
    if (ui && ui.autoAction === op.actionId) ms.updatedAt = op.finishedAt || new Date().toISOString();
    if (ui && ui.refresh === "hosts") await loadAll();
    else {
      // Mutating actions can write module config (e.g. kernel apply, WG hooks),
      // so keep the definitive config view in sync without a reload.
      const mod = state.modules.find((m) => m.id === op.moduleId);
      const action = mod && (mod.actions || []).find((a) => a.id === op.actionId);
      if (!action || !action.readOnly) await loadConfig();
    }
    if (ui && ui.autoAction && op.actionId !== ui.autoAction) {
      // Mutating actions invalidate the cached snapshot; the server refreshes it
      // in the background, so re-read shortly after to pick up the new state.
      setTimeout(() => loadModuleSnapshot(op.moduleId), 1200);
    }
  }
  if (ui && ui.onFinish) ui.onFinish(op.actionId);
  renderOperations();
  renderPage();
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
    const res = await api(`/api/modules/${moduleId}/actions/${actionId}?async=1`, { method: "POST", body: input });
    const op = res && res.operation;
    if (!op || typeof op.id !== "string") throw new Error("server did not start an operation");
    upsertOperation(op);
    renderOperations();
    const finished = await watchOperation(op);
    if (!finished || finished.status === "error") return null;
    return { result: finished.result };
  } catch (err) {
    if (err.code === "unauthorized") {
      await handleError(err);
      return null;
    }
    ms.error = err.message;
    ms.loading = false;
    if (ui && ui.onFinish) ui.onFinish(actionId);
    renderPage();
    return null;
  }
}

export { loadAll, handleError, runModuleAction, loadModuleSnapshot, applyConfigFiles, refreshOperations };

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
      ms.loading = Boolean(runningOperation(moduleId));
      ms.polls = 0;
    } else {
      ms.loading = !!snap.running || Boolean(runningOperation(moduleId)) || (ms.polls || 0) < 15;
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
