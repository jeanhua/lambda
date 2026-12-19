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
