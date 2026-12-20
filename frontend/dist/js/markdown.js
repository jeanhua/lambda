// Minimal, dependency-free Markdown renderer for release notes. Raw HTML in
// the source is escaped, and only http(s)/mailto links are emitted as anchors,
// so untrusted release bodies can never inject markup or script URLs.

import { escapeHtml, raw } from './html.js';

const ESCAPABLE = /[\\`*_{}\[\]()#+\-.!|~<>]/;

/**
 * Render a Markdown string to a SafeHtml fragment.
 * Supports headings, paragraphs, fenced code, blockquotes, lists, tables,
 * horizontal rules and the common inline syntax used in release notes.
 */
export function renderMarkdown(source) {
  const text = String(source ?? '').replace(/\r\n?/g, '\n').replace(/\t/g, '    ');
  const blocks = parseBlocks(text.split('\n'));
  return raw(blocks.map((block) => block.html).join(''));
}

// ---- Block parsing ---------------------------------------------------------

function isBlank(line) {
  return /^\s*$/.test(line || '');
}

function leadingSpaces(line) {
  const match = /^ */.exec(line || '');
  return match ? match[0].length : 0;
}

function dedent(line, amount) {
  let count = 0;
  while (count < amount && line[count] === ' ') count++;
  return line.slice(count);
}

function fenceStart(line) {
  const match = /^ {0,3}(`{3,}|~{3,})([^\n]*)$/.exec(line || '');
  if (!match) return null;
  const char = match[1][0];
  const info = match[2].trim();
  if (char === '`' && info.includes('`')) return null;
  return { char, len: match[1].length, info };
}

function isFenceEnd(line, char, len) {
  const match = /^ {0,3}(`{3,}|~{3,})\s*$/.exec(line || '');
  return !!match && match[1][0] === char && match[1].length >= len;
}

function parseHeading(line) {
  const match = /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?[ \t]*$/.exec(line || '');
  if (!match) return null;
  const text = (match[2] || '').replace(/[ \t]+#+[ \t]*$/, '').trim();
  return { level: match[1].length, text };
}

function isHorizontalRule(line) {
  return /^ {0,3}(?:\*(?:[ \t]*\*){2,}|-(?:[ \t]*-){2,}|_(?:[ \t]*_){2,})[ \t]*$/.test(line || '');
}

function isQuoteLine(line) {
  return /^ {0,3}>/.test(line || '');
}

function stripQuote(line) {
  return String(line || '').replace(/^ {0,3}> ?/, '');
}

const UL_MARKER = /^( *)([-+*])( +)(.*)$/;
const OL_MARKER = /^( *)(\d{1,9})([.)])( +)(.*)$/;

function matchListMarker(line) {
  const ul = UL_MARKER.exec(line || '');
  if (ul) {
    return {
      indent: ul[1].length,
      ordered: false,
      number: 1,
      content: ul[4],
      contentIndent: ul[1].length + 1 + ul[3].length,
    };
  }
  const ol = OL_MARKER.exec(line || '');
  if (ol) {
    return {
      indent: ol[1].length,
      ordered: true,
      number: Number(ol[2]),
      content: ol[5],
      contentIndent: ol[1].length + ol[2].length + 1 + ol[4].length,
    };
  }
  return null;
}

function isBlockStarter(line) {
  return !!(fenceStart(line) || parseHeading(line) || isHorizontalRule(line) || isQuoteLine(line) || matchListMarker(line));
}

function parseBlocks(lines) {
  const blocks = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];

    if (isBlank(line)) {
      i++;
      continue;
    }

    const fence = fenceStart(line);
    if (fence) {
      i++;
      const code = [];
      while (i < lines.length && !isFenceEnd(lines[i], fence.char, fence.len)) {
        code.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      const langMatch = /^([A-Za-z0-9_+#.-]+)/.exec(fence.info);
      const langClass = langMatch ? ` language-${langMatch[1]}` : '';
      blocks.push({
        type: 'code',
        html: `<pre class="md-pre"><code class="md-code${langClass}">${escapeHtml(code.join('\n'))}</code></pre>`,
      });
      continue;
    }

    const heading = parseHeading(line);
    if (heading) {
      blocks.push({
        type: 'heading',
        html: `<h${heading.level} class="md-h md-h${heading.level}">${renderInline(heading.text)}</h${heading.level}>`,
      });
      i++;
      continue;
    }

    if (isHorizontalRule(line)) {
      blocks.push({ type: 'hr', html: '<hr class="md-hr">' });
      i++;
      continue;
    }

    if (isQuoteLine(line)) {
      const inner = [];
      while (i < lines.length) {
        if (isQuoteLine(lines[i])) {
          inner.push(stripQuote(lines[i]));
          i++;
        } else if (isBlank(lines[i]) && i + 1 < lines.length && isQuoteLine(lines[i + 1])) {
          inner.push('');
          i++;
        } else {
          break;
        }
      }
      const innerHtml = parseBlocks(inner).map((block) => block.html).join('');
      blocks.push({ type: 'quote', html: `<blockquote class="md-quote">${innerHtml}</blockquote>` });
      continue;
    }

    if (matchListMarker(line)) {
      const list = parseList(lines, i);
      blocks.push({ type: 'list', html: list.html });
      i = list.next;
      continue;
    }

    if (isTableStart(lines, i)) {
      const table = parseTable(lines, i);
      blocks.push({ type: 'table', html: table.html });
      i = table.next;
      continue;
    }

    const paraLines = [line];
    i++;
    while (i < lines.length) {
      const next = lines[i];
      if (isBlank(next) || isBlockStarter(next) || isTableStart(lines, i)) break;
      paraLines.push(next);
      i++;
    }
    const inner = renderInline(paraLines.join('\n'));
    blocks.push({ type: 'paragraph', inner, html: `<p class="md-p">${inner}</p>` });
  }
  return blocks;
}

function parseList(lines, start) {
  const first = matchListMarker(lines[start]);
  const baseIndent = first.indent;
  const ordered = first.ordered;
  const startNumber = first.number;
  const items = [];
  let i = start;
  let ended = false;

  while (i < lines.length && !ended) {
    const marker = matchListMarker(lines[i]);
    if (!marker || marker.indent !== baseIndent || marker.ordered !== ordered) break;
    const contentIndent = Math.max(marker.contentIndent, baseIndent + 2);
    const itemLines = [marker.content];
    i++;

    while (i < lines.length) {
      const line = lines[i];

      if (isBlank(line)) {
        let j = i + 1;
        while (j < lines.length && isBlank(lines[j])) j++;
        if (j >= lines.length) {
          i = j;
          break;
        }
        const nextMarker = matchListMarker(lines[j]);
        if (nextMarker && nextMarker.indent === baseIndent) {
          if (nextMarker.ordered === ordered) {
            i = j;
            break;
          }
          ended = true;
          i = j;
          break;
        }
        if (leadingSpaces(lines[j]) > baseIndent) {
          itemLines.push('');
          i++;
          continue;
        }
        ended = true;
        break;
      }

      const nextMarker = matchListMarker(line);
      if (nextMarker) {
        if (nextMarker.indent === baseIndent) {
          if (nextMarker.ordered === ordered) break;
          ended = true;
          break;
        }
        if (nextMarker.indent < baseIndent) {
          ended = true;
          break;
        }
        itemLines.push(dedent(line, contentIndent));
        i++;
        continue;
      }

      if (leadingSpaces(line) > baseIndent) {
        itemLines.push(dedent(line, contentIndent));
        i++;
        continue;
      }

      if (isBlockStarter(line)) {
        ended = true;
        break;
      }

      // Lazy continuation of the item's paragraph.
      itemLines.push(line);
      i++;
    }

    items.push(itemLines);
    if (ended) break;
    if (i >= lines.length) break;
    const next = matchListMarker(lines[i]);
    if (!next || next.indent !== baseIndent || next.ordered !== ordered) break;
  }

  const tag = ordered ? 'ol' : 'ul';
  const startAttr = ordered && startNumber !== 1 ? ` start="${startNumber}"` : '';
  const itemsHtml = items.map((itemLines) => renderListItem(itemLines)).join('');
  return { html: `<${tag} class="md-list"${startAttr}>${itemsHtml}</${tag}>`, next: i };
}

function renderListItem(itemLines) {
  const lines = itemLines.slice();
  while (lines.length && isBlank(lines[0])) lines.shift();
  while (lines.length && isBlank(lines[lines.length - 1])) lines.pop();
  if (lines.length === 0) return '<li class="md-li"></li>';

  let checkbox = '';
  const task = /^\[([ xX])\]\s+(.*)$/.exec(lines[0]);
  if (task) {
    checkbox = `<input class="md-task" type="checkbox" disabled${task[1] !== ' ' ? ' checked' : ''}> `;
    lines[0] = task[2];
  }

  const blocks = parseBlocks(lines);
  let inner = '';
  blocks.forEach((block, idx) => {
    if (idx === 0 && block.type === 'paragraph') {
      inner += `${checkbox}${block.inner}`;
    } else {
      if (idx === 0 && checkbox) inner += checkbox;
      inner += block.html;
    }
  });
  return `<li class="md-li">${inner}</li>`;
}

// ---- Tables ----------------------------------------------------------------

function splitTableRow(line) {
  let text = String(line || '').trim();
  if (text.startsWith('|')) text = text.slice(1);
  if (text.endsWith('|') && !text.endsWith('\\|')) text = text.slice(0, -1);
  const cells = [];
  let current = '';
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === '\\' && text[i + 1] === '|') {
      current += '|';
      i++;
      continue;
    }
    if (ch === '|') {
      cells.push(current.trim());
      current = '';
      continue;
    }
    current += ch;
  }
  cells.push(current.trim());
  return cells;
}

function tableAlignments(line) {
  if (!line || !line.includes('|')) return null;
  const cells = splitTableRow(line);
  if (cells.length === 0) return null;
  const aligns = [];
  for (const cell of cells) {
    if (!/^:?-+:?$/.test(cell)) return null;
    const left = cell.startsWith(':');
    const right = cell.endsWith(':');
    aligns.push(left && right ? 'center' : right ? 'right' : left ? 'left' : '');
  }
  return aligns;
}

function isTableStart(lines, i) {
  if (i + 1 >= lines.length) return false;
  const head = lines[i];
  if (!head || !head.includes('|')) return false;
  const aligns = tableAlignments(lines[i + 1]);
  if (!aligns) return false;
  return splitTableRow(head).length === aligns.length;
}

function parseTable(lines, start) {
  const headers = splitTableRow(lines[start]);
  const aligns = tableAlignments(lines[start + 1]) || [];
  const rows = [];
  let i = start + 2;
  while (i < lines.length) {
    const line = lines[i];
    if (isBlank(line) || !line.includes('|') || isBlockStarter(line)) break;
    rows.push(splitTableRow(line));
    i++;
  }
  const alignClass = (idx) => (aligns[idx] ? ` class="md-align-${aligns[idx]}"` : '');
  const headHtml = headers.map((cell, idx) => `<th${alignClass(idx)}>${renderInline(cell)}</th>`).join('');
  const bodyHtml = rows.map((cells) => {
    const normalized = headers.map((_, idx) => cells[idx] ?? '');
    return `<tr>${normalized.map((cell, idx) => `<td${alignClass(idx)}>${renderInline(cell)}</td>`).join('')}</tr>`;
  }).join('');
  const table = `<div class="md-table-wrap"><table class="md-table"><thead><tr>${headHtml}</tr></thead>${bodyHtml ? `<tbody>${bodyHtml}</tbody>` : ''}</table></div>`;
  return { html: table, next: i };
}

// ---- Inline parsing --------------------------------------------------------

function renderInline(text) {
  const src = String(text ?? '');
  let out = '';
  let i = 0;

  while (i < src.length) {
    const ch = src[i];

    if (ch === '\\') {
      const next = src[i + 1];
      if (next === '\n') {
        out += '<br>';
        i += 2;
        continue;
      }
      if (next && ESCAPABLE.test(next)) {
        out += escapeHtml(next);
        i += 2;
        continue;
      }
      out += '\\';
      i++;
      continue;
    }

    if (ch === '\n') {
      out = out.replace(/ +$/, '');
      out += '<br>';
      i++;
      continue;
    }

    if (ch === '`') {
      let run = 1;
      while (src[i + run] === '`') run++;
      const marker = '`'.repeat(run);
      const close = src.indexOf(marker, i + run);
      if (close !== -1) {
        let code = src.slice(i + run, close);
        if (code.length >= 2 && code.startsWith(' ') && code.endsWith(' ') && code.trim() !== '') {
          code = code.slice(1, -1);
        }
        out += `<code class="md-code-inline">${escapeHtml(code)}</code>`;
        i = close + run;
        continue;
      }
      out += escapeHtml(marker);
      i += run;
      continue;
    }

    if (ch === '!' && src[i + 1] === '[') {
      const link = parseLink(src, i + 1);
      if (link) {
        const url = sanitizeUrl(link.url);
        const altText = plainInline(link.label);
        if (url) {
          const titleAttr = link.title ? ` title="${escapeHtml(link.title)}"` : '';
          out += `<img class="md-img" src="${escapeHtml(url)}" alt="${escapeHtml(altText)}"${titleAttr} loading="lazy" referrerpolicy="no-referrer">`;
        } else {
          out += escapeHtml(altText);
        }
        i = link.end;
        continue;
      }
    }

    if (ch === '[') {
      const link = parseLink(src, i);
      if (link) {
        const url = sanitizeUrl(link.url);
        if (url) {
          out += anchorHtml(url, renderInline(link.label), link.title);
        } else {
          out += renderInline(link.label);
        }
        i = link.end;
        continue;
      }
    }

    if (ch === '<') {
      const auto = parseAutolink(src, i);
      if (auto) {
        out += auto.html;
        i = auto.end;
        continue;
      }
      out += '&lt;';
      i++;
      continue;
    }

    if (ch === 'h' && /^https?:\/\//.test(src.slice(i, i + 8))
      && (i === 0 || /[\s(（\[,，]/.test(src[i - 1]))) {
      const urlMatch = /^https?:\/\/[^\s<>]+/.exec(src.slice(i));
      if (urlMatch) {
        const url = trimUrlPunctuation(urlMatch[0]);
        if (url.length > 8) {
          out += anchorHtml(url, escapeHtml(url), '');
          i += url.length;
          continue;
        }
      }
    }

    if (ch === '*' || ch === '_' || ch === '~') {
      const emphasis = parseEmphasis(src, i);
      if (emphasis) {
        out += emphasis.html;
        i = emphasis.end;
        continue;
      }
    }

    out += escapeHtml(ch);
    i++;
  }

  return out;
}

function anchorHtml(href, labelHtml, title) {
  const titleAttr = title ? ` title="${escapeHtml(title)}"` : '';
  const escaped = escapeHtml(href);
  return `<a class="md-link" href="${escaped}"${titleAttr} target="_blank" rel="noopener noreferrer" data-md-link="${escaped}">${labelHtml}</a>`;
}

function sanitizeUrl(value) {
  let url = String(value ?? '').trim();
  if (!url) return '';
  if (url.startsWith('//')) url = `https:${url}`;
  if (/[\u0000-\u001f\u007f]/.test(url)) return '';
  const match = /^([A-Za-z][A-Za-z0-9+.-]*):/.exec(url);
  if (!match) return '';
  const scheme = match[1].toLowerCase();
  if (scheme !== 'http' && scheme !== 'https' && scheme !== 'mailto') return '';
  return url;
}

function plainInline(value) {
  return String(value ?? '')
    .replace(/`([^`]*)`/g, '$1')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/[*_~]+/g, '')
    .replace(/\\([\\`*_{}\[\]()#+\-.!|~<>])/g, '$1');
}

function parseAutolink(src, start) {
  const rest = src.slice(start);
  const direct = /^<((?:https?:\/\/|mailto:)[^\s<>]+)>/.exec(rest);
  if (direct) {
    const label = direct[1].startsWith('mailto:') ? direct[1].slice(7) : direct[1];
    const url = sanitizeUrl(direct[1]);
    if (url) {
      return { html: anchorHtml(url, escapeHtml(label), ''), end: start + direct[0].length };
    }
  }
  const email = /^<([A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+)>/.exec(rest);
  if (email) {
    const href = `mailto:${email[1]}`;
    return { html: anchorHtml(href, escapeHtml(email[1]), ''), end: start + email[0].length };
  }
  return null;
}

function trimUrlPunctuation(url) {
  let out = url;
  const trimTail = () => {
    while (/[.,;:!?，。；：！？]$/.test(out)) out = out.slice(0, -1);
  };
  trimTail();
  while (out.endsWith(')')) {
    const opens = (out.match(/\(/g) || []).length;
    const closes = (out.match(/\)/g) || []).length;
    if (closes <= opens) break;
    out = out.slice(0, -1);
  }
  trimTail();
  return out;
}

function parseEmphasis(src, start) {
  const ch = src[start];

  if (ch === '~') {
    if (src[start + 1] !== '~') return null;
    const close = findClosing(src, start + 2, '~~', ch);
    if (close === -1) return null;
    return { html: `<del>${renderInline(src.slice(start + 2, close))}</del>`, end: close + 2 };
  }

  if (src[start + 1] === ch && src[start + 2] === ch) {
    const marker = ch.repeat(3);
    const close = findClosing(src, start + 3, marker, ch);
    if (close !== -1) {
      const inner = src.slice(start + 3, close);
      if (inner) {
        return { html: `<strong><em>${renderInline(inner)}</em></strong>`, end: close + 3 };
      }
    }
  }

  const double = src[start + 1] === ch;
  const marker = double ? ch + ch : ch;
  const next = src[start + marker.length];
  if (!next || /\s/.test(next)) return null;
  if (ch === '_' && start > 0 && /[A-Za-z0-9]/.test(src[start - 1])) return null;
  const close = findClosing(src, start + marker.length, marker, ch);
  if (close === -1) return null;
  const inner = src.slice(start + marker.length, close);
  if (!inner) return null;
  const tag = double ? 'strong' : 'em';
  return { html: `<${tag}>${renderInline(inner)}</${tag}>`, end: close + marker.length };
}

function findClosing(src, from, marker, ch) {
  let idx = from;
  while (idx < src.length) {
    idx = src.indexOf(marker, idx);
    if (idx === -1) return -1;
    let backslashes = 0;
    for (let k = idx - 1; k >= 0 && src[k] === '\\'; k--) backslashes++;
    if (backslashes % 2 === 1) {
      idx += marker.length;
      continue;
    }
    const after = src[idx + marker.length];
    const before = src[idx - 1];
    if (idx > from && before !== undefined && !/\s/.test(before)) {
      if (ch === '_' && after && /[A-Za-z0-9]/.test(after)) {
        idx += marker.length;
        continue;
      }
      if (marker.length === 1 && (before === ch || after === ch)) {
        idx += marker.length;
        continue;
      }
      return idx;
    }
    idx += marker.length;
  }
  return -1;
}

function parseLink(src, start) {
  if (src[start] !== '[') return null;
  const labelEnd = findClosingBracket(src, start);
  if (labelEnd === -1 || src[labelEnd + 1] !== '(') return null;
  const dest = parseLinkDestination(src, labelEnd + 1);
  if (!dest) return null;
  return {
    label: src.slice(start + 1, labelEnd),
    url: dest.url,
    title: dest.title,
    end: dest.end,
  };
}

function findClosingBracket(src, start) {
  let depth = 0;
  for (let i = start; i < src.length; i++) {
    const ch = src[i];
    if (ch === '\\') {
      i++;
      continue;
    }
    if (ch === '`') {
      let run = 1;
      while (src[i + run] === '`') run++;
      const marker = '`'.repeat(run);
      const close = src.indexOf(marker, i + run);
      if (close !== -1) {
        i = close + run - 1;
        continue;
      }
    }
    if (ch === '[') depth++;
    else if (ch === ']') {
      depth--;
      if (depth === 0) return i;
    }
  }
  return -1;
}

function parseLinkDestination(src, parenIndex) {
  let i = parenIndex + 1;
  const len = src.length;
  while (i < len && /\s/.test(src[i])) i++;

  let url = '';
  if (src[i] === '<') {
    const endAngle = src.indexOf('>', i + 1);
    if (endAngle === -1) return null;
    url = src.slice(i + 1, endAngle);
    i = endAngle + 1;
  } else {
    let depth = 0;
    const urlStart = i;
    while (i < len) {
      const ch = src[i];
      if (ch === '\\' && i + 1 < len) {
        i += 2;
        continue;
      }
      if (/\s/.test(ch) && depth === 0) break;
      if (ch === '(') depth++;
      else if (ch === ')') {
        if (depth === 0) break;
        depth--;
      }
      i++;
    }
    url = src.slice(urlStart, i);
  }

  while (i < len && /\s/.test(src[i])) i++;
  let title = '';
  if (src[i] === '"' || src[i] === "'") {
    const quote = src[i];
    i++;
    while (i < len) {
      const ch = src[i];
      if (ch === '\\' && i + 1 < len) {
        title += src[i + 1];
        i += 2;
        continue;
      }
      if (ch === quote) {
        i++;
        break;
      }
      title += ch;
      i++;
    }
    while (i < len && /\s/.test(src[i])) i++;
  }
  if (src[i] !== ')') return null;
  return {
    url: url.replace(/\\([\\`*_{}\[\]()#+\-.!|~<>])/g, '$1'),
    title,
    end: i + 1,
  };
}
