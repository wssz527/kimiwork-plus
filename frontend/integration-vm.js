/* 单一权威集成状态视图模型（IntegrationViewModel）：
   收敛原分散在 app-overview.js 的 5 套接入/同步/直连/横幅/总览判断逻辑，
   保证总览页、模型页同步条、设置页模式区与顶部提醒横幅永远口径一致、零研发黑话。 */

import { directReasonText, displayModelId, reasonText } from './app-core.js';
import { fmtCount } from './ui-primitives.js';

function autoSyncOf(data) {
  const value = data?.integration?.autoSync;
  return value && typeof value === 'object' ? value : {};
}

function syncNeedsImport(data) {
  const info = data?.integration || {};
  if (info.imported !== true) return true;
  if (Array.isArray(info.missingModels) && info.missingModels.length) return true;
  if (Array.isArray(info.missingProviders) && info.missingProviders.length) return true;
  return false;
}

function nativeImportFeatureDisabled(value) {
  return value === 'native_import_feature-disabled' || value === 'native_import_feature_disabled';
}

function isAccountChangedReason(value) {
  return value === 'account_changed' || value === 'native_import_account_changed';
}

function nativeAccountSyncPending(data) {
  const info = data?.integration || {};
  return info.state === 'needs-native-import'
    && info.applied !== true
    && info.readback?.accountVerified === true
    && (isAccountChangedReason(info.reason) || isAccountChangedReason(info.nativeImport?.reason));
}

function endSentence(text) {
  return /[。！？!?]$/.test(text) ? text : text + '。';
}

function modelTakeoverRemoved(data) {
  const info = data?.integration || {};
  const op = data?.operation || {};
  const disconnected = (op.action === 'disconnect-models' && op.state === 'removed')
    || info.reason === 'disconnected';
  return disconnected && info.state === 'disabled' && info.imported !== true;
}

function savedIntegrationMode(data) {
  return data?.integrationMode === 'direct' ? 'direct' : 'gateway';
}

function effectiveIntegrationMode(data) {
  return data?.integration?.mode === 'direct' ? 'direct' : 'gateway';
}

function integrationModeLabel(mode) {
  return mode === 'direct' ? '直连模式' : '本机网关模式';
}

function directModeOf(data) {
  const direct = data?.integration?.direct;
  return direct && typeof direct === 'object' ? direct : null;
}

function directHasNoEligibleModels(data) {
  const direct = directModeOf(data);
  if (!direct || direct.supported === false) return false;
  const models = Array.isArray(data?.models) ? data.models : [];
  if (!models.length) return false;
  return Number(direct.eligibleCount ?? 0) === 0;
}

function directRouteCleanupPending(data) {
  return Boolean(data?.integration?.directRouteCleanupPending === true
    || data?.integration?.nativeImport?.reason === 'native_import_direct_cleanup_failed');
}

function nativeRestartReceipt(data) {
  const info = data?.integration || {};
  return Boolean(info.restartRequired === true
    || info.nativeImport?.restartRequired === true
    || info.nativeImport?.state === 'requires-restart'
    || info.autoSync?.state === 'requires_restart');
}

function directImportComplete(data) {
  const info = data?.integration || {};
  if (savedIntegrationMode(data) !== 'direct') return false;
  const direct = directModeOf(data);
  if (direct?.supported === false || directHasNoEligibleModels(data)) return false;
  if (info.mode !== 'direct' || info.applied !== true || info.imported !== true) return false;
  if (info.state !== 'ready' && info.state !== 'synced') return false;
  if (Array.isArray(info.missingModels) && info.missingModels.length) return false;
  if (Array.isArray(info.missingProviders) && info.missingProviders.length) return false;
  if (info.autoSync?.pending === true || info.autoSync?.state === 'syncing' || info.autoSync?.state === 'scheduled') {
    return false;
  }
  return true;
}

function directRestartRequired(data) {
  if (savedIntegrationMode(data) !== 'direct') return false;
  const direct = directModeOf(data);
  if (direct?.supported === false || directHasNoEligibleModels(data)) return false;
  if (nativeRestartReceipt(data)) return true;
  if (directImportComplete(data) && !directStaticHostsReady(data)) return true;
  return false;
}

function directStaticHostsReady(data) {
  const hosts = directModeOf(data)?.hosts;
  if (!hosts || typeof hosts !== 'object') return false;
  return hosts.state === 'configured' || hosts.state === 'not-needed';
}

function integrationModeTransition(data) {
  const saved = savedIntegrationMode(data);
  const effective = effectiveIntegrationMode(data);
  const label = integrationModeLabel(saved);
  if (saved === effective && !directRouteCleanupPending(data)) return '';
  if (saved === 'direct') {
    if (directRouteCleanupPending(data)) {
      return '新配置已生效，但旧服务商配置尚未清理完成；请点「重新同步模型」完成收尾。';
    }
    return '已保存为' + label + '，正在等待同步到 Kimi Work；完成前先不要关闭后台服务。';
  }
  return '已保存为' + label + '，正在等待同步到 Kimi Work。';
}

function integrationModeSyncText(data) {
  const saved = savedIntegrationMode(data);
  const effective = effectiveIntegrationMode(data);
  const cleanupPending = directRouteCleanupPending(data);
  if (saved === 'direct') {
    const direct = directModeOf(data);
    if (direct?.supported === false) {
      return '当前 Kimi 版本较旧，不支持直连模式（需 3.2.28 及以上）。请升级 Kimi，或改用「本机网关模式（推荐）」。';
    }
    if (directRestartRequired(data)) {
      return '直连配置已写入，请正常退出并重启一次 Kimi Work 使新配置生效。';
    }
    if (cleanupPending) {
      return '直连配置已生效，但旧配置尚未清理完成。请点「重新同步模型」完成收尾，完成前请保持后台服务运行。';
    }
    if (saved !== effective || !directImportComplete(data)) {
      return '已保存为直连模式，同步完成后才会正式切换。';
    }
    return '已生效（直连模式），聊天请求将直接发往服务商。';
  }
  if (cleanupPending) {
    return '网关配置已生效，但旧直连配置尚未清理完成。请点「重新同步模型」完成收尾。';
  }
  if (nativeRestartReceipt(data)) {
    return '本机网关配置已写入，请重启一次 Kimi Work 刷新模型菜单。';
  }
  if (saved !== effective) {
    return '已保存为本机网关模式，同步完成后才会正式切换。';
  }
  return '';
}

function directModeState(data) {
  if (savedIntegrationMode(data) !== 'direct') return null;
  const info = data?.integration || {};
  const direct = directModeOf(data);
  const reason = direct?.reason || info.reason || '';
  const checking = data?.compatibility?.status === 'checking' && direct?.supported !== true;
  if (!checking && direct?.supported === false) {
    return {
      code: 'unsupported', tone: 'bad', word: '当前 Kimi 版本不支持直连',
      note: directReasonText(reason)
        || '当前 Kimi 版本不支持直连模式（需 3.2.28 及以上）。请升级 Kimi，或前往「设置」切换为本机网关模式。',
    };
  }
  if (directHasNoEligibleModels(data)) {
    const skippedList = Array.isArray(direct?.skippedModels) ? direct.skippedModels
      : (Array.isArray(direct?.skipped) ? direct.skipped : []);
    const skipped = skippedList.length;
    return {
      code: 'empty', tone: 'warn', word: '没有可用于直连的模型',
      note: (skipped ? '当前 ' + fmtCount(skipped) + ' 个模型均不满足直连条件' : '当前没有满足直连条件的模型')
        + '（例如未开启工具调用、缺少 API Key 或协议不支持）。请去「模型」页补齐，或前往「设置」切回本机网关模式。',
    };
  }
  if (directRestartRequired(data)) {
    const hosts = direct?.hosts;
    const hostPending = hosts && hosts.state !== 'configured' && hosts.state !== 'not-needed';
    return {
      code: 'restart', tone: 'warn', word: '需要重启 Kimi 生效',
      note: hostPending
        ? '直连配置已写入，但系统域名规则尚未就绪。请正常退出并重启 Kimi，或点「重新同步模型」完成配置。'
        : '直连配置已写入，正常退出并重启一次 Kimi Work 后即可使用。',
    };
  }
  if (directRouteCleanupPending(data)) {
    return {
      code: 'pending', tone: 'warn', word: '切换收尾未完成',
      note: '直连配置已生效，但旧配置尚未清理干净。请点「重新同步模型」完成收尾，完成前先不要退出后台服务。',
    };
  }
  if (directImportComplete(data)) {
    const count = Number(direct?.eligibleCount || (Array.isArray(data?.models) ? data.models.length : 0));
    return {
      code: 'synced', tone: 'ok', word: '已生效（直连模式）',
      note: count
        ? '已同步 ' + fmtCount(count) + ' 个直连模型到 Kimi Work，对话请求将直接发往服务商。'
        : '已同步直连配置到 Kimi Work。',
    };
  }
  return null;
}

function syncState(data) {
  if (!data || !data.integration) {
    return { code: 'loading', tone: 'neutral', word: '读取中', note: '正在检查与 Kimi 的连接状态…' };
  }
  const info = data.integration;
  const models = Array.isArray(data.models) ? data.models : [];
  const auto = autoSyncOf(data);
  const directSaved = savedIntegrationMode(data) === 'direct';

  if (data?.compatibility?.guards?.modelSyncWriteBlocked === true) {
    if (modelTakeoverRemoved(data)) {
      return {
        code: 'restored', tone: 'warn', word: '已断开，暂不可重新同步',
        note: '已断开与 Kimi 的连接，你在本软件保存的服务商和模型仍保留。因当前 Kimi 版本兼容异常，暂不可重新同步，请先在「设置」检查兼容更新。',
      };
    }
    return {
      code: 'blocked', tone: 'bad', word: '已暂停同步',
      note: '检测到当前 Kimi 版本与模型接口变化，已暂停写入以保护你的配置。请先检查兼容更新。',
    };
  }

  if (modelTakeoverRemoved(data)) {
    return {
      code: 'restored', tone: 'neutral', word: '已断开，可重新同步',
      note: '已恢复 Kimi 的原始状态；你在本软件保存的服务商和模型仍保留，随时可点击「重新同步模型」恢复使用。',
    };
  }

  const reasons = [
    info.stage, info.reason, info.nativeImport?.reason, info.onboarding?.reason, info.desktop?.reason,
    info.onboarding?.state, info.onboarding?.stage, info.state,
  ].filter(Boolean);
  const has = (...keys) => keys.some((key) => reasons.includes(key));

  if (info.appInstalled === false || has('kimi_app_missing', 'not_installed', 'application_not_found', 'kimi_application_missing')) {
    return {
      code: 'missing', tone: 'bad', word: '未找到 Kimi',
      note: '本机还没有安装官方 Kimi 桌面版。请先安装官方 Kimi，再回到这里一键连接。',
    };
  }

  if (directSaved) {
    const directVerdict = directModeState(data);
    if (directVerdict) return directVerdict;
  }

  const preparation = info.preparation || {};
  if (preparation.state === 'preparing') {
    return { code: 'authorizing', tone: 'warn', word: '等待系统授权', note: '正在准备首次连接，请在弹出的系统窗口中完成授权。' };
  }
  if (preparation.state === 'cancelled') {
    return { code: 'authorization', tone: 'warn', word: '需要系统授权', note: '上次系统授权已取消。点击「启动 Kimi Work」或「重新同步模型」即可继续，不会反复弹窗。' };
  }
  if (preparation.state === 'failed' || preparation.state === 'interrupted') {
    return { code: 'authorization', tone: 'bad', word: '连接准备未完成', note: '连接环境准备中断。检查系统授权后可重试，已保存的服务商配置不受影响。' };
  }

  if (info.desktop?.state === 'needs_user_close') {
    return {
      code: 'manual-exit', tone: 'warn', word: '重启 Kimi 使配置生效',
      note: '点击「重启并连接 Kimi」即可安全退出并重开 Kimi，原有登录和历史对话都会保留。',
    };
  }

  if (nativeAccountSyncPending(data)) {
    return {
      code: 'account-sync', tone: 'warn', word: '账号已切换，待同步模型',
      note: '检测到当前已登录新的 Kimi 账号。点击「同步模型到 Kimi」即可把你的第三方模型带入新账号。',
    };
  }

  if (nativeImportFeatureDisabled(info.reason) || nativeImportFeatureDisabled(info.nativeImport?.reason)) {
    return {
      code: 'feature-disabled', tone: 'warn', word: '自定义模型入口未开启',
      note: 'Kimi 的自定义模型入口尚未准备就绪。点击「重新同步模型」即可自动开启并完成同步。',
    };
  }

  if (auto.state === 'syncing' || has('importing')) {
    return { code: 'importing', tone: 'warn', word: '正在同步模型', note: '正在把你的第三方模型同步到 Kimi Work，请稍候…' };
  }

  if (directRouteCleanupPending(data)) {
    return {
      code: 'pending', tone: 'warn', word: '切换收尾未完成',
      note: '新配置已生效，但旧服务商配置尚未清理干净。请点「重新同步模型」完成收尾，完成前先不要退出后台服务。',
    };
  }

  if (has('synchronized') || (info.state === 'ready' && info.imported === true && !syncNeedsImport(data))) {
    return {
      code: 'synced', tone: 'ok', word: '已同步生效',
      note: models.length
        ? '已同步 ' + fmtCount(models.length) + ' 个模型到 Kimi Work，可在聊天窗口顶部模型下拉框自由切换。'
        : '已与 Kimi Work 保持同步。',
    };
  }

  if (has('imported') || (info.stage === undefined && info.imported === true)) {
    return {
      code: 'imported', tone: 'warn', word: '已写入，正在确认生效',
      note: '模型配置已写入 Kimi Work，后台正在自动确认生效。',
    };
  }

  if (has('requires-restart') || nativeRestartReceipt(data)) {
    return {
      code: 'restart', tone: 'warn', word: '等待 Kimi 重启',
      note: '模型配置已更新，正常重启一次 Kimi Work 后就会出现在模型菜单里。',
    };
  }

  if (has('login') || info.state === 'needs-login') {
    return {
      code: 'login', tone: 'warn', word: '需要登录 Kimi',
      note: '请先在 Kimi Work 窗口完成账号登录，再点击「打开 / 启动 Kimi」继续同步。',
    };
  }

  if (has('waiting-kimi', 'launch', 'apply')) {
    return {
      code: 'busy', tone: 'warn', word: '等待 Kimi 就绪',
      note: '后台正在等待 Kimi Work 准备就绪，不会打断正在进行的对话。',
    };
  }

  if (has('paused', 'cancelled', 'disabled')) {
    return {
      code: 'authorization', tone: 'warn', word: '自动连接已暂停',
      note: '自动连接已暂停。点击「打开 / 启动 Kimi」或「重新同步模型」即可恢复，不会反复弹窗打扰。',
    };
  }

  const busyReason = has('native_bridge_busy', 'waiting-idle') || info.desktop?.state === 'waiting-idle'
    || info.desktop?.state === 'waiting-quit' || info.state === 'pending';
  if (busyReason) {
    return {
      code: 'busy', tone: 'warn', word: '等待 Kimi 空闲',
      note: 'Kimi Work 正在处理任务，空闲后会自动完成同步，不会打断当前对话。',
    };
  }

  if (info.state === 'conflict') {
    return {
      code: 'conflict', tone: 'bad', word: '配置冲突',
      note: '检测到 Kimi 中已有其他自定义模型来源，已暂停自动写入以免覆盖。请核对后重试。',
    };
  }

  if (!models.length || has('models')) {
    return {
      code: 'empty', tone: 'neutral', word: '等待添加模型',
      note: '还没有添加第三方模型。先去「模型」页选一家服务商并勾选模型，就会自动同步到 Kimi。',
    };
  }

  return {
    code: 'pending', tone: 'neutral', word: '已保存，待同步',
    note: '模型已保存，点击「打开 / 启动 Kimi」即可同步并在 Kimi Work 中使用。',
  };
}

function restartBannerState(data, { credentialPending = false } = {}) {
  const auto = autoSyncOf(data);
  const models = Array.isArray(data?.models) ? data.models : [];
  const running = data?.kimiProcess?.running === true;
  const managed = data?.integration?.desktop?.managed === true;
  const restartMoot = modelTakeoverRemoved(data) || data?.compatibility?.guards?.modelSyncWriteBlocked === true;
  const direct = savedIntegrationMode(data) === 'direct';
  const directLimited = direct && (directModeOf(data)?.supported === false || directHasNoEligibleModels(data));

  if (!restartMoot && !directLimited) {
    const pendingWork = auto.pending === true || syncNeedsImport(data);
    const waitingUnmanaged = auto.state === 'waiting_unmanaged'
      || (running && !managed && models.length > 0 && pendingWork);
    if (waitingUnmanaged) {
      const takeover = data?.integration?.autoTakeover || {};
      let text = '检测到你是从桌面直接打开的 Kimi，尚未连接 KimiWork +。点一下「重启并连接 Kimi」即可让自定义模型生效。';
      if (data?.autoTakeover === true && takeover.state === 'taking_over') {
        text = '正在自动平滑重启并重新连接 Kimi Work…';
      } else if (data?.autoTakeover === true && takeover.state === 'waiting_idle') {
        text = '检测到从桌面直接打开的 Kimi 正在处理对话，空闲后将自动平滑重连；也可以立即手动重启。';
      }
      return {
        action: 'restart-kimi',
        label: '重启并连接 Kimi',
        text,
      };
    }

    const unadopted = running && managed && data?.integration?.applied === true
      && data?.integration?.adopted !== true
      && !['idle', 'scheduled', 'syncing', 'deferred_offline', 'waiting_unmanaged', 'failed', 'waiting_login'].includes(auto.state || '');
    const needRestart = direct
      ? directRestartRequired(data)
      : (auto.state === 'requires_restart' || unadopted || (nativeRestartReceipt(data) && auto.state !== 'failed' && auto.state !== 'waiting_login'));
    if (needRestart) {
      return {
        action: 'restart-kimi',
        label: '立即重启 Kimi 生效',
        text: '新的模型配置已写入，重启一次 Kimi Work 后即可在聊天窗口选用。',
      };
    }
  }

  const credState = data?.connections?.apply?.state;
  const credBlocked = Boolean(credentialPending)
    || ['authorization_required', 'authorization_cancelled', 'authorization_denied', 'keychain_locked']
      .includes(credState)
    || (Array.isArray(data?.connections?.saved) && data.connections.saved.some((row) => row && [
      'credential_authorization_required', 'credential_authorization_cancelled',
      'credential_authorization_denied', 'credential_keychain_locked',
    ].includes(row.credentialError)));
  if (credBlocked) {
    return {
      action: 'models',
      label: '前往模型页处理',
      text: '部分已保存的服务商 API Key 需要系统授权迁移。请前往「模型」页点「授权并迁移旧密钥」（弹窗选择「始终允许」即可一次完成）。',
    };
  }
  return null;
}

function overviewState(data) {
  const base = { launch: 'launch-kimi', launchLabel: '启动 Kimi Work' };
  if (!data) return { code: 'loading', tone: 'neutral', word: '读取中', note: '正在检查运行状态…', ...base };

  const auto = autoSyncOf(data);
  const models = Array.isArray(data.models) ? data.models : [];
  const running = data?.kimiProcess?.running === true;
  const managed = data?.integration?.desktop?.managed === true;
  const direct = savedIntegrationMode(data) === 'direct';
  const info = data?.integration || {};
  const synced = syncState(data);
  const banner = restartBannerState(data);

  if (synced.code === 'missing') {
    return {
      code: 'missing', tone: 'bad', word: '未找到官方 Kimi',
      note: '请先安装官方 Kimi 桌面版，安装完成后刷新页面即可连接。',
      launch: 'open-connection', launchLabel: '查看安装说明',
    };
  }
  if (synced.code === 'blocked') {
    return {
      code: 'blocked', tone: 'bad', word: '当前版本兼容受限',
      note: '已暂停模型写入以免损坏配置，本机网关和其他功能正常。请先在「设置」检查兼容更新。',
      launch: 'open-connection', launchLabel: '查看兼容状态',
    };
  }
  if (synced.code === 'restored') {
    return {
      code: 'restored', tone: 'neutral', word: '已断开 Kimi 连接',
      note: '已恢复 Kimi 的原始状态，你的服务商和模型仍保存在本软件中。随时可重新连接。',
      launch: 'connect-kimi', launchLabel: '重新连接 Kimi',
    };
  }
  if (!models.length) {
    return {
      code: 'empty', tone: 'neutral', word: '尚未添加模型',
      note: '只需 1 分钟：去「模型」页选一家 AI 服务商、填入 API Key 并勾选模型，就能在 Kimi Work 里直接使用。',
      launch: 'open-models', launchLabel: '去添加服务商与模型',
    };
  }
  if (direct && (synced.code === 'unsupported' || synced.code === 'empty')) {
    return {
      code: synced.code, tone: synced.tone, word: synced.word, note: synced.note,
      launch: synced.code === 'unsupported' ? 'open-connection' : 'open-models',
      launchLabel: synced.code === 'unsupported' ? '切换为本机网关模式' : '去检查模型设置',
    };
  }
  if (banner && banner.action === 'restart-kimi') {
    return {
      code: 'restart', tone: 'warn', word: '需要重启 Kimi 生效',
      note: banner.text,
      launch: 'restart-kimi', launchLabel: banner.label,
    };
  }
  if (synced.code === 'account-sync') {
    return {
      code: 'account-sync', tone: 'warn', word: synced.word, note: synced.note,
      launch: 'connect-kimi', launchLabel: '同步模型到当前账号',
    };
  }
  if (synced.code === 'feature-disabled') {
    return {
      code: 'feature-disabled', tone: 'warn', word: synced.word, note: synced.note,
      launch: 'connect-kimi', launchLabel: '重新同步模型',
    };
  }
  if (synced.code === 'login') {
    return {
      code: 'login', tone: 'warn', word: '请先登录 Kimi',
      note: synced.note,
      launch: running ? 'open-work' : 'launch-kimi',
      launchLabel: running ? '打开 Kimi 登录' : '启动 Kimi 登录',
    };
  }
  if (synced.code === 'importing' || auto.state === 'syncing') {
    return {
      code: 'syncing', tone: 'warn', word: '正在同步模型…',
      note: '正在把你的最新模型列表同步到 Kimi Work，完成后即可选用。',
      launch: running ? 'open-work' : 'launch-kimi',
      launchLabel: running ? '打开 Kimi Work' : '启动 Kimi Work',
    };
  }
  if (auto.state === 'failed') {
    const why = reasonText(auto.reason || info.reason);
    return {
      code: 'attention', tone: 'bad', word: '模型同步未完成',
      note: (why ? endSentence(why) + ' ' : '') + '可以点击「重新同步模型」再试一次。',
      launch: 'connect-kimi', launchLabel: '重新同步模型',
    };
  }
  if (data?.kimiK3State === 'provider_mismatch') {
    return {
      code: 'repair', tone: 'warn', word: '需要修复原对话切换',
      note: '模型已导入，但当前从下拉框切换模型可能会新建空白对话。点一下「重新同步修复」即可恢复原对话内直接切换。',
      launch: 'connect-kimi', launchLabel: '重新同步修复',
    };
  }
  if (auto.state === 'deferred_offline' || (!running && !direct && syncNeedsImport(data))) {
    return {
      code: 'deferred', tone: 'neutral', word: '已保存，打开 Kimi 时自动同步',
      note: '你的第三方模型已保存，启动 Kimi Work 后会自动完成同步，无需手动点同步。',
      ...base,
    };
  }
  if (synced.code === 'synced') {
    return {
      code: 'ready', tone: 'ok',
      word: running && managed ? '已连接，可直接使用' : '已准备就绪',
      note: running && managed
        ? '已同步 ' + fmtCount(models.length) + ' 个第三方模型，现在可以在 Kimi Work 顶部模型选择器自由切换。'
        : '已准备好 ' + fmtCount(models.length) + ' 个第三方模型，点击按钮打开 Kimi Work 即可开始使用。',
      launch: running ? 'open-work' : 'launch-kimi',
      launchLabel: running ? '打开 Kimi Work' : '启动 Kimi Work',
    };
  }
  if (synced.code === 'busy' || synced.code === 'imported') {
    return {
      code: synced.code, tone: 'warn', word: synced.word, note: synced.note,
      launch: running ? 'open-work' : 'launch-kimi',
      launchLabel: running ? '打开 Kimi Work' : '启动 Kimi Work',
    };
  }
  return {
    code: synced.code || 'pending', tone: synced.tone || 'neutral',
    word: synced.word || '等待连接 Kimi',
    note: synced.note || '点击启动 Kimi Work，后台会自动同步你的第三方模型。',
    launch: running ? 'open-work' : 'launch-kimi',
    launchLabel: running ? '打开 Kimi Work' : '启动 Kimi Work',
  };
}

function nativeConnectionText(data) {
  if (!data) return '正在检查 Kimi Work 连接状态…';
  if (modelTakeoverRemoved(data)) {
    return '已断开与 Kimi 的连接并恢复默认。你的服务商配置和模型仍保存在本软件中，随时可以点击「重新同步模型」再次连接。';
  }
  const modeSync = integrationModeSyncText(data);
  const synced = syncState(data);
  const running = data?.kimiProcess?.running === true;
  const managed = data?.integration?.desktop?.managed === true;
  if (synced.code === 'missing') return synced.note;
  if (synced.code === 'blocked') return synced.note;
  if (synced.code === 'synced') {
    const base = running && managed
      ? 'Kimi Work 正在运行且已连接 KimiWork +，可在聊天框自由切换第三方模型。'
      : '模型已同步完成。下次从这里启动 Kimi Work 即可直接使用。';
    return modeSync && savedIntegrationMode(data) === 'direct' ? modeSync : base;
  }
  if (modeSync) return modeSync;
  return synced.note;
}

/* 计算总览页「需要关注」卡片：统一处理网关停止（修正 B3 跳转到排障重启按钮）、兼容异常、授权迁移、同步阻塞与最近请求失败。 */
function computeOverviewIssue(data, { apply = null, requestErrorText = null } = {}) {
  const gw = (data && data.gateway) || {};
  const directMode = savedIntegrationMode(data) === 'direct';
  const directVerdict = directMode ? directModeState(data) : null;
  const directReady = directMode && directImportComplete(data) && directStaticHostsReady(data);
  const directUnsupported = directVerdict?.code === 'unsupported';

  /* B3 修复：跳转到「设置 → 诊断排障」并定位聚焦 #daemon-restart，而非更新页！ */
  if (gw.state !== 'running' && !directReady && !directUnsupported) {
    return {
      tone: 'bad',
      title: '后台服务当前已停止',
      note: '自定义模型和用量统计暂时无法使用，点击前往设置页重启后台服务即可恢复。',
      actionLabel: '去重启后台服务',
      action: { type: 'section', view: 'maintenance', section: 'service-troubleshoot', focusId: 'daemon-restart' },
    };
  }

  const compat = data && data.compatibility;
  if (compat && compat.status === 'degraded') {
    return {
      tone: 'bad',
      title: compat.summary || 'Kimi 新版本兼容需要更新',
      note: '为保护你的配置已暂停受影响功能的写入，其他功能照常运行。建议先检查兼容更新，或复制诊断信息反馈。',
      actionLabel: '检查兼容更新',
      action: { type: 'compat-check-updates' },
      secondaryActionLabel: '复制诊断信息',
      secondaryAction: { type: 'copy-compat-fingerprint' },
    };
  }

  if (apply && apply.credential === true) {
    return {
      tone: apply.tone || 'warn',
      title: apply.word,
      note: apply.note,
      actionLabel: '前往授权迁移',
      action: { type: 'section', view: 'models', section: 'restart-panel' },
    };
  }

  if (apply && ['应用失败', '应用已超时', '等待应用', '自动应用不可用'].includes(apply.word)) {
    return {
      tone: apply.tone || 'warn',
      title: apply.word,
      note: apply.note,
      actionLabel: '查看服务商状态',
      action: { type: 'section', view: 'models', section: 'restart-panel' },
    };
  }

  const verdict = syncState(data);
  if (verdict.code === 'missing') {
    return {
      tone: 'bad',
      title: '未找到官方 Kimi',
      note: verdict.note,
      actionLabel: '查看连接说明',
      action: { type: 'section', view: 'maintenance', section: 'native-panel' },
    };
  }
  if (verdict.code === 'unsupported' || verdict.code === 'blocked') {
    return {
      tone: verdict.tone || 'warn',
      title: verdict.word,
      note: verdict.note,
      actionLabel: '前往设置切换模式',
      action: { type: 'section', view: 'maintenance', section: 'native-panel' },
    };
  }
  if (verdict.code === 'manual-exit' || verdict.code === 'restart') {
    return {
      tone: verdict.tone || 'warn',
      title: verdict.word,
      note: verdict.note,
      actionLabel: '重启 Kimi 生效',
      action: { type: 'action', action: 'restart-kimi' },
    };
  }
  if (data?.kimiK3State === 'provider_mismatch') {
    return {
      tone: 'warn',
      title: '需要修复原对话切换',
      note: '模型已导入，但当前切换模型可能会新建空白对话。点一下即可自动修复。',
      actionLabel: '重新同步修复',
      action: { type: 'action', action: 'connect-kimi' },
    };
  }
  if (['conflict', 'feature-disabled', 'account-sync', 'authorization'].includes(verdict.code)) {
    return {
      tone: verdict.tone || 'warn',
      title: verdict.word,
      note: verdict.note,
      actionLabel: '一键恢复连接',
      action: { type: 'action', action: 'recover-integration' },
    };
  }

  const recent = Array.isArray(data?.metrics?.recent) ? data.metrics.recent : [];
  const failed = recent.find((row) => row && ((typeof row.status === 'number' && row.status >= 400) || row.error || row.failure?.reason));
  if (failed) {
    const modelName = displayModelId((failed.upstreamModelId || failed.model) || '模型');
    const detail = (typeof requestErrorText === 'function' ? requestErrorText(failed) : '')
      || '请求未完成，请检查服务商配置或稍后重试。';
    const budgetHit = failed.error === 'budget_limit_reached' || failed.failure?.reason === 'budget_limit_reached';
    return {
      tone: 'bad',
      title: '最近一次模型请求失败',
      note: modelName + '：' + detail,
      actionLabel: budgetHit ? '查看费用上限' : '检查服务商与模型',
      action: budgetHit ? { type: 'budget' } : { type: 'view', view: 'models' },
    };
  }

  return {
    tone: 'ok',
    title: '一切运行正常',
    note: '服务商连接与最近对话均未发现异常。',
    actionLabel: '',
    action: null,
  };
}

/* 统一权威入口：一次计算返回总览、模型同步条、设置模式区、横幅与排障所需全部派生视图模型。 */
function resolveIntegrationViewModel(data, deps = {}) {
  const sync = syncState(data);
  const overview = overviewState(data);
  const banner = restartBannerState(data);
  const issue = computeOverviewIssue(data, deps);
  const mode = savedIntegrationMode(data);
  const effectiveMode = effectiveIntegrationMode(data);
  return {
    phase: overview.code,
    tone: overview.tone,
    headline: overview.word,
    summary: overview.note,
    primaryAction: { label: overview.launchLabel, action: overview.launch },
    syncStatus: sync,
    modeStatus: {
      saved: mode,
      effective: effectiveMode,
      label: integrationModeLabel(mode),
      transition: integrationModeTransition(data),
      syncText: integrationModeSyncText(data),
      connectionText: nativeConnectionText(data),
    },
    banner,
    issue,
    diagnostics: {
      officialVersion: data?.compatibility?.officialVersion || '',
      compatStatus: data?.compatibility?.status || 'checking',
      integrationState: data?.integration?.state || '',
      integrationReason: data?.integration?.reason || '',
    },
  };
}

export {
  autoSyncOf,
  computeOverviewIssue,
  directHasNoEligibleModels,
  directImportComplete,
  directModeOf,
  directModeState,
  directRestartRequired,
  directRouteCleanupPending,
  directStaticHostsReady,
  effectiveIntegrationMode,
  endSentence,
  integrationModeLabel,
  integrationModeSyncText,
  integrationModeTransition,
  isAccountChangedReason,
  modelTakeoverRemoved,
  nativeAccountSyncPending,
  nativeConnectionText,
  nativeImportFeatureDisabled,
  nativeRestartReceipt,
  overviewState,
  resolveIntegrationViewModel,
  restartBannerState,
  savedIntegrationMode,
  syncNeedsImport,
  syncState,
};
