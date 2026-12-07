/* 统一状态同步引擎：Bearer SSE (GET /api/events) + 条件 ETag/304 + 后台零流量 + 平滑降级轮询。
   严禁使用原生 EventSource 或把密钥放进 URL query，所有连接均经 fetch + Authorization 头鉴权。 */

const EVENTS_PATH = '/api/events';
const IDLE_FALLBACK_MS = 15_000;
const ACTIVE_FALLBACK_MS = 2_000;
const HIDDEN_GRACE_MS = 3_000;
const RECONNECT_DELAYS_MS = [1000, 2000, 4000, 8000, 15000];
const SSE_RETRY_AFTER_503_MS = 60_000;

/* 纯 SSE 流式帧解析器：支持分片 UTF-8、\r\n / \n 换行、id / event / data 与注释心跳行。 */
function createSSEParser(onEvent) {
  let buffer = '';
  let eventName = 'message';
  let eventId = '';
  let dataLines = [];

  function dispatch() {
    if (!dataLines.length && eventName === 'message' && !eventId) return;
    const rawData = dataLines.join('\n');
    const name = eventName || 'message';
    const id = eventId;
    eventName = 'message';
    eventId = '';
    dataLines = [];
    if (!rawData && name === 'message') return;
    let parsed = null;
    if (rawData) {
      try {
        parsed = JSON.parse(rawData);
      } catch {
        parsed = null;
      }
    }
    onEvent({ event: name, id, data: parsed, raw: rawData });
  }

  return {
    feed(chunk) {
      if (!chunk) return;
      buffer += String(chunk).replace(/\r\n/g, '\n').replace(/\r/g, '\n');
      let nl = buffer.indexOf('\n');
      while (nl !== -1) {
        const line = buffer.slice(0, nl);
        buffer = buffer.slice(nl + 1);
        if (line === '') {
          dispatch();
        } else if (line.startsWith(':')) {
          /* 保活注释帧（如 : ping），刷新活跃度不触发事件。 */
        } else {
          const colon = line.indexOf(':');
          const field = colon === -1 ? line : line.slice(0, colon);
          let value = colon === -1 ? '' : line.slice(colon + 1);
          if (value.startsWith(' ')) value = value.slice(1);
          if (field === 'event') eventName = value || 'message';
          else if (field === 'id') eventId = value;
          else if (field === 'data') dataLines.push(value);
        }
        nl = buffer.indexOf('\n');
      }
    },
    flush() {
      if (buffer) {
        const tail = buffer;
        buffer = '';
        if (!tail.startsWith(':') && tail.startsWith('data:')) {
          let value = tail.slice(5);
          if (value.startsWith(' ')) value = value.slice(1);
          dataLines.push(value);
        }
      }
      dispatch();
    },
  };
}

function createStateSync(options = {}) {
  const {
    getKey,
    getEtag,
    isEditingBusy = () => false,
    loadState,
    onEvent = null,
    onAuthFailure = () => {},
    fetchImpl = () => (typeof fetch === 'function' ? fetch : null),
    eventsPath = EVENTS_PATH,
    idlePollMs = IDLE_FALLBACK_MS,
    activePollMs = ACTIVE_FALLBACK_MS,
    hiddenGraceMs = HIDDEN_GRACE_MS,
  } = options;

  let running = false;
  let mode = 'idle'; // 'idle' | 'sse' | 'fallback' | 'paused'
  let busyMode = false;
  let sseDisabledUntil = 0;
  let ssePermanentFallback = false;
  let lastEventId = '';
  let reconnectAttempt = 0;
  let sseController = null;
  let reconnectTimer = null;
  let fallbackTimer = null;
  let hiddenTimer = null;
  let pendingRefresh = false;
  let refreshing = false;
  let runEpoch = 0;
  const listeners = new Set();

  function clearTimers() {
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    if (fallbackTimer !== null) {
      clearTimeout(fallbackTimer);
      fallbackTimer = null;
    }
    if (hiddenTimer !== null) {
      clearTimeout(hiddenTimer);
      hiddenTimer = null;
    }
  }

  function abortSSE() {
    if (sseController) {
      try { sseController.abort(); } catch { /* ignore */ }
      sseController = null;
    }
  }

  function isHidden() {
    return typeof document !== 'undefined' && document && document.hidden === true;
  }

  async function triggerRefresh() {
    if (!running || !getKey()) return;
    if (isEditingBusy()) {
      pendingRefresh = true;
      return;
    }
    if (refreshing) {
      pendingRefresh = true;
      return;
    }
    pendingRefresh = false;
    refreshing = true;
    try {
      await loadState({ silent: true });
    } catch {
      /* 错误状态由 loadState 统一呈现 */
    } finally {
      refreshing = false;
      if (pendingRefresh && running && !isHidden() && !isEditingBusy()) {
        pendingRefresh = false;
        void triggerRefresh();
      }
    }
  }

  function handleSSEEvent(frame) {
    if (!running) return;
    if (frame.id) lastEventId = frame.id;
    const type = frame.event;
    if (typeof onEvent === 'function') {
      try { onEvent(frame); } catch { /* ignore */ }
    }
    if (type !== 'hello' && type !== 'state' && type !== 'change' && type !== 'operation' && type !== 'usage') return;
    if (type === 'usage') return;
    const payload = frame.data && typeof frame.data === 'object' ? frame.data : {};
    const remoteEtag = typeof payload.etag === 'string' ? payload.etag : '';
    const localEtag = typeof getEtag === 'function' ? (getEtag() || '') : '';
    if (remoteEtag && localEtag && remoteEtag === localEtag) return;
    if (isEditingBusy()) {
      pendingRefresh = true;
      return;
    }
    void triggerRefresh();
  }

  function scheduleFallbackTick() {
    if (!running || isHidden()) return;
    if (fallbackTimer !== null) {
      clearTimeout(fallbackTimer);
      fallbackTimer = null;
    }
    const delay = busyMode ? activePollMs : idlePollMs;
    const epoch = runEpoch;
    fallbackTimer = setTimeout(async () => {
      fallbackTimer = null;
      if (!running || epoch !== runEpoch || isHidden()) return;
      if (!ssePermanentFallback && sseDisabledUntil > 0 && Date.now() >= sseDisabledUntil) {
        sseDisabledUntil = 0;
        void connectSSE(epoch);
        return;
      }
      await triggerRefresh();
      if (running && epoch === runEpoch && mode === 'fallback' && !isHidden()) {
        scheduleFallbackTick();
      }
    }, delay);
  }

  function enterFallback({ permanent = false, retryAfterMs = 0 } = {}) {
    abortSSE();
    if (permanent) ssePermanentFallback = true;
    else if (retryAfterMs > 0) sseDisabledUntil = Date.now() + retryAfterMs;
    mode = 'fallback';
    scheduleFallbackTick();
  }

  function scheduleReconnect(epoch) {
    if (!running || epoch !== runEpoch || isHidden()) return;
    if (reconnectTimer !== null) clearTimeout(reconnectTimer);
    const delay = RECONNECT_DELAYS_MS[Math.min(reconnectAttempt, RECONNECT_DELAYS_MS.length - 1)];
    reconnectAttempt += 1;
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      if (!running || epoch !== runEpoch || isHidden()) return;
      void connectSSE(epoch);
    }, delay);
  }

  async function connectSSE(epoch) {
    if (!running || epoch !== runEpoch || isHidden()) return;
    const key = getKey();
    const doFetch = fetchImpl();
    if (!key || typeof doFetch !== 'function') {
      enterFallback({ permanent: true });
      return;
    }
    abortSSE();
    const controller = typeof AbortController === 'function' ? new AbortController() : null;
    sseController = controller;
    mode = 'sse';

    const headers = {
      Authorization: 'Bearer ' + key,
      Accept: 'text/event-stream',
    };
    if (lastEventId) headers['Last-Event-ID'] = lastEventId;

    let res = null;
    try {
      res = await doFetch(eventsPath, {
        method: 'GET',
        headers,
        cache: 'no-store',
        ...(controller ? { signal: controller.signal } : {}),
      });
    } catch (error) {
      if (!running || epoch !== runEpoch || controller?.signal?.aborted) return;
      if (sseController === controller) sseController = null;
      /* 网络失败或测试环境不支持流式连接时，按退避重连并在期间降级条件轮询。 */
      if (reconnectAttempt >= 2) {
        enterFallback({ retryAfterMs: SSE_RETRY_AFTER_503_MS });
      } else {
        scheduleReconnect(epoch);
      }
      return;
    }

    if (!running || epoch !== runEpoch || controller?.signal?.aborted) return;
    if (!res) {
      enterFallback({ permanent: true });
      return;
    }
    if (res.status === 401 || res.status === 403) {
      stop();
      onAuthFailure(res.status === 403 ? 'origin_refused' : 'unauthorized');
      return;
    }
    if (res.status === 404 || res.status === 405 || res.status === 501) {
      enterFallback({ permanent: true });
      return;
    }
    if (res.status === 503 || !res.ok) {
      enterFallback({ retryAfterMs: SSE_RETRY_AFTER_503_MS });
      return;
    }
    if (!res.body || typeof res.body.getReader !== 'function') {
      enterFallback({ permanent: true });
      return;
    }

    reconnectAttempt = 0;
    const reader = res.body.getReader();
    const decoder = typeof TextDecoder === 'function' ? new TextDecoder('utf-8') : null;
    const parser = createSSEParser(handleSSEEvent);

    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (!running || epoch !== runEpoch || controller?.signal?.aborted) break;
        if (done) break;
        const text = typeof value === 'string'
          ? value
          : (decoder ? decoder.decode(value, { stream: true }) : String(value || ''));
        parser.feed(text);
      }
      parser.flush();
    } catch {
      /* 流中止或网络断开，交由下方重连 */
    } finally {
      try { reader.releaseLock(); } catch { /* ignore */ }
      if (sseController === controller) sseController = null;
    }

    if (running && epoch === runEpoch && !isHidden()) {
      scheduleReconnect(epoch);
    }
  }

  function start() {
    if (!getKey()) return;
    stop();
    running = true;
    runEpoch += 1;
    reconnectAttempt = 0;
    if (isHidden()) {
      mode = 'paused';
      return;
    }
    if (ssePermanentFallback || (sseDisabledUntil > 0 && Date.now() < sseDisabledUntil)) {
      enterFallback();
      return;
    }
    void connectSSE(runEpoch);
  }

  function stop() {
    running = false;
    runEpoch += 1;
    mode = 'idle';
    pendingRefresh = false;
    clearTimers();
    abortSSE();
  }

  function setBusyMode(active) {
    const next = Boolean(active);
    if (busyMode === next) return;
    busyMode = next;
    if (running && mode === 'fallback' && !isHidden()) {
      scheduleFallbackTick();
    }
  }

  function flushPendingRefresh() {
    if (!pendingRefresh || !running || isHidden() || isEditingBusy()) return false;
    pendingRefresh = false;
    void triggerRefresh();
    return true;
  }

  function onVisibilityChange(hidden = isHidden()) {
    if (!running) return;
    if (hidden) {
      if (hiddenTimer !== null) return;
      const epoch = runEpoch;
      hiddenTimer = setTimeout(() => {
        hiddenTimer = null;
        if (!running || epoch !== runEpoch || !isHidden()) return;
        mode = 'paused';
        clearTimers();
        abortSSE();
      }, hiddenGraceMs);
      return;
    }
    if (hiddenTimer !== null) {
      clearTimeout(hiddenTimer);
      hiddenTimer = null;
    }
    void triggerRefresh();
    if (mode === 'paused' || (!sseController && fallbackTimer === null)) {
      runEpoch += 1;
      if (ssePermanentFallback || (sseDisabledUntil > 0 && Date.now() < sseDisabledUntil)) {
        enterFallback();
      } else {
        void connectSSE(runEpoch);
      }
    }
  }

  function notifySnapshot(data) {
    for (const fn of [...listeners]) {
      try { fn(data); } catch { /* ignore */ }
    }
  }

  function subscribe(fn) {
    if (typeof fn !== 'function') return () => {};
    listeners.add(fn);
    return () => listeners.delete(fn);
  }

  function resetCapabilities() {
    ssePermanentFallback = false;
    sseDisabledUntil = 0;
    lastEventId = '';
    reconnectAttempt = 0;
  }

  return {
    start,
    stop,
    setBusyMode,
    flushPendingRefresh,
    onVisibilityChange,
    notifySnapshot,
    subscribe,
    resetCapabilities,
    getMode: () => mode,
    isRunning: () => running,
    hasPendingRefresh: () => pendingRefresh,
  };
}

export {
  ACTIVE_FALLBACK_MS,
  EVENTS_PATH,
  HIDDEN_GRACE_MS,
  IDLE_FALLBACK_MS,
  createSSEParser,
  createStateSync,
};
