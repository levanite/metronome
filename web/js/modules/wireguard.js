import { state, modState, modUi } from "../state.js";
import { asArray, esc, short, timeAgo, copyButton } from "../util.js";
import { section, panel, panelEmpty, splitSide } from "../layout.js";
import { openModal, closeModal, modalOpen } from "../modal.js";

function viewWireGuard(mod) {
  syncProvisionModal(modUi("wireguard").provision, state.hosts);
  syncAdoptModal(modUi("wireguard").adopt, modState("wireguard").data);
  const ms = modState("wireguard");
  const updated = ms.updatedAt ? ` · updated ${timeAgo(ms.updatedAt)}` : "";
  let body = section(mod.name, "", {
    note: `Read-only. Private and preshared keys are never read or transferred. Discovery uses <span class="mono">wg show</span> and network/unit state only.${esc(updated)}`,
    action: `<div class="action-row"><button class="btn" data-action="wg-adopt-open">Add existing network</button><button class="btn primary" data-action="module-run" data-module="wireguard" data-module-action="discover" ${ms.loading ? "disabled" : ""}>${ms.loading ? "Discovering..." : "Re-discover"}</button></div>`,
  });

  if (ms.loading && !ms.data) {
    body += `<div class="card"><p class="muted">Discovering WireGuard state over SSH...</p></div>`;
  } else if (ms.error && !ms.data) {
    body += `<div class="card"><div class="warnbox">${esc(ms.error)}</div></div>`;
  } else if (ms.data) {
    if (ms.error) body += section("Last action", `<div class="warnbox">${esc(ms.error)}</div>`);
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
    <div class="muted small wg-counts">${detected.managedNodes || 0} registered - ${detected.externalNodes || 0} external - ${detected.edges || 0} links</div>
  </div>`;

  const map = asArray(detected.nodes).length
    ? `<div class="card wg-map"><h2>Topology map</h2>${wgGraph(detected, effective)}</div>`
    : `<div class="card wg-map"><p class="empty">No nodes discovered.</p></div>`;

  return `<div class="wg-top"><div class="card wg-topo-card">${topoBar}</div>${wgDrift(data)}</div>
    ${splitSide(map, wgPanel(detected, asArray(data.hosts)))}`;
}

function wgGraph(topo, effective) {
  const nodes = asArray(topo.nodes).slice();
  const links = asArray(topo.links);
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
      <span><i class="sw managed"></i>registered</span>
      <span><i class="sw ext"></i>external peer</span>
      <span><i class="sw ip"></i>linked by IP</span>
      <span class="muted">click a node for details</span>
    </div>`;
}

function wgDrift(data) {
  const cfg = state.configDoc && state.configDoc.config && state.configDoc.config.wireguard;
  const desired = cfg && typeof cfg === "object" ? cfg : {};
  const keys = Object.keys(desired).filter((k) => k !== "hooks" && k !== "interfaces" && k.includes("/"));
  if (!keys.length) return "";

  const byHost = new Map(asArray(data.hosts).map((h) => [h.hostId, h]));
  const rows = [];
  for (const key of keys) {
    const slash = key.lastIndexOf("/");
    const hostId = key.slice(0, slash);
    const name = key.slice(slash + 1);
    const want = desired[key] || {};
    const host = byHost.get(hostId);
    const label = `${host ? host.hostName : hostId} / ${name}`;
    if (!host) {
      rows.push(wgDriftRow(label, "host is no longer registered", false, null, null));
      continue;
    }
    if (!host.ok) {
      rows.push(wgDriftRow(label, host.error || "host unreachable", false, null, null));
      continue;
    }
    const actual = (host.interfaces || []).find((i) => i.name === name);
    if (!actual) {
      rows.push(wgDriftRow(label, "interface is missing on the host", false, null, null));
      continue;
    }
    const details = [];
    let canAdd = false;
    let needsConfig = false;
    if (!sameSet(want.addresses || [], actual.addresses || [])) {
      details.push("addresses differ");
      needsConfig = true;
    }
    if ((want.listenPort || 0) !== (actual.listenPort || 0)) {
      details.push("listen port differs");
      needsConfig = true;
    }
    const wantPeers = new Map(asArray(want.peers).map((p) => [p.publicKey, p]));
    const actualPeers = new Map(asArray(actual.peers).map((p) => [p.publicKey, p]));
    const missing = [...wantPeers.keys()].filter((k) => !actualPeers.has(k));
    const extra = [...actualPeers.keys()].filter((k) => !wantPeers.has(k));
    const cidrDiffs = [...wantPeers.keys()].filter((k) => {
      if (!actualPeers.has(k)) return false;
      const a = splitCidrs(actualPeers.get(k).allowedIPs || "");
      return !sameSet(wantPeers.get(k).allowedIPs || [], a);
    });
    if (missing.length) {
      details.push(`${missing.length} peer(s) missing on host`);
      canAdd = true;
    }
    if (extra.length) {
      details.push(`${extra.length} extra peer(s) on host`);
      needsConfig = true;
    }
    if (cidrDiffs.length) {
      details.push(`${cidrDiffs.length} peer allowedIPs differ`);
      needsConfig = true;
    }
    if (details.length) {
      rows.push(wgDriftRow(label, details.join(" · "), canAdd, hostId, name, needsConfig));
    }
  }

  if (!rows.length) {
    return section("Drift", `<p class="hint">Saved WireGuard config matches discovery.</p>`, { cls: "wg-drift" });
  }
  return section("Drift", `<p class="hint">${rows.length} interface${rows.length === 1 ? "" : "s"} differ from discovery. Missing peers can be added to config; other differences need the config editor.</p><div class="drift-list">${rows.join("")}</div>`, { cls: "wg-drift" });
}

function wgDriftRow(label, detail, canAdd, hostId, iface, needsConfig = false) {
  const actions = [];
  if (canAdd) {
    actions.push(`<button class="btn xs" data-action="wireguard-drift-adopt" data-host="${esc(hostId || "")}" data-interface="${esc(iface || "")}">Add missing</button>`);
  }
  if (needsConfig) {
    actions.push(`<button class="btn xs ghost" data-action="open-config">Open config</button>`);
  }
  return `<div class="drift-row">
    <div class="grow"><div class="strong">${esc(label)}</div><div class="muted small">${esc(detail)}</div></div>
    ${actions.length ? `<div class="action-row">${actions.join("")}</div>` : ""}
  </div>`;
}

function splitCidrs(value) {
  return String(value || "").split(",").map((s) => s.trim()).filter(Boolean);
}

function sameSet(a, b) {
  const x = [...a].map(String).sort();
  const y = [...b].map(String).sort();
  return x.length === y.length && x.every((v, i) => v === y[i]);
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
  const foot = `<div class="wg-node-list-foot"><button class="btn primary wg-provision-btn" data-action="wg-provision-open">Provision host</button></div>`;
  if (!nodes.length) return panel(`<div class="panel-empty"><p class="muted">No nodes discovered yet.</p></div>${foot}`, "wg-nodes-panel");
  const rows = nodes.map((n) => `<button class="pick-item wg-node-row" data-node="${esc(n.id)}">
      <span class="strong">${esc(n.label || n.hostName || n.id)}</span>
      <span class="muted small mono">${esc(wgNodeAddress(n) || "-")}</span>
      ${n.external ? `<span class="tag">external</span>` : n.readOnly ? `<span class="tag">read-only</span>` : ""}
    </button>`).join("");
  return panel(`<div class="panel-head"><div class="panel-title">Nodes</div><span class="muted small">${nodes.length}</span></div>
    <div class="pick wg-node-list">${rows}</div>${foot}`, "wg-nodes-panel");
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

  if (node.external) {
    const linked = (topo.links || [])
      .filter((l) => l.from === node.id || l.to === node.id)
      .map((l) => nodes.find((n) => n.id === (l.from === node.id ? l.to : l.from)))
      .filter(Boolean)
      .map((n) => n.label || n.hostName || n.id);
    const connection = [
      wgField("Allowed IPs", node.allowedIPs),
      wgField("Endpoint", node.endpoint),
      wgField("Handshake", node.latestHandshake, false),
      wgField("Transfer", node.transfer, false),
      wgField("Connected to", linked.length ? linked.join(", ") : "none", false),
    ].join("");
    return panel(`${wgPanelHead("external peer")}
      <div class="panel-title wg-node-title">${esc(node.label || "external peer")}</div>
      <div class="wg-node-sub">External peer</div>
      ${wgSection("Connection", connection)}
      ${wgKeySection(node.publicKey)}`);
  }

  const host = hosts.find((h) => h.hostId === node.hostId);
  const ifc = host && (host.interfaces || []).find((i) => i.name === node.interface);
  const peers = (ifc && ifc.peers) || [];
  const localIPs = (node.localIPs && node.localIPs.length) ? node.localIPs.join(", ") : node.address;
  const primary = wgNodeAddress(node);

  const addresses = [
    wgField("Management", node.managementAddress),
    wgField("WireGuard", (node.wgAddresses || []).join(", ")),
    wgField("Local IP", localIPs),
  ].join("");

  const iface = [
    wgField("Name", node.interface),
    wgField("Listen port", ifc ? String(ifc.listenPort) : ""),
    wgUnitField(ifc),
  ].join("");

  const peerRows = peers.length
    ? peers.map((p) => `<div class="wg-peer">
        <div class="wg-peer-ip mono">${esc(p.allowedIPs || "-")}</div>
        <div class="wg-peer-meta">
          <span class="mono">${esc(p.endpoint || "no endpoint")}</span>
          <span>${esc(p.latestHandshake || "no handshake")}${p.transfer ? ` · ${esc(p.transfer)}` : ""}</span>
        </div>
      </div>`).join("")
    : `<p class="empty small">No peers.</p>`;

  return panel(`${wgPanelHead("registered host")}
    <div class="panel-title wg-node-title">${esc(node.hostName || node.label)}</div>
    <div class="wg-node-sub mono">${esc(primary)}</div>
    ${node.readOnly ? `<div class="wg-node-sub">Read-only - config and key owned outside wg-quick</div>` : ""}
    ${wgSection("Addresses", addresses)}
    ${wgSection("Interface", iface)}
    ${wgKeySection(node.publicKey)}
    ${wgKeySource(ifc)}
    ${wgHooksBlock(node, ifc)}
    ${wgSection(`Peers (${peers.length})`, `<div class="wg-peers">${peerRows}</div>`)}`);
}

function wgPanelHead(tag) {
  return `<div class="panel-head wg-panel-head">
    <span class="tag">${esc(tag)}</span>
    <button class="btn xs ghost" data-action="wg-clear">Close</button>
  </div>`;
}

function wgField(label, value, mono = true) {
  if (value === undefined || value === null || value === "") return "";
  return `<div class="wg-field">
    <span class="wg-field-k">${esc(label)}</span>
    <span class="wg-field-v${mono ? " mono" : ""}">${esc(value)}</span>
  </div>`;
}

function wgFieldHtml(label, html) {
  return `<div class="wg-field">
    <span class="wg-field-k">${esc(label)}</span>
    <span class="wg-field-v">${html}</span>
  </div>`;
}

function wgSection(title, body, extra = "") {
  if (!body && !extra) return "";
  return `<section class="wg-sec">
    <div class="wg-sec-head">
      <div class="wg-sec-title">${esc(title)}</div>
      ${extra}
    </div>
    ${body}
  </section>`;
}

function wgUnitField(ifc) {
  if (!ifc) return "";
  const active = String(ifc.unitActive || "unknown");
  const dot = active === "active" ? "up" : active === "failed" ? "down" : "unknown";
  const enabled = ifc.unitEnabled || "unknown";
  return `<div class="wg-field">
    <span class="wg-field-k">Unit</span>
    <span class="wg-field-v"><span class="dot ${dot}"></span>${esc(active)} <span class="muted">· ${esc(enabled)}</span></span>
  </div>`;
}

function wgKeySection(key) {
  if (!key) return "";
  return wgSection("Public key", `<div class="wg-key-row">
      <code class="wg-key">${esc(key)}</code>
      ${copyButton(key)}
    </div>`);
}

function wgHooksBlock(node, ifc) {
  if (!ifc || !ifc.configFile) {
    return wgSection("Hooks", `<p class="hint">This interface has no wg-quick config. The controller records it but does not edit its hooks.</p>`);
  }
  const ui = modUi("wireguard");
  const isKeyHook = (l) => /\bwg\s+set\s+\S+\s+private-key\s+/.test(l);
  const postUp = ((ifc && ifc.postUp) || []).filter((l) => !isKeyHook(l));
  const postDown = (ifc && ifc.postDown) || [];
  const draft = ui.hookDraft || { postUp, postDown };

  if (ui.editingHooks) {
    const keyNote = ifc && ifc.keyHook
      ? `<p class="hint wg-note">Private-key loader kept on save: <span class="mono">${esc(ifc.keyHook)}</span></p>`
      : "";
    return wgSection("Hooks", `<form class="wg-hooks-form" data-host-id="${esc(node.hostId)}" data-interface="${esc(node.interface)}">
      <p class="hint wg-note">One command per line. Lines are written to the interface config as-is.</p>
      <label class="wg-hook-field">
        <span class="wg-hook-field-head"><span>PostUp</span><span class="muted small" data-hook-count="postUp">${wgHookLineCount(draft.postUp)}</span></span>
        <textarea name="postUp" rows="3" spellcheck="false" placeholder="iptables -A FORWARD -i %i -j ACCEPT">${esc(draft.postUp.join("\n"))}</textarea>
      </label>
      <label class="wg-hook-field">
        <span class="wg-hook-field-head"><span>PostDown</span><span class="muted small" data-hook-count="postDown">${wgHookLineCount(draft.postDown)}</span></span>
        <textarea name="postDown" rows="3" spellcheck="false" placeholder="iptables -D FORWARD -i %i -j ACCEPT">${esc(draft.postDown.join("\n"))}</textarea>
      </label>
      <div class="form-actions action-row">
        <button class="btn primary" type="submit">Save hooks</button>
        <button class="btn ghost" type="button" data-action="wg-cancel-hooks">Cancel</button>
      </div>
      ${keyNote}
      <p class="hint wg-note">Writes to <span class="mono">/etc/wireguard/${esc(node.interface)}.conf</span> without restarting. Takes effect on the next interface restart.</p>
    </form>`);
  }

  const body = `<div class="wg-hook-view">
    <div class="wg-hook-row"><span class="wg-field-k">PostUp</span>${wgHookLines(postUp)}</div>
    <div class="wg-hook-row"><span class="wg-field-k">PostDown</span>${wgHookLines(postDown)}</div>
  </div>`;
  return wgSection("Hooks", body, `<button class="btn xs" data-action="wg-edit-hooks">Edit</button>`);
}

function wgHookLineCount(lines) {
  const n = lines.length;
  return `${n} line${n === 1 ? "" : "s"}`;
}

function wgHookLines(lines) {
  if (!lines.length) return `<span class="muted small">None</span>`;
  return `<div class="wg-hook-lines">${lines.map((l) => `<code>${esc(l)}</code>`).join("")}</div>`;
}

function wgKeyStatus(kf) {
  if (kf.error) return `<span class="wg-badge bad plain">${esc(kf.error)}</span>`;
  if (!kf.exists) return `<span class="wg-badge bad">missing</span>`;
  if (kf.rootOnly) return `<span class="wg-badge good">root-only · mode ${esc(kf.mode || "?")}</span>`;
  return `<span class="wg-badge bad">readable beyond root · mode ${esc(kf.mode || "?")} · uid ${esc(kf.uid)}</span>`;
}

function wgKeySource(ifc) {
  if (ifc && !ifc.configFile) {
    return wgSection("Private key source", `<p class="hint">No wg-quick config; the key is owned outside the controller.</p>`);
  }
  if (!ifc || !ifc.keyHook) return "";
  const kf = ifc.keyFile || {};
  const body = `${wgField("File", kf.path || "-")}
    ${wgFieldHtml("Access", wgKeyStatus(kf))}
    <p class="hint wg-note">Loaded by <span class="mono">${esc(ifc.keyHook)}</span>. Only file metadata is checked; the key is never read.</p>`;
  return wgSection("Private key source", body);
}

function syncProvisionModal(p, hosts) {
  if (!p || !p.open) {
    if (modalOpen("wireguard-provision")) closeModal();
    return;
  }
  const options = (hosts || []).map((h) => `<option value="${esc(h.id)}" ${p.hostId === h.id ? "selected" : ""}>${esc(h.name)}</option>`).join("");
  let body = `<p class="hint">Choose a host to inspect its WireGuard state and test reachability from it.</p>`;
  if (p.hostId && p.loading) {
    body = `<p class="muted">Inspecting the host and testing reachability...</p>`;
  } else if (p.target) {
    body = wgProvisionForm(p, p.target);
  }
  openModal({
    owner: "wireguard-provision",
    size: "lg",
    title: "Provision WireGuard host",
    subtitle: "Create a new interface and link it to selected hosts.",
    body: `${p.error ? `<div class="warnbox">${esc(p.error)}</div>` : ""}
      <label class="provision-host">
        <span class="provision-label">Host</span>
        <select id="wg-provision-host">
          <option value="">Select a host…</option>
          ${options}
        </select>
      </label>
      ${body}`,
    onClose: () => { modUi("wireguard").provision = null; },
  });
}

function wgProvisionForm(p, target) {
  const canProvision = target.wgAvailable && target.wgQuickAvailable;
  const existing = (target.existingConfigs || []).length
    ? `<div class="provision-note warn">Existing configs: <span class="mono">${target.existingConfigs.map(esc).join(", ")}</span>. Choose another interface; nothing is overwritten.</div>`
    : "";
  const active = (target.interfaces || []).length
    ? `<div class="provision-note">Active interfaces: <span class="mono">${target.interfaces.map((i) => `${esc(i.name)}${(i.addresses || []).length ? ` (${i.addresses.map(esc).join(", ")})` : ""}`).join(" · ")}</span></div>`
    : "";
  const missing = !target.wgAvailable
    ? `<div class="warnbox">WireGuard tools are not installed on this host. Install wireguard-tools first.</div>`
    : !target.wgQuickAvailable
      ? `<div class="warnbox">wg-quick is not installed on this host.</div>`
      : "";
  const discoverError = target.error && target.wgAvailable ? `<div class="warnbox">${esc(target.error)}</div>` : "";
  const linkRows = (target.links || []).length
    ? target.links.map((l) => {
        const checked = (p.linkTo || []).includes(l.hostId);
        const reachable = (l.reachable || []).filter((r) => r.ok).map((r) => r.ip);
        let status = "unreachable";
        let tone = "bad";
        if (!l.hasWireGuard) {
          status = "no wg";
          tone = "";
        } else if (target.reachabilityError) {
          status = "unknown";
          tone = "";
        } else if (reachable.length) {
          status = "reachable";
          tone = "good";
        }
        const allIPs = [l.address, ...(l.localIPs || [])].filter(Boolean);
        const tested = (l.reachable || []).map((r) => `${r.ip} ${r.ok ? "ok" : "no"}`).join(", ");
        const title = [allIPs.join(", "), tested, l.error].filter(Boolean).join(" | ");
        const wg = (l.wgAddresses || []).join(", ");
        const meta = [l.address, wg ? `wg ${wg}` : ""].filter(Boolean).join(" · ");
        return `<label class="provision-link ${l.hasWireGuard ? "" : "off"}" title="${esc(title)}">
          <input type="checkbox" data-provision-link="${esc(l.hostId)}" ${checked ? "checked" : ""} ${l.hasWireGuard ? "" : "disabled"}>
          <span class="provision-link-main">
            <span class="provision-link-head">
              <span class="strong">${esc(l.hostName)}</span>
              <span class="provision-reach ${tone}">${esc(status)}</span>
            </span>
            <span class="muted small mono">${esc(meta)}</span>
          </span>
        </label>`;
      }).join("")
    : `<p class="muted small">No other hosts configured.</p>`;
  const iface = p.interface ?? target.suggestedInterface ?? "";
  const address = p.address ?? target.suggestedAddress ?? "";
  const port = p.listenPort ?? target.suggestedPort ?? 51820;
  return `<form id="wg-provision-form" class="provision-form">
    ${existing}${active}${missing}${discoverError}
    <div class="provision-grid">
      <label>Interface<input name="interface" value="${esc(iface)}" spellcheck="false" placeholder="wg0"></label>
      <label>Address (CIDR)<input name="address" value="${esc(address)}" spellcheck="false" placeholder="10.1.0.6/24"></label>
      <label>Listen port<input name="listenPort" type="number" min="1" max="65535" value="${esc(port)}"></label>
    </div>
    <p class="hint">The address must use the same subnet as a linked host. A key is generated on the target and loaded from PostUp; it is never read here.</p>
    <div class="provision-section-head">Link to</div>
    <div class="provision-links">${linkRows}</div>
    <details class="provision-hooks">
      <summary>PostUp / PostDown hooks (optional)</summary>
      <label>PostUp<textarea name="postUp" rows="3" spellcheck="false" placeholder="nft -f /etc/nftables.d/90-homelab.conf">${esc(p.postUp || "")}</textarea></label>
      <label>PostDown<textarea name="postDown" rows="3" spellcheck="false" placeholder="nft delete table inet homelab">${esc(p.postDown || "")}</textarea></label>
    </details>
    <div class="modal-actions">
      <button class="btn primary" type="submit" ${canProvision && !p.submitting ? "" : "disabled"}>${p.submitting ? "Provisioning..." : "Provision host"}</button>
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
    </div>
  </form>`;
}

function syncAdoptModal(p, data) {
  if (!p || !p.open) {
    if (modalOpen("wireguard-adopt")) closeModal();
    return;
  }
  const options = [];
  for (const h of asArray(data && data.hosts)) {
    if (!h.ok) continue;
    for (const i of h.interfaces || []) {
      options.push({ hostId: h.hostId, hostName: h.hostName, iface: i.name, addrs: (i.addresses || []).join(", ") });
    }
  }
  const selected = p.hostId && p.interface ? `${p.hostId}|${p.interface}` : "";
  const opts = options.map((o) => {
    const value = `${o.hostId}|${o.iface}`;
    return `<option value="${esc(value)}" ${selected === value ? "selected" : ""}>${esc(o.hostName)} / ${esc(o.iface)}${o.addrs ? ` (${esc(o.addrs)})` : ""}</option>`;
  }).join("");
  const target = options.length
    ? `<label class="provision-host"><span class="provision-label">Interface</span><select id="wg-adopt-target"><option value="">Select a discovered interface…</option>${opts}</select></label>`
    : `<p class="muted">No WireGuard interfaces discovered. Run discovery first.</p>`;
  const preview = p.preview ? wgAdoptPreview(p.preview, p.externalize !== false) : "";
  const body = `${p.error ? `<div class="warnbox">${esc(p.error)}</div>` : ""}
    <p class="hint">Copies the selected network into the definitive config. Existing entries are kept; only missing interfaces and peers are added.</p>
    ${target}
    ${p.loading ? `<p class="muted">Scanning the network...</p>` : preview}
    <div class="modal-actions">
      <button class="btn" type="submit" value="preview" ${p.loading || !p.hostId || !p.interface ? "disabled" : ""}>${p.preview ? "Refresh preview" : "Preview"}</button>
      <button class="btn primary" type="submit" value="adopt" ${p.loading || !p.preview ? "disabled" : ""}>Add to config</button>
      <button class="btn ghost" type="button" data-modal-close>Cancel</button>
    </div>`;
  openModal({
    owner: "wireguard-adopt",
    size: "lg",
    title: "Add existing network",
    subtitle: "Copy discovered interfaces into the definitive config without overwriting existing entries.",
    body: `<form id="wg-adopt-form">${body}</form>`,
    onClose: () => { modUi("wireguard").adopt = null; },
  });
}

function wgAdoptPreview(p, externalize) {
  const members = (p.members || []).map((m) => `
    <div class="wg-adopt-row">
      <div class="wg-adopt-head"><span class="strong">${esc(m.hostName)} / ${esc(m.interface)}</span><span class="tag">${m.exists ? "merge" : "new"}</span>${m.readOnly ? `<span class="tag">read-only</span>` : ""}</div>
      <div class="wg-adopt-sub mono">${esc((m.addresses || []).join(", ") || "-")} · port ${esc(String(m.listenPort || "-"))}</div>
      <div class="wg-adopt-sub">${m.peers} peers · ${m.newPeers} new${m.conflicts && m.conflicts.length ? ` · ${m.conflicts.length} conflict(s)` : ""}</div>
      ${m.readOnly
        ? `<div class="wg-adopt-sub">config: managed outside wg-quick; left as-is</div>`
        : `<div class="wg-adopt-sub">key: ${esc(m.keyMode)}${m.keyFile ? ` · ${esc(m.keyFile)}` : ""}${m.keyWarning ? ` · ${esc(m.keyWarning)}` : ""}</div>`}
    </div>`).join("");
  const inline = p.inlineKeys || 0;
  const keyBox = inline > 0
    ? `<div class="warnbox">${inline} interface${inline === 1 ? "" : "s"} keep the private key inline. Adopting can move each key to <span class="mono">/etc/wireguard/&lt;iface&gt;.key</span> (0600) and add the PostUp key hook. The key stays on the host and is never sent to the controller.
        <label class="checkline"><input type="checkbox" name="externalizeKey" ${externalize ? "checked" : ""}> Move inline keys to key files</label></div>`
    : "";
  return `<div class="wg-adopt-members">${members || `<p class="empty small">No interfaces found.</p>`}</div>${keyBox}`;
}

export { viewWireGuard };
