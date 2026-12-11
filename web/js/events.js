import { state, toggleModule, modUi } from "./state.js";
import { el, toast } from "./dom.js";
import { copyText, esc, short } from "./util.js";
import { api, apiBlob, apiForm } from "./api.js";
import { loadAll, handleError, runModuleAction, applyConfigFiles } from "./actions.js";
import { renderPage } from "./render.js";
import { setBase, setMode } from "./theme.js";
import { confirmModal } from "./modal.js";
import { kernelEntryValues } from "./modules/kernel.js";
import { openVarTargetsModal } from "./modules/stacks.js";

const splitLines = (value) => String(value || "").split("\n").map((s) => s.trim()).filter(Boolean);

function parseStackTarget(value) {
  const text = String(value || "");
  const at = text.indexOf(":");
  if (at < 0) return null;
  const type = text.slice(0, at);
  const rest = text.slice(at + 1);
  if (!rest) return null;
  return type === "group" ? { type, name: rest } : type === "host" ? { type, id: rest } : null;
}

function stackTargets(form) {
  return Array.from(form.querySelectorAll('input[name="targets"]:checked'))
    .map((node) => parseStackTarget(node.value))
    .filter(Boolean);
}

async function loadStackEnv(stackId, name) {
  const ui = modUi("stacks");
  const editing = `env:${stackId}:${name}`;
  try {
    const res = await api(`/api/stacks/${encodeURIComponent(stackId)}/envs/${encodeURIComponent(name)}`);
    if (ui.editing !== editing) return;
    ui.envContent = typeof res.content === "string" ? res.content : "";
    ui.envLoading = false;
    renderPage();
  } catch (err) {
    if (ui.editing !== editing) return;
    ui.envLoading = false;
    if (err.code === "unauthorized") {
      await handleError(err);
      return;
    }
    ui.envError = err.message;
    renderPage();
  }
}

async function checkProvisionTarget(hostId) {
  const p = modUi("wireguard").provision;
  if (!p) return;
  const token = (p.checkToken || 0) + 1;
  p.checkToken = token;
  p.hostId = hostId;
  p.target = null;
  p.error = null;
  p.loading = Boolean(hostId);
  p.interface = "";
  p.address = "";
  p.listenPort = "51820";
  p.linkTo = [];
  p.postUp = "";
  p.postDown = "";
  p.submitting = false;
  renderPage();
  if (!hostId) return;
  try {
    const res = await api("/api/modules/wireguard/actions/provision-target", { method: "POST", body: { hostId } });
    if (modUi("wireguard").provision !== p || p.checkToken !== token) return;
    const target = res.result || {};
    p.target = target;
    p.interface = target.suggestedInterface || "wg0";
    p.address = target.suggestedAddress || "";
    p.listenPort = String(target.suggestedPort || 51820);
    p.loading = false;
    renderPage();
  } catch (err) {
    if (modUi("wireguard").provision !== p || p.checkToken !== token) return;
    p.loading = false;
    if (err.code === "unauthorized") {
      await handleError(err);
      return;
    }
    p.error = err.message;
    renderPage();
  }
}

document.addEventListener("click", async (event) => {
  const nodeEl = event.target.closest("[data-node]");
  if (nodeEl) {
    modUi("wireguard").selected = nodeEl.getAttribute("data-node");
    modUi("wireguard").editingHooks = false;
    modUi("wireguard").hookDraft = null;
    renderPage();
    return;
  }
  const diskHostEl = event.target.closest("[data-disk-host]");
  if (diskHostEl) {
    modUi("disks").selected = diskHostEl.getAttribute("data-disk-host");
    renderPage();
    return;
  }
  const kernelHostEl = event.target.closest("[data-kernel-host]");
  if (kernelHostEl) {
    modUi("kernel").selected = kernelHostEl.getAttribute("data-kernel-host");
    modUi("kernel").selectedGroup = null;
    renderPage();
    return;
  }
    const kernelGroupEl = event.target.closest("[data-kernel-group]");
    if (kernelGroupEl) {
      modUi("kernel").selectedGroup = kernelGroupEl.getAttribute("data-kernel-group");
      modUi("kernel").selected = null;
      renderPage();
      return;
    }
    const stackEl = event.target.closest("[data-stack]");
    if (stackEl) {
      const ui = modUi("stacks");
      ui.selected = stackEl.getAttribute("data-stack");
      ui.selectedEnv = null;
      ui.envMenu = false;
      ui.editing = null;
      ui.formError = null;
      ui.envError = null;
      renderPage();
      return;
    }
    const stackEnvEl = event.target.closest("[data-stack-env]");
    if (stackEnvEl) {
      const ui = modUi("stacks");
      if (!ui.selected) return;
      const name = stackEnvEl.getAttribute("data-stack-env");
      ui.selectedEnv = name;
      ui.envMenu = true;
      ui.editing = `env:${ui.selected}:${name}`;
      ui.formError = null;
      ui.envError = null;
      ui.envContent = "";
      ui.envLoading = true;
      renderPage();
      await loadStackEnv(ui.selected, name);
      return;
    }
  const button = event.target.closest("[data-action]");
  if (!button) return;
  const action = button.dataset.action;
  const id = button.dataset.id;

  try {
    if (action === "refresh") {
      await loadAll();
    } else if (action === "check") {
      const r = await api(`/api/hosts/${id}/check`, { method: "POST" });
      toast(`Check: ${r.status}${r.latencyMs != null ? ` (${r.latencyMs}ms)` : ""}`);
      await loadAll();
    } else if (action === "delete-host") {
      const host = state.hosts.find((h) => h.id === id);
      const name = host ? host.name : "";
      const ok = await confirmModal({
        title: "Delete host",
        message: `Delete <strong>${esc(name || "this host")}</strong>?`,
        detail: "This removes the host, its stored credentials and runtime status, and module config entries that reference it. This cannot be undone.",
        confirmLabel: "Delete host",
        requireText: name,
      });
      if (!ok) return;
      await api(`/api/hosts/${id}`, { method: "DELETE" });
      toast("Host deleted");
      await loadAll();
    } else if (action === "test-login") {
      const r = await api(`/api/hosts/${id}/test-login`, { method: "POST" });
      toast(r.ok ? "Login OK" : `Login failed: ${r.output || r.code}`, r.ok ? "ok" : "error");
    } else if (action === "delete-key") {
      const key = state.keys.find((k) => k.id === id);
      const name = key ? key.name : "";
      const users = state.hosts.filter((h) => h.keyId === id);
      const usage = users.length
        ? `Assigned to ${users.length} host${users.length === 1 ? "" : "s"}: ${users.map((h) => h.name).join(", ")}. `
        : "Not assigned to any host. ";
      const ok = await confirmModal({
        title: "Delete SSH key",
        message: `Delete <strong>${esc(name || "this key")}</strong>?`,
        detail: `${usage}The controller will refuse if this is a host's only credential. It revokes the key from hosts that reference it first, and blocks deletion if that fails.`,
        confirmLabel: "Delete key",
        requireText: name,
      });
      if (!ok) return;
      try {
        await api(`/api/keys/${id}`, { method: "DELETE" });
        toast("Key deleted");
      } catch (err) {
        if (err.status !== 502) throw err;
        const force = await confirmModal({
          title: "Could not revoke key",
          message: esc(err.message),
          detail: "The key is still stored. Delete it anyway? Hosts that could not be reached may keep authorizing it.",
          confirmLabel: "Delete anyway",
          requireText: name,
        });
        if (!force) return;
        await api(`/api/keys/${id}?force=1`, { method: "DELETE" });
        toast("Key deleted without revocation", "error");
      }
      await loadAll();
    } else if (action === "copy-value") {
      const ok = await copyText(button.dataset.value || "");
      toast(ok ? "Copied" : "Copy failed", ok ? "ok" : "error");
    } else if (action === "select-secret-host") {
      state.secHostId = id;
      state.renameKeyId = null;
      renderPage();
    } else if (action === "clear-secret-host") {
      state.secHostId = null;
      state.renameKeyId = null;
      renderPage();
    } else if (action === "rename-key") {
      state.renameKeyId = id;
      renderPage();
    } else if (action === "cancel-rename-key") {
      state.renameKeyId = null;
      renderPage();
    } else if (action === "rotate-key") {
      const host = state.hosts.find((h) => h.id === id);
      const rotating = !!(host && host.keyId);
      const verb = rotating ? "Rotate" : "Generate and install";
      if (!confirm(`${verb} this host's SSH key? A new key is installed and verified before any old key is removed.`)) return;
      toast(rotating ? "Rotating SSH key..." : "Installing SSH key...");
      try {
        const res = await api(`/api/hosts/${id}/rotate-key`, { method: "POST", body: {} });
        const done = `${rotating ? "Key rotated" : "Key installed"}${res.warning ? ` - ${res.warning}` : ""}`;
        state.renameKeyId = null;
        toast(done, res.warning ? "error" : "ok");
        await loadAll();
      } catch (err) {
        await handleError(err);
      }
    } else if (action === "module-run") {
      await runModuleAction(button.dataset.module, button.dataset.moduleAction);
    } else if (action === "kernel-add") {
      const form = button.closest(".kernel-form, .kernel-group-form");
      if (!form) return;
      const select = form.querySelector(".kernel-add-select");
      const container = form.querySelector(".kernel-entries");
      if (!select || !container || !select.value) return;
      let key, value, desc = "";
      if (select.value === "__custom__") {
        key = (form.querySelector(".kernel-custom-key")?.value || "").trim();
        value = (form.querySelector(".kernel-custom-value")?.value || "").trim();
        if (!key || !value) { toast("Enter a name and value", "error"); return; }
      } else {
        const opt = select.options[select.selectedIndex];
        key = select.value;
        value = (opt && opt.dataset.value) || "";
        desc = (opt && opt.dataset.desc) || "";
      }
      const duplicate = Array.from(container.querySelectorAll(".kernel-entry")).some((n) => n.getAttribute("data-key") === key);
      if (duplicate) { toast("Already in the list", "error"); return; }
      const empty = container.querySelector(".kernel-empty");
      if (empty) empty.remove();
      const info = desc ? `<span class="kernel-info" title="${esc(desc)}">i</span>` : "";
      container.insertAdjacentHTML("beforeend", `<div class="kernel-entry" data-key="${esc(key)}"><span class="kernel-key mono">${esc(key)}</span><span class="kernel-info-cell">${info}</span><input class="kernel-val" value="${esc(value)}" spellcheck="false" aria-label="${esc(key)}"><button class="btn xs ghost kernel-remove" type="button" data-action="kernel-remove" title="Remove">&times;</button></div>`);
      select.value = "";
      const custom = form.querySelector(".kernel-custom-add");
      if (custom) {
        custom.hidden = true;
        form.querySelectorAll(".kernel-custom-key, .kernel-custom-value").forEach((input) => { input.value = ""; });
      }
      const preview = form.querySelector(".kernel-add-preview");
      if (preview) { preview.hidden = true; preview.textContent = ""; }
      button.disabled = true;
    } else if (action === "kernel-remove") {
      const row = button.closest(".kernel-entry");
      if (row) row.remove();
    } else if (action === "wg-clear") {
      modUi("wireguard").selected = null;
      modUi("wireguard").editingHooks = false;
      modUi("wireguard").hookDraft = null;
      renderPage();
    } else if (action === "wg-edit-hooks") {
      modUi("wireguard").editingHooks = true;
      modUi("wireguard").hookDraft = null;
      renderPage();
      el("view").querySelector(".wg-hooks-form")?.scrollIntoView({ block: "nearest" });
    } else if (action === "wg-cancel-hooks") {
      modUi("wireguard").editingHooks = false;
      modUi("wireguard").hookDraft = null;
      renderPage();
    } else if (action === "wg-provision-open") {
      modUi("wireguard").adopt = null;
      modUi("wireguard").provision = {
        open: true,
        hostId: "",
        loading: false,
        target: null,
        error: null,
        submitting: false,
        interface: "",
        address: "",
        listenPort: "51820",
        linkTo: [],
        postUp: "",
        postDown: "",
      };
      renderPage();
    } else if (action === "wg-adopt-open") {
      modUi("wireguard").provision = null;
      modUi("wireguard").adopt = {
        open: true,
        hostId: "",
        interface: "",
        preview: null,
        loading: false,
        externalize: true,
        error: null,
      };
      renderPage();
    } else if (action === "kernel-drift-apply" || action === "kernel-drift-adopt") {
      const scope = button.dataset.scope;
      const id = button.dataset.id;
      const kcfg = (state.configDoc && state.configDoc.config && state.configDoc.config.kernel) || {};
      if (scope === "group") {
        if (action === "kernel-drift-apply") {
          await runModuleAction("kernel", "apply-group", { group: id, values: (kcfg.groups || {})[id] || {} });
        } else {
          await runModuleAction("kernel", "adopt-group", { group: id });
        }
      } else {
        if (action === "kernel-drift-apply") {
          await runModuleAction("kernel", "apply", { hostId: id, values: (kcfg.hosts || {})[id] || {} });
        } else {
          await runModuleAction("kernel", "adopt", { hostId: id });
        }
      }
    } else if (action === "wireguard-drift-adopt") {
      const hostId = button.dataset.host;
      const iface = button.dataset.interface;
      if (!hostId || !iface) return;
      try {
        await api("/api/modules/wireguard/actions/adopt", {
          method: "POST",
          body: { hostId, interface: iface, externalizeKey: false },
        });
        toast("Config updated from discovery");
        await loadAll();
        await runModuleAction("wireguard", "discover");
      } catch (err) {
        await handleError(err);
      }
      } else if (action === "stack-settings") {
        const ui = modUi("stacks");
        ui.selected = null;
        ui.selectedEnv = null;
        ui.envMenu = false;
        ui.editing = "settings";
        ui.formError = null;
        renderPage();
      } else if (action === "stack-new") {
        const ui = modUi("stacks");
        ui.selected = null;
        ui.selectedEnv = null;
        ui.envMenu = false;
        ui.editing = "stack:new";
        ui.formError = null;
        ui.runResult = null;
        renderPage();
      } else if (action === "stack-edit") {
        const ui = modUi("stacks");
        if (!ui.selected) return;
        ui.envMenu = false;
        ui.editing = `stack:${ui.selected}`;
        ui.formError = null;
        renderPage();
      } else if (action === "stack-cancel") {
        const ui = modUi("stacks");
        ui.editing = null;
        ui.formError = null;
        ui.runResult = null;
        renderPage();
      } else if (action === "stack-delete") {
        const ui = modUi("stacks");
        const stack = state.stacks.find((s) => s.id === ui.selected);
        if (!stack) return;
        const ok = await confirmModal({
          title: "Delete stack",
          message: `Delete <strong>${esc(stack.name)}</strong>?`,
          detail: "Only the definition is removed. Containers and files already deployed on hosts are left in place.",
          confirmLabel: "Delete stack",
          requireText: stack.name,
        });
        if (!ok) return;
        try {
          await api(`/api/stacks/${encodeURIComponent(stack.id)}`, { method: "DELETE" });
        		  ui.selected = null;
        		  ui.selectedEnv = null;
        		  ui.envMenu = false;
        		  ui.editing = null;
        		  ui.runResult = null;
        		  toast("Stack deleted");
          await loadAll();
        } catch (err) {
          await handleError(err);
        }
      } else if (action === "stack-env-menu") {
        const ui = modUi("stacks");
        if (!ui.selected) return;
        ui.envMenu = true;
        ui.selectedEnv = null;
        ui.editing = null;
        ui.formError = null;
        ui.envError = null;
        renderPage();
      } else if (action === "stack-env-back") {
        const ui = modUi("stacks");
        ui.envMenu = false;
        ui.selectedEnv = null;
        ui.editing = null;
        ui.formError = null;
        ui.envError = null;
        renderPage();
      } else if (action === "stack-env-new") {
        const ui = modUi("stacks");
        if (!ui.selected) return;
        ui.envMenu = true;
        ui.selectedEnv = null;
        ui.editing = `env:${ui.selected}:new`;
        ui.formError = null;
        ui.envError = null;
        ui.envContent = "";
        renderPage();
      } else if (action === "stack-env-cancel") {
        const ui = modUi("stacks");
        ui.editing = null;
        ui.selectedEnv = null;
        ui.formError = null;
        ui.envError = null;
        renderPage();
  } else if (action === "stack-env-delete") {
    const ui = modUi("stacks");
    const stack = state.stacks.find((s) => s.id === ui.selected);
    const env = stack && (stack.envFiles || []).find((e) => e.name === ui.selectedEnv);
    if (!stack || !env) return;
    const ok = await confirmModal({
      title: "Delete env file",
      message: `Delete <strong>${esc(env.name)}</strong>?`,
      detail: "The file and its assignments are removed from this stack.",
      confirmLabel: "Delete env file",
      requireText: env.name,
    });
    if (!ok) return;
    try {
      await api(`/api/stacks/${encodeURIComponent(stack.id)}/envs/${encodeURIComponent(env.name)}`, { method: "DELETE" });
      ui.selectedEnv = null;
      ui.editing = null;
      ui.envContent = "";
      toast("Env file deleted");
      await loadAll();
    } catch (err) {
      await handleError(err);
    }
  } else if (action === "stack-var-targets") {
    openVarTargetsModal(modUi("stacks"));
  } else if (action === "stack-var-new") {
    const ui = modUi("stacks");
    ui.varTargets = [];
    ui.varStacks = [];
    ui.varEditing = "new";
    ui.varError = null;
    renderPage();
  } else if (action === "stack-var-edit") {
    const ui = modUi("stacks");
    const variable = state.stackVars.find((v) => v.id === id);
    ui.varTargets = variable && Array.isArray(variable.targets) ? variable.targets.map((t) => ({ ...t })) : [];
    ui.varStacks = variable && Array.isArray(variable.stacks) ? [...variable.stacks] : [];
    ui.varEditing = id;
    ui.varError = null;
    renderPage();
  } else if (action === "stack-var-cancel") {
    const ui = modUi("stacks");
    ui.varTargets = [];
    ui.varStacks = [];
    ui.varEditing = null;
    ui.varError = null;
    renderPage();
  } else if (action === "stack-var-delete") {
    const ui = modUi("stacks");
    const variable = state.stackVars.find((v) => v.id === id);
    if (!variable) return;
    const ok = await confirmModal({
      title: "Delete Compose variable",
      message: `Delete <strong>${esc(variable.name)}</strong>?`,
      detail: "The encrypted value and metadata are removed. Placeholders in stacks and env files are left unresolved.",
      confirmLabel: "Delete variable",
      requireText: variable.name,
    });
    if (!ok) return;
    try {
      await api(`/api/stack-vars/${encodeURIComponent(id)}`, { method: "DELETE" });
      if (ui.varEditing === id) {
        ui.varEditing = null;
        ui.varTargets = [];
        ui.varStacks = [];
      }
      toast("Variable deleted");
      await loadAll();
    } catch (err) {
      await handleError(err);
    }
  } else if (action === "stack-var-clear") {
    const ui = modUi("stacks");
    const variable = state.stackVars.find((v) => v.id === id);
    if (!variable) return;
    if (!confirm(`Clear the stored value for ${variable.name}? Placeholders stay unresolved until a new value is set.`)) return;
    try {
      await api(`/api/stack-vars/${encodeURIComponent(id)}`, {
        method: "PUT",
        body: { name: variable.name, description: variable.description || "", value: "", targets: variable.targets || [], stacks: variable.stacks || [] },
      });
      toast("Value cleared");
      await loadAll();
    } catch (err) {
      await handleError(err);
    }
  } else if (action === "settings-tab") {
      state.settingsTab = button.dataset.tab;
      renderPage();
    } else if (action === "config-file") {
      state.configFile = button.dataset.path;
      renderPage();
    } else if (action === "open-config") {
      state.settingsTab = "config";
      location.hash = "#/settings";
      renderPage();
    } else if (action === "maintenance-enter") {
      if (!confirm("Enter maintenance mode? Probes, discovery, and module actions will pause.")) return;
      try {
        await api("/api/maintenance", { method: "PUT", body: { active: true } });
        toast("Maintenance mode on");
        await loadAll();
      } catch (err) {
        await handleError(err);
      }
    } else if (action === "maintenance-leave") {
      if (!confirm("Leave maintenance mode? Module actions will resume.")) return;
      try {
        await api("/api/maintenance", { method: "PUT", body: { active: false } });
        toast("Maintenance mode off");
        await loadAll();
      } catch (err) {
        await handleError(err);
      }
    } else if (action === "theme-base") {
      setBase(id);
      renderPage();
    } else if (action === "theme-mode") {
      setMode(id);
      renderPage();
    } else if (action === "toggle-module") {
      toggleModule(id);
      renderPage();
    } else if (action === "sign-out") {
      localStorage.removeItem("homelab.token");
      state.unauthorized = true;
      state.authError = null;
      renderPage();
    }
  } catch (err) {
    await handleError(err);
  }
});

document.addEventListener("submit", async (event) => {
  const form = event.target;

  if (form.id === "host-form") {
    event.preventDefault();
    const f = new FormData(form);
    const body = {
      name: f.get("name"),
      address: f.get("address"),
      port: Number(f.get("port")),
      username: f.get("username"),
      groupName: f.get("groupName") || null,
      authMethod: f.get("authMethod") || "key",
    };
    const keyValue = f.get("keyId");
    if (keyValue === "generate") {
      body.generateKey = true;
    } else if (keyValue) {
      body.keyId = keyValue;
    }
    try {
      await api("/api/hosts", { method: "POST", body });
      toast("Host added");
      await loadAll();
    } catch (err) {
      await handleError(err);
    }
  } else if (form.id === "key-form") {
    event.preventDefault();
    const f = new FormData(form);
    try {
      const key = await api("/api/keys", {
        method: "POST",
        body: { name: f.get("name"), type: f.get("type") },
      });
      toast(`Key ready: ${short(key.publicKey, 32)}`);
      await loadAll();
    } catch (err) {
      await handleError(err);
    }
    } else if (form.classList.contains("stack-form")) {
      event.preventDefault();
      const ui = modUi("stacks");
      const editing = String(ui.editing || "");
      const isNew = editing === "stack:new";
      const id = editing.startsWith("stack:") ? editing.slice("stack:".length) : "";
      if (!id) return;
      const f = new FormData(form);
      const body = {
        name: String(f.get("name") || "").trim(),
        compose: String(f.get("compose") || ""),
        targets: stackTargets(form),
      };
      const submit = form.querySelector('button[type="submit"]');
      if (submit) { submit.disabled = true; submit.textContent = "Saving..."; }
      try {
        const saved = isNew
          ? await api("/api/stacks", { method: "POST", body })
          : await api(`/api/stacks/${encodeURIComponent(id)}`, { method: "PUT", body });
      ui.editing = null;
      ui.formError = null;
      ui.selected = saved.id;
      ui.selectedEnv = null;
      toast(isNew ? "Stack created" : "Stack saved");
      await loadAll();
    } catch (err) {
      if (err.code === "unauthorized") {
        await handleError(err);
        return;
      }
      if (submit) {
        submit.disabled = false;
        submit.textContent = isNew ? "Create stack" : "Save stack";
      }
      toast(err.message, "error");
    }
    } else if (form.classList.contains("stack-env-form")) {
      event.preventDefault();
      const ui = modUi("stacks");
      const stackId = form.dataset.stackId || "";
      const envName = form.dataset.envName || "";
      const isNew = !envName;
      if (!stackId) return;
      const f = new FormData(form);
      const body = {
        label: String(f.get("label") || "").trim(),
        content: String(f.get("content") || ""),
        targets: stackTargets(form),
      };
      const submit = form.querySelector('button[type="submit"]');
      if (submit) { submit.disabled = true; submit.textContent = "Saving..."; }
      try {
        const base = `/api/stacks/${encodeURIComponent(stackId)}/envs`;
        const saved = isNew
          ? await api(base, { method: "POST", body })
          : await api(`${base}/${encodeURIComponent(envName)}`, { method: "PUT", body });
      ui.editing = null;
      ui.formError = null;
      ui.envError = null;
      ui.envLoading = false;
      ui.selected = stackId;
      ui.selectedEnv = null;
      ui.envContent = "";
      toast(isNew ? "Env file created" : "Env file saved");
      await loadAll();
    } catch (err) {
      if (err.code === "unauthorized") {
        await handleError(err);
        return;
      }
      if (submit) {
        submit.disabled = false;
        submit.textContent = isNew ? "Create env file" : "Save env file";
      }
      toast(err.message, "error");
    }
  } else if (form.classList.contains("stack-settings-form")) {
    event.preventDefault();
    const ui = modUi("stacks");
    const f = new FormData(form);
    const hostDirs = {};
    for (const h of state.hosts) {
      const dir = String(f.get(`hostDir:${h.id}`) || "").trim();
      if (dir) hostDirs[h.id] = dir;
    }
    const submit = form.querySelector('button[type="submit"]');
    if (submit) { submit.disabled = true; submit.textContent = "Saving..."; }
    try {
      await api("/api/stack-settings", {
        method: "PUT",
        body: { remoteDir: String(f.get("remoteDir") || "").trim(), hostDirs },
      });
      ui.editing = null;
      toast("Remote location saved");
      await loadAll();
    } catch (err) {
      if (submit) { submit.disabled = false; submit.textContent = "Save location"; }
      toast(err.message, "error");
    }
  } else if (form.classList.contains("stack-run-form")) {
    event.preventDefault();
    const action = form.dataset.run || "deploy";
    await runModuleAction("stacks", action, {
      stackId: form.dataset.stackId,
      hostId: form.dataset.hostId || "",
    });
    // A mutating run changes what discovery would report; refresh it instead of
    // waiting for the next collector interval.
    await runModuleAction("stacks", "discover");
  } else if (form.classList.contains("stack-var-form")) {
    event.preventDefault();
    const ui = modUi("stacks");
    const id = form.dataset.id;
    const isNew = id === "new";
    const f = new FormData(form);
    const body = {
      name: String(f.get("name") || "").trim(),
      description: String(f.get("description") || "").trim(),
      targets: Array.isArray(ui.varTargets) ? ui.varTargets : [],
      stacks: Array.isArray(ui.varStacks) ? ui.varStacks : [],
    };
    const value = String(f.get("value") || "");
    if (value !== "" || isNew) body.value = value;
    const submit = form.querySelector('button[type="submit"]');
    if (submit) { submit.disabled = true; submit.textContent = "Saving..."; }
    try {
      await (isNew
        ? api("/api/stack-vars", { method: "POST", body })
        : api(`/api/stack-vars/${encodeURIComponent(id)}`, { method: "PUT", body }));
      ui.varEditing = null;
      ui.varError = null;
      ui.varTargets = [];
      ui.varStacks = [];
      toast(isNew ? "Variable added" : "Variable saved");
      await loadAll();
    } catch (err) {
      if (err.code === "unauthorized") {
        await handleError(err);
        return;
      }
      if (submit) {
        submit.disabled = false;
        submit.textContent = isNew ? "Add variable" : "Save variable";
      }
      toast(err.message, "error");
    }
  } else if (form.classList.contains("module-action-form")) {
    event.preventDefault();
    const moduleId = form.dataset.module;
    const actionId = form.dataset.moduleAction;
    const mod = state.modules.find((m) => m.id === moduleId);
    const action = mod && (mod.actions || []).find((a) => a.id === actionId);
    const input = {};
    for (const [key, raw] of new FormData(form).entries()) {
      if (raw === "") continue;
      const field = action && (action.inputSchema || []).find((f) => f.name === key);
      input[key] = field && field.type === "number" ? Number(raw) : raw;
    }
    await runModuleAction(moduleId, actionId, input);
  } else if (form.classList.contains("kernel-form")) {
    event.preventDefault();
    await runModuleAction("kernel", "apply", { hostId: form.dataset.host, values: kernelEntryValues(form) });
  } else if (form.classList.contains("kernel-group-form")) {
    event.preventDefault();
    await runModuleAction("kernel", "apply-group", { group: form.dataset.group, values: kernelEntryValues(form) });
  } else if (form.classList.contains("wg-hooks-form")) {
    event.preventDefault();
    const f = new FormData(form);
    const draft = { postUp: splitLines(f.get("postUp")), postDown: splitLines(f.get("postDown")) };
    modUi("wireguard").hookDraft = draft;
    const submit = form.querySelector('button[type="submit"]');
    if (submit) { submit.disabled = true; submit.textContent = "Saving..."; }
    await runModuleAction("wireguard", "save-hooks", {
      hostId: form.dataset.hostId,
      interface: form.dataset.interface,
      postUp: draft.postUp,
      postDown: draft.postDown,
    }, { startRender: false });
  } else if (form.id === "wg-provision-form") {
    event.preventDefault();
    const p = modUi("wireguard").provision;
    if (!p || !p.target) return;
    const f = new FormData(form);
    const linkTo = Array.from(form.querySelectorAll("[data-provision-link]:checked")).map((n) => n.getAttribute("data-provision-link"));
    const input = {
      hostId: p.hostId,
      interface: String(f.get("interface") || "").trim(),
      address: String(f.get("address") || "").trim(),
      listenPort: Number(f.get("listenPort") || 51820),
      linkTo,
      postUp: splitLines(f.get("postUp")),
      postDown: splitLines(f.get("postDown")),
    };
    if (!input.interface || !input.address) {
      toast("Enter an interface and address", "error");
      return;
    }
    Object.assign(p, {
      interface: String(f.get("interface") || ""),
      address: String(f.get("address") || ""),
      listenPort: String(f.get("listenPort") || ""),
      linkTo,
      postUp: String(f.get("postUp") || ""),
      postDown: String(f.get("postDown") || ""),
      submitting: true,
      error: null,
    });
    renderPage();
    try {
      const res = await api("/api/modules/wireguard/actions/provision", { method: "POST", body: input });
      const links = (res.result && res.result.links) || [];
      const failed = links.filter((l) => l.ok === false);
      const warned = links.filter((l) => l.ok && l.warning);
      if (modUi("wireguard").provision === p) {
        modUi("wireguard").provision = null;
        renderPage();
      }
        const failedNames = failed.map((l) => l.hostName || l.hostId).join(", ");
        const warnedNames = warned.map((l) => l.hostName || l.hostId).join(", ");
        const desired = res.result && res.result.desiredStateError ? `; config not updated: ${res.result.desiredStateError}` : "";
        toast(`Provisioned ${res.result.interface}${failed.length ? `; failed: ${failedNames}` : ""}${warned.length ? `; warnings: ${warnedNames}` : ""}${desired}`, failed.length || desired ? "error" : warned.length ? "info" : "ok");
      await runModuleAction("wireguard", "discover");
    } catch (err) {
      if (err.code === "unauthorized") {
        await handleError(err);
        return;
      }
      if (modUi("wireguard").provision !== p) {
        toast(err.message, "error");
        return;
      }
      p.submitting = false;
      p.error = err.message;
      renderPage();
    }
    } else if (form.id === "config-form") {
      event.preventDefault();
      if (!state.maintenance) {
        toast("Enter maintenance mode to edit the config", "error");
        return;
      }
      const files = state.configFiles.map((f) => ({ path: f.path, content: f.content }));
      for (const f of files) {
        if (!f.path.endsWith(".json")) continue;
        try {
          JSON.parse(f.content);
        } catch (e) {
          toast(`Invalid JSON in ${f.path}: ${e.message}`, "error");
          return;
        }
      }
      try {
        const res = await api("/api/config/files", {
          method: "PUT",
          body: { revision: state.configRevision, files },
        });
        applyConfigFiles(res);
        toast("Config saved");
        await loadAll();
      } catch (err) {
        if (err.status === 409) {
          toast(err.message, "error");
          await loadAll();
        } else {
          await handleError(err);
        }
      }
    } else if (form.id === "wg-adopt-form") {
      event.preventDefault();
      const a = modUi("wireguard").adopt;
      if (!a || !a.hostId || !a.interface) return;
      const mode = event.submitter ? event.submitter.value : "preview";
      a.error = null;
      if (mode === "preview") {
        a.loading = true;
        renderPage();
        try {
          a.preview = await api("/api/modules/wireguard/actions/adopt-preview", {
            method: "POST",
            body: { hostId: a.hostId, interface: a.interface },
          });
        } catch (err) {
          a.error = err.message;
        }
        a.loading = false;
        renderPage();
        return;
      }
      if (mode !== "adopt" || !a.preview) return;
      if ((a.preview.inlineKeys || 0) > 0 && a.externalize !== false
        && !confirm("Move inline private keys to /etc/wireguard/<iface>.key on each host? The key stays on the host.")) {
        return;
      }
      a.loading = true;
      renderPage();
      try {
        const res = await api("/api/modules/wireguard/actions/adopt", {
          method: "POST",
          body: { hostId: a.hostId, interface: a.interface, externalizeKey: a.externalize !== false },
        });
        toast(`Config updated: ${res.create || 0} new, ${res.merge || 0} merged${res.externalized && res.externalized.length ? `; ${res.externalized.length} key(s) moved` : ""}`);
        modUi("wireguard").adopt = null;
        await loadAll();
        await runModuleAction("wireguard", "discover");
      } catch (err) {
        a.loading = false;
        a.error = err.message;
        renderPage();
      }
    } else if (form.id === "export-form") {
    event.preventDefault();
    const f = new FormData(form);
    const password = String(f.get("password") || "");
    const confirm = String(f.get("confirm") || "");
    if (password.length < 8) {
      toast("Password must be at least 8 characters", "error");
      return;
    }
    if (password !== confirm) {
      toast("Passwords do not match", "error");
      return;
    }
    try {
      const { blob, filename } = await apiBlob("/api/export", { body: { password } });
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = filename;
      document.body.appendChild(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      toast("Export downloaded");
      form.reset();
    } catch (err) {
      await handleError(err);
    }
  } else if (form.id === "import-form") {
    event.preventDefault();
    const f = new FormData(form);
    const file = f.get("file");
    if (!file || !file.name) {
      toast("Choose an export archive", "error");
      return;
    }
    try {
      const res = await apiForm("/api/import", f);
      const skipped = (res.hostsSkipped || 0) + (res.keysSkipped || 0);
      toast(`Imported ${res.hostsCreated} host(s), ${res.keysCreated} key(s)${skipped ? `; ${skipped} skipped` : ""}`, "ok");
      form.reset();
      await loadAll();
    } catch (err) {
      await handleError(err);
    }
  } else if (form.id === "token-form") {
    event.preventDefault();
    const value = el("token-input").value.trim();
    if (!value) {
      toast("Enter a token", "error");
      return;
    }
    localStorage.setItem("homelab.token", value);
    await loadAll();
    if (!state.unauthorized) toast("Token updated");
  } else if (form.id === "login-form") {
    event.preventDefault();
    const value = el("login-token").value.trim();
    if (!value) {
      toast("Enter a token", "error");
      return;
    }
    localStorage.setItem("homelab.token", value);
    await loadAll();
  } else if (form.id === "credentials-form") {
    event.preventDefault();
    const f = new FormData(form);
    const body = {};
    if (f.get("clearSsh") === "on") body.sshPassword = "";
    else if (f.get("sshPassword")) body.sshPassword = f.get("sshPassword");
    if (f.get("clearSudo") === "on") body.sudoPassword = "";
    else if (f.get("sudoPassword")) body.sudoPassword = f.get("sudoPassword");
    if (Object.keys(body).length === 0) {
      toast("Nothing to change");
      return;
    }
    try {
      await api(`/api/hosts/${form.dataset.id}/credentials`, { method: "PUT", body });
      toast("Credentials saved");
      await loadAll();
    } catch (err) {
      await handleError(err);
    }
  } else if (form.id === "rename-key-form") {
    event.preventDefault();
    const name = new FormData(form).get("name").trim();
    if (!name) {
      toast("Enter a name", "error");
      return;
    }
    try {
      await api(`/api/keys/${form.dataset.id}`, { method: "PATCH", body: { name } });
      state.renameKeyId = null;
      toast("Key renamed");
      await loadAll();
    } catch (err) {
      await handleError(err);
    }
  }
});

document.addEventListener("change", (event) => {
  const targetBox = event.target.closest(".target-chips input[name='targets']");
  if (targetBox) {
    const chip = targetBox.closest(".target-chip");
    if (chip) chip.classList.toggle("on", targetBox.checked);
    const picker = targetBox.closest("[data-empty-label]");
    if (picker) {
      const count = picker.querySelectorAll("input[name='targets']:checked").length;
      const out = picker.querySelector("[data-target-count]");
      if (out) out.textContent = count ? `${count} selected` : (picker.dataset.emptyLabel || "None selected");
    }
    return;
  }
  if (event.target.id === "wg-topo") {
    modUi("wireguard").topology = event.target.value;
    localStorage.setItem("homelab.wgTopology", modUi("wireguard").topology);
    renderPage();
  }
  if (event.target.id === "wg-provision-host") {
    checkProvisionTarget(event.target.value);
  }
  if (event.target.id === "wg-adopt-target") {
    const a = modUi("wireguard").adopt;
    if (a) {
      const [hostId, iface] = String(event.target.value || "").split("|");
      a.hostId = hostId || "";
      a.interface = iface || "";
      a.preview = null;
      a.error = null;
      renderPage();
    }
  }
  if (event.target.name === "externalizeKey" && event.target.closest("#wg-adopt-form")) {
    const a = modUi("wireguard").adopt;
    if (a) a.externalize = event.target.checked;
  }
  if (event.target.matches("[data-provision-link]")) {
    const p = modUi("wireguard").provision;
    if (p) {
      const id = event.target.getAttribute("data-provision-link");
      const set = new Set(p.linkTo || []);
      if (event.target.checked) set.add(id);
      else set.delete(id);
      p.linkTo = [...set];
    }
  }
  if (event.target.id === "host-auth") {
    const keySelect = el("host-key");
    if (keySelect) keySelect.disabled = event.target.value === "password";
  }
  if (event.target.classList.contains("kernel-add-select")) {
    const form = event.target.closest(".kernel-form, .kernel-group-form");
    if (!form) return;
    const isCustom = event.target.value === "__custom__";
    const custom = form.querySelector(".kernel-custom-add");
    const preview = form.querySelector(".kernel-add-preview");
    const add = form.querySelector(".kernel-add-btn");
    if (custom) custom.hidden = !isCustom;
    if (preview) {
      const opt = event.target.options[event.target.selectedIndex];
      const show = Boolean(event.target.value) && !isCustom;
      preview.hidden = !show;
      preview.textContent = show
        ? `${event.target.value} = ${(opt && opt.dataset.value) || ""}${opt && opt.dataset.desc ? ` — ${opt.dataset.desc}` : ""}`
        : "";
    }
    if (add) add.disabled = !event.target.value;
    if (isCustom) form.querySelector(".kernel-custom-key")?.focus();
  }
});

document.addEventListener("input", (event) => {
  if (event.target.id === "config-editor") {
    const file = state.configFiles.find((f) => f.path === event.target.dataset.path);
    if (file) file.content = event.target.value;
  }
  if (event.target.closest("#wg-provision-form")) {
    const p = modUi("wireguard").provision;
    const name = event.target.name;
    if (p && ["interface", "address", "listenPort", "postUp", "postDown"].includes(name)) {
      p[name] = event.target.value;
    }
  }
  if (event.target.matches(".wg-hooks-form textarea")) {
    const form = event.target.closest(".wg-hooks-form");
    const count = form && form.querySelector(`[data-hook-count="${event.target.name}"]`);
    if (!count) return;
    const n = event.target.value.split("\n").map((s) => s.trim()).filter(Boolean).length;
    count.textContent = `${n} line${n === 1 ? "" : "s"}`;
  }
});

document.addEventListener("keydown", (event) => {
  if (event.key !== "Enter") return;
  const target = event.target;
  if (!target.classList.contains("kernel-custom-key") && !target.classList.contains("kernel-custom-value")) return;
  const form = target.closest(".kernel-form, .kernel-group-form");
  const add = form && form.querySelector(".kernel-add-btn");
  if (!add) return;
  event.preventDefault();
  add.click();
});

window.addEventListener("hashchange", renderPage);
