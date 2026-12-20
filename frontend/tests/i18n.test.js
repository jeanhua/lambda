import test from 'node:test';
import assert from 'node:assert/strict';

import {
  getLocale,
  getLocaleMode,
  getSupportedLocales,
  initLocale,
  onLocaleChange,
  resolveLocale,
  setLocaleMode,
  t,
  backendTranslations,
  translations,
} from '../dist/js/i18n.js';

function placeholders(text) {
  return [...String(text).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
}

test('Chinese is the source locale and English translations are complete', () => {
  // Node has no window/navigator, so the system locale falls back to zh-CN.
  assert.equal(resolveLocale('system'), 'zh-CN');
  const keys = Object.keys(translations);
  assert.ok(keys.length > 300, `expected a populated dictionary, got ${keys.length} entries`);
  for (const [key, value] of Object.entries(translations)) {
    assert.equal(typeof value, 'string', `translation for ${key} must be a string`);
    assert.ok(value.trim().length > 0, `translation for ${key} must not be empty`);
    assert.deepEqual(placeholders(value), placeholders(key), `placeholder mismatch for ${key}`);
  }
});

test('t returns source strings in zh-CN and English in en', () => {
  setLocaleMode('zh-CN');
  assert.equal(getLocale(), 'zh-CN');
  assert.equal(t('下载并更新'), '下载并更新');
  assert.equal(t('已是最新版本'), '已是最新版本');
  assert.equal(t('不存在的键'), '不存在的键');

  setLocaleMode('en');
  assert.equal(getLocale(), 'en');
  assert.equal(t('下载并更新'), 'Download & update');
  assert.equal(t('已是最新版本'), 'You are on the latest version');
  // Missing keys fall back to the readable Chinese source.
  assert.equal(t('不存在的键'), '不存在的键');
  // Non-string input is coerced safely.
  assert.equal(t(null), '');
  assert.equal(t(undefined), '');
});

test('t interpolates {name} placeholders and leaves unknown ones intact', () => {
  setLocaleMode('en');
  assert.equal(t('发现新版本 {version}', { version: 'v1.2.0' }), 'New version v1.2.0 available');
  assert.equal(t('当前版本 {version}', { version: 'v0.1.0' }), 'Current version v0.1.0');
  assert.equal(t('发现新版本 {version}', {}), 'New version {version} available');
  assert.equal(t('发现新版本 {version}', { other: 'x' }), 'New version {version} available');
  assert.equal(t('发现新版本 {version}', { version: 0 }), 'New version 0 available');
  assert.equal(t('当前版本 {version}', null), 'Current version {version}');
});

test('setLocaleMode normalizes invalid values to system', () => {
  setLocaleMode('fr-FR');
  assert.equal(getLocaleMode(), 'system');
  assert.equal(getLocale(), 'zh-CN');
  setLocaleMode('en');
  assert.equal(getLocaleMode(), 'en');
  setLocaleMode('zh-CN');
  assert.equal(getLocale(), 'zh-CN');
});

test('onLocaleChange notifies listeners until unsubscribed', () => {
  const seen = [];
  const off = onLocaleChange((locale) => seen.push(locale));
  setLocaleMode('en');
  setLocaleMode('zh-CN');
  off();
  setLocaleMode('en');
  assert.deepEqual(seen, ['en', 'zh-CN']);
  setLocaleMode('zh-CN');
});

test('a throwing listener does not block other listeners', () => {
  const calls = [];
  const offBad = onLocaleChange(() => {
    throw new Error('boom');
  });
  const offGood = onLocaleChange((locale) => calls.push(locale));
  const originalWarn = console.warn;
  console.warn = () => {};
  try {
    setLocaleMode('en');
  } finally {
    console.warn = originalWarn;
    offBad();
    offGood();
    setLocaleMode('zh-CN');
  }
  assert.deepEqual(calls, ['en']);
});

test('initLocale resets to the default system mode without storage', () => {
  setLocaleMode('en');
  const locale = initLocale();
  assert.equal(locale, 'zh-CN');
  assert.equal(getLocaleMode(), 'system');
  assert.equal(getLocale(), 'zh-CN');
});

test('resolveLocale follows an English system locale when window exists', () => {
  const originalWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');
  const originalNavigator = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  Object.defineProperty(globalThis, 'window', { value: {}, configurable: true });
  Object.defineProperty(globalThis, 'navigator', { value: { languages: ['zh-CN', 'en-US'] }, configurable: true });
  try {
    assert.equal(resolveLocale('system'), 'zh-CN');
    Object.defineProperty(globalThis, 'navigator', { value: { language: 'en-US' }, configurable: true });
    assert.equal(resolveLocale('system'), 'en');
    // Explicit choices always win over the system locale.
    assert.equal(resolveLocale('zh-CN'), 'zh-CN');
    assert.equal(resolveLocale('en'), 'en');
    Object.defineProperty(globalThis, 'navigator', { value: { language: 'ja-JP' }, configurable: true });
    assert.equal(resolveLocale('system'), 'zh-CN');
  } finally {
    if (originalWindow) Object.defineProperty(globalThis, 'window', originalWindow);
    else delete globalThis.window;
    if (originalNavigator) Object.defineProperty(globalThis, 'navigator', originalNavigator);
    else delete globalThis.navigator;
  }
});

test('getSupportedLocales returns a defensive copy', () => {
  const locales = getSupportedLocales();
  assert.deepEqual(locales, ['zh-CN', 'en']);
  locales.push('xx');
  assert.deepEqual(getSupportedLocales(), ['zh-CN', 'en']);
});

test('backend translations are populated and contain only English values', () => {
  const entries = Object.entries(backendTranslations);
  assert.ok(entries.length > 1000, `expected a populated backend dictionary, got ${entries.length} entries`);
  const cjk = /[　-〿㐀-鿿＀-￯]/;
  for (const [key, value] of entries) {
    assert.equal(typeof key, 'string');
    assert.equal(typeof value, 'string', `translation for ${key} must be a string`);
    assert.ok(value.trim().length > 0, `translation for ${key} must not be empty`);
    assert.ok(!cjk.test(value), `translation for ${key} still contains CJK text: ${value}`);
  }
});

test('t translates backend exact messages and format templates', () => {
  setLocaleMode('en');
  try {
    assert.equal(t('配置没有变化'), 'Configuration has no changes');
    // Go fmt verbs are matched as runtime values, including literal %% signs.
    assert.equal(t('无效的 Node.js 版本号 "18"'), 'Invalid Node.js version "18"');
    assert.equal(t('下载 Maven v3.9.9 (50%)'), 'Downloading Maven v3.9.9 (50%)');
    assert.equal(t('激活 Go 1.24.0'), 'Activate Go 1.24.0');
    assert.equal(t('应用「安装 Go 1.24.0」前自动备份'), 'Automatic backup before applying "Install Go 1.24.0"');
  } finally {
    setLocaleMode('zh-CN');
  }
});

test('t translates nested backend errors and joined lists recursively', () => {
  setLocaleMode('en');
  try {
    assert.equal(
      t('操作已完成，但激活环境失败: 执行 go env -w GOPROXY 失败: exit status 1；回滚失败：rollback boom'),
      'Operation completed, but activating the environment failed: Failed to run go env -w GOPROXY: exit status 1; Rollback failed: rollback boom',
    );
    assert.equal(t('Visual Studio Build Tools、CMake'), 'Visual Studio Build Tools, CMake');
    assert.equal(t('应用 2 项诊断优化：未检测到 CMake、未检测到 C/C++ 编译器'),
      'Apply 2 diagnostic fixes: CMake not detected, No C/C++ compiler detected');
  } finally {
    setLocaleMode('zh-CN');
  }
});

test('t handles fullwidth punctuation, parenthetical values and optimizer messages', () => {
  setLocaleMode('en');
  try {
    assert.equal(t('Go 1.24.0（linux/amd64）'), 'Go 1.24.0 (linux/amd64)');
    assert.equal(t('stable（Rust 1.80.0）'), 'stable (Rust 1.80.0)');
    assert.equal(t('手动优化：未检测到 C/C++ 编译器'), 'Manual fix: No C/C++ compiler detected');
    assert.equal(t('已优化：未检测到 CMake；另有 2 项已跳过'), 'Fixed CMake not detected; 2 more skipped');
    assert.equal(t('诊断项「未检测到 CMake」没有可用的优化方案'),
      'Diagnostic item "CMake not detected" has no available fix plan');
  } finally {
    setLocaleMode('zh-CN');
  }
});

test('t translates runtime suffix annotations and composed relocation messages', () => {
  setLocaleMode('en');
  try {
    assert.equal(
      t('Go 1.24.0 已安装到 /opt/go；已激活'),
      'Go 1.24.0 installed to /opt/go; activated',
    );
    assert.equal(
      t('已将「npm 缓存」迁移到 /opt/new（约 12.3 MB）；旧目录未能完全删除，请手动检查'),
      'Relocated "npm cache" to /opt/new (about 12.3 MB); old directory could not be fully deleted; check it manually',
    );
    assert.equal(
      t('已将「npm 缓存」迁移到 /opt/new（约 12.3 MB），并已删除旧目录'),
      'Relocated "npm cache" to /opt/new (about 12.3 MB), and old directory deleted',
    );
    assert.equal(
      t('环境变量 GOPROXY 校验失败（期望 /opt/new，实际 /old）；已恢复原环境变量与工具链选择'),
      'Environment variable GOPROXY verification failed (expected /opt/new, actual /old); original environment variables and toolchain selections restored',
    );
    assert.equal(
      t('读取 /opt/new 失败: boom（已恢复原配置并清理新位置副本）'),
      'Failed to read /opt/new: boom (original configuration restored and copy at new location cleaned up)',
    );
  } finally {
    setLocaleMode('zh-CN');
  }
});

test('t translates dynamically composed install plan titles', () => {
  setLocaleMode('en');
  try {
    assert.equal(t('安装 GCC（MSYS2 MinGW-w64）'), 'Install GCC (MSYS2 MinGW-w64)');
    assert.equal(t('手动安装 MSVC Build Tools'), 'Manually install MSVC Build Tools');
    assert.equal(t('安装推荐的 CMake'), 'Install recommended CMake');
    assert.equal(t('手动安装推荐的 C / C++ 工具链'), 'Manually install recommended C / C++ toolchain');
    assert.equal(
      t('通过 Homebrew 安装推荐的 C / C++ 工具链'),
      'Install recommended C / C++ toolchain via Homebrew',
    );
  } finally {
    setLocaleMode('zh-CN');
  }
});

test('t translates concatenated title prefixes and activation notes', () => {
  setLocaleMode('en');
  try {
    assert.equal(t('迁移缓存: Go 构建缓存'), 'Relocate cache: Go build cache');
    assert.equal(t('迁移目录: Go 工作区（GOPATH）'), 'Relocate directory: Go workspace (GOPATH)');
    assert.equal(
      t('开始执行: 迁移缓存: Go 构建缓存'),
      'Started: Relocate cache: Go build cache',
    );
    assert.equal(
      t('该安装不支持自动激活：由官方 .NET SDK 发行包安装；激活时会设置 DOTNET_ROOT 并加入 PATH。'),
      'This installation does not support automatic activation: Installed from the official .NET SDK release package; activation sets DOTNET_ROOT and adds it to PATH.',
    );
  } finally {
    setLocaleMode('zh-CN');
  }
});

test('backend translations restore Chinese after switching back to zh-CN', () => {
  setLocaleMode('en');
  assert.equal(t('配置没有变化'), 'Configuration has no changes');
  setLocaleMode('zh-CN');
  assert.equal(t('配置没有变化'), '配置没有变化');
  assert.equal(t('Go 1.24.0（linux/amd64）'), 'Go 1.24.0（linux/amd64）');
});
