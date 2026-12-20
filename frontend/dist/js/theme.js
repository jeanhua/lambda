// Native window background helpers. The webview paints the page background,
// but during a live resize the native window and WebView2 backing colour can
// be briefly exposed around or behind the page. Keep that colour in sync with
// the active theme's --bg so those moments never flash black on the light
// theme.

/** Parse a CSS colour value (#rgb, #rrggbb or rgb()/rgba()) into [r, g, b]. */
export function parseColourRgb(value) {
  const text = String(value ?? '').trim();
  if (!text) return null;
  const hex = text.match(/^#([0-9a-f]{3}|[0-9a-f]{6})$/i);
  if (hex) {
    const digits = hex[1].length === 3
      ? hex[1].split('').map((c) => c + c).join('')
      : hex[1];
    return [0, 2, 4].map((i) => parseInt(digits.slice(i, i + 2), 16));
  }
  const fn = text.match(/^rgba?\(\s*([0-9.]+)[\s,]+([0-9.]+)[\s,]+([0-9.]+)(?:[\s,/]+[0-9.]+%?)?\s*\)$/i);
  if (!fn) return null;
  const rgb = fn.slice(1, 4).map((part) => Math.round(Number(part)));
  if (rgb.some((n) => !Number.isFinite(n))) return null;
  return rgb.map((n) => Math.max(0, Math.min(255, n)));
}

/** Read the resolved --bg colour of the document root as [r, g, b], or null. */
export function readPageBackground(doc = globalThis.document, getStyles = globalThis.getComputedStyle) {
  if (!doc || typeof getStyles !== 'function') return null;
  const root = doc.documentElement;
  if (!root) return null;
  return parseColourRgb(getStyles(root).getPropertyValue('--bg'));
}

const lastSynced = new WeakMap();

/**
 * Sync the native window/WebView2 background with the active theme.
 * Safe to call repeatedly: identical colours are skipped and failures are
 * swallowed so the next theme change retries. Returns true when a call was
 * issued.
 */
export function syncNativeWindowBackground(
  win = globalThis.window,
  doc = globalThis.document,
  getStyles = globalThis.getComputedStyle,
) {
  const rgb = readPageBackground(doc, getStyles);
  if (!rgb) return false;
  const api = win && win.wails ? win.wails.Window : null;
  if (!api || typeof api.SetBackgroundColour !== 'function') return false;
  const key = rgb.join(',');
  if (lastSynced.get(api) === key) return false;
  lastSynced.set(api, key);
  try {
    const result = api.SetBackgroundColour(rgb[0], rgb[1], rgb[2], 255);
    if (result && typeof result.catch === 'function') {
      result.catch(() => { lastSynced.delete(api); });
    }
  } catch {
    lastSynced.delete(api);
    return false;
  }
  return true;
}
