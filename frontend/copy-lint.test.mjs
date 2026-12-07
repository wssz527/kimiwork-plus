import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import test from 'node:test';

const HARD_BANNED = [
  /\bBYOK\b/i, /\bbyokSources\b/, /\bgetByokProfile\b/, /\bCDP\b/, /\bKTH\b/,
  /\bASAR\b/, /\bEd25519\b/, /有\s*usage\s*的/, /草稿与配置文件一致/, /启动接口不支持/, /不作数/,
];
const UX_JARGON = [
  /接管/, /凭据/, /测活/, /读回/, /改绑/, /回环/, /连接标识/, /账本/, /受管|未受托管/,
  /热更新|热更包/, /上游目录/, /未声明/, /本机面板服务/, /翻译宿主|宿主/,
  /旧别名|目录别名|model\s*别名/, /在途/, /兜底/, /探针/, /显式/, /明文/, /不含凭证/,
];
const HAN = /\p{Script=Han}/u;
const REGEX_PREFIX_KEYWORDS = new Set(['await', 'case', 'delete', 'in', 'instanceof', 'new', 'of', 'return', 'throw', 'typeof', 'void', 'yield']);
const CONTROL_HEADS = new Set(['catch', 'for', 'if', 'switch', 'while', 'with']);
const JS_ESCAPE = /\\(?:u\{([\da-f]+)\}|u([\da-f]{4})|x([\da-f]{2})|(\r\n|[\s\S]))/gi;
const ESCAPED_CHARACTER = { n: '\n', r: '\r', t: '\t', b: '\b', f: '\f', v: '\v', '\n': '', '\r': '', '\r\n': '' };

function javascriptCopy(source) {
  const fragments = [];
  const allowedLines = new Set();
  const lineStarts = [0, ...Array.from(source.matchAll(/\n/g), match => match.index + 1)];
  let cursor = 0;

  function lineAt(offset) {
    let lower = 0;
    let upper = lineStarts.length;
    while (lower + 1 < upper) {
      const middle = (lower + upper) >>> 1;
      if (lineStarts[middle] <= offset) lower = middle;
      else upper = middle;
    }
    return lower + 1;
  }

  function add(start, end) {
    const raw = source.slice(start, end);
    const escapes = [];
    let adjustment = 0;
    const text = raw.replace(JS_ESCAPE, (match, point, unicode, hex, escaped, index) => {
      const digits = point ?? unicode ?? hex;
      const value = digits === undefined ? (ESCAPED_CHARACTER[escaped] ?? escaped) : String.fromCodePoint(parseInt(digits, 16));
      adjustment += match.length - value.length;
      escapes.push({ end: index + match.length - adjustment, adjustment });
      return value;
    });
    // Identifier, keys, paths and URLs are deliberately outside the English-copy check.
    if (HAN.test(text) || /^[A-Za-z0-9][\w .:!?()'-]*\s+[\w .:!?()'-]+$/.test(text.trim())) {
      fragments.push({ text, lineAt: index => {
        const escape = escapes.findLast(entry => entry.end <= index);
        return lineAt(start + index + (escape?.adjustment ?? 0));
      } });
    }
  }

  function comment(end) {
    for (const match of source.slice(cursor, end).matchAll(/copy-lint-allow\b/g)) {
      allowedLines.add(lineAt(cursor + match.index));
    }
    cursor = end;
  }

  function skipRegex() {
    let inClass = false;
    while (++cursor < source.length) {
      const char = source[cursor];
      if (char === '\n') return;
      if (char === '\\') cursor++;
      else if (char === '[') inClass = true;
      else if (char === ']') inClass = false;
      else if (char === '/' && !inClass) {
        cursor++;
        while (/[a-z]/i.test(source[cursor] ?? '')) cursor++;
        return;
      }
    }
  }

  function literal(quote) {
    let start = ++cursor;
    while (cursor < source.length) {
      const char = source[cursor];
      if (char === '\\') {
        cursor += 2;
      } else if (char === quote) {
        add(start, cursor++);
        return;
      } else if (quote === '`' && source.startsWith('${', cursor)) {
        add(start, cursor);
        cursor += 2;
        code(true);
        start = cursor;
      } else {
        cursor++;
      }
    }
  }

  function code(interpolation = false) {
    let depth = 0;
    let expectsOperand = true;
    let controlHead = false;
    const parentheses = [];
    while (cursor < source.length) {
      const char = source[cursor];
      if (/\s/.test(char)) { cursor++; continue; }
      if (source.startsWith('//', cursor) || source.startsWith('#!', cursor)) {
        const end = source.indexOf('\n', cursor);
        comment(end < 0 ? source.length : end);
        continue;
      }
      if (source.startsWith('/*', cursor)) {
        const end = source.indexOf('*/', cursor + 2);
        comment(end < 0 ? source.length : end + 2);
        continue;
      }
      if (char === '"' || char === "'" || char === '`') {
        literal(char);
        expectsOperand = false;
      } else if (char === '/' && expectsOperand) {
        skipRegex();
        expectsOperand = false;
      } else if (/[\w$]/.test(char)) {
        const start = cursor++;
        while (/[\w$]/.test(source[cursor] ?? '')) cursor++;
        const word = source.slice(start, cursor);
        controlHead = CONTROL_HEADS.has(word);
        expectsOperand = REGEX_PREFIX_KEYWORDS.has(word);
        continue;
      } else {
        cursor++;
        if (char === '}' && depth === 0 && interpolation) return;
        if (char === '{') depth++;
        if (char === '}') depth--;
        if (char === '(') parentheses.push(controlHead);
        if ((char === '+' || char === '-') && source[cursor] === char) cursor++;
        else expectsOperand = char === ')' ? Boolean(parentheses.pop()) : !']}.'.includes(char);
      }
      controlHead = false;
    }
  }

  code();
  return { fragments, allowedLines };
}

const VOID_ELEMENTS = new Set('area base br col embed hr img input link meta param source track wbr'.split(' '));
const NAMED_ENTITIES = { amp: '&', apos: "'", gt: '>', lt: '<', nbsp: ' ', quot: '"' };

function htmlCopy(source) {
  const tokens = /<!--[\s\S]*?-->|<![^>]*>|<\/?[a-z](?:"[^"]*"|'[^']*'|[^'">])*?>|[^<]+|</gi;
  const fragments = [];
  const elements = [];
  let line = 1;
  let rawElement = null;
  for (const match of source.matchAll(tokens)) {
    const token = match[0];
    const startLine = line;
    line += token.split('\n').length - 1;
    const tag = /^<(\/?)([\w:-]+)/.exec(token);
    if (rawElement) {
      if (tag?.[1] === '/' && tag[2].toLowerCase() === rawElement) rawElement = null;
      continue;
    }
    if (token.startsWith('<!')) continue;
    function add(raw, offset, technical) {
      const text = raw.replace(/&(?:#(x[\da-f]+|\d+)|([a-z]+));/gi, (entity, code, name) => {
        if (!code) return NAMED_ENTITIES[name.toLowerCase()] ?? entity;
        const n = /^x/i.test(code) ? parseInt(code.slice(1), 16) : Number(code);
        return n <= 0x10FFFF ? String.fromCodePoint(n) : '\uFFFD';
      });
      const fragmentLine = startLine + token.slice(0, offset).split('\n').length - 1;
      fragments.push({ text, technical, lineAt: index => fragmentLine + text.slice(0, index).split('\n').length - 1 });
    }
    const inherited = elements.at(-1)?.technical ?? false;
    if (!tag) {
      add(token, 0, inherited);
      continue;
    }
    const name = tag[2].toLowerCase();
    if (tag[1]) {
      const index = elements.findLastIndex(element => element.name === name);
      if (index >= 0) elements.length = index;
      continue;
    }
    if (name === 'script' || name === 'style') {
      rawElement = name;
      continue;
    }
    const attrs = Array.from(token.slice(tag[0].length).matchAll(/([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g));
    const technical = inherited || (name === 'details' && attrs.some(([, attr, double, single, bare]) =>
      attr.toLowerCase() === 'data-technical-detail' && (double ?? single ?? bare) === 'true'));
    for (const attr of attrs) {
      if (!['title', 'placeholder', 'aria-label'].includes(attr[1].toLowerCase())) continue;
      const value = attr[2] ?? attr[3] ?? attr[4];
      if (value) add(value, tag[0].length + attr.index + attr[0].indexOf('=') + 1, technical);
    }
    if (!VOID_ELEMENTS.has(name) && !token.endsWith('/>')) elements.push({ name, technical });
  }
  return fragments;
}

function violations(file, fragments, allowedLines = new Set()) {
  const findings = [];
  for (const { text, lineAt, technical } of fragments) {
    for (const rule of technical ? HARD_BANNED : [...HARD_BANNED, ...UX_JARGON]) {
      for (const match of text.matchAll(new RegExp(rule.source, rule.flags + 'g'))) {
        const line = lineAt(match.index);
        if (allowedLines.has(line)) continue;
        const snippet = text.slice(Math.max(0, match.index - 45), match.index + match[0].length + 45).trim().replace(/\s+/g, ' ');
        findings.push(`${file}:${line} | ${match[0]} | ${snippet}`);
      }
    }
  }
  return [...new Set(findings)];
}

function javascriptViolations(file, source) {
  const { fragments, allowedLines } = javascriptCopy(source);
  const results = violations(file, fragments, allowedLines);
  if (allowedLines.size > 10) {
    results.push(`${file}:${[...allowedLines][10]} | copy-lint-allow | ${allowedLines.size} exempt lines (maximum 10)`);
  }
  return results;
}

function read(file) {
  return readFileSync(new URL('../' + file, import.meta.url), 'utf8');
}

function assertClean(findings) {
  assert.equal(findings.length, 0, '\n' + findings.join('\n'));
}

test('copy lint scans all frontend JavaScript', () => {
  const files = readdirSync(new URL('.', import.meta.url)).filter(file => file.endsWith('.js')).sort();
  assertClean(files.flatMap(file => javascriptViolations('frontend/' + file, read('frontend/' + file))));
});

test('copy lint scans the translation renderer', () => {
  const file = 'assets/injection/translation-renderer.v1.js';
  assertClean(javascriptViolations(file, read(file)));
});

test('copy lint scans index.html text and accessible labels', () => {
  const file = 'frontend/index.html';
  assertClean(violations(file, htmlCopy(read(file))));
});

test('copy scanner distinguishes visible copy, syntax and limited diagnostic exceptions', () => {
  const js = [
    '/* "凭据" */ // "测活"',
    'const pattern = /[\'"`接管]/;',
    'const key = "byok-kth-kimi/", action = "prepare-byok", path = "/api/byok";',
    'const sentence = "Enable BYOK models";',
    'const status = `获取 ${byokSources({ foo: `内嵌 ${1}`, bar: "需要凭据" })} 后可测活`;',
    String.raw`const label = '\u63a5\u7ba1';`,
    'const debug = "技术接管详情"; /* copy-lint-allow: technical-diagnostic */',
    'const runtime = "copy-lint-allow 接管";',
  ].join('\n');
  assert.deepEqual(javascriptViolations('f.js', js).map(record => record.split(' | ').slice(0, 2)), [
    ['f.js:4', 'BYOK'], ['f.js:5', '凭据'], ['f.js:5', '测活'], ['f.js:6', '接管'], ['f.js:8', '接管'],
  ]);
  const exempt = Array.from({ length: 11 }, () => '"接管"; // copy-lint-allow').join('\n');
  assert.deepEqual(javascriptViolations('f.js', exempt), ['f.js:11 | copy-lint-allow | 11 exempt lines (maximum 10)']);
  const html = [
    '<!-- 接管 --> <script>"明文"</script> <style>/*测活*/</style>',
    '<details data-technical-detail="true"><p title="凭据">CDP 检查</p></details>',
    '<div data-technical-detail="true" aria-label="接管">正常</div>',
    '<p title="正常 > 示例" placeholder="填入&#x51ED;&#x636E;">正常</p>',
  ].join('\n');
  assert.deepEqual(violations('f.html', htmlCopy(html)).map(record => record.split(' | ').slice(0, 2)), [
    ['f.html:2', 'CDP'], ['f.html:3', '接管'], ['f.html:4', '凭据'],
  ]);
});
