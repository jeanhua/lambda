// Doctor page: health diagnostics with severity summary, filtering, per-item
// optimization and one-click optimization. Diagnosis stays read-only; every
// optimization opens a previewable plan before anything is modified.

import { html, toHtml } from '../html.js';
import { icon } from '../icons.js';
import { api, errorText } from '../api.js';
import {
  badge,
  copyWithToast,
  emptyState,
  errorBanner,
  loadingBlock,
  runAction,
  toastError,
} from '../ui.js';
import { showPlan } from '../plans.js';
import { onTaskFinished } from '../taskstore.js';
import {
  formatTime,
  providerName,
  severityLabel,
} from '../format.js';
import { t } from '../i18n.js';

const SEV_TONE = { error: 'danger', warning: 'warning', info: 'info' };
const SEV_ICON = { error: 'alert', warning: 'alert', info: 'info' };

function isManualFix(fix) {
  return !fix || !fix.automatic || fix.kind === 'manual';
}

function hasOptimizeAction(finding) {
  if (finding.fix) return true;
  return Array.isArray(finding.commands) && finding.commands.length > 0;
}

export async function render(container, ctx) {
  let report = null;
  let loading = true;
  let error = '';
  let filter = 'all';
  let alive = true;

  async function load(showSpinner = true) {
    if (showSpinner) {
      loading = true;
      error = '';
      renderAll();
    }
    try {
      const res = await api.doctor();
      if (!alive) return;
      report = res;
      error = '';
    } catch (err) {
      if (!alive) return;
      error = errorText(err);
      toastError(err, t('诊断失败'));
    } finally {
      loading = false;
      renderAll();
    }
  }

  function statCard(iconName, tone, value, label, hint = '') {
    return html`
      <div class="stat-card">
        <div class="stat-icon tone-${tone}">${icon(iconName, 21)}</div>
        <div class="grow">
          <div class="stat-value">${value}</div>
          <div class="stat-label">${label}</div>
          ${hint ? html`<div class="stat-hint">${hint}</div>` : ''}
        </div>
      </div>`;
  }

  function findingAction(f) {
    if (!hasOptimizeAction(f)) return '';
    const fix = f.fix || null;
    const manual = isManualFix(fix);
    const label = fix && fix.label ? t(fix.label) : (manual ? t('查看命令') : t('立即优化'));
    const summary = fix && fix.summary ? t(fix.summary) : (manual ? t('生成手动执行命令的方案') : t('生成可预览的优化方案'));
    return html`
      <div class="finding-actions">
        <button class="btn ${manual ? 'btn-ghost' : 'btn-soft'} btn-sm" type="button"
          data-action="optimize-finding" data-finding-id="${f.id}" title="${summary}">
          ${icon(manual ? 'terminal' : 'play', 13)}<span>${label}</span>
        </button>
        <span class="finding-fix-kind">${manual ? t('手动优化 · 仅提供参考命令') : t('自动优化 · 先预览后应用')}</span>
      </div>`;
  }

  function findingsList(findings) {
    if (findings.length === 0) {
      return emptyState(
        report && report.findings && report.findings.length > 0 ? t('该分类下没有问题') : t('未发现任何问题'),
        report && report.findings && report.findings.length > 0 ? t('切换上方的筛选查看其他诊断结果。') : t('当前工具链环境与配置检查正常。'),
        'shield',
      );
    }
    return html`
      <div>
        ${findings.map((f) => html`
          <div class="finding finding-${f.severity || 'info'}">
            <div class="finding-icon">${icon(SEV_ICON[f.severity] || 'info', 17)}</div>
            <div class="finding-main">
              <div class="finding-head">
                <span class="finding-title">${f.title ? t(f.title) : t('诊断结果')}</span>
                ${badge(severityLabel(f.severity), SEV_TONE[f.severity] || 'info')}
                ${f.provider ? badge(providerName(f.provider), 'muted') : ''}
                ${f.id ? html`<span class="muted mono" style="font-size:11px">${f.id}</span>` : ''}
              </div>
              ${f.detail ? html`<div class="finding-detail">${t(f.detail)}</div>` : ''}
              ${f.suggestion ? html`<div class="finding-suggestion">${t('建议：{text}', { text: t(f.suggestion) })}</div>` : ''}
              ${(f.commands || []).length > 0 ? html`
                <div class="finding-commands">
                  ${f.commands.map((cmd) => html`
                    <div class="command-row">
                      <code class="command-text">${cmd}</code>
                      <button class="icon-btn" type="button" title="${t('复制命令')}" data-copy-command="${cmd}">${icon('copy', 15)}</button>
                    </div>`)}
                </div>` : ''}
              ${findingAction(f)}
            </div>
          </div>`)}
      </div>`;
  }

  function renderAll() {
    if (!alive) return;
    if (loading && !report) {
      container.innerHTML = toHtml(html`${loadingBlock(t('正在运行健康诊断…'))}`);
      return;
    }
    if (error && !report) {
      container.innerHTML = toHtml(html`
        ${errorBanner(error, t('诊断失败'))}
        <div class="row" style="justify-content:center"><button class="btn btn-primary" type="button" data-action="run">${icon('doctor', 15)}<span>${t('重新运行诊断')}</span></button></div>`);
      return;
    }

    const findings = report?.findings || [];
    const summary = report?.summary || { errors: 0, warnings: 0, infos: 0 };
    const healthy = summary.errors === 0 && summary.warnings === 0;
    const filtered = filter === 'all' ? findings : findings.filter((f) => f.severity === filter);
    const counts = { all: findings.length, error: summary.errors, warning: summary.warnings, info: summary.infos };
    const autoFixCount = findings.filter((f) => hasOptimizeAction(f) && !isManualFix(f.fix)).length;

    container.innerHTML = toHtml(html`
      <div class="row-between" style="flex-wrap:wrap;gap:10px">
        <div class="row muted" style="font-size:12.5px">${icon('clock', 14)}<span>${t('诊断时间：{time}', { time: report?.generatedAt ? formatTime(report.generatedAt, true) : '—' })}</span></div>
        <div class="row" style="gap:8px;flex-wrap:wrap;justify-content:flex-end">
          ${autoFixCount > 0 ? html`
            <button class="btn btn-primary" type="button" data-action="optimize-all" ${loading ? 'disabled' : ''}
              title="${t('为所有可自动处理的诊断项生成优化方案（先预览后应用）')}">
              ${icon('play', 15)}<span>${t('一键优化 ({n})', { n: autoFixCount })}</span>
            </button>` : ''}
          <button class="btn ${autoFixCount > 0 ? 'btn-ghost' : 'btn-primary'}" type="button" data-action="run" ${loading ? 'disabled' : ''}>
            ${loading ? html`<span class="spinner spinner-sm ${autoFixCount > 0 ? '' : 'on-primary'}" aria-hidden="true"></span><span>${t('诊断中…')}</span>` : html`${icon('doctor', 15)}<span>${t('重新运行诊断')}</span>`}
          </button>
        </div>
      </div>

      ${error ? errorBanner(error, t('最近一次诊断失败，显示的是上次结果')) : ''}

      <div class="grid grid-stats">
        ${healthy
          ? statCard('shield', 'ok', t('健康'), t('环境状态'), t('未发现错误或警告'))
          : summary.errors > 0
            ? statCard('alert', 'danger', t('需关注'), t('环境状态'), t('发现 {errors} 个错误、{warnings} 个警告', { errors: summary.errors, warnings: summary.warnings }))
            : statCard('alert', 'warn', t('建议优化'), t('环境状态'), t('发现 {warnings} 个警告', { warnings: summary.warnings }))}
        ${statCard('alert', 'danger', String(summary.errors || 0), t('错误'), summary.errors > 0 ? t('需要尽快处理') : t('没有错误'))}
        ${statCard('info', 'warn', String(summary.warnings || 0), t('警告'), summary.warnings > 0 ? t('建议检查并修复') : t('没有警告'))}
        ${statCard('info', 'info', String(summary.infos || 0), t('提示'), t('供参考的环境信息'))}
      </div>

      <section class="card">
        <div class="card-head">
          <div>
            <div class="card-title">${icon('doctor', 17)}<span>${t('诊断结果')}</span><span class="count-pill">${findings.length}</span></div>
            <div class="card-sub">${t('诊断只读取环境信息，优化前会先展示方案。')}</div>
          </div>
          <div class="row" style="gap:4px">
            <button class="tab-pill ${filter === 'all' ? 'active' : ''}" type="button" data-filter="all">${t('全部 {n}', { n: counts.all })}</button>
            <button class="tab-pill ${filter === 'error' ? 'active' : ''}" type="button" data-filter="error">${t('错误 {n}', { n: counts.error })}</button>
            <button class="tab-pill ${filter === 'warning' ? 'active' : ''}" type="button" data-filter="warning">${t('警告 {n}', { n: counts.warning })}</button>
            <button class="tab-pill ${filter === 'info' ? 'active' : ''}" type="button" data-filter="info">${t('提示 {n}', { n: counts.info })}</button>
          </div>
        </div>
        <div class="card-body flush">${findingsList(filtered)}</div>
      </section>`);
  }

  async function optimize(button, findingIDs) {
    await runAction(button, t('生成优化方案…'), async () => {
      const plan = await api.planDoctorFix(findingIDs);
      showPlan(plan);
    }, { errorPrefix: t('生成优化方案失败') });
  }

  container.addEventListener('click', async (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;
    const copyBtn = target.closest('[data-copy-command]');
    if (copyBtn) {
      await copyWithToast(copyBtn.getAttribute('data-copy-command') || '', t('已复制命令'));
      return;
    }
    const filterBtn = target.closest('[data-filter]');
    if (filterBtn) {
      filter = filterBtn.getAttribute('data-filter') || 'all';
      renderAll();
      return;
    }
    const fixBtn = target.closest('[data-action="optimize-finding"]');
    if (fixBtn) {
      const id = fixBtn.getAttribute('data-finding-id') || '';
      if (id) await optimize(fixBtn, [id]);
      return;
    }
    const optimizeAllBtn = target.closest('[data-action="optimize-all"]');
    if (optimizeAllBtn) {
      await optimize(optimizeAllBtn, []);
      return;
    }
    const runBtn = target.closest('[data-action="run"]');
    if (runBtn) await load(true);
  });

  const offFinish = onTaskFinished((task) => {
    if (alive && task && task.kind === 'doctor.optimize') load(false);
  });

  await load(true);

  return () => {
    alive = false;
    offFinish();
  };
}
