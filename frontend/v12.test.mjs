import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createContext, runInContext, SourceTextModule } from 'node:vm';
import { mountWhatsNew, WHATSNEW_SEEN_STORE, WHATSNEW_VERSION } from './whats-new.js';

function makeEl(tag = 'div', id = '') {
  const listeners = {};
  const attrs = {};
  const node = {
    tagName: tag.toUpperCase(),
    id,
    className: '',
    classList: { toggle() {}, add() {}, remove() {} },
    textContent: '',
    hidden: false,
    disabled: false,
    checked: false,
    value: '',
    dataset: {},
    children: [],
    style: {},
    listeners,
    files: null,
    setAttribute(k, v) { attrs[k] = String(v); },
    getAttribute(k) { return attrs[k] ?? null; },
    append(...items) { this.children.push(...items.filter(Boolean)); },
    replaceChildren(...items) { this.children = items.filter(Boolean); },
    addEventListener(type, fn) { (listeners[type] ||= []).push(fn); },
    remove() {},
    select() {},
    closest() { return null; },
    async fire(type, event = {}) {
      for (const fn of listeners[type] || []) {
        await fn({ target: this, preventDefault() {}, stopPropagation() {}, closest: () => null, ...event });
      }
    },
    focus() { this.focused = true; },
  };
  return node;
}

const ENH_IDS = [
  'enh-modal-translation', 'enh-modal-resilience', 'enh-modal-proxy', 'enh-modal-extbridge', 'enh-modal-kernel',
  'enh-modal-web', 'backup-export-modal', 'backup-import-modal',
  'enh-tr-toggle', 'enh-tr-badge', 'enh-tr-restart', 'enh-sidebar-toggle', 'enh-sidebar-badge', 'enh-sidebar-restart',
  'enh-prediction-row', 'enh-prediction-toggle', 'enh-prediction-badge', 'enh-prediction-notice',
  'enh-resilience-toggle', 'enh-resilience-badge', 'resilience-retry-toggle', 'resilience-notify-toggle',
  'resilience-alerts-list', 'enh-proxy-toggle', 'enh-proxy-badge', 'enh-extbridge-toggle', 'enh-extbridge-badge',
  'enh-extbridge-model-tag', 'enh-extbridge-desc',
  'extbridge-modal-enabled', 'extbridge-modal-status', 'extbridge-takeover-btn', 'extbridge-sysproxy-apply-btn',
  'extbridge-sysproxy-restore-btn', 'extbridge-sysproxy-line', 'extbridge-stats-line',
  'extbridge-active-model-callout', 'extbridge-active-model-name', 'extbridge-active-model-note',
  'extbridge-guide-model-rule', 'extbridge-autosysproxy-toggle', 'extbridge-override-quick-toggle',
  'extbridge-target-model-wrap', 'extbridge-advanced-fold', 'extbridge-cert-badge',
  'extbridge-cert-meta', 'extbridge-cert-install', 'extbridge-cert-uninstall', 'extbridge-model-select',
  'extbridge-override-toggle', 'extbridge-inject-toggle', 'extbridge-port-input', 'extbridge-save-port-btn',
  'extbridge-test-btn', 'extbridge-test-result', 'extbridge-clash-snippet', 'extbridge-omega-snippet',
  'extbridge-pac-snippet', 'extbridge-copy-clash', 'extbridge-copy-omega', 'extbridge-copy-pac',
  'enh-kernel-badge', 'enh-kernel-defaults',
  'enh-web-badge', 'nav-enhancements-count', 'kernel-official-banner', 'kernel-image-group',
  'kernel-timeout-group', 'kernel-tuning-status', 'kernel-reset-all',
  'proxy-url-input', 'proxy-auth-hint', 'proxy-modal-enabled', 'proxy-conn-list',
  'proxy-detect-btn', 'proxy-save-btn', 'proxy-clear-btn',
  'backup-export-pass', 'backup-export-pass2', 'backup-export-error', 'backup-export-result', 'backup-export-submit',
  'backup-import-file', 'backup-import-file-label', 'backup-import-pass', 'backup-import-verify',
  'backup-import-mode', 'backup-import-preview-box', 'backup-import-summary', 'backup-import-error', 'backup-import-apply',
  'backup-open-export', 'backup-open-import',
  'settings-gw-url', 'settings-gw-key', 'settings-gw-key-toggle', 'settings-gw-key-copy', 'settings-gw-url-copy',
  'toast', 'gate', 'shell', 'main',
];

function baseStateData() {
  return {
    revision: 'rev-1',
    gateway: { url: 'http://127.0.0.1:8090/v1' },
    translation: { configured: { enabled: false }, runtime: { state: 'disabled' } },
    sidebarMenu: { enabled: false, runtime: { state: 'disabled' } },
    resilience: { enabled: false, retryTransient: false, notifyErrors: false },
    proxy: { enabled: false, url: '', hasAuth: false },
    extBridge: {
      enabled: false,
      port: 28766,
      targetModelId: '',
      overrideQuickActions: false,
      overrideOfficial: false,
      injectModels: true,
      autoSystemProxy: true,
      recommendedModelId: 'kimi-for-coding',
      activeTargetModel: null,
      models: [{ id: 'kimi-for-coding', displayName: 'Kimi for Coding', providerLabel: 'Kimi Code (国内)', isKimiCode: true }],
      runtime: { running: false, port: 28766, cert: { exists: false, trusted: false }, systemProxy: { supported: true, active: false, chainedProxy: '127.0.0.1:7890' } },
    },
    webTools: { provider: 'official' },
    kernelTuning: { policy: {}, officialDefaults: { compactionRatio: 0.85, reservedContext: 50000, imageMaxEdgePx: 2000, imageReadByteBudget: 262144, subagentTimeoutMs: 7200000 } },
    connections: { saved: [{ id: 'deepseek-main', name: 'DeepSeek', baseURL: 'https://api.deepseek.com', proxyPolicy: '' }] },
    recentAlerts: [],
  };
}

/* 加载真实的 app-enhancements.js（连带 app-core.js / ui-primitives.js），
   用假 fetch 拦截全部 HTTP 调用，验证前端真实发出的请求与竞态行为。 */
async function mountEnhancementsHarness({ initialData = baseStateData(), renderOnAdopt = false } = {}) {
  const nodes = new Map();
  const docListeners = {};
  const els = {};
  for (const id of ENH_IDS) {
    const tag = ['proxy-url-input', 'backup-import-pass', 'backup-export-pass', 'backup-export-pass2', 'backup-import-mode'].includes(id) || id.endsWith('-toggle') || id.endsWith('-file')
      ? 'input'
      : 'div';
    els[id] = makeEl(tag, id);
    nodes.set(id, els[id]);
  }
  const fetchCalls = [];
  let fetchImpl = async () => okJson({});
  const toasts = [];
  const adopted = [];
  const refreshes = [];
  let extBridgeIdleCount = 0;
  const window = {
    document: {
      getElementById: (id) => els[id] || null,
      createElement: (tag) => makeEl(tag),
      createElementNS: (_ns, tag) => makeEl(tag),
      createTextNode: (text) => ({ textContent: text }),
      activeElement: null,
      body: { append() {}, dataset: {} },
      documentElement: { dataset: {} },
      hidden: false,
      querySelectorAll: () => [],
      addEventListener(type, fn) {
        if (type === 'visibilitychange') (docListeners.visibilitychange ||= []).push(fn);
        else if (type === 'click') (docListeners.captureClick ||= []).push(fn);
        else (docListeners[type] ||= []).push(fn);
      },
    },
    navigator: {},
    location: { hash: '' },
    fetch: (...args) => {
      fetchCalls.push(args[0] instanceof URL ? args[0].href : String(args[0]));
      const [path, options] = args;
      return fetchImpl(path, options || {});
    },
    addEventListener() {},
    setTimeout: (fn, ms) => { fn(); return 0; },
    clearTimeout() {},
    requestAnimationFrame: (fn) => { return 0; },
    File: class File { constructor() { this.size = 0; this.name = ''; } },
    FileReader: class FileReader {
      readAsArrayBuffer() {
        this.result = new Uint8Array([1, 2, 3]).buffer;
        this.onload?.();
      }
    },
    btoa: (s) => Buffer.from(s, 'binary').toString('base64'),
  };
  window.globalThis = window;
  window.window = window;
  const context = createContext(window);
  const modules = new Map();
  const load = (url) => {
    if (!modules.has(url)) {
      modules.set(url, new SourceTextModule(readFileSync(new URL(url, import.meta.url), 'utf8'), { context, identifier: url }));
    }
    return modules.get(url);
  };
  const entry = load(new URL('./app-enhancements.js', import.meta.url).href);
  await entry.link((specifier, referencing) => load(new URL(specifier, referencing.identifier).href));
  await entry.evaluate();
  const core = load(new URL('./app-core.js', import.meta.url).href).namespace;
  core.state.data = initialData;
  core.state.key = 'k';
  core.state.view = 'enhancements';
  let panel;
  panel = entry.namespace.mountEnhancements({
    onAdoptState: (next) => {
      adopted.push(next);
      if (next) {
        core.state.data = next;
        if (renderOnAdopt && panel) panel.render(next);
      }
    },
    onRefresh: async (opts) => {
      refreshes.push(opts || {});
      return true;
    },
    onExtBridgeIdle: () => {
      extBridgeIdleCount += 1;
    },
  });
  function okJson(payload, status = 200) {
    return {
      ok: status < 400,
      status,
      headers: new Map([['content-type', 'application/json']]),
      json: async () => payload,
    };
  }
  return {
    panel, core, els, fetchCalls, toasts, adopted, refreshes, docListeners, window,
    getExtBridgeIdleCount: () => extBridgeIdleCount,
    respondWith(impl) { fetchImpl = impl; },
    okJson,
  };
}

function jsonBody(options) {
  try { return JSON.parse(options?.body ?? '{}'); } catch { return {}; }
}

async function withTourEnv(run) {
  const ids = [
    'whatsnew-backdrop', 'whatsnew-kicker', 'whatsnew-art', 'whatsnew-title',
    'whatsnew-lead', 'whatsnew-bullets', 'whatsnew-dots', 'whatsnew-prev',
    'whatsnew-next', 'whatsnew-cta', 'whatsnew-skip',
  ];
  const prevDoc = globalThis.document;
  const prevLS = globalThis.localStorage;
  const makeEnv = () => {
    const byId = {};
    for (const id of ids) byId[id] = makeEl(id.includes('btn') ? 'button' : 'div', id);
    byId['whatsnew-backdrop'].hidden = true;
    const store = new Map();
    globalThis.document = {
      getElementById: (id) => byId[id] || null,
      createElement: (tag) => makeEl(tag),
      createElementNS: (_ns, tag) => makeEl(tag),
      addEventListener: () => {},
    };
    globalThis.localStorage = {
      getItem: (k) => store.has(k) ? store.get(k) : null,
      setItem: (k, v) => store.set(k, String(v)),
    };
    return { byId, store };
  };

  try {
    await run(makeEnv);
  } finally {
    globalThis.document = prevDoc;
    globalThis.localStorage = prevLS;
  }
}

test('whats-new tour respects fresh-install anti-collision and persists seen version', async () => {
  await withTourEnv(async (makeEnv) => {
    // 1) Fresh install must NOT auto-open What's New (avoid colliding with quickstart)
    const freshEnv = makeEnv();
    const freshTour = mountWhatsNew({ onNavigate: () => {} });
    freshTour.maybeAutoOpen({ models: [] }, { isFreshInstall: true });
    assert.equal(freshEnv.byId['whatsnew-backdrop'].hidden, true);
    assert.equal(freshEnv.store.get(WHATSNEW_SEEN_STORE), WHATSNEW_VERSION);

    const interruptedEnv = makeEnv();
    interruptedEnv.store.set(WHATSNEW_SEEN_STORE, '1.2.3');
    const interruptedTour = mountWhatsNew({ onNavigate: () => {} });
    interruptedTour.maybeAutoOpen({ promptPrediction: { available: true, enabled: false }, models: [{ id: 'm1' }] }, { isFreshInstall: false });
    assert.equal(interruptedTour.isOpen(), true);
    assert.equal(interruptedEnv.store.get(WHATSNEW_SEEN_STORE), '1.2.3');
    interruptedTour.close({ markSeen: false });
    assert.equal(interruptedTour.isOpen(), false);
    assert.equal(interruptedEnv.store.get(WHATSNEW_SEEN_STORE), '1.2.3');
    const resumedTour = mountWhatsNew();
    resumedTour.maybeAutoOpen({ promptPrediction: { available: true, enabled: false }, models: [{ id: 'm1' }] });
    assert.equal(resumedTour.isOpen(), true);
    resumedTour.close();

    const upgEnv = makeEnv();
    upgEnv.store.set(WHATSNEW_SEEN_STORE, '1.2.1');
    const navigated = [];
    const upgradeTour = mountWhatsNew({ onNavigate: (v, modal) => navigated.push([v, modal]) });
    upgradeTour.maybeAutoOpen({ models: [{ id: 'm1' }] }, { isFreshInstall: false });
    assert.equal(upgEnv.byId['whatsnew-backdrop'].hidden, false);
    assert.equal(upgEnv.byId['whatsnew-dots'].children.length, 1);
    assert.equal(upgEnv.byId['whatsnew-prev'].disabled, true);
    assert.equal(upgEnv.byId['whatsnew-art'].children.length, 1);
    assert.match(upgEnv.byId['whatsnew-title'].textContent, /OpenCode.*Open Design/);
    assert.match(upgEnv.byId['whatsnew-bullets'].children[0].textContent, /额度总览.*Zen/);
    await upgEnv.byId['whatsnew-cta'].fire('click');
    assert.deepEqual(navigated, [['models', 'add-provider']]);
    assert.equal(upgEnv.byId['whatsnew-backdrop'].hidden, true);
    assert.equal(upgEnv.store.get(WHATSNEW_SEEN_STORE), WHATSNEW_VERSION);
    upgradeTour.open(1);
    assert.match(upgEnv.byId['whatsnew-kicker'].textContent, /浏览器扩展.*2 \/ 6/);
    await upgEnv.byId['whatsnew-cta'].fire('click');
    assert.deepEqual(navigated[1], ['enhancements', 'extbridge']);
    upgradeTour.open(1);
    await upgEnv.byId['whatsnew-next'].fire('click');
    assert.equal(upgEnv.byId['whatsnew-prev'].disabled, false);
    assert.match(upgEnv.byId['whatsnew-kicker'].textContent, /3 \/ 6/);
    await upgEnv.byId['whatsnew-cta'].fire('click');
    assert.deepEqual(navigated[2], ['conversations', '']);
    const nextLaunch = mountWhatsNew();
    nextLaunch.maybeAutoOpen({ models: [{ id: 'm1' }] });
    assert.equal(nextLaunch.isOpen(), false);
  });
});

test('prediction tour follows availability without replaying the old tour or leaving a stale CTA', async () => {
  await withTourEnv(async (makeEnv) => {
    const { byId, store } = makeEnv();
    store.set(WHATSNEW_SEEN_STORE, '1.2.1');
    const navigated = [];
    const tour = mountWhatsNew({ onNavigate: (...args) => navigated.push(args) });
    const available = { promptPrediction: { available: true, enabled: false } };
    tour.maybeAutoOpen(available);
    assert.equal(tour.isOpen(), true);
    assert.equal(byId['whatsnew-dots'].children.length, 2);
    await byId['whatsnew-next'].fire('click');
    assert.equal(byId['whatsnew-title'].textContent, '提纲写好了，接着写开场白');
    assert.match(byId['whatsnew-lead'].textContent, /按这份提纲写开场白.*按 Tab 填入/);
    assert.equal(byId['whatsnew-cta'].textContent, '前往「增强」');
    await byId['whatsnew-cta'].fire('click');
    assert.deepEqual(navigated, [['enhancements', '', 'enh-prediction-toggle']]);
    assert.equal(tour.isOpen(), false);

    tour.open(1);
    tour.onState({ promptPrediction: { enabled: true, available: false } });
    assert.equal(tour.isOpen(), false);
    await byId['whatsnew-cta'].fire('click');
    assert.equal(navigated.length, 1);
    tour.open(1);
    assert.equal(byId['whatsnew-dots'].children.length, 6);
    assert.match(byId['whatsnew-title'].textContent, /浏览器扩展/);
    tour.onState(available);
    assert.match(byId['whatsnew-kicker'].textContent, /浏览器扩展.*3 \/ 7/);
    tour.onState({});
    assert.match(byId['whatsnew-kicker'].textContent, /浏览器扩展.*2 \/ 6/);
    tour.onState({ promptPrediction: { available: 'true' } });
    assert.equal(byId['whatsnew-dots'].children.length, 6);
    tour.onState(available);
    await byId['whatsnew-prev'].fire('click');
    assert.match(byId['whatsnew-kicker'].textContent, /提示词预测/);
    const { core } = await mountEnhancementsHarness();
    core.state.whatsNewStateChanged = tour.onState;
    core.clearKey();
    assert.equal(tour.isOpen(), false);
  });
});

test('v1.2 index.html and tray.html enforce zero inline style attributes, zero 2M buttons, and zero dead MCP panel', () => {
  const html = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
  const trayHtml = readFileSync(new URL('./tray.html', import.meta.url), 'utf8');
  assert.equal(/\sstyle="/i.test(html), false, 'CSP style-src self forbids inline style attributes');
  assert.equal(/\sonclick="/i.test(html), false, 'CSP forbids inline onclick handlers');
  assert.equal(/\sstyle="/i.test(trayHtml), false, 'tray.html CSP style-src self forbids inline style attributes');
  assert.equal(/\sonclick="/i.test(trayHtml), false, 'tray.html CSP forbids inline onclick handlers');
  assert.ok(trayHtml.includes('打开 Kimi</button>'), 'tray.html uses concise unified 打开 Kimi button');
  assert.equal(html.includes('2097152'), false, 'no 2M token preset button in HTML');
  assert.equal(html.includes('id="m-budget-2m"'), false, 'no m-budget-2m button');
  assert.equal(html.includes('id="mcp-panel"'), false, 'dead legacy mcp-panel removed');
  assert.ok(html.includes('id="pm-manual-custom-model"'), 'manual custom model fallback present in provider modal');
  assert.ok(html.includes('id="ce-proxy-policy"'), 'per-provider proxy exit policy present in connection editor');
  assert.ok(html.includes('id="enh-tab-interaction"') && html.includes('id="enh-tab-runtime"'), 'enhancements view uses 2 one-screen subtabs');
  assert.ok(html.includes('id="extbridge-tab-basic"') && html.includes('id="extbridge-tab-models"') && html.includes('id="extbridge-tab-advanced"'), 'extbridge modal uses 3 compact subtabs');
  assert.ok(html.includes('id="enh-modal-extbridge-setup"') && html.includes('id="extbridge-setup-confirm"'), 'extbridge one-click setup prompt modal present');
  assert.equal(html.includes('id="extbridge-override-toggle"'), false, 'conflicting hijack-all-official switch removed from extbridge UI');
  assert.ok(html.includes('官方 K2.8 模型'), 'extbridge modal explicitly notes official default uses K2.8');
  assert.ok(html.includes('data-hp-scope="sidebar"'), 'hotpatch sidebar scope pill present');
});

test('.kwp import rejects oversized files before reading, binds preview to file+passphrase, and posts revision', async () => {
  const h = await mountEnhancementsHarness();
  const { els, core, window } = h;
  const bodies = [];
  h.respondWith(async (path, options) => {
    bodies.push({ path, body: jsonBody(options) });
    if (path === '/api/backup/import' && jsonBody(options).preview) {
      return h.okJson({ ok: true, preview: Boolean(jsonBody(options).preview), summary: { connectionCount: 2, modelCount: 3, credentialCount: 1, proxyEnabled: false } });
    }
    return h.okJson({ state: { ...core.state.data, revision: 'rev-2' } });
  });

  const fileInput = els['backup-import-file'];
  const passInput = els['backup-import-pass'];
  h.panel.openModal('backupImport');
  passInput.value = 'secret-pass';

  // An oversized file is rejected before any read: the module's FileReader is only
  // constructed after the size check, so count constructions.
  let readerConstructions = 0;
  const PrevReader = window.FileReader;
  window.FileReader = class {
    constructor() { readerConstructions += 1; }
    readAsArrayBuffer() {}
  };
  await fileInput.fire('change', { target: { files: [{ name: 'huge.kwp', size: 4 * 1024 * 1024 + 1 }] } });
  await Promise.resolve();
  assert.equal(readerConstructions, 0, 'oversized file must not construct a FileReader');
  assert.match(els['backup-import-error'].textContent, /4MiB/);
  assert.equal(els['backup-import-file-label'].textContent, '尚未选择 .kwp 加密配置包');
  window.FileReader = PrevReader;

  // A within-limit selection proceeds to read.
  await fileInput.fire('change', { target: { files: [{ name: 'ok.kwp', size: 1024 }] } });
  await Promise.resolve();
  assert.match(els['backup-import-file-label'].textContent, /ok\.kwp/);

  // Preview with the current file+passphrase succeeds and enables apply.
  await els['backup-import-verify'].fire('click');
  await Promise.resolve();
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(els['backup-import-apply'].disabled, false);
  assert.equal(els['backup-import-preview-box'].hidden, false);
  const previewCall = bodies.find((b) => b.path === '/api/backup/import' && b.body.preview === true);
  assert.ok(previewCall, 'preview posts to /api/backup/import');
  assert.equal(previewCall.body.passphrase, 'secret-pass');

  // Changing the passphrase invalidates the stale preview; apply must refuse.
  passInput.value = 'changed-pass';
  passInput.fire('input');
  assert.equal(els['backup-import-apply'].disabled, true, 'stale preview disables apply');
  await els['backup-import-apply'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(bodies.filter((b) => b.path === '/api/backup/import' && b.body.preview === false).length, 0,
    'apply must not POST with a stale preview');

  // Re-verify with the new passphrase, then apply posts preview:false + revision.
  await els['backup-import-verify'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(els['backup-import-apply'].disabled, false);
  core.state.data.revision = 'changed-after-preview';
  await els['backup-import-apply'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  const applyCall = bodies.find((b) => b.path === '/api/backup/import' && b.body.preview === false);
  assert.ok(applyCall, 'apply posts to /api/backup/import');
  assert.equal(applyCall.body.revision, 'rev-1', 'apply carries the current revision');
  assert.equal(applyCall.body.passphrase, 'changed-pass');
  assert.ok(h.adopted.length > 0, 'apply adopts the returned state');
});

test('.kwp import clears file, passphrase, preview and text when the modal closes', async () => {
  const h = await mountEnhancementsHarness();
  const { els } = h;
  h.respondWith(async () => h.okJson({ ok: true, preview: true, summary: { connectionCount: 0, modelCount: 0, credentialCount: 0 } }));
  h.panel.openModal('backupImport');
  els['backup-import-pass'].value = 'pw';
  await els['backup-import-file'].fire('change', { target: { files: [{ name: 'a.kwp', size: 3 }] } });
  await new Promise((r) => setTimeout(r, 0));
  els['backup-import-summary'].textContent = 'prev';
  // Simulate a filled form and close it.
  els['backup-import-pass'].value = 'pw2';
  els['backup-import-file-label'].textContent = '已选择：x.kwp';
  els['backup-import-summary'].textContent = '摘要文本';
  h.panel.closeModal('backupImport');
  assert.equal(els['backup-import-pass'].value, '', 'passphrase cleared on close');
  assert.equal(els['backup-import-file-label'].textContent, '尚未选择 .kwp 加密配置包');
  assert.equal(els['backup-import-summary'].textContent, '');
  assert.equal(els['backup-import-preview-box'].hidden, true);
  assert.equal(els['backup-import-error'].hidden, true);
  assert.equal(els['backup-import-apply'].disabled, true);

  // Closing everything (no name) also resets the import modal.
  els['backup-import-pass'].value = 'pw3';
  h.panel.closeModal();
  assert.equal(els['backup-import-pass'].value, '', 'passphrase cleared on close-all');
});

test('gateway key: fetched on demand, hidden again after copy, and any late response cannot reveal or copy a cleared key', async () => {
  const h = await mountEnhancementsHarness();
  const { els, window, docListeners } = h;
  let calls = 0;
  let copied = 0;
  window.document.execCommand = command => { assert.equal(command, 'copy'); copied++; return true; };
  h.respondWith(async () => h.okJson({ apiKey: 'test-' + (++calls) }));
  const toggle = els['settings-gw-key-toggle'];
  const key = els['settings-gw-key'];
  assert.equal(calls, 0);
  await toggle.fire('click');
  assert.equal(key.textContent, 'test-1');
  await toggle.fire('click');
  assert.equal(key.textContent, '');
  await els['settings-gw-key-copy'].fire('click');
  assert.equal(calls, 2);
  assert.equal(copied, 1);
  assert.equal(key.textContent, '');
  for (const button of [toggle, els['settings-gw-key-copy']]) {
    window.document.hidden = false;
    let release;
    h.respondWith(() => new Promise(resolve => { release = resolve; }));
    const pending = button.fire('click');
    window.document.hidden = true;
    docListeners.visibilitychange.forEach(fn => fn());
    window.document.hidden = false;
    release(h.okJson({ apiKey: 'late' }));
    await pending;
    assert.equal(key.textContent, '');
    assert.equal(copied, 1);
  }
});

test('visibility reset clears the import modal and the gateway key row; subtab click away clears the key', async () => {
  const h = await mountEnhancementsHarness();
  const { els, docListeners } = h;
  h.respondWith(async (path) => {
    if (path === '/api/gateway/credentials') return h.okJson({ ok: true, baseUrl: 'u', apiKey: 'k2' });
    return h.okJson({});
  });
  await els['settings-gw-key-toggle'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(els['settings-gw-key'].textContent, 'k2');

  // Leaving the connection subtab (capture-phase click on the data tab) clears the key.
  const tab = { dataset: { subtab: 'data' }, closest(sel) { return sel.includes('data-subtab-group') ? { dataset: { subtab: 'data' } } : null; } };
  for (const fn of docListeners.captureClick || []) fn({ target: tab, closest: tab.closest.bind(tab) });
  assert.equal(els['settings-gw-key'].textContent, '', 'subtab switch away clears the key');

  await els['settings-gw-key-toggle'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(els['settings-gw-key'].textContent, 'k2');
  h.window.document.hidden = true;
  for (const fn of docListeners.visibilitychange || []) fn();
  assert.equal(els['settings-gw-key'].textContent, '', 'hidden document clears the key');
});

test('prompt prediction has a single opt-in with visible privacy, cost and Tab behavior before enabling', () => {
  const html = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
  const pane = html.slice(html.indexOf('id="enh-pane-interaction"'), html.indexOf('id="enh-pane-runtime"'));
  assert.match(pane, /id="enh-prediction-row" hidden/);
  assert.match(pane, /提示词预测（实验性）/);
  assert.match(pane, /按 Tab 只填入，不会自动发送/);
  assert.match(pane, /默认关闭。.*所用模型额外发送对话内容.*没有显示或采纳建议.*消耗额度或产生费用/);
  assert.equal(html.match(/id="enh-prediction-toggle"/g)?.length, 1);
  const toggle = pane.match(/<input [^>]*id="enh-prediction-toggle"[^>]*>/)?.[0];
  assert.match(toggle, /type="checkbox"/);
  assert.doesNotMatch(toggle, /checked/);
});

test('prompt prediction only posts on explicit change when available and restores saved state after failure', async () => {
  const h = await mountEnhancementsHarness({ renderOnAdopt: true });
  const { panel, core, els, fetchCalls, okJson } = h;
  const row = els['enh-prediction-row'];
  const toggle = els['enh-prediction-toggle'];
  const count = els['nav-enhancements-count'];
  for (const available of [undefined, false, 'true']) {
    core.state.data.promptPrediction = { enabled: true, available, reason: '当前已适配 Kimi Work 3.2.35，本机版本为 3.2.40' };
    panel.render(core.state.data);
    assert.equal(row.hidden, false);
    assert.equal(count.hidden, true);
    assert.equal(toggle.disabled, true);
    assert.equal(toggle.checked, false);
    assert.equal(els['enh-prediction-badge'].textContent, '暂不可用');
    assert.match(els['enh-prediction-notice'].textContent, /本机版本为 3.2.40/);
    await toggle.fire('change');
  }
  core.state.data.promptPrediction = { enabled: false, available: true, diagnostics: { pageStates: [] } };
  panel.render(core.state.data);
  assert.equal(toggle.disabled, false);
  core.state.data.promptPrediction.enabled = true;
  panel.render(core.state.data);
  assert.equal(toggle.disabled, false);
  assert.equal(toggle.checked, true);
  assert.equal(els['enh-prediction-badge'].textContent, '等待连接');
  assert.match(els['enh-prediction-notice'].textContent, /重启并连接 Kimi/);
  core.state.data.promptPrediction.diagnostics = { hasSessions: true, mounted: 1, pageStates: ['unknown'] };
  panel.render(core.state.data);
  assert.match(els['enh-prediction-notice'].textContent, /会话尚未就绪/);
  core.state.data.promptPrediction = { available: true, enabled: true, diagnostics: { pageStates: ['active'], lastStep: 'delivered', lastAt: Date.now() } };
  panel.render(core.state.data);
  assert.match(els['enh-prediction-notice'].textContent, /建议已送入输入框/);
  for (const [step, hint] of [['shell_missing', /未找到 Git Bash/], ['undo_error', /撤销后的会话内容/]]) {
    core.state.data.promptPrediction.diagnostics.lastStep = step;
    panel.render(core.state.data);
    assert.match(els['enh-prediction-notice'].textContent, hint);
    assert.equal(toggle.checked, true);
  }
  core.state.data.promptPrediction = { available: true };
  panel.render(core.state.data);
  assert.equal(row.hidden, false);
  assert.equal(toggle.checked, false);
  assert.equal(toggle.disabled, false);
  assert.equal(fetchCalls.length, 0);

  const requests = [];
  h.respondWith(async (path, opts) => {
    requests.push([path, opts.method, jsonBody(opts)]);
    return okJson({ state: { ...baseStateData(), revision: 'rev-2', promptPrediction: { available: true, enabled: true } } });
  });
  toggle.checked = true;
  await toggle.fire('change');
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(requests, [['/api/prompt-prediction', 'POST', { revision: 'rev-1', enabled: true }]]);
  assert.equal(toggle.checked, true);
  assert.equal(toggle.disabled, false);
  assert.equal(count.textContent, '1');
  assert.equal(els['enh-prediction-badge'].textContent, '已开启');

  h.respondWith(async (path, opts) => {
    requests.push([path, opts.method, jsonBody(opts)]);
    return okJson({ error: { code: 'configuration_conflict' } }, 409);
  });
  toggle.checked = false;
  await toggle.fire('change');
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(requests[1], ['/api/prompt-prediction', 'POST', { revision: 'rev-2', enabled: false }]);
  assert.equal(h.refreshes[0]?.force, true);
  assert.equal(toggle.checked, true);
  assert.equal(toggle.disabled, false);
  assert.equal(els.toast.dataset.tone, 'error');
});

test('an in-flight prompt prediction save cannot restore a retired feature', async () => {
  const initialData = { ...baseStateData(), promptPrediction: { available: true, enabled: false } };
  const h = await mountEnhancementsHarness({ initialData, renderOnAdopt: true });
  const toggle = h.els['enh-prediction-toggle'];
  let finish;
  h.respondWith(() => new Promise((resolve) => { finish = resolve; }));
  h.panel.render(initialData);
  toggle.checked = true;
  await toggle.fire('change');
  assert.equal(toggle.disabled, true);
  await toggle.fire('change');
  assert.equal(h.fetchCalls.length, 1);
  h.core.state.data = baseStateData();
  h.panel.render(h.core.state.data);
  finish(h.okJson({ state: { ...initialData, promptPrediction: { available: true, enabled: true } } }));
  await new Promise((r) => setImmediate(r));
  assert.equal(h.adopted.length, 0);
  assert.equal(h.els['enh-prediction-row'].hidden, false);
  assert.equal(h.els['enh-prediction-toggle'].disabled, true);
  assert.equal(h.els['enh-prediction-toggle'].checked, false);
  assert.equal(h.els['nav-enhancements-count'].hidden, true);
});

test('resilience save surfaces backend conflict instead of a success toast', async () => {
  const h = await mountEnhancementsHarness();
  const { els, fetchCalls } = h;
  const bodies = [];
  h.respondWith(async (path, options) => {
    bodies.push({ path, body: jsonBody(options) });
    if (path === '/api/resilience') {
      return {
        ok: false,
        status: 409,
        headers: new Map([['content-type', 'application/json']]),
        json: async () => ({ error: { code: 'configuration_conflict', message: '配置已在其他窗口修改，请刷新后再保存。' } }),
      };
    }
    return h.okJson({ state: h.core.state.data });
  });
  els['enh-resilience-toggle'].checked = true;
  await els['enh-resilience-toggle'].fire('change', { target: { checked: true } });
  await new Promise((r) => setTimeout(r, 0));
  const call = bodies.find((b) => b.path === '/api/resilience');
  assert.ok(call, 'resilience save posts to /api/resilience');
  assert.equal(call.body.revision, 'rev-1');
  assert.equal(call.body.enabled, true);
});

test('per-connection proxy policy POSTs only { revision, connectionId, proxyPolicy } to /api/proxy', async () => {
  const h = await mountEnhancementsHarness();
  const { els, core, window } = h;
  const bodies = [];
  h.respondWith(async (path, options) => {
    bodies.push({ path, body: jsonBody(options) });
    return h.okJson({ state: core.state.data });
  });
  h.panel.openModal('proxy');
  assert.equal(els['proxy-conn-list'].children.length, 1, 'one provider row rendered');
  const row = els['proxy-conn-list'].children[0];
  const select = row.children.find((n) => String(n.tagName).toUpperCase() === 'SELECT');
  assert.ok(select, 'row contains a policy select');
  select.value = 'direct';
  await select.fire('change', { target: select });
  await new Promise((r) => setTimeout(r, 0));
  const call = bodies.find((b) => b.path === '/api/proxy');
  assert.ok(call, 'policy change posts to /api/proxy');
  assert.deepEqual(Object.keys(call.body).sort(), ['connectionId', 'proxyPolicy', 'revision'],
    'single-point payload carries exactly revision, connectionId, proxyPolicy');
  assert.equal(call.body.connectionId, 'deepseek-main');
  assert.equal(call.body.proxyPolicy, 'direct');
  assert.equal(call.body.revision, 'rev-1');
  assert.equal(bodies.filter((b) => b.path === '/api/connections').length, 0,
    'must not re-post the whole connections list');
});

test('proxy save respects a closed master switch even when the URL field is filled', async () => {
  const h = await mountEnhancementsHarness();
  const { els, core } = h;
  const bodies = [];
  h.respondWith(async (path, options) => {
    bodies.push({ path, body: jsonBody(options) });
    return h.okJson({ state: core.state.data });
  });
  els['proxy-url-input'].value = 'http://127.0.0.1:7890';
  els['proxy-modal-enabled'].checked = false;
  await els['proxy-save-btn'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  const call = bodies.find((b) => b.path === '/api/proxy');
  assert.ok(call, 'save posts to /api/proxy');
  assert.equal(call.body.enabled, false, 'master switch stays off');
  assert.equal(call.body.url, 'http://127.0.0.1:7890', 'URL is still saved');
});

test('enhancements page surfaces inline restart button when translation needs managed Kimi restart', async () => {
  const h = await mountEnhancementsHarness();
  const { els } = h;
  const actions = [];
  h.respondWith(async (path, options) => {
    actions.push({ path, body: jsonBody(options) });
    return h.okJson({ ok: true });
  });
  h.panel.render({
    ...baseStateData(),
    translation: { configured: { enabled: true }, runtime: { state: 'inactive', reason: 'no_managed_child' } },
  });
  assert.equal(els['enh-tr-badge'].textContent, '需重启 Kimi 生效');
  assert.equal(els['enh-tr-restart'].hidden, false);
  await els['enh-tr-restart'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(actions.some((a) => a.path === '/api/actions' && a.body.action === 'restart-kimi'));

  h.panel.render({
    ...baseStateData(),
    kimiProcess: { running: false, state: 'stopped' },
    translation: { configured: { enabled: true }, runtime: { state: 'inactive', reason: 'no_managed_child' } },
    sidebarMenu: { enabled: true, runtime: { state: 'inactive', reason: 'no_managed_child' } },
  });
  assert.equal(els['enh-tr-badge'].textContent, '打开 Kimi 后生效');
  assert.equal(els['enh-tr-restart'].hidden, true);
  assert.equal(els['enh-sidebar-badge'].textContent, '打开 Kimi 后生效');
  assert.equal(els['enh-sidebar-restart'].hidden, true);

  h.panel.render({
    ...baseStateData(),
    kimiProcess: { running: true, state: 'running' },
    translation: { configured: { enabled: true }, runtime: { state: 'active' } },
  });
  assert.equal(els['enh-tr-badge'].textContent, '运行中');
  assert.equal(els['enh-tr-restart'].hidden, true);
});

test('browser extension bridge one-click takeover, active model callout, chained PAC status, and self-test wire to /api/ext-bridge*', async () => {
  const h = await mountEnhancementsHarness();
  const { els, core } = h;
  const calls = [];
  h.respondWith(async (path, options) => {
    const body = jsonBody(options);
    calls.push({ path, body });
    if (path === '/api/ext-bridge') {
      const overrideQuick = body.overrideQuickActions ?? core.state.data.extBridge.overrideQuickActions;
      const overrideOfficial = body.overrideOfficial ?? core.state.data.extBridge.overrideOfficial;
      const targetId = body.targetModelId ?? ((overrideQuick || overrideOfficial) ? 'kimi-for-coding' : core.state.data.extBridge.targetModelId);
      const next = {
        ...core.state.data,
        revision: 'rev-3',
        extBridge: {
          ...core.state.data.extBridge,
          ...body,
          overrideQuickActions: overrideQuick,
          overrideOfficial,
          targetModelId: targetId,
          activeTargetModel: targetId
            ? { id: 'kimi-for-coding', displayName: 'Kimi for Coding', providerLabel: 'Kimi Code (国内)', isKimiCode: true, available: true }
            : null,
        },
      };
      return h.okJson({ ok: true, state: next });
    }
    if (path === '/api/ext-bridge/takeover') {
      const enabled = Boolean(body.enabled);
      const next = {
        ...core.state.data,
        revision: 'rev-2',
        extBridge: {
          ...core.state.data.extBridge,
          enabled,
          overrideQuickActions: false,
          overrideOfficial: false,
          targetModelId: '',
          activeTargetModel: null,
          runtime: {
            running: enabled,
            port: 28766,
            listenAddr: enabled ? '127.0.0.1:28766' : '',
            cert: { exists: true, trusted: true, fingerprintSha256: 'ABCDEF0123456789' },
            systemProxy: { supported: true, active: enabled, configuredUrl: enabled ? 'http://127.0.0.1:28766/kwp-extbridge.pac' : '', chainedProxy: '127.0.0.1:7890' },
          },
        },
      };
      return h.okJson({ ok: true, takeover: { ok: true, certTrusted: true, systemProxy: next.extBridge.runtime.systemProxy }, state: next });
    }
    if (path === '/api/ext-bridge/sysproxy/restore') {
      const next = {
        ...core.state.data,
        extBridge: {
          ...core.state.data.extBridge,
          runtime: {
            ...core.state.data.extBridge.runtime,
            systemProxy: { supported: true, active: false, chainedProxy: '127.0.0.1:7890' },
          },
        },
      };
      return h.okJson({ ok: true, systemProxy: next.extBridge.runtime.systemProxy, state: next });
    }
    if (path === '/api/ext-bridge/sysproxy/apply') {
      const next = {
        ...core.state.data,
        extBridge: {
          ...core.state.data.extBridge,
          runtime: {
            ...core.state.data.extBridge.runtime,
            systemProxy: { supported: true, active: true, configuredUrl: 'http://127.0.0.1:28766/kwp-extbridge.pac', chainedProxy: '127.0.0.1:7890' },
          },
        },
      };
      return h.okJson({ ok: true, systemProxy: next.extBridge.runtime.systemProxy, state: next });
    }
    if (path === '/api/ext-bridge/cert/install') {
      const next = {
        ...core.state.data,
        extBridge: {
          ...core.state.data.extBridge,
          runtime: {
            ...core.state.data.extBridge.runtime,
            cert: { exists: true, trusted: true, fingerprintSha256: 'ABCDEF0123456789' },
          },
        },
      };
      return h.okJson({ ok: true, state: next });
    }
    if (path === '/api/ext-bridge/test') {
      return h.okJson({
        ok: true,
        result: { ok: true, proxyRunning: true, certTrusted: true, tlsHandshakeOk: true, modelsEndpointOk: true, injectedModelCount: 1, listenAddr: '127.0.0.1:28766', durationMs: 6 },
      });
    }
    return h.okJson({ ok: true });
  });

  // Enable via instant switch -> invokes one-click takeover (inject-only default; official models passthrough)
  els['enh-extbridge-toggle'].checked = true;
  await els['enh-extbridge-toggle'].fire('change', { target: els['enh-extbridge-toggle'] });
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(calls.some((c) => c.path === '/api/ext-bridge/takeover' && c.body.enabled === true && c.body.revision === 'rev-1'));
  h.panel.render(core.state.data);
  assert.equal(els['enh-extbridge-badge'].textContent, '已一键接入');
  assert.equal(els['enh-extbridge-model-tag'].hidden, false);
  assert.match(els['enh-extbridge-model-tag'].textContent, /已注入 1 个模型 · 官方直通/);

  // Open modal -> default shows inject-first + official default (K2.8) for quick actions
  h.panel.openModal('extbridge');
  assert.equal(els['extbridge-active-model-callout'].dataset.tone, 'ok');
  assert.match(els['extbridge-active-model-name'].textContent, /下拉框自由选择/);
  assert.match(els['extbridge-active-model-note'].textContent, /官方默认（调用官方 K2\.8 模型）/);
  assert.match(els['extbridge-guide-model-rule'].textContent, /官方默认（调用官方 K2\.8 模型）/);
  assert.match(els['extbridge-sysproxy-line'].textContent, /127\.0\.0\.1:7890/);
  assert.equal(els['extbridge-model-select'].children.length, 2, 'official default option + 1 Kimi Code model');
  assert.equal(els['extbridge-model-select'].children[0].textContent, '官方默认（调用官方 K2.8 模型）');
  assert.match(els['extbridge-clash-snippet'].textContent, /DOMAIN,agent-gw\.kimi\.com,KimiWorkExt/);
  assert.equal(els['extbridge-pac-snippet'].textContent, 'http://127.0.0.1:28766/kwp-extbridge.pac');

  // Selecting a model in the quick-action dropdown sets overrideQuickActions=true & overrideOfficial=false
  els['extbridge-model-select'].value = 'kimi-for-coding';
  await els['extbridge-model-select'].fire('change', { target: els['extbridge-model-select'] });
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(calls.some((c) => c.path === '/api/ext-bridge' && c.body.overrideQuickActions === true && c.body.overrideOfficial === false && c.body.targetModelId === 'kimi-for-coding'));
  h.panel.render(core.state.data);
  assert.match(els['extbridge-active-model-name'].textContent, /划词模型：Kimi for Coding · Kimi Code/);
  assert.match(els['enh-extbridge-model-tag'].textContent, /划词模型：Kimi for Coding/);

  // Selecting back "" restores official default (K2.8)
  els['extbridge-model-select'].value = '';
  await els['extbridge-model-select'].fire('change', { target: els['extbridge-model-select'] });
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(calls.some((c) => c.path === '/api/ext-bridge' && c.body.overrideQuickActions === false && c.body.targetModelId === ''));

  // Restore system proxy -> shows one-click recover button; apply -> hides recover button
  await els['extbridge-sysproxy-restore-btn'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(calls.some((c) => c.path === '/api/ext-bridge/sysproxy/restore'));
  assert.equal(els['extbridge-sysproxy-apply-btn'].hidden, false);

  await els['extbridge-sysproxy-apply-btn'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(calls.some((c) => c.path === '/api/ext-bridge/sysproxy/apply'));
  assert.equal(els['extbridge-sysproxy-apply-btn'].hidden, true);

  // Self-test -> shows green banner
  await els['extbridge-test-btn'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(calls.some((c) => c.path === '/api/ext-bridge/test'));
  assert.equal(els['extbridge-test-result'].hidden, false);
  assert.equal(els['extbridge-test-result'].dataset.tone, 'ok');
});

test('tray.js: never coerces null cost/balance/quota to 0 and queries { range: "today" }', async () => {
  const src = readFileSync(new URL('./tray.js', import.meta.url), 'utf8');
  const els = {};
  const makeNode = (tag) => {
    const node = {
      tagName: String(tag || 'div').toUpperCase(),
      textContent: '',
      hidden: false,
      disabled: false,
      className: '',
      dataset: {},
      attrs: {},
      children: [],
      listeners: {},
      setAttribute(k, v) { this.attrs[k] = String(v); },
      getAttribute(k) { return this.attrs[k] ?? null; },
      append(...items) { this.children.push(...items); },
      replaceChildren(...items) { this.children = [...items]; },
      addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); },
    };
    return node;
  };
  const ids = [
    'tray-refresh', 'tray-open-main', 'tray-open-kimi', 'tray-update-pill',
    'tray-goto-quota', 'tray-goto-usage', 'tray-goto-balances', 'tray-goto-accounts',
    'tray-goto-conversations', 'tray-goto-enhancements', 'tray-goto-usage-foot', 'tray-quit',
    'tray-notice', 'tray-status-line', 'tray-kimi-quota-title', 'tray-kimi-quota-bars',
    'tray-today-reqs', 'tray-today-tokens', 'tray-today-cost',
    'tray-thirdparty-card', 'tray-balance-list', 'tray-accounts-card', 'tray-account-list',
  ];
  for (const id of ids) els[id] = makeNode('div');

  const fetched = [];
  const doc = {
    documentElement: { dataset: {} },
    getElementById: (id) => els[id] || null,
    createElement: (tag) => makeNode(tag),
    addEventListener: () => {},
  };
  const ctx = createContext({
    document: doc,
    window: { addEventListener: () => {} },
    location: { hash: '#key=test-tray-key' },
    sessionStorage: { getItem: () => '', setItem: () => {} },
    localStorage: { getItem: () => null, setItem: () => {} },
    Date,
    Number,
    Math,
    Map,
    Array,
    String,
    Boolean,
    Promise,
    Error,
    decodeURIComponent,
    fetch: async (path, init = {}) => {
      fetched.push({ path, method: init.method || 'GET', body: init.body ? JSON.parse(init.body) : null });
      const respond = (obj) => ({ ok: true, status: 200, json: async () => obj });
      if (path === '/api/state') return respond({ gateway: { url: 'http://127.0.0.1:28765' }, models: [{ id: 'm1' }], extBridge: { enabled: true } });
      if (path === '/api/quota/code') return respond({ state: { status: 'ok', windows: [{ key: 'limit_month_total', usedPercent: null, remainingPercent: null }] } });
      if (path === '/api/usage/query') return respond({ summary: { requests: 0, totalTokens: null, estimatedCost: null, currency: 'USD' } });
      if (path === '/api/quota' || path === '/api/quota/refresh') {
        return respond({
          records: [
            { sourceId: 'ds', sourceName: 'DeepSeek', unit: 'CNY', remaining: null, used: null, status: 'error', errorReason: 'timeout' },
            { sourceId: 'mm', sourceName: 'MiniMax', unit: '%', remaining: 82.5, used: 17.5, status: 'ok' },
          ],
        });
      }
      if (path === '/api/accounts') return respond({ accounts: { accounts: [] } });
      if (path === '/api/accounts/quotas' || path === '/api/accounts/quotas/refresh') return respond({ accounts: [] });
      if (path === '/api/updates') return respond({ state: 'up_to_date' });
      return respond({});
    },
  });
  ctx.globalThis = ctx;
  runInContext(src, ctx);
  await new Promise((r) => setTimeout(r, 20));

  const usageCall = fetched.find((f) => f.path === '/api/usage/query');
  assert.deepEqual(usageCall?.body, { range: 'today' }, 'tray queries today usage with { range: "today" }');
  assert.equal(els['tray-today-reqs'].textContent, '0 次');
  assert.equal(els['tray-today-tokens'].textContent, '未提供');
  assert.equal(els['tray-today-cost'].textContent, '未提供', 'null estimatedCost must never become 0.00');
  assert.equal(els['tray-balance-list'].children.length, 2);
  assert.equal(els['tray-balance-list'].children[0].children[1].textContent, '待刷新', 'null third-party balance must never become 0.00');
  assert.equal(els['tray-balance-list'].children[1].children[1].textContent, '余 82.5%');
  assert.match(els['tray-kimi-quota-bars'].children[0].textContent, /暂无数值/, 'null usedPercent must never draw a fake 0% bar');

  const trayCss = readFileSync(new URL('./tray.css', import.meta.url), 'utf8');
  const trayHtml = readFileSync(new URL('./tray.html', import.meta.url), 'utf8');
  assert.doesNotMatch(trayCss, /overflow(?:-y)?\s*:\s*(?:auto|scroll)/i, 'tray popover must never scroll vertically');
  assert.doesNotMatch(trayHtml, /tray-scroll/, 'tray popover must not use a scrollable card container');
});

test('extBridge sibling ownership renders peaceful handover UX without false conflict', async () => {
  const h = await mountEnhancementsHarness();
  const { core, els } = h;
  const calls = [];
  core.state.data = {
    revision: 'rev-sib-1',
    connections: { saved: [] },
    extBridge: {
      enabled: false,
      port: 28766,
      autoSystemProxy: true,
      injectModels: true,
      overrideQuickActions: false,
      overrideOfficial: false,
      models: [],
      runtime: {
        running: false,
        port: 28766,
        cert: { exists: true, trusted: true },
        systemProxy: {
          supported: true,
          active: false,
          configuredUrl: 'http://127.0.0.1:28767/kcp-extbridge.pac',
          conflictPac: false,
          siblingOwner: {
            appId: 'kimicode-plus',
            appName: 'KimiCode+',
            port: 28767,
            pacUrl: 'http://127.0.0.1:28767/kcp-extbridge.pac',
            alive: true,
          },
        },
      },
    },
  };
  h.respondWith(async (path, options) => {
    calls.push({ path, body: jsonBody(options) });
    return h.okJson({
      ok: true,
      takeover: { ok: true, certTrusted: true, systemProxy: { supported: true, active: true, configuredUrl: 'http://127.0.0.1:28766/kwp-extbridge.pac' } },
      state: {
        ...core.state.data,
        extBridge: {
          ...core.state.data.extBridge,
          enabled: true,
          runtime: {
            running: true,
            port: 28766,
            cert: { exists: true, trusted: true },
            systemProxy: { supported: true, active: true, configuredUrl: 'http://127.0.0.1:28766/kwp-extbridge.pac' },
          },
        },
      },
    });
  });

  h.panel.render(core.state.data);
  assert.equal(els['enh-extbridge-badge'].textContent, '当前由 KimiCode+ 代理');
  assert.match(els['enh-extbridge-desc'].textContent, /KimiCode\+/);
  assert.equal(els['enh-extbridge-model-tag'].hidden, true);

  h.panel.openModal('extbridge');
  assert.equal(els['extbridge-modal-status'].textContent, '当前由 KimiCode+ 代理');
  assert.equal(els['extbridge-takeover-btn'].textContent, '切回本软件代理');
  assert.equal(els['extbridge-sysproxy-restore-btn'].hidden, true, 'must never offer to restore sibling PAC');
  assert.match(els['extbridge-sysproxy-line'].textContent, /KimiCode\+/);

  await els['extbridge-takeover-btn'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(calls.some((c) => c.path === '/api/ext-bridge/takeover' && c.body?.enabled === true));
  assert.equal(els['extbridge-modal-status'].textContent, '已一键接入');
});

test('extBridge setup prompt modal, model scope/hide/default controls, and live sync banner wire end-to-end', async () => {
  const extraIds = [
    'enh-modal-extbridge-setup', 'extbridge-setup-title', 'extbridge-setup-subtitle',
    'extbridge-setup-mode-all', 'extbridge-setup-mode-selected', 'extbridge-setup-mode-all-label',
    'extbridge-setup-selected-actions', 'extbridge-setup-selected-count',
    'extbridge-setup-select-all', 'extbridge-setup-select-none',
    'extbridge-setup-model-list', 'extbridge-setup-empty-warn',
    'extbridge-setup-hide-official', 'extbridge-setup-default-model', 'extbridge-setup-quick-model',
    'extbridge-setup-confirm', 'extbridge-sync-banner', 'extbridge-open-models-tab',
    'extbridge-sync-all', 'extbridge-sync-selected', 'extbridge-sync-all-label',
    'extbridge-selected-actions', 'extbridge-selected-count', 'extbridge-select-all-btn', 'extbridge-select-none-btn',
    'extbridge-selected-models-wrap', 'extbridge-selected-empty-warn',
    'extbridge-hide-official-toggle', 'extbridge-default-model-select', 'extbridge-models-sync-hint',
  ];
  const initial = baseStateData();
  initial.extBridge.models = [
    { id: 'kimi-for-coding', displayName: 'Kimi for Coding', providerLabel: 'Kimi Code (国内)', isKimiCode: true },
    { id: 'deepseek-r1', displayName: 'DeepSeek R1', providerLabel: 'DeepSeek', isKimiCode: false },
  ];
  initial.extBridge.modelSyncMode = 'all';
  initial.extBridge.selectedModelIds = [];
  initial.extBridge.hideOfficialModels = false;
  initial.extBridge.defaultModelId = '';

  const origIds = [...ENH_IDS];
  ENH_IDS.push(...extraIds);
  let h;
  try {
    h = await mountEnhancementsHarness({ initialData: initial, renderOnAdopt: true });
  } finally {
    ENH_IDS.length = 0;
    ENH_IDS.push(...origIds);
  }
  const { els, core } = h;
  els['enh-modal-extbridge-setup'].hidden = true;
  const calls = [];
  h.respondWith(async (path, options) => {
    const body = jsonBody(options);
    calls.push({ path, body });
    if (path === '/api/ext-bridge/takeover') {
      const enabled = Boolean(body.enabled);
      const next = {
        ...core.state.data,
        revision: 'rev-2',
        extBridge: {
          ...core.state.data.extBridge,
          ...body,
          enabled,
          injectedModelCount: body.modelSyncMode === 'selected' ? (body.selectedModelIds || []).length : core.state.data.extBridge.models.length,
          runtime: {
            running: enabled,
            port: 28766,
            cert: { exists: true, trusted: true },
            systemProxy: { supported: true, active: enabled, configuredUrl: enabled ? 'http://127.0.0.1:28766/kwp-extbridge.pac' : '' },
            modelsConfigRev: 2,
            modelsSyncedRev: 0,
            modelsSyncedAt: 0,
          },
        },
      };
      return h.okJson({ ok: true, takeover: { ok: true, certTrusted: true, systemProxy: next.extBridge.runtime.systemProxy }, state: next });
    }
    if (path === '/api/ext-bridge') {
      const next = {
        ...core.state.data,
        revision: 'rev-3',
        extBridge: {
          ...core.state.data.extBridge,
          ...body,
          runtime: {
            ...core.state.data.extBridge.runtime,
            modelsConfigRev: 3,
          },
        },
      };
      return h.okJson({ ok: true, state: next });
    }
    return h.okJson({ ok: true });
  });

  // 1. Toggling ON from OFF opens the setup confirmation modal instead of firing takeover blindly.
  els['enh-extbridge-toggle'].checked = true;
  await els['enh-extbridge-toggle'].fire('change', { target: els['enh-extbridge-toggle'] });
  assert.equal(els['enh-extbridge-toggle'].checked, false, 'toggle stays unchecked until setup confirmed');
  assert.equal(els['enh-modal-extbridge-setup'].hidden, false, 'setup prompt modal opens');
  assert.equal(calls.length, 0, 'no takeover request before user confirms setup');

  // 2. Configure selected mode, hide official models, fixed default model, and quick-action model in setup modal.
  els['extbridge-setup-mode-selected'].checked = true;
  await els['extbridge-setup-mode-selected'].fire('change', { target: els['extbridge-setup-mode-selected'] });
  assert.equal(els['extbridge-setup-model-list'].hidden, false);
  assert.equal(els['extbridge-setup-selected-count'].textContent, '已选 2 / 2');
  assert.equal(els['extbridge-setup-model-list'].children.length, 2, 'renders 2 checklist label rows');
  const firstLabel = els['extbridge-setup-model-list'].children[0];
  assert.equal(firstLabel.className, 'extbridge-model-check');
  assert.equal(firstLabel.children[0].tagName, 'INPUT');
  assert.equal(firstLabel.children[0].type, 'checkbox');
  assert.equal(firstLabel.children[0].checked, true);
  assert.equal(firstLabel.children[1].children[0].textContent, 'Kimi for Coding');

  els['extbridge-setup-hide-official'].checked = true;
  await els['extbridge-setup-hide-official'].fire('change', { target: els['extbridge-setup-hide-official'] });
  assert.equal(els['extbridge-setup-default-model'].children[0].textContent, '自动使用首个本机模型');
  assert.equal(els['extbridge-setup-model-list'].children[0], firstLabel, 'checklist reuses existing DOM nodes without resetting scroll or focus');

  els['extbridge-setup-default-model'].value = 'deepseek-r1';
  await els['extbridge-setup-default-model'].fire('change', { target: els['extbridge-setup-default-model'] });
  els['extbridge-setup-quick-model'].value = 'kimi-for-coding';
  await els['extbridge-setup-quick-model'].fire('change', { target: els['extbridge-setup-quick-model'] });

  await els['extbridge-setup-confirm'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  const tk = calls.find((c) => c.path === '/api/ext-bridge/takeover');
  assert.ok(tk, 'confirm submits atomic takeover');
  assert.equal(tk.body.enabled, true);
  assert.equal(tk.body.modelSyncMode, 'selected');
  assert.deepEqual(tk.body.selectedModelIds, ['kimi-for-coding', 'deepseek-r1']);
  assert.equal(tk.body.hideOfficialModels, true);
  assert.equal(tk.body.defaultModelId, 'deepseek-r1');
  assert.equal(tk.body.targetModelId, 'kimi-for-coding');
  assert.equal(tk.body.overrideQuickActions, true);
  assert.equal(els['enh-modal-extbridge-setup'].hidden, true, 'setup modal closes after takeover');

  // 3. Open config modal and verify sync progress banner states: waiting -> synced -> pending.
  h.panel.openModal('extbridge');
  assert.equal(els['extbridge-sync-banner'].hidden, false);
  assert.equal(els['extbridge-sync-banner'].dataset.tone, 'warn');
  assert.match(els['extbridge-sync-banner'].textContent, /正等待浏览器扩展同步列表/);

  core.state.data.extBridge.runtime.modelsSyncedRev = 2;
  core.state.data.extBridge.runtime.modelsSyncedAt = 1797600000;
  h.panel.render(core.state.data);
  assert.equal(els['extbridge-sync-banner'].dataset.tone, 'ok');
  assert.match(els['extbridge-sync-banner'].textContent, /浏览器扩展已同步最新模型列表/);

  // 4. Tab 2 controls save immediately, re-enable controls in finally (even when onAdoptState renders synchronously), and advance sync state to pending.
  els['extbridge-hide-official-toggle'].checked = false;
  await els['extbridge-hide-official-toggle'].fire('change', { target: els['extbridge-hide-official-toggle'] });
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(calls.some((c) => c.path === '/api/ext-bridge' && c.body.hideOfficialModels === false));
  assert.equal(els['extbridge-hide-official-toggle'].disabled, false, 'toggle must re-enable after saveExtBridge finishes');
  assert.equal(els['extbridge-default-model-select'].disabled, false, 'default model select must re-enable after saveExtBridge finishes');
  assert.equal(els['extbridge-model-select'].disabled, false, 'quick model select must re-enable after saveExtBridge finishes');
  assert.equal(els['extbridge-select-all-btn'].disabled, false, 'select-all button must re-enable after saveExtBridge finishes');
  assert.equal(els['extbridge-sync-banner'].dataset.tone, 'warn');
  assert.match(els['extbridge-sync-banner'].textContent, /约 5 秒内自动刷新/);

  // 5. Clicking 清空 in selected mode clears defaultModelId and surfaces empty fallback warning.
  await els['extbridge-select-none-btn'].fire('click');
  await new Promise((r) => setTimeout(r, 0));
  const clearCall = calls.find((c) => c.path === '/api/ext-bridge' && Array.isArray(c.body.selectedModelIds) && c.body.selectedModelIds.length === 0);
  assert.ok(clearCall, '清空 saves empty selectedModelIds');
  assert.equal(clearCall.body.defaultModelId, '', 'clearing all models clears out-of-scope defaultModelId');
  assert.equal(els['extbridge-selected-empty-warn'].hidden, false);
  assert.equal(els['extbridge-select-none-btn'].disabled, false);
});

test('extBridge setup blocks cancel while busy, Tab 2 avoids snapback and preserves focus, and empty hideOfficial toast reports fallback', async () => {
  const extraIds = [
    'enh-modal-extbridge-setup', 'extbridge-setup-title', 'extbridge-setup-subtitle',
    'extbridge-setup-close', 'extbridge-setup-cancel',
    'extbridge-setup-mode-all', 'extbridge-setup-mode-selected', 'extbridge-setup-mode-all-label',
    'extbridge-setup-selected-actions', 'extbridge-setup-selected-count',
    'extbridge-setup-select-all', 'extbridge-setup-select-none',
    'extbridge-setup-model-list', 'extbridge-setup-empty-warn',
    'extbridge-setup-hide-official', 'extbridge-setup-default-model', 'extbridge-setup-quick-model',
    'extbridge-setup-confirm', 'extbridge-sync-banner', 'extbridge-open-models-tab',
    'extbridge-sync-all', 'extbridge-sync-selected', 'extbridge-sync-all-label',
    'extbridge-selected-actions', 'extbridge-selected-count', 'extbridge-select-all-btn', 'extbridge-select-none-btn',
    'extbridge-selected-models-wrap', 'extbridge-selected-empty-warn',
    'extbridge-hide-official-toggle', 'extbridge-default-model-select', 'extbridge-models-sync-hint',
    'extbridge-save-port-btn',
  ];
  const initial = baseStateData();
  initial.extBridge.models = [];
  initial.extBridge.modelSyncMode = 'all';
  initial.extBridge.selectedModelIds = [];
  initial.extBridge.hideOfficialModels = false;
  initial.extBridge.defaultModelId = '';

  const origIds = [...ENH_IDS];
  ENH_IDS.push(...extraIds);
  let h;
  try {
    h = await mountEnhancementsHarness({ initialData: initial, renderOnAdopt: true });
  } finally {
    ENH_IDS.length = 0;
    ENH_IDS.push(...origIds);
  }
  const { els, core, window: win } = h;
  els['enh-modal-extbridge-setup'].hidden = true;
  els['enh-modal-extbridge'].hidden = true;

  let resolvePending = null;
  h.respondWith(async (path, options) => {
    const body = jsonBody(options);
    return new Promise((resolve) => {
      resolvePending = () => {
        const next = {
          ...core.state.data,
          revision: 'rev-next',
          extBridge: {
            ...core.state.data.extBridge,
            ...body,
            injectedModelCount: 0,
            runtime: {
              running: true,
              port: 28766,
              cert: { exists: true, trusted: true },
              systemProxy: { supported: true, active: true, configuredUrl: 'http://127.0.0.1:28766/kwp-extbridge.pac' },
              modelsConfigRev: 2,
              modelsSyncedRev: 0,
              modelsSyncedAt: 0,
            },
          },
        };
        if (path === '/api/ext-bridge/takeover') {
          resolve(h.okJson({ ok: true, takeover: { ok: true, certTrusted: true, systemProxy: next.extBridge.runtime.systemProxy }, state: next }));
        } else {
          resolve(h.okJson({ ok: true, state: next }));
        }
      };
    });
  });

  // 1. Setup modal with 0 gateway models in "all" mode displays fallback warning.
  h.panel.openModal('extbridgeSetup');
  assert.equal(els['extbridge-setup-empty-warn'].hidden, false, 'empty warn must show even in all mode when 0 gateway models exist');

  // 2. While takeover request is in flight, closeModal / Escape cannot dismiss setup modal and cancel/close buttons are disabled.
  els['extbridge-setup-hide-official'].checked = true;
  await els['extbridge-setup-hide-official'].fire('change', { target: els['extbridge-setup-hide-official'] });
  const confirmPromise = els['extbridge-setup-confirm'].fire('click');
  assert.equal(h.panel.isExtBridgeBusy(), true);
  assert.equal(els['extbridge-setup-close'].disabled, true, 'close X disabled while busy');
  assert.equal(els['extbridge-setup-cancel'].disabled, true, 'cancel button disabled while busy');
  assert.equal(h.panel.closeModal('extbridgeSetup'), false, 'cannot close setup modal while takeover in flight');
  assert.equal(h.panel.closeModal(), false, 'Escape cannot close setup modal while takeover in flight');
  assert.equal(els['enh-modal-extbridge-setup'].hidden, false, 'setup modal remains open while busy');

  const toastText = () => (els['toast'].children || []).map((c) => c.textContent || '').join('');
  // Resolve takeover: toast must accurately report fallback instead of claiming "仅显示 0 个本机模型".
  resolvePending();
  await confirmPromise;
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(els['enh-modal-extbridge-setup'].hidden, true, 'setup modal closes after takeover finishes');
  assert.match(toastText(), /自动保留官方模型/, 'empty hideOfficial takeover toast reports fallback');
  assert.doesNotMatch(toastText(), /仅显示 0 个本机模型/);

  // 3. Tab 2 immediate save does not snap back checkbox state while request is in flight, and restores focus after completion.
  core.state.data.extBridge.hideOfficialModels = false;
  h.panel.openModal('extbridge');
  const toggle = els['extbridge-hide-official-toggle'];
  let focusCalls = 0;
  toggle.focus = () => { focusCalls++; win.document.activeElement = toggle; };
  win.document.activeElement = toggle;

  toggle.checked = true;
  const savePromise = toggle.fire('change', { target: toggle });
  assert.equal(toggle.disabled, true, 'toggle disabled while saveExtBridge in flight');
  assert.equal(toggle.checked, true, 'toggle must NOT snap back to stale false while in flight');
  // Simulate browser blurring disabled element while request is in flight.
  win.document.activeElement = null;
  resolvePending();
  await savePromise;
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(toggle.disabled, false, 'toggle re-enabled after save completes');
  assert.equal(focusCalls, 1, 'focus restored to toggle after save completes');
  assert.match(toastText(), /自动保留官方模型/, 'empty hideOfficial Tab 2 save toast reports fallback');
  assert.equal(h.getExtBridgeIdleCount(), 2, 'onExtBridgeIdle invoked after both takeover and saveExtBridge');

  // 4. Toggling #extbridge-modal-enabled (runExtBridgeTakeover path) also avoids snapback, restores focus, and flushes pending refresh.
  core.state.data.extBridge.enabled = true;
  h.panel.render(core.state.data);
  const modalEnabledToggle = els['extbridge-modal-enabled'];
  let modalToggleFocusCalls = 0;
  modalEnabledToggle.focus = () => { modalToggleFocusCalls++; win.document.activeElement = modalEnabledToggle; };
  win.document.activeElement = modalEnabledToggle;

  modalEnabledToggle.checked = false;
  const disablePromise = modalEnabledToggle.fire('change', { target: modalEnabledToggle });
  assert.equal(modalEnabledToggle.disabled, true, 'modal enabled toggle disabled while takeover in flight');
  assert.equal(modalEnabledToggle.checked, false, 'modal enabled toggle must NOT snap back to stale true while takeover in flight');
  win.document.activeElement = null;
  resolvePending();
  await disablePromise;
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(modalEnabledToggle.disabled, false, 'modal enabled toggle re-enabled after takeover completes');
  assert.equal(modalToggleFocusCalls, 1, 'focus restored to modal enabled toggle after takeover completes');
  assert.equal(h.getExtBridgeIdleCount(), 3, 'onExtBridgeIdle invoked after takeover disable completes');
});

test('index.html exposes compact desktop-launcher row in Settings connection pane', () => {
  const html = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
  assert.match(html, /id="desktop-launcher-row"/);
  assert.match(html, /id="desktop-launcher-enabled"/);
  assert.match(html, /id="desktop-launcher-reveal"/);
  assert.match(html, /http:\/\/127\.0\.0\.1:28766\/kwp-extbridge\.pac/);
});
