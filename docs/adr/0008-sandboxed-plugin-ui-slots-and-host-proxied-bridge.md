# 双轨前端隔离、零外联沙箱 Iframe 桥接与默认拒绝配置裁剪

Status: accepted

Web 前端采用双轨渲染边界：高频基础交互与核心业务外壳（提交确认、考试控制、数据包管理及 `Review Record` 人工评阅表单）由宿主 SPA 原生组件独占承担；所有通过 `Plugin Package` 注入的自定义 `Plugin UI Slot` 一律运行在禁用 `allow-same-origin` 的受限沙箱 `iframe`（`sandbox="allow-scripts"`，opaque origin）中，静态资产强制离线自包含且下发 `connect-src 'none'` 与精确版本前缀 CSP，所有评测产物读取与附件上传均经点对点 `MessageChannel` 由宿主代理完成，同时 `Panel` 服务端依据 `problem_config_schema` 的 `x-student-visible` 注解按默认拒绝策略裁剪考生可见配置。

## Considered Options

- **同文档 ESM 动态导入 + Web Component（Shadow DOM）**：零跨帧通信开销且组件复用直观，但插件与主 SPA 共享同一 Origin 与 JS 上下文；即便插件本身经管理员审核安装，只要在渲染不可信学生作答、终端日志或仿真产物时存在一处 XSS 漏洞，攻击者即可借助管理员或评阅人的 `HttpOnly` Cookie 直接向 `Panel` 发起同源写请求（如窃取隐藏测试数据或篡改成绩），且第三方插件的全局样式与前端框架版本极易污染宿主。
- **沙箱 `iframe` 配合短时能力 URL 与放宽 `connect-src` 直连数据面/对象存储**：可省去大体积产物经由宿主内存转发的步骤，但必须为 `Origin: null` 放宽 CSP `connect-src` 并在 `Panel` 及外部 `S3` 存储桶配置面向匿名源的跨源策略，同时增大短时签名 URL 经插件日志或渲染内容外泄的风险。
- **前端过滤 `problem_config` 敏感字段或放任插件自由读取全量配置**：在 `Panel` 永不执行插件后端代码（[ADR-0002](./0002-tech-stack-and-plugin-execution-model.md)）的前提下，若由浏览器端隐藏标准答案字段，任何考生打开网络面板即可直接窃取题库答案。
- **原生内置 Widget + 无 `allow-same-origin` 沙箱 `iframe` + 零 `connect-src` 宿主代理 `MessageChannel` + 服务端默认拒绝 `x-student-visible` 裁剪（采用）**：从浏览器安全模型层面彻底阻断 XSS 会话劫持与框架/样式冲突，适配纯离线内网部署并免除对象存储针对 `Origin: null` 的额外 CORS 复杂度，同时将常规题型留在零自定义前端代码的原生路径内。

## Consequences

- 由于禁用 `allow-same-origin` 后 `iframe` 处于 `Origin: null`，浏览器会将内部 `<script type="module">`、动态 `import()` 与字体请求视为跨源请求，且 CSP `'self'` 不再匹配宿主域名；因此 `Panel` 托管 `/plugin-assets/<plugin_id>/<plugin_version>/*` 必须显式返回 `Access-Control-Allow-Origin: *`（严禁 `Access-Control-Allow-Credentials`），并在 CSP 中精确放行该版本资产前缀（清单声明 `needs_wasm: true` 时追加 `'wasm-unsafe-eval'`）同时保持 `connect-src 'none'`。
- 所有自定义 `Plugin UI Slot` 只能通过平台提供的零框架依赖 TypeScript Bridge SDK 经点对点 `MessagePort` 与宿主通信：大体积 `ArtifactRef`（如 FST/VCD 波形）需采用 Range 分块读取并以 `Transferable ArrayBuffer` 零拷贝传回，宿主需维护内存与并发配额护栏；`answer_input` 附件上传委托宿主完成鉴权后回传 `AttachmentRef`。
- `Plugin Manifest` 作者凡希望在考生端 `answer_input` 或 `report_viewer` 中读取某项题目配置字段，必须在 `problem_config_schema` 中显式标注 `x-student-visible: true`；未标注字段一律由 `Panel` 服务端剥离，永不下发考生浏览器。
- 宿主前端必须为每个 `Plugin UI Slot` 实现 `5s` 握手超时、异常熔断与按槽位确定性降级（回退至通用 Schema 渲染器或标准报告视图）及独立 JSON Schema 二次校验，保证自定义 UI 故障绝不阻断出题、考试交卷与评阅主流程。

## Amendments / Clarifications

- **第一方 `plugin.oi_coding` 原生四标签出题工作台边界细化**：针对第一方 `plugin.oi_coding` 编程题，出题流程在多个视图间紧密耦合宿主独占持有的 `statement_md`（结构化题面与样例）、[数据包导入与预览](./0011-problem-authoring-lifecycle-and-dataset-workspace.md)以及 `x-student-visible` 考生可见性预览，因此宿主 SPA 为第一方 `plugin.oi_coding` 提供专用的原生 LibreOJ 风格四标签出题工作台（在可见性与源码页提供完整 JSON 源码编辑与实时校验诊断）。该细化严格维持既定安全与执行边界：
  - **保留 `ADR-0008` 安全隔离边界**：第一方 SPA 代码本就构建并运行在宿主 Origin 下，不引入动态外链或不可信脚本；所有经由 `Plugin Package` 安装的第三方自定义 `Plugin UI Slot` 仍一律严格隔离在禁用 `allow-same-origin` 的 `sandbox="allow-scripts"` `iframe` 与 `connect-src 'none'` CSP 之中。
  - **保留 [ADR-0002](./0002-tech-stack-and-plugin-execution-model.md) 执行边界**：浏览器端编程题语义提示仅作为建议性交互反馈。导入校验只检查数据包的声明式结构；`Panel` 服务端不执行插件后端代码，`Judge Node` 侧的 `ValidateProblem` 仍负责发布 `Problem Revision` 时的权威语义校验。
