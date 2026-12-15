import { state, modState, modUi } from "../state.js";
import { asArray, esc, timeAgo, fmtBytes } from "../util.js";
import { section, panel, panelEmpty, splitList } from "../layout.js";
import { openModal, closeModal, modalOpen } from "../modal.js";
import { api, apiStream } from "../api.js";

const SYSTEM_NETWORKS = new Set(["bridge", "host", "none", "podman"]);
const DEPLOYMENT_TABS = [
  ["overview", "Overview"],
  ["containers", "Containers"],
  ["images", "Images"],
  ["config", "Configurations"],
  ["networks", "Networks"],
  ["volumes", "Volumes"],
  ["settings", "Settings"],
];

export function viewStacks() {
  syncContainerStreams();
  syncContainerModals();
  const ms = modState("stacks");
  const ui = modUi("stacks");
  if (!ui.tab) ui.tab = "overview";
  const tabs = DEPLOYMENT_TABS
    .map(([id, label]) => `<button class="subtab ${ui.tab === id ? "active" : ""}" type="button" data-action="container-tab" data-tab="${id}">${label}</button>`)
    .join("");
  const updated = ms.updatedAt ? `<p class="muted small">Updated ${esc(timeAgo(ms.updatedAt))}</p>` : "";
  const warn = ms.error ? `<div class="warnbox">${esc(ms.error)}</div>` : "";
  let body;
  if (ui.tab === "config") body = configView();
  else if (ui.tab === "containers") body = containersView(ms);
  else if (ui.tab === "images") body = imagesView(ms);
  else if (ui.tab === "networks") body = resourceView("network", ms);
  else if (ui.tab === "volumes") body = resourceView("volume", ms);
  else if (ui.tab === "settings") body = settingsView(ms);
  else body = overviewView(ms);
  return `<div class="subtabs">${tabs}</div>${updated}${warn}${body}`;
}

/* ---------------- Overview ---------------- */

function overviewView(ms) {
  const ui = modUi("stacks");
  const deployments = asArray(state.containers.deployments);
  const rows = deployments.length
    ? deployments.map((dep) => deploymentRow(dep, ms)).join("")
    : `<p class="empty small">No stacks yet. Deploy one to get started.</p>`;
  const main = section("Deployments", `<p class="hint">Live projects on each target host. Change a deployment and choose Save &amp; redeploy to apply it; Stop keeps volumes.</p>
    ${inlineOperationSlot()}
    ${runResult(ui)}
    <div class="deployment-list">${rows}</div>
    ${unmanagedSection(ms)}`, {
    action: `<button class="btn primary" type="button" data-action="container-deployment-new">Deploy new</button>`,
  });
  return scanErrorNotice(ms) + main;
}

function scanErrorNotice(ms) {
  if (!ms.data) return "";
  const rows = asArray(ms.data.hosts)
    .filter((h) => h && h.error)
    .map((h) => `<div class="kv"><span>${esc(h.hostName || h.hostId)}</span><span class="bad small">${esc(h.error)}</span></div>`);
  if (!rows.length) return "";
  return section("Scan errors", `<p class="hint">These hosts could not be read. Their deployments show as error until a scan succeeds.</p>${rows.join("")}`);
}

function deploymentRow(dep, ms) {
  const status = deploymentStatus(dep, ms);
  const hosts = hostMap();
  const chips = status.hosts.length
    ? status.hosts.map((s) => {
        const host = hosts.get(s.hostId);
        return `<span class="pill ${s.tone}" title="${esc(s.detail || s.label)}">${esc(host ? host.name : s.hostId)}</span>`;
      }).join(" ")
    : `<span class="muted small">no targets</span>`;
  const envs = asArray(dep.envFiles);
  const canRun = asArray(dep.hostIds).length > 0;
  const drifted = status.overall === "Drifted";
  return `<div class="deployment-row">
    <div class="grow">
      <div class="deployment-title">
        <span class="strong">${esc(dep.name)}</span>
        <span class="tag mono">${esc(dep.templateName || dep.template || "template")}</span>
        <span class="pill ${status.tone}">${esc(status.overall)}</span>
      </div>
      <div class="muted small">${envs.length ? `env: ${envs.map(esc).join(", ")}` : "no env files"}</div>
      <div class="deployment-hosts">${chips}</div>
    </div>
    <div class="action-row">
      ${runForm("down", dep.id, "Stop", "xs ghost", ms.loading || !canRun)}
      ${drifted ? `<button class="btn xs primary" type="button" data-action="container-deployment-redeploy" data-id="${esc(dep.id)}" ${ms.loading ? "disabled" : ""} title="Re-deploy to fix missing hosts">Fix</button>` : ""}
      <button class="btn xs" type="button" data-action="container-deployment-containers" data-id="${esc(dep.id)}">Manage containers</button>
      <button class="btn xs" type="button" data-action="container-deployment-edit" data-id="${esc(dep.id)}">Edit</button>
      <button class="btn xs danger" type="button" data-action="container-deployment-delete" data-id="${esc(dep.id)}">Delete</button>
    </div>
  </div>`;
}

function unmanagedSection(ms) {
  const known = new Set(asArray(state.containers.deployments).map((d) => d.id));
  const rows = [];
  for (const scan of asArray(ms.data && ms.data.hosts)) {
    for (const project of asArray(scan.projects)) {
      if (!project || known.has(project.name)) continue;
      rows.push({ host: scan.hostName, name: project.name, status: project.status });
    }
  }
  if (!rows.length) return "";
  const list = rows.map((r) => `<div class="kv"><span class="mono">${esc(r.name)}</span><span class="muted small">${esc(r.host)} &middot; ${esc(r.status || "unknown")}</span></div>`).join("");
  return `<div class="stack-block container-unmanaged"><div class="strong small">Other projects on these hosts</div>
    <p class="hint">Found on the daemons but not managed by a deployment here.</p>${list}</div>`;
}

function projectState(scan, projectId) {
  if (!scan) return { state: "unscanned" };
  if (scan.error) return { state: "unreachable", detail: scan.error };
  if (!scan.socket) return { state: "no-socket", detail: "no daemon socket" };
  const project = asArray(scan.projects).find((p) => p && p.name === projectId);
  return project ? { state: "present", project } : { state: "missing" };
}

function deploymentStatus(dep, ms) {
  const discovery = new Map(asArray(ms.data && ms.data.hosts).map((h) => [h.hostId, h]));
  const states = asArray(dep.hostIds).map((hostId) => {
    const found = projectState(discovery.get(hostId), dep.id);
    if (found.state === "unscanned") return { hostId, state: found.state, label: "not scanned", tone: "unknown" };
    if (found.state === "unreachable") return { hostId, state: found.state, label: "error", detail: found.detail, tone: "down" };
    if (found.state === "no-socket") return { hostId, state: found.state, label: found.detail, detail: found.detail, tone: "down" };
    if (found.state === "missing") return { hostId, state: found.state, label: "not deployed", detail: "Compose project is missing", tone: "unknown" };
    const running = /running/i.test(found.project.status || "");
    return { hostId, state: found.state, label: running ? "running" : "stopped", detail: found.project.status, tone: running ? "up" : "unknown" };
  });
  // A project missing on any reachable target is drift, even if the others run.
  // Skip it while a deploy or scan is in flight so the row does not flicker.
  if (!ms.loading && states.some((s) => s.state === "missing")) return { overall: "Drifted", tone: "down", hosts: states };
  let overall = "not deployed";
  let tone = "unknown";
  if (states.some((s) => s.tone === "up")) {
    overall = "running";
    tone = "up";
  } else if (states.some((s) => s.label === "stopped")) {
    overall = "stopped";
  } else if (states.some((s) => s.tone === "down")) {
    overall = "error";
    tone = "down";
  }
  return { overall, tone, hosts: states };
}


function resourceView(kind, ms) {
  const resources = asArray(ms.data && ms.data.resources);
  const network = kind === "network";
  const intro = network
    ? "Networks reported by each host's daemon. Compose creates a project network automatically; these are for extra or shared networks."
    : "Volumes reported by each host's daemon. Stop and delete keep them; remove one here only when you mean to.";
  return `<p class="hint">${intro} The daemon refuses to delete one that is still in use.</p>` +
    resourceCard(kind, resources, network ? "networks" : "volumes", network ? "Add network" : "Add volume");
}

function resourceCard(kind, resources, key, addLabel) {
  const title = kind === "network" ? "Networks" : "Volumes";
  const blocks = resources
    .map((h) => {
      const items = asArray(h[key]).filter((item) => kind !== "network" || !SYSTEM_NETWORKS.has(String(item.name).toLowerCase()));
      if (!items.length && !h.error) return "";
      const rows = items
        .map(
          (item) => `<div class="resource-row">
            <div class="grow"><div class="mono small">${esc(item.name)}</div>${item.driver ? `<div class="muted small">${esc(item.driver)}</div>` : ""}</div>
            <button class="btn xs ghost" type="button" title="Delete ${esc(kind)}" data-action="container-resource-delete" data-kind="${esc(kind)}" data-host="${esc(h.hostId)}" data-name="${esc(item.name)}" data-id="${esc(item.id || "")}">Delete</button>
          </div>`
        )
        .join("");
      return `<div class="resource-host">
        <div class="strong small">${esc(h.hostName)}</div>
        ${rows || `<p class="muted small">No ${title.toLowerCase()}.</p>`}
        ${h.error ? `<div class="stack-inline-warn">${esc(h.error)}</div>` : ""}
      </div>`;
    })
    .join("");
  return section(title, blocks || `<p class="empty small">Scan a host to list ${title.toLowerCase()}.</p>`, {
    action: `<button class="btn xs" type="button" data-action="container-resource-add" data-kind="${esc(kind)}">${esc(addLabel)}</button>`,
  });
}

/* ---------------- Containers ---------------- */

function containersView(ms) {
  const resources = asArray(ms.data && ms.data.resources);
  const blocks = resources
    .map((h) => {
      const containers = asArray(h.containers);
      const rows = containers.map((c) => containerListItem(h, c)).join("");
      if (!containers.length && !h.error) {
        return `<div class="resource-host"><div class="strong small">${esc(h.hostName)}</div><p class="muted small">No containers.</p></div>`;
      }
      return `<div class="resource-host">
        <div class="strong small">${esc(h.hostName)}</div>
        ${rows ? `<div class="pick">${rows}</div>` : ""}
        ${h.error ? `<div class="stack-inline-warn">${esc(h.error)}</div>` : ""}
      </div>`;
    })
    .join("");
  const left = section("Containers", blocks || `<p class="empty small">Scan a host to list containers.</p>`, {
    note: "Select a container to start, stop, restart, or delete it.",
  });
  return splitList(left, containerDetail(ms, resources));
}

function containerItemHTML(host, c, opts = {}) {
  const { scope = "page", selected = false } = opts;
  const st = String(c.state || "unknown").toLowerCase();
  const tone = st === "running" ? "up" : st === "paused" || st === "restarting" ? "unknown" : "down";
  const project = c.project ? `project ${c.project}${c.service ? `/${c.service}` : ""}` : "standalone";
  return `<button class="pick-item ${selected ? "active" : ""}" type="button" data-container-scope="${esc(scope)}" data-container-host="${esc(host.hostId)}" data-container-id="${esc(c.id)}">
    <div class="disk-host-row-top"><span class="strong">${esc(c.name)}</span><span class="pill ${tone}">${esc(st)}</span></div>
    <div class="muted small mono container-ref">${esc(c.image || "")}</div>
    <div class="disk-host-row-meta small muted">${esc(c.status || st)} &middot; ${esc(project)}</div>
  </button>`;
}

function containerListItem(host, c) {
  const ui = modUi("stacks");
  const selected = ui.containerHost === host.hostId && ui.containerId === c.id;
  return containerItemHTML(host, c, { scope: "page", selected });
}

// containerListHTML is the shared container picker used inside modals: entries
// are grouped by host and select through the same data attributes as the page.
function containerListHTML(entries, opts = {}) {
  const { scope = "modal", selectedHost = "", selectedId = "", empty = `<p class="empty small">No containers.</p>` } = opts;
  const groups = new Map();
  for (const entry of entries) {
    if (!entry || !entry.container) continue;
    if (!groups.has(entry.hostId)) groups.set(entry.hostId, { hostId: entry.hostId, hostName: entry.hostName, containers: [] });
    groups.get(entry.hostId).containers.push(entry.container);
  }
  if (!groups.size) return empty;
  return [...groups.values()].map((group) => `<div class="resource-host">
      <div class="strong small">${esc(group.hostName || group.hostId)}</div>
      <div class="pick">${group.containers.map((c) => containerItemHTML(group, c, { scope, selected: selectedHost === group.hostId && selectedId === c.id })).join("")}</div>
    </div>`).join("");
}

function containerDetailHTML(host, c, opts = {}) {
  const { scope = "page" } = opts;
  const st = String(c.state || "unknown").toLowerCase();
  const tone = st === "running" ? "up" : st === "paused" || st === "restarting" ? "unknown" : "down";
  const running = st === "running" || st === "restarting";
  const stopped = st === "exited" || st === "created" || st === "dead";
  const project = c.project || "";
  const projectDetail = project
    ? `<span class="tag">${esc(project)}${c.service ? ` / ${esc(c.service)}` : ""}</span>`
    : `<span class="muted">standalone</span>`;
  const created = c.created ? timeAgo(new Date(c.created * 1000).toISOString()) : "";
  const attrs = `data-host="${esc(host.hostId)}" data-id="${esc(c.id)}" data-name="${esc(c.name)}" data-scope="${esc(scope)}"`;
  const actions = `<div class="action-row">
    <button class="btn xs" type="button" data-action="container-action" data-op="start" ${attrs} ${running ? "disabled" : ""}>Start</button>
    <button class="btn xs" type="button" data-action="container-action" data-op="stop" ${attrs} ${stopped ? "disabled" : ""}>Stop</button>
    <button class="btn xs" type="button" data-action="container-action" data-op="restart" ${attrs} ${stopped ? "disabled" : ""}>Restart</button>
    <button class="btn xs danger" type="button" data-action="container-action" data-op="delete" ${attrs} ${project ? `disabled title="Part of Compose project ${esc(project)}"` : ""}>Delete</button>
  </div>`;
  const note = project
    ? `<p class="hint">This container belongs to Compose project <span class="mono">${esc(project)}</span>. Delete it from its deployment instead; deletion here is limited to standalone containers.</p>`
    : `<p class="hint">Delete removes this container only. Its image and volumes are kept.</p>`;
  return panel(`<div class="panel-head">
      <div class="grow">
        <div class="panel-title">${esc(c.name)}</div>
        <div class="muted small">${esc(host.hostName)}${c.status ? ` &middot; ${esc(c.status)}` : ""}</div>
      </div>
      <span class="pill ${tone}">${esc(st)}</span>
    </div>
    <div class="kv"><span>Container ID</span><span class="mono">${esc(c.id)}</span></div>
    <div class="kv"><span>Image</span><span class="mono">${esc(c.image || "unknown")}</span></div>
    <div class="kv"><span>Project</span><span>${projectDetail}</span></div>
    ${created ? `<div class="kv"><span>Created</span><span>${esc(created)}</span></div>` : ""}
    ${actions}${note}${containerLogsHTML(host, c)}`);
}

function containerDetail(ms, resources) {
  const ui = modUi("stacks");
  if (!ui.containerHost || !ui.containerId) {
    return panelEmpty("Select a container to manage it.", "Containers in a Compose project cannot be deleted here; remove them from their deployment.");
  }
  const host = resources.find((h) => h.hostId === ui.containerHost);
  const c = host && asArray(host.containers).find((item) => item.id === ui.containerId);
  if (!host || !c) return panelEmpty("Container not found.", "Run a scan to refresh the list.");
  return containerDetailHTML(host, c, { scope: "page" });
}

/* ---------------- Manage containers & logs ---------------- */

function deploymentContainerEntries(dep, ms) {
  const hostIds = new Set(asArray(dep.hostIds));
  const out = [];
  for (const host of asArray(ms.data && ms.data.resources)) {
    if (!host || !hostIds.has(host.hostId)) continue;
    for (const c of asArray(host.containers)) {
      if (c && c.project === dep.id) out.push({ hostId: host.hostId, hostName: host.hostName, container: c });
    }
  }
  return out;
}

function manageModalBody(ui) {
  const m = ui.containerModal;
  if (!m) return "";
  const dep = asArray(state.containers.deployments).find((d) => d.id === m.deploymentId);
  if (!dep) {
    return `<p class="muted">Deployment not found.</p><div class="modal-actions"><button class="btn ghost" type="button" data-modal-close>Close</button></div>`;
  }
  const ms = modState("stacks");
  const entries = deploymentContainerEntries(dep, ms);
  const selected = entries.find((e) => e.hostId === m.hostId && e.container.id === m.containerId);
  const list = containerListHTML(entries, {
    scope: "modal",
    selectedHost: m.hostId,
    selectedId: m.containerId,
    empty: `<p class="empty small">No containers reported for this stack yet.${ms.loading ? " Scanning..." : " Try Rescan."}</p>`,
  });
  const detail = selected
    ? containerDetailHTML({ hostId: selected.hostId, hostName: selected.hostName }, selected.container, { scope: "modal" })
    : panelEmpty("Select a container to manage it.", "Containers are matched to this stack by Compose project name on its target hosts.");
  const hosts = asArray(dep.hostIds).length;
  return `<div class="container-modal-head">
      <div class="grow"><div class="strong">${esc(dep.name)}</div><div class="muted small">${entries.length} container${entries.length === 1 ? "" : "s"} on ${hosts} host${hosts === 1 ? "" : "s"}</div></div>
      <button class="btn xs ghost" type="button" data-action="container-manager-refresh" ${ms.loading ? "disabled" : ""}>Rescan</button>
    </div>
    <div class="container-manager">
      <div class="container-manager-list">${list}</div>
      <div class="container-manager-detail">${detail}</div>
    </div>
    <div class="modal-actions"><button class="btn ghost" type="button" data-modal-close>Close</button></div>`;
}

function logTailOptions(selected) {
  return [100, 200, 500, 1000]
    .map((n) => `<option value="${n}"${n === selected ? " selected" : ""}>${n} lines</option>`)
    .join("");
}

const MAX_CONTAINER_LOG_CHARS = 300000;

function streamContentHTML(stream) {
  if (stream.error && !stream.text) return `<div class="warnbox">${esc(stream.error)}</div>`;
  if (!stream.text && stream.done) return `<p class="muted small">No output.</p>`;
  const pre = `<pre class="log-view" data-container-log-view>${esc(stream.text)}</pre>`;
  return stream.error ? `${pre}<div class="warnbox">${esc(stream.error)}</div>` : pre;
}

function containerLogsHTML(host, c) {
  const ui = modUi("stacks");
  const stream = ui.containerStream;
  if (!stream || stream.hostId !== host.hostId || stream.containerId !== c.id) {
    return `<div class="container-logs">
      <div class="log-toolbar"><div class="log-title"><span class="strong small">Logs</span></div></div>
      <p class="muted small">Select the container to stream its logs.</p>
    </div>`;
  }
  let status = "Connecting...";
  if (!stream.loading) {
    if (stream.streaming) status = "Live";
    else if (stream.error) status = "Stream error";
    else if (stream.done) status = "Stream ended";
  }
  return `<div class="container-logs">
    <div class="log-toolbar">
      <div class="log-title"><span class="strong small">Logs</span><span class="muted small" data-container-log-status>${esc(status)}</span></div>
      <div class="log-controls">
        <label class="log-tail">Tail<select data-container-log-tail>${logTailOptions(stream.tail)}</select></label>
        <button class="btn xs ghost" type="button" data-action="container-logs-refresh">${stream.streaming || stream.loading ? "Restart" : "Reconnect"}</button>
      </div>
    </div>
    <div data-container-log-output>${streamContentHTML(stream)}</div>
  </div>`;
}

function findLogNode(selector) {
  return document.querySelector(`#modal-root ${selector}`) || document.querySelector(selector);
}

function setLogStatus(text) {
  const node = findLogNode("[data-container-log-status]");
  if (node) node.textContent = text;
}

function renderStreamEnd(stream, status) {
  setLogStatus(status);
  const output = findLogNode("[data-container-log-output]");
  if (output) output.innerHTML = streamContentHTML(stream);
}

function stopContainerStream(stream = modUi("stacks").containerStream) {
  if (!stream) return;
  const controller = stream.controller;
  stream.controller = null;
  if (!controller) return;
  try {
    controller.abort();
  } catch {
    // Already aborted or closed.
  }
}

export function resetContainerStream(stream = modUi("stacks").containerStream) {
  if (!stream) return;
  stopContainerStream(stream);
  stream.text = "";
  stream.loading = true;
  stream.streaming = false;
  stream.done = false;
  stream.error = null;
  stream.truncated = false;
  stream.controller = null;
}

export async function startContainerStream(stream) {
  if (!stream) return;
  const ui = modUi("stacks");
  const controller = new AbortController();
  stream.controller = controller;
  const query = new URLSearchParams({
    hostId: stream.hostId,
    id: stream.containerId,
    tail: String(stream.tail || 200),
    follow: "1",
  });
  const current = () => ui.containerStream === stream;
  const scrollBottom = () => {
    const pre = findLogNode("[data-container-log-view]");
    if (pre) pre.scrollTop = pre.scrollHeight;
  };
  try {
    await apiStream(`/api/stacks/resources/containers/logs?${query.toString()}`, {
      signal: controller.signal,
      onEvent(event) {
        if (!current() || stream.controller !== controller) return;
        if (event.streaming) {
          stream.loading = false;
          stream.streaming = true;
          setLogStatus("Live");
          setTimeout(scrollBottom, 0);
          return;
        }
        if (typeof event.text === "string" && event.text) {
          const pre = findLogNode("[data-container-log-view]");
          const nearBottom = pre ? pre.scrollHeight - pre.scrollTop - pre.clientHeight < 48 : true;
          stream.loading = false;
          stream.streaming = true;
          stream.text += event.text;
          if (stream.text.length > MAX_CONTAINER_LOG_CHARS) {
            stream.text = "[earlier output hidden]\n" + stream.text.slice(-MAX_CONTAINER_LOG_CHARS);
            stream.truncated = true;
            if (pre) pre.textContent = stream.text;
          } else if (pre) {
            pre.appendChild(document.createTextNode(event.text));
          }
          if (pre && nearBottom) pre.scrollTop = pre.scrollHeight;
          return;
        }
        if (event.error) {
          stream.loading = false;
          stream.streaming = false;
          stream.done = false;
          stream.error = String(event.error);
          stream.controller = null;
          renderStreamEnd(stream, "Stream error");
          return;
        }
        if (event.done) {
          stream.loading = false;
          stream.streaming = false;
          stream.done = true;
          stream.controller = null;
          renderStreamEnd(stream, "Stream ended");
        }
      },
    });
    if (!current() || stream.controller !== controller) return;
    if (!stream.done && !stream.error) {
      stream.loading = false;
      stream.streaming = false;
      stream.done = true;
      stream.controller = null;
      renderStreamEnd(stream, "Stream ended");
    }
  } catch (err) {
    if (controller.signal.aborted || !current() || stream.controller !== controller) return;
    stream.loading = false;
    stream.streaming = false;
    stream.done = false;
    stream.error = err && err.message ? err.message : "log stream failed";
    if (err && err.code === "unauthorized") stream.error = "Unauthorized. Check METRONOME_TOKEN.";
    stream.controller = null;
    renderStreamEnd(stream, "Stream error");
  }
}

function activeContainerSelection() {
  const ui = modUi("stacks");
  const ms = modState("stacks");
  if (ui.containerModal) {
    const m = ui.containerModal;
    if (!m.hostId || !m.containerId) return null;
    const dep = asArray(state.containers.deployments).find((d) => d.id === m.deploymentId);
    if (!dep) return null;
    const entry = deploymentContainerEntries(dep, ms).find((e) => e.hostId === m.hostId && e.container.id === m.containerId);
    if (!entry) return null;
    return { hostId: entry.hostId, hostName: entry.hostName, containerId: entry.container.id, name: entry.container.name };
  }
  if (ui.tab !== "containers" || !ui.containerHost || !ui.containerId) return null;
  const host = asArray(ms.data && ms.data.resources).find((h) => h && h.hostId === ui.containerHost);
  const c = host && asArray(host.containers).find((item) => item && item.id === ui.containerId);
  if (!host || !c) return null;
  return { hostId: host.hostId, hostName: host.hostName, containerId: c.id, name: c.name };
}

function syncContainerStreams() {
  const ui = modUi("stacks");
  const active = activeContainerSelection();
  const current = ui.containerStream;
  if (!active) {
    if (current) {
      stopContainerStream(current);
      ui.containerStream = null;
    }
    return;
  }
  if (current && current.hostId === active.hostId && current.containerId === active.containerId) return;
  if (current) stopContainerStream(current);
  const stream = {
    hostId: active.hostId,
    containerId: active.containerId,
    name: active.name,
    hostName: active.hostName,
    tail: ui.containerLogTail || 200,
    text: "",
    loading: true,
    streaming: false,
    done: false,
    error: null,
    truncated: false,
    controller: null,
  };
  ui.containerStream = stream;
  startContainerStream(stream);
}

// syncContainerModals keeps the manage-containers shell matched to module UI
// state, so a scan or container action updates it while open.
function syncContainerModals() {
  const ui = modUi("stacks");
  if (!ui.containerModal) {
    if (modalOpen("container-manage")) closeModal();
    return;
  }
  const dep = asArray(state.containers.deployments).find((d) => d.id === ui.containerModal.deploymentId);
  if (!dep) {
    ui.containerModal = null;
    if (modalOpen("container-manage")) closeModal();
    return;
  }
  openModal({
    owner: "container-manage",
    title: "Manage containers",
    subtitle: `${dep.name} \u00b7 Compose project ${dep.id}`,
    body: manageModalBody(ui),
    size: "lg",
    onClose: () => {
      const stateUi = modUi("stacks");
      stateUi.containerModal = null;
      stopContainerStream(stateUi.containerStream);
      stateUi.containerStream = null;
    },
  });
}

/* ---------------- Images ---------------- */

function imagesView(ms) {
  const resources = asArray(ms.data && ms.data.resources);
  const blocks = resources
    .map((h) => {
      const images = asArray(h.images);
      const rows = images.map((img) => imageRow(h, img)).join("");
      const actions = `<div class="action-row">
        <button class="btn xs" type="button" data-action="container-image-pull" data-host="${esc(h.hostId)}">Pull image</button>
        <button class="btn xs ghost" type="button" data-action="container-image-prune" data-host="${esc(h.hostId)}">Prune unused</button>
      </div>`;
      return `<div class="resource-host">
        <div class="target-head"><div class="strong small">${esc(h.hostName)}</div>${actions}</div>
        ${rows || (!h.error ? `<p class="muted small">No images.</p>` : "")}
        ${h.error ? `<div class="stack-inline-warn">${esc(h.error)}</div>` : ""}
      </div>`;
    })
    .join("");
  return inlineOperationSlot() + `<p class="hint">Images reported by each host's daemon. Delete removes one image from that host; prune removes every image not used by a container.</p>` +
    section("Images", blocks || `<p class="empty small">Scan a host to list images.</p>`);
}

function imageRow(host, img) {
  const tags = asArray(img.repoTags);
  const label = tags.length ? tags.join(", ") : "(untagged)";
  const shortId = String(img.id || "").replace(/^sha256:/, "").slice(0, 12);
  const size = Number(img.size) > 0 ? fmtBytes(img.size) : "";
  const created = Number(img.created) > 0 ? timeAgo(new Date(Number(img.created) * 1000).toISOString()) : "";
  const used = Number(img.containers) > 0 ? ` &middot; used by ${esc(img.containers)} container${Number(img.containers) === 1 ? "" : "s"}` : "";
  const ref = tags.length ? tags[0] : img.id;
  return `<div class="resource-row">
    <div class="grow">
      <div class="mono small image-ref">${esc(label)}</div>
      <div class="muted small">${esc(shortId)}${size ? ` &middot; ${esc(size)}` : ""}${created ? ` &middot; ${esc(created)}` : ""}${used}</div>
    </div>
    <button class="btn xs ghost" type="button" title="Delete image" data-action="container-image-delete" data-host="${esc(host.hostId)}" data-image="${esc(ref)}" data-label="${esc(label)}">Delete</button>
  </div>`;
}

export function openImagePull(hostId = "") {
  const hosts = asArray(state.hosts);
  if (!hosts.length) {
    openModal({
      owner: "containers",
      title: "Pull image",
      subtitle: "No hosts yet.",
      body: `<p class="muted">Add a host first.</p><div class="modal-actions"><button class="btn ghost" type="button" data-modal-close>Close</button></div>`,
    });
    return;
  }
  const options = hosts
    .map((h) => `<option value="${esc(h.id)}" ${h.id === hostId ? "selected" : ""}>${esc(h.name)}</option>`)
    .join("");
  const body = `<form class="container-image-pull-form">
    <label>Host<select name="hostId" required>${options}</select></label>
    <label>Image<input name="image" required placeholder="nginx:latest" spellcheck="false"></label>
    <p class="hint">The host's daemon pulls the image. Progress appears in the header while it runs.</p>
    <div class="modal-actions">
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      <button class="btn primary" type="submit">Pull image</button>
    </div>
  </form>`;
  openModal({ owner: "containers", title: "Pull image", subtitle: "Pull an image onto one host.", body });
}

/* ---------------- Configurations ---------------- */

function configView() {
  const templates = asArray(state.containers.templates);
  const envs = asArray(state.containers.envFiles);
  const tRows = templates.length
    ? templates
        .map((t) => {
          const used = asArray(t.deployments);
          const size = t.compose ? `${t.compose.split("\n").length} lines` : "no Compose file";
          return `<div class="config-row">
            <div class="grow">
              <div class="strong">${esc(t.name)}</div>
              <div class="muted small">${used.length ? `used by ${used.length} deployment${used.length === 1 ? "" : "s"}` : "unused"} &middot; ${size}</div>
            </div>
            <div class="action-row">
              <button class="btn xs" type="button" data-action="container-template-edit" data-id="${esc(t.id)}">Edit</button>
              <button class="btn xs danger" type="button" data-action="container-template-delete" data-id="${esc(t.id)}">Delete</button>
            </div>
          </div>`;
        })
        .join("")
    : `<p class="empty small">No templates yet.</p>`;
  const eRows = envs.length
    ? envs
        .map((e) => {
          const used = asArray(e.deployments);
          const secrets = asArray(e.secrets).length;
          return `<div class="config-row">
            <div class="grow">
              <div class="strong mono">${esc(e.name)}</div>
              <div class="muted small">${esc(e.description || "no description")} &middot; ${used.length ? `used by ${used.length}` : "unused"} &middot; ${secrets} secret${secrets === 1 ? "" : "s"}${e.hasContent ? "" : " · empty"}</div>
            </div>
            <div class="action-row">
              <button class="btn xs" type="button" data-action="container-env-edit" data-name="${esc(e.name)}">Edit</button>
              <button class="btn xs danger" type="button" data-action="container-env-delete" data-name="${esc(e.name)}">Delete</button>
            </div>
          </div>`;
        })
        .join("")
    : `<p class="empty small">No env files yet.</p>`;
  return `<div class="config-grid">
    ${section("Templates", `<div class="config-list">${tRows}</div>`, {
      note: "Compose files. A deployment picks one template and adds env files.",
      action: `<button class="btn primary" type="button" data-action="container-template-new">New template</button>`,
    })}
    ${section("Env files", `<div class="config-list">${eRows}</div>`, {
      note: "Shared, user-named files. A deployment selects which ones to apply; later files win.",
      action: `<button class="btn primary" type="button" data-action="container-env-new">New env file</button>`,
    })}
  </div>`;
}

/* ---------------- Settings ---------------- */

function settingsView(ms) {
  const compose = ms.data && ms.data.compose;
  return section(
    "Discovery",
    `<div class="list">
      <div class="list-row"><div class="grow muted">Compose client</div><div class="mono">${esc(compose || "not detected")}</div></div>
    </div>`,
    { note: "Hosts are scanned automatically when this page opens, after a change, and every five minutes. The controller runs Compose locally against each host's daemon socket over SSH." }
  );
}

/* ---------------- Editors ---------------- */

export function openTemplateEditor(id) {
  const template = id ? asArray(state.containers.templates).find((t) => t.id === id) : null;
  const body = `<form class="container-template-form" data-id="${template ? esc(template.id) : ""}">
    <label>Name<input name="name" required value="${template ? esc(template.name) : ""}" placeholder="immich"></label>
    <p class="hint">The slug of the name becomes the template id. Renaming does not change deployments that use it.</p>
    <label>Compose file<textarea class="stack-compose" name="compose" spellcheck="false" placeholder="services:&#10;  web:&#10;    image: nginx">${esc(template ? template.compose : "")}</textarea></label>
    <p class="hint">Deployment env files are written beside this file under their own names and merged into <span class="mono">stack.env</span> and <span class="mono">.env</span> for <span class="mono">${esc(placeholder("VAR"))}</span> interpolation. Use <span class="mono">env_file: stack.env</span> to pass the merged set into a container.</p>
    <div class="modal-actions">
      ${template ? `<button class="btn danger stack-delete-away" type="button" data-action="container-template-delete" data-id="${esc(template.id)}">Delete</button>` : ""}
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      <button class="btn primary" type="submit">${template ? "Save template" : "Create template"}</button>
    </div>
  </form>`;
  openModal({ owner: "containers", title: template ? "Edit template" : "New template", subtitle: "A Compose file stored as a reusable template.", body, size: "lg" });
}

export async function openEnvEditor(name) {
  const existing = name ? asArray(state.containers.envFiles).find((e) => e.name === name) : null;
  let content = "";
  let secrets = [];
  if (existing) {
    const res = await api(`/api/stacks/envs/${encodeURIComponent(name)}`);
    content = typeof res.content === "string" ? res.content : "";
    secrets = asArray(res.secrets);
  }
  const body = `<form class="container-env-form" data-name="${existing ? esc(existing.name) : ""}">
    <div class="formgrid">
      <label>Name<input name="name" required value="${existing ? esc(existing.name) : ""}" placeholder="app.default.env"></label>
      <label>Description<input name="description" value="${existing ? esc(existing.description || "") : ""}" placeholder="Shared app values"></label>
    </div>
    <p class="hint">Names must end in <span class="mono">.env</span>. Renaming updates every deployment that uses this file.</p>
    <div class="stack-block">
      <div class="target-head"><span class="strong small">Secrets</span><span class="muted small">Injected into this file on deploy</span></div>
      <p class="hint">Values are encrypted in the vault and never stored in the file. A line in the content with the same name wins. Use different env files to give different hosts different values.</p>
      <div class="env-secret-list">${secrets.map(envSecretRowHTML).join("")}</div>
      <div><button class="btn xs" type="button" data-action="container-env-secret-add">Add secret</button></div>
    </div>
    <label>Content<textarea class="stack-env-content" name="content" spellcheck="false" placeholder="TZ=Etc/UTC">${esc(content)}</textarea></label>
    <div class="modal-actions">
      ${existing ? `<button class="btn danger stack-delete-away" type="button" data-action="container-env-delete" data-name="${esc(existing.name)}">Delete</button>` : ""}
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      <button class="btn primary" type="submit">${existing ? "Save env file" : "Create env file"}</button>
    </div>
  </form>`;
  openModal({ owner: "containers", title: existing ? "Edit env file" : "New env file", subtitle: "Shared by deployments; secrets ride along with the file.", body, size: "lg" });
}

export function openDeploymentEditor(id) {
  const deployment = id ? asArray(state.containers.deployments).find((d) => d.id === id) : null;
  const templates = asArray(state.containers.templates);
  if (!templates.length) {
    openModal({
      owner: "containers",
      title: "Deploy new",
      subtitle: "A template is required first.",
      body: `<p class="muted">Create a template under Configurations, then deploy it here.</p><div class="modal-actions"><button class="btn ghost" type="button" data-modal-close>Close</button></div>`,
    });
    return;
  }
  const templateOptions = templates
    .map((t) => `<option value="${esc(t.id)}" ${deployment && deployment.template === t.id ? "selected" : ""}>${esc(t.name)}${String(t.compose || "").trim() ? "" : " (no Compose file)"}</option>`)
    .join("");
  const selectedEnvs = new Set(asArray(deployment && deployment.envFiles));
  const envChecks = asArray(state.containers.envFiles)
    .map((e) => `<label class="check-row"><input type="checkbox" name="envFiles" value="${esc(e.name)}" ${selectedEnvs.has(e.name) ? "checked" : ""}><span class="mono">${esc(e.name)}</span>${e.hasContent ? "" : `<span class="tag">empty</span>`}</label>`)
    .join("");
  const groupChecks = groupNames()
    .map((name) => {
      const checked = hasTarget(deployment && deployment.targets, "group", name);
      return `<label class="target-chip${checked ? " on" : ""}"><input type="checkbox" name="targets" value="group:${esc(name)}" ${checked ? "checked" : ""}><span class="mono">${esc(name)}</span><small>${hostCountInGroup(name)}</small></label>`;
    })
    .join("");
  const hostChecks = asArray(state.hosts)
    .map((h) => {
      const checked = hasTarget(deployment && deployment.targets, "host", h.id);
      return `<label class="target-chip${checked ? " on" : ""}"><input type="checkbox" name="targets" value="host:${esc(h.id)}" ${checked ? "checked" : ""}><span>${esc(h.name)}</span></label>`;
    })
    .join("");
  const body = `<form class="container-deployment-form" data-id="${deployment ? esc(deployment.id) : ""}">
    <div class="formgrid">
      <label>Name<input name="name" required value="${deployment ? esc(deployment.name) : ""}" placeholder="Immich"></label>
      <label>Template<select name="template" required>${templateOptions}</select></label>
    </div>
    <div class="stack-block">
      <div class="target-head"><span class="strong small">Env files</span><span class="muted small">Applied in list order; later files win</span></div>
      <p class="hint">Selected files fill <span class="mono">${esc(placeholder("VAR"))}</span> interpolation automatically. Use <span class="mono">env_file: stack.env</span> in the template to pass the merged set into the container.</p>
      <div class="check-list">${envChecks || `<p class="muted small">No env files yet. Create one under Configurations.</p>`}</div>
      <p class="hint">Secrets are attached to env files. Edit an env file under Configurations to add them.</p>
    </div>
    <div class="stack-block">
      <div class="target-head"><span class="strong small">Deploy options</span><span class="muted small">Applies to every deploy</span></div>
      <label class="check-row"><input type="checkbox" name="pullAlways" ${deployment && deployment.pullAlways ? "checked" : ""}><span>Force re-pull images</span></label>
      <p class="hint">Adds <span class="mono">--pull always</span> to Compose, so a moved tag such as <span class="mono">:latest</span> is fetched again instead of reusing the host's local image.</p>
    </div>
    <div class="stack-block">
      <div class="target-head"><span class="strong small">Targets</span><span class="muted small">Each host runs its own Compose project</span></div>
      <p class="hint">Removing a host stops and removes the stack there after you confirm. Volumes are kept.</p>
      <div class="stack-subhead">Groups</div>
      <div class="target-chips">${groupChecks || `<p class="muted small">No groups.</p>`}</div>
      <div class="stack-subhead">Hosts</div>
      <div class="target-chips">${hostChecks || `<p class="muted small">No hosts yet.</p>`}</div>
    </div>
    <div class="modal-actions">
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      ${deployment ? `<button class="btn ghost" type="submit" value="save">Save only</button>` : ""}
      <button class="btn primary" type="submit" value="deploy">${deployment ? "Save &amp; redeploy" : "Deploy"}</button>
    </div>
  </form>`;
  openModal({
    owner: "containers",
    title: deployment ? "Edit deployment" : "Deploy new",
    subtitle: deployment ? "Redeploy applies the change to every target; Save only stores the config." : "Choose a template, env files, and targets. Deploy starts as soon as you confirm.",
    body,
    size: "lg",
  });
}

export function openResourceCreate(kind) {
  const hostOptions = asArray(state.hosts)
    .map((h) => `<option value="${esc(h.id)}">${esc(h.name)}</option>`)
    .join("");
  if (!hostOptions) {
    openModal({
      owner: "containers",
      title: kind === "network" ? "Add network" : "Add volume",
      subtitle: "No hosts yet.",
      body: `<p class="muted">Add a host first.</p><div class="modal-actions"><button class="btn ghost" type="button" data-modal-close>Close</button></div>`,
    });
    return;
  }
  const isNetwork = kind === "network";
  const body = `<form class="container-resource-form" data-kind="${esc(kind)}">
    <label>Host<select name="hostId" required>${hostOptions}</select></label>
    <label>Name<input name="name" required placeholder="${isNetwork ? "app_net" : "app_data"}"></label>
    ${isNetwork ? `<label>Driver<input name="driver" placeholder="bridge (default)"></label>` : ""}
    <div class="modal-actions">
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      <button class="btn primary" type="submit">${isNetwork ? "Create network" : "Create volume"}</button>
    </div>
  </form>`;
  openModal({ owner: "containers", title: isNetwork ? "Add network" : "Add volume", subtitle: "Created on one host's daemon.", body });
}

export function runForm(action, deploymentId, label, cls, loading) {
  return `<form class="stack-run-form" data-run="${esc(action)}" data-deployment-id="${esc(deploymentId)}">
    <button class="btn ${esc(cls)}" type="submit" ${loading ? "disabled" : ""}>${esc(label)}</button>
  </form>`;
}

/* ---------------- Env secrets ---------------- */

export function envSecretRowHTML(secret = {}) {
  return `<div class="env-secret-row" data-id="${esc(secret.id || "")}">
    <input data-field="name" value="${esc(secret.name || "")}" placeholder="DB_PASSWORD" aria-label="Secret name" spellcheck="false">
    <input data-field="description" value="${esc(secret.description || "")}" placeholder="Description" aria-label="Secret description">
    <input data-field="value" type="password" autocomplete="new-password" placeholder="${secret.hasValue ? "set - blank keeps it" : "value"}" aria-label="Secret value">
    <label class="checkline env-secret-clear"><input type="checkbox" data-field="clear"> Clear</label>
    <button class="btn xs ghost" type="button" data-action="container-env-secret-remove" title="Remove secret">&times;</button>
  </div>`;
}

/* ---------------- Helpers ---------------- */

function runResult(ui) {
  const result = ui.runResult;
  if (!result || !Array.isArray(result.hosts) || !result.hosts.length) return "";
  const verb = result.action === "down" ? "Stopped" : "Deployed";
  const rows = result.hosts
    .map((h) => `<div class="kv"><span>${esc(h.hostName)}</span><span class="${h.ok ? "muted" : "bad"}">${h.ok ? verb : esc(h.error || "failed")}</span></div>`)
    .join("");
  const warnings = [...new Set(result.hosts.flatMap((h) => asArray(h.envWarnings)))];
  return `<div class="stack-run-result">
    <div class="muted small">${verb} ${esc(result.name || result.deployment || "")}</div>
    ${rows}
    ${warnings.length ? `<p class="hint">Env keys overridden by a later file: ${warnings.map(esc).join(", ")}</p>` : ""}
  </div>`;
}

function inlineOperationSlot() {
  return `<div class="inline-op" data-op-inline="stacks" hidden></div>`;
}

function placeholder(name) {
  return "${" + name + "}";
}

function hostMap() {
  return new Map(asArray(state.hosts).map((h) => [h.id, h]));
}


function groupNames() {
  return [...new Set(asArray(state.hosts).map((h) => h.groupName).filter(Boolean))].sort();
}

function hostCountInGroup(name) {
  return asArray(state.hosts).filter((h) => h.groupName === name).length;
}

function hasTarget(targets, type, value) {
  return asArray(targets).some((t) => (type === "group" ? t.type === "group" && t.name === value : t.type === "host" && t.id === value));
}


