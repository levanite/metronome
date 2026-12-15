import { state } from "../state.js";
import { esc, timeAgo, distroChip, options, emptyRow } from "../util.js";
import { section } from "../layout.js";
import { openModal } from "../modal.js";

function viewHosts() {
  const rows = state.hosts.length
    ? state.hosts.map((h) => {
        const auth = [
          `<span class="tag">${h.authMethod === "password" ? "password" : "key"}</span>`,
          h.hasSshPassword ? `<span class="tag">ssh-pw</span>` : "",
          h.hasSudoPassword ? `<span class="tag">sudo-pw</span>` : "",
        ].filter(Boolean).join(" ");
        return `
        <tr>
          <td class="rail"><span class="rail-bar ${esc(h.status)}"></span></td>
          <td><span class="host-name">${esc(h.name)}</span>${distroChip(h.distro, h.distroName)}</td>
          <td class="addr">${esc(h.address)}:${esc(h.port)}</td>
          <td><span class="mono">${esc(h.username)}</span></td>
          <td>${h.groupName ? `<span class="tag">${esc(h.groupName)}</span>` : `<span class="muted">-</span>`}</td>
          <td>${auth}</td>
          <td><span class="state-cell"><span class="dot ${esc(h.status)}"></span>${esc(h.status)}</span>${h.checkedAt ? ` <span class="muted small">· ${timeAgo(h.checkedAt)}</span>` : ""}</td>
          <td class="actions-cell">
            <button class="btn xs" data-action="check" data-id="${esc(h.id)}">Check</button>
            <button class="btn xs ghost" data-action="test-login" data-id="${esc(h.id)}" ${h.keyId ? "" : "disabled"}>Test</button>
            <button class="btn xs danger" data-action="delete-host" data-id="${esc(h.id)}">Delete</button>
          </td>
        </tr>`;
      }).join("")
    : emptyRow(8, "No hosts yet.");

  return section("All hosts", `<table>
        <thead><tr><th></th><th>Host</th><th>Address</th><th>User</th><th>Group</th><th>Auth</th><th>State</th><th></th></tr></thead>
        <tbody>${rows}</tbody>
      </table>`);
}

function openHostEditor() {
  const keyOptions = options(state.keys);
  const body = `<form id="host-form">
    <div class="formgrid">
      <label>Name<input name="name" required placeholder="pihole-1"></label>
      <label>Address<input name="address" required placeholder="192.168.1.10"></label>
      <label>Port<input name="port" type="number" value="22" min="1" max="65535"></label>
      <label>User<input name="username" required placeholder="pi"></label>
      <label>Group<input name="groupName" placeholder="edge"></label>
      <label>Auth<select name="authMethod" id="host-auth"><option value="key">SSH key</option><option value="password">Password (less secure)</option></select></label>
      <label>Key<select name="keyId" id="host-key"><option value="generate">Generate New</option><option value="">(none)</option>${keyOptions}</select></label>
    </div>
    <p class="hint">Password SSH login is allowed but not recommended - keys are safer. <strong>Generate New</strong> creates an ed25519 key named after the host. Set SSH/sudo passwords under <strong>Secrets</strong>.</p>
    <div class="modal-actions">
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
      <button class="btn primary" type="submit">Add host</button>
    </div>
  </form>`;
  openModal({ owner: "hosts", title: "Add host", subtitle: "Connect a machine to the fleet.", body });
}

export { viewHosts, openHostEditor };
