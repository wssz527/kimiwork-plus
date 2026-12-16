import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const rendererSource = readFileSync(new URL('../assets/injection/translation-renderer.v1.js', import.meta.url), 'utf8');
const sidebarSource = readFileSync(new URL('../assets/injection/sidebar-menu.v1.js', import.meta.url), 'utf8');

function matchesCompoundSelector(el, selector) {
  if (!el || el.nodeType !== 1) return false;
  const trimmed = selector.trim();
  if (!trimmed) return false;
  if (trimmed.startsWith('[')) {
    const attrMatch = /^\[([A-Za-z0-9_-]+)(?:="([^"]*)")?\]$/.exec(trimmed);
    if (!attrMatch) return false;
    const val = el.getAttribute(attrMatch[1]);
    return attrMatch[2] === undefined ? val !== null : val === attrMatch[2];
  }
  const tokens = trimmed.match(/(\.[A-Za-z0-9_-]+|#[A-Za-z0-9_-]+|\[[^\]]+\]|[a-zA-Z][a-zA-Z0-9-]*)/g);
  if (!tokens) return false;
  for (const token of tokens) {
    if (token.startsWith('.')) {
      if (!el.classList.contains(token.slice(1))) return false;
    } else if (token.startsWith('#')) {
      if (el.id !== token.slice(1)) return false;
    } else if (token.startsWith('[')) {
      if (!matchesCompoundSelector(el, token)) return false;
    } else if (el.tagName.toLowerCase() !== token.toLowerCase()) {
      return false;
    }
  }
  return true;
}

function matchesSimpleSelector(el, selector) {
  const parts = selector.trim().split(/\s+/).filter(Boolean);
  if (!parts.length) return false;
  if (!matchesCompoundSelector(el, parts[parts.length - 1])) return false;
  let cur = el.parentElement;
  for (let i = parts.length - 2; i >= 0; i -= 1) {
    while (cur && !matchesCompoundSelector(cur, parts[i])) {
      cur = cur.parentElement;
    }
    if (!cur) return false;
    cur = cur.parentElement;
  }
  return true;
}

function createFakeDom() {
  const observers = [];

  class FakeClassList {
    constructor(owner) {
      this._owner = owner;
      this._set = new Set();
    }
    _syncFromString(str) {
      this._set = new Set(String(str || '').split(/\s+/).filter(Boolean));
    }
    _toString() {
      return [...this._set].join(' ');
    }
    add(...names) {
      for (const n of names) if (n) this._set.add(n);
    }
    remove(...names) {
      for (const n of names) this._set.delete(n);
    }
    contains(name) {
      return this._set.has(name);
    }
    toggle(name, force) {
      const next = force === undefined ? !this._set.has(name) : Boolean(force);
      if (next) this._set.add(name);
      else this._set.delete(name);
      return next;
    }
  }

  class FakeElement {
    constructor(tagName) {
      this.nodeType = 1;
      this.tagName = String(tagName || 'div').toUpperCase();
      this.id = '';
      this.parentNode = null;
      this.childNodes = [];
      this.attributes = new Map();
      this.dataset = {};
      this.listeners = new Map();
      this.classList = new FakeClassList(this);
      this.hidden = false;
      this.type = '';
      this.title = '';
      this._textContent = '';
    }
    get className() {
      return this.classList._toString();
    }
    set className(value) {
      this.classList._syncFromString(value);
    }
    get parentElement() {
      return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null;
    }
    get nextSibling() {
      if (!this.parentNode) return null;
      const idx = this.parentNode.childNodes.indexOf(this);
      return idx >= 0 && idx + 1 < this.parentNode.childNodes.length ? this.parentNode.childNodes[idx + 1] : null;
    }
    get isConnected() {
      let cur = this;
      while (cur) {
        if (cur === doc.body || cur === doc.head || cur === doc.documentElement) return true;
        cur = cur.parentNode;
      }
      return false;
    }
    get textContent() {
      if (this.childNodes.length === 0) return this._textContent;
      return this.childNodes.map((child) => child.textContent).join('');
    }
    set textContent(value) {
      this.childNodes = [];
      this._textContent = String(value ?? '');
    }
    get innerText() {
      return this.textContent;
    }
    set innerText(value) {
      this.textContent = value;
    }
    setAttribute(name, value) {
      this.attributes.set(name, String(value));
    }
    getAttribute(name) {
      return this.attributes.has(name) ? this.attributes.get(name) : null;
    }
    removeAttribute(name) {
      this.attributes.delete(name);
    }
    appendChild(child) {
      if (!child) return child;
      if (child.parentNode) child.parentNode.removeChild(child);
      child.parentNode = this;
      this.childNodes.push(child);
      return child;
    }
    append(...nodes) {
      for (const node of nodes) if (node) this.appendChild(node);
    }
    insertBefore(node, ref) {
      if (!node) return node;
      if (node.parentNode) node.parentNode.removeChild(node);
      const index = ref ? this.childNodes.indexOf(ref) : -1;
      node.parentNode = this;
      if (index < 0) this.childNodes.push(node);
      else this.childNodes.splice(index, 0, node);
      return node;
    }
    removeChild(child) {
      const index = this.childNodes.indexOf(child);
      if (index >= 0) {
        this.childNodes.splice(index, 1);
        child.parentNode = null;
      }
      return child;
    }
    remove() {
      if (this.parentNode) this.parentNode.removeChild(this);
    }
    matches(selector) {
      return selector.split(',').some((part) => matchesSimpleSelector(this, part));
    }
    closest(selector) {
      let cur = this;
      while (cur) {
        if (cur.matches(selector)) return cur;
        cur = cur.parentNode;
      }
      return null;
    }
    querySelectorAll(selector) {
      const out = [];
      const visit = (node) => {
        for (const child of node.childNodes) {
          if (child.matches(selector)) out.push(child);
          visit(child);
        }
      };
      visit(this);
      return out;
    }
    querySelector(selector) {
      return this.querySelectorAll(selector)[0] || null;
    }
    addEventListener(event, fn) {
      const list = this.listeners.get(event) || [];
      list.push(fn);
      this.listeners.set(event, list);
    }
    removeEventListener(event, fn) {
      const list = this.listeners.get(event) || [];
      this.listeners.set(event, list.filter((item) => item !== fn));
    }
    click() {
      const list = [...(this.listeners.get('click') || [])];
      const evt = { preventDefault() {}, stopPropagation() {}, target: this };
      for (const fn of list) fn(evt);
    }
  }

  class FakeMutationObserver {
    constructor(callback) {
      this.callback = callback;
      this.active = false;
      observers.push(this);
    }
    observe() {
      this.active = true;
    }
    disconnect() {
      this.active = false;
    }
  }

  const docListeners = new Map();
  const doc = {
    documentElement: new FakeElement('html'),
    head: new FakeElement('head'),
    body: new FakeElement('body'),
    createElement: (tag) => new FakeElement(tag),
    getElementById(id) {
      const visit = (node) => {
        if (node.id === id) return node;
        for (const child of node.childNodes) {
          const found = visit(child);
          if (found) return found;
        }
        return null;
      };
      return visit(doc.documentElement);
    },
    querySelectorAll: (sel) => doc.body.querySelectorAll(sel),
    querySelector: (sel) => doc.body.querySelector(sel),
    addEventListener(event, fn) {
      const list = docListeners.get(event) || [];
      list.push(fn);
      docListeners.set(event, list);
    },
    removeEventListener(event, fn) {
      const list = docListeners.get(event) || [];
      docListeners.set(event, list.filter((item) => item !== fn));
    },
    dispatchEvent(evt) {
      const list = [...(docListeners.get(evt?.type) || [])];
      for (const fn of list) fn(evt);
    },
  };
  doc.documentElement.append(doc.head, doc.body);

  function notifyMutations(records) {
    for (const obs of observers) {
      if (obs.active) obs.callback(records);
    }
  }

  return { doc, FakeElement, FakeMutationObserver, notifyMutations };
}

function createClock() {
  let now = 100000;
  let nextId = 1;
  const timers = new Map();

  const FakeDate = class extends Date {
    constructor(...args) {
      super(...(args.length ? args : [now]));
    }
    static now() {
      return now;
    }
  };

  function setTimeout(fn, delay = 0) {
    const id = nextId++;
    timers.set(id, { id, fn, at: now + Math.max(0, Number(delay) || 0) });
    return id;
  }

  function clearTimeout(id) {
    timers.delete(id);
  }

  async function advance(ms) {
    const target = now + ms;
    while (true) {
      let earliest = null;
      for (const entry of timers.values()) {
        if (entry.at <= target && (!earliest || entry.at < earliest.at || (entry.at === earliest.at && entry.id < earliest.id))) {
          earliest = entry;
        }
      }
      if (!earliest) break;
      timers.delete(earliest.id);
      now = earliest.at;
      earliest.fn();
      await Promise.resolve();
      await Promise.resolve();
    }
    now = target;
    await Promise.resolve();
  }

  return { FakeDate, setTimeout, clearTimeout, advance, now: () => now };
}

function createHarness({ href = 'file:///Applications/Kimi.app/Contents/Resources/app/kimi-agent.html?session=1', surface = 'work', config = {} } = {}) {
  const { doc, FakeMutationObserver, notifyMutations } = createFakeDom();
  const clock = createClock();
  const requests = [];
  const globalListeners = new Map();
  const contextObj = {
    document: doc,
    location: { href },
    history: {
      pushState(_state, _title, url) {
        if (typeof url === 'string') contextObj.location.href = new URL(url, contextObj.location.href).href;
      },
      replaceState(_state, _title, url) {
        if (typeof url === 'string') contextObj.location.href = new URL(url, contextObj.location.href).href;
      },
    },
    addEventListener(type, fn) {
      if (!globalListeners.has(type)) globalListeners.set(type, new Set());
      globalListeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      globalListeners.get(type)?.delete(fn);
    },
    URL,
    Date: clock.FakeDate,
    setTimeout: clock.setTimeout,
    clearTimeout: clock.clearTimeout,
    MutationObserver: FakeMutationObserver,
    __kwgTranslationGeneration: 7,
    __kwgTranslationConfig: {
      enabled: true,
      provider: 'bing',
      targetLanguage: 'zh',
      view: 'translated',
      surface,
      ...config,
    },
    __kwgTranslate(raw) {
      requests.push(JSON.parse(raw));
    },
  };
  contextObj.globalThis = contextObj;
  contextObj.window = contextObj;
  contextObj.top = contextObj;
  const ctx = vm.createContext(contextObj);

  function boot() {
    return vm.runInContext(rendererSource, ctx);
  }

  function makeWorkBlock({
    expanded = false,
    labelText = '思考已完成',
    shimmer = false,
    bodyText = '',
    bodyClass = 'markdown',
    expandable = true,
    onExpandText = 'Reasoning steps in English.',
  } = {}) {
    const block = doc.createElement('div');
    block.className = 'think-block';

    const summary = doc.createElement('button');
    summary.className = 'think-summary';
    summary.setAttribute('aria-expanded', expanded ? 'true' : 'false');

    const label = doc.createElement('span');
    label.className = shimmer ? 'think-label shimmer-text' : 'think-label';
    label.textContent = labelText;
    summary.appendChild(label);

    const wrap = doc.createElement('div');
    wrap.className = 'think-body-wrap';

    const mountBody = (text) => {
      wrap.childNodes.slice().forEach((c) => c.remove());
      const body = doc.createElement('div');
      body.className = 'think-body';
      const md = doc.createElement('div');
      md.className = bodyClass;
      md.textContent = text;
      body.appendChild(md);
      wrap.appendChild(body);
      return { body, md };
    };

    if (expanded && bodyText) mountBody(bodyText);

    let summaryClicks = 0;
    if (expandable) {
      summary.addEventListener('click', () => {
        summaryClicks += 1;
        const currentlyExpanded = summary.getAttribute('aria-expanded') !== 'false';
        if (currentlyExpanded) {
          summary.setAttribute('aria-expanded', 'false');
          wrap.childNodes.slice().forEach((c) => c.remove());
          notifyMutations([{ type: 'attributes', target: summary }]);
        } else {
          summary.setAttribute('aria-expanded', 'true');
          mountBody(onExpandText);
          notifyMutations([
            { type: 'attributes', target: summary },
            { type: 'childList', target: wrap, addedNodes: [...wrap.childNodes], removedNodes: [] },
          ]);
        }
      });
    } else {
      summary.click = undefined;
    }

    block.append(summary, wrap);
    doc.body.appendChild(block);

    return {
      block,
      summary,
      label,
      wrap,
      mountBody,
      summaryClicks: () => summaryClicks,
    };
  }

  return { doc, clock, requests, contextObj, boot, makeWorkBlock, notifyMutations };
}

test('collapsed Work block hides toolbar below summary and expanding reveals toolbar and dispatches translation', async () => {
  const h = createHarness();
  const item = h.makeWorkBlock({
    expanded: false,
    labelText: '思考已完成',
    onExpandText: 'First analyze the issue, then verify the fix.',
    bodyClass: 'markdown',
  });

  const status = h.boot();
  assert.equal(status.state, 'active');
  assert.equal(typeof h.contextObj.__kwgTranslation?.status, 'function');
  assert.equal(typeof h.contextObj.__kwgTranslationReceive, 'function');

  const bar = item.block.querySelector('.kwg-bar');
  assert.ok(bar, 'toolbar is mounted on collapsed thinking block');
  assert.equal(bar.hidden, true, 'toolbar must be hidden while collapsed');
  assert.ok(
    item.block.childNodes.indexOf(bar) > item.block.childNodes.indexOf(item.summary),
    'Work toolbar must be placed after .think-summary, never above it',
  );
  assert.equal(
    item.block.childNodes.indexOf(bar) + 1,
    item.block.childNodes.indexOf(item.wrap),
    'Work toolbar must sit immediately before .think-body-wrap',
  );
  const statusEl = bar.querySelector('.kwg-status');
  const buttons = bar.querySelectorAll('button');
  const translatedBtn = buttons[0];
  const retryBtn = buttons[2];

  assert.equal(statusEl.textContent, '', 'collapsed block must not display 展开后翻译 hint');
  assert.equal(h.requests.length, 0);

  translatedBtn.click();
  assert.equal(item.summaryClicks(), 1, 'clicking 译文 expands collapsed block via .think-summary.click()');
  assert.equal(item.summary.getAttribute('aria-expanded'), 'true');
  assert.ok(item.block.querySelector('.think-body .markdown'), 'expanded .think-body .markdown is mounted');
  assert.equal(statusEl.textContent, '正在展开…');
  assert.equal(statusEl.dataset.state, 'busy');

  await h.clock.advance(1200);
  assert.equal(bar.hidden, false, 'toolbar must become visible once expanded');
  assert.equal(h.requests.length, 1, 'dispatches __kwgTranslate after expand and quiet window');
  assert.equal(h.requests[0].text, 'First analyze the issue, then verify the fix.');
  assert.equal(h.requests[0].generation, 7);

  h.contextObj.__kwgTranslationReceive(h.requests[0].id, { id: h.requests[0].id, text: '先分析问题，再验证修复。' });
  await h.clock.advance(10);

  const mirror = item.block.querySelector('.kwg-translated');
  assert.ok(mirror);
  assert.equal(mirror.hidden, false);
  assert.equal(mirror.textContent, '先分析问题，再验证修复。');
  assert.equal(item.block.classList.contains('kwg-hiding-source'), true);
  assert.equal(statusEl.textContent, '');

  // Collapse the block again: both toolbar and mirror hide completely.
  item.summary.click();
  await h.clock.advance(500);
  assert.equal(item.summary.getAttribute('aria-expanded'), 'false');
  assert.equal(bar.hidden, true, 'toolbar must hide again when re-collapsed');
  assert.equal(mirror.hidden, true);

  retryBtn.click();
  assert.equal(item.summaryClicks(), 3, 'clicking 重译 re-expands collapsed block');
  assert.equal(item.summary.getAttribute('aria-expanded'), 'true');
  assert.equal(statusEl.textContent, '正在展开…');

  await h.clock.advance(1200);
  assert.equal(bar.hidden, false);
  assert.equal(h.requests.length, 2, 'dispatches fresh translation after retry expands block');
  assert.equal(h.requests[1].text, 'First analyze the issue, then verify the fix.');
});

test('collapsed Work block without expandable summary shows explicit prompt instead of silent no-op', async () => {
  const h = createHarness();
  const unclickable = h.makeWorkBlock({ expanded: false, expandable: false });
  const stubborn = h.makeWorkBlock({ expanded: false, expandable: true });
  stubborn.summary.listeners.set('click', []);

  h.boot();

  const bar1 = unclickable.block.querySelector('.kwg-bar');
  const status1 = bar1.querySelector('.kwg-status');
  const translated1 = bar1.querySelectorAll('button')[0];
  assert.equal(bar1.hidden, true);
  assert.equal(status1.textContent, '');

  translated1.click();
  assert.equal(status1.textContent, '请先展开思考内容');
  await h.clock.advance(1500);
  assert.equal(status1.textContent, '请先展开思考内容', 'background scan does not overwrite manual expand prompt');
  assert.equal(h.requests.length, 0);

  const bar2 = stubborn.block.querySelector('.kwg-bar');
  const status2 = bar2.querySelector('.kwg-status');
  const retry2 = bar2.querySelectorAll('button')[2];
  retry2.click();
  assert.equal(status2.textContent, '正在展开…');
  await h.clock.advance(120);
  assert.equal(status2.textContent, '请先展开思考内容', 'failed expand transitions out of busy state');
  assert.equal(h.requests.length, 0);
});

test('streaming Chinese label and shimmer-text hold translation until block settles', async () => {
  const h = createHarness();
  const item = h.makeWorkBlock({
    expanded: true,
    labelText: '正在思考',
    shimmer: true,
    bodyText: 'Draft reasoning that is still streaming.',
    bodyClass: 'markdown',
  });

  h.boot();
  await h.clock.advance(2500);
  assert.equal(h.requests.length, 0, 'does not dispatch while shimmer-text and 正在思考 are present');

  item.label.classList.remove('shimmer-text');
  h.notifyMutations([{ type: 'attributes', target: item.label }]);
  await h.clock.advance(2500);
  assert.equal(h.requests.length, 0, 'still holds translation while Chinese 正在思考 label remains');

  item.label.classList.add('shimmer-text');
  item.label.textContent = '思考已完成';
  h.notifyMutations([{ type: 'attributes', target: item.label }]);
  await h.clock.advance(2500);
  assert.equal(h.requests.length, 0, 'still holds translation while shimmer-text class remains');

  item.label.classList.remove('shimmer-text');
  h.notifyMutations([{ type: 'attributes', target: item.label }]);
  await h.clock.advance(1500);
  assert.equal(h.requests.length, 1, 'dispatches once shimmer-text is removed and label says 思考已完成');
  assert.equal(h.requests[0].text, 'Draft reasoning that is still streaming.');
});

test('localized Chinese labels render for translation_busy, translation_disabled and translation_input_invalid', async () => {
  const h = createHarness();
  const item = h.makeWorkBlock({
    expanded: true,
    labelText: '思考已完成',
    shimmer: false,
    bodyText: 'Check error label mapping.',
    bodyClass: 'markdown',
  });

  h.boot();
  await h.clock.advance(100);
  assert.equal(h.requests.length, 1);

  const bar = item.block.querySelector('.kwg-bar');
  const statusEl = bar.querySelector('.kwg-status');
  const retryBtn = bar.querySelectorAll('button')[2];

  const expected = [
    ['translation_busy', '翻译队列繁忙，请稍候'],
    ['translation_disabled', '翻译已关闭'],
    ['translation_input_invalid', '暂无法翻译此段内容'],
    ['translation_endpoint_required', '未设置翻译模型'],
    ['translation_invalid_config', '请检查翻译设置'],
  ];

  assert.equal(bar.querySelector('.kwg-note'), null, 'watermark note must be removed');
  assert.equal(bar.getAttribute('aria-label'), '思考翻译');
  const styleEl = h.doc.getElementById('kwg-style');
  assert.ok(styleEl);
  assert.match(styleEl.textContent, /height:24px/);
  assert.match(styleEl.textContent, /\.think-block:has\(> \.think-summary\[aria-expanded="false"\]\) > \.kwg-bar\{display:none !important\}/);
  assert.match(styleEl.textContent, /\.toolcall-container\.thinking-container:not\(\.is-expanded\):not\(\[data-kwg-expanded="true"\]\) > \.kwg-bar\{display:none !important\}/);

  for (let i = 0; i < expected.length; i += 1) {
    const [code, label] = expected[i];
    if (i > 0) {
      retryBtn.click();
      await h.clock.advance(100);
    }
    const req = h.requests[i];
    assert.ok(req, `request ${i} dispatched for ${code}`);
    h.contextObj.__kwgTranslationReceive(req.id, { id: req.id, error: code });
    await h.clock.advance(10);
    assert.equal(statusEl.textContent, label);
    assert.equal(statusEl.dataset.state, 'error');
  }
});

test('collapsed Chat thinking block auto-expands via .toolcall-title-container and dispatches translation', async () => {
  const h = createHarness({ href: 'https://www.kimi.com/chat/abc123', surface: 'chat' });
  const block = h.doc.createElement('div');
  block.className = 'toolcall-container thinking-container';
  const toggle = h.doc.createElement('div');
  toggle.className = 'toolcall-title-container';
  let toggleClicks = 0;
  toggle.addEventListener('click', () => {
    toggleClicks += 1;
    block.classList.add('is-expanded');
    h.notifyMutations([{ type: 'attributes', target: block }]);
  });
  const resize = h.doc.createElement('div');
  resize.className = 'resize-container';
  const content = h.doc.createElement('div');
  content.className = 'toolcall-content';
  const md = h.doc.createElement('div');
  md.className = 'markdown';
  md.textContent = 'Chat thinking text kept in collapsed DOM.';
  content.appendChild(md);
  resize.appendChild(content);
  block.append(toggle, resize);
  h.doc.body.appendChild(block);

  h.boot();
  const bar = block.querySelector('.kwg-bar');
  const statusEl = bar.querySelector('.kwg-status');
  const translatedBtn = bar.querySelectorAll('button')[0];

  assert.equal(bar.hidden, true, 'collapsed Chat toolbar must be hidden');
  assert.equal(statusEl.textContent, '');
  assert.equal(h.requests.length, 0);

  translatedBtn.click();
  assert.equal(toggleClicks, 1);
  assert.equal(block.classList.contains('is-expanded'), true);
  assert.equal(statusEl.textContent, '正在展开…');

  await h.clock.advance(200);
  assert.equal(bar.hidden, false, 'expanded Chat toolbar must be visible');
  assert.equal(h.requests.length, 1);
  assert.equal(h.requests[0].text, 'Chat thinking text kept in collapsed DOM.');
});

test('async think-body mount after expand keeps busy status without flashing empty-content notice', async () => {
  const h = createHarness();
  const asyncItem = h.makeWorkBlock({ expanded: false, labelText: '思考已完成', expandable: true });
  asyncItem.summary.listeners.set('click', [() => {
    asyncItem.summary.setAttribute('aria-expanded', 'true');
    h.notifyMutations([{ type: 'attributes', target: asyncItem.summary }]);
    h.clock.setTimeout(() => {
      asyncItem.mountBody('Asynchronously mounted thinking body.');
      h.notifyMutations([
        { type: 'childList', target: asyncItem.wrap, addedNodes: [...asyncItem.wrap.childNodes], removedNodes: [] },
      ]);
    }, 140);
  }]);

  const emptyItem = h.makeWorkBlock({ expanded: false, labelText: '思考已完成', expandable: true });
  emptyItem.summary.listeners.set('click', [() => {
    emptyItem.summary.setAttribute('aria-expanded', 'true');
    h.notifyMutations([{ type: 'attributes', target: emptyItem.summary }]);
  }]);

  h.boot();

  const bar = asyncItem.block.querySelector('.kwg-bar');
  const statusEl = bar.querySelector('.kwg-status');
  const translatedBtn = bar.querySelectorAll('button')[0];
  const seenStatuses = [];
  const origDesc = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(statusEl), 'textContent');
  Object.defineProperty(statusEl, 'textContent', {
    get() { return origDesc.get.call(this); },
    set(value) {
      seenStatuses.push(String(value ?? ''));
      origDesc.set.call(this, value);
    },
    configurable: true,
  });

  translatedBtn.click();
  assert.equal(asyncItem.summary.getAttribute('aria-expanded'), 'true');
  assert.equal(statusEl.textContent, '正在展开…');
  assert.equal(statusEl.dataset.state, 'busy');

  // At 80ms and 120ms, .think-body has not mounted yet: grace window must keep 正在展开…
  await h.clock.advance(80);
  assert.equal(statusEl.textContent, '正在展开…');
  assert.equal(statusEl.dataset.state, 'busy');
  await h.clock.advance(40);
  assert.equal(statusEl.textContent, '正在展开…');

  // At 140ms .think-body mounts asynchronously, then after quiet window translation dispatches cleanly
  await h.clock.advance(1200);
  assert.equal(seenStatuses.includes('暂无可翻译内容'), false, 'must never flash 暂无可翻译内容 while async think-body mounts');
  assert.equal(h.requests.length, 1);
  assert.equal(h.requests[0].text, 'Asynchronously mounted thinking body.');

  h.contextObj.__kwgTranslationReceive(h.requests[0].id, { id: h.requests[0].id, text: '异步挂载的思考译文。' });
  await h.clock.advance(10);
  assert.equal(asyncItem.block.querySelector('.kwg-translated')?.textContent, '异步挂载的思考译文。');
  assert.equal(statusEl.textContent, '');

  // A genuinely empty expanded block transitions to 暂无可翻译内容 once the 450ms grace expires
  const emptyBar = emptyItem.block.querySelector('.kwg-bar');
  const emptyStatus = emptyBar.querySelector('.kwg-status');
  emptyBar.querySelectorAll('button')[0].click();
  await h.clock.advance(200);
  assert.equal(emptyStatus.textContent, '正在展开…');
  await h.clock.advance(400);
  assert.equal(emptyStatus.textContent, '暂无可翻译内容');
});

test('onMutations skips answer-body streaming outside thinking blocks and freezes completed blocks across new scans', async () => {
  const h = createHarness();
  const first = h.makeWorkBlock({
    expanded: true,
    labelText: '思考已完成',
    shimmer: false,
    bodyText: 'Completed reasoning block one.',
    bodyClass: 'markdown',
  });

  h.boot();
  await h.clock.advance(100);
  assert.equal(h.requests.length, 1);
  h.contextObj.__kwgTranslationReceive(h.requests[0].id, { id: h.requests[0].id, text: '已完成的思考块一。' });
  await h.clock.advance(20);
  assert.equal(first.block.querySelector('.kwg-translated')?.textContent, '已完成的思考块一。');

  // Spy on doc.querySelectorAll and on reads of the already-frozen first block.
  let docQsaCount = 0;
  const origDocQsa = h.doc.querySelectorAll.bind(h.doc);
  h.doc.querySelectorAll = (sel) => {
    docQsaCount += 1;
    return origDocQsa(sel);
  };
  let firstBlockQsaCount = 0;
  const origFirstQsa = first.block.querySelectorAll.bind(first.block);
  first.block.querySelectorAll = (sel) => {
    firstBlockQsaCount += 1;
    return origFirstQsa(sel);
  };

  // Simulate 50 answer-body streaming mutations outside .think-block.
  const answer = h.doc.createElement('div');
  answer.className = 'answer-body';
  h.doc.body.appendChild(answer);
  for (let i = 0; i < 50; i += 1) {
    const tokenSpan = h.doc.createElement('span');
    tokenSpan.textContent = `tok-${i} `;
    answer.appendChild(tokenSpan);
    h.notifyMutations([
      { type: 'childList', target: answer, addedNodes: [tokenSpan], removedNodes: [] },
      { type: 'characterData', target: tokenSpan },
    ]);
  }
  await h.clock.advance(1000);
  assert.equal(docQsaCount, 0, 'answer-body streaming must never trigger full-document querySelectorAll');
  assert.equal(firstBlockQsaCount, 0, 'answer-body streaming must never inspect frozen thinking blocks');

  // Now append a second thinking block; full scan mounts & translates it, while first frozen block is NOT re-read.
  const second = h.makeWorkBlock({
    expanded: true,
    labelText: '思考已完成',
    shimmer: false,
    bodyText: 'Second reasoning block.',
    bodyClass: 'markdown',
  });
  h.notifyMutations([
    { type: 'childList', target: h.doc.body, addedNodes: [second.block], removedNodes: [] },
  ]);
  await h.clock.advance(1500);
  assert.equal(h.requests.length, 2);
  assert.equal(h.requests[1].text, 'Second reasoning block.');
  assert.equal(firstBlockQsaCount, 0, 'frozen completed block must be skipped during structural scan');
});

test('toolbar pointer/click events stop propagation so clicking controls never collapses the thinking block', () => {
  const h = createHarness();
  const item = h.makeWorkBlock({
    expanded: true,
    labelText: '思考已完成',
    bodyText: 'Some thinking text.',
  });
  h.boot();
  const bar = item.block.querySelector('.kwg-bar');
  const translatedBtn = bar.querySelectorAll('button')[0];

  for (const type of ['click', 'mousedown', 'pointerdown']) {
    let stopped = false;
    for (const fn of bar.listeners.get(type) || []) {
      fn({ stopPropagation() { stopped = true; }, preventDefault() {} });
    }
    assert.equal(stopped, true, `bar ${type} must stop propagation`);
  }
  for (const type of ['mousedown', 'pointerdown', 'click']) {
    let stopped = false;
    let prevented = false;
    for (const fn of translatedBtn.listeners.get(type) || []) {
      fn({ stopPropagation() { stopped = true; }, preventDefault() { prevented = true; } });
    }
    assert.equal(stopped, true, `button ${type} must stop propagation`);
    assert.equal(prevented, true, `button ${type} must prevent default`);
  }
});

test('Work block without .think-body-wrap still mounts toolbar after .think-summary', () => {
  const h = createHarness();
  const block = h.doc.createElement('div');
  block.className = 'think-block';
  const summary = h.doc.createElement('button');
  summary.className = 'think-summary';
  summary.setAttribute('aria-expanded', 'true');
  const tail = h.doc.createElement('div');
  tail.className = 'other-sibling';
  block.append(summary, tail);
  h.doc.body.appendChild(block);

  h.boot();
  const bar = block.querySelector('.kwg-bar');
  assert.ok(bar);
  assert.equal(bar.hidden, false);
  assert.equal(block.childNodes.indexOf(summary), 0);
  assert.equal(block.childNodes.indexOf(bar), 1);
  assert.equal(block.childNodes.indexOf(tail), 2);
});

test('sidebar-menu injects actions on Work contextmenu, calls host binding, copies and cleans up on stop', async () => {
  const { doc, FakeMutationObserver, notifyMutations } = createFakeDom();
  const clock = createClock();
  const actions = [];
  const clipboardWrites = [];
  const contextObj = {
    document: doc,
    location: { href: 'file:///Applications/Kimi.app/Contents/Resources/app/kimi-agent.html' },
    URL,
    Date: clock.FakeDate,
    setTimeout: clock.setTimeout,
    clearTimeout: clock.clearTimeout,
    MutationObserver: FakeMutationObserver,
    navigator: {
      clipboard: {
        writeText(text) {
          clipboardWrites.push(text);
          return Promise.resolve();
        },
      },
    },
    __kwgSidebarGeneration: 9,
    __kwgSidebarAction(raw) {
      actions.push(JSON.parse(raw));
    },
  };
  contextObj.globalThis = contextObj;
  contextObj.window = contextObj;
  contextObj.top = contextObj;
  const ctx = vm.createContext(contextObj);

  const bootStatus = vm.runInContext(sidebarSource, ctx);
  assert.equal(bootStatus.state, 'active');
  assert.equal(typeof contextObj.__kwgSidebarMenu?.stop, 'function');
  assert.equal(typeof contextObj.__kwgSidebarMenu?.status, 'function');
  assert.equal(typeof contextObj.__kwgSidebarReceive, 'function');

  const row = doc.createElement('div');
  row.setAttribute('data-conversation-key', 'conv-abc-123');
  const titleSpan = doc.createElement('span');
  titleSpan.textContent = '示例会话';
  row.appendChild(titleSpan);
  doc.body.appendChild(row);

  doc.dispatchEvent({ type: 'contextmenu', target: titleSpan });

  const menu = doc.createElement('div');
  menu.setAttribute('role', 'menu');
  const delBtn = doc.createElement('button');
  delBtn.textContent = '删除';
  menu.appendChild(delBtn);
  doc.body.appendChild(menu);
  notifyMutations([{ type: 'childList', target: doc.body, addedNodes: [menu], removedNodes: [] }]);

  const injected = menu.querySelectorAll('[data-kwg-sidebar="1"]');
  assert.equal(injected.length, 3, 'separator + 2 action buttons injected');
  // Re-notifying the same menu must not duplicate items.
  notifyMutations([{ type: 'childList', target: doc.body, addedNodes: [menu], removedNodes: [] }]);
  assert.equal(menu.querySelectorAll('[data-kwg-sidebar="1"]').length, 3);

  const copyRefBtn = menu.querySelector('[data-kwg-action="copy_agent_ref"]');
  const copyPathBtn = menu.querySelector('[data-kwg-action="copy_path"]');
  assert.equal(copyRefBtn?.textContent, '复制会话给其他 Agent');
  assert.equal(copyPathBtn?.textContent, '复制原始路径（wire.jsonl）');

  copyRefBtn.click();
  assert.equal(actions.length, 1);
  assert.equal(actions[0].type, 'copy_agent_ref');
  assert.equal(actions[0].conversationKey, 'conv-abc-123');
  assert.equal(actions[0].generation, 9);

  contextObj.__kwgSidebarReceive(actions[0].id, { ok: true, text: 'Kimi Work 会话：示例会话\n- 记录文件：/tmp/wire.jsonl', label: '已复制会话给其他 Agent' });
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(clipboardWrites, ['Kimi Work 会话：示例会话\n- 记录文件：/tmp/wire.jsonl']);
  const toast = doc.getElementById('kwg-sidebar-toast');
  assert.equal(toast?.textContent, '已复制会话给其他 Agent');

  // Toast self-dismisses after 1.8s.
  await clock.advance(1850);
  assert.equal(doc.getElementById('kwg-sidebar-toast'), null);

  // When host already copied to clipboard (no text or copied: true), only show toast.
  copyPathBtn.click();
  assert.equal(actions.length, 2);
  assert.equal(actions[1].type, 'copy_path');
  contextObj.__kwgSidebarReceive(actions[1].id, { ok: true, copied: true, text: '/tmp/wire.jsonl', label: '已复制原始路径（wire.jsonl）' });
  await clock.advance(10);
  assert.deepEqual(clipboardWrites, ['Kimi Work 会话：示例会话\n- 记录文件：/tmp/wire.jsonl'], 'must not overwrite clipboard when host already copied');
  assert.equal(doc.getElementById('kwg-sidebar-toast')?.textContent, '已复制原始路径（wire.jsonl）');

  // stop() removes all injected nodes and style.
  const stopped = contextObj.__kwgSidebarMenu.stop();
  assert.equal(stopped.state, 'inactive');
  assert.equal(doc.querySelectorAll('[data-kwg-sidebar]').length, 0);
  assert.equal(doc.getElementById('kwg-sidebar-style'), null);
});

test('sidebar-menu injects once inside nested Kimi Reka ScrollArea menu and ignores submenus', () => {
  const { doc, FakeMutationObserver, notifyMutations } = createFakeDom();
  const clock = createClock();
  const actions = [];
  const contextObj = {
    document: doc,
    location: { href: 'app://localhost/kimi-agent.html' },
    URL,
    Date: clock.FakeDate,
    setTimeout: clock.setTimeout,
    clearTimeout: clock.clearTimeout,
    MutationObserver: FakeMutationObserver,
    __kwgSidebarGeneration: 12,
    __kwgSidebarAction(raw) {
      actions.push(JSON.parse(raw));
    },
  };
  contextObj.globalThis = contextObj;
  contextObj.window = contextObj;
  contextObj.top = contextObj;
  const ctx = vm.createContext(contextObj);

  assert.equal(vm.runInContext(sidebarSource, ctx).state, 'active');

  const row = doc.createElement('div');
  row.setAttribute('data-conversation-key', 'conv-nested-1');
  doc.body.appendChild(row);
  doc.dispatchEvent({ type: 'contextmenu', target: row });

  // Mirror real Kimi 3.2.33 DOM: popper wrapper -> role="menu"[data-testid="conversation-menu"]
  // -> MenuScrollRegion -> scroll viewport -> inner div.p-2 -> scrollfade-top + menuitems + scrollfade-bottom.
  const popper = doc.createElement('div');
  popper.setAttribute('data-reka-popper-content-wrapper', '');
  const menuRoot = doc.createElement('div');
  menuRoot.setAttribute('role', 'menu');
  menuRoot.setAttribute('data-reka-menu-content', '');
  menuRoot.setAttribute('data-testid', 'conversation-menu');
  const scrollArea = doc.createElement('div');
  const viewport = doc.createElement('div');
  viewport.setAttribute('data-reka-scroll-area-viewport', '');
  const innerList = doc.createElement('div');
  innerList.className = 'p-2';
  const fadeTop = doc.createElement('div');
  fadeTop.className = 'kui-menu-scrollfade-top';
  const pinItem = doc.createElement('div');
  pinItem.setAttribute('role', 'menuitem');
  pinItem.setAttribute('data-testid', 'conversation-pin');
  const pinLabel = doc.createElement('div');
  pinLabel.textContent = '置顶';
  pinItem.appendChild(pinLabel);
  const delItem = doc.createElement('div');
  delItem.setAttribute('role', 'menuitem');
  delItem.setAttribute('data-testid', 'conversation-delete');
  const delLabel = doc.createElement('div');
  delLabel.textContent = '删除';
  delItem.appendChild(delLabel);
  const fadeBottom = doc.createElement('div');
  fadeBottom.className = 'kui-menu-scrollfade-bottom';

  innerList.append(fadeTop, pinItem, delItem, fadeBottom);
  viewport.appendChild(innerList);
  scrollArea.appendChild(viewport);
  menuRoot.appendChild(scrollArea);
  popper.appendChild(menuRoot);
  doc.body.appendChild(popper);

  // Fire BOTH outer wrapper and inner list mutations (exact double-injection repro).
  notifyMutations([
    { type: 'childList', target: doc.body, addedNodes: [popper], removedNodes: [] },
    { type: 'childList', target: viewport, addedNodes: [innerList], removedNodes: [] },
  ]);

  // Must inject exactly once (3 nodes: sep + copy_agent_ref + copy_path), inside innerList before fadeBottom.
  assert.equal(menuRoot.querySelectorAll('[data-kwg-sidebar="1"]').length, 3);
  assert.equal(innerList.querySelectorAll('[data-kwg-sidebar="1"]').length, 3);
  const lastChild = innerList.childNodes[innerList.childNodes.length - 1];
  assert.equal(lastChild, fadeBottom, 'injected items must sit before kui-menu-scrollfade-bottom');

  // Even a follow-up right-click + mutation on the same already-augmented innerList must never duplicate.
  doc.dispatchEvent({ type: 'contextmenu', target: row });
  notifyMutations([{ type: 'childList', target: viewport, addedNodes: [innerList], removedNodes: [] }]);
  assert.equal(menuRoot.querySelectorAll('[data-kwg-sidebar="1"]').length, 3);

  // Submenu ("移至项目") opening right after contextmenu must NOT be injected.
  const submenu = doc.createElement('div');
  submenu.setAttribute('role', 'menu');
  submenu.setAttribute('data-reka-menu-content', '');
  submenu.setAttribute('data-testid', 'conversation-move-targets');
  const projItem = doc.createElement('div');
  projItem.setAttribute('role', 'menuitem');
  projItem.textContent = '项目 A';
  submenu.appendChild(projItem);
  doc.body.appendChild(submenu);
  notifyMutations([{ type: 'childList', target: doc.body, addedNodes: [submenu], removedNodes: [] }]);
  assert.equal(submenu.querySelectorAll('[data-kwg-sidebar="1"]').length, 0);

  // Two-stage mount (empty shell first, then items inserted in next tick) works cleanly once.
  const row2 = doc.createElement('div');
  row2.setAttribute('data-conversation-key', 'conv-two-stage');
  doc.body.appendChild(row2);
  doc.dispatchEvent({ type: 'contextmenu', target: row2 });
  const menu2 = doc.createElement('div');
  menu2.setAttribute('role', 'menu');
  menu2.setAttribute('data-testid', 'conversation-menu');
  doc.body.appendChild(menu2);
  notifyMutations([{ type: 'childList', target: doc.body, addedNodes: [menu2], removedNodes: [] }]);
  assert.equal(menu2.querySelectorAll('[data-kwg-sidebar="1"]').length, 0, 'wait until official actions mount');
  const list2 = doc.createElement('div');
  const del2 = doc.createElement('div');
  del2.setAttribute('role', 'menuitem');
  del2.setAttribute('data-testid', 'conversation-delete');
  del2.textContent = '删除';
  list2.appendChild(del2);
  menu2.appendChild(list2);
  notifyMutations([{ type: 'childList', target: menu2, addedNodes: [list2], removedNodes: [] }]);
  assert.equal(menu2.querySelectorAll('[data-kwg-sidebar="1"]').length, 3);
  menu2.querySelector('[data-kwg-action="copy_agent_ref"]').click();
  assert.equal(actions.length, 1);
  assert.equal(actions[0].type, 'copy_agent_ref');
  assert.equal(actions[0].conversationKey, 'conv-two-stage');
});

test('sidebar-menu stays inactive off Work surface or in subframe', () => {
  const { doc, FakeMutationObserver } = createFakeDom();
  const contextObj = {
    document: doc,
    location: { href: 'https://www.kimi.com/chat/abc123' },
    URL,
    MutationObserver: FakeMutationObserver,
  };
  contextObj.globalThis = contextObj;
  contextObj.window = contextObj;
  contextObj.top = contextObj;
  const ctx = vm.createContext(contextObj);
  const status = vm.runInContext(sidebarSource, ctx);
  assert.equal(status.state, 'inactive');
  assert.equal(doc.getElementById('kwg-sidebar-style'), null);
});

test('Chat translation supports kimi.com + desktop query params and recovers after SPA route hop', async () => {
  const h = createHarness({ href: 'https://kimi.com/chat/abc123?from=desktop', surface: 'chat' });
  const makeChatBlock = (text) => {
    const block = h.doc.createElement('div');
    block.className = 'toolcall-container thinking-container is-expanded';
    const toggle = h.doc.createElement('div');
    toggle.className = 'toolcall-title-container';
    const resize = h.doc.createElement('div');
    resize.className = 'resize-container';
    const content = h.doc.createElement('div');
    content.className = 'toolcall-content';
    const md = h.doc.createElement('div');
    md.className = 'markdown';
    md.textContent = text;
    content.appendChild(md);
    resize.appendChild(content);
    block.append(toggle, resize);
    return block;
  };
  const first = makeChatBlock('First chat thinking.');
  h.doc.body.appendChild(first);
  const booted = h.boot();
  assert.equal(booted.state, 'active');
  assert.equal(booted.surface, 'chat');
  assert.equal(first.getAttribute('data-kwg-expanded'), 'true');
  assert.equal(h.requests.length, 1);

  // Navigate to a non-chat SPA route (/settings) -> pauses and removes injected DOM
  h.contextObj.history.pushState({}, '', '/settings');
  await h.clock.advance(80);
  assert.equal(h.contextObj.__kwgTranslation.status().state, 'inactive');
  assert.equal(first.querySelector('.kwg-bar'), null);

  // Navigate back to /chat/xyz -> automatically resumes without re-injection
  const second = makeChatBlock('Second chat thinking after returning.');
  first.remove();
  h.doc.body.appendChild(second);
  h.contextObj.history.pushState({}, '', '/chat/xyz');
  await h.clock.advance(80);
  assert.equal(h.contextObj.__kwgTranslation.status().state, 'active');
  assert.ok(second.querySelector('.kwg-bar'));
  assert.equal(h.requests.length, 2);
  assert.equal(h.requests[1].text, 'Second chat thinking after returning.');
});
