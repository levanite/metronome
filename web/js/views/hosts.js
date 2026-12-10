import { state } from "../state.js";
import { esc, timeAgo, distroChip } from "../util.js";
import { section } from "../layout.js";

function viewHosts() {
  const keyOptions = state.keys.map((k) => `<option value="${esc(k.id)}">${esc(k.name)}</option>`).join("");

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
    : `<tr><td colspan="8" class="empty">No hosts yet.</td></tr>`;

  return section("Hosts", `<table>
        <thead><tr><th></th><th>Host</th><th>Address</th><th>User</th><th>Group</th><th>Auth</th><th>State</th><th></th></tr></thead>
        <tbody>${rows}</tbody>
      </table>`)
    + section("Add host", `<form id="host-form" class="formgrid">
        <label>Name<input name="name" required placeholder="pihole-1"></label>
        <label>Address<input name="address" required placeholder="192.168.1.10"></label>
        <label>Port<input name="port" type="number" value="22" min="1" max="65535"></label>
        <label>User<input name="username" required placeholder="pi"></label>
        <label>Group<input name="groupName" placeholder="edge"></label>
        <label>Auth<select name="authMethod" id="host-auth"><option value="key">SSH key</option><option value="password">Password (less secure)</option></select></label>
        <label>Key<select name="keyId" id="host-key"><option value="generate">Generate New</option><option value="">(none)</option>${keyOptions}</select></label>
        <div class="form-actions"><button class="btn primary" type="submit">Add host</button></div>
      </form>
      <p class="hint">Password SSH login is allowed but not recommended - keys are safer. <strong>Generate New</strong> creates an ed25519 key named after the host. Set SSH/sudo passwords under <strong>Secrets</strong>.</p>`);
}

export { viewHosts };
