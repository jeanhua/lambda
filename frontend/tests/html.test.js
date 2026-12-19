import test from 'node:test';
import assert from 'node:assert/strict';

import { escapeHtml, html, raw, toHtml, SafeHtml } from '../dist/js/html.js';

test('escapeHtml escapes the five markup-sensitive characters', () => {
  assert.equal(escapeHtml(`<a href="x" title='y'>&</a>`), '&lt;a href=&quot;x&quot; title=&#39;y&#39;&gt;&amp;&lt;/a&gt;');
  assert.equal(escapeHtml(''), '');
  assert.equal(escapeHtml(null), '');
  assert.equal(escapeHtml(undefined), '');
  assert.equal(escapeHtml(0), '0');
  assert.equal(escapeHtml('plain 中文'), 'plain 中文');
});

test('html`` escapes interpolated values in text and attribute positions', () => {
  const evil = `<img src=x onerror="alert('x')">&`;
  const out = String(html`<div title="${evil}">${evil}</div>`);
  assert.equal(
    out,
    '<div title="&lt;img src=x onerror=&quot;alert(&#39;x&#39;)&quot;&gt;&amp;">&lt;img src=x onerror=&quot;alert(&#39;x&#39;)&quot;&gt;&amp;</div>',
  );
});

test('html`` nests SafeHtml and flattens arrays without double escaping', () => {
  const items = [1, 2, 3].map((n) => html`<li data-n="${n}">&lt;${n}</li>`);
  const out = String(html`<ul>${items}</ul>`);
  assert.equal(out, '<ul><li data-n="1">&lt;1</li><li data-n="2">&lt;2</li><li data-n="3">&lt;3</li></ul>');
  assert.equal(String(html`<p>${raw('<b>trusted</b>')}</p>`), '<p><b>trusted</b></p>');
  const nested = html`<div>${html`<span>${'<x>'}</span>`}</div>`;
  assert.ok(nested instanceof SafeHtml);
  assert.equal(nested.toString(), '<div><span>&lt;x&gt;</span></div>');
});

test('html`` skips nullish and boolean values but keeps numbers', () => {
  const out = String(html`[${null},${undefined},${false},${true},${0},${'a'}]`);
  assert.equal(out, '[,,,,0,a]'); // null/undefined/false/true all render empty
  assert.equal(String(html`${null}${undefined}${false}${true}${0}`), '0');
});

test('toHtml passes SafeHtml through and escapes plain strings', () => {
  const safe = html`<b>${'<script>'}</b>`;
  assert.equal(toHtml(safe), '<b>&lt;script&gt;</b>');
  assert.equal(toHtml('<script>alert(1)</script>'), '&lt;script&gt;alert(1)&lt;/script&gt;');
});

test('raw() wraps plain values and is idempotent for SafeHtml', () => {
  const a = raw('<i>x</i>');
  assert.ok(a instanceof SafeHtml);
  assert.equal(String(a), '<i>x</i>');
  assert.equal(raw(a), a);
  assert.equal(String(raw(42)), '42');
  assert.equal(String(raw(null)), '');
});
