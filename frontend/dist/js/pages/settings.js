// Settings & about page: workspace roots, data directories, appearance and
// application/build metadata.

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
} from '../ui.js';
import { formatTime } from '../format.js';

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

export async function render(container, ctx) {
  let settings = null;
  let info = ctx.state.info || null;
  let loading = true;
  let error = '';
  let rootsDraft = [];
  let savedRoots = [];
  let alive = true;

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
      const [set, inf] = await Promise.all([
        api.getSettings(),
        api.getInfo().catch(() => info),
      ]);
      if (!alive) return;
      settings = set;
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

  function renderAboutCard() {
    const themeMode = typeof ctx.getThemeMode === 'function' ? ctx.getThemeMode() : ctx.getTheme();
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
          <div>
            <div class="field-label" style="margin-bottom:6px">外观主题</div>
            <div class="segmented" role="group" aria-label="外观主题">
              <button type="button" class="${themeMode === 'system' ? 'active' : ''}" data-theme-set="system">${icon('monitor', 14)} 跟随系统</button>
              <button type="button" class="${themeMode === 'dark' ? 'active' : ''}" data-theme-set="dark">${icon('moon', 14)} 深色</button>
              <button type="button" class="${themeMode === 'light' ? 'active' : ''}" data-theme-set="light">${icon('sun', 14)} 浅色</button>
            </div>
            <div class="field-desc">默认跟随系统的深浅色设置；选择深色或浅色后固定使用该主题。</div>
          </div>
          <div class="muted" style="font-size:12.5px;line-height:1.7">
            Lambda 以 Apache License 2.0 发布。所有安装、配置修改、清理与迁移操作都会先生成方案并经你确认后执行；
            被安装的工具链由其各自许可证约束。界面完全由静态 HTML、CSS 与原生 ES 模块构成，不依赖前端框架或 Node.js 运行时。
          </div>
        </div>
      </section>`;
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
      ${error ? errorBanner(error, '部分设置加载失败') : ''}
      ${renderRootsCard()}
      <div class="grid grid-2">
        <section class="card">
          <div class="card-head">
            <div>
              <div class="card-title">${icon('deps', 17)}<span>数据目录</span></div>
              <div class="card-sub">可通过环境变量 LAMBDA_HOME 指定便携数据根目录；测试与高级用户可用 LAMBDA_USER_HOME 覆盖用户配置目录。</div>
            </div>
            <button class="btn btn-ghost btn-sm" type="button" data-action="reload">${icon('refresh', 14)}<span>刷新</span></button>
          </div>
          <div class="card-body flush">
            <div class="table-wrap">${renderPathsTable()}</div>
          </div>
          ${settings?.platform ? html`<div class="card-foot"><span class="muted" style="font-size:12px">当前平台：${settings.platform}</span></div>` : ''}
        </section>
        ${renderAboutCard()}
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

  container.addEventListener('click', async (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;

    const copyBtn = target.closest('[data-copy-text]');
    if (copyBtn) {
      await copyWithToast(copyBtn.getAttribute('data-copy-text') || '', '已复制路径');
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
          toast('工作区根目录已保存', 'success', 2400);
          renderAll();
        }, { errorPrefix: '保存失败' });
        break;
      }
      default:
        break;
    }
  });

  container.addEventListener('keydown', (ev) => {
    const target = ev.target;
    if (ev.key === 'Enter' && target instanceof HTMLInputElement && target.matches('[data-new-root]')) {
      ev.preventDefault();
      addRootFromInput();
    }
  });

  await load();

  return () => { alive = false; };
}

