import {
  addConnectionPickerCustomModel,
  addOnboardCustomModel,
  applyConnections,
  applyOnboardBatchContext,
  applyOnboardPreset,
  applyProviderPreset,
  cancelConnectionDelete,
  cancelOnboardLogin,
  toggleOnboardLogin,
  renewProviderLogin,
  closeConnectionEditor,
  closeConnectionModelPicker,
  closeProviderModal,
  configReady,
  confirmConnectionDelete,
  connectionDefaultUpstreamProtocol,
  connectionDraftFrom,
  connectionsDirty,
  discoverConnectionEditorModels,
  discoverOnboardModels,
  draftConnectionProtocol,
  fillOnboardForm,
  fillOnboardPresets,
  formatApiErrorWithModels,
  gotoModelsFromConnectionEditor,
  onboardEditingText,
  openConnectionEditor,
  openConnectionModelPicker,
  openOnboardWizard,
  readConnectionEditor,
  reloadConnectionModelPicker,
  renderConnection,
  renderConnectionEditor,
  renderConnections,
  renderOnboard,
  requestConnectionDelete,
  saveConnectionModelPicker,
  saveConnections,
  saveOnboard,
  savedConnectionsSignature,
  savedOnboardTarget,
  selectFeaturedConnectionPickerModels,
  selectFeaturedOnboardModels,
  setConnectionPickerQuery,
  setOnboardPresetQuery,
  setOnboardProtocol,
  switchProviderModalConnection,
  switchProviderModalTab,
  toggleConnectionModelPicker,
  toggleConnectionPickerItem,
  toggleConnectionPickerSelectAll,
  toggleFilteredOnboardModels,
  useRecommendedOnboardModels,
} from './app-connections.js';
import {
  $,
  ACTION_LABEL,
  ACTION_STATE,
  API,
  ApiError,
  KEY_STORE,
  SUBTAB_STORE,
  VIEWS,
  VIEW_ALIASES,
  VIEW_COPY,
  VIEW_STORE,
  actionUUID,
  applySkin,
  applyTheme,
  clearKey,
  dom,
  fetchStateSnapshot,
  fmtTime,
  initSkin,
  initTheme,
  initWindowChrome,
  mountUsageRequests,
  postWailsMessage,
  readKey,
  reasonText,
  renderErrorList,
  request,
  revealWorkspaceSection,
  scrollMainToElement,
  setConnErrors,
  setHidden,
  setSubtab,
  setText,
  showGate,
  showToast,
  state,
} from './app-core.js';
import {
  applyBudgetPreset,
  applyInferredModelDefaults,
  catalogueWith,
  chooseUpstreamProtocol,
  clearModelQuery,
  closeEditor,
  closePicker,
  diffValue,
  findModel,
  modelThreeWayDiff,
  onModelFilter,
  openEditor,
  openPicker,
  pickCandidate,
  pickerScope,
  readEditorFields,
  renderEditor,
  renderFailoverRows,
  renderModels,
  renderPicker,
  resetModelSignature,
  runConnectionCheck,
  runDiscovery,
  saveCatalogue,
  scheduleSearch,
  searchCandidates,
  suggestedRouteId,
  testModelSpeed,
  toggleEffortChoice,
  validateEditor,
} from './app-models.js';
import {
  cancelIntegrationModeConfirm,
  checkCompatUpdates,
  confirmIntegrationMode,
  copyCompatFingerprint,
  dismissBanner,
  dismissQuickstartGuide,
  exportDiagnostics,
  hotpatchAction,
  isInFlight,
  isQuickstartDismissed,
  previewServiceAction,
  reconcileGlobalBanners,
  refreshOverviewToday,
  renderActions,
  renderAutoTakeover,
  renderContextPolicy,
  renderDesktopLauncher,
  renderHotpatch,
  renderIntegrationMode,
  renderOperation,
  renderOverview,
  renderPreviewLifecycle,
  renderShell,
  renderUpdates,
  renderWorkspaceSync,
  reopenQuickstartGuide,
  requestIntegrationModeConfirm,
  resetIntegrationModeSignature,
  resetRecentSignature,
  runOverviewIssueAction,
  saveContextPolicy,
  toggleQuickstartGuide,
  updateAction,
} from './app-overview.js';
import {
  appendPoolModel,
  discardDraft,
  draftFromSaved,
  pickEffort,
  pickModel,
  pickPoolDefault,
  pickRoleDefault,
  pickRoleModel,
  recomputeDraftDirty,
  removePoolModel,
  renderSubagents,
  resetSubagentSignatures,
  saveSubagentTarget,
  setMode,
} from './app-work.js';
import { mountConversationsPage } from './app-conversations.js';
import { mountEnhancements } from './app-enhancements.js';
import { mountWhatsNew } from './whats-new.js';
import { createStateSync } from './state-sync.js';
import {
  closeConfirm,
  isComposingEnter,
  openConfirm,
  resetSectionSignatures,
} from './ui-primitives.js';

let renderGrowth = () => {};
let usagePanel = { show() {}, reload: async () => {}, reset() {} };
let plusPanel = { render() {}, refresh: async () => {}, maybeRefreshQuota: async () => {} };
let conversationsPanel = { show() {}, refresh: async () => {}, onState() {}, anyModalOpen: () => false, closeModals() {} };
let enhancementsPanel = { render() {}, openModal() {}, closeModal() {}, anyModalOpen: () => false, isExtBridgeBusy: () => false, reset() {} };
let whatsNew = { open() {}, close() {}, isOpen: () => false, maybeAutoOpen() {} };

/* ---------- 视图与二级页签调度（按激活视图惰性渲染，彻底消除双渲染） ---------- */

function initSubtabs() {
  let stored = {};
  try {
    const raw = sessionStorage.getItem(SUBTAB_STORE) || localStorage.getItem(SUBTAB_STORE);
    const parsed = raw ? JSON.parse(raw) : null;
    if (parsed && typeof parsed === 'object') stored = parsed;
  } catch { stored = {}; }
  state.subtabs = { ...(state.subtabs || {}), ...stored };
  if (['extensions', 'translation', 'tools'].includes(stored.maintenance)) {
    state.migratedSettingsView = 'enhancements';
  }
  if (typeof document === 'undefined' || typeof document.querySelectorAll !== 'function') return;
  const groups = new Map();
  document.querySelectorAll('[data-subtab-group][data-subtab]').forEach((btn) => {
    const group = btn.dataset.subtabGroup;
    const tab = btn.dataset.subtab;
    if (!group || !tab) return;
    if (!groups.has(group)) groups.set(group, []);
    groups.get(group).push(tab);
  });
  const LEGACY_MAINT_SUBTAB = { appearance: 'data', diagnostics: 'updates', extensions: 'connection' };
  for (const [group, tabs] of groups.entries()) {
    let preferred = state.subtabs[group];
    if (group === 'maintenance' && preferred && LEGACY_MAINT_SUBTAB[preferred]) {
      preferred = LEGACY_MAINT_SUBTAB[preferred];
    }
    const active = tabs.includes(preferred) ? preferred : tabs[0];
    if (active) setSubtab(group, active, { persist: false });
  }
}

function initView() {
  let stored = null;
  try { stored = sessionStorage.getItem(VIEW_STORE) || localStorage.getItem(VIEW_STORE); } catch { stored = null; }
  const resolved = VIEW_ALIASES[stored] || stored;
  const migrated = resolved === 'maintenance' && state.migratedSettingsView;
  setView(migrated || (VIEWS.includes(resolved) ? resolved : 'overview'), { persist: Boolean(migrated) });
  if (state.migratedSettingsView) {
    setSubtab('maintenance', 'connection');
    delete state.migratedSettingsView;
  }
}

function renderActiveView(view, data, { switching = false } = {}) {
  state.dirtyViews.delete(view);
  if (view === 'overview') {
    if (data) renderOverview(data, { view: 'overview' });
    if (switching && state.key) void plusPanel.maybeRefreshQuota?.();
  } else if (view === 'models') {
    if (data) {
      renderWorkspaceSync(data);
      if (!state.onboard?.busy && !state.onboard?.saving) renderOnboard();
    }
    renderModels();
    renderConnection();
    renderPicker();
    renderSubagents();
    if (data) renderGrowth(data, { view: 'models' });
  } else if (view === 'enhancements') {
    if (data) {
      renderOverview(data, { view: 'enhancements' });
      renderGrowth(data, { view: 'enhancements' });
    }
  } else if (view === 'conversations') {
    if (state.key) conversationsPanel.show();
  } else if (view === 'usage') {
    if (switching && state.key) {
      usagePanel.show();
      void plusPanel.refresh();
      void plusPanel.maybeRefreshQuota?.({ includeMagpie: true });
    }
  } else if (view === 'maintenance') {
    if (data) {
      renderOverview(data, { view: 'maintenance' });
      renderIntegrationMode(data);
      renderGrowth(data, { view: 'maintenance' });
    }
  }
  /* 顶栏账号选择与账号/额度区块统一只调用一次 plusPanel.render（修复 B14 双渲染）。 */
  if (data) {
    plusPanel.render(data, { view });
    if (view === 'accounts' && switching && state.key) void plusPanel.loadAccountQuotas?.();
    if (typeof enhancementsPanel !== 'undefined') enhancementsPanel?.render?.(data);
  }
}

function setView(view, { persist = true } = {}) {
  view = VIEW_ALIASES[view] || view;
  if (!VIEWS.includes(view)) view = 'overview';
  if (state.integrationModeConfirm && view !== 'maintenance') cancelIntegrationModeConfirm();
  state.view = view;
  if (document.body) document.body.dataset.view = view;
  VIEWS.forEach((name) => {
    const section = $('view-' + name);
    if (section) {
      section.hidden = name !== view;
      if (name === view) section.scrollTop = 0;
    }
    const nav = $('nav-' + name);
    if (nav) nav.setAttribute('aria-current', name === view ? 'page' : 'false');
  });
  const main = $('main');
  if (main) main.scrollTop = 0;
  if (dom.viewTitle) dom.viewTitle.textContent = VIEW_COPY[view].title;
  if (dom.viewLede) dom.viewLede.textContent = VIEW_COPY[view].lede;
  if (persist) {
    try { sessionStorage.setItem(VIEW_STORE, view); } catch { /* ignore */ }
  }
  state.composing = false;
  clearDisconnectConfirm();
  renderActiveView(view, state.data, { switching: true });
  if (state.data) {
    renderUpdates(state.data);
    renderHotpatch(state.data);
  }
}

/* ---------- 状态采纳与单次按视图渲染 ---------- */

function adoptState(next, { initial = false, external = false } = {}) {
  if (state.pendingService && next && typeof next === 'object') {
    next = {
      ...next,
      service: { ...next.service, ...state.pendingService, loginStartup: state.pendingService.enabled ? 'enabled' : 'manual' },
    };
    state.pendingService = null;
  }
  state.data = next;
  for (const v of VIEWS) {
    if (v !== state.view) state.dirtyViews.add(v);
  }
  state.conversationsStateChanged?.(next);
  state.whatsNewStateChanged?.(next);

  if (initial || !state.draft || !state.draftDirty) {
    state.draft = draftFromSaved(next);
    state.draftBaseEntity = draftFromSaved(next);
    state.draftBaseRevision = next.revision ?? null;
    state.draftDirty = false;
  } else {
    recomputeDraftDirty();
  }

  if (initial || (!state.conns.dirty && !state.conns.editing)) {
    state.conns.base = savedConnectionsSignature(next);
    state.conns.baseRevision = next.revision ?? null;
    state.conns.baseEntity = connectionDraftFrom(next);
    state.conns.draft = connectionDraftFrom(next);
    state.conns.dirty = false;
  } else {
    state.conns.dirty = connectionsDirty();
  }

  if (initial || !onboardTouched()) fillOnboardForm();

  if (external && !initial) state.stateReadSeq++;
  settlePending(next);
  stateSync.notifySnapshot(next);
}

function onboardTouched() {
  return state.onboard?.touched === true;
}

function clearOnboardSaveErrors() {
  if (!state.onboard || !Array.isArray(state.onboard.saveErrors) || !state.onboard.saveErrors.length) return;
  state.onboard.saveErrors = [];
  renderErrorList(dom.onboardSaveErrors, []);
}

function settlePending(next) {
  const op = next && next.operation;
  if (!state.pendingOpId || !op || op.id !== state.pendingOpId || isInFlight(op)) return;
  const action = state.pendingAction || op.action;
  state.pendingOpId = null;
  state.pendingAction = null;
  void confirmActionResult(action, op.id);
}

function isBusySyncNeeded(data) {
  if (!data) return false;
  if (isInFlight(data.operation)) return true;
  if (['checking', 'downloading', 'verifying', 'waiting_idle', 'applying', 'rolling_back'].includes(data.updates?.state)) return true;
  if (['checking', 'applying'].includes(data.hotpatch?.state)) return true;
  if (['pending', 'running'].includes(data.service?.operation?.phase)) return true;
  if (['syncing', 'scheduled'].includes(data.integration?.autoSync?.state)) return true;
  return false;
}

function renderAll() {
  if (!state.data) return;
  const view = state.view || 'overview';
  renderShell(state.data);
  renderOperation(state.data);
  renderActions(state.data);
  renderPreviewLifecycle(state.data);
  renderActiveView(view, state.data, { switching: false });
  reconcileGlobalBanners();
}

async function loadState({ silent = false, force = false } = {}) {
  if (!state.key) {
    showGate('missing');
    return false;
  }
  const seq = ++state.stateReadSeq;
  const epoch = state.stateReadEpoch;
  const key = state.key;
  const current = () => seq === state.stateReadSeq && epoch === state.stateReadEpoch && key === state.key;
  if (!silent && !state.started) renderLoading();

  try {
    const snap = await fetchStateSnapshot({ etag: force || !state.data ? '' : state.etag });
    if (!current()) return false;
    if (snap.etag) state.etag = snap.etag;

    if (snap.notModified && state.data) {
      state.reachable = true;
      state.lastSync = Date.now();
      setHidden(dom.conn, true);
      setText(dom.sync, '已同步 ' + fmtTime(state.lastSync));
      reconcileGlobalBanners();
      return true;
    }

    const next = snap.data;
    if (!next || next.schemaVersion !== 1) throw new ApiError('后台返回了无法识别的状态数据', 'SCHEMA', 200);
    if (current()) adoptState(next, { initial: !state.data });
    state.reachable = true;
    state.lastSync = Date.now();
    setHidden(dom.conn, true);
    if (!state.started) {
      state.started = true;
      dom.shell.hidden = false;
      dom.gate.hidden = true;
    }
    stateSync.setBusyMode(isBusySyncNeeded(state.data));
    renderAll();
    flushPendingUpdatesPanelReveal();
    if (!state.initialUpdateCheckDone) {
      state.initialUpdateCheckDone = true;
      maybeCheckUpdatesOnFocus();
      const conns = (state.data?.connections?.saved || state.data?.connections?.active || []).filter((r) => r && !r.legacy);
      const hasModels = Array.isArray(state.data?.models) && state.data.models.length > 0;
      const isFreshInstall = !conns.length && !hasModels && !isQuickstartDismissed();
      whatsNew.maybeAutoOpen(state.data, { isFreshInstall });
    }
    return true;
  } catch (error) {
    if (error && error.code === 'ABORTED') return false;
    if (!current()) return false;
    state.reachable = false;
    handleApiFailure(error);
    return false;
  }
}

function renderLoading() {
  if (dom.modelBody) {
    const tr = document.createElement('tr');
    const td = document.createElement('td');
    td.colSpan = 7;
    td.className = 'muted';
    td.textContent = '正在读取已启用模型…';
    tr.append(td);
    dom.modelBody.replaceChildren(tr);
  }
  setText(dom.recentEmpty, '正在读取运行状态…');
  setText(dom.factGateway, '读取中');
  setText(dom.factModels, '读取中');
  setText(dom.factConfig, '读取中');
  setText(dom.saVerdictWord, '读取中');
}

function handleApiFailure(error) {
  if (error.code === 'NO_KEY' || error.code === 'unauthorized') {
    clearKey();
    stopPolling();
    showGate(error.code === 'NO_KEY' ? 'missing' : 'expired');
    return;
  }
  if (error.code === 'origin_refused') {
    stopPolling();
    showGate('refused');
    return;
  }
  setHidden(dom.conn, false);
  setText(dom.connText, error.code === 'NETWORK'
    ? '暂未连上 KimiWork + 后台服务，服务可能已停止或正在重启，当前显示为最近一次状态。'
    : error.message || '读取状态失败，当前显示为最近一次状态。');
  setText(dom.sync, state.lastSync ? '上次同步 ' + fmtTime(state.lastSync) + ' · 连接中断' : '尚未连接');
  reconcileGlobalBanners();
  if (!state.data) {
    renderLoading();
    if (!state.started) {
      if (dom.shell) dom.shell.hidden = false;
      setHidden(dom.gate, true);
    }
  }
}

/* ---------- 100x 实时同步引擎（Bearer SSE + ETag/304 + 自适应降级轮询） ---------- */

function editingBusy() {
  const active = typeof document !== 'undefined' ? document.activeElement : null;
  const connEditing = Boolean(state.conns && state.conns.editing && active
    && ((dom.connEditor && typeof dom.connEditor.contains === 'function' && dom.connEditor.contains(active))
      || ['ce-name', 'ce-id', 'ce-base', 'ce-key'].includes(active.id)));
  const connPickerActive = Boolean(state.connPicker && state.connPicker.connectionId
    && (state.connPicker.loading || state.connPicker.saving
      || (dom.providerModal && !dom.providerModal.hidden && active && typeof dom.providerModal.contains === 'function' && dom.providerModal.contains(active))
      || (active && active.dataset && ('connPickerQuery' in active.dataset || 'connPickerItem' in active.dataset || 'connPickerCustomInput' in active.dataset))));
  const onboardQuickInput = Boolean(active && (active === dom.onboardCustomModelId || active === dom.onboardPresetQuery));
  const activeModal = active?.closest?.('.kwp-modal:not([hidden])') || null;
  // #enh-modal-extbridge saves controls immediately, keeps portInput guarded by
  // activeElement, and reuses checklist/select DOM in place, so focusing controls
  // there must not delay live SSE sync-status updates.
  const modalInputActive = Boolean(
    active && activeModal && activeModal.id !== 'enh-modal-extbridge'
    && ['INPUT', 'TEXTAREA', 'SELECT'].includes(active.tagName),
  );
  const extBridgeBusy = typeof enhancementsPanel !== 'undefined' && Boolean(enhancementsPanel?.isExtBridgeBusy?.());
  return Boolean(state.composing || state.modelsSaving || state.connsSaving || state.connDeletingId || state.subagentSaving
    || connPickerActive
    || onboardQuickInput
    || modalInputActive
    || extBridgeBusy
    || (state.onboard && (state.onboard.saving || state.onboard.busy)) || onboardEditingText()
    || (state.conns && state.conns.editing && (state.conns.editing.discovering || connEditing)));
}

let usageQuotaTimer = null;
function schedulePostRequestQuotaRefresh() {
  if (typeof document !== 'undefined' && document.hidden) return;
  if (!state.key) return;
  if (usageQuotaTimer !== null) {
    window.clearTimeout(usageQuotaTimer);
  }
  usageQuotaTimer = window.setTimeout(() => {
    usageQuotaTimer = null;
    if (typeof document !== 'undefined' && document.hidden) return;
    if (!state.key) return;
    void plusPanel.maybeRefreshQuota?.({ maxAgeMs: 4000, includeMagpie: state.view === 'usage' });
    if (state.view === 'accounts') {
      void plusPanel.refreshAccountQuotas?.({ force: true });
    } else if (state.view === 'usage') {
      void usagePanel.reload?.({ liveQuota: true });
    }
  }, 2500);
}

function handleSSEEvent(frame) {
  if (!frame) return;
  const payload = frame.data && typeof frame.data === 'object' ? frame.data : null;
  if (frame.event === 'state' && payload) {
    const topics = Array.isArray(payload.topics) ? payload.topics : [];
    if (payload.reloadUI === true && !state.hotpatchBusy) {
      if (typeof window !== 'undefined' && window.location && typeof window.location.reload === 'function') {
        showToast('界面资源已更新，正在刷新页面…', 'ok');
        window.setTimeout(() => window.location.reload(), 250);
        return;
      }
    }
    if (topics.includes('hotpatch') && !state.hotpatchBusy) {
      void loadProviders({ force: true });
    }
    if (topics.includes('usage') && (typeof document === 'undefined' || !document.hidden)) {
      if (state.view === 'overview') {
        void refreshOverviewToday({ force: true });
      }
      if (typeof schedulePostRequestQuotaRefresh === 'function') {
        schedulePostRequestQuotaRefresh();
      }
    }
  }
}

const stateSync = createStateSync({
  getKey: () => state.key,
  getEtag: () => state.etag,
  isEditingBusy: editingBusy,
  loadState: (opts) => loadState(opts),
  onEvent: handleSSEEvent,
  onAuthFailure: (code) => {
    if (code === 'origin_refused') {
      showGate('refused');
    } else {
      clearKey();
      showGate('expired');
    }
  },
});

function startPolling() {
  stateSync.start();
}

function stopPolling() {
  stateSync.stop();
  if (usageQuotaTimer !== null) {
    window.clearTimeout(usageQuotaTimer);
    usageQuotaTimer = null;
  }
  if (state.timer !== null) {
    window.clearInterval(state.timer);
    state.timer = null;
  }
}

/* ---------- 动作执行与结果提示 ---------- */

async function runAction(action, profileMode) {
  clearDisconnectConfirm();
  const data = state.data;
  if (!data || state.pendingAction) return;
  if (isInFlight(data.operation)) {
    showToast('当前已有操作正在进行，请等完成后再试。', 'error');
    return;
  }

  state.pendingAction = action;
  renderActions(data);

  try {
    const body = {
      id: actionUUID(),
      at: Date.now(),
      action,
      ...(action === 'disconnect-models' ? { removeDns: true } : {}),
      ...(profileMode ? { profileMode } : {}),
    };
    const res = await request(API.actions, { method: 'POST', body });
    const op = res && res.operation ? res.operation : null;
    const opId = op && op.id ? op.id : null;
    if (op) {
      state.pendingOpId = opId;
      adoptState({ ...state.data, operation: op }, { external: true });
      renderOperation(state.data);
      renderActions(state.data);
      stateSync.setBusyMode(isBusySyncNeeded(state.data));
    }
    const needsAutoLaunch = data?.integration?.desktop?.managed !== true && data?.kimiProcess?.running !== true;
    const submitted = action === 'launch-kimi'
      ? '正在打开 Kimi Work，请稍候…'
      : action === 'restart-kimi'
        ? '正在安全退出并重新打开 Kimi Work，约 2–3 秒…'
        : action === 'disconnect-models'
          ? (needsAutoLaunch
            ? '正在打开 Kimi Work 并断开连接恢复默认，请稍候…'
            : '正在断开与 Kimi 的连接并恢复默认…')
          : (action === 'connect-kimi' || action === 'prepare-native')
            ? (needsAutoLaunch
              ? '正在打开 Kimi Work 并同步你的模型，请稍候…'
              : '正在把你的模型同步到 Kimi Work，请稍候…')
            : action === 'recover-integration'
              ? '正在一键恢复连接：检查官方 Kimi、恢复环境并补齐第三方模型…'
              : '操作已提交，请稍候…';
    showToast(submitted, 'ok');
    await loadState({ silent: true, force: true });
  } catch (error) {
    if (error.code === 'NO_KEY' || error.code === 'unauthorized') {
      clearKey();
      stopPolling();
      showGate('expired');
      return;
    }
    if (error.code === 'origin_refused') {
      stopPolling();
      showGate('refused');
      return;
    }
    if (error.status === 0) {
      setHidden(dom.conn, false);
      setText(dom.connText, '暂未连上后台服务，操作结果尚未确认。请点击右上角「刷新」确认状态。');
      reconcileGlobalBanners();
      showToast('操作结果尚未确认，请先刷新页面确认状态。', 'error');
      return;
    }
    showToast(error.message || '操作未能完成，请重试。', 'error');
    await loadState({ silent: true, force: true });
  } finally {
    if (state.pendingAction === action) state.pendingAction = null;
    if (state.data) renderActions(state.data);
  }
}

async function confirmActionResult(action, opId) {
  if (!opId) return;
  const op = state.data && state.data.operation;
  if (!op || op.id !== opId || isInFlight(op)) return;

  const failed = op.state === 'failed' || op.state === 'unavailable' || op.state === 'interrupted';

  if (action === 'copy-token') {
    if (op.state === 'copied') showToast('已复制到剪贴板。', 'ok');
    else if (failed) showToast('复制未完成：' + (ACTION_STATE[op.state] || op.state) + (op.reason ? '（' + reasonText(op.reason) + '）' : ''), 'error');
    return;
  }

  if (action === 'check-upstream') {
    if (op.state === 'passed') {
      const diag = (state.data.diagnostics && state.data.diagnostics.upstream) || {};
      showToast('连接测试通过' + (typeof diag.modelCount === 'number' ? '，获取到 ' + diag.modelCount + ' 个模型' : '') + '。', 'ok');
    } else if (op.state === 'failed') {
      showToast('连接测试失败：' + (reasonText(op.reason) || '无法连接到服务商') + '。', 'error');
    }
    return;
  }

  if (action === 'check-compat') {
    if (op.state === 'verified') showToast('兼容检查通过：当前 Kimi 版本可正常使用。', 'ok');
    else if (op.state === 'incompatible') showToast('兼容检查未通过：当前 Kimi 版本暂不兼容，请检查更新。', 'error');
    else if (op.state === 'unverified' || op.state === 'unavailable') showToast('兼容检查未完成：' + (reasonText(op.reason) || '未找到 Kimi 安装目录') + '。', 'error');
    return;
  }

  if (failed && action === 'open-work') {
    showToast('未能自动打开 Work 页面，请手动切到 Kimi 窗口的 Work 视图，或在「设置 → 接入模式」检查连接。', 'error');
    return;
  }

  if (action === 'disconnect-models' && op.state === 'removed') {
    const dnsWarning = op.result && op.result.dnsWarning;
    if (dnsWarning === 'setup_cancelled') {
      showToast('已断开与 Kimi 的连接并恢复默认；系统授权已取消，本机域名规则保留未清理。你的服务商配置仍安全保留。', 'warn');
    } else if (dnsWarning) {
      showToast('已断开与 Kimi 的连接并恢复默认；本机域名规则未完全清理（' + (reasonText(dnsWarning) || dnsWarning) + '）。你的服务商配置仍保留。', 'warn');
    } else {
      showToast('已断开与 Kimi 的连接并恢复默认，你在本软件保存的服务商和模型仍保留。', 'ok');
    }
    return;
  }

  if (action === 'recover-integration' && ['prepared', 'applied', 'done', 'synced', 'ready'].includes(op.state)) {
    showToast('一键恢复连接已完成，现在可以在 Kimi Work 中使用第三方模型。', 'ok');
    return;
  }

  if (failed) {
    const detailReason = (op.reason && op.reason !== 'operation_failed')
      ? op.reason
      : ((op.result && typeof op.result.reason === 'string' && op.result.reason) || op.reason || '');
    showToast((ACTION_LABEL[action] || action) + '未完成：' + (ACTION_STATE[op.state] || op.state) + (detailReason ? '（' + reasonText(detailReason) + '）' : ''), 'error');
    return;
  }

  if (op.state === 'waiting-kimi-exit') {
    showToast('检测到你是从桌面直接打开的 Kimi，点击「重启并连接 Kimi」即可同步模型。', 'error');
  } else if (op.state === 'waiting-login') {
    showToast('Kimi 已打开，请先在 Kimi 窗口完成账号登录再继续。', 'warn');
  } else if (op.state === 'requires-restart') {
    showToast('模型配置已写入，等当前对话结束后点「重启并连接 Kimi」即可生效。', 'warn');
  }
}

async function handleSaveFailure(error, context) {
  if (error.code === 'NO_KEY' || error.code === 'unauthorized') {
    clearKey();
    stopPolling();
    showGate('expired');
    return;
  }
  if (error.code === 'origin_refused') {
    stopPolling();
    showGate('refused');
    return;
  }
  if (error.status === 0) {
    setHidden(dom.conn, false);
    setText(dom.connText, '暂未连上后台服务，修改结果尚未确认。请先点击右上角「刷新」查看状态。');
    reconcileGlobalBanners();
    showToast('修改结果尚未确认，请先刷新页面查看状态。', 'error');
    return;
  }

  if (error.status === 409 && (error.code === 'configuration_conflict' || error.code === 'configuration_changed' || error.code === 'configuration_unavailable')) {
    await loadState({ silent: true, force: true });
    if (error.code === 'configuration_conflict') {
      if (context === 'models' && state.editor) {
        const differences = modelThreeWayDiff(state.editor);
        state.editor.conflict = { differences };
        state.editor.serverErrors = ['配置刚刚在其他地方被修改，请核对下方差异后再重新保存。',
          ...differences.map((row) => row.label + '：原值 ' + diffValue(row.base)
            + '；最新值 ' + diffValue(row.live) + '；你的修改 ' + diffValue(row.draft))];
        renderEditor();
      }
      showToast('配置刚刚在其他地方被修改，已刷新最新状态；你正在编辑的内容已保留。', 'error');
      return;
    }
    showToast(error.message, 'error');
    return;
  }

  if (error.status === 400 || (error.status === 409 && Array.isArray(error.models) && error.models.length)) {
    if (context === 'subagents') {
      state.subagentErrors = [error.message];
      renderSubagents();
      showToast(error.message, 'error');
      return;
    }
    if (context === 'models' && state.editor) {
      state.editor.serverErrors = [formatApiErrorWithModels(error)];
      renderEditor();
      return;
    }
    if (context === 'connections' && dom.connsErrors) {
      const msg = formatApiErrorWithModels(error);
      setConnErrors([msg]);
      renderConnections();
      showToast(msg, 'error');
      return;
    }
    if (context === 'onboard') {
      const msg = formatApiErrorWithModels(error);
      state.onboard.saveErrors = [msg];
      renderErrorList(dom.onboardSaveErrors, state.onboard.saveErrors);
      showToast(msg, 'error');
      return;
    }
    showToast(formatApiErrorWithModels(error), 'error');
    return;
  }

  if (error.saved) {
    await loadState({ silent: true, force: true });
    showToast(error.message + '（修改已保存）', 'error');
    return;
  }

  showToast(error.message || '保存失败，请重试。', 'error');
  await loadState({ silent: true, force: true });
}

async function saveAutoTakeover(enabled) {
  const nextEnabled = Boolean(enabled);
  const data = state.data;
  if (!data || !data.revision || state.autoTakeoverSaving) {
    if (dom.autoTakeoverEnabled) dom.autoTakeoverEnabled.checked = data?.autoTakeover === true;
    return false;
  }
  const previous = data.autoTakeover === true;
  const reqKey = state.key;
  state.autoTakeoverSaving = true;
  renderAutoTakeover(state.data);
  try {
    const result = await request(API.autoTakeover, {
      method: 'POST',
      body: { revision: data.revision, enabled: nextEnabled },
    });
    if (state.key !== reqKey) return false;
    state.autoTakeoverSaving = false;
    if (result?.state) {
      adoptState(result.state, { external: true });
      renderAll();
    } else {
      renderAutoTakeover(state.data);
    }
    showToast(nextEnabled ? '已开启自动保持连接' : '已关闭自动保持连接', 'ok');
    return true;
  } catch (error) {
    if (state.key !== reqKey) return false;
    state.autoTakeoverSaving = false;
    if (dom.autoTakeoverEnabled) dom.autoTakeoverEnabled.checked = previous;
    renderAutoTakeover(state.data);
    await handleSaveFailure(error, 'auto-takeover');
    return false;
  }
}

async function saveDesktopLauncher(enabled) {
  const nextEnabled = Boolean(enabled);
  const data = state.data;
  if (!data || state.desktopLauncherSaving) {
    if (dom.desktopLauncherEnabled) dom.desktopLauncherEnabled.checked = data?.desktopLauncher?.enabled === true;
    return false;
  }
  const previous = data?.desktopLauncher?.enabled === true;
  const reqKey = state.key;
  state.desktopLauncherSaving = true;
  renderDesktopLauncher(state.data);
  try {
    const result = await request(API.desktopLauncher, {
      method: 'POST',
      body: { enabled: nextEnabled },
    });
    if (state.key !== reqKey) return false;
    state.desktopLauncherSaving = false;
    if (result?.state) {
      adoptState(result.state, { external: true });
      renderAll();
    } else {
      renderDesktopLauncher(state.data);
    }
    const isWin = (result?.desktopLauncher?.kind || data?.desktopLauncher?.kind) === 'windows_shortcut';
    showToast(
      nextEnabled
        ? (isWin ? '已将桌面 Kimi 图标设为直连启动' : '已生成「Kimi（直连）.app」，可拖入程序坞使用')
        : (isWin ? '已还原桌面原版 Kimi 图标' : '已移除「Kimi（直连）.app」'),
      'ok',
    );
    return true;
  } catch (error) {
    if (state.key !== reqKey) return false;
    state.desktopLauncherSaving = false;
    if (dom.desktopLauncherEnabled) dom.desktopLauncherEnabled.checked = previous;
    renderDesktopLauncher(state.data);
    await handleSaveFailure(error, 'desktop-launcher');
    return false;
  }
}

async function revealDesktopLauncher() {
  try {
    await request(API.desktopLauncherReveal, { method: 'POST', body: {} });
  } catch (error) {
    showToast(error?.message || '无法打开图标所在位置。', 'error');
  }
}

/* ---------- 统一断开确认（使用 ui-primitives InlineConfirm） ---------- */

function clearDisconnectConfirm() {
  state.disconnectConfirm = null;
  closeConfirm('disconnect-models', { restoreFocus: false, silent: true });
  for (const id of ['workspace-disconnect-confirm', 'native-disconnect-confirm']) {
    const box = $(id);
    if (box) setHidden(box, true);
  }
}

function requestDisconnectConfirm(button) {
  const targetId = (button && button.dataset && button.dataset.confirmTarget) || 'workspace-disconnect-confirm';
  const box = $(targetId);
  clearDisconnectConfirm();
  if (!box) return false;
  const directNote = state.data?.integrationMode === 'direct' ? '直连模式写入的本机域名规则会保留。' : '';
  const profileMode = button?.dataset?.profileMode;
  state.disconnectConfirm = { targetId };
  openConfirm({
    host: box,
    key: 'disconnect-models',
    trigger: button,
    tone: 'danger',
    title: '确定要断开连接并还原 Kimi 吗？',
    body: '这会把 Kimi 恢复为未连接时的原始状态，不会影响你的官方登录、历史对话，也不会删除你在本软件保存的服务商和模型。' + directNote + '随时可以一键重新连接。',
    confirmLabel: '确认断开并还原',
    cancelLabel: '取消',
    confirmDataset: { disconnectConfirm: 'confirm' },
    cancelDataset: { disconnectConfirm: 'cancel' },
    timeoutMs: 10_000,
    onConfirm: () => {
      state.disconnectConfirm = null;
      return runAction('disconnect-models', profileMode);
    },
    onCancel: () => {
      state.disconnectConfirm = null;
    },
  });
  return true;
}

function refreshServiceStatus() {
  if (!state.key) return;
  const epoch = state.stateReadEpoch;
  const key = state.key;
  request('/api/service').then((result) => {
    if (!result?.service || epoch !== state.stateReadEpoch || key !== state.key) return;
    if (!state.data) {
      state.pendingService = result.service;
      return;
    }
    state.pendingService = null;
    state.data.service = { ...state.data.service, ...result.service, loginStartup: result.service.enabled ? 'enabled' : 'manual' };
    renderPreviewLifecycle(state.data);
  }).catch(() => {});
}

/* ---------- 窗口聚焦静默更新检查 ---------- */

const FOCUS_UPDATE_MIN_INTERVAL_MS = 60_000;
const FOCUS_UPDATE_STALE_MS = 30 * 60 * 1000;
const FOCUS_UPDATE_BUSY_STATES = ['checking', 'downloading', 'verifying', 'downloaded', 'applying', 'rolling_back', 'waiting_idle'];

function focusUpdateDue(updates, now) {
  if (!updates || typeof updates !== 'object') return false;
  if (updates.autoCheck === false) return false;
  if (updates.state === 'local') return false;
  if (FOCUS_UPDATE_BUSY_STATES.includes(updates.state)) return false;
  if (now - Number(state.lastFocusUpdateCheckAt || 0) <= FOCUS_UPDATE_MIN_INTERVAL_MS) return false;
  const last = Date.parse(updates.lastCheckedAt || '');
  if (Number.isFinite(last) && (now - last) <= FOCUS_UPDATE_STALE_MS) return false;
  return true;
}

async function runFocusUpdateCheck() {
  try {
    const result = await request(API.updatesCheck, { method: 'POST', body: {} });
    if (result?.updates && state.data) {
      state.data.updates = result.updates;
      renderUpdates(state.data);
    }
    await loadState({ silent: true, force: true });
  } catch { /* 静默检查不打扰用户 */ }
}

function maybeCheckUpdatesOnFocus({ now = Date.now() } = {}) {
  if (!state.key || !state.data?.updates) return false;
  if (!focusUpdateDue(state.data.updates, now)) return false;
  state.lastFocusUpdateCheckAt = now;
  void runFocusUpdateCheck();
  return true;
}

let pendingUpdatesPanelReveal = false;

function openUpdatesPanel() {
  setView('maintenance');
  setSubtab('maintenance', 'updates');
  const revealed = typeof dom.shell === 'undefined' || !dom.shell || dom.shell.hidden !== true;
  if (!revealed) {
    pendingUpdatesPanelReveal = true;
    return;
  }
  const panel = $('update-panel');
  if (panel) {
    for (let node = panel; node; node = node.parentElement) {
      if (node.dataset && node.dataset.subtabGroup && node.dataset.subtabPane) {
        setSubtab(node.dataset.subtabGroup, node.dataset.subtabPane);
      }
      if (node.tagName === 'DETAILS') node.open = true;
    }
    scrollMainToElement(panel);
  }
  const check = $('upd-check');
  if (check && typeof check.focus === 'function') check.focus({ preventScroll: true });
}

function flushPendingUpdatesPanelReveal() {
  if (!pendingUpdatesPanelReveal) return;
  if (!dom.shell || dom.shell.hidden === true) return;
  pendingUpdatesPanelReveal = false;
  openUpdatesPanel();
}

/* ---------- 事件绑定 ---------- */

function bindEvents() {
  conversationsPanel = mountConversationsPage();
  state.conversationsStateChanged = conversationsPanel.onState;
  if (state.view === 'conversations' && state.key) conversationsPanel.show();
  enhancementsPanel = mountEnhancements({
    onAdoptState: (next, opts) => {
      adoptState(next, opts);
      renderAll();
    },
    onRefresh: (opts) => loadState(opts),
    onRunAction: (action) => runAction(action),
    onExtBridgeIdle: () => stateSync.flushPendingRefresh(),
  });
  whatsNew = mountWhatsNew({
    onNavigate: (view, modal, control) => {
      if (view === 'models' && modal === 'add-provider') return openOnboardWizard();
      setView(view);
      if (control) revealWorkspaceSection(control, { focusId: control });
      if (modal && typeof enhancementsPanel?.openModal === 'function') {
        enhancementsPanel.openModal(modal);
      }
    },
  });
  state.whatsNewStateChanged = whatsNew.onState;
  $('topbar-whatsnew')?.addEventListener('click', () => whatsNew.open(0));
  $('settings-open-whatsnew')?.addEventListener('click', () => whatsNew.open(0));

  const diagModal = $('diagnostics-modal');
  const openDiagnosticsModal = () => {
    if (state.data) renderOverview(state.data, { view: 'maintenance' });
    setHidden(diagModal, false);
  };
  const closeDiagnosticsModal = () => setHidden(diagModal, true);
  $('diagnostics-open-modal')?.addEventListener('click', openDiagnosticsModal);
  $('diagnostics-modal-close')?.addEventListener('click', closeDiagnosticsModal);
  diagModal?.addEventListener('click', (event) => {
    if (event.target === diagModal) closeDiagnosticsModal();
  });

  const autostartToggle = $('service-autostart-toggle');
  autostartToggle?.addEventListener('change', async () => {
    const nextEnabled = Boolean(autostartToggle.checked);
    autostartToggle.disabled = true;
    try {
      await previewServiceAction(nextEnabled ? 'enable-login-service' : 'disable-login-service');
    } catch (error) {
      autostartToggle.checked = !nextEnabled;
      showToast(error.message || '后台服务操作未完成，当前运行状态未改变。', 'error');
    } finally {
      if (state.data) renderPreviewLifecycle(state.data);
      else autostartToggle.disabled = false;
    }
  });

  VIEWS.forEach((view) => {
    const button = $('nav-' + view);
    if (button) button.addEventListener('click', () => setView(view));
  });

  document.querySelectorAll('[data-subtab-group][data-subtab]').forEach((button) => {
    button.addEventListener('click', () => setSubtab(button.dataset.subtabGroup, button.dataset.subtab));
    button.addEventListener('keydown', (event) => {
      const group = button.dataset.subtabGroup;
      const tabs = Array.from(document.querySelectorAll(`[data-subtab-group="${group}"][data-subtab]`));
      const index = tabs.indexOf(button);
      if (index < 0 || !tabs.length) return;
      let nextIndex = -1;
      if (event.key === 'ArrowRight') nextIndex = (index + 1) % tabs.length;
      else if (event.key === 'ArrowLeft') nextIndex = (index - 1 + tabs.length) % tabs.length;
      else if (event.key === 'Home') nextIndex = 0;
      else if (event.key === 'End') nextIndex = tabs.length - 1;
      if (nextIndex < 0) return;
      event.preventDefault();
      const target = tabs[nextIndex];
      setSubtab(group, target.dataset.subtab);
      if (typeof target.focus === 'function') target.focus();
    });
  });

  dom.restartBannerLink?.addEventListener('click', () => {
    const action = dom.restartBannerLink.dataset.bannerAction || 'restart-kimi';
    if (action === 'models') {
      setView('models');
      revealWorkspaceSection('restart-panel');
      return;
    }
    void runAction('restart-kimi');
  });

  $('budget-banner-link')?.addEventListener('click', () => {
    setView('usage');
    const tab = $('usage-tab-budget');
    tab?.click();
    tab?.focus();
  });

  $('overview-details')?.addEventListener('click', () => { setView('maintenance'); revealWorkspaceSection('native-panel'); });
  dom.overviewSwitchMode?.addEventListener('click', () => { setView('maintenance'); revealWorkspaceSection('native-panel'); });
  $('diagnostics-export')?.addEventListener('click', () => { void exportDiagnostics(); });
  $('compat-details-link')?.addEventListener('click', () => {
    setView('maintenance');
    setSubtab('maintenance', 'updates');
    openDiagnosticsModal();
  });
  dom.compatCheckUpdates?.addEventListener('click', () => { void checkCompatUpdates(); });
  dom.compatCopyFingerprint?.addEventListener('click', () => { void copyCompatFingerprint(state.data); });
  $('diag-compat-check-updates')?.addEventListener('click', () => { void checkCompatUpdates(); });
  $('diag-compat-copy-fingerprint')?.addEventListener('click', () => { void copyCompatFingerprint(state.data); });

  dom.hotpatchBannerApply?.addEventListener('click', () => {
    void hotpatchAction('apply').catch((error) => showToast(error.message || '应用补丁失败，当前版本不受影响。', 'error'));
  });
  dom.hotpatchBannerOpen?.addEventListener('click', () => { setView('maintenance'); revealWorkspaceSection('hotpatch-panel'); });
  dom.hotpatchBannerDismiss?.addEventListener('click', () => {
    dismissBanner('hotpatch', state.data?.hotpatch?.available?.bundleVersion || '*');
  });
  dom.updateBannerDismiss?.addEventListener('click', () => {
    dismissBanner('update', state.data?.updates?.available?.version || '*');
  });

  dom.overviewOpenModels?.addEventListener('click', () => setView('models'));
  dom.overviewOpenSubagents?.addEventListener('click', () => { setView('models'); revealWorkspaceSection('sa-target-panel'); });
  dom.overviewOpenUsage?.addEventListener('click', () => setView('usage'));
  dom.overviewIssueAction?.addEventListener('click', () => runOverviewIssueAction(state.overviewIssueAction));
  dom.overviewIssueSecondary?.addEventListener('click', () => runOverviewIssueAction(state.overviewIssueSecondaryAction));
  dom.quickstartToggle?.addEventListener('click', toggleQuickstartGuide);
  dom.quickstartDismiss?.addEventListener('click', dismissQuickstartGuide);

  $('quickstart-step-1-action')?.addEventListener('click', () => {
    const hasModels = Array.isArray(state.data?.models) && state.data.models.length > 0;
    if (hasModels) {
      setView('models');
      revealWorkspaceSection('catalog-panel');
    } else {
      openOnboardWizard();
    }
  });
  $('quickstart-step-2-action')?.addEventListener('click', () => { setView('maintenance'); revealWorkspaceSection('native-panel'); });
  $('quickstart-step-2-mode')?.addEventListener('click', () => { setView('maintenance'); revealWorkspaceSection('native-panel'); });
  $('quickstart-step-3-action')?.addEventListener('click', () => { setView('models'); revealWorkspaceSection('sa-target-panel'); });
  $('settings-reopen-guide')?.addEventListener('click', () => { reopenQuickstartGuide(); setView('overview'); });
  document.querySelectorAll('[data-section]').forEach((button) => {
    button.addEventListener('click', () => revealWorkspaceSection(button.dataset.section));
  });
  $('brand-home')?.addEventListener('click', () => setView('overview'));

  dom.refresh?.addEventListener('click', async () => {
    dom.refresh.disabled = true;
    dom.refresh.classList?.add('is-spinning');
    try {
      const tasks = [loadState({ force: true }), refreshOverviewToday({ force: true })];
      if (state.view === 'usage') tasks.push(usagePanel.reload({ liveQuota: true }));
      if (state.view === 'conversations') tasks.push(conversationsPanel.refresh());
      if (state.view === 'accounts') tasks.push(plusPanel.loadAccountQuotas?.({ force: true }));
      if (plusPanel && typeof plusPanel.refresh === 'function') tasks.push(plusPanel.refresh({ live: true }));
      await Promise.all(tasks);
    } finally {
      dom.refresh.classList?.remove('is-spinning');
      dom.refresh.disabled = false;
    }
  });

  dom.connRetry?.addEventListener('click', async () => {
    dom.connRetry.disabled = true;
    const ok = await loadState({ force: true });
    if (ok && !stateSync.isRunning()) startPolling();
    dom.connRetry.disabled = false;
  });

  dom.gateRetry?.addEventListener('click', async () => {
    dom.gateRetry.disabled = true;
    const key = readKey();
    if (key) {
      state.key = key;
      const ok = await loadState({ force: true });
      if (ok) startPolling();
      else showGate(state.reachable === false ? 'missing' : 'expired');
    } else {
      showGate('missing');
    }
    dom.gateRetry.disabled = false;
  });

  for (const [id, action] of Object.entries({
    'daemon-restart': 'restart-daemon',
    'service-register': 'register-service',
    'service-enable': 'enable-login-service',
    'service-disable': 'disable-login-service',
    'service-stop': 'stop-service',
    'service-uninstall': 'uninstall-service',
  })) {
    const button = $(id);
    if (button) button.addEventListener('click', async () => {
      button.disabled = true;
      try { await previewServiceAction(action); }
      catch (error) { showToast(error.message || '后台服务操作未完成，当前运行状态未改变。', 'error'); }
      finally {
        if (state.data) renderPreviewLifecycle(state.data);
        else button.disabled = false;
      }
    });
  }

  $('migration-top-banner-link')?.addEventListener('click', () => { setView('maintenance'); revealWorkspaceSection('migration-banner'); });
  $('update-top-banner-link')?.addEventListener('click', () => openUpdatesPanel());
  dom.updateBannerPrimary?.addEventListener('click', async () => {
    const action = dom.updateBannerPrimary.dataset.updateAction || 'download';
    dom.updateBannerPrimary.disabled = true;
    try { await updateAction(action, {}); }
    catch (error) { showToast(error.message || '更新操作未能启动，当前版本不受影响。', 'error'); }
    finally {
      if (state.data) renderUpdates(state.data);
      else dom.updateBannerPrimary.disabled = false;
    }
  });
  dom.updateBannerNotes?.addEventListener('click', () => {
    if (typeof window.__kwpOpenUpdates === 'function') window.__kwpOpenUpdates();
    else openUpdatesPanel();
  });

  const updReleaseLink = $('upd-release-link');
  updReleaseLink?.addEventListener('click', async (event) => {
    event.preventDefault();
    if (updReleaseLink.dataset.busy === 'true') return;
    updReleaseLink.dataset.busy = 'true';
    try {
      await request('/api/updates/open-release', { method: 'POST', body: {} });
    } catch (error) {
      showToast(error.message || '未能打开系统默认浏览器，请手动访问更新说明页。', 'error');
    } finally {
      delete updReleaseLink.dataset.busy;
    }
  });

  const bindUpdateBtn = (id, endpoint, okMsg, failMsg) => {
    const btn = $(id);
    if (!btn) return;
    btn.addEventListener('click', async () => {
      btn.disabled = true;
      try { await updateAction(endpoint, {}, okMsg); }
      catch (error) { showToast(error.message || failMsg, 'error'); }
      finally {
        if (state.data) renderUpdates(state.data);
        else btn.disabled = false;
      }
    });
  };
  bindUpdateBtn('upd-check', '/api/updates/check', '', '检查更新失败，当前版本不受影响。');
  bindUpdateBtn('upd-download', '/api/updates/download', '', '未能启动更新下载。');
  bindUpdateBtn('upd-cancel', '/api/updates/cancel', '已取消当前更新。', '取消更新未成功。');
  bindUpdateBtn('upd-rollback', '/api/updates/rollback', '', '未能启动版本恢复。');

  const updChannel = $('upd-channel');
  updChannel?.addEventListener('change', async () => {
    try {
      await updateAction('/api/updates/settings', { channel: updChannel.value }, '更新渠道已保存，正在检查该渠道更新…');
      await updateAction('/api/updates/check', {}, '');
    } catch (error) { showToast(error.message || '保存更新渠道失败。', 'error'); }
  });
  const updAutoCheck = $('upd-auto-check');
  updAutoCheck?.addEventListener('change', async () => {
    try {
      await updateAction('/api/updates/settings', { autoCheck: updAutoCheck.checked },
        updAutoCheck.checked ? '已开启自动检查更新。' : '已关闭自动检查更新。');
    } catch (error) { showToast(error.message || '保存自动检查设置失败。', 'error'); }
  });

  dom.hpCheck?.addEventListener('click', () => {
    void hotpatchAction('check').catch((error) => showToast(error.message || '检查补丁更新失败，当前运行不受影响。', 'error'));
  });
  dom.hpApply?.addEventListener('click', () => {
    void hotpatchAction('apply').catch((error) => showToast(error.message || '应用补丁失败，当前运行不受影响。', 'error'));
  });
  dom.hpRollback?.addEventListener('click', () => {
    void hotpatchAction('rollback').catch((error) => showToast(error.message || '恢复内置默认失败，当前运行不受影响。', 'error'));
  });

  const migrationResume = $('migration-resume');
  migrationResume?.addEventListener('click', async () => {
    migrationResume.disabled = true;
    try {
      const result = await request('/api/migration/resume', { method: 'POST', body: {} });
      if (result.state) {
        adoptState(result.state, { external: true });
        renderAll();
      } else {
        await loadState({ silent: true, force: true });
      }
      if (result.migration?.status === 'completed') showToast('旧版本密钥已迁移并确认完成。', 'ok');
      else showToast('仍有部分旧密钥需要系统授权，请在系统弹窗点允许后重试。', 'error');
    } catch (error) {
      showToast(error.message || '密钥迁移未能完成，原数据不受影响。', 'error');
    } finally {
      migrationResume.disabled = false;
    }
  });

  dom.theme?.addEventListener('change', () => applyTheme(dom.theme.value));
  dom.sidebarSkinSwitch?.addEventListener('click', (event) => {
    const btn = event.target?.closest?.('[data-skin-choice]');
    if (btn) applySkin(btn.dataset.skinChoice);
  });
  dom.appearanceThemeGroup?.addEventListener('click', (event) => {
    const btn = event.target?.closest?.('[data-theme-choice]');
    if (btn) applyTheme(btn.dataset.themeChoice);
  });
  dom.appearanceSkinGroup?.addEventListener('click', (event) => {
    const btn = event.target?.closest?.('[data-skin-choice]');
    if (btn) applySkin(btn.dataset.skinChoice);
  });
  dom.overviewOpenAccounts?.addEventListener('click', () => setView('accounts'));
  dom.contextPresets?.addEventListener('click', (event) => {
    const btn = event.target?.closest?.('[data-context-preset]');
    if (btn && !btn.disabled) {
      void saveContextPolicy(btn.dataset.contextPreset).then(() => {
        if (state.data) enhancementsPanel.render(state.data);
      });
    }
  });
  dom.modelProviderFilters?.addEventListener('click', (event) => {
    const chip = event.target?.closest?.('[data-provider-filter]');
    if (!chip) return;
    state.providerFilter = chip.dataset.providerFilter || '';
    renderModels();
  });
  dom.onboardModalClose?.addEventListener('click', () => {
    if (dom.onboardDisclosure) dom.onboardDisclosure.open = false;
  });
  dom.onboardDisclosure?.addEventListener('click', (event) => {
    if (event.target === dom.onboardDisclosure && dom.onboardDisclosure.open) {
      dom.onboardDisclosure.open = false;
    }
  });
  dom.onboardBatchPresets?.addEventListener('click', (event) => {
    const btn = event.target?.closest?.('[data-batch-tokens]');
    if (!btn || !dom.onboardBatchContext) return;
    dom.onboardBatchContext.value = btn.dataset.batchTokens || '';
    applyOnboardBatchContext();
  });
  dom.autoTakeoverEnabled?.addEventListener('change', () => { void saveAutoTakeover(dom.autoTakeoverEnabled.checked); });
  dom.desktopLauncherEnabled?.addEventListener('change', () => { void saveDesktopLauncher(dom.desktopLauncherEnabled.checked); });
  dom.desktopLauncherReveal?.addEventListener('click', () => { void revealDesktopLauncher(); });

  const onIntegrationModeSaved = (next) => {
    adoptState(next, { external: true });
    renderAll();
  };
  dom.integrationModeGroup?.addEventListener('change', (event) => {
    const target = event.target;
    if (target?.name === 'integration-mode') requestIntegrationModeConfirm(target.value, { onSaved: onIntegrationModeSaved });
  });
  dom.integrationModeCancel?.addEventListener('click', () => cancelIntegrationModeConfirm({ restoreFocus: true }));
  dom.integrationModeSubmit?.addEventListener('click', () => { void confirmIntegrationMode({ onSaved: onIntegrationModeSaved }); });

  /* 子代理设置 */
  dom.saModes?.addEventListener('change', (event) => {
    const target = event.target;
    if (!target || target.name !== 'mode') return;
    setMode(['force', 'pool'].includes(target.value) ? target.value : 'inherit');
  });
  dom.saModel?.addEventListener('change', () => pickModel(dom.saModel.value));
  dom.saEffort?.addEventListener('change', () => pickEffort(dom.saEffort.value));
  dom.saRoleDefault?.addEventListener('change', () => pickRoleDefault(dom.saRoleDefault.value));
  dom.saRolePlan?.addEventListener('change', () => pickRoleModel('plan', dom.saRolePlan.value));
  dom.saRoleCoder?.addEventListener('change', () => pickRoleModel('coder', dom.saRoleCoder.value));
  dom.saRoleExplore?.addEventListener('change', () => pickRoleModel('explore', dom.saRoleExplore.value));
  dom.saPoolDefault?.addEventListener('change', () => pickPoolDefault(dom.saPoolDefault.value));
  dom.saPoolAdd?.addEventListener('change', () => {
    const usable = Boolean(state.data && configReady(state.data)) && !isInFlight(state.data.operation);
    if (dom.saPoolAppend) dom.saPoolAppend.disabled = !usable || !dom.saPoolAdd.value || state.subagentSaving;
  });
  dom.saPoolAppend?.addEventListener('click', () => {
    const id = dom.saPoolAdd ? dom.saPoolAdd.value : '';
    const description = dom.saPoolDesc ? dom.saPoolDesc.value : '';
    if (!id) return;
    appendPoolModel(id, description);
    if (dom.saPoolDesc) dom.saPoolDesc.value = '';
  });
  dom.saPoolList?.addEventListener('click', (event) => {
    const node = event.target?.closest?.('[data-pool-remove]');
    if (node) removePoolModel(node.dataset.poolRemove);
  });
  dom.saReset?.addEventListener('click', discardDraft);
  dom.saSave?.addEventListener('click', saveSubagentTarget);
  dom.saCapabilityNext?.addEventListener('click', () => { setView('models'); revealWorkspaceSection('catalog-panel'); });

  /* 模型列表与编辑器 */
  dom.modelQ?.addEventListener('input', () => {
    state.query = dom.modelQ.value;
    setHidden(dom.modelQClear, !state.query);
    renderModels();
  });
  dom.modelQ?.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && state.query) {
      event.stopPropagation();
      clearModelQuery();
    }
  });
  dom.modelQClear?.addEventListener('click', clearModelQuery);
  dom.filterAll?.addEventListener('click', () => onModelFilter('all'));
  dom.filterVision?.addEventListener('click', () => onModelFilter('vision'));
  dom.filterTools?.addEventListener('click', () => onModelFilter('tools'));
  dom.filterReasoning?.addEventListener('click', () => onModelFilter('reasoning'));
  dom.modelEmptyReset?.addEventListener('click', () => {
    state.query = '';
    state.providerFilter = '';
    if (dom.modelQ) dom.modelQ.value = '';
    setHidden(dom.modelQClear, true);
    onModelFilter('all');
    dom.modelQ?.focus?.();
  });
  dom.modelNew?.addEventListener('click', () => {
    const named = (state.conns?.draft || []).filter((row) => row && !row.legacy);
    if (named.length) {
      const targetId = (state.providerFilter && named.some((row) => row.id === state.providerFilter))
        ? state.providerFilter
        : named[0].id;
      openConnectionModelPicker(targetId);
    } else {
      openOnboardWizard();
    }
  });

  dom.modelBody?.addEventListener('click', (event) => {
    const node = event.target?.closest?.('button');
    if (!node) return;
    if (node.dataset.rowSpeed) {
      void testModelSpeed(node.dataset.rowSpeed);
      return;
    }
    if (node.dataset.rowEdit) {
      if (state.editor?.originalId === node.dataset.rowEdit) {
        closeEditor(false);
        return;
      }
      const model = findModel(node.dataset.rowEdit);
      if (model) openEditor(model);
      return;
    }
    if (node.dataset.rowDelete === 'ask') {
      state.deleteId = node.dataset.modelId;
      renderModels();
      return;
    }
    if (node.dataset.rowDelete === 'cancel') {
      state.deleteId = null;
      renderModels();
      return;
    }
    if (node.dataset.rowDelete === 'confirm') {
      const id = node.dataset.modelId;
      const target = ((state.data && state.data.models) || []).find((model) => model.id === id);
      const label = target ? (target.name || target.upstreamModelId || '该模型') : '该模型';
      const models = ((state.data && state.data.models) || []).filter((model) => model.id !== id);
      saveCatalogue(models, { close: false, message: '已移除模型「' + label + '」并立即生效。' });
    }
  });

  dom.inspectorClose?.addEventListener('click', () => closeEditor(false));
  dom.inspector?.addEventListener('click', (event) => {
    if (event.target === dom.inspector && state.editor) closeEditor(false);
  });
  dom.modelCancel?.addEventListener('click', () => {
    if (state.editor && state.editor.confirmClose) {
      state.editor.confirmClose = false;
      renderEditor();
      return;
    }
    closeEditor(false);
  });

  dom.mFailoverAdd?.addEventListener('click', () => {
    const editor = state.editor;
    if (!editor) return;
    const rows = editor.draft.failover;
    if (rows.length >= 8) return;
    rows.push({ connectionId: '', upstreamModelId: '', upstreamProtocol: '' });
    editor.draft.touched.add('failover');
    renderFailoverRows(editor);
    renderEditor();
    dom.mFailoverRows?.querySelector('.failover-row:last-child select')?.focus?.();
  });

  dom.mFailoverRows?.addEventListener('change', (event) => {
    const control = event.target;
    if (!control?.dataset?.failoverField || !state.editor) return;
    const host = control.closest('[data-failover-index]');
    const row = host && state.editor.draft.failover[Number(host.dataset.failoverIndex)];
    if (!row) return;
    row[control.dataset.failoverField] = control.value;
    state.editor.draft.touched.add('failover');
    renderEditor();
  });
  dom.mFailoverRows?.addEventListener('input', (event) => {
    const control = event.target;
    if (!control?.dataset || control.dataset.failoverField !== 'upstreamModelId' || !state.editor) return;
    const host = control.closest('[data-failover-index]');
    const row = host && state.editor.draft.failover[Number(host.dataset.failoverIndex)];
    if (row) {
      row.upstreamModelId = control.value;
      state.editor.draft.touched.add('failover');
    }
  });
  dom.mFailoverRows?.addEventListener('click', (event) => {
    const remove = event.target?.closest?.('[data-failover-remove]');
    if (!remove || !state.editor) return;
    state.editor.draft.failover.splice(Number(remove.dataset.failoverRemove), 1);
    state.editor.draft.touched.add('failover');
    renderFailoverRows(state.editor);
    renderEditor();
  });

  if (dom.modelForm) {
    const fields = {
      mName: 'name', mContext: 'contextWindow', mOutput: 'maxOutputTokens',
      mTools: 'tools', mReasoning: 'reasoning', mVision: 'inputModalities', mVideo: 'inputModalities',
      mEfforts: 'reasoningEfforts', mDefault: 'defaultEffort',
      mConnection: 'connectionId', mUpstream: 'upstreamModelId',
    };
    for (const [name, field] of Object.entries(fields)) {
      const element = dom[name];
      if (!element) continue;
      const touch = () => { if (state.editor) state.editor.draft.touched.add(field); };
      element.addEventListener('input', touch);
      element.addEventListener('change', touch);
    }
    const onModelFormEdit = () => {
      if (!state.editor) return;
      state.editor.serverErrors = [];
      readEditorFields();
      renderEditor();
    };
    dom.modelForm.addEventListener('input', onModelFormEdit);
    dom.modelForm.addEventListener('change', onModelFormEdit);
    dom.modelForm.addEventListener('keydown', (event) => {
      if (isComposingEnter(event)) return;
      if (event.key === 'Escape' && state.editor) {
        event.preventDefault();
        closeEditor(false);
      }
      if (event.key === 'Enter' && (event.metaKey || event.ctrlKey) && dom.modelSave && !dom.modelSave.disabled) {
        event.preventDefault();
        saveCatalogue(catalogueWith(state.editor, state.data.models));
      }
    });
  }

  dom.modelSave?.addEventListener('click', () => {
    if (!state.editor || dom.modelSave.disabled) return;
    const { errors } = validateEditor(state.editor);
    if (errors.length) {
      renderEditor();
      return;
    }
    saveCatalogue(catalogueWith(state.editor, state.data.models));
  });

  /* 服务商列表与统一管理弹窗 */
  dom.connsAdd?.addEventListener('click', openOnboardWizard);
  const bindPickerEvents = (container) => {
    if (!container) return;
    container.addEventListener('click', (event) => {
      const node = event.target?.closest?.('button');
      if (!node) return;
      if (node.dataset.connPickerReload) { reloadConnectionModelPicker(node.dataset.connPickerReload); return; }
      if (node.dataset.connPickerClose) { closeConnectionModelPicker(); return; }
      if (node.dataset.connPickerFeatured) { selectFeaturedConnectionPickerModels(); return; }
      if (node.dataset.connPickerSelectAll) { toggleConnectionPickerSelectAll(); return; }
      if (node.dataset.connPickerManual) {
        const cid = node.dataset.connPickerManual;
        closeProviderModal();
        openEditor(null, { connectionId: cid });
        scrollMainToElement(dom.inspector);
        return;
      }
      if (node.dataset.connPickerCustomAdd) {
        const cid = node.dataset.connPickerCustomAdd;
        const host = container.querySelector(`[data-conn-picker="${cid}"]`);
        const input = host?.querySelector?.('[data-conn-picker-custom-input]');
        addConnectionPickerCustomModel(cid, input?.value || '');
        return;
      }
      if (node.dataset.connPickerSave) { void saveConnectionModelPicker(); }
    });
    container.addEventListener('input', (event) => {
      if (event.target?.dataset && 'connPickerQuery' in event.target.dataset) {
        setConnectionPickerQuery(event.target.value);
      }
    });
    /* B6 修复：拦截中文输入法组合态回车，避免拼音选词误提交半成品模型 ID。 */
    container.addEventListener('keydown', (event) => {
      const target = event.target;
      if (event.key === 'Enter' && !isComposingEnter(event) && target?.dataset?.connPickerCustomInput) {
        event.preventDefault();
        addConnectionPickerCustomModel(target.dataset.connPickerCustomInput, target.value);
      }
    });
    container.addEventListener('change', (event) => {
      if (event.target?.dataset?.connPickerItem) {
        toggleConnectionPickerItem(event.target.dataset.connPickerItem, event.target.checked === true);
      }
    });
  };
  bindPickerEvents(dom.pmModelsHost);
  if (dom.connsList) {
    dom.connsList.addEventListener('click', (event) => {
      const node = event.target?.closest?.('button');
      if (node) {
        if (node.dataset.connectionLogin) { renewProviderLogin(node.dataset.connectionLogin); return; }
        if (node.dataset.connectionCheck) { void runConnectionCheck(node.dataset.connectionCheck); return; }
        if (node.dataset.connectionModels) { toggleConnectionModelPicker(node.dataset.connectionModels); return; }
        if (node.dataset.connectionEdit) {
          const row = (state.conns.draft || []).find((entry) => entry.id === node.dataset.connectionEdit);
          if (row) openConnectionEditor(row);
          return;
        }
        if (node.dataset.connectionRemove) { requestConnectionDelete(node.dataset.connectionRemove); return; }
        if (node.dataset.connectionRemoveConfirm) { void confirmConnectionDelete(node.dataset.connectionRemoveConfirm); return; }
        if (node.dataset.connectionRemoveCancel) { cancelConnectionDelete(); return; }
        return;
      }
      if (event.target?.closest?.('.inline-confirm, .conn-picker, input, select, label, a')) return;
      const card = event.target?.closest?.('.conn-row[data-clickable="true"]');
      if (card?.dataset?.connectionId) openConnectionModelPicker(card.dataset.connectionId);
    });
    bindPickerEvents(dom.connsList);
  }

  dom.providerModalClose?.addEventListener('click', closeProviderModal);
  dom.providerModal?.addEventListener('click', (event) => {
    if (event.target === dom.providerModal) closeProviderModal();
  });
  dom.pmProviderSelect?.addEventListener('change', () => {
    if (dom.pmProviderSelect?.value) switchProviderModalConnection(dom.pmProviderSelect.value);
  });
  dom.pmTabModels?.addEventListener('click', () => switchProviderModalTab('models'));
  dom.pmTabSettings?.addEventListener('click', () => switchProviderModalTab('settings'));
  dom.pmManualCustomModel?.addEventListener('click', () => {
    const cid = state.providerModal?.connectionId || state.connPicker?.connectionId || '';
    closeProviderModal();
    openEditor(null, { connectionId: cid });
  });
  dom.ceGotoModels?.addEventListener('click', () => { void gotoModelsFromConnectionEditor(); });

  dom.connEditorClose?.addEventListener('click', closeConnectionEditor);
  dom.connEditorCancel?.addEventListener('click', closeConnectionEditor);
  dom.connEditorApply?.addEventListener('click', saveConnections);
  dom.connEditorTest?.addEventListener('click', () => { void discoverConnectionEditorModels(); });
  dom.cePreset?.addEventListener('change', () => { if (state.conns.editing) applyProviderPreset(dom.cePreset.value); });
  [dom.ceName, dom.ceId, dom.ceBase, dom.ceKey].forEach((field) => {
    field?.addEventListener('input', () => {
      if (!state.conns.editing) return;
      if (field === dom.ceKey) state.conns.editing.keyEdited = true;
      readConnectionEditor();
      if (field === dom.ceBase) renderConnectionEditor();
      if (state.conns.editing.errors?.length) {
        state.conns.editing.errors = [];
        setConnErrors([]);
      }
    });
  });
  [dom.ceProtoAuto, dom.ceChat, dom.ceResponses, dom.ceAnthropic, dom.ceProxyPolicy].forEach((field) => {
    field?.addEventListener('change', () => {
      if (!state.conns.editing) return;
      readConnectionEditor();
      renderConnections();
      renderConnectionEditor();
    });
  });

  /* 候选选择器与模型编辑器字段联动 */
  dom.mCandidates?.addEventListener('click', openPicker);
  dom.pickerClose?.addEventListener('click', closePicker);
  dom.pickerQ?.addEventListener('input', () => {
    state.picker.query = dom.pickerQ.value;
    renderPicker();
    scheduleSearch();
  });
  dom.pickerScan?.addEventListener('click', () => { if (state.editor) void runDiscovery(state.editor.draft.connectionId); });
  dom.pickerList?.addEventListener('click', (event) => {
    const node = event.target?.closest?.('[data-candidate-id]');
    if (node) pickCandidate(node.dataset.candidateId);
  });

  dom.mConnection?.addEventListener('change', () => {
    const editor = state.editor;
    if (!editor) return;
    editor.draft.connectionId = dom.mConnection.value;
    editor.draft.metadataSource = null;
    editor.draft.contextLimit = '';
    editor.budgetNote = null;
    if (!editor.originalId) {
      editor.draft.protocol = draftConnectionProtocol(editor.draft.connectionId);
      editor.draft.id = suggestedRouteId(editor.draft);
      if (!editor.draft.touched?.has('upstreamProtocol')) {
        editor.draft.upstreamProtocol = connectionDefaultUpstreamProtocol(editor.draft.connectionId);
      }
      applyInferredModelDefaults(editor);
    }
    state.picker.models = null;
    state.picker.reason = null;
    state.picker.state = null;
    state.picker.checkedAt = null;
    state.picker.source = null;
    state.picker.scope = pickerScope();
    renderEditor();
    renderPicker();
    if (state.picker.open) void searchCandidates(state.picker.query);
  });

  dom.mUpstream?.addEventListener('input', () => {
    const editor = state.editor;
    if (!editor) return;
    editor.draft.upstreamModelId = dom.mUpstream.value;
    editor.draft.metadataSource = null;
    editor.draft.contextLimit = '';
    editor.budgetNote = null;
    if (!editor.originalId) {
      editor.draft.id = suggestedRouteId(editor.draft);
      applyInferredModelDefaults(editor);
    }
    renderEditor();
  });

  dom.mBudgetGroup?.addEventListener('click', (event) => {
    const button = event.target?.closest?.('[data-budget]');
    if (button && !button.disabled) applyBudgetPreset(button.dataset.budget);
  });
  dom.mUpstreamProtocolGroup?.addEventListener('click', (event) => {
    const button = event.target?.closest?.('[data-upstream-protocol]');
    if (button && !button.disabled) chooseUpstreamProtocol(button.dataset.upstreamProtocol);
  });
  dom.mEffortGroup?.addEventListener('click', (event) => {
    const button = event.target?.closest?.('[data-effort-choice]');
    if (button && !button.disabled) toggleEffortChoice(button.dataset.effortChoice);
  });

  /* 三步添加服务商向导 */
  dom.onboardPresetQuery?.addEventListener('input', () => setOnboardPresetQuery(dom.onboardPresetQuery.value));
  dom.onboardPresetChips?.addEventListener('click', (event) => {
    const chip = event.target?.closest?.('[data-onboard-preset-chip]');
    if (!chip) return;
    const presetId = chip.dataset.onboardPresetChip || '';
    if (dom.onboardPreset) {
      dom.onboardPreset.value = presetId;
      /* B8 修复：同步通知依赖预设下拉变化的服务商官网指引立即刷新。 */
      if (typeof Event === 'function' && typeof dom.onboardPreset.dispatchEvent === 'function') {
        dom.onboardPreset.dispatchEvent(new Event('change', { bubbles: true }));
      } else {
        applyOnboardPreset(presetId);
      }
    } else {
      applyOnboardPreset(presetId);
    }
  });
  dom.onboardPreset?.addEventListener('change', () => {
    applyOnboardPreset(dom.onboardPreset.value);
    if (state.data && state.view === 'models') renderGrowth(state.data, { view: 'models' });
  });
  [dom.onboardBase, dom.onboardId, dom.onboardName].forEach((field) => {
    field?.addEventListener('input', () => {
      state.onboard.touched = true;
      clearOnboardSaveErrors();
      setHidden(dom.onboardErrors, true);
      renderOnboard();
    });
  });
  dom.onboardKey?.addEventListener('input', () => {
    state.onboard.touched = true;
    if (dom.onboardId && !dom.onboardId.value) {
      const saved = savedOnboardTarget();
      if (saved && saved.id) dom.onboardId.value = saved.id;
    }
    clearOnboardSaveErrors();
    setHidden(dom.onboardErrors, true);
    renderOnboard();
  });
  $('ob-login')?.addEventListener('click', toggleOnboardLogin);
  dom.onboardDisclosure?.addEventListener('toggle', () => {
    if (!dom.onboardDisclosure.open && !state.onboard.saving) cancelOnboardLogin();
  });
  dom.onboardDiscover?.addEventListener('click', () => { void discoverOnboardModels(); });
  dom.onboardRecommended?.addEventListener('click', useRecommendedOnboardModels);
  dom.onboardModelQuery?.addEventListener('input', () => {
    state.onboard.query = dom.onboardModelQuery.value;
    renderOnboard();
  });
  dom.onboardCustomModelAdd?.addEventListener('click', () => addOnboardCustomModel(dom.onboardCustomModelId?.value || ''));
  /* B6 修复：拦截向导自定义模型输入框的中文输入法选词回车。 */
  dom.onboardCustomModelId?.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && !isComposingEnter(event)) {
      event.preventDefault();
      addOnboardCustomModel(dom.onboardCustomModelId.value);
    }
  });
  dom.onboardSelectFeatured?.addEventListener('click', selectFeaturedOnboardModels);
  dom.onboardSelectAll?.addEventListener('click', toggleFilteredOnboardModels);
  dom.onboardProtocolGroup?.addEventListener('click', (event) => {
    const button = event.target?.closest?.('[data-onboard-protocol]');
    if (button && !button.disabled) setOnboardProtocol(button.dataset.onboardProtocol);
  });
  dom.onboardBatchContextApply?.addEventListener('click', applyOnboardBatchContext);
  dom.onboardSave?.addEventListener('click', () => { void saveOnboard(); });
  dom.onboardRetryApply?.addEventListener('click', () => { void applyConnections(); });
  dom.applyButton?.addEventListener('click', () => { void applyConnections(); });

  document.querySelectorAll('[data-action]').forEach((button) => {
    button.addEventListener('click', () => {
      const action = button.dataset.action;
      if (action === 'disconnect-models') { requestDisconnectConfirm(button); return; }
      if (action === 'open-models') { setView('models'); revealWorkspaceSection('catalog-panel'); return; }
      if (action === 'open-connection') { setView('maintenance'); revealWorkspaceSection('native-panel'); return; }
      void runAction(action, button.dataset.profileMode);
    });
  });

  document.addEventListener('compositionstart', () => { state.composing = true; });
  document.addEventListener('compositionend', () => { state.composing = false; });
  document.addEventListener('focusout', () => {
    state.composing = false;
    stateSync.flushPendingRefresh();
  });

  /* 全局 ⌘K 快捷指令面板 */
  const cmdkItems = () => [
    { label: '前往总览', meta: '页面', run: () => setView('overview') },
    { label: '前往服务商与模型', meta: '页面', run: () => { setView('models'); setSubtab('models', 'providers'); } },
    { label: '前往子代理角色', meta: '页面', run: () => { setView('models'); setSubtab('models', 'subagents'); } },
    { label: '前往增强插件中心', meta: '页面', run: () => setView('enhancements') },
    { label: '前往会话资产中心', meta: '页面', run: () => setView('conversations') },
    { label: '前往多账号管理', meta: '页面', run: () => setView('accounts') },
    { label: '前往用量与额度', meta: '页面', run: () => setView('usage') },
    { label: '前往设置', meta: '页面', run: () => setView('maintenance') },
    { label: '打开 / 启动 Kimi Work', meta: '操作', run: () => void runAction(state.data?.kimiProcess?.running ? 'open-work' : 'launch-kimi') },
    { label: '添加 AI 服务商', meta: '操作', run: () => openOnboardWizard() },
    { label: '导出加密配置包（.kwp）', meta: '迁移', run: () => { setView('maintenance'); setSubtab('maintenance', 'data'); enhancementsPanel.openModal('backupExport'); } },
    { label: '配置 Kimi 浏览器扩展接入', meta: '增强', run: () => { setView('enhancements'); enhancementsPanel.openModal('extbridge'); } },
    { label: '查看功能用法引导', meta: '引导', run: () => whatsNew.open(0) },
    { label: '切换外观明暗模式', meta: '外观', run: () => applyTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark') },
    { label: '切换界面皮肤（Kimi 原生 / 经典款）', meta: '外观', run: () => applySkin(document.documentElement.dataset.skin === 'classic' ? 'kimi' : 'classic') },
    { label: '检查版本更新', meta: '维护', run: () => openUpdatesPanel() },
  ];
  let cmdkActive = 0;
  let cmdkFiltered = [];
  const closeCmdk = () => { setHidden(dom.cmdkBackdrop, true); };
  const renderCmdk = () => {
    if (!dom.cmdkList) return;
    const q = String(dom.cmdkInput?.value || '').trim().toLowerCase();
    cmdkFiltered = cmdkItems().filter((it) => !q || it.label.toLowerCase().includes(q) || it.meta.toLowerCase().includes(q));
    if (cmdkActive >= cmdkFiltered.length) cmdkActive = 0;
    dom.cmdkList.replaceChildren(...cmdkFiltered.map((it, idx) => {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'cmdk-item';
      btn.dataset.cmdkIdx = String(idx);
      btn.dataset.active = String(idx === cmdkActive);
      const name = document.createElement('span');
      name.textContent = it.label;
      const meta = document.createElement('span');
      meta.className = 'cmdk-item__meta';
      meta.textContent = it.meta;
      btn.append(name, meta);
      return btn;
    }));
  };
  const openCmdk = () => {
    if (!dom.cmdkBackdrop || document.querySelector?.('[role="dialog"]:not([hidden]):not([hidden] *), [role="alertdialog"]:not([hidden]), #onboard-disclosure[open]:not([hidden] *)')) return;
    cmdkActive = 0;
    if (dom.cmdkInput) dom.cmdkInput.value = '';
    setHidden(dom.cmdkBackdrop, false);
    renderCmdk();
    dom.cmdkInput?.focus?.();
  };
  dom.cmdkOpen?.addEventListener('click', openCmdk);
  dom.cmdkBackdrop?.addEventListener('click', (event) => {
    if (event.target === dom.cmdkBackdrop) closeCmdk();
  });
  dom.cmdkInput?.addEventListener('input', () => { cmdkActive = 0; renderCmdk(); });
  dom.cmdkList?.addEventListener('click', (event) => {
    const btn = event.target?.closest?.('[data-cmdk-idx]');
    if (!btn) return;
    const item = cmdkFiltered[Number(btn.dataset.cmdkIdx)];
    closeCmdk();
    item?.run?.();
  });
  document.addEventListener('keydown', (event) => {
    if ((event.metaKey || event.ctrlKey) && String(event.key || '').toLowerCase() === 'k') {
      event.preventDefault();
      if (dom.cmdkBackdrop && !dom.cmdkBackdrop.hidden) closeCmdk();
      else openCmdk();
      return;
    }
    if (dom.cmdkBackdrop && !dom.cmdkBackdrop.hidden) {
      if (event.key === 'Escape') { event.preventDefault(); closeCmdk(); return; }
      if (event.key === 'ArrowDown') { event.preventDefault(); cmdkActive = (cmdkActive + 1) % Math.max(1, cmdkFiltered.length); renderCmdk(); return; }
      if (event.key === 'ArrowUp') { event.preventDefault(); cmdkActive = (cmdkActive - 1 + Math.max(1, cmdkFiltered.length)) % Math.max(1, cmdkFiltered.length); renderCmdk(); return; }
      if (event.key === 'Enter' && cmdkFiltered[cmdkActive]) { event.preventDefault(); const item = cmdkFiltered[cmdkActive]; closeCmdk(); item.run(); return; }
    }
    if (event.key === 'Escape' && diagModal && !diagModal.hidden) {
      closeDiagnosticsModal();
      return;
    }
    if (event.key === 'Escape' && conversationsPanel.anyModalOpen?.()) {
      conversationsPanel.closeModals?.();
      return;
    }
    if (event.key === 'Escape' && enhancementsPanel.anyModalOpen?.()) {
      enhancementsPanel.closeModal?.();
      return;
    }
    if (event.key === 'Escape' && state.editor && !state.picker?.open) {
      closeEditor(false);
      return;
    }
    if (event.key === 'Escape' && dom.providerModal && !dom.providerModal.hidden) {
      closeProviderModal();
      return;
    }
    if (event.key === 'Escape' && dom.onboardDisclosure?.open) {
      dom.onboardDisclosure.open = false;
    }
  });
  window.addEventListener('blur', () => { state.composing = false; });
  window.addEventListener('online', () => {
    if (state.key && !editingBusy()) {
      void loadState({ silent: true, force: true }).then((ok) => {
        if (ok && !stateSync.isRunning()) startPolling();
      });
    }
  });
}

/* ---------- 密钥轮换与服务商预设强刷（B1） ---------- */

function adoptLocationKey() {
  let key = null;
  const raw = window.location.hash || '';
  if (raw.length > 1) {
    try { key = new URLSearchParams(raw.slice(1)).get('key'); } catch { key = null; }
  }
  if (!key) return false;
  history.replaceState(null, '', window.location.pathname + window.location.search);
  if (key === state.key) return false;
  try { sessionStorage.setItem(KEY_STORE, key); } catch { /* ignore */ }

  state.key = key;
  state.etag = '';
  state.stateReadEpoch++;
  state.data = null;
  state.whatsNewStateChanged?.(null);
  state.editor = null;
  state.deleteId = null;
  state.started = false;
  state.modelsSaving = false;
  state.connsSaving = false;
  state.pendingAction = null;
  state.pendingOpId = null;
  state.lastSync = null;
  state.conns = { base: null, baseRevision: null, baseEntity: null, dirty: false, editing: null, draft: null, errors: [] };
  state.connDeleteId = null;
  state.connDeletingId = null;
  state.connPicker = { connectionId: null, loading: false, saving: false, query: '', models: [], selectedIds: [], baseSavedIds: [], error: '', sourceNote: '', seq: 0, detectedProtocol: null, detectedUpstreamProtocol: '' };
  state.providerModal = { open: false, connectionId: null, tab: 'models' };
  state.connCatalogCache = {};
  state.connUpstreamProtocols = {};
  state.draft = null;
  state.draftDirty = false;
  state.draftBaseRevision = null;
  state.draftBaseEntity = null;
  state.subagentModeCache = { force: null, pool: null };
  state.subagentSaving = false;
  state.subagentErrors = [];
  state.picker = { open: false, models: null, query: '', state: null, checkedAt: null, source: null, reason: null, busy: false, seq: 0, hint: null, scope: null };
  if (state.onboard?.login) cancelOnboardLogin();
  state.onboard = { discovery: null, discoveryFor: null, seq: 0, busy: false, saving: false, touched: false, query: '', presetQuery: '', saveErrors: [], protocol: null, protocolMode: 'auto', upstreamProtocol: '', protocolTouched: false, probeResult: null };
  if (dom.onboardKey) dom.onboardKey.value = '';
  if (dom.onboardModelQuery) dom.onboardModelQuery.value = '';
  if (dom.onboardPresetQuery) dom.onboardPresetQuery.value = '';
  if (dom.onboardCustomModelId) dom.onboardCustomModelId.value = '';
  state.hotpatchBusy = false;
  state.overviewIssueSecondaryAction = null;
  state.applyUnsupported = false;
  state.applyRefusal = null;
  state.autoTakeoverSaving = false;
  state.desktopLauncherSaving = false;
  state.diagnosticsExporting = false;
  state.diagnosticsExportError = '';
  state.diagnosticsExportPath = '';
  state.pendingService = null;
  state.composing = false;
  state.dismissedBanners = {};
  state.dirtyViews = new Set();
  state.lastFocusUpdateCheckAt = 0;
  state.initialUpdateCheckDone = false;
  state.conversations = { list: null, loading: false, error: '', query: '', stale: false, pending: false, targets: {}, efforts: {}, selected: [], noConfirm: false, result: '', confirm: null, rowConfirm: null, bodySearch: false, bodySearching: false, bodyMatches: null, exportKey: '', rebindKey: '' };
  conversationsPanel?.reset?.();
  if (typeof enhancementsPanel !== 'undefined') enhancementsPanel?.reset?.();
  clearDisconnectConfirm();
  state.providers = null;
  state.overviewToday = { key: null, requests: null, totalTokens: null, loading: false, fetchedAt: 0, requestCount: -1 };
  state.overviewIssueAction = null;
  usagePanel?.reset?.();
  plusPanel?.resetAccountQuotas?.();
  resetModelSignature();
  resetRecentSignature();
  resetSubagentSignatures();
  resetIntegrationModeSignature();
  resetSectionSignatures();
  stopPolling();
  stateSync.resetCapabilities();
  setHidden(dom.conn, true);
  dom.toast.hidden = true;
  dom.shell.hidden = true;
  showGate('checking');
  void loadProviders({ force: true });
  refreshServiceStatus();
  loadState({ force: true }).then((ok) => {
    if (ok && state.view === 'usage') usagePanel.show();
    if (ok || (state.key && dom.gate && dom.gate.hidden === true)) startPolling();
  });
  return true;
}

/* B1 修复：支持 force: true 强刷服务商预设字典，补丁应用/回退后立即可见新服务商。 */
async function loadProviders({ force = false } = {}) {
  if (!state.key || (!force && state.providers)) return;
  try {
    const res = await request(API.providers);
    if (res && Array.isArray(res.presets)) {
      state.providers = res;
      renderConnectionEditor();
      fillOnboardPresets();
      renderOnboard();
      if (state.editor && !state.editor.originalId) {
        applyInferredModelDefaults(state.editor);
        renderEditor();
      }
      if (state.data && state.view === 'models') renderGrowth(state.data, { view: 'models' });
    }
  } catch {
    if (!state.providers) state.providers = { presets: [] };
  }
}

/* ---------- 启动入口 ---------- */

function boot() {
  initTheme();
  initSkin();
  initWindowChrome();
  const closeOverlays = () => {
    enhancementsPanel.resetGatewayCreds?.();
    if (whatsNew.isOpen?.()) whatsNew.close();
    if (enhancementsPanel.anyModalOpen?.()) enhancementsPanel.closeModal();
    if (conversationsPanel.anyModalOpen?.()) conversationsPanel.closeModals();
    plusPanel.closeBudget?.();
    setHidden(dom.cmdkBackdrop, true);
    setHidden($('diagnostics-modal'), true);
  };
  const openAccountsTab = () => { closeOverlays(); setView('accounts'); };
  window.__kwpOpenAccounts = openAccountsTab;
  window.__kwpOpenConversations = () => {
    closeOverlays();
    setView('conversations');
    void conversationsPanel.refresh();
  };
  window.__kwpOpenUpdates = () => { closeOverlays(); openUpdatesPanel(); };

  if (typeof globalThis.KimiWorkGrowth?.mountGrowth === 'function') {
    renderGrowth = globalThis.KimiWorkGrowth.mountGrowth({
      request,
      getState: () => state.data,
      getProviders: () => state.providers,
      refresh: loadState,
      notify: showToast,
      runAction,
    });
  }
  if (typeof globalThis.KimiWorkUsage?.mount === 'function') {
    usagePanel = globalThis.KimiWorkUsage.mount({ request, notify: showToast, revision: () => state.data?.revision });
  }
  mountUsageRequests();
  if (typeof globalThis.KimiWorkPlus?.mount === 'function') {
    plusPanel = globalThis.KimiWorkPlus.mount({
      request,
      notify: showToast,
      getState: () => state.data,
      setState: (data, opts) => {
        adoptState(data, { external: true, ...opts });
        // 切换账号由账号面板局部渲染，增强项也要同步新账号的可用性。
        enhancementsPanel.render(state.data);
      },
      onAccounts: openAccountsTab,
    });
  }

  state.key = readKey();
  initSubtabs();
  initView();
  bindEvents();
  state.actionButtons = Array.from(document.querySelectorAll('[data-action]'));

  window.addEventListener('hashchange', adoptLocationKey);
  window.addEventListener('focus', () => {
    maybeCheckUpdatesOnFocus();
    if (!document.hidden && state.key) void plusPanel.maybeRefreshQuota?.({ includeMagpie: state.view === 'usage' });
  });
  document.addEventListener('visibilitychange', () => {
    stateSync.onVisibilityChange(document.hidden);
    if (document.hidden) return;
    maybeCheckUpdatesOnFocus();
    if (adoptLocationKey()) return;
    if (!state.key) return;
    void plusPanel.maybeRefreshQuota?.({ includeMagpie: state.view === 'usage' });
    if (!state.started) {
      loadState({ force: true }).then((ok) => {
        if (ok && !stateSync.isRunning()) startPolling();
      });
    }
  });

  if (!state.key) {
    showGate('missing');
    return;
  }

  void loadProviders();
  refreshServiceStatus();
  showGate('checking');
  loadState({ force: true }).then((ok) => {
    if (ok && plusPanel && typeof plusPanel.refresh === 'function') void plusPanel.refresh({ live: true });
    if (ok || (state.key && dom.gate && dom.gate.hidden === true)) startPolling();
  });
}

boot();
postWailsMessage('wails:runtime:ready');

export {
  adoptState,
  clearDisconnectConfirm,
  clearOnboardSaveErrors,
  handleSaveFailure,
  loadProviders,
  loadState,
  maybeCheckUpdatesOnFocus,
  openUpdatesPanel,
  renderAll,
  runAction,
  setView,
  stateSync,
  stopPolling,
};
