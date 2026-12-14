import { modState, modUi, state } from "../state.js";
import { asArray, esc, fmtBytes, options, timeAgo } from "../util.js";
import { panel, panelEmpty, section, splitList } from "../layout.js";
import { openModal } from "../modal.js";

const ENCRYPTION_MODES = ["repokey-blake2", "repokey", "none"];

function borgConfig() {
  const cfg = state.configDoc && state.configDoc.config && state.configDoc.config.borg;
  return cfg && typeof cfg === "object" ? cfg : {};
}

function configEntries() {
  return asArray(borgConfig().repositories);
}

function statusMap() {
  const ms = modState("borg");
  const map = new Map();
  for (const entry of asArray(ms.data && ms.data.entries)) {
    if (entry && typeof entry.id === "string") map.set(entry.id, entry);
  }
  return map;
}

function entryType(entry) {
  return String((entry && entry.type) || "").toLowerCase() === "backup" ? "backup" : "monitor";
}

function hostById(id) {
  return state.hosts.find((h) => h.id === id) || null;
}

function hostLabel(id) {
  const host = hostById(id);
  return host ? host.name : id;
}

function hostTarget(id) {
  const host = hostById(id);
  return host ? `${host.username}@${host.address}` : id;
}

function whenText(iso) {
  if (!iso) return "";
  const date = new Date(iso);
  return Number.isNaN(date.getTime()) ? iso : date.toLocaleString();
}

function ageText(iso) {
  if (!iso) return "";
  const date = new Date(iso);
  return Number.isNaN(date.getTime()) ? iso : timeAgo(iso);
}

function entryState(entry, status, loading) {
  if (!status) return { dot: "unknown", label: loading ? "scanning..." : "waiting for scan", bad: false };
  if (status.running) return { dot: "up", label: "running", bad: false };
  if (status.error) {
    const uninitialized = /does not exist|not a valid repository/i.test(status.error);
    return uninitialized
      ? { dot: "warn", label: "not initialized", bad: true }
      : { dot: "down", label: "scan failed", bad: true };
  }
  if (status.drift) return { dot: "warn", label: "drift", bad: true };
  if (entryType(entry) === "backup" && status.sshReady === false) return { dot: "warn", label: "ssh error", bad: true };
  if (status.stale) return { dot: "warn", label: status.lastBackup ? `stale · ${ageText(status.lastBackup)}` : "stale", bad: true };
  if (asArray(status.warnings).length) return { dot: "warn", label: status.lastBackup ? ageText(status.lastBackup) : "warning", bad: true };
  return { dot: "up", label: status.lastBackup ? ageText(status.lastBackup) : "ok", bad: false };
}

function entryRow(entry, status, loading, selectedId) {
  const info = entryState(entry, status, loading);
  const type = entryType(entry);
  const count = status && status.archiveCount >= 0
    ? `${status.archiveCount} archive${status.archiveCount === 1 ? "" : "s"}`
    : "";
  const size = status && status.ok ? fmtBytes(status.storedBytes) : "";
  let sub;
  let meta;
  if (type === "backup") {
    const source = status && status.sourceHostName ? status.sourceHostName : hostLabel(entry.backup && entry.backup.sourceHostId);
    const destination = status && status.destinationHostName ? status.destinationHostName : hostLabel(entry.backup && entry.backup.destinationHostId);
    sub = `${source} → ${destination}`;
    meta = [entry.backup && entry.backup.disabled ? "disabled" : "", entry.backup && entry.backup.schedule, count, size].filter(Boolean).join(" · ");
  } else {
    sub = `${hostTarget(entry.hostId)} · ${entry.path || ""}`;
    meta = [count, size].filter(Boolean).join(" · ");
  }
  const drift = status && status.drift ? `<span class="pill down">drift</span>` : "";
  return `<button class="pick-item disk-host-row ${entry.id === selectedId ? "active" : ""}" data-borg-entry="${esc(entry.id)}">
    <div class="disk-host-row-top">
      <span class="strong"><span class="dot ${esc(info.dot)}"></span> ${esc(entry.name || entry.id)} <span class="tag">${type}</span> ${drift}</span>
      <span class="muted small">${esc(info.label)}</span>
    </div>
    <div class="disk-host-row-sub mono small">${esc(sub)}</div>
    <div class="disk-host-row-meta small ${info.bad ? "bad" : "muted"}">${esc(meta)}</div>
  </button>`;
}

function kv(label, value, bad = false) {
  return `<div class="kv"><span>${esc(label)}</span><span class="${bad ? "bad " : ""}mono">${esc(value)}</span></div>`;
}

function lastBackupText(status) {
  if (!status || !status.lastBackup) return "no archives";
  return `${whenText(status.lastBackup)} (${ageText(status.lastBackup)})`;
}

function repoFacts(status) {
  if (!status) return `<p class="muted small">Waiting for the first scan.</p>`;
  if (status.error) {
    if (/does not exist|not a valid repository/i.test(status.error)) {
      return `<div class="warnbox">Repository is not initialized yet; the first backup creates it.</div>`;
    }
    return `<div class="warnbox">${esc(status.error)}</div>`;
  }
  const disk = status.diskTotalBytes != null && status.diskUsedBytes != null
    ? kv("Disk", `${fmtBytes(status.diskUsedBytes)} used of ${fmtBytes(status.diskTotalBytes)}`)
    : "";
  return `<div class="borg-facts">
    ${kv("Last backup", lastBackupText(status), status.stale)}
    ${kv("Archives", status.archiveCount >= 0 ? String(status.archiveCount) : "unavailable")}
    ${kv("Stored", fmtBytes(status.storedBytes))}
    ${disk}
    ${kv("Encryption", status.encryption || "unknown")}
    ${status.staleHours > 0 ? kv("Stale after", `${status.staleHours} h`) : ""}
    ${status.borgVersion ? kv("Borg", status.borgVersion) : ""}
  </div>`;
}

function backupFacts(entry, status) {
  const backup = entry.backup || {};
  const rows = [kv("Schedule", backup.disabled ? "disabled" : (backup.schedule || ""), Boolean(backup.disabled))];
  if (status && status.nextRun) rows.push(kv("Next run", whenText(status.nextRun)));
  if (status && status.lastRunAt && !status.running) {
    const detail = `${whenText(status.lastRunAt)}${status.lastRunOK ? "" : " · failed"}`;
    rows.push(kv("Last run", detail, !status.lastRunOK));
  }
  if (status && status.lastRunArchive) rows.push(kv("Last archive", status.lastRunArchive));
  if (status) rows.push(kv("SSH", status.sshReady ? "source can reach destination" : "not ready", status.sshReady === false));
  return `<div class="borg-facts">${rows.join("")}</div>`;
}

function warningsBlock(status) {
  const warnings = asArray(status && status.warnings);
  if (!warnings.length) return "";
  return `<details class="disk-warnings" open>
    <summary>${warnings.length} warning${warnings.length === 1 ? "" : "s"}</summary>
    ${warnings.map((w) => `<div class="disk-warn">${esc(w)}</div>`).join("")}
  </details>`;
}

function requirementsBlock(status, always = false) {
  const requirements = asArray(status && status.requirements);
  if (!requirements.length) return "";
  const problems = requirements.some((r) => asArray(r.missing).length || r.error);
  if (!always && !problems) return "";
  const rows = requirements.map((req) => {
    const missing = asArray(req.missing);
    const detail = req.error ? req.error : missing.length ? `missing ${missing.join(", ")}` : "present";
    return kv(`${req.hostName || req.hostId} · ${asArray(req.required).join(", ")}`, detail, missing.length > 0 || Boolean(req.error));
  }).join("");
  return `<div class="sec-section">
    <h2>Requirements${problems ? " · drift" : ""}</h2>
    ${rows}
    ${problems ? `<p class="hint">Missing packages are drift. Install them on the host; this module does not install software.</p>` : ""}
  </div>`;
}

function errorBlocks(status, type) {
  if (!status) return "";
  const blocks = [];
  if (type === "backup" && status.sshError) {
    blocks.push(`<div class="warnbox">Source to destination SSH: ${esc(status.sshError)}</div>`);
  }
  if (status.lastRunError) {
    blocks.push(`<div class="warnbox">Last run failed: ${esc(status.lastRunError)}</div>`);
  }
  return blocks.join("");
}

function manualRunBlock(entry) {
  const result = modUi("borg").runResult;
  if (!result || result.id !== entry.id) return "";
  const output = result.output
    ? `<details class="disk-warnings"><summary>Output</summary><pre class="module-result">${esc(result.output)}</pre></details>`
    : "";
  return `<div class="sec-section">
    <h2>Last manual run</h2>
    ${kv("Archive", result.archive || "")}
    ${kv("Finished", whenText(result.finishedAt))}
    ${output}
  </div>`;
}

function passphraseSection(entry, status) {
  const set = Boolean(status && status.passphraseSet);
  return `<div class="sec-section">
    <h2>Passphrase</h2>
    <p class="hint">${set ? "A passphrase is stored." : "No passphrase stored. Unencrypted repositories need none."} It is encrypted in the vault and never returned.</p>
    <form class="borg-passphrase-form" data-repo="${esc(entry.id)}">
      <div class="formgrid">
        <label>Repository passphrase<input name="passphrase" type="password" autocomplete="new-password" placeholder="${set ? "set - enter to replace" : "not set"}"></label>
      </div>
      <div class="form-actions action-row">
        <button class="btn primary" type="submit">${set ? "Replace passphrase" : "Store passphrase"}</button>
        ${set ? `<button class="btn ghost" type="button" data-action="borg-passphrase-clear" data-id="${esc(entry.id)}">Clear</button>` : ""}
      </div>
    </form>
  </div>`;
}

function entryPanel(entry, status, loading) {
  if (!entry) {
    return panelEmpty("Select an entry to inspect it.", "Monitor entries are read-only. Backup entries run borg from the source host to a repository on the destination host.");
  }
  const type = entryType(entry);
  const info = entryState(entry, status, loading);
  const title = `<span class="dot ${esc(info.dot)}"></span> ${esc(entry.name || entry.id)} <span class="tag">${type}</span>`;
  const target = type === "backup"
    ? `${status && status.sourceHostName ? status.sourceHostName : hostLabel(entry.backup && entry.backup.sourceHostId)} → ${status && status.destinationHostName ? status.destinationHostName : hostLabel(entry.backup && entry.backup.destinationHostId)}`
    : hostTarget(entry.hostId);
  const runButton = type === "backup"
    ? `<button class="btn xs primary" type="button" data-action="borg-run-backup" data-id="${esc(entry.id)}" ${(status && status.running) || modState("borg").loading ? "disabled" : ""}>Run now</button>`
    : "";
  const head = `<div class="panel-head">
    <div class="grow">
      <div class="panel-title">${title}</div>
      <div class="muted small mono">${esc(target)}</div>
    </div>
    <div class="action-row">
      ${runButton}
      <button class="btn xs" type="button" data-action="borg-entry-edit" data-id="${esc(entry.id)}">Edit</button>
      <button class="btn xs danger" type="button" data-action="borg-entry-delete" data-id="${esc(entry.id)}">Delete</button>
    </div>
  </div>`;

  let body = "";
  if (type === "backup") {
    body += kv("Repository", entry.backup && entry.backup.repositoryPath);
    const excludes = asArray(entry.backup && entry.backup.excludePatterns);
    if (excludes.length) body += kv("Ignore patterns", excludes.join(", "));
    body += repoFacts(status);
    body += backupFacts(entry, status);
    body += errorBlocks(status, type);
    body += requirementsBlock(status, true);
  } else {
    body += kv("Repository", entry.path);
    body += repoFacts(status);
    body += requirementsBlock(status, false);
  }
  body += warningsBlock(status);
  body += manualRunBlock(entry);
  body += passphraseSection(entry, status);
  return panel(head + body);
}

export function viewBorg() {
  const ms = modState("borg");
  const entries = configEntries();
  const statuses = statusMap();
  const requested = modUi("borg").selected;
  const selected = entries.find((entry) => entry.id === requested) || entries[0] || null;
  const selectedId = selected ? selected.id : null;

  const list = section(
    "Entries",
    entries.length
      ? `<div class="pick">${entries.map((entry) => entryRow(entry, statuses.get(entry.id), ms.loading, selectedId)).join("")}</div>`
      : `<p class="empty">No entries configured yet.</p>`,
    { action: `<button class="btn primary" type="button" data-action="borg-entry-new">Add entry</button>` }
  );

  const error = ms.error ? `<div class="warnbox">${esc(ms.error)}</div>` : "";
  return error + splitList(list, entryPanel(selected, statuses.get(selectedId), ms.loading));
}

function hostOptions(selected, blank) {
  return options(state.hosts, { value: "id", label: "name", selected: selected || "", blank });
}

function encryptionOptions(selected) {
  const value = selected || ENCRYPTION_MODES[0];
  return ENCRYPTION_MODES.map((mode) => `<option value="${mode}"${mode === value ? " selected" : ""}>${mode}</option>`).join("");
}

export function toggleBorgFields(form) {
  if (!form) return;
  const type = form.querySelector("[data-borg-type]")?.value === "backup" ? "backup" : "monitor";
  for (const name of ["monitor", "backup"]) {
    const sectionNode = form.querySelector(`.borg-fields-${name}`);
    if (!sectionNode) continue;
    const active = name === type;
    sectionNode.hidden = !active;
    sectionNode.querySelectorAll("input, select, textarea").forEach((node) => {
      node.disabled = !active;
    });
  }
}

export function openBorgEntryEditor(id) {
  const entry = id ? configEntries().find((item) => item.id === id) : null;
  const type = entry ? entryType(entry) : "monitor";
  const backup = entry && entry.backup ? entry.backup : {};
  const stale = entry && entry.staleHours ? entry.staleHours : "";
  const sourcePaths = asArray(backup.sourcePaths).join("\n");
  const excludePatterns = asArray(backup.excludePatterns).join("\n");
  const compact = backup.compact ? " checked" : "";
  const disabled = backup.disabled ? " checked" : "";
  const body = `<form class="borg-entry-form" data-id="${entry ? esc(entry.id) : ""}">
    <div class="formgrid">
      <label>Name<input name="name" required maxlength="80" value="${entry ? esc(entry.name) : ""}" placeholder="Nightly backup"></label>
      <label>Type<select name="type" data-borg-type>
        <option value="monitor"${type === "monitor" ? " selected" : ""}>Monitor (read-only)</option>
        <option value="backup"${type === "backup" ? " selected" : ""}>Backup (source → destination)</option>
      </select></label>
    </div>
    <div class="borg-fields borg-fields-monitor">
      <div class="formgrid">
        <label>Host<select name="hostId" required>${hostOptions(entry && entry.hostId, "Select a host")}</select></label>
        <label>Stale threshold (hours)<input name="staleHours" type="number" min="0" max="8760" value="${esc(stale)}" placeholder="no warning"></label>
      </div>
      <label>Repository path<input name="path" required value="${entry && entry.path ? esc(entry.path) : ""}" placeholder="/srv/borg/repo or user@host:/repo"></label>
      <p class="hint">Runs <span class="mono">borg info</span> and <span class="mono">borg list</span> as the host's SSH user. The repository is only read.</p>
    </div>
    <div class="borg-fields borg-fields-backup">
      <div class="formgrid">
        <label>Source host<select name="sourceHostId" required>${hostOptions(backup.sourceHostId, "Select a host")}</select></label>
        <label>Destination host<select name="destinationHostId" required>${hostOptions(backup.destinationHostId, "Select a host")}</select></label>
      </div>
      <div class="formgrid">
        <label>Source paths (one per line)<textarea name="sourcePaths" required placeholder="/home&#10;/etc">${esc(sourcePaths)}</textarea></label>
        <label>Ignore patterns (one per line)<textarea name="excludePatterns" placeholder="sh:/home/*/.cache&#10;*.tmp">${esc(excludePatterns)}</textarea></label>
      </div>
      <div class="formgrid">
        <label>Destination repository path<input name="repositoryPath" required value="${backup.repositoryPath ? esc(backup.repositoryPath) : ""}" placeholder="/srv/borg/home"></label>
        <label>Schedule<input name="schedule" required value="${backup.schedule ? esc(backup.schedule) : ""}" placeholder="0 2 * * *"></label>
      </div>
      <div class="formgrid">
        <label>Encryption<select name="encryption">${encryptionOptions(backup.encryption)}</select></label>
        <label>Compression<input name="compression" value="${backup.compression ? esc(backup.compression) : ""}" placeholder="zstd,3"></label>
        <label>Stale threshold (hours)<input name="staleHours" type="number" min="0" max="8760" value="${esc(stale)}" placeholder="no warning"></label>
      </div>
      <div class="formgrid">
        <label>Keep daily<input name="keepDaily" type="number" min="0" max="9999" value="${backup.keepDaily || ""}"></label>
        <label>Keep weekly<input name="keepWeekly" type="number" min="0" max="9999" value="${backup.keepWeekly || ""}"></label>
        <label>Keep monthly<input name="keepMonthly" type="number" min="0" max="9999" value="${backup.keepMonthly || ""}"></label>
      </div>
      <label class="checkline"><input type="checkbox" name="compact"${compact}> Compact after pruning</label>
      <label class="checkline"><input type="checkbox" name="disabled"${disabled}> Disable the schedule</label>
      <p class="hint">Cron uses the controller's local time. Borg must be installed on both hosts; it is added as a required package and missing software is reported as drift. The source host's SSH user must reach the destination host.</p>
    </div>
    <div class="modal-actions">
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      <button class="btn primary" type="submit">${entry ? "Save entry" : "Add entry"}</button>
    </div>
  </form>`;
  openModal({
    owner: "borg",
    title: entry ? "Edit borg entry" : "Add borg entry",
    subtitle: "Monitor a repository or run scheduled backups between hosts.",
    body,
    size: "lg",
  });
  toggleBorgFields(document.querySelector(".borg-entry-form"));
}
