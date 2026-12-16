import { state, toggleModule, modUi, modState } from "./state.js";
import { el, toast } from "./dom.js";
import { asArray, copyText, esc, short, fmtBytes } from "./util.js";
import { api, apiBlob, apiForm } from "./api.js";
import { loadAll, handleError, runModuleAction, applyConfigFiles } from "./actions.js";
import { renderPage, renderOperations } from "./render.js";
import { setBase, setMode } from "./theme.js";
import { confirmModal, closeModal } from "./modal.js";
import { kernelEntryValues } from "./modules/kernel.js";
import { openTemplateEditor, openEnvEditor, openDeploymentEditor, openResourceCreate, openImagePull, envSecretRowHTML, resetContainerStream, startContainerStream, updateContainerList, deploymentActivityKey, containerActivityKey, imageActivityKey, imagesActivityKey, resourceActivityKey, unusedImageActivityKeys } from "./modules/stacks.js";
import { setLocalActivities, clearLocalActivities } from "./activity.js";
import { openBorgEntryEditor, toggleBorgFields } from "./modules/borg.js";
import { openHostEditor } from "./views/hosts.js";

const splitLines = (value) => String(value || "").split("\n").map((s) => s.trim()).filter(Boolean);

async function withSpinner(button, task) {
  if (!button || !button.isConnected) return task();
  const wasDisabled = button.disabled;
  button.disabled = true;
  button.classList.add("loading");
  try {
    return await task();
  } finally {
    button.classList.remove("loading");
    if (button.isConnected) button.disabled = wasDisabled;
  }
}

async function withLocalActivities(keys, message, task) {
  if (!keys.length) return task();
  setLocalActivities(keys.map((key) => [key, { message }]));
  renderOperations();
  try {
    return await task();
  } finally {
    clearLocalActivities(keys);
    renderOperations();
  }
}

async function withItemActivity(key, message, task) {
  return withLocalActivities(key ? [key] : [], message, task);
}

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

function targetHostIDs(targets) {
  const ids = new Set();
  for (const target of targets) {
    if (target.type === "host") ids.add(target.id);
    else if (target.type === "group") {
      for (const host of state.hosts) {
        if (host.groupName === target.name) ids.add(host.id);
      }
    }
  }
  return ids;
}

function hostLabel(hostId) {
  const host = state.hosts.find((h) => h.id === hostId);
  return host ? host.name : hostId;
}

function restartContainerStream() {
  const stream = modUi("stacks").containerStream;
  if (!stream) return;
  resetContainerStream(stream);
  renderPage();
  startContainerStream(stream);
}

function borgEntryById(id) {
  const cfg = state.configDoc && state.configDoc.config && state.configDoc.config.borg;
  return asArray(cfg && cfg.repositories).find((entry) => entry.id === id) || null;
}

function deployToast(res) {
  if (!res) {
    toast("Deploy failed; see the message above", "error");
    return;
  }
  const result = res.result;
  const hosts = result && Array.isArray(result.hosts) ? result.hosts : [];
  if (!hosts.length) {
    toast("Deploy finished");
    return;
  }
  const ok = hosts.filter((h) => h.ok).length;
  if (ok === hosts.length) toast(`Deployed to ${ok} host${ok === 1 ? "" : "s"}`);
  else toast(`Deployed to ${ok}/${hosts.length} hosts; see results`, "error");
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
  const borgEntryEl = event.target.closest("[data-borg-entry]");
  if (borgEntryEl) {
    modUi("borg").selected = borgEntryEl.getAttribute("data-borg-entry");
    modUi("borg").runResult = null;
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
  const containerEl = event.target.closest("[data-container-host]");
  if (containerEl) {
    const ui = modUi("stacks");
    ui.containerHost = containerEl.getAttribute("data-container-host") || "";
    ui.containerId = containerEl.getAttribute("data-container-id") || "";
    renderPage();
    return;
  }
  const button = event.target.closest("[data-action]");
  if (!button) return;
  const action = button.dataset.action;
  const id = button.dataset.id;

  try {
    if (action === "refresh") {
      await loadAll();
      const moduleId = button.dataset.module;
      if (moduleId && !state.maintenance) await runModuleAction(moduleId, button.dataset.moduleAction || "discover");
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
      await withSpinner(button, async () => {
        await api(`/api/hosts/${id}`, { method: "DELETE" });
        toast("Host deleted");
        await loadAll();
      });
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
      await withSpinner(button, async () => {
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
      });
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
    } else if (action === "host-new") {
      openHostEditor();
    } else if (action === "rotate-key") {
      const host = state.hosts.find((h) => h.id === id);
      const rotating = !!(host && host.keyId);
      const ok = await confirmModal({
        title: rotating ? "Rotate SSH key" : "Install SSH key",
        message: `${rotating ? "Rotate" : "Generate and install"} the SSH key for <strong>${esc(host ? host.name : "this host")}</strong>?`,
        detail: "A new key is installed and verified before any old key is removed.",
        confirmLabel: rotating ? "Rotate key" : "Install key",
      });
      if (!ok) return;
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
    } else if (action === "borg-entry-new") {
      openBorgEntryEditor(null);
    } else if (action === "borg-entry-edit") {
      openBorgEntryEditor(id);
    } else if (action === "borg-entry-delete") {
      const entry = borgEntryById(id);
      const name = entry ? entry.name : id;
      const ok = await confirmModal({
        title: "Delete entry",
        message: `Delete <strong>${esc(name)}</strong>?`,
        detail: "This removes its monitoring or backup config and stored passphrase. The borg repository itself is not changed.",
        confirmLabel: "Delete entry",
        requireText: name,
      });
      if (!ok) return;
      const run = await runModuleAction("borg", "delete-repo", { repoId: id });
      if (run) {
        if (modUi("borg").selected === id) modUi("borg").selected = null;
        modUi("borg").runResult = null;
        await loadAll();
      }
    } else if (action === "borg-passphrase-clear") {
      const entry = borgEntryById(id);
      const name = entry ? entry.name : id;
      const ok = await confirmModal({
        title: "Clear passphrase",
        message: `Clear the stored passphrase for <strong>${esc(name)}</strong>?`,
        detail: "Scans and backups will fail until a passphrase is stored again.",
        confirmLabel: "Clear passphrase",
      });
      if (!ok) return;
      await runModuleAction("borg", "clear-passphrase", { repoId: id });
    } else if (action === "borg-run-backup") {
      const run = await runModuleAction("borg", "run-backup", { backupId: id });
      if (run) {
        toast("Backup finished");
      } else {
        const error = modState("borg").error;
        if (error) toast(error, "error");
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
      } else if (action === "container-tab") {
        const ui = modUi("stacks");
        ui.tab = button.dataset.tab || "overview";
        renderPage();
      } else if (action === "container-template-new") {
        openTemplateEditor(null);
      } else if (action === "container-template-edit") {
        openTemplateEditor(id);
      } else if (action === "container-template-delete") {
        const template = state.containers.templates.find((t) => t.id === id);
        if (!template) return;
        const got = await confirmModal({
          title: "Delete template",
          message: `Delete <strong>${esc(template.name)}</strong>?`,
          detail: "Deployments that use it must be removed or pointed at another template first.",
          confirmLabel: "Delete template",
          requireText: template.name,
        });
        if (!got) return;
        await withSpinner(button, async () => {
          try {
            await api(`/api/stacks/templates/${encodeURIComponent(id)}`, { method: "DELETE" });
            closeModal();
            toast("Template deleted");
            await loadAll();
          } catch (err) {
            await handleError(err);
          }
        });
      } else if (action === "container-env-new") {
        try {
          await openEnvEditor(null);
        } catch (err) {
          await handleError(err);
        }
      } else if (action === "container-env-edit") {
        try {
          await openEnvEditor(button.dataset.name || "");
        } catch (err) {
          await handleError(err);
        }
      } else if (action === "container-env-secret-add") {
        const list = document.querySelector("#modal-root .env-secret-list");
        if (list) list.insertAdjacentHTML("beforeend", envSecretRowHTML({}));
      } else if (action === "container-env-secret-remove") {
        button.closest(".env-secret-row")?.remove();
      } else if (action === "container-env-delete") {
        const name = button.dataset.name || "";
        if (!name) return;
        const got = await confirmModal({
          title: "Delete env file",
          message: `Delete <strong>${esc(name)}</strong>?`,
          detail: "It is removed from every deployment that uses it. The template and other env files are untouched.",
          confirmLabel: "Delete env file",
          requireText: name,
        });
        if (!got) return;
        await withSpinner(button, async () => {
          try {
            await api(`/api/stacks/envs/${encodeURIComponent(name)}`, { method: "DELETE" });
            closeModal();
            toast("Env file deleted");
            await loadAll();
          } catch (err) {
            await handleError(err);
          }
        });
      } else if (action === "container-deployment-new") {
        openDeploymentEditor(null);
      } else if (action === "container-deployment-containers") {
        const deployment = state.containers.deployments.find((d) => d.id === id);
        if (!deployment) return;
        const ui = modUi("stacks");
        ui.tab = "containers";
        ui.containerFilter = "";
        ui.containerStackFilter = deployment.id;
        ui.containerHost = "";
        ui.containerId = "";
        renderPage();
      } else if (action === "container-clear-stack") {
        modUi("stacks").containerStackFilter = "";
        renderPage();
      } else if (action === "container-logs-refresh") {
        restartContainerStream();
      } else if (action === "container-deployment-edit") {
        openDeploymentEditor(id);
      } else if (action === "container-deployment-redeploy") {
        if (!id) return;
        await withItemActivity(deploymentActivityKey(id), "Deploying...", async () => {
          const run = await runModuleAction("stacks", "deploy", { deploymentId: id });
          deployToast(run);
          await runModuleAction("stacks", "discover");
        });
      } else if (action === "container-deployment-delete") {
        const deployment = state.containers.deployments.find((d) => d.id === id);
        if (!deployment) return;
        const got = await confirmModal({
          title: "Delete deployment",
          message: `Delete <strong>${esc(deployment.name)}</strong>?`,
          detail: "The definition is removed immediately. Containers are stopped in the background where the host is reachable; volumes are kept.",
          confirmLabel: "Delete deployment",
          requireText: deployment.name,
        });
        if (!got) return;
        await withItemActivity(deploymentActivityKey(id), "Deleting deployment...", async () => {
          try {
            await api(`/api/stacks/deployments/${encodeURIComponent(id)}`, { method: "DELETE" });
            toast("Deployment deleted");
            await loadAll();
            await runModuleAction("stacks", "discover");
          } catch (err) {
            await handleError(err);
          }
        });
      } else if (action === "container-image-pull") {
        openImagePull(button.dataset.host || "");
      } else if (action === "container-image-prune") {
        const hostId = button.dataset.host || "";
        const host = state.hosts.find((h) => h.id === hostId);
        if (!hostId) return;
        const label = host ? host.name : hostId;
        const got = await confirmModal({
          title: "Prune unused images",
          message: `Prune unused images on <strong>${esc(label)}</strong>?`,
          detail: "Removes every image not used by a container on that host. Images of running containers are kept.",
          confirmLabel: "Prune images",
          requireText: label,
        });
        if (!got) return;
        const imageKeys = unusedImageActivityKeys(hostId);
        await withLocalActivities(imageKeys, "Pruning...", async () => {
          try {
            const res = await api("/api/stacks/resources/images/prune", { method: "POST", body: { hostId } });
            const count = Array.isArray(res && res.deleted) ? res.deleted.length : 0;
            const freed = res && res.spaceReclaimed ? `, ${fmtBytes(res.spaceReclaimed)} reclaimed` : "";
            toast(`Pruned ${count} image${count === 1 ? "" : "s"}${freed}`);
            await runModuleAction("stacks", "discover");
          } catch (err) {
            await handleError(err);
          }
        });
      } else if (action === "container-image-delete") {
        const hostId = button.dataset.host || "";
        const image = button.dataset.image || "";
        const label = button.dataset.label || image;
        const host = state.hosts.find((h) => h.id === hostId);
        if (!hostId || !image) return;
        const got = await confirmModal({
          title: "Delete image",
          message: `Delete <strong>${esc(label)}</strong>${host ? ` on ${esc(host.name)}` : ""}?`,
          detail: "The daemon refuses if a container still uses the image.",
          confirmLabel: "Delete image",
          requireText: label,
        });
        if (!got) return;
        await withItemActivity(imageActivityKey(hostId, image), "Deleting image...", async () => {
          try {
            await api("/api/stacks/resources/images/delete", { method: "POST", body: { hostId, image } });
            toast("Image deleted");
            await runModuleAction("stacks", "discover");
          } catch (err) {
            await handleError(err);
          }
        });
      } else if (action === "container-action") {
        const op = button.dataset.op || "";
        const hostId = button.dataset.host || "";
        const containerId = button.dataset.id || "";
        const name = button.dataset.name || containerId;
        if (!hostId || !containerId || !["start", "stop", "restart", "delete"].includes(op)) return;
        if (op === "delete") {
          const host = state.hosts.find((h) => h.id === hostId);
          const got = await confirmModal({
            title: "Delete container",
            message: `Delete <strong>${esc(name)}</strong>${host ? ` on ${esc(host.name)}` : ""}?`,
            detail: "The container is removed. Its image and volumes are kept.",
            confirmLabel: "Delete container",
            requireText: name,
          });
          if (!got) return;
        }
        const busyLabel = { start: "Starting...", stop: "Stopping...", restart: "Restarting...", delete: "Deleting..." }[op] || "Working...";
        await withItemActivity(containerActivityKey(hostId, containerId), busyLabel, async () => {
          try {
            await api("/api/stacks/resources/containers/action", {
              method: "POST",
              body: { hostId, id: containerId, name, action: op },
            });
            if (op === "delete") {
              const ui = modUi("stacks");
              ui.containerHost = "";
              ui.containerId = "";
            }
            toast({ start: "Container started", stop: "Container stopped", restart: "Container restarted", delete: "Container deleted" }[op] || "Container updated");
            await runModuleAction("stacks", "discover");
          } catch (err) {
            await handleError(err);
          }
        });
      } else if (action === "container-resource-add") {
        openResourceCreate(button.dataset.kind || "network");
      } else if (action === "container-resource-delete") {
        const kind = button.dataset.kind || "network";
        const hostId = button.dataset.host || "";
        const name = button.dataset.name || "";
        if (!hostId || !name) return;
        const host = state.hosts.find((h) => h.id === hostId);
        const got = await confirmModal({
          title: `Delete ${kind}`,
          message: `Delete <strong>${esc(name)}</strong> on ${esc(host ? host.name : hostId)}?`,
          detail: "The daemon refuses if it is still in use.",
          confirmLabel: `Delete ${kind}`,
          requireText: name,
        });
        if (!got) return;
        await withItemActivity(resourceActivityKey(kind, hostId, name), `Deleting ${kind}...`, async () => {
          try {
            await api(`/api/stacks/resources/${kind}s/delete`, {
              method: "POST",
              body: { hostId, name, id: button.dataset.id || "" },
            });
            toast(`${kind === "network" ? "Network" : "Volume"} deleted`);
            await runModuleAction("stacks", "discover");
          } catch (err) {
            await handleError(err);
          }
        });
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
      const ok = await confirmModal({
        title: "Enter maintenance mode",
        message: "Enter maintenance mode?",
        detail: "Probes, discovery, and module actions will pause.",
        confirmLabel: "Enter maintenance",
      });
      if (!ok) return;
      try {
        await api("/api/maintenance", { method: "PUT", body: { active: true } });
        toast("Maintenance mode on");
        await loadAll();
      } catch (err) {
        await handleError(err);
      }
    } else if (action === "maintenance-leave") {
      const ok = await confirmModal({
        title: "Leave maintenance mode",
        message: "Leave maintenance mode?",
        detail: "Module actions will resume.",
        confirmLabel: "Leave maintenance",
      });
      if (!ok) return;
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
      localStorage.removeItem("metronome.token");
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
      closeModal();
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
    } else if (form.classList.contains("container-template-form")) {
      event.preventDefault();
      const id = form.dataset.id || "";
      const isNew = !id;
      const f = new FormData(form);
      const body = {
        name: String(f.get("name") || "").trim(),
        compose: String(f.get("compose") || ""),
      };
      const submit = form.querySelector('button[type="submit"]');
      if (submit) { submit.disabled = true; submit.textContent = "Saving..."; }
      try {
        if (isNew) await api("/api/stacks/templates", { method: "POST", body });
        else await api(`/api/stacks/templates/${encodeURIComponent(id)}`, { method: "PUT", body });
        closeModal();
        toast(isNew ? "Template created" : "Template saved");
        await loadAll();
      } catch (err) {
        if (err.code === "unauthorized") {
          await handleError(err);
          return;
        }
        if (submit) {
          submit.disabled = false;
          submit.textContent = isNew ? "Create template" : "Save template";
        }
        toast(err.message, "error");
      }
    } else if (form.classList.contains("container-env-form")) {
      event.preventDefault();
      const oldName = form.dataset.name || "";
      const isNew = !oldName;
      const f = new FormData(form);
      const secrets = Array.from(form.querySelectorAll(".env-secret-row"))
        .map((row) => {
          const secret = {
            id: row.dataset.id || "",
            name: String(row.querySelector('[data-field="name"]')?.value || "").trim(),
            description: String(row.querySelector('[data-field="description"]')?.value || "").trim(),
          };
          const value = row.querySelector('[data-field="value"]');
          if (value && value.value !== "") secret.value = value.value;
          const clear = row.querySelector('[data-field="clear"]');
          if (clear && clear.checked) secret.clear = true;
          return secret;
        })
        .filter((secret) => secret.name);
      const body = {
        name: String(f.get("name") || "").trim(),
        description: String(f.get("description") || "").trim(),
        content: String(f.get("content") || ""),
        secrets,
      };
      const submit = form.querySelector('button[type="submit"]');
      if (submit) { submit.disabled = true; submit.textContent = "Saving..."; }
      try {
        if (isNew) await api("/api/stacks/envs", { method: "POST", body });
        else await api(`/api/stacks/envs/${encodeURIComponent(oldName)}`, { method: "PUT", body });
        closeModal();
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
    } else if (form.classList.contains("container-deployment-form")) {
      event.preventDefault();
      const id = form.dataset.id || "";
      const isNew = !id;
      const f = new FormData(form);
      const templateId = String(f.get("template") || "").trim();
      const template = state.containers.templates.find((t) => t.id === templateId);
      if (!template || !String(template.compose || "").trim()) {
        toast("That template is empty. Edit it in the Templates tab first.", "error");
        return;
      }
      const targets = stackTargets(form);
      if (!targets.length) {
        toast("Select at least one host or group", "error");
        return;
      }
      const existing = isNew ? null : state.containers.deployments.find((d) => d.id === id);
      const nextHosts = targetHostIDs(targets);
      const removedHosts = existing
        ? (Array.isArray(existing.hostIds) ? existing.hostIds : []).filter((hostId) => !nextHosts.has(hostId))
        : [];
      if (removedHosts.length) {
        const names = removedHosts.map(hostLabel).join(", ");
        const ok = await confirmModal({
          title: "Remove targets",
          message: `Stop and remove this stack from <strong>${esc(names)}</strong>?`,
          detail: "Its containers and network are removed there; volumes are kept.",
          confirmLabel: "Stop and remove",
        });
        if (!ok) return;
      }
      const intent = event.submitter && event.submitter.value === "save" ? "save" : "deploy";
      const envFiles = Array.from(form.querySelectorAll('input[name="envFiles"]:checked')).map((node) => node.value);
      const body = {
        name: String(f.get("name") || "").trim(),
        template: templateId,
        envFiles,
        targets,
        pullAlways: Boolean(form.querySelector('input[name="pullAlways"]')?.checked),
        stopRemoved: removedHosts.length > 0,
      };
      const buttons = Array.from(form.querySelectorAll('button[type="submit"]'));
      const active = event.submitter || buttons[0];
      const label = active ? active.textContent : "";
      buttons.forEach((b) => { b.disabled = true; });
      if (active) active.textContent = intent === "save" ? "Saving..." : isNew ? "Deploying..." : "Saving & redeploying...";
      try {
        const saved = isNew
          ? await api("/api/stacks/deployments", { method: "POST", body })
          : await api(`/api/stacks/deployments/${encodeURIComponent(id)}`, { method: "PUT", body });
        const stopFailures = Array.isArray(saved.stopResults) ? saved.stopResults.filter((r) => !r.ok) : [];
        const deploymentId = isNew ? saved.id : id;
        closeModal();
        await loadAll();
        const finish = async () => {
          if (intent === "deploy") {
            const run = await runModuleAction("stacks", "deploy", { deploymentId });
            deployToast(run);
          } else {
            toast("Deployment saved");
          }
          await runModuleAction("stacks", "discover");
        };
        if (intent === "deploy") {
          await withItemActivity(deploymentActivityKey(deploymentId), "Deploying...", finish);
        } else {
          await finish();
        }
        if (stopFailures.length) {
          toast(`Could not stop on ${stopFailures.map((r) => r.hostName || r.hostId).join(", ")}; check host access`, "error");
        }
      } catch (err) {
        if (err.code === "unauthorized") {
          await handleError(err);
          return;
        }
        buttons.forEach((b) => { b.disabled = false; });
        if (active) active.textContent = label;
        toast(err.message, "error");
      }
    } else if (form.classList.contains("container-image-pull-form")) {
      event.preventDefault();
      const f = new FormData(form);
      const hostId = String(f.get("hostId") || "");
      const image = String(f.get("image") || "").trim();
      if (!hostId || !image) {
        toast("Select a host and enter an image", "error");
        return;
      }
      closeModal();
      await withItemActivity(imagesActivityKey(hostId), "Pulling image...", async () => {
        const run = await runModuleAction("stacks", "pull-image", { hostId, image });
        if (run) {
          toast("Image pulled");
        } else {
          const ms = modState("stacks");
          toast(ms.error || "Image pull failed", "error");
        }
        await runModuleAction("stacks", "discover");
      });
    } else if (form.classList.contains("container-resource-form")) {
      event.preventDefault();
      const kind = form.dataset.kind || "network";
      const f = new FormData(form);
      const body = {
        hostId: String(f.get("hostId") || ""),
        name: String(f.get("name") || "").trim(),
        driver: String(f.get("driver") || "").trim(),
      };
      const submit = form.querySelector('button[type="submit"]');
      if (submit) { submit.disabled = true; submit.textContent = "Creating..."; }
      try {
        await api(`/api/stacks/resources/${kind}s`, { method: "POST", body });
        closeModal();
        toast(kind === "network" ? "Network created" : "Volume created");
        await runModuleAction("stacks", "discover");
      } catch (err) {
        if (err.code === "unauthorized") {
          await handleError(err);
          return;
        }
        if (submit) {
          submit.disabled = false;
          submit.textContent = kind === "network" ? "Create network" : "Create volume";
        }
        toast(err.message, "error");
      }
  } else if (form.classList.contains("row-action-form")) {
    event.preventDefault();
    const action = form.dataset.run || "deploy";
    const deploymentId = form.dataset.deploymentId;
    const run = async () => {
      await runModuleAction("stacks", action, {
        deploymentId,
        hostId: form.dataset.hostId || "",
      });
      // A mutating run changes what discovery would report; refresh it instead of
      // waiting for the next collector interval.
      await runModuleAction("stacks", "discover");
    };
    if (deploymentId && (action === "deploy" || action === "down")) {
      await withItemActivity(deploymentActivityKey(deploymentId), action === "down" ? "Stopping..." : "Deploying...", run);
    } else {
      await run();
    }
  } else if (form.classList.contains("borg-entry-form")) {
    event.preventDefault();
    const f = new FormData(form);
    const type = String(f.get("type") || "monitor");
    const input = {
      repoId: form.dataset.id || "",
      type,
      name: String(f.get("name") || "").trim(),
      staleHours: Number(f.get("staleHours") || 0),
    };
    if (type === "monitor") {
      input.hostId = String(f.get("hostId") || "");
      input.path = String(f.get("path") || "").trim();
    } else {
      Object.assign(input, {
        sourceHostId: String(f.get("sourceHostId") || ""),
        destinationHostId: String(f.get("destinationHostId") || ""),
        sourcePaths: String(f.get("sourcePaths") || ""),
        excludePatterns: String(f.get("excludePatterns") || ""),
        repositoryPath: String(f.get("repositoryPath") || "").trim(),
        schedule: String(f.get("schedule") || "").trim(),
        encryption: String(f.get("encryption") || ""),
        compression: String(f.get("compression") || "").trim(),
        keepDaily: Number(f.get("keepDaily") || 0),
        keepWeekly: Number(f.get("keepWeekly") || 0),
        keepMonthly: Number(f.get("keepMonthly") || 0),
        compact: f.get("compact") === "on",
        disabled: f.get("disabled") === "on",
      });
    }
    const run = await runModuleAction("borg", "save-repo", input);
    if (!run) {
      const error = modState("borg").error;
      if (error) toast(error, "error");
      return;
    }
    closeModal();
    if (run.result && run.result.entry) modUi("borg").selected = run.result.entry.id;
    modUi("borg").runResult = null;
    toast("Entry saved");
    await loadAll();
    renderPage();
  } else if (form.classList.contains("borg-passphrase-form")) {
    event.preventDefault();
    const value = String(new FormData(form).get("passphrase") || "");
    if (!value) {
      toast("Enter a passphrase", "error");
      return;
    }
    const run = await runModuleAction("borg", "save-passphrase", { repoId: form.dataset.repo, passphrase: value });
    if (!run) {
      const error = modState("borg").error;
      if (error) toast(error, "error");
      return;
    }
    toast("Passphrase stored");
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
      if ((a.preview.inlineKeys || 0) > 0 && a.externalize !== false) {
        const ok = await confirmModal({
          title: "Move inline keys",
          message: "Move inline private keys to <span class=\"mono\">/etc/wireguard/&lt;iface&gt;.key</span> on each host?",
          detail: "The key stays on the host and is never sent to the controller.",
          confirmLabel: "Move keys",
        });
        if (!ok) return;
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
    localStorage.setItem("metronome.token", value);
    await loadAll();
    if (!state.unauthorized) toast("Token updated");
  } else if (form.id === "login-form") {
    event.preventDefault();
    const value = el("login-token").value.trim();
    if (!value) {
      toast("Enter a token", "error");
      return;
    }
    localStorage.setItem("metronome.token", value);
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
  if (event.target.matches("[data-container-log-tail]")) {
    const ui = modUi("stacks");
    if (ui.containerStream) {
      ui.containerLogTail = Number(event.target.value) || 200;
      ui.containerStream.tail = ui.containerLogTail;
      restartContainerStream();
    }
    return;
  }
  if (event.target.matches("[data-borg-type]")) {
    toggleBorgFields(event.target.closest(".borg-entry-form"));
    return;
  }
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
    localStorage.setItem("metronome.wgTopology", modUi("wireguard").topology);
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
  if (event.target.matches("[data-container-filter]")) {
    modUi("stacks").containerFilter = event.target.value;
    updateContainerList();
    return;
  }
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
