import { API, request, setHidden, setText, showToast, state } from './app-core.js';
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

function mountEnhancements({ onAdoptState, onRefresh, onRunAction } = {}) {
  const modals = {
    translation: $('enh-modal-translation'),
    resilience: $('enh-modal-resilience'),
    proxy: $('enh-modal-proxy'),
    extbridge: $('enh-modal-extbridge'),
    kernel: $('enh-modal-kernel'),
    web: $('enh-modal-web'),
    backupExport: $('backup-export-modal'),
    backupImport: $('backup-import-modal'),
  };

  let busySidebar = false;
  let busyResilience = false;
  let busyProxy = false;
  let busyExtBridge = false;
  let busyExtBridgeCert = false;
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
    if (name === 'proxy') renderProxyModal(state.data);
    if (name === 'extbridge') renderExtBridgeModal(state.data);
    if (name === 'resilience') renderResilienceModal(state.data);
    if (name === 'kernel') renderKernelModal(state.data);
    if (name === 'backupExport') resetBackupExportModal();
    if (name === 'backupImport') resetBackupImportModal();
  }

  function closeModal(name) {
    if (!name || name === 'backupExport') resetBackupExportModal();
    if (!name || name === 'proxy') {
      const field = $('proxy-url-input');
      if (field) field.value = '';
    }
    if (!name || name === 'extbridge') {
      setHidden($('extbridge-test-result'), true);
    }
    if (name) {
      setHidden(modals[name], true);
      if (name === 'backupImport') resetBackupImportModal();
      return;
    }
    for (const node of Object.values(modals)) {
      if (node) setHidden(node, true);
    }
    resetBackupImportModal();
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
    busyExtBridge = true;
    try {
      const res = await request(API.extBridge, {
        method: 'POST',
        body: { revision: state.data.revision, ...patch },
      });
      applyUpdatedState(res?.state);
      if (!silent) {
        if (patch.enabled === true) {
          const trusted = res?.state?.extBridge?.runtime?.cert?.trusted === true;
          showToast(trusted ? '已开启 Kimi 浏览器扩展接入。' : '扩展中转已启动，请按指引安装本机专用证书并配置浏览器分流。', 'ok');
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
          msg = '本机中转尚未启动，请先打开上方「启用本机扩展中转」开关。';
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
    const port = Number(rt.port || eb.port || 28766);

    const enabledToggle = $('extbridge-modal-enabled');
    if (enabledToggle) enabledToggle.checked = eb.enabled === true;

    const modalStatus = $('extbridge-modal-status');
    if (modalStatus) {
      if (!eb.enabled) {
        setText(modalStatus, '未开启');
        modalStatus.dataset.tone = 'neutral';
      } else if (rt.running && cert.trusted) {
        setText(modalStatus, `运行中 · 127.0.0.1:${port}`);
        modalStatus.dataset.tone = 'ok';
      } else if (rt.running) {
        setText(modalStatus, `已监听 :${port} · 待装证书`);
        modalStatus.dataset.tone = 'warn';
      } else {
        setText(modalStatus, '未监听（检查端口）');
        modalStatus.dataset.tone = 'bad';
      }
    }

    const statsLine = $('extbridge-stats-line');
    if (statsLine) {
      if (rt.lastError) {
        setText(statsLine, `最近异常：${rt.lastError}`);
      } else if (Number(rt.interceptedRequests || 0) > 0 || Number(rt.passthroughRequests || 0) > 0) {
        const parts = [`已转发 ${Number(rt.interceptedRequests || 0)} 次`];
        if (rt.lastModel) parts.push(`最近模型 ${rt.lastModel}`);
        parts.push(`直通 ${Number(rt.passthroughRequests || 0)} 次`);
        setText(statsLine, parts.join(' · '));
      } else {
        setText(statsLine, '开启后在本机监听专属端口，KimiWork + 退出时浏览器会自动恢复直连。');
      }
    }

    const certBadge = $('extbridge-cert-badge');
    if (certBadge) {
      if (cert.trusted) {
        setText(certBadge, '已受系统信任');
        certBadge.dataset.tone = 'ok';
      } else if (cert.exists) {
        setText(certBadge, '已生成 · 未安装信任');
        certBadge.dataset.tone = 'warn';
      } else {
        setText(certBadge, '尚未生成');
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
      installBtn.disabled = busyExtBridgeCert;
      setText(installBtn, busyExtBridgeCert ? '正在处理…' : (cert.trusted ? '重新安装证书' : '一键安装证书'));
    }
    const uninstallBtn = $('extbridge-cert-uninstall');
    if (uninstallBtn) {
      uninstallBtn.disabled = busyExtBridgeCert;
      setHidden(uninstallBtn, !cert.exists && !cert.trusted);
    }

    const modelSel = $('extbridge-model-select');
    if (modelSel) {
      const models = Array.isArray(eb.models) ? eb.models : [];
      const currentTarget = String(eb.targetModelId || '');
      const opts = [];
      const emptyOpt = document.createElement('option');
      emptyOpt.value = '';
      emptyOpt.textContent = models.length
        ? '不默认替换（仅在扩展模型菜单手动选用）'
        : '尚未添加可用模型（请先在「模型」页添加 Kimi Code 或第三方模型）';
      opts.push(emptyOpt);
      for (const m of models) {
        const opt = document.createElement('option');
        opt.value = m.id;
        const prefix = m.isKimiCode ? '[推荐 · Kimi Code] ' : '';
        const suffix = m.providerLabel ? ` · ${m.providerLabel}` : '';
        opt.textContent = `${prefix}${m.displayName || m.id}${suffix}`;
        opts.push(opt);
      }
      if (currentTarget && !models.some((m) => m.id === currentTarget)) {
        const staleOpt = document.createElement('option');
        staleOpt.value = currentTarget;
        staleOpt.textContent = `${currentTarget}（当前模型已停用，请重选）`;
        opts.push(staleOpt);
      }
      modelSel.replaceChildren(...opts);
      modelSel.value = currentTarget;
    }

    const overrideToggle = $('extbridge-override-toggle');
    if (overrideToggle) overrideToggle.checked = eb.overrideOfficial !== false;
    const injectToggle = $('extbridge-inject-toggle');
    if (injectToggle) injectToggle.checked = eb.injectModels !== false;

    const portInput = $('extbridge-port-input');
    if (portInput && document.activeElement !== portInput) {
      portInput.value = String(port);
    }

    setText($('extbridge-clash-snippet'), extBridgeClashRule(port));
    setText($('extbridge-omega-snippet'), `127.0.0.1:${port}`);
    setText($('extbridge-pac-snippet'), `http://127.0.0.1:${port}/extbridge.pac`);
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
    if (!data) return;

    // 1. Thinking translation row summary
    const trEnabled = data?.translation?.configured?.enabled === true;
    const trToggle = $('enh-tr-toggle');
    if (trToggle) trToggle.checked = trEnabled;
    const trRuntime = data?.translation?.runtime || {};
    const trState = trRuntime.state || (trEnabled ? 'inactive' : 'disabled');
    const trNeedsRestart = trEnabled && trRuntime.reason === 'no_managed_child';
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
    const sbNeedsRestart = sbEnabled && sbRuntime.reason === 'no_managed_child';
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
    const ebPort = Number(ebRt.port || eb.port || 28766);
    const ebToggle = $('enh-extbridge-toggle');
    if (ebToggle) ebToggle.checked = ebEnabled;
    const ebBadge = $('enh-extbridge-badge');
    if (ebBadge) {
      if (!ebEnabled) {
        setText(ebBadge, '未开启');
        ebBadge.dataset.tone = 'neutral';
      } else if (ebRt.running && ebCert.trusted) {
        setText(ebBadge, `运行中 · :${ebPort}`);
        ebBadge.dataset.tone = 'ok';
      } else if (ebRt.running) {
        setText(ebBadge, '待安装证书');
        ebBadge.dataset.tone = 'warn';
      } else {
        setText(ebBadge, '端口待检查');
        ebBadge.dataset.tone = 'bad';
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
      void saveExtBridge({ enabled: Boolean(event.target.checked) });
    });
    $('extbridge-modal-enabled')?.addEventListener('change', (event) => {
      void saveExtBridge({ enabled: Boolean(event.target.checked) });
    });
    $('extbridge-model-select')?.addEventListener('change', (event) => {
      void saveExtBridge({ targetModelId: String(event.target.value || '') });
    });
    $('extbridge-override-toggle')?.addEventListener('change', (event) => {
      void saveExtBridge({ overrideOfficial: Boolean(event.target.checked) });
    });
    $('extbridge-inject-toggle')?.addEventListener('change', (event) => {
      void saveExtBridge({ injectModels: Boolean(event.target.checked) });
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
      void copyText(`http://127.0.0.1:${port}/extbridge.pac`, '已复制系统自动代理 PAC 地址');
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
    resetGatewayCreds,
    reset() {
      resetGatewayCreds();
      closeModal();
    },
  };
}

export { mountEnhancements };
