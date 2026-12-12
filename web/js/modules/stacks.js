import { state, modState, modUi } from "../state.js";
import { asArray, esc, timeAgo } from "../util.js";
import { section, driftRow, driftList } from "../layout.js";
import { openModal, closeModal } from "../modal.js";
import { api } from "../api.js";

const SYSTEM_NETWORKS = new Set(["bridge", "host", "none", "podman"]);
const DEPLOYMENT_TABS = [
  ["overview", "Overview"],
  ["config", "Configurations"],
  ["networks", "Networks"],
  ["volumes", "Volumes"],
  ["settings", "Settings"],
];

export function viewStacks() {
  const ms = modState("stacks");
  const ui = modUi("stacks");
  if (!ui.tab) ui.tab = "overview";
  const tabs = DEPLOYMENT_TABS
    .map(([id, label]) => `<button class="subtab ${ui.tab === id ? "active" : ""}" type="button" data-action="container-tab" data-tab="${id}">${label}</button>`)
    .join("");
  const updated = ms.updatedAt ? `<p class="muted small container-updated">Updated ${esc(timeAgo(ms.updatedAt))}</p>` : "";
  const warn = ms.error ? `<div class="warnbox">${esc(ms.error)}</div>` : "";
  let body;
  if (ui.tab === "config") body = configView(ms);
  else if (ui.tab === "networks") body = resourceView("network", ms);
  else if (ui.tab === "volumes") body = resourceView("volume", ms);
  else if (ui.tab === "settings") body = settingsView(ms);
  else body = overviewView(ui, ms);
  return `<div class="subtabs">${tabs}</div>${updated}${warn}${body}`;
}

/* ---------------- Overview ---------------- */

function overviewView(ui, ms) {
  const deployments = asArray(state.containers.deployments);
  const rows = deployments.length
    ? deployments.map((dep) => deploymentRow(dep, ms)).join("")
    : `<p class="empty small">No stacks yet. Deploy one to get started.</p>`;
  const main = section("Deployments", `<p class="hint">Live projects on each target host. Change a deployment and choose Save &amp; redeploy to apply it; Stop keeps volumes.</p>
    ${runProgress(ui)}
    ${runResult(ui)}
    <div class="deployment-list">${rows}</div>
    ${unmanagedSection(ms)}`, {
    action: `<button class="btn primary" type="button" data-action="container-deployment-new">Deploy new</button>`,
  });
  return scanErrorNotice(ms) + driftNotice(ms) + main;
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
  return `<div class="deployment-row">
    <div class="grow">
      <div class="deployment-title">
        <span class="strong">${esc(dep.name)}</span>
        <span class="tag mono">${esc(dep.templateName || dep.template || "template")}</span>
        <span class="pill ${status.tone}">${esc(status.overall)}</span>
      </div>
      <div class="muted small">${esc(targetSummary(dep.targets))} &middot; ${envs.length ? envs.map(esc).join(", ") : "no env files"}</div>
      <div class="deployment-hosts">${chips}</div>
    </div>
    <div class="action-row">
      ${runForm("down", dep.id, "Stop", "xs ghost", ms.loading || !canRun)}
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
  if (!ms.loading && states.some((s) => s.state === "missing")) return { overall: "drifted", tone: "down", hosts: states };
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

// Drift is a missing Compose project on a reachable target. A project that is
// present but stopped or unhealthy is not drift.
function driftNotice(ms) {
  const deployments = asArray(state.containers.deployments);
  if (!ms.data || ms.loading || !deployments.length) return "";
  const discovery = new Map(asArray(ms.data.hosts).map((h) => [h.hostId, h]));
  const hosts = hostMap();
  const rows = [];
  let missingTotal = 0;
  let presentTotal = 0;
  let uncheckedTotal = 0;
  for (const dep of deployments) {
    const missing = [];
    const unchecked = [];
    for (const hostId of asArray(dep.hostIds)) {
      const found = projectState(discovery.get(hostId), dep.id);
      if (found.state === "missing") missing.push(hostId);
      else if (found.state === "present") presentTotal += 1;
      else unchecked.push(hostId);
    }
    uncheckedTotal += unchecked.length;
    if (!missing.length) continue;
    missingTotal += missing.length;
    const names = (ids) => ids.map((id) => hosts.get(id)?.name || id).join(", ");
    const detail = `missing on ${names(missing)}${unchecked.length ? ` · not checked: ${names(unchecked)}` : ""}`;
    const action = `<button class="btn xs primary" type="button" data-action="container-deployment-redeploy" data-id="${esc(dep.id)}" ${ms.loading ? "disabled" : ""}>Re-deploy broken</button>`;
    rows.push(driftRow({ label: dep.name, tag: "not deployed", detail, actions: action }));
  }
  if (rows.length) {
    const hint = `${missingTotal} host${missingTotal === 1 ? "" : "s"} missing the Compose project. Stopped or unhealthy containers are not drift.`;
    return driftList(rows, { hint });
  }
  // Only claim everything is present when at least one target was checked.
  if (presentTotal && !uncheckedTotal) return driftList(rows, { empty: "Deployments are present on their target hosts." });
  if (presentTotal) return driftList(rows, { empty: `No drift found; ${uncheckedTotal} host${uncheckedTotal === 1 ? " was" : "s were"} not checked.` });
  return "";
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

/* ---------------- Configurations ---------------- */

function configView(ms) {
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
    ${section("Templates", `<p class="hint">Compose files. A deployment picks one template and adds env files.</p><div class="config-list">${tRows}</div>`, {
      action: `<button class="btn primary" type="button" data-action="container-template-new">New template</button>`,
    })}
    ${section("Env files", `<p class="hint">Shared, user-named files. A deployment selects which ones to apply; later files win.</p><div class="config-list">${eRows}</div>`, {
      action: `<button class="btn primary" type="button" data-action="container-env-new">New env file</button>`,
    })}
  </div>${ms.data && ms.data.compose ? `<p class="hint">Compose client: <span class="mono">${esc(ms.data.compose)}</span></p>` : ""}`;
}

/* ---------------- Settings ---------------- */

function settingsView(ms) {
  const compose = ms.data && ms.data.compose;
  const discovery = section(
    "Discovery",
    `<p class="hint">Hosts are scanned automatically when this page opens, after a change, and every five minutes. The controller runs Compose locally against each host's daemon socket over SSH.</p>
    <div class="list">
      <div class="list-row"><div class="grow muted">Compose client</div><div class="mono">${esc(compose || "not detected")}</div></div>
      <div class="list-row"><div class="grow muted">Secrets</div><div>Attached to env files under Configurations</div></div>
    </div>`
  );
  return discovery;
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

function runProgress(ui) {
  if (ui.running === "deploy") return `<div class="stack-run-result"><div class="muted small">Deploying to the selected hosts…</div></div>`;
  if (ui.running === "down") return `<div class="stack-run-result"><div class="muted small">Stopping on the selected hosts…</div></div>`;
  return "";
}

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

function placeholder(name) {
  return "${" + name + "}";
}

function hostMap() {
  return new Map(asArray(state.hosts).map((h) => [h.id, h]));
}

function hostById(id) {
  return asArray(state.hosts).find((h) => h.id === id) || null;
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

function targetLabel(target) {
  if (target.type === "group") return `group:${target.name}`;
  const host = hostById(target.id);
  return host ? host.name : target.id;
}

function targetSummary(targets) {
  const labels = asArray(targets).map(targetLabel);
  if (!labels.length) return "no targets";
  return labels.slice(0, 3).join(", ") + (labels.length > 3 ? ` +${labels.length - 3}` : "");
}
