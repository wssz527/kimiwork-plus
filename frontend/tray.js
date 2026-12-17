const KEY_STORE = 'kwg.panel.key';
const THEME_STORE = 'kwg.panel.theme';
const SKIN_STORE = 'kwg.panel.skin';

const POPOVER_MIN_H = 160;
const POPOVER_MAX_H = 256;
const POPOVER_STEP_H = 12;

function $(id) {
  return document.getElementById(id);
}

function setText(el, text) {
  if (el && el.textContent !== text) el.textContent = text;
}

function setHidden(el, hidden) {
  if (el) el.hidden = Boolean(hidden);
}

function postWailsEvent(name) {
  const msg = 'wails:event:emit:' + name;
  try {
    if (globalThis.webkit?.messageHandlers?.external?.postMessage) {
      globalThis.webkit.messageHandlers.external.postMessage(msg);
      return true;
    }
    if (globalThis.chrome?.webview?.postMessage) {
      globalThis.chrome.webview.postMessage(msg);
      return true;
    }
  } catch { /* ignore */ }
  return false;
}

function syncThemeFromStorage() {
  try {
    const root = document.documentElement;
    if (!root) return;
    const savedTheme = localStorage.getItem(THEME_STORE);
    root.dataset.theme = savedTheme === 'light' || savedTheme === 'dark' ? savedTheme : 'auto';
    const savedSkin = localStorage.getItem(SKIN_STORE);
    root.dataset.skin = savedSkin === 'classic' ? 'classic' : 'kimi';
  } catch { /* ignore */ }
}

function readAccessKey() {
  try {
    const hash = String(location.hash || '');
    const m = /key=([^&]+)/.exec(hash);
    if (m && m[1]) {
      const k = decodeURIComponent(m[1]).trim();
      if (k) {
        try { sessionStorage.setItem(KEY_STORE, k); } catch { /* ignore */ }
        return k;
      }
    }
  } catch { /* ignore */ }
  try {
    return String(sessionStorage.getItem(KEY_STORE) || '').trim();
  } catch {
    return '';
  }
}

let accessKey = readAccessKey();
let loading = false;
let liveRefreshing = false;
let lastMetricsRequests = -1;
let lastEmittedHeight = 0;

function syncPopoverHeight() {
  try {
    if (typeof document.querySelector !== 'function' || typeof getComputedStyle !== 'function') return;
    const shell = document.querySelector('.tray-shell');
    if (!shell) return;
    const cs = getComputedStyle(shell);
    const padV = (parseFloat(cs.paddingTop) || 0) + (parseFloat(cs.paddingBottom) || 0);
    const gap = parseFloat(cs.rowGap || cs.gap) || 0;
    let total = padV;
    let visibleCount = 0;
    for (const child of shell.children || []) {
      if (!child || child.hidden) continue;
      visibleCount += 1;
      total += child.getBoundingClientRect?.().height || 0;
    }
    if (visibleCount > 1) total += gap * (visibleCount - 1);
    const raw = Math.ceil(total + 2);
    const clamped = Math.max(POPOVER_MIN_H, Math.min(POPOVER_MAX_H, raw));
    const steps = Math.ceil((clamped - POPOVER_MIN_H) / POPOVER_STEP_H);
    const bucket = Math.min(POPOVER_MAX_H, POPOVER_MIN_H + steps * POPOVER_STEP_H);
    if (bucket !== lastEmittedHeight) {
      lastEmittedHeight = bucket;
      postWailsEvent('kwp:tray:size:' + bucket);
    }
  } catch { /* ignore in test/headless envs */ }
}

async function apiFetch(path, { method = 'GET', body } = {}) {
  if (!accessKey) accessKey = readAccessKey();
  if (!accessKey) throw new Error('no_key');
  const headers = { Authorization: 'Bearer ' + accessKey };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const res = await fetch(path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    cache: 'no-store',
    credentials: 'omit',
    redirect: 'error',
  });
  if (!res.ok) throw new Error('http_' + res.status);
  return res.json();
}

function num(v) {
  if (v === null || v === undefined || v === '' || typeof v === 'boolean') return null;
  const n = Number(v);
  return Number.isFinite(n) ? n : null;
}

function fmtCompact(v) {
  const n = num(v);
  if (n === null) return '未提供';
  if (n >= 1e9) return (n / 1e9).toFixed(2).replace(/\.00$/, '') + 'B';
  if (n >= 1e6) return (n / 1e6).toFixed(2).replace(/\.00$/, '') + 'M';
  if (n >= 1e4) return (n / 1e3).toFixed(1).replace(/\.0$/, '') + 'K';
  return Math.round(n).toLocaleString('zh-CN');
}

function fmtMoney(val, currency) {
  const n = num(val);
  if (n === null) return '未提供';
  const unit = String(currency || '').trim().toUpperCase();
  const formatted = n < 0.01 && n > 0 ? n.toFixed(4) : n.toFixed(2);
  if (unit === 'USD') return '$' + formatted;
  if (unit === 'CNY' || unit === 'RMB') return '¥' + formatted;
  return unit ? `${formatted} ${unit}` : formatted;
}

function fmtShortReset(raw, timeOnly = false) {
  if (!raw) return '';
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return '';
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  const hh = String(d.getHours()).padStart(2, '0');
  const mi = String(d.getMinutes()).padStart(2, '0');
  return timeOnly ? `${hh}:${mi}` : `${mm}/${dd}`;
}

function makeFillAttr(pct) {
  const clamped = Math.max(0, Math.min(100, pct));
  return clamped.toFixed(1).padStart(4, '0');
}

function fmtPct(v) {
  return Math.max(0, Math.min(100, v)).toFixed(1).replace(/\.0$/, '') + '%';
}

function renderKimiQuota(codeResp) {
  const host = $('tray-kimi-quota-bars');
  if (!host) return;

  const st = codeResp?.state || codeResp || null;
  const windows = Array.isArray(st?.windows) ? st.windows : [];
  if (!windows.length) {
    const p = document.createElement('p');
    p.className = 'tray-empty';
    p.textContent = st?.status === 'unavailable' || st?.error
      ? '暂未读到官方额度，请登录 Kimi 或点刷新'
      : '暂无额度读数，打开主面板可查看详情';
    host.replaceChildren(p);
    return;
  }

  const byKey = new Map(windows.map((w) => [String(w.key || ''), w]));
  const monthTotal = byKey.get('limit_month_total');
  const monthCode = byKey.get('limit_month_code');
  const week = byKey.get('limit_7d');
  const fiveHour = byKey.get('limit_5h');
  const items = [];

  if (monthTotal) {
    const totalUsed = num(monthTotal.usedPercent);
    if (totalUsed !== null) {
      const clampedTotal = Math.max(0, Math.min(100, totalUsed));
      const codeUsedRaw = monthCode ? num(monthCode.usedPercent) : null;
      const hasCode = codeUsedRaw !== null;
      const codeUsed = hasCode ? Math.max(0, Math.min(clampedTotal, codeUsedRaw)) : 0;
      const agentUsed = Math.max(0, clampedTotal - codeUsed);
      const rem = num(monthTotal.remainingPercent);

      const row = document.createElement('div');
      row.className = 'tray-bar-item';
      const head = document.createElement('div');
      head.className = 'tray-bar-head';
      const lbl = document.createElement('span');
      lbl.className = 'tray-bar-label';
      lbl.textContent = monthTotal.label || '月总额度';
      const val = document.createElement('span');
      val.className = 'tray-bar-val';
      const resetShort = fmtShortReset(monthTotal.resetAt, false);
      const pctText = rem !== null ? `余 ${fmtPct(rem)}` : `已用 ${fmtPct(clampedTotal)}`;
      val.textContent = resetShort ? `${pctText} · ${resetShort}` : pctText;
      head.append(lbl, val);

      const track = document.createElement('div');
      track.className = 'tray-bar-track';
      const segA = document.createElement('span');
      segA.className = 'quota-seg quota-seg--agent';
      segA.setAttribute('data-fill', makeFillAttr(agentUsed));
      track.append(segA);
      if (hasCode) {
        const segC = document.createElement('span');
        segC.className = 'quota-seg quota-seg--code';
        segC.setAttribute('data-fill', makeFillAttr(codeUsed));
        track.append(segC);
      }

      row.append(head, track);
      items.push(row);
    }
  }

  const addBlueBar = (win, title, timeOnly = false) => {
    if (!win) return;
    const used = num(win.usedPercent);
    if (used === null) return;
    const clamped = Math.max(0, Math.min(100, used));
    const rem = num(win.remainingPercent);

    const row = document.createElement('div');
    row.className = 'tray-bar-item';
    const head = document.createElement('div');
    head.className = 'tray-bar-head';
    const lbl = document.createElement('span');
    lbl.className = 'tray-bar-label';
    lbl.textContent = title;
    const val = document.createElement('span');
    val.className = 'tray-bar-val';
    const resetShort = fmtShortReset(win.resetAt, timeOnly);
    const pctText = rem !== null ? `余 ${fmtPct(rem)}` : `已用 ${fmtPct(clamped)}`;
    val.textContent = resetShort ? `${pctText} · ${resetShort}` : pctText;
    head.append(lbl, val);

    const track = document.createElement('div');
    track.className = 'tray-bar-track';
    const seg = document.createElement('span');
    seg.className = 'quota-seg quota-seg--code';
    seg.setAttribute('data-fill', makeFillAttr(clamped));
    track.append(seg);

    row.append(head, track);
    items.push(row);
  };

  if (fiveHour) addBlueBar(fiveHour, '5 小时窗口', true);
  if (week && items.length < 2) addBlueBar(week, '每周窗口', false);

  if (!items.length) {
    const p = document.createElement('p');
    p.className = 'tray-empty';
    p.textContent = '当前套餐窗口暂无数值，请稍后刷新';
    host.replaceChildren(p);
    return;
  }
  host.replaceChildren(...items.slice(0, 2));
}

function renderTodayUsage(usageResp) {
  const s = usageResp?.summary || {};
  const reqs = num(s.requests ?? s.requestCount);
  setText($('tray-today-reqs'), reqs === null ? '—' : `${Math.round(reqs)} 次`);
  const totalTok = num(s.totalTokens ?? s.total);
  setText($('tray-today-tokens'), totalTok === null ? '未提供' : fmtCompact(totalTok));
  setText($('tray-today-cost'), fmtMoney(s.estimatedCost, s.currency));
}

function renderThirdPartyBalances(quotaResp) {
  const card = $('tray-thirdparty-card');
  const list = $('tray-balance-list');
  if (!card || !list) return;
  const rows = Array.isArray(quotaResp?.records) ? quotaResp.records : (Array.isArray(quotaResp?.quotas) ? quotaResp.quotas : []);
  const visible = rows.filter((r) => r && r.status !== 'unsupported').slice(0, 2);
  if (!visible.length) {
    setHidden(card, true);
    return;
  }
  setHidden(card, false);
  list.replaceChildren(...visible.map((r) => {
    const chip = document.createElement('div');
    chip.className = 'tray-balance-chip';
    const name = document.createElement('span');
    name.className = 'tray-balance-name';
    name.textContent = r.sourceName || r.sourceId || '服务商';
    const val = document.createElement('span');
    val.className = 'tray-balance-val mono';
    const rem = num(r.remaining);
    const used = num(r.used);
    if (r.unit === '%' && rem !== null) {
      val.textContent = `余 ${rem.toFixed(1).replace(/\.0$/, '')}%`;
    } else if (rem !== null) {
      val.textContent = fmtMoney(rem, r.unit);
    } else if (used !== null) {
      val.textContent = `已用 ${fmtMoney(used, r.unit)}`;
    } else {
      val.textContent = r.errorReason ? '待刷新' : '未提供';
    }
    chip.append(name, val);
    return chip;
  }));
}

function renderUpdateBanner(updResp) {
  const pill = $('tray-update-pill');
  if (!pill) return;
  const st = updResp?.state;
  const ver = String(updResp?.available?.version || '').trim().replace(/^v/i, '');
  if ((st === 'available' || st === 'downloaded') && ver) {
    setText(pill, `新版本 v${ver} · 前往更新`);
    setHidden(pill, false);
  } else {
    setHidden(pill, true);
  }
}

async function refreshAll({ force = false } = {}) {
  if (loading) return;
  loading = true;
  syncThemeFromStorage();
  const refreshBtn = $('tray-refresh');
  if (refreshBtn) refreshBtn.disabled = true;

  try {
    const [stateRes, codeRes, usageRes, quotaRes, accountsRes, updRes] = await Promise.allSettled([
      apiFetch('/api/state'),
      force
        ? apiFetch('/api/quota/code', { method: 'POST', body: { action: 'refresh', force: true } })
        : apiFetch('/api/quota/code'),
      apiFetch('/api/usage/query', { method: 'POST', body: { range: 'today' } }),
      force
        ? apiFetch('/api/quota/refresh', { method: 'POST', body: {} })
        : apiFetch('/api/quota'),
      apiFetch('/api/accounts'),
      apiFetch('/api/updates'),
    ]);

    const stateData = stateRes.status === 'fulfilled' ? stateRes.value : null;
    const accountsBook = accountsRes.status === 'fulfilled' ? accountsRes.value?.accounts : null;
    const currentAcct = Array.isArray(accountsBook?.accounts)
      ? accountsBook.accounts.find((a) => a.id === accountsBook.currentId)
      : null;

    const gwRunning = Boolean(stateData?.gateway?.url || stateData);
    const modelCount = Array.isArray(stateData?.models) ? stateData.models.length : 0;
    const statusText = !gwRunning
      ? '后台待连接'
      : currentAcct?.name
        ? `${currentAcct.name} · ${modelCount} 模型`
        : `运行中 · ${modelCount} 模型`;
    setText($('tray-status-line'), statusText);

    renderKimiQuota(codeRes.status === 'fulfilled' ? codeRes.value : null);
    renderTodayUsage(usageRes.status === 'fulfilled' ? usageRes.value : null);
    renderThirdPartyBalances(quotaRes.status === 'fulfilled' ? quotaRes.value : null);
    renderUpdateBanner(updRes.status === 'fulfilled' ? updRes.value : null);
    syncPopoverHeight();

    // Silently refresh stale quotas when popover opens.
    const reqNow = Number(stateData?.metrics?.requests ?? -1);
    const requestsChanged = reqNow >= 0 && lastMetricsRequests >= 0 && reqNow !== lastMetricsRequests;
    if (reqNow >= 0) lastMetricsRequests = reqNow;
    if (!force && !liveRefreshing) {
      const codeData = codeRes.status === 'fulfilled' ? (codeRes.value?.state || codeRes.value) : null;
      const obsMs = codeData?.observedAt ? Date.parse(codeData.observedAt) : NaN;
      const codeStale = !codeData
        || codeData.status === 'not_read'
        || codeData.status === 'stale'
        || !Number.isFinite(obsMs)
        || (Date.now() - obsMs > 15000);
      const quotaRecords = quotaRes.status === 'fulfilled' ? (quotaRes.value?.records || []) : [];
      const hasThirdParty = Array.isArray(quotaRecords) && quotaRecords.some((r) => r && r.status !== 'unsupported');
      if (requestsChanged || codeStale) {
        liveRefreshing = true;
        const bgTasks = [
          apiFetch('/api/quota/code', { method: 'POST', body: { action: 'refresh' } }),
          hasThirdParty ? apiFetch('/api/quota/refresh', { method: 'POST', body: {} }) : Promise.resolve(null),
        ];
        void Promise.allSettled(bgTasks).then(([liveCode, liveQuota]) => {
          if (liveCode.status === 'fulfilled' && liveCode.value) {
            renderKimiQuota(liveCode.value);
          }
          if (liveQuota.status === 'fulfilled' && liveQuota.value) {
            renderThirdPartyBalances(liveQuota.value);
          }
          syncPopoverHeight();
        }).finally(() => {
          liveRefreshing = false;
        });
      }
    }
  } catch {
    setText($('tray-status-line'), '后台待连接');
    syncPopoverHeight();
  } finally {
    loading = false;
    if (refreshBtn) refreshBtn.disabled = false;
  }
}

function bind() {
  $('tray-refresh')?.addEventListener('click', () => { void refreshAll({ force: true }); });
  $('tray-open-main')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-main'); });
  $('tray-open-kimi')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-kimi'); });
  $('tray-update-pill')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-updates'); });
  $('tray-goto-usage')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-usage'); });
  $('tray-thirdparty-card')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-usage'); });
  $('tray-goto-accounts')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-accounts'); });
  $('tray-goto-enhancements')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-enhancements'); });
  $('tray-goto-usage-foot')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-usage'); });
  $('tray-quit')?.addEventListener('click', () => { postWailsEvent('kwp:tray:quit'); });

  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') {
      event.preventDefault();
      postWailsEvent('kwp:tray:hide');
    }
  });
  window.addEventListener('storage', syncThemeFromStorage);
  globalThis.__kwpTrayRefresh = () => { void refreshAll({ force: false }); };
  globalThis.__kwpTraySyncTheme = syncThemeFromStorage;
}

syncThemeFromStorage();
bind();
void refreshAll({ force: false });
