/* 单一权威集成状态视图模型（IntegrationViewModel）：
   收敛原分散在 app-overview.js 的 5 套接入/同步/直连/横幅/总览判断逻辑，
   严格对齐后端真实 JSON 契约（data.directMode / data.setup.dns / integration.nativeImport 等），
   保证总览页、模型页同步条、设置页模式区与顶部提醒横幅永远口径一致、零研发黑话。 */

import { directReasonText, displayModelId, reasonText } from './app-core.js';
import { fmtCount } from './ui-primitives.js';

function isInFlight(op) {
  return Boolean(op && op.state === 'running');
}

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
  if (data?.operation?.action === 'disconnect-models'
    && data.operation.state === 'removed' && data?.integration?.imported !== true) return true;
  return data?.integration?.autoSync?.reason === 'disconnected' && data?.integration?.imported !== true;
}

function savedIntegrationMode(data) {
  return data?.integrationMode === 'direct' ? 'direct' : 'gateway';
}

function effectiveIntegrationMode(data) {
  return data?.integration?.mode === 'direct' ? 'direct' : 'gateway';
}

function integrationModeLabel(mode) {
  return mode === 'direct' ? '零网关直连模式' : '本机网关模式';
}

function directModeOf(data) {
  const direct = data?.directMode;
  return direct && typeof direct === 'object' ? direct : null;
}

function directHasNoEligibleModels(data) {
  const direct = directModeOf(data);
  if (!direct) return false;
  if (Array.isArray(direct.eligibleModelIds)) {
    return direct.eligibleModelIds.every((id) => typeof id !== 'string' || !id);
  }
  return direct.eligibleModels !== undefined && Number(direct.eligibleModels) === 0;
}

function directRouteCleanupPending(data) {
  if (directModeOf(data)?.routeCleanupPending === true) return true;
  const receipt = data?.integration?.nativeImport;
  return receipt?.routeCleanupPending === true || receipt?.reason === 'route_cleanup_pending';
}

function nativeRestartReceipt(data) {
  const info = data?.integration || {};
  if (savedIntegrationMode(data) !== 'direct' && info.applied === true && info.desktop?.managed === false) return false;
  const receipt = info.nativeImport || {};
  return receipt.requiresRestart === true || receipt.restartDeferred === true || receipt.state === 'requires-restart';
}

function directImportComplete(data) {
  const info = data?.integration || {};
  if (info.mode !== 'direct') return false;
  if (info.state !== 'ready' || info.applied !== true) return false;
  const aliases = info.aliases && typeof info.aliases === 'object' ? info.aliases : {};
  const hasAlias = (id) => Object.prototype.hasOwnProperty.call(aliases, id);
  const direct = directModeOf(data);
  if (Array.isArray(direct?.eligibleModelIds)) {
    const ids = direct.eligibleModelIds.filter((id) => typeof id === 'string' && id);
    return ids.length > 0 && ids.every(hasAlias);
  }
  const readbackAliases = info.readback?.modelAliases;
  if (readbackAliases && typeof readbackAliases === 'object') {
    const recorded = Object.keys(readbackAliases)
      .filter((id) => typeof readbackAliases[id] === 'string' && readbackAliases[id]);
    return recorded.length > 0 && recorded.every(hasAlias);
  }
  return info.adopted === true;
}

function directRestartRequired(data) {
  const info = data?.integration || {};
  if (directImportComplete(data)) return info.desktop?.managed === true && info.adopted !== true;
  return nativeRestartReceipt(data);
}

function directStaticHostsReady(data) {
  const direct = directModeOf(data);
  if (direct) return direct.staticHostsReady === true;
  return data?.setup?.dns?.state === 'hosts';
}

function integrationModeTransition(data) {
  const saved = savedIntegrationMode(data);
  const effective = effectiveIntegrationMode(data);
  if (saved === effective) return '';
  const current = modelTakeoverRemoved(data) ? '当前已断开连接'
    : data?.integration?.applied === false || data?.integration?.state === 'unchecked' ? '当前生效模式待确认'
      : '当前仍为' + integrationModeLabel(effective);
  return '已保存为' + integrationModeLabel(saved) + ' · ' + current;
}

function integrationModeSyncText(data) {
  const auto = data?.integration?.autoSync;
  const direct = savedIntegrationMode(data) === 'direct';
  if (modelTakeoverRemoved(data)) return '当前已断开与 Kimi 的模型连接，可在高级排障中重新同步恢复。';
  if (data?.compatibility?.guards?.modelSyncWriteBlocked === true) return '兼容性检查已暂停同步，请查看连接状态。';
  if (direct && data?.directMode?.supported === false && data?.compatibility?.status !== 'checking') {
    return '当前官方 Kimi 版本不支持零网关直连，请升级 Kimi 或切回本机网关模式。';
  }
  if (auto?.state === 'requires_restart' || (direct ? directRestartRequired(data) : nativeRestartReceipt(data))) {
    return '请按提示正常重启 Kimi 使配置生效。';
  }
  if (directRouteCleanupPending(data)) return '切换收尾未完成，旧服务商来源尚未清理。请在高级排障重试清理并同步。';
  if (Array.isArray(data?.models) && !data.models.length) return '添加模型后会自动同步。';
  switch (auto?.state) {
    case 'synced': return integrationModeTransition(data) ? '等待后台自动同步。' : '已同步到 Kimi Work。';
    case 'syncing': return '后台正在自动同步。';
    case 'waiting_login': return '等待登录 Kimi 后自动同步。';
    case 'deferred_offline': return '等待打开 Kimi 后自动同步。';
    case 'waiting_unmanaged': return '需按提示重启并连接 Kimi 后同步。';
    case 'failed': return auto.reason === 'direct_prepare_required'
      ? '首次写入静态 hosts 需要系统授权，请在高级排障重新同步。'
      : '后台自动同步未完成，请查看连接状态。';
    default: return '等待后台自动同步。';
  }
}

function directModeState(data) {
  if (savedIntegrationMode(data) !== 'direct') return null;
  const info = data?.integration || {};
  const direct = directModeOf(data);
  if (data?.compatibility?.status === 'checking' && direct?.supported !== true) {
    return {
      code: 'checking', tone: 'neutral', word: '正在检查官方 Kimi 兼容性…',
      note: '正在检查官方 Kimi 版本与直连支持，稍候自动刷新。',
    };
  }
  if (direct?.supported === false) {
    return {
      code: 'unsupported', tone: 'bad', word: '当前官方 Kimi 不支持直连',
      note: '零网关直连需要官方 Kimi 3.2.28 及以上版本。请升级官方 Kimi，或在下方改用本机网关模式。',
    };
  }
  const synced = directImportComplete(data);
  if (direct && directHasNoEligibleModels(data)) {
    return {
      code: 'pending', tone: 'warn', word: '没有可直连的模型',
      note: '直连仅导入已开启工具调用、已绑定服务商并填好 API Key 的模型。请在「模型」页补齐，保存后会自动同步。',
    };
  }
  if (directRestartRequired(data)) {
    return {
      code: 'restart', tone: 'warn', word: '需要重启 Kimi',
      note: '直连配置已写入，正常重启 Kimi 后完成应用；在此之前请保留后台服务。',
    };
  }
  if (directRouteCleanupPending(data)) {
    return {
      code: 'pending', tone: 'warn', word: '切换收尾未完成',
      note: '新的直连配置已写入并确认，旧的服务商来源仍保留着；请点「重新同步模型目录」重试清理。在此之前不要退出后台服务，也不要当作旧路由已清理。',
    };
  }
  if (!synced) {
    if (info.desktop?.state === 'needs_user_close' || (data?.kimiProcess?.running === true && info.desktop?.managed === false)) {
      return {
        code: 'manual-exit', tone: 'warn', word: '需从 KimiWork + 重启一次 Kimi',
        note: '当前 Kimi 是直接从桌面打开的，写入直连配置前请先点击「正常退出并重启 Kimi」，重新打开后后台会自动同步。',
      };
    }
    return {
      code: 'pending', tone: 'warn', word: '等待自动写入直连配置',
      note: '已保存为零网关直连模式。' + integrationModeSyncText(data),
    };
  }
  if (directStaticHostsReady(data)) {
    if (data?.kimiProcess?.running === true && info.desktop?.managed === false) {
      return {
        code: 'ready', tone: 'ok', word: '直连运行中（免开本软件）',
        note: '官方 Kimi 正直连第三方模型，无需保持 KimiWork + 运行。如需思考翻译或多账号切换，再从这里重启 Kimi 即可。',
      };
    }
    return {
      code: 'ready', tone: 'ok', word: '直连已就绪',
      note: '已写入直连模型与静态 hosts，退出本软件及后台服务后也可直接在官方 Kimi 中使用。',
    };
  }
  return {
    code: 'pending', tone: 'warn', word: '待补齐静态 hosts',
    note: '直连模型已写入官方 Kimi；请点「重新同步模型目录」写入静态 hosts，之后才能彻底退出后台服务。',
  };
}

function syncState(data) {
  const info = (data && data.integration) || {};
  const preparation = info.preparation || {};
  const receipt = info.nativeImport || {};
  const models = Array.isArray(data && data.models) ? data.models : [];

  if (modelTakeoverRemoved(data)) {
    const blocked = data?.compatibility?.guards?.modelSyncWriteBlocked === true;
    return {
      code: 'restored', tone: 'neutral', word: blocked ? '已断开连接' : '已断开连接，可重新同步',
      note: blocked
        ? '已从官方 Kimi 移除同步的模型来源，本地服务商与模型仍保留。当前 Kimi 版本未通过兼容检查，暂不可重新同步。'
        : '已从官方 Kimi 移除同步的模型来源，本地服务商与模型仍保留，点「重新同步模型目录」即可重新连接。',
    };
  }

  const direct = directModeState(data);
  if (direct) return direct;

  if (preparation.state === 'preparing') {
    return { code: 'authorizing', tone: 'warn', word: '等待系统授权', note: '正在准备首次连接，请在本机窗口处理系统授权。' };
  }
  if (preparation.state === 'cancelled') {
    return { code: 'authorization', tone: 'warn', word: '需要授权', note: '上次系统授权已取消。点「打开 / 启动 Kimi」或「重新准备连接」可继续，不会反复弹窗。' };
  }
  if (preparation.state === 'failed' || preparation.state === 'interrupted') {
    return { code: 'authorization', tone: 'bad', word: '连接准备失败', note: '准备本地连接时中断。检查系统授权后可重试，已保存的服务商配置不受影响。' };
  }

  const reasons = [receipt.reason, info.onboarding?.reason, info.desktop?.reason, info.reason]
    .filter((value) => typeof value === 'string');
  const phases = [info.onboarding?.state, info.onboarding?.stage, info.stage, info.state]
    .filter((value) => typeof value === 'string');
  const has = (...values) => values.some((value) => reasons.includes(value) || phases.includes(value));
  const unmanagedRunning = data?.kimiProcess?.running === true && info.desktop?.managed === false;

  if (has('not_installed', 'application_not_found', 'kimi_application_missing')) {
    return {
      code: 'not-installed', tone: 'warn', word: '尚未安装官方 Kimi',
      note: '请先安装官方 Kimi 并正常打开一次，再回到本面板继续；已有登录和 Work 数据会保留。',
    };
  }

  const nativePending = nativeRestartReceipt(data) || directRouteCleanupPending(data);
  if (info.readback && info.applied === true && !nativePending) {
    return {
      code: 'synced', tone: 'ok', word: '配置已生效',
      note: unmanagedRunning
        ? '已同步的模型配置仍保留在磁盘；当前 Kimi 是直接从桌面打开的，点击「正常退出并重启 Kimi」即可同步配置。'
        : info.adopted === true ? '配置已生效；可在 Kimi 窗口的模型下拉框中确认。' : '模型目录与配置已一致；可在 Kimi 窗口的模型下拉框中确认。',
    };
  }

  if (info.desktop?.state === 'failed' && /^(work_storage_|existing_login_|profile_mode_)/.test(info.desktop.reason || '')) {
    return { code: 'conflict', tone: 'bad', word: '隔离启动未完成', note: nativeConnectionText(data) };
  }

  if (info.desktop?.state === 'needs_user_close') {
    return {
      code: 'manual-exit', tone: 'warn', word: '重启 Kimi 使配置生效',
      note: '点击「正常退出并重启 Kimi」，将安全退出当前 Kimi 并重新打开以同步配置，原有登录和 Work 数据都会保留。',
    };
  }

  if (has('account_changed', 'native_import_account_changed') && info.readback?.accountVerified === true) {
    return {
      code: 'pending', tone: 'warn', word: '当前账号待同步',
      note: '当前账号已登录，模型列表还未与此账号同步。请在「模型」页点「重新同步模型目录」完成同步。',
    };
  }

  if (has('native_import_waiting_login', 'waiting-login', 'account-unverified', 'account_changed',
    'native_import_account_changed')) {
    if (data?.profile?.canReuseLogin === true && !has('account_changed', 'native_import_account_changed')) {
      if (info.desktop?.state === 'ready' && (data.profile.mode === 'official' || data.profile.mode === 'existing-authorized')) {
        return {
          code: 'login', tone: 'warn', word: '尚未确认官方登录',
          note: '请查看官方窗口。已有登录有效时无需扫码；当前尚未获取到账号，模型同步还没有继续。',
        };
      }
      const opening = data.operation?.action === 'launch-kimi' && isInFlight(data.operation);
      return {
        code: 'ready-launch', tone: opening ? 'warn' : 'neutral',
        word: opening ? '正在打开官方 Work' : '可沿用已有登录',
        note: opening ? '正在沿用官方登录和真实 Work 数据，请等待启动完成。' : '点击「打开 / 启动 Kimi」，沿用官方登录、对话、技能和已导入模型。',
      };
    }
    return {
      code: 'login', tone: 'warn', word: '需要登录',
      note: '请先在 Kimi Work 登录并确认当前账号，然后点「打开 / 启动 Kimi」继续。',
    };
  }

  if (has('native_import_manual_exit_required', 'manual-exit', 'translation_kimi_running', 'waiting-kimi-exit')) {
    return {
      code: 'manual-exit', tone: 'warn', word: '等待完全退出 Kimi',
      note: '只需从 Kimi 托盘（macOS 为应用菜单）完全退出一次，关窗口不算；退出后本软件会自动重新打开并继续连接，不需要再点或重启电脑。',
    };
  }
  if (has('waiting-quit', 'translation_waiting_quit')) {
    return {
      code: 'waiting-quit', tone: 'warn', word: '等待 Kimi 退出',
      note: '退出请求已发出；关闭完成后本软件会自动重新打开并继续，不用再退出一次或重复点击。',
    };
  }
  if (has('daimon-pending', 'native_import_daimon_pending', 'native_import_daimon_unreconciled', 'native_profile_pending')) {
    return {
      code: 'daimon', tone: 'warn', word: '后台正在对齐模型',
      note: '模型列表已交给 Kimi，后台还没有对齐完成、暂时不能选择；后台会自动继续，不必重复点击或重启电脑。',
    };
  }
  if (nativeRestartReceipt(data)) {
    return {
      code: 'restart', tone: 'warn', word: '等待 Kimi 重启',
      note: '模型配置已写入。请等当前任务结束，再正常重启 Kimi 并确认模型。',
    };
  }
  if (directRouteCleanupPending(data)) {
    return {
      code: 'pending', tone: 'warn', word: '切换收尾未完成',
      note: '新配置已写入并确认，但旧的服务商来源仍保留着；请点「重新同步模型目录」重试清理旧来源并同步。在清理完成前不要退出后台服务，也不要当作旧路由已清理。',
    };
  }
  if (has('synchronized')) {
    return {
      code: 'synced', tone: 'ok', word: '已核对目录',
      note: models.length
        ? '已核对 Kimi Work 模型列表，共 ' + fmtCount(models.length) + ' 个模型；这不等同于已经选模或收到回复。'
        : '已核对 Kimi Work 模型列表；这不等同于已经选模或收到回复。',
    };
  }
  if (has('imported') || (info.stage === undefined && info.imported === true)) {
    return {
      code: 'imported', tone: 'warn', word: '已导入，待核对',
      note: '模型列表已写入且不欠重启，正在等待最终状态确认；这一步由后台自动完成。',
    };
  }
  if (has('requires-restart')) {
    return {
      code: 'restart', tone: 'warn', word: '等待 Kimi 重启',
      note: '模型已写入配置，Kimi Work 重启后才会显示。',
    };
  }
  if (has('login')) {
    return {
      code: 'login', tone: 'warn', word: '需要登录',
      note: '请先在 Kimi Work 登录并确认当前账号，然后点「打开 / 启动 Kimi」继续。',
    };
  }
  if (has('waiting-kimi', 'launch', 'apply')) {
    return {
      code: 'busy', tone: 'warn', word: '等待 Kimi',
      note: '后台正在等待 Kimi 就绪；不会打断正在进行的任务。',
    };
  }
  if (has('paused', 'cancelled', 'disabled')) {
    return {
      code: 'authorization', tone: 'warn', word: '连接已暂停',
      note: '自动连接已暂停。点「打开 / 启动 Kimi」或「重新准备连接」可恢复，不会反复请求授权。',
    };
  }
  if (has('importing')) {
    return { code: 'importing', tone: 'warn', word: '正在导入', note: '正在把模型写入 Kimi 配置。' };
  }
  if (has('models')) {
    return { code: 'pending', tone: 'neutral', word: '等待模型', note: '还没有可导入的模型；先保存至少一个真实模型。' };
  }
  const busyReason = has('native_bridge_busy', 'waiting-idle') || info.desktop?.state === 'waiting-idle'
    || info.desktop?.state === 'waiting-quit' || info.state === 'pending';
  if (busyReason) {
    return {
      code: 'busy', tone: 'warn', word: '等待 Kimi 空闲',
      note: 'Kimi 正在处理任务或尚未退出；空闲后会自动同步，不会打断正在进行的请求。',
    };
  }
  if (info.state === 'conflict') {
    const r = info.reason || '';
    if (r === 'config_unreadable' || r === 'profile_store_unreadable' || r === 'lock_busy') {
      return {
        code: 'conflict', tone: 'warn', word: '配置暂时被占用',
        note: 'Kimi 配置文件正在被占用或暂时无法读取，请稍等片刻或点「一键恢复连接」重试。',
      };
    }
    if (r === 'foreign_provider') {
      return {
        code: 'conflict', tone: 'bad', word: '服务商地址冲突',
        note: 'Kimi 配置中同名服务商指向了其他外部地址，为避免覆盖你的自定义设置未自动修改。',
      };
    }
    if (r === 'foreign_model') {
      return {
        code: 'conflict', tone: 'bad', word: '模型配置冲突',
        note: 'Kimi 配置中已有其他外部来源占用了同名模型，为避免覆盖未自动修改；可先断开后重新接入。',
      };
    }
    return {
      code: 'conflict', tone: 'bad', word: '连接配置冲突',
      note: '检测到配置异常或存在外部来源占用，已保留原内容；可点「一键恢复连接」或查看诊断排障。',
    };
  }
  if (!models.length) {
    return {
      code: 'empty', tone: 'neutral', word: '等待模型',
      note: '还没有保存任何模型。先加入至少一个真实模型，同步才有内容可导入。',
    };
  }
  return {
    code: 'pending', tone: 'neutral', word: '已保存，待连接',
    note: '模型配置已保存，但还没有交给 Kimi 完成核对；用「打开 / 启动 Kimi」继续，后台会在空闲时自动同步。',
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
      let text = '检测到你是从桌面直接打开的 Kimi，尚未连接 KimiWork +。点一下「重启并连接 Kimi」即可同步最新模型。';
      if (data?.autoTakeover === true && takeover.state === 'taking_over') {
        text = '正在自动平滑重启并重新连接官方 Kimi Work…';
      } else if (data?.autoTakeover === true && takeover.state === 'waiting_idle') {
        text = '检测到从桌面直接打开的 Kimi 当前有活跃任务，空闲后将自动平滑重启并连接；也可以立即手动重启。';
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
      ? (auto.state === 'requires_restart' || directRestartRequired(data))
      : (auto.state === 'requires_restart' || nativeRestartReceipt(data) || unadopted);
    if (needRestart) {
      return {
        action: 'restart-kimi',
        label: '立即重启 Kimi 生效',
        text: '模型菜单已更新，重启 Kimi Work 后即可在下拉框看到最新变化。',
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
      text: '部分已保存的服务商 API Key 暂时无法读取。请前往「模型」页查看原因并重新授权。',
    };
  }
  return null;
}

function overviewState(data) {
  const base = { launch: 'launch-kimi', launchLabel: '启动 Kimi Work' };
  if (!data) return { code: 'loading', tone: 'neutral', word: '读取中', note: '正在检查连接状态…', ...base };

  const auto = autoSyncOf(data);
  const models = Array.isArray(data.models) ? data.models : [];
  const running = data?.kimiProcess?.running === true;
  const managed = data?.integration?.desktop?.managed === true;
  const direct = savedIntegrationMode(data) === 'direct';
  const info = data?.integration || {};
  const operation = data?.operation || {};

  if (modelTakeoverRemoved(data)) {
    return {
      code: 'restored', tone: 'warn', word: '已断开 Kimi Work 连接',
      note: '官方 Kimi 已恢复原始状态；你在 KimiWork + 添加的服务商与模型仍完整保留，随时点右侧按钮一键恢复。',
      launch: 'recover-integration', launchLabel: '恢复接入 Kimi Work',
    };
  }
  if (data?.compatibility?.guards?.modelSyncWriteBlocked === true) {
    return {
      code: 'blocked', tone: 'bad', word: '同步需要处理',
      note: '当前官方 Kimi 版本未通过模型同步兼容性检查，已暂停写入；本机网关照常运行。请先检查兼容更新后重试。',
      ...base,
    };
  }

  if (direct) {
    if (directModeOf(data)?.supported === false) {
      return {
        code: 'unsupported', tone: 'bad', word: '当前官方 Kimi 不支持直连',
        note: '零网关直连需要官方 Kimi 3.2.28 及以上版本；请升级官方 Kimi，或前往「设置」页切回本机网关模式。',
        launch: 'open-connection', launchLabel: '查看连接模式',
      };
    }
    if (models.length && directHasNoEligibleModels(data)) {
      return {
        code: 'no-eligible', tone: 'warn', word: '没有可直连的模型',
        note: '直连仅导入已开启工具调用、已绑定服务商并填好 API Key 的模型；请先在「模型」页补齐这三项。',
        launch: 'open-models', launchLabel: '前往补齐模型',
      };
    }
  }

  if (auto.state === 'waiting_login') {
    return {
      code: 'login', tone: 'warn', word: '需要登录 Kimi',
      note: '请先在官方 Kimi 窗口完成登录；保存的模型会在登录后自动同步。',
      ...base,
    };
  }
  if (!models.length) {
    return {
      code: 'empty', tone: 'neutral', word: '等待添加模型',
      note: '先在「模型」页添加至少一家服务商与模型；保存后会自动同步。',
      launch: 'open-models', launchLabel: '前往添加模型',
    };
  }
  if (auto.state === 'requires_restart' || (direct ? directRestartRequired(data) : nativeRestartReceipt(data))) {
    return {
      code: 'restart', tone: 'warn', word: '需重启 Kimi 生效',
      note: '模型菜单已更新；重启 Kimi 后即可在下拉框里看到最新模型。',
      launch: 'restart-kimi', launchLabel: '立即重启 Kimi 生效',
    };
  }
  const waitingUnmanaged = auto.state === 'waiting_unmanaged'
    || (running && !managed && (auto.pending === true || syncNeedsImport(data)));
  if (waitingUnmanaged) {
    return {
      code: 'takeover', tone: 'warn', word: '需重启并连接 Kimi',
      note: '检测到你是从桌面直接打开的官方 Kimi；重启并连接一次即可同步最新模型。',
      launch: 'restart-kimi', launchLabel: '重启并连接 Kimi',
    };
  }
  if (auto.state === 'scheduled' || auto.state === 'syncing' || (operation.action === 'auto-sync' && isInFlight(operation))) {
    return {
      code: 'syncing', tone: 'warn', word: '正在自动同步…',
      note: '正在把已保存的模型写入 Kimi Work；完成后即可在模型下拉框看到。',
      ...base,
    };
  }
  if (auto.state === 'failed') {
    const reason = auto.reason || info.nativeImport?.reason || info.reason || '';
    if (reason === 'direct_prepare_required') {
      return {
        code: 'prepare', tone: 'warn', word: '同步需要处理',
        note: '直连模式首次写入静态 hosts 需要一次系统授权。点「准备并同步模型」会直接从总览完成授权并同步模型，不需要再到「设置」页手动操作。',
        launch: 'connect-kimi', launchLabel: '准备并同步模型',
      };
    }
    if (reason === 'native_prepare_required') {
      return {
        code: 'prepare', tone: 'warn', word: '同步需要准备解析',
        note: '本机连接解析尚未准备，需要一次系统授权。点「准备并同步模型」会完成这次准备并同步模型。',
        launch: 'connect-kimi', launchLabel: '准备并同步模型',
      };
    }
    if ((isAccountChangedReason(reason) || isAccountChangedReason(info.reason) || isAccountChangedReason(info.nativeImport?.reason))
      && info.readback?.accountVerified === true) {
      return {
        code: 'account-sync', tone: 'warn', word: '当前账号待同步',
        note: '官方 Kimi 已切换到另一个登录账号。请先在官方窗口确认当前账号，再点「同步到当前账号」把已保存的模型同步过去。',
        launch: 'connect-kimi', launchLabel: '同步到当前账号',
      };
    }
    if (nativeImportFeatureDisabled(reason)) {
      return {
        code: 'prepare', tone: 'warn', word: '需重新准备连接',
        note: '官方 Kimi 的自定义模型入口尚未就绪，通常是本机解析未生效或官方进程仍保留旧缓存。点「重新准备并同步」会自动修复并同步模型。',
        launch: 'connect-kimi', launchLabel: '重新准备并同步',
      };
    }
    const translated = reason ? reasonText(reason) : '';
    return {
      code: 'failed', tone: 'bad', word: '同步需要处理',
      note: endSentence(translated || '后台自动同步未能完成') + '可在「设置」页查看原因并重试。',
      ...base,
    };
  }

  if (nativeAccountSyncPending(data) && running && managed) {
    return {
      code: 'account-sync', tone: 'warn', word: '当前账号待同步',
      note: '官方 Kimi 已切换到另一个登录账号，当前账号已确认登录。点「同步到当前账号」即可把已保存的模型同步过去。',
      launch: 'connect-kimi', launchLabel: '同步到当前账号',
    };
  }
  if (info.applied !== true
    && (nativeImportFeatureDisabled(info.nativeImport?.reason) || nativeImportFeatureDisabled(info.reason))) {
    return {
      code: 'prepare', tone: 'warn', word: '需重新准备连接',
      note: '官方 Kimi 的自定义模型入口尚未就绪，通常是本机解析未生效或官方进程仍保留旧缓存。点「重新准备并同步」会自动修复并同步模型。',
      launch: 'connect-kimi', launchLabel: '重新准备并同步',
    };
  }
  if (auto.state === 'deferred_offline' || (!running && !direct && syncNeedsImport(data))) {
    return {
      code: 'deferred', tone: 'neutral', word: '已保存，打开 Kimi 时自动同步',
      note: '模型已保存；打开 Kimi Work 时会自动完成同步，不需要再点同步按钮。',
      ...base,
    };
  }
  if (direct) {
    const ready = directImportComplete(data) && directStaticHostsReady(data) && !directRouteCleanupPending(data);
    if (!ready) {
      return {
        code: 'deferred', tone: 'warn', word: '已保存，打开 Kimi 时自动同步',
        note: directRouteCleanupPending(data)
          ? '新的直连配置已写入，但旧的服务商来源还没清理；后台会重试收尾，也可到「设置」页手动重新同步一次。'
          : '已保存为零网关直连模式。' + integrationModeSyncText(data),
        ...base,
      };
    }
    return {
      code: 'ready', tone: 'ok', word: '已就绪',
      note: '官方 Kimi 正在直连第三方模型；退出本软件后也能继续使用。',
      ...base,
    };
  }
  if (directRouteCleanupPending(data)) {
    return {
      code: 'pending', tone: 'warn', word: '切换收尾未完成',
      note: '新配置已写入并确认，但旧的服务商来源仍保留着；后台会重试清理，也可到「设置」页手动重新同步一次。在清理完成前不要退出后台服务。',
      ...base,
    };
  }
  const transition = integrationModeTransition(data);
  if (transition) {
    return {
      code: 'pending', tone: 'warn', word: '等待自动同步',
      note: transition + '。' + integrationModeSyncText(data),
      ...base,
    };
  }
  if (data?.kimiK3State === 'provider_mismatch') {
    return {
      code: 'repair', tone: 'warn', word: '需修复原位切换',
      note: '模型已导入，但官方使用了临时来源标识，下拉框直切会新建空白会话；点一次「重新同步修复」即可自动恢复原位直切。',
      ...base, launch: 'connect-kimi', launchLabel: '重新同步修复',
    };
  }
  if (running && !managed && info.applied === true && !auto.pending && !syncNeedsImport(data)) {
    return {
      code: 'ready', tone: 'ok', word: '第三方模型正常 · Kimi 独立运行中',
      note: '官方 Kimi 正在独立运行且已加载全部第三方模型，无需重启或打扰；点右侧按钮可直接切回 Kimi Work。',
      launch: 'open-work', launchLabel: '打开 Kimi Work',
    };
  }
  if (auto.state === 'synced' || info.adopted === true || (info.applied === true && info.desktop?.managed === false)) {
    return {
      code: 'ready', tone: 'ok', word: '已就绪',
      note: '可以在 Kimi 的模型下拉框里任意切换官方与第三方模型，当前对话会保留。',
      ...base,
    };
  }
  return {
    code: 'pending', tone: 'warn', word: '等待同步',
    note: '模型已保存，后台会在 Kimi 空闲时自动同步；不用重复点击。',
    ...base,
  };
}

function nativeConnectionText(data) {
  const info = (data && data.integration) || {};
  const preparation = info.preparation || {};
  if (modelTakeoverRemoved(data)) {
    return '已移除同步到 Kimi 的模型来源，本地服务商和模型仍保留。点「重新准备连接」或在设置页「手动重新同步模型目录」可重新连接。';
  }
  if (savedIntegrationMode(data) === 'direct') {
    const direct = directModeOf(data);
    if (data?.compatibility?.status === 'checking' && direct?.supported !== true) {
      return '正在检查官方 Kimi 兼容性，稍候自动刷新。';
    }
    if (direct?.supported === false) {
      return '当前官方 Kimi 版本不支持零网关直连（需要 3.2.28 及以上版本）；可改用本机网关模式。';
    }
    if (directRestartRequired(data)) {
      return '直连配置已写入，正常重启 Kimi 后完成应用；在此之前请保留后台服务。';
    }
    if (directRouteCleanupPending(data)) {
      return '新的直连配置已写入并确认，但旧的服务商来源还保留着，切换收尾未完成；点「重新同步模型目录」可重试清理。在此之前不要退出后台服务，也不要当作旧路由已清理。';
    }
    const directComplete = directImportComplete(data);
    if (!directComplete && (info.desktop?.state === 'needs_user_close' || (data?.kimiProcess?.running === true && info.desktop?.managed === false))) {
      return '当前 Kimi 是直接从桌面打开的，写入直连配置前请先点击「正常退出并重启 Kimi」，重新打开后后台会自动同步。';
    }
    const specificInfoReason = info.reason && info.reason !== 'direct_import_required' ? info.reason : '';
    const primaryReason = specificInfoReason || info.nativeImport?.reason || (!directComplete ? info.desktop?.reason : '') || '';
    const directText = directReasonText(primaryReason);
    if (directText && primaryReason !== 'direct_import_required') return directText;
    if (!directComplete) {
      for (const candidate of [info.nativeImport?.reason, info.desktop?.reason, specificInfoReason]) {
        if (typeof candidate === 'string' && candidate && candidate !== 'native_import_not_verified') {
          const translated = reasonText(candidate);
          if (translated && translated !== candidate) return translated;
        }
      }
    }
    const fallbackDirectText = directReasonText(info.reason || '');
    if (fallbackDirectText) return fallbackDirectText;
    if (preparation.state === 'preparing') return '正在准备首次连接，请处理系统授权窗口。';
    if (directComplete) {
      return directStaticHostsReady(data)
        ? '已通过直连模式写入官方 Kimi 且静态 hosts 就绪；退出本软件与后台服务后仍可直接使用这些模型。'
        : '直连模型已写入官方 Kimi；点「重新同步模型目录」补齐静态 hosts 后即可彻底退出后台服务。';
    }
    return '已保存为零网关直连模式。' + integrationModeSyncText(data);
  }
  if (preparation.state === 'preparing') return '正在准备首次连接，请处理系统授权窗口。';
  if (preparation.state === 'cancelled') return '上次系统授权已取消。点「打开 / 启动 Kimi」或「重新准备连接」可继续。';
  if (preparation.state === 'failed' || preparation.state === 'interrupted') return '连接准备未完成，请检查系统授权后重试。';
  if (nativeRestartReceipt(data)) {
    return '模型已写入 Kimi 选择器，但需要重启 Kimi Work 后才会生效。';
  }
  if (directRouteCleanupPending(data)) {
    return '新配置已写入并确认，但旧的服务商来源仍保留着，切换收尾未完成；点「重新同步模型目录」可重试清理旧来源并同步。在清理完成前不要退出后台服务，也不要当作旧路由已清理。';
  }
  if (data?.kimiProcess?.running === true && info.desktop?.managed === false) {
    return info.imported && info.readback
      ? '当前 Kimi 是直接从桌面打开的，已同步的模型配置仍保留在磁盘；点击「正常退出并重启 Kimi」即可同步配置。'
      : '当前 Kimi 是直接从桌面打开的，点击「正常退出并重启 Kimi」即可同步配置并继续连接。';
  }
  if (info.imported && info.readback) {
    return info.adopted ? '配置已生效；可在 Kimi 窗口的模型下拉框中确认。' : '模型目录与配置已确认，等待 Kimi 窗口生效。';
  }
  if (info.imported) return 'Kimi 已接受模型列表，正在确认目录与账号状态。';

  const reason = info.nativeImport?.reason || info.desktop?.reason || info.reason;
  const reasons = {
    work_storage_contract_unverified: '当前官方版本的免扫码隔离尚未验证，已恢复原数据位置。请先正常使用官方 Kimi，等待兼容更新。',
    work_storage_target_conflict: '独立 Work 目录与原数据目录重叠，未更改原数据位置。请使用独立的增强服务数据目录。',
    work_storage_restore_conflict: 'Work 数据位置已被其他操作改动，未覆盖。请先正常退出 Kimi，并核对数据位置后再继续。',
    work_storage_isolation_busy: '另一份增强服务正在使用当前登录，请先结束那次隔离会话。',
    work_storage_restore_failed: '原来的 Work 数据位置尚未恢复。请正常退出 Kimi 后重新打开本软件；恢复记录已保留。',
    conversation_rollback_failed: '会话设置恢复尚未完成，请在「会话」页刷新。',
    work_storage_journal_invalid: 'Work 数据位置的恢复记录无法验证，已暂停启动，请检查诊断信息。',
    native_byok_dns_unavailable: '本机单域名 DNS 端口被占用或不可用。请停止占用该端口的旧版本或其他实例，再重新准备。',
    native_byok_dns_stop_failed: '单域名 DNS 未能正常停止。请查看诊断并重新检查端口状态。',
    native_byok_intranet_unavailable: '指定域名的本机解析尚未生效。请重新准备连接；若仍失败，请检查诊断中的网络解析状态。',
    native_byok_reveal_failed: '官方功能标记未能写入或确认，未继续导入。请检查诊断信息。',
    invalid_setup_flag: '官方功能标记文件不可读或格式无效，未继续导入。',
    kimi_data_missing: '未找到官方 Kimi 数据目录。请先正常启动官方 Kimi，再重新准备。',
    setup_report_missing: '系统解析操作没有返回可验证的结果，未继续导入。',
    unsupported_hosts_encoding: '系统 hosts 文件编码不受支持，未修改原文件。',
    hosts_verify_failed: '系统 hosts 文件写入后校验失败，请查看诊断信息。',
    resolver_conflict: '检测到不是本工具写入的解析配置，未覆盖或移除。请先核对现有配置。',
    setup_cancelled: '系统管理员授权已取消，未继续连接。需要时可重新点击准备。',
    native_setup_failed: '系统解析准备未完成，原配置未被覆盖。请查看诊断后重试。',
    existing_login_profile_invalid: '无法安全使用已有的官方登录目录，已暂停启动。',
    existing_login_profile_unavailable: '未找到可用的官方登录目录，请先正常打开官方 Kimi。',
    not_installed: '尚未安装官方 Kimi。请先安装并正常打开官方 Kimi，再回到本面板继续。',
    application_not_found: '官方 Kimi 应用入口不可用。请重新安装官方 Kimi 后再试。',
    base_url_changed: '检测到本机网关地址变化，正在自动恢复已有连接。',
    profile_mode_change_requires_exit: '切换登录方式前，请先正常退出当前 Kimi，再选择所需方式启动。',
    official_kimi_already_running: '当前 Kimi 是直接从桌面打开的，请点击「正常退出并重启 Kimi」，由 KimiWork + 重新打开即可同步配置。',
    unmanaged_kimi_running: '当前 Kimi 是直接从桌面打开的，请点击「正常退出并重启 Kimi」，由 KimiWork + 重新打开即可同步配置。',
    native_bridge_unavailable: '当前未连接到 Kimi 窗口。点「重新同步模型目录」会自动打开 Kimi；若 Kimi 已在运行，请点「正常退出并重启 Kimi」。',
    native_bridge_waiting_work: '官方 Kimi 已运行，但 Work 页面尚未就绪。请确认 Kimi 已登录并切换到 Work 视图，或点「打开 Kimi Work」后重试。',
    native_bridge_waiting_settings: '正在等待 Kimi 设置页完成模型同步。',
    native_bridge_settings_open_refused: '官方 Kimi 拒绝打开 Work 设置页。请确认 Kimi 窗口已就绪且无弹窗阻塞后重试。',
    native_bridge_activation_refused: '未能自动唤起 Kimi Work 视图。请手动切到官方 Kimi 的 Work 页面后重试。',
    native_bridge_timeout: '等待官方 Kimi 页面响应超时。请确认 Kimi 窗口正常运行后重试。',
    native_bridge_waiting_launch: '等待 Kimi 启动并建立连接通道。',
    kimi_process_state_unknown: '无法确认官方 Kimi 当前运行状态。请先手动退出官方 Kimi，再从面板重试。',
    kimi_start_failed: '未能自动启动官方 Kimi。请确认官方 Kimi 安装正常，或手动打开后再试。',
    native_prepare_required: '本机连接解析尚未准备，需要一次系统授权。点「准备并同步模型」或「重新同步模型目录」完成准备并同步。',
    native_import_waiting_login: '请先在 Kimi Work 登录并确认当前账号，然后点「打开 / 启动 Kimi」继续。',
    native_import_no_account: '官方 Kimi 当前尚未确认登录账号，未继续导入模型。请先在官方窗口完成登录，再点「重新同步模型目录」。',
    native_import_byok_not_ready: '官方 Kimi 的模型来源服务尚未就绪，未继续导入模型。请稍候或正常重启官方 Kimi 后再点「重新同步模型目录」。',
    native_import_disconnected: '检测到与 Kimi 的连接已断开。确认需要恢复后，点「打开 / 启动 Kimi」或「重新准备连接」。',
    'native_import_feature-disabled': '官方 Kimi 的自定义模型入口尚未就绪，通常是本机解析未生效或官方进程仍保留旧缓存。点「重新准备并同步」或「重新同步模型目录」会自动修复并同步模型。',
    native_import_feature_disabled: '官方 Kimi 的自定义模型入口尚未就绪，通常是本机解析未生效或官方进程仍保留旧缓存。点「重新准备并同步」或「重新同步模型目录」会自动修复并同步模型。',
    disconnected: '已移除同步到 Kimi 的模型来源，本地服务商和模型仍保留。点「重新准备连接」或在设置页「手动重新同步模型目录」可重新连接。',
    profile_missing: '当前账号尚未同步第三方模型。请在设置页「手动重新同步模型目录」完成同步。',
    profile_delisted: '官方 Kimi 中的第三方模型来源已断开或停用。请在设置页「手动重新同步模型目录」重新连接。',
    native_scope_unverified: '当前自定义 Kimi 目录无法确认归属，自动连接已暂停。',
    account_changed: '官方 Kimi 已切换到另一个登录账号。请先在官方窗口确认当前账号，再点「同步到当前账号」或「重新同步模型目录」把模型同步过去。',
    native_import_account_changed: '官方 Kimi 已切换到另一个登录账号。请先在官方窗口确认当前账号，再点「同步到当前账号」或「重新同步模型目录」把模型同步过去。',
    native_bridge_busy: 'Kimi 正在处理任务，空闲后会自动同步。',
    native_import_retry_pending: '正在等待上一次同步完成。',
  };
  if (reason === 'native_import_manual_exit_required') {
    return '只需从 Kimi 托盘完全退出一次；退出后会自动重新打开并继续，不用再点一次。';
  }
  if (reason === 'native_import_daimon_pending' || reason === 'native_import_daimon_unreconciled' || reason === 'native_profile_pending') {
    return '模型暂时还不能选择；后台会自动对齐，不用重复点击或重启电脑。';
  }
  if (reasons[reason]) return reasons[reason];
  if (reason === 'waiting-login') return '请在刚打开的当前 Kimi 窗口登录；本软件不会复制原账号 Cookie 或令牌。';
  if (info.state === 'pending') return '模型列表已接受，等待 Kimi 内核完成切换。';
  if (info.state === 'conflict') {
    if (reason === 'config_unreadable' || reason === 'profile_store_unreadable' || reason === 'lock_busy') {
      return 'Kimi 配置文件暂时被占用，稍后会自动重检，也可以手动重试。';
    }
    if (reason === 'foreign_provider') {
      return 'Kimi 配置中的同名服务商指向了外部地址，已保留当前内容未覆盖。';
    }
    if (reason === 'foreign_model') {
      return 'Kimi 配置中的同名模型属于其他外部来源，已保留当前内容未覆盖。';
    }
    return '连接配置存在冲突，已保留当前内容；请检查配置或重试。';
  }
  if (info.state === 'account-unverified') return '请登录 Kimi Work 并确认当前账号，然后点「打开 / 启动 Kimi」继续。';
  if (info.desktop?.state === 'waiting-idle' || info.desktop?.state === 'waiting-quit') return '等待 Kimi 空闲后恢复连接。';
  return '正在检查模型连接；首次使用请点「打开 / 启动 Kimi」，在打开的 Kimi Work 中登录。';
}

function budgetNoticeFrom(budget) {
  if (budget?.enabled !== true) return '';
  const notices = [];
  for (const [period, label] of [['daily', '今日'], ['monthly', '本月']]) {
    const win = budget.spend?.[period];
    if (win?.reached !== true) continue;
    notices.push(label + '已达预算上限' + (win.action === 'block' ? '，新请求会被拒绝' : '，此上限仅提醒'));
  }
  if (notices.length && budget.warning === 'unpriced_models_not_limited') notices.push('未定价费用未计入');
  return notices.length ? notices.join('。') + '。' : '';
}

function computeOverviewIssue(data, { apply = null, requestErrorText = null } = {}) {
  const gw = (data && data.gateway) || {};
  const directMode = savedIntegrationMode(data) === 'direct';
  const directVerdict = directMode ? directModeState(data) : null;
  const directReady = directMode && directImportComplete(data) && directStaticHostsReady(data);
  const directUnsupported = directVerdict?.code === 'unsupported';

  /* B3 修复：后台服务未运行时跳转到「设置 → 诊断排障」并聚焦重启按钮 #daemon-restart，而非更新页。 */
  if (gw.state !== 'running' && !directReady && !directUnsupported) {
    return {
      tone: 'bad',
      title: '后台服务已停止',
      note: '自定义模型和用量统计暂不可用，点这里前往重启后台服务。',
      actionLabel: '前往重启后台服务',
      action: { type: 'section', view: 'maintenance', section: 'service-troubleshoot', focusId: 'daemon-restart' },
    };
  }

  const compat = data && data.compatibility;
  if (compat && compat.status === 'degraded') {
    return {
      tone: 'bad',
      title: compat.summary || '官方 Kimi 兼容异常',
      note: '已暂停受影响功能的写入，本机网关和其他功能照常运行。可先检查兼容更新，或复制脱敏诊断指纹反馈排查。',
      actionLabel: '检查兼容更新',
      action: { type: 'compat-check-updates' },
      secondaryActionLabel: '复制诊断指纹',
      secondaryAction: { type: 'copy-compat-fingerprint' },
    };
  }

  if (apply && apply.credential === true) {
    return {
      tone: apply.tone || 'warn',
      title: apply.word,
      note: apply.note,
      actionLabel: '前往模型页重新授权',
      action: { type: 'section', view: 'models', section: 'restart-panel' },
    };
  }
  if (apply && ['应用失败', '应用已超时', '等待应用', '自动应用不可用'].includes(apply.word)) {
    return {
      tone: apply.tone || 'warn',
      title: apply.word,
      note: apply.note,
      actionLabel: '前往连接排障',
      action: { type: 'section', view: 'maintenance', section: 'native-troubleshoot' },
    };
  }

  const budgetMessage = savedIntegrationMode(data) === 'direct' ? '' : budgetNoticeFrom(data && data.budget);
  if (budgetMessage) {
    return {
      tone: 'warn',
      title: '已达到预算上限',
      note: budgetMessage,
      actionLabel: '查看预算',
      action: { type: 'budget' },
    };
  }

  const verdict = syncState(data);
  if (verdict.code === 'checking') {
    return {
      tone: 'neutral',
      title: verdict.word,
      note: verdict.note,
      actionLabel: '',
      action: null,
    };
  }
  if (verdict.code === 'empty') {
    return {
      tone: 'neutral',
      title: '尚未添加模型',
      note: '先在「模型」页添加服务商与模型，保存后会自动同步到 Kimi Work。',
      actionLabel: '添加模型',
      action: { type: 'view', view: 'models' },
    };
  }
  if (verdict.code === 'manual-exit' || verdict.code === 'restart') {
    return {
      tone: verdict.tone || 'warn',
      title: verdict.word,
      note: verdict.note,
      actionLabel: '重启 Kimi',
      action: { type: 'action', action: 'restart-kimi' },
    };
  }
  if (verdict.code !== 'synced' && verdict.code !== 'ready') {
    if (verdict.code === 'unsupported' || verdict.code === 'blocked') {
      return {
        tone: verdict.tone || 'warn',
        title: verdict.word,
        note: verdict.note,
        actionLabel: '切换模式（网关 / 直连）',
        action: { type: 'section', view: 'maintenance', section: 'native-panel' },
      };
    }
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
      actionLabel: budgetHit ? '查看预算' : '检查服务商与模型',
      action: budgetHit ? { type: 'budget' } : { type: 'view', view: 'models' },
    };
  }

  return {
    tone: 'ok',
    title: '状态正常',
    note: '最近没有未处理的连接或请求失败。',
    actionLabel: '',
    action: null,
  };
}

function resolveIntegrationViewModel(data, deps = {}) {
  const sync = syncState(data);
  const overview = overviewState(data);
  const banner = restartBannerState(data, deps);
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
  isInFlight,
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
