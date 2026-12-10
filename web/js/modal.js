import { el } from "./dom.js";
import { esc } from "./util.js";

// One shared modal. Callers own their content and close callback; the manager
// owns the shell, backdrop, Escape handling, and route-change cleanup.
let current = null;
let closeTimer = null;
let confirmState = null;

function render(animate = false) {
  const root = el("modal-root");
  if (!root) return;
  if (!current) {
    root.innerHTML = "";
    document.body.classList.remove("modal-open");
    return;
  }
  document.body.classList.add("modal-open");
  const size = current.size === "lg" ? " lg" : "";
  const enter = animate ? " modal-enter" : "";
  root.innerHTML = `<div class="modal-overlay${enter}">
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

function openModal(next) {
  if (confirmState && next.owner !== "confirm") {
    const pending = confirmState;
    confirmState = null;
    pending.resolve(false);
  }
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
  clearTimeout(closeTimer);
  closeTimer = null;
  const wasOpen = Boolean(current);
  current = next;
  render(!wasOpen);
}

function closeModal() {
  const closed = current;
  if (!closed) return;
  current = null;
  if (closed.onClose) closed.onClose();

  const root = el("modal-root");
  const overlay = root && root.querySelector(".modal-overlay");
  const reduceMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (!overlay || reduceMotion) {
    render();
    return;
  }
  // Keep the shell mounted briefly so the exit animation can play, then clear.
  overlay.classList.add("modal-leave");
  clearTimeout(closeTimer);
  closeTimer = setTimeout(() => {
    closeTimer = null;
    if (!current) render();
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
    const body = `
      <div class="warnbox">${message}</div>
      ${detail ? `<p class="muted small">${detail}</p>` : ""}
      ${expected ? `<label>Type <span class="mono strong">${esc(expected)}</span> to confirm<input data-confirm-text autocomplete="off" spellcheck="false"></label>` : ""}
      <div class="modal-actions">
        <button class="btn ghost" type="button" data-confirm-cancel>Cancel</button>
        <button class="btn danger" type="button" data-confirm-ok ${expected ? "disabled" : ""}>${esc(confirmLabel)}</button>
      </div>`;
    confirmState = { resolve, expected };
    openModal({
      owner: "confirm",
      title,
      subtitle,
      body,
      size: "",
      onClose: () => {
        if (confirmState && confirmState.resolve === resolve) {
          confirmState = null;
          resolve(false);
        }
      },
    });
    setTimeout(() => {
      const root = el("modal-root");
      const input = root && root.querySelector("[data-confirm-text]");
      if (input) {
        input.focus();
        return;
      }
      const ok = root && root.querySelector("[data-confirm-ok]");
      if (ok && !ok.disabled) ok.focus();
    }, 0);
  });
}

function finishConfirm(value) {
  if (!confirmState) return;
  const pending = confirmState;
  confirmState = null;
  closeModal();
  pending.resolve(value);
}

document.addEventListener("click", (event) => {
  if (event.target.closest("[data-modal-close]")) {
    closeModal();
    return;
  }
  if (!confirmState) return;
  if (event.target.closest("[data-confirm-cancel]")) {
    finishConfirm(false);
    return;
  }
  const ok = event.target.closest("[data-confirm-ok]");
  if (ok && !ok.disabled) finishConfirm(true);
});
document.addEventListener("input", (event) => {
  if (!confirmState || !event.target.matches("[data-confirm-text]")) return;
  const root = el("modal-root");
  const ok = root && root.querySelector("[data-confirm-ok]");
  if (ok) ok.disabled = event.target.value !== confirmState.expected;
});
document.addEventListener("keydown", (event) => {
  if (event.key === "Escape" && current) closeModal();
});
window.addEventListener("hashchange", () => closeModal());

export { openModal, closeModal, modalOpen, confirmModal };
