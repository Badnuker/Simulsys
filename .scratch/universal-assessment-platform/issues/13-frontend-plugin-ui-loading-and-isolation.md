# 前端自定义插件 UI 加载与安全隔离方案

Type: grilling
Status: resolved
Blocked by: 05, 08

## Question

基于已确立的 TypeScript SPA 前端技术栈（[核心技术栈与 Problem Plugin 运行形态决策](./05-tech-stack-and-plugin-execution-model.md)）与 `Plugin Manifest` 中的三类可选前端扩展槽位（`ui_slots`: `problem_editor`、`answer_input`、`report_viewer`，见 [Problem Plugin 接口契约与多线程/多节点并行抽象](./08-plugin-sdk-and-parallelism-contract.md)），确定超出通用 JSON Schema 渲染能力的题型（例如代码编辑器语言模式、数学公式编辑器、Verilog/FST 波形查看器、交互题回放器）在前端的加载、通信与安全隔离规格：

1. **通用 Schema 渲染器 vs 自定义 UI 边界**：平台内置前端通用组件库默认覆盖哪些高复用控件（如多语言代码编辑器、Markdown/LaTeX 预览、附件上传、结构化日志/Diff 查看），从而让绝大多数题型仅靠 `Plugin Manifest` Schema + 内置 UI Hint 即可工作，只在真正需要专属交互时才引入自定义前端包？
2. **自定义扩展的打包、托管与动态加载形态**：`Plugin Package` 随附的前端静态资产由 `Panel` 如何按 `(plugin_id, plugin_version)` 托管与缓存？前端采用何种加载与隔离技术（例如：受限沙箱 `iframe` + `postMessage` 结构化桥接、隔离 Web Component / ESM 动态导入、还是混合分级方案），如何在“管理员审核安装受信任插件”的假设下兼顾渲染体验、样式防污染与防 XSS/凭证泄露（如隔离 Cookie/Auth Token）？
3. **宿主前端与插件槽位的结构化交互契约**：针对 `problem_editor`、`answer_input`、`report_viewer` 三个槽位，宿主前端向插件注入哪些只读上下文与数据（当前草稿/配置、`Grade Report`、受控 `ArtifactRef` 下载代理 URL、主题/只读态），插件如何回传状态变更、校验错误与附件上传请求，以及自定义组件加载失败或超时时的优雅降级策略（回退至通用 Schema/只读摘要视图）？

## Answer

新增领域术语 `Plugin UI Slot` 已同步沉淀至 [GLOSSARY.md](../../../GLOSSARY.md)，高转换成本架构取舍已记录于 [ADR-0008](../../../docs/adr/0008-sandboxed-plugin-ui-slots-and-host-proxied-bridge.md)。

### 1. 通用 Schema 渲染器、内置 Widget 与宿主控制权边界

- **Schema 管数据 + `ui_schema` 映射内置控件**：`Plugin Manifest` 的三份标准 JSON Schema（Draft 2020-12）负责数据结构与校验，配套声明式 `ui_schema`（UI Hints）映射到平台宿主 SPA 原生内置的 **6 类核心 Widget**：
  1. 基础表单与选项组（单选/多选/填空矩阵/键值对/折叠分组）；
  2. 多语言代码编辑器（语法高亮、行号、只读态、语言切换联动）；
  3. Markdown + LaTeX 富文本编辑器与安全预览（防 XSS 清洗）；
  4. 托管文件/多附件上传器（对接 `Answer Payload` 附件及类型/大小约束）；
  5. 只读代码/文本 Diff 与滚动终端日志查看器；
  6. 通用 `Grade Report` 视图（顶层 `Verdict`/总分、`Score Item` 树、`Stage`/`Case Run` 明细与 `ArtifactRef` 下载列表）。
- **零自定义前端覆盖面**：客观题、主观简答题、OI 编程题及基础 Verilog 题仅靠 JSON Schema + `ui_schema` 即可零自定义前端代码完整运行；自定义 `Plugin UI Slot` 仅作为高阶专属可视化/交互（如 FST/VCD 波形图、OI 交互对局回放器、专用公式/电路画布）的逃生舱。
- **宿主独占控制外壳**：
  - 保存/发布操作、学生提交确认与考试倒计时、测试数据包（Dataset）上传管理，以及 **`Review Record` 人工评阅表单**（Rubric 录分、评语、改分提交）始终由宿主 SPA 独占掌控；
  - `problem_editor` 与 `answer_input` 仅负责受控编辑态 JSON 值回传；`report_viewer` 严格作为**纯只读可视化渲染器**，默认以 **`mode: "augment"`** 嵌入宿主标准报告视图中（宿主始终保留顶层总览、`Score Item`、`Stage`/`Case Run` 与原始 `ArtifactRef` 下载列表），同时允许在 `Plugin Manifest` 中显式声明 `mode: "replace"` 接管报告主体（仍保留宿主外框与 `Review Record` 区域）。
- **默认拒绝的考生可见性裁剪（防答案泄露）**：遵循 [ADR-0002](../../../docs/adr/0002-tech-stack-and-plugin-execution-model.md)（`Panel` 永不执行插件后端代码），在 `problem_config_schema` 中引入声明式字段注解 **`x-student-visible: true`**（**默认 `false`，严格默认拒绝**）。`Panel` 服务端向考生侧渲染 `answer_input`（含通用渲染器与自定义槽位）及考生侧 `report_viewer` 时，自动按该注解投影出最小 `public_problem_config` 子集，杜绝标准答案或隐藏评判配置下发至考生浏览器。

### 2. 双轨隔离、离线静态资产托管与 Opaque Origin 安全基线

- **双轨隔离运行时**：
  - 平台内置通用 Widget 运行在宿主 SPA 原生组件中；
  - 所有通过 `Plugin Package` 注入的自定义 `Plugin UI Slot` **一律强制运行在无 `allow-same-origin` 的受限沙箱 `iframe`（`sandbox="allow-scripts"`，opaque origin）中**。即便插件代码本身由管理员审核安装，其渲染不可信学生提交内容、日志或仿真产物时一旦发生 XSS，也无法读取宿主 DOM、LocalStorage 或借助管理员/评阅人的 `HttpOnly` Cookie 调用 `Panel` API，同时天然隔离 CSS 与第三方前端框架冲突。
- **离线自包含打包与版本化托管**：
  - `Plugin Package` 随附的前端静态产物必须为**预构建、自包含、零外部 CDN 依赖**的静态文件集（JS/CSS/WASM/字体全部内置），适配纯离线校园内网自托管；`Panel` 导入包时校验摘要与单包体积上限。
  - `Panel` 通过不可变路径 `/plugin-assets/<plugin_id>/<plugin_version>/<path>` 只读托管静态资产（严格防路径穿越 + `Cache-Control: public, max-age=31536000, immutable`）。
  - 版本解析与后端调度保持一致：按 `(plugin_id, major)` 并存，加载历史 `Problem Revision` 或 `Evaluation` 时解析至 `Panel` 当前已注册且满足 `^major.minor` 兼容范围的最新同主版本前端资产。
- **Opaque Origin 下的 CORS 与零外联 CSP 协同**：
  - 因无 `allow-same-origin` 的 `iframe` 处于 `Origin: null`，浏览器将 `<script type="module">`、动态 `import()` 与字体加载视为跨源请求且 CSP `'self'` 不匹配宿主源；`/plugin-assets/<plugin_id>/<plugin_version>/*` 必须显式返回 **`Access-Control-Allow-Origin: *`**（仅托管公开不可变静态资源，**严禁 `Access-Control-Allow-Credentials`**）；
  - 响应头下发精确锁定至该插件版本前缀的 `Content-Security-Policy`（仅放行本版本前缀内的脚本/样式/图片/字体；清单声明 `needs_wasm: true` 时可追加 `'wasm-unsafe-eval'`），同时强制 **`connect-src 'none'`**、禁止 `form-action` 与顶级页面导航。

### 3. 点对点 `MessageChannel` 桥接协议与零外联数据通道

- **点对点握手与框架无关 Bridge SDK**：
  - 宿主加载 `iframe` 后经单次初始化握手建立专属 **`MessageChannel`（`MessagePort`）**（携带 `bridge_protocol_version` 与 `instance_id`），彻底避免同页多个插件实例（如综合测验多题同屏、批改页双槽位并列）间广播串音；
  - 平台提供零框架依赖的轻量 TypeScript Bridge SDK，插件作者可自由选用任意前端框架或纯 JS/WASM 编译为自包含包。
- **标准生命周期消息**：
  - `plugin → host`：`READY`（握手就绪与协议版本）、`CHANGE`（防抖回传 `{ value, client_errors? }`）、`RESIZE`（自报高度，由宿主按 `[minHeight, maxHeight]` 钳制防恶意撑爆）、`ERROR`（不可恢复内部故障）；
  - `host → plugin`：`INIT`（注入 `slot`、`mode: edit | readonly | review`、`theme` 及基础 Design Tokens、`locale` 与初始载荷）、`UPDATE_CONTEXT`（响应主题切换、考试截止自动切 `readonly`、`Grade Report` 实时刷新）。
- **三类数据与文件全收口宿主代理（保持 `connect-src 'none'`）**：
  1. **`report_viewer` 读取 `ArtifactRef`**：插件调用 `bridge.readArtifact(artifact_id, { offset?, length? })`（原生支持 Range 分块读取大文件如 FST/VCD 波形），由宿主 SPA 凭当前用户会话向 `Panel` 数据面拉取（透明兼容 `LocalFS` 与 `S3` 重定向），再以 **`Transferable ArrayBuffer` 零拷贝转移**回 `iframe`；宿主统一实施并发数、单块大小与总内存配额护栏（超限引导用户通过宿主原文件下载）；
  2. **`answer_input` 上传附件**：插件调用 `bridge.pickAndUploadFile({ accept, maxBytes })` 或 `bridge.uploadBlob(buffer, meta)` 委托宿主完成鉴权上传及后缀/体积校验，宿主回传规范化 `AttachmentRef` 供插件写入 `Answer Payload`；
  3. **`problem_editor` 数据包只读摘要**：测试数据包维护始终归宿主统一 Dataset 管理器；宿主仅向 `problem_editor` 注入当前草稿数据包的只读 `dataset_files_summary`（相对路径、字节数、摘要）供配置项下拉选择与校验。

### 4. 超时降级与双端校验护栏

- **确定性按槽位降级**：当自定义 `Plugin UI Slot` 静态资源加载失败、超过握手超时阈值（默认 `5s`）、上报不可恢复 `ERROR` 或用户/管理员主动点击“切换基础视图”时，宿主立即卸载故障 `iframe`，展示错误提示与“重试加载”入口，并按槽位无缝降级：
  - `problem_editor` → 降级至平台内置通用 JSON Schema 表单 / Schema 校验 JSON 源码编辑器，确保出题人随时可维护题目；
  - `answer_input` → 降级至平台内置通用 `answer_payload_schema` 渲染器（附清晰提示），确保考试期间绝不因自定义组件异常阻断交卷；
  - `report_viewer` → 折叠故障扩展区，完整保留宿主标准 `Grade Report` 与原始 `ArtifactRef` 下载入口。
- **宿主 + 服务端双层强校验**：宿主 SPA 在保存 `problem_config` 或提交 `Answer Payload` 前，始终独立使用 `Plugin Manifest` 中的 JSON Schema 校验插件回传值（不盲信插件自报的合法态），最终仍以 `Panel` 服务端强校验与发布期 `ValidateProblem` 为准。
