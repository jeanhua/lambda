// Toolchains page: per-provider detection, installation management (upgrade,
// uninstall, activate), related tools and version-based installation.

import { html, toHtml } from '../html.js';
import { icon } from '../icons.js';
import { api, errorText } from '../api.js';
import {
  badge,
  emptyState,
  errorBanner,
  infoBanner,
  loadingBlock,
  openModal,
  runAction,
  toast,
} from '../ui.js';
import { showPlan } from '../plans.js';
import {
  capabilityLabel,
  formatTime,
  providerName,
  sourceLabel,
} from '../format.js';
import { onTaskFinished } from '../taskstore.js';
import { filterVersions } from '../versionfilter.js';
import { providerGlyph } from './overview.js';

export async function render(container, ctx) {
  let providers = Array.isArray(ctx.state.providers) ? ctx.state.providers : [];
  let current = '';
  let detection = null;
  let loadingProviders = true;
  let loadingDet = false;
  let detError = '';
  let providersError = '';

  // Installation version picker state.
  let versionsTarget = '';
  let versions = null;
  let versionsLoading = false;
  let versionsError = '';
  let selectedVersion = '';
  let versionQuery = '';
  let showAllVersions = false;
  let activateAfter = false;

  let alive = true;
  let refreshTimer = 0;
  let offFinish = () => {};

  const info = () => providers.find((p) => p.id === current) || { id: current, name: providerName(current), description: '', capabilities: [] };
  const hasCap = (cap) => (info().capabilities || []).includes(cap);

  // ---- Data loading --------------------------------------------------------

  async function loadProviders() {
    loadingProviders = true;
    providersError = '';
    renderAll();
    try {
      const list = await api.listProviders();
      if (!alive) return;
      providers = list || [];
      ctx.state.providers = providers;
    } catch (err) {
      if (!alive) return;
      providersError = errorText(err);
    } finally {
      loadingProviders = false;
    }
    if (!current) {
      const wanted = ctx.param && providers.some((p) => p.id === ctx.param) ? ctx.param : '';
      current = wanted || providers[0]?.id || '';
    }
    if (current) await loadDetection(current, true);
    else renderAll();
  }

  async function loadDetection(provider, showSpinner) {
    if (!provider) return;
    if (showSpinner) {
      loadingDet = true;
      detError = '';
      if (detection && detection.provider !== provider) detection = null;
      renderAll();
    }
    try {
      const det = await api.scanProvider(provider);
      if (!alive || provider !== current) return;
      detection = det;
      detError = '';
    } catch (err) {
      if (!alive || provider !== current) return;
      detError = errorText(err);
      detection = null;
    } finally {
      if (provider === current) loadingDet = false;
      renderAll();
    }
  }

  async function quietRefresh() {
    if (!alive || !current) return;
    const provider = current;
    try {
      const det = await api.scanProvider(provider);
      if (!alive || provider !== current) return;
      detection = det;
      renderAll();
    } catch {
      // Ignore quiet refresh failures.
    }
  }

  async function switchProvider(id) {
    if (!id || id === current) return;
    current = id;
    detection = null;
    loadingDet = true;
    detError = '';
    versions = null;
    versionsTarget = '';
    versionsError = '';
    selectedVersion = '';
    versionQuery = '';
    showAllVersions = false;
    try { history.replaceState(null, '', `#/toolchains/${encodeURIComponent(id)}`); } catch { /* ignore */ }
    renderAll();
    await loadDetection(id, false);
  }

  async function loadVersions() {
    if (versionsLoading || !current) return;
    const provider = current;
    versionsLoading = true;
    versionsError = '';
    versionQuery = '';
    showAllVersions = false;
    renderAll();
    try {
      const list = await api.versions(provider);
      if (!alive || provider !== current) return;
      versions = Array.isArray(list) ? list : [];
      versionsTarget = provider;
      if (versions.length === 0) {
        selectedVersion = '';
        versionsError = '没有可用的版本列表';
      } else {
        const preferred = versions.find((v) => v.latest) || versions.find((v) => v.lts) || versions[0];
        selectedVersion = preferred.version;
      }
    } catch (err) {
      if (!alive || provider !== current) return;
      versions = null;
      versionsTarget = '';
      selectedVersion = '';
      versionQuery = '';
      versionsError = errorText(err);
    } finally {
      versionsLoading = false;
      renderAll();
    }
  }

  // ---- Plan actions --------------------------------------------------------

  async function planAndShow(button, busyLabel, fn) {
    await runAction(button, busyLabel, async () => {
      const plan = await fn();
      showPlan(plan);
    }, { errorPrefix: '生成方案失败' });
  }

  function installationActions(inst) {
    const caps = info().capabilities || [];
    const buttons = [];
    if (inst.details && Object.keys(inst.details).length > 0 || (inst.notes && inst.notes.length > 0) || inst.activation) {
      buttons.push(html`<button class="btn btn-ghost btn-xs" type="button" data-action="details" data-id="${inst.id}">详情</button>`);
    }
    if (caps.includes('activate') && !inst.active && !inst.selected) {
      buttons.push(html`<button class="btn btn-soft btn-xs" type="button" data-action="activate" data-id="${inst.id}">${icon('check', 12)}<span>激活</span></button>`);
    }
    if (caps.includes('upgrade')) {
      buttons.push(html`<button class="btn btn-ghost btn-xs" type="button" data-action="upgrade" data-id="${inst.id}">${icon('upload', 12)}<span>升级</span></button>`);
    }
    if (caps.includes('uninstall') && inst.managed) {
      buttons.push(html`<button class="btn btn-danger-ghost btn-xs" type="button" data-action="uninstall" data-id="${inst.id}">${icon('trash', 12)}<span>卸载</span></button>`);
    }
    return buttons;
  }

  function renderInstallations() {
    const installs = detection?.installations || [];
    if (installs.length === 0) {
      return html`<div class="card-body">${emptyState(`未检测到 ${info().name} 安装`, '可以从下方选择版本安装到 Lambda 受管目录，或确认已安装并在 PATH 中。', 'toolchains')}</div>`;
    }
    return html`
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr><th>版本</th><th>状态</th><th>来源</th><th>路径</th><th class="col-actions">操作</th></tr>
          </thead>
          <tbody>
            ${installs.map((inst) => html`
              <tr class="${inst.active ? 'row-selected' : ''}">
                <td>
                  <div class="cell-main">${inst.version || inst.name || '未知版本'}</div>
                  ${inst.name && inst.version && inst.name !== inst.version ? html`<div class="cell-sub">${inst.name}</div>` : ''}
                  ${inst.rawVersion && inst.rawVersion !== inst.version ? html`<div class="cell-sub mono">${inst.rawVersion}</div>` : ''}
                </td>
                <td>
                  <div class="row" style="gap:4px">
                    ${inst.active ? badge('激活中', 'ok', 'check') : ''}
                    ${inst.selected ? badge('已选择', 'brand') : ''}
                    ${inst.managed ? badge('受管', 'info') : ''}
                    ${!inst.active && !inst.selected ? badge('未激活', 'muted') : ''}
                  </div>
                </td>
                <td>${sourceLabel(inst.source)}</td>
                <td>
                  <div class="cell-path">${inst.executable || inst.path || '—'}</div>
                  ${inst.path && inst.executable && inst.path !== inst.executable ? html`<div class="cell-sub cell-path">${inst.path}</div>` : ''}
                </td>
                <td class="col-actions">
                  <div class="row" style="justify-content:flex-end;gap:4px">${installationActions(inst)}</div>
                </td>
              </tr>`)}
          </tbody>
        </table>
      </div>`;
  }

  function renderTools() {
    const tools = detection?.tools || [];
    if (tools.length === 0) return '';
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('package', 17)}<span>相关工具</span><span class="count-pill">${tools.length}</span></div>
            <div class="card-sub">属于该生态的包管理器、编译器或构建工具</div>
          </div>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>名称</th><th>类型</th><th>版本</th><th>路径</th></tr></thead>
            <tbody>
              ${tools.map((tool) => html`
                <tr>
                  <td class="cell-main">${tool.name || tool.id}</td>
                  <td><span class="tag tag-muted">${tool.kind || '工具'}</span></td>
                  <td class="mono">${tool.version || '—'}</td>
                  <td><span class="cell-path">${tool.path || '—'}</span></td>
                </tr>`)}
            </tbody>
          </table>
        </div>
      </section>`;
  }

  function renderDetails() {
    const details = detection?.details || {};
    const entries = Object.entries(details);
    if (entries.length === 0) return '';
    return html`
      <div class="detail-grid">
        ${entries.map(([k, v]) => html`
          <div class="detail-item">
            <div class="detail-key">${k}</div>
            <div class="detail-val mono">${v}</div>
          </div>`)}
      </div>`;
  }

  function renderDetectionCard() {
    const meta = info();
    const caps = meta.capabilities || [];
    if (loadingDet || (!detection && !detError)) {
      return html`
        <section class="card">
          <div class="card-head">
            <div class="card-title">${icon('toolchains', 17)}<span>${meta.name || providerName(current)} 检测结果</span></div>
            <button class="btn btn-ghost btn-sm" type="button" data-action="rescan" disabled>${icon('refresh', 14)}<span>刷新检测</span></button>
          </div>
          ${loadingBlock(`正在检测 ${meta.name || providerName(current)}…`)}
        </section>`;
    }
    if (detError) {
      return html`
        <section class="card">
          <div class="card-head">
            <div class="card-title">${icon('toolchains', 17)}<span>${meta.name || providerName(current)} 检测结果</span></div>
            <button class="btn btn-ghost btn-sm" type="button" data-action="rescan">${icon('refresh', 14)}<span>重试</span></button>
          </div>
          <div class="card-body">${errorBanner(detError, '检测失败')}</div>
        </section>`;
    }
    const det = detection;
    const installs = det.installations || [];
    const activeInst = installs.find((i) => i.active) || installs.find((i) => i.selected);
    const hasActivation = caps.includes('activate') && (det.activeId || installs.some((i) => i.selected || i.active));
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">
              ${providerGlyph(current)}
              <span>${meta.name || providerName(current)}</span>
              ${det.found ? badge('已检测到', 'ok', 'check') : badge('未检测到', 'muted')}
              ${activeInst ? badge(`当前 ${activeInst.version || '已安装'}`, 'brand') : ''}
            </div>
            <div class="card-sub">
              ${meta.description || '工具链检测结果'}
              ${det.scannedAt ? ` · 扫描于 ${formatTime(det.scannedAt)}` : ''}
            </div>
            <div class="row" style="margin-top:8px;gap:6px">
              ${caps.map((c) => html`<span class="tag tag-muted">${capabilityLabel(c)}</span>`)}
            </div>
          </div>
          <div class="row">
            ${hasActivation ? html`<button class="btn btn-ghost btn-sm" type="button" data-action="deactivate">${icon('shield', 14)}<span>移除激活</span></button>` : ''}
            <button class="btn btn-ghost btn-sm" type="button" data-action="rescan">${icon('refresh', 14)}<span>刷新检测</span></button>
          </div>
        </div>
        ${det.error ? html`<div class="card-body" style="padding-bottom:0">${errorBanner(det.error, '检测提示')}</div>` : ''}
        ${(det.issues || []).length > 0 ? html`
          <div class="card-body" style="padding-bottom:0">
            <div class="banner banner-warning">
              <span class="banner-icon">${icon('alert', 18)}</span>
              <div class="banner-body">
                <div class="banner-title">检测提示</div>
                <ul class="banner-list">${det.issues.map((issue) => html`<li>${issue}</li>`)}</ul>
              </div>
            </div>
          </div>` : ''}
        ${renderInstallations()}
        ${renderDetails() ? html`<div class="card-body">${renderDetails()}</div>` : ''}
      </section>`;
  }

  const VERSION_LIST_LIMIT = 40;

  function versionRow(v) {
    return html`
      <label class="version-row ${selectedVersion === v.version ? 'selected' : ''}" data-version-row="${v.version}">
        <input type="radio" name="lambda-version" value="${v.version}" data-version-radio ${selectedVersion === v.version ? 'checked' : ''}>
        <span class="v-main">
          <span class="v-version">${v.version}</span>
          ${v.label ? html`<div class="v-label">${v.label}</div>` : ''}
          <div class="v-meta">
            ${v.latest ? badge('最新', 'brand') : ''}
            ${v.lts ? badge('LTS', 'ok') : ''}
            ${v.prerelease ? badge('预发布', 'warning') : ''}
            ${v.releaseDate ? html`<span class="muted" style="font-size:11.5px">发布于 ${v.releaseDate}</span>` : ''}
          </div>
        </span>
      </label>`;
  }

  function versionMetaText(filtered, total) {
    return versionQuery.trim()
      ? `匹配 ${filtered.length} / 共 ${total} 个版本`
      : `共 ${total} 个版本`;
  }

  function versionNoMatchHtml() {
    return html`
      <div class="empty-state version-empty">
        <div class="empty-icon">${icon('search', 26)}</div>
        <div class="empty-title">没有匹配的版本</div>
        <div class="empty-desc">没有找到与“${versionQuery.trim()}”匹配的版本。可尝试版本号、LTS、最新、预发布或发布日期。</div>
        <button class="btn btn-ghost btn-sm" type="button" data-action="clear-version-search">${icon('close', 14)}<span>清空搜索</span></button>
      </div>`;
  }

  function versionRowsHtml(filtered) {
    if (filtered.length === 0) return versionNoMatchHtml();
    const limit = showAllVersions ? filtered.length : VERSION_LIST_LIMIT;
    return html`${filtered.slice(0, limit).map((v) => versionRow(v))}`;
  }

  function versionMoreHtml(filtered) {
    if (filtered.length <= VERSION_LIST_LIMIT) return '';
    const filtering = Boolean(versionQuery.trim());
    const label = showAllVersions
      ? '收起版本列表'
      : `显示全部 ${filtered.length} 个${filtering ? '匹配' : ''}版本`;
    return html`
      <div class="version-more">
        <button class="btn btn-ghost btn-sm" type="button" data-action="toggle-versions">${label}</button>
      </div>`;
  }

  function versionListHtml(filtered) {
    return html`
      <div class="version-list version-list-scroll" data-version-list>${versionRowsHtml(filtered)}</div>
      <div data-version-more>${versionMoreHtml(filtered)}</div>`;
  }

  function updateVersionList() {
    if (!alive || !versions || versionsTarget !== current) return;
    const filtered = filterVersions(versions, versionQuery);
    const listEl = container.querySelector('[data-version-list]');
    if (listEl) listEl.innerHTML = toHtml(versionRowsHtml(filtered));
    const metaEl = container.querySelector('[data-version-meta]');
    if (metaEl) metaEl.textContent = versionMetaText(filtered, versions.length);
    const moreEl = container.querySelector('[data-version-more]');
    if (moreEl) moreEl.innerHTML = toHtml(versionMoreHtml(filtered));
    const clearBtn = container.querySelector('.version-search-clear');
    if (clearBtn) clearBtn.hidden = versionQuery.length === 0;
  }

  function renderInstallCard() {
    const meta = info();
    const caps = meta.capabilities || [];
    const canVersions = caps.includes('versions');
    const canInstall = caps.includes('install');
    if (!canVersions && !canInstall) {
      return html`
        <section class="card">
          <div class="card-head">
            <div class="card-title">${icon('download', 17)}<span>安装与升级</span></div>
          </div>
          <div class="card-body">
            ${infoBanner(`${meta.name || providerName(current)} 在 Lambda 中主要提供检测与诊断能力；安装或升级请参考“健康诊断”中的建议命令，由系统包管理器完成。`, 'info', 'info')}
          </div>
        </section>`;
    }

    let picker = '';
    if (canVersions) {
      if (versionsLoading) {
        picker = loadingBlock('正在获取可用版本…');
      } else if (versionsError) {
        picker = html`
          ${errorBanner(versionsError, '获取版本列表失败')}
          <div style="margin-top:10px"><button class="btn btn-ghost btn-sm" type="button" data-action="load-versions">${icon('refresh', 14)}<span>重试</span></button></div>`;
      } else if (versions && versionsTarget === current) {
        if (versions.length === 0) {
          picker = emptyState('没有可用的版本', '请稍后重试，或检查网络连接。', 'download');
        } else {
          const filtered = filterVersions(versions, versionQuery);
          picker = html`
            <div class="version-picker">
              <div class="version-search">
                <span class="version-search-icon">${icon('search', 15)}</span>
                <input class="input input-sm version-search-input" type="search" value="${versionQuery}" placeholder="搜索版本（如 21、lts、最新、2024-10）" data-version-search autocomplete="off" spellcheck="false" aria-label="搜索可用版本">
                <button class="icon-btn btn-sm version-search-clear" type="button" data-action="clear-version-search" title="清空搜索" aria-label="清空搜索" ${versionQuery ? '' : 'hidden'}>${icon('close', 14)}</button>
              </div>
              <div class="version-meta-line" data-version-meta>${versionMetaText(filtered, versions.length)}</div>
              ${versionListHtml(filtered)}
            </div>`;
        }
      } else {
        picker = html`
          <div class="row-between">
            <div class="muted" style="font-size:12.5px">从官方发布渠道获取 ${meta.name || providerName(current)} 的可用版本列表（需要网络连接）。</div>
            <button class="btn btn-soft" type="button" data-action="load-versions">${icon('download', 15)}<span>加载可用版本</span></button>
          </div>`;
      }
    }

    const canPickVersion = canVersions && versions && versions.length > 0 && versionsTarget === current;
    const installDisabled = canVersions && !canPickVersion;
    const installBtn = html`
      <button class="btn btn-primary" type="button" data-action="install" ${installDisabled ? 'disabled' : ''}>
        ${icon('download', 15)}<span>生成安装方案</span>
      </button>`;

    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('download', 17)}<span>安装新版本</span></div>
            <div class="card-sub">
              ${canVersions
                ? '下载并校验官方发行包，安装到 Lambda 受管目录（不会修改系统级目录）。'
                : 'Lambda 将为该系统工具链生成由系统包管理器执行的安装指导命令。'}
            </div>
          </div>
        </div>
        <div class="card-body stack" style="gap:14px">
          ${picker}
          <div class="row-between">
            <div class="row">
              ${canInstall ? html`
                <label class="checkbox">
                  <input type="checkbox" data-activate-after ${activateAfter ? 'checked' : ''} ${caps.includes('activate') ? '' : 'disabled'}>
                  <span>安装后立即激活（写入当前用户 PATH / 环境变量，可随时移除）</span>
                </label>` : ''}
            </div>
            <div class="row">
              ${installBtn}
            </div>
          </div>
          ${canVersions ? html`<div class="muted" style="font-size:12px">安装前会先生成方案供你预览步骤、下载大小与校验信息；只有确认后才会开始下载与写入。</div>` : ''}
        </div>
      </section>`;
  }

  function renderAll() {
    if (!alive) return;
    if (loadingProviders && providers.length === 0) {
      container.innerHTML = toHtml(html`${loadingBlock('正在加载工具链提供者…')}`);
      return;
    }
    if (providersError && providers.length === 0) {
      container.innerHTML = toHtml(html`
        ${errorBanner(providersError, '加载工具链提供者失败')}
        <div class="row" style="justify-content:center"><button class="btn btn-primary" type="button" data-action="reload-providers">重试</button></div>`);
      return;
    }

    container.innerHTML = toHtml(html`
      <div class="provider-tabs">
        ${providers.map((p) => {
          const det = detection && detection.provider === p.id ? detection : null;
          return html`
            <button class="provider-tab ${p.id === current ? 'active' : ''}" type="button" data-provider="${p.id}">
              <span>${p.name || providerName(p.id)}</span>
              ${det ? html`<span class="dot ${det.found ? 'dot-ok' : 'dot-muted'}"></span>` : ''}
            </button>`;
        })}
      </div>
      ${renderDetectionCard()}
      ${renderTools()}
      ${renderInstallCard()}`);
  }

  function showDetails(inst) {
    const details = Object.entries(inst.details || {});
    const notes = inst.notes || [];
    const act = inst.activation;
    const envEntries = act && act.env ? Object.entries(act.env) : [];
    openModal({
      title: `安装详情 — ${inst.version || inst.name || inst.id}`,
      size: 'lg',
      body: html`
        <div class="detail-grid">
          <div class="detail-item"><div class="detail-key">ID</div><div class="detail-val mono">${inst.id}</div></div>
          <div class="detail-item"><div class="detail-key">来源</div><div class="detail-val">${sourceLabel(inst.source)}</div></div>
          <div class="detail-item"><div class="detail-key">版本</div><div class="detail-val mono">${inst.version || '—'}</div></div>
          <div class="detail-item"><div class="detail-key">原始版本</div><div class="detail-val mono">${inst.rawVersion || '—'}</div></div>
          <div class="detail-item"><div class="detail-key">路径</div><div class="detail-val mono">${inst.path || '—'}</div></div>
          <div class="detail-item"><div class="detail-key">可执行文件</div><div class="detail-val mono">${inst.executable || '—'}</div></div>
        </div>
        ${details.length > 0 ? html`
          <section class="plan-section">
            <h3 class="plan-section-title">详细信息</h3>
            <div class="detail-grid">
              ${details.map(([k, v]) => html`<div class="detail-item"><div class="detail-key">${k}</div><div class="detail-val mono">${v}</div></div>`)}
            </div>
          </section>` : ''}
        ${act ? html`
          <section class="plan-section">
            <h3 class="plan-section-title">激活信息</h3>
            ${(act.pathDirs || []).length > 0 ? html`
              <div class="detail-item"><div class="detail-key">PATH 目录</div>${act.pathDirs.map((d) => html`<div class="detail-val mono">${d}</div>`)}</div>` : ''}
            ${envEntries.length > 0 ? html`
              <div class="detail-item"><div class="detail-key">环境变量</div>${envEntries.map(([k, v]) => html`<div class="detail-val mono">${k}=${v}</div>`)}</div>` : ''}
            ${(act.notes || []).length > 0 ? infoBanner(act.notes.join('；'), 'info', 'info') : ''}
          </section>` : ''}
        ${notes.length > 0 ? html`
          <section class="plan-section">
            <h3 class="plan-section-title">说明</h3>
            <ul class="banner-list" style="margin:0">${notes.map((n) => html`<li>${n}</li>`)}</ul>
          </section>` : ''}`,
      footer: html`<button class="btn btn-ghost" type="button" data-modal-close>关闭</button>`,
    });
  }

  // ---- Events --------------------------------------------------------------

  container.addEventListener('click', async (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;
    const providerBtn = target.closest('[data-provider]');
    if (providerBtn) {
      await switchProvider(providerBtn.getAttribute('data-provider') || '');
      return;
    }
    const actionBtn = target.closest('[data-action]');
    if (!actionBtn) return;
    const action = actionBtn.getAttribute('data-action');
    const id = actionBtn.getAttribute('data-id') || '';
    const inst = (detection?.installations || []).find((i) => i.id === id);

    switch (action) {
      case 'reload-providers':
        await loadProviders();
        break;
      case 'rescan':
        await loadDetection(current, true);
        break;
      case 'deactivate':
        await planAndShow(actionBtn, '正在生成方案…', () => api.planDeactivate(current));
        break;
      case 'activate':
        if (inst) await planAndShow(actionBtn, '正在生成方案…', () => api.planActivate(current, inst.id));
        break;
      case 'upgrade':
        if (inst) await planAndShow(actionBtn, '正在生成方案…', () => api.planUpgrade(current, inst.id));
        break;
      case 'uninstall':
        if (inst) await planAndShow(actionBtn, '正在生成方案…', () => api.planUninstall(current, inst.id));
        break;
      case 'details':
        if (inst) showDetails(inst);
        break;
      case 'load-versions':
        await loadVersions();
        break;
      case 'toggle-versions':
        showAllVersions = !showAllVersions;
        updateVersionList();
        break;
      case 'clear-version-search': {
        versionQuery = '';
        showAllVersions = false;
        const searchInput = container.querySelector('[data-version-search]');
        if (searchInput instanceof HTMLInputElement) {
          searchInput.value = '';
          searchInput.focus();
        }
        updateVersionList();
        const listEl = container.querySelector('[data-version-list]');
        if (listEl) listEl.scrollTop = 0;
        break;
      }
      case 'install': {
        const req = { provider: current, activate: activateAfter && hasCap('activate') };
        if (hasCap('versions')) {
          if (!selectedVersion) {
            toast('请先选择要安装的版本', 'warning');
            return;
          }
          req.version = selectedVersion;
        }
        await planAndShow(actionBtn, '正在生成方案…', () => api.planInstall(req));
        break;
      }
      default:
        break;
    }
  });

  container.addEventListener('input', (ev) => {
    const target = ev.target;
    if (!(target instanceof HTMLInputElement)) return;
    if (!target.matches('[data-version-search]')) return;
    versionQuery = target.value;
    showAllVersions = false;
    updateVersionList();
    const listEl = container.querySelector('[data-version-list]');
    if (listEl) listEl.scrollTop = 0;
  });

  container.addEventListener('change', (ev) => {
    const target = ev.target;
    if (!(target instanceof HTMLInputElement)) return;
    if (target.matches('[data-version-radio]')) {
      const value = target.value;
      selectedVersion = value;
      for (const row of container.querySelectorAll('[data-version-row]')) {
        row.classList.toggle('selected', row.getAttribute('data-version-row') === value);
      }
    } else if (target.matches('[data-activate-after]')) {
      activateAfter = target.checked;
    }
  });

  container.addEventListener('keydown', (ev) => {
    if (ev.key !== 'Enter' && ev.key !== ' ') return;
    const target = ev.target instanceof Element ? ev.target : null;
    const row = target?.closest('.version-row');
    if (row) {
      ev.preventDefault();
      row.click();
    }
  });

  offFinish = onTaskFinished((task) => {
    if (!alive || !task) return;
    if (task.provider && task.provider !== current) return;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    refreshTimer = window.setTimeout(() => {
      refreshTimer = 0;
      quietRefresh();
    }, 300);
  });

  if (ctx.param && providers.some((p) => p.id === ctx.param)) current = ctx.param;
  if (providers.length > 0 && current) {
    loadingProviders = false;
    await loadDetection(current, true);
  } else {
    await loadProviders();
  }

  return () => {
    alive = false;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    offFinish();
  };
}

