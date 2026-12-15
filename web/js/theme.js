// Theme derivation. Two inputs (base preset + light/dark) produce every token;
// no component CSS knows a colour value. Ramps are generated in OKLCH so
// surface steps are perceptually even, and chroma stays near zero in surfaces
// so state colours are the only saturation below the accent.

const PRESETS = {
  neutral: {
    label: "Neutral",
    note: "Grey surfaces, ink buttons.",
    surfaceHue: 240,
    surfaceChroma: { light: 0.004, dark: 0.003 },
    accentHue: 240,
    accentChroma: { light: 0.006, dark: 0.006 },
    accentL: { light: 0.27, dark: 0.95 },
  },
  sand: {
    label: "Sand",
    note: "Sand surfaces, olive accent.",
    surfaceHue: 85,
    surfaceChroma: { light: 0.024, dark: 0.017 },
    accentHue: 112,
    accentChroma: { light: 0.085, dark: 0.045 },
    accentL: { light: 0.46, dark: 0.88 },
  },
  coffee: {
    label: "Coffee",
    note: "Warm neutral, terracotta accent.",
    surfaceHue: 68,
    surfaceChroma: { light: 0.021, dark: 0.016 },
    accentHue: 45,
    accentChroma: { light: 0.095, dark: 0.117 },
    accentL: { light: 0.48, dark: 0.61 },
  },
  green: {
    label: "Green",
    note: "Moss surfaces, deep fern accent.",
    surfaceHue: 140,
    surfaceChroma: { light: 0.022, dark: 0.014 },
    accentHue: 148,
    accentChroma: { light: 0.078, dark: 0.030 },
    accentL: { light: 0.48, dark: 0.925 },
  },
  ocean: {
    label: "Ocean",
    note: "Cool grey-blue, teal accent.",
    surfaceHue: 205,
    surfaceChroma: { light: 0.021, dark: 0.014 },
    accentHue: 205,
    accentChroma: { light: 0.105, dark: 0.055 },
    accentL: { light: 0.45, dark: 0.86 },
  },
  plum: {
    label: "Plum",
    note: "Aubergine surfaces, wine accent.",
    surfaceHue: 328,
    surfaceChroma: { light: 0.021, dark: 0.015 },
    accentHue: 330,
    accentChroma: { light: 0.095, dark: 0.055 },
    accentL: { light: 0.43, dark: 0.885 },
  },
};

// Lightness ladder, shared by every preset. Equal steps keep elevation even.
// Light cards sit just below white so they can carry the preset's tint; the
// canvas is a full step darker, which is what makes the hue readable.
const LADDER = {
  light: {
    rail: 0.934, bg: 0.956, card: 0.982, card2: 0.932,
    clickable: 0.995, clickableHover: 1.0,
    line: 0.888, line2: 0.79,
    ink1: 0.24, ink2: 0.43, ink3: 0.545,
    unknown: 0.725,
  },
  dark: {
    rail: 0.160, bg: 0.180, card: 0.215, card2: 0.245,
    clickable: 0.262, clickableHover: 0.300,
    line: 0.290, line2: 0.370,
    ink1: 0.945, ink2: 0.755, ink3: 0.63,
    unknown: 0.345,
  },
};

// State hues are fixed across presets: green/amber/red only ever mean state.
const STATE = {
  up: { hue: 155, chroma: 0.128, l: { light: 0.55, dark: 0.74 } },
  warn: { hue: 78, chroma: 0.125, l: { light: 0.60, dark: 0.79 } },
  down: { hue: 27, chroma: 0.16, l: { light: 0.51, dark: 0.69 } },
};

const STORE_KEY = "metronome.theme";

function rawOklch(L, C, hueDeg) {
  const h = (hueDeg * Math.PI) / 180;
  const a = C * Math.cos(h);
  const b = C * Math.sin(h);
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3;
  const lin = [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];
  return lin.map((v) => {
    const g = v <= 0.0031308 ? 12.92 * v : 1.055 * Math.pow(Math.max(v, 0), 1 / 2.4) - 0.055;
    return g * 255;
  });
}

function inGamut(rgb) {
  return rgb.every((v) => v >= -0.5 && v <= 255.5);
}

function hex(rgb) {
  return `#${rgb
    .map((v) => Math.round(Math.max(0, Math.min(255, v))).toString(16).padStart(2, "0"))
    .join("")}`;
}

// Reduce chroma until the colour fits sRGB, rather than clipping channels
// (clipping shifts hue and is what makes generated palettes look muddy).
function oklch(L, C, hue) {
  const direct = rawOklch(L, C, hue);
  if (inGamut(direct)) return hex(direct);
  let lo = 0;
  let hi = C;
  let best = rawOklch(L, 0, hue);
  for (let i = 0; i < 20; i++) {
    const mid = (lo + hi) / 2;
    const candidate = rawOklch(L, mid, hue);
    if (inGamut(candidate)) {
      best = candidate;
      lo = mid;
    } else {
      hi = mid;
    }
  }
  return hex(best);
}

function mix(a, b, t) {
  const pa = parseHex(a);
  const pb = parseHex(b);
  return hex(pa.map((v, i) => v + (pb[i] - v) * t));
}

function parseHex(value) {
  const h = value.replace("#", "");
  return [0, 2, 4].map((i) => parseInt(h.slice(i, i + 2), 16));
}

function normalize(value) {
  const stored = value && typeof value === "object" ? value : {};
  return {
    base: PRESETS[stored.base] ? stored.base : "neutral",
    mode: stored.mode === "light" || stored.mode === "dark" ? stored.mode : systemMode(),
  };
}

function systemMode() {
  return window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches
    ? "light"
    : "dark";
}

function load() {
  try {
    return normalize(JSON.parse(localStorage.getItem(STORE_KEY) || "{}"));
  } catch {
    return normalize(null);
  }
}

function derive(baseKey, mode) {
  const preset = PRESETS[baseKey] || PRESETS.neutral;
  const ladder = LADDER[mode];

  const surfaceChroma = preset.surfaceChroma[mode];
  const surface = (l) => oklch(l, surfaceChroma, preset.surfaceHue);
  // Text takes the surface hue but at a fixed ceiling: more chroma reads as
  // tinted prose rather than as a palette.
  const inkChroma = Math.min(surfaceChroma * 2.2, 0.032);
  const ink = (l) => oklch(l, inkChroma, preset.surfaceHue);

  const accentL = preset.accentL[mode];
  const accentC = preset.accentChroma[mode];
  const accent = oklch(accentL, accentC, preset.accentHue);
  const accentInk = oklch(accentL > 0.6 ? 0.17 : 0.97, accentC * 0.5, preset.accentHue);

  const card = surface(ladder.card);
  const accentSoft = mix(card, accent, mode === "light" ? 0.08 : 0.07);
  const up = oklch(STATE.up.l[mode], STATE.up.chroma, STATE.up.hue);
  const warn = oklch(STATE.warn.l[mode], STATE.warn.chroma, STATE.warn.hue);
  const down = oklch(STATE.down.l[mode], STATE.down.chroma, STATE.down.hue);
  const unknown = oklch(ladder.unknown, surfaceChroma * 0.6, preset.surfaceHue);

  return {
    "--bg-rail": surface(ladder.rail),
    "--bg": surface(ladder.bg),
    "--card": card,
    "--card-2": surface(ladder.card2),
    "--clickable": surface(ladder.clickable),
    "--clickable-hover": surface(ladder.clickableHover),
    "--card-hi": mix(card, "#ffffff", mode === "light" ? 0.6 : 0.07),
    "--line": surface(ladder.line),
    "--line-2": surface(ladder.line2),
    "--ink-1": ink(ladder.ink1),
    "--ink-2": ink(ladder.ink2),
    "--ink-3": ink(ladder.ink3),
    "--accent": accent,
    "--accent-ink": accentInk,
    "--accent-ring": mix(accent, card, 0.72),
    "--accent-soft": accentSoft,
    "--state-up": up,
    "--state-warn": warn,
    "--state-down": down,
    "--state-unknown": unknown,
    "--input": mix(card, surface(ladder.bg), 0.55),
    "--danger-bg": mix(card, down, 0.1),
    "--danger-line": mix(surface(ladder.line), down, 0.4),
    "--off": mix(ink(ladder.ink3), card, 0.45),
    "color-scheme": mode,
  };
}

function apply(theme) {
  const root = document.documentElement;
  root.dataset.themeBase = theme.base;
  root.dataset.themeMode = theme.mode;
  const tokens = derive(theme.base, theme.mode);
  for (const [name, value] of Object.entries(tokens)) {
    root.style.setProperty(name, value);
  }
}

let current = null;

function initTheme() {
  current = load();
  apply(current);
  return current;
}

function getTheme() {
  if (!current) current = load();
  return { ...current };
}

function setBase(base) {
  if (!PRESETS[base]) return;
  current = { ...getTheme(), base };
  localStorage.setItem(STORE_KEY, JSON.stringify(current));
  apply(current);
}

function setMode(mode) {
  if (mode !== "light" && mode !== "dark") return;
  current = { ...getTheme(), mode };
  localStorage.setItem(STORE_KEY, JSON.stringify(current));
  apply(current);
}

// Swatches for the settings picker, taken from the live ramp so the preview
// cannot drift from what applying the preset actually produces.
function presetOptions() {
  const { mode } = getTheme();
  return Object.entries(PRESETS).map(([key, preset]) => {
    const tokens = derive(key, mode);
    return {
      key,
      label: preset.label,
      note: preset.note,
      swatches: [tokens["--bg"], tokens["--card"], tokens["--ink-1"], tokens["--accent"]],
    };
  });
}

export { initTheme, getTheme, setBase, setMode, presetOptions, PRESETS };
