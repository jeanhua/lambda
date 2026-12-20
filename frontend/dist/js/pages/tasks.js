// Tasks & logs page: persisted task history merged with live progress and
// log events; supports cancel, plan reopening and log refresh.

import { html, toHtml } from '../html.js';
import { icon } from '../icons.js';
import { api, errorText, rawErrorText } from '../api.js';
import {
  badge,
  copyWithToast,
  emptyState,
  errorBanner,
  progressBar,
  toast,
  toastError,
} from '../ui.js';
import { reopenPlan } from '../plans.js';
import {
  formatTime,
  operationLabel,
  providerName,
  statusLabel,
  statusTone,
  translateLogLine,
} from '../format.js';
import {
  getTaskEntry,
  initTaskTracker,
  loadTaskDetail,
  snapshotTasks,
  subscribeTasks,
} from '../taskstore.js';
import { t } from '../i18n.js';

const ACTIVE = new Set(['pending', 'running']);

function logLineHtml(line) {
  const raw = String(line ?? '');
  let cls = '';
  if (/\[(ERROR|FATAL)\]/.test(raw)) cls = 'lvl-error';
  else if (/\[(WARN|WARNING)\]/.test(raw)) cls = 'lvl-warn';
  else if (/\[(INFO|DEBUG|TRACE)\]/i.test(raw)) cls = 'lvl-info';
  return html`<span class="log-line ${cls}">${translateLogLine(raw)}</span>`;
}

export async function render(container, ctx) {
  let selectedId = '';
  let filter = 'all';
  let alive = true;
  let offSub = () => {};
  let rafId = 0;
  let loadingDetailFor = '';
  let attempted = new Set();
  let failedDetail = new Set();

  await initTaskTracker();

  const initialTasks = snapshotTasks();
  if (ctx.param) {
    selectedId = ctx.param;
  } else if (initialTasks.length > 0) {
    selectedId = initialTasks[0].task.id;
  }

  container.innerHTML = toHtml(html`
    <div class="split">
      <aside class="card">
        <div class="card-head">
          <div class="card-title">${icon('tasks', 17)}<span>${t('任务记录')}</span><span class="count-pill" data-task-count>0</span></div>
        </div>
        <div class="card-body" style="padding:8px 10px;border-bottom:1px solid var(--border)">
          <div class="row" style="gap:4px" data-task-filters></div>
        </div>
        <div class="task-list" data-task-list></div>
      </aside>
      <div data-task-detail></div>
    </div>`);

  const listEl = container.querySelector('[data-task-list]');
  const filtersEl = container.querySelector('[data-task-filters]');
  const countEl = container.querySelector('[data-task-count]');
  const detailEl = container.querySelector('[data-task-detail]');

  function filteredEntries() {
    const all = snapshotTasks();
    switch (filter) {
      case 'active': return all.filter((e) => ACTIVE.has(e.task.status));
      case 'done': return all.filter((e) => e.task.status === 'succeeded');
      case 'failed': return all.filter((e) => e.task.status === 'failed' || e.task.status === 'canceled');
      default: return all;
    }
  }

  function renderList() {
    const all = snapshotTasks();
    const entries = filteredEntries();
    const counts = {
      all: all.length,
      active: all.filter((e) => ACTIVE.has(e.task.status)).length,
      done: all.filter((e) => e.task.status === 'succeeded').length,
      failed: all.filter((e) => e.task.status === 'failed' || e.task.status === 'canceled').length,
    };
    countEl.textContent = String(all.length);

    const pills = [
      ['all', t('全部'), counts.all],
      ['active', t('执行中'), counts.active],
      ['done', t('成功'), counts.done],
      ['failed', t('失败/取消'), counts.failed],
    ];
    filtersEl.innerHTML = toHtml(html`
      ${pills.map(([id, label, count]) => html`
        <button class="tab-pill ${filter === id ? 'active' : ''}" type="button" data-task-filter="${id}">${label} ${count}</button>`)}`);

    const prevScroll = listEl.scrollTop;
    if (entries.length === 0) {
      listEl.innerHTML = toHtml(html`${emptyState(
        all.length === 0 ? t('还没有任务') : t('该分类下没有任务'),
        all.length === 0 ? t('执行安装、升级、配置修改或清理操作后会在这里留下任务记录与日志。') : t('切换上方筛选查看其他任务。'),
        'tasks',
      )}`);
    } else {
      listEl.innerHTML = toHtml(html`
        ${entries.map(({ task }) => {
          const isActive = ACTIVE.has(task.status);
          return html`
            <button class="task-item ${task.id === selectedId ? 'active' : ''}" type="button" data-task-id="${task.id}">
              <div class="task-item-top">
                <span class="task-item-title">${task.title ? t(task.title) : t('任务')}</span>
                ${badge(statusLabel(task.status), statusTone(task.status))}
              </div>
              <div class="task-item-sub">
                <span>${operationLabel(task.kind)}</span>
                ${task.provider ? html`<span>· ${providerName(task.provider)}</span>` : ''}
                <span>· ${formatTime(task.createdAt)}</span>
              </div>
              ${isActive ? progressBar(task.progress) : ''}
            </button>`;
        })}`);
    }
    listEl.scrollTop = prevScroll;
  }

  function detailHtml() {
    if (!selectedId) {
      return html`
        <section class="card">
          <div class="card-body">${emptyState(t('选择一个任务'), t('从左侧列表选择任务以查看执行进度、步骤详情与日志。'), 'tasks')}</div>
        </section>`;
    }
    const entry = getTaskEntry(selectedId);
    if (!entry) {
      return html`
        <section class="card">
          <div class="card-body">${emptyState(t('未找到该任务'), failedDetail.has(selectedId) ? t('任务记录可能已被清理或无法读取。') : t('正在读取任务详情…'), 'tasks')}</div>
        </section>`;
    }
    const task = entry.task;
    const logs = entry.logs || [];
    const isActive = ACTIVE.has(task.status);
    const loadingDetail = loadingDetailFor === selectedId || (!entry.detailLoaded && !failedDetail.has(selectedId));
    return html`
      <div class="stack">
        <section class="card">
          <div class="card-head">
            <div>
              <div class="card-title">
                <span>${task.title ? t(task.title) : t('任务')}</span>
                ${badge(statusLabel(task.status), statusTone(task.status))}
              </div>
              <div class="card-sub">${operationLabel(task.kind)}${task.provider ? ` · ${providerName(task.provider)}` : ''}</div>
            </div>
            <div class="row">
              ${task.planId ? html`<button class="btn btn-ghost btn-sm" type="button" data-action="view-plan">${icon('tasks', 14)}<span>${t('查看方案')}</span></button>` : ''}
              <button class="btn btn-ghost btn-sm" type="button" data-action="refresh-detail" ${loadingDetail ? 'disabled' : ''}>${icon('refresh', 14)}<span>${t('刷新')}</span></button>
              ${isActive ? html`<button class="btn btn-danger-ghost btn-sm" type="button" data-action="cancel-task">${icon('close', 14)}<span>${t('取消任务')}</span></button>` : ''}
            </div>
          </div>
          <div class="card-body stack" style="gap:14px">
            <div class="stack" style="gap:6px">
              <div class="row-between" style="font-size:12.5px">
                <span class="text-2">${task.message ? t(task.message) : (isActive ? t('正在执行…') : statusLabel(task.status))}</span>
                <strong>${Math.max(0, Math.min(100, Math.round(Number(task.progress) || 0)))}%</strong>
              </div>
              ${progressBar(task.progress, task.status === 'failed' ? 'danger' : task.status === 'succeeded' ? 'ok' : 'brand')}
            </div>
            ${task.error ? errorBanner(t(task.error), t('任务失败')) : ''}
            <div class="task-meta-grid">
              <div class="detail-item"><div class="detail-key">${t('任务 ID')}</div><div class="detail-val mono">${task.id}</div></div>
              <div class="detail-item"><div class="detail-key">${t('操作类型')}</div><div class="detail-val">${operationLabel(task.kind)} <span class="muted mono" style="font-size:11px">${task.kind || ''}</span></div></div>
              <div class="detail-item"><div class="detail-key">${t('工具链')}</div><div class="detail-val">${task.provider ? providerName(task.provider) : '—'}</div></div>
              <div class="detail-item"><div class="detail-key">${t('方案 ID')}</div><div class="detail-val mono">${task.planId || '—'}</div></div>
              <div class="detail-item"><div class="detail-key">${t('创建时间')}</div><div class="detail-val">${formatTime(task.createdAt, true)}</div></div>
              <div class="detail-item"><div class="detail-key">${t('开始时间')}</div><div class="detail-val">${task.startedAt ? formatTime(task.startedAt, true) : '—'}</div></div>
              <div class="detail-item"><div class="detail-key">${t('结束时间')}</div><div class="detail-val">${task.finishedAt ? formatTime(task.finishedAt, true) : '—'}</div></div>
              <div class="detail-item"><div class="detail-key">${t('当前状态')}</div><div class="detail-val">${statusLabel(task.status)}</div></div>
            </div>
          </div>
        </section>
        <section class="card">
          <div class="card-head">
            <div class="card-title">${icon('terminal', 17)}<span>${t('执行日志')}</span><span class="count-pill">${logs.length}</span></div>
            <div class="row">
              ${isActive ? html`<span class="muted row" style="font-size:12px;gap:6px"><span class="spinner spinner-sm" aria-hidden="true"></span>${t('实时更新')}</span>` : ''}
              <button class="btn btn-ghost btn-sm" type="button" data-action="copy-logs">${icon('copy', 14)}<span>${t('复制日志')}</span></button>
            </div>
          </div>
          <div class="card-body" style="padding:12px">
            <div class="log-view" data-log-view>${logs.length > 0
              ? logs.map((line) => logLineHtml(line))
              : html`<span class="log-empty">${loadingDetail ? t('正在加载日志…') : t('暂无日志输出')}</span>`}</div>
          </div>
        </section>
      </div>`;
  }

  function renderDetail() {
    const oldLog = detailEl.querySelector('[data-log-view]');
    const atBottom = !oldLog || oldLog.scrollHeight - oldLog.scrollTop - oldLog.clientHeight < 40;
    const prevTop = oldLog ? oldLog.scrollTop : 0;
    detailEl.innerHTML = toHtml(detailHtml());
    const newLog = detailEl.querySelector('[data-log-view]');
    if (newLog) {
      newLog.scrollTop = atBottom ? newLog.scrollHeight : prevTop;
    }
  }

  function ensureDetailLoaded() {
    if (!selectedId || loadingDetailFor) return;
    const entry = getTaskEntry(selectedId);
    if (entry && entry.task && entry.task.id && entry.detailLoaded) return;
    if (failedDetail.has(selectedId)) return;
    attempted.add(selectedId);
    const id = selectedId;
    loadingDetailFor = id;
    loadTaskDetail(id)
      .catch((err) => {
        if (!alive) return;
        failedDetail.add(id);
        if (rawErrorText(err).includes('不存在') || errorText(err).includes(t('不存在'))) {
          // Task vanished; keep the empty state without spamming toasts.
          return;
        }
        // Avoid repeated error toasts for the same task.
        if (!failedDetail.has(`toast:${id}`)) {
          failedDetail.add(`toast:${id}`);
          toastError(err, t('读取任务详情失败'));
        }
      })
      .finally(() => {
        if (loadingDetailFor === id) loadingDetailFor = '';
        if (alive) scheduleUpdate();
      });
  }

  function update() {
    if (!alive) return;
    renderList();
    ensureDetailLoaded();
    renderDetail();
  }

  function scheduleUpdate() {
    if (!alive || rafId) return;
    rafId = window.requestAnimationFrame(() => {
      rafId = 0;
      update();
    });
  }

  function selectTask(id) {
    if (!id) return;
    selectedId = id;
    try { history.replaceState(null, '', `#/tasks/${encodeURIComponent(id)}`); } catch { /* ignore */ }
    ensureDetailLoaded();
    update();
  }

  container.addEventListener('click', async (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;

    const filterBtn = target.closest('[data-task-filter]');
    if (filterBtn) {
      filter = filterBtn.getAttribute('data-task-filter') || 'all';
      renderList();
      return;
    }

    const item = target.closest('[data-task-id]');
    if (item) {
      selectTask(item.getAttribute('data-task-id') || '');
      return;
    }

    const actionBtn = target.closest('[data-action]');
    if (!actionBtn) return;
    const action = actionBtn.getAttribute('data-action');
    const id = selectedId;

    switch (action) {
      case 'cancel-task': {
        actionBtn.disabled = true;
        try {
          const ok = await api.cancelTask(id);
          if (ok) toast(t('已请求取消任务，正在等待任务停止…'), 'info', 2800);
          else toast(t('任务已结束或当前无法取消'), 'warning', 2800);
        } catch (err) {
          toastError(err, t('取消任务失败'));
          actionBtn.disabled = false;
        }
        break;
      }
      case 'view-plan': {
        const entry = getTaskEntry(id);
        const planId = entry?.task?.planId || '';
        if (!planId) break;
        await reopenPlan(planId);
        break;
      }
      case 'refresh-detail': {
        if (!id) break;
        attempted.add(id);
        loadingDetailFor = id;
        renderDetail();
        try {
          await loadTaskDetail(id);
        } catch (err) {
          toastError(err, t('刷新任务详情失败'));
        } finally {
          if (loadingDetailFor === id) loadingDetailFor = '';
          if (alive) update();
        }
        break;
      }
      case 'copy-logs': {
        const entry = getTaskEntry(id);
        const text = (entry?.logs || []).map(translateLogLine).join('\n');
        if (!text) {
          toast(t('该任务暂无日志'), 'info', 2200);
          break;
        }
        try {
          await copyWithToast(text, t('已复制任务日志'));
        } catch (err) {
          toastError(err, t('复制日志失败'));
        }
        break;
      }
      default:
        break;
    }
  });

  offSub = subscribeTasks(scheduleUpdate);
  update();

  return () => {
    alive = false;
    offSub();
    if (rafId) window.cancelAnimationFrame(rafId);
  };
}
