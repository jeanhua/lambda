// Dependencies & storage page: size inspection, quarantine/permanent cleanup,
// cache relocation, global package upgrade/uninstall and quarantine restore.

import { html, toHtml } from '../html.js';
import { icon } from '../icons.js';
import { api, errorText, onDepsEvent } from '../api.js';
import {
  badge,
  emptyState,
  errorBanner,
  infoBanner,
  loadingBlock,
  openModal,
  runAction,
  toast,
  toastError,
} from '../ui.js';
import { showPlan } from '../plans.js';
import {
  formatBytes,
  formatDuration,
  formatNumber,
  formatTime,
  kindLabel,
  providerName,
  riskLabel,
  riskTone,
} from '../format.js';
import { onTaskFinished } from '../taskstore.js';
import { t } from '../i18n.js';

function kindTone(kind) {
  if (kind === 'cache') return 'info';
  if (kind === 'tools') return 'brand';
  if (kind === 'artifact') return 'warning';
  return 'muted';
}

export async function render(container, ctx) {
  let report = null;
  let scanning = true;
  let scanError = '';
  let quarantine = [];
  let qLoading = false;
  let qError = '';
  let selected = new Set();
  let mode = 'quarantine';
  let kindFilter = 'all';

  let alive = true;
  let refreshTimer = 0;
  let offFinish = () => {};
  let offDeps = () => {};

  const locations = () => report?.locations || [];
  const relocatable = () => locations().filter((l) => l.relocatable && l.exists !== false);

  function pruneSelected() {
    const valid = new Set(locations().filter((l) => l.cleanable && l.exists !== false).map((l) => l.id));
    for (const id of Array.from(selected)) {
      if (!valid.has(id)) selected.delete(id);
    }
  }

  function filteredLocations() {
    const list = locations();
    if (kindFilter === 'all') return list;
    return list.filter((l) => l.kind === kindFilter);
  }

  function selectedBytes() {
    let total = 0;
    for (const loc of locations()) {
      if (selected.has(loc.id)) total += loc.sizeBytes || 0;
    }
    return total;
  }

  // ---- Data loading --------------------------------------------------------

  async function loadScan(force = false, quiet = false) {
    if (!quiet) {
      scanning = true;
      scanError = '';
      renderAll();
    }
    try {
      const rep = force ? await api.depsRefresh() : await api.depsScan();
      if (!alive) return;
      report = rep;
      scanError = '';
      pruneSelected();
    } catch (err) {
      if (!alive) return;
      scanError = errorText(err);
      if (!quiet) toastError(err, t('扫描存储占用失败'));
    } finally {
      scanning = false;
      renderAll();
    }
  }

  async function loadQuarantine(quiet = false) {
    if (!quiet) {
      qLoading = true;
      qError = '';
    }
    try {
      const list = await api.listQuarantine();
      if (!alive) return;
      quarantine = Array.isArray(list) ? list : [];
      qError = '';
    } catch (err) {
      if (!alive) return;
      qError = errorText(err);
    } finally {
      qLoading = false;
      renderAll();
    }
  }

  // ---- Relocate modal ------------------------------------------------------

  function openRelocateModal(preselectId = '') {
    const locs = relocatable();
    if (locs.length === 0) {
      toast(t('当前没有可迁移的缓存位置'), 'warning');
      return;
    }
    const initial = locs.find((l) => l.id === preselectId) || locs[0];
    const modal = openModal({
      title: t('迁移缓存位置'),
      size: 'md',
      body: html`
        ${infoBanner(t('先复制并校验缓存，再更新对应工具配置；失败时自动回滚。'), 'info', 'migrate')}
        <div class="field">
          <label class="field-label" for="reloc-location">${t('要迁移的缓存')}</label>
          <select class="select" id="reloc-location" data-reloc-location>
            ${locs.map((l) => html`<option value="${l.id}" ${l.id === initial.id ? 'selected' : ''}>${t('{name}（{provider}）— {size}', { name: t(l.name), provider: providerName(l.provider), size: formatBytes(l.sizeBytes) })}</option>`)}
          </select>
          <div class="field-desc mono break" data-reloc-desc>${initial.path}</div>
        </div>
        <div class="field">
          <label class="field-label" for="reloc-dest">${t('目标目录')} <span class="req">*</span></label>
          <div class="input-group">
            <input class="input" id="reloc-dest" data-reloc-dest type="text" placeholder="${t('新的缓存目录绝对路径，例如 D:\\lambda-cache\\npm')}" autocomplete="off" spellcheck="false">
            <button class="btn btn-ghost" type="button" data-reloc-browse>${icon('folder', 15)}<span>${t('浏览…')}</span></button>
          </div>
          <div class="field-desc">${t('请输入绝对路径，不能位于 Lambda 数据目录或原缓存目录内。')}</div>
        </div>
        <label class="checkbox-card">
          <input type="checkbox" data-reloc-remove-old>
          <span>
            <strong>${t('迁移成功后删除旧目录')}</strong>
            <small>${t('默认保留旧目录；勾选后会删除旧缓存。')}</small>
          </span>
        </label>
        <div data-reloc-error></div>`,
      footer: html`
        <button class="btn btn-ghost" type="button" data-modal-close>${t('取消')}</button>
        <button class="btn btn-primary" type="button" data-reloc-submit>${icon('migrate', 15)}<span>${t('生成迁移方案')}</span></button>`,
    });

    const locSelect = modal.bodyEl.querySelector('[data-reloc-location]');
    const descEl = modal.bodyEl.querySelector('[data-reloc-desc]');
    const destInput = modal.bodyEl.querySelector('[data-reloc-dest]');
    const browseBtn = modal.bodyEl.querySelector('[data-reloc-browse]');
    const removeOldBox = modal.bodyEl.querySelector('[data-reloc-remove-old]');
    const errorEl = modal.bodyEl.querySelector('[data-reloc-error]');
    const submitBtn = modal.footEl.querySelector('[data-reloc-submit]');

    locSelect.addEventListener('change', () => {
      const loc = locs.find((l) => l.id === locSelect.value);
      descEl.textContent = loc ? loc.path : '';
      errorEl.innerHTML = '';
    });

    browseBtn.addEventListener('click', async () => {
      await runAction(browseBtn, t('选择中…'), async () => {
        const dir = await api.pickDirectory(t('选择新的缓存目录'));
        if (dir) {
          destInput.value = dir;
          errorEl.innerHTML = '';
        }
      }, { errorPrefix: t('选择目录失败') });
    });

    submitBtn.addEventListener('click', async () => {
      const locationId = locSelect.value;
      const destination = destInput.value.trim();
      errorEl.innerHTML = '';
      if (!destination) {
        errorEl.innerHTML = toHtml(html`${errorBanner(t('请填写或选择目标目录。'), t('缺少目标目录'))}`);
        destInput.focus();
        return;
      }
      let plan = null;
      await runAction(submitBtn, t('生成方案中…'), async () => {
        plan = await api.planRelocate({
          locationId,
          destination,
          removeOld: removeOldBox.checked,
        });
      }, { errorPrefix: t('生成迁移方案失败') });
      if (plan) {
        modal.close('planned');
        showPlan(plan);
      }
    });
  }

  // ---- Rendering -----------------------------------------------------------

  function renderSummary() {
    if (!report) return '';
    return html`
      <div class="summary-strip">
        <div class="summary-chip">${icon('deps', 15)}<span>${t('总计')}</span><strong>${formatBytes(report.totalBytes)}</strong></div>
        <div class="summary-chip"><span class="dot" style="background:var(--info)"></span><span>${t('缓存')}</span><strong>${formatBytes(report.cacheBytes)}</strong></div>
        <div class="summary-chip"><span class="dot" style="background:var(--brand)"></span><span>${t('工具')}</span><strong>${formatBytes(report.toolsBytes)}</strong></div>
        <div class="summary-chip"><span class="dot" style="background:var(--warn)"></span><span>${t('项目产物')}</span><strong>${formatBytes(report.artifactBytes)}</strong></div>
        <div class="summary-chip"><span class="dot" style="background:var(--ok)"></span><span>${t('全局包')}</span><strong>${formatBytes(report.packageBytes)}</strong></div>
        <div class="summary-chip muted">${icon('clock', 14)}<span>${t('扫描耗时 {duration} · {time}', { duration: formatDuration(report.durationMs), time: formatTime(report.scannedAt, true) })}</span></div>
      </div>`;
  }

  function renderLocationsCard() {
    if (scanning && !report) {
      return html`<section class="card"><div class="card-body">${loadingBlock(t('正在统计缓存与依赖占用…'))}</div></section>`;
    }
    if (scanError && !report) {
      return html`
        <section class="card">
          <div class="card-body">${errorBanner(scanError, t('扫描存储占用失败'))}</div>
          <div class="card-foot"><span></span><button class="btn btn-primary btn-sm" type="button" data-action="scan">${icon('refresh', 14)}<span>${t('重试')}</span></button></div>
        </section>`;
    }
    const all = locations();
    const filtered = filteredLocations();
    const counts = {
      all: all.length,
      cache: all.filter((l) => l.kind === 'cache').length,
      tools: all.filter((l) => l.kind === 'tools').length,
      artifact: all.filter((l) => l.kind === 'artifact').length,
    };
    const eligibleVisible = filtered.filter((l) => l.cleanable && l.exists !== false);
    const allChecked = eligibleVisible.length > 0 && eligibleVisible.every((l) => selected.has(l.id));
    const totalSelected = selected.size;
    const selectedSize = selectedBytes();

    const rows = filtered.map((loc) => {
      const canClean = loc.cleanable && loc.exists !== false;
      const checked = selected.has(loc.id);
      const badges = [];
      if (loc.cleanable) badges.push(badge(t('可清理'), 'ok'));
      if (loc.relocatable) badges.push(badge(t('可迁移'), 'brand'));
      if (loc.risk) badges.push(badge(riskLabel(loc.risk), riskTone(loc.risk)));
      if (loc.exists === false) badges.push(badge(t('不存在'), 'muted'));
      if (loc.scanError) badges.push(badge(t('扫描失败'), 'danger'));
      return html`
        <tr class="${checked ? 'row-selected' : ''}">
          <td class="col-check">
            <input type="checkbox" data-clean-check="${loc.id}" ${checked ? 'checked' : ''} ${canClean ? '' : 'disabled'} title="${canClean ? t('选择以清理') : (loc.exists === false ? t('目录不存在') : t('该位置不支持清理'))}" aria-label="${t('选择 {name}', { name: t(loc.name) })}">
          </td>
          <td>
            <div class="cell-main">${t(loc.name)}</div>
            ${loc.description ? html`<div class="cell-sub">${t(loc.description)}</div>` : ''}
          </td>
          <td>${badge(kindLabel(loc.kind), kindTone(loc.kind))}</td>
          <td>
            <div class="cell-main">${formatBytes(loc.sizeBytes)}</div>
            <div class="cell-sub">${t('{n} 个文件', { n: formatNumber(loc.fileCount) })}${loc.lastModified ? ` · ${formatTime(loc.lastModified)}` : ''}</div>
          </td>
          <td><span class="cell-path">${loc.path}</span>${loc.scanError ? html`<div class="cell-sub" style="color:var(--danger)">${t(loc.scanError)}</div>` : ''}</td>
          <td><div class="row" style="gap:4px">${badges}</div></td>
          <td class="col-actions">
            ${loc.relocatable ? html`<button class="btn btn-ghost btn-xs" type="button" data-action="relocate" data-id="${loc.id}" ${loc.exists === false ? 'disabled' : ''}>${icon('migrate', 12)}<span>${t('迁移')}</span></button>` : html`<span class="muted">—</span>`}
          </td>
        </tr>`;
    });

    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('deps', 17)}<span>${t('存储位置')}</span><span class="count-pill">${all.length}</span></div>
            <div class="card-sub">${t('项目产物只在工作区根目录内扫描。移入隔离区可随时恢复，永久删除不可撤销。')}</div>
          </div>
          <div class="row" style="gap:4px">
            <button class="tab-pill ${kindFilter === 'all' ? 'active' : ''}" type="button" data-filter="all">${t('全部 {n}', { n: counts.all })}</button>
            <button class="tab-pill ${kindFilter === 'cache' ? 'active' : ''}" type="button" data-filter="cache">${t('缓存 {n}', { n: counts.cache })}</button>
            <button class="tab-pill ${kindFilter === 'tools' ? 'active' : ''}" type="button" data-filter="tools">${t('工具 {n}', { n: counts.tools })}</button>
            <button class="tab-pill ${kindFilter === 'artifact' ? 'active' : ''}" type="button" data-filter="artifact">${t('项目产物 {n}', { n: counts.artifact })}</button>
          </div>
        </div>
        <div class="card-body flush">
          ${filtered.length === 0
            ? emptyState(all.length === 0 ? t('没有发现可管理的存储位置') : t('该分类下没有存储位置'), all.length === 0 ? t('检测到的工具链会提供缓存与全局包目录；可在“设置”中添加工作区根目录以扫描项目产物。') : t('切换上方的分类筛选查看其他位置。'), 'deps')
            : html`
            <div class="table-wrap">
              <table class="data-table">
                <thead>
                  <tr>
                    <th class="col-check"><input type="checkbox" data-clean-all ${allChecked ? 'checked' : ''} ${eligibleVisible.length === 0 ? 'disabled' : ''} title="${t('全选当前列表中可清理的位置')}" aria-label="${t('全选当前列表')}"></th>
                    <th>${t('名称')}</th><th>${t('类型')}</th><th>${t('大小')}</th><th>${t('路径')}</th><th>${t('特性')}</th><th class="col-actions">${t('操作')}</th>
                  </tr>
                </thead>
                <tbody>${rows}</tbody>
              </table>
            </div>`}
        </div>
        <div class="card-foot">
          <div class="cleanup-bar grow" style="border:0;background:transparent;padding:0">
            <div class="row">
              <span class="muted" style="font-size:12.5px">${t('已选 {n} 项，共', { n: totalSelected })} <strong style="color:var(--text)">${formatBytes(selectedSize)}</strong></span>
            </div>
            <div class="row">
              <label class="radio-line" title="${t('移动到 Lambda 隔离区，可随时恢复')}">
                <input type="radio" name="cleanup-mode" value="quarantine" data-cleanup-mode ${mode === 'quarantine' ? 'checked' : ''}><span><strong>${t('移入隔离区')}</strong>${t('（推荐，可恢复）')}</span>
              </label>
              <label class="radio-line" title="${t('直接删除文件，无法恢复')}">
                <input type="radio" name="cleanup-mode" value="permanent" data-cleanup-mode ${mode === 'permanent' ? 'checked' : ''}><span><strong>${t('永久删除')}</strong>${t('（不可恢复）')}</span>
              </label>
            </div>
          </div>
          <button class="btn ${mode === 'permanent' ? 'btn-danger' : 'btn-primary'}" type="button" data-action="cleanup" ${totalSelected === 0 || scanning ? 'disabled' : ''}>
            ${totalSelected === 0 ? html`${icon('trash', 15)}<span>${t('清理所选')}</span>` : html`${icon(mode === 'permanent' ? 'trash' : 'shield', 15)}<span>${t('{action}（{n}）', { action: mode === 'permanent' ? t('永久删除') : t('移入隔离区'), n: totalSelected })}</span>`}
          </button>
        </div>
      </section>`;
  }

  function renderPackagesCard() {
    if (!report) return '';
    const packages = report.packages || [];
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('package', 17)}<span>${t('全局包')}</span><span class="count-pill">${packages.length}</span></div>
            <div class="card-sub">${t('通过 npm、cargo、go、pub、uv 全局安装的工具包，由原生包管理器升级或卸载。')}</div>
          </div>
        </div>
        <div class="card-body flush">
          ${packages.length === 0
            ? emptyState(t('未发现全局安装的工具包'), t('使用 npm install -g、cargo install、go install、dart pub global activate 或 uv tool install 安装的工具会显示在这里。'), 'package')
            : html`
            <div class="table-wrap">
              <table class="data-table">
                <thead><tr><th>${t('名称')}</th><th>${t('版本')}</th><th>${t('管理器')}</th><th>${t('运行时')}</th><th>${t('路径')}</th><th>${t('大小')}</th><th class="col-actions">${t('操作')}</th></tr></thead>
                <tbody>
                  ${packages.map((pkg) => html`
                    <tr>
                      <td>
                        <div class="cell-main">${pkg.name}</div>
                        ${pkg.installationId ? html`<div class="cell-sub mono">${pkg.installationId}</div>` : ''}
                      </td>
                      <td class="mono">
                        ${pkg.version || '—'}
                        ${pkg.outdated && pkg.latestVersion ? html`<div class="cell-sub">${t('最新 {version}', { version: pkg.latestVersion })}</div>` : ''}
                      </td>
                      <td>${badge(pkg.manager || '—', 'muted')}</td>
                      <td>${pkg.runtime ? html`<span class="mono" style="font-size:12px">${pkg.runtime}</span>` : html`<span class="muted">—</span>`}</td>
                      <td><span class="cell-path">${pkg.path || '—'}</span></td>
                      <td class="nowrap">${pkg.sizeBytes ? formatBytes(pkg.sizeBytes) : html`<span class="muted">—</span>`}</td>
                      <td class="col-actions">
                        <div class="row" style="justify-content:flex-end;gap:4px">
                          ${pkg.latestVersion && !pkg.outdated
                            ? badge(t('已是最新'), 'muted', 'check')
                            : html`<button class="btn btn-ghost btn-xs" type="button" data-action="pkg-upgrade" data-id="${pkg.id}">${icon('upload', 12)}<span>${t('升级')}</span></button>`}
                          <button class="btn btn-danger-ghost btn-xs" type="button" data-action="pkg-uninstall" data-id="${pkg.id}">${icon('trash', 12)}<span>${t('卸载')}</span></button>
                        </div>
                      </td>
                    </tr>`)}
                </tbody>
              </table>
            </div>`}
        </div>
      </section>`;
  }

  function renderQuarantineCard() {
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('shield', 17)}<span>${t('隔离区')}</span><span class="count-pill">${quarantine.length}</span></div>
            <div class="card-sub">${t('清理的内容暂存于此，可恢复原位置或彻底删除。')}</div>
          </div>
          <button class="btn btn-ghost btn-sm" type="button" data-action="refresh-quarantine" ${qLoading ? 'disabled' : ''}>
            ${qLoading ? html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>${t('刷新中…')}</span>` : html`${icon('refresh', 14)}<span>${t('刷新')}</span>`}
          </button>
        </div>
        <div class="card-body flush">
          ${qError ? html`<div class="card-body">${errorBanner(qError, t('读取隔离区失败'))}</div>` : ''}
          ${qLoading && quarantine.length === 0
            ? loadingBlock(t('正在读取隔离区…'))
            : (!qError && quarantine.length === 0
              ? emptyState(t('隔离区为空'), t('选择“移入隔离区”清理存储位置后，可在这里恢复或彻底删除。'), 'shield')
              : html`
              <div class="table-wrap">
                <table class="data-table">
                  <thead><tr><th>${t('名称')}</th><th>${t('原路径')}</th><th>${t('大小')}</th><th>${t('隔离时间')}</th><th class="col-actions">${t('操作')}</th></tr></thead>
                  <tbody>
                    ${quarantine.map((rec) => html`
                      <tr>
                        <td>
                          <div class="cell-main">${rec.name ? t(rec.name) : rec.id}</div>
                          <div class="cell-sub">${rec.provider ? providerName(rec.provider) : '—'} · <span class="mono">${rec.id}</span></div>
                        </td>
                        <td>
                          <div class="cell-path">${rec.originalPath}</div>
                          <div class="cell-sub cell-path">${t('隔离于 {path}', { path: rec.quarantinePath })}</div>
                        </td>
                        <td>${formatBytes(rec.sizeBytes)}</td>
                        <td>${formatTime(rec.createdAt)}</td>
                        <td class="col-actions">
                          <div class="row" style="justify-content:flex-end;gap:4px">
                            <button class="btn btn-soft btn-xs" type="button" data-action="q-restore" data-id="${rec.id}">${icon('refresh', 12)}<span>${t('恢复')}</span></button>
                            <button class="btn btn-danger-ghost btn-xs" type="button" data-action="q-purge" data-id="${rec.id}">${icon('trash', 12)}<span>${t('永久删除')}</span></button>
                          </div>
                        </td>
                      </tr>`)}
                  </tbody>
                </table>
              </div>`)}
        </div>
      </section>`;
  }

  function renderAll() {
    if (!alive) return;
    const canRelocate = relocatable().length > 0;
    container.innerHTML = toHtml(html`
      <div class="row-between">
        <div class="grow">${renderSummary()}</div>
        <div class="row">
          <button class="btn btn-ghost" type="button" data-action="relocate-open" ${canRelocate ? '' : 'disabled'} title="${canRelocate ? t('将缓存目录迁移到其他磁盘或位置') : t('没有可迁移的缓存位置')}">${icon('migrate', 15)}<span>${t('迁移缓存')}</span></button>
          <button class="btn btn-primary" type="button" data-action="scan" ${scanning ? 'disabled' : ''}>
            ${scanning ? html`<span class="spinner spinner-sm on-primary" aria-hidden="true"></span><span>${t('扫描中…')}</span>` : html`${icon('refresh', 15)}<span>${t('重新扫描')}</span>`}
          </button>
        </div>
      </div>
      ${scanError && report ? errorBanner(scanError, t('最近一次扫描失败，显示的是上次结果')) : ''}
      ${(report?.warnings || []).length > 0 ? html`
        <div class="banner banner-warning">
          <span class="banner-icon">${icon('alert', 18)}</span>
          <div class="banner-body">
            <div class="banner-title">${t('扫描提示')}</div>
            <ul class="banner-list">${report.warnings.map((w) => html`<li>${t(w)}</li>`)}</ul>
          </div>
        </div>` : ''}
      ${renderLocationsCard()}
      ${renderPackagesCard()}
      ${renderQuarantineCard()}`);
  }

  // ---- Events --------------------------------------------------------------

  container.addEventListener('click', async (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;

    const filterBtn = target.closest('[data-filter]');
    if (filterBtn) {
      kindFilter = filterBtn.getAttribute('data-filter') || 'all';
      renderAll();
      return;
    }

    const actionBtn = target.closest('[data-action]');
    if (!actionBtn) return;
    const action = actionBtn.getAttribute('data-action');
    const id = actionBtn.getAttribute('data-id') || '';

    switch (action) {
      case 'scan':
        await loadScan(true, false);
        break;
      case 'refresh-quarantine':
        await loadQuarantine(false);
        break;
      case 'relocate-open':
        openRelocateModal();
        break;
      case 'relocate':
        openRelocateModal(id);
        break;
      case 'cleanup': {
        if (selected.size === 0) return;
        const ids = Array.from(selected);
        const useMode = mode;
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planCleanup({ ids, mode: useMode });
          showPlan(plan, {
            onApplied: () => {
              selected.clear();
              renderAll();
            },
          });
        }, { errorPrefix: t('生成清理方案失败') });
        break;
      }
      case 'pkg-upgrade':
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planPackageUpgrade(id);
          showPlan(plan);
        }, { errorPrefix: t('生成升级方案失败') });
        break;
      case 'pkg-uninstall':
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planPackageUninstall(id);
          showPlan(plan);
        }, { errorPrefix: t('生成卸载方案失败') });
        break;
      case 'q-restore':
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planRestoreQuarantine(id);
          showPlan(plan);
        }, { errorPrefix: t('生成恢复方案失败') });
        break;
      case 'q-purge':
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planPurgeQuarantine(id);
          showPlan(plan);
        }, { errorPrefix: t('生成删除方案失败') });
        break;
      default:
        break;
    }
  });

  container.addEventListener('change', (ev) => {
    const target = ev.target;
    if (!(target instanceof HTMLInputElement)) return;
    if (target.matches('[data-clean-check]')) {
      const id = target.getAttribute('data-clean-check') || '';
      if (target.checked) selected.add(id);
      else selected.delete(id);
      renderAll();
    } else if (target.matches('[data-clean-all]')) {
      const eligible = filteredLocations().filter((l) => l.cleanable && l.exists !== false);
      if (target.checked) {
        for (const loc of eligible) selected.add(loc.id);
      } else {
        for (const loc of eligible) selected.delete(loc.id);
      }
      renderAll();
    } else if (target.matches('[data-cleanup-mode]')) {
      const next = target.value === 'permanent' ? 'permanent' : 'quarantine';
      if (next !== mode) {
        mode = next;
        renderAll();
      }
    }
  });

  offFinish = onTaskFinished((task) => {
    if (!alive || !task) return;
    const kind = String(task.kind || '');
    const relevant = kind.startsWith('deps') || kind.includes('package');
    if (!relevant) return;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    refreshTimer = window.setTimeout(() => {
      refreshTimer = 0;
      if (!alive) return;
      loadScan(false, true);
      loadQuarantine(true);
    }, 350);
  });

  offDeps = onDepsEvent((rep) => {
    if (!alive || !rep || scanning) return;
    report = rep;
    scanError = '';
    pruneSelected();
    renderAll();
  });

  await Promise.all([loadScan(false, false), loadQuarantine(false)]);

  return () => {
    alive = false;
    if (refreshTimer) window.clearTimeout(refreshTimer);
    offFinish();
    offDeps();
  };
}
