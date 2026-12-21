// Plan preview & execution modal. Every mutation in Lambda goes through a
// plan: the user inspects steps, risks, commands and size estimates before
// anything is applied. Manual plans can only be copied, never executed.

import { html, toHtml } from './html.js';
import { icon } from './icons.js';
import {
  formatBytes,
  formatTime,
  operationLabel,
  providerName,
  riskLabel,
  riskTone,
} from './format.js';
import { badge, copyText, copyWithToast, openModal, toast, toastError } from './ui.js';
import { api, errorText } from './api.js';
import { trackTask } from './taskstore.js';
import { t } from './i18n.js';

function flagBadges(plan) {
  const flags = [];
  if (plan.destructive) flags.push(badge(t('破坏性操作'), 'danger', 'alert'));
  if (plan.requiresElevation) flags.push(badge(t('需要管理员权限'), 'warning', 'shield'));
  if (plan.requiresRestart) flags.push(badge(t('需要重启终端/应用'), 'info', 'refresh'));
  if (plan.manual) flags.push(badge(t('手动执行'), 'muted', 'terminal'));
  return flags;
}

function stepsBlock(steps) {
  if (!Array.isArray(steps) || steps.length === 0) return '';
  return html`
    <section class="plan-section">
      <h3 class="plan-section-title">${t('执行步骤')} <span class="count-pill">${steps.length}</span></h3>
      <ol class="plan-steps">
        ${steps.map((step, idx) => html`
          <li class="plan-step">
            <span class="plan-step-index">${idx + 1}</span>
            <div class="plan-step-main">
              <div class="plan-step-head">
                <span class="plan-step-title">${step.title ? t(step.title) : t('步骤')}</span>
                ${step.kind ? html`<span class="tag tag-muted">${step.kind}</span>` : ''}
                ${step.risk ? html`<span class="tag tag-${riskTone(step.risk)}">${riskLabel(step.risk)}</span>` : ''}
              </div>
              ${step.description ? html`<div class="plan-step-desc">${t(step.description)}</div>` : ''}
              ${step.target ? html`<code class="plan-step-target">${step.target}</code>` : ''}
            </div>
          </li>`)}
      </ol>
    </section>`;
}

function commandsBlock(commands) {
  if (!Array.isArray(commands) || commands.length === 0) return '';
  return html`
    <section class="plan-section">
      <div class="plan-section-head">
        <h3 class="plan-section-title">${t('参考命令')} <span class="count-pill">${commands.length}</span></h3>
        <button class="btn btn-ghost btn-sm" type="button" data-copy-all-commands>${icon('copy', 14)}<span>${t('复制全部')}</span></button>
      </div>
      <div class="command-list">
        ${commands.map((cmd) => html`
          <div class="command-row">
            <code class="command-text">${cmd}</code>
            <button class="icon-btn" type="button" title="${t('复制命令')}" data-copy-command="${cmd}">${icon('copy', 15)}</button>
          </div>`)}
      </div>
    </section>`;
}

/**
 * Render the plan preview dialog.
 * @param {any} plan domain.Plan
 * @param {{onApplied?: (task: any) => void}} [opts]
 */
export function showPlan(plan, opts = {}) {
  if (!plan || !plan.id) {
    toast(t('未收到有效的执行方案'), 'error');
    return null;
  }
  const manual = !!plan.manual;
  const destructive = !!plan.destructive;
  const readonly = !!plan.readOnly;

  const sizes = [];
  if (plan.estimatedDownloadBytes > 0) sizes.push(html`<span class="plan-meta-item">${icon('download', 14)}<span>${t('预计下载')} <strong>${formatBytes(plan.estimatedDownloadBytes)}</strong></span></span>`);
  if (plan.estimatedDiskBytes > 0) sizes.push(html`<span class="plan-meta-item">${icon('package', 14)}<span>${t('预计占用磁盘')} <strong>${formatBytes(plan.estimatedDiskBytes)}</strong></span></span>`);

  const body = html`
    <div class="plan-head">
      <div class="plan-badges">
        ${badge(operationLabel(plan.operation), 'brand')}
        ${plan.provider ? badge(providerName(plan.provider), 'muted') : ''}
        ${flagBadges(plan)}
      </div>
      <div class="plan-title">${plan.title ? t(plan.title) : t('执行方案')}</div>
      ${plan.summary ? html`<p class="plan-summary">${t(plan.summary)}</p>` : ''}
      <div class="plan-meta">
        ${plan.targetDescription ? html`<span class="plan-meta-item" title="${t(plan.targetDescription)}">${icon('folder', 14)}<span class="plan-target">${t(plan.targetDescription)}</span></span>` : ''}
        ${sizes}
        <span class="plan-meta-item">${icon('clock', 14)}<span>${formatTime(plan.createdAt)}</span></span>
        <span class="plan-meta-item"><span class="mono">${plan.id}</span></span>
      </div>
    </div>
    ${Array.isArray(plan.warnings) && plan.warnings.length > 0 ? html`
      <div class="banner banner-warning">
        <span class="banner-icon">${icon('alert', 18)}</span>
        <div class="banner-body">
          <div class="banner-title">${t('注意事项')}</div>
          <ul class="banner-list">${plan.warnings.map((w) => html`<li>${t(w)}</li>`)}</ul>
        </div>
      </div>` : ''}
    ${destructive && !manual ? html`
      <div class="banner banner-danger">
        <span class="banner-icon">${icon('alert', 18)}</span>
        <div class="banner-body">
          <div class="banner-title">${t('破坏性操作')}</div>
          <div class="banner-text">${t('此方案可能删除文件或移除无法自动恢复的数据。')}</div>
          ${readonly ? '' : html`<label class="ack-check"><input type="checkbox" data-plan-ack><span>${t('我已阅读以上步骤，了解此操作可能不可撤销，仍要执行')}</span></label>`}
        </div>
      </div>` : ''}
    ${readonly && !manual ? html`
      <div class="banner banner-info">
        <span class="banner-icon">${icon('info', 18)}</span>
        <div class="banner-body">
          <div class="banner-title">${t('历史方案（只读）')}</div>
          <div class="banner-text">${t('该方案来自任务记录，重启后仅可查看，无法再次执行；如需重新执行请生成新的方案。')}</div>
        </div>
      </div>` : ''}
    ${manual ? html`
      <div class="banner banner-info">
        <span class="banner-icon">${icon('terminal', 18)}</span>
        <div class="banner-body">
          <div class="banner-title">${t('需要手动执行')}</div>
          <div class="banner-text">${t('请复制下方命令并在终端中手动执行。')}</div>
        </div>
      </div>` : ''}
    <div class="plan-error" data-plan-error hidden></div>
    ${stepsBlock(plan.steps)}
    ${commandsBlock(plan.commands)}`;

  const footer = manual
    ? html`
        <button class="btn btn-ghost" type="button" data-modal-close>${t('关闭')}</button>
        ${Array.isArray(plan.commands) && plan.commands.length > 0
          ? html`<button class="btn btn-primary" type="button" data-copy-all-commands>${icon('copy', 15)}<span>${t('复制全部命令')}</span></button>`
          : ''}`
    : readonly
      ? html`<button class="btn btn-ghost" type="button" data-modal-close>${t('关闭')}</button>`
      : html`
        <button class="btn btn-ghost" type="button" data-modal-close>${t('取消')}</button>
        <button class="btn ${destructive ? 'btn-danger' : 'btn-primary'}" type="button" data-plan-apply ${destructive ? 'disabled' : ''}>
          ${icon('play', 15)}<span>${t(destructive ? '确认执行' : '应用方案')}</span>
        </button>`;

  const modal = openModal({ title: t('方案预览'), body, footer, size: 'lg' });
  const errorBox = modal.bodyEl.querySelector('[data-plan-error]');
  const applyBtn = modal.footEl.querySelector('[data-plan-apply]');
  const ack = modal.bodyEl.querySelector('[data-plan-ack]');

  if (ack && applyBtn) {
    ack.addEventListener('change', () => { applyBtn.disabled = !ack.checked; });
  }

  const copyAll = async () => {
    const text = (plan.commands || []).join('\n');
    if (!text) {
      toast(t('此方案没有命令可复制'), 'info');
      return;
    }
    await copyWithToast(text, t('已复制全部命令'));
  };

  modal.wrap.addEventListener('click', (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;
    if (target.closest('[data-copy-all-commands]')) {
      ev.preventDefault();
      copyAll();
      return;
    }
    const copyBtn = target.closest('[data-copy-command]');
    if (copyBtn) {
      ev.preventDefault();
      copyWithToast(copyBtn.getAttribute('data-copy-command') || '', t('已复制命令'));
    }
  });

  const showError = (message) => {
    if (!errorBox) return;
    errorBox.hidden = false;
    errorBox.textContent = message;
    errorBox.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
  };

  if (applyBtn) {
    applyBtn.addEventListener('click', async () => {
      if (destructive && ack && !ack.checked) return;
      const original = applyBtn.innerHTML;
      applyBtn.disabled = true;
      applyBtn.classList.add('is-busy');
      applyBtn.innerHTML = toHtml(html`<span class="spinner spinner-sm" aria-hidden="true"></span><span>${t('正在提交…')}</span>`);
      if (errorBox) errorBox.hidden = true;
      try {
        const task = await api.apply(plan.id);
        trackTask(task);
        const title = task.title ? t(task.title) : t('任务');
        toast(task.status === 'succeeded' ? t('任务完成：{title}', { title }) : t('任务已提交：{title}', { title }), 'info', 2600);
        modal.close('applied');
        if (typeof opts.onApplied === 'function') opts.onApplied(task);
      } catch (err) {
        showError(t('执行失败：{message}', { message: errorText(err) }));
        toastError(err, t('应用方案失败'));
        applyBtn.disabled = destructive && ack ? !ack.checked : false;
        applyBtn.classList.remove('is-busy');
        applyBtn.innerHTML = original;
      }
    });
  }

  return modal;
}

/** Show a plan modal for a task whose plan ID is known (re-opens cached plan). */
export async function reopenPlan(planId) {
  try {
    const plan = await api.getPlan(planId);
    showPlan(plan);
  } catch (err) {
    toastError(err, t('无法读取方案'));
  }
}

export { copyText };
