import { CONNECTION_ID_PATTERN, DIAG_REASON, LOOPBACK, UPSTREAM_REASON } from './app-core.js';
import { fmtMs, setHidden, setText } from './ui-primitives.js';

/* 共享服务商预设、地址校验、本机免密判定、协议推断、模型能力补全与统一探测管道。
   无 DOM 顶层依赖，兼容 Node 静态 ES 模块链接。 */

const SOURCE_STAMP_PATTERN = /^\d{4}-\d{2}-\d{2}(?:T[\d:.]+Z?)?$/;
const CONNECTION_ID_HINT = '服务商编号只能使用英文字母、数字、点、下划线或连字符，且须以字母或数字开头。';
const LOCAL_HOST_SET = new Set(['127.0.0.1', 'localhost', '::1', '[::1]']);
const PRESET_GROUP_ORDER = ['国内常用', '海外主流', '聚合与本地'];

const PRESET_SEARCH_ALIASES = [
  ['阶跃', ['stepfun']], ['混元', ['tencent', 'hunyuan', 'tokenhub']], ['腾讯', ['tencent', 'hunyuan', 'tokenhub']],
  ['千问', ['dashscope', 'qwen', 'bailian', 'aliyun']], ['通义', ['dashscope', 'qwen', 'bailian', 'aliyun']],
  ['阿里', ['dashscope', 'qwen', 'bailian', 'aliyun']], ['智谱', ['zhipu', 'glm', 'bigmodel']],
  ['豆包', ['volcengine', 'doubao', 'ark']], ['火山', ['volcengine', 'doubao', 'ark']],
  ['百度', ['baidu', 'qianfan', 'ernie']], ['文心', ['baidu', 'qianfan', 'ernie']],
  ['小米', ['xiaomi', 'mimo']], ['魔搭', ['modelscope']], ['硅基', ['siliconflow']],
  ['月之暗面', ['moonshot', 'kimi']], ['command', ['commandcode']], ['本机', ['ollama', 'lmstudio', 'local']], ['本地', ['ollama', 'lmstudio', 'local']],
];

/* 12 枚常用服务商快捷芯片，所有预设 ID 100% 命中 internal/core/providers.json。 */
const ONBOARD_QUICK_CHIPS = [
  { label: 'OpenCode Go', ids: ['opencode-go'] },
  { label: 'OpenCode Zen', ids: ['opencode-zen'] },
  { label: 'OpenDesign Cloud', ids: ['opendesign'] },
  { label: 'DeepSeek', ids: ['deepseek'] },
  { label: 'Kimi Code', ids: ['kimi-code-cn', 'kimi-code-global', 'moonshot-cn', 'moonshot-global'] },
  { label: '智谱 GLM', ids: ['zhipu-coding-cn-chat', 'zhipu-coding-cn-responses', 'zhipu-api-cn'] },
  { label: '千问', ids: ['qwen-coding', 'qwen-api'] },
  { label: 'MiniMax', ids: ['minimax-cn', 'minimax-coding-cn', 'minimax-global', 'minimax-coding-global'] },
  { label: 'OpenAI', ids: ['openai'] },
  { label: 'Anthropic', ids: ['anthropic'] },
  { label: 'OpenRouter', ids: ['openrouter'] },
  { label: 'Ollama 本机', ids: ['ollama'] },
];

const CLEAN_DISCOVERY_REASON = {
  discovery_unavailable: '暂时无法连接这家服务商，请检查接口地址与网络连接。',
  discovery_timeout: '获取服务商模型列表超时，请稍后再试。',
  upstream_timeout: '获取服务商模型列表超时，请稍后再试。',
  discovery_http_error: '服务商返回了错误状态，未能获取模型列表。',
  discovery_too_large: '服务商返回的模型列表过大，已停止读取。',
  discovery_invalid_catalog: '服务商返回的模型列表格式无法识别。',
  connection_unavailable: '这条服务商配置已不在当前列表中，请刷新页面后重试。',
  discovery_busy: '上一次获取仍在进行中，请稍候。',
  model_search_failed: '搜索模型未完成，请稍后重试；已加载的推荐模型仍可点选。',
  panel_operation_failed: '操作未完成，请稍后重试。',
};

const CLEAN_UPSTREAM_REASON = {
  ...CLEAN_DISCOVERY_REASON,
  connection_unavailable: '这条服务商不在当前配置中，请刷新后重试。',
  probe_missing_key: '请先填写 API Key，再测试连接。',
  probe_unauthorized: 'API Key 无效或没有访问权限，请核对后重试。',
  missing_key: '请先填写 API Key，再测试连接。',
  credentials_unavailable: '已保存的 API Key 暂不可读取，请先完成系统授权或重新填写 API Key。',
  unauthorized: 'API Key 无效或没有访问权限，请核对后重试。',
  upstream_unauthorized: 'API Key 无效或没有访问权限，请核对后重试。',
  forbidden: 'API Key 权限不足或被服务商拒绝，请核对后重试。',
  upstream_forbidden: 'API Key 权限不足或被服务商拒绝，请核对后重试。',
  invalid_api_key: 'API Key 格式或内容不正确，请核对后重试。',
  auth_failed: '身份验证未通过，请检查 API Key 是否正确。',
};

const FALLBACK_REPLACEMENTS = [
  [/\u4e0a\u6e38\u76ee\u5f55/g, '服务商模型列表'],
  [/\u672c\u673a\u56de\u73af|\u56de\u73af/g, '本机地址'],
  [/\u6d4b\u6d3b/g, '测试连接'],
  [/\u51ed\u636e/g, '密钥'],
  [/\u8fde\u63a5\u6807\u8bc6/g, '服务商编号'],
  [/\u672a\u58f0\u660e/g, '暂未填写'],
  [/\u663e\u5f0f/g, '手动'],
  [/\u6539\u7ed1/g, '更换模型'],
  [/\u4f1a\u8bdd\u7ed1\u5b9a/g, '会话模型设置'],
  [/\u65e7\u522b\u540d|\u76ee\u5f55\u522b\u540d/g, '旧版模型记录'],
  [/\u63a5\u7ba1/g, '启用'],
  [/\u8bfb\u56de/g, '读取'],
];

function sanitizeReasonFallback(text) {
  let out = String(text || '');
  for (const [pattern, replacement] of FALLBACK_REPLACEMENTS) out = out.replace(pattern, replacement);
  return out;
}

function discoveryReasonText(code) {
  if (typeof code !== 'string' || !code) return '';
  if (CLEAN_DISCOVERY_REASON[code]) return CLEAN_DISCOVERY_REASON[code];
  if (DIAG_REASON && DIAG_REASON[code]) return sanitizeReasonFallback(DIAG_REASON[code]);
  return '获取模型列表未完成，请稍后重试。';
}

function upstreamReasonText(code) {
  if (typeof code !== 'string' || !code) return '';
  if (CLEAN_UPSTREAM_REASON[code]) return CLEAN_UPSTREAM_REASON[code];
  if (UPSTREAM_REASON && UPSTREAM_REASON[code]) return sanitizeReasonFallback(UPSTREAM_REASON[code]);
  if (DIAG_REASON && DIAG_REASON[code]) return sanitizeReasonFallback(DIAG_REASON[code]);
  return code;
}

/* ---------- 地址、本机免密与鉴权判断 ---------- */

function isLoopbackHost(hostname) {
  const host = String(hostname || '').trim().toLowerCase();
  return Boolean(host) && (LOCAL_HOST_SET.has(host) || Boolean(LOOPBACK && LOOPBACK.has(host)));
}

function isLoopbackBaseURL(value) {
  const text = String(value || '').trim();
  if (!text) return false;
  try { return isLoopbackHost(new URL(text).hostname); } catch { return false; }
}

function normalizeBaseURL(value) {
  const text = String(value || '').trim();
  let url;
  try { url = new URL(text); } catch { return { error: '请填写完整的接口网址（如 https://api.example.com/v1）。' }; }
  if (!['http:', 'https:'].includes(url.protocol)) {
    return { error: '服务商地址需以 https:// 开头（本机服务如 Ollama 可用 http://127.0.0.1）。' };
  }
  if (/^[a-z][a-z0-9+.-]*:\/\/[^/]*@/i.test(url.href)) return { error: '服务商地址请不要包含账号或密码。' };
  if (url.search || url.hash) return { error: '请只填写纯净的接口网址，不要附带 ? 参数或 # 锚点。' };
  if (url.protocol === 'http:' && !isLoopbackHost(url.hostname)) return { error: '非本机地址必须使用 https:// 加密连接。' };
  return { value: url.href.replace(/\/$/, '') };
}

const providerPresetsOf = (providers) => (providers && Array.isArray(providers.presets) ? providers.presets : []);
const findProviderPreset = (providers, id) => (id ? providerPresetsOf(providers).find((p) => p && p.id === id) || null : null);

function presetSupportsOptionalApiKey(presetOrId, providers = null) {
  const preset = typeof presetOrId === 'string' ? findProviderPreset(providers, presetOrId) : presetOrId;
  return Boolean(preset && typeof preset === 'object' && (preset.optionalApiKey === true || preset.region === 'local' || preset.kind === 'local'));
}

const allowsOptionalApiKey = (presetOrId, baseURL, providers = null) =>
  presetSupportsOptionalApiKey(presetOrId, providers) && isLoopbackBaseURL(baseURL);

function isProbeAuthError(resOrError) {
  if (!resOrError || typeof resOrError !== 'object') return false;
  const reason = String(resOrError.reason || resOrError.code || '').trim().toLowerCase();
  if (/missing[_-]?key|unauth|forbid|invalid[_-]?key|credentials[_-]?unavailable|credential[_-]?keychain|provider_login_(required|expired)|auth/i.test(reason)) return true;
  const status = Number(resOrError.status || resOrError.statusCode || resOrError.httpStatus || resOrError.catalog?.status || 0);
  if (status === 401 || status === 403) return true;
  const msg = String(resOrError.message || '').toLowerCase();
  return /\b(401|403)\b/.test(msg) && /key|auth|token|unauthorized|forbidden|鉴权|密钥/.test(msg);
}

/* ---------- 协议、编号与预设分组 ---------- */

const protocolList = (value) => (Array.isArray(value) ? value.filter((e) => e === 'chat' || e === 'responses') : []);
const protocolLabel = (value) => (value === 'chat' ? 'Chat' : value === 'responses' ? 'Responses' : value);

function isAnthropicPreset(preset) {
  if (!preset || typeof preset !== 'object') return false;
  if (preset.upstreamProtocol === 'anthropic' || preset.protocol === 'anthropic') return true;
  const id = String(preset.id || '').toLowerCase();
  return id === 'anthropic' || id.startsWith('anthropic-');
}

function connectionProtocol(row) {
  const list = Array.isArray(row && row.protocols) ? row.protocols : [];
  return list.length === 1 && (list[0] === 'chat' || list[0] === 'responses') ? list[0] : null;
}

function connectionProtocolText(row) {
  const list = Array.isArray(row && row.protocols) ? row.protocols : [];
  if (list.length === 1 && (list[0] === 'chat' || list[0] === 'responses')) return protocolLabel(list[0]);
  if (list.length > 1) return list.map(protocolLabel).join('/') + '（待选一种）';
  return list.length === 1 ? '接口类型暂不支持' : '未选择';
}

function resolvePresetProtocol(preset, currentProtocol = null) {
  const valid = currentProtocol === 'chat' || currentProtocol === 'responses' ? currentProtocol : null;
  if (!preset) return { protocol: valid, protocols: valid ? [valid] : [], upstreamProtocol: '', protocolMode: valid || 'auto' };
  const presetProtos = protocolList(preset.protocols);
  if (isAnthropicPreset(preset)) {
    const chosen = presetProtos[0] || 'chat';
    return { protocol: chosen, protocols: [chosen], upstreamProtocol: 'anthropic', protocolMode: 'anthropic' };
  }
  if (presetProtos.length === 1) {
    return { protocol: presetProtos[0], protocols: [presetProtos[0]], upstreamProtocol: '', protocolMode: presetProtos[0] };
  }
  const kept = valid && presetProtos.includes(valid) ? valid : null;
  return { protocol: kept, protocols: kept ? [kept] : [], upstreamProtocol: '', protocolMode: kept || 'auto' };
}

function presetsSuggestedId(preset) {
  const base = String(preset?.id || 'conn').toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^[^a-z0-9]+|[^a-z0-9]+$/g, '');
  let id = base || 'conn';
  if (!/^[A-Za-z0-9]/.test(id)) id = 'c-' + id;
  return id.slice(0, 64);
}

function uniqueConnectionId(preset, existingRows, fallbackName = '') {
  const taken = new Set((existingRows || []).filter((r) => r && !r.legacy && r.id).map((r) => r.id));
  const seed = preset ? presetsSuggestedId(preset) : presetsSuggestedId({ id: String(fallbackName || 'custom').trim() || 'custom' });
  if (!taken.has(seed)) return seed;
  for (let i = 2; i < 100; i++) {
    const candidate = (seed.slice(0, 60) + '-' + i).slice(0, 64);
    if (!taken.has(candidate)) return candidate;
  }
  return seed;
}

const staleSuggested = (value, candidates) =>
  String(value || '').trim() === '' || candidates.some((c) => c !== '' && value === c);

function providerPresetGroup(preset) {
  if (!preset || typeof preset !== 'object') return '聚合与本地';
  const raw = String(preset.group || preset.category || '').trim().toLowerCase();
  if (['cn', 'domestic', '国内常用'].includes(raw)) return '国内常用';
  if (['global', 'international', '海外主流'].includes(raw)) return '海外主流';
  if (['aggregator', 'local', '聚合与本地'].includes(raw) || preset.region === 'local' || preset.kind === 'local') return '聚合与本地';
  const id = String(preset.id || '');
  if (/openrouter|opencode-|opendesign|commandcode|ollama|lmstudio|vllm|local|oneapi|newapi|gateway|proxy|litellm|magpie/i.test(id)) return '聚合与本地';
  if (preset.region === 'cn') return '国内常用';
  if (preset.region === 'global') return '海外主流';
  if (/minimax-global|groq|mistral|together|fireworks|deepinfra|openai|anthropic|claude|gemini|google|xai|grok|cohere|perplexity/i.test(id)) return '海外主流';
  if (/deepseek|dashscope|qwen|zhipu|glm|minimax-cn|minimax|moonshot|kimi|volcengine|doubao|ark|baichuan|stepfun|hunyuan|tencent|baidu|xiaomi-mimo|modelscope|yi/i.test(id)) return '国内常用';
  return '聚合与本地';
}

function providerPresetLabel(preset) {
  const region = preset.region === 'cn' ? '国内' : preset.region === 'global' ? '海外' : (preset.region === 'local' || preset.kind === 'local' ? '本机' : '');
  const plan = preset.kind === 'coding' ? 'Coding Plan' : '';
  return [preset.name || preset.familyName || preset.id, region, plan].filter((v, i, arr) => v && arr.indexOf(v) === i).join(' · ');
}

function presetMatchesFilter(preset, query) {
  const q = String(query || '').trim().toLowerCase();
  if (!q) return true;
  const hay = [preset.id, preset.name, preset.familyName, Array.isArray(preset.notes) ? preset.notes.join(' ') : preset.notes, preset.baseURL, preset.region, preset.kind].filter(Boolean).join(' ').toLowerCase();
  if (hay.includes(q)) return true;
  return PRESET_SEARCH_ALIASES.some(([alias, targets]) => (q.includes(alias) || alias.includes(q)) && targets.some((t) => hay.includes(t)));
}

function providerPresetGroups(presets, filter = '') {
  const buckets = new Map(PRESET_GROUP_ORDER.map((label) => [label, []]));
  const q = String(filter || '').trim();
  for (const preset of Array.isArray(presets) ? presets : []) {
    if (!preset || !preset.id || (q && !presetMatchesFilter(preset, q))) continue;
    const group = providerPresetGroup(preset);
    if (!buckets.has(group)) buckets.set(group, []);
    buckets.get(group).push({ value: preset.id, label: providerPresetLabel(preset) });
  }
  const groups = Array.from(buckets.entries()).filter(([, opts]) => opts.length).map(([label, options]) => ({ label, options }));
  groups.push({ label: '自定义服务商', options: [{ value: '', label: '自定义服务商（手动填写接口地址）' }] });
  return groups;
}

function syncGroupedPresetOptions(select, presets, current, { filter = '' } = {}) {
  if (!select) return;
  const groups = providerPresetGroups(presets, filter);
  const val = current === 'custom' ? '' : (current || '');
  const sig = JSON.stringify(groups) + '#' + val;
  if (select.dataset && select.dataset.signature === sig) { select.value = val; return; }
  if (select.dataset) select.dataset.signature = sig;
  if (typeof document === 'undefined' || typeof document.createElement !== 'function') return;
  select.replaceChildren(...groups.map((group) => {
    const optgroup = document.createElement('optgroup');
    optgroup.label = group.label;
    for (const opt of group.options) {
      const node = document.createElement('option');
      node.value = opt.value;
      node.textContent = opt.label;
      optgroup.append(node);
    }
    return optgroup;
  }));
  select.value = val;
}

/* ---------- 模型元数据规范化、能力补全与构建 ---------- */

function positiveInteger(value) {
  const n = typeof value === 'number' ? value : Number(String(value ?? '').trim());
  return Number.isSafeInteger(n) && n > 0 ? n : undefined;
}

function normalizeModalities(input) {
  const out = [];
  for (const entry of Array.isArray(input) ? input : []) {
    const token = String(entry || '').trim().toLowerCase();
    if (!token) continue;
    const mapped = (token === 'image' || token === 'vision' || token.startsWith('image/')) ? 'image'
      : (token === 'video' || token.startsWith('video/')) ? 'video'
        : (token === 'text' || token.startsWith('text/')) ? 'text' : token;
    if (!out.includes(mapped)) out.push(mapped);
  }
  return out;
}

function extractModalities(row) {
  if (!row || typeof row !== 'object') return null;
  const raw = Array.isArray(row.inputModalities) ? row.inputModalities
    : (Array.isArray(row.modalities?.input) ? row.modalities.input : (Array.isArray(row.modalities) ? row.modalities : null));
  if (!raw) return null;
  const clean = normalizeModalities(raw);
  return clean.length ? clean : null;
}

const hasImageModality = (mods) => Array.isArray(mods) && normalizeModalities(mods).includes('image');
const hasVideoModality = (mods) => Array.isArray(mods) && normalizeModalities(mods).includes('video');
const extractContextWindow = (row) => (Number(row?.contextWindow) > 0 ? Number(row.contextWindow) : (Number(row?.limit?.context) > 0 ? Number(row.limit.context) : undefined));
const extractMaxOutputTokens = (row) => (Number(row?.maxOutputTokens) > 0 ? Number(row.maxOutputTokens) : (Number(row?.limit?.output) > 0 ? Number(row.limit.output) : undefined));

function sourceURLOf(value) {
  if (typeof value !== 'string' || !value) return '';
  try {
    const url = new URL(value);
    return url.protocol === 'https:' && !url.username && !url.password && !url.search && !url.hash ? url.href : '';
  } catch { return ''; }
}

const sourceStampOf = (value) => (typeof value === 'string' && SOURCE_STAMP_PATTERN.test(value) ? value : '');

function presetMetadataSource(row) {
  const source = row?.source && typeof row.source === 'object' ? row.source : {};
  const url = sourceURLOf(source.url);
  const checkedAt = sourceStampOf(source.checkedAt);
  return { kind: 'preset', ...(url ? { url } : {}), ...(checkedAt ? { checkedAt } : {}) };
}

function presetModelsOf(providers, presetId) {
  if (!presetId) return [];
  const preset = findProviderPreset(providers, presetId);
  const detail = providers?.details ? providers.details[presetId] : null;
  const rows = preset && Array.isArray(preset.models) && preset.models.length ? preset.models : (Array.isArray(detail?.models) ? detail.models : []);
  return rows.map((row) => {
    if (!row || typeof row !== 'object') return null;
    const upstreamModelId = (typeof row.upstreamModelId === 'string' && row.upstreamModelId) || (typeof row.id === 'string' && row.id) || '';
    if (!upstreamModelId) return null;
    const ctx = extractContextWindow(row);
    const out = extractMaxOutputTokens(row);
    const mods = extractModalities(row);
    return {
      ...row,
      id: (typeof row.id === 'string' && row.id) || upstreamModelId,
      upstreamModelId,
      ...(ctx ? { contextWindow: ctx } : {}),
      ...(out ? { maxOutputTokens: out } : {}),
      ...(mods ? { inputModalities: mods } : {}),
      ...(row.featured === true ? { featured: true } : {}),
      source: row.source || preset?.source || detail?.source,
      name: (typeof row.name === 'string' && row.name) || (typeof row.label === 'string' ? row.label : ''),
    };
  }).filter(Boolean);
}

function matchCatalogHint(providers, upstreamModelId) {
  const raw = String(upstreamModelId || '').trim().toLowerCase();
  if (!raw) return null;
  let best = null;
  let bestLen = -1;
  for (const hint of Array.isArray(providers?.modelCatalogHints) ? providers.modelCatalogHints : []) {
    for (const rawPattern of Array.isArray(hint?.patterns) ? hint.patterns : []) {
      const p = String(rawPattern || '').trim().toLowerCase();
      if (!p) continue;
      if (p.endsWith('*')) {
        const prefix = p.slice(0, -1);
        if (prefix && raw.startsWith(prefix) && prefix.length > bestLen) { best = hint; bestLen = prefix.length; }
      } else if (raw === p) return hint;
    }
  }
  return best;
}

function inferModelDefaults(providers, upstreamModelId, presetId = '') {
  const id = String(upstreamModelId || '').trim();
  const lower = id.toLowerCase();
  const match = (presetId ? presetModelsOf(providers, presetId) : []).find((item) =>
    item && (item.upstreamModelId === id || item.id === id || String(item.upstreamModelId || item.id || '').toLowerCase() === lower)) || null;
  const src = match || matchCatalogHint(providers, id);
  return {
    source: match ? 'preset' : src ? 'hint' : 'default',
    name: typeof src?.name === 'string' ? src.name : '',
    contextWindow: Number(src?.contextWindow) > 0 ? Number(src.contextWindow) : 131072,
    maxOutputTokens: Number(src?.maxOutputTokens) > 0 ? Number(src.maxOutputTokens) : undefined,
    tools: typeof src?.tools === 'boolean' ? src.tools : true,
    reasoning: typeof src?.reasoning === 'boolean' ? src.reasoning : false,
    inputModalities: Array.isArray(src?.inputModalities) && src.inputModalities.length ? src.inputModalities.slice() : ['text'],
    reasoningEfforts: Array.isArray(src?.reasoningEfforts) ? src.reasoningEfforts.slice() : [],
    metadataSource: match ? presetMetadataSource(match) : { kind: 'manual' },
  };
}

function mergePresetMetadata(candidate, preset) {
  if (!candidate || !preset) return candidate;
  const merged = { ...candidate };
  let used = false;
  const fill = (key, val) => { if (val !== undefined) { merged[key] = val; used = true; } };
  if ((!merged.name || !String(merged.name).trim()) && preset.name) merged.name = preset.name;
  if (!(Number(merged.contextWindow) > 0) && Number(preset.contextWindow) > 0) fill('contextWindow', Number(preset.contextWindow));
  const ctx = Number(merged.contextWindow) > 0 ? Number(merged.contextWindow) : 0;
  if (!(Number(merged.maxOutputTokens) > 0) && Number(preset.maxOutputTokens) > 0 && (!ctx || Number(preset.maxOutputTokens) <= ctx)) {
    fill('maxOutputTokens', Number(preset.maxOutputTokens));
  }
  if (typeof merged.tools !== 'boolean' && typeof preset.tools === 'boolean') fill('tools', preset.tools);
  if (typeof merged.reasoning !== 'boolean' && typeof preset.reasoning === 'boolean') fill('reasoning', preset.reasoning);
  if (!Array.isArray(merged.inputModalities) && Array.isArray(preset.inputModalities) && preset.inputModalities.length) fill('inputModalities', preset.inputModalities.slice());
  if (merged.reasoning !== false && !Array.isArray(merged.reasoningEfforts) && Array.isArray(preset.reasoningEfforts) && preset.reasoningEfforts.length) {
    fill('reasoningEfforts', preset.reasoningEfforts.slice());
  }
  if ((!merged.description || !String(merged.description).trim()) && preset.description) merged.description = preset.description;
  if (used) {
    merged.metadataSource = presetMetadataSource(preset);
    if (!merged.source) {
      const url = sourceURLOf(preset.source?.url);
      const checkedAt = sourceStampOf(preset.source?.checkedAt);
      if (url || checkedAt) merged.source = { ...(url ? { url } : {}), ...(checkedAt ? { checkedAt } : {}) };
    }
  }
  return merged;
}

function onboardRowFrom(candidate, { connection = null } = {}) {
  const mods = extractModalities(candidate);
  const meta = candidate?.metadataSource && typeof candidate.metadataSource === 'object' ? candidate.metadataSource : null;
  const src = meta || (candidate?.source && typeof candidate.source === 'object' ? candidate.source : null);
  return {
    key: candidate.id,
    id: candidate.id,
    name: candidate.name || '',
    description: candidate.description || '',
    upstreamModelId: candidate.id,
    protocol: null,
    connectionProtocol: connectionProtocol(connection),
    contextWindow: extractContextWindow(candidate) ?? candidate.contextWindow,
    maxOutputTokens: extractMaxOutputTokens(candidate) ?? candidate.maxOutputTokens,
    tools: typeof candidate.tools === 'boolean' ? candidate.tools : undefined,
    reasoning: typeof candidate.reasoning === 'boolean' ? candidate.reasoning : undefined,
    vision: mods ? hasImageModality(mods) : undefined,
    video: mods ? hasVideoModality(mods) : undefined,
    efforts: Array.isArray(candidate.reasoningEfforts) ? candidate.reasoningEfforts : [],
    ...(candidate.featured === true ? { featured: true } : {}),
    ...(candidate.manualAdded === true ? { manualAdded: true } : {}),
    checkedAt: src ? (sourceStampOf(src.checkedAt) || null) : null,
    sourceURL: src ? (sourceURLOf(src.url) || null) : null,
    metadataKind: meta && (meta.kind === 'preset' || meta.kind === 'manual') ? meta.kind : 'discovery',
    selected: false,
  };
}

function savedOnboardModelRow(model) {
  const uid = model.upstreamModelId || model.id;
  return {
    key: uid + (model.protocol ? '#' + model.protocol : ''),
    id: uid,
    name: model.name || '',
    upstreamModelId: uid,
    protocol: protocolList([model.protocol])[0] || null,
    contextWindow: model.contextWindow,
    maxOutputTokens: model.maxOutputTokens,
    tools: typeof model.tools === 'boolean' ? model.tools : undefined,
    reasoning: typeof model.reasoning === 'boolean' ? model.reasoning : undefined,
    vision: Array.isArray(model.inputModalities) ? model.inputModalities.includes('image') : undefined,
    video: Array.isArray(model.inputModalities) ? model.inputModalities.includes('video') : undefined,
    efforts: Array.isArray(model.reasoningEfforts) ? model.reasoningEfforts : [],
    defaultEffort: typeof model.defaultEffort === 'string' && model.defaultEffort ? model.defaultEffort : undefined,
    contextLimit: positiveInteger(model.contextLimit),
    checkedAt: model.metadataSource?.checkedAt || null,
    sourceURL: model.metadataSource?.url || null,
    metadataKind: model.metadataSource?.kind || 'manual',
    selected: true,
  };
}

function enrichCatalogRow(row, presetModels, providers, presetId, connection, upstreamProtocol) {
  const uid = row && (row.id || row.upstreamModelId);
  const presetMatch = presetModels instanceof Map ? presetModels.get(uid) : null;
  const normalized = { ...(row && typeof row === 'object' ? row : {}) };
  const ctx = extractContextWindow(normalized);
  if (ctx) normalized.contextWindow = ctx;
  const out = extractMaxOutputTokens(normalized);
  if (out) normalized.maxOutputTokens = out;
  const mods = extractModalities(normalized);
  if (mods) normalized.inputModalities = mods;

  const merged = mergePresetMetadata(normalized, presetMatch);
  const inferred = inferModelDefaults(providers, uid, presetId);
  if (!(Number(merged.contextWindow) > 0)) merged.contextWindow = inferred.contextWindow;
  if (!(Number(merged.maxOutputTokens) > 0) && inferred.maxOutputTokens) merged.maxOutputTokens = inferred.maxOutputTokens;
  if (typeof merged.tools !== 'boolean') merged.tools = inferred.tools;
  if (typeof merged.reasoning !== 'boolean') merged.reasoning = inferred.reasoning;
  if (!Array.isArray(merged.inputModalities) || !merged.inputModalities.length) merged.inputModalities = inferred.inputModalities;
  if (merged.reasoning === true && (!Array.isArray(merged.reasoningEfforts) || !merged.reasoningEfforts.length) && inferred.reasoningEfforts.length) {
    merged.reasoningEfforts = inferred.reasoningEfforts;
  }
  if (!merged.name && inferred.name) merged.name = inferred.name;
  if (normalized.featured === true || presetMatch?.featured === true) merged.featured = true;
  if (normalized.manualAdded === true) merged.manualAdded = true;
  const built = onboardRowFrom(merged, { connection });
  if (merged.featured === true) built.featured = true;
  if (merged.manualAdded === true) built.manualAdded = true;
  if (upstreamProtocol === 'anthropic') built.upstreamProtocol = 'anthropic';
  return built;
}

function createCustomModelRow({ upstreamId, providers, presetId, connection, upstreamProtocol }) {
  const presetModels = new Map(presetModelsOf(providers, presetId).map((e) => [e.upstreamModelId, e]));
  const row = enrichCatalogRow({ id: upstreamId, upstreamModelId: upstreamId, manualAdded: true }, presetModels, providers, presetId, connection, upstreamProtocol);
  row.manualAdded = true;
  row.selected = true;
  if (row.metadataKind !== 'preset') row.metadataKind = 'manual';
  return row;
}

function preserveOnboardModelNames(models, savedModels, connectionId) {
  const saved = new Map();
  for (const m of Array.isArray(savedModels) ? savedModels : []) {
    if (!m || m.connectionId !== connectionId || !(m.name || m.defaultEffort)) continue;
    const uid = m.upstreamModelId || m.id;
    const list = saved.get(uid) || [];
    list.push(m);
    saved.set(uid, list);
  }
  return models.map((row) => {
    const list = saved.get(row.upstreamModelId) || [];
    if (list.length !== 1) return row;
    const prev = list[0];
    const next = { ...row };
    if (prev.name) next.name = prev.name;
    if (prev.defaultEffort && Array.isArray(next.efforts) && next.efforts.includes(prev.defaultEffort)) next.defaultEffort = prev.defaultEffort;
    return next;
  });
}

function buildOnboardModelRecord(row, { existing = false, previousLimit = undefined, protocol = null, id = '', connectionLimit = undefined, routeIdFn = null } = {}) {
  const context = positiveInteger(row.contextWindow);
  const chosen = protocol === 'chat' || protocol === 'responses' ? protocol : null;
  const knownLimit = positiveInteger(row.contextLimit) ?? positiveInteger(connectionLimit);
  const contextLimit = context && knownLimit && knownLimit >= context ? knownLimit : undefined;
  const hadLimit = positiveInteger(row.contextLimit) !== undefined || positiveInteger(previousLimit) !== undefined;
  const efforts = row.reasoning === true && Array.isArray(row.efforts) ? row.efforts.slice() : [];
  const defaultEffort = efforts.includes(row.defaultEffort) ? row.defaultEffort : '';
  const name = (typeof row.name === 'string' ? row.name.trim() : '') || '';
  const output = positiveInteger(row.maxOutputTokens);
  const opt = (key, val) => (val !== undefined ? { [key]: val } : (existing ? { [key]: null } : {}));
  return {
    id: id || (chosen && routeIdFn ? routeIdFn(row.connectionId, row.upstreamModelId, chosen) : ''),
    upstreamModelId: row.upstreamModelId,
    ...opt('name', name && name !== row.upstreamModelId ? name : undefined),
    protocol: chosen,
    contextWindow: context,
    ...(contextLimit !== undefined ? { contextLimit } : (existing && hadLimit ? { contextLimit: null } : {})),
    ...opt('maxOutputTokens', output),
    ...(row.tools === true ? { tools: true } : row.tools === false ? { tools: false } : (existing ? { tools: null } : {})),
    ...(typeof row.reasoning === 'boolean' ? { reasoning: row.reasoning } : (existing ? { reasoning: null } : {})),
    inputModalities: ['text', ...(row.vision === true ? ['image'] : []), ...(row.video === true ? ['video'] : [])],
    ...opt('reasoningEfforts', efforts.length ? efforts : undefined),
    ...opt('defaultEffort', defaultEffort || undefined),
    connectionId: row.connectionId,
    ...(row.upstreamProtocol === 'anthropic' ? { upstreamProtocol: 'anthropic' } : {}),
    ...(row.metadataKind !== 'manual' && row.checkedAt
      ? { metadataSource: { kind: row.metadataKind || 'discovery', ...(row.sourceURL ? { url: row.sourceURL } : {}), checkedAt: row.checkedAt } }
      : { metadataSource: { kind: 'manual' } }),
  };
}

function previousOnboardModel(rows, wanted, connection) {
  if (!Array.isArray(rows) || !rows.length) return null;
  return (wanted && rows.find((r) => r.protocol === wanted))
    || (connection && rows.find((r) => r.protocol === connection))
    || rows[0];
}

function mergeOnboardModels(existing, built, connectionId) {
  const replacements = new Map(built.map((m) => [m.id, m]));
  const retained = existing.filter((m) => !(m && m.connectionId === connectionId && replacements.has(m.id)));
  const merged = built.map((m) => {
    const prev = existing.find((r) => r && r.id === m.id && r.connectionId === connectionId);
    if (!prev) return m;
    const next = { ...m };
    if (!next.pricing && prev.pricing) next.pricing = prev.pricing;
    if (!next.failover && Array.isArray(prev.failover) && prev.failover.length) next.failover = prev.failover;
    return next;
  });
  return [...retained, ...merged];
}

function validateCustomModelId(rawId) {
  const uid = String(rawId || '').trim();
  if (!uid) return { error: '请先输入自定义模型名称或 ID，再点击添加。' };
  if (/[\r\n\x00]/.test(uid) || uid.length > 256) return { error: '模型名称格式不正确或长度超出限制。' };
  return { value: uid };
}

/* ---------- 表单校验与统一连接测试/目录获取管道 ---------- */

function validateConnectionDraft(draft, rows, providers, { originalId = null } = {}) {
  const errors = [];
  const id = String(draft.id || '').trim();
  const name = String(draft.name || '').trim();
  if (!name) errors.push('请填写服务商显示名称。');
  else if (name.length > 128) errors.push('显示名称不能超过 128 个字符。');
  if (!id) errors.push('请为这个服务商填写简短编号（英文字母或数字）。');
  else if (!CONNECTION_ID_PATTERN.test(id)) errors.push(CONNECTION_ID_HINT);
  else if ((rows || []).some((r) => !r.legacy && r.id === id && r.id !== originalId)) errors.push('已存在相同编号的服务商，请换一个名称。');

  const base = normalizeBaseURL(draft.baseURL);
  if (base.error) errors.push(base.error);

  const keyEnv = String(draft.apiKeyEnv || '').trim();
  if (keyEnv && !/^[A-Z_][A-Z0-9_]{0,127}$/.test(keyEnv)) errors.push('环境变量名只能包含大写英文字母、数字和下划线，且不能以数字开头。');
  if (keyEnv && (rows || []).some((r) => !r.legacy && r.id !== originalId && r.apiKeyEnv === keyEnv)) errors.push('另一家服务商已使用同一个环境变量名，请更换。');

  const apiKey = String(draft.apiKey || '');
  const preset = findProviderPreset(providers, draft.providerPresetId);
  const optionalKey = allowsOptionalApiKey(preset || draft.providerPresetId, base.value || draft.baseURL, providers);
  const localPreset = presetSupportsOptionalApiKey(preset || draft.providerPresetId, providers);
  const hasSavedKey = Boolean(originalId && (rows || []).some((r) => r.id === originalId && r.apiKeySet));
  if (!apiKey.trim() && !draft.secretSet && !optionalKey && !hasSavedKey) {
    errors.push(localPreset ? '当前地址不是本机地址（如 localhost 或 127.0.0.1），请填写 API Key。' : '请填写 API Key。已保存的服务商留空可保留原密钥。');
  }
  if (apiKey && /[\u0000-\u001f]/.test(apiKey)) errors.push('API Key 不能包含换行或特殊控制字符。');

  const rawProtos = Array.isArray(draft.protocols) ? draft.protocols : [];
  const protocols = protocolList(rawProtos);
  const prev = (rows || []).find((r) => !r.legacy && r.id === originalId);
  const prevProtos = Array.isArray(prev?.protocols) ? prev.protocols : [];
  const keepsLegacy = prev && prevProtos.length !== 1 && JSON.stringify(rawProtos) === JSON.stringify(prevProtos);
  if (!keepsLegacy && (rawProtos.length !== 1 || protocols.length !== 1)) {
    errors.push(rawProtos.length > 1 ? '每家服务商只需选一种接口类型，请保留 Chat 或 Responses 其中之一。' : '请选择接口类型：Chat 或 Responses。');
  }
  const proxyPolicy = ['system', 'direct', 'proxy'].includes(String(draft.proxyPolicy || '').trim())
    ? String(draft.proxyPolicy).trim()
    : '';
  return {
    errors,
    value: {
      id, name, ...(draft.providerPresetId ? { providerPresetId: draft.providerPresetId } : {}),
      baseURL: base.value || String(draft.baseURL || '').trim(), apiKeyEnv: keyEnv,
      ...(protocols.length ? { protocols } : {}), apiKey: apiKey.trim(),
      ...(proxyPolicy ? { proxyPolicy } : {}), legacy: false,
    },
  };
}

function buildProbeBody(values, saved, providers, { protocolMode = 'auto', model = '' } = {}) {
  if (!values.baseURL) return { error: '请先选择服务商或填写接口地址。' };
  const base = normalizeBaseURL(values.baseURL);
  if (base.error) return { error: base.error };
  const sameEndpoint = Boolean(saved && saved.baseURL === base.value);
  const typedKey = String(values.apiKey || '').trim();
  const preset = findProviderPreset(providers, values.providerPresetId);
  const optRef = preset || (values.optionalApiKey ? { optionalApiKey: true } : null);
  const localPreset = presetSupportsOptionalApiKey(optRef, providers);
  if (!typedKey && !sameEndpoint && !allowsOptionalApiKey(optRef, base.value, providers)) {
    return { error: localPreset ? '当前地址不是本机地址（如 localhost 或 127.0.0.1），请填写 API Key 后再测试连接。' : '请先填入 API Key，连接测试只会使用你当前输入的这把密钥。' };
  }
  const proxyPolicy = ['system', 'direct', 'proxy'].includes(String(values.proxyPolicy || '').trim())
    ? String(values.proxyPolicy).trim()
    : '';
  const body = {
    baseUrl: base.value,
    protocol: ['chat', 'responses', 'anthropic'].includes(protocolMode) ? protocolMode : 'auto',
    timeoutMs: 15000,
    ...(typedKey ? { apiKey: typedKey } : {}),
    ...(values.providerPresetId ? { presetId: values.providerPresetId } : {}),
    ...(sameEndpoint && saved.id ? { connectionId: saved.id } : {}),
    ...(proxyPolicy ? { proxyPolicy } : {}),
    ...(model ? { model } : {}),
  };
  return { body, sameEndpoint, normalizedBaseURL: base.value };
}

/* 统一探测与目录合并（向导、连接编辑器、行内模型勾选器三处共用）：
   任何 401/403 或鉴权/缺密错误（无论来自 HTTP 响应还是异常 catch）一律 authBlocked=true，
   严禁静默塞入预设模型掩盖密钥错误（B4 修复）。 */
async function probeAndMergeCatalog({
  requestFn, apiProbe, apiDiscovery = '', body, presetId = '', providers = null,
  connection = null, savedModels = [], connectionId = '', sameEndpoint = false,
  protocolMode = 'auto', allowPresetFallback = true, discoveryBody = null,
}) {
  const preset = findProviderPreset(providers, presetId);
  const presetList = presetModelsOf(providers, presetId);
  const presetMap = new Map(presetList.map((row) => [row.upstreamModelId, row]));
  const enrichList = (items, isAnthropic) => preserveOnboardModelNames(
    items.map((row) => enrichCatalogRow(row, presetMap, providers, presetId, sameEndpoint ? connection : null, isAnthropic ? 'anthropic' : '')),
    sameEndpoint ? savedModels : [],
    connectionId,
  );
  const buildFallback = (isAnthropic) => {
    if (!allowPresetFallback || !presetList.length) return null;
    const protos = protocolList(preset && preset.protocols);
    return {
      protocol: protos[0] || 'chat',
      models: enrichList(presetList.map((r) => ({ ...r, metadataSource: presetMetadataSource(r) })), isAnthropic),
    };
  };

  let res = null;
  let error = null;
  try {
    if (apiProbe) res = await requestFn(apiProbe, { method: 'POST', body });
  } catch (err) {
    error = err;
  }

  let authBlocked = error ? isProbeAuthError(error) : Boolean(!res?.ok && isProbeAuthError(res));
  const isAnthropic = res?.upstreamProtocol === 'anthropic' || protocolMode === 'anthropic' || isAnthropicPreset(preset);
  let detectedProtocol = res?.connectionProtocol === 'chat' || res?.connectionProtocol === 'responses'
    ? res.connectionProtocol : (isAnthropic ? 'chat' : null);
  let rawModels = Array.isArray(res?.catalog?.models) ? res.catalog.models : [];
  let message = error
    ? (upstreamReasonText(error.code) || error.message || '连接测试失败，请稍后重试。')
    : (res?.ok ? (res.message || '连接测试通过') : ((res && (res.message || upstreamReasonText(res.reason))) || '连接测试未通过，请检查地址与 API Key。'));
  let ok = Boolean(!error && res?.ok);
  let fromDiscovery = false;
  let discoveryError = '';

  if (!rawModels.length && !authBlocked && apiDiscovery && discoveryBody) {
    try {
      const discRes = await requestFn(apiDiscovery, { method: 'POST', body: body.proxyPolicy ? { ...discoveryBody, proxyPolicy: body.proxyPolicy } : discoveryBody });
      const disc = discRes?.discovery && typeof discRes.discovery === 'object' ? discRes.discovery : null;
      const discModels = Array.isArray(disc?.models) ? disc.models : (Array.isArray(discRes?.models) ? discRes.models : []);
      if (discModels.length) {
        rawModels = discModels;
        fromDiscovery = true;
        ok = true;
        message = '';
      } else if (disc?.state && disc.state !== 'ok') {
        if (isProbeAuthError(disc) || isProbeAuthError(discRes)) {
          authBlocked = true;
          const discStatus = Number(disc?.httpStatus || disc?.status || discRes?.httpStatus || discRes?.status || 0);
          discoveryError = (discStatus === 401 || discStatus === 403)
            ? (upstreamReasonText('probe_unauthorized') || 'API Key 无效或没有访问权限，请核对后重试。')
            : (upstreamReasonText(disc.reason) || discoveryReasonText(disc.reason) || 'API Key 无效或没有访问权限，请核对后重试。');
          message = discoveryError;
        } else {
          discoveryError = discoveryReasonText(disc.reason) || '暂时无法获取模型列表。';
          if (ok || !message) message = discoveryError;
        }
      } else if (isProbeAuthError(discRes)) {
        authBlocked = true;
        discoveryError = upstreamReasonText(discRes.reason || discRes.code) || discRes.message || 'API Key 无效或没有访问权限，请核对后重试。';
        message = discoveryError;
      }
    } catch (discErr) {
      if (isProbeAuthError(discErr)) {
        authBlocked = true;
        discoveryError = upstreamReasonText(discErr?.code || discErr?.reason) || discErr?.message || 'API Key 无效或没有访问权限，请核对后重试。';
        message = discoveryError;
      } else {
        discoveryError = discoveryReasonText(discErr?.code) || discErr?.message || '暂时无法获取模型列表。';
        if (ok || !message) message = discoveryError;
      }
    }
  }

  if (authBlocked) {
    return {
      ok: false, authBlocked: true, res, isAnthropic, detectedProtocol: null, effectiveUpstream: '',
      models: [], usedFallback: false, fallbackProtocol: null, message, errorMessage: message,
      probeResult: res || { ok: false, message, detail: error?.detail || '' },
    };
  }

  if (rawModels.length) {
    return {
      ok, authBlocked: false, res, isAnthropic, detectedProtocol,
      effectiveUpstream: isAnthropic ? 'anthropic' : '',
      models: enrichList(rawModels, isAnthropic),
      rawModels,
      fromDiscovery,
      modelCount: res?.catalog?.modelCount || rawModels.length,
      usedFallback: false,
      checkedAt: new Date().toISOString(),
      message,
      errorMessage: '',
      probeResult: res || { ok: true, message },
    };
  }

  const fallback = buildFallback(isAnthropic);
  if (fallback && !detectedProtocol) detectedProtocol = fallback.protocol;
  const errorMessage = discoveryError || (!ok ? message : '');
  return {
    ok, authBlocked: false, res, isAnthropic, detectedProtocol,
    effectiveUpstream: isAnthropic ? 'anthropic' : '',
    models: fallback ? fallback.models : [],
    rawModels: [],
    fromDiscovery: false,
    usedFallback: Boolean(fallback),
    fallbackProtocol: fallback ? fallback.protocol : null,
    checkedAt: null,
    message,
    errorMessage,
    discoveryError,
    probeResult: res || { ok: false, message, detail: error?.detail || '' },
  };
}

function renderProbeNote(node, result) {
  if (!node) return;
  if (!result) {
    setHidden(node, true);
    if (node.dataset) delete node.dataset.tone;
    setText(node, '');
    return;
  }
  if (node.dataset) node.dataset.tone = result.ok ? 'ok' : 'bad';
  const parts = [];
  if (result.message) {
    parts.push(sanitizeReasonFallback(result.message));
  } else if (result.ok) {
    const proto = result.upstreamProtocol === 'anthropic' ? 'Anthropic Messages' : protocolLabel(result.connectionProtocol || result.detectedProtocol || '');
    parts.push('连接测试通过' + (proto ? '（' + proto + (Number.isFinite(result.latencyMs) ? ' · ' + fmtMs(result.latencyMs) : '') + '）' : ''));
  } else {
    parts.push('连接测试未通过' + (result.reason ? '：' + (upstreamReasonText(result.reason) || result.reason) : ''));
  }
  if (!result.ok && result.detail && !parts[0].includes(result.detail)) parts.push(result.detail);
  setText(node, parts.join(' '));
  setHidden(node, false);
}

export {
  CONNECTION_ID_HINT, ONBOARD_QUICK_CHIPS, PRESET_GROUP_ORDER, SOURCE_STAMP_PATTERN,
  allowsOptionalApiKey, buildOnboardModelRecord, buildProbeBody, connectionProtocol,
  connectionProtocolText, createCustomModelRow, discoveryReasonText, enrichCatalogRow,
  extractContextWindow, extractMaxOutputTokens, extractModalities, findProviderPreset,
  hasImageModality, hasVideoModality, inferModelDefaults, isAnthropicPreset, isLoopbackBaseURL,
  isProbeAuthError, matchCatalogHint, mergeOnboardModels, mergePresetMetadata,
  normalizeBaseURL, normalizeModalities, onboardRowFrom, positiveInteger,
  preserveOnboardModelNames, presetMatchesFilter, presetMetadataSource, presetModelsOf,
  presetSupportsOptionalApiKey, presetsSuggestedId, previousOnboardModel, probeAndMergeCatalog,
  protocolLabel, protocolList, providerPresetGroup, providerPresetGroups, providerPresetLabel,
  providerPresetsOf, renderProbeNote, resolvePresetProtocol, sanitizeReasonFallback,
  savedOnboardModelRow, sourceStampOf, sourceURLOf, staleSuggested, syncGroupedPresetOptions,
  uniqueConnectionId, upstreamReasonText, validateConnectionDraft, validateCustomModelId,
};
