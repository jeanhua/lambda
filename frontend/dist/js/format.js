// Pure formatting and label helpers shared by every page. No DOM access here
// so the module can be unit-tested with `node --test`.

import { t } from './i18n.js';

const BYTE_UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];

/** Format a byte count using binary units, e.g. 1536 -> "1.5 KB". */
export function formatBytes(bytes) {
  const n = Number(bytes);
  if (!Number.isFinite(n) || n <= 0) return '0 B';
  let value = n;
  let unit = 0;
  while (value >= 1024 && unit < BYTE_UNITS.length - 1) {
    value /= 1024;
    unit += 1;
  }
  if (unit === 0) return `${Math.round(value)} B`;
  const rounded = value >= 100 ? Math.round(value) : Math.round(value * 10) / 10;
  return `${rounded} ${BYTE_UNITS[unit]}`;
}

/** Format an integer with thousands separators. */
export function formatNumber(n) {
  const value = Number(n);
  if (!Number.isFinite(value)) return '0';
  return Math.round(value).toLocaleString('en-US');
}

function pad2(n) {
  return String(n).padStart(2, '0');
}

function toDate(value) {
  if (value == null || value === '') return null;
  const d = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(d.getTime())) return null;
  return d;
}

/** Format an ISO timestamp in local time as YYYY-MM-DD HH:mm (or with seconds). */
export function formatTime(value, withSeconds = false) {
  const d = toDate(value);
  if (!d) return '—';
  const base = `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  return withSeconds ? `${base}:${pad2(d.getSeconds())}` : base;
}

/** Display a version with a leading "v" unless it is a dev build. */
export function formatVersion(value) {
  const text = String(value ?? '').trim();
  if (!text) return '—';
  if (/^v?\d/.test(text)) return text.startsWith('v') ? text : `v${text}`;
  return text;
}

/** Relative time such as "3 分钟前"; `now` is injectable for tests. */
/** Translate the message of a persisted or live log line, keeping its prefix. */
export function translateLogLine(line) {
  const text = String(line ?? '');
  const match = text.match(/^((?:\d{4}-\d{2}-\d{2} )?\d{2}:\d{2}:\d{2}) \[([A-Za-z]+)\] ([\s\S]*)$/);
  if (!match) return t(text);
  return `${match[1]} [${match[2]}] ${t(match[3])}`;
}

export function formatRelative(value, now = Date.now()) {
  const d = toDate(value);
  if (!d) return '—';
  const nowMs = now instanceof Date ? now.getTime() : new Date(now).getTime();
  const diff = Math.max(0, nowMs - d.getTime());
  const sec = Math.floor(diff / 1000);
  if (sec < 45) return t('刚刚');
  const min = Math.floor(sec / 60);
  if (min < 60) return t('{n} 分钟前', { n: Math.max(1, min) });
  const hours = Math.floor(min / 60);
  if (hours < 24) return t('{n} 小时前', { n: hours });
  const days = Math.floor(hours / 24);
  if (days < 30) return t('{n} 天前', { n: days });
  return formatTime(d);
}

/** Format a millisecond duration for scan/test timing. */
export function formatDuration(ms) {
  const n = Number(ms);
  if (!Number.isFinite(n) || n < 0) return '—';
  if (n < 1000) return `${Math.round(n)} ms`;
  if (n < 60000) return t('{n} 秒', { n: Math.round(n / 100) / 10 });
  const minutes = Math.floor(n / 60000);
  const seconds = Math.round((n % 60000) / 1000);
  return t('{m} 分 {s} 秒', { m: minutes, s: seconds });
}

/** Clamp a progress percentage to 0..100. */
export function clampPercent(n) {
  const value = Number(n);
  if (!Number.isFinite(value)) return 0;
  return Math.max(0, Math.min(100, Math.round(value)));
}

/** Shorten long text for table cells, appending an ellipsis. */
export function truncate(text, max = 48) {
  const s = String(text ?? '');
  if (s.length <= max) return s;
  if (max <= 1) return '…';
  return `${s.slice(0, max - 1)}…`;
}

/** Shorten a filesystem path for table cells, keeping the root prefix and the tail. */
export function truncatePath(path, max = 44) {
  const s = String(path ?? '');
  if (s.length <= max) return s;
  if (max <= 1) return '…';
  const budget = max - 1;
  const headBudget = Math.ceil(budget * 0.4);
  const tailBudget = budget - headBudget;
  let head = s.slice(0, headBudget);
  const headSep = Math.max(head.lastIndexOf('/'), head.lastIndexOf('\\'));
  if (headSep >= 3) head = head.slice(0, headSep + 1);
  const tail = s.slice(s.length - tailBudget);
  return `${head}…${tail}`;
}

const STATUS_LABELS = {
  pending: '等待中',
  running: '执行中',
  succeeded: '已完成',
  failed: '失败',
  canceled: '已取消',
};

export function statusLabel(status) {
  return t(STATUS_LABELS[status] || String(status || '未知'));
}

export function statusTone(status) {
  switch (status) {
    case 'succeeded': return 'ok';
    case 'failed': return 'danger';
    case 'running': return 'info';
    case 'canceled': return 'muted';
    default: return 'muted';
  }
}

const SEVERITY_LABELS = { error: '错误', warning: '警告', info: '提示' };

export function severityLabel(severity) {
  return t(SEVERITY_LABELS[severity] || String(severity || '提示'));
}

const STORAGE_KIND_LABELS = { cache: '缓存', tools: '工具', artifact: '项目产物' };

export function kindLabel(kind) {
  return t(STORAGE_KIND_LABELS[kind] || String(kind || '其他'));
}

const PROVIDER_NAMES = {
  go: 'Go',
  rust: 'Rust',
  node: 'Node.js',
  java: 'Java',
  python: 'Python',
  uv: 'uv',
  flutter: 'Flutter',
  dotnet: '.NET',
  cpp: 'C/C++',
  maven: 'Apache Maven',
  gradle: 'Gradle',
  cmake: 'CMake',
  vcpkg: 'vcpkg',
  git: 'Git',
  gh: 'GitHub CLI',
  'git-lfs': 'Git LFS',
};

export function providerName(id) {
  return PROVIDER_NAMES[id] || String(id || '');
}

const OPERATION_LABELS = {
  install: '安装',
  adopt: '转入托管',
  upgrade: '升级',
  uninstall: '卸载',
  activate: '激活',
  deactivate: '停用',
  'app.update': '更新应用',
  'config.apply': '修改配置',
  'config.set': '修改配置',
  'config.restore': '恢复配置快照',
  'config.import': '导入配置',
  'deps.clean': '清理存储',
  'deps.purge': '彻底删除',
  'deps.restore': '恢复隔离项',
  'deps.relocate': '迁移缓存',
  'settings.data-dir': '修改数据目录',
  'settings.clear-data': '清空本地数据',
  'deps.package.uninstall': '卸载全局包',
  'deps.package.upgrade': '升级全局包',
  'package.uninstall': '卸载全局包',
  'package.upgrade': '升级全局包',
  'doctor.optimize': '优化诊断问题',
};

export function operationLabel(op) {
  return t(OPERATION_LABELS[op] || String(op || '操作'));
}

const CAP_LABELS = {
  detect: '检测',
  versions: '版本列表',
  install: '安装',
  adopt: '转入托管',
  upgrade: '升级',
  uninstall: '卸载',
  activate: '激活',
  config: '配置管理',
  storage: '存储管理',
  packages: '全局包',
  doctor: '诊断',
};

export function capabilityLabel(cap) {
  return t(CAP_LABELS[cap] || String(cap || ''));
}

const TOOL_KIND_LABELS = {
  'build-tool': '构建工具',
  build: '构建工具',
  'package-manager': '包管理器',
  compiler: '编译器',
  packager: '打包工具',
  repl: '交互式工具',
  formatter: '格式化工具',
  'toolchain-manager': '工具链管理器',
  runtime: '运行时',
};

/** Human-readable label for a detected related tool's kind. */
export function toolKindLabel(kind) {
  return t(TOOL_KIND_LABELS[kind] || String(kind || '工具'));
}

const SOURCE_LABELS = {
  path: 'PATH',
  managed: 'Lambda 托管',
  system: '系统目录',
  rustup: 'rustup',
  nvm: 'nvm',
  fnm: 'fnm',
  volta: 'Volta',
  homebrew: 'Homebrew',
  sdkman: 'SDKMAN!',
  jabba: 'jabba',
  'java-home': 'JAVA_HOME',
  PYTHONHOME: 'PYTHONHOME',
  FLUTTER_ROOT: 'FLUTTER_ROOT',
  DOTNET_ROOT: 'DOTNET_ROOT',
  MAVEN_HOME: 'MAVEN_HOME',
  M2_HOME: 'M2_HOME',
  GRADLE_HOME: 'GRADLE_HOME',
  VCPKG_ROOT: 'VCPKG_ROOT',
  msvc: 'MSVC',
  'gopath-bin': 'GOPATH/bin',
  common: '常见目录',
  winget: 'winget',
  scoop: 'Scoop',
  registry: '注册表',
  'program-files': 'Program Files',
  xcode: 'Xcode',
  toolchain: 'toolchain',
  'rustup-toolchain': 'rustup toolchain',
  custom: '自定义',
};

export function sourceLabel(source) {
  return t(SOURCE_LABELS[source] || String(source || '—'));
}

const RISK_LABELS = { low: '低风险', medium: '中风险', high: '高风险' };

export function riskLabel(risk) {
  return t(RISK_LABELS[risk] || String(risk || ''));
}

export function riskTone(risk) {
  switch (risk) {
    case 'high': return 'danger';
    case 'medium': return 'warning';
    case 'low': return 'ok';
    default: return 'muted';
  }
}
