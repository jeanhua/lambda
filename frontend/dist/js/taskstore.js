// Client-side mirror of engine tasks: merges persisted task history with live
// "lambda:task" events so every page can show progress and react on completion.

import { api, onTaskEvent } from './api.js';
import { formatTime } from './format.js';

const entries = new Map();
const listeners = new Set();
const finishListeners = new Set();
const finalNotified = new Set();
let initialized = false;

function isFinal(status) {
  return status === 'succeeded' || status === 'failed' || status === 'canceled';
}

export function snapshotTasks() {
  return Array.from(entries.values()).sort((a, b) => new Date(b.task.createdAt || 0) - new Date(a.task.createdAt || 0));
}

export function activeTasks() {
  return snapshotTasks().filter((e) => !isFinal(e.task.status));
}

export function getTaskEntry(id) {
  return entries.get(id) || null;
}

export function subscribeTasks(fn) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

/** Register a callback invoked once when a task reaches a terminal state. */
export function onTaskFinished(fn) {
  finishListeners.add(fn);
  return () => finishListeners.delete(fn);
}

function emit() {
  for (const fn of listeners) {
    try { fn(); } catch (err) { console.warn('task listener failed', err); }
  }
}

export function trackTask(task) {
  if (!task || !task.id) return;
  const entry = entries.get(task.id) || { task: { ...task }, logs: [], detailLoaded: false };
  entry.task = { ...entry.task, ...task };
  entries.set(task.id, entry);
  emit();
}

async function refreshDetail(id) {
  try {
    const detail = await api.getTask(id);
    const entry = entries.get(id);
    if (!entry || !detail) return;
    entry.task = { ...entry.task, ...(detail.task || {}) };
    if (Array.isArray(detail.logs)) entry.logs = detail.logs;
    entry.detailLoaded = true;
  } catch {
    // Keep the live log stream as a best effort.
  }
}

function notifyFinished(task) {
  if (!task || !task.id || finalNotified.has(task.id)) return;
  finalNotified.add(task.id);
  for (const fn of finishListeners) {
    try { fn(task); } catch (err) { console.warn('finish listener failed', err); }
  }
}

export function handleTaskEvent(ev) {
  if (!ev || !ev.task || !ev.task.id) return;
  const id = ev.task.id;
  const entry = entries.get(id) || { task: { ...ev.task }, logs: [], detailLoaded: false };
  entry.task = { ...entry.task, ...ev.task };
  if (ev.type === 'log' && ev.message !== undefined) {
    const line = `${formatTime(ev.time, true)} [${String(ev.level || 'info').toUpperCase()}] ${ev.message}`;
    if (entry.logs[entry.logs.length - 1] !== line) entry.logs.push(line);
    if (entry.logs.length > 3000) entry.logs = entry.logs.slice(-3000);
  }
  entries.set(id, entry);
  if (isFinal(entry.task.status)) {
    refreshDetail(id).then(() => {
      notifyFinished(entry.task);
      emit();
    });
  }
  emit();
}

/** Load task history once and start listening for live events. */
export async function initTaskTracker() {
  if (initialized) return;
  initialized = true;
  onTaskEvent(handleTaskEvent);
  try {
    const list = await api.listTasks();
    for (const task of list || []) {
      if (task && task.id && !entries.has(task.id)) {
        entries.set(task.id, { task: { ...task }, logs: [], detailLoaded: false });
      }
    }
  } catch (err) {
    console.warn('加载任务历史失败', err);
  }
  emit();
}

/** Fetch a task's persisted detail (task + logs) and publish it. */
export async function loadTaskDetail(id) {
  const detail = await api.getTask(id);
  const entry = entries.get(id) || { task: {}, logs: [], detailLoaded: false };
  entry.task = { ...entry.task, ...(detail.task || {}) };
  entry.logs = Array.isArray(detail.logs) ? detail.logs : [];
  entry.detailLoaded = true;
  entries.set(id, entry);
  emit();
  return entry;
}
