import { modState, modUi } from "../state.js";
import { esc, short, timeAgo } from "../util.js";
import { section, panel, panelEmpty, splitSide } from "../layout.js";

function viewWireGuard(mod) {
  const ms = modState("wireguard");
  const updated = ms.updatedAt ? ` · updated ${timeAgo(ms.updatedAt)}` : "";
  let body = section(mod.name, "", {
    note: `Read-only. Private and preshared keys are never read or transferred. Discovery uses <span class="mono">wg show</span> and network/unit state only.${esc(updated)}`,
    action: `<button class="btn primary" data-action="module-run" data-module="wireguard" data-module-action="discover" ${ms.loading ? "disabled" : ""}>${ms.loading ? "Discovering..." : "Re-discover"}</button>`,
  });

  if (ms.loading) {
    body += `<div class="card"><p class="muted">Discovering WireGuard state over SSH...</p></div>`;
  } else if (ms.error) {
    body += `<div class="card"><div class="warnbox">${esc(ms.error)}</div></div>`;
  } else if (ms.data) {
    body += wireGuardBody(ms.data);
  } else {
    body += `<div class="card"><p class="empty">No discovery data yet.</p></div>`;
  }
  return body;
}

function wireGuardBody(data) {
  const detected = data.topology || { kind: "unknown", confidence: "low", reason: "", managedNodes: 0, externalNodes: 0, edges: 0, nodes: [], links: [] };
  const override = modUi("wireguard").topology || "auto";
  const effective = override === "auto" ? detected.kind : override;

  const topoBar = `<div class="topo wg-topo-bar">
    <div><div class="k">Detected</div><div class="strong">${esc(detected.kind)}</div><div class="muted small">${esc(detected.reason || "")}</div></div>
    <div><div class="k">Effective</div><div class="strong">${esc(effective)}</div></div>
    <label class="topo-override">Override
      <select id="wg-topo">
        ${["auto", "star", "mesh", "hybrid"].map((v) => `<option value="${v}" ${override === v ? "selected" : ""}>${v}</option>`).join("")}
      </select>
    </label>
    <div class="muted small wg-counts">${detected.managedNodes || 0} managed - ${detected.externalNodes || 0} external - ${detected.edges || 0} links</div>
  </div>`;

  const map = detected.nodes && detected.nodes.length
    ? `<div class="card wg-map"><h2>Topology map</h2>${wgGraph(detected, effective)}</div>`
    : `<div class="card wg-map"><p class="empty">No nodes discovered.</p></div>`;

  return `<div class="card wg-topo-card">${topoBar}</div>
    ${splitSide(map, wgPanel(detected, data.hosts || []))}`;
}

function wgGraph(topo, effective) {
  const nodes = (topo.nodes || []).slice();
  const links = topo.links || [];
  if (!nodes.length) return `<p class="empty">No nodes discovered.</p>`;

  const W = 1000, H = 560, cx = W / 2, cy = H / 2;
  const deg = new Map(nodes.map((n) => [n.id, 0]));
  for (const l of links) {
    if (deg.has(l.from)) deg.set(l.from, deg.get(l.from) + 1);
    if (deg.has(l.to)) deg.set(l.to, deg.get(l.to) + 1);
  }

  const byDegree = nodes.slice().sort((a, b) => (deg.get(b.id) || 0) - (deg.get(a.id) || 0));
  const hubId = effective === "star" && byDegree.length ? byDegree[0].id : null;

  const pos = new Map();
  const R = Math.min(W, H) / 2 - 90;

  if (hubId) {
    pos.set(hubId, { x: cx, y: cy });
    const others = nodes
      .filter((n) => n.id !== hubId)
      .sort((a, b) => (a.external ? 1 : 0) - (b.external ? 1 : 0) || (a.label || "").localeCompare(b.label || ""));
    const count = Math.max(others.length, 1);
    others.forEach((n, i) => {
      const ang = -Math.PI / 2 + (i / count) * Math.PI * 2;
      pos.set(n.id, { x: cx + Math.cos(ang) * R, y: cy + Math.sin(ang) * R });
    });
  } else {
    const ordered = nodes
      .slice()
      .sort((a, b) => (a.external ? 1 : 0) - (b.external ? 1 : 0) || (a.label || "").localeCompare(b.label || ""));
    const count = Math.max(ordered.length, 1);
    ordered.forEach((n, i) => {
      const ang = -Math.PI / 2 + (i / count) * Math.PI * 2;
      pos.set(n.id, { x: cx + Math.cos(ang) * R, y: cy + Math.sin(ang) * R });
    });
  }

  const linkSvg = links.map((l) => {
    const a = pos.get(l.from), b = pos.get(l.to);
    if (!a || !b) return "";
    const cls = l.via === "ip" ? "wg-link wg-ip" : "wg-link";
    return `<line class="${cls}" x1="${a.x.toFixed(1)}" y1="${a.y.toFixed(1)}" x2="${b.x.toFixed(1)}" y2="${b.y.toFixed(1)}"/>`;
  }).join("");

  const showExtLabels = nodes.length <= 30;
  const nodeSvg = nodes.map((n) => {
    const p = pos.get(n.id);
    if (!p) return "";
    const isHub = n.id === hubId;
    const cls = isHub ? "wg-node hub" : n.external ? "wg-node ext" : "wg-node managed";
    const r = isHub ? 18 : n.external ? 8 : 12;
    const label = n.label || n.hostName || n.publicKey || n.id;
    const sub = n.address || (n.wgAddresses && n.wgAddresses[0]) || "";
    const right = p.x >= cx;
    const lx = right ? p.x + r + 8 : p.x - r - 8;
    const anchor = right ? "start" : "end";
    const local = (n.localIPs && n.localIPs.length) ? n.localIPs.join(", ") : n.address;
    const tip = [n.hostName, local, n.managementAddress, (n.wgAddresses || []).join(", "), n.publicKey ? short(n.publicKey, 28) : ""].filter(Boolean).join(" | ");
    const showLabel = !n.external || showExtLabels;
    const selected = n.id === modUi("wireguard").selected;
    return `<g class="wg-group ${selected ? "selected" : ""}" data-node="${esc(n.id)}">
      <circle class="${cls}" cx="${p.x.toFixed(1)}" cy="${p.y.toFixed(1)}" r="${r}"><title>${esc(tip)}</title></circle>
      ${showLabel ? `<text class="wg-label" x="${lx.toFixed(1)}" y="${(p.y + 4).toFixed(1)}" text-anchor="${anchor}">${esc(label)}${sub ? ` <tspan class="wg-sub">${esc(sub)}</tspan>` : ""}</text>` : ""}
    </g>`;
  }).join("");

  return `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="xMidYMid meet" role="img" aria-label="WireGuard topology">
      <g class="wg-links">${linkSvg}</g>
      <g class="wg-nodes">${nodeSvg}</g>
    </svg>
    <div class="wg-legend">
      <span><i class="sw hub"></i>hub</span>
      <span><i class="sw managed"></i>managed</span>
      <span><i class="sw ext"></i>external peer</span>
      <span><i class="sw ip"></i>linked by IP</span>
      <span class="muted">click a node for details</span>
    </div>`;
}

function wgNodeAddress(n) {
  if (n.wgAddresses && n.wgAddresses.length) return n.wgAddresses[0];
  if (n.managementAddress) return n.managementAddress;
  if (n.address) return n.address;
  if (n.allowedIPs) return String(n.allowedIPs).split(",")[0].trim();
  return "";
}

function ipSortKey(ip) {
  const m = String(ip).match(/(\d+)\.(\d+)\.(\d+)\.(\d+)/);
  if (!m) return "999.999.999.999";
  return m.slice(1).map((p) => p.padStart(3, "0")).join(".");
}

function wgNodeList(topo) {
  const nodes = (topo.nodes || []).slice().sort((a, b) => ipSortKey(wgNodeAddress(a)).localeCompare(ipSortKey(wgNodeAddress(b))));
  if (!nodes.length) return panelEmpty("No nodes discovered yet.");
  const rows = nodes.map((n) => `<button class="pick-item wg-node-row" data-node="${esc(n.id)}">
      <span class="strong">${esc(n.label || n.hostName || n.id)}</span>
      <span class="muted small mono">${esc(wgNodeAddress(n) || "-")}</span>
      ${n.external ? `<span class="tag">external</span>` : ""}
    </button>`).join("");
  return panel(`<div class="panel-head"><div class="panel-title">Nodes</div><span class="muted small">${nodes.length}</span></div>
    <div class="pick wg-node-list">${rows}</div>`);
}

function wgPanel(topo, hosts) {
  const nodes = topo.nodes || [];
  const selectedId = modUi("wireguard").selected;
  if (!selectedId) {
    return wgNodeList(topo);
  }
  const node = nodes.find((n) => n.id === selectedId);
  if (!node) {
    return panelEmpty("Select a node.");
  }

  const close = `<div class="panel-head">
    <span class="tag">${node.external ? "external peer" : "managed"}</span>
    <button class="btn xs ghost" data-action="wg-clear">Close</button>
  </div>`;

  if (node.external) {
    const linked = (topo.links || [])
      .filter((l) => l.from === node.id || l.to === node.id)
      .map((l) => nodes.find((n) => n.id === (l.from === node.id ? l.to : l.from)))
      .filter(Boolean)
      .map((n) => n.label || n.hostName || n.id);
    return panel(`${close}
      <div class="panel-title">${esc(node.label || "external peer")}</div>
      <div class="kv"><span>Allowed IPs</span><span class="mono">${esc(node.allowedIPs || "-")}</span></div>
      <div class="kv"><span>Endpoint</span><span class="mono">${esc(node.endpoint || "-")}</span></div>
      <div class="kv"><span>Handshake</span><span>${esc(node.latestHandshake || "-")}</span></div>
      <div class="kv"><span>Transfer</span><span>${esc(node.transfer || "-")}</span></div>
      <div class="kv"><span>Connected to</span><span>${linked.length ? linked.map(esc).join(", ") : "-"}</span></div>
      <div class="kv"><span>Public key</span></div>
      <code class="wg-key">${esc(node.publicKey || "-")}</code>
    `);
  }

  const host = hosts.find((h) => h.hostId === node.hostId);
  const ifc = host && (host.interfaces || []).find((i) => i.name === node.interface);
  const peers = (ifc && ifc.peers) || [];
  const peerRows = peers.length
    ? peers.map((p) => `<div class="wg-peer">
        <div class="mono">${esc(p.allowedIPs || "-")}</div>
        <div class="muted small mono">${esc(p.endpoint || "no endpoint")}</div>
        <div class="muted small">${esc(p.latestHandshake || "no handshake")}${p.transfer ? ` - ${esc(p.transfer)}` : ""}</div>
      </div>`).join("")
    : `<p class="empty">No peers.</p>`;

  return panel(`${close}
    <div class="panel-title">${esc(node.hostName || node.label)}</div>
    <div class="kv"><span>Local IP</span><span class="mono">${esc(((node.localIPs && node.localIPs.length) ? node.localIPs.join(", ") : node.address) || "-")}</span></div>
    <div class="kv"><span>Management</span><span class="mono">${esc(node.managementAddress || "-")}</span></div>
    <div class="kv"><span>Interface</span><span class="mono">${esc(node.interface || "-")}</span></div>
    <div class="kv"><span>WG addresses</span><span class="mono">${esc((node.wgAddresses || []).join(", ") || "-")}</span></div>
    <div class="kv"><span>Listen port</span><span class="mono">${ifc ? esc(ifc.listenPort) : "-"}</span></div>
    <div class="kv"><span>Unit</span><span>${ifc ? esc((ifc.unitActive || "-") + " / " + (ifc.unitEnabled || "-")) : "-"}</span></div>
    <div class="kv"><span>Public key</span></div>
    <code class="wg-key">${esc(node.publicKey || "-")}</code>
    ${wgKeySource(ifc)}
    ${wgHooksBlock(node, ifc)}
    <div class="wg-panel-sub">Peers (${peers.length})</div>
    <div class="wg-peers">${peerRows}</div>
  `);
}

function wgHooksBlock(node, ifc) {
  const ui = modUi("wireguard");
  const isKeyHook = (l) => /\bwg\s+set\s+\S+\s+private-key\s+/.test(l);
  const postUp = ((ifc && ifc.postUp) || []).filter((l) => !isKeyHook(l));
  const postDown = (ifc && ifc.postDown) || [];

  if (ui.editingHooks) {
    return `<div class="wg-panel-sub">PostUp / PostDown</div>
      <form class="wg-hooks-form" data-host-id="${esc(node.hostId)}" data-interface="${esc(node.interface)}">
        <label class="wg-hook-label">PostUp (one command per line)
          <textarea name="postUp" spellcheck="false">${esc(postUp.join("\n"))}</textarea>
        </label>
        <label class="wg-hook-label">PostDown (one command per line)
          <textarea name="postDown" spellcheck="false">${esc(postDown.join("\n"))}</textarea>
        </label>
        <div class="form-actions action-row">
          <button class="btn primary" type="submit">Save hooks</button>
          <button class="btn ghost" type="button" data-action="wg-cancel-hooks">Cancel</button>
        </div>
        <p class="hint">Written to <span class="mono">/etc/wireguard/${esc(node.interface)}.conf</span> without restarting. Takes effect on the next interface restart. The private-key loader is shown separately and preserved on save.</p>
      </form>`;
  }

  const line = (label, lines) => `<div class="kv"><span>${label}</span><span class="mono small">${lines.length ? esc(lines.join(" ; ")) : "-"}</span></div>`;
  return `<div class="wg-panel-sub">PostUp / PostDown</div>
    ${line("PostUp", postUp)}
    ${line("PostDown", postDown)}
    <button class="btn xs" data-action="wg-edit-hooks">Edit hooks</button>`;
}

function wgKeySource(ifc) {
  if (!ifc || !ifc.keyHook) return "";
  const kf = ifc.keyFile || {};
  let status;
  if (kf.error) status = `<span class="bad">${esc(kf.error)}</span>`;
  else if (!kf.exists) status = `<span class="bad">missing</span>`;
  else if (kf.rootOnly) status = `<span class="muted">root-only (mode ${esc(kf.mode || "?")})</span>`;
  else status = `<span class="bad">readable beyond root (mode ${esc(kf.mode || "?")}, uid ${esc(kf.uid)})</span>`;
  return `<div class="wg-panel-sub">Private key source</div>
    <div class="kv"><span>File</span><span class="mono small">${esc(kf.path || "-")}</span></div>
    <div class="kv"><span>Access</span><span>${status}</span></div>
    <p class="hint">Loaded by <span class="mono">${esc(ifc.keyHook)}</span>. Only file metadata is checked; the key is never read.</p>`;
}

export { viewWireGuard };
