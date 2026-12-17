import {
  $,
  fmtCount,
  fmtK as sharedFmtK,
  fmtSpeed,
  fmtTime,
  iconUse,
  setDot,
  setHidden,
  setText,
  syncSelectOptions,
} from './ui-primitives.js';

const API = {
  state: '/api/state',
  events: '/api/events',
  workspace: '/api/workspace',
  models: '/api/models',
  connection: '/api/connection',
  connections: '/api/connections',
  connectionsDelete: '/api/connections/delete',
  connectionsProbe: '/api/connections/probe',
  subagents: '/api/subagents',
  translation: '/api/translation',
  actions: '/api/actions',
  workConversations: '/api/work/conversations',
  rebindConversations: '/api/work/conversations/rebind',
  conversationsSearch: '/api/work/conversations/search',
  conversationsExport: '/api/work/conversations/export',
  conversationsOpenWorkspace: '/api/work/conversations/open-workspace',
  providers: '/api/providers',
  modelSearch: '/api/model-search',
  discovery: '/api/discovery',
  context: '/api/context',
  tools: '/api/tools',
  proxy: '/api/proxy',
  proxySystem: '/api/proxy/system',
  resilience: '/api/resilience',
  sidebarMenu: '/api/sidebar-menu',
  extBridge: '/api/ext-bridge',
  extBridgeTakeover: '/api/ext-bridge/takeover',
  extBridgeCertInstall: '/api/ext-bridge/cert/install',
  extBridgeCertUninstall: '/api/ext-bridge/cert/uninstall',
  extBridgeSysProxyApply: '/api/ext-bridge/sysproxy/apply',
  extBridgeSysProxyRestore: '/api/ext-bridge/sysproxy/restore',
  extBridgeTest: '/api/ext-bridge/test',
  kernelTuning: '/api/kernel-tuning',
  accountsQuotas: '/api/accounts/quotas',
  accountsQuotasRefresh: '/api/accounts/quotas/refresh',
  backupExport: '/api/backup/export',
  backupImport: '/api/backup/import',
  gatewayCredentials: '/api/gateway/credentials',
  integrationMode: '/api/integration-mode',
  autoTakeover: '/api/auto-takeover',
  desktopLauncher: '/api/desktop-launcher',
  desktopLauncherReveal: '/api/desktop-launcher/reveal',
  diagnosticsExport: '/api/diagnostics/export',
  openUrl: '/api/open-url',
  updatesCheck: '/api/updates/check',
  updatesDownload: '/api/updates/download',
  updatesSettings: '/api/updates/settings',
  updatesCancel: '/api/updates/cancel',
  updatesRollback: '/api/updates/rollback',
  hotpatchCheck: '/api/updates/hotpatch/check',
  hotpatchApply: '/api/updates/hotpatch/apply',
  hotpatchRollback: '/api/updates/hotpatch/rollback',
};

const POLL_MS = 2000;
const KEY_STORE = 'kwg.panel.key';
const THEME_STORE = 'kwg.panel.theme';
const SKIN_STORE = 'kwg.panel.skin';
const VIEW_STORE = 'kwg.panel.view';
const SUBTAB_STORE = 'kwg.panel.subtabs';
const GUIDE_DISMISSED_STORE = 'kwg.panel.guide.dismissed';
const MODEL_ALIAS_PREFIXES = ['byok-kth-kimi/', 'byok-kth-resp/'];
const MODEL_ALIAS_UUID_PREFIX = /^byok-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\//i;
const INTEGRATION_MODES = ['gateway', 'direct'];

const DIRECT_SKIP_REASON = {
  tools_required: '暂未开启工具调用能力',
  missing_connection: '未关联服务商',
  invalid_base_url: '接口地址不支持直连',
  invalid_context_window: '最大对话长度设置无效',
  missing_api_key: '缺少 API Key',
  duplicate_endpoint: '接口地址与协议重复',
  unsupported_protocol: '接口协议不支持直连',
};

const DIRECT_BYPASS_WORD = {
  budget: '费用上限保护',
  failover: '备用模型自动切换',
  shared_instructions: '共享指令',
  web_tools: '网关联网搜索',
};

function stripModelAliasPrefix(value) {
  if (typeof value !== 'string' || !value) return value;
  for (const prefix of MODEL_ALIAS_PREFIXES) {
    if (value.startsWith(prefix)) {
      const rest = value.slice(prefix.length);
      if (rest) return rest;
    }
  }
  return value.replace(MODEL_ALIAS_UUID_PREFIX, '');
}

const EFFORT_PATTERN = /^[a-z][a-z0-9_-]{0,31}$/;
const CONNECTION_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const LOOPBACK = new Set(['127.0.0.1', '[::1]', 'localhost', '::1']);

const BUDGET_PRESETS = [
  { id: '128k', label: '128K', tokens: 131072 },
  { id: '256k', label: '256K', tokens: 262144 },
  { id: '350k', label: '350K', tokens: 350000 },
  { id: '600k', label: '600K', tokens: 600000 },
  { id: '1m', label: '1M', tokens: 1048576 },
  { id: 'full', label: '完整', tokens: null },
];

const DISCOVERY_REASON = {
  discovery_unavailable: '连不上这家服务商，请检查接口地址和网络后重试。',
  discovery_timeout: '获取服务商模型列表超时，请检查网络或直接手动添加模型。',
  discovery_http_error: '服务商拒绝了模型列表查询，请核对 API Key 或手动添加模型。',
  discovery_too_large: '服务商返回的模型列表过大，请手动输入你想用的模型名称。',
  discovery_invalid_catalog: '服务商返回的列表格式无法识别，请手动输入你想用的模型名称。',
  connection_unavailable: '这项服务商配置已不存在，请刷新页面后重试。',
  discovery_busy: '正在获取模型列表，请稍候片刻。',
};

const UPSTREAM_REASON = {
  ...DISCOVERY_REASON,
  connection_unavailable: '这项服务商配置已不在列表中，请刷新页面后重新选择。',
  probe_missing_key: '还没有填写 API Key，请先填入后再测试连接。',
};

const VIEWS = ['overview', 'models', 'enhancements', 'conversations', 'accounts', 'usage', 'maintenance'];

const VIEW_COPY = {
  overview: { title: '总览', lede: '查看连接状态、当前账号、子代理与今日用量，一键打开 Kimi Work。' },
  models: { title: '模型', lede: '添加 AI 服务商、勾选想用的模型并分配子代理角色，保存后自动同步到 Kimi Work。' },
  enhancements: { title: '增强', lede: '所有增强功能默认关闭或跟随官方默认，按需开启、即改即存。' },
  conversations: { title: '会话', lede: '检索本机 Kimi Work 对话、一键复制给其他 Agent 或原始记录路径、导出 Markdown / HTML 或更换模型。' },
  accounts: { title: '账号', lede: '保存多个 Kimi 账号并随时一键切换，所有登录信息加密保存在本机。' },
  usage: { title: '用量', lede: '查看本机用量统计、服务商余额与费用上限保护。' },
  maintenance: { title: '设置', lede: '连接与本机网关、跨设备加密迁移、外观皮肤、版本更新与诊断排障。' },
};

const VIEW_ALIASES = {
  connection: 'models',
  connections: 'models',
  provider: 'models',
  providers: 'models',
  subagents: 'models',
  work: 'models',
  enhancements: 'enhancements',
  extensions: 'enhancements',
  translation: 'enhancements',
  tools: 'enhancements',
  proxy: 'enhancements',
  kernel: 'enhancements',
  accounts: 'accounts',
  account: 'accounts',
  conversations: 'conversations',
  conversation: 'conversations',
  sessions: 'conversations',
  session: 'conversations',
  rebind: 'conversations',
  settings: 'maintenance',
};

function mountUsageRequests() {
  const pane = $('usage-pane-requests');
  const section = $('recent-table')?.closest('section');
  if (!pane || !section || section.parentElement === pane) return;
  pane.append(section);
}

/* 显式滚动 .main 容器，禁止调用 scrollIntoView()，避免 macOS WKWebView 将顶栏滚出视野。 */
function scrollMainToElement(target) {
  const main = $('main');
  if (!main || !target) return;
  if (typeof target.getBoundingClientRect === 'function' && typeof main.getBoundingClientRect === 'function') {
    const mainRect = main.getBoundingClientRect();
    const targetRect = target.getBoundingClientRect();
    const top = Math.max(0, (main.scrollTop || 0) + (targetRect.top - mainRect.top) - 16);
    main.scrollTop = top;
  } else {
    main.scrollTop = 0;
  }
}

function setSubtab(group, tab, { persist = true } = {}) {
  if (!group || !tab) return;
  state.subtabs = { ...(state.subtabs || {}), [group]: tab };
  if (typeof document !== 'undefined' && typeof document.querySelectorAll === 'function') {
    document.querySelectorAll(`[data-subtab-group="${group}"][data-subtab]`).forEach((btn) => {
      const selected = btn.dataset.subtab === tab;
      btn.setAttribute('aria-selected', String(selected));
      btn.setAttribute('tabindex', selected ? '0' : '-1');
    });
    document.querySelectorAll(`[data-subtab-group="${group}"][data-subtab-pane]`).forEach((pane) => {
      pane.hidden = pane.dataset.subtabPane !== tab;
    });
  }
  const main = $('main');
  if (main) main.scrollTop = 0;
  if (persist) {
    try {
      sessionStorage.setItem(SUBTAB_STORE, JSON.stringify(state.subtabs));
    } catch { /* ignore */ }
  }
}

function revealWorkspaceSection(id, { focusId = '' } = {}) {
  const target = id ? $(id) : null;
  if (!target) return null;
  for (let node = target; node; node = node.parentElement) {
    if (node.dataset && node.dataset.subtabGroup && node.dataset.subtabPane) {
      setSubtab(node.dataset.subtabGroup, node.dataset.subtabPane);
    }
    if (node.tagName === 'DETAILS') node.open = true;
  }
  scrollMainToElement(target);
  const focusNode = (focusId && $(focusId))
    || (typeof target.querySelector === 'function' && target.querySelector('h2, h3, summary'))
    || target;
  if (focusNode && typeof focusNode.focus === 'function') {
    if (focusNode !== $(focusId) && typeof focusNode.hasAttribute === 'function' && !focusNode.hasAttribute('tabindex')) {
      focusNode.setAttribute('tabindex', '-1');
    }
    focusNode.focus({ preventScroll: true });
  }
  return target;
}

const ACTION_LABEL = {
  'launch-kimi': '启动 Kimi Work',
  'open-work': '打开 Kimi Work',
  'restart-kimi': '重启并连接 Kimi',
  'prepare-native': '准备连接环境',
  'remove-dns': '清理域名解析设置',
  'connect-kimi': '重新同步模型',
  'disconnect-models': '断开连接并还原',
  'check-upstream': '测试服务商连接',
  'apply-connections': '应用服务商配置',
  'account-capture': '保存当前账号',
  'account-begin-add': '添加账号',
  'account-complete-add': '保存新账号',
  'account-cancel-add': '恢复原账号',
  'account-switch': '切换账号',
  'account-remove': '移除账号',
  'set-swarm': '设置并行模式',
  'rebind-conversations': '更换会话模型',
  'auto-sync': '自动同步模型',
  'auto-takeover': '自动保持连接',
  'desktop-launcher': '桌面图标直连启动',
  'check-compatibility': 'Kimi 版本兼容检查',
  'recover-integration': '一键恢复连接',
};

const ACTION_STAGE_LABEL = {
  'redetect-install': '查找本机官方 Kimi',
  redetect_install: '查找本机官方 Kimi',
  'check-compatibility': '检查版本兼容性',
  check_compatibility: '检查版本兼容性',
  'prepare-byok': '准备本机连接环境',
  prepare_byok: '准备本机连接环境',
  'takeover-kimi': '连接官方 Kimi 窗口',
  takeover_kimi: '连接官方 Kimi 窗口',
  'import-models': '同步并确认第三方模型',
  import_models: '同步并确认第三方模型',
  'import-direct': '写入直连模型配置',
  import_direct: '写入直连模型配置',
};

const ACTION_STATE = {
  running: '进行中',
  prepared: '已准备',
  starting: '正在启动',
  'redetect-install': '正在查找官方 Kimi',
  'check-compatibility': '正在检查兼容性',
  'prepare-byok': '正在准备连接环境',
  'takeover-kimi': '正在连接官方 Kimi',
  'import-models': '正在同步第三方模型',
  'import-direct': '正在写入直连配置',
  'waiting-kimi-exit': '等待 Kimi 退出',
  'waiting-idle': '等待 Kimi 空闲',
  'waiting-quit': '等待 Kimi 正常退出',
  'waiting-login': '等待登录 Kimi',
  waiting_login: '等待登录 Kimi',
  'waiting-work': '等待 Kimi Work 就绪',
  'waiting-settings': '等待 Kimi 设置页打开',
  'waiting-unmanaged': '待重启并连接后同步',
  waiting_unmanaged: '待重启并连接后同步',
  'requires-restart': '需要重启 Kimi 生效',
  requires_restart: '需要重启 Kimi 生效',
  synced: '已同步',
  scheduled: '等待同步',
  syncing: '正在同步',
  deferred_offline: '打开 Kimi 时自动同步',
  idle: '已就绪',
  active: '已连接',
  inactive: '等待 Kimi 启动',
  cancelled: '已取消',
  done: '已完成',
  removed: '已断开',
  copied: '已复制',
  passed: '通过',
  verified: '兼容',
  incompatible: '不兼容',
  unavailable: '不可用',
  unverified: '未确认',
  failed: '未完成',
  interrupted: '已中断',
  'not-checked': '尚未检查',
};

const CONFIG_STATE = {
  ready: { tone: 'ok', word: '正常', note: '' },
  changed: { tone: 'warn', word: '已更改，等待重启生效', note: '配置文件已更新，当前后台仍在使用启动时的配置，重启后台即可生效。' },
  unavailable: { tone: 'bad', word: '无法读取', note: '暂时无法读取本地配置文件，已暂停保存以防丢失数据。' },
};

const RUNTIME_STATE = {
  'not-prepared': { tone: 'neutral', word: '等待初始化', note: '尚未准备子代理运行环境，打开一次 Kimi Work 后会自动完成。' },
  'waiting-launch': { tone: 'warn', word: '等待启动 Kimi', note: '配置已准备好，启动 Kimi Work 后就会生效。' },
  'pending-policy': { tone: 'warn', word: '等待加载', note: '新配置尚未被 Kimi Work 读取，新建对话后会生效。' },
  loaded: { tone: 'ok', word: '已生效', note: 'Kimi Work 已采用当前子代理配置。' },
  'heartbeat-stale': { tone: 'warn', word: '连接已超时', note: 'Kimi Work 长时间未响应，重开 Kimi Work 即可恢复。' },
  'policy-unavailable': { tone: 'bad', word: '配置读取失败', note: '无法读取子代理配置，请重新保存一次。' },
  unavailable: { tone: 'bad', word: '暂不可用', note: '当前无法连接到子代理运行状态，请稍后刷新。' },
  unsupported: { tone: 'bad', word: '当前 Kimi 版本暂不支持此项扩展', note: '无法在当前版本启用自动子代理配置；第三方主模型和思考翻译仍可正常使用。' },
  'scope-conflict': { tone: 'bad', word: '目录不匹配', note: '检测到 Kimi 数据目录不一致，请先关闭 Kimi 再从本软件启动。' },
  outdated: { tone: 'warn', word: 'Kimi 版本较旧', note: '当前 Kimi 版本较旧，建议升级到最新版 Kimi Work。' },
  conflict: { tone: 'bad', word: '存在配置冲突', note: '检测到其他配置文件冲突，未自动覆盖。请检查后重试。' },
  'file-applied': { tone: 'ok', word: '已写入配置', note: '已写入 Kimi Work 配置文件，在 Kimi Work 新建对话即可生效。' },
  'waiting-config': { tone: 'warn', word: '等待写入', note: '当前设置还未写入 Kimi Work 配置文件，请点击「保存设置」。' },
  restored: { tone: 'neutral', word: '已恢复默认', note: '已撤销子代理覆盖，Kimi Work 将使用默认设置。' },
  inherit: { tone: 'neutral', word: '跟随主模型', note: '子代理自动跟随当前聊天模型，无需额外设置。' },
  blocked: { tone: 'bad', word: '已暂停', note: '子代理配置处于暂停状态，请检查设置后重新保存。' },
  unverified: { tone: 'warn', word: '暂未确认支持', note: '无法确认当前 Kimi 版本是否支持多模型池，尚未修改配置。' },
};

const DIAG_REASON = {
  account_session_unavailable: '还没有连上 Kimi 登录窗口，请去「账号」页重启 Kimi 后再试。',
  account_session_page_timeout: 'Kimi 登录窗口响应超时，请去「账号」页重试一次。',
  account_session_unsupported: '当前 Kimi 登录页未能确认账号，请去「账号」页点「恢复原账号」。',
  account_session_sign_out_incomplete: '还没看到 Kimi 打开登录页，请先恢复原账号后再试。',
  account_switch_restore_failed: '上次切换未完成，原账号还未恢复，请前往「账号」页继续处理。',
  account_identity_unverified: '还没确认当前登录状态，请先在 Kimi 窗口完成登录再重试。',
  account_session_work_busy: 'Kimi Work 正在处理对话，请等当前回复结束后再操作账号。',
  account_work_busy: 'Kimi Work 正在处理对话，请等当前回复结束后再操作账号。',
  account_login_pending: '当前有正在添加的账号流程，请先完成保存或取消。',
  account_login_unchanged: '你当前登录的还是原来的账号，请在 Kimi 窗口换另一个账号后再保存。',
  configuration_unavailable: '暂时无法读取本地配置，请点击右上角「刷新」后重试。',
  upstream_http_error: '服务商返回了错误状态，请核对 API Key 与服务商额度。',
  upstream_connection_failed: '无法连接到服务商接口，请检查接口地址与网络连接。',
  upstream_catalog_invalid: '服务商返回的模型列表格式无法识别，请手动输入模型名称。',
  catalog_parser_missing: '缺少本机模型列表解析组件，请重启本软件后重试。',
  bundle_unavailable: '本机 Kimi 安装目录不可读，请确认已正确安装官方 Kimi。',
  probe_failed: '版本兼容检查未能完成，请点击「重新检查」再试一次。',
  native_byok_dns_unavailable: '本机辅助解析端口被占用，请重启后台服务或检查本机端口。',
  native_byok_dns_stop_failed: '本机辅助解析未能正常停止，可前往「设置 → 诊断排障」重启后台服务。',
  native_byok_intranet_unavailable: '本机域名解析尚未就绪，请点「重新同步模型」完成配置。',
  native_byok_reveal_failed: '自定义模型开关未能写入，请点「重新同步模型」重试。',
  setup_timeout: '等待系统授权超时，请在弹出的系统窗口完成授权后重试。',
  setup_authorization_failed: '系统管理员授权未通过，当前配置未被改动，请重试并允许授权。',
  setup_cancelled: '你取消了系统授权，当前配置保持不变，随时可点击重试。',
  invalid_setup_flag: '本地标记文件损坏，请点「重新同步模型」自动修复。',
  kimi_data_missing: '还没找到 Kimi 数据目录，请先打开一次官方 Kimi 并登录后再试。',
  setup_report_missing: '系统配置未返回确认结果，请刷新状态后重试。',
  unsupported_hosts_encoding: '系统 hosts 文件编码不受支持，未改动原文件。',
  hosts_verify_failed: '系统 hosts 写入后校验未通过，请重试或改用本机网关模式。',
  resolver_conflict: '检测到本机已有其他解析规则，未覆盖原设置，请检查后重试。',
  native_setup_failed: '连接环境准备未完成，请点击「一键恢复连接」重试。',
  kimi_quit_refused: 'Kimi 拒绝了自动退出请求。请先在 Kimi 窗口处理弹窗提示，再回来重试。',
  kimi_quit_unavailable: '未能自动退出 Kimi，请先手动关闭 Kimi 窗口，再点「启动 Kimi Work」。',
  kimi_quit_timeout: '等待 Kimi 退出超时，请确认 Kimi 窗口没有未关闭的弹窗后再试。',
  process_identity_unknown: '无法确认当前 Kimi 窗口状态，请先手动关闭 Kimi，再从这里启动。',
  official_profile_mismatch: '检测到 Kimi 数据目录与安装路径不一致，已暂停启动。请去「设置 → 诊断排障」检查。',
  work_storage_restore_conflict: 'Kimi Work 数据位置已被其他操作修改，已暂停覆盖，请先关闭 Kimi 后重试。',
  profile_mode_change_requires_exit: '切换运行方式前请先关闭当前 Kimi 窗口，再重新启动。',
  kimi_application_missing: '本机未找到官方 Kimi 桌面版，请先安装官方 Kimi 后再重试。',
  not_installed: '还没安装官方 Kimi 桌面版。请先安装并打开一次官方 Kimi，再回到这里连接。',
  application_not_found: '找不到官方 Kimi 启动入口，请重新安装官方 Kimi 后再试。',
  base_url_changed: '检测到本机网关地址变化，正在自动恢复与 Kimi 的连接。',
  existing_login_profile_invalid: '官方 Kimi 登录目录不可用，请先手动打开一次 Kimi 登录后再试。',
  existing_login_profile_unavailable: '未找到官方 Kimi 登录目录，请先打开一次官方 Kimi。',
  compat_model_sync_blocked: '当前 Kimi 版本暂未通过兼容检查，已暂停同步写入以防损坏配置，其他功能不受影响。请去「设置 → 更新与自启」检查兼容更新。',
  compat_account_switch_blocked: '当前 Kimi 版本暂未通过账号接口检查，已暂停切换写入，其他功能不受影响。请去「设置 → 更新与自启」检查兼容更新。',
  invalid_integration_mode: '请选择「本机网关模式」或「零网关直连模式」，当前模式未更改。',
  model_disconnect_failed: '断开连接未完成，请刷新状态后重试。',
  model_disconnect_feature_disabled: 'Kimi 自定义模型入口尚未就绪，请先点「重新同步模型」或重启 Kimi 后再试。',
  model_disconnect_no_account: '请先在 Kimi 窗口完成账号登录，再点击「断开连接并还原」。',
  model_disconnect_byok_not_ready: 'Kimi 模型服务尚未就绪，请稍等几秒或重启 Kimi 后再试。',
  model_disconnect_unsupported: '当前 Kimi 版本不支持自动断开，请升级官方 Kimi 后重试。',
  model_disconnect_contract_changed: 'Kimi 返回了未预期的接口结果，已暂停操作。请去「设置 → 诊断排障」导出诊断信息。',
  model_disconnect_source_conflict: 'Kimi 中的模型来源已被其他配置替换，已跳过以免误删。请先在 Kimi 设置中确认。',
  model_disconnect_not_verified: '已提交断开请求，但检查发现配置尚未完全清除，请刷新状态后重试。',
  model_disconnect_local_state_failed: 'Kimi 侧已清理，但本地记录尚未更新完成，请再点一次完成还原。',
  model_disconnect_deferred: '已提交断开请求，但 Kimi Work 正在处理对话。请等对话结束或重启 Kimi 后再点一次确认。',
  model_disconnect_apply_failed: '已从列表移除，但写入 Kimi 配置失败，请重启 Kimi 后重试。',
  model_disconnect_byok_source_stale: 'Kimi 模型配置状态已变化，请刷新页面后重试。',
  unmanaged_kimi_running: '检测到你是从桌面直接打开的 Kimi，尚未连接 KimiWork +。点击「重启并连接 Kimi」即可恢复使用。',
  official_kimi_already_running: '检测到你是从桌面直接打开的 Kimi，尚未连接 KimiWork +。点击「重启并连接 Kimi」即可恢复使用。',
  native_bridge_unavailable: '尚未与 Kimi 窗口建立连接，请点击「重启并连接 Kimi」重新连接。',
  native_bridge_waiting_work: 'Kimi 已打开，但 Work 页面还未加载完成。请在 Kimi 窗口切换到 Work 页面后再试。',
  native_bridge_waiting_settings: 'Kimi 设置页面加载超时，请确认 Kimi 窗口没有遮挡弹窗后重试。',
  native_bridge_settings_open_refused: '未能自动打开 Kimi 设置页，请确认 Kimi 窗口已登录且无弹窗后重试。',
  native_bridge_activation_refused: '未能自动切换到 Kimi Work 页面，请手动切到 Work 页面后重试。',
  native_bridge_timeout: '等待 Kimi 页面响应超时，请确认 Kimi 运行正常且未停留在登录弹窗后重试。',
  native_bridge_busy: 'Kimi 正在处理其他同步操作，请稍等几秒再试。',
  native_bridge_cancelled: '本次操作已取消。',
  native_bridge_contract_changed: '当前 Kimi 版本页面接口已更新，为保护数据已暂停写入。请去「设置 → 更新与自启」检查更新。',
  native_prepare_required: '首次连接需要一次系统授权。请点击「重新同步模型」并按提示允许。',
  native_import_waiting_login: '请先在打开的 Kimi 窗口完成账号登录，再点击重试。',
  native_import_no_account: '请先在 Kimi 窗口完成账号登录，再点击「重新同步模型」。',
  native_import_byok_not_ready: 'Kimi 模型服务正在初始化，请稍候或重启 Kimi 后点「重新同步模型」。',
  waiting_login: '请先在打开的 Kimi 窗口完成账号登录，再继续操作。',
  account_changed: '检测到 Kimi 切换了登录账号，请点击「重新同步模型」把模型带入新账号。',
  native_import_account_changed: '检测到 Kimi 切换了登录账号，请点击「重新同步模型」把模型带入新账号。',
  native_import_failed: '模型同步未能写入 Kimi，请稍后点「一键恢复连接」重试。',
  'native_import_feature-disabled': 'Kimi 的自定义模型入口尚未就绪，点击「一键恢复连接」即可自动修复并同步。',
  native_import_feature_disabled: 'Kimi 的自定义模型入口尚未就绪，点击「一键恢复连接」即可自动修复并同步。',
  native_import_account_unverified: '暂时无法确认当前 Kimi 登录账号，请先在 Kimi 窗口登录再重试。',
  native_import_page_reloaded: '操作期间 Kimi 页面发生了刷新，请重试一次即可。',
  native_import_busy: '已有模型同步正在进行，请稍候片刻。',
  native_import_not_verified: '同步请求已发出，但尚未确认生效，请刷新状态后重试。',
  native_import_requires_restart: '模型配置已写入，等当前对话结束后重启一次 Kimi 即可看到新模型。',
  native_import_store_changed: 'Kimi 配置在同步期间发生了变化，稍后会自动重试。',
  native_import_foreign_source: '检测到 Kimi 中已有其他来源的自定义模型，为防覆盖已暂停同步，请先在 Kimi 中核对。',
  native_import_provider_reset_failed: '修复期间 Kimi 配置发生了变化，请再点一次「重新同步模型」。',
  native_import_non_canonical_provider: '模型切换配置尚未修复完成，请点击「重新同步模型」重试。',
  native_import_apply_failed: '模型已提交但尚未完全生效，请稍后重试或重启一次 Kimi。',
  model_provider_reset_pending: '修复配置已提交，请等当前对话结束后重启一次 Kimi 完成生效。',
  kimi_process_state_unknown: '暂时无法确认 Kimi 的运行状态，请先手动关闭 Kimi，再从这里启动。',
  kimi_not_running: '官方 Kimi 当前未打开，请先点击「启动 Kimi Work」。',
  kimi_start_failed: '未能自动打开官方 Kimi，请检查 Kimi 是否安装完整，或手动打开后再重试。',
  conversation_rollback_failed: '会话恢复尚未完成，请前往顶部「会话」页刷新后重试。',
  conversation_kimi_restart_failed: 'Kimi 未能自动重开，请手动打开 Kimi Work 继续使用。',
  model_sync_write_blocked: '当前 Kimi 版本兼容检查未通过，已暂停模型写入，请前往「设置 → 更新与自启」检查更新。',
  disconnected: '已断开与 Kimi 的连接并恢复默认；你在本软件保存的服务商和模型仍保留，随时可重新同步。',
  kimi_start_cancelled: '已取消启动 Kimi。',
  kimi_stop_failed: '未能自动关闭当前 Kimi 窗口，请手动退出 Kimi 后再试。',
  kimi_user_data_dir_invalid: '官方 Kimi 数据目录路径无效，请前往「设置 → 诊断排障」检查。',
  kimi_user_data_dir_unavailable: '无法访问官方 Kimi 数据目录，请检查系统文件夹权限后重试。',
  platform_cannot_manage_child: '当前系统环境不支持自动拉起 Kimi，请先手动打开 Kimi。',
  translation_attach_failed: 'Kimi 启动后未能连接页面增强功能，请重试或重启 Kimi。',
  injection_payload_unavailable: '页面增强资源缺失，请重启本软件或重新安装后重试。',
  managed_child_unattached: '当前 Kimi 窗口尚未与 KimiWork + 建立连接，请点击「重启并连接 Kimi」。',
  native_bridge_failed: '与 Kimi 窗口通信中断，请确认 Kimi 运行正常后重试。',
  native_bridge_invalid_request: '操作请求参数已过期，请刷新页面后重试。',
  native_bridge_unauthorized: '与 Kimi 窗口的连接已过期，请点击「重启并连接 Kimi」重新建立连接。',
  work_activity_recent: 'Kimi Work 正在处理对话，等待空闲',
  gateway_requests_active: '当前仍有模型对话在进行，等待完成',
  settling: '正在等待 Kimi 启动完成',
  cooldown: '稍候片刻会自动重试',
  invalid_auto_takeover: '自动保持连接开关参数无效，请刷新后重试。',
  desktop_shortcut_absent: '未在桌面找到 Kimi 快捷方式，请确认桌面存在 Kimi 图标后再试。',
  desktop_shortcut_ambiguous: '桌面存在多个 Kimi 快捷方式，为免误改未自动处理。',
  shortcut_modified_conflict: '桌面 Kimi 快捷方式已被手动修改，为保安全未覆盖。',
  shortcut_foreign_target: '桌面 Kimi 快捷方式指向的不是官方 Kimi，未做修改。',
  darwin_launcher_conflict: '个人「应用程序」目录已有同名应用，为免覆盖未做修改。',
  desktop_launcher_unavailable: '当前环境暂不支持桌面图标直连启动设置。',
  operation_failed: '操作未能完成，请刷新状态或前往「设置 → 诊断排障」查看原因。',
};

const DIRECT_REASON = {
  direct_import_required: '直连设置已保存，正在等待后台同步到 Kimi。',
  direct_prepare_required: '直连模式需要先完成一次系统域名配置授权；请前往「设置 → 接入模式」点击「重新同步模型」。',
  direct_mode_unsupported: '当前 Kimi 版本较旧，不支持直连模式（需 3.2.28 及以上的新版自定义模型接口）。请升级 Kimi，或改用本机网关模式。',
  direct_preview_refused: 'Kimi 拒绝了本次直连写入，原有配置未被改动。请确认 Kimi 没有正在编辑模型，再点「重新同步模型」。',
  direct_no_eligible_models: '没有可用于直连的模型：请去「模型」页确保至少有一个已开启工具调用且已填 API Key 的模型。',
  direct_duplicate_endpoint: '多个模型使用了相同的服务商地址，直连模式只会保留其中一个；请去「模型」页核对后重新同步。',
  direct_missing_api_key: '有模型缺少 API Key，无法写入直连模式；请去「模型」页补齐后重新同步。',
  direct_import_failed: '本次直连配置未能写入 Kimi，现有配置未受影响；请稍后重试或去「设置 → 诊断排障」查看详情。',
  direct_gateway_disconnect_failed: '旧的网关配置尚未清理完成，请点「重新同步模型」完成收尾，完成前先不要退出后台服务。',
  direct_disconnect_failed: '旧的模型配置尚未清理完成，请点「重新同步模型」重试，并在 Kimi 窗口确认模型列表。',
  direct_foreign_source: 'Kimi 中已有其他来源的自定义模型，为避免覆盖已暂停同步，请先在 Kimi 中核对。',
  direct_catalog_too_large: '要同步的模型数量超过了 Kimi 单次上限，本次未写入；请减少勾选模型数量后重试。',
  models_removed: '检测到 Kimi 中缺少部分已勾选模型（可能因版本升级），请点击「重新同步模型」补齐。',
  route_cleanup_pending: '直连配置已生效，但旧的服务商配置尚未清理完成；请点「重新同步模型」完成收尾，完成前请保持后台运行。',
  direct_spec_missing: '当前没有可用于直连的模型，请前往「模型」页添加后重新同步。',
  foreign_source: 'Kimi 中已有其他来源的自定义模型，为避免覆盖已暂停同步，请先在 Kimi 中核对。',
  gateway_disconnect_failed: '旧的网关配置尚未清理完成，请点「重新同步模型」完成收尾，完成前先不要退出后台服务。',
  import_failed: 'Kimi 未接受本次直连写入，原有配置未被改动；请稍后重新同步。',
  models_missing: 'Kimi 中还缺少部分模型，请点击「重新同步模型」补齐。',
  contract_changed: '当前 Kimi 模型接口已变化，为保护数据未写入任何内容；请去「设置 → 更新与自启」检查更新。',
  byok_source_stale: '写入期间 Kimi 配置发生了变化，请点击「重新同步模型」重试。',
  native_import_direct_mode: '直连模式会把服务商地址和 API Key 写入 Kimi，对话请求不再经过本机网关。',
  native_import_gateway_mode: '已切回本机网关模式，后台会自动把 Kimi 恢复为通过本机网关调用模型。',
};

function normalizeReasonCode(code) {
  if (typeof code !== 'string' || !code) return '';
  let value = code;
  if (value.startsWith('native_import_')) value = value.slice('native_import_'.length);
  else if (value.startsWith('native_')) value = value.slice('native_'.length);
  return value.replace(/-/g, '_');
}

function directReasonText(code) {
  if (typeof code !== 'string' || !code) return '';
  if (DIRECT_REASON[code]) return DIRECT_REASON[code];
  const normalized = normalizeReasonCode(code);
  return normalized && DIRECT_REASON[normalized] ? DIRECT_REASON[normalized] : '';
}

const ERROR_HINT = {
  configuration_conflict: '配置刚刚在其他地方被更新，已自动刷新；你正在编辑的内容已保留，核对后再点保存即可。',
  configuration_changed: '配置文件已在外部被修改，请重启应用后继续保存。',
  configuration_unavailable: '暂时无法读取本机配置，请点击右上角「刷新」后重试。',
  configuration_apply_failed: '模型已保存，但后台运行配置未及时更新，请前往「设置 → 诊断排障」重启后台服务。',
  invalid_models: '模型参数填写有误，请检查模型名称、最大对话长度和思考档位。',
  protocol_conflict: '该模型名称与当前服务商的接口协议不匹配，请检查服务商协议设置。',
  invalid_base_url: '请填写以 https:// 开头的纯净网址（本机服务如 Ollama 可用 http://127.0.0.1），不要带账号密码或 ? 参数。',
  invalid_config: '配置格式有误，请检查端口与环境变量名称。',
  invalid_connection_config: '服务商配置不完整或包含不支持的字段，请核对后重新保存。',
  credentials_unavailable: '系统安全加密存储暂不可用，本次未保存。请检查应用数据目录权限后重试。',
  credentials_readback_failed: '新 API Key 保存后校验未通过，原配置已保留，请重试一次。',
  credential_keychain_locked: '系统钥匙串已锁定，请先在 macOS 中解锁钥匙串，再回来重新保存 API Key。',
  credential_keychain_unavailable: '当前系统会话无法访问钥匙串，请检查应用权限后重新保存。',
  credential_session_unavailable: '后台服务无法弹出系统授权窗口，请从 KimiWork + 主窗口重新保存。',
  credential_authorization_required: '读取已保存的 API Key 需要系统授权，请去「模型」页点击「授权并迁移旧密钥」。',
  credential_authorization_cancelled: '你取消了系统授权，API Key 未保存，原有配置不受影响。',
  credential_authorization_failed: '系统未通过授权，API Key 未保存，原有配置不受影响。',
  credential_store_corrupt: '这条已保存的 API Key 数据损坏，请重新输入 API Key 并保存。',
  credential_master_key_invalid: '本机加密主密钥缺失或无效，原文件已保留未覆盖。请勿删除数据目录，尝试从备份恢复。',
  credential_readback_mismatch: '新 API Key 保存后验证不一致，未生效数据已清理。请重试，若仍失败请重启后台服务。',
  credential_interaction_not_restored: '系统安全存储状态未恢复，请去「设置 → 诊断排障」重启后台服务后重试。',
  credential_store_failed: '系统安全加密存储操作未完成，API Key 未保存，请稍后重试。',
  panel_action_busy: '上一项操作还在进行中，请等它完成后再试。',
  operation_busy: '上一项操作还在进行中，请稍候再试。',
  panel_action_conflict: '这条操作已提交过，请刷新页面查看最新状态。',
  panel_action_limit: '操作过于频繁，请稍等几秒后再试。',
  panel_receipt_conflict: '状态记录出现冲突，请刷新页面后重试。',
  panel_stopping: '后台服务正在停止，请稍候。',
  origin_refused: '页面来源校验未通过，请从 KimiWork + 应用窗口或菜单栏托盘重新打开。',
  json_required: '提交的数据格式不被接受，请刷新页面后重试。',
  request_too_large: '一次提交的模型数量过多，请减少单次保存数量后重试。',
  invalid_panel_action: '操作请求已失效，请刷新页面后重试。',
  apply_connections_unavailable: '服务商配置已保存，但当前后台暂不支持自动生效，请重启后台服务。',
  apply_unavailable: '服务商配置已保存，但当前后台暂不支持自动生效，请重启后台服务。',
  service_unavailable: '后台服务当前未运行，配置已保存但尚未生效。请前往「设置 → 诊断排障」重启后台服务。',
  unmanaged_service: '当前后台服务非自动管理模式，无法热重载配置，请手动重启后台服务。',
  invalid_subagent_policy: '子代理设置格式有误，请重新选择模式与模型。',
  invalid_subagent_pool: '多模型池需要 1–32 个不重复的模型，且每个模型需填写单行用途说明。',
  invalid_subagent_roles: '角色分配无效，请确认所选模型均已开启工具调用且在候选池中。',
  invalid_subagent_description: '用途说明需为单行文字，且不超过 1000 字。',
  subagent_pool_default_required: '默认子代理模型必须位于候选池列表中。',
  subagent_model_unavailable: '所选模型已不在当前启用列表中，请重新选择一个模型。',
  subagent_model_tools_required: '这个模型暂未开启工具调用能力，无法担任子代理。请先在「模型」页编辑开启。',
  subagent_model_in_use: '子代理正在使用这个模型，请先到「模型 → 子代理角色」更换目标，再来修改。',
  subagent_policy_owner_conflict: '检测到有重复运行的实例，请关闭多余窗口或重启后台服务。',
  subagent_policy_unavailable: '暂时无法读取子代理配置，请前往「设置 → 诊断排障」重启后台服务。',
  subagent_policy_apply_failed: '子代理设置已保存，但尚未同步到 Kimi，请稍后刷新检查。',
  invalid_subagent_effort: '这个模型暂不支持你选择的思考深度，请换一个档位或选「自动」。',
  invalid_integration_mode: '请选择「本机网关模式」或「零网关直连模式」，当前模式未更改。',
  invalid_auto_takeover: '自动保持连接开关参数无效，请刷新页面后重试。',
  model_disconnect_failed: '断开连接未完成，请刷新状态后重试。',
  model_disconnect_feature_disabled: 'Kimi 自定义模型入口尚未就绪，请先点「重新同步模型」或重启 Kimi 后再试。',
  model_disconnect_no_account: '请先在 Kimi 窗口完成账号登录，再点击「断开连接并还原」。',
  model_disconnect_byok_not_ready: 'Kimi 模型服务尚未就绪，请稍候或重启 Kimi 后再试。',
  model_disconnect_unsupported: '当前 Kimi 版本不支持自动断开，请升级官方 Kimi 后重试。',
  model_disconnect_contract_changed: 'Kimi 返回了未预期的接口结果，已暂停操作。请去「设置 → 诊断排障」导出诊断信息。',
  model_disconnect_source_conflict: 'Kimi 中的模型来源已被其他配置替换，未自动删除，请先在 Kimi 设置中核对。',
  model_disconnect_not_verified: '已提交断开请求，但检查发现配置尚未完全清除，请刷新状态后重试。',
  model_disconnect_local_state_failed: 'Kimi 侧已清理，但本地记录尚未更新完成，请再点一次完成还原。',
  model_disconnect_deferred: '已提交断开请求，但 Kimi Work 正在处理对话。请等对话结束或重启 Kimi 后再点一次确认。',
  model_disconnect_apply_failed: '已从列表移除，但写入 Kimi 配置失败，请重启 Kimi 后重试。',
  model_disconnect_byok_source_stale: 'Kimi 模型配置状态已变化，请刷新页面后重试。',
};

const POLICY_MODE_WORD = { inherit: '跟随主模型', force: '固定一个模型', pool: '按角色 / 模型池', blocked: '已暂停' };
const POLICY_TRANSPORT_WORD = { 'native-config': '本地配置文件' };

const dom = {
  shell: $('shell'),
  gate: $('gate'),
  gateTitle: $('gate-title'),
  gateLede: $('gate-lede'),
  gateNote: $('gate-note'),
  gateActions: $('gate-actions'),
  gateRetry: $('gate-retry'),

  conn: $('conn'),
  connText: $('conn-text'),
  connRetry: $('conn-retry'),
  restartBanner: $('restart-banner'),
  restartBannerText: $('restart-banner-text'),
  restartBannerLink: $('restart-banner-link'),
  budgetBanner: $('budget-banner'),
  budgetBannerText: $('budget-banner-text'),
  updateBanner: $('update-banner'),
  updateBannerText: $('update-banner-text'),
  updateBannerPrimary: $('update-banner-primary'),
  updateBannerNotes: $('update-banner-notes'),
  updateBannerDismiss: $('update-banner-dismiss'),
  hotpatchBanner: $('hotpatch-banner'),
  hotpatchBannerText: $('hotpatch-banner-text'),
  hotpatchBannerApply: $('hotpatch-banner-apply'),
  hotpatchBannerOpen: $('hotpatch-banner-open'),
  hotpatchBannerDismiss: $('hotpatch-banner-dismiss'),
  compatCheckUpdates: $('compat-check-updates'),
  compatCopyFingerprint: $('compat-copy-fingerprint'),

  opbar: $('opbar'),
  opbarDot: $('opbar-dot'),
  opbarName: $('opbar-name'),
  opbarNote: $('opbar-note'),

  viewTitle: $('view-title'),
  viewLede: $('view-lede'),
  sync: $('sync'),
  refresh: $('refresh'),

  navOverview: $('nav-overview'),
  navModels: $('nav-models'),
  navConversations: $('nav-conversations'),
  navAccounts: $('nav-accounts'),
  navUsage: $('nav-usage'),
  navMaintenance: $('nav-maintenance'),
  navModelCount: $('nav-model-count'),
  navUpdateDot: $('nav-update-dot'),

  railGatewayDot: $('rail-gateway-dot'),
  railGatewayText: $('rail-gateway-text'),
  railGatewayUrl: $('rail-gateway-url'),
  theme: $('theme'),

  factGatewayDot: $('fact-gateway-dot'),
  factGateway: $('fact-gateway'),
  factGatewayUrl: $('fact-gateway-url'),
  overviewSwitchMode: $('overview-switch-mode'),
  factModels: $('fact-models'),
  factModelsSub: $('fact-models-sub'),
  overviewOpenModels: $('overview-open-models'),
  overviewOpenSubagents: $('overview-open-subagents'),
  overviewSubagentsDot: $('overview-subagents-dot'),
  overviewSubagentsValue: $('overview-subagents-value'),
  overviewSubagentsNote: $('overview-subagents-note'),
  overviewOpenUsage: $('overview-open-usage'),
  quickstartGuide: $('quickstart-guide'),
  quickstartProgress: $('quickstart-progress'),
  quickstartToggle: $('quickstart-toggle'),
  quickstartDismiss: $('quickstart-dismiss'),
  quickstartSteps: $('quickstart-steps'),
  overviewTodayRequests: $('overview-today-requests'),
  overviewTodayTokens: $('overview-today-tokens'),
  overviewWorkFoot: $('overview-work-foot'),
  overviewRecoverBtn: $('overview-recover-btn'),
  overviewIssueCard: $('overview-issue-card'),
  overviewIssueDot: $('overview-issue-dot'),
  overviewIssueTitle: $('overview-issue-title'),
  overviewIssueNote: $('overview-issue-note'),
  overviewIssueAction: $('overview-issue-action'),
  overviewIssueSecondary: $('overview-issue-secondary'),
  factConfigDot: $('fact-config-dot'),
  factConfig: $('fact-config'),
  factConfigFile: $('fact-config-file'),

  factConnections: $('fact-connections'),
  factConnectionsSub: $('fact-connections-sub'),

  metricRequests: $('metric-requests'),
  metricFailures: $('metric-failures'),
  metricUptime: $('metric-uptime'),
  recentBody: $('recent-body'),
  recentEmpty: $('recent-empty'),

  modelQ: $('model-q'),
  modelQClear: $('model-q-clear'),
  filterAll: $('filter-all'),
  filterVision: $('filter-vision'),
  filterTools: $('filter-tools'),
  filterReasoning: $('filter-reasoning'),
  modelCount: $('model-count'),
  modelNew: $('model-new'),
  workbench: $('workbench'),
  modelBody: $('model-body'),
  modelTableWrap: $('model-table-wrap'),
  modelEmpty: $('model-empty'),
  modelEmptyTitle: $('model-empty-title'),
  modelEmptyNote: $('model-empty-note'),
  modelEmptyReset: $('model-empty-reset'),
  inspector: $('inspector'),
  inspectorTitle: $('inspector-title'),
  inspectorClose: $('inspector-close'),
  modelForm: $('model-form'),
  mUpstream: $('m-upstream'),
  mUpstreamHint: $('m-upstream-hint'),
  mConnection: $('m-connection'),
  mConnectionHint: $('m-connection-hint'),
  mCandidates: $('m-candidates'),
  mSourceField: $('m-source-field'),
  mAdvanced: $('model-advanced-details'),
  mContextHint: $('m-context-hint'),
  mBudgetGroup: $('m-budget-group'),
  mName: $('m-name'),
  mContext: $('m-context'),
  mOutput: $('m-output'),
  mTools: $('m-tools'),
  mReasoning: $('m-reasoning'),
  mVision: $('m-vision'),
  mVideo: $('m-video'),
  modelProviderFilters: $('model-provider-filters'),
  mEffortField: $('m-effort-field'),
  mEffortGroup: $('m-effort-group'),
  mEfforts: $('m-efforts'),
  mEffortChips: $('m-effort-chips'),
  mUpstreamProtocolField: $('m-upstream-protocol-field'),
  mUpstreamProtocolGroup: $('m-upstream-protocol-group'),
  mDefault: $('m-default'),
  mDefaultField: $('m-default-field'),
  mPriceInput: $('m-price-input'),
  mPriceOutput: $('m-price-output'),
  mPriceCached: $('m-price-cached'),
  mPriceWrite: $('m-price-write'),
  mFailoverRows: $('m-failover-rows'),
  mFailoverAdd: $('m-failover-add'),
  mFailoverCount: $('m-failover-count'),
  modelErrors: $('model-errors'),
  modelCancel: $('model-cancel'),
  modelSave: $('model-save'),
  modelSaveNote: $('model-save-note'),

  restartPanel: $('restart-panel'),
  restartState: $('restart-state'),
  restartFile: $('restart-file'),
  restartHead: $('restart-head'),
  applyButton: $('apply-connections'),
  applyVerdict: $('apply-verdict'),
  applyVerdictDot: $('apply-verdict-dot'),
  applyVerdictWord: $('apply-verdict-word'),
  applyVerdictNote: $('apply-verdict-note'),

  onboardPreset: $('ob-preset'),
  onboardPresetQuery: $('ob-preset-q'),
  onboardPresetChips: $('ob-preset-chips'),
  onboardPresetFilterHint: $('ob-preset-filter-hint'),
  onboardPresetHint: $('ob-preset-hint'),
  onboardGatewayHint: $('ob-gateway-hint'),
  onboardKey: $('ob-key'),
  onboardKeyLabel: $('ob-key-label'),
  onboardKeyHint: $('ob-key-hint'),
  onboardBase: $('ob-base'),
  onboardName: $('ob-name'),
  onboardId: $('ob-id'),
  onboardProtocolGroup: $('ob-protocol-group'),
  onboardProtocolHint: $('ob-protocol-hint'),
  onboardDiscover: $('ob-discover'),
  onboardRecommended: $('ob-recommended'),
  onboardRecommendedHint: $('ob-recommended-hint'),
  onboardDiscoverState: $('ob-discover-state'),
  onboardCatalogue: $('ob-catalogue'),
  onboardCatalogueCount: $('ob-catalogue-count'),
  onboardCatalogueNote: $('ob-catalogue-note'),
  onboardCustomModelId: $('ob-custom-model-id'),
  onboardCustomModelAdd: $('ob-custom-model-add'),
  onboardModels: $('ob-models'),
  onboardModelQuery: $('ob-model-q'),
  onboardSelectAll: $('ob-select-all'),
  onboardSelectFeatured: $('ob-select-featured'),
  onboardModelsEmpty: $('ob-models-empty'),
  onboardBatchContext: $('ob-batch-context'),
  onboardBatchContextApply: $('ob-batch-context-apply'),
  onboardErrors: $('ob-errors'),
  onboardSaveErrors: $('ob-save-errors'),
  onboardDraft: $('ob-draft'),
  onboardSave: $('ob-save'),
  onboardSteps: $('onboard-steps'),
  onboardVerdict: $('ob-verdict'),
  onboardVerdictDot: $('ob-verdict-dot'),
  onboardVerdictWord: $('ob-verdict-word'),
  onboardVerdictNote: $('ob-verdict-note'),
  onboardLaunch: $('ob-launch'),
  onboardLaunchHint: $('ob-launch-hint'),
  onboardRetryApply: $('ob-retry-apply'),
  onboardAdvancedFields: $('ob-advanced-fields'),
  onboardProbeResult: $('ob-probe-result'),
  onboardDisclosure: $('onboard-disclosure'),
  handoff: $('handoff'),

  connsUnavailable: $('conns-unavailable'),
  connsList: $('conns-list'),
  connsEmpty: $('conns-empty'),
  connsErrors: $('conns-errors'),
  connsAdd: $('conns-add'),
  connEditor: $('conn-editor'),
  connEditorTitle: $('conn-editor-title'),
  connEditorErrors: $('conn-editor-errors'),
  connEditorClose: $('conn-editor-close'),
  connEditorCancel: $('conn-editor-cancel'),
  connEditorApply: $('conn-editor-apply'),
  connEditorTest: $('conn-editor-test'),
  ceGotoModelsRow: $('ce-goto-models-row'),
  ceGotoModels: $('ce-goto-models'),
  providerModal: $('provider-modal'),
  providerModalTitle: $('provider-modal-title'),
  providerModalSub: $('provider-modal-sub'),
  providerModalClose: $('provider-modal-close'),
  pmProviderSelect: $('pm-provider-select'),
  pmTabs: $('pm-tabs'),
  pmTabModels: $('pm-tab-models'),
  pmTabSettings: $('pm-tab-settings'),
  pmPaneModels: $('pm-pane-models'),
  pmPaneSettings: $('pm-pane-settings'),
  pmModelsHost: $('pm-models-host'),
  pmManualCustomModel: $('pm-manual-custom-model'),
  ceName: $('ce-name'),
  ceId: $('ce-id'),
  cePreset: $('ce-preset'),
  cePresetHint: $('ce-preset-hint'),
  ceBase: $('ce-base'),
  ceKey: $('ce-key'),
  ceKeyHint: $('ce-key-hint'),
  ceProxyPolicy: $('ce-proxy-policy'),
  ceProtoAuto: $('ce-proto-auto'),
  ceChat: $('ce-chat'),
  ceResponses: $('ce-responses'),
  ceAnthropic: $('ce-anthropic'),
  ceAdvanced: $('ce-advanced'),
  ceProbeResult: $('ce-probe-result'),
  ceProtocolHint: $('ce-protocol-hint'),

  picker: $('picker'),
  pickerTitle: $('picker-title'),
  pickerLede: $('picker-lede'),
  pickerClose: $('picker-close'),
  pickerQ: $('picker-q'),
  pickerScan: $('picker-scan'),
  pickerState: $('picker-state'),
  pickerNote: $('picker-note'),
  pickerList: $('picker-list'),
  pickerEmpty: $('picker-empty'),
  pickerEmptyTitle: $('picker-empty-title'),
  pickerEmptyNote: $('picker-empty-note'),

  saModes: $('sa-modes'),
  modeInherit: $('mode-inherit'),
  modeForce: $('mode-force'),
  modePool: $('mode-pool'),
  saCapabilityNote: $('sa-capability-note'),
  saCapabilityNextRow: $('sa-capability-next-row'),
  saCapabilityNext: $('sa-capability-next'),
  saForceFields: $('sa-force-fields'),
  saPoolFields: $('sa-pool-fields'),
  saRoleGrid: $('sa-role-grid'),
  saRoleDefault: $('sa-role-default'),
  saRolePlan: $('sa-role-plan'),
  saRoleCoder: $('sa-role-coder'),
  saRoleExplore: $('sa-role-explore'),
  saRoleNote: $('sa-role-note'),
  saPoolAdvanced: $('sa-pool-advanced'),
  saModel: $('sa-model'),
  saModelHint: $('sa-model-hint'),
  saEffort: $('sa-effort'),
  saEffortHint: $('sa-effort-hint'),
  saPoolDefault: $('sa-pool-default'),
  saPoolAdd: $('sa-pool-add'),
  saPoolDesc: $('sa-pool-desc'),
  saPoolAppend: $('sa-pool-append'),
  saPoolCount: $('sa-pool-count'),
  saPoolErrors: $('sa-pool-errors'),
  saPoolList: $('sa-pool-list'),
  saWarning: $('sa-warning'),
  saErrors: $('sa-errors'),
  saDraft: $('sa-draft'),
  saReset: $('sa-reset'),
  saSave: $('sa-save'),
  saSavedMode: $('sa-saved-mode'),
  saSavedSub: $('sa-saved-sub'),
  saPolicyMode: $('sa-policy-mode'),
  saPolicySub: $('sa-policy-sub'),
  rtStateDot: $('rt-state-dot'),
  rtState: $('rt-state'),
  rtSub: $('rt-sub'),
  saVerdictDot: $('sa-verdict-dot'),
  saVerdictWord: $('sa-verdict-word'),
  saVerdictNote: $('sa-verdict-note'),
  saObservedNote: $('sa-observed-note'),

  nativeRemote: $('native-remote'),
  nativeRemoteDot: $('native-remote-dot'),
  nativeRemoteWord: $('native-remote-word'),
  nativeRemoteNote: $('native-remote-note'),

  integrationModeGroup: $('integration-mode-group'),
  modeGateway: $('mode-gateway'),
  modeDirect: $('mode-direct'),
  integrationModeState: $('integration-mode-state'),
  integrationModeConfirm: $('integration-mode-confirm'),
  integrationModeConfirmText: $('integration-mode-confirm-text'),
  integrationModeCancel: $('integration-mode-cancel'),
  integrationModeSubmit: $('integration-mode-submit'),
  autoTakeoverEnabled: $('auto-takeover-enabled'),
  autoTakeoverState: $('auto-takeover-state'),
  desktopLauncherRow: $('desktop-launcher-row'),
  desktopLauncherTitle: $('desktop-launcher-title'),
  desktopLauncherDesc: $('desktop-launcher-desc'),
  desktopLauncherEnabled: $('desktop-launcher-enabled'),
  desktopLauncherReveal: $('desktop-launcher-reveal'),
  directModeNotice: $('direct-mode-notice'),
  directModeSupport: $('direct-mode-support'),
  directModeHosts: $('direct-mode-hosts'),
  directModeBypassed: $('direct-mode-bypassed'),
  directModeSkipped: $('direct-mode-skipped'),
  nativeSync: $('native-sync'),
  nativeSyncLabel: $('native-sync-label'),
  factGatewayMode: $('fact-gateway-mode'),

  updCurrent: $('upd-current'),
  updCurrentSub: $('upd-current-sub'),
  hpPanel: $('hotpatch-panel'),
  hpCurrent: $('hp-current'),
  hpScopes: $('hp-scopes'),
  hpDot: $('hp-dot'),
  hpStatus: $('hp-status'),
  hpNotes: $('hp-notes'),
  hpError: $('hp-error'),
  hpCheck: $('hp-check'),
  hpApply: $('hp-apply'),
  hpRollback: $('hp-rollback'),

  convGuide: $('conv-guide'),
  convGuideText: $('conv-guide-text'),
  convRefresh: $('conv-refresh'),
  convStatus: $('conv-status'),
  convResult: $('conv-result'),
  convQ: $('conv-q'),
  convCount: $('conv-count'),
  convList: $('conv-list'),
  convEmpty: $('conv-empty'),
  convEmptyNote: $('conv-empty-note'),
  convMigrationTip: $('conv-migration-tip'),
  convMigrationText: $('conv-migration-text'),
  convMigrateAll: $('conv-migrate-all'),
  convBatch: $('conv-batch'),
  convBatchClear: $('conv-batch-clear'),
  convBatchModel: $('conv-batch-model'),
  convBatchEffort: $('conv-batch-effort'),
  convBatchGo: $('conv-batch-go'),
  convBatchMigrate: $('conv-batch-migrate'),
  convBatchNote: $('conv-batch-note'),
  convConfirm: $('conv-confirm'),
  convConfirmText: $('conv-confirm-text'),
  convConfirmSubmit: $('conv-confirm-submit'),
  convConfirmCancel: $('conv-confirm-cancel'),

  toast: $('toast'),
  syncPill: $('sync-pill'),
  syncPillText: $('sync-pill-text'),
  sidebarSkinSwitch: $('sidebar-skin-switch'),
  onboardModalClose: $('ob-modal-close'),
  onboardKimiCodeHint: $('ob-kimi-code-hint'),
  onboardBatchPresets: $('ob-batch-presets'),
  workspaceRecover: $('workspace-recover'),
  workspaceSyncBox: $('workspace-sync'),
  nativeRestoreBtn: $('native-restore-btn'),
  nativeDisconnectBtn: $('native-disconnect-btn'),
  contextPresets: $('context-presets'),
  contextPolicyStatus: $('context-policy-status'),
  appearanceThemeGroup: $('appearance-theme-group'),
  appearanceSkinGroup: $('appearance-skin-group'),
  cmdkOpen: $('cmdk-open'),
  cmdkBackdrop: $('cmdk-backdrop'),
  cmdkInput: $('cmdk-input'),
  cmdkList: $('cmdk-list'),
  overviewOpenAccounts: $('overview-open-accounts'),
};

const state = {
  key: null,
  etag: '',
  data: null,
  view: 'overview',
  subtabs: {},
  subagentModeCache: { force: null, pool: null },
  guideCollapsed: null,
  query: '',
  filter: 'all',
  providerFilter: '',
  modelSpeed: {},
  editor: null,
  deleteId: null,
  conns: { base: null, baseRevision: null, baseEntity: null, dirty: false, editing: null, draft: null, errors: [] },
  connDeleteId: null,
  connDeletingId: null,
  connPicker: { connectionId: null, loading: false, saving: false, query: '', models: [], selectedIds: [], baseSavedIds: [], error: '', sourceNote: '', seq: 0 },
  providerModal: { open: false, connectionId: null, tab: 'models' },
  connCatalogCache: {},
  connChecks: {},
  connUpstreamProtocols: {},
  picker: { open: false, models: null, query: '', state: null, checkedAt: null, source: null, reason: null, busy: false, seq: 0, hint: null, scope: null },
  onboard: { discovery: null, discoveryFor: null, seq: 0, busy: false, saving: false, touched: false, query: '', presetQuery: '', saveErrors: [], protocol: null, protocolMode: 'auto', upstreamProtocol: '', protocolTouched: false, probeResult: null },
  applyUnsupported: false,
  applyRefusal: null,
  providers: null,
  modelsSaving: false,
  connsSaving: false,
  draft: null,
  draftDirty: false,
  draftBaseRevision: null,
  draftBaseEntity: null,
  subagentSaving: false,
  subagentErrors: [],
  reachable: null,
  integrationModeConfirm: null,
  autoTakeoverSaving: false,
  desktopLauncherSaving: false,
  pendingAction: null,
  pendingOpId: null,
  lastSync: null,
  diagnosticsExporting: false,
  diagnosticsExportError: '',
  diagnosticsExportPath: '',
  pendingService: null,
  composing: false,
  disconnectConfirm: null,
  dismissedBanners: {},
  dirtyViews: new Set(),
  timer: null,
  stateReadSeq: 0,
  stateReadEpoch: 0,
  overviewToday: { key: null, requests: null, totalTokens: null, loading: false, fetchedAt: 0, requestCount: -1 },
  overviewIssueAction: null,
  overviewIssueSecondaryAction: null,
  hotpatchBusy: false,
  hotpatchPendingAction: null,
  toastTimer: null,
  started: false,
  actionButtons: [],
  lastFocusUpdateCheckAt: 0,
  initialUpdateCheckDone: false,
  conversations: {
    list: null, loading: false, error: '', query: '', stale: false, pending: false,
    targets: {}, efforts: {}, selected: [], noConfirm: false, result: '', confirm: null, rowConfirm: null,
    bodySearch: false, bodySearching: false, bodyMatches: null, exportKey: '', rebindKey: '',
  },
};

/* ---------- key ---------- */

function readKey() {
  let key = null;
  const raw = window.location.hash || '';
  if (raw.length > 1) {
    const params = new URLSearchParams(raw.slice(1));
    key = params.get('key');
  }
  if (key) {
    try { sessionStorage.setItem(KEY_STORE, key); } catch { /* ignore */ }
    history.replaceState(null, '', window.location.pathname + window.location.search);
    return key;
  }
  try {
    return sessionStorage.getItem(KEY_STORE);
  } catch {
    return null;
  }
}

function clearKey() {
  try { sessionStorage.removeItem(KEY_STORE); } catch { /* ignore */ }
  state.key = null;
  state.etag = '';
  state.stateReadEpoch++;
}

/* ---------- api ---------- */

class ApiError extends Error {
  constructor(message, code, status) {
    super(message);
    this.code = code;
    this.status = status;
  }
}

async function parseErrorResponse(res) {
  let payload = null;
  const type = res.headers?.get?.('content-type') || '';
  if (type.includes('application/json')) {
    try { payload = await res.json(); } catch { payload = null; }
  }
  const code = payload && payload.error && payload.error.code;
  const message = payload && payload.error && payload.error.message;
  const error = new ApiError(ERROR_HINT[code] || directReasonText(code) || message || '请求未能完成，请稍后重试。', code || 'http_' + res.status, res.status);
  error.saved = Boolean(payload && payload.error && payload.error.saved);
  error.reason = payload && payload.error && payload.error.reason;
  if (Array.isArray(payload && payload.error && payload.error.models)) error.models = payload.error.models;
  if (payload && payload.error && typeof payload.error.detail === 'string') error.detail = payload.error.detail;
  return error;
}

async function request(path, { method = 'GET', body, headers: extraHeaders, signal } = {}) {
  if (!state.key) throw new ApiError('缺少面板访问授权，请从应用窗口重新打开。', 'NO_KEY', 0);
  const headers = { Authorization: 'Bearer ' + state.key, ...(extraHeaders || {}) };
  if (body !== undefined) headers['Content-Type'] = 'application/json';

  let res;
  try {
    res = await fetch(path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      cache: 'no-store',
      credentials: 'omit',
      redirect: 'error',
      ...(signal ? { signal } : {}),
    });
  } catch (err) {
    if (err && err.name === 'AbortError') throw new ApiError('请求已取消', 'ABORTED', 0);
    throw new ApiError('暂未连上 KimiWork + 后台服务，请稍后重试。', 'NETWORK', 0);
  }

  if (res.status === 401) throw new ApiError('页面会话已过期，请从托盘重新打开窗口。', 'unauthorized', 401);
  if (!res.ok) throw await parseErrorResponse(res);

  let payload = null;
  const type = res.headers?.get?.('content-type') || '';
  if (type.includes('application/json')) {
    try { payload = await res.json(); } catch { payload = null; }
  }
  return payload;
}

/* 条件状态拉取：携带 If-None-Match，命中 304 Not Modified 时零解析、零渲染。 */
async function fetchStateSnapshot({ etag = state.etag, signal } = {}) {
  if (!state.key) throw new ApiError('缺少面板访问授权，请从应用窗口重新打开。', 'NO_KEY', 0);
  const headers = { Authorization: 'Bearer ' + state.key };
  if (etag) headers['If-None-Match'] = etag;

  let res;
  try {
    res = await fetch(API.state, {
      method: 'GET',
      headers,
      cache: 'no-store',
      credentials: 'omit',
      redirect: 'error',
      ...(signal ? { signal } : {}),
    });
  } catch (err) {
    if (err && err.name === 'AbortError') throw new ApiError('请求已取消', 'ABORTED', 0);
    throw new ApiError('暂未连上 KimiWork + 后台服务，请稍后重试。', 'NETWORK', 0);
  }

  if (res.status === 401) throw new ApiError('页面会话已过期，请从托盘重新打开窗口。', 'unauthorized', 401);
  const nextEtag = res.headers?.get?.('etag') || res.headers?.get?.('ETag') || '';
  if (res.status === 304) {
    return { notModified: true, etag: nextEtag || etag, data: null };
  }
  if (!res.ok) throw await parseErrorResponse(res);

  let payload = null;
  const type = res.headers?.get?.('content-type') || '';
  if (type.includes('application/json')) {
    try { payload = await res.json(); } catch { payload = null; }
  }
  return { notModified: false, etag: nextEtag, data: payload };
}

/* ---------- theme and window chrome ---------- */

const THEME_PREFIX = 'kimi-work-plus:theme:';
const THEME_TOKENS = Object.freeze({ light: 'light', dark: 'dark', auto: 'auto' });

function postWailsMessage(message) {
  if (typeof message !== 'string' || !message) return false;
  try {
    if (globalThis.webkit?.messageHandlers?.external?.postMessage) {
      globalThis.webkit.messageHandlers.external.postMessage(message);
      return true;
    }
    if (globalThis.chrome?.webview?.postMessage) {
      globalThis.chrome.webview.postMessage(message);
      return true;
    }
  } catch { /* ignore */ }
  return false;
}

function reportTheme(mode) {
  const token = THEME_TOKENS[mode] || 'auto';
  const title = THEME_PREFIX + token;
  if (document.title !== title) document.title = title;
  postWailsMessage('wails:event:emit:kwp:theme:' + token);
}

function reportSkin(skin) {
  const token = skin === 'classic' ? 'classic' : 'kimi';
  postWailsMessage('wails:event:emit:kwp:skin:' + token);
}

function isMastheadDragTarget(target) {
  if (!target || typeof target.closest !== 'function') return false;
  if (!target.closest('.masthead')) return false;
  return !target.closest('button, a, input, select, textarea, summary, label, .plus-account-bar, .theme-field, [data-no-drag="true"]');
}

function syncPlatformShortcuts() {
  const root = typeof document !== 'undefined' ? document.documentElement : null;
  const platAttr = root?.dataset?.platform || '';
  const navPlat = (typeof navigator !== 'undefined' && (navigator.platform || navigator.userAgent)) || '';
  const isMac = platAttr ? platAttr === 'mac' : /mac/i.test(navPlat);
  const label = isMac ? '⌘K' : 'Ctrl+K';
  const kbd = $('cmdk-shortcut-kbd');
  if (kbd && kbd.textContent !== label) kbd.textContent = label;
  const foot = $('cmdk-foot-shortcut');
  const footLabel = label + ' 随时唤出';
  if (foot && foot.textContent !== footLabel) foot.textContent = footLabel;
}

function initWindowChrome() {
  const root = document.documentElement;
  if (root && root.dataset && !root.dataset.platform) {
    const plat = (typeof navigator !== 'undefined' && (navigator.platform || navigator.userAgent)) || '';
    if (/mac/i.test(plat)) root.dataset.platform = 'mac';
    else if (/win/i.test(plat)) root.dataset.platform = 'windows';
  }
  syncPlatformShortcuts();
  globalThis.__kwpSyncTheme = () => {
    syncPlatformShortcuts();
    const current = (root && root.dataset && root.dataset.theme) || 'auto';
    reportTheme(current);
    const currentSkin = (root && root.dataset && root.dataset.skin) || 'kimi';
    reportSkin(currentSkin);
  };
  for (const [id, eventName] of [
    ['win-minimize', 'wails:event:emit:kwp:win:minimize'],
    ['win-maximize', 'wails:event:emit:kwp:win:toggle-maximize'],
    ['win-close', 'wails:event:emit:kwp:win:close'],
  ]) {
    const btn = $(id);
    if (!btn || btn.dataset?.winBound === 'true') continue;
    if (btn.dataset) btn.dataset.winBound = 'true';
    btn.addEventListener('click', () => { postWailsMessage(eventName); });
  }
  const mastheads = typeof document.querySelectorAll === 'function'
    ? Array.from(document.querySelectorAll('.masthead'))
    : (typeof document.querySelector === 'function' && document.querySelector('.masthead') ? [document.querySelector('.masthead')] : []);
  for (const masthead of mastheads) {
    if (!masthead || masthead.dataset.dragBound === 'true') continue;
    masthead.dataset.dragBound = 'true';
    masthead.addEventListener('mousedown', (event) => {
      if (event.button !== 0 || event.detail !== 1) return;
      if (!isMastheadDragTarget(event.target)) return;
      postWailsMessage('wails:drag');
    });
    masthead.addEventListener('dblclick', (event) => {
      if (event.button !== 0) return;
      if (!isMastheadDragTarget(event.target)) return;
      postWailsMessage('wails:drag:doubleclick');
    });
  }
}

function applyTheme(value) {
  const mode = value === 'light' || value === 'dark' ? value : 'auto';
  document.documentElement.dataset.theme = mode;
  if (dom.theme) dom.theme.value = mode;
  if (dom.appearanceThemeGroup?.querySelectorAll) {
    dom.appearanceThemeGroup.querySelectorAll('[data-theme-choice]').forEach((btn) => {
      btn.setAttribute('aria-pressed', String(btn.dataset.themeChoice === mode));
    });
  }
  reportTheme(mode);
  try { localStorage.setItem(THEME_STORE, mode); } catch { /* ignore */ }
}

function applySkin(value) {
  const skin = value === 'classic' ? 'classic' : 'kimi';
  document.documentElement.dataset.skin = skin;
  const groups = [dom.sidebarSkinSwitch, dom.appearanceSkinGroup].filter(Boolean);
  for (const group of groups) {
    if (typeof group.querySelectorAll !== 'function') continue;
    group.querySelectorAll('[data-skin-choice]').forEach((btn) => {
      const active = btn.dataset.skinChoice === skin;
      btn.setAttribute('aria-pressed', String(active));
      const badge = btn.querySelector(`[data-skin-badge="${btn.dataset.skinChoice}"]`);
      if (badge) badge.hidden = !active;
    });
  }
  reportSkin(skin);
  try { localStorage.setItem(SKIN_STORE, skin); } catch { /* ignore */ }
}

function initSkin() {
  let stored = null;
  try { stored = localStorage.getItem(SKIN_STORE); } catch { stored = null; }
  applySkin(stored === 'classic' ? 'classic' : 'kimi');
}

function initTheme() {
  let stored = null;
  try { stored = localStorage.getItem(THEME_STORE); } catch { stored = null; }
  applyTheme(stored || 'auto');
}

/* ---------- format & dom helpers ---------- */

function isInputActive(el) {
  if (!el) return false;
  if (state.composing) return true;
  return typeof document !== 'undefined' && document.activeElement === el;
}

function renderErrorList(el, messages) {
  if (!el) return;
  const list = (messages || []).filter((message) => typeof message === 'string' && message);
  setHidden(el, list.length === 0);
  el.replaceChildren(...list.map((message) => {
    const p = document.createElement('p');
    p.textContent = message;
    return p;
  }));
}

function setConnErrors(messages) {
  state.conns.errors = (messages || []).filter((message) => typeof message === 'string' && message);
  renderErrorList(dom.connsErrors, state.conns.errors);
}

function fmtK(n) {
  return sharedFmtK(n);
}

function fmtTokens(n) {
  if (typeof n !== 'number' || !Number.isFinite(n) || n < 0) return '未知';
  if (n === 0) return '0';
  return n.toLocaleString('zh-CN') + ' tokens';
}

function fmtMs(ms) {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) return '—';
  if (ms < 1000) return Math.round(ms) + ' ms';
  return (ms / 1000).toLocaleString('zh-CN', { maximumFractionDigits: 2 }) + ' s';
}

function fmtDuration(ms) {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) return '—';
  const total = Math.floor(ms / 1000);
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  if (hours) return hours + ' 小时 ' + String(minutes).padStart(2, '0') + ' 分';
  if (minutes) return minutes + ' 分 ' + String(total % 60).padStart(2, '0') + ' 秒';
  return total + ' 秒';
}

function shortRev(rev) {
  if (typeof rev !== 'string' || !rev) return '未提供';
  return rev.slice(0, 8);
}

function truncate(value, max) {
  if (typeof value !== 'string') return '—';
  return value.length > max ? value.slice(0, max - 1) + '…' : value;
}

function displayModelId(id) {
  const text = typeof id === 'string' ? id : '';
  if (!text || !text.includes('%')) return text;
  try {
    return decodeURIComponent(text);
  } catch {
    return text;
  }
}

function modelLabel(model, alias) {
  if (!model) return typeof alias === 'string' && alias ? displayModelId(alias) : '—';
  return model.name || model.upstreamModelId || model.id || '未命名模型';
}

function catalogModelLabel(data, id) {
  const models = data && Array.isArray(data.models) ? data.models : [];
  const model = models.find((entry) => entry && entry.id === id) || null;
  return modelLabel(model, id);
}

function reasonText(code) {
  if (typeof code !== 'string' || !code) return '';
  return DIAG_REASON[code] || directReasonText(code) || code;
}

function syncDefaultOptions(list, current) {
  if (!dom.mDefault) return;
  const options = [{ value: '', label: '自动' }].concat(list.map((value) => ({ value, label: value })));
  if (current && !list.includes(current)) options.push({ value: current, label: current + '（暂不支持）' });
  syncSelectOptions(dom.mDefault, options, current || '');
}

/* ---------- gate & toast ---------- */

const GATE_COPY = {
  checking: {
    title: '正在连接后台服务',
    lede: '正在确认访问授权并读取当前状态，请稍候…',
    note: '',
    retry: false,
  },
  missing: {
    title: '请从应用窗口重新打开',
    lede: '请通过 KimiWork + 桌面应用或菜单栏托盘打开页面，系统会自动填入当前访问授权。',
    note: '如果窗口已打开但提示未连接，请从托盘点击「打开 KimiWork +」刷新入口。',
  },
  expired: {
    title: '当前页面会话已过期',
    lede: '后台服务重启后旧页面会失效。请从菜单栏托盘重新点击「打开 KimiWork +」。',
    note: '无需手动填写任何密钥。',
  },
  refused: {
    title: '无法确认页面访问权限',
    lede: '后台服务拒绝了本次访问，可能是页面地址已变化或后台服务已停止。',
    note: '请从托盘重新打开；若持续出现，可在「设置 → 更新与诊断」重启后台服务。',
  },
};

function showGate(kind) {
  const copy = GATE_COPY[kind] || GATE_COPY.missing;
  setHidden(dom.gate, false);
  if (dom.shell) dom.shell.hidden = true;
  setText(dom.gateTitle, copy.title);
  setText(dom.gateLede, copy.lede);
  setHidden(dom.gateNote, !copy.note);
  setText(dom.gateNote, copy.note);
  setHidden(dom.gateActions, copy.retry === false);
  if (copy.retry !== false && dom.gateRetry) dom.gateRetry.focus({ preventScroll: true });
}

function showToast(message, tone) {
  if (state.toastTimer !== null) {
    window.clearTimeout(state.toastTimer);
    state.toastTimer = null;
  }
  dom.toast.replaceChildren();
  const icon = iconUse(tone === 'error' || tone === 'warn' ? 'i-alert' : 'i-check');
  const text = document.createElement('span');
  text.textContent = message;
  dom.toast.dataset.tone = tone || 'ok';
  dom.toast.hidden = false;
  dom.toast.append(icon, text);
  requestAnimationFrame(() => {
    dom.toast.dataset.open = 'true';
  });
  state.toastTimer = window.setTimeout(() => {
    dom.toast.dataset.open = 'false';
    state.toastTimer = window.setTimeout(() => {
      dom.toast.hidden = true;
      state.toastTimer = null;
    }, 220);
  }, tone === 'error' ? 6000 : 3200);
}

function actionUUID() {
  if (typeof crypto !== 'undefined' && crypto && typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  const hex = () => Math.floor(Math.random() * 0x100000000).toString(16).padStart(8, '0');
  return hex() + '-' + hex() + '-' + hex() + '-' + hex();
}

export {
  $,
  ACTION_LABEL,
  ACTION_STAGE_LABEL,
  ACTION_STATE,
  API,
  ApiError,
  BUDGET_PRESETS,
  CONFIG_STATE,
  CONNECTION_ID_PATTERN,
  DIAG_REASON,
  DIRECT_BYPASS_WORD,
  DIRECT_REASON,
  DIRECT_SKIP_REASON,
  DISCOVERY_REASON,
  EFFORT_PATTERN,
  GUIDE_DISMISSED_STORE,
  INTEGRATION_MODES,
  KEY_STORE,
  LOOPBACK,
  MODEL_ALIAS_PREFIXES,
  MODEL_ALIAS_UUID_PREFIX,
  POLICY_MODE_WORD,
  POLICY_TRANSPORT_WORD,
  POLL_MS,
  RUNTIME_STATE,
  SUBTAB_STORE,
  UPSTREAM_REASON,
  VIEWS,
  VIEW_ALIASES,
  VIEW_COPY,
  VIEW_STORE,
  actionUUID,
  applySkin,
  applyTheme,
  catalogModelLabel,
  clearKey,
  displayModelId,
  directReasonText,
  dom,
  fetchStateSnapshot,
  fmtCount,
  fmtDuration,
  fmtK,
  fmtMs,
  fmtSpeed,
  fmtTime,
  fmtTokens,
  iconUse,
  initSkin,
  initTheme,
  initWindowChrome,
  isInputActive,
  modelLabel,
  mountUsageRequests,
  postWailsMessage,
  readKey,
  reasonText,
  renderErrorList,
  request,
  revealWorkspaceSection,
  scrollMainToElement,
  setConnErrors,
  setDot,
  setHidden,
  setSubtab,
  setText,
  shortRev,
  showGate,
  showToast,
  state,
  stripModelAliasPrefix,
  syncDefaultOptions,
  syncPlatformShortcuts,
  syncSelectOptions,
  truncate,
};
