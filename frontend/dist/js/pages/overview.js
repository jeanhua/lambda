// Overview page: scan summary, provider health cards, quick actions, recent
// tasks and update check results.

import { html, toHtml } from '../html.js';
import { icon } from '../icons.js';
import { api, errorText } from '../api.js';
import { badge, emptyState, errorBanner, loadingBlock, toastError } from '../ui.js';
import {
  formatRelative,
  formatTime,
  operationLabel,
  providerName,
  statusLabel,
  statusTone,
} from '../format.js';
import { onTaskFinished, snapshotTasks, subscribeTasks } from '../taskstore.js';
import { markScanStale, rememberScan } from '../scanstore.js';
import { groupProviders } from '../providerfilter.js';
import { providerGlyph } from '../brandicons.js';
import { t } from '../i18n.js';

const OVERVIEW_CACHE_TTL = 5 * 60 * 1000;

// Module-level cache shared across route visits so returning to the overview
// page shows the previous scan instantly instead of re-running full scans.
const overviewCache = {
  scan: null,
  settings: null,
  providers: null,
  report: null,
  loadedAt: 0,
  dirty: false,
};

export function invalidateOverviewCache({ clearReport = true } = {}) {
  overviewCache.dirty = true;
  markScanStale();
  if (clearReport) overviewCache.report = null;
}

onTaskFinished((task) => {
  if (task && (task.status === 'succeeded' || task.status === 'failed')) {
    invalidateOverviewCache({ clearReport: task.status === 'succeeded' });
  }
});

const GROUP_HINTS = {
  toolchain: '语言运行时与 SDK',
  tool: '构建工具与包管理器',
  vcs: 'Git、GitHub CLI 与 Git LFS',
};

function providerCardHtml(p, det) {
  const installs = det?.installations || [];
  const active = installs.find((i) => i.active) || installs.find((i) => i.selected);
  const issues = det?.issues || [];
  return html`
    <div class="provider-card" data-provider-card="${p.id}" role="button" tabindex="0">
      <div class="provider-card-head">
        ${providerGlyph(p.id)}
        <div class="grow">
          <div class="provider-card-name">${p.name ? t(p.name) : providerName(p.id)}</div>
          <div class="provider-card-sub">${det?.found ? t('当前版本 {version}', { version: active?.version || installs[0]?.version || t('未知') }) : t('未检测到安装')}</div>
        </div>
        ${det?.found ? badge(t('已就绪'), 'ok', 'check') : badge(t('未找到'), 'muted')}
      </div>
      <div class="provider-card-meta">
        <div class="provider-metric"><strong>${installs.length}</strong><span>${t('安装')}</span></div>
        <div class="provider-metric"><strong>${installs.filter((i) => i.managed).length}</strong><span>${t('受管')}</span></div>
        <div class="provider-metric"><strong>${(det?.tools || []).length}</strong><span>${t('工具')}</span></div>
      </div>
      <div class="provider-card-foot">
        <span>${issues.length > 0 ? html`<span style="color:var(--warn)">${t('{n} 条提示', { n: issues.length })}</span>` : (det?.error ? html`<span style="color:var(--danger)">${t('检测异常')}</span>` : t('检测正常'))}</span>
        <span class="row" style="gap:4px">${t('详情')} ${icon('arrowRight', 13)}</span>
      </div>
    </div>`;
}

function statCard(iconName, tone, value, label, hint = '') {
  return html`
    <div class="stat-card">
      <div class="stat-icon tone-${tone}">${icon(iconName, 21)}</div>
      <div class="grow">
        <div class="stat-value">${value}</div>
        <div class="stat-label">${label}</div>
        ${hint ? html`<div class="stat-hint">${hint}</div>` : ''}
      </div>
    </div>`;
}

function recentTasksHtml() {
  const tasks = snapshotTasks().slice(0, 6);
  if (tasks.length === 0) {
    return emptyState(t('还没有任务记录'), t('执行安装、升级、配置修改或清理操作后会在这里生成任务记录。'), 'tasks');
  }
  return html`
    <div>
      ${tasks.map(({ task }) => html`
        <div class="list-row" data-open-task="${task.id}" role="button" tabindex="0">
          <span class="dot ${task.status === 'running' ? 'dot-ok' : task.status === 'failed' ? 'dot-danger' : task.status === 'succeeded' ? 'dot-ok' : 'dot-muted'}"></span>
          <div class="grow">
            <div class="list-row-title">${task.title ? t(task.title) : t('任务')}</div>
            <div class="list-row-sub">${operationLabel(task.kind)} · ${formatTime(task.createdAt)}${task.status === 'running' ? ` · ${task.progress}%` : ''}</div>
          </div>
          ${badge(statusLabel(task.status), statusTone(task.status))}
        </div>`)}
    </div>`;
}

function updatesHtml(report, checking, error) {
  if (checking) return loadingBlock(t('正在检查可用更新…'));
  if (error) return errorBanner(error, t('检查更新失败'));
  if (!report || !Array.isArray(report.items) || report.items.length === 0) {
    return emptyState(t('尚未检查更新'), t('点击“检查更新”查询各工具链是否有新版本可用。'), 'refresh');
  }
  return html`
    <div>
      ${report.items.map((item) => {
        const tone = item.error ? 'warning' : item.updateAvailable ? 'brand' : 'ok';
        const label = item.error ? t('检查失败') : item.updateAvailable ? t('有新版本') : t('已是最新');
        return html`
          <div class="list-row" style="cursor:default">
            <div class="grow">
              <div class="list-row-title">${providerName(item.provider)} ${item.current ? html`<span class="muted">· ${t('当前 {version}', { version: item.current })}</span>` : ''}</div>
              <div class="list-row-sub">
                ${item.error ? t(item.error) : item.updateAvailable ? t('最新版本 {version}', { version: item.latest || item.latestLts || t('未知') }) : t('最新 {version}', { version: item.latest || item.latestLts || item.current || '—' })}
              </div>
            </div>
            ${badge(label, tone)}
          </div>`;
      })}
    </div>`;
}

export async function render(container, ctx) {
  const cached = Boolean(overviewCache.scan);
  let loading = !cached;
  let loadError = '';
  let providers = overviewCache.providers || (Array.isArray(ctx.state.providers) ? ctx.state.providers : []);
  let scan = overviewCache.scan;
  let settings = overviewCache.settings;
  let scanning = false;
  let report = overviewCache.report;
  let checking = false;
  let updateError = '';
  let alive = true;
  let refreshTimer = 0;
  let offTasks = () => {};
  let offFinish = () => {};

  function storeOverviewCache() {
    overviewCache.scan = scan;
    overviewCache.settings = settings;
    overviewCache.providers = providers;
    overviewCache.report = report;
    overviewCache.loadedAt = Date.now();
    overviewCache.dirty = false;
    rememberScan(scan);
  }

  function renderAll() {
    if (!alive) return;
    if (loading) {
      container.innerHTML = toHtml(html`${loadingBlock(t('正在检测本机工具链…'))}`);
      return;
    }
    if (loadError && !scan) {
      container.innerHTML = toHtml(html`${errorBanner(loadError, t('加载失败'))}`);
      return;
    }

    const detections = scan?.providers || [];
    const foundCount = detections.filter((d) => d.found).length;
    const totalInstallations = detections.reduce((sum, d) => sum + (d.installations?.length || 0), 0);
    const managedInstallations = detections.reduce((sum, d) => sum + (d.installations || []).filter((i) => i.managed).length, 0);
    const totalTools = detections.reduce((sum, d) => sum + (d.tools?.length || 0), 0);
    const roots = settings?.workspaceRoots || [];
    const providerList = providers.length ? providers : detections.map((d) => ({ id: d.provider, name: providerName(d.provider) }));
    const providerGroups = groupProviders(providerList, '');

    container.innerHTML = toHtml(html`
      <div class="row-between">
        <div class="row muted" style="font-size:12.5px">
          ${icon('clock', 14)}
          <span>${t('上次扫描：{time}', { time: scan?.generatedAt ? formatTime(scan.generatedAt, true) : '—' })}</span>
          ${settings?.platform ? html`<span>· ${t('平台')} ${settings.platform}</span>` : ''}
          ${scan?.system?.hostname ? html`<span>· ${scan.system.hostname}</span>` : ''}
        </div>
        <div class="row">
          <button class="btn btn-ghost" type="button" data-action="check-updates" ${checking ? 'disabled' : ''}>
            ${checking ? html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>${t('检查中…')}</span>` : html`${icon('refresh', 15)}<span>${t('检查更新')}</span>`}
          </button>
          <button class="btn btn-primary" type="button" data-action="scan" ${scanning ? 'disabled' : ''}>
            ${scanning ? html`<span class="spinner spinner-sm on-primary" aria-hidden="true"></span><span>${t('正在扫描…')}</span>` : html`${icon('refresh', 15)}<span>${t('一键扫描')}</span>`}
          </button>
        </div>
      </div>

      ${loadError ? errorBanner(loadError, t('部分数据加载失败')) : ''}

      <div class="grid grid-stats">
        ${statCard('toolchains', '', html`${foundCount}<small> / ${providers.length || detections.length}</small>`, t('已检测到的工具'), t('含语言工具链、构建工具与版本控制工具'))}
        ${statCard('package', 'info', String(totalInstallations), t('发现的工具链安装'), t('相关工具 {n} 个，含系统安装与 Lambda 托管', { n: totalTools }))}
        ${statCard('shield', 'ok', String(managedInstallations), t('Lambda 托管安装'), t('位于应用数据目录，可安全卸载'))}
        ${statCard('folder', 'warn', String(roots.length), t('工作区根目录'), roots.length ? t('项目产物扫描范围') : t('尚未配置，可在设置中添加'))}
      </div>

      <section class="stack" style="gap:14px">
        <div class="row-between">
          <h2 style="font-size:15px;font-weight:650">${t('工具链与开发工具')}</h2>
          <button class="btn btn-ghost btn-sm" type="button" data-route="toolchains">${t('管理全部')} ${icon('arrowRight', 14)}</button>
        </div>
        ${providerGroups.map((group) => html`
          <div class="overview-group">
            <div class="overview-group-head">
              <h3 class="overview-group-title">${group.label}</h3>
              <span class="count-pill">${group.providers.length}</span>
              ${GROUP_HINTS[group.id] ? html`<span class="muted overview-group-hint">${t(GROUP_HINTS[group.id])}</span>` : ''}
            </div>
            <div class="provider-cards">
              ${group.providers.map((p) => providerCardHtml(p, detections.find((d) => d.provider === p.id)))}
            </div>
          </div>`)}
      </section>

      <section class="stack" style="gap:10px">
        <h2 style="font-size:15px;font-weight:650">${t('快捷操作')}</h2>
        <div class="quick-actions">
          <button class="quick-action" type="button" data-route="toolchains">
            <span class="qa-icon">${icon('download', 18)}</span>
            <span><strong>${t('安装工具链与工具')}</strong><span>${t('支持 Maven、Gradle、CMake、vcpkg、Git、GitHub CLI、Git LFS 等')}</span></span>
          </button>
          <button class="quick-action" type="button" data-route="config">
            <span class="qa-icon">${icon('config', 18)}</span>
            <span><strong>${t('镜像与配置')}</strong><span>${t('切换 npm / pnpm / Gradle 镜像源、快照与迁移')}</span></span>
          </button>
          <button class="quick-action" type="button" data-route="deps">
            <span class="qa-icon">${icon('deps', 18)}</span>
            <span><strong>${t('依赖与空间')}</strong><span>${t('清理缓存、迁移与全局包')}</span></span>
          </button>
          <button class="quick-action" type="button" data-route="doctor">
            <span class="qa-icon">${icon('doctor', 18)}</span>
            <span><strong>${t('健康诊断')}</strong><span>${t('检查 PATH 与环境变量')}</span></span>
          </button>
        </div>
      </section>

      <div class="grid grid-2">
        <section class="card">
          <div class="card-head">
            <div class="card-title">${icon('tasks', 17)}<span>${t('最近任务')}</span></div>
            <button class="btn btn-ghost btn-sm" type="button" data-route="tasks">${t('全部任务')}</button>
          </div>
          <div data-recent-tasks>${recentTasksHtml()}</div>
        </section>
        <section class="card" data-updates-section>
          <div class="card-head">
            <div class="card-title">${icon('refresh', 17)}<span>${t('更新检查')}</span></div>
            ${report?.checkedAt ? html`<span class="muted" style="font-size:12px">${t('{time}检查', { time: formatRelative(report.checkedAt) })}</span>` : ''}
          </div>
          <div data-updates>${updatesHtml(report, checking, updateError)}</div>
        </section>
      </div>`);
  }

  function refreshRecent() {
    if (!alive) return;
    const el = container.querySelector('[data-recent-tasks]');
    if (el) el.innerHTML = toHtml(recentTasksHtml());
  }

  async function doScan() {
    if (scanning) return;
    scanning = true;
    loadError = '';
    renderAll();
    try {
      const [prov, res, set] = await Promise.all([
        api.listProviders().catch(() => providers),
        api.scan(),
        api.getSettings().catch(() => settings),
      ]);
      if (!alive) return;
      if (prov) providers = prov || [];
      scan = res;
      if (set) settings = set;
      storeOverviewCache();
    } catch (err) {
      if (!alive) return;
      loadError = errorText(err);
      toastError(err, t('扫描失败'));
    } finally {
      scanning = false;
      renderAll();
    }
  }

  function quietRescan() {
    if (scanning) return;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    refreshTimer = window.setTimeout(async () => {
      if (!alive) return;
      try {
        const [res, set] = await Promise.all([api.scan(), api.getSettings()]);
        if (!alive || scanning) return;
        scan = res;
        if (set) settings = set;
        storeOverviewCache();
        renderAll();
      } catch {
        // Quiet refresh failures are non-fatal; the user can scan manually.
      }
    }, 250);
  }

  function scrollToUpdates() {
    if (!alive) return;
    const section = container.querySelector('[data-updates-section]');
    if (section && typeof section.scrollIntoView === 'function') {
      section.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
  }

  async function doCheckUpdates() {
    if (checking) return;
    checking = true;
    updateError = '';
    renderAll();
    scrollToUpdates();
    try {
      report = await api.checkUpdates();
      overviewCache.report = report;
    } catch (err) {
      updateError = errorText(err);
    } finally {
      checking = false;
      renderAll();
      scrollToUpdates();
    }
  }

  container.addEventListener('click', (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;
    const actionBtn = target.closest('[data-action]');
    if (actionBtn) {
      const action = actionBtn.getAttribute('data-action');
      if (action === 'scan') doScan();
      else if (action === 'check-updates') doCheckUpdates();
      return;
    }
    const routeBtn = target.closest('[data-route]');
    if (routeBtn) {
      ctx.navigate(routeBtn.getAttribute('data-route') || 'overview');
      return;
    }
    const providerCard = target.closest('[data-provider-card]');
    if (providerCard) {
      ctx.navigate('toolchains', providerCard.getAttribute('data-provider-card') || '');
      return;
    }
    const taskRow = target.closest('[data-open-task]');
    if (taskRow) ctx.navigate('tasks', taskRow.getAttribute('data-open-task') || '');
  });

  container.addEventListener('keydown', (ev) => {
    if (ev.key !== 'Enter' && ev.key !== ' ') return;
    const target = ev.target instanceof Element ? ev.target : null;
    const card = target?.closest('[data-provider-card], [data-open-task]');
    if (card) {
      ev.preventDefault();
      card.click();
    }
  });

  offTasks = subscribeTasks(refreshRecent);
  offFinish = onTaskFinished((task) => {
    if (!alive) return;
    if (task && (task.status === 'succeeded' || task.status === 'failed')) {
      if (task.status === 'succeeded') {
        report = null;
        updateError = '';
      }
      quietRescan();
    }
  });

  const cleanup = () => {
    alive = false;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    offTasks();
    offFinish();
  };

  renderAll();

  const cacheFresh = cached && !overviewCache.dirty && (Date.now() - overviewCache.loadedAt) < OVERVIEW_CACHE_TTL;
  if (cacheFresh) return cleanup;

  if (cached) {
    // Show cached data immediately, then refresh quietly in the background.
    try {
      const [prov, res, set] = await Promise.all([
        api.listProviders().catch(() => providers),
        api.scan(),
        api.getSettings().catch(() => settings),
      ]);
      if (!alive) return cleanup;
      if (prov) providers = prov || [];
      scan = res;
      if (set) settings = set;
      storeOverviewCache();
      loadError = '';
    } catch (err) {
      if (!alive) return cleanup;
      loadError = errorText(err);
    } finally {
      if (alive) renderAll();
    }
    return cleanup;
  }

  try {
    const [prov, res, set] = await Promise.all([api.listProviders(), api.scan(), api.getSettings()]);
    if (!alive) return cleanup;
    providers = prov || [];
    scan = res;
    settings = set;
    storeOverviewCache();
  } catch (err) {
    if (!alive) return cleanup;
    loadError = errorText(err);
  } finally {
    loading = false;
    if (alive) renderAll();
  }
  return cleanup;
}
