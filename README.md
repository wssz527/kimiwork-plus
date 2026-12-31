<div align="center">

<img src="docs/images/icon.png" alt="KimiWork + 图标" width="96" />

# KimiWork +

**官方 Kimi 桌面版 Work 的开源本机模型网关与增强套件**

43 家服务商三步接入 · Kimi 浏览器扩展一键接入 · 本地会话资产中心 · 迷你托盘浮窗 · 多账号与余额总览 · 加密备份迁移

[![Latest Release](https://img.shields.io/github/v/release/wssz527/kimiwork-plus?label=Release&color=e06b42)](https://github.com/wssz527/kimiwork-plus/releases/latest)
[![Platform](https://img.shields.io/badge/Platform-macOS%20%7C%20Windows-2f3640)](#30-秒下载与安装)
[![License: MIT](https://img.shields.io/github/license/wssz527/kimiwork-plus?color=2ea043)](LICENSE)
[![CNB 国内镜像](https://img.shields.io/badge/%E5%9B%BD%E5%86%85%E9%95%9C%E5%83%8F-CNB%20%E7%9B%B4%E8%BF%9E-00a870)](https://cnb.cool/wssz527/kimiwork-plus/-/releases)

Go + Wails 原生桌面应用 · 不修改官方程序包体 · 国内 CNB 镜像直连与签名热更新 · MIT 开源

[效果预览](#效果预览) · [30 秒下载与安装](#30-秒下载与安装) · [核心能力](#核心能力) · [接入模式对比](#接入模式网关-vs-零网关直连) · [安全与已知限制](#隐私安全与已知限制) · [源码构建](#从源码构建)

</div>

---

## 效果预览

<p align="center">
  <img src="docs/images/overview.png" alt="KimiWork + 总览页" width="100%" />
  <br />
  <sub><strong>总览面板</strong>：一屏掌握本机网关、官方 Kimi 能力契约自检、多账号热切换、子代理角色池与今日 Token 用量</sub>
</p>

<table>
  <tr>
    <td width="50%" align="center" valign="top">
      <img src="docs/images/provider-wizard.png" alt="KimiWork + 三步服务商导入向导" width="100%" />
      <br />
      <sub><strong>43 家服务商三步导入</strong>：快捷芯片 + 中文别名快搜，自动识别协议并拉取模型，支持本机 Ollama / LM Studio 免密接入</sub>
    </td>
    <td width="50%" align="center" valign="top">
      <img src="docs/images/usage-ledger.png" alt="KimiWork + 用量账本与预算保护" width="100%" />
      <br />
      <sub><strong>用量账本与预算保护</strong>：自动汇总网关请求与官方/直连会话 Token、缓存读取与费用估算</sub>
    </td>
  </tr>
</table>

---

## 30 秒下载与安装

### 第 1 步：下载对应平台安装包

双源产物逐字节一致，国内优先推荐 CNB 镜像（下载后可用同页 `SHA256SUMS.txt` 核验摘要）：

- **国内直连镜像**：[CNB Releases](https://cnb.cool/wssz527/kimiwork-plus/-/releases)
- **GitHub 官方源**：[GitHub 最新发行版](https://github.com/wssz527/kimiwork-plus/releases/latest)

| 系统与架构 | 系统要求 | 推荐下载文件 | 备选形态 |
|---|---|---|---|
| **macOS Apple Silicon**（M1–M4） | macOS 13.0+ | `KimiWorkPlus-<版本>-macos-arm64.dmg` | `-macos-arm64.zip` |
| **macOS Intel** | macOS 13.0+ | `KimiWorkPlus-<版本>-macos-amd64.dmg` | `-macos-amd64.zip` |
| **Windows 64 位** | Windows 10 / 11（amd64，含系统 WebView2） | `KimiWorkPlus-<版本>-windows-amd64-setup.exe` | `-windows-amd64.zip`（免安装便携包） |

### 第 2 步：首次打开与放行

#### macOS
1. 打开下载的 `.dmg`，将 `Kimi Work+.app` 拖入右侧 `Applications`（应用程序）文件夹。
2. 由于项目使用固定自签名证书、未购买 Apple 开发者公证，浏览器下载后首次打开会被 macOS 拦截（macOS 15+ 不再支持右键直接绕过），按任一方式放行一次即可：
   - **系统设置放行**：在「应用程序」双击一次 `Kimi Work+.app`，点弹窗的「完成」关闭，随后前往「系统设置 → 隐私与安全性」底部找到 `KimiWork +`，点击「仍要打开」并确认。
   - **终端命令放行**：
     ```sh
     xattr -dr com.apple.quarantine "/Applications/Kimi Work+.app"
     ```

<details>
<summary>查看 macOS 首次打开图文指引</summary>

![macOS 安装与首次打开指引](build/dmg-first-open.png)

</details>

#### Windows
1. 运行 `-windows-amd64-setup.exe`（用户级安装，无需管理员权限），或解压便携 `.zip` 后直接运行 `KimiWorkPlus.exe`。
2. 若出现 Windows Defender SmartScreen「Windows 已保护你的电脑」提示，点击 **更多信息 → 仍要运行**；也可在 PowerShell 中先执行清除下载标记命令：
   ```powershell
   Unblock-File -LiteralPath (Read-Host '输入下载文件的完整路径')
   ```

<details>
<summary>查看 Windows 首次打开图文指引</summary>

![Windows 安装与首次打开指引](docs/windows-first-open.png)

</details>

### 第 3 步：三步接入你的第三方模型
1. 打开 `KimiWork +`，确认顶栏显示「网关运行中」，总览页的「官方 Kimi 兼容」自检通过。
2. 进入 **模型 → 添加服务商**。选用 OpenCode Go、OpenCode Zen 或 OpenDesign Cloud 时，可以在浏览器中登录账号，授权后自动加载模型。也可以填写 API Key 并点击 **连接并加载模型**（本机 Ollama / LM Studio 可留空）。勾选模型并保存，或手动输入模型 ID。
3. 在 **总览** 页点击 **打开 Kimi Work** 登录官方账号，模型会在 800ms 防抖后自动同步到官方模型选择器；如顶部提示「立即重启 Kimi 生效」，点一下即可在原会话里直接切换任意第三方模型。

---

## 核心能力

- **OpenCode 和 Open Design 账号登录**。在「用量 → 额度总览」查看 Go 套餐和 Open Design 工作区的积分及美元余额，Zen 钱包可通过官方控制台查看。OpenCode 账号需使用本机网关。登录信息仅在本机加密保存，迁移配置后需重新登录。
- **提示词预测（实验性）**。在兼容的 Kimi Work 环境中，可到「增强」开启内置预测。按 Tab 填入建议，确认后再发送。此功能默认关闭，开启后会向当前模型额外发送对话内容，即使未采纳建议也可能消耗额度或产生费用。

- **43 家服务商三步接入与跨协议路由**：内置国内外主流、聚合与本机服务商预设（涵盖 DeepSeek、OpenAI、Anthropic、OpenRouter、OpenCode Go / Zen、OpenDesign Cloud、Command Code、智谱 GLM / Z.AI、千问、MiniMax 国内与海外 Coding Plan、Moonshot 国内与国际、阶跃星辰、小米 MiMo、腾讯混元 / TokenHub、百度千帆、魔搭、Groq、Mistral、Together、Fireworks、DeepInfra、Ollama、LM Studio 等），自动适配 OpenAI Chat / Responses 与 Anthropic Messages 协议。网关模式下可在官方 Kimi 聊天窗口原会话内自由切换 `K3`、`K3.1 Pro` 与第三方模型，无需重开对话。
- **双接入模式随时切换**：默认「本机网关模式」提供完整网关能力；可选「零网关直连模式」（官方 Kimi `3.2.28+`）直接把服务商写入官方自定义模型源，同步后关闭 KimiWork + 与后台服务也能继续使用第三方模型。
- **多账号热切换与离线切号**：在受管窗口捕获多个官方账号快照，通过顶栏下拉框、账号页或系统托盘一键切换（带任务忙碌保护、令牌过期提示与失败自动回滚）；Kimi Work 未运行时也可直接离线切换默认账号，下次打开自动同步登录态。
- **子代理模型池与角色分配**：在「模型 → 子代理角色」可视化配置默认子代理与各角色模型池，写入标准 `[secondary_model]` 配置并实时回读确认，兼容直连模式下的 `byok-<uuid>/模型` 别名。
- **统一用量账本与预算保护**：记录本机网关请求的 Token、缓存读取/写入、耗时与费用估算，并只读增量采集 Kimi Work 本地会话 `usage.record` 补齐官方与直连模型的 Token 统计（不读取对话正文、自动去重）；网关模式支持日/月预算提醒与拒绝策略。
- **跨版本纯能力契约自检与自动自愈**：不依赖官方版本号、文件哈希或分块文件名白名单，而是沿真实模块依赖图与页面接口验证目录解析、模型导入和存储读写契约——官方更新、换哈希或拆分代码块时自动适配，接口真实删改时保护性停写；默认开启官方更新或外部启动后自动重新接管，总览页提供「一键恢复接入」。
- **CNB 优先自动更新 + 免重装热更新**：主程序更新与轻量热更新资源包（秒级更新供应商字典、前端界面、思考翻译脚本与兼容规则）均默认优先走 CNB 国内镜像、GitHub 自动兜底，统一经内置 Ed25519 公钥与 SHA-256 验签，异常自动回滚。
- **全新「增强」专区、Kimi 浏览器扩展一键接入与本地会话资产中心**：支持一键接入 Chrome / Edge 的 Kimi 浏览器扩展侧边栏（开启弹窗按需选择导入全部或指定本机模型、是否隐藏官方模型、固定侧边栏默认模型与网页划词模型，支持约 5 秒自动刷新与实时同步状态提示）；集成 Work + Chat 思考过程实时翻译、Kimi Work 侧边栏右键「复制会话给其他 Agent」、按服务商分流代理、内核调优与网关发包前瞬断自动救回；会话页支持本地只读「搜正文」、脱敏导出 Markdown / HTML 与一键交接其他 Agent；提供 macOS / Windows 统一零滚动迷你托盘浮窗、第三方服务商与中转站只读额度查询及口令加密 `.kwp` 跨设备迁移。

---

## 接入模式：网关 vs 零网关直连

在 **设置 → 接入模式** 可随时切换，保存后由后台自动同步：

| 对比维度 | 本机网关模式（默认） | 零网关直连模式（可选） |
|---|---|---|
| 官方版本前提 | 跨版本能力契约自检通过（按目录解析、导入接口与存储格式自动适配，不锁文件哈希或分块名；已验证 `3.2.35` / `3.2.36`） | 额外需要官方 `byokSources` v3 导入接口契约通过 |
| 退出本软件后可用第三方模型 | 需保留后台守护服务（窗口关闭不中断，支持登录自启） | **支持**，同步后可彻底退出本软件与后台服务 |
| 官方下拉框原会话无缝切模型 | **支持**（统一兼容别名 + 原位切换自愈） | 受官方限制跨源会新建会话，可通过托盘或「会话」页保留上下文换模 |
| 用量账本与 Token 统计 | 完整记录网关请求 + 耗时/首字节延迟 | 通过本地会话只读增量采集补齐 Token 统计（不含耗时/预算拦截） |
| 预算保护 / 故障转移 / 共享指令 / 网关联网搜索 | **全部支持** | 请求直连上游，不经过本机网关，这 4 项不参与请求 |
| 首次同步提权 | 无需写入 hosts | 首次同步需授权写入一条 `dev.msh.team` 静态 hosts 记录 |

> **如何一键还原官方配置**：在 **设置 → 诊断排障** 点击 **移除接管并还原**，即可安全断开本软件托管的模型来源、清理子代理配置与本机静态 hosts 记录，同时保留本地服务商目录与历史记录。

---

## 隐私、安全与已知限制

### 隐私与安全
- **凭据隔离存储**：macOS 在当前用户应用私有目录内使用 AES-GCM 加密保存 API Key 与账号快照（v1.1.2+ 升级不再反复弹出系统钥匙串授权）；Windows 使用系统 DPAPI。直连模式同步后，API Key 由官方客户端自行保管。
- **仅本机回环监听**：本机网关与面板接口仅绑定 `127.0.0.1`，强制要求私有会话令牌与来源校验，不向局域网或公网暴露端口。
- **账本与诊断严格脱敏**：用量账本、兼容报告与「导出诊断日志」均不包含任何 API Key、Cookie、令牌或对话正文，且绝不自动上传。
- **零官方包篡改**：不修改官方 `Kimi.app` / `Kimi.exe` 文件与签名；写入官方配置前保留备份，并拒绝静默覆盖来自其他来源的第三方配置。

### 已知限制
- **依赖官方内部契约**：模型接入与多账号能力依托官方 Kimi 桌面版的内部私网开关（`dev.msh.team`）及页面接口；若官方未来调整机制，兼容自检会自动停写受影响项以保护配置。
- **无商业公证签名**：未购买 Apple 公证与 Windows EV 证书，首次下载需按上方步骤放行一次。
- **预算属本地估算**：依据配置单价或内置参考价估算，不代表服务商实际账单，最后一笔已放行请求可能轻微超出阈值。
- **静态 hosts 冲突保护**：零网关直连模式首次写入 `dev.msh.team` 静态 hosts 时，若域名已被其他软件占用，会主动报冲突而不强行覆盖。

<details>
<summary><strong>从预览版升级与近期版本演进记录</strong>（完整发布日志见 <a href="https://github.com/wssz527/kimiwork-plus/releases">GitHub Releases</a>）</summary>

### 从旧版 Kimi Work+ Preview 升级
正式版首次启动会自动检测旧预览版数据与钥匙串凭据并安全迁移至新加密存储，迁移读回确认一致前不删除旧数据。

### 近期里程碑摘要
- **v1.2.13（正式版）** 适配官方 Kimi Work `3.2.36` 模型同步与自定义模型导入：目录解析器跨代码块引用、导入接口模块迁移均可自动跟随；提示词预测（含 Windows 内置 Git Bash 与压缩内核）和档案模式存储探测同步取消版本号/文件哈希白名单，改为结构化契约探测，并保留接口真实变更时的保护性拦截。
- **v1.2.12（正式版）** 修复 Windows 桌面 Kimi 图标直连失败和升级后需要重新开启提示词预测的问题。Windows 上的预测可使用 Kimi Work 自带的 Git Bash，撤销消息后继续对话时会排除已撤销的内容。
- **v1.2.10** 修复 Kimi Work 将思考设置解析为具体档位、或稍后保存界面显示记录时，提示词预测被提前取消的问题。「增强」页会显示会话连接状态和最近一次预测结果。
- **v1.2.9** 适配 Windows 版 Kimi Work 3.2.35 的预测安装包哈希与打包内核目录（`daimon-core.tar.gz` 安全解压到 Plus 私有目录运行），Windows 在已验证环境下可直接开启提示词预测。
- **v1.2.8** 提示词预测入口不再因环境不兼容而整行隐藏，不可用时会显示开关置灰状态和具体原因说明（如本机 Kimi Work 版本号不匹配）。
- **v1.2.7** 提示词预测在回答结束时等待会话记录落盘并重试读取，区分模型主动留空与读取失败，提升首次触发成功率。
- **v1.2.6** 修复 Kimi Work 为 provider 自动注入的 `custom_headers` 被预测路由白名单拒绝，导致开启预测后所有模型（含第三方模型）均不触发的问题。
- **v1.2.5** 修复 v1.2.4 提示词预测开关被默认关闭偏好隐藏、升级弹窗提前写入已读导致升级后看不到提示的问题。
- **v1.2.4** 支持 OpenCode Go、OpenCode Zen 和 Open Design 账号登录及额度查看，新增默认关闭的 Kimi Work 提示词预测（实验性）和升级引导。
- **v1.2.3**：修复本机网关端口变化后（如多账号切回历史账号或重启端口漂移）在官方 Kimi 中同步模型目录与「恢复接入 Kimi Work」触发 `byok-route-identity-changed` 反复失败的问题（Mac / Windows 跨平台生效，自动安全断开旧端口配置并重新写入规范模型路由）；修复官方连字符错误码被折叠为泛化「操作未能完成」或被诊断日志脱敏的问题，补齐常见同步失败中文说明，并在「详细诊断」弹窗紧凑展示当前「模型同步状态」与失败原因。
- **v1.2.2**：全面升级 **Kimi 浏览器扩展接入**——点击外层开关时先弹出简洁「一键接入」确认窗，可一次性选定导入全部还是指定本机模型、是否隐藏官方模型（默认保留且官方模型在前、本机模型在后）、侧边栏固定默认模型与网页划词翻译/解释模型；配置弹窗拆分为 `概览与接入 / 模型与划词 / 高级与分流` 三页签保持一屏零滚动，新增扩展模型列表约 5 秒自动刷新与实时同步进度提示，并修复 macOS 26 经非图形会话安装证书触发 `-60007` 失败的问题。
- **v1.2.1**：沿用原正式更新通道。Kimi 浏览器扩展可在 KimiWork + 与 KimiCode+ 之间手动切换接管方，保护已有第三方自动代理。优化多网卡恢复、同名模型区分和冷启动，支持可还原的启动入口。
- **v1.2.0**：全站去表单化原生桌面升级，新增独立「增强」专区（一键接入 Chrome / Edge Kimi 浏览器扩展侧边栏、Work + Chat 思考过程实时翻译、Kimi Work 侧边栏右键复制会话、按服务商分流网络代理、内核调优与默认开启的发包前瞬断自动救回）；上线「本地会话资产中心」（按需只读搜正文、脱敏导出 Markdown / HTML、一键复制记录给其他 Agent 接手并省重复缓存）；推出 macOS / Windows 统一极简迷你托盘浮窗、口令加密 `.kwp` 跨设备备份、7 套第三方服务商/中转站只读余额适配器（内置预设升至 43 家）与 5 页互动功能引导；同步根治 Kimi `3.2.33` 第三方模型中途追问失败与 HTTP 400、对齐官方付费月度与免费账号额度协议并支持请求后自动静默刷新及离线切号防卡死。
- **v1.1.24**：推出服务商统一管理弹窗（`选择模型` / `连接设置` 双标签），点击服务商卡片或 `+ 添加模型` 即可直接选模并保留探测状态与模型目录缓存；新增 `MiniMax Coding Plan（国内）` 预设（内置预设增至 40 家），修复自动探测遇到 `402` 余额不足被 `404` 掩盖、编辑页协议误选及 1080px 下模型表横向溢出问题；新增实机使用后的 Token 输出速度（`tok/s`）与首字延迟（TTFT）持久化统计，重构「用量 → 额度总览」为三段清晰布局并支持 DeepSeek / Moonshot 一键开启余额查询。
- **v1.1.23**：修复本机网关模式下第三方思考模型（Kimi Code、百炼 Coding Plan、DeepSeek 等）在任务执行中插入/排队追加消息时被剥离 `reasoning_content` 导致持续返回 HTTP 400 的问题；合并主页面冗余刷新按钮，统一顶栏刷新联动最新额度，并支持启动、切页与回焦时自动静默更新额度。
- **v1.1.22**：全项目深度审查与稳定性加固——重构跨配置共享的网关在途请求计数，杜绝重载配置或并发时误触发接管/切号/更新；修复 CDP 管道阻塞写不响应取消与超时、用量记录末尾缺换行致重启丢数据及清除失败回滚；统一账号快照 256 KiB 加密存储上限并修复 Cookie 续期刷新；补齐锁文件与日志的符号链接/硬链接校验；修复夏令时午夜边界错位、SSE 多行事件与 `content_filter` 判定；治理自动更新/热补丁频道切换竞态、前端会话/用量/预算异步竞态及 Windows 替换回滚；加固签名密钥生成与 CNB 同步脚本安全。
- **v1.1.21**：Kimi 原生极简视觉重构与「原生 / 经典」双皮肤切换；Windows 端升级无白条一体化自绘顶栏（内置 `— □ ×` 按钮与 `Ctrl+K` 快捷键）；模型编辑改为行内展开并支持 128K–1M/自定义上下文、视频能力与一键测速；补齐 Kimi Work 官方 `getQuotaStatus()` 月度总额度双通道读取与主号优先顺序，精简折叠「额度来源」并重排「多账号管理」卡片；系统性修复 15 项接管/同步/断开/自更新/热补丁/多账号切换卡死与死循环，并强化 Windows 安装与更新重试。
- **v1.1.20**：全量更新 39 家内置服务商模型目录与协议（补齐 Kimi Code 国内/海外 `k3.1-pro` 与 `k3.1-pro-highspeed`、OpenCode Go 全部 30 个实时模型、OpenCode Zen 27 个付费旗舰模型，以及智谱 GLM-5.4、通义 Qwen4 Max、GPT-6.2、Claude 5.x、Gemini 4、MiniMax M4、Step 5、MiMo、TokenHub、OpenRouter 等；xAI 与火山方舟升级支持 `Responses`）；解除实时测活 50 个模型截断上限（统一升至 500 并按推荐与发布时间倒序排序），默认探活自动跳过受限免费模型；服务商行内「勾选模型」补齐非鉴权失败安全回退与 B4 鉴权闭环。
- **v1.1.19**：全栈性能架构升级（事件驱动快照 + 强 `ETag / 304` + Bearer SSE 实时推送，面板闲置零轮询；兼容探针、预算准入、2 万条账本与静态资产热路径加速 100x–9,000x）；统一前端共享原语与集成状态视图模型，全仓净精简 9,200+ 行重复与死代码；全站按钮热区升至 `≥40px`、修复窄窗溢出与 IME 回车误触，全面打磨界面与错误提示为通俗中文并通过自动化词表门禁；加固并发竞态、热更回滚、凭据原子写入与服务退出排空。
- **v1.1.18**：极简三步导入向导与 39 家常用服务商预设（含本机 Ollama / LM Studio 免密）；新增基于 Ed25519 验签的轻量热更新资源包（免重装大包）；macOS 发布包拆分为 `arm64` / `amd64` 瘦身；取消官方版本号白名单限制，默认开启升级自动自愈与总览页「一键恢复接入」。
- **v1.1.15–v1.1.17**：六入口分层导航（「总览 / 模型 / 会话 / 账号 / 用量 / 设置」）、服务商行内测活/补选/级联移除、带查询参数的 Work 页面增强修复与思考翻译凭据复用。
- **v1.1.4–v1.1.14**：CNB 国内镜像优先自动更新与 Ed25519 验签、直连子代理模型池配置、只读增量 `wire.jsonl` 用量采集、离线切换默认账号与「移除接管并还原」。
- **v1.1.0–v1.1.3**：新增可选「零网关直连模式」、macOS 应用内 AES-GCM 加密存储免钥匙串反复弹窗。
- **v1.0.0**：首个正式版（本机网关、多账号热切换、用量账本与预算保护、应用内自动更新与回滚）。

</details>

---

## 从源码构建

<details>
<summary><strong>展开构建、测试与打包命令</strong>（需要 Go 1.26.10，见 <code>go.mod</code>）</summary>

```sh
# 运行全部静态检查与测试
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...

# 构建 macOS 分架构应用与 DMG（ARCH 可选 arm64 / amd64 / universal）
VERSION=1.2.13 BUILD_ID=1.2.13-local ARCH=arm64 bash build/macos-dmg.sh

# 交叉构建 Windows amd64 便携包与用户级安装程序
VERSION=1.2.13 BUILD_ID=1.2.13-local bash build/windows.sh
```

更多关于证书管理、签名工具（`cmd/signrelease`）、开发态参数与内部架构契约，请查阅 [BUILDING.md](BUILDING.md) 与 [internal/kimi/INTERFACE.md](internal/kimi/INTERFACE.md)。

</details>

---

## 开源许可、第三方声明与贡献

- **开源许可**：[MIT License](LICENSE)
- **第三方组件声明**：[THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt)
- **贡献指南**：[CONTRIBUTING.md](CONTRIBUTING.md)
- **非官方声明**：本项目为独立社区开源工具，与月之暗面（Moonshot AI）/ Kimi 无隶属、赞助或背书关系，不修改官方客户端程序包体。
