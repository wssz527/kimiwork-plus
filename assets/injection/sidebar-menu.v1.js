// Kimi Work sidebar context-menu enhancement - CDP renderer payload.
//
// Mounts only in the top-level Work document (`kimi-agent.html`). When the user
// right-clicks a sidebar conversation item carrying `[data-conversation-key]`,
// watches for the official context menu popover to mount within 1.2s and
// appends two native-styled actions ("复制会话给其他 Agent", "复制原始路径（wire.jsonl）").
//
// Host protocol:
//   globalThis.__kwgSidebarMenu        controller ({ version, configure, stop, status })
//   globalThis.__kwgSidebarAction      CDP binding called with JSON action payload
//   globalThis.__kwgSidebarReceive     host reply receiver (id, payload)
//   globalThis.__kwgSidebarGeneration  injection generation stamped by host
//   globalThis.__kwgSidebarConfig      optional initial config ({ enabled })
(() => {
  'use strict';
  const VERSION = 1;
  const ENGINE = '__kwgSidebarMenu';
  const ATTR = 'data-kwg-sidebar';
  const STYLE_ID = 'kwg-sidebar-style';
  const TOAST_ID = 'kwg-sidebar-toast';
  const WORK_PROTOCOLS = ['file:', 'app:', 'kimi:'];
  const MENU_WINDOW_MS = 1200;
  const REPLY_TIMEOUT_MS = 8000;
  const TOAST_DURATION_MS = 1800;

  const MENU_SELECTORS = [
    '[data-testid="conversation-menu"]',
    '[data-reka-menu-content]',
    '[data-radix-menu-content]',
    '[role="menu"]',
    '.kui-dropdown-menu',
    '.kui-context-menu',
    '.kui-menu',
    '.kui-popover-content',
    '.kui-popover',
  ];
  const MENU_ROOT_SELECTOR = MENU_SELECTORS.join(', ');
  const MENU_CLASS_PATTERN = /(?:context[-_]?menu|dropdown[-_]?menu|popover[-_]?menu|kui[-_]?(?:menu|popover|dropdown))/i;
  const SUBMENU_TESTIDS = new Set(['conversation-move-targets']);
  const OFFICIAL_ITEM_SELECTORS = [
    '[data-testid="conversation-pin"]',
    '[data-testid="conversation-open-window"]',
    '[data-testid="conversation-rename"]',
    '[data-testid="conversation-archive"]',
    '[data-testid="conversation-delete"]',
  ];
  const OFFICIAL_ACTION_TEXT = /^(?:删除|重命名|置顶|取消置顶|收藏|取消收藏|归档|导出|在新窗口打开|Delete|Rename|Pin|Unpin|Archive)$/i;
  const SVG_NS = 'http://www.w3.org/2000/svg';

  const DEFAULT_SUCCESS_LABELS = {
    copy_agent_ref: '已复制会话给其他 Agent',
    copy_id: '已复制会话给其他 Agent',
    copy_path: '已复制原始路径（wire.jsonl）',
  };

  function surfaceOf(href) {
    let url;
    try { url = new URL(href); } catch { return 'other'; }
    if (WORK_PROTOCOLS.includes(url.protocol)) {
      return /\/kimi-agent\.html$/.test(url.pathname) ? 'work' : 'other';
    }
    return 'other';
  }

  function currentHref() {
    const location = globalThis.location;
    if (typeof location === 'string') return location;
    if (typeof location?.href !== 'string') return '';
    try { return new URL(location.href, location.href).href; } catch { return location.href; }
  }

  const TOP = (() => {
    try { return !globalThis.top || globalThis.top === globalThis; } catch { return false; }
  })();
  const HREF = currentHref();
  const SURFACE = HREF ? surfaceOf(HREF) : 'work';
  const GENERATION = Number.isInteger(globalThis.__kwgSidebarGeneration)
    ? globalThis.__kwgSidebarGeneration : 0;
  const doc = globalThis.document;

  let state = null;

  function statusReport(phase) {
    const out = { state: phase, version: VERSION, surface: SURFACE, top: TOP };
    if (state) out.injectedMenus = state.injectedMenus;
    return out;
  }

  function install(value) {
    try {
      Object.defineProperty(globalThis, ENGINE, { value, configurable: true, writable: true, enumerable: false });
    } catch {
      try { globalThis[ENGINE] = value; } catch {}
    }
    return value;
  }

  if (SURFACE !== 'work' || !TOP || !doc || typeof doc.createElement !== 'function' || !doc.body) {
    install({
      version: VERSION,
      configure: () => statusReport('inactive'),
      stop: () => statusReport('inactive'),
      status: () => statusReport('inactive'),
    });
    return statusReport('inactive');
  }

  function detach(node) {
    if (!node) return;
    if (node.parentNode && typeof node.parentNode.removeChild === 'function') node.parentNode.removeChild(node);
    else if (typeof node.remove === 'function') node.remove();
  }

  function cleanupDom() {
    const style = doc.getElementById ? doc.getElementById(STYLE_ID) : null;
    if (style) detach(style);
    const toast = doc.getElementById ? doc.getElementById(TOAST_ID) : null;
    if (toast) detach(toast);
    for (const node of doc.querySelectorAll?.(`[${ATTR}]`) || []) {
      detach(node);
    }
  }

  function retirePrevious() {
    const previous = globalThis[ENGINE];
    if (previous && typeof previous.stop === 'function') {
      try { previous.stop(); } catch {}
    }
    cleanupDom();
  }

  retirePrevious();

  function readEnabled(config) {
    if (config && typeof config === 'object' && typeof config.enabled === 'boolean') {
      return config.enabled;
    }
    return true;
  }

  state = {
    active: false,
    epoch: 0,
    enabled: readEnabled(globalThis.__kwgSidebarConfig),
    seq: 0,
    lastKey: '',
    lastAt: 0,
    injectedMenus: 0,
    observer: null,
    contextHandler: null,
    style: null,
    toastEl: null,
    toastTimer: 0,
    waiters: new Map(),
  };

  function nextId() {
    state.seq += 1;
    return `kwg-sb-${state.seq.toString(36)}-${Date.now().toString(36)}`;
  }

  function ensureStyles() {
    if (state.style && state.style.parentNode) return;
    const existing = doc.getElementById ? doc.getElementById(STYLE_ID) : null;
    if (existing) { state.style = existing; return; }
    const style = doc.createElement('style');
    style.id = STYLE_ID;
    style.setAttribute(ATTR, 'style');
    style.textContent = `
.kwg-sb-sep{height:1px;margin:6px 8px;background:var(--Separators-S1,var(--Borders-B1,rgba(128,128,128,.18)));pointer-events:none}
.kwg-sb-item{display:flex;align-items:center;gap:8px;width:100%;box-sizing:border-box;border:0;background:transparent;color:var(--Labels-Primary,inherit);font:400 14px/20px var(--Font-Family-Base,var(--font-ui,system-ui));text-align:left;padding:8px;border-radius:6px;cursor:pointer;white-space:nowrap;user-select:none;transition:background-color .12s ease}
.kwg-sb-item:hover{background:var(--Fills-F1,var(--Fills-F2,rgba(128,128,128,.12)))}
.kwg-sb-item:focus-visible{outline:2px solid var(--Labels-Primary,currentColor);outline-offset:-2px}
.kwg-sb-icon{display:inline-flex;align-items:center;justify-content:center;width:18px;height:20px;flex-shrink:0;color:var(--Labels-Primary,currentColor)}
.kwg-sb-icon svg{width:18px;height:18px;display:block;fill:none;stroke:currentColor;stroke-width:1.75;stroke-linecap:round;stroke-linejoin:round}
.kwg-sb-label{min-width:0;flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
#${TOAST_ID}{position:fixed;left:50%;bottom:24px;transform:translateX(-50%);z-index:2147483646;padding:7px 14px;border-radius:999px;font:12.5px/1.4 var(--Font-Family-Base,var(--font-ui,system-ui));color:var(--Labels-Primary,#1f2328);background:var(--Backgrounds-B1,var(--Bg-Primary,rgba(255,255,255,.94)));border:1px solid var(--Separators-S1,var(--Borders-B1,rgba(128,128,128,.22)));box-shadow:0 6px 20px rgba(0,0,0,.16);pointer-events:none;white-space:nowrap;max-width:80vw;overflow:hidden;text-overflow:ellipsis}
#${TOAST_ID}[data-state="error"]{color:var(--Labels-Danger,#b9433e)}
@media (prefers-color-scheme:dark){#${TOAST_ID}{color:var(--Labels-Primary,#f0f3f6);background:var(--Backgrounds-B1,var(--Bg-Primary,rgba(32,34,38,.95)))}}
`;
    (doc.head || doc.body).appendChild(style);
    state.style = style;
  }

  function showToast(text, isError = false) {
    if (!text || !doc.body) return;
    clearTimeout(state.toastTimer);
    state.toastTimer = 0;
    if (!state.toastEl || !state.toastEl.isConnected) {
      const existing = doc.getElementById ? doc.getElementById(TOAST_ID) : null;
      if (existing) detach(existing);
      const toast = doc.createElement('div');
      toast.id = TOAST_ID;
      toast.setAttribute(ATTR, 'toast');
      toast.setAttribute('role', 'status');
      toast.setAttribute('aria-live', 'polite');
      doc.body.appendChild(toast);
      state.toastEl = toast;
    }
    state.toastEl.textContent = String(text);
    if (isError) state.toastEl.setAttribute('data-state', 'error');
    else state.toastEl.removeAttribute?.('data-state');
    const epoch = state.epoch;
    state.toastTimer = setTimeout(() => {
      try {
        state.toastTimer = 0;
        if (state.epoch !== epoch) return;
        detach(state.toastEl);
        state.toastEl = null;
      } catch {}
    }, TOAST_DURATION_MS);
  }

  function errorLabel(code) {
    switch (code) {
      case 'conversation_not_found':
        return '未找到对应会话';
      case 'conversation_records_missing':
      case 'records_path_missing':
        return '该会话暂无记录文件';
      case 'sidebar_unavailable':
        return '网关未连接';
      case 'sidebar_timeout':
        return '操作超时，请重试';
      default:
        return '复制失败';
    }
  }

  const receive = (id, payload) => {
    try {
      if (typeof id !== 'string' || !id) return;
      let message = payload;
      if (typeof message === 'string') {
        try { message = JSON.parse(message); } catch { message = null; }
      }
      if (!message || typeof message !== 'object') return;
      if (message.id !== undefined && message.id !== id) return;
      const waiter = state.waiters.get(id);
      if (!waiter) return;
      state.waiters.delete(id);
      clearTimeout(waiter.timer);
      if (!state.active || waiter.epoch !== state.epoch) return;
      if (message.ok === false || (typeof message.error === 'string' && message.error)) {
        showToast(message.label || errorLabel(message.error), true);
        return;
      }
      const label = (typeof message.label === 'string' && message.label.trim())
        ? message.label.trim()
        : (DEFAULT_SUCCESS_LABELS[waiter.type] || '已复制');
      const text = typeof message.text === 'string' ? message.text : '';
      if (text && !message.copied) {
        const writer = globalThis.navigator?.clipboard?.writeText;
        if (typeof writer === 'function') {
          try {
            Promise.resolve(writer.call(globalThis.navigator.clipboard, text)).then(
              () => { if (state.active && waiter.epoch === state.epoch) showToast(label, false); },
              () => { if (state.active && waiter.epoch === state.epoch) showToast('剪贴板写入失败', true); },
            );
          } catch {
            showToast('剪贴板写入失败', true);
          }
        } else {
          showToast(label, false);
        }
      } else {
        showToast(label, false);
      }
    } catch {}
  };

  try {
    Object.defineProperty(globalThis, '__kwgSidebarReceive', {
      value: receive, configurable: true, writable: true, enumerable: false,
    });
  } catch {
    globalThis.__kwgSidebarReceive = receive;
  }

  function dispatchAction(type, conversationKey) {
    const binding = globalThis.__kwgSidebarAction;
    if (typeof binding !== 'function') {
      showToast(errorLabel('sidebar_unavailable'), true);
      return;
    }
    const id = nextId();
    const epoch = state.epoch;
    const timer = setTimeout(() => {
      if (state.waiters.delete(id) && state.active && state.epoch === epoch) {
        showToast(errorLabel('sidebar_timeout'), true);
      }
    }, REPLY_TIMEOUT_MS);
    state.waiters.set(id, { type, epoch, timer });
    try {
      binding(JSON.stringify({ type, id, generation: GENERATION, conversationKey }));
    } catch {
      clearTimeout(timer);
      state.waiters.delete(id);
      showToast(errorLabel('sidebar_unavailable'), true);
    }
  }

  function elementOf(node) {
    if (!node) return null;
    if (node.nodeType === 1) return node;
    if (node.parentElement && node.parentElement.nodeType === 1) return node.parentElement;
    if (node.parentNode && node.parentNode.nodeType === 1) return node.parentNode;
    return null;
  }

  function isOwnNode(node) {
    if (!node || node.nodeType !== 1) return false;
    return Boolean(node.getAttribute?.(ATTR) || node.closest?.(`[${ATTR}]`));
  }

  function matchesMenuNode(el) {
    if (!el || el.nodeType !== 1 || isOwnNode(el)) return false;
    if (typeof el.matches === 'function') {
      for (const selector of MENU_SELECTORS) {
        try { if (el.matches(selector)) return true; } catch {}
      }
    }
    const cls = typeof el.className === 'string' ? el.className : '';
    if (cls && MENU_CLASS_PATTERN.test(cls)) return true;
    return false;
  }

  function isSubmenuRoot(el) {
    if (!el || el.nodeType !== 1) return false;
    const tid = el.getAttribute?.('data-testid');
    return Boolean(tid && SUBMENU_TESTIDS.has(tid));
  }

  function hasOfficialAction(root) {
    if (!root || typeof root.querySelector !== 'function') return false;
    for (const sel of OFFICIAL_ITEM_SELECTORS) {
      try { if (root.querySelector(sel)) return true; } catch {}
    }
    if (root.getAttribute?.('data-testid') === 'conversation-menu' && root.querySelector('[role="menuitem"]')) {
      return true;
    }
    const candidates = root.querySelectorAll?.('[role="menuitem"], button, li') || [];
    for (const item of candidates) {
      if (!item || isOwnNode(item)) continue;
      const text = (item.textContent || '').trim();
      if (text && text.length <= 24 && OFFICIAL_ACTION_TEXT.test(text)) return true;
    }
    return false;
  }

  function findMenuRoot(root) {
    const el = elementOf(root);
    if (!el || isOwnNode(el) || el === doc.body || el === doc.documentElement) return null;

    // Always resolve upward to an enclosing menu root first so a child mutation
    // inside Kimi's MenuScrollRegion / ScrollArea can never be treated as a
    // second independent menu container.
    const enclosing = typeof el.closest === 'function' ? el.closest(MENU_ROOT_SELECTOR) : null;
    if (enclosing && !isOwnNode(enclosing)) {
      return isSubmenuRoot(enclosing) ? null : enclosing;
    }

    if (matchesMenuNode(el)) return isSubmenuRoot(el) ? null : el;
    if (typeof el.querySelector === 'function') {
      for (const selector of MENU_SELECTORS) {
        try {
          const found = el.querySelector(selector);
          if (found && !isOwnNode(found) && !isSubmenuRoot(found)) return found;
        } catch {}
      }
    }
    if (typeof el.querySelectorAll === 'function') {
      const candidates = el.querySelectorAll('[role="menuitem"], button, li, div') || [];
      for (const item of candidates) {
        if (!item || isOwnNode(item)) continue;
        const text = (item.textContent || '').trim();
        if (text && text.length <= 24 && OFFICIAL_ACTION_TEXT.test(text)) {
          const actionEl = item.closest?.('[role="menuitem"], button, li') || item;
          const parent = actionEl.parentElement;
          if (parent && parent !== doc.body && parent !== doc.documentElement) {
            const parentMenu = parent.closest?.(MENU_ROOT_SELECTOR);
            const resolved = (parentMenu && !isOwnNode(parentMenu)) ? parentMenu : parent;
            return isSubmenuRoot(resolved) ? null : resolved;
          }
        }
      }
    }
    return null;
  }

  function resolveItemList(menuRoot) {
    if (!menuRoot) return null;
    // Place our actions inside the same list container as the official menu
    // items (e.g. inside Kimi's MenuScrollRegion `.p-2` wrapper) so padding,
    // scroll behavior, and dividers match natively.
    const existingItem = menuRoot.querySelector?.('[data-testid="conversation-delete"]')
      || menuRoot.querySelector?.('[data-testid="conversation-pin"]')
      || menuRoot.querySelector?.('[role="menuitem"]');
    if (existingItem && !isOwnNode(existingItem)) {
      const list = existingItem.parentElement;
      if (list && list !== doc.body && list !== doc.documentElement) {
        return list;
      }
    }
    return menuRoot;
  }

  function makeIcon(actionType) {
    if (typeof doc.createElementNS !== 'function') return null;
    const wrap = doc.createElement('span');
    wrap.className = 'kwg-sb-icon';
    wrap.setAttribute('aria-hidden', 'true');
    const svg = doc.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('width', '18');
    svg.setAttribute('height', '18');
    const add = (tag, attrs) => {
      const node = doc.createElementNS(SVG_NS, tag);
      for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
      svg.appendChild(node);
    };
    if (actionType === 'copy_agent_ref' || actionType === 'copy_id') {
      add('rect', { x: '9', y: '9', width: '11', height: '11', rx: '2' });
      add('path', { d: 'M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1' });
    } else {
      add('path', { d: 'M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z' });
      add('path', { d: 'M14 2v6h6' });
      add('path', { d: 'M9 13h6' });
      add('path', { d: 'M9 17h4' });
    }
    wrap.appendChild(svg);
    return wrap;
  }

  function dismissMenu() {
    try {
      if (typeof globalThis.KeyboardEvent === 'function' && typeof doc.dispatchEvent === 'function') {
        doc.dispatchEvent(new globalThis.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
      }
    } catch {}
  }

  function injectMenuItems(menuRoot, conversationKey) {
    if (!menuRoot || !conversationKey || isSubmenuRoot(menuRoot)) return false;
    if (!hasOfficialAction(menuRoot)) return false;
    // Dedupe across the entire menuRoot subtree (never just an inner child).
    if (menuRoot.querySelector?.(`[${ATTR}="1"]`)) return false;

    const targetList = resolveItemList(menuRoot);
    if (!targetList) return false;

    const sep = doc.createElement('div');
    sep.className = 'kwg-sb-sep';
    sep.setAttribute('role', 'separator');
    sep.setAttribute(ATTR, '1');

    const makeItem = (actionType, label) => {
      const btn = doc.createElement('button');
      btn.type = 'button';
      btn.className = 'kwg-sb-item';
      btn.setAttribute('role', 'menuitem');
      btn.setAttribute(ATTR, '1');
      btn.setAttribute('data-kwg-action', actionType);
      const icon = makeIcon(actionType);
      if (icon) btn.appendChild(icon);
      const labelEl = doc.createElement('span');
      labelEl.className = 'kwg-sb-label';
      labelEl.textContent = label;
      btn.appendChild(labelEl);
      btn.addEventListener('click', (event) => {
        try {
          if (event?.preventDefault) event.preventDefault();
          if (event?.stopPropagation) event.stopPropagation();
          dispatchAction(actionType, conversationKey);
          dismissMenu();
        } catch {}
      });
      return btn;
    };

    const copyRefBtn = makeItem('copy_agent_ref', '复制会话给其他 Agent');
    const copyPathBtn = makeItem('copy_path', '复制原始路径（wire.jsonl）');
    const fadeBottom = targetList.querySelector?.('.kui-menu-scrollfade-bottom');
    const anchor = (fadeBottom && fadeBottom.parentNode === targetList) ? fadeBottom : null;
    if (anchor && typeof targetList.insertBefore === 'function') {
      targetList.insertBefore(sep, anchor);
      targetList.insertBefore(copyRefBtn, anchor);
      targetList.insertBefore(copyPathBtn, anchor);
    } else {
      targetList.append(sep, copyRefBtn, copyPathBtn);
    }
    state.injectedMenus += 1;
    return true;
  }

  function onContextMenu(event) {
    try {
      if (!state.active) return;
      const target = elementOf(event?.target);
      const item = target?.closest?.('[data-conversation-key]');
      const key = item && typeof item.getAttribute === 'function'
        ? String(item.getAttribute('data-conversation-key') || '').trim()
        : '';
      if (key) {
        state.lastKey = key;
        state.lastAt = Date.now();
      } else {
        state.lastKey = '';
        state.lastAt = 0;
      }
    } catch {}
  }

  function onMutations(records) {
    try {
      if (!state.active || !state.lastKey || !records || !records.length) return;
      if (Date.now() - state.lastAt > MENU_WINDOW_MS) {
        state.lastKey = '';
        state.lastAt = 0;
        return;
      }
      const key = state.lastKey;
      for (let i = 0; i < records.length; i += 1) {
        const record = records[i];
        if (record?.type !== 'childList' || !record.addedNodes?.length) continue;
        for (let j = 0; j < record.addedNodes.length; j += 1) {
          const menuRoot = findMenuRoot(record.addedNodes[j]);
          if (menuRoot && injectMenuItems(menuRoot, key)) {
            // One right-click augments at most one conversation context menu;
            // consuming lastKey immediately also prevents follow-up submenus
            // (e.g. "移至项目") or late DOM patches from receiving a second copy.
            state.lastKey = '';
            state.lastAt = 0;
            return;
          }
        }
      }
    } catch {}
  }

  function start() {
    if (state.active || !doc.body) return;
    state.active = true;
    state.epoch += 1;
    ensureStyles();
    if (!state.contextHandler && typeof doc.addEventListener === 'function') {
      state.contextHandler = onContextMenu;
      doc.addEventListener('contextmenu', state.contextHandler, true);
    }
    if (!state.observer && typeof globalThis.MutationObserver === 'function') {
      state.observer = new globalThis.MutationObserver(onMutations);
      state.observer.observe(doc.body, { childList: true, subtree: true });
    }
  }

  function teardown() {
    state.active = false;
    state.epoch += 1;
    state.lastKey = '';
    state.lastAt = 0;
    if (state.observer) {
      try { state.observer.disconnect(); } catch {}
      state.observer = null;
    }
    if (state.contextHandler && typeof doc.removeEventListener === 'function') {
      try { doc.removeEventListener('contextmenu', state.contextHandler, true); } catch {}
      state.contextHandler = null;
    }
    for (const waiter of state.waiters.values()) {
      clearTimeout(waiter.timer);
    }
    state.waiters.clear();
    clearTimeout(state.toastTimer);
    state.toastTimer = 0;
    state.toastEl = null;
    state.style = null;
    cleanupDom();
  }

  function configure(config) {
    const enabled = readEnabled(config);
    state.enabled = enabled;
    if (enabled) start();
    else teardown();
    return statusReport(state.active ? 'active' : 'inactive');
  }

  function stop() {
    state.enabled = false;
    teardown();
    return statusReport('inactive');
  }

  function status() {
    return statusReport(state.active ? 'active' : 'inactive');
  }

  install({ version: VERSION, configure, stop, status });
  if (state.enabled) start();
  return statusReport(state.active ? 'active' : 'inactive');
})();
