// Kimi reasoning translation - CDP renderer payload (gateway edition).
//
// One engine, two surfaces. The host injects this IIFE into a page it has
// classified, and the same queue, cache, concurrency limit, quiet window, epoch
// cancellation and code/link protection serve both: only the DOM contract and
// the moment that counts as "finished" differ.
//
// Work (local renderer, verified on 3.2.28 / 3.2.29):
//
//   .think-block
//     .think-summary          collapse toggle, aria-expanded
//       .think-label          .shimmer-text while streaming
//     .think-body-wrap
//       .think-body           v-if: only exists while expanded
//         .chat-markdown / .markdown
//
// Chat (https://www.kimi.com, verified against release a045362):
//
//   .toolcall-container.thinking-container     root; expanded adds is-expanded
//     .toolcall-title-container
//     .resize-container[.enable-grow-animation] height animation; present while
//                                               the block is still running
//       .slot-container
//         .toolcall-content
//           .toolcall-content-text
//             .markdown-container
//               .markdown
//
// The two disagree in ways that decide the implementation:
//  * collapse: Work drops the body from the DOM, Chat keeps it and animates
//    height/opacity. A collapsed Chat block still holds its full text, so it is
//    never read into a dispatch: the text is present but the user cannot see it.
//  * expansion state: an aria-expanded button on Work, a class on the Chat root.
//  * streaming: Work is inferred from the label wording plus a content-quiet
//    window; Chat exposes its running prop as .enable-grow-animation. The quiet
//    window applies to both, so partially streamed text is never paid for.
//
// The surface is derived from the live location, never from the host's claim
// alone. A new-document script runs in every later document of the same target,
// so a page that navigated away must not mount, and a SPA route change (which
// creates no new document) must retire what is on screen.
//
// The mirror is anchored to the surface root, not to the text node, because
// both surfaces rebuild their content subtree: Work on collapse, Chat on every
// re-render.
//
// The selectors above describe the builds this file was written against; they
// are not trusted as a compatibility proof. `status()` reports how many roots
// the page actually contains (`seenBlocks`) and how many exposed the expected
// structure (`blocks`), so the host can distinguish an empty conversation from
// a drifted DOM instead of presenting an unmatched page as a working
// translation.
(() => {
  'use strict';
  const VERSION = 1;
  const ENGINE = '__kwgTranslation';
  const NS = 'kwg';
  const WORK_PROTOCOLS = ['file:', 'app:', 'kimi:'];
  const CHAT_ORIGINS = new Set(['https://www.kimi.com', 'https://kimi.com']);
  const CHAT_PATHS = [/^\/chat\/[A-Za-z0-9_-]{1,128}\/?$/, /^\/chat\/history\/?$/, /^\/chat\/?$/, /^\/$/];
  const CHAT_BLOCKED_QUERY = new Set([
    'token', 'access_token', 'refresh_token', 'id_token', 'code', 'ticket',
    'auth', 'redirect', 'redirect_uri', 'callback', 'session', 'key', 'secret', 'password', 'passwd',
  ]);

  const CLASS = {
    bar: `${NS}-bar`, pill: `${NS}-pill`, sep: `${NS}-sep`, btn: `${NS}-btn`, view: `${NS}-view-btn`,
    status: `${NS}-status`, translated: `${NS}-translated`, hiding: `${NS}-hiding-source`,
    style: `${NS}-style`,
  };
  const ATTR = `data-${NS}`;
  const SETTLE_MS = 260;
  const QUIET_MS = 900;
  const SCAN_MS = 400;
  const DIRTY_FLUSH_MS = 120;
  const EXPAND_GRACE_MS = 450;
  const REPLY_TIMEOUT_MS = 150000;
  const MAX_REPLY_CHARS = 400000;
  const MAX_PROTECTED_ITEMS = 200;
  const MAX_PROTECTED_CHARS = 24000;
  const MAX_CACHE_ENTRIES = 120;
  const MAX_CACHE_CHARS = 400000;
  const MAX_ACTIVE = 2;
  const FAILURE_TTL_MS = 15000;
  const PROVIDERS = ['bing', 'google', 'custom'];
  const LANGUAGES = ['zh', 'en', 'ja', 'ko', 'es', 'fr', 'de', 'ru'];
  const VIEWS = ['translated', 'original'];
  const INLINE_LEAF_TAGS = new Set([
    'SPAN', 'CODE', 'A', 'STRONG', 'EM', 'B', 'I', 'U', 'S',
    'BR', 'HR', 'SVG', 'PATH', 'IMG', 'SMALL', 'SUB', 'SUP', 'MARK', 'TIME', 'KBD', 'WBR',
  ]);
  const TRANSIENT_STATUSES = new Set(['正在展开…', '请先展开思考内容', '暂无可翻译内容']);
  const ERROR_LABELS = {
    translation_timeout: '翻译超时，请重试',
    translation_aborted: '已取消',
    translation_unavailable: '网关未连接',
    translation_http_error: '翻译服务暂时不可用',
    translation_invalid_response: '译文格式异常，请重试',
    translation_response_too_large: '译文过长，已保留原文',
    translation_text_too_large: '这段思考内容过长，未翻译',
    translation_invalid_config: '请检查翻译设置',
    translation_endpoint_required: '未设置翻译模型',
    translation_network_error: '网络连接失败',
    translation_busy: '翻译队列繁忙，请稍候',
    translation_disabled: '翻译已关闭',
    translation_input_invalid: '暂无法翻译此段内容',
  };

  const WORK = {
    name: 'work',
    root: '.think-block',
    // A Work block accepts a mirror when it carries either half of the
    // summary/body pair; the other half is what a collapse removes.
    structured(block) {
      return !!(block.querySelector('.think-summary') || block.querySelector('.think-body'));
    },
    source(block) {
      const body = block.querySelector('.think-body');
      const scope = body || block;
      return scope.querySelector('.chat-markdown') || scope.querySelector('.markdown') || body || null;
    },
    expanded(block) {
      const summary = block.querySelector('.think-summary');
      if (!summary) return true;
      const value = summary.getAttribute ? summary.getAttribute('aria-expanded') : summary.ariaExpanded;
      return value !== 'false';
    },
    expand(block) {
      if (this.expanded(block)) return true;
      const summary = block.querySelector('.think-summary');
      if (summary && typeof summary.click === 'function') {
        summary.click();
        return true;
      }
      return false;
    },
    // Work marks streaming blocks with .shimmer-text on .think-label and
    // wording like "正在思考" / "Thinking". A future Kimi that renames the
    // status still cannot stream partial text into a paid request: the
    // content-quiet window below is wording-blind.
    settled(block) {
      const label = block.querySelector('.think-label') || block.querySelector('.think-summary');
      if (label?.classList?.contains('shimmer-text')) return false;
      const text = (label?.textContent || '').trim();
      if (!text) return true;
      if (/thinking|正在思考|思考中/i.test(text) && !/thought|done|complete|完成/i.test(text)) return false;
      return true;
    },
    anchor(block) {
      const wrap = block.querySelector('.think-body-wrap');
      return wrap && wrap.parentNode === block ? wrap : null;
    },
    barAnchor(block) {
      const wrap = block.querySelector('.think-body-wrap');
      if (wrap && wrap.parentNode === block) return wrap;
      const summary = block.querySelector('.think-summary');
      return summary && summary.parentNode === block ? summary.nextSibling : null;
    },
  };

  const CHAT = {
    name: 'chat',
    root: '.toolcall-container.thinking-container, .thinking-container, [data-testid="thinking-container"], [data-testid="thinking-block"]',
    structured(block) {
      if (block.querySelector('.resize-container') && block.querySelector('.toolcall-content')) return true;
      return !!(block.querySelector('.toolcall-content') || block.querySelector('.think-body') || block.querySelector('.markdown') || block.querySelector('.chat-markdown'));
    },
    source(block) {
      const content = block.querySelector('.toolcall-content-text')
        || block.querySelector('.toolcall-content')
        || block.querySelector('.think-body');
      return content ? (content.querySelector('.chat-markdown') || content.querySelector('.markdown') || content) : (block.querySelector('.chat-markdown') || block.querySelector('.markdown') || null);
    },
    // The classic Thinking component puts .is-expanded on its own root; newer
    // variants may use aria-expanded on the block or header toggle instead.
    expanded(block) {
      if (block.classList && block.classList.contains('is-expanded')) return true;
      const rootAria = block.getAttribute ? block.getAttribute('aria-expanded') : null;
      if (rootAria === 'true') return true;
      if (rootAria === 'false') return false;
      const toggle = block.querySelector('.toolcall-title-container')
        || block.querySelector('.think-summary')
        || block.querySelector('[aria-expanded]');
      if (toggle && toggle.getAttribute) {
        const toggleAria = toggle.getAttribute('aria-expanded');
        if (toggleAria === 'true') return true;
        if (toggleAria === 'false') return false;
      }
      if (block.classList && block.classList.contains('toolcall-container')) return false;
      return !!this.source(block);
    },
    expand(block) {
      if (this.expanded(block)) return true;
      const toggle = block.querySelector('.toolcall-title-container')
        || block.querySelector('.think-summary')
        || block.querySelector('[aria-expanded]');
      if (toggle && typeof toggle.click === 'function') {
        toggle.click();
        return true;
      }
      return false;
    },
    // `running` is the only stable streaming signal: ContainerBlock renders a
    // thinking block outside .toolcall-flow whenever the container holds more
    // than thinking, so an is-streaming ancestor is absent in that layout while
    // the grow class is present in both.
    settled(block) {
      if (block.querySelector('.resize-container.enable-grow-animation')) return false;
      const label = block.querySelector('.toolcall-title-container') || block.querySelector('.think-label');
      if (label?.classList?.contains('shimmer-text')) return false;
      return true;
    },
    anchor(block) {
      const target = block.querySelector('.resize-container')
        || block.querySelector('.think-body-wrap')
        || block.querySelector('.toolcall-content');
      return target && target.parentNode === block ? target : null;
    },
    barAnchor(block) {
      const target = block.querySelector('.resize-container')
        || block.querySelector('.think-body-wrap')
        || block.querySelector('.toolcall-content');
      if (target && target.parentNode === block) return target;
      const title = block.querySelector('.toolcall-title-container') || block.querySelector('.think-summary');
      return title && title.parentNode === block ? title.nextSibling : null;
    },
  };

  const SURFACES = { work: WORK, chat: CHAT };

  // The host decides what to attach to; this decides what may mount. Both are
  // evaluated, so a script that survives into another document of the same
  // target can never mount on a page the host did not classify as this surface.
  function hasBlockedChatQuery(url) {
    if (!url || !url.searchParams) return false;
    for (const key of url.searchParams.keys()) {
      if (CHAT_BLOCKED_QUERY.has(String(key).trim().toLowerCase())) return true;
    }
    return false;
  }

  function surfaceOf(href) {
    let url;
    try { url = new URL(href); } catch { return 'other'; }
    if (WORK_PROTOCOLS.includes(url.protocol)) return /\/kimi-agent\.html$/.test(url.pathname) ? 'work' : 'other';
    if (url.protocol === 'https:' && CHAT_ORIGINS.has(url.origin)
      && !hasBlockedChatQuery(url)
      && CHAT_PATHS.some(pattern => pattern.test(url.pathname))) return 'chat';
    return 'other';
  }

  function currentHref() {
    const location = globalThis.location;
    if (typeof location === 'string') return location;
    if (typeof location?.href !== 'string') return '';
    // The test realms and older embeddings hand over a plain object. Resolving
    // it against itself keeps a relative href meaningful and never throws.
    try { return new URL(location.href, location.href).href; } catch { return location.href; }
  }

  const TOP = (() => {
    try { return !globalThis.top || globalThis.top === globalThis; } catch { return false; }
  })();
  // The surface the host classified the target as, and the surface the live
  // location actually shows. The observed one wins when it exists, so a script
  // that survives into a later document — or a SPA route change — can never
  // mount the selectors of a page it is no longer looking at. The declaration is
  // only used where no location exists at all, which is not a browser document.
  const HREF = currentHref();
  const DECLARED = SURFACES[globalThis.__kwgTranslationConfig?.surface]
    ? globalThis.__kwgTranslationConfig.surface : 'work';
  const SURFACE = HREF ? surfaceOf(HREF) : DECLARED;
  const SURFACE_DEF = SURFACES[SURFACE] || null;
  const GENERATION = Number.isInteger(globalThis.__kwgTranslationGeneration)
    ? globalThis.__kwgTranslationGeneration : 0;

  const engine = { version: VERSION, configure, stop, status };
  const doc = globalThis.document;
  let legacy = globalThis.__kctWork || globalThis.window?.__kctWork;
  if (legacy?.version >= 4 && typeof legacy.dispose === 'function') {
    try { legacy.dispose(); } catch {}
    legacy = globalThis.__kctWork || globalThis.window?.__kctWork;
  }

  function statusObject(state) {
    return { state, version: VERSION };
  }

  // Declared here so the early-return paths below can report an empty
  // capability snapshot without touching the engine state that does not exist
  // yet on those paths.
  let state = null;

  function install(value) {
    try {
      Object.defineProperty(globalThis, ENGINE, { value, configurable: true, writable: true, enumerable: false });
    } catch {
      try { globalThis[ENGINE] = value; } catch { /* host will report inactive */ }
    }
    return value;
  }

  // A page that is not the declared surface, or not the top-level document,
  // gets an engine that reports why and refuses to do anything: no observer, no
  // DOM, no binding traffic.
  if (SURFACE === 'other' || !SURFACE_DEF || !TOP) {
    install({
      version: VERSION,
      configure: () => statusReport('inactive'),
      stop: () => statusReport('inactive'),
      status: () => statusReport('inactive'),
    });
    return statusReport('inactive');
  }

  // Capability snapshot for the host. `blocks` counts the roots that still show
  // the expected interior structure; `seenBlocks` counts every root the page
  // renders. seen > blocks proves the selectors drifted from the running build,
  // and seen === 0 is an empty conversation, not verified structure: the host
  // must be able to tell those apart instead of reading both as "working".
  function capability() {
    if (!doc || typeof doc.querySelectorAll !== 'function' || !state) return null;
    const seen = doc.querySelectorAll(SURFACE_DEF.root)?.length || 0;
    const structured = [...state.live].filter(ctx => ctx.block.isConnected
      && ctx.surface.structured(ctx.block)).length;
    return {
      blocks: structured,
      seenBlocks: seen,
      structure: !seen ? 'none' : structured < seen ? 'partial' : 'matched',
    };
  }

  function statusReport(state) {
    const value = statusObject(state);
    value.surface = SURFACE;
    value.top = TOP;
    const snapshot = capability();
    if (snapshot) Object.assign(value, snapshot);
    return value;
  }

  // A re-injection happens on every attach (renderer reload, pipe restart). The
  // previous engine must be stopped first, and its DOM removed, or the page
  // would accumulate bars, mirrors and observers across injections. Its bounded
  // cache is carried over so a re-injection does not re-request paid text.
  function retirePrevious() {
    const previous = globalThis[ENGINE];
    // Duck-typed: a re-injection can land in a different realm where the old
    // Map is not `instanceof` this context's Map.
    const cache = previous && previous.__cache;
    const carried = cache && typeof cache.get === 'function' && typeof cache.set === 'function' ? cache : new Map();
    if (previous && typeof previous.stop === 'function') {
      try { previous.stop(); } catch { /* a hostile/unrelated object is replaced below */ }
    }
    const style = doc.getElementById ? doc.getElementById(`${NS}-style`) : null;
    if (style && typeof style.remove === 'function') style.remove();
    for (const node of doc.querySelectorAll?.(`[${ATTR}]`) || []) {
      if (node.getAttribute?.(ATTR) && typeof node.remove === 'function') node.remove();
    }
    // Both surfaces hide their own content with this class; whichever one the
    // previous engine touched has to be released, or the page keeps a blank
    // reasoning area after translation is withdrawn.
    for (const block of doc.querySelectorAll?.(`.${CLASS.hiding}`) || []) {
      if (block.classList?.contains(CLASS.hiding)) block.classList.remove(CLASS.hiding);
    }
    for (const block of doc.querySelectorAll?.('[data-kwg-expanded]') || []) {
      if (typeof block.removeAttribute === 'function') block.removeAttribute('data-kwg-expanded');
    }
    return carried;
  }

  // retirePrevious() reads the old engine, so it must run before the new one is
  // installed; when there is no document at all there is nothing to retire.
  if (legacy) {
    install({
      version: VERSION,
      configure: () => statusObject('legacy-running'),
      stop: () => statusObject('legacy-running'),
      status: () => statusObject('legacy-running'),
    });
    return statusObject('legacy-running');
  }

  if (!doc || typeof doc.createElement !== 'function' || !doc.body) {
    // Nothing can be translated without a document to translate in, but the
    // answer still states which surface this script believes it is in and
    // whether it is the top-level one: the host refuses a payload that cannot
    // prove either, and "no document" must not read as "some other page".
    install({
      version: VERSION,
      configure: () => statusReport('inactive'),
      stop: () => statusReport('inactive'),
      status: () => statusReport('inactive'),
    });
    return statusReport('inactive');
  }

  const carriedCache = retirePrevious();
  state = {
    active: false,
    // Every start() gets a new epoch. Anything captured under an older epoch
    // (a pending reply, a queued task, a timer callback) is dead: it may not
    // touch the DOM, the cache, the counters or the queue of the new run.
    epoch: 0,
    settings: readSettings(globalThis.__kwgTranslationConfig),
    cache: carriedCache,
    cacheChars: [...carriedCache.values()].reduce((total, value) => total + (typeof value === 'string' ? value.length : 0), 0),
    failures: new Map(),
    waiters: new Map(),
    queue: [],
    activeRequests: 0,
    seq: 0,
    live: new Set(),
    ctxs: new WeakMap(),
    dirtyBlocks: new Set(),
    needsStructureScan: false,
    observer: null,
    io: null,
    scanTimer: 0,
    dirtyTimer: 0,
    dirtyRaf: 0,
    startupTimer: 0,
    bootHandler: null,
    style: null,
    route: null,
    routePaused: false,
    leftSurface: false,
  };

  // ---------------------------------------------------------------- settings
  function readSettings(value) {
    const out = { enabled: false, provider: 'bing', targetLanguage: 'zh', view: 'translated' };
    if (!value || typeof value !== 'object' || Array.isArray(value)) return out;
    if (typeof value.enabled === 'boolean') out.enabled = value.enabled;
    if (PROVIDERS.includes(value.provider)) out.provider = value.provider;
    if (LANGUAGES.includes(value.targetLanguage)) out.targetLanguage = value.targetLanguage;
    if (VIEWS.includes(value.view)) out.view = value.view;
    return out;
  }

  function failure(code) {
    const error = new Error(code);
    error.code = code;
    return error;
  }

  function safeCode(value) {
    return typeof value === 'string' && /^translation_[a-z_]{1,40}$/.test(value) ? value : 'translation_failed';
  }

  function labelFor(code) {
    return ERROR_LABELS[code] || '翻译失败';
  }

  // ------------------------------------------------------------------- cache
  function cacheKey(text) {
    return `${state.settings.provider}|${state.settings.targetLanguage}|${text}`;
  }

  function forgetCache(key) {
    if (!state.cache.has(key)) return;
    const previous = state.cache.get(key);
    if (typeof previous === 'string') {
      state.cacheChars = Math.max(0, state.cacheChars - previous.length);
    }
    state.cache.delete(key);
  }

  function remember(key, text) {
    if (state.cache.has(key)) return;
    state.cache.set(key, text);
    state.cacheChars += text.length;
    while (state.cache.size > MAX_CACHE_ENTRIES || state.cacheChars > MAX_CACHE_CHARS) {
      const oldest = state.cache.keys().next();
      if (oldest.done) break;
      forgetCache(oldest.value);
    }
  }

  function recentFailure(key) {
    const at = state.failures.get(key);
    if (!at) return false;
    if (Date.now() - at < FAILURE_TTL_MS) return true;
    state.failures.delete(key);
    return false;
  }

  // -------------------------------------------------------------- host bridge
  function nextId() {
    state.seq += 1;
    return `${NS}-${state.seq.toString(36)}-${Date.now().toString(36)}`;
  }

  // The CDP binding is fire-and-forget: it returns nothing, so the reply is
  // matched by id through __kwgTranslationReceive and bounded by a timer. The
  // host stamps every injection with a generation and drops a request that
  // carries an older one, so a reply can never cross a navigation boundary.
  function requestTranslation(text, protectedTexts) {
    if (text.length > 120000) return Promise.reject(failure('translation_text_too_large'));
    const binding = globalThis.__kwgTranslate;
    if (typeof binding !== 'function') return Promise.reject(failure('translation_unavailable'));
    const id = nextId();
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        if (state.waiters.delete(id)) reject(failure('translation_timeout'));
      }, REPLY_TIMEOUT_MS);
      state.waiters.set(id, { resolve, reject, timer });
      try {
        binding(JSON.stringify({ type: 'translate', id, generation: GENERATION, text, protectedTexts }));
      } catch {
        clearTimeout(timer);
        state.waiters.delete(id);
        reject(failure('translation_unavailable'));
      }
    });
  }

  const receive = (id, payload) => {
    // Host failures must never surface as exceptions inside the evaluation.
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
      if (typeof message.error === 'string' && message.error) {
        waiter.reject(failure(safeCode(message.error)));
        return;
      }
      if (typeof message.text !== 'string' || message.text.length > MAX_REPLY_CHARS) {
        waiter.reject(failure('translation_invalid_response'));
        return;
      }
      waiter.resolve(message.text);
    } catch { /* ignore malformed host messages */ }
  };
  try {
    Object.defineProperty(globalThis, '__kwgTranslationReceive', {
      value: receive, configurable: true, writable: true, enumerable: false,
    });
  } catch {
    globalThis.__kwgTranslationReceive = receive;
  }

  // ------------------------------------------------------------------ source
  function visibleText(node) {
    if (!node) return '';
    if (typeof node.innerText === 'string' && node.innerText.trim()) return node.innerText;
    return typeof node.textContent === 'string' ? node.textContent : '';
  }

  function sourceFingerprint(node) {
    if (!node || typeof node.textContent !== 'string') return null;
    const childCount = node.childNodes && typeof node.childNodes.length === 'number' ? node.childNodes.length : '';
    return `${childCount}:${node.textContent}`;
  }

  // While the translation is shown, the engine's own hiding rule removes the
  // source from layout. In a real DOM innerText of a hidden subtree falls back
  // to textContent, which loses the block boundaries a rendered <p>/<pre>
  // contributes, so the next scan would read slightly different text and
  // retranslate the same content. Compare a layout-free fingerprint first so
  // unchanged hidden blocks skip toggling CLASS.hiding and reading innerText.
  function readSourceText(block, surface, ctx) {
    const node = surface.source(block);
    if (!node) return '';
    const fingerprint = sourceFingerprint(node);
    if (ctx && ctx.source && fingerprint !== null && ctx.sourceNode === node && ctx.sourceFingerprint === fingerprint) {
      return ctx.source;
    }
    const hidden = block.classList.contains(CLASS.hiding);
    if (hidden) block.classList.remove(CLASS.hiding);
    try {
      const text = visibleText(node).replace(/\r\n?/g, '\n').trim();
      if (ctx) {
        ctx.sourceNode = node;
        ctx.sourceFingerprint = fingerprint;
      }
      return text;
    } finally {
      if (hidden) block.classList.add(CLASS.hiding);
    }
  }

  // pre/code/a keep their visible text verbatim. innerText already carries the
  // code text without Markdown fences, so the service protects these exact
  // strings instead of guessing from formatting.
  //
  // Protection is bounded as a whole, never by silently dropping entries: if
  // the code blocks exceed the budget the caller must show the original rather
  // than send code to a translator.
  function protectedTexts(block, surface) {
    const node = surface.source(block);
    if (!node) return { values: [], overflow: false };
    const collected = [];
    const seen = new Set();
    let chars = 0;
    for (const selector of ['pre', 'code', 'a']) {
      const list = node.querySelectorAll(selector) || [];
      for (const element of list) {
        const value = visibleText(element);
        if (!value.trim() || seen.has(value)) continue;
        seen.add(value);
        if (collected.length >= MAX_PROTECTED_ITEMS || chars + value.length > MAX_PROTECTED_CHARS) {
          return { values: [], overflow: true };
        }
        collected.push(value);
        // The trimmed form is what actually appears in the extracted source.
        const trimmed = value.trim();
        if (trimmed !== value) {
          if (chars + trimmed.length > MAX_PROTECTED_CHARS) return { values: [], overflow: true };
          collected.push(trimmed);
        }
        chars += value.length;
      }
    }
    const values = [...new Set(collected)];
    let total = 0;
    for (const value of values) total += value.length;
    if (values.length > MAX_PROTECTED_ITEMS || total > MAX_PROTECTED_CHARS) return { values: [], overflow: true };
    return { values, overflow: false };
  }

  // ------------------------------------------------------------------ mirror
  function detach(node) {
    if (!node) return;
    if (node.parentNode && typeof node.parentNode.removeChild === 'function') node.parentNode.removeChild(node);
    else if (typeof node.remove === 'function') node.remove();
  }

  function ensureMirror(ctx) {
    if (ctx.mirror && ctx.mirror.parentNode === ctx.block) return;
    detach(ctx.mirror);
    const mirror = doc.createElement('div');
    mirror.className = CLASS.translated;
    mirror.setAttribute(ATTR, 'translated');
    const reference = ctx.surface.anchor(ctx.block);
    ctx.block.insertBefore(mirror, reference);
    ctx.mirror = mirror;
  }

  // A collapsed block never shows a translation: Work has no body left to
  // replace, and Chat keeps the body in the DOM but animates it out of sight,
  // so leaving the mirror visible would put text on screen that the user did
  // not expand.
  function syncVisibility(ctx) {
    const expanded = ctx.surface.expanded(ctx.block);
    const show = state.settings.view === 'translated' && !!ctx.translation && expanded;
    if (typeof ctx.block.setAttribute === 'function') {
      ctx.block.setAttribute('data-kwg-expanded', expanded ? 'true' : 'false');
    }
    ctx.bar.hidden = !expanded;
    if (ctx.mirror) {
      ctx.mirror.hidden = !show;
      if (ctx.mirror.textContent !== ctx.translation) ctx.mirror.textContent = ctx.translation;
    }
    if (show) ctx.block.classList.add(CLASS.hiding);
    else ctx.block.classList.remove(CLASS.hiding);
    ctx.rendered = show;
    if (expanded && ctx.statusEl.textContent === '请先展开思考内容') {
      setStatus(ctx, '', '');
    }
    updateButtons(ctx);
  }

  function updateButtons(ctx) {
    for (const button of ctx.buttons) {
      const target = button.dataset.view;
      button.setAttribute('aria-pressed', String(target === state.settings.view));
    }
  }

  function setStatus(ctx, text, kind) {
    ctx.statusEl.textContent = text;
    if (kind) ctx.statusEl.dataset.state = kind;
    else delete ctx.statusEl.dataset.state;
  }

  function applyTranslation(ctx, value) {
    ctx.translation = value;
    ensureMirror(ctx);
    syncVisibility(ctx);
    setStatus(ctx, '', '');
    if (ctx.surface.settled(ctx.block)) ctx.frozen = true;
  }

  function clearTranslation(ctx) {
    const hadOutput = Boolean(ctx.translation || ctx.mirror || ctx.rendered || ctx.block.classList.contains(CLASS.hiding));
    ctx.translation = '';
    ctx.rendered = false;
    ctx.frozen = false;
    detach(ctx.mirror);
    ctx.mirror = null;
    ctx.block.classList.remove(CLASS.hiding);
    if (hadOutput) setStatus(ctx, '', '');
  }

  // ------------------------------------------------------------------ engine
  function ensureStyles() {
    if (state.style && state.style.parentNode) return;
    const existing = doc.getElementById ? doc.getElementById(CLASS.style) : null;
    if (existing) { state.style = existing; return; }
    const style = doc.createElement('style');
    style.id = CLASS.style;
    style.textContent = `
.${CLASS.bar}{display:flex;align-items:center;flex-wrap:wrap;gap:6px;margin:4px 0 6px;padding:0;font:11.5px/1 var(--font-ui,system-ui);color:var(--Labels-Secondary,#888)}
.${CLASS.bar}[hidden]{display:none !important}
.${CLASS.pill}{display:inline-flex;align-items:center;height:24px;padding:1px;gap:1px;border-radius:999px;background:var(--Fills-F2,rgba(128,128,128,.08));border:1px solid var(--Borders-B1,rgba(128,128,128,.14))}
.${CLASS.sep}{display:inline-flex;align-items:center;color:var(--Labels-Secondary,#888);opacity:.45;padding:0 1px;font-size:10px;user-select:none;pointer-events:none}
.${CLASS.btn}{display:inline-flex;align-items:center;justify-content:center;height:20px;min-height:20px;font:inherit;color:inherit;background:transparent;border:0;padding:0 8px;border-radius:999px;cursor:pointer;white-space:nowrap;user-select:none;transition:background-color .12s ease,color .12s ease}
.${CLASS.btn}:hover{background:var(--Fills-F2,rgba(128,128,128,.14));color:var(--Labels-Primary,inherit)}
.${CLASS.btn}:focus-visible{outline:2px solid var(--Labels-Primary,currentColor);outline-offset:1px}
.${CLASS.btn}[aria-pressed="true"]{background:var(--Fills-F2,rgba(128,128,128,.16));color:var(--Labels-Primary,inherit);font-weight:600;box-shadow:0 0 0 1px var(--Borders-B1,rgba(128,128,128,.18))}
.${CLASS.status}{display:inline-flex;align-items:center;min-height:24px;opacity:.8;border:0;background:transparent;color:inherit;font:inherit;padding:0 4px}
.${CLASS.status}[data-state="error"]{color:var(--Labels-Danger,#b9433e);opacity:1}
.${CLASS.status}[data-state="busy"]{opacity:.65}
.${CLASS.hiding} > .think-body-wrap{display:none !important}
.${CLASS.hiding} > .resize-container{display:none !important}
.think-block:has(> .think-summary[aria-expanded="false"]) > .${CLASS.bar}{display:none !important}
.toolcall-container.thinking-container:not(.is-expanded):not([data-kwg-expanded="true"]) > .${CLASS.bar}{display:none !important}
.think-block:has(> .think-summary[aria-expanded="false"]) > .${CLASS.translated}{display:none !important}
.toolcall-container.thinking-container:not(.is-expanded):not([data-kwg-expanded="true"]) > .${CLASS.translated}{display:none !important}
.${CLASS.translated}{max-height:340px;overflow-y:auto;overscroll-behavior-y:auto;white-space:pre-wrap;overflow-wrap:anywhere;font-size:var(--markdown-B1_Content-font-size,14px);line-height:var(--markdown-B1_Content-line-height,1.65);color:var(--Labels-Primary,inherit)}
.${CLASS.translated}[hidden]{display:none !important}
`;
    (doc.head || doc.body).appendChild(style);
    state.style = style;
  }

  function mount(block) {
    if (state.ctxs.has(block)) return state.ctxs.get(block);
    if (!SURFACE_DEF.structured(block)) return null;
    const bar = doc.createElement('div');
    bar.className = CLASS.bar;
    bar.setAttribute(ATTR, 'bar');
    bar.setAttribute('role', 'toolbar');
    bar.setAttribute('aria-label', '思考翻译');
    const makeButton = (view, text) => {
      const button = doc.createElement('button');
      button.type = 'button';
      button.className = `${CLASS.btn} ${CLASS.view}`;
      button.dataset.view = view;
      button.textContent = text;
      button.setAttribute('aria-pressed', String(view === state.settings.view));
      return button;
    };
    const makeSep = (text) => {
      const sep = doc.createElement('span');
      sep.className = CLASS.sep;
      sep.setAttribute('aria-hidden', 'true');
      sep.textContent = text;
      return sep;
    };
    const translatedBtn = makeButton('translated', '译文');
    const originalBtn = makeButton('original', '原文');
    const retryBtn = doc.createElement('button');
    retryBtn.type = 'button';
    retryBtn.className = CLASS.btn;
    retryBtn.textContent = '重译';

    const pill = doc.createElement('div');
    pill.className = CLASS.pill;
    pill.append(translatedBtn, makeSep('|'), originalBtn, makeSep('·'), retryBtn);

    const statusEl = doc.createElement('span');
    statusEl.className = CLASS.status;
    statusEl.setAttribute('role', 'status');

    bar.append(pill, statusEl);

    // The bar goes above the reasoning content and below the surface's own
    // header, so the header keeps its click target and the controls stay with
    // the block they belong to.
    block.insertBefore(bar, SURFACE_DEF.barAnchor(block));

    const ctx = {
      block, bar, statusEl, buttons: [translatedBtn, originalBtn], retryBtn,
      surface: SURFACE_DEF,
      source: '', sourceNode: null, sourceFingerprint: null,
      translation: '', rendered: false, mirror: null,
      frozen: false, inViewport: true,
      token: 0, timer: 0, pending: [], lastMutation: NaN,
      manualTrigger: false, expandGraceUntil: 0,
    };
    state.ctxs.set(block, ctx);
    state.live.add(ctx);
    if (state.io) {
      try { state.io.observe(block); } catch {}
    }

    const stop = event => { if (event?.preventDefault) event.preventDefault(); if (event?.stopPropagation) event.stopPropagation(); };
    const stopBubble = event => { if (event?.stopPropagation) event.stopPropagation(); };
    for (const type of ['click', 'mousedown', 'pointerdown']) {
      bar.addEventListener(type, stopBubble);
    }
    for (const btn of [translatedBtn, originalBtn, retryBtn]) {
      btn.addEventListener('mousedown', stop);
      btn.addEventListener('pointerdown', stop);
    }
    const triggerExpand = () => {
      if (ctx.surface.expand(ctx.block)) {
        ctx.manualTrigger = true;
        ctx.expandGraceUntil = Date.now() + EXPAND_GRACE_MS;
        setStatus(ctx, '正在展开…', 'busy');
        schedule(ctx, 80);
      } else {
        ctx.manualTrigger = false;
        ctx.expandGraceUntil = 0;
        setStatus(ctx, '请先展开思考内容', '');
      }
    };
    translatedBtn.addEventListener('click', (event) => {
      try {
        stop(event);
        ctx.frozen = false;
        const changed = state.settings.view !== 'translated';
        state.settings.view = 'translated';
        if (changed) applyView();
        if (!ctx.surface.expanded(ctx.block)) {
          triggerExpand();
        } else if (!ctx.translation) {
          ctx.manualTrigger = true;
          ctx.expandGraceUntil = 0;
          schedule(ctx, 0);
        }
      } catch {}
    });
    originalBtn.addEventListener('click', (event) => {
      try {
        stop(event);
        ctx.frozen = false;
        if (state.settings.view === 'original') return;
        state.settings.view = 'original';
        applyView();
      } catch {}
    });
    // A retranslation is a new request: the cached value and any in-flight
    // reply become stale, so the current token is retired first.
    retryBtn.addEventListener('click', (event) => {
      try {
        stop(event);
        ctx.frozen = false;
        ctx.token += 1;
        ctx.translation = '';
        const key = cacheKey(ctx.source);
        forgetCache(key);
        state.failures.delete(key);
        detach(ctx.mirror);
        ctx.mirror = null;
        block.classList.remove(CLASS.hiding);
        state.settings.view = 'translated';
        applyView();
        if (!ctx.surface.expanded(ctx.block)) {
          triggerExpand();
        } else {
          ctx.manualTrigger = true;
          ctx.expandGraceUntil = 0;
          schedule(ctx, 0);
        }
      } catch {}
    });

    syncVisibility(ctx);
    return ctx;
  }

  function drop(ctx) {
    clearTimeout(ctx.timer);
    ctx.timer = 0;
    ctx.manualTrigger = false;
    ctx.expandGraceUntil = 0;
    ctx.frozen = false;
    if (state.io) {
      try { state.io.unobserve(ctx.block); } catch {}
    }
    state.dirtyBlocks.delete(ctx.block);
    // Retiring the token makes every reply still in flight for this context
    // stale, so a late answer cannot repaint a block that is no longer ours.
    ctx.token += 1;
    ctx.pending = [];
    detach(ctx.mirror);
    ctx.mirror = null;
    detach(ctx.bar);
    ctx.block.classList.remove(CLASS.hiding);
    if (typeof ctx.block.removeAttribute === 'function') ctx.block.removeAttribute('data-kwg-expanded');
    state.ctxs.delete(ctx.block);
    state.live.delete(ctx);
  }

  function applyView() {
    for (const ctx of [...state.live]) {
      if (!ctx.block.isConnected) { drop(ctx); continue; }
      ctx.frozen = false;
      syncVisibility(ctx);
      if (!ctx.translation && ctx.source) schedule(ctx, 0);
    }
  }

  // --------------------------------------------------------------- scheduling
  function schedule(ctx, delay = SETTLE_MS) {
    if (!state.active) return;
    const epoch = state.epoch;
    clearTimeout(ctx.timer);
    ctx.timer = setTimeout(() => {
      try {
        ctx.timer = 0;
        if (state.epoch !== epoch || !state.active) return;
        refresh(ctx);
      } catch {}
    }, delay);
  }

  function refresh(ctx) {
    if (!state.active) return;
    if (!ctx.block.isConnected) { drop(ctx); return; }
    const surface = ctx.surface;
    const expanded = surface.expanded(ctx.block);
    ctx.bar.hidden = !expanded;
    if (!expanded && !ctx.source && !ctx.manualTrigger) {
      syncVisibility(ctx);
      return;
    }
    if (!ctx.translation && !ctx.manualTrigger && !surface.settled(ctx.block)) {
      syncVisibility(ctx);
      return;
    }
    const text = readSourceText(ctx.block, surface, ctx);
    // Collapsing Work removes .think-body (a v-if node), so a missing source
    // while the block is still present means "temporarily collapsed", not
    // "empty": the mirror is anchored to the block and must survive the
    // collapse. Chat keeps the text in a collapsed block, so the expansion
    // state below is what decides there.
    if (!text) {
      if (!ctx.source) clearTranslation(ctx);
      if (ctx.manualTrigger) {
        if (expanded && Date.now() < ctx.expandGraceUntil) {
          setStatus(ctx, '正在展开…', 'busy');
          schedule(ctx, 120);
          return;
        }
        ctx.manualTrigger = false;
        ctx.expandGraceUntil = 0;
        setStatus(ctx, expanded ? '暂无可翻译内容' : '请先展开思考内容', '');
      } else {
        syncVisibility(ctx);
      }
      return;
    }
    if (text !== ctx.source) {
      // Any content change retires replies and the mirror for the old text.
      ctx.frozen = false;
      ctx.token += 1;
      ctx.source = text;
      ctx.translation = '';
      detach(ctx.mirror);
      ctx.mirror = null;
      ctx.block.classList.remove(CLASS.hiding);
      setStatus(ctx, '', '');
    }
    // A collapsed block is not visible, whatever its DOM contains. Keeping its
    // existing translation is right; sending the text it hides is not.
    if (!expanded) {
      ctx.expandGraceUntil = 0;
      if (ctx.manualTrigger) {
        ctx.manualTrigger = false;
        setStatus(ctx, '请先展开思考内容', '');
      }
      syncVisibility(ctx);
      return;
    }
    const isManual = ctx.manualTrigger;
    ctx.manualTrigger = false;
    ctx.expandGraceUntil = 0;
    if (TRANSIENT_STATUSES.has(ctx.statusEl.textContent)) setStatus(ctx, '', '');
    // Chat marks a still-running block with .enable-grow-animation; Work's
    // equivalent is the shimmer class and label wording heuristic below.
    if (!surface.settled(ctx.block)) { syncVisibility(ctx); return; }
    // Content-quiet window, independent of the settle heuristic: text that
    // mutated inside QUIET_MS is still streaming (or mutating under a future
    // Kimi whose label wording the heuristic cannot read), so dispatching it
    // would pay for a partial translation that is immediately invalidated.
    // A freshly mounted context starts inside the window (NaN comparison is
    // always false, so the explicit flag below), because a mount can land in
    // the middle of a stream. A held dispatch reschedules itself once, for the
    // remaining window — a block at rest is sent, a streaming block keeps being
    // pushed forward until the mutations stop.
    const quietFor = Number.isFinite(ctx.lastMutation) ? QUIET_MS - (Date.now() - ctx.lastMutation) : 0;
    if (quietFor > 0) { schedule(ctx, quietFor + 50); return; }
    const key = cacheKey(text);
    if (state.cache.has(key)) { applyTranslation(ctx, state.cache.get(key)); return; }
    if (recentFailure(key)) { setStatus(ctx, '稍后重试', 'error'); return; }
    if (ctx.translation) {
      ctx.frozen = true;
      syncVisibility(ctx);
      return;
    }
    if (state.io && ctx.inViewport === false && !isManual) {
      syncVisibility(ctx);
      return;
    }
    // Only the same text is de-duplicated. A newer text is dispatched at once
    // with the new token, so the older reply can never match this context.
    const pending = ctx.pending.filter(entry => entry.token === ctx.token);
    ctx.pending = pending;
    if (pending.some(entry => entry.key === key)) return;
    const protectedSet = protectedTexts(ctx.block, surface);
    // Unbounded code cannot be protected, so the text is left as the original
    // with an explicit error instead of being sent to a translator unprotected.
    if (protectedSet.overflow) { setStatus(ctx, '代码内容过长，未翻译', 'error'); return; }
    const task = { ctx, epoch: state.epoch, token: ctx.token, key, text, protected: protectedSet.values };
    ctx.pending.push(task);
    enqueue(task);
  }

  function enqueue(task) {
    if (task.ctx.inViewport) state.queue.unshift(task);
    else state.queue.push(task);
    pump();
  }

  // The counter is a local of the current run: jobs of a retired run decrement
  // their own counter, never the one belonging to the run that replaced them.
  // Without that, a teardown that resets the counter and a late finally that
  // decrements it again would push it negative and let a new run exceed
  // MAX_ACTIVE.
  function pump() {
    while (state.active && state.activeRequests < MAX_ACTIVE && state.queue.length) {
      const task = state.queue.shift();
      if (!isCurrent(task)) continue;
      const run = task.epoch;
      state.activeRequests += 1;
      setStatus(task.ctx, '翻译中…', 'busy');
      execute(task).catch(() => {}).finally(() => {
        if (state.epoch !== run) return;
        state.activeRequests = Math.max(0, state.activeRequests - 1);
        if (state.active) pump();
      });
    }
  }

  // A queued or in-flight task is only allowed to finish current work: the run
  // must be the same epoch, the context must still be mounted and connected,
  // and its token must not have been retired in the meantime.
  function isCurrent(task) {
    return state.active && task.epoch === state.epoch && task.token === task.ctx.token
      && state.live.has(task.ctx);
  }

  async function execute(task) {
    const { ctx, token, key, text } = task;
    let reply = '';
    let code = '';
    try {
      reply = await requestTranslation(text, task.protected);
    } catch (error) {
      code = safeCode(error?.code || error?.message);
    }
    ctx.pending = ctx.pending.filter(entry => entry !== task);
    // A retired run or a retired context must not write cache, status or mirror.
    if (!isCurrent(task)) return;
    if (code) {
      state.failures.set(key, Date.now());
      if (ctx.token === token) setStatus(ctx, labelFor(code), 'error');
    } else {
      remember(key, reply);
      state.failures.delete(key);
      if (ctx.token === token && ctx.source === text) applyTranslation(ctx, reply);
    }
  }

  // ------------------------------------------------------------------- route
  // Chat is a SPA: moving to /settings or another conversation keeps the same
  // document, so no new-document script runs and no execution context is
  // cleared. Without this the engine would keep bars and mirrors on a page that
  // no longer shows reasoning at all. When there is no location to read, the
  // document that was already classified at boot is still the one in front of
  // us; there is no route to leave.
  function onSurface() {
    const href = currentHref();
    return !href || surfaceOf(href) === SURFACE;
  }

  // Pausing on an off-surface SPA route (e.g. Chat -> /settings -> /chat/id)
  // tears down DOM observers and bars so nothing touches the non-chat page,
  // while keeping route watching alive so navigating back to /chat resumes
  // automatically without needing a full re-injection.
  function pauseForRoute() {
    teardown(false, { keepRoute: SURFACE === 'chat' });
    state.routePaused = true;
    if (SURFACE !== 'chat') {
      state.settings = { ...state.settings, enabled: false };
      state.leftSurface = true;
    }
  }

  function watchRoute() {
    const target = globalThis;
    if (state.route || typeof target.addEventListener !== 'function') return;
    const handler = () => {
      try {
        if (state.routePaused && state.settings.enabled && onSurface()) {
          state.routePaused = false;
          start();
          return;
        }
        if (state.active) scheduleScan(40);
      } catch {}
    };
    const route = { handler, owner: null, pushState: null, replaceState: null };
    target.addEventListener('popstate', handler);
    target.addEventListener('hashchange', handler);
    const history = target.history;
    if (history && typeof history.pushState === 'function' && typeof history.replaceState === 'function') {
      for (const name of ['pushState', 'replaceState']) {
        const original = history[name];
        const wrapped = function (...args) {
          const result = original.apply(this, args);
          try { handler(); } catch { /* the next scan reports the route anyway */ }
          return result;
        };
        try { history[name] = wrapped; route[name] = original; route.owner = history; } catch { /* frozen history */ }
      }
    }
    state.route = route;
  }

  function unwatchRoute() {
    const route = state.route;
    if (!route) return;
    state.route = null;
    globalThis.removeEventListener?.('popstate', route.handler);
    globalThis.removeEventListener?.('hashchange', route.handler);
    if (route.owner) {
      try { route.owner.pushState = route.pushState; route.owner.replaceState = route.replaceState; } catch {}
    }
  }

  // ---------------------------------------------------------------- observer
  function isNestedSurfaceBlock(block) {
    let parent = block && block.parentElement;
    while (parent) {
      if (typeof parent.matches === 'function' && parent.matches(SURFACE_DEF.root)) return true;
      parent = parent.parentElement;
    }
    return false;
  }

  function scan() {
    try {
      if (!state.active) return;
      if (!onSurface()) { pauseForRoute(); return; }
      state.needsStructureScan = false;
      const blocks = doc.querySelectorAll(SURFACE_DEF.root) || [];
      for (const block of blocks) {
        if (!isNestedSurfaceBlock(block)) mount(block);
      }
      for (const ctx of [...state.live]) {
        if (!ctx.block.isConnected) { drop(ctx); continue; }
        const dirty = state.dirtyBlocks.delete(ctx.block);
        if (ctx.frozen && !dirty) continue;
        refresh(ctx);
      }
      state.dirtyBlocks.clear();
    } catch {}
  }

  function cancelDirtyFlush() {
    if (state.dirtyTimer) {
      clearTimeout(state.dirtyTimer);
      state.dirtyTimer = 0;
    }
    if (state.dirtyRaf && typeof globalThis.cancelAnimationFrame === 'function') {
      try { globalThis.cancelAnimationFrame(state.dirtyRaf); } catch {}
      state.dirtyRaf = 0;
    }
  }

  function flushDirty() {
    try {
      if (!state.active) return;
      if (!onSurface()) { pauseForRoute(); return; }
      if (state.needsStructureScan) {
        scan();
        return;
      }
      const batch = [...state.dirtyBlocks];
      state.dirtyBlocks.clear();
      for (const block of batch) {
        if (!block.isConnected) {
          const dead = state.ctxs.get(block);
          if (dead) drop(dead);
          continue;
        }
        const ctx = state.ctxs.get(block) || mount(block);
        if (ctx) refresh(ctx);
      }
    } catch {}
  }

  function scheduleDirtyFlush() {
    if (!state.active || state.scanTimer || state.dirtyTimer || state.dirtyRaf) return;
    const epoch = state.epoch;
    state.dirtyTimer = setTimeout(() => {
      state.dirtyTimer = 0;
      if (state.epoch !== epoch || !state.active) return;
      if (typeof globalThis.requestAnimationFrame === 'function') {
        state.dirtyRaf = globalThis.requestAnimationFrame(() => {
          state.dirtyRaf = 0;
          if (state.epoch !== epoch || !state.active) return;
          flushDirty();
        });
      } else {
        flushDirty();
      }
    }, DIRTY_FLUSH_MS);
  }

  function scheduleScan(delay = SCAN_MS) {
    if (!state.active) return;
    cancelDirtyFlush();
    clearTimeout(state.scanTimer);
    const epoch = state.epoch;
    state.scanTimer = setTimeout(() => {
      try {
        state.scanTimer = 0;
        if (state.epoch !== epoch || !state.active) return;
        scan();
      } catch {}
    }, delay);
  }

  function elementOf(node) {
    if (!node) return null;
    if (typeof node.closest === 'function') return node;
    if (node.parentElement && typeof node.parentElement.closest === 'function') return node.parentElement;
    if (node.parentNode && typeof node.parentNode.closest === 'function') return node.parentNode;
    return null;
  }

  function nodeHasSurfaceRoot(node) {
    if (!node || node.nodeType !== 1) return false;
    if (typeof node.matches === 'function' && node.matches(SURFACE_DEF.root)) return true;
    const tag = typeof node.tagName === 'string' ? node.tagName.toUpperCase() : '';
    if (tag && INLINE_LEAF_TAGS.has(tag)) return false;
    if (node.childNodes && node.childNodes.length === 0) return false;
    if (typeof node.querySelector === 'function' && node.querySelector(SURFACE_DEF.root)) return true;
    return false;
  }

  function listHasSurfaceRoot(nodes) {
    if (!nodes || !nodes.length) return false;
    for (let i = 0; i < nodes.length; i += 1) {
      if (nodeHasSurfaceRoot(nodes[i])) return true;
    }
    return false;
  }

  function onIntersect(entries) {
    try {
      if (!state.active || !entries) return;
      for (const entry of entries) {
        const ctx = state.ctxs.get(entry?.target);
        if (!ctx) continue;
        const visible = Boolean(entry.isIntersecting);
        ctx.inViewport = visible;
        if (visible && !ctx.translation && !ctx.frozen && ctx.surface.expanded(ctx.block)) {
          schedule(ctx, 0);
        }
      }
    } catch {}
  }

  // Hot path during model streaming: filter out answer-body mutations outside
  // thinking blocks in O(1) without allocating arrays or calling querySelector
  // on inline leaf tags. Only affected thinking blocks are marked dirty and
  // flushed incrementally; full structural scans run solely when a surface root
  // is added or removed.
  function onMutations(records) {
    try {
      if (!state.active || !records || !records.length) return;
      const now = Date.now();
      const targetCache = new Map();
      let hasDirty = false;
      let hasStructure = false;
      for (let i = 0; i < records.length; i += 1) {
        const record = records[i];
        const target = elementOf(record?.target);
        if (!target) continue;
        let block;
        if (targetCache.has(target)) {
          block = targetCache.get(target);
        } else {
          block = target.closest(`[${ATTR}]`) ? false : (target.closest(SURFACE_DEF.root) || null);
          targetCache.set(target, block);
        }
        if (block === false) continue;
        if (block) {
          state.dirtyBlocks.add(block);
          hasDirty = true;
          const ctx = state.ctxs.get(block);
          if (ctx) {
            ctx.frozen = false;
            if (record.type !== 'attributes') ctx.lastMutation = now;
          } else {
            hasStructure = true;
          }
          continue;
        }
        if (record.type === 'childList'
          && (listHasSurfaceRoot(record.addedNodes) || listHasSurfaceRoot(record.removedNodes))) {
          hasStructure = true;
        }
      }
      if (hasStructure) {
        state.needsStructureScan = true;
        scheduleScan();
      } else if (hasDirty) {
        scheduleDirtyFlush();
      }
    } catch {}
  }

  function start() {
    if (state.active || !doc.body) return;
    if (!onSurface()) {
      if (SURFACE === 'chat') {
        state.routePaused = true;
        watchRoute();
      } else {
        state.leftSurface = true;
      }
      return;
    }
    state.routePaused = false;
    state.active = true;
    state.epoch += 1;
    ensureStyles();
    if (SURFACE === 'chat') watchRoute();
    if (!state.io && typeof globalThis.IntersectionObserver === 'function') {
      try {
        state.io = new globalThis.IntersectionObserver(onIntersect, { rootMargin: '200px 0px' });
      } catch { state.io = null; }
    }
    if (!state.observer && typeof globalThis.MutationObserver === 'function') {
      state.observer = new globalThis.MutationObserver(onMutations);
      state.observer.observe(doc.body, {
        childList: true, subtree: true, characterData: true, attributes: true,
        // aria-expanded is the Work collapse signal; class carries the Chat
        // equivalents (is-expanded, enable-grow-animation).
        attributeFilter: ['aria-expanded', 'class'],
      });
    }
    scan();
    clearTimeout(state.startupTimer);
    const epoch = state.epoch;
    state.startupTimer = setTimeout(() => {
      try {
        state.startupTimer = 0;
        if (state.epoch === epoch && state.active) scan();
      } catch {}
    }, 1200);
  }

  function teardown(resetFailures = false, opts = {}) {
    state.active = false;
    // Retiring the epoch makes every timer, queued task and pending reply of
    // this run dead, even if the next run starts before they settle.
    state.epoch += 1;
    if (!opts.keepRoute) {
      unwatchRoute();
      state.routePaused = false;
    }
    if (state.observer) { state.observer.disconnect(); state.observer = null; }
    if (state.io) { try { state.io.disconnect(); } catch {} state.io = null; }
    cancelDirtyFlush();
    clearTimeout(state.scanTimer);
    clearTimeout(state.startupTimer);
    state.scanTimer = 0;
    state.startupTimer = 0;
    state.dirtyBlocks.clear();
    state.needsStructureScan = false;
    for (const ctx of [...state.live]) drop(ctx);
    state.live.clear();
    for (const waiter of state.waiters.values()) {
      clearTimeout(waiter.timer);
      waiter.reject(failure('translation_aborted'));
    }
    state.waiters.clear();
    state.queue.length = 0;
    state.activeRequests = 0;
    // The cache is bounded in memory and holds only finished translations, so
    // it survives a stop: re-enabling must not re-request text already paid for.
    // Failures are scoped to the settings that produced them, so a configure
    // with a new provider/language starts clean; a plain stop keeps them until
    // their TTL expires.
    if (resetFailures) state.failures.clear();
    if (state.style) { detach(state.style); state.style = null; }
    if (state.bootHandler) {
      doc.removeEventListener?.('DOMContentLoaded', state.bootHandler);
      state.bootHandler = null;
    }
  }

  // __kwgTranslationConfig belongs to the host: it is read at boot and never
  // written back, so a stop here cannot change what the next injection sees.
  //
  // A configure that changes what a translation means (provider or target
  // language) starts a new scope: cached translations and recorded failures
  // measured under the old scope are dropped together with the contexts, so a
  // late reply of the old scope can neither paint nor poison the new one.
  function configure(settings) {
    const next = readSettings(settings && typeof settings === 'object' ? settings : {});
    const rescope = next.provider !== state.settings.provider || next.targetLanguage !== state.settings.targetLanguage;
    if (state.active || state.routePaused) teardown(rescope);
    if (rescope) { state.cache.clear(); state.cacheChars = 0; }
    state.settings = next;
    if (next.enabled && !state.leftSurface) start();
    return statusReport(state.active ? 'active' : 'inactive');
  }

  function stop() {
    teardown();
    state.settings = { ...state.settings, enabled: false };
    return statusReport('inactive');
  }

  function status() {
    return statusReport(state.active ? 'active' : 'inactive');
  }

  // Exposed for the next injection only: the bounded cache survives a reload of
  // this script so already-translated text is not requested (and paid) twice.
  Object.defineProperty(engine, '__cache', { value: state.cache, enumerable: false });

  install(engine);

  if (!state.settings.enabled) return statusReport('inactive');
  if (doc.body) start();
  else {
    state.bootHandler = () => { try { state.bootHandler = null; start(); } catch {} };
    doc.addEventListener?.('DOMContentLoaded', state.bootHandler, { once: true });
  }
  return statusReport(state.active ? 'active' : 'inactive');
})();
