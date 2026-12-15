/* 共享 UI 原语与轻量工具：DOM 助手、格式化、外链、下拉同步、分区签名与统一二次确认。
   所有函数均兼容无 DOM 环境（Node 静态链接与单测），不在此模块顶层访问 document。 */

function $(id) {
  if (typeof document === 'undefined' || !document || typeof document.getElementById !== 'function') return null;
  return document.getElementById(id);
}

function setText(node, value) {
  if (!node) return;
  const label = typeof node.querySelector === 'function' ? node.querySelector('.btn__label') : null;
  const target = label || node;
  const next = value === null || value === undefined ? '' : String(value);
  if (target.textContent !== next) target.textContent = next;
}

function setHidden(node, value) {
  if (!node) return;
  const next = Boolean(value);
  if (node.hidden !== next) node.hidden = next;
}

function setDot(node, tone) {
  if (!node || !node.dataset) return;
  const next = tone || 'neutral';
  if (node.dataset.tone !== next) node.dataset.tone = next;
}

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function iconUse(id) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('class', 'icon');
  svg.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS(ns, 'use');
  use.setAttribute('href', '#' + id);
  svg.append(use);
  return svg;
}

function isInputActive(node) {
  return Boolean(node && typeof document !== 'undefined' && document.activeElement === node);
}

/* 拦截中文/日韩输入法组合态下的回车键，防止拼音选词回车误触提交。 */
function isComposingEnter(event) {
  if (!event) return false;
  return Boolean(event.isComposing || event.keyCode === 229);
}

function syncSelectOptions(select, options, current) {
  if (!select) return;
  const list = Array.isArray(options) ? options : [];
  const nextValue = current === undefined || current === null ? '' : String(current);
  const sig = list.map((o) => `${o.value}\u001f${o.label}\u001f${o.disabled ? 1 : 0}`).join('\u001e');
  if (!select.dataset || select.dataset.optionsSignature !== sig) {
    if (select.dataset) select.dataset.optionsSignature = sig;
    select.replaceChildren(...list.map((option) => {
      const node = document.createElement('option');
      node.value = option.value;
      node.textContent = option.label;
      if (option.disabled) node.disabled = true;
      return node;
    }));
  }
  if (select.value !== nextValue) select.value = nextValue;
}

function renderErrorList(host, errors) {
  if (!host) return;
  const list = Array.isArray(errors) ? errors.filter(Boolean) : [];
  const sig = list.join('\u001e');
  if (host.dataset && host.dataset.errorSig === sig && host.hidden === (list.length === 0)) return;
  if (host.dataset) host.dataset.errorSig = sig;
  setHidden(host, list.length === 0);
  if (!list.length) {
    host.replaceChildren();
    return;
  }
  host.replaceChildren(...list.map((msg) => {
    const line = document.createElement('span');
    line.className = 'errors__line';
    line.textContent = msg;
    return line;
  }));
}

/* ---------- 格式化 ---------- */

function fmtCount(n) {
  return typeof n === 'number' && Number.isFinite(n) ? n.toLocaleString('zh-CN') : '—';
}

function fmtK(tokens) {
  if (!Number.isFinite(tokens) || tokens <= 0) return '—';
  if (tokens >= 1048576 && tokens % 1048576 === 0) return (tokens / 1048576) + 'M';
  if (tokens >= 1_000_000) {
    if (tokens % 1_000_000 === 0) return (tokens / 1_000_000) + 'M';
    return (tokens / 1_000_000).toFixed(1).replace(/\.0$/, '') + 'M';
  }
  if (tokens >= 1024 && tokens % 1024 === 0) return (tokens / 1024) + 'K';
  if (tokens >= 1000) {
    if (tokens % 1000 === 0) return (tokens / 1000) + 'K';
    return (tokens / 1000).toFixed(1).replace(/\.0$/, '') + 'K';
  }
  return String(tokens);
}

function fmtSpeed(tokPerSec) {
  if (typeof tokPerSec !== 'number' || !Number.isFinite(tokPerSec) || tokPerSec <= 0) return '—';
  return (tokPerSec >= 100 ? Math.round(tokPerSec).toString() : tokPerSec.toFixed(1).replace(/\.0$/, '')) + ' tok/s';
}

function fmtTokens(n) {
  if (typeof n !== 'number' || !Number.isFinite(n) || n < 0) return '—';
  if (n >= 1_000_000) return (n / 1_000_000).toFixed(2).replace(/\.?0+$/, '') + 'M';
  if (n >= 10_000) return (n / 1000).toFixed(1).replace(/\.0$/, '') + 'K';
  return n.toLocaleString('zh-CN');
}

function fmtMs(ms) {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) return '—';
  if (ms < 1000) return Math.round(ms) + ' ms';
  return (ms / 1000).toFixed(ms < 10_000 ? 2 : 1) + ' s';
}

function fmtDuration(seconds) {
  if (typeof seconds !== 'number' || !Number.isFinite(seconds) || seconds < 0) return '—';
  const s = Math.floor(seconds);
  if (s < 60) return s + ' 秒';
  const m = Math.floor(s / 60);
  if (m < 60) return m + ' 分 ' + (s % 60) + ' 秒';
  const h = Math.floor(m / 60);
  if (h < 24) return h + ' 小时 ' + (m % 60) + ' 分';
  const d = Math.floor(h / 24);
  return d + ' 天 ' + (h % 24) + ' 小时';
}

function fmtBytes(bytes) {
  const n = Number(bytes);
  if (!Number.isFinite(n) || n <= 0) return '';
  if (n < 1024) return n + ' B';
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
  return (n / (1024 * 1024)).toFixed(1) + ' MB';
}

function fmtTime(input) {
  const date = input instanceof Date ? input : new Date(input);
  if (Number.isNaN(date.getTime())) return '—';
  const pad = (n) => String(n).padStart(2, '0');
  return pad(date.getHours()) + ':' + pad(date.getMinutes()) + ':' + pad(date.getSeconds());
}

function truncate(str, max) {
  if (typeof str !== 'string') return '';
  return str.length <= max ? str : str.slice(0, Math.max(0, max - 1)) + '…';
}

function safeHttpUrl(value) {
  if (typeof value !== 'string') return '';
  const trimmed = value.trim();
  if (!/^https?:\/\//i.test(trimmed)) return '';
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : '';
  } catch {
    return '';
  }
}

/* ---------- 外链打开 ---------- */

async function openExternalUrl(requestFn, notifyFn, url) {
  const safe = safeHttpUrl(url);
  if (!safe) return false;
  try {
    const res = await requestFn('/api/open-url', { method: 'POST', body: { url: safe } });
    if (!res || res.ok !== true) throw new Error('系统未能打开默认浏览器，请手动复制网址访问。');
    return true;
  } catch (error) {
    if (typeof notifyFn === 'function') {
      notifyFn(error?.message || '无法打开系统默认浏览器，请手动复制网址访问。', 'error');
    }
    return false;
  }
}

/* ---------- 轻量渲染签名缓存 ---------- */

const sectionSignatures = new Map();

function sectionChanged(key, sig) {
  const next = String(sig ?? '');
  if (sectionSignatures.get(key) === next) return false;
  sectionSignatures.set(key, next);
  return true;
}

function resetSectionSignatures(prefix = '') {
  if (!prefix) {
    sectionSignatures.clear();
    return;
  }
  for (const key of sectionSignatures.keys()) {
    if (key.startsWith(prefix)) sectionSignatures.delete(key);
  }
}

/* ---------- 统一 InlineConfirm 二次确认原语 ---------- */

let activeConfirm = null;
let escBound = false;

function ensureEscListener() {
  if (escBound || typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
  escBound = true;
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && activeConfirm && !activeConfirm.busy) {
      event.preventDefault();
      event.stopPropagation();
      closeConfirm(activeConfirm.key, { restoreFocus: true, reason: 'escape' });
    }
  });
}

function getActiveConfirm() {
  return activeConfirm;
}

function closeConfirm(key = null, { restoreFocus = false, silent = false, reason = 'cancel' } = {}) {
  if (!activeConfirm) return false;
  if (key && activeConfirm.key !== key) return false;
  const current = activeConfirm;
  activeConfirm = null;
  if (current.timer !== null && typeof clearTimeout === 'function') {
    clearTimeout(current.timer);
  }
  if (current.trigger && typeof current.trigger.setAttribute === 'function') {
    current.trigger.setAttribute('aria-expanded', 'false');
  }
  if (current.host) {
    if (current.removeOnClose && typeof current.host.remove === 'function') {
      current.host.remove();
    } else {
      setHidden(current.host, true);
      if (current.clearHost !== false && typeof current.host.replaceChildren === 'function') {
        current.host.replaceChildren();
      }
    }
  }
  if (!silent && typeof current.onCancel === 'function') {
    try { current.onCancel(reason); } catch { /* ignore */ }
  }
  if (restoreFocus && current.trigger && typeof current.trigger.focus === 'function') {
    current.trigger.focus({ preventScroll: true });
  }
  return true;
}

function openConfirm(options = {}) {
  const {
    host,
    key = 'default',
    trigger = null,
    tone = 'warn',
    title = '',
    body = '',
    confirmLabel = '确认',
    cancelLabel = '取消',
    busyLabel = '正在处理…',
    rememberLabel = '',
    confirmDataset = null,
    cancelDataset = null,
    timeoutMs = 10000,
    removeOnClose = false,
    clearHost = true,
    onConfirm = null,
    onCancel = null,
  } = options;
  if (!host) return null;
  ensureEscListener();
  /* 同一时刻全局只保留 1 个活跃确认条，打开新的自动收起旧的。 */
  closeConfirm(null, { restoreFocus: false, silent: false, reason: 'replaced' });

  const entry = {
    key,
    host,
    trigger,
    timer: null,
    busy: false,
    removeOnClose,
    clearHost,
    onCancel,
  };

  if (host.setAttribute) {
    host.setAttribute('role', 'region');
    if (title || confirmLabel) host.setAttribute('aria-label', title || confirmLabel);
  }
  if (host.dataset) host.dataset.tone = tone;

  const textWrap = document.createElement('div');
  textWrap.className = 'inline-confirm__copy';
  if (title) {
    const heading = document.createElement('strong');
    heading.className = 'inline-confirm__title';
    heading.textContent = title;
    textWrap.append(heading);
  }
  const textEl = document.createElement('p');
  textEl.className = 'inline-confirm__text';
  textEl.textContent = body;
  textWrap.append(textEl);

  const actions = document.createElement('div');
  actions.className = 'inline-confirm__actions';

  let rememberBox = null;
  if (rememberLabel) {
    const label = document.createElement('label');
    label.className = 'check inline-confirm__remember';
    rememberBox = document.createElement('input');
    rememberBox.type = 'checkbox';
    const span = document.createElement('span');
    span.textContent = rememberLabel;
    label.append(rememberBox, span);
    actions.append(label);
  }

  const confirmBtn = document.createElement('button');
  confirmBtn.type = 'button';
  confirmBtn.className = tone === 'danger' ? 'btn btn--danger' : 'btn btn--primary';
  confirmBtn.textContent = confirmLabel;
  if (confirmDataset && confirmBtn.dataset) {
    for (const [k, v] of Object.entries(confirmDataset)) confirmBtn.dataset[k] = String(v);
  }

  const cancelBtn = document.createElement('button');
  cancelBtn.type = 'button';
  cancelBtn.className = 'btn btn--quiet';
  cancelBtn.textContent = cancelLabel;
  if (cancelDataset && cancelBtn.dataset) {
    for (const [k, v] of Object.entries(cancelDataset)) cancelBtn.dataset[k] = String(v);
  }

  confirmBtn.addEventListener('click', async () => {
    if (entry.busy) return;
    entry.busy = true;
    confirmBtn.disabled = true;
    cancelBtn.disabled = true;
    confirmBtn.textContent = busyLabel;
    if (entry.timer !== null && typeof clearTimeout === 'function') {
      clearTimeout(entry.timer);
      entry.timer = null;
    }
    const remembered = Boolean(rememberBox && rememberBox.checked);
    try {
      if (typeof onConfirm === 'function') await onConfirm({ remembered });
    } finally {
      entry.busy = false;
      closeConfirm(key, { restoreFocus: false, silent: true, reason: 'confirmed' });
    }
  });

  cancelBtn.addEventListener('click', () => {
    if (entry.busy) return;
    closeConfirm(key, { restoreFocus: true, reason: 'cancel' });
  });

  actions.append(confirmBtn, cancelBtn);
  if (typeof host.replaceChildren === 'function') {
    host.replaceChildren(textWrap, actions);
  }
  setHidden(host, false);
  if (trigger && typeof trigger.setAttribute === 'function') {
    trigger.setAttribute('aria-expanded', 'true');
  }

  if (timeoutMs > 0 && typeof setTimeout === 'function') {
    entry.timer = setTimeout(() => {
      const focusInside = Boolean(
        typeof document !== 'undefined' && document.activeElement
        && typeof host.contains === 'function' && host.contains(document.activeElement),
      );
      closeConfirm(key, { restoreFocus: focusInside, reason: 'timeout' });
    }, timeoutMs);
  }

  activeConfirm = entry;
  const focusTarget = tone === 'danger' ? cancelBtn : confirmBtn;
  if (typeof focusTarget.focus === 'function') focusTarget.focus({ preventScroll: true });
  return entry;
}

if (typeof globalThis !== 'undefined') {
  globalThis.KimiWorkUI = Object.freeze({
    $,
    setText,
    setHidden,
    setDot,
    el,
    iconUse,
    isInputActive,
    isComposingEnter,
    syncSelectOptions,
    renderErrorList,
    fmtCount,
    fmtK,
    fmtSpeed,
    fmtTokens,
    fmtMs,
    fmtDuration,
    fmtBytes,
    fmtTime,
    truncate,
    safeHttpUrl,
    openExternalUrl,
    sectionChanged,
    resetSectionSignatures,
    openConfirm,
    closeConfirm,
    getActiveConfirm,
  });
}

export {
  $,
  closeConfirm,
  el,
  fmtBytes,
  fmtCount,
  fmtDuration,
  fmtK,
  fmtMs,
  fmtSpeed,
  fmtTime,
  fmtTokens,
  getActiveConfirm,
  iconUse,
  isComposingEnter,
  isInputActive,
  openConfirm,
  openExternalUrl,
  renderErrorList,
  resetSectionSignatures,
  safeHttpUrl,
  sectionChanged,
  setDot,
  setHidden,
  setText,
  syncSelectOptions,
  truncate,
};
