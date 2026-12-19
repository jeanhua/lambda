// Minimal safe-HTML templating. Every interpolation is escaped unless wrapped
// in raw() or produced by html`` itself, so user-controlled values (paths,
// package names, config values, logs) can never inject markup.

/** @param {unknown} value */
export function escapeHtml(value) {
  return String(value ?? '').replace(/[&<>"']/g, (ch) => {
    switch (ch) {
      case '&': return '&amp;';
      case '<': return '&lt;';
      case '>': return '&gt;';
      case '"': return '&quot;';
      default: return '&#39;';
    }
  });
}

export class SafeHtml {
  /** @param {string} value */
  constructor(value) {
    this.value = value;
  }

  toString() {
    return this.value;
  }
}

/** Mark trusted markup as safe for embedding in html`` templates. */
export function raw(value) {
  return value instanceof SafeHtml ? value : new SafeHtml(String(value ?? ''));
}

/** @param {unknown} value */
function renderValue(value) {
  if (value == null || value === false || value === true) return '';
  if (value instanceof SafeHtml) return value.value;
  if (Array.isArray(value)) return value.map(renderValue).join('');
  return escapeHtml(value);
}

/** Tagged template that escapes every interpolated value. */
export function html(strings, ...values) {
  let out = '';
  for (let i = 0; i < strings.length; i++) {
    out += strings[i];
    if (i < values.length) out += renderValue(values[i]);
  }
  return new SafeHtml(out);
}

/** Convert a SafeHtml (or plain value) to a string for innerHTML assignments. */
export function toHtml(value) {
  return value instanceof SafeHtml ? value.value : escapeHtml(value);
}
