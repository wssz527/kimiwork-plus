import { $, setHidden, setText } from './ui-primitives.js';

const WHATSNEW_VERSION = '1.2';
const WHATSNEW_SEEN_STORE = 'kwg.panel.whatsnew.seen';

function svgEl(tag, attrs = {}, children = []) {
  const node = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v !== undefined && v !== null) node.setAttribute(k, String(v));
  }
  for (const child of children) {
    if (child) node.append(child);
  }
  return node;
}

function buildIllustration(kind) {
  const svg = svgEl('svg', {
    class: 'whatsnew-svg',
    viewBox: '0 0 360 156',
    role: 'img',
    'aria-hidden': 'true',
  });

  if (kind === 'desktop') {
    svg.append(
      svgEl('rect', { x: 22, y: 16, width: 316, height: 124, rx: 14, class: 'wn-card' }),
      svgEl('rect', { x: 22, y: 16, width: 84, height: 124, rx: 14, class: 'wn-side' }),
      svgEl('rect', { x: 34, y: 32, width: 58, height: 10, rx: 5, class: 'wn-muted' }),
      svgEl('rect', { x: 34, y: 52, width: 58, height: 18, rx: 6, class: 'wn-accent-soft' }),
      svgEl('circle', { cx: 45, cy: 61, r: 3.5, class: 'wn-accent' }),
      svgEl('rect', { x: 54, y: 58, width: 30, height: 6, rx: 3, class: 'wn-accent' }),
      svgEl('rect', { x: 34, y: 78, width: 50, height: 8, rx: 4, class: 'wn-muted' }),
      svgEl('rect', { x: 34, y: 94, width: 44, height: 8, rx: 4, class: 'wn-muted' }),
      svgEl('rect', { x: 122, y: 30, width: 200, height: 28, rx: 8, class: 'wn-row' }),
      svgEl('rect', { x: 134, y: 40, width: 76, height: 8, rx: 4, class: 'wn-ink' }),
      svgEl('rect', { x: 282, y: 37, width: 28, height: 14, rx: 7, class: 'wn-accent' }),
      svgEl('circle', { cx: 303, cy: 44, r: 5, class: 'wn-knob' }),
      svgEl('rect', { x: 122, y: 66, width: 200, height: 28, rx: 8, class: 'wn-row' }),
      svgEl('rect', { x: 134, y: 76, width: 92, height: 8, rx: 4, class: 'wn-ink' }),
      svgEl('rect', { x: 282, y: 73, width: 28, height: 14, rx: 7, class: 'wn-accent' }),
      svgEl('circle', { cx: 303, cy: 80, r: 5, class: 'wn-knob' }),
      svgEl('rect', { x: 122, y: 102, width: 200, height: 24, rx: 8, class: 'wn-row' }),
      svgEl('rect', { x: 134, y: 111, width: 64, height: 6, rx: 3, class: 'wn-muted' }),
      svgEl('rect', { x: 274, y: 108, width: 36, height: 12, rx: 6, class: 'wn-pill' }),
    );
  } else if (kind === 'sessions') {
    svg.append(
      svgEl('rect', { x: 24, y: 18, width: 196, height: 120, rx: 14, class: 'wn-card' }),
      svgEl('rect', { x: 38, y: 32, width: 168, height: 20, rx: 10, class: 'wn-row' }),
      svgEl('circle', { cx: 50, cy: 42, r: 4, class: 'wn-stroke' }),
      svgEl('rect', { x: 60, y: 39, width: 72, height: 6, rx: 3, class: 'wn-muted' }),
      svgEl('rect', { x: 160, y: 36, width: 38, height: 12, rx: 6, class: 'wn-accent-soft' }),
      svgEl('rect', { x: 38, y: 62, width: 168, height: 28, rx: 8, class: 'wn-row' }),
      svgEl('rect', { x: 48, y: 70, width: 88, height: 6, rx: 3, class: 'wn-ink' }),
      svgEl('rect', { x: 48, y: 80, width: 54, height: 4, rx: 2, class: 'wn-accent' }),
      svgEl('rect', { x: 38, y: 98, width: 168, height: 28, rx: 8, class: 'wn-row' }),
      svgEl('rect', { x: 48, y: 106, width: 102, height: 6, rx: 3, class: 'wn-ink' }),
      svgEl('rect', { x: 48, y: 116, width: 68, height: 4, rx: 2, class: 'wn-muted' }),
      svgEl('rect', { x: 234, y: 26, width: 102, height: 104, rx: 14, class: 'wn-card' }),
      svgEl('rect', { x: 248, y: 42, width: 52, height: 8, rx: 4, class: 'wn-accent' }),
      svgEl('rect', { x: 248, y: 58, width: 74, height: 6, rx: 3, class: 'wn-muted' }),
      svgEl('rect', { x: 248, y: 70, width: 64, height: 6, rx: 3, class: 'wn-muted' }),
      svgEl('rect', { x: 248, y: 88, width: 34, height: 14, rx: 6, class: 'wn-accent-soft' }),
      svgEl('rect', { x: 288, y: 88, width: 34, height: 14, rx: 6, class: 'wn-pill' }),
    );
  } else if (kind === 'enhancements') {
    svg.append(
      svgEl('rect', { x: 26, y: 20, width: 146, height: 116, rx: 14, class: 'wn-card' }),
      svgEl('rect', { x: 40, y: 34, width: 78, height: 12, rx: 6, class: 'wn-accent-soft' }),
      svgEl('rect', { x: 46, y: 38, width: 34, height: 4, rx: 2, class: 'wn-accent' }),
      svgEl('rect', { x: 40, y: 56, width: 118, height: 6, rx: 3, class: 'wn-ink' }),
      svgEl('rect', { x: 40, y: 68, width: 102, height: 6, rx: 3, class: 'wn-muted' }),
      svgEl('rect', { x: 40, y: 80, width: 88, height: 6, rx: 3, class: 'wn-muted' }),
      svgEl('rect', { x: 40, y: 102, width: 58, height: 18, rx: 9, class: 'wn-row' }),
      svgEl('rect', { x: 48, y: 108, width: 42, height: 6, rx: 3, class: 'wn-accent' }),
      svgEl('rect', { x: 188, y: 20, width: 146, height: 116, rx: 14, class: 'wn-card' }),
      svgEl('path', { d: 'M261 36 L296 49 V76 C296 97 281 112 261 120 C241 112 226 97 226 76 V49 Z', class: 'wn-accent-soft' }),
      svgEl('path', { d: 'M247 77 L257 87 L277 65', class: 'wn-check' }),
    );
  } else {
    svg.append(
      svgEl('rect', { x: 24, y: 22, width: 148, height: 112, rx: 14, class: 'wn-card' }),
      svgEl('rect', { x: 38, y: 38, width: 54, height: 7, rx: 3.5, class: 'wn-ink' }),
      svgEl('rect', { x: 38, y: 54, width: 120, height: 8, rx: 4, class: 'wn-track' }),
      svgEl('rect', { x: 38, y: 54, width: 56, height: 8, rx: 4, class: 'wn-ink' }),
      svgEl('rect', { x: 96, y: 54, width: 28, height: 8, rx: 4, class: 'wn-accent' }),
      svgEl('rect', { x: 38, y: 74, width: 120, height: 7, rx: 3.5, class: 'wn-track' }),
      svgEl('rect', { x: 38, y: 74, width: 44, height: 7, rx: 3.5, class: 'wn-accent' }),
      svgEl('rect', { x: 38, y: 98, width: 72, height: 18, rx: 9, class: 'wn-row' }),
      svgEl('rect', { x: 188, y: 22, width: 148, height: 112, rx: 14, class: 'wn-card' }),
      svgEl('rect', { x: 236, y: 66, width: 52, height: 42, rx: 10, class: 'wn-accent-soft' }),
      svgEl('path', { d: 'M248 66 V55 C248 47 254 42 262 42 C270 42 276 47 276 55 V66', class: 'wn-lock' }),
      svgEl('circle', { cx: 262, cy: 84, r: 5, class: 'wn-accent' }),
      svgEl('rect', { x: 260, y: 88, width: 4, height: 10, rx: 2, class: 'wn-accent' }),
    );
  }
  return svg;
}

const SLIDES = [
  {
    id: 'desktop',
    kicker: '界面焕新',
    title: '原生桌面质感，常用开关即改即存',
    lead: '全面清理繁杂表单墙，新增顶层「增强」入口，所有高级参数改为居中轻量弹窗，设置页也精简为三大清晰分区。',
    bullets: [
      '全部增强插件默认保持关闭或跟随官方默认，旧版配置 100% 自动保留。',
      '服务商管理与模型参数统一居中弹窗，保留 40 家服务商与自定义模型双入口。',
      '「原生」与「经典」双皮肤及浅深色模式完整延续。',
    ],
    ctaLabel: '前往「增强」页看看',
    targetView: 'enhancements',
  },
  {
    id: 'sessions',
    kicker: '会话资产中心',
    title: '盘活 Kimi Work 本地对话记录',
    lead: '「会话」页不再堆满下拉框，升级为清爽的本地会话资产中心，同时支持在 Kimi Work 左侧栏右键直达。',
    bullets: [
      '一键「复制会话给其他 Agent」（含工作目录、记录路径与读取提示）或直接复制原始 wire.jsonl 路径，粘贴给任意 Agent 工具即可直读。',
      '开启「搜正文」快速检索历史对话内容，并高亮展示命中片段。',
      '支持干净导出 Markdown 与可离线分享的精美排版 HTML，自动脱敏密钥与个人目录。',
    ],
    ctaLabel: '打开「会话」中心',
    targetView: 'conversations',
  },
  {
    id: 'enhancements',
    kicker: '体验与稳定补强',
    title: '翻译隐身优化、代理分流与防断流',
    lead: '针对日常使用第三方模型的高频痛点，把实用增强集中放进「增强」页，需要哪项开哪项。',
    bullets: [
      '思考过程翻译折叠时彻底隐身，展开后紧贴标题下方以极简胶囊呈现。',
      '支持按服务商单独指定直连或走代理（本机地址强制直连），瞬断自动退避救回并给清晰报错提醒。',
      '内核调优明确标注 Kimi 3.2.33 官方默认值，支持一键恢复默认。',
    ],
    ctaLabel: '配置增强项',
    targetView: 'enhancements',
  },
  {
    id: 'accounts',
    kicker: '账号与跨设备迁移',
    title: '多账号明牌余量 & Mac / Windows 加密搬家',
    lead: '切号前直接看到各账号余量不再盲选；换电脑时用口令加密的 .kwp 文件一次搬走全套配置。',
    bullets: [
      '「账号」页直接展示各保存账号的月度与 5 小时余量（5 分钟本地缓存，异常如实提示）。',
      '「设置 → 数据与外观」支持导出/导入 .kwp 加密配置包，含服务商、密钥与模型参数。',
      '随时可在「设置 → 更新与诊断」重播本导览，升级回退版本同样安全兼容。',
    ],
    ctaLabel: '查看账号与余量',
    targetView: 'accounts',
  },
];

function readSeenVersion() {
  try {
    return localStorage.getItem(WHATSNEW_SEEN_STORE) || '';
  } catch {
    return '';
  }
}

function markSeenVersion() {
  try {
    localStorage.setItem(WHATSNEW_SEEN_STORE, WHATSNEW_VERSION);
  } catch { /* ignore */ }
}

function mountWhatsNew({ onNavigate } = {}) {
  const backdrop = $('whatsnew-backdrop');
  const stage = $('whatsnew-art');
  const kicker = $('whatsnew-kicker');
  const title = $('whatsnew-title');
  const lead = $('whatsnew-lead');
  const bullets = $('whatsnew-bullets');
  const dots = $('whatsnew-dots');
  const skipBtn = $('whatsnew-skip');
  const prevBtn = $('whatsnew-prev');
  const ctaBtn = $('whatsnew-cta');
  const nextBtn = $('whatsnew-next');

  let index = 0;
  let autoChecked = false;

  function isOpen() {
    return Boolean(backdrop && !backdrop.hidden);
  }

  function renderSlide() {
    const slide = SLIDES[index] || SLIDES[0];
    if (stage) stage.replaceChildren(buildIllustration(slide.id));
    setText(kicker, `${slide.kicker} · ${index + 1} / ${SLIDES.length}`);
    setText(title, slide.title);
    setText(lead, slide.lead);
    if (bullets) {
      bullets.replaceChildren(...slide.bullets.map((line) => {
        const li = document.createElement('li');
        li.textContent = line;
        return li;
      }));
    }
    if (dots) {
      dots.replaceChildren(...SLIDES.map((item, idx) => {
        const dot = document.createElement('button');
        dot.type = 'button';
        dot.className = 'whatsnew-dot';
        dot.setAttribute('aria-label', `第 ${idx + 1} 页：${item.title}`);
        dot.setAttribute('aria-current', idx === index ? 'step' : 'false');
        dot.addEventListener('click', () => {
          index = idx;
          renderSlide();
        });
        return dot;
      }));
    }
    if (prevBtn) prevBtn.disabled = index === 0;
    if (ctaBtn) {
      setText(ctaBtn, slide.ctaLabel);
      setHidden(ctaBtn, !slide.targetView);
    }
    if (nextBtn) {
      setText(nextBtn, index === SLIDES.length - 1 ? '开始体验' : '下一步');
    }
  }

  function open(startIndex = 0) {
    if (!backdrop) return;
    index = Math.max(0, Math.min(SLIDES.length - 1, startIndex));
    setHidden(backdrop, false);
    renderSlide();
    nextBtn?.focus?.({ preventScroll: true });
  }

  function close() {
    if (!backdrop || backdrop.hidden) return;
    markSeenVersion();
    setHidden(backdrop, true);
  }

  function maybeAutoOpen(stateData, { isFreshInstall = false } = {}) {
    if (autoChecked || !stateData || !backdrop) return;
    autoChecked = true;
    const seen = readSeenVersion();
    const [major, minor] = WHATSNEW_VERSION.split('.').map(Number);
    const [seenMajor, seenMinor] = seen.replace(/^v/, '').split('.').map(Number);
    if (seenMajor > major || (seenMajor === major && seenMinor >= minor)) return;
    // Never collide with the first-run quickstart guide for brand-new users.
    if (isFreshInstall) {
      markSeenVersion();
      return;
    }
    markSeenVersion();
    open(0);
  }

  skipBtn?.addEventListener('click', close);
  backdrop?.addEventListener('click', (event) => {
    if (event.target === backdrop) close();
  });
  prevBtn?.addEventListener('click', () => {
    if (index > 0) {
      index -= 1;
      renderSlide();
    }
  });
  nextBtn?.addEventListener('click', () => {
    if (index < SLIDES.length - 1) {
      index += 1;
      renderSlide();
    } else {
      close();
    }
  });
  ctaBtn?.addEventListener('click', () => {
    const slide = SLIDES[index];
    close();
    if (slide?.targetView && typeof onNavigate === 'function') {
      onNavigate(slide.targetView);
    }
  });

  if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
    document.addEventListener('keydown', (event) => {
      if (!isOpen()) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        close();
      } else if (event.key === 'ArrowRight') {
        event.preventDefault();
        if (index < SLIDES.length - 1) {
          index += 1;
          renderSlide();
        }
      } else if (event.key === 'ArrowLeft') {
        event.preventDefault();
        if (index > 0) {
          index -= 1;
          renderSlide();
        }
      }
    });
  }

  return { open, close, isOpen, maybeAutoOpen };
}

export { WHATSNEW_SEEN_STORE, WHATSNEW_VERSION, mountWhatsNew };
