// Toolchains page: per-provider detection, installation management (upgrade,
// uninstall, activate), related tools and version-based installation. The
// provider selector is a searchable grouping sidebar so more providers can be
// added without crowding the page header.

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
  toolKindLabel,
} from '../format.js';
import {
  ecosystemLabel,
  filterProviders,
  groupProviders,
  providerEcosystem,
  relatedProviders,
} from '../providerfilter.js';
import { onTaskFinished } from '../taskstore.js';
import {
  isScanFresh,
  latestScanResult,
  markScanStale,
  rememberScan,
  updateScanDetection,
} from '../scanstore.js';
import { filterVersions } from '../versionfilter.js';
import { providerGlyph } from '../brandicons.js';
import { t } from '../i18n.js';

export async function render(container, ctx) {
  let providers = Array.isArray(ctx.state.providers) ? ctx.state.providers : [];
  let current = '';
  let detection = null;
  let loadingProviders = true;
  let loadingDet = false;
  let detError = '';
  let providersError = '';
  let providerQuery = '';
  let revealActive = true;

  // Cached detections power sidebar status dots and make provider switching
  // instant; each scan is still refreshed in the background on switch.
  const detectionCache = new Map();
  const detectionErrors = new Map();
  const scanSeq = new Map();
  let fullScanning = false;

  // Seed every provider's sidebar status from the last full scan (e.g. the
  // overview page's scan) so checkmarks appear without clicking each item.
  function seedDetectionCache(scan) {
    const list = Array.isArray(scan?.providers) ? scan.providers : [];
    for (const det of list) {
      if (!det || !det.provider) continue;
      detectionCache.set(det.provider, det);
      detectionErrors.delete(det.provider);
    }
  }
  seedDetectionCache(latestScanResult());

  // Installation version picker state.
  let versionsTarget = '';
  let versions = null;
  let versionsLoading = false;
  let versionsError = '';
  let versionsSeq = 0;
  let selectedVersion = '';
  let versionQuery = '';
  let showAllVersions = false;
  let activateAfter = false;
  let installRoot = '';

  let alive = true;
  let refreshTimer = 0;
  let offFinish = () => {};

  const info = () => providers.find((p) => p.id === current) || { id: current, name: providerName(current), description: '', capabilities: [] };
  const hasCap = (cap) => (info().capabilities || []).includes(cap);
  const setInstallRootInput = (value) => {
    installRoot = value;
    const input = container.querySelector('[data-install-root]');
    if (input instanceof HTMLInputElement) input.value = value;
    const clear = container.querySelector('[data-action="clear-install-root"]');
    if (clear) clear.hidden = !value.trim();
  };

  // ---- Search & sidebar state ---------------------------------------------

  function captureSidebarFocus() {
    const active = document.activeElement;
    if (active instanceof HTMLInputElement && active.getAttribute('data-provider-search') !== null) {
      const start = active.selectionStart ?? active.value.length;
      const end = active.selectionEnd ?? start;
      return { type: 'search', start, end };
    }
    if (active instanceof Element) {
      const item = active.closest('.provider-nav-item');
      if (item) return { type: 'nav', id: item.getAttribute('data-provider') || '' };
    }
    return null;
  }

  function restoreSidebarFocus(saved) {
    if (!saved) return;
    if (saved.type === 'search') {
      const input = container.querySelector('[data-provider-search]');
      if (!(input instanceof HTMLInputElement)) return;
      input.focus({ preventScroll: true });
      try { input.setSelectionRange(saved.start, saved.end); } catch { /* ignore */ }
      return;
    }
    if (saved.type === 'nav') {
      for (const item of container.querySelectorAll('.provider-nav-item')) {
        if (item.getAttribute('data-provider') === saved.id && item instanceof HTMLElement) {
          item.focus({ preventScroll: true });
          return;
        }
      }
    }
  }

  function syncSearchTail() {
    const input = container.querySelector('[data-provider-search]');
    const clear = container.querySelector('[data-clear-provider-search]');
    const kbd = container.querySelector('.provider-sidebar .search-kbd');
    const field = container.querySelector('.provider-sidebar .search-field');
    const hasValue = providerQuery.length > 0;
    if (input instanceof HTMLInputElement && input.value !== providerQuery) input.value = providerQuery;
    if (clear) clear.hidden = !hasValue;
    if (kbd) kbd.hidden = hasValue;
    if (field) field.classList.toggle('has-value', hasValue);
  }

  function updateProviderNav() {
    const nav = container.querySelector('[data-provider-nav]');
    if (nav) {
      nav.innerHTML = toHtml(providerNavHtml());
      if (providerQuery.trim().length > 0) nav.scrollTop = 0;
      else scrollActiveIntoView(nav);
    }
    syncSearchTail();
  }

  function clearProviderSearch() {
    providerQuery = '';
    const input = container.querySelector('[data-provider-search]');
    if (input instanceof HTMLInputElement) {
      input.value = '';
      input.focus({ preventScroll: true });
    }
    updateProviderNav();
  }

  function scrollActiveIntoView(nav) {
    if (!nav) return;
    const active = nav.querySelector('.provider-nav-item.active');
    if (!(active instanceof HTMLElement)) return;
    const top = active.offsetTop;
    const bottom = top + active.offsetHeight;
    if (top < nav.scrollTop + 4) nav.scrollTop = Math.max(0, top - 8);
    else if (bottom > nav.scrollTop + nav.clientHeight - 4) nav.scrollTop = bottom - nav.clientHeight + 8;
  }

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
    if (!current || !providers.some((p) => p.id === current)) {
      const wanted = ctx.param && providers.some((p) => p.id === ctx.param) ? ctx.param : '';
      current = wanted || providers[0]?.id || '';
    }
    if (current) await loadDetection(current, { spinner: true });
    else renderAll();
  }

  async function loadDetection(provider, { spinner = false, silent = false } = {}) {
    if (!provider) return;
    const cached = detectionCache.get(provider) || null;
    if (spinner) {
      loadingDet = true;
      detError = '';
      if (provider === current) detection = cached;
      renderAll();
    } else if (provider === current) {
      loadingDet = !cached;
      detection = cached;
      detError = cached ? '' : (detectionErrors.get(provider) || '');
      renderAll();
    }

    const seq = (scanSeq.get(provider) || 0) + 1;
    scanSeq.set(provider, seq);
    try {
      const det = await api.scanProvider(provider);
      if (!alive || scanSeq.get(provider) !== seq) return;
      detectionCache.set(provider, det);
      detectionErrors.delete(provider);
      updateScanDetection(det);
      if (provider === current) {
        detection = det;
        detError = '';
        loadingDet = false;
      }
    } catch (err) {
      if (!alive || scanSeq.get(provider) !== seq) return;
      const msg = errorText(err);
      detectionErrors.set(provider, msg);
      if (provider === current) {
        loadingDet = false;
        if (!cached) {
          detection = null;
          detError = msg;
        } else if (!silent) {
          toast(t('刷新检测失败：{message}', { message: msg }), 'error', 5000);
        }
      }
    } finally {
      if (alive && scanSeq.get(provider) === seq) renderAll();
    }
  }

  async function quietRefresh() {
    if (!alive || !current) return;
    await loadDetection(current, { spinner: false, silent: true });
  }

  // Run a single full scan to fill sidebar statuses for every provider. A
  // provider whose per-provider scan started after this one is not overwritten.
  async function refreshAllDetections() {
    if (fullScanning) return false;
    fullScanning = true;
    if (alive) renderAll();
    const seqAtStart = new Map(scanSeq);
    let ok = false;
    try {
      const res = await api.scan();
      if (!alive) return false;
      ok = true;
      rememberScan(res);
      for (const det of (res?.providers || [])) {
        if (!det || !det.provider) continue;
        if ((scanSeq.get(det.provider) || 0) !== (seqAtStart.get(det.provider) || 0)) continue;
        detectionCache.set(det.provider, det);
        detectionErrors.delete(det.provider);
        if (det.provider === current) {
          detection = det;
          detError = '';
          loadingDet = false;
        }
      }
    } catch {
      // Full-scan failures are non-fatal; per-provider detection still works.
    } finally {
      fullScanning = false;
      if (alive) renderAll();
    }
    return ok;
  }

  async function switchProvider(id) {
    if (!id || id === current) return;
    if (!providers.some((p) => p.id === id)) return;
    current = id;
    revealActive = true;
    const cached = detectionCache.get(id) || null;
    detection = cached;
    detError = cached ? '' : (detectionErrors.get(id) || '');
    loadingDet = !cached;
    versions = null;
    versionsTarget = '';
    versionsLoading = false;
    versionsError = '';
    versionsSeq += 1;
    selectedVersion = '';
    versionQuery = '';
    showAllVersions = false;
    installRoot = '';
    try { history.replaceState(null, '', `#/toolchains/${encodeURIComponent(id)}`); } catch { /* ignore */ }
    const view = container.closest('.view');
    if (view) view.scrollTop = 0;
    await loadDetection(id, { spinner: false, silent: true });
  }

  async function gotoProvider(id) {
    if (!id || id === current) return;
    if (!providers.some((p) => p.id === id)) {
      toast(t('未找到提供者 {name}', { name: providerName(id) }), 'warning');
      return;
    }
    if (providerQuery && !filterProviders(providers, providerQuery).some((p) => p.id === id)) {
      providerQuery = '';
    }
    await switchProvider(id);
  }

  async function loadVersions() {
    if (versionsLoading || !current) return;
    const provider = current;
    const seq = ++versionsSeq;
    versionsLoading = true;
    versionsError = '';
    versionQuery = '';
    showAllVersions = false;
    renderAll();
    try {
      const list = await api.versions(provider);
      if (!alive || provider !== current || seq !== versionsSeq) return;
      versionsError = '';
      versions = Array.isArray(list) ? list : [];
      versionsTarget = provider;
      if (versions.length === 0) {
        selectedVersion = '';
        versionsError = t('没有可用的版本列表');
      } else {
        const preferred = versions.find((v) => v.latest) || versions.find((v) => v.lts) || versions[0];
        selectedVersion = preferred.version;
      }
    } catch (err) {
      if (!alive || provider !== current || seq !== versionsSeq) return;
      versions = null;
      versionsTarget = '';
      selectedVersion = '';
      versionQuery = '';
      versionsError = errorText(err);
    } finally {
      if (alive && provider === current && seq === versionsSeq) {
        versionsLoading = false;
        renderAll();
      }
    }
  }

  // ---- Plan actions --------------------------------------------------------

  async function planAndShow(button, busyLabel, fn) {
    await runAction(button, busyLabel, async () => {
      const plan = await fn();
      showPlan(plan);
    }, { errorPrefix: t('生成方案失败') });
  }

  function installationActions(inst) {
    const caps = info().capabilities || [];
    const buttons = [];
    if (inst.details && Object.keys(inst.details).length > 0 || (inst.notes && inst.notes.length > 0) || inst.activation) {
      buttons.push(html`<button class="btn btn-ghost btn-xs" type="button" data-action="details" data-id="${inst.id}">${t('详情')}</button>`);
    }
    if (caps.includes('activate') && !inst.active && !inst.selected) {
      buttons.push(html`<button class="btn btn-soft btn-xs" type="button" data-action="activate" data-id="${inst.id}">${icon('check', 12)}<span>${t('激活')}</span></button>`);
    }
    if (caps.includes('upgrade')) {
      buttons.push(html`<button class="btn btn-ghost btn-xs" type="button" data-action="upgrade" data-id="${inst.id}">${icon('upload', 12)}<span>${t('升级')}</span></button>`);
    }
    if (caps.includes('uninstall') && inst.managed) {
      buttons.push(html`<button class="btn btn-danger-ghost btn-xs" type="button" data-action="uninstall" data-id="${inst.id}">${icon('trash', 12)}<span>${t('卸载')}</span></button>`);
    }
    return buttons;
  }

  function renderInstallations() {
    const installs = detection?.installations || [];
    if (installs.length === 0) {
      return html`<div class="card-body">${emptyState(t('未检测到 {name} 安装', { name: info().name }), t('可以从下方选择版本安装，或检查 PATH 配置。'), 'toolchains')}</div>`;
    }
    return html`
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr><th>${t('版本')}</th><th>${t('状态')}</th><th>${t('来源')}</th><th>${t('路径')}</th><th class="col-actions">${t('操作')}</th></tr>
          </thead>
          <tbody>
            ${installs.map((inst) => html`
              <tr class="${inst.active ? 'row-selected' : ''}">
                <td>
                  <div class="cell-main">${inst.version || inst.name || t('未知版本')}</div>
                  ${inst.name && inst.version && inst.name !== inst.version ? html`<div class="cell-sub">${inst.name}</div>` : ''}
                  ${inst.rawVersion && inst.rawVersion !== inst.version ? html`<div class="cell-sub mono">${inst.rawVersion}</div>` : ''}
                </td>
                <td>
                  <div class="row" style="gap:4px">
                    ${inst.active ? badge(t('激活中'), 'ok', 'check') : ''}
                    ${inst.selected ? badge(t('已选择'), 'brand') : ''}
                    ${inst.managed ? badge(t('受管'), 'info') : ''}
                    ${!inst.active && !inst.selected ? badge(t('未激活'), 'muted') : ''}
                  </div>
                </td>
                <td class="nowrap">${sourceLabel(inst.source)}</td>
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

  function toolAction(tool) {
    const targetId = String(tool.installProvider || '');
    if (!targetId || targetId === current) return '';
    if (!providers.some((p) => p.id === targetId)) return '';
    const targetName = providerName(targetId);
    return html`<button class="btn btn-ghost btn-xs" type="button" data-action="goto-provider" data-provider-id="${targetId}" title="${t('切换到 {name} 管理或安装', { name: targetName })}">${icon('arrowRight', 12)}<span>${t('管理 {name}', { name: targetName })}</span></button>`;
  }

  function renderTools() {
    const tools = detection?.tools || [];
    if (tools.length === 0) return '';
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('package', 17)}<span>${t('相关工具')}</span><span class="count-pill">${tools.length}</span></div>
            <div class="card-sub">${t('该生态的包管理器、编译器或构建工具。')}${tools.some((tool) => tool.installProvider) ? t('部分工具可直接在 Lambda 中管理。') : ''}</div>
          </div>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>${t('名称')}</th><th>${t('类型')}</th><th>${t('版本')}</th><th>${t('路径')}</th><th class="col-actions">${t('操作')}</th></tr></thead>
            <tbody>
              ${tools.map((tool) => {
                const action = toolAction(tool);
                return html`
                  <tr>
                    <td>
                      <div class="row" style="gap:6px">
                        <span class="cell-main">${tool.name || tool.id}</span>
                        ${tool.managed ? badge(t('受管'), 'info') : ''}
                      </div>
                    </td>
                    <td><span class="tag tag-muted">${toolKindLabel(tool.kind)}</span></td>
                    <td class="mono">${tool.version || '—'}</td>
                    <td><span class="cell-path">${tool.path || '—'}</span></td>
                    <td class="col-actions">${action || html`<span class="muted">—</span>`}</td>
                  </tr>`;
              })}
            </tbody>
          </table>
        </div>
      </section>`;
  }

  function renderRelatedProviders() {
    const related = relatedProviders(providers, current);
    if (related.length === 0) return '';
    const meta = providers.find((p) => p.id === current) || info();
    const eco = ecosystemLabel(providerEcosystem(meta));
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('plus', 17)}<span>${t('同生态相关工具')}</span><span class="count-pill">${related.length}</span></div>
            <div class="card-sub">${eco ? t('与 {name} 配合使用的 {eco} 生态工具，可直接切换管理或安装。', { name: meta.name || providerName(current), eco }) : t('与 {name} 配合使用的生态工具，可直接切换管理或安装。', { name: meta.name || providerName(current) })}</div>
          </div>
        </div>
        <div class="card-body">
          <div class="related-providers">
            ${related.map((p) => {
              const cached = detectionCache.get(p.id);
              const status = cached ? (cached.found ? badge(t('已检测到'), 'ok', 'check') : badge(t('未检测到'), 'muted')) : '';
              return html`
                <button class="related-provider" type="button" data-action="goto-provider" data-provider-id="${p.id}">
                  ${providerGlyph(p.id)}
                  <span class="grow">
                    <span class="related-provider-name"><span>${p.name || providerName(p.id)}</span>${status}</span>
                    <span class="related-provider-desc">${p.description || t('点击切换并管理该工具')}</span>
                  </span>
                  <span class="related-provider-go">${icon('arrowRight', 15)}</span>
                </button>`;
            })}
          </div>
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

  function refreshButtonHtml() {
    if (loadingDet) {
      return html`<button class="btn btn-ghost btn-sm" type="button" data-action="rescan" disabled><span class="spinner spinner-sm" aria-hidden="true"></span><span>${t('刷新中…')}</span></button>`;
    }
    return html`<button class="btn btn-ghost btn-sm" type="button" data-action="rescan">${icon('refresh', 14)}<span>${t('刷新检测')}</span></button>`;
  }

  function renderDetectionCard() {
    const meta = info();
    const caps = meta.capabilities || [];
    if (!detection && (loadingDet || !detError)) {
      return html`
        <section class="card">
          <div class="card-head">
            <div class="card-title">${icon('toolchains', 17)}<span>${t('{name} 检测结果', { name: meta.name || providerName(current) })}</span></div>
            <button class="btn btn-ghost btn-sm" type="button" data-action="rescan" disabled>${icon('refresh', 14)}<span>${t('刷新检测')}</span></button>
          </div>
          ${loadingBlock(t('正在检测 {name}…', { name: meta.name || providerName(current) }))}
        </section>`;
    }
    if (!detection && detError) {
      return html`
        <section class="card">
          <div class="card-head">
            <div class="card-title">${icon('toolchains', 17)}<span>${t('{name} 检测结果', { name: meta.name || providerName(current) })}</span></div>
            <button class="btn btn-ghost btn-sm" type="button" data-action="rescan">${icon('refresh', 14)}<span>${t('重试')}</span></button>
          </div>
          <div class="card-body">${errorBanner(detError, t('检测失败'))}</div>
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
              ${det.found ? badge(t('已检测到'), 'ok', 'check') : badge(t('未检测到'), 'muted')}
              ${activeInst ? badge(t('当前 {version}', { version: activeInst.version || t('已安装') }), 'brand') : ''}
            </div>
            <div class="card-sub">
              ${meta.description || t('工具链检测结果')}
              ${det.scannedAt ? ` · ${t('扫描于 {time}', { time: formatTime(det.scannedAt) })}` : ''}
            </div>
            <div class="row" style="margin-top:8px;gap:6px">
              ${caps.map((c) => html`<span class="tag tag-muted">${capabilityLabel(c)}</span>`)}
            </div>
          </div>
          <div class="row">
            ${hasActivation ? html`<button class="btn btn-ghost btn-sm" type="button" data-action="deactivate">${icon('shield', 14)}<span>${t('移除激活')}</span></button>` : ''}
            ${refreshButtonHtml()}
          </div>
        </div>
        ${det.error ? html`<div class="card-body" style="padding-bottom:0">${errorBanner(det.error, t('检测提示'))}</div>` : ''}
        ${(det.issues || []).length > 0 ? html`
          <div class="card-body" style="padding-bottom:0">
            <div class="banner banner-warning">
              <span class="banner-icon">${icon('alert', 18)}</span>
              <div class="banner-body">
                <div class="banner-title">${t('检测提示')}</div>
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
            ${v.latest ? badge(t('最新'), 'brand') : ''}
            ${v.lts ? badge('LTS', 'ok') : ''}
            ${v.prerelease ? badge(t('预发布'), 'warning') : ''}
            ${v.releaseDate ? html`<span class="muted" style="font-size:11.5px">${t('发布于 {date}', { date: v.releaseDate })}</span>` : ''}
          </div>
        </span>
      </label>`;
  }

  function versionMetaText(filtered, total) {
    return versionQuery.trim()
      ? t('匹配 {filtered} / 共 {total} 个版本', { filtered: filtered.length, total })
      : t('共 {total} 个版本', { total });
  }

  function versionNoMatchHtml() {
    return html`
      <div class="empty-state version-empty">
        <div class="empty-icon">${icon('search', 26)}</div>
        <div class="empty-title">${t('没有匹配的版本')}</div>
        <div class="empty-desc">${t('没有找到与“{query}”匹配的版本。可尝试版本号、LTS、最新、预发布或发布日期。', { query: versionQuery.trim() })}</div>
        <button class="btn btn-ghost btn-sm" type="button" data-action="clear-version-search">${icon('close', 14)}<span>${t('清空搜索')}</span></button>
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
      ? t('收起版本列表')
      : (filtering ? t('显示全部 {n} 个匹配版本', { n: filtered.length }) : t('显示全部 {n} 个版本', { n: filtered.length }));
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
    const platform = String(ctx.state.info?.os || '').toLowerCase();
    const supportsCustomRoot = canInstall && current !== 'cpp' && !(current === 'git' && platform !== 'windows');
    const defaultInstallRoot = () => {
      const managed = String(ctx.state.info?.paths?.managedDir || '').trim();
      if (!managed) return '';
      const trimmed = managed.replace(/[\\/]+$/, '');
      const sep = managed.includes('\\') ? '\\' : '/';
      return `${trimmed}${sep}${current}`;
    };
    if (!canVersions && !canInstall) {
      return html`
        <section class="card">
          <div class="card-head">
            <div class="card-title">${icon('download', 17)}<span>${t('安装与升级')}</span></div>
          </div>
          <div class="card-body">
            ${infoBanner(t('{name} 在 Lambda 中提供检测与诊断，安装或升级请使用系统包管理器。', { name: meta.name || providerName(current) }), 'info', 'info')}
          </div>
        </section>`;
    }

    let picker = '';
    if (canVersions) {
      if (versionsLoading) {
        picker = loadingBlock(t('正在获取可用版本…'));
      } else if (versionsError) {
        picker = html`
          ${errorBanner(versionsError, t('获取版本列表失败'))}
          <div style="margin-top:10px"><button class="btn btn-ghost btn-sm" type="button" data-action="load-versions">${icon('refresh', 14)}<span>${t('重试')}</span></button></div>`;
      } else if (versions && versionsTarget === current) {
        if (versions.length === 0) {
          picker = emptyState(t('没有可用的版本'), t('请稍后重试，或检查网络连接。'), 'download');
        } else {
          const filtered = filterVersions(versions, versionQuery);
          picker = html`
            <div class="version-picker">
              <div class="version-search">
                <span class="version-search-icon">${icon('search', 15)}</span>
                <input class="input input-sm version-search-input" type="search" value="${versionQuery}" placeholder="${t('搜索版本（如 21、lts、最新、2024-10）')}" data-version-search autocomplete="off" spellcheck="false" aria-label="${t('搜索可用版本')}">
                <button class="icon-btn btn-sm version-search-clear" type="button" data-action="clear-version-search" title="${t('清空搜索')}" aria-label="${t('清空搜索')}" ${versionQuery ? '' : 'hidden'}>${icon('close', 14)}</button>
              </div>
              <div class="version-meta-line" data-version-meta>${versionMetaText(filtered, versions.length)}</div>
              ${versionListHtml(filtered)}
            </div>`;
        }
      } else {
        picker = html`
          <div class="row-between">
            <div class="muted" style="font-size:12.5px">${t('从官方发布渠道获取 {name} 的可用版本。', { name: meta.name || providerName(current) })}</div>
            <button class="btn btn-soft" type="button" data-action="load-versions">${icon('download', 15)}<span>${t('加载可用版本')}</span></button>
          </div>`;
      }
    }

    const canPickVersion = canVersions && versions && versions.length > 0 && versionsTarget === current;
    const installDisabled = canVersions && !canPickVersion;
    const installBtn = html`
      <button class="btn btn-primary" type="button" data-action="install" ${installDisabled ? 'disabled' : ''}>
        ${icon('download', 15)}<span>${t('生成安装方案')}</span>
      </button>`;

    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('download', 17)}<span>${t('安装新版本')}</span></div>
            <div class="card-sub">
              ${canVersions
                ? t('下载并校验官方发行包，安装到指定或 Lambda 受管目录。')
                : t('Lambda 将为该系统工具链生成由系统包管理器执行的安装指导命令。')}
            </div>
          </div>
        </div>
        <div class="card-body stack" style="gap:14px">
          ${picker}
          ${supportsCustomRoot ? html`
            <div class="stack" style="gap:8px">
              <label class="field-label" for="install-root-input">${t('安装位置')}</label>
              <div class="input-group">
                <input id="install-root-input" class="input" data-install-root type="text" value="${installRoot}" placeholder="${t('留空使用默认目录：{path}', { path: defaultInstallRoot() })}" autocomplete="off" spellcheck="false">
                <button class="btn btn-ghost" type="button" data-action="browse-install-root">${icon('folder', 15)}<span>${t('选择目录…')}</span></button>
                <button class="btn btn-ghost" type="button" data-action="clear-install-root" title="${t('重置')}" aria-label="${t('重置')}" ${installRoot ? '' : 'hidden'}>${icon('close', 15)}<span>${t('重置')}</span></button>
              </div>
              <div class="field-desc">${t('可选：指定安装根目录，版本会安装在该目录下的子目录中；留空则安装到 Lambda 托管目录。')}</div>
            </div>` : ''}
          <div class="row-between">
            <div class="row">
              ${canInstall ? html`
                <label class="checkbox">
                  <input type="checkbox" data-activate-after ${activateAfter ? 'checked' : ''} ${caps.includes('activate') ? '' : 'disabled'}>
                  <span>${t('安装后立即激活')}</span>
                </label>` : ''}
            </div>
            <div class="row">
              ${installBtn}
            </div>
          </div>
          ${canVersions ? html`<div class="muted" style="font-size:12px">${t('安装前可预览步骤与下载信息。')}</div>` : ''}
        </div>
      </section>`;
  }

  // ---- Sidebar rendering ---------------------------------------------------

  function providerNavItem(p) {
    const active = p.id === current;
    const cached = detectionCache.get(p.id);
    const failed = !cached && detectionErrors.has(p.id);
    let status = '';
    if (cached) {
      status = cached.found
        ? html`<span class="nav-status nav-status-ok" title="${t('已检测到安装')}">${icon('check', 12)}<span class="sr-only">${t('已检测到安装')}</span></span>`
        : html`<span class="nav-status nav-status-idle" title="${t('未检测到安装')}"><span class="dot dot-ring" aria-hidden="true"></span><span class="sr-only">${t('未检测到安装')}</span></span>`;
    } else if (failed) {
      status = html`<span class="nav-status nav-status-danger" title="${t('检测失败')}">${icon('alert', 12)}<span class="sr-only">${t('检测失败')}</span></span>`;
    } else if (fullScanning || (active && (loadingDet || loadingProviders))) {
      status = html`<span class="spinner spinner-xs" aria-hidden="true"></span>`;
    }
    const desc = String(p.description || '').trim();
    const fallback = p.ecosystem ? t('{eco} 生态', { eco: ecosystemLabel(p.ecosystem) }) : '';
    return html`
      <button class="provider-nav-item ${active ? 'active' : ''}" type="button" data-provider="${p.id}" aria-current="${active ? 'true' : 'false'}" title="${desc || fallback || providerName(p.id)}">
        ${providerGlyph(p.id)}
        <span class="provider-nav-text">
          <span class="provider-nav-name">${p.name || providerName(p.id)}</span>
          <span class="provider-nav-desc">${desc || fallback || t('工具链提供者')}</span>
        </span>
        <span class="provider-nav-status">${status}</span>
      </button>`;
  }

  function providerNavHtml() {
    const groups = groupProviders(providers, providerQuery);
    if (groups.length === 0) {
      return html`
        <div class="provider-nav-empty">
          <div class="empty-icon">${icon('search', 22)}</div>
          <div class="empty-title">${t('没有匹配的工具')}</div>
          <div class="empty-desc">${t('没有找到与“{query}”匹配的提供者，试试名称、生态（如 java、cpp、git）或“构建”。', { query: providerQuery.trim() })}</div>
          <button class="btn btn-ghost btn-sm" type="button" data-action="clear-provider-search">${icon('close', 14)}<span>${t('清空搜索')}</span></button>
        </div>`;
    }
    return html`${groups.map((group) => html`
      <div class="provider-group">
        <div class="provider-group-label"><span>${group.label}</span><span class="provider-group-count">${group.providers.length}</span></div>
        ${group.providers.map((p) => providerNavItem(p))}
      </div>`)}`;
  }

  function renderSidebar() {
    const hasValue = providerQuery.length > 0;
    return html`
      <aside class="card provider-sidebar" aria-label="${t('工具链与构建工具')}">
        <div class="provider-sidebar-head">
          <div class="card-title">${icon('toolchains', 17)}<span>${t('工具链与工具')}</span><span class="count-pill">${providers.length}</span></div>
          <div class="search-field ${hasValue ? 'has-value' : ''}">
            <span class="search-icon">${icon('search', 15)}</span>
            <input class="input input-sm search-input" type="search" value="${providerQuery}" placeholder="${t('搜索工具链或工具…')}" data-provider-search data-page-search autocomplete="off" spellcheck="false" aria-label="${t('搜索工具链与构建工具')}">
            <kbd class="search-kbd" ${hasValue ? 'hidden' : ''}>Ctrl K</kbd>
            <button class="icon-btn btn-sm search-clear" type="button" data-action="clear-provider-search" data-clear-provider-search title="${t('清空搜索')}" aria-label="${t('清空搜索')}" ${hasValue ? '' : 'hidden'}>${icon('close', 14)}</button>
          </div>
        </div>
        <div class="provider-nav" data-provider-nav>${providerNavHtml()}</div>
      </aside>`;
  }

  function renderAll() {
    if (!alive) return;
    if (loadingProviders && providers.length === 0) {
      container.innerHTML = toHtml(html`${loadingBlock(t('正在加载工具链提供者…'))}`);
      return;
    }
    if (providersError && providers.length === 0) {
      container.innerHTML = toHtml(html`
        ${errorBanner(providersError, t('加载工具链提供者失败'))}
        <div class="row" style="justify-content:center"><button class="btn btn-primary" type="button" data-action="reload-providers">${t('重试')}</button></div>`);
      return;
    }

    const savedFocus = captureSidebarFocus();
    const oldNav = container.querySelector('[data-provider-nav]');
    const savedNavScroll = oldNav ? oldNav.scrollTop : 0;

    container.innerHTML = toHtml(html`
      <div class="toolchains-split">
        ${renderSidebar()}
        <div class="stack toolchains-main">
          ${renderDetectionCard()}
          ${renderRelatedProviders()}
          ${renderTools()}
          ${renderInstallCard()}
        </div>
      </div>`);

    const newNav = container.querySelector('[data-provider-nav]');
    if (newNav) {
      if (revealActive) {
        revealActive = false;
        scrollActiveIntoView(newNav);
      } else {
        newNav.scrollTop = savedNavScroll;
      }
    } else {
      revealActive = false;
    }
    restoreSidebarFocus(savedFocus);
    if (container.querySelector('[data-provider-search]')) ctx.searchReady?.();
  }

  function showDetails(inst) {
    const details = Object.entries(inst.details || {});
    const notes = inst.notes || [];
    const act = inst.activation;
    const envEntries = act && act.env ? Object.entries(act.env) : [];
    openModal({
      title: t('安装详情 — {name}', { name: inst.version || inst.name || inst.id }),
      size: 'lg',
      body: html`
        <div class="detail-grid">
          <div class="detail-item"><div class="detail-key">ID</div><div class="detail-val mono">${inst.id}</div></div>
          <div class="detail-item"><div class="detail-key">${t('来源')}</div><div class="detail-val">${sourceLabel(inst.source)}</div></div>
          <div class="detail-item"><div class="detail-key">${t('版本')}</div><div class="detail-val mono">${inst.version || '—'}</div></div>
          <div class="detail-item"><div class="detail-key">${t('原始版本')}</div><div class="detail-val mono">${inst.rawVersion || '—'}</div></div>
          <div class="detail-item"><div class="detail-key">${t('路径')}</div><div class="detail-val mono">${inst.path || '—'}</div></div>
          <div class="detail-item"><div class="detail-key">${t('可执行文件')}</div><div class="detail-val mono">${inst.executable || '—'}</div></div>
        </div>
        ${details.length > 0 ? html`
          <section class="plan-section">
            <h3 class="plan-section-title">${t('详细信息')}</h3>
            <div class="detail-grid">
              ${details.map(([k, v]) => html`<div class="detail-item"><div class="detail-key">${k}</div><div class="detail-val mono">${v}</div></div>`)}
            </div>
          </section>` : ''}
        ${act ? html`
          <section class="plan-section">
            <h3 class="plan-section-title">${t('激活信息')}</h3>
            ${(act.pathDirs || []).length > 0 ? html`
              <div class="detail-item"><div class="detail-key">${t('PATH 目录')}</div>${act.pathDirs.map((d) => html`<div class="detail-val mono">${d}</div>`)}</div>` : ''}
            ${envEntries.length > 0 ? html`
              <div class="detail-item"><div class="detail-key">${t('环境变量')}</div>${envEntries.map(([k, v]) => html`<div class="detail-val mono">${k}=${v}</div>`)}</div>` : ''}
            ${(act.notes || []).length > 0 ? infoBanner(act.notes.join('；'), 'info', 'info') : ''}
          </section>` : ''}
        ${notes.length > 0 ? html`
          <section class="plan-section">
            <h3 class="plan-section-title">${t('说明')}</h3>
            <ul class="banner-list" style="margin:0">${notes.map((n) => html`<li>${n}</li>`)}</ul>
          </section>` : ''}`,
      footer: html`<button class="btn btn-ghost" type="button" data-modal-close>${t('关闭')}</button>`,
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
        detection = null;
        detError = '';
        detectionCache.clear();
        detectionErrors.clear();
        scanSeq.clear();
        markScanStale();
        await loadProviders();
        refreshAllDetections();
        break;
      case 'clear-provider-search':
        clearProviderSearch();
        break;
      case 'goto-provider':
        await gotoProvider(actionBtn.getAttribute('data-provider-id') || '');
        break;
      case 'rescan':
        await loadDetection(current, { spinner: true });
        break;
      case 'deactivate':
        await planAndShow(actionBtn, t('正在生成方案…'), () => api.planDeactivate(current));
        break;
      case 'activate':
        if (inst) await planAndShow(actionBtn, t('正在生成方案…'), () => api.planActivate(current, inst.id));
        break;
      case 'upgrade':
        if (inst) await planAndShow(actionBtn, t('正在生成方案…'), () => api.planUpgrade(current, inst.id));
        break;
      case 'uninstall':
        if (inst) await planAndShow(actionBtn, t('正在生成方案…'), () => api.planUninstall(current, inst.id));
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
      case 'browse-install-root':
        await runAction(actionBtn, t('选择中…'), async () => {
          const dir = await api.pickDirectory(t('选择安装目录'));
          if (!dir) return;
          setInstallRootInput(dir);
          const input = container.querySelector('[data-install-root]');
          if (input instanceof HTMLInputElement) input.focus();
        }, { errorPrefix: t('选择目录失败') });
        break;
      case 'clear-install-root':
        setInstallRootInput('');
        container.querySelector('[data-install-root]')?.focus();
        break;
      case 'install': {
        const req = { provider: current, activate: activateAfter && hasCap('activate') };
        const rootInput = container.querySelector('[data-install-root]');
        const installRootValue = (rootInput instanceof HTMLInputElement ? rootInput.value : installRoot).trim();
        if (installRootValue) req.installRoot = installRootValue;
        if (hasCap('versions')) {
          if (!selectedVersion) {
            toast(t('请先选择要安装的版本'), 'warning');
            return;
          }
          req.version = selectedVersion;
        }
        await planAndShow(actionBtn, t('正在生成方案…'), () => api.planInstall(req));
        break;
      }
      default:
        break;
    }
  });

  container.addEventListener('input', (ev) => {
    const target = ev.target;
    if (!(target instanceof HTMLInputElement)) return;
    if (target.matches('[data-provider-search]')) {
      providerQuery = target.value;
      updateProviderNav();
      return;
    }
    if (target.matches('[data-install-root]')) {
      installRoot = target.value;
      const clear = container.querySelector('[data-action="clear-install-root"]');
      if (clear) clear.hidden = !installRoot.trim();
      return;
    }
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
    if (ev.isComposing || ev.key === 'Process' || ev.keyCode === 229) return;
    const target = ev.target instanceof Element ? ev.target : null;

    if (target && target.matches('[data-provider-search]')) {
      if (ev.key === 'Escape' && providerQuery) {
        ev.preventDefault();
        clearProviderSearch();
        return;
      }
      if (ev.key === 'ArrowDown') {
        const first = container.querySelector('.provider-nav-item');
        if (first instanceof HTMLElement) {
          ev.preventDefault();
          first.focus();
        }
        return;
      }
    }

    const navItem = target?.closest('.provider-nav-item');
    if (navItem && (ev.key === 'ArrowDown' || ev.key === 'ArrowUp')) {
      ev.preventDefault();
      const items = Array.from(container.querySelectorAll('.provider-nav-item'));
      const index = items.indexOf(navItem);
      const next = items[index + (ev.key === 'ArrowDown' ? 1 : -1)];
      if (next instanceof HTMLElement) next.focus();
      return;
    }

    if (ev.key !== 'Enter' && ev.key !== ' ') return;
    const row = target?.closest('.version-row');
    if (row) {
      ev.preventDefault();
      row.click();
    }
  });

  offFinish = onTaskFinished((task) => {
    if (!alive || !task) return;
    if (task.provider && task.provider !== current) {
      loadDetection(task.provider, { silent: true });
      return;
    }
    if (refreshTimer) window.clearTimeout(refreshTimer);
    refreshTimer = window.setTimeout(() => {
      refreshTimer = 0;
      quietRefresh();
    }, 300);
  });

  if (ctx.param && providers.some((p) => p.id === ctx.param)) current = ctx.param;
  if (providers.length > 0) {
    loadingProviders = false;
    if (!current) current = providers[0].id;
    const seededCurrent = detectionCache.has(current);
    if (seededCurrent && isScanFresh()) {
      await loadDetection(current, { spinner: false, silent: true });
    } else if (seededCurrent) {
      // Show cached statuses immediately, then refresh all in the background.
      detection = detectionCache.get(current) || null;
      detError = '';
      refreshAllDetections();
    } else {
      // No cached scan yet: one full scan fills the current view and all
      // sidebar statuses at once instead of scanning lazily per click.
      loadingDet = true;
      detError = '';
      renderAll();
      const ok = await refreshAllDetections();
      if (!ok && !detectionCache.has(current)) {
        await loadDetection(current, { spinner: true });
      }
    }
  } else {
    await loadProviders();
  }

  return () => {
    alive = false;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    offFinish();
  };
}
