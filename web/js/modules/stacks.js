import { state, modState, modUi } from "../state.js";
import { asArray, esc, timeAgo } from "../util.js";
import { section, panel, panelEmpty, splitList } from "../layout.js";
import { openModal, closeModal } from "../modal.js";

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
      <span class="muted small mono">${esc(s.id)}</span>
    </div>
    <div class="disk-host-row-sub small muted">${esc(targetSummary(s.targets))}</div>
    <div class="disk-host-row-meta small muted">${hostCount} host${hostCount === 1 ? "" : "s"} &middot; ${envCount} env</div>
  </button>`;
}

function stackDetail(ui, ms) {
  if (ui.editing === "settings") return settingsForm();
  if (ui.editing && ui.editing.startsWith("stack:")) return stackForm(ui);
  if (ui.editing && ui.editing.startsWith("env:")) return envForm(ui);
  if (ui.envMenu) return envMenu(ui);
  if (ui.selected) return stackPanel(ui, ms);
  return panelEmpty("Select a stack.", "A stack owns its Compose file and env files, and deploys to every assigned host and group.");
}

function stackForm(ui) {
  const editing = String(ui.editing || "").slice("stack:".length);
  const isNew = editing === "new";
  const s = isNew
    ? { name: "", compose: "", targets: [] }
    : stackById(editing);
  if (!s) return panelEmpty("Stack not found.");
  const title = isNew ? "New stack" : s.name;

  const groupChecks = groupNames().map((name) => {
    const checked = hasTarget(s.targets, "group", name);
    return `<label class="target-chip${checked ? " on" : ""}"><input type="checkbox" name="targets" value="group:${esc(name)}" ${checked ? "checked" : ""}><span class="mono">${esc(name)}</span><small>${hostCountInGroup(name)}</small></label>`;
  }).join("");
  const hostChecks = asArray(state.hosts).map((h) => {
    const checked = hasTarget(s.targets, "host", h.id);
    return `<label class="target-chip${checked ? " on" : ""}"><input type="checkbox" name="targets" value="host:${esc(h.id)}" ${checked ? "checked" : ""}><span>${esc(h.name)}</span></label>`;
  }).join("");

  return panel(`<div class="panel-head">
      <div class="grow">
        <div class="panel-title">${esc(title)}</div>
        <div class="muted small">The Compose file is written as <span class="mono">compose.yaml</span> beside a merged <span class="mono">.env</span>.</div>
      </div>
    </div>
    ${ui.formError ? `<div class="warnbox">${esc(ui.formError)}</div>` : ""}
    <form class="stack-form" data-stack-id="${isNew ? "" : esc(s.id)}">
      <div class="formgrid">
        <label>Name<input name="name" required value="${esc(s.name)}" placeholder="app"></label>
      </div>
      <label>Compose file<textarea class="stack-compose" name="compose" spellcheck="false" placeholder="services:&#10;  web:&#10;    image: nginx">${esc(s.compose)}</textarea></label>
      ${targetSelector({
        label: "Assignments",
        hint: "Deploy to every selected host and group.",
        targets: s.targets,
        groups: groupChecks,
        hosts: hostChecks,
      })}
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
    const cls = `target-chip${checked ? " on" : ""}${disabled ? " is-disabled" : ""}`;
    return `<label class="${cls}" ${why ? `title="${esc(why)}"` : ""}><input type="checkbox" name="targets" value="group:${esc(name)}" ${checked ? "checked" : ""} ${disabled ? "disabled" : ""}><span class="mono">${esc(name)}</span><small>${hostCountInGroup(name)}</small></label>`;
  }).join("");
  const hostChecks = asArray(state.hosts).map((h) => {
    const checked = hasTarget(e.targets, "host", h.id);
    const inScope = stackHosts.has(h.id);
    const disabled = !inScope && !checked;
    const why = inScope ? "" : "This host is not assigned to the stack. Add it under the stack's assignments first.";
    const cls = `target-chip${checked ? " on" : ""}${disabled ? " is-disabled" : ""}`;
    return `<label class="${cls}" ${why ? `title="${esc(why)}"` : ""}><input type="checkbox" name="targets" value="host:${esc(h.id)}" ${checked ? "checked" : ""} ${disabled ? "disabled" : ""}><span>${esc(h.name)}</span></label>`;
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
        <label>Name<input name="label" required value="${esc(label)}" placeholder="app"></label>
        <p class="hint">The program names the file <span class="mono">&lt;name&gt;-&lt;target&gt;.env</span>, for example <span class="mono">app-media.env</span> for the <span class="mono">media</span> group.</p>
      </div>
      ${targetSelector({
        label: "Assignments",
        hint: "Only stack hosts can be selected. No assignments means every stack host.",
        targets: e.targets,
        groups: groupChecks,
        hosts: hostChecks,
        emptyLabel: "All stack hosts",
      })}
      ${secretPlaceholders()}
      <label>Content<textarea class="stack-env-content" name="content" spellcheck="false" placeholder="TZ=Etc/UTC&#10;DB_PASSWORD=${esc(placeholder("DB_PASSWORD"))}">${esc(ui.envContent || "")}</textarea></label>
      <div class="modal-actions stack-form-actions">
        ${isNew ? "" : `<button class="btn danger stack-delete-away" type="button" data-action="stack-env-delete">Delete</button>`}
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

  const envs = asArray(s.envFiles);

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
        <div class="muted small mono">project ${esc(s.id)} &middot; default ${esc(remoteDirFor(""))}/${esc(s.id)}</div>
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
    <div class="stack-block"><button class="pick-item stack-env-link" type="button" data-action="stack-env-menu"><div class="disk-host-row-top"><span class="strong">Env files</span><span class="stack-env-count">${envs.length}</span></div></button></div>
    <div class="stack-block"><div class="strong small">Compose</div><pre class="module-result stack-preview">${esc(s.compose || "No compose file yet.")}</pre></div>`);
}

function envMenu(ui) {
  const s = stackById(ui.selected);
  if (!s) return panelEmpty("Stack not found.");
  const envs = asArray(s.envFiles);
  const stackHostCount = asArray(s.hostIds).length;
  const rows = envs.length
    ? envs.map((env) => {
        const scoped = asArray(env.targets).length > 0;
        const scope = scoped ? targetSummary(env.targets) : "all stack hosts";
        const hostCount = scoped ? asArray(env.hostIds).length : stackHostCount;
        return `<button class="pick-item" type="button" data-stack-env="${esc(env.name)}">
          <div class="disk-host-row-top">
            <span class="strong mono">${esc(env.name)}</span>
            ${env.hasContent ? "" : `<span class="tag">no content</span>`}
          </div>
          <div class="disk-host-row-sub small muted">${esc(scope)}</div>
          <div class="disk-host-row-meta small muted">${hostCount} host${hostCount === 1 ? "" : "s"}</div>
        </button>`;
      }).join("")
    : `<p class="empty small">No env files yet.</p>`;
  return panel(`<div class="panel-head">
      <div class="grow">
        <div class="panel-title">Env files</div>
        <div class="muted small">${esc(s.name)} &middot; merged in order, later files win.</div>
      </div>
      <div class="action-row">
        <button class="btn xs ghost" type="button" data-action="stack-env-back">Back</button>
        <button class="btn xs primary" type="button" data-action="stack-env-new">New env file</button>
      </div>
    </div>
    <div class="pick">${rows}</div>
    <p class="hint">Only hosts assigned to the stack can be covered.</p>`);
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
  const project = asArray(host.projects).find((p) => p && p.name === stack.id);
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

function scopeSummary(v) {
  const hosts = asArray(v.targets).length ? targetSummary(v.targets) : "all hosts";
  const stacks = asArray(v.stacks).length ? `${v.stacks.length} stack${v.stacks.length === 1 ? "" : "s"}` : "all applicable stacks";
  return `${hosts} · ${stacks}`;
}

function parseTarget(value) {
  const text = String(value || "");
  const at = text.indexOf(":");
  if (at < 0) return null;
  const type = text.slice(0, at);
  const name = text.slice(at + 1);
  if (!name) return null;
  if (type === "group") return { type: "group", name };
  if (type === "host") return { type: "host", id: name };
  return null;
}

function stackChips(selected) {
  return asArray(state.stacks).map((s) => {
    const on = selected.has(s.id);
    return `<label class="target-chip${on ? " on" : ""}"><input type="checkbox" data-stack-value value="${esc(s.id)}" ${on ? "checked" : ""}><span>${esc(s.name)}</span></label>`;
  }).join("");
}

function targetChips(selected, disabled) {
  const groups = groupNames().map((name) => {
    const key = `group:${name}`;
    const on = selected.has(key);
    return `<label class="target-chip${on ? " on" : ""}${disabled ? " is-disabled" : ""}"><input type="checkbox" data-target-value value="${esc(key)}" ${on ? "checked" : ""} ${disabled ? "disabled" : ""}><span class="mono">${esc(name)}</span><small>${hostCountInGroup(name)}</small></label>`;
  }).join("");
  const hosts = asArray(state.hosts).map((h) => {
    const key = `host:${h.id}`;
    const on = selected.has(key);
    return `<label class="target-chip${on ? " on" : ""}${disabled ? " is-disabled" : ""}"><input type="checkbox" data-target-value value="${esc(key)}" ${on ? "checked" : ""} ${disabled ? "disabled" : ""}><span>${esc(h.name)}</span></label>`;
  }).join("");
  return { groups, hosts };
}

export function openVarTargetsModal(ui) {
  const selectedHosts = new Set(asArray(ui.varTargets).map((t) => t.type === "group" ? `group:${t.name}` : `host:${t.id}`));
  const selectedStacks = new Set(asArray(ui.varStacks));
  const allHosts = selectedHosts.size === 0;
  const allStacks = selectedStacks.size === 0;
  const hosts = targetChips(selectedHosts, allHosts);
  const stacks = stackChips(selectedStacks);
  openModal({
    owner: "stack-var-targets",
    title: "Configure targets",
    subtitle: "Pick hosts first, then the stacks that run on them.",
    body: `<div class="modal-targets">
      <label class="target-all"><input type="checkbox" data-host-all ${allHosts ? "checked" : ""}> All hosts</label>
      <div class="stack-subhead">Groups</div>
      <div class="target-chips">${hosts.groups || `<p class="muted small">No groups.</p>`}</div>
      <div class="stack-subhead">Hosts</div>
      <div class="target-chips">${hosts.hosts || `<p class="muted small">No hosts.</p>`}</div>
      <div class="stack-subhead">Stacks</div>
      <label class="target-all"><input type="checkbox" data-stack-all ${allStacks ? "checked" : ""}> All applicable stacks</label>
      <div class="target-chips">${stacks || `<p class="muted small">No stacks.</p>`}</div>
    </div>
    <div class="warnbox" data-target-error hidden></div>
    <div class="modal-actions">
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      <button class="btn primary" type="button" data-target-apply>Apply</button>
    </div>`,
  });
  const root = document.querySelector("#modal-root");
  const card = root && root.querySelector(".modal-card");
  if (!card || card.dataset.targetsBound) return;
  card.dataset.targetsBound = "1";
  const hostAll = card.querySelector("[data-host-all]");
  const stackAll = card.querySelector("[data-stack-all]");
  const hostBoxes = () => Array.from(card.querySelectorAll("[data-target-value]"));
  const stackBoxes = () => Array.from(card.querySelectorAll("[data-stack-value]"));

  const selectedHostIDs = () => {
    const out = new Set();
    for (const box of hostBoxes()) {
      if (!box.checked) continue;
      const target = parseTarget(box.value);
      if (!target) continue;
      if (target.type === "host") {
        out.add(target.id);
      } else {
        for (const h of asArray(state.hosts)) {
          if (h.groupName === target.name) out.add(h.id);
        }
      }
    }
    return out;
  };

  const syncHosts = () => {
    for (const box of hostBoxes()) {
      box.disabled = hostAll.checked;
      const chip = box.closest(".target-chip");
      if (chip) chip.classList.toggle("is-disabled", hostAll.checked);
    }
  };

  const syncStacks = () => {
    const hostIDs = hostAll.checked ? null : selectedHostIDs();
    for (const box of stackBoxes()) {
      const stack = asArray(state.stacks).find((s) => s.id === box.value);
      const applicable = hostIDs === null
        ? Boolean(stack && asArray(stack.hostIds).length)
        : Boolean(stack && asArray(stack.hostIds).some((id) => hostIDs.has(id)));
      const chip = box.closest(".target-chip");
      if (!applicable) {
        box.checked = false;
        box.disabled = true;
        if (chip) {
          chip.classList.remove("on");
          chip.classList.add("is-disabled");
          chip.title = "Not deployed to the selected hosts.";
        }
      } else {
        box.disabled = stackAll.checked;
        if (chip) {
          chip.classList.toggle("is-disabled", stackAll.checked);
          chip.removeAttribute("title");
        }
      }
    }
  };

  hostAll.addEventListener("change", () => {
    syncHosts();
    syncStacks();
  });
  stackAll.addEventListener("change", () => {
    if (stackAll.checked) {
      for (const box of stackBoxes()) {
        box.checked = false;
        box.closest(".target-chip")?.classList.remove("on");
      }
    }
    syncStacks();
  });
  card.addEventListener("change", (event) => {
    const hostBox = event.target.closest("[data-target-value]");
    if (hostBox) {
      if (hostBox.checked) hostAll.checked = false;
      hostBox.closest(".target-chip")?.classList.toggle("on", hostBox.checked);
      syncStacks();
      return;
    }
    const stackBox = event.target.closest("[data-stack-value]");
    if (stackBox) {
      if (stackBox.checked) stackAll.checked = false;
      stackBox.closest(".target-chip")?.classList.toggle("on", stackBox.checked);
    }
  });
  syncHosts();
  syncStacks();

  card.querySelector("[data-target-apply]").addEventListener("click", () => {
    const error = card.querySelector("[data-target-error]");
    let targets = [];
    if (!hostAll.checked) {
      targets = hostBoxes().filter((b) => b.checked).map((b) => parseTarget(b.value)).filter(Boolean);
      if (!targets.length) {
        error.textContent = "Pick at least one host or group, or choose All hosts.";
        error.hidden = false;
        return;
      }
    }
    let stacks = [];
    if (!stackAll.checked) {
      stacks = stackBoxes().filter((b) => b.checked).map((b) => b.value);
      if (!stacks.length) {
        error.textContent = "Pick at least one stack, or choose All applicable stacks.";
        error.hidden = false;
        return;
      }
    }
    ui.varTargets = targets;
    ui.varStacks = stacks;
    closeModal();
    const summary = document.querySelector("[data-var-target-summary]");
    if (summary) {
      summary.textContent = `${targets.length ? `${targets.length} hosts` : "All hosts"} · ${stacks.length ? `${stacks.length} stacks` : "All applicable"}`;
    }
  });
}

function targetSelector({ label, hint, targets, groups, hosts, emptyLabel = "None selected" }) {
  const count = asArray(targets).length;
  const summary = count ? `${count} selected` : emptyLabel;
  return `<div class="stack-block" data-empty-label="${esc(emptyLabel)}">
    <div class="target-head">
      <span class="strong small">${esc(label)}</span>
      <span class="muted small" data-target-count>${esc(summary)}</span>
    </div>
    ${hint ? `<p class="hint">${hint}</p>` : ""}
    <div class="target-picker-body">
      <div class="stack-subhead">Groups</div>
      <div class="target-chips">${groups || `<p class="muted small">No groups.</p>`}</div>
      <div class="stack-subhead">Hosts</div>
      <div class="target-chips">${hosts || `<p class="muted small">No hosts yet.</p>`}</div>
    </div>
  </div>`;
}

function placeholder(name) {
  return "${" + name + "}";
}

function secretPlaceholders() {
  const vars = asArray(state.stackVars);
  if (!vars.length) return "";
  return `<div class="stack-block">
    <div class="strong small">Secret placeholders</div>
    <p class="hint">Values live under <a href="#/secrets">Secrets</a>. Copy a placeholder into the Compose or env file; it is replaced on deploy only when the variable has a value and applies to the host.</p>
    <div class="stack-chips">${vars.map((v) => `<button type="button" class="btn xs ghost" data-action="copy-value" data-value="${esc(placeholder(v.name))}" title="${esc(scopeSummary(v))}">${esc(placeholder(v.name))}</button>`).join("")}</div>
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
          <div class="muted small">${esc(scopeSummary(v))}</div>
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
    <p class="hint">Values are encrypted in the vault and never returned. Copy a <span class="mono">\${NAME}</span> placeholder into a stack or env file; deploy substitutes it only when the variable has a value and applies to the host.</p>
    ${ui.varError ? `<div class="warnbox">${esc(ui.varError)}</div>` : ""}
    <div class="stack-var-list">${rows}</div>
    ${form}
  `, { action: form ? "" : `<button class="btn xs primary" type="button" data-action="stack-var-new">Add variable</button>` });
}

function stackVarForm(editing) {
  const ui = modUi("stacks");
  const isNew = editing === "new";
  const variable = isNew
    ? { name: "", description: "", hasValue: false, targets: [] }
    : asArray(state.stackVars).find((v) => v.id === editing);
  if (!variable) return "";
  const targets = asArray(ui.varTargets);
  const stacks = asArray(ui.varStacks);
  const scope = `${targets.length ? `${targets.length} hosts` : "All hosts"} · ${stacks.length ? `${stacks.length} stacks` : "All applicable"}`;
  return `<form class="stack-var-form" data-id="${isNew ? "new" : esc(variable.id)}">
    <div class="formgrid">
      <label>Name<input name="name" required value="${esc(variable.name)}" placeholder="DB_PASSWORD"></label>
      <label>Description<input name="description" value="${esc(variable.description || "")}" placeholder="Postgres password"></label>
      <label>Value<input name="value" type="password" autocomplete="new-password" placeholder="${variable.hasValue ? "set - enter to replace" : "not set"}"></label>
    </div>
    <div class="target-head">
      <span class="strong small">Targets</span>
      <span class="muted small" data-var-target-summary>${esc(scope)}</span>
    </div>
    <p class="hint">Renaming changes the <span class="mono">${esc(placeholder("NAME"))}</span> placeholder; update any stack or env file that uses it.</p>
    <div class="modal-actions">
      <button class="btn" type="button" data-action="stack-var-targets">Configure Targets</button>
      ${!isNew && variable.hasValue ? `<button class="btn danger" type="button" data-action="stack-var-clear" data-id="${esc(variable.id)}">Clear value</button>` : ""}
      <button class="btn ghost" type="button" data-action="stack-var-cancel">Cancel</button>
      <button class="btn primary" type="submit">${isNew ? "Add variable" : "Save variable"}</button>
    </div>
  </form>`;
}
