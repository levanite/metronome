import { el } from "./dom.js";
import { esc } from "./util.js";

// One shared modal. Callers own their content and close callback; the manager
// owns the shell, backdrop, Escape handling, and route-change cleanup.
let current = null;

function render() {
  const root = el("modal-root");
  if (!root) return;
  if (!current) {
    root.innerHTML = "";
    document.body.classList.remove("modal-open");
    return;
  }
  document.body.classList.add("modal-open");
  const size = current.size === "lg" ? " lg" : "";
  root.innerHTML = `<div class="modal-overlay">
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
  current = next;
  render();
}

function closeModal() {
  const closed = current;
  current = null;
  render();
  if (closed && closed.onClose) closed.onClose();
}

function modalOpen(owner) {
  return Boolean(current) && (!owner || current.owner === owner);
}

document.addEventListener("click", (event) => {
  if (event.target.closest("[data-modal-close]")) closeModal();
});
document.addEventListener("keydown", (event) => {
  if (event.key === "Escape" && current) closeModal();
});
window.addEventListener("hashchange", () => closeModal());

export { openModal, closeModal, modalOpen };
