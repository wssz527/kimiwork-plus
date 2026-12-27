(() => {
  const $ = id => document.getElementById(id);
  const number = value => Number.isSafeInteger(value) && value >= 0 ? value : null;
  const amount = value => typeof value === 'number' && Number.isFinite(value) ? value : null;
  const fmtAmount = value => amount(value) === null ? '未提供' : new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 6 }).format(value);
  const token = (row, name) => number(row?.[name + 'Tokens']) ?? number(row?.[name]);
  const text = (id, value) => {
    const node = $(id);
    const next = value ?? '';
    if (node && node.textContent !== next) node.textContent = next;
  };
  const hide = (id, value) => {
    const node = $(id);
    const next = Boolean(value);
    if (node && node.hidden !== next) node.hidden = next;
  };
  const fmt = value => number(value) === null ? '未提供' : new Intl.NumberFormat('zh-CN').format(value);
  const fmtSpeed = value => (typeof value === 'number' && Number.isFinite(value) && value > 0)
    ? (value >= 100 ? Math.round(value) : value.toFixed(1).replace(/\.0$/, '')) + ' tok/s'
    : '未提供';
  const fmtLatency = value => {
    const ms = number(value);
    if (ms === null) return '未提供';
    if (ms < 1000) return ms + ' ms';
    return (ms / 1000).toFixed(ms < 10000 ? 2 : 1).replace(/\.0+$/, '') + ' s';
  };
  const BALANCE_PRESETS = {
    deepseek: { name: 'DeepSeek 余额', url: 'https://api.deepseek.com/user/balance', path: 'balance_infos.0.total_balance', unit: 'CNY', kind: 'api_balance' },
    'moonshot-cn': { name: 'Moonshot 国内余额', url: 'https://api.moonshot.cn/v1/users/me/balance', path: 'data.available_balance', unit: 'CNY', kind: 'api_balance' },
    'moonshot-global': { name: 'Moonshot 国际余额', url: 'https://api.moonshot.ai/v1/users/me/balance', path: 'data.available_balance', unit: 'USD', kind: 'api_balance' },
    'minimax-coding-cn': { name: 'MiniMax Coding Plan 额度（国内）', url: 'https://api.minimax.cn/backend/account/token_plan/remains_percent', path: 'model_remains.0', unit: '%', kind: 'coding_plan' },
    'minimax-coding-global': { name: 'MiniMax Coding Plan 额度（海外）', url: 'https://api.minimax.io/backend/account/token_plan/remains_percent', path: 'model_remains.0', unit: '%', kind: 'coding_plan' },
    'zhipu-coding-cn': { name: '智谱 GLM Coding Plan 额度（国内）', url: 'https://open.bigmodel.cn/api/monitor/usage/quota/limit', path: 'data.limits.0', unit: '%', kind: 'coding_plan' },
    'zai-coding-global': { name: 'Z.AI GLM Coding Plan 额度（海外）', url: 'https://api.z.ai/api/monitor/usage/quota/limit', path: 'data.limits.0', unit: '%', kind: 'coding_plan' },
    siliconflow: { name: '硅基流动余额', url: 'https://api.siliconflow.cn/v1/user/info', path: 'data.totalBalance', unit: 'CNY', kind: 'api_balance' },
    openrouter: { name: 'OpenRouter 余额', url: 'https://openrouter.ai/api/v1/key', path: 'data.limit_remaining', unit: 'USD', kind: 'api_balance' },
    'relay-auto': { name: '第三方中转站余额', url: '自动探测同源余额接口', path: 'data.total_available', unit: 'USD', kind: 'api_balance' },
  };
  const PRESET_TO_QUOTA_ADAPTER = {
    deepseek: 'deepseek',
    'moonshot-cn': 'moonshot-cn',
    'moonshot-global': 'moonshot-global',
    'minimax-coding-cn': 'minimax-coding-cn',
    'minimax-coding-global': 'minimax-coding-global',
    'zhipu-coding-cn-chat': 'zhipu-coding-cn',
    'zhipu-coding-cn-responses': 'zhipu-coding-cn',
    'zai-coding-global-chat': 'zai-coding-global',
    'zai-coding-global-responses': 'zai-coding-global',
    siliconflow: 'siliconflow',
    openrouter: 'openrouter',
  };
  const CONSOLE_ONLY_BY_PRESET = {
    'qwen-coding': { label: '千问 Coding Plan', url: 'https://bailian.console.aliyun.com/' },
    'qwen-api': { label: '千问百炼控制台', url: 'https://bailian.console.aliyun.com/' },
    volcengine: { label: '火山方舟控制台', url: 'https://console.volcengine.com/ark' },
    'minimax-cn': { label: 'MiniMax 国内控制台', url: 'https://platform.minimaxi.com/user-center/payment/balance' },
    'minimax-global': { label: 'MiniMax 海外控制台', url: 'https://platform.minimax.io/user-center/payment/balance' },
    'zhipu-api-cn': { label: '智谱开放平台控制台', url: 'https://bigmodel.cn/finance/overview' },
    'zai-api-global': { label: 'Z.AI 开放平台控制台', url: 'https://z.ai/manage-apikey/billing' },
    'stepfun-cn': { label: '阶跃星辰控制台', url: 'https://platform.stepfun.com/' },
    'stepfun-plan-cn': { label: '阶跃 Step Plan 控制台', url: 'https://platform.stepfun.com/' },
    'xiaomi-mimo': { label: '小米 MiMo 控制台', url: 'https://platform.xiaomimimo.com/console/plan-manage' },
    'xiaomi-mimo-plan-cn': { label: '小米 MiMo Token Plan 控制台', url: 'https://platform.xiaomimimo.com/console/plan-manage' },
    'tencent-tokenhub': { label: '腾讯 TokenHub 控制台', url: 'https://console.cloud.tencent.com/hunyuan' },
    'tencent-hunyuan': { label: '腾讯混元控制台', url: 'https://console.cloud.tencent.com/hunyuan' },
    'baidu-qianfan': { label: '百度千帆控制台', url: 'https://console.bce.baidu.com/qianfan' },
    modelscope: { label: '魔搭 ModelScope 控制台', url: 'https://modelscope.cn/my/myaccesstoken' },
    'opencode-go': { label: 'OpenCode Go 控制台', url: 'https://opencode.ai/zen' },
    'opencode-zen': { label: 'OpenCode Zen 钱包余额', url: 'https://opencode.ai/console' },
    opendesign: { label: 'OpenDesign Cloud 控制台', url: 'https://open-design.ai' },
    commandcode: { label: 'Command Code Studio', url: 'https://commandcode.ai/studio' },
    openai: { label: 'OpenAI 账单页', url: 'https://platform.openai.com/settings/organization/billing/overview' },
    anthropic: { label: 'Anthropic 账单页', url: 'https://console.anthropic.com/settings/billing' },
    'gemini-openai': { label: 'Google AI Studio', url: 'https://aistudio.google.com/' },
    xai: { label: 'xAI 账单页', url: 'https://console.x.ai/' },
    groq: { label: 'Groq 控制台', url: 'https://console.groq.com/settings/billing' },
    mistral: { label: 'Mistral 控制台', url: 'https://console.mistral.ai/billing' },
    together: { label: 'Together 账单页', url: 'https://api.together.xyz/settings/billing' },
    fireworks: { label: 'Fireworks 账单页', url: 'https://fireworks.ai/account/billing' },
    deepinfra: { label: 'DeepInfra 账单页', url: 'https://deepinfra.com/dash/usage' },
  };
  const CONSOLE_ONLY_BY_HOST = {
    'coding.dashscope.aliyuncs.com': CONSOLE_ONLY_BY_PRESET['qwen-coding'],
    'dashscope.aliyuncs.com': CONSOLE_ONLY_BY_PRESET['qwen-api'],
    'ark.cn-beijing.volces.com': CONSOLE_ONLY_BY_PRESET.volcengine,
    'api.stepfun.com': CONSOLE_ONLY_BY_PRESET['stepfun-cn'],
    'api.xiaomimimo.com': CONSOLE_ONLY_BY_PRESET['xiaomi-mimo'],
    'token-plan-cn.xiaomimimo.com': CONSOLE_ONLY_BY_PRESET['xiaomi-mimo-plan-cn'],
    'tokenhub.tencentmaas.com': CONSOLE_ONLY_BY_PRESET['tencent-tokenhub'],
    'api.hunyuan.cloud.tencent.com': CONSOLE_ONLY_BY_PRESET['tencent-hunyuan'],
    'qianfan.baidubce.com': CONSOLE_ONLY_BY_PRESET['baidu-qianfan'],
    'api-inference.modelscope.cn': CONSOLE_ONLY_BY_PRESET.modelscope,
    'opencode.ai': CONSOLE_ONLY_BY_PRESET['opencode-go'],
    'amr-link.open-design.ai': CONSOLE_ONLY_BY_PRESET.opendesign,
    'api.commandcode.ai': CONSOLE_ONLY_BY_PRESET.commandcode,
    'api.openai.com': CONSOLE_ONLY_BY_PRESET.openai,
    'api.anthropic.com': CONSOLE_ONLY_BY_PRESET.anthropic,
    'generativelanguage.googleapis.com': CONSOLE_ONLY_BY_PRESET['gemini-openai'],
    'api.x.ai': CONSOLE_ONLY_BY_PRESET.xai,
    'api.groq.com': CONSOLE_ONLY_BY_PRESET.groq,
    'api.mistral.ai': CONSOLE_ONLY_BY_PRESET.mistral,
    'api.together.xyz': CONSOLE_ONLY_BY_PRESET.together,
    'api.fireworks.ai': CONSOLE_ONLY_BY_PRESET.fireworks,
    'api.deepinfra.com': CONSOLE_ONLY_BY_PRESET.deepinfra,
  };
  const SKIP_QUOTA_PRESETS = new Set(['kimi-code-cn', 'kimi-code-global', 'ollama', 'lmstudio']);
  const SKIP_QUOTA_HOSTS = new Set(['api.kimi.com', 'api.kimi.ai', '127.0.0.1', 'localhost']);
  function parseConnectionURL(raw) {
    if (!raw || typeof raw !== 'string') return null;
    try { return new URL(raw.trim()); } catch { return null; }
  }
  function detectAdapterForConnection(conn) {
    if (!conn) return '';
    const presetId = String(conn.providerPresetId || '').trim();
    if (SKIP_QUOTA_PRESETS.has(presetId)) return '';
    if (PRESET_TO_QUOTA_ADAPTER[presetId]) return PRESET_TO_QUOTA_ADAPTER[presetId];
    if (CONSOLE_ONLY_BY_PRESET[presetId]) return '';
    const parsed = parseConnectionURL(conn.baseUrl);
    if (!parsed) return '';
    const host = parsed.hostname.toLowerCase();
    const pathname = parsed.pathname.toLowerCase();
    if (host === 'api.deepseek.com') return 'deepseek';
    if (host === 'api.moonshot.cn') return 'moonshot-cn';
    if (host === 'api.moonshot.ai') return 'moonshot-global';
    if (host === 'api.siliconflow.cn') return 'siliconflow';
    if (host === 'openrouter.ai') return 'openrouter';
    if (host === 'open.bigmodel.cn' && pathname.includes('/coding')) return 'zhipu-coding-cn';
    if (host === 'api.z.ai' && pathname.includes('/coding')) return 'zai-coding-global';
    if (host === 'open.bigmodel.cn' || host === 'api.z.ai' || host === 'api.minimaxi.com' || host === 'api.minimax.io') return '';
    if (CONSOLE_ONLY_BY_HOST[host] || SKIP_QUOTA_HOSTS.has(host)) return '';
    if (parsed.protocol === 'https:') return 'relay-auto';
    return '';
  }
  function consoleLinkForConnection(conn) {
    if (!conn) return null;
    const presetId = String(conn.providerPresetId || '').trim();
    if (CONSOLE_ONLY_BY_PRESET[presetId]) return CONSOLE_ONLY_BY_PRESET[presetId];
    const parsed = parseConnectionURL(conn.baseUrl);
    if (!parsed) return null;
    const host = parsed.hostname.toLowerCase();
    if (CONSOLE_ONLY_BY_HOST[host]) return CONSOLE_ONLY_BY_HOST[host];
    if (host === 'api.minimaxi.com') return CONSOLE_ONLY_BY_PRESET['minimax-cn'];
    if (host === 'api.minimax.io') return CONSOLE_ONLY_BY_PRESET['minimax-global'];
    if (host === 'open.bigmodel.cn') return CONSOLE_ONLY_BY_PRESET['zhipu-api-cn'];
    if (host === 'api.z.ai') return CONSOLE_ONLY_BY_PRESET['zai-api-global'];
    return null;
  }
  const time = value => {
    const date = new Date(value);
    return Number.isFinite(date.getTime()) ? new Intl.DateTimeFormat('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' }).format(date) : '未知';
  };
  const kindNames = { subscription_window: '订阅配额', coding_plan: 'Coding Plan', api_balance: 'API 余额', gateway_limit: '外部网关额度' };
  const quotaReason = code => ({
    credential_missing: '未填写 API Key', auth_rejected: '认证失败或已过期', rate_limited: '服务方限制了查询频率',
    provider_login_required: '请重新登录服务商账号', opencode_plan_unavailable: '该工作区没有可查询的 Go 套餐，Zen 余额请到控制台查看',
    upstream_error: '服务方查询失败', network_error: '网络连接失败', timeout: '查询超时',
    invalid_response: '返回格式与官方余额接口不符', value_missing: '返回结果中缺少对应的余额数值',
    response_too_large: '返回内容超过允许大小', blocked_target: '目标地址已被安全规则拒绝',
    insecure_endpoint: '远程地址必须使用 HTTPS', duplicate_source: '这个来源已存在，请先删除旧来源或更换名称',
    invalid_path: '请填写有效的 JSON 数值路径', invalid_window: '额度周期说明不能超过 40 个字符',
    inference_endpoint: '这是模型推理地址，请填写余额查询地址', unsupported_source: '当前来源暂不支持自动查询',
    relay_balance_unsupported: '该中转站暂未开放标准 API Key 余额接口（已探测 New-API / One-API / OpenAI 计费与 Credits）',
  })[code] || code;

  const quotaStatus = record => record.stale ? '上次成功值 · 已过期'
    : record.status === 'unsupported' ? '暂不支持自动查询'
      : record.status === 'error' ? '查询失败'
        : record.status === 'not_configured' ? '未填写 API Key'
          : record.status === 'not_read' ? '尚未查询' : '最近一次查询成功';
  const FILTER_DEBOUNCE_MS = 80;
  const state = {
    tab: 'requests', range: 'today', filters: {}, result: null, quota: null,
    loading: false, quotaLoading: false, bucket: null,
    clearArmed: false, activeQueryKey: '', dirtyRequests: false,
  };
  let request;
  let notify;
  let clearTimer;
  let filterTimer;
  let usageAbort = null;
  let quotaAbort = null;

  function template() {
    $('usage-root').innerHTML = `
      <div class="subtabs" role="tablist" id="usage-tablist" aria-label="用量中心">
        <button class="subtabs__btn" id="usage-tab-requests" type="button" role="tab" data-usage-tab="requests" aria-controls="usage-pane-requests" aria-selected="true" tabindex="0">请求统计</button>
        <button class="subtabs__btn" id="usage-tab-quotas" type="button" role="tab" data-usage-tab="quotas" aria-controls="usage-pane-quotas" aria-selected="false" tabindex="-1">额度总览</button>
        <button class="subtabs__btn" id="usage-tab-budget" type="button" role="tab" data-usage-tab="budget" aria-controls="usage-pane-budget" aria-selected="false" tabindex="-1">预算保护</button>
      </div>
      <p class="errors usage-error" id="usage-error" role="alert" hidden></p>
      <section class="usage-pane" id="usage-pane-requests" role="tabpanel" aria-labelledby="usage-tab-requests">
        <div class="usage-ranges" role="group" aria-label="统计时间">
          <button class="btn btn--outline btn--sm" type="button" data-usage-range="today" aria-pressed="true">今天 · 逐小时</button>
          <button class="btn btn--outline btn--sm" type="button" data-usage-range="7d" aria-pressed="false">最近 7 天 · 逐日</button>
          <button class="btn btn--outline btn--sm" type="button" data-usage-range="30d" aria-pressed="false">最近 30 天 · 逐日</button>
          <button class="btn btn--outline btn--sm" type="button" data-usage-range="custom" aria-pressed="false">自定义时间</button>
        </div>
        <form class="usage-custom" id="usage-custom-form" hidden>
          <label class="field" for="usage-from"><span class="field__label">开始日期</span><input id="usage-from" type="date" required></label>
          <label class="field" for="usage-to"><span class="field__label">结束日期（含当天）</span><input id="usage-to" type="date" required></label>
          <button class="btn btn--outline" type="submit">应用时间范围</button>
        </form>
        <dl class="usage-summary" id="usage-summary">
          <div class="usage-stat"><dt>输入 Token</dt><dd id="usage-stat-input">—</dd></div>
          <div class="usage-stat"><dt>输出 Token</dt><dd id="usage-stat-output">—</dd></div>
          <div class="usage-stat"><dt>总 Token</dt><dd id="usage-stat-total">—</dd><small>仅汇总服务商实际返回的用量数值</small></div>
          <div class="usage-stat"><dt>缓存读取</dt><dd id="usage-stat-cache-read">—</dd></div>
          <div class="usage-stat"><dt>缓存写入</dt><dd id="usage-stat-cache-write">—</dd></div>
          <div class="usage-stat"><dt>请求次数</dt><dd id="usage-stat-requests">—</dd><small id="usage-stat-observed">含未返回实际用量的请求</small></div>
          <div class="usage-stat"><dt>错误次数</dt><dd id="usage-stat-errors">—</dd></div>
          <div class="usage-stat"><dt>平均输出速度</dt><dd id="usage-stat-speed">—</dd><small id="usage-stat-speed-samples">完成网关对话后自动统计</small></div>
          <div class="usage-stat"><dt>平均首字延迟</dt><dd id="usage-stat-ttft">—</dd><small>网关流式首个响应片段耗时</small></div>
          <div class="usage-stat"><dt>估算费用</dt><dd id="usage-stat-cost">未提供</dd><small>仅供参考，以服务商账单为准</small></div>
        </dl>
        <figure class="usage-chart" id="usage-chart">
          <div class="usage-chart__legend"><span>输入 Token</span><span>输出 Token</span></div>
          <div id="usage-chart-body"><p class="usage-chart__empty">正在读取所选时间段。</p></div>
          <figcaption class="hint">点击或按回车选择数据点可查看该时段明细；折线空缺表示该时段无确切用量数值。</figcaption>
        </figure>
        <div class="usage-toolbar usage-toolbar--compact" aria-label="筛选条件">
          <label class="field" for="usage-filter-provider"><span class="field__label">服务商</span><select id="usage-filter-provider" data-usage-filter="providerId"><option value="">全部服务商</option></select></label>
          <label class="field" for="usage-filter-connection"><span class="field__label">配置</span><select id="usage-filter-connection" data-usage-filter="connectionId"><option value="">全部配置</option></select></label>
          <div class="field"><span class="field__label" id="usage-model-label">模型</span><details class="usage-picker" id="usage-filter-model"><summary aria-labelledby="usage-model-label usage-model-current"><span id="usage-model-current">全部</span></summary><div class="usage-picker__options" id="usage-model-options" role="group" aria-label="可用模型"></div></details></div>
          <label class="field" for="usage-filter-account"><span class="field__label">账号</span><select id="usage-filter-account" data-usage-filter="account"><option value="">全部已识别账号</option></select></label>
          <label class="field" id="usage-filter-conversation-wrap" for="usage-filter-conversation" hidden><span class="field__label">会话</span><select id="usage-filter-conversation" data-usage-filter="conversationId"><option value="">全部会话</option></select><span class="field__hint" id="usage-conversation-hint">仅列出带有会话记录的对话请求。</span></label>
        </div>
        <p class="note usage-coverage" id="usage-coverage">统计经本机网关与 Kimi Work 本地记录的用量（仅统计 Token 数量，不读取对话内容）。</p>
        <p class="note" id="usage-quota-boundary">说明：联网搜索、调用 Kimi 资料库，以及 PPT、3D、图片生成、视频生成等能力仍走 Kimi Work 官方自身额度；KimiWork + 仅转发对话与子代理模型请求。</p>
        <section class="usage-detail" id="usage-bucket-detail" hidden><h3 class="usage-detail__title" id="usage-bucket-title"></h3><div id="usage-bucket-records"></div></section>
        <section class="usage-detail" aria-labelledby="usage-records-title">
          <div class="band__head"><div><h3 class="usage-detail__title" id="usage-records-title">请求明细</h3><p>按时间倒序展示，不保存或展示对话内容和 API Key。</p></div><div><button class="btn btn--outline btn--sm" id="usage-export" type="button">导出脱敏 JSON</button><button class="btn btn--quiet btn--sm" id="usage-clear" type="button">清除历史</button></div></div>
          <div class="inline-confirm" id="usage-clear-confirm" role="region" aria-label="确认清除历史用量" hidden><p class="inline-confirm__text">确认清空本机全部历史用量记录？模型与服务商配置不受影响（按 Esc 或 10 秒后自动取消）。</p><div class="inline-confirm__actions"><button class="btn btn--danger btn--sm" id="usage-clear-confirm-btn" type="button">确认清空</button><button class="btn btn--quiet btn--sm" id="usage-clear-cancel-btn" type="button">取消</button></div></div>
          <p class="empty" id="usage-records-empty">该时间段暂无请求记录。</p>
          <p class="hint" id="usage-records-limit" role="status"></p>
          <div class="table-wrap" id="usage-records-body"></div>
        </section>
      </section>
      <section class="usage-pane" id="usage-pane-quotas" role="tabpanel" aria-labelledby="usage-tab-quotas" hidden>
        <section class="band quota-thirdparty" id="quota-thirdparty-panel">
          <div class="band__head">
            <div>
              <h2>第三方服务商余额</h2>
              <p>各服务商官方只读余额独立展示，不跨来源合并；随顶栏「刷新」同步更新，失败时保留上次读数且不显示为 0。</p>
            </div>
            <button class="btn btn--outline btn--sm" id="quota-refresh" type="button" hidden>刷新余额</button>
          </div>
          <div class="usage-quota-list" id="quota-list"></div>
          <div class="quota-quick-list" id="quota-quick-connect" hidden></div>
          <div class="quota-console-links" id="quota-console-links" hidden></div>
          <p class="hint quota-empty-hint" id="quota-empty">暂未接入第三方余额来源；支持官方只读接口的服务商（如 DeepSeek、MiniMax Coding Plan、智谱 GLM Coding Plan、硅基流动、Moonshot、OpenRouter）或兼容余额接口的中转站添加后可一键启用。</p>
          <details class="growth-disclosure" id="quota-sources-disclosure">
            <summary>高级：自定义余额来源与外部网关</summary>
            <div class="growth-disclosure__body">
              <div class="quota-advanced-bar">
                <div>
                  <h3>官方余额与外部网关配置</h3>
                  <p class="hint">直接沿用已有服务商 API Key，仅做只读余额查询，不会读取浏览器 Cookie。</p>
                </div>
                <div class="action-line">
                  <button class="btn btn--outline btn--sm" id="quota-add" type="button">添加余额来源</button>
                  <span id="quota-magpie-slot"></span>
                </div>
              </div>
              <div id="quota-source-editor"></div>
              <div class="usage-source-list" id="quota-source-list"></div>
            </div>
          </details>
        </section>
      </section>
      <section class="usage-pane" id="usage-pane-budget" role="tabpanel" aria-labelledby="usage-tab-budget" hidden></section>`;
  }

  function showError(error) {
    const node = $('usage-error');
    node.hidden = !error;
    node.textContent = error ? (error.message || String(error)) : '';
  }

  function queryPayload() {
    const payload = { preset: state.range, filters: { ...state.filters },
      timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone };
    if (state.range === 'custom') {
      const from = $('usage-from').value;
      const to = $('usage-to').value;
      if (!from || !to || from > to) throw Error('请选择有效的开始和结束日期。');
      payload.from = from;
      payload.to = to;
    }
    return payload;
  }

  function clearFilterTimer() {
    if (filterTimer) {
      clearTimeout(filterTimer);
      filterTimer = null;
    }
  }

  function clearConfirmClose({ restoreFocus = false } = {}) {
    if (clearTimer) {
      clearTimeout(clearTimer);
      clearTimer = null;
    }
    state.clearArmed = false;
    text('usage-clear', '清除历史');
    hide('usage-clear-confirm', true);
    if (restoreFocus) {
      const btn = $('usage-clear');
      if (btn && typeof btn.focus === 'function') btn.focus();
    }
  }

  let session = 0;

  function cancelUsageRead() {
    loadUsage.sequence++;
    usageAbort?.abort();
    usageAbort = null;
    state.loading = false;
    state.activeQueryKey = '';
  }

  function clearBucket() {
    state.bucket = null;
    hide('usage-bucket-detail', true);
    text('usage-bucket-title', '');
    const body = $('usage-bucket-records');
    if (body?.dataset) delete body.dataset.recordsSig;
    body?.replaceChildren();
  }

  async function loadUsage() {
    clearFilterTimer();
    let payload;
    try {
      payload = queryPayload();
    } catch (error) {
      showError(error);
      return;
    }
    const payloadKey = JSON.stringify(payload);
    if (state.loading && state.activeQueryKey === payloadKey) return;
    cancelUsageRead();
    const controller = typeof AbortController === 'function' ? new AbortController() : null;
    usageAbort = controller;
    const sequence = loadUsage.sequence;
    state.loading = true;
    state.activeQueryKey = payloadKey;
    showError(null);
    try {
      const options = { method: 'POST', body: payload };
      if (controller) options.signal = controller.signal;
      const result = await request('/api/usage/query', options);
      if (sequence !== loadUsage.sequence) return;
      state.result = result;
      clearBucket();
      renderUsage();
    } catch (error) {
      if (sequence !== loadUsage.sequence || error?.name === 'AbortError') return;
      showError(error);
    } finally {
      if (sequence === loadUsage.sequence) {
        state.loading = false;
        state.activeQueryKey = '';
        if (usageAbort === controller) usageAbort = null;
      }
    }
  }
  loadUsage.sequence = 0;

  function cancelQuotaRead() {
    loadQuota.sequence++;
    quotaAbort?.abort();
    quotaAbort = null;
    state.quotaLoading = false;
  }

  async function updateQuota(path, body, message, button, onSuccess, onError = showError) {
    const origin = session;
    button.disabled = true;
    try {
      const quota = await request(path, { method: 'POST', body });
      if (origin !== session) return;
      cancelQuotaRead();
      state.quota = quota;
      onSuccess?.();
      renderQuota();
      notify(message, 'ok');
    } catch (error) { if (origin === session) onError(error); }
    finally { if (origin === session) button.disabled = false; }
  }

  async function loadQuota() {
    cancelQuotaRead();
    const controller = typeof AbortController === 'function' ? new AbortController() : null;
    quotaAbort = controller;
    const sequence = loadQuota.sequence;
    state.quotaLoading = true;
    try {
      const quota = controller ? await request('/api/quota', { signal: controller.signal }) : await request('/api/quota');
      if (sequence !== loadQuota.sequence) return;
      state.quota = quota;
      renderQuota();
      if (state.tab === 'quotas') await loadNewProviderQuota();
    } catch (error) {
      if (sequence !== loadQuota.sequence || error?.name === 'AbortError') return;
      showError(error);
    } finally {
      if (sequence === loadQuota.sequence) {
        state.quotaLoading = false;
        if (quotaAbort === controller) quotaAbort = null;
      }
    }
  }
  loadQuota.sequence = 0;

  function hasRefreshableSources() {
    const sources = Array.isArray(state.quota?.sources) ? state.quota.sources : [];
    return sources.some(s => s.status !== 'unsupported' && s.supported !== false);
  }

  function loadNewProviderQuota() {
    const ids = (state.quota?.sources || []).filter(source => source.status === 'not_read' && source.credentialRef?.startsWith('provider:')).map(source => source.sourceId);
    if (ids.length && !state.readingProviders) {
      state.readingProviders = true;
      return refreshExternalQuota({ sourceIds: ids }).finally(() => { state.readingProviders = false; });
    }
  }

  async function refreshExternalQuota(body = {}) {
    const origin = session;
    const sequence = loadQuota.sequence;
    try {
      const quota = await request('/api/quota/refresh', { method: 'POST', body });
      if (origin !== session || sequence !== loadQuota.sequence) return;
      cancelQuotaRead();
      state.quota = quota;
      renderQuota();
    } catch (error) {
      if (origin === session) showError(error);
    }
  }

  async function reload({ liveQuota = false } = {}) {
    await Promise.all([loadUsage(), liveQuota && hasRefreshableSources() ? refreshExternalQuota() : loadQuota()]);
  }

  function selectTab(tab, { focus = false } = {}) {
    const active = tab === 'quotas' || tab === 'budget' ? tab : 'requests';
    state.tab = active;
    let activeButton = null;
    document.querySelectorAll('[data-usage-tab]').forEach(button => {
      const selected = button.dataset.usageTab === active;
      button.setAttribute('aria-selected', String(selected));
      button.setAttribute('tabindex', selected ? '0' : '-1');
      if (selected) activeButton = button;
    });
    for (const name of ['requests', 'quotas', 'budget']) hide('usage-pane-' + name, name !== active);
    if (active === 'requests' && state.dirtyRequests && state.result) {
      state.dirtyRequests = false;
      renderUsage();
    }
    if (active === 'quotas' && !state.quotaLoading) {
      if (state.quota) void loadNewProviderQuota();
      else void loadQuota();
    }
    if (focus && activeButton && typeof activeButton.focus === 'function') activeButton.focus();
  }

  const filterViews = {
    providerId: { key: 'providers', id: 'provider' }, connectionId: { key: 'connections', id: 'connection' },
    modelId: { key: 'models', id: 'model' }, conversationId: { key: 'conversations', id: 'conversation' },
    account: { key: 'accounts', id: 'account' },
  };

  function optionsFor(name) {
    const values = state.result?.filters?.[filterViews[name].key] ?? [];
    return Array.isArray(values) ? values : [];
  }

  function renderFilters() {
    for (const name of Object.keys(filterViews)) {
      const select = $('usage-filter-' + filterViews[name].id);
      if (!select) continue;
      const current = state.filters[name] || '';
      const rows = optionsFor(name);
      const values = rows.map(row => typeof row === 'string' ? row : row.value ?? row.id);
      if (name === 'modelId') {
        const root = $('usage-model-options');
        if (!root) continue;
        const options = [{ value: '', label: '全部' }, ...rows.map(row => typeof row === 'string' ? { value: row, label: row } : { value: row.value ?? row.id, label: row.label ?? row.name ?? row.value ?? row.id })];
        if (current && !values.includes(current)) options.push({ value: current, label: current + '（当前范围无记录）' });
        const sig = JSON.stringify([current, options]);
        if (!root.dataset || root.dataset.optionsSig !== sig) {
          if (root.dataset) root.dataset.optionsSig = sig;
          root.replaceChildren();
          for (const option of options) {
            const button = document.createElement('button'); button.type = 'button'; button.textContent = option.label;
            button.dataset.modelValue = option.value; button.setAttribute('aria-pressed', String(option.value === current));
            button.addEventListener('click', () => { applyFilter(name, option.value); select.open = false; select.querySelector('summary')?.focus?.(); });
            root.append(button);
          }
        }
        text('usage-model-current', options.find(option => option.value === current)?.label || current || '全部');
        continue;
      }
      const normalized = rows.map(row => ({
        value: typeof row === 'string' ? row : row.value ?? row.id,
        label: typeof row === 'string' ? row : row.label ?? row.name ?? (row.value ?? row.id),
      }));
      const allLabel = name === 'conversationId' && !rows.length ? '无法关联会话' : '全部';
      const missingCurrent = Boolean(current && !values.includes(current));
      const optSig = JSON.stringify([allLabel, normalized, missingCurrent ? current : '']);
      if (!select.dataset || select.dataset.optionsSig !== optSig) {
        if (select.dataset) select.dataset.optionsSig = optSig;
        select.replaceChildren();
        const all = document.createElement('option');
        all.value = '';
        all.textContent = allLabel;
        select.append(all);
        for (const row of normalized) {
          const option = document.createElement('option');
          option.value = row.value;
          option.textContent = row.label;
          select.append(option);
        }
        if (missingCurrent) {
          const kept = document.createElement('option'); kept.value = current; kept.textContent = current + '（当前范围无记录）'; select.append(kept);
        }
      }
      if (select.value !== current) select.value = current;
      const nextDisabled = name === 'conversationId' && !rows.length;
      if (select.disabled !== nextDisabled) select.disabled = nextDisabled;
      if (name === 'conversationId') {
        hide('usage-filter-conversation-wrap', !rows.length && !current);
      }
    }
    text('usage-conversation-hint', optionsFor('conversationId').length ? '仅列出带有会话记录的对话请求。' : '');
  }

  function renderUsage() {
    const result = state.result;
    if (!result) return;
    if (state.tab !== 'requests' && $('usage-pane-requests')?.hidden === true) {
      state.dirtyRequests = true;
      return;
    }
    state.dirtyRequests = false;
    renderFilters();
    const summary = result.summary || {};
    for (const [name, id] of [['input', 'input'], ['output', 'output'], ['total', 'total'], ['cacheRead', 'cache-read'], ['cacheWrite', 'cache-write']]) {
      text('usage-stat-' + id, fmt(token(summary, name)));
    }
    const requests = summary.requests ?? summary.requestCount;
    const observed = summary.usageRequests ?? summary.requestsWithUsage ?? summary.observedRequests;
    text('usage-stat-requests', fmt(number(requests) ?? 0));
    text('usage-stat-observed', number(observed) === null ? '暂未获取到实际用量统计' : '其中 ' + fmt(observed) + ' 次包含服务商返回的实际用量');
    text('usage-stat-errors', fmt(number(summary.errors ?? summary.errorCount) ?? 0));
    text('usage-stat-speed', fmtSpeed(summary.averageOutputTokensPerSecond));
    const speedSamples = number(summary.speedSamples);
    text('usage-stat-speed-samples', speedSamples > 0 ? '基于 ' + fmt(speedSamples) + ' 次已完成请求' : '完成网关对话后自动统计');
    text('usage-stat-ttft', fmtLatency(summary.averageFirstByteMs));
    text('usage-stat-cost', costText(summary.estimatedCost, summary.currency));
    const coverage = result.coverage || {};
    const sources = Array.isArray(coverage.sources) ? coverage.sources : [];
    const hasSession = sources.includes('kimi_work_session');
    const hasGateway = sources.some(item => item && item !== 'kimi_work_session');
    const coverageBase = hasSession && hasGateway
      ? '已合并统计本机网关请求与 Kimi Work 本地会话用量（含直连与官方模型）；仅统计 Token 数量、不读取对话内容，耗时与首字节延迟仅在网关模式下提供。'
      : hasSession
        ? '当前统计来自 Kimi Work 本地会话用量记录（仅统计 Token 数量，不读取对话内容）；耗时与首字节延迟仅在网关模式下提供。'
        : '统计本机网关请求与 Kimi Work 本地会话用量（仅统计 Token 数量，不读取对话内容）；耗时与首字节延迟仅在网关模式下提供。';
    text('usage-coverage', coverageBase
      + (coverage.recordingSince ? ' 最早记录时间：' + time(coverage.recordingSince) + '。' : '')
      + (['unavailable', 'write_failed', 'unsafe_file'].includes(coverage.state) ? ' 本机存储当前不可用，重启后记录可能无法保留。'
        : coverage.state === 'corrupt' ? ' 部分历史记录损坏已跳过，其余记录仍正常保留。' : ''));
    renderChart(result.buckets || []);
    renderRecords(result.records || [], 'usage-records-body');
    const rows = result.records || [];
    hide('usage-records-empty', rows.length > 0);
    text('usage-records-limit', result.recordsTruncated ? '明细仅显示最近 ' + fmt(rows.length) + ' 条，共 ' + fmt(result.recordsTotal) + ' 条；汇总和趋势包含该范围的全部记录。' : '');
  }

  function costText(value, currency) {
    if (value && typeof value === 'object') return Number.isFinite(value.amount) ? new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 6 }).format(value.amount) + ' ' + (value.currency || currency || '') : '未提供';
    return Number.isFinite(value) ? new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 6 }).format(value) + ' ' + (currency || '') : '未提供';
  }

  function bucketLabel(bucket) {
    return bucket.label || time(bucket.start || bucket.startAt || bucket.at);
  }

  /* 图表只描述可观察到的数值：空缺处断开，不插值也不当 0。所有几何量都按
     viewBox 的实际宽度算，CSS 再用 preserveAspectRatio 保持纵横比，窄视口
     不会把文字和圆点横向拉扁。 */
  function chartGeometry(buckets) {
    const width = Math.max(360, Math.min(960, 320 + buckets.length * 28));
    const height = 220;
    const plot = { left: 52, right: width - 20, top: 34, bottom: 184 };
    const values = buckets.flatMap(row => [token(row, 'input'), token(row, 'output')]).filter(value => value !== null);
    const max = Math.max(1, ...values);
    const count = buckets.length;
    const x = index => count === 1
      ? (plot.left + plot.right) / 2
      : plot.left + (plot.right - plot.left) * (index / (count - 1));
    const y = value => plot.bottom - (value / max) * (plot.bottom - plot.top);
    return { width, height, plot, max, x, y };
  }

  function renderChart(buckets) {
    const root = $('usage-chart-body');
    if (!root) return;
    const list = Array.isArray(buckets) ? buckets : [];
    const sig = list.map(row => `${bucketLabel(row)}|${row.requests || 0}|${token(row, 'input') ?? ''}|${token(row, 'output') ?? ''}`).join('\u001e');
    if (root.dataset && root.dataset.chartSig === sig && root.children && root.children.length) return;
    if (root.dataset) root.dataset.chartSig = sig;
    root.replaceChildren();
    if (!list.some(row => row.requests > 0)) { const p = document.createElement('p'); p.className = 'usage-chart__empty'; p.textContent = '该时间段暂无请求记录。'; root.append(p); return; }
    const ns = 'http://www.w3.org/2000/svg';
    const { width, height, plot, max, x, y } = chartGeometry(list);
    const svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('viewBox', '0 0 ' + width + ' ' + height);
    svg.setAttribute('preserveAspectRatio', 'xMidYMid meet');
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', '输入与输出 Token 趋势图');
    for (const [label, value] of [[fmt(max), plot.top], [fmt(Math.round(max / 2)), (plot.top + plot.bottom) / 2], ['0', plot.bottom]]) {
      const line = document.createElementNS(ns, 'line');
      line.setAttribute('x1', String(plot.left)); line.setAttribute('x2', String(plot.right));
      line.setAttribute('y1', String(value)); line.setAttribute('y2', String(value));
      line.setAttribute('class', 'usage-chart__grid'); svg.append(line);
      const node = document.createElementNS(ns, 'text');
      node.setAttribute('x', String(plot.left - 6)); node.setAttribute('y', String(value + 3));
      node.setAttribute('text-anchor', 'end'); node.setAttribute('class', 'usage-chart__label');
      node.textContent = label; svg.append(node);
    }
    const series = [
      ['input', 'usage-chart__line', 'usage-chart__point', 'usage-chart__hit'],
      ['output', 'usage-chart__line usage-chart__line--output', 'usage-chart__point usage-chart__point--output', 'usage-chart__hit usage-chart__hit--output'],
    ];
    const hitTargets = [];
    for (const [name, lineClass, pointClass, hitClass] of series) {
      let segment = [];
      const flush = () => {
        if (segment.length > 1) {
          const path = document.createElementNS(ns, 'path');
          path.setAttribute('d', segment.map((point, index) => (index ? 'L' : 'M') + point).join(' '));
          path.setAttribute('class', lineClass); svg.append(path);
        } else if (segment.length === 1) {
          const [cx, cy] = segment[0].split(',');
          const tick = document.createElementNS(ns, 'line');
          tick.setAttribute('x1', String(Number(cx) - 6)); tick.setAttribute('x2', String(Number(cx) + 6));
          tick.setAttribute('y1', cy); tick.setAttribute('y2', cy);
          tick.setAttribute('class', lineClass + ' usage-chart__tick'); svg.append(tick);
        }
        segment = [];
      };
      list.forEach((row, index) => {
        const value = token(row, name);
        if (value === null) flush();
        else segment.push(x(index).toFixed(1) + ',' + y(value).toFixed(1));
      });
      flush();
      list.forEach((row, index) => {
        const value = token(row, name);
        if (value === null) return;
        const cx = x(index).toFixed(1);
        const cy = y(value).toFixed(1);
        const dot = document.createElementNS(ns, 'circle');
        dot.setAttribute('cx', cx); dot.setAttribute('cy', cy);
        dot.setAttribute('r', '4.5'); dot.setAttribute('class', pointClass);
        dot.setAttribute('pointer-events', 'none');
        dot.setAttribute('aria-hidden', 'true');
        svg.append(dot);

        const hit = document.createElementNS(ns, 'circle');
        hit.setAttribute('cx', cx); hit.setAttribute('cy', cy);
        hit.setAttribute('r', '14');
        hit.setAttribute('class', hitClass);
        hit.setAttribute('fill', 'transparent');
        hit.setAttribute('stroke', 'transparent');
        hit.setAttribute('pointer-events', 'all');
        hit.setAttribute('tabindex', '0');
        hit.setAttribute('role', 'button');
        hit.setAttribute('aria-label', bucketLabel(row) + '，' + (name === 'input' ? '输入 ' : '输出 ') + fmt(value)
          + '，输入 ' + fmt(token(row, 'input')) + '，输出 ' + fmt(token(row, 'output')));
        const title = document.createElementNS(ns, 'title');
        title.textContent = bucketLabel(row) + ' · 输入 ' + fmt(token(row, 'input')) + ' · 输出 ' + fmt(token(row, 'output'));
        hit.append(title);
        const highlight = (active) => {
          dot.setAttribute('r', active ? '6.5' : '4.5');
          dot.setAttribute('stroke-width', active ? '3.5' : '2');
        };
        const choose = () => selectBucket(row);
        hit.addEventListener('click', choose);
        hit.addEventListener('mouseenter', () => highlight(true));
        hit.addEventListener('mouseleave', () => highlight(false));
        hit.addEventListener('focus', () => highlight(true));
        hit.addEventListener('blur', () => highlight(false));
        hit.addEventListener('keydown', event => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); choose(); } });
        hitTargets.push(hit);
      });
    }
    for (const hit of hitTargets) svg.append(hit);
    const labelEvery = Math.max(1, Math.ceil(list.length / Math.max(2, Math.floor((width - 80) / 72))));
    let lastDrawn = -labelEvery;
    const axisUnit = (typeof state !== 'undefined' && state?.result?.range?.unit) || (list.length <= 25 ? 'hour' : 'day');
    const pad2 = n => String(n).padStart(2, '0');
    list.forEach((row, index) => {
      const isLast = index === list.length - 1;
      const shouldDraw = index % labelEvery === 0 || (isLast && (index - lastDrawn) >= Math.max(1, Math.ceil(labelEvery * 0.6)));
      if (shouldDraw) {
        lastDrawn = index;
        const label = document.createElementNS(ns, 'text');
        label.setAttribute('x', x(index).toFixed(1)); label.setAttribute('y', String(plot.bottom + 23));
        label.setAttribute('text-anchor', 'middle'); label.setAttribute('class', 'usage-chart__label');
        label.setAttribute('pointer-events', 'none');
        const raw = row.start || row.startAt || row.at;
        const d = raw ? new Date(raw) : null;
        label.textContent = (!row.label && d && Number.isFinite(d.getTime()))
          ? (axisUnit === 'hour' ? pad2(d.getHours()) + ':' + pad2(d.getMinutes()) : pad2(d.getMonth() + 1) + '/' + pad2(d.getDate()))
          : bucketLabel(row);
        svg.append(label);
      }
    });
    root.append(svg);
  }

  function selectBucket(bucket) {
    state.bucket = bucket;
    text('usage-bucket-title', bucketLabel(bucket) + ' 的请求');
    const start = new Date(bucket.start || bucket.startAt || bucket.at).getTime();
    const end = new Date(bucket.end || bucket.endAt || 0).getTime();
    const rows = (state.result?.records || []).filter(row => {
      const at = new Date(row.at || row.timestamp || row.completedAt).getTime();
      return !Number.isFinite(start) || !Number.isFinite(end) || at >= start && at < end;
    });
    renderRecords(rows, 'usage-bucket-records', true);
    hide('usage-bucket-detail', false);
  }

  const statusText = record => ({ started: '进行中', completed: '已完成', incomplete: '未完成', failed: '失败', cancelled: '已取消' })[record.status] || record.status || '未知';
  function cell(row, value, className = '') { const node = document.createElement('td'); if (className) node.className = className; node.textContent = value; row.append(node); }
  function renderRecords(records, target, compact = false) {
    const body = $(target);
    if (!body) return;
    const list = Array.isArray(records) ? records : [];
    const sig = JSON.stringify([compact, list]);
    if (body.dataset && body.dataset.recordsSig === sig && body.children && body.children.length) return;
    if (body.dataset) body.dataset.recordsSig = sig;
    body.replaceChildren();
    if (!list.length) { const p = document.createElement('p'); p.className = 'empty'; p.textContent = '该时间段暂无请求记录。'; body.append(p); return; }
    const table = document.createElement('table'); table.className = 'table usage-table';
    const head = document.createElement('thead');
    const tr = document.createElement('tr');
    const labels = compact ? ['时间', '模型', '输入', '输出', '速度', '状态']
      : ['时间', '来源 / 配置', '模型', '输入', '输出', '缓存读取', '缓存写入', '耗时', '速度', '状态', '估算费用'];
    for (const label of labels) { const th = document.createElement('th'); th.textContent = label; tr.append(th); }
    head.append(tr); table.append(head);
    const tbody = document.createElement('tbody');
    for (const record of list) {
      const row = document.createElement('tr');
      const speedVal = amount(record.outputTokensPerSecond);
      const speedText = speedVal > 0 ? fmtSpeed(speedVal) : '—';
      if (compact) {
        cell(row, time(record.at || record.timestamp || record.completedAt)); cell(row, record.modelId || record.model || '未知'); cell(row, fmt(token(record, 'input')), 'num'); cell(row, fmt(token(record, 'output')), 'num'); cell(row, speedText, 'num'); cell(row, statusText(record));
      } else {
        cell(row, time(record.at || record.timestamp || record.completedAt));
        const providerLabel = record.providerId === 'kimi-official' ? 'Kimi 官方' : record.providerId;
        const routeSource = [providerLabel, record.connectionId].filter(Boolean).join(' / ');
        const sourceLabel = record.source === 'kimi_work_session'
          ? (routeSource ? routeSource + ' · Work 会话' : 'Kimi Work 会话')
          : (routeSource || record.source || '本机网关');
        cell(row, sourceLabel);
        cell(row, record.modelId || record.model || '未知');
        cell(row, fmt(token(record, 'input')), 'num'); cell(row, fmt(token(record, 'output')), 'num');
        cell(row, fmt(token(record, 'cacheRead') ?? number(record.cachedInputTokens)), 'num'); cell(row, fmt(token(record, 'cacheWrite')), 'num');
        cell(row, Number.isFinite(record.latencyMs ?? record.ms) ? fmt(record.latencyMs ?? record.ms) + ' ms' : '未提供', 'num');
        const speedCell = document.createElement('td');
        speedCell.className = 'num mono';
        speedCell.textContent = speedText;
        if (number(record.firstByteMs) !== null) speedCell.setAttribute('title', '首字延迟：' + fmtLatency(record.firstByteMs));
        row.append(speedCell);
        cell(row, record.error || record.failure ? '失败' : statusText(record));
        cell(row, costText(record.estimatedCost, record.currency));
      }
      tbody.append(row);
    }
    table.append(tbody); body.append(table);
  }

  function quotaRows() {
    if (Array.isArray(state.quota?.records)) return state.quota.records;
    if (Array.isArray(state.quota?.quotas)) return state.quota.quotas;
    return [];
  }

  function quickConnectCandidates() {
    const connections = Array.isArray(state.quota?.connections) ? state.quota.connections : [];
    const sources = Array.isArray(state.quota?.sources) ? state.quota.sources : [];
    const linked = new Set();
    for (const s of sources) {
      if (typeof s?.credentialRef === 'string' && s.credentialRef.startsWith('connection:')) {
        linked.add(s.credentialRef.slice('connection:'.length));
      }
      if (s?.auth?.connectionId) linked.add(s.auth.connectionId);
    }
    const candidates = [];
    for (const conn of connections) {
      if (!conn?.id || linked.has(conn.id) || conn.hasCredential === false) continue;
      const adapter = detectAdapterForConnection(conn);
      if (!adapter || !BALANCE_PRESETS[adapter]) continue;
      candidates.push({ connection: conn, adapter, preset: BALANCE_PRESETS[adapter] });
    }
    return candidates;
  }

  function consoleOnlyCandidates() {
    const connections = Array.isArray(state.quota?.connections) ? state.quota.connections : [];
    const out = [];
    const seen = new Set();
    for (const conn of connections) {
      if (!conn?.id || detectAdapterForConnection(conn)) continue;
      if (state.quota?.sources?.some(source => source.credentialRef === 'provider:' + conn.id)) continue;
      const info = consoleLinkForConnection(conn);
      if (!info) continue;
      const key = conn.id;
      if (seen.has(key)) continue;
      seen.add(key);
      out.push({ connection: conn, ...info });
    }
    return out;
  }

  async function buildQuickSource(candidate) {
    const connId = candidate.connection.id;
    const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(connId));
    const sourceId = candidate.adapter + '-' + Array.from(new Uint8Array(bytes), v => v.toString(16).padStart(2, '0')).join('').slice(0, 12);
    const suffix = candidate.preset.kind === 'coding_plan' ? ' 额度' : ' 余额';
    const base = {
      adapter: candidate.adapter,
      sourceId,
      sourceName: candidate.connection.name ? candidate.connection.name + suffix : candidate.preset.name,
      kind: candidate.preset.kind || 'api_balance',
      method: 'GET',
      valuePath: candidate.preset.path,
      unit: candidate.preset.unit,
      auth: { type: 'bearer', connectionId: connId },
    };
    if (candidate.adapter === 'relay-auto') {
      base.endpoint = candidate.connection.baseUrl || '';
    } else {
      base.endpoint = candidate.preset.url;
    }
    return base;
  }

  async function quickEnableBalanceSource(candidate, button) {
    const origin = session;
    if (button) button.disabled = true;
    showError(null);
    try {
      const source = await buildQuickSource(candidate);
      if (origin !== session) return;
      await request('/api/quota/sources', { method: 'POST', body: { action: 'upsert', source } });
      if (origin !== session) return;
      const quota = await request('/api/quota/refresh', { method: 'POST', body: { sourceIds: [source.sourceId] } });
      if (origin !== session) return;
      cancelQuotaRead();
      state.quota = quota;
      renderQuota();
      notify('已启用并查询「' + source.sourceName + '」。', 'ok');
    } catch (error) {
      if (origin === session) showError(error);
    } finally {
      if (origin === session && button) button.disabled = false;
    }
  }

  async function quickEnableAllSources(candidates, button) {
    const origin = session;
    if (button) button.disabled = true;
    showError(null);
    const ids = [];
    try {
      for (const item of candidates) {
        const source = await buildQuickSource(item);
        if (origin !== session) return;
        await request('/api/quota/sources', { method: 'POST', body: { action: 'upsert', source } });
        ids.push(source.sourceId);
      }
      if (origin !== session || !ids.length) return;
      const quota = await request('/api/quota/refresh', { method: 'POST', body: { sourceIds: ids } });
      if (origin !== session) return;
      cancelQuotaRead();
      state.quota = quota;
      renderQuota();
      notify(`已批量启用并查询 ${ids.length} 个服务商额度。`, 'ok');
    } catch (error) {
      if (origin === session) showError(error);
    } finally {
      if (origin === session && button) button.disabled = false;
    }
  }

  function renderQuickConnect(candidates) {
    const host = $('quota-quick-connect');
    if (!host) return;
    host.hidden = !candidates.length;
    host.replaceChildren();
    if (candidates.length >= 2) {
      const bulk = document.createElement('div');
      bulk.className = 'quota-quick-bulk';
      const hint = document.createElement('small');
      hint.textContent = `已自动发现 ${candidates.length} 个支持查询余额或额度的已添加服务商`;
      const allBtn = document.createElement('button');
      allBtn.type = 'button';
      allBtn.className = 'btn btn--primary btn--sm';
      allBtn.textContent = '一键全部启用';
      allBtn.addEventListener('click', () => { void quickEnableAllSources(candidates, allBtn); });
      bulk.append(hint, allBtn);
      host.append(bulk);
    }
    for (const item of candidates) {
      const row = document.createElement('div');
      row.className = 'quota-quick-row';
      const info = document.createElement('div');
      info.className = 'quota-quick-row__info';
      const title = document.createElement('strong');
      title.textContent = item.connection.name || item.connection.id;
      const note = document.createElement('small');
      if (item.adapter === 'relay-auto') {
        const parsed = parseConnectionURL(item.connection.baseUrl);
        note.textContent = `第三方中转站（${parsed ? parsed.host : '自定义地址'}）：自动识别 New-API / One-API / OpenAI 计费与 Credits 余额接口。`;
      } else if (item.preset.kind === 'coding_plan') {
        note.textContent = '已检测到支持套餐窗口余量查询（5 小时 / 每周 %），可直接沿用已保存 API Key。';
      } else {
        note.textContent = '已检测到支持官方余额查询（' + item.preset.unit + '），可直接沿用已保存 API Key。';
      }
      info.append(title, note);
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'btn btn--outline btn--sm';
      btn.textContent = item.adapter === 'relay-auto' ? '自动探测余额' : '启用余额查询';
      btn.addEventListener('click', () => { void quickEnableBalanceSource(item, btn); });
      row.append(info, btn);
      host.append(row);
    }
  }

  function renderConsoleLinks(items) {
    const host = $('quota-console-links');
    if (!host) return;
    host.hidden = !items.length;
    host.replaceChildren();
    if (!items.length) return;
    const head = document.createElement('p');
    head.className = 'hint';
    head.textContent = '以下已添加服务商暂未开放基于 API Key 的只读余额接口，点击直达官方控制台查看余量：';
    const wrap = document.createElement('div');
    wrap.className = 'quota-console-pills';
    for (const item of items) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'btn btn--quiet btn--sm';
      btn.textContent = `${item.connection.name || item.label} · 前往控制台`;
      btn.addEventListener('click', async () => {
        if (btn.dataset.busy === 'true') return;
        btn.dataset.busy = 'true';
        try {
          await request('/api/open-url', { method: 'POST', body: { url: item.url } });
        } catch (error) {
          notify(error?.message || '无法在浏览器中打开控制台链接。', 'error');
        } finally {
          delete btn.dataset.busy;
        }
      });
      wrap.append(btn);
    }
    host.append(head, wrap);
  }

  function renderQuota() {
    const records = quotaRows();
    const list = $('quota-list');
    if (!list) return;
    const sources = Array.isArray(state.quota?.sources) ? state.quota.sources : [];
    const connections = Array.isArray(state.quota?.connections) ? state.quota.connections : [];
    const quotaSig = JSON.stringify([records, sources, connections]);
    if (list.dataset && list.dataset.quotaSig === quotaSig) return;
    if (list.dataset) list.dataset.quotaSig = quotaSig;
    list.replaceChildren();
    for (const record of records) {
      const row = document.createElement('article'); row.className = 'quota-row';
      const main = document.createElement('div'); const title = document.createElement('h3'); title.textContent = record.sourceName || record.sourceId || '未命名来源'; main.append(title);
      const kind = document.createElement('p'); kind.textContent = (kindNames[record.kind] || '额度来源') + (record.windowLabel ? ' · ' + record.windowLabel : ''); main.append(kind);
      const status = document.createElement('small'); status.textContent = quotaStatus(record); main.append(status); row.append(main);
      const managed = sources.some(source => source.sourceId === record.sourceId && source.credentialRef?.startsWith('provider:'));
      if (!managed) {
        const identity = document.createElement('p'); identity.textContent = '账号：' + (record.accountRefMasked || '未确认'); main.append(identity);
      }
      const value = document.createElement('div'); value.className = 'quota-row__value';
      if (record.unit === '%' && amount(record.remaining) !== null) {
        const usedPart = amount(record.used) !== null ? ` · 已用 ${fmtAmount(record.used)}%` : '';
        value.textContent = `剩余 ${fmtAmount(record.remaining)}%${usedPart}`;
      } else if (record.unit === 'credits' && amount(record.remaining) !== null && amount(record.limit) !== null) {
        value.textContent = `剩余 ${fmtAmount(record.remaining)} / ${fmtAmount(record.limit)} 积分`;
      } else {
        value.textContent = amount(record.remaining) !== null ? fmtAmount(record.remaining) + ' ' + (record.unit || '') : amount(record.used) !== null ? '已用 ' + fmtAmount(record.used) + ' ' + (record.unit || '') : amount(record.limit) !== null ? '限额 ' + fmtAmount(record.limit) + ' ' + (record.unit || '') : record.status === 'unsupported' ? '不可查询' : '未提供';
      }
      row.append(value);
      const meta = document.createElement('div'); meta.className = 'quota-row__meta';
      const updated = document.createElement('p'); updated.textContent = '最后成功：' + (record.lastSuccessfulAt ? time(record.lastSuccessfulAt) : '尚无'); meta.append(updated);
      const reset = document.createElement('p'); reset.textContent = record.resetAt ? '重置时间：' + time(record.resetAt) : '重置时间：未提供'; meta.append(reset);
      for (const part of record.parts || []) { const detail = document.createElement('p'); detail.textContent = part.label + '：' + fmtAmount(part.amount) + ' ' + (part.unit || record.unit || ''); meta.append(detail); }
      if (record.stale) { const age = document.createElement('p'); age.textContent = '当前读数已过期，请手动刷新；上次值仍保留。'; meta.append(age); }
      if (record.errorReason) { const reason = document.createElement('p'); reason.textContent = '原因：' + quotaReason(record.errorReason); meta.append(reason); }
      if (record.officialUrl) {
        try {
          const parsed = new URL(record.officialUrl);
          if (parsed.protocol === 'https:') {
            const link = document.createElement('a');
            link.href = parsed.href;
            link.rel = 'noopener noreferrer';
            link.textContent = record.providerId === 'opencode-zen' ? '到控制台查看 Zen 余额' : '打开官方额度页';
            link.addEventListener('click', async event => {
              event.preventDefault();
              if (link.dataset.busy === 'true') return;
              link.dataset.busy = 'true';
              try {
                await request('/api/open-url', { method: 'POST', body: { url: parsed.href } });
              } catch (error) {
                notify(error?.message || '无法在系统默认浏览器中打开链接，请手动访问官方额度页。', 'error');
              } finally {
                delete link.dataset.busy;
              }
            });
            meta.append(link);
          }
        } catch {}
      }
      row.append(meta); list.append(row);
      if (amount(record.limit) > 0 && amount(record.remaining) !== null) { const bar = document.createElement('div'); bar.className = 'quota-progress'; const fill = document.createElement('span'); fill.setAttribute('data-fill', (Math.max(0, Math.min(100, record.remaining / record.limit * 100))).toFixed(1).padStart(4, '0')); bar.append(fill); main.append(bar); }
    }
    const candidates = quickConnectCandidates();
    renderQuickConnect(candidates);
    const consoleItems = consoleOnlyCandidates();
    renderConsoleLinks(consoleItems);
    hide('quota-empty', records.length > 0 || candidates.length > 0 || consoleItems.length > 0);
    hide('quota-refresh', !hasRefreshableSources());
    renderSources();
  }

  function renderSourceEditor() {
    const root = $('quota-source-editor');
    const presets = BALANCE_PRESETS;
    root.innerHTML = `<form class="usage-source-form" id="quota-source-form">
      <div class="band__head"><div><h3>添加余额 / 额度数据来源</h3><p>直接沿用已有服务商的 API Key，仅发起只读余额或套餐余量查询，不会发送对话请求，也不会另存密钥。</p></div></div>
      <label class="field" for="quota-source-adapter"><span class="field__label">厂商适配</span><select id="quota-source-adapter">
        <option value="deepseek">DeepSeek 官方余额</option>
        <option value="minimax-coding-cn">MiniMax Coding Plan 额度（国内）</option>
        <option value="minimax-coding-global">MiniMax Coding Plan 额度（海外）</option>
        <option value="zhipu-coding-cn">智谱 GLM Coding Plan 额度（国内）</option>
        <option value="zai-coding-global">Z.AI GLM Coding Plan 额度（海外）</option>
        <option value="siliconflow">硅基流动官方余额</option>
        <option value="moonshot-cn">Moonshot 国内余额</option>
        <option value="moonshot-global">Moonshot 国际余额</option>
        <option value="openrouter">OpenRouter 余额与 Key 限额</option>
        <option value="relay-auto">第三方中转站自动探测（New-API / One-API / OpenAI 计费）</option>
      </select><span class="field__hint">选择对应服务商或中转站；中转站会自动按服务商网址探测只读余额接口。</span></label>
      <label class="field" for="quota-source-name"><span class="field__label">显示名称</span><input id="quota-source-name" maxlength="80" required placeholder="例如：DeepSeek 余额"></label>
      <label class="field" for="quota-source-connection"><span class="field__label">直接使用已有服务商的 API Key</span><select id="quota-source-connection"></select><span class="field__hint">如果没有可选服务商，请先在「模型」页添加并保存服务商。</span></label>
      <details class="growth-disclosure" id="quota-adapter-details"><summary id="quota-adapter-summary">查看接口说明</summary><div class="growth-disclosure__body">
      <p class="note" id="quota-adapter-info"></p>
      </div></details>
      <p class="errors" id="quota-source-error" hidden></p><div class="action-line"><button class="btn btn--quiet" id="quota-source-cancel" type="button">取消</button><button class="btn btn--primary" type="submit">保存数据来源</button></div>
    </form>`;
    const connections = (state.quota?.connections || []).filter(conn => !conn.accountLogin);
    const select = $('quota-source-connection');
    for (const connection of connections) {
      const option = document.createElement('option'); option.value = connection.id; option.textContent = connection.name || connection.id;
      select.append(option);
    }
    if (!connections.length) { const option = document.createElement('option'); option.value = ''; option.textContent = '暂无已保存服务商'; select.append(option); }
    const applyAdapter = () => {
      const adapter = $('quota-source-adapter').value;
      const preset = presets[adapter] || presets.deepseek;
      $('quota-source-name').value = preset.name;
      if (adapter === 'relay-auto') {
        const selectedConn = connections.find(c => c.id === select.value);
        const targetText = selectedConn?.baseUrl || '所选服务商网址的同源余额接口';
        text('quota-adapter-info', `只读探测：${targetText}（按序尝试 /api/usage/token、/v1/dashboard/billing/*、/v1/credits） · 单位：USD`);
      } else {
        const kindLabel = preset.kind === 'coding_plan' ? '套餐窗口额度' : 'API 余额';
        text('quota-adapter-info', `只读接口：GET ${preset.url} · 类型：${kindLabel} · 认证：沿用所选服务商的 API Key · 单位：${preset.unit}`);
      }
    };
    $('quota-source-adapter').addEventListener('change', applyAdapter);
    select.addEventListener('change', () => {
      if ($('quota-source-adapter').value === 'relay-auto') applyAdapter();
    });
    applyAdapter();
    $('quota-source-cancel').addEventListener('click', () => root.replaceChildren());
    $('quota-source-form').addEventListener('submit', async event => {
      event.preventDefault();
      const error = $('quota-source-error'); error.hidden = true;
      const adapter = $('quota-source-adapter').value;
      const preset = presets[adapter] || presets.deepseek;
      const connectionId = select.disabled ? '' : select.value;
      const selectedConn = connections.find(c => c.id === connectionId);
      const sourceName = $('quota-source-name').value.trim() || preset.name;
      const origin = session;
      const submit = event.target.querySelector('[type="submit"]'); submit.disabled = true;
      const failed = failure => { error.textContent = quotaReason(failure.code) || failure.message || '来源未保存。'; error.hidden = false; };
      try {
        const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(connectionId));
        if (origin !== session || event.target.isConnected === false) return;
        const source = {
          adapter,
          sourceId: adapter + '-' + Array.from(new Uint8Array(bytes), value => value.toString(16).padStart(2, '0')).join('').slice(0, 12),
          sourceName,
          kind: preset.kind || 'api_balance',
          endpoint: adapter === 'relay-auto' ? (selectedConn?.baseUrl || '') : preset.url,
          method: 'GET',
          valuePath: preset.path,
          unit: preset.unit,
          auth: { type: 'bearer', ...(connectionId ? { connectionId } : {}) },
        };
        await updateQuota('/api/quota/sources', { action: 'upsert', source }, '数据来源已保存，点击刷新即可查询余额。', submit,
          () => { if (event.target.isConnected !== false) root.replaceChildren(); }, failed);
      } catch (failure) { if (origin === session) failed(failure); }
      finally { submit.disabled = false; }
    });
  }

  function renderSources() {
    const root = $('quota-source-list');
    if (!root) return;
    root.replaceChildren();
    const sources = Array.isArray(state.quota?.sources) ? state.quota.sources : [];
    if (!sources.length) { const p = document.createElement('p'); p.className = 'empty'; p.textContent = '没有已配置的余额来源。Kimi Code 订阅和第三方 Coding Plan 仅在有官方只读余额接口时才显示实值。'; root.append(p); return; }
    for (const source of sources) {
      const row = document.createElement('article'); row.className = 'usage-source';
      const title = document.createElement('h3'); title.textContent = source.sourceName || source.name || source.sourceId || '数据来源'; row.append(title);
      const managed = source.credentialRef?.startsWith('provider:');
      const desc = document.createElement('p'); desc.textContent = managed ? '随服务商自动添加' : (kindNames[source.kind] || '数据来源') + ' · ' + (source.accountRefMasked || source.providerId || '账号未识别'); row.append(desc);
      const stateText = document.createElement('p'); stateText.textContent = managed ? '首次查看时查询，之后可手动刷新。' : source.status === 'unsupported' || source.supported === false ? '暂不支持自动查询，不会通过对话请求估算。' : source.credentialSet === false || source.credentials === 'missing' ? '尚未填写 API Key，请先在「模型」页为该服务商填写并保存后重试。' : '支持手动刷新；切换页面不会自动发起查询。'; row.append(stateText);
      const details = document.createElement('p'); details.textContent = '来源：' + (source.endpoint || source.officialUrl || source.adapter) + (source.windowLabel ? ' · 周期：' + source.windowLabel : ''); row.append(details);
      for (const note of source.notes || []) { const detail = document.createElement('p'); detail.textContent = note; row.append(detail); }
      if (source.errorReason) { const reason = document.createElement('p'); reason.textContent = '最近失败：' + quotaReason(source.errorReason); row.append(reason); }
      const actions = document.createElement('div'); actions.className = 'action-line';
      if (source.status !== 'unsupported' && source.supported !== false) {
        const refresh = document.createElement('button'); refresh.type = 'button'; refresh.className = 'btn btn--outline btn--sm'; refresh.textContent = '查询此来源';
        refresh.addEventListener('click', () => updateQuota('/api/quota/refresh', { sourceIds: [source.sourceId] },
          '已完成此来源查询，请按状态和更新时间查看结果。', refresh));
        actions.append(refresh);
      }
      if (source.removable === true) {
        const remove = document.createElement('button'); remove.className = 'btn btn--quiet btn--sm'; remove.type = 'button'; remove.textContent = '删除来源';
        remove.addEventListener('click', () => updateQuota('/api/quota/sources', { action: 'remove', sourceId: source.sourceId },
          '来源配置已删除；服务商和已有 Key 未受影响。', remove));
        actions.append(remove);
      }
      if (actions.children.length) row.append(actions);
      root.append(row);
    }
  }

  function applyFilter(name, value) {
    const next = value || '';
    if ((state.filters[name] || '') === next) return;
    if (next) state.filters[name] = next; else delete state.filters[name];
    clearFilterTimer();
    filterTimer = setTimeout(() => {
      filterTimer = null;
      void loadUsage();
    }, FILTER_DEBOUNCE_MS);
  }

  function bind() {
    document.querySelectorAll('[data-usage-tab]').forEach(button => button.addEventListener('click', () => selectTab(button.dataset.usageTab)));
    const tablist = $('usage-tablist') || $('usage-root')?.querySelector?.('[role="tablist"]');
    tablist?.addEventListener('keydown', event => {
      const buttons = Array.from(document.querySelectorAll('[data-usage-tab]'));
      if (!buttons.length) return;
      const targetTab = event.target?.closest?.('[data-usage-tab]') || event.target;
      let from = buttons.indexOf(targetTab);
      if (from < 0) from = buttons.findIndex(item => item.dataset.usageTab === state.tab);
      if (from < 0) from = 0;
      let next = -1;
      if (event.key === 'ArrowRight') next = (from + 1) % buttons.length;
      else if (event.key === 'ArrowLeft') next = (from - 1 + buttons.length) % buttons.length;
      else if (event.key === 'Home') next = 0;
      else if (event.key === 'End') next = buttons.length - 1;
      if (next < 0) return;
      event.preventDefault?.();
      selectTab(buttons[next].dataset.usageTab, { focus: true });
    });
    document.querySelectorAll('[data-usage-range]').forEach(button => button.addEventListener('click', () => {
      state.range = button.dataset.usageRange;
      document.querySelectorAll('[data-usage-range]').forEach(item => item.setAttribute('aria-pressed', String(item === button)));
      hide('usage-custom-form', state.range !== 'custom');
      if (state.range !== 'custom') void loadUsage();
    }));
    $('usage-custom-form')?.addEventListener('submit', event => { event.preventDefault(); void loadUsage(); });
    document.querySelectorAll('[data-usage-filter]').forEach(select => {
      select.addEventListener('change', () => applyFilter(select.dataset.usageFilter, select.value));
    });
    $('usage-filter-model')?.addEventListener('keydown', event => {
      if (event.key === 'Escape') { event.preventDefault(); $('usage-filter-model').open = false; $('usage-filter-model').querySelector('summary')?.focus?.(); }
    });
    $('usage-export')?.addEventListener('click', async () => {
      const button = $('usage-export');
      const origin = session;
      button.disabled = true;
      showError(null);
      try {
        const res = await request('/api/usage/export', { method: 'POST', body: queryPayload() });
        if (origin !== session) return;
        const savedPath = typeof res?.path === 'string' ? res.path.trim() : '';
        if (!res || res.ok !== true || !savedPath) throw Error('服务未返回导出文件路径，请稍后重试。');
        notify('脱敏用量 JSON 已保存至：' + savedPath + '（不包含对话内容或 API Key）。', 'ok');
      } catch (error) { if (origin === session) showError(error); }
      finally { if (origin === session) button.disabled = false; }
    });
    const runClear = async () => {
      if (!state.clearArmed) return;
      clearConfirmClose();
      const origin = session;
      const button = $('usage-clear');
      button.disabled = true;
      showError(null);
      try {
        const receipt = await request('/api/usage/clear', { method: 'POST', body: { confirm: true } });
        if (origin !== session) return;
        const cursorFailed = receipt?.reason === 'usage_cursor_write_failed';
        if (receipt?.ok !== true && !cursorFailed) throw Error('用量记录清除失败，请检查本机存储权限和剩余空间后重试。');
        cancelUsageRead();
        clearBucket();
        state.result = { records: [], buckets: [] };
        renderUsage();
        await loadUsage();
        if (origin !== session) return;
        if (cursorFailed) throw Error('本机用量记录已清空，但未能保存清除时间。重启后旧会话用量可能重新出现，请检查存储权限后重试。');
        notify('已清空本机用量记录，模型与服务商配置未受影响。', 'ok');
      } catch (error) { if (origin === session) showError(error); }
      finally { if (origin === session) button.disabled = false; }
    };
    $('usage-clear')?.addEventListener('click', () => {
      const confirmBox = $('usage-clear-confirm');
      if (confirmBox) {
        if (state.clearArmed) { clearConfirmClose({ restoreFocus: true }); return; }
        state.clearArmed = true;
        hide('usage-clear-confirm', false);
        clearTimeout(clearTimer);
        clearTimer = setTimeout(() => clearConfirmClose(), 10000);
        $('usage-clear-confirm-btn')?.focus?.();
        return;
      }
      if (!state.clearArmed) {
        state.clearArmed = true;
        text('usage-clear', '再次点击确认清除');
        clearTimeout(clearTimer);
        clearTimer = setTimeout(() => clearConfirmClose(), 8000);
        return;
      }
      void runClear();
    });
    $('usage-clear-confirm-btn')?.addEventListener('click', () => { void runClear(); });
    $('usage-clear-cancel-btn')?.addEventListener('click', () => clearConfirmClose({ restoreFocus: true }));
    if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
      document.addEventListener('keydown', event => {
        if (event.key === 'Escape' && state.clearArmed) {
          event.preventDefault?.();
          clearConfirmClose({ restoreFocus: true });
        }
      });
    }
    $('quota-refresh')?.addEventListener('click', () => {
      showError(null);
      return updateQuota('/api/quota/refresh', {}, '额度刷新已结束，请按各来源时间查看结果。', $('quota-refresh'));
    });
    $('quota-add')?.addEventListener('click', () => {
      const disclosure = $('quota-sources-disclosure');
      if (disclosure) disclosure.open = true;
      if ($('quota-source-form')) $('quota-source-editor').replaceChildren();
      else renderSourceEditor();
    });
  }

  function mount(options) {
    request = options.request; notify = options.notify || (() => {});
    if (!$('usage-root')) return { show() {}, reload: async () => {}, reset() {} };
    template(); bind();
    return {
      show(filter = null) {
        const filterChanged = Boolean(filter?.connectionId && state.filters.connectionId !== filter.connectionId);
        if (filterChanged) {
          state.filters.connectionId = filter.connectionId;
          state.result = null;
        }
        if (filterChanged || (!state.result && !state.loading)) void loadUsage();
        const revision = options.revision?.();
        if ((!state.quota && !state.quotaLoading) || revision !== state.quotaRevision) {
          state.quotaRevision = revision;
          void loadQuota();
        }
      },
      reload,
      reset() {
        clearFilterTimer();
        session++;
        cancelUsageRead();
        cancelQuotaRead();
        for (const id of ['quota-refresh', 'usage-clear', 'usage-export']) {
          const button = $(id);
          if (button) button.disabled = false;
        }
        state.result = null;
        state.quota = null;
        state.dirtyRequests = false;
        state.filters = {};
        clearConfirmClose();
        showError(null);
        for (const name of Object.keys(filterViews)) {
          const el = $('usage-filter-' + filterViews[name].id);
          if (el?.dataset) delete el.dataset.optionsSig;
        }
        if ($('usage-model-options')?.dataset) delete $('usage-model-options').dataset.optionsSig;
        renderFilters();
        for (const id of ['usage-stat-input', 'usage-stat-output', 'usage-stat-total', 'usage-stat-cache-read', 'usage-stat-cache-write', 'usage-stat-requests', 'usage-stat-errors', 'usage-stat-speed', 'usage-stat-ttft']) text(id, '—');
        text('usage-stat-observed', '暂未获取到实际用量统计');
        text('usage-stat-speed-samples', '完成网关对话后自动统计');
        text('usage-stat-cost', '未提供');
        text('usage-coverage', '统计经本机网关与 Kimi Work 本地记录的用量；接入前历史不会补算。');
        clearBucket();
        const chart = $('usage-chart-body');
        if (chart) {
          if (chart.dataset) delete chart.dataset.chartSig;
          const note = document.createElement('p');
          note.className = 'usage-chart__empty';
          note.textContent = '用量数据尚未读取。';
          chart.replaceChildren(note);
        }
        const records = $('usage-records-body');
        if (records) {
          if (records.dataset) delete records.dataset.recordsSig;
          records.replaceChildren();
        }
        hide('usage-records-empty', false);
        text('usage-records-empty', '用量数据尚未读取。');
        text('usage-records-limit', '');
        const quota = $('quota-list');
        if (quota) {
          if (quota.dataset) delete quota.dataset.quotaSig;
          quota.replaceChildren();
        }
        hide('quota-empty', false);
        text('quota-empty', '额度来源尚未读取。这不表示余额为 0。');
        const sources = $('quota-source-list');
        if (sources) sources.replaceChildren();
        const editor = $('quota-source-editor');
        if (editor) editor.replaceChildren();
      },
    };
  }

  globalThis.KimiWorkUsage = { mount };
})();
