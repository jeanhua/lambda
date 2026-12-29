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
  truncatePath,
} from '../format.js';
import { onTaskFinished } from '../taskstore.js';
import { providerGlyph } from '../brandicons.js';
import { filterPackages } from '../packagefilter.js';
import { t } from '../i18n.js';

function kindTone(kind) {
  if (kind === 'cache') return 'info';
  if (kind === 'tools') return 'brand';
  if (kind === 'artifact') return 'warning';
  return 'muted';
}

const KIND_ORDER = ['cache', 'tools', 'artifact'];
const KIND_ICONS = { cache: 'cache', tools: 'tools', artifact: 'folder' };
const KIND_TONES = { cache: 'info', tools: 'brand', artifact: 'warn' };
const KIND_FALLBACK_ICON = 'folder';

const MANAGER_PROVIDERS = {
  npm: 'node',
  pnpm: 'node',
  yarn: 'node',
  bun: 'node',
  cargo: 'rust',
  go: 'go',
  pub: 'flutter',
  uv: 'uv',
  pip: 'python',
  pip3: 'python',
  nuget: 'dotnet',
  dotnet: 'dotnet',
  maven: 'maven',
  gradle: 'gradle',
};

function kindBucket(kind) {
  return KIND_ORDER.includes(kind) ? kind : 'other';
}

function kindOrder(kind) {
  const idx = KIND_ORDER.indexOf(kind);
  return idx >= 0 ? idx : KIND_ORDER.length;
}

function kindIconName(kind) {
  return KIND_ICONS[kind] || KIND_FALLBACK_ICON;
}

function kindToneClass(kind) {
  return KIND_TONES[kind] || 'muted';
}

function managerOf(pkg) {
  return String(pkg?.manager || 'unknown');
}

function managerProvider(manager, packages) {
  const key = String(manager || '').toLowerCase();
  if (MANAGER_PROVIDERS[key]) return MANAGER_PROVIDERS[key];
  const found = (packages || []).find((pkg) => String(pkg?.manager || '').toLowerCase() === key && pkg?.provider);
  return found ? found.provider : key;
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
  let pkgFilter = 'all';
  let pkgQuery = '';
  let pkgCollapsed = false;
  let collapsedPkgGroups = new Set();
  let selectedPkgs = new Set();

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

  function prunePkgSelection() {
    const valid = new Set((report?.packages || []).map((pkg) => pkg.id));
    for (const id of Array.from(selectedPkgs)) {
      if (!valid.has(id)) selectedPkgs.delete(id);
    }
  }

  function isUpgradeablePkg(pkg) {
    return !(Boolean(pkg?.latestVersion) && !pkg?.outdated);
  }

  function selectedPackageList() {
    const packages = report?.packages || [];
    return packages.filter((pkg) => selectedPkgs.has(pkg.id));
  }

  function searchedPackages() {
    const packages = report?.packages || [];
    const matched = filterPackages(packages, pkgQuery);
    if (pkgFilter === 'all') return matched;
    return matched.filter((pkg) => managerOf(pkg) === pkgFilter);
  }

  function managersOfPackages() {
    const managers = [];
    const seen = new Set();
    for (const pkg of report?.packages || []) {
      const manager = managerOf(pkg);
      if (!seen.has(manager)) {
        seen.add(manager);
        managers.push(manager);
      }
    }
    return managers;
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
      prunePkgSelection();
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
    const all = locations();
    const packages = report.packages || [];
    const countKind = (kind) => all.filter((loc) => loc.kind === kind).length;
    const stat = (iconName, tone, label, value, sub) => html`
      <div class="deps-stat deps-tone-${tone}">
        <span class="deps-stat-icon">${icon(iconName, 19)}</span>
        <span class="deps-stat-info">
          <span class="deps-stat-label">${label}</span>
          <strong class="deps-stat-value">${value}</strong>
          ${sub ? html`<span class="deps-stat-sub">${sub}</span>` : ''}
        </span>
      </div>`;
    return html`
      <div class="deps-stats">
        ${stat('deps', 'brand', t('总计'), formatBytes(report.totalBytes), t('{n} 处位置', { n: all.length }))}
        ${stat('cache', 'info', t('缓存'), formatBytes(report.cacheBytes), t('{n} 处位置', { n: countKind('cache') }))}
        ${stat('tools', 'violet', t('工具'), formatBytes(report.toolsBytes), t('{n} 处位置', { n: countKind('tools') }))}
        ${stat('folder', 'warn', t('项目产物'), formatBytes(report.artifactBytes), t('{n} 处位置', { n: countKind('artifact') }))}
        ${stat('package', 'ok', t('全局包'), formatBytes(report.packageBytes), t('{n} 个包', { n: packages.length }))}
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

    const tabs = [
      { id: 'all', icon: 'layers', label: t('全部 {n}', { n: counts.all }) },
      { id: 'cache', icon: kindIconName('cache'), label: t('缓存 {n}', { n: counts.cache }) },
      { id: 'tools', icon: kindIconName('tools'), label: t('工具 {n}', { n: counts.tools }) },
      { id: 'artifact', icon: kindIconName('artifact'), label: t('项目产物 {n}', { n: counts.artifact }) },
    ];

    const rowFor = (loc) => {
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
            <div class="deps-item">
              <span class="deps-item-icon deps-tone-${kindToneClass(loc.kind)}">${icon(kindIconName(loc.kind), 16)}</span>
              <div class="grow">
                <div class="cell-main">${t(loc.name)}</div>
                ${loc.description ? html`<div class="cell-sub">${t(loc.description)}</div>` : ''}
              </div>
            </div>
          </td>
          <td>
            <div class="deps-cell-stack">
              ${badge(kindLabel(loc.kind), kindTone(loc.kind))}
              ${loc.provider ? html`<span class="deps-provider">${providerGlyph(loc.provider)}<span>${providerName(loc.provider)}</span></span>` : ''}
            </div>
          </td>
          <td>
            <div class="cell-main">${formatBytes(loc.sizeBytes)}</div>
            <div class="cell-sub">${t('{n} 个文件', { n: formatNumber(loc.fileCount) })}${loc.lastModified ? ` · ${formatTime(loc.lastModified)}` : ''}</div>
          </td>
          <td><span class="cell-path deps-path" title="${loc.path}">${truncatePath(loc.path)}</span>${loc.scanError ? html`<div class="cell-sub" style="color:var(--danger)">${t(loc.scanError)}</div>` : ''}</td>
          <td><div class="deps-feature-badges">${badges}</div></td>
          <td class="col-actions">
            ${loc.relocatable ? html`<button class="btn btn-ghost btn-xs" type="button" data-action="relocate" data-id="${loc.id}" ${loc.exists === false ? 'disabled' : ''}>${icon('migrate', 12)}<span>${t('迁移')}</span></button>` : html`<span class="muted">—</span>`}
          </td>
        </tr>`;
    };

    const rows = [];
    if (kindFilter === 'all') {
      const buckets = [];
      for (const loc of filtered) {
        const bucket = kindBucket(loc.kind);
        if (!buckets.includes(bucket)) buckets.push(bucket);
      }
      buckets.sort((a, b) => kindOrder(a) - kindOrder(b));
      for (const bucket of buckets) {
        const group = filtered.filter((loc) => kindBucket(loc.kind) === bucket);
        const groupSize = group.reduce((sum, loc) => sum + (loc.exists !== false ? (loc.sizeBytes || 0) : 0), 0);
        const label = bucket === 'other' ? t('其他') : kindLabel(bucket);
        rows.push(html`
          <tr class="deps-group-row">
            <td colspan="7">
              <div class="deps-group">
                <span class="deps-group-label">${icon(bucket === 'other' ? KIND_FALLBACK_ICON : kindIconName(bucket), 13)}<span>${label}</span></span>
                <span class="deps-group-meta">${t('{n} 项 · {size}', { n: group.length, size: formatBytes(groupSize) })}</span>
              </div>
            </td>
          </tr>`);
        for (const loc of group) rows.push(rowFor(loc));
      }
    } else {
      for (const loc of filtered) rows.push(rowFor(loc));
    }

    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('deps', 17)}<span>${t('存储位置')}</span><span class="count-pill">${all.length}</span></div>
            <div class="card-sub">${t('项目产物只在工作区根目录内扫描。移入隔离区可随时恢复，永久删除不可撤销。')}</div>
          </div>
          <div class="deps-tabs" role="tablist">
            ${tabs.map((tab) => html`
              <button class="tab-pill ${kindFilter === tab.id ? 'active' : ''}" type="button" data-filter="${tab.id}" aria-pressed="${kindFilter === tab.id ? 'true' : 'false'}">
                ${icon(tab.icon, 13)}<span>${tab.label}</span>
              </button>`)}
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
                    <th>${t('名称')}</th><th>${t('分类')}</th><th>${t('大小')}</th><th>${t('路径')}</th><th>${t('特性')}</th><th class="col-actions">${t('操作')}</th>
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
    const managers = [];
    const managerCounts = new Map();
    const managerInstallations = new Map();
    for (const pkg of packages) {
      const manager = managerOf(pkg);
      if (!managerCounts.has(manager)) managers.push(manager);
      managerCounts.set(manager, (managerCounts.get(manager) || 0) + 1);
      if (pkg.installationId) {
        if (!managerInstallations.has(manager)) managerInstallations.set(manager, new Set());
        managerInstallations.get(manager).add(pkg.installationId);
      }
    }
    managers.sort((a, b) => a.localeCompare(b));
    if (pkgFilter !== 'all' && !managerCounts.has(pkgFilter)) pkgFilter = 'all';
    const query = pkgQuery.trim();
    const searching = query.length > 0;
    const filtered = searchedPackages();

    const groups = new Map();
    for (const pkg of filtered) {
      const manager = managerOf(pkg);
      if (!groups.has(manager)) groups.set(manager, []);
      groups.get(manager).push(pkg);
    }
    const orderedGroups = managers.filter((m) => groups.has(m)).map((m) => [m, groups.get(m)]);

    const selectedList = selectedPackageList();
    const selectedCount = selectedList.length;
    const upgradeTargetCount = selectedList.filter(isUpgradeablePkg).length;
    const allFilteredSelected = filtered.length > 0 && filtered.every((pkg) => selectedPkgs.has(pkg.id));
    const allGroupsCollapsed = managers.length > 0 && managers.every((m) => collapsedPkgGroups.has(m));
    const hasQuery = pkgQuery.length > 0;

    const tabs = html`
      <div class="deps-tabs" role="tablist">
        <button class="tab-pill ${pkgFilter === 'all' ? 'active' : ''}" type="button" data-pkg-filter="all" aria-pressed="${pkgFilter === 'all' ? 'true' : 'false'}">
          ${icon('layers', 13)}<span>${t('全部 {n}', { n: packages.length })}</span>
        </button>
        ${managers.map((manager) => {
          const provider = managerProvider(manager, packages);
          return html`
            <button class="tab-pill ${pkgFilter === manager ? 'active' : ''}" type="button" data-pkg-filter="${manager}" title="${manager} · ${providerName(provider)}" aria-pressed="${pkgFilter === manager ? 'true' : 'false'}">
              <span class="deps-tab-glyph">${providerGlyph(provider)}</span>
              <span>${manager}</span>
              <span class="deps-tab-count">${managerCounts.get(manager) || 0}</span>
            </button>`;
        })}
      </div>`;

    const searchField = html`
      <div class="search-field deps-pkg-search ${hasQuery ? 'has-value' : ''}">
        <span class="search-icon">${icon('search', 15)}</span>
        <input class="input input-sm search-input" type="search" value="${pkgQuery}" placeholder="${t('搜索全局包…')}" data-pkg-search data-page-search autocomplete="off" spellcheck="false" aria-label="${t('搜索全局包')}">
        <button class="icon-btn btn-sm search-clear" type="button" data-action="clear-pkg-search" title="${t('清空搜索')}" aria-label="${t('清空搜索')}" ${hasQuery ? '' : 'hidden'}>${icon('close', 14)}</button>
      </div>`;

    const collapseBtn = pkgCollapsed || packages.length > 0
      ? html`
        <button class="icon-btn btn-sm" type="button" data-action="toggle-packages" title="${pkgCollapsed ? t('展开全局包') : t('折叠全局包')}" aria-label="${pkgCollapsed ? t('展开全局包') : t('折叠全局包')}" aria-expanded="${pkgCollapsed ? 'false' : 'true'}">
          ${icon(pkgCollapsed ? 'chevronDown' : 'chevronUp', 16)}
        </button>`
      : '';

    const pkgRow = (pkg) => {
      const provider = pkg.provider || managerProvider(pkg.manager, packages);
      const manager = managerOf(pkg);
      const upToDate = Boolean(pkg.latestVersion) && !pkg.outdated;
      const checked = selectedPkgs.has(pkg.id);
      const multiInstall = (managerInstallations.get(manager)?.size || 0) > 1;
      const pkgPath = pkg.path || pkg.runtime || '';
      const glyphTitle = [providerName(provider), pkg.runtime, pkg.installationId].filter(Boolean).join(' · ');
      return html`
        <tr class="${checked ? 'row-selected' : ''}">
          <td class="col-check">
            <input type="checkbox" data-pkg-check="${pkg.id}" ${checked ? 'checked' : ''} title="${t('选择以批量操作')}" aria-label="${t('选择 {name}', { name: pkg.name })}">
          </td>
          <td class="deps-pkg-name">
            <div class="deps-item">
              <span class="deps-pkg-glyph" title="${glyphTitle}">${providerGlyph(provider)}</span>
              <div class="grow">
                <div class="cell-main deps-pkg-title" title="${pkg.name}">${pkg.name}</div>
                ${multiInstall && pkg.installationId ? html`<div class="cell-sub mono deps-pkg-inst" title="${pkg.installationId}">${pkg.installationId}</div>` : ''}
              </div>
            </div>
          </td>
          <td class="nowrap">
            <span class="deps-version mono">${pkg.version || '—'}</span>
            ${pkg.outdated && pkg.latestVersion ? html`<div class="cell-sub deps-update">${icon('upload', 11)}<span>${t('最新 {version}', { version: pkg.latestVersion })}</span></div>` : ''}
          </td>
          <td><span class="cell-path deps-path deps-pkg-path" title="${pkgPath}">${pkgPath ? truncatePath(pkgPath, 30) : '—'}</span></td>
          <td class="nowrap">${pkg.sizeBytes ? formatBytes(pkg.sizeBytes) : html`<span class="muted">—</span>`}</td>
          <td class="col-actions">
            <div class="cell-actions deps-pkg-actions">
              ${upToDate
                ? badge(t('已是最新'), 'muted', 'check')
                : html`<button class="btn btn-ghost btn-xs" type="button" data-action="pkg-upgrade" data-id="${pkg.id}">${icon('upload', 12)}<span>${t('升级')}</span></button>`}
              <button class="btn btn-danger-ghost btn-xs" type="button" data-action="pkg-uninstall" data-id="${pkg.id}">${icon('trash', 12)}<span>${t('卸载')}</span></button>
            </div>
          </td>
        </tr>`;
    };

    const rows = [];
    for (const [manager, rawItems] of orderedGroups) {
      const items = [...rawItems].sort((a, b) => String(a.name || '').toLowerCase().localeCompare(String(b.name || '').toLowerCase()));
      if (pkgFilter === 'all') {
        const provider = managerProvider(manager, packages);
        const groupSize = items.reduce((sum, pkg) => sum + (pkg.sizeBytes || 0), 0);
        const collapsed = !searching && collapsedPkgGroups.has(manager);
        const groupLabel = html`
          <span class="deps-group-label">
            <span class="deps-group-glyph">${providerGlyph(provider)}</span>
            <span>${manager}</span>
            <span class="deps-group-provider">${providerName(provider)}</span>
          </span>`;
        rows.push(html`
          <tr class="deps-group-row">
            <td colspan="6">
              <div class="deps-group">
                ${searching
                  ? html`<span class="deps-group-static">${groupLabel}</span>`
                  : html`
                    <button class="deps-group-toggle" type="button" data-pkg-group-toggle="${manager}" aria-expanded="${collapsed ? 'false' : 'true'}" title="${collapsed ? t('展开分组') : t('折叠分组')}">
                      <span class="deps-group-caret ${collapsed ? 'collapsed' : ''}">${icon('chevronDown', 13)}</span>
                      ${groupLabel}
                    </button>`}
                <span class="deps-group-meta">${t('{n} 个包 · {size}', { n: items.length, size: formatBytes(groupSize) })}</span>
              </div>
            </td>
          </tr>`);
        if (collapsed) continue;
      }
      for (const pkg of items) rows.push(pkgRow(pkg));
    }

    const toolbar = packages.length > 0 && !pkgCollapsed
      ? html`
        <div class="deps-pkg-toolbar">
          ${tabs}
          ${pkgFilter === 'all' && !searching && managers.length > 1
            ? html`
              <button class="btn btn-ghost btn-xs" type="button" data-action="toggle-pkg-groups">
                ${icon(allGroupsCollapsed ? 'chevronUp' : 'chevronDown', 12)}
                <span>${allGroupsCollapsed ? t('展开全部分组') : t('折叠全部分组')}</span>
              </button>`
            : ''}
        </div>`
      : '';

    const body = packages.length === 0
      ? emptyState(t('未发现全局安装的工具包'), t('使用 npm install -g、cargo install、go install、dart pub global activate、uv tool install 或 pip install 安装的工具会显示在这里。'), 'package')
      : (filtered.length === 0
        ? (searching
          ? emptyState(t('没有匹配的全局包'), t('尝试其他关键词或清空搜索。'), 'search')
          : emptyState(t('该分类下没有全局包'), t('切换上方的分类筛选查看其他全局包。'), 'package'))
        : html`
          <div class="table-wrap">
            <table class="data-table deps-pkg-table">
              <thead>
                <tr>
                  <th class="col-check"><input type="checkbox" data-pkg-check-all ${allFilteredSelected ? 'checked' : ''} ${filtered.length === 0 ? 'disabled' : ''} title="${t('全选当前筛选结果')}" aria-label="${t('全选当前筛选结果')}"></th>
                  <th>${t('名称')}</th><th>${t('版本')}</th><th>${t('路径')}</th><th>${t('大小')}</th><th class="col-actions">${t('操作')}</th>
                </tr>
              </thead>
              <tbody>${rows}</tbody>
            </table>
          </div>`);

    const footer = packages.length > 0 && !pkgCollapsed
      ? html`
        <div class="card-foot deps-pkg-foot">
          <div class="deps-pkg-selection">
            <span class="muted" style="font-size:12.5px">${t('已选 {n} 个包', { n: selectedCount })}</span>
            <button class="btn btn-ghost btn-xs" type="button" data-action="pkg-clear-selection" ${selectedCount === 0 ? 'disabled' : ''}>${t('取消选择')}</button>
          </div>
          <div class="row">
            <button class="btn btn-ghost btn-sm" type="button" data-action="pkg-upgrade-selected" ${upgradeTargetCount === 0 ? 'disabled' : ''} title="${upgradeTargetCount === 0 ? (selectedCount > 0 ? t('所选包均为最新版本') : t('请先选择要升级的包')) : t('批量升级所选全局包')}">
              ${icon('upload', 13)}<span>${t('升级所选（{n}）', { n: upgradeTargetCount })}</span>
            </button>
            <button class="btn btn-danger-ghost btn-sm" type="button" data-action="pkg-uninstall-selected" ${selectedCount === 0 ? 'disabled' : ''} title="${selectedCount === 0 ? t('请先选择要卸载的包') : t('批量卸载所选全局包')}">
              ${icon('trash', 13)}<span>${t('卸载所选（{n}）', { n: selectedCount })}</span>
            </button>
          </div>
        </div>`
      : '';

    return html`
      <section class="card ${pkgCollapsed ? 'card-collapsed' : ''}">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('package', 17)}<span>${t('全局包')}</span><span class="count-pill">${packages.length}</span></div>
            <div class="card-sub">${t('通过 npm、cargo、go、pub、uv、pip 全局安装的工具包，由原生包管理器升级或卸载。')}</div>
          </div>
          <div class="deps-pkg-head-actions">
            ${packages.length > 0 && !pkgCollapsed ? searchField : ''}
            ${collapseBtn}
          </div>
        </div>
        ${pkgCollapsed ? '' : html`${toolbar}<div class="card-body flush">${body}</div>${footer}`}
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
                          <div class="deps-item">
                            <span class="deps-item-icon deps-tone-warn">${icon('shield', 16)}</span>
                            <div class="grow">
                              <div class="cell-main">${rec.name ? t(rec.name) : rec.id}</div>
                              <div class="cell-sub">
                                ${rec.provider ? html`<span class="deps-provider">${providerGlyph(rec.provider)}<span>${providerName(rec.provider)}</span></span>` : '—'} · <span class="mono">${rec.id}</span>
                              </div>
                            </div>
                          </div>
                        </td>
                        <td>
                          <div class="cell-path deps-path" title="${rec.originalPath}">${truncatePath(rec.originalPath)}</div>
                          <div class="cell-sub cell-path deps-path" title="${rec.quarantinePath}">${t('隔离于 {path}', { path: truncatePath(rec.quarantinePath) })}</div>
                        </td>
                        <td>${formatBytes(rec.sizeBytes)}</td>
                        <td>${formatTime(rec.createdAt)}</td>
                        <td class="col-actions">
                          <div class="cell-actions">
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

  function renderToolbar() {
    const meta = report?.scannedAt
      ? t('扫描耗时 {duration} · {time}', { duration: formatDuration(report.durationMs), time: formatTime(report.scannedAt, true) })
      : (scanning ? t('正在统计存储与全局包…') : '');
    const canRelocate = relocatable().length > 0;
    return html`
      <div class="deps-toolbar">
        <div class="deps-scan-meta">
          ${meta ? html`${icon('clock', 14)}<span>${meta}</span>` : ''}
        </div>
        <div class="deps-toolbar-actions">
          <button class="btn btn-ghost" type="button" data-action="relocate-open" ${canRelocate ? '' : 'disabled'} title="${canRelocate ? t('将缓存目录迁移到其他磁盘或位置') : t('没有可迁移的缓存位置')}">${icon('migrate', 15)}<span>${t('迁移缓存')}</span></button>
          <button class="btn btn-primary" type="button" data-action="scan" ${scanning ? 'disabled' : ''}>
            ${scanning ? html`<span class="spinner spinner-sm on-primary" aria-hidden="true"></span><span>${t('扫描中…')}</span>` : html`${icon('refresh', 15)}<span>${t('重新扫描')}</span>`}
          </button>
        </div>
      </div>`;
  }

  function capturePkgSearchFocus() {
    const active = document.activeElement;
    if (!(active instanceof HTMLInputElement) || !active.matches('[data-pkg-search]') || !container.contains(active)) {
      return null;
    }
    let start = null;
    let end = null;
    try {
      start = active.selectionStart;
      end = active.selectionEnd;
    } catch { /* search inputs keep the caret at the end on some engines */ }
    return { start, end };
  }

  function restorePkgSearchFocus(snap) {
    if (!snap) return;
    const input = container.querySelector('[data-pkg-search]');
    if (!(input instanceof HTMLInputElement)) return;
    input.focus({ preventScroll: true });
    if (snap.start != null && snap.end != null) {
      try {
        input.setSelectionRange(snap.start, snap.end);
      } catch { /* ignore */ }
    }
  }

  function renderAll() {
    if (!alive) return;
    const focus = capturePkgSearchFocus();
    container.innerHTML = toHtml(html`
      ${renderToolbar()}
      ${renderSummary()}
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
    restorePkgSearchFocus(focus);
    if (container.querySelector('[data-pkg-search]')) ctx.searchReady?.();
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

    const pkgFilterBtn = target.closest('[data-pkg-filter]');
    if (pkgFilterBtn) {
      pkgFilter = pkgFilterBtn.getAttribute('data-pkg-filter') || 'all';
      renderAll();
      return;
    }

    const groupToggle = target.closest('[data-pkg-group-toggle]');
    if (groupToggle) {
      const manager = groupToggle.getAttribute('data-pkg-group-toggle') || '';
      if (collapsedPkgGroups.has(manager)) collapsedPkgGroups.delete(manager);
      else collapsedPkgGroups.add(manager);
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
          showPlan(plan, {
            onApplied: () => {
              selectedPkgs.delete(id);
              renderAll();
            },
          });
        }, { errorPrefix: t('生成升级方案失败') });
        break;
      case 'pkg-uninstall':
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planPackageUninstall(id);
          showPlan(plan, {
            onApplied: () => {
              selectedPkgs.delete(id);
              renderAll();
            },
          });
        }, { errorPrefix: t('生成卸载方案失败') });
        break;
      case 'pkg-upgrade-selected': {
        const ids = selectedPackageList().filter(isUpgradeablePkg).map((pkg) => pkg.id);
        if (ids.length === 0) return;
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planPackageUpgrade(ids);
          showPlan(plan, {
            onApplied: () => {
              for (const selectedId of ids) selectedPkgs.delete(selectedId);
              renderAll();
            },
          });
        }, { errorPrefix: t('生成升级方案失败') });
        break;
      }
      case 'pkg-uninstall-selected': {
        const ids = selectedPackageList().map((pkg) => pkg.id);
        if (ids.length === 0) return;
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planPackageUninstall(ids);
          showPlan(plan, {
            onApplied: () => {
              for (const selectedId of ids) selectedPkgs.delete(selectedId);
              renderAll();
            },
          });
        }, { errorPrefix: t('生成卸载方案失败') });
        break;
      }
      case 'pkg-clear-selection':
        selectedPkgs.clear();
        renderAll();
        break;
      case 'toggle-packages':
        pkgCollapsed = !pkgCollapsed;
        renderAll();
        break;
      case 'toggle-pkg-groups': {
        const managers = managersOfPackages();
        const allCollapsed = managers.length > 0 && managers.every((manager) => collapsedPkgGroups.has(manager));
        for (const manager of managers) {
          if (allCollapsed) collapsedPkgGroups.delete(manager);
          else collapsedPkgGroups.add(manager);
        }
        renderAll();
        break;
      }
      case 'clear-pkg-search':
        pkgQuery = '';
        renderAll();
        {
          const input = container.querySelector('[data-pkg-search]');
          if (input instanceof HTMLInputElement) input.focus({ preventScroll: true });
        }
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
    } else if (target.matches('[data-pkg-check]')) {
      const id = target.getAttribute('data-pkg-check') || '';
      if (target.checked) selectedPkgs.add(id);
      else selectedPkgs.delete(id);
      renderAll();
    } else if (target.matches('[data-pkg-check-all]')) {
      const list = searchedPackages();
      if (target.checked) {
        for (const pkg of list) selectedPkgs.add(pkg.id);
      } else {
        for (const pkg of list) selectedPkgs.delete(pkg.id);
      }
      renderAll();
    }
  });

  container.addEventListener('input', (ev) => {
    const target = ev.target;
    if (target instanceof HTMLInputElement && target.matches('[data-pkg-search]')) {
      pkgQuery = target.value;
      renderAll();
    }
  });

  container.addEventListener('keydown', (ev) => {
    const target = ev.target;
    if (ev.key !== 'Escape' || !(target instanceof HTMLInputElement) || !target.matches('[data-pkg-search]') || !pkgQuery) {
      return;
    }
    ev.preventDefault();
    pkgQuery = '';
    renderAll();
    const input = container.querySelector('[data-pkg-search]');
    if (input instanceof HTMLInputElement) input.focus({ preventScroll: true });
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
    prunePkgSelection();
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
