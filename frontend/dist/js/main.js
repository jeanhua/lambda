// Application bootstrap: theme, navigation shell, hash router, global task
// dock and task event wiring. Pages live in ./pages/*.js and receive a shared
// context object from the router.

import { html, toHtml } from './html.js';
import { icon } from './icons.js';
import { api, errorText, onUpdateEvent } from './api.js';
import { $, toast, toastError, errorBanner } from './ui.js';
import { initWindowControls } from './titlebar.js';
import { syncNativeWindowBackground } from './theme.js';
import {
  applyAccent,
  applyDensity,
  applyMotion,
  applyStoredAppearance,
  getAccent,
  getDensity,
  getMotion,
  setAccent as persistAccent,
  setDensity as persistDensity,
  setMotion as persistMotion,
} from './appearance.js';
import { clampPercent, formatVersion, operationLabel, truncate } from './format.js';
import { getLocaleMode, initLocale, setLocaleMode, t } from './i18n.js';
import {
  activeTasks,
  initTaskTracker,
  onTaskFinished,
  snapshotTasks,
  subscribeTasks,
} from './taskstore.js';

import * as overviewPage from './pages/overview.js';
import * as toolchainsPage from './pages/toolchains.js';
import * as configPage from './pages/config.js';
import * as depsPage from './pages/deps.js';
import * as doctorPage from './pages/doctor.js';
import * as tasksPage from './pages/tasks.js';
import * as settingsPage from './pages/settings.js';

const NAV = [
  { id: 'overview', label: '概览', icon: 'overview', title: '概览', subtitle: '本机工具链、构建工具与运行状态一览' },
  { id: 'toolchains', label: '工具链', icon: 'toolchains', title: '工具链与工具', subtitle: '检测、安装、升级与激活语言工具链和构建工具' },
  { id: 'config', label: '镜像与配置', icon: 'config', title: '镜像与配置', subtitle: '管理 npm、pnpm、Gradle、Cargo、Go 等工具的镜像与参数' },
  { id: 'deps', label: '依赖与空间', icon: 'deps', title: '依赖与空间', subtitle: '查看缓存占用、清理与迁移、管理全局包与隔离区' },
  { id: 'doctor', label: '健康诊断', icon: 'doctor', title: '健康诊断', subtitle: '检查 PATH、环境变量与工具链配置' },
  { id: 'tasks', label: '任务与日志', icon: 'tasks', title: '任务与日志', subtitle: '查看执行中的任务、历史记录与日志' },
  { id: 'settings', label: '设置与关于', icon: 'settings', title: '设置与关于', subtitle: '工作区、数据目录、检测目录、数据清空、外观与关于' },
];

const PAGES = {
  overview: overviewPage,
  toolchains: toolchainsPage,
  config: configPage,
  deps: depsPage,
  doctor: doctorPage,
  tasks: tasksPage,
  settings: settingsPage,
};

// Pages that own a [data-page-search] input. Ctrl+K stays on these routes
// while the page shell is mounting and focuses the input once it appears.
const SEARCH_PAGES = new Set(['toolchains', 'config', 'deps']);

const state = {
  info: null,
  providers: [],
  updateInfo: null,
};

const notifiedUpdateVersions = new Set();

const THEME_STORAGE_KEY = 'lambda.themeMode';
const LEGACY_THEME_STORAGE_KEY = 'lambda.theme';
const themeMedia = typeof window !== 'undefined' && typeof window.matchMedia === 'function'
  ? window.matchMedia('(prefers-color-scheme: dark)')
  : null;

let themeMode = 'system'; // 'system' | 'light' | 'dark'
let theme = 'dark'; // resolved 'light' | 'dark' actually applied
let currentCleanup = null;
let routeSeq = 0;
let pendingSearchPage = '';
let closeNavDrawer = () => {};
const dockCards = new Map();
let dockMoreEl = null;

// ---- Localization & update status ------------------------------------------

function applyStaticTranslations() {
  document.title = t('Lambda — 工具链管理器');
  for (const el of document.querySelectorAll('[data-i18n]')) {
    el.textContent = t(el.getAttribute('data-i18n') || '');
  }
  for (const el of document.querySelectorAll('[data-i18n-title]')) {
    el.setAttribute('title', t(el.getAttribute('data-i18n-title') || ''));
  }
  for (const el of document.querySelectorAll('[data-i18n-aria-label]')) {
    el.setAttribute('aria-label', t(el.getAttribute('data-i18n-aria-label') || ''));
  }
}

function updateUpdateBadge() {
  const badge = $('#update-badge');
  if (!badge) return;
  const info = state.updateInfo;
  if (!info || !info.updateAvailable || !info.latestVersion) {
    badge.hidden = true;
    badge.innerHTML = '';
    return;
  }
  const version = formatVersion(info.latestVersion);
  badge.hidden = false;
  badge.innerHTML = toHtml(html`<span class="dot dot-ok" aria-hidden="true"></span><span>${t('新版本 {version}', { version })}</span>`);
  badge.title = t('发现新版本 {version}，点击前往更新', { version });
  badge.setAttribute('aria-label', badge.title);
}

function applyUpdateInfo(info) {
  if (!info || typeof info !== 'object') return;
  state.updateInfo = info;
  updateUpdateBadge();
  if (info.updateAvailable && info.latestVersion && !notifiedUpdateVersions.has(info.latestVersion)) {
    notifiedUpdateVersions.add(info.latestVersion);
    toast(t('发现新版本 {version}', { version: formatVersion(info.latestVersion) }), 'info', 4200);
  }
}

function applyLocaleMode(mode) {
  setLocaleMode(mode);
  applyStaticTranslations();
  renderNav();
  renderTopbarActions();
  updateUpdateBadge();
  updateTaskUi();
  renderRoute();
}

// ---- Theme -----------------------------------------------------------------

function normalizeThemeMode(value) {
  return value === 'light' || value === 'dark' || value === 'system' ? value : 'system';
}

function resolveTheme(mode) {
  if (mode === 'light' || mode === 'dark') return mode;
  return themeMedia ? (themeMedia.matches ? 'dark' : 'light') : 'dark';
}

function applyTheme(next) {
  themeMode = normalizeThemeMode(next);
  theme = resolveTheme(themeMode);
  const root = document.documentElement;
  root.dataset.theme = theme;
  root.dataset.themeMode = themeMode;
  // Custom accent palettes depend on the active theme.
  applyAccent(document, getAccent(), theme);
  try {
    // The legacy key stored the resolved theme before follow-system existed;
    // drop it so old auto-saved defaults cannot pin the theme.
    localStorage.removeItem(LEGACY_THEME_STORAGE_KEY);
    if (themeMode === 'system') localStorage.removeItem(THEME_STORAGE_KEY);
    else localStorage.setItem(THEME_STORAGE_KEY, themeMode);
  } catch { /* ignore */ }
  updateThemeButtons();
  syncNativeWindowBackground();
}

function applySavedTheme() {
  let saved = 'system';
  try {
    saved = normalizeThemeMode(localStorage.getItem(THEME_STORAGE_KEY));
  } catch { /* ignore */ }
  applyTheme(saved);
}

function handleSystemThemeChange() {
  if (themeMode === 'system') applyTheme('system');
}

if (themeMedia) {
  if (typeof themeMedia.addEventListener === 'function') {
    themeMedia.addEventListener('change', handleSystemThemeChange);
  } else if (typeof themeMedia.addListener === 'function') {
    themeMedia.addListener(handleSystemThemeChange);
  }
}

function toggleTheme() {
  applyTheme(theme === 'dark' ? 'light' : 'dark');
}

function updateThemeButtons() {
  const sidebarBtn = $('#theme-toggle');
  if (sidebarBtn) {
    sidebarBtn.innerHTML = toHtml(html`${icon(theme === 'dark' ? 'sun' : 'moon', 17)}`);
    const label = t(theme === 'dark' ? '切换到浅色主题' : '切换到深色主题');
    sidebarBtn.title = label;
    sidebarBtn.setAttribute('aria-label', label);
  }
  const topBtn = $('#theme-toggle-top');
  if (topBtn) {
    topBtn.innerHTML = toHtml(html`${icon(theme === 'dark' ? 'sun' : 'moon', 16)}<span>${t(theme === 'dark' ? '浅色' : '深色')}</span>`);
  }
}

// ---- Router ----------------------------------------------------------------

function parseHash() {
  const raw = (location.hash || '').replace(/^#\/?/, '');
  const [pagePart, ...rest] = raw.split('/');
  const page = NAV.some((n) => n.id === pagePart) ? pagePart : 'overview';
  let param = '';
  if (rest.length > 0) {
    try { param = decodeURIComponent(rest.join('/')); } catch { param = rest.join('/'); }
  }
  return { page, param };
}

function navigate(page, param = '') {
  const target = `#/${page}${param ? `/${encodeURIComponent(param)}` : ''}`;
  if (location.hash === target) {
    renderRoute();
  } else {
    location.hash = target;
  }
}

function focusPageSearch() {
  const input = document.querySelector('#view [data-page-search]');
  if (!(input instanceof HTMLElement)) return false;
  try { input.focus({ preventScroll: true }); } catch { input.focus(); }
  if (typeof input.select === 'function') {
    try { input.select(); } catch { /* ignore */ }
  }
  return true;
}

function renderNav() {
  const nav = $('#nav');
  if (!nav) return;
  nav.innerHTML = toHtml(html`
    ${NAV.map((item) => html`
      <button class="nav-item" type="button" data-nav="${item.id}">
        ${icon(item.icon, 18)}
        <span>${t(item.label)}</span>
        <span class="nav-count" data-nav-count="${item.id}" hidden></span>
      </button>`)}`);
}

function initNav() {
  const nav = $('#nav');
  if (!nav) return;
  nav.addEventListener('click', (ev) => {
    const btn = ev.target instanceof Element ? ev.target.closest('[data-nav]') : null;
    if (!btn) return;
    navigate(btn.getAttribute('data-nav') || 'overview');
  });
}

function setActiveNav(page) {
  for (const btn of document.querySelectorAll('[data-nav]')) {
    const active = btn.getAttribute('data-nav') === page;
    btn.classList.toggle('active', active);
    if (active) btn.setAttribute('aria-current', 'page');
    else btn.removeAttribute('aria-current');
  }
}

// ---- Compact navigation drawer (narrow windows) ---------------------------

function initNavDrawer() {
  const toggle = $('#nav-toggle');
  const scrim = $('#sidebar-scrim');
  const sidebar = $('#sidebar');
  const compact = window.matchMedia('(max-width: 880px)');
  if (!toggle || !sidebar) return () => {};

  const isOpen = () => document.body.classList.contains('nav-open');
  const setOpen = (open, { restoreFocus = false } = {}) => {
    const next = !!open && compact.matches;
    document.body.classList.toggle('nav-open', next);
    toggle.setAttribute('aria-expanded', next ? 'true' : 'false');
    toggle.setAttribute('aria-label', t(next ? '关闭导航' : '打开导航'));
    if (next) {
      const target = sidebar.querySelector('.nav-item.active') || sidebar.querySelector('.nav-item');
      window.setTimeout(() => {
        if (!document.body.classList.contains('nav-open')) return;
        try { target?.focus({ preventScroll: true }); } catch { /* ignore */ }
      }, 140);
    } else if (restoreFocus) {
      try { toggle.focus({ preventScroll: true }); } catch { /* ignore */ }
    }
  };
  const close = () => {
    if (!isOpen()) return;
    const focusInside = sidebar.contains(document.activeElement);
    setOpen(false, { restoreFocus: focusInside });
  };

  toggle.addEventListener('click', () => setOpen(!isOpen(), { restoreFocus: true }));
  scrim?.addEventListener('click', close);
  document.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape' && isOpen()) close();
  });
  const onBreakpoint = () => { if (isOpen()) setOpen(false, { restoreFocus: true }); };
  if (typeof compact.addEventListener === 'function') compact.addEventListener('change', onBreakpoint);
  else if (typeof compact.addListener === 'function') compact.addListener(onBreakpoint);

  return () => setOpen(false);
}

function updateNavCounts() {
  const active = activeTasks().length;
  const badge = document.querySelector('[data-nav-count="tasks"]');
  if (badge) {
    badge.hidden = active === 0;
    badge.textContent = String(active);
  }
}

async function renderRoute() {
  const { page, param } = parseHash();
  const nav = NAV.find((n) => n.id === page) || NAV[0];
  if (pendingSearchPage && pendingSearchPage !== page) pendingSearchPage = '';

  if (typeof currentCleanup === 'function') {
    try { currentCleanup(); } catch (err) { console.warn('page cleanup failed', err); }
    currentCleanup = null;
  }

  setActiveNav(nav.id);
  closeNavDrawer();
  $('#page-title').textContent = t(nav.title);
  $('#page-subtitle').textContent = t(nav.subtitle);

  const view = $('#view');
  view.innerHTML = '';
  view.scrollTop = 0;
  const container = document.createElement('div');
  container.className = 'page';
  view.appendChild(container);

  const seq = ++routeSeq;
  // Pages call searchReady() as soon as their searchable shell is in the DOM,
  // before awaiting data loads, so Ctrl+K focus does not wait for slow scans.
  const searchReady = () => {
    if (seq !== routeSeq || pendingSearchPage !== page) return;
    pendingSearchPage = '';
    focusPageSearch();
  };
  const ctx = {
    state,
    param,
    navigate,
    setTheme: applyTheme,
    getTheme: () => theme,
    getThemeMode: () => themeMode,
    setLocale: applyLocaleMode,
    getLocaleMode,
    getAccent,
    setAccent: (value) => {
      const next = persistAccent(value);
      applyAccent(document, next, theme);
      return next;
    },
    getDensity,
    setDensity: (value) => applyDensity(document, persistDensity(value)),
    getMotion,
    setMotion: (value) => applyMotion(document, persistMotion(value)),
    isCurrent: () => seq === routeSeq,
    searchReady,
  };

  const mod = PAGES[nav.id];
  if (!mod || typeof mod.render !== 'function') {
    if (pendingSearchPage === page) pendingSearchPage = '';
    container.innerHTML = toHtml(errorBanner(t('页面 {id} 不存在', { id: nav.id }), t('页面加载失败')));
    return;
  }
  try {
    const cleanup = await mod.render(container, ctx);
    if (seq !== routeSeq) {
      if (typeof cleanup === 'function') cleanup();
      return;
    }
    currentCleanup = typeof cleanup === 'function' ? cleanup : null;
  } catch (err) {
    console.error(err);
    if (pendingSearchPage === page) pendingSearchPage = '';
    container.innerHTML = toHtml(errorBanner(errorText(err), t('页面加载失败')));
  }
  if (seq === routeSeq && pendingSearchPage === page) {
    pendingSearchPage = '';
    focusPageSearch();
  }
}

// ---- Global topbar & task dock --------------------------------------------

function renderTopbarActions() {
  const actions = $('#topbar-actions');
  if (!actions) return;
  actions.innerHTML = toHtml(html`
    <button class="btn btn-soft btn-sm" type="button" id="topbar-tasks" data-topbar-tasks hidden></button>
    <button class="btn btn-ghost btn-sm" type="button" id="theme-toggle-top" title="${t('切换深色 / 浅色主题')}"></button>`);
  actions.querySelector('#topbar-tasks')?.addEventListener('click', () => {
    const first = activeTasks()[0];
    navigate('tasks', first ? first.task.id : '');
  });
  actions.querySelector('#theme-toggle-top')?.addEventListener('click', toggleTheme);
  updateThemeButtons();
  updateTopbarTasks();
}

function updateTopbarTasks() {
  const btn = $('#topbar-tasks');
  if (!btn) return;
  const active = activeTasks();
  if (active.length === 0) {
    btn.hidden = true;
    return;
  }
  btn.hidden = false;
  btn.title = t('{n} 个任务执行中，点击查看', { n: active.length });
  btn.innerHTML = toHtml(html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>${t('{n} 个任务执行中', { n: active.length })}</span>`);
}

// Dock cards are keyed by task id and patched in place. Rebuilding innerHTML on
// every progress/log event would replay the entry animation and restart the
// spinner and progress sheen, making the box flicker during downloads.
function createDockCard(taskId) {
  const el = document.createElement('div');
  el.className = 'task-dock-card';
  el.dataset.dockTask = taskId;
  el.setAttribute('role', 'button');
  el.setAttribute('tabindex', '0');
  el.innerHTML = toHtml(html`
    <div class="task-dock-top">
      <span data-dock-state></span>
      <span class="task-dock-title" data-dock-title></span>
      <span class="task-dock-percent" data-dock-percent></span>
    </div>
    <div class="progress"><div class="progress-fill" data-dock-fill></div></div>
    <div class="row-between">
      <span class="task-dock-msg" data-dock-msg></span>
      <button class="btn btn-ghost btn-xs" type="button" data-dock-cancel></button>
    </div>`);
  const cancelEl = el.querySelector('[data-dock-cancel]');
  cancelEl.dataset.dockCancel = taskId;
  return {
    el,
    stateEl: el.querySelector('[data-dock-state]'),
    titleEl: el.querySelector('[data-dock-title]'),
    pctEl: el.querySelector('[data-dock-percent]'),
    fillEl: el.querySelector('[data-dock-fill]'),
    msgEl: el.querySelector('[data-dock-msg]'),
    cancelEl,
    running: null,
    title: null,
    pct: null,
    message: null,
    cancelLabel: null,
    cardTitle: null,
  };
}

function updateDockCard(card, task) {
  const running = task.status === 'running';
  if (card.running !== running) {
    card.stateEl.innerHTML = running
      ? '<span class="spinner spinner-sm" aria-hidden="true"></span>'
      : toHtml(html`${icon('clock', 15)}`);
    card.running = running;
  }
  const title = task.title ? t(task.title) : t('任务');
  if (card.title !== title) {
    card.titleEl.textContent = title;
    card.title = title;
  }
  const pct = clampPercent(task.progress);
  if (card.pct !== pct) {
    card.pct = pct;
    card.pctEl.textContent = `${pct}%`;
    card.fillEl.style.width = `${pct}%`;
  }
  const message = task.message ? t(task.message) : (task.status === 'pending' ? t('等待开始…') : t('正在执行…'));
  if (card.message !== message) {
    card.msgEl.textContent = message;
    card.message = message;
  }
  const cancelLabel = t('取消');
  if (card.cancelLabel !== cancelLabel) {
    card.cancelEl.textContent = cancelLabel;
    card.cancelLabel = cancelLabel;
  }
  const cardTitle = t('点击查看任务详情');
  if (card.cardTitle !== cardTitle) {
    card.el.title = cardTitle;
    card.cardTitle = cardTitle;
  }
}

function syncDockChildren(dock, desired) {
  for (let idx = 0; idx < desired.length; idx++) {
    const node = desired[idx];
    if (dock.children[idx] !== node) dock.insertBefore(node, dock.children[idx] || null);
  }
  while (dock.children.length > desired.length) dock.lastElementChild.remove();
}

function renderTaskDock() {
  const dock = $('#task-dock');
  if (!dock) return;
  const active = activeTasks();
  if (active.length === 0) {
    dock.hidden = true;
    dock.innerHTML = '';
    dockCards.clear();
    dockMoreEl = null;
    return;
  }
  dock.hidden = false;
  const visible = active.slice(0, 3);
  const keep = new Set(visible.map(({ task }) => task.id));
  for (const [id, card] of dockCards) {
    if (!keep.has(id)) {
      card.el.remove();
      dockCards.delete(id);
    }
  }
  const desired = [];
  for (const { task } of visible) {
    let card = dockCards.get(task.id);
    if (!card) {
      card = createDockCard(task.id);
      dockCards.set(task.id, card);
    }
    updateDockCard(card, task);
    desired.push(card.el);
  }
  if (active.length > 3) {
    if (!dockMoreEl) {
      dockMoreEl = document.createElement('div');
      dockMoreEl.className = 'task-dock-card';
      dockMoreEl.dataset.dockMore = '';
    }
    const text = t('还有 {n} 个任务执行中，点击查看全部', { n: active.length - 3 });
    if (dockMoreEl.textContent !== text) dockMoreEl.textContent = text;
    desired.push(dockMoreEl);
  } else if (dockMoreEl) {
    dockMoreEl.remove();
    dockMoreEl = null;
  }
  syncDockChildren(dock, desired);
}

function updateTaskUi() {
  updateNavCounts();
  updateTopbarTasks();
  renderTaskDock();
}

function initTaskDock() {
  const dock = $('#task-dock');
  if (!dock) return;
  dock.addEventListener('click', async (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;
    const cancelBtn = target.closest('[data-dock-cancel]');
    if (cancelBtn) {
      ev.stopPropagation();
      const id = cancelBtn.getAttribute('data-dock-cancel') || '';
      cancelBtn.setAttribute('disabled', 'disabled');
      try {
        const ok = await api.cancelTask(id);
        if (ok) toast(t('已请求取消任务'), 'info', 2400);
        else {
          cancelBtn.disabled = false;
          toast(t('任务已结束或无法取消'), 'warning', 2400);
        }
      } catch (err) {
        cancelBtn.disabled = false;
        toastError(err, t('取消任务失败'));
      }
      return;
    }
    const card = target.closest('[data-dock-task]');
    if (card) {
      navigate('tasks', card.getAttribute('data-dock-task') || '');
      return;
    }
    if (target.closest('[data-dock-more]')) navigate('tasks');
  });
}

// ---- Boot ------------------------------------------------------------------

async function boot() {
  initLocale();
  applyStaticTranslations();
  applySavedTheme();
  applyStoredAppearance(document, theme);
  initWindowControls();
  renderNav();
  initNav();
  closeNavDrawer = initNavDrawer();
  renderTopbarActions();
  initTaskDock();
  $('#theme-toggle')?.addEventListener('click', toggleTheme);
  $('#update-badge')?.addEventListener('click', () => navigate('settings', 'about'));
  onUpdateEvent(applyUpdateInfo);
  api.getAppUpdate().then(applyUpdateInfo).catch(() => {});

  try {
    const [info, providers] = await Promise.all([api.getInfo(), api.listProviders()]);
    state.info = info;
    state.providers = providers || [];
    const versionEl = $('#sidebar-version');
    if (versionEl && info) {
      versionEl.textContent = `${formatVersion(info.version)} · ${info.os}/${info.arch}`;
      versionEl.title = `Lambda ${formatVersion(info.version)} (${info.identifier})`;
    }
  } catch (err) {
    console.error(err);
    toastError(err, t('初始化失败'));
  }

  initTaskTracker().catch((err) => console.warn('task tracker init failed', err));
  subscribeTasks(updateTaskUi);
  updateTaskUi();

  onTaskFinished((task) => {
    if (!task) return;
    const title = task.title ? t(task.title) : (task.kind ? operationLabel(task.kind) : t('操作'));
    if (task.status === 'succeeded') {
      toast(t('任务完成：{title}', { title }), 'success', 3200);
    } else if (task.status === 'failed') {
      const detail = task.error ? ` — ${truncate(t(task.error), 140)}` : '';
      toast(t('任务失败：{title}{detail}', { title, detail }), 'error', 6500);
    } else if (task.status === 'canceled') {
      toast(t('任务已取消：{title}', { title }), 'warning', 3200);
    }
    updateTaskUi();
  });

  window.addEventListener('hashchange', renderRoute);
  window.addEventListener('keydown', (ev) => {
    if (!(ev.ctrlKey || ev.metaKey) || ev.altKey || ev.shiftKey || ev.key.toLowerCase() !== 'k') return;
    // Leave shortcut handling to dialogs and editors that are already open.
    if (document.querySelector('.modal-backdrop')) return;
    ev.preventDefault();
    if (focusPageSearch()) {
      pendingSearchPage = '';
      return;
    }
    const { page } = parseHash();
    const targetPage = SEARCH_PAGES.has(page) ? page : 'toolchains';
    pendingSearchPage = targetPage;
    if (targetPage !== page) navigate(targetPage);
  });

  renderRoute();
}

boot().catch((err) => {
  console.error(err);
  const view = document.getElementById('view');
  if (view) view.innerHTML = toHtml(errorBanner(errorText(err), t('Lambda 启动失败')));
});
