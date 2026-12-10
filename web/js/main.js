import { loadAll, loadModuleSnapshot } from "./actions.js";
import { setModuleLoader, currentRoute } from "./render.js";
import "./events.js";

setModuleLoader(loadModuleSnapshot);
loadAll();

setInterval(async () => {
  const route = currentRoute();
  if (route.name !== "overview" && route.name !== "hosts") return;
  const active = document.activeElement;
  if (active && ["INPUT", "SELECT", "TEXTAREA"].includes(active.tagName)) return;
  await loadAll();
}, 15000);
