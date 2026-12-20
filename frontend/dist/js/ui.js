// Shared DOM helpers: toasts, modal dialogs, badges, progress bars and
// clipboard access. All user-provided strings go through html`` escaping.

import { html, raw, toHtml } from './html.js';
import { icon } from './icons.js';
import { clampPercent } from './format.js';
import { errorText } from './api.js';
import { t } from './i18n.js';

export const $ = (sel, root = document) => root.querySelector(sel);
export const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

// ---- Toasts ----------------------------------------------------------------

/** Show a transient notification. tone: info | success | warning | error */
export function toast(message, tone = 'info', timeout = 4200) {
  const root = document.getElementById('toasts');
  if (!root) return;
  const iconName = tone === 'success' ? 'check' : tone === 'error' ? 'alert' : tone === 'warning' ? 'alert' : 'info';
  const node = document.createElement('div');
  node.className = `toast toast-${tone}`;
  node.setAttribute('role', tone === 'error' ? 'alert' : 'status');
  node.innerHTML = toHtml(html`<span class="toast-icon">${icon(iconName, 16)}</span><span class="toast-text">${message}</span>`);
  root.appendChild(node);
  const remove = () => {
    node.classList.add('toast-leave');
    window.setTimeout(() => node.remove(), 220);
  };
  const timer = timeout > 0 ? window.setTimeout(remove, timeout) : 0;
  node.addEventListener('click', () => {
    if (timer) window.clearTimeout(timer);
    remove();
  });
}

export function toastError(err, prefix = '') {
  const msg = errorText(err);
  toast(prefix ? t('{prefix}：{message}', { prefix, message: msg }) : msg, 'error', 6500);
}

// ---- Modal dialogs ---------------------------------------------------------

const modalStack = [];

/**
 * Open a modal dialog.
 * @param {{title: string, body?: any, footer?: any, size?: 'sm'|'md'|'lg'|'xl', dismissible?: boolean, onClose?: () => void}} opts
 */
export function openModal(opts) {
  const root = document.getElementById('modal-root');
  const size = opts.size || 'md';
  const dismissible = opts.dismissible !== false;
  const wrap = document.createElement('div');
  wrap.className = 'modal-backdrop';
  const title = opts.title ? t(opts.title) : '';
  wrap.innerHTML = toHtml(html`
    <div class="modal modal-${size}" role="dialog" aria-modal="true" aria-label="${title || t('对话框')}">
      <div class="modal-head">
        <h2 class="modal-title">${title}</h2>
        ${dismissible ? html`<button class="icon-btn" type="button" data-modal-close aria-label="${t('关闭')}">${icon('close', 18)}</button>` : ''}
      </div>
      <div class="modal-body">${opts.body ?? ''}</div>
      <div class="modal-foot" ${opts.footer ? '' : 'hidden'}>${opts.footer ?? ''}</div>
    </div>`);
  root.appendChild(wrap);

  const modalEl = wrap.querySelector('.modal');
  const bodyEl = wrap.querySelector('.modal-body');
  const footEl = wrap.querySelector('.modal-foot');
  const titleEl = wrap.querySelector('.modal-title');
  const previousFocus = document.activeElement;
  let closed = false;

  const onKey = (ev) => {
    if (ev.key === 'Escape' && dismissible && modalStack[modalStack.length - 1] === handle) {
      ev.preventDefault();
      handle.close('escape');
    }
  };

  const handle = {
    wrap,
    modalEl,
    bodyEl,
    footEl,
    setBody(content) {
      bodyEl.innerHTML = toHtml(content);
    },
    setFooter(content) {
      footEl.innerHTML = content == null ? '' : toHtml(content);
      footEl.hidden = content == null || content === '';
    },
    setTitle(text) {
      titleEl.textContent = text;
    },
    close(reason = 'api') {
      if (closed) return;
      closed = true;
      const idx = modalStack.indexOf(handle);
      if (idx >= 0) modalStack.splice(idx, 1);
      document.removeEventListener('keydown', onKey, true);
      wrap.remove();
      if (previousFocus && typeof previousFocus.focus === 'function' && document.contains(previousFocus)) {
        try { previousFocus.focus(); } catch { /* ignore */ }
      }
      if (typeof opts.onClose === 'function') opts.onClose(reason);
    },
  };

  modalStack.push(handle);
  document.addEventListener('keydown', onKey, true);

  wrap.addEventListener('mousedown', (ev) => {
    if (ev.target === wrap && dismissible) handle.close('backdrop');
  });
  wrap.addEventListener('click', (ev) => {
    const target = ev.target instanceof Element ? ev.target.closest('[data-modal-close]') : null;
    if (target && dismissible) handle.close('button');
  });

  window.setTimeout(() => {
    const focusable = modalEl.querySelector('[autofocus], input:not([type=hidden]):not([disabled]), textarea:not([disabled]), select:not([disabled]), button:not([disabled])');
    if (focusable) {
      try { focusable.focus(); } catch { /* ignore */ }
    }
  }, 30);

  return handle;
}

/** Close every open modal (used on route changes if needed). */
export function closeAllModals() {
  while (modalStack.length) modalStack[modalStack.length - 1].close('reset');
}

/** Promise-based confirmation dialog. Resolves true when confirmed. */
export function confirmDialog({ title = t('请确认'), message = '', confirmLabel = t('确认'), cancelLabel = t('取消'), danger = false } = {}) {
  return new Promise((resolve) => {
    let settled = false;
    const finish = (value) => {
      if (settled) return;
      settled = true;
      resolve(value);
    };
    const modal = openModal({
      title,
      size: 'sm',
      body: html`<p class="confirm-text">${message}</p>`,
      footer: html`
        <button class="btn btn-ghost" type="button" data-confirm-cancel>${cancelLabel}</button>
        <button class="btn ${danger ? 'btn-danger' : 'btn-primary'}" type="button" data-confirm-ok>${confirmLabel}</button>`,
      onClose: () => finish(false),
    });
    modal.footEl.querySelector('[data-confirm-cancel]')?.addEventListener('click', () => { finish(false); modal.close('cancel'); });
    modal.footEl.querySelector('[data-confirm-ok]')?.addEventListener('click', () => { finish(true); modal.close('ok'); });
  });
}

// ---- Presentational fragments ---------------------------------------------

/** Status badge. tone: muted | info | ok | warning | danger | brand */
export function badge(text, tone = 'muted', iconName = '') {
  return html`<span class="badge badge-${tone}">${iconName ? icon(iconName, 12) : ''}<span>${text}</span></span>`;
}

export function loadingBlock(text = t('正在加载…')) {
  const label = String(text).replace(/(?:…|\.\.\.)+$/, '');
  return html`<div class="loading-block" role="status" aria-live="polite">
    <span class="loading-mark" aria-hidden="true"><span class="loading-orb"></span></span>
    <span class="loading-label"><span>${label}</span><span class="loading-dots" aria-hidden="true"><i></i><i></i><i></i></span></span>
  </div>`;
}

export function emptyState(title, desc = '', iconName = 'info') {
  return html`<div class="empty-state"><div class="empty-icon">${icon(iconName, 26)}</div><div class="empty-title">${title}</div>${desc ? html`<div class="empty-desc">${desc}</div>` : ''}</div>`;
}

export function errorBanner(message, title = t('操作失败')) {
  return html`<div class="banner banner-danger" role="alert"><span class="banner-icon">${icon('alert', 18)}</span><div><div class="banner-title">${title}</div><div class="banner-text">${message}</div></div></div>`;
}

export function infoBanner(message, tone = 'info', iconName = 'info') {
  return html`<div class="banner banner-${tone}"><span class="banner-icon">${icon(iconName, 18)}</span><div class="banner-text">${message}</div></div>`;
}

export function progressBar(percent, tone = 'brand') {
  const p = clampPercent(percent);
  return html`<div class="progress"><div class="progress-fill progress-${tone}" style="width:${p}%"></div></div>`;
}

/** Toggle a button into a busy state while an async task runs. */
export async function withBusy(button, busyLabel, fn) {
  if (!button) return fn();
  const original = button.innerHTML;
  const wasDisabled = button.disabled;
  button.disabled = true;
  button.classList.add('is-busy');
  if (busyLabel) {
    button.innerHTML = toHtml(html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>${busyLabel}</span>`);
  }
  try {
    return await fn();
  } finally {
    button.disabled = wasDisabled;
    button.classList.remove('is-busy');
    button.innerHTML = original;
  }
}

/** Wire a click handler with loading state and unified error reporting. */
export async function runAction(button, busyLabel, fn, { errorPrefix = '' } = {}) {
  if (button && button.disabled) return undefined;
  try {
    return await withBusy(button, busyLabel, fn);
  } catch (err) {
    toastError(err, errorPrefix);
    return undefined;
  }
}

// ---- Clipboard & external links -------------------------------------------

/** Copy text to the clipboard, with a legacy fallback for older webviews. */
export async function copyText(text) {
  const value = String(text ?? '');
  try {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(value);
      return true;
    }
  } catch { /* fall through to legacy path */ }
  try {
    const ta = document.createElement('textarea');
    ta.value = value;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.left = '-9999px';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return ok;
  } catch {
    return false;
  }
}

export async function copyWithToast(text, label = t('已复制到剪贴板')) {
  const ok = await copyText(text);
  if (ok) toast(label, 'success', 2200);
  else toast(t('复制失败，请手动选择文本复制'), 'warning');
}

// ---- Form helpers ----------------------------------------------------------

export function readValue(root, name) {
  const el = root.querySelector(`[name="${name}"]`);
  if (!el) return '';
  return typeof el.value === 'string' ? el.value : '';
}

export function escapeAttr(value) {
  return String(value ?? '').replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

/** Format a raw plan body when only trusted HTML is expected. */
export function trusted(value) {
  return raw(value);
}
