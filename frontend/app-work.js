import { configInfo, configReady } from './app-connections.js';
import { API, POLICY_MODE_WORD, catalogModelLabel, dom, fmtCount, fmtTime, iconUse, modelLabel, renderErrorList, request, setDot, setHidden, setText, showToast, state } from './app-core.js';
import { declaredEfforts, findModel, isCapable, modelIdFromAlias, modelSignature, resolveAlias } from './app-models.js';
import { isInFlight } from './app-overview.js';
import { adoptState, handleSaveFailure, loadState, renderAll } from './app.js';
import { sanitizeReasonFallback } from './connection-form.js';
import { el, resetSectionSignatures, sectionChanged, syncSelectOptions } from './ui-primitives.js';

const SUBAGENT_ROLES = [
  { key: 'plan', label: '规划（plan）', phrase: '用于 plan 架构规划、方案设计与任务拆解' },
  { key: 'coder', label: '编码（coder）', phrase: '用于 coder 代码编写、修改与调试' },
  { key: 'explore', label: '探索（explore）', phrase: '用于 explore 只读代码检索与资料查阅' },
];

/* 独立的人话运行状态映射，避免渲染 app-core.js 中的历史术语。 */
const CLEAN_RUNTIME_STATE = {
  'not-prepared': { tone: 'neutral', word: '等待准备', note: '尚未同步子代理配置。' },
  'waiting-launch': { tone: 'warn', word: '等待启动', note: '配置已就绪，打开或重启 Kimi Work 后开始生效。' },
  'pending-policy': { tone: 'warn', word: '等待生效', note: 'Kimi Work 尚未加载最新子代理设置。' },
  loaded: { tone: 'ok', word: '已加载', note: 'Kimi Work 已加载子代理设置。' },
  'heartbeat-stale': { tone: 'warn', word: '状态待刷新', note: 'Kimi Work 之前已加载设置，当前连接状态待刷新。' },
  'policy-unavailable': { tone: 'bad', word: '设置不可用', note: '暂时无法读取子代理设置。' },
  unavailable: { tone: 'bad', word: '暂不可用', note: '子代理运行状态暂不可用。' },
  unsupported: { tone: 'bad', word: '当前版本暂不支持', note: '当前 Kimi 版本暂不支持此项配置，主模型切换与翻译可继续独立使用。' },
  'scope-conflict': { tone: 'bad', word: '目录不一致', note: '当前运行的 Kimi 与配置所在目录不一致。' },
  outdated: { tone: 'warn', word: '版本需更新', note: '当前 Kimi 版本与已保存的子代理设置不匹配。' },
  conflict: { tone: 'bad', word: '配置冲突', note: '配置文件中存在其他自定义内容，为防误改未自动覆盖。' },
  'file-applied': { tone: 'ok', word: '设置已写入', note: '子代理配置已写入本地文件，新建会话或重启 Kimi Work 后生效。' },
  'waiting-config': { tone: 'warn', word: '等待写入', note: '当前设置尚未写入本地配置文件。' },
  restored: { tone: 'neutral', word: '已恢复默认', note: '已撤销自定义子代理设置，Kimi Work 将使用默认模型。' },
  inherit: { tone: 'neutral', word: '跟随主模型', note: '未单独指定子代理，Kimi Work 将跟随当前对话的主模型。' },
  blocked: { tone: 'bad', word: '已暂停', note: '因配置文件存在冲突，当前设置未生效。' },
  unverified: { tone: 'warn', word: '等待确认', note: '尚未确认当前 Kimi 版本支持多模型子代理，暂未写入配置。' },
};

const SUBAGENT_CAPABILITY_MISSING = '「模型」页的「服务商与模型」列表中还没有开启工具调用能力的模型；'
  + '固定模型与模型池只能使用支持工具调用的模型。请先到「模型」页编辑对应模型，确认服务商支持后勾选「支持工具调用」。';

const capableModels = () => (Array.isArray(state.data?.models) ? state.data.models.filter(isCapable) : []);
const emptyRoles = () => ({ plan: '', coder: '', explore: '' });
const poolRow = (id, description) => ({ id, description: String(description || '').replace(/[\r\n\t ]+/g, ' ').trim().slice(0, 1000) });
const poolDraftIds = (draft) => new Set(draft?.mode === 'pool' && Array.isArray(draft.models) ? draft.models.map((r) => r && r.id) : []);

function normalizeRoles(raw) {
  const out = emptyRoles();
  if (raw && typeof raw === 'object') {
    for (const r of SUBAGENT_ROLES) if (typeof raw[r.key] === 'string' && raw[r.key].trim()) out[r.key] = raw[r.key].trim();
  }
  return out;
}

function roleDescriptionFor(modelId, defaultId, roles) {
  return [
    modelId === defaultId ? '默认子代理' : '',
    ...SUBAGENT_ROLES.filter((r) => roles && roles[r.key] === modelId).map((r) => r.phrase),
  ].filter(Boolean).join('；');
}

function isGeneratedRoleDescription(desc) {
  const text = String(desc || '').trim();
  return !text || text === '默认子代理' || text.startsWith('默认子代理；用于 ') || SUBAGENT_ROLES.some((r) => text.startsWith(r.phrase));
}

function syncRoleAssignmentsToPool(draft, prevDefault, prevRoles) {
  if (!draft || draft.mode !== 'pool') return draft;
  const roles = normalizeRoles(draft.roles);
  const nextDefault = draft.model || '';
  const assignedIds = new Set([nextDefault, ...SUBAGENT_ROLES.map((r) => roles[r.key])].filter(Boolean));
  const prevAssigned = new Set([prevDefault, ...(prevRoles ? SUBAGENT_ROLES.map((r) => prevRoles[r.key]) : [])].filter(Boolean));
  const byId = new Map(), order = [];

  for (const row of (Array.isArray(draft.models) ? draft.models : [])) {
    if (!row?.id) continue;
    const stillAssigned = assignedIds.has(row.id);
    if (!stillAssigned && prevAssigned.has(row.id) && (row.autoRole || isGeneratedRoleDescription(row.description))) continue;
    const copy = { id: row.id, description: row.description, ...(row.autoRole ? { autoRole: true } : {}) };
    if (stillAssigned) {
      const autoDesc = roleDescriptionFor(row.id, nextDefault, roles);
      if (autoDesc && (copy.autoRole || isGeneratedRoleDescription(copy.description))) { copy.description = autoDesc; copy.autoRole = true; }
    }
    byId.set(row.id, copy); order.push(row.id);
  }
  for (const id of assignedIds) {
    if (byId.has(id)) continue;
    byId.set(id, { id, description: roleDescriptionFor(id, nextDefault, roles) || '默认子代理', autoRole: true });
    order.push(id);
  }
  return { ...draft, model: nextDefault || null, roles, models: order.map((id) => byId.get(id)).filter(Boolean) };
}

function cacheDraftMode(draft) {
  if (!draft || !state.subagentModeCache) return;
  if (draft.mode === 'force') state.subagentModeCache.force = { model: draft.model || null, effort: draft.effort || null };
  else if (draft.mode === 'pool') {
    state.subagentModeCache.pool = {
      model: draft.model || null,
      models: Array.isArray(draft.models) ? draft.models.map((r) => ({ ...r })) : [],
      roles: normalizeRoles(draft.roles),
    };
  }
}

function savedTarget(data) {
  const configured = data?.subagents?.configured;
  const mode = configured && ['force', 'pool'].includes(configured.mode) ? configured.mode : 'inherit';
  return {
    mode,
    model: mode !== 'inherit'
      ? (typeof configured.model === 'string' && configured.model ? configured.model
        : typeof configured.modelAlias === 'string' && configured.modelAlias
          ? (modelIdFromAlias(configured.modelAlias) || resolveAlias(configured.modelAlias)) : null)
      : null,
    effort: mode === 'force' && typeof configured.effort === 'string' ? configured.effort : null,
    models: mode === 'pool' && Array.isArray(configured.models)
      ? configured.models.filter((r) => r && typeof r.id === 'string' && typeof r.description === 'string').map((r) => ({ id: r.id, description: r.description }))
      : [],
    roles: mode === 'pool' ? normalizeRoles(configured?.roles) : emptyRoles(),
  };
}

function draftFromSaved(data) {
  const s = savedTarget(data);
  return { mode: s.mode, model: s.model, effort: s.effort, models: s.models.map((r) => ({ ...r })), roles: { ...s.roles } };
}

function sameTarget(a, b) {
  if (!a || !b || a.mode !== b.mode) return false;
  if (a.mode === 'inherit') return true;
  if ((a.model || null) !== (b.model || null)) return false;
  if (a.mode === 'pool') {
    const l = Array.isArray(a.models) ? a.models : [], r = Array.isArray(b.models) ? b.models : [];
    if (l.length !== r.length || !l.every((x, i) => x && r[i] && x.id === r[i].id && x.description === r[i].description)) return false;
    const lr = normalizeRoles(a.roles), rr = normalizeRoles(b.roles);
    return SUBAGENT_ROLES.every((role) => lr[role.key] === rr[role.key]);
  }
  return (a.effort || null) === (b.effort || null);
}

function recomputeDraftDirty() {
  const saved = state.draftBaseEntity ?? (state.data ? savedTarget(state.data) : null);
  state.draftDirty = Boolean(state.data && state.draft) && !sameTarget(state.draft, saved);
}

function checkSubagentModel(id, list, prefix, poolIds = null) {
  const entry = list.find((item) => item && item.id === id) || null;
  if (!entry) return prefix + '已不在模型列表中，请重新选择。';
  if (!isCapable(entry)) return prefix + '暂未开启工具调用能力，无法担任子代理（可在「模型」页编辑开启）。';
  if (poolIds && !poolIds.has(id)) return prefix + '不在候选池中，请重新选择。';
  return '';
}

function evaluateSubagentDraft(draft, data) {
  const problems = [], notes = [];
  if (!data) return { problems, notes };
  if (!configReady(data)) problems.push('配置暂不可用，无法保存。请重启应用后再试。');
  if (!draft || draft.mode === 'inherit') return { problems, notes };

  const list = Array.isArray(data.models) ? data.models : [];
  const capable = list.filter(isCapable);
  const model = draft.model ? list.find((r) => r && r.id === draft.model) || null : null;
  if (!draft.model && draft.mode !== 'pool') problems.push(capable.length ? '请先选择一个子代理模型。' : SUBAGENT_CAPABILITY_MISSING);
  else if (draft.model) { const issue = checkSubagentModel(draft.model, list, '所选模型'); if (issue) problems.push(issue); }

  if (draft.mode === 'pool') {
    const pool = Array.isArray(draft.models) ? draft.models : [];
    const ids = new Set(pool.map((r) => r && r.id));
    if (!capable.length) problems.push(SUBAGENT_CAPABILITY_MISSING);
    else if (!pool.length) problems.push('候选列表还是空的，请先选择默认子代理或添加至少 1 个模型。');
    if (pool.length > 32) problems.push('候选模型最多支持 32 个。');
    if (pool.some((r) => !r || typeof r.description !== 'string' || !r.description.trim() || r.description.length > 1000 || /[\r\n\t]/.test(r.description))) {
      problems.push('每个候选模型都需要单行用途说明（不超过 1000 字）。');
    }
    for (const row of pool) {
      if (!row?.id) continue;
      const issue = checkSubagentModel(row.id, list, '候选列表中的模型');
      if (issue) { problems.push(issue); break; }
    }
    if (!draft.model || !ids.has(draft.model)) problems.push('默认子代理模型必须在候选列表中。');
    const roles = normalizeRoles(draft.roles);
    for (const role of SUBAGENT_ROLES) {
      if (!roles[role.key]) continue;
      const issue = checkSubagentModel(roles[role.key], list, role.label + ' 所选模型', ids);
      if (issue) problems.push(issue);
    }
    return { problems, notes };
  }

  if (draft.effort && model && !declaredEfforts(model).includes(draft.effort)) {
    problems.push('该模型暂不支持「' + draft.effort + '」思考深度，请换一个档位或选择「自动」。');
  }
  if (!draft.effort && model && !model.reasoning) notes.push('该模型未开启深度思考，保存后将使用自动档位。');
  return { problems, notes };
}

function evaluateBinding(data) {
  if (!data) return { tone: 'neutral', word: '读取中', note: '' };
  const saved = savedTarget(data), policy = data.subagents?.policy || {}, runtime = data.subagents?.runtime || {};
  const observed = runtime.observed?.state === 'observed-schema';
  const runtimeState = typeof runtime.state === 'string' ? runtime.state : 'unavailable';
  const info = CLEAN_RUNTIME_STATE[runtimeState] || { tone: 'neutral', word: '待确认', note: '' };

  if (data.configuration?.state !== 'ready') return { tone: 'bad', word: '配置' + configInfo(data).word, note: '配置文件当前不可用，保存已禁用。重启应用后重新载入。' };
  if (runtimeState === 'conflict' || policy.mode === 'blocked') {
    return { tone: 'bad', word: policy.mode === 'blocked' ? '设置已暂停' : '配置冲突',
      note: sanitizeReasonFallback(policy.reason || runtime.reason || '') || '配置文件中存在其他自定义内容，为防误改未覆盖，请检查后重试。' };
  }
  if (saved.mode === 'inherit') {
    if (runtimeState === 'loaded' && policy.mode === 'inherit' && runtime.mode === 'inherit') return { tone: 'ok', word: '跟随主模型已生效', note: '子代理正在跟随当前对话的主模型运行。' };
    if (runtimeState === 'file-applied' && policy.mode === 'inherit') return { tone: 'ok', word: '已恢复跟随主模型', note: '设置已写入本地配置文件，Kimi Work 重新载入后生效。' };
    return info;
  }
  if (runtimeState === 'file-applied' || runtimeState === 'waiting-config' || runtimeState === 'unverified') {
    const target = saved.mode === 'pool' ? '模型池（' + saved.models.length + ' 个候选）' : '固定子代理模型';
    if (observed) return { tone: saved.mode === 'pool' ? 'ok' : 'warn', word: '多模型配置已识别', note: target + '已被 Kimi Work 读取到；具体任务实际选用哪个模型以 Kimi 派发为准。' };
    if (runtimeState !== 'file-applied') return { tone: 'warn', word: info.word, note: '当前设置尚未确认写入本地配置：' + (info.note || '等待 Kimi 完成兼容性检查。') };
    return { tone: 'warn', word: '已写入，待 Kimi 启用', note: target + '已写入本地配置文件；在 Kimi Work 中新建对话或重启后即可生效。' };
  }
  if (runtimeState === 'inherit' || runtimeState === 'restored') return { tone: 'warn', word: '尚未启用', note: '当前目标尚未写入本地配置；保存后请等待配置更新。' };
  if (runtimeState === 'loaded' && runtime.mode === saved.mode) {
    return {
      tone: observed ? 'ok' : 'warn', word: observed ? 'Kimi 已加载设置' : '等待首次派发验证',
      note: observed ? 'Kimi Work 已加载与已保存目标一致的模式并识别到模型池；具体选用仍由主模型按用途说明决定。'
        : 'Kimi Work 已加载配置，但暂未观察到子代理调用，请先在 Kimi Work 试跑一次子代理任务。',
    };
  }
  return info;
}

function renderPoolList(draft, capable) {
  if (!dom.saPoolList) return;
  const pool = draft.mode === 'pool' && Array.isArray(draft.models) ? draft.models : [];
  const sig = JSON.stringify([pool, draft.model || null, state.subagentSaving,
    (Array.isArray(state.data?.models) ? state.data.models : []).map((m) => [m.id, m.name || '', m.upstreamModelId || '', m.tools === true])]);
  if (!sectionChanged('subagents-pool', sig) && dom.saPoolList.dataset.signature === sig) return;
  dom.saPoolList.dataset.signature = sig;

  const rows = pool.map((row) => {
    const item = el('div', 'pool__row');
    const shownName = catalogModelLabel(state.data, row.id);
    const id = el('span', 'mono cell-id', shownName);
    id.setAttribute('title', shownName);
    const head = el('p', 'pool__head');
    head.append(id);
    if (row.id === draft.model) head.append(el('span', 'tag tag--saved', '默认'));
    if (!capable.some((e) => e.id === row.id)) head.append(el('span', 'pool__name', '不在列表中'));
    const remove = el('button', 'iconbtn iconbtn--danger pool__remove');
    remove.type = 'button'; remove.dataset.poolRemove = row.id; remove.setAttribute('aria-label', '从池中移除 ' + shownName);
    remove.disabled = state.subagentSaving; remove.append(iconUse('i-trash'));
    item.append(head, el('p', 'pool__note', row.description || '—'), remove);
    return item;
  });
  const emptyText = pool.length ? (pool.length >= 32 ? '候选模型已达上限 32 个。' : '')
    : capable.length ? '还没有候选模型。在上方选择角色模型，或在下方选择模型并填写用途后加入。'
      : '「模型」页中还没有开启工具调用能力的模型；请先前往「模型」页确认能力。';
  if (emptyText) rows.push(el('p', 'pool__empty', emptyText));
  dom.saPoolList.replaceChildren(...rows);
}

function renderSubagents() {
  const data = state.data;
  if (!data) return;
  const draft = state.draft || draftFromSaved(data);
  const ready = configReady(data), busy = isInFlight(data.operation), locked = !ready || busy || state.subagentSaving;
  const capable = capableModels(), catalogue = Array.isArray(data.models) ? data.models : [], missingCapable = capable.length === 0;
  const { problems, notes } = evaluateSubagentDraft(draft, data);

  if (dom.saCapabilityNote) {
    setHidden(dom.saCapabilityNote, !missingCapable);
    setHidden(dom.saCapabilityNextRow, !missingCapable);
    setText(dom.saCapabilityNote, missingCapable
      ? (catalogue.length
        ? '「模型」页的「服务商与模型」列表中有 ' + fmtCount(catalogue.length) + ' 个模型，但都尚未开启工具调用能力；'
          + '固定模型与模型池只列出支持工具调用的模型。请前往「模型」页核实对应模型是否支持工具调用，确认后再勾选「支持工具调用」。'
        : '模型列表还是空的，固定模型与模型池暂无可选模型。请先前往「模型」页的「服务商与模型」列表添加或启用模型，并开启「支持工具调用」。')
      : '');
  }

  for (const [radio, mode] of [[dom.modeInherit, 'inherit'], [dom.modeForce, 'force'], [dom.modePool, 'pool']]) {
    if (radio) { radio.checked = draft.mode === mode; radio.disabled = locked; }
  }
  setHidden(dom.saForceFields, draft.mode !== 'force');
  setHidden(dom.saPoolFields, draft.mode !== 'pool');

  const modelOptions = (emptyLabel, currentValue) => {
    const opts = [{ value: '', label: emptyLabel }, ...capable.map((m) => ({ value: m.id, label: modelLabel(m) }))];
    if (currentValue && !capable.some((m) => m.id === currentValue)) opts.push({ value: currentValue, label: catalogModelLabel(state.data, currentValue) + '（不在列表中）' });
    return opts;
  };

  if (draft.mode === 'pool') {
    const poolIds = poolDraftIds(draft), roles = normalizeRoles(draft.roles), roleDisabled = locked || missingCapable;
    if (dom.saRoleDefault) {
      syncSelectOptions(dom.saRoleDefault, modelOptions(missingCapable ? '暂无支持工具调用的模型' : '选择默认子代理模型', draft.model || ''), draft.model || '');
      dom.saRoleDefault.disabled = roleDisabled;
    }
    for (const [sel, key] of [[dom.saRolePlan, 'plan'], [dom.saRoleCoder, 'coder'], [dom.saRoleExplore, 'explore']]) {
      if (sel) { syncSelectOptions(sel, modelOptions('跟随默认子代理', roles[key]), roles[key]); sel.disabled = roleDisabled; }
    }
    const remaining = capable.filter((m) => !poolIds.has(m.id));
    const pendingAdd = dom.saPoolAdd && remaining.some((m) => m.id === dom.saPoolAdd.value) ? dom.saPoolAdd.value : '';
    syncSelectOptions(dom.saPoolAdd, [{ value: '', label: missingCapable ? '暂无支持工具调用的模型' : '选择要加入的模型' }, ...remaining.map((m) => ({ value: m.id, label: modelLabel(m) }))], pendingAdd);
    if (dom.saPoolAdd) dom.saPoolAdd.disabled = locked || missingCapable || poolIds.size >= 32;
    if (dom.saPoolAppend) dom.saPoolAppend.disabled = locked || !dom.saPoolAdd?.value || poolIds.size >= 32;
    if (dom.saPoolDesc) dom.saPoolDesc.disabled = locked || poolIds.size >= 32;

    const defaultOptions = poolIds.size
      ? Array.from(poolIds).map((id) => ({ value: id, label: catalogModelLabel(state.data, id) + (capable.some((e) => e.id === id) ? '' : '（不在列表中）') }))
      : [{ value: '', label: '请先选择默认子代理或加入候选模型' }];
    syncSelectOptions(dom.saPoolDefault, defaultOptions, draft.model || '');
    if (dom.saPoolDefault) dom.saPoolDefault.disabled = locked || !poolIds.size;
    setText(dom.saPoolCount, poolIds.size + ' / 32');
    renderPoolList(draft, capable);

    const poolProblems = [
      draft.model && !poolIds.has(draft.model) ? '默认子代理模型必须在候选列表中。' : '',
      poolIds.size > 32 ? '候选模型最多支持 32 个。' : '',
      Array.isArray(draft.models) && draft.models.some((r) => !r || !String(r.description || '').trim()) ? '每个候选模型都需要填写用途说明。' : '',
    ].filter(Boolean);
    renderErrorList(dom.saPoolErrors, poolProblems);
    setText(dom.saModelHint, missingCapable ? '「模型」页暂无开启工具调用的模型；请先前往「模型」页确认能力。' : '已添加 ' + poolIds.size + ' / 32 个候选 · 仅支持开启工具调用的模型。');
    setText(dom.saEffortHint, '模型池不设统一思考深度，各候选模型使用自身的默认思考设置。');
  } else {
    syncSelectOptions(dom.saModel, modelOptions(capable.length ? '选择子代理模型' : '暂无支持工具调用的模型', draft.model || ''), draft.model || '');
    if (dom.saModel) dom.saModel.disabled = draft.mode !== 'force' || locked;
    const model = draft.model ? findModel(draft.model) : null, list = declaredEfforts(model);
    const extra = draft.effort && !list.includes(draft.effort) ? draft.effort : null;
    const effortOptions = [
      { value: '', label: model?.defaultEffort ? '自动（默认 ' + model.defaultEffort + '）' : '自动' },
      ...list.map((v) => ({ value: v, label: v === model?.defaultEffort ? v + '（默认）' : v })),
      ...(extra ? [{ value: extra, label: extra + '（暂不支持）' }] : []),
    ];
    syncSelectOptions(dom.saEffort, effortOptions, draft.effort || '');
    if (dom.saEffort) dom.saEffort.disabled = draft.mode !== 'force' || !model || locked;
    setText(dom.saModelHint, missingCapable ? '「模型」页暂无开启工具调用的模型；请先前往「模型」页确认能力。' : '仅列出开启了工具调用能力的模型，共 ' + capable.length + ' 个。');
    setText(dom.saEffortHint, notes[0] || (model
      ? (list.length ? '可选该模型支持的 ' + list.length + ' 个思考档位。' : '该模型未配置可选档位，将使用自动模式。')
      : (missingCapable ? '请先在「模型」页为模型开启工具调用。' : '请先选择子代理模型。')));
  }

  renderErrorList(dom.saWarning, problems);
  renderErrorList(dom.saErrors, state.subagentErrors);
  const dirty = state.draftDirty;
  if (dom.saSave) { dom.saSave.disabled = !dirty || problems.length > 0 || locked; setText(dom.saSave, state.subagentSaving ? '正在保存…' : '保存目标'); }
  if (dom.saReset) dom.saReset.disabled = !dirty || state.subagentSaving;
  if (dom.saDraft) {
    setText(dom.saDraft, !ready ? '配置暂不可用，无法保存' : problems.length ? problems[0] : !dirty ? '所有更改已保存' : '有尚未保存的修改');
    dom.saDraft.dataset.dirty = String(dirty); dom.saDraft.dataset.blocked = String(problems.length > 0);
  }

  const saved = savedTarget(data), policy = data.subagents?.policy || {}, runtime = data.subagents?.runtime || {};
  const configPath = typeof data.subagents?.configPath === 'string' ? data.subagents.configPath : '';
  const savedRoles = SUBAGENT_ROLES.filter((r) => saved.roles?.[r.key]).map((r) => r.key + '=' + catalogModelLabel(state.data, saved.roles[r.key]));
  setText(dom.saSavedMode, POLICY_MODE_WORD[saved.mode] || saved.mode);
  setText(dom.saSavedSub, saved.mode === 'inherit' ? '跟随当前对话主模型'
    : saved.mode === 'pool'
      ? [saved.model ? '默认 ' + catalogModelLabel(state.data, saved.model) : '未指定默认', savedRoles.join(' · '), saved.models.length + ' 个候选'].filter(Boolean).join(' · ')
      : (saved.model ? catalogModelLabel(state.data, saved.model) : '未选择') + (saved.effort ? ' · 档位 ' + saved.effort : ' · 档位自动'));
  setText(dom.saPolicyMode, POLICY_MODE_WORD[policy.mode] || policy.mode || '—');
  setText(dom.saPolicySub, policy.mode === 'blocked' ? '配置文件中存在其他自定义冲突，未自动覆盖' : '本地配置文件' + (configPath ? ' · ' + configPath : '已读取'));
  if (dom.saPolicySub) dom.saPolicySub.title = [configPath, sanitizeReasonFallback(policy.reason || '')].filter(Boolean).join(' · ');

  const runtimeInfo = CLEAN_RUNTIME_STATE[runtime.state] || { tone: 'neutral', word: runtime.state ? '待确认' : '未知', note: '' };
  setDot(dom.rtStateDot, runtimeInfo.tone); setText(dom.rtState, runtimeInfo.word);
  setText(dom.rtSub, [POLICY_MODE_WORD[runtime.mode] || '', runtime.version ? 'v' + runtime.version : '',
    runtime.lastSpawn && typeof runtime.lastSpawn.modelAlias === 'string' ? '最近启动 ' + resolveAlias(runtime.lastSpawn.modelAlias) : ''].filter(Boolean).join(' · ') || '—');

  const verdict = evaluateBinding(data);
  setDot(dom.saVerdictDot, verdict.tone); setText(dom.saVerdictWord, verdict.word); setText(dom.saVerdictNote, verdict.note);
  setText(dom.saObservedNote, runtime.observed?.state === 'observed-schema'
    ? '已检测到 Kimi Work 读取了多模型子代理配置（' + fmtTime(runtime.observed.at) + '）；实际选用模型以主模型派发为准。'
    : '暂未检测到子代理多模型生效，请先在 Kimi Work 发起一次子代理任务后刷新。' + (runtime.compatibility?.state === 'source-compatible' ? '（当前 Kimi 版本已兼容）' : ''));
}

/* ---------- 子代理草稿更新 ---------- */

function commitDraft(nextDraft) {
  state.draft = nextDraft; cacheDraftMode(state.draft); state.subagentErrors = []; recomputeDraftDirty(); renderSubagents();
}

function setMode(mode) {
  if (!state.draft || !configReady(state.data) || !['inherit', 'force', 'pool'].includes(mode) || mode === state.draft.mode) return;
  cacheDraftMode(state.draft);
  const saved = state.data ? savedTarget(state.data) : null;
  if (mode === 'inherit') {
    state.draft = { mode: 'inherit', model: null, effort: null, models: [], roles: emptyRoles() };
  } else if (mode === 'pool') {
    const cached = state.subagentModeCache?.pool, seen = new Set(), seed = [];
    const sourceRows = cached ? (Array.isArray(cached.models) ? cached.models : [])
      : [...(Array.isArray(state.draft.models) ? state.draft.models : []), ...(Array.isArray(saved?.models) ? saved.models : [])];
    for (const r of sourceRows) {
      if (typeof r?.id !== 'string' || !r.id || seen.has(r.id) || !isCapable(findModel(r.id))) continue;
      const row = poolRow(r.id, r.description);
      if (!row.description) continue;
      if (r.autoRole) row.autoRole = true;
      seen.add(r.id); seed.push(row);
    }
    const rawRoles = normalizeRoles(cached ? cached.roles : (saved?.mode === 'pool' ? saved.roles : null));
    const cleanRoles = emptyRoles();
    for (const role of SUBAGENT_ROLES) if (rawRoles[role.key] && seen.has(rawRoles[role.key])) cleanRoles[role.key] = rawRoles[role.key];
    const preferredDefault = (cached?.model && seen.has(cached.model) && cached.model) || (saved?.model && seen.has(saved.model) && saved.model) || (seed[0]?.id || null);
    state.draft = { mode: 'pool', effort: null, models: seed, model: preferredDefault, roles: cleanRoles };
  } else {
    const cached = state.subagentModeCache?.force;
    const cachedModel = cached?.model && isCapable(findModel(cached.model)) ? cached.model : null;
    const seed = cachedModel || (saved && saved.mode !== 'inherit' && saved.model && isCapable(findModel(saved.model)) && saved.model)
      || (state.draft.model && isCapable(findModel(state.draft.model)) && state.draft.model) || (capableModels()[0]?.id || null);
    state.draft = { mode: 'force', model: seed || null, effort: cachedModel && cached.effort ? cached.effort : null, models: [], roles: emptyRoles() };
  }
  state.subagentErrors = []; recomputeDraftDirty(); renderSubagents();
}

function pickModel(id) {
  if (state.draft?.mode === 'force' && isCapable(findModel(id))) commitDraft({ ...state.draft, model: id, effort: state.draft.model === id ? state.draft.effort : null });
}
function pickEffort(value) { if (state.draft?.mode === 'force') commitDraft({ ...state.draft, effort: value || null }); }

function pickRoleDefault(id) {
  if (state.draft?.mode !== 'pool' || (id && !isCapable(findModel(id)))) return;
  const prevDefault = state.draft.model || '', prevRoles = normalizeRoles(state.draft.roles);
  commitDraft(syncRoleAssignmentsToPool({ ...state.draft, model: id || null, roles: prevRoles }, prevDefault, prevRoles));
}

function pickRoleModel(roleKey, id) {
  if (state.draft?.mode !== 'pool' || !SUBAGENT_ROLES.some((r) => r.key === roleKey) || (id && !isCapable(findModel(id)))) return;
  const prevDefault = state.draft.model || '', prevRoles = normalizeRoles(state.draft.roles);
  commitDraft(syncRoleAssignmentsToPool({ ...state.draft, model: state.draft.model || id || null, roles: { ...prevRoles, [roleKey]: id || '' } }, prevDefault, prevRoles));
}

function pickPoolDefault(id) {
  if (state.draft?.mode !== 'pool' || !id || !poolDraftIds(state.draft).has(id)) return;
  const prevDefault = state.draft.model || '', prevRoles = normalizeRoles(state.draft.roles);
  commitDraft(syncRoleAssignmentsToPool({ ...state.draft, model: id, roles: prevRoles }, prevDefault, prevRoles));
}

function appendPoolModel(id, description) {
  if (state.draft?.mode !== 'pool' || !isCapable(findModel(id))) return;
  const row = poolRow(id, description);
  if (!row.description || poolDraftIds(state.draft).has(id) || state.draft.models.length >= 32) return;
  commitDraft({ ...state.draft, models: state.draft.models.concat([row]), model: state.draft.model || id });
}

function removePoolModel(id) {
  if (state.draft?.mode !== 'pool' || !poolDraftIds(state.draft).has(id)) return;
  const models = state.draft.models.filter((r) => r.id !== id);
  const nextRoles = normalizeRoles(state.draft.roles);
  for (const role of SUBAGENT_ROLES) if (nextRoles[role.key] === id) nextRoles[role.key] = '';
  commitDraft({ ...state.draft, model: state.draft.model === id ? (models[0]?.id || null) : state.draft.model, models, roles: nextRoles });
}

function discardDraft() {
  if (!state.data) return;
  if (state.subagentModeCache) state.subagentModeCache = { force: null, pool: null };
  Object.assign(state, { draft: draftFromSaved(state.data), draftBaseEntity: draftFromSaved(state.data), draftBaseRevision: state.data.revision ?? null, draftDirty: false, subagentErrors: [] });
  renderSubagents();
}

async function saveSubagentTarget() {
  const data = state.data;
  if (!data || state.subagentSaving || !state.draft) return;
  if (!configReady(data)) { state.subagentErrors = ['配置暂不可用，无法保存子代理设置。请先重启应用。']; renderSubagents(); return; }
  const { problems } = evaluateSubagentDraft(state.draft, data);
  if (problems.length) { state.subagentErrors = problems; renderSubagents(); return; }

  state.subagentSaving = true;
  const epoch = state.stateReadEpoch, key = state.key;
  const current = () => epoch === state.stateReadEpoch && key === state.key;
  renderSubagents();
  try {
    const payload = { revision: state.draftBaseRevision ?? data.revision, mode: state.draft.mode };
    if (state.draft.mode === 'force') { payload.model = state.draft.model; if (state.draft.effort) payload.effort = state.draft.effort; }
    else if (state.draft.mode === 'pool') {
      payload.model = state.draft.model;
      payload.models = state.draft.models.map((r) => ({ id: r.id, description: r.description }));
      const roles = normalizeRoles(state.draft.roles);
      const activeRoles = Object.fromEntries(SUBAGENT_ROLES.filter((r) => roles[r.key]).map((r) => [r.key, roles[r.key]]));
      if (Object.keys(activeRoles).length) payload.roles = activeRoles;
    }
    const res = await request(API.subagents, { method: 'POST', body: payload });
    if (!current()) return;
    state.subagentSaving = false;
    if (res?.state) { adoptState(res.state, { external: true }); state.lastSync = Date.now(); }
    else { await loadState({ silent: true }); if (!current()) return; }

    if (state.subagentModeCache) state.subagentModeCache = { force: null, pool: null };
    state.draft = draftFromSaved(state.data); cacheDraftMode(state.draft);
    Object.assign(state, { draftBaseEntity: draftFromSaved(state.data), draftBaseRevision: state.data.revision ?? null, draftDirty: false, subagentErrors: [] });
    renderAll();

    const rt = state.data?.subagents?.runtime?.state, ps = state.data?.subagents?.policy?.state;
    const conflicted = rt === 'conflict' || ps === 'conflict' || state.data?.subagents?.policy?.mode === 'blocked';
    const written = rt === 'file-applied' || rt === 'loaded';
    showToast(state.draft.mode === 'inherit'
      ? (conflicted ? '已保存为跟随主模型，但配置文件存在冲突未覆盖，请查看下方状态。' : '已保存为跟随主模型并同步到 Kimi Work 配置。')
      : state.draft.mode === 'pool'
        ? (written ? '子代理角色分配已写入 config.toml，新建会话后生效。' : '模型池已保存，生效进度请查看当前状态。')
        : (written ? '固定子代理模型已保存并写入 config.toml，新建会话后生效。' : '目标已保存，生效进度请查看当前状态。'), conflicted ? 'warn' : 'ok');
  } catch (error) {
    if (!current()) return;
    state.subagentSaving = false;
    state.subagentErrors = [sanitizeReasonFallback(error?.message || '') || '保存失败，请重试。'];
    await handleSaveFailure(error, 'subagents');
    if (current()) renderSubagents();
  } finally { if (current()) { state.subagentSaving = false; if (state.data) renderSubagents(); } }
}

function resetSubagentSignatures() {
  resetSectionSignatures('subagents-');
  delete dom.saModel?.dataset?.optionsSignature;
  delete dom.saEffort?.dataset?.optionsSignature;
  delete dom.saPoolList?.dataset?.signature;
}

export {
  appendPoolModel, discardDraft, draftFromSaved, pickEffort, pickModel, pickPoolDefault,
  pickRoleDefault, pickRoleModel, recomputeDraftDirty, removePoolModel, renderSubagents,
  resetSubagentSignatures, saveSubagentTarget, savedTarget, setMode, syncRoleAssignmentsToPool,
};
