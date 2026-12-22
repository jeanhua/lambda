// Thin wrapper around the Wails-generated service bindings. Keeping every
// call in one module makes it easy to audit what the UI can do.

import * as Service from '../bindings/github.com/jeanhua/lambda/cmd/lambda-gui/service.js';
import { Browser, Events } from '/wails/runtime.js';
import { t } from './i18n.js';

function packageActionRequest(packageIds) {
  if (Array.isArray(packageIds)) return { packageId: '', packageIds };
  return { packageId: String(packageIds ?? '') };
}

export const api = {
  getInfo: () => Service.GetInfo(),
  listProviders: () => Service.ListProviders(),
  scan: () => Service.Scan(),
  scanProvider: (provider) => Service.ScanProvider(provider),
  checkUpdates: () => Service.CheckUpdates(),
  versions: (provider) => Service.Versions(provider),

  planInstall: (req) => Service.PlanInstall(req),
  planAdopt: (req) => Service.PlanAdopt(req),
  planUpgrade: (provider, installationID) => Service.PlanUpgrade(provider, installationID),
  planUninstall: (provider, installationID) => Service.PlanUninstall(provider, installationID),
  planActivate: (provider, installationID) => Service.PlanActivate(provider, installationID),
  planDeactivate: (provider) => Service.PlanDeactivate(provider),
  getPlan: (id) => Service.GetPlan(id),
  apply: (planID) => Service.Apply(planID),
  cancelTask: (taskID) => Service.CancelTask(taskID),
  listTasks: () => Service.ListTasks(),
  getTask: (taskID) => Service.GetTask(taskID),

  getSettings: () => Service.GetSettings(),
  setWorkspaceRoots: (roots) => Service.SetWorkspaceRoots(roots),
  setScanDirs: (provider, dirs) => Service.SetScanDirs(provider, dirs),
  planSetDataDir: (req) => Service.PlanSetDataDir(req),
  planClearData: (req) => Service.PlanClearData(req),

  configList: () => Service.ConfigList(),
  configState: (targetID) => Service.ConfigState(targetID),
  planConfigSet: (req) => Service.PlanConfigSet(req),
  configTest: (req) => Service.ConfigTest(req),
  configSnapshots: (targetID) => Service.ConfigSnapshots(targetID),
  planRestoreSnapshot: (snapshotID) => Service.PlanRestoreSnapshot(snapshotID),
  configExport: (includeSecrets) => Service.ConfigExport(includeSecrets),
  configExportText: (includeSecrets) => Service.ConfigExportText(includeSecrets),
  planConfigImportText: (text) => Service.PlanConfigImportText(text),

  depsScan: () => Service.DepsScan(),
  depsRefresh: () => Service.DepsRefresh(),
  planCleanup: (req) => Service.PlanCleanup(req),
  listQuarantine: () => Service.ListQuarantine(),
  planRestoreQuarantine: (id) => Service.PlanRestoreQuarantine(id),
  planPurgeQuarantine: (id) => Service.PlanPurgeQuarantine(id),
  planRelocate: (req) => Service.PlanRelocate(req),
  planSetUserEnv: (req) => Service.PlanSetUserEnv(req),
  planPackageUninstall: (packageIds) => Service.PlanPackageUninstall(packageActionRequest(packageIds)),
  planPackageUpgrade: (packageIds) => Service.PlanPackageUpgrade(packageActionRequest(packageIds)),

  doctor: () => Service.Doctor(),
  planDoctorFix: (findingIDs) => Service.PlanDoctorFix(findingIDs),

  getAppUpdate: () => Service.GetAppUpdate(),
  checkAppUpdate: () => Service.CheckAppUpdate(),
  planAppUpdate: () => Service.PlanAppUpdate(),

  pickDirectory: (title) => Service.PickDirectory(title),
  pickFile: (title) => Service.PickFile(title),
  pickTextFile: (title) => Service.PickTextFile(title),
  saveTextFile: (defaultName, content) => Service.SaveTextFile(defaultName, content),

  /** Open an http(s)/mailto link in the system browser instead of the app webview. */
  openExternal: async (url) => {
    const target = String(url ?? '').trim();
    if (!/^(https?:|mailto:)/i.test(target)) return;
    if (Browser && typeof Browser.OpenURL === 'function') {
      await Browser.OpenURL(target);
      return;
    }
    window.open(target, '_blank', 'noopener,noreferrer');
  },
};

/** Extract the raw (source-language) message from any thrown value. */
export function rawErrorText(err) {
  if (err == null) return '未知错误';
  if (typeof err === 'string') return err;
  if (err instanceof Error) return err.message || String(err);
  if (typeof err === 'object') {
    if (typeof err.message === 'string' && err.message) return err.message;
    if (typeof err.error === 'string' && err.error) return err.error;
    try {
      return JSON.stringify(err);
    } catch {
      return String(err);
    }
  }
  return String(err);
}

/** Normalize any thrown value (Go error, string, object) into localized text. */
export function errorText(err) {
  return t(rawErrorText(err));
}

function onWailsEvent(name, callback) {
  if (!Events || typeof Events.On !== 'function') return () => {};
  const handler = (ev) => {
    const data = ev && typeof ev === 'object' && 'data' in ev ? ev.data : ev;
    if (data && typeof data === 'object') callback(data);
  };
  const off = Events.On(name, handler);
  return typeof off === 'function' ? off : () => {};
}

/**
 * Subscribe to live task events emitted by the engine. Wails delivers an
 * event object whose payload sits in `.data`; tolerate both shapes.
 */
export function onTaskEvent(callback) {
  return onWailsEvent('lambda:task', callback);
}

/** Subscribe to refreshed dependency/storage statistics from background scans. */
export function onDepsEvent(callback) {
  return onWailsEvent('lambda:deps', callback);
}

/** Subscribe to application self-update check results. */
export function onUpdateEvent(callback) {
  return onWailsEvent('lambda:update', callback);
}
