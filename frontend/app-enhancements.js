import { API, request, setHidden, setSubtab, setText, showToast, state } from './app-core.js';
import { $, el } from './ui-primitives.js';

const KERNEL_IMAGE_PRESETS = [
  { id: 'inherit', label: '官方默认（2000px · 256KB）', px: null },
  { id: '1024', label: '省流（1024px）', px: 1024 },
  { id: '3072', label: '高清（3072px）', px: 3072 },
  { id: '4096', label: '超清（4096px）', px: 4096 },
];

const KERNEL_TIMEOUT_PRESETS = [
  { id: 'inherit', label: '官方默认（120 分钟）', ms: null },
  { id: '15m', label: '15 分钟', ms: 900000 },
  { id: '30m', label: '30 分钟', ms: 1800000 },
  { id: '60m', label: '60 分钟', ms: 3600000 },
];

const PROXY_POLICIES = [
  { value: 'system', label: '跟随系统' },
  { value: 'direct', label: '强制直连' },
  { value: 'proxy', label: '走指定代理' },
];

function formatOfficialKernelSummary(kt) {
  const d = kt?.officialDefaults || {};
  const ratio = Math.round(Number(d.compactionRatio || 0.85) * 100);
  const reservedK = Math.round(Number(d.reservedContext || 50000) / 1000);
  const edge = Number(d.imageMaxEdgePx || 2000);
  const kb = Math.round(Number(d.imageReadByteBudget || 262144) / 1024);
  const mins = Math.round(Number(d.subagentTimeoutMs || 7200000) / 60000);
  return `Kimi 3.2.33 官方默认：上下文 ${ratio}% · 预留 ${reservedK}K，传图 ${edge}px · ${kb}KB，子代理超时 ${mins} 分钟`;
}

function kernelTuningStatusLabel(data) {
  const ctxMode = data?.context?.policy?.mode || 'inherit';
  const kt = data?.kernelTuning?.policy || {};
  const parts = [];
  if (ctxMode !== 'inherit') {
    const ratio = data?.context?.policy?.triggerRatio ? `${Math.round(data.context.policy.triggerRatio * 100)}%` : '自定义';
    parts.push(`压缩 ${ratio}`);
  }
  if (kt.imageMode === 'custom' && kt.imageMaxEdgePx) {
    parts.push(`传图 ${kt.imageMaxEdgePx}px`);
  }
  if (kt.subagentMode === 'custom' && kt.subagentTimeoutMs) {
    parts.push(`超时 ${Math.round(kt.subagentTimeoutMs / 60000)} 分钟`);
  }
  return parts.length ? `已自定义：${parts.join(' · ')}` : '跟随官方默认';
}

function mountEnhancements({ onAdoptState, onRefresh, onRunAction, onExtBridgeIdle } = {}) {
  const modals = {
    translation: $('enh-modal-translation'),
    resilience: $('enh-modal-resilience'),
    proxy: $('enh-modal-proxy'),
    extbridge: $('enh-modal-extbridge'),
    extbridgeSetup: $('enh-modal-extbridge-setup'),
    kernel: $('enh-modal-kernel'),
    web: $('enh-modal-web'),
    backupExport: $('backup-export-modal'),
    backupImport: $('backup-import-modal'),
  };

  let extBridgeSetupDraft = null;

  let busySidebar = false;
  let pendingPrediction = null;
  let busyResilience = false;
  let busyProxy = false;
  let busyExtBridge = false;
  let busyExtBridgeCert = false;
  let busyExtBridgeSysProxy = false;
  let busyExtBridgeTest = false;
  let busyKernel = false;
  let busyBackup = false;
  let busyRestart = false;
  let importFileSeq = 0;
  let importBase64 = '';
  let importFilename = '';
  let importPreviewSummary = null;
  let importPreviewPass = '';
  let importPreviewSeq = 0;
  let importPreviewRevision = '';
  let exportSeq = 0;
  let gatewayCredTicket = 0;
  let gatewayKeyDom = '';

  const IMPORT_MAX_BYTES = 4 * 1024 * 1024;

  function openModal(name) {
    const node = modals[name];
    if (!node) return;
    setHidden(node, false);
    if (name === 'translation' || name === 'extbridge' || name === 'extbridgeSetup') {
      setSubtab('enhancements', 'interaction', { persist: false });
    } else if (name === 'resilience' || name === 'proxy' || name === 'kernel' || name === 'web') {
      setSubtab('enhancements', 'runtime', { persist: false });
    }
    if (name === 'proxy') renderProxyModal(state.data);
    if (name === 'extbridge') {
      setSubtab('extbridge', 'basic', { persist: false });
      renderExtBridgeModal(state.data);
    }
    if (name === 'extbridgeSetup') {
      initExtBridgeSetupDraft(state.data);
      renderExtBridgeSetupModal(state.data);
    }
    if (name === 'resilience') renderResilienceModal(state.data);
    if (name === 'kernel') renderKernelModal(state.data);
    if (name === 'backupExport') resetBackupExportModal();
    if (name === 'backupImport') resetBackupImportModal();
  }

  function closeModal(name, { force = false } = {}) {
    if (!force && busyExtBridge && (!name || name === 'extbridgeSetup')) {
      if (modals.extbridgeSetup && !modals.extbridgeSetup.hidden) {
        return false;
      }
    }
    if (!name || name === 'backupExport') resetBackupExportModal();
    if (!name || name === 'proxy') {
      const field = $('proxy-url-input');
      if (field) field.value = '';
    }
    if (!name || name === 'extbridge') {
      setHidden($('extbridge-test-result'), true);
    }
    if (!name || name === 'extbridgeSetup') {
      extBridgeSetupDraft = null;
    }
    if (name) {
      setHidden(modals[name], true);
      if (name === 'backupImport') resetBackupImportModal();
      return true;
    }
    for (const node of Object.values(modals)) {
      if (node) setHidden(node, true);
    }
    resetBackupImportModal();
    return true;
  }

  function anyModalOpen() {
    return Object.values(modals).some((node) => node && !node.hidden);
  }

  function applyUpdatedState(nextState) {
    if (nextState && typeof onAdoptState === 'function') {
      onAdoptState(nextState, { external: true });
    } else if (typeof onRefresh === 'function') {
      void onRefresh({ silent: true });
    }
  }

  async function saveSidebarMenu(enabled) {
    if (busySidebar || !state.data) return;
    busySidebar = true;
    try {
      const res = await request(API.sidebarMenu, {
        method: 'POST',
        body: { revision: state.data.revision, enabled: Boolean(enabled) },
      });
      applyUpdatedState(res?.state);
      showToast(enabled ? '已开启侧边栏右键增强，连接 Kimi Work 后自动生效。' : '已关闭侧边栏右键增强。', 'ok');
    } catch (error) {
      showToast(error?.message || '保存侧边栏增强设置失败。', 'error');
      render(state.data);
    } finally {
      busySidebar = false;
    }
  }

  const DEFAULT_PREDICTION_NOTICE = '默认关闭。开启后会向所用模型额外发送对话内容。即使没有显示或采纳建议，也可能消耗额度或产生费用。';

  function renderPromptPrediction(data) {
    const available = data?.promptPrediction?.available === true;
    const enabled = available && data.promptPrediction.enabled === true;
    if (!available) pendingPrediction = null;
    setHidden($('enh-prediction-row'), false);
    const toggle = $('enh-prediction-toggle');
    if (toggle) {
      toggle.checked = available && (pendingPrediction?.enabled ?? enabled);
      toggle.disabled = !available || Boolean(pendingPrediction);
    }
    const diag = data?.promptPrediction?.diagnostics;
    const waiting = enabled && diag && !diag.pageStates?.includes('active');
    const badge = $('enh-prediction-badge');
    if (badge) {
      setText(badge, !available ? '暂不可用' : pendingPrediction ? '正在保存…' : waiting ? '等待连接' : enabled ? '已开启' : '已关闭');
      badge.dataset.tone = enabled && !waiting && !pendingPrediction ? 'ok' : 'neutral';
    }
    const notice = $('enh-prediction-notice');
    if (notice) {
      if (!available) {
        setText(notice, data?.promptPrediction?.reason || '当前环境暂不支持提示词预测。');
      } else {
        const labels = {
          delivered: '上次建议已送入输入框。',
          empty_suggestion: '上次预测没有返回建议。',
          predict_error: '上次预测失败。',
          runtime_error: '预测服务启动失败。',
          shell_missing: '未找到 Git Bash，请检查 Kimi Work 安装是否完整。',
          undo_error: '未能确认撤销后的会话内容，已跳过本次预测。',
          history_error: '未能读取已完成的主会话。',
          replay_error: '预测服务未能恢复会话上下文。',
          model_error: '预测服务未能确认当前模型或思考设置。',
          page_error: '未能确认输入框是否收到建议。',
          received: '正在生成建议…',
          cancelled: '上次预测已取消或过期。',
          deliver_rejected: '输入框未接收上次建议。',
          page_not_active: '请保持会话可见并留空输入框。',
          official: '已切换到官方预测。',
        };
        const age = Date.now() - Number(diag?.lastAt);
        const fresh = age >= 0 && age < (diag?.lastStep === 'received' ? 30000 : 30 * 60 * 1000);
        let hint = enabled && fresh ? labels[diag.lastStep] : '';
        if (waiting) {
          if (data.kimiProcess?.running === false) hint = '请从「总览」启动 Kimi Work。';
          else if (diag.pageStates?.includes('unknown')) hint = '会话尚未就绪，请打开主会话并留空输入框。';
          else if (diag.mounted > 0) hint = '正在连接会话，请稍候。';
          else hint = '请在「总览」点「重启并连接 Kimi」。';
        }
        setText(notice, hint ? `${hint} ${DEFAULT_PREDICTION_NOTICE}` : DEFAULT_PREDICTION_NOTICE);
      }
    }
    return enabled;
  }

  async function savePromptPrediction(enabled) {
    const snapshot = state.data;
    if (pendingPrediction || snapshot?.promptPrediction?.available !== true) return;
    const pending = { enabled };
    const epoch = state.stateReadEpoch;
    pendingPrediction = pending;
    renderPromptPrediction(snapshot);
    try {
      const res = await request(API.promptPrediction, {
        method: 'POST',
        body: { revision: snapshot.revision, enabled },
      });
      if (pendingPrediction !== pending || epoch !== state.stateReadEpoch) return;
      if (state.data !== snapshot || !res?.state) {
        await onRefresh?.({ silent: true, force: true });
        return;
      }
      applyUpdatedState(res.state);
      const saved = res.state.promptPrediction;
      if (saved?.available === true && saved.enabled === enabled) {
        showToast(enabled ? '已开启提示词预测。' : '已关闭提示词预测。', 'ok');
      }
    } catch (error) {
      if (pendingPrediction !== pending || epoch !== state.stateReadEpoch) return;
      showToast(error?.message || '保存提示词预测设置失败。', 'error');
      if (error?.status === 409) void onRefresh?.({ silent: true, force: true });
    } finally {
      if (pendingPrediction === pending) {
        pendingPrediction = null;
        renderPromptPrediction(epoch === state.stateReadEpoch ? state.data : null);
      }
    }
  }

  async function saveResilience(patch) {
    if (busyResilience || !state.data) return;
    busyResilience = true;
    const cur = state.data.resilience || { enabled: true, retryTransient: true, notifyErrors: true };
    const next = { ...cur, ...patch };
    if (patch.enabled === true && !cur.retryTransient && !cur.notifyErrors && patch.retryTransient === undefined && patch.notifyErrors === undefined) {
      next.retryTransient = true;
      next.notifyErrors = true;
    }
    try {
      const res = await request(API.resilience, {
        method: 'POST',
        body: {
          revision: state.data.revision,
          enabled: Boolean(next.enabled),
          retryTransient: Boolean(next.retryTransient),
          notifyErrors: Boolean(next.notifyErrors),
        },
      });
      if (res && res.state) applyUpdatedState(res.state);
      else applyUpdatedState(null);
      const saved = res?.resilience || res?.state?.resilience;
      if (saved && saved.enabled !== Boolean(next.enabled)) {
        showToast('设置与后台当前配置不一致，请刷新后重试。', 'warn');
        render(state.data);
        return;
      }
      showToast(next.enabled ? '已更新网关防断流与报错提醒设置。' : '已关闭网关防断流增强。', 'ok');
    } catch (error) {
      const conflict = error && (error.code === 'configuration_conflict' || error.status === 409);
      showToast(conflict ? '配置已在其他窗口修改，请刷新后再保存。' : (error?.message || '保存防断流设置失败。'), 'error');
      render(state.data);
    } finally {
      busyResilience = false;
    }
  }

  async function saveProxySettings({ enabled, url, clearUrl = false } = {}) {
    if (busyProxy || !state.data) return;
    busyProxy = true;
    const body = { revision: state.data.revision };
    if (typeof enabled === 'boolean') body.enabled = enabled;
    if (clearUrl) body.clearUrl = true;
    else if (typeof url === 'string') body.url = url.trim();
    try {
      const res = await request(API.proxy, { method: 'POST', body });
      applyUpdatedState(res?.state);
      showToast('代理设置已保存并立即生效。', 'ok');
      return true;
    } catch (error) {
      showToast(error?.message || '保存代理设置失败。', 'error');
      render(state.data);
      return false;
    } finally {
      busyProxy = false;
    }
  }

  async function saveConnectionProxyPolicy(connId, policy) {
    if (!state.data || busyProxy) return;
    if (!['system', 'direct', 'proxy'].includes(policy)) return;
    busyProxy = true;
    try {
      const res = await request(API.proxy, {
        method: 'POST',
        body: { revision: state.data.revision, connectionId: connId, proxyPolicy: policy },
      });
      applyUpdatedState(res?.state);
      showToast('已更新该服务商的出口策略。', 'ok');
    } catch (error) {
      showToast(error?.message || '更新出口策略失败。', 'error');
      renderProxyModal(state.data);
    } finally {
      busyProxy = false;
    }
  }

  function cleanExtModelDisplayName(rawName, providerLabel) {
    let name = String(rawName || '').trim();
    const slash = name.indexOf('/');
    if (slash > 0 && slash < name.length - 1 && !/\s/.test(name.slice(0, slash))) {
      name = name.slice(slash + 1).trim();
    }
    const prov = String(providerLabel || '').trim();
    if (prov) {
      for (const sep of [' · ', '·', ' - ']) {
        if (name.endsWith(sep + prov)) {
          const trimmed = name.slice(0, -(sep.length + prov.length)).trim();
          if (trimmed) name = trimmed;
          break;
        }
      }
    }
    return name;
  }

  function resolveExtBridgeModelById(eb, modelId, activeObj) {
    const id = String(modelId || '').trim();
    if (!id) return null;
    if (activeObj && typeof activeObj === 'object') {
      const providerLabel = String(activeObj.providerLabel || '');
      const displayName = cleanExtModelDisplayName(activeObj.displayName || activeObj.id || id, providerLabel);
      return {
        id: String(activeObj.id || id),
        displayName,
        providerLabel,
        label: providerLabel ? `${displayName} · ${providerLabel}` : displayName,
        isKimiCode: activeObj.isKimiCode === true,
        available: activeObj.available !== false,
        inScope: activeObj.inScope !== false,
      };
    }
    const models = Array.isArray(eb?.models) ? eb.models : [];
    const hit = models.find((m) => m.id === id);
    if (hit) {
      const providerLabel = String(hit.providerLabel || '');
      const displayName = cleanExtModelDisplayName(hit.displayName || hit.id || id, providerLabel);
      const selected = Array.isArray(eb?.selectedModelIds) ? eb.selectedModelIds : [];
      const inScope = eb?.modelSyncMode !== 'selected' || selected.includes(id);
      return {
        id: String(hit.id || id),
        displayName,
        providerLabel,
        label: providerLabel ? `${displayName} · ${providerLabel}` : displayName,
        isKimiCode: hit.isKimiCode === true,
        available: true,
        inScope,
      };
    }
    const cleanId = cleanExtModelDisplayName(id, '');
    return {
      id,
      displayName: cleanId,
      providerLabel: '',
      label: cleanId,
      isKimiCode: false,
      available: false,
      inScope: false,
    };
  }

  function resolveExtBridgeTarget(eb) {
    return resolveExtBridgeModelById(eb, eb?.targetModelId, eb?.activeTargetModel);
  }

  function resolveExtBridgeDefaultModel(eb) {
    return resolveExtBridgeModelById(eb, eb?.defaultModelId, eb?.activeDefaultModel);
  }

  function resolveExtBridgeInjectedCount(eb) {
    const models = Array.isArray(eb?.models) ? eb.models : [];
    if (eb?.modelSyncMode === 'selected') {
      const selected = new Set(Array.isArray(eb?.selectedModelIds) ? eb.selectedModelIds : []);
      return models.filter((m) => selected.has(m.id)).length;
    }
    if (typeof eb?.injectedModelCount === 'number') return eb.injectedModelCount;
    return models.length;
  }

  function formatExtBridgeSyncClock(unixSeconds) {
    const ts = Number(unixSeconds || 0);
    if (!Number.isFinite(ts) || ts <= 0) return '';
    try {
      const d = new Date(ts * 1000);
      const hh = String(d.getHours()).padStart(2, '0');
      const mm = String(d.getMinutes()).padStart(2, '0');
      const ss = String(d.getSeconds()).padStart(2, '0');
      return `${hh}:${mm}:${ss}`;
    } catch {
      return '';
    }
  }

  function resolveExtBridgeSyncStatus(eb) {
    const enabled = eb?.enabled === true;
    const rt = eb?.runtime || {};
    const cfgRev = Number(rt.modelsConfigRev || 0);
    const syncedRev = Number(rt.modelsSyncedRev || 0);
    const syncedAt = Number(rt.modelsSyncedAt || 0);
    if (!enabled || !rt.running) {
      return { state: 'idle', tone: 'neutral', text: '' };
    }
    if (syncedAt <= 0) {
      return {
        state: 'waiting',
        tone: 'warn',
        text: '已开启接入，正等待浏览器扩展同步列表（若开启前刚打开过扩展，待官方本地缓存到期后会自动刷新，之后每次改动约 5 秒内同步）。',
      };
    }
    if (cfgRev > 0 && syncedRev < cfgRev) {
      return {
        state: 'pending',
        tone: 'warn',
        text: '配置已保存，浏览器扩展将在约 5 秒内自动刷新模型列表。',
      };
    }
    const clock = formatExtBridgeSyncClock(syncedAt);
    return {
      state: 'synced',
      tone: 'ok',
      text: clock ? `浏览器扩展已同步最新模型列表（${clock}）。` : '浏览器扩展已同步最新模型列表。',
    };
  }

  const EXTBRIDGE_MODAL_CONTROL_IDS = [
    'extbridge-modal-enabled',
    'extbridge-takeover-btn',
    'extbridge-sync-all',
    'extbridge-sync-selected',
    'extbridge-select-all-btn',
    'extbridge-select-none-btn',
    'extbridge-hide-official-toggle',
    'extbridge-default-model-select',
    'extbridge-model-select',
    'extbridge-autosysproxy-toggle',
    'extbridge-save-port-btn',
  ];

  function isInsideNode(root, target) {
    if (!root || !target) return false;
    if (typeof root.contains === 'function') return root.contains(target);
    let cur = target;
    while (cur) {
      if (cur === root) return true;
      cur = cur.parentNode || null;
    }
    return false;
  }

  function captureExtBridgeFocus() {
    const active = typeof document !== 'undefined' ? document.activeElement : null;
    if (!active) return null;
    const checklistWrap = $('extbridge-selected-models-wrap');
    if (Array.isArray(checklistWrap?._extBridgeInputs) && checklistWrap._extBridgeInputs.includes(active)) {
      return { checklistValue: String(active.value || '') };
    }
    if (active.id && (EXTBRIDGE_MODAL_CONTROL_IDS.includes(active.id) || isInsideNode(modals.extbridge, active))) {
      return { id: active.id };
    }
    return null;
  }

  function restoreExtBridgeFocus(target) {
    if (!target || !modals.extbridge || modals.extbridge.hidden) return;
    const active = typeof document !== 'undefined' ? document.activeElement : null;
    const safeToRestore = !active
      || active === document.body
      || active === document.documentElement
      || isInsideNode(modals.extbridge, active);
    if (!safeToRestore) return;
    let node = null;
    if (target.checklistValue) {
      const inputs = $('extbridge-selected-models-wrap')?._extBridgeInputs;
      if (Array.isArray(inputs)) {
        node = inputs.find((inp) => inp.value === target.checklistValue) || null;
      }
    } else if (target.id) {
      node = $(target.id);
    }
    if (node && !node.disabled && typeof node.focus === 'function') {
      try {
        node.focus({ preventScroll: true });
      } catch {
        node.focus();
      }
    }
  }

  function setExtBridgeModalControlsDisabled(disabled) {
    const flag = Boolean(disabled);
    for (const id of EXTBRIDGE_MODAL_CONTROL_IDS) {
      const elNode = $(id);
      if (!elNode) continue;
      if (id === 'extbridge-takeover-btn') {
        elNode.disabled = flag || busyExtBridgeCert || busyExtBridgeSysProxy;
      } else {
        elNode.disabled = flag;
      }
    }
    const certInstall = $('extbridge-cert-install');
    if (certInstall) certInstall.disabled = flag || busyExtBridgeCert;
    const certUninstall = $('extbridge-cert-uninstall');
    if (certUninstall) certUninstall.disabled = flag || busyExtBridgeCert;
    const sysApply = $('extbridge-sysproxy-apply-btn');
    if (sysApply) sysApply.disabled = flag || busyExtBridgeSysProxy;
    const sysRestore = $('extbridge-sysproxy-restore-btn');
    if (sysRestore) sysRestore.disabled = flag || busyExtBridgeSysProxy;
    const inputs = $('extbridge-selected-models-wrap')?._extBridgeInputs;
    if (Array.isArray(inputs)) {
      for (const inp of inputs) inp.disabled = flag;
    }
  }

  function fillExtBridgeModelSelect(selectEl, models, currentValue, { emptyLabel, staleSuffix = '（当前模型已停用，请重选）' } = {}) {
    if (!selectEl) return;
    const val = String(currentValue || '');
    const optionSpecs = [{ value: '', label: emptyLabel || '' }];
    for (const m of models) {
      const prefix = m.isKimiCode ? '[推荐 · Kimi Code] ' : '';
      const suffix = m.providerLabel ? ` · ${m.providerLabel}` : '';
      optionSpecs.push({ value: m.id, label: `${prefix}${m.displayName || m.id}${suffix}` });
    }
    if (val && !models.some((m) => m.id === val)) {
      optionSpecs.push({ value: val, label: `${val}${staleSuffix}` });
    }
    const sig = optionSpecs.map((o) => `${o.value}\u001f${o.label}`).join('\u001e');
    if (selectEl._extBridgeSelectSig === sig && selectEl.children && selectEl.children.length === optionSpecs.length) {
      if (selectEl.value !== val) selectEl.value = val;
      return;
    }
    const opts = optionSpecs.map((spec) => {
      const opt = document.createElement('option');
      opt.value = spec.value;
      opt.textContent = spec.label;
      return opt;
    });
    selectEl._extBridgeSelectSig = sig;
    selectEl.replaceChildren(...opts);
    selectEl.value = val;
  }

  function renderExtBridgeChecklist(container, models, selectedSet, { disabled = false, onToggle } = {}) {
    if (!container) return;
    container._extBridgeOnToggle = onToggle;
    if (!models.length) {
      container._extBridgeInputs = null;
      if (container.dataset) container.dataset.checklistSig = '';
      const empty = el('p', 'extbridge-model-empty', '本机网关暂未添加可用模型，请先前往「模型」页添加。');
      container.replaceChildren(empty);
      return;
    }
    const sig = models.map((m) => `${m.id}\u001f${m.displayName || ''}\u001f${m.providerLabel || ''}\u001f${m.isKimiCode ? 1 : 0}`).join('\u001e');
    if (
      container.dataset &&
      container.dataset.checklistSig === sig &&
      Array.isArray(container._extBridgeInputs) &&
      container._extBridgeInputs.length === models.length
    ) {
      for (const input of container._extBridgeInputs) {
        input.checked = selectedSet.has(input.value);
        input.disabled = disabled;
      }
      return;
    }
    const prevScroll = Number(container.scrollTop || 0);
    const activeInput = document.activeElement && Array.isArray(container._extBridgeInputs) && container._extBridgeInputs.includes(document.activeElement)
      ? document.activeElement.value
      : '';
    const inputs = [];
    const nodes = models.map((m) => {
      const input = document.createElement('input');
      input.type = 'checkbox';
      input.value = m.id;
      input.checked = selectedSet.has(m.id);
      input.disabled = disabled;
      input.addEventListener('change', () => {
        if (typeof container._extBridgeOnToggle === 'function') {
          container._extBridgeOnToggle(m.id, Boolean(input.checked));
        }
      });
      inputs.push(input);
      const nameSpan = el('span', 'extbridge-model-check__name', m.displayName || m.id);
      const prov = String(m.providerLabel || '').trim();
      const metaText = m.isKimiCode
        ? (prov ? (/kimi\s*code/i.test(prov) ? prov : `Kimi Code · ${prov}`) : 'Kimi Code')
        : (prov || '本机网关');
      const metaSpan = el('span', 'extbridge-model-check__meta', metaText);
      const textWrap = el('span', 'extbridge-model-check__text');
      textWrap.append(nameSpan, metaSpan);
      const label = el('label', 'extbridge-model-check');
      label.append(input, textWrap);
      return label;
    });
    container._extBridgeInputs = inputs;
    if (container.dataset) container.dataset.checklistSig = sig;
    container.replaceChildren(...nodes);
    if (prevScroll > 0) container.scrollTop = prevScroll;
    if (activeInput) {
      const match = inputs.find((inp) => inp.value === activeInput);
      if (match && typeof match.focus === 'function') match.focus();
    }
  }

  function initExtBridgeSetupDraft(data) {
    const eb = data?.extBridge || {};
    const models = Array.isArray(eb.models) ? eb.models : [];
    const modelSyncMode = eb.modelSyncMode === 'selected' ? 'selected' : 'all';
    const existingSelected = Array.isArray(eb.selectedModelIds) ? eb.selectedModelIds.filter((id) => models.some((m) => m.id === id)) : [];
    const selectedSet = new Set(modelSyncMode === 'selected' ? existingSelected : models.map((m) => m.id));
    extBridgeSetupDraft = {
      modelSyncMode,
      selectedModelIds: selectedSet,
      hideOfficialModels: eb.hideOfficialModels === true,
      defaultModelId: String(eb.defaultModelId || ''),
      targetModelId: eb.overrideQuickActions === true ? String(eb.targetModelId || '') : '',
      allowHandover: Boolean(eb?.runtime?.systemProxy?.siblingOwner),
    };
  }

  function renderExtBridgeSetupModal(data) {
    if (!modals.extbridgeSetup || !extBridgeSetupDraft) return;
    const eb = data?.extBridge || {};
    const models = Array.isArray(eb.models) ? eb.models : [];
    const sp = eb?.runtime?.systemProxy || {};
    const sib = sp.siblingOwner || null;
    const sibName = sib ? String(sib.appName || sib.appId || '其他 Kimi 增强软件') : '';
    const draft = extBridgeSetupDraft;
    draft.allowHandover = Boolean(sib);

    setText($('extbridge-setup-title'), sib ? `切回 KimiWork + 代理浏览器扩展` : '一键接入 Kimi 浏览器扩展');
    setText($('extbridge-setup-subtitle'), sib
      ? `当前由 ${sibName} 负责浏览器扩展分流，确认下方模型设置后将平滑切换至 KimiWork +。`
      : '确认导入范围、官方模型与默认设置后立即开启，关闭时自动还原系统代理。');
    setText($('extbridge-setup-mode-all-label'), `导入全部本机模型（${models.length} 个）`);

    const allRadio = $('extbridge-setup-mode-all');
    const selRadio = $('extbridge-setup-mode-selected');
    if (allRadio) { allRadio.checked = draft.modelSyncMode !== 'selected'; allRadio.disabled = busyExtBridge; }
    if (selRadio) { selRadio.checked = draft.modelSyncMode === 'selected'; selRadio.disabled = busyExtBridge; }

    const isSelected = draft.modelSyncMode === 'selected';
    const validSelectedCount = models.filter((m) => draft.selectedModelIds.has(m.id)).length;
    const effectiveCount = isSelected ? validSelectedCount : models.length;
    setHidden($('extbridge-setup-selected-actions'), !isSelected);
    setText($('extbridge-setup-selected-count'), `已选 ${validSelectedCount} / ${models.length}`);
    const setupAllBtn = $('extbridge-setup-select-all');
    const setupNoneBtn = $('extbridge-setup-select-none');
    if (setupAllBtn) setupAllBtn.disabled = busyExtBridge;
    if (setupNoneBtn) setupNoneBtn.disabled = busyExtBridge;
    setHidden($('extbridge-setup-model-list'), !isSelected);
    const setupEmptyWarn = $('extbridge-setup-empty-warn');
    setHidden(setupEmptyWarn, effectiveCount > 0);
    if (setupEmptyWarn && effectiveCount === 0) {
      setText(
        setupEmptyWarn,
        models.length === 0
          ? '本机网关暂未添加模型，开启后会自动保留官方模型；添加本机模型后会自动同步。'
          : '未勾选模型时会自动保留官方模型，避免扩展下拉框为空。',
      );
    }
    if (isSelected) {
      renderExtBridgeChecklist($('extbridge-setup-model-list'), models, draft.selectedModelIds, {
        disabled: busyExtBridge,
        onToggle(id, checked) {
          if (checked) draft.selectedModelIds.add(id);
          else draft.selectedModelIds.delete(id);
          if (draft.defaultModelId && !draft.selectedModelIds.has(draft.defaultModelId)) {
            draft.defaultModelId = '';
          }
          renderExtBridgeSetupModal(state.data);
        },
      });
    }

    const hideToggle = $('extbridge-setup-hide-official');
    if (hideToggle) {
      hideToggle.checked = draft.hideOfficialModels;
      hideToggle.disabled = busyExtBridge;
    }

    const scopedModels = isSelected ? models.filter((m) => draft.selectedModelIds.has(m.id)) : models;
    if (draft.defaultModelId && !scopedModels.some((m) => m.id === draft.defaultModelId)) {
      draft.defaultModelId = '';
    }
    const setupDefaultSel = $('extbridge-setup-default-model');
    fillExtBridgeModelSelect(setupDefaultSel, scopedModels, draft.defaultModelId, {
      emptyLabel: draft.hideOfficialModels ? '自动使用首个本机模型' : '跟随官方默认',
      staleSuffix: '（未在当前导入范围）',
    });
    if (setupDefaultSel) setupDefaultSel.disabled = busyExtBridge;
    const setupQuickSel = $('extbridge-setup-quick-model');
    fillExtBridgeModelSelect(setupQuickSel, models, draft.targetModelId, {
      emptyLabel: '官方默认（调用官方 K2.8 模型）',
    });
    if (setupQuickSel) setupQuickSel.disabled = busyExtBridge;

    const setupCloseBtn = $('extbridge-setup-close');
    if (setupCloseBtn) setupCloseBtn.disabled = busyExtBridge;
    const setupCancelBtn = $('extbridge-setup-cancel');
    if (setupCancelBtn) setupCancelBtn.disabled = busyExtBridge;
    const confirmBtn = $('extbridge-setup-confirm');
    if (confirmBtn) {
      confirmBtn.disabled = busyExtBridge;
      setText(confirmBtn, busyExtBridge ? '正在接入…' : (sib ? '确认并切回本软件代理' : '确认并一键接入'));
    }
  }

  function extBridgeClashRule(port) {
    const p = Number(port) || 28766;
    return [
      '# proxies 段落增加本机中转：',
      `- { name: KimiWorkExt, type: http, server: 127.0.0.1, port: ${p} }`,
      '# rules 顶部增加扩展精确分流：',
      '- DOMAIN,agent-gw.kimi.com,KimiWorkExt',
    ].join('\n');
  }

  async function saveExtBridge(patch, { silent = false } = {}) {
    if (busyExtBridge || !state.data) return false;
    const focusTarget = captureExtBridgeFocus();
    busyExtBridge = true;
    setExtBridgeModalControlsDisabled(true);
    try {
      const touchesModelCfg = patch.modelSyncMode !== undefined
        || patch.selectedModelIds !== undefined
        || patch.hideOfficialModels !== undefined
        || patch.defaultModelId !== undefined
        || patch.targetModelId !== undefined
        || patch.overrideQuickActions !== undefined;
      const body = {
        revision: state.data.revision,
        ...(touchesModelCfg ? { injectModels: true, overrideOfficial: false } : {}),
        ...patch,
      };
      const res = await request(API.extBridge, {
        method: 'POST',
        body,
      });
      applyUpdatedState(res?.state);
      if (!silent) {
        const nextEb = res?.state?.extBridge || {};
        const syncSuffix = nextEb.enabled === true && Number(nextEb?.runtime?.modelsSyncedAt || 0) > 0
          ? '，浏览器扩展将在约 5 秒内自动刷新。'
          : '。';
        if (patch.targetModelId !== undefined || patch.overrideQuickActions !== undefined) {
          const target = resolveExtBridgeTarget(nextEb);
          showToast(
            nextEb.overrideQuickActions === true && target
              ? `网页划词翻译/解释模型已设为：${target.label}`
              : '网页划词翻译/解释已设为官方默认（调用官方 K2.8 模型）。',
            'ok',
          );
        } else if (patch.hideOfficialModels !== undefined) {
          const count = resolveExtBridgeInjectedCount(nextEb);
          showToast(
            nextEb.hideOfficialModels === true
              ? (count > 0
                ? `已开启隐藏官方模型（侧边栏仅显示 ${count} 个本机模型）${syncSuffix}`
                : `已开启隐藏官方模型，但当前未选中本机模型，已自动保留官方模型以防列表为空${syncSuffix}`)
              : `已恢复显示官方模型（官方在前、本机在后）${syncSuffix}`,
            'ok',
          );
        } else if (patch.defaultModelId !== undefined) {
          const def = resolveExtBridgeDefaultModel(nextEb);
          showToast(
            def
              ? `侧边栏固定默认模型已设为：${def.label}${syncSuffix}`
              : `侧边栏默认模型已恢复自动选择${syncSuffix}`,
            'ok',
          );
        } else if (patch.modelSyncMode !== undefined || patch.selectedModelIds !== undefined) {
          const count = resolveExtBridgeInjectedCount(nextEb);
          showToast(
            nextEb.modelSyncMode === 'selected'
              ? `已更新指定导入模型（共 ${count} 个）${syncSuffix}`
              : `已切换为导入全部本机模型（共 ${count} 个）${syncSuffix}`,
            'ok',
          );
        } else if (patch.enabled === true) {
          const trusted = res?.state?.extBridge?.runtime?.cert?.trusted === true;
          showToast(trusted ? '已开启 Kimi 浏览器扩展接入。' : '扩展中转已启动，请点击「一键开启接入」完成证书与系统分流配置。', 'ok');
        } else if (patch.enabled === false) {
          showToast('已关闭 Kimi 浏览器扩展接入。', 'ok');
        } else {
          showToast('浏览器扩展接入设置已保存。', 'ok');
        }
      }
      return true;
    } catch (error) {
      showToast(error?.message || '保存浏览器扩展接入设置失败。', 'error');
      render(state.data);
      return false;
    } finally {
      busyExtBridge = false;
      renderExtBridgeModal(state.data);
      restoreExtBridgeFocus(focusTarget);
      if (typeof onExtBridgeIdle === 'function') onExtBridgeIdle();
    }
  }

  async function runExtBridgeTakeover(enabled, extraPatch = {}) {
    if (busyExtBridge || !state.data) return false;
    const focusTarget = captureExtBridgeFocus();
    busyExtBridge = true;
    setExtBridgeModalControlsDisabled(true);
    setText($('extbridge-takeover-btn'), '正在处理…');
    renderExtBridgeSetupModal(state.data);
    try {
      const res = await request(API.extBridgeTakeover, {
        method: 'POST',
        body: {
          revision: state.data.revision,
          enabled: Boolean(enabled),
          ...(enabled ? { injectModels: true, overrideOfficial: false } : {}),
          ...extraPatch,
        },
      });
      applyUpdatedState(res?.state);
      const tk = res?.takeover || {};
      const nextEb = res?.state?.extBridge || {};
      const target = resolveExtBridgeTarget(nextEb);
      const sp = tk.systemProxy || nextEb?.runtime?.systemProxy || {};
      if (enabled) {
        if (tk.warning === 'sysproxy_conflict_pac' || sp.conflictPac) {
          if (modals.extbridgeSetup && !modals.extbridgeSetup.hidden) {
            closeModal('extbridgeSetup', { force: true });
            openModal('extbridge');
          }
          setSubtab('extbridge', 'advanced', { persist: false });
          const fold = $('extbridge-advanced-fold');
          if (fold) fold.open = true;
          showToast('检测到系统已启用其他自动代理配置，暂不自动替换。请在「高级与分流」复制 1 行规则手动加入。', 'warn');
        } else if (sp.active) {
          const hasReplace = nextEb.overrideQuickActions === true;
          const hideOfficial = nextEb.hideOfficialModels === true;
          const injectedCount = resolveExtBridgeInjectedCount(nextEb);
          let modelNote = `，已在扩展下拉框加入 ${injectedCount} 个本机模型`;
          if (hideOfficial && injectedCount === 0) {
            modelNote = hasReplace && target && target.available
              ? `，未选中本机模型已自动保留官方列表，划词模型为「${target.label}」`
              : '，未选中本机模型，已自动保留官方模型以防列表为空';
          } else if (hasReplace && target && target.available) {
            modelNote = hideOfficial
              ? `，侧边栏仅显示 ${injectedCount} 个本机模型，划词模型为「${target.label}」`
              : `，划词模型为「${target.label}」`;
          } else if (hideOfficial) {
            modelNote = `，侧边栏仅显示 ${injectedCount} 个本机模型`;
          }
          const chainNote = sp.chainedProxy ? `（已自动串联现有代理 ${sp.chainedProxy}）` : '';
          showToast(`已一键开启浏览器扩展接入${modelNote}${chainNote}。`, 'ok');
        } else {
          showToast('浏览器扩展中转已启动。', 'ok');
        }
      } else {
        const warning = tk.warning;
        const hasWarning = typeof warning === 'string' ? warning.length > 0 : Boolean(warning);
        if (hasWarning) {
          setSubtab('extbridge', 'advanced', { persist: false });
          const fold = $('extbridge-advanced-fold');
          if (fold) fold.open = true;
          const reason = String(warning).trim() === 'sysproxy_restore_cancelled'
            ? '系统分流还原被取消'
            : '系统分流还原未完成';
          showToast(`已关闭扩展接入；${reason}，请在「高级与分流」点击「还原系统分流」。`, 'warn');
        } else {
          showToast('已关闭浏览器扩展接入，并还原系统分流设置。', 'ok');
        }
      }
      return true;
    } catch (error) {
      showToast(error?.message || (enabled ? '一键开启浏览器扩展接入失败。' : '关闭浏览器扩展接入失败。'), 'error');
      render(state.data);
      return false;
    } finally {
      busyExtBridge = false;
      renderExtBridgeModal(state.data);
      renderExtBridgeSetupModal(state.data);
      restoreExtBridgeFocus(focusTarget);
      if (typeof onExtBridgeIdle === 'function') onExtBridgeIdle();
    }
  }

  async function runExtBridgeSysProxy(apply) {
    if (busyExtBridgeSysProxy) return;
    busyExtBridgeSysProxy = true;
    renderExtBridgeModal(state.data);
    try {
      const res = await request(apply ? API.extBridgeSysProxyApply : API.extBridgeSysProxyRestore, {
        method: 'POST',
        body: {},
      });
      applyUpdatedState(res?.state);
      const sp = res?.systemProxy || res?.state?.extBridge?.runtime?.systemProxy || {};
      if (sp.siblingOwner || (apply && !sp.active)) {
        showToast('系统分流归属已改变，已保留当前配置。', 'warn');
      } else if (apply) {
        const chainNote = sp.chainedProxy ? `（已串联现有代理 ${sp.chainedProxy}）` : '';
        showToast(`系统自动分流已生效${chainNote}。`, 'ok');
      } else {
        showToast('已还原系统自动分流设置。', 'ok');
      }
    } catch (error) {
      showToast(error?.message || (apply ? '恢复系统分流失败。' : '还原系统分流失败。'), 'error');
      if (typeof onRefresh === 'function') void onRefresh({ silent: true, force: true });
    } finally {
      busyExtBridgeSysProxy = false;
      renderExtBridgeModal(state.data);
    }
  }

  async function runExtBridgeCert(install) {
    if (busyExtBridgeCert) return;
    busyExtBridgeCert = true;
    renderExtBridgeModal(state.data);
    try {
      const res = await request(install ? API.extBridgeCertInstall : API.extBridgeCertUninstall, {
        method: 'POST',
        body: {},
      });
      applyUpdatedState(res?.state);
      showToast(install ? '本机专用证书已安装并受系统信任。' : '已卸载本机专用证书。', 'ok');
    } catch (error) {
      showToast(error?.message || (install ? '安装本机专用证书失败。' : '卸载本机专用证书失败。'), 'error');
      if (typeof onRefresh === 'function') void onRefresh({ silent: true, force: true });
    } finally {
      busyExtBridgeCert = false;
      renderExtBridgeModal(state.data);
    }
  }

  async function runExtBridgeTest() {
    if (busyExtBridgeTest) return;
    busyExtBridgeTest = true;
    const btn = $('extbridge-test-btn');
    const banner = $('extbridge-test-result');
    if (btn) { btn.disabled = true; setText(btn, '正在测试…'); }
    try {
      const res = await request(API.extBridgeTest, { method: 'POST', body: {} });
      const r = res?.result || {};
      if (banner) {
        let msg = '';
        let tone = 'warn';
        if (r.ok) {
          tone = 'ok';
          msg = `连通正常：本机中转已监听（${r.listenAddr || ''}），证书受系统信任，HTTPS 握手成功，已准备注入 ${Number(r.injectedModelCount || 0)} 个模型（${Number(r.durationMs || 0)} ms）。`;
        } else if (!r.proxyRunning) {
          tone = 'bad';
          msg = '本机中转尚未启动，请先点击上方「一键开启接入」或打开开关。';
        } else if (r.tlsHandshakeOk && r.modelsEndpointOk && !r.certTrusted) {
          tone = 'warn';
          msg = `本机中转与模型注入已就绪（${Number(r.injectedModelCount || 0)} 个模型），但系统尚未信任本机专用证书；请先点上方「一键安装证书」。`;
        } else {
          tone = 'bad';
          msg = `连通测试未通过：${r.error || '请检查端口与证书状态后重试。'}`;
        }
        banner.dataset.tone = tone;
        setText(banner, msg);
        setHidden(banner, false);
      }
      if (typeof onRefresh === 'function') void onRefresh({ silent: true, force: true });
    } catch (error) {
      if (banner) {
        banner.dataset.tone = 'bad';
        setText(banner, error?.message || '连通测试失败。');
        setHidden(banner, false);
      }
    } finally {
      busyExtBridgeTest = false;
      if (btn) { btn.disabled = false; setText(btn, '测试连通'); }
    }
  }

  function renderExtBridgeModal(data) {
    const eb = data?.extBridge || {};
    const rt = eb.runtime || {};
    const cert = rt.cert || {};
    const sp = rt.systemProxy || {};
    const sib = sp.siblingOwner || null;
    const sibName = sib ? String(sib.appName || sib.appId || '其他 Kimi 增强软件') : '';
    const confUrl = String(sp.configuredUrl || '');
    const isOwnUrl = /^http:\/\/(?:127\.0\.0\.1|localhost):\d+\/(?:kwp-)?extbridge\.pac$/i.test(confUrl);
    const canRestoreOwnProxy = Boolean(sp.ownService || (!sib && !sp.conflictPac && (sp.active || isOwnUrl)));
    const port = Number(rt.port || eb.port || 28766);
    const enabled = eb.enabled === true;
    const autoSysProxy = eb.autoSystemProxy !== false;
    const overrideQuick = eb.overrideQuickActions === true;
    const hideOfficial = eb.hideOfficialModels === true;
    const syncMode = eb.modelSyncMode === 'selected' ? 'selected' : 'all';
    const models = Array.isArray(eb.models) ? eb.models : [];
    const selectedSet = new Set(Array.isArray(eb.selectedModelIds) ? eb.selectedModelIds : []);
    const injectedCount = resolveExtBridgeInjectedCount(eb);
    const target = resolveExtBridgeTarget(eb);
    const defaultModel = resolveExtBridgeDefaultModel(eb);
    const syncStatus = resolveExtBridgeSyncStatus(eb);

    const enabledToggle = $('extbridge-modal-enabled');
    if (enabledToggle) {
      enabledToggle.checked = enabled;
      enabledToggle.disabled = busyExtBridge;
    }

    const modalStatus = $('extbridge-modal-status');
    if (modalStatus) {
      if (sib) {
        setText(modalStatus, `当前由 ${sibName} 代理`);
        modalStatus.dataset.tone = 'warn';
      } else if (!enabled) {
        setText(modalStatus, canRestoreOwnProxy ? '未开启 · 待还原系统分流' : '未开启');
        modalStatus.dataset.tone = canRestoreOwnProxy ? 'warn' : 'neutral';
      } else if (rt.running && cert.trusted && sp.active) {
        setText(modalStatus, '已一键接入');
        modalStatus.dataset.tone = 'ok';
      } else if (rt.running && cert.trusted) {
        setText(modalStatus, autoSysProxy ? '待启用系统分流' : `运行中 · 手动分流 :${port}`);
        modalStatus.dataset.tone = autoSysProxy ? 'warn' : 'ok';
      } else if (rt.running) {
        setText(modalStatus, '待安装证书');
        modalStatus.dataset.tone = 'warn';
      } else {
        setText(modalStatus, '未监听（检查端口）');
        modalStatus.dataset.tone = 'bad';
      }
    }

    const takeoverBtn = $('extbridge-takeover-btn');
    if (takeoverBtn) {
      takeoverBtn.disabled = busyExtBridge || busyExtBridgeCert || busyExtBridgeSysProxy;
      const needsSwitch = Boolean(sib);
      if (busyExtBridge) {
        setText(takeoverBtn, '正在处理…');
      } else if (needsSwitch) {
        setText(takeoverBtn, '切回本软件代理');
      } else if (!enabled) {
        setText(takeoverBtn, '一键开启接入');
      } else if (!cert.trusted) {
        setText(takeoverBtn, '安装证书并生效');
      } else if (autoSysProxy && !sp.active && !sp.conflictPac) {
        setText(takeoverBtn, '开启系统分流');
      } else {
        setText(takeoverBtn, '关闭接入');
      }
      const primaryAction = needsSwitch || !enabled || !cert.trusted || (autoSysProxy && !sp.active && !sp.conflictPac);
      takeoverBtn.classList?.toggle('btn--primary', primaryAction);
      takeoverBtn.classList?.toggle('btn--outline', !primaryAction);
    }

    const sysApplyBtn = $('extbridge-sysproxy-apply-btn');
    if (sysApplyBtn) {
      const showRecover = enabled && rt.running && cert.trusted && !sp.active && !sp.conflictPac && !sib && sp.supported !== false;
      setHidden(sysApplyBtn, !showRecover);
      sysApplyBtn.disabled = busyExtBridgeSysProxy || busyExtBridge;
      setText(sysApplyBtn, busyExtBridgeSysProxy ? '正在恢复…' : '恢复系统分流');
    }

    const sysRestoreBtn = $('extbridge-sysproxy-restore-btn');
    if (sysRestoreBtn) {
      setHidden(sysRestoreBtn, !canRestoreOwnProxy);
      sysRestoreBtn.disabled = busyExtBridgeSysProxy || busyExtBridge;
      setText(sysRestoreBtn, busyExtBridgeSysProxy ? '正在还原…' : '还原系统分流');
    }

    const sysProxyLine = $('extbridge-sysproxy-line');
    if (sysProxyLine) {
      if (sib) {
        setText(sysProxyLine, sp.ownService ? "还原仅清理 KimiWork + 负责的接口。切回会接替另一款应用的分流。" : `当前浏览器扩展分流正由 ${sibName} 负责，两款软件互不冲突；如需切回本软件，点击「切回本软件代理」即可平滑切换。`);
      } else if (sp.conflictPac) {
        setText(sysProxyLine, `检测到系统正在使用其他自动代理脚本（${sp.conflictPacUrl || '已配置'}），为免覆盖原有规则未自动替换；请切到「高级与分流」页签查看手动分流规则。`);
      } else if (enabled && rt.running && cert.trusted && sp.active) {
        if (sp.chainedProxy) {
          setText(sysProxyLine, `系统自动分流已生效（仅分流扩展域名，其余网站已自动串联现有代理 ${sp.chainedProxy}）。`);
        } else {
          setText(sysProxyLine, '系统自动分流已生效（仅分流扩展域名，其余网站直连或继续走 TUN）。');
        }
      } else if (enabled && rt.running && cert.trusted && !sp.active) {
        setText(sysProxyLine, autoSysProxy
          ? '系统自动分流当前未生效（可能被代理软件重设）；点右侧「恢复系统分流」即可一键重新挂回。'
          : `当前使用手动分流模式（本机中转 127.0.0.1:${port}），如需免手动配置可在「高级与分流」页签开启自动系统分流。`);
      } else if (enabled && !cert.trusted) {
        setText(sysProxyLine, '尚未安装本机专用证书；点击「安装证书并生效」，确认一次系统提示后即可立即生效。');
      } else if (canRestoreOwnProxy) {
        setText(sysProxyLine, '浏览器扩展接入已关闭，但 KimiWork + 的系统分流仍在系统中；请切到「高级与分流」点击「还原系统分流」恢复原有代理设置。');
      } else {
        const chainHint = sp.chainedProxy ? `（已探测到现有系统代理 ${sp.chainedProxy}，开启后会自动串联，不冲突）` : '（兼容无代理与 TUN 模式，关闭即自动还原）';
        setText(sysProxyLine, `开启时自动配置系统分流并安装专用证书${chainHint}。`);
      }
    }

    const statsLine = $('extbridge-stats-line');
    if (statsLine) {
      if (rt.lastError) {
        setText(statsLine, `最近异常：${rt.lastError}`);
      } else if (Number(rt.interceptedRequests || 0) > 0 || Number(rt.passthroughRequests || 0) > 0) {
        const parts = [`已转发 ${Number(rt.interceptedRequests || 0)} 次`];
        if (rt.lastModel) parts.push(`最近实际服务模型 ${rt.lastModel}`);
        parts.push(`直通官方 ${Number(rt.passthroughRequests || 0)} 次`);
        setText(statsLine, parts.join(' · '));
      } else {
        setText(statsLine, '在浏览器扩展侧边栏发一条消息后，这里会实时显示「已转发」次数与最近实际提供服务的模型名称。');
      }
    }

    const syncBanner = $('extbridge-sync-banner');
    if (syncBanner) {
      const showSync = enabled && rt.running && Boolean(syncStatus.text);
      setHidden(syncBanner, !showSync);
      if (showSync) {
        syncBanner.dataset.tone = syncStatus.tone;
        setText(syncBanner, syncStatus.text);
      }
    }

    const callout = $('extbridge-active-model-callout');
    const calloutName = $('extbridge-active-model-name');
    const calloutNote = $('extbridge-active-model-note');
    if (callout && calloutName && calloutNote) {
      const scopeText = syncMode === 'selected'
        ? `仅导入指定的 ${injectedCount} / ${models.length} 个模型`
        : `同步全部 ${injectedCount} 个本机模型`;
      const officialText = hideOfficial
        ? (injectedCount > 0 ? '已隐藏官方模型（仅展示本机模型）' : '已勾选隐藏官方，但当前未选本机模型（自动保留官方）')
        : '官方模型在前、本机模型在后';
      const defaultText = defaultModel
        ? (defaultModel.available && defaultModel.inScope ? `固定默认：${defaultModel.displayName}` : `默认模型未生效（${defaultModel.displayName}）`)
        : (hideOfficial ? '默认自动选首个本机模型' : '默认跟随官方');
      if (!enabled) {
        callout.dataset.tone = 'neutral';
        setText(calloutName, '尚未开启');
        setText(calloutNote, '点击「一键开启接入」即可代理 Chrome / Edge 的 Kimi 浏览器扩展；可在「模型与划词」中设置导入范围、隐藏官方模型、固定默认模型与网页划词模型。');
      } else if (overrideQuick && target && !target.available) {
        callout.dataset.tone = 'bad';
        setText(calloutName, `划词替换模型已停用（${target.id}）`);
        setText(calloutNote, '划词请求会被拦截报错（绝不静默扣 Work 额度），请前往「模型与划词」改选已启用模型或切回「官方默认」。');
      } else if (overrideQuick && target) {
        callout.dataset.tone = cert.trusted ? 'ok' : 'warn';
        setText(calloutName, `${hideOfficial && injectedCount > 0 ? `仅本机 ${injectedCount} 个模型` : '浏览器扩展下拉框自由选择'} · 划词模型：${target.label}`);
        setText(calloutNote, cert.trusted
          ? `${scopeText} · ${officialText} · ${defaultText}；网页划词翻译/解释改走「${target.label}」。`
          : '划词模型已指定，完成上方证书安装后即可在浏览器扩展中生效。');
      } else if (hideOfficial && injectedCount > 0) {
        callout.dataset.tone = cert.trusted ? 'ok' : 'warn';
        setText(calloutName, `已隐藏官方模型 · 仅显示 ${injectedCount} 个本机模型${defaultModel && defaultModel.available && defaultModel.inScope ? ` · 默认：${defaultModel.displayName}` : ''}`);
        setText(calloutNote, `${scopeText} · ${defaultText}；网页划词翻译/解释为官方默认（调用官方 K2.8 模型）。`);
      } else {
        callout.dataset.tone = cert.trusted ? 'ok' : 'warn';
        setText(calloutName, `浏览器扩展下拉框自由选择（已注入 ${injectedCount} 个本机模型）${defaultModel && defaultModel.available && defaultModel.inScope ? ` · 默认：${defaultModel.displayName}` : ''}`);
        setText(calloutNote, `${scopeText} · ${officialText} · ${defaultText}；网页划词翻译/解释为官方默认（调用官方 K2.8 模型）。`);
      }
    }

    const guideModelRule = $('extbridge-guide-model-rule');
    if (guideModelRule) {
      if (overrideQuick && target && target.available) {
        setText(guideModelRule, `首次接入待原缓存到期后自动刷新，之后每次调整约 5 秒内自动同步（无需重载扩展）；网页划词翻译/解释已指定由「${target.label}」服务。`);
      } else {
        setText(guideModelRule, '首次接入待原缓存到期后自动刷新，之后每次调整约 5 秒内自动同步（无需重载扩展）；网页划词翻译/解释保持官方默认（调用官方 K2.8 模型）。');
      }
    }

    // Tab 2: 模型与划词
    setText($('extbridge-sync-all-label'), `导入全部本机模型（${models.length} 个）`);
    const syncAllRadio = $('extbridge-sync-all');
    const syncSelRadio = $('extbridge-sync-selected');
    if (syncAllRadio) { syncAllRadio.checked = syncMode !== 'selected'; syncAllRadio.disabled = busyExtBridge; }
    if (syncSelRadio) { syncSelRadio.checked = syncMode === 'selected'; syncSelRadio.disabled = busyExtBridge; }

    const isSelectedMode = syncMode === 'selected';
    setHidden($('extbridge-selected-actions'), !isSelectedMode);
    setText($('extbridge-selected-count'), `已选 ${injectedCount} / ${models.length}`);
    const selectAllBtn = $('extbridge-select-all-btn');
    const selectNoneBtn = $('extbridge-select-none-btn');
    if (selectAllBtn) selectAllBtn.disabled = busyExtBridge;
    if (selectNoneBtn) selectNoneBtn.disabled = busyExtBridge;
    const checklistWrap = $('extbridge-selected-models-wrap');
    setHidden(checklistWrap, !isSelectedMode);
    setHidden($('extbridge-selected-empty-warn'), !isSelectedMode || injectedCount > 0);
    if (isSelectedMode) {
      renderExtBridgeChecklist(checklistWrap, models, selectedSet, {
        disabled: busyExtBridge,
        onToggle(id, checked) {
          const next = new Set(selectedSet);
          if (checked) next.add(id);
          else next.delete(id);
          const nextList = models.filter((m) => next.has(m.id)).map((m) => m.id);
          const patch = { modelSyncMode: 'selected', selectedModelIds: nextList };
          if (eb.defaultModelId && !next.has(eb.defaultModelId)) {
            patch.defaultModelId = '';
          }
          void saveExtBridge(patch);
        },
      });
    }

    const hideOfficialToggle = $('extbridge-hide-official-toggle');
    if (hideOfficialToggle) {
      hideOfficialToggle.checked = hideOfficial;
      hideOfficialToggle.disabled = busyExtBridge;
    }

    const scopedModels = isSelectedMode ? models.filter((m) => selectedSet.has(m.id)) : models;
    const defaultSel = $('extbridge-default-model-select');
    fillExtBridgeModelSelect(defaultSel, scopedModels, eb.defaultModelId || '', {
      emptyLabel: hideOfficial ? '自动使用首个本机模型' : '跟随官方默认',
      staleSuffix: '（未在当前导入范围或已停用）',
    });
    if (defaultSel) defaultSel.disabled = busyExtBridge;

    const modelsSyncHint = $('extbridge-models-sync-hint');
    if (modelsSyncHint) {
      setText(modelsSyncHint, syncStatus.text || '修改后立即保存；开启接入且完成首次同步后，浏览器扩展会在约 5 秒内自动刷新列表。');
    }

    const certBadge = $('extbridge-cert-badge');
    if (certBadge) {
      if (cert.trusted) {
        setText(certBadge, '证书已信任');
        certBadge.dataset.tone = 'ok';
      } else if (cert.exists) {
        setText(certBadge, '证书待信任');
        certBadge.dataset.tone = 'warn';
      } else {
        setText(certBadge, '证书未生成');
        certBadge.dataset.tone = 'neutral';
      }
    }

    const certMeta = $('extbridge-cert-meta');
    if (certMeta) {
      if (cert.exists && cert.fingerprintSha256) {
        const shortFp = String(cert.fingerprintSha256).slice(0, 16);
        const exp = cert.expiresAt ? String(cert.expiresAt).slice(0, 10) : '';
        setText(certMeta, `SHA-256 ${shortFp}…${exp ? ` · 有效期至 ${exp}` : ''}`);
        setHidden(certMeta, false);
      } else {
        setHidden(certMeta, true);
      }
    }

    const installBtn = $('extbridge-cert-install');
    if (installBtn) {
      installBtn.disabled = busyExtBridgeCert || busyExtBridge;
      setText(installBtn, busyExtBridgeCert ? '正在处理…' : (cert.trusted ? '重新安装证书' : '一键安装证书'));
    }
    const uninstallBtn = $('extbridge-cert-uninstall');
    if (uninstallBtn) {
      uninstallBtn.disabled = busyExtBridgeCert || busyExtBridge;
      setHidden(uninstallBtn, !cert.exists && !cert.trusted);
    }

    const modelSel = $('extbridge-model-select');
    if (modelSel) {
      const selectedQuickId = overrideQuick ? String(eb.targetModelId || '') : '';
      fillExtBridgeModelSelect(modelSel, models, selectedQuickId, {
        emptyLabel: '官方默认（调用官方 K2.8 模型）',
      });
      modelSel.disabled = busyExtBridge;
    }

    const autoSysToggle = $('extbridge-autosysproxy-toggle');
    if (autoSysToggle) {
      autoSysToggle.checked = autoSysProxy;
      autoSysToggle.disabled = busyExtBridge;
    }
    const savePortBtn = $('extbridge-save-port-btn');
    if (savePortBtn) savePortBtn.disabled = busyExtBridge;

    const portInput = $('extbridge-port-input');
    if (portInput && document.activeElement !== portInput) {
      portInput.value = String(port);
    }

    setText($('extbridge-clash-snippet'), extBridgeClashRule(port));
    setText($('extbridge-omega-snippet'), `127.0.0.1:${port}`);
    setText($('extbridge-pac-snippet'), `http://127.0.0.1:${port}/kwp-extbridge.pac`);
  }

  async function saveKernelTuning(policyPatch, { resetAll = false } = {}) {
    if (busyKernel || !state.data) return;
    busyKernel = true;
    try {
      let body;
      if (resetAll) {
        body = { resetAll: true };
      } else {
        const cur = state.data.kernelTuning?.policy || {};
        const next = {
          imageMode: cur.imageMode || 'inherit',
          subagentMode: cur.subagentMode || 'inherit',
          ...(cur.imageMode === 'custom' && cur.imageMaxEdgePx ? { imageMaxEdgePx: cur.imageMaxEdgePx } : {}),
          ...(cur.subagentMode === 'custom' && cur.subagentTimeoutMs ? { subagentTimeoutMs: cur.subagentTimeoutMs } : {}),
          ...policyPatch,
        };
        if (next.imageMode !== 'custom') delete next.imageMaxEdgePx;
        if (next.subagentMode !== 'custom') delete next.subagentTimeoutMs;
        body = { policy: next };
      }
      const result = await request(API.kernelTuning, { method: 'POST', body: { ...body, revision: state.data.revision } });
      if ([result?.context, result?.kernelTuning].some(item => item?.status === 'conflict')) {
        showToast('检测到 Kimi 配置冲突，请核对配置文件后重试。', 'error');
        if (typeof onRefresh === 'function') await onRefresh({ silent: true, force: true });
        return;
      }
      if (typeof onRefresh === 'function') await onRefresh({ silent: true, force: true });
      showToast(resetAll ? '已全部恢复为 Kimi 3.2.33 官方默认参数。' : '内核调优参数已保存，新建会话后生效。', 'ok');
    } catch (error) {
      showToast(error?.message || '保存内核调优参数失败。', 'error');
    } finally {
      busyKernel = false;
    }
  }

  function renderProxyModal(data) {
    const input = $('proxy-url-input');
    const authHint = $('proxy-auth-hint');
    const enabledToggle = $('proxy-modal-enabled');
    const connList = $('proxy-conn-list');
    const proxy = data?.proxy || {};
    if (enabledToggle) enabledToggle.checked = proxy.enabled === true;
    if (input && document.activeElement !== input) {
      input.value = proxy.url || '';
    }
    if (authHint) {
      setHidden(authHint, !proxy.hasAuth);
      if (proxy.hasAuth) setText(authHint, '当前代理包含认证信息，已加密保存在本机，输入框中仅显示脱敏地址。');
    }
    if (!connList) return;
    const conns = (Array.isArray(data?.connections?.saved) ? data.connections.saved : []).filter((c) => c && !c.legacy);
    if (!conns.length) {
      connList.replaceChildren(el('p', 'hint', '还没有添加服务商；添加服务商后可在这里单独指定直连或代理。'));
      return;
    }
    connList.replaceChildren(...conns.map((c) => {
      const row = el('div', 'setting-row setting-row--compact');
      const left = el('div', 'setting-row__info');
      left.append(el('strong', 'setting-row__title', c.name || c.id), el('p', 'setting-row__desc mono', c.baseURL || ''));
      const sel = document.createElement('select');
      sel.className = 'setting-select';
      sel.setAttribute('aria-label', `${c.name || c.id} 网络出口策略`);
      for (const opt of PROXY_POLICIES) {
        const option = document.createElement('option');
        option.value = opt.value;
        option.textContent = opt.label;
        sel.append(option);
      }
      sel.value = c.proxyPolicy || 'system';
      sel.addEventListener('change', () => {
        void saveConnectionProxyPolicy(c.id, sel.value);
      });
      row.append(left, sel);
      return row;
    }));
  }

  function renderResilienceModal(data) {
    const res = data?.resilience || {};
    const retryToggle = $('resilience-retry-toggle');
    const notifyToggle = $('resilience-notify-toggle');
    if (retryToggle) retryToggle.checked = res.enabled === true && res.retryTransient === true;
    if (notifyToggle) notifyToggle.checked = res.enabled === true && res.notifyErrors === true;
    const list = $('resilience-alerts-list');
    if (!list) return;
    const alerts = Array.isArray(data?.recentAlerts) ? data.recentAlerts : [];
    if (!alerts.length) {
      list.replaceChildren(el('p', 'hint', '最近没有上游异常或瞬断救回记录。'));
      return;
    }
    list.replaceChildren(...alerts.slice().reverse().slice(0, 8).map((item) => {
      const card = el('div', 'alert-item' + (item.recovered ? ' alert-item--ok' : ''));
      const head = el('div', 'alert-item__head');
      head.append(
        el('strong', '', item.title || '网关提醒'),
        el('span', 'mono alert-item__meta', [item.model, item.httpStatus ? `HTTP ${item.httpStatus}` : ''].filter(Boolean).join(' · ')),
      );
      card.append(head, el('p', 'hint', item.message || ''));
      return card;
    }));
  }

  function renderKernelModal(data) {
    const kt = data?.kernelTuning || {};
    const policy = kt.policy || {};
    setText($('kernel-official-banner'), formatOfficialKernelSummary(kt));

    const imgMode = policy.imageMode === 'custom' && policy.imageMaxEdgePx ? String(policy.imageMaxEdgePx) : 'inherit';
    const imgGroup = $('kernel-image-group');
    if (imgGroup) {
      imgGroup.replaceChildren(...KERNEL_IMAGE_PRESETS.map((p) => {
        const btn = el('button', 'seg-btn', p.label);
        btn.type = 'button';
        btn.setAttribute('aria-pressed', String(imgMode === p.id));
        btn.addEventListener('click', () => {
          void saveKernelTuning(p.px ? { imageMode: 'custom', imageMaxEdgePx: p.px } : { imageMode: 'inherit' });
        });
        return btn;
      }));
    }

    const curMs = policy.subagentMode === 'custom' ? Number(policy.subagentTimeoutMs || 0) : 0;
    const activeTimeout = curMs ? (KERNEL_TIMEOUT_PRESETS.find((p) => p.ms === curMs)?.id || 'custom') : 'inherit';
    const timeoutGroup = $('kernel-timeout-group');
    if (timeoutGroup) {
      timeoutGroup.replaceChildren(...KERNEL_TIMEOUT_PRESETS.map((p) => {
        const btn = el('button', 'seg-btn', p.label);
        btn.type = 'button';
        btn.setAttribute('aria-pressed', String(activeTimeout === p.id));
        btn.addEventListener('click', () => {
          void saveKernelTuning(p.ms ? { subagentMode: 'custom', subagentTimeoutMs: p.ms } : { subagentMode: 'inherit' });
        });
        return btn;
      }));
    }

    const statusLine = $('kernel-tuning-status');
    if (statusLine) {
      const reason = kt.reason === 'config_missing'
        ? '尚未检测到 Kimi Work 初始化配置，先打开一次 Kimi Work 后修改会自动写入。'
        : kt.status === 'conflict'
          ? '检测到已有手动编辑的内核配置，为保护你的原设置未自动覆盖。'
          : kernelTuningStatusLabel(data);
      setText(statusLine, reason);
    }
  }

  function resetBackupExportModal() {
    exportSeq += 1;
    const pass = $('backup-export-pass');
    const pass2 = $('backup-export-pass2');
    const err = $('backup-export-error');
    const ok = $('backup-export-result');
    if (pass) pass.value = '';
    if (pass2) pass2.value = '';
    setHidden(err, true);
    setHidden(ok, true);
  }

  function resetBackupImportModal() {
    importFileSeq += 1;
    importBase64 = '';
    importFilename = '';
    importPreviewSummary = null;
    importPreviewPass = '';
    importPreviewSeq = 0;
    const fileInput = $('backup-import-file');
    const pass = $('backup-import-pass');
    if (fileInput) fileInput.value = '';
    if (pass) pass.value = '';
    setText($('backup-import-file-label'), '尚未选择 .kwp 加密配置包');
    setHidden($('backup-import-preview-box'), true);
    setHidden($('backup-import-error'), true);
    setText($('backup-import-summary'), '');
    const verifyBtn = $('backup-import-verify');
    if (verifyBtn) verifyBtn.disabled = false;
    const applyBtn = $('backup-import-apply');
    if (applyBtn) applyBtn.disabled = true;
  }

  async function doBackupExport() {
    if (busyBackup) return;
    const seq = exportSeq;
    const pass = $('backup-export-pass')?.value || '';
    const pass2 = $('backup-export-pass2')?.value || '';
    const errNode = $('backup-export-error');
    const okNode = $('backup-export-result');
    setHidden(errNode, true);
    setHidden(okNode, true);
    if (Array.from(pass.trim()).length < 10 || new Set(pass.trim()).size < 2) {
      setText(errNode, '加密口令至少需要 10 个字符，请避免只重复同一个字符。');
      setHidden(errNode, false);
      return;
    }
    if (pass !== pass2) {
      setText(errNode, '两次输入的口令不一致，请核对。');
      setHidden(errNode, false);
      return;
    }
    busyBackup = true;
    const btn = $('backup-export-submit');
    if (btn) btn.disabled = true;
    try {
      const res = await request(API.backupExport, {
        method: 'POST',
        body: { passphrase: pass, saveToFile: true },
      });
      if (seq !== exportSeq) return;
      $('backup-export-pass').value = '';
      $('backup-export-pass2').value = '';
      const summary = res?.summary || {};
      const msg = res?.savedPath
        ? `已加密导出至 ${res.savedPath}（含 ${summary.connectionCount || 0} 家服务商、${summary.modelCount || 0} 个模型、${summary.credentialCount || 0} 项加密密钥）。`
        : `已生成加密备份（含 ${summary.connectionCount || 0} 家服务商、${summary.modelCount || 0} 个模型）。`;
      setText(okNode, msg);
      setHidden(okNode, false);
      showToast('加密配置包已导出到下载目录。', 'ok');
    } catch (error) {
      if (seq !== exportSeq) return;
      setText(errNode, error?.message || '导出加密配置包失败。');
      setHidden(errNode, false);
    } finally {
      busyBackup = false;
      if (btn) btn.disabled = false;
    }
  }

  async function doBackupPreview() {
    if (busyBackup) return;
    const errNode = $('backup-import-error');
    const previewBox = $('backup-import-preview-box');
    const applyBtn = $('backup-import-apply');
    setHidden(errNode, true);
    setHidden(previewBox, true);
    if (applyBtn) applyBtn.disabled = true;
    /* 快照：预览期间改选文件或改口令都会让本次结果作废。 */
    const seq = importFileSeq;
    const base64 = importBase64;
    const filename = importFilename;
    const revision = state.data?.revision || '';
    importPreviewSummary = null;
    importPreviewPass = '';
    importPreviewRevision = '';
    const pass = $('backup-import-pass')?.value || '';
    if (!base64) {
      setText(errNode, '请先选择一个 .kwp 加密配置包文件。');
      setHidden(errNode, false);
      return;
    }
    if (!pass) {
      setText(errNode, '请输入导出时设置的加密口令。');
      setHidden(errNode, false);
      return;
    }
    busyBackup = true;
    const verifyBtn = $('backup-import-verify');
    if (verifyBtn) verifyBtn.disabled = true;
    try {
      const res = await request(API.backupImport, {
        method: 'POST',
        body: { passphrase: pass, dataBase64: base64, preview: true },
      });
      if (seq !== importFileSeq) return;
      if (pass !== $('backup-import-pass')?.value) return;
      importPreviewRevision = res?.revision || revision;
      importPreviewSummary = res?.summary || null;
      importPreviewPass = pass;
      importPreviewSeq = seq;
      const s = importPreviewSummary;
      setText($('backup-import-summary'), `验密成功（${filename || '.kwp'}）：包含 ${s.connectionCount || 0} 家服务商、${s.modelCount || 0} 个模型、${s.credentialCount || 0} 项密钥${s.proxyEnabled ? '与代理配置' : ''}。`);
      setHidden(previewBox, false);
      if (applyBtn) applyBtn.disabled = false;
    } catch (error) {
      if (seq !== importFileSeq) return;
      importPreviewSummary = null;
      importPreviewPass = '';
      setText(errNode, error?.message || '无法解密该配置包，请检查口令或文件。');
      setHidden(errNode, false);
    } finally {
      busyBackup = false;
      if (verifyBtn) verifyBtn.disabled = false;
    }
  }

  async function doBackupImport() {
    if (busyBackup || !importBase64 || !importPreviewSummary) return;
    /* 只确认当前文件与当前口令的预览：口令已被改动时不允许沿用旧预览。 */
    const pass = $('backup-import-pass')?.value || '';
    if (pass !== importPreviewPass || importPreviewSeq !== importFileSeq) {
      const errNode = $('backup-import-error');
      setText(errNode, '口令或文件已修改，请重新「验证口令并预览内容」后再导入。');
      setHidden(errNode, false);
      return;
    }
    const mode = $('backup-import-mode')?.value === 'replace' ? 'replace' : 'merge';
    const errNode = $('backup-import-error');
    setHidden(errNode, true);
    busyBackup = true;
    const applyBtn = $('backup-import-apply');
    if (applyBtn) applyBtn.disabled = true;
    const seq = importFileSeq;
    const base64 = importBase64;
    try {
      const res = await request(API.backupImport, {
        method: 'POST',
        body: {
          passphrase: pass,
          dataBase64: base64,
          preview: false,
          mode,
          revision: importPreviewRevision,
        },
      });
      if (seq !== importFileSeq) {
        if (typeof onRefresh === 'function') await onRefresh({ silent: true, force: true });
        return;
      }
      applyUpdatedState(res?.state);
      closeModal('backupImport');
      showToast(mode === 'replace' ? '已覆盖导入加密配置包，正在同步到 Kimi Work。' : '已合并导入加密配置包，正在同步到 Kimi Work。', 'ok');
    } catch (error) {
      if (seq !== importFileSeq) return;
      setText(errNode, error?.message || '导入配置包失败，原有配置已完整保留。');
      setHidden(errNode, false);
    } finally {
      busyBackup = false;
      if (applyBtn && seq === importFileSeq) applyBtn.disabled = !importPreviewSummary;
    }
  }

  async function copyText(text, label) {
    try {
      if (navigator?.clipboard?.writeText) {
        await navigator.clipboard.writeText(text);
        showToast(label, 'ok');
        return true;
      }
    } catch { /* fallback below */ }
    let ta = null;
    try {
      ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.className = 'sr-only';
      document.body.append(ta);
      ta.select();
      const ok = typeof document.execCommand === 'function' && document.execCommand('copy') === true;
      if (!ok) {
        showToast('无法写入剪贴板，请手动复制。', 'error');
        return false;
      }
      showToast(label, 'ok');
      return true;
    } catch {
      showToast('无法写入剪贴板，请手动复制。', 'error');
      return false;
    } finally {
      ta?.remove?.();
    }
  }

  /* 网关 Key 不落前端缓存：显示或复制时即时向后端索取，用完立即清 DOM。
     ticket 用于让窗口隐藏/切页/子标签切换之后才返回的响应作废。 */
  function clearGatewayKeyDom() {
    gatewayKeyDom = '';
    gatewayCredTicket += 1;
    renderGatewayCopyRow(state.data);
  }

  function resetGatewayCreds() {
    clearGatewayKeyDom();
  }

  async function ensureGatewayCreds() {
    const ticket = ++gatewayCredTicket;
    const res = await request(API.gatewayCredentials, { method: 'POST', body: {} });
    const apiKey = String(res?.apiKey || '');
    if (!apiKey || ticket !== gatewayCredTicket || document.hidden) return { baseUrl: '', apiKey: '', stale: true };
    return { baseUrl: String(res?.baseUrl || state.data?.gateway?.url || ''), apiKey };
  }

  function renderGatewayCopyRow(data) {
    const urlNode = $('settings-gw-url');
    const keyNode = $('settings-gw-key');
    const toggleBtn = $('settings-gw-key-toggle');
    const gwUrl = data?.gateway?.url || '尚未就绪';
    setText(urlNode, gwUrl);
    /* Key 明文只在这一行短暂存在：显示期间由持有者写入，任何重渲染/清理
       都不重新放回明文。gatewayKeyDom 为空即表示当前不可见。 */
    if (keyNode) setText(keyNode, gatewayKeyDom);
    if (toggleBtn) {
      setText(toggleBtn, gatewayKeyDom ? '隐藏 Key' : '显示 Key');
    }
  }

  function render(data) {
    const predictionEnabled = renderPromptPrediction(data);
    if (!data) return;

    const kimiStopped = data?.kimiProcess?.running === false || data?.kimi?.running === false;

    // 1. Thinking translation row summary
    const trEnabled = data?.translation?.configured?.enabled === true;
    const trToggle = $('enh-tr-toggle');
    if (trToggle) trToggle.checked = trEnabled;
    const trRuntime = data?.translation?.runtime || {};
    const trState = trRuntime.state || (trEnabled ? 'inactive' : 'disabled');
    const trNeedsRestart = trEnabled && !kimiStopped && trRuntime.reason === 'no_managed_child';
    const trBadge = $('enh-tr-badge');
    if (trBadge) {
      setText(trBadge, !trEnabled ? '已关闭'
        : trState === 'active' ? '运行中'
          : trState === 'failed' ? '待检查'
            : trNeedsRestart ? '需重启 Kimi 生效'
              : '打开 Kimi 后生效');
      trBadge.dataset.tone = !trEnabled ? 'neutral'
        : trState === 'active' ? 'ok'
          : trState === 'failed' ? 'bad'
            : trNeedsRestart ? 'warn'
              : 'neutral';
    }
    const trRestartBtn = $('enh-tr-restart');
    if (trRestartBtn) {
      setHidden(trRestartBtn, !trNeedsRestart);
      trRestartBtn.disabled = busyRestart;
      setText(trRestartBtn, busyRestart ? '正在重启…' : '重启 Kimi 生效');
    }

    // 2. Sidebar menu row summary
    const sbEnabled = data?.sidebarMenu?.enabled === true;
    const sbToggle = $('enh-sidebar-toggle');
    if (sbToggle) sbToggle.checked = sbEnabled;
    const sbRuntime = data?.sidebarMenu?.runtime || {};
    const sbState = sbRuntime.state || (sbEnabled ? 'inactive' : 'disabled');
    const sbNeedsRestart = sbEnabled && !kimiStopped && sbRuntime.reason === 'no_managed_child';
    const sbBadge = $('enh-sidebar-badge');
    if (sbBadge) {
      setText(sbBadge, !sbEnabled ? '已关闭'
        : sbState === 'active' ? '已生效'
          : sbState === 'failed' ? '待检查'
            : sbNeedsRestart ? '需重启 Kimi 生效'
              : '打开 Kimi 后生效');
      sbBadge.dataset.tone = !sbEnabled ? 'neutral'
        : sbState === 'active' ? 'ok'
          : sbState === 'failed' ? 'bad'
            : sbNeedsRestart ? 'warn'
              : 'neutral';
    }
    const sbRestartBtn = $('enh-sidebar-restart');
    if (sbRestartBtn) {
      setHidden(sbRestartBtn, !sbNeedsRestart);
      sbRestartBtn.disabled = busyRestart;
      setText(sbRestartBtn, busyRestart ? '正在重启…' : '重启 Kimi 生效');
    }

    // 3. Resilience row summary
    const resCfg = data?.resilience || {};
    const resEnabled = resCfg.enabled === true;
    const resToggle = $('enh-resilience-toggle');
    if (resToggle) resToggle.checked = resEnabled;
    const resBadge = $('enh-resilience-badge');
    if (resBadge) {
      const parts = [];
      if (resCfg.retryTransient) parts.push('自动救回');
      if (resCfg.notifyErrors) parts.push('报错提醒');
      setText(resBadge, !resEnabled ? '已关闭' : (parts.join(' + ') || '已开启'));
      resBadge.dataset.tone = resEnabled ? 'ok' : 'neutral';
    }

    // 4. Proxy row summary
    const proxy = data?.proxy || {};
    const proxyEnabled = proxy.enabled === true;
    const proxyToggle = $('enh-proxy-toggle');
    if (proxyToggle) proxyToggle.checked = proxyEnabled;
    const proxyBadge = $('enh-proxy-badge');
    if (proxyBadge) {
      setText(proxyBadge, proxyEnabled ? (proxy.url || '已开启') : '未开启');
      proxyBadge.dataset.tone = proxyEnabled ? 'ok' : 'neutral';
    }

    // 4b. Browser extension bridge row summary
    const eb = data?.extBridge || {};
    const ebEnabled = eb.enabled === true;
    const ebRt = eb.runtime || {};
    const ebCert = ebRt.cert || {};
    const ebSp = ebRt.systemProxy || {};
    const ebSib = ebSp.siblingOwner || null;
    const ebSibName = ebSib ? String(ebSib.appName || ebSib.appId || '其他 Kimi 增强软件') : '';
    const ebPort = Number(ebRt.port || eb.port || 28766);
    const ebTarget = resolveExtBridgeTarget(eb);
    const ebToggle = $('enh-extbridge-toggle');
    if (ebToggle) ebToggle.checked = ebEnabled;
    const ebBadge = $('enh-extbridge-badge');
    if (ebBadge) {
      if (ebSib) {
        setText(ebBadge, `当前由 ${ebSibName} 代理`);
        ebBadge.dataset.tone = 'warn';
      } else if (!ebEnabled) {
        setText(ebBadge, '未开启');
        ebBadge.dataset.tone = 'neutral';
      } else if (ebRt.running && ebCert.trusted && ebSp.active) {
        setText(ebBadge, '已一键接入');
        ebBadge.dataset.tone = 'ok';
      } else if (ebRt.running && ebCert.trusted) {
        setText(ebBadge, eb.autoSystemProxy !== false ? '待恢复分流' : `运行中 · :${ebPort}`);
        ebBadge.dataset.tone = eb.autoSystemProxy !== false ? 'warn' : 'ok';
      } else if (ebRt.running) {
        setText(ebBadge, '待安装证书');
        ebBadge.dataset.tone = 'warn';
      } else {
        setText(ebBadge, '端口待检查');
        ebBadge.dataset.tone = 'bad';
      }
    }
    const ebModelTag = $('enh-extbridge-model-tag');
    const ebOverrideQuick = eb.overrideQuickActions === true;
    const ebHideOfficial = eb.hideOfficialModels === true;
    const ebInjectedCount = resolveExtBridgeInjectedCount(eb);
    const ebDefaultModel = resolveExtBridgeDefaultModel(eb);
    if (ebModelTag) {
      if (ebSib) {
        ebModelTag.title = '';
        setHidden(ebModelTag, true);
      } else if (ebEnabled && ebOverrideQuick && ebTarget) {
        setText(ebModelTag, ebTarget.available ? `划词模型：${ebTarget.displayName}` : `划词模型已停用：${ebTarget.displayName}`);
        ebModelTag.title = ebTarget.label || ebTarget.id;
        setHidden(ebModelTag, false);
      } else if (ebEnabled && ebHideOfficial && ebInjectedCount > 0) {
        const defPart = ebDefaultModel && ebDefaultModel.available && ebDefaultModel.inScope ? ` · 默认 ${ebDefaultModel.displayName}` : '';
        setText(ebModelTag, `仅本机 ${ebInjectedCount} 个模型${defPart}`);
        ebModelTag.title = '';
        setHidden(ebModelTag, false);
      } else if (ebEnabled && ebDefaultModel && ebDefaultModel.available && ebDefaultModel.inScope) {
        setText(ebModelTag, `已注入 ${ebInjectedCount} 个模型 · 默认 ${ebDefaultModel.displayName}`);
        ebModelTag.title = ebDefaultModel.label || ebDefaultModel.id;
        setHidden(ebModelTag, false);
      } else if (ebEnabled) {
        setText(ebModelTag, `已注入 ${ebInjectedCount} 个模型 · 官方直通`);
        ebModelTag.title = '';
        setHidden(ebModelTag, false);
      } else {
        ebModelTag.title = '';
        setHidden(ebModelTag, true);
      }
    }
    const ebDesc = $('enh-extbridge-desc');
    if (ebDesc) {
      const countNote = Number(ebRt.interceptedRequests || 0) > 0 ? `（已转发 ${Number(ebRt.interceptedRequests)} 次）` : '';
      const defNote = ebDefaultModel && ebDefaultModel.available && ebDefaultModel.inScope ? `，默认模型为「${ebDefaultModel.displayName}」` : '';
      if (ebSib) {
        setText(ebDesc, `当前浏览器扩展分流正由 ${ebSibName} 负责，两款软件互不冲突；点「配置」可随时切回 KimiWork +。`);
      } else if (ebEnabled && ebOverrideQuick && ebTarget && ebTarget.available) {
        setText(ebDesc, `已接入浏览器扩展：${ebHideOfficial && ebInjectedCount > 0 ? `仅显示 ${ebInjectedCount} 个本机模型` : `已加入 ${ebInjectedCount} 个本机模型（官方在前、本机在后）`}${defNote}，网页划词翻译/解释由「${ebTarget.label}」服务${countNote}。`);
      } else if (ebEnabled) {
        setText(ebDesc, `已接入浏览器扩展：${ebHideOfficial && ebInjectedCount > 0 ? `已隐藏官方，仅显示 ${ebInjectedCount} 个本机模型` : `已加入 ${ebInjectedCount} 个本机模型（官方在前、本机在后）`}${defNote}；划词为官方默认（官方 K2.8）${countNote}。`);
      } else {
        setText(ebDesc, '一键接入并代理 Chrome / Edge 中的 Kimi 浏览器扩展：按需导入全部或指定本机模型、隐藏官方模型、固定默认模型与划词模型。');
      }
    }

    // 5. Kernel tuning row summary
    const ktBadge = $('enh-kernel-badge');
    if (ktBadge) {
      const label = kernelTuningStatusLabel(data);
      setText(ktBadge, label);
      ktBadge.dataset.tone = label === '跟随官方默认' ? 'neutral' : 'ok';
    }
    setText($('enh-kernel-defaults'), formatOfficialKernelSummary(data?.kernelTuning));

    // 6. Tavily row summary
    const webProv = data?.webTools?.provider || 'official';
    const webBadge = $('enh-web-badge');
    if (webBadge) {
      setText(webBadge, webProv === 'tavily' ? '已启用 Tavily' : '沿用官方搜索');
      webBadge.dataset.tone = webProv === 'tavily' ? 'ok' : 'neutral';
    }

    // Active enhancement count pill in sidebar nav
    const activeCount = [
      trEnabled,
      predictionEnabled,
      sbEnabled,
      resEnabled,
      proxyEnabled,
      ebEnabled,
      kernelTuningStatusLabel(data) !== '跟随官方默认',
      webProv === 'tavily',
    ].filter(Boolean).length;
    const navCount = $('nav-enhancements-count');
    if (navCount) {
      setText(navCount, activeCount > 0 ? String(activeCount) : '');
      setHidden(navCount, activeCount === 0);
    }

    if (modals.proxy && !modals.proxy.hidden) renderProxyModal(data);
    if (modals.extbridge && !modals.extbridge.hidden) renderExtBridgeModal(data);
    if (modals.extbridgeSetup && !modals.extbridgeSetup.hidden) renderExtBridgeSetupModal(data);
    if (modals.resilience && !modals.resilience.hidden) renderResilienceModal(data);
    if (modals.kernel && !modals.kernel.hidden) renderKernelModal(data);
    renderGatewayCopyRow(data);
  }

  function bindEvents() {
    // Modal openers & closers
    document.querySelectorAll('[data-open-enh-modal]').forEach((btn) => {
      btn.addEventListener('click', () => openModal(btn.dataset.openEnhModal));
    });
    document.querySelectorAll('[data-close-enh-modal]').forEach((btn) => {
      btn.addEventListener('click', () => closeModal(btn.dataset.closeEnhModal));
    });
    for (const [name, node] of Object.entries(modals)) {
      node?.addEventListener('click', (event) => {
        if (event.target === node) closeModal(name);
      });
    }

    async function triggerRestartKimi() {
      if (busyRestart) return;
      busyRestart = true;
      render(state.data);
      try {
        if (typeof onRunAction === 'function') {
          await onRunAction('restart-kimi');
        } else {
          await request('/api/actions', { method: 'POST', body: { action: 'restart-kimi' } });
          if (typeof onRefresh === 'function') await onRefresh({ silent: true, force: true });
        }
      } catch (error) {
        showToast(error?.message || '重启 Kimi 失败，请手动重新打开 Kimi。', 'error');
      } finally {
        busyRestart = false;
        render(state.data);
      }
    }

    $('enh-tr-restart')?.addEventListener('click', () => { void triggerRestartKimi(); });
    $('enh-sidebar-restart')?.addEventListener('click', () => { void triggerRestartKimi(); });

    // Translation instant switch mirrors #tr-enabled in growth.js
    $('enh-tr-toggle')?.addEventListener('change', (event) => {
      const trCheckbox = $('tr-enabled');
      if (!trCheckbox) return;
      trCheckbox.checked = Boolean(event.target.checked);
      trCheckbox.dispatchEvent(new Event('change', { bubbles: true }));
    });

    $('enh-prediction-toggle')?.addEventListener('change', (event) => {
      void savePromptPrediction(Boolean(event.target.checked));
    });

    // Sidebar menu instant switch
    $('enh-sidebar-toggle')?.addEventListener('change', (event) => {
      void saveSidebarMenu(Boolean(event.target.checked));
    });

    // Resilience instant switch + modal sub-switches
    $('enh-resilience-toggle')?.addEventListener('change', (event) => {
      void saveResilience({ enabled: Boolean(event.target.checked) });
    });
    $('resilience-retry-toggle')?.addEventListener('change', (event) => {
      const retry = Boolean(event.target.checked);
      const notify = Boolean($('resilience-notify-toggle')?.checked);
      void saveResilience({ enabled: retry || notify, retryTransient: retry, notifyErrors: notify });
    });
    $('resilience-notify-toggle')?.addEventListener('change', (event) => {
      const notify = Boolean(event.target.checked);
      const retry = Boolean($('resilience-retry-toggle')?.checked);
      void saveResilience({ enabled: retry || notify, retryTransient: retry, notifyErrors: notify });
    });

    // Proxy instant switch & modal actions
    $('enh-proxy-toggle')?.addEventListener('change', (event) => {
      void saveProxySettings({ enabled: Boolean(event.target.checked) });
    });
    $('proxy-modal-enabled')?.addEventListener('change', (event) => {
      void saveProxySettings({ enabled: Boolean(event.target.checked) });
    });
    $('proxy-detect-btn')?.addEventListener('click', async () => {
      const btn = $('proxy-detect-btn');
      if (btn) btn.disabled = true;
      try {
        const info = await request(API.proxySystem);
        if (info?.available && info?.url) {
          const input = $('proxy-url-input');
          if (input) input.value = info.url;
          showToast(`已探测到系统代理：${info.url}`, 'ok');
        } else {
          showToast('未检测到已启用的系统代理，请手动输入地址。', 'warn');
        }
      } catch (error) {
        showToast(error?.message || '探测系统代理失败。', 'error');
      } finally {
        if (btn) btn.disabled = false;
      }
    });
    $('proxy-save-btn')?.addEventListener('click', async () => {
      const url = $('proxy-url-input')?.value || '';
      /* 尊重总开关当前状态：用户明确关闭时不因填了地址而重新打开。 */
      const toggle = $('proxy-modal-enabled');
      const enabled = toggle ? Boolean(toggle.checked) : Boolean(url.trim());
      const ok = await saveProxySettings({ enabled, url });
      if (ok) closeModal('proxy');
    });
    $('proxy-clear-btn')?.addEventListener('click', async () => {
      const ok = await saveProxySettings({ enabled: false, clearUrl: true });
      if (ok && $('proxy-url-input')) $('proxy-url-input').value = '';
    });

    // Browser extension bridge controls
    $('enh-extbridge-toggle')?.addEventListener('change', (event) => {
      const wantEnable = Boolean(event.target.checked);
      const currentlyEnabled = state.data?.extBridge?.enabled === true;
      if (wantEnable && !currentlyEnabled && modals.extbridgeSetup) {
        event.target.checked = false;
        openModal('extbridgeSetup');
        return;
      }
      void runExtBridgeTakeover(wantEnable);
    });
    $('extbridge-modal-enabled')?.addEventListener('change', (event) => {
      void runExtBridgeTakeover(Boolean(event.target.checked));
    });
    $('extbridge-open-models-tab')?.addEventListener('click', () => {
      setSubtab('extbridge', 'models', { persist: false });
    });
    $('extbridge-takeover-btn')?.addEventListener('click', () => {
      const eb = state.data?.extBridge || {};
      const rt = eb.runtime || {};
      const cert = rt.cert || {};
      const sp = rt.systemProxy || {};
      const enabled = eb.enabled === true;
      const autoSys = eb.autoSystemProxy !== false;
      const needsEnableOrFinish = Boolean(sp.siblingOwner) || !enabled || !cert.trusted || (autoSys && !sp.active && !sp.conflictPac);
      void runExtBridgeTakeover(needsEnableOrFinish, sp.siblingOwner ? { autoSystemProxy: true, allowHandover: true } : {});
    });
    $('extbridge-sync-all')?.addEventListener('change', (event) => {
      if (!event.target.checked) return;
      void saveExtBridge({ modelSyncMode: 'all' });
    });
    $('extbridge-sync-selected')?.addEventListener('change', (event) => {
      if (!event.target.checked) return;
      const eb = state.data?.extBridge || {};
      const models = Array.isArray(eb.models) ? eb.models : [];
      const curSelected = Array.isArray(eb.selectedModelIds) ? eb.selectedModelIds.filter((id) => models.some((m) => m.id === id)) : [];
      const nextSelected = curSelected.length > 0 ? curSelected : models.map((m) => m.id);
      void saveExtBridge({ modelSyncMode: 'selected', selectedModelIds: nextSelected });
    });
    $('extbridge-select-all-btn')?.addEventListener('click', () => {
      const models = Array.isArray(state.data?.extBridge?.models) ? state.data.extBridge.models : [];
      void saveExtBridge({ modelSyncMode: 'selected', selectedModelIds: models.map((m) => m.id) });
    });
    $('extbridge-select-none-btn')?.addEventListener('click', () => {
      const patch = { modelSyncMode: 'selected', selectedModelIds: [] };
      if (state.data?.extBridge?.defaultModelId) patch.defaultModelId = '';
      void saveExtBridge(patch);
    });
    $('extbridge-hide-official-toggle')?.addEventListener('change', (event) => {
      void saveExtBridge({ hideOfficialModels: Boolean(event.target.checked) });
    });
    $('extbridge-default-model-select')?.addEventListener('change', (event) => {
      void saveExtBridge({ defaultModelId: String(event.target.value || '').trim() });
    });
    $('extbridge-setup-mode-all')?.addEventListener('change', (event) => {
      if (!event.target.checked || !extBridgeSetupDraft) return;
      extBridgeSetupDraft.modelSyncMode = 'all';
      renderExtBridgeSetupModal(state.data);
    });
    $('extbridge-setup-mode-selected')?.addEventListener('change', (event) => {
      if (!event.target.checked || !extBridgeSetupDraft) return;
      extBridgeSetupDraft.modelSyncMode = 'selected';
      const models = Array.isArray(state.data?.extBridge?.models) ? state.data.extBridge.models : [];
      if (extBridgeSetupDraft.selectedModelIds.size === 0 && models.length > 0) {
        for (const m of models) extBridgeSetupDraft.selectedModelIds.add(m.id);
      }
      renderExtBridgeSetupModal(state.data);
    });
    $('extbridge-setup-select-all')?.addEventListener('click', () => {
      if (!extBridgeSetupDraft) return;
      const models = Array.isArray(state.data?.extBridge?.models) ? state.data.extBridge.models : [];
      extBridgeSetupDraft.selectedModelIds = new Set(models.map((m) => m.id));
      renderExtBridgeSetupModal(state.data);
    });
    $('extbridge-setup-select-none')?.addEventListener('click', () => {
      if (!extBridgeSetupDraft) return;
      extBridgeSetupDraft.selectedModelIds = new Set();
      extBridgeSetupDraft.defaultModelId = '';
      renderExtBridgeSetupModal(state.data);
    });
    $('extbridge-setup-hide-official')?.addEventListener('change', (event) => {
      if (!extBridgeSetupDraft) return;
      extBridgeSetupDraft.hideOfficialModels = Boolean(event.target.checked);
      renderExtBridgeSetupModal(state.data);
    });
    $('extbridge-setup-default-model')?.addEventListener('change', (event) => {
      if (!extBridgeSetupDraft) return;
      extBridgeSetupDraft.defaultModelId = String(event.target.value || '').trim();
    });
    $('extbridge-setup-quick-model')?.addEventListener('change', (event) => {
      if (!extBridgeSetupDraft) return;
      extBridgeSetupDraft.targetModelId = String(event.target.value || '').trim();
    });
    $('extbridge-setup-confirm')?.addEventListener('click', async () => {
      if (!extBridgeSetupDraft || busyExtBridge) return;
      const models = Array.isArray(state.data?.extBridge?.models) ? state.data.extBridge.models : [];
      const selectedList = models.filter((m) => extBridgeSetupDraft.selectedModelIds.has(m.id)).map((m) => m.id);
      const quickId = String(extBridgeSetupDraft.targetModelId || '').trim();
      const extraPatch = {
        modelSyncMode: extBridgeSetupDraft.modelSyncMode === 'selected' ? 'selected' : 'all',
        selectedModelIds: extBridgeSetupDraft.modelSyncMode === 'selected' ? selectedList : [],
        hideOfficialModels: Boolean(extBridgeSetupDraft.hideOfficialModels),
        defaultModelId: String(extBridgeSetupDraft.defaultModelId || '').trim(),
        targetModelId: quickId,
        overrideQuickActions: Boolean(quickId),
        overrideOfficial: false,
        injectModels: true,
        ...(extBridgeSetupDraft.allowHandover ? { autoSystemProxy: true, allowHandover: true } : {}),
      };
      const ok = await runExtBridgeTakeover(true, extraPatch);
      if (ok && modals.extbridgeSetup && !modals.extbridgeSetup.hidden) {
        closeModal('extbridgeSetup');
      }
    });
    $('extbridge-sysproxy-apply-btn')?.addEventListener('click', () => { void runExtBridgeSysProxy(true); });
    $('extbridge-sysproxy-restore-btn')?.addEventListener('click', () => { void runExtBridgeSysProxy(false); });
    $('extbridge-model-select')?.addEventListener('change', (event) => {
      const val = String(event.target.value || '').trim();
      void saveExtBridge({
        targetModelId: val,
        overrideQuickActions: Boolean(val),
        overrideOfficial: false,
        injectModels: true,
      });
    });
    $('extbridge-autosysproxy-toggle')?.addEventListener('change', (event) => {
      const autoSys = Boolean(event.target.checked);
      const enabled = state.data?.extBridge?.enabled === true;
      if (enabled) {
        void runExtBridgeTakeover(true, { autoSystemProxy: autoSys });
      } else {
        void saveExtBridge({ autoSystemProxy: autoSys });
      }
    });
    $('extbridge-save-port-btn')?.addEventListener('click', () => {
      const raw = Number($('extbridge-port-input')?.value || 0);
      if (!Number.isInteger(raw) || raw < 1024 || raw > 65535) {
        showToast('请输入 1024 到 65535 之间的有效端口。', 'error');
        return;
      }
      void saveExtBridge({ port: raw });
    });
    $('extbridge-cert-install')?.addEventListener('click', () => { void runExtBridgeCert(true); });
    $('extbridge-cert-uninstall')?.addEventListener('click', () => { void runExtBridgeCert(false); });
    $('extbridge-test-btn')?.addEventListener('click', () => { void runExtBridgeTest(); });
    $('extbridge-copy-clash')?.addEventListener('click', () => {
      const port = Number(state.data?.extBridge?.runtime?.port || state.data?.extBridge?.port || 28766);
      void copyText(extBridgeClashRule(port), '已复制 Clash / Mihomo 精确分流规则');
    });
    $('extbridge-copy-omega')?.addEventListener('click', () => {
      const port = Number(state.data?.extBridge?.runtime?.port || state.data?.extBridge?.port || 28766);
      void copyText(`127.0.0.1:${port}`, '已复制 ZeroOmega / SwitchyOmega 本机代理地址');
    });
    $('extbridge-copy-pac')?.addEventListener('click', () => {
      const port = Number(state.data?.extBridge?.runtime?.port || state.data?.extBridge?.port || 28766);
      void copyText(`http://127.0.0.1:${port}/kwp-extbridge.pac`, '已复制系统自动代理 PAC 地址');
    });

    // Kernel reset all
    $('kernel-reset-all')?.addEventListener('click', () => {
      void saveKernelTuning({}, { resetAll: true });
    });

    // Encrypted .kwp backup modals
    $('backup-open-export')?.addEventListener('click', () => openModal('backupExport'));
    $('backup-open-import')?.addEventListener('click', () => openModal('backupImport'));
    $('backup-export-submit')?.addEventListener('click', () => { void doBackupExport(); });
    $('backup-import-file')?.addEventListener('change', (event) => {
      const file = event.target?.files?.[0];
      importFileSeq += 1;
      importBase64 = '';
      importFilename = '';
      importPreviewSummary = null;
      importPreviewPass = '';
      importPreviewSeq = 0;
      setHidden($('backup-import-preview-box'), true);
      setHidden($('backup-import-error'), true);
      if ($('backup-import-apply')) $('backup-import-apply').disabled = true;
      if (!file) {
        setText($('backup-import-file-label'), '尚未选择 .kwp 加密配置包');
        return;
      }
      /* 4MiB 读取前拦截：不把超大文件整包读进内存再拒绝。 */
      if (Number.isFinite(file.size) && file.size > IMPORT_MAX_BYTES) {
        setText($('backup-import-file-label'), '尚未选择 .kwp 加密配置包');
        const errNode = $('backup-import-error');
        setText(errNode, `配置包超出 4MiB 上限（当前 ${(file.size / (1024 * 1024)).toFixed(1)}MiB），请缩小导出范围后重试。`);
        setHidden(errNode, false);
        return;
      }
      const seq = importFileSeq;
      importFilename = file.name || 'backup.kwp';
      setText($('backup-import-file-label'), `已选择：${importFilename}`);
      const reader = new FileReader();
      reader.onload = () => {
        if (seq !== importFileSeq) return;
        const bytes = new Uint8Array(reader.result);
        let bin = '';
        for (let i = 0; i < bytes.length; i += 8192) bin += String.fromCharCode(...bytes.subarray(i, i + 8192));
        if (seq !== importFileSeq) return;
        importBase64 = btoa(bin);
      };
      reader.onerror = () => {
        if (seq !== importFileSeq) return;
        showToast('读取所选文件失败。', 'error');
        setText($('backup-import-file-label'), '尚未选择 .kwp 加密配置包');
        importFilename = '';
      };
      reader.readAsArrayBuffer(file);
    });
    $('backup-import-pass')?.addEventListener('input', () => {
      /* 口令一旦改动，旧预览立即失效，防止把旧文件+新口令的组合错误确认。 */
      if (importPreviewSummary && ($('backup-import-pass')?.value || '') !== importPreviewPass) {
        importPreviewSummary = null;
        importPreviewPass = '';
        setHidden($('backup-import-preview-box'), true);
        setText($('backup-import-summary'), '');
        if ($('backup-import-apply')) $('backup-import-apply').disabled = true;
      }
    });
    $('backup-import-verify')?.addEventListener('click', () => { void doBackupPreview(); });
    $('backup-import-apply')?.addEventListener('click', () => { void doBackupImport(); });

    // Local gateway read-only credentials row in Settings
    $('settings-gw-url-copy')?.addEventListener('click', () => {
      const url = state.data?.gateway?.url;
      if (!url) { showToast('本机网关地址尚未就绪。', 'warn'); return; }
      void copyText(url, '已复制本机网关地址');
    });
    $('settings-gw-key-toggle')?.addEventListener('click', async () => {
      if (gatewayKeyDom) {
        clearGatewayKeyDom();
        return;
      }
      try {
        const creds = await ensureGatewayCreds();
        if (creds.stale || !creds.apiKey) return;
        gatewayKeyDom = creds.apiKey;
        renderGatewayCopyRow(state.data);
      } catch (error) {
        showToast(error?.message || '无法读取本机网关 Key。', 'error');
      }
    });
    $('settings-gw-key-copy')?.addEventListener('click', async () => {
      try {
        const creds = await ensureGatewayCreds();
        if (creds.stale) return;
        if (!creds.apiKey) { showToast('本机网关 Key 尚未就绪。', 'warn'); return; }
        clearGatewayKeyDom();
        await copyText(creds.apiKey, '已复制本机网关 Key（仅本机有效）');
      } catch (error) {
        showToast(error?.message || '无法读取本机网关 Key。', 'error');
      }
    });
  }

  /* 切页、切子标签、窗口隐藏都要立即清掉网关 Key 明文与导入弹窗现场。 */
  function bindCleanupGuards() {
    if (typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
    document.addEventListener('visibilitychange', () => {
      if (typeof document !== 'undefined' && document.hidden === true) {
        resetGatewayCreds();
        resetBackupExportModal();
        resetBackupImportModal();
      }
    });
    document.addEventListener('click', (event) => {
      const target = event.target;
      if (!target || typeof target.closest !== 'function') return;
      const tab = target.closest('[data-subtab-group="maintenance"][data-subtab]');
      if (tab && tab.dataset?.subtab && tab.dataset.subtab !== 'connection') {
        resetGatewayCreds();
        return;
      }
      const viewBtn = target.closest('[data-view]');
      const view = viewBtn?.dataset?.view;
      if (view && view !== 'maintenance' && typeof state !== 'undefined' && state.view === 'maintenance') {
        resetGatewayCreds();
      }
    }, true);
  }

  bindEvents();
  bindCleanupGuards();

  return {
    render,
    openModal,
    closeModal,
    anyModalOpen,
    isExtBridgeBusy: () => busyExtBridge,
    resetGatewayCreds,
    reset() {
      renderPromptPrediction(null);
      resetGatewayCreds();
      closeModal(undefined, { force: true });
    },
  };
}

export { mountEnhancements };
