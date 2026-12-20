// Mirrors & configuration page: dynamic forms generated from ConfigField
// descriptors, presets, connectivity tests, snapshots/restore and
// export/import migration bundles.

import { html, toHtml } from '../html.js';
import { icon } from '../icons.js';
import { api, errorText } from '../api.js';
import {
  badge,
  copyWithToast,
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
  formatBytes,
  formatTime,
  providerName,
} from '../format.js';
import { filterConfigTargets, groupConfigTargets } from '../providerfilter.js';
import { providerGlyph } from '../brandicons.js';
import { onTaskFinished } from '../taskstore.js';
import { t } from '../i18n.js';

export async function render(container, ctx) {
  let targets = [];
  let loadingList = true;
  let listError = '';
  let targetQuery = '';

  let selectedId = '';
  let configState = null;
  let snapshots = [];
  let snapshotsError = '';
  let loadingState = false;
  let stateError = '';

  let formValues = {};
  let initialValues = {};
  let testResult = null;
  let testError = '';
  let testing = false;

  let alive = true;
  let refreshTimer = 0;
  let offFinish = () => {};
  let loadSeq = 0;
  let loadingTarget = false;
  let listBuilt = false;
  let listBuiltTargets = null;
  let listBuiltQuery = '';

  const currentTargetInfo = () => {
    if (configState?.target) return configState.target;
    return targets.find((item) => item.id === selectedId) || null;
  };
  const fields = () => currentTargetInfo()?.fields || [];
  const fieldByKey = (key) => fields().find((f) => f.key === key);
  function dirtyKeys() {
    return fields().filter((f) => String(formValues[f.key] ?? '') !== String(initialValues[f.key] ?? '')).map((f) => f.key);
  }

  // ---- Data loading --------------------------------------------------------

  async function fetchTargetState(id) {
    const [stateRes, snapsRes] = await Promise.allSettled([api.configState(id), api.configSnapshots(id)]);
    const result = {
      configState: null,
      stateError: '',
      snapshots: [],
      snapshotsError: '',
    };
    if (stateRes.status === 'fulfilled') result.configState = stateRes.value;
    else result.stateError = errorText(stateRes.reason);
    if (snapsRes.status === 'fulfilled') result.snapshots = Array.isArray(snapsRes.value) ? snapsRes.value : [];
    else result.snapshotsError = errorText(snapsRes.reason);
    return result;
  }

  function applyLoaded(result) {
    loadingState = false;
    if (result.stateError) {
      configState = null;
      formValues = {};
      initialValues = {};
      stateError = result.stateError;
    } else {
      configState = result.configState;
      stateError = '';
      applyStateToForm(configState);
    }
    snapshots = result.snapshots;
    snapshotsError = result.snapshotsError;
    renderMain();
  }

  async function loadList() {
    loadingList = true;
    listError = '';
    ++loadSeq;
    loadingTarget = false;
    renderAll();
    try {
      const list = await api.configList();
      if (!alive) return;
      targets = Array.isArray(list) ? list : [];
      if (!selectedId || !targets.some((item) => item.id === selectedId)) {
        selectedId = ctx.param && targets.some((item) => item.id === ctx.param) ? ctx.param : (targets[0]?.id || '');
      }
    } catch (err) {
      if (!alive) return;
      listError = errorText(err);
      targets = [];
    } finally {
      loadingList = false;
    }
    if (selectedId) await loadCurrent({ showLoading: true });
    else renderAll();
  }

  async function loadCurrent({ showLoading = false } = {}) {
    if (!selectedId) return;
    const id = selectedId;
    const seq = ++loadSeq;
    loadingTarget = true;
    testResult = null;
    testError = '';
    if (showLoading) {
      loadingState = true;
      stateError = '';
      snapshotsError = '';
      renderAll();
    }
    try {
      const result = await fetchTargetState(id);
      if (!alive || seq !== loadSeq || id !== selectedId) return;
      applyLoaded(result);
    } finally {
      if (seq === loadSeq) loadingTarget = false;
    }
  }

  function applyStateToForm(state) {
    const next = {};
    for (const f of state?.target?.fields || []) {
      next[f.key] = String(state?.values?.[f.key] ?? '');
    }
    formValues = next;
    initialValues = { ...next };
  }

  async function quietReload() {
    if (!alive || !selectedId || loadingState || loadingTarget) return;
    const id = selectedId;
    const seq = ++loadSeq;
    loadingTarget = true;
    try {
      const [stateRes, snapsRes] = await Promise.all([api.configState(id), api.configSnapshots(id)]);
      if (!alive || seq !== loadSeq || id !== selectedId || loadingState) return;
      configState = stateRes;
      stateError = '';
      snapshots = Array.isArray(snapsRes) ? snapsRes : [];
      snapshotsError = '';
      applyStateToForm(stateRes);
      renderMain();
    } catch {
      // Quiet refresh failures keep the current view.
    } finally {
      if (seq === loadSeq) loadingTarget = false;
    }
  }

  async function selectTarget(id) {
    if (!id || id === selectedId) return;
    selectedId = id;
    testResult = null;
    testError = '';
    testing = false;
    try { history.replaceState(null, '', `#/config/${encodeURIComponent(id)}`); } catch { /* ignore */ }
    syncTargetActive();
    const seq = ++loadSeq;
    loadingTarget = true;
    try {
      const result = await fetchTargetState(id);
      if (!alive || seq !== loadSeq || id !== selectedId) return;
      applyLoaded(result);
    } finally {
      if (seq === loadSeq) loadingTarget = false;
    }
  }

  // ---- Modals --------------------------------------------------------------

  function openExportModal() {
    const modal = openModal({
      title: t('导出配置'),
      size: 'lg',
      body: html`
        <div class="row-between">
          <label class="checkbox"><input type="checkbox" data-export-secrets><span>${t('包含敏感字段（令牌、密码等）')}</span></label>
          <span class="muted" style="font-size:12px">${t('敏感值默认留空。')}</span>
        </div>
        <div data-export-error></div>
        <textarea class="textarea" data-export-text readonly style="min-height:260px" placeholder="${t('正在生成导出内容…')}"></textarea>`,
      footer: html`
        <button class="btn btn-ghost" type="button" data-modal-close>${t('关闭')}</button>
        <button class="btn btn-ghost" type="button" data-export-copy>${icon('copy', 15)}<span>${t('复制 JSON')}</span></button>
        <button class="btn btn-primary" type="button" data-export-save>${icon('save', 15)}<span>${t('保存到文件…')}</span></button>`,
    });
    const secretsBox = modal.bodyEl.querySelector('[data-export-secrets]');
    const errorEl = modal.bodyEl.querySelector('[data-export-error]');
    const textEl = modal.bodyEl.querySelector('[data-export-text]');
    const copyBtn = modal.footEl.querySelector('[data-export-copy]');
    const saveBtn = modal.footEl.querySelector('[data-export-save]');
    let includeSecrets = false;
    let seq = 0;

    async function loadExport() {
      const mySeq = ++seq;
      errorEl.innerHTML = '';
      textEl.value = '';
      textEl.placeholder = t('正在生成导出内容…');
      try {
        const text = await api.configExportText(includeSecrets);
        if (mySeq !== seq) return;
        textEl.value = text;
        textEl.placeholder = '';
      } catch (err) {
        if (mySeq !== seq) return;
        errorEl.innerHTML = toHtml(errorBanner(errorText(err), t('导出失败')));
      }
    }

    secretsBox.addEventListener('change', () => {
      includeSecrets = secretsBox.checked;
      loadExport();
    });
    copyBtn.addEventListener('click', async () => {
      if (!textEl.value) {
        toast(t('暂无可复制的导出内容'), 'warning');
        return;
      }
      await copyWithToast(textEl.value, t('已复制导出内容'));
    });
    saveBtn.addEventListener('click', async () => {
      if (!textEl.value) {
        toast(t('暂无可保存的导出内容'), 'warning');
        return;
      }
      const content = textEl.value;
      await runAction(saveBtn, t('保存中…'), async () => {
        const path = await api.saveTextFile(includeSecrets ? 'lambda-config-export-secrets.json' : 'lambda-config-export.json', content);
        if (path) toast(t('已保存到 {path}', { path }), 'success', 3600);
        else toast(t('已取消保存'), 'info', 2200);
      }, { errorPrefix: t('保存文件失败') });
    });

    loadExport();
  }

  function openImportModal() {
    const modal = openModal({
      title: t('导入配置'),
      size: 'lg',
      body: html`
        ${infoBanner(t('粘贴或读取之前导出的配置 JSON，导入前可先预览方案。'), 'info', 'upload')}
        <div class="row-between">
          <span class="muted" style="font-size:12.5px">${t('支持读取导出的 lambda-config-export.json 文本文件')}</span>
          <button class="btn btn-ghost btn-sm" type="button" data-import-file>${icon('folder', 14)}<span>${t('从文件读取…')}</span></button>
        </div>
        <textarea class="textarea" data-import-text spellcheck="false" style="min-height:220px" placeholder='{"schemaVersion": 1, "targets": [...]}'></textarea>
        <div data-import-error></div>`,
      footer: html`
        <button class="btn btn-ghost" type="button" data-modal-close>${t('取消')}</button>
        <button class="btn btn-primary" type="button" data-import-plan>${icon('play', 15)}<span>${t('生成导入方案')}</span></button>`,
    });
    const textEl = modal.bodyEl.querySelector('[data-import-text]');
    const errorEl = modal.bodyEl.querySelector('[data-import-error]');
    const fileBtn = modal.bodyEl.querySelector('[data-import-file]');
    const planBtn = modal.footEl.querySelector('[data-import-plan]');

    fileBtn.addEventListener('click', async () => {
      await runAction(fileBtn, t('读取中…'), async () => {
        const content = await api.pickTextFile(t('选择配置导出文件'));
        if (content) {
          textEl.value = content;
          errorEl.innerHTML = '';
          toast(t('已读取文件内容'), 'success', 2000);
        } else {
          toast(t('已取消选择'), 'info', 1800);
        }
      }, { errorPrefix: t('读取文件失败') });
    });

    planBtn.addEventListener('click', async () => {
      const text = textEl.value || '';
      if (!text.trim()) {
        errorEl.innerHTML = toHtml(html`${errorBanner(t('请先粘贴配置 JSON 或从文件读取。'), t('缺少导入内容'))}`);
        textEl.focus();
        return;
      }
      errorEl.innerHTML = '';
      let plan = null;
      await runAction(planBtn, t('生成方案中…'), async () => {
        plan = await api.planConfigImportText(text);
      }, { errorPrefix: t('生成导入方案失败') });
      if (plan) {
        modal.close('planned');
        showPlan(plan);
      }
    });
  }

  // ---- Rendering -----------------------------------------------------------

  function captureSidebarFocus() {
    const active = document.activeElement;
    if (active instanceof HTMLInputElement && active.getAttribute('data-config-search') !== null) {
      const start = active.selectionStart ?? active.value.length;
      const end = active.selectionEnd ?? start;
      return { type: 'search', start, end };
    }
    if (active instanceof Element) {
      const item = active.closest('.target-item');
      if (item) return { type: 'target', id: item.getAttribute('data-target') || '' };
    }
    return null;
  }

  function restoreSidebarFocus(saved) {
    if (!saved) return;
    if (saved.type === 'search') {
      const input = container.querySelector('[data-config-search]');
      if (!(input instanceof HTMLInputElement)) return;
      input.focus({ preventScroll: true });
      try { input.setSelectionRange(saved.start, saved.end); } catch { /* ignore */ }
      return;
    }
    if (saved.type === 'target') {
      for (const item of container.querySelectorAll('.target-item')) {
        if (item.getAttribute('data-target') === saved.id && item instanceof HTMLElement) {
          item.focus({ preventScroll: true });
          return;
        }
      }
    }
  }

  function scrollTargetIntoView(list) {
    if (!list) return;
    const active = list.querySelector('.target-item.active');
    if (!(active instanceof HTMLElement)) return;
    const listRect = list.getBoundingClientRect();
    const itemRect = active.getBoundingClientRect();
    if (itemRect.top < listRect.top + 4) {
      list.scrollTop += itemRect.top - listRect.top - 8;
    } else if (itemRect.bottom > listRect.bottom - 4) {
      list.scrollTop += itemRect.bottom - listRect.bottom + 8;
    }
  }

  function targetListHtml() {
    const groups = groupConfigTargets(targets, targetQuery);
    if (groups.length === 0) {
      return html`
        <div class="target-list-empty">
          <div class="empty-icon">${icon('search', 22)}</div>
          <div class="empty-title">${t('没有匹配的配置目标')}</div>
          <div class="empty-desc">${t('没有找到与“{query}”匹配的配置，试试工具名或配置项（如 registry、mirror）。', { query: targetQuery.trim() })}</div>
          <button class="btn btn-ghost btn-sm" type="button" data-action="clear-config-search">${icon('close', 14)}<span>${t('清空搜索')}</span></button>
        </div>`;
    }
    return html`${groups.map((group) => html`
      <div class="target-group">
        <div class="target-group-label"><span>${group.label}</span><span class="target-group-count">${group.targets.length}</span></div>
        ${group.targets.map((item) => {
          const pname = providerName(item.provider) || (item.provider ? String(item.provider) : '');
          const meta = pname ? `${pname} · ${item.id}` : String(item.id || '');
          const active = item.id === selectedId;
          const glyph = group.id
            ? providerGlyph(group.id)
            : html`<span class="provider-glyph" aria-hidden="true">${icon('config', 15)}</span>`;
          return html`
            <button class="target-item ${active ? 'active' : ''}" type="button" data-target="${item.id}" aria-current="${active ? 'true' : 'false'}" title="${item.name ? t(item.name) : item.id}">
              ${glyph}
              <span class="target-item-text">
                <span class="target-item-name">${item.name ? t(item.name) : item.id}</span>
                <span class="target-item-sub">${meta}</span>
                ${item.path ? html`<span class="target-item-path" title="${item.path}">${item.path}</span>` : ''}
              </span>
              <span class="target-item-status" aria-hidden="true">${active ? icon('check', 13) : ''}</span>
            </button>`;
        })}
      </div>`)}`;
  }

  function syncSidebarChrome() {
    const input = container.querySelector('[data-config-search]');
    if (input instanceof HTMLInputElement && input.value !== targetQuery) input.value = targetQuery;
    const filtering = targetQuery.trim().length > 0;
    const matched = filtering ? filterConfigTargets(targets, targetQuery).length : targets.length;
    const count = container.querySelector('[data-target-count]');
    if (count) count.textContent = filtering ? `${matched}/${targets.length}` : String(targets.length);
    const clear = container.querySelector('[data-clear-config-search]');
    if (clear) clear.hidden = targetQuery.length === 0;
    const kbd = container.querySelector('.config-sidebar .search-kbd');
    if (kbd) kbd.hidden = targetQuery.length !== 0;
    const field = container.querySelector('.config-sidebar .search-field');
    if (field) field.classList.toggle('has-value', targetQuery.length !== 0);
  }

  function syncTargetActive() {
    const list = container.querySelector('[data-target-list]');
    if (!list) return;
    for (const item of list.querySelectorAll('.target-item')) {
      const active = item.getAttribute('data-target') === selectedId;
      item.classList.toggle('active', active);
      item.setAttribute('aria-current', active ? 'true' : 'false');
      const status = item.querySelector('.target-item-status');
      if (status) status.innerHTML = active ? toHtml(html`${icon('check', 13)}`) : '';
    }
  }

  function updateTargetListUi({ reveal = false, force = false } = {}) {
    const list = container.querySelector('[data-target-list]');
    const initialBuild = !listBuilt;
    const needsRebuild = force || !listBuilt || listBuiltTargets !== targets || listBuiltQuery !== targetQuery;
    if (list && needsRebuild) {
      const savedScroll = list.scrollTop;
      const savedFocus = captureSidebarFocus();
      list.innerHTML = toHtml(targetListHtml());
      listBuilt = true;
      listBuiltTargets = targets;
      listBuiltQuery = targetQuery;
      if (targetQuery.trim().length > 0) list.scrollTop = 0;
      else if (initialBuild || reveal) scrollTargetIntoView(list);
      else list.scrollTop = savedScroll;
      restoreSidebarFocus(savedFocus);
    } else if (list) {
      syncTargetActive();
    }
    syncSidebarChrome();
  }

  function clearConfigSearch() {
    targetQuery = '';
    const input = container.querySelector('[data-config-search]');
    if (input instanceof HTMLInputElement) {
      input.value = '';
      input.focus({ preventScroll: true });
    }
    updateTargetListUi({ reveal: true });
  }

  function fieldControl(field) {
    const key = field.key;
    const value = String(formValues[key] ?? '');
    const dirty = value !== String(initialValues[key] ?? '');
    const origin = configState?.origins?.[key] ? t(configState.origins[key]) : '';
    const placeholder = field.placeholder ? t(field.placeholder) : (field.sensitive ? t('未设置（留空保持不变）') : t('未设置'));
    let control;
    if (field.type === 'bool') {
      const known = ['', 'true', 'false'].includes(value);
      control = html`
        <select class="select" data-field="${key}">
          <option value="" ${value === '' ? 'selected' : ''}>${t('未设置')}</option>
          <option value="true" ${value === 'true' ? 'selected' : ''}>${t('启用（true）')}</option>
          <option value="false" ${value === 'false' ? 'selected' : ''}>${t('禁用（false）')}</option>
          ${!known ? html`<option value="${value}" selected>${value}</option>` : ''}
        </select>`;
    } else if (field.sensitive) {
      control = html`
        <div class="input-with-btn">
          <input class="input" type="password" data-field="${key}" value="${value}" placeholder="${placeholder}" autocomplete="off" spellcheck="false">
          <button class="icon-btn" type="button" data-toggle-secret="${key}" title="${t('显示 / 隐藏')}" aria-label="${t('显示或隐藏敏感字段')}">${icon('eye', 15)}</button>
        </div>`;
    } else {
      control = html`<input class="input" type="text" data-field="${key}" value="${value}" placeholder="${placeholder}" autocomplete="off" spellcheck="false">`;
    }
    return html`
      <div class="field" data-field-wrap="${key}">
        <div class="field-label">
          <span>${field.label ? t(field.label) : key}</span>
          ${field.required ? html`<span class="req" title="${t('必填')}">*</span>` : ''}
          ${field.sensitive ? html`<span class="tag tag-muted">${t('敏感')}</span>` : ''}
          ${origin ? html`<span class="tag tag-muted" title="${t('当前值来源')}">${origin}</span>` : ''}
          <span class="tag tag-warning" data-dirty-for="${key}" ${dirty ? '' : 'hidden'}>${t('已修改')}</span>
        </div>
        ${control}
        ${field.description ? html`<div class="field-desc">${t(field.description)}</div>` : ''}
        <div class="field-desc mono" style="font-size:11px;opacity:.75">${key}</div>
      </div>`;
  }

  function testResultHtml() {
    if (testError) return errorBanner(testError, t('连通性测试失败'));
    if (!testResult) return '';
    const ok = !!testResult.reachable;
    return html`
      <div class="connectivity-result">
        ${badge(ok ? t('连接正常') : t('无法连接'), ok ? 'ok' : 'danger', ok ? 'check' : 'alert')}
        ${testResult.endpoint ? html`<span class="mono break">${testResult.endpoint}</span>` : ''}
        ${testResult.statusCode ? html`<span class="tag tag-muted">HTTP ${testResult.statusCode}</span>` : ''}
        ${testResult.latencyMs > 0 ? html`<span class="tag tag-muted">${testResult.latencyMs} ms</span>` : ''}
        ${testResult.message ? html`<span class="text-2 muted">${t(testResult.message)}</span>` : ''}
        <span class="muted" style="font-size:11.5px;margin-left:auto">${formatTime(testResult.testedAt, true)}</span>
      </div>`;
  }

  function renderPresetsCard() {
    const target = currentTargetInfo();
    const presets = target?.presets || [];
    if (presets.length === 0) return '';
    const active = configState?.activePreset || '';
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('config', 17)}<span>${t('镜像预设')}</span><span class="count-pill">${presets.length}</span></div>
            <div class="card-sub">${t('点击预设可预览更改，应用前自动备份。')}</div>
          </div>
        </div>
        <div class="card-body">
          <div class="preset-grid">
            ${presets.map((p) => html`
              <button class="preset-card ${active === p.id ? 'active' : ''}" type="button" data-preset="${p.id}">
                <span class="preset-card-name">
                  <span>${p.name ? t(p.name) : p.id}</span>
                  ${p.recommended ? badge(t('推荐'), 'ok') : ''}
                  ${active === p.id ? badge(t('当前生效'), 'brand') : ''}
                </span>
                ${p.description ? html`<span class="preset-card-desc">${t(p.description)}</span>` : ''}
                <span class="preset-card-desc mono" style="font-size:11px">${Object.entries(p.values || {}).map(([k, v]) => `${k}=${v}`).join(' · ')}</span>
              </button>`)}
          </div>
        </div>
      </section>`;
  }

  function renderTargetState() {
    if (loadingState) {
      return html`
        <section class="card"><div class="card-body">${loadingBlock(t('正在读取配置状态…'))}</div></section>`;
    }
    if (stateError) {
      return html`
        <section class="card">
          <div class="card-body">${errorBanner(stateError, t('读取配置失败'))}</div>
          <div class="card-foot"><span></span><button class="btn btn-ghost btn-sm" type="button" data-action="reload-current">${icon('refresh', 14)}<span>${t('重试')}</span></button></div>
        </section>`;
    }
    if (!configState) {
      return html`<section class="card"><div class="card-body">${emptyState(t('请选择一个配置目标'), t('从左侧列表选择要管理的工具链配置。'), 'config')}</div></section>`;
    }
    const state = configState;
    const target = state.target;
    const rawPresetName = (target.presets || []).find((p) => p.id === state.activePreset)?.name || state.activePreset;
    const presetName = rawPresetName ? t(rawPresetName) : '';
    const dirty = dirtyKeys();
    const dirtyCount = dirty.length;
    const fieldList = target.fields || [];

    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">
              <span>${target.name ? t(target.name) : target.id}</span>
              ${state.exists ? badge(t('配置文件已存在'), 'ok') : badge(t('尚未创建'), 'muted')}
              ${state.activePreset ? badge(t('当前预设：{name}', { name: presetName }), 'brand') : ''}
            </div>
            <div class="card-sub">${target.description ? t(target.description) : ''}</div>
            ${target.path ? html`
              <div class="row" style="margin-top:8px">
                <code class="path-code">${target.path}</code>
                <button class="icon-btn btn-sm" type="button" data-copy-text="${target.path}" title="${t('复制路径')}" aria-label="${t('复制路径')}">${icon('copy', 14)}</button>
              </div>` : ''}
          </div>
          <button class="btn btn-ghost btn-sm" type="button" data-action="reload-current">${icon('refresh', 14)}<span>${t('刷新')}</span></button>
        </div>
        ${(state.warnings || []).length > 0 || (target.notes || []).length > 0 ? html`
          <div class="card-body stack" style="gap:10px;padding-top:0">
            ${(state.warnings || []).length > 0 ? html`
              <div class="banner banner-warning">
                <span class="banner-icon">${icon('alert', 18)}</span>
                <div class="banner-body">
                  <div class="banner-title">${t('注意事项')}</div>
                  <ul class="banner-list">${state.warnings.map((w) => html`<li>${t(w)}</li>`)}</ul>
                </div>
              </div>` : ''}
            ${(target.notes || []).length > 0 ? html`
              <ul class="banner-list" style="margin:0;padding-left:18px;font-size:12.5px;color:var(--muted)">${target.notes.map((n) => html`<li>${t(n)}</li>`)}</ul>` : ''}
          </div>` : ''}
      </section>

      ${renderPresetsCard()}

      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('config', 17)}<span>${t('自定义参数')}</span></div>
            <div class="card-sub">${t('未列出的字段与注释会原样保留。')}</div>
          </div>
          <span class="tag tag-warning" data-dirty-count ${dirtyCount > 0 ? '' : 'hidden'}>${t('{n} 项已修改', { n: dirtyCount })}</span>
        </div>
        <div class="card-body stack" style="gap:14px">
          ${fieldList.length > 0 ? html`
            <div class="form-grid">${fieldList.map((f) => fieldControl(f))}</div>` : emptyState(t('该配置目标没有可编辑的字段'), t('可通过预设或导入功能应用配置。'), 'config')}

          <div class="row-between">
            <div class="row">
              <button class="btn btn-ghost btn-sm" type="button" data-action="test-config" ${testing ? 'disabled' : ''}>
                ${testing
                  ? html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>${t('测试中…')}</span>`
                  : html`${icon('doctor', 15)}<span>${t('测试连通性')}</span>`}
              </button>
              <span class="muted" style="font-size:12px">${t('使用当前表单的值测试连通性')}</span>
            </div>
            <div class="row">
              <button class="btn btn-ghost" type="button" data-action="reset-form" ${dirtyCount === 0 ? 'disabled' : ''}>${t('重置修改')}</button>
              <button class="btn btn-primary" type="button" data-action="apply-custom" ${dirtyCount === 0 || testing ? 'disabled' : ''}>
                ${icon('play', 15)}<span>${t('生成修改方案')}</span>
              </button>
            </div>
          </div>
          ${testResultHtml()}
        </div>
      </section>

      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('clock', 17)}<span>${t('配置快照')}</span><span class="count-pill">${snapshots.length}</span></div>
            <div class="card-sub">${t('每次修改前自动备份，可随时恢复。')}</div>
          </div>
        </div>
        <div class="card-body">
          ${snapshotsError ? errorBanner(snapshotsError, t('读取快照失败')) : ''}
          ${!snapshotsError && snapshots.length === 0
            ? emptyState(t('暂无快照'), t('首次修改该配置时会自动创建备份。'), 'clock')
            : snapshots.map((s) => html`
              <div class="snapshot-row">
                <div class="snapshot-main">
                  <div class="row" style="gap:6px">
                    <span class="snapshot-time">${formatTime(s.createdAt, true)}</span>
                    ${s.missing ? badge(t('当时文件不存在'), 'muted') : badge(formatBytes(s.sizeBytes), 'muted')}
                  </div>
                  <div class="snapshot-sub">${s.reason ? t(s.reason) : t('修改前自动备份')} · <span class="mono">${s.id}</span></div>
                </div>
                <button class="btn btn-ghost btn-sm" type="button" data-action="restore-snapshot" data-id="${s.id}">${icon('refresh', 13)}<span>${t('恢复')}</span></button>
              </div>`)}
        </div>
      </section>`;
  }

  function renderActionsRow() {
    return html`
      <div class="row-between">
        <div class="muted" style="font-size:12.5px">${t('修改前自动备份，可随时恢复；导出默认隐藏敏感字段。')}</div>
        <div class="row">
          <button class="btn btn-ghost" type="button" data-action="export-config">${icon('upload', 15)}<span>${t('导出配置')}</span></button>
          <button class="btn btn-ghost" type="button" data-action="import-config">${icon('download', 15)}<span>${t('导入配置')}</span></button>
        </div>
      </div>`;
  }

  function renderSidebar() {
    const hasValue = targetQuery.length > 0;
    const filtering = targetQuery.trim().length > 0;
    const matched = filtering ? filterConfigTargets(targets, targetQuery).length : targets.length;
    return html`
      <aside class="card config-sidebar" aria-label="${t('配置目标')}">
        <div class="config-sidebar-head">
          <div class="card-title">${icon('config', 17)}<span>${t('配置目标')}</span><span class="count-pill" data-target-count>${filtering ? `${matched}/${targets.length}` : targets.length}</span></div>
          <div class="search-field ${hasValue ? 'has-value' : ''}">
            <span class="search-icon">${icon('search', 15)}</span>
            <input class="input input-sm search-input" type="search" value="${targetQuery}" placeholder="${t('搜索配置目标…')}" data-config-search data-page-search autocomplete="off" spellcheck="false" aria-label="${t('搜索配置目标')}">
            <kbd class="search-kbd" ${hasValue ? 'hidden' : ''}>Ctrl K</kbd>
            <button class="icon-btn btn-sm search-clear" type="button" data-action="clear-config-search" data-clear-config-search title="${t('清空搜索')}" aria-label="${t('清空搜索')}" ${hasValue ? '' : 'hidden'}>${icon('close', 14)}</button>
          </div>
        </div>
        <div class="target-list" data-target-list></div>
      </aside>`;
  }

  function renderMain() {
    const main = container.querySelector('[data-config-main]');
    if (!main) return;
    main.innerHTML = toHtml(renderTargetState());
  }

  function renderAll() {
    if (!alive) return;
    if (loadingList) {
      listBuilt = false;
      listBuiltTargets = null;
      listBuiltQuery = '';
      container.innerHTML = toHtml(html`${loadingBlock(t('正在加载配置目标…'))}`);
      return;
    }
    if (listError) {
      listBuilt = false;
      listBuiltTargets = null;
      listBuiltQuery = '';
      container.innerHTML = toHtml(html`
        ${errorBanner(listError, t('加载配置目标失败'))}
        <div class="row" style="justify-content:center"><button class="btn btn-primary" type="button" data-action="reload-list">${t('重试')}</button></div>`);
      return;
    }

    if (targets.length === 0) {
      listBuilt = false;
      listBuiltTargets = null;
      listBuiltQuery = '';
      container.innerHTML = toHtml(html`
        ${renderActionsRow()}
        <section class="card"><div class="card-body">${emptyState(t('没有可管理的配置目标'), t('检测到 npm、pnpm、Gradle、Cargo、Go 等工具后，会自动列出可用配置。'), 'config')}</div></section>`);
      return;
    }

    if (!container.querySelector('[data-config-main]')) {
      listBuilt = false;
      listBuiltTargets = null;
      listBuiltQuery = '';
      container.innerHTML = toHtml(html`
        ${renderActionsRow()}
        <div class="split">
          ${renderSidebar()}
          <div class="stack" data-config-main></div>
        </div>`);
    }
    updateTargetListUi();
    renderMain();
    if (container.querySelector('[data-config-search]')) ctx.searchReady?.();
  }

  function refreshDirtyUi() {
    const dirty = new Set(dirtyKeys());
    for (const f of fields()) {
      const tag = container.querySelector(`[data-dirty-for="${cssEscape(f.key)}"]`);
      if (tag) tag.hidden = !dirty.has(f.key);
    }
    const count = dirty.size;
    const counter = container.querySelector('[data-dirty-count]');
    if (counter) {
      counter.hidden = count === 0;
      counter.textContent = t('{n} 项已修改', { n: count });
    }
    const applyBtn = container.querySelector('[data-action="apply-custom"]');
    if (applyBtn) applyBtn.disabled = count === 0 || testing;
    const resetBtn = container.querySelector('[data-action="reset-form"]');
    if (resetBtn) resetBtn.disabled = count === 0;
  }

  function cssEscape(value) {
    if (window.CSS && typeof window.CSS.escape === 'function') return window.CSS.escape(value);
    return String(value).replace(/["\\]/g, '\\$&');
  }

  // ---- Events --------------------------------------------------------------

  container.addEventListener('click', async (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;

    const targetBtn = target.closest('[data-target]');
    if (targetBtn) {
      await selectTarget(targetBtn.getAttribute('data-target') || '');
      return;
    }

    const copyBtn = target.closest('[data-copy-text]');
    if (copyBtn) {
      await copyWithToast(copyBtn.getAttribute('data-copy-text') || '', t('已复制路径'));
      return;
    }

    const toggleSecret = target.closest('[data-toggle-secret]');
    if (toggleSecret) {
      const key = toggleSecret.getAttribute('data-toggle-secret') || '';
      const input = container.querySelector(`[data-field="${cssEscape(key)}"]`);
      if (input) {
        const show = input.type === 'password';
        input.type = show ? 'text' : 'password';
        toggleSecret.innerHTML = toHtml(html`${icon(show ? 'eyeOff' : 'eye', 15)}`);
        toggleSecret.title = show ? t('隐藏') : t('显示');
      }
      return;
    }

    const presetBtn = target.closest('[data-preset]');
    if (presetBtn) {
      const presetId = presetBtn.getAttribute('data-preset') || '';
      await runAction(presetBtn, '', async () => {
        const plan = await api.planConfigSet({ targetId: selectedId, presetId });
        showPlan(plan);
      }, { errorPrefix: t('生成方案失败') });
      return;
    }

    const actionBtn = target.closest('[data-action]');
    if (!actionBtn) return;
    const action = actionBtn.getAttribute('data-action');

    switch (action) {
      case 'reload-list':
        await loadList();
        break;
      case 'clear-config-search':
        clearConfigSearch();
        break;
      case 'reload-current':
        await loadCurrent();
        break;
      case 'export-config':
        openExportModal();
        break;
      case 'import-config':
        openImportModal();
        break;
      case 'reset-form':
        formValues = { ...initialValues };
        testResult = null;
        testError = '';
        renderAll();
        break;
      case 'test-config': {
        const targetId = selectedId;
        testing = true;
        testError = '';
        renderAll();
        try {
          const values = {};
          for (const f of fields()) values[f.key] = String(formValues[f.key] ?? '');
          const res = await api.configTest({ targetId, values });
          if (!alive || selectedId !== targetId) return;
          testResult = res;
        } catch (err) {
          if (!alive || selectedId !== targetId) return;
          testResult = null;
          testError = errorText(err);
        } finally {
          if (alive && selectedId === targetId) {
            testing = false;
            renderAll();
          }
        }
        break;
      }
      case 'apply-custom': {
        const values = {};
        for (const f of fields()) values[f.key] = String(formValues[f.key] ?? '');
        const targetId = selectedId;
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planConfigSet({ targetId, values });
          showPlan(plan);
        }, { errorPrefix: t('生成方案失败') });
        break;
      }
      case 'restore-snapshot': {
        const snapId = actionBtn.getAttribute('data-id') || '';
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planRestoreSnapshot(snapId);
          showPlan(plan);
        }, { errorPrefix: t('生成恢复方案失败') });
        break;
      }
      default:
        break;
    }
  });

  container.addEventListener('input', (ev) => {
    const target = ev.target;
    if (!(target instanceof HTMLInputElement || target instanceof HTMLSelectElement)) return;
    if (target instanceof HTMLInputElement && target.matches('[data-config-search]')) {
      targetQuery = target.value;
      updateTargetListUi({ reveal: targetQuery.trim().length === 0 });
      return;
    }
    const key = target.getAttribute('data-field');
    if (!key) return;
    formValues[key] = target.value;
    refreshDirtyUi();
  });

  container.addEventListener('keydown', (ev) => {
    if (ev.isComposing || ev.key === 'Process' || ev.keyCode === 229) return;
    const target = ev.target instanceof Element ? ev.target : null;
    if (target && target.matches('[data-config-search]')) {
      if (ev.key === 'Escape' && targetQuery) {
        ev.preventDefault();
        clearConfigSearch();
        return;
      }
      if (ev.key === 'ArrowDown') {
        const first = container.querySelector('.target-item');
        if (first instanceof HTMLElement) {
          ev.preventDefault();
          first.focus();
        }
        return;
      }
    }
    const item = target?.closest('.target-item');
    if (item && (ev.key === 'ArrowDown' || ev.key === 'ArrowUp')) {
      ev.preventDefault();
      const items = Array.from(container.querySelectorAll('.target-item'));
      const index = items.indexOf(item);
      const next = items[index + (ev.key === 'ArrowDown' ? 1 : -1)];
      if (next instanceof HTMLElement) next.focus();
    }
  });

  container.addEventListener('change', (ev) => {
    const target = ev.target;
    if (!(target instanceof HTMLInputElement || target instanceof HTMLSelectElement)) return;
    const key = target.getAttribute('data-field');
    if (key && target instanceof HTMLSelectElement) {
      formValues[key] = target.value;
      refreshDirtyUi();
    }
  });

  offFinish = onTaskFinished((task) => {
    if (!alive || !task) return;
    const kind = String(task.kind || '');
    if (!kind.startsWith('config')) return;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    refreshTimer = window.setTimeout(() => {
      refreshTimer = 0;
      quietReload();
      // Refresh target list metadata (paths may change when files are created).
      api.configList().then((list) => {
        if (alive && Array.isArray(list)) {
          targets = list;
          updateTargetListUi();
        }
      }).catch(() => {});
    }, 300);
  });

  await loadList();

  return () => {
    alive = false;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    offFinish();
  };
}

