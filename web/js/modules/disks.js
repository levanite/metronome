import { modState, modUi } from "../state.js";
import { asArray, esc, fmtBytes, timeAgo } from "../util.js";
import { section, panel, panelEmpty, splitList } from "../layout.js";

export function viewDisks(mod) {
  const ms = modState("disks");
  const updated = ms.updatedAt ? ` · updated ${timeAgo(ms.updatedAt)}` : "";
  const header = section(mod.name, "", {
    cls: "disk-head",
    note: `Read-only. Select a host, then expand a disk for SMART and filesystem details.${esc(updated)}`,
    action: `<button class="btn primary" data-action="module-run" data-module="disks" data-module-action="discover" ${ms.loading ? "disabled" : ""}>${ms.loading ? "Scanning..." : "Re-scan"}</button>`,
  });

  let list;
  let detail;
  if (ms.loading) {
    list = section("Hosts", `<p class="muted">Scanning storage over SSH...</p>`, { cls: "disk-list" });
    detail = panelEmpty("Scanning...");
  } else if (ms.error && !ms.data) {
    list = section("Hosts", `<div class="warnbox">${esc(ms.error)}</div>`, { cls: "disk-list" });
    detail = panelEmpty("No data.");
  } else if (ms.data) {
    const hosts = asArray(ms.data.hosts);
    const rows = hosts.length ? hosts.map(diskHostRow).join("") : `<p class="empty">No hosts to scan.</p>`;
    list = section("Hosts", `<div class="pick">${rows}</div>`, { cls: "disk-list" });
    const selected = hosts.find((h) => h.hostId === modUi("disks").selected) || null;
    detail = diskPanel(selected);
  } else {
    list = section("Hosts", `<p class="empty">No scan data yet.</p>`, { cls: "disk-list" });
    detail = panelEmpty("Select a host to inspect its disks.");
  }

  return splitList(header + list, detail);
}

// usedPct returns a clamped whole percentage; a missing or zero total reads as 0
// so the label never shows NaN%.
function usedPct(h) {
  const total = Number(h.totalBytes) || 0;
  if (total <= 0) return 0;
  const used = Number(h.usedBytes) || 0;
  return Math.max(0, Math.min(100, Math.round((used / total) * 100)));
}

function diskHostRow(h) {
  const pct = usedPct(h);
  const groups = asArray(h.groups);
  const diskCount = groups.reduce((n, g) => n + asArray(g.disks).length, 0);
  const warns = (h.warnings || []).length;
  const selected = h.hostId === modUi("disks").selected;
  const meta = h.ok
    ? `${diskCount} disk${diskCount === 1 ? "" : "s"}${warns ? ` · ${warns} warning${warns === 1 ? "" : "s"}` : ""}`
    : "scan failed";
  return `<button class="pick-item disk-host-row ${selected ? "active" : ""}" data-disk-host="${esc(h.hostId)}">
    <div class="disk-host-row-top">
      <span class="strong">${esc(h.hostName)}</span>
      <span class="muted small mono">${h.ok ? `${pct}%` : "error"}</span>
    </div>
    <div class="disk-host-row-sub mono small">${esc(h.username)}@${esc(h.address)}</div>
    ${h.ok ? `<div class="disk-bar"><div class="disk-bar-fill ${pct >= 90 ? "bad" : ""}" data-w="${Math.min(pct, 100)}"></div></div>` : ""}
    <div class="disk-host-row-meta small ${h.ok && warns ? "bad" : "muted"}">${meta}</div>
  </button>`;
}

function diskPanel(h) {
  if (!h) {
    return panelEmpty("Select a host to inspect its disks.", "Each disk expands to show SMART and filesystem details.");
  }
  if (!h.ok) {
    return panel(`<div class="panel-head"><div class="panel-title">${esc(h.hostName)}</div></div>
      <div class="warnbox">${esc(h.error || "scan failed")}</div>`);
  }

  const pct = usedPct(h);
  const head = `<div class="panel-head">
    <div class="grow">
      <div class="panel-title">${esc(h.hostName)}</div>
      <div class="muted small mono">${esc(h.username)}@${esc(h.address)}</div>
    </div>
    <div class="disk-usage">
      <span class="mono">${fmtBytes(h.usedBytes)} / ${fmtBytes(h.totalBytes)}</span>
      <span class="muted small">${pct}% used</span>
    </div>
  </div>`;

  const warnings = h.warnings || [];
  const warnBlock = warnings.length
    ? `<details class="disk-warnings">
        <summary>${warnings.length} warning${warnings.length === 1 ? "" : "s"}</summary>
        ${warnings.map((w) => `<div class="disk-warn">${esc(w)}</div>`).join("")}
      </details>`
    : "";

  const entries = flattenDisks(h.groups || []);
  const items = entries.length
    ? entries.map(diskEntry).join("")
    : `<p class="empty">No disks detected.</p>`;

  return panel(`${head}${warnBlock}<div class="disk-items">${items}</div>`);
}

// One entry per physical disk; groups without disks (e.g. "Other mounts") get a
// single entry so nothing is hidden.
function flattenDisks(groups) {
  const out = [];
  for (const g of groups) {
    const disks = g.disks || [];
    if (disks.length) {
      for (const d of disks) out.push({ disk: d, group: g });
    } else if ((g.filesystems || []).length) {
      out.push({ disk: null, group: g });
    }
  }
  return out;
}

function diskEntry({ disk, group }) {
  if (!disk) {
    return `<details class="disk-item">
      <summary class="disk-summary">
        <span class="disk-name mono strong">${esc(group.name || "Other mounts")}</span>
        <span class="disk-model muted small">${(group.filesystems || []).length} mount${(group.filesystems || []).length === 1 ? "" : "s"}</span>
        <span class="disk-meta muted small"></span>
        <span class="disk-health ${healthClass(group.health)}">${esc(group.health || "")}</span>
      </summary>
      <div class="disk-body">${fsTable(group.filesystems)}</div>
    </details>`;
  }

  const s = disk.smart || {};
  const available = !!s.available;
  const health = available ? (s.health || "unknown") : "no SMART";
  const temp = s.temperatureC != null ? ` · ${s.temperatureC}°C` : "";
  return `<details class="disk-item">
    <summary class="disk-summary">
      <span class="disk-name mono strong">${esc(disk.name)}</span>
      <span class="disk-model muted small">${esc(disk.model || "")}</span>
      <span class="disk-meta muted small">${fmtBytes(disk.sizeBytes)}${temp}</span>
      <span class="disk-health ${/FAILED/i.test(s.health || "") ? "bad" : available ? "good" : ""}">${esc(health)}</span>
    </summary>
    <div class="disk-body">
      ${group.kind === "disk" ? "" : groupLine(group)}
      ${diskFacts(disk)}
      ${diskSmart(disk)}
      ${fsTable(group.filesystems)}
    </div>
  </details>`;
}

function diskFacts(disk) {
  const s = disk.smart || {};
  const items = [];
  if (s.powerOnHours != null) items.push(["Power-on", `${Number(s.powerOnHours).toLocaleString()} h`]);
  if (disk.rotational != null) items.push(["Rotation", disk.rotational ? "HDD" : "SSD"]);
  if (!items.length) return "";
  return `<div class="disk-facts">${items.map(([k, v]) => `<div class="disk-fact"><span class="k">${esc(k)}</span><span class="v">${esc(v)}</span></div>`).join("")}</div>`;
}

function diskSmart(disk) {
  const s = disk.smart || {};
  if (!s.available) return "";
  const counters = [
    ["Reallocated", s.reallocated],
    ["Pending", s.pending],
    ["Uncorrectable", s.uncorrectable],
    ["Media errors", s.mediaErrors],
    ["CRC errors", s.crcErrors],
    ["Error log", s.errorLogCount],
  ].filter(([, v]) => v != null);
  if (!counters.length && !s.selfTest) return "";
  const bad = counters.filter(([, v]) => Number(v) > 0);
  const alert = bad.length
    ? `<div class="disk-alert">${bad.map(([k, v]) => `${esc(k)} ${Number(v).toLocaleString()}`).join(" · ")}</div>`
    : "";
  const rows = counters.map(([k, v]) => `<div class="kv"><span>${esc(k)}</span><span class="mono${Number(v) > 0 ? " bad" : ""}">${Number(v).toLocaleString()}</span></div>`).join("");
  const selfTest = s.selfTest ? `<div class="kv"><span>Self-test</span><span>${esc(s.selfTest)}</span></div>` : "";
  return `${alert}<details class="disk-sub"><summary>SMART details</summary><div class="disk-smart">${rows}${selfTest}</div></details>`;
}

function groupLine(g) {
  const kind = { raid: "RAID", zfs: "ZFS pool", btrfs: "btrfs", disk: "Disk", other: "Other" }[g.kind] || g.kind;
  const meta = [g.level, g.state].filter(Boolean).join(" · ");
  return `<div class="disk-group-line">
    <span class="tag">${esc(kind)}</span>
    <span class="mono">${esc(g.name || "")}</span>
    ${meta ? `<span class="muted small">${esc(meta)}</span>` : ""}
    <span class="disk-health ${healthClass(g.health)}">${esc(g.health || "")}</span>
    ${g.sizeBytes ? `<span class="muted small">${fmtBytes(g.usedBytes)} / ${fmtBytes(g.sizeBytes)}</span>` : ""}
  </div>`;
}

function fsTable(list) {
  if (!list || !list.length) return `<p class="muted small">No filesystem.</p>`;
  const rows = list.map((f) => {
    const pct = Math.max(0, Math.min(100, Number(f.usePercent) || 0));
    const tone = pct >= 90 ? "bad" : pct >= 75 ? "warn" : "";
    const meta = fsHealth(f);
    return `<tr>
      <td>
        <div class="disk-fs-mount mono">${esc(f.mount)}</div>
        ${meta ? `<div class="disk-fs-meta muted small${f.btrfsErrors > 0 ? " bad" : ""}">${meta}</div>` : ""}
      </td>
      <td><div>${esc(f.fsType)}</div><div class="sub mono">${esc(f.device)}</div></td>
      <td class="num">${fmtBytes(f.usedBytes)} <span class="muted">/ ${fmtBytes(f.totalBytes)}</span></td>
      <td class="num">
        <div class="disk-bar disk-bar-sm"><div class="disk-bar-fill ${tone}" data-w="${pct}"></div></div>
        <span${tone === "bad" ? ' class="bad"' : ""}>${pct}%</span>
      </td>
    </tr>`;
  }).join("");
  return `<table class="disk-table"><thead><tr><th>Mount</th><th>Filesystem</th><th>Used</th><th>Use</th></tr></thead><tbody>${rows}</tbody></table>`;
}

function fsHealth(f) {
  const parts = [];
  if (f.state) parts.push(f.state);
  if (f.btrfsErrors > 0) parts.push(`${f.btrfsErrors} btrfs errors`);
  if (f.lastChecked) parts.push(`checked ${f.lastChecked}`);
  if (f.mountCount) parts.push(`${f.mountCount} mounts`);
  return parts.length ? esc(parts.join(" · ")) : "";
}

function healthClass(health) {
  if (health === "failing") return "bad";
  if (health === "degraded") return "warn";
  if (health === "ok") return "good";
  return "";
}
