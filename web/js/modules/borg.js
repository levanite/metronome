import { modState, modUi, state } from "../state.js";
import { asArray, esc, fmtBytes, options, timeAgo } from "../util.js";
import { panel, panelEmpty, section, splitList } from "../layout.js";
import { openModal } from "../modal.js";

// The module page is driven by two sources: `modules/borg.json` owns the list
// of repositories, and the background collector owns their latest status. The
// config wins for membership so a repository appears as soon as it is saved,
// even before the next scan lands.

function borgConfig() {
  const cfg = state.configDoc && state.configDoc.config && state.configDoc.config.borg;
  return cfg && typeof cfg === "object" ? cfg : {};
}

function configRepos() {
  return asArray(borgConfig().repositories);
}

function statusMap() {
  const ms = modState("borg");
  const map = new Map();
  for (const repo of asArray(ms.data && ms.data.repositories)) {
    if (repo && typeof repo.id === "string") map.set(repo.id, repo);
  }
  return map;
}

function hostLabel(hostId) {
  const host = state.hosts.find((h) => h.id === hostId);
  return host ? host.name : hostId;
}

function repoState(status, loading) {
  if (!status) return { dot: "unknown", label: loading ? "scanning..." : "waiting for scan", bad: false };
  if (status.error) return { dot: "down", label: "scan failed", bad: true };
  if (status.stale) return { dot: "warn", label: status.lastBackup ? `stale · ${timeAgo(status.lastBackup)}` : "stale", bad: true };
  if (asArray(status.warnings).length) return { dot: "warn", label: status.lastBackup ? timeAgo(status.lastBackup) : "warning", bad: true };
  return { dot: "up", label: status.lastBackup ? timeAgo(status.lastBackup) : "ok", bad: false };
}

function repoRow(repo, status, loading, selectedId) {
  const stateInfo = repoState(status, loading);
  const count = status && status.archiveCount >= 0
    ? `${status.archiveCount} archive${status.archiveCount === 1 ? "" : "s"}`
    : "";
  const size = status && status.ok ? fmtBytes(status.storedBytes) : "";
  const meta = [hostLabel(repo.hostId), count, size].filter(Boolean).join(" · ");
  return `<button class="pick-item disk-host-row ${repo.id === selectedId ? "active" : ""}" data-borg-repo="${esc(repo.id)}">
    <div class="disk-host-row-top">
      <span class="strong"><span class="dot ${esc(stateInfo.dot)}"></span> ${esc(repo.name || repo.id)}</span>
      <span class="muted small">${esc(stateInfo.label)}</span>
    </div>
    <div class="disk-host-row-sub mono small">${esc(repo.path)}</div>
    <div class="disk-host-row-meta small ${stateInfo.bad ? "bad" : "muted"}">${esc(meta)}</div>
  </button>`;
}

function kv(label, value, bad = false) {
  return `<div class="kv"><span>${esc(label)}</span><span class="${bad ? "bad " : ""}mono">${esc(value)}</span></div>`;
}

function lastBackupText(status) {
  if (!status || !status.lastBackup) return "no archives";
  const then = new Date(status.lastBackup).getTime();
  if (Number.isNaN(then)) return status.lastBackup;
  return `${new Date(status.lastBackup).toLocaleString()} (${timeAgo(status.lastBackup)})`;
}

function warningsBlock(status) {
  const warnings = asArray(status && status.warnings);
  if (!warnings.length) return "";
  return `<details class="disk-warnings" open>
    <summary>${warnings.length} warning${warnings.length === 1 ? "" : "s"}</summary>
    ${warnings.map((w) => `<div class="disk-warn">${esc(w)}</div>`).join("")}
  </details>`;
}

function passphraseSection(repo, status) {
  const set = Boolean(status && status.passphraseSet);
  return `<div class="sec-section">
    <h2>Passphrase</h2>
    <p class="hint">${set ? "A passphrase is stored." : "No passphrase stored. Unencrypted repositories need none."} It is encrypted in the vault and never returned.</p>
    <form class="borg-passphrase-form" data-repo="${esc(repo.id)}">
      <div class="formgrid">
        <label>Repository passphrase<input name="passphrase" type="password" autocomplete="new-password" placeholder="${set ? "set - enter to replace" : "not set"}"></label>
      </div>
      <div class="form-actions action-row">
        <button class="btn primary" type="submit">${set ? "Replace passphrase" : "Store passphrase"}</button>
        ${set ? `<button class="btn ghost" type="button" data-action="borg-passphrase-clear" data-id="${esc(repo.id)}">Clear</button>` : ""}
      </div>
    </form>
  </div>`;
}

function repoPanel(repo, status, loading) {
  if (!repo) {
    return panelEmpty("Select a repository to inspect it.", "Borg runs on the repository's host over SSH.");
  }
  const host = state.hosts.find((h) => h.id === repo.hostId);
  const target = host ? `${host.username}@${host.address}` : repo.hostId;
  const stateInfo = repoState(status, loading);
  const head = `<div class="panel-head">
    <div class="grow">
      <div class="panel-title"><span class="dot ${esc(stateInfo.dot)}"></span> ${esc(repo.name || repo.id)}</div>
      <div class="muted small mono">${esc(target)}</div>
    </div>
    <div class="action-row">
      <button class="btn xs" type="button" data-action="borg-repo-edit" data-id="${esc(repo.id)}">Edit</button>
      <button class="btn xs danger" type="button" data-action="borg-repo-delete" data-id="${esc(repo.id)}">Delete</button>
    </div>
  </div>`;

  let body = kv("Repository", repo.path);
  if (!status) {
    body += `<p class="muted small">Waiting for the first scan${loading ? "..." : "."}</p>`;
  } else if (status.error) {
    body += `<div class="warnbox">${esc(status.error)}</div>`;
  } else {
    const disk = status.diskTotalBytes != null && status.diskUsedBytes != null
      ? kv("Disk", `${fmtBytes(status.diskUsedBytes)} used of ${fmtBytes(status.diskTotalBytes)}`)
      : "";
    body += `<div class="borg-facts">
      ${kv("Last backup", lastBackupText(status), status.stale)}
      ${kv("Archives", status.archiveCount >= 0 ? String(status.archiveCount) : "unavailable")}
      ${kv("Stored", fmtBytes(status.storedBytes))}
      ${disk}
      ${kv("Encryption", status.encryption || "unknown")}
      ${status.staleHours > 0 ? kv("Stale after", `${status.staleHours} h`) : ""}
      ${status.borgVersion ? kv("Borg", status.borgVersion) : ""}
    </div>`;
  }
  body += warningsBlock(status);
  body += passphraseSection(repo, status);
  return panel(head + body);
}

export function viewBorg() {
  const ms = modState("borg");
  const repos = configRepos();
  const statuses = statusMap();
  const requested = modUi("borg").selected;
  const selected = repos.find((repo) => repo.id === requested) || repos[0] || null;
  const selectedId = selected ? selected.id : null;

  const list = section(
    "Repositories",
    repos.length
      ? `<div class="pick">${repos.map((repo) => repoRow(repo, statuses.get(repo.id), ms.loading, selectedId)).join("")}</div>`
      : `<p class="empty">No repositories configured yet.</p>`,
    { action: `<button class="btn primary" type="button" data-action="borg-repo-new">Add repository</button>` }
  );

  const error = ms.error ? `<div class="warnbox">${esc(ms.error)}</div>` : "";
  return error + splitList(list, repoPanel(selected, statuses.get(selectedId), ms.loading));
}

export function openBorgRepoEditor(id) {
  const repo = id ? configRepos().find((r) => r.id === id) : null;
  const globalStale = Number(borgConfig().staleHours) || 0;
  const hostOptions = options(state.hosts, {
    value: "id",
    label: "name",
    selected: repo ? repo.hostId : "",
    blank: "Select a host",
  });
  const stale = repo && repo.staleHours ? repo.staleHours : "";
  const body = `<form class="borg-repo-form" data-id="${repo ? esc(repo.id) : ""}">
    <div class="formgrid">
      <label>Name<input name="name" required maxlength="80" value="${repo ? esc(repo.name) : ""}" placeholder="Nightly NAS"></label>
      <label>Host<select name="hostId" required>${hostOptions}</select></label>
    </div>
    <label>Repository path<input name="path" required value="${repo ? esc(repo.path) : ""}" placeholder="/srv/borg/repo or user@host:/repo"></label>
    <p class="hint">Runs <span class="mono">borg info</span> and <span class="mono">borg list</span> as the host's SSH user. The path may be local to the host or a borg SSH location.</p>
    <label>Warn when older than (hours)<input name="staleHours" type="number" min="0" max="8760" value="${esc(stale)}" placeholder="${globalStale ? `module default ${globalStale}` : "no warning"}"></label>
    ${repo ? "" : `<p class="hint">The repository id is derived from the name and cannot be changed later.</p>`}
    <div class="modal-actions">
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      <button class="btn primary" type="submit">${repo ? "Save repository" : "Add repository"}</button>
    </div>
  </form>`;
  openModal({
    owner: "borg",
    title: repo ? "Edit repository" : "Add repository",
    subtitle: "A borg repository to monitor over SSH.",
    body,
  });
}
