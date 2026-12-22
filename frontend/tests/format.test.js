import test from 'node:test';
import assert from 'node:assert/strict';

import {
  capabilityLabel,
  clampPercent,
  formatBytes,
  formatDuration,
  formatNumber,
  formatRelative,
  formatTime,
  kindLabel,
  operationLabel,
  providerName,
  riskLabel,
  riskTone,
  severityLabel,
  sourceLabel,
  statusLabel,
  statusTone,
  toolKindLabel,
  truncate,
  truncatePath,
  translateLogLine,
} from '../dist/js/format.js';
import { setLocaleMode } from '../dist/js/i18n.js';
import { icon } from '../dist/js/icons.js';

test('formatBytes uses binary units and trims noise', () => {
  assert.equal(formatBytes(0), '0 B');
  assert.equal(formatBytes(-5), '0 B');
  assert.equal(formatBytes('nope'), '0 B');
  assert.equal(formatBytes(undefined), '0 B');
  assert.equal(formatBytes(1), '1 B');
  assert.equal(formatBytes(1023), '1023 B');
  assert.equal(formatBytes(1024), '1 KB');
  assert.equal(formatBytes(1536), '1.5 KB');
  assert.equal(formatBytes(10240), '10 KB');
  assert.equal(formatBytes(1048576), '1 MB');
  assert.equal(formatBytes(1572864), '1.5 MB');
  assert.equal(formatBytes(150 * 1024 * 1024), '150 MB');
  assert.equal(formatBytes(5 * 1024 ** 3), '5 GB');
  assert.equal(formatBytes(1024 ** 4), '1 TB');
  assert.equal(formatBytes(1024 ** 5), '1 PB');
  assert.equal(formatBytes(2048 * 1024 ** 5), '2048 PB');
});

test('formatNumber adds thousands separators', () => {
  assert.equal(formatNumber(0), '0');
  assert.equal(formatNumber(1234567), '1,234,567');
  assert.equal(formatNumber('42'), '42');
  assert.equal(formatNumber('bad'), '0');
});

test('formatTime formats local timestamps and tolerates invalid input', () => {
  const d = new Date(2026, 11, 19, 13, 41, 5);
  assert.equal(formatTime(d), '2026-12-19 13:41');
  assert.equal(formatTime(d, true), '2026-12-19 13:41:05');
  const iso = new Date(2026, 0, 2, 3, 4, 5).toISOString();
  assert.equal(formatTime(iso), '2026-01-02 03:04');
  assert.equal(formatTime(iso, true), '2026-01-02 03:04:05');
  assert.equal(formatTime(null), '—');
  assert.equal(formatTime(''), '—');
  assert.equal(formatTime('not-a-date'), '—');
});

test('formatRelative picks the right bucket for a fixed clock', () => {
  const now = new Date(2026, 11, 19, 13, 41, 30);
  const ago = (seconds) => new Date(now.getTime() - seconds * 1000);
  assert.equal(formatRelative(ago(10), now), '刚刚');
  assert.equal(formatRelative(ago(44), now), '刚刚');
  assert.equal(formatRelative(ago(90), now), '1 分钟前');
  assert.equal(formatRelative(ago(59 * 60), now), '59 分钟前');
  assert.equal(formatRelative(ago(2 * 3600 + 5), now), '2 小时前');
  assert.equal(formatRelative(ago(3 * 86400), now), '3 天前');
  assert.equal(formatRelative(ago(40 * 86400), now), formatTime(ago(40 * 86400)));
  assert.equal(formatRelative(null, now), '—');
  // Future timestamps clamp to "刚刚" instead of negative values.
  assert.equal(formatRelative(new Date(now.getTime() + 60000), now), '刚刚');
});

test('formatDuration renders milliseconds, seconds and minutes', () => {
  assert.equal(formatDuration(-1), '—');
  assert.equal(formatDuration('x'), '—');
  assert.equal(formatDuration(0), '0 ms');
  assert.equal(formatDuration(500), '500 ms');
  assert.equal(formatDuration(1500), '1.5 秒');
  assert.equal(formatDuration(12500), '12.5 秒');
  assert.equal(formatDuration(60000), '1 分 0 秒');
  assert.equal(formatDuration(90500), '1 分 31 秒');
});

test('clampPercent and truncate keep UI values sane', () => {
  assert.equal(clampPercent(-5), 0);
  assert.equal(clampPercent(150), 100);
  assert.equal(clampPercent('42.6'), 43);
  assert.equal(clampPercent('bad'), 0);
  assert.equal(truncate('abcdefgh', 5), 'abcd…');
  assert.equal(truncate('abc', 5), 'abc');
  assert.equal(truncate('abc', 1), '…');
  assert.equal(truncate(null), '');
});

test('truncatePath keeps the root prefix and tail of long paths', () => {
  assert.equal(truncatePath(null), '');
  assert.equal(truncatePath('abc', 1), '…');
  assert.equal(truncatePath('C:\\tools\\bin'), 'C:\\tools\\bin');
  const win = 'D:\\environment\\nodejs\\npm_global\\node_modules\\@the-brotherhood-of-scu\\scu-cli';
  const winShort = truncatePath(win);
  assert.ok(winShort.length <= 44);
  assert.ok(winShort.startsWith('D:\\environment\\'));
  assert.ok(winShort.endsWith('scu-cli'));
  assert.ok(winShort.includes('…'));
  const unix = '/home/user/.cache/pnpm/store/v3/files/ab/cdef0123456789/index.json';
  const unixShort = truncatePath(unix);
  assert.ok(unixShort.length <= 44);
  assert.ok(unixShort.startsWith('/home/user/'));
  assert.ok(unixShort.endsWith('/index.json'));
  const unc = '\\\\server\\share\\really-long-folder-name\\another-long-folder\\file.txt';
  const uncShort = truncatePath(unc);
  assert.ok(uncShort.startsWith('\\\\server\\share\\'));
  assert.ok(uncShort.endsWith('file.txt'));
});

test('label helpers cover known values and fall back gracefully', () => {
  assert.equal(statusLabel('running'), '执行中');
  assert.equal(statusLabel('weird'), 'weird');
  assert.equal(statusLabel(''), '未知');
  assert.equal(statusTone('succeeded'), 'ok');
  assert.equal(statusTone('failed'), 'danger');
  assert.equal(statusTone('running'), 'info');
  assert.equal(statusTone('pending'), 'muted');
  assert.equal(severityLabel('warning'), '警告');
  assert.equal(severityLabel('other'), 'other');
  assert.equal(kindLabel('artifact'), '项目产物');
  assert.equal(kindLabel('x'), 'x');
  assert.equal(providerName('go'), 'Go');
  assert.equal(providerName('rust'), 'Rust');
  assert.equal(providerName('node'), 'Node.js');
  assert.equal(providerName('java'), 'Java');
  assert.equal(providerName('uv'), 'uv');
  assert.equal(providerName('flutter'), 'Flutter');
  assert.equal(providerName('cpp'), 'C/C++');
  assert.equal(providerName('maven'), 'Apache Maven');
  assert.equal(providerName('gradle'), 'Gradle');
  assert.equal(providerName('cmake'), 'CMake');
  assert.equal(providerName('vcpkg'), 'vcpkg');
  assert.equal(providerName('git'), 'Git');
  assert.equal(providerName('gh'), 'GitHub CLI');
  assert.equal(providerName('git-lfs'), 'Git LFS');
  assert.equal(providerName('zig'), 'zig');
  assert.equal(operationLabel('deps.relocate'), '迁移缓存');
  assert.equal(operationLabel('custom.op'), 'custom.op');
  assert.equal(operationLabel(''), '操作');
  assert.equal(capabilityLabel('config'), '配置管理');
  assert.equal(capabilityLabel('zzz'), 'zzz');
  assert.equal(toolKindLabel('build-tool'), '构建工具');
  assert.equal(toolKindLabel('build'), '构建工具');
  assert.equal(toolKindLabel('package-manager'), '包管理器');
  assert.equal(toolKindLabel('runtime'), '运行时');
  assert.equal(toolKindLabel('compiler'), '编译器');
  assert.equal(toolKindLabel('weird'), 'weird');
  assert.equal(toolKindLabel(''), '工具');
  assert.equal(sourceLabel('managed'), 'Lambda 托管');
  assert.equal(sourceLabel('FLUTTER_ROOT'), 'FLUTTER_ROOT');
  assert.equal(sourceLabel('MAVEN_HOME'), 'MAVEN_HOME');
  assert.equal(sourceLabel('M2_HOME'), 'M2_HOME');
  assert.equal(sourceLabel('GRADLE_HOME'), 'GRADLE_HOME');
  assert.equal(sourceLabel('VCPKG_ROOT'), 'VCPKG_ROOT');
  assert.equal(sourceLabel('msvc'), 'MSVC');
  assert.equal(sourceLabel('unknown-src'), 'unknown-src');
  assert.equal(sourceLabel(''), '—');
  assert.equal(riskLabel('high'), '高风险');
  assert.equal(riskTone('high'), 'danger');
  assert.equal(riskTone('medium'), 'warning');
  assert.equal(riskTone('low'), 'ok');
  assert.equal(riskTone(''), 'muted');
});

test('icon renders static inline SVG and never reflects unknown names', () => {
  const out = String(icon('overview', 20));
  assert.match(out, /^<svg class="icon" width="20" height="20" viewBox="0 0 24 24"/);
  assert.ok(out.includes('<rect'));
  const evil = String(icon('"><script>alert(1)</script>', 16));
  assert.ok(!evil.includes('<script>'));
  assert.ok(evil.includes('<circle cx="12" cy="12" r="9"/>'));
});

test('translateLogLine translates the message while preserving timestamp and level', () => {
  setLocaleMode('en');
  try {
    assert.equal(
      translateLogLine('2026-01-02 03:04:05 [info] 正在刷新 Lambda 运行环境...'),
      '2026-01-02 03:04:05 [info] Refreshing Lambda runtime environment...',
    );
    assert.equal(
      translateLogLine('03:04:05 [info] 已激活 Go 1.24.0'),
      '03:04:05 [info] Activated Go 1.24.0',
    );
    // Lines without a timestamp/level prefix are translated as-is.
    assert.equal(
      translateLogLine('开始执行: 安装 Go 1.24.0'),
      'Started: Install Go 1.24.0',
    );
    // Already-English lines are left untouched.
    assert.equal(
      translateLogLine('2026-01-02 03:04:05 [info] plain output'),
      '2026-01-02 03:04:05 [info] plain output',
    );
  } finally {
    setLocaleMode('zh-CN');
  }
});
