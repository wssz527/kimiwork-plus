// Work prediction hook. The host checks renderer/preload/kernel contracts and the completed turn on disk.
// Only Work's Composer handles accepting a hint and editing/sending its text.
(() => {
  'use strict';
  globalThis.__kwgPrediction?.retirePrevious();
  const generation = globalThis.__kwgPredictionGeneration;
  let api, subscription, probing = false;
  const listeners = new AbortController();
  const completed = new Set();
  let state = 'unknown', retired = false, unsubscribe, current, serial = 0, probe = 0;
  const valid = value => typeof value === 'string' && value.trim().length > 0;
  const live = () => !retired && state !== 'official' && globalThis.__kwgPredictionGeneration === generation;

  function send(action, fields) {
    try {
      globalThis.__kwgPredictionAction(JSON.stringify({ generation, action, ...fields }));
      return true;
    } catch { return false; }
  }

  // Vue normalizes even absent props on the child. The parent vnode retains
  // the actual bindings, including an official hint identical to our own.
  const binding = i => i.vnode.props || {};
  const hintKey = i => ['promptSuggestion', 'prompt-suggestion'].find(k => k in binding(i));
  function clear() {
    const ticket = current;
    current = null;
    if (!ticket) return;
    observer.disconnect();
    ticket.unwatch?.();
    clearTimeout(ticket.timeout);
    if (ticket.sent) send('cancel', { id: ticket.id });
    const { i, text } = ticket;
    if (!text || i.isUnmounted) return;
    try {
      const p = i.props, parent = binding(i), field = hintKey(i);
      if (p.promptSuggestion === text) p.promptSuggestion = field ? parent[field] : ticket.previous;
      if (p.placeholder === text) p.placeholder = parent.placeholder ?? ticket.placeholder;
    } catch { /* The component was removed while the host was retiring. */ }
  }

  function disconnect() {
    ++probe;
    probing = false;
    subscription = null;
    clear();
    try { unsubscribe?.(); } catch { /* Preload is unloading. */ }
    unsubscribe = null;
  }
  function detach() {
    listeners.abort();
    disconnect();
  }
  function official() {
    if (!live()) return;
    state = 'official';
    detach();
    send('official');
  }
  function pause() {
    if (!live()) return;
    state = 'unknown';
    clear();
  }

  // Count visible main composers across all roots before matching the key.
  // A separate side chat, replay, or hidden tab is never an eligible target.
  function find() {
    if (document.visibilityState !== 'visible') return null;
    const matches = [], visited = new Set();
    function walk(node, view) {
      if (!node || visited.has(node)) return;
      visited.add(node);
      const i = node.component;
      if (i) {
        if (i.isUnmounted || i.isDeactivated) return;
        const name = i.type?.__name;
        if (name === 'SideChatPanel') return;
        if (name === 'ConversationView') view = i;
        if (name === 'Composer' && view && !view.props.replayOnly) {
          const p = i.props, key = p.conversationKey;
          if (p.surfaceActive === false || view.props.conversationKey !== key) return;
          const el = i.proxy?.$el;
          const root = el?.querySelectorAll ? el : i.vnode.el?.parentElement;
          for (const editor of root?.querySelectorAll('[contenteditable=true]') || []) {
            if (editor.isConnected && editor.getClientRects().length &&
                editor.checkVisibility?.({ visibilityProperty: true, opacityProperty: true }) !== false) {
              matches.push({ i, editor, key });
            }
          }
          return;
        }
        walk(i.subTree, view);
      }
      if (Array.isArray(node.children)) for (const child of node.children) walk(child, view);
      walk(node.suspense?.activeBranch, view);
    }
    for (const root of document.querySelectorAll('[data-v-app]')) walk(root._vnode);
    return matches.length === 1 ? matches[0] : null;
  }

  function available({ i, editor }) {
    const p = i.props;
    return 'promptSuggestion' in p && 'placeholder' in p && p.sessionReady === true &&
      !p.busy && !p.streaming && !p.disabled && p.interactionEnabled !== false && p.surfaceActive !== false &&
      !p.queuedCount && !p.queuePaused && !p.editingQueuedMessage && !p.compacting &&
      !p.forking && !p.sendBlocked && !p.sendHeld && !p.fullscreenExternalAnnotationCount &&
      i.exposed?.hasDraftContent?.() === false &&
      !editor.textContent.replace(/[\u200b\ufeff]/g, '') && !editor.querySelector('img,[contenteditable=false]');
  }

  // Presence matters even for an explicit false. Do not probe a prediction
  // method or inspect conversation text to infer whether Work supports it.
  const prediction = name => /predict|prompt[._-]?suggest|suggest[._-]?(?:next[._-]?)?prompt/i.test(name);
  function exposed(value) {
    return !!value && (Object.keys(value).some(prediction) ||
      [value.flags, value.settings, value.capabilities].some(v => v && Object.keys(v).some(prediction)) ||
      [value.features, value.nativeActions].some(v => Array.isArray(v) && v.some(prediction)));
  }
  function hasOfficialHint(i) {
    const hint = i.props.promptSuggestion;
    return exposed(binding(i)) || Object.keys(i.props).some(k => k !== 'promptSuggestion' && prediction(k)) ||
      (hint != null && !(current?.i === i && current.text === hint));
  }
  function inspect() {
    if (!live()) return false;
    try {
      if (api !== globalThis.kimiAgentAPI || typeof globalThis.__kwgPredictionAction !== 'function') {
        pause();
        return false;
      }
      const target = find();
      if (exposed(api) || (target && hasOfficialHint(target.i))) {
        official();
        return false;
      }
      if (current && (target?.i !== current.i || target.editor !== current.editor ||
          target.key !== current.key || !available(target) ||
          (current.text && (target.i.props.promptSuggestion !== current.text || target.i.props.placeholder !== current.text)))) {
        clear();
      }
      return true;
    } catch { pause(); return false; }
  }
  const observer = new MutationObserver(inspect);

  async function checkSupport() {
    const token = ++probe;
    probing = true;
    try {
      const status = await api.getStatus();
      if (token !== probe || !live()) return false;
      if (exposed(status)) official();
      else if (status?.state !== 'ready') pause();
      else {
        const caps = await api.rpc('capabilities.get');
        if (token !== probe || !live()) return false;
        if (exposed(caps)) official();
        else if (Array.isArray(caps?.features) && caps.features.every(valid) &&
                 caps.features.includes('conversations.message.complete') &&
                 caps.features.includes('conversations.getContextStatus')) state = 'active';
        else pause();
      }
    } catch { if (token === probe) pause(); }
    finally { if (token === probe) probing = false; }
    return token === probe && state === 'active' && live();
  }

  async function verify(ticket) {
    if (!inspect() || current !== ticket || !await checkSupport() || current !== ticket) return false;
    const ctx = await api.rpc('conversations.getContextStatus', { conversationKey: ticket.key });
    if (!inspect() || current !== ticket) return false;
    if (exposed(ctx)) { official(); return false; }
    if (ctx?.status !== 'active' || ctx.isSideChat || ctx.agentId !== 'main' || ctx.sessionKey !== 'agent:main:main' ||
        ctx.conversationKey !== ticket.key || !valid(ctx.kernelSessionId) || !valid(ctx.model) ||
        (ticket.sessionID && (ticket.sessionID !== ctx.kernelSessionId || ticket.model !== ctx.model))) {
      pause();
      return false;
    }
    ticket.sessionID = ctx.kernelSessionId;
    ticket.model = ctx.model;
    return true;
  }

  async function complete(e) {
    const key = e?.conversationKey, turn = e?.turnId;
    if (!valid(key) || !valid(turn) || e.origin !== 'client' || e.isSideChat ||
        e.message?.role !== 'assistant' || e.message.spontaneous) return;
    const mark = JSON.stringify([key, turn]);
    if (completed.has(mark)) return;
    completed.add(mark);
    if (completed.size > 128) completed.delete(completed.values().next().value);
    const target = find();
    if (target?.key !== key) return;
    clear();
    const ticket = current = { ...target, turn, id: `${generation}-${++serial}` };
    try {
      // Work releases streaming/busy in its own completion handler and Vue flush.
      await Promise.resolve();
      if (current !== ticket) return;
      await ticket.i.proxy?.$nextTick?.();
      if (current !== ticket) return;
      observer.observe(document.body, {
        childList: true, subtree: true, characterData: true,
        attributeFilter: ['class', 'style', 'hidden', 'contenteditable'],
      });
      // Busy state and attachment-only drafts can change without a DOM mutation.
      ticket.unwatch = ticket.i.proxy?.$watch?.(() => {
        try { return ticket.i.props.conversationKey === key && available(ticket) && !hasOfficialHint(ticket.i); }
        catch { return false; }
      }, inspect, { flush: 'post' });
      ticket.timeout = setTimeout(() => { if (current === ticket) clear(); }, 30000);
      if (!await verify(ticket) || current !== ticket) return;
      const { id, sessionID, model } = ticket;
      ticket.sent = send('predict', { id, key, sessionID, model });
      if (!ticket.sent) pause();
    } catch { if (current === ticket) pause(); }
  }

  async function deliver(id, suggestion) {
    const ticket = current;
    if (!live() || !ticket?.sent || ticket.id !== id) return false;
    ticket.sent = false;
    if (typeof suggestion !== 'string' || !suggestion) { clear(); return false; }
    try {
      if (!await verify(ticket) || current !== ticket) return false;
      clearTimeout(ticket.timeout);
      const p = ticket.i.props;
      ticket.previous = p.promptSuggestion;
      ticket.placeholder = p.placeholder;
      ticket.text = suggestion;
      p.promptSuggestion = suggestion;
      p.placeholder = suggestion;
      return true;
    } catch { if (current === ticket) pause(); return false; }
  }

  function onEvent(event) {
    if (!live() || !event) return;
    const { t, e, method } = event;
    if (prediction(t) || (t === 'ws.notification' && prediction(method))) return official();
    if (t === 'status' || t === 'user-profile' || t === 'credentials.synced' || method === 'capabilities.changed') {
      pause();
      completed.clear();
      void checkSupport();
    } else if (t === 'msg.complete') {
      // The preload translates conversations.message.complete into {t, e}.
      complete(e).catch(pause);
    } else if (current && (t === 'open-conversation' || t === 'new-task' || t === 'new-tab' ||
        (e?.conversationKey === current.key && ['msg.snapshot', 'msg.delta', 'msg.upsert', 'msg.error', 'msg.cancelled'].includes(t)))) {
      clear();
    }
  }

  function onEntry(event) {
    if (current?.editor.contains(event.target)) clear();
  }
  function sync() {
    if (!live()) return;
    try {
      if (api !== globalThis.kimiAgentAPI) {
        pause();
        disconnect();
        api = globalThis.kimiAgentAPI;
      }
      if (!inspect() || typeof api?.onEvent !== 'function') return;
      if (!unsubscribe) {
        const token = subscription = {};
        const off = api.onEvent(event => {
          if (subscription === token && api === globalThis.kimiAgentAPI) onEvent(event);
        });
        if (typeof off !== 'function') throw Error('subscription unavailable');
        if (!live() || subscription !== token) { off(); return; }
        unsubscribe = off;
      }
      if (state === 'unknown' && !current && !probing) void checkSupport();
    } catch { pause(); disconnect(); }
  }
  globalThis.__kwgPrediction = {
    status() {
      sync();
      if (retired) return null;
      if (live() && typeof globalThis.__kwgPredictionAction !== 'function') {
        disconnect();
        return null;
      }
      return { state, generation };
    },
    deliver,
    retirePrevious() {
      if (retired) return;
      retired = true;
      detach();
      if (globalThis.__kwgPrediction === this) delete globalThis.__kwgPrediction;
    },
  };
  try {
    if (!Number.isSafeInteger(generation) || (globalThis.top && globalThis.top !== globalThis) ||
        !/\/kimi-agent\.html$/.test(globalThis.location?.pathname)) { retired = true; return; }
    const options = { capture: true, signal: listeners.signal };
    for (const name of ['beforeinput', 'input', 'compositionstart', 'paste', 'drop']) {
      document.addEventListener(name, onEntry, options);
    }
    document.addEventListener('keydown', event => { if (event.key === 'Escape') onEntry(event); }, options);
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState !== 'visible') clear();
    }, options);
    sync();
  } catch { retired = true; detach(); }
})();
