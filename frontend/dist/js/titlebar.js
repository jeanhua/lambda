// Custom frameless title bar: wires the caption buttons embedded in the topbar
// to the Wails window runtime and mirrors the native maximize/restore state so
// the icon and tooltip stay in sync with OS shortcuts and snap gestures.

import { Events } from '/wails/runtime.js';
import { t } from './i18n.js';

// Maximize/restore/fullscreen events already cover every state transition;
// subscribing to WindowDidResize as well would issue an IsMaximised IPC call on
// every frame of a live drag-resize.
const STATE_EVENTS = [
  'common:WindowMaximise',
  'common:WindowUnMaximise',
  'common:WindowRestore',
  'common:WindowFullscreen',
  'common:WindowUnFullscreen',
];

function setMaximised(ui, maximised) {
  const on = !!maximised;
  ui.root.dataset.windowMaximized = on ? 'true' : 'false';
  if (!ui.maxBtn) return;
  const label = t(on ? '还原' : '最大化');
  ui.maxBtn.title = label;
  ui.maxBtn.setAttribute('aria-label', label);
}

export function initWindowControls() {
  const controls = document.getElementById('window-controls');
  if (!controls) return;
  const win = typeof window !== 'undefined' && window.wails ? window.wails.Window : null;
  const ui = {
    root: document.documentElement,
    minBtn: document.getElementById('win-min'),
    maxBtn: document.getElementById('win-max'),
    closeBtn: document.getElementById('win-close'),
  };

  const sync = async () => {
    if (!win || typeof win.IsMaximised !== 'function') return;
    try {
      setMaximised(ui, await win.IsMaximised());
    } catch {
      // Window runtime unavailable; keep the default maximize caption.
    }
  };

  const toggleMaximise = async () => {
    if (!win || typeof win.ToggleMaximise !== 'function') return;
    try {
      await win.ToggleMaximise();
    } catch {
      // Ignore transient runtime failures; the state event re-syncs below.
    }
    sync();
  };

  ui.minBtn?.addEventListener('click', () => {
    if (!win || typeof win.Minimise !== 'function') return;
    Promise.resolve(win.Minimise()).catch(() => {});
  });
  ui.maxBtn?.addEventListener('click', toggleMaximise);
  ui.closeBtn?.addEventListener('click', () => {
    if (!win || typeof win.Close !== 'function') return;
    Promise.resolve(win.Close()).catch(() => {});
  });

  // Double-clicking a drag region toggles maximize where dragging is handled
  // by the runtime shim instead of native caption hit-testing.
  for (const selector of ['.topbar', '.brand']) {
    const el = document.querySelector(selector);
    if (!el) continue;
    el.addEventListener('dblclick', (ev) => {
      const target = ev.target instanceof Element ? ev.target : null;
      if (!target || target.closest('button, a, input, select, textarea, [data-no-drag]')) return;
      ev.preventDefault();
      toggleMaximise();
    });
  }

  if (Events && typeof Events.On === 'function') {
    for (const name of STATE_EVENTS) {
      try {
        Events.On(name, sync);
      } catch {
        // Event bus unavailable; click-driven sync still works.
      }
    }
  }

  setMaximised(ui, false);
  sync();
}
