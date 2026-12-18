import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { createContext, SourceTextModule } from 'node:vm';

function makeEl(tag = 'div', id = '') {
  const listeners = new Map();
  const attrs = new Map();
  const children = [];
  const classes = new Set();
  let text = '';
  const node = {
    nodeType: 1,
    tagName: tag.toUpperCase(),
    id,
    hidden: false,
    disabled: false,
    checked: false,
    value: '',
    open: false,
    dataset: {},
    style: {},
    parentNode: null,
    classList: {
      add(...names) { for (const name of names) classes.add(name); },
      remove(...names) { for (const name of names) classes.delete(name); },
      contains(name) { return classes.has(name); },
      toggle(name, force) {
        const next = force === undefined ? !classes.has(name) : Boolean(force);
        if (next) classes.add(name);
        else classes.delete(name);
        return next;
      },
    },
    get className() { return [...classes].join(' '); },
    set className(value) {
      classes.clear();
      for (const name of String(value || '').split(/\s+/).filter(Boolean)) classes.add(name);
    },
    get textContent() {
      return children.length ? children.map((child) => child.textContent).join('') : text;
    },
    set textContent(value) {
      children.length = 0;
      text = String(value ?? '');
    },
    append(...items) {
      for (const item of items) {
        if (!item) continue;
        const child = typeof item === 'string' ? { nodeType: 3, textContent: item } : item;
        if (child.nodeType === 1) child.parentNode = node;
        children.push(child);
      }
    },
    replaceChildren(...items) {
      children.length = 0;
      text = '';
      node.append(...items);
    },
    addEventListener(type, fn) {
      const list = listeners.get(type) || [];
      list.push(fn);
      listeners.set(type, list);
    },
    async fire(type, event = {}) {
      for (const fn of listeners.get(type) || []) {
        await fn({ target: node, preventDefault() {}, stopPropagation() {}, ...event });
      }
    },
    setAttribute(key, value) { attrs.set(key, String(value)); },
    getAttribute(key) { return attrs.get(key) ?? null; },
    querySelector() { return null; },
    closest() { return null; },
    focus() {},
    select() {},
    remove() {},
  };
  return node;
}

function initialData() {
  return {
    revision: 'rev-1',
    extBridge: {
      enabled: true,
      port: 28766,
      autoSystemProxy: true,
      injectModels: true,
      overrideQuickActions: false,
      overrideOfficial: false,
      targetModelId: '',
      models: [{ id: 'kimi-for-coding', displayName: 'Kimi for Coding', providerLabel: 'Kimi Code', isKimiCode: true }],
      runtime: {
        running: true,
        port: 28766,
        cert: { exists: true, trusted: true },
        systemProxy: {
          supported: true,
          active: true,
          configuredUrl: 'http://127.0.0.1:28766/kwp-extbridge.pac',
        },
      },
    },
    translation: {},
    sidebarMenu: {},
    resilience: {},
    proxy: {},
    kernelTuning: {},
    webTools: {},
    gateway: {},
  };
}

async function mountHarness(warning, data = initialData()) {
  const ids = [
    'toast', 'main',
    'enh-modal-translation', 'enh-modal-resilience', 'enh-modal-proxy', 'enh-modal-extbridge',
    'enh-modal-kernel', 'enh-modal-web', 'backup-export-modal', 'backup-import-modal',
    'extbridge-tab-basic', 'extbridge-tab-advanced', 'extbridge-pane-basic', 'extbridge-pane-advanced',
    'extbridge-modal-enabled', 'extbridge-modal-status', 'extbridge-takeover-btn',
    'extbridge-sysproxy-apply-btn', 'extbridge-sysproxy-restore-btn', 'extbridge-sysproxy-line',
    'extbridge-stats-line', 'extbridge-active-model-callout', 'extbridge-active-model-name',
    'extbridge-active-model-note', 'extbridge-guide-model-rule', 'extbridge-autosysproxy-toggle',
    'extbridge-target-model-wrap', 'extbridge-advanced-fold', 'extbridge-cert-badge',
    'extbridge-cert-meta', 'extbridge-cert-install', 'extbridge-cert-uninstall', 'extbridge-model-select',
    'extbridge-port-input', 'extbridge-save-port-btn', 'extbridge-test-btn', 'extbridge-test-result',
    'extbridge-clash-snippet', 'extbridge-omega-snippet', 'extbridge-pac-snippet',
    'extbridge-copy-clash', 'extbridge-copy-omega', 'extbridge-copy-pac',
  ];
  const els = Object.fromEntries(ids.map((id) => [id, makeEl('div', id)]));
  els['extbridge-modal-enabled'] = makeEl('input', 'extbridge-modal-enabled');
  els['extbridge-tab-basic'].dataset = { subtabGroup: 'extbridge', subtab: 'basic' };
  els['extbridge-tab-advanced'].dataset = { subtabGroup: 'extbridge', subtab: 'advanced' };
  els['extbridge-pane-basic'].dataset = { subtabGroup: 'extbridge', subtabPane: 'basic' };
  els['extbridge-pane-advanced'].dataset = { subtabGroup: 'extbridge', subtabPane: 'advanced' };
  els['extbridge-pane-advanced'].hidden = true;

  const calls = [];
  const document = {
    hidden: false,
    activeElement: null,
    body: makeEl('body'),
    documentElement: makeEl('html'),
    getElementById: (id) => els[id] || null,
    createElement: (tag) => makeEl(tag),
    createElementNS: (_ns, tag) => makeEl(tag),
    createTextNode: (value) => ({ nodeType: 3, textContent: String(value ?? '') }),
    querySelector: () => null,
    querySelectorAll(selector) {
      if (selector === '[data-subtab-group="extbridge"][data-subtab]') {
        return [els['extbridge-tab-basic'], els['extbridge-tab-advanced']];
      }
      if (selector === '[data-subtab-group="extbridge"][data-subtab-pane]') {
        return [els['extbridge-pane-basic'], els['extbridge-pane-advanced']];
      }
      return [];
    },
    addEventListener() {},
  };
  const okJson = (payload) => ({
    ok: true,
    status: 200,
    headers: { get: (name) => (name.toLowerCase() === 'content-type' ? 'application/json' : '') },
    json: async () => payload,
  });
  const window = {
    document,
    navigator: {},
    location: { hash: '' },
    addEventListener() {},
    clearTimeout() {},
    setTimeout: () => 0,
    requestAnimationFrame: (fn) => { fn(); return 0; },
    sessionStorage: { getItem: () => null, setItem() {} },
    fetch: async (path, options = {}) => {
      const body = options.body ? JSON.parse(options.body) : {};
      calls.push({ path: String(path), body });
      if (path === '/api/ext-bridge/takeover') {
        const next = JSON.parse(JSON.stringify(data));
        const enabled = Boolean(body.enabled);
        next.revision = 'rev-2';
        next.extBridge.enabled = enabled;
        next.extBridge.runtime.running = enabled;
        if (!enabled && String(warning || '').length === 0) {
          next.extBridge.runtime.systemProxy = { supported: true, active: false, configuredUrl: '' };
        }
        return okJson({
          ok: true,
          takeover: {
            ok: true,
            warning,
            systemProxy: next.extBridge.runtime.systemProxy,
          },
          state: next,
        });
      }
      return okJson({ ok: true });
    },
  };
  window.globalThis = window;
  window.window = window;

  const context = createContext(window);
  const modules = new Map();
  const load = (url) => {
    if (!modules.has(url)) {
      modules.set(url, new SourceTextModule(readFileSync(new URL(url), 'utf8'), { context, identifier: url }));
    }
    return modules.get(url);
  };
  const entry = load(new URL('./app-enhancements.js', import.meta.url).href);
  await entry.link((specifier, referencing) => load(new URL(specifier, referencing.identifier).href));
  await entry.evaluate();
  const core = load(new URL('./app-core.js', import.meta.url).href).namespace;
  core.state.data = data;
  core.state.key = 'test';
  core.state.view = 'enhancements';
  const panel = entry.namespace.mountEnhancements({
    onAdoptState(next) {
      if (next) core.state.data = next;
    },
  });
  panel.render(data);
  panel.openModal('extbridge');

  async function closeWithWarning() {
    els['extbridge-modal-enabled'].checked = false;
    await els['extbridge-modal-enabled'].fire('change', { target: els['extbridge-modal-enabled'] });
    for (let i = 0; i < 40; i += 1) {
      if (calls.some((call) => call.path === '/api/ext-bridge/takeover') && els.toast.dataset.tone) break;
      await new Promise((resolve) => setImmediate(resolve));
    }
    await new Promise((resolve) => setImmediate(resolve));
  }

  return { els, calls, closeWithWarning };
}

test('every non-empty restore warning opens the recovery entry and never reports a clean close', async () => {
  const cases = [
    { warning: 'sysproxy_restore_cancelled', expected: '系统分流还原被取消' },
    { warning: 'sysproxy_restore_failed', expected: '系统分流还原未完成' },
    { warning: '   ', expected: '系统分流还原未完成' },
    { warning: 'unexpected_restore_warning', expected: '系统分流还原未完成' },
  ];

  for (const { warning, expected } of cases) {
    const harness = await mountHarness(warning);
    await harness.closeWithWarning();
    const { els } = harness;
    assert.ok(harness.calls.some((call) => call.path === '/api/ext-bridge/takeover' && call.body.enabled === false));
    assert.equal(els.toast.dataset.tone, 'warn');
    assert.ok(els.toast.textContent.includes(expected));
    assert.match(els.toast.textContent, /高级与分流/);
    assert.match(els.toast.textContent, /还原系统分流/);
    assert.doesNotMatch(els.toast.textContent, /已关闭浏览器扩展接入，并还原系统分流设置/);
    assert.equal(els['extbridge-tab-advanced'].getAttribute('aria-selected'), 'true');
    assert.equal(els['extbridge-pane-advanced'].hidden, false);
    assert.equal(els['extbridge-advanced-fold'].open, true);
    assert.equal(els['extbridge-sysproxy-restore-btn'].hidden, false);
    assert.equal(els['extbridge-modal-status'].textContent, '未开启 · 待还原系统分流');
  }
});

test('a warning-free close keeps the existing success feedback and hides restore', async () => {
  const harness = await mountHarness('');
  await harness.closeWithWarning();
  const { els } = harness;
  assert.equal(els.toast.dataset.tone, 'ok');
  assert.equal(els.toast.textContent, '已关闭浏览器扩展接入，并还原系统分流设置。');
  assert.equal(els['extbridge-sysproxy-restore-btn'].hidden, true);
  assert.equal(els['extbridge-modal-status'].textContent, '未开启');
  assert.equal(els['extbridge-tab-basic'].getAttribute('aria-selected'), 'true');
});

test('switching from Code explicitly opts into automatic routing even after manual mode', async () => {
  const data = initialData();
  data.extBridge.autoSystemProxy = false;
  data.extBridge.runtime.systemProxy = { active: false, supported: true, siblingOwner: { appId: 'kimicode-plus' } };
  const { els, calls } = await mountHarness('', data);
  await els['extbridge-takeover-btn'].fire('click');
  await new Promise(resolve => setImmediate(resolve));
  const { body } = calls.find(call => call.path === '/api/ext-bridge/takeover');
  assert.equal(body.enabled, true);
  assert.equal(body.autoSystemProxy, true);
  assert.equal(body.allowHandover, true);
});

test('mixed services expose local restore without requiring a switch from Code', async () => {
  const data = initialData();
  data.extBridge.runtime.systemProxy = { active: true, ownService: true, supported: true, siblingOwner: { appId: 'kimicode-plus' } };
  const { els } = await mountHarness('', data);
  assert.equal(els['extbridge-sysproxy-restore-btn'].hidden, false);
});
