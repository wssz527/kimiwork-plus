import { $, setHidden, setText } from './ui-primitives.js';

const WHATSNEW_VERSION = '1.2.5';
const WHATSNEW_SEEN_STORE = 'kwg.panel.whatsnew.seen';

function compareSemver(a, b) {
  const pa = String(a || '').replace(/^v/i, '').split('.').map((n) => Number(n) || 0);
  const pb = String(b || '').replace(/^v/i, '').split('.').map((n) => Number(n) || 0);
  const len = Math.max(pa.length, pb.length, 3);
  for (let i = 0; i < len; i += 1) {
    const da = pa[i] || 0;
    const db = pb[i] || 0;
    if (da !== db) return da - db;
  }
  return 0;
}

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

  if (kind === 'providers') {
    svg.append(svgEl('rect', { x: 30, y: 10, width: 300, height: 136, rx: 15, class: 'wn-card' }));
    ['OpenCode Go', 'OpenCode Zen', 'OpenDesign Cloud'].forEach((name, index) => {
      const y = 23 + 39 * index;
      svg.append(
        svgEl('rect', { x: 44, y, width: 272, height: 32, rx: 8, class: 'wn-row' }),
        svgEl('text', { x: 58, y: y + 21, class: 'wn-ink', 'font-size': 13, 'font-weight': 600 }, [name]),
        svgEl('rect', { x: 247, y: y + 5, width: 58, height: 22, rx: 6, class: 'wn-accent-soft' }),
        svgEl('text', { x: 276, y: y + 20, class: 'wn-accent', 'font-size': 12, 'text-anchor': 'middle' }, ['登录']),
      );
    });
  } else if (kind === 'prediction') {
    svg.append(svgEl('rect', { x: 26, y: 12, width: 308, height: 132, rx: 15, class: 'wn-card' }));
    [146, 198, 112].forEach((width, index) => {
      const y = 30 + 17 * index;
      svg.append(
        svgEl('circle', { cx: 54, cy: y + 3, r: 3, class: 'wn-accent' }),
        svgEl('rect', { x: 66, y, width, height: 6, rx: 3, class: 'wn-muted' }),
      );
    });
    svg.append(
      svgEl('rect', { x: 42, y: 86, width: 276, height: 42, rx: 10, class: 'wn-row' }),
      svgEl('rect', { x: 56, y: 98, width: 2, height: 18, rx: 1, class: 'wn-accent' }),
      svgEl('text', { x: 62, y: 112, class: 'wn-suggestion' }, ['按这份提纲写开场白']),
      svgEl('rect', { x: 258, y: 94, width: 48, height: 26, rx: 6, class: 'wn-accent-soft' }),
      svgEl('text', { x: 282, y: 112, 'text-anchor': 'middle', class: 'wn-accent' }, ['Tab']),
    );
  } else if (kind === 'extbridge') {
    svg.append(
      svgEl('rect', { x: 20, y: 16, width: 204, height: 124, rx: 14, class: 'wn-card' }),
      svgEl('rect', { x: 20, y: 16, width: 204, height: 24, rx: 14, class: 'wn-side' }),
      svgEl('circle', { cx: 36, cy: 28, r: 3.5, class: 'wn-muted' }),
      svgEl('circle', { cx: 48, cy: 28, r: 3.5, class: 'wn-muted' }),
      svgEl('circle', { cx: 60, cy: 28, r: 3.5, class: 'wn-muted' }),
      svgEl('rect', { x: 34, y: 52, width: 92, height: 8, rx: 4, class: 'wn-ink' }),
      svgEl('rect', { x: 34, y: 68, width: 78, height: 6, rx: 3, class: 'wn-muted' }),
      svgEl('rect', { x: 34, y: 82, width: 88, height: 16, rx: 6, class: 'wn-accent-soft' }),
      svgEl('rect', { x: 42, y: 88, width: 52, height: 4, rx: 2, class: 'wn-accent' }),
      svgEl('rect', { x: 140, y: 46, width: 72, height: 84, rx: 10, class: 'wn-row' }),
      svgEl('rect', { x: 148, y: 56, width: 54, height: 12, rx: 6, class: 'wn-accent-soft' }),
      svgEl('rect', { x: 148, y: 76, width: 50, height: 6, rx: 3, class: 'wn-ink' }),
      svgEl('rect', { x: 148, y: 88, width: 42, height: 6, rx: 3, class: 'wn-muted' }),
      svgEl('rect', { x: 148, y: 108, width: 54, height: 14, rx: 7, class: 'wn-accent' }),
      svgEl('path', { d: 'M228 78 H252', class: 'wn-lock' }),
      svgEl('rect', { x: 256, y: 30, width: 84, height: 96, rx: 14, class: 'wn-card' }),
      svgEl('rect', { x: 268, y: 46, width: 60, height: 16, rx: 8, class: 'wn-accent-soft' }),
      svgEl('rect', { x: 276, y: 52, width: 44, height: 4, rx: 2, class: 'wn-accent' }),
      svgEl('rect', { x: 268, y: 72, width: 60, height: 18, rx: 7, class: 'wn-row' }),
      svgEl('rect', { x: 276, y: 78, width: 42, height: 6, rx: 3, class: 'wn-ink' }),
      svgEl('rect', { x: 268, y: 98, width: 60, height: 14, rx: 7, class: 'wn-pill' }),
    );
  } else if (kind === 'desktop') {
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

const BASE_SLIDES = [
  {
    id: 'extbridge',
    kicker: 'Kimi 浏览器扩展一键接入',
    title: '一键接入 Chrome / Edge 的 Kimi 浏览器扩展',
    lead: '把官方 Kimi 浏览器扩展（浏览器扩展侧边栏聊天与网页划词悬浮条）直接连到你本机网关的 Kimi Code 与第三方模型，不再只能消耗官方 Work 额度，且不修改官方扩展包、不影响商店自动更新。',
    bullets: [
      '一键接入浏览器扩展：到「增强 → Kimi 浏览器扩展接入」点「一键开启接入」并确认一次证书，系统会自动配好分流（自动串联现有 Clash / 系统代理，也兼容 TUN），无需手写规则。',
      '浏览器扩展侧边栏选模：开启后，已启用的 Kimi Code 与第三方模型会自动加入浏览器扩展侧边栏的模型下拉框——选官方走官方额度，选本机模型走本机网关，互不干扰。',
      '网页划词翻译 / 解释：划词悬浮条默认使用「官方默认（调用官方 K2.8 模型，消耗官方 Work 额度）」；也可在配置弹窗里指定一个本机网关模型专用于划词，不影响你在浏览器扩展侧边栏手选官方模型。',
    ],
    ctaLabel: '去配置浏览器扩展接入',
    targetView: 'enhancements',
    targetModal: 'extbridge',
  },
  {
    id: 'sessions',
    kicker: '跨 Agent 交接 · 省缓存',
    title: '一键复制会话，让其他 Agent 直接接着干',
    lead: '长任务做到一半想交给 Kimi Code、WorkBuddy（豆包工作）、ZCode 等其他 Agent 或新会话继续执行？不用从头复述背景、白白重烧一遍上下文和提示词缓存。',
    bullets: [
      '怎么用：在「会话」页点「复制给 Agent」（或在「增强」页开启侧边栏右键菜单，在 Kimi 左侧列表右键直接复制），粘贴进目标 Agent 对话框说一句“接着做”，对方就能直读完整本地记录。',
      '找旧记录：打开「会话」页顶部「搜正文」，按需只读扫描本地聊天内容并高亮定位命中片段。',
      '分享归档：支持一键导出干净 Markdown 与离线排版 HTML，自动脱敏密钥与个人目录。',
    ],
    ctaLabel: '打开「会话」中心',
    targetView: 'conversations',
  },
  {
    id: 'enhancements',
    kicker: '日常高频痛点增强',
    title: '思考翻译隐身、瞬断自动救回与分流代理',
    lead: '把日常用第三方模型最常碰到的麻烦集中放进「增强」页，需要哪项开哪项，关闭立即清理不留残留。',
    bullets: [
      '思考过程翻译：英文推理难读时开启；折叠时彻底隐身，点开思考块才在标题下方浮现翻译胶囊（内置免费翻译，也可按需改走自定义模型）。',
      '瞬断救回与报错提醒：默认开启；发包前遇网络抖动或限流自动退避重试（绝不重发已开始输出的回答），余额不足直接给出清楚提醒。',
      '分流代理与内核调优：可一键探测系统代理按服务商分别设直连或代理；内核调优明确标出 Kimi 3.2.33 官方默认基线，随时一键还原。',
    ],
    ctaLabel: '前往「增强」页',
    targetView: 'enhancements',
  },
  {
    id: 'accounts',
    kicker: '多账号明牌余量 & 加密搬家',
    title: '切号前看清余量，43 家服务商余额同屏查',
    lead: '不用再盲切 Kimi 账号，也不用一个个打开官网查余额；换新电脑时一个口令加密文件就能整套搬走。',
    bullets: [
      '多账号余量：在「账号」页直接看到每个保存账号的月度（黑/蓝双色条）与 5 小时窗口余量，挑余量足的号一键切换。',
      '第三方与中转站余额：在「用量 → 额度总览」一键启用 MiniMax、智谱、硅基流动、OpenRouter 及常见中转站的只读余额查询（绝不触发计费请求）。',
      '在「设置 → 数据与外观」导出 .kwp 加密配置包，迁移服务商、API Key 与模型参数。用账号接入的 OpenCode 和 Open Design 需在新电脑上重新登录。',
    ],
    ctaLabel: '查看账号与余量',
    targetView: 'accounts',
  },
  {
    id: 'desktop',
    kicker: '顺手操作技巧',
    title: '原生轻量交互与全局快捷指令',
    lead: '告别满屏表单墙：高频开关即改即存，多参数配置居中弹窗完成，随时按快捷键直达任意页面。',
    bullets: [
      '全局快捷指令：随时按 ⌘K（Windows 为 Ctrl+K）输入关键词，秒切页面或直接打开常用功能弹窗。',
      '自定义模型双入口：添加服务商后，既可在顶部输入模型 ID 回车快加，也能点底部手动填写完整上下文长度与工具/思考/图片/视频能力。',
      '随时重看引导：点右上角「功能引导」或到「设置 → 更新与诊断」即可随时重播本指南。',
    ],
    ctaLabel: '',
    targetView: '',
  },
];

const RELEASE_SLIDES = [
  {
    id: 'providers',
    kicker: 'v1.2.5 新功能 · 服务商登录',
    title: '用 OpenCode 或 Open Design 账号导入模型',
    lead: '在「模型 → 添加服务商」选择上面的任一服务商，点击登录并在浏览器中授权。回来后，勾选想用的模型并保存。',
    bullets: [
      '在「用量 → 额度总览」查看 Go 套餐余量、Open Design 积分和美元余额。Zen 钱包可从这里打开官方控制台查看。',
      'OpenCode 账号需要本机网关。登录信息加密保存在本机，换电脑后请重新登录。',
    ],
    ctaLabel: '添加服务商',
    targetView: 'models',
    targetModal: 'add-provider',
  },
  {
    id: 'prediction',
    kicker: '提示词预测（实验性）',
    title: '提纲写好了，接着写开场白',
    lead: '比如你让 Kimi 先列提纲，等你确认后再写开场白。提纲出来后，输入框里可能会出现「按这份提纲写开场白」。按 Tab 填入，还能改好再发。',
    bullets: [
      '想自己写就直接打字。按 Tab 只填入，不会自动发送。',
      '默认关闭。开启后会向所用模型额外发送对话内容，即使没有采纳建议，也可能消耗额度或产生费用。',
    ],
    ctaLabel: '前往「增强」',
    targetView: 'enhancements',
    targetControl: 'enh-prediction-toggle',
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

  let predictionAvailable = false;
  let releaseOnly = false;
  let slides = [];
  let index = 0;
  let autoChecked = false;

  function visibleSlides() {
    const updates = RELEASE_SLIDES.filter(slide => slide.id !== 'prediction' || predictionAvailable);
    return releaseOnly ? updates : [...updates, ...BASE_SLIDES];
  }

  function onState(data) {
    const available = data?.promptPrediction?.available === true;
    if (predictionAvailable === available) return;
    predictionAvailable = available;
    const current = slides[index];
    slides = visibleSlides();
    index = Math.max(0, slides.indexOf(current));
    if (!isOpen()) return;
    if (slides[index] !== current) close({ markSeen: false });
    else renderSlide();
  }

  function isOpen() {
    return Boolean(backdrop && !backdrop.hidden);
  }

  function renderSlide() {
    const slide = slides[index] || slides[0];
    if (stage) stage.replaceChildren(buildIllustration(slide.id));
    setText(kicker, `${slide.kicker} · ${index + 1} / ${slides.length}`);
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
      dots.replaceChildren(...slides.map((item, idx) => {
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
      setText(nextBtn, index === slides.length - 1 ? '开始体验' : '下一步');
    }
  }

  function open(startIndex = 0, updatesOnly = false) {
    if (!backdrop) return;
    releaseOnly = updatesOnly;
    slides = visibleSlides();
    index = Math.max(0, Math.min(slides.length - 1, startIndex));
    setHidden(backdrop, false);
    renderSlide();
    nextBtn?.focus?.({ preventScroll: true });
  }

  function close({ markSeen = true } = {}) {
    if (!backdrop || backdrop.hidden) return;
    if (markSeen) markSeenVersion();
    setHidden(backdrop, true);
  }

  function maybeAutoOpen(stateData, { isFreshInstall = false } = {}) {
    onState(stateData);
    if (autoChecked || !stateData || !backdrop) return;
    autoChecked = true;
    const seen = readSeenVersion();
    if (seen && compareSemver(seen, WHATSNEW_VERSION) >= 0) return;
    // Never collide with the first-run quickstart guide for brand-new users.
    if (isFreshInstall) {
      markSeenVersion();
      return;
    }
    open(0, true);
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
    if (index < slides.length - 1) {
      index += 1;
      renderSlide();
    } else {
      close();
    }
  });
  ctaBtn?.addEventListener('click', () => {
    if (!isOpen()) return;
    const slide = slides[index];
    close();
    if (slide?.targetView && typeof onNavigate === 'function') {
      onNavigate(slide.targetView, slide.targetModal || '', slide.targetControl);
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
        if (index < slides.length - 1) {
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

  return { open, close, isOpen, maybeAutoOpen, onState };
}

export { WHATSNEW_SEEN_STORE, WHATSNEW_VERSION, mountWhatsNew };
