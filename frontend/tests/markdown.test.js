import test from 'node:test';
import assert from 'node:assert/strict';

import { renderMarkdown } from '../dist/js/markdown.js';
import { SafeHtml } from '../dist/js/html.js';

const md = (source) => String(renderMarkdown(source));

test('renderMarkdown returns SafeHtml and renders headings and paragraphs', () => {
  const out = renderMarkdown('## 新增\n第一行\n第二行\n\n第二段');
  assert.ok(out instanceof SafeHtml);
  assert.equal(
    String(out),
    '<h2 class="md-h md-h2">新增</h2><p class="md-p">第一行<br>第二行</p><p class="md-p">第二段</p>',
  );
});

test('renderMarkdown renders inline code, emphasis, strikethrough and escapes markup', () => {
  assert.equal(md('`a < b` **粗体** *斜体* ~~删除~~'), '<p class="md-p"><code class="md-code-inline">a &lt; b</code> <strong>粗体</strong> <em>斜体</em> <del>删除</del></p>');
  assert.equal(md('<script>alert(1)</script>'), '<p class="md-p">&lt;script&gt;alert(1)&lt;/script&gt;</p>');
  assert.equal(md('snake_case_name'), '<p class="md-p">snake_case_name</p>');
  assert.equal(md('***粗斜***'), '<p class="md-p"><strong><em>粗斜</em></strong></p>');
});

test('renderMarkdown renders safe links and drops unsafe schemes', () => {
  const out = md('[发布页](https://github.com/jeanhua/lambda/releases "说明") 和 https://example.com/a。');
  assert.ok(out.includes('<a class="md-link" href="https://github.com/jeanhua/lambda/releases" title="说明" target="_blank" rel="noopener noreferrer" data-md-link="https://github.com/jeanhua/lambda/releases">发布页</a>'));
  assert.ok(out.includes('href="https://example.com/a"'));
  assert.ok(out.includes('。'));
  assert.ok(!md('[x](javascript:alert(1))').includes('href='));
  assert.ok(md('[x](javascript:alert(1))').includes('x'));
  assert.ok(!md('[x](data:text/html,<script>alert(1)</script>)').includes('href='));
  assert.ok(!md('![x](javascript:alert(1))').includes('<img'));
  assert.ok(md('[x](https://example.com/"onmouseover="alert(1))').includes('&quot;onmouseover=&quot;'));
  assert.ok(md('<https://example.com>').includes('data-md-link="https://example.com"'));
  assert.ok(md('<user@example.com>').includes('href="mailto:user@example.com"'));
});

test('renderMarkdown renders nested and ordered lists without breaking indentation', () => {
  const out = md('- 一级\n  - 二级\n  - 二级 B\n- 另一项');
  assert.equal(
    out,
    '<ul class="md-list"><li class="md-li">一级<ul class="md-list"><li class="md-li">二级</li><li class="md-li">二级 B</li></ul></li><li class="md-li">另一项</li></ul>',
  );
  assert.equal(
    md('3. 第三\n4. 第四'),
    '<ol class="md-list" start="3"><li class="md-li">第三</li><li class="md-li">第四</li></ol>',
  );
  assert.equal(
    md('- [x] 完成\n- [ ] 未完成'),
    '<ul class="md-list"><li class="md-li"><input class="md-task" type="checkbox" disabled checked> 完成</li><li class="md-li"><input class="md-task" type="checkbox" disabled> 未完成</li></ul>',
  );
});

test('renderMarkdown renders fenced code, blockquotes and horizontal rules', () => {
  const out = md('```go\nif a < b {\n}\n```');
  assert.equal(out, '<pre class="md-pre"><code class="md-code language-go">if a &lt; b {\n}</code></pre>');
  assert.equal(md('> 引用 **文字**'), '<blockquote class="md-quote"><p class="md-p">引用 <strong>文字</strong></p></blockquote>');
  assert.equal(md('前\n\n---\n\n后'), '<p class="md-p">前</p><hr class="md-hr"><p class="md-p">后</p>');
});

test('renderMarkdown renders simple GFM tables', () => {
  const out = md('| 名称 | 值 |\n| :--- | ---: |\n| a | **1** |');
  assert.equal(
    out,
    '<div class="md-table-wrap"><table class="md-table"><thead><tr><th class="md-align-left">名称</th><th class="md-align-right">值</th></tr></thead><tbody><tr><td class="md-align-left">a</td><td class="md-align-right"><strong>1</strong></td></tr></tbody></table></div>',
  );
});

test('renderMarkdown handles empty and real-world release notes', () => {
  assert.equal(md(''), '');
  assert.equal(md(null), '');
  const notes = '### 新增\n- 支持 `--install-root` 参数。\n- 修复 [问题](https://example.com/issues/1)。\n\n### 修复\n- 修复下载进度框闪烁问题。';
  const out = md(notes);
  assert.ok(out.startsWith('<h3 class="md-h md-h3">新增</h3>'));
  assert.ok(out.includes('<code class="md-code-inline">--install-root</code>'));
  assert.ok(out.includes('修复下载进度框闪烁问题。'));
});
