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
