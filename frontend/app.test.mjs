import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { createContext, SourceTextModule } from 'node:vm';
import * as core from './app-core.js';
import * as form from './connection-form.js';
import * as integration from './integration-vm.js';
import * as picker from './model-picker.js';
import * as primitives from './ui-primitives.js';

const appFiles = ['./app-core.js', './app-overview.js', './app-models.js', './app-connections.js', './app-work.js', './app-conversations.js', './app.js', './ui-primitives.js', './state-sync.js', './integration-vm.js', './connection-form.js', './model-picker.js'];
const primitivesSource = readFileSync(new URL('./ui-primitives.js', import.meta.url), 'utf8');
const formSource = readFileSync(new URL('./connection-form.js', import.meta.url), 'utf8');
const source = '\n' + appFiles.map(file => readFileSync(new URL(file, import.meta.url), 'utf8')).join('\n');
const growthSource = readFileSync(new URL('./growth.js', import.meta.url), 'utf8');
const htmlSource = readFileSync(new URL('./index.html', import.meta.url), 'utf8');

function extractFunction(text, name, indent = '') {
  const regexp = new RegExp(`^${indent}(?:(?:export )?(?:async )?function ${name}\\(|const ${name} = )`, 'm');
  const declaration = regexp.exec(text);
  assert.ok(declaration, 'missing source function: ' + name);
  const start = declaration.index;
  const nextLine = text.indexOf('\n', start);
  const header = text.slice(start, nextLine);
  if (header.endsWith(';') || header.endsWith(' }')) return header;
  if (declaration[0].trimStart().startsWith('const ')) {
    const end = text.indexOf(';\n', nextLine);
    assert.notEqual(end, -1, 'unterminated source constant: ' + name);
    return text.slice(start, end + 1);
  }
  const end = text.indexOf(`\n${indent}}`, start);
  assert.notEqual(end, -1, 'unterminated source function: ' + name);
  return text.slice(start, end + indent.length + 2);
}

function sourceFunction(name) {
  return extractFunction(source, name);
}

const DIRECT_REASON_SOURCE = sourceFunction('DIRECT_REASON');
const makeReasonText = () => core.reasonText;
const makeSyncState = () => integration.syncState;
const makeNativeConnectionText = () => integration.nativeConnectionText;
const makeDirectRestartRequired = () => integration.directRestartRequired;

// Extracted stateful handlers retain the fixture's local state and DOM.
// Production imports supply the shared pure helpers migrated to other modules.
const sharedImports = {
  ...primitives, ...core, ...form, ...picker, ...integration,
  buildPresetGroups: form.providerPresetGroups,
  syncGroupedPresets: form.syncGroupedPresetOptions,
  inferDefaultsFromProviders: form.inferModelDefaults,
  computeIssueVM: integration.computeOverviewIssue,
  vmRestartBannerState: integration.restartBannerState,
};
function compileFixture(...parametersAndBody) {
  const body = parametersAndBody.pop();
  const usesDOM = parametersAndBody.includes('document') || /\n\s*const document =/.test(body);
  const uses = (name, text = body) => new RegExp(`\\b${name}\\b`).test(text);
  const declares = name => parametersAndBody.includes(name) || new RegExp(`\\b(?:const|let|function) ${name}\\b`).test(body);
  const domHelpers = usesDOM ? ['el', 'syncSelectOptions', 'openConfirm', 'closeConfirm', 'ensureEscListener', 'getActiveConfirm']
    .filter(name => !declares(name) && (uses(name) || (uses('openConfirm') && ['closeConfirm', 'ensureEscListener'].includes(name))))
    .map(name => extractFunction(primitivesSource, name)).join('\n') : '';
  const extracted = ['MODEL_DIFF_FIELDS', 'MODEL_PATCH_KEYS', 'CLEAN_RUNTIME_STATE', 'renderActiveView',
    'hasVideo',
    'hotpatchAvailableVersion', 'hotpatchHasAvailable', 'syncSavedConnectionsState', 'connectionDraftRow',
    'applyInferredFields', 'connectionDraftFrom', 'markBannerWanted', 'reconcileGlobalBanners',
    'BANNER_PRIORITY_IDS', 'isFormEditingActive', 'isBannerDismissed', 'notifyPresetChanged',
    'ensureOnboardProtocolFallback', 'syncOnboardProtocolToDraft', 'providerPreset', 'connectionRowsOf', 'editorDraftSnapshot',
    'commitDraft', 'checkSubagentModel', 'CREDENTIAL_VAULT_BLOCKED', 'credentialAuthPending',
    'findConnection', 'connectionLabel', 'syncConnectionPickerDom', 'savedUpstreamsFor', 'syncConnectionRow',
    'buildConnectionDeleteConfirm', 'buildConnectionRowBody'];
  const declarations = [];
  let reachable = body;
  for (let previousSize = -1; declarations.length !== previousSize;) {
    previousSize = declarations.length;
    for (const name of extracted) {
      if (!declares(name) && uses(name, reachable) && !declarations.some(item => item.name === name)) {
        const declaration = sourceFunction(name);
        declarations.push({ name, declaration });
        reachable += '\n' + declaration;
      }
    }
  }
  declarations.sort((a, b) => extracted.indexOf(a.name) - extracted.indexOf(b.name));
  const helpers = declarations.map(item => item.declaration).join('\n');
  const confirmState = domHelpers.includes('function openConfirm(') ? 'let activeConfirm = null, escBound = false;' : '';
  const imeGuard = uses('ensureImeEnterGuard') && !declares('ensureImeEnterGuard')
    ? 'let imeGuardBound = false;\n' + sourceFunction('ensureImeEnterGuard') : '';
  const bindings = Object.keys(sharedImports);
  return new Function(...bindings, `return function (${parametersAndBody.join(',')}) {\n${confirmState}\n${domHelpers}\n${imeGuard}\n${helpers}\n${body}\n};`)(...Object.values(sharedImports));
}

function growthFunction(name, indent = '') {
  return extractFunction(growthSource, name, indent);
}

test('a completed model-source disconnect offers a real re-takeover path', () => {
  const syncState = makeSyncState();
  const removed = {
    integrationMode: 'direct', models: [{ id: 'model-1' }],
    integration: { state: 'disabled', imported: false },
    operation: { action: 'disconnect-models', state: 'removed' },
  };
  const restored = syncState(removed);
  assert.equal(restored.code, 'restored');
  assert.match(restored.word, /可重新同步/);
  assert.match(restored.note, /服务商[和与]模型仍保留/);
  const blockedRestored = syncState({
    ...removed,
    compatibility: { guards: { modelSyncWriteBlocked: true } },
  });
  assert.equal(blockedRestored.code, 'restored');
  assert.match(blockedRestored.note, /暂不可重新同步/);
  const connectionText = makeNativeConnectionText()(removed);
  assert.match(connectionText, /已移除同步到 Kimi 的模型来源/);
  assert.match(connectionText, /重新同步模型/);
  const afterOtherOp = makeNativeConnectionText()({
    integrationMode: 'gateway',
    integration: { state: 'disabled', reason: 'disconnected', imported: false },
    operation: { action: 'check-compatibility', state: 'done' },
  });
  assert.match(afterOtherOp, /已移除同步到 Kimi 的模型来源/);
  for (const key of ['model_disconnect_deferred', 'model_disconnect_apply_failed', 'model_disconnect_byok_source_stale']) {
    assert.match(source, new RegExp(key + ':'));
  }
  const synced = syncState({
    integrationMode: 'direct', models: [{ id: 'model-1' }],
    integration: { state: 'ready', imported: true },
    operation: { action: 'disconnect-models', state: 'removed' },
  });
  assert.notEqual(synced.code, 'restored');
  assert.equal((htmlSource.match(/data-action="disconnect-models"/g) || []).length, 1);
  assert.equal(source.includes('window.confirm'), false, 'production JS must not call window.confirm');
  assert.equal(htmlSource.includes('id="workspace-disconnect-confirm"'), false);
  assert.match(htmlSource, /id="native-disconnect-confirm"/);
});

test('unreadable connection credentials expose explicit system authorization even with no config changes', () => {
  const copy = source.slice(source.indexOf('const APPLY_COPY ='), source.indexOf('\nconst APPLY_REFUSAL ='));
  const state = { pendingAction: null, applyUnsupported: false };
  const dom = { applyButton: {}, restartHead: {}, applyVerdict: {}, applyVerdictDot: {}, applyVerdictWord: {}, applyVerdictNote: {} };
  const render = compileFixture('state', 'dom', `
    ${copy}
    const connectionsChanged = () => false;
    const isInFlight = op => op?.state === 'running';
    const setText = (element, text) => { element.textContent = text; };
    const setHidden = (element, hidden) => { element.hidden = hidden; };
    const setDot = () => {};
    ${sourceFunction('isManagedBackend')}
    ${sourceFunction('applyState')}
    ${sourceFunction('renderApply')}
    return renderApply;
  `)(state, dom);
  const data = { connections: { restartRequired: false, apply: { state: 'failed', reason: 'credentials_unavailable' } } };
  render(data);
  assert.equal(dom.applyButton.hidden, false);
  assert.equal(dom.applyButton.textContent, '重新授权并应用');
  /* 待授权不是 Key 丢失：文案要说清条目还在、需要系统授权。 */
  assert.equal(dom.applyVerdictWord.textContent, '需要系统授权读取密钥');
  assert.match(dom.applyVerdictNote.textContent, /仍在系统钥匙串中/);
  assert.match(dom.applyVerdictNote.textContent, /点击允许即可完成迁移/);
  assert.match(dom.applyVerdictNote.textContent, /之后升级无需再次授权/);
  assert.doesNotMatch(dom.applyVerdictNote.textContent, /重新输入|密钥未保存/);
  assert.equal(dom.restartHead.textContent, '需要由当前窗口向系统申请读取之前保存的 API Key。');
  render({ ...data, operation: { action: 'apply-connections', state: 'running' } });
  assert.equal(dom.applyVerdictWord.textContent, '正在应用');
  assert.equal(dom.applyButton.hidden, true);
});

test('a verified account change requests model synchronization instead of another login', () => {
  const syncState = makeSyncState();
  for (const reason of ['account_changed', 'native_import_account_changed']) {
    const data = { integration: { state: 'needs-native-import', reason, readback: { accountVerified: true } } };
    const verdict = syncState(data);
    assert.equal(verdict.code, 'pending');
    assert.equal(verdict.word, '当前账号待同步');
    assert.match(verdict.note, /当前账号已登录/);
    assert.doesNotMatch(verdict.note, /重启/);
    assert.equal(syncState({ integration: { ...data.integration, readback: { accountVerified: false } } }).code, 'login');
  }
  assert.equal(syncState({ integration: { reason: 'native_import_waiting_login', readback: { accountVerified: true } } }).code, 'login');
});

test('missing official Kimi has an explicit installation next step', () => {
  const syncState = makeSyncState();
  const verdict = syncState({ integration: { state: 'stopped', reason: 'not_installed', desktop: { state: 'stopped', reason: 'not_installed' } }, models: [] });
  assert.equal(verdict.code, 'not-installed');
  assert.match(verdict.note, /安装官方 Kimi/);
  assert.match(verdict.note, /安装官方 Kimi.*保留/);
});

test('overview only promotes restart when it is needed', () => {
  const launch = { dataset: {}, setAttribute() {}, hidden: false, disabled: false, textContent: '' };
  const handoff = { dataset: {} };
  const retryApply = { hidden: false, disabled: false };
  const api = compileFixture('dom', `
    const ACTION_LABEL = {'open-work': '打开 Kimi Work', 'launch-kimi': '启动 Kimi Work', 'restart-kimi': '重启 Kimi'};
    const state = { pendingAction: null };
    const isInFlight = op => op?.state === 'running';
    const setDot = () => {};
    const setText = (element, text) => { if (element) element.textContent = text; };
    const setHidden = (element, hidden) => { if (element) element.hidden = Boolean(hidden); };
    const overviewState = data => data._info;
    const OVERVIEW_NAV_ACTIONS = new Set(['restart-kimi', 'open-models', 'open-connection']);
    const OVERVIEW_LAUNCH_LABELS = { 'launch-kimi': '启动 Kimi Work', 'open-work': '打开 Kimi Work' };
    ${sourceFunction('overviewLaunchAction')}
    ${sourceFunction('overviewLaunchLabel')}
    ${sourceFunction('renderOverviewStatus')}
    return { overviewLaunchAction, renderOverviewStatus };
  `)({ onboardLaunch: launch, onboardLaunchHint: null, onboardVerdictDot: null, onboardVerdictWord: null,
    onboardVerdictNote: null, handoff, onboardRetryApply: retryApply });

  api.renderOverviewStatus({ kimiProcess: { running: true }, _info: { code: 'ready', tone: 'ok', word: '已就绪', note: '' } });
  assert.equal(launch.dataset.action, 'open-work');
  assert.equal(retryApply.hidden, true, 'the legacy retry-apply button never comes back on the new overview');
  assert.equal(handoff.dataset.state, 'idle');
  api.renderOverviewStatus({ kimiProcess: { running: true }, _info: { code: 'restart', tone: 'warn', word: '', note: '', launch: 'restart-kimi' } });
  assert.equal(launch.dataset.action, 'restart-kimi');
  assert.equal(handoff.dataset.tone, 'warn');
  api.renderOverviewStatus({ kimiProcess: { running: false }, _info: { code: 'pending', tone: 'warn', word: '', note: '' } });
  assert.equal(launch.dataset.action, 'launch-kimi');
  api.renderOverviewStatus({ kimiProcess: { running: false }, _info: { code: 'empty', tone: 'neutral', word: '', note: '', launch: 'open-models' } });
  assert.equal(launch.dataset.action, 'open-models');
  api.renderOverviewStatus({ kimiProcess: { running: false }, _info: { code: 'no-eligible', tone: 'warn', word: '', note: '', launch: 'open-models' } });
  assert.equal(launch.dataset.action, 'open-models');
  /* 未知的 launch 值不直接写进 data-action：兜底回打开/启动。 */
  assert.equal(api.overviewLaunchAction({ kimiProcess: { running: true } }, { launch: 'takeover' }), 'open-work');
  assert.equal(api.overviewLaunchAction({ kimiProcess: { running: false } }, { launch: 'takeover' }), 'launch-kimi');
});

test('budget notice distinguishes reminders, refusals and disabled protection', () => {
  const notice = compileFixture(sourceFunction('budgetNotice') + '\nreturn budgetNotice;')();
  const budget = { enabled: true, spend: { daily: { reached: true, action: 'remind' }, monthly: { reached: true, action: 'block' } } };
  assert.match(notice(budget), /今日.*仅提醒模式.*本月.*新对话请求已暂停/);
  assert.equal(notice({ ...budget, enabled: false }), '');
  assert.equal(notice({ ...budget, spend: { daily: { reached: false } } }), '');
});

function makeProblems() {
  const code = [
    'const CONNECTION_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;',
    "const CONNECTION_ID_HINT = '标识只能使用字母、数字、点、下划线与连字符，且以字母或数字开头。';",
    'const LOOPBACK = new Set(["localhost", "127.0.0.1", "::1"]);',
    'const onboardConnectionValues = () => ({ id: "myconn", name: "我的供应商", baseURL: "https://api.example.com/v1", apiKey: "sk-test", providerPresetId: "", protocol: state.onboard.protocol });',
    'const savedOnboardRow = () => null;',
    ...['routeIdFor', 'onboardProblems'].map(sourceFunction),
    'const providerPreset = () => null;',
    'return onboardProblems;',
  ].join('\n');
  const state = { data: { models: [] }, onboard: { protocol: 'chat' } };
  const fn = compileFixture('state', code)(state);
  fn.state = state;
  return fn;
}

function makeRow(id, extra = {}) {
  return {
    id,
    upstreamModelId: id,
    protocols: [],
    protocol: null,
    contextWindow: undefined,
    efforts: [],
    metadataKind: 'discovery',
    selected: true,
    ...extra,
  };
}

test('the model table shows the display name first and never the local route id', () => {
  const makeEl = (tag = 'div') => ({
    tag, className: '', textContent: '', dataset: {}, attrs: {}, children: [], hidden: false, disabled: false, type: '',
    setAttribute(key, value) { this.attrs[key] = String(value); },
    append(...nodes) { this.children.push(...nodes); },
    replaceChildren(...nodes) { this.children = nodes; },
  });
  const textOf = (node) => (node.textContent || '') + (node.children || []).map(textOf).join(' ');
  const code = [
    'const findConnection = (data, id) => (data.connections.saved || []).find((row) => row.id === id) || null;',
    ...['modelTitle', 'routingOf', 'connectionLabel', 'protocolLabel', 'hasVision', 'declaredEfforts', 'buildModelRow'].map(sourceFunction),
    'return buildModelRow;',
  ].join('\n');
  const state = { editor: null, deleteId: null, data: { connections: { saved: [{ id: 'conn', name: '服务商 A' }] } } };
  const build = compileFixture('document', 'state', 'fmtK', 'iconUse', code)(
    { createElement: (tag) => makeEl(tag) }, state, String, () => ({}),
  );
  const named = build({
    id: 'conn/kimi-deepseek-v4', name: '显示名', upstreamModelId: 'deepseek-v4', connectionId: 'conn',
    protocol: 'chat', contextWindow: 128000,
  });
  const namedText = textOf(named);
  assert.match(namedText, /显示名/);
  assert.match(namedText, /deepseek-v4/);
  assert.equal(namedText.includes('conn/kimi-deepseek-v4'), false, 'the route id must not be rendered');
  const unnamed = build({
    id: 'conn/resp-upstream-only', upstreamModelId: 'upstream-only', connectionId: 'conn',
    protocol: 'responses', contextWindow: 128000,
  });
  const unnamedText = textOf(unnamed);
  assert.match(unnamedText, /upstream-only/);
  assert.equal(unnamedText.includes('conn/resp-upstream-only'), false);
  assert.equal(unnamedText.includes('resp-upstream-only'), false);
  const edit = named.children.at(-1).children.find((node) => node.attrs?.['aria-label']?.startsWith('编辑'));
  assert.equal(edit.attrs['aria-label'], '编辑 显示名');
});

test('a connection draft requires exactly one interface protocol', () => {
  const code = [
    'const CONNECTION_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;',
    'const CONNECTION_ID_HINT = "hint";',
    'const LOOPBACK = new Set(["localhost", "127.0.0.1", "::1"]);',
    ...['protocolList', 'normalizeBaseURL', 'connectionDraftRow', 'validateConnectionDraft'].map(sourceFunction),
    'return validateConnectionDraft;',
  ].join('\n');
  const validate = compileFixture(code)();
  const base = { id: 'conn', name: 'Conn', baseURL: 'https://api.example.com/v1', apiKey: 'sk', secretSet: false };
  for (const protocols of [[], ['chat', 'responses']]) {
    const saved = { ...base, protocols };
    const renamed = validate({ ...saved, name: 'Renamed' }, [saved], null, { originalId: saved.id });
    assert.deepEqual(renamed.errors, []);
    assert.deepEqual(renamed.value.protocols || [], protocols);
  }
  const missing = validate({ ...base, protocols: null }, [], null, { originalId: null });
  assert.equal(missing.errors.some((text) => text.includes('请选择接口类型')), true);
  const multiple = validate({ ...base, protocols: ['chat', 'responses'] }, [], null, { originalId: null });
  assert.equal(multiple.errors.some((text) => text.includes('只需选一种接口类型')), true);
  const single = validate({ ...base, protocols: ['chat'] }, [], null, { originalId: null });
  assert.deepEqual(single.errors, []);
  assert.deepEqual(single.value.protocols, ['chat']);
  const preserved = compileFixture(code.replace('return validateConnectionDraft;', 'return connectionDraftRow;'))();
  assert.deepEqual(preserved({ id: 'old', name: 'Old', protocols: ['chat', 'responses'] }).protocols, ['chat', 'responses']);
});

test('typing a connection name does not erase a legacy multi-protocol draft', () => {
  const state = { conns: { editing: { draft: { name: '', protocols: ['chat', 'responses'], apiKey: '', secretSet: false } } } };
  const dom = {
    ceName: { value: '新名称' }, ceId: { value: 'conn' }, cePreset: { value: '' },
    ceBase: { value: 'https://api.example.com/v1' }, ceKey: { value: '' },
    ceChat: { checked: false }, ceResponses: { checked: false },
  };
  const read = compileFixture('state', 'dom', sourceFunction('readConnectionEditor') + '\nreturn readConnectionEditor;')(state, dom);
  read();
  assert.deepEqual(state.conns.editing.draft.protocols, ['chat', 'responses']);
  assert.equal(state.conns.editing.draft.name, '新名称');
});

test('saving a connection protocol change leaves existing model rows untouched', () => {
  const dom = {
    ceName: { value: '连接 A' }, ceId: { value: 'conn-a', disabled: false },
    cePreset: { value: '' }, ceBase: { value: 'https://api.example.com/v1' }, ceKey: { value: '' },
    ceChat: { checked: false }, ceResponses: { checked: true },
    onboardId: { value: 'conn-a' },
  };
  const row = {
    id: 'conn-a', name: '连接 A', baseURL: 'https://api.example.com/v1', protocols: ['chat'],
    apiKeySet: true, secretSet: false, apiKey: '', legacy: false,
  };
  const models = [{ id: 'conn-a/kimi-old', connectionId: 'conn-a', upstreamModelId: 'old-model', protocol: 'chat', name: '旧模型 A' }];
  const state = {
    data: { revision: 'rev-1', models },
    onboard: { protocol: 'chat', protocolTouched: true },
    conns: {
      baseRevision: 'rev-1',
      draft: [row],
      editing: { originalId: 'conn-a', baseRevision: 'rev-1', baseRow: null, draft: { ...row }, errors: [] },
    },
  };
  const code = [
    'const CONNECTION_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;',
    'const CONNECTION_ID_HINT = "hint";',
    'const LOOPBACK = new Set(["localhost", "127.0.0.1", "::1"]);',
    ...['protocolList', 'normalizeBaseURL', 'connectionProtocol', 'protocolLabel', 'validateConnectionDraft',
      'connectionDraftRow', 'connectionRowsOf', 'connectionsSignature', 'isAnthropicPreset',
      'presetsSuggestedId', 'providerPresets', 'providerPreset', 'uniqueConnectionId', 'isInputActive',
      'upstreamReasonText', 'fmtMs', 'renderProbeNote',
      'readConnectionEditor', 'applyConnectionEditor'].map(sourceFunction),
    'const setHidden = () => {};',
    'const setText = () => {};',
    'const renderConnections = () => {};',
    'const renderConnectionsDiff = () => {};',
    'return applyConnectionEditor;',
  ].join('\n');
  const apply = compileFixture('state', 'dom', code)(state, dom);
  apply();
  /* 已有模型按原协议保留自己的路由；连接换协议只改变上游的调用方式，
     不是保存故障，也不需要改写模型行。 */
  assert.equal(state.conns.editing, null);
  assert.deepEqual(state.conns.draft[0].protocols, ['responses']);
  assert.deepEqual(state.data.models, models);
  assert.equal(state.onboard.protocol, 'responses', 'the wizard must read the same draft protocol');
});

test('an existing responses row saved on a chat connection keeps its id and protocol', () => {
  const onboardProblems = makeProblems();
  onboardProblems.state.data.models = [{
    id: 'myconn/resp-old', connectionId: 'myconn', upstreamModelId: 'old-model', protocol: 'responses', name: '旧模型 A',
  }];
  const result = onboardProblems({ models: [makeRow('old-model', { contextWindow: 128000 })] });
  assert.deepEqual(result.problems, []);
  assert.equal(result.built[0].id, 'myconn/resp-old');
  assert.equal(result.built[0].protocol, 'responses');
  /* 同一批里新导入的模型仍按连接当前协议生成 ID。 */
  const fresh = onboardProblems({ models: [
    makeRow('old-model', { contextWindow: 128000 }),
    makeRow('model-a', { contextWindow: 128000 }),
  ] });
  assert.equal(fresh.built[1].id, 'myconn/kimi-model-a');
  assert.equal(fresh.built[1].protocol, 'chat');
});

test('onboarding generates the compatible kimi- or resp- id with a percent-encoded upstream id', () => {
  const onboardProblems = makeProblems();
  const chat = onboardProblems({ models: [makeRow('group/model-a', { protocol: 'chat', contextWindow: 128000 })] });
  assert.equal(chat.built[0].id, 'myconn/kimi-group%2Fmodel-a');
  assert.equal(chat.built[0].protocol, 'chat');
  onboardProblems.state.onboard.protocol = 'responses';
  const responses = onboardProblems({ models: [makeRow('group/model-a', { protocol: 'chat', contextWindow: 128000 })] });
  assert.equal(responses.built[0].id, 'myconn/resp-group%2Fmodel-a');
  assert.equal(responses.built[0].protocol, 'responses');
});

test('onboard validation skips empty route IDs without hiding real duplicates', () => {
  const onboardProblems = makeProblems();
  onboardProblems.state.onboard.protocol = null;
  const missing = onboardProblems({ models: [makeRow('model-a'), makeRow('model-b'), makeRow('model-c')] });
  assert.equal(missing.problems.some((text) => text.includes('被重复勾选')), false);
  assert.deepEqual(missing.built.map((model) => model.id), ['', '', '']);
  assert.equal(missing.problems.some((text) => text.includes('接口类型')), true);

  onboardProblems.state.onboard.protocol = 'chat';
  const valid = onboardProblems({ models: [
    makeRow('model-a', { protocol: 'chat', contextWindow: 128000 }),
    makeRow('model-b', { protocol: 'chat', contextWindow: 128000 }),
    makeRow('model-c', { protocol: 'responses', contextWindow: 128000 }),
  ] });
  assert.deepEqual(valid.problems, []);
  assert.deepEqual(valid.built.map((model) => model.id), ['myconn/kimi-model-a', 'myconn/kimi-model-b', 'myconn/kimi-model-c']);
  assert.deepEqual(valid.built.map((model) => model.protocol), ['chat', 'chat', 'chat']);

  const duplicate = onboardProblems({ models: [
    makeRow('model-a', { protocol: 'chat', contextWindow: 128000 }),
    makeRow('model-a', { protocol: 'chat', contextWindow: 128000 }),
  ] });
  assert.equal(duplicate.problems.filter((text) => text.includes('被重复勾选')).length, 1);
});

function makeOnboardEnv(savedConnections, { touched = true } = {}) {
  const dom = {
    onboardId: { value: '' },
    onboardName: { value: '我的供应商' },
    onboardBase: { value: 'https://api.example.com/v1' },
    onboardPreset: { value: '' },
    onboardKey: { value: 'sk-user-just-typed' },
    onboardKeyHint: null,
    onboardDiscoverState: null,
  };
  const state = {
    data: { connections: { saved: savedConnections } },
    onboard: { discovery: { models: [] }, touched },
  };
  const code = [
    ...['isInputActive', 'connectionRowsOf', 'savedOnboardTarget', 'onboardTouched', 'fillOnboardForm'].map(sourceFunction),
    'const protocolList = value => Array.isArray(value) ? value.filter(entry => entry === "chat" || entry === "responses") : [];',
    'const connectionProtocol = row => { const list = protocolList(row && row.protocols); return list.length === 1 ? list[0] : null; };',
    'const connectionDefaultUpstreamProtocol = () => "";',
    'const fillOnboardPresets = () => {};',
    'const setText = () => {};',
    'const fmtCount = (value) => String(value);',
    'return { onboardTouched, fillOnboardForm };',
  ].join('\n');
  return { dom, state, ...compileFixture('dom', 'state', code)(dom, state) };
}

function pollOnboard(env) {
  if (!env.onboardTouched()) env.fillOnboardForm();
}

test('polling preserves a newly typed key even when the connection ID is empty', () => {
  const env = makeOnboardEnv([]);
  pollOnboard(env);
  assert.equal(env.dom.onboardKey.value, 'sk-user-just-typed');
  assert.equal(env.dom.onboardBase.value, 'https://api.example.com/v1');
});

test('polling preserves a key after the connection ID has been filled', () => {
  const env = makeOnboardEnv([]);
  env.dom.onboardId.value = 'myconn';
  pollOnboard(env);
  assert.equal(env.dom.onboardKey.value, 'sk-user-just-typed');
  assert.equal(env.dom.onboardId.value, 'myconn');
});

test('polling cannot overwrite a replacement endpoint and key with saved values', () => {
  const env = makeOnboardEnv([{ id: 'old', name: '旧连接', baseURL: 'https://old.example.com/v1', apiKeySet: true }]);
  pollOnboard(env);
  assert.equal(env.dom.onboardBase.value, 'https://api.example.com/v1');
  assert.equal(env.dom.onboardName.value, '我的供应商');
  assert.equal(env.dom.onboardKey.value, 'sk-user-just-typed');
});

test('saved form backfill no longer clears a key', () => {
  const env = makeOnboardEnv([{ id: 'old', name: '旧连接', baseURL: 'https://old.example.com/v1', apiKeySet: true }], { touched: false });
  pollOnboard(env);
  assert.equal(env.dom.onboardId.value, 'old');
  assert.equal(env.dom.onboardBase.value, 'https://old.example.com/v1');
  assert.equal(env.dom.onboardKey.value, 'sk-user-just-typed');
});

test('an unconfigured onboarding form opens the custom address fields', () => {
  const dom = {
    onboardId: { value: '' }, onboardName: { value: '' }, onboardBase: { value: '' },
    onboardPreset: { value: '', dataset: {} }, onboardKeyHint: null,
    onboardAdvancedFields: { open: false },
  };
  const state = { data: { connections: { saved: [] }, models: [] }, onboard: { touched: false } };
  const code = [
    ...['isInputActive', 'connectionRowsOf', 'savedOnboardTarget', 'onboardTouched', 'fillOnboardForm'].map(sourceFunction),
    'const protocolList = value => Array.isArray(value) ? value : [];',
    'const connectionProtocol = () => null;',
    'const connectionDefaultUpstreamProtocol = () => "";',
    'const fillOnboardPresets = () => {};',
    'const setText = () => {};',
    'const fmtCount = value => String(value);',
    'return { fillOnboardForm, savedOnboardTarget };',
  ].join('\n');
  const api = compileFixture('dom', 'state', code)(dom, state);

  /* 全新未配置：没有保存连接，预设停在自定义项，地址区必须展开。 */
  assert.equal(api.savedOnboardTarget(), null);
  api.fillOnboardForm();
  assert.equal(dom.onboardAdvancedFields.open, true);

  dom.onboardPreset.value = 'deepseek';
  api.fillOnboardForm();
  assert.equal(dom.onboardAdvancedFields.open, false, 'a known preset keeps the advanced fields folded');

  dom.onboardPreset.value = 'custom';
  api.fillOnboardForm();
  assert.equal(dom.onboardAdvancedFields.open, true, 'the custom option expands the address fields');

  state.onboard.touched = true;
  dom.onboardAdvancedFields.open = false;
  dom.onboardPreset.value = '';
  api.fillOnboardForm();
  assert.equal(dom.onboardAdvancedFields.open, false, 'a user-touched wizard is never reopened by polling');
});

test('onboard discovery inherits missing metadata from the selected preset', async () => {
  const state = {
    data: { revision: 'rev', models: [], connections: { saved: [] } },
    onboard: { busy: false, seq: 0, discovery: null },
    providers: { presets: [{ id: 'preset', name: 'Preset', models: [{ id: 'model-a', name: 'Preset A', contextWindow: 262144, maxOutputTokens: 8192, reasoning: true, reasoningEfforts: ['low', 'high'], inputModalities: ['text', 'image'], source: { kind: 'preset', checkedAt: '2026-11-23' } }] }] },
  };
  const dom = {
    onboardId: { value: 'conn' }, onboardName: { value: 'Connection' },
    onboardBase: { value: 'https://api.example.com/v1' }, onboardKey: { value: 'synthetic' },
    onboardPreset: { value: 'preset' }, onboardErrors: {}, onboardDiscoverState: {},
  };
  const code = [
    ...['onboardConnectionValues', 'connectionRowsOf', 'savedOnboardRow', 'onboardEndpointKey',
      'syncOnboardEndpoint', 'syncOnboardProtocolToDraft', 'onboardProtocol', 'discoverOnboardModels'].map(sourceFunction),
    'return discoverOnboardModels;',
  ].join('\n');
  const discover = compileFixture('state', 'dom', 'API', 'request', 'setHidden', 'setText', 'showToast', 'fmtCount', 'discoveryReasonText', 'renderOnboard', 'clearOnboardSaveErrors', code)(
    state, dom, { connectionsProbe: '/api/connections/probe' }, async () => ({
      ok: true, connectionProtocol: 'chat', catalog: {
        modelCount: 1, models: [{ id: 'model-a', protocols: ['chat'], source: { checkedAt: '2026-11-23' } }],
      },
    }), () => {}, () => {}, () => {}, String, () => '', () => {}, () => {},
  );
  await discover();
  const row = state.onboard.discovery.models[0];
  assert.equal(row.contextWindow, 262144);
  assert.equal(row.maxOutputTokens, 8192);
  assert.equal(row.reasoning, true);
  assert.deepEqual(row.efforts, ['low', 'high']);
  assert.equal(row.vision, true);
});

test('onboard save merges selected models and retains unselected saved models', () => {
  const mergeOnboardModels = compileFixture(sourceFunction('mergeOnboardModels') + '\nreturn mergeOnboardModels;')();
  const existing = [
    { id: 'myconn/kimi-old-a', connectionId: 'myconn', name: 'old-a' },
    { id: 'myconn/kimi-old-b', connectionId: 'myconn', name: 'old-b' },
    { id: 'other/kimi-other', connectionId: 'other', name: 'other' },
  ];
  const added = [{ id: 'myconn/kimi-new', connectionId: 'myconn', name: 'new' }];
  assert.deepEqual(mergeOnboardModels(existing, added, 'myconn'), [...existing, ...added]);

  const updated = [{ id: 'myconn/kimi-old-a', connectionId: 'myconn', name: 'updated' }];
  const merged = mergeOnboardModels(existing, updated, 'myconn');
  assert.deepEqual(merged.map((model) => model.id), ['myconn/kimi-old-b', 'other/kimi-other', 'myconn/kimi-old-a']);
  assert.equal(merged.at(-1).name, 'updated');
});

test('discovery retains custom names for saved models on the same connection', () => {
  const preserve = compileFixture(sourceFunction('preserveOnboardModelNames') + '\nreturn preserveOnboardModelNames;')();
  const discovered = [{ upstreamModelId: 'model-a', name: 'Upstream A' }, { upstreamModelId: 'model-b', name: 'Upstream B' }];
  const saved = [
    { connectionId: 'myconn', upstreamModelId: 'model-a', name: 'My custom A' },
    { connectionId: 'other', upstreamModelId: 'model-b', name: 'Other B' },
  ];
  assert.deepEqual(preserve(discovered, saved, 'myconn'), [
    { upstreamModelId: 'model-a', name: 'My custom A' },
    { upstreamModelId: 'model-b', name: 'Upstream B' },
  ]);
  const dual = [
    { connectionId: 'myconn', upstreamModelId: 'model-a', protocol: 'chat', name: 'Chat name', defaultEffort: 'low' },
    { connectionId: 'myconn', upstreamModelId: 'model-a', protocol: 'responses', name: 'Responses name', defaultEffort: 'high' },
  ];
  const ambiguous = preserve([
    { upstreamModelId: 'model-a', protocol: 'responses', name: 'Upstream', efforts: ['low', 'high'] },
  ], dual, 'myconn');
  /* 同一上游出现多条旧记录时无法判断该沿用哪一条，保持上游名称。 */
  assert.equal(ambiguous[0].name, 'Upstream');
  assert.equal(ambiguous[0].defaultEffort, undefined);
});

test('saved onboarding rows keep the default effort for edit and resave', () => {
  const code = [
    ...['positiveInteger', 'protocolList', 'savedOnboardModelRow'].map(sourceFunction),
    'return savedOnboardModelRow;',
  ].join('\n');
  const build = compileFixture('state', code)({ providers: { presets: [] } });
  const row = build({
    id: 'conn/resp/model-a', upstreamModelId: 'model-a', name: 'Model A', protocol: 'responses',
    contextWindow: 100000, contextLimit: 200000, reasoning: true, reasoningEfforts: ['low', 'high'],
    defaultEffort: 'high', inputModalities: ['text'], metadataSource: { kind: 'manual' },
  }, null, null);
  assert.equal(row.efforts.includes('high'), true);
  assert.equal(row.defaultEffort, 'high');
  assert.equal(row.name, 'Model A');
  /* 已保存的上下文上限必须回到草稿，重新保存时不会被当成「清空」。 */
  assert.equal(row.contextLimit, 200000);
});

test('rediscovery keeps a saved default effort only while the catalogue declares it', () => {
  const preserve = compileFixture(sourceFunction('preserveOnboardModelNames') + '\nreturn preserveOnboardModelNames;')();
  const saved = [{ connectionId: 'myconn', upstreamModelId: 'model-a', defaultEffort: 'high' }];
  const rows = preserve([
    { upstreamModelId: 'model-a', efforts: ['low', 'high'] },
    { upstreamModelId: 'model-b', efforts: ['low'] },
  ], saved, 'myconn');
  assert.equal(rows[0].defaultEffort, 'high');
  assert.equal(rows[1].defaultEffort, undefined);
  const dropped = preserve([{ upstreamModelId: 'model-a', efforts: ['low'] }], saved, 'myconn');
  assert.equal(dropped[0].defaultEffort, undefined);
});

test('onboard model drafts preserve selected thinking efforts and the default effort', () => {
  const build = (row, options = {}) => form.buildOnboardModelRecord(row, { protocol: row.protocol, ...options });
  const model = build({
    connectionId: 'conn', upstreamModelId: 'model-a', protocol: 'responses', contextWindow: 262144,
    reasoning: true, efforts: ['low', 'high'], defaultEffort: 'high', vision: false,
  });
  assert.deepEqual(model.reasoningEfforts, ['low', 'high']);
  assert.equal(model.defaultEffort, 'high');
});

test('provider preset models normalize both preset and detail shapes', () => {
  const code = [
    sourceFunction('providerPresets'),
    sourceFunction('providerPreset'),
    sourceFunction('presetOnboardModels'),
    'return presetOnboardModels;',
  ].join('\n');
  const state = { providers: { presets: [], details: { p: { source: { url: 'https://example.invalid/models', checkedAt: '2026-11-23' }, models: [
    { upstreamModelId: 'model-a', label: 'Model A', contextWindow: 1000 },
  ] } } } };
  const models = compileFixture('state', code)(state)('p');
  assert.equal(models[0].id, 'model-a');
  assert.equal(models[0].upstreamModelId, 'model-a');
  assert.equal(models[0].name, 'Model A');
  assert.deepEqual(models[0].source, state.providers.details.p.source);
});

test('recommended preset models keep names, context, output, capabilities and efforts', () => {
  const state = {
    data: { models: [], connections: { saved: [] } },
    onboard: {},
    providers: { details: { p: { models: [{
      upstreamModelId: 'model-a', label: 'Model A', contextWindow: 1000, maxOutputTokens: 500,
      tools: true, reasoning: true, inputModalities: ['text', 'image'],
      reasoningEfforts: ['low', 'high'], source: { url: 'https://example.invalid/docs', checkedAt: '2026-11-23' },
    }] } } },
  };
  const dom = {
    onboardId: { value: '' }, onboardName: { value: '' }, onboardBase: { value: '' },
    onboardKey: { value: '' }, onboardPreset: { value: 'p' },
  };
  const code = [
    ...['onboardConnectionValues', 'connectionRowsOf', 'savedOnboardRow', 'onboardEndpointKey',
      'presetOnboardModels', 'onboardProtocol', 'useRecommendedOnboardModels'].map(sourceFunction),
    'const renderOnboard = () => {};',
    'const clearOnboardSaveErrors = () => {};',
    'return useRecommendedOnboardModels;',
  ].join('\n');
  const use = compileFixture('state', 'dom', 'showToast', code)(state, dom, () => {});
  const models = use();
  assert.equal(models.length, 1);
  const row = state.onboard.discovery.models[0];
  assert.equal(row.id, 'model-a');
  assert.equal(row.name, 'Model A');
  assert.equal(row.contextWindow, 1000);
  assert.equal(row.maxOutputTokens, 500);
  assert.equal(row.tools, true);
  assert.equal(row.reasoning, true);
  assert.equal(row.vision, true);
  assert.deepEqual(row.efforts, ['low', 'high']);
  assert.equal(row.metadataKind, 'preset');
  assert.equal(row.sourceURL, 'https://example.invalid/docs');
  assert.equal(row.checkedAt, '2026-11-23');
});

test('upstream discovery values win over preset metadata and unknown efforts are not invented', () => {
  const merge = form.mergePresetMetadata;
  const preset = {
    name: 'Preset A', contextWindow: 262144, maxOutputTokens: 512, tools: true, reasoning: true,
    inputModalities: ['text', 'image'], reasoningEfforts: ['low', 'high'], description: 'preset note',
    /* 真实 providers.json 的 preset.source 没有 kind。 */
    source: { url: 'https://api-docs.example.invalid/list-models', checkedAt: '2026-11-23' },
  };
  const live = merge({
    id: 'model-a', name: 'Live A', contextWindow: 1000, tools: false, reasoningEfforts: [],
    inputModalities: ['text'], source: { url: 'https://upstream.example.invalid/v1/models', checkedAt: '2026-11-24' },
  }, preset);
  assert.equal(live.name, 'Live A');
  assert.equal(live.contextWindow, 1000);
  assert.equal(live.maxOutputTokens, 512);
  assert.equal(live.tools, false);
  assert.equal(live.reasoning, true);
  assert.deepEqual(live.inputModalities, ['text']);
  assert.deepEqual(live.reasoningEfforts, []);
  /* 被补全字段的来源只能是预设文档：kind=preset，URL 不能是上游 /models。 */
  assert.equal(live.metadataSource.kind, 'preset');
  assert.equal(live.metadataSource.url, 'https://api-docs.example.invalid/list-models');
  assert.equal(live.metadataSource.checkedAt, '2026-11-23');
  const unknown = merge({ id: 'model-b' }, { ...preset, reasoningEfforts: 'unknown' });
  assert.equal(unknown.reasoningEfforts, undefined);
  const oversized = merge({ id: 'model-c', contextWindow: 1000 }, { ...preset, maxOutputTokens: 8192 });
  assert.equal(oversized.maxOutputTokens, undefined);
});

test('onboard draft names and effort choices are editable without leaving a stale default', async t => {
  const row = { id: 'model-a', upstreamModelId: 'model-a', reasoning: true, efforts: ['low', 'high'], defaultEffort: 'high', name: '', selected: true };
  const host = new ConvElement('ul');
  const document = { createElement: tag => new ConvElement(tag), createTextNode: text => text };
  globalThis.document = document;
  t.after(() => { delete globalThis.document; primitives.resetSectionSignatures('onboard-models'); });
  const rerender = () => picker.renderOnboardModelsList(host, [row], {
    connectionId: 'conn', attachedIds: new Set(), rowKeyFn: model => model.id,
    findRowFn: () => row, onMutate: () => {}, onSaveStateChange: () => {},
  });
  rerender();
  const name = host.querySelector('[data-onboard-name]');
  name.value = '  My A  ';
  await name.fire('input');
  assert.equal(row.name, '  My A  ');
  const effort = value => host.querySelectorAll('[data-onboard-effort]').find(control => control.dataset.onboardEffort === value);
  await effort('high').fire('change');
  assert.deepEqual(row.efforts, ['low']);
  assert.equal(row.defaultEffort, undefined);
  await effort('xhigh').fire('change');
  assert.deepEqual(row.efforts, ['low', 'xhigh']);
  const defaultEffort = host.querySelector('[data-onboard-default]');
  defaultEffort.value = 'xhigh';
  await defaultEffort.fire('change');
  assert.equal(row.defaultEffort, 'xhigh');
  const saved = form.buildOnboardModelRecord({ ...row, contextWindow: 1000 }, { protocol: 'chat' });
  assert.equal(saved.name, 'My A');
  assert.deepEqual(saved.reasoningEfforts, ['low', 'xhigh']);
  assert.equal(saved.defaultEffort, 'xhigh');
  defaultEffort.value = 'max';
  await defaultEffort.fire('change');
  assert.equal(row.defaultEffort, undefined);
  row.reasoning = false;
  await effort('low').fire('change');
  assert.deepEqual(row.efforts, ['low', 'xhigh']);
});

test('diagnostics export note allows a missing operation log and reports what is known', () => {
  const note = compileFixture('fmtCount', 'fmtTime', 'reasonText',
    sourceFunction('diagnosticsOperationLogNote') + '\nreturn diagnosticsOperationLogNote;')(
    (value) => String(value), () => '12:00:00', (code) => code);
  assert.match(note({}), /可随时导出/);
  assert.match(note({ diagnostics: { operationLog: { available: true, retained: 12, limit: 500 } } }), /12 条/);
  assert.match(note({ diagnostics: { operationLog: { available: false, reason: 'not_retained' } } }), /不可用/);
});

test('resaving an existing route sends explicit nulls for cleared optional fields', () => {
  const build = (row, options = {}) => form.buildOnboardModelRecord(row, { protocol: row.protocol, ...options });
  const base = {
    connectionId: 'conn', upstreamModelId: 'model-a', protocol: 'responses', contextWindow: 262144,
    reasoning: true, efforts: [], vision: false,
  };
  /* 已有路由：取消推理、清空名称与输出必须显式 null，否则 MergeModels 保留旧值。 */
  const cleared = build({ ...base, name: '', maxOutputTokens: undefined }, { existing: true });
  assert.equal(cleared.name, null);
  assert.equal(cleared.maxOutputTokens, null);
  assert.equal(cleared.reasoningEfforts, null);
  assert.equal(cleared.defaultEffort, null);
  /* 原模型没有上限时不应凭空写 null；只有确实存在旧上限才清。 */
  assert.equal('contextLimit' in cleared, false);
  const limited = build({ ...base, contextLimit: 262144, contextWindow: 300000 }, { existing: true });
  assert.equal(limited.contextLimit, null);
  const rediscovered = build({ ...base, contextWindow: 300000 }, { existing: true, previousLimit: 262144 });
  assert.equal(rediscovered.contextLimit, null);
  const reasoningUnknown = build({ ...base, reasoning: undefined }, { existing: true });
  assert.equal(reasoningUnknown.reasoning, null);
  /* 新路由仍按契约省略未知字段。 */
  const fresh = build({ ...base, name: '', maxOutputTokens: undefined });
  assert.equal('name' in fresh, false);
  assert.equal('maxOutputTokens' in fresh, false);
  assert.equal('reasoningEfforts' in fresh, false);
  assert.equal('defaultEffort' in fresh, false);
  assert.equal('contextLimit' in fresh, false);
});

test('non-integer context or output blocks saving instead of reaching the gateway', () => {
  const onboardProblems = makeProblems();
  const bad = onboardProblems({ models: [makeRow('model-a', {
    protocol: 'chat', contextWindow: 128000.5, maxOutputTokens: -1,
  })] });
  assert.equal(bad.problems.some((text) => text.includes('上下文长度需为正整数')), true);
  assert.equal(bad.problems.some((text) => text.includes('最大输出长度需为正整数')), true);
  const zero = onboardProblems({ models: [makeRow('model-a', { protocol: 'chat', contextWindow: 0 })] });
  assert.equal(zero.problems.some((text) => text.includes('请为这些模型填写上下文长度')), true);
  const good = onboardProblems({ models: [makeRow('model-a', { protocol: 'chat', contextWindow: 128000 })] });
  assert.deepEqual(good.problems, []);
});

test('a known context limit is saved with the window and an unknown one is not invented', () => {
  let connectionLimit;
  const helpers = {
    build: row => form.buildOnboardModelRecord(row, { protocol: row.protocol, connectionLimit }),
    setLimit: limit => { connectionLimit = limit; },
  };
  const row = { connectionId: 'conn', upstreamModelId: 'model-a', protocol: 'chat', contextWindow: 100000, reasoning: false };
  const unknown = helpers.build({ ...row });
  assert.equal('contextLimit' in unknown, false);
  helpers.setLimit(200000);
  const known = helpers.build({ ...row });
  assert.equal(known.contextLimit, 200000);
  const tighter = helpers.build({ ...row, contextWindow: 300000 });
  assert.equal('contextLimit' in tighter, false);
});

test('switching presets replaces stale suggested ids but keeps a hand-edited one', () => {
  const code = [
    sourceFunction('presetsSuggestedId'),
    sourceFunction('providerPresets'),
    sourceFunction('providerPreset'),
    sourceFunction('connectionRowsOf'),
    sourceFunction('savedOnboardTarget'),
    sourceFunction('isAnthropicPreset'),
    sourceFunction('staleSuggested'),
    sourceFunction('uniqueConnectionId'),
    sourceFunction('protocolList'),
    sourceFunction('syncOnboardProtocolToDraft'),
    'let applyingOnboardPreset = false;',
    sourceFunction('applyOnboardPreset'),
    'const setText = () => {};',
    'const renderOnboard = () => {};',
    'const clearOnboardSaveErrors = () => {};',
    'return applyOnboardPreset;',
  ].join('\n');
  const makeEnv = ({ id, name, saved = null }) => {
    const state = {
      providers: { presets: [
        { id: 'a', name: 'Alpha', baseURL: 'https://a.example.com/v1' },
        { id: 'b', name: 'Beta', baseURL: 'https://b.example.com/v1' },
      ] },
      data: { connections: { saved: saved ? [saved] : [] } },
      onboard: { touched: false },
      conns: { draft: [] },
    };
    const dom = {
      onboardBase: { value: '' }, onboardId: { value: id }, onboardName: { value: name },
      onboardKey: { value: 'sk' }, onboardPreset: { value: 'a', dataset: {} },
      onboardPresetHint: { textContent: '' },
    };
    dom.onboardPreset.dataset.presetId = 'a';
    return { state, dom, apply: compileFixture('state', 'dom', code)(state, dom) };
  };
  /* 仍等于上一预设的建议值：换成新预设的建议值。 */
  const stale = makeEnv({ id: 'a', name: 'Alpha' });
  stale.apply('b');
  assert.equal(stale.dom.onboardId.value, 'b');
  assert.equal(stale.dom.onboardName.value, 'Beta');
  /* 仍等于已保存连接的自动回填值：同样更新。 */
  const backfilled = makeEnv({ id: 'alpha', name: 'Alpha saved', saved: { id: 'alpha', name: 'Alpha saved' } });
  backfilled.apply('b');
  assert.equal(backfilled.dom.onboardId.value, 'b');
  assert.equal(backfilled.dom.onboardName.value, 'Beta');
  /* 首次空白或用户清空后，预设建议值仍然正常填入。 */
  const empty = makeEnv({ id: '', name: '' });
  empty.apply('b');
  assert.equal(empty.dom.onboardId.value, 'b');
  assert.equal(empty.dom.onboardName.value, 'Beta');
  /* 用户手改过：保留原值，避免覆盖另一条连接。 */
  const custom = makeEnv({ id: 'my-second', name: 'My Second' });
  custom.apply('b');
  assert.equal(custom.dom.onboardId.value, 'my-second');
  assert.equal(custom.dom.onboardName.value, 'My Second');
});

test('onboarding sends the selected protocol as a single value and keeps the saved apiKeyEnv', async () => {
  const values = { id: 'conn', name: 'Conn', providerPresetId: 'p', baseURL: 'https://api.example.com/v1', apiKey: 'test-key' };
  const state = { data: { revision: 'rev', models: [] }, conns: { draft: [] }, onboard: {} };
  const requests = [];
  const submit = compileFixture('state', 'values', 'requests', `
    const dom = {};
    const savedOnboardRow = () => ({ id: 'conn', apiKeyEnv: 'CONN_API_KEY', protocols: ['chat'] });
    const connectionPayload = () => [];
    const connectionDraftFrom = () => [];
    const savedConnectionsSignature = () => '';
    const selectedOnboardModels = () => [], onboardProblems = () => ({ problems: [], built: [], values });
    const renderOnboard = () => {}, renderAll = () => {}, renderActions = () => {}, showToast = () => {};
    const fillOnboardForm = () => {}, clearOnboardSaveErrors = () => {};
    const adoptState = next => { state.data = next; };
    const request = async (path, options) => { requests.push([path, options]); return { state: state.data }; };

    ${sourceFunction('saveOnboard')}
    return saveOnboard;
  `)(state, values, requests);
  for (const protocol of ['chat', 'responses', null]) {
    values.protocol = protocol;
    assert.equal(await submit(), true);
    const [path, { body }] = requests.at(-1);
    assert.equal(path, '/api/workspace');
    assert.equal(body.connections[0].apiKeyEnv, 'CONN_API_KEY');
    assert.equal(body.connections[0].apiKey, 'test-key');
    assert.deepEqual(body.connections[0].protocols, protocol ? [protocol] : undefined);
  }
});

test('a successful onboarding save resets the connection draft baseline and the old catalogue', async () => {
  const savedState = {
    revision: 'rev-2',
    models: [{ id: 'conn/resp/model-a', connectionId: 'conn' }],
    connections: { saved: [{ id: 'conn', name: 'Connection' }] },
  };
  const state = {
    data: { revision: 'rev-1', models: [], connections: { saved: [] } },
    onboard: { saving: false, touched: true, discovery: { models: [] }, discoveryFor: 'old' },
    conns: { editing: null, draft: [], dirty: true, base: 'old' },
    stateReadEpoch: 0, key: 'session',
  };
  const dom = { onboardKey: { value: 'sk' }, onboardDisclosure: { open: true } };
  const code = [sourceFunction('saveOnboard'), 'const clearOnboardSaveErrors = () => {};', 'const onboardConnectionValues = () => ({ id: "conn" });',  'return saveOnboard;'].join('\n');
  const save = compileFixture(
    'state', 'dom', 'API', 'selectedOnboardModels', 'onboardProblems', 'connectionPayload', 'connectionRowsOf',
    'mergeOnboardModels', 'request', 'adoptState', 'renderAll', 'renderOnboard', 'renderActions', 'showToast',
    'handleSaveFailure', 'setSubtab', 'ApiError', 'fmtCount',
    'savedOnboardRow', 'onboardConnectionPayload', 'savedConnectionsSignature', 'connectionDraftFrom',
    'fillOnboardForm', 'onboardEndpointKey', code,
  )(
    state, dom, { workspace: '/api/workspace' }, () => [{}], () => ({
      problems: [], built: [{ id: 'conn/resp/model-a' }],
      values: { id: 'conn', name: 'Connection', providerPresetId: '', baseURL: 'https://api.example.com/v1', apiKey: 'sk' },
    }), () => [], () => [], (_existing, built) => built,
    async () => ({ state: savedState }), next => { state.data = next; }, () => {}, () => {}, () => {}, () => {}, async () => {},
    () => {}, class ApiError extends Error {}, String,
    () => null, () => ({ id: 'conn' }), () => 'fresh', () => [], () => {}, () => 'fresh-endpoint',
  );
  assert.equal(await save(), true);
  assert.equal(state.conns.base, 'fresh');
  assert.equal(state.conns.dirty, false);
  assert.equal(state.conns.baseRevision, 'rev-2');
  assert.equal(state.onboard.discovery, null);
  assert.equal(state.onboard.discoveryFor, null);
});

test('preset provenance keeps only its own https url and a legal checked timestamp', () => {
  const sourceHelpers = (() => {
    const start = formSource.indexOf('const SOURCE_STAMP_PATTERN');
    const end = formSource.indexOf('\n', start);
    return formSource.slice(start, end);
  })();
  const helpers = compileFixture([sourceHelpers, sourceFunction('presetMetadataSource'), 'return presetMetadataSource;'].join('\n'))();
  const clean = helpers({ source: { url: 'https://docs.example.invalid/models', checkedAt: '2026-11-02' } });
  assert.deepEqual(clean, { kind: 'preset', url: 'https://docs.example.invalid/models', checkedAt: '2026-11-02' });
  /* 上游 /models 是 http、带查询参数或根本不是预设地址时都不能被写成预设来源。 */
  const unsafe = helpers({ source: { url: 'http://upstream.example.invalid/v1/models?key=1', checkedAt: 'yesterday' } });
  assert.deepEqual(unsafe, { kind: 'preset' });
  const missing = helpers({});
  assert.deepEqual(missing, { kind: 'preset' });
});

test('a row without its own metadata source is not attributed to the upstream catalogue', () => {
  const rowSource = value => {
    const { checkedAt, sourceURL, metadataKind } = form.onboardRowFrom({ id: 'model-a', ...value });
    return { checkedAt, sourceURL, metadataKind };
  };
  /* 预设补全过：只有 metadataSource 决定来源，不能回落到上游 URL。 */
  const preset = rowSource({
    metadataSource: { kind: 'preset', url: 'https://docs.example.invalid/models', checkedAt: '2026-11-02' },
    source: { url: 'https://api.example.invalid/v1/models', checkedAt: '2026-11-03' },
  });
  assert.deepEqual(preset, {
    checkedAt: '2026-11-02', sourceURL: 'https://docs.example.invalid/models', metadataKind: 'preset',
  });
  /* 没有 metadataSource 的正常目录行才用上游 source，并标成 discovery。 */
  const discovery = rowSource({ source: { url: 'https://api.example.invalid/v1/models', checkedAt: '2026-11-03' } });
  assert.equal(discovery.metadataKind, 'discovery');
  assert.equal(discovery.sourceURL, 'https://api.example.invalid/v1/models');
});

test('import rows take the connection protocol instead of per-model declarations', () => {
  const build = form.onboardRowFrom;
  const limited = build({ id: 'model-a', protocols: ['chat', 'responses'] }, { connection: { protocols: ['chat'] } });
  assert.equal(limited.connectionProtocol, 'chat');
  assert.equal(limited.protocol, null);
  assert.equal('protocolOptions' in limited, false);
  const open = build({ id: 'model-b', protocols: ['chat'] }, { connection: { protocols: ['responses'] } });
  assert.equal(open.connectionProtocol, 'responses');
  const none = build({ id: 'model-c', protocols: ['responses'] }, { connection: null });
  assert.equal(none.connectionProtocol, null);
});

test('a hand-typed name keeps its raw value until save trims it', () => {
  const build = (row, options = {}) => form.buildOnboardModelRecord(row, { protocol: row.protocol, ...options });
  const row = { connectionId: 'conn', upstreamModelId: 'model-a', protocol: 'chat', contextWindow: 1000, name: '  My A  ' };
  assert.equal(build(row).name, 'My A');
  /* 名称与上游 ID 相同时仍不写 name，避免无意义字段。 */
  assert.equal('name' in build({ ...row, name: 'model-a' }), false);
});

test('same upstream id with two protocols keeps independent editable rows', () => {
  const code = [
    sourceFunction('onboardRowKey'),
    sourceFunction('onboardRowByKey'),
    'const onboardModelRows = () => state.onboard.discovery.models;',
    'return { onboardRowKey, onboardRowByKey };',
  ].join('\n');
  const state = { onboard: { discovery: { models: [
    { key: 'conn/chat/model-a', id: 'model-a', upstreamModelId: 'model-a', protocol: 'chat', name: 'A chat' },
    { key: 'conn/resp/model-a', id: 'model-a', upstreamModelId: 'model-a', protocol: 'responses', name: 'A resp' },
  ] } } };
  const helpers = compileFixture('state', code)(state);
  assert.equal(helpers.onboardRowKey(state.onboard.discovery.models[0]), 'conn/chat/model-a');
  assert.equal(helpers.onboardRowKey(state.onboard.discovery.models[1]), 'conn/resp/model-a');
  /* 按 key 查到的是各自那一行，不会落到同 ID 的兄弟行。 */
  assert.equal(helpers.onboardRowByKey('conn/resp/model-a').name, 'A resp');
  assert.equal(helpers.onboardRowByKey('conn/chat/model-a').name, 'A chat');
});

test('resaving an unchanged saved model keeps its real context limit', () => {
  const code = [
    'const CONNECTION_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;',
    "const CONNECTION_ID_HINT = 'hint';",
    'const LOOPBACK = new Set(["localhost", "127.0.0.1", "::1"]);',
    'const state = { data: { models: [{ id: "conn/resp-model-a", connectionId: "conn", upstreamModelId: "model-a", protocol: "responses", contextLimit: 200000 }] } };',
    "const dom = {};",
    "const onboardConnectionValues = () => ({ id: 'conn', name: 'C', baseURL: 'https://api.example.com/v1', apiKey: 'sk', protocol: 'responses' });",
    "const savedOnboardRow = () => ({ id: 'conn', apiKeySet: true, baseURL: 'https://api.example.com/v1' });",
    ...['routeIdFor', 'onboardProblems'].map(sourceFunction),
    'return onboardProblems;',
  ].join('\n');
  const onboardProblems = compileFixture(code)();
  const built = onboardProblems({ models: [makeRow('model-a', {
    protocol: 'responses', contextWindow: 100000, contextLimit: 200000, efforts: ['low'], selected: true,
  })] }).built[0];
  assert.equal(built.id, 'conn/resp-model-a', 'an existing model keeps its saved id');
  assert.equal(built.contextLimit, 200000);
  const rediscovered = onboardProblems({ models: [makeRow('model-a', {
    protocol: 'responses', contextWindow: 300000, selected: true,
  })] }).built[0];
  assert.equal(rediscovered.contextLimit, null);
});

test('onboard search matches upstream ID, name and description', () => {
  const state = { onboard: { query: 'VISION', discovery: { models: [
    makeRow('alpha'), makeRow('beta', { name: 'Vision model' }), makeRow('gamma', { description: 'vision capable' }),
  ] } } };
  const code = [sourceFunction('onboardModelRows'), sourceFunction('filteredOnboardModels'), 'return filteredOnboardModels;'].join('\n');
  const filtered = compileFixture('state', code)(state);
  assert.deepEqual(filtered().map((row) => row.id), ['beta', 'gamma']);
  state.onboard.query = '';
  assert.equal(filtered().length, 3);
});

test('select all applies only to the current search results and toggles them off', () => {
  const state = { onboard: { query: 'match', touched: false, discovery: { models: [makeRow('match-a', { selected: false }), makeRow('match-b', { selected: false }), makeRow('other', { selected: false })] } } };
  const code = [
    ...['onboardModelRows', 'filteredOnboardModels', 'toggleFilteredOnboardModels'].map(sourceFunction),
    'const markOnboardEdited = () => { state.onboard.touched = true; };',
    'const renderOnboard = () => {};',
    'return toggleFilteredOnboardModels;',
  ].join('\n');
  const toggle = compileFixture('state', code)(state);
  toggle();
  assert.deepEqual(state.onboard.discovery.models.map((row) => row.selected), [true, true, false]);
  toggle();
  assert.deepEqual(state.onboard.discovery.models.map((row) => row.selected), [false, false, false]);
});

test('the import wizard has no per-model or batch protocol switch', () => {
  assert.equal(htmlSource.includes('ob-batch-chat'), false);
  assert.equal(source.includes('applyOnboardBatchProtocol'), false);
  assert.equal(source.includes('assignOnboardProtocol'), false);
  assert.equal(htmlSource.includes('data-onboard-protocol="chat"'), true, 'the connection-level protocol stays in the provider form');
  const renderBody = sourceFunction('renderOnboardModelsList');
  assert.equal(renderBody.includes('data-onboard-protocol'), false, 'model rows must not carry a protocol selector');
  assert.equal(renderBody.includes('接口类型'), false, 'model rows must not offer a protocol choice');
  assert.equal(renderBody.includes('本机路由'), false, 'model rows must not print a local route id');
});

test('batch context changes only selected rows and rejects unknown values', () => {
  const state = { onboard: { touched: false, discovery: { models: [makeRow('a', { selected: true }), makeRow('b', { selected: false })] } } };
  const dom = { onboardBatchContext: { value: '128000' } };
  const messages = [];
  const code = [
    ...['positiveInteger', 'onboardModelRows', 'selectedOnboardModels', 'applyOnboardBatchContext'].map(sourceFunction),
    'const markOnboardEdited = () => { state.onboard.touched = true; };',
    'const fmtCount = (value) => String(value);',
    'const fmtTokens = (value) => String(value);',
    'const renderOnboard = () => {};',
    'const showToast = (message) => messages.push(message);',
    'return applyOnboardBatchContext;',
  ].join('\n');
  const apply = compileFixture('dom', 'state', 'messages', code)(dom, state, messages);
  apply();
  assert.equal(state.onboard.discovery.models[0].contextWindow, 128000);
  assert.equal(state.onboard.discovery.models[0].metadataKind, 'manual');
  assert.equal(state.onboard.discovery.models[1].contextWindow, undefined);
  dom.onboardBatchContext.value = 'unknown';
  apply();
  assert.equal(state.onboard.discovery.models[0].contextWindow, 128000);
  assert.match(messages.at(-1), /正整数/);
});

test('new connection flows default to custom and require an explicit preset selection', () => {
  const makeSelect = () => ({ value: '', dataset: {}, disabled: false, children: [], replaceChildren(...children) { this.children = children; } });
  const optgroups = [];
  globalThis.document = {
    createElement: tag => {
      if (tag === 'optgroup') {
        const group = { tagName: tag, label: '', children: [], append(node) { this.children.push(node); } };
        optgroups.push(group);
        return group;
      }
      return { tagName: tag, value: '', textContent: '' };
    },
  };
  try {
    const code = [
      'const PRESET_GROUP_ORDER = ["国内常用", "海外主流", "聚合与本地"];',
      'const AGGREGATOR_OR_LOCAL_PATTERN = /openrouter|ollama|lmstudio|vllm|local|oneapi|newapi|gateway|proxy|litellm|magpie|siliconflow/i;',
      'const DOMESTIC_PATTERN = /deepseek|dashscope|qwen|zhipu|glm|minimax|moonshot|kimi|volcengine|doubao|ark|baichuan|stepfun|hunyuan|yi/i;',
      'const GLOBAL_PATTERN = /openai|anthropic|claude|gemini|google|xai|grok|mistral|cohere|groq|together|fireworks|perplexity/i;',
      ...['providerPresets', 'providerPresetGroup', 'providerPresetLabel', 'providerPresetGroups', 'syncGroupedPresetOptions'].map(sourceFunction),
      'return { providerPresetGroups, syncGroupedPresetOptions };',
    ].join('\n');
    const helpers = compileFixture('state', code)({
      providers: { presets: [
        { id: 'deepseek', name: 'DeepSeek', region: 'cn' },
        { id: 'openai', name: 'OpenAI', region: 'global' },
      ] },
    });
    const groups = helpers.providerPresetGroups();
    assert.deepEqual(groups.map(group => group.label), ['国内常用', '海外主流', '自定义服务商']);
    assert.deepEqual(groups.at(-1).options.map(option => option.value), ['']);
    assert.match(groups.at(-1).options[0].label, /自定义服务商/);

    /* 没有显式选择时停在自定义项，绝不替用户选中第一个服务商。 */
    const select = makeSelect();
    helpers.syncGroupedPresetOptions(select, '');
    assert.equal(select.value, '');
    assert.deepEqual(optgroups.map(group => group.label), ['国内常用', '海外主流', '自定义服务商']);
    assert.equal(optgroups[0].children[0].value, 'deepseek');
    /* 用户明确选择预设后才回填预设值。 */
    helpers.syncGroupedPresetOptions(select, 'openai');
    assert.equal(select.value, 'openai');
    /* custom 与空值等价。 */
    helpers.syncGroupedPresetOptions(select, 'custom');
    assert.equal(select.value, '');

    assert.match(htmlSource, /id="ob-name"[^>]*placeholder=/);
    assert.match(htmlSource, /id="ob-id"[^>]*placeholder=/);
  } finally {
    delete globalThis.document;
  }
});

test('late provider loading refreshes wizard options without changing typed fields', async () => {
  const state = { key: 'session-key', providers: null, onboard: { touched: true } };
  const dom = {
    onboardPreset: { value: '', dataset: {}, children: [], replaceChildren(...children) { this.children = children; } },
    onboardPresetHint: null, onboardKey: { value: 'sk-user-just-typed' },
  };
  const options = [];
  const renders = [];
  globalThis.document = { createElement: tag => (tag === 'optgroup'
    ? { tagName: tag, label: '', children: [], append(node) { this.children.push(node); } }
    : { tagName: tag, value: '', textContent: '' }) };
  const code = [
    'const PRESET_GROUP_ORDER = ["国内常用", "海外主流", "聚合与本地"];',
    'const AGGREGATOR_OR_LOCAL_PATTERN = /openrouter|ollama|lmstudio|vllm|local|oneapi|newapi|gateway|proxy|litellm|magpie|siliconflow/i;',
    'const DOMESTIC_PATTERN = /deepseek|dashscope|qwen|zhipu|glm|minimax|moonshot|kimi|volcengine|doubao|ark|baichuan|stepfun|hunyuan|yi/i;',
    'const GLOBAL_PATTERN = /openai|anthropic|claude|gemini|google|xai|grok|mistral|cohere|groq|together|fireworks|perplexity/i;',
    'const renderOnboardPresetChips = () => {};',
    ...['providerPresets', 'providerPresetGroup', 'providerPresetLabel', 'providerPresetGroups', 'syncGroupedPresetOptions', 'fillOnboardPresets', 'loadProviders'].map(sourceFunction),
    'return loadProviders;',
  ].join('\n');
  try {
    const load = compileFixture('state', 'dom', 'API', 'request', 'setText', 'fmtCount', 'renderConnectionEditor', 'refreshSavedProtocolDeclarations', 'renderOnboard', code)(
      state, dom, { providers: '/api/providers' }, async () => ({ presets: [{ id: 'deepseek', name: 'DeepSeek' }] }),
      () => {}, String, () => {}, () => {}, () => renders.push('onboard'),
    );
    await load();
  } finally {
    delete globalThis.document;
  }
  for (const group of dom.onboardPreset.children) for (const option of group.children) options.push(option);
  assert.deepEqual(options.map(option => option.value), ['deepseek', '']);
  assert.equal(dom.onboardPreset.value, '');
  assert.equal(dom.onboardKey.value, 'sk-user-just-typed');
  assert.equal(state.onboard.touched, true);
  assert.deepEqual(renders, ['onboard']);
});

test('the shared wizard opens at provider choice without discarding a dirty editor', () => {
  const calls = [];
  const state = { editor: null };
  const dom = {
    onboardDisclosure: { open: false, dataset: {} },
    onboardPreset: { focus: () => calls.push('focus') },
  };
  const code = [
    sourceFunction('openOnboardWizard'),
    'const setView = (view) => calls.push(view);',
    'const scrollMainToElement = () => calls.push("scroll-main");',
    'const editorDirty = () => state.editor?.dirty === true;',
    'const closeEditor = () => { state.editor = null; calls.push("close"); };',
    'const showToast = (message) => calls.push(message);',
    'return openOnboardWizard;',
  ].join('\n');
  const open = compileFixture('state', 'dom', 'calls', code)(state, dom, calls);
  open();
  assert.equal(dom.onboardDisclosure.open, true);
  assert.deepEqual(calls, ['models', 'close', 'scroll-main', 'focus']);
  calls.length = 0;
  state.editor = { dirty: true };
  open();
  assert.deepEqual(calls, ['请先保存或关闭正在编辑的模型，再添加新服务商。']);
});

test('a successful onboarding save closes the form and shows the saved model catalogue', async () => {
  const savedState = { revision: 'rev-2', models: [{ id: 'conn/resp/model-a' }], connections: { saved: [{ id: 'conn' }] } };
  const state = {
    data: { revision: 'rev-1', models: [], connections: { saved: [] } },
    onboard: { saving: false, touched: true },
    conns: { editing: null, draft: [] },
    stateReadEpoch: 0, key: 'session',
  };
  const dom = { onboardKey: { value: 'synthetic' }, onboardDisclosure: { open: true } };
  const code = [
    sourceFunction('saveOnboard'),
    'const clearOnboardSaveErrors = () => {};',
    'const onboardConnectionValues = () => ({ id: "conn" });',

    'return saveOnboard;',
  ].join('\n');
  const save = compileFixture(
    'state', 'dom', 'API', 'selectedOnboardModels', 'onboardProblems', 'connectionPayload', 'connectionRowsOf',
    'mergeOnboardModels', 'request', 'adoptState', 'renderAll', 'renderOnboard', 'renderActions', 'showToast',
    'handleSaveFailure', 'ApiError', 'fmtCount',
    'savedOnboardRow', 'onboardConnectionPayload', 'savedConnectionsSignature', 'connectionDraftFrom',
    'fillOnboardForm', 'onboardEndpointKey', code,
  )(
    state, dom, { workspace: '/api/workspace' }, () => [{}], () => ({
      problems: [], built: [{ id: 'conn/resp/model-a' }],
      values: { id: 'conn', name: 'Connection', providerPresetId: '', baseURL: 'https://api.example.com/v1', apiKey: 'synthetic' },
    }), () => [], () => [], (_existing, built) => built,
    async () => ({ state: savedState }), next => { state.data = next; }, () => {}, () => {}, () => {}, () => {}, async () => {},
    class ApiError extends Error {}, String,
    () => null, () => ({ id: 'conn' }), () => 'sig', () => [], () => {}, () => 'endpoint',
  );
  assert.equal(await save(), true);
  assert.equal(dom.onboardDisclosure.open, false);
  assert.equal(dom.onboardKey.value, '');
});

test('a failed onboarding save keeps the form and the key', async () => {
  const state = {
    data: { revision: 'rev-1', models: [], connections: { saved: [] } },
    onboard: { saving: false, touched: true },
    conns: { editing: null, draft: [] },
    stateReadEpoch: 0, key: 'session',
  };
  const dom = { onboardKey: { value: 'sk-typed' }, onboardDisclosure: { open: true } };
  const code = [sourceFunction('saveOnboard'), 'const clearOnboardSaveErrors = () => {};', 'const onboardConnectionValues = () => ({ id: "conn" });',  'return saveOnboard;'].join('\n');
  const save = compileFixture(
    'state', 'dom', 'API', 'selectedOnboardModels', 'onboardProblems', 'connectionPayload', 'connectionRowsOf',
    'mergeOnboardModels', 'request', 'adoptState', 'renderAll', 'renderOnboard', 'renderActions', 'showToast',
    'handleSaveFailure', 'ApiError', 'fmtCount',
    'savedOnboardRow', 'onboardConnectionPayload', 'savedConnectionsSignature', 'connectionDraftFrom',
    'fillOnboardForm', 'onboardEndpointKey', code,
  )(
    state, dom, { workspace: '/api/workspace' }, () => [{}], () => ({
      problems: [], built: [{ id: 'conn/resp/model-a' }],
      values: { id: 'conn', name: 'Connection', providerPresetId: '', baseURL: 'https://api.example.com/v1', apiKey: 'sk-typed' },
    }), () => [], () => [], (_existing, built) => built,
    async () => { throw new Error('offline'); }, next => { state.data = next; }, () => {}, () => {}, () => {}, () => {},
    async () => {}, class ApiError extends Error {}, String,
    () => null, () => ({ id: 'conn' }), () => 'sig', () => [], () => {}, () => 'endpoint',
  );
  assert.equal(await save(), false);
  assert.equal(dom.onboardKey.value, 'sk-typed');
  assert.equal(dom.onboardDisclosure.open, true);
});

test('catalogue probes require only address and key and never borrow a key for a changed endpoint', () => {
  const code = [
    'const LOOPBACK = new Set(["localhost", "127.0.0.1", "::1"]);',
    'return (values, saved, options) => buildProbeBody(values, saved, null, options);'
  ].join('\n');
  const build = compileFixture(code)();
  const saved = { id: 'saved', baseURL: 'https://api.example.com/v1', apiKeySet: true };
  const anonymous = build({ id: '', baseURL: 'https://api.example.com/v1', apiKey: 'sk-new', providerPresetId: '' }, null);
  assert.equal(anonymous.error, undefined);
  assert.deepEqual(anonymous.body, {
    baseUrl: 'https://api.example.com/v1', protocol: 'auto', timeoutMs: 15000, apiKey: 'sk-new',
  });
  assert.equal(anonymous.sameEndpoint, false);
  const reused = build({ id: 'saved', baseURL: 'https://api.example.com/v1', apiKey: '' }, saved);
  assert.deepEqual(reused.body, {
    baseUrl: 'https://api.example.com/v1', protocol: 'auto', timeoutMs: 15000, connectionId: 'saved',
  });
  assert.equal(reused.body.apiKey, undefined);
  const changed = build({ id: 'saved', baseURL: 'https://other.example.com/v1', apiKey: '' }, saved);
  assert.match(changed.error, /请先填[写入] API Key/);
  assert.equal(changed.body, undefined);
  const anthropic = build({ id: '', baseURL: 'https://api.anthropic.com/v1', apiKey: 'sk-ant' }, null, { protocolMode: 'anthropic' });
  assert.equal(anthropic.body.protocol, 'anthropic');
});

test('a new connection editor reads its current endpoint and key before an ID or saved row exists', async () => {
  const editing = { originalId: null, discovering: false, draft: { id: '', baseURL: 'http://127.0.0.1:39001/v1', apiKey: 'local-acceptance-key', providerPresetId: '' } };
  const state = { data: { revision: 'rev' }, conns: { editing } };
  const calls = [];
  const messages = [];
  const code = [
    'const LOOPBACK = new Set(["localhost", "127.0.0.1", "::1"]);',
    ...['discoverConnectionEditorModels'].map(sourceFunction),
    'const readConnectionEditor = () => {};',
    'const connectionRowsOf = () => [];',
    'const connectionProtocol = () => null;',
    'const isAnthropicPreset = () => false;',
    'const providerPreset = () => null;',
    'const renderConnectionEditor = () => {};',
    'const upstreamReasonText = code => code || "";',
    'const fmtCount = value => String(value);',
    'const showToast = message => messages.push(message);',
    'return discoverConnectionEditorModels;',
  ].join('\n');
  const discover = compileFixture('state', 'API', 'request', 'calls', 'messages', code)(
    state, { connectionsProbe: '/api/connections/probe' }, async (path, options) => {
      calls.push({ path, body: options.body });
      return { ok: true, connectionProtocol: 'responses', catalog: { models: [{}], modelCount: 1 } };
    }, calls, messages,
  );
  const result = await discover();
  assert.equal(result.ok, true);
  assert.deepEqual(calls, [{ path: '/api/connections/probe', body: { baseUrl: 'http://127.0.0.1:39001/v1', protocol: 'auto', timeoutMs: 15000, apiKey: 'local-acceptance-key' } }]);
  assert.equal(editing.discovering, false);
  assert.match(messages.at(-1), /获取到 1 个模型/);
});

test('switching the private panel session clears the visible catalogue query and key', () => {
  const state = { key: 'old-session', onboard: { advanced: false, query: 'vision' } };
  const dom = { onboardKey: { value: 'old-key' }, onboardModelQuery: { value: 'vision' }, toast: { hidden: false }, shell: { hidden: false } };
  const panelCalls = [];
  const code = [
    'const usagePanel = { reset() {} };',
    'const resetModelSignature = () => {}, resetRecentSignature = () => {}, resetSubagentSignatures = () => {}, resetIntegrationModeSignature = () => {}, clearDisconnectConfirm = () => {}, refreshServiceStatus = () => {};',
    'const stateSync = { resetCapabilities() {} };',
    'const plusPanel = { resetAccountQuotas() {} };',
    sourceFunction('adoptLocationKey'),
    'return adoptLocationKey;',
  ].join('\n');
  const rotate = compileFixture('state', 'dom', 'window', 'sessionStorage', 'history', 'KEY_STORE', 'stopPolling', 'setHidden', 'showGate', 'loadProviders', 'loadState', 'startPolling', 'conversationsPanel', code)(
    state, dom, { location: { hash: '#key=new-session', pathname: '/', search: '' } },
    { setItem: () => {} }, { replaceState: () => {} }, 'panel-key', () => {}, () => {}, () => {}, () => {}, async () => true, () => {},
    { reset: () => panelCalls.push('reset') },
  );
  assert.equal(rotate(), true);
  assert.equal(state.key, 'new-session');
  assert.equal(state.onboard.query, '');
  assert.equal(dom.onboardModelQuery.value, '');
  assert.equal(dom.onboardKey.value, '');
  assert.deepEqual(panelCalls, ['reset'], 'the conversations page must drop its cached signature on a key switch');
  assert.equal(state.conversations.rowConfirm, null);
});

function rotatedKeyHarness(loadState, calls) {
  const state = { key: 'old-session', view: 'usage', onboard: { advanced: false, query: 'vision' } };
  const dom = { conn: {}, onboardKey: { value: 'old-key' }, onboardModelQuery: { value: 'vision' }, toast: { hidden: false }, shell: { hidden: false } };
  const usagePanel = { reset() { calls.push('reset'); }, show() { calls.push('show'); }, reload: async () => {} };
  const code = [
    'const resetModelSignature = () => {}, resetRecentSignature = () => {}, resetSubagentSignatures = () => {}, resetIntegrationModeSignature = () => {}, clearDisconnectConfirm = () => {}, refreshServiceStatus = () => {};',
    'const stateSync = { resetCapabilities() {} };',
    'const plusPanel = { resetAccountQuotas() {} };',
    sourceFunction('adoptLocationKey'),
    'return adoptLocationKey;',
  ].join('\n');
  return compileFixture('state', 'dom', 'window', 'sessionStorage', 'history', 'KEY_STORE', 'stopPolling', 'setHidden', 'showGate', 'loadProviders', 'loadState', 'startPolling', 'usagePanel', 'conversationsPanel', code)(
    state, dom, { location: { hash: '#key=new-session', pathname: '/', search: '' } },
    { setItem: () => {} }, { replaceState: () => {} }, 'panel-key',
    () => calls.push('stop'), () => {}, () => {}, () => {}, loadState, () => calls.push('start'), usagePanel,
    { reset() {} },
  );
}

test('adopting a rotated key clears usage before reading the new endpoint', async () => {
  const calls = [];
  const rotate = rotatedKeyHarness(async () => { calls.push('load'); return true; }, calls);
  assert.equal(rotate(), true);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(calls, ['reset', 'stop', 'load', 'show', 'start']);
});

test('a failed new endpoint read leaves usage cleared instead of showing old data', async () => {
  const calls = [];
  const rotate = rotatedKeyHarness(async () => { calls.push('load'); return false; }, calls);
  assert.equal(rotate(), true);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(calls, ['reset', 'stop', 'load']);
});

test('native search stays inside its single existing disclosure', () => {
  const nodes = {};
  const makeNode = (id = '') => ({
    id,
    children: [],
    parent: null,
    append(...children) {
      for (const child of children) {
        if (child.parent) child.parent.children.splice(child.parent.children.indexOf(child), 1);
        child.parent = this;
        this.children.push(child);
      }
    },
    before(child) {
      const index = this.parent.children.indexOf(this);
      this.parent.children.splice(index, 0, child);
      child.parent = this.parent;
    },
    insertBefore(child, reference) {
      const index = this.children.indexOf(reference);
      if (child.parent) child.parent.children.splice(child.parent.children.indexOf(child), 1);
      child.parent = this;
      if (index < 0) this.children.push(child);
      else this.children.splice(index, 0, child);
    },
  });
  for (const id of ['view-tools', 'view-maintenance', 'native-search-details', 'native-search-settings', 'svc-panel',
    'native-panel', 'update-panel', 'sa-diagnostics-body', 'ob-advanced-toggle']) nodes[id] = makeNode(id);
  nodes['view-maintenance'].append(nodes['ob-advanced-toggle']);
  nodes['native-search-settings'].append(nodes['svc-panel']);
  nodes['native-search-details'].append(nodes['native-search-settings']);
  nodes['view-tools'].append(nodes['native-search-details'], nodes['native-panel'], nodes['update-panel']);
  const document = { getElementById: id => nodes[id] || null, createElement: () => makeNode() };
  const code = [
    'const $ = id => document.getElementById(id);',
    growthFunction('relocate'), growthFunction('mountLegacy'), 'return mountLegacy;',
  ].join('\n');
  compileFixture('document', code)(document)();
  assert.equal(nodes['svc-panel'].parent, nodes['native-search-settings']);
  assert.deepEqual(nodes['view-tools'].children.map(node => node.id), ['native-search-details']);
  assert.equal(nodes['sa-diagnostics-body'].children[0].id, 'role-contract');
});

test('web provider selection shows the Tavily key field only when Tavily is chosen', () => {
  const elements = new Proxy({ 'web-provider': { value: '' } }, {
    get(target, id) { return target[id] ||= {}; },
  });
  const local = { webDraft: null, webResult: null };
  const code = growthFunction('renderWeb', '  ') + '\nreturn renderWeb;';
  const render = compileFixture('$', 'text', 'hidden', 'local', code)(
    id => elements[id],
    (id, value) => { elements[id].textContent = value; },
    (id, value) => { elements[id].hidden = value; },
    local,
  );
  const data = { webTools: { provider: 'official', keySet: false } };
  render(data);
  assert.equal(elements['web-provider'].value, 'official');
  assert.equal(elements['web-key-field'].hidden, true);
  local.webDraft = 'tavily';
  render(data);
  assert.equal(elements['web-provider'].value, 'tavily');
  assert.equal(elements['web-key-field'].hidden, false);
  assert.match(elements['web-key-state'].textContent, /Tavily Key 尚未保存/);
});

/* ---------- 阶段 2：视图合并与整组保存 ---------- */

function makeDomTree() {
  const byId = new Map();
  const makeNode = (id = '', tag = 'SECTION') => {
    const node = {
      id, tagName: tag, children: [], parent: null, open: false, hidden: false, focused: false,
      attributes: {}, scrolled: false,
      append(...nodes) {
        for (const child of nodes) {
          if (!child) continue;
          if (child.parent) child.parent.children.splice(child.parent.children.indexOf(child), 1);
          child.parent = this;
          this.children.push(child);
        }
      },
      remove() {
        if (this.parent) this.parent.children.splice(this.parent.children.indexOf(this), 1);
        this.parent = null;
        /* 真实 DOM 里被移除的节点不再能从 getElementById 取到。 */
        if (this.id && byId.get(this.id) === this) byId.delete(this.id);
      },
      querySelector(selector) {
        const tags = selector.split(',').map(part => part.trim().toUpperCase());
        const walk = node => {
          for (const child of node.children) {
            if (tags.includes(child.tagName)) return child;
            const found = walk(child);
            if (found) return found;
          }
          return null;
        };
        return walk(this);
      },
      closest(tag) {
        for (let node = this; node; node = node.parent) {
          if (node.tagName === tag.toUpperCase()) return node;
        }
        return null;
      },
      insertBefore(node, reference) {
        /* 与真实 DOM 一致：先把节点从原位置摘下来，再按参照物的新下标插入。 */
        if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1);
        node.parent = this;
        const index = reference ? this.children.indexOf(reference) : -1;
        if (index < 0) this.children.push(node);
        else this.children.splice(index, 0, node);
        return node;
      },
      scrollIntoView() { this.scrolled = true; },
      focus() { this.focused = true; },
      hasAttribute(name) { return Object.hasOwn(this.attributes, name); },
      setAttribute(name, value) { this.attributes[name] = value; },
    };
    Object.defineProperty(node, 'parentElement', { get() { return this.parent; } });
    Object.defineProperty(node, 'parentNode', { get() { return this.parent; } });
    if (id) byId.set(id, node);
    return node;
  };
  const document = {
    getElementById: id => byId.get(id) || null,
    createElement: () => makeNode('', 'DIV'),
  };
  return { byId, makeNode, document };
}

test('mountUsageRequests is idempotent and keeps one recent-requests table', () => {
  const { makeNode, document } = makeDomTree();
  const root = (id, tag) => makeNode(id, tag);
  const usagePane = root('usage-pane-requests');
  const recentSection = root('recent-section');
  const recentTable = root('recent-table', 'TABLE');
  recentSection.append(recentTable);
  const records = root('overview-records');
  records.append(recentSection);

  const code = [
    'const $ = id => document.getElementById(id);',
    sourceFunction('mountUsageRequests'),
    'return mountUsageRequests;',
  ].join('\n');
  const mount = compileFixture('document', code)(document);

  mount();
  mount();
  assert.deepEqual(usagePane.children.map(node => node.id), ['recent-section']);
  assert.equal(records.children.length, 0);
});

test('diagnostics export uses POST, reports the saved file path, and surfaces failures', async () => {
  const calls = [];
  const toasts = [];
  const state = { diagnosticsExporting: false, diagnosticsExportError: '', diagnosticsExportPath: '', data: {} };
  const code = [sourceFunction('exportDiagnostics'), 'return exportDiagnostics;'].join('\n');
  const make = (requestImpl) => compileFixture(
    'state', 'API', 'request', 'showToast', 'renderDiagnosticsExport', code,
  )(
    state, { diagnosticsExport: '/api/diagnostics/export' }, requestImpl,
    (message, tone) => toasts.push({ message, tone }), () => {},
  );
  const ok = make(async (path, options) => {
    calls.push([path, options]);
    return { ok: true, path: '/tmp/diagnostics/report-20261124.json', report: { schemaVersion: 1 } };
  });
  assert.equal(await ok(), true);
  assert.deepEqual(calls, [['/api/diagnostics/export', { method: 'POST', body: {} }]]);
  assert.equal(state.diagnosticsExportPath, '/tmp/diagnostics/report-20261124.json');
  assert.match(toasts.at(-1).message, /\/tmp\/diagnostics\/report-20261124\.json/);
  const missingPath = make(async () => ({ ok: true }));
  assert.equal(await missingPath(), false);
  assert.match(state.diagnosticsExportError, /未能生成导出文件路径/);
  const failing = make(async () => { throw new Error('boom'); });
  assert.equal(await failing(), false);
  assert.match(state.diagnosticsExportError, /^导出失败：boom/);
  assert.equal(state.diagnosticsExporting, false);
});

test('the model form keeps identity fields up front and folds context, output and efforts into the advanced drawer', () => {
  const form = htmlSource.slice(htmlSource.indexOf('id="model-form"'), htmlSource.indexOf('id="model-errors"'));
  const advanced = form.indexOf('id="model-advanced-details"');
  const advancedEnd = form.indexOf('</details>', advanced);
  assert.ok(advanced >= 0, 'missing model-advanced-details');
  assert.ok(advancedEnd > advanced, 'advanced drawer must close after its fields');
  assert.equal(form.includes('id="m-advanced"'), false, 'the old m-advanced wrapper is gone');
  for (const id of ['m-connection', 'm-upstream', 'm-name', 'm-tools', 'm-reasoning', 'm-vision', 'm-video',
    'm-budget-group', 'm-budget-1m', 'm-context', 'm-output', 'm-effort-field', 'm-default']) {
    const position = form.indexOf(`id="${id}"`);
    assert.ok(position >= 0, 'missing ' + id);
    assert.ok(position < advanced, id + ' must stay immediately accessible in the modal editor');
  }
  assert.equal(form.includes('id="m-budget-2m"'), false, '2M context shortcut button must not exist in v1.2');
  for (const id of ['m-pricing-field', 'm-failover-field']) {
    const position = form.indexOf(`id="${id}"`);
    assert.ok(position >= 0, 'missing ' + id);
    assert.ok(position > advanced && position < advancedEnd, id + ' must live inside the more-options disclosure');
  }
  assert.match(htmlSource, /<details[^>]*id="model-advanced-details"[^>]*>\s*<summary>/);
});

test('index.html lays out seven top-level tabs, two-tab models, three-tab settings, standalone enhancements/conversations and translation contract', () => {
  for (const id of ['nav-overview', 'nav-models', 'nav-enhancements', 'nav-conversations', 'nav-accounts', 'nav-usage', 'nav-maintenance']) {
    assert.ok(htmlSource.includes(`id="${id}"`), 'missing top tab ' + id);
  }
  const navOrder = ['nav-overview', 'nav-models', 'nav-enhancements', 'nav-conversations', 'nav-accounts', 'nav-usage', 'nav-maintenance']
    .map((id) => htmlSource.indexOf(`id="${id}"`));
  for (let i = 1; i < navOrder.length; i++) {
    assert.ok(navOrder[i - 1] < navOrder[i], 'masthead tabs must preserve fixed seven-entry order');
  }
  assert.equal(htmlSource.includes('id="nav-subagents"'), false, 'subagents stay in models');
  assert.match(htmlSource, /id="nav-models"[^>]*>[\s\S]{0,160}模型[\s\S]{0,80}id="nav-model-count"/);
  assert.match(htmlSource, /id="nav-enhancements"[^>]*>[\s\S]{0,160}增强[\s\S]{0,80}id="nav-enhancements-count"/);
  assert.match(htmlSource, /id="nav-maintenance"[^>]*>[\s\S]{0,160}id="nav-update-dot"/);
  assert.equal(htmlSource.includes('id="nav-work"'), false);
  assert.equal(htmlSource.includes('id="nav-extensions"'), false);
  assert.equal(htmlSource.includes('id="kimi-k3-setting"'), false, 'the manual K3 switch is gone');
  assert.ok(htmlSource.includes('id="native-troubleshoot"'));
  assert.ok(htmlSource.indexOf('id="native-troubleshoot"') < htmlSource.indexOf('id="native-sync"'));
  assert.ok(htmlSource.includes('id="view-enhancements"'));
  assert.ok(htmlSource.includes('id="view-conversations"'));
  assert.ok(htmlSource.includes('id="view-maintenance"'));
  assert.ok(htmlSource.includes('id="conv-list"'));
  assert.ok(htmlSource.includes('id="conv-migration-tip"'));
  assert.ok(htmlSource.includes('id="conv-batch"'));
  assert.ok(htmlSource.includes('id="conv-batch-clear"'));
  assert.ok(htmlSource.includes('id="conv-body-search-toggle"'));
  assert.ok(htmlSource.includes('id="conv-export-modal"'));
  assert.ok(htmlSource.includes('id="conv-rebind-modal"'));
  assert.ok(htmlSource.includes('id="whatsnew-backdrop"'));
  assert.ok(htmlSource.includes('id="backup-export-modal"'));
  assert.ok(htmlSource.includes('id="backup-import-modal"'));
  assert.ok(htmlSource.includes('id="diagnostics-modal"'));
  assert.ok(htmlSource.includes('id="update-banner"'));
  assert.ok(htmlSource.includes('id="update-banner-primary"'));
  assert.ok(htmlSource.includes('id="overview-switch-mode"'));
  assert.match(htmlSource, /<button[^>]*id="overview-details"[^>]*>/);
  assert.equal(source.includes('function mountWorkspace('), false);
  assert.equal(source.includes('.scrollIntoView('), false, 'production JS must scroll .main, never call scrollIntoView');
  const cssSource = readFileSync(new URL('./styles.css', import.meta.url), 'utf8');
  assert.equal(cssSource.includes('overflow: clip'), false, 'styles.css must avoid overflow: clip on root');
  assert.match(cssSource, /\.shell\s*\{[^}]*position:\s*fixed;[^}]*inset:\s*0;/);
  for (const id of ['models-tab-providers', 'models-tab-subagents', 'models-pane-providers', 'models-pane-subagents',
    'settings-tab-connection', 'settings-tab-data', 'settings-tab-updates',
    'settings-pane-connection', 'settings-pane-data', 'settings-pane-updates']) {
    assert.ok(htmlSource.includes(`id="${id}"`), 'missing v1.2 subtab element: ' + id);
  }
  const modelsIdx = htmlSource.indexOf('id="view-models"');
  const enhIdx = htmlSource.indexOf('id="view-enhancements"');
  const convIdx = htmlSource.indexOf('id="view-conversations"');
  const accountsIdx = htmlSource.indexOf('id="view-accounts"');
  const maintenanceIdx = htmlSource.indexOf('id="view-maintenance"');
  const modelsSlice = htmlSource.slice(modelsIdx, enhIdx);
  assert.ok(modelsSlice.includes('id="connections-panel"'));
  assert.ok(modelsSlice.includes('id="catalog-panel"'));
  assert.ok(modelsSlice.includes('id="restart-panel"'));
  assert.match(modelsSlice, /id="restart-panel"[^>]*hidden/);
  assert.equal(modelsSlice.includes('id="sa-runtime-panel"'), false, 'subagent runtime card is merged into sa-target-panel');
  assert.ok(modelsSlice.includes('id="sa-status-strip"'));
  assert.ok(modelsSlice.includes('id="sa-diagnostics-body"'));
  assert.ok(modelsSlice.indexOf('id="connections-panel"') < modelsSlice.indexOf('id="catalog-panel"'),
    'service connections come first, the enabled catalog follows');
  assert.ok(modelsSlice.indexOf('id="catalog-panel"') < modelsSlice.indexOf('id="model-table"'));
  const convSlice = htmlSource.slice(convIdx, accountsIdx);
  assert.ok(convSlice.includes('id="conversations-panel"'));
  assert.ok(convSlice.includes('id="conv-list"'));
  assert.ok(convSlice.includes('id="conv-migration-tip"'));
  assert.match(convSlice, /class="conv-batchbar" id="conv-batch"[^>]*hidden/);
  const maintenanceSlice = htmlSource.slice(maintenanceIdx);
  assert.ok(maintenanceSlice.includes('id="native-panel"'));
  assert.equal(maintenanceSlice.includes('id="conversations-panel"'), false, 'conversations moved to its own top-level view');
  assert.ok(htmlSource.includes('id="tr-body"'));
  assert.equal(htmlSource.includes('id="tr-keyenv"'), false, 'tr-keyenv must be removed');
  assert.ok(htmlSource.includes('id="tr-restart-enable"'));
  assert.ok(htmlSource.includes('id="tr-save-row"'));
  assert.match(htmlSource, /<details[^>]*id="tr-preview-box"/);
  assert.match(htmlSource, /id="tr-custom-details"><summary>自定义接口参数与密钥<\/summary>/);
  assert.equal(htmlSource.includes('id="mcp-panel"'), false, 'dead legacy mcp-panel removed in v1.2');

  const form = htmlSource.slice(htmlSource.indexOf('id="model-form"'), htmlSource.indexOf('id="model-errors"'));
  const advanced = form.indexOf('id="model-advanced-details"');
  assert.ok(advanced >= 0, 'missing model-advanced-details');
  assert.match(form.slice(advanced, form.indexOf('</summary>', advanced)), /更多选项（接口格式、参考单价、备用服务商）/);
  for (const id of ['m-name', 'm-connection', 'm-candidates', 'm-upstream', 'm-tools', 'm-reasoning', 'm-vision', 'm-video',
    'm-budget-128', 'm-budget-1m', 'm-context', 'm-output', 'm-effort-field', 'm-default']) {
    const position = form.indexOf(`id="${id}"`);
    assert.ok(position >= 0, 'missing ' + id);
    assert.ok(position < advanced, id + ' must stay immediately accessible in the modal editor');
  }
  assert.equal(form.includes('id="m-budget-2m"'), false, '2M shortcut button removed in v1.2');
  for (const id of ['m-price-input', 'm-failover-rows']) {
    const position = form.indexOf(`id="${id}"`);
    assert.ok(position >= 0, 'missing ' + id);
    assert.ok(position > advanced, id + ' belongs to the more-options disclosure');
  }
  for (const id of ['m-id', 'm-protocol-group']) {
    assert.equal(form.includes(`id="${id}"`), false, id + ' must not expose the local route id or a per-model protocol switch');
  }
  assert.match(htmlSource, /<th scope="col">模型<\/th>/);
  assert.match(htmlSource, /<th scope="col" class="col-route">[^<]+<\/th>/);
  assert.equal(htmlSource.includes('<th scope="col">模型 ID</th>'), false);
  assert.match(htmlSource, /id="model-body"/);
  // v1.2 contracts: 2 skins only (kimi + classic), 3 settings subtabs, context policy presets, Cmd+K palette, gateway copy row.
  assert.ok(htmlSource.includes('data-skin-choice="kimi"'));
  assert.ok(htmlSource.includes('data-skin-choice="classic"'));
  assert.equal(htmlSource.includes('data-skin-choice="graphite"'), false);
  assert.ok(htmlSource.includes('id="settings-tab-data"'));
  assert.ok(htmlSource.includes('id="settings-gw-url"'));
  assert.ok(htmlSource.includes('id="context-policy-panel"'));
  assert.ok(htmlSource.includes('id="cmdk-backdrop"'));
  assert.ok(htmlSource.includes('id="native-restore-btn"'));
  assert.ok(htmlSource.includes('id="workspace-recover"'));
});

test('overhaul VM: disconnected state surfaces recover-integration and healthy unmanaged avoids restart alarm', () => {
  const disconnected = integration.overviewState({
    integrationMode: 'gateway',
    models: [{ id: 'conn/gpt-4o' }],
    integration: { state: 'disabled', reason: 'disconnected', imported: false },
    operation: { action: 'disconnect-models', state: 'removed' },
  });
  assert.equal(disconnected.code, 'restored');
  assert.equal(disconnected.launch, 'recover-integration');
  assert.match(disconnected.launchLabel, /恢复接入/);

  const healthyUnmanaged = integration.overviewState({
    integrationMode: 'gateway',
    models: [{ id: 'conn/gpt-4o' }],
    kimiProcess: { running: true },
    integration: {
      state: 'ready', applied: true, imported: true,
      desktop: { managed: false },
      autoSync: { state: 'idle', pending: false },
    },
  });
  assert.equal(healthyUnmanaged.code, 'ready');
  assert.equal(healthyUnmanaged.tone, 'ok');
  assert.equal(healthyUnmanaged.launch, 'open-work');
  assert.match(healthyUnmanaged.word, /第三方模型正常/);
});

test('overhaul model capabilities: 1M max preset (no 2M shortcut) and manual numeric context + video modality round-trip cleanly', () => {
  assert.equal(core.BUDGET_PRESETS.some((p) => p.id === '2m'), false, '2M shortcut preset must not exist in v1.2');
  assert.ok(core.BUDGET_PRESETS.some((p) => p.id === '1m' && p.tokens === 1048576));
  assert.ok(core.BUDGET_PRESETS.some((p) => p.id === '128k' && p.tokens === 131072));
  assert.equal(form.hasVideoModality(['text', 'image', 'video']), true);
  assert.equal(form.hasVideoModality(['text', 'image']), false);
  const built = form.buildOnboardModelRecord({
    connectionId: 'conn',
    upstreamModelId: 'gemini-2.5-pro',
    protocol: 'responses',
    contextWindow: 1500000,
    tools: true,
    reasoning: true,
    vision: true,
    video: true,
  }, { existing: null, routeIdFn: (c, u) => `${c}/${u}` });
  assert.deepEqual(built.inputModalities, ['text', 'image', 'video']);
  assert.equal(built.contextWindow, 1500000);
});

test('computeOverviewIssue prioritizes gateway, connection apply, integration and recent failures', () => {
  const gateway = { state: 'running' };
  const parse = row => row.msg || row.error || '';
  const apply = { tone: 'warn', word: '需要系统授权读取密钥', note: '请授权后再试', credential: true };
  const restart = { integration: { nativeImport: { state: 'requires-restart' } }, integrationMode: 'direct' };
  const metrics = { recent: [{ model: 'deepseek/r1', status: 401, error: 'upstream_unauthorized', msg: '密钥无效' }] };
  const compute = (data, options) => integration.computeOverviewIssue({ gateway, ...data }, { requestErrorText: parse, ...options });
  assert.equal(compute({ gateway: { state: 'stopped' }, ...restart, metrics }, { apply }).action.section, 'service-troubleshoot');
  assert.equal(compute({ ...restart, metrics }, { apply }).action.section, 'restart-panel');
  assert.equal(compute({ ...restart, metrics }).action.action, 'restart-kimi');
  const readyState = { models: [{ id: 'm1' }], integration: { state: 'ready', applied: true, adopted: true, readback: {} } };
  const failed = compute({ ...readyState, metrics });
  assert.equal(failed.tone, 'bad');
  assert.match(failed.note, /deepseek\/r1：密钥无效/);
  assert.equal(compute({ ...readyState, metrics: { recent: [{ model: 'm', status: 200 }] } }).action, null);
});

test('section links activate parent subtab and open collapsed ancestors while scrolling only .main', () => {
  const { makeNode, document } = makeDomTree();
  const main = makeNode('main', 'MAIN');
  main.scrollTop = 10;
  main.getBoundingClientRect = () => ({ top: 60 });
  const pane = makeNode('settings-pane-extensions', 'DIV');
  pane.dataset = { subtabGroup: 'maintenance', subtabPane: 'extensions' };
  const details = makeNode('mcp-details', 'DETAILS');
  const panel = makeNode('mcp-panel');
  panel.getBoundingClientRect = () => ({ top: 260 });
  const heading = makeNode('mcp-heading', 'H2');
  panel.append(heading);
  details.append(panel);
  pane.append(details);
  const view = makeNode('view-maintenance');
  view.append(pane);
  const subtabsActivated = [];
  const code = [
    'const $ = id => document.getElementById(id);',
    'const setSubtab = (group, tab) => subtabsActivated.push([group, tab]);',
    sourceFunction('scrollMainToElement'),
    sourceFunction('revealWorkspaceSection'),
    'return revealWorkspaceSection;',
  ].join('\n');
  const reveal = compileFixture('document', 'subtabsActivated', code)(document, subtabsActivated);
  assert.equal(details.open, false);
  const target = reveal('mcp-panel');
  assert.equal(target, panel);
  assert.deepEqual(subtabsActivated, [['maintenance', 'extensions']]);
  assert.equal(details.open, true);
  assert.equal(panel.scrolled, false, 'must never call scrollIntoView');
  assert.equal(main.scrollTop, 194);
  assert.equal(heading.focused, true);
  assert.equal(heading.attributes.tabindex, '-1');
});

function makeSaveEnv({ applySucceeds = true } = {}) {
  const calls = [];
  const state = {
    key: 'session', stateReadEpoch: 0, modelsSaving: false, lastSync: 0,
    data: { revision: 'rev-1', configuration: { state: 'ready' }, models: [], connections: { saved: [], restartRequired: false } },
    editor: { baseRevision: 'rev-1' },
    conns: {
      editing: { draft: { id: 'draft-conn', name: '草稿连接', baseURL: 'https://api.example.com/v1', protocols: ['chat'] }, errors: [] },
      draft: [{ id: 'saved-conn', name: '已保存', baseURL: 'https://saved.example.com/v1', protocols: ['chat'] }],
    },
  };
  const dom = {};
  const code = [
    sourceFunction('saveCatalogue'),
    sourceFunction('connectionPayload'),
    sourceFunction('protocolList'),
    sourceFunction('connectionProtocol'),
    ...['connectionRowsOf', 'connectionDraftRow', 'connectionDraftFrom',
      'connectionsSignature', 'savedConnectionsSignature'].map(sourceFunction),

    'const configReady = data => data.configuration?.state === "ready";',
    'const applyConnectionEditor = () => {',
    '  if (!applySucceeds) { state.conns.editing.errors = ["草稿无效"]; return; }',
    '  state.conns.draft = [...state.conns.draft, {...state.conns.editing.draft}];',
    '  state.conns.editing = null;',
    '};',
    'const showToast = (message, tone) => calls.push({ message, tone });',
    'const renderEditor = () => {};',
    'const renderModels = () => {};',
    'const renderActions = () => {};',
    'const adoptState = next => { state.data = next; };',
    'const renderAll = () => {};',
    'const handleSaveFailure = async error => calls.push({ message: error.message, tone: "error" });',
    'return saveCatalogue;',
  ].join('\n');
  const save = compileFixture('state', 'dom', 'API', 'request', 'calls', 'applySucceeds', code)(
    state, dom, { workspace: '/api/workspace' },
    async (path, options) => { calls.push({ path, body: options.body }); return { state: { ...state.data, revision: 'rev-2' } }; },
    calls, applySucceeds,
  );
  return { save, state, calls };
}

test('saving a model aborts when the connection drawer still has an invalid draft', async () => {
  const env = makeSaveEnv({ applySucceeds: false });
  const ok = await env.save([{ id: 'model-a' }]);
  assert.equal(ok, false);
  assert.equal(env.calls.some(call => call.path), false);
  assert.equal(env.state.conns.editing.errors.length, 1);
  assert.match(env.calls.at(-1).message, /服务商的编辑表单/);
});

test('saving a model folds a valid connection draft into the same transaction', async () => {
  const env = makeSaveEnv({ applySucceeds: true });
  const ok = await env.save([{ id: 'model-a' }]);
  assert.equal(ok, true);
  const request = env.calls.find(call => call.path === '/api/workspace');
  assert.equal(request.body.revision, 'rev-1');
  assert.deepEqual(request.body.models, [{ id: 'model-a' }]);
  assert.deepEqual(request.body.connections.map(row => row.id), ['saved-conn', 'draft-conn']);
});

/* 模型保存会把连接草稿整组提交，返回状态里的连接就是已提交的基线。
   这里用真实的 adoptState 与连接辅助函数，只替掉渲染、请求等外围依赖：
   旧实现让 adoptState 走「脏草稿」分支，把 base/baseRevision 留在提交前，
   界面继续显示「草稿尚未保存」，下一次连接保存还带旧 revision。 */
function makeCatalogueSaveEnv(serverStates, { onRequest = null } = {}) {
  const calls = [];
  const state = {
    key: 'session', stateReadEpoch: 0, stateReadSeq: 0, modelsSaving: false, connsSaving: false, lastSync: 0,
    data: {
      revision: 'rev-1', configuration: { state: 'ready' },
      models: [{ id: 'glm/chat/glm-5.3', connectionId: 'glm', protocol: 'chat', name: 'GLM-5.3 Flash' }],
      connections: {
        saved: [
          { id: 'glm', name: 'GLM 官方', baseURL: 'https://open.bigmodel.cn/api/paas/v4', protocols: ['chat'], apiKeySet: true },
          { id: 'ds', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true },
        ],
        restartRequired: false,
      },
    },
    editor: { baseRevision: 'rev-1' },
    draft: null, draftDirty: false, draftBaseEntity: null, draftBaseRevision: null,
    conns: { base: null, baseRevision: null, baseEntity: null, dirty: false, editing: null, draft: null, errors: [] },
    dirtyViews: new Set(),
    services: { base: null, dirty: false, saving: false, searchKey: '', fetchKey: '' },
  };
  const dom = {};
  const code = [
    ...['saveCatalogue', 'saveConnections', 'connectionPayload', 'connectionDraftFrom',
      'connectionDraftRow', 'connectionRowsOf', 'connectionsSignature', 'protocolList',
      'connectionProtocol',
      'findConnection', 'connectionLabel', 'protocolLabel',
      'savedConnectionsSignature', 'connectionsDirty', 'adoptState'].map(sourceFunction),
    'const configReady = data => data.configuration?.state === "ready";',
    "const draftFromSaved = () => ({ mode: 'inherit', model: null, effort: null, models: [] });",
    'const recomputeDraftDirty = () => {};',
    'const onboardTouched = () => true;',
    'const fillOnboardForm = () => {};',
    'const searchAvailable = () => false;',
    'const settlePending = () => {};',
    'const stateSync = { notifySnapshot() {} };',
    'const setConnErrors = errors => { state.conns.errors = errors; };',
    'const renderConnections = () => {};',
    'const renderConnectionsDiff = () => {};',
    'const renderAll = () => {};',
    'const renderEditor = () => {};',
    'const renderModels = () => {};',
    'const renderActions = () => {};',
    'const showToast = (message, tone) => calls.push({ message, tone });',
    'const handleSaveFailure = async error => calls.push({ message: error.message, tone: "error" });',
    'return { saveCatalogue, saveConnections, adoptState, connectionDraftFrom, savedConnectionsSignature };',
  ].join('\n');
  const api = compileFixture('state', 'dom', 'API', 'request', 'calls', code)(
    state, dom, { workspace: '/api/workspace' },
    async (path, options) => {
      calls.push({ path, body: options.body });
      if (onRequest) onRequest(state);
      return { state: serverStates[Math.min(calls.filter(call => call.path).length - 1, serverStates.length - 1)] };
    },
    calls,
  );
  return { ...api, state, calls };
}

test('a model save adopts the committed connection baseline instead of keeping the draft dirty', async () => {
  const committed = {
    revision: 'rev-2', configuration: { state: 'ready' },
    models: [{ id: 'glm/chat/glm-5.3', connectionId: 'glm', protocol: 'chat', name: 'GLM 新名' }],
    connections: {
      saved: [
        { id: 'glm', name: 'GLM 新名', baseURL: 'https://open.bigmodel.cn/api/paas/v4', protocols: ['chat'], apiKeySet: true },
        { id: 'ds', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true },
      ],
      restartRequired: true,
    },
  };
  const later = { ...committed, revision: 'rev-3' };
  const env = makeCatalogueSaveEnv([committed, later]);
  env.adoptState(env.state.data, { initial: true });
  assert.equal(env.state.conns.baseRevision, 'rev-1');

  /* 连接编辑器改过 name 并已并入草稿：草稿与已保存值不一致。 */
  env.state.conns.draft = env.state.conns.draft.map(row => (row.id === 'glm' ? { ...row, name: 'GLM 新名' } : row));
  env.state.conns.dirty = true;

  const ok = await env.saveCatalogue([{ id: 'glm/chat/glm-5.3', connectionId: 'glm', protocol: 'chat', name: 'GLM 新名' }]);
  assert.equal(ok, true);
  const sent = env.calls.find(call => call.path === '/api/workspace');
  assert.equal(sent.body.revision, 'rev-1');
  assert.equal(sent.body.connections.find(row => row.id === 'glm').name, 'GLM 新名');

  assert.equal(env.state.conns.dirty, false);
  assert.equal(env.state.conns.baseRevision, 'rev-2');
  assert.equal(env.state.conns.base, env.savedConnectionsSignature(committed));
  assert.deepEqual(env.state.conns.draft, env.connectionDraftFrom(committed));

  /* 紧接着再改一条连接：提交必须带服务端最新 revision，失败时不带旧值。 */
  env.state.conns.draft = env.state.conns.draft.map(row => (row.id === 'ds' ? { ...row, name: 'DeepSeek 新名' } : row));
  await env.saveConnections();
  const second = env.calls.filter(call => call.path === '/api/workspace').at(-1);
  assert.equal(second.body.revision, 'rev-2');
});

test('a connection protocol change is submitted and leaves legacy rows alone', async () => {
  const committed = {
    revision: 'rev-2', configuration: { state: 'ready' },
    models: [{ id: 'glm/resp-glm-5.3', connectionId: 'glm', protocol: 'responses', name: 'GLM-5.3 Flash' }],
    connections: { saved: [
      { id: 'glm', name: 'GLM 官方', baseURL: 'https://open.bigmodel.cn/api/paas/v4', protocols: ['chat'], apiKeySet: true },
      { id: 'ds', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat', 'responses'], apiKeySet: true },
    ] },
  };
  const env = makeCatalogueSaveEnv([committed]);
  env.adoptState(committed, { initial: true });
  env.state.conns.draft = env.state.conns.draft.map((row) => (row.id === 'glm' ? { ...row, protocols: ['responses'] } : row));
  await env.saveConnections();
  const sent = env.calls.find((call) => call.path === '/api/workspace');
  assert.ok(sent, 'a protocol change is a normal save');
  assert.deepEqual(sent.body.connections.find((row) => row.id === 'glm').protocols, ['responses']);
  assert.equal(Object.hasOwn(sent.body.connections.find((row) => row.id === 'ds'), 'protocols'), false);
  /* 已有模型行保持原 ID 与原协议，不随连接换协议改写。 */
  assert.deepEqual(sent.body.models, committed.models);
});

test('a stale model save reply leaves the connection draft untouched', async () => {
  const committed = {
    revision: 'rev-2', configuration: { state: 'ready' }, models: [],
    connections: { saved: [{ id: 'glm', name: 'GLM 新名', baseURL: 'https://open.bigmodel.cn/api/paas/v4', protocols: ['chat'] }] },
  };
  const env = makeCatalogueSaveEnv([committed], { onRequest: (state) => { state.key = 'other-session'; } });
  env.adoptState(env.state.data, { initial: true });
  const baseBefore = env.state.conns.base;
  env.state.conns.draft = env.state.conns.draft.map(row => (row.id === 'glm' ? { ...row, name: '本地未保存' } : row));

  const ok = await env.saveCatalogue([{ id: 'glm/chat/glm-5.3', connectionId: 'glm', protocol: 'chat', name: 'GLM 新名' }]);
  assert.notEqual(ok, true);
  assert.equal(env.state.conns.baseRevision, 'rev-1');
  assert.equal(env.state.conns.base, baseBefore);
  assert.equal(env.state.conns.draft.find(row => row.id === 'glm').name, '本地未保存');
  assert.equal(env.state.data.revision, 'rev-1');
});

/* --- pricing and failover survive every save path ------------------------- */

/* buildModel 是模型行唯一的构造函数。定价与备用连接必须能从草稿一路带到
   提交的目录，否则「改个名字」就会把用户的定价与故障转移配置清空。 */
function makeModelDraft() {
  const code = [
    'const CONNECTION_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;',
    "const PRICE_FIELDS = ['inputPerMillion', 'outputPerMillion', 'cachedInputPerMillion', 'cacheWritePerMillion'];",
    'const EFFORT_PATTERN = /^[a-z][a-z0-9_-]{0,31}$/;',
    'const MAX_EFFORTS = 12;',
    ...['hasVision', 'parseEfforts', 'metadataSourceOf',
      'priceDraftFrom', 'failoverDraftFrom', 'buildPrice', 'buildFailover',
      'MODEL_DIFF_FIELDS', 'MODEL_PATCH_KEYS', 'buildModel', 'canonicalPrice', 'canonicalFailover', 'canonicalModel'].map(sourceFunction),
    'return { buildModel, canonicalModel, priceDraftFrom, failoverDraftFrom };',
  ].join('\n');
  return compileFixture(code)();
}

/* 定价与备用连接有两条保存路径，两条都必须保住它们：

   1. 编辑器保存已有模型：未改动的字段不进提交行，由 core.MergeModels 按
      originalId 合并保留；改动过的字段随行提交，清空则显式提交 null 删除。
   2. 向导重存同一条模型：行是重建的，mergeOnboardModels 负责带回。

   只要有一条路径漏掉，改个名字就会把用户的定价与故障转移配置清空。 */
test('an untouched price is left out so the server merge keeps it', () => {
  const { buildModel } = makeModelDraft();
  const base = {
    id: 'conn/resp/model-a', protocol: 'responses', contextWindow: 200000,
    connectionId: 'conn', pricing: { inputPerMillion: 0.5, outputPerMillion: 1.5 },
    failover: [{ connectionId: 'backup' }],
  };
  // 只改名字：草稿只带改名，定价与备用连接保持原值。
  const draft = {
    id: base.id, name: '新名字', context: '200000', output: '', tools: undefined,
    reasoning: false, vision: false, efforts: [], defaultEffort: '',
    connectionId: 'conn', upstreamModelId: '', upstreamProtocol: '',
    contextLimit: '', metadataSource: null,
    pricing: { inputPerMillion: '0.5', outputPerMillion: '1.5', cachedInputPerMillion: '', cacheWritePerMillion: '' },
    failover: [{ connectionId: 'backup', upstreamModelId: '', upstreamProtocol: '' }],
    baseEntity: base, touched: new Set(['name']),
  };
  const { model, errors } = buildModel(draft);
  assert.deepEqual(errors, []);
  // 值没变，因此不进提交行：服务端合并时原值仍在。
  assert.equal('pricing' in model, false);
  assert.equal('failover' in model, false);
  assert.deepEqual(model.name, '新名字');
});

test('a changed price and standby list are submitted with the row', () => {
  const { buildModel } = makeModelDraft();
  const base = {
    id: 'conn/resp/model-a', protocol: 'responses', contextWindow: 200000,
    connectionId: 'conn', pricing: { inputPerMillion: 0.5, outputPerMillion: 1.5 }, failover: [],
  };
  const draft = {
    id: base.id, name: '', context: '200000', output: '', tools: undefined,
    reasoning: false, vision: false, efforts: [], defaultEffort: '',
    connectionId: 'conn', upstreamModelId: '', upstreamProtocol: '',
    contextLimit: '', metadataSource: null,
    pricing: { inputPerMillion: '2', outputPerMillion: '6', cachedInputPerMillion: '0.5', cacheWritePerMillion: '' },
    failover: [{ connectionId: 'backup', upstreamModelId: 'backup-model', upstreamProtocol: 'anthropic' }],
    baseEntity: base, touched: new Set(),
  };
  const { model, errors } = buildModel(draft);
  assert.deepEqual(errors, []);
  assert.deepEqual(model.pricing, { inputPerMillion: 2, outputPerMillion: 6, cachedInputPerMillion: 0.5 });
  assert.deepEqual(model.failover, [{ connectionId: 'backup', upstreamModelId: 'backup-model', upstreamProtocol: 'anthropic' }]);
});

test('clearing a price submits null so the stored price is removed', () => {
  const { buildModel } = makeModelDraft();
  const base = {
    id: 'conn/resp/model-a', protocol: 'responses', contextWindow: 200000,
    connectionId: 'conn', pricing: { inputPerMillion: 0.5, outputPerMillion: 1.5 }, failover: [],
  };
  const draft = {
    id: base.id, name: '', context: '200000', output: '', tools: undefined,
    reasoning: false, vision: false, efforts: [], defaultEffort: '',
    connectionId: 'conn', upstreamModelId: '', upstreamProtocol: '',
    contextLimit: '', metadataSource: null,
    pricing: { inputPerMillion: '', outputPerMillion: '', cachedInputPerMillion: '', cacheWritePerMillion: '' },
    failover: [], baseEntity: base, touched: new Set(),
  };
  const { model, errors } = buildModel(draft);
  assert.deepEqual(errors, []);
  assert.equal(model.pricing, null);
  assert.equal(Object.hasOwn(model, 'failover'), false);
  draft.baseEntity = { ...base, failover: [{ connectionId: 'backup' }] };
  assert.equal(buildModel(draft).model.failover, null);
});

test('a price with only one side is refused rather than half-priced', () => {
  const { buildModel } = makeModelDraft();
  const draft = {
    id: 'conn/resp/model-a', name: '', context: '200000', output: '', tools: undefined,
    reasoning: false, vision: false, efforts: [], defaultEffort: '', connectionId: 'conn',
    upstreamModelId: '', upstreamProtocol: '', contextLimit: '', metadataSource: null,
    pricing: { inputPerMillion: '1', outputPerMillion: '', cachedInputPerMillion: '', cacheWritePerMillion: '' },
    failover: [], baseEntity: null, touched: new Set(),
  };
  const { errors } = buildModel(draft);
  assert.equal(errors.some(text => text.includes('同时填写输入与输出')), true);
});

test('a standby cannot duplicate the primary connection or exceed the limit', () => {
  const { buildModel } = makeModelDraft();
  const make = failover => ({
    id: 'conn/resp/model-a', name: '', context: '200000', output: '', tools: undefined,
    reasoning: false, vision: false, efforts: [], defaultEffort: '', connectionId: 'conn', protocol: 'responses',
    upstreamModelId: '', upstreamProtocol: '', contextLimit: '', metadataSource: null,
    pricing: null, failover, baseEntity: null, touched: new Set(),
  });
  const same = buildModel(make([{ connectionId: 'conn', upstreamModelId: '' }]));
  assert.equal(same.errors.some(text => text.includes('不能与主服务商相同')), true);

  const many = buildModel(make(Array.from({ length: 9 }, (_, index) => ({ connectionId: 'backup' + index }))));
  assert.equal(many.errors.some(text => text.includes('最多添加 8 条')), true);

  const duplicates = buildModel(make([{ connectionId: 'backup' }, { connectionId: 'backup' }]));
  assert.deepEqual(duplicates.errors, []);
  assert.equal(duplicates.model.failover.length, 1);
});

/* 向导保存只重新声明连接与模型能力，不该顺手清掉用户自己的定价。 */
test('the add-a-provider wizard keeps existing pricing and failover', () => {
  const code = [sourceFunction('mergeOnboardModels'), 'return mergeOnboardModels;'].join('\n');
  const merge = compileFixture(code)();
  const existing = [{
    id: 'conn/resp/model-a', connectionId: 'conn', contextWindow: 200000,
    pricing: { inputPerMillion: 2, outputPerMillion: 4 },
    failover: [{ connectionId: 'backup' }],
  }];
  const built = [{ id: 'conn/resp/model-a', connectionId: 'conn', contextWindow: 200000, reasoning: true }];
  const merged = merge(existing, built, 'conn');
  assert.deepEqual(merged[0].pricing, { inputPerMillion: 2, outputPerMillion: 4 });
  assert.deepEqual(merged[0].failover, [{ connectionId: 'backup' }]);
  assert.equal(merged[0].reasoning, true);
});

test('renderFailoverRows keeps the active input node and focus across re-renders', () => {
  const replaceCalls = [];
  const doc = { activeElement: null };
  function makeNode(tag) {
    const node = {
      tagName: tag.toUpperCase(),
      className: '',
      dataset: {},
      attributes: {},
      children: [],
      parentNode: null,
      value: '',
      disabled: false,
      textContent: '',
      selectionStart: 0,
      selectionEnd: 0,
      setAttribute(name, value) { this.attributes[name] = String(value); },
      append(...items) {
        for (const item of items) {
          item.parentNode = this;
          this.children.push(item);
        }
      },
      replaceChildren(...items) {
        if (this === container) replaceCalls.push(items.length);
        for (const old of this.children) old.parentNode = null;
        this.children = [];
        this.append(...items);
      },
      contains(target) {
        for (let cur = target; cur; cur = cur.parentNode) if (cur === this) return true;
        return false;
      },
      closest(selector) {
        const match = /^\[data-failover-index\]$/.test(selector)
          ? (n) => n.dataset && n.dataset.failoverIndex !== undefined
          : () => false;
        for (let cur = this; cur; cur = cur.parentNode) if (match(cur)) return cur;
        return null;
      },
      querySelector(selector) {
        const field = selector.match(/^\[data-failover-field="([^"]+)"\]$/)?.[1];
        const remove = selector === '[data-failover-remove]';
        const indexMatch = selector.match(/^\[data-failover-index="([^"]+)"\]\s+\[data-failover-field="([^"]+)"\]$/);
        if (indexMatch) {
          const row = this.children.find((child) => child.dataset?.failoverIndex === indexMatch[1]);
          return row ? row.querySelector(`[data-failover-field="${indexMatch[2]}"]`) : null;
        }
        const walk = (root) => {
          for (const child of root.children) {
            if (field && child.dataset?.failoverField === field) return child;
            if (remove && child.dataset?.failoverRemove !== undefined) return child;
            const nested = walk(child);
            if (nested) return nested;
          }
          return null;
        };
        return walk(this);
      },
      focus() { doc.activeElement = this; },
      setSelectionRange(start, end) { this.selectionStart = start; this.selectionEnd = end; },
    };
    return node;
  }
  doc.createElement = makeNode;
  doc.createElementNS = (_ns, tag) => makeNode(tag);

  const container = makeNode('div');
  const countNode = makeNode('span');
  const addButton = makeNode('button');
  const state = {
    modelsSaving: false,
    data: {
      connections: {
        saved: [
          { id: 'primary', name: '主连接' },
          { id: 'backup', name: '备用连接' },
          { id: 'third', name: '第三连接' },
        ],
      },
    },
  };
  const dom = { mFailoverRows: container, mFailoverCount: countNode, mFailoverAdd: addButton };
  const render = compileFixture('document', 'state', 'dom', `
    ${sourceFunction('connectionRowsOf')}
    ${sourceFunction('iconUse')}
    ${sourceFunction('renderFailoverRows')}
    return renderFailoverRows;
  `)(doc, state, dom);

  const editor = {
    draft: {
      connectionId: 'primary',
      failover: [{ connectionId: 'backup', upstreamModelId: '', upstreamProtocol: '' }],
    },
  };
  render(editor);
  assert.equal(replaceCalls.length, 1);

  const firstInput = container.querySelector('[data-failover-field="upstreamModelId"]');
  assert.notEqual(firstInput, null);
  firstInput.focus();
  firstInput.value = 'l';
  firstInput.setSelectionRange(1, 1);
  editor.draft.failover[0].upstreamModelId = 'l';

  render(editor);
  assert.equal(replaceCalls.length, 1);
  assert.equal(container.querySelector('[data-failover-field="upstreamModelId"]'), firstInput);
  assert.equal(doc.activeElement, firstInput);
  assert.equal(firstInput.value, 'l');

  /* 结构变化（增删行或主连接切换）必须重建行，并在同槽位存在时恢复焦点与光标。 */
  editor.draft.failover.push({ connectionId: '', upstreamModelId: '', upstreamProtocol: '' });
  render(editor);
  assert.equal(replaceCalls.length, 2);
  const rebuiltInput = container.querySelector('[data-failover-index="0"] [data-failover-field="upstreamModelId"]');
  assert.equal(doc.activeElement, rebuiltInput);
  assert.equal(rebuiltInput.selectionStart, 1);
  assert.equal(rebuiltInput.selectionEnd, 1);
  assert.equal(countNode.textContent, '2 / 8');
});

test('an untouched model stays clean with reordered metadata and an empty standby list', () => {
  const { buildModel, canonicalModel } = makeModelDraft();
  const base = {
    id: 'conn/resp/model-a', protocol: 'responses', contextWindow: 200000,
    connectionId: 'conn', metadataSource: { checkedAt: '2026-11-16', kind: 'discovery' },
    failover: [],
  };
  const draft = {
    id: base.id, name: '', context: '200000', output: '', tools: undefined,
    reasoning: false, vision: false, efforts: [], defaultEffort: '',
    connectionId: 'conn', upstreamModelId: '', upstreamProtocol: '',
    contextLimit: '', metadataSource: base.metadataSource,
    pricing: {}, failover: [], baseEntity: base, touched: new Set(),
  };
  const built = buildModel(draft);
  assert.equal(canonicalModel(built.candidate), canonicalModel(base));
  assert.deepEqual(built.touched, []);
  assert.equal(Object.hasOwn(built.model, 'metadataSource'), false);
  assert.equal(Object.hasOwn(built.model, 'failover'), false);
  assert.equal(canonicalModel({ ...base, failover: undefined }), canonicalModel(base));

  draft.metadataSource = { kind: 'manual', checkedAt: '2026-11-17' };
  draft.failover = [{ connectionId: 'backup' }];
  const changed = buildModel(draft);
  assert.deepEqual(changed.touched, ['failover', 'metadataSource']);
  assert.notEqual(canonicalModel(changed.candidate), canonicalModel(base));
});

test('rebaseEditor preserves touched pricing and failover edits', () => {
  const state = {
    data: {
      revision: 'rev-2',
      models: [{
        id: 'conn/chat/model-a',
        connectionId: 'conn',
        protocol: 'chat',
        contextWindow: 128000,
        name: '服务端新名',
        pricing: { inputPerMillion: 1, outputPerMillion: 2 },
        failover: [{ connectionId: 'old-backup' }],
      }],
    },
    editor: null,
  };
  const code = [
    'const CONNECTION_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;',
    "const PRICE_FIELDS = ['inputPerMillion', 'outputPerMillion', 'cachedInputPerMillion', 'cacheWritePerMillion'];",
    'const EFFORT_PATTERN = /^[a-z][a-z0-9_-]{0,31}$/;',
    'const MAX_EFFORTS = 12;',
    'const dom = {};',
    'const findModel = id => state.data.models.find(row => row.id === id) || null;',
    'const upstreamProtocolSupported = () => false;',
    'const connectionProtocol = () => null;',
    'const findConnection = () => null;',
    'const defaultConnectionId = () => "";',
    'const fillEditorFields = () => {};',
    'const renderEditor = () => {};',
    'const showToast = () => {};',
    ...['hasVision', 'parseEfforts', 'metadataSourceOf',
      'priceDraftFrom', 'failoverDraftFrom', 'buildPrice', 'buildFailover',
      'canonicalFailover', 'buildModel', 'modelDraftFrom', 'rebaseEditor'].map(sourceFunction),
    'return rebaseEditor;',
  ].join('\n');
  const rebase = compileFixture('state', code)(state);
  const base = {
    id: 'conn/chat/model-a',
    connectionId: 'conn',
    protocol: 'chat',
    contextWindow: 128000,
    name: '旧名',
    pricing: { inputPerMillion: 1, outputPerMillion: 2 },
    failover: [{ connectionId: 'old-backup' }],
  };
  state.editor = {
    originalId: base.id,
    baseRevision: 'rev-1',
    conflict: true,
    serverErrors: ['conflict'],
    draft: {
      id: base.id,
      name: '旧名',
      protocol: 'chat',
      context: '128000',
      output: '',
      tools: undefined,
      reasoning: false,
      vision: false,
      efforts: [],
      defaultEffort: '',
      connectionId: 'conn',
      upstreamModelId: '',
      upstreamProtocol: '',
      upstreamProtocolChoices: null,
      contextLimit: '',
      metadataSource: null,
      pricing: { inputPerMillion: '3', outputPerMillion: '9', cachedInputPerMillion: '', cacheWritePerMillion: '' },
      failover: [{ connectionId: 'backup', upstreamModelId: 'model-b', upstreamProtocol: '' }],
      baseEntity: base,
      touched: new Set(['pricing', 'failover']),
    },
  };
  rebase();
  assert.equal(state.editor.draft.name, '服务端新名');
  assert.deepEqual(state.editor.draft.pricing, { inputPerMillion: '3', outputPerMillion: '9', cachedInputPerMillion: '', cacheWritePerMillion: '' });
  assert.deepEqual(state.editor.draft.failover, [{ connectionId: 'backup', upstreamModelId: 'model-b', upstreamProtocol: '' }]);
});

/* ---------- 设置页顺序、原始码展示与刷新联动 ---------- */

test('the daily connection panels stay above the recovery toggles and run records', () => {
  const { byId, makeNode, document } = makeDomTree();
  const maintenance = makeNode('view-maintenance');
  const nativePanel = makeNode('native-panel');
  const updatePanel = makeNode('update-panel');
  const roleContract = makeNode('role-contract');
  const diagnostics = makeNode('sa-diagnostics-body');
  diagnostics.append(roleContract);
  const advancedToggle = makeNode('ob-advanced-toggle', 'BUTTON');
  const advancedBody = makeNode('ob-advanced');
  const records = makeNode('overview-records', 'DETAILS');
  const restartPanel = makeNode('restart-panel');
  /* 真实页面里两个面板原本就在恢复项之前，是 relocate 把它们挪到末尾的；
     这里按「已被挪到末尾」的错位状态构造，验证修复会把它们放回去。 */
  maintenance.append(advancedToggle, advancedBody, records, restartPanel, nativePanel, updatePanel);

  const code = [
    'const $ = id => document.getElementById(id);',
    growingFunction('relocate'),
    growingFunction('mountLegacy'),
    'return mountLegacy;',
  ].join('\n');
  const mount = compileFixture('document', code)(document);
  mount();
  mount();

  const order = byId.get('view-maintenance').children.map(node => node.id);
  assert.ok(order.indexOf('native-panel') < order.indexOf('ob-advanced-toggle'));
  assert.ok(order.indexOf('update-panel') < order.indexOf('ob-advanced-toggle'));
  assert.ok(order.indexOf('native-panel') < order.indexOf('overview-records'));
  assert.ok(order.indexOf('update-panel') < order.indexOf('overview-records'));
  assert.equal(order.filter(id => id === 'native-panel').length, 1);
  assert.ok(diagnostics.children.some(node => node.id === 'role-contract'));
});

test('the flattened maintenance page keeps native and update panels above diagnostics', () => {
  const ids = ['native-panel', 'update-panel', 'diagnostics-details'];
  const positions = ids.map((id) => htmlSource.indexOf(`id="${id}"`));
  assert.ok(positions.every((position) => position >= 0), 'the real page must carry every maintenance panel');
  assert.ok(htmlSource.indexOf('id="view-maintenance"') < positions[0]);
  assert.equal(htmlSource.includes('id="ob-advanced-toggle"'), false, 'the legacy anchor is gone');
  assert.ok(positions[0] < positions[1] && positions[1] < positions[2],
    'the real page orders native and update before diagnostics');

  /* 真实页面没有旧锚点：mountLegacy 不得再把面板挪到末尾（诊断区之后）。 */
  const { makeNode, document } = makeDomTree();
  const maintenance = makeNode('view-maintenance');
  const nodes = ids.map((id) => makeNode(id, id === 'diagnostics-details' ? 'DETAILS' : 'SECTION'));
  for (const node of nodes) maintenance.append(node);
  const diagnosticsBody = makeNode('sa-diagnostics-body');
  nodes[2].append(diagnosticsBody);

  const code = [
    'const $ = id => document.getElementById(id);',
    growthFunction('relocate'),
    growthFunction('mountLegacy'),
    'return mountLegacy;',
  ].join('\n');
  const mount = compileFixture('document', code)(document);
  mount();
  mount();

  assert.deepEqual(maintenance.children.map((node) => node.id),
    ['native-panel', 'update-panel', 'diagnostics-details'],
    'mountLegacy must leave the flat page order untouched when the legacy anchor is absent');
  assert.ok(diagnosticsBody.children.some((node) => node.id === 'role-contract'));
});

function growingFunction(name) {
  return growthFunction(name);
}

test('the runtime subagent mode is named in Chinese, not as a raw inherit', () => {
  const render = sourceFunction('renderSubagents');
  const line = render.split('\n').find(row => row.includes('dom.rtSub'));
  assert.notEqual(line, undefined, 'renderSubagents must publish the runtime summary');
  assert.match(line, /POLICY_MODE_WORD\[runtime\.mode\]/);
  assert.doesNotMatch(line, /\[runtime\.mode,/);
});

test('boot reads the session key before any view mounts', () => {
  const boot = sourceFunction('boot');
  const keyAt = boot.indexOf('state.key = readKey()');
  const mountAt = boot.indexOf('initView()');
  assert.notEqual(keyAt, -1);
  assert.notEqual(mountAt, -1);
  assert.ok(keyAt < mountAt, 'the session key must be ready before the view mounts');
});

/* 系统直接启动的 Kimi（managed=false）不能被说成受管进程已加载配置，
   也不能被当成首次使用让用户重复点启动。 */
test('an unmanaged Kimi started from the Dock is not reported as a managed load', () => {
  const syncState = makeSyncState();
  const nativeConnectionText = makeNativeConnectionText();
  const base = {
    kimiProcess: { running: true },
    integration: {
      applied: true,
      adopted: false,
      readback: { accountVerified: true },
      desktop: { state: 'stopped', managed: false, reason: 'managed_child_exited_application-exit' },
      imported: true,
      nativeImport: {},
    },
  };
  const verdict = syncState(base);
  assert.equal(verdict.code, 'synced');
  assert.doesNotMatch(verdict.note, /受管进程已加载|配置代次|未受本产品托管/);
  assert.match(verdict.note, /直接从桌面打开/);
  assert.match(verdict.note, /重启.*Kimi/);

  const text = nativeConnectionText(base);
  assert.match(text, /直接从桌面打开/);
  assert.match(text, /正常退出并重启 Kimi/);
  assert.doesNotMatch(text, /首次使用|未受本产品托管/);

  const managed = { ...base, integration: { ...base.integration, adopted: true, desktop: { state: 'ready', managed: true } } };
  assert.match(syncState(managed).note, /配置已生效/);
  assert.doesNotMatch(syncState(managed).note, /受管进程已加载|配置代次/);
});

test('a complete direct import only requires a restart when a managed process has not adopted it', () => {
  const directRestartRequired = makeDirectRestartRequired();
  const syncState = makeSyncState();
  const models = [{ id: 'conn/resp/model-a' }];
  const directMode = { mode: 'direct', supported: true, staticHostsReady: true,
    eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1 };
  const integration = { mode: 'direct', state: 'ready', applied: true, adopted: false,
    aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } };

  /* Kimi 未运行：adopted=false 是常态，下次启动自然会采用，不是重启。 */
  const stopped = {
    integrationMode: 'direct', models, kimiProcess: { running: false }, directMode,
    integration: { ...integration, desktop: { state: 'stopped', managed: false } },
  };
  assert.equal(directRestartRequired(stopped), false);
  const stoppedVerdict = syncState(stopped);
  assert.equal(stoppedVerdict.code, 'ready');
  assert.equal(stoppedVerdict.word, '直连已就绪');
  assert.doesNotMatch(stoppedVerdict.note, /重启/);

  /* 非托管运行：系统直接启动的 Kimi 没有可重启的受管子进程。 */
  const unmanaged = {
    ...stopped, kimiProcess: { running: true },
    integration: { ...integration, desktop: { state: 'ready', managed: false } },
  };
  assert.equal(directRestartRequired(unmanaged), false);
  const unmanagedVerdict = syncState(unmanaged);
  assert.equal(unmanagedVerdict.code, 'ready');
  assert.equal(unmanagedVerdict.word, '直连运行中（免开本软件）');
  assert.doesNotMatch(unmanagedVerdict.note, /需要重启|正常退出并重启/);

  /* 受管进程在跑却还没采用配置：这时才要求重启。 */
  const managed = {
    ...unmanaged,
    integration: { ...integration, desktop: { state: 'ready', managed: true } },
  };
  assert.equal(directRestartRequired(managed), true);
  const managedVerdict = syncState(managed);
  assert.equal(managedVerdict.code, 'restart');
  assert.match(managedVerdict.word, /需要重启 Kimi/);
});

test('displayModelId decodes percent-encoded route IDs while falling back safely on malformed escapes', () => {
  const fn = compileFixture(sourceFunction('displayModelId') + '\nreturn displayModelId;')();
  assert.equal(fn('magpie/kimi-group%2Fglm-5-3-flash'), 'magpie/kimi-group/glm-5-3-flash');
  assert.equal(fn('magpie/kimi-group/glm-5-3-flash'), 'magpie/kimi-group/glm-5-3-flash');
  assert.equal(fn('bad%ZZescape'), 'bad%ZZescape');
  assert.equal(fn(''), '');
});

async function bootPanel(bridge = () => ({})) {
  const nav = { setAttribute() {}, addEventListener(type, listener) { this[type] = listener; } };
  const events = new EventTarget();
  const document = {
    title: '',
    body: { dataset: {} },
    documentElement: { dataset: {} },
    getElementById: id => id === 'nav-maintenance' ? nav : null,
    querySelectorAll: () => [],
    addEventListener() {},
  };
  const sent = [];
  const window = {
    document,
    location: { hash: '' },
    addEventListener: events.addEventListener.bind(events),
    ...bridge(message => {
      sent.push({
        message,
        hooks: ['__kwpOpenAccounts', '__kwpOpenConversations', '__kwpOpenUpdates', '__kwpSyncTheme']
          .map(name => typeof window[name]),
        navigationBound: typeof nav.click === 'function',
      });
    }),
  };
  window.window = window;
  const context = createContext(window);
  const modules = new Map();
  const load = url => {
    if (!modules.has(url)) {
      modules.set(url, new SourceTextModule(readFileSync(new URL(url), 'utf8'), { context, identifier: url }));
    }
    return modules.get(url);
  };
  const app = load(new URL('./app.js', import.meta.url).href);
  await app.link((specifier, importer) => load(new URL(specifier, importer.identifier).href));
  await app.evaluate();
  return { app, core: load(new URL('./app-core.js', import.meta.url).href).namespace, document, events, sent, window };
}

test('the panel announces Wails readiness once after binding desktop navigation', async () => {
  const bridges = [
    postMessage => ({ webkit: { messageHandlers: { external: { postMessage } } } }),
    postMessage => ({ chrome: { webview: { postMessage } } }),
  ];
  for (const bridge of bridges) {
    const { app, core, events, sent, window } = await bootPanel(bridge);
    await app.evaluate();
    events.dispatchEvent(new Event('focus'));
    events.dispatchEvent(new Event('hashchange'));
    assert.deepEqual(sent.map(({ message }) => message), [
      'wails:event:emit:kwp:theme:auto',
      'wails:event:emit:kwp:skin:kimi',
      'wails:runtime:ready',
    ]);
    assert.deepEqual(sent[2].hooks, ['function', 'function', 'function', 'function']);
    assert.equal(sent[2].navigationBound, true);

    window.__kwpOpenAccounts();
    assert.equal(core.state.view, 'accounts', 'the accounts hook opens the top-level accounts view');
    window.__kwpOpenConversations();
    assert.equal(core.state.view, 'conversations', 'conversations is a top-level view');
    window.__kwpOpenUpdates();
    assert.equal(core.state.view, 'maintenance');
    assert.equal(core.state.subtabs.maintenance, 'updates', 'openUpdates activates the updates subtab');
  }
});

test('the panel boots without a Wails bridge and readiness is a no-op', async () => {
  const { core, document, sent, window } = await bootPanel(() => ({ chrome: {}, webkit: { messageHandlers: {} } }));
  assert.equal(document.body.dataset.view, 'overview');
  const globals = Object.keys(window);
  const title = document.title;
  assert.equal(core.postWailsMessage('wails:runtime:ready'), false);
  assert.deepEqual(Object.keys(window), globals);
  assert.equal(document.title, title);
  assert.deepEqual(sent, []);
});

test('reportTheme emits Wails host theme events and masthead drag excludes interactive controls', () => {
  const sent = [];
  const doc = { title: '' };
  const webkit = { messageHandlers: { external: { postMessage: (msg) => sent.push(msg) } } };
  const runner = compileFixture(
    'document', 'globalThis',
    'const THEME_PREFIX = "kimi-work-plus:theme:";\n' +
    'const THEME_TOKENS = Object.freeze({ light: "light", dark: "dark", auto: "auto" });\n' +
    sourceFunction('postWailsMessage') + '\n' +
    sourceFunction('reportTheme') + '\n' +
    sourceFunction('isMastheadDragTarget') + '\n' +
    'return { reportTheme, isMastheadDragTarget };'
  )(doc, { webkit });
  runner.reportTheme('dark');
  runner.reportTheme('light');
  runner.reportTheme('auto');
  assert.deepEqual(sent, [
    'wails:event:emit:kwp:theme:dark',
    'wails:event:emit:kwp:theme:light',
    'wails:event:emit:kwp:theme:auto',
  ]);
  const blankMasthead = { closest: (sel) => sel === '.masthead' ? {} : null };
  const buttonInMasthead = { closest: (sel) => (sel === '.masthead' || sel.includes('button')) ? {} : null };
  assert.equal(runner.isMastheadDragTarget(blankMasthead), true);
  assert.equal(runner.isMastheadDragTarget(buttonInMasthead), false);
});

test('syncPlatformShortcuts uses Ctrl+K on Windows and initWindowChrome wires Windows caption buttons', () => {
  const sent = [];
  const makeBtn = (id) => {
    const listeners = {};
    return {
      id,
      dataset: {},
      addEventListener(type, fn) { (listeners[type] ||= []).push(fn); },
      click() { for (const fn of (listeners.click || [])) fn(); },
    };
  };
  const nodes = {
    'cmdk-shortcut-kbd': { textContent: '⌘K' },
    'cmdk-foot-shortcut': { textContent: '⌘K 随时唤出' },
    'win-minimize': makeBtn('win-minimize'),
    'win-maximize': makeBtn('win-maximize'),
    'win-close': makeBtn('win-close'),
  };
  const doc = {
    documentElement: { dataset: { platform: 'windows', theme: 'auto', skin: 'classic' } },
    getElementById: (id) => nodes[id] || null,
    querySelectorAll: () => [],
  };
  const globalObj = { chrome: { webview: { postMessage: (msg) => sent.push(msg) } } };
  const runner = compileFixture(
    'document', 'globalThis', 'navigator', '$',
    'const THEME_PREFIX = "kimi-work-plus:theme:";\n' +
    'const THEME_TOKENS = Object.freeze({ light: "light", dark: "dark", auto: "auto" });\n' +
    sourceFunction('postWailsMessage') + '\n' +
    sourceFunction('reportTheme') + '\n' +
    sourceFunction('reportSkin') + '\n' +
    sourceFunction('isMastheadDragTarget') + '\n' +
    sourceFunction('syncPlatformShortcuts') + '\n' +
    sourceFunction('initWindowChrome') + '\n' +
    'return { initWindowChrome, syncPlatformShortcuts };'
  )(doc, globalObj, { platform: 'Win32' }, (id) => nodes[id] || null);
  runner.initWindowChrome();
  assert.equal(nodes['cmdk-shortcut-kbd'].textContent, 'Ctrl+K');
  assert.equal(nodes['cmdk-foot-shortcut'].textContent, 'Ctrl+K 随时唤出');
  nodes['win-minimize'].click();
  nodes['win-maximize'].click();
  nodes['win-close'].click();
  assert.deepEqual(sent, [
    'wails:event:emit:kwp:win:minimize',
    'wails:event:emit:kwp:win:toggle-maximize',
    'wails:event:emit:kwp:win:close',
  ]);
  doc.documentElement.dataset.platform = 'mac';
  runner.syncPlatformShortcuts();
  assert.equal(nodes['cmdk-shortcut-kbd'].textContent, '⌘K');
  assert.equal(nodes['cmdk-foot-shortcut'].textContent, '⌘K 随时唤出');
});

test('renderCompatibility distinguishes verified, new version pass, and degraded guards', () => {
  const nodes = {};
  for (const id of [
    'overview-compat-bar', 'compat-dot', 'compat-summary', 'compat-version', 'compat-note',
    'diag-compat-dot', 'diag-compat-version', 'diag-compat-kernel',
    'diag-compat-catalog', 'diag-compat-catalog-sub',
    'diag-compat-apis', 'diag-compat-apis-sub',
    'diag-compat-store', 'diag-compat-guards',
  ]) {
    nodes[id] = { id, textContent: '', hidden: false, dataset: {} };
  }
  const $ = (id) => nodes[id] || null;
  const setDot = (el, tone) => { if (el) el.dataset.tone = tone; };
  const setHidden = (el, flag) => { if (el) el.hidden = Boolean(flag); };
  const setText = (el, text) => { if (el) el.textContent = String(text ?? ''); };
  const fmtCount = (v) => String(v);
  const fmtTime = () => '12:00:00';
  const reasonText = (c) => c;
  const fn = compileFixture(
    '$', 'setDot', 'setHidden', 'setText', 'fmtCount', 'fmtTime', 'reasonText',
    sourceFunction('compatToneOf') + '\n' +
    sourceFunction('compatStoreLabel') + '\n' +
    sourceFunction('renderCompatibility') + '\n' +
    'return renderCompatibility;'
  )($, setDot, setHidden, setText, fmtCount, fmtTime, reasonText);

  fn({
    compatibility: {
      status: 'verified',
      summary: '兼容',
      officialVersion: '3.2.28',
      verifiedVersion: true,
      verifiedVersions: ['3.2.27', '3.2.28'],
      kernelVersion: '1.0.14',
      kernelCommit: '303f4196e',
      checks: {
        catalog: { status: 'pass', modelCount: 5, acceptedCount: 5 },
        accountApi: { status: 'pass', source: 'preload', getUserProfile: true, byokSourcesList: true },
        storeFormat: { status: 'pass', format: 'accounts' },
      },
      affectedFeatures: [],
      guards: { modelSyncWriteBlocked: false, accountSwitchWriteBlocked: false },
    },
  });
  assert.equal(nodes['overview-compat-bar'].dataset.tone, 'ok');
  assert.equal(nodes['compat-summary'].textContent, '兼容');
  assert.equal(nodes['compat-version'].textContent, 'Kimi 3.2.28');
  assert.match(nodes['diag-compat-store'].textContent, /新版多账号格式/);

  fn({
    compatibility: {
      status: 'new_version_ok',
      summary: '新版本，自检兼容',
      officialVersion: '3.2.99',
      verifiedVersion: false,
      versionChanged: true,
      previousVersion: '3.2.28',
      checks: {
        catalog: { status: 'pass', modelCount: 5, acceptedCount: 5 },
        accountApi: { status: 'pass', source: 'preload', getUserProfile: true, byokSourcesList: true },
        storeFormat: { status: 'pass', format: 'accounts' },
      },
      affectedFeatures: [],
      guards: { modelSyncWriteBlocked: false, accountSwitchWriteBlocked: false },
    },
  });
  assert.equal(nodes['overview-compat-bar'].dataset.tone, 'ok');
  assert.equal(nodes['compat-dot'].dataset.tone, 'ok');
  assert.equal(nodes['compat-summary'].textContent, '新版本，自检兼容');
  assert.match(nodes['compat-note'].textContent, /3\.2\.28.*3\.2\.99.*兼容检查通过/);
  assert.equal(nodes['diag-compat-version'].textContent, '3.2.99（新版本 · 检查兼容）');

  fn({
    compatibility: {
      status: 'new_version_ok',
      officialVersion: '3.2.99',
      verifiedVersion: false,
      checks: {
        catalog: { status: 'pass', modelCount: 5, acceptedCount: 5 },
        accountApi: { status: 'pass', source: 'preload', getUserProfile: true, byokSourcesList: true },
        storeFormat: { status: 'pass', format: 'accounts' },
      },
      affectedFeatures: [],
      guards: { modelSyncWriteBlocked: false, accountSwitchWriteBlocked: false },
    },
  });
  assert.equal(nodes['overview-compat-bar'].dataset.tone, 'ok');
  assert.equal(nodes['compat-summary'].textContent, '新版 Kimi 检查兼容');
  assert.match(nodes['compat-note'].textContent, /通过全部兼容检查.*放心使用/);

  fn({
    compatibility: {
      status: 'degraded',
      summary: '模型同步不可用',
      officialVersion: '3.3.0',
      verifiedVersion: false,
      checks: {
        catalog: { status: 'fail', reason: 'models_skipped' },
        accountApi: { status: 'pass', source: 'preload', getUserProfile: true, byokSourcesList: true },
        storeFormat: { status: 'fail', format: 'unknown' },
      },
      affectedFeatures: [{ feature: 'model_sync', label: '模型同步不可用', writeBlocked: true }],
      guards: { modelSyncWriteBlocked: true, accountSwitchWriteBlocked: false },
    },
  });
  assert.equal(nodes['overview-compat-bar'].dataset.tone, 'bad');
  assert.equal(nodes['compat-summary'].textContent, '模型同步不可用');
  assert.equal(nodes['diag-compat-version'].textContent, '3.3.0（新版本）');
  assert.match(nodes['compat-note'].textContent, /已(停止|暂停)受影响功能的写入/);
  assert.match(nodes['diag-compat-guards'].textContent, /已(停止|暂停)模型同步写入/);
});

/* ---------- Wave 2B：零网关直连模式 ---------- */

test('direct mode reports the unsynced, ready, and zero-gateway states without a restart warning', () => {
  const syncState = makeSyncState();
  const models = [{ id: 'conn/resp/model-a' }, { id: 'conn/chat/model-b' }];
  const eligibleModelIds = ['conn/resp/model-a', 'conn/chat/model-b'];
  const imported = {
    mode: 'direct', state: 'ready', applied: true, adopted: true,
    aliases: { 'conn/resp/model-a': 'byok-uuid/model-a', 'conn/chat/model-b': 'byok-uuid/model-b' },
  };

  /* 已选直连但官方 Kimi 还没写入：无论 Kimi 是否运行，下一步都是同步。 */
  const pending = syncState({
    integrationMode: 'direct',
    models,
    integration: { mode: 'gateway', reason: 'direct_import_required' },
  });
  assert.equal(pending.code, 'pending');
  assert.equal(pending.tone, 'warn');
  assert.equal(pending.word, '等待自动写入直连配置');
  assert.match(pending.note, /等待后台自动同步/);
  assert.doesNotMatch(pending.note, /重启/);

  /* 只要 integration.mode 还不是 direct，就必须说「待写入」。 */
  assert.equal(syncState({ integrationMode: 'direct', models, integration: {} }).word, '等待自动写入直连配置');

  /* 已同步且静态 hosts 就绪：直连已就绪，不需要后台服务。 */
  const ready = syncState({
    integrationMode: 'direct',
    models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true, eligibleModelIds, eligibleModels: 2, totalModels: 2, readyForZeroGateway: false },
    integration: imported,
  });
  assert.equal(ready.code, 'ready');
  assert.equal(ready.tone, 'ok');
  assert.equal(ready.word, '直连已就绪');
  assert.match(ready.note, /退出本软件及后台服务/);

  /* 用户直接双击官方 Kimi（managed=false）时，直连本来就不依赖受管进程。 */
  const unmanaged = syncState({
    integrationMode: 'direct',
    models,
    kimiProcess: { running: true },
    directMode: { mode: 'direct', supported: true, staticHostsReady: true, eligibleModelIds, eligibleModels: 2, totalModels: 2, readyForZeroGateway: true },
    integration: { ...imported, adopted: false, desktop: { managed: false } },
  });
  assert.equal(unmanaged.code, 'ready');
  assert.equal(unmanaged.tone, 'ok');
  assert.equal(unmanaged.word, '直连运行中（免开本软件）');
  assert.match(unmanaged.note, /无需保持 KimiWork \+ 运行/);
  assert.doesNotMatch(unmanaged.note, /正常退出并重启/);
  assert.doesNotMatch(unmanaged.note, /需要重启/);
  assert.doesNotMatch(unmanaged.note, /未受本产品托管/);
});

test('skipped direct models still count as synced once the eligible set is imported', () => {
  const syncState = makeSyncState();
  const integration = {
    mode: 'direct', state: 'ready', applied: true, adopted: true,
    aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' },
  };
  const base = {
    integrationMode: 'direct',
    models: [{ id: 'conn/resp/model-a' }, { id: 'conn/resp/no-tools' }],
    integration,
  };
  /* eligibleModelIds 少于模型总数：被跳过的模型不能让界面永远停在「待写入」。 */
  const verdict = syncState({
    ...base,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true, eligibleModelIds: ['conn/resp/model-a'],
      eligibleModels: 1, totalModels: 2, skippedModels: [{ id: 'conn/resp/no-tools', reason: 'tools_required' }],
      readyForZeroGateway: true },
  });
  assert.equal(verdict.code, 'ready');
  assert.doesNotMatch(verdict.word, /待写入/);

  /* 同一个模型数但上游不同：别名数达标不代表要导入的 ID 都在。 */
  const swapped = syncState({
    ...base,
    integration: { ...integration, aliases: { 'conn/resp/other-model': 'byok-uuid/other-model' } },
    directMode: { mode: 'direct', supported: true, staticHostsReady: true, eligibleModelIds: ['conn/resp/model-a'],
      eligibleModels: 1, totalModels: 2 },
  });
  assert.equal(swapped.code, 'pending');
  assert.equal(swapped.word, '等待自动写入直连配置');
});

test('a ready direct alias set without applied evidence is still pending', () => {
  const syncState = makeSyncState();
  const models = [{ id: 'conn/resp/model-a' }];
  const directMode = { mode: 'direct', supported: true, staticHostsReady: true, eligibleModelIds: ['conn/resp/model-a'],
    eligibleModels: 1, totalModels: 1 };
  /* applied 代表官方 store 与生成的 config 都读到了；只有 ready+adopted 不够。 */
  const adoptedOnly = syncState({
    integrationMode: 'direct', models, directMode,
    integration: { mode: 'direct', state: 'ready', adopted: true, applied: false,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } },
  });
  assert.equal(adoptedOnly.code, 'pending');
  assert.equal(adoptedOnly.word, '等待自动写入直连配置');

  /* 旧后端没有 eligibleModelIds：readback.modelAliases 覆盖了这次 spec 也算完成。 */
  const legacy = syncState({
    integrationMode: 'direct', models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true, eligibleModels: 1, totalModels: 1 },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' },
      readback: { modelAliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } } },
  });
  assert.equal(legacy.code, 'ready');

  /* 旧后端的 readback 指向别的模型：不能凭别名数量放行。 */
  const legacySwapped = syncState({
    integrationMode: 'direct', models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true, eligibleModels: 1, totalModels: 1 },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/other-model': 'byok-uuid/other-model' },
      readback: { modelAliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } } },
  });
  assert.equal(legacySwapped.code, 'pending');
});

test('a synced direct import without static hosts asks for one more sync', () => {
  const syncState = makeSyncState();
  const data = {
    integrationMode: 'direct',
    models: [{ id: 'conn/resp/model-a' }],
    directMode: { mode: 'direct', supported: true, staticHostsReady: false, eligibleModelIds: ['conn/resp/model-a'],
      eligibleModels: 1, totalModels: 1, readyForZeroGateway: false },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } },
  };
  const verdict = syncState(data);
  /* 模型写进去了但 hosts 还没补齐：不能报「已就绪」，否则用户会直接关掉后台。 */
  assert.equal(verdict.code, 'pending');
  assert.equal(verdict.tone, 'warn');
  assert.equal(verdict.word, '待补齐静态 hosts');
  assert.match(verdict.note, /点「重新同步模型(目录)?」/);
  assert.doesNotMatch(verdict.note, /退出本软件/);

  /* directMode 存在时 setup.dns.state === 'hosts' 不是证据：
     Windows 非 macOS 的 setup 默认就是 hosts，拿它回退等于跳过真实检查。 */
  const viaSetup = syncState({ ...data, setup: { dns: { state: 'hosts' } } });
  assert.equal(viaSetup.code, 'pending');
  assert.equal(viaSetup.word, '待补齐静态 hosts');
});

test('without a directMode row the legacy setup.dns answer still counts', () => {
  const syncState = makeSyncState();
  const verdict = syncState({
    integrationMode: 'direct',
    models: [{ id: 'conn/resp/model-a' }],
    setup: { dns: { state: 'hosts' } },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } },
  });
  assert.equal(verdict.code, 'ready');
  assert.equal(verdict.word, '直连已就绪');
});

test('direct mode with no eligible models names the real blocker', () => {
  const syncState = makeSyncState();
  const verdict = syncState({
    integrationMode: 'direct',
    models: [{ id: 'conn/resp/no-tools' }],
    directMode: { mode: 'direct', supported: true, staticHostsReady: false, eligibleModels: 0, totalModels: 1,
      skippedModels: [{ id: 'conn/resp/no-tools', reason: 'tools_required' }] },
    integration: { mode: 'direct', state: 'ready', adopted: true },
  });
  assert.equal(verdict.code, 'pending');
  assert.equal(verdict.word, '没有可直连的模型');
  assert.match(verdict.note, /工具调用/);
});

test('gateway mode wording is untouched by the direct-mode switch', () => {
  const syncState = makeSyncState();
  /* 老数据没有 integrationMode / directMode：必须逐字保留原结论。 */
  assert.equal(syncState({ models: [] }).word, '等待模型');
  assert.equal(syncState({ models: [{ id: 'a' }], integration: { state: 'synchronized', applied: true, adopted: true } }).word, '已核对目录');
  assert.equal(syncState({ models: [{ id: 'a' }], integration: { applied: true, adopted: true, aliases: { a: 'a' } } }).word, '已保存，待连接');
  assert.equal(syncState({ integrationMode: 'gateway', models: [] }).code, 'empty');
});

test('a successful direct sync is a ready state, not an overview problem', () => {
  const compute = compileFixture(`
    const displayModelId = id => id;
    const applyState = data => data._apply || { tone: 'ok', word: '已应用', note: '' };
    const budgetNotice = b => b?.msg || '';
    const requestErrorText = row => row.msg || row.error || '';

    ${sourceFunction('syncState')}
    ${sourceFunction('computeOverviewIssue')}
    return computeOverviewIssue;
  `)();
  const models = [{ id: 'conn/resp/model-a' }];
  const readyData = {
    integrationMode: 'direct',
    models,
    gateway: { state: 'stopped' },
    directMode: { mode: 'direct', supported: true, staticHostsReady: true,
      eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1 },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } },
  };
  const issue = compute(readyData);
  /* 直连正常时网关停着不是故障，也不能落进「接入与恢复」。 */
  assert.equal(issue.tone, 'ok');
  assert.equal(issue.title, '状态正常');
  assert.equal(issue.action, null);

  /* 网关模式原有判定不变：网关停了照旧报错。 */
  assert.equal(compute({ gateway: { state: 'stopped' } }).title, '后台服务已停止');
  /* 直连未写入时仍然要说出下一步，不能被当成正常。 */
  const pending = compute({ ...readyData, gateway: { state: 'running' }, integration: { mode: 'gateway' } });
  assert.equal(pending.title, '等待自动写入直连配置');

  const cleanup = compute({ ...readyData, directMode: { ...readyData.directMode, routeCleanupPending: true } });
  assert.equal(cleanup.title, '切换收尾未完成');
  assert.match(cleanup.note, /不要退出后台服务/);
  assert.doesNotMatch(cleanup.note, /模型请求当前无法发出/);

  /* 版本不支持时，重起网关解决不了：概览要说版本前提而不是网关报错。 */
  const unsupported = compute({
    ...readyData,
    integration: { mode: 'gateway' },
    directMode: { ...readyData.directMode, supported: false },
  });
  assert.equal(unsupported.title, '当前官方 Kimi 不支持直连');
  assert.match(unsupported.note, /3\.2\.28/);
});

test('route cleanup pending never reads as a finished switch', () => {
  const syncState = makeSyncState();
  const models = [{ id: 'conn/resp/model-a' }];
  const directMode = { mode: 'direct', supported: true, staticHostsReady: true,
    eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1 };
  const integration = { mode: 'direct', state: 'ready', applied: true, adopted: true,
    aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } };

  /* 三条证据分别都能判定收尾未完成。 */
  const variants = [
    { ...directMode, routeCleanupPending: true },
    directMode,
    directMode,
  ];
  const integrations = [
    integration,
    { ...integration, nativeImport: { routeCleanupPending: true } },
    { ...integration, nativeImport: { reason: 'route_cleanup_pending' } },
  ];
  for (let i = 0; i < variants.length; i += 1) {
    const verdict = syncState({ integrationMode: 'direct', models, directMode: variants[i], integration: integrations[i] });
    assert.equal(verdict.code, 'pending', 'variant ' + i + ' must not report ready');
    assert.equal(verdict.word, '切换收尾未完成');
    assert.match(verdict.note, /旧的服务商来源仍保留/);
    assert.match(verdict.note, /点「重新同步模型(目录)?」/);
    assert.match(verdict.note, /不要退出后台服务/);
    assert.match(verdict.note, /旧路由已清理/);
    assert.doesNotMatch(verdict.note, /直连已就绪|切换全部完成/);
  }

  /* 收尾未完成不是整个导入失败：文案不能说成失败。 */
  const verdict = syncState({ integrationMode: 'direct', models, directMode: { ...directMode, routeCleanupPending: true }, integration });
  assert.doesNotMatch(verdict.note, /失败/);

  /* 回执还停在网关走法、但收尾标记已在：这时也不能退回「待写入」，
     因为配置确实已经写入，只差清理。 */
  const gatewayMode = syncState({
    integrationMode: 'direct',
    models,
    directMode: { ...directMode, routeCleanupPending: true },
    integration: { mode: 'gateway' },
  });
  assert.equal(gatewayMode.word, '切换收尾未完成');

  /* 没有收尾标记时仍是正常 ready，不能被这条判断顺手拖成 pending。 */
  assert.equal(syncState({ integrationMode: 'direct', models, directMode, integration }).code, 'ready');
});

test('an unsupported official version is named instead of asking for another sync', () => {
  const syncState = makeSyncState();
  const verdict = syncState({
    integrationMode: 'direct',
    models: [{ id: 'conn/resp/model-a' }],
    directMode: { mode: 'direct', supported: false, staticHostsReady: false, eligibleModels: 1, totalModels: 1 },
    integration: { mode: 'gateway' },
  });
  assert.equal(verdict.code, 'unsupported');
  assert.equal(verdict.tone, 'bad');
  assert.match(verdict.word, /不支持直连/);
  assert.match(verdict.note, /3\.2\.28/);
  assert.match(verdict.note, /本机网关/);
  assert.doesNotMatch(verdict.note, /重新同步模型/);
});

test('catalog-size and removed-model failures name the next step without claiming success', () => {
  const fn = compileFixture(
    [DIRECT_REASON_SOURCE, sourceFunction('normalizeReasonCode'), sourceFunction('directReasonText'),
      'return directReasonText;'].join('\n'),
  )();

  const tooLarge = fn('direct_catalog_too_large');
  assert.match(tooLarge, /减少勾选模型数量后重试/);
  assert.match(tooLarge, /减少勾选模型数量/);
  assert.match(tooLarge, /本次未写入/);
  assert.doesNotMatch(tooLarge, /direct_catalog_too_large/);

  const removed = fn('models_removed');
  assert.match(removed, /重新同步模型/);
  assert.match(removed, /缺少部分已勾选模型/);
  assert.doesNotMatch(removed, /models_removed/);

  const cleanup = fn('route_cleanup_pending');
  assert.match(cleanup, /已生效/);
  assert.match(cleanup, /完成收尾|重试清理/);
  /* 收尾待清理不是导入失败。 */
  assert.doesNotMatch(cleanup, /导入失败|写入失败/);

  /* 旧前缀与连字符形式继续兼容。 */
  assert.equal(fn('native_import_route-cleanup-pending'), cleanup);
  assert.equal(fn('native_direct_mode_unsupported'), fn('direct_mode_unsupported'));
});

function makeWorkspaceSyncEnv() {
  const nodes = {};
  for (const id of ['workspace-sync-state', 'workspace-sync-note', 'workspace-restart', 'workspace-resync']) {
    nodes[id] = { id, textContent: '', hidden: false, disabled: false };
  }
  nodes['workspace-resync'].hidden = true;
  const code = [
    'const $ = id => nodes[id] || null;',
    'const setText = (element, text) => { if (element) element.textContent = text; };',
    'const setHidden = (element, hidden) => { if (element) element.hidden = Boolean(hidden); };',
    sourceFunction('autoSyncOf'),
    sourceFunction('isInFlight'),
    sourceFunction('renderWorkspaceSync'),
    'return renderWorkspaceSync;',
  ].join('\n');
  const render = compileFixture('nodes', code)(nodes);
  return { render, nodes };
}

test('the connection line names the unfinished cleanup and the catalog failures', () => {
  const directText = makeNativeConnectionText();
  const directBase = {
    integrationMode: 'direct',
    models: [{ id: 'conn/resp/model-a' }],
    directMode: { mode: 'direct', supported: true, staticHostsReady: true,
      eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1 },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } },
  };
  const cleanupText = directText({
    ...directBase,
    integration: { ...directBase.integration, nativeImport: { reason: 'route_cleanup_pending', routeCleanupPending: true } },
  });
  assert.match(cleanupText, /切换收尾未完成/);
  assert.match(cleanupText, /旧的服务商来源还保留/);
  assert.match(cleanupText, /不要退出后台服务/);
  assert.doesNotMatch(cleanupText, /已写入官方 Kimi 且静态 hosts 就绪/);

  const readyText = directText(directBase);
  assert.match(readyText, /静态 hosts 就绪/);
  assert.doesNotMatch(readyText, /切换收尾未完成/);

  /* 目录过大与模型残留各自给出下一步，且不把码原样抛给用户。 */
  const tooLarge = directText({ ...directBase, integration: { ...directBase.integration, reason: 'direct_catalog_too_large' } });
  assert.match(tooLarge, /减少勾选模型数量/);
  assert.doesNotMatch(tooLarge, /direct_catalog_too_large/);
  const removed = directText({ ...directBase, integration: { ...directBase.integration, reason: 'models_removed' } });
  assert.match(removed, /重新同步/);
  assert.doesNotMatch(removed, /models_removed/);
});

test('the workspace bar and the gateway fact both show an unfinished route cleanup', () => {
  const { render, nodes } = makeWorkspaceSyncEnv();
  const models = [{ id: 'conn/resp/model-a' }];
  const base = {
    integrationMode: 'direct',
    models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true,
      eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1 },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } },
  };
  for (const data of [
    { ...base, directMode: { ...base.directMode, routeCleanupPending: true } },
    { ...base, integration: { ...base.integration, nativeImport: { routeCleanupPending: true } } },
    { ...base, integration: { ...base.integration, nativeImport: { reason: 'route_cleanup_pending' } } },
  ]) {
    render(data);
    assert.equal(nodes['workspace-sync-state'].textContent, '切换收尾未完成');
    assert.match(nodes['workspace-sync-note'].textContent, /旧的服务商来源还保留/);
    assert.match(nodes['workspace-sync-note'].textContent, /不要退出后台服务/);
    assert.match(nodes['workspace-sync-note'].textContent, /旧路由已清理/);
    /* 收尾未完成时不能提示「需要重启 Kimi」把人带去别的动作。 */
    assert.equal(nodes['workspace-restart'].hidden, true);
  }

  /* 没有收尾标记时依旧是原来的已同步文案。 */
  render(base);
  assert.equal(nodes['workspace-sync-state'].textContent, '已直连同步到 Kimi');

  const fact = compileFixture(
    [
      'const el = { textContent: "", hidden: true };',
      'const dom = { factGatewayMode: el };',
      'const setHidden = (element, hidden) => { if (element) element.hidden = Boolean(hidden); };',
      'const setText = (element, text) => { if (element) element.textContent = text; };',
      sourceFunction('renderGatewayModeFact'),
      'return { renderGatewayModeFact, el };'].join('\n'),
  )();
  fact.renderGatewayModeFact({ ...base, directMode: { ...base.directMode, routeCleanupPending: true } });
  assert.match(fact.el.textContent, /切换收尾未完成/);
  assert.match(fact.el.textContent, /暂(不要|勿)退出后台/);
  fact.renderGatewayModeFact(base);
  assert.match(fact.el.textContent, /退出(后台|本软件)后第三方模型仍可用/);
  fact.renderGatewayModeFact({
    ...base,
    integration: { mode: 'direct', state: 'pending',
      nativeImport: { state: 'requires-restart', requiresRestart: true, restartDeferred: true, routeCleanupPending: true } },
  });
  assert.equal(fact.el.textContent, '直连模式 · 需重启一次 Kimi 生效');
});

test('the models sync bar names the pending direct write and the gateway fallback', () => {
  const { render, nodes } = makeWorkspaceSyncEnv();
  const models = [{ id: 'conn/resp/model-a' }, { id: 'conn/chat/model-b' }];

  /* 直连已选、官方 Kimi 还是网关：说明下一步是写入直连配置。 */
  render({ integrationMode: 'direct', models, integration: { mode: 'gateway' } });
  assert.equal(nodes['workspace-sync-state'].textContent, '等待自动写入直连配置');
  assert.match(nodes['workspace-sync-note'].textContent, /已保存为(零网关)?直连模式.*当前仍为本机网关模式.*等待后台自动同步/);

  /* 切回网关、官方 Kimi 仍是直连：说明下一步是恢复网关路由。 */
  render({ integrationMode: 'gateway', models, integration: { mode: 'direct' } });
  assert.equal(nodes['workspace-sync-state'].textContent, '等待自动同步网关模式');
  assert.match(nodes['workspace-sync-note'].textContent, /已保存为本机网关模式.*当前仍为零网关直连模式.*等待后台自动同步/);

  /* 直连已同步并跳过了一个模型：仍然显示已同步，并强调可以退出后台。 */
  render({
    integrationMode: 'direct',
    models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true, eligibleModelIds: ['conn/resp/model-a'],
      eligibleModels: 1, totalModels: 2,
      skippedModels: [{ id: 'conn/chat/model-b', reason: 'missing_api_key' }] },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '已直连同步到 Kimi');
  assert.match(nodes['workspace-sync-note'].textContent, /静态 hosts 就绪/);
  assert.match(nodes['workspace-sync-note'].textContent, /仍可直接使用这些模型/);

  /* 直连模型已写入但静态 hosts 还没就绪：明说还差一步。 */
  render({
    integrationMode: 'direct',
    models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: false,
      eligibleModelIds: ['conn/resp/model-a', 'conn/chat/model-b'], eligibleModels: 2, totalModels: 2 },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a', 'conn/chat/model-b': 'byok-uuid/model-b' } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '已直连同步到 Kimi');
  assert.match(nodes['workspace-sync-note'].textContent, /补齐静态 hosts/);

  /* 网关模式原有四种文案不得变化。 */
  render({ models: [], integration: {} });
  assert.equal(nodes['workspace-sync-state'].textContent, '尚未添加模型');
  render({ models, integration: { adopted: true, aliases: { 'conn/resp/model-a': 'a', 'conn/chat/model-b': 'b' } } });
  assert.equal(nodes['workspace-sync-state'].textContent, '已同步到 Kimi Work');
  render({ models, integration: { applied: true, adopted: false, aliases: { 'conn/resp/model-a': 'a', 'conn/chat/model-b': 'b' } } });
  assert.equal(nodes['workspace-sync-state'].textContent, '需要重启 Kimi');
  assert.equal(nodes['workspace-restart'].hidden, false);
});

test('a direct write that needs restart exposes the restart action instead of another write', () => {
  const { render, nodes } = makeWorkspaceSyncEnv();
  const models = [{ id: 'conn/resp/model-a' }, { id: 'conn/chat/model-b' }];
  const directMode = { mode: 'direct', supported: true, staticHostsReady: true, routeCleanupPending: true,
    eligibleModelIds: ['conn/resp/model-a', 'conn/chat/model-b'], eligibleModels: 2, totalModels: 2 };
  const pending = {
    integrationMode: 'direct', models, directMode,
    integration: { mode: 'direct', state: 'pending', reason: 'native_profile_pending',
      nativeImport: { state: 'requires-restart', reason: 'native_import_requires_restart', requiresRestart: true, restartDeferred: true, routeCleanupPending: true } },
  };
  render(pending);
  assert.equal(nodes['workspace-sync-state'].textContent, '需要重启 Kimi');
  assert.match(nodes['workspace-sync-note'].textContent, /直连配置已写入/);
  assert.match(nodes['workspace-sync-note'].textContent, /保留后台服务/);
  assert.doesNotMatch(nodes['workspace-sync-note'].textContent, /重试清理|切换收尾未完成/);
  assert.equal(nodes['workspace-restart'].hidden, false);
  const syncState = makeSyncState();
  assert.equal(syncState(pending).code, 'restart');
  assert.equal(syncState(pending).word, '需要重启 Kimi');
  assert.doesNotMatch(syncState(pending).word, /待写入/);
  assert.doesNotMatch(syncState(pending).note, /重试清理/);
  const connectionText = makeNativeConnectionText()(pending);
  assert.match(connectionText, /正常重启 Kimi 后完成应用/);
  assert.doesNotMatch(connectionText, /重试清理/);

  const ready = {
    ...pending,
    directMode: { ...pending.directMode, routeCleanupPending: false },
    integration: { ...pending.integration, state: 'ready', applied: true, adopted: true,
      nativeImport: { ...pending.integration.nativeImport, routeCleanupPending: false },
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a', 'conn/chat/model-b': 'byok-uuid/model-b' } },
  };
  render(ready);
  assert.equal(nodes['workspace-sync-state'].textContent, '已直连同步到 Kimi');
  assert.equal(nodes['workspace-restart'].hidden, true);
  assert.equal(syncState(ready).word, '直连已就绪');

  const awaitingAdoption = {
    ...ready,
    /* 受管进程已启动但还没采用配置：这才是「需要重启」的真实证据。 */
    integration: { ...ready.integration, adopted: false, desktop: { managed: true } },
  };
  render(awaitingAdoption);
  assert.equal(nodes['workspace-sync-state'].textContent, '需要重启 Kimi');
  assert.equal(nodes['workspace-restart'].hidden, false);
  assert.equal(syncState(awaitingAdoption).code, 'restart');
  assert.match(makeNativeConnectionText()(awaitingAdoption), /正常重启 Kimi 后完成应用/);

  /* 手动重启完成后 adopted=true：重启提示让位给切换收尾清理，同步入口恢复。 */
  const cleanupAfterRestart = {
    ...ready,
    directMode: { ...ready.directMode, routeCleanupPending: true },
    integration: { ...ready.integration, adopted: true, desktop: { managed: true },
      nativeImport: { ...ready.integration.nativeImport, routeCleanupPending: true } },
  };
  render(cleanupAfterRestart);
  assert.equal(nodes['workspace-sync-state'].textContent, '切换收尾未完成');
  assert.match(nodes['workspace-sync-note'].textContent, /重试清理/);
  assert.equal(nodes['workspace-restart'].hidden, true);
  assert.equal(syncState(cleanupAfterRestart).code, 'pending');
  assert.match(makeNativeConnectionText()(cleanupAfterRestart), /重试清理/);
});

test('direct failure codes normalize across native_import_ prefixes and dashed page codes', () => {
  const fn = compileFixture(
    [DIRECT_REASON_SOURCE, sourceFunction('normalizeReasonCode'), sourceFunction('directReasonText'),
      'return { normalizeReasonCode, directReasonText };'].join('\n'),
  )();
  assert.equal(fn.normalizeReasonCode('native_import_direct-preview-refused'), 'direct_preview_refused');
  assert.equal(fn.normalizeReasonCode('native_direct_mode_unsupported'), 'direct_mode_unsupported');
  assert.equal(fn.normalizeReasonCode('direct-preview-refused'), 'direct_preview_refused');
  assert.equal(fn.normalizeReasonCode('direct_preview_refused'), 'direct_preview_refused');
  assert.equal(fn.normalizeReasonCode(''), '');
  assert.equal(fn.normalizeReasonCode(undefined), '');

  /* 三种写法指向同一句中文，且都不直接把诊断码摆给用户。 */
  const preview = fn.directReasonText('native_import_direct-preview-refused');
  assert.equal(preview, fn.directReasonText('direct-preview-refused'));
  assert.equal(preview, fn.directReasonText('direct_preview_refused'));
  assert.match(preview, /拒绝/);
  assert.match(preview, /重新同步/);
  assert.doesNotMatch(preview, /direct_preview_refused/);

  const unsupported = fn.directReasonText('native_direct_mode_unsupported');
  assert.match(unsupported, /不支持直连模式/);
  assert.match(unsupported, /本机网关/);

  /* 主会话要收敛的失败码都要有明确下一步。 */
  const cases = {
    direct_gateway_disconnect_failed: /旧的网关配置尚未清理完成.*重新同步模型/,
    direct_disconnect_failed: /旧的模型配置尚未清理完成.*重新同步模型/,
    direct_import_failed: /稍后重试.*诊断排障/,
    direct_foreign_source: /先在 Kimi 中核对/,
    direct_mode_unsupported: /本机网关/,
    direct_preview_refused: /重新同步/,
  };
  for (const [code, pattern] of Object.entries(cases)) {
    const text = fn.directReasonText(code);
    assert.match(text, pattern, code + ' must explain the next step');
    assert.doesNotMatch(text, new RegExp(code), code + ' must not leak the raw code');
    /* 旧后端可能再包一层前缀、把下划线换成连字符。 */
    assert.equal(fn.directReasonText('native_import_' + code.replace(/_/g, '-')), text);
  }

  /* 断开失败不能说成「旧路由已断开」。 */
  for (const code of ['direct_gateway_disconnect_failed', 'direct_disconnect_failed', 'gateway_disconnect_failed']) {
    const text = fn.directReasonText(code);
    assert.match(text, /尚未清理完成/, code + ' must not claim the old route is gone');
    assert.doesNotMatch(text, /已经断开|已断开|不会再走/, code + ' must not claim success');
  }

  /* 真正未知的码不能被伪装成已知错误。 */
  assert.equal(fn.directReasonText('direct_some_new_failure'), '');
  assert.equal(fn.directReasonText('native_import_import-failed'), fn.directReasonText('import_failed'));
});

test('stripModelAliasPrefix removes gateway and UUID source prefixes but not custom names', () => {
  const fn = compileFixture(
    'MODEL_ALIAS_PREFIXES', 'MODEL_ALIAS_UUID_PREFIX',
    sourceFunction('stripModelAliasPrefix') + '\nreturn stripModelAliasPrefix;',
  )(['byok-kth-kimi/', 'byok-kth-resp/'], /^byok-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\//i);

  assert.equal(fn('byok-kth-kimi/conn/chat/model-a'), 'conn/chat/model-a');
  assert.equal(fn('byok-kth-resp/conn/resp/model-a'), 'conn/resp/model-a');
  assert.equal(fn('byok-3d8250d1-1234-5678-9abc-def012345678/conn/chat/model-a'), 'conn/chat/model-a');
  /* 用户自己的 byok- 命名不是别名，必须原样保留。 */
  assert.equal(fn('byok-custom/conn/chat/model-a'), 'byok-custom/conn/chat/model-a');
  assert.equal(fn('conn/chat/model-a'), 'conn/chat/model-a');
  assert.equal(fn(''), '');
  assert.equal(fn(undefined), undefined);
  /* 前缀后面为空时不能把整个名字吞掉。 */
  assert.equal(fn('byok-kth-kimi/'), 'byok-kth-kimi/');
});

test('resolveAlias unwraps prefixed aliases and falls back to the bare route id', () => {
  const state = { data: { models: [
    { id: 'conn/chat/model-a' },
    { id: 'conn/resp/model-b' },
    { id: 'byok-custom/conn/chat/model-c' },
  ] } };
  const code = [
    'const MODEL_ALIAS_PREFIXES = ["byok-kth-kimi/", "byok-kth-resp/"];',
    'const MODEL_ALIAS_UUID_PREFIX = /^byok-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\//i;',
    'const displayModelId = value => value;',
    sourceFunction('stripModelAliasPrefix'),
    sourceFunction('modelIndex'),
    sourceFunction('modelIdFromAlias'),
    sourceFunction('resolveAlias'),
    'return { resolveAlias, modelIdFromAlias };',
  ].join('\n');
  const { resolveAlias, modelIdFromAlias } = compileFixture('state', code)(state);

  assert.equal(resolveAlias('byok-kth-kimi/conn/chat/model-a'), 'conn/chat/model-a');
  assert.equal(resolveAlias('byok-kth-resp/conn/resp/model-b'), 'conn/resp/model-b');
  assert.equal(resolveAlias('byok-3d8250d1-1234-5678-9abc-def012345678/conn/chat/model-a'), 'conn/chat/model-a');
  /* 目录里没有的别名也要去掉前缀再显示，而不是把 UUID 摆给用户。 */
  assert.equal(resolveAlias('byok-3d8250d1-1234-5678-9abc-def012345678/conn/chat/gone'), 'conn/chat/gone');
  /* byok-custom/ 是真实存在的模型 ID，不能被当成别名剥离。 */
  assert.equal(resolveAlias('byok-custom/conn/chat/model-c'), 'byok-custom/conn/chat/model-c');
  assert.equal(modelIdFromAlias('byok-3d8250d1-1234-5678-9abc-def012345678/conn/resp/model-b'), 'conn/resp/model-b');
  assert.equal(modelIdFromAlias('byok-custom/conn/chat/nope'), null);
  assert.equal(resolveAlias(''), '');
});

test('subagent options, saved summaries and pool rows use names while preserving route ids as values', () => {
  const makeEl = (tag = 'div') => ({
    tag, className: '', textContent: '', dataset: {}, attrs: {}, children: [], hidden: false, disabled: false, type: '', value: '',
    setAttribute(key, value) { this.attrs[key] = String(value); },
    append(...nodes) { this.children.push(...nodes); },
    replaceChildren(...nodes) { this.children = nodes; },
  });
  const textOf = (node) => (node.textContent || '') + (node.children || []).map(textOf).join(' ');
  const models = [
    { id: 'magpie/kimi-group%2Fdeepseek-v4', name: 'DeepSeek V4', upstreamModelId: 'group/deepseek-v4', tools: true },
    { id: 'magpie/resp-glm', upstreamModelId: 'glm-5.3-flash', tools: true },
  ];
  const state = {
    data: { models }, subagentSaving: false,
    draft: { mode: 'pool', model: models[0].id, models: [{ id: models[0].id, description: '编码' }] },
  };
  const dom = { saPoolList: makeEl(), saPoolDefault: makeEl(), saPoolAdd: makeEl(),
    saRoleDefault: makeEl(), saRolePlan: makeEl(), saRoleCoder: makeEl(), saRoleExplore: makeEl(),
    saModel: makeEl(), saSavedSub: makeEl(), saSavedMode: makeEl() };
  const code = [
    sourceFunction('displayModelId'), sourceFunction('modelLabel'), sourceFunction('catalogModelLabel'),
    'const SUBAGENT_ROLES = [{ key: "plan" }, { key: "coder" }, { key: "explore" }];',
    'const POLICY_MODE_WORD = {}; const POLICY_TRANSPORT_WORD = {}; const RUNTIME_STATE = {};',
    'const configReady = () => true; const isInFlight = () => false; const isCapable = model => model?.tools === true;',
    'const declaredEfforts = () => []; const findModel = id => state.data.models.find(model => model.id === id) || null;',
    'const capableModels = () => state.data.models.filter(model => model.tools === true);',
    'const setText = (node, text) => { if (node) node.textContent = text; };',
    'const setHidden = (node, hidden) => { if (node) node.hidden = Boolean(hidden); };',
    'const setDot = () => {}; const renderErrorList = () => {}; const iconUse = () => makeEl();',
    'const fmtCount = String; const fmtTime = String;',
    sourceFunction('poolDraftIds'), sourceFunction('emptyRoles'), sourceFunction('normalizeRoles'),
    'const evaluateSubagentDraft = () => ({ problems: [], notes: [] });',
    'const evaluateBinding = () => ({});',
    'const modelIdFromAlias = () => null; const resolveAlias = () => null;',
    sourceFunction('syncSelectOptions'), sourceFunction('renderPoolList'),
    sourceFunction('savedTarget'),
    sourceFunction('renderSubagents').replace(sourceFunction('renderPoolList'), ''),
    'return renderSubagents;',
  ].join('\n');
  const render = compileFixture('state', 'dom', 'document', 'makeEl', code)(state, dom, { createElement: makeEl }, makeEl);
  const data = state.data = {
    configuration: { state: 'ready' }, models,
    subagents: { configured: { mode: 'pool', model: models[0].id,
      models: [{ id: models[0].id, description: '编码' }], roles: { plan: models[0].id } }, policy: {}, runtime: {} },
  };
  render();
  for (const select of [dom.saRoleDefault, dom.saPoolAdd, dom.saPoolDefault]) {
    const named = select.children.find((node) => node.value === models[0].id);
    if (named) {
      assert.equal(named.textContent, 'DeepSeek V4');
      assert.equal(named.textContent.includes('magpie/'), false);
    }
    const unnamed = select.children.find((node) => node.value === models[1].id);
    if (unnamed) assert.equal(unnamed.textContent, 'glm-5.3-flash');
  }
  assert.equal(textOf(dom.saPoolList).includes('magpie/'), false);
  assert.match(textOf(dom.saPoolList), /DeepSeek V4/);
  assert.match(dom.saSavedSub.textContent, /默认 DeepSeek V4/);
  assert.doesNotMatch(dom.saSavedSub.textContent, /magpie\//);
  state.data = { ...data, models: models.map((model) => model.id === models[0].id ? { ...model, name: 'DeepSeek 新名称' } : model) };
  render();
  assert.match(textOf(dom.saPoolList), /DeepSeek 新名称/);
  assert.doesNotMatch(textOf(dom.saPoolList), /DeepSeek V4/);

  const overviewDom = { overviewSubagentsDot: {}, overviewSubagentsValue: {}, overviewSubagentsNote: {} };
  const renderOverview = compileFixture('dom', 'POLICY_MODE_WORD', 'setDot', 'setText', 'fmtCount',
    [sourceFunction('displayModelId'), sourceFunction('modelLabel'), sourceFunction('catalogModelLabel'),
      sourceFunction('renderOverviewSubagents'), 'return renderOverviewSubagents;'].join('\n'))(
    overviewDom, {}, () => {}, (node, text) => { node.textContent = text; }, String,
  );
  renderOverview({ models, subagents: { configured: { mode: 'force', model: models[0].id }, policy: {}, runtime: { state: 'file-applied' } } });
  assert.equal(overviewDom.overviewSubagentsValue.textContent, '固定 · DeepSeek V4');
  assert.doesNotMatch(overviewDom.overviewSubagentsValue.textContent, /magpie\//);
  assert.doesNotMatch(overviewDom.overviewSubagentsNote.textContent, /config\.toml|模型页底部/);

  renderOverview({ models, subagents: { configured: { mode: 'inherit' }, policy: {}, runtime: {} } });
  assert.match(overviewDom.overviewSubagentsNote.textContent, /「模型 → 子代理角色」/);
  assert.doesNotMatch(overviewDom.overviewSubagentsNote.textContent, /config\.toml|模型页底部/);

  renderOverview({ models, subagents: { configured: { mode: 'pool', model: models[0].id, models: [models[0].id], roles: { coder: models[0].id } }, policy: {}, runtime: { state: 'file-applied' } } });
  assert.doesNotMatch(overviewDom.overviewSubagentsNote.textContent, /config\.toml|模型页底部/);
});

test('the overview budget banner appears in gateway mode and stays hidden in direct mode', () => {
  const dom = { budgetBanner: { hidden: true, dataset: {} }, budgetBannerText: {} };
  const render = compileFixture('dom', `
    const state = {};
    const $ = id => id === 'budget-banner' ? dom.budgetBanner : null;
    const restartBannerState = () => null;
    ${sourceFunction('budgetNotice')}
    ${sourceFunction('renderShell')}
    return renderShell;
  `)(dom);
  const data = { gateway: { state: 'running' }, budget: { enabled: true, spend: { daily: { reached: true, action: 'block' } } } };
  render({ ...data, integrationMode: 'direct' });
  assert.equal(dom.budgetBanner.hidden, true);
  assert.equal(dom.budgetBannerText.textContent, '');
  render(data);
  assert.equal(dom.budgetBanner.hidden, false);
  assert.match(dom.budgetBannerText.textContent, /今日已达到费用上限.*新对话请求已暂停/);
  const blocked = { ...data, metrics: { recent: [{ status: 429, error: 'budget_limit_reached' }] } };
  assert.deepEqual(integration.computeOverviewIssue(blocked).action, { type: 'budget' });
});

function makeIntegrationModeEnv({ saveMode } = {}) {
  const events = new Map();
  const document = { activeElement: null, addEventListener(type, fn) { events.set(type, fn); } };
  const makeControl = (id) => ({
    id, textContent: '', hidden: false, disabled: false, dataset: {}, children: [], setAttribute() {},
    append(...nodes) { this.children.push(...nodes); },
    replaceChildren(...nodes) { this.children = nodes; },
    classList: { add() {}, toggle() {} },
    listeners: {}, addEventListener(name, listener) { this.listeners[name] = listener; },
    fire(name, event = {}) { return this.listeners[name]?.({ target: this, ...event }); },
    focus() { document.activeElement = this; },
  });
  document.createElement = makeControl;
  const timers = new Map();
  let timerIndex = 0;
  const window = {
    setTimeout(callback, delay) { timers.set(++timerIndex, { callback, delay }); return timerIndex; },
    clearTimeout(id) { timers.delete(id); },
  };
  const posts = [];
  const adopted = [];
  const state = { pendingAction: null, modelsSaving: false, connsSaving: false, integrationModeConfirm: null };
  const nodes = {};
  for (const id of ['integration-mode-state', 'direct-mode-notice', 'direct-mode-support', 'direct-mode-hosts',
    'native-sync-label', 'native-sync', 'native-recover', 'integration-mode-group', 'integration-mode-confirm',
    'integration-mode-confirm-text', 'integration-mode-cancel', 'integration-mode-submit']) {
    nodes[id] = makeControl(id);
  }
  nodes['native-sync'].dataset.action = 'connect-kimi';
  nodes['native-recover'].dataset.action = 'prepare-native';
  nodes['integration-mode-confirm'].hidden = true;
  const dom = {
    modeGateway: { ...makeControl('mode-gateway'), name: 'integration-mode', value: 'gateway', checked: true },
    modeDirect: { ...makeControl('mode-direct'), name: 'integration-mode', value: 'direct', checked: false },
    integrationModeGroup: nodes['integration-mode-group'],
    integrationModeConfirm: nodes['integration-mode-confirm'],
    integrationModeConfirmText: nodes['integration-mode-confirm-text'],
    integrationModeCancel: nodes['integration-mode-cancel'],
    integrationModeSubmit: nodes['integration-mode-submit'],
    integrationModeState: nodes['integration-mode-state'],
    nativeSyncLabel: nodes['native-sync-label'],
    nativeSync: nodes['native-sync'],
    nativeRecover: nodes['native-recover'],
    directModeNotice: nodes['direct-mode-notice'],
    directModeSupport: nodes['direct-mode-support'],
    directModeHosts: nodes['direct-mode-hosts'],
    directModeBypassed: null,
    directModeSkipped: null,
  };
  dom.integrationModeConfirm.contains = node => dom.integrationModeConfirm.children[1]?.children.includes(node);
  state.actionButtons = [dom.nativeSync, dom.nativeRecover];
  const request = async (path, options) => {
    posts.push([path, options]);
    if (saveMode) return saveMode(options.body);
    return { state: { ...state.data, integrationMode: options.body.mode, revision: 'saved' } };
  };
  const app = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  const code = [
    'let integrationModeSaving = null, integrationModeSavedCallback = null;',
    'const setTimeout = window.setTimeout, clearTimeout = window.clearTimeout;',
    'const INTEGRATION_MODES = ["gateway", "direct"];',
    'const API = { integrationMode: "/api/integration-mode" };',
    'const showToast = () => {};',
    'const handleSaveFailure = error => { throw error; };',
    'const adoptState = (data, options) => { state.data = data; adopted.push(options); };',
    'const renderAll = () => { renderIntegrationMode(state.data); renderActions(state.data); };',
    'const onboardBusy = () => false;',
    'const renderOnboard = () => {};',
    'const renderOnboardOverview = () => {};',
    'const clearDisconnectConfirm = () => {};',
    'const configReady = () => true;',
    'const ACTION_LABEL = {};',
    'const setText = (element, text) => { if (element) element.textContent = text; };',
    'const setHidden = (element, hidden) => { if (element) element.hidden = Boolean(hidden); };',
    'const displayModelId = id => id;',
    'const DIRECT_BYPASS_WORD = {};',
    'const DIRECT_SKIP_REASON = {};',
    sourceFunction('isInFlight'),
    ...['integrationModeBusy', 'integrationModeContext', 'clearIntegrationModeConfirm', 'cancelIntegrationModeConfirm',
      'requestIntegrationModeConfirm', 'confirmIntegrationMode', 'renderIntegrationMode', 'chooseIntegrationMode'].map(sourceFunction),
    sourceFunction('renderActions'),
    app.slice(app.indexOf('  const onIntegrationModeSaved'), app.indexOf('  /* 子代理设置 */')),
    'return { renderIntegrationMode, renderActions, getActiveConfirm };',
  ].join('\n');
  const renderers = compileFixture('dom', 'state', 'request', 'window', 'document', 'adopted', code)(dom, state, request, window, document, adopted);
  const render = data => {
    state.data = data;
    renderers.renderIntegrationMode(data);
    renderers.renderActions(data);
  };
  const choose = (mode) => dom.integrationModeGroup.fire('change', {
    target: mode === 'gateway' ? dom.modeGateway : mode === 'direct' ? dom.modeDirect : { name: 'integration-mode', value: mode },
  });
  return {
    nodes, dom, renderers, render, state, document, timers, posts, adopted, choose,
    get confirm() { return dom.integrationModeConfirm.children[1]?.children; },
    get copy() { return dom.integrationModeConfirm.children[0]?.children.at(-1).textContent; },
    get timer() { return renderers.getActiveConfirm()?.timer; },
    escape() { events.get('keydown')?.({ key: 'Escape', preventDefault() {}, stopPropagation() {} }); },
  };
}

test('the settings notice and sync button both name the pending cleanup', () => {
  const { nodes, render } = makeIntegrationModeEnv();

  const models = [{ id: 'conn/resp/model-a' }];
  const base = {
    integrationMode: 'direct',
    models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true,
      eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1, routeCleanupPending: true },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } },
  };
  render(base);
  assert.equal(nodes['direct-mode-notice'].hidden, false);
  assert.equal(nodes['direct-mode-notice'].dataset.tone, 'warn');
  assert.match(nodes['direct-mode-support'].textContent, /切换收尾未完成/);
  assert.match(nodes['direct-mode-hosts'].textContent, /完成清理|重试清理/);
  assert.match(nodes['direct-mode-hosts'].textContent, /不要退出后台服务/);
  /* 按钮说的也是重试清理，不是「写入直连配置」。 */
  assert.equal(nodes['native-sync-label'].textContent, '重试清理旧配置并同步');

  /* 收尾完成后回到原来的说明与按钮文案。 */
  render({ ...base, directMode: { ...base.directMode, routeCleanupPending: false } });
  assert.equal(nodes['direct-mode-notice'].dataset.tone, 'neutral');
  assert.match(nodes['direct-mode-support'].textContent, /支持直连.*已同步完成|直连模型已写入/);
  assert.equal(nodes['native-sync-label'].textContent, '写入直连配置并同步');

  /* 版本不支持时仍是原来的告警说明。 */
  render({ ...base, directMode: { ...base.directMode, supported: false, routeCleanupPending: false } });
  assert.equal(nodes['direct-mode-notice'].dataset.tone, 'warn');
  assert.match(nodes['direct-mode-support'].textContent, /不支持直连模式/);

  const deferredRestart = {
    ...base,
    integration: { mode: 'direct', state: 'pending',
      nativeImport: { state: 'requires-restart', requiresRestart: true, restartDeferred: true, routeCleanupPending: true } },
  };
  const awaitingAdoption = {
    ...base,
    /* 只有受管进程尚未采用配置才应进入重启态；未托管/未运行不在此列。 */
    integration: { ...base.integration, adopted: false, desktop: { managed: true } },
  };
  for (const restarting of [deferredRestart, awaitingAdoption]) {
    render(restarting);
    assert.equal(nodes['direct-mode-notice'].dataset.tone, 'warn');
    assert.match(nodes['direct-mode-support'].textContent, /重启一次 Kimi/);
    assert.match(nodes['direct-mode-hosts'].textContent, /重启完成前请保持后台服务运行/);
    assert.doesNotMatch(nodes['direct-mode-hosts'].textContent, /重试清理/);
    assert.equal(nodes['native-sync-label'].textContent, '等待重启 Kimi');
    assert.equal(nodes['native-sync'].disabled, true, 'renderActions must not re-enable sync');
    assert.equal(nodes['native-recover'].disabled, true, 'prepare-native must not trigger another import either');
  }

  render(base);
  assert.equal(nodes['native-sync-label'].textContent, '重试清理旧配置并同步');
  assert.equal(nodes['native-sync'].disabled, false);
  assert.equal(nodes['native-recover'].disabled, false, 'cleanup after a manual restart must keep the recovery entry');
  assert.match(nodes['direct-mode-support'].textContent, /切换收尾未完成/);
  assert.match(nodes['direct-mode-hosts'].textContent, /完成清理|重试清理/);
});

test('a saved gateway mode reports the unfinished direct cleanup and obeys a deferred restart receipt', () => {
  const syncState = makeSyncState();
  const connectionText = makeNativeConnectionText();
  const { render: renderWorkspace, nodes: workspace } = makeWorkspaceSyncEnv();
  const { nodes, render } = makeIntegrationModeEnv();

  const models = [{ id: 'conn/resp/model-a' }];
  const directMode = { mode: 'gateway', supported: true, staticHostsReady: false,
    eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1, routeCleanupPending: true };
  const integration = {
    mode: 'gateway', state: 'ready', applied: true, adopted: true,
    aliases: { 'conn/resp/model-a': 'byok-gateway/model-a' },
    readback: { modelAliases: { 'conn/resp/model-a': 'byok-gateway/model-a' } },
    nativeImport: { routeCleanupPending: true },
  };
  const cleanup = { integrationMode: 'gateway', models, directMode, integration };

  /* Direct → Gateway 切换收尾：不能因为 readback/applied 就绿色显示已同步。 */
  const verdict = syncState(cleanup);
  assert.equal(verdict.code, 'pending');
  assert.equal(verdict.word, '切换收尾未完成');
  assert.match(verdict.note, /旧的服务商来源/);
  assert.match(verdict.note, /重试清理旧来源并同步/);
  assert.match(verdict.note, /不要退出后台服务/);
  assert.doesNotMatch(verdict.word, /已同步|已核对目录/);

  /* directMode 行与回执里的任一条证据都必须生效。 */
  for (const variant of [
    { ...cleanup, directMode: { ...directMode, routeCleanupPending: true }, integration: { ...integration, nativeImport: {} } },
    { ...cleanup, directMode: { ...directMode, routeCleanupPending: false }, integration: { ...integration, nativeImport: { routeCleanupPending: true } } },
    { ...cleanup, directMode: { ...directMode, routeCleanupPending: false }, integration: { ...integration, nativeImport: { reason: 'route_cleanup_pending' } } },
  ]) {
    assert.equal(syncState(variant).word, '切换收尾未完成');
  }

  /* 读回成功或 synchronized 都不能盖过收尾标记：绿色结论必须让位。 */
  assert.equal(syncState(cleanup).code, 'pending');
  const synchronized = { ...cleanup, integration: { ...integration, state: 'synchronized' } };
  assert.equal(syncState(synchronized).code, 'pending');
  assert.equal(syncState(synchronized).word, '切换收尾未完成');

  renderWorkspace(cleanup);
  assert.equal(workspace['workspace-sync-state'].textContent, '切换收尾未完成');
  assert.match(workspace['workspace-sync-note'].textContent, /重试清理旧来源并同步/);
  assert.equal(workspace['workspace-restart'].hidden, true);

  assert.match(connectionText(cleanup), /切换收尾未完成/);
  assert.match(connectionText(cleanup), /重试清理旧来源并同步/);

  /* 设置页：状态行与按钮都提示清理，且同步与恢复入口保持可用。 */
  render(cleanup);
  assert.equal(nodes['direct-mode-notice'].hidden, true);
  assert.equal(nodes['integration-mode-state'].hidden, false);
  assert.match(nodes['integration-mode-state'].textContent, /切换收尾未完成/);
  assert.match(nodes['integration-mode-state'].textContent, /重试清理并同步/);
  assert.equal(nodes['native-sync-label'].textContent, '重试清理旧配置并同步');
  assert.equal(nodes['native-sync'].disabled, false);
  assert.equal(nodes['native-recover'].disabled, false);

  /* 清理完成：网关原文案恢复为绿色已同步。 */
  const clean = {
    ...cleanup,
    directMode: { ...directMode, routeCleanupPending: false },
    integration: { ...integration, nativeImport: {} },
  };
  assert.equal(syncState(clean).code, 'synced');
  renderWorkspace(clean);
  assert.equal(workspace['workspace-sync-state'].textContent, '已同步到 Kimi Work');
  render(clean);
  assert.equal(nodes['integration-mode-state'].hidden, true);
  assert.equal(nodes['native-sync-label'].textContent, '重新同步模型');
  assert.equal(nodes['native-sync'].disabled, false);

  const unmanagedRestart = {
    ...clean,
    kimiProcess: { running: true },
    integration: { ...clean.integration, adopted: false, desktop: { managed: false },
      nativeImport: { state: 'requires-restart', requiresRestart: true, restartDeferred: true } },
  };
  assert.equal(syncState(unmanagedRestart).code, 'synced');
  assert.doesNotMatch(syncState(unmanagedRestart).word, /重启/);
  renderWorkspace(unmanagedRestart);
  assert.equal(workspace['workspace-sync-state'].textContent, '已同步到 Kimi Work');
  assert.equal(workspace['workspace-restart'].hidden, true);
  assert.match(workspace['workspace-sync-note'].textContent, /直接从桌面打开/);
  renderWorkspace({ ...unmanagedRestart, kimiProcess: { running: false } });
  assert.equal(workspace['workspace-sync-state'].textContent, '已同步到 Kimi Work');
  assert.match(workspace['workspace-sync-note'].textContent, /打开 Kimi 后/);
  assert.equal(workspace['workspace-restart'].hidden, true);
  assert.doesNotMatch(connectionText(unmanagedRestart), /需要重启|等待.*重启/);
  assert.match(connectionText(unmanagedRestart), /直接从桌面打开/);
  render(unmanagedRestart);
  assert.equal(nodes['integration-mode-state'].hidden, true);
  assert.notEqual(nodes['native-sync-label'].textContent, '等待重启 Kimi');
  const unmanagedCleanup = {
    ...cleanup,
    kimiProcess: { running: true },
    integration: { ...cleanup.integration, adopted: false, desktop: { managed: false },
      nativeImport: { state: 'requires-restart', requiresRestart: true, restartDeferred: true, routeCleanupPending: true } },
  };
  assert.equal(syncState(unmanagedCleanup).code, 'pending');
  assert.equal(syncState(unmanagedCleanup).word, '切换收尾未完成');

  /* deferred 回执优先于清理提示；state=requires-restart 单独也成立。
     回执要求重启时 adopted 必为 false（重启尚未发生）。 */
  for (const receipt of [
    { state: 'requires-restart', requiresRestart: true, restartDeferred: true, routeCleanupPending: true },
    { state: 'requires-restart', routeCleanupPending: true },
  ]) {
    const deferred = { ...cleanup, integration: { ...integration, adopted: false, nativeImport: receipt } };
    const deferredVerdict = syncState(deferred);
    assert.equal(deferredVerdict.code, 'restart');
    assert.equal(deferredVerdict.word, '等待 Kimi 重启');
    assert.doesNotMatch(deferredVerdict.note, /重试清理|切换收尾/);

    renderWorkspace(deferred);
    assert.equal(workspace['workspace-sync-state'].textContent, '需要重启 Kimi');
    assert.match(workspace['workspace-sync-note'].textContent, /正常重启 Kimi/);
    assert.doesNotMatch(workspace['workspace-sync-note'].textContent, /重试清理|切换收尾/);
    assert.equal(workspace['workspace-restart'].hidden, false);

    assert.match(connectionText(deferred), /重启 Kimi Work/);
    assert.doesNotMatch(connectionText(deferred), /重试清理/);

    render(deferred);
    assert.match(nodes['integration-mode-state'].textContent, /正常重启 Kimi/);
    assert.equal(nodes['native-sync-label'].textContent, '等待重启 Kimi');
    /* 网关模式没有可锁定的直连导入：按钮保持可用，避免旧回执永久挡住重试。 */
    assert.equal(nodes['native-sync'].disabled, false);
    assert.equal(nodes['native-recover'].disabled, false);
  }

  /* 重启回执优先于「已读回」这条绿色结论。 */
  const restartOverReadback = {
    ...cleanup,
    directMode: { ...directMode, routeCleanupPending: false },
    integration: { ...integration, state: 'ready', adopted: false, nativeImport: { requiresRestart: true } },
  };
  assert.equal(syncState(restartOverReadback).code, 'restart');
  assert.equal(syncState(restartOverReadback).word, '等待 Kimi 重启');
});

/* ---------- 升级后的需要系统授权读取密钥 ---------- */

function makeCredentialEnv() {
  const copy = source.slice(source.indexOf('const APPLY_COPY ='), source.indexOf('\nconst APPLY_REFUSAL ='));
  const blockedCodes = sourceFunction('CREDENTIAL_VAULT_BLOCKED');
  const state = { pendingAction: null, applyUnsupported: false };
  const dom = { restartHead: {}, applyVerdict: {}, applyVerdictDot: {}, applyVerdictWord: {}, applyVerdictNote: {}, applyButton: {} };
  const code = `
    ${copy}
    ${blockedCodes}
    const connectionsChanged = () => false;
    const isInFlight = op => op?.state === 'running';
    const setText = (element, text) => { element.textContent = text; };
    const setHidden = (element, hidden) => { element.hidden = hidden; };
    const setDot = () => {};
        ${sourceFunction('credentialAuthPending')}
    ${sourceFunction('connectionRowsOf')}
    ${sourceFunction('connectionKeyText')}
    ${sourceFunction('isManagedBackend')}
        ${sourceFunction('applyState')}
    ${sourceFunction('renderApply')}
    return { applyState, credentialAuthPending, connectionKeyText, isManagedBackend, renderApply };
  `;
  const fn = compileFixture('state', 'dom', code)(state, dom);
  return { ...fn, dom };
}

test('a cancelled or denied system authorization is reported as what actually happened', () => {
  const { applyState, renderApply, dom } = makeCredentialEnv();
  const failed = (reason) => ({
    connections: { restartRequired: false, apply: { state: 'failed', reason: 'credentials_unavailable' } },
    operation: { action: 'apply-connections', state: 'failed', reason },
  });

  /* 取消：不是失败，也不是 Key 丢失；保留重试入口。 */
  const cancelled = applyState(failed('credential_authorization_cancelled'));
  assert.equal(cancelled.word, '已取消系统授权');
  assert.equal(cancelled.credential, true);
  assert.match(cancelled.note, /均未变动/);
  assert.match(cancelled.note, /重新授权并应用.*完成授权/);
  assert.doesNotMatch(cancelled.note, /密钥未保存/);
  renderApply(failed('credential_authorization_cancelled'));
  assert.equal(dom.applyButton.hidden, false);
  assert.equal(dom.applyButton.textContent, '重新授权并应用');

  /* 拒绝：说明未获授权，仍可重来。 */
  assert.equal(applyState(failed('credential_authorization_failed')).word, '系统未允许读取密钥');

  /* 钥匙串锁定：给出解锁后再重试的下一步。 */
  const locked = applyState(failed('credential_keychain_locked'));
  assert.equal(locked.word, '系统钥匙串已锁定');
  assert.match(locked.note, /解锁/);

  /* 无 GUI 会话：指向应用窗口，而不是让人重输 Key。 */
  const session = applyState(failed('credential_session_unavailable'));
  assert.equal(session.word, '当前环境无法弹出授权窗口');
  assert.match(session.note, /应用窗口/);
  assert.equal(applyState(failed('credential_keychain_unavailable')).word, '系统钥匙串暂不可用');
  assert.equal(applyState(failed('credential_authorization_required')).word, '需要系统授权读取密钥');

  /* 轮询里只有全局 reason 时，仍回落到待授权。 */
  assert.equal(applyState({
    connections: { restartRequired: false, apply: { state: 'failed', reason: 'credentials_unavailable' } },
  }).word, '需要系统授权读取密钥');

  /* 没失败时不受影响。 */
  assert.equal(applyState({ connections: { restartRequired: false, apply: { state: 'applied' } } }).word, '已生效');
});

test('a connection row says the saved key needs authorization instead of asking for a new key', () => {
  const { connectionKeyText } = makeCredentialEnv();
  for (const code of ['credential_authorization_required', 'credential_keychain_locked',
    'credential_keychain_unavailable', 'credential_session_unavailable']) {
    const text = connectionKeyText({ credentialError: code });
    assert.match(text, /重新授权并应用/, code + ' must point at the authorization entry');
    assert.doesNotMatch(text, /重新输入/, code + ' must not ask for a new key');
  }
  assert.match(connectionKeyText({ credentialError: 'credential_store_corrupt' }), /重新填写后保存/);
  assert.equal(connectionKeyText({ credentialError: 'credential_missing' }), '已保存的 API Key 无法读取，请点击编辑重新填写后保存');
  assert.equal(connectionKeyText({ apiKeySet: true, credentialError: 'credential_authorization_required' }), 'API Key 已就绪');
});

test('an update that leaves credentials unreadable is not reported as fully ready', () => {
  const blockedCodes = sourceFunction('CREDENTIAL_VAULT_BLOCKED');
  const verdict = compileFixture(
    `${blockedCodes}\n${sourceFunction('connectionRowsOf')}\n${sourceFunction('credentialAuthPending')}\n${sourceFunction('updateCompletionVerdict')}\nreturn updateCompletionVerdict;`,
  )();
  const blocked = { connections: { saved: [{ id: 'c1', credentialError: 'credential_authorization_required' }] } };
  const ready = { connections: { saved: [{ id: 'c1', apiKeySet: true }] } };

  const pending = verdict({ ...blocked, updates: { currentVersion: '1.1.0' } }, '版本替换');
  assert.equal(pending.complete, false);
  assert.equal(pending.tone, 'warn');
  assert.match(pending.text, /1\.1\.0/);
  assert.match(pending.text, /授权并迁移旧密钥/);
  assert.match(pending.text, /始终允许/);
  assert.doesNotMatch(pending.text, /^版本替换已完成，当前版本 1\.1\.0。$/);

  /* 凭据可读时保留原来的正常完成提示，绿色不降级。 */
  const done = verdict({ ...ready, updates: { currentVersion: '1.1.0' } }, '版本替换');
  assert.equal(done.complete, true);
  assert.equal(done.tone, 'ok');
  assert.equal(done.text, '版本替换已完成，当前版本 1.1.0。');
});

test('the shell banner promotes one direct restart action and keeps the credential prompt', () => {
  const blockedCodes = sourceFunction('CREDENTIAL_VAULT_BLOCKED');
  const nodes = {
    'restart-banner': { textContent: '', hidden: true },
    'restart-banner-text': { textContent: '', hidden: true },
    'restart-banner-link': { textContent: '', hidden: false, dataset: {}, setAttribute() {} },
  };
  const dom = {
    railGatewayDot: {}, railGatewayText: {}, railGatewayUrl: {}, sync: {},
    restartBanner: nodes['restart-banner'], restartBannerText: nodes['restart-banner-text'],
    restartBannerLink: nodes['restart-banner-link'],
    navModelCount: {}, budgetBanner: {}, budgetBannerText: {},
  };
  const renderShell = compileFixture('dom', `${blockedCodes}
    const state = { lastSync: 0, pendingAction: null };
    const setText = (element, text) => { if (element) element.textContent = text; };
    const setHidden = (element, hidden) => { if (element) element.hidden = hidden; };
    const setDot = () => {};
    const fmtTime = () => '12:00:00';
    const fmtCount = v => String(v);
    const savedIntegrationMode = data => data?.integrationMode === 'direct' ? 'direct' : 'gateway';
    const budgetNotice = () => '';
    const budgetNoticeFrom = budgetNotice;
    ${sourceFunction('isInFlight')}
    ${sourceFunction('modelTakeoverRemoved')}
    ${sourceFunction('directModeOf')}
    ${sourceFunction('directHasNoEligibleModels')}
    ${sourceFunction('nativeRestartReceipt')}
    ${sourceFunction('credentialAuthPending')}
    ${sourceFunction('connectionRowsOf')}
    ${sourceFunction('autoSyncOf')}
    ${sourceFunction('syncNeedsImport')}
    ${sourceFunction('restartBannerState')}
    ${sourceFunction('renderShell')}
    return renderShell;`)(dom);

  /* 配置未变更、旧凭据待授权：横幅保留，并指向模型页重授权。 */
  renderShell({ gateway: { state: 'running' }, configuration: { state: 'ready' },
    connections: { saved: [{ id: 'c1', credentialError: 'credential_authorization_required' }] } });
  assert.equal(nodes['restart-banner'].hidden, false);
  assert.match(nodes['restart-banner-text'].textContent, /已保存的服务商 API Key 暂时无法读取/);
  assert.match(nodes['restart-banner-text'].textContent, /「模型」页/);
  assert.equal(nodes['restart-banner-link'].textContent, '前往模型页处理');
  assert.equal(nodes['restart-banner-link'].dataset.bannerAction, 'models');

  /* 仅配置文件状态变化不再要求去模型页点「应用已保存的连接」。 */
  renderShell({ gateway: { state: 'running' }, configuration: { state: 'changed' },
    connections: { saved: [{ id: 'c1', apiKeySet: true }] } });
  assert.equal(nodes['restart-banner'].hidden, true);

  /* 自动同步要求重启刷新菜单：按钮直接是「立即重启 Kimi 生效」。 */
  renderShell({ gateway: { state: 'running' }, models: [{ id: 'a' }],
    kimiProcess: { running: true },
    integration: { autoSync: { state: 'requires_restart' }, desktop: { managed: true } },
    connections: { saved: [] } });
  assert.equal(nodes['restart-banner'].hidden, false);
  assert.equal(nodes['restart-banner-text'].textContent, '模型菜单已更新，重启 Kimi Work 后即可在下拉框看到最新变化。');
  assert.equal(nodes['restart-banner-link'].textContent, '立即重启 Kimi 生效');
  assert.equal(nodes['restart-banner-link'].dataset.bannerAction, 'restart-kimi');

  /* 外部启动的 Kimi 正在运行：同一入口改为「重启并接管 Kimi 生效」。 */
  renderShell({ gateway: { state: 'running' }, models: [{ id: 'a' }],
    kimiProcess: { running: true, state: 'running' },
    integration: { autoSync: { state: 'waiting_unmanaged' }, desktop: { managed: false } },
    connections: { saved: [] } });
  assert.equal(nodes['restart-banner'].hidden, false);
  assert.match(nodes['restart-banner-text'].textContent, /从桌面直接打开的 Kimi/);
  assert.equal(nodes['restart-banner-link'].textContent, '重启并连接 Kimi');
  assert.equal(nodes['restart-banner-link'].dataset.bannerAction, 'restart-kimi');

  renderShell({ gateway: { state: 'running' }, models: [{ id: 'a' }],
    kimiProcess: { running: true },
    integration: { autoSync: { state: 'synced' }, desktop: { managed: true }, adopted: true },
    connections: { saved: [] } });
  assert.equal(nodes['restart-banner'].hidden, true);

  /* 点击横幅不再先跳页面：restart-kimi 两种文案都直接走 runAction。 */
  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  const start = appText.indexOf("dom.restartBannerLink?.addEventListener('click'");
  assert.notEqual(start, -1);
  const handler = appText.slice(start, appText.indexOf('});', start) + 3);
  assert.match(handler, /runAction\('restart-kimi'\)/);
  assert.doesNotMatch(handler, /setSubtab\('models'/);
});

test('local credential failures explain recovery instead of requesting keychain authorization', () => {
  const start = source.indexOf('const ERROR_HINT = {');
  assert.notEqual(start, -1);
  const end = source.indexOf('\n};', start);
  assert.notEqual(end, -1);
  const hints = compileFixture(`${source.slice(start, end + 3)}; return ERROR_HINT;`)();
  assert.match(hints.credential_master_key_invalid, /请勿删除数据目录.*从备份恢复/);
  assert.match(hints.credential_readback_mismatch, /未生效数据已清理/);
  const keyText = compileFixture('CREDENTIAL_VAULT_BLOCKED',
    `${sourceFunction('connectionKeyText')}; return connectionKeyText;`)([]);
  const message = keyText({ credentialError: 'credential_master_key_invalid' });
  assert.match(message, /保留应用数据/);
  assert.doesNotMatch(message, /重新授权/);
});

test('renderUpdates displays dual-source mirror status and safe release page links', () => {
  assert.match(htmlSource, /id="upd-release-link"[^>]*target="_blank"[^>]*rel="noopener noreferrer"[^>]*>查看更新说明<\/a>/);
  assert.doesNotMatch(htmlSource, /前往 GitHub/);

  const makeEl = () => ({
    textContent: '',
    hidden: false,
    disabled: false,
    checked: false,
    value: '',
    style: {},
    dataset: {},
    attrs: {},
    classes: new Set(),
    classList: { toggle(name, on) { if (on) this.classes.add(name); else this.classes.delete(name); } },
    setAttribute(name, value) { this.attrs[name] = String(value); },
    removeAttribute(name) { delete this.attrs[name]; },
  });
  const ids = [
    'upd-current', 'upd-current-sub', 'upd-state-dot', 'upd-state-word', 'upd-last-check', 'upd-source',
    'upd-channel', 'upd-auto-check', 'upd-release-box', 'upd-release-title', 'upd-release-notes',
    'update-top-banner', 'update-top-banner-text', 'overview-update-card', 'overview-update-title', 'overview-update-notes',
    'upd-progress-wrap', 'upd-progress-bar', 'upd-progress-label',
    'upd-error-box', 'upd-error-msg', 'upd-error-next', 'upd-error-detail',
    'upd-history-note', 'upd-check', 'upd-download', 'upd-cancel', 'upd-rollback', 'upd-release-link',
  ];
  const nodes = Object.fromEntries(ids.map(id => [id, makeEl()]));
  for (const el of Object.values(nodes)) {
    el.classList = { toggle(name, on) { if (on) el.classes.add(name); else el.classes.delete(name); } };
  }
  const $ = id => nodes[id] || null;
  const document = { activeElement: null };
  const state = { view: 'maintenance' };
  const renderUpdates = compileFixture('$', 'document', 'state', 'setDot', 'setText', 'fmtTime', `
    const credentialAuthPending = () => false;
    const scheduleUpdateFastPoll = () => {};
    const waitForUpdateReconnect = () => {};
    ${sourceFunction('fmtBytes')}
    ${sourceFunction('normalizeUpdateSourceKind')}
    ${sourceFunction('updateSourceLabel')}
    ${sourceFunction('safeHttpUrl')}
    ${sourceFunction('updateStateSummary')}
    ${sourceFunction('renderUpdates')}
    return renderUpdates;
  `)($, document, state, (el, tone) => { if (el) el.dataset.tone = tone; }, (el, text) => { if (el) el.textContent = text; }, () => '12:00:00');

  renderUpdates({
    updates: {
      currentVersion: '1.1.3',
      state: 'idle',
      preferredSource: 'cnb',
      activeSource: '',
      source: 'cnb:wssz527/kimiwork-plus',
      releaseUrl: 'https://cnb.cool/wssz527/kimiwork-plus/-/releases',
    },
  });
  assert.equal(nodes['upd-source'].hidden, false);
  assert.equal(nodes['upd-source'].textContent, '下载来源 · 优先国内镜像（CNB），不可用时自动切换 GitHub');
  assert.equal(nodes['upd-release-link'].hidden, false);
  assert.equal(nodes['upd-release-link'].attrs.href, 'https://cnb.cool/wssz527/kimiwork-plus/-/releases');

  renderUpdates({
    updates: {
      currentVersion: '1.1.3',
      state: 'available',
      preferredSource: 'cnb',
      activeSource: 'cnb',
      releaseUrl: 'https://cnb.cool/wssz527/kimiwork-plus/-/releases',
      available: {
        version: '1.1.4',
        channel: 'stable',
        source: 'cnb',
        releaseUrl: 'https://cnb.cool/wssz527/kimiwork-plus/-/releases/tag/v1.1.4',
      },
    },
  });
  assert.equal(nodes['upd-source'].textContent, '下载来源 · 国内镜像（CNB）');
  assert.equal(nodes['upd-release-link'].attrs.href, 'https://cnb.cool/wssz527/kimiwork-plus/-/releases/tag/v1.1.4');

  renderUpdates({
    updates: {
      currentVersion: '1.1.3',
      state: 'up_to_date',
      preferredSource: 'cnb',
      activeSource: 'github',
      releaseUrl: 'javascript:alert(1)',
    },
  });
  assert.equal(nodes['upd-source'].textContent, '下载来源 · GitHub（备用源）');
  assert.equal(nodes['upd-release-link'].hidden, true);
  assert.equal(nodes['upd-release-link'].attrs.href, undefined);

  renderUpdates({
    updates: {
      currentVersion: '1.1.3',
      state: 'up_to_date',
      preferredSource: 'github',
      activeSource: 'github',
    },
  });
  assert.equal(nodes['upd-source'].textContent, '下载来源 · GitHub');

  renderUpdates({ updates: { currentVersion: '1.1.3', state: 'idle' } });
  assert.equal(nodes['upd-source'].hidden, true);
  assert.equal(nodes['upd-release-link'].hidden, true);
});

test('direct mode stays neutral while official compatibility check is still running', () => {
  const syncState = makeSyncState();
  const nativeText = makeNativeConnectionText();
  const compute = compileFixture(`
    const displayModelId = id => id;
    const applyState = () => ({ tone: 'ok', word: '已应用', note: '' });
    const budgetNotice = () => '';
    const budgetNoticeFrom = budgetNotice;
    const requestErrorText = () => '';
    const fmtCount = v => String(v);

    ${sourceFunction('syncState')}
    ${sourceFunction('computeOverviewIssue')}
    return computeOverviewIssue;
  `)();

  const checkingData = {
    gateway: { state: 'running' },
    integrationMode: 'direct',
    compatibility: { status: 'checking' },
    directMode: { mode: 'direct', supported: false, staticHostsReady: false, eligibleModelIds: ['c1/m1'], eligibleModels: 1 },
    models: [{ id: 'c1/m1' }],
    integration: {},
  };

  const verdict = syncState(checkingData);
  assert.equal(verdict.code, 'checking');
  assert.equal(verdict.tone, 'neutral');
  assert.match(verdict.word, /正在检查官方 Kimi 兼容性/);
  assert.match(verdict.note, /稍候自动刷新/);
  assert.match(nativeText(checkingData), /正在检查官方 Kimi 兼容性/);

  const issue = compute(checkingData);
  assert.equal(issue.tone, 'neutral');
  assert.match(issue.title, /正在检查官方 Kimi 兼容性/);
  assert.equal(issue.action, null);

  const { nodes, render } = makeIntegrationModeEnv();
  render(checkingData);
  assert.equal(nodes['direct-mode-notice'].dataset.tone, 'neutral');
  assert.match(nodes['direct-mode-support'].textContent, /正在检查.*Kimi.*兼容性/);
  assert.doesNotMatch(nodes['direct-mode-support'].textContent, /不支持直连模式/);

  const verifiedUnsupported = { ...checkingData, compatibility: { status: 'verified' } };
  assert.equal(syncState(verifiedUnsupported).code, 'unsupported');
  assert.equal(syncState(verifiedUnsupported).tone, 'bad');
  assert.equal(syncState(verifiedUnsupported).word, '当前官方 Kimi 不支持直连');

  const alreadySupported = {
    ...checkingData,
    directMode: { ...checkingData.directMode, supported: true },
  };
  assert.notEqual(syncState(alreadySupported).code, 'checking');
});

test('settings and preview migration copy avoid misleading keychain wording', () => {
  const hintMatch = htmlSource.match(/<p[^>]*id="preview-service-hint"[^>]*>([\s\S]*?)<\/p>/);
  assert.ok(hintMatch, 'missing preview-service-hint');
  assert.match(hintMatch[1], /自动回退/);
  assert.doesNotMatch(hintMatch[1], /钥匙串/);

  const makeEl = () => ({ textContent: '', hidden: true, disabled: false });
  const nodes = {
    'preview-service-state': makeEl(),
    'preview-service-sub': makeEl(),
    'service-register': makeEl(),
    'service-enable': makeEl(),
    'service-disable': makeEl(),
    'migration-banner': makeEl(),
    'migration-note': makeEl(),
    'migration-actions': makeEl(),
    'migration-top-banner': makeEl(),
    'migration-top-banner-text': makeEl(),
  };
  const renderPreviewLifecycle = compileFixture('$', 'setText', `
    let trackedServiceOperation = '';
    const renderUpdates = () => {};
    const renderHotpatch = () => {};
    const trackServiceOperation = () => {};
    ${sourceFunction('renderPreviewLifecycle')}
    return renderPreviewLifecycle;
  `)(id => nodes[id] || null, (el, text) => { if (el) el.textContent = text; });

  renderPreviewLifecycle({
    service: { state: 'running', registered: true, loginStartup: 'manual' },
    migration: { status: 'needs_authorization', pendingCount: 2 },
  });
  assert.equal(nodes['migration-banner'].hidden, false);
  assert.match(nodes['migration-note'].textContent, /旧版本.*(密钥|API Key)/);
  assert.doesNotMatch(nodes['migration-note'].textContent, /钥匙串/);

  renderPreviewLifecycle({
    service: { state: 'running', registered: true, loginStartup: 'manual' },
    migration: { status: 'completed', legacyDirPreserved: true },
  });
  assert.match(nodes['migration-note'].textContent, /旧版本.*(密钥|API Key)/);
  assert.doesNotMatch(nodes['migration-note'].textContent, /钥匙串/);
});

test('the settings page organizes autostart in data tab and updates/troubleshooting + diagnostics modal in updates tab', () => {
  const dataStart = htmlSource.indexOf('id="settings-pane-data"');
  const updatesStart = htmlSource.indexOf('id="settings-pane-updates"');
  const diagModalStart = htmlSource.indexOf('id="diagnostics-modal"');
  assert.ok(dataStart >= 0 && updatesStart > dataStart && diagModalStart > updatesStart);
  const dataPane = htmlSource.slice(dataStart, updatesStart);
  for (const id of ['backup-panel', 'appearance-panel', 'service-autostart-toggle', 'service-enable', 'service-disable']) {
    assert.ok(dataPane.includes(`id="${id}"`), id + ' belongs to the data & appearance pane');
  }
  const updatesPane = htmlSource.slice(updatesStart, htmlSource.indexOf('</section>\n    </main>', updatesStart));
  for (const id of ['update-panel', 'hotpatch-panel', 'service-troubleshoot', 'settings-open-whatsnew', 'settings-reopen-guide', 'daemon-restart', 'diagnostics-export', 'diagnostics-open-modal']) {
    assert.ok(updatesPane.includes(`id="${id}"`), id + ' belongs to the updates & diagnostics pane');
  }
  const diagModal = htmlSource.slice(diagModalStart, htmlSource.indexOf('id="whatsnew-backdrop"', diagModalStart));
  for (const id of ['service-register', 'service-stop', 'service-uninstall',
    'plus-capabilities-host', 'compat-diagnostics-panel', 'overview-records']) {
    assert.ok(diagModal.includes(`id="${id}"`), id + ' belongs to the centered diagnostics modal');
  }
});

test('release running service is recognized as managed backend for connection apply', () => {
  const { isManagedBackend, applyState, renderApply, dom } = makeCredentialEnv();

  assert.equal(isManagedBackend({ mode: 'release', state: 'running' }), true);
  assert.equal(isManagedBackend({ mode: 'service' }), true);
  assert.equal(isManagedBackend({ mode: 'release', state: 'stopped' }), false);
  assert.equal(isManagedBackend({ mode: 'foreground', state: 'running' }), false);
  assert.equal(isManagedBackend(null), false);

  const releaseRunning = {
    service: { mode: 'release', state: 'running' },
    connections: { restartRequired: true },
  };
  assert.equal(applyState(releaseRunning).tone, 'warn');
  assert.equal(applyState(releaseRunning).word, '等待生效');
  renderApply(releaseRunning);
  assert.equal(dom.applyButton.hidden, true, 'saving applies connections; no daily apply button remains');
  assert.match(dom.restartHead.textContent, /已连接到本机后台服务/);
  assert.doesNotMatch(dom.restartHead.textContent, /不是由受管后台服务运行/);

  const releaseStopped = {
    service: { mode: 'release', state: 'stopped' },
    connections: { restartRequired: true },
  };
  assert.equal(applyState(releaseStopped).tone, 'bad');
  assert.equal(applyState(releaseStopped).word, '暂不支持自动应用');
  renderApply(releaseStopped);
  assert.equal(dom.applyButton.hidden, true);
  assert.match(dom.restartHead.textContent, /未连接到运行中的后台服务/);
});

test('subagent role assignment syncs deduplicated pool rows, preserves drafts across mode switches, and strips autoRole on save', async () => {
  const models = [
    { id: 'ds/chat', name: 'DeepSeek', tools: true, reasoning: true, reasoningEfforts: ['low', 'high'] },
    { id: 'glm/flash', name: 'GLM Flash', tools: true, reasoning: false },
    { id: 'kimi/k2', name: 'Kimi K2', tools: true, reasoning: false },
  ];
  const state = {
    key: 'sess',
    stateReadEpoch: 1,
    subagentSaving: false,
    subagentErrors: [],
    subagentModeCache: { force: null, pool: null },
    data: {
      revision: 'rev-1',
      configuration: { state: 'ready' },
      models,
      subagents: { configured: { mode: 'inherit' } },
    },
    draft: null,
    draftDirty: false,
    draftBaseRevision: 'rev-1',
    draftBaseEntity: null,
    lastSync: 0,
  };
  const posted = [];
  const toasts = [];
  const roleConst = sourceFunction('SUBAGENT_ROLES');
  const code = `
    ${roleConst}
    const API = { subagents: '/api/subagents' };
    const SUBAGENT_CAPABILITY_MISSING = 'missing';
    const configReady = d => d?.configuration?.state === 'ready';
    const isCapable = m => Boolean(m && m.tools === true);
    const findModel = id => (state.data.models || []).find(m => m.id === id) || null;
    const capableModels = () => (state.data.models || []).filter(isCapable);
    const modelIdFromAlias = () => null;
    const resolveAlias = x => x;
    const declaredEfforts = m => m?.reasoningEfforts || [];
    const renderSubagents = () => {};
    const renderAll = () => {};
    const adoptState = (next) => { state.data = next; };
    const loadState = async () => true;
    const handleSaveFailure = async () => {};
    const showToast = (msg, tone) => toasts.push([msg, tone]);
    const request = async (path, opts) => {
      posted.push({ path, body: opts.body });
      return {
        state: {
          ...state.data,
          revision: 'rev-2',
          subagents: {
            configured: { mode: opts.body.mode, model: opts.body.model, models: opts.body.models, roles: opts.body.roles },
            policy: { mode: opts.body.mode, transport: 'native-config' },
            runtime: { state: 'file-applied', mode: opts.body.mode },
          },
        },
      };
    };
    ${sourceFunction('emptyRoles')}
    ${sourceFunction('normalizeRoles')}
    ${sourceFunction('roleDescriptionFor')}
    ${sourceFunction('isGeneratedRoleDescription')}
    ${sourceFunction('syncRoleAssignmentsToPool')}
    ${sourceFunction('cacheDraftMode')}
    ${sourceFunction('savedTarget')}
    ${sourceFunction('draftFromSaved')}
    ${sourceFunction('sameTarget')}
    ${sourceFunction('recomputeDraftDirty')}
    ${sourceFunction('evaluateSubagentDraft')}
    ${sourceFunction('poolRow')}
    ${sourceFunction('poolDraftIds')}
    ${sourceFunction('setMode')}
    ${sourceFunction('pickModel')}
    ${sourceFunction('pickEffort')}
    ${sourceFunction('pickRoleDefault')}
    ${sourceFunction('pickRoleModel')}
    ${sourceFunction('appendPoolModel')}
    ${sourceFunction('removePoolModel')}
    ${sourceFunction('discardDraft')}
    ${sourceFunction('saveSubagentTarget')}
    return { draftFromSaved, evaluateSubagentDraft, setMode, pickModel, pickEffort, pickRoleDefault, pickRoleModel, appendPoolModel, removePoolModel, discardDraft, saveSubagentTarget };
  `;
  const api = compileFixture('state', 'posted', 'toasts', code)(state, posted, toasts);
  state.draft = api.draftFromSaved(state.data);
  state.draftBaseEntity = api.draftFromSaved(state.data);

  api.setMode('pool');
  const emptyEval = api.evaluateSubagentDraft(state.draft, state.data);
  assert.equal(emptyEval.problems.some(p => p.includes('未声明工具调用')), false);

  api.pickRoleDefault('ds/chat');
  api.pickRoleModel('plan', 'ds/chat');
  api.pickRoleModel('coder', 'glm/flash');
  api.pickRoleModel('explore', 'kimi/k2');
  assert.equal(state.draft.model, 'ds/chat');
  assert.deepEqual(state.draft.roles, { plan: 'ds/chat', coder: 'glm/flash', explore: 'kimi/k2' });
  assert.deepEqual(state.draft.models.map(r => r.id), ['ds/chat', 'glm/flash', 'kimi/k2']);
  assert.match(state.draft.models[0].description, /默认子代理；用于 plan/);

  // Switching pool -> force -> inherit -> pool must preserve all unsaved pool roles and models.
  api.setMode('force');
  api.pickModel('ds/chat');
  api.pickEffort('high');
  api.setMode('inherit');
  api.setMode('pool');
  assert.equal(state.draft.model, 'ds/chat');
  assert.deepEqual(state.draft.roles, { plan: 'ds/chat', coder: 'glm/flash', explore: 'kimi/k2' });
  assert.deepEqual(state.draft.models.map(r => r.id), ['ds/chat', 'glm/flash', 'kimi/k2']);

  // Switching back to force preserves force model and effort too.
  api.setMode('force');
  assert.equal(state.draft.model, 'ds/chat');
  assert.equal(state.draft.effort, 'high');

  // Switch back to pool, remove explore model, verify role reference is cleared cleanly.
  api.setMode('pool');
  api.removePoolModel('kimi/k2');
  assert.equal(state.draft.roles.explore, '');
  assert.deepEqual(state.draft.models.map(r => r.id), ['ds/chat', 'glm/flash']);

  await api.saveSubagentTarget();
  assert.equal(posted.length, 1);
  assert.equal(posted[0].path, '/api/subagents');
  assert.equal(posted[0].body.mode, 'pool');
  assert.equal(posted[0].body.model, 'ds/chat');
  assert.deepEqual(posted[0].body.roles, { plan: 'ds/chat', coder: 'glm/flash' });
  assert.equal(posted[0].body.models.every(row => !Object.hasOwn(row, 'autoRole')), true);
  assert.match(toasts[0][0], /已写入 Kimi 本地配置/);

  // Discard resets cached drafts.
  api.setMode('inherit');
  api.discardDraft();
  assert.equal(state.draft.mode, 'pool');
  assert.equal(state.subagentModeCache.pool, null);
});

test('4-step quickstart guide tracks real state, auto-collapses once ready, and supports toggle/dismiss/reopen', () => {
  const storage = new Map();
  const localStorage = {
    getItem: k => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: k => storage.delete(k),
  };
  const makeEl = () => ({ hidden: false, textContent: '', dataset: {}, attrs: {}, setAttribute(k, v) { this.attrs[k] = String(v); } });
  const nodes = {};
  for (const id of [
    'quickstart-guide', 'quickstart-progress', 'quickstart-toggle',
    'quickstart-step-1', 'quickstart-step-1-dot', 'quickstart-step-1-tag',
    'quickstart-step-2', 'quickstart-step-2-dot', 'quickstart-step-2-tag',
    'quickstart-step-3', 'quickstart-step-3-dot', 'quickstart-step-3-tag',
    'quickstart-step-4', 'quickstart-step-4-dot', 'quickstart-step-4-tag',
  ]) nodes[id] = makeEl();
  const dom = {
    quickstartGuide: nodes['quickstart-guide'],
    quickstartProgress: nodes['quickstart-progress'],
    quickstartToggle: nodes['quickstart-toggle'],
  };
  const state = { guideCollapsed: null, overviewToday: { requests: 0 }, data: null };
  const fn = compileFixture('$', 'dom', 'state', 'localStorage', `
    const GUIDE_DISMISSED_STORE = 'kwg.panel.guide.dismissed';
    const setHidden = (el, h) => { if (el) el.hidden = Boolean(h); };
    const setText = (el, t) => { if (el) el.textContent = t; };
    const setDot = (el, tone) => { if (el) el.dataset.tone = tone; };
    const syncState = (d) => d._sync || { code: 'empty' };
    ${sourceFunction('isQuickstartDismissed')}
    ${sourceFunction('dismissQuickstartGuide')}
    ${sourceFunction('reopenQuickstartGuide')}
    ${sourceFunction('toggleQuickstartGuide')}
    ${sourceFunction('evaluateQuickstartSteps')}
    ${sourceFunction('renderQuickstartGuide')}
    return { dismissQuickstartGuide, reopenQuickstartGuide, toggleQuickstartGuide, renderQuickstartGuide };
  `)(id => nodes[id] || null, dom, state, localStorage);

  // Fresh install: 0/4 and expanded.
  state.data = { models: [], _sync: { code: 'empty' }, subagents: { configured: { mode: 'inherit' } }, kimiProcess: { running: false } };
  fn.renderQuickstartGuide(state.data);
  assert.equal(nodes['quickstart-guide'].hidden, false);
  assert.equal(nodes['quickstart-guide'].dataset.collapsed, 'false');
  assert.equal(nodes['quickstart-progress'].textContent, '0 / 4');
  assert.equal(nodes['quickstart-step-3-tag'].textContent, '可选');

  // Models + synced + Kimi running: 3/4 and auto-collapsed.
  state.data = { models: [{ id: 'm1' }], _sync: { code: 'ready' }, subagents: { configured: { mode: 'inherit' } }, kimiProcess: { running: true } };
  fn.renderQuickstartGuide(state.data);
  assert.equal(nodes['quickstart-progress'].textContent, '3 / 4');
  assert.equal(nodes['quickstart-guide'].dataset.collapsed, 'true');
  assert.equal(nodes['quickstart-toggle'].textContent, '展开引导');

  // Toggle expands explicitly.
  fn.toggleQuickstartGuide();
  assert.equal(nodes['quickstart-guide'].dataset.collapsed, 'false');
  assert.equal(nodes['quickstart-toggle'].textContent, '收起');

  // Dismiss hides, reopen restores expanded.
  fn.dismissQuickstartGuide();
  assert.equal(nodes['quickstart-guide'].hidden, true);
  fn.reopenQuickstartGuide();
  assert.equal(nodes['quickstart-guide'].hidden, false);
  assert.equal(nodes['quickstart-guide'].dataset.collapsed, 'false');
});

test('app.js wires subagents rendering into the models view and the release link external browser endpoint', () => {
  assert.match(source, /if \(view === 'models'\) \{[\s\S]{0,400}renderSubagents\(\);/);
  assert.match(source, /request\('\/api\/updates\/open-release',\s*\{\s*method:\s*'POST',\s*body:\s*\{\s*\}\s*\}\)/);
  assert.equal(source.includes('displayModelId(saved.model)'), false, 'saved subagent summaries use catalogue names');
  assert.match(source, /model\.tools === true/);
  assert.match(source, /已保存为跟随主模型，但配置文件存在冲突未覆盖/);
});

test('auto-start, unmanaged Kimi and waiting-work states render clear Chinese guidance without raw codes', async () => {
  const actionStateStart = source.indexOf('const ACTION_STATE = {');
  const actionStateEnd = source.indexOf('\n};', actionStateStart);
  assert.notEqual(actionStateStart, -1);
  assert.notEqual(actionStateEnd, -1);
  const actionStateSource = source.slice(actionStateStart, actionStateEnd + 3);
  const actionLabelStart = source.indexOf('const ACTION_LABEL = {');
  const actionLabelEnd = source.indexOf('\n};', actionLabelStart);
  assert.notEqual(actionLabelStart, -1);
  assert.notEqual(actionLabelEnd, -1);
  const actionLabelSource = source.slice(actionLabelStart, actionLabelEnd + 3);

  const helpers = compileFixture(`
    ${actionLabelSource}
    ${actionStateSource}

    ${sourceFunction('operationNote')}
    return { ACTION_STATE, reasonText, operationNote };
  `)();

  for (const stateKey of ['waiting-kimi-exit', 'waiting-login', 'waiting-work', 'waiting-settings', 'requires-restart']) {
    assert.ok(helpers.ACTION_STATE[stateKey], 'missing ACTION_STATE label for ' + stateKey);
  }
  for (const code of [
    'unmanaged_kimi_running',
    'official_kimi_already_running',
    'native_bridge_unavailable',
    'native_bridge_waiting_work',
    'native_bridge_waiting_settings',
    'native_bridge_settings_open_refused',
    'native_bridge_activation_refused',
    'native_bridge_timeout',
    'native_bridge_busy',
    'native_bridge_cancelled',
    'native_bridge_contract_changed',
    'native_bridge_failed',
    'native_bridge_invalid_request',
    'native_bridge_unauthorized',
    'native_import_waiting_login',
    'native_import_account_changed',
    'native_import_account_unverified',
    'native_import_page_reloaded',
    'native_import_busy',
    'native_import_not_verified',
    'native_import_requires_restart',
    'kimi_process_state_unknown',
    'kimi_start_failed',
    'kimi_start_cancelled',
    'kimi_stop_failed',
    'kimi_user_data_dir_invalid',
    'kimi_user_data_dir_unavailable',
    'platform_cannot_manage_child',
    'translation_attach_failed',
    'injection_payload_unavailable',
    'managed_child_unattached',
    'operation_failed',
  ]) {
    const text = helpers.reasonText(code);
    assert.notEqual(text, code, 'reasonText returned raw code: ' + code);
    assert.match(text, /[\u4e00-\u9fff]/, 'reasonText is not Chinese for ' + code);
  }

  assert.match(helpers.operationNote({ action: 'connect-kimi', state: 'waiting-kimi-exit', reason: 'unmanaged_kimi_running' }), /重启并连接 Kimi/);
  assert.match(helpers.operationNote({ action: 'connect-kimi', state: 'waiting-login' }), /完成账号登录/);
  assert.match(helpers.operationNote({ action: 'disconnect-models', state: 'failed', reason: 'native_bridge_waiting_work' }), /Work 页面还未加载完成/);

  const connectionText = makeNativeConnectionText();
  assert.match(connectionText({ integration: { reason: 'native_bridge_waiting_work' } }), /Work 页面尚未就绪/);
  assert.match(connectionText({ integration: { reason: 'native_bridge_unavailable' } }), /重新同步模型/);
  assert.match(connectionText({ integration: { desktop: { reason: 'official_kimi_already_running' } } }), /重启 Kimi/);

  /* 直连模式下未同步状态遇到非托管 Kimi、等待 Work 或启动失败，不能退回泛化文案或矛盾提示。 */
  const syncState = makeSyncState();
  const computeOverviewIssue = compileFixture(`
    const fmtCount = (v) => String(v);
    const budgetNotice = () => '';
    const budgetNoticeFrom = budgetNotice;
    const applyState = () => ({ word: '已应用' });
    const savedGatewayConnections = () => [];
    const savedModelsOf = (d) => (Array.isArray(d?.models) ? d.models : []);

    ${sourceFunction('syncState')}
    ${sourceFunction('computeOverviewIssue')}
    return computeOverviewIssue;
  `)();
  const directUnmanaged = {
    integrationMode: 'direct',
    gateway: { state: 'running' },
    models: [{ id: 'ds/chat/deepseek-chat' }],
    kimiProcess: { running: true },
    integration: {
      reason: 'direct_import_required',
      desktop: { state: 'needs_user_close', managed: false, reason: 'official_kimi_already_running' },
      directMode: { supported: true, eligibleModels: 1 },
    },
  };
  const directVerdict = syncState(directUnmanaged);
  assert.equal(directVerdict.code, 'manual-exit');
  assert.match(directVerdict.note, /正常退出并重启 Kimi/);
  const directIssue = computeOverviewIssue(directUnmanaged);
  assert.equal(directIssue.action?.action, 'restart-kimi');
  assert.match(connectionText(directUnmanaged), /正常退出并重启 Kimi/);

  const directWaitingWork = {
    integrationMode: 'direct',
    models: [{ id: 'ds/chat/deepseek-chat' }],
    integration: {
      reason: 'direct_import_required',
      nativeImport: { state: 'waiting-work', reason: 'native_bridge_waiting_work' },
      directMode: { supported: true, eligibleModels: 1 },
    },
  };
  assert.match(connectionText(directWaitingWork), /Work 页面还未加载完成/);

  const directStartFailed = {
    integrationMode: 'direct',
    models: [{ id: 'ds/chat/deepseek-chat' }],
    integration: {
      reason: 'direct_import_required',
      desktop: { state: 'failed', reason: 'kimi_start_failed' },
      directMode: { supported: true, eligibleModels: 1 },
    },
  };
  assert.match(connectionText(directStartFailed), /未能自动(启动|打开)官方 Kimi/);

  const dom = {
    opbar: { hidden: true, dataset: {} },
    opbarDot: { dataset: {} },
    opbarName: { textContent: '' },
    opbarNote: { textContent: '' },
  };
  const renderOperation = compileFixture('dom', `
    ${actionLabelSource}
    ${actionStateSource}

    const setHidden = (el, h) => { if (el) el.hidden = Boolean(h); };
    const setDot = (el, t) => { if (el) el.dataset.tone = t; };
    const setText = (el, t) => { if (el) el.textContent = t; };
    ${sourceFunction('isInFlight')}
    ${sourceFunction('operationNote')}
    ${sourceFunction('renderOperation')}
    return renderOperation;
  `)(dom);

  renderOperation({ operation: { action: 'connect-kimi', state: 'waiting-kimi-exit', reason: 'unmanaged_kimi_running' } });
  assert.equal(dom.opbarDot.dataset.tone, 'warn');
  assert.equal(dom.opbarName.textContent, '重新同步模型 · 等待 Kimi 退出');
  assert.match(dom.opbarNote.textContent, /重启并连接 Kimi/);

  renderOperation({ operation: { action: 'connect-kimi', state: 'waiting-login' } });
  assert.equal(dom.opbarDot.dataset.tone, 'warn');
  assert.equal(dom.opbarName.textContent, '重新同步模型 · 等待登录 Kimi');

  /* confirmActionResult 与 runAction 的 Toast 文案覆盖。 */
  const toasts = [];
  const actionRequests = [];
  const actionState = {
    pendingAction: null,
    pendingOpId: null,
    data: null,
  };
  const actionEnv = compileFixture('state', 'toasts', 'API', 'request', `
    ${actionLabelSource}
    ${actionStateSource}

    const dom = { conn: {}, connText: {} };
    const showToast = (message, tone) => toasts.push({ message, tone });
    const renderActions = () => {};
    const renderOperation = () => {};
    const adoptState = (next) => { state.data = next; };
    const loadState = async () => {};
    const actionUUID = () => 'uuid-1';
    const clearKey = () => {};
    const clearDisconnectConfirm = () => {};
    const stopPolling = () => {};
    const stateSync = { onActionStarted: () => {}, requestSync: () => {}, stop: () => {}, start: () => {}, setActive: () => {}, setBusyMode: () => {} };
    const isBusySyncNeeded = () => false;
    const showGate = () => {};
    const setHidden = () => {};
    const setText = () => {};
    ${sourceFunction('isInFlight')}
    ${sourceFunction('runAction')}
    ${sourceFunction('confirmActionResult')}
    return { runAction, confirmActionResult };
  `)(actionState, toasts, { actions: '/api/actions' }, async (_url, opts) => {
    actionRequests.push(opts.body);
    return { operation: { id: 'op-' + opts.body.action, action: opts.body.action, state: 'running' } };
  });

  actionState.data = { integration: { desktop: { managed: false } }, kimiProcess: { running: false } };
  await actionEnv.runAction('connect-kimi');
  assert.match(toasts.at(-1).message, /打开 Kimi Work 并同步/);
  actionState.data = { integration: { desktop: { managed: false } }, kimiProcess: { running: false } };
  await actionEnv.runAction('disconnect-models');
  assert.match(toasts.at(-1).message, /打开 Kimi Work 并断开连接/);
  /* 断开模型必须同时请求清理本机 DNS 接管，否则退出后仍可能解析到本机网关。 */
  const disconnectBodies = actionRequests.filter(body => body.action === 'disconnect-models');
  assert.equal(disconnectBodies.length, 1);
  assert.equal(disconnectBodies[0].removeDns, true);
  assert.equal(actionRequests.find(body => body.action === 'connect-kimi').removeDns, undefined);
  actionState.data = { integration: { desktop: { managed: true } }, kimiProcess: { running: true } };
  await actionEnv.runAction('connect-kimi');
  assert.match(toasts.at(-1).message, /正在把你的模型同步到 Kimi Work/);

  for (const [op, expectedPattern, expectedTone] of [
    [{ id: 'op-1', action: 'connect-kimi', state: 'waiting-kimi-exit', reason: 'unmanaged_kimi_running' }, /重启并连接 Kimi/, 'error'],
    [{ id: 'op-2', action: 'connect-kimi', state: 'waiting-login' }, /完成账号登录/, 'warn'],
    [{ id: 'op-3', action: 'connect-kimi', state: 'requires-restart' }, /重启并连接 Kimi/, 'warn'],
    [{ id: 'op-4', action: 'connect-kimi', state: 'failed', reason: 'kimi_start_failed' }, /未能自动打开官方 Kimi/, 'error'],
    [{ id: 'op-5', action: 'disconnect-models', state: 'failed', reason: 'operation_failed' }, /操作未完成|未能完成/, 'error'],
  ]) {
    toasts.length = 0;
    actionState.data = { operation: op };
    await actionEnv.confirmActionResult(op.action, op.id);
    assert.equal(toasts.length, 1, 'expected one toast for ' + op.state);
    assert.equal(toasts[0].tone, expectedTone);
    assert.match(toasts[0].message, expectedPattern);
    assert.doesNotMatch(toasts[0].message, /kimi_start_failed|operation_failed|unmanaged_kimi_running/);
  }
});

test('disconnect-models uses inline confirmation without window.confirm', async () => {
  const actions = [];
  const timers = [];
  const makeEl = (tag = 'div') => ({
    tag, hidden: true, className: '', textContent: '', dataset: {}, attrs: {}, children: [], listeners: {},
    setAttribute(k, v) { this.attrs[k] = String(v); },
    append(...nodes) { this.children.push(...nodes); },
    replaceChildren(...nodes) { this.children = nodes; },
    addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); },
    focus() {},
  });
  const boxes = {
    'workspace-disconnect-confirm': makeEl('div'),
    'native-disconnect-confirm': makeEl('div'),
  };
  const trigger = makeEl('button');
  trigger.dataset = { action: 'disconnect-models', confirmTarget: 'workspace-disconnect-confirm' };
  const documentStub = {
    createElement: (tag) => makeEl(tag),
    querySelectorAll: () => [trigger],
  };
  const windowStub = {
    setTimeout: (fn, ms) => { timers.push({ fn, ms, cleared: false }); return timers.length; },
    clearTimeout: (id) => { if (timers[id - 1]) timers[id - 1].cleared = true; },
  };
  const state = { data: { integrationMode: 'direct' }, disconnectConfirm: null };
  const api = compileFixture('state', '$', 'document', 'window', 'setHidden', 'runAction', `
    const setTimeout = window.setTimeout, clearTimeout = window.clearTimeout;
    ${sourceFunction('clearDisconnectConfirm')}
    ${sourceFunction('requestDisconnectConfirm')}
    return { clearDisconnectConfirm, requestDisconnectConfirm };
  `)(state, id => boxes[id] || null, documentStub, windowStub, (el, h) => { if (el) el.hidden = Boolean(h); },
    (action, mode) => actions.push({ action, mode }));

  assert.equal(api.requestDisconnectConfirm(trigger), true);
  const box = boxes['workspace-disconnect-confirm'];
  assert.equal(box.hidden, false);
  assert.equal(trigger.attrs['aria-expanded'], 'true');
  assert.match(box.children[0].children[0].textContent, /确定要断开连接并还原 Kimi 吗/);
  assert.match(box.children[0].children[1].textContent, /本机域名规则会保留/);
  const [confirmBtn, cancelBtn] = box.children[1].children;
  cancelBtn.listeners.click[0]();
  assert.equal(box.hidden, true);
  assert.equal(actions.length, 0);

  api.requestDisconnectConfirm(trigger);
  const [confirmBtn2] = box.children[1].children;
  await confirmBtn2.listeners.click[0]();
  assert.equal(box.hidden, true);
  assert.deepEqual(actions, [{ action: 'disconnect-models', mode: undefined }]);

  api.requestDisconnectConfirm(trigger);
  assert.equal(box.hidden, false);
  timers.at(-1).fn();
  assert.equal(box.hidden, true);
});

test('connectionDraftFrom preserves credentialError through connection row rendering while connectionPayload omits it', () => {
  const makeEl = (tag = 'div') => ({
    tag, className: '', textContent: '', dataset: {}, attrs: {}, children: [], disabled: false, type: '',
    setAttribute(k, v) { this.attrs[k] = String(v); },
    append(...nodes) { this.children.push(...nodes); },
  });
  const textOf = (node) => (node.textContent || '') + (node.children || []).map(textOf).join(' ');
  const api = compileFixture('document', 'state', `
    const CREDENTIAL_VAULT_BLOCKED = ['credential_keychain_locked', 'credential_keychain_unavailable',
      'credential_session_unavailable', 'credential_authorization_required', 'credential_authorization_failed'];
    const DIAG_REASON = {};
    const UPSTREAM_REASON = {};
    const fmtCount = n => String(n);
    const fmtMs = n => n + 'ms';
    const providerPreset = () => null;
    ${sourceFunction('connectionRowsOf')}
    ${sourceFunction('protocolList')}
    ${sourceFunction('connectionProtocol')}
    ${sourceFunction('connectionProtocolText')}
    ${sourceFunction('connectionDraftRow')}
    ${sourceFunction('connectionDraftFrom')}
    ${sourceFunction('connectionsSignature')}
    ${sourceFunction('connectionPayload')}
    ${sourceFunction('protocolLabel')}
    ${sourceFunction('upstreamReasonText')}
    ${sourceFunction('connectionKeyText')}
    ${sourceFunction('buildConnectionRowBody')}
    return { connectionDraftFrom, connectionsSignature, connectionPayload, buildConnectionRowBody };
  `)({ createElement: (tag) => makeEl(tag) }, { connsSaving: false, connChecks: {}, data: { configuration: { state: 'ready' } } });

  const blockedData = {
    connections: {
      saved: [{ id: 'ds', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', apiKeySet: false, credentialError: 'credential_authorization_required' }],
    },
  };
  const clearedData = {
    connections: {
      saved: [{ id: 'ds', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', apiKeySet: false, credentialError: '' }],
    },
  };
  const draftBlocked = api.connectionDraftFrom(blockedData);
  const draftCleared = api.connectionDraftFrom(clearedData);
  assert.equal(draftBlocked[0].credentialError, 'credential_authorization_required');
  assert.notEqual(api.connectionsSignature(draftBlocked), api.connectionsSignature(draftCleared));
  const payload = api.connectionPayload(draftBlocked);
  assert.equal('credentialError' in payload[0], false);
  const cells = api.buildConnectionRowBody(draftBlocked[0], 0);
  assert.match(cells.map(textOf).join(' '), /已保存的 API Key 需要系统授权/);
});

test('cold-start /api/state failure hides fullscreen gate so connection banner and retry stay accessible', () => {
  const dom = {
    conn: { hidden: true },
    connText: { textContent: '' },
    sync: { textContent: '' },
    shell: { hidden: true },
    gate: { hidden: false },
  };
  const state = { data: null, started: false, lastSync: null };
  const calls = [];
  const handleApiFailure = compileFixture('state', 'dom', 'calls', `
    const clearKey = () => calls.push('clearKey');
    const stopPolling = () => calls.push('stopPolling');
    const showGate = (kind) => { dom.gate.hidden = false; calls.push('gate:' + kind); };
    const setHidden = (el, h) => { if (el) el.hidden = Boolean(h); };
    const setText = (el, v) => { if (el) el.textContent = v; };
    const fmtTime = () => '12:00';
    const renderLoading = () => calls.push('loading');
    ${sourceFunction('handleApiFailure')}
    return handleApiFailure;
  `)(state, dom, calls);

  handleApiFailure({ code: 'NETWORK', message: 'offline' });
  assert.equal(dom.conn.hidden, false);
  assert.equal(dom.shell.hidden, false);
  assert.equal(dom.gate.hidden, true);
  assert.match(dom.connText.textContent, /暂未连上 KimiWork \+ 后台服务/);

  dom.gate.hidden = false;
  handleApiFailure({ code: 'SERVER_ERROR', status: 502, message: '上游重启中' });
  assert.equal(dom.gate.hidden, true);
  assert.equal(dom.shell.hidden, false);

  handleApiFailure({ code: 'unauthorized' });
  assert.equal(dom.gate.hidden, false);
  assert.ok(calls.includes('gate:expired'));
});

test('the onboarding steps accept a ready direct sync and the old launch override is gone', () => {
  const steps = ['connection', 'catalogue', 'apply', 'sync'].map((step) => ({ dataset: { step, done: 'false' } }));
  const dom = { onboardSteps: { querySelectorAll: () => steps } };
  const api = compileFixture('dom', `
    const state = { data: { connections: { saved: [{ id: 'ds', baseURL: 'https://api.deepseek.com/v1' }] } } };
    const connectionsChanged = () => false;
    const connectionRowsOf = (data) => data?.connections?.saved || [];
    const syncState = data => ({ code: data.sync });
    const setHidden = (el, h) => { if (el) el.hidden = Boolean(h); };
    ${sourceFunction('savedOnboardTarget')}
    ${sourceFunction('renderOnboardSteps')}
    return { renderOnboardSteps };
  `)(dom);

  const done = api.renderOnboardSteps(
    { integrationMode: 'direct', sync: 'ready', models: [{ id: 'ds/chat/r1', connectionId: 'ds' }], connections: { saved: [{ id: 'ds' }] } },
    { selected: 1, rows: 1 },
  );
  assert.equal(done.sync, true);
  assert.equal(steps.find((s) => s.dataset.step === 'sync').dataset.done, 'true');
  /* 旧 renderLaunch 会覆盖总览的主动作；现在只剩 renderOverviewStatus 一个入口。 */
  assert.equal(source.includes('function renderLaunch('), false);
  assert.equal(source.includes('function recoveryCopy('), false);
});

test('renderConnectionEditor protects active or composing inputs, refreshes grouped presets, and applyProviderPreset clears ceKey', () => {
  const syncCalls = [];
  const dom = {
    connEditor: { hidden: true },
    connEditorTitle: { textContent: '' },
    ceName: { value: '正在输入中' },
    ceId: { value: 'ds', disabled: false },
    ceBase: { value: 'https://api.deepseek.com/v1' },
    ceKeyEnv: { value: '' },
    ceKey: { value: 'sk-old-secret', placeholder: '' },
    ceChat: { checked: false },
    ceResponses: { checked: false },
    cePreset: { value: '', dataset: {} },
    cePresetHint: { textContent: '' },
    ceKeyHint: { textContent: '' },
    ceProtocolHint: { textContent: '' },
    connEditorTest: { disabled: false, hidden: false, textContent: '' },
  };
  const documentStub = { activeElement: dom.ceName };
  const state = {
    composing: false,
    providers: { presets: [{ id: 'deepseek', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'] }] },
    conns: {
      editing: {
        originalId: null,
        keyEdited: true,
        discovering: false,
        draft: { id: 'ds', name: 'DeepSeek 官方', providerPresetId: 'deepseek', baseURL: 'https://api.deepseek.com/v1', apiKeyEnv: '', protocols: ['chat'], apiKey: 'sk-old-secret' },
      },
    },
  };
  const api = compileFixture('state', 'dom', 'document', 'syncCalls', `
    const setHidden = (el, h) => { if (el) el.hidden = Boolean(h); };
    const setText = (el, t) => { if (el) el.textContent = t; };
    const syncGroupedPresetOptions = (select, current) => { syncCalls.push([select, current]); select.value = current; };
    const renderConnections = () => {};
    const connectionDefaultUpstreamProtocol = () => '';
    ${sourceFunction('isInputActive')}
    ${sourceFunction('providerPresets')}
    ${sourceFunction('providerPreset')}
    ${sourceFunction('connectionDraftRow')}
    ${sourceFunction('protocolList')}
    ${sourceFunction('connectionProtocol')}
    ${sourceFunction('connectionProtocolText')}
    ${sourceFunction('protocolLabel')}
    ${sourceFunction('renderProbeNote')}
    ${sourceFunction('upstreamReasonText')}
    ${sourceFunction('fmtMs')}
    ${sourceFunction('renderConnectionEditor')}
    ${sourceFunction('applyProviderPreset')}
    ${sourceFunction('presetsSuggestedId')}
    ${sourceFunction('uniqueConnectionId')}
    ${sourceFunction('isAnthropicPreset')}
    ${sourceFunction('staleSuggested')}
    ${sourceFunction('openConnectionEditor')}
    return { renderConnectionEditor, applyProviderPreset, openConnectionEditor };
  `)(state, dom, documentStub, syncCalls);

  api.renderConnectionEditor();
  assert.equal(dom.ceName.value, '正在输入中', 'focused input must not be overwritten');
  assert.equal(syncCalls.length, 1, 'the unfocused preset select is refreshed');
  assert.equal(syncCalls[0][1], 'deepseek', 'the grouped preset select follows the draft preset');

  documentStub.activeElement = dom.cePreset;
  api.renderConnectionEditor();
  assert.equal(syncCalls.length, 1, 'a focused preset select must not be rewritten');

  documentStub.activeElement = null;
  api.renderConnectionEditor({ force: true });
  assert.equal(dom.ceName.value, 'DeepSeek 官方', 'without focus the draft name is shown');
  documentStub.activeElement = dom.ceName;
  state.composing = true;
  api.renderConnectionEditor();
  assert.equal(dom.ceName.value, 'DeepSeek 官方', 'IME composing must protect inputs');

  state.composing = false;
  api.applyProviderPreset('deepseek');
  assert.equal(state.conns.editing.keyEdited, false);
  assert.equal(state.conns.editing.draft.apiKey, '');
  assert.equal(dom.ceKey.value, '');

  /* 打开编辑器默认进入自定义项：没有预设的连接必须保持空预设。 */
  state.conns.editing = null;
  const callsBeforeOpen = syncCalls.length;
  api.openConnectionEditor({ id: 'custom', name: '自定义', baseURL: 'https://api.example.com/v1', protocols: ['chat'], apiKeySet: true });
  assert.equal(state.conns.editing.draft.providerPresetId, '');
  assert.equal(syncCalls.length > callsBeforeOpen, true, 'opening the editor always refreshes the preset select');
});

test('adoptState merges a pending service result, protects dirty drafts, and backfills the wizard once', () => {
  const fills = [];
  const recomputes = [];
  const settles = [];
  const state = {
    data: null,
    draft: { mode: 'draft-owned' },
    draftDirty: true,
    conns: { dirty: true, editing: { originalId: 'c1' }, draft: [{ id: 'c1' }] },
    onboard: { touched: false },
    pendingService: { enabled: true, state: 'running', registered: true },
    dirtyViews: new Set(),
    stateReadSeq: 0,
  };
  const adopt = compileFixture('state', 'fills', 'recomputes', 'settles', `
    const draftFromSaved = () => ({ mode: 'from-saved' });
    const recomputeDraftDirty = () => recomputes.push('dirty');
    const savedConnectionsSignature = () => 'sig';
    const connectionDraftFrom = () => [{ id: 'c1' }];
    const connectionsDirty = () => true;
    const onboardTouched = () => state.onboard.touched === true;
    const fillOnboardForm = () => fills.push('fill');
    const settlePending = next => settles.push(next?.revision ?? null);
    const stateSync = { notifySnapshot() {} };
    ${sourceFunction('adoptState')}
    return adoptState;
  `)(state, fills, recomputes, settles);

  const next = { revision: 'rev-2', service: { state: 'stale', enabled: false } };
  adopt(next, { external: true });
  /* 待应用的服务结果比这一轮轮询更新：合并进状态并清掉待应用标记。 */
  assert.equal(state.data.service.state, 'running');
  assert.equal(state.data.service.registered, true);
  assert.equal(state.data.service.loginStartup, 'enabled');
  assert.equal(state.pendingService, null);
  assert.equal(state.stateReadSeq, 1, 'an external adopt advances the read epoch');
  /* 脏草稿与打开的连接抽屉不被轮询覆盖。 */
  assert.deepEqual(state.draft, { mode: 'draft-owned' });
  assert.deepEqual(recomputes, ['dirty']);
  assert.deepEqual(state.conns.draft, [{ id: 'c1' }]);
  /* 未触碰向导时回填一次；用户已编辑后不再覆盖。 */
  assert.deepEqual(fills, ['fill']);
  state.onboard.touched = true;
  adopt({ revision: 'rev-3' });
  assert.deepEqual(fills, ['fill']);
  assert.deepEqual(settles, ['rev-2', 'rev-3']);
  assert.equal(state.stateReadSeq, 1, 'a plain poll does not advance the epoch');
});

test('setText preserves button SVG icons via .btn__label, fmtTokens(0) returns 0, and applyConnections limits Keychain copy to legacy migration', async () => {
  const label = { textContent: '旧文案' };
  const btn = { textContent: '不应改整个按钮', querySelector: (sel) => sel === '.btn__label' ? label : null };
  const { setText, fmtTokens } = compileFixture(`
    ${sourceFunction('setText')}
    ${sourceFunction('fmtTokens')}
    return { setText, fmtTokens };
  `)();
  setText(btn, '新文案');
  assert.equal(label.textContent, '新文案');
  assert.equal(btn.textContent, '不应改整个按钮');
  assert.equal(fmtTokens(0), '0');
  assert.equal(fmtTokens(-1), '未知');
  assert.match(fmtTokens(128000), /128,000 tokens/);

  const toasts = [];
  const runApply = (platform, pending) => {
    const state = { data: { connections: { saved: [] } }, pendingAction: null, pendingOpId: null };
    const fn = compileFixture('state', 'document', 'toasts', 'pending', `
      const API = { actions: '/api/actions' };
      const dom = { applyButton: {} };
      const APPLY_COPY = { unsupported: { tone: 'bad', word: '', note: '' } };
      const APPLY_REFUSAL = {};
      const isInFlight = () => false;
      const actionUUID = () => 'u1';
      const renderApply = () => {};
      const adoptState = () => {};
      const request = async () => ({ operation: { id: 'op1', state: 'requested' } });
      const loadState = async () => {};
      const showToast = (message, tone) => toasts.push({ message, tone });
      const credentialAuthPending = () => pending;
      ${sourceFunction('applyConnections')}
      return applyConnections;
    `)(state, { documentElement: { dataset: { platform } } }, toasts, pending);
    return fn();
  };
  await runApply('mac', false);
  assert.doesNotMatch(toasts.at(-1).message, /始终允许|钥匙串/);
  await runApply('windows', true);
  assert.doesNotMatch(toasts.at(-1).message, /macOS|钥匙串|始终允许/);
  await runApply('mac', true);
  assert.match(toasts.at(-1).message, /之前保存的 API Key.*钥匙串.*始终允许/);
});

test('app.js enforces single visibilitychange listener, external adoptState on migration-resume, updated copy, and safe finally blocks', () => {
  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  const workText = readFileSync(new URL('./app-work.js', import.meta.url), 'utf8');
  assert.equal((appText.match(/addEventListener\('visibilitychange'/g) || []).length, 1);
  assert.match(appText, /adoptState\(result\.state,\s*\{\s*external:\s*true\s*\}\)/);
  assert.equal(appText.includes('finally { button.disabled = false; }'), false);
  assert.equal(appText.includes('finally { updDownload.disabled = false; }'), false);
  assert.match(htmlSource, /联网搜索[^<]*PPT[^<]*Kimi[^<]*官方[^<]*额度/);
  assert.match(htmlSource, /id="quickstart-step-3-action"[^>]*>配置子代理<\/button>/);
  assert.match(workText, /子代理角色分配已写入 Kimi 本地配置，新建会话后生效/);
  assert.equal(htmlSource.includes('连接与工具'), false);
  assert.equal(source.includes('MCP_NAME_PATTERN'), false);
  assert.equal(source.includes('dom.legacyPanel'), false);
});

test('growth.js drops the retired MCP panel code, keeps translation/web rows working, and opens https links via POST /api/open-url', async () => {
  const growthSource = readFileSync(new URL('./growth.js', import.meta.url), 'utf8');
  assert.equal(growthSource.includes('window.confirm'), false);
  assert.equal(growthSource.includes("target = '_blank'"), false);
  assert.equal(growthSource.includes('target="_blank"'), false);
  /* v1.2 移除了官方已内置的 MCP 管理 DOM；growth.js 不应再残留 mcp-* 死代码。 */
  assert.equal(growthSource.includes('mcp'), false, 'retired MCP code must be fully removed from growth.js');
  assert.equal(growthSource.includes('/api/tools'), false, 'retired MCP /api/tools calls must be gone from growth.js');

  const elements = new Map();
  const makeNode = (tag = 'div', id = '') => {
    const el = {
      tag, id, className: '', textContent: '', value: '', checked: false, hidden: false, disabled: false,
      href: '', rel: '', title: '', dataset: {}, children: [], listeners: {}, parentNode: null,
      append(...nodes) { for (const n of nodes) { if (n && typeof n === 'object') { n.parentNode = this; if (n.id) elements.set(n.id, n); } this.children.push(n); } },
      replaceChildren(...nodes) { this.children = []; this.append(...nodes); },
      before(...nodes) { for (const n of nodes) { if (n && typeof n === 'object' && n.id) elements.set(n.id, n); } },
      after(...nodes) { for (const n of nodes) { if (n && typeof n === 'object' && n.id) elements.set(n.id, n); } },
      insertBefore(n) { if (n && typeof n === 'object' && n.id) elements.set(n.id, n); },
      addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); },
      setAttribute() {},
      closest() { return makeNode('label'); },
      querySelector() { return null; },
      focus() {},
    };
    if (id) elements.set(id, el);
    return el;
  };
  const getEl = (id) => {
    if (elements.has(id)) return elements.get(id);
    if (String(id).startsWith('provider-document-')) return null;
    return makeNode('div', id);
  };
  getEl('ob-preset').value = 'deepseek';

  const prevDoc = globalThis.document;
  const prevWin = globalThis.window;
  const calls = [];
  const toasts = [];
  let failContext = true;
  globalThis.document = {
    getElementById: getEl,
    createElement: (tag) => makeNode(tag),
    createTextNode: (text) => ({ textContent: text }),
  };
  globalThis.window = { setTimeout: () => 1, clearTimeout: () => {} };
  try {
    const mod = {};
    compileFixture('globalThis', growthSource)(mod);
    const data = {
      models: [],
      translation: { enabled: false },
      context: { status: 'inherit', policy: { mode: 'inherit' } },
      tools: { available: true, servers: [{ name: 'fs', transport: 'stdio', enabled: true, command: 'npx' }] },
      webTools: { provider: 'official' },
    };
    const providers = {
      presets: [{ id: 'deepseek', name: 'DeepSeek', models: [], keyUrl: 'https://platform.deepseek.com/api_keys' }],
    };
    const render = mod.KimiWorkGrowth.mountGrowth({
      request: async (path, opts) => {
        calls.push({ path, opts });
        if (path === '/api/context' && failContext) throw { message: '写入失败' };
        if (path === '/api/tools') return { tools: { available: true, servers: [] }, result: { state: 'removed' } };
        return { ok: true };
      },
      getState: () => data,
      getProviders: () => providers,
      refresh: async () => {},
      notify: (msg, tone) => toasts.push({ msg, tone }),
      runAction: async () => {},
    });

    render(data);
    // No mcp-list stub: mountGrowth must not create MCP DOM or call /api/tools on render.
    const findBy = (root, pred) => {
      if (!root) return null;
      if (pred(root)) return root;
      for (const c of root.children || []) { const hit = findBy(c, pred); if (hit) return hit; }
      return null;
    };
    assert.equal(elements.has('mcp-list'), false, 'render must not fabricate MCP DOM');
    assert.equal(calls.some(c => c.path === '/api/tools'), false, 'render must not call the retired /api/tools MCP API');

    // External API key link calls POST /api/open-url instead of target="_blank".
    const docNote = elements.get('provider-document-ob-preset');
    const link = findBy(docNote, n => n.tag === 'a');
    assert.ok(link);
    assert.equal(link.href, 'https://platform.deepseek.com/api_keys');
    /* 预设说明只保留摘要与官网链接；逐模型原始参数串不再重复到提示里。 */
    assert.equal(findBy(docNote, n => typeof n.textContent === 'string' && /工具支持|图片支持|推理支持|最大输出/.test(n.textContent)), null);
    assert.ok(findBy(docNote, n => typeof n.textContent === 'string' && n.textContent.includes('个有来源的推荐模型')));
    let prevented = false;
    await link.listeners.click[0]({ preventDefault() { prevented = true; } });
    assert.equal(prevented, true);
    assert.deepEqual(calls.find(c => c.path === '/api/open-url'), {
      path: '/api/open-url',
      opts: { method: 'POST', body: { url: 'https://platform.deepseek.com/api_keys' } },
    });

  } finally {
    globalThis.document = prevDoc;
    globalThis.window = prevWin;
  }
});

test('renderAll and setView render the seven-entry shell, map legacy aliases, and pass the view to plusPanel', () => {
  const calls = [];
  const state = { data: { revision: 'r1' }, view: 'overview', key: 'k', composing: true, onboard: {}, dirtyViews: new Set() };
  const dom = { viewTitle: {}, viewLede: {} };
  const VIEWS_SOURCE = (() => {
    const start = source.indexOf('const VIEWS = ');
    const end = source.indexOf('\n', start);
    return source.slice(start, end);
  })();
  const VIEW_ALIASES_SOURCE = (() => {
    const start = source.indexOf('const VIEW_ALIASES = {');
    const end = source.indexOf('\n};', start);
    return source.slice(start, end + 3);
  })();
  const VIEW_COPY = {
    overview: { title: '总览', lede: '' },
    models: { title: '模型', lede: '' },
    enhancements: { title: '增强', lede: '' },
    conversations: { title: '会话', lede: '' },
    accounts: { title: '账号', lede: '' },
    usage: { title: '用量', lede: '' },
    maintenance: { title: '设置', lede: '' },
  };
  const api = compileFixture('state', 'dom', 'calls', 'VIEW_COPY', `
    ${VIEWS_SOURCE}
    ${VIEW_ALIASES_SOURCE}
    const VIEW_STORE = 'v';
    const document = { body: { dataset: {} } };
    const sessionStorage = { setItem() {} };
    const $ = () => null;
    const clearDisconnectConfirm = () => calls.push('clearDisconnect');
    const renderOverview = (_d, opts) => calls.push('overview:' + opts?.view);
    const renderWorkspaceSync = () => calls.push('workspaceSync');
    const renderOnboard = () => calls.push('onboard');
    const renderModels = () => calls.push('models');
    const renderConnection = () => calls.push('connection');
    const renderPicker = () => calls.push('picker');
    const renderSubagents = () => calls.push('subagents');
    const renderIntegrationMode = () => calls.push('integrationMode');
    const renderGrowth = (_d, opts) => calls.push('growth:' + opts?.view);
    const renderUpdates = () => calls.push('updates');
    const renderHotpatch = () => calls.push('hotpatch');
    const reconcileGlobalBanners = () => {};
    const renderShell = () => calls.push('shell');
    const renderOperation = () => calls.push('operation');
    const renderActions = () => calls.push('actions');
    const renderPreviewLifecycle = () => calls.push('lifecycle');
    const conversationsPanel = { show() { calls.push('convShow'); }, refresh() { calls.push('convRefresh'); } };
    const usagePanel = { show() { calls.push('usageShow'); } };
    const plusPanel = {
      render(_d, opts) { calls.push('plus:' + opts?.view); },
      refresh() { calls.push('plusRefresh'); },
    };
    ${sourceFunction('setView')}
    ${sourceFunction('renderAll')}
    return { setView, renderAll, VIEWS, VIEW_ALIASES };
  `)(state, dom, calls, VIEW_COPY);

  assert.deepEqual(api.VIEWS, ['overview', 'models', 'enhancements', 'conversations', 'accounts', 'usage', 'maintenance']);
  assert.equal(api.VIEW_ALIASES.subagents, 'models');
  assert.equal(api.VIEW_ALIASES.extensions, 'enhancements');
  assert.equal(api.VIEW_ALIASES.translation, 'enhancements');
  assert.equal(api.VIEW_ALIASES.tools, 'enhancements');
  assert.equal(api.VIEW_ALIASES.conversations, 'conversations');
  assert.equal(api.VIEW_ALIASES.sessions, 'conversations');
  assert.equal(api.VIEW_ALIASES.rebind, 'conversations');
  assert.equal(api.VIEW_ALIASES.settings, 'maintenance');

  api.renderAll();
  assert.ok(calls.includes('overview:overview'));
  assert.ok(calls.includes('plus:overview'));
  assert.ok(calls.includes('shell'));
  assert.equal(calls.includes('convShow'), false, 'the conversation list is not rendered on overview');

  calls.length = 0;
  state.composing = true;
  api.setView('subagents', { persist: false });
  assert.equal(state.view, 'models');
  assert.equal(state.composing, false, 'setView must reset state.composing');
  assert.ok(calls.includes('models'));
  assert.ok(calls.includes('connection'));
  assert.ok(calls.includes('picker'));
  assert.ok(calls.includes('subagents'));
  assert.ok(calls.includes('growth:models'));
  assert.ok(calls.includes('plus:models'));

  calls.length = 0;
  api.setView('conversations', { persist: false });
  assert.equal(state.view, 'conversations');
  assert.ok(calls.includes('convShow'));
  assert.ok(calls.includes('plus:conversations'));
  assert.equal(calls.includes('overview:maintenance'), false);

  calls.length = 0;
  api.renderAll();
  assert.ok(calls.includes('convShow'), 'renderAll on conversations keeps the conversation list in sync');
  assert.ok(calls.includes('plus:conversations'));

  calls.length = 0;
  api.setView('maintenance', { persist: false });
  assert.equal(state.view, 'maintenance');
  assert.ok(calls.includes('overview:maintenance'));
  assert.ok(calls.includes('integrationMode'));
  assert.ok(calls.includes('growth:maintenance'));
  assert.equal(calls.includes('convShow'), false);
  assert.equal(calls.includes('convRefresh'), false);

  calls.length = 0;
  api.renderAll();
  assert.equal(calls.includes('convShow'), false, 'renderAll on maintenance no longer renders conversations');

  calls.length = 0;
  api.setView('accounts', { persist: false });
  assert.equal(state.view, 'accounts');
  assert.ok(calls.includes('plus:accounts'));

  api.setView('work', { persist: false });
  assert.equal(state.view, 'models');
  api.setView('nonsense', { persist: false });
  assert.equal(state.view, 'overview');
});

test('openConnectionEditor forces field populate even when an input is focused or composing, and applyProviderPreset resets secretSet', () => {
  const dom = {
    connEditor: { hidden: true },
    connEditorTitle: { textContent: '' },
    ceName: { value: '残留旧名', focus() {} },
    ceId: { value: 'old-id', disabled: false },
    ceBase: { value: 'https://old.example.com/v1' },
    ceKeyEnv: { value: 'OLD_ENV' },
    ceKey: { value: 'sk-stale-secret', placeholder: '' },
    ceChat: { checked: false },
    ceResponses: { checked: false },
    cePreset: { value: 'old', dataset: {} },
    cePresetHint: { textContent: '' },
    ceKeyHint: { textContent: '' },
    ceProtocolHint: { textContent: '' },
    connEditorTest: { disabled: false, hidden: false, textContent: '' },
  };
  const documentStub = { activeElement: dom.ceName };
  const state = {
    composing: true,
    data: { revision: 'rev-1' },
    providers: { presets: [{ id: 'deepseek', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'] }] },
    conns: {
      baseRevision: 'rev-1',
      editing: null,
      draft: [
        { id: 'conn-a', name: '连接 A', baseURL: 'https://a.example.com/v1', apiKeySet: true, protocols: ['chat'] },
        { id: 'conn-b', name: '连接 B', baseURL: 'https://b.example.com/v1', apiKeySet: false, protocols: ['responses'] },
      ],
    },
  };
  const api = compileFixture('state', 'dom', 'document', `
    const CONNECTION_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
    const CONNECTION_ID_HINT = 'bad id';
    const LOOPBACK = new Set(['127.0.0.1', 'localhost']);
    const setHidden = (el, h) => { if (el) el.hidden = Boolean(h); };
    const setText = (el, t) => { if (el) el.textContent = t; };
    const syncGroupedPresetOptions = (sel, val) => { sel.value = val; };
    const connectionDefaultUpstreamProtocol = () => '';
    const renderConnections = () => renderConnectionEditor();
    ${sourceFunction('isInputActive')}
    ${sourceFunction('normalizeBaseURL')}
    ${sourceFunction('connectionDraftRow')}
    ${sourceFunction('providerPresets')}
    ${sourceFunction('providerPreset')}
    ${sourceFunction('isAnthropicPreset')}
    ${sourceFunction('presetsSuggestedId')}
    ${sourceFunction('uniqueConnectionId')}
    ${sourceFunction('staleSuggested')}
    ${sourceFunction('renderProbeNote')}
    ${sourceFunction('upstreamReasonText')}
    ${sourceFunction('fmtMs')}
    ${sourceFunction('protocolList')}
    ${sourceFunction('connectionProtocol')}
    ${sourceFunction('connectionProtocolText')}
    ${sourceFunction('protocolLabel')}
    ${sourceFunction('validateConnectionDraft')}
    ${sourceFunction('openConnectionEditor')}
    ${sourceFunction('closeConnectionEditor')}
    ${sourceFunction('readConnectionEditor')}
    ${sourceFunction('applyProviderPreset')}
    ${sourceFunction('renderConnectionEditor')}
    return { openConnectionEditor, closeConnectionEditor, readConnectionEditor, applyProviderPreset, validateConnectionDraft };
  `)(state, dom, documentStub);

  // Switching to conn-b while ceName is focused and composing=true must overwrite stale values & clear ceKey.
  api.openConnectionEditor(state.conns.draft[1]);
  assert.equal(state.composing, false);
  assert.equal(dom.ceName.value, '连接 B');
  assert.equal(dom.ceId.value, 'conn-b');
  assert.equal(dom.ceBase.value, 'https://b.example.com/v1');
  assert.equal(dom.ceKey.value, '');

  // New connection: typing a key sets secretSet=true; switching preset must reset secretSet=false so empty key fails validation.
  api.openConnectionEditor(null);
  dom.ceName.value = '新建连接';
  dom.ceId.value = 'new-conn';
  dom.ceBase.value = 'https://api.example.com/v1';
  dom.ceKey.value = 'sk-typed-before-switch';
  api.readConnectionEditor();
  assert.equal(state.conns.editing.draft.secretSet, true);
  api.applyProviderPreset('deepseek');
  assert.equal(state.conns.editing.draft.apiKey, '');
  assert.equal(state.conns.editing.draft.secretSet, false);
  assert.equal(dom.ceKey.value, '');
  const checkNew = api.validateConnectionDraft(state.conns.editing.draft, state.conns.draft, { originalId: null });
  assert.ok(checkNew.errors.some(msg => msg.includes('API Key')), 'new connection must require API Key after preset switch');

  // Existing connection with saved key keeps secretSet=true after switching preset.
  api.openConnectionEditor(state.conns.draft[0]);
  api.applyProviderPreset('deepseek');
  assert.equal(state.conns.editing.draft.secretSet, true);

  state.composing = true;
  api.closeConnectionEditor();
  assert.equal(state.composing, false);

  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  assert.match(appText, /addEventListener\('focusout',[\s\S]*?state\.composing = false;[\s\S]*?stateSync\.flushPendingRefresh\(\)/);
  assert.match(appText, /addEventListener\('blur',\s*\(\)\s*=>\s*\{\s*state\.composing\s*=\s*false;\s*\}\)/);
});

test('inline disconnect confirm is cleared by runAction, chooseIntegrationMode, and in-flight renderActions', async () => {
  const cleared = [];
  const state = {
    data: { revision: 'rev-1', integrationMode: 'gateway', operation: null, configuration: { state: 'ready' } },
    pendingAction: null, pendingOpId: null, modelsSaving: false, connsSaving: false, actionButtons: [], view: 'maintenance',
  };
  const api = compileFixture('state', 'cleared', `
    let integrationModeSaving = false;
    const INTEGRATION_MODES = ['gateway', 'direct'];
    const API = { actions: '/api/actions', integrationMode: '/api/integration-mode' };
    const ACTION_LABEL = {};
    const dom = { conn: {}, connText: {} };
    const clearDisconnectConfirm = () => cleared.push('cleared');
    const onboardBusy = () => true;
    const renderOnboard = () => {};
    const renderOnboardOverview = () => {};
    const configReady = () => true;
    const savedIntegrationMode = (d) => d?.integrationMode || 'gateway';
    const integrationModeLabel = mode => mode;
    const integrationModeSyncText = () => '';
    const directRestartRequired = () => false;
    const integrationModeBusy = () => integrationModeSaving;
    const renderIntegrationMode = () => {};
    const renderOperation = () => {};
    const adoptState = (next) => { state.data = next; };
    const loadState = async () => {};
    const handleSaveFailure = async () => {};
    const showToast = () => {};
    const actionUUID = () => 'u1';
    const request = async (_path, opts) => opts.body.mode ? { state: { ...state.data, integrationMode: opts.body.mode } } : { operation: { id: 'op1', action: opts.body.action, state: 'running' } };
    ${sourceFunction('isInFlight')}
    ${sourceFunction('renderActions')}
    ${sourceFunction('chooseIntegrationMode')}
    ${sourceFunction('runAction')}
    return { renderActions, chooseIntegrationMode, runAction };
  `)(state, cleared);

  api.renderActions({ ...state.data, operation: { state: 'running' } });
  assert.equal(cleared.length, 1, 'renderActions must clear confirm when operation is in flight');

  await api.chooseIntegrationMode('direct');
  assert.equal(cleared.length, 2, 'chooseIntegrationMode must clear confirm when mode changes');

  await api.runAction('connect-kimi');
  assert.ok(cleared.length >= 3, 'runAction must clear confirm at entry');
});


/* ---------- 独立「会话」页 ---------- */

function makeConversationModel(extra = {}) {
  return {
    alias: 'byok-kth-kimi/kimi-k3-kwp-' + 'a'.repeat(64),
    displayName: 'DeepSeek V4.1 Flash',
    protocol: 'kimi',
    sourceKind: 'kth',
    supportEfforts: ['low', 'high'],
    defaultEffort: 'low',
    ...extra,
  };
}

const CONVERSATION_CONSTANTS = [
  source.slice(source.indexOf('const OFFICIAL_MODEL_NAMES = {'), source.indexOf('\n};', source.indexOf('const OFFICIAL_MODEL_NAMES = {')) + 3),
  'const KIMI_COMPATIBLE_ID = /^kimi-k3-kwp-[0-9a-f]{64}$/i;',
  'const EFFORT_ORDER = ["off", "low", "medium", "high", "xhigh", "max"];',
  sourceFunction('CONVERSATION_REASONS'),
  'const MODEL_ALIAS_PREFIXES = ["byok-kth-kimi/", "byok-kth-resp/"];',
  'const MODEL_ALIAS_UUID_PREFIX = /^byok-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\//i;',
].join('\n');

class ConvElement {
  constructor(tag) {
    this.tagName = String(tag || 'div').toUpperCase();
    this.children = [];
    this.listeners = new Map();
    this.dataset = {};
    this.value = '';
    this.textContent = '';
    this.hidden = false;
    this.disabled = false;
    this.checked = false;
    this.classList = { add() {}, remove() {}, toggle() {} };
  }
  append(...nodes) {
    for (const node of nodes) {
      if (node && typeof node === 'object') node.parent = this;
      this.children.push(node);
    }
  }
  replaceChildren(...nodes) {
    this.children = [];
    this.append(...nodes);
  }
  addEventListener(name, fn) {
    const list = this.listeners.get(name) || [];
    list.push(fn);
    this.listeners.set(name, list);
  }
  async fire(name, target = this) {
    for (const fn of this.listeners.get(name) || []) await fn({ target, key: name });
  }
  setAttribute() {}
  focus() { this.focused = true; }
  querySelector(selector) {
    const match = /^\[data-([a-z-]+)\]$/.exec(selector || '');
    const key = match ? match[1].replace(/-([a-z])/g, (_, letter) => letter.toUpperCase()) : '';
    const walk = (node) => {
      if (!node || typeof node !== 'object') return null;
      if (key && node.dataset && Object.prototype.hasOwnProperty.call(node.dataset, key)) return node;
      for (const child of node.children || []) {
        const found = walk(child);
        if (found) return found;
      }
      return null;
    };
    return walk(this);
  }
  querySelectorAll(selector) {
    const match = /^\[data-([a-z-]+)\]$/.exec(selector || '');
    const key = match ? match[1].replace(/-([a-z])/g, (_, letter) => letter.toUpperCase()) : '';
    const out = [];
    const walk = (node) => {
      if (!node || typeof node !== 'object') return;
      if (key && node.dataset && Object.prototype.hasOwnProperty.call(node.dataset, key)) out.push(node);
      for (const child of node.children || []) walk(child);
    };
    walk(this);
    return out;
  }
}

function makeConversationPageEnv({ kimiRunning = false, models = null, conversations = null, reasonText = makeReasonText() } = {}) {
  const ui = {};
  for (const name of ['guide', 'guideText', 'refresh', 'status', 'result', 'query', 'count', 'list', 'empty',
    'emptyNote', 'migration', 'migrationText', 'migrateAll', 'batch', 'batchClear', 'batchModel', 'batchEffort', 'batchGo',
    'batchMigrate', 'batchNote', 'confirm', 'confirmText', 'confirmSubmit', 'confirmCancel']) {
    ui[name] = new ConvElement('div');
  }
  ui.queryClear = new ConvElement('button');
  ui.queryClear.hidden = true;
  ui.result.hidden = true;
  ui.migration.hidden = true;
  ui.batch.hidden = true;
  ui.confirm.hidden = true;
  const rows = conversations || [
    { conversationKey: 'recent', title: '重构网关路由', workspacePath: '/Users/dev/projects/kimiwork-plus', updatedAtMs: Date.now() - 120000, modelAlias: 'k2d8-preview', isByok: false },
    { conversationKey: 'older', title: '写一个排序算法', workspacePath: 'C:\\work\\algo', updatedAtMs: Date.now() - 7200000, modelAlias: 'byok-kth-kimi/kimi-k3-kwp-' + 'a'.repeat(64), isByok: true },
  ];
  const listModels = models || [makeConversationModel()];
  const calls = [];
  const toasts = [];
  const state = {
    key: 'session-key',
    view: 'conversations',
    data: { integrationMode: 'gateway', models: [{ id: 'deepseek-v4-1-flash', name: 'DeepSeek V4.1 Flash' }] },
    conversations: { list: null, loading: false, error: '', query: '', stale: false, pending: false,
      targets: {}, efforts: {}, selected: [], noConfirm: false, result: '', confirm: null },
  };
  let nextList = { conversations: rows, models: listModels, application: kimiRunning ? 'running' : 'not_running', kimiRunning };
  let reply = { conversationKeys: ['recent'], targetModelAlias: listModels[0]?.alias, kimiRestarted: kimiRunning };
  const request = async (path, options) => {
    calls.push([path, options]);
    if (path === '/api/work/conversations') return nextList;
    if (path === '/api/work/conversations/rebind') {
      if (reply instanceof Error) throw reply;
      return reply;
    }
    return {};
  };
  const dom = {
    convGuide: ui.guide, convGuideText: ui.guideText, convRefresh: ui.refresh, convStatus: ui.status,
    convResult: ui.result, convQ: ui.query, convCount: ui.count, convList: ui.list, convEmpty: ui.empty,
    convEmptyNote: ui.emptyNote, convMigrationTip: ui.migration, convMigrationText: ui.migrationText,
    convMigrateAll: ui.migrateAll, convBatch: ui.batch, convBatchClear: ui.batchClear, convBatchModel: ui.batchModel, convBatchEffort: ui.batchEffort,
    convBatchGo: ui.batchGo, convBatchMigrate: ui.batchMigrate, convBatchNote: ui.batchNote,
    convConfirm: ui.confirm, convConfirmText: ui.confirmText, convConfirmSubmit: ui.confirmSubmit,
    convConfirmCancel: ui.confirmCancel,
  };
  const code = [
    CONVERSATION_CONSTANTS,
    'const $ = id => id === "conv-q-clear" ? ui.queryClear : null;',
    'const savedIntegrationMode = data => data?.integrationMode === "direct" ? "direct" : "gateway";',
    sourceFunction('sourceWord'),
    sourceFunction('displayNameOf'),
    sourceFunction('withSource'),
    sourceFunction('directoryNameOf'),
    sourceFunction('stripModelAliasPrefix'),
    sourceFunction('aliasSourceKind'),
    sourceFunction('humanizeConversationModel'),
    sourceFunction('canSwitchConversations'),
    sourceFunction('migrationMatchesOf'),
    sourceFunction('relativeTime'),
    sourceFunction('workspaceTail'),
    sourceFunction('conversationListStatus'),
    sourceFunction('conversationReasonText'),
    sourceFunction('effortChoices'),
    sourceFunction('defaultEffortFor'),
    'const dom = __dom;',
    sourceFunction('labeledSelect'),
    sourceFunction('mountConversationsPage'),
    'return mountConversationsPage;',
  ].join('\n');
  const factory = compileFixture('__dom', 'ui', 'state', 'request', 'document', 'API', 'setHidden', 'setText', 'showToast', 'loadState', 'reasonText', code)(
    dom, ui, state, request, { createElement: tag => new ConvElement(tag), addEventListener() {} },
    { workConversations: '/api/work/conversations', rebindConversations: '/api/work/conversations/rebind' },
    (el, hidden) => { if (el) el.hidden = Boolean(hidden); },
    (el, text) => { if (el) el.textContent = text; },
    (message, tone) => toasts.push([message, tone]), async () => true, reasonText,
  );
  return { ui, state, calls, toasts, page: factory(), setReply: (value) => { reply = value; }, setList: (value) => { nextList = value; } };
}

async function flushConversation() {
  for (let i = 0; i < 8; i += 1) await new Promise(resolve => setImmediate(resolve));
}

function findNode(root, predicate) {
  if (!root || typeof root !== 'object') return null;
  if (predicate(root)) return root;
  for (const child of root.children || []) {
    const found = findNode(child, predicate);
    if (found) return found;
  }
  return null;
}

test('conversation model aliases become readable names and never leak raw UUID or hash prefixes', () => {
  const fn = compileFixture([
    CONVERSATION_CONSTANTS,
    'const state = { data: { integrationMode: "gateway" } };',
    'const savedIntegrationMode = data => data?.integrationMode === "direct" ? "direct" : "gateway";',
    sourceFunction('stripModelAliasPrefix'),
    sourceFunction('sourceWord'),
    sourceFunction('displayNameOf'),
    sourceFunction('withSource'),
    sourceFunction('directoryNameOf'),
    sourceFunction('aliasSourceKind'),
    sourceFunction('humanizeConversationModel'),
    'return humanizeConversationModel;',
  ].join('\n'))();
  assert.equal(fn('k3-agent'), '官方 · K3');
  assert.equal(fn('k3d1-agent'), '官方 · K3.1 Pro');
  assert.equal(fn('k2d8-preview'), '官方 · K2.8 Preview');
  const gatewayAlias = 'byok-kth-kimi/kimi-k3-kwp-' + 'a'.repeat(64);
  const known = [{ alias: gatewayAlias, displayName: 'DeepSeek V4.1 Flash', sourceKind: 'kth' }];
  assert.equal(fn(gatewayAlias, known, []), 'DeepSeek V4.1 Flash · 网关');
  const uuidAlias = 'byok-12345678-1234-1234-1234-123456789abc/glm-5';
  /* `byok-<uuid>/` 是官方直连写入的别名：来源标签只看别名前缀，不跟当前模式。 */
  assert.equal(fn(uuidAlias, [], [{ id: 'glm-5', name: 'GLM-5.3 Flash' }]), 'GLM-5.3 Flash · 直连');
  assert.equal(fn('byok-kth-kimi/glm-5', [], [{ id: 'glm-5', name: 'GLM-5.3 Flash' }]), 'GLM-5.3 Flash · 网关');
  const unknown = fn('byok-kth-kimi/kimi-k3-kwp-' + 'c'.repeat(64), [], []);
  assert.doesNotMatch(unknown, /byok|kimi-k3-kwp/);
  assert.match(unknown, /未在当前列表中/);
  const previous = fn('byok-kth-kimi/group/deepseek', [{ alias: 'byok-kth-kimi/kimi-new', previousAlias: 'byok-kth-kimi/group/deepseek', displayName: 'DeepSeek V4.1 Flash', sourceKind: 'kth' }], []);
  assert.match(previous, /DeepSeek V4\.1 Flash/);
  assert.match(previous, /旧版本/);
});

test('the conversations page pins the most recent conversation and confirms a running Kimi only once', async () => {
  const env = makeConversationPageEnv({ kimiRunning: true });
  await env.page.refresh();
  assert.match(env.ui.guideText.textContent, /本机网关模式/);
  assert.match(env.ui.guideText.textContent, /K3\.1 Pro/);
  assert.match(env.ui.guideText.textContent, /无需来这里/);
  assert.equal(env.ui.list.children.length, 2);
  const recent = env.ui.list.children[0];
  assert.match(recent.className, /conv-row--recent/);
  const tag = findNode(recent, node => node.textContent === '最近活跃会话');
  assert.ok(tag);
  const badge = findNode(recent, node => node.dataset?.convCurrent === 'recent');
  assert.equal(badge.textContent, '官方 · K2.8 Preview');
  assert.equal(findNode(env.ui.list.children[1], node => node.dataset?.convCurrent === 'older').textContent, 'DeepSeek V4.1 Flash · 网关');

  const switchButton = findNode(recent, node => node.dataset?.convSwitch === 'recent');
  await switchButton.fire('click');
  const confirmHost = findNode(recent, node => node.dataset?.convConfirm === 'recent');
  assert.equal(confirmHost.hidden, false);
  assert.equal(env.calls.filter(call => call[1]?.method === 'POST').length, 0, 'running Kimi waits for confirmation');

  const remember = findNode(confirmHost, node => node.dataset?.convNoconfirm === 'true');
  remember.checked = true;
  const submit = findNode(confirmHost, node => node.dataset?.convConfirmSubmit === 'recent');
  await submit.fire('click');
  await flushConversation();
  const post = env.calls.find(call => call[1]?.method === 'POST');
  assert.deepEqual(post[1].body, {
    conversationKeys: ['recent'], targetModelAlias: makeConversationModel().alias, thinkingLevel: '', restartKimi: true,
  });
  assert.match(env.ui.result.textContent, /已将 1 个会话切换/);
  assert.match(env.ui.result.textContent, /Kimi 已自动重启/);
  assert.equal(env.state.conversations.noConfirm, true);
});

test('a stopped Kimi switches a single row immediately without a restart dialog', async () => {
  const env = makeConversationPageEnv({ kimiRunning: false });
  await env.page.refresh();
  const row = env.ui.list.children[0];
  const switchButton = findNode(row, node => node.dataset?.convSwitch === 'recent');
  await switchButton.fire('click');
  await flushConversation();
  const post = env.calls.find(call => call[1]?.method === 'POST');
  assert.ok(post);
  assert.equal(post[1].body.restartKimi, false);
  assert.deepEqual(post[1].body.conversationKeys, ['recent']);
  assert.equal(findNode(row, node => node.dataset?.convConfirm === 'recent').hidden, true);
});

test('the conversations guide follows the saved integration mode and search filters by title or workspace', async () => {
  const env = makeConversationPageEnv({ kimiRunning: false });
  await env.page.refresh();
  env.state.data.integrationMode = 'direct';
  env.page.show();
  assert.match(env.ui.guideText.textContent, /直连模式/);
  assert.match(env.ui.guideText.textContent, /新开对话/);
  env.ui.query.value = '排序';
  await env.ui.query.fire('input');
  assert.equal(env.ui.list.children.length, 1);
  assert.match(env.ui.count.textContent, /显示 1 \/ 共 2/);
  env.ui.query.value = 'kimiwork-plus';
  await env.ui.query.fire('input');
  assert.equal(env.ui.list.children.length, 1);
  env.ui.query.value = '不存在';
  await env.ui.query.fire('input');
  assert.equal(env.ui.empty.hidden, false);
});

test('the alias migration entry only appears for real matches and migrates every matched model', async () => {
  const first = makeConversationModel({ alias: 'byok-kth-kimi/kimi-a', displayName: '模型 A', previousAlias: 'byok-kth-kimi/group/a' });
  const second = makeConversationModel({ alias: 'byok-kth-kimi/kimi-b', displayName: '模型 B', previousAlias: 'byok-kth-kimi/group/b' });
  const rows = [
    { conversationKey: 'recent', title: '新会话', workspacePath: '/tmp/a', updatedAtMs: Date.now(), modelAlias: 'k2d8-preview', isByok: false },
    { conversationKey: 'older', title: '旧会话', workspacePath: '/tmp/b', updatedAtMs: Date.now(), modelAlias: 'byok-kth-kimi/group/b', isByok: true },
  ];
  const env = makeConversationPageEnv({ kimiRunning: false, models: [first, { ...second, migrationCount: 1 }], conversations: rows });
  env.setReply({ conversationKeys: ['older'], kimiRestarted: false });
  await env.page.refresh();
  /* 只有 previousAlias 字段、没有匹配会话的模型不显示迁移提示。 */
  assert.equal(env.ui.migration.hidden, false);
  assert.match(env.ui.migrationText.textContent, /发现 1 条使用旧版模型记录的历史会话/);
  assert.equal(env.ui.migrateAll.disabled, false);
  await env.ui.migrateAll.fire('click');
  await flushConversation();
  const posts = env.calls.filter(call => call[1]?.method === 'POST');
  assert.equal(posts.length, 1, 'only the model with a real match is migrated, and only once');
  assert.equal(Object.hasOwn(posts[0][1].body, 'targetModelAlias'), false);
  assert.equal(posts[0][1].body.migratePreviousAlias, true);
  assert.equal(posts[0][1].body.restartKimi, false);
  assert.match(env.ui.result.textContent, /已升级 1 个旧版本会话/);

  const quiet = makeConversationPageEnv({ kimiRunning: false, models: [first], conversations: rows });
  await quiet.page.refresh();
  assert.equal(quiet.ui.migration.hidden, true, 'a previousAlias without matching conversations must stay quiet');
  assert.equal(quiet.ui.migrateAll.disabled, true);

  /* 多个模型有命中时，确认后提交一次。 */
  const multiRows = [
    { conversationKey: 'k1', title: 'A', workspacePath: '/tmp/a', updatedAtMs: Date.now(), modelAlias: 'byok-kth-kimi/group/a', isByok: true },
    { conversationKey: 'k2', title: 'B', workspacePath: '/tmp/b', updatedAtMs: Date.now(), modelAlias: 'byok-kth-kimi/group/b', isByok: true },
  ];
  const multi = makeConversationPageEnv({ kimiRunning: true, models: [{ ...first, migrationCount: 1 }, { ...second, migrationCount: 1 }], conversations: multiRows });
  multi.setReply({ conversationKeys: ['k1', 'k2'], kimiRestarted: true });
  await multi.page.refresh();
  assert.match(multi.ui.migrationText.textContent, /发现 2 条使用旧版模型记录的历史会话/);
  await multi.ui.migrateAll.fire('click');
  /* Kimi 运行中先确认一次，不直接发请求。 */
  assert.equal(multi.calls.filter(call => call[1]?.method === 'POST').length, 0);
  assert.equal(multi.ui.confirm.hidden, false);
  assert.match(multi.ui.confirmText.textContent, /2 条旧版本会话/);
  await multi.ui.confirmSubmit.fire('click');
  await flushConversation();
  const migrationPosts = multi.calls.filter(call => call[1]?.method === 'POST');
  assert.equal(migrationPosts.length, 1);
  assert.deepEqual(migrationPosts[0][1].body, { restartKimi: true, migratePreviousAlias: true });
  assert.match(multi.ui.result.textContent, /已升级 2 个旧版本会话/);
});

test('the restart banner clicks restart-kimi directly and only credential cases navigate', async () => {
  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  const start = appText.indexOf("dom.restartBannerLink?.addEventListener('click'");
  assert.notEqual(start, -1);
  const block = appText.slice(start, appText.indexOf('});', start) + 3);
  const link = { dataset: {}, addEventListener(type, fn) { this.click = fn; } };
  const calls = [];
  const handler = compileFixture('dom', 'runAction', 'setView', 'revealWorkspaceSection', block);
  handler({ restartBannerLink: link }, action => calls.push(['action', action]),
    view => calls.push(['view', view]), section => calls.push(['section', section]));

  link.dataset.bannerAction = 'restart-kimi';
  await link.click();
  assert.deepEqual(calls, [['action', 'restart-kimi']]);

  calls.length = 0;
  link.dataset.bannerAction = 'models';
  await link.click();
  assert.deepEqual(calls, [['view', 'models'], ['section', 'restart-panel']]);
});

test('the overview update banner primary action follows the backend state', async () => {
  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  const start = appText.indexOf("dom.updateBannerPrimary?.addEventListener('click'");
  assert.notEqual(start, -1);
  const end = appText.indexOf('dom.updateBannerNotes?.', start);
  assert.ok(end > start);
  const block = appText.slice(start, end);
  const primary = { dataset: { updateAction: 'download' }, disabled: false, addEventListener(type, fn) { this.click = fn; } };
  const calls = [];
  const handler = compileFixture('dom', 'state', 'showToast', 'renderUpdates', 'updateAction', block);
  handler({ updateBannerPrimary: primary, updateBannerNotes: null }, { data: {} }, () => {}, () => {},
    async action => { calls.push(action); });

  await primary.click();
  assert.deepEqual(calls, ['download']);
  primary.dataset.updateAction = 'apply';
  await primary.click();
  assert.deepEqual(calls, ['download', 'apply']);
});

test('app.js exposes the tray navigation hooks and only scrolls .main', () => {
  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  assert.match(appText, /window\.__kwpOpenAccounts\s*=/);
  assert.match(appText, /window\.__kwpOpenConversations\s*=/);
  assert.match(appText, /window\.__kwpOpenUpdates\s*=/);
  const block = appText.slice(appText.indexOf('function openUpdatesPanel()'), appText.indexOf('function bindEvents()'));
  assert.match(block, /setView\('maintenance'\)/);
  assert.match(block, /setSubtab\('maintenance', 'updates'\)/);
  assert.match(block, /pendingUpdatesPanelReveal = true/);
  assert.match(block, /scrollMainToElement\(panel\)/);
  assert.doesNotMatch(block, /scrollIntoView/);
  assert.match(block, /focus\(\{ preventScroll: true \}\)/);
  assert.match(appText, /window\.__kwpOpenConversations\s*=\s*\(\)\s*=>\s*\{\s*closeOverlays\(\);\s*setView\('conversations'\)/);
  assert.ok(htmlSource.includes('id="settings-tab-connection"'));
  assert.ok(htmlSource.includes('id="settings-tab-data"'));
  assert.ok(htmlSource.includes('id="settings-tab-updates"'));
  assert.ok(htmlSource.includes('id="nav-enhancements"'));
  assert.match(htmlSource, /id="conversations-panel"/);
  assert.match(htmlSource, /id="update-panel"/);
  assert.match(htmlSource, /id="upd-check"/);
});

test('focus update checks skip fresh results, throttle repeats and stay silent', async () => {
  const calls = [];
  const toasts = [];
  const now = Date.parse('2026-11-25T12:00:00+08:00');
  const state = {
    key: 'session', lastFocusUpdateCheckAt: 0,
    data: { updates: { autoCheck: true, state: 'idle', lastCheckedAt: new Date(now - 10 * 60 * 1000).toISOString() } },
  };
  const code = [
    'const FOCUS_UPDATE_MIN_INTERVAL_MS = 60_000;',
    'const FOCUS_UPDATE_STALE_MS = 30 * 60 * 1000;',
    'const FOCUS_UPDATE_BUSY_STATES = ["checking", "downloading", "verifying", "downloaded", "applying", "rolling_back", "waiting_idle"];',
    sourceFunction('focusUpdateDue'),
    sourceFunction('runFocusUpdateCheck'),
    sourceFunction('maybeCheckUpdatesOnFocus'),
    'return { focusUpdateDue, maybeCheckUpdatesOnFocus };',
  ].join('\n');
  const api = compileFixture('state', 'request', 'API', 'loadState', 'renderUpdates', code)(
    state,
    async (path, options) => { calls.push([path, options]); return { updates: { state: 'up_to_date' } }; },
    { updatesCheck: '/api/updates/check' },
    async () => true,
    () => {},
  );
  assert.equal(api.maybeCheckUpdatesOnFocus({ now }), false, 'a 10 minute old check is fresh enough');
  assert.equal(calls.length, 0);
  state.data.updates.lastCheckedAt = new Date(now - 31 * 60 * 1000).toISOString();
  assert.equal(api.maybeCheckUpdatesOnFocus({ now }), true);
  await flushConversation();
  assert.deepEqual(calls[0], ['/api/updates/check', { method: 'POST', body: {} }]);
  assert.equal(api.maybeCheckUpdatesOnFocus({ now: now + 5000 }), false, '60 second throttle');
  state.data.updates.autoCheck = false;
  state.data.updates.lastCheckedAt = '';
  assert.equal(api.maybeCheckUpdatesOnFocus({ now: now + 120000 }), false);
  state.data.updates.autoCheck = true;
  state.data.updates.state = 'downloading';
  assert.equal(api.maybeCheckUpdatesOnFocus({ now: now + 240000 }), false);
  state.data.updates.state = 'idle';
  state.data.updates.lastCheckedAt = '';
  assert.equal(api.maybeCheckUpdatesOnFocus({ now: now + 360000 }), true);
  await flushConversation();
  assert.equal(calls.length, 2);
  assert.deepEqual(toasts, [], 'silent checks never surface error toasts');
});

test('an available update lights the settings dot and the overview banner with direct actions', () => {
  const makeEl = () => ({ textContent: '', hidden: true, disabled: false, checked: false, value: '', style: {},
    dataset: {}, attrs: {}, classList: { toggle() {} }, setAttribute(name, value) { this.attrs[name] = String(value); },
    removeAttribute(name) { delete this.attrs[name]; } });
  const ids = ['upd-current', 'upd-current-sub', 'upd-state-dot', 'upd-state-word', 'upd-last-check', 'upd-source',
    'upd-channel', 'upd-auto-check', 'upd-release-box', 'upd-release-title', 'upd-release-notes',
    'update-top-banner', 'update-top-banner-text', 'update-banner', 'update-banner-text', 'update-banner-primary',
    'nav-update-dot', 'overview-update-card', 'overview-update-title', 'overview-update-notes',
    'upd-progress-wrap', 'upd-progress-bar', 'upd-progress-label', 'upd-error-box', 'upd-error-msg',
    'upd-error-next', 'upd-error-detail', 'upd-history-note', 'upd-check', 'upd-download', 'upd-cancel',
    'upd-rollback', 'upd-release-link'];
  const nodes = Object.fromEntries(ids.map(id => [id, makeEl()]));
  const $ = id => nodes[id] || null;
  const state = { view: 'overview' };
  const renderUpdates = compileFixture('$', 'document', 'state', 'setDot', 'setText', 'fmtTime', `
    const credentialAuthPending = () => false;
    const scheduleUpdateFastPoll = () => {};
    const waitForUpdateReconnect = () => {};
    ${sourceFunction('fmtBytes')}
    ${sourceFunction('normalizeUpdateSourceKind')}
    ${sourceFunction('updateSourceLabel')}
    ${sourceFunction('safeHttpUrl')}
    ${sourceFunction('updateStateSummary')}
    ${sourceFunction('renderUpdates')}
    return renderUpdates;
  `)($, { activeElement: nodes['upd-channel'] }, state, () => {}, (el, text) => { if (el) el.textContent = text; }, () => '12:00');

  renderUpdates({ updates: { state: 'applying', channel: 'preview' } });
  assert.equal(nodes['upd-channel'].disabled, true);
  assert.equal(nodes['upd-channel'].value, 'preview');
  renderUpdates({ updates: { state: 'available', available: { version: '1.1.11', notes: '修复若干问题' } } });
  assert.equal(nodes['upd-channel'].disabled, false);
  assert.equal(nodes['nav-update-dot'].hidden, false);
  assert.equal(nodes['update-banner'].hidden, false);
  assert.match(nodes['update-banner-text'].textContent, /发现新版本 v1\.1\.11/);
  assert.equal(nodes['update-banner-primary'].dataset.updateAction, 'download');
  assert.equal(nodes['update-banner-primary'].textContent, '立即下载并更新');
  /* 旧的重复卡片已从页面移除：总览只有顶部一条 #update-banner。 */
  assert.equal(htmlSource.includes('overview-update-card'), false);

  /* 下载/校验/等待期间只说明进度，不提供后端不存在的安装动作。 */
  renderUpdates({ updates: { state: 'downloading', available: { version: '1.1.11' } } });
  assert.equal(nodes['update-banner'].hidden, false);
  assert.equal(nodes['update-banner-primary'].hidden, true);
  assert.match(nodes['update-banner-text'].textContent, /正在下载更新/);
  assert.equal(nodes['nav-update-dot'].hidden, true, 'only a plain available state lights the settings dot');

  renderUpdates({ updates: { state: 'downloaded', available: { version: '1.1.11' } } });
  assert.equal(nodes['update-banner-primary'].dataset.updateAction, 'download');
  assert.notEqual(nodes['update-banner-primary'].textContent, '立即安装并重启');

  renderUpdates({ updates: { state: 'up_to_date' } });
  assert.equal(nodes['nav-update-dot'].hidden, true);
  assert.equal(nodes['update-banner'].hidden, true);

  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  assert.match(appText, /dom\.updateBannerPrimary\.dataset\.updateAction/);
  assert.match(appText, /await updateAction\(action, \{\}\)/);
  assert.match(appText, /window\.__kwpOpenUpdates\(\)|openUpdatesPanel\(\)/);
});

test('the front-end update endpoints match the bridge routes and never call a missing apply route', () => {
  const coreText = readFileSync(new URL('./app-core.js', import.meta.url), 'utf8');
  const overviewText = readFileSync(new URL('./app-overview.js', import.meta.url), 'utf8');
  const serverText = readFileSync(new URL('../internal/bridge/server.go', import.meta.url), 'utf8');
  assert.doesNotMatch(coreText, /updatesApply/);
  assert.doesNotMatch(overviewText, /updates\/apply/);
  for (const route of ['check', 'download', 'cancel', 'rollback', 'settings']) {
    assert.match(serverText, new RegExp('"/api/updates/' + route + '"'));
    assert.match(overviewText, new RegExp("'/api/updates/" + route + "'"));
  }
  assert.doesNotMatch(serverText, /\/api\/updates\/apply"/);
  /* 更新横幅的主按钮只下载；安装由后台在空闲时自动完成。 */
  const endpoints = overviewText.slice(overviewText.indexOf('const UPDATE_ENDPOINTS = {'), overviewText.indexOf('};', overviewText.indexOf('const UPDATE_ENDPOINTS = {')));
  assert.doesNotMatch(endpoints, /apply/);
});

/* ---------- 总览状态机与后台自动同步的回归 ---------- */

function makeOverviewState() {
  return compileFixture(`
    const fmtCount = value => String(value);
    const isInFlight = op => op?.state === 'running';

    ${sourceFunction('autoSyncOf')}
    ${sourceFunction('syncNeedsImport')}
    ${sourceFunction('overviewState')}
    return overviewState;
  `)();
}

function makeRestartBannerState() {
  return compileFixture(`
    const credentialAuthPending = () => false;

    ${sourceFunction('autoSyncOf')}
    ${sourceFunction('syncNeedsImport')}
    ${sourceFunction('restartBannerState')}
    return restartBannerState;
  `)();
}

function makeOverviewStatusEnv() {
  const nodes = {};
  for (const id of ['ob-verdict-dot', 'ob-verdict-word', 'ob-verdict-note', 'ob-launch', 'ob-launch-hint', 'ob-retry-apply', 'handoff']) {
    nodes[id] = { id, textContent: '', hidden: false, disabled: false, dataset: {}, setAttribute() {} };
  }
  nodes['ob-launch-hint'].hidden = true;
  const dom = {
    onboardVerdictDot: nodes['ob-verdict-dot'],
    onboardVerdictWord: nodes['ob-verdict-word'],
    onboardVerdictNote: nodes['ob-verdict-note'],
    onboardLaunch: nodes['ob-launch'],
    onboardLaunchHint: nodes['ob-launch-hint'],
    onboardRetryApply: nodes['ob-retry-apply'],
    handoff: nodes.handoff,
  };
  const code = [
    'const ACTION_LABEL = { "launch-kimi": "启动 Kimi Work", "open-work": "打开 Kimi Work", "restart-kimi": "重启 Kimi" };',
    'const setDot = (element, tone) => { if (element) element.dataset.tone = tone; };',
    'const setText = (element, text) => { if (element) element.textContent = text; };',
    'const setHidden = (element, hidden) => { if (element) element.hidden = Boolean(hidden); };',
    'const isInFlight = op => op?.state === "running";',
    'const OVERVIEW_NAV_ACTIONS = new Set(["restart-kimi", "open-models", "open-connection", "connect-kimi"]);',
    'const OVERVIEW_LAUNCH_LABELS = { "launch-kimi": "启动 Kimi Work", "open-work": "打开 Kimi Work" };',
    'const renderShell = () => {};',
    'const renderOperation = () => {};',
    'const renderActions = () => {};',
    'const plusPanel = { render() {} };',
    'const renderPreviewLifecycle = () => {};',
    'const renderUpdates = () => {};',
    'const renderHotpatch = () => {};',
    'const reconcileGlobalBanners = () => {};',
    sourceFunction('autoSyncOf'),
    sourceFunction('syncNeedsImport'),
    sourceFunction('overviewState'),
    sourceFunction('overviewLaunchAction'),
    sourceFunction('overviewLaunchLabel'),
    sourceFunction('renderOverviewStatus'),
    /* 与真实的 renderOverview 一致：总览主卡只有这一个渲染入口。 */
    'const renderOverview = data => renderOverviewStatus(data);',
    sourceFunction('renderAll'),
    'return { renderAll, overviewState };',
  ].join('\n');
  const state = { pendingAction: null, view: 'overview', actionButtons: [], dirtyViews: new Set(), data: null };
  const api = compileFixture('dom', 'state', code)(dom, state);
  return { nodes, state, api };
}

test('renderAll keeps the overview verdict and action for every auto-sync state', () => {
  const { nodes, state, api } = makeOverviewStatusEnv();
  const integration = { mode: 'gateway', imported: true, applied: true, adopted: true, desktop: { managed: true } };
  const cases = [
    ['requires_restart', 'restart', 'restart-kimi'],
    ['syncing', 'syncing', 'open-work'],
    ['deferred_offline', 'deferred', 'open-work'],
    ['waiting_unmanaged', 'takeover', 'restart-kimi'],
    ['synced', 'ready', 'open-work'],
  ];
  for (const [syncState, code, action] of cases) {
    const data = {
      integrationMode: 'gateway',
      models: [{ id: 'conn/resp/a' }],
      kimiProcess: { running: true, state: 'running' },
      integration: { ...integration, autoSync: { state: syncState } },
      operation: { action: 'auto-sync', state: syncState },
    };
    const expected = api.overviewState(data);
    assert.equal(expected.code, code, syncState + ' must map to ' + code);
    state.data = data;
    api.renderAll();
    assert.equal(nodes['ob-verdict-word'].textContent, expected.word,
      syncState + ': the old onboard overview must not overwrite the verdict');
    assert.equal(nodes['ob-launch'].dataset.action, action, syncState + ': the launch action must follow the verdict');
    assert.equal(nodes['ob-retry-apply'].hidden, true, syncState + ': the legacy retry-apply button stays hidden');
    assert.equal(nodes['handoff'].dataset.tone, expected.tone);
  }
  /* 旧实现里的第二个入口与它的私有 launch 推导都已删除。 */
  assert.doesNotMatch(source, /renderOnboardOverview\(state\.data\)/);
  assert.doesNotMatch(source, /function renderLaunch\(/);
  const delegate = sourceFunction('renderOnboardOverview');
  assert.match(delegate, /renderOverviewStatus\(data\)/);
  assert.doesNotMatch(delegate, /syncState|renderLaunch|onboardRetryApply/);
});

test('a finished auto-sync no longer sticks on “正在自动同步…” or leaks the raw state code', () => {
  const table = source.slice(source.indexOf('const ACTION_STATE = {'), source.indexOf('\n};', source.indexOf('const ACTION_STATE = {')) + 3);
  for (const key of ['synced', 'deferred_offline', 'waiting_unmanaged', 'requires_restart', 'waiting_login', 'idle', 'scheduled', 'syncing']) {
    assert.match(table, new RegExp(key + ':'), 'ACTION_STATE must translate ' + key);
  }
  const nodes = {
    opbar: { dataset: {}, hidden: false },
    opbarDot: { dataset: {} },
    opbarName: { textContent: '' },
    opbarNote: { textContent: '' },
  };
  const renderOperation = compileFixture('dom', `
    const ACTION_LABEL = { 'auto-sync': '自动同步模型目录' };
    ${table}
    const setDot = (element, tone) => { if (element) element.dataset.tone = tone; };
    const setText = (element, text) => { if (element) element.textContent = text; };
    const setHidden = (element, hidden) => { if (element) element.hidden = Boolean(hidden); };
    const AUTO_SYNC_QUIET_STATES = new Set(['synced', 'idle', 'deferred_offline']);
    ${sourceFunction('isInFlight')}
    ${sourceFunction('operationNote')}
    ${sourceFunction('renderOperation')}
    return renderOperation;
  `)(nodes);

  for (const state of ['synced', 'idle', 'deferred_offline']) {
    nodes.opbar.hidden = false;
    renderOperation({ operation: { action: 'auto-sync', state } });
    assert.equal(nodes.opbar.hidden, true, state + ' is a quiet finished state');
  }
  /* 读回确认目录生效后，残留的 requires_restart 操作记录必须让位给
     integration.autoSync；仍在同步的状态则继续显示这条提示。 */
  nodes.opbar.hidden = false;
  renderOperation({ operation: { action: 'auto-sync', state: 'requires_restart' },
    integration: { autoSync: { state: 'synced' } } });
  assert.equal(nodes.opbar.hidden, true, 'a settled readback retires the stale restart strip');
  renderOperation({ operation: { action: 'auto-sync', state: 'requires_restart' },
    integration: { autoSync: { state: 'syncing' } } });
  assert.equal(nodes.opbar.hidden, false, 'a live sync keeps the strip visible');
  renderOperation({ operation: { action: 'auto-sync', state: 'running' } });
  assert.equal(nodes.opbar.hidden, false);
  assert.match(nodes.opbarName.textContent, /正在自动同步模型目录/);
  assert.equal(nodes.opbarDot.dataset.tone, 'warn');
  renderOperation({ operation: { action: 'auto-sync', state: 'syncing' } });
  assert.match(nodes.opbarName.textContent, /正在自动同步模型目录/);
  renderOperation({ operation: { action: 'auto-sync', state: 'scheduled' } });
  assert.match(nodes.opbarName.textContent, /等待自动同步模型目录/);
  renderOperation({ operation: { action: 'auto-sync', state: 'requires_restart' } });
  assert.match(nodes.opbarName.textContent, /需要重启 Kimi 生效/);
  assert.doesNotMatch(nodes.opbarName.textContent, /requires_restart/);
  assert.equal(nodes.opbarDot.dataset.tone, 'warn');
  renderOperation({ operation: { action: 'auto-sync', state: 'failed', reason: 'direct_import_failed' } });
  assert.equal(nodes.opbarDot.dataset.tone, 'bad');
  assert.match(nodes.opbarNote.textContent, /本次直连配置未能写入 Kimi/);
  assert.doesNotMatch(nodes.opbarNote.textContent, /direct_import_failed/);
  assert.doesNotMatch(nodes.opbarName.textContent, /failed|synced|deferred_offline/);
});

test('a removed takeover survives later read-only operations and direct limits never ask for a restart', () => {
  const overviewState = makeOverviewState();
  const restartBannerState = makeRestartBannerState();
  const removed = {
    integrationMode: 'gateway',
    models: [{ id: 'conn/resp/a' }],
    integration: { imported: false, autoSync: { reason: 'disconnected' } },
    operation: { action: 'check-compatibility', state: 'done' },
  };
  assert.equal(overviewState(removed).code, 'restored');
  assert.equal(restartBannerState(removed), null, 'a removed takeover must not promote a restart');

  const directLimited = {
    integrationMode: 'direct',
    models: [{ id: 'conn/resp/a' }],
    kimiProcess: { running: true, state: 'running' },
    integration: { desktop: { managed: false }, autoSync: { state: 'waiting_unmanaged' } },
    directMode: { supported: false },
  };
  const unsupported = overviewState(directLimited);
  assert.equal(unsupported.code, 'unsupported');
  assert.equal(unsupported.launch, 'open-connection');
  assert.equal(restartBannerState(directLimited), null);

  const noEligible = { ...directLimited, directMode: { supported: true, eligibleModels: 0 } };
  const noEligibleVerdict = overviewState(noEligible);
  assert.equal(noEligibleVerdict.code, 'no-eligible');
  assert.equal(noEligibleVerdict.launch, 'open-models');
  assert.match(noEligibleVerdict.note, /工具调用/);
  assert.equal(restartBannerState(noEligible), null);

  /* 网关模式下旧直连来源欠清理时不能说「已就绪」。 */
  const cleanup = overviewState({
    integrationMode: 'gateway',
    models: [{ id: 'conn/resp/a' }],
    kimiProcess: { running: true },
    integration: { imported: true, applied: true, adopted: true, desktop: { managed: true },
      autoSync: { state: 'synced' },
      nativeImport: { reason: 'route_cleanup_pending', routeCleanupPending: true } },
  });
  assert.equal(cleanup.code, 'pending');
  assert.equal(cleanup.word, '切换收尾未完成');

  /* 同步失败与等待登录都不属于「已写入、只差重启」。 */
  const failedSync = { integrationMode: 'gateway', models: [{ id: 'a' }],
    kimiProcess: { running: true },
    integration: { imported: false, applied: true, adopted: false, desktop: { managed: true }, autoSync: { state: 'failed' } } };
  assert.equal(restartBannerState(failedSync), null);
  const waitingLogin = { ...failedSync, integration: { ...failedSync.integration, autoSync: { state: 'waiting_login' } } };
  assert.equal(restartBannerState(waitingLogin), null);
});

test('a provider mismatch asks for one repair sync instead of reporting ready', () => {
  const overviewState = makeOverviewState();
  const data = {
    integrationMode: 'gateway',
    models: [{ id: 'conn/resp/a' }],
    kimiProcess: { running: true, state: 'running' },
    integration: { mode: 'gateway', imported: true, applied: true, adopted: true,
      desktop: { managed: true }, autoSync: { state: 'synced' } },
    kimiK3State: 'provider_mismatch',
  };
  /* 官方用的是临时来源标识：模型确实导入了，但直切会新建会话，不能说已就绪。 */
  const verdict = overviewState(data);
  assert.equal(verdict.code, 'repair');
  assert.equal(verdict.tone, 'warn');
  assert.equal(verdict.word, '需修复原位切换');
  assert.equal(verdict.launch, 'connect-kimi');
  assert.equal(verdict.launchLabel, '重新同步修复');
  assert.match(verdict.note, /下拉框直切会新建空白会话/);
  assert.match(verdict.note, /重新同步修复/);

  /* 正常就绪保持原样。 */
  for (const state of ['ready', '']) {
    const normal = overviewState({ ...data, kimiK3State: state });
    assert.equal(normal.code, 'ready', state + ' must keep the ready verdict');
    assert.equal(normal.word, '已就绪');
    assert.equal(normal.launch, 'launch-kimi');
  }

  /* 更紧要的状态排在修复之前：还没同步完、要重启时先说那件事。 */
  assert.equal(overviewState({ ...data, integration: { ...data.integration, autoSync: { state: 'requires_restart' } } }).code, 'restart');
  assert.equal(overviewState({ ...data, integration: { ...data.integration, autoSync: { state: 'syncing' } } }).code, 'syncing');

  /* 直连模式不消费这个字段。 */
  const direct = overviewState({
    integrationMode: 'direct',
    models: [{ id: 'conn/resp/a' }],
    kimiProcess: { running: true },
    kimiK3State: 'provider_mismatch',
    integration: { mode: 'direct', imported: true, applied: true, adopted: true,
      state: 'ready', aliases: { 'conn/resp/a': 'byok-src-1/model-a' },
      desktop: { managed: true }, autoSync: { state: 'synced' } },
    directMode: { supported: true, staticHostsReady: true, eligibleModelIds: ['conn/resp/a'] },
  });
  assert.equal(direct.code, 'ready');
});

test('the overview repair action runs the manual sync through the launch button', () => {
  const { nodes, state, api } = makeOverviewStatusEnv();
  state.data = {
    integrationMode: 'gateway',
    models: [{ id: 'conn/resp/a' }],
    kimiProcess: { running: true, state: 'running' },
    integration: { mode: 'gateway', imported: true, applied: true, adopted: true,
      desktop: { managed: true }, autoSync: { state: 'synced' } },
    kimiK3State: 'provider_mismatch',
  };
  api.renderAll();
  assert.equal(nodes['ob-verdict-word'].textContent, '需修复原位切换');
  assert.equal(nodes['ob-launch'].dataset.action, 'connect-kimi');
  assert.match(nodes['ob-launch'].textContent, /重新同步修复/);
  assert.equal(nodes['ob-launch-hint'].hidden, false);
  assert.match(nodes['ob-launch-hint'].textContent, /无需重启本软件/);
  assert.equal(nodes['handoff'].dataset.tone, 'warn');

  /* 正常就绪时按钮回到启动/打开，提示收起。 */
  state.data = { ...state.data, kimiK3State: 'ready' };
  api.renderAll();
  assert.equal(nodes['ob-launch'].dataset.action, 'open-work');
  assert.equal(nodes['ob-launch-hint'].hidden, true);
});

test('recoverable sync failures turn the overview action into a connect-kimi recovery', () => {
  const overviewState = makeOverviewState();
  const base = {
    integrationMode: 'gateway',
    models: [{ id: 'conn/resp/a' }],
    kimiProcess: { running: true, state: 'running' },
    integration: { imported: false, applied: false, desktop: { managed: true } },
  };
  const failed = (reason, extra = {}) => ({
    ...base,
    integration: { ...base.integration, autoSync: { state: 'failed', reason }, ...extra },
  });

  /* 直连首次写 hosts：总览直接给出一次性授权入口，不再指向设置页。 */
  const directPrepare = overviewState(failed('direct_prepare_required'));
  assert.equal(directPrepare.code, 'prepare');
  assert.equal(directPrepare.tone, 'warn');
  assert.equal(directPrepare.launch, 'connect-kimi');
  assert.equal(directPrepare.launchLabel, '准备并同步模型');
  assert.match(directPrepare.note, /准备并同步模型/);
  assert.doesNotMatch(directPrepare.note, /设置」页展开/);

  /* 网关模式的本机解析同样要一次系统授权。 */
  const nativePrepare = overviewState(failed('native_prepare_required'));
  assert.equal(nativePrepare.code, 'prepare');
  assert.equal(nativePrepare.word, '同步需要准备解析');
  assert.equal(nativePrepare.launch, 'connect-kimi');
  assert.equal(nativePrepare.launchLabel, '准备并同步模型');
  assert.match(nativePrepare.note, /系统授权/);

  /* 账号已变化且新账号已经确认登录：动作是同步到当前账号，不是再登录。 */
  const accountChanged = overviewState(failed('account_changed', { readback: { accountVerified: true } }));
  assert.equal(accountChanged.code, 'account-sync');
  assert.equal(accountChanged.word, '当前账号待同步');
  assert.equal(accountChanged.launch, 'connect-kimi');
  assert.equal(accountChanged.launchLabel, '同步到当前账号');
  assert.match(accountChanged.note, /确认当前账号/);
  assert.doesNotMatch(accountChanged.note, /打开 \/ 启动 Kimi/);

  /* 官方入口未就绪：连字符与下划线两种回执都指向重新准备。 */
  for (const reason of ['native_import_feature-disabled', 'native_import_feature_disabled']) {
    const disabled = overviewState(failed(reason));
    assert.equal(disabled.code, 'prepare', reason);
    assert.equal(disabled.word, '需重新准备连接', reason);
    assert.equal(disabled.launch, 'connect-kimi', reason);
    assert.equal(disabled.launchLabel, '重新准备并同步', reason);
    assert.match(disabled.note, /自定义模型入口/, reason);
  }

  /* 账号还没核实时不能冒充成可同步：仍按登录/失败处理。 */
  const unverified = overviewState(failed('account_changed'));
  assert.notEqual(unverified.code, 'account-sync');
  assert.notEqual(unverified.launch, 'connect-kimi');

  /* 兜底文案自带句号时不能再补一个。 */
  const generic = overviewState(failed('direct_import_failed'));
  assert.equal(generic.code, 'failed');
  assert.doesNotMatch(generic.note, /。。/);
  assert.match(generic.note, /可在「设置」页查看原因并重试/);
});

test('an idle integration that still needs a native import keeps the recovery action', () => {
  const overviewState = makeOverviewState();
  const base = {
    integrationMode: 'gateway',
    models: [{ id: 'conn/resp/a' }],
    kimiProcess: { running: true, state: 'running' },
    integration: { state: 'needs-native-import', imported: false, applied: false,
      desktop: { managed: true }, autoSync: { state: 'idle' } },
  };

  /* 守护进程重启后 autoSync 回到 idle：仍需把模型同步到已确认的新账号。 */
  const accountChanged = overviewState({
    ...base,
    integration: { ...base.integration, reason: 'account_changed', readback: { accountVerified: true } },
  });
  assert.equal(accountChanged.code, 'account-sync');
  assert.equal(accountChanged.word, '当前账号待同步');
  assert.equal(accountChanged.launch, 'connect-kimi');
  assert.equal(accountChanged.launchLabel, '同步到当前账号');
  assert.match(accountChanged.note, /另一个登录账号.*当前账号已确认登录/);

  /* 外部启动的 Kimi 仍先要求重启接管，不能跳过接管直接同步。 */
  const unmanaged = overviewState({
    ...base,
    integration: { ...base.integration, reason: 'account_changed', readback: { accountVerified: true }, desktop: { managed: false } },
  });
  assert.equal(unmanaged.code, 'takeover');
  assert.equal(unmanaged.launch, 'restart-kimi');

  /* 等待登录优先于账号同步。 */
  const waitingLogin = overviewState({
    ...base,
    integration: { ...base.integration, reason: 'account_changed', readback: { accountVerified: true },
      autoSync: { state: 'waiting_login' } },
  });
  assert.equal(waitingLogin.code, 'login');

  /* 官方入口 feature-disabled 且尚未生效时，后台不会自己恢复。 */
  const disabled = overviewState({
    ...base,
    integration: { ...base.integration, nativeImport: { reason: 'native_import_feature-disabled' } },
  });
  assert.equal(disabled.code, 'prepare');
  assert.equal(disabled.word, '需重新准备连接');
  assert.equal(disabled.launch, 'connect-kimi');
  assert.equal(disabled.launchLabel, '重新准备并同步');

  /* 已经生效的配置不因为一条旧回执被降级成「需重新准备」。 */
  const applied = overviewState({
    ...base,
    integration: { ...base.integration, applied: true, nativeImport: { reason: 'native_import_feature_disabled' } },
  });
  assert.notEqual(applied.launch, 'connect-kimi');

  /* 兼容性门禁仍然优先，不能靠一次同步绕过。 */
  const blocked = overviewState({
    ...base,
    compatibility: { guards: { modelSyncWriteBlocked: true } },
    integration: { ...base.integration, nativeImport: { reason: 'native_import_feature-disabled' } },
  });
  assert.equal(blocked.code, 'blocked');
  assert.notEqual(blocked.launch, 'connect-kimi');
});

test('an empty model list sends the overview action to the models page instead of a launch', () => {
  const { nodes, state, api } = makeOverviewStatusEnv();
  state.data = { integrationMode: 'gateway', models: [], kimiProcess: { running: false } };
  api.renderAll();
  assert.equal(nodes['ob-launch'].dataset.action, 'open-models');
  assert.equal(nodes['ob-launch'].textContent, '前往添加模型');
  assert.equal(nodes['ob-launch-hint'].hidden, false);
});

test('canSwitchConversations refuses unreadable lists, unknown Kimi state and busy requests', () => {
  const state = { conversations: { loading: false, pending: false } };
  const fn = compileFixture('state', `
    ${sourceFunction('canSwitchConversations')}
    return canSwitchConversations;
  `)(state);
  assert.equal(fn(null), false);
  assert.equal(fn({ reason: 'conversation_database_missing' }), false);
  assert.equal(fn({ application: 'unknown' }), false);
  assert.equal(fn({ application: 'not_running' }), true);
  state.conversations.loading = true;
  assert.equal(fn({ application: 'not_running' }), false);
  state.conversations.loading = false;
  state.conversations.pending = true;
  assert.equal(fn({ application: 'not_running' }), false);
});

test('an unknown Kimi state disables every conversation switch entry', async () => {
  const env = makeConversationPageEnv({ kimiRunning: false });
  await env.page.refresh();
  env.setList({
    conversations: [
      { conversationKey: 'recent', title: '新会话', workspacePath: '/tmp/a', updatedAtMs: Date.now(), modelAlias: 'k2d8-preview', isByok: false },
    ],
    models: [makeConversationModel()],
    application: 'unknown',
    kimiRunning: false,
  });
  await env.page.refresh();
  const row = env.ui.list.children[0];
  const switchButton = findNode(row, node => node.dataset?.convSwitch === 'recent');
  assert.equal(switchButton.disabled, true);
  assert.equal(findNode(row, node => node.dataset?.convTarget === 'recent').disabled, true);
  assert.equal(env.ui.batchGo.disabled, true);
  assert.equal(env.ui.batchMigrate.disabled, true);
  await switchButton.fire('click');
  await flushConversation();
  assert.equal(env.calls.filter(call => call[1]?.method === 'POST').length, 0, 'unknown state must never write a binding');

  /* 运行状态未知时 onState 必须把列表标成 unknown，而不是当成「未运行」。 */
  env.page.onState({ revision: 'rev-unknown', kimiProcess: { running: false, state: 'unknown' } });
  assert.equal(env.state.conversations.list.application, 'unknown');
  assert.equal(env.state.conversations.list.kimiRunning, false);
  await flushConversation();
});

test('a conversation state change during a read refreshes the new account once', async () => {
  const env = makeConversationPageEnv();
  env.page.onState({ accounts: { currentId: 'old' } });
  const pending = Promise.withResolvers();
  env.setList(pending.promise);
  const reading = env.page.refresh();
  env.page.onState({ accounts: { currentId: 'new' } });
  env.page.onState({ accounts: { currentId: 'new' }, revision: 'next' });
  const current = { conversations: [], models: [], application: 'not_running' };
  env.setList(current);
  pending.resolve({ conversations: [{ conversationKey: 'old' }], models: [], application: 'running' });
  await reading;
  await flushConversation();
  assert.equal(env.calls.length, 2);
  assert.equal(env.state.conversations.list, current);
  assert.equal(env.state.conversations.stale, false);
});

test('old conversation requests cannot dismiss a new session confirmation or report success', async () => {
  for (const switching of [false, true]) {
    const env = makeConversationPageEnv();
    await env.page.refresh();
    const pending = Promise.withResolvers();
    if (switching) {
      env.setReply(pending.promise);
      const box = findNode(env.ui.list.children[0], node => node.dataset?.convSelect);
      box.checked = true;
      await box.fire('change');
      await env.ui.batchGo.fire('click');
      assert.ok(env.state.conversations.pending);
    } else {
      env.setList(pending.promise);
      void env.page.refresh();
    }
    env.state.key = 'new';
    env.state.conversations = { ...env.state.conversations, confirm: { migration: true }, pending: false, loading: false };
    env.ui.confirm.hidden = false;
    pending.resolve({ conversationKeys: ['recent'] });
    await flushConversation();
    assert.equal(env.ui.confirm.hidden, false);
    assert.deepEqual(env.state.conversations.confirm, { migration: true });
    assert.equal(env.toasts.length, 0);
    assert.equal(env.calls.length, 2);
  }
});

test('the conversations page refreshes on return and keeps the user selection when polling', async () => {
  const rows = [
    { conversationKey: 'recent', title: '新会话', workspacePath: '/tmp/a', updatedAtMs: Date.now(), modelAlias: 'k2d8-preview', isByok: false },
    { conversationKey: 'older', title: '旧会话', workspacePath: '/tmp/b', updatedAtMs: Date.now(), modelAlias: 'k2d8-preview', isByok: false },
  ];
  const env = makeConversationPageEnv({ kimiRunning: false, conversations: rows });
  await env.page.refresh();
  env.state.conversations.selected = ['older'];
  env.state.conversations.targets.recent = env.state.conversations.list.models[0].alias;
  env.state.conversations.efforts.recent = 'high';

  /* 离页期间状态变化：只记 stale，等回到会话页再读。 */
  env.state.view = 'overview';
  env.page.onState({ revision: 'rev-1', kimiProcess: { running: false, state: 'not_running' } });
  env.page.onState({ revision: 'rev-2', kimiProcess: { running: false, state: 'not_running' } });
  assert.equal(env.state.conversations.stale, true);
  assert.equal(env.calls.filter(call => call[0] === '/api/work/conversations').length, 1, 'no background fetch while away');
  env.state.view = 'conversations';
  env.page.show();
  await flushConversation();
  assert.equal(env.calls.filter(call => call[0] === '/api/work/conversations').length, 2, 'returning to the page refreshes');
  assert.deepEqual(env.state.conversations.selected, ['older'], 'selection survives the refresh');
  assert.equal(env.state.conversations.efforts.recent, 'high', 'effort choice survives the refresh');
});

test('a save blocked by an advanced field opens the advanced drawer', () => {
  const patterns = sourceFunction('ADVANCED_ERROR_PATTERNS');
  const dom = { mAdvanced: { open: false } };
  const validateEditor = compileFixture('state', 'dom', `
    ${patterns}
    const buildModel = draft => ({ model: { id: draft.id, connectionId: '', protocol: 'responses' }, errors: draft.errors.slice() });
    const findConnection = () => null;
    const connectionProtocol = () => 'responses';
    const connectionLabel = () => '';
    const protocolLabel = value => value;
    ${sourceFunction('errorNeedsAdvanced')}
    ${sourceFunction('validateEditor')}
    return validateEditor;
  `)({ data: { models: [] } }, dom);

  validateEditor({ originalId: null, draft: { id: 'a', errors: [] } });
  assert.equal(dom.mAdvanced.open, false);
  validateEditor({ originalId: null, draft: { id: 'a', errors: ['备用连接最多 8 条。'] } });
  assert.equal(dom.mAdvanced.open, true, 'failover errors live inside the advanced drawer');
  dom.mAdvanced.open = false;
  validateEditor({ originalId: null, draft: { id: 'a', errors: ['定价必须同时填写输入与输出价格；只有一半无法估算花费。'] } });
  assert.equal(dom.mAdvanced.open, true, 'pricing errors live inside the advanced drawer');
  dom.mAdvanced.open = false;
  validateEditor({ originalId: null, draft: { id: 'a', errors: ['上下文窗口必须是正整数。'] } });
  assert.equal(dom.mAdvanced.open, true, 'context errors now live inside the advanced drawer too');
  dom.mAdvanced.open = false;
  validateEditor({ originalId: null, draft: { id: 'a', errors: ['请填写显示名称。'] } });
  assert.equal(dom.mAdvanced.open, false, 'main-field errors leave the drawer as it was');
});

test('a local build without an updater never triggers the focus check', () => {
  const focusUpdateDue = compileFixture('state', `
    const FOCUS_UPDATE_MIN_INTERVAL_MS = 60_000;
    const FOCUS_UPDATE_STALE_MS = 30 * 60 * 1000;
    const FOCUS_UPDATE_BUSY_STATES = ['checking', 'downloading', 'verifying', 'downloaded', 'applying', 'rolling_back', 'waiting_idle'];
    ${sourceFunction('focusUpdateDue')}
    return focusUpdateDue;
  `)({ lastFocusUpdateCheckAt: 0 });
  const now = Date.parse('2026-11-25T12:00:00+08:00');
  /* 'local' 是没有更新器的构建：后端每次都回 503，不能每 60 秒发一次。 */
  assert.equal(focusUpdateDue({ autoCheck: true, state: 'local', lastCheckedAt: '' }, now), false);
  assert.equal(focusUpdateDue({ autoCheck: true, state: 'idle', lastCheckedAt: '' }, now), true);
  assert.equal(focusUpdateDue({ autoCheck: false, state: 'idle', lastCheckedAt: '' }, now), false);
});

test('a disconnect that leaves DNS records behind reports a warning instead of plain success', async () => {
  const toasts = [];
  const code = `
    const ACTION_STATE = { failed: '失败' };
    const ACTION_LABEL = {};
    const showToast = (message, tone) => toasts.push({ message, tone });
    ${sourceFunction('isInFlight')}
    ${sourceFunction('confirmActionResult')}
    return confirmActionResult;
  `;
  const make = (operation) => compileFixture('state', 'toasts', 'reasonText', code)(
    { data: { operation } }, toasts, makeReasonText());
  const confirm = async (operation) => {
    toasts.length = 0;
    const call = make({ id: 'op-d', action: 'disconnect-models', ...operation });
    await call('disconnect-models', 'op-d');
    return toasts.at(-1);
  };

  const clean = await confirm({ state: 'removed', result: { dnsRemoved: true } });
  assert.deepEqual(clean, {
    message: '已断开与 Kimi 的连接并恢复默认，你在本软件保存的服务商和模型仍保留。',
    tone: 'ok',
  });

  const cancelled = await confirm({ state: 'removed', result: { dnsRemoved: false, dnsWarning: 'setup_cancelled' } });
  assert.equal(cancelled.tone, 'warn');
  assert.equal(cancelled.message,
    '已断开与 Kimi 的连接并恢复默认；系统授权已取消，本机域名规则保留未清理。你的服务商配置仍安全保留。');
  assert.doesNotMatch(cancelled.message, /尚未继续原生接入/);

  const failed = await confirm({ state: 'removed', result: { dnsRemoved: false, dnsWarning: 'setup_authorization_failed' } });
  assert.equal(failed.tone, 'warn');
  assert.equal(failed.message,
    '已断开与 Kimi 的连接并恢复默认；本机域名规则未完全清理（' + makeReasonText()('setup_authorization_failed') + '）。你的服务商配置仍保留。');

  const unknown = await confirm({ state: 'removed', result: { dnsRemoved: false, dnsWarning: 'dns_cleanup_failed' } });
  assert.equal(unknown.tone, 'warn');
  assert.match(unknown.message, /本机域名规则未完全清理（dns_cleanup_failed）/);
});

test('a tray update request before the shell is revealed is replayed once', () => {
  const calls = [];
  const dom = { shell: { hidden: true } };
  const panel = { tagName: 'SECTION' };
  const check = { focus(options) { calls.push(['focus', options]); } };
  const api = compileFixture('dom', '$', 'setView', 'scrollMainToElement', `
    let pendingUpdatesPanelReveal = false;
    ${sourceFunction('openUpdatesPanel')}
    ${sourceFunction('flushPendingUpdatesPanelReveal')}
    return { openUpdatesPanel, flushPendingUpdatesPanelReveal, pending: () => pendingUpdatesPanelReveal };
  `)(dom, id => (id === 'update-panel' ? panel : id === 'upd-check' ? check : null),
    view => calls.push(['view', view]),
    element => calls.push(['scroll', element]));

  api.openUpdatesPanel();
  assert.deepEqual(calls, [['view', 'maintenance']]);
  assert.equal(api.pending(), true, 'the reveal must wait for #shell');
  dom.shell.hidden = false;
  api.flushPendingUpdatesPanelReveal();
  assert.equal(calls.filter(call => call[0] === 'scroll' && call[1] === panel).length, 1);
  assert.equal(calls.filter(call => call[0] === 'focus').length, 1);
  assert.deepEqual(calls.find(call => call[0] === 'focus')[1], { preventScroll: true });
  assert.equal(api.pending(), false);
  api.flushPendingUpdatesPanelReveal();
  assert.equal(calls.filter(call => call[0] === 'scroll').length, 1, 'only replayed once');
});

test('the top-bar refresh also reloads the conversations page', () => {
  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  const start = appText.indexOf('dom.refresh?.addEventListener');
  assert.notEqual(start, -1);
  const block = appText.slice(start, appText.indexOf('dom.connRetry?.', start));
  assert.match(block, /state\.view === 'conversations'/);
  assert.match(block, /conversationsPanel\.refresh\(\)/);
  assert.match(block, /plusPanel\.refresh\(\{\s*live:\s*true\s*\}\)/);
  assert.match(block, /usagePanel\.reload\(\{\s*liveQuota:\s*true\s*\}\)/);
});

test('the workspace bar only offers a manual resync where auto-sync cannot finish alone', () => {
  assert.match(htmlSource, /id="workspace-resync"/);
  assert.match(htmlSource, /id="workspace-resync"[^>]*data-action="connect-kimi"|data-action="connect-kimi"[^>]*id="workspace-resync"/);
  const { render, nodes } = makeWorkspaceSyncEnv();
  const models = [{ id: 'conn/resp/model-a' }];

  render({ integrationMode: 'gateway', models, integration: { imported: false },
    operation: { action: 'disconnect-models', state: 'removed' } });
  assert.equal(nodes['workspace-resync'].hidden, false);
  assert.match(nodes['workspace-sync-note'].textContent, /重新同步模型/);

  render({ integrationMode: 'direct', models, integration: { mode: 'gateway' } });
  assert.equal(nodes['workspace-resync'].hidden, false);

  render({ integrationMode: 'direct', models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true, eligibleModels: 1, eligibleModelIds: ['conn/resp/model-a'] },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } } });
  assert.equal(nodes['workspace-sync-state'].textContent, '已直连同步到 Kimi');
  assert.equal(nodes['workspace-resync'].hidden, true, 'a settled direct import needs no manual resync');

  render({ integrationMode: 'gateway', models,
    directMode: { mode: 'gateway', supported: true, routeCleanupPending: true },
    integration: { mode: 'gateway', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } } });
  assert.equal(nodes['workspace-sync-state'].textContent, '切换收尾未完成');
  assert.equal(nodes['workspace-resync'].hidden, false);

  render({ integrationMode: 'gateway', models,
    compatibility: { guards: { modelSyncWriteBlocked: true } },
    integration: { mode: 'gateway', imported: true } });
  assert.equal(nodes['workspace-resync'].hidden, true, 'a compatibility gate cannot be bypassed by resync');

  render({ integrationMode: 'direct', models, directMode: { mode: 'direct', supported: false },
    integration: { mode: 'gateway' } });
  assert.equal(nodes['workspace-sync-state'].textContent, '当前官方 Kimi 不支持直连');
  assert.equal(nodes['workspace-resync'].hidden, true);

  render({ integrationMode: 'direct', models, directMode: { mode: 'direct', supported: true, eligibleModels: 0 },
    integration: { mode: 'gateway' } });
  assert.equal(nodes['workspace-sync-state'].textContent, '没有可直连的模型');
  assert.equal(nodes['workspace-resync'].hidden, true);
});

test('the batch migrate action follows the model selected in the toolbar, not the first one', async () => {
  const first = makeConversationModel({ alias: 'byok-kth-kimi/kimi-a', displayName: '模型 A', previousAlias: 'byok-kth-kimi/group/a', migrationCount: 1 });
  const second = makeConversationModel({ alias: 'byok-kth-kimi/kimi-b', displayName: '模型 B', previousAlias: 'byok-kth-kimi/group/b', migrationCount: 1 });
  const rows = [
    { conversationKey: 'k1', title: 'A', workspacePath: '/tmp/a', updatedAtMs: Date.now(), modelAlias: 'byok-kth-kimi/group/a', isByok: true },
    { conversationKey: 'k2', title: 'B', workspacePath: '/tmp/b', updatedAtMs: Date.now(), modelAlias: 'byok-kth-kimi/group/b', isByok: true },
  ];
  const env = makeConversationPageEnv({ kimiRunning: false, models: [first, second], conversations: rows });
  env.setReply({ conversationKeys: ['k2'], kimiRestarted: false });
  await env.page.refresh();
  assert.equal(env.ui.batchMigrate.disabled, false, 'the default first model also has a match');

  /* 选中第二个模型后，批量迁移必须迁移第二个模型的旧别名会话。 */
  env.ui.batchModel.value = second.alias;
  await env.ui.batchModel.fire('change');
  env.ui.batchEffort.value = 'high';
  await env.ui.batchEffort.fire('change');
  await env.ui.batchMigrate.fire('click');
  await flushConversation();
  const post = env.calls.find(call => call[1]?.method === 'POST');
  assert.equal(post[1].body.targetModelAlias, second.alias);
  assert.equal(post[1].body.thinkingLevel, 'high');
  assert.equal(post[1].body.migratePreviousAlias, true);

  /* 选中没有 previousAlias 的模型时迁移按钮必须禁用。 */
  env.state.conversations.batchModel = '';
  env.setList({ conversations: rows, models: [makeConversationModel({ alias: 'byok-kth-kimi/kimi-c' })], application: 'not_running', kimiRunning: false });
  await env.page.refresh();
  assert.equal(env.ui.batchMigrate.disabled, true);
});

test('a restart failure is translated instead of exposing the raw reason code', async () => {
  /* 直接使用 app-core.js 的真实 reasonText：生产表缺项时这条用例必须失败。 */
  const reasonText = makeReasonText();
  assert.match(reasonText('conversation_kimi_restart_failed'), /Kimi 未能自动重开/);
  const env = makeConversationPageEnv({ kimiRunning: true, reasonText });
  env.setReply({ conversationKeys: ['recent'], kimiRestarted: false, restartReason: 'conversation_kimi_restart_failed' });
  await env.page.refresh();
  const row = env.ui.list.children[0];
  const switchButton = findNode(row, node => node.dataset?.convSwitch === 'recent');
  await switchButton.fire('click');
  const submit = findNode(row, node => node.dataset?.convConfirmSubmit === 'recent');
  await submit.fire('click');
  await flushConversation();
  assert.match(env.ui.result.textContent, /Kimi 未能自动重开，请手动打开 Kimi 后继续/);
  assert.doesNotMatch(env.ui.result.textContent, /conversation_kimi_restart_failed/);
});

test('polling never rebuilds the conversations page while a confirmation is open', async () => {
  const env = makeConversationPageEnv({ kimiRunning: true });
  await env.page.refresh();
  const row = env.ui.list.children[0];
  const switchButton = findNode(row, node => node.dataset?.convSwitch === 'recent');
  await switchButton.fire('click');
  assert.equal(findNode(row, node => node.dataset?.convConfirm === 'recent').hidden, false);

  /* 轮询带来新 revision：展开中的确认条必须留着，只标记 stale。 */
  env.page.onState({ revision: 'rev-1', kimiProcess: { running: true, state: 'checked' } });
  env.page.onState({ revision: 'rev-2', kimiProcess: { running: true, state: 'checked' } });
  assert.equal(env.state.conversations.stale, true);
  assert.equal(env.calls.filter(call => call[0] === '/api/work/conversations').length, 1, 'no reload while confirming');
  assert.equal(findNode(env.ui.list.children[0], node => node.dataset?.convConfirm === 'recent').hidden, false);

  /* 轮询还会调用 show()：只要确认条还开着，就必须继续等。 */
  env.page.show();
  await flushConversation();
  assert.equal(env.calls.filter(call => call[0] === '/api/work/conversations').length, 1, 'show() must not rebuild the open confirm either');
  assert.equal(findNode(env.ui.list.children[0], node => node.dataset?.convConfirm === 'recent').hidden, false);
});

test('a known Kimi state releases the switch guard that an unknown state set', async () => {
  const env = makeConversationPageEnv({ kimiRunning: false });
  await env.page.refresh();
  env.page.onState({ revision: 'rev-1', kimiProcess: { running: false, state: 'checked' } });
  env.page.onState({ revision: 'rev-2', kimiProcess: { running: false, state: 'unknown' } });
  assert.equal(env.state.conversations.list.application, 'unknown');
  env.page.onState({ revision: 'rev-3', kimiProcess: { running: false, state: 'checked' } });
  assert.equal(env.state.conversations.list.application, 'not_running');
  env.page.onState({ revision: 'rev-4', kimiProcess: { running: true, state: 'checked' } });
  assert.equal(env.state.conversations.list.kimiRunning, true);
  await flushConversation();
});

/* ---------- 原因码翻译与会话页边界（独立审查跟进） ---------- */

test('reasonText translates every reason code the UI can show', () => {
  const reasonText = makeReasonText();
  const codes = [
    'conversation_kimi_restart_failed',
    'native_import_failed',
    'native_import_store_changed',
    'native_import_foreign_source',
    'native_import_provider_reset_failed',
    'native_import_non_canonical_provider',
    'native_import_apply_failed',
    'model_provider_reset_pending',
    'direct_prepare_required',
    'model_sync_write_blocked',
    'configuration_unavailable',
    'kimi_not_running',
    'unmanaged_kimi_running',
    'disconnected',
    'waiting_login',
    'account_changed',
  ];
  for (const code of codes) {
    const text = reasonText(code);
    assert.ok(text && text !== code, code + ' must be translated');
    assert.match(text, /[\u4e00-\u9fff]/, code + ' must resolve to Chinese');
    assert.doesNotMatch(text, new RegExp(code), code + ' must not leak the raw code');
  }
  assert.match(reasonText('configuration_unavailable'), /暂时无法读取本地配置/);
  assert.match(reasonText('direct_prepare_required'), /系统域名配置授权/);
  assert.match(reasonText('conversation_kimi_restart_failed'), /Kimi 未能自动重开/);
  const nonCanonical = reasonText('native_import_non_canonical_provider');
  assert.match(nonCanonical, /模型切换/);
  assert.match(nonCanonical, /重新同步/);
  assert.doesNotMatch(nonCanonical, /native_import/);
  const applyFailed = reasonText('native_import_apply_failed');
  assert.match(applyFailed, /生效/);
  assert.doesNotMatch(applyFailed, /native_import/);
});

test('BYOK preparation and disconnection reasons state the exact next step', () => {
  const reasonText = makeReasonText();
  const cases = [
    ['native_prepare_required', /重新同步模型/, /系统授权/],
    ['native_import_feature-disabled', /一键恢复连接/, /自定义模型入口/],
    ['native_import_feature_disabled', /一键恢复连接/, /自定义模型入口/],
    ['model_disconnect_feature_disabled', /重新同步模型/, /模型入口/],
    ['model_disconnect_no_account', /完成账号登录/, /断开连接并还原/],
    ['model_disconnect_byok_not_ready', /尚未就绪/, /重启 Kimi/],
    ['native_import_no_account', /完成账号登录/, /重新同步模型/],
    ['native_import_byok_not_ready', /正在初始化/, /重启 Kimi/, /重新同步模型/],
  ];
  for (const [code, ...patterns] of cases) {
    const text = reasonText(code);
    assert.notEqual(text, code, code + ' must be translated');
    for (const pattern of patterns) assert.match(text, pattern, code);
    assert.doesNotMatch(text, /native_|model_disconnect/, code + ' must not leak the raw code');
  }
  /* 官方页面给连字符代码，Go 侧可能给下划线代码：同一句文案。 */
  assert.equal(reasonText('native_import_feature-disabled'), reasonText('native_import_feature_disabled'));
  assert.equal(reasonText('native_import_feature-disabled'),
    'Kimi 的自定义模型入口尚未就绪，点击「一键恢复连接」即可自动修复并同步。');
});

test('the connection line points a changed account at a model sync instead of another launch', () => {
  const nativeConnectionText = makeNativeConnectionText();
  for (const reason of ['account_changed', 'native_import_account_changed']) {
    const text = nativeConnectionText({
      integrationMode: 'gateway',
      models: [{ id: 'conn/resp/a' }],
      integration: { state: 'needs-native-import', nativeImport: { reason }, readback: { accountVerified: true } },
    });
    assert.match(text, /另一个登录账号/, reason);
    assert.match(text, /同步到当前账号/, reason);
    assert.doesNotMatch(text, /打开 \/ 启动 Kimi/, reason);
  }
  for (const reason of ['native_import_feature-disabled', 'native_import_feature_disabled']) {
    const text = nativeConnectionText({
      integrationMode: 'gateway',
      models: [{ id: 'conn/resp/a' }],
      integration: { state: 'needs-native-import', nativeImport: { reason } },
    });
    assert.match(text, /重新准备并同步/, reason);
    assert.match(text, /重新同步模型/, reason);
    assert.match(text, /自定义模型入口/, reason);
  }
});

test('model disconnect recovery codes also have ERROR_HINT copy', () => {
  const start = source.indexOf('const ERROR_HINT = {');
  assert.notEqual(start, -1);
  const end = source.indexOf('\n};', start);
  assert.notEqual(end, -1);
  const hints = compileFixture(`${source.slice(start, end + 3)}; return ERROR_HINT;`)();
  assert.match(hints.model_disconnect_feature_disabled, /重新同步模型/);
  assert.match(hints.model_disconnect_no_account, /完成账号登录/);
  assert.match(hints.model_disconnect_byok_not_ready, /重启 Kimi/);
});

test('the workspace bar offers a manual resync when static hosts are still missing', () => {
  const { render, nodes } = makeWorkspaceSyncEnv();
  const models = [{ id: 'conn/resp/model-a' }];
  render({ integrationMode: 'direct', models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: false,
      eligibleModels: 1, eligibleModelIds: ['conn/resp/model-a'] },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' } } });
  assert.equal(nodes['workspace-sync-state'].textContent, '已直连同步到 Kimi');
  assert.match(nodes['workspace-sync-note'].textContent, /补齐静态 hosts/);
  assert.equal(nodes['workspace-resync'].hidden, false, 'missing static hosts needs one manual resync');
});

test('the models page exposes a one-click resync for recoverable sync failures', () => {
  const { render, nodes } = makeWorkspaceSyncEnv();
  const models = [{ id: 'conn/resp/model-a' }];
  const base = {
    integrationMode: 'gateway',
    models,
    kimiProcess: { running: true, state: 'running' },
    integration: { imported: false, applied: false, desktop: { managed: true } },
  };
  const directMode = { mode: 'direct', supported: true, staticHostsReady: true,
    eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1 };
  const directBase = {
    ...base,
    integrationMode: 'direct',
    directMode,
    integration: { ...base.integration, mode: 'direct' },
  };

  /* 这些失败码只在直连模式出现：恢复分支必须在 direct 稳态之前生效。 */
  render({
    ...directBase,
    integration: { ...directBase.integration, autoSync: { state: 'failed', reason: 'direct_prepare_required' } },
  });
  assert.equal(nodes['workspace-resync'].hidden, false);
  assert.equal(nodes['workspace-sync-state'].textContent, '同步未完成，可重新同步');
  assert.match(nodes['workspace-sync-note'].textContent, /系统授权/);
  assert.match(nodes['workspace-sync-note'].textContent, /重新同步模型/);
  assert.doesNotMatch(nodes['workspace-sync-note'].textContent, /在设置页/);

  render({
    ...directBase,
    integration: { ...directBase.integration, autoSync: { state: 'failed', reason: 'direct_import_failed' } },
  });
  assert.equal(nodes['workspace-resync'].hidden, false);
  assert.match(nodes['workspace-sync-note'].textContent, /本次直连配置未能写入 Kimi/);
  assert.match(nodes['workspace-sync-note'].textContent, /重新同步模型/);
  assert.doesNotMatch(nodes['workspace-sync-note'].textContent, /。。/);

  /* 旧目录已经完整同步过，但新一次自动同步失败：不能继续报「已直连同步」。 */
  render({
    ...directBase,
    integration: {
      mode: 'direct', state: 'ready', applied: true, adopted: true,
      aliases: { 'conn/resp/model-a': 'byok-uuid/model-a' },
      desktop: { managed: true },
      autoSync: { state: 'failed', reason: 'direct_import_failed' },
    },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '同步未完成，可重新同步');
  assert.doesNotMatch(nodes['workspace-sync-state'].textContent, /已直连同步/);
  assert.equal(nodes['workspace-resync'].hidden, false, 'a new failure must not be masked by an older synced catalog');

  render({
    ...base,
    integration: { ...base.integration, state: 'needs-native-import', reason: 'account_changed',
      readback: { accountVerified: true } },
  });
  assert.equal(nodes['workspace-resync'].hidden, false, 'a verified account change needs one manual sync');
  assert.equal(nodes['workspace-sync-state'].textContent, '当前账号待同步');
  assert.match(nodes['workspace-sync-note'].textContent, /当前账号/);

  for (const reason of ['native_import_feature-disabled', 'native_import_feature_disabled']) {
    render({
      ...base,
      integration: { ...base.integration, nativeImport: { reason } },
    });
    assert.equal(nodes['workspace-resync'].hidden, false, reason + ' needs one manual repair sync');
    assert.equal(nodes['workspace-sync-state'].textContent, '需重新准备连接');
    assert.match(nodes['workspace-sync-note'].textContent, /准备本机解析/);
    assert.match(nodes['workspace-sync-note'].textContent, /重新同步模型/);
  }

  /* 自动同步失败且账号未核实时：先要求登录，不露出会失败的重同步按钮。 */
  render({
    ...base,
    integration: { ...base.integration, autoSync: { state: 'failed', reason: 'account_changed' },
      readback: { accountVerified: false } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '需要登录 Kimi');
  assert.equal(nodes['workspace-resync'].hidden, true);

  /* 账号尚未核实时不冒充可同步：保持普通等待提示并收起按钮。 */
  render({
    ...base,
    integration: { ...base.integration, state: 'needs-native-import', reason: 'account_changed',
      readback: { accountVerified: false } },
  });
  assert.equal(nodes['workspace-resync'].hidden, true);
});

test('stale native import receipts never override a settled or restarting sync', () => {
  const { render, nodes } = makeWorkspaceSyncEnv();
  const models = [{ id: 'conn/resp/model-a' }];
  const aliases = { 'conn/resp/model-a': 'byok-uuid/model-a' };
  const staleFeature = { ok: false, reason: 'native_import_feature-disabled' };

  /* 已读回并生效的网关配置：历史 feature-disabled 回执不能把它降级。 */
  render({
    integrationMode: 'gateway',
    models,
    integration: { state: 'ready', applied: true, adopted: true, aliases, nativeImport: staleFeature },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '已同步到 Kimi Work');
  assert.equal(nodes['workspace-resync'].hidden, true);
  assert.equal(nodes['workspace-restart'].hidden, true);

  /* 账号变化回执也可能来自历史同步；applied 后同样不能重新拉回待同步。 */
  render({
    integrationMode: 'gateway',
    models,
    integration: { state: 'ready', applied: true, adopted: true, aliases,
      readback: { accountVerified: true }, nativeImport: { reason: 'account_changed' } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '已同步到 Kimi Work');
  assert.equal(nodes['workspace-resync'].hidden, true);

  /* 已直连同步完成的配置同理。 */
  render({
    integrationMode: 'direct',
    models,
    directMode: { mode: 'direct', supported: true, staticHostsReady: true,
      eligibleModelIds: ['conn/resp/model-a'], eligibleModels: 1, totalModels: 1 },
    integration: { mode: 'direct', state: 'ready', applied: true, adopted: true, aliases, nativeImport: staleFeature },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '已直连同步到 Kimi');
  assert.equal(nodes['workspace-resync'].hidden, true);

  /* 回执要求重启：重启按钮不能被历史失败码或重同步入口盖掉。 */
  render({
    integrationMode: 'gateway',
    models,
    integration: { applied: true, adopted: false, desktop: { managed: true },
      nativeImport: { state: 'requires-restart', requiresRestart: true, reason: 'native_import_feature-disabled' } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '需要重启 Kimi');
  assert.equal(nodes['workspace-restart'].hidden, false);
  assert.equal(nodes['workspace-resync'].hidden, true);

  render({
    integrationMode: 'gateway',
    models,
    integration: { applied: true, adopted: false,
      autoSync: { state: 'requires_restart', reason: 'native_import_feature-disabled' } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '需要重启 Kimi');
  assert.equal(nodes['workspace-restart'].hidden, false);
  assert.equal(nodes['workspace-resync'].hidden, true);

  /* 空模型时只提示先添加模型：不露出会失败的重同步，重启按钮保持收起。 */
  render({
    integrationMode: 'direct',
    models: [],
    directMode: { mode: 'direct', supported: true, staticHostsReady: true,
      eligibleModelIds: [], eligibleModels: 0, totalModels: 0 },
    integration: { mode: 'direct', autoSync: { state: 'failed', reason: 'direct_prepare_required' } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '尚未添加模型');
  assert.equal(nodes['workspace-resync'].hidden, true);
  assert.equal(nodes['workspace-restart'].hidden, true);

  /* 等待登录优先于历史 feature-disabled。 */
  render({
    integrationMode: 'gateway',
    models,
    kimiProcess: { running: true },
    integration: { applied: false, desktop: { managed: true }, autoSync: { state: 'waiting_login' },
      nativeImport: { reason: 'native_import_feature-disabled' } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '需要登录 Kimi');
  assert.equal(nodes['workspace-resync'].hidden, true);

  /* 未托管运行且存在恢复需求：先重启接管，不显示会失败的重同步。 */
  render({
    integrationMode: 'gateway',
    models,
    kimiProcess: { running: true },
    integration: { applied: false, desktop: { managed: false },
      autoSync: { state: 'failed', reason: 'native_prepare_required' } },
  });
  assert.equal(nodes['workspace-sync-state'].textContent, '需要重启并连接 Kimi');
  assert.equal(nodes['workspace-restart'].hidden, false);
  assert.equal(nodes['workspace-resync'].hidden, true);
});

test('a live account change is not masked by a stale native import failure', () => {
  const overviewState = makeOverviewState();
  const { render, nodes } = makeWorkspaceSyncEnv();
  const models = [{ id: 'conn/resp/model-a' }];
  const data = {
    integrationMode: 'gateway',
    models,
    kimiProcess: { running: true, state: 'running' },
    integration: { state: 'needs-native-import', applied: false, readback: { accountVerified: true },
      desktop: { managed: true }, reason: 'account_changed', nativeImport: { reason: 'native_import_failed' } },
  };

  const verdict = overviewState(data);
  assert.equal(verdict.code, 'account-sync');
  assert.equal(verdict.launch, 'connect-kimi');
  assert.equal(verdict.launchLabel, '同步到当前账号');

  render(data);
  assert.equal(nodes['workspace-sync-state'].textContent, '当前账号待同步');
  assert.equal(nodes['workspace-resync'].hidden, false);
});

test('a deleted model drops its stale effort and batch selection instead of submitting an invalid level', async () => {
  const modelA = makeConversationModel({ alias: 'byok-kth-kimi/kimi-a', displayName: '模型 A', supportEfforts: ['low', 'high'], defaultEffort: '' });
  const modelB = makeConversationModel({ alias: 'byok-kth-kimi/kimi-b', displayName: '模型 B', supportEfforts: ['medium'], defaultEffort: '' });
  const rows = [
    { conversationKey: 'recent', title: '新会话', workspacePath: '/tmp/a', updatedAtMs: Date.now(), modelAlias: 'k2d8-preview', isByok: false },
  ];
  const env = makeConversationPageEnv({ kimiRunning: false, models: [modelA], conversations: rows });
  await env.page.refresh();
  env.state.conversations.targets.recent = modelA.alias;
  env.state.conversations.efforts.recent = 'high';
  env.state.conversations.batchModel = modelA.alias;
  env.state.conversations.batchEffort = 'high';

  /* 模型 A 被删掉，只剩不支持 high 的模型 B。 */
  env.setList({ conversations: rows, models: [modelB], application: 'not_running', kimiRunning: false });
  await env.page.refresh();
  assert.equal(env.state.conversations.targets.recent, modelB.alias);
  assert.equal(env.state.conversations.efforts.recent, undefined, 'high is not a valid level for model B');
  /* 失效的模型 A 别名被丢弃；渲染后回落到当前唯一的模型 B 与它的默认档位。 */
  assert.notEqual(env.state.conversations.batchModel, modelA.alias);
  assert.equal(env.state.conversations.batchModel, modelB.alias);
  assert.equal(env.state.conversations.batchEffort, 'medium');
  assert.equal(env.ui.batchModel.value, modelB.alias);
  const row = env.ui.list.children[0];
  assert.equal(findNode(row, node => node.dataset?.convEffort === 'true').value, 'medium',
    'the row effort falls back to the new model default');

  /* 仍有效的批量选择保留。 */
  env.state.conversations.batchModel = modelB.alias;
  env.state.conversations.batchEffort = 'medium';
  env.setList({ conversations: rows, models: [modelB], application: 'not_running', kimiRunning: false });
  await env.page.refresh();
  assert.equal(env.state.conversations.batchModel, modelB.alias);
  assert.equal(env.state.conversations.batchEffort, 'medium');
});

test('an invalid batch effort falls back to the selected model default', async () => {
  const model = makeConversationModel({ supportEfforts: ['medium'], defaultEffort: '' });
  const env = makeConversationPageEnv({ kimiRunning: false, models: [model] });
  await env.page.refresh();
  env.state.conversations.batchModel = model.alias;
  env.state.conversations.batchEffort = 'high';
  await env.page.refresh();
  assert.equal(env.ui.batchEffort.value, 'medium');
  assert.equal(env.state.conversations.batchEffort, 'medium');
});

test('the batch switch explains a missing target model instead of doing nothing', async () => {
  const env = makeConversationPageEnv({ kimiRunning: false, models: [] });
  env.setList({ conversations: [], models: [], application: 'not_running', kimiRunning: false });
  await env.page.refresh();
  await env.ui.batchGo.fire('click');
  assert.ok(env.toasts.some(([message]) => /请先选择目标模型/.test(message)),
    'a click without a target model must explain itself');
});

test('the row effort select follows the same switch guard as the row button', async () => {
  const env = makeConversationPageEnv({ kimiRunning: false });
  await env.page.refresh();
  const row = env.ui.list.children[0];
  assert.equal(findNode(row, node => node.dataset?.convEffort === 'true').disabled, false);
  env.setList({ conversations: env.state.conversations.list.conversations, models: [makeConversationModel()], application: 'unknown', kimiRunning: false });
  await env.page.refresh();
  const guarded = env.ui.list.children[0];
  assert.equal(findNode(guarded, node => node.dataset?.convEffort === 'true').disabled, true);
  assert.equal(findNode(guarded, node => node.dataset?.convTarget === 'recent').disabled, true);
  assert.equal(findNode(guarded, node => node.dataset?.convSwitch === 'recent').disabled, true);
});

test('the first state adopts an already-loaded conversation list', async () => {
  const env = makeConversationPageEnv({ kimiRunning: false });
  await env.page.refresh();
  assert.equal(env.ui.status.textContent.includes('无法确认'), false);
  /* 冷启动：会话先读到，首个 /api/state 才到，且运行状态未知。 */
  env.page.onState({ revision: 'rev-1', kimiProcess: { running: false, state: 'unknown' } });
  assert.match(env.ui.status.textContent, /暂时无法确认 Kimi 是否正在运行/);
  const row = env.ui.list.children[0];
  if (row) assert.equal(findNode(row, node => node.dataset?.convSwitch === 'recent').disabled, true);
});

test('an unknown transition closes a stale confirm while the user is busy', async () => {
  const env = makeConversationPageEnv({ kimiRunning: true });
  await env.page.refresh();
  const row = env.ui.list.children[0];
  await findNode(row, node => node.dataset?.convSwitch === 'recent').fire('click');
  const confirmHost = findNode(row, node => node.dataset?.convConfirm === 'recent');
  assert.equal(confirmHost.hidden, false);
  env.page.onState({ revision: 'rev-1', kimiProcess: { running: true, state: 'checked' } });
  env.page.onState({ revision: 'rev-2', kimiProcess: { running: true, state: 'unknown' } });
  assert.match(env.ui.status.textContent, /暂时无法确认 Kimi 是否正在运行/);
  assert.equal(confirmHost.hidden, true, 'a confirm that can no longer succeed must close');
  assert.equal(env.state.conversations.rowConfirm, null);
  assert.equal(env.calls.filter(call => call[0] === '/api/work/conversations').length, 1, 'no reload while the user is busy');
});

test('official models are switchable from old BYOK sessions without inheriting effort', async () => {
  const models = [makeConversationModel(), ...[
    ['k3-agent', '官方 · K3'], ['k3d1-agent', '官方 · K3.1 Pro'], ['k2d8-preview', '官方 · K2.8 Preview'],
  ].map(([alias, displayName]) => ({ alias, displayName, sourceKind: 'official', supportEfforts: [] }))];
  const env = makeConversationPageEnv({ models, conversations: [
    { conversationKey: 'recent', title: '旧直连', modelAlias: 'byok-22222222-2222-4222-8222-222222222222/group/deepseek-v4-1-flash', isByok: true,
      migrationTargetAlias: models[0].alias },
    { conversationKey: 'current', title: '当前官方', modelAlias: 'k3d1-agent' },
  ] });
  await env.page.refresh();
  const row = env.ui.list.children[0];
  const target = findNode(row, node => node.dataset?.convTarget === 'recent');
  const effort = findNode(row, node => node.dataset?.convEffortKey === 'recent');
  assert.match(findNode(row, node => node.dataset?.convCurrent === 'recent').textContent, /DeepSeek.*旧版本/);
  assert.deepEqual(target.children.slice(1).map(option => option.textContent), models.slice(1).map(model => model.displayName));
  const currentTarget = findNode(env.ui.list.children[1], node => node.dataset?.convTarget === 'current');
  assert.equal(currentTarget.children.find(option => option.value === 'k3d1-agent').disabled, true);
  target.value = 'k3d1-agent';
  await target.fire('change');
  assert.equal(effort.disabled, true);
  assert.equal(effort.children[0].textContent, '官方默认');
  await findNode(row, node => node.dataset?.convSwitch === 'recent').fire('click');
  await flushConversation();
  assert.deepEqual(env.calls.find(call => call[1]?.method === 'POST')[1].body, {
    conversationKeys: ['recent'], targetModelAlias: 'k3d1-agent', restartKimi: false,
  });
  env.calls.length = 0;
  env.ui.batchModel.value = 'k3d1-agent';
  await env.ui.batchModel.fire('change');
  for (const row of env.ui.list.children) {
    const checkbox = findNode(row, node => node.dataset?.convSelect);
    checkbox.checked = true;
    await checkbox.fire('change');
  }
  await env.ui.batchGo.fire('click');
  await flushConversation();
  assert.deepEqual(env.calls.find(call => call[1]?.method === 'POST')[1].body.conversationKeys, ['recent']);
});

test('the migration entry uses backend counts and ignores them in direct mode', async () => {
  const model = makeConversationModel({ migrationCount: 12 });
  const env = makeConversationPageEnv({ models: [model], conversations: [] });
  await env.page.refresh();
  assert.match(env.ui.migrationText.textContent, /12 条/);
  assert.equal(env.ui.migration.hidden, false);
  assert.equal(env.calls.some(call => call[1]?.method === 'POST'), false);
  env.state.data.integrationMode = 'direct';
  env.page.show();
  await flushConversation();
  assert.equal(env.ui.migration.hidden, true);
  await env.ui.migrateAll.fire('click');
  assert.equal(env.calls.some(call => call[1]?.method === 'POST'), false);
});

test('reverse alias migration uses the original catalog target after confirmation', async () => {
  const original = 'byok-kth-resp/gpt-original';
  const compatible = 'byok-kth-kimi/kimi-k3-kwp-' + 'b'.repeat(64);
  const model = makeConversationModel({ alias: original, previousAlias: compatible, migrationCount: 1 });
  const env = makeConversationPageEnv({ kimiRunning: true, models: [model], conversations: [
    { conversationKey: 'recent', title: '兼容历史会话', modelAlias: compatible, migrationTargetAlias: original },
  ] });
  env.state.data.kimiK3Compatibility = false;
  await env.page.refresh();
  assert.match(env.ui.migrationText.textContent, /当前模型/);
  assert.equal(env.ui.batchMigrate.disabled, false);
  assert.equal(env.calls.some(call => call[1]?.method === 'POST'), false);
  await env.ui.batchMigrate.fire('click');
  assert.equal(env.ui.confirm.hidden, false);
  assert.equal(env.calls.some(call => call[1]?.method === 'POST'), false);
  await env.ui.confirmSubmit.fire('click');
  await flushConversation();
  assert.deepEqual(env.calls.find(call => call[1]?.method === 'POST')[1].body, {
    targetModelAlias: original, thinkingLevel: '', migratePreviousAlias: true, restartKimi: true,
  });
});

/* ---------- 接入模式确认与状态 ---------- */

function modeFixture(mode = 'gateway') {
  return { revision: 'rev-1', integrationMode: mode, accounts: { currentId: 'one' },
    integration: { mode, accountDigest: 'verified-one', state: 'ready', applied: true } };
}

function assertModeSelection(env, mode) {
  assert.equal(env.dom.modeGateway.checked, mode === 'gateway');
  assert.equal(env.dom.modeDirect.checked, mode === 'direct');
}

for (const [from, to] of [['gateway', 'direct'], ['direct', 'gateway']]) {
  test(`mode ${from} to ${to} saves once after confirmation and preserves selection across polls`, async () => {
    let finishSave;
    const env = makeIntegrationModeEnv({ saveMode: () => new Promise(resolve => { finishSave = resolve; }) });
    const original = modeFixture(from);
    env.render(original);
    env.choose(to);
    assertModeSelection(env, to);
    assert.equal(env.dom.integrationModeConfirm.hidden, false);
    assert.equal(env.document.activeElement, env.confirm[0]);
    const copy = env.copy;
    if (to === 'direct') {
      assert.match(copy, /跨服务商切换模型会新开空白对话.*会话.*托盘.*域名规则.*授权/);
    } else {
      assert.match(copy, /后台会自动同步.*不会新开对话/);
    }
    const timer = env.timer;
    env.render({ ...original, integration: { ...original.integration, autoSync: { state: 'idle' } } });
    assertModeSelection(env, to);
    assert.equal(env.timer, timer);
    assert.equal(env.document.activeElement, env.confirm[0]);
    assert.equal(env.posts.length, 0);
    const [submit] = env.confirm;
    void submit.fire('click');
    void submit.fire('click');
    assert.deepEqual(env.posts, [['/api/integration-mode', { method: 'POST', body: { revision: 'rev-1', mode: to } }]]);
    assert.equal(env.dom.integrationModeConfirm.hidden, true);
    assert.equal(env.timers.size, 0);
    env.render(original);
    assertModeSelection(env, to);
    assert.equal(env.dom.modeGateway.disabled, true);
    finishSave({ state: { ...original, revision: 'rev-2', integrationMode: to } });
    await flushConversation();
    assertModeSelection(env, to);
    assert.equal(env.dom.modeGateway.disabled, false);
    assert.deepEqual(env.adopted, [{ external: true }]);
  });
}

test('mode confirmation cancels with button, Escape, timeout, or a newer context', () => {
  const env = makeIntegrationModeEnv();
  const original = modeFixture();
  env.render(original);
  for (const cancel of [
    () => env.confirm[1].fire('click'),
    () => env.escape(),
    () => {
      const timer = env.timers.get(env.timer);
      assert.equal(timer.delay, 10000);
      timer.callback();
    },
  ]) {
    env.choose('direct');
    cancel();
    assert.equal(env.confirm, undefined);
    assertModeSelection(env, 'gateway');
    assert.equal(env.dom.integrationModeConfirm.hidden, true);
    assert.equal(env.document.activeElement, env.dom.modeDirect);
    assert.equal(env.timers.size, 0);
    assert.equal(env.state.integrationModeConfirm, null);
    env.dom.integrationModeSubmit.fire('click');
  }
  for (const changed of [
    { ...original, revision: 'rev-2' },
    { ...original, accounts: { currentId: 'two' } },
    { ...original, integration: { ...original.integration, accountDigest: 'different-native-account' } },
    { ...original, operation: { state: 'running', id: 'started' } },
    { ...original, operation: { state: 'done', id: 'completed-between-polls' } },
  ]) {
    env.render(original);
    env.choose('direct');
    env.render(changed);
    assert.equal(env.confirm, undefined);
    assertModeSelection(env, 'gateway');
    assert.equal(env.dom.integrationModeConfirm.hidden, true);
    assert.equal(env.timers.size, 0);
    env.dom.integrationModeSubmit.fire('click');
  }
  assert.equal(env.posts.length, 0);
});

test('selecting the saved mode, an invalid mode, or selecting during an operation opens no mode confirmation', () => {
  const env = makeIntegrationModeEnv();
  const original = modeFixture();
  env.render(original);
  env.choose('gateway');
  env.choose('other');
  assert.equal(env.timers.size, 0);
  assert.equal(env.dom.integrationModeConfirm.hidden, true);
  env.choose('direct');
  env.state.pendingAction = 'restart-kimi';
  env.renderers.renderActions(original);
  assertModeSelection(env, 'gateway');
  env.choose('direct');
  env.dom.integrationModeSubmit.fire('click');
  assert.equal(env.timers.size, 0);
  assert.equal(env.dom.integrationModeConfirm.hidden, true);
  assert.equal(env.posts.length, 0);
});

test('the static settings markup defaults to the gateway and the overview always shows the mode', () => {
  assert.match(htmlSource, /<input\b[^>]*id="mode-gateway"[^>]*\bchecked\b[^>]*>/);
  assert.doesNotMatch(htmlSource, /<input\b[^>]*id="mode-direct"[^>]*\bchecked\b[^>]*>/);
  assert.match(htmlSource, /id="fact-gateway-mode"/);
  assert.doesNotMatch(source, /\bwindow\.confirm\s*\(/);
  const el = { textContent: '', hidden: true };
  const render = compileFixture('el', [
    'const dom = { factGatewayMode: el };',
    'const setHidden = (element, hidden) => { element.hidden = hidden; };',
    'const setText = (element, text) => { element.textContent = text; };',
    sourceFunction('renderGatewayModeFact'), 'return renderGatewayModeFact;',
  ].join('\n'))(el);
  render(modeFixture());
  assert.equal(el.hidden, false);
  assert.equal(el.textContent, '本机网关模式（推荐）');
  render(modeFixture('direct'));
  assert.equal(el.hidden, false);
  assert.match(el.textContent, /直连模式/);
  for (const [saved, effective, expected] of [
    ['gateway', 'direct', /已保存为本机网关模式.*当前仍为零网关直连模式/],
    ['direct', 'gateway', /已保存为零网关直连模式.*当前仍为本机网关模式/],
  ]) {
    const fixture = modeFixture(saved);
    const data = { ...fixture, integration: { ...fixture.integration, mode: effective, autoSync: { state: 'syncing' } } };
    render(data);
    assert.match(el.textContent, expected);
    assert.match(el.textContent, /后台正在自动同步/);
    const settings = makeIntegrationModeEnv();
    settings.render(data);
    assert.match(settings.dom.integrationModeState.textContent, expected);
    assert.match(settings.dom.integrationModeState.textContent, /后台正在自动同步/);
    render({ ...data, integration: { ...data.integration, applied: false, autoSync: { state: 'scheduled' } } });
    assert.match(el.textContent, /当前生效模式待确认.*等待后台自动同步/);
    assert.doesNotMatch(el.textContent, /当前仍为/);
  }
});

test('only the exact K2.8 Preview row in gateway mode explains the two official menu steps', async () => {
  const conversations = ['k2d8-preview', 'k3-agent', 'kimi-k2.8', 'byok-other/k2d8-preview'].map((modelAlias, index) => ({
    conversationKey: 'k' + index, title: '会话 ' + index, modelAlias,
  }));
  const rowHints = env => env.ui.list.children.map(row => findNode(row, node => node.className === 'hint conv-model-hint')?.textContent);
  const env = makeConversationPageEnv({ conversations });
  await env.page.refresh();
  const [k28, ...other] = rowHints(env);
  assert.match(k28, /先切到 K3 或 K3\.1 Pro 再选第三方模型.*一步直接换好/);
  assert.ok(other.every(hint => hint === undefined));
  assert.match(env.ui.guideText.textContent, /Kimi 聊天窗口的模型菜单里随时切换/);
  for (const state of [{ integrationMode: 'direct' }, { integrationMode: 'gateway', integration: { mode: 'direct' } }]) {
    const switched = makeConversationPageEnv({ conversations });
    Object.assign(switched.state.data, state);
    await switched.page.refresh();
    assert.ok(rowHints(switched).every(hint => hint === undefined));
  }
});

/* ---------- v1.1.14: 连接测活、协议回填与智能默认值 ---------- */

test('a successful connection probe fills the connection protocol, imports candidates and keeps anthropic upstreams explicit', async () => {
  const messages = [];
  const makeEnv = (response) => {
    const editing = {
      originalId: null, discovering: false, protocolMode: 'auto',
      draft: { id: 'conn-1', name: 'Conn', providerPresetId: '', baseURL: 'https://api.example.com/v1', apiKey: 'sk-typed', protocols: [], upstreamProtocol: '' },
    };
    const state = { data: { revision: 'rev-1' }, conns: { editing } };
    const calls = [];
    const code = [
      'const LOOPBACK = new Set(["localhost", "127.0.0.1", "::1"]);',
      sourceFunction('discoverConnectionEditorModels'),
      'const readConnectionEditor = () => {};',
      'const renderConnectionEditor = () => {};',
      'const connectionRowsOf = () => [];',
      'const connectionProtocol = draft => Array.isArray(draft?.protocols) && draft.protocols.length === 1 ? draft.protocols[0] : null;',
      'const showToast = (message) => messages.push(message);',
      'const upstreamReasonText = code => code || "";',
      'const fmtCount = value => String(value);',
      'return discoverConnectionEditorModels;',
    ].join('\n');
    const discover = compileFixture('state', 'API', 'request', 'messages', code)(
      state, { connectionsProbe: '/api/connections/probe' },
      async (path, options) => { calls.push({ path, body: options.body }); return response; },
      messages,
    );
    return { state, editing, calls, discover };
  };

  const detected = makeEnv({ ok: true, connectionProtocol: 'responses', catalog: { models: [{ id: 'm1' }, { id: 'm2' }], modelCount: 2 } });
  const result = await detected.discover();
  assert.equal(detected.calls[0].path, '/api/connections/probe');
  assert.equal(detected.calls[0].body.baseUrl, 'https://api.example.com/v1');
  assert.deepEqual(result, { ok: true, connectionProtocol: 'responses', catalog: { models: [{ id: 'm1' }, { id: 'm2' }], modelCount: 2 } });
  assert.deepEqual(detected.editing.draft.protocols, ['responses'], 'the probe result becomes the single connection protocol');
  assert.equal(detected.editing.protocolMode, 'responses');
  assert.equal(detected.editing.draft.upstreamProtocol, '');
  assert.match(messages.at(-1), /获取到 2 个模型/);

  const anthropic = makeEnv({ ok: true, upstreamProtocol: 'anthropic', catalog: { models: [], modelCount: 0 } });
  await anthropic.discover();
  assert.deepEqual(anthropic.editing.draft.protocols, ['chat'], 'anthropic upstreams speak the chat connection protocol');
  assert.equal(anthropic.editing.draft.upstreamProtocol, 'anthropic');
  assert.equal(anthropic.editing.protocolMode, 'anthropic');
  assert.equal(anthropic.state.connUpstreamProtocols['conn-1'], 'anthropic');
  assert.match(messages.at(-1), /连接测试通过/);

  const chat = makeEnv({ ok: true, connectionProtocol: 'chat', catalog: { models: [{ id: 'm1' }] } });
  await chat.discover();
  assert.deepEqual(chat.editing.draft.protocols, ['chat']);
  assert.equal(chat.editing.draft.upstreamProtocol, '');
});

test('inferModelDefaults matches catalogue hints, preset entries and falls back to 131072 with tools on', () => {
  const makeInfer = (state) => compileFixture('state', `
    const SOURCE_STAMP_PATTERN = /^\\d{4}-\\d{2}-\\d{2}(?:T[\\d:.]+Z?)?$/;
    ${['sourceURLOf', 'sourceStampOf', 'presetMetadataSource', 'providerPresets', 'providerPreset',
      'presetOnboardModels', 'matchCatalogHint', 'inferModelDefaults'].map(sourceFunction).join('\n')}
    return inferModelDefaults;
  `)(state);

  const hinted = makeInfer({ providers: { presets: [], modelCatalogHints: [
    { name: '', patterns: ['deepseek-*'], contextWindow: 65536, tools: true, reasoning: true, reasoningEfforts: ['low', 'high'] },
    { name: 'Exact', patterns: ['exact-model'] },
  ] } });
  const deepseek = hinted('deepseek-chat');
  assert.equal(deepseek.source, 'hint');
  assert.equal(deepseek.contextWindow, 65536);
  assert.equal(deepseek.tools, true);
  assert.equal(deepseek.reasoning, true);
  assert.deepEqual(deepseek.reasoningEfforts, ['low', 'high']);
  assert.equal(hinted('exact-model').name, 'Exact');
  assert.equal(hinted('exact-model-2').source, 'default', 'a bare pattern is an exact match, not a prefix');

  const preset = makeInfer({ providers: { presets: [{ id: 'p', models: [{ id: 'preset-model', name: 'Preset M', contextWindow: 262144, maxOutputTokens: 8192 }] }] } });
  const fromPreset = preset('preset-model', 'p');
  assert.equal(fromPreset.source, 'preset');
  assert.equal(fromPreset.name, 'Preset M');
  assert.equal(fromPreset.contextWindow, 262144);
  assert.equal(fromPreset.maxOutputTokens, 8192);

  const unknown = makeInfer({ providers: { presets: [] } })('never-heard-of-it');
  assert.equal(unknown.source, 'default');
  assert.equal(unknown.contextWindow, 131072);
  assert.equal(unknown.tools, true);
  assert.equal(unknown.reasoning, false);
});

test('applyInferredModelDefaults fills a new model draft but never overwrites touched fields or saved models', () => {
  const makeApply = (state, dom) => compileFixture('state', 'dom', 'document', `
    const EFFORT_PATTERN = /^[a-z][a-z0-9_-]{0,31}$/;
    const SOURCE_STAMP_PATTERN = /^\\d{4}-\\d{2}-\\d{2}(?:T[\\d:.]+Z?)?$/;
    ${sourceFunction('parseEfforts')}
    ${['sourceURLOf', 'sourceStampOf', 'presetMetadataSource', 'providerPresets', 'providerPreset',
      'presetOnboardModels', 'matchCatalogHint', 'inferModelDefaults', 'applyInferredModelDefaults'].map(sourceFunction).join('\n')}
    return applyInferredModelDefaults;
  `)(state, dom, { activeElement: null });
  const state = { providers: { presets: [], modelCatalogHints: [
    { name: 'Hinted', patterns: ['hinted-*'], contextWindow: 40000, tools: true, reasoning: true, reasoningEfforts: ['low'] },
  ] } };
  const dom = { mContext: { value: '' }, mOutput: { value: '' }, mTools: { checked: false }, mReasoning: { checked: false },
    mVision: { checked: false }, mEfforts: { value: '' }, mName: { value: '' } };
  const apply = makeApply(state, dom);

  const draft = { connectionId: '', upstreamModelId: 'hinted-model', context: '', output: '', tools: undefined,
    reasoning: false, vision: false, efforts: [], name: '', touched: new Set() };
  apply({ originalId: null, draft });
  assert.equal(draft.context, '40000');
  assert.equal(draft.tools, true);
  assert.equal(draft.reasoning, true);
  assert.deepEqual(draft.efforts, ['low']);
  assert.equal(draft.name, 'Hinted');
  assert.equal(dom.mContext.value, '40000');
  assert.equal(dom.mTools.checked, true);
  assert.equal(dom.mEfforts.value, 'low');

  const touchedDraft = { connectionId: '', upstreamModelId: 'hinted-model', context: '999', output: '', tools: false,
    reasoning: false, vision: false, efforts: [], name: '我的名字', touched: new Set(['contextWindow', 'tools', 'name']) };
  apply({ originalId: null, draft: touchedDraft });
  assert.equal(touchedDraft.context, '999', 'a user-edited context window is never overwritten');
  assert.equal(touchedDraft.tools, false);
  assert.equal(touchedDraft.name, '我的名字');

  const savedDraft = { connectionId: '', upstreamModelId: 'hinted-model', context: '1234', tools: false, reasoning: false,
    vision: false, efforts: [], name: 'Saved', touched: new Set() };
  apply({ originalId: 'conn/saved', draft: savedDraft });
  assert.equal(savedDraft.context, '1234', 'editing an existing model keeps its saved parameters');
  assert.equal(savedDraft.tools, false);
  assert.equal(savedDraft.name, 'Saved');
});

test('a connection or model in use reports the Chinese occupancy names from error.models', () => {
  const format = compileFixture('state', `
    ${sourceFunction('displayModelId')}
    ${sourceFunction('modelLabel')}
    ${sourceFunction('catalogModelLabel')}
    ${sourceFunction('formatApiErrorWithModels')}
    return formatApiErrorWithModels;
  `)({ data: { models: [
    { id: 'conn-a/m1', name: '模型一' },
    { id: 'conn-a/m2', upstreamModelId: 'upstream-two' },
  ] } });

  const occupied = format({ message: '该连接仍被模型使用，无法删除。', models: ['conn-a/m1', 'conn-a/m2'] });
  assert.equal(occupied, '该连接仍被模型使用，无法删除。（关联模型：模型一、upstream-two）');
  /* 后端已经把清单写进消息时不再重复一遍。 */
  const inline = format({ message: '仍被使用：模型一' , models: ['conn-a/m1'] });
  assert.equal(inline, '仍被使用：模型一');
  /* 未知 ID 原样显示，且没有占用清单时保持原消息。 */
  assert.equal(format({ message: '失败' }), '失败');
  assert.match(format({ message: '失败', models: ['gone/model'] }), /gone\/model/);
});

test('a row-level connection check records the detected protocol and imported candidate count', async () => {
  const toasts = [];
  const state = {
    data: { revision: 'rev-1' },
    connChecks: {},
    connUpstreamProtocols: {},
  };
  const calls = [];
  const code = [
    ...['runConnectionCheck'].map(sourceFunction),
    'const renderConnections = () => {};',
    'const showToast = (message, tone) => toasts.push([message, tone]);',
    'const upstreamReasonText = code => code || "";',
    'return runConnectionCheck;',
  ].join('\n');
  const run = compileFixture('state', 'API', 'request', 'toasts', code)(
    state, { connectionsProbe: '/api/connections/probe' },
    async (path, options) => {
      calls.push({ path, body: options.body });
      return { ok: true, connectionProtocol: 'responses', upstreamProtocol: 'anthropic',
        latencyMs: 321, catalog: { models: [{ id: 'm1' }, { id: 'm2' }, { id: 'm3' }] } };
    },
    toasts,
  );

  const recorded = await run('conn-1');
  assert.deepEqual(calls, [{ path: '/api/connections/probe', body: { connectionId: 'conn-1', timeoutMs: 15000 } }]);
  assert.equal(recorded.ok, true);
  assert.equal(recorded.detectedProtocol, 'responses');
  assert.equal(recorded.modelCount, 3, 'the probe catalogue count is imported into the row check');
  assert.equal(recorded.ms, 321);
  assert.equal(state.connUpstreamProtocols['conn-1'], 'anthropic');
  assert.equal(toasts.at(-1)[1], 'ok');
});

test('inline connection delete shows model-count confirmation and calls POST /api/connections/delete with cascade', async () => {
  const requests = [];
  const toasts = [];
  const makeEl = (tag) => {
    const el = {
      tagName: String(tag || 'div').toUpperCase(),
      className: '',
      textContent: '',
      dataset: {},
      attributes: {},
      children: [],
      hidden: false,
      disabled: false,
      setAttribute(k, v) { this.attributes[k] = String(v); },
      append(...nodes) { this.children.push(...nodes); },
      replaceChildren(...nodes) { this.children = [...nodes]; },
    };
    return el;
  };
  const textOf = (node) => !node ? '' : [node.textContent || '', ...(node.children || []).map(textOf)].join(' ');
  const state = {
    key: 'session',
    stateReadEpoch: 1,
    connsSaving: false,
    connDeleteId: null,
    connDeletingId: null,
    connChecks: {},
    connPicker: { connectionId: 'conn-a', loading: false, saving: false, query: '', models: [], selectedIds: [], error: '', sourceNote: '', seq: 1 },
    conns: {
      draft: [
        { id: 'conn-a', name: 'DeepSeek 官方', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true, legacy: false, modelCount: 2 },
        { id: 'conn-b', name: '空服务商', baseURL: 'https://api.empty.example/v1', protocols: ['chat'], apiKeySet: true, legacy: false, modelCount: 0 },
      ],
      editing: { originalId: 'conn-a' },
      errors: [],
      dirty: false,
    },
    data: {
      revision: 'rev-10',
      configuration: { state: 'ready' },
      connections: {
        saved: [
          { id: 'conn-a', name: 'DeepSeek 官方', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true },
          { id: 'conn-b', name: '空服务商', baseURL: 'https://api.empty.example/v1', protocols: ['chat'], apiKeySet: true },
        ],
      },
      models: [
        { id: 'conn-a/chat/m1', connectionId: 'conn-a', upstreamModelId: 'm1' },
        { id: 'conn-a/chat/m2', connectionId: 'conn-a', upstreamModelId: 'm2' },
      ],
    },
  };
  const code = [
    'const API = { connectionsDelete: "/api/connections/delete" };',
    'const UPSTREAM_REASON = {}; const DIAG_REASON = {};',
    'const CREDENTIAL_VAULT_BLOCKED = [];',
    'const fmtCount = n => String(n); const fmtMs = n => n + "ms";',
    'const setConnErrors = errs => { state.conns.errors = errs; };',
    'const renderConnections = () => {}; const renderAll = () => {};',
    'const loadState = async () => true;',
    'const handleSaveFailure = async () => {};',
    'const showToast = (msg, tone) => toasts.push([msg, tone]);',
    'const adoptState = next => { state.data = next; };',
    'const connectionRowsOf = d => d?.connections?.saved || [];',
    sourceFunction('protocolList'),
    sourceFunction('connectionProtocol'),
    sourceFunction('connectionProtocolText'),
    sourceFunction('connectionDraftRow'),
    sourceFunction('connectionDraftFrom'),
    sourceFunction('connectionsSignature'),
    sourceFunction('savedConnectionsSignature'),
    sourceFunction('protocolLabel'),
    sourceFunction('upstreamReasonText'),
    sourceFunction('connectionKeyText'),
    sourceFunction('formatApiErrorWithModels'),
    sourceFunction('resetConnPickerState'),
    sourceFunction('closeConnectionModelPicker'),
    sourceFunction('buildConnectionRowBody'),
    sourceFunction('requestConnectionDelete'),
    sourceFunction('cancelConnectionDelete'),
    sourceFunction('confirmConnectionDelete'),
    'return { syncConnectionRow, requestConnectionDelete, cancelConnectionDelete, confirmConnectionDelete };',
  ].join('\n');
  const api = compileFixture('document', 'state', 'request', 'toasts', code)(
    { createElement: makeEl },
    state,
    async (path, options) => {
      requests.push({ path, method: options.method, body: options.body });
      return {
        ok: true,
        removed: { models: ['conn-a/chat/m1', 'conn-a/chat/m2'] },
        state: {
          revision: 'rev-11',
          configuration: { state: 'ready' },
          connections: { saved: [state.data.connections.saved[1]] },
          models: [],
        },
      };
    },
    toasts,
  );

  api.requestConnectionDelete('conn-b');
  const zeroRow = api.syncConnectionRow(null, state.conns.draft[1], 0);
  assert.match(textOf(zeroRow), /确认移除服务商「空服务商」？/);
  assert.match(textOf(zeroRow), /确认移除/);
  api.cancelConnectionDelete();
  assert.equal(state.connDeleteId, null);
  assert.equal(requests.length, 0);

  api.requestConnectionDelete('conn-a');
  assert.equal(state.connPicker.connectionId, null, 'requesting delete closes the same provider model picker');
  const cascadeRow = api.syncConnectionRow(null, state.conns.draft[0], 2);
  assert.match(textOf(cascadeRow), /将一并移除「DeepSeek 官方」及名下 2 个模型，并自动清理相关的备用设置与子代理引用。确认移除？/);
  assert.match(textOf(cascadeRow), /一并移除/);

  const ok = await api.confirmConnectionDelete('conn-a');
  assert.equal(ok, true);
  assert.deepEqual(requests, [{
    path: '/api/connections/delete',
    method: 'POST',
    body: { revision: 'rev-10', connectionId: 'conn-a', cascade: true },
  }]);
  assert.equal(state.data.revision, 'rev-11');
  assert.equal(state.conns.editing, null);
  assert.equal(state.connDeleteId, null);
  assert.equal(toasts.at(-1)[1], 'ok');
  assert.match(toasts.at(-1)[0], /2 个模型/);
});

test('inline provider model picker preserves existing models, applies defaults, sends pruneSubagents, and recovers on failure', async () => {
  const requests = [];
  const toasts = [];
  let failSave = true;
  const savedModelKept = {
    id: 'conn-a/chat/deepseek-chat',
    connectionId: 'conn-a',
    upstreamModelId: 'deepseek-chat',
    name: '自定义 DeepSeek 名称',
    protocol: 'chat',
    contextWindow: 65536,
    tools: true,
    pricing: { inputPerMillion: 1, outputPerMillion: 2 },
    failover: [{ connectionId: 'conn-b', upstreamModelId: 'backup-1' }],
  };
  const savedModelRemoved = {
    id: 'conn-a/chat/old-model',
    connectionId: 'conn-a',
    upstreamModelId: 'old-model',
    protocol: 'chat',
    contextWindow: 65536,
    tools: true,
  };
  const otherConnModel = {
    id: 'conn-b/responses/gpt-5',
    connectionId: 'conn-b',
    upstreamModelId: 'gpt-5',
    protocol: 'responses',
    contextWindow: 200000,
    tools: true,
  };
  const state = {
    key: 'session',
    stateReadEpoch: 1,
    providers: { presets: [] },
    connDeleteId: null,
    connUpstreamProtocols: {},
    connPicker: { connectionId: null, loading: false, saving: false, query: '', models: [], selectedIds: [], error: '', sourceNote: '', seq: 0 },
    conns: {
      draft: [
        { id: 'conn-a', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true, legacy: false },
        { id: 'conn-b', name: 'OpenAI', baseURL: 'https://api.openai.com/v1', protocols: ['responses'], apiKeySet: true, legacy: false },
      ],
    },
    data: {
      revision: 'rev-20',
      configuration: { state: 'ready' },
      connections: {
        saved: [
          { id: 'conn-a', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true },
          { id: 'conn-b', name: 'OpenAI', baseURL: 'https://api.openai.com/v1', protocols: ['responses'], apiKeySet: true },
        ],
      },
      models: [savedModelKept, savedModelRemoved, otherConnModel],
    },
  };
  const code = [
    'const API = { connectionsProbe: "/api/connections/probe", discovery: "/api/discovery", workspace: "/api/workspace" };',
    'const UPSTREAM_REASON = {}; const DIAG_REASON = {}; const DISCOVERY_REASON = {};',
    'const dom = { connsList: null };',
    'const fmtCount = n => String(n); const fmtK = n => n + "";',
    'const renderConnections = () => {}; const renderAll = () => {};',
    'const loadState = async () => true;',
    'const showToast = (msg, tone) => toasts.push([msg, tone]);',
    'const adoptState = next => { state.data = next; };',
    'const connectionRowsOf = d => d?.connections?.saved || [];',
    'const routeIdFor = (cid, uid, proto) => cid + "/" + proto + "/" + uid;',
    sourceFunction('matchCatalogHint'),
    sourceFunction('providerPreset'),
    sourceFunction('isAnthropicPreset'),
    sourceFunction('presetMetadataSource'),
    sourceFunction('presetOnboardModels'),
    sourceFunction('inferModelDefaults'),
    sourceFunction('protocolList'),
    sourceFunction('connectionProtocol'),
    sourceFunction('connectionDraftRow'),
    sourceFunction('connectionDraftFrom'),
    sourceFunction('connectionsSignature'),
    sourceFunction('savedConnectionsSignature'),
    sourceFunction('connectionPayload'),
    sourceFunction('draftConnection'),
    sourceFunction('connectionDefaultUpstreamProtocol'),
    sourceFunction('positiveInteger'),
    sourceFunction('sourceURLOf'),
    sourceFunction('onboardRowFrom'),
    sourceFunction('savedOnboardRow'),
    sourceFunction('savedOnboardModelRow'),
    sourceFunction('upstreamReasonText'),
    sourceFunction('discoveryReasonText'),
    sourceFunction('formatApiErrorWithModels'),
    sourceFunction('resetConnPickerState'),
    sourceFunction('closeConnectionModelPicker'),
    sourceFunction('syncConnectionPickerDom'),
    sourceFunction('findConnectionRow'),
    sourceFunction('fetchConnectionPickerModels'),
    sourceFunction('openConnectionModelPicker'),
    sourceFunction('setConnectionPickerQuery'),
    sourceFunction('toggleConnectionPickerItem'),
    sourceFunction('toggleConnectionPickerSelectAll'),
    sourceFunction('saveConnectionModelPicker'),
    'return { openConnectionModelPicker, setConnectionPickerQuery, toggleConnectionPickerItem, toggleConnectionPickerSelectAll, saveConnectionModelPicker, filteredConnectionPickerModels: () => filterCatalogRows(state.connPicker.models, state.connPicker.query) };',
  ].join('\n');
  const api = compileFixture('state', 'request', 'toasts', code)(
    state,
    async (path, options) => {
      requests.push({ path, body: options.body });
      if (path === '/api/connections/probe') {
        return { ok: true, connectionProtocol: 'chat', catalog: { models: [{ id: 'deepseek-chat' }, { id: 'custom-new-llm' }] } };
      }
      if (path === '/api/workspace') {
        if (failSave) {
          const err = new Error('后端暂时拒绝保存');
          err.status = 409;
          throw err;
        }
        return {
          state: { ...state.data, revision: 'rev-21', models: options.body.models },
        };
      }
      return {};
    },
    toasts,
  );

  api.openConnectionModelPicker('conn-a');
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.equal(requests[0].path, '/api/connections/probe');
  assert.deepEqual(requests[0].body, { connectionId: 'conn-a' });
  assert.deepEqual(state.connPicker.selectedIds.slice().sort(), ['deepseek-chat', 'old-model'], 'preselects saved models for conn-a');
  assert.ok(state.connPicker.models.some((m) => m.upstreamModelId === 'old-model' && m.savedOnly === true), 'keeps saved-only models visible');

  api.setConnectionPickerQuery('custom-new');
  assert.deepEqual(api.filteredConnectionPickerModels().map((m) => m.upstreamModelId), ['custom-new-llm']);
  api.toggleConnectionPickerSelectAll();
  assert.ok(state.connPicker.selectedIds.includes('custom-new-llm'));
  api.toggleConnectionPickerItem('old-model', false);
  assert.equal(state.connPicker.selectedIds.includes('old-model'), false);

  const firstAttempt = await api.saveConnectionModelPicker();
  assert.equal(firstAttempt, false);
  assert.equal(state.connPicker.connectionId, 'conn-a', 'picker stays open on save failure');
  assert.match(state.connPicker.error, /后端暂时拒绝保存/);

  failSave = false;
  const secondAttempt = await api.saveConnectionModelPicker();
  assert.equal(secondAttempt, true);
  assert.equal(state.connPicker.connectionId, null, 'picker closes on save success');
  const wsReq = requests.filter((r) => r.path === '/api/workspace').at(-1);
  assert.equal(wsReq.body.pruneSubagents, true);
  assert.equal(wsReq.body.revision, 'rev-20');
  const kept = wsReq.body.models.find((m) => m.id === 'conn-a/chat/deepseek-chat');
  assert.deepEqual(kept, savedModelKept, 'existing model keeps custom name, pricing and failover untouched');
  assert.equal(wsReq.body.models.some((m) => m.id === 'conn-a/chat/old-model'), false, 'unchecked model is removed');
  assert.ok(wsReq.body.models.some((m) => m.id === 'conn-b/responses/gpt-5'), 'other provider models stay untouched');
  const added = wsReq.body.models.find((m) => m.upstreamModelId === 'custom-new-llm');
  assert.equal(added.contextWindow, 131072, 'unknown model defaults to 128K context');
  assert.equal(added.tools, true, 'unknown model defaults to tools=true');
});

test('restart-panel hides when applied normally and surfaces when credentials or apply fail', () => {
  const copy = source.slice(source.indexOf('const APPLY_COPY ='), source.indexOf('\nconst APPLY_REFUSAL ='));
  const state = { pendingAction: null, applyUnsupported: false };
  const dom = {
    restartPanel: { hidden: false },
    applyButton: {}, restartHead: {}, applyVerdict: {}, applyVerdictDot: {}, applyVerdictWord: {}, applyVerdictNote: {},
  };
  const render = compileFixture('state', 'dom', `
    ${copy}
    const connectionsChanged = d => Boolean(d?.connections?.restartRequired);
    const isInFlight = op => op?.state === 'running';
    const setText = (el, text) => { el.textContent = text; };
    const setHidden = (el, h) => { el.hidden = Boolean(h); };
    const setDot = () => {};
    ${sourceFunction('isManagedBackend')}
    ${sourceFunction('applyState')}
    ${sourceFunction('renderApply')}
    return renderApply;
  `)(state, dom);

  render({ configuration: { state: 'ready' }, service: { mode: 'service', state: 'running' },
    connections: { restartRequired: false, saved: [{ id: 'ds', apiKeySet: true }], apply: { state: 'applied' } } });
  assert.equal(dom.restartPanel.hidden, true, 'normal applied state hides restart-panel');

  render({ configuration: { state: 'ready' }, connections: { restartRequired: false, apply: { state: 'failed', reason: 'credentials_unavailable' } } });
  assert.equal(dom.restartPanel.hidden, false, 'credential auth prompt reveals restart-panel');

  render({ configuration: { state: 'ready' }, connections: { restartRequired: true, apply: { state: 'failed' } } });
  assert.equal(dom.restartPanel.hidden, false, 'apply failure reveals restart-panel');
});

test('conversations batch bar auto-reveals on row selection and auto-hides on clear', async () => {
  const env = makeConversationPageEnv({ kimiRunning: false });
  await env.page.refresh();
  assert.equal(env.ui.batch.hidden, true, 'batch bar starts hidden when no conversation is selected');
  const firstCheckbox = findNode(env.ui.list.children[0], (node) => node.dataset?.convSelect);
  firstCheckbox.checked = true;
  await firstCheckbox.fire('change');
  assert.equal(env.ui.batch.hidden, false, 'selecting a conversation reveals the sticky batch bar');
  assert.match(env.ui.batchNote.textContent, /已选择 1 个会话/);

  await env.ui.batchClear.fire('click');
  assert.deepEqual(env.state.conversations.selected, []);
  assert.equal(firstCheckbox.checked, false);
  assert.equal(env.ui.batch.hidden, true, 'clearing selection hides the sticky batch bar again');
});

test('setSubtab synchronizes aria-selected, tabindex and pane visibility', () => {
  const tabs = [
    { dataset: { subtabGroup: 'maintenance', subtab: 'connection' }, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } },
    { dataset: { subtabGroup: 'maintenance', subtab: 'updates' }, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } },
  ];
  const panes = [
    { dataset: { subtabGroup: 'maintenance', subtabPane: 'connection' }, hidden: false },
    { dataset: { subtabGroup: 'maintenance', subtabPane: 'updates' }, hidden: true },
  ];
  const state = { subtabs: {} };
  const document = {
    querySelectorAll(selector) {
      if (selector.includes('[data-subtab]')) return tabs;
      if (selector.includes('[data-subtab-pane]')) return panes;
      return [];
    },
  };
  const setSubtab = compileFixture('state', 'document', `
    const SUBTAB_STORE = 'subtabs';
    const sessionStorage = { setItem() {} };
    const $ = () => null;
    ${sourceFunction('setSubtab')}
    return setSubtab;
  `)(state, document);

  setSubtab('maintenance', 'updates');
  assert.equal(tabs[0].attrs['aria-selected'], 'false');
  assert.equal(tabs[0].attrs.tabindex, '-1');
  assert.equal(tabs[1].attrs['aria-selected'], 'true');
  assert.equal(tabs[1].attrs.tabindex, '0');
  assert.equal(panes[0].hidden, true);
  assert.equal(panes[1].hidden, false);
});

test('onboard wizard collapses by default when providers exist and resets to blank when opened via add button', () => {
  const state = {
    editor: null,
    data: {
      revision: 'rev-1',
      configuration: { state: 'ready' },
      connections: { saved: [{ id: 'ds', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true }] },
      models: [],
    },
    onboard: { touched: false, discovery: { models: [{ id: 'old' }] }, discoveryFor: 'old', query: 'abc', saveErrors: ['err'], probeResult: { ok: true }, protocol: 'chat', protocolMode: 'chat', upstreamProtocol: 'anthropic', protocolTouched: true },
  };
  const dom = {
    onboardDisclosure: { open: false, dataset: {} },
    onboardPreset: { value: 'deepseek', dataset: { presetId: 'deepseek' }, focus() {} },
    onboardKey: { value: 'sk-old' },
    onboardBase: { value: 'https://api.deepseek.com/v1' },
    onboardName: { value: 'DeepSeek' },
    onboardId: { value: 'ds' },
    onboardModelQuery: { value: 'abc' },
    onboardAdvancedFields: { open: true },
    onboardKeyHint: { textContent: '' },
    onboardDiscoverState: { textContent: '' },
    onboardErrors: { hidden: false },
    onboardSaveErrors: { hidden: false },
  };
  const subtabs = [];
  const open = compileFixture('state', 'dom', 'subtabs', `
    const setView = () => {};
    const setSubtab = (g, t) => subtabs.push([g, t]);
    const closeEditor = () => {};
    const editorDirty = () => false;
    const showToast = () => {};
    const setText = (el, v) => { if (el) el.textContent = v; };
    const setHidden = (el, h) => { if (el) el.hidden = Boolean(h); };
    const renderErrorList = () => {};
    const scrollMainToElement = () => {};
    const renderOnboard = () => {};
    ${sourceFunction('openOnboardWizard')}
    return openOnboardWizard;
  `)(state, dom, subtabs);

  open();
  assert.deepEqual(subtabs, [['models', 'providers']]);
  assert.equal(dom.onboardDisclosure.open, true);
  assert.equal(state.onboard.touched, true);
  assert.equal(state.onboard.discovery, null);
  assert.equal(state.onboard.protocolMode, 'auto');
  assert.equal(state.onboard.upstreamProtocol, '');
  assert.equal(dom.onboardPreset.value, '');
  assert.equal(dom.onboardKey.value, '');
  assert.equal(dom.onboardBase.value, '');
  assert.equal(dom.onboardName.value, '');
  assert.equal(dom.onboardId.value, '');
  assert.equal(dom.onboardModelQuery.value, '');
});

test('inline provider model picker falls back to POST /api/discovery with nested discovery payload and surfaces discovery failure reason', async () => {
  const requests = [];
  let discoveryResponse = { discovery: { state: 'ok', models: [{ id: 'fallback-model' }] } };
  const state = {
    key: 'session',
    stateReadEpoch: 1,
    providers: { presets: [] },
    connDeleteId: null,
    connUpstreamProtocols: {},
    connPicker: { connectionId: null, loading: false, saving: false, query: '', models: [], selectedIds: [], baseSavedIds: [], error: '', sourceNote: '', seq: 0 },
    conns: { draft: [{ id: 'conn-a', name: 'A', baseURL: 'https://a.example/v1', protocols: ['chat'], apiKeySet: true, legacy: false }] },
    data: {
      revision: 'rev-30',
      connections: { saved: [{ id: 'conn-a', name: 'A', baseURL: 'https://a.example/v1', protocols: ['chat'], apiKeySet: true }] },
      models: [],
    },
  };
  const open = compileFixture('state', 'request', `
    const API = { connectionsProbe: '/api/connections/probe', discovery: '/api/discovery' };
    const UPSTREAM_REASON = {}; const DIAG_REASON = {};
    const DISCOVERY_REASON = { upstream_timeout: '上游目录响应超时，请稍后重试。' };
    const fmtCount = n => String(n);
    const renderConnections = () => {};
    const dom = {};
    const connectionRowsOf = d => d?.connections?.saved || [];
    ${sourceFunction('matchCatalogHint')}
    ${sourceFunction('providerPreset')}
    ${sourceFunction('isAnthropicPreset')}
    ${sourceFunction('presetMetadataSource')}
    ${sourceFunction('presetOnboardModels')}
    ${sourceFunction('inferModelDefaults')}
    ${sourceFunction('protocolList')}
    ${sourceFunction('connectionProtocol')}
    ${sourceFunction('draftConnection')}
    ${sourceFunction('connectionDefaultUpstreamProtocol')}
    ${sourceFunction('positiveInteger')}
    ${sourceFunction('sourceURLOf')}
    ${sourceFunction('onboardRowFrom')}
    ${sourceFunction('savedOnboardModelRow')}
    ${sourceFunction('upstreamReasonText')}
    ${sourceFunction('discoveryReasonText')}
    ${sourceFunction('findConnectionRow')}
    ${sourceFunction('fetchConnectionPickerModels')}
    ${sourceFunction('openConnectionModelPicker')}
    return openConnectionModelPicker;
  `)(state, async (path, options) => {
    requests.push({ path, body: options.body });
    if (path === '/api/connections/probe') return { ok: true, catalog: { models: [] } };
    if (path === '/api/discovery') return discoveryResponse;
    return {};
  });

  open('conn-a');
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(requests.map((r) => r.path), ['/api/connections/probe', '/api/discovery']);
  assert.deepEqual(requests[1].body, { revision: 'rev-30', connectionId: 'conn-a' });
  assert.deepEqual(state.connPicker.models.map((m) => m.upstreamModelId), ['fallback-model']);
  assert.equal(state.connPicker.error, '');
  assert.equal(state.connPicker.loading, false);

  discoveryResponse = { discovery: { state: 'failed', reason: 'upstream_timeout', models: [] } };
  open('conn-a');
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(state.connPicker.models, []);
  assert.equal(state.connPicker.error, '获取服务商模型列表超时，请稍后再试。');
  assert.equal(state.connPicker.loading, false);

  state.providers = {
    presets: [{
      id: 'kimi-code-cn',
      protocols: ['chat', 'responses'],
      models: [{ id: 'k3.1-pro', name: 'K3.1 Pro', protocols: ['chat', 'responses'], contextWindow: 1048576, maxOutputTokens: 1048576, tools: true, reasoning: true }],
    }],
  };
  state.conns.draft[0].providerPresetId = 'kimi-code-cn';
  state.data.connections.saved[0].providerPresetId = 'kimi-code-cn';
  open('conn-a');
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(state.connPicker.models.map((m) => m.upstreamModelId), ['k3.1-pro']);
  assert.equal(state.connPicker.error, '');
  assert.match(state.connPicker.sourceNote, /内置推荐模型/);
  assert.match(state.connPicker.sourceNote, /获取服务商模型列表超时/);

  discoveryResponse = { discovery: { state: 'failed', reason: 'discovery_http_error', httpStatus: 401, models: [] } };
  open('conn-a');
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(state.connPicker.models, [], 'discovery 401 must block preset fallback');
  assert.match(state.connPicker.error, /API Key|权限/);
});

test('inline provider model picker preserves concurrently added models and keeps baseline across reload', async () => {
  const requests = [];
  const savedA = { id: 'conn-a/chat/m-keep', connectionId: 'conn-a', upstreamModelId: 'm-keep', protocol: 'chat', contextWindow: 65536, tools: true };
  const savedB = { id: 'conn-a/chat/m-drop', connectionId: 'conn-a', upstreamModelId: 'm-drop', protocol: 'chat', contextWindow: 65536, tools: true };
  const addedAfterOpen = { id: 'conn-a/chat/m-concurrent', connectionId: 'conn-a', upstreamModelId: 'm-concurrent', protocol: 'chat', contextWindow: 131072, tools: true };
  const addedBeforeReload = { id: 'conn-a/chat/m-reloaded', connectionId: 'conn-a', upstreamModelId: 'm-reloaded', protocol: 'chat', contextWindow: 131072, tools: true };
  const state = {
    key: 'session',
    stateReadEpoch: 1,
    providers: { presets: [] },
    connDeleteId: null,
    connUpstreamProtocols: {},
    connPicker: { connectionId: null, loading: false, saving: false, query: '', models: [], selectedIds: [], baseSavedIds: [], error: '', sourceNote: '', seq: 0 },
    conns: { draft: [{ id: 'conn-a', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true, legacy: false }] },
    data: {
      revision: 'rev-40',
      configuration: { state: 'ready' },
      connections: { saved: [{ id: 'conn-a', name: 'DeepSeek', baseURL: 'https://api.deepseek.com/v1', protocols: ['chat'], apiKeySet: true }] },
      models: [savedA, savedB],
    },
  };
  const api = compileFixture('state', 'request', `
    const API = { connectionsProbe: '/api/connections/probe', discovery: '/api/discovery', workspace: '/api/workspace' };
    const UPSTREAM_REASON = {}; const DIAG_REASON = {}; const DISCOVERY_REASON = {};
    const dom = { connsList: null };
    const fmtCount = n => String(n); const fmtK = n => String(n);
    const renderConnections = () => {}; const renderAll = () => {};
    const loadState = async () => true;
    const showToast = () => {};
    const adoptState = next => { state.data = next; };
    const connectionRowsOf = d => d?.connections?.saved || [];
    const routeIdFor = (cid, uid, proto) => cid + '/' + proto + '/' + uid;
    ${sourceFunction('matchCatalogHint')}
    ${sourceFunction('providerPreset')}
    ${sourceFunction('isAnthropicPreset')}
    ${sourceFunction('presetMetadataSource')}
    ${sourceFunction('presetOnboardModels')}
    ${sourceFunction('inferModelDefaults')}
    ${sourceFunction('protocolList')}
    ${sourceFunction('connectionProtocol')}
    ${sourceFunction('connectionDraftRow')}
    ${sourceFunction('connectionDraftFrom')}
    ${sourceFunction('connectionsSignature')}
    ${sourceFunction('savedConnectionsSignature')}
    ${sourceFunction('connectionPayload')}
    ${sourceFunction('draftConnection')}
    ${sourceFunction('connectionDefaultUpstreamProtocol')}
    ${sourceFunction('positiveInteger')}
    ${sourceFunction('sourceURLOf')}
    ${sourceFunction('onboardRowFrom')}
    ${sourceFunction('savedOnboardRow')}
    ${sourceFunction('savedOnboardModelRow')}
    ${sourceFunction('upstreamReasonText')}
    ${sourceFunction('discoveryReasonText')}
    ${sourceFunction('formatApiErrorWithModels')}
    ${sourceFunction('resetConnPickerState')}
    ${sourceFunction('closeConnectionModelPicker')}
    ${sourceFunction('syncConnectionPickerDom')}
    ${sourceFunction('findConnectionRow')}
    ${sourceFunction('fetchConnectionPickerModels')}
    ${sourceFunction('openConnectionModelPicker')}
    ${sourceFunction('reloadConnectionModelPicker')}
    ${sourceFunction('toggleConnectionPickerItem')}
    ${sourceFunction('saveConnectionModelPicker')}
    return { openConnectionModelPicker, reloadConnectionModelPicker, toggleConnectionPickerItem, saveConnectionModelPicker };
  `)(state, async (path, options) => {
    requests.push({ path, body: options.body });
    if (path === '/api/connections/probe') return { ok: true, connectionProtocol: 'chat', catalog: { models: [{ id: 'm-keep' }, { id: 'm-drop' }] } };
    if (path === '/api/workspace') return { state: { ...state.data, revision: 'rev-41', models: options.body.models } };
    return {};
  });

  api.openConnectionModelPicker('conn-a');
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(state.connPicker.baseSavedIds.slice().sort(), ['m-drop', 'm-keep']);

  api.toggleConnectionPickerItem('m-drop', false);

  state.data = { ...state.data, models: [...state.data.models, addedBeforeReload] };
  api.reloadConnectionModelPicker('conn-a');
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.equal(state.connPicker.selectedIds.includes('m-drop'), false, 'reload preserves user uncheck of baseline model');
  assert.equal(state.connPicker.selectedIds.includes('m-reloaded'), true, 'reload auto-selects newly saved model');
  assert.equal(state.connPicker.baseSavedIds.includes('m-reloaded'), true, 'reload adds newly saved model to baseline');

  state.data = { ...state.data, models: [...state.data.models, addedAfterOpen] };
  const ok = await api.saveConnectionModelPicker();
  assert.equal(ok, true);
  const ws = requests.filter((r) => r.path === '/api/workspace').at(-1);
  const savedIds = ws.body.models.map((m) => m.upstreamModelId).sort();
  assert.deepEqual(savedIds, ['m-concurrent', 'm-keep', 'm-reloaded'], 'concurrently added model outside baseSavedIds is preserved while unchecked baseline model is removed');
});

test('inline provider model picker updates checkboxes in place without replacing list DOM on toggle or select-all', () => {
  let replaceCount = 0;
  const boxes = [
    { dataset: { connPickerItem: 'm-1' }, checked: true, disabled: false },
    { dataset: { connPickerItem: 'm-2' }, checked: false, disabled: false },
  ];
  const listEl = {
    dataset: { listSignature: 'initial' },
    querySelectorAll(sel) {
      return sel === '[data-conn-picker-item]' ? boxes : [];
    },
    replaceChildren() {
      replaceCount += 1;
    },
  };
  const countEl = { textContent: '' };
  const emptyEl = { hidden: false };
  const selectAllBtn = { disabled: false, textContent: '', attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } };
  const saveBtn = { disabled: false, textContent: '' };
  const host = {
    querySelector(sel) {
      if (sel === '[data-conn-picker-list]') return listEl;
      if (sel === '[data-conn-picker-empty]') return emptyEl;
      if (sel === '[data-conn-picker-count]') return countEl;
      if (sel === '[data-conn-picker-select-all]') return selectAllBtn;
      if (sel === '[data-conn-picker-save]') return saveBtn;
      return null;
    },
  };
  const dom = {
    connsList: {
      querySelector(sel) {
        return sel === '[data-conn-picker="conn-a"]' ? host : null;
      },
    },
  };
  const state = {
    data: { models: [{ id: 'conn-a/chat/m-1', connectionId: 'conn-a', upstreamModelId: 'm-1' }] },
    connPicker: {
      connectionId: 'conn-a',
      loading: false,
      saving: false,
      query: '',
      models: [{ upstreamModelId: 'm-1' }, { upstreamModelId: 'm-2' }],
      selectedIds: ['m-1'],
      baseSavedIds: ['m-1'],
    },
  };
  const api = compileFixture('state', 'dom', `
    const fmtCount = n => String(n);
    const fmtK = n => String(n);
    ${sourceFunction('syncConnectionPickerDom')}
    ${sourceFunction('toggleConnectionPickerItem')}
    ${sourceFunction('toggleConnectionPickerSelectAll')}
    return { toggleConnectionPickerItem, toggleConnectionPickerSelectAll };
  `)(state, dom);

  api.toggleConnectionPickerItem('m-2', true);
  assert.equal(replaceCount, 0, 'single item toggle never rebuilds list children');
  assert.equal(boxes[0].checked, true);
  assert.equal(boxes[1].checked, true);
  assert.equal(countEl.textContent, '已选 2 / 共 2');
  assert.equal(selectAllBtn.textContent, '取消全选当前结果');
  assert.equal(selectAllBtn.attrs['aria-pressed'], 'true');
  assert.equal(saveBtn.disabled, false);

  api.toggleConnectionPickerSelectAll();
  assert.equal(replaceCount, 0, 'select-all toggle never rebuilds list children');
  assert.equal(boxes[0].checked, false);
  assert.equal(boxes[1].checked, false);
  assert.equal(countEl.textContent, '已选 0 / 共 2');
  assert.equal(selectAllBtn.textContent, '全选当前结果');
  assert.equal(selectAllBtn.attrs['aria-pressed'], 'false');
});

test('conversations batch clear blocks stale in-flight preserveSelection restore and dismisses pending batch confirm', async () => {
  const env = makeConversationPageEnv({ kimiRunning: true });
  await env.page.refresh();
  const firstCheckbox = findNode(env.ui.list.children[0], (node) => node.dataset?.convSelect);
  firstCheckbox.checked = true;
  await firstCheckbox.fire('change');
  assert.deepEqual(env.state.conversations.selected, ['recent']);

  await env.ui.batchGo.fire('click');
  assert.ok(env.state.conversations.confirm && !env.state.conversations.confirm.migrate, 'batch switch opens restart confirm when Kimi is running');
  assert.equal(env.ui.confirm.hidden, false);

  await env.ui.batchClear.fire('click');
  assert.deepEqual(env.state.conversations.selected, []);
  assert.equal(env.state.conversations.confirm, null, 'batch clear dismisses pending non-migration batch confirm');
  assert.equal(env.ui.confirm.hidden, true);
  assert.equal(env.ui.batch.hidden, true);

  env.state.conversations.confirm = { migration: true };
  env.ui.confirm.hidden = false;
  firstCheckbox.checked = true;
  await firstCheckbox.fire('change');
  await env.ui.batchClear.fire('click');
  assert.deepEqual(env.state.conversations.selected, []);
  assert.deepEqual(env.state.conversations.confirm, { migration: true }, 'batch clear preserves active migration confirm');
  assert.equal(env.ui.confirm.hidden, false);

  let releaseLoad;
  const rows = [
    { conversationKey: 'recent', title: '重构网关路由', workspacePath: '/Users/dev/projects/kimiwork-plus', updatedAtMs: Date.now() - 120000, modelAlias: 'k2d8-preview', isByok: false },
  ];
  const models = [makeConversationModel()];
  const deferredEnv = makeConversationPageEnv({ kimiRunning: false, models, conversations: rows });
  await deferredEnv.page.refresh();
  const box = findNode(deferredEnv.ui.list.children[0], (node) => node.dataset?.convSelect);
  box.checked = true;
  await box.fire('change');
  assert.deepEqual(deferredEnv.state.conversations.selected, ['recent']);

  deferredEnv.setList(new Promise((resolve) => {
    releaseLoad = () => resolve({ conversations: rows, models, application: 'not_running', kimiRunning: false });
  }));
  const pendingRefresh = deferredEnv.page.refresh();
  await deferredEnv.ui.batchClear.fire('click');
  assert.deepEqual(deferredEnv.state.conversations.selected, []);
  releaseLoad();
  await pendingRefresh;
  assert.deepEqual(deferredEnv.state.conversations.selected, [], 'in-flight refresh does not restore selection cleared during flight');
  assert.equal(deferredEnv.ui.batch.hidden, true);
});

test('auto-takeover renders toggle, status states, persists via POST /api/auto-takeover and updates unmanaged banner', async () => {
  const nativeStart = htmlSource.indexOf('id="native-panel"');
  const nativeEnd = htmlSource.indexOf('</section>', nativeStart);
  const nativeSlice = htmlSource.slice(nativeStart, nativeEnd);
  assert.match(nativeSlice, /id="auto-takeover-choice"/);
  assert.match(nativeSlice, /id="auto-takeover-enabled"/);
  assert.match(nativeSlice, /id="auto-takeover-state"/);

  const coreText = readFileSync(new URL('./app-core.js', import.meta.url), 'utf8');
  const diagBlock = coreText.slice(coreText.indexOf('const DIAG_REASON = {'), coreText.indexOf('\n};', coreText.indexOf('const DIAG_REASON = {')) + 3);
  const actionLabelBlock = coreText.slice(coreText.indexOf('const ACTION_LABEL = {'), coreText.indexOf('\n};', coreText.indexOf('const ACTION_LABEL = {')) + 3);
  const diagReasons = compileFixture(`${diagBlock}; return DIAG_REASON;`)();
  const actionLabels = compileFixture(`${actionLabelBlock}; return ACTION_LABEL;`)();
  assert.equal(actionLabels['auto-takeover'], '自动保持连接');
  assert.equal(diagReasons.work_activity_recent, 'Kimi Work 正在处理对话，等待空闲');
  assert.equal(diagReasons.gateway_requests_active, '当前仍有模型对话在进行，等待完成');
  assert.equal(diagReasons.settling, '正在等待 Kimi 启动完成');
  assert.match(diagReasons.cooldown, /自动重试/);
  assert.equal(diagReasons.invalid_auto_takeover, '自动保持连接开关参数无效，请刷新后重试。');
  assert.ok(diagReasons.kimi_quit_refused && diagReasons.kimi_quit_timeout, 'existing quit reason strings are preserved');

  const makeClassList = () => {
    const set = new Set();
    return {
      toggle(name, force) {
        const next = force === undefined ? !set.has(name) : Boolean(force);
        if (next) set.add(name);
        else set.delete(name);
      },
      contains: (name) => set.has(name),
    };
  };
  const dom = {
    autoTakeoverEnabled: { checked: false, disabled: false },
    autoTakeoverState: { hidden: true, textContent: '', classList: makeClassList() },
  };
  const state = {
    key: 'panel-key',
    data: { revision: 'rev-1', configuration: { state: 'ready' }, autoTakeover: false, integration: {} },
    autoTakeoverSaving: false,
  };
  const posts = [];
  const toasts = [];
  const failures = [];
  let renderAllCalls = 0;
  let nextRequestImpl = async (path, options) => {
    posts.push([path, options]);
    return {
      ok: true,
      state: {
        ...state.data,
        revision: 'rev-2',
        autoTakeover: options.body.enabled,
        integration: { autoTakeover: { enabled: options.body.enabled, state: options.body.enabled ? 'watching' : 'disabled' } },
      },
    };
  };

  const api = compileFixture('dom', 'state', 'request', 'showToast', 'handleSaveFailure', 'onRenderAll', 'DIAG_REASON', `
    const API = { autoTakeover: '/api/auto-takeover' };
    const configReady = (data) => data?.configuration?.state === 'ready';
    const setHidden = (el, flag) => { if (el) el.hidden = Boolean(flag); };
    const setText = (el, text) => { if (el) el.textContent = String(text ?? ''); };
    const fmtTime = (ts) => '12:34:56';
    const reasonText = (code) => DIAG_REASON[code] || code;
    const adoptState = (next) => { state.data = next; };
    const renderAll = () => { onRenderAll(); renderAutoTakeover(state.data); };
    ${sourceFunction('renderAutoTakeover')}
    ${sourceFunction('saveAutoTakeover')}
    return { renderAutoTakeover, saveAutoTakeover };
  `)(
    dom,
    state,
    (path, options) => nextRequestImpl(path, options),
    (msg, tone) => toasts.push([msg, tone]),
    async (err, ctx) => { failures.push([err, ctx]); },
    () => { renderAllCalls += 1; },
    diagReasons,
  );

  // Disabled / watching keeps status hidden
  api.renderAutoTakeover(state.data);
  assert.equal(dom.autoTakeoverEnabled.checked, false);
  assert.equal(dom.autoTakeoverEnabled.disabled, false);
  assert.equal(dom.autoTakeoverState.hidden, true);

  // waiting_idle
  api.renderAutoTakeover({
    configuration: { state: 'ready' },
    autoTakeover: true,
    integration: { autoTakeover: { enabled: true, state: 'waiting_idle', reason: 'work_activity_recent' } },
  });
  assert.equal(dom.autoTakeoverEnabled.checked, true);
  assert.equal(dom.autoTakeoverState.hidden, false);
  assert.equal(
    dom.autoTakeoverState.textContent,
    '检测到从桌面直接打开的 Kimi，Kimi Work 正在处理对话，等待空闲，空闲后会自动平滑重连。',
  );
  assert.equal(dom.autoTakeoverState.classList.contains('note--warn'), true);

  // taking_over
  api.renderAutoTakeover({
    configuration: { state: 'ready' },
    autoTakeover: true,
    integration: { autoTakeover: { enabled: true, state: 'taking_over' } },
  });
  assert.equal(dom.autoTakeoverState.hidden, false);
  assert.equal(dom.autoTakeoverState.textContent, '正在平滑重启并重新连接 Kimi Work…');

  // recovered with timestamp and without timestamp
  api.renderAutoTakeover({
    configuration: { state: 'ready' },
    autoTakeover: true,
    integration: { autoTakeover: { enabled: true, state: 'recovered', lastSuccessAt: 1732660000000 } },
  });
  assert.equal(dom.autoTakeoverState.hidden, false);
  assert.equal(dom.autoTakeoverState.textContent, '已于 12:34:56 自动恢复与 Kimi Work 的连接。');

  api.renderAutoTakeover({
    configuration: { state: 'ready' },
    autoTakeover: true,
    integration: { autoTakeover: { enabled: true, state: 'recovered' } },
  });
  assert.equal(dom.autoTakeoverState.textContent, '已自动恢复与 Kimi Work 的连接。');

  // recovered note is suppressed when integration is currently in conflict
  api.renderAutoTakeover({
    configuration: { state: 'ready' },
    autoTakeover: true,
    integration: { state: 'conflict', autoTakeover: { enabled: true, state: 'recovered', lastSuccessAt: 1732660000000 } },
  });
  assert.equal(dom.autoTakeoverState.hidden, true);

  // failed
  api.renderAutoTakeover({
    configuration: { state: 'ready' },
    autoTakeover: true,
    integration: { autoTakeover: { enabled: true, state: 'failed', reason: 'kimi_quit_timeout' } },
  });
  assert.equal(dom.autoTakeoverState.hidden, false);
  assert.match(dom.autoTakeoverState.textContent, /自动恢复连接未完成（.*退出超时.*），请点击「重启并连接 Kimi」手动重试。/);
  assert.equal(dom.autoTakeoverState.classList.contains('note--warn'), true);

  // Toggle ON succeeds
  dom.autoTakeoverEnabled.checked = true;
  const saved = await api.saveAutoTakeover(true);
  assert.equal(saved, true);
  assert.equal(posts.length, 1);
  assert.equal(posts[0][0], '/api/auto-takeover');
  assert.deepEqual(posts[0][1], { method: 'POST', body: { revision: 'rev-1', enabled: true } });
  assert.equal(state.data.autoTakeover, true);
  assert.equal(dom.autoTakeoverEnabled.checked, true);
  assert.equal(state.autoTakeoverSaving, false);
  assert.equal(renderAllCalls, 1);
  assert.deepEqual(toasts.at(-1), ['已开启自动保持连接', 'ok']);

  // Toggle OFF failure reverts checkbox and forwards error to handleSaveFailure
  const failErr = Object.assign(new Error('自动重新接管开关参数无效'), { code: 'invalid_auto_takeover', status: 400 });
  nextRequestImpl = async () => { throw failErr; };
  dom.autoTakeoverEnabled.checked = false;
  const failed = await api.saveAutoTakeover(false);
  assert.equal(failed, false);
  assert.equal(dom.autoTakeoverEnabled.checked, true, 'checkbox reverts to previous server state on failure');
  assert.equal(state.autoTakeoverSaving, false);
  assert.equal(failures.length, 1);
  assert.equal(failures[0][0], failErr);
  assert.equal(failures[0][1], 'auto-takeover');

  // restartBannerState reflects waiting_idle and taking_over when unmanaged Kimi is running
  const restartBannerState = makeRestartBannerState();
  const baseUnmanaged = {
    integrationMode: 'gateway',
    models: [{ id: 'conn/resp/a' }],
    kimiProcess: { running: true },
    autoTakeover: true,
    integration: {
      imported: false,
      desktop: { managed: false },
      autoSync: { state: 'waiting_unmanaged', pending: true },
    },
  };
  const takingOverBanner = restartBannerState({
    ...baseUnmanaged,
    integration: { ...baseUnmanaged.integration, autoTakeover: { enabled: true, state: 'taking_over' } },
  });
  assert.equal(takingOverBanner.action, 'restart-kimi');
  assert.equal(takingOverBanner.label, '重启并连接 Kimi');
  assert.equal(takingOverBanner.text, '正在自动平滑重启并重新连接官方 Kimi Work…');

  const waitingIdleBanner = restartBannerState({
    ...baseUnmanaged,
    integration: { ...baseUnmanaged.integration, autoTakeover: { enabled: true, state: 'waiting_idle', reason: 'gateway_requests_active' } },
  });
  assert.equal(waitingIdleBanner.action, 'restart-kimi');
  assert.equal(waitingIdleBanner.label, '重启并连接 Kimi');
  assert.equal(waitingIdleBanner.text, '检测到从桌面直接打开的 Kimi 当前有活跃任务，空闲后将自动平滑重启并连接；也可以立即手动重启。');

  const disabledTakeoverBanner = restartBannerState({
    ...baseUnmanaged,
    autoTakeover: false,
    integration: { ...baseUnmanaged.integration, autoTakeover: { enabled: false, state: 'taking_over' } },
  });
  assert.equal(
    disabledTakeoverBanner.text,
    '检测到你是从桌面直接打开的 Kimi，尚未连接 KimiWork +。点一下「重启并连接 Kimi」即可同步最新模型。',
  );
});

/* ---------- v1.1.18：三步极简向导、自定义模型、纯能力契约、一键恢复连接与轻量热更新 ---------- */

test('v1.1.18 providerPresetGroup classifies local, aggregator, cn and global presets and quick chips match real backend IDs', () => {
  const presets = [
    { id: 'opencode-go', name: 'OpenCode Go', requiresGateway: true },
    { id: 'opencode-zen', name: 'OpenCode Zen' },
    { id: 'opendesign', name: 'OpenDesign Cloud' },
    { id: 'ollama', name: 'Ollama', region: 'local', kind: 'local', optionalApiKey: true },
    { id: 'lmstudio', name: 'LM Studio', kind: 'local', optionalApiKey: true },
    { id: 'deepseek', name: 'DeepSeek', region: 'cn' },
    { id: 'kimi-code-cn', name: 'Kimi Code 国内', region: 'cn', kind: 'coding' },
    { id: 'kimi-code-global', name: 'Kimi Code Global', region: 'global', kind: 'coding' },
    { id: 'zhipu-coding-cn-chat', name: '智谱 Coding', region: 'cn', kind: 'coding' },
    { id: 'zhipu-api-cn', name: '智谱 API', region: 'cn' },
    { id: 'qwen-coding', name: '千问 Coding', region: 'cn', kind: 'coding' },
    { id: 'qwen-api', name: '千问 API', region: 'cn' },
    { id: 'minimax-cn', name: 'MiniMax 国内' },
    { id: 'stepfun-cn', name: 'StepFun' },
    { id: 'xiaomi-mimo', name: 'Xiaomi MiMo' },
    { id: 'tencent-tokenhub', name: 'Tencent TokenHub' },
    { id: 'siliconflow', name: 'SiliconFlow' },
    { id: 'volcengine', name: 'Volcengine', region: 'cn' },
    { id: 'moonshot-cn', name: 'Moonshot 国内', region: 'cn' },
    { id: 'baidu-qianfan', name: 'Baidu Qianfan' },
    { id: 'modelscope', name: 'ModelScope' },
    { id: 'minimax-global', name: 'MiniMax Global' },
    { id: 'openai', name: 'OpenAI', region: 'global' },
    { id: 'anthropic', name: 'Anthropic', region: 'global' },
    { id: 'gemini-openai', name: 'Gemini', region: 'global' },
    { id: 'xai', name: 'xAI', region: 'global' },
    { id: 'openrouter', name: 'OpenRouter' },
    { id: 'groq', name: 'Groq' },
    { id: 'mistral', name: 'Mistral' },
    { id: 'together', name: 'Together' },
    { id: 'fireworks', name: 'Fireworks' },
    { id: 'deepinfra', name: 'DeepInfra' },
  ];
  const connText = readFileSync(new URL('./app-connections.js', import.meta.url), 'utf8');
  const constantsSlice = connText.slice(connText.indexOf('const PRESET_GROUP_ORDER ='), connText.indexOf('\nfunction providerPresetGroup('));
  const aliasSlice = connText.slice(connText.indexOf('const PRESET_SEARCH_ALIASES ='), connText.indexOf('\nfunction providerPresetGroups('));
  const code = [
    constantsSlice,
    aliasSlice,
    ...['providerPresets', 'providerPresetGroup', 'providerPresetLabel', 'providerPresetGroups', 'syncGroupedPresetOptions', 'renderOnboardPresetChips'].map(sourceFunction),
    'return { providerPresetGroup, providerPresetGroups, syncGroupedPresetOptions, renderOnboardPresetChips };',
  ].join('\n');
  const chipsHost = {
    dataset: {},
    children: [],
    replaceChildren(...nodes) { this.children = nodes; },
  };
  const filterHint = { hidden: true, textContent: '' };
  const dom = {
    onboardPreset: { value: '', dataset: {}, children: [], replaceChildren(...c) { this.children = c; } },
    onboardPresetChips: chipsHost,
    onboardPresetFilterHint: filterHint,
  };
  const state = { providers: { presets }, onboard: { presetQuery: '' } };
  globalThis.document = {
    createElement: (tag) => ({
      tagName: tag, className: '', textContent: '', value: '', label: '', dataset: {}, attrs: {}, children: [],
      setAttribute(k, v) { this.attrs[k] = String(v); },
      append(node) { this.children.push(node); },
    }),
  };
  try {
    const api = compileFixture('state', 'dom', 'setHidden', 'setText', 'fmtCount', code)(
      state, dom,
      (el, h) => { if (el) el.hidden = Boolean(h); },
      (el, t) => { if (el) el.textContent = String(t ?? ''); },
      String,
    );
    for (const id of ['opencode-go', 'opencode-zen', 'opendesign', 'ollama', 'lmstudio', 'openrouter']) {
      assert.equal(api.providerPresetGroup(presets.find(p => p.id === id)), '聚合与本地', id);
    }
    for (const id of ['minimax-cn', 'stepfun-cn', 'xiaomi-mimo', 'tencent-tokenhub', 'baidu-qianfan', 'modelscope', 'kimi-code-cn', 'zhipu-coding-cn-chat', 'qwen-coding']) {
      assert.equal(api.providerPresetGroup(presets.find(p => p.id === id)), '国内常用', id);
    }
    for (const id of ['minimax-global', 'groq', 'mistral', 'together', 'fireworks', 'deepinfra', 'kimi-code-global']) {
      assert.equal(api.providerPresetGroup(presets.find(p => p.id === id)), '海外主流', id);
    }

    const stepGroups = api.providerPresetGroups('阶跃');
    assert.deepEqual(stepGroups.map(g => g.label), ['国内常用', '自定义服务商']);
    assert.deepEqual(stepGroups[0].options.map(o => o.value), ['stepfun-cn']);
    assert.deepEqual(stepGroups.at(-1).options.map(o => o.value), ['']);

    const hunyuanGroups = api.providerPresetGroups('混元');
    assert.deepEqual(hunyuanGroups[0].options.map(o => o.value), ['tencent-tokenhub']);

    // All 12 quick chips must resolve cleanly against real backend preset IDs plus custom provider
    api.renderOnboardPresetChips();
    assert.deepEqual(
      chipsHost.children.map(c => c.dataset.onboardPresetChip),
      ['opencode-go', 'opencode-zen', 'opendesign', 'deepseek', 'kimi-code-cn', 'zhipu-coding-cn-chat', 'qwen-coding', 'minimax-cn', 'openai', 'anthropic', 'openrouter', 'ollama', ''],
    );
    assert.equal(chipsHost.children.at(-1).textContent, '自定义服务商');

    state.onboard.presetQuery = 'opencode';
    api.renderOnboardPresetChips();
    assert.equal(filterHint.hidden, false);
    assert.deepEqual(chipsHost.children.map(c => c.dataset.onboardPresetChip), ['opencode-go', 'opencode-zen', '']);
  } finally {
    delete globalThis.document;
  }
});

test('device sign-in loads the catalog without probing, submits only a login handle and discards stale approvals', async () => {
  const baseURL = 'https://amr-link.open-design.ai/v1';
  const state = {
    data: { revision: 'original', models: [], connections: { saved: [] } }, conns: { draft: [] },
    onboard: { protocol: 'chat' }, providers: { presets: [{ id: 'opendesign', baseURL, name: 'Open Design', protocols: ['chat'] }] },
  };
  const dom = { onboardPreset: { value: 'opendesign' }, onboardKey: { value: 'ignored-old-key' }, onboardBase: { value: baseURL }, onboardId: { value: 'design' }, onboardDiscoverState: {} };
  const calls = [];
  const request = async (path, { body }) => {
    calls.push([path, body]);
    if (body.action === 'start') return { code: 'ABCD', loginId: 'session', waitMs: 1000 };
    if (body.action === 'poll') return { ready: true };
    if (body.action === 'cancel') return { ok: true };
    if (path === 'catalog') return { discovery: { models: [{ id: 'example', contextWindow: 32000, tools: true }] } };
    if (path === 'workspace') return { state: state.data };
    throw new Error('unexpected request');
  };
  const code = [
    ...['onboardProtocol', 'onboardBusy', 'savedOnboardRow', 'onboardConnectionValues', 'onboardEndpointKey', 'onboardModelRows',
      'syncOnboardEndpoint', 'loginProvider', 'discardProviderLogin', 'cancelOnboardLogin', 'toggleOnboardLogin', 'advanceOnboardLogin',
      'discoverOnboardModels', 'discoverLoginModels', 'routeIdFor', 'onboardProblems', 'selectedOnboardModels', 'presetOnboardModels', 'saveOnboard'].map(sourceFunction),
    'const renderOnboard = () => {}, renderAll = () => {}, renderActions = () => {}, markOnboardEdited = () => {}, clearOnboardSaveErrors = () => {};',
    'const syncSavedConnectionsState = () => {}, showToast = () => {}, fillOnboardForm = () => {}, connectionPayload = () => [];',
    'const setTimeout = () => 1, clearTimeout = () => {}, setText = (el, str) => { el.textContent = str; }, fmtCount = String;',
    'return { toggleOnboardLogin, advanceOnboardLogin, saveOnboard, syncOnboardEndpoint };',
  ].join('\n');
  const api = compileFixture('state', 'dom', 'API', 'request', code)(state, dom, { providerLogin: 'login', discovery: 'catalog', workspace: 'workspace' }, request);
  api.toggleOnboardLogin();
  await Promise.resolve();
  assert.equal(state.onboard.login.code, 'ABCD');
  await api.advanceOnboardLogin(state.onboard.login);
  assert.equal(state.onboard.login.ready, true);
  state.onboard.discovery.models[0].selected = true;
  assert.equal(await api.saveOnboard(), true);
  assert.deepEqual(calls.map(([path]) => path), ['login', 'login', 'catalog', 'workspace']);
  const body = calls[3][1];
  assert.equal(body.loginId, 'session');
  assert.equal(body.loginConnectionId, 'design');
  assert.equal(body.connections[0].apiKey, undefined);
  assert.equal(body.models[0].connectionId, 'design');
  state.data.connections.saved = [{ id: 'design', providerPresetId: 'opendesign', baseURL, accountLogin: true }];
  state.data.models = [{ connectionId: 'design', upstreamModelId: 'example', name: 'Custom name' }];
  state.onboard.discovery = null;
  api.toggleOnboardLogin();
  await Promise.resolve();
  assert.equal(calls.at(-1)[1].connectionId, 'design');
  await api.advanceOnboardLogin(state.onboard.login);
  assert.equal(state.onboard.discovery.models[0].name, 'Custom name');
  assert.ok(form.isProbeAuthError({ code: 'provider_login_required' }));
  assert.ok(form.isProbeAuthError({ reason: 'provider_login_expired' }));
  dom.onboardBase.value = 'https://other.example/v1';
  api.syncOnboardEndpoint();
  await Promise.resolve();
  assert.equal(state.onboard.login, null);
  assert.equal(calls.at(-1)[1].action, 'cancel');
});

test('v1.1.18 wizard handles requiresGateway hint, optionalApiKey keyless local flow, soft fallback and custom model IDs', async () => {
  const presets = [
    {
      id: 'opencode-go', name: 'OpenCode Go', baseURL: 'https://opencode.ai/go/v1',
      protocols: ['chat'], requiresGateway: true,
      models: [
        { id: 'glm-5', name: 'GLM-5', featured: true, limit: { context: 1048576, output: 65536 }, modalities: { input: ['text', 'image/png'] }, reasoning: true, tools: true },
        { id: 'mini-helper', name: 'Mini Helper', featured: false, contextWindow: 131072, tools: true },
      ],
    },
    {
      id: 'ollama', name: 'Ollama', baseURL: 'http://127.0.0.1:11434/v1',
      protocols: ['chat'], region: 'local', kind: 'local', optionalApiKey: true,
      models: [{ id: 'qwen3:32b', name: 'Qwen 3 32B', featured: true, contextWindow: 131072, tools: true }],
    },
  ];
  const state = {
    data: { revision: 'rev-1', configuration: { state: 'ready' }, models: [], connections: { saved: [] } },
    conns: { draft: [] },
    onboard: { discovery: null, discoveryFor: null, seq: 0, busy: false, saving: false, touched: false, query: '', presetQuery: '', protocol: null, protocolMode: 'auto', upstreamProtocol: '', protocolTouched: false, probeResult: null },
    providers: {
      presets,
      modelCatalogHints: [{ patterns: ['gpt-6.2-*'], name: 'GPT-6.2', contextWindow: 400000, maxOutputTokens: 32768, tools: true, reasoning: true, inputModalities: ['text', 'image'] }],
    },
  };
  const dom = {
    onboardPreset: { value: '', dataset: {} },
    onboardPresetHint: { textContent: '' },
    onboardGatewayHint: { hidden: true, textContent: '' },
    onboardKey: { value: '', placeholder: '' },
    onboardKeyLabel: { textContent: '' },
    onboardKeyHint: { textContent: '' },
    onboardBase: { value: '' },
    onboardName: { value: '' },
    onboardId: { value: '' },
    onboardAdvancedFields: { open: false },
    onboardErrors: { hidden: true },
    onboardDiscoverState: { textContent: '' },
    onboardCustomModelId: { value: '' },
  };
  const toasts = [];
  const submitted = [];
  const code = [
    ...['connectionRowsOf', 'savedOnboardTarget', 'savedOnboardRow', 'onboardProtocol',
      'onboardConnectionValues', 'onboardEndpointKey', 'syncOnboardEndpoint', 'onboardModelRows',
      'selectedOnboardModels', 'routeIdFor', 'onboardProblems', 'applyOnboardPreset', 'presetOnboardModels',
      'discoverOnboardModels', 'selectFeaturedOnboardModels', 'addOnboardCustomModel', 'saveOnboard'].map(sourceFunction),
    'let applyingOnboardPreset = false;',
    'const markOnboardEdited = () => { state.onboard.touched = true; };',
    'const clearOnboardSaveErrors = () => {}, renderOnboard = () => {}, renderAll = () => {}, renderActions = () => {};',
    'const connectionPayload = () => [];',
    'const connectionDraftFrom = () => [];',
    'const savedConnectionsSignature = () => "";',
    'const fillOnboardForm = () => {}, adoptState = () => {}, renderErrorList = () => {};',
    'const probeBody = (values, saved) => buildProbeBody(values, saved, state.providers);',
    'return { probeBody, applyOnboardPreset, onboardProblems, discoverOnboardModels, selectFeaturedOnboardModels, addOnboardCustomModel, saveOnboard };',
  ].join('\n');
  let probeResponse = { ok: false, reason: 'discovery_http_error', message: '上游关闭了 /models' };
  const api = compileFixture('state', 'dom', 'API', 'request', 'setText', 'setHidden', 'showToast', 'fmtCount', code)(
    state, dom, { connectionsProbe: '/api/connections/probe', workspace: '/api/workspace' },
    async (path, options) => {
      if (path === '/api/workspace') { submitted.push(options.body); return { state: state.data }; }
      return probeResponse;
    },
    (el, t) => { if (el) el.textContent = String(t ?? ''); },
    (el, h) => { if (el) el.hidden = Boolean(h); },
    (msg, tone) => toasts.push([msg, tone]),
    String,
  );

  // OpenCode Go shows requiresGateway hint, folds advanced fields, and falls back to built-in featured models
  dom.onboardPreset.value = 'opencode-go';
  api.applyOnboardPreset('opencode-go');
  assert.equal(dom.onboardGatewayHint.hidden, false);
  assert.match(dom.onboardGatewayHint.textContent, /本机网关/);
  assert.equal(dom.onboardAdvancedFields.open, false);

  dom.onboardKey.value = 'sk-opencode';
  await api.discoverOnboardModels();
  assert.equal(state.onboard.discovery.fallback, true);
  assert.equal(state.onboard.discovery.models.length, 2);
  assert.match(dom.onboardDiscoverState.textContent, /服务商暂未返回模型列表.*常用推荐模型/);
  const glm5 = state.onboard.discovery.models.find(m => m.id === 'glm-5');
  assert.equal(glm5.contextWindow, 1048576);
  assert.equal(glm5.maxOutputTokens, 65536);
  assert.equal(glm5.vision, true, 'MIME image/png must normalize to vision=true');
  assert.equal(glm5.featured, true);

  api.selectFeaturedOnboardModels();
  assert.deepEqual(state.onboard.discovery.models.filter(m => m.selected).map(m => m.id), ['glm-5']);

  // Manual custom model addition works immediately, infers defaults from hint, prepends and selects
  const custom = api.addOnboardCustomModel('gpt-6.2-sol');
  assert.equal(custom.id, 'gpt-6.2-sol');
  assert.equal(custom.selected, true);
  assert.equal(custom.manualAdded, true);
  assert.equal(custom.contextWindow, 400000);
  assert.equal(custom.maxOutputTokens, 32768);
  assert.equal(custom.vision, true);
  assert.equal(custom.reasoning, true);
  assert.equal(state.onboard.discovery.models[0].id, 'gpt-6.2-sol');

  // Ollama local preset allows keyless probe and save ONLY on loopback addresses
  dom.onboardPreset.value = 'ollama';
  api.applyOnboardPreset('ollama');
  assert.equal(dom.onboardGatewayHint.hidden, true);
  assert.equal(dom.onboardKeyLabel.textContent, '第二步：API Key（本机服务可留空）');
  assert.equal(form.allowsOptionalApiKey('ollama', 'http://127.0.0.1:11434/v1', state.providers), true);
  assert.equal(form.allowsOptionalApiKey('ollama', 'https://ollama.remote.example/v1', state.providers), false);
  dom.onboardKey.value = '';
  const probe = api.probeBody({
    id: 'ollama', baseURL: 'http://127.0.0.1:11434/v1', apiKey: '', providerPresetId: 'ollama', optionalApiKey: true,
  }, null);
  assert.equal(probe.error, undefined);
  assert.equal(probe.body.apiKey, undefined);
  const check = api.onboardProblems({
    models: [{ id: 'qwen3:32b', upstreamModelId: 'qwen3:32b', contextWindow: 131072, tools: true, selected: true, efforts: [], metadataKind: 'manual' }],
  });
  assert.deepEqual(check.problems, []);
  state.onboard.discovery = { models: [{ id: 'qwen3:32b', upstreamModelId: 'qwen3:32b', contextWindow: 131072, selected: true }] };
  assert.equal(await api.saveOnboard(), true);
  assert.equal(submitted.at(-1).connections[0].apiKey, 'local');
  const localDraftValid = form.validateConnectionDraft({
    id: 'ollama', name: 'Ollama', providerPresetId: 'ollama', baseURL: 'http://127.0.0.1:11434/v1', apiKey: '', protocols: ['chat'],
  }, [], state.providers);
  assert.deepEqual(localDraftValid.errors, []);

  // Changing Ollama baseURL to a non-loopback host requires an API key everywhere and never masks probe_missing_key
  dom.onboardBase.value = 'https://ollama.remote.example/v1';
  const remoteProbe = api.probeBody({
    id: 'ollama', baseURL: 'https://ollama.remote.example/v1', apiKey: '', providerPresetId: 'ollama', optionalApiKey: true,
  }, null);
  assert.match(remoteProbe.error, /不是本机地址.*请填写 API Key/);
  const remoteCheck = api.onboardProblems({
    models: [{ id: 'qwen3:32b', upstreamModelId: 'qwen3:32b', contextWindow: 131072, tools: true, selected: true, efforts: [], metadataKind: 'manual' }],
  });
  assert.ok(remoteCheck.problems.some(p => p.includes('请填写 API Key')));
  assert.equal(await api.saveOnboard(), false);
  assert.equal(submitted.length, 1, 'remote endpoints without a key never submit a save');
  const remoteDraftInvalid = form.validateConnectionDraft({
    id: 'ollama', name: 'Ollama Remote', providerPresetId: 'ollama', baseURL: 'https://ollama.remote.example/v1', apiKey: '', protocols: ['chat'],
  }, [], state.providers);
  assert.ok(remoteDraftInvalid.errors.some(e => e.includes('请填写 API Key')));

  // Probe returning probe_missing_key / 401 must surface auth error directly without soft-fallback preset models
  dom.onboardKey.value = 'bad-or-missing';
  state.onboard.discovery = null;
  state.onboard.discoveryFor = null;
  probeResponse = { ok: false, reason: 'probe_missing_key', message: '非本机地址需要填写 API Key' };
  await api.discoverOnboardModels();
  assert.equal(state.onboard.discovery, null, 'probe_missing_key must not load fallback preset models');
  assert.equal(dom.onboardDiscoverState.textContent, '非本机地址需要填写 API Key');
  assert.deepEqual(toasts.at(-1), ['非本机地址需要填写 API Key', 'error']);

  probeResponse = { ok: false, status: 401, reason: 'upstream_unauthorized', message: 'API Key 无效（401）' };
  await api.discoverOnboardModels();
  assert.equal(state.onboard.discovery, null, '401 auth failure must not load fallback preset models');
  assert.deepEqual(toasts.at(-1), ['API Key 无效（401）', 'error']);

  // Switching to custom opens advanced fields
  dom.onboardPreset.value = '';
  api.applyOnboardPreset('');
  assert.equal(dom.onboardAdvancedFields.open, true);
});

test('v1.1.18 conn-picker supports inline custom model addition and saves it cleanly', async () => {
  const state = {
    key: 'panel-key',
    stateReadEpoch: 1,
    data: {
      revision: 'rev-1',
      models: [],
      connections: { saved: [{ id: 'custom-conn', name: '自建路由', baseURL: 'https://my.proxy/v1', protocols: ['chat'], apiKeySet: true }] },
    },
    conns: { draft: [{ id: 'custom-conn', name: '自建路由', baseURL: 'https://my.proxy/v1', protocols: ['chat'], apiKeySet: true }] },
    connPicker: {
      connectionId: 'custom-conn', loading: false, saving: false, query: '', models: [],
      selectedIds: [], baseSavedIds: [], error: '', sourceNote: '', seq: 1, detectedProtocol: 'chat', detectedUpstreamProtocol: '',
    },
    connUpstreamProtocols: {},
    providers: { presets: [], modelCatalogHints: [{ patterns: ['claude-4-*'], contextWindow: 200000, reasoning: true, inputModalities: ['text', 'image'] }] },
  };
  const customInput = { value: 'claude-4-custom' };
  const dom = {
    connsList: {
      querySelector: sel => sel === '[data-conn-picker="custom-conn"] [data-conn-picker-custom-input]' ? customInput : null,
    },
  };
  const toasts = [];
  const code = [
    ...['providerPresets', 'providerPreset', 'isAnthropicPreset', 'presetOnboardModels', 'matchCatalogHint',
      'inferModelDefaults', 'onboardRowFrom',
      'protocolList', 'connectionProtocol', 'draftConnection', 'connectionRowsOf',
      'connectionDefaultUpstreamProtocol', 'findConnectionRow', 'addConnectionPickerCustomModel'].map(sourceFunction),
    'const syncConnectionPickerDom = () => {};',
    'return { addConnectionPickerCustomModel };',
  ].join('\n');
  const api = compileFixture('state', 'dom', 'showToast', code)(state, dom, (msg, tone) => toasts.push([msg, tone]));
  const added = api.addConnectionPickerCustomModel('custom-conn', 'claude-4-custom');
  assert.equal(added.upstreamModelId, 'claude-4-custom');
  assert.equal(added.manualAdded, true);
  assert.equal(added.contextWindow, 200000);
  assert.equal(added.vision, true);
  assert.equal(state.connPicker.selectedIds.includes('claude-4-custom'), true);
  assert.equal(customInput.value, '');
  assert.match(toasts.at(-1)[0], /已添加并勾选模型/);

  // Verify buildConnectionPickerPanel emits required custom input/add attributes
  const pickerPanel = sourceFunction('buildConnectionPickerPanel');
  assert.match(pickerPanel, /connPickerCustomInput/);
  assert.match(pickerPanel, /connPickerCustomAdd/);
});

test('v1.1.18 compatibility contract, degraded dual actions, recover-integration stages and hotpatch panel work end-to-end', async () => {
  // 1. HTML contracts
  assert.match(htmlSource, /id="hotpatch-panel"/);
  for (const id of ['hp-current', 'hp-scopes', 'hp-status', 'hp-notes', 'hp-error', 'hp-check', 'hp-apply', 'hp-rollback',
    'compat-check-updates', 'compat-copy-fingerprint', 'overview-recover-btn', 'overview-issue-secondary',
    'ob-preset-q', 'ob-preset-chips', 'ob-gateway-hint', 'ob-custom-model-id', 'ob-custom-model-add', 'ob-select-featured']) {
    assert.match(htmlSource, new RegExp('id="' + id + '"'), 'index.html must include #' + id);
  }
  assert.match(htmlSource, /id="overview-recover-btn"[^>]*data-action="recover-integration"/);
  assert.match(htmlSource, /id="auto-takeover-enabled"/);

  // 2. ACTION_LABEL and recover-integration stage labels
  const coreText = readFileSync(new URL('./app-core.js', import.meta.url), 'utf8');
  const actionLabelBlock = coreText.slice(coreText.indexOf('const ACTION_LABEL = {'), coreText.indexOf('\n};', coreText.indexOf('const ACTION_LABEL = {')) + 3);
  const stageBlock = coreText.slice(coreText.indexOf('const ACTION_STAGE_LABEL = {'), coreText.indexOf('\n};', coreText.indexOf('const ACTION_STAGE_LABEL = {')) + 3);
  const actionStateBlock = coreText.slice(coreText.indexOf('const ACTION_STATE = {'), coreText.indexOf('\n};', coreText.indexOf('const ACTION_STATE = {')) + 3);
  const { ACTION_LABEL, ACTION_STAGE_LABEL, ACTION_STATE } = compileFixture(`${actionLabelBlock}\n${stageBlock}\n${actionStateBlock}\nreturn { ACTION_LABEL, ACTION_STAGE_LABEL, ACTION_STATE };`)();
  assert.equal(ACTION_LABEL['recover-integration'], '一键恢复连接');
  assert.equal(ACTION_STAGE_LABEL['redetect-install'], '查找本机官方 Kimi');
  assert.equal(ACTION_STAGE_LABEL['check-compatibility'], '检查版本兼容性');
  assert.equal(ACTION_STAGE_LABEL['prepare-byok'], '准备本机连接环境');
  assert.equal(ACTION_STAGE_LABEL['takeover-kimi'], '连接官方 Kimi 窗口');
  assert.equal(ACTION_STAGE_LABEL['import-models'], '同步并确认第三方模型');
  assert.equal(ACTION_STAGE_LABEL['import-direct'], '写入直连模型配置');
  assert.equal(ACTION_STAGE_LABEL['import_direct'], '写入直连模型配置');
  assert.equal(ACTION_STATE['import-models'], '正在同步第三方模型');
  assert.equal(ACTION_STATE['import-direct'], '正在写入直连配置');

  const appText = readFileSync(new URL('./app.js', import.meta.url), 'utf8');
  assert.match(appText, /action === 'recover-integration'[\s\S]*'prepared'[\s\S]*'applied'[\s\S]*'done'[\s\S]*'synced'[\s\S]*'ready'/);

  // 3. Capability-based compatibility + degraded dual actions + fingerprint copy + checkCompatUpdates
  const nodes = {};
  for (const id of [
    'overview-compat-bar', 'compat-dot', 'compat-summary', 'compat-version', 'compat-note',
    'compat-check-updates', 'compat-copy-fingerprint', 'diag-compat-check-updates', 'diag-compat-copy-fingerprint',
    'diag-compat-dot', 'diag-compat-version', 'diag-compat-kernel',
    'diag-compat-catalog', 'diag-compat-catalog-sub', 'diag-compat-apis', 'diag-compat-apis-sub',
    'diag-compat-store', 'diag-compat-guards',
    'hp-current', 'hp-dot', 'hp-status', 'hp-notes', 'hp-error', 'hp-check', 'hp-apply', 'hp-rollback',
    'hotpatch-banner', 'hotpatch-banner-text', 'hotpatch-banner-apply', 'nav-update-dot',
  ]) {
    nodes[id] = { id, textContent: '', hidden: false, disabled: false, dataset: {}, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } };
  }
  const scopeTags = ['providers', 'frontend', 'translation', 'compat'].map((s) => ({ dataset: { hpScope: s, active: 'false' } }));
  nodes['hp-scopes'] = { querySelectorAll: () => scopeTags };
  const $ = (id) => nodes[id] || null;
  const setDot = (el, tone) => { if (el) el.dataset.tone = tone; };
  const setHidden = (el, flag) => { if (el) el.hidden = Boolean(flag); };
  const setText = (el, text) => { if (el) el.textContent = String(text ?? ''); };

  const copied = [];
  const toasts = [];
  const navCalls = [];
  const posts = [];
  let reloaded = false;
  let providersReloaded = 0;
  let stateReloaded = 0;
  const state = {
    view: 'overview',
    hotpatchBusy: false,
    hotpatchPendingAction: null,
    data: {
      gateway: { state: 'running' },
      updates: { currentVersion: '1.1.18', buildId: '1.1.18-abc' },
      compatibility: {
        status: 'degraded',
        summary: '模型同步不可用',
        officialVersion: '3.4.0',
        diagnosticFingerprint: 'kwp:fp:v1:3.4.0:store-unknown',
        checks: { catalog: { status: 'fail', reason: 'schema_changed' }, accountApi: { status: 'pass' }, storeFormat: { status: 'fail', format: 'unknown' } },
        guards: { modelSyncWriteBlocked: true, accountSwitchWriteBlocked: false },
      },
      hotpatch: { state: 'idle', currentBundleVersion: '', embeddedCoreVersion: '1.1.18', activeComponents: [], canRollback: false, lastError: null },
    },
  };
  let rollbackMidState = null;
  const compatAndHp = compileFixture(
    '$', 'state', 'API', 'request', 'setDot', 'setHidden', 'setText', 'fmtCount', 'fmtTime', 'reasonText',
    'showToast', 'setView', 'revealWorkspaceSection', 'loadProviders', 'loadState', 'navigator', 'window', 'location',
    [
      sourceFunction('fmtBytes'),
      sourceFunction('compatToneOf'),
      sourceFunction('compatStoreLabel'),
      sourceFunction('renderCompatibility'),
      sourceFunction('buildCompatDiagnosticFingerprint'),
      sourceFunction('copyCompatFingerprint'),
      sourceFunction('hotpatchCurrentVersion'),
      sourceFunction('hotpatchAvailableVersion'),
      sourceFunction('hotpatchHasAvailable'),
      sourceFunction('hotpatchErrorText'),
      sourceFunction('normalizeHotpatchScopes'),
      sourceFunction('renderHotpatch'),
      sourceFunction('hotpatchAction'),
      'const updateChannelCopy = () => ({ label: "", note: "" });',
      'const updateStateMeta = () => ({ tone: "neutral", word: "" });',
      'const renderUpdates = (d) => {',
      '  const hp = d?.hotpatch || null;',
      '  const cur = String(hp?.currentBundleVersion || "").trim();',
      '  const av = String(hp?.available?.bundleVersion || "").trim();',
      '  const hpAvail = Boolean(av) && hp?.state !== "up_to_date" && (hp?.state === "available" || !cur || av !== cur);',
      '  const dot = $("nav-update-dot");',
      '  if (dot) dot.hidden = !hpAvail;',
      '};',
      sourceFunction('checkCompatUpdates'),
      'return { renderCompatibility, buildCompatDiagnosticFingerprint, copyCompatFingerprint, checkCompatUpdates, renderHotpatch, hotpatchAction };',
    ].join('\n'),
  )(
    $, state,
    { hotpatchCheck: '/api/updates/hotpatch/check', hotpatchApply: '/api/updates/hotpatch/apply', hotpatchRollback: '/api/updates/hotpatch/rollback', updatesCheck: '/api/updates/check' },
    async (path) => {
      posts.push(path);
      if (path === '/api/updates/hotpatch/check') {
        return {
          ok: true,
          hotpatch: {
            state: 'available',
            currentBundleVersion: '',
            embeddedCoreVersion: '1.1.18',
            activeComponents: [],
            available: {
              bundleVersion: 'hp-20261129',
              notes: '新增 OpenCode 预设与兼容规则',
              size: 42000,
              components: ['providers', 'injection', 'compat'],
              source: 'cnb',
              publishedAt: '2026-11-29T00:00:00Z',
            },
            activeSource: 'embedded',
            lastCheckedAt: '2026-11-29T05:00:00Z',
            appliedAt: '',
            canRollback: false,
            lastError: null,
          },
        };
      }
      if (path === '/api/updates/hotpatch/apply') {
        return {
          ok: true,
          reloadUI: false,
          hotpatch: {
            state: 'applied',
            currentBundleVersion: 'hp-20261129',
            embeddedCoreVersion: '1.1.18',
            activeComponents: ['providers', 'injection', 'compat'],
            available: null,
            activeSource: 'hotpatch',
            lastCheckedAt: '2026-11-29T05:00:00Z',
            appliedAt: '2026-11-29T05:01:00Z',
            canRollback: true,
            lastError: null,
          },
        };
      }
      if (path === '/api/updates/hotpatch/rollback') {
        rollbackMidState = { status: nodes['hp-status'].textContent, rollbackBtn: nodes['hp-rollback'].textContent };
        return {
          ok: true,
          reloadUI: true,
          hotpatch: {
            state: 'idle',
            currentBundleVersion: '',
            embeddedCoreVersion: '1.1.18',
            activeComponents: [],
            available: null,
            activeSource: 'embedded',
            lastCheckedAt: '2026-11-29T05:00:00Z',
            appliedAt: '',
            canRollback: false,
            lastError: null,
          },
        };
      }
      return { updates: { state: 'up_to_date' } };
    },
    setDot, setHidden, setText, String, () => '12:00:00', c => c,
    (msg, tone) => toasts.push([msg, tone]),
    (v) => navCalls.push(['view', v]),
    (s) => navCalls.push(['section', s]),
    async () => { providersReloaded += 1; },
    async () => { stateReloaded += 1; },
    { clipboard: { writeText: async (text) => { copied.push(text); } } },
    { setTimeout: (fn) => { fn(); } },
    { reload: () => { reloaded = true; } },
  );

  // Pure capability verified without verifiedVersion whitelist
  compatAndHp.renderCompatibility({
    compatibility: {
      status: 'verified',
      officialVersion: '3.2.35',
      checks: { catalog: { status: 'pass', modelCount: 4, acceptedCount: 4 }, accountApi: { status: 'pass', getUserProfile: true, byokSourcesList: true }, storeFormat: { status: 'pass', format: 'accounts' } },
      guards: { modelSyncWriteBlocked: false, accountSwitchWriteBlocked: false },
    },
  });
  assert.equal(nodes['overview-compat-bar'].dataset.tone, 'ok');
  assert.equal(nodes['compat-summary'].textContent, 'Kimi 版本兼容正常');
  assert.match(nodes['compat-note'].textContent, /兼容检查通过.*正常同步模型/);
  assert.equal(nodes['diag-compat-version'].textContent, '3.2.35（检查兼容）');
  assert.equal(nodes['compat-check-updates'].hidden, true);
  assert.equal(nodes['compat-copy-fingerprint'].hidden, true);

  // Degraded reveals dual actions, copies fingerprint, and checkCompatUpdates probes hotpatch then app updates
  compatAndHp.renderCompatibility(state.data);
  assert.equal(nodes['compat-check-updates'].hidden, false);
  assert.equal(nodes['compat-copy-fingerprint'].hidden, false);
  assert.equal(await compatAndHp.copyCompatFingerprint(state.data), true);
  assert.equal(copied[0], 'kwp:fp:v1:3.4.0:store-unknown');
  assert.deepEqual(toasts.at(-1), ['已复制脱敏诊断信息', 'ok']);

  const synthesized = compatAndHp.buildCompatDiagnosticFingerprint({
    updates: { currentVersion: '1.1.18' },
    compatibility: { status: 'degraded', officialVersion: '3.4.0', checks: { storeFormat: { status: 'fail', format: 'unknown' } }, guards: { modelSyncWriteBlocked: true } },
  });
  assert.match(synthesized, /"officialVersion":"3\.4\.0"/);
  assert.doesNotMatch(synthesized, /sk-|apiKey|token/i);

  await compatAndHp.checkCompatUpdates();
  assert.deepEqual(posts.slice(0, 2), ['/api/updates/hotpatch/check', '/api/updates/check']);
  assert.deepEqual(navCalls, [['view', 'maintenance'], ['section', 'hotpatch-panel']]);
  assert.equal(nodes['hp-apply'].hidden, false);
  assert.equal(nodes['hotpatch-banner'].hidden, false);
  assert.match(nodes['hotpatch-banner-text'].textContent, /hp-20261129/);
  assert.equal(nodes['nav-update-dot'].hidden, false);
  assert.equal(scopeTags.find(t => t.dataset.hpScope === 'providers').dataset.active, 'true');
  assert.equal(scopeTags.find(t => t.dataset.hpScope === 'translation').dataset.active, 'true');
  assert.equal(scopeTags.find(t => t.dataset.hpScope === 'compat').dataset.active, 'true');
  assert.equal(scopeTags.find(t => t.dataset.hpScope === 'frontend').dataset.active, 'false');
  assert.match(toasts.at(-1)[0], /发现兼容补丁包 hp-20261129/);

  // Hotpatch error state surfaces lastError.message cleanly while retaining apply retry button
  compatAndHp.renderHotpatch({
    hotpatch: {
      state: 'error',
      currentBundleVersion: '',
      available: { bundleVersion: 'hp-20261129', components: ['providers'] },
      canRollback: false,
      lastError: { stage: 'verify', code: 'signature_invalid', message: '热更包签名校验失败' },
    },
  });
  assert.equal(nodes['hp-dot'].dataset.tone, 'bad');
  assert.equal(nodes['hp-error'].hidden, false);
  assert.equal(nodes['hp-error'].textContent, '热更包签名校验失败');
  assert.equal(nodes['hp-apply'].hidden, false);
  assert.equal(nodes['hotpatch-banner'].hidden, true);

  // Hotpatch apply (no reloadUI) refreshes providers + state; rollback (reloadUI: true) distinguishes rollback wording and triggers reload
  await compatAndHp.hotpatchAction('apply');
  assert.equal(providersReloaded, 1);
  assert.equal(stateReloaded, 1);
  assert.equal(reloaded, false);
  assert.equal(nodes['hp-current'].textContent, 'hp-20261129');
  assert.equal(nodes['hp-rollback'].hidden, false);
  assert.equal(nodes['hp-apply'].hidden, true);
  assert.equal(nodes['nav-update-dot'].hidden, true);

  await compatAndHp.hotpatchAction('rollback');
  assert.equal(rollbackMidState.status, '正在恢复内置默认资源…');
  assert.equal(rollbackMidState.rollbackBtn, '正在恢复…');
  assert.equal(reloaded, true);
  assert.equal(nodes['hp-current'].textContent, '使用内置默认');
  assert.equal(nodes['hp-rollback'].hidden, true);

  // Verify real renderUpdates drives #nav-update-dot from backend hotpatch bundleVersion contract
  const navDot = { hidden: true };
  const realRenderUpdates = compileFixture('$', 'document', 'state', 'setDot', 'setText', 'fmtTime', `
    const credentialAuthPending = () => false;
    const scheduleUpdateFastPoll = () => {};
    const waitForUpdateReconnect = () => {};
    ${sourceFunction('fmtBytes')}
    ${sourceFunction('hotpatchCurrentVersion')}
    ${sourceFunction('hotpatchHasAvailable')}
    ${sourceFunction('normalizeUpdateSourceKind')}
    ${sourceFunction('updateSourceLabel')}
    ${sourceFunction('safeHttpUrl')}
    ${sourceFunction('updateStateSummary')}
    ${sourceFunction('renderUpdates')}
    return renderUpdates;
  `)((id) => (id === 'nav-update-dot' ? navDot : null), { activeElement: null }, { view: 'maintenance' }, () => {}, () => {}, () => '12:00:00');
  realRenderUpdates({
    updates: { currentVersion: '1.1.18', state: 'up_to_date' },
    hotpatch: { state: 'available', currentBundleVersion: '', available: { bundleVersion: 'hp-20261129' } },
  });
  assert.equal(navDot.hidden, false, 'real renderUpdates shows nav dot when hotpatch available.bundleVersion is new');
  realRenderUpdates({
    updates: { currentVersion: '1.1.18', state: 'up_to_date' },
    hotpatch: { state: 'applied', currentBundleVersion: 'hp-20261129', available: { bundleVersion: 'hp-20261129' } },
  });
  assert.equal(navDot.hidden, true, 'real renderUpdates hides nav dot once currentBundleVersion matches available.bundleVersion');

  // 4. Overview issue & Work card expose recover-integration
  const computeIssue = compileFixture(`
    const displayModelId = id => id;
    const applyState = () => ({ tone: 'ok', word: '已应用', note: '' });
    const budgetNotice = () => '';
    const budgetNoticeFrom = budgetNotice;
    const syncState = data => data._sync || { code: 'synced', tone: 'ok', word: '已同步', note: '' };
    const requestErrorText = () => '';

    ${sourceFunction('computeOverviewIssue')}
    return computeOverviewIssue;
  `)();
  const degradedIssue = computeIssue(state.data);
  assert.equal(degradedIssue.action.type, 'compat-check-updates');
  assert.equal(degradedIssue.secondaryAction.type, 'copy-compat-fingerprint');
  const recoverableIssue = computeIssue({ gateway: { state: 'running' }, _sync: { code: 'failed', tone: 'bad', word: '同步失败', note: '待恢复' } });
  assert.equal(recoverableIssue.actionLabel, '一键恢复连接');
  assert.equal(recoverableIssue.action.action, 'recover-integration');

  const workFoot = { hidden: true };
  const recoverBtn = { disabled: false, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } };
  const overviewEnv = makeOverviewStatusEnv();
  overviewEnv.state.data = {
    integrationMode: 'gateway',
    models: [{ id: 'conn/chat/m1' }],
    kimiProcess: { running: true },
    integration: { imported: false, desktop: { managed: false }, autoSync: { state: 'waiting_unmanaged', pending: true } },
  };
  const renderStatus = compileFixture('dom', 'state', `
    const ACTION_LABEL = { 'launch-kimi': '启动 Kimi Work', 'open-work': '打开 Kimi Work', 'restart-kimi': '重启 Kimi', 'recover-integration': '一键恢复连接' };
    const setDot = () => {};
    const setText = () => {};
    const setHidden = (el, h) => { if (el) el.hidden = Boolean(h); };
    const isInFlight = op => op?.state === 'running';
    const OVERVIEW_NAV_ACTIONS = new Set(['restart-kimi', 'open-models', 'open-connection', 'connect-kimi', 'recover-integration']);
    const OVERVIEW_LAUNCH_LABELS = { 'launch-kimi': '启动 Kimi Work', 'open-work': '打开 Kimi Work' };

    ${sourceFunction('autoSyncOf')}
    ${sourceFunction('syncNeedsImport')}
    ${sourceFunction('overviewState')}
    ${sourceFunction('overviewLaunchAction')}
    ${sourceFunction('overviewLaunchLabel')}
    ${sourceFunction('renderOverviewStatus')}
    return renderOverviewStatus;
  `)({ overviewWorkFoot: workFoot, overviewRecoverBtn: recoverBtn, onboardLaunch: { dataset: {}, setAttribute() {} }, onboardRetryApply: {} }, overviewEnv.state);
  renderStatus(overviewEnv.state.data);
  assert.equal(workFoot.hidden, false, 'recoverable unmanaged state reveals recover-integration button on Work card');
  renderStatus({
    integrationMode: 'gateway',
    models: [{ id: 'conn/chat/m1' }],
    kimiProcess: { running: true },
    integration: { imported: true, applied: true, adopted: true, desktop: { managed: true }, autoSync: { state: 'synced' } },
  });
  assert.equal(workFoot.hidden, true, 'ready state hides recover-integration button on Work card');
});


test('stored settings routes migrate once and respect a newer session view', async () => {
  for (const tab of ['extensions', 'tools', 'translation']) {
    const saved = new Map([['kwg.panel.view', 'settings'], ['kwg.panel.subtabs', JSON.stringify({ maintenance: tab })]]);
    const session = new Map();
    const storage = map => ({ getItem: name => map.get(name) ?? null, setItem: (name, value) => map.set(name, value) });
    const bridge = () => ({ localStorage: storage(saved), sessionStorage: storage(session) });
    const { core } = await bootPanel(bridge);
    assert.equal(core.state.view, 'enhancements');
    assert.equal(core.state.subtabs.maintenance, 'connection');
    session.set('kwg.panel.view', 'sessions');
    assert.equal((await bootPanel(bridge)).core.state.view, 'conversations');
  }
});

test('resetting to the system proxy survives provider validation and probing', () => {
  const saved = { id: 'example', name: 'Example', baseURL: 'https://provider.invalid/v1', apiKeySet: true, protocols: ['responses', 'chat'], proxyPolicy: 'direct' };
  const { errors, value } = form.validateConnectionDraft({ ...saved, proxyPolicy: 'system' }, [saved], [], { originalId: saved.id });
  assert.deepEqual(errors, []);
  assert.equal(value.proxyPolicy, 'system');
  assert.equal(form.buildProbeBody(value, saved, []).body.proxyPolicy, 'system');
});

test('gateway import failure reasons translate cleanly and surface in the diagnostics modal', () => {
  const reasonText = makeReasonText();
  const codes = [
    'native_import_byok_route_identity_changed',
    'native_import_byok-route-identity-changed',
    'native_import_byok_discovery_unreachable',
    'native_import_byok_incomplete_catalog',
    'native_import_byok_source_stale',
    'native_import_byok_store_unavailable',
    'native_import_byok_save_failed',
    'native_import_catalog_unconfirmed',
    'native_import_foreign_url',
    'native_import_route_selection_required',
  ];
  for (const code of codes) {
    const text = reasonText(code);
    assert.notEqual(text, code, code + ' must be translated');
    assert.match(text, /[\u4e00-\u9fff]/, code + ' must resolve to Chinese');
    assert.doesNotMatch(text, /native_import|byok/, code + ' must not leak raw code');
  }
  assert.equal(
    reasonText('native_import_byok-route-identity-changed'),
    reasonText('native_import_byok_route_identity_changed'),
  );

  const diagModalStart = htmlSource.indexOf('id="diagnostics-modal"');
  const diagModalSlice = htmlSource.slice(diagModalStart, diagModalStart + 3500);
  for (const id of ['id="fact-sync-dot"', 'id="fact-sync"', 'id="fact-sync-sub"']) {
    assert.ok(diagModalSlice.includes(id), 'diagnostics modal must include ' + id);
  }

  const factSyncDot = { dataset: {} };
  const factSync = { textContent: '' };
  const factSyncSub = { textContent: '' };
  const renderSyncFact = compileFixture('dom', 'reasonText', `
    const ACTION_LABEL = { 'connect-kimi': '重新同步模型', 'recover-integration': '一键恢复连接', 'auto-sync': '自动同步模型' };
    const ACTION_STAGE_LABEL = { 'import-models': '同步并确认第三方模型' };
    const ACTION_STATE = { 'waiting-login': '等待登录 Kimi', 'waiting-work': '等待 Kimi Work 就绪' };
    const fmtCount = n => String(n);
    const setDot = (el, tone) => { if (el) el.dataset.tone = tone; };
    const setText = (el, v) => { if (el) el.textContent = v; };
    ${sourceFunction('savedIntegrationMode')}
    ${sourceFunction('directModeOf')}
    ${sourceFunction('directImportComplete')}
    ${sourceFunction('nativeRestartReceipt')}
    ${sourceFunction('directRestartRequired')}
    ${sourceFunction('operationNote')}
    ${sourceFunction('renderSyncDiagnosticFact')}
    return { renderSyncDiagnosticFact, operationNote };
  `)({ factSyncDot, factSync, factSyncSub }, reasonText);

  renderSyncFact.renderSyncDiagnosticFact({
    operation: {
      action: 'recover-integration',
      state: 'failed',
      stage: 'import-models',
      reason: 'operation_failed',
      result: { reason: 'native_import_byok_route_identity_changed' },
    },
    integration: { applied: false, nativeImport: { ok: false, state: 'failed', reason: 'native_import_byok_route_identity_changed' } },
  });
  assert.equal(factSyncDot.dataset.tone, 'bad');
  assert.match(factSync.textContent, /一键恢复连接.*未完成/);
  assert.match(factSyncSub.textContent, /停在「同步并确认第三方模型」/);
  assert.match(factSyncSub.textContent, /上次连接使用/);

  /* Even after check-compatibility replaces data.operation, failed nativeImport stays visible. */
  renderSyncFact.renderSyncDiagnosticFact({
    operation: { action: 'check-compatibility', state: 'done' },
    integration: { applied: false, nativeImport: { ok: false, state: 'failed', reason: 'native_import_byok_route_identity_changed' } },
  });
  assert.equal(factSyncDot.dataset.tone, 'bad');
  assert.equal(factSync.textContent, '最近同步未完成');
  assert.match(factSyncSub.textContent, /上次连接使用/);

  /* contract-changed and account-changed receipts must not be masked by an older applied=true snapshot. */
  renderSyncFact.renderSyncDiagnosticFact({
    operation: { action: 'check-compatibility', state: 'done' },
    integration: { applied: true, adopted: true, nativeImport: { ok: false, state: 'contract-changed', reason: 'native_bridge_contract_changed' } },
  });
  assert.equal(factSyncDot.dataset.tone, 'bad');
  assert.equal(factSync.textContent, '模型接口已变化');
  assert.match(factSyncSub.textContent, /页面接口已更新/);

  renderSyncFact.renderSyncDiagnosticFact({
    operation: { action: 'check-compatibility', state: 'done' },
    integration: { applied: true, adopted: true, nativeImport: { ok: false, state: 'account-changed', reason: 'native_import_account_changed' } },
  });
  assert.equal(factSyncDot.dataset.tone, 'warn');
  assert.equal(factSync.textContent, '当前账号待同步');
  assert.match(factSyncSub.textContent, /切换了登录账号/);

  /* Written config awaiting restart (requires-restart or managed adopted=false) must warn instead of claiming active sync. */
  renderSyncFact.renderSyncDiagnosticFact({
    operation: { action: 'connect-kimi', state: 'requires-restart' },
    integration: {
      applied: true,
      adopted: false,
      desktop: { managed: true },
      nativeImport: { ok: true, state: 'requires-restart', requiresRestart: true },
    },
  });
  assert.equal(factSyncDot.dataset.tone, 'warn');
  assert.equal(factSync.textContent, '配置已写入，待重启生效');

  renderSyncFact.renderSyncDiagnosticFact({
    operation: { action: 'connect-kimi', state: 'prepared' },
    integration: { applied: true, adopted: true, desktop: { managed: true }, readback: { models: 3 } },
  });
  assert.equal(factSyncDot.dataset.tone, 'ok');
  assert.equal(factSync.textContent, '已同步生效');
  assert.match(factSyncSub.textContent, /3 个模型/);

  /* Unmanaged Kimi with applied=true preserves existing healthy semantics (no false restart alarm). */
  renderSyncFact.renderSyncDiagnosticFact({
    operation: { action: 'check-compatibility', state: 'done' },
    integration: { applied: true, adopted: false, desktop: { managed: false }, readback: { models: 2 } },
  });
  assert.equal(factSyncDot.dataset.tone, 'ok');
  assert.equal(factSync.textContent, '已同步生效');

  assert.match(
    renderSyncFact.operationNote({
      action: 'connect-kimi',
      state: 'failed',
      reason: 'operation_failed',
      result: { reason: 'native_import_byok_route_identity_changed' },
    }),
    /上次连接使用/,
  );
});

test('panel rendering obeys the self-only style and script policy', () => {
  const files = ['./app-enhancements.js', './whats-new.js', './usage.js', './plus.js'];
  const panel = [source, htmlSource, growthSource, ...files.map(file => readFileSync(new URL(file, import.meta.url), 'utf8'))];
  for (const text of panel) {
    assert.equal(/\s(?:style|onclick)\s*=|\.style\s*[.=[]|\.setAttribute\(\s*['"](?:style|onclick)['"]/i.exec(text)?.[0], undefined);
  }
});
