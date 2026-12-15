import { el } from "./dom.js";
import { esc } from "./util.js";

// One shared modal. Callers own their content and close callback; the manager
// owns the shell, backdrop, Escape handling, and route-change cleanup.
let current = null;
let closeTimer = null;
let confirmState = null;

function mainOverlay(animate) {
  if (!current) return "";
  const size = current.size === "lg" ? " lg" : "";
  const enter = animate ? " modal-enter" : "";
  return `<div class="modal-overlay${enter}">
    <div class="modal-backdrop" data-modal-close></div>
    <div class="modal-card${size}" role="dialog" aria-modal="true" aria-labelledby="modal-title">
      <div class="modal-head">
        <div>
          <div class="panel-title" id="modal-title">${esc(current.title)}</div>
          ${current.subtitle ? `<div class="muted small">${esc(current.subtitle)}</div>` : ""}
        </div>
        <button class="btn xs ghost" type="button" data-modal-close>Close</button>
      </div>
      <div class="modal-body">${current.body}</div>
    </div>
  </div>`;
}

function confirmOverlay() {
  if (!confirmState) return "";
  const c = confirmState;
  const expected = c.expected;
  const body = `<div class="warnbox">${c.message}</div>
    ${c.detail ? `<p class="muted small">${c.detail}</p>` : ""}
    ${expected ? `<label>Type <span class="mono strong">${esc(expected)}</span> to confirm<input data-confirm-text autocomplete="off" spellcheck="false"></label>` : ""}
    <div class="modal-actions">
      <button class="btn ghost" type="button" data-confirm-cancel>Cancel</button>
      <button class="btn danger" type="button" data-confirm-ok ${expected ? "disabled" : ""}>${esc(c.confirmLabel)}</button>
    </div>`;
  return `<div class="modal-overlay modal-confirm modal-enter">
    <div class="modal-backdrop" data-confirm-cancel></div>
    <div class="modal-card" role="alertdialog" aria-modal="true" aria-labelledby="confirm-title">
      <div class="modal-head">
        <div>
          <div class="panel-title" id="confirm-title">${esc(c.title)}</div>
          ${c.subtitle ? `<div class="muted small">${esc(c.subtitle)}</div>` : ""}
        </div>
        <button class="btn xs ghost" type="button" data-confirm-cancel>Close</button>
      </div>
      <div class="modal-body">${body}</div>
    </div>
  </div>`;
}

function slot(name) {
  const root = el("modal-root");
  if (!root) return null;
  let node = root.querySelector(`.modal-slot-${name}`);
  if (!node) {
    node = document.createElement("div");
    node.className = `modal-slot modal-slot-${name}`;
    root.appendChild(node);
  }
  return node;
}

function syncBodyLock() {
  const root = el("modal-root");
  const hasOverlay = Boolean(root && root.querySelector(".modal-overlay"));
  document.body.classList.toggle("modal-open", hasOverlay);
  if (!hasOverlay && root) root.innerHTML = "";
}

function renderMain(animate = false) {
  const node = slot("main");
  if (!node) return;
  node.innerHTML = current ? mainOverlay(animate) : "";
  syncBodyLock();
}

function renderConfirm() {
  const node = slot("confirm");
  if (!node) return;
  node.innerHTML = confirmState ? confirmOverlay() : "";
  syncBodyLock();
}

function dropConfirm(value) {
  const pending = confirmState;
  if (!pending) return;
  confirmState = null;
  pending.resolve(value);
}

function openModal(next) {
  if (
    current &&
    current.owner === next.owner &&
    current.title === next.title &&
    current.subtitle === next.subtitle &&
    current.body === next.body &&
    current.size === next.size
  ) {
    current.onClose = next.onClose;
    return;
  }
  if (confirmState) {
    dropConfirm(false);
    renderConfirm();
  }
  clearTimeout(closeTimer);
  closeTimer = null;
  const wasOpen = Boolean(current);
  current = next;
  renderMain(!wasOpen);
}

function closeModal() {
  const closed = current;
  if (!closed && !confirmState) return;
  current = null;
  dropConfirm(false);
  if (closed && closed.onClose) closed.onClose();
  renderConfirm();

  const node = slot("main");
  const overlays = node ? node.querySelectorAll(".modal-overlay") : [];
  const reduceMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (!overlays.length || reduceMotion) {
    renderMain();
    return;
  }
  // Keep the shell mounted briefly so the exit animation can play, then clear.
  overlays.forEach((overlay) => overlay.classList.add("modal-leave"));
  clearTimeout(closeTimer);
  closeTimer = setTimeout(() => {
    closeTimer = null;
    if (!current) renderMain();
  }, 160);
}

function modalOpen(owner) {
  return Boolean(current) && (!owner || current.owner === owner);
}

// A promise-based destructive confirmation. Callers await true/false, so route
// changes and Escape cancel the action instead of leaving it half-applied.
function confirmModal(opts = {}) {
  const {
    title = "Confirm",
    subtitle = "",
    message = "",
    detail = "",
    confirmLabel = "Delete",
    requireText = "",
  } = opts;
  return new Promise((resolve) => {
    if (confirmState) {
      const previous = confirmState;
      confirmState = null;
      previous.resolve(false);
    }
    const expected = String(requireText || "");
    confirmState = { resolve, expected, title, subtitle, message, detail, confirmLabel };
    clearTimeout(closeTimer);
    closeTimer = null;
    renderConfirm();
    setTimeout(() => {
      const root = el("modal-root");
      const card = root && root.querySelector(".modal-confirm");
      const input = card && card.querySelector("[data-confirm-text]");
      if (input) {
        input.focus();
        return;
      }
      const ok = card && card.querySelector("[data-confirm-ok]");
      if (ok && !ok.disabled) ok.focus();
    }, 0);
  });
}

function finishConfirm(value) {
  const pending = confirmState;
  if (!pending) return;
  confirmState = null;
  renderConfirm();
  pending.resolve(value);
}

document.addEventListener("click", (event) => {
  if (confirmState) {
    if (event.target.closest("[data-confirm-cancel]")) {
      finishConfirm(false);
      return;
    }
    const ok = event.target.closest("[data-confirm-ok]");
    if (ok && !ok.disabled) {
      finishConfirm(true);
      return;
    }
    return;
  }
  if (event.target.closest("[data-modal-close]")) closeModal();
});
document.addEventListener("input", (event) => {
  if (!confirmState || !event.target.matches("[data-confirm-text]")) return;
  const root = el("modal-root");
  const card = root && root.querySelector(".modal-confirm");
  const ok = card && card.querySelector("[data-confirm-ok]");
  if (ok) ok.disabled = event.target.value !== confirmState.expected;
});
document.addEventListener("keydown", (event) => {
  if (event.key !== "Escape") return;
  if (confirmState) finishConfirm(false);
  else if (current) closeModal();
});
window.addEventListener("hashchange", () => closeModal());

export { openModal, closeModal, modalOpen, confirmModal };
