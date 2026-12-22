// Settings page: tabbed sections for workspace roots, data directory,
// manually scanned toolchain directories, local data cleanup, appearance
// preferences, updates and about.

import { html, toHtml } from '../html.js';
import { githubIcon, icon } from '../icons.js';
import { api, errorText, onUpdateEvent } from '../api.js';
import {
  badge,
  copyWithToast,
  errorBanner,
  infoBanner,
  loadingBlock,
  runAction,
  toast,
  toastError,
} from '../ui.js';
import { formatTime, formatVersion, providerName } from '../format.js';
import { getLocaleMode, t } from '../i18n.js';
import { renderMarkdown } from '../markdown.js';
import { showPlan } from '../plans.js';
import { invalidateOverviewCache } from './overview.js';
import { ACCENT_PRESETS, normalizeHexColor, parseAccent } from '../appearance.js';

const PATH_ROWS = [
  ['configDir', '配置目录'],
  ['dataDir', '数据目录'],
  ['cacheDir', '缓存目录'],
  ['managedDir', '受管工具链'],
  ['downloadsDir', '下载缓存'],
  ['snapshotsDir', '配置快照'],
  ['quarantineDir', '隔离区'],
  ['tasksDir', '任务记录'],
  ['stateFile', '状态文件'],
];

const CLEAR_CATEGORIES = [
  {
    id: 'tasks',
    label: '任务记录',
    desc: '已完成任务的历史记录、日志与历史方案快照',
    pathKey: 'tasksDir',
  },
  {
    id: 'snapshots',
    label: '配置快照',
    desc: '修改配置前自动保存的备份，清空后无法恢复历史配置',
    pathKey: 'snapshotsDir',
  },
  {
    id: 'quarantine',
    label: '隔离区',
    desc: '清理存储时移入隔离区的文件，清空后无法恢复',
    pathKey: 'quarantineDir',
  },
  {
    id: 'downloads',
    label: '下载缓存',
    desc: '已下载的安装包缓存，后续安装时会重新下载',
    pathKey: 'downloadsDir',
  },
  {
    id: 'settings',
    label: '本地设置',
    desc: '工作区根目录与手动检测目录设置，不影响工具链安装和激活环境',
    pathKey: '',
  },
];

const TABS = [
  { id: 'workspace', label: '工作区', icon: 'folder' },
  { id: 'datadir', label: '数据目录', icon: 'deps' },
  { id: 'scan', label: '检测目录', icon: 'search' },
  { id: 'cleanup', label: '数据清空', icon: 'trash' },
  { id: 'appearance', label: '外观', icon: 'sun' },
  { id: 'about', label: '关于', icon: 'info' },
];
const TAB_IDS = new Set(TABS.map((tab) => tab.id));

export async function render(container, ctx) {
  let settings = null;
  let info = ctx.state.info || null;
  let loading = true;
  let error = '';
  let rootsDraft = [];
  let savedRoots = [];
  let providers = [];
  let alive = true;
  let activeTab = TAB_IDS.has(ctx?.param) ? ctx.param : 'workspace';
  let scanProvider = '';
  let updateInfo = ctx.state.updateInfo || null;
  let checkingUpdate = false;
  const selectedClear = new Set();

  const offUpdate = onUpdateEvent((next) => {
    if (!alive || !next) return;
    updateInfo = next;
    ctx.state.updateInfo = next;
    if (activeTab === 'about') renderAll();
  });

  const isWindows = () => (info?.os || settings?.platform || '').toLowerCase().includes('win');
  const sameRoot = (a, b) => (isWindows() ? a.toLowerCase() === b.toLowerCase() : a === b);
  const isDirty = () => {
    if (rootsDraft.length !== savedRoots.length) return true;
    return rootsDraft.some((r, i) => r !== savedRoots[i]);
  };

  async function load() {
    loading = true;
    error = '';
    renderAll();
    try {
      const [set, inf, provs, upd] = await Promise.all([
        api.getSettings(),
        api.getInfo().catch(() => info),
        api.listProviders().catch(() => []),
        api.getAppUpdate().catch(() => updateInfo),
      ]);
      if (!alive) return;
      settings = set;
      providers = Array.isArray(provs) ? provs : [];
      if (inf) {
        info = inf;
        ctx.state.info = inf;
      }
      if (upd) {
        updateInfo = upd;
        ctx.state.updateInfo = upd;
      }
      savedRoots = Array.isArray(settings?.workspaceRoots) ? [...settings.workspaceRoots] : [];
      rootsDraft = [...savedRoots];
    } catch (err) {
      if (!alive) return;
      error = errorText(err);
    } finally {
      loading = false;
      renderAll();
    }
  }

  function providerEntries() {
    const entries = [];
    const seen = new Set();
    for (const p of providers) {
      if (p && p.id && !seen.has(p.id)) {
        seen.add(p.id);
        entries.push({ id: p.id, name: p.name ? t(p.name) : (providerName(p.id) || p.id) });
      }
    }
    for (const id of Object.keys(settings?.scanDirs || {})) {
      if (id && !seen.has(id)) {
        seen.add(id);
        entries.push({ id, name: providerName(id) || id });
      }
    }
    return entries;
  }

  function ensureScanProvider(entries) {
    if (!scanProvider || !entries.some((entry) => entry.id === scanProvider)) {
      scanProvider = entries.length > 0 ? entries[0].id : '';
    }
  }

  function renderPathsTable() {
    const paths = settings?.paths || {};
    return html`
      <table class="data-table paths-table">
        <tbody>
          ${PATH_ROWS.map(([key, label]) => html`
            <tr>
              <td>${t(label)}</td>
              <td>
                <div class="row" style="gap:6px;flex-wrap:nowrap">
                  <span class="cell-path grow">${paths[key] || '—'}</span>
                  ${paths[key] ? html`<button class="icon-btn btn-sm" type="button" data-copy-text="${paths[key]}" title="${t('复制路径')}" aria-label="${t('复制 {label} 路径', { label: t(label) })}">${icon('copy', 14)}</button>` : ''}
                </div>
              </td>
            </tr>`)}
        </tbody>
      </table>`;
  }

  function renderRootsCard() {
    const dirty = isDirty();
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('folder', 17)}<span>${t('工作区根目录')}</span><span class="count-pill">${rootsDraft.length}</span></div>
            <div class="card-sub">${t('项目产物只会在这些目录内扫描，清理前会先预览方案。')}</div>
          </div>
          <div class="row">
            ${dirty ? badge(t('有未保存的更改'), 'warning') : ''}
            <button class="btn btn-ghost btn-sm" type="button" data-action="reset-roots" ${dirty ? '' : 'disabled'}>${t('重置')}</button>
            <button class="btn btn-primary btn-sm" type="button" data-action="save-roots" ${dirty ? '' : 'disabled'}>${icon('save', 14)}<span>${t('保存更改')}</span></button>
          </div>
        </div>
        <div class="card-body stack" style="gap:12px">
          ${rootsDraft.length > 0
            ? html`
              <div class="root-list">
                ${rootsDraft.map((root, idx) => html`
                  <div class="root-row">
                    <span class="root-path">${root}</span>
                    <button class="icon-btn" type="button" data-remove-root="${idx}" title="${t('移除目录')}" aria-label="${t('移除 {path}', { path: root })}">${icon('trash', 15)}</button>
                  </div>`)}
              </div>`
            : infoBanner(t('尚未配置工作区根目录。添加后可在“依赖与空间”页发现并清理项目产物。'), 'info', 'folder')}
          <div class="input-group">
            <input class="input" data-new-root type="text" placeholder="${t('输入目录绝对路径，例如 D:\\projects 或 /home/me/code')}" autocomplete="off" spellcheck="false">
            <button class="btn btn-ghost" type="button" data-action="browse-root">${icon('folder', 15)}<span>${t('选择目录…')}</span></button>
            <button class="btn btn-soft" type="button" data-action="add-root">${icon('plus', 15)}<span>${t('添加')}</span></button>
          </div>
          <div class="field-desc">${t('目录必须为已存在的绝对路径，按 Enter 可直接添加。')}</div>
        </div>
      </section>`;
  }

  function renderDataDirCard() {
    const paths = settings?.paths || {};
    const portable = !!settings?.portable;
    const custom = !!settings?.dataDirCustom;
    const defaultDir = settings?.defaultDataDir || '';
    const currentDir = paths.dataDir || '';
    const badgeHtml = portable
      ? badge(t('便携模式（LAMBDA_HOME）'), 'muted', 'folder')
      : (custom ? badge(t('自定义目录'), 'info', 'folder') : badge(t('默认目录'), 'muted', 'folder'));
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('deps', 17)}<span>${t('数据目录')}</span>${badgeHtml}</div>
            <div class="card-sub">${t('受管工具链、缓存、状态与任务都保存在数据目录下，修改时可一并迁移现有数据。')}</div>
          </div>
        </div>
        <div class="card-body stack" style="gap:14px">
          ${portable
            ? infoBanner(t('当前由 LAMBDA_HOME 启用便携模式，数据目录固定在便携根目录内。'), 'info', 'folder')
            : html`
              <div class="stack" style="gap:8px">
                <div class="field-label">${t('修改数据目录')}</div>
                <div class="input-group">
                  <input class="input" data-new-datadir type="text" placeholder="${defaultDir || currentDir || t('输入新的数据目录绝对路径')}" autocomplete="off" spellcheck="false">
                  <button class="btn btn-ghost" type="button" data-action="browse-datadir">${icon('folder', 15)}<span>${t('选择目录…')}</span></button>
                </div>
                <div class="row" style="gap:16px;flex-wrap:wrap">
                  <label class="ack-check"><input type="checkbox" data-datadir-migrate checked><span>${t('迁移现有数据到新目录（推荐）')}</span></label>
                  <label class="ack-check"><input type="checkbox" data-datadir-remove-old><span>${t('迁移成功后删除旧目录（不可恢复）')}</span></label>
                </div>
                <div class="field-desc">${t('新目录需为空或尚不存在。迁移会复制数据并更新激活环境变量，执行前可预览方案。')}</div>
                <div class="row">
                  <button class="btn btn-primary btn-sm" type="button" data-action="plan-datadir">${icon('play', 14)}<span>${t('生成修改方案')}</span></button>
                </div>
              </div>`}
          ${defaultDir && defaultDir !== currentDir && !portable
            ? html`<div class="field-desc">${t('默认数据目录：')}<span class="mono">${defaultDir}</span>${t('（清空输入框或填写默认目录可恢复默认）')}</div>`
            : ''}
        </div>
      </section>`;
  }

  function renderPathsCard() {
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('folder', 17)}<span>${t('目录位置')}</span></div>
            <div class="card-sub">${t('当前生效的配置、数据、缓存与任务路径。')}</div>
          </div>
        </div>
        <div class="card-body flush"><div class="table-wrap">${renderPathsTable()}</div></div>
        ${settings?.platform ? html`<div class="card-foot"><span class="muted" style="font-size:12px">${t('当前平台：{platform}', { platform: settings.platform })}</span></div>` : ''}
      </section>`;
  }

  function scanDirsList(provider) {
    const dirs = settings?.scanDirs?.[provider];
    return Array.isArray(dirs) ? dirs : [];
  }

  function scanInputPlaceholder(provider) {
    const label = providerName(provider) || provider;
    return t('输入 {name} 的目录绝对路径，例如 D:\\Python312 或 /opt/go', { name: label });
  }

  function renderScanDirsTab() {
    const entries = providerEntries();
    ensureScanProvider(entries);
    const configured = entries.filter((entry) => scanDirsList(entry.id).length > 0);
    const total = configured.reduce((sum, entry) => sum + scanDirsList(entry.id).length, 0);
    return html`
      <div class="stack" style="gap:16px">
        <section class="card">
          <div class="card-head">
            <div>
              <div class="card-title">${icon('plus', 17)}<span>${t('添加检测目录')}</span></div>
              <div class="card-sub">${t('未配置 PATH、GOROOT、JAVA_HOME 等环境变量时，也会扫描这些目录来发现工具链。')}</div>
            </div>
          </div>
          <div class="card-body stack" style="gap:10px">
            ${entries.length === 0
              ? infoBanner(t('未获取到工具链提供者列表。'), 'info', 'folder')
              : html`
                <div class="input-group" style="flex-wrap:wrap">
                  <select class="select" data-scan-provider aria-label="${t('选择工具链')}" style="flex:0 1 220px">
                    ${entries.map((entry) => html`<option value="${entry.id}" ${entry.id === scanProvider ? 'selected' : ''}>${t('{name}（{id}）', { name: entry.name, id: entry.id })}</option>`)}
                  </select>
                  <input class="input" data-scan-input type="text" placeholder="${scanInputPlaceholder(scanProvider)}" autocomplete="off" spellcheck="false">
                  <button class="btn btn-ghost" type="button" data-action="browse-scan-dir">${icon('folder', 15)}<span>${t('选择目录…')}</span></button>
                  <button class="btn btn-primary" type="button" data-action="add-scan-dir">${icon('plus', 15)}<span>${t('添加')}</span></button>
                </div>
                <div class="field-desc">${t('目录必须存在且为绝对路径，每个工具链最多 50 个；保存后自动去重。')}</div>`}
          </div>
        </section>
        <section class="card">
          <div class="card-head">
            <div>
              <div class="card-title">${icon('folder', 17)}<span>${t('已配置的检测目录')}</span><span class="count-pill">${total}</span></div>
              <div class="card-sub">${t('仅列出已配置目录的工具链；也可在命令行使用')} <span class="mono">lambda settings scan-dir</span> ${t('管理。')}</div>
            </div>
          </div>
          <div class="card-body stack" style="gap:12px">
            ${entries.length === 0
              ? infoBanner(t('未获取到工具链提供者列表。'), 'info', 'folder')
              : configured.length === 0
                ? infoBanner(t('尚未为任何工具链配置手动检测目录。'), 'info', 'folder')
                : configured.map((entry) => {
                  const dirs = scanDirsList(entry.id);
                  return html`
                    <div class="stack" style="gap:6px">
                      <div class="row" style="gap:8px;align-items:baseline">
                        <strong>${entry.name}</strong>
                        <span class="muted mono" style="font-size:12px">${entry.id}</span>
                        <span class="muted" style="font-size:12px">${t('{n} 个目录', { n: dirs.length })}</span>
                      </div>
                      <div class="root-list" style="margin-bottom:0">
                        ${dirs.map((dir, idx) => html`
                          <div class="root-row">
                            <span class="root-path">${dir}</span>
                            <button class="icon-btn" type="button" data-scan-remove="${entry.id}" data-scan-index="${idx}" title="${t('移除目录')}" aria-label="${t('移除 {name} 检测目录 {path}', { name: entry.name, path: dir })}">${icon('trash', 15)}</button>
                          </div>`)}
                      </div>
                    </div>`;
                })}
          </div>
        </section>
      </div>`;
  }

  function renderThemeCard() {
    const themeMode = typeof ctx.getThemeMode === 'function' ? ctx.getThemeMode() : ctx.getTheme();
    const localeMode = getLocaleMode();
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('sun', 17)}<span>${t('主题与语言')}</span></div>
            <div class="card-sub">${t('主题默认跟随系统，界面语言可随时切换。')}</div>
          </div>
        </div>
        <div class="card-body stack" style="gap:14px">
          <div>
            <div class="field-label" style="margin-bottom:8px">${t('外观主题')}</div>
            <div class="segmented" role="group" aria-label="${t('外观主题')}">
              <button type="button" class="${themeMode === 'system' ? 'active' : ''}" data-theme-set="system">${icon('monitor', 14)} ${t('跟随系统')}</button>
              <button type="button" class="${themeMode === 'dark' ? 'active' : ''}" data-theme-set="dark">${icon('moon', 14)} ${t('深色')}</button>
              <button type="button" class="${themeMode === 'light' ? 'active' : ''}" data-theme-set="light">${icon('sun', 14)} ${t('浅色')}</button>
            </div>
          </div>
          <div>
            <div class="field-label" style="margin-bottom:8px">${t('界面语言')}</div>
            <div class="segmented" role="group" aria-label="${t('界面语言')}">
              <button type="button" class="${localeMode === 'system' ? 'active' : ''}" data-locale-set="system">${t('跟随系统')}</button>
              <button type="button" class="${localeMode === 'zh-CN' ? 'active' : ''}" data-locale-set="zh-CN">简体中文</button>
              <button type="button" class="${localeMode === 'en' ? 'active' : ''}" data-locale-set="en">English</button>
            </div>
          </div>
        </div>
      </section>`;
  }

  function renderInterfaceCard() {
    const density = typeof ctx.getDensity === 'function' ? ctx.getDensity() : 'comfortable';
    const motion = typeof ctx.getMotion === 'function' ? ctx.getMotion() : 'full';
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('overview', 17)}<span>${t('界面与动效')}</span></div>
            <div class="card-sub">${t('调整界面密度与动画效果，设置会立即生效并保存到本地。')}</div>
          </div>
        </div>
        <div class="card-body stack" style="gap:14px">
          <div>
            <div class="field-label" style="margin-bottom:8px">${t('界面密度')}</div>
            <div class="segmented" role="group" aria-label="${t('界面密度')}">
              <button type="button" class="${density === 'comfortable' ? 'active' : ''}" data-density-set="comfortable">${t('舒适')}</button>
              <button type="button" class="${density === 'compact' ? 'active' : ''}" data-density-set="compact">${t('紧凑')}</button>
            </div>
            <div class="field-desc" style="margin-top:8px">${t('紧凑模式会缩小间距、控件高度与表格行高，适合小屏幕或高信息密度。')}</div>
          </div>
          <div>
            <div class="field-label" style="margin-bottom:8px">${t('动效')}</div>
            <div class="segmented" role="group" aria-label="${t('动效')}">
              <button type="button" class="${motion === 'full' ? 'active' : ''}" data-motion-set="full">${t('标准')}</button>
              <button type="button" class="${motion === 'reduced' ? 'active' : ''}" data-motion-set="reduced">${t('减弱动效')}</button>
            </div>
            <div class="field-desc" style="margin-top:8px">${t('减弱动效会停用页面切换、悬停与进度动画。')}</div>
          </div>
        </div>
      </section>`;
  }

  function renderAccentCard() {
    const rawAccent = typeof ctx.getAccent === 'function' ? ctx.getAccent() : 'cobalt';
    const current = parseAccent(rawAccent);
    const customHex = current.custom ? current.color : '#5875ff';
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('eye', 17)}<span>${t('强调色')}</span></div>
            <div class="card-sub">${t('强调色用于按钮、链接、选中状态与进度指示，自定义颜色会随深浅主题自动调整明暗。')}</div>
          </div>
          ${badge(current.custom ? t('自定义 {color}', { color: current.color }) : t(current.label), 'brand')}
        </div>
        <div class="card-body stack" style="gap:14px">
          <div class="swatch-grid" role="group" aria-label="${t('强调色预设')}">
            ${ACCENT_PRESETS.map((preset) => {
              const active = !current.custom && current.id === preset.id;
              return html`
                <button type="button" class="swatch ${active ? 'active' : ''}" data-accent-set="${preset.id}" aria-pressed="${active ? 'true' : 'false'}">
                  <span class="swatch-dot" style="background:${preset.color}"></span>
                  <span>${t(preset.label)}</span>
                </button>`;
            })}
          </div>
          <div class="accent-custom">
            <span class="field-label" style="margin:0">${t('自定义颜色')}</span>
            <input class="color-input" type="color" data-accent-custom-color value="${customHex}" aria-label="${t('选择自定义强调色')}">
            <input class="input input-sm color-hex" type="text" data-accent-custom-hex value="${current.custom ? current.color : ''}" placeholder="#5875ff" maxlength="7" autocomplete="off" spellcheck="false" aria-label="${t('自定义强调色十六进制值')}">
            <button class="btn btn-ghost btn-sm" type="button" data-action="apply-custom-accent">${t('应用')}</button>
          </div>
          <div class="field-desc">${t('可选择预设强调色，或输入十六进制颜色（例如 #22c55e）。')}</div>
        </div>
      </section>`;
  }

  function selectedClearCategories() {
    return CLEAR_CATEGORIES.map((cat) => cat.id).filter((id) => selectedClear.has(id));
  }

  function renderCleanupTab() {
    const paths = settings?.paths || {};
    const selected = selectedClearCategories();
    return html`
      <div class="stack" style="gap:16px">
        <section class="card">
          <div class="card-head">
            <div>
              <div class="card-title">${icon('trash', 17)}<span>${t('数据清空')}</span>${badge(t('不可恢复'), 'danger', 'alert')}</div>
              <div class="card-sub">${t('选择要永久清空的本地数据类别，生成方案并预览确认后才会执行。')}</div>
            </div>
            <label class="ack-check"><input type="checkbox" data-clear-all ${selected.length === CLEAR_CATEGORIES.length ? 'checked' : ''}><span>${t('全选')}</span></label>
          </div>
          <div class="card-body stack" style="gap:12px">
            ${infoBanner(t('清空操作会从磁盘永久删除所选数据且无法恢复；受管工具链、激活环境与配置文件不受影响。'), 'danger', 'alert')}
            <div class="stack" style="gap:8px">
              ${CLEAR_CATEGORIES.map((cat) => {
                const checked = selectedClear.has(cat.id);
                const path = cat.pathKey ? paths[cat.pathKey] : '';
                return html`
                  <label class="checkbox-card cleanup-item">
                    <input type="checkbox" data-clear-cat="${cat.id}" ${checked ? 'checked' : ''}>
                    <div class="cleanup-item-body">
                      <strong>${t(cat.label)}</strong>
                      <small>${t(cat.desc)}</small>
                      ${path ? html`<div class="cleanup-path mono">${path}</div>` : ''}
                    </div>
                  </label>`;
              })}
            </div>
            <div class="row-between" style="flex-wrap:wrap;gap:10px">
              <span class="muted" style="font-size:12.5px" data-clear-count>${t('已选择 {n} 项', { n: selected.length })}</span>
              <button class="btn btn-danger" type="button" data-action="plan-clear-data" ${selected.length === 0 ? 'disabled' : ''}>
                ${icon('trash', 15)}<span>${t('生成清空方案')}</span>
              </button>
            </div>
          </div>
        </section>
      </div>`;
  }

  function renderAppearanceTab() {
    return html`
      <div class="stack" style="gap:16px">
        <div class="grid grid-2">${renderThemeCard()}${renderInterfaceCard()}</div>
        ${renderAccentCard()}
      </div>`;
  }

  function renderEnvironmentCard() {
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('terminal', 17)}<span>${t('环境变量')}</span></div>
            <div class="card-sub">${t('便携模式与测试环境可通过环境变量控制。')}</div>
          </div>
        </div>
        <div class="card-body stack" style="gap:10px;font-size:13px;line-height:1.7">
          <div><span class="mono">LAMBDA_HOME</span>${t('：')}${t('便携模式，固定使用')} <span class="mono">&lt;root&gt;/{config,data,cache}</span>${t('。')}</div>
          <div><span class="mono">LAMBDA_USER_HOME</span>${t('：')}${t('覆盖用户主目录，便于测试或隔离环境。')}</div>
          <div class="field-desc">${t('修改数据目录后立即生效，其他已打开窗口刷新后同步。')}</div>
        </div>
      </section>`;
  }

  function renderUpdateCard() {
    const currentVersion = formatVersion(info?.version || 'dev');
    const upd = updateInfo;
    let body;
    if (upd?.devBuild) {
      body = infoBanner(t('当前为开发版本，不参与自动更新检查。'), 'info', 'info');
    } else if (upd?.updateAvailable) {
      body = html`
        <div class="row-between" style="flex-wrap:wrap;gap:10px">
          <div class="row" style="gap:8px;flex-wrap:wrap">
            ${badge(t('发现新版本 {version}', { version: formatVersion(upd.latestVersion) }), 'brand', 'download')}
            <span class="muted" style="font-size:12.5px">${t('当前版本 {version}', { version: currentVersion })}</span>
            ${upd.publishedAt ? html`<span class="muted" style="font-size:12.5px">· ${t('发布于 {time}', { time: formatTime(upd.publishedAt) })}</span>` : ''}
          </div>
          <button class="btn btn-primary btn-sm" type="button" data-action="apply-update">${icon('download', 14)}<span>${t('下载并更新')}</span></button>
        </div>
        ${upd.releaseNotes ? html`<div class="update-notes">${renderMarkdown(upd.releaseNotes)}</div>` : ''}
        <div class="field-desc">${t('下载完成后会自动重启应用；支持系统代理与 GitHub 镜像加速。')}</div>`;
    } else if (upd?.checkedAt) {
      body = html`
        <div class="row" style="gap:10px;flex-wrap:wrap">
          ${badge(t('已是最新版本'), 'ok', 'check')}
          <span class="muted" style="font-size:12.5px">${t('当前版本 {version}', { version: currentVersion })}</span>
          <span class="muted" style="font-size:12.5px">· ${t('上次检查：{time}', { time: formatTime(upd.checkedAt, true) })}</span>
        </div>`;
    } else {
      body = html`
        <div class="row" style="gap:10px;flex-wrap:wrap">
          <span class="muted" style="font-size:12.5px">${t('当前版本 {version}', { version: currentVersion })}</span>
          <span class="muted" style="font-size:12.5px">· ${t('尚未检查更新')}</span>
        </div>`;
    }
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('refresh', 17)}<span>${t('软件更新')}</span></div>
            <div class="card-sub">${t('定期自动检查新版本，下载校验后自动替换并重启。')}</div>
          </div>
          <button class="btn btn-ghost btn-sm" type="button" data-action="check-update" ${checkingUpdate ? 'disabled' : ''}>
            ${checkingUpdate
              ? html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>${t('检查中…')}</span>`
              : html`${icon('refresh', 14)}<span>${t('检查更新')}</span>`}
          </button>
        </div>
        <div class="card-body stack" style="gap:12px">${body}</div>
      </section>`;
  }

  function renderAboutHeroCard() {
    return html`
      <section class="card">
        <div class="card-body stack" style="gap:14px">
          <div class="about-logo" style="margin-bottom:0">
            <img class="brand-mark" src="./logo.png" alt="" aria-hidden="true" draggable="false">
            <div>
              <h3>${t(info?.name || 'Lambda')}</h3>
              <p>${t('工具链管理器 · 检测、安装、配置与清理')}</p>
            </div>
          </div>
          <p class="about-intro">${t('Lambda 是一个开源的本地工具链管理器，用于统一检测、安装、升级、切换与清理 Go、Rust、Node.js、Java、Python、.NET、C/C++ 等语言工具链，以及 Maven、Gradle、CMake 等构建工具和 Git 相关工具。内置镜像配置、依赖清理、缓存迁移、健康诊断与配置快照，让开发环境保持清晰可控。')}</p>
          <div class="about-links">
            <a class="repo-link" href="https://github.com/jeanhua/lambda" data-external-url="https://github.com/jeanhua/lambda" rel="noopener noreferrer">${githubIcon(16)}<span>github.com/jeanhua/lambda</span></a>
            <span class="muted" style="font-size:12.5px">${t('欢迎前往 GitHub 查看源码、反馈问题或参与贡献。')}</span>
          </div>
        </div>
      </section>`;
  }

  function renderAboutInfoCard() {
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('info', 17)}<span>${t('版本与构建信息')}</span></div>
            <div class="card-sub">${t('当前应用的版本、运行环境与开源许可信息。')}</div>
          </div>
        </div>
        <div class="card-body">
          <div class="about-grid">
            <div class="about-item"><div class="k">${t('版本')}</div><div class="v">${formatVersion(info?.version || 'dev')}</div></div>
            <div class="about-item"><div class="k">${t('应用标识')}</div><div class="v mono">${info?.identifier || 'cn.jeanhua.lambda'}</div></div>
            <div class="about-item"><div class="k">${t('运行环境')}</div><div class="v">${info?.goVersion || '—'} · ${info?.os || '—'}/${info?.arch || '—'}</div></div>
            <div class="about-item"><div class="k">${t('构建提交')}</div><div class="v mono">${info?.commit || '—'}</div></div>
            <div class="about-item"><div class="k">${t('构建时间')}</div><div class="v">${info?.buildDate ? formatTime(info.buildDate, true) : '—'}</div></div>
            <div class="about-item"><div class="k">${t('开源许可证')}</div><div class="v">Apache License 2.0</div></div>
          </div>
        </div>
      </section>`;
  }

  function renderAboutTab() {
    return html`
      <div class="stack" style="gap:16px">
        ${renderAboutHeroCard()}
        ${renderUpdateCard()}
        <div class="grid grid-2">${renderAboutInfoCard()}${renderEnvironmentCard()}</div>
      </div>`;
  }

  function renderTabsBar() {
    const configured = providerEntries().filter((entry) => scanDirsList(entry.id).length > 0).length;
    return html`
      <div class="row-between" style="gap:12px">
        <div class="tabs grow" role="tablist" aria-label="${t('设置分类')}">
          ${TABS.map((tab) => html`
            <button class="tab ${activeTab === tab.id ? 'active' : ''}" type="button" role="tab" aria-selected="${activeTab === tab.id ? 'true' : 'false'}" data-settings-tab="${tab.id}">
              ${icon(tab.icon, 15)}<span>${t(tab.label)}</span>
              ${tab.id === 'scan' && configured > 0 ? html`<span class="count-pill">${configured}</span>` : ''}
            </button>`)}
        </div>
        <button class="btn btn-ghost btn-sm" type="button" data-action="reload" title="${t('重新加载设置')}">${icon('refresh', 14)}<span>${t('刷新')}</span></button>
      </div>`;
  }

  function renderActiveTab() {
    if (activeTab === 'datadir') {
      return html`<div class="stack" style="gap:16px">${renderDataDirCard()}${renderPathsCard()}</div>`;
    }
    if (activeTab === 'scan') return renderScanDirsTab();
    if (activeTab === 'cleanup') return renderCleanupTab();
    if (activeTab === 'appearance') return renderAppearanceTab();
    if (activeTab === 'about') return renderAboutTab();
    return renderRootsCard();
  }

  function renderAll() {
    if (!alive) return;
    if (loading) {
      container.innerHTML = toHtml(html`${loadingBlock(t('正在加载设置…'))}`);
      return;
    }
    if (error && !settings) {
      container.innerHTML = toHtml(html`
        ${errorBanner(error, t('加载设置失败'))}
        <div class="row" style="justify-content:center"><button class="btn btn-primary" type="button" data-action="reload">${t('重试')}</button></div>`);
      return;
    }
    container.innerHTML = toHtml(html`
      <div class="stack" style="gap:16px">
        ${error ? errorBanner(error, t('部分设置加载失败')) : ''}
        ${renderTabsBar()}
        ${renderActiveTab()}
      </div>`);
  }

  function updateClearControls() {
    const count = selectedClear.size;
    const btn = container.querySelector('[data-action="plan-clear-data"]');
    if (btn instanceof HTMLButtonElement) btn.disabled = count === 0;
    const label = container.querySelector('[data-clear-count]');
    if (label) label.textContent = t('已选择 {n} 项', { n: count });
    const all = container.querySelector('[data-clear-all]');
    if (all instanceof HTMLInputElement) {
      all.checked = count === CLEAR_CATEGORIES.length;
      all.indeterminate = count > 0 && count < CLEAR_CATEGORIES.length;
    }
  }

  function addRootFromInput() {
    const input = container.querySelector('[data-new-root]');
    if (!input) return;
    const raw = input.value.trim();
    if (!raw) {
      toast(t('请输入或选择一个目录路径'), 'warning', 2400);
      input.focus();
      return;
    }
    if (rootsDraft.some((r) => sameRoot(r, raw))) {
      toast(t('该目录已在工作区列表中'), 'warning', 2400);
      return;
    }
    rootsDraft.push(raw);
    input.value = '';
    renderAll();
    const nextInput = container.querySelector('[data-new-root]');
    if (nextInput) nextInput.focus();
  }

  async function saveScanDirs(provider, nextDirs, button) {
    const label = providerName(provider) || provider;
    const work = async () => {
      const normalized = await api.setScanDirs(provider, nextDirs);
      if (!settings) return;
      const nextMap = { ...(settings.scanDirs || {}) };
      const saved = Array.isArray(normalized) ? normalized : nextDirs;
      if (saved.length > 0) nextMap[provider] = saved;
      else delete nextMap[provider];
      settings.scanDirs = nextMap;
      invalidateOverviewCache({ clearReport: false });
      toast(t('{name} 检测目录已更新', { name: label }), 'success', 2200);
      renderAll();
    };
    if (button) await runAction(button, t('保存中…'), work, { errorPrefix: t('保存检测目录失败') });
    else {
      try { await work(); } catch (err) { toastError(err, t('保存检测目录失败')); }
    }
  }

  async function addScanDir(provider, rawDir, button) {
    const dir = String(rawDir || '').trim();
    if (!dir) {
      toast(t('请输入或选择一个目录路径'), 'warning', 2400);
      return false;
    }
    const current = scanDirsList(provider);
    await saveScanDirs(provider, [...current, dir], button);
    return true;
  }

  function readCheckbox(selector, fallback = false) {
    const el = container.querySelector(selector);
    return el instanceof HTMLInputElement ? el.checked : fallback;
  }

  function selectedScanProvider() {
    const select = container.querySelector('[data-scan-provider]');
    return select instanceof HTMLSelectElement ? select.value : scanProvider;
  }

  container.addEventListener('click', async (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;

    const mdLink = target.closest('.update-notes a[data-md-link]');
    if (mdLink) {
      ev.preventDefault();
      const href = mdLink.getAttribute('data-md-link') || '';
      if (href) {
        try {
          await api.openExternal(href);
        } catch (err) {
          toastError(err, t('打开链接失败'));
        }
      }
      return;
    }

    const extLink = target.closest('[data-external-url]');
    if (extLink) {
      ev.preventDefault();
      const url = extLink.getAttribute('data-external-url') || '';
      if (url) {
        try {
          await api.openExternal(url);
        } catch (err) {
          toastError(err, t('打开链接失败'));
        }
      }
      return;
    }

    const copyBtn = target.closest('[data-copy-text]');
    if (copyBtn) {
      await copyWithToast(copyBtn.getAttribute('data-copy-text') || '', t('已复制路径'));
      return;
    }

    const tabBtn = target.closest('[data-settings-tab]');
    if (tabBtn) {
      const next = tabBtn.getAttribute('data-settings-tab') || '';
      if (TAB_IDS.has(next) && next !== activeTab) {
        activeTab = next;
        renderAll();
      }
      return;
    }

    const scanRemoveBtn = target.closest('[data-scan-remove]');
    if (scanRemoveBtn) {
      const provider = scanRemoveBtn.getAttribute('data-scan-remove') || '';
      const idx = Number(scanRemoveBtn.getAttribute('data-scan-index'));
      const current = scanDirsList(provider);
      if (provider && Number.isInteger(idx) && idx >= 0 && idx < current.length) {
        const next = current.filter((_, i) => i !== idx);
        await saveScanDirs(provider, next, null);
      }
      return;
    }

    const removeBtn = target.closest('[data-remove-root]');
    if (removeBtn) {
      const idx = Number(removeBtn.getAttribute('data-remove-root'));
      if (Number.isInteger(idx) && idx >= 0 && idx < rootsDraft.length) {
        rootsDraft.splice(idx, 1);
        renderAll();
      }
      return;
    }

    const themeBtn = target.closest('[data-theme-set]');
    if (themeBtn) {
      const next = themeBtn.getAttribute('data-theme-set') || 'system';
      ctx.setTheme(next);
      renderAll();
      return;
    }

    const accentBtn = target.closest('[data-accent-set]');
    if (accentBtn) {
      const next = accentBtn.getAttribute('data-accent-set') || 'cobalt';
      if (typeof ctx.setAccent === 'function') ctx.setAccent(next);
      renderAll();
      return;
    }

    const densityBtn = target.closest('[data-density-set]');
    if (densityBtn) {
      const next = densityBtn.getAttribute('data-density-set') || 'comfortable';
      if (typeof ctx.setDensity === 'function') ctx.setDensity(next);
      renderAll();
      return;
    }

    const motionBtn = target.closest('[data-motion-set]');
    if (motionBtn) {
      const next = motionBtn.getAttribute('data-motion-set') || 'full';
      if (typeof ctx.setMotion === 'function') ctx.setMotion(next);
      renderAll();
      return;
    }

    const localeBtn = target.closest('[data-locale-set]');
    if (localeBtn) {
      const next = localeBtn.getAttribute('data-locale-set') || 'system';
      if (typeof ctx.setLocale === 'function') ctx.setLocale(next);
      return;
    }

    const actionBtn = target.closest('[data-action]');
    if (!actionBtn) return;
    const action = actionBtn.getAttribute('data-action');

    switch (action) {
      case 'reload':
        await load();
        break;
      case 'add-root':
        addRootFromInput();
        break;
      case 'browse-root':
        await runAction(actionBtn, t('选择中…'), async () => {
          const dir = await api.pickDirectory(t('选择工作区根目录'));
          if (!dir) return;
          if (rootsDraft.some((r) => sameRoot(r, dir))) {
            toast(t('该目录已在工作区列表中'), 'warning', 2400);
            return;
          }
          rootsDraft.push(dir);
          renderAll();
        }, { errorPrefix: t('选择目录失败') });
        break;
      case 'reset-roots':
        rootsDraft = [...savedRoots];
        renderAll();
        break;
      case 'save-roots': {
        const next = [...rootsDraft];
        await runAction(actionBtn, t('保存中…'), async () => {
          await api.setWorkspaceRoots(next);
          savedRoots = [...next];
          if (settings) settings.workspaceRoots = [...next];
          invalidateOverviewCache({ clearReport: false });
          toast(t('工作区根目录已保存'), 'success', 2400);
          renderAll();
        }, { errorPrefix: t('保存失败') });
        break;
      }
      case 'browse-datadir':
        await runAction(actionBtn, t('选择中…'), async () => {
          const dir = await api.pickDirectory(t('选择新的 Lambda 数据目录'));
          if (!dir) return;
          const input = container.querySelector('[data-new-datadir]');
          if (input instanceof HTMLInputElement) {
            input.value = dir;
            input.focus();
          }
        }, { errorPrefix: t('选择目录失败') });
        break;
      case 'plan-datadir': {
        const input = container.querySelector('[data-new-datadir]');
        const destination = input instanceof HTMLInputElement ? input.value.trim() : '';
        if (!destination) {
          toast(t('请输入或选择新的数据目录'), 'warning', 2400);
          if (input instanceof HTMLInputElement) input.focus();
          break;
        }
        const migrate = readCheckbox('[data-datadir-migrate]', true);
        const removeOld = migrate && readCheckbox('[data-datadir-remove-old]', false);
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planSetDataDir({ destination, migrate, removeOld });
          showPlan(plan, {
            onApplied: () => {
              setTimeout(() => { if (alive) load(); }, 1500);
            },
          });
        }, { errorPrefix: t('生成数据目录修改方案失败') });
        break;
      }
      case 'plan-clear-data': {
        const categories = selectedClearCategories();
        if (categories.length === 0) {
          toast(t('请至少选择一个要清空的数据类别'), 'warning', 2400);
          break;
        }
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planClearData({ categories });
          showPlan(plan, {
            onApplied: () => {
              selectedClear.clear();
              invalidateOverviewCache({ clearReport: true });
              setTimeout(() => { if (alive) load(); }, 1500);
            },
          });
        }, { errorPrefix: t('生成清空数据方案失败') });
        break;
      }
      case 'apply-custom-accent': {
        const input = container.querySelector('[data-accent-custom-hex]');
        const raw = input instanceof HTMLInputElement ? input.value.trim() : '';
        const hex = normalizeHexColor(raw);
        if (!hex) {
          toast(t('请输入有效的十六进制颜色，例如 #5875ff'), 'warning', 2600);
          if (input instanceof HTMLInputElement) input.focus();
          break;
        }
        if (typeof ctx.setAccent === 'function') ctx.setAccent(hex);
        renderAll();
        break;
      }
      case 'browse-scan-dir': {
        const provider = selectedScanProvider();
        if (!provider) break;
        await runAction(actionBtn, t('选择中…'), async () => {
          const dir = await api.pickDirectory(t('选择 {name} 检测目录', { name: providerName(provider) || provider }));
          if (!dir) return;
          await addScanDir(provider, dir, null);
        }, { errorPrefix: t('选择目录失败') });
        break;
      }
      case 'add-scan-dir': {
        const provider = selectedScanProvider();
        if (!provider) break;
        const input = container.querySelector('[data-scan-input]');
        const raw = input instanceof HTMLInputElement ? input.value.trim() : '';
        if (!raw) {
          toast(t('请输入或选择一个目录路径'), 'warning', 2400);
          if (input instanceof HTMLInputElement) input.focus();
          break;
        }
        scanProvider = provider;
        await addScanDir(provider, raw, actionBtn);
        break;
      }
      case 'check-update':
        checkingUpdate = true;
        renderAll();
        try {
          const next = await api.checkAppUpdate();
          if (!alive) break;
          updateInfo = next;
          ctx.state.updateInfo = next;
          if (next?.devBuild) toast(t('当前为开发版本，不参与自动更新检查。'), 'info', 2600);
          else if (!next?.updateAvailable) toast(t('已是最新版本'), 'success', 2200);
        } catch (err) {
          toastError(err, t('检查更新失败'));
        } finally {
          checkingUpdate = false;
          if (alive) renderAll();
        }
        break;
      case 'apply-update':
        await runAction(actionBtn, t('生成方案中…'), async () => {
          const plan = await api.planAppUpdate();
          showPlan(plan);
        }, { errorPrefix: t('生成更新方案失败') });
        break;
      default:
        break;
    }
  });

  container.addEventListener('input', (ev) => {
    const target = ev.target;
    if (target instanceof HTMLInputElement && target.matches('[data-accent-custom-color]')) {
      const hex = normalizeHexColor(target.value);
      if (hex && typeof ctx.setAccent === 'function') {
        ctx.setAccent(hex);
        const hexInput = container.querySelector('[data-accent-custom-hex]');
        if (hexInput instanceof HTMLInputElement) hexInput.value = hex;
      }
    }
  });

  container.addEventListener('change', (ev) => {
    const target = ev.target;
    if (target instanceof HTMLInputElement && target.matches('[data-clear-all]')) {
      if (target.checked) {
        for (const cat of CLEAR_CATEGORIES) selectedClear.add(cat.id);
      } else {
        selectedClear.clear();
      }
      for (const box of container.querySelectorAll('[data-clear-cat]')) {
        if (box instanceof HTMLInputElement) {
          box.checked = selectedClear.has(box.getAttribute('data-clear-cat') || '');
        }
      }
      updateClearControls();
      return;
    }
    if (target instanceof HTMLInputElement && target.matches('[data-clear-cat]')) {
      const id = target.getAttribute('data-clear-cat') || '';
      if (target.checked) selectedClear.add(id);
      else selectedClear.delete(id);
      updateClearControls();
      return;
    }
    if (target instanceof HTMLInputElement && target.matches('[data-accent-custom-color]')) {
      const hex = normalizeHexColor(target.value);
      if (hex && typeof ctx.setAccent === 'function') ctx.setAccent(hex);
      renderAll();
      return;
    }
    if (target instanceof HTMLInputElement && target.matches('[data-accent-custom-hex]')) {
      const hex = normalizeHexColor(target.value.trim());
      if (!hex) {
        toast(t('请输入有效的十六进制颜色，例如 #5875ff'), 'warning', 2600);
        target.focus();
        return;
      }
      if (typeof ctx.setAccent === 'function') ctx.setAccent(hex);
      renderAll();
      return;
    }
    if (target instanceof HTMLInputElement && target.matches('[data-datadir-migrate]')) {
      const removeOld = container.querySelector('[data-datadir-remove-old]');
      if (removeOld instanceof HTMLInputElement) {
        removeOld.disabled = !target.checked;
        if (!target.checked) removeOld.checked = false;
      }
      return;
    }
    if (target instanceof HTMLSelectElement && target.matches('[data-scan-provider]')) {
      scanProvider = target.value;
      const input = container.querySelector('[data-scan-input]');
      if (input instanceof HTMLInputElement) {
        input.placeholder = scanInputPlaceholder(scanProvider);
      }
    }
  });

  container.addEventListener('keydown', (ev) => {
    const target = ev.target;
    if (ev.key === 'Enter' && target instanceof HTMLInputElement) {
      if (target.matches('[data-new-root]')) {
        ev.preventDefault();
        addRootFromInput();
        return;
      }
      if (target.matches('[data-scan-input]')) {
        ev.preventDefault();
        const provider = selectedScanProvider();
        if (provider) {
          scanProvider = provider;
          addScanDir(provider, target.value, null);
        }
        return;
      }
      if (target.matches('[data-new-datadir]')) {
        ev.preventDefault();
        const btn = container.querySelector('[data-action="plan-datadir"]');
        if (btn instanceof HTMLButtonElement) btn.click();
        return;
      }
      if (target.matches('[data-accent-custom-hex]')) {
        ev.preventDefault();
        const btn = container.querySelector('[data-action="apply-custom-accent"]');
        if (btn instanceof HTMLButtonElement) btn.click();
      }
    }
  });

  await load();

  return () => {
    alive = false;
    offUpdate();
  };
}
