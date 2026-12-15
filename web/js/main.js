import { loadAll, loadModuleSnapshot, refreshOperations } from "./actions.js";
import { setModuleLoader, currentRoute, tickOperations } from "./render.js";
import "./events.js";

setModuleLoader(loadModuleSnapshot);
loadAll();

setInterval(() => {
  tickOperations();
}, 1000);

// Operations live on the server, so a status poll also recovers a run that
// started in another tab or survived this page's reload.
setInterval(() => { refreshOperations(); }, 8000);

setInterval(async () => {
  const route = currentRoute();
  if (route.name !== "overview" && route.name !== "hosts") return;
  const active = document.activeElement;
  if (active && ["INPUT", "SELECT", "TEXTAREA"].includes(active.tagName)) return;
  await loadAll();
}, 15000);

// Borg runs scheduled backups on the server, so keep its snapshot fresh while
// the page is open instead of waiting for a manual refresh.
setInterval(async () => {
  const route = currentRoute();
  if (route.name !== "module" || route.id !== "borg") return;
  const active = document.activeElement;
  if (active && ["INPUT", "SELECT", "TEXTAREA"].includes(active.tagName)) return;
  await loadModuleSnapshot("borg");
}, 15000);
