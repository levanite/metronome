import { state, isEnabled } from "../state.js";
import { asArray, esc } from "../util.js";
import { section } from "../layout.js";
import { getTheme, presetOptions } from "../theme.js";

function viewSettings() {
  const tabs = [
    ["modules", "Modules"],
    ["appearance", "Appearance"],
    ["config", "Configuration"],
    ["audit", "Audit log"],
    ["session", "Session"],
    ["about", "About"],
  ].map(([id, label]) => `<button class="subtab ${state.settingsTab === id ? "active" : ""}" data-action="settings-tab" data-tab="${id}">${label}</button>`).join("");

  let body = "";
  if (state.settingsTab === "audit") body = settingsAudit();
  else if (state.settingsTab === "config") body = settingsConfig() + settingsBackup();
  else if (state.settingsTab === "session") body = settingsSession();
  else if (state.settingsTab === "about") body = settingsAbout();
  else if (state.settingsTab === "appearance") body = settingsAppearance();
  else body = settingsModules();

  return `<div class="subtabs">${tabs}</div>${body}`;
}

function settingsAppearance() {
  const theme = getTheme();
  const options = presetOptions();
  const presets = options.map((p) => `
    <button class="preset ${p.key === theme.base ? "active" : ""}" data-action="theme-base" data-id="${esc(p.key)}" aria-pressed="${p.key === theme.base}">
      <span class="preset-swatches">${p.swatches.map((c) => `<i data-bg="${c}"></i>`).join("")}</span>
      <span class="preset-name">${esc(p.label)}</span>
      <span class="preset-note">${esc(p.note)}</span>
    </button>`).join("");

  return section("Theme", `<p class="hint">The base colour sets the palette; light or dark sets the ramp. Every surface, text and state colour is derived from those two choices, so the whole UI stays consistent - including modules added later.</p>
    <div class="presets">${presets}</div>
    <div class="mode-row">
      <span class="strong small">Appearance</span>
      <div class="mode-toggle">
        <button data-action="theme-mode" data-id="light" class="${theme.mode === "light" ? "active" : ""}" aria-pressed="${theme.mode === "light"}">Light</button>
        <button data-action="theme-mode" data-id="dark" class="${theme.mode === "dark" ? "active" : ""}" aria-pressed="${theme.mode === "dark"}">Dark</button>
      </div>
      <span class="muted small">Saved in this browser.</span>
    </div>`);
}

function settingsModules() {
  if (!state.modules.length) return `<p class="empty">No modules registered.</p>`;
  const rows = state.modules.map((m) => {
    const req = asArray(m.requires);
    return `
    <div class="toggle-row">
      <div class="grow">
        <div class="strong">${esc(m.name)} <span class="tag">${esc(m.category)}</span></div>
        <div class="muted small">${esc(m.description)}</div>
        <div class="muted small">${req.length ? `needs: ${req.map(esc).join(", ")}` : "no external tools"}${m.available ? "" : " - unavailable"}</div>
      </div>
      <button class="switch ${isEnabled(m.id) ? "on" : ""}" data-action="toggle-module" data-id="${esc(m.id)}" aria-pressed="${isEnabled(m.id)}" title="Show in sidebar"></button>
    </div>`;
  }).join("");
  return section("Modules", `<p class="hint">Choose which modules appear in the sidebar. Availability depends on the tools installed on the controller.</p><div class="toggles">${rows}</div>`);
}

function settingsConfig() {
  const files = asArray(state.configFiles);
  const currentPath = state.configFile || (files.length ? files[0].path : null);
  const current = files.find((f) => f.path === currentPath);
  const active = state.maintenance;
  const canSave = active && Boolean(current);
  const revision = state.configRevision;
  const actions = canSave
    ? `<button class="btn primary" type="submit">Save config</button>
       <button class="btn ghost" type="button" data-action="maintenance-leave">Leave maintenance</button>`
    : active
      ? `<button class="btn primary" type="button" disabled>Save config</button>
         <button class="btn ghost" type="button" data-action="maintenance-leave">Leave maintenance</button>`
      : `<button class="btn primary" type="button" data-action="maintenance-enter">Enter maintenance</button>`;

  const tabs = files.map((f) => `<button type="button" class="subtab ${f.path === currentPath ? "active" : ""}" data-action="config-file" data-path="${esc(f.path)}">${esc(f.path)}</button>`).join("");
  const list = files.length ? `<div class="subtabs config-files">${tabs}</div>` : `<p class="empty">No config files.</p>`;
  const text = current ? current.content : "[]";

  return section("Definitive config", `<p class="hint">The config is split into editable files: <span class="mono">hosts.json</span>, <span class="mono">keys.json</span>, and one file per module under <span class="mono">modules/</span>. <span class="mono">state.json</span> holds only <span class="mono">schemaVersion</span> and <span class="mono">revision</span> and is managed by the controller. Secrets live in <span class="mono">vault.json</span> and runtime state in <span class="mono">runtime.json</span>; neither is editable here. The editor is read-only until maintenance mode is on. Revision: <span class="mono">${esc(String(revision))}</span>.</p>
    ${list}
    <form id="config-form">
      <textarea id="config-editor" class="config-editor" name="content" spellcheck="false" data-path="${esc(currentPath || "")}" ${canSave ? "" : "readonly"} aria-label="Config file JSON">${esc(text)}</textarea>
      <div class="form-actions action-row">${actions}</div>
    </form>`);
}

function settingsBackup() {
  const disabled = state.maintenance ? "disabled" : "";
  const importNote = state.maintenance
    ? `<p class="hint">Import is disabled while maintenance mode is active.</p>`
    : "";
  return section("Export", `<p class="hint">Download an encrypted archive of this instance. It contains <strong>private keys and SSH/sudo passwords</strong>, sealed with the password you choose here (PBKDF2-SHA256 + AES-256-GCM inside a ZIP). Anyone without that password cannot read it.</p>
    <form id="export-form" class="formgrid">
      <label>Password<input name="password" type="password" autocomplete="new-password" minlength="8" required placeholder="At least 8 characters"></label>
      <label>Confirm<input name="confirm" type="password" autocomplete="new-password" minlength="8" required></label>
      <div class="form-actions"><button class="btn primary" type="submit">Download export</button></div>
    </form>`)
    + section("Import", `<p class="hint">Restore or migrate from a Homelab export. Imported keys are re-encrypted with this instance's vault. Keys with an identical public key are reused, and hosts whose name already exists are skipped.</p>${importNote}
    <form id="import-form" class="formgrid">
      <label>Archive<input name="file" type="file" accept=".zip,application/zip" required ${disabled}></label>
      <label>Password<input name="password" type="password" autocomplete="current-password" required ${disabled}></label>
      <label class="checkline"><input type="checkbox" name="overwriteConfig" checked ${disabled}> Replace module config</label>
      <div class="form-actions"><button class="btn primary" type="submit" ${disabled}>Import archive</button></div>
    </form>`);
}

function settingsAudit() {
  const rows = state.audit.length
    ? state.audit.map((e) => `
        <tr>
          <td class="mono muted">${esc(new Date(e.ts).toLocaleString())}</td>
          <td>${esc(e.actor)}</td>
          <td><span class="tag">${esc(e.action)}</span></td>
          <td>${esc(e.target ?? "-")}</td>
        </tr>`).join("")
    : `<tr><td colspan="4" class="empty">No activity yet.</td></tr>`;
  return section("Audit log", `<table>
    <thead><tr><th>Time</th><th>Actor</th><th>Action</th><th>Target</th></tr></thead>
    <tbody>${rows}</tbody></table>`);
}

function settingsSession() {
  return section("Session", `<p class="hint">This controller requires an API token (<span class="mono">HOMELAB_TOKEN</span>). It is stored in this browser only. Use this page to rotate it or sign out.</p>
    <form id="token-form" class="token-form">
      <input id="token-input" type="password" placeholder="New API token" autocomplete="off">
      <button class="btn primary" type="submit">Update token</button>
      <button class="btn danger" type="button" data-action="sign-out">Sign out</button>
    </form>`);
}

function settingsAbout() {
  const caps = Object.entries(state.caps).sort(([a], [b]) => a.localeCompare(b));
  const capsHtml = caps.length
    ? caps.map(([name, on]) => `<span class="cap ${on ? "on" : ""}">${esc(name)}${on ? "" : " -"}</span>`).join("")
    : `<span class="muted small">No capabilities detected.</span>`;
  return section("About", `<div class="list">
      <div class="list-row"><div class="grow muted">Version</div><div class="mono">${esc(state.health.version || "-")}</div></div>
      <div class="list-row"><div class="grow muted">Controller</div><div>Go, stdlib only, embedded UI</div></div>
      <div class="list-row"><div class="grow muted">State</div><div class="mono">state.json + vault.json + runtime.json</div></div>
      <div class="list-row"><div class="grow muted">Fonts</div><div>Inter, JetBrains Mono (OFL-1.1)</div></div>
      <div class="list-row"><div class="grow muted">Icons</div><div>Simple Icons (CC0)</div></div>
    </div>`)
    + section("Capabilities", `<div class="caps">${capsHtml}</div>`);
}

export { viewSettings };
