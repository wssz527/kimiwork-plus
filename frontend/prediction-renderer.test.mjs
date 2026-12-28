import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const source = readFileSync(new URL('../assets/injection/prompt-prediction.v1.js', import.meta.url), 'utf8');
const key = 'agent:main:main:conversation:one';
const context = {
  agentId: 'main', sessionKey: 'agent:main:main', conversationKey: key,
  status: 'active', kernelSessionId: 'session-1', model: 'byok-local/camping',
};
const features = ['conversations.getContextStatus', 'conversations.message.complete', 'conversations.send'];
const tick = () => new Promise(resolve => setImmediate(resolve));

function composer(conversationKey = key) {
  const editor = {
    isConnected: true, textContent: '', visible: true,
    contains(node) { return this === node; },
    getClientRects() { return this.visible ? [{}] : []; },
    querySelector() { return null; },
  };
  const props = {
    conversationKey, sessionReady: true, busy: false, streaming: false, disabled: false,
    interactionEnabled: true, placeholder: '输入消息', promptSuggestion: undefined,
  };
  const el = { querySelectorAll: () => [editor], querySelector: () => editor };
  const view = { type: { __name: 'ConversationView' }, props: { conversationKey } };
  const i = {
    type: { __name: 'Composer' }, props, parent: view,
    exposed: { hasDraftContent: () => false },
    proxy: { $el: el }, vnode: { props: { placeholder: props.placeholder } },
  };
  view.subTree = { children: [{ component: i }] };
  return { editor, i, props, view, root: { _vnode: { component: view } } };
}

function harness(t, overrides = {}) {
  const main = composer(), roots = [main.root], actions = [], events = new Set(), observers = new Set();
  const listeners = new Map(), calls = [];
  const data = { capabilities: { features: [...features], flags: {} }, context: { ...context }, status: { state: 'ready' } };
  const api = {
    onEvent(cb) { events.add(cb); return () => events.delete(cb); },
    getStatus: async () => data.status,
    async rpc(method, params) {
      calls.push([method, params]);
      if (method === 'capabilities.get') return data.capabilities;
      if (method === 'conversations.getContextStatus') return data.context;
      throw Error('unexpected RPC');
    },
    ...overrides,
  };
  const document = {
    body: {}, visibilityState: 'visible',
    querySelectorAll(selector) { return selector === '[data-v-app]' ? roots : []; },
    addEventListener(type, handler, options) {
      listeners.set(type, handler);
      options.signal.addEventListener('abort', () => listeners.delete(type));
    },
  };
  class MutationObserver {
    constructor(fn) { this.fn = fn; }
    observe() { observers.add(this); }
    disconnect() { observers.delete(this); }
  }
  const world = vm.createContext({
    document, kimiAgentAPI: api, AbortController, MutationObserver, queueMicrotask, setTimeout, clearTimeout,
    location: { pathname: '/out/renderer/kimi-agent.html' },
    __kwgPredictionAction: raw => actions.push(JSON.parse(raw)),
  });
  const install = generation => {
    world.__kwgPredictionGeneration = generation;
    vm.runInContext(source, world);
    return world.__kwgPrediction;
  };
  const engine = install(3);
  t.after(() => world.__kwgPrediction?.retirePrevious());
  function emit(event) { for (const cb of events) cb(event); }
  function complete(turnId = 'turn-1', fields = {}) {
    // 3.2.35 forwards conversations.message.complete as msg.complete on kimiAgentAPI.onEvent.
    emit({ t: 'msg.complete', e: {
      conversationKey: key, turnId, origin: 'client',
      message: { role: 'assistant', status: 'complete', turnId }, ...fields,
    } });
  }
  return {
    ...main, api, document, engine, world, roots, actions, data, calls, events, listeners, observers,
    emit, complete, install,
    mutate() { for (const observer of observers) observer.fn([]); },
    input(type, fields) { listeners.get(type)?.({ target: main.editor, ...fields }); },
    async request(turn) {
      complete(turn);
      await tick();
      assert.equal(actions.at(-1)?.action, 'predict');
      return actions.at(-1).id;
    },
  };
}

test('saved opt-in recovers when the Work preload arrives after mount or its first subscription fails', async t => {
  for (const failure of ['missing', 'throw', 'replaced']) {
    const h = harness(t);
    const subscribe = h.api.onEvent;
    if (failure === 'missing') delete h.world.kimiAgentAPI;
    if (failure === 'throw') h.api.onEvent = () => { throw Error('preload starting'); };
    const engine = h.install(4);
    await tick();
    h.api.onEvent = subscribe;
    h.world.kimiAgentAPI = failure === 'replaced' ? { ...h.api } : h.api;
    engine.status();
    await tick();
    assert.equal(engine.status().state, 'active', failure);
    assert.equal(h.events.size, 1);
    assert.equal(h.listeners.size, 7);
    assert.deepEqual(h.actions, []);
    const id = await h.request('first');
    assert.equal(await engine.deliver(id, '继续'), true);
    h.complete('first');
    await tick();
    assert.equal(h.actions.length, 1);
    engine.retirePrevious();
    engine.status();
    assert.equal(h.events.size, 0);
    assert.equal(h.listeners.size, 0);
  }
});

test('lost host binding signals remount and an old preload cannot revive retired requests', async t => {
  const h = harness(t);
  await tick();
  const oldCallback = [...h.events][0];
  const id = await h.request('before');
  h.world.kimiAgentAPI = { ...h.api };
  h.engine.status();
  oldCallback({ t: 'prompt-prediction' });
  await tick();
  assert.equal(h.engine.status().state, 'active');
  assert.equal(await h.engine.deliver(id, '旧建议'), false);
  assert.deepEqual(h.actions.map(a => a.action), ['predict', 'cancel']);
  delete h.world.__kwgPredictionAction;
  assert.equal(h.engine.status(), null);
  assert.equal(h.events.size, 0);
  h.engine.retirePrevious();
  assert.equal(h.engine.status(), null);
});

test('failed listener setup allows the host to remount the saved opt-in', async t => {
  const h = harness(t);
  const add = h.document.addEventListener;
  h.document.addEventListener = () => { throw Error('page initializing'); };
  assert.equal(h.install(4).status(), null);
  assert.equal(h.events.size, 0);
  h.document.addEventListener = add;
  const next = h.install(5);
  await tick();
  assert.equal(next.status().state, 'active');
  assert.equal(h.events.size, 1);
});

test('host sync retries a startup probe without a new status event or completion', async t => {
  const h = harness(t, { getStatus: async () => { throw Error('starting'); } });
  await tick();
  h.api.getStatus = async () => ({ state: 'ready' });
  h.engine.status();
  h.engine.status();
  await tick();
  assert.equal(h.engine.status().state, 'active');
  assert.deepEqual(h.calls.map(([method]) => method), ['capabilities.get']);
  assert.deepEqual(h.actions, []);
});

test('startup subscription before the Work completion handler waits for the Composer update', async t => {
  const h = harness(t);
  await tick();
  h.props.busy = h.props.streaming = true;
  h.complete('first');
  queueMicrotask(() => { h.props.busy = h.props.streaming = false; });
  await tick();
  assert.deepEqual(h.actions.map(a => a.action), ['predict']);
  await h.engine.deliver(h.actions[0].id, '');
  h.props.busy = true;
  h.complete('second');
  queueMicrotask(() => { h.input('input'); h.props.busy = false; });
  await tick();
  assert.deepEqual(h.actions.map(a => a.action), ['predict']);
  h.props.sendBlocked = true;
  h.complete('third');
  queueMicrotask(() => { h.props.sendBlocked = false; });
  await tick();
  assert.deepEqual(h.actions.map(a => a.action), ['predict', 'predict']);
});

test('only a new main completion requests a prediction, with the active session and model', async t => {
  const h = harness(t);
  await tick();
  assert.deepEqual({ ...h.engine.status() }, { generation: 3, state: 'active' });
  assert.deepEqual(h.actions, []);
  h.emit({ t: 'msg.snapshot', e: { conversationKey: key, turnId: 'turn-1' } });
  h.complete('other', { conversationKey: 'background' });
  h.complete('automation', { origin: 'automation' });
  h.complete('user', { message: { role: 'user' } });
  h.complete('spontaneous', { message: { role: 'assistant', spontaneous: true } });
  h.complete('side', { isSideChat: true });
  h.complete('');
  await tick();
  assert.deepEqual(h.actions, []);
  h.props.busy = true;
  h.complete();
  h.props.busy = false; // Vue finishes applying its completion update before the next tick.
  await tick();
  const id = h.actions[0].id;
  assert.equal(typeof id, 'string');
  assert.deepEqual(h.actions, [{ generation: 3, action: 'predict', id, key, sessionID: 'session-1', model: context.model }]);
  h.complete();
  await tick();
  assert.equal(h.actions.length, 1);
  const text = '  与上一轮完全相同\n第二行  ';
  await h.engine.deliver('wrong', '无效');
  assert.equal(h.props.promptSuggestion, undefined);
  await h.engine.deliver(id, text);
  assert.equal(h.props.promptSuggestion, text);
  assert.equal(h.props.placeholder, text);
  assert.equal(h.editor.textContent, '');
  assert.equal(h.calls.filter(([method]) => method === 'conversations.getContextStatus').length, 2);
  for (const [method, params] of h.calls) {
    if (method === 'capabilities.get') assert.equal(params, undefined);
    else {
      assert.equal(method, 'conversations.getContextStatus');
      assert.deepEqual({ ...params }, { conversationKey: key });
    }
  }
  h.input('keydown', { key: 'Tab' });
  h.input('keydown', { key: 'Enter' });
  assert.equal(h.props.promptSuggestion, text);
  h.editor.textContent = text;
  h.mutate();
  assert.equal(h.props.placeholder, '输入消息');
  assert.equal(h.props.promptSuggestion, undefined);
  assert.equal(h.editor.textContent, text);
});

test('drafts including attachments, inactive views, and ambiguous editors never dispatch', async t => {
  for (const setup of [
    h => { h.editor.textContent = '手写'; }, h => { h.i.exposed.hasDraftContent = () => true; },
    h => { h.editor.querySelector = () => ({}); }, h => { h.props.busy = true; },
    h => { h.props.queuedCount = 1; }, h => { h.props.streaming = true; },
    h => { h.document.visibilityState = 'hidden'; }, h => { h.editor.visible = false; },
    h => { h.view.type.__name = 'SideChatPanel'; }, h => { h.view.props.replayOnly = true; },
    h => { h.roots.push(composer('other').root); }, h => { h.props.interactionEnabled = false; },
  ]) {
    const h = harness(t);
    setup(h);
    h.complete();
    await tick();
    assert.deepEqual(h.actions, [], String(setup));
  }
});

test('an inactive, incomplete or unrelated context cannot start or receive a prediction', async t => {
  for (const invalid of [
    { agentId: 'child' }, { sessionKey: 'agent:main:other' }, { conversationKey: 'other' },
    { status: 'not_started' }, { isSideChat: true }, { kernelSessionId: '' }, { model: '' },
  ]) {
    const h = harness(t);
    Object.assign(h.data.context, invalid);
    h.complete();
    await tick();
    assert.deepEqual(h.actions, [], JSON.stringify(invalid));
    assert.equal(h.engine.status().state, 'unknown');
  }
  for (const change of [{ kernelSessionId: 'other' }, { model: 'other' }, { status: 'idle' }]) {
    const h = harness(t);
    const id = await h.request();
    Object.assign(h.data.context, change);
    await h.engine.deliver(id, '已过期');
    assert.equal(h.props.promptSuggestion, undefined);
  }
});

test('edits, visibility, a new turn, a new composer, and busy state cancel exactly once', async t => {
  for (const stop of [
    h => h.input('beforeinput'), h => h.input('paste'), h => h.input('compositionstart'),
    h => { h.document.visibilityState = 'hidden'; h.input('visibilitychange'); },
    h => h.emit({ t: 'msg.delta', e: { conversationKey: key, turnId: 'turn-2' } }),
    h => h.emit({ t: 'user-profile', profile: {} }),
    h => { h.roots[0] = composer().root; }, h => { h.props.conversationKey = 'other'; },
    h => { h.props.busy = true; }, h => { h.props.streaming = true; },
  ]) {
    const h = harness(t);
    const id = await h.request();
    stop(h);
    h.mutate();
    h.input('input');
    await h.engine.deliver(id, '旧建议');
    assert.deepEqual(h.actions.slice(1), [{ generation: 3, action: 'cancel', id }], String(stop));
    assert.equal(h.props.promptSuggestion, undefined);
  }
});

test('busy changes without a DOM mutation cancel and release the Vue watcher', async t => {
  const h = harness(t);
  let watcher;
  h.i.proxy.$watch = (read, notify) => {
    const before = read();
    watcher = () => { if (read() !== before) notify(); };
    return () => { watcher = undefined; };
  };
  const id = await h.request();
  h.props.busy = true;
  watcher?.();
  assert.deepEqual(h.actions.at(-1), { generation: 3, action: 'cancel', id });
  assert.equal(watcher, undefined);
});

test('the page does not wake an idle service and checks support after account changes', async t => {
  const h = harness(t, { getStatus: async () => ({ state: 'idle' }) });
  h.complete();
  await tick();
  assert.equal(h.engine.status().state, 'unknown');
  assert.deepEqual(h.calls, []);
  h.api.getStatus = async () => ({ state: 'ready' });
  h.emit({ t: 'status', status: { state: 'ready' } });
  await tick();
  assert.equal(h.engine.status().state, 'active');
  assert.deepEqual(h.actions, []);
  h.data.capabilities.flags.promptPredictionEnabled = false;
  h.emit({ t: 'user-profile' });
  await tick();
  assert.equal(h.engine.status().state, 'official');
  assert.deepEqual(h.actions, [{ generation: 3, action: 'official' }]);
});

test('a cleared draft still cancels in-flight eligibility checks and delayed delivery', async t => {
  const h = harness(t);
  const delayed = Promise.withResolvers();
  h.data.context = delayed.promise;
  h.complete();
  await tick();
  h.input('input');
  delayed.resolve(context);
  await tick();
  assert.deepEqual(h.actions, []);
  const id = await h.request('turn-2');
  const again = Promise.withResolvers();
  h.data.context = again.promise;
  const delivery = h.engine.deliver(id, '不再显示');
  await tick();
  h.input('compositionstart');
  again.resolve(context);
  await delivery;
  assert.equal(h.props.promptSuggestion, undefined);
});

test('official settings count even if disabled, incomplete evidence pauses until the next fresh event', async t => {
  const exposed = harness(t, { promptPredictionEnabled: false });
  const feature = harness(t), flag = harness(t), parent = harness(t);
  feature.data.capabilities.features.push('conversations.predictNextPrompt');
  flag.data.capabilities.flags.promptPrediction = false;
  parent.i.vnode.props['prompt-suggestion'] = '';
  for (const h of [exposed, feature, flag, parent]) {
    h.complete();
    await tick();
    assert.equal(h.engine.status().state, 'official');
    assert.deepEqual(h.actions, [{ generation: 3, action: 'official' }]);
    assert.equal(h.events.size, 0);
  }
  for (const capabilities of [undefined, {}, { features: [] }, { features: [null] }]) {
    const h = harness(t);
    h.data.capabilities = capabilities;
    h.complete();
    await tick();
    assert.equal(h.engine.status().state, 'unknown');
    assert.deepEqual(h.actions, []);
    h.data.capabilities = { features };
    await h.request('next');
  }
  const h = harness(t, { rpc: async () => { throw Error('offline'); } });
  h.complete();
  await tick();
  assert.equal(h.engine.status().state, 'unknown');
  assert.deepEqual(h.actions, []);
});

test('official takeover cancels generation and preserves identical parent-owned text on removal', async t => {
  const h = harness(t);
  const id = await h.request();
  h.emit({ t: 'ws.notification', method: 'conversations.promptPrediction.started' });
  await h.engine.deliver(id, '过期');
  assert.deepEqual(h.actions.slice(1), [{ generation: 3, action: 'cancel', id }, { generation: 3, action: 'official' }]);
  assert.equal(h.props.promptSuggestion, undefined);
  for (const field of ['promptSuggestion', 'prompt-suggestion']) {
    const page = harness(t);
    await page.engine.deliver(await page.request(), '同文');
    page.i.vnode.props[field] = '同文';
    page.i.vnode.props.placeholder = '同文';
    page.mutate();
    assert.equal(page.engine.status().state, 'official');
    page.engine.retirePrevious();
    assert.equal(page.props.promptSuggestion, '同文');
    assert.equal(page.props.placeholder, '同文');
  }
});

test('a newly exposed capability or unknown status during delivery suppresses the result', async t => {
  for (const [capabilities, state] of [[{ features, promptPrediction: false }, 'official'], [null, 'unknown']]) {
    const h = harness(t);
    const id = await h.request();
    h.data.capabilities = capabilities;
    await h.engine.deliver(id, '过期');
    assert.equal(h.props.promptSuggestion, undefined);
    assert.equal(h.engine.status().state, state);
  }
});

test('empty replies, duplicates and retired handlers cannot revive a prediction', async t => {
  const h = harness(t);
  const id = await h.request();
  await h.engine.deliver(id, '');
  await h.engine.deliver(id, '不得补发');
  h.complete();
  await tick();
  assert.equal(h.props.promptSuggestion, undefined);
  assert.equal(h.actions.length, 1);
  const pending = await h.request('turn-2');
  const next = h.install(4);
  await h.engine.deliver(pending, '过期');
  assert.equal(h.props.promptSuggestion, undefined);
  assert.deepEqual(h.actions.at(-1), { generation: 3, action: 'cancel', id: pending });
  assert.equal(h.events.size, 1);
  await next.deliver(await h.request('turn-3'), '临时');
  next.retirePrevious();
  assert.equal(h.props.placeholder, '输入消息');
  assert.equal(h.props.promptSuggestion, undefined);
  assert.equal(h.events.size, 0);
  assert.equal(h.listeners.size, 0);
  assert.equal(h.observers.size, 0);
});
