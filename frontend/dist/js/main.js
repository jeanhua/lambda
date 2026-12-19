// Application bootstrap: theme, navigation shell, hash router, global task
// dock and task event wiring. Pages live in ./pages/*.js and receive a shared
// context object from the router.

import { html, toHtml } from './html.js';
import { icon } from './icons.js';
import { api, errorText } from './api.js';
import { $, toast, toastError, errorBanner } from './ui.js';
import { initWindowControls } from './titlebar.js';
import { clampPercent, truncate } from './format.js';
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
  { id: 'settings', label: '设置与关于', icon: 'settings', title: '设置与关于', subtitle: '工作区、数据目录、检测目录与外观' },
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
const SEARCH_PAGES = new Set(['toolchains', 'config']);

const state = {
  info: null,
  providers: [],
};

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
  try {
    // The legacy key stored the resolved theme before follow-system existed;
    // drop it so old auto-saved defaults cannot pin the theme.
    localStorage.removeItem(LEGACY_THEME_STORAGE_KEY);
    if (themeMode === 'system') localStorage.removeItem(THEME_STORAGE_KEY);
    else localStorage.setItem(THEME_STORAGE_KEY, themeMode);
  } catch { /* ignore */ }
  updateThemeButtons();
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
    sidebarBtn.title = theme === 'dark' ? '切换到浅色主题' : '切换到深色主题';
  }
  const topBtn = $('#theme-toggle-top');
  if (topBtn) {
    topBtn.innerHTML = toHtml(html`${icon(theme === 'dark' ? 'sun' : 'moon', 16)}<span>${theme === 'dark' ? '浅色' : '深色'}</span>`);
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
        <span>${item.label}</span>
        <span class="nav-count" data-nav-count="${item.id}" hidden></span>
      </button>`)}`);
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
    toggle.setAttribute('aria-label', next ? '关闭导航' : '打开导航');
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
    try { currentCleanup(); } catch (err) { console.warn('页面清理失败', err); }
    currentCleanup = null;
  }

  setActiveNav(nav.id);
  closeNavDrawer();
  $('#page-title').textContent = nav.title;
  $('#page-subtitle').textContent = nav.subtitle;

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
    isCurrent: () => seq === routeSeq,
    searchReady,
  };

  const mod = PAGES[nav.id];
  if (!mod || typeof mod.render !== 'function') {
    if (pendingSearchPage === page) pendingSearchPage = '';
    container.innerHTML = toHtml(errorBanner(`页面 ${nav.id} 不存在`, '页面加载失败'));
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
    container.innerHTML = toHtml(errorBanner(errorText(err), '页面加载失败'));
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
    <button class="btn btn-ghost btn-sm" type="button" id="theme-toggle-top" title="切换深色 / 浅色主题"></button>`);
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
  btn.title = `${active.length} 个任务执行中，点击查看`;
  btn.innerHTML = toHtml(html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>${active.length} 个任务执行中</span>`);
}

function renderTaskDock() {
  const dock = $('#task-dock');
  if (!dock) return;
  const active = activeTasks();
  if (active.length === 0) {
    dock.hidden = true;
    dock.innerHTML = '';
    return;
  }
  dock.hidden = false;
  dock.innerHTML = toHtml(html`
    ${active.slice(0, 3).map((entry) => {
      const t = entry.task;
      const pct = clampPercent(t.progress);
      const running = t.status === 'running';
      return html`
        <div class="task-dock-card" data-dock-task="${t.id}" role="button" tabindex="0" title="点击查看任务详情">
          <div class="task-dock-top">
            ${running ? html`<span class="spinner spinner-sm" aria-hidden="true"></span>` : html`${icon('clock', 15)}`}
            <span class="task-dock-title">${t.title || '任务'}</span>
            <span class="task-dock-percent">${pct}%</span>
          </div>
          <div class="progress"><div class="progress-fill" style="width:${pct}%"></div></div>
          <div class="row-between">
            <span class="task-dock-msg">${t.message || (t.status === 'pending' ? '等待开始…' : '正在执行…')}</span>
            <button class="btn btn-ghost btn-xs" type="button" data-dock-cancel="${t.id}">取消</button>
          </div>
        </div>`;
    })}`);
  if (active.length > 3) {
    dock.insertAdjacentHTML('beforeend', toHtml(html`<div class="task-dock-card" data-dock-more>还有 ${active.length - 3} 个任务执行中，点击查看全部</div>`));
  }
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
        if (ok) toast('已请求取消任务', 'info', 2400);
        else toast('任务已结束或无法取消', 'warning', 2400);
      } catch (err) {
        toastError(err, '取消任务失败');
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
  applySavedTheme();
  initWindowControls();
  renderNav();
  closeNavDrawer = initNavDrawer();
  renderTopbarActions();
  initTaskDock();
  $('#theme-toggle')?.addEventListener('click', toggleTheme);

  try {
    const [info, providers] = await Promise.all([api.getInfo(), api.listProviders()]);
    state.info = info;
    state.providers = providers || [];
    const versionEl = $('#sidebar-version');
    if (versionEl && info) {
      versionEl.textContent = `v${info.version} · ${info.os}/${info.arch}`;
      versionEl.title = `Lambda ${info.version}（${info.identifier}）`;
    }
  } catch (err) {
    console.error(err);
    toastError(err, '初始化失败');
  }

  initTaskTracker().catch((err) => console.warn('初始化任务跟踪失败', err));
  subscribeTasks(updateTaskUi);
  updateTaskUi();

  onTaskFinished((task) => {
    if (!task) return;
    if (task.status === 'succeeded') {
      toast(`任务完成：${task.title || task.kind || '操作'}`, 'success', 3200);
    } else if (task.status === 'failed') {
      const detail = task.error ? ` — ${truncate(task.error, 140)}` : '';
      toast(`任务失败：${task.title || task.kind || '操作'}${detail}`, 'error', 6500);
    } else if (task.status === 'canceled') {
      toast(`任务已取消：${task.title || task.kind || '操作'}`, 'warning', 3200);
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
  if (view) view.innerHTML = toHtml(errorBanner(errorText(err), 'Lambda 启动失败'));
});
