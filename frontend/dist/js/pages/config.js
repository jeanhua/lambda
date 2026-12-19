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
import { onTaskFinished } from '../taskstore.js';

export async function render(container, ctx) {
  let targets = [];
  let loadingList = true;
  let listError = '';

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

  const currentTargetInfo = () => {
    if (configState?.target) return configState.target;
    return targets.find((t) => t.id === selectedId) || null;
  };
  const fields = () => currentTargetInfo()?.fields || [];
  const fieldByKey = (key) => fields().find((f) => f.key === key);
  function dirtyKeys() {
    return fields().filter((f) => String(formValues[f.key] ?? '') !== String(initialValues[f.key] ?? '')).map((f) => f.key);
  }

  // ---- Data loading --------------------------------------------------------

  async function loadList() {
    loadingList = true;
    listError = '';
    renderAll();
    try {
      const list = await api.configList();
      if (!alive) return;
      targets = Array.isArray(list) ? list : [];
      if (!selectedId || !targets.some((t) => t.id === selectedId)) {
        selectedId = ctx.param && targets.some((t) => t.id === ctx.param) ? ctx.param : (targets[0]?.id || '');
      }
    } catch (err) {
      if (!alive) return;
      listError = errorText(err);
      targets = [];
    } finally {
      loadingList = false;
    }
    if (selectedId) await loadCurrent();
    else renderAll();
  }

  async function loadCurrent() {
    if (!selectedId) return;
    const id = selectedId;
    loadingState = true;
    stateError = '';
    snapshotsError = '';
    testResult = null;
    testError = '';
    renderAll();
    const [stateRes, snapsRes] = await Promise.allSettled([api.configState(id), api.configSnapshots(id)]);
    if (!alive || id !== selectedId) return;
    if (stateRes.status === 'fulfilled') {
      configState = stateRes.value;
      stateError = '';
      applyStateToForm(configState);
    } else {
      configState = null;
      stateError = errorText(stateRes.reason);
    }
    if (snapsRes.status === 'fulfilled') {
      snapshots = Array.isArray(snapsRes.value) ? snapsRes.value : [];
      snapshotsError = '';
    } else {
      snapshots = [];
      snapshotsError = errorText(snapsRes.reason);
    }
    loadingState = false;
    renderAll();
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
    if (!alive || !selectedId) return;
    const id = selectedId;
    try {
      const [stateRes, snapsRes] = await Promise.all([api.configState(id), api.configSnapshots(id)]);
      if (!alive || id !== selectedId || loadingState) return;
      configState = stateRes;
      snapshots = Array.isArray(snapsRes) ? snapsRes : [];
      snapshotsError = '';
      applyStateToForm(stateRes);
      renderAll();
    } catch {
      // Quiet refresh failures keep the current view.
    }
  }

  async function selectTarget(id) {
    if (!id || id === selectedId) return;
    selectedId = id;
    configState = null;
    snapshots = [];
    formValues = {};
    initialValues = {};
    try { history.replaceState(null, '', `#/config/${encodeURIComponent(id)}`); } catch { /* ignore */ }
    await loadCurrent();
  }

  // ---- Modals --------------------------------------------------------------

  function openExportModal() {
    const modal = openModal({
      title: '导出配置',
      size: 'lg',
      body: html`
        <div class="row-between">
          <label class="checkbox"><input type="checkbox" data-export-secrets><span>包含敏感字段（令牌、密码等）</span></label>
          <span class="muted" style="font-size:12px">默认导出会留空所有敏感值，可安全分享或归档。</span>
        </div>
        <div data-export-error></div>
        <textarea class="textarea" data-export-text readonly style="min-height:260px" placeholder="正在生成导出内容…"></textarea>`,
      footer: html`
        <button class="btn btn-ghost" type="button" data-modal-close>关闭</button>
        <button class="btn btn-ghost" type="button" data-export-copy>${icon('copy', 15)}<span>复制 JSON</span></button>
        <button class="btn btn-primary" type="button" data-export-save>${icon('save', 15)}<span>保存到文件…</span></button>`,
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
      textEl.placeholder = '正在生成导出内容…';
      try {
        const text = await api.configExportText(includeSecrets);
        if (mySeq !== seq) return;
        textEl.value = text;
        textEl.placeholder = '';
      } catch (err) {
        if (mySeq !== seq) return;
        errorEl.innerHTML = toHtml(errorBanner(errorText(err), '导出失败'));
      }
    }

    secretsBox.addEventListener('change', () => {
      includeSecrets = secretsBox.checked;
      loadExport();
    });
    copyBtn.addEventListener('click', async () => {
      if (!textEl.value) {
        toast('暂无可复制的导出内容', 'warning');
        return;
      }
      await copyWithToast(textEl.value, '已复制导出内容');
    });
    saveBtn.addEventListener('click', async () => {
      if (!textEl.value) {
        toast('暂无可保存的导出内容', 'warning');
        return;
      }
      const content = textEl.value;
      await runAction(saveBtn, '保存中…', async () => {
        const path = await api.saveTextFile(includeSecrets ? 'lambda-config-export-secrets.json' : 'lambda-config-export.json', content);
        if (path) toast(`已保存到 ${path}`, 'success', 3600);
        else toast('已取消保存', 'info', 2200);
      }, { errorPrefix: '保存文件失败' });
    });

    loadExport();
  }

  function openImportModal() {
    const modal = openModal({
      title: '导入配置',
      size: 'lg',
      body: html`
        ${infoBanner('粘贴或读取之前导出的 Lambda 配置 JSON。导入只会应用本机已存在的配置目标；未知目标会在方案中提示。', 'info', 'upload')}
        <div class="row-between">
          <span class="muted" style="font-size:12.5px">支持读取导出的 lambda-config-export.json 文本文件</span>
          <button class="btn btn-ghost btn-sm" type="button" data-import-file>${icon('folder', 14)}<span>从文件读取…</span></button>
        </div>
        <textarea class="textarea" data-import-text spellcheck="false" style="min-height:220px" placeholder='{"schemaVersion": 1, "targets": [...]}'></textarea>
        <div data-import-error></div>`,
      footer: html`
        <button class="btn btn-ghost" type="button" data-modal-close>取消</button>
        <button class="btn btn-primary" type="button" data-import-plan>${icon('play', 15)}<span>生成导入方案</span></button>`,
    });
    const textEl = modal.bodyEl.querySelector('[data-import-text]');
    const errorEl = modal.bodyEl.querySelector('[data-import-error]');
    const fileBtn = modal.bodyEl.querySelector('[data-import-file]');
    const planBtn = modal.footEl.querySelector('[data-import-plan]');

    fileBtn.addEventListener('click', async () => {
      await runAction(fileBtn, '读取中…', async () => {
        const content = await api.pickTextFile('选择配置导出文件');
        if (content) {
          textEl.value = content;
          errorEl.innerHTML = '';
          toast('已读取文件内容', 'success', 2000);
        } else {
          toast('已取消选择', 'info', 1800);
        }
      }, { errorPrefix: '读取文件失败' });
    });

    planBtn.addEventListener('click', async () => {
      const text = textEl.value || '';
      if (!text.trim()) {
        errorEl.innerHTML = toHtml(html`${errorBanner('请先粘贴配置 JSON 或从文件读取。', '缺少导入内容')}`);
        textEl.focus();
        return;
      }
      errorEl.innerHTML = '';
      let plan = null;
      await runAction(planBtn, '生成方案中…', async () => {
        plan = await api.planConfigImportText(text);
      }, { errorPrefix: '生成导入方案失败' });
      if (plan) {
        modal.close('planned');
        showPlan(plan);
      }
    });
  }

  // ---- Rendering -----------------------------------------------------------

  function fieldControl(field) {
    const key = field.key;
    const value = String(formValues[key] ?? '');
    const dirty = value !== String(initialValues[key] ?? '');
    const origin = configState?.origins?.[key] || '';
    const placeholder = field.placeholder || (field.sensitive ? '未设置（留空保持不变）' : '未设置');
    let control;
    if (field.type === 'bool') {
      const known = ['', 'true', 'false'].includes(value);
      control = html`
        <select class="select" data-field="${key}">
          <option value="" ${value === '' ? 'selected' : ''}>未设置</option>
          <option value="true" ${value === 'true' ? 'selected' : ''}>启用（true）</option>
          <option value="false" ${value === 'false' ? 'selected' : ''}>禁用（false）</option>
          ${!known ? html`<option value="${value}" selected>${value}</option>` : ''}
        </select>`;
    } else if (field.sensitive) {
      control = html`
        <div class="input-with-btn">
          <input class="input" type="password" data-field="${key}" value="${value}" placeholder="${placeholder}" autocomplete="off" spellcheck="false">
          <button class="icon-btn" type="button" data-toggle-secret="${key}" title="显示 / 隐藏" aria-label="显示或隐藏敏感字段">${icon('eye', 15)}</button>
        </div>`;
    } else {
      control = html`<input class="input" type="text" data-field="${key}" value="${value}" placeholder="${placeholder}" autocomplete="off" spellcheck="false">`;
    }
    return html`
      <div class="field" data-field-wrap="${key}">
        <div class="field-label">
          <span>${field.label || key}</span>
          ${field.required ? html`<span class="req" title="必填">*</span>` : ''}
          ${field.sensitive ? html`<span class="tag tag-muted">敏感</span>` : ''}
          ${origin ? html`<span class="tag tag-muted" title="当前值来源">${origin}</span>` : ''}
          <span class="tag tag-warning" data-dirty-for="${key}" ${dirty ? '' : 'hidden'}>已修改</span>
        </div>
        ${control}
        ${field.description ? html`<div class="field-desc">${field.description}</div>` : ''}
        <div class="field-desc mono" style="font-size:11px;opacity:.75">${key}</div>
      </div>`;
  }

  function testResultHtml() {
    if (testError) return errorBanner(testError, '连通性测试失败');
    if (!testResult) return '';
    const ok = !!testResult.reachable;
    return html`
      <div class="connectivity-result">
        ${badge(ok ? '连接正常' : '无法连接', ok ? 'ok' : 'danger', ok ? 'check' : 'alert')}
        ${testResult.endpoint ? html`<span class="mono break">${testResult.endpoint}</span>` : ''}
        ${testResult.statusCode ? html`<span class="tag tag-muted">HTTP ${testResult.statusCode}</span>` : ''}
        ${testResult.latencyMs > 0 ? html`<span class="tag tag-muted">${testResult.latencyMs} ms</span>` : ''}
        ${testResult.message ? html`<span class="text-2 muted">${testResult.message}</span>` : ''}
        <span class="muted" style="font-size:11.5px;margin-left:auto">${formatTime(testResult.testedAt, true)}</span>
      </div>`;
  }

  function renderTargetList() {
    if (targets.length === 0) return html`<div class="card-body">${emptyState('没有配置目标', '检测到 npm、cargo、mvn、go 等工具后会自动出现。', 'config')}</div>`;
    return html`
      <div class="target-list">
        ${targets.map((t) => html`
          <button class="target-item ${t.id === selectedId ? 'active' : ''}" type="button" data-target="${t.id}">
            <span class="target-item-name">${t.name || t.id}${t.id === selectedId ? html` <span class="dot dot-ok"></span>` : ''}</span>
            <span class="target-item-sub">${providerName(t.provider)} · ${t.id}</span>
            ${t.path ? html`<span class="target-item-sub">${t.path}</span>` : ''}
          </button>`)}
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
            <div class="card-title">${icon('config', 17)}<span>镜像预设</span><span class="count-pill">${presets.length}</span></div>
            <div class="card-sub">点击预设即可预览将要写入的更改；应用前会自动备份当前配置。</div>
          </div>
        </div>
        <div class="card-body">
          <div class="preset-grid">
            ${presets.map((p) => html`
              <button class="preset-card ${active === p.id ? 'active' : ''}" type="button" data-preset="${p.id}">
                <span class="preset-card-name">
                  <span>${p.name || p.id}</span>
                  ${p.recommended ? badge('推荐', 'ok') : ''}
                  ${active === p.id ? badge('当前生效', 'brand') : ''}
                </span>
                ${p.description ? html`<span class="preset-card-desc">${p.description}</span>` : ''}
                <span class="preset-card-desc mono" style="font-size:11px">${Object.entries(p.values || {}).map(([k, v]) => `${k}=${v}`).join(' · ')}</span>
              </button>`)}
          </div>
        </div>
      </section>`;
  }

  function renderTargetState() {
    if (loadingState) {
      return html`
        <section class="card"><div class="card-body">${loadingBlock('正在读取配置状态…')}</div></section>`;
    }
    if (stateError) {
      return html`
        <section class="card">
          <div class="card-body">${errorBanner(stateError, '读取配置失败')}</div>
          <div class="card-foot"><span></span><button class="btn btn-ghost btn-sm" type="button" data-action="reload-current">${icon('refresh', 14)}<span>重试</span></button></div>
        </section>`;
    }
    if (!configState) {
      return html`<section class="card"><div class="card-body">${emptyState('请选择一个配置目标', '从左侧列表选择要管理的工具链配置。', 'config')}</div></section>`;
    }
    const state = configState;
    const target = state.target;
    const presetName = (target.presets || []).find((p) => p.id === state.activePreset)?.name || state.activePreset;
    const dirty = dirtyKeys();
    const dirtyCount = dirty.length;
    const fieldList = target.fields || [];

    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">
              <span>${target.name || target.id}</span>
              ${state.exists ? badge('配置文件已存在', 'ok') : badge('尚未创建', 'muted')}
              ${state.activePreset ? badge(`当前预设：${presetName}`, 'brand') : ''}
            </div>
            <div class="card-sub">${target.description || ''}</div>
            ${target.path ? html`
              <div class="row" style="margin-top:8px">
                <code class="path-code">${target.path}</code>
                <button class="icon-btn btn-sm" type="button" data-copy-text="${target.path}" title="复制路径" aria-label="复制路径">${icon('copy', 14)}</button>
              </div>` : ''}
          </div>
          <button class="btn btn-ghost btn-sm" type="button" data-action="reload-current">${icon('refresh', 14)}<span>刷新</span></button>
        </div>
        ${(state.warnings || []).length > 0 || (target.notes || []).length > 0 ? html`
          <div class="card-body stack" style="gap:10px;padding-top:0">
            ${(state.warnings || []).length > 0 ? html`
              <div class="banner banner-warning">
                <span class="banner-icon">${icon('alert', 18)}</span>
                <div class="banner-body">
                  <div class="banner-title">注意事项</div>
                  <ul class="banner-list">${state.warnings.map((w) => html`<li>${w}</li>`)}</ul>
                </div>
              </div>` : ''}
            ${(target.notes || []).length > 0 ? html`
              <ul class="banner-list" style="margin:0;padding-left:18px;font-size:12.5px;color:var(--muted)">${target.notes.map((n) => html`<li>${n}</li>`)}</ul>` : ''}
          </div>` : ''}
      </section>

      ${renderPresetsCard()}

      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('config', 17)}<span>自定义参数</span></div>
            <div class="card-sub">修改字段后生成方案预览；未列出的字段与文件注释会原样保留。</div>
          </div>
          <span class="tag tag-warning" data-dirty-count ${dirtyCount > 0 ? '' : 'hidden'}>${dirtyCount} 项已修改</span>
        </div>
        <div class="card-body stack" style="gap:14px">
          ${fieldList.length > 0 ? html`
            <div class="form-grid">${fieldList.map((f) => fieldControl(f))}</div>` : emptyState('该配置目标没有可编辑的字段', '可通过预设或导入功能应用配置。', 'config')}

          <div class="row-between">
            <div class="row">
              <button class="btn btn-ghost btn-sm" type="button" data-action="test-config" ${testing ? 'disabled' : ''}>
                ${testing
                  ? html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>测试中…</span>`
                  : html`${icon('doctor', 15)}<span>测试连通性</span>`}
              </button>
              <span class="muted" style="font-size:12px">使用当前表单中的值测试镜像是否可访问</span>
            </div>
            <div class="row">
              <button class="btn btn-ghost" type="button" data-action="reset-form" ${dirtyCount === 0 ? 'disabled' : ''}>重置修改</button>
              <button class="btn btn-primary" type="button" data-action="apply-custom" ${dirtyCount === 0 || testing ? 'disabled' : ''}>
                ${icon('play', 15)}<span>生成修改方案</span>
              </button>
            </div>
          </div>
          ${testResultHtml()}
        </div>
      </section>

      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('clock', 17)}<span>配置快照</span><span class="count-pill">${snapshots.length}</span></div>
            <div class="card-sub">每次写入前自动保存；可随时恢复到任意历史版本。</div>
          </div>
        </div>
        <div class="card-body">
          ${snapshotsError ? errorBanner(snapshotsError, '读取快照失败') : ''}
          ${!snapshotsError && snapshots.length === 0
            ? emptyState('暂无快照', '首次修改该配置时会自动创建备份。', 'clock')
            : snapshots.map((s) => html`
              <div class="snapshot-row">
                <div class="snapshot-main">
                  <div class="row" style="gap:6px">
                    <span class="snapshot-time">${formatTime(s.createdAt, true)}</span>
                    ${s.missing ? badge('当时文件不存在', 'muted') : badge(formatBytes(s.sizeBytes), 'muted')}
                  </div>
                  <div class="snapshot-sub">${s.reason || '修改前自动备份'} · <span class="mono">${s.id}</span></div>
                </div>
                <button class="btn btn-ghost btn-sm" type="button" data-action="restore-snapshot" data-id="${s.id}">${icon('refresh', 13)}<span>恢复</span></button>
              </div>`)}
        </div>
      </section>`;
  }

  function renderAll() {
    if (!alive) return;
    if (loadingList) {
      container.innerHTML = toHtml(html`${loadingBlock('正在加载配置目标…')}`);
      return;
    }
    if (listError) {
      container.innerHTML = toHtml(html`
        ${errorBanner(listError, '加载配置目标失败')}
        <div class="row" style="justify-content:center"><button class="btn btn-primary" type="button" data-action="reload-list">重试</button></div>`);
      return;
    }

    container.innerHTML = toHtml(html`
      <div class="row-between">
        <div class="muted" style="font-size:12.5px">配置修改前自动创建快照，可随时恢复；导出默认不包含敏感字段，可安全用于迁移。</div>
        <div class="row">
          <button class="btn btn-ghost" type="button" data-action="export-config">${icon('upload', 15)}<span>导出配置</span></button>
          <button class="btn btn-ghost" type="button" data-action="import-config">${icon('download', 15)}<span>导入配置</span></button>
        </div>
      </div>

      ${targets.length === 0 ? html`
        <section class="card"><div class="card-body">${emptyState('没有可管理的配置目标', '在“工具链”页或系统中检测到 npm、cargo、mvn、go 等工具后，这里会自动列出它们支持的镜像与参数配置。', 'config')}</div></section>` : html`
        <div class="split">
          <aside class="card">
            <div class="card-head">
              <div class="card-title">${icon('config', 17)}<span>配置目标</span><span class="count-pill">${targets.length}</span></div>
            </div>
            ${renderTargetList()}
          </aside>
          <div class="stack">${renderTargetState()}</div>
        </div>`}`);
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
      counter.textContent = `${count} 项已修改`;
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
      await copyWithToast(copyBtn.getAttribute('data-copy-text') || '', '已复制路径');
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
        toggleSecret.title = show ? '隐藏' : '显示';
      }
      return;
    }

    const presetBtn = target.closest('[data-preset]');
    if (presetBtn) {
      const presetId = presetBtn.getAttribute('data-preset') || '';
      await runAction(presetBtn, '', async () => {
        const plan = await api.planConfigSet({ targetId: selectedId, presetId });
        showPlan(plan);
      }, { errorPrefix: '生成方案失败' });
      return;
    }

    const actionBtn = target.closest('[data-action]');
    if (!actionBtn) return;
    const action = actionBtn.getAttribute('data-action');

    switch (action) {
      case 'reload-list':
        await loadList();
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
        testing = true;
        testError = '';
        renderAll();
        try {
          const values = {};
          for (const f of fields()) values[f.key] = String(formValues[f.key] ?? '');
          const res = await api.configTest({ targetId: selectedId, values });
          if (!alive) return;
          testResult = res;
        } catch (err) {
          if (!alive) return;
          testResult = null;
          testError = errorText(err);
        } finally {
          testing = false;
          renderAll();
        }
        break;
      }
      case 'apply-custom': {
        const values = {};
        for (const f of fields()) values[f.key] = String(formValues[f.key] ?? '');
        const targetId = selectedId;
        await runAction(actionBtn, '生成方案中…', async () => {
          const plan = await api.planConfigSet({ targetId, values });
          showPlan(plan);
        }, { errorPrefix: '生成方案失败' });
        break;
      }
      case 'restore-snapshot': {
        const snapId = actionBtn.getAttribute('data-id') || '';
        await runAction(actionBtn, '生成方案中…', async () => {
          const plan = await api.planRestoreSnapshot(snapId);
          showPlan(plan);
        }, { errorPrefix: '生成恢复方案失败' });
        break;
      }
      default:
        break;
    }
  });

  container.addEventListener('input', (ev) => {
    const target = ev.target;
    if (!(target instanceof HTMLInputElement || target instanceof HTMLSelectElement)) return;
    const key = target.getAttribute('data-field');
    if (!key) return;
    formValues[key] = target.value;
    refreshDirtyUi();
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
        if (alive && Array.isArray(list)) targets = list;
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

