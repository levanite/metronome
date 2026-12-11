import { state, modState, modUi } from "../state.js";
import { asArray, esc, timeAgo } from "../util.js";
import { section, panel, panelEmpty, splitList } from "../layout.js";

function remoteDirFor(hostId) {
  const settings = state.stackSettings || {};
  const hostDirs = settings.hostDirs || {};
  return hostDirs[hostId] || settings.remoteDir || "/var/lib/homelab/stacks";
}

export function viewStacks(mod) {
  const ms = modState("stacks");
  const ui = modUi("stacks");
  const updated = ms.updatedAt ? ` · updated ${timeAgo(ms.updatedAt)}` : "";
  const error = ms.error ? `<div class="warnbox">${esc(ms.error)}</div>` : "";
  const header = section(mod.name, error, {
    cls: "stack-head",
    note: `One folder per stack: <span class="mono">compose.yaml</span> and its env files.${esc(updated)}`,
    action: `<div class="action-row"><button class="btn" type="button" data-action="stack-settings">Location</button><button class="btn primary" data-action="module-run" data-module="stacks" data-module-action="discover" ${ms.loading ? "disabled" : ""}>${ms.loading ? "Scanning..." : "Re-scan"}</button></div>`,
  });
  return header + splitList(stackList(ui), stackDetail(ui, ms));
}

function stackList(ui) {
  const stacks = asArray(state.stacks).slice().sort((a, b) => a.name.localeCompare(b.name));
  const rows = stacks.length
    ? stacks.map((s) => stackRow(s, ui)).join("")
    : `<p class="empty small">No stacks yet.</p>`;
  return section("Stacks", `<div class="pick">${rows}</div>`, {
    action: `<button class="btn xs primary" data-action="stack-new">New stack</button>`,
  });
}

function stackRow(s, ui) {
  const selected = s.id === ui.selected;
  const envCount = asArray(s.envFiles).length;
  const hostCount = asArray(s.hostIds).length;
  return `<button class="pick-item ${selected ? "active" : ""}" data-stack="${esc(s.id)}">
    <div class="disk-host-row-top">
      <span class="strong">${esc(s.name)}</span>
      <span class="muted small mono">${esc(s.projectName || s.id)}</span>
    </div>
    <div class="disk-host-row-sub small muted">${esc(targetSummary(s.targets))}</div>
    <div class="disk-host-row-meta small muted">${hostCount} host${hostCount === 1 ? "" : "s"} &middot; ${envCount} env</div>
  </button>`;
}

function stackDetail(ui, ms) {
  if (ui.editing === "settings") return settingsForm();
  if (ui.editing && ui.editing.startsWith("stack:")) return stackForm(ui);
  if (ui.editing && ui.editing.startsWith("env:")) return envForm(ui);
  if (ui.selectedEnv) return envPanel(ui);
  if (ui.selected) return stackPanel(ui, ms);
  return panelEmpty("Select a stack.", "A stack owns its Compose file and env files, and deploys to every assigned host and group.");
}

function stackForm(ui) {
  const editing = String(ui.editing || "").slice("stack:".length);
  const isNew = editing === "new";
  const s = isNew
    ? { name: "", compose: "", projectName: "", targets: [] }
    : stackById(editing);
  if (!s) return panelEmpty("Stack not found.");
  const title = isNew ? "New stack" : s.name;

  const groupChecks = groupNames().map((name) => `
    <label class="stack-check"><input type="checkbox" name="targets" value="group:${esc(name)}" ${hasTarget(s.targets, "group", name) ? "checked" : ""}>
      <span class="mono">${esc(name)}</span><span class="muted small">${hostCountInGroup(name)} host${hostCountInGroup(name) === 1 ? "" : "s"}</span>
    </label>`).join("");
  const hostChecks = asArray(state.hosts).map((h) => `
    <label class="stack-check"><input type="checkbox" name="targets" value="host:${esc(h.id)}" ${hasTarget(s.targets, "host", h.id) ? "checked" : ""}>
      <span>${esc(h.name)}</span>${h.groupName ? `<span class="tag">${esc(h.groupName)}</span>` : ""}
    </label>`).join("");

  return panel(`<div class="panel-head">
      <div class="grow">
        <div class="panel-title">${esc(title)}</div>
        <div class="muted small">The Compose file is written as <span class="mono">compose.yaml</span> beside a merged <span class="mono">.env</span>.</div>
      </div>
    </div>
    ${ui.formError ? `<div class="warnbox">${esc(ui.formError)}</div>` : ""}
    <form class="stack-form" data-stack-id="${isNew ? "" : esc(s.id)}">
      <div class="formgrid">
        <label>Name<input name="name" required value="${esc(s.name)}" placeholder="immich"></label>
        <label>Project name<input name="projectName" value="${esc(s.projectName || "")}" placeholder="${esc(isNew ? "derived from name" : s.id)}"></label>
      </div>
      <label>Compose file<textarea class="stack-compose" name="compose" spellcheck="false" placeholder="services:&#10;  web:&#10;    image: nginx">${esc(s.compose)}</textarea></label>
      <div class="stack-block">
        <div class="strong small">Assignments</div>
        <p class="hint">Deploy to every selected host and every host in a selected group.</p>
        <div class="stack-subhead">Groups</div>
        <div class="stack-checks">${groupChecks || `<p class="muted small">No groups.</p>`}</div>
        <div class="stack-subhead">Hosts</div>
        <div class="stack-checks">${hostChecks || `<p class="muted small">No hosts yet.</p>`}</div>
      </div>
      ${secretPlaceholders()}
      <div class="modal-actions stack-form-actions">
        <button class="btn ghost" type="button" data-action="stack-cancel">Cancel</button>
        <button class="btn primary" type="submit">${isNew ? "Create stack" : "Save stack"}</button>
      </div>
    </form>`);
}

function envForm(ui) {
  const parts = String(ui.editing || "").split(":");
  const stackId = parts[1] || "";
  const envName = parts[2] || "";
  const isNew = envName === "new";
  const stack = stackById(stackId);
  if (!stack) return panelEmpty("Stack not found.");
  const e = isNew ? { name: "", label: "", targets: [] } : envInStack(stack, envName);
  if (!e) return panelEmpty("Env file not found.");
  if (!isNew && ui.envLoading) {
    return panel(`<div class="panel-head"><div class="panel-title">${esc(e.name)}</div></div>
      <p class="muted">Loading env file...</p>
      <div class="modal-actions"><button class="btn ghost" type="button" data-action="stack-env-cancel">Cancel</button></div>`);
  }
  if (!isNew && ui.envError) {
    return panel(`<div class="panel-head"><div class="panel-title">${esc(e.name)}</div></div>
      <div class="warnbox">${esc(ui.envError)}</div>
      <div class="modal-actions"><button class="btn ghost" type="button" data-action="stack-env-cancel">Cancel</button></div>`);
  }

  const label = e.label || (e.name ? e.name.replace(/\.env$/i, "") : "");
  const stackHosts = new Set(asArray(stack.hostIds));
  const groupCovered = (name) => {
    const members = asArray(state.hosts).filter((h) => h.groupName === name);
    return members.length > 0 && members.every((h) => stackHosts.has(h.id));
  };
  const groupChecks = groupNames().map((name) => {
    const checked = hasTarget(e.targets, "group", name);
    const covered = groupCovered(name);
    const disabled = !covered && !checked;
    const why = covered ? "" : "Not every host in this group is assigned to the stack. Assign the group or all of its hosts first.";
    return `
    <label class="stack-check${disabled ? " is-disabled" : ""}" ${why ? `title="${esc(why)}"` : ""}><input type="checkbox" name="targets" value="group:${esc(name)}" ${checked ? "checked" : ""} ${disabled ? "disabled" : ""}>
      <span class="mono">${esc(name)}</span><span class="muted small">${hostCountInGroup(name)} host${hostCountInGroup(name) === 1 ? "" : "s"}${covered ? "" : " \u00b7 not assigned"}</span>
    </label>`;
  }).join("");
  const hostChecks = asArray(state.hosts).map((h) => {
    const checked = hasTarget(e.targets, "host", h.id);
    const inScope = stackHosts.has(h.id);
    const disabled = !inScope && !checked;
    const why = inScope ? "" : "This host is not assigned to the stack. Add it under the stack's assignments first.";
    return `
    <label class="stack-check${disabled ? " is-disabled" : ""}" ${why ? `title="${esc(why)}"` : ""}><input type="checkbox" name="targets" value="host:${esc(h.id)}" ${checked ? "checked" : ""} ${disabled ? "disabled" : ""}>
      <span>${esc(h.name)}</span>${h.groupName ? `<span class="tag">${esc(h.groupName)}</span>` : ""}${inScope ? "" : `<span class="muted small">not assigned</span>`}
    </label>`;
  }).join("");

  return panel(`<div class="panel-head">
      <div class="grow">
        <div class="panel-title">${esc(isNew ? "New env file" : e.name)}</div>
        <div class="muted small">Stored at <span class="mono">stacks/${esc(stack.id)}/&lt;name&gt;</span> and merged into the stack's <span class="mono">.env</span> on deploy.</div>
      </div>
    </div>
    ${ui.formError ? `<div class="warnbox">${esc(ui.formError)}</div>` : ""}
    <form class="stack-env-form" data-stack-id="${esc(stack.id)}" data-env-name="${isNew ? "" : esc(e.name)}">
      <div class="formgrid">
        <label>Name<input name="label" required value="${esc(label)}" placeholder="immich"></label>
        <p class="hint">The program names the file <span class="mono">&lt;name&gt;-&lt;target&gt;.env</span>, for example <span class="mono">immich-media.env</span> for the <span class="mono">media</span> group.</p>
      </div>
      <div class="stack-block">
        <div class="strong small">Assignments</div>
        <p class="hint">This env file is merged only on the hosts covered here, and only hosts assigned to the stack can be selected. No assignments means every stack host.</p>
        <div class="stack-subhead">Groups</div>
        <div class="stack-checks">${groupChecks || `<p class="muted small">No groups.</p>`}</div>
        <div class="stack-subhead">Hosts</div>
        <div class="stack-checks">${hostChecks || `<p class="muted small">No hosts yet.</p>`}</div>
      </div>
      ${secretPlaceholders()}
      <label>Content<textarea class="stack-env-content" name="content" spellcheck="false" placeholder="TZ=Etc/UTC&#10;DB_PASSWORD=${esc(placeholder("DB_PASSWORD"))}">${esc(ui.envContent || "")}</textarea></label>
      <div class="modal-actions stack-form-actions">
        ${isNew ? "" : `<button class="btn danger" type="button" data-action="stack-env-delete">Delete</button>`}
        <button class="btn ghost" type="button" data-action="stack-env-cancel">Cancel</button>
        <button class="btn primary" type="submit">${isNew ? "Create env file" : "Save env file"}</button>
      </div>
    </form>`);
}

function stackPanel(ui, ms) {
  const s = stackById(ui.selected);
  if (!s) return panelEmpty("Stack not found.");
  const hosts = asArray(s.hostIds).map(hostById).filter(Boolean);
  const discovery = new Map(asArray(ms.data && ms.data.hosts).map((h) => [h.hostId, h]));
  const issues = envScopeIssues(s);

  const targetChips = asArray(s.targets).length
    ? asArray(s.targets).map((t) => `<span class="tag">${esc(targetLabel(t))}</span>`).join(" ")
    : `<span class="muted small">none</span>`;

  const envRows = asArray(s.envFiles).length
    ? asArray(s.envFiles).map((env) => `
        <div class="kv stack-env-row">
          <button class="btn xs ghost" type="button" data-stack-env="${esc(env.name)}">${esc(env.name)}</button>
          <span class="muted small">${esc(targetSummary(env.targets))}</span>
        </div>`).join("")
    : `<p class="muted small">No env files yet.</p>`;

  const hostRows = hosts.length
    ? hosts.map((h) => {
        const scan = discovery.get(h.id);
        const status = hostStatus(scan, s);
        const applied = asArray(s.envFiles).filter((env) => !asArray(env.targets).length || targetCoversHost(env.targets, h.id));
        return `<div class="stack-host-row">
          <div class="grow">
            <div class="strong">${esc(h.name)}</div>
            <div class="muted small mono">${esc(h.username)}@${esc(h.address)}</div>
            ${scan && scan.compose ? `<div class="muted small mono">${esc(scan.compose)}</div>` : ""}
            <div class="muted small mono">${esc(remoteDirFor(h.id))}/${esc(s.id)}</div>
            <div class="muted small">${applied.length ? `env: ${applied.map((env) => esc(env.name)).join(", ")}` : "no env files apply"}</div>
            ${scan && scan.error ? `<div class="stack-inline-warn">${esc(scan.error)}</div>` : ""}
          </div>
          <span class="pill ${status.tone}">${esc(status.label)}</span>
          <div class="action-row">
            ${runForm("deploy", s.id, h.id, "Deploy", "xs primary", ms.loading)}
            ${runForm("down", s.id, h.id, "Stop", "xs ghost", ms.loading)}
          </div>
        </div>`;
      }).join("")
    : `<p class="muted small">No hosts are assigned.</p>`;

  const head = `<div class="panel-head">
      <div class="grow">
        <div class="panel-title">${esc(s.name)}</div>
        <div class="muted small mono">project ${esc(s.projectName || s.id)} &middot; default ${esc(remoteDirFor(""))}/${esc(s.id)}</div>
      </div>
      <div class="action-row">
        <button class="btn xs" type="button" data-action="stack-edit">Edit</button>
        <button class="btn xs danger" type="button" data-action="stack-delete">Delete</button>
      </div>
    </div>`;

  const overall = hosts.length
    ? runForm("deploy", s.id, "", "Deploy all", "xs primary", ms.loading)
    : "";

  return panel(`${head}
    ${issues.length ? `<div class="warnbox">${issues.map(esc).join("<br>")}</div>` : ""}
    <div class="stack-meta"><span class="muted small">Assignments</span> ${targetChips}</div>
    ${overall ? `<div class="stack-toolbar">${overall}<span class="muted small">Run the detected Compose provider on every assigned host.</span></div>` : ""}
    ${stackResult(ui, s.id)}
    <div class="stack-block"><div class="strong small">Hosts</div><div class="stack-host-list">${hostRows}</div></div>
    <div class="stack-block"><div class="action-row"><div class="strong small grow">Env files</div><button class="btn xs" type="button" data-action="stack-env-new">Add env file</button></div>${envRows}</div>
    <div class="stack-block"><div class="strong small">Compose</div><pre class="module-result stack-preview">${esc(s.compose || "No compose file yet.")}</pre></div>`);
}

function envPanel(ui) {
  const stack = stackById(ui.selected);
  if (!stack) return panelEmpty("Stack not found.");
  const e = envInStack(stack, ui.selectedEnv);
  if (!e) return panelEmpty("Env file not found.");
  const hosts = asArray(e.hostIds).map(hostById).filter(Boolean);
  const targets = asArray(e.targets).length
    ? asArray(e.targets).map((t) => `<span class="tag">${esc(targetLabel(t))}</span>`).join(" ")
    : `<span class="muted small">all stack hosts</span>`;
  return panel(`<div class="panel-head">
      <div class="grow">
        <div class="panel-title">${esc(e.name)}</div>
        <div class="muted small">${e.hasContent ? `Content is set in <span class="mono">stacks/${esc(stack.id)}/${esc(e.name)}</span>.` : "No content yet."}</div>
      </div>
      <div class="action-row">
        <button class="btn xs" type="button" data-action="stack-env-edit">Edit</button>
        <button class="btn xs danger" type="button" data-action="stack-env-delete">Delete</button>
      </div>
    </div>
    <div class="stack-meta"><span class="muted small">Assignments</span> ${targets}</div>
    <div class="stack-block"><div class="strong small">Hosts</div>
      ${hosts.length ? hosts.map((h) => `<div class="kv"><span>${esc(h.name)}</span><span class="muted small mono">${esc(h.address)}</span></div>`).join("") : `<p class="muted small">No hosts are covered.</p>`}
    </div>
    <p class="hint">Env content is plaintext stack config. Use <span class="mono">${esc(placeholder("NAME"))}</span> placeholders for secrets; manage their values under <a href="#/secrets">Secrets</a>.</p>`);
}

function settingsForm() {
  const settings = state.stackSettings || {};
  const defaultDir = settings.remoteDir || "/var/lib/homelab/stacks";
  const hostDirs = settings.hostDirs || {};
  const rows = asArray(state.hosts).map((h) => `
    <label>${esc(h.name)}<input name="hostDir:${esc(h.id)}" value="${esc(hostDirs[h.id] || "")}" placeholder="${esc(defaultDir)}"></label>`).join("");
  return panel(`<div class="panel-head">
      <div class="grow">
        <div class="panel-title">Remote location</div>
        <div class="muted small">Stack folders are written to <span class="mono">&lt;base&gt;/&lt;stack-id&gt;/</span>. Leave a host blank to use the default.</div>
      </div>
    </div>
    <form class="stack-settings-form">
      <div class="formgrid">
        <label>Default base directory<input name="remoteDir" value="${esc(settings.remoteDir || "")}" placeholder="/var/lib/homelab/stacks"></label>
      </div>
      <div class="stack-block">
        <div class="strong small">Per-host override</div>
        <div class="formgrid">${rows || `<p class="muted small">No hosts yet.</p>`}</div>
      </div>
      <div class="modal-actions">
        <button class="btn ghost" type="button" data-action="stack-cancel">Cancel</button>
        <button class="btn primary" type="submit">Save location</button>
      </div>
    </form>`);
}

function runForm(action, stackId, hostId, label, cls, loading) {
  return `<form class="stack-run-form" data-run="${esc(action)}" data-stack-id="${esc(stackId)}" data-host-id="${esc(hostId)}">
    <button class="btn ${esc(cls)}" type="submit" ${loading ? "disabled" : ""}>${esc(label)}</button>
  </form>`;
}

function stackResult(ui, stackId) {
  const result = ui.runResult;
  if (!result || result.stack !== stackId) return "";
  const hosts = asArray(result.hosts);
  const verb = result.action === "down" ? "Stopped" : "Deployed";
  const rows = hosts.length
    ? hosts.map((h) => `<div class="kv"><span>${esc(h.hostName)}</span><span class="${h.ok ? "muted" : "bad"}">${h.ok ? verb : esc(h.error || "failed")}</span></div>`).join("")
    : `<p class="muted small">No hosts were run.</p>`;
  const warnings = [...new Set(hosts.flatMap((h) => asArray(h.envWarnings)))];
  const dirs = [...new Set(hosts.map((h) => h.dir).filter(Boolean))];
  const where = dirs.length === 1 ? ` &rarr; <span class="mono">${esc(dirs[0])}</span>` : "";
  return `<div class="stack-run-result">
    <div class="muted small">${verb}: ${esc(result.name || result.stack)}${where}</div>
    ${rows}
    ${warnings.length ? `<p class="hint">Env values overridden by later files: ${warnings.map(esc).join(", ")}</p>` : ""}
  </div>`;
}

function hostStatus(host, stack) {
  if (!host) return { label: "not scanned", tone: "unknown" };
  if (host.error) return { label: "error", tone: "down" };
  if (!host.compose) return { label: "compose missing", tone: "down" };
  const project = asArray(host.projects).find((p) => p && p.name === stack.projectName);
  if (project) {
    const running = /running/i.test(project.status || "");
    return { label: running ? "running" : "stopped", tone: running ? "up" : "unknown" };
  }
  if (asArray(host.stacks).includes(stack.id)) return { label: "files present", tone: "unknown" };
  return { label: "not deployed", tone: "unknown" };
}

function envScopeIssues(stack) {
  const out = [];
  const stackHosts = new Set(asArray(stack.hostIds));
  for (const env of asArray(stack.envFiles)) {
    if (!asArray(env.targets).length) continue;
    const covered = asArray(env.hostIds);
    if (!covered.length) {
      out.push(`${env.name} matches no hosts`);
    } else if (covered.some((id) => !stackHosts.has(id))) {
      out.push(`${env.name} targets hosts outside this stack`);
    }
  }
  return out;
}

function stackById(id) {
  return asArray(state.stacks).find((s) => s.id === id) || null;
}

function envInStack(stack, name) {
  return asArray(stack.envFiles).find((e) => e.name === name) || null;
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

function targetCoversHost(targets, hostId) {
  const host = hostById(hostId);
  return asArray(targets).some((t) => {
    if (t.type === "host") return t.id === hostId;
    return t.type === "group" && host && t.name === host.groupName;
  });
}

function targetLabel(target) {
  if (target.type === "group") return `group:${target.name}`;
  const host = hostById(target.id);
  return host ? host.name : target.id;
}

function targetSummary(targets) {
  const labels = asArray(targets).map(targetLabel);
  if (!labels.length) return "no assignments";
  return labels.slice(0, 3).join(", ") + (labels.length > 3 ? ` +${labels.length - 3}` : "");
}

function placeholder(name) {
  return "${" + name + "}";
}

function secretPlaceholders() {
  const vars = asArray(state.stackVars);
  if (!vars.length) return "";
  return `<div class="stack-block">
    <div class="strong small">Secret placeholders</div>
    <p class="hint">Values live under <a href="#/secrets">Secrets</a>. Copy a placeholder into the Compose or env file; it is replaced on deploy only when the variable has a value.</p>
    <div class="stack-chips">${vars.map((v) => `<button type="button" class="btn xs ghost" data-action="copy-value" data-value="${esc(placeholder(v.name))}">${esc(placeholder(v.name))}</button>`).join("")}</div>
  </div>`;
}

export function viewStackSecrets() {
  const ui = modUi("stacks");
  const vars = asArray(state.stackVars).slice().sort((a, b) => a.name.localeCompare(b.name));
  const rows = vars.length
    ? vars.map((v) => `<div class="stack-var-row">
        <div class="grow">
          <div class="strong mono">${esc(v.name)}</div>
          ${v.description ? `<div class="muted small">${esc(v.description)}</div>` : ""}
        </div>
        <span class="tag">${v.hasValue ? "set" : "unset"}</span>
        <div class="action-row">
          <button class="btn xs ghost" type="button" data-action="copy-value" data-value="${esc(placeholder(v.name))}">Copy ${esc(placeholder(v.name))}</button>
          <button class="btn xs" type="button" data-action="stack-var-edit" data-id="${esc(v.id)}">Edit</button>
          <button class="btn xs danger" type="button" data-action="stack-var-delete" data-id="${esc(v.id)}">Delete</button>
        </div>
      </div>`).join("")
    : `<p class="empty small">No Compose variables yet.</p>`;
  const form = ui.varEditing ? stackVarForm(ui.varEditing) : "";
  return section("Compose variables", `
    <p class="hint">Values are encrypted in the vault and never returned. Copy a <span class="mono">\${NAME}</span> placeholder into a stack or env file; deploy substitutes it only when the variable has a value.</p>
    ${ui.varError ? `<div class="warnbox">${esc(ui.varError)}</div>` : ""}
    <div class="stack-var-list">${rows}</div>
    ${form}
  `, { action: form ? "" : `<button class="btn xs primary" type="button" data-action="stack-var-new">Add variable</button>` });
}

function stackVarForm(editing) {
  const isNew = editing === "new";
  const variable = isNew
    ? { name: "", description: "", hasValue: false }
    : asArray(state.stackVars).find((v) => v.id === editing);
  if (!variable) return "";
  return `<form class="stack-var-form" data-id="${isNew ? "new" : esc(variable.id)}">
    <div class="formgrid">
      <label>Name<input name="name" required value="${esc(variable.name)}" placeholder="DB_PASSWORD"></label>
      <label>Description<input name="description" value="${esc(variable.description || "")}" placeholder="Postgres password"></label>
      <label>Value<input name="value" type="password" autocomplete="new-password" placeholder="${variable.hasValue ? "set - enter to replace" : "not set"}"></label>
    </div>
    <p class="hint">Renaming changes the <span class="mono">${esc(placeholder("NAME"))}</span> placeholder; update any stack or env file that uses it.</p>
    <div class="modal-actions">
      ${!isNew && variable.hasValue ? `<button class="btn danger" type="button" data-action="stack-var-clear" data-id="${esc(variable.id)}">Clear value</button>` : ""}
      <button class="btn ghost" type="button" data-action="stack-var-cancel">Cancel</button>
      <button class="btn primary" type="submit">${isNew ? "Add variable" : "Save variable"}</button>
    </div>
  </form>`;
}
