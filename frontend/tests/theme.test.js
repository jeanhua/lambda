import test from 'node:test';
import assert from 'node:assert/strict';

import {
  parseColourRgb,
  readPageBackground,
  syncNativeWindowBackground,
} from '../dist/js/theme.js';

test('parseColourRgb parses hex and rgb() values', () => {
  assert.deepEqual(parseColourRgb('#0e0f12'), [14, 15, 18]);
  assert.deepEqual(parseColourRgb(' #F4F5F7 '), [244, 245, 247]);
  assert.deepEqual(parseColourRgb('#abc'), [170, 187, 204]);
  assert.deepEqual(parseColourRgb('rgb(14, 15, 18)'), [14, 15, 18]);
  assert.deepEqual(parseColourRgb('rgba(244, 245, 247, 0.82)'), [244, 245, 247]);
  assert.deepEqual(parseColourRgb('rgb(300, 5, 10)'), [255, 5, 10]);
});

test('parseColourRgb rejects unsupported values', () => {
  assert.equal(parseColourRgb(''), null);
  assert.equal(parseColourRgb(undefined), null);
  assert.equal(parseColourRgb('transparent'), null);
  assert.equal(parseColourRgb('#12'), null);
  assert.equal(parseColourRgb('rgb(a, b, c)'), null);
});

test('readPageBackground reads --bg from the document root', () => {
  const doc = { documentElement: {} };
  const styles = (value) => () => ({ getPropertyValue: (name) => (name === '--bg' ? value : '') });

  assert.deepEqual(readPageBackground(doc, styles('#f4f5f7')), [244, 245, 247]);
  assert.equal(readPageBackground(doc, styles('')), null);
  assert.equal(readPageBackground(null, styles('#fff')), null);
});

test('syncNativeWindowBackground sends each colour once and follows theme changes', () => {
  const doc = { documentElement: {} };
  let bg = '#f4f5f7';
  const getStyles = () => ({ getPropertyValue: (name) => (name === '--bg' ? bg : '') });
  const calls = [];
  const win = {
    wails: {
      Window: {
        SetBackgroundColour(r, g, b, a) {
          calls.push([r, g, b, a]);
          return Promise.resolve();
        },
      },
    },
  };

  assert.equal(syncNativeWindowBackground(win, doc, getStyles), true);
  assert.deepEqual(calls, [[244, 245, 247, 255]]);

  // Same colour again: skipped.
  assert.equal(syncNativeWindowBackground(win, doc, getStyles), false);
  assert.equal(calls.length, 1);

  // Theme switches to dark: sent once more.
  bg = '#0e0f12';
  assert.equal(syncNativeWindowBackground(win, doc, getStyles), true);
  assert.deepEqual(calls[1], [14, 15, 18, 255]);
  assert.equal(syncNativeWindowBackground(win, doc, getStyles), false);

  // Missing runtime API is ignored.
  assert.equal(syncNativeWindowBackground({}, doc, getStyles), false);
});

test('syncNativeWindowBackground retries after a failed call', async () => {
  const doc = { documentElement: {} };
  const getStyles = () => ({ getPropertyValue: () => '#0e0f12' });
  let fail = true;
  let calls = 0;
  const win = {
    wails: {
      Window: {
        SetBackgroundColour() {
          calls += 1;
          if (fail) return Promise.reject(new Error('runtime unavailable'));
          return Promise.resolve();
        },
      },
    },
  };

  assert.equal(syncNativeWindowBackground(win, doc, getStyles), true);
  await Promise.resolve();
  fail = false;
  assert.equal(syncNativeWindowBackground(win, doc, getStyles), true);
  await Promise.resolve();
  assert.equal(syncNativeWindowBackground(win, doc, getStyles), false);
  assert.equal(calls, 2);
});
