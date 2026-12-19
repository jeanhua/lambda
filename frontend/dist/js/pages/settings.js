// Settings page: tabbed sections for workspace roots, data directory,
// manually scanned toolchain directories, appearance, environment and about.

import { html, toHtml } from '../html.js';
import { icon } from '../icons.js';
import { api, errorText } from '../api.js';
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
import { formatTime, providerName } from '../format.js';
import { showPlan } from '../plans.js';
import { invalidateOverviewCache } from './overview.js';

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

const TABS = [
  { id: 'workspace', label: '工作区', icon: 'folder' },
  { id: 'datadir', label: '数据目录', icon: 'deps' },
  { id: 'scan', label: '检测目录', icon: 'search' },
  { id: 'about', label: '外观与关于', icon: 'info' },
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
      const [set, inf, provs] = await Promise.all([
        api.getSettings(),
        api.getInfo().catch(() => info),
        api.listProviders().catch(() => []),
      ]);
      if (!alive) return;
      settings = set;
      providers = Array.isArray(provs) ? provs : [];
      if (inf) {
        info = inf;
        ctx.state.info = inf;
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
        entries.push({ id: p.id, name: p.name || providerName(p.id) || p.id });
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
              <td>${label}</td>
              <td>
                <div class="row" style="gap:6px;flex-wrap:nowrap">
                  <span class="cell-path grow">${paths[key] || '—'}</span>
                  ${paths[key] ? html`<button class="icon-btn btn-sm" type="button" data-copy-text="${paths[key]}" title="复制路径" aria-label="复制 ${label} 路径">${icon('copy', 14)}</button>` : ''}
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
            <div class="card-title">${icon('folder', 17)}<span>工作区根目录</span><span class="count-pill">${rootsDraft.length}</span></div>
            <div class="card-sub">项目产物扫描仅在下列目录内进行：node_modules、Rust target、CMake build、Gradle/Maven target 等；清理前仍需逐项确认方案。</div>
          </div>
          <div class="row">
            ${dirty ? badge('有未保存的更改', 'warning') : ''}
            <button class="btn btn-ghost btn-sm" type="button" data-action="reset-roots" ${dirty ? '' : 'disabled'}>重置</button>
            <button class="btn btn-primary btn-sm" type="button" data-action="save-roots" ${dirty ? '' : 'disabled'}>${icon('save', 14)}<span>保存更改</span></button>
          </div>
        </div>
        <div class="card-body stack" style="gap:12px">
          ${rootsDraft.length > 0
            ? html`
              <div class="root-list">
                ${rootsDraft.map((root, idx) => html`
                  <div class="root-row">
                    <span class="root-path">${root}</span>
                    <button class="icon-btn" type="button" data-remove-root="${idx}" title="移除目录" aria-label="移除 ${root}">${icon('trash', 15)}</button>
                  </div>`)}
              </div>`
            : infoBanner('尚未配置工作区根目录。添加后即可在“依赖与空间”页发现并清理项目内的 node_modules、target、build 等产物。', 'info', 'folder')}
          <div class="input-group">
            <input class="input" data-new-root type="text" placeholder="输入目录绝对路径，例如 D:\\projects 或 /home/me/code" autocomplete="off" spellcheck="false">
            <button class="btn btn-ghost" type="button" data-action="browse-root">${icon('folder', 15)}<span>选择目录…</span></button>
            <button class="btn btn-soft" type="button" data-action="add-root">${icon('plus', 15)}<span>添加</span></button>
          </div>
          <div class="field-desc">按 Enter 也可添加。目录必须存在且为绝对路径；Lambda 不会自动扫描整个磁盘，也不会修改工作区之外的项目文件。</div>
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
      ? badge('便携模式（LAMBDA_HOME）', 'muted', 'folder')
      : (custom ? badge('自定义目录', 'info', 'folder') : badge('默认目录', 'muted', 'folder'));
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('deps', 17)}<span>数据目录</span>${badgeHtml}</div>
            <div class="card-sub">受管工具链、下载缓存、状态文件、任务记录与隔离区都位于数据目录下。修改后可选择自动迁移现有数据，迁移方案会先预览再执行。</div>
          </div>
        </div>
        <div class="card-body stack" style="gap:14px">
          ${portable
            ? infoBanner('当前由环境变量 LAMBDA_HOME 启用便携模式，数据目录固定在便携根目录内；如需自定义数据目录，请先移除 LAMBDA_HOME 环境变量后重启 Lambda。', 'info', 'folder')
            : html`
              <div class="stack" style="gap:8px">
                <div class="field-label">修改数据目录</div>
                <div class="input-group">
                  <input class="input" data-new-datadir type="text" placeholder="${defaultDir || currentDir || '输入新的数据目录绝对路径'}" autocomplete="off" spellcheck="false">
                  <button class="btn btn-ghost" type="button" data-action="browse-datadir">${icon('folder', 15)}<span>选择目录…</span></button>
                </div>
                <div class="row" style="gap:16px;flex-wrap:wrap">
                  <label class="ack-check"><input type="checkbox" data-datadir-migrate checked><span>迁移现有数据到新目录（推荐）</span></label>
                  <label class="ack-check"><input type="checkbox" data-datadir-remove-old><span>迁移成功后删除旧目录（不可恢复）</span></label>
                </div>
                <div class="field-desc">新目录必须为空或尚不存在，且不能与当前数据目录、配置目录、缓存目录重叠。迁移会复制数据、更新状态文件与激活环境变量，并在执行前生成可预览方案；不迁移时仅切换数据目录并初始化空目录。</div>
                <div class="row">
                  <button class="btn btn-primary btn-sm" type="button" data-action="plan-datadir">${icon('play', 14)}<span>生成修改方案</span></button>
                </div>
              </div>`}
          ${defaultDir && defaultDir !== currentDir && !portable
            ? html`<div class="field-desc">默认数据目录：<span class="mono">${defaultDir}</span>（清空输入框或直接填写默认目录可恢复默认）</div>`
            : ''}
        </div>
      </section>`;
  }

  function renderPathsCard() {
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('folder', 17)}<span>目录位置</span></div>
            <div class="card-sub">当前生效的 Lambda 配置、数据、缓存、快照与任务路径。</div>
          </div>
        </div>
        <div class="card-body flush"><div class="table-wrap">${renderPathsTable()}</div></div>
        ${settings?.platform ? html`<div class="card-foot"><span class="muted" style="font-size:12px">当前平台：${settings.platform}</span></div>` : ''}
      </section>`;
  }

  function scanDirsList(provider) {
    const dirs = settings?.scanDirs?.[provider];
    return Array.isArray(dirs) ? dirs : [];
  }

  function scanInputPlaceholder(provider) {
    const label = providerName(provider) || provider;
    return `输入 ${label} 的目录绝对路径，例如 D:\\Python312 或 /opt/go`;
  }

  function renderScanDirsTab() {
    const entries = providerEntries();
    ensureScanProvider(entries);
    const configured = entries.filter((entry) => scanDirsList(entry.id).length > 0);
    const total = configured.reduce((sum, entry) => sum + scanDirsList(entry.id).length, 0);
    const currentName = providerName(scanProvider) || scanProvider;
    return html`
      <div class="stack" style="gap:16px">
        <section class="card">
          <div class="card-head">
            <div>
              <div class="card-title">${icon('plus', 17)}<span>添加检测目录</span></div>
              <div class="card-sub">即使没有设置 PATH、GOROOT、JAVA_HOME、PYTHONHOME、DOTNET_ROOT 等环境变量，Lambda 也会扫描这里指定的目录来发现工具链。</div>
            </div>
          </div>
          <div class="card-body stack" style="gap:10px">
            ${entries.length === 0
              ? infoBanner('未获取到工具链提供者列表。', 'info', 'folder')
              : html`
                <div class="input-group" style="flex-wrap:wrap">
                  <select class="select" data-scan-provider aria-label="选择工具链" style="flex:0 1 220px">
                    ${entries.map((entry) => html`<option value="${entry.id}" ${entry.id === scanProvider ? 'selected' : ''}>${entry.name}（${entry.id}）</option>`)}
                  </select>
                  <input class="input" data-scan-input type="text" placeholder="${scanInputPlaceholder(scanProvider)}" autocomplete="off" spellcheck="false">
                  <button class="btn btn-ghost" type="button" data-action="browse-scan-dir">${icon('folder', 15)}<span>选择目录…</span></button>
                  <button class="btn btn-primary" type="button" data-action="add-scan-dir">${icon('plus', 15)}<span>添加</span></button>
                </div>
                <div class="field-desc">目录必须存在且为绝对路径，每个工具链最多 50 个，保存时会自动规范化并去重；可填写工具链根目录或其上级目录。按 Enter 也可添加，保存后重新扫描即可发现对应工具链。</div>`}
          </div>
        </section>
        <section class="card">
          <div class="card-head">
            <div>
              <div class="card-title">${icon('folder', 17)}<span>已配置的检测目录</span><span class="count-pill">${total}</span></div>
              <div class="card-sub">仅列出已配置目录的工具链；也可以在命令行使用 <span class="mono">lambda settings scan-dir</span> 管理。</div>
            </div>
          </div>
          <div class="card-body stack" style="gap:12px">
            ${entries.length === 0
              ? infoBanner('未获取到工具链提供者列表。', 'info', 'folder')
              : configured.length === 0
                ? infoBanner('尚未为任何工具链配置手动检测目录。', 'info', 'folder')
                : configured.map((entry) => {
                  const dirs = scanDirsList(entry.id);
                  return html`
                    <div class="stack" style="gap:6px">
                      <div class="row" style="gap:8px;align-items:baseline">
                        <strong>${entry.name}</strong>
                        <span class="muted mono" style="font-size:12px">${entry.id}</span>
                        <span class="muted" style="font-size:12px">${dirs.length} 个目录</span>
                      </div>
                      <div class="root-list" style="margin-bottom:0">
                        ${dirs.map((dir, idx) => html`
                          <div class="root-row">
                            <span class="root-path">${dir}</span>
                            <button class="icon-btn" type="button" data-scan-remove="${entry.id}" data-scan-index="${idx}" title="移除目录" aria-label="移除 ${entry.name} 检测目录 ${dir}">${icon('trash', 15)}</button>
                          </div>`)}
                      </div>
                    </div>`;
                })}
          </div>
        </section>
      </div>`;
  }

  function renderAppearanceCard() {
    const themeMode = typeof ctx.getThemeMode === 'function' ? ctx.getThemeMode() : ctx.getTheme();
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('sun', 17)}<span>外观主题</span></div>
            <div class="card-sub">默认跟随系统的深浅色设置；选择深色或浅色后固定使用该主题。</div>
          </div>
        </div>
        <div class="card-body">
          <div class="segmented" role="group" aria-label="外观主题">
            <button type="button" class="${themeMode === 'system' ? 'active' : ''}" data-theme-set="system">${icon('monitor', 14)} 跟随系统</button>
            <button type="button" class="${themeMode === 'dark' ? 'active' : ''}" data-theme-set="dark">${icon('moon', 14)} 深色</button>
            <button type="button" class="${themeMode === 'light' ? 'active' : ''}" data-theme-set="light">${icon('sun', 14)} 浅色</button>
          </div>
        </div>
      </section>`;
  }

  function renderEnvironmentCard() {
    return html`
      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('terminal', 17)}<span>环境变量</span></div>
            <div class="card-sub">便携模式与测试/隔离环境可通过环境变量控制。</div>
          </div>
        </div>
        <div class="card-body stack" style="gap:10px;font-size:13px;line-height:1.7">
          <div><span class="mono">LAMBDA_HOME</span>：便携模式，固定使用 <span class="mono">&lt;root&gt;/{config,data,cache}</span>。</div>
          <div><span class="mono">LAMBDA_USER_HOME</span>：覆盖用户主目录，便于测试或隔离环境。</div>
          <div class="field-desc">修改数据目录后，Lambda 会立即切换到新目录并更新受管工具链的激活路径；已打开的其他窗口刷新后生效。</div>
        </div>
      </section>`;
  }

  function renderAboutCard() {
    return html`
      <section class="card">
        <div class="card-body stack" style="gap:16px">
          <div class="about-logo">
            <img class="brand-mark" src="./logo.png" alt="" aria-hidden="true" draggable="false">
            <div>
              <h3>${info?.name || 'Lambda'}</h3>
              <p>模块化工具链管理器 · 检测、安装、配置与清理</p>
            </div>
          </div>
          <div class="about-grid">
            <div class="about-item"><div class="k">版本</div><div class="v">${info?.version || 'dev'}</div></div>
            <div class="about-item"><div class="k">应用标识</div><div class="v mono">${info?.identifier || 'cn.jeanhua.lambda'}</div></div>
            <div class="about-item"><div class="k">运行环境</div><div class="v">${info?.goVersion || '—'} · ${info?.os || '—'}/${info?.arch || '—'}</div></div>
            <div class="about-item"><div class="k">构建提交</div><div class="v mono">${info?.commit || '—'}</div></div>
            <div class="about-item"><div class="k">构建时间</div><div class="v">${info?.buildDate ? formatTime(info.buildDate, true) : '—'}</div></div>
            <div class="about-item"><div class="k">开源许可证</div><div class="v">Apache License 2.0</div></div>
          </div>
          <div class="muted" style="font-size:12.5px;line-height:1.7">
            Lambda 以 Apache License 2.0 发布。所有安装、配置修改、清理与迁移操作都会先生成方案并经你确认后执行；
            被安装的工具链由其各自许可证约束。界面完全由静态 HTML、CSS 与原生 ES 模块构成，不依赖前端框架或 Node.js 运行时。
          </div>
        </div>
      </section>`;
  }

  function renderTabsBar() {
    const configured = providerEntries().filter((entry) => scanDirsList(entry.id).length > 0).length;
    return html`
      <div class="row-between" style="gap:12px">
        <div class="tabs grow" role="tablist" aria-label="设置分类">
          ${TABS.map((tab) => html`
            <button class="tab ${activeTab === tab.id ? 'active' : ''}" type="button" role="tab" aria-selected="${activeTab === tab.id ? 'true' : 'false'}" data-settings-tab="${tab.id}">
              ${icon(tab.icon, 15)}<span>${tab.label}</span>
              ${tab.id === 'scan' && configured > 0 ? html`<span class="count-pill">${configured}</span>` : ''}
            </button>`)}
        </div>
        <button class="btn btn-ghost btn-sm" type="button" data-action="reload" title="重新加载设置">${icon('refresh', 14)}<span>刷新</span></button>
      </div>`;
  }

  function renderActiveTab() {
    if (activeTab === 'datadir') {
      return html`<div class="stack" style="gap:16px">${renderDataDirCard()}${renderPathsCard()}</div>`;
    }
    if (activeTab === 'scan') return renderScanDirsTab();
    if (activeTab === 'about') {
      return html`
        <div class="stack" style="gap:16px">
          <div class="grid grid-2">${renderAppearanceCard()}${renderEnvironmentCard()}</div>
          ${renderAboutCard()}
        </div>`;
    }
    return renderRootsCard();
  }

  function renderAll() {
    if (!alive) return;
    if (loading) {
      container.innerHTML = toHtml(html`${loadingBlock('正在加载设置…')}`);
      return;
    }
    if (error && !settings) {
      container.innerHTML = toHtml(html`
        ${errorBanner(error, '加载设置失败')}
        <div class="row" style="justify-content:center"><button class="btn btn-primary" type="button" data-action="reload">重试</button></div>`);
      return;
    }
    container.innerHTML = toHtml(html`
      <div class="stack" style="gap:16px">
        ${error ? errorBanner(error, '部分设置加载失败') : ''}
        ${renderTabsBar()}
        ${renderActiveTab()}
      </div>`);
  }

  function addRootFromInput() {
    const input = container.querySelector('[data-new-root]');
    if (!input) return;
    const raw = input.value.trim();
    if (!raw) {
      toast('请输入或选择一个目录路径', 'warning', 2400);
      input.focus();
      return;
    }
    if (rootsDraft.some((r) => sameRoot(r, raw))) {
      toast('该目录已在工作区列表中', 'warning', 2400);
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
      toast(`${label} 检测目录已更新`, 'success', 2200);
      renderAll();
    };
    if (button) await runAction(button, '保存中…', work, { errorPrefix: '保存检测目录失败' });
    else {
      try { await work(); } catch (err) { toastError(err, '保存检测目录失败'); }
    }
  }

  async function addScanDir(provider, rawDir, button) {
    const dir = String(rawDir || '').trim();
    if (!dir) {
      toast('请输入或选择一个目录路径', 'warning', 2400);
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

    const copyBtn = target.closest('[data-copy-text]');
    if (copyBtn) {
      await copyWithToast(copyBtn.getAttribute('data-copy-text') || '', '已复制路径');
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
        await runAction(actionBtn, '选择中…', async () => {
          const dir = await api.pickDirectory('选择工作区根目录');
          if (!dir) return;
          if (rootsDraft.some((r) => sameRoot(r, dir))) {
            toast('该目录已在工作区列表中', 'warning', 2400);
            return;
          }
          rootsDraft.push(dir);
          renderAll();
        }, { errorPrefix: '选择目录失败' });
        break;
      case 'reset-roots':
        rootsDraft = [...savedRoots];
        renderAll();
        break;
      case 'save-roots': {
        const next = [...rootsDraft];
        await runAction(actionBtn, '保存中…', async () => {
          await api.setWorkspaceRoots(next);
          savedRoots = [...next];
          if (settings) settings.workspaceRoots = [...next];
          invalidateOverviewCache({ clearReport: false });
          toast('工作区根目录已保存', 'success', 2400);
          renderAll();
        }, { errorPrefix: '保存失败' });
        break;
      }
      case 'browse-datadir':
        await runAction(actionBtn, '选择中…', async () => {
          const dir = await api.pickDirectory('选择新的 Lambda 数据目录');
          if (!dir) return;
          const input = container.querySelector('[data-new-datadir]');
          if (input instanceof HTMLInputElement) {
            input.value = dir;
            input.focus();
          }
        }, { errorPrefix: '选择目录失败' });
        break;
      case 'plan-datadir': {
        const input = container.querySelector('[data-new-datadir]');
        const destination = input instanceof HTMLInputElement ? input.value.trim() : '';
        if (!destination) {
          toast('请输入或选择新的数据目录', 'warning', 2400);
          if (input instanceof HTMLInputElement) input.focus();
          break;
        }
        const migrate = readCheckbox('[data-datadir-migrate]', true);
        const removeOld = migrate && readCheckbox('[data-datadir-remove-old]', false);
        await runAction(actionBtn, '生成方案中…', async () => {
          const plan = await api.planSetDataDir({ destination, migrate, removeOld });
          showPlan(plan, {
            onApplied: () => {
              setTimeout(() => { if (alive) load(); }, 1500);
            },
          });
        }, { errorPrefix: '生成数据目录修改方案失败' });
        break;
      }
      case 'browse-scan-dir': {
        const provider = selectedScanProvider();
        if (!provider) break;
        await runAction(actionBtn, '选择中…', async () => {
          const dir = await api.pickDirectory(`选择 ${providerName(provider) || provider} 检测目录`);
          if (!dir) return;
          await addScanDir(provider, dir, null);
        }, { errorPrefix: '选择目录失败' });
        break;
      }
      case 'add-scan-dir': {
        const provider = selectedScanProvider();
        if (!provider) break;
        const input = container.querySelector('[data-scan-input]');
        const raw = input instanceof HTMLInputElement ? input.value.trim() : '';
        if (!raw) {
          toast('请输入或选择一个目录路径', 'warning', 2400);
          if (input instanceof HTMLInputElement) input.focus();
          break;
        }
        scanProvider = provider;
        await addScanDir(provider, raw, actionBtn);
        break;
      }
      default:
        break;
    }
  });

  container.addEventListener('change', (ev) => {
    const target = ev.target;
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
      }
    }
  });

  await load();

  return () => { alive = false; };
}
