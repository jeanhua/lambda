import test from 'node:test';
import assert from 'node:assert/strict';

import { BRAND_PROVIDERS, hasBrandIcon, providerGlyph } from '../dist/js/brandicons.js';

test('every built-in provider renders an inline brand SVG', () => {
  for (const id of ['git', 'gh', 'python', 'uv', 'flutter', 'dotnet']) {
    assert.ok(BRAND_PROVIDERS.includes(id), `expected brand icon for ${id}`);
  }
  for (const id of BRAND_PROVIDERS) {
    assert.equal(hasBrandIcon(id), true, id);
    const out = String(providerGlyph(id));
    assert.match(out, /^<span class="provider-glyph provider-glyph--brand g-[a-z]+"/);
    assert.match(out, /<svg class="brand-icon" viewBox="[0-9 .]+"/);
    assert.ok(out.endsWith('</svg></span>'), id);
    assert.ok(!out.includes('currentColor'), `${id} should carry its own brand colors`);
    assert.ok(!/<script|onload=|javascript:/i.test(out), `${id} must stay static markup`);
  }
});

test('brand icons namespace their internal SVG ids and references', () => {
  for (const id of BRAND_PROVIDERS) {
    const out = String(providerGlyph(id));
    const refs = [...out.matchAll(/url\(#([^)]+)\)|href="#([^"]+)"/g)].map((m) => m[1] || m[2]);
    for (const ref of refs) {
      assert.ok(ref.startsWith(`lmb-${id}-`), `unprefixed SVG reference ${ref} in ${id}`);
    }
  }
});

test('unknown providers fall back to a short text glyph', () => {
  assert.equal(hasBrandIcon('zig'), false);
  assert.equal(String(providerGlyph('zig')), '<span class="provider-glyph" aria-hidden="true">ZI</span>');
  assert.equal(hasBrandIcon('git-lfs'), false);
  assert.equal(String(providerGlyph('git-lfs')), '<span class="provider-glyph" aria-hidden="true">GL</span>');
  assert.equal(String(providerGlyph('')), '<span class="provider-glyph" aria-hidden="true">?</span>');
  assert.equal(String(providerGlyph(null)), '<span class="provider-glyph" aria-hidden="true">?</span>');
});
