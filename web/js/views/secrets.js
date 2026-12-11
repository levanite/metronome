import { state } from "../state.js";
import { esc, copyButton } from "../util.js";
import { section, panel, panelEmpty, splitList } from "../layout.js";
import { moduleSecretPanels } from "../registry.js";

function credentialEditor(host) {
  const warning = host.authMethod === "password"
    ? `<div class="warnbox">SSH password login is less secure. Prefer SSH keys where possible; this is allowed for convenience.</div>`
    : "";

  return `<div class="cred-editor">
    ${warning}
    <p class="hint">Stored encrypted at rest and never returned by the API. Leave a field blank to keep the current value.</p>
    <form id="credentials-form" data-id="${esc(host.id)}" class="formgrid cred-form">
      <label>SSH password<input name="sshPassword" type="password" autocomplete="new-password" placeholder="${host.hasSshPassword ? "set - enter to replace" : "not set"}"></label>
      <label class="checkline"><input type="checkbox" name="clearSsh"> Clear SSH password</label>
      <label>Sudo password<input name="sudoPassword" type="password" autocomplete="new-password" placeholder="${host.hasSudoPassword ? "set - enter to replace" : "not set"}"></label>
      <label class="checkline"><input type="checkbox" name="clearSudo"> Clear sudo password</label>
      <div class="form-actions">
        <button class="btn primary" type="submit">Save credentials</button>
      </div>
    </form>
  </div>`;
}

function viewSecrets() {
  const selectedId = state.secHostId;
  const selected = state.hosts.find((h) => h.id === selectedId) || null;

  const hostItems = state.hosts.length
    ? state.hosts.map((h) => {
        const assigned = h.keyId ? state.keys.find((k) => k.id === h.keyId) : null;
        const tags = [
          `<span class="tag">auth: ${h.authMethod === "password" ? "password" : "key"}</span>`,
          h.hasSshPassword ? `<span class="tag">ssh-pw</span>` : "",
          h.hasSudoPassword ? `<span class="tag">sudo-pw</span>` : "",
          assigned ? `<span class="tag">key: ${esc(assigned.name)}</span>` : `<span class="tag">no key</span>`,
        ].filter(Boolean).join(" ");
        return `<button type="button" class="pick-item sec-host ${h.id === selectedId ? "active" : ""}" data-action="select-secret-host" data-id="${esc(h.id)}">
          <span class="strong">${esc(h.name)}</span>
          <span class="muted mono small">${esc(h.username)}@${esc(h.address)}</span>
          <span class="meta">${tags}</span>
        </button>`;
      }).join("")
    : `<p class="empty">No hosts yet. Add one under Hosts.</p>`;

  return splitList(
    section("Hosts", `<div class="pick">${hostItems}</div>`),
    secPanel(selected),
  ) + moduleSecretPanels();
}

function secPanel(host) {
  if (!host) {
    return panelEmpty("Select a host to manage its SSH key and passwords.", "Secrets are encrypted at rest and never returned.");
  }

  const key = host.keyId ? state.keys.find((k) => k.id === host.keyId) : null;
  const keyUsers = key ? state.hosts.filter((h) => h.keyId === key.id).length : 0;
  const nameRow = key
    ? (state.renameKeyId === key.id
        ? `<form id="rename-key-form" data-id="${esc(key.id)}" class="rename-form">
             <input name="name" value="${esc(key.name)}" required maxlength="100">
             <button class="btn primary xs" type="submit">Save</button>
             <button class="btn ghost xs" type="button" data-action="cancel-rename-key">Cancel</button>
           </form>`
        : `<div class="kv"><span>Name</span><span class="strong">${esc(key.name)}</span></div>`)
    : "";
  const keySection = key
    ? `${nameRow}
       <div class="kv"><span>Type</span><span class="mono">${esc(key.type)}</span></div>
       <div class="sec-key-row">
         <code class="sec-pubkey">${esc(key.publicKey)}</code>
         ${copyButton(key.publicKey)}
       </div>
       <div class="sec-actions">
         <button class="btn xs ghost" data-action="rename-key" data-id="${esc(key.id)}">Rename</button>
         <button class="btn xs ghost" data-action="rotate-key" data-id="${esc(host.id)}">Rotate key</button>
         <button class="btn xs danger" data-action="delete-key" data-id="${esc(key.id)}">Delete key</button>
       </div>
       ${keyUsers > 1 ? `<p class="hint">This key is assigned to ${keyUsers} hosts; renaming affects all of them.</p>` : ""}`
    : `<p class="muted small">No SSH key assigned.</p>
       <div class="sec-actions">
         <button class="btn xs primary" data-action="rotate-key" data-id="${esc(host.id)}">Generate &amp; install key</button>
       </div>
       <p class="hint">Installs a new key using the current key or SSH password, then verifies it.</p>`;

  return panel(`<div class="panel-head">
      <div>
        <div class="panel-title">${esc(host.name)}</div>
        <div class="muted mono small">${esc(host.username)}@${esc(host.address)}</div>
      </div>
      <button class="btn xs ghost" data-action="clear-secret-host">Close</button>
    </div>
    <div class="sec-section">
      <h2>SSH key</h2>
      ${keySection}
    </div>
    <div class="sec-section">
      <h2>Credentials</h2>
      ${credentialEditor(host)}
    </div>`);
}

export { viewSecrets };
