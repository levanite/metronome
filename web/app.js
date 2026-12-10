import { initTheme } from "./js/theme.js";

// Apply the stored theme before any data loads, so the first paint is correct.
initTheme();
import("./js/main.js");
