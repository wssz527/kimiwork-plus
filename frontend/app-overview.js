import { applyState, configInfo, configReady, credentialAuthPending, onboardBusy, renderOnboard } from './app-connections.js';
import {
  $,
  ACTION_LABEL,
  ACTION_STAGE_LABEL,
  ACTION_STATE,
  API,
  DIRECT_BYPASS_WORD,
  DIRECT_SKIP_REASON,
  GUIDE_DISMISSED_STORE,
  INTEGRATION_MODES,
  POLICY_MODE_WORD,
  catalogModelLabel,
  displayModelId,
  dom,
  fmtCount,
  fmtDuration,
  fmtK,
  fmtMs,
  fmtTime,
  fmtTokens,
  reasonText,
  request,
  revealWorkspaceSection,
  setDot,
  setHidden,
  setText,
  showToast,
  state,
} from './app-core.js';
import { connectionRowsOf } from './app-models.js';
import { clearDisconnectConfirm, handleSaveFailure, loadProviders, loadState, runAction, setView } from './app.js';
import {
  autoSyncOf,
  computeOverviewIssue as computeIssueVM,
  directHasNoEligibleModels,
  directImportComplete,
  directModeOf,
  directModeState,
  directRestartRequired,
  directRouteCleanupPending,
  directStaticHostsReady,
  effectiveIntegrationMode,
  integrationModeLabel,
  integrationModeSyncText,
  integrationModeTransition,
  isInFlight,
  modelTakeoverRemoved,
  nativeAccountSyncPending,
  nativeConnectionText,
  nativeImportFeatureDisabled,
  nativeRestartReceipt,
  overviewState,
  resolveIntegrationViewModel,
  restartBannerState as vmRestartBannerState,
  savedIntegrationMode,
  syncNeedsImport,
  syncState,
} from './integration-vm.js';
import {
  closeConfirm,
  fmtBytes,
  openConfirm,
  safeHttpUrl,
  sectionChanged,
} from './ui-primitives.js';

/* ---------- 全局横幅单一优先级仲裁（彻底消除多层横幅叠罗汉） ---------- */

const BANNER_PRIORITY_IDS = [
  'restart-banner',
  'migration-top-banner',
  'budget-banner',
  'update-banner',
  'update-top-banner',
  'hotpatch-banner',
];

function markBannerWanted(node, wanted) {
  if (!node) return;
  if (node.dataset) node.dataset.wanted = wanted ? 'true' : 'false';
  setHidden(node, !wanted);
}

function isBannerDismissed(kind, version) {
  if (!kind || !state.dismissedBanners) return false;
  const saved = state.dismissedBanners[kind];
  if (!saved) return false;
  return !version || saved === version || saved === '*';
}

function dismissBanner(kind, version = '*') {
  if (!kind) return;
  state.dismissedBanners = { ...(state.dismissedBanners || {}), [kind]: version || '*' };
  if (kind === 'update') {
    markBannerWanted($('update-banner'), false);
    markBannerWanted($('update-top-banner'), false);
  } else if (kind === 'hotpatch') {
    markBannerWanted($('hotpatch-banner'), false);
  }
  reconcileGlobalBanners();
}

function isFormEditingActive() {
  return Boolean(
    state.editor
    || state.conns?.editing
    || state.connPicker?.connectionId
    || state.onboard?.busy
    || state.onboard?.saving
    || state.modelsSaving
    || state.connsSaving,
  );
}

/* 顶部同一时刻最多保留 1 条最高优先级的全局提醒横幅（外加进行中时的 #opbar）：
   P0 断连 (#conn) 独享；否则在重启/迁移/费用上限/更新/补丁中仅展示最高优 1 条，
   其余低优提醒由顶栏红点与总览状态卡承接，绝不压屏。 */
function reconcileGlobalBanners() {
  const connNode = dom.conn || $('conn');
  const connVisible = Boolean(connNode && connNode.hidden === false);
  const editing = isFormEditingActive();
  let chosen = false;

  for (const id of BANNER_PRIORITY_IDS) {
    const node = $(id);
    if (!node) continue;
    const isOptionalP2 = id === 'update-banner' || id === 'update-top-banner' || id === 'hotpatch-banner';
    const wanted = node.dataset
      ? node.dataset.wanted === 'true'
      : node.hidden === false;
    const allowed = !connVisible && wanted && !chosen && !(isOptionalP2 && editing);
    setHidden(node, !allowed);
    if (allowed) chosen = true;
  }
}

/* ---------- 壳层与预算提醒 ---------- */

function restartBannerState(data) {
  return vmRestartBannerState(data, { credentialPending: credentialAuthPending(data) });
}

function budgetNotice(budget) {
  if (budget?.enabled !== true) return '';
  const notices = [];
  for (const [period, label] of [['daily', '今日'], ['monthly', '本月']]) {
    const win = budget.spend?.[period];
    if (win?.reached !== true) continue;
    notices.push(label + '已达到费用上限' + (win.action === 'block' ? '，新对话请求已暂停' : '，当前为仅提醒模式'));
  }
  if (notices.length && budget.warning === 'unpriced_models_not_limited') {
    notices.push('未设置单价的模型不计入费用上限');
  }
  return notices.length ? notices.join('。') + '。' : '';
}

function desktopScopeInfo(data) {
  const info = (data && data.integration) || {};
  if (!info.desktop && info.imported !== true) return null;
  return { tone: 'neutral', word: '仅限本机桌面版', note: '仅连接本机官方 Kimi 桌面版，不会把第三方模型同步到手机端。' };
}

function renderShell(data) {
  const gw = (data && data.gateway) || {};
  const running = gw.state === 'running';
  setDot(dom.railGatewayDot, running ? 'ok' : 'bad');
  setText(dom.railGatewayText, running ? '网关运行中' : '网关已停止');
  setText(dom.railGatewayUrl, typeof gw.url === 'string' && gw.url ? gw.url : '—');
  setText(dom.sync, state.lastSync ? '已同步 ' + fmtTime(state.lastSync) : '尚未同步');

  const banner = restartBannerState(data);
  markBannerWanted(dom.restartBanner, Boolean(banner));
  if (banner) {
    setText(dom.restartBannerText, banner.text);
    setText(dom.restartBannerLink, banner.label);
    if (dom.restartBannerLink) {
      dom.restartBannerLink.dataset.bannerAction = banner.action;
      dom.restartBannerLink.disabled = Boolean(state.pendingAction) || isInFlight(data && data.operation);
    }
  }
  setText(dom.navModelCount, fmtCount((data.models || []).length));

  const budgetMessage = savedIntegrationMode(data) === 'direct' ? '' : budgetNotice(data.budget);
  markBannerWanted(dom.budgetBanner, Boolean(budgetMessage));
  setText(dom.budgetBannerText, budgetMessage);
  reconcileGlobalBanners();
}

/* ---------- 总览主状态与快捷引导 ---------- */

const OVERVIEW_NAV_ACTIONS = new Set(['restart-kimi', 'open-models', 'open-connection', 'connect-kimi', 'recover-integration']);
const OVERVIEW_LAUNCH_LABELS = { 'launch-kimi': '启动 Kimi Work', 'open-work': '打开 Kimi Work' };

function overviewLaunchAction(data, info) {
  if (OVERVIEW_NAV_ACTIONS.has(info.launch)) return info.launch;
  return data?.kimiProcess?.running === true ? 'open-work' : 'launch-kimi';
}

function overviewLaunchLabel(action, info) {
  if (info.launchLabel && info.launch === action) return info.launchLabel;
  return OVERVIEW_LAUNCH_LABELS[action] || ACTION_LABEL[action] || '打开 Kimi Work';
}

function renderOverviewStatus(data) {
  const info = overviewState(data);
  setDot(dom.onboardVerdictDot, info.tone);
  setText(dom.onboardVerdictWord, info.word);
  setText(dom.onboardVerdictNote, info.note);

  const busy = isInFlight(data?.operation);
  if (dom.handoff) {
    const operation = data?.operation;
    const activeAction = operation && ['launch-kimi', 'open-work', 'restart-kimi', 'apply-connections', 'connect-kimi', 'prepare-native', 'recover-integration'].includes(operation.action);
    dom.handoff.dataset.state = (activeAction && busy) || ['authorizing', 'busy', 'importing', 'syncing'].includes(info.code)
      ? 'running' : 'idle';
    dom.handoff.dataset.tone = info.tone;
  }

  const hasModels = Array.isArray(data?.models) && data.models.length > 0;
  const blocked = data?.compatibility?.guards?.modelSyncWriteBlocked === true;
  const launchAction = overviewLaunchAction(data, info);
  const recoverable = hasModels && !blocked && launchAction !== 'recover-integration' && (
    ['takeover', 'attention', 'failed', 'feature-disabled', 'prepare', 'repair', 'account-sync', 'restored', 'authorization'].includes(info.code)
    || (info.code === 'pending' && syncNeedsImport(data))
  );
  if (dom.overviewWorkFoot) setHidden(dom.overviewWorkFoot, !recoverable);
  if (dom.overviewRecoverBtn) {
    dom.overviewRecoverBtn.disabled = busy || Boolean(state.pendingAction);
    dom.overviewRecoverBtn.setAttribute('aria-busy', busy && data?.operation?.action === 'recover-integration' ? 'true' : 'false');
  }
  if (dom.onboardRetryApply) {
    setHidden(dom.onboardRetryApply, true);
    dom.onboardRetryApply.disabled = true;
  }
  if (dom.onboardLaunch) {
    const action = overviewLaunchAction(data, info);
    dom.onboardLaunch.dataset.action = action;
    dom.onboardLaunch.dataset.profileMode = '';
    dom.onboardLaunch.hidden = false;
    dom.onboardLaunch.disabled = busy || Boolean(state.pendingAction);
    setText(dom.onboardLaunch, overviewLaunchLabel(action, info));
    dom.onboardLaunch.setAttribute('aria-busy', busy ? 'true' : 'false');
  }
  if (dom.onboardLaunchHint) {
    const hint = info.code === 'restart'
      ? '点击后会安全退出并重新打开 Kimi，原有登录和历史对话都会保留，全程约 2–3 秒。'
      : info.code === 'repair'
        ? '将自动修复模型配置并重新同步，修复后可在原对话内直接切换模型，无需重启本软件。'
        : info.code === 'empty'
          ? '先添加一家服务商并勾选至少一个模型，保存后就会自动同步到 Kimi Work。'
          : '';
    setHidden(dom.onboardLaunchHint, !hint);
    setText(dom.onboardLaunchHint, hint);
  }
}

function renderGatewayModeFact(data) {
  const el = dom.factGatewayMode;
  if (!el) return;
  setHidden(el, false);
  const transition = integrationModeTransition(data);
  if (transition) {
    setText(el, transition + ' · ' + integrationModeSyncText(data));
    return;
  }
  if (savedIntegrationMode(data) === 'gateway') {
    setText(el, '本机网关模式（推荐）');
    return;
  }
  const ready = directImportComplete(data) && directStaticHostsReady(data);
  setText(el, directRestartRequired(data)
    ? '直连模式 · 需重启一次 Kimi 生效'
    : directRouteCleanupPending(data)
      ? '直连模式 · 切换收尾未完成，暂勿退出后台'
      : ready
        ? '直连模式 · 退出本软件后第三方模型仍可用'
        : '已保存为零网关直连模式 · ' + integrationModeSyncText(data));
}

function renderAutoTakeover(data) {
  const checkbox = dom.autoTakeoverEnabled;
  if (checkbox) {
    if (!state.autoTakeoverSaving) checkbox.checked = data?.autoTakeover === true;
    checkbox.disabled = !configReady(data) || state.autoTakeoverSaving === true;
  }
  const note = dom.autoTakeoverState;
  if (!note) return;
  const enabled = data?.autoTakeover === true;
  const info = data?.integration?.autoTakeover || {};
  let text = '';
  if (enabled) {
    if (info.reason === 'healthy_unmanaged') {
      text = '检测到 Kimi 正在独立运行且第三方模型均正常，不会打扰或重启。';
    } else if (info.state === 'waiting_idle') {
      text = `检测到从桌面直接打开的 Kimi，${info.reason ? reasonText(info.reason) : '正在等待当前对话结束'}，空闲后会自动平滑重连。`;
    } else if (info.state === 'taking_over') {
      text = '正在平滑重启并重新连接 Kimi Work…';
    } else if (info.state === 'recovered') {
      const integState = data?.integration?.state || '';
      const unhealthy = integState === 'conflict' || integState === 'failed';
      if (!unhealthy) {
        text = info.lastSuccessAt
          ? '已于 ' + fmtTime(info.lastSuccessAt) + ' 自动恢复与 Kimi Work 的连接。'
          : '已自动恢复与 Kimi Work 的连接。';
      }
    } else if (info.state === 'failed') {
      text = `自动恢复连接未完成（${reasonText(info.reason || 'kimi_start_failed')}），请点击「重启并连接 Kimi」手动重试。`;
    }
  }
  setHidden(note, !text);
  setText(note, text);
  if (note.classList) note.classList.toggle('note--warn', Boolean(text && (info.state === 'failed' || info.state === 'waiting_idle')));
}

function renderDesktopLauncher(data) {
  const row = dom.desktopLauncherRow;
  if (!row) return;
  const info = data?.desktopLauncher;
  if (!info || info.supported !== true) {
    setHidden(row, true);
    return;
  }
  setHidden(row, false);
  const isWin = info.kind === 'windows_shortcut' || info.platform === 'windows';
  const enabled = info.enabled === true;
  const saving = state.desktopLauncherSaving === true;

  if (dom.desktopLauncherTitle) {
    setText(dom.desktopLauncherTitle, isWin ? '桌面 Kimi 图标直连启动' : '生成 Kimi 直连启动图标');
  }
  if (dom.desktopLauncherDesc) {
    let desc = '';
    if (isWin) {
      if (enabled) {
        desc = '已启用：双击桌面 Kimi 图标会直接带连接打开（保持原图标不变，关闭或卸载自动还原）。';
      } else if (info.state === 'available' && info.detail === 'overwritten_by_official') {
        desc = '检测到 Kimi 更新后恢复了原桌面快捷方式，重新打开开关即可恢复直连启动。';
      } else if (info.state === 'available') {
        desc = '将桌面 Kimi 快捷方式改为直连启动，保持原图标不变，关闭或卸载自动还原。';
      } else if (info.state === 'absent') {
        desc = '未在桌面找到 Kimi 快捷方式；如桌面已有该图标，刷新后即可开启。';
      } else if (info.state === 'ambiguous') {
        desc = '桌面存在多个 Kimi 快捷方式，为免误改未自动处理。';
      } else if (info.state === 'conflict') {
        desc = '桌面 Kimi 快捷方式已被手动修改，为保安全已保持原样。';
      } else if (info.state === 'foreign') {
        desc = '桌面 Kimi 快捷方式指向的不是官方 Kimi，已保持原样。';
      } else {
        desc = '当前无法读取桌面目录，请检查系统文件夹权限后重试。';
      }
    } else if (enabled) {
      desc = '已在个人「应用程序」目录生成「Kimi（直连）.app」，可拖入程序坞或用聚焦搜索直接打开（不改官方安装包）。';
    } else if (info.state === 'conflict') {
      desc = '个人「应用程序」目录已有同名应用，为免覆盖已保持原样。';
    } else {
      desc = '在个人「应用程序」目录生成「Kimi（直连）.app」，方便拖入程序坞一键带连接打开，不改官方安装包。';
    }
    setText(dom.desktopLauncherDesc, desc);
  }
  if (dom.desktopLauncherEnabled) {
    if (!saving) dom.desktopLauncherEnabled.checked = enabled;
    const toggleable = enabled ? info.canRestore === true : info.canEnable === true;
    dom.desktopLauncherEnabled.disabled = saving || !toggleable;
  }
  if (dom.desktopLauncherReveal) {
    const showReveal = enabled && Boolean(info.targetPath);
    setHidden(dom.desktopLauncherReveal, !showReveal);
    dom.desktopLauncherReveal.disabled = saving;
    setText(dom.desktopLauncherReveal, isWin ? '定位图标' : '在访达中显示');
  }
}

function renderOverview(data, { view } = {}) {
  const showOverview = !view || view === 'overview';
  const showMaintenance = !view || view === 'maintenance';
  const showEnhancements = !view || view === 'enhancements';
  if (showEnhancements || showMaintenance) {
    renderContextPolicy(data);
  }
  if (showMaintenance) {
    setText($('native-state'), nativeConnectionText(data));
    renderAutoTakeover(data);
    renderDesktopLauncher(data);
    const scope = desktopScopeInfo(data);
    setHidden(dom.nativeRemote, !scope);
    if (scope) {
      setDot(dom.nativeRemoteDot, scope.tone);
      setText(dom.nativeRemoteWord, scope.word);
      setText(dom.nativeRemoteNote, scope.note);
    }
    const info = configInfo(data);
    setDot(dom.factConfigDot, info.tone);
    setText(dom.factConfig, info.word);
    setText(dom.factConfigFile, (data.configuration && data.configuration.file) || '—');

    const metrics = data.metrics || {};
    setText(dom.metricRequests, fmtCount(metrics.requests || 0));
    setText(dom.metricFailures, fmtCount(metrics.failures || 0));
    setText(dom.metricUptime, typeof metrics.startedAt === 'number' ? fmtDuration(Date.now() - metrics.startedAt) : '—');
    renderRecent(Array.isArray(metrics.recent) ? metrics.recent : []);
    renderRoutingFacts(data);
    renderDiagnosticsExport(data);
  }
  if (showOverview || showMaintenance) {
    renderCompatibility(data);
  }
  if (showOverview) {
    const gw = (data && data.gateway) || {};
    const running = gw.state === 'running';
    setDot(dom.factGatewayDot, running ? 'ok' : 'bad');
    setText(dom.factGateway, running ? '运行中' : '已停止');
    setText(dom.factGatewayUrl, gw.url || '—');
    renderGatewayModeFact(data);

    const models = Array.isArray(data.models) ? data.models : [];
    setText(dom.factModels, fmtCount(models.length) + ' 个模型');
    const rows = connectionRowsOf(data);
    setText(dom.factModelsSub, '来自 ' + fmtCount(rows ? rows.filter((row) => !row.legacy).length : 0) + ' 家服务商');

    renderOverviewSubagents(data);
    renderOverviewIssue(data);
    renderOverviewStatus(data);
    renderHotpatch(data);
    renderOverviewToday();
    renderQuickstartGuide(data);
    void refreshOverviewToday();
  }
}

function renderOverviewSubagents(data) {
  const configured = data?.subagents?.configured || {};
  const policy = data?.subagents?.policy || {};
  const runtime = data?.subagents?.runtime || {};
  const mode = configured.mode === 'force' || configured.mode === 'pool' ? configured.mode : 'inherit';
  const runtimeState = typeof runtime.state === 'string' ? runtime.state : '';

  let tone = 'ok';
  if (runtimeState === 'conflict' || policy.mode === 'blocked') tone = 'bad';
  else if (mode !== 'inherit' && runtimeState !== 'file-applied' && runtimeState !== 'loaded') tone = 'warn';
  setDot(dom.overviewSubagentsDot, tone);

  if (mode === 'inherit') {
    setText(dom.overviewSubagentsValue, POLICY_MODE_WORD.inherit || '跟随主模型');
    setText(dom.overviewSubagentsNote, '默认跟随当前对话模型；可在「模型 → 子代理角色」为规划、编码、探索单独指定模型。');
    return;
  }
  if (mode === 'force') {
    const model = configured.model ? catalogModelLabel(data, configured.model) : '已指定';
    setText(dom.overviewSubagentsValue, '固定 · ' + model);
    setText(dom.overviewSubagentsNote, runtimeState === 'file-applied' || runtimeState === 'loaded'
      ? '已同步到 Kimi Work，新建对话即可生效。'
      : '设置已保存，正在等待写入 Kimi Work。');
    return;
  }
  const poolCount = Array.isArray(configured.models) ? configured.models.length : 0;
  setText(dom.overviewSubagentsValue, '按角色 / 模型池（' + fmtCount(poolCount) + ' 个）');
  const roles = configured.roles && typeof configured.roles === 'object' ? configured.roles : {};
  const assigned = ['plan', 'coder', 'explore'].filter((key) => typeof roles[key] === 'string' && roles[key].trim());
  const parts = [];
  if (configured.model) parts.push('默认 ' + catalogModelLabel(data, configured.model));
  if (assigned.length) parts.push('角色 ' + assigned.join('/'));
  parts.push(runtimeState === 'file-applied' || runtimeState === 'loaded' ? '已同步到 Kimi Work' : '待同步');
  setText(dom.overviewSubagentsNote, parts.join(' · '));
}

function isQuickstartDismissed() {
  try {
    return typeof localStorage !== 'undefined' && localStorage.getItem(GUIDE_DISMISSED_STORE) === '1';
  } catch {
    return false;
  }
}

function dismissQuickstartGuide() {
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(GUIDE_DISMISSED_STORE, '1');
  } catch { /* ignore */ }
  if (state.data) renderQuickstartGuide(state.data);
  else setHidden(dom.quickstartGuide, true);
}

function reopenQuickstartGuide() {
  try {
    if (typeof localStorage !== 'undefined') localStorage.removeItem(GUIDE_DISMISSED_STORE);
  } catch { /* ignore */ }
  state.guideCollapsed = false;
  if (state.data) renderQuickstartGuide(state.data);
  else setHidden(dom.quickstartGuide, false);
}

function toggleQuickstartGuide() {
  const current = dom.quickstartGuide?.dataset?.collapsed === 'true';
  state.guideCollapsed = !current;
  if (state.data) renderQuickstartGuide(state.data);
}

function evaluateQuickstartSteps(data) {
  const models = Array.isArray(data?.models) ? data.models : [];
  const verdict = syncState(data);
  const subMode = data?.subagents?.configured?.mode || 'inherit';
  const todayReqs = Number(state.overviewToday?.requests);
  const metricReqs = Number(data?.metrics?.requests);
  const step1 = models.length > 0;
  const step2 = verdict.code === 'synced' || verdict.code === 'ready';
  const step3 = subMode === 'force' || subMode === 'pool';
  const step4 = data?.kimiProcess?.running === true
    || (Number.isFinite(todayReqs) && todayReqs > 0)
    || (Number.isFinite(metricReqs) && metricReqs > 0);
  return [
    { id: 1, required: true, done: step1, doneText: '已完成', pendingText: '下一步' },
    { id: 2, required: true, done: step2, doneText: '已同步', pendingText: '待同步' },
    { id: 3, required: false, done: step3, doneText: '已配置', pendingText: '可选' },
    { id: 4, required: true, done: step4, doneText: '已就绪', pendingText: '待启动' },
  ];
}

function renderQuickstartGuide(data) {
  const root = dom.quickstartGuide;
  if (!root) return;
  if (isQuickstartDismissed()) {
    setHidden(root, true);
    return;
  }
  setHidden(root, false);
  const steps = evaluateQuickstartSteps(data);
  const doneCount = steps.filter((step) => step.done).length;
  const nextStep = steps.find((step) => step.required && !step.done) || null;
  setText(dom.quickstartProgress, doneCount + ' / ' + steps.length);

  for (const step of steps) {
    const isNext = Boolean(nextStep && nextStep.id === step.id);
    const item = $('quickstart-step-' + step.id);
    if (item && item.dataset) {
      item.dataset.done = String(step.done);
      item.dataset.next = String(isNext);
    }
    setDot($('quickstart-step-' + step.id + '-dot'), step.done ? 'ok' : isNext ? 'warn' : 'neutral');
    setText($('quickstart-step-' + step.id + '-tag'), step.done ? step.doneText : isNext ? '当前推荐' : step.pendingText);
    const actionBtn = $('quickstart-step-' + step.id + '-action');
    if (actionBtn && actionBtn.classList) {
      actionBtn.classList.toggle('btn--primary', isNext);
      actionBtn.classList.toggle('btn--outline', !isNext);
    }
  }

  const autoCollapse = steps[0].done && steps[1].done && steps[3].done;
  const collapsed = state.guideCollapsed === null ? autoCollapse : Boolean(state.guideCollapsed);
  root.dataset.collapsed = String(collapsed);
  if (dom.quickstartToggle) {
    dom.quickstartToggle.setAttribute('aria-expanded', String(!collapsed));
    setText(dom.quickstartToggle, collapsed ? '展开引导' : '收起');
  }
}

/* ---------- 兼容性状态与脱敏诊断 ---------- */

function compatToneOf(compat) {
  const st = compat?.status || 'checking';
  if (st === 'verified' || st === 'new_version_ok') return 'ok';
  if (st === 'unavailable') return 'warn';
  if (st === 'degraded') return 'bad';
  return 'neutral';
}

function compatStoreLabel(store) {
  const format = store?.format || '';
  if (format === 'accounts') return '新版多账号格式（3.2.28 及以上）';
  if (format === 'profiles') return '兼容旧版配置格式';
  if (format === 'absent') return '尚未生成（首次同步后自动创建）';
  if (format === 'unknown') return '暂未识别的新格式';
  if (format === 'invalid') return '配置文件损坏或不可读';
  return '尚未检查';
}

function renderCompatibility(data) {
  const compat = data?.compatibility || null;
  const bar = $('overview-compat-bar');
  const dot = $('compat-dot');
  const summary = $('compat-summary');
  const version = $('compat-version');
  const note = $('compat-note');

  if (!compat) {
    if (bar && bar.dataset) { bar.dataset.tone = 'neutral'; bar.dataset.compact = 'true'; }
    setDot(dot, 'neutral');
    setText(summary, '尚未检查');
    if (version) setHidden(version, true);
    setText(note, '启动或 Kimi 更新后会自动检查版本兼容性，发现异常会暂停写入以保护你的配置。');
    for (const id of ['compat-check-updates', 'compat-copy-fingerprint', 'diag-compat-check-updates', 'diag-compat-copy-fingerprint']) {
      setHidden($(id), true);
    }
    return;
  }

  const tone = compatToneOf(compat);
  const st = compat.status || 'checking';
  const isDegraded = st === 'degraded';
  if (bar && bar.dataset) {
    bar.dataset.tone = tone;
    bar.dataset.compact = tone === 'ok' ? 'true' : 'false';
  }
  setDot(dot, tone);
  for (const id of ['compat-check-updates', 'compat-copy-fingerprint', 'diag-compat-check-updates', 'diag-compat-copy-fingerprint']) {
    setHidden($(id), !isDegraded);
  }

  let headline = compat.summary || '';
  if (!headline) {
    if (st === 'verified') headline = 'Kimi 版本兼容正常';
    else if (st === 'new_version_ok') headline = '新版 Kimi 检查兼容';
    else if (st === 'degraded') headline = '当前 Kimi 版本兼容异常';
    else if (st === 'unavailable') headline = '未检测到官方 Kimi';
    else headline = '正在检查兼容性…';
  }
  setText(summary, headline);

  if (version) {
    const verText = compat.officialVersion ? 'Kimi ' + compat.officialVersion : '';
    setHidden(version, !verText);
    if (verText) setText(version, verText);
  }

  let noteText = '';
  if (st === 'degraded') {
    const affected = Array.isArray(compat.affectedFeatures) && compat.affectedFeatures.length
      ? compat.affectedFeatures.map((item) => item.label).filter(Boolean).join('、')
      : headline;
    noteText = `${affected}。已暂停受影响功能的写入以免损坏配置，本机网关和其他功能正常。建议先检查兼容更新。`;
  } else if (st === 'new_version_ok') {
    noteText = compat.versionChanged && compat.previousVersion
      ? `检测到 Kimi 已从 ${compat.previousVersion} 升级到 ${compat.officialVersion}，各项兼容检查通过，可正常使用。`
      : '当前 Kimi 版本已通过全部兼容检查，可以放心使用。';
  } else if (st === 'verified') {
    noteText = compat.versionChanged && compat.previousVersion
      ? `检测到 Kimi 已从 ${compat.previousVersion} 升级到 ${compat.officialVersion}，兼容检查正常。`
      : '版本兼容检查通过，可以正常同步模型与切换账号。';
  } else if (st === 'unavailable') {
    noteText = '本机尚未安装官方 Kimi 桌面版；本机网关可继续独立运行。';
  } else {
    noteText = '正在检查当前官方 Kimi 版本兼容性…';
  }
  setText(note, noteText);

  setDot($('diag-compat-dot'), tone);
  const verState = compat.verifiedVersion === true
    ? '已验证兼容'
    : st === 'verified'
      ? '检查兼容'
      : st === 'new_version_ok'
        ? '新版本 · 检查兼容'
        : compat.verifiedVersion === false
          ? '新版本'
          : st === 'degraded'
            ? '兼容异常'
            : '待检查';
  setText($('diag-compat-version'), compat.officialVersion ? `${compat.officialVersion}（${verState}）` : '未检测到安装');

  const kernelBits = [];
  if (compat.kernelVersion || compat.kernelCommit) {
    kernelBits.push('内核 ' + [compat.kernelVersion, compat.kernelCommit].filter(Boolean).join(' / '));
  }
  if (Array.isArray(compat.verifiedVersions) && compat.verifiedVersions.length) {
    kernelBits.push('已验证版本：' + compat.verifiedVersions.join('、'));
  }
  if (compat.checkedAt) kernelBits.push('检查于 ' + fmtTime(compat.checkedAt));
  setText($('diag-compat-kernel'), kernelBits.join(' · ') || '—');

  const catalog = compat.checks?.catalog || {};
  setText($('diag-compat-catalog'), catalog.status === 'pass' ? '通过' : catalog.status === 'unavailable' ? '未检测到' : '未通过');
  setText($('diag-compat-catalog-sub'), catalog.status === 'pass'
    ? `样本模型解析通过（${fmtCount(catalog.acceptedCount || 0)} / ${fmtCount(catalog.modelCount || 0)}）`
    : (catalog.reason ? '原因：' + reasonText(catalog.reason) : '模型列表解析未通过检查'));

  const apis = compat.checks?.accountApi || {};
  setText($('diag-compat-apis'), apis.status === 'pass' ? '通过' : apis.status === 'unavailable' ? '未检测到' : '部分受限');
  const apiBits = [
    `账号信息接口：${apis.getUserProfile ? '正常' : '暂不可用'}`,
    `自定义模型接口：${apis.byokSourcesList ? '新版接口' : apis.getByokProfile ? '旧版接口' : '暂不可用'}`,
  ];
  if (apis.source === 'live') apiBits.push('来源：运行中的 Kimi 窗口');
  else if (apis.source === 'preload') apiBits.push('来源：本地安装文件');
  setText($('diag-compat-apis-sub'), apiBits.join(' · '));

  const store = compat.checks?.storeFormat || {};
  setText($('diag-compat-store'), compatStoreLabel(store));
  const guards = compat.guards || {};
  const blocked = [];
  if (guards.modelSyncWriteBlocked) blocked.push('已暂停模型同步写入');
  if (guards.accountSwitchWriteBlocked) blocked.push('已暂停账号切换写入');
  setText($('diag-compat-guards'), blocked.length ? blocked.join('；') + '，其余功能照常运行。' : '全部功能正常，无需限制写入。');
}

function buildCompatDiagnosticFingerprint(data) {
  const compat = data?.compatibility || {};
  if (typeof compat.diagnosticFingerprint === 'string' && compat.diagnosticFingerprint.trim()) {
    return compat.diagnosticFingerprint.trim();
  }
  const checks = compat.checks || {};
  const guards = compat.guards || {};
  const affected = Array.isArray(compat.affectedFeatures)
    ? compat.affectedFeatures.map((item) => item && (item.feature || item.code || item.label)).filter(Boolean)
    : [];
  return JSON.stringify({
    appVersion: data?.updates?.currentVersion || 'unknown',
    buildId: data?.updates?.buildId || data?.service?.buildId || 'unknown',
    platform: typeof document !== 'undefined' ? (document.documentElement?.dataset?.platform || 'unknown') : 'unknown',
    officialVersion: compat.officialVersion || '',
    kernelVersion: compat.kernelVersion || '',
    kernelCommit: compat.kernelCommit || '',
    status: compat.status || 'unknown',
    catalog: { status: checks.catalog?.status || 'unknown', reason: checks.catalog?.reason || '' },
    accountApi: {
      status: checks.accountApi?.status || 'unknown',
      source: checks.accountApi?.source || '',
      getUserProfile: Boolean(checks.accountApi?.getUserProfile),
      byokSourcesList: Boolean(checks.accountApi?.byokSourcesList),
      getByokProfile: Boolean(checks.accountApi?.getByokProfile),
    },
    storeFormat: { status: checks.storeFormat?.status || 'unknown', format: checks.storeFormat?.format || 'unknown' },
    guards: {
      modelSyncWriteBlocked: Boolean(guards.modelSyncWriteBlocked),
      accountSwitchWriteBlocked: Boolean(guards.accountSwitchWriteBlocked),
    },
    affectedFeatures: affected,
  });
}

async function copyCompatFingerprint(data = state.data) {
  const text = buildCompatDiagnosticFingerprint(data);
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(text);
      showToast('已复制脱敏诊断信息', 'ok');
      return true;
    }
    if (typeof document !== 'undefined' && typeof document.createElement === 'function' && document.body) {
      const area = document.createElement('textarea');
      area.value = text;
      area.setAttribute('readonly', 'true');
      area.className = 'sr-only';
      document.body.append(area);
      try {
        area.select();
        if (document.execCommand?.('copy')) {
          showToast('已复制脱敏诊断信息', 'ok');
          return true;
        }
      } finally {
        area.remove();
      }
    }
  } catch { /* fallback below */ }
  showToast('无法写入系统剪贴板，请前往「设置 → 诊断排障」导出脱敏诊断日志。', 'error');
  return false;
}

async function checkCompatUpdates() {
  let hp = null;
  let upd = null;
  let hpFailed = false;
  let updFailed = false;
  try {
    const res = await request(API.hotpatchCheck, { method: 'POST', body: {} });
    hp = res?.hotpatch || res || null;
    if (hp && state.data) {
      state.data.hotpatch = hp;
      renderHotpatch(state.data);
      renderUpdates(state.data);
    }
  } catch { hpFailed = true; }
  try {
    const res = await request(API.updatesCheck, { method: 'POST', body: {} });
    upd = res?.updates || null;
    if (upd && state.data) {
      state.data.updates = upd;
      renderUpdates(state.data);
    }
  } catch { updFailed = true; }

  const hpAvailVer = hotpatchAvailableVersion(hp);
  if (hotpatchHasAvailable(hp)) {
    setView('maintenance');
    revealWorkspaceSection('hotpatch-panel');
    showToast('发现兼容补丁包 ' + hpAvailVer + '，点击「立即应用（免重装）」即可生效。', 'ok');
    return { hotpatch: hp, updates: upd };
  }
  if (Boolean(upd?.available?.version) && upd?.state === 'available') {
    setView('maintenance');
    revealWorkspaceSection('update-panel');
    showToast('发现新版本 ' + upd.available.version + '，点击「下载并更新」即可升级。', 'ok');
    return { hotpatch: hp, updates: upd };
  }
  if (hpFailed && updFailed) {
    showToast('检查兼容更新失败，请检查网络或复制脱敏诊断信息反馈问题。', 'error');
  } else {
    showToast('当前补丁和主程序都已是最新；可复制脱敏诊断信息反馈适配。', 'ok');
  }
  return { hotpatch: hp, updates: upd };
}

function diagnosticsOperationLogNote(data) {
  const log = data?.diagnostics?.operationLog;
  if (!log || typeof log !== 'object') return '可随时导出脱敏诊断信息用于排查问题。';
  if (log.available === false) {
    const reason = typeof log.reason === 'string' && log.reason ? '（' + reasonText(log.reason) + '）' : '';
    return '运行记录暂不可用' + reason + '，但仍可导出版本与配置诊断信息。';
  }
  const parts = [];
  if (Number.isFinite(log.retained)) parts.push('已记录 ' + fmtCount(log.retained) + ' 条运行日志');
  if (Number.isFinite(log.limit) && log.limit > 0) parts.push('最多保留 ' + fmtCount(log.limit) + ' 条');
  if (log.lastAt) parts.push('最近一条 ' + fmtTime(log.lastAt));
  return parts.length ? parts.join(' · ') : '可随时导出脱敏诊断信息用于排查问题。';
}

function renderDiagnosticsExport(data) {
  const button = $('diagnostics-export');
  const note = $('diagnostics-export-note');
  const errors = $('diagnostics-export-errors');
  if (!button) return;
  const baseNote = diagnosticsOperationLogNote(data);
  const pathNote = state.diagnosticsExportPath ? ' · 已导出至 ' + state.diagnosticsExportPath : '';
  setText(note, baseNote + pathNote);
  setText(errors, state.diagnosticsExportError || '');
  setHidden(errors, !state.diagnosticsExportError);
  button.disabled = state.diagnosticsExporting === true;
  setText(button, state.diagnosticsExporting ? '正在导出…' : '导出诊断日志');
}

async function exportDiagnostics() {
  if (state.diagnosticsExporting) return false;
  state.diagnosticsExporting = true;
  state.diagnosticsExportError = '';
  renderDiagnosticsExport(state.data);
  try {
    const res = await request(API.diagnosticsExport, { method: 'POST', body: {} });
    const savedPath = typeof res?.path === 'string' ? res.path.trim() : '';
    if (!res || res.ok !== true || !savedPath) {
      throw new Error('未能生成导出文件路径，请稍后重试。');
    }
    state.diagnosticsExportPath = savedPath;
    showToast('脱敏诊断日志已保存至：' + savedPath + '（不包含 API Key、账号密码或聊天内容）。', 'ok');
    return true;
  } catch (error) {
    state.diagnosticsExportError = '导出失败：' + (error?.message || '请稍后重试。');
    showToast(state.diagnosticsExportError, 'error');
    return false;
  } finally {
    state.diagnosticsExporting = false;
    renderDiagnosticsExport(state.data);
  }
}

/* ---------- 今日用量（按需刷新，空闲零轮询） ---------- */

function renderOverviewToday() {
  const today = state.overviewToday;
  if (!today || today.requests === null) {
    setText(dom.overviewTodayRequests, today?.loading ? '读取中…' : '—');
    setText(dom.overviewTodayTokens, today?.loading ? '今日 Token：读取中…' : '今日 Token：暂无记录');
    return;
  }
  setText(dom.overviewTodayRequests, fmtCount(today.requests) + ' 次请求');
  const tokensText = typeof today.totalTokens === 'number' && Number.isFinite(today.totalTokens) && today.totalTokens >= 0
    ? (today.totalTokens === 0 ? '0' : fmtTokens(today.totalTokens))
    : '暂无数据';
  setText(dom.overviewTodayTokens, '今日 Token：' + tokensText);
  if (state.data) renderQuickstartGuide(state.data);
}

/* 淘汰原 15 秒无条件轮询：仅在首次进入、metrics.requests 发生变化、或显式强制刷新
   （例如点击刷新按钮或收到 SSE usage 事件）时才查一次 /api/usage/query，闲置期间 0 请求。 */
async function refreshOverviewToday({ force = false } = {}) {
  if (!state.key) return;
  if (!force && typeof document !== 'undefined' && document.hidden) return;
  if (!force && state.view !== 'overview') return;
  const today = state.overviewToday;
  if (today.loading) return;
  const reqCount = Number(state.data?.metrics?.requests ?? -1);
  const now = Date.now();
  const changed = today.key !== state.key || today.requests === null || today.requestCount !== reqCount;
  if (!force && !changed) return;
  if (!force && today.fetchedAt > 0 && (now - today.fetchedAt) < 2500) return;

  const key = state.key;
  const epoch = state.stateReadEpoch;
  today.loading = true;
  if (today.requests === null) renderOverviewToday();
  try {
    const result = await request('/api/usage/query', { method: 'POST', body: { range: 'today' } });
    if (state.key !== key || state.stateReadEpoch !== epoch) return;
    const summary = (result && result.summary) || {};
    const requests = Number(summary.requests ?? summary.requestCount);
    const totalTokens = Number(summary.totalTokens ?? summary.tokens);
    today.key = key;
    today.requests = Number.isFinite(requests) ? requests : 0;
    today.totalTokens = Number.isFinite(totalTokens) ? totalTokens : null;
    today.requestCount = reqCount;
    today.fetchedAt = Date.now();
  } catch {
    if (state.key === key && state.stateReadEpoch === epoch) today.fetchedAt = Date.now();
  } finally {
    today.loading = false;
    renderOverviewToday();
  }
}

/* ---------- 异常诊断卡与最近请求 ---------- */

function renderOverviewIssue(data) {
  const vm = resolveIntegrationViewModel(data, {
    apply: applyState(data),
    requestErrorText,
  });
  const issue = vm.issue || computeIssueVM(data, { apply: applyState(data), requestErrorText });
  state.overviewIssueAction = issue.action || null;
  state.overviewIssueSecondaryAction = issue.secondaryAction || null;
  setDot(dom.overviewIssueDot, issue.tone);
  setText(dom.overviewIssueTitle, issue.title);
  setText(dom.overviewIssueNote, issue.note);
  if (dom.overviewIssueAction) {
    setHidden(dom.overviewIssueAction, !issue.action);
    if (issue.actionLabel) setText(dom.overviewIssueAction, issue.actionLabel);
    if (dom.overviewIssueAction.dataset) {
      if (issue.action?.type === 'action' && issue.action.action) {
        dom.overviewIssueAction.dataset.issueAction = issue.action.action;
      } else {
        delete dom.overviewIssueAction.dataset.issueAction;
      }
    }
  }
  if (dom.overviewIssueSecondary) {
    setHidden(dom.overviewIssueSecondary, !issue.secondaryAction);
    if (issue.secondaryActionLabel) setText(dom.overviewIssueSecondary, issue.secondaryActionLabel);
  }
}

function runOverviewIssueAction(target = state.overviewIssueAction) {
  if (!target) return;
  if (target.type === 'compat-check-updates') {
    void checkCompatUpdates();
    return;
  }
  if (target.type === 'copy-compat-fingerprint') {
    void copyCompatFingerprint(state.data);
    return;
  }
  if (target.type === 'budget') {
    setView('usage');
    const tab = $('usage-tab-budget');
    tab?.click();
    tab?.focus();
    return;
  }
  if (target.type === 'section') {
    setView(target.view || 'models');
    revealWorkspaceSection(target.section, { focusId: target.focusId || '' });
    return;
  }
  if (target.type === 'action' && target.action) {
    void runAction(target.action);
    return;
  }
  if (target.type === 'view' && target.view) {
    setView(target.view);
  }
}

function renderSyncDiagnosticFact(data) {
  const op = data && data.operation;
  const integration = (data && data.integration) || {};
  const nativeImport = integration.nativeImport || null;
  const autoSync = integration.autoSync || null;
  const direct = savedIntegrationMode(data) === 'direct';
  const syncAction = op && ['connect-kimi', 'prepare-native', 'recover-integration', 'auto-sync'].includes(op.action);
  const opFailed = syncAction && ['failed', 'interrupted', 'unavailable', 'incompatible', 'contract-changed'].includes(op.state);
  const opWaiting = syncAction && ['account-changed', 'waiting-kimi-exit', 'waiting-login', 'waiting-work', 'waiting-settings'].includes(op.state);
  const nativeImportBad = nativeImport && nativeImport.ok === false && ['failed', 'contract-changed'].includes(nativeImport.state);
  const nativeImportWaiting = nativeImport && nativeImport.ok === false
    && ['account-changed', 'waiting-login', 'waiting-work', 'waiting-settings'].includes(nativeImport.state);
  const needsRestart = autoSync?.state === 'requires_restart'
    || (direct ? directRestartRequired(data) : nativeRestartReceipt(data))
    || (integration.applied === true && integration.desktop?.managed === true && integration.adopted === false);

  let tone = 'neutral';
  let word = '未检查';
  let sub = '等待与官方 Kimi 同步模型目录';

  if (opFailed) {
    tone = 'bad';
    word = (ACTION_LABEL[op.action] || '模型同步') + ' · 未完成';
    const stageCode = op.stage || op.currentStage || op.step || '';
    const stageWord = stageCode ? (ACTION_STAGE_LABEL[stageCode] || '') : '';
    const specific = (op.result && typeof op.result.reason === 'string' && op.result.reason)
      || (nativeImport && typeof nativeImport.reason === 'string' && nativeImport.reason)
      || '';
    const reason = (op.reason && op.reason !== 'operation_failed')
      ? op.reason
      : (specific || op.reason || autoSync?.reason || integration.reason || '');
    const translated = reason ? reasonText(reason) : '请导出诊断报告查看详情。';
    sub = stageWord ? `停在「${stageWord}」：${translated}` : translated;
  } else if (opWaiting) {
    tone = 'warn';
    word = ACTION_STATE[op.state] || '待继续同步';
    sub = operationNote(op) || '请按提示在 Kimi 窗口完成后重新同步。';
  } else if (nativeImportBad) {
    tone = 'bad';
    word = nativeImport.state === 'contract-changed' ? '模型接口已变化' : '最近同步未完成';
    sub = nativeImport.reason ? reasonText(nativeImport.reason) : '模型同步未能写入 Kimi，请重试或导出诊断报告。';
  } else if (nativeImportWaiting) {
    tone = 'warn';
    word = ACTION_STATE[nativeImport.state] || (nativeImport.state === 'account-changed' ? '当前账号待同步' : '待继续同步');
    sub = nativeImport.reason ? reasonText(nativeImport.reason) : '请按提示在 Kimi 窗口完成后重新同步。';
  } else if (autoSync && autoSync.state === 'failed') {
    tone = 'bad';
    word = '自动同步未完成';
    const reason = autoSync.reason || integration.reason || '';
    sub = reason ? reasonText(reason) : '后台自动同步未能完成，请点击重新同步。';
  } else if (needsRestart) {
    tone = 'warn';
    word = '配置已写入，待重启生效';
    sub = '重启一次官方 Kimi 后即可在模型菜单看到最新配置';
  } else if (integration.applied === true) {
    tone = 'ok';
    word = '已同步生效';
    const count = typeof integration.readback?.models === 'number' ? integration.readback.models : 0;
    sub = count > 0 ? `当前账号已载入 ${fmtCount(count)} 个模型` : '当前账号模型目录已与配置一致';
  } else if (integration.state === 'disabled') {
    tone = 'neutral';
    word = '已断开连接';
    sub = '本地服务商和模型仍完整保留，随时可重新同步';
  } else if (integration.state || integration.reason) {
    tone = 'warn';
    word = integration.reason === 'account_changed' ? '当前账号待同步' : '待同步';
    sub = integration.reason ? reasonText(integration.reason) : '等待与官方 Kimi 同步模型目录';
  }

  setDot(dom.factSyncDot, tone);
  setText(dom.factSync, word);
  setText(dom.factSyncSub, sub);
}

function renderRoutingFacts(data) {
  const rows = connectionRowsOf(data);
  const modelCount = Array.isArray(data.models) ? data.models.length : 0;
  if (!rows) {
    setText(dom.factConnections, '旧版单服务商');
    setText(dom.factConnectionsSub, modelCount + ' 个模型共用同一个服务商');
  } else {
    const named = rows.filter((row) => !row.legacy);
    setText(dom.factConnections, named.length + ' 家服务商' + (rows.some((row) => row.legacy) ? ' + 旧版' : ''));
    const unset = rows.filter((row) => !row.apiKeySet).length;
    setText(dom.factConnectionsSub, unset ? unset + ' 家服务商缺少 API Key' : '全部服务商 API Key 已就绪');
  }
  renderSyncDiagnosticFact(data);
}

function requestErrorText(row) {
  const code = row?.error || row?.failure?.reason || '';
  const status = row?.failure?.status ?? row?.status;
  const side = row?.failure?.side ?? row?.side;
  const type = row?.upstreamErrorType || row?.failure?.upstreamType || '';
  const upstream = side === 'upstream' || code.startsWith('upstream_');
  if (code === 'budget_limit_reached') {
    return '已达到你设置的费用上限，请前往「用量 → 预算保护」调整上限或查看重置时间。';
  }
  if (type === 'insufficient_quota' || code === 'upstream_rate_limited' || (upstream && status === 429)) {
    return '服务商限流或账户余额不足，请稍后重试或检查服务商余额';
  }
  if (code === 'upstream_unauthorized' || code === 'upstream_forbidden' || (upstream && (status === 401 || status === 403))) {
    return 'API Key 无效、已过期或无访问权限，请去「模型」页重新填写并保存';
  }
  if (code === 'upstream_connection_failed' || code === 'upstream_timeout' || code === 'response_stream_interrupted' || side === 'connection') {
    return '无法连接服务商或回复中断，请检查接口地址、网络和服务商状态';
  }
  if (upstream && status >= 500) {
    return '服务商暂时异常，请稍后重试';
  }
  return code;
}

let recentSignature = '';

function renderRecent(recent) {
  setText(dom.recentEmpty, '还没有模型对话记录。开始在 Kimi Work 里使用第三方模型后，这里会列出最近 20 条记录。');
  const signature = JSON.stringify(recent);
  if (signature === recentSignature) {
    setHidden(dom.recentEmpty, recent.length > 0);
    return;
  }
  recentSignature = signature;
  const rows = recent.map((row) => {
    const tr = document.createElement('tr');
    const time = document.createElement('td');
    time.className = 'mono';
    time.textContent = fmtTime(row && row.at);

    const model = document.createElement('td');
    model.className = 'mono cell-id cell-model';
    model.textContent = (row && (row.upstreamModelId || row.model)) || '—';
    if (row && row.connectionId) {
      const connection = document.createElement('span');
      connection.className = 'cell-name';
      connection.textContent = row.connectionId;
      model.append(connection);
    }

    const protocol = document.createElement('td');
    protocol.className = 'col-proto';
    protocol.textContent = row && row.protocol === 'chat' ? 'Chat' : 'Responses';

    const status = document.createElement('td');
    status.className = 'num mono';
    status.textContent = row && typeof row.status === 'number' ? String(row.status) : '—';
    status.dataset.tone = row && row.status >= 400 ? 'bad' : 'neutral';

    const firstByte = document.createElement('td');
    firstByte.className = 'num mono col-firstbyte';
    firstByte.textContent = row && typeof row.firstByteMs === 'number' ? fmtMs(row.firstByteMs) : '未记录';

    const total = document.createElement('td');
    total.className = 'num mono col-total';
    total.textContent = row && typeof row.ms === 'number' ? fmtMs(row.ms) : '—';

    const usage = document.createElement('td');
    usage.className = 'num mono col-usage';
    usage.textContent = usageText(row && row.usage);
    usage.setAttribute('title', usage.textContent);

    const rate = document.createElement('td');
    rate.className = 'num mono col-rate';
    rate.textContent = rateText(row && row.rate);
    rate.setAttribute('title', rate.textContent);

    const requestContext = document.createElement('td');
    requestContext.className = 'num mono col-reqctx';
    requestContext.textContent = requestContextText(row && row.context);
    requestContext.setAttribute('title', requestContext.textContent);

    if (row && (row.error || row.failure?.reason)) {
      const error = document.createElement('span');
      error.className = 'cell-error';
      error.textContent = requestErrorText(row);
      const rawCode = row.error || row.failure?.reason || '';
      if (rawCode) error.setAttribute('title', rawCode);
      status.append(error);
    }
    tr.append(time, model, protocol, status, firstByte, total, rate, usage, requestContext);
    return tr;
  });
  if (dom.recentBody) dom.recentBody.replaceChildren(...rows);
  setHidden(dom.recentEmpty, rows.length > 0);
}

function rateText(rate) {
  if (!rate || typeof rate !== 'object' || rate.basis !== 'total_request_time') return '未提供';
  const value = Number(rate.averageOutputTokensPerSecond);
  if (!Number.isFinite(value) || value <= 0) return '未提供';
  return (value >= 100 ? String(Math.round(value)) : value.toFixed(1)) + ' tok/s';
}

function requestContextText(context) {
  if (!context || typeof context !== 'object') return '未提供';
  const used = Number(context.usedTokens);
  const budget = Number(context.limitTokens);
  if (!Number.isFinite(used) || used < 0) return '未提供';
  const head = fmtCount(used) + ' tokens';
  if (!Number.isFinite(budget) || budget <= 0) return head;
  const ratio = Number.isFinite(Number(context.ratio)) ? Number(context.ratio) : used / budget;
  return head + ' · 占上限 ' + Math.round(ratio * 100) + '%（' + fmtK(budget) + '）';
}

function usageText(usage) {
  if (!usage || typeof usage !== 'object') return '未提供';
  const input = Number.isFinite(usage.inputTokens) ? usage.inputTokens
    : Number.isFinite(usage.prompt_tokens) ? usage.prompt_tokens : null;
  const output = Number.isFinite(usage.outputTokens) ? usage.outputTokens
    : Number.isFinite(usage.completion_tokens) ? usage.completion_tokens : null;
  if (input === null && output === null) return '未提供';
  return (input === null ? '?' : fmtCount(input)) + ' / ' + (output === null ? '?' : fmtCount(output));
}

function operationNote(op) {
  if (op?.state === 'waiting-kimi-exit') {
    return '检测到你是从桌面直接打开的 Kimi，点一下「重启并连接 Kimi」即可同步模型配置。';
  }
  if (op?.state === 'waiting-login') {
    return 'Kimi 已打开，请先在 Kimi 窗口完成账号登录后重试。';
  }
  if (op?.state === 'waiting-work') {
    return 'Kimi 已打开，请先切到 Work 页面后再重试。';
  }
  if (op?.state === 'requires-restart') {
    return '模型配置已写入，等当前对话结束后点「重启并连接 Kimi」即可生效。';
  }
  if (op?.action === 'open-work' && op.state === 'failed') return '请手动切换到 Kimi 的 Work 页面，或在「设置 → 接入模式」检查连接。';
  const specific = op?.result && typeof op.result.reason === 'string' && op.result.reason ? op.result.reason : '';
  const code = (op && typeof op.reason === 'string' && op.reason && op.reason !== 'operation_failed')
    ? op.reason
    : (specific || (op && typeof op.reason === 'string' ? op.reason : ''));
  return code ? reasonText(code) : '';
}

const AUTO_SYNC_QUIET_STATES = new Set(['synced', 'idle', 'deferred_offline']);

function renderOperation(data) {
  const op = data && data.operation;
  if (!op || !op.action) {
    setHidden(dom.opbar, true);
    setHidden(dom.syncPill, true);
    return;
  }
  const running = isInFlight(op);
  const label = ACTION_LABEL[op.action] || op.action;
  const word = ACTION_STATE[op.state] || op.state || '进行中';

  if (op.action === 'auto-sync') {
    const opState = op.state || '';
    const liveAutoState = data?.integration?.autoSync?.state || '';
    const settledByReadback = opState === 'requires_restart' && AUTO_SYNC_QUIET_STATES.has(liveAutoState);
    if (!running && (AUTO_SYNC_QUIET_STATES.has(opState) || settledByReadback)) {
      if (dom.opbar) dom.opbar.dataset.running = 'false';
      setHidden(dom.opbar, true);
      setHidden(dom.syncPill, true);
      return;
    }
    const syncing = opState === 'syncing' || running;
    const bad = opState === 'failed' || opState === 'interrupted' || opState === 'unavailable';
    if (!bad && dom.syncPill && (syncing || opState === 'scheduled' || op.background === true)) {
      if (dom.opbar) dom.opbar.dataset.running = 'false';
      setHidden(dom.opbar, true);
      setHidden(dom.syncPill, false);
      setText(dom.syncPillText, syncing ? '后台同步模型中…' : '等待后台同步…');
      return;
    }
    setHidden(dom.syncPill, true);
    setHidden(dom.opbar, false);
    setDot(dom.opbarDot, bad ? 'bad' : opState === 'done' ? 'ok' : 'warn');
    setText(dom.opbarName, syncing
      ? '正在自动同步模型目录…'
      : opState === 'scheduled'
        ? '等待自动同步模型目录…'
        : '自动同步模型目录 · ' + word);
    setText(dom.opbarNote, syncing || opState === 'scheduled'
      ? '保存后的改动会在后台自动同步到 Kimi Work，无需手动操作。'
      : operationNote(op) || '');
    if (dom.opbar) dom.opbar.dataset.running = syncing ? 'true' : 'false';
    return;
  }

  setHidden(dom.syncPill, true);

  const stageCode = op.stage || op.currentStage || op.step || '';
  const stageWord = stageCode ? (ACTION_STAGE_LABEL[stageCode] || ACTION_STATE[stageCode] || '') : '';
  const bad = op.state === 'failed' || op.state === 'interrupted' || op.state === 'unavailable' || op.state === 'incompatible';
  const warn = running || ['waiting-kimi-exit', 'waiting-login', 'waiting-work', 'waiting-settings', 'requires-restart', 'waiting-idle', 'waiting-quit', 'accepted'].includes(op.state);
  setHidden(dom.opbar, false);
  setDot(dom.opbarDot, warn ? 'warn' : bad ? 'bad' : 'ok');
  setText(dom.opbarName, label + ' · ' + (running && stageWord ? stageWord : word));
  const detailNote = operationNote(op) || (stageWord && (running || bad || warn) ? (running ? '当前步骤：' : '停在步骤：') + stageWord : '');
  setText(dom.opbarNote, detailNote);
  if (dom.opbar) dom.opbar.dataset.running = running ? 'true' : 'false';
}

function renderActions(data) {
  if (isInFlight(data && data.operation)) clearDisconnectConfirm();
  if (state.integrationModeConfirm && integrationModeBusy(data)) cancelIntegrationModeConfirm();
  if (data && !onboardBusy() && state.view === 'models') renderOnboard();
  if (!state.actionButtons.length) return;

  const op = data && data.operation;
  const running = isInFlight(op) && op?.background !== true && op?.action !== 'auto-sync';
  const busy = running || state.modelsSaving || state.connsSaving || Boolean(integrationModeSaving);
  const ready = configReady(data);
  const alreadyRunning = data?.kimiProcess?.running === true;
  const disconnected = modelTakeoverRemoved(data);
  const modelSyncBlocked = data?.compatibility?.guards?.modelSyncWriteBlocked === true;

  if (dom.nativeRestoreBtn) setHidden(dom.nativeRestoreBtn, !disconnected);
  if (dom.nativeDisconnectBtn) setHidden(dom.nativeDisconnectBtn, disconnected);

  for (const button of state.actionButtons) {
    const reuseLogin = button.dataset.profileMode === 'existing-authorized';
    if (button.id === 'native-launch') {
      button.dataset.action = alreadyRunning ? 'open-work' : 'launch-kimi';
    }
    const action = button.dataset.action;
    if (reuseLogin) setHidden(button, data?.profile?.canReuseLogin !== true);
    const needsReady = action === 'launch-kimi' || action === 'restart-kimi';
    const compatBlocked = modelSyncBlocked && (action === 'connect-kimi' || action === 'prepare-native' || action === 'recover-integration');
    const pending = state.pendingAction === action;
    const restartBlocked = savedIntegrationMode(data) === 'direct' && directRestartRequired(data)
      && (action === 'connect-kimi' || action === 'prepare-native' || action === 'recover-integration');
    button.disabled = busy || compatBlocked || restartBlocked || (needsReady && (!ready || (reuseLogin && alreadyRunning)));
    if (button.id === 'native-launch') setText(button, ACTION_LABEL[action]);
    if (reuseLogin) setText(button, '诊断：沿用登录，隔离 Work 数据');
    button.classList.toggle('is-busy', pending);
    button.setAttribute('aria-busy', pending ? 'true' : 'false');
  }
}

/* ---------- 模型页同步状态条（统一消费 integration-vm） ---------- */

function renderWorkspaceSync(data) {
  const integration = data.integration || {};
  const models = Array.isArray(data.models) ? data.models : [];
  const auto = autoSyncOf(data);
  const mode = savedIntegrationMode(data);
  const direct = mode === 'direct';
  const effective = effectiveIntegrationMode(data);
  const running = data?.kimiProcess?.running === true;
  const managed = integration.desktop?.managed === true;
  const cleanupPending = directRouteCleanupPending(data);
  const resync = $('workspace-resync');
  const recover = $('workspace-recover');
  const syncBox = $('workspace-sync');
  const showResync = (visible) => { if (resync) setHidden(resync, !visible); };
  if (recover) setHidden(recover, true);
  if (syncBox) syncBox.dataset.disconnected = 'false';

  if (data?.compatibility?.guards?.modelSyncWriteBlocked === true) {
    setText($('workspace-sync-state'), '模型同步不可用（已停止写入）');
    setText($('workspace-sync-note'), '当前官方 Kimi 版本未通过兼容检查，已暂停模型同步写入；本机网关与其他功能照常运行。');
    setHidden($('workspace-restart'), true);
    showResync(false);
    return;
  }
  if (modelTakeoverRemoved(data)) {
    setText($('workspace-sync-state'), '已断开连接，可一键恢复');
    setText($('workspace-sync-note'), '官方 Kimi 已恢复原始状态；本地服务商和模型仍完整保留，点击右侧按钮即可一键恢复接入并重新同步模型。');
    setHidden($('workspace-restart'), true);
    if (recover) setHidden(recover, false);
    if (syncBox) syncBox.dataset.disconnected = 'true';
    showResync(!recover);
    return;
  }
  if (direct && directModeOf(data)?.supported === false) {
    setText($('workspace-sync-state'), '当前官方 Kimi 不支持直连');
    setText($('workspace-sync-note'), '零网关直连需要官方 Kimi 3.2.28 及以上版本；请升级官方 Kimi，或在「设置」页改用本机网关模式。');
    setHidden($('workspace-restart'), true);
    showResync(false);
    return;
  }
  if (direct && models.length && directHasNoEligibleModels(data)) {
    setText($('workspace-sync-state'), '没有可直连的模型');
    setText($('workspace-sync-note'), '直连仅导入已开启工具调用、已绑定服务商并填好 API Key 的模型；请先在下方补齐，后台会自动写入。');
    setHidden($('workspace-restart'), true);
    showResync(false);
    return;
  }
  if (!models.length) {
    setText($('workspace-sync-state'), '尚未添加模型');
    setText($('workspace-sync-note'), '添加服务商并选择模型，保存后会自动同步。');
    setHidden($('workspace-restart'), true);
    showResync(false);
    return;
  }
  if (auto.state === 'waiting_login') {
    setText($('workspace-sync-state'), '需要登录 Kimi');
    setText($('workspace-sync-note'), '请先在官方 Kimi 窗口完成登录；保存的模型会在登录后自动同步。');
    setHidden($('workspace-restart'), true);
    showResync(false);
    return;
  }
  const restartRequired = auto.state === 'requires_restart'
    || (direct ? directRestartRequired(data) : nativeRestartReceipt(data));
  if (restartRequired) {
    setText($('workspace-sync-state'), '需要重启 Kimi');
    setText($('workspace-sync-note'), direct
      ? '直连配置已写入，正常重启 Kimi 后完成应用；在此之前请保留后台服务。'
      : '模型配置已写入。正常重启 Kimi 后，在选择器中确认。');
    setHidden($('workspace-restart'), false);
    showResync(false);
    return;
  }

  const reasons = [auto.reason, integration.reason, integration.nativeImport?.reason]
    .filter((value) => typeof value === 'string' && value);
  const hasReason = (...codes) => reasons.some((value) => codes.includes(value));
  const accountChanged = hasReason('account_changed', 'native_import_account_changed');
  const featureDisabled = integration.applied !== true
    && reasons.some((value) => nativeImportFeatureDisabled(value));
  const recovering = auto.state === 'failed' || nativeAccountSyncPending(data) || featureDisabled;
  if (recovering && running && !managed) {
    setText($('workspace-sync-state'), '需要重启并连接 Kimi');
    setText($('workspace-sync-note'), '当前 Kimi 是直接从桌面打开的；请先正常退出并重启 Kimi，重新连接后再同步模型。');
    setHidden($('workspace-restart'), false);
    showResync(false);
    return;
  }
  if (auto.state === 'scheduled' || auto.state === 'syncing'
    || (data?.operation?.action === 'auto-sync' && isInFlight(data.operation))) {
    setText($('workspace-sync-state'), '正在自动同步模型目录…');
    setText($('workspace-sync-note'), '保存的更改由后台自动写入 Kimi Work，不需要手动点同步；需要重启时会在这里提示。');
    setHidden($('workspace-restart'), true);
    showResync(false);
    return;
  }
  if (auto.state === 'failed') {
    const reason = auto.reason || integration.reason || integration.nativeImport?.reason || '';
    if (hasReason('direct_prepare_required', 'native_prepare_required')) {
      setText($('workspace-sync-state'), '同步未完成，可重新同步');
      setText($('workspace-sync-note'), '本机解析需要一次系统授权；点「重新同步模型目录」会完成准备并继续同步。');
      setHidden($('workspace-restart'), true);
      showResync(true);
      return;
    }
    if (accountChanged) {
      if (integration.readback?.accountVerified === true) {
        setText($('workspace-sync-state'), '当前账号待同步');
        setText($('workspace-sync-note'), '官方 Kimi 已切换到另一个登录账号，当前账号已确认登录；点「重新同步模型目录」把模型同步到当前账号。');
        setHidden($('workspace-restart'), true);
        showResync(true);
        return;
      }
      setText($('workspace-sync-state'), '需要登录 Kimi');
      setText($('workspace-sync-note'), '官方 Kimi 已切换到另一个登录账号，但尚未确认登录；请先在官方窗口完成登录，再点「重新同步模型目录」。');
      setHidden($('workspace-restart'), true);
      showResync(false);
      return;
    }
    if (featureDisabled || nativeImportFeatureDisabled(auto.reason)) {
      setText($('workspace-sync-state'), '需重新准备连接');
      setText($('workspace-sync-note'), '官方 Kimi 的自定义模型入口尚未就绪；点「重新同步模型目录」会先准备本机解析，再同步模型。');
      setHidden($('workspace-restart'), true);
      showResync(true);
      return;
    }
    setText($('workspace-sync-state'), '同步未完成，可重新同步');
    setText($('workspace-sync-note'), endSentence(reason ? reasonText(reason) : '后台自动同步未能完成')
      + '点「重新同步模型目录」可立即重试。');
    setHidden($('workspace-restart'), true);
    showResync(true);
    return;
  }
  if (nativeAccountSyncPending(data)) {
    setText($('workspace-sync-state'), '当前账号待同步');
    setText($('workspace-sync-note'), '官方 Kimi 已切换到另一个登录账号，当前账号已确认登录；点「重新同步模型目录」把模型同步到当前账号。');
    setHidden($('workspace-restart'), true);
    showResync(true);
    return;
  }
  if (featureDisabled) {
    setText($('workspace-sync-state'), '需重新准备连接');
    setText($('workspace-sync-note'), '官方 Kimi 的自定义模型入口尚未就绪；点「重新同步模型目录」会先准备本机解析，再同步模型。');
    setHidden($('workspace-restart'), true);
    showResync(true);
    return;
  }
  if (direct) {
    const synced = directImportComplete(data);
    const restart = directRestartRequired(data);
    const hosts = directStaticHostsReady(data);
    const cleanup = directRouteCleanupPending(data);
    setText($('workspace-sync-state'), restart ? '需要重启 Kimi' : cleanup ? '切换收尾未完成' : synced ? '已直连同步到 Kimi' : '等待自动写入直连配置');
    setText($('workspace-sync-note'), restart
      ? '直连配置已写入，正常重启 Kimi 后完成应用；在此之前请保留后台服务。'
      : cleanup
        ? '新的直连配置已写入并确认，旧的服务商来源还保留着；点「重新同步模型目录」可重试清理。在此之前不要退出后台服务，也不要当作旧路由已清理。'
        : synced
          ? (hosts
            ? '已通过直连模式写入官方 Kimi 且静态 hosts 就绪；退出 KimiWork + 与后台服务后仍可直接使用这些模型。'
            : '直连模型已写入官方 Kimi；点「重新同步模型目录」补齐静态 hosts 后即可彻底退出后台服务。')
          : (integrationModeTransition(data) || '已保存为零网关直连模式') + '。' + integrationModeSyncText(data));
    setHidden($('workspace-restart'), !restart);
    showResync(!restart && (!synced || !hosts || cleanup));
    return;
  }
  const modeChanged = mode !== effective;
  if (cleanupPending) {
    setText($('workspace-sync-state'), '切换收尾未完成');
    setText($('workspace-sync-note'), '已保存为本机网关模式，旧来源尚未清理。点「重新同步模型目录」可重试清理旧来源并同步。在清理完成前请保留后台服务。');
    setHidden($('workspace-restart'), true);
    showResync(true);
    return;
  }
  if (modeChanged) {
    setText($('workspace-sync-state'), '等待自动同步网关模式');
    setText($('workspace-sync-note'), integrationModeTransition(data) + '。' + integrationModeSyncText(data));
    setHidden($('workspace-restart'), true);
    showResync(false);
    return;
  }
  const imported = Object.keys(integration.aliases || {}).sort();
  const saved = models.map((model) => model.id).sort();
  const matches = JSON.stringify(imported) === JSON.stringify(saved);
  const unmanaged = integration.desktop?.managed === false;
  const restart = matches && integration.applied && !integration.adopted && !unmanaged;
  const synced = matches && (integration.adopted || (integration.applied && unmanaged));
  let syncedNote = '模型已同步完成，现在可以在 Kimi Work 顶部模型选择器中使用。';
  if (unmanaged) {
    syncedNote = data.kimiProcess?.running === true
      ? '模型已同步完成。当前 Kimi 是直接从桌面打开的，请在 Kimi 窗口确认模型，或重启 Kimi 同步配置。'
      : '模型已同步完成。打开 Kimi 后可在模型选择器中确认。';
  }
  setText($('workspace-sync-state'), !models.length ? '尚未添加模型' : synced ? '已同步到 Kimi Work' : restart ? '需要重启 Kimi' : '等待自动同步到 Kimi Work');
  setText($('workspace-sync-note'), !models.length ? '添加服务商并选择模型，保存后会自动同步。' : synced ? syncedNote
    : restart ? '模型配置已写入。正常重启 Kimi 后，在选择器中确认。' : '模型已保存；后台会自动同步到官方模型选择器，需要刷新时顶部会提示重启 Kimi。');
  setHidden($('workspace-restart'), !restart);
  showResync(false);
}

/* ---------- 设置页：工作模式切换（统一 InlineConfirm） ---------- */

let integrationModeSaving = null;
let integrationModeSavedCallback = null;

function integrationModeBusy(data) {
  return Boolean(integrationModeSaving || state.pendingAction || state.modelsSaving || state.connsSaving || isInFlight(data?.operation));
}

function integrationModeContext(data) {
  return JSON.stringify([savedIntegrationMode(data), data?.revision, data?.accounts?.currentId,
    data?.integration?.accountDigest, data?.profile?.mode, data?.operation?.id]);
}

function clearIntegrationModeConfirm() {
  if (!state.integrationModeConfirm) {
    closeConfirm('integration-mode', { restoreFocus: false, silent: true });
    setHidden(dom.integrationModeConfirm, true);
    return;
  }
  state.integrationModeConfirm = null;
  closeConfirm('integration-mode', { restoreFocus: false, silent: true });
  setHidden(dom.integrationModeConfirm, true);
}

function cancelIntegrationModeConfirm({ restoreFocus = false } = {}) {
  if (!state.integrationModeConfirm) return;
  state.integrationModeConfirm = null;
  closeConfirm('integration-mode', { restoreFocus: false, silent: true });
  setHidden(dom.integrationModeConfirm, true);
  renderIntegrationMode(state.data);
  if (restoreFocus) {
    const saved = savedIntegrationMode(state.data) === 'direct' ? dom.modeDirect : dom.modeGateway;
    saved?.focus({ preventScroll: true });
  }
}

function requestIntegrationModeConfirm(mode, { onSaved } = {}) {
  const data = state.data;
  if (!data || integrationModeBusy(data) || !INTEGRATION_MODES.includes(mode) || savedIntegrationMode(data) === mode) {
    clearIntegrationModeConfirm();
    renderIntegrationMode(data);
    return;
  }
  clearIntegrationModeConfirm();
  clearDisconnectConfirm();
  if (typeof onSaved === 'function') integrationModeSavedCallback = onSaved;
  const pending = { mode, context: integrationModeContext(data) };
  state.integrationModeConfirm = pending;
  const direct = mode === 'direct';
  const body = direct
    ? '切换到零网关直连后，在 Kimi 菜单跨服务商切换模型会新开空白对话；已有会话请从顶部「会话」页或菜单栏托盘切换。首次同步会配置本机域名规则，可能需要系统授权。'
    : '切回本机网关模式后，后台会自动同步你的模型列表；在 Kimi 聊天框随时切换任何模型都不会新开对话。';

  renderIntegrationMode(data);
  if (dom.integrationModeConfirm) {
    openConfirm({
      host: dom.integrationModeConfirm,
      key: 'integration-mode',
      trigger: direct ? dom.modeDirect : dom.modeGateway,
      tone: 'warn',
      title: direct ? '确认切换到零网关直连模式？' : '确认切回本机网关模式？',
      body,
      confirmLabel: direct ? '确认切换到直连' : '确认切回网关',
      cancelLabel: '取消',
      timeoutMs: 10_000,
      onConfirm: () => confirmIntegrationMode({ onSaved: integrationModeSavedCallback }),
      onCancel: () => {
        if (state.integrationModeConfirm === pending) {
          state.integrationModeConfirm = null;
          renderIntegrationMode(state.data);
        }
      },
    });
  }
}

function confirmIntegrationMode(options = {}) {
  const pending = state.integrationModeConfirm;
  if (!pending) return;
  const data = state.data;
  if (!data || integrationModeBusy(data) || pending.context !== integrationModeContext(data)) {
    cancelIntegrationModeConfirm();
    return;
  }
  state.integrationModeConfirm = null;
  closeConfirm('integration-mode', { restoreFocus: false, silent: true });
  return chooseIntegrationMode(pending.mode, { onSaved: options.onSaved || integrationModeSavedCallback });
}

function renderIntegrationMode(data) {
  const saved = savedIntegrationMode(data);
  const effective = effectiveIntegrationMode(data);
  const busy = integrationModeBusy(data);
  const pending = state.integrationModeConfirm;
  if (pending && (busy || pending.context !== integrationModeContext(data))) clearIntegrationModeConfirm();
  const selected = integrationModeSaving?.mode || state.integrationModeConfirm?.mode || saved;

  for (const input of [dom.modeGateway, dom.modeDirect]) {
    if (!input) continue;
    input.checked = input.value === selected;
    input.disabled = busy;
  }
  if (dom.integrationModeGroup) dom.integrationModeGroup.dataset.saving = integrationModeSaving ? 'true' : 'false';
  if (!data) return;

  const direct = directModeOf(data);
  const directSaved = saved === 'direct';
  const directChecking = data?.compatibility?.status === 'checking' && direct?.supported !== true;
  const directUnsupported = !directChecking && direct?.supported === false;
  const cleanupPending = directRouteCleanupPending(data);
  const restartRequired = directSaved ? directRestartRequired(data) : nativeRestartReceipt(data);
  const pendingSync = saved !== effective || (directSaved && !directImportComplete(data)) || cleanupPending;

  const troubleshootRow = $('native-troubleshoot');
  if (troubleshootRow) {
    const showLegacyDirectRow = directSaved || effective === 'direct' || cleanupPending || Boolean(state.integrationModeConfirm);
    setHidden(troubleshootRow, !showLegacyDirectRow);
  }

  if (dom.integrationModeState) {
    const showState = pendingSync || (directSaved && directUnsupported) || restartRequired;
    const transition = integrationModeTransition(data);
    const syncText = integrationModeSyncText(data);
    const stateText = transition ? (syncText ? transition + '。' + syncText : transition)
      : (syncText || '已保存为' + integrationModeLabel(saved));
    setHidden(dom.integrationModeState, !showState);
    dom.integrationModeState.classList.toggle('note--warn', showState);
    setText(dom.integrationModeState, showState ? stateText : '');
  }
  if (dom.nativeSyncLabel) {
    setText(dom.nativeSyncLabel, restartRequired
      ? '等待重启 Kimi'
      : cleanupPending
        ? '重试清理旧配置并同步'
        : directSaved
          ? '写入直连配置并同步'
          : '重新同步模型');
  }
  if (dom.nativeSync) {
    const blocked = data?.compatibility?.guards?.modelSyncWriteBlocked === true;
    dom.nativeSync.disabled = busy || blocked || (directSaved && restartRequired);
    dom.nativeSync.classList.toggle('is-busy', Boolean(integrationModeSaving));
    dom.nativeSync.setAttribute('aria-busy', integrationModeSaving ? 'true' : 'false');
  }

  const notice = dom.directModeNotice;
  if (!notice) return;
  setHidden(notice, !directSaved);
  if (!directSaved) return;
  notice.dataset.tone = directUnsupported || restartRequired || cleanupPending ? 'warn' : 'neutral';
  setText(dom.directModeSupport, directChecking
    ? '正在检查当前 Kimi 版本兼容性，请稍候…'
    : directUnsupported
      ? '当前 Kimi 版本不支持直连模式（需 3.2.28 及以上）。请升级官方 Kimi，或改用「本机网关模式（推荐）」。'
      : restartRequired
        ? '直连配置已写入，重启一次 Kimi Work 后就会生效。'
        : cleanupPending
          ? '切换收尾未完成：直连配置已生效，但旧服务商配置尚未清理完成，请点「重新同步模型」重试清理。'
          : directImportComplete(data)
            ? '当前 Kimi 版本支持直连，模型已同步完成。'
            : integrationModeSyncText(data));
  setText(dom.directModeHosts, restartRequired
    ? '请先正常退出并重启 Kimi；重启完成前请保持后台服务运行。'
    : cleanupPending
      ? '点击「重新同步模型」完成清理前，请先不要退出后台服务。'
      : directStaticHostsReady(data)
        ? '本机域名规则已配置完成，现在退出 KimiWork + 后也能独立使用第三方模型。'
        : '首次同步直连模式时会写入一次本机域名规则，完成后即可脱离后台独立使用。');

  const bypassed = Array.isArray(direct?.activeFeaturesBypassed) ? direct.activeFeaturesBypassed : [];
  const bypassNames = bypassed.map((key) => DIRECT_BYPASS_WORD[key]).filter(Boolean);
  if (dom.directModeBypassed) {
    setHidden(dom.directModeBypassed, bypassNames.length === 0);
    dom.directModeBypassed.classList.add('direct-notice__line--list');
    setText(dom.directModeBypassed, bypassNames.length
      ? '以下功能在直连模式下不会生效：' + bypassNames.join('、') + '。'
      : '');
  }

  const skipped = Array.isArray(direct?.skippedModels) ? direct.skippedModels : [];
  if (dom.directModeSkipped) {
    setHidden(dom.directModeSkipped, skipped.length === 0);
    dom.directModeSkipped.classList.add('direct-notice__line--list');
    const details = skipped.slice(0, 4).map((row) => {
      const id = typeof row?.id === 'string' && row.id ? row.id : '';
      const reason = DIRECT_SKIP_REASON[row?.reason] || row?.reason || '原因未知';
      return id ? id + '（' + reason + '）' : reason;
    });
    const more = skipped.length > details.length ? ' 等 ' + skipped.length + ' 个' : '';
    setText(dom.directModeSkipped, skipped.length
      ? '有 ' + skipped.length + ' 个模型未同步到直连：' + details.join('、') + more + '。'
      : '');
  }
}

async function chooseIntegrationMode(mode, { onSaved } = {}) {
  if (!INTEGRATION_MODES.includes(mode)) return false;
  const data = state.data;
  if (!data || integrationModeBusy(data)) return false;
  if (savedIntegrationMode(data) === mode) return true;
  clearDisconnectConfirm();
  const saving = { mode };
  integrationModeSaving = saving;
  renderIntegrationMode(data);
  renderActions(data);
  try {
    const res = await request(API.integrationMode, { method: 'POST', body: { revision: data.revision, mode } });
    if (integrationModeSaving !== saving) return false;
    if (res?.state) {
      onSaved?.(res.state);
      showToast('已保存为' + integrationModeLabel(mode) + '。' + integrationModeSyncText(res.state), 'ok');
    }
    return true;
  } catch (error) {
    if (integrationModeSaving === saving) await handleSaveFailure(error, 'integration-mode');
    return false;
  } finally {
    if (integrationModeSaving === saving) {
      integrationModeSaving = null;
      if (state.data) {
        renderIntegrationMode(state.data);
        renderActions(state.data);
      }
    }
  }
}

function resetIntegrationModeSignature() {
  integrationModeSaving = null;
  clearIntegrationModeConfirm();
  renderIntegrationMode(null);
}

/* ---------- 软件更新与快速补丁 ---------- */

let trackedServiceOperation = '';
let updateReconnectActive = false;

function normalizeUpdateSourceKind(value) {
  const raw = typeof value === 'string' ? value.trim().toLowerCase() : '';
  if (!raw) return '';
  if (raw === 'cnb' || raw.startsWith('cnb:')) return 'cnb';
  if (raw === 'github' || raw.startsWith('github:')) return 'github';
  if (raw === 'endpoint' || raw.startsWith('http://') || raw.startsWith('https://')) return 'endpoint';
  return '';
}

function updateSourceLabel(updates) {
  const preferred = normalizeUpdateSourceKind(updates?.preferredSource) || normalizeUpdateSourceKind(updates?.source);
  const active = normalizeUpdateSourceKind(updates?.activeSource) || normalizeUpdateSourceKind(updates?.available?.source);
  if (active === 'cnb') return '国内镜像（CNB）';
  if (active === 'github') return preferred === 'github' ? 'GitHub' : 'GitHub（备用源）';
  if (active === 'endpoint') return '自定义更新源';
  if (preferred === 'cnb') return '优先国内镜像（CNB），不可用时自动切换 GitHub';
  if (preferred === 'github') return 'GitHub';
  if (preferred === 'endpoint') return '自定义更新源';
  return '';
}

function updateStateSummary(updates) {
  const st = updates?.state || 'idle';
  switch (st) {
    case 'checking': return { tone: 'warn', word: '正在检查更新…' };
    case 'up_to_date': {
      const cur = String(updates?.currentVersion || '').toLowerCase();
      if (updates?.channel === 'stable' && (cur.includes('-preview') || cur.includes('-rc') || cur.includes('-beta') || cur.includes('-alpha'))) {
        return { tone: 'warn', word: '当前为预览版（稳定版暂无更高版本；如需退回稳定版可点下方恢复或下载正式安装包）' };
      }
      return { tone: 'ok', word: '已是最新版本' };
    }
    case 'available': return { tone: 'warn', word: '发现新版本 ' + (updates.available?.version || '') };
    case 'downloading': return { tone: 'warn', word: '正在下载更新' };
    case 'verifying': return { tone: 'warn', word: '正在校验安全性' };
    case 'waiting_idle': return { tone: 'warn', word: '等待对话空闲后安装' };
    case 'applying': return { tone: 'warn', word: '正在安装并重启' };
    case 'rolling_back': return { tone: 'warn', word: '正在恢复到上一版本' };
    case 'error': return { tone: 'bad', word: '更新未完成' };
    default: return { tone: 'neutral', word: '尚未检查' };
  }
}

function updateCompletionVerdict(data, actionLabel) {
  const version = data?.updates?.currentVersion || '';
  if (!credentialAuthPending(data)) {
    return { tone: 'ok', complete: true, text: actionLabel + '已完成，当前版本 ' + version + '。' };
  }
  const isWindows = typeof document !== 'undefined' && document.documentElement?.dataset?.platform === 'windows';
  return {
    tone: 'warn',
    complete: false,
    text: isWindows
      ? '已更新到 ' + version + '。部分旧版本保存的 API Key 需要系统授权迁移，请前往「模型」页点击「授权并迁移旧密钥」。'
      : '已更新到 ' + version + '。部分旧版本保存的 API Key 需要系统授权迁移，请前往「模型」页点击「授权并迁移旧密钥」（弹窗选「始终允许」即可一次完成）。',
  };
}

async function waitForUpdateReconnect(prevBuildId, actionLabel) {
  if (updateReconnectActive) return;
  updateReconnectActive = true;
  const startEpoch = state.stateReadEpoch;
  const deadline = Date.now() + 35000;
  try {
    while (Date.now() < deadline && startEpoch === state.stateReadEpoch) {
      await new Promise((resolve) => setTimeout(resolve, 600));
      if (startEpoch !== state.stateReadEpoch) return;
      try {
        const ok = await loadState({ silent: true, force: true });
        if (ok && state.data) {
          const nextBuild = state.data.updates?.buildId || state.data.service?.buildId || '';
          const nextState = state.data.updates?.state || '';
          if (nextState !== 'applying' && nextState !== 'waiting_idle' && (!prevBuildId || nextBuild !== prevBuildId || state.data.updates?.lastRollback)) {
            if (state.data.updates?.lastRollback?.automatic) {
              showToast('新版本启动异常，已自动恢复到上一版本 ' + (state.data.updates.currentVersion || '') + '。', 'error');
            } else {
              const verdict = updateCompletionVerdict(state.data, actionLabel);
              showToast(verdict.text, verdict.tone);
            }
            return;
          }
        }
      } catch { /* wait next tick */ }
    }
  } finally {
    updateReconnectActive = false;
  }
}

function renderUpdates(data) {
  const updates = data?.updates || {};
  const st = updates.state || 'idle';
  const busy = ['checking', 'downloading', 'verifying', 'waiting_idle', 'applying'].includes(st);
  const available = updates.available || null;
  const summary = updateStateSummary(updates);

  const current = $('upd-current');
  if (current) current.textContent = updates.currentVersion || '未知版本';
  setText($('upd-current-sub'), '构建版本 · ' + (updates.buildId || data.service?.buildId || 'development'));
  setDot($('upd-state-dot'), summary.tone);
  setText($('upd-state-word'), summary.word);
  setText($('upd-last-check'), updates.lastCheckedAt ? '上次检查 · ' + fmtTime(updates.lastCheckedAt) : '尚未检查');

  const sourceEl = $('upd-source');
  if (sourceEl) {
    const sourceLabel = updateSourceLabel(updates);
    sourceEl.hidden = !sourceLabel;
    setText(sourceEl, sourceLabel ? '下载来源 · ' + sourceLabel : '');
  }

  const channelSel = $('upd-channel');
  if (channelSel) {
    if (busy || document.activeElement !== channelSel) channelSel.value = updates.channel === 'preview' ? 'preview' : 'stable';
    channelSel.disabled = busy;
  }
  const autoBox = $('upd-auto-check');
  if (autoBox && document.activeElement !== autoBox) {
    autoBox.checked = updates.autoCheck !== false;
    autoBox.disabled = busy;
  }

  const releaseBox = $('upd-release-box');
  if (releaseBox) {
    if (available && available.version) {
      releaseBox.hidden = false;
      const chLabel = available.channel === 'preview' ? '预览版' : '稳定版';
      const sizeText = available.size ? ' · ' + fmtBytes(available.size) : '';
      setText($('upd-release-title'), `新版本 ${available.version}（${chLabel}${sizeText}）`);
      setText($('upd-release-notes'), available.notes || '本次更新包含问题修复与体验优化。');
    } else {
      releaseBox.hidden = true;
    }
  }

  const updateInProgress = ['downloading', 'verifying', 'waiting_idle', 'applying'].includes(st);
  const hp = data?.hotpatch || null;
  const hotpatchAvail = hotpatchHasAvailable(hp);
  const navDot = $('nav-update-dot');
  if (navDot) navDot.hidden = !((Boolean(available && available.version) && st === 'available') || hotpatchAvail);

  const updateVer = available?.version ? String(available.version) : '';
  const dismissedUpdate = isBannerDismissed('update', updateVer) && !updateInProgress;
  const notice = Boolean(updateVer) && (st === 'available' || updateInProgress || st === 'error') && !dismissedUpdate;
  const banner = $('update-banner');
  const bannerText = $('update-banner-text');
  if (banner && bannerText) {
    markBannerWanted(banner, notice && state.view === 'overview');
    if (notice) {
      const versionText = updateVer.startsWith('v') ? updateVer : 'v' + updateVer;
      const primary = $('update-banner-primary');
      if (st === 'available') {
        setText(bannerText, `发现新版本 ${versionText}，下载校验后会在空闲时自动重启更新，不影响你使用 Kimi。`);
        if (primary) {
          primary.hidden = false;
          primary.dataset.updateAction = 'download';
          primary.disabled = false;
          setText(primary, '立即下载并更新');
        }
      } else if (updateInProgress) {
        setText(bannerText, `新版本 ${versionText}：${summary.word}，可在「设置 → 更新与自启」查看进度。`);
        if (primary) {
          primary.hidden = true;
          primary.dataset.updateAction = 'download';
        }
      } else {
        setText(bannerText, `新版本 ${versionText} 更新未完成：${updates.error?.message || '下载或校验失败'}，当前版本不受影响，可点击重试。`);
        if (primary) {
          primary.hidden = false;
          primary.dataset.updateAction = 'download';
          primary.disabled = false;
          setText(primary, '重试下载并更新');
        }
      }
    }
  }

  const topBanner = $('update-top-banner');
  const topText = $('update-top-banner-text');
  if (topBanner && topText) {
    const showTop = Boolean(updateVer)
      && ['available', 'downloading', 'verifying', 'waiting_idle', 'applying'].includes(st)
      && !dismissedUpdate
      && state.view !== 'overview' && state.view !== 'maintenance';
    markBannerWanted(topBanner, showTop);
    if (showTop) {
      const firstLine = String(available.notes || '').split(/\r?\n/)
        .map((line) => line.replace(/^\s*(?:#{1,6}\s+|[-*•>]\s+)/, '').replace(/[*`]/g, '').trim())
        .find(Boolean) || '';
      const brief = firstLine ? '：' + (firstLine.length > 64 ? firstLine.slice(0, 64) + '…' : firstLine) : '';
      setText(topText, `发现新版本 ${updateVer}${brief}`);
    }
  }

  const progressWrap = $('upd-progress-wrap');
  const progressBar = $('upd-progress-bar');
  const progressLabel = $('upd-progress-label');
  if (progressWrap && progressBar && progressLabel) {
    if (updateInProgress) {
      progressWrap.hidden = false;
      if (st === 'downloading') {
        const pct = Math.max(0, Math.min(100, Number(updates.progress?.percent || 0)));
        progressBar.setAttribute('data-fill', (pct).toFixed(1).padStart(4, '0'));
        const written = fmtBytes(updates.progress?.written || 0) || '0 B';
        const total = updates.progress?.total ? ' / ' + fmtBytes(updates.progress.total) : '';
        setText(progressLabel, `正在下载安装包：${pct}%（${written}${total}）`);
      } else if (st === 'verifying') {
        progressBar.setAttribute('data-fill', '100.0');
        setText(progressLabel, '下载完成，正在验证安装包安全性与完整性…');
      } else if (st === 'waiting_idle') {
        progressBar.setAttribute('data-fill', '100.0');
        setText(progressLabel, updates.idleReason || '正在等待当前对话空闲后再安装更新…');
      } else {
        progressBar.setAttribute('data-fill', '100.0');
        setText(progressLabel, '正在安装新版本并重启 KimiWork +，几秒后自动恢复连接…');
      }
    } else {
      progressWrap.hidden = true;
    }
  }

  const errBox = $('upd-error-box');
  if (errBox) {
    const err = updates.error;
    if (err && (err.message || err.code)) {
      errBox.hidden = false;
      setText($('upd-error-msg'), err.message || '更新未能完成，当前版本不受影响。');
      setText($('upd-error-next'), err.nextStep ? '建议操作：' + err.nextStep : '');
      const diagDetail = [
        err.stage ? 'stage=' + err.stage : '',
        err.code ? 'code=' + err.code : '',
        err.detail ? 'detail=' + err.detail : '',
      ].filter(Boolean).join('\n');
      setText($('upd-error-detail'), diagDetail || '无附加诊断信息');
    } else {
      errBox.hidden = true;
    }
  }

  const historyNote = $('upd-history-note');
  if (historyNote) {
    const rb = updates.lastRollback;
    const applied = updates.lastApplied;
    const rbTime = rb?.at ? Date.parse(rb.at) : 0;
    const apTime = applied?.at ? Date.parse(applied.at) : 0;
    if (rb && rbTime >= apTime) {
      historyNote.hidden = false;
      historyNote.classList.toggle('note--warn', Boolean(rb.automatic));
      setText(historyNote, rb.automatic
        ? `上次更新到 ${rb.fromVersion || '新版本'} 启动异常，已自动恢复到 ${rb.toVersion || updates.currentVersion}（${fmtTime(rb.at)}）。`
        : `已手动恢复到版本 ${rb.toVersion || updates.currentVersion}（${fmtTime(rb.at)}）。`);
    } else if (applied && applied.toVersion) {
      historyNote.hidden = false;
      const pending = credentialAuthPending(data);
      historyNote.classList.toggle('note--warn', pending);
      setText(historyNote, pending
        ? `已更新到 ${applied.toVersion}（${fmtTime(applied.at)}），部分已保存的 API Key 需要系统授权：请前往「模型」页点「授权并迁移旧密钥」。`
        : `已于 ${fmtTime(applied.at)} 从 ${applied.fromVersion || '旧版本'} 更新到 ${applied.toVersion}。`);
    } else {
      historyNote.hidden = true;
    }
  }

  const checkBtn = $('upd-check');
  if (checkBtn) checkBtn.disabled = busy;
  const downloadBtn = $('upd-download');
  if (downloadBtn) {
    downloadBtn.hidden = !(available && available.version && (st === 'available' || st === 'error'));
    downloadBtn.disabled = busy;
    downloadBtn.textContent = st === 'error' ? '重试下载并更新' : '下载并更新';
  }
  const cancelBtn = $('upd-cancel');
  if (cancelBtn) {
    cancelBtn.hidden = !(st === 'downloading' || st === 'waiting_idle');
    cancelBtn.disabled = st === 'applying';
  }
  const rollbackBtn = $('upd-rollback');
  if (rollbackBtn) {
    const rbAvail = updates.rollback?.available === true;
    rollbackBtn.hidden = !rbAvail;
    rollbackBtn.disabled = busy;
    rollbackBtn.textContent = rbAvail && updates.rollback.version
      ? `恢复到上一版本（${updates.rollback.version}）`
      : '恢复到上一版本';
  }
  const releaseLink = $('upd-release-link');
  if (releaseLink) {
    const releaseUrl = safeHttpUrl(available?.releaseUrl) || safeHttpUrl(updates.releaseUrl);
    releaseLink.hidden = !releaseUrl;
    if (releaseUrl) releaseLink.setAttribute('href', releaseUrl);
    else releaseLink.removeAttribute('href');
  }

  if (st === 'applying') {
    void waitForUpdateReconnect(updates.buildId || data.service?.buildId || '', '版本更新');
  }
  reconcileGlobalBanners();
}

const UPDATE_ENDPOINTS = {
  check: '/api/updates/check',
  download: '/api/updates/download',
  cancel: '/api/updates/cancel',
  rollback: '/api/updates/rollback',
  settings: '/api/updates/settings',
};

function updateEndpoint(action) {
  if (typeof action !== 'string' || !action) return '';
  return action.startsWith('/') ? action : (UPDATE_ENDPOINTS[action] || '/api/updates/' + action);
}

async function updateAction(action, body = {}, okMessage = '') {
  const endpoint = updateEndpoint(action);
  const prevBuild = state.data?.updates?.buildId || state.data?.service?.buildId || '';
  const result = await request(endpoint, { method: 'POST', body });
  if (result?.updates && state.data) {
    state.data.updates = result.updates;
    renderUpdates(state.data);
  }
  if (endpoint === '/api/updates/check') {
    const u = result?.updates;
    if (u?.state === 'available') showToast('发现新版本 ' + (u.available?.version || '') + '。', 'ok');
    else if (u?.state === 'up_to_date') {
      const cur = String(u?.currentVersion || '').toLowerCase();
      const previewOnStable = u?.channel === 'stable'
        && (cur.includes('-preview') || cur.includes('-rc') || cur.includes('-beta') || cur.includes('-alpha'));
      showToast(
        previewOnStable
          ? '当前正在使用预览版，稳定版暂无更高版本；如需切回稳定版可点「恢复到上一版本」或下载正式安装包。'
          : '当前已是最新版本。',
        'ok',
      );
    } else if (u?.error?.message) showToast(u.error.message, 'error');
  } else if (endpoint === '/api/updates/download') {
    showToast('已开始下载更新包，校验通过并等待空闲后会自动安装重启。', 'ok');
  } else if (endpoint === '/api/updates/rollback') {
    showToast('已开始恢复到上一版本，等待空闲后将自动重启。', 'ok');
    void waitForUpdateReconnect(prevBuild, '版本恢复');
  } else if (okMessage) {
    showToast(okMessage, 'ok');
  }
  return result;
}

function hotpatchCurrentVersion(hp) {
  return String(hp?.currentBundleVersion || '').trim();
}

function hotpatchAvailableVersion(hp) {
  return String(hp?.available?.bundleVersion || '').trim();
}

function hotpatchHasAvailable(hp) {
  const avail = hotpatchAvailableVersion(hp);
  if (!avail || hp?.state === 'up_to_date') return false;
  const current = hotpatchCurrentVersion(hp);
  return hp?.state === 'available' || !current || avail !== current;
}

function hotpatchErrorText(hp) {
  const err = hp?.lastError;
  if (!err) return '';
  if (typeof err === 'string') return err.trim();
  return String(err.message || err.code || '').trim();
}

function normalizeHotpatchScopes(hp) {
  const raw = []
    .concat(Array.isArray(hp?.activeComponents) ? hp.activeComponents : [])
    .concat(Array.isArray(hp?.available?.components) ? hp.available.components : []);
  const out = new Set();
  for (const item of raw) {
    const token = String(item || '').trim().toLowerCase();
    if (!token) continue;
    if (token.includes('provider')) out.add('providers');
    else if (token.includes('front') || token === 'ui' || token.includes('panel') || token.includes('web')) out.add('frontend');
    else if (token.includes('inject') || token.includes('translat')) out.add('translation');
    else if (token.includes('compat') || token.includes('rule')) out.add('compat');
  }
  return out;
}

function renderHotpatch(data) {
  const hp = (data && data.hotpatch && typeof data.hotpatch === 'object') ? data.hotpatch : {};
  const st = hp.state || 'idle';
  const pendingAction = state.hotpatchPendingAction || null;
  const rollingBack = pendingAction === 'rollback';
  const checking = pendingAction === 'check' || st === 'checking';
  const applying = (pendingAction === 'apply' || st === 'applying') && !rollingBack;
  const busy = Boolean(state.hotpatchBusy) || st === 'checking' || st === 'applying';
  const currentVersion = hotpatchCurrentVersion(hp);
  const availVersion = hotpatchAvailableVersion(hp);
  const available = availVersion ? hp.available : null;
  const hasAvailable = hotpatchHasAvailable(hp);
  const canRollback = typeof hp.canRollback === 'boolean' ? hp.canRollback : Boolean(currentVersion);

  setText($('hp-current'), currentVersion || '使用内置默认');

  const activeScopes = normalizeHotpatchScopes(hp);
  const scopesHost = $('hp-scopes');
  if (scopesHost && typeof scopesHost.querySelectorAll === 'function') {
    scopesHost.querySelectorAll('[data-hp-scope]').forEach((tag) => {
      const scope = tag.dataset?.hpScope || '';
      tag.dataset.active = activeScopes.has(scope) ? 'true' : 'false';
    });
  }

  let tone = 'neutral';
  let statusText = currentVersion ? '已启用补丁包 ' + currentVersion : '尚未检查补丁更新';
  if (checking) {
    tone = 'warn';
    statusText = '正在检查快速补丁更新…';
  } else if (rollingBack) {
    tone = 'warn';
    statusText = '正在恢复内置默认资源…';
  } else if (applying) {
    tone = 'warn';
    statusText = '正在下载并应用补丁包…';
  } else if (st === 'error') {
    tone = 'bad';
    statusText = hasAvailable ? '补丁包 ' + availVersion + ' 应用未完成，可重试' : '补丁检查或应用未完成';
  } else if (hasAvailable) {
    tone = 'warn';
    const sizeText = available.size ? ' · ' + fmtBytes(available.size) : '';
    statusText = '发现可用补丁包 ' + availVersion + sizeText;
  } else if (st === 'applied') {
    tone = 'ok';
    statusText = currentVersion ? '已应用补丁包 ' + currentVersion : '补丁包已应用';
  } else if (st === 'up_to_date') {
    tone = 'ok';
    statusText = currentVersion ? '当前已是最新补丁（' + currentVersion + '）' : '当前已是最新补丁';
  } else if (hp.lastCheckedAt) {
    statusText = (currentVersion ? '运行中 ' + currentVersion + ' · ' : '') + '上次检查 ' + fmtTime(hp.lastCheckedAt);
  }
  setDot($('hp-dot'), tone);
  setText($('hp-status'), statusText);

  const notesText = (hasAvailable && available?.notes) || '';
  const notesEl = $('hp-notes');
  if (notesEl) {
    setHidden(notesEl, !notesText);
    setText(notesEl, notesText);
  }

  const errText = hotpatchErrorText(hp);
  const errEl = $('hp-error');
  if (errEl) {
    setHidden(errEl, !errText);
    setText(errEl, errText);
  }

  const checkBtn = $('hp-check');
  if (checkBtn) checkBtn.disabled = busy;
  const applyBtn = $('hp-apply');
  if (applyBtn) {
    applyBtn.hidden = !hasAvailable;
    applyBtn.disabled = busy;
    setText(applyBtn, applying ? '正在应用…' : '立即应用（免重装）');
  }
  const rollbackBtn = $('hp-rollback');
  if (rollbackBtn) {
    rollbackBtn.hidden = !canRollback;
    rollbackBtn.disabled = busy;
    setText(rollbackBtn, rollingBack ? '正在恢复…' : '恢复内置默认');
  }

  const hpBanner = $('hotpatch-banner');
  const hpBannerText = $('hotpatch-banner-text');
  const hpBannerApply = $('hotpatch-banner-apply');
  if (hpBanner && hpBannerText) {
    const showBanner = hasAvailable && !busy && st !== 'error'
      && !isBannerDismissed('hotpatch', availVersion)
      && state.view === 'overview';
    markBannerWanted(hpBanner, showBanner);
    if (showBanner) {
      setText(hpBannerText, `发现快速补丁 ${availVersion}，免重装即可更新服务商列表、界面优化或兼容规则。`);
      if (hpBannerApply) hpBannerApply.disabled = busy;
    }
  }
  reconcileGlobalBanners();
}

async function hotpatchAction(action) {
  const endpoint = action === 'check'
    ? API.hotpatchCheck
    : action === 'apply'
      ? API.hotpatchApply
      : action === 'rollback'
        ? API.hotpatchRollback
        : '';
  if (!endpoint || state.hotpatchBusy) return null;
  state.hotpatchBusy = true;
  state.hotpatchPendingAction = action;
  if (state.data) renderHotpatch(state.data);
  try {
    const result = await request(endpoint, { method: 'POST', body: {} });
    const nextHp = result?.hotpatch
      || (result && typeof result === 'object' && ('state' in result || 'available' in result || 'currentBundleVersion' in result || 'lastError' in result) ? result : null);
    if (nextHp && state.data) state.data.hotpatch = nextHp;
    if (result?.state && state.data) state.data.hotpatch = result.state.hotpatch || state.data.hotpatch;
    state.hotpatchPendingAction = null;
    if (state.data) {
      renderHotpatch(state.data);
      renderUpdates(state.data);
    }
    const reloadUI = result?.reloadUI === true;
    const errMsg = hotpatchErrorText(nextHp);
    if (action === 'check') {
      const avail = hotpatchAvailableVersion(nextHp);
      if (hotpatchHasAvailable(nextHp)) showToast('发现快速补丁 ' + avail + '，免重装即可立即应用。', 'ok');
      else if (nextHp?.state === 'error' || errMsg) showToast(errMsg || '检查补丁更新未完成。', 'error');
      else showToast('当前已是最新补丁，无需更新。', 'ok');
    } else if (action === 'apply') {
      if (nextHp?.state === 'error' || result?.ok === false) {
        showToast(errMsg || '应用补丁未完成。', 'error');
      } else if (reloadUI) {
        showToast('补丁已应用，正在刷新页面以载入最新界面…', 'ok');
        if (typeof location !== 'undefined' && typeof location.reload === 'function') {
          window.setTimeout(() => location.reload(), 250);
        }
      } else {
        /* B1 修复：强制刷新服务商预设缓存，确保新补丁的服务商和模型立即可见。 */
        await Promise.allSettled([loadProviders({ force: true }), loadState({ silent: true, force: true })]);
        showToast('补丁已应用，最新服务商列表与配置已生效。', 'ok');
      }
    } else if (action === 'rollback') {
      if (nextHp?.state === 'error' || result?.ok === false) {
        showToast(errMsg || '恢复内置默认未完成。', 'error');
      } else if (reloadUI) {
        showToast('已恢复内置默认资源，正在刷新页面…', 'ok');
        if (typeof location !== 'undefined' && typeof location.reload === 'function') {
          window.setTimeout(() => location.reload(), 250);
        }
      } else {
        await Promise.allSettled([loadProviders({ force: true }), loadState({ silent: true, force: true })]);
        showToast('已恢复内置默认资源。', 'ok');
      }
    }
    return result;
  } finally {
    state.hotpatchBusy = false;
    state.hotpatchPendingAction = null;
    if (state.data) {
      renderHotpatch(state.data);
      renderUpdates(state.data);
    }
  }
}

/* ---------- 后台服务生命周期与旧数据迁移 ---------- */

function renderPreviewLifecycle(data) {
  renderUpdates(data);
  renderHotpatch(data);

  const lifecycleSig = JSON.stringify([
    data.service?.state,
    data.service?.loginStartup,
    data.service?.registered,
    data.service?.operation?.id,
    data.service?.operation?.phase,
    data.migration?.status,
    data.migration?.pendingCount,
    data.migration?.legacyDirPreserved,
  ]);
  if (!sectionChanged('preview-lifecycle', lifecycleSig)) return;

  const svcState = $('preview-service-state');
  setText(svcState, data.service?.state === 'running' ? '运行中' : '状态未确认');
  if (svcState?.dataset) svcState.dataset.tone = data.service?.state === 'running' ? 'ok' : 'neutral';
  const operation = data.service?.operation;
  const busy = operation && ['pending', 'running'].includes(operation.phase);
  setText($('preview-service-sub'), busy
    ? '后台操作进行中，正在确认状态…'
    : data.service?.loginStartup === 'enabled'
      ? '已开启开机自动启动；关闭窗口不会停止后台服务'
      : '未开启开机自动启动；关闭窗口不会停止后台服务');

  const autoStartToggle = $('service-autostart-toggle');
  if (autoStartToggle) {
    autoStartToggle.checked = data.service?.loginStartup === 'enabled';
    autoStartToggle.disabled = Boolean(busy);
  }

  const register = $('service-register');
  if (register) {
    register.textContent = data.service?.registered ? '更新后台服务注册' : '注册后台服务';
    register.disabled = Boolean(busy);
  }
  const enable = $('service-enable');
  if (enable) enable.disabled = Boolean(busy) || data.service?.loginStartup === 'enabled';
  const disable = $('service-disable');
  if (disable) disable.disabled = Boolean(busy) || data.service?.loginStartup !== 'enabled';
  for (const id of ['daemon-restart', 'service-stop', 'service-uninstall']) {
    const el = $(id);
    if (el) el.disabled = Boolean(busy);
  }

  const migration = data.migration;
  const banner = $('migration-banner');
  const note = $('migration-note');
  const actions = $('migration-actions');
  const topBanner = $('migration-top-banner');
  const topText = $('migration-top-banner-text');
  if (banner && note && actions) {
    if (migration && (migration.status === 'needs_authorization' || migration.status === 'in_progress')) {
      banner.hidden = false;
      actions.hidden = false;
      const pending = Number(migration.pendingCount || 0);
      setText(note, pending > 0
        ? `检测到旧版本保存的 ${pending} 项密钥待系统授权迁移，原有配置均已安全保留。`
        : '旧版本数据迁移尚未完成，点击下方按钮即可继续迁移并确认。');
      markBannerWanted(topBanner, true);
      if (topText) {
        setText(topText, pending > 0
          ? `检测到旧版本 ${pending} 项密钥待系统授权迁移，原数据均已安全保留。`
          : '旧版本数据迁移尚未完成，请前往「设置」继续迁移。');
      }
    } else if (migration && migration.status === 'completed' && migration.legacyDirPreserved) {
      banner.hidden = false;
      actions.hidden = true;
      setText(note, '已完成旧版本配置与密钥迁移，原目录已保留，确认无误后再自行清理即可。');
      markBannerWanted(topBanner, false);
    } else {
      banner.hidden = true;
      actions.hidden = true;
      markBannerWanted(topBanner, false);
    }
  }
  reconcileGlobalBanners();

  if (busy && trackedServiceOperation !== operation.id) {
    trackedServiceOperation = operation.id;
    void trackServiceOperation(operation.id, operation.action, operation);
  }
}

function applyPreviewServiceResult(result) {
  const operation = result.operation;
  if (!state.data) return operation;
  const service = result.service || operation?.state;
  if (service) {
    state.data.service = { ...state.data.service, ...service, loginStartup: service.enabled ? 'enabled' : 'manual' };
  }
  if (operation) state.data.service.operation = operation;
  renderPreviewLifecycle(state.data);
  return operation;
}

async function trackServiceOperation(id, action, initial) {
  let operation = initial;
  const deadline = Date.now() + 30000;
  try {
    while (!operation || !['succeeded', 'failed'].includes(operation.phase)) {
      if (Date.now() >= deadline) {
        showToast('后台操作耗时较长，请稍后在「设置 → 诊断排障」刷新查看；你的配置和用量记录均未丢失。', 'error');
        return;
      }
      await new Promise((resolve) => setTimeout(resolve, 250));
      try {
        const result = await request('/api/service', { method: 'POST', body: { action: 'read-service-operation', operationId: id } });
        operation = applyPreviewServiceResult(result);
      } catch (error) {
        if (action === 'stop-service' || action === 'uninstall-service') {
          showToast('后台服务已断开，重新打开应用后即可核对状态；正在使用的 Kimi 不会被关闭。', 'ok');
          return;
        }
        if (Date.now() >= deadline) throw error;
      }
    }
    applyPreviewServiceResult({ operation });
    if (operation.phase === 'failed') {
      showToast('后台操作未完成，请前往「设置 → 诊断排障」查看详情。', 'error');
      return;
    }
    if (action === 'enable-login-service' || action === 'disable-login-service') {
      showToast(operation.loginStart ? '已开启开机自动启动，当前后台服务不受影响。' : '已关闭开机自动启动，当前对话与服务不会中断。', 'ok');
    } else if (action === 'register-service') {
      showToast('后台服务已注册完成（开机自启需另外手动开启）。', 'ok');
    } else {
      showToast('后台操作已完成并确认生效，正在使用的 Kimi 不会受影响。', 'ok');
    }
    try { await loadState({ silent: true, force: true }); } catch { /* ignore */ }
  } finally {
    if (trackedServiceOperation === id) trackedServiceOperation = '';
  }
}

async function previewServiceAction(action) {
  const result = await request('/api/service', { method: 'POST', body: { action } });
  const operation = applyPreviewServiceResult(result);
  if (action === 'restart-daemon') {
    showToast('后台服务正在重启，几秒后自动恢复连接（不会关闭你正在用的 Kimi）。', 'ok');
    const deadline = Date.now() + 15000;
    for (;;) {
      await new Promise((resolve) => setTimeout(resolve, 250));
      try {
        if (await loadState({ silent: true, force: true })) return;
      } catch { /* retry until healthy */ }
      if (Date.now() >= deadline) {
        showToast('后台服务未在预期时间内恢复，请前往「设置 → 诊断排障」查看；你的配置和历史用量均未丢失。', 'error');
        return;
      }
    }
  }
  if (operation?.id) {
    trackedServiceOperation = operation.id;
    await trackServiceOperation(operation.id, operation.action, operation);
    return;
  }
  showToast('后台服务状态已更新。', 'ok');
  await loadState({ silent: true, force: true });
}

const CONTEXT_PRESET_POLICIES = {
  inherit: { mode: 'inherit' },
  balanced: { mode: 'custom', triggerRatio: 0.75, reservedTokens: 16384 },
  early: { mode: 'custom', triggerRatio: 0.65, reservedTokens: 24576 },
};

let contextPolicySaving = false;

function currentContextPreset(data) {
  const policy = data?.context?.policy || data?.context || {};
  if (policy.mode !== 'custom') return 'inherit';
  const ratio = Number(policy.triggerRatio);
  if (Number.isFinite(ratio) && ratio <= 0.70) return 'early';
  return 'balanced';
}

function renderContextPolicy(data) {
  if (!dom.contextPresets) return;
  const active = currentContextPreset(data);
  if (dom.contextPresets.querySelectorAll) {
    dom.contextPresets.querySelectorAll('[data-context-preset]').forEach((btn) => {
      btn.setAttribute('aria-pressed', String(btn.dataset.contextPreset === active));
      btn.disabled = contextPolicySaving;
    });
  }
  if (dom.contextPolicyStatus) {
    const policy = data?.context?.policy || data?.context || {};
    const text = policy.mode === 'custom'
      ? `当前已启用自定义整理：窗口达 ${Math.round((Number(policy.triggerRatio) || 0.75) * 100)}% 时触发，预留 ${fmtK(Number(policy.reservedTokens) || 16384)}；新建会话生效。`
      : '当前跟随 Kimi 官方默认上下文整理策略。';
    setText(dom.contextPolicyStatus, text);
  }
}

async function saveContextPolicy(preset) {
  const policy = CONTEXT_PRESET_POLICIES[preset];
  if (!policy || contextPolicySaving) return;
  contextPolicySaving = true;
  renderContextPolicy(state.data);
  try {
    const res = await request('/api/context', { method: 'POST', body: { policy } });
    if (res?.context?.status === 'conflict') {
      showToast(reasonText(res.context.reason) || '当前 Kimi 配置文件暂不可写入，上下文策略未保存。', 'error');
      return;
    }
    if (res?.context && state.data) {
      state.data = { ...state.data, context: res.context };
    }
    showToast('长对话上下文策略已保存，新建会话生效。', 'ok');
  } catch (error) {
    showToast(error?.message || '上下文策略保存失败。', 'error');
  } finally {
    contextPolicySaving = false;
    renderContextPolicy(state.data);
  }
}

function resetRecentSignature() { recentSignature = ''; }

export {
  autoSyncOf,
  buildCompatDiagnosticFingerprint,
  cancelIntegrationModeConfirm,
  checkCompatUpdates,
  confirmIntegrationMode,
  copyCompatFingerprint,
  directImportComplete,
  directModeState,
  directRestartRequired,
  directRouteCleanupPending,
  directStaticHostsReady,
  dismissBanner,
  dismissQuickstartGuide,
  effectiveIntegrationMode,
  exportDiagnostics,
  hotpatchAction,
  isInFlight,
  isQuickstartDismissed,
  overviewState,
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
  renderOverviewStatus,
  renderPreviewLifecycle,
  renderShell,
  renderUpdates,
  renderWorkspaceSync,
  reopenQuickstartGuide,
  requestIntegrationModeConfirm,
  resetIntegrationModeSignature,
  resetRecentSignature,
  restartBannerState,
  runOverviewIssueAction,
  saveContextPolicy,
  savedIntegrationMode,
  syncNeedsImport,
  syncState,
  toggleQuickstartGuide,
  updateAction,
};
