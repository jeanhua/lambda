// Appearance preferences beyond light/dark: accent colour, interface density
// and motion. Pure helpers stay free of DOM access so they can be unit-tested;
// only apply* functions touch a document root.

export const ACCENT_STORAGE_KEY = 'lambda.accent';
export const DENSITY_STORAGE_KEY = 'lambda.density';
export const MOTION_STORAGE_KEY = 'lambda.motion';

export const ACCENT_PRESETS = [
  { id: 'cobalt', label: '钴蓝', color: '#5875ff' },
  { id: 'violet', label: '紫罗兰', color: '#9a7bff' },
  { id: 'teal', label: '青碧', color: '#2dd4bf' },
  { id: 'orange', label: '琥珀', color: '#ff9a62' },
  { id: 'rose', label: '玫瑰', color: '#ff8fb3' },
];

export const DEFAULT_ACCENT = 'cobalt';
export const DEFAULT_DENSITY = 'comfortable';
export const DEFAULT_MOTION = 'full';

export const ACCENT_VAR_NAMES = [
  '--brand',
  '--brand-2',
  '--brand-soft',
  '--brand-text',
  '--brand-solid',
  '--brand-solid-hover',
];

/** Normalize #rgb / #rrggbb to lowercase #rrggbb, or return null. */
export function normalizeHexColor(value) {
  const text = String(value ?? '').trim();
  const match = text.match(/^#?([0-9a-f]{3}|[0-9a-f]{6})$/i);
  if (!match) return null;
  let digits = match[1].toLowerCase();
  if (digits.length === 3) {
    digits = digits.split('').map((c) => c + c).join('');
  }
  return `#${digits}`;
}

/** Normalize an accent setting to a preset id or a custom #rrggbb colour. */
export function normalizeAccent(value) {
  const text = String(value ?? '').trim().toLowerCase();
  if (ACCENT_PRESETS.some((preset) => preset.id === text)) return text;
  return normalizeHexColor(text) || DEFAULT_ACCENT;
}

/** Describe an accent setting as a preset or custom colour. */
export function parseAccent(value) {
  const normalized = normalizeAccent(value);
  const preset = ACCENT_PRESETS.find((item) => item.id === normalized);
  if (preset) {
    return { id: preset.id, label: preset.label, color: preset.color, custom: false };
  }
  return { id: 'custom', label: '自定义', color: normalized, custom: true };
}

function parseHexRgb(hex) {
  const normalized = normalizeHexColor(hex);
  if (!normalized) return null;
  return [
    parseInt(normalized.slice(1, 3), 16),
    parseInt(normalized.slice(3, 5), 16),
    parseInt(normalized.slice(5, 7), 16),
  ];
}

function clampByte(value) {
  return Math.max(0, Math.min(255, Math.round(value)));
}

function rgbToHex(rgb) {
  return `#${rgb.map((n) => clampByte(n).toString(16).padStart(2, '0')).join('')}`;
}

function mixRgb(from, to, amount) {
  return from.map((value, index) => clampByte(value + (to[index] - value) * amount));
}

function rgba(rgb, alpha) {
  return `rgba(${rgb.map(clampByte).join(', ')}, ${alpha})`;
}

/** Derive brand CSS variables from a custom accent colour for one theme. */
export function deriveAccentPalette(hex, theme) {
  const rgb = parseHexRgb(hex);
  if (!rgb) return {};
  const white = [255, 255, 255];
  const black = [0, 0, 0];
  if (theme === 'light') {
    const brand = mixRgb(rgb, black, 0.22);
    return {
      '--brand': rgbToHex(brand),
      '--brand-2': rgbToHex(mixRgb(rgb, black, 0.12)),
      '--brand-soft': rgba(rgb, 0.13),
      '--brand-text': rgbToHex(mixRgb(rgb, black, 0.36)),
      '--brand-solid': rgbToHex(brand),
      '--brand-solid-hover': rgbToHex(mixRgb(rgb, black, 0.3)),
    };
  }
  return {
    '--brand': rgbToHex(rgb),
    '--brand-2': rgbToHex(mixRgb(rgb, white, 0.22)),
    '--brand-soft': rgba(rgb, 0.16),
    '--brand-text': rgbToHex(mixRgb(rgb, white, 0.5)),
    '--brand-solid': rgbToHex(mixRgb(rgb, black, 0.11)),
    '--brand-solid-hover': rgbToHex(mixRgb(rgb, black, 0.05)),
  };
}

/** Apply accent colour to a document root. Returns the parsed accent. */
export function applyAccent(doc, value, theme) {
  const parsed = parseAccent(value);
  const root = doc && doc.documentElement;
  if (!root) return parsed;
  root.dataset.accent = parsed.id;
  for (const name of ACCENT_VAR_NAMES) {
    root.style.removeProperty(name);
  }
  if (parsed.custom) {
    const palette = deriveAccentPalette(parsed.color, theme === 'light' ? 'light' : 'dark');
    for (const [name, val] of Object.entries(palette)) {
      root.style.setProperty(name, val);
    }
  }
  return parsed;
}

export function normalizeDensity(value) {
  return value === 'compact' ? 'compact' : DEFAULT_DENSITY;
}

export function normalizeMotion(value) {
  return value === 'reduced' ? 'reduced' : DEFAULT_MOTION;
}

export function applyDensity(doc, value) {
  const density = normalizeDensity(value);
  if (doc && doc.documentElement) doc.documentElement.dataset.density = density;
  return density;
}

export function applyMotion(doc, value) {
  const motion = normalizeMotion(value);
  if (doc && doc.documentElement) doc.documentElement.dataset.motion = motion;
  return motion;
}

function readStorage(key) {
  try {
    return globalThis.localStorage && typeof globalThis.localStorage.getItem === 'function'
      ? globalThis.localStorage.getItem(key)
      : null;
  } catch {
    return null;
  }
}

function writeStorage(key, value) {
  try {
    if (globalThis.localStorage && typeof globalThis.localStorage.setItem === 'function') {
      globalThis.localStorage.setItem(key, value);
    }
  } catch { /* ignore */ }
}

export function getAccent() {
  return normalizeAccent(readStorage(ACCENT_STORAGE_KEY));
}

export function setAccent(value) {
  const next = normalizeAccent(value);
  writeStorage(ACCENT_STORAGE_KEY, next);
  return next;
}

export function getDensity() {
  return normalizeDensity(readStorage(DENSITY_STORAGE_KEY));
}

export function setDensity(value) {
  const next = normalizeDensity(value);
  writeStorage(DENSITY_STORAGE_KEY, next);
  return next;
}

export function getMotion() {
  return normalizeMotion(readStorage(MOTION_STORAGE_KEY));
}

export function setMotion(value) {
  const next = normalizeMotion(value);
  writeStorage(MOTION_STORAGE_KEY, next);
  return next;
}

/** Read and apply every appearance preference to a document root. */
export function applyStoredAppearance(doc, theme) {
  const accent = getAccent();
  const density = getDensity();
  const motion = getMotion();
  applyAccent(doc, accent, theme);
  applyDensity(doc, density);
  applyMotion(doc, motion);
  return { accent, density, motion };
}
