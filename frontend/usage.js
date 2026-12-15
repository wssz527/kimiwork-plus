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
    deepseek: { name: 'DeepSeek 余额', url: 'https://api.deepseek.com/user/balance', path: 'balance_infos.0.total_balance', unit: 'CNY' },
    'moonshot-cn': { name: 'Moonshot 国内余额', url: 'https://api.moonshot.cn/v1/users/me/balance', path: 'data.available_balance', unit: 'CNY' },
    'moonshot-global': { name: 'Moonshot 国际余额', url: 'https://api.moonshot.ai/v1/users/me/balance', path: 'data.available_balance', unit: 'USD' },
  };
  const time = value => {
    const date = new Date(value);
    return Number.isFinite(date.getTime()) ? new Intl.DateTimeFormat('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' }).format(date) : '未知';
  };
  const kindNames = { subscription_window: '订阅配额', coding_plan: 'Coding Plan', api_balance: 'API 余额', gateway_limit: '外部网关额度' };
  const quotaReason = code => ({
    credential_missing: '未填写 API Key', auth_rejected: '认证失败或已过期', rate_limited: '服务方限制了查询频率',
    upstream_error: '服务方查询失败', network_error: '网络连接失败', timeout: '查询超时',
    invalid_response: '返回格式与官方余额接口不符', value_missing: '返回结果中缺少对应的余额数值',
    response_too_large: '返回内容超过允许大小', blocked_target: '目标地址已被安全规则拒绝',
    insecure_endpoint: '远程地址必须使用 HTTPS', duplicate_source: '这个来源已存在，请先删除旧来源或更换名称',
    invalid_path: '请填写有效的 JSON 数值路径', invalid_window: '额度周期说明不能超过 40 个字符',
    inference_endpoint: '这是模型推理地址，请填写余额查询地址', unsupported_source: '当前来源暂不支持自动查询',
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
          <p class="hint quota-empty-hint" id="quota-empty">暂未接入第三方余额来源；支持官方只读余额接口的服务商（如 DeepSeek、Moonshot）添加后可一键启用。</p>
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

  async function refreshExternalQuota() {
    const origin = session;
    try {
      const quota = await request('/api/quota/refresh', { method: 'POST', body: {} });
      if (origin !== session) return;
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
    if (active === 'quotas' && !state.quota && !state.quotaLoading) void loadQuota();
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
      const adapter = BALANCE_PRESETS[conn.providerPresetId] ? conn.providerPresetId : '';
      if (!adapter) continue;
      candidates.push({ connection: conn, adapter, preset: BALANCE_PRESETS[adapter] });
    }
    return candidates;
  }

  async function quickEnableBalanceSource(candidate, button) {
    const origin = session;
    button.disabled = true;
    showError(null);
    try {
      const connId = candidate.connection.id;
      const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(connId));
      if (origin !== session) return;
      const sourceId = candidate.adapter + '-' + Array.from(new Uint8Array(bytes), v => v.toString(16).padStart(2, '0')).join('').slice(0, 12);
      const source = {
        adapter: candidate.adapter,
        sourceId,
        sourceName: candidate.connection.name ? candidate.connection.name + ' 余额' : candidate.preset.name,
        kind: 'api_balance',
        endpoint: candidate.preset.url,
        method: 'GET',
        valuePath: candidate.preset.path,
        unit: candidate.preset.unit,
        auth: { type: 'bearer', connectionId: connId },
      };
      await request('/api/quota/sources', { method: 'POST', body: { action: 'upsert', source } });
      if (origin !== session) return;
      const quota = await request('/api/quota/refresh', { method: 'POST', body: { sourceIds: [sourceId] } });
      if (origin !== session) return;
      cancelQuotaRead();
      state.quota = quota;
      renderQuota();
      notify('已启用并查询「' + source.sourceName + '」。', 'ok');
    } catch (error) {
      if (origin === session) showError(error);
    } finally {
      if (origin === session) button.disabled = false;
    }
  }

  function renderQuickConnect(candidates) {
    const host = $('quota-quick-connect');
    if (!host) return;
    host.hidden = !candidates.length;
    host.replaceChildren();
    for (const item of candidates) {
      const row = document.createElement('div');
      row.className = 'quota-quick-row';
      const info = document.createElement('div');
      info.className = 'quota-quick-row__info';
      const title = document.createElement('strong');
      title.textContent = item.connection.name || item.connection.id;
      const note = document.createElement('small');
      note.textContent = '已检测到支持官方余额查询（' + item.preset.unit + '），可直接沿用已保存 API Key。';
      info.append(title, note);
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'btn btn--outline btn--sm';
      btn.textContent = '启用余额查询';
      btn.addEventListener('click', () => { void quickEnableBalanceSource(item, btn); });
      row.append(info, btn);
      host.append(row);
    }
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
      const identity = document.createElement('p'); identity.textContent = '账号：' + (record.accountRefMasked || '未确认'); main.append(identity);
      const value = document.createElement('div'); value.className = 'quota-row__value';
      value.textContent = amount(record.remaining) !== null ? fmtAmount(record.remaining) + ' ' + (record.unit || '') : amount(record.used) !== null ? '已用 ' + fmtAmount(record.used) + ' ' + (record.unit || '') : amount(record.limit) !== null ? '限额 ' + fmtAmount(record.limit) + ' ' + (record.unit || '') : record.status === 'unsupported' ? '不可查询' : '未提供';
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
            link.textContent = '打开官方额度页';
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
    hide('quota-empty', records.length > 0 || candidates.length > 0);
    hide('quota-refresh', !hasRefreshableSources());
    renderSources();
  }

  function renderSourceEditor() {
    const root = $('quota-source-editor');
    const presets = BALANCE_PRESETS;
    root.innerHTML = `<form class="usage-source-form" id="quota-source-form">
      <div class="band__head"><div><h3>添加官方余额数据来源</h3><p>这里只保存查询设置，直接沿用已有服务商的 API Key，页面不会显示或另存密钥；保存后不会自动查询。</p></div></div>
      <label class="field" for="quota-source-adapter"><span class="field__label">厂商适配</span><select id="quota-source-adapter"><option value="deepseek">DeepSeek 官方余额</option><option value="moonshot-cn">Moonshot 国内余额</option><option value="moonshot-global">Moonshot 国际余额</option></select><span class="field__hint">内置官方余额接口仅查询余额，不发起模型对话。</span></label>
      <label class="field" for="quota-source-name"><span class="field__label">显示名称</span><input id="quota-source-name" maxlength="80" required placeholder="例如：DeepSeek 余额"></label>
      <label class="field" for="quota-source-connection"><span class="field__label">直接使用已有服务商的 API Key</span><select id="quota-source-connection"></select><span class="field__hint">如果没有可选服务商，请先在「模型」页添加并保存服务商。</span></label>
      <details class="growth-disclosure" id="quota-adapter-details"><summary id="quota-adapter-summary">查看官方接口说明</summary><div class="growth-disclosure__body">
      <p class="note" id="quota-adapter-info"></p>
      </div></details>
      <p class="errors" id="quota-source-error" hidden></p><div class="action-line"><button class="btn btn--quiet" id="quota-source-cancel" type="button">取消</button><button class="btn btn--primary" type="submit">保存数据来源</button></div>
    </form>`;
    const connections = Array.isArray(state.quota?.connections) ? state.quota.connections : [];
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
      text('quota-adapter-info', `只读接口：GET ${preset.url} · 类型：API 余额 · 认证：沿用所选服务商的 API Key · 单位：${preset.unit}`);
    };
    $('quota-source-adapter').addEventListener('change', applyAdapter);
    applyAdapter();
    $('quota-source-cancel').addEventListener('click', () => root.replaceChildren());
    $('quota-source-form').addEventListener('submit', async event => {
      event.preventDefault();
      const error = $('quota-source-error'); error.hidden = true;
      const adapter = $('quota-source-adapter').value;
      const preset = presets[adapter] || presets.deepseek;
      const connectionId = select.disabled ? '' : select.value;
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
          kind: 'api_balance',
          endpoint: preset.url,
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
      const desc = document.createElement('p'); desc.textContent = (kindNames[source.kind] || '数据来源') + ' · ' + (source.accountRefMasked || source.providerId || '账号未识别'); row.append(desc);
      const stateText = document.createElement('p'); stateText.textContent = source.status === 'unsupported' || source.supported === false ? '暂不支持自动查询，不会通过对话请求估算。' : source.credentialSet === false || source.credentials === 'missing' ? '尚未填写 API Key，请先在「模型」页为该服务商填写并保存后重试。' : '支持手动刷新；切换页面不会自动发起查询。'; row.append(stateText);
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
        if (!state.quota && !state.quotaLoading) void loadQuota();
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
