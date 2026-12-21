import test from 'node:test';
import assert from 'node:assert/strict';

import {
  ACCENT_PRESETS,
  ACCENT_STORAGE_KEY,
  ACCENT_VAR_NAMES,
  applyAccent,
  applyDensity,
  applyMotion,
  applyStoredAppearance,
  deriveAccentPalette,
  getAccent,
  getDensity,
  getMotion,
  normalizeAccent,
  normalizeDensity,
  normalizeHexColor,
  normalizeMotion,
  parseAccent,
  setAccent,
  setDensity,
  setMotion,
} from '../dist/js/appearance.js';

function fakeRoot() {
  const props = new Map();
  return {
    dataset: {},
    style: {
      setProperty(name, value) { props.set(name, value); },
      removeProperty(name) { props.delete(name); },
      getPropertyValue(name) { return props.get(name) || ''; },
    },
    props,
  };
}

test('normalizeHexColor accepts short/long hex and rejects others', () => {
  assert.equal(normalizeHexColor('#AbC'), '#aabbcc');
  assert.equal(normalizeHexColor(' 12F '), '#1122ff');
  assert.equal(normalizeHexColor('#123456'), '#123456');
  assert.equal(normalizeHexColor('#12345'), null);
  assert.equal(normalizeHexColor('red'), null);
  assert.equal(normalizeHexColor(''), null);
});

test('normalizeAccent keeps presets, normalizes custom hex and falls back to cobalt', () => {
  assert.equal(normalizeAccent('Violet'), 'violet');
  assert.equal(normalizeAccent('#ABC'), '#aabbcc');
  assert.equal(normalizeAccent('not-a-color'), 'cobalt');
  assert.equal(normalizeAccent(null), 'cobalt');
});

test('parseAccent distinguishes presets from custom colours', () => {
  assert.deepEqual(parseAccent('teal'), { id: 'teal', label: '青碧', color: '#2dd4bf', custom: false });
  const custom = parseAccent('#123456');
  assert.equal(custom.id, 'custom');
  assert.equal(custom.custom, true);
  assert.equal(custom.color, '#123456');
  assert.equal(ACCENT_PRESETS.length >= 4, true);
});

test('deriveAccentPalette produces all brand variables with theme-aware values', () => {
  for (const theme of ['dark', 'light']) {
    const palette = deriveAccentPalette('#5875ff', theme);
    assert.deepEqual(Object.keys(palette), ACCENT_VAR_NAMES);
    for (const value of Object.values(palette)) {
      assert.ok(/^(#[0-9a-f]{6}|rgba\([^)]+\))$/.test(value), `${theme}: unexpected ${value}`);
    }
  }
  const dark = deriveAccentPalette('#5875ff', 'dark');
  const light = deriveAccentPalette('#5875ff', 'light');
  assert.equal(dark['--brand'], '#5875ff');
  assert.notEqual(dark['--brand-text'], light['--brand-text']);
  assert.deepEqual(deriveAccentPalette('invalid', 'dark'), {});
});

test('applyAccent sets dataset and only writes inline vars for custom colours', () => {
  const doc = { documentElement: fakeRoot() };
  applyAccent(doc, 'violet', 'dark');
  assert.equal(doc.documentElement.dataset.accent, 'violet');
  assert.equal(doc.documentElement.props.size, 0);

  applyAccent(doc, '#123456', 'light');
  assert.equal(doc.documentElement.dataset.accent, 'custom');
  assert.ok(doc.documentElement.props.size > 0);
  assert.equal(doc.documentElement.props.get('--brand'), deriveAccentPalette('#123456', 'light')['--brand']);

  // Switching back to a preset clears the inline overrides.
  applyAccent(doc, 'cobalt', 'light');
  assert.equal(doc.documentElement.dataset.accent, 'cobalt');
  assert.equal(doc.documentElement.props.size, 0);
});

test('density and motion normalize to supported values', () => {
  assert.equal(normalizeDensity('compact'), 'compact');
  assert.equal(normalizeDensity('weird'), 'comfortable');
  assert.equal(normalizeMotion('reduced'), 'reduced');
  assert.equal(normalizeMotion('nothing'), 'full');
  const doc = { documentElement: fakeRoot() };
  assert.equal(applyDensity(doc, 'compact'), 'compact');
  assert.equal(doc.documentElement.dataset.density, 'compact');
  assert.equal(applyMotion(doc, 'reduced'), 'reduced');
  assert.equal(doc.documentElement.dataset.motion, 'reduced');
});

test('storage getters are safe without localStorage and persist when available', () => {
  assert.equal(getAccent(), 'cobalt');
  assert.equal(getDensity(), 'comfortable');
  assert.equal(getMotion(), 'full');

  const store = new Map();
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem(key) { return store.has(key) ? store.get(key) : null; },
      setItem(key, value) { store.set(key, String(value)); },
    },
  });
  try {
    assert.equal(setAccent('#ABCDEF'), '#abcdef');
    assert.equal(setDensity('compact'), 'compact');
    assert.equal(setMotion('reduced'), 'reduced');
    assert.equal(store.get(ACCENT_STORAGE_KEY), '#abcdef');
    assert.equal(store.get('lambda.density'), 'compact');
    assert.equal(store.get('lambda.motion'), 'reduced');

    const doc = { documentElement: fakeRoot() };
    const applied = applyStoredAppearance(doc, 'dark');
    assert.deepEqual(applied, { accent: '#abcdef', density: 'compact', motion: 'reduced' });
    assert.equal(doc.documentElement.dataset.accent, 'custom');
    assert.equal(doc.documentElement.dataset.density, 'compact');
    assert.equal(doc.documentElement.dataset.motion, 'reduced');
  } finally {
    if (original) Object.defineProperty(globalThis, 'localStorage', original);
    else delete globalThis.localStorage;
  }
});
