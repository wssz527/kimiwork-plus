const KEY_STORE = 'kwg.panel.key';
const THEME_STORE = 'kwg.panel.theme';
const SKIN_STORE = 'kwg.panel.skin';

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
let switchingAccount = false;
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
      if (child.classList?.contains('tray-scroll')) {
        const scs = getComputedStyle(child);
        const sgap = parseFloat(scs.rowGap || scs.gap) || 0;
        let inner = 0;
        let cardCount = 0;
        for (const card of child.children || []) {
          if (!card || card.hidden) continue;
          cardCount += 1;
          inner += card.getBoundingClientRect?.().height || 0;
        }
        if (cardCount > 1) inner += sgap * (cardCount - 1);
        total += inner;
      } else {
        total += child.getBoundingClientRect?.().height || 0;
      }
    }
    if (visibleCount > 1) total += gap * (visibleCount - 1);
    const raw = Math.ceil(total + 4);
    const clamped = Math.max(260, Math.min(480, raw));
    const bucket = Math.min(480, Math.max(260, Math.ceil(clamped / 20) * 20));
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

function fmtReset(raw) {
  if (!raw) return '';
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return '';
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  const hh = String(d.getHours()).padStart(2, '0');
  const mi = String(d.getMinutes()).padStart(2, '0');
  return `重置于 ${mm}/${dd} ${hh}:${mi}`;
}

function makeFillAttr(pct) {
  const clamped = Math.max(0, Math.min(100, pct));
  return clamped.toFixed(1).padStart(4, '0');
}

function showNotice(text) {
  const el = $('tray-notice');
  if (!el) return;
  if (!text) {
    setHidden(el, true);
    return;
  }
  setText(el, text);
  setHidden(el, false);
}

function renderKimiQuota(codeResp, accountName) {
  const titleEl = $('tray-kimi-quota-title');
  const host = $('tray-kimi-quota-bars');
  if (!host) return;
  setText(titleEl, accountName ? `Kimi 套餐额度 · ${accountName}` : 'Kimi 套餐额度');

  const st = codeResp?.state || codeResp || null;
  const windows = Array.isArray(st?.windows) ? st.windows : [];
  if (!windows.length) {
    const p = document.createElement('p');
    p.className = 'tray-empty';
    p.textContent = st?.status === 'unavailable' || st?.error
      ? '暂未读到官方套餐额度，请先登录 Kimi 或点右上角刷新。'
      : '尚无已读取的套餐窗口，打开主面板「用量」可查看详情。';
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
      const remText = rem !== null ? `剩余 ${Math.max(0, Math.min(100, rem)).toFixed(1).replace(/\.0$/, '')}%` : `已用 ${clampedTotal.toFixed(1).replace(/\.0$/, '')}%`;

      const row = document.createElement('div');
      row.className = 'tray-bar-item';
      const head = document.createElement('div');
      head.className = 'tray-bar-head';
      const lbl = document.createElement('span');
      lbl.className = 'tray-bar-label';
      lbl.textContent = monthTotal.label || '月总额度';
      const val = document.createElement('span');
      val.className = 'tray-bar-val';
      val.textContent = `${clampedTotal.toFixed(1).replace(/\.0$/, '')}% · ${remText}`;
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

      const sub = document.createElement('div');
      sub.className = 'tray-bar-sub';
      const legend = document.createElement('span');
      legend.className = 'tray-bar-legend';
      const aPair = document.createElement('span');
      aPair.className = 'tray-swatch-pair';
      const aSw = document.createElement('span');
      aSw.className = 'quota-swatch quota-swatch--agent';
      const aTxt = document.createElement('span');
      const monthLbl = monthTotal.label || '月总额度';
      aTxt.textContent = hasCode
        ? `Agent ${Math.round(agentUsed)}%`
        : (monthLbl === '免费额度' ? `免费已用 ${Math.round(clampedTotal)}%` : `月度 ${Math.round(clampedTotal)}%`);
      aPair.append(aSw, aTxt);
      legend.append(aPair);
      if (hasCode) {
        const cPair = document.createElement('span');
        cPair.className = 'tray-swatch-pair';
        const cSw = document.createElement('span');
        cSw.className = 'quota-swatch quota-swatch--code';
        const cTxt = document.createElement('span');
        cTxt.textContent = `Code ${Math.round(codeUsed)}%`;
        cPair.append(cSw, cTxt);
        legend.append(cPair);
      }
      const rst = document.createElement('span');
      rst.textContent = fmtReset(monthTotal.resetAt);
      sub.append(legend, rst);

      row.append(head, track, sub);
      items.push(row);
    }
  }

  const addBlueBar = (win, title) => {
    if (!win) return;
    const used = num(win.usedPercent);
    if (used === null) return;
    const clamped = Math.max(0, Math.min(100, used));
    const rem = num(win.remainingPercent);
    const remText = rem !== null ? `剩余 ${Math.max(0, Math.min(100, rem)).toFixed(1).replace(/\.0$/, '')}%` : `已用 ${clamped.toFixed(1).replace(/\.0$/, '')}%`;

    const row = document.createElement('div');
    row.className = 'tray-bar-item';
    const head = document.createElement('div');
    head.className = 'tray-bar-head';
    const lbl = document.createElement('span');
    lbl.className = 'tray-bar-label';
    lbl.textContent = title;
    const val = document.createElement('span');
    val.className = 'tray-bar-val';
    val.textContent = `${clamped.toFixed(1).replace(/\.0$/, '')}% · ${remText}`;
    head.append(lbl, val);

    const track = document.createElement('div');
    track.className = 'tray-bar-track';
    const seg = document.createElement('span');
    seg.className = 'quota-seg quota-seg--code';
    seg.setAttribute('data-fill', makeFillAttr(clamped));
    track.append(seg);

    const resetText = fmtReset(win.resetAt);
    row.append(head, track);
    if (resetText) {
      const sub = document.createElement('div');
      sub.className = 'tray-bar-sub';
      sub.textContent = resetText;
      row.append(sub);
    }
    items.push(row);
  };

  if (fiveHour) addBlueBar(fiveHour, '5 小时窗口');
  if (week && !monthTotal) addBlueBar(week, '每周窗口');

  if (!items.length) {
    const p = document.createElement('p');
    p.className = 'tray-empty';
    p.textContent = '当前套餐窗口暂无数值，请稍后刷新查看。';
    host.replaceChildren(p);
    return;
  }
  host.replaceChildren(...items);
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
  const visible = rows.filter((r) => r && r.status !== 'unsupported').slice(0, 4);
  if (!visible.length) {
    setHidden(card, true);
    return;
  }
  setHidden(card, false);
  list.replaceChildren(...visible.map((r) => {
    const row = document.createElement('div');
    row.className = 'tray-balance-row';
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
    row.append(name, val);
    return row;
  }));
}

function renderAccounts(accountsResp, quotasResp) {
  const card = $('tray-accounts-card');
  const list = $('tray-account-list');
  if (!card || !list) return;
  const book = accountsResp?.accounts || {};
  const accounts = Array.isArray(book.accounts) ? book.accounts : [];
  if (accounts.length <= 1) {
    setHidden(card, true);
    return;
  }
  const quotaById = new Map();
  for (const row of (quotasResp?.accounts || [])) {
    if (!row || !row.accountId) continue;
    if (row.status !== 'ok') {
      quotaById.set(row.accountId, '额度待刷新');
      continue;
    }
    const parts = [];
    for (const w of (row.windows || [])) {
      const rem = num(w.remainingPercent);
      if (rem === null) continue;
      if (w.key === 'limit_month_total') parts.push(`月余 ${Math.round(rem)}%`);
      else if (w.key === 'limit_5h') parts.push(`5h余 ${Math.round(rem)}%`);
    }
    if (parts.length) quotaById.set(row.accountId, parts.join(' · '));
  }

  setHidden(card, false);
  list.replaceChildren(...accounts.slice(0, 5).map((acc) => {
    const isCurrent = acc.id === book.currentId;
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'tray-account-btn';
    btn.dataset.active = isCurrent ? 'true' : 'false';
    btn.disabled = isCurrent || switchingAccount || Boolean(book.adding);
    const name = document.createElement('span');
    name.textContent = (isCurrent ? '● ' : '') + (acc.name || acc.id || '未命名账号');
    const meta = document.createElement('span');
    meta.className = 'tray-account-meta';
    meta.textContent = quotaById.get(acc.id) || (isCurrent ? '当前使用' : '切换');
    btn.append(name, meta);
    if (!isCurrent) {
      btn.addEventListener('click', () => { void switchAccount(acc.id); });
    }
    return btn;
  }));
}

async function switchAccount(accountId) {
  if (switchingAccount) return;
  switchingAccount = true;
  showNotice('正在发起账号切换，即将打开账号页…');
  try {
    await apiFetch('/api/actions', { method: 'POST', body: { action: 'account-switch', accountId } });
    postWailsEvent('kwp:tray:open-accounts');
  } catch {
    showNotice('无法发起切号，请在主面板「账号」页查看状态。');
  } finally {
    switchingAccount = false;
  }
}

function renderUpdateBanner(updResp) {
  const pill = $('tray-update-pill');
  if (!pill) return;
  const st = updResp?.state;
  const ver = String(updResp?.available?.version || '').trim().replace(/^v/i, '');
  if ((st === 'available' || st === 'downloaded') && ver) {
    setText(pill, `发现新版本 v${ver} · 前往更新`);
    setHidden(pill, false);
  } else {
    setHidden(pill, true);
  }
}

async function refreshAll({ force = false } = {}) {
  if (loading) return;
  loading = true;
  syncThemeFromStorage();
  showNotice('');
  const refreshBtn = $('tray-refresh');
  if (refreshBtn) refreshBtn.disabled = true;

  try {
    const [stateRes, codeRes, usageRes, quotaRes, accountsRes, acctQuotasRes, updRes] = await Promise.allSettled([
      apiFetch('/api/state'),
      force
        ? apiFetch('/api/quota/code', { method: 'POST', body: { action: 'refresh', force: true } })
        : apiFetch('/api/quota/code'),
      apiFetch('/api/usage/query', { method: 'POST', body: { range: 'today' } }),
      force
        ? apiFetch('/api/quota/refresh', { method: 'POST', body: {} })
        : apiFetch('/api/quota'),
      apiFetch('/api/accounts'),
      force
        ? apiFetch('/api/accounts/quotas/refresh', { method: 'POST', body: {} })
        : apiFetch('/api/accounts/quotas'),
      apiFetch('/api/updates'),
    ]);

    const stateData = stateRes.status === 'fulfilled' ? stateRes.value : null;
    const accountsBook = accountsRes.status === 'fulfilled' ? accountsRes.value?.accounts : null;
    const currentAcct = Array.isArray(accountsBook?.accounts)
      ? accountsBook.accounts.find((a) => a.id === accountsBook.currentId)
      : null;

    const gwRunning = Boolean(stateData?.gateway?.url || stateData);
    const modelCount = Array.isArray(stateData?.models) ? stateData.models.length : 0;
    const extOn = stateData?.extBridge?.enabled === true;
    const statusParts = [gwRunning ? `网关运行中 · ${modelCount} 个模型` : '后台服务待连接'];
    if (extOn) statusParts.push('扩展已开启');
    setText($('tray-status-line'), statusParts.join(' · '));

    renderKimiQuota(codeRes.status === 'fulfilled' ? codeRes.value : null, currentAcct?.name || '');
    renderTodayUsage(usageRes.status === 'fulfilled' ? usageRes.value : null);
    renderThirdPartyBalances(quotaRes.status === 'fulfilled' ? quotaRes.value : null);
    renderAccounts(
      accountsRes.status === 'fulfilled' ? accountsRes.value : null,
      acctQuotasRes.status === 'fulfilled' ? acctQuotasRes.value : null,
    );
    renderUpdateBanner(updRes.status === 'fulfilled' ? updRes.value : null);
    syncPopoverHeight();

    // Auto-refresh stale quotas silently when popover opens so users don't have to click Refresh manually.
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
      const acctCount = Array.isArray(accountsBook?.accounts) ? accountsBook.accounts.length : 0;
      if (requestsChanged || codeStale) {
        liveRefreshing = true;
        const bgTasks = [
          apiFetch('/api/quota/code', { method: 'POST', body: { action: 'refresh' } }),
          hasThirdParty ? apiFetch('/api/quota/refresh', { method: 'POST', body: {} }) : Promise.resolve(null),
          acctCount > 1 ? apiFetch('/api/accounts/quotas/refresh', { method: 'POST', body: {} }) : Promise.resolve(null),
        ];
        void Promise.allSettled(bgTasks).then(([liveCode, liveQuota, liveAcct]) => {
          if (liveCode.status === 'fulfilled' && liveCode.value) {
            renderKimiQuota(liveCode.value, currentAcct?.name || '');
          }
          if (liveQuota.status === 'fulfilled' && liveQuota.value) {
            renderThirdPartyBalances(liveQuota.value);
          }
          if (liveAcct.status === 'fulfilled' && liveAcct.value && accountsRes.status === 'fulfilled') {
            renderAccounts(accountsRes.value, liveAcct.value);
          }
          syncPopoverHeight();
        }).finally(() => {
          liveRefreshing = false;
        });
      }
    }
  } catch {
    setText($('tray-status-line'), '暂未连上本机后台服务');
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
  $('tray-goto-quota')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-usage'); });
  $('tray-goto-usage')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-usage'); });
  $('tray-goto-balances')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-usage'); });
  $('tray-goto-accounts')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-accounts'); });
  $('tray-goto-conversations')?.addEventListener('click', () => { postWailsEvent('kwp:tray:open-conversations'); });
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

bind();
void refreshAll({ force: false });
