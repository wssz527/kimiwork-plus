import { $, API, ApiError, CONFIG_STATE, CONNECTION_ID_PATTERN, actionUUID, catalogModelLabel, clearKey, dom, fmtCount, fmtMs, fmtTokens, iconUse, isInputActive, renderErrorList, request, scrollMainToElement, setConnErrors, setDot, setHidden, setSubtab, setText, shortRev, showGate, showToast, state, syncSelectOptions } from './app-core.js';
import { closeEditor, connectionRowsOf, connectionsAvailable, connectionsChanged, editorDirty, routeIdFor } from './app-models.js';
import { isInFlight, renderActions, renderOverviewStatus, syncState } from './app-overview.js';
import { adoptState, clearOnboardSaveErrors, handleSaveFailure, loadState, renderAll, setView, stopPolling } from './app.js';
import {
  CONNECTION_ID_HINT, ONBOARD_QUICK_CHIPS, allowsOptionalApiKey, buildOnboardModelRecord,
  buildProbeBody, connectionProtocol, connectionProtocolText, createCustomModelRow,
  discoveryReasonText, enrichCatalogRow, findProviderPreset, inferModelDefaults as inferDefaultsFromProviders,
  isAnthropicPreset, mergeOnboardModels, normalizeBaseURL, positiveInteger, presetMatchesFilter,
  presetMetadataSource, presetModelsOf, presetSupportsOptionalApiKey, presetsSuggestedId,
  preserveOnboardModelNames, previousOnboardModel, probeAndMergeCatalog, protocolLabel, protocolList, providerPresetGroup,
  providerPresetGroups as buildPresetGroups, providerPresetsOf, renderProbeNote,
  resolvePresetProtocol, savedOnboardModelRow, staleSuggested, syncGroupedPresetOptions as syncGroupedPresets,
  uniqueConnectionId, upstreamReasonText, validateConnectionDraft, validateCustomModelId,
} from './connection-form.js';
import {
  buildConnectionPickerPanel, filterCatalogRows, reconcileKeyedChildren,
  renderOnboardModelsList, syncConnectionPickerPanel,
} from './model-picker.js';
import { el, isComposingEnter, sectionChanged } from './ui-primitives.js';

let imeGuardBound = false;
let applyingOnboardPreset = false;

function ensureImeEnterGuard() {
  if (imeGuardBound || typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
  imeGuardBound = true;
  document.addEventListener('keydown', (event) => {
    if (event.key !== 'Enter' || !isComposingEnter(event)) return;
    const target = event.target;
    if (target && (target === dom.onboardCustomModelId || target.dataset?.connPickerCustomInput !== undefined)) {
      event.stopPropagation();
    }
  }, true);
}

/* ---------- 预设与状态绑定适配 ---------- */

const providerPresets = () => providerPresetsOf(state.providers);
const providerPreset = (id) => findProviderPreset(state.providers, id);
const providerPresetGroups = (filter = '') => buildPresetGroups(providerPresets(), filter);
const syncGroupedPresetOptions = (select, current, opts = {}) => syncGroupedPresets(select, providerPresets(), current, opts);
const presetOnboardModels = (presetId) => presetModelsOf(state.providers, presetId);
const inferModelDefaults = (upstreamModelId, presetId = '') => inferDefaultsFromProviders(state.providers, upstreamModelId, presetId);
const configInfo = (data) => CONFIG_STATE[data?.configuration?.state] || { tone: 'neutral', word: '未知', note: '' };
const configReady = (data) => Boolean(data?.configuration?.state === 'ready');

function formatApiErrorWithModels(error, fallback) {
  const base = (error && error.message) || fallback || '操作未完成，请稍后重试。';
  const models = Array.isArray(error?.models) ? error.models.filter(Boolean) : [];
  if (!models.length) return base;
  const summary = models.map((id) => catalogModelLabel(state.data, id)).join('、');
  return base.includes(summary) ? base : base + '（关联模型：' + summary + '）';
}

/* ---------- 连接草稿与协议同步 ---------- */

function connectionDraftRow(row) {
  return {
    id: row.id || '',
    name: row.name || row.id || '',
    providerPresetId: typeof row.providerPresetId === 'string' ? row.providerPresetId : '',
    baseURL: row.baseURL || '',
    apiKeyEnv: row.apiKeyEnv || '',
    protocols: Array.isArray(row.protocols) ? row.protocols.slice() : null,
    proxyPolicy: ['direct', 'proxy'].includes(row.proxyPolicy) ? row.proxyPolicy : '',
    legacy: Boolean(row.legacy),
    modelCount: Number.isInteger(row.modelCount) ? row.modelCount : null,
    apiKeySet: row.apiKeySet === true,
    ...(row.accountLogin ? { accountLogin: true } : {}),
    credentialError: typeof row.credentialError === 'string' ? row.credentialError : '',
    apiKey: '',
    secretSet: false,
  };
}

function connectionDraftFrom(data) {
  const rows = connectionRowsOf(data);
  return rows ? rows.map(connectionDraftRow) : null;
}

function draftConnection(connectionId) {
  const id = String(connectionId || '').trim();
  if (!id) return null;
  const fromDraft = (Array.isArray(state.conns?.draft) ? state.conns.draft : []).find((r) => r && !r.legacy && r.id === id);
  return fromDraft || (connectionRowsOf(state.data) || []).find((r) => r && !r.legacy && r.id === id) || null;
}

function draftConnectionProtocol(connectionId) {
  const id = String(connectionId || '').trim();
  if (!id) return null;
  const proto = connectionProtocol(draftConnection(id));
  if (proto) return proto;
  const onboardId = String(dom.onboardId?.value || '').trim();
  if (onboardId && onboardId === id && state.onboard?.protocolTouched) {
    return state.onboard.protocol === 'chat' || state.onboard.protocol === 'responses' ? state.onboard.protocol : null;
  }
  return null;
}

function connectionDefaultUpstreamProtocol(connectionId) {
  const id = String(connectionId || '').trim();
  if (!id) return '';
  const conn = draftConnection(id);
  if (conn && (conn.upstreamProtocol === 'anthropic' || isAnthropicPreset(providerPreset(conn.providerPresetId)))) return 'anthropic';
  const sameConn = (Array.isArray(state.data?.models) ? state.data.models : []).filter((m) => m && m.connectionId === id);
  if (sameConn.length) {
    return sameConn.every((m) => m.upstreamProtocol === 'anthropic') ? 'anthropic' : '';
  }
  if (state.connUpstreamProtocols?.[id] === 'anthropic') return 'anthropic';
  return '';
}

function cacheConnectionCatalog(connectionId, baseURL, { models = [], checkedAt = null, fallback = false, detectedProtocol = null, detectedUpstreamProtocol = '' } = {}) {
  if (!connectionId || !Array.isArray(models) || !models.length) return;
  if (!state.connCatalogCache) state.connCatalogCache = {};
  state.connCatalogCache[connectionId] = {
    baseURL: String(baseURL || '').trim(),
    models: models.map((row) => ({ ...row })),
    checkedAt: checkedAt || new Date().toISOString(),
    fallback: Boolean(fallback),
    detectedProtocol: detectedProtocol || null,
    detectedUpstreamProtocol: detectedUpstreamProtocol || '',
  };
}

function invalidateConnectionCatalogCache(connectionId) {
  if (connectionId && state.connCatalogCache) delete state.connCatalogCache[connectionId];
}

function syncOnboardProtocolToDraft(protocol) {
  const id = String(dom.onboardId?.value || '').trim();
  if (!id || !Array.isArray(state.conns?.draft)) return;
  const idx = state.conns.draft.findIndex((r) => r && !r.legacy && r.id === id);
  if (idx < 0) return;
  const next = state.conns.draft.slice();
  next[idx] = { ...next[idx], protocols: protocol === 'chat' || protocol === 'responses' ? [protocol] : [] };
  state.conns.draft = next;
}

function connectionsSignature(rows) {
  if (!Array.isArray(rows)) return '';
  return JSON.stringify(rows.map((r) => [r.legacy ? 'legacy' : 'named', r.id, r.name,
    r.providerPresetId || '', r.baseURL, r.apiKeyEnv || '',
    (r.protocols || []).slice().sort().join(','), r.proxyPolicy || '', r.credentialError || '', r.apiKey ? 'with-key' : '']));
}

const savedConnectionsSignature = (data) => connectionsSignature(connectionDraftFrom(data));
const connectionsDirty = () => connectionsSignature(state.conns.draft || []) !== state.conns.base;

function connectionPayload(rows) {
  return (rows || []).filter((r) => !r.legacy).map((r) => {
    const proto = connectionProtocol(r);
    const proxyPolicy = ['system', 'direct', 'proxy'].includes(r.proxyPolicy) ? r.proxyPolicy : '';
    return {
      id: r.id, name: r.name, ...(r.providerPresetId ? { providerPresetId: r.providerPresetId } : {}),
      baseURL: r.baseURL, ...(r.apiKeyEnv ? { apiKeyEnv: r.apiKeyEnv } : {}),
      ...(proto ? { protocols: [proto] } : {}),
      ...(proxyPolicy ? { proxyPolicy } : {}),
      ...(r.apiKey ? { apiKey: r.apiKey } : {}),
    };
  });
}

function syncSavedConnectionsState(nextState) {
  adoptState(nextState, { external: true });
  state.lastSync = Date.now();
  state.conns.base = savedConnectionsSignature(state.data);
  state.conns.baseRevision = state.data.revision ?? null;
  state.conns.baseEntity = connectionDraftFrom(state.data);
  state.conns.draft = connectionDraftFrom(state.data);
  state.conns.dirty = false;
}

/* ---------- 连接编辑器 ---------- */

function openConnectionEditor(row) {
  state.composing = false;
  const upstream = row && !row.legacy ? connectionDefaultUpstreamProtocol(row.id) : '';
  const singleProto = row ? connectionProtocol(row) : null;
  state.conns.editing = {
    originalId: row && !row.legacy ? row.id : null,
    baseRevision: state.conns.baseRevision ?? state.data?.revision ?? null,
    baseRow: row ? connectionDraftRow(row) : null,
    draft: row
      ? { ...connectionDraftRow(row), apiKey: '', secretSet: row.apiKeySet === true, upstreamProtocol: upstream }
      : { id: '', name: '', providerPresetId: '', baseURL: '', apiKeyEnv: '', protocols: null, proxyPolicy: '', upstreamProtocol: '', legacy: false, modelCount: null, apiKeySet: false, credentialError: '', apiKey: '', secretSet: false },
    protocolMode: row ? (upstream === 'anthropic' ? 'anthropic' : (singleProto || '')) : 'auto',
    probeResult: null, discoveredCount: 0, keyEdited: false, errors: [],
  };
  if (dom.providerModal) {
    state.providerModal = { open: true, connectionId: row && !row.legacy ? row.id : null, tab: 'settings' };
  }
  if (dom.ceAdvanced) dom.ceAdvanced.open = !row || !row.providerPresetId;
  renderConnections();
  renderConnectionEditor({ force: true });
  if (typeof renderProviderModal === 'function') renderProviderModal();
  dom.cePreset?.focus?.();
}

function closeConnectionEditor() {
  state.composing = false;
  state.conns.editing = null;
  if (state.providerModal?.tab === 'settings') {
    state.providerModal = { open: false, connectionId: null, tab: 'models' };
  }
  if (state.data) { state.conns.draft = connectionDraftFrom(state.data); state.conns.dirty = false; }
  setConnErrors([]);
  renderProbeNote(dom.ceProbeResult, null);
  setHidden(dom.ceGotoModelsRow, true);
  renderConnections();
  if (typeof renderProviderModal === 'function') renderProviderModal();
}

function connEditorDirty() {
  const editing = state.conns.editing;
  if (!editing) return false;
  readConnectionEditor();
  if (!editing.baseRow) return Boolean(editing.draft.name || editing.draft.baseURL || editing.draft.apiKey);
  if (String(editing.draft.apiKey || '').trim()) return true;
  if ((editing.draft.name || '') !== (editing.baseRow.name || '')) return true;
  if ((editing.draft.baseURL || '') !== (editing.baseRow.baseURL || '')) return true;
  if ((editing.draft.providerPresetId || '') !== (editing.baseRow.providerPresetId || '')) return true;
  if ((editing.draft.proxyPolicy || 'system') !== (editing.baseRow.proxyPolicy || 'system')) return true;
  const curProto = connectionProtocol(editing.draft) || '';
  const baseProto = connectionProtocol(editing.baseRow) || '';
  if (curProto !== baseProto) return true;
  const baseUp = connectionDefaultUpstreamProtocol(editing.originalId);
  if ((editing.draft.upstreamProtocol || '') !== (baseUp || '')) return true;
  return false;
}

function readConnectionEditor() {
  const editing = state.conns.editing;
  if (!editing) return;
  editing.draft.name = dom.ceName ? dom.ceName.value : editing.draft.name;
  if (editing.originalId === null && dom.ceId) editing.draft.id = dom.ceId.value;
  const rawPreset = dom.cePreset ? dom.cePreset.value : editing.draft.providerPresetId;
  editing.draft.providerPresetId = rawPreset === 'custom' ? '' : rawPreset;
  editing.draft.baseURL = dom.ceBase ? dom.ceBase.value : editing.draft.baseURL;
  editing.draft.apiKey = dom.ceKey ? dom.ceKey.value : editing.draft.apiKey;
  if (dom.ceProxyPolicy) {
    const rawPolicy = dom.ceProxyPolicy.value;
    editing.draft.proxyPolicy = ['direct', 'proxy'].includes(rawPolicy) ? rawPolicy : 'system';
  }
  if (dom.ceAnthropic?.checked) { editing.protocolMode = 'anthropic'; editing.draft.protocols = ['chat']; editing.draft.upstreamProtocol = 'anthropic'; }
  else if (dom.ceChat?.checked) { editing.protocolMode = 'chat'; editing.draft.protocols = ['chat']; editing.draft.upstreamProtocol = ''; }
  else if (dom.ceResponses?.checked) { editing.protocolMode = 'responses'; editing.draft.protocols = ['responses']; editing.draft.upstreamProtocol = ''; }
  else if (dom.ceProtoAuto?.checked) { editing.protocolMode = 'auto'; editing.draft.upstreamProtocol = ''; }
  else if ((!Array.isArray(editing.draft.protocols) || editing.draft.protocols.length < 2) && !editing.originalId) editing.draft.protocols = [];
  if (editing.originalId === null && !String(editing.draft.id || '').trim() && String(editing.draft.name || '').trim()) {
    editing.draft.id = uniqueConnectionId(providerPreset(editing.draft.providerPresetId), state.conns.draft || [], editing.draft.name);
    if (dom.ceId && !isInputActive(dom.ceId)) dom.ceId.value = editing.draft.id;
  }
  if (editing.draft.apiKey) editing.draft.secretSet = true;
}

function applyConnectionEditor() {
  const editing = state.conns.editing;
  if (!editing) return;
  readConnectionEditor();
  const rows = state.conns.draft || [];
  if (editing.baseRow && editing.baseRevision !== (state.data?.revision ?? null)) {
    const live = (connectionRowsOf(state.data) || []).find((r) => r.id === editing.originalId);
    if (!live || connectionsSignature([live]) !== connectionsSignature([editing.baseRow])) {
      editing.errors = ['这条服务商配置刚刚被其他地方修改过，你的输入已保留。请取消后重新打开再核对。'];
      renderConnections();
      showToast(editing.errors[0], 'error');
      return;
    }
  }
  const { errors, value } = validateConnectionDraft(editing.draft, rows, state.providers, { originalId: editing.originalId });
  editing.errors = errors;
  if (errors.length) {
    renderConnections();
    showToast(errors[0], 'error');
    return;
  }
  const next = rows.slice();
  const idx = editing.originalId ? next.findIndex((r) => !r.legacy && r.id === editing.originalId) : -1;
  const stored = {
    ...value,
    upstreamProtocol: editing.draft.upstreamProtocol === 'anthropic' ? 'anthropic' : '',
    modelCount: idx >= 0 ? next[idx].modelCount : 0,
    apiKeySet: idx >= 0 ? next[idx].apiKeySet : false,
    credentialError: value.apiKey ? '' : (idx >= 0 ? (next[idx].credentialError || '') : ''),
    secretSet: Boolean(value.apiKey) || (idx >= 0 && next[idx].secretSet),
  };
  if (idx >= 0) next[idx] = stored; else next.push(stored);
  state.conns.draft = next;
  if (editing.baseRow && editing.baseRow.baseURL !== stored.baseURL && typeof invalidateConnectionCatalogCache === 'function') {
    invalidateConnectionCatalogCache(stored.id);
  }
  if (!state.connUpstreamProtocols) state.connUpstreamProtocols = {};
  if (stored.upstreamProtocol === 'anthropic') state.connUpstreamProtocols[stored.id] = 'anthropic';
  else delete state.connUpstreamProtocols[stored.id];

  if (String(dom.onboardId?.value || '').trim() === stored.id) {
    const proto = connectionProtocol(stored);
    Object.assign(state.onboard, {
      protocol: proto, upstreamProtocol: stored.upstreamProtocol || '',
      protocolMode: stored.upstreamProtocol === 'anthropic' ? 'anthropic' : (proto || 'auto'),
      protocolTouched: Boolean(proto),
    });
  }
  state.conns.editing = null;
  renderProbeNote(dom.ceProbeResult, null);
  renderConnections();
}

function applyProviderPreset(presetId) {
  const editing = state.conns.editing;
  if (!editing) return;
  editing.probeResult = null;
  const normalizedId = presetId === 'custom' ? '' : presetId;
  const prevPreset = providerPreset(editing.draft.providerPresetId);
  const preset = normalizedId ? providerPreset(normalizedId) : null;
  if (!preset) {
    editing.draft.providerPresetId = '';
    if (!editing.originalId) {
      if (staleSuggested(editing.draft.baseURL, [prevPreset?.baseURL || ''])) editing.draft.baseURL = '';
      if (staleSuggested(editing.draft.name, [prevPreset?.name || ''])) editing.draft.name = '';
      if (staleSuggested(editing.draft.id, [prevPreset ? presetsSuggestedId(prevPreset) : ''])) editing.draft.id = '';
      editing.draft.protocols = [];
      editing.draft.upstreamProtocol = '';
      editing.protocolMode = 'auto';
    }
    if (dom.ceAdvanced) dom.ceAdvanced.open = true;
    renderConnections();
    renderConnectionEditor({ force: true });
    if (!editing.originalId) dom.ceBase?.focus?.();
    return;
  }
  editing.draft.providerPresetId = preset.id;
  editing.draft.apiKey = '';
  editing.draft.secretSet = Boolean(editing.baseRow?.apiKeySet);
  editing.keyEdited = false;
  editing.draft.baseURL = typeof preset.baseURL === 'string' ? preset.baseURL : editing.draft.baseURL;
  const resolved = resolvePresetProtocol(preset, connectionProtocol(editing.draft));
  editing.draft.protocols = resolved.protocols;
  editing.draft.upstreamProtocol = resolved.upstreamProtocol;
  editing.protocolMode = resolved.protocolMode;
  if (staleSuggested(editing.draft.name, [prevPreset?.name || ''])) editing.draft.name = preset.name || '';
  if (editing.originalId === null && staleSuggested(editing.draft.id, [prevPreset ? presetsSuggestedId(prevPreset) : ''])) {
    editing.draft.id = uniqueConnectionId(preset, state.conns.draft || [], preset.name);
  }
  if (dom.ceAdvanced) dom.ceAdvanced.open = false;
  if (dom.ceBase) dom.ceBase.value = editing.draft.baseURL;
  if (dom.ceKey) dom.ceKey.value = '';
  if (dom.ceId && editing.originalId === null) dom.ceId.value = editing.draft.id;
  if (dom.ceName) dom.ceName.value = editing.draft.name;
  renderConnections();
  renderConnectionEditor({ force: true });
}

async function discoverConnectionEditorModels() {
  const editing = state.conns.editing;
  if (!editing || !state.data || editing.discovering) return null;
  readConnectionEditor();
  const saved = editing.originalId ? (connectionRowsOf(state.data) || []).find((r) => !r.legacy && r.id === editing.originalId) || null : null;
  const target = buildProbeBody(editing.draft, saved, state.providers, { protocolMode: editing.protocolMode || connectionProtocol(editing.draft) || 'auto' });
  if (target.error) { showToast(target.error, 'error'); return null; }
  editing.discovering = true;
  editing.probeResult = null;
  editing.discoveredCount = 0;
  renderConnectionEditor();
  try {
    const out = await probeAndMergeCatalog({
      requestFn: request, apiProbe: API.connectionsProbe, body: target.body,
      presetId: editing.draft.providerPresetId, providers: state.providers, connection: saved,
      savedModels: state.data.models, connectionId: editing.draft.id, sameEndpoint: target.sameEndpoint,
      protocolMode: editing.protocolMode || 'auto', allowPresetFallback: false,
    });
    if (state.conns.editing !== editing) return null;
    editing.probeResult = out.probeResult;
    if (out.ok) {
      if (out.detectedProtocol) editing.draft.protocols = [out.detectedProtocol];
      else if (out.isAnthropic) editing.draft.protocols = ['chat'];
      if (out.isAnthropic) {
        editing.draft.upstreamProtocol = 'anthropic';
        editing.protocolMode = 'anthropic';
        if (editing.draft.id) { if (!state.connUpstreamProtocols) state.connUpstreamProtocols = {}; state.connUpstreamProtocols[editing.draft.id] = 'anthropic'; }
      } else if (out.detectedProtocol) {
        editing.draft.upstreamProtocol = '';
        editing.protocolMode = out.detectedProtocol;
        if (editing.draft.id && state.connUpstreamProtocols) delete state.connUpstreamProtocols[editing.draft.id];
      }
      if (editing.draft.id && out.models.length) {
        if (typeof cacheConnectionCatalog === 'function') {
          cacheConnectionCatalog(editing.draft.id, target.normalizedBaseURL || editing.draft.baseURL, {
            models: out.models, checkedAt: out.checkedAt, fallback: out.usedFallback,
            detectedProtocol: out.detectedProtocol, detectedUpstreamProtocol: out.effectiveUpstream,
          });
        }
        editing.discoveredCount = out.models.length;
      }
      const count = Array.isArray(out.res?.catalog?.models) ? out.res.catalog.models.length : out.res?.catalog?.modelCount;
      showToast((out.message || '连接测试通过') + (Number.isInteger(count) && count > 0 ? '，获取到 ' + fmtCount(count) + ' 个模型。' : '。'), 'ok');
    } else {
      showToast(out.message || '连接测试未通过，请检查地址与 API Key。', 'error');
    }
    return out.res;
  } finally {
    if (state.conns.editing === editing) { editing.discovering = false; renderConnectionEditor(); }
  }
}

/* ---------- 三步接入向导 ---------- */

const onboardBusy = () => Boolean(state.onboard && (state.onboard.busy || state.onboard.saving));
const onboardProtocol = () => (state.onboard?.protocol === 'chat' || state.onboard?.protocol === 'responses' ? state.onboard.protocol : null);
const savedOnboardTarget = () => (connectionRowsOf(state.data) || []).find((r) => !r.legacy) || null;
const savedOnboardRow = (id) => (id ? (connectionRowsOf(state.data) || []).find((r) => r && !r.legacy && r.id === id) || null : null);
const onboardModelRows = () => (Array.isArray(state.onboard?.discovery?.models) ? state.onboard.discovery.models : []);
const selectedOnboardModels = () => onboardModelRows().filter((r) => r && r.selected === true);
const filteredOnboardModels = () => filterCatalogRows(onboardModelRows(), state.onboard.query);
const onboardRowKey = (row) => (row ? (row.key || row.id || row.upstreamModelId || '') : '');
const onboardRowByKey = (key) => onboardModelRows().find((e) => onboardRowKey(e) === key) || null;
const markOnboardEdited = () => { state.onboard.touched = true; clearOnboardSaveErrors(); };

function onboardEditingText() {
  const active = typeof document !== 'undefined' ? document.activeElement : null;
  return Boolean(active && dom.onboardModels?.contains?.(active) && (active.dataset?.onboardName || active.dataset?.onboardBudget));
}

function onboardConnectionValues() {
  const rawPreset = String(dom.onboardPreset ? dom.onboardPreset.value : '');
  const providerPresetId = rawPreset === 'custom' ? '' : rawPreset;
  const preset = providerPreset(providerPresetId);
  const baseURL = String(dom.onboardBase ? dom.onboardBase.value : '').trim();
  const rawName = String(dom.onboardName ? dom.onboardName.value : '').trim();
  const name = rawName || (preset ? (preset.name || preset.id || '') : '');
  let id = String(dom.onboardId ? dom.onboardId.value : '').trim();
  if (!id) {
    const rows = state.conns?.draft || connectionRowsOf(state.data) || [];
    if (preset) id = uniqueConnectionId(preset, rows, name);
    else if (name || baseURL) {
      let host = '';
      if (baseURL) { try { host = new URL(baseURL).hostname; } catch { host = ''; } }
      const ascii = name.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^[^a-z0-9]+|[^a-z0-9]+$/g, '');
      id = uniqueConnectionId(null, rows, ascii || host || 'custom');
    }
  }
  return {
    id, name, baseURL, apiKey: String(dom.onboardKey ? dom.onboardKey.value : ''), providerPresetId,
    optionalApiKey: allowsOptionalApiKey(preset, baseURL, state.providers),
    requiresGateway: Boolean(preset?.requiresGateway === true),
    protocol: onboardProtocol(),
    protocolMode: state.onboard?.protocolMode || onboardProtocol() || 'auto',
    upstreamProtocol: state.onboard?.upstreamProtocol === 'anthropic' || isAnthropicPreset(preset) ? 'anthropic' : '',
  };
}

function onboardEndpointKey() {
  const v = onboardConnectionValues();
  const base = normalizeBaseURL(v.baseURL);
  return JSON.stringify([base.value || v.baseURL, v.providerPresetId || null]);
}

function loginProvider(values) {
  const id = values.providerPresetId;
  const name = id === 'opendesign' ? 'Open Design' : ['opencode-go', 'opencode-zen'].includes(id) ? 'OpenCode' : '';
  return name && normalizeBaseURL(values.baseURL).value === providerPreset(id)?.baseURL ? name : '';
}

function renderOnboardLogin(values, busy) {
  const button = $('ob-login');
  if (!button) return;
  const login = state.onboard.login;
  const provider = loginProvider(values);
  const status = $('ob-login-status');
  setHidden(button, !provider);
  setHidden(dom.onboardKey, Boolean(login));
  setHidden(status, !login);
  setText(status, !login ? '' : login.ready ? provider + ' 已登录' : login.code ? '授权码 ' + login.code : login.loginId ? '等待授权…' : '正在打开浏览器…');
  if (!provider) {
    if (['opencode-go', 'opencode-zen', 'opendesign'].includes(values.providerPresetId)) {
      setText(dom.onboardKeyHint, '自定义地址请填写 API Key。');
    }
    return;
  }
  button.disabled = busy || !configReady(state.data);
  setText(button, login ? (login.ready ? '改用 API Key' : '取消登录') : '登录 ' + provider);
  setText(dom.onboardKeyLabel, '第二步：账号登录或填写 API Key');
  const hint = login?.code ? '请在浏览器中核对授权码并确认。' : '请在浏览器中确认登录。';
  setText(dom.onboardKeyHint, !login ? '登录后自动获取模型，也可直接填写 API Key。' : login.ready ? '登录信息加密保存在本机。可在「用量」查看额度。' : hint);
}

function discardProviderLogin(loginId) {
  if (loginId) void request(API.providerLogin, { method: 'POST', body: { action: 'cancel', loginId } }).catch(() => {});
}

function cancelOnboardLogin() {
  const login = state.onboard?.login;
  if (!login) return;
  state.onboard.login = null;
  state.onboard.busy = false;
  clearTimeout(login.timer);
  discardProviderLogin(login.loginId);
  setText(dom.onboardDiscoverState, '可重新登录或填写 API Key 后加载模型。');
}

async function advanceOnboardLogin(login) {
  if (state.onboard.login !== login) return;
  try {
    const body = login.loginId ? { action: 'poll', loginId: login.loginId } : { action: 'start', presetId: login.presetId, connectionId: login.connectionId };
    const result = await request(API.providerLogin, { method: 'POST', body });
    if (state.onboard.login !== login) { discardProviderLogin(result.loginId); return; }
    if (result.loginId) Object.assign(login, { loginId: result.loginId, code: result.code });
    if (result.ready) {
      login.ready = true;
      ensureOnboardProtocolFallback(providerPreset(login.presetId));
      const discovery = await discoverOnboardModels();
      if (discovery && state.onboard.login === login) dom.onboardCatalogue?.scrollIntoView?.({ block: 'nearest' });
      return;
    }
    login.timer = setTimeout(() => { void advanceOnboardLogin(login); }, Math.max(500, result.waitMs || 3000));
    renderOnboard();
  } catch (error) {
    if (state.onboard.login !== login) return;
    cancelOnboardLogin();
    setText(dom.onboardDiscoverState, error.message || '授权未完成，请重新登录。');
    renderOnboard();
  }
}

function toggleOnboardLogin() {
  if (onboardBusy()) return;
  if (state.onboard.login) {
    cancelOnboardLogin();
    renderOnboard();
    dom.onboardKey?.focus();
    return;
  }
  const values = onboardConnectionValues();
  if (!loginProvider(values)) return;
  markOnboardEdited();
  state.onboard.probeResult = null;
  const saved = savedOnboardRow(values.id);
  const connectionId = saved?.providerPresetId === values.providerPresetId && saved.baseURL === normalizeBaseURL(values.baseURL).value ? saved.id : undefined;
  state.onboard.login = { presetId: values.providerPresetId, endpoint: onboardEndpointKey(), connectionId };
  setText(dom.onboardDiscoverState, '等待浏览器授权，完成后会自动加载模型。');
  renderOnboard();
  void advanceOnboardLogin(state.onboard.login);
}

async function discoverLoginModels(login) {
  const { baseURL, id, upstreamProtocol } = onboardConnectionValues();
  state.onboard.busy = true;
  setText(dom.onboardDiscoverState, '正在读取模型列表…');
  renderOnboard();
  try {
    const { discovery } = await request(API.discovery, { method: 'POST', body: { baseURL, presetId: login.presetId, loginId: login.loginId } });
    if (state.onboard.login !== login) return null;
    if (!discovery?.models?.length) {
      setText(dom.onboardDiscoverState, '暂未读到模型列表，可重新加载或手动输入模型名称。');
      return null;
    }
    const presetMap = new Map(presetOnboardModels(login.presetId).map(row => [row.upstreamModelId, row]));
    const saved = savedOnboardRow(id);
    const rows = new Map(onboardModelRows().filter(row => row.manualAdded || row.selected).map(row => [row.upstreamModelId, row]));
    const loaded = discovery.models.map(item => enrichCatalogRow(item, presetMap, state.providers, login.presetId, saved, upstreamProtocol));
    for (const row of saved ? preserveOnboardModelNames(loaded, state.data?.models, id) : loaded) {
      if (!rows.has(row.upstreamModelId)) rows.set(row.upstreamModelId, row);
    }
    state.onboard.discoveryFor = login.endpoint;
    state.onboard.discovery = { checkedAt: discovery.checkedAt, models: [...rows.values()], modelCount: rows.size };
    setText(dom.onboardDiscoverState, '已加载 ' + fmtCount(rows.size) + ' 个模型，请勾选要导入的模型。');
    return discovery;
  } catch (error) {
    if (state.onboard.login === login) setText(dom.onboardDiscoverState, error.message || '读取失败，可手动输入模型名称。');
    return null;
  } finally {
    if (state.onboard.login === login) { state.onboard.busy = false; renderOnboard(); }
  }
}

function syncOnboardEndpoint() {
  const key = onboardEndpointKey();
  if (state.onboard.login && state.onboard.login.endpoint !== key) cancelOnboardLogin();
  if (state.onboard.discovery && state.onboard.discoveryFor == null) state.onboard.discoveryFor = key;
  else if (state.onboard.discovery && state.onboard.discoveryFor !== key) {
    state.onboard.discovery = null;
    state.onboard.discoveryFor = null;
    setText(dom.onboardDiscoverState, '服务商或地址已更改，请重新点击「连接并加载模型」。');
  }
  return key;
}

function setOnboardProtocol(protocol) {
  if (!['auto', 'chat', 'responses', 'anthropic'].includes(protocol)) return;
  state.onboard.protocolMode = protocol;
  state.onboard.protocolTouched = true;
  if (protocol === 'auto') state.onboard.upstreamProtocol = '';
  else if (protocol === 'anthropic') { state.onboard.protocol = 'chat'; state.onboard.upstreamProtocol = 'anthropic'; syncOnboardProtocolToDraft('chat'); }
  else { state.onboard.protocol = protocol; state.onboard.upstreamProtocol = ''; syncOnboardProtocolToDraft(protocol); }
  markOnboardEdited();
  renderOnboard();
}

function toggleFilteredOnboardModels() {
  const rows = filteredOnboardModels();
  if (!rows.length) return;
  const next = !rows.every((r) => r.selected === true);
  rows.forEach((r) => { r.selected = next; });
  markOnboardEdited();
  renderOnboard();
}

function selectFeaturedOnboardModels() {
  const rows = onboardModelRows();
  if (!rows.some((r) => r && r.featured === true)) return;
  rows.forEach((r) => { if (r) r.selected = r.featured === true; });
  markOnboardEdited();
  renderOnboard();
}

function applyOnboardBatchContext() {
  const value = positiveInteger(dom.onboardBatchContext?.value);
  if (!value) { showToast('请输入正整数作为上下文长度；不确定时可先留空。', 'error'); return; }
  const rows = selectedOnboardModels();
  if (!rows.length) return;
  rows.forEach((r) => { r.contextWindow = value; r.metadataKind = 'manual'; });
  markOnboardEdited();
  renderOnboard();
  showToast('已将 ' + fmtCount(rows.length) + ' 个已选模型的上下文长度设为 ' + fmtTokens(value) + '。', 'ok');
}

function ensureOnboardProtocolFallback(preset) {
  if (state.onboard.protocol) return;
  const chosen = protocolList(preset && preset.protocols)[0] || 'chat';
  state.onboard.protocol = chosen;
  state.onboard.protocolMode = isAnthropicPreset(preset) ? 'anthropic' : chosen;
  state.onboard.protocolTouched = true;
  syncOnboardProtocolToDraft(chosen);
}

function addOnboardCustomModel(rawId) {
  if (state.composing) return null;
  const checked = validateCustomModelId(rawId);
  if (checked.error) { showToast(checked.error, 'error'); return null; }
  const uid = checked.value;
  clearOnboardSaveErrors();
  const values = onboardConnectionValues();
  ensureOnboardProtocolFallback(values.providerPresetId ? providerPreset(values.providerPresetId) : null);

  const key = onboardEndpointKey();
  if (!state.onboard.discovery || state.onboard.discoveryFor !== key) {
    state.onboard.discoveryFor = key;
    state.onboard.discovery = { checkedAt: null, modelCount: 0, models: [] };
  }
  const existing = state.onboard.discovery.models.find((r) => r && (r.upstreamModelId === uid || r.id === uid));
  if (existing) {
    existing.selected = true;
    if (dom.onboardCustomModelId) dom.onboardCustomModelId.value = '';
    markOnboardEdited();
    renderOnboard();
    showToast('模型「' + uid + '」已在列表中，已为你勾选。', 'ok');
    return existing;
  }
  const row = createCustomModelRow({
    upstreamId: uid, providers: state.providers, presetId: values.providerPresetId,
    connection: savedOnboardRow(values.id), upstreamProtocol: values.upstreamProtocol,
  });
  state.onboard.discovery.models.unshift(row);
  state.onboard.discovery.modelCount = state.onboard.discovery.models.length;
  if (dom.onboardCustomModelId) dom.onboardCustomModelId.value = '';
  markOnboardEdited();
  renderOnboard();
  showToast('已添加并勾选模型「' + uid + '」。', 'ok');
  return row;
}

function onboardProblems({ models = [] } = {}) {
  const problems = [];
  const values = onboardConnectionValues();
  const normBase = values.baseURL ? normalizeBaseURL(values.baseURL) : { value: '' };
  if (!values.baseURL) problems.push('请填写服务商的接口地址。');
  else if (normBase.error) problems.push(normBase.error);
  if (!values.id) problems.push('请为这家服务商填写简短编号（英文字母或数字）。');
  else if (!CONNECTION_ID_PATTERN.test(values.id)) problems.push(CONNECTION_ID_HINT);
  if (!values.name) problems.push('请填写服务商显示名称。');

  const saved = savedOnboardRow(values.id);
  const keepKey = Boolean(saved && saved.apiKeySet && normBase.value === saved.baseURL);
  const preset = providerPreset(values.providerPresetId);
  const optRef = preset || (values.optionalApiKey ? { optionalApiKey: true } : null);
  const localPreset = presetSupportsOptionalApiKey(optRef, state.providers);
  const login = state.onboard?.login;
  if (login && !login.ready) problems.push('请先完成浏览器授权。');
  if (!login && !values.apiKey.trim() && !keepKey && !allowsOptionalApiKey(optRef, normBase.value || values.baseURL, state.providers)) {
    problems.push(localPreset ? '当前地址不是本机地址（如 localhost 或 127.0.0.1），请填写 API Key。' : '请填写 API Key。');
  }
  if (values.protocol !== 'chat' && values.protocol !== 'responses') {
    problems.push('请选择接口类型：Chat 或 Responses，或点击「连接并加载模型」自动识别。');
  }
  const renewing = Boolean(login?.ready && saved && saved.providerPresetId === login.presetId && saved.baseURL === normBase.value);
  if (!models.length && !renewing) problems.push('请至少勾选 1 个模型。');

  const badCtx = models.filter((r) => r.contextWindow !== undefined && r.contextWindow !== null && r.contextWindow !== '' && !positiveInteger(r.contextWindow));
  if (badCtx.length) problems.push('上下文长度需为正整数：' + badCtx.map((r) => r.upstreamModelId).join('、') + '。');
  const badOut = models.filter((r) => r.maxOutputTokens !== undefined && r.maxOutputTokens !== null && r.maxOutputTokens !== '' && !positiveInteger(r.maxOutputTokens));
  if (badOut.length) problems.push('最大输出长度需为正整数或留空：' + badOut.map((r) => r.upstreamModelId).join('、') + '。');
  const missCtx = models.filter((r) => !positiveInteger(r.contextWindow));
  if (missCtx.length) problems.push('请为这些模型填写上下文长度：' + missCtx.map((r) => r.upstreamModelId).join('、') + '。');

  const prevByUpstream = new Map();
  for (const m of (Array.isArray(state.data?.models) ? state.data.models : []).filter((x) => x && x.connectionId === values.id)) {
    const u = m.upstreamModelId || m.id;
    if (!u) continue;
    const list = prevByUpstream.get(u) || [];
    list.push(m);
    prevByUpstream.set(u, list);
  }
  const built = [];
  const ids = new Set();
  const connLimit = positiveInteger(saved && saved.contextLimit);
  for (const row of models) {
    const draft = { ...row, connectionId: values.id, ...(row.upstreamProtocol === 'anthropic' || values.upstreamProtocol === 'anthropic' ? { upstreamProtocol: 'anthropic' } : {}) };
    const prev = previousOnboardModel(prevByUpstream.get(row.upstreamModelId), row.protocol, values.protocol);
    const model = prev
      ? buildOnboardModelRecord({ ...draft, upstreamProtocol: prev.upstreamProtocol === 'anthropic' ? 'anthropic' : draft.upstreamProtocol }, { existing: true, protocol: prev.protocol, id: prev.id, previousLimit: prev.contextLimit, connectionLimit: connLimit, routeIdFn: routeIdFor })
      : buildOnboardModelRecord(draft, { protocol: values.protocol, connectionLimit: connLimit, routeIdFn: routeIdFor });
    if (model.id && ids.has(model.id)) problems.push('模型「' + row.upstreamModelId + '」被重复勾选，请去掉重复项。');
    if (model.id) ids.add(model.id);
    built.push(model);
  }
  return { problems, built, values, renewing };
}

function refreshOnboardSaveState({ selected = null } = {}) {
  if (!state.data || !dom.onboardSave) return;
  const rows = onboardModelRows();
  const chosen = Array.isArray(selected) ? selected : selectedOnboardModels();
  const busy = onboardBusy();
  const validation = chosen.length || state.onboard.login?.ready ? onboardProblems({ models: chosen }) : null;
  const renewing = !chosen.length && validation?.renewing;
  const blocking = chosen.length || renewing ? validation.problems : [];
  setHidden(dom.onboardErrors, blocking.length === 0);
  if (dom.onboardErrors) dom.onboardErrors.replaceChildren(...blocking.map((msg) => el('p', '', msg)));
  dom.onboardSave.disabled = !configReady(state.data) || busy || (!renewing && !chosen.length) || blocking.length > 0;
  setText(dom.onboardSave, state.onboard.saving ? '正在保存…' : renewing ? '更新登录' : '保存并导入 Kimi Work');
  setText(dom.onboardDraft, renewing ? '保留已有模型并更新登录' : rows.length
    ? (chosen.length ? '将保存并导入 ' + fmtCount(chosen.length) + ' 个模型' : '尚未勾选模型')
    : '点击「连接并加载模型」，或在下方直接输入模型名称');
}

function renderOnboardSteps(data, { selected, rows }) {
  const saved = savedOnboardTarget();
  const sync = syncState(data);
  const done = {
    connection: Boolean(saved),
    catalogue: Boolean(saved && (data?.models || []).some((m) => m && m.connectionId === saved.id)) || (rows > 0 && selected > 0),
    apply: Boolean(saved) && !connectionsChanged(data),
    sync: sync.code === 'synced' || (data?.integrationMode === 'direct' && sync.code === 'ready'),
  };
  for (const item of (dom.onboardSteps?.querySelectorAll?.('[data-step]') || [])) {
    if (item.dataset?.step) item.dataset.done = String(done[item.dataset.step] === true);
  }
  return done;
}

const renderOnboardOverview = (data = state.data) => { if (data) renderOverviewStatus(data); };

function renderOnboardPresetChips() {
  if (!dom.onboardPresetChips || typeof document === 'undefined' || typeof document.createElement !== 'function') return;
  const presets = providerPresets();
  const byId = new Map(presets.filter((p) => p && p.id).map((p) => [p.id, p]));
  const activeId = (dom.onboardPreset?.value && dom.onboardPreset.value !== 'custom') ? dom.onboardPreset.value : '';
  const query = String(state.onboard?.presetQuery || '').trim();
  const chips = [];
  if (query) {
    const matched = presets.filter((p) => p && p.id && presetMatchesFilter(p, query));
    for (const preset of matched.slice(0, 12)) chips.push({ id: preset.id, ids: [preset.id], label: preset.name || preset.id });
    if (dom.onboardPresetFilterHint) {
      setHidden(dom.onboardPresetFilterHint, false);
      setText(dom.onboardPresetFilterHint, matched.length
        ? '找到 ' + fmtCount(matched.length) + ' 家服务商，点击芯片或下方列表即可选用。'
        : '没有找到匹配的服务商，可点「自定义服务商」手动填写接口地址。');
    }
  } else {
    if (dom.onboardPresetFilterHint) setHidden(dom.onboardPresetFilterHint, true);
    const seen = new Set();
    for (const item of ONBOARD_QUICK_CHIPS) {
      const found = item.ids.map((id) => byId.get(id)).find(Boolean);
      if (found && !seen.has(found.id)) { seen.add(found.id); chips.push({ id: found.id, ids: item.ids, label: item.label }); }
    }
  }
  chips.push({ id: '', ids: [''], label: '自定义服务商', custom: true });

  const sig = JSON.stringify([chips.map((c) => [c.id, c.label, c.ids]), activeId]);
  if (!sectionChanged('onboard-preset-chips', sig) && dom.onboardPresetChips.dataset?.signature === sig) return;
  if (dom.onboardPresetChips.dataset) dom.onboardPresetChips.dataset.signature = sig;

  dom.onboardPresetChips.replaceChildren(...chips.map((item) => {
    const active = item.custom ? activeId === '' : item.ids.includes(activeId);
    const btn = el('button', 'provider-chip' + (item.custom ? ' provider-chip--custom' : '') + (active ? ' is-active' : ''), item.label);
    btn.type = 'button';
    btn.dataset.onboardPresetChip = item.id;
    btn.setAttribute('aria-pressed', active ? 'true' : 'false');
    return btn;
  }));
}

function setOnboardPresetQuery(query) {
  if (!state.onboard) return;
  state.onboard.presetQuery = String(query || '');
  fillOnboardPresets();
}

function fillOnboardPresets() {
  if (!dom.onboardPreset) return;
  syncGroupedPresetOptions(dom.onboardPreset, dom.onboardPreset.value || '', { filter: String(state.onboard?.presetQuery || '').trim() });
  renderOnboardPresetChips();
  const activePreset = String(dom.onboardPreset?.value || '').toLowerCase();
  if (dom.onboardKimiCodeHint) {
    setHidden(dom.onboardKimiCodeHint, !(activePreset.includes('kimi') && activePreset.includes('code')));
  }
  const count = providerPresets().length;
  setText(dom.onboardPresetHint, count ? '内置 ' + fmtCount(count) + ' 家常用服务商；选好后自动填好地址，也可选择自定义服务商。' : '预设列表暂未加载，可选择自定义服务商手动填写地址。');
}

function fillOnboardForm() {
  ensureImeEnterGuard();
  if (!dom.onboardId) return;
  fillOnboardPresets();
  const target = savedOnboardTarget();
  if (dom.onboardAdvancedFields && !state.onboard.touched) {
    const active = target ? target.providerPresetId : (dom.onboardPreset?.value || '');
    dom.onboardAdvancedFields.open = !active || active === 'custom';
  }
  if (target) {
    const upstream = connectionDefaultUpstreamProtocol(target.id);
    if (!state.onboard.protocolTouched) {
      const proto = connectionProtocol(target);
      Object.assign(state.onboard, { protocol: proto, upstreamProtocol: upstream, protocolMode: upstream === 'anthropic' ? 'anthropic' : (proto || 'auto') });
    }
    if (!isInputActive(dom.onboardId)) dom.onboardId.value = target.id || '';
    if (!isInputActive(dom.onboardName)) dom.onboardName.value = target.name || '';
    if (!isInputActive(dom.onboardBase)) dom.onboardBase.value = target.baseURL || '';
    if (dom.onboardPreset && target.providerPresetId && !isInputActive(dom.onboardPreset)) {
      dom.onboardPreset.value = target.providerPresetId;
      dom.onboardPreset.dataset.presetId = target.providerPresetId;
    }
    setText(dom.onboardKeyHint, target.apiKeySet
      ? '已保存的 API Key 不会显示原文；未修改地址时留空即保持原密钥。'
      : '这家服务商还没有保存 API Key，填写后将安全加密保存在本机。');
  }
  if (!state.onboard.discovery) {
    const models = (Array.isArray(state.data?.models) ? state.data.models : []).filter((m) => m && m.connectionId && (!target || m.connectionId === target.id));
    if (models.length) {
      state.onboard.discoveryFor = onboardEndpointKey();
      state.onboard.discovery = { checkedAt: null, modelCount: models.length, saved: true, models: models.map(savedOnboardModelRow) };
      setText(dom.onboardDiscoverState, '已载入当前启用的 ' + fmtCount(models.length) + ' 个模型。');
    }
  }
  fillOnboardPresets();
}

function renderOnboard() {
  ensureImeEnterGuard();
  const data = state.data;
  if (!data || !dom.onboardSave) return;
  syncOnboardEndpoint();
  const draft = state.onboard;
  const values = onboardConnectionValues();
  const selectedPreset = values.providerPresetId ? providerPreset(values.providerPresetId) : null;
  const rows = onboardModelRows();
  const visibleRows = filteredOnboardModels();
  const selected = selectedOnboardModels();
  const ready = configReady(data);
  const busy = onboardBusy();
  const showCatalogue = rows.length > 0 || Boolean(values.providerPresetId) || Boolean(values.baseURL);

  setHidden(dom.onboardCatalogue, !showCatalogue);
  setHidden($('ob-catalogue-tools'), rows.length === 0);
  setHidden($('ob-batch'), rows.length === 0);
  if (rows.length) {
    setText(dom.onboardCatalogueCount, '已勾选 ' + fmtCount(selected.length) + ' / ' + fmtCount(rows.length) + (draft.query ? '；当前显示 ' + fmtCount(visibleRows.length) : ''));
  } else if (showCatalogue) {
    setText(dom.onboardCatalogueCount, '尚未加载模型列表 · 可直接在下方输入模型名称添加');
  }

  if (dom.onboardModels && !onboardEditingText()) {
    const attachedIds = new Set((Array.isArray(data.models) ? data.models : []).filter((m) => m && m.connectionId === values.id).map((m) => m.upstreamModelId || m.id));
    renderOnboardModelsList(dom.onboardModels, visibleRows, {
      connectionId: values.id,
      attachedIds,
      rowKeyFn: onboardRowKey,
      findRowFn: onboardRowByKey,
      onMutate: () => { markOnboardEdited(); renderOnboard(); },
      onSaveStateChange: ({ touched, refreshSave } = {}) => { if (touched) markOnboardEdited(); if (refreshSave) refreshOnboardSaveState(); },
    });
  }
  setHidden(dom.onboardModelsEmpty, !rows.length || visibleRows.length > 0);
  if (dom.onboardSelectFeatured) { setHidden(dom.onboardSelectFeatured, !rows.some((r) => r && r.featured === true)); dom.onboardSelectFeatured.disabled = busy; }
  if (dom.onboardSelectAll) {
    const allVisible = visibleRows.length > 0 && visibleRows.every((r) => r.selected === true);
    dom.onboardSelectAll.disabled = busy || !visibleRows.length;
    dom.onboardSelectAll.setAttribute('aria-pressed', String(allVisible));
    setText(dom.onboardSelectAll, allVisible ? '取消全选当前结果' : '全选当前结果');
  }
  if (dom.onboardCustomModelId) dom.onboardCustomModelId.disabled = busy;
  if (dom.onboardCustomModelAdd) dom.onboardCustomModelAdd.disabled = busy;
  if (dom.onboardGatewayHint) {
    const needsGw = selectedPreset?.requiresGateway === true || Boolean(draft.login && values.providerPresetId === 'opencode-zen');
    setHidden(dom.onboardGatewayHint, !needsGw);
    if (needsGw) setText(dom.onboardGatewayHint, '这家服务商需要网关转发才能正常工作，请保持使用「本机网关模式」。');
  }

  const localPreset = presetSupportsOptionalApiKey(selectedPreset, state.providers);
  const optionalKey = allowsOptionalApiKey(selectedPreset, values.baseURL, state.providers);
  setText(dom.onboardKeyLabel, optionalKey ? '第二步：API Key（本机服务可留空）' : '第二步：填写 API Key');
  if (dom.onboardKey) dom.onboardKey.placeholder = optionalKey ? '可留空（本机免密运行）' : '粘贴服务商提供的 API Key';
  if (dom.onboardKeyHint) {
    if (optionalKey) setText(dom.onboardKeyHint, '本机地址（如 localhost 或 127.0.0.1）无需 API Key，直接点击「连接并加载模型」即可。');
    else if (localPreset) setText(dom.onboardKeyHint, '当前地址不是本机地址（如 localhost 或 127.0.0.1），请填写 API Key；密钥仅安全加密保存在本机。');
  }

  renderOnboardPresetChips();
  const proto = onboardProtocol();
  const activeMode = draft.upstreamProtocol === 'anthropic' ? 'anthropic' : (draft.protocolMode || proto || 'auto');
  for (const btn of (dom.onboardProtocolGroup?.querySelectorAll?.('[data-onboard-protocol]') || [])) {
    btn.setAttribute('aria-pressed', btn.dataset.onboardProtocol === activeMode ? 'true' : 'false');
    btn.disabled = busy;
  }
  if (dom.onboardProtocolHint) {
    const multi = protocolList(savedOnboardTarget()?.protocols).length > 1 || protocolList(selectedPreset?.protocols).length > 1;
    setText(dom.onboardProtocolHint, draft.upstreamProtocol === 'anthropic'
      ? '将使用 Anthropic Messages 接口（连接类型：' + protocolLabel(proto || 'chat') + '）。'
      : proto ? '当前接口类型：' + protocolLabel(proto) + '。'
        : activeMode === 'auto' ? '已设为自动识别；点击「连接并加载模型」后会自动判断接口类型。'
          : multi ? '这家服务商同时支持 Chat 和 Responses，请选择一种或点「连接并加载模型」自动识别。'
            : '请选择接口类型，或保持「自动识别」并点击「连接并加载模型」。');
  }

  renderProbeNote(dom.onboardProbeResult, draft.probeResult || null);
  if (dom.onboardKimiCodeHint) {
    const activePreset = String(dom.onboardPreset?.value || '').toLowerCase();
    setHidden(dom.onboardKimiCodeHint, !(activePreset.includes('kimi') && activePreset.includes('code')));
  }
  if (dom.onboardBatchContext) dom.onboardBatchContext.disabled = busy || !selected.length;
  if (dom.onboardBatchContextApply) dom.onboardBatchContextApply.disabled = busy || !selected.length;
  refreshOnboardSaveState({ selected });
  renderOnboardOverview(data);
  renderOnboardSteps(data, { selected: selected.length, rows: rows.length });
  if (dom.onboardDisclosure && dom.onboardDisclosure.dataset.initialized !== 'true') {
    dom.onboardDisclosure.open = !(connectionRowsOf(data) || []).some((r) => r && !r.legacy);
    dom.onboardDisclosure.dataset.initialized = 'true';
  }
  renderOnboardLogin(values, busy);
  if (dom.onboardDiscover) {
    dom.onboardDiscover.disabled = !ready || busy || Boolean(draft.login && !draft.login.ready);
    setText(dom.onboardDiscover, draft.busy ? '正在连接并加载…' : draft.login ? '重新加载模型' : '连接并加载模型');
  }
  if (dom.onboardRecommended) {
    const presetId = dom.onboardPreset?.value || '';
    const available = presetOnboardModels(presetId).length > 0;
    dom.onboardRecommended.disabled = !ready || busy || !available;
    setHidden(dom.onboardRecommended, !available);
    dom.onboardRecommended.title = busy ? '请等待当前加载完成。' : ready ? '' : '配置暂不可用，请稍后重试。';
    if (dom.onboardRecommendedHint) {
      setHidden(dom.onboardRecommendedHint, available);
      setText(dom.onboardRecommendedHint, presetId
        ? (state.providers === null ? '推荐模型列表正在加载，请稍候。' : '这家服务商暂无预设推荐列表，可直接测试获取模型或在下方手动输入模型名称。')
        : '自定义服务商没有预设推荐列表，填好地址和密钥后点击「连接并加载模型」，或在下方直接输入模型名称。');
    }
  }
}

function openOnboardWizard() {
  ensureImeEnterGuard();
  if (state.editor && editorDirty()) { showToast('请先保存或关闭正在编辑的模型，再添加新服务商。', 'error'); return; }
  setView('models');
  if (typeof setSubtab === 'function') setSubtab('models', 'providers', { persist: false });
  closeEditor(true);
  if (state.onboard) {
    if (state.onboard.login) cancelOnboardLogin();
    Object.assign(state.onboard, { touched: true, discovery: null, discoveryFor: null, query: '', presetQuery: '', saveErrors: [], probeResult: null, protocol: null, protocolMode: 'auto', upstreamProtocol: '', protocolTouched: false });
  }
  if (dom.onboardPreset) { dom.onboardPreset.value = ''; if (dom.onboardPreset.dataset) dom.onboardPreset.dataset.presetId = ''; }
  for (const field of [dom.onboardPresetQuery, dom.onboardCustomModelId, dom.onboardKey, dom.onboardBase, dom.onboardName, dom.onboardId, dom.onboardModelQuery]) {
    if (field) field.value = '';
  }
  if (dom.onboardKey) dom.onboardKey.placeholder = '粘贴服务商提供的 API Key';
  if (dom.onboardGatewayHint) dom.onboardGatewayHint.hidden = true;
  if (dom.onboardAdvancedFields) dom.onboardAdvancedFields.open = false;
  setText(dom.onboardKeyLabel, '第二步：填写 API Key');
  setText(dom.onboardKeyHint, 'API Key 仅安全加密保存在本机，保存后不会再次显示原文。');
  setText(dom.onboardDiscoverState, '选择服务商后可获取模型列表，也可直接输入模型 ID。');
  setHidden(dom.onboardErrors, true);
  renderErrorList(dom.onboardSaveErrors, []);
  if (dom.onboardDisclosure) {
    dom.onboardDisclosure.open = true;
    dom.onboardDisclosure.dataset.initialized = 'true';
    scrollMainToElement(dom.onboardDisclosure);
  }
  if (state.data) renderOnboard();
  dom.onboardPreset?.focus?.({ preventScroll: true });
  return true;
}

function renewProviderLogin(id) {
  const row = savedOnboardRow(id);
  if (!row || !loginProvider(row) || !openOnboardWizard()) return;
  applyOnboardPreset(row.providerPresetId);
  dom.onboardId.value = id;
  dom.onboardName.value = row.name;
  state.onboard.protocol = connectionProtocol(row) || state.onboard.protocol;
  toggleOnboardLogin();
}

async function discoverOnboardModels() {
  const data = state.data;
  if (!data || state.onboard.busy) return null;
  const login = state.onboard.login;
  if (login) return login.ready ? discoverLoginModels(login) : null;
  clearOnboardSaveErrors();
  setHidden(dom.onboardErrors, true);
  const values = onboardConnectionValues();
  const saved = savedOnboardRow(values.id);
  const existingRows = Array.isArray(state.onboard?.discovery?.models) ? state.onboard.discovery.models : [];
  const selectedExisting = existingRows.filter((r) => r && r.selected === true);
  const preferredProbeModel = (
    selectedExisting[0]?.upstreamModelId
    || selectedExisting[0]?.id
    || String(dom.onboardCustomModelId?.value || '').trim()
    || existingRows.find((r) => r?.manualAdded)?.upstreamModelId
    || ''
  );
  const target = buildProbeBody(values, saved, state.providers, { protocolMode: values.protocolMode || 'auto', model: preferredProbeModel });
  if (target.error) { showToast(target.error, 'error'); return null; }

  const key = syncOnboardEndpoint();
  const prevDiscoverySameEndpoint = state.onboard.discoveryFor === key ? state.onboard.discovery : null;
  const prevSelectedIds = new Set(
    (prevDiscoverySameEndpoint?.models || []).filter((r) => r?.selected === true).map((r) => r.upstreamModelId || r.id).filter(Boolean),
  );
  const prevManualRows = (prevDiscoverySameEndpoint?.models || []).filter((r) => r?.manualAdded === true);
  const token = (state.onboard.seq || 0) + 1;
  state.onboard.seq = token;
  state.onboard.busy = true;
  state.onboard.probeResult = null;
  setText(dom.onboardDiscoverState, '正在测试连接、识别接口并获取模型列表…');
  renderOnboard();

  try {
    const out = await probeAndMergeCatalog({
      requestFn: request, apiProbe: API.connectionsProbe, body: target.body,
      presetId: values.providerPresetId, providers: state.providers, connection: saved,
      savedModels: data.models, connectionId: values.id, sameEndpoint: target.sameEndpoint,
      protocolMode: values.protocolMode || 'auto',
    });
    if (state.onboard.seq !== token || onboardEndpointKey() !== key) return null;
    state.onboard.probeResult = out.probeResult;
    const localPreset = presetSupportsOptionalApiKey(providerPreset(values.providerPresetId), state.providers);

    /* B4 守卫：鉴权/缺密错误直接拦截，绝不加载推荐模型。 */
    if (out.authBlocked) {
      state.onboard.discovery = null;
      state.onboard.discoveryFor = null;
      setText(dom.onboardDiscoverState, out.message);
      showToast(out.message, 'error');
      return out.res;
    }

    if (out.detectedProtocol) {
      state.onboard.protocol = out.detectedProtocol;
      state.onboard.protocolTouched = true;
      syncOnboardProtocolToDraft(out.detectedProtocol);
    }
    if (out.ok && out.isAnthropic) {
      state.onboard.upstreamProtocol = 'anthropic';
      state.onboard.protocolMode = 'anthropic';
      if (values.id) { if (!state.connUpstreamProtocols) state.connUpstreamProtocols = {}; state.connUpstreamProtocols[values.id] = 'anthropic'; }
    } else if (out.detectedProtocol) {
      state.onboard.upstreamProtocol = '';
      state.onboard.protocolMode = out.detectedProtocol;
      if (values.id && state.connUpstreamProtocols) delete state.connUpstreamProtocols[values.id];
    }

    if (out.models.length) {
      const mergedRows = [];
      const seenIds = new Set();
      for (const m of prevManualRows) {
        const uid = m.upstreamModelId || m.id;
        if (uid && !seenIds.has(uid)) { seenIds.add(uid); mergedRows.push(m); }
      }
      for (const row of out.models) {
        const uid = row.upstreamModelId || row.id;
        if (!uid || seenIds.has(uid)) continue;
        seenIds.add(uid);
        mergedRows.push(prevSelectedIds.has(uid) ? { ...row, selected: true } : row);
      }
      state.onboard.discoveryFor = key;
      state.onboard.discovery = { checkedAt: out.checkedAt || null, fallback: out.usedFallback, modelCount: out.modelCount || mergedRows.length, models: mergedRows };
    }
    if (!out.ok) {
      if (out.usedFallback) {
        const msg = '服务商暂未返回模型列表，已为你加载常用推荐模型；也可以在下方手动输入模型名称。';
        setText(dom.onboardDiscoverState, msg);
        showToast(msg, 'warn');
        return out.res;
      }
      const msg = localPreset
        ? out.message + ' 没有自动获取到模型？请直接在下方输入本地已加载的模型名称（如 qwen2.5:14b）添加即可。'
        : (dom.onboardProbeResult ? '连接测试未通过，请查看下方错误详情后调整重试。' : out.message);
      setText(dom.onboardDiscoverState, msg);
      showToast(out.message, 'error');
      if (localPreset) dom.onboardCustomModelId?.focus?.({ preventScroll: true });
      return out.res;
    }
    if (!out.usedFallback && out.models.length) {
      setText(dom.onboardDiscoverState, '已获取 ' + fmtCount(out.models.length) + ' 个模型，勾选后点击「保存并导入 Kimi Work」即可。');
      showToast((out.message || '连接测试通过') + '，获取到 ' + fmtCount(out.models.length) + ' 个模型。', 'ok');
    } else if (out.usedFallback) {
      const msg = '连接成功，服务商未返回完整列表，已为你加载常用推荐模型；也可以在下方手动输入模型名称。';
      setText(dom.onboardDiscoverState, msg);
      showToast(msg, 'ok');
    } else {
      const msg = localPreset
        ? '连接成功，但暂未读到本地模型；请直接在下方输入本地已加载的模型名称（如 qwen2.5:14b）添加即可。'
        : '连接成功，但服务商未返回模型列表；可直接在下方手动输入模型名称添加。';
      setText(dom.onboardDiscoverState, msg);
      showToast(out.message || '连接测试通过。', 'ok');
      dom.onboardCustomModelId?.focus?.({ preventScroll: true });
    }
    return out.res;
  } finally {
    if (state.onboard.seq === token) state.onboard.busy = false;
    renderOnboard();
  }
}

function useRecommendedOnboardModels() {
  const rawPreset = dom.onboardPreset?.value || '';
  const presetId = rawPreset === 'custom' ? '' : rawPreset;
  const models = presetOnboardModels(presetId);
  if (!models.length) { showToast('当前服务商没有预设推荐模型，请点击「连接并加载模型」或在下方手动输入模型名称。', 'error'); return null; }
  clearOnboardSaveErrors();
  const values = onboardConnectionValues();
  ensureOnboardProtocolFallback(providerPreset(presetId));
  const presetMap = new Map(models.map((r) => [r.upstreamModelId, r]));
  state.onboard.discoveryFor = onboardEndpointKey();
  state.onboard.discovery = {
    checkedAt: null, modelCount: models.length,
    models: models.map((r) => enrichCatalogRow({ ...r, metadataSource: presetMetadataSource(r) }, presetMap, state.providers, presetId, savedOnboardRow(values.id), values.upstreamProtocol)),
  };
  renderOnboard();
  return models;
}

async function saveOnboard() {
  const data = state.data;
  if (!data || state.onboard.saving) return false;
  if (state.conns.editing) {
    applyConnectionEditor();
    if (state.conns.editing) { showToast('有一家服务商的编辑表单尚未通过检查，请先修正或取消后再保存。', 'error'); return false; }
  }
  const { problems, built, values } = onboardProblems({ models: selectedOnboardModels() });
  if (problems.length) { renderErrorList(dom.onboardErrors, problems); return false; }
  state.onboard.saving = true;
  clearOnboardSaveErrors();
  renderOnboard();
  renderActions(data);
  const epoch = state.stateReadEpoch;
  const key = state.key;
  const current = () => epoch === state.stateReadEpoch && key === state.key;

  try {
    const saved = savedOnboardRow(values.id);
    const login = state.onboard.login;
    let apiKey = login ? '' : String(values.apiKey || '').trim();
    const optRef = providerPreset(values.providerPresetId) || (values.optionalApiKey ? { optionalApiKey: true } : null);
    if (!apiKey && !(saved && saved.apiKeySet) && allowsOptionalApiKey(optRef, values.baseURL, state.providers)) apiKey = 'local';
    const connection = {
      id: values.id, name: values.name, ...(values.providerPresetId ? { providerPresetId: values.providerPresetId } : {}),
      baseURL: values.baseURL, ...(saved?.apiKeyEnv ? { apiKeyEnv: saved.apiKeyEnv } : {}),
      ...(values.protocol === 'chat' || values.protocol === 'responses' ? { protocols: [values.protocol] } : {}),
      ...(apiKey ? { apiKey } : {}),
    };
    const drafts = state.conns.draft || [];
    const others = connectionPayload(drafts.filter((r) => r && !r.legacy && r.id !== values.id));
    if (!others.length) {
      for (const r of connectionRowsOf(data) || []) {
        if (!r.legacy && r.id !== values.id) others.push(...connectionPayload([connectionDraftRow(r)]));
      }
    }
    const result = await request(API.workspace, {
      method: 'POST',
      body: {
        revision: data.revision, connections: [...others, connection],
        models: mergeOnboardModels(Array.isArray(data.models) ? data.models : [], built, values.id),
        ...(login?.ready ? { loginId: login.loginId, loginConnectionId: values.id } : {}),
      },
    });
    if (!result?.state) throw new ApiError('保存未返回最新状态，请刷新确认。', 'STATE', 200);
    if (!current()) return false;
    state.onboard.login = null;
    const prevProbe = state.onboard.probeResult;
    const prevDiscovery = state.onboard.discovery;
    if (dom.onboardKey) dom.onboardKey.value = '';
    if (dom.onboardDisclosure) dom.onboardDisclosure.open = false;
    syncSavedConnectionsState(result.state);
    if (values.id) {
      if (!state.connUpstreamProtocols) state.connUpstreamProtocols = {};
      if (values.upstreamProtocol === 'anthropic') state.connUpstreamProtocols[values.id] = 'anthropic';
      else delete state.connUpstreamProtocols[values.id];
      if (prevProbe?.ok) {
        state.connChecks = {
          ...(state.connChecks || {}),
          [values.id]: {
            ok: true, state: 'passed', connectionId: values.id,
            message: prevProbe.message || '',
            detectedProtocol: prevProbe.detectedProtocol || values.protocol || '',
            modelCount: prevDiscovery?.modelCount || prevDiscovery?.models?.length || null,
            ms: Number.isFinite(prevProbe.latencyMs) ? prevProbe.latencyMs : null,
          },
        };
      }
      if (prevDiscovery?.models?.length && typeof cacheConnectionCatalog === 'function') {
        cacheConnectionCatalog(values.id, values.baseURL, {
          models: prevDiscovery.models,
          checkedAt: prevDiscovery.checkedAt,
          fallback: prevDiscovery.fallback,
          detectedProtocol: values.protocol,
          detectedUpstreamProtocol: values.upstreamProtocol,
        });
      }
    }
    Object.assign(state.onboard, { touched: false, saving: false, probeResult: null, discovery: null, discoveryFor: null, seq: 0 });
    fillOnboardForm();
    renderAll();
    showToast(login && !built.length ? '已更新服务商登录。' : '已保存服务商及 ' + fmtCount(built.length) + ' 个模型，正在自动同步到 Kimi Work。', 'ok');
    return true;
  } catch (error) {
    if (current()) { state.onboard.saving = false; await handleSaveFailure(error, 'onboard'); }
    return false;
  } finally {
    if (current()) { state.onboard.saving = false; if (state.data) { renderOnboard(); renderActions(state.data); } }
  }
}

function applyOnboardPreset(presetId) {
  if (!dom.onboardBase || applyingOnboardPreset) return;
  applyingOnboardPreset = true;
  try {
    state.onboard.touched = true;
    state.onboard.probeResult = null;
    clearOnboardSaveErrors();
    const normalizedId = presetId === 'custom' ? '' : presetId;
    const preset = normalizedId ? providerPreset(normalizedId) : null;
    const prevId = dom.onboardPreset?.dataset?.presetId || '';
    const prevPreset = providerPreset(prevId);
    const saved = savedOnboardTarget();
    const switched = prevId !== normalizedId;

    if (dom.onboardPreset) {
      if (dom.onboardPreset.value !== normalizedId) dom.onboardPreset.value = normalizedId;
      if (dom.onboardPreset.dataset) dom.onboardPreset.dataset.presetId = normalizedId;
    }
    const sameFamily = Boolean(preset && prevPreset && preset.family && prevPreset.family && preset.family === prevPreset.family);
    if (switched && dom.onboardKey && !sameFamily && (preset || presetSupportsOptionalApiKey(prevPreset, state.providers))) {
      dom.onboardKey.value = '';
    }
    if (switched) {
      state.onboard.discovery = null;
      state.onboard.discoveryFor = null;
      setText(dom.onboardDiscoverState, '选择服务商后可获取模型列表，也可直接输入模型 ID。');
    }

    /* B7 修复：切换自定义服务商清空上一预设残留的地址/名称/编号，避免带着错误地址提交。 */
    if (!preset) {
      if (switched) {
        dom.onboardBase.value = '';
        if (dom.onboardName) dom.onboardName.value = '';
        if (dom.onboardId) dom.onboardId.value = '';
      }
      Object.assign(state.onboard, { discovery: null, discoveryFor: null, protocol: null, upstreamProtocol: '', protocolMode: 'auto', protocolTouched: false });
      if (dom.onboardAdvancedFields) dom.onboardAdvancedFields.open = true;
      if (dom.onboardGatewayHint) dom.onboardGatewayHint.hidden = true;
      setText(dom.onboardKeyLabel, '第二步：填写 API Key');
      if (dom.onboardKey) dom.onboardKey.placeholder = '粘贴服务商提供的 API Key';
      setText(dom.onboardKeyHint, 'API Key 仅安全加密保存在本机，保存后不会再次显示原文。');
      setText(dom.onboardPresetHint, '已选择自定义服务商，请在下方填写接口地址与名称。');
      renderOnboard();
      notifyPresetChanged();
      dom.onboardBase.focus?.({ preventScroll: true });
      return;
    }

    if (preset.baseURL) dom.onboardBase.value = preset.baseURL;
    const resolved = resolvePresetProtocol(preset, state.onboard.protocol);
    Object.assign(state.onboard, { protocol: resolved.protocol, upstreamProtocol: resolved.upstreamProtocol, protocolMode: resolved.protocolMode, protocolTouched: true });
    const nextId = uniqueConnectionId(preset, state.conns?.draft || connectionRowsOf(state.data) || [], preset.name);
    if (dom.onboardId && nextId && staleSuggested(dom.onboardId.value, [saved?.id || '', prevPreset ? presetsSuggestedId(prevPreset) : ''])) dom.onboardId.value = nextId;
    const nextName = preset.name || preset.id || '';
    if (dom.onboardName && nextName && staleSuggested(dom.onboardName.value, [saved?.name || '', prevPreset ? (prevPreset.name || prevPreset.id || '') : ''])) dom.onboardName.value = nextName;
    if (dom.onboardAdvancedFields) dom.onboardAdvancedFields.open = false;
    if (dom.onboardGatewayHint) {
      const needsGw = preset.requiresGateway === true;
      dom.onboardGatewayHint.hidden = !needsGw;
      if (needsGw) setText(dom.onboardGatewayHint, '这家服务商需要网关转发才能正常工作，请保持使用「本机网关模式」。');
    }

    const optKey = allowsOptionalApiKey(preset, dom.onboardBase.value || preset.baseURL, state.providers);
    setText(dom.onboardKeyLabel, optKey ? '第二步：API Key（本机服务可留空）' : '第二步：填写 API Key');
    if (dom.onboardKey) dom.onboardKey.placeholder = optKey ? '可留空（本机免密运行）' : '粘贴服务商提供的 API Key';
    setText(dom.onboardKeyHint, optKey ? '本机地址（如 localhost 或 127.0.0.1）无需 API Key，直接点击「连接并加载模型」即可。' : 'API Key 仅安全加密保存在本机；未改地址的已保存服务商可留空保留原密钥。');
    setText(dom.onboardPresetHint, preset.name
      ? (optKey ? '已自动填入「' + preset.name + '」的本机地址，直接点击「连接并加载模型」即可。' : '已自动填入「' + preset.name + '」的接口地址，填写 API Key 后点击「连接并加载模型」即可。')
      : '已自动填入接口地址，填写 API Key 后点击「连接并加载模型」即可。');
    if (['opencode-go', 'opencode-zen', 'opendesign'].includes(normalizedId)) {
      setText(dom.onboardPresetHint, '已自动填入「' + preset.name + '」的官方接口地址。');
      setText(dom.onboardDiscoverState, '登录或填写 API Key 获取模型，也可手动输入模型名称。');
    }
    syncOnboardProtocolToDraft(state.onboard.protocol);
    renderOnboard();
    notifyPresetChanged();
  } finally {
    applyingOnboardPreset = false;
  }
}

function notifyPresetChanged() {
  if (!dom.onboardPreset || typeof dom.onboardPreset.dispatchEvent !== 'function' || typeof Event !== 'function') return;
  try { dom.onboardPreset.dispatchEvent(new Event('change')); } catch { /* ignore */ }
}

/* ---------- 后台应用与钥匙串重授权 ---------- */

const APPLY_COPY = {
  idle: { tone: 'ok', word: '已生效', note: '当前服务商和密钥已生效。' },
  pending: { tone: 'warn', word: '等待生效', note: '服务商配置已保存，后台会自动应用；如果长时间未生效，请前往「设置」页手动重新同步。' },
  applying: { tone: 'warn', word: '正在应用', note: '后台服务正在应用新配置，不会中断正在进行的对话。' },
  waiting: { tone: 'warn', word: '等待空闲', note: '后台服务会在当前任务完成后自动应用，不会打断正在运行的对话。' },
  restarting: { tone: 'warn', word: '正在重启后台', note: '后台服务正在重新加载配置，页面几秒后会自动恢复。' },
  expired: { tone: 'bad', word: '应用超时', note: '暂时未能完成应用，请稍后重试。' },
  superseded: { tone: 'warn', word: '已有更新的配置', note: '你有更新的保存记录，系统将按最新配置重新应用。' },
  unsupported: { tone: 'bad', word: '暂不支持自动应用', note: '配置已保存，但当前后台服务未启动，暂无法自动应用。' },
  failed: { tone: 'bad', word: '应用未完成', note: '配置已保存，但应用时出现异常，可随时重试。' },
  authorization: { tone: 'bad', word: '需要系统授权读取密钥', credential: true, note: '之前保存的 API Key 仍在系统钥匙串中，只是当前版本需要获得一次读取授权。点击「重新授权并应用」并按系统提示点击允许即可完成迁移，之后升级无需再次授权。' },
  authorizationCancelled: { tone: 'warn', word: '已取消系统授权', credential: true, note: '你取消了系统授权窗口，原有的配置与 API Key 均未变动。可随时再次点击「重新授权并应用」完成授权。' },
  authorizationDenied: { tone: 'bad', word: '系统未允许读取密钥', credential: true, note: '系统拒绝了读取已保存 API Key 的请求，原有配置未受影响。可在 macOS「钥匙串访问」中允许本应用，或再次点击「重新授权并应用」。' },
  keychainLocked: { tone: 'warn', word: '系统钥匙串已锁定', credential: true, note: '当前无法读取系统钥匙串中保存的 API Key。请先解锁 macOS 登录钥匙串，再点击「重新授权并应用」。' },
  keychainUnavailable: { tone: 'bad', word: '系统钥匙串暂不可用', credential: true, note: '请在 macOS「钥匙串访问」中确认登录钥匙串正常可用，然后重新授权。' },
  sessionUnavailable: { tone: 'bad', word: '当前环境无法弹出授权窗口', credential: true, note: '请直接从桌面应用窗口操作以完成系统授权，原有配置未受影响。' },
};

const APPLY_REFUSAL = {
  service_not_installed: '后台服务尚未安装或当前以前台模式运行，暂无法自动应用。',
  service_foreign: '检测到后台服务与当前配置不匹配，未自动应用。',
  service_stopped: '后台服务当前未运行，请启动后再试。',
};

const CREDENTIAL_VAULT_BLOCKED = [
  'credential_keychain_locked', 'credential_keychain_unavailable', 'credential_session_unavailable',
  'credential_authorization_required', 'credential_authorization_failed',
];

const credentialAuthPending = (data) => (connectionRowsOf(data) || []).some((r) => CREDENTIAL_VAULT_BLOCKED.includes(r.credentialError));
const isManagedBackend = (s) => Boolean(s && typeof s === 'object' && (s.mode === 'service' || (s.mode === 'release' && s.state === 'running')));

function applyState(data) {
  if (data?.operation?.action === 'apply-connections' && isInFlight(data.operation)) return APPLY_COPY.applying;
  if (data?.connections?.apply?.state === 'failed' && data.connections.apply.reason === 'credentials_unavailable') {
    const reason = (data?.operation?.action === 'apply-connections' && data.operation.reason) || data?.connections?.apply?.reason || '';
    const map = {
      credential_authorization_cancelled: APPLY_COPY.authorizationCancelled,
      credential_authorization_failed: APPLY_COPY.authorizationDenied,
      credential_keychain_locked: APPLY_COPY.keychainLocked,
      credential_session_unavailable: APPLY_COPY.sessionUnavailable,
      credential_keychain_unavailable: APPLY_COPY.keychainUnavailable,
    };
    return map[reason] || APPLY_COPY.authorization;
  }
  const explicit = typeof data?.connections?.restartRequired === 'boolean' ? data.connections.restartRequired : null;
  const code = explicit === false ? 'idle' : ((explicit === true || connectionsChanged(data)) ? (isManagedBackend(data?.service) ? 'pending' : 'unsupported') : 'idle');
  if (state.applyUnsupported) {
    const st = data?.connections?.apply?.state;
    if (st === 'applied' || st === 'superseded' || (code === 'idle' && data?.service)) {
      state.applyUnsupported = false; state.applyRefusal = null;
    } else {
      return state.applyRefusal ? { ...APPLY_COPY.unsupported, note: state.applyRefusal } : APPLY_COPY.unsupported;
    }
  }
  if (code === 'idle') return APPLY_COPY.idle;
  const byApply = { applied: APPLY_COPY.idle, accepted: APPLY_COPY.applying, waiting: APPLY_COPY.waiting, expired: APPLY_COPY.expired, superseded: APPLY_COPY.superseded, failed: APPLY_COPY.failed };
  if (byApply[data?.connections?.apply?.state]) return byApply[data.connections.apply.state];
  const op = data?.operation;
  if (op?.action === 'apply-connections') {
    if (isInFlight(op)) return APPLY_COPY.applying;
    if (['failed', 'unavailable', 'interrupted'].includes(op.state)) return APPLY_COPY.failed;
    if (op.state === 'waiting') return APPLY_COPY.waiting;
    if (op.state === 'requested' || op.state === 'applied') return APPLY_COPY.restarting;
  }
  return code === 'pending' ? APPLY_COPY.pending : APPLY_COPY.unsupported;
}

function renderApply(data) {
  const info = applyState(data);
  const credPrompt = info.credential === true;
  setText(dom.restartHead, credPrompt
    ? '需要由当前窗口向系统申请读取之前保存的 API Key。'
    : isManagedBackend(data?.service) ? '已连接到本机后台服务，保存配置后会自动生效。' : '当前未连接到运行中的后台服务，配置将在后台服务启动后生效。');
  if (dom.applyVerdict) { setDot(dom.applyVerdictDot, info.tone); setText(dom.applyVerdictWord, info.word); setText(dom.applyVerdictNote, info.note); }
  if (dom.applyButton) { setHidden(dom.applyButton, !credPrompt); dom.applyButton.disabled = !credPrompt || Boolean(state.pendingAction); setText(dom.applyButton, '重新授权并应用'); }
  if (dom.restartPanel) {
    const st = data?.connections?.apply?.state;
    const needShow = credPrompt || credentialAuthPending(data) || (data?.connections?.saved || []).some((r) => r?.credentialError)
      || data?.configuration?.state === 'unavailable' || Boolean(state.applyUnsupported)
      || ['failed', 'expired', 'unsupported'].includes(st) || info.tone === 'bad';
    setHidden(dom.restartPanel, !needShow);
  }
}

async function applyConnections() {
  const data = state.data;
  if (!data || state.pendingAction) return null;
  if (isInFlight(data.operation)) { showToast('当前已有操作正在进行，请稍候再试。', 'error'); return null; }
  state.pendingAction = 'apply-connections';
  state.applyUnsupported = false;
  state.applyRefusal = null;
  if (dom.applyButton) dom.applyButton.disabled = true;
  renderApply(data);
  try {
    const res = await request(API.actions, { method: 'POST', body: { id: actionUUID(), at: Date.now(), action: 'apply-connections' } });
    const op = res?.operation || null;
    if (op) { state.pendingOpId = op.id || null; adoptState({ ...state.data, operation: op }); renderApply(state.data); }
    const isWin = typeof document !== 'undefined' && document.documentElement?.dataset?.platform === 'windows';
    showToast(credentialAuthPending(data)
      ? (isWin ? '正在向系统申请读取之前保存的 API Key，请按系统提示确认。' : '正在向系统申请读取之前保存的 API Key：如弹出 macOS 钥匙串窗口，请点「始终允许」完成一次迁移。')
      : '已提交应用请求，后台服务正在安全应用配置。', 'ok');
    await loadState({ silent: true });
    return op;
  } catch (error) {
    if (error.code === 'NO_KEY' || error.code === 'unauthorized') { clearKey(); stopPolling(); showGate('expired'); return null; }
    if (error.status === 0) { showToast('暂时无法连接后台服务，请刷新状态后再确认是否需要重试。', 'error'); return null; }
    if (['invalid_panel_action', 'apply_unavailable', 'apply_connections_unavailable', 'service_unavailable', 'unmanaged_service', 'method_not_allowed', 'not_found'].includes(error.code)) {
      state.applyUnsupported = true;
      state.applyRefusal = APPLY_REFUSAL[error.reason] || null;
      setDot(dom.applyVerdictDot, APPLY_COPY.unsupported.tone);
      setText(dom.applyVerdictWord, APPLY_COPY.unsupported.word);
      setText(dom.applyVerdictNote, state.applyRefusal || APPLY_COPY.unsupported.note);
      showToast('配置已保存，但当前后台服务未运行，暂无法自动应用。', 'error');
      return null;
    }
    showToast(error.message || '应用请求未完成，请稍后重试。', 'error');
    await loadState({ silent: true });
    return null;
  } finally {
    if (state.pendingAction === 'apply-connections') state.pendingAction = null;
    if (state.data) renderApply(state.data);
  }
}

function renderConnection() {
  const data = state.data;
  if (!data) return;
  const config = data.configuration || {};
  setText(dom.restartState, config.state === 'unavailable' ? '当前无法读取配置文件，修正后再保存。'
    : connectionsChanged(data) ? '服务商或模型配置已保存，正在等待后台生效。'
      : config.state === 'ready' ? '当前配置已生效。' : '配置已更新，应用后生效。');
  renderApply(data);
  setText(dom.restartFile, (config.file || '—') + ' · 版本 ' + shortRev(data.revision));
  renderConnections();
}

/* ---------- 服务商卡片列表（Keyed 复用 + 行内勾选器增量更新，根治 B9） ---------- */

function connectionKeyText(row) {
  if (row.apiKey) return '已输入新 API Key（待保存）';
  if (row.accountLogin) return row.apiKeySet ? '账号已登录' : '请重新登录';
  if (row.apiKeySet) return 'API Key 已就绪';
  const code = row.credentialError;
  if (!code) {
    const optionalKey = typeof allowsOptionalApiKey === 'function' && allowsOptionalApiKey(row.providerPresetId, row.baseURL, state.providers);
    return optionalKey ? '本机服务（无需 API Key）' : '尚未设置 API Key';
  }
  if (CREDENTIAL_VAULT_BLOCKED.includes(code)) return '已保存的 API Key 需要系统授权，请点击下方「重新授权并应用」';
  if (code === 'credential_master_key_invalid') return '本机加密密钥异常，请保留应用数据并按下方提示恢复';
  return '已保存的 API Key 无法读取，请点击编辑重新填写后保存';
}

const savedUpstreamsFor = (cid) => new Set(((state.data?.models) || []).filter((m) => m && m.connectionId === cid).map((m) => m.upstreamModelId || m.id));

function buildConnectionRowBody(row, modelCount) {
  const main = el('div', 'conn-row__main');
  const title = el('p', 'conn-row__name');
  title.append(el('span', '', row.legacy ? '旧版单服务商' : (row.name || row.id)));
  if (row.legacy) title.append(el('span', 'tag', '兼容'));
  const url = el('p', 'conn-row__url mono', row.baseURL || '—');
  url.setAttribute('title', row.baseURL || '');
  main.append(title, url);

  const meta = el('div', 'conn-row__meta');
  const keyState = el('p', 'conn-row__line');
  const dot = el('span', 'dot');
  const optionalKey = !row.credentialError && typeof allowsOptionalApiKey === 'function'
    && allowsOptionalApiKey(row.providerPresetId, row.baseURL, state.providers);
  dot.dataset.tone = row.apiKeySet || row.apiKey || optionalKey ? 'ok' : 'warn';
  keyState.append(dot, el('span', '', connectionKeyText(row)));
  meta.append(keyState, el('p', 'conn-row__line muted', (modelCount === null ? '模型数量未知' : modelCount + ' 个模型') + ' · ' + connectionProtocolText(row)));

  const check = state.connChecks[row.id];
  const checkLine = el('p', 'conn-row__line conn-row__check');
  const checkDot = el('span', 'dot');
  let checkMsg = '未测试';
  if (!check) checkDot.dataset.tone = 'neutral';
  else if (check.busy) { checkDot.dataset.tone = 'warn'; checkMsg = '正在测试连接…'; }
  else if (check.state === 'passed' || check.ok === true) {
    checkDot.dataset.tone = 'ok';
    checkMsg = check.message || ('连接正常' + (check.detectedProtocol ? '（' + protocolLabel(check.detectedProtocol) + '）' : '') + (Number.isInteger(check.modelCount) && check.modelCount > 0 ? ' · ' + check.modelCount + ' 个模型' : '') + (Number.isFinite(check.ms) ? ' · ' + fmtMs(check.ms) : ''));
  } else {
    checkDot.dataset.tone = 'bad';
    checkMsg = check.message || ('连接测试失败：' + (upstreamReasonText(check.reason) || '无法连接到该服务商'));
  }
  checkLine.append(checkDot, el('span', '', checkMsg));
  meta.append(checkLine);

  const actions = el('div', 'conn-row__actions');
  if (!row.legacy) {
    const busyRow = state.connsSaving || state.connDeletingId === row.id;
    const pickerOpen = Boolean(state.connPicker?.connectionId === row.id);
    const manageBtn = el('button', 'btn btn--outline btn--sm conn-row__manage-btn');
    manageBtn.type = 'button';
    manageBtn.dataset.connectionModels = row.id;
    manageBtn.disabled = busyRow;
    manageBtn.setAttribute('aria-expanded', String(pickerOpen));
    if (typeof iconUse === 'function' && typeof document !== 'undefined' && typeof document.createElementNS === 'function') {
      manageBtn.append(iconUse('i-layers'));
    }
    manageBtn.append(el('span', 'btn__label', '管理模型'));
    actions.append(manageBtn);

    const addBtn = (text, key, val, opts = {}) => {
      const btn = el('button', 'btn btn--quiet btn--sm', text);
      btn.type = 'button';
      btn.dataset[key] = val;
      btn.disabled = Boolean(opts.disabled);
      if (opts.expanded !== undefined) btn.setAttribute('aria-expanded', String(opts.expanded));
      actions.append(btn);
    };
    addBtn(check?.busy ? '测试中…' : '测试连接', 'connectionCheck', row.id, { disabled: Boolean(check?.busy) || busyRow });
    if (row.accountLogin || (!row.apiKeySet && !row.apiKey && ['opencode-go', 'opencode-zen', 'opendesign'].includes(row.providerPresetId) && loginProvider(row))) {
      addBtn(row.accountLogin ? '重新登录' : '登录', 'connectionLogin', row.id, { disabled: busyRow });
    }
    addBtn('编辑', 'connectionEdit', row.id, { disabled: busyRow });
    addBtn('移除', 'connectionRemove', row.id, { disabled: busyRow });
  } else {
    actions.append(el('span', 'hint hint--inline', '旧版配置仍在使用'));
  }
  return [main, meta, actions];
}

function buildConnectionDeleteConfirm(row, modelCount) {
  const label = row.name || row.id;
  const deleting = state.connDeletingId === row.id;
  const confirm = el('div', 'inline-confirm conn-row__confirm');
  confirm.setAttribute('role', 'region');
  confirm.setAttribute('aria-label', '确认移除服务商');
  confirm.append(el('p', 'inline-confirm__text', modelCount > 0
    ? '将一并移除「' + label + '」及名下 ' + modelCount + ' 个模型，并自动清理相关的备用设置与子代理引用。确认移除？'
    : '确认移除服务商「' + label + '」？'));
  const actions = el('div', 'inline-confirm__actions');
  const okBtn = el('button', 'btn btn--danger btn--sm', deleting ? '正在移除…' : (modelCount > 0 ? '一并移除' : '确认移除'));
  okBtn.type = 'button'; okBtn.dataset.connectionRemoveConfirm = row.id; okBtn.disabled = deleting;
  const cancelBtn = el('button', 'btn btn--quiet btn--sm', '取消');
  cancelBtn.type = 'button'; cancelBtn.dataset.connectionRemoveCancel = row.id; cancelBtn.disabled = deleting;
  actions.append(okBtn, cancelBtn);
  confirm.append(actions);
  return confirm;
}

function syncConnectionRow(existingLi, row, modelCount) {
  const cp = state.connPicker || {};
  const inlinePickerEnabled = !dom.providerModal;
  const pickerOpen = inlinePickerEnabled && !row.legacy && cp.connectionId === row.id;
  const deleteOpen = !row.legacy && state.connDeleteId === row.id;
  const headerSig = JSON.stringify([row, modelCount, state.connsSaving, state.connDeletingId === row.id, state.connChecks[row.id] || null, pickerOpen, deleteOpen, Boolean(state.providerModal?.open && state.providerModal.connectionId === row.id)]);

  let li = existingLi;
  if (!li) { li = el('li', 'conn-row'); li.dataset.connectionId = row.id || ''; if (row.legacy) li.dataset.legacy = 'true'; }
  li.dataset.clickable = row.legacy ? 'false' : 'true';
  const existingPicker = li.querySelector?.(`[data-conn-picker="${row.id}"]`) || null;

  if (li.dataset.rowHeaderSig !== headerSig) {
    li.dataset.rowHeaderSig = headerSig;
    const nodes = buildConnectionRowBody(row, modelCount);
    if (deleteOpen) nodes.push(buildConnectionDeleteConfirm(row, modelCount));
    if (pickerOpen) {
      const savedSet = savedUpstreamsFor(row.id);
      if (existingPicker) { syncConnectionPickerPanel(existingPicker, cp, savedSet); nodes.push(existingPicker); }
      else nodes.push(buildConnectionPickerPanel(row, cp, savedSet));
    }
    li.replaceChildren(...nodes);
  } else if (pickerOpen) {
    const savedSet = savedUpstreamsFor(row.id);
    if (existingPicker) syncConnectionPickerPanel(existingPicker, cp, savedSet);
    else li.append(buildConnectionPickerPanel(row, cp, savedSet));
  } else if (existingPicker) {
    existingPicker.remove();
  }
  return li;
}

function renderConnections() {
  ensureImeEnterGuard();
  const data = state.data;
  if (!data) return;
  const available = connectionsAvailable(data);
  setHidden(dom.connsUnavailable, available);
  if (!available) {
    for (const node of [dom.connsList, dom.connsEmpty, dom.connEditor, dom.connsSave, dom.connsAdd, dom.connsReset, dom.connsDiff]) setHidden(node, true);
    return;
  }

  const rows = state.conns.draft || [];
  setHidden(dom.connsList, false);
  setHidden(dom.connsEmpty, rows.some((r) => !r.legacy));
  setHidden(dom.connsAdd, false);
  setHidden(dom.connsDiff, true);

  const blocked = data.configuration?.state === 'unavailable';
  const dirty = connectionsDirty();
  state.conns.dirty = dirty;
  if (dom.connsSave) { dom.connsSave.disabled = !dirty || state.connsSaving || blocked; setText(dom.connsSave, state.connsSaving ? '正在保存…' : '保存'); }
  if (dom.connsAdd) dom.connsAdd.disabled = state.connsSaving || Boolean(state.connDeletingId) || blocked;
  if (dom.connsReset) dom.connsReset.disabled = !dirty || state.connsSaving;
  if (dom.connsDraft) { setText(dom.connsDraft, blocked ? '当前无法读取配置文件' : (dirty ? '有未保存的修改' : '已保存')); dom.connsDraft.dataset.dirty = String(dirty); }
  if (dom.connsErrors) renderErrorList(dom.connsErrors, state.conns.errors || []);

  if (dom.connsList) {
    const counts = {};
    for (const m of (data.models || [])) if (m?.connectionId) counts[m.connectionId] = (counts[m.connectionId] || 0) + 1;
    const byId = new Map();
    for (const child of Array.from(dom.connsList.children || [])) if (child?.dataset?.connectionId !== undefined) byId.set(child.dataset.connectionId, child);
    const desired = rows.map((row) => syncConnectionRow(byId.get(row.id || '') || null, row, row.legacy ? row.modelCount : (counts[row.id] ?? row.modelCount ?? 0)));
    reconcileKeyedChildren(dom.connsList, desired);
  }
  renderConnectionEditor();
  if (typeof renderProviderModal === 'function') renderProviderModal();
}

function renderProviderModal() {
  if (!dom.providerModal) return;
  const pm = state.providerModal || { open: false, connectionId: null, tab: 'models' };
  const hasModels = Boolean(state.connPicker?.connectionId);
  const hasEditor = Boolean(state.conns?.editing);
  const open = Boolean(pm.open && (hasModels || hasEditor));
  setHidden(dom.providerModal, !open);
  if (!open) {
    dom.pmModelsHost?.replaceChildren();
    return;
  }
  const connId = pm.connectionId || state.connPicker?.connectionId || state.conns?.editing?.originalId || '';
  const row = connId ? findConnectionRow(connId) : null;
  const tab = (pm.tab === 'settings' || !row) ? 'settings' : 'models';
  const named = (state.conns?.draft || connectionRowsOf(state.data) || []).filter((r) => r && !r.legacy);

  setText(dom.providerModalTitle, row ? (row.name || row.id) : (state.conns?.editing?.originalId ? '编辑服务商' : '添加服务商'));
  setText(dom.providerModalSub, row ? [row.baseURL, connectionProtocolText(row)].filter(Boolean).join(' · ') : '配置服务商接口地址、密钥与协议格式');
  if (dom.pmProviderSelect) {
    const showSelect = Boolean(row && named.length > 1);
    setHidden(dom.pmProviderSelect, !showSelect);
    if (showSelect) {
      syncSelectOptions(dom.pmProviderSelect, named.map((r) => ({ value: r.id, label: r.name || r.id })), row.id);
    }
    dom.pmProviderSelect.disabled = Boolean(state.connPicker?.saving || state.connsSaving);
  }
  if (dom.pmTabs) setHidden(dom.pmTabs, !row);
  if (dom.pmTabModels) dom.pmTabModels.setAttribute('aria-selected', String(tab === 'models'));
  if (dom.pmTabSettings) dom.pmTabSettings.setAttribute('aria-selected', String(tab === 'settings'));
  setHidden(dom.pmPaneModels, tab !== 'models');
  setHidden(dom.pmPaneSettings, tab !== 'settings');

  if (tab === 'models' && row && state.connPicker?.connectionId === row.id && dom.pmModelsHost) {
    const savedSet = savedUpstreamsFor(row.id);
    const existing = dom.pmModelsHost.querySelector?.(`[data-conn-picker="${row.id}"]`) || null;
    if (existing) syncConnectionPickerPanel(existing, state.connPicker, savedSet);
    else dom.pmModelsHost.replaceChildren(buildConnectionPickerPanel(row, state.connPicker, savedSet, { modal: true }));
  }
}

function closeProviderModal() {
  if (state.connPicker?.saving || state.connsSaving) return;
  state.composing = false;
  state.providerModal = { open: false, connectionId: null, tab: 'models' };
  state.connPicker = resetConnPickerState((state.connPicker?.seq || 0) + 1);
  state.conns.editing = null;
  if (state.data) { state.conns.draft = connectionDraftFrom(state.data); state.conns.dirty = false; }
  setConnErrors([]);
  renderProbeNote(dom.ceProbeResult, null);
  setHidden(dom.ceGotoModelsRow, true);
  renderConnections();
  renderProviderModal();
}

function switchProviderModalTab(tab) {
  const pm = state.providerModal || {};
  const cid = pm.connectionId || state.connPicker?.connectionId || state.conns?.editing?.originalId || '';
  const row = cid ? findConnectionRow(cid) : null;
  if (!row) return;
  if (tab === 'settings') {
    openConnectionEditor(row);
    return;
  }
  if (state.conns.editing) {
    state.conns.editing = null;
    if (state.data) { state.conns.draft = connectionDraftFrom(state.data); state.conns.dirty = false; }
    setConnErrors([]);
    renderProbeNote(dom.ceProbeResult, null);
    setHidden(dom.ceGotoModelsRow, true);
  }
  openConnectionModelPicker(row.id);
}

function switchProviderModalConnection(nextId) {
  const row = findConnectionRow(nextId);
  if (!row) return;
  const tab = state.providerModal?.tab === 'settings' ? 'settings' : 'models';
  if (tab === 'settings') {
    openConnectionEditor(row);
  } else {
    openConnectionModelPicker(row.id);
  }
}

async function gotoModelsFromConnectionEditor() {
  const editing = state.conns.editing;
  if (!editing || !editing.originalId) return;
  const cid = editing.originalId;
  if (connEditorDirty()) {
    await saveConnections();
    if (state.conns.editing || state.conns.errors?.length) return;
  } else {
    state.conns.editing = null;
    setConnErrors([]);
    renderProbeNote(dom.ceProbeResult, null);
    setHidden(dom.ceGotoModelsRow, true);
  }
  openConnectionModelPicker(cid);
}

function renderConnectionEditor({ force = false } = {}) {
  const editing = state.conns.editing;
  if (!editing) { setHidden(dom.connEditor, true); return; }
  setHidden(dom.connEditor, false);
  setText(dom.connEditorTitle, editing.originalId ? '编辑服务商' : '添加服务商');
  const draft = editing.draft;
  const syncVal = (node, val) => { if (node && (force || !isInputActive(node)) && node.value !== val) node.value = val; };
  syncVal(dom.ceName, draft.name || '');
  syncVal(dom.ceId, draft.id || '');
  if (dom.ceId) dom.ceId.disabled = Boolean(editing.originalId);
  syncVal(dom.ceBase, draft.baseURL || '');
  syncVal(dom.ceKeyEnv, draft.apiKeyEnv || '');
  if (dom.ceProxyPolicy && (force || !isInputActive(dom.ceProxyPolicy))) {
    const nextPolicy = ['direct', 'proxy'].includes(draft.proxyPolicy) ? draft.proxyPolicy : 'system';
    if (dom.ceProxyPolicy.value !== nextPolicy) dom.ceProxyPolicy.value = nextPolicy;
  }

  const draftProto = connectionProtocol(draft);
  const mode = editing.protocolMode || (draft.upstreamProtocol === 'anthropic' ? 'anthropic' : (draftProto || ''));
  if (dom.ceProtoAuto) dom.ceProtoAuto.checked = mode === 'auto';
  if (dom.ceChat) dom.ceChat.checked = mode === 'chat';
  if (dom.ceResponses) dom.ceResponses.checked = mode === 'responses';
  if (dom.ceAnthropic) dom.ceAnthropic.checked = mode === 'anthropic';
  setText(dom.ceProtocolHint, mode === 'anthropic'
    ? '使用 Anthropic Messages 接口（连接类型：' + protocolLabel(draftProto || 'chat') + '）。'
    : draftProto ? '当前接口类型：' + protocolLabel(draftProto) + '。'
      : mode === 'auto' ? '已设为自动识别，点击「测试连接并获取模型」会自动判断并填好。'
        : editing.originalId ? '继续沿用原有接口设置；仅修改名称或 API Key 可直接保存。' : '请选择一种接口类型，或选「自动识别」后测试连接。');

  if (dom.cePreset && (force || !isInputActive(dom.cePreset))) syncGroupedPresetOptions(dom.cePreset, draft.providerPresetId || '');
  const preset = providerPreset(draft.providerPresetId);
  if (dom.cePresetHint) {
    const notes = Array.isArray(preset?.notes) ? preset.notes[0] : (preset?.notes || '');
    const gwHint = preset?.requiresGateway === true ? ' · 这家服务商需要保持在「本机网关模式」使用' : '';
    setText(dom.cePresetHint, preset
      ? '已自动匹配「' + (preset.name || preset.id) + '」地址' + (notes ? ' · ' + notes : '') + gwHint
      : '选择常用服务商会自动填好接口地址；自定义服务商请展开下方高级设置填写。');
  }
  const localPreset = presetSupportsOptionalApiKey(preset, state.providers);
  const optKey = allowsOptionalApiKey(preset, draft.baseURL, state.providers);
  setText(dom.ceKeyHint, editing.originalId
    ? '已保存的 API Key 不会显示原文；未改地址时留空即保持原密钥。'
    : optKey ? '本机地址（如 localhost 或 127.0.0.1）可留空 API Key；若本机开启了鉴权也可填写。'
      : localPreset ? '当前地址不是本机地址，必须填写 API Key；仅加密保存在本机，保存后不会再次显示原文。'
        : 'API Key 仅加密保存在本机，保存后不会再次显示原文。');
  if (dom.ceKey) {
    if (force || (!editing.keyEdited && !isInputActive(dom.ceKey))) dom.ceKey.value = '';
    dom.ceKey.placeholder = editing.originalId ? '留空保持现有 API Key' : (optKey ? '可留空（本机免密运行）' : 'sk-…');
  }
  renderProbeNote(dom.ceProbeResult, editing.probeResult || null);
  if (dom.ceGotoModelsRow && dom.ceGotoModels) {
    const showGoto = Boolean(editing.originalId && editing.discoveredCount > 0 && !editing.discovering);
    setHidden(dom.ceGotoModelsRow, !showGoto);
    if (showGoto) setText(dom.ceGotoModels, '去选择已获取的 ' + fmtCount(editing.discoveredCount) + ' 个模型 →');
  }
  if (dom.connEditorErrors) renderErrorList(dom.connEditorErrors, editing.errors || []);
  else if (dom.connsErrors && editing.errors?.length) renderErrorList(dom.connsErrors, editing.errors);
  if (dom.connEditorTest) {
    dom.connEditorTest.disabled = editing.discovering === true;
    setText(dom.connEditorTest, editing.discovering ? '正在测试连接…' : '测试连接并获取模型');
    setHidden(dom.connEditorTest, false);
  }
}

/* ---------- 保存与级联移除服务商 ---------- */

async function saveConnections() {
  const data = state.data;
  if (!data || state.connsSaving) return;
  if (data.configuration?.state === 'unavailable') { showToast('当前无法读取配置文件，暂不能保存。', 'error'); return; }
  if (state.conns.editing) { applyConnectionEditor(); if (state.conns.editing) return; }
  const payload = connectionPayload(state.conns.draft);
  if (!payload.length) { showToast('请至少保留一家服务商。', 'error'); return; }
  const savedIds = new Set((connectionDraftFrom(data) || []).filter((r) => r.secretSet || r.apiKeySet).map((r) => r.id));
  const needsKey = [];
  for (const row of payload.filter((r) => !r.apiKey)) {
    if (savedIds.has(row.id)) continue;
    if (allowsOptionalApiKey(providerPreset(row.providerPresetId), row.baseURL, state.providers)) { row.apiKey = 'local'; continue; }
    needsKey.push(row);
  }
  if (needsKey.length) {
    setConnErrors(['服务商「' + needsKey.map((r) => r.name || r.id).join('、') + '」尚未填写 API Key。新添加的服务商必须填写，已保存的留空可保留原密钥。']);
    return;
  }

  state.connsSaving = true;
  const epoch = state.stateReadEpoch;
  const key = state.key;
  const current = () => epoch === state.stateReadEpoch && key === state.key;
  renderConnections();
  renderActions(data);
  try {
    const res = await request(API.workspace, { method: 'POST', body: { revision: state.conns.baseRevision ?? data.revision, connections: payload, models: data.models } });
    if (!current()) return;
    state.connsSaving = false;
    if (res?.state) {
      syncSavedConnectionsState(res.state);
      if (state.providerModal?.tab === 'settings') state.providerModal = { open: false, connectionId: null, tab: 'models' };
      renderAll();
      showToast('已保存，正在自动同步到 Kimi Work。', 'ok');
    }
    else { await loadState({ silent: true }); if (current()) showToast('配置已提交，状态已刷新。', 'ok'); }
  } catch (error) {
    if (!current()) return;
    state.connsSaving = false;
    if (error.code === 'credentials_file_unavailable') {
      setConnErrors(['当前启动环境无法写入本机加密密钥存储，API Key 未保存。请通过桌面应用重新打开后再试。']);
      if (dom.ceKey) dom.ceKey.value = '';
      showToast('无法保存 API Key，请从桌面应用重新打开后再试。', 'error');
      renderConnections();
      return;
    }
    if (error.code === 'connection_in_use' || ((error.status === 409 || error.status === 400) && Array.isArray(error.models) && error.models.length)) {
      const msg = error.code === 'connection_in_use'
        ? ('还有模型正在使用这家服务商：' + (error.models || []).map((id) => catalogModelLabel(state.data, id)).join('、') + '。请先切换这些模型的服务商，或直接点「移除」一并清理。')
        : formatApiErrorWithModels(error, '有模型正在使用这家服务商，未保存修改。');
      setConnErrors([msg]);
      showToast(msg, 'error');
      renderConnections();
      return;
    }
    await handleSaveFailure(error, 'connections');
  } finally {
    if (current()) { state.connsSaving = false; if (state.data) { renderConnections(); renderActions(state.data); } }
  }
}

function requestConnectionDelete(id) {
  if (!id || state.connDeletingId) return;
  if (state.connPicker?.connectionId === id) closeConnectionModelPicker({ render: false });
  state.connDeleteId = id;
  setConnErrors([]);
  renderConnections();
}

function cancelConnectionDelete() {
  if (!state.connDeleteId) return;
  state.connDeleteId = null;
  renderConnections();
}

async function confirmConnectionDelete(id) {
  const data = state.data;
  if (!data || !id || state.connDeletingId) return false;
  state.connDeletingId = id;
  setConnErrors([]);
  renderConnections();
  const epoch = state.stateReadEpoch;
  const key = state.key;
  const current = () => epoch === state.stateReadEpoch && key === state.key;
  try {
    const res = await request(API.connectionsDelete, { method: 'POST', body: { revision: data.revision, connectionId: id, cascade: true } });
    if (!current()) return false;
    state.connDeleteId = null;
    state.connDeletingId = null;
    if (typeof invalidateConnectionCatalogCache === 'function') invalidateConnectionCatalogCache(id);
    if (state.connUpstreamProtocols) delete state.connUpstreamProtocols[id];
    if (state.conns.editing?.originalId === id) state.conns.editing = null;
    if (state.connPicker?.connectionId === id) closeConnectionModelPicker({ render: false });
    if (state.providerModal?.connectionId === id) state.providerModal = { open: false, connectionId: null, tab: 'models' };
    if (res?.state) { syncSavedConnectionsState(res.state); renderAll(); }
    else { await loadState({ silent: true }); if (!current()) return false; }
    const raw = Array.isArray(res?.removed?.models) ? res.removed.models.length : Number(res?.removed?.modelCount ?? res?.removed?.models ?? 0);
    const count = Number.isFinite(raw) ? raw : 0;
    showToast(count > 0 ? '已移除服务商及名下 ' + fmtCount(count) + ' 个模型，正在自动同步到 Kimi Work。' : '已移除服务商，正在自动同步到 Kimi Work。', 'ok');
    return true;
  } catch (error) {
    if (!current()) return false;
    state.connDeletingId = null;
    /* B12 修复：单一错误出口，避免连续弹两次错误提示。 */
    await handleSaveFailure(error, 'connections');
    if (current()) renderConnections();
    return false;
  } finally {
    if (current()) { state.connDeletingId = null; if (state.data) renderConnections(); }
  }
}

/* ---------- 服务商行内模型勾选器 ---------- */

function resetConnPickerState(seq = (state.connPicker?.seq || 0) + 1) {
  return { connectionId: null, loading: false, saving: false, query: '', models: [], selectedIds: [], baseSavedIds: [], error: '', sourceNote: '', seq, detectedProtocol: null, detectedUpstreamProtocol: '' };
}

function closeConnectionModelPicker({ render = true } = {}) {
  state.connPicker = resetConnPickerState((state.connPicker?.seq || 0) + 1);
  if (state.providerModal?.tab === 'models') {
    state.providerModal = { open: false, connectionId: null, tab: 'models' };
  }
  if (render) {
    renderConnections();
    if (typeof renderProviderModal === 'function') renderProviderModal();
  }
}

const findConnectionRow = (id) => (state.conns.draft || []).find((r) => r && !r.legacy && r.id === id)
  || (connectionRowsOf(state.data) || []).find((r) => r && !r.legacy && r.id === id) || null;

function syncConnectionPickerDom({ selectionOnly = false } = {}) {
  const cp = state.connPicker;
  if (!cp?.connectionId) return;
  const host = dom.pmModelsHost?.querySelector?.(`[data-conn-picker="${cp.connectionId}"]`)
    || dom.connsList?.querySelector?.(`[data-conn-picker="${cp.connectionId}"]`);
  if (host) syncConnectionPickerPanel(host, cp, savedUpstreamsFor(cp.connectionId), { selectionOnly });
}

async function fetchConnectionPickerModels(id, seq, connRow) {
  if (!state.data || !connRow) return;
  const epoch = state.stateReadEpoch;
  const key = state.key;
  const alive = () => state.connPicker?.connectionId === id && state.connPicker.seq === seq && epoch === state.stateReadEpoch && key === state.key;

  const out = await probeAndMergeCatalog({
    requestFn: request, apiProbe: connRow.accountLogin ? '' : API.connectionsProbe, apiDiscovery: API.discovery,
    body: { connectionId: id }, discoveryBody: { revision: state.data?.revision, connectionId: id },
    presetId: connRow.providerPresetId, providers: state.providers, connection: connRow,
    savedModels: state.data.models, connectionId: id, sameEndpoint: true,
    protocolMode: connectionDefaultUpstreamProtocol(id) === 'anthropic' ? 'anthropic' : (connectionProtocol(connRow) || 'auto'),
    allowPresetFallback: true,
  });
  if (!alive()) return;

  const savedForConn = (state.data?.models || []).filter((m) => m && m.connectionId === id);
  const latestSavedIds = Array.from(new Set(savedForConn.map((m) => m.upstreamModelId || m.id).filter(Boolean)));
  const prevBase = new Set(state.connPicker.baseSavedIds || []);
  const nextSelected = new Set(state.connPicker.selectedIds || []);
  for (const uid of latestSavedIds) if (!prevBase.has(uid)) nextSelected.add(uid);
  state.connPicker.baseSavedIds = latestSavedIds;
  state.connPicker.selectedIds = Array.from(nextSelected);

  const merged = [];
  const seen = new Set();
  for (const m of (state.connPicker.models || []).filter((r) => r?.manualAdded === true)) {
    const uid = m.upstreamModelId || m.id;
    if (uid && !seen.has(uid)) { seen.add(uid); merged.push(m); }
  }
  const remoteRows = [];
  for (const item of out.models) {
    const uid = item.upstreamModelId || item.id;
    if (uid && !seen.has(uid)) { seen.add(uid); remoteRows.push(item); }
  }
  for (const saved of savedForConn) {
    const uid = saved.upstreamModelId || saved.id;
    if (uid && !seen.has(uid)) { seen.add(uid); merged.push({ ...savedOnboardModelRow(saved), savedOnly: true }); }
  }
  merged.push(...remoteRows);

  const hasRemote = out.models.length > 0 && !out.usedFallback;
  const usedPreset = out.models.length > 0 && out.usedFallback;
  const presetFallbackNote = out.errorMessage
    ? '在线列表暂不可用（' + out.errorMessage.replace(/[。.]$/, '') + '），已加载 ' + fmtCount(out.models.length) + ' 个内置推荐模型；可点「刷新列表」重试，或直接勾选 / 手动输入添加。'
    : '未获取到在线列表，已加载 ' + fmtCount(out.models.length) + ' 个内置推荐模型；可点「刷新列表」重试，或直接勾选 / 手动输入添加。';
  if ((hasRemote || usedPreset) && typeof cacheConnectionCatalog === 'function') {
    cacheConnectionCatalog(id, connRow.baseURL, {
      models: out.models, checkedAt: out.checkedAt, fallback: usedPreset,
      detectedProtocol: out.detectedProtocol || connectionProtocol(connRow),
      detectedUpstreamProtocol: out.effectiveUpstream || connectionDefaultUpstreamProtocol(id),
    });
  }
  Object.assign(state.connPicker, {
    loading: false,
    models: merged,
    detectedProtocol: out.detectedProtocol || connectionProtocol(connRow),
    detectedUpstreamProtocol: out.effectiveUpstream || connectionDefaultUpstreamProtocol(id),
    error: !hasRemote && !usedPreset && out.errorMessage ? out.errorMessage : '',
    sourceNote: hasRemote
      ? '已从服务商获取 ' + fmtCount(out.models.length) + ' 个可用模型。'
      : usedPreset
        ? presetFallbackNote
        : (merged.length ? '当前显示已启用的 ' + fmtCount(merged.length) + ' 个模型，可点「刷新列表」重试，或直接手动输入添加。' : '暂未获取到模型列表，可直接在上方的输入框手动输入模型名称添加。'),
  });
  syncConnectionPickerDom();
}

function openConnectionModelPicker(id, { forceRefresh = false } = {}) {
  const connRow = state.data && id ? findConnectionRow(id) : null;
  if (!connRow) return;
  state.connDeleteId = null;
  if (dom.providerModal) {
    state.conns.editing = null;
    state.providerModal = { open: true, connectionId: id, tab: 'models' };
  }
  const savedForConn = (state.data?.models || []).filter((m) => m && m.connectionId === id);
  const savedIds = Array.from(savedUpstreamsFor(id)).filter(Boolean);
  const seq = (state.connPicker?.seq || 0) + 1;
  const cached = !forceRefresh && state.connCatalogCache?.[id] && state.connCatalogCache[id].baseURL === String(connRow.baseURL || '').trim()
    ? state.connCatalogCache[id]
    : null;

  if (cached && Array.isArray(cached.models) && cached.models.length) {
    const merged = [];
    const seen = new Set();
    for (const saved of savedForConn) {
      const uid = saved.upstreamModelId || saved.id;
      if (uid && !seen.has(uid) && !cached.models.some((r) => (r.upstreamModelId || r.id) === uid)) {
        seen.add(uid);
        merged.push({ ...savedOnboardModelRow(saved), savedOnly: true });
      }
    }
    for (const item of cached.models) {
      const uid = item.upstreamModelId || item.id;
      if (uid && !seen.has(uid)) { seen.add(uid); merged.push(item); }
    }
    state.connPicker = {
      connectionId: id, loading: false, saving: false, query: '', models: merged,
      selectedIds: savedIds.slice(), baseSavedIds: savedIds.slice(), error: '',
      sourceNote: cached.fallback
        ? '已加载 ' + fmtCount(cached.models.length) + ' 个内置推荐模型（可点「刷新列表」重新拉取）。'
        : '已加载上次获取的 ' + fmtCount(cached.models.length) + ' 个模型（可点「刷新列表」重新拉取）。',
      seq,
      detectedProtocol: cached.detectedProtocol || connectionProtocol(connRow),
      detectedUpstreamProtocol: cached.detectedUpstreamProtocol || connectionDefaultUpstreamProtocol(id),
    };
    renderConnections();
    if (typeof renderProviderModal === 'function') renderProviderModal();
    return;
  }

  state.connPicker = {
    connectionId: id, loading: true, saving: false, query: '', models: [],
    selectedIds: savedIds.slice(), baseSavedIds: savedIds.slice(), error: '', sourceNote: '正在获取模型列表…',
    seq, detectedProtocol: connectionProtocol(connRow), detectedUpstreamProtocol: connectionDefaultUpstreamProtocol(id),
  };
  renderConnections();
  if (typeof renderProviderModal === 'function') renderProviderModal();
  void fetchConnectionPickerModels(id, seq, connRow);
}

function selectFeaturedConnectionPickerModels() {
  const cp = state.connPicker;
  if (!cp?.connectionId || cp.loading || cp.saving) return;
  const featured = (cp.models || []).filter((r) => r?.featured === true).map((r) => r.upstreamModelId || r.id).filter(Boolean);
  if (!featured.length) return;
  cp.selectedIds = Array.from(new Set(featured));
  syncConnectionPickerDom({ selectionOnly: true });
}

function toggleConnectionModelPicker(id) {
  if (state.connPicker?.connectionId === id) closeConnectionModelPicker();
  else openConnectionModelPicker(id);
}

function reloadConnectionModelPicker(id) {
  const cp = state.connPicker;
  if (!cp || cp.connectionId !== id || cp.loading || cp.saving) return;
  const connRow = findConnectionRow(id);
  if (!connRow) return;
  const latestSavedIds = Array.from(savedUpstreamsFor(id)).filter(Boolean);
  const prevBase = new Set(cp.baseSavedIds || []);
  const nextSelected = new Set(cp.selectedIds || []);
  for (const uid of latestSavedIds) if (!prevBase.has(uid)) nextSelected.add(uid);
  const seq = (cp.seq || 0) + 1;
  Object.assign(cp, { baseSavedIds: latestSavedIds, selectedIds: Array.from(nextSelected), seq, loading: true, error: '', sourceNote: '正在重新获取模型列表…' });
  syncConnectionPickerDom();
  void fetchConnectionPickerModels(id, seq, connRow);
}

function setConnectionPickerQuery(value) {
  if (!state.connPicker?.connectionId) return;
  state.connPicker.query = String(value || '');
  syncConnectionPickerDom();
}

function toggleConnectionPickerItem(upstreamId, checked) {
  const cp = state.connPicker;
  if (!cp?.connectionId || !upstreamId) return;
  const set = new Set(cp.selectedIds || []);
  if (checked) set.add(upstreamId); else set.delete(upstreamId);
  cp.selectedIds = Array.from(set);
  syncConnectionPickerDom({ selectionOnly: true });
}

function toggleConnectionPickerSelectAll() {
  const cp = state.connPicker;
  if (!cp?.connectionId || cp.loading || cp.saving) return;
  const visible = filterCatalogRows(cp.models, cp.query);
  if (!visible.length) return;
  const set = new Set(cp.selectedIds || []);
  const all = visible.every((r) => set.has(r.upstreamModelId || r.id));
  for (const r of visible) { const uid = r.upstreamModelId || r.id; if (all) set.delete(uid); else set.add(uid); }
  cp.selectedIds = Array.from(set);
  syncConnectionPickerDom({ selectionOnly: true });
}

function addConnectionPickerCustomModel(connectionId, rawId) {
  if (state.composing) return null;
  const cp = state.connPicker;
  if (!cp || cp.connectionId !== connectionId || cp.saving) return null;
  const checked = validateCustomModelId(rawId);
  if (checked.error) { showToast(checked.error, 'error'); return null; }
  const uid = checked.value;
  const connRow = findConnectionRow(connectionId);
  const existing = (cp.models || []).find((r) => r && (r.upstreamModelId === uid || r.id === uid));
  const set = new Set(cp.selectedIds || []);
  set.add(uid);
  cp.selectedIds = Array.from(set);
  let targetRow = existing || null;
  if (!existing) {
    const presetId = connRow?.providerPresetId || '';
    const isAnthropic = cp.detectedUpstreamProtocol === 'anthropic' || connRow?.upstreamProtocol === 'anthropic'
      || connectionDefaultUpstreamProtocol(connectionId) === 'anthropic' || isAnthropicPreset(providerPreset(presetId));
    targetRow = createCustomModelRow({ upstreamId: uid, providers: state.providers, presetId, connection: connRow, upstreamProtocol: isAnthropic ? 'anthropic' : '' });
    cp.models = [targetRow, ...(cp.models || [])];
  }
  cp.error = '';
  syncConnectionPickerDom();
  const input = dom.pmModelsHost?.querySelector?.(`[data-conn-picker="${connectionId}"] [data-conn-picker-custom-input]`)
    || dom.connsList?.querySelector?.(`[data-conn-picker="${connectionId}"] [data-conn-picker-custom-input]`);
  if (input) { input.value = ''; input.focus?.({ preventScroll: true }); }
  showToast(existing ? '模型「' + uid + '」已在列表中，已为你勾选。' : '已添加并勾选模型「' + uid + '」，点击「保存所选模型」生效。', 'ok');
  return targetRow;
}

async function saveConnectionModelPicker() {
  const data = state.data;
  const cp = state.connPicker;
  if (!data || !cp?.connectionId || cp.loading || cp.saving) return false;
  const id = cp.connectionId;
  const connRow = findConnectionRow(id);
  if (!connRow) return false;

  const existing = Array.isArray(data.models) ? data.models : [];
  const otherModels = existing.filter((m) => m && m.connectionId !== id);
  const savedForConn = existing.filter((m) => m && m.connectionId === id);
  const selectedSet = new Set(cp.selectedIds || []);
  const baseSavedSet = new Set(cp.baseSavedIds || []);
  const keptModels = [];
  const keptUpstreams = new Set();
  for (const saved of savedForConn) {
    const uid = saved.upstreamModelId || saved.id;
    if (selectedSet.has(uid) || !baseSavedSet.has(uid)) { keptModels.push(saved); keptUpstreams.add(uid); }
  }

  const connProto = connectionProtocol(connRow) || cp.detectedProtocol || 'chat';
  const isAnthropic = cp.detectedUpstreamProtocol === 'anthropic' || connRow.upstreamProtocol === 'anthropic'
    || connectionDefaultUpstreamProtocol(id) === 'anthropic' || isAnthropicPreset(providerPreset(connRow.providerPresetId));
  const presetMap = new Map(presetOnboardModels(connRow.providerPresetId).map((e) => [e.upstreamModelId, e]));
  const rowByUpstream = new Map((cp.models || []).map((r) => [r.upstreamModelId || r.id, r]));
  const connLimit = positiveInteger(connRow.contextLimit);
  const addedModels = [];
  for (const uid of cp.selectedIds || []) {
    if (keptUpstreams.has(uid)) continue;
    const baseRow = rowByUpstream.get(uid) || enrichCatalogRow({ id: uid }, presetMap, state.providers, connRow.providerPresetId, connRow, isAnthropic ? 'anthropic' : '');
    addedModels.push(buildOnboardModelRecord({ ...baseRow, connectionId: id, ...(isAnthropic ? { upstreamProtocol: 'anthropic' } : {}) }, { existing: false, protocol: connProto, connectionLimit: connLimit, routeIdFn: routeIdFor }));
  }

  const draftRows = (state.conns.draft?.length ? state.conns.draft : connectionDraftFrom(data)) || [];
  const connections = connectionPayload(draftRows.filter((e) => e && !e.legacy));
  cp.saving = true;
  cp.error = '';
  syncConnectionPickerDom();
  const epoch = state.stateReadEpoch;
  const key = state.key;
  const current = () => epoch === state.stateReadEpoch && key === state.key;

  try {
    const res = await request(API.workspace, { method: 'POST', body: { revision: data.revision, models: [...otherModels, ...keptModels, ...addedModels], connections, pruneSubagents: true } });
    if (!current()) return false;
    closeConnectionModelPicker({ render: false });
    if (res?.state) { syncSavedConnectionsState(res.state); renderAll(); }
    else { await loadState({ silent: true }); if (!current()) return false; }
    showToast('已更新「' + (connRow.name || id) + '」的启用模型（共 ' + fmtCount(keptModels.length + addedModels.length) + ' 个），正在自动同步到 Kimi Work。', 'ok');
    return true;
  } catch (error) {
    if (!current()) return false;
    if (state.connPicker?.connectionId === id) {
      state.connPicker.saving = false;
      state.connPicker.error = formatApiErrorWithModels(error, '保存所选模型失败，请重试。');
      showToast(state.connPicker.error, 'error');
      syncConnectionPickerDom();
    }
    return false;
  }
}

export {
  addConnectionPickerCustomModel, addOnboardCustomModel, applyConnectionEditor, applyConnections,
  applyOnboardBatchContext, applyOnboardPreset, applyProviderPreset, applyState, cacheConnectionCatalog,
  cancelConnectionDelete, closeConnectionEditor, closeConnectionModelPicker, closeProviderModal,
  configInfo, configReady, confirmConnectionDelete, connectionDefaultUpstreamProtocol,
  connectionDraftFrom, connectionPayload, connectionProtocol, connectionsDirty, credentialAuthPending,
  discoverConnectionEditorModels, discoverOnboardModels, discoveryReasonText, draftConnection, draftConnectionProtocol,
  fillOnboardForm, fillOnboardPresets, formatApiErrorWithModels, gotoModelsFromConnectionEditor,
  inferModelDefaults, invalidateConnectionCatalogCache, onboardBusy, onboardEditingText,
  openConnectionEditor, openConnectionModelPicker, openOnboardWizard, protocolLabel, providerPreset,
  providerPresetGroup, providerPresetGroups, readConnectionEditor, reloadConnectionModelPicker,
  renderConnection, renderConnectionEditor, renderConnections, renderOnboard, renderOnboardOverview,
  renderOnboardPresetChips, renderProviderModal, requestConnectionDelete, resetConnPickerState,
  saveConnectionModelPicker, saveConnections, saveOnboard, savedConnectionsSignature,
  savedOnboardTarget, selectFeaturedConnectionPickerModels, selectFeaturedOnboardModels,
  setConnectionPickerQuery, setOnboardPresetQuery, setOnboardProtocol, switchProviderModalConnection,
  switchProviderModalTab, syncGroupedPresetOptions, toggleConnectionModelPicker,
  toggleConnectionPickerItem, toggleConnectionPickerSelectAll, toggleFilteredOnboardModels,
  upstreamReasonText, useRecommendedOnboardModels, cancelOnboardLogin, toggleOnboardLogin, renewProviderLogin,
};
