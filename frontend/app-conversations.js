import { $, API, MODEL_ALIAS_PREFIXES, MODEL_ALIAS_UUID_PREFIX, dom, fmtCount, fmtK, reasonText, request, setHidden, setText, showToast, state, stripModelAliasPrefix } from './app-core.js';
import { savedIntegrationMode } from './app-overview.js';
import { loadState } from './app.js';
import { sanitizeReasonFallback } from './connection-form.js';
import { el, isComposingEnter, sectionChanged, syncSelectOptions } from './ui-primitives.js';

const OFFICIAL_MODEL_NAMES = {
  'k3-agent': '官方 · K3', 'k3d1-agent': '官方 · K3.1 Pro', 'k2d8-preview': '官方 · K2.8 Preview',
  'kimi-k3': '官方 · K3', 'kimi-k3.1': '官方 · K3.1 Pro', 'kimi-k2.8': '官方 · K2.8 Preview',
};
const KIMI_COMPATIBLE_ID = /^kimi-k3-kwp-[0-9a-f]{64}$/i;
const EFFORT_ORDER = ['off', 'low', 'medium', 'high', 'xhigh', 'max'];

const CONVERSATION_REASONS = {
  conversation_database_missing: '还没有找到 Kimi Work 会话记录，请先在 Kimi Work 中开始一段对话。',
  conversation_database_schema_unsupported: '当前 Kimi Work 会话数据格式暂不支持切换。',
  conversation_node_unavailable: '未检测到读取会话所需的 Kimi 运行组件，请重新打开 Kimi 后重试。',
  conversation_database_busy: 'Kimi 会话文件正在被占用，请稍候点击刷新。',
  conversation_profile_unsupported: '诊断隔离模式下不支持切换会话模型，请使用正常模式打开 Kimi。',
  conversation_rollback_failed: '恢复原会话设置时未完全成功，请检查 Kimi 状态后刷新。',
  conversation_kimi_restart_required: '切换会话模型需要先正常关闭并重开 Kimi，请重试并确认自动重启。',
  conversation_kimi_restart_failed: '未能自动重启 Kimi，请手动打开 Kimi 后继续。',
  conversation_kimi_stop_failed: '未能自动退出 Kimi，请先手动退出 Kimi 窗口后再重试。',
  invalid_conversation_target_model: '目标模型已不在当前可切换列表中，请刷新会话后重选。',
  invalid_conversation_thinking_level: '目标模型不支持所选的思考深度，请改选其他档位。',
  invalid_conversation_migration_target: '该模型名下没有需要升级的旧会话。',
  invalid_conversation_rebind: '更换会话模型请求无效，请刷新页面后重试。',
  invalid_conversation_keys: '所选会话已发生变化，请刷新列表后重选。',
};

const conversationReasonText = (code) => (typeof code === 'string' && code ? CONVERSATION_REASONS[code] || '' : '');
const sourceWord = (sourceKind) => (sourceKind === 'kth' ? '网关' : '直连');
const displayNameOf = (model) => (model ? model.displayName || model.name || model.id || '' : '');
const directoryNameOf = (model) => (!model ? '' : (model.name && model.name !== model.id ? model.name : model.id || ''));

function withSource(name, sourceKind, isLegacy) {
  const base = String(name || '').trim();
  if (!base || base.startsWith('官方')) return base;
  return base + ' · ' + sourceWord(sourceKind) + (isLegacy ? '（旧版本）' : '');
}

function aliasSourceKind(raw) {
  if (typeof raw !== 'string' || !raw) return '';
  if (MODEL_ALIAS_PREFIXES.some((prefix) => raw.startsWith(prefix))) return 'kth';
  if (MODEL_ALIAS_UUID_PREFIX.test(raw)) return KIMI_COMPATIBLE_ID.test(stripModelAliasPrefix(raw)) ? 'kth' : 'custom';
  return '';
}

function humanizeConversationModel(alias, knownModels, stateModels, migrationTargetAlias) {
  if (typeof alias !== 'string' || !alias.trim()) return 'Kimi 官方模型';
  const raw = alias.trim();
  const known = Array.isArray(knownModels) ? knownModels : [];
  const current = known.find((m) => m && m.alias === raw);
  if (current && displayNameOf(current)) {
    return current.sourceKind === 'official' ? displayNameOf(current) : withSource(displayNameOf(current), current.sourceKind, false);
  }
  if (OFFICIAL_MODEL_NAMES[raw]) return OFFICIAL_MODEL_NAMES[raw];
  const previous = known.find((m) => m && (migrationTargetAlias ? m.alias === migrationTargetAlias : m.previousAlias === raw));
  if (previous && displayNameOf(previous)) return withSource(displayNameOf(previous), aliasSourceKind(raw) || previous.sourceKind, true);
  const stripped = stripModelAliasPrefix(raw);
  if (typeof stripped === 'string' && stripped && stripped !== raw) {
    const match = (Array.isArray(stateModels) ? stateModels : []).find((m) => m && (m.id === stripped || m.alias === stripped || m.upstreamModelId === stripped));
    if (match) return withSource(directoryNameOf(match), aliasSourceKind(raw) || (savedIntegrationMode(state.data) !== 'direct' ? 'kth' : 'custom'), false);
    return KIMI_COMPATIBLE_ID.test(stripped) ? '网关模型（未在当前列表中）' : stripped;
  }
  return KIMI_COMPATIBLE_ID.test(raw) ? '网关模型（未在当前列表中）' : raw;
}

function relativeTime(value, now = Date.now()) {
  const ms = Number(value);
  if (!Number.isFinite(ms) || ms <= 0) return '时间未知';
  const delta = Math.max(0, now - ms);
  if (delta < 60_000) return '刚刚';
  if (delta < 3_600_000) return Math.floor(delta / 60_000) + ' 分钟前';
  if (delta < 86_400_000) return Math.floor(delta / 3_600_000) + ' 小时前';
  if (delta < 7 * 86_400_000) return Math.floor(delta / 86_400_000) + ' 天前';
  const d = new Date(ms);
  return Number.isNaN(d.getTime()) ? '时间未知' : d.toLocaleDateString('zh-CN');
}

function workspaceTail(path) {
  if (typeof path !== 'string' || !path.trim()) return '未记录工作目录';
  const parts = path.replace(/\\/g, '/').split('/').filter(Boolean);
  return parts.length ? parts[parts.length - 1] : path;
}

function formatConversationAgentRef(conv) {
  if (!conv) return '';
  const title = String(conv.title || '').trim() || '未命名会话';
  const kernelId = String(conv.kernelSessionId || '').trim();
  const logicalId = String(conv.conversationId || conv.conversationKey || '').trim();
  const primaryId = kernelId || logicalId;
  const workspace = String(conv.workspacePath || '').trim();
  const recordsPath = String(conv.kernelRecordsPath || '').trim();
  if (!primaryId && !workspace && !recordsPath) return '';
  const lines = ['Kimi Work 会话：' + title];
  if (primaryId) {
    const suffix = (kernelId && logicalId && logicalId !== kernelId) ? '（逻辑 ID：' + logicalId + '）' : '';
    lines.push('- 会话 ID：' + primaryId + suffix);
  }
  if (workspace) lines.push('- 工作目录：' + workspace);
  if (recordsPath) {
    lines.push('- 记录文件：' + recordsPath);
    lines.push('读取提示：这是 Kimi Work 的 JSONL 事件日志（开头包含大量工具定义，请勿整文件直读）；请按行过滤 type 为 turn.prompt、prompt.steered、agent.message.appended 或 context.append_loop_event（event.type=="content.part"）的记录读取对话内容。');
  }
  return lines.join('\n');
}

function conversationListStatus(list) {
  if (!list) return '正在读取 Kimi Work 会话…';
  if (list.reason) return conversationReasonText(list.reason) || '无法读取 Kimi Work 会话记录，请刷新后重试。';
  if (list.application === 'unknown') return '暂时无法确认 Kimi 是否正在运行，请先点「刷新」后再切换。';
  if (!list.conversations.length) return '当前还没有可切换的 Kimi Work 会话。';
  if (!list.models.length) return '当前还没有可切换的模型，请先到「模型」页启用第三方模型。';
  return list.kimiRunning
    ? 'Kimi 正在运行：切换模型会先请您确认，随后自动关闭并重开 Kimi（约 2–3 秒）保存修改。'
    : 'Kimi 当前未运行：切换会直接保存，稍后打开 Kimi 即可接着原对话继续。';
}

function defaultEffortFor(model, ordered) {
  if (!model || model.sourceKind === 'official' || model.defaultEffort) return '';
  const list = ordered || (Array.isArray(model.supportEfforts) ? model.supportEfforts : []);
  return list.find((level) => level !== 'off') || list[0] || '';
}

function effortChoices(model) {
  if (!model) return { options: [], values: [], fallback: '' };
  if (model.sourceKind === 'official') return { options: [{ value: '', label: '官方默认' }], values: [''], fallback: '' };
  const supported = Array.isArray(model.supportEfforts) ? model.supportEfforts : [];
  const ordered = [...EFFORT_ORDER.filter((l) => supported.includes(l)), ...supported.filter((l) => !EFFORT_ORDER.includes(l)).sort()];
  const options = [];
  if (model.defaultEffort) options.push({ value: '', label: '模型默认（' + model.defaultEffort + '）' });
  else if (!ordered.length) options.push({ value: '', label: '自动' });
  for (const level of ordered) options.push({ value: level, label: level === model.defaultEffort ? level + '（默认）' : level });
  return { options, values: options.map((o) => o.value), fallback: defaultEffortFor(model, ordered) };
}

const canSwitchConversations = (list) => Boolean(list && !list.reason && list.application !== 'unknown' && !state.conversations.loading && !state.conversations.pending);

function migrationMatchesOf(list) {
  const matches = (Array.isArray(list?.models) ? list.models : []).filter((m) => m?.migrationCount > 0).map((model) => ({ model, count: model.migrationCount }));
  return { matches, count: matches.reduce((sum, entry) => sum + entry.count, 0) };
}

function labeledSelect(className, labelText, ariaLabel, dataset, options, value, disabled) {
  const select = document.createElement('select');
  select.setAttribute('aria-label', ariaLabel);
  for (const [k, v] of Object.entries(dataset)) select.dataset[k] = v;
  syncSelectOptions(select, options, value);
  select.disabled = disabled;
  const wrap = el('label', 'field field--inline ' + className);
  wrap.append(el('span', 'field__label', labelText), select);
  return { wrap, select };
}

/* ---------- 页面挂载 ---------- */

function mountConversationsPage() {
  const ui = {
    guide: dom.convGuide, guideText: dom.convGuideText, refresh: dom.convRefresh, status: dom.convStatus,
    result: dom.convResult, query: dom.convQ, queryClear: $('conv-q-clear'), count: dom.convCount,
    bodyToggle: $('conv-body-search-toggle'), bodyGo: $('conv-body-search-go'),
    list: dom.convList, empty: dom.convEmpty, emptyNote: dom.convEmptyNote,
    migration: dom.convMigrationTip, migrationText: dom.convMigrationText, migrateAll: dom.convMigrateAll,
    batch: dom.convBatch || $('conv-batch'), batchClear: dom.convBatchClear || $('conv-batch-clear'),
    batchModel: dom.convBatchModel, batchEffort: dom.convBatchEffort, batchGo: dom.convBatchGo,
    batchMigrate: dom.convBatchMigrate, batchNote: dom.convBatchNote,
    confirm: dom.convConfirm, confirmText: dom.convConfirmText, confirmSubmit: dom.convConfirmSubmit, confirmCancel: dom.convConfirmCancel,
    exportModal: $('conv-export-modal'), exportSub: $('conv-export-sub'), exportClose: $('conv-export-close'),
    exportFormat: $('conv-export-format'), exportThinking: $('conv-export-thinking'),
    exportTools: $('conv-export-tools'), exportRedact: $('conv-export-redact'),
    exportStatus: $('conv-export-status'), exportCopy: $('conv-export-copy'), exportSave: $('conv-export-save'),
    rebindModal: $('conv-rebind-modal'), rebindSub: $('conv-rebind-sub'), rebindClose: $('conv-rebind-close'),
    rebindCancel: $('conv-rebind-cancel'), rebindModel: $('conv-rebind-model'), rebindEffort: $('conv-rebind-effort'),
    rebindNote: $('conv-rebind-note'), rebindNoConfirmWrap: $('conv-rebind-noconfirm-wrap'),
    rebindNoConfirm: $('conv-rebind-noconfirm'), rebindSubmit: $('conv-rebind-submit'),
  };

  let lastSignature = '', selectionClearSeq = 0, escBound = false;
  let exportFormatValue = 'markdown';
  let exportBusy = false;
  let searchSeq = 0, exportSeq = 0;
  let searchController;

  function cancelBodySearch() {
    searchSeq++;
    searchController?.abort();
    searchController = null;
    const c = state.conversations;
    if (c.bodySearching || c.bodyMatches) setStatus(conversationListStatus(currentList()));
    c.bodySearching = false;
    c.bodyMatches = null;
    if (ui.bodyGo) { ui.bodyGo.disabled = false; setText(ui.bodyGo, '检索正文'); }
  }

  async function copyTextValue(text, okMsg) {
    const val = String(text || '').trim();
    if (!val) { showToast('当前条目没有可复制的内容。', 'warn'); return false; }
    try {
      if (typeof navigator !== 'undefined' && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
        await navigator.clipboard.writeText(val);
        showToast(okMsg || '已复制到剪贴板', 'ok');
        return true;
      }
      if (typeof document !== 'undefined' && document.body && typeof document.createElement === 'function') {
        const area = document.createElement('textarea');
        area.value = val;
        area.setAttribute('readonly', 'true');
        area.className = 'sr-only';
        document.body.append(area);
        try {
          area.select();
          if (document.execCommand?.('copy')) { showToast(okMsg || '已复制到剪贴板', 'ok'); return true; }
        } finally {
          area.remove();
        }
      }
    } catch { /* fallback below */ }
    showToast('无法写入系统剪贴板，请手动复制。', 'error');
    return false;
  }

  function buildHighlightedSnippet(snippet, needle) {
    const p = el('p', 'conv-snippet');
    const text = String(snippet || '').trim();
    const q = String(needle || '').trim();
    if (!text) return p;
    if (!q) { p.textContent = text; return p; }
    const lower = text.toLowerCase();
    const qLower = q.toLowerCase();
    let idx = 0;
    while (idx < text.length) {
      const hit = lower.indexOf(qLower, idx);
      if (hit < 0) { p.append(document.createTextNode(text.slice(idx))); break; }
      if (hit > idx) p.append(document.createTextNode(text.slice(idx, hit)));
      const mark = document.createElement('mark');
      mark.textContent = text.slice(hit, hit + q.length);
      p.append(mark);
      idx = hit + q.length;
    }
    return p;
  }

  function formatUsageTag(conv) {
    const tokens = Number(conv?.totalTokens || 0);
    const reqs = Number(conv?.requestCount || 0);
    if (tokens <= 0 && reqs <= 0) return '';
    const bits = [];
    if (tokens > 0) bits.push(fmtK(tokens) + ' tokens');
    if (reqs > 0) bits.push(fmtCount(reqs) + ' 次请求');
    if (typeof conv?.estimatedCost === 'number' && Number.isFinite(conv.estimatedCost) && conv.estimatedCost > 0) {
      const cur = conv.currency;
      const prefix = cur === 'CNY' ? '¥' : cur === 'USD' ? '$' : cur ? cur + ' ' : '预估费用 ';
      bits.push(prefix + conv.estimatedCost.toFixed(conv.estimatedCost < 0.1 ? 4 : 2));
    }
    return bits.join(' · ');
  }

  function closeExportModal() {
    exportSeq++;
    state.conversations.exportKey = '';
    setHidden(ui.exportModal, true);
  }

  function openExportModal(conv) {
    if (!ui.exportModal || !conv) return;
    state.conversations.exportKey = conv.conversationKey;
    exportFormatValue = 'markdown';
    setText(ui.exportSub, '导出《' + (conv.title || '未命名会话') + '》：默认仅保留用户提问与助手答复，并自动脱敏密钥与个人路径。');
    if (ui.exportFormat?.querySelectorAll) {
      ui.exportFormat.querySelectorAll('[data-export-fmt]').forEach((btn) => {
        btn.setAttribute('aria-pressed', String(btn.dataset.exportFmt === 'markdown'));
      });
    }
    if (ui.exportThinking) ui.exportThinking.checked = false;
    if (ui.exportTools) ui.exportTools.checked = false;
    if (ui.exportRedact) ui.exportRedact.checked = true;
    setHidden(ui.exportStatus, true);
    setText(ui.exportStatus, '');
    setHidden(ui.exportModal, false);
  }

  async function runExport(saveToFile) {
    const key = state.conversations.exportKey;
    if (!key || exportBusy) return;
    const seq = ++exportSeq;
    const format = exportFormatValue;
    exportBusy = true;
    if (ui.exportCopy) ui.exportCopy.disabled = true;
    if (ui.exportSave) ui.exportSave.disabled = true;
    setHidden(ui.exportStatus, false);
    setText(ui.exportStatus, saveToFile ? '正在生成并保存到下载目录…' : '正在生成导出内容…');
    try {
      const res = await request(API.conversationsExport, {
        method: 'POST',
        body: {
          conversationKey: key,
          format,
          includeThinking: Boolean(ui.exportThinking?.checked),
          includeTools: Boolean(ui.exportTools?.checked),
          redactSecrets: ui.exportRedact ? Boolean(ui.exportRedact.checked) : true,
          saveToFile: Boolean(saveToFile),
        },
      });
      if (seq !== exportSeq) return;
      if (saveToFile) {
        const savedPath = res?.savedPath || res?.path || '';
        setText(ui.exportStatus, savedPath ? '已保存至：' + savedPath : '导出文件已保存。');
        showToast(savedPath ? '会话已保存至 ' + savedPath : '会话导出完成。', 'ok');
      } else {
        const ok = await copyTextValue(res?.content || '', format === 'html' ? '已复制排版 HTML 到剪贴板' : '已复制 Markdown 到剪贴板');
        if (seq !== exportSeq) return;
        setText(ui.exportStatus, ok ? '已复制到剪贴板，可直接粘贴分享。' : '生成成功，但未能写入系统剪贴板。');
      }
    } catch (error) {
      if (seq !== exportSeq) return;
      const msg = sanitizeReasonFallback(error?.message || '') || '导出会话失败，请确认本机记录文件完整后重试。';
      setText(ui.exportStatus, msg);
      showToast(msg, 'error');
    } finally {
      exportBusy = false;
      if (ui.exportCopy) ui.exportCopy.disabled = false;
      if (ui.exportSave) ui.exportSave.disabled = false;
    }
  }

  function closeRebindModal() {
    state.conversations.rebindKey = '';
    setHidden(ui.rebindModal, true);
  }

  function syncRebindModalEfforts(models, selectedAlias, key) {
    const model = models.find((m) => m.alias === selectedAlias) || null;
    const choices = effortChoices(model);
    const savedEffort = state.conversations.efforts[key];
    const currentEffort = savedEffort !== undefined && choices.values.includes(savedEffort) ? savedEffort : choices.fallback;
    syncSelectOptions(ui.rebindEffort, choices.options, currentEffort);
    if (ui.rebindEffort) ui.rebindEffort.disabled = !model || model.sourceKind === 'official';
  }

  function openRebindModal(conv) {
    if (!ui.rebindModal || !conv) return;
    const list = currentList();
    const models = modelsOf(list);
    if (!models.length) { showToast('当前还没有可切换的模型，请先到「模型」页启用第三方模型。', 'warn'); return; }
    const key = conv.conversationKey;
    state.conversations.rebindKey = key;
    const currentLabel = humanizeConversationModel(conv.modelAlias, models, state.data?.models, conv.migrationTargetAlias);
    setText(ui.rebindSub, '《' + (conv.title || '未命名会话') + '》 · 当前模型：' + currentLabel);
    const selectedAlias = (state.conversations.targets[key] && state.conversations.targets[key] !== conv.modelAlias && models.some((m) => m.alias === state.conversations.targets[key]))
      ? state.conversations.targets[key]
      : (models.find((m) => m.alias !== conv.modelAlias)?.alias || '');
    const opts = models.map((m) => ({
      value: m.alias,
      disabled: m.alias === conv.modelAlias,
      label: humanizeConversationModel(m.alias, models, state.data?.models),
    }));
    syncSelectOptions(ui.rebindModel, opts, selectedAlias);
    syncRebindModalEfforts(models, selectedAlias, key);
    const running = list?.kimiRunning === true;
    setText(ui.rebindNote, running
      ? 'Kimi Work 正在运行：点击确认后将自动安全关闭并重开 Kimi（约 2–3 秒）保存修改，请先确认没有正在生成的回复。'
      : 'Kimi Work 当前未运行：更换会直接写入，下次打开 Kimi 即可接着原对话继续。');
    setHidden(ui.rebindNoConfirmWrap, !running);
    if (ui.rebindNoConfirm) ui.rebindNoConfirm.checked = Boolean(state.conversations.noConfirm);
    if (ui.rebindSubmit) ui.rebindSubmit.disabled = !selectedAlias || selectedAlias === conv.modelAlias || !canSwitchConversations(list);
    setHidden(ui.rebindModal, false);
    ui.rebindModel?.focus?.({ preventScroll: true });
  }

  async function runBodySearch() {
    const q = String(state.conversations.query || '').trim();
    if (!q) {
      state.conversations.bodyMatches = null;
      renderList();
      return;
    }
    cancelBodySearch();
    const seq = searchSeq;
    searchController = new AbortController();
    state.conversations.bodySearching = true;
    setStatus('正在扫描本地对话正文…');
    if (ui.bodyGo) { ui.bodyGo.disabled = true; setText(ui.bodyGo, '检索中…'); }
    try {
      const res = await request(API.conversationsSearch, { method: 'POST', signal: searchController.signal, body: { query: q, limit: 40 } });
      if (seq !== searchSeq) return;
      const matches = new Map();
      const rows = Array.isArray(res?.matches) ? res.matches : (Array.isArray(res?.results) ? res.results : []);
      for (const item of rows) {
        const ck = item?.conversationKey || item?.key || '';
        if (ck) matches.set(ck, { snippet: item.snippet || '', matchCount: Number(item.matchCount || 1) });
      }
      state.conversations.bodyMatches = matches;
      setStatus(matches.size
        ? '正文检索命中 ' + matches.size + ' 个会话（关键词：' + q + '）。'
        : '本地对话正文中未找到「' + q + '」。');
    } catch (error) {
      if (seq !== searchSeq) return;
      const msg = sanitizeReasonFallback(error?.message || '') || '正文检索未完成，请稍后重试。';
      showToast(msg, 'error');
      setStatus(msg);
    } finally {
      if (seq === searchSeq) {
        searchController = null;
        state.conversations.bodySearching = false;
        if (ui.bodyGo) { ui.bodyGo.disabled = false; setText(ui.bodyGo, '检索正文'); }
        renderList();
      }
    }
  }

  function anyModalOpen() {
    return Boolean((ui.exportModal && !ui.exportModal.hidden) || (ui.rebindModal && !ui.rebindModal.hidden));
  }

  function closeModals() {
    closeExportModal();
    closeRebindModal();
  }
  const setStatus = (text) => setText(ui.status, text);
  const currentList = () => state.conversations.list;
  const modelsOf = (list) => (list && Array.isArray(list.models) ? list.models : []);
  const selectedKeys = () => new Set(state.conversations.selected);
  const migrationMatches = (list = currentList()) => migrationMatchesOf(savedIntegrationMode(state.data) === 'direct' ? null : list);
  const matchedCountForModel = (model, list = currentList()) => (model ? (migrationMatches(list).matches.find((r) => r.model.alias === model.alias)?.count || 0) : 0);
  const batchModelOf = (list = currentList()) => {
    const models = modelsOf(list);
    return models.find((m) => m.alias === (state.conversations.batchModel || models[0]?.alias || '')) || null;
  };
  const switchKeys = (keys, model, list = currentList()) => {
    if (!model) return [];
    const selected = new Set(keys);
    return (list?.conversations || []).filter(r => selected.has(r.conversationKey) && r.modelAlias !== model.alias).map(r => r.conversationKey);
  };

  function setResult(text) {
    state.conversations.result = typeof text === 'string' ? text : '';
    setText(ui.result, state.conversations.result);
    setHidden(ui.result, !state.conversations.result);
  }

  function filteredConversations() {
    const list = currentList();
    if (!list || !Array.isArray(list.conversations)) return [];
    const needle = String(state.conversations.query || '').trim().toLowerCase();
    if (state.conversations.bodySearch && state.conversations.bodyMatches instanceof Map) {
      return list.conversations.filter((r) => state.conversations.bodyMatches.has(r.conversationKey));
    }
    return !needle ? list.conversations : list.conversations.filter((r) =>
      String(r.title || '').toLowerCase().includes(needle)
      || String(r.workspacePath || '').toLowerCase().includes(needle)
      || String(r.conversationId || r.conversationKey || '').toLowerCase().includes(needle));
  }

  function closeRowConfirms() {
    state.conversations.rowConfirm = null;
    if (ui.list?.querySelectorAll) for (const node of ui.list.querySelectorAll('[data-conv-confirm]')) if (node) { node.hidden = true; node.replaceChildren?.(); }
  }

  function hideConfirm() { state.conversations.confirm = null; closeRowConfirms(); setHidden(ui.confirm, true); syncBatchState(); }

  function ensureConfirmEscGuard() {
    if (escBound || typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
    escBound = true;
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && !state.conversations.pending && (state.conversations.confirm || state.conversations.rowConfirm)) {
        event.preventDefault(); event.stopPropagation(); hideConfirm();
      }
    });
  }

  function showPageConfirm(text, confirmState) {
    ensureConfirmEscGuard();
    closeRowConfirms();
    state.conversations.confirm = confirmState;
    setText(ui.confirmText, text);
    setHidden(ui.confirm, false);
    syncBatchState();
    (ui.confirmCancel || ui.confirmSubmit)?.focus?.({ preventScroll: true });
  }

  function showRowConfirm(row, conversation, model, thinkingLevel) {
    const host = row.querySelector?.('[data-conv-confirm]');
    if (!host) return;
    ensureConfirmEscGuard();
    state.conversations.confirm = null; setHidden(ui.confirm, true); closeRowConfirms();
    const remember = el('label', 'check');
    const checkbox = document.createElement('input');
    checkbox.type = 'checkbox'; checkbox.dataset.convNoconfirm = 'true';
    remember.append(checkbox, el('span', '', '本次打开面板不再重复确认'));
    const submit = el('button', 'btn btn--primary btn--sm', '确认切换并重启 Kimi');
    submit.type = 'button'; submit.dataset.convConfirmSubmit = conversation.conversationKey;
    const cancel = el('button', 'btn btn--quiet btn--sm', '取消');
    cancel.type = 'button'; cancel.dataset.convConfirmCancel = conversation.conversationKey;
    submit.addEventListener('click', () => {
      if (checkbox.checked) state.conversations.noConfirm = true;
      void submitSwitch([conversation.conversationKey], model, thinkingLevel);
    });
    cancel.addEventListener('click', () => { host.hidden = true; host.replaceChildren(); state.conversations.rowConfirm = null; });
    const actions = el('div', 'inline-confirm__actions');
    actions.append(remember, submit, cancel);
    host.replaceChildren(el('p', 'inline-confirm__text',
      '将《' + (conversation.title || '未命名会话') + '》换到「' + displayNameOf(model)
      + '」，并自动关闭重开 Kimi Work（约 2–3 秒）保存修改。请先确认没有正在生成的回复。'), actions);
    host.hidden = false;
    state.conversations.rowConfirm = conversation.conversationKey;
    syncBatchState();
    cancel.focus?.({ preventScroll: true });
  }

  function renderGuide() {
    const direct = savedIntegrationMode(state.data) === 'direct';
    if (ui.guide) ui.guide.dataset.mode = direct ? 'direct' : 'gateway';
    setText(ui.guideText, direct
      ? '当前为直连模式：在 Kimi 聊天窗口里跨服务商换模型会自动新开对话。如果想保留原对话上下文，直接在这里选好新模型即可（切换时会自动关闭并重开 Kimi，约 2–3 秒）。'
      : '当前为本机网关模式：K3、K3.1 Pro 与已启用的第三方模型都可以直接在 Kimi 聊天窗口的模型菜单里随时切换，无需来这里。此页主要用于给最初用 K2.8 Preview 创建的对话一步换模型，或一键升级旧版历史会话。');
    const migration = migrationMatches();
    setHidden(ui.migration, migration.count === 0);
    if (migration.count) setText(ui.migrationText, '发现 ' + migration.count + ' 条使用旧版模型记录的历史会话，可一键升级到当前模型。');
    if (ui.migrateAll) ui.migrateAll.disabled = migration.count === 0 || !canSwitchConversations(currentList()) || state.conversations.pending;
  }

  function renderRow(conversation, { recent = false, models = [] } = {}) {
    const key = conversation.conversationKey;
    const isSelected = selectedKeys().has(key);
    const switchable = canSwitchConversations(currentList());
    const row = el('article', 'conv-row' + (recent ? ' conv-row--recent' : '') + (isSelected ? ' is-selected' : ''));
    row.dataset.conversationKey = key;

    const checkbox = document.createElement('input');
    checkbox.type = 'checkbox'; checkbox.dataset.convSelect = key; checkbox.checked = isSelected;
    checkbox.setAttribute('aria-label', '选择会话 ' + (conversation.title || ''));
    checkbox.addEventListener('change', () => {
      selectionClearSeq += 1;
      const selected = selectedKeys();
      if (checkbox.checked) selected.add(key); else selected.delete(key);
      state.conversations.selected = Array.from(selected);
      row.classList.toggle('is-selected', checkbox.checked);
      syncBatchState();
    });
    const checkLabel = el('label', 'check conv-select');
    checkLabel.append(checkbox);

    const titleRow = el('div', 'conv-title-row');
    titleRow.append(el('strong', 'conv-title', conversation.title || '未命名会话'));
    if (recent) titleRow.append(el('span', 'tag tag--saved', '最近活跃会话'));

    const workspace = el('span', 'mono conv-workspace', workspaceTail(conversation.workspacePath));
    workspace.title = conversation.workspacePath || '';
    const time = el('time', '', relativeTime(conversation.updatedAtMs));
    if (Number.isFinite(Number(conversation.updatedAtMs)) && Number(conversation.updatedAtMs) > 0) {
      const d = new Date(Number(conversation.updatedAtMs));
      if (!Number.isNaN(d.getTime())) time.dateTime = d.toISOString();
    }
    const meta = el('p', 'conv-meta');
    meta.append(workspace, el('span', 'conv-sep', ' · '), time);
    const usageText = formatUsageTag(conversation);
    if (usageText) {
      meta.append(el('span', 'conv-sep', ' · '), el('span', 'mono conv-usage-tag', usageText));
    }

    const badge = el('span', 'tag conv-badge', humanizeConversationModel(conversation.modelAlias, models, state.data?.models, conversation.migrationTargetAlias));
    badge.dataset.convCurrent = key;
    const modelLine = el('p', 'conv-model');
    modelLine.append(el('span', 'conv-model__caption', '当前模型：'), badge);

    const main = el('div', 'conv-main');
    main.append(titleRow, meta, modelLine);
    if (conversation.modelAlias === 'k2d8-preview' && savedIntegrationMode(state.data) === 'gateway' && state.data?.integration?.mode !== 'direct') {
      main.append(el('p', 'hint conv-model-hint', '当前对话由 K2.8 Preview 创建：在 Kimi 菜单里需先切到 K3 或 K3.1 Pro 再选第三方模型；点右侧「换模型」可一步直接换好。'));
    }
    const bodyMatch = state.conversations.bodySearch && state.conversations.bodyMatches instanceof Map
      ? state.conversations.bodyMatches.get(key)
      : null;
    if (bodyMatch?.snippet) {
      main.append(buildHighlightedSnippet(bodyMatch.snippet, state.conversations.query));
    }

    if (ui.rebindModal) {
      const actions = el('div', 'conv-actions conv-actions--assets');
      const copyRefBtn = el('button', 'btn btn--quiet btn--sm', '复制给 Agent');
      copyRefBtn.type = 'button';
      copyRefBtn.dataset.convCopyId = key;
      const copyRefVal = formatConversationAgentRef(conversation);
      copyRefBtn.disabled = !copyRefVal;
      copyRefBtn.title = copyRefVal ? '复制含工作目录、记录路径与读取提示的定位文本，粘贴给其他 Agent 直接读取' : '暂未获取到会话定位信息';
      copyRefBtn.addEventListener('click', () => { void copyTextValue(copyRefVal, '已复制会话给其他 Agent'); });

      const copyPathBtn = el('button', 'btn btn--quiet btn--sm', '复制路径');
      copyPathBtn.type = 'button';
      copyPathBtn.dataset.convCopyPath = key;
      copyPathBtn.disabled = !conversation.kernelRecordsPath;
      copyPathBtn.title = conversation.kernelRecordsPath || '未找到会话记录文件路径';
      copyPathBtn.addEventListener('click', () => { void copyTextValue(conversation.kernelRecordsPath, '已复制原始路径（wire.jsonl）'); });

      const exportBtn = el('button', 'btn btn--quiet btn--sm', '导出');
      exportBtn.type = 'button';
      exportBtn.dataset.convExport = key;
      exportBtn.addEventListener('click', () => openExportModal(conversation));

      const openWsBtn = el('button', 'btn btn--quiet btn--sm', '目录');
      openWsBtn.type = 'button';
      openWsBtn.dataset.convOpenWs = key;
      openWsBtn.disabled = !conversation.workspacePath;
      openWsBtn.title = conversation.workspacePath ? '打开工作目录：' + conversation.workspacePath : '未记录工作目录';
      openWsBtn.addEventListener('click', async () => {
        try {
          await request(API.conversationsOpenWorkspace, { method: 'POST', body: { conversationKey: key } });
          showToast('已在文件管理器打开工作目录', 'ok');
        } catch (error) {
          showToast(sanitizeReasonFallback(error?.message || '') || '无法打开该工作目录，可能已被移动或删除。', 'error');
        }
      });

      const rebindBtn = el('button', 'btn btn--outline btn--sm conv-switch', '换模型');
      rebindBtn.type = 'button';
      rebindBtn.dataset.convSwitch = key;
      rebindBtn.disabled = !switchable || !models.length;
      rebindBtn.addEventListener('click', () => openRebindModal(conversation));

      actions.append(copyRefBtn, copyPathBtn, exportBtn, openWsBtn, rebindBtn);
      row.append(checkLabel, main, actions);
      return row;
    }

    const selectedAlias = state.conversations.targets[key] || models.find((m) => m.alias !== conversation.modelAlias)?.alias || '';
    const targetOpts = models.map((m) => ({ value: m.alias, disabled: m.alias === conversation.modelAlias, label: humanizeConversationModel(m.alias, models, state.data?.models) }));
    const { wrap: targetWrap, select: target } = labeledSelect('conv-target', '目标模型', '目标模型', { convTarget: key }, targetOpts, selectedAlias, !switchable || !selectedAlias);

    const initModel = models.find((m) => m.alias === selectedAlias) || null;
    const initChoices = effortChoices(initModel);
    const { wrap: effortWrap, select: effort } = labeledSelect('conv-effort', '思考档位', '思考档位',
      { convEffort: 'true', convEffortKey: key }, initChoices.options,
      state.conversations.efforts[key] === undefined ? initChoices.fallback : state.conversations.efforts[key],
      !switchable || !initModel || initModel.sourceKind === 'official');

    const button = el('button', 'btn btn--primary btn--sm conv-switch', '切换模型');
    button.type = 'button'; button.dataset.convSwitch = key;
    button.disabled = !switchable || !selectedAlias || selectedAlias === conversation.modelAlias;

    target.addEventListener('change', () => {
      state.conversations.targets[key] = target.value;
      delete state.conversations.efforts[key];
      const model = models.find((e) => e.alias === target.value) || null;
      const choices = effortChoices(model);
      syncSelectOptions(effort, choices.options, choices.fallback);
      const allowed = canSwitchConversations(currentList());
      effort.disabled = !model || model.sourceKind === 'official' || !allowed;
      button.disabled = !model || model.alias === conversation.modelAlias || !allowed;
    });
    effort.addEventListener('change', () => { state.conversations.efforts[key] = effort.value; });
    button.addEventListener('click', () => {
      const model = modelsOf(currentList()).find((m) => m.alias === (state.conversations.targets[key] || modelsOf(currentList())[0]?.alias || '')) || null;
      if (!model) { showToast('请先选择目标模型。', 'error'); return; }
      if (!canSwitchConversations(currentList())) { showToast(conversationListStatus(currentList()), 'warn'); return; }
      if (model.alias === conversation.modelAlias) return;
      if (currentList()?.kimiRunning === true && !state.conversations.noConfirm) showRowConfirm(row, conversation, model, effort.value);
      else void submitSwitch([key], model, effort.value);
    });

    const actions = el('div', 'conv-actions');
    actions.append(targetWrap, effortWrap, button);
    const confirm = el('div', 'inline-confirm conv-row-confirm');
    confirm.dataset.convConfirm = key; confirm.hidden = true;
    row.append(checkLabel, main, actions, confirm);
    return row;
  }

  function renderList() {
    if (!ui.list) return;
    const list = currentList(), rows = filteredConversations(), models = modelsOf(list);
    const total = Array.isArray(list?.conversations) ? list.conversations.length : 0;
    const recentKey = total ? list.conversations[0].conversationKey : '';
    setText(ui.count, list ? '显示 ' + rows.length + ' / 共 ' + total + ' 个会话' : '—');
    const empty = Boolean(list) && rows.length === 0;
    setHidden(ui.empty, !empty);
    if (empty && ui.emptyNote) setText(ui.emptyNote, total ? '没有匹配的会话，换一个关键词试试。' : '还没有可切换的会话，请先在 Kimi Work 中开始一段对话。');
    const matchKeys = state.conversations.bodyMatches instanceof Map
      ? Array.from(state.conversations.bodyMatches.entries()).map(([k, v]) => [k, v.snippet])
      : null;
    const sig = JSON.stringify([
      list?.application || null, list?.reason || null, list?.kimiRunning || false,
      canSwitchConversations(list), savedIntegrationMode(state.data), state.data?.integration?.mode || '',
      state.conversations.query, state.conversations.bodySearch === true, matchKeys,
      models.map((m) => [m.alias, m.displayName || m.name || '', m.sourceKind, m.defaultEffort || '', m.supportEfforts || []]),
      rows.map((r) => [r.conversationKey, r.title || '', r.modelAlias || '', r.updatedAtMs || 0, r.migrationTargetAlias || '', r.totalTokens || 0, r.requestCount || 0, r.estimatedCost, r.currency, r.workspacePath, r.conversationId, r.kernelSessionId || '', r.kernelRecordsPath || '']),
    ]);
    if (!sectionChanged('conversations-list', sig)) return;
    const scrollTop = ui.list.scrollTop || 0;
    ui.list.replaceChildren(...rows.map((c) => renderRow(c, { recent: c.conversationKey === recentKey, models })));
    ui.list.scrollTop = scrollTop;
  }

  function syncBatchState() {
    const list = currentList(), models = modelsOf(list), selected = selectedKeys();
    const switchable = canSwitchConversations(list), batchModel = batchModelOf(list);
    const showBatch = selected.size > 0 || Boolean(state.conversations.confirm);
    setHidden(ui.batch, !showBatch);
    if (ui.batchClear) ui.batchClear.disabled = state.conversations.pending === true;
    if (ui.batchGo) {
      ui.batchGo.disabled = !switchable || !switchKeys(selected, batchModel, list).length;
      setText(ui.batchGo, state.conversations.pending ? '正在切换…' : '切换所选会话');
    }
    const batchMatched = matchedCountForModel(batchModel, list) > 0;
    if (ui.batchMigrate) ui.batchMigrate.disabled = !switchable || !batchMatched;
    setText(ui.batchNote, !models.length ? '当前没有可切换的模型。'
      : selected.size ? '已选择 ' + selected.size + ' 个会话。'
        : batchMatched ? '「升级旧会话」会把使用该模型旧版本的历史会话升级到当前配置。'
          : '勾选上方会话后，可批量设置目标模型与思考档位。');
  }

  function renderBatch() {
    const list = currentList(), models = modelsOf(list), switchable = canSwitchConversations(list);
    const entries = models.map((m) => ({ value: m.alias, label: humanizeConversationModel(m.alias, models, state.data?.models) }));
    const stored = state.conversations.batchModel;
    const current = stored && entries.some((e) => e.value === stored) ? stored : (models[0]?.alias || '');
    syncSelectOptions(ui.batchModel, entries, current);
    if (ui.batchModel) ui.batchModel.disabled = !switchable || !models.length;
    const model = models.find((e) => e.alias === (ui.batchModel?.value || current)) || models[0] || null;
    const choices = effortChoices(model);
    const storedEffort = state.conversations.batchEffort;
    const effortCurrent = storedEffort === undefined || !choices.values.includes(storedEffort) ? choices.fallback : storedEffort;
    syncSelectOptions(ui.batchEffort, choices.options, effortCurrent);
    if (ui.batchEffort) ui.batchEffort.disabled = !switchable || !model || model.sourceKind === 'official';
    state.conversations.batchModel = ui.batchModel?.value || current;
    state.conversations.batchEffort = ui.batchEffort?.value ?? effortCurrent;
    syncBatchState();
  }

  const render = () => { renderGuide(); renderList(); renderBatch(); };

  async function load({ preserveResult = false, preserveSelection = false } = {}) {
    const c = state.conversations;
    if (c.loading || !state.key) return;
    const key = state.key, clearSeq = selectionClearSeq;
    const previous = preserveSelection ? { targets: { ...c.targets }, efforts: { ...c.efforts }, selected: Array.isArray(c.selected) ? c.selected.slice() : [] } : null;
    const current = () => state.key === key && state.conversations === c;
    c.loading = true; c.error = ''; c.stale = false;
    if (!preserveResult) setResult('');
    setStatus('正在读取 Kimi Work 会话…');
    renderList();
    try {
      const next = await request(API.workConversations);
      if (!current() || c.stale) return;
      if (!Array.isArray(next?.conversations) || !Array.isArray(next?.models)) throw new Error('无法读取 Kimi Work 会话记录。');
      const currentSelected = Array.isArray(c.selected) ? c.selected.slice() : [];
      Object.assign(c, { list: next, stale: false, targets: {}, efforts: {}, selected: [], confirm: null });
      const aliases = new Set(next.models.map((m) => m?.alias).filter(Boolean));
      const convKeys = new Set(next.conversations.map((r) => r?.conversationKey).filter(Boolean));
      for (const conv of next.conversations) {
        const ck = conv.conversationKey;
        const kept = previous?.targets[ck];
        const targetAlias = kept && kept !== conv.modelAlias && aliases.has(kept) ? kept : next.models.find((m) => m.alias !== conv.modelAlias)?.alias;
        if (targetAlias) c.targets[ck] = targetAlias;
        const effort = previous?.efforts[ck];
        if (effort !== undefined && effortChoices(next.models.find((m) => m?.alias === targetAlias) || null).values.includes(effort)) c.efforts[ck] = effort;
      }
      if (previous) c.selected = (clearSeq === selectionClearSeq ? previous.selected : currentSelected).filter((ck) => convKeys.has(ck));
      if (c.batchModel && !aliases.has(c.batchModel)) { c.batchModel = ''; c.batchEffort = undefined; }
      setStatus(conversationListStatus(next));
    } catch (error) {
      if (!current() || c.stale) return;
      c.list = null;
      c.error = sanitizeReasonFallback(error?.message || '') || '无法读取 Kimi Work 会话记录，请刷新后重试。';
      setStatus(c.error);
    } finally {
      c.loading = false;
      if (current()) {
        if (c.stale && state.view === 'conversations' && !userBusyInConversations()) {
          void load({ preserveResult, preserveSelection });
        } else {
          hideConfirm(); render();
        }
      }
    }
  }

  async function submitSwitch(keys, model, thinkingLevel, { migrate = false } = {}) {
    const c = state.conversations, list = currentList(), key = state.key;
    const current = () => state.key === key && state.conversations === c;
    if (c.pending) return;
    if (!canSwitchConversations(list)) { hideConfirm(); render(); showToast(conversationListStatus(list), 'warn'); return; }
    if (migrate) { if (!migrationMatches(list).count || (model && !matchedCountForModel(model, list))) return; }
    else { keys = switchKeys(keys, model, list); if (!keys.length) return; }
    const kimiRunning = list.kimiRunning === true;
    const payload = migrate ? { restartKimi: kimiRunning, migratePreviousAlias: true } : { conversationKeys: keys, restartKimi: kimiRunning };
    if (model) { payload.targetModelAlias = model.alias; if (model.sourceKind !== 'official') payload.thinkingLevel = thinkingLevel; }
    c.pending = true; hideConfirm(); setResult('');
    setStatus(kimiRunning ? '正在关闭 Kimi、保存会话模型并重新打开…' : '正在保存会话模型设置…');
    render();
    try {
      const reply = await request(API.rebindConversations, { method: 'POST', body: payload });
      if (!current()) return;
      const count = Array.isArray(reply?.conversationKeys) ? reply.conversationKeys.length : keys.length;
      const parts = [
        migrate ? (count ? '已升级 ' + count + ' 个旧版本会话。' : '没有找到需要升级的旧版本会话。')
          : (count ? '已将 ' + count + ' 个会话切换到「' + displayNameOf(model) + '」。' : '所选会话已在使用目标模型。'),
        reply?.kimiRestarted ? 'Kimi 已自动重启，打开后即可继续原对话。'
          : kimiRunning ? 'Kimi 未能自动重开，请手动打开 Kimi 后继续。' : '打开 Kimi 后可继续原对话。',
      ];
      if (reply?.directAnthropicHistoryWarning) parts.push('提示：直连 Anthropic 时，若原对话包含官方深度思考记录可能无法继续，遇到报错可新建对话。');
      if (Array.isArray(reply?.warnings)) for (const w of reply.warnings) if (typeof w === 'string' && w) parts.push(sanitizeReasonFallback(w));
      if (reply?.hasMore) parts.push('还有旧版本会话等待升级，可再次点击「一键升级旧会话」。');
      if (reply?.restartReason) {
        const mapped = conversationReasonText(reply.restartReason) || reasonText(reply.restartReason);
        const note = mapped && mapped !== reply.restartReason
          ? sanitizeReasonFallback(mapped)
          : (/^[a-z0-9_.-]+$/i.test(String(reply.restartReason).trim())
            ? '未能自动重启 Kimi，请手动打开 Kimi 后继续。'
            : sanitizeReasonFallback(reply.restartReason));
        if (note) parts.push('重启提示：' + note);
      }
      setResult(parts.join(''));
      showToast(parts[0], 'ok');
    } catch (error) {
      if (!current()) return;
      const detail = conversationReasonText(error?.code) || sanitizeReasonFallback(error?.message || '') || '切换未能完成，请刷新会话后重试。';
      setResult('切换未完成：' + detail);
      showToast('切换未完成：' + detail, 'error');
    } finally {
      c.pending = false;
      if (!current()) return;
      try { await loadState({ silent: true }); } catch {}
      if (!current()) return;
      await load({ preserveResult: true, preserveSelection: true });
      if (current()) setStatus(conversationListStatus(currentList()));
    }
  }

  function confirmOrSwitch(confirmText, confirmState, execFn) {
    const list = currentList();
    if (!canSwitchConversations(list)) { showToast(conversationListStatus(list), 'warn'); return; }
    if (list.kimiRunning === true && !state.conversations.noConfirm) showPageConfirm(confirmText, confirmState);
    else execFn();
  }

  const clearQuery = (focus = false) => {
    cancelBodySearch();
    state.conversations.query = '';
    if (ui.query) ui.query.value = '';
    setHidden(ui.queryClear, true);
    renderList();
    if (focus) ui.query?.focus?.({ preventScroll: true });
  };

  ui.refresh?.addEventListener('click', () => { void load(); });
  ui.query?.addEventListener('input', () => {
    state.conversations.query = ui.query.value;
    cancelBodySearch();
    setHidden(ui.queryClear, !state.conversations.query);
    renderList();
  });
  ui.query?.addEventListener('keydown', (e) => {
    if (isComposingEnter(e)) return;
    if (e.key === 'Escape' && state.conversations.query) { e.stopPropagation(); clearQuery(); return; }
    if (e.key === 'Enter' && state.conversations.bodySearch && state.conversations.query.trim()) {
      e.preventDefault();
      void runBodySearch();
    }
  });
  ui.queryClear?.addEventListener('click', () => clearQuery(true));
  ui.bodyToggle?.addEventListener('click', () => {
    state.conversations.bodySearch = !state.conversations.bodySearch;
    ui.bodyToggle.setAttribute('aria-pressed', String(state.conversations.bodySearch));
    setHidden(ui.bodyGo, !state.conversations.bodySearch);
    if (!state.conversations.bodySearch) {
      cancelBodySearch();
      setStatus(conversationListStatus(currentList()));
      renderList();
    } else if (state.conversations.query.trim()) {
      void runBodySearch();
    } else {
      ui.query?.focus?.({ preventScroll: true });
    }
  });
  ui.bodyGo?.addEventListener('click', () => { void runBodySearch(); });

  ui.exportClose?.addEventListener('click', closeExportModal);
  ui.exportModal?.addEventListener('click', (e) => { if (e.target === ui.exportModal) closeExportModal(); });
  ui.exportFormat?.addEventListener('click', (e) => {
    const btn = e.target?.closest?.('[data-export-fmt]');
    if (!btn) return;
    exportFormatValue = btn.dataset.exportFmt === 'html' ? 'html' : 'markdown';
    ui.exportFormat.querySelectorAll('[data-export-fmt]').forEach((node) => {
      node.setAttribute('aria-pressed', String(node.dataset.exportFmt === exportFormatValue));
    });
  });
  ui.exportCopy?.addEventListener('click', () => { void runExport(false); });
  ui.exportSave?.addEventListener('click', () => { void runExport(true); });

  ui.rebindClose?.addEventListener('click', closeRebindModal);
  ui.rebindCancel?.addEventListener('click', closeRebindModal);
  ui.rebindModal?.addEventListener('click', (e) => { if (e.target === ui.rebindModal) closeRebindModal(); });
  ui.rebindModel?.addEventListener('change', () => {
    const key = state.conversations.rebindKey;
    if (!key) return;
    const conv = (currentList()?.conversations || []).find((r) => r.conversationKey === key);
    const models = modelsOf(currentList());
    state.conversations.targets[key] = ui.rebindModel.value;
    delete state.conversations.efforts[key];
    syncRebindModalEfforts(models, ui.rebindModel.value, key);
    if (ui.rebindSubmit) {
      ui.rebindSubmit.disabled = !ui.rebindModel.value || (conv && ui.rebindModel.value === conv.modelAlias) || !canSwitchConversations(currentList());
    }
  });
  ui.rebindEffort?.addEventListener('change', () => {
    if (state.conversations.rebindKey) state.conversations.efforts[state.conversations.rebindKey] = ui.rebindEffort.value;
  });
  ui.rebindSubmit?.addEventListener('click', () => {
    const key = state.conversations.rebindKey;
    const list = currentList();
    const conv = (list?.conversations || []).find((r) => r.conversationKey === key);
    const model = modelsOf(list).find((m) => m.alias === ui.rebindModel?.value) || null;
    if (!conv || !model) { showToast('请先选择目标模型。', 'error'); return; }
    if (!canSwitchConversations(list)) { showToast(conversationListStatus(list), 'warn'); return; }
    if (model.alias === conv.modelAlias) return;
    if (list.kimiRunning && ui.rebindNoConfirm) state.conversations.noConfirm = ui.rebindNoConfirm.checked;
    const effort = ui.rebindEffort?.value ?? '';
    closeRebindModal();
    void submitSwitch([key], model, effort);
  });
  ui.batchModel?.addEventListener('change', () => { state.conversations.batchModel = ui.batchModel.value; state.conversations.batchEffort = undefined; renderBatch(); });
  ui.batchEffort?.addEventListener('change', () => { state.conversations.batchEffort = ui.batchEffort.value; });
  ui.batchClear?.addEventListener('click', () => {
    selectionClearSeq += 1;
    state.conversations.selected = [];
    if (ui.list?.querySelectorAll) {
      for (const box of ui.list.querySelectorAll('[data-conv-select]')) if (box) box.checked = false;
      for (const row of ui.list.querySelectorAll('.conv-row.is-selected')) row.classList.remove('is-selected');
    }
    const c = state.conversations.confirm;
    if (c && !c.migration && !c.migrate) hideConfirm(); else syncBatchState();
  });
  ui.batchGo?.addEventListener('click', () => {
    const model = modelsOf(currentList()).find((e) => e.alias === ui.batchModel?.value) || null;
    if (!model) { showToast('请先选择目标模型后再操作。', 'warn'); return; }
    const keys = switchKeys(state.conversations.selected, model);
    if (!keys.length) return;
    const effort = ui.batchEffort?.value ?? '';
    confirmOrSwitch('将把 ' + keys.length + ' 个会话换到「' + displayNameOf(model) + '」，并自动关闭重开 Kimi Work（约 2–3 秒）保存修改。请先确认没有正在生成的回复。',
      { keys, model, thinkingLevel: effort, migrate: false }, () => { void submitSwitch(keys, model, effort); });
  });
  ui.batchMigrate?.addEventListener('click', () => {
    const model = batchModelOf();
    if (!model || !matchedCountForModel(model)) { showToast('这个模型没有需要升级的旧会话。', 'warn'); return; }
    const effort = ui.batchEffort?.value ?? defaultEffortFor(model);
    confirmOrSwitch('将把「' + displayNameOf(model) + '」名下的旧版本会话升级到当前模型，并自动关闭重开 Kimi Work（约 2–3 秒）保存修改。请先确认没有正在生成的回复。',
      { keys: [], model, thinkingLevel: effort, migrate: true }, () => { void submitSwitch([], model, effort, { migrate: true }); });
  });
  ui.migrateAll?.addEventListener('click', () => {
    const migration = migrationMatches();
    if (!migration.count) { showToast('当前没有需要升级的旧版本会话。', 'warn'); return; }
    confirmOrSwitch('将把 ' + migration.count + ' 条旧版本会话升级到当前模型，并自动关闭重开 Kimi Work（约 2–3 秒）。请先确认没有正在生成的回复。',
      { migration: true }, () => { void submitSwitch([], null, '', { migrate: true }); });
  });
  ui.confirmSubmit?.addEventListener('click', () => {
    const pending = state.conversations.confirm;
    if (!pending) return;
    hideConfirm();
    if (pending.migration) void submitSwitch([], null, '', { migrate: true });
    else void submitSwitch(pending.keys, pending.model, pending.thinkingLevel, { migrate: pending.migrate });
  });
  ui.confirmCancel?.addEventListener('click', () => hideConfirm());

  function userBusyInConversations() {
    if (state.conversations.confirm || state.conversations.rowConfirm || anyModalOpen()) return true;
    if (ui.list?.querySelectorAll) for (const host of ui.list.querySelectorAll('[data-conv-confirm]')) if (host && host.hidden !== true) return true;
    const active = typeof document !== 'undefined' ? document.activeElement : null;
    return Boolean(active && (ui.list?.contains?.(active) || [ui.query, ui.queryClear, ui.batchModel, ui.batchEffort, ui.batchClear].includes(active)));
  }

  function onState(next) {
    const sig = JSON.stringify([next?.revision, next?.accounts?.currentId, next?.accounts?.state, next?.profile?.mode,
      next?.kimiProcess?.running, next?.kimiProcess?.state, next?.integrationMode, next?.integration?.mode, next?.integration?.state, next?.integration?.imported]);
    if (sig === lastSignature) return;
    const changed = lastSignature !== '';
    if (changed && (JSON.parse(lastSignature)[1] ?? '') !== (next?.accounts?.currentId ?? '')) {
      cancelBodySearch();
      closeModals();
      state.conversations.selected = [];
      state.conversations.list = null;
      hideConfirm();
      renderList();
    }
    lastSignature = sig;
    const list = currentList(), prevApp = list ? list.application : '';
    if (list) {
      list.kimiRunning = next?.kimiProcess?.running === true;
      if (next?.kimiProcess?.state === 'unknown') { list.application = 'unknown'; list.kimiRunning = false; }
      else if (list.application === 'unknown') list.application = next?.kimiProcess?.running === true ? 'running' : 'not_running';
    }
    renderGuide();
    if (!changed) {
      if (list && state.view === 'conversations' && !state.conversations.loading && !state.conversations.pending && !userBusyInConversations()) {
        setStatus(conversationListStatus(list)); render();
      }
      return;
    }
    if (state.view !== 'conversations' || state.conversations.loading || state.conversations.pending) { state.conversations.stale = true; return; }
    if (userBusyInConversations()) {
      state.conversations.stale = true;
      if (list && prevApp !== list.application && (prevApp === 'unknown' || list.application === 'unknown')) {
        setStatus(conversationListStatus(list)); syncBatchState();
        if (list.application === 'unknown') hideConfirm();
      }
      return;
    }
    setStatus('账号、模型配置或 Kimi 状态已变化，正在刷新会话…');
    void load({ preserveResult: true, preserveSelection: true });
  }

  return {
    show() {
      renderGuide();
      if (state.conversations.loading) return;
      if (!currentList() || state.conversations.stale) { if (!userBusyInConversations()) void load({ preserveSelection: true }); return; }
      syncBatchState();
    },
    refresh: () => load({ preserveSelection: true }),
    onState,
    anyModalOpen,
    closeModals,
    reset() { lastSignature = ''; cancelBodySearch(); closeModals(); },
  };
}

export {
  aliasSourceKind, canSwitchConversations, conversationListStatus, defaultEffortFor,
  humanizeConversationModel, migrationMatchesOf, mountConversationsPage, relativeTime, workspaceTail,
};
