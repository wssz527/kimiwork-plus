import { applyConnectionEditor, cacheConnectionCatalog, configReady, connectionDefaultUpstreamProtocol, connectionDraftFrom, connectionPayload, discoveryReasonText, draftConnection, draftConnectionProtocol, inferModelDefaults, protocolLabel, renderConnections, savedConnectionsSignature, upstreamReasonText } from './app-connections.js';
import { API, BUDGET_PRESETS, CONNECTION_ID_PATTERN, EFFORT_PATTERN, MODEL_ALIAS_PREFIXES, displayModelId, dom, fmtK, fmtMs, fmtSpeed, fmtTime, fmtTokens, iconUse, request, setHidden, setText, showToast, state, stripModelAliasPrefix, syncDefaultOptions, syncSelectOptions, truncate } from './app-core.js';
import { renderActions } from './app-overview.js';
import { adoptState, handleSaveFailure, loadState, renderAll } from './app.js';
import { extractContextWindow, extractMaxOutputTokens, extractModalities, hasImageModality, hasVideoModality, sanitizeReasonFallback } from './connection-form.js';
import { renderModelPickerList } from './model-picker.js';
import { el, sectionChanged } from './ui-primitives.js';

const PRICE_FIELDS = ['inputPerMillion', 'outputPerMillion', 'cachedInputPerMillion', 'cacheWritePerMillion'];
const PRICE_DOM_PAIRS = [
  ['inputPerMillion', 'mPriceInput'], ['outputPerMillion', 'mPriceOutput'],
  ['cachedInputPerMillion', 'mPriceCached'], ['cacheWritePerMillion', 'mPriceWrite'],
];
const STANDARD_EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max'];
const PICKER_DEBOUNCE_MS = 250;
const ADVANCED_ERROR_PATTERNS = [/上下文/, /最大输出/, /思考档位/, /默认档位/, /定价/, /备用/];
const MODEL_DIFF_FIELDS = {
  name: '显示名称', contextWindow: '上下文长度', maxOutputTokens: '最大输出', tools: '工具调用',
  reasoning: '深度思考', inputModalities: '图片输入', reasoningEfforts: '思考档位', defaultEffort: '默认档位',
  connectionId: '所属服务商', upstreamModelId: '服务商模型 ID', upstreamProtocol: '接口格式',
  contextLimit: '服务商上限', metadataSource: '参数来源', pricing: '价格设置', failover: '备用服务商',
};
const MODEL_PATCH_KEYS = Object.keys(MODEL_DIFF_FIELDS).filter((k) => k !== 'contextWindow');

let modelSignature = '';
let pickerTimer = null;
let deleteEscBound = false;

function ensureDeleteEscGuard() {
  if (deleteEscBound || typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
  deleteEscBound = true;
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && state.deleteId && !state.modelsSaving) { state.deleteId = null; renderModels(); }
  });
}

/* ---------- 目录查询与规范化 ---------- */

function modelIndex() {
  const map = new Map();
  for (const m of (Array.isArray(state.data?.models) ? state.data.models : [])) if (m && typeof m.id === 'string') map.set(m.id, m);
  return map;
}

const findModel = (id) => (typeof id === 'string' && id ? (modelIndex().get(id) || null) : null);

function modelIdFromAlias(alias) {
  if (typeof alias !== 'string' || !alias) return null;
  const index = modelIndex();
  if (index.has(alias)) return alias;
  for (const prefix of MODEL_ALIAS_PREFIXES) {
    if (alias.startsWith(prefix) && index.has(alias.slice(prefix.length))) return alias.slice(prefix.length);
  }
  const stripped = stripModelAliasPrefix(alias);
  return stripped !== alias ? (index.has(stripped) ? stripped : modelIdFromAlias(stripped)) : null;
}

const resolveAlias = (alias) => (typeof alias === 'string' && alias ? (modelIdFromAlias(alias) || displayModelId(stripModelAliasPrefix(alias) || alias)) : '');
const isCapable = (model) => Boolean(model && model.tools === true);
const hasVision = (model) => Boolean(model && Array.isArray(model.inputModalities) && model.inputModalities.includes('image'));
const hasVideo = (model) => Boolean(model && Array.isArray(model.inputModalities) && model.inputModalities.includes('video'));
const declaredEfforts = (model) => (model?.reasoning === true && Array.isArray(model.reasoningEfforts)
  ? model.reasoningEfforts.filter((v) => typeof v === 'string' && v) : []);

function metadataSourceOf(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value) || !['preset', 'discovery', 'manual'].includes(value.kind)) return null;
  return {
    kind: value.kind,
    ...(typeof value.url === 'string' && /^https?:\/\//.test(value.url) ? { url: value.url } : {}),
    ...(typeof value.checkedAt === 'string' && value.checkedAt ? { checkedAt: value.checkedAt } : {}),
  };
}

function canonicalPrice(pricing) {
  if (!pricing || typeof pricing !== 'object') return null;
  const out = {};
  for (const field of PRICE_FIELDS) if (typeof pricing[field] === 'number' && Number.isFinite(pricing[field])) out[field] = pricing[field];
  return Object.keys(out).length ? out : null;
}

const canonicalFailover = (failover) => (Array.isArray(failover)
  ? failover.filter((r) => r && typeof r === 'object' && r.connectionId)
    .map((r) => [r.connectionId, r.upstreamModelId || '', r.upstreamProtocol === 'anthropic' ? 'anthropic' : ''])
  : []);

function canonicalModel(model) {
  if (!model) return '';
  return JSON.stringify([
    model.id || '', model.name || '', model.protocol || '', model.contextWindow || 0, model.maxOutputTokens || 0,
    model.tools === true ? 'true' : model.tools === false ? 'false' : 'unknown', model.reasoning === true,
    (Array.isArray(model.inputModalities) ? model.inputModalities : ['text']).join(','),
    (Array.isArray(model.reasoningEfforts) ? model.reasoningEfforts : []).join(','),
    model.defaultEffort || '', model.connectionId || '', model.upstreamModelId || '', model.contextLimit || 0,
    JSON.stringify(metadataSourceOf(model.metadataSource)), model.upstreamProtocol || '',
    JSON.stringify(canonicalPrice(model.pricing)), JSON.stringify(canonicalFailover(model.failover)),
  ]);
}

function parseEfforts(text) {
  const parts = Array.isArray(text) ? text.map((p) => String(p).trim()) : String(text || '').split(',').map((p) => p.trim());
  const list = [], invalid = [];
  for (const part of parts.filter(Boolean)) {
    const val = part.toLowerCase();
    if (!EFFORT_PATTERN.test(val)) invalid.push(part);
    else if (!list.includes(val)) list.push(val);
  }
  return { list, invalid };
}

const priceDraftFrom = (pricing) => Object.fromEntries(PRICE_FIELDS.map((f) => [
  f, pricing && typeof pricing[f] === 'number' && Number.isFinite(pricing[f]) && pricing[f] >= 0 ? String(pricing[f]) : '',
]));

const failoverDraftFrom = (failover) => (Array.isArray(failover)
  ? failover.slice(0, 8).filter((r) => r && typeof r === 'object').map((r) => ({
    connectionId: typeof r.connectionId === 'string' ? r.connectionId : '',
    upstreamModelId: typeof r.upstreamModelId === 'string' ? r.upstreamModelId : '',
    upstreamProtocol: r.upstreamProtocol === 'anthropic' ? 'anthropic' : '',
  }))
  : []);

function buildPrice(input, errors) {
  const price = {};
  for (const field of PRICE_FIELDS) {
    const text = String(input?.[field] ?? '').trim();
    if (!text) continue;
    const value = Number(text);
    if (!Number.isFinite(value) || value < 0) { errors.push('价格需为非负数字，或留空。'); return null; }
    if (value > 1e6) { errors.push('每百万 Token 价格超出合理范围（最大 1000000）。'); return null; }
    price[field] = value;
  }
  if (!Object.keys(price).length) return null;
  if (price.inputPerMillion === undefined || price.outputPerMillion === undefined) {
    errors.push('定价需同时填写输入与输出价格，否则无法估算费用。');
    return null;
  }
  return price;
}

function buildFailover(input, primaryId, errors) {
  if (!Array.isArray(input)) return [];
  const rows = [], seen = new Set();
  for (const raw of input) {
    if (!raw || typeof raw !== 'object') continue;
    const cid = String(raw.connectionId || '').trim();
    const uid = String(raw.upstreamModelId || '').trim();
    if (!cid) { if (uid || String(raw.upstreamProtocol || '').trim()) errors.push('请为备用项选择一家服务商。'); continue; }
    if (!CONNECTION_ID_PATTERN.test(cid)) { errors.push('所选备用服务商无效，请重新选择。'); continue; }
    if (primaryId && cid === primaryId) { errors.push('备用服务商不能与主服务商相同。'); continue; }
    if (seen.has(cid)) continue;
    seen.add(cid);
    if (uid && /[\u0000-\u001f]/.test(uid)) { errors.push('备用模型 ID 不能包含特殊控制字符。'); continue; }
    if (uid.length > 2048) { errors.push('备用模型 ID 过长。'); continue; }
    rows.push({ connectionId: cid, ...(uid ? { upstreamModelId: uid } : {}), ...(raw.upstreamProtocol === 'anthropic' ? { upstreamProtocol: 'anthropic' } : {}) });
    if (rows.length > 8) { errors.push('最多添加 8 条备用服务商。'); return []; }
  }
  return rows;
}

function buildModel(input) {
  const errors = [];
  const base = input.baseEntity && typeof input.baseEntity === 'object' && !Array.isArray(input.baseEntity) ? input.baseEntity : null;
  const id = String((base ? base.id : input.id) || '').trim();
  if (!id) errors.push('请先选择服务商并填写模型 ID，系统会自动生成配置编号。');
  else if (/[\u0000-\u001f]/.test(id)) errors.push('模型 ID 不能包含特殊控制字符。');
  else if (id.length > 2048) errors.push('模型 ID 过长。');

  const protoSrc = base ? base.protocol : input.protocol;
  const protocol = protoSrc === 'chat' || protoSrc === 'responses' ? protoSrc : null;
  if (!protocol) errors.push('所属服务商尚未选定接口类型，请先在服务商设置中选择 Chat 或 Responses。');

  const contextWindow = Number(input.context);
  if (!Number.isSafeInteger(contextWindow) || contextWindow <= 0) errors.push('上下文长度必须是正整数。');

  let contextLimit;
  const limitText = String(input.contextLimit ?? '').trim();
  if (limitText) {
    contextLimit = Number(limitText);
    if (!Number.isSafeInteger(contextLimit) || contextLimit <= 0) errors.push('已知上下文上限需为正整数，或留空。');
    else if (Number.isSafeInteger(contextWindow) && contextWindow > contextLimit) {
      errors.push('上下文长度 ' + fmtTokens(contextWindow) + ' 超过了已知上限 ' + fmtTokens(contextLimit) + '。');
    }
  }

  let maxOutputTokens;
  const outputText = String(input.output || '').trim();
  if (outputText) {
    maxOutputTokens = Number(outputText);
    if (!Number.isSafeInteger(maxOutputTokens) || maxOutputTokens <= 0) errors.push('最大输出长度需为正整数，或留空。');
  }

  const parsed = parseEfforts(input.efforts);
  if (parsed.invalid.length) errors.push('思考档位包含无效值：' + parsed.invalid.join('、') + '。');

  const reasoning = input.reasoning === true;
  let defaultEffort;
  if (reasoning && parsed.list.length) {
    const wanted = String(input.defaultEffort || '').trim();
    if (wanted) {
      if (!parsed.list.includes(wanted)) errors.push('默认档位必须从已勾选的档位中选择。');
      else defaultEffort = wanted;
    }
  }

  const connectionId = String(input.connectionId || '').trim();
  if (connectionId && !CONNECTION_ID_PATTERN.test(connectionId)) errors.push('所选服务商无效，请重新选择一家服务商。');
  const upstreamModelId = String(input.upstreamModelId || '').trim();
  if (upstreamModelId && /[\u0000-\u001f]/.test(upstreamModelId)) errors.push('服务商模型 ID 不能包含特殊控制字符。');
  if (upstreamModelId.length > 2048) errors.push('服务商模型 ID 过长。');

  const metadata = metadataSourceOf(input.metadataSource) || metadataSourceOf(input.baseEntity?.metadataSource);
  const priced = buildPrice(input.pricing, errors);
  const standbys = buildFailover(input.failover, connectionId, errors);
  const trimmedName = String(input.name || '').trim();

  const candidate = {
    id, protocol, contextWindow, reasoning,
    inputModalities: ['text', ...(input.vision === true ? ['image'] : []), ...(input.video === true ? ['video'] : [])],
    ...(trimmedName ? { name: trimmedName } : {}),
    ...(maxOutputTokens ? { maxOutputTokens } : {}),
    ...(typeof input.tools === 'boolean' ? { tools: input.tools } : {}),
    ...(reasoning && parsed.list.length ? { reasoningEfforts: parsed.list } : {}),
    ...(defaultEffort ? { defaultEffort } : {}),
    ...(connectionId ? { connectionId } : {}),
    ...(upstreamModelId ? { upstreamModelId } : {}),
    ...(input.upstreamProtocol === 'anthropic' ? { upstreamProtocol: 'anthropic' } : {}),
    ...(contextLimit ? { contextLimit } : {}),
    ...(metadata ? { metadataSource: metadata } : {}),
    ...(priced ? { pricing: priced } : {}),
    ...(standbys.length ? { failover: standbys } : {}),
  };

  const values = Object.fromEntries(MODEL_PATCH_KEYS.map((k) => [k, Object.hasOwn(candidate, k) ? candidate[k] : null]));
  const touched = new Set(input.touched instanceof Set ? input.touched : Array.isArray(input.touched) ? input.touched : []);
  if (base) {
    for (const field of MODEL_PATCH_KEYS) {
      let before = base[field] ?? null;
      let after = values[field];
      if (field === 'metadataSource') { before = metadataSourceOf(before); after = metadataSourceOf(after); }
      else if (field === 'failover') { before = canonicalFailover(before); after = canonicalFailover(after); }
      else if (field === 'reasoning') before = base.reasoning === true;
      else if (field === 'inputModalities') {
        before = [hasVision(base), Boolean(Array.isArray(base.inputModalities) && base.inputModalities.includes('video'))];
        after = [input.vision === true, input.video === true];
      }
      else if (field === 'reasoningEfforts') before = base.reasoning === true && Array.isArray(base.reasoningEfforts) && base.reasoningEfforts.length ? base.reasoningEfforts : null;
      if (JSON.stringify(before) !== JSON.stringify(after)) touched.add(field);
    }
    if (id !== String(base.id || '')) touched.add('id');
    if (contextWindow !== Number(base.contextWindow || 0)) touched.add('contextWindow');
  }

  const model = base ? { id, protocol, contextWindow } : { ...candidate };
  if (base) {
    for (const field of touched) if (Object.hasOwn(values, field)) model[field] = values[field];
    if (id !== String(base.id || '')) model.originalId = String(base.id || '');
  }
  input.touched = new Set(touched);
  return { model, candidate, errors, touched: [...touched].sort() };
}

function candidateMetadataSource(model) {
  if (!model || typeof model !== 'object') return { kind: 'manual' };
  const stated = metadataSourceOf(model.metadataSource);
  if (stated) return stated;
  if (model.sources && typeof model.sources === 'object') {
    const sides = ['discovery', 'preset'].map((k) => metadataSourceOf(model.sources[k])).filter(Boolean);
    if (sides.length === 1) return sides[0];
    if (sides.length > 1) return { kind: 'manual' };
  }
  if (model.source && typeof model.source === 'object' && Number(model.contextWindow) > 0) {
    return metadataSourceOf({ ...model.source, kind: 'discovery' }) || { kind: 'manual' };
  }
  return { kind: 'manual' };
}

function catalogueWith(editor, models) {
  const built = buildModel(editor.draft).model;
  const list = models.map((m) => ({ ...m }));
  const index = editor.originalId ? list.findIndex((m) => m.id === editor.originalId) : -1;
  if (index >= 0) list[index] = built; else list.push(built);
  return list;
}

/* ---------- 服务商与模型标识工具 ---------- */

function routeIdFor(connectionId, upstreamModelId, protocol) {
  const conn = String(connectionId || '').trim();
  const upstream = String(upstreamModelId || '').trim();
  return conn && upstream && (protocol === 'chat' || protocol === 'responses')
    ? conn + '/' + (protocol === 'chat' ? 'kimi-' : 'resp-') + encodeURIComponent(upstream) : '';
}

const suggestedRouteId = (draft) => (draft ? routeIdFor(draft.connectionId, draft.upstreamModelId, draft.connectionId ? draftConnectionProtocol(draft.connectionId) : null) : '');

function connectionRowsOf(data) {
  const conns = data?.connections;
  if (!conns) return null;
  return (Array.isArray(conns.saved) ? conns.saved : Array.isArray(conns.active) ? conns.active : []).filter((r) => r && typeof r === 'object');
}

const connectionsAvailable = (data) => Array.isArray(connectionRowsOf(data));
const findConnection = (data, id) => (connectionRowsOf(data) || []).find((r) => r && r.id === id) || null;
const connectionLabel = (row) => (!row ? '—' : row.legacy ? '旧版单服务商' : (row.name || row.id || '—'));
const connectionsChanged = (data) => Boolean(data?.connections?.restartRequired);
const modelTitle = (model) => (model ? (model.name || model.upstreamModelId || model.id || '未命名模型') : '未命名模型');
const routingOf = (model) => (!model
  ? { connection: null, connectionId: null, upstream: null, legacy: true }
  : { connectionId: model.connectionId || null, connection: model.connectionId || null, upstream: model.upstreamModelId || model.id, legacy: !model.connectionId });

/* ---------- 渲染：已启用模型列表 ---------- */

const matchesFilter = (model, filter) => (filter === 'vision' ? hasVision(model) : filter === 'tools' ? isCapable(model) : filter === 'reasoning' ? model.reasoning === true : true);

function filterModels() {
  const all = Array.isArray(state.data?.models) ? state.data.models : [];
  const needle = state.query.trim().toLowerCase();
  const providerId = state.providerFilter || '';
  return {
    all,
    filtered: all.filter((m) => m && typeof m.id === 'string' && matchesFilter(m, state.filter)
      && (!providerId || routingOf(m).connectionId === providerId)
      && (!needle || [m.name, routingOf(m).upstream, ...(Array.isArray(m.reasoningEfforts) ? m.reasoningEfforts : [])]
        .some((v) => typeof v === 'string' && v.toLowerCase().includes(needle)))),
  };
}

function renderProviderFilterBar(all) {
  if (!dom.modelProviderFilters || typeof document === 'undefined' || typeof document.createElement !== 'function') return;
  const conns = (connectionRowsOf(state.data) || []).filter((r) => r && !r.legacy);
  if (conns.length <= 1) {
    setHidden(dom.modelProviderFilters, true);
    if (state.providerFilter) state.providerFilter = '';
    return;
  }
  if (state.providerFilter && !conns.some((c) => c.id === state.providerFilter)) state.providerFilter = '';
  setHidden(dom.modelProviderFilters, false);
  const counts = new Map();
  for (const m of all) {
    const cid = routingOf(m).connectionId;
    if (cid) counts.set(cid, (counts.get(cid) || 0) + 1);
  }
  const items = [{ id: '', label: '全部服务商', count: all.length }]
    .concat(conns.map((c) => ({ id: c.id, label: connectionLabel(c), count: counts.get(c.id) || 0 })));
  const sig = JSON.stringify([items, state.providerFilter]);
  if (dom.modelProviderFilters.dataset?.signature === sig) return;
  if (dom.modelProviderFilters.dataset) dom.modelProviderFilters.dataset.signature = sig;
  dom.modelProviderFilters.replaceChildren(...items.map((item) => {
    const btn = el('button', 'provider-filter-chip', item.label + ' (' + item.count + ')');
    btn.type = 'button';
    btn.dataset.providerFilter = item.id;
    btn.setAttribute('aria-pressed', String((state.providerFilter || '') === item.id));
    return btn;
  }));
}

async function testModelSpeed(modelId) {
  const model = findModel(modelId);
  if (!model) return;
  const routing = routingOf(model);
  if (!routing.connectionId) { showToast('旧版单服务商模型请先绑定服务商后再测试速度。', 'error'); return; }
  state.modelSpeed = { ...(state.modelSpeed || {}), [modelId]: { state: 'busy' } };
  modelSignature = '';
  renderModels();
  const started = Date.now();
  try {
    const res = await request(API.connectionsProbe, {
      method: 'POST',
      body: {
        connectionId: routing.connectionId,
        model: routing.upstream || model.id,
        ...(model.upstreamProtocol ? { protocol: model.upstreamProtocol } : {}),
      },
    });
    const ms = Number.isFinite(Number(res?.latencyMs)) ? Math.round(Number(res.latencyMs)) : Math.max(1, Date.now() - started);
    if (res && res.ok !== false) {
      state.modelSpeed = { ...(state.modelSpeed || {}), [modelId]: { state: 'ok', ms } };
    } else {
      state.modelSpeed = { ...(state.modelSpeed || {}), [modelId]: { state: 'bad', text: '失败' } };
    }
  } catch {
    state.modelSpeed = { ...(state.modelSpeed || {}), [modelId]: { state: 'bad', text: '失败' } };
  }
  modelSignature = '';
  renderModels();
}

function buildModelRow(model) {
  const tr = document.createElement('tr');
  tr.dataset.modelId = model.id;
  if (state.editor?.originalId === model.id) tr.dataset.editing = 'true';

  const shownName = modelTitle(model);
  const idSpan = el('span', 'cell-id', shownName);
  idSpan.setAttribute('title', shownName);
  const idCell = document.createElement('td');
  idCell.append(idSpan);
  const speedsMap = state.data?.modelSpeeds || {};
  const observedSpeed = speedsMap[model.id] || (model.upstreamModelId ? speedsMap[model.upstreamModelId] : null);
  if (observedSpeed && (Number(observedSpeed.averageOutputTokensPerSecond) > 0 || Number(observedSpeed.averageFirstByteMs) >= 0)) {
    const parts = [];
    if (Number(observedSpeed.averageOutputTokensPerSecond) > 0) parts.push('实测 ' + fmtSpeed(observedSpeed.averageOutputTokensPerSecond));
    if (Number.isFinite(Number(observedSpeed.averageFirstByteMs)) && observedSpeed.averageFirstByteMs !== null) parts.push('首字 ' + fmtMs(observedSpeed.averageFirstByteMs));
    if (parts.length) {
      const sub = el('span', 'cell-speed mono', parts.join(' · '));
      const samples = Number(observedSpeed.samples) || Number(observedSpeed.firstByteSamples) || 0;
      sub.setAttribute('title', parts.join(' · ') + (samples > 0 ? '（基于实机已完成的 ' + samples + ' 次对话）' : ''));
      idCell.append(sub);
    }
  }

  const routing = routingOf(model);
  const route = el('td', 'col-route');
  const upstream = el('span', 'mono cell-id', routing.upstream || '—');
  upstream.setAttribute('title', routing.upstream ? '模型 ID：' + routing.upstream : '');
  upstream.setAttribute('aria-label', routing.upstream ? '模型 ID ' + routing.upstream : '模型 ID 未知');
  route.append(upstream, el('span', 'cell-name', routing.connectionId ? connectionLabel(findConnection(state.data, routing.connectionId)) : '旧版单服务商'));

  const context = el('td', 'num mono', fmtK(model.contextWindow));
  if (model.contextLimit) context.append(el('span', 'cell-name', '上限 ' + fmtK(model.contextLimit)));
  const output = el('td', 'num mono col-out', model.maxOutputTokens ? fmtK(model.maxOutputTokens) : '—');

  const caps = el('td', 'col-cap');
  const tags = [
    model.tools && el('span', 'tag', '工具'),
    model.reasoning && el('span', 'tag', '思考'),
    hasVision(model) && el('span', 'tag', '图片'),
    hasVideo(model) && el('span', 'tag tag--video', '视频'),
  ].filter(Boolean);
  caps.append(...(tags.length ? tags : [el('span', 'muted', '—')]));

  const list = declaredEfforts(model);
  const efforts = el('td', 'col-efforts mono cell-efforts', list.length ? list.join(', ') : '—');
  if (list.length) efforts.setAttribute('title', list.join(', '));

  const actions = el('td', 'col-actions');
  if (state.deleteId === model.id) {
    tr.dataset.confirm = 'true';
    const box = el('div', 'inline-confirm inline-confirm--compact');
    box.setAttribute('role', 'region');
    box.setAttribute('aria-label', '确认移除模型 ' + shownName);
    const yes = el('button', 'btn btn--danger btn--sm', '确认删除');
    yes.type = 'button'; yes.dataset.rowDelete = 'confirm'; yes.dataset.modelId = model.id;
    const no = el('button', 'btn btn--quiet btn--sm', '取消');
    no.type = 'button'; no.dataset.rowDelete = 'cancel'; no.dataset.modelId = model.id;
    box.append(el('span', 'confirm__text', '移除此模型？'), yes, no);
    actions.append(box);
  } else {
    const speedInfo = state.modelSpeed?.[model.id];
    if (speedInfo) {
      const pill = el('span', 'speed-pill', speedInfo.state === 'busy' ? '测试中…' : speedInfo.state === 'ok' ? speedInfo.ms + ' ms' : (speedInfo.text || '失败'));
      pill.dataset.tone = speedInfo.state === 'ok' ? 'ok' : speedInfo.state === 'bad' ? 'bad' : 'neutral';
      actions.append(pill);
    }
    if (routing.connectionId) {
      const speedBtn = el('button', 'iconbtn');
      speedBtn.type = 'button'; speedBtn.dataset.rowSpeed = model.id;
      speedBtn.disabled = speedInfo?.state === 'busy';
      speedBtn.setAttribute('aria-label', '测试速度 ' + shownName);
      speedBtn.setAttribute('title', '测试响应速度');
      speedBtn.append(iconUse('i-zap'));
      actions.append(speedBtn);
    }
    const edit = el('button', 'iconbtn');
    edit.type = 'button'; edit.dataset.rowEdit = model.id; edit.setAttribute('aria-label', '编辑 ' + shownName);
    edit.setAttribute('aria-expanded', String(state.editor?.originalId === model.id));
    edit.append(iconUse('i-edit'));
    const remove = el('button', 'iconbtn iconbtn--danger');
    remove.type = 'button'; remove.dataset.rowDelete = 'ask'; remove.dataset.modelId = model.id; remove.setAttribute('aria-label', '删除 ' + shownName);
    remove.append(iconUse('i-trash'));
    actions.append(edit, remove);
  }
  tr.append(idCell, route, context, output, caps, efforts, actions);
  return tr;
}

function renderModels() {
  ensureDeleteEscGuard();
  const data = state.data;
  const { all, filtered } = filterModels();
  const total = all.filter((m) => m && typeof m.id === 'string').length;
  setText(dom.modelCount, filtered.length + ' / ' + total);
  const empty = filtered.length === 0;
  setHidden(dom.modelEmpty, !empty);
  setHidden(dom.modelTableWrap, empty);
  if (empty) {
    if (!total) {
      setText(dom.modelEmptyTitle, '还没有模型');
      setText(dom.modelEmptyNote, '点击「添加服务商」或「新增模型」即可导入你常用的第三方模型。');
      setHidden(dom.modelEmptyReset, true);
    } else if (state.filter !== 'all' && !all.some((m) => matchesFilter(m, state.filter))) {
      setText(dom.modelEmptyTitle, '没有符合此筛选的模型');
      setText(dom.modelEmptyNote, '当前列表中还没有开启这项能力的模型，清除筛选可查看全部模型。');
      setHidden(dom.modelEmptyReset, false);
    } else {
      setText(dom.modelEmptyTitle, '没有找到匹配的模型');
      setText(dom.modelEmptyNote, state.query ? '没有模型匹配「' + truncate(state.query.trim(), 24) + '」。' : '清除筛选以查看全部模型。');
      setHidden(dom.modelEmptyReset, false);
    }
  }
  renderProviderFilterBar(all);
  const sig = JSON.stringify([filtered.map(canonicalModel), state.editor?.originalId || null, state.deleteId, state.modelsSaving, configReady(data), state.providerFilter || '', state.modelSpeed || {}, data?.modelSpeeds || {}]);
  if (sig === modelSignature && !sectionChanged('models-table', sig)) return;
  modelSignature = sig;
  if (!data) { dom.modelBody?.replaceChildren(); return; }
  const scrollTop = dom.modelTableWrap ? dom.modelTableWrap.scrollTop : 0;
  // Park inspector safely before rebuilding tbody so editing row never destroys it.
  if (dom.inspector && dom.workbench && dom.inspector.parentNode !== dom.workbench) {
    dom.workbench.append(dom.inspector);
  }
  const rows = [];
  let mountedInline = false;
  for (const model of filtered) {
    rows.push(buildModelRow(model));
    if (state.editor && state.editor.originalId === model.id && dom.inspector) {
      const editorRow = document.createElement('tr');
      editorRow.className = 'model-editor-row';
      editorRow.dataset.editorFor = model.id;
      const cell = document.createElement('td');
      cell.colSpan = 7;
      cell.append(dom.inspector);
      editorRow.append(cell);
      rows.push(editorRow);
      mountedInline = true;
    }
  }
  if (state.editor && state.editor.originalId && !mountedInline && dom.inspector) {
    setHidden(dom.inspector, true);
  } else if (state.editor && mountedInline && dom.inspector) {
    setHidden(dom.inspector, false);
  }
  dom.modelBody?.replaceChildren(...rows);
  if (dom.modelTableWrap) dom.modelTableWrap.scrollTop = scrollTop;
  if (state.deleteId && dom.modelBody?.querySelector) {
    dom.modelBody.querySelector(`[data-row-delete="cancel"][data-model-id="${state.deleteId}"]`)?.focus?.({ preventScroll: true });
  }
}

/* ---------- 渲染：模型候选选择器 ---------- */

function renderPicker() {
  const picker = state.picker;
  if (!picker.open || !state.editor) { setHidden(dom.picker, true); return; }
  setHidden(dom.picker, false);
  const draft = state.editor.draft;
  const conn = draft.connectionId ? findConnection(state.data, draft.connectionId) : null;
  setText(dom.pickerLede, conn
    ? '以下候选来自「' + connectionLabel(conn) + '」的预设列表与最近一次获取结果，输入关键词筛选，点选后自动填入表单。'
    : '尚未选择服务商：候选来自预设列表。选择服务商后可同时查看它最近获取的模型。');
  if (dom.pickerQ && !state.composing && (typeof document === 'undefined' || document.activeElement !== dom.pickerQ) && dom.pickerQ.value !== picker.query) {
    dom.pickerQ.value = picker.query;
  }
  if (dom.pickerScan) {
    dom.pickerScan.disabled = picker.busy || !draft.connectionId;
    dom.pickerScan.hidden = !draft.connectionId;
    setText(dom.pickerScan, picker.busy ? '正在获取…' : '从服务商获取最新列表');
  }
  if (dom.pickerState) {
    setText(dom.pickerState, picker.busy ? '正在搜索…' : picker.reason ? discoveryReasonText(picker.reason)
      : picker.state === 'searched'
        ? [(picker.models ? picker.models.length : 0) + ' 个候选', picker.checkedAt ? '更新于 ' + fmtTime(picker.checkedAt) : ''].filter(Boolean).join(' · ')
        : '等待搜索');
  }
  if (dom.pickerNote) {
    const note = picker.state === 'searched' && picker.models?.length
      ? '列表来自服务商预设' + (picker.checkedAt ? '与最近一次在线获取' : '') + '，点选后可在表单中继续微调。' : '';
    setHidden(dom.pickerNote, !note);
    setText(dom.pickerNote, note);
  }
  const candidates = (picker.models || []).filter((m) => m && typeof m.id === 'string');
  const empty = candidates.length === 0;
  setHidden(dom.pickerEmpty, !empty);
  setHidden(dom.pickerList, empty);
  if (empty) {
    setText(dom.pickerEmptyTitle, picker.busy ? '正在搜索模型' : picker.state === 'searched' ? '没有匹配的模型' : '尚未加载候选');
    setText(dom.pickerEmptyNote, picker.busy ? '请稍候，正在整理可用模型列表。'
      : picker.state === 'searched' ? '换一个关键词，或清空搜索框查看全部候选。' : '选择服务商后会自动加载可用模型列表。');
    return;
  }
  renderModelPickerList(dom.pickerList, candidates, protocolLabel);
}

function applyInferredFields(draft, model, inferred, respectTouched) {
  const skip = (field) => respectTouched && draft.touched?.has(field);
  const ctx = model ? extractContextWindow(model) : null;
  const out = model ? extractMaxOutputTokens(model) : null;
  const mods = model ? extractModalities(model) : null;
  if (!skip('name') && (!respectTouched || !String(draft.name || '').trim())) draft.name = model?.name || inferred.name || '';
  if (!skip('contextWindow')) draft.context = String(ctx || inferred.contextWindow);
  if (!respectTouched) draft.contextLimit = ctx ? String(ctx) : '';
  if (!skip('maxOutputTokens')) draft.output = (out || inferred.maxOutputTokens) ? String(out || inferred.maxOutputTokens) : '';
  if (!skip('tools')) draft.tools = model && typeof model.tools === 'boolean' ? model.tools : inferred.tools;
  if (!skip('reasoning')) draft.reasoning = model && typeof model.reasoning === 'boolean' ? model.reasoning : inferred.reasoning;
  if (!skip('inputModalities')) {
    draft.vision = mods ? hasImageModality(mods) : inferred.inputModalities.includes('image');
    draft.video = mods ? mods.some((m) => String(m || '').toLowerCase().startsWith('video')) : inferred.inputModalities.includes('video');
  }
  if (!skip('reasoningEfforts')) {
    if (model && Array.isArray(model.reasoningEfforts) && model.reasoningEfforts.length) draft.efforts = parseEfforts(model.reasoningEfforts).list;
    else draft.efforts = draft.reasoning && inferred.reasoningEfforts.length ? parseEfforts(inferred.reasoningEfforts).list : [];
  }
  draft.metadataSource = model ? candidateMetadataSource(model) : inferred.metadataSource;
}

function pickCandidate(upstreamId) {
  const editor = state.editor;
  if (!editor || !upstreamId) return;
  const model = (state.picker.models || []).find((r) => r && r.id === upstreamId) || null;
  const draft = editor.draft;
  Object.assign(draft, { upstreamModelId: upstreamId, name: '', context: '', contextLimit: '', output: '', tools: undefined, reasoning: false, vision: false, video: false, efforts: [], defaultEffort: '' });
  if (!editor.originalId) {
    draft.protocol = draft.connectionId ? draftConnectionProtocol(draft.connectionId) : null;
    draft.id = suggestedRouteId(draft);
    if (!draft.touched?.has('upstreamProtocol')) draft.upstreamProtocol = draft.connectionId ? connectionDefaultUpstreamProtocol(draft.connectionId) : '';
  }
  const conn = draft.connectionId ? draftConnection(draft.connectionId) : null;
  applyInferredFields(draft, model, inferModelDefaults(upstreamId, conn?.providerPresetId || ''), false);
  editor.serverErrors = [];
  editor.budgetNote = null;
  fillEditorFields();
  state.picker.open = false;
  renderPicker(); renderEditor(); renderModels();
  (dom.mName || dom.mUpstream)?.focus?.();
}

const pickerScope = () => (state.editor?.draft ? String(state.editor.draft.connectionId || '').trim() : '');

async function searchCandidates(query, { connectionId = pickerScope(), keepReason = false } = {}) {
  const picker = state.picker;
  const seq = ++picker.seq;
  picker.busy = true;
  if (!keepReason) picker.reason = null;
  renderPicker();
  try {
    const body = { query: String(query || ''), ...(connectionId ? { connectionId } : state.editor?.draft?.providerPresetId ? { presetId: state.editor.draft.providerPresetId } : {}) };
    const res = await request(API.modelSearch, { method: 'POST', body });
    if (seq !== state.picker.seq) return null;
    const models = Array.isArray(res?.models) ? res.models : [];
    Object.assign(picker, { models, state: 'searched', hint: models.length ? null : 'no-match' });
    if (!keepReason) picker.reason = null;
    return res;
  } catch (error) {
    if (seq !== state.picker.seq) return null;
    picker.reason = error.code || 'model_search_failed';
    picker.state = 'failed';
    return null;
  } finally {
    if (seq === state.picker.seq) { picker.busy = false; renderPicker(); }
  }
}

function scheduleSearch() {
  if (pickerTimer) clearTimeout(pickerTimer);
  const query = state.picker.query;
  pickerTimer = setTimeout(() => { pickerTimer = null; if (state.picker.open) void searchCandidates(query); }, PICKER_DEBOUNCE_MS);
}

async function runConnectionCheck(connectionId) {
  if (!state.data || !connectionId) return null;
  state.connChecks = { ...state.connChecks, [connectionId]: { ...(state.connChecks[connectionId] || {}), busy: true } };
  renderConnections();
  try {
    const res = await request(API.connectionsProbe, { method: 'POST', body: { connectionId, timeoutMs: 15000 } });
    const ok = Boolean(res?.ok);
    const detectedProtocol = res?.connectionProtocol || res?.detectedProtocol || '';
    const modelCount = res?.catalog ? (Number.isInteger(res.catalog.modelCount) ? res.catalog.modelCount : (Array.isArray(res.catalog.models) ? res.catalog.models.length : undefined)) : undefined;
    if (ok && res?.upstreamProtocol === 'anthropic') {
      state.connUpstreamProtocols = { ...(state.connUpstreamProtocols || {}), [connectionId]: 'anthropic' };
    } else if (ok && state.connUpstreamProtocols) {
      delete state.connUpstreamProtocols[connectionId];
    }
    if (ok && Array.isArray(res?.catalog?.models) && res.catalog.models.length) {
      const conn = findConnection(state.data, connectionId);
      if (conn?.baseURL) {
        cacheConnectionCatalog(connectionId, conn.baseURL, {
          models: res.catalog.models.map((m) => ({ ...m, upstreamModelId: m.id })),
          detectedProtocol,
          detectedUpstreamProtocol: res?.upstreamProtocol === 'anthropic' ? 'anthropic' : '',
        });
      }
    }
    const cleanMsg = res?.message ? sanitizeReasonFallback(res.message) : '';
    const recorded = {
      ok, state: ok ? 'passed' : 'failed', connectionId,
      ...(cleanMsg ? { message: cleanMsg } : {}), ...(detectedProtocol ? { detectedProtocol } : {}),
      ...(Number.isInteger(modelCount) ? { modelCount } : {}), ...(Number.isFinite(res?.latencyMs) ? { ms: res.latencyMs } : {}),
      ...(res?.reason ? { reason: res.reason } : {}),
    };
    state.connChecks = { ...state.connChecks, [connectionId]: recorded };
    const label = connectionLabel(findConnection(state.data, connectionId));
    showToast(ok ? (cleanMsg || ('「' + label + '」连接测试通过。'))
      : (cleanMsg || ('「' + label + '」连接测试失败：' + (upstreamReasonText(res?.reason) || '请检查地址与 API Key') + '。')), ok ? 'ok' : 'error');
    return { ...recorded, busy: false };
  } catch (error) {
    const msg = sanitizeReasonFallback(error?.message || '');
    state.connChecks = { ...state.connChecks, [connectionId]: { ok: false, state: 'failed', reason: error?.code || null, message: msg, connectionId } };
    showToast(msg || '连接测试未完成，请稍后再试。', 'error');
    return null;
  } finally {
    const cur = state.connChecks[connectionId];
    if (cur) state.connChecks = { ...state.connChecks, [connectionId]: { ...cur, busy: false } };
    renderConnections();
  }
}

async function runDiscovery(connectionId) {
  if (!connectionId) { showToast('请先选择一家已保存的服务商。', 'error'); return null; }
  if (!state.data) return null;
  const seq = ++state.picker.seq;
  state.picker.busy = true;
  state.picker.reason = null;
  let failedReason = null;
  renderPicker();
  try {
    const res = await request(API.discovery, { method: 'POST', body: { revision: state.data.revision, connectionId } });
    const discovery = res?.discovery;
    if (seq !== state.picker.seq) return null;
    if (!discovery || !Array.isArray(discovery.models)) {
      failedReason = 'discovery_invalid_catalog';
      state.picker.reason = failedReason;
      showToast('服务商返回的模型列表格式无法识别。', 'error');
      return null;
    }
    state.picker.checkedAt = discovery.checkedAt || null;
    state.picker.source = discovery.sourceURL || null;
    if (discovery.state !== 'passed') {
      failedReason = discovery.reason || 'discovery_unavailable';
      state.picker.reason = failedReason;
      showToast(discoveryReasonText(discovery.reason) || '获取服务商模型列表失败。', 'error');
      return discovery;
    }
    showToast('获取到 ' + discovery.modelCount + ' 个可用模型。', 'ok');
    return discovery;
  } catch (error) {
    if (seq !== state.picker.seq) return null;
    failedReason = error.code || 'discovery_unavailable';
    state.picker.reason = failedReason;
    showToast(discoveryReasonText(error.code) || sanitizeReasonFallback(error.message) || '获取服务商模型列表失败。', 'error');
    return null;
  } finally {
    if (seq === state.picker.seq) { state.picker.busy = false; renderPicker(); }
    if (state.picker.open) await searchCandidates(state.picker.query, { keepReason: Boolean(failedReason) });
  }
}

function openPicker() {
  if (!state.editor) return;
  Object.assign(state.picker, { open: true, query: '', models: null, state: null, checkedAt: null, source: null, reason: null, hint: null, scope: pickerScope() });
  renderPicker();
  dom.pickerQ?.focus?.();
  void searchCandidates('', { connectionId: state.picker.scope });
}

function closePicker() { state.composing = false; state.picker.open = false; renderPicker(); }

/* ---------- 渲染：模型编辑器（含 B2 基准快照修复） ---------- */

const defaultConnectionId = () => ((connectionRowsOf(state.data) || []).find((r) => !r.legacy)?.id || '');

function modelDraftFrom(model) {
  const initConn = defaultConnectionId();
  const upstreamChoices = state.data?.capabilities?.modelEditor?.upstreamProtocol === true ? ['', 'anthropic'] : null;
  const draft = model ? {
    id: model.id, name: model.name || '', protocol: model.protocol === 'chat' || model.protocol === 'responses' ? model.protocol : null,
    context: String(model.contextWindow || ''), output: model.maxOutputTokens ? String(model.maxOutputTokens) : '',
    tools: typeof model.tools === 'boolean' ? model.tools : undefined, reasoning: model.reasoning === true, vision: hasVision(model), video: hasVideo(model),
    efforts: parseEfforts(model.reasoningEfforts).list, defaultEffort: model.defaultEffort || '',
    connectionId: model.connectionId || '', upstreamModelId: model.upstreamModelId || '',
    upstreamProtocol: model.upstreamProtocol || '', upstreamProtocolChoices: upstreamChoices,
    contextLimit: model.contextLimit ? String(model.contextLimit) : '', metadataSource: model.metadataSource || null,
    pricing: priceDraftFrom(model.pricing), failover: failoverDraftFrom(model.failover),
  } : {
    id: '', name: '', protocol: initConn ? draftConnectionProtocol(initConn) : null, context: '131072', output: '',
    tools: true, reasoning: false, vision: false, video: false, efforts: [], defaultEffort: '', connectionId: initConn, upstreamModelId: '',
    upstreamProtocol: initConn ? connectionDefaultUpstreamProtocol(initConn) : '', upstreamProtocolChoices: upstreamChoices,
    contextLimit: '', metadataSource: { kind: 'manual' }, pricing: priceDraftFrom(null), failover: [],
  };
  draft.baseEntity = model ? { ...model, inputModalities: model.inputModalities?.slice(), reasoningEfforts: model.reasoningEfforts?.slice(), pricing: model.pricing || null, failover: failoverDraftFrom(model.failover) } : null;
  draft.touched = new Set();
  return draft;
}

/* 规范化编辑器草稿快照：B2 修复核心，打开「新增模型」未改动时严格判为干净。 */
function editorDraftSnapshot(draft) {
  if (!draft) return '';
  return JSON.stringify([
    String(draft.name || '').trim(), String(draft.upstreamModelId || '').trim(), String(draft.connectionId || '').trim(),
    String(draft.upstreamProtocol || ''), String(draft.context ?? '').trim(), String(draft.contextLimit ?? '').trim(),
    String(draft.output ?? '').trim(), draft.tools === true ? 'true' : draft.tools === false ? 'false' : 'unknown',
    draft.reasoning === true, draft.vision === true, draft.video === true, parseEfforts(draft.efforts).list, String(draft.defaultEffort || '').trim(),
    PRICE_FIELDS.map((f) => String(draft.pricing?.[f] ?? '').trim()),
    failoverDraftFrom(draft.failover).map((r) => [r.connectionId, r.upstreamModelId, r.upstreamProtocol]),
  ]);
}

function applyInferredModelDefaults(editor) {
  if (!editor || editor.originalId || !editor.draft) return;
  const draft = editor.draft;
  const conn = draft.connectionId ? draftConnection(draft.connectionId) : null;
  applyInferredFields(draft, null, inferModelDefaults(draft.upstreamModelId, conn?.providerPresetId || ''), true);
  if (!draft.touched?.has('upstreamProtocol')) draft.upstreamProtocol = draft.connectionId ? connectionDefaultUpstreamProtocol(draft.connectionId) : '';
  const active = typeof document !== 'undefined' ? document.activeElement : null;
  if (dom.mContext && active !== dom.mContext) dom.mContext.value = draft.context;
  if (dom.mOutput && active !== dom.mOutput) dom.mOutput.value = draft.output;
  if (dom.mTools) dom.mTools.checked = draft.tools === true;
  if (dom.mReasoning) dom.mReasoning.checked = draft.reasoning === true;
  if (dom.mVision) dom.mVision.checked = draft.vision === true;
  if (dom.mVideo) dom.mVideo.checked = draft.video === true;
  if (dom.mEfforts) dom.mEfforts.value = draft.efforts.join(', ');
  if (dom.mName && active !== dom.mName && !draft.touched?.has('name')) dom.mName.value = draft.name;
}

function openEditor(model, { connectionId = '' } = {}) {
  state.deleteId = null;
  if (dom.mAdvanced) dom.mAdvanced.open = false;
  if (dom.modelTableWrap) dom.modelTableWrap.scrollLeft = 0;
  const draft = modelDraftFrom(model);
  if (!model && connectionId) {
    draft.connectionId = connectionId;
    draft.protocol = draftConnectionProtocol(connectionId);
    draft.upstreamProtocol = connectionDefaultUpstreamProtocol(connectionId);
  }
  state.editor = {
    originalId: model ? model.id : null, baseRevision: state.data?.revision ?? null,
    baseline: editorDraftSnapshot(draft), confirmClose: false, conflict: null, serverErrors: [], draft,
  };
  fillEditorFields(); renderEditor(); renderModels();
  if (dom.modelTableWrap) dom.modelTableWrap.scrollLeft = 0;
  (state.editor.originalId ? dom.mName : dom.mUpstream)?.focus?.({ preventScroll: true });
}

function closeEditor(force) {
  if (!state.editor) return;
  if (!force && editorDirty() && !state.editor.confirmClose) { state.editor.confirmClose = true; renderEditor(); return; }
  state.composing = false;
  state.editor = null;
  state.picker = { open: false, models: null, query: '', state: null, checkedAt: null, source: null, reason: null, busy: false, seq: 0, hint: null, scope: null };
  renderEditor(); renderPicker(); renderModels();
}

function fillEditorFields() {
  const draft = state.editor?.draft;
  if (!draft) return;
  if (dom.mName) dom.mName.value = draft.name;
  if (dom.mUpstream) dom.mUpstream.value = draft.upstreamModelId || '';
  if (dom.mContext) dom.mContext.value = draft.context;
  if (dom.mOutput) dom.mOutput.value = draft.output;
  if (dom.mTools) dom.mTools.checked = draft.tools === true;
  if (dom.mReasoning) dom.mReasoning.checked = draft.reasoning === true;
  if (dom.mVision) dom.mVision.checked = draft.vision === true;
  if (dom.mVideo) dom.mVideo.checked = draft.video === true;
  if (dom.mEfforts) dom.mEfforts.value = draft.efforts.join(', ');
  const price = draft.pricing || priceDraftFrom(null);
  for (const [field, domKey] of PRICE_DOM_PAIRS) if (dom[domKey]) dom[domKey].value = price[field];
}

function readEditorFields() {
  const draft = state.editor?.draft;
  if (!draft) return;
  if (dom.mName) draft.name = dom.mName.value;
  if (dom.mUpstream) draft.upstreamModelId = dom.mUpstream.value;
  if (dom.mContext) draft.context = dom.mContext.value;
  if (dom.mOutput) draft.output = dom.mOutput.value;
  if (dom.mTools) draft.tools = dom.mTools.checked === true ? true : (draft.tools === true ? false : draft.tools);
  draft.reasoning = Boolean(dom.mReasoning?.checked);
  draft.vision = Boolean(dom.mVision?.checked);
  draft.video = Boolean(dom.mVideo?.checked);
  if (dom.mEfforts) draft.efforts = parseEfforts(dom.mEfforts.value).list;
  if (dom.mDefault) draft.defaultEffort = dom.mDefault.value;
  for (const [field, domKey] of PRICE_DOM_PAIRS) if (dom[domKey]) draft.pricing[field] = dom[domKey].value;
}

function editorDirty(builtCache = null) {
  const editor = state.editor;
  if (!editor) return false;
  if (!editor.originalId) {
    if (typeof editor.baseline === 'string') return editorDraftSnapshot(editor.draft) !== editor.baseline;
    const d = editor.draft;
    return Boolean(d.id || d.name || d.upstreamModelId || d.output || d.efforts.length || d.reasoning
      || d.vision || d.video || (d.failover && d.failover.length) || PRICE_FIELDS.some((f) => d.pricing?.[f]));
  }
  return canonicalModel((builtCache || buildModel(editor.draft)).candidate) !== canonicalModel(editor.draft.baseEntity);
}

const diffValue = (value) => (value === undefined ? '（未设置）' : JSON.stringify(value));

function modelThreeWayDiff(editor) {
  const base = editor.draft.baseEntity, live = findModel(editor.originalId), draft = buildModel(editor.draft).candidate;
  return Object.entries(MODEL_DIFF_FIELDS)
    .filter(([f]) => JSON.stringify(base?.[f]) !== JSON.stringify(live?.[f]) || JSON.stringify(base?.[f]) !== JSON.stringify(draft?.[f]))
    .map(([field, label]) => ({ field, label, base: base?.[field], live: live?.[field], draft: draft?.[field] }));
}

function rebaseEditor() {
  const editor = state.editor;
  if (!editor?.conflict || !state.data) return;
  const live = findModel(editor.originalId);
  if (!live) { editor.serverErrors = ['原模型已在其他位置删除，请关闭编辑器后重新添加。']; editor.conflict = null; renderEditor(); return; }
  const prev = editor.draft, next = modelDraftFrom(live);
  const directCopy = {
    name: 'name', contextWindow: 'context', maxOutputTokens: 'output', tools: 'tools', reasoning: 'reasoning',
    inputModalities: 'vision', defaultEffort: 'defaultEffort', connectionId: 'connectionId',
    upstreamModelId: 'upstreamModelId', upstreamProtocol: 'upstreamProtocol', contextLimit: 'contextLimit', metadataSource: 'metadataSource',
  };
  for (const field of buildModel(prev).touched) {
    if (field === 'inputModalities') { next.vision = prev.vision; next.video = prev.video; }
    else if (directCopy[field]) next[directCopy[field]] = prev[directCopy[field]];
    else if (field === 'reasoningEfforts') next.efforts = Array.isArray(prev.efforts) ? prev.efforts.slice() : parseEfforts(prev.efforts).list;
    else if (field === 'pricing') next.pricing = { ...prev.pricing };
    else if (field === 'failover') next.failover = failoverDraftFrom(prev.failover);
  }
  Object.assign(editor, { draft: next, baseline: editorDraftSnapshot(next), baseRevision: state.data.revision ?? null, conflict: null, serverErrors: [] });
  fillEditorFields(); renderEditor();
  showToast('已结合最新配置保留你的修改，核对后可再次保存。', 'ok');
}

const errorNeedsAdvanced = (msg) => ADVANCED_ERROR_PATTERNS.some((p) => p.test(String(msg || '')));

function validateEditor(editor) {
  const built = buildModel(editor.draft);
  const { model, errors } = built;
  if ((state.data?.models || []).some((row) => row.id === model.id && row.id !== editor.originalId)) errors.push('已存在相同的模型配置。');
  const conn = model.connectionId ? draftConnection(model.connectionId) : null;
  if (model.connectionId && !conn) errors.push('所选服务商已不在列表中，请重新选择。');
  if (!model.connectionId && !editor.originalId) errors.push('请先选择一家服务商。');
  if (!editor.originalId && conn && !draftConnectionProtocol(model.connectionId)) {
    errors.push('服务商「' + connectionLabel(conn) + '」尚未选定接口类型，请先在服务商设置中选择 Chat 或 Responses。');
  }
  if (dom.mAdvanced && errors.some(errorNeedsAdvanced)) dom.mAdvanced.open = true;
  return { model, candidate: built.candidate, errors };
}

function budgetStateFor(draft) {
  const limit = Number(draft?.contextLimit) > 0 ? Number(draft.contextLimit) : null;
  const cur = Number(draft?.context);
  return { contextLimit: limit, current: Number.isSafeInteger(cur) && cur > 0 ? cur : null, full: limit };
}

function applyBudgetPreset(presetId) {
  const editor = state.editor;
  if (!editor) return;
  readEditorFields();
  const budget = budgetStateFor(editor.draft);
  const preset = BUDGET_PRESETS.find((e) => e.id === presetId);
  if (!preset) return;
  if (preset.id === 'full') {
    if (!budget.full) { editor.budgetNote = '暂未获取到该模型的上限，无法选择「完整」，请手动输入上下文长度。'; renderEditor(); return; }
    editor.draft.context = String(budget.full);
  } else if (budget.contextLimit && preset.tokens > budget.contextLimit) {
    editor.budgetNote = preset.label + ' 超过了该模型已知上限 ' + fmtTokens(budget.contextLimit) + '，无法选择。';
    renderEditor(); return;
  } else editor.draft.context = String(preset.tokens);
  editor.budgetNote = null;
  if (dom.mContext) dom.mContext.value = editor.draft.context;
  renderEditor();
}

function renderFailoverRows(editor) {
  if (!dom.mFailoverRows) return;
  const rows = Array.isArray(editor.draft.failover) ? editor.draft.failover : [];
  const conns = (connectionRowsOf(state.data) || []).filter((r) => r && !r.legacy && r.id !== editor.draft.connectionId);
  const options = [{ value: '', label: '选择备用服务商' }].concat(conns.map((c) => ({ value: c.id, label: c.name && c.name !== c.id ? c.name + ' · ' + c.id : c.id })));
  const sig = JSON.stringify([rows.length, options]);
  const existing = Array.from(dom.mFailoverRows.children || []);
  const active = typeof document !== 'undefined' ? document.activeElement : null;

  if (dom.mFailoverRows.dataset.signature === sig && existing.length === rows.length) {
    rows.forEach((row, i) => {
      const li = existing[i];
      for (const [sel, val] of [
        ['[data-failover-field="connectionId"]', row.connectionId || ''],
        ['[data-failover-field="upstreamModelId"]', row.upstreamModelId || ''],
        ['[data-failover-field="upstreamProtocol"]', row.upstreamProtocol === 'anthropic' ? 'anthropic' : ''],
      ]) {
        const node = li.querySelector(sel);
        if (node) { node.disabled = state.modelsSaving; if (active !== node && node.value !== val) node.value = val; }
      }
      const rm = li.querySelector('[data-failover-remove]');
      if (rm) rm.disabled = state.modelsSaving;
    });
  } else {
    let focusIndex = null, focusField = null, selStart = null, selEnd = null;
    if (active && dom.mFailoverRows.contains?.(active)) {
      const host = active.closest?.('[data-failover-index]');
      if (host) focusIndex = Number(host.dataset.failoverIndex);
      if (active.dataset?.failoverField) focusField = active.dataset.failoverField;
      if (typeof active.selectionStart === 'number') { selStart = active.selectionStart; selEnd = active.selectionEnd; }
    }
    const nodes = rows.map((row, index) => {
      const li = el('div', 'failover-row');
      li.dataset.failoverIndex = String(index);
      const wrap = (label, ctrl) => { const f = el('label', 'field'); f.append(el('span', 'field__label', label), ctrl); return f; };
      const select = document.createElement('select');
      select.dataset.failoverField = 'connectionId'; syncSelectOptions(select, options, row.connectionId || ''); select.disabled = state.modelsSaving;
      const input = document.createElement('input');
      input.className = 'mono'; input.dataset.failoverField = 'upstreamModelId'; input.autocomplete = 'off'; input.spellcheck = false;
      input.placeholder = '留空则与主模型同名'; input.value = row.upstreamModelId || ''; input.disabled = state.modelsSaving;
      const protoSel = document.createElement('select');
      protoSel.dataset.failoverField = 'upstreamProtocol';
      syncSelectOptions(protoSel, [{ value: '', label: '与主服务商一致' }, { value: 'anthropic', label: 'Anthropic Messages' }], row.upstreamProtocol === 'anthropic' ? 'anthropic' : '');
      protoSel.disabled = state.modelsSaving;
      const rm = el('button', 'iconbtn');
      rm.type = 'button'; rm.dataset.failoverRemove = String(index); rm.setAttribute('aria-label', '移除第 ' + (index + 1) + ' 条备用服务商');
      rm.disabled = state.modelsSaving; rm.append(iconUse('i-x'));
      li.append(wrap('备用 ' + (index + 1), select), wrap('模型 ID（可选）', input), wrap('接口格式（可选）', protoSel), rm);
      return li;
    });
    dom.mFailoverRows.dataset.signature = sig;
    dom.mFailoverRows.replaceChildren(...nodes);
    if (focusField && Number.isInteger(focusIndex) && focusIndex >= 0 && focusIndex < rows.length) {
      const target = dom.mFailoverRows.querySelector(`[data-failover-index="${focusIndex}"] [data-failover-field="${focusField}"]`);
      if (target?.focus) {
        target.focus({ preventScroll: true });
        if (selStart !== null && selEnd !== null && target.setSelectionRange) target.setSelectionRange(selStart, selEnd);
      }
    }
  }
  if (dom.mFailoverCount) dom.mFailoverCount.textContent = rows.length + ' / 8';
  if (dom.mFailoverAdd) dom.mFailoverAdd.disabled = rows.length >= 8 || state.modelsSaving;
}

function toggleEffortChoice(value) {
  const editor = state.editor;
  if (!editor || state.modelsSaving) return;
  if (value === 'off') { editor.draft.efforts = []; editor.draft.defaultEffort = ''; }
  else {
    const list = editor.draft.efforts.slice();
    const idx = list.indexOf(value);
    if (idx >= 0) list.splice(idx, 1); else list.push(value);
    editor.draft.efforts = list;
    if (editor.draft.defaultEffort && !list.includes(editor.draft.defaultEffort)) editor.draft.defaultEffort = '';
  }
  if (dom.mEfforts) dom.mEfforts.value = editor.draft.efforts.join(', ');
  if (dom.mDefault) dom.mDefault.value = editor.draft.defaultEffort;
  readEditorFields(); renderEditor();
}

function chooseUpstreamProtocol(value) {
  const editor = state.editor;
  if (!editor || state.modelsSaving || (value !== '' && value !== 'anthropic')) return;
  editor.draft.upstreamProtocol = value;
  editor.draft.touched?.add('upstreamProtocol');
  renderEditor();
}

function renderEditorRouting(editor) {
  const draft = editor.draft;
  const rows = (connectionRowsOf(state.data) || []).filter((r) => !r.legacy);
  const options = rows.length ? rows.map((r) => ({ value: r.id, label: r.name + ' · ' + r.id }))
    : [{ value: '', label: editor.originalId ? '旧版单服务商' : '请先添加服务商' }];
  if (draft.connectionId && !rows.some((r) => r.id === draft.connectionId)) options.push({ value: draft.connectionId, label: draft.connectionId + '（未在当前列表中）' });
  syncSelectOptions(dom.mConnection, options, draft.connectionId || '');
  if (dom.mConnection) dom.mConnection.disabled = !rows.length || state.modelsSaving;
  const conn = draft.connectionId ? draftConnection(draft.connectionId) : null;
  const proto = draft.connectionId ? draftConnectionProtocol(draft.connectionId) : null;
  if (!editor.originalId) { draft.protocol = proto; draft.id = suggestedRouteId(draft); }
  const uid = String(draft.upstreamModelId || '').trim();
  setText(dom.mUpstreamHint, uid ? '请求服务商时将原样发送模型 ID：' + uid : '填写服务商要求的模型名称或 ID，接口类型由所属服务商决定。');
  setText(dom.mConnectionHint, !rows.length ? '还没有服务商，请先在上方点击「添加服务商」。'
    : proto ? '当前服务商接口类型：' + protocolLabel(proto) + '。'
      : editor.originalId ? '这家服务商使用历史接口设置，新增模型前请先选定一种接口类型。'
        : '服务商「' + connectionLabel(conn) + '」尚未选定接口类型，请先在服务商设置中选择 Chat 或 Responses。');
}

function renderBudgetControls(editor) {
  const budget = budgetStateFor(editor.draft);
  if (dom.mBudgetGroup) {
    for (const btn of Array.from(dom.mBudgetGroup.querySelectorAll('[data-budget]'))) {
      const preset = BUDGET_PRESETS.find((e) => e.id === btn.dataset.budget);
      if (!preset) { btn.setAttribute('aria-pressed', 'false'); btn.disabled = true; btn.setAttribute('title', '未知预设'); continue; }
      const active = preset.id === 'full' ? Boolean(budget.full && budget.current === budget.full) : Boolean(budget.current === preset.tokens);
      const limited = preset.id !== 'full' && budget.contextLimit && preset.tokens > budget.contextLimit;
      const unknownFull = preset.id === 'full' && !budget.full;
      btn.hidden = unknownFull;
      btn.setAttribute('aria-pressed', String(active));
      btn.disabled = Boolean(limited || unknownFull) || state.modelsSaving;
      btn.setAttribute('title', limited ? preset.label + ' 超过已知上限 ' + fmtTokens(budget.contextLimit)
        : unknownFull ? '暂未获取到上限，无法选择完整上下文' : '设为 ' + preset.label);
    }
  }
  if (dom.mContext) dom.mContext.disabled = state.modelsSaving;
  setText(dom.mContextHint, budget.contextLimit
    ? '该模型已知上限为 ' + fmtTokens(budget.contextLimit) + '，超出上限的选项已自动禁用。'
    : '支持直接点上方快捷档位，或手动填写任意 Token 长度。');
}

function renderEditor() {
  const editor = state.editor;
  if (!editor) {
    if (dom.inspector && dom.workbench && dom.inspector.parentNode !== dom.workbench) {
      dom.workbench.append(dom.inspector);
    }
    setHidden(dom.inspector, true);
    if (dom.workbench) dom.workbench.dataset.open = 'false';
    return;
  }
  if (!editor.originalId && dom.inspector && dom.workbench && dom.workbench.firstChild !== dom.inspector) {
    dom.workbench.prepend(dom.inspector);
  }
  setHidden(dom.inspector, false);
  if (dom.workbench) dom.workbench.dataset.open = 'true';
  setText(dom.inspectorTitle, editor.originalId ? '编辑模型' : '新增模型');
  renderEditorRouting(editor);
  renderBudgetControls(editor);

  const parsed = parseEfforts(editor.draft.efforts);
  dom.mEffortChips?.replaceChildren(
    ...parsed.list.map((v) => el('span', 'chip mono' + (STANDARD_EFFORTS.includes(v) ? '' : ' chip--custom'), STANDARD_EFFORTS.includes(v) ? v : v + ' · 自定义')),
    ...parsed.invalid.map((v) => el('span', 'chip chip--bad mono', v)),
  );
  if (dom.mEffortGroup) {
    for (const btn of Array.from(dom.mEffortGroup.querySelectorAll('[data-effort-choice]'))) {
      const val = btn.dataset.effortChoice;
      btn.setAttribute('aria-pressed', String(val === 'off' ? parsed.list.length === 0 : parsed.list.includes(val)));
      btn.disabled = state.modelsSaving;
    }
  }
  if (dom.mUpstreamProtocolField) {
    const show = Array.isArray(editor.draft.upstreamProtocolChoices) && editor.draft.upstreamProtocolChoices.includes('anthropic');
    setHidden(dom.mUpstreamProtocolField, !show);
    if (show && dom.mUpstreamProtocolGroup) {
      const cur = editor.draft.upstreamProtocol || '';
      for (const btn of Array.from(dom.mUpstreamProtocolGroup.querySelectorAll('[data-upstream-protocol]'))) {
        btn.setAttribute('aria-pressed', String((btn.dataset.upstreamProtocol || '') === cur));
        btn.disabled = state.modelsSaving;
      }
    }
  }
  renderFailoverRows(editor);
  syncDefaultOptions(parsed.list, editor.draft.defaultEffort);

  const reasoning = editor.draft.reasoning === true;
  if (dom.mEffortGroup) dom.mEffortGroup.disabled = !reasoning;
  if (dom.mDefault) dom.mDefault.disabled = !reasoning || !parsed.list.length;
  setHidden(dom.mEffortField, !reasoning);
  setHidden(dom.mDefaultField || dom.mDefault, !reasoning);

  const built = validateEditor(editor);
  const ready = configReady(state.data);
  const dirty = editorDirty(built);
  if (dom.modelErrors) {
    const messages = [
      ...(editor.confirmClose ? ['关闭将放弃尚未保存的修改。'] : []),
      ...(!ready && state.data ? ['配置暂不可用，请重启应用后再试。'] : []),
      ...(editor.budgetNote ? [editor.budgetNote] : []),
      ...(editor.serverErrors || []), ...built.errors,
    ];
    setHidden(dom.modelErrors, messages.length === 0);
    const nodes = messages.map((m) => el('p', '', m));
    if (editor.confirmClose) {
      const discard = el('button', 'btn btn--danger btn--sm', '放弃并关闭');
      discard.type = 'button'; discard.addEventListener('click', () => closeEditor(true));
      nodes.push(discard);
    }
    if (editor.conflict) {
      const reapply = el('button', 'btn btn--outline btn--sm', '保留我的修改并重新加载最新配置');
      reapply.type = 'button'; reapply.addEventListener('click', rebaseEditor);
      nodes.push(reapply);
    }
    dom.modelErrors.replaceChildren(...nodes);
  }
  if (dom.modelSave) {
    dom.modelSave.disabled = built.errors.length > 0 || !ready || !dirty || state.modelsSaving;
    setText(dom.modelSave, state.modelsSaving ? '正在保存…' : '保存');
  }
  if (dom.modelCancel) setText(dom.modelCancel, editor.confirmClose ? '继续编辑' : '取消');
  setText(dom.modelSaveNote, dirty ? '保存后立即生效，并自动同步到 Kimi Work。' : '所有更改已保存。');
}

/* ---------- 保存与筛选 ---------- */

async function saveCatalogue(models, { close = true, message = '已保存，正在自动同步到 Kimi Work。' } = {}) {
  const data = state.data;
  if (!data || state.modelsSaving) return false;
  if (!configReady(data)) { showToast('配置暂不可用，请重启应用后再试。', 'error'); return false; }
  if (state.conns.editing) {
    applyConnectionEditor();
    if (state.conns.editing) { showToast('有一家服务商的编辑表单尚未通过检查，请先修正或取消后再保存。', 'error'); return false; }
  }
  state.modelsSaving = true;
  const epoch = state.stateReadEpoch, key = state.key;
  const current = () => epoch === state.stateReadEpoch && key === state.key;
  renderEditor(); renderModels(); renderActions(data);

  try {
    const res = await request(API.workspace, {
      method: 'POST',
      body: { revision: state.editor?.baseRevision ?? data.revision, models, connections: connectionPayload(state.conns.draft) },
    });
    if (!current()) return false;
    state.modelsSaving = false;
    if (res?.state) {
      adoptState(res.state, { external: true });
      Object.assign(state.conns, {
        base: savedConnectionsSignature(state.data), baseRevision: state.data.revision ?? null,
        baseEntity: connectionDraftFrom(state.data), draft: connectionDraftFrom(state.data), dirty: false,
      });
      state.lastSync = Date.now();
      if (close) state.editor = null;
      state.deleteId = null;
      renderAll(); renderEditor();
      showToast(res?.syncRequired === false ? '已保存（仅本机网关设置更新，无需同步 Kimi）。' : message, 'ok');
      return true;
    }
    await loadState({ silent: true });
    if (!current()) return false;
    showToast('模型配置已提交，状态已刷新。', 'ok');
    return true;
  } catch (error) {
    if (!current()) return false;
    state.modelsSaving = false;
    await handleSaveFailure(error, 'models');
    return false;
  } finally {
    if (current()) { state.modelsSaving = false; renderEditor(); renderModels(); if (state.data) renderActions(state.data); }
  }
}

function onModelFilter(filter) {
  state.filter = filter;
  [['all', dom.filterAll], ['vision', dom.filterVision], ['tools', dom.filterTools], ['reasoning', dom.filterReasoning]]
    .forEach(([name, btn]) => btn?.setAttribute('aria-pressed', String(name === filter)));
  renderModels();
}

function clearModelQuery() {
  state.query = '';
  if (dom.modelQ) dom.modelQ.value = '';
  setHidden(dom.modelQClear, true);
  renderModels();
  dom.modelQ?.focus?.();
}

function resetModelSignature() { modelSignature = ''; }

export {
  applyBudgetPreset, applyInferredModelDefaults, catalogueWith, chooseUpstreamProtocol,
  clearModelQuery, closeEditor, closePicker, connectionRowsOf, connectionsAvailable,
  connectionsChanged, declaredEfforts, diffValue, editorDirty, errorNeedsAdvanced, findModel,
  isCapable, modelIdFromAlias, modelSignature, modelThreeWayDiff, onModelFilter, openEditor,
  openPicker, pickCandidate, pickerScope, readEditorFields, renderEditor, renderFailoverRows,
  renderModels, renderPicker, resetModelSignature, resolveAlias, routeIdFor, runConnectionCheck,
  runDiscovery, saveCatalogue, scheduleSearch, searchCandidates, suggestedRouteId, testModelSpeed,
  toggleEffortChoice, validateEditor,
};
