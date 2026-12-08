import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { setImmediate as settle } from 'node:timers/promises';
import { API, fetchStateSnapshot, state } from './app-core.js';
import { ONBOARD_QUICK_CHIPS, probeAndMergeCatalog } from './connection-form.js';
import { computeOverviewIssue, resolveIntegrationViewModel } from './integration-vm.js';
import { filterCatalogRows, reconcileKeyedChildren } from './model-picker.js';
import { ACTIVE_FALLBACK_MS, HIDDEN_GRACE_MS, IDLE_FALLBACK_MS, createSSEParser, createStateSync } from './state-sync.js';
import { closeConfirm, getActiveConfirm, isComposingEnter, openConfirm, resetSectionSignatures, sectionChanged } from './ui-primitives.js';

const KEY = 'panel-test-token';
const ETAG = '"state-1"';

function productionDeclarations(file, names) {
  const source = readFileSync(new URL(file, import.meta.url), 'utf8');
  return names.map(name => {
    const declaration = new RegExp(`^(?:(?:async )?function ${name}\\(|const ${name} = )`, 'm').exec(source);
    assert.ok(declaration, `Missing ${file} declaration ${name}`);
    const start = declaration.index;
    const end = declaration[0].startsWith('const ') ? source.indexOf(';\n', start) + 1 : source.indexOf('\n}', start) + 2;
    return source.slice(start, end);
  }).join('\n');
}

function sseResponse(signal) {
  let stream;
  const body = new ReadableStream({
    start(controller) {
      stream = controller;
      signal?.addEventListener('abort', () => controller.error(new DOMException('Aborted', 'AbortError')), { once: true });
    },
  });
  return { response: new Response(body, { headers: { 'Content-Type': 'text/event-stream' } }), stream };
}

function createSyncHarness(t, { rejectedConnections = 0, fallback = false } = {}) {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 0 });
  const doc = { hidden: false };
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    assert.equal(url, API.state);
    assert.equal(options.headers.Authorization, `Bearer ${KEY}`);
    stateReads.push(options);
    if (options.headers['If-None-Match'] === knownEtag) {
      return { status: 304, headers: new Headers({ ETag: knownEtag }), json: () => assert.fail('304 has no JSON body') };
    }
    return { status: 200, ok: true, headers: new Headers({ ETag: knownEtag, 'Content-Type': 'application/json' }), json: async () => {
      jsonReads++;
      return { schemaVersion: 1 };
    } };
  });
  const oldDocument = globalThis.document;
  globalThis.document = doc;
  const oldKey = state.key;
  state.key = KEY;
  const appState = { key: KEY, etag: ETAG, data: { schemaVersion: 1 }, stateReadEpoch: 0, stateReadSeq: 0, started: true, initialUpdateCheckDone: true };
  let knownEtag = ETAG;
  let jsonReads = 0;
  let renders = 0;
  let editing = false;
  const eventReads = [];
  const stateReads = [];
  const frames = [];
  const streams = [];
  const loadState = new Function('state', 'fetchStateSnapshot', 'renderAll', 'stateSync', `
    const dom = {};
    const isBusySyncNeeded = () => false;
    const adoptState = next => { state.data = next; };
    const setHidden = () => {}, setText = () => {}, fmtTime = () => '', reconcileGlobalBanners = () => {};
    const flushPendingUpdatesPanelReveal = () => {};
    const handleApiFailure = error => { throw error; };
    ${productionDeclarations('./app.js', ['loadState'])}
    return loadState;
  `)(appState, fetchStateSnapshot, () => { renders++; }, { setBusyMode() {} });
  const sync = createStateSync({
    getKey: () => KEY,
    getEtag: () => appState.etag,
    isEditingBusy: () => editing,
    loadState,
    onEvent: frame => frames.push(frame),
    fetchImpl: () => async (url, options) => {
      eventReads.push({ url, ...options });
      if (eventReads.length <= rejectedConnections) throw new TypeError('Offline');
      if (fallback) return new Response(null, { status: 503 });
      const { response, stream } = sseResponse(options.signal);
      streams.push(stream);
      return response;
    },
  });
  t.after(() => {
    sync.stop();
    state.key = oldKey;
    if (oldDocument === undefined) delete globalThis.document;
    else globalThis.document = oldDocument;
  });
  return {
    sync, eventReads, stateReads, frames, streams,
    setEditing(value) { editing = value; },
    setEtag(value) { knownEtag = value; },
    setHidden(value) { doc.hidden = value; sync.onVisibilityChange(); },
    counts() { return { eventConnections: eventReads.length, stateRequests: stateReads.length, jsonReads, renders }; },
    async tick(ms) { t.mock.timers.tick(ms); await settle(); },
  };
}

const encoder = new TextEncoder();
const frame = (type, id, data) => `id: ${id}\nevent: ${type}\ndata: ${JSON.stringify(data)}\n\n`;

function send(stream, text) {
  stream.enqueue(encoder.encode(text));
}

test('SSE parser ignores pings, accepts split fields and decodes multiline JSON frames', () => {
  const received = [];
  const parser = createSSEParser(event => received.push(event));
  for (const part of [': p', 'ing\r\n\r\n', 'id: 21\nevent: hel', 'lo\ndata: {"revision":1}\n\n',
    'id: 22\r\nevent: state\r\ndata: {"name":\r\n', 'data: "模型"}\r\n\r\n']) parser.feed(part);
  assert.deepEqual(received.map(({ event, id, data }) => ({ event, id, data })), [
    { event: 'hello', id: '21', data: { revision: 1 } }, { event: 'state', id: '22', data: { name: '模型' } },
  ]);
});

test('SSE authenticates by header, decodes split UTF-8 and resumes with Last-Event-ID', async t => {
  const h = createSyncHarness(t);
  h.sync.start();
  await settle();
  assert.equal(h.eventReads[0].url, '/api/events');
  assert.deepEqual(h.eventReads[0].headers, { Authorization: `Bearer ${KEY}`, Accept: 'text/event-stream' });
  send(h.streams[0], frame('hello', 41, { etag: ETAG }) + ': ping\n\n');
  h.setEtag('"state-2"');
  const text = frame('state', 42, { etag: '"state-2"', label: '模型' });
  const cut = encoder.encode(text.slice(0, text.indexOf('模'))).length + 1;
  const bytes = encoder.encode(text);
  h.streams[0].enqueue(bytes.slice(0, cut));
  await settle();
  assert.equal(h.stateReads.length, 0, 'incomplete frames must not refresh');
  h.streams[0].enqueue(bytes.slice(cut));
  await settle();
  assert.equal(h.frames.at(-1).data.label, '模型');
  assert.equal(h.stateReads[0].headers['If-None-Match'], ETAG);
  assert.deepEqual(h.counts(), { eventConnections: 1, stateRequests: 1, jsonReads: 1, renders: 1 });
  h.streams[0].close();
  await settle();
  await h.tick(1000);
  assert.equal(h.eventReads[1].url, '/api/events');
  assert.deepEqual(h.eventReads[1].headers, { Authorization: `Bearer ${KEY}`, Accept: 'text/event-stream', 'Last-Event-ID': '42' });
});

for (const scenario of [{ fallback: true }, { rejectedConnections: 3 }]) {
  const name = scenario.fallback ? 'HTTP 503' : 'network failure';
  test(`${name} falls back to adaptive conditional polling and pauses in the background`, async t => {
    const h = createSyncHarness(t, scenario);
    h.sync.start();
    await settle();
    if (scenario.rejectedConnections) {
      await h.tick(1000);
      await h.tick(2000);
      assert.equal(h.eventReads.length, 3);
    }
    assert.equal(h.sync.getMode(), 'fallback');
    await h.tick(IDLE_FALLBACK_MS - 1);
    assert.equal(h.stateReads.length, 0);
    await h.tick(1);
    assert.equal(h.stateReads.length, 1);
    h.sync.setBusyMode(true);
    await h.tick(ACTIVE_FALLBACK_MS);
    assert.equal(h.stateReads.length, 2);
    h.setHidden(true);
    await h.tick(HIDDEN_GRACE_MS);
    assert.equal(h.sync.getMode(), 'paused');
    const before = h.counts();
    await h.tick(30_000);
    assert.deepEqual(h.counts(), before);
    h.setHidden(false);
    await settle();
    assert.equal(h.stateReads.length, before.stateRequests + 1);
    assert.ok(h.stateReads.every(({ headers }) => headers['If-None-Match'] === ETAG));
    assert.equal(h.counts().renders, 0);
  });
}

test('editing coalesces push refreshes, and hiding aborts the SSE stream until the immediate foreground refresh', async t => {
  const h = createSyncHarness(t);
  h.sync.start();
  await settle();
  h.setEditing(true);
  h.setEtag('"state-2"');
  send(h.streams[0], frame('state', 11, { etag: '"state-2"' }) + frame('state', 12, { etag: '"state-2"' }));
  await settle();
  assert.equal(h.sync.hasPendingRefresh(), true);
  assert.equal(h.sync.flushPendingRefresh(), false);
  assert.equal(h.stateReads.length, 0);
  h.setEditing(false);
  assert.equal(h.sync.flushPendingRefresh(), true);
  await settle();
  assert.equal(h.stateReads.length, 1);
  assert.equal(h.sync.flushPendingRefresh(), false);
  h.setHidden(true);
  await h.tick(HIDDEN_GRACE_MS);
  assert.equal(h.eventReads[0].signal.aborted, true);
  const before = h.counts();
  await h.tick(60_000);
  assert.deepEqual(h.counts(), before);
  h.setHidden(false);
  await settle();
  assert.deepEqual(h.counts(), { ...before, eventConnections: 2, stateRequests: 2 });
});

test('60 seconds idle replaces 30 legacy full state responses with SSE silence or conditional 304s', async t => {
  const h = createSyncHarness(t);
  const legacy = { stateRequests: 0, jsonReads: 0, renders: 0 };
  let legacyTimer;
  function pollLegacy() {
    legacy.stateRequests++;
    legacy.jsonReads++;
    legacy.renders++;
    legacyTimer = setTimeout(pollLegacy, 2000);
  }
  legacyTimer = setTimeout(pollLegacy, 2000);
  h.sync.start();
  await settle();
  send(h.streams[0], frame('hello', 1, { etag: ETAG }));
  for (let seconds = 2; seconds <= 60; seconds += 2) {
    if (seconds === 26 || seconds === 50) send(h.streams[0], ': ping\n\n');
    await h.tick(2000);
  }
  clearTimeout(legacyTimer);
  assert.deepEqual(legacy, { stateRequests: 30, jsonReads: 30, renders: 30 });
  assert.deepEqual(h.counts(), { eventConnections: 1, stateRequests: 0, jsonReads: 0, renders: 0 });
  t.diagnostic(`legacy ${JSON.stringify(legacy)}; SSE ${JSON.stringify(h.counts())}`);
});

test('60 seconds idle on an unavailable SSE endpoint makes three conditional state requests and no renders', async t => {
  const h = createSyncHarness(t, { fallback: true });
  h.sync.start();
  await settle();
  for (let i = 0; i < 4; i++) await h.tick(IDLE_FALLBACK_MS);
  // At the 60s retry boundary the synchronizer reconnects instead of polling again.
  assert.deepEqual(h.counts(), { eventConnections: 2, stateRequests: 3, jsonReads: 0, renders: 0 });
  assert.ok(h.stateReads.every(({ headers }) => headers['If-None-Match'] === ETAG));
  t.diagnostic(`fallback ${JSON.stringify(h.counts())}`);
});

test('B1 cached provider presets are replaced only after force and refreshed after both hotpatch operations', async () => {
  const state = { key: KEY, providers: { presets: [{ id: 'old' }] } };
  const requests = [];
  let renderCount = 0;
  const loadProviders = new Function('state', 'request', 'renderOnboard', `
    const API = { providers: '/api/providers' };
    const renderConnectionEditor = () => {}, fillOnboardPresets = () => {};
    ${productionDeclarations('./app.js', ['loadProviders'])}
    return loadProviders;
  `)(state, async path => { requests.push(path); return { presets: [{ id: 'new' }] }; }, () => renderCount++);
  await loadProviders();
  assert.deepEqual(requests, []);
  assert.equal(state.providers.presets[0].id, 'old');
  await loadProviders({ force: true });
  assert.deepEqual(requests, ['/api/providers']);
  assert.equal(state.providers.presets[0].id, 'new');
  assert.equal(renderCount, 1);
  const actions = [];
  const hotpatchAction = new Function('state', 'run', `
    const API = { hotpatchApply: '/apply', hotpatchRollback: '/rollback' };
    const request = async path => { run(path); return { hotpatch: { state: 'active' }, reloadUI: false }; };
    const showToast = () => {}, hotpatchErrorText = () => '';
    const loadProviders = options => run(options);
    const loadState = options => run(options);
    ${productionDeclarations('./app-overview.js', ['hotpatchAction'])}
    return hotpatchAction;
  `)({}, value => actions.push(value));
  await hotpatchAction('apply');
  await hotpatchAction('rollback');
  assert.deepEqual(actions, [
    '/apply', { force: true }, { silent: true, force: true },
    '/rollback', { force: true }, { silent: true, force: true },
  ]);
});

function node() {
  return {
    dataset: {}, attributes: {}, children: [], value: '', hidden: false, focused: false,
    setAttribute(name, value) { this.attributes[name] = value; },
    focus() { this.focused = true; },
    addEventListener(type, listener) { this[type] = listener; },
    append(...children) { this.children.push(...children); },
    replaceChildren(...children) { this.children = children; },
  };
}

test('B2 untouched new editor stays clean and B7 switching to a custom provider clears the previous preset', async t => {
  const dom = { title: '', body: { dataset: {} }, documentElement: { dataset: {} },
    getElementById: () => null, querySelectorAll: () => [], addEventListener() {} };
  const previous = { document: globalThis.document, window: globalThis.window };
  globalThis.document = dom;
  globalThis.window = { location: { hash: '' }, addEventListener() {} };
  t.after(() => {
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete globalThis[key];
      else globalThis[key] = value;
    }
  });
  const { dom: panel } = await import('./app-core.js');
  const { openEditor, editorDirty, closeEditor } = await import('./app-models.js');
  const { applyOnboardPreset } = await import('./app-connections.js');
  const original = { editor: state.editor, deleteId: state.deleteId, onboard: { ...state.onboard }, picker: state.picker, providers: state.providers };
  t.after(() => Object.assign(state, original));
  openEditor(null);
  assert.equal(state.editor.draft.context, '131072');
  assert.equal(state.editor.draft.tools, true);
  assert.equal(editorDirty(), false);
  state.editor.draft.name = 'My model';
  assert.equal(editorDirty(), true);
  state.editor.draft.name = '';
  assert.equal(editorDirty(), false);
  closeEditor(false);
  assert.equal(state.editor, null);

  state.providers = { presets: [{ id: 'deepseek', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'] }] };
  const fields = ['onboardBase', 'onboardName', 'onboardId', 'onboardPreset', 'onboardKey'];
  for (const field of fields) panel[field] = node();
  t.after(() => { for (const field of fields) panel[field] = null; });
  applyOnboardPreset('deepseek');
  assert.deepEqual(fields.slice(0, 3).map(field => panel[field].value), ['https://api.deepseek.com/v1', 'DeepSeek', 'deepseek']);
  panel.onboardKey.value = 'typed API key';
  state.onboard.discovery = { models: [{ id: 'previous-model' }] };
  applyOnboardPreset('custom');
  assert.deepEqual(fields.slice(0, 3).map(field => panel[field].value), ['', '', '']);
  assert.equal(panel.onboardKey.value, 'typed API key');
  assert.equal(state.onboard.discovery, null);
  assert.equal(panel.onboardBase.focused, true);
});

test('B3 a stopped gateway sends the user to troubleshooting and focuses restart', () => {
  const data = { gateway: { state: 'stopped' }, integrationMode: 'gateway' };
  const issue = computeOverviewIssue(data);
  assert.equal(issue.tone, 'bad');
  assert.deepEqual(issue.action, { type: 'section', view: 'maintenance', section: 'service-troubleshoot', focusId: 'daemon-restart' });
  assert.deepEqual(resolveIntegrationViewModel(data).issue, issue);
  const calls = [];
  const run = new Function('setView', 'revealWorkspaceSection', `
    ${productionDeclarations('./app-overview.js', ['runOverviewIssueAction'])}
    return runOverviewIssueAction;
  `)(view => calls.push(view), (section, options) => calls.push([section, options]));
  run(issue.action);
  assert.deepEqual(calls, ['maintenance', ['service-troubleshoot', { focusId: 'daemon-restart' }]]);
});

test('B4 rejected API keys block catalogue discovery and preset fallback for both response and exception paths', async () => {
  const providers = { presets: [{ id: 'test', protocols: ['chat'], models: [{ id: 'recommended' }] }] };
  const calls = [];
  const options = { apiProbe: '/probe', apiDiscovery: '/discovery', body: {}, presetId: 'test', providers };
  const recoverable = await probeAndMergeCatalog({ ...options, requestFn: async () => { throw new TypeError('Offline'); } });
  assert.equal(recoverable.usedFallback, true);
  assert.equal(recoverable.models[0].upstreamModelId, 'recommended');
  for (const status of [401, 403]) {
    for (const throws of [false, true]) {
      calls.length = 0;
      const rejected = await probeAndMergeCatalog({ ...options, discoveryBody: {}, requestFn: async path => {
        calls.push(path);
        const error = { status, message: 'Rejected API Key' };
        if (throws) throw Object.assign(new Error(error.message), error);
        return { ok: false, ...error };
      } });
      assert.deepEqual(calls, ['/probe']);
      assert.equal(rejected.authBlocked, true);
      assert.equal(rejected.usedFallback, false);
      assert.deepEqual(rejected.models, []);
    }
  }
  const discAuth = await probeAndMergeCatalog({
    ...options,
    discoveryBody: { connectionId: 'test' },
    requestFn: async path => (path === '/probe'
      ? { ok: true, catalog: { models: [] } }
      : { discovery: { state: 'failed', reason: 'discovery_http_error', httpStatus: 401, models: [] } }),
  });
  assert.equal(discAuth.authBlocked, true);
  assert.equal(discAuth.usedFallback, false);
  assert.deepEqual(discAuth.models, []);
  const credBlocked = await probeAndMergeCatalog({
    ...options,
    discoveryBody: { connectionId: 'test' },
    requestFn: async () => { throw Object.assign(new Error('无法读取已保存的 API Key'), { code: 'credentials_unavailable', status: 500 }); },
  });
  assert.equal(credBlocked.authBlocked, true);
  assert.equal(credBlocked.usedFallback, false);
  assert.deepEqual(credBlocked.models, []);
});

test('B6 both modern and WebKit IME flags block Enter without blocking a normal Enter', () => {
  assert.equal(isComposingEnter({ key: 'Enter', isComposing: true }), true);
  assert.equal(isComposingEnter({ key: 'Enter', keyCode: 229 }), true);
  assert.equal(isComposingEnter({ key: 'Enter', isComposing: false, keyCode: 13 }), false);
});

test('confirmation has one active host, Escape cancels and restores the trigger, and confirmation is single flight', async t => {
  const old = globalThis.document;
  const events = new EventTarget();
  globalThis.document = { createElement: node, addEventListener: events.addEventListener.bind(events) };
  t.after(() => { closeConfirm(); if (old === undefined) delete globalThis.document; else globalThis.document = old; });
  const cancellations = [];
  const first = node();
  const second = node();
  const trigger = node();
  openConfirm({ host: first, key: 'first', timeoutMs: 0, onCancel: reason => cancellations.push(reason) });
  openConfirm({ host: second, key: 'second', trigger, timeoutMs: 0, onCancel: reason => cancellations.push(reason) });
  assert.equal(first.hidden, true);
  assert.equal(second.hidden, false);
  assert.equal(getActiveConfirm().key, 'second');
  assert.equal(closeConfirm('first'), false);
  const escape = Object.assign(new Event('keydown', { cancelable: true }), { key: 'Escape' });
  events.dispatchEvent(escape);
  assert.equal(escape.defaultPrevented, true);
  assert.deepEqual(cancellations, ['replaced', 'escape']);
  assert.equal(second.hidden, true);
  assert.equal(trigger.focused, true);
  assert.equal(getActiveConfirm(), null);
  let submitCount = 0;
  let release;
  openConfirm({ host: second, timeoutMs: 0, onConfirm: () => { submitCount++; return new Promise(resolve => { release = resolve; }); } });
  const button = second.children[1].children[0];
  const firstClick = button.click();
  await button.click();
  assert.equal(submitCount, 1);
  assert.equal(button.disabled, true);
  release();
  await firstClick;
  assert.equal(getActiveConfirm(), null);
});

test('unchanged section signatures and keyed picker rows leave the current DOM untouched', () => {
  const key = 'overhaul-test:picker';
  resetSectionSignatures('overhaul-test:');
  assert.equal(sectionChanged(key, 'one'), true);
  assert.equal(sectionChanged(key, 'one'), false);
  assert.equal(sectionChanged(key, 'two'), true);
  resetSectionSignatures('overhaul-test:');
  assert.equal(sectionChanged(key, 'two'), true);
  const existing = { remove: () => assert.fail('untouched row removed') };
  const host = { children: [existing], insertBefore: () => assert.fail('untouched row moved') };
  reconcileKeyedChildren(host, [existing]);
  const rows = [{ id: 'open-model', name: 'Featured' }, { id: 'other', description: 'Custom Model' }];
  assert.deepEqual(filterCatalogRows(rows, '  custom '), [rows[1]]);
});

test('all IDs of the twelve quick chips resolve to authoritative provider presets', () => {
  const { presets } = JSON.parse(readFileSync(new URL('../internal/core/providers.json', import.meta.url), 'utf8'));
  const ids = new Set(presets.map(({ id }) => id));
  assert.equal(ONBOARD_QUICK_CHIPS.length, 12);
  for (const chip of ONBOARD_QUICK_CHIPS) {
    assert.ok(chip.ids.length, `${chip.label} has no preset`);
    for (const id of chip.ids) assert.ok(ids.has(id), `${chip.label} points to missing preset ${id}`);
  }
});

test('app.js handleSSEEvent consumes backend state topics (hotpatch, usage) and reloadUI', () => {
  const calls = [];
  const state = { view: 'overview', hotpatchBusy: false };
  const timers = [];
  const windowStub = {
    location: { reload: () => calls.push('reload') },
    setTimeout: (fn) => { timers.push(fn); },
  };
  const handleSSEEvent = new Function('state', 'window', 'document', 'showToast', 'loadProviders', 'refreshOverviewToday', `
    ${productionDeclarations('./app.js', ['handleSSEEvent'])}
    return handleSSEEvent;
  `)(
    state,
    windowStub,
    { hidden: false },
    (msg, tone) => calls.push(['toast', msg, tone]),
    (opts) => calls.push(['providers', opts]),
    (opts) => calls.push(['today', opts]),
  );

  handleSSEEvent({ event: 'state', data: { topics: ['usage'] } });
  assert.deepEqual(calls.at(-1), ['today', { force: true }]);

  handleSSEEvent({ event: 'state', data: { topics: ['hotpatch'], reloadUI: false } });
  assert.deepEqual(calls.at(-1), ['providers', { force: true }]);

  state.hotpatchBusy = true;
  calls.length = 0;
  handleSSEEvent({ event: 'state', data: { topics: ['hotpatch'], reloadUI: true } });
  assert.deepEqual(calls, []);
  assert.equal(timers.length, 0);

  state.hotpatchBusy = false;
  handleSSEEvent({ event: 'state', data: { topics: ['hotpatch'], reloadUI: true } });
  assert.equal(timers.length, 1);
  timers[0]();
  assert.ok(calls.includes('reload'));
});
