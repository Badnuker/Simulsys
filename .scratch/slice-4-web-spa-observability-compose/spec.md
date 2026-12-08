# Slice 4 可测实现规格：Web SPA、沙箱 `Plugin UI Slot`、可观测性与 `Docker Compose` 一键包

Status: resolved

> **来源基线**：本规格从总架构规格（`.scratch/universal-assessment-platform/spec.md` v1.0）切分并细化 **Slice 4（Web SPA、沙箱 `Plugin UI Slot`、可观测性与 `Docker Compose` 一键包）**，融合已通过交互原型（`.scratch/slice-4-web-spa-observability-compose/prototype-slice4-ui.html`）确认的 Variant A 界面与布局结论，衔接已完成并合入的 Slice 1–3 垂直主干，用于直接拆票编码与自动化验收。  
> **权威词汇表**：`GLOSSARY.md`（全文严格遵循既定术语）  
> **架构决策遵循**：`ADR-0001` ～ `ADR-0010`（无冲突，全部严格遵守，不新增词汇表词条与 ADR）

---

## Problem Statement

完成 Slice 1–3 后，平台在后端与执行面已打通单机骨架、控制面公平调度、Tier 0 内置题型（`builtin.objective`、`builtin.short_answer`）与 Tier 1 沙箱外置 OI 编程/交互题插件（`plugin.oi_coding`），但平台仍然缺少可直接面向高校师生与运维者交付的三大核心拼图：

1. **缺乏可操作的全角色 Web 前端**：学生、出题人、教师/助教与管理员目前只能依赖原始 HTTP API 交互，无法在浏览器中直观完成做题、实时追踪多阶段评测进度、以零自定义前端代码渲染多题型表单/代码编辑器/公式与附件、进行人工 `Review Record` Rubric 评阅，或在统一管理后台维护题库、活动、节点、插件与故障排障。
2. **自定义 `Plugin UI Slot` 缺少安全托管与隔离桥接闭环**：超出平台通用表单能力的题型专属可视化或交互（如 OI 交互题对局回放器、未来的波形查看器）尚无 `Plugin Package` 前端静态资产导入托管机制、无 Opaque Origin 沙箱 `iframe` 严格 CSP/CORS 托管面，也无零框架依赖的点对点 `MessageChannel` 宿主代理 SDK 与超时降级护栏，直接引入第三方前端代码将面临管理员 `HttpOnly` Cookie 劫持与样式/框架污染风险。
3. **可观测性与一键自托管交付尚未收口**：双端运维端口尚缺标准低基数 Prometheus `/metrics`，`OpsStatus` 缺队列深度/等待时长与第 5 类存储/GC 红灯，且仓库缺少遵循 `ADR-0010` 安全红线（非 root、独立 `cgroupns: private`、严禁 `docker.sock`、私网传输校验）的官方 `Docker Compose` 一键包，导致课程与社团无法用一条命令把覆盖客观题、简答题与 OI 编程题的完整测评平台跑起来。

---

## Solution

在既有 Slice 1–3 控制面、数据面与外置插件运行时之上，交付面向自托管教学场景开箱即用的完整 Web SPA、安全沙箱 `Plugin UI Slot` 体系、轻量化可观测性闭环与 `Docker Compose` 一键包：

1. **全角色离线内嵌 TypeScript Web SPA（确认的 Variant A 结构化侧边栏外壳）**：基于 `React 19 + TypeScript + Vite + Tailwind CSS` 构建并内嵌于 `simulsys-panel` 静态二进制（支持零 Node 依赖的无阻断回退），内置 6 类原生宿主 Widget（含 CodeMirror 6、KaTeX + DOMPurify）驱动 `builtin.objective`、`builtin.short_answer`、`plugin.oi_coding` 零自定义前端完整运行；统一采用三子页学生工作流、视口等高对齐多栏工作台、纯单语 `zh-CN` / `en-US` 切换与 Light / Dark 双主题；同时补齐支撑 SPA 的 7 个最小后端 REST 与受鉴权 SSE 端点。
2. **`Plugin Package` 前端静态资产托管与零外联沙箱 `Plugin UI Slot` 桥接**：支持管理员上传 `.tar.gz`/`.zip` `Plugin Package` 与首启目录幂等导入（严格忽略节点侧执行器配置），将静态资产存入既有 `BlobStore` 并同步登记引用，经不可变 `/plugin-assets/{plugin_id}/{version}/{path...}` 路径下发严格 Opaque Origin CORS 与 `connect-src 'none'` 版本前缀 CSP；交付零框架依赖 TypeScript Bridge SDK、宿主点对点 `MessageChannel` 代理（含受配额约束的 Range 零拷贝 `readArtifact` 与受鉴权附件上传）、`5s` 握手超时/报错确定性降级与双端 JSON Schema 强校验，并配套交付 `plugin.oi_coding` 真实 `report_viewer` 槽位与全槽位参考测试包。
3. **低基数 Prometheus `/metrics`、第 5 类红灯与在线排障闭环**：为 `Panel`（`:2079`）与 `Judge Node`（`:2080`）补齐基于独立 Registry 的低基数 Prometheus `/metrics` 及可选 Bearer Token 保护、日志级别/格式配置、`OpsStatus` 队列深度/等待时长与中央 `BlobStore` GC 连续失败/磁盘余量第 5 类红灯，以及管理员 `Work Unit` 尝试时间线与三级脱敏 `DiagnosticSummary` 排障工作台。
4. **`Docker Compose` 一键交付包**：提供根目录一键拉起的四服务编排（`postgres` + `panel` + `judge-node` + 独立 `cgroupns: private` `go-judge` 边车）与可选 `--profile tls`（Caddy），预装并首启幂等注册内置题型与 `plugin.oi_coding`、自动创建首个 `Admin` 并完成本地 `Judge Node` 单次令牌注册、启用共享 `:ro` 存储卷与私网 CIDR DNS 白名单校验，实现“一条命令即跑通客观题、简答题与 OI 编程题”。

---

## User Stories

### 一、Web SPA 应用外壳、认证与导航体验

1. 作为任意未登录用户，我希望访问 `Panel` 根路径即可加载离线自包含的 Web SPA，并在登录页自动获知站点是否开放自注册，以便无需翻阅文档即可登录或按权限完成注册。
2. 作为已登录用户，我希望应用采用稳定的左侧角色自适应导航栏、顶部面包屑/工具栏与全宽响应式工作区（Variant A），以便在宽屏设备上高效处理代码编辑、多栏审阅与监控表格而不出现大片右侧留白。
3. 作为已登录用户，我希望界面默认采用纯单语简体中文（`zh-CN`）并可在顶部工具栏一键切换为纯单语英文（`en-US`），所有平台文案、判定标签、角色名与告警横幅均彻底单语化且不混排双语，同时仅保留协议与代码标识符原样显示，以便获得清晰专业的阅读体验。
4. 作为已登录用户，我希望在顶部工具栏一键切换 Light / Dark 双主题，且切换主题或语言时已挂载的沙箱 `Plugin UI Slot` 实时同步外观与语言而不重载 `iframe`，以便在编辑或查看复杂报告时不丢失当前视图状态。
5. 作为已登录用户，我希望在个人中心修改密码以及创建、查看和吊销带作用域与过期时间的个人 API Token（PAT），并在任意写操作中由前端自动附带 `X-CSRF-Token` 与 `HumanSession` Cookie，以便安全使用 Web 界面与自动化脚本。
6. 作为系统安全守护者，我希望 `Panel` 仅对非 `/api/*`、非 `/data/*`、非 `/plugin-assets/*` 的前端路由执行 SPA `index.html` 回退，而所有未知 API、数据面或插件资产路径一律返回严格 `404`，以便杜绝接口误匹配或安全边界混淆。

### 二、学生端统一做题工作流、6 类内置 Widget 与实时进度

7. 作为 `Student`，我希望所有 `Problem` 详情页无论底层绑定何种 `Problem Plugin`，均统一呈现 **题目与作答（Solve）**、**评测报告（Grade Report）** 与 **提交历史（Submissions）** 三个子页，以便在不同题型间保持一致的心智模型。
8. 作为 `Student`，我希望针对代码题（`plugin.oi_coding`）与主观简答题（`builtin.short_answer`），“题目与作答”采用等高视口锁定双栏布局（左栏滚动阅读经 KaTeX + DOMPurify 安全渲染的题目正文与允许配置，右栏承载代码编辑器或 Markdown+LaTeX 编辑器与附件上传器，底部固定最新判定与提交按钮），以便长代码或长文档作答时左右底边整齐对齐、提交按钮始终触手可及。
9. 作为 `Student`，我希望针对客观题（`builtin.objective`），“题目与作答”由 `ui_schema` 驱动切换为单据式布局（`inline_sheet`）：左侧宽栏直接连续呈现题干与单选/多选/填空卡片，右侧窄栏展示答题卡完成进度、最新结果与底部固定提交按钮，以便消除冗余的空白描述栏并快速定位漏答题项。
10. 作为 `Student`，我希望在使用内置代码编辑器作答 `plugin.oi_coding` 题目时，语言下拉列表严格受限于服务端经 `x-student-visible` 裁剪下发的 `allowed_languages`，切换语言自动切换 CodeMirror 6 语法高亮模式，且仅通过面向普通用户的插件 UI 描述符接口获取 `answer_payload_schema`、`ui_schema` 与 `ui_slots`（不暴露管理元信息），以便安全流畅地完成作答。
11. 作为 `Student`，我希望在提交 `Answer Payload` 前宿主前端自动依据 `answer_payload_schema` 执行独立客户端 JSON Schema 二次校验并在字段级提示错误，校验通过并提交后自动跳转至全宽“评测报告”子页，以便减少无效提交并第一时间观察评测结果。
12. 作为 `Student`，我希望在评测进行期间通过受鉴权 SSE 流实时看到当前 `Evaluation` 的生命周期状态跃迁、各 `Stage` 与 `Stage Unit` 的 `live_progress` 完成进度与滚动日志尾部；当网络抖动导致 SSE 断开时自动无缝降级为短轮询直至终态；当所属 `Assessment` 在活动进行中配置为 `none` 可见性时，SSE 严格遵循服务端裁剪绝不泄露隐藏测点、日志或 `Verdict`，以便既获得即时反馈又守住考试保密规则。
13. 作为 `Student`，我希望在全宽“评测报告”子页查看顶层 `Verdict` 与归一化/折算分值、按 `Score Item` 拆分的得分明细、按 `Stage` 与 `Case Run` 展示的耗时/内存/Diff 与日志、受服务端可见性鉴权保护的原始 `ArtifactRef` 下载列表，以及来自 `Review Record` 的公开评语与改分提示，以便清晰理解得分依据。
14. 作为 `Student`，我希望浏览自己可见的 `Assessment` 列表（已加入、`public` 或通过邀请码加入）、开启个人 `Assessment Attempt` 并在顶部工具栏实时看到单色时钟图标与个人有效截止倒计时；当时间截止时作答控件自动切换为 `readonly` 并同步至所有已挂载插件槽位，以便清晰掌握作答时间边界。
15. 作为 `Student`，我希望在“提交历史”子页与全局“我的提交”页面按题目、活动或状态分页浏览历史 `Submission` 并一键查看对应 `Grade Report` 与重测状态，以便随时回溯历次作答记录。

### 三、题库编排、测评活动管理与人工评阅工作台

16. 作为 `Problem Maintainer` 或 `Instructor`，我希望创建 `Problem` 草稿并在等高三栏出题工作台中同时操作：**只读 `Dataset Manifest` 摘要与数据包上传管理**、**基于 `ui_schema` 的 `problem_config` 表单/JSON 源码切换编辑器**、以及**实时 `x-student-visible` 考生可见视角预览**，以便直观核对哪些敏感字段（如标准答案、测试点路径、参考解答）被默认拒绝剥离。
17. 作为 `Problem Maintainer`，我希望查询草稿或指定 `Problem Revision` 的只读 `Dataset Manifest` 文件列表摘要（路径、字节数、模式、摘要）而不会误触发高危“原始测试数据包下载”审计，同时确保非该题维护者的 `Assessment Grader` 调用该摘要接口被严格拒绝返回 `403`（遵循 `FP-6`），以便安全编排测试点引用。
18. 作为 `Problem Maintainer`，我希望在发布 `Problem Revision` 时由宿主独占触发 `ValidateProblem` 动态校验，若存在配置或测试数据包缺失错误，直接在界面结构化展示逐条 `ValidationDiagnostic`（路径、错误码、说明）定位修题；发布成功后可查看历史不可变 `Problem Revision` 列表并按规则归档或删除未引用版本，以及管理该题的 `Problem Maintainer` 协作者名单。
19. 作为 `Assessment Manager`，我希望在 Web 界面创建与配置 `Assessment`（时间窗口、个人限时、迟交扣分模式、提交配额、取分策略与双阶段可见性）、引用自维护 `private` 题或任意 `public` 题添加 `Assessment Item` 并设置分值覆盖、管理参与者与 `Assessment Manager`/`Assessment Grader` 协作者名单、手动关闭活动、查看与重建成绩册（Gradebook）以及发起单条/批量/强制 `Rejudge`（附非空原因与跳过已评阅保护确认），以便完整组织课程作业与校内考试。
20. 作为 `Assessment Grader` 或 `Assessment Manager`，我希望在等高三栏评阅工作台中按活动筛选 `AwaitingReview` 待评阅提交队列，在中间栏查阅学生 `Answer Payload`、附件、自动预检 `Grade Report` 及授权可见的 `reference_solution`/Rubric 参考，在右栏通过**宿主独占掌控的 `Review Record` 表单**逐项填写 Rubric `score_item_scores`（或提交 `score_override` 改分、公开评语、永不下发考生的 `internal_note`、以及仅 `Assessment Manager`/`Admin` 可用的迟交豁免 `waive_late_penalty`），并确保评阅人对自身提交的硬禁止自评规则在前端与服务端同时生效，以便高效准确地完成人工评阅与复核。

### 四、`Plugin Package` 前端资产托管与零外联沙箱 `Plugin UI Slot`

21. 作为 `Admin`，我希望在插件管理页上传标准 `.tar.gz` 或 `.zip` 格式的 `Plugin Package`（含 `manifest.json` 与可选 `web/` 离线静态资产）完成导入注册，或保留原有纯 JSON 注册无自定义前端的插件；导入时服务端严格拒绝路径穿越、绝对路径、符号链接及超额体积（`> 32 MiB`）或文件数（`> 500`），并校验清单中声明的 `ui_slots.*.entry` 均真实存在于 `web/` 内，且硬性忽略 `runtime.json`（永不解析或执行节点侧命令），以便守住 `ADR-0002` 与 `ADR-0008` 安全边界。
22. 作为系统运维者，我希望上传或首启导入的 `Plugin Package` 前端静态资产存入统一 `BlobStore` 并在 PostgreSQL 登记不可变路径映射与 `blob_references(owner_type='plugin_asset')`，卸载未被引用的插件版本时同步释放对应引用交由 Mark-and-Sweep GC 回收，以便最小灾备真源依然严格收敛且平滑衔接未来 `S3` 后端。
23. 作为浏览器安全守护者，我希望 `Panel` 通过不可变路径 `/plugin-assets/{plugin_id}/{version}/{path...}` 托管前端静态资产时返回精确 MIME 类型（含 JS Module 与 WASM）、`Cache-Control: public, max-age=31536000, immutable`、`X-Content-Type-Options: nosniff`、`Access-Control-Allow-Origin: *`（严禁 `Access-Control-Allow-Credentials`），并对 HTML 入口下发锁定至该版本前缀的 CSP（`default-src 'none'`、`connect-src 'none'`、`form-action 'none'`、`base-uri 'none'`、`frame-ancestors 'self'`，仅在 `needs_wasm: true` 时追加 `'wasm-unsafe-eval'`），以便在 `sandbox="allow-scripts"`（无 `allow-same-origin`，`Origin: null`）下彻底阻断同源 Cookie 窃取、外部网络请求与跨域嵌入，同时正常加载离线 ES Module 与 WASM。
24. 作为 `Problem Plugin` 开发者，我希望通过平台提供的零框架依赖 TypeScript Bridge SDK 接入宿主 SPA，经单次握手建立点对点 `MessageChannel`（防同页多槽位串音），响应 `INIT` 与 `UPDATE_CONTEXT`（主题、Design Tokens、语言、只读态、最新数据）并上报 `READY`、`CHANGE`、`RESIZE`（高度由宿主钳制在 `[80px, 4000px]`）与 `ERROR`，以便用任意前端技术栈快速构建离线自包含的 `problem_editor`、`answer_input` 或 `report_viewer` 槽位。
25. 作为 `Problem Plugin` 开发者与安全守护者，我希望处于 `connect-src 'none'` 的沙箱 `report_viewer` 通过 `bridge.readArtifact(artifactId, { offset?, length? })` 请求评测产物时，宿主严格仅从当前已裁剪的 `GradeReport.artifacts[]` 解析对应 `sha256` 并凭用户会话经 `Panel` 数据面 Range 接口拉取，再以 `Transferable ArrayBuffer` 零拷贝传回，同时强制执行单块上限 `4 MiB`（超限产物拒绝对省略 `length` 的整文件读取）、单槽位并发上限 `4` 与单槽位会话累计配额 `64 MiB`，以便既支持大体积日志/波形分块预览又严防越权遍历与内存打爆。
26. 作为 `Problem Plugin` 开发者，我希望处于沙箱的 `answer_input` 通过 `bridge.pickAndUploadFile` 或 `bridge.uploadBlob` 委托宿主按当前上下文（自由练习或 `Assessment` 上传端点）完成鉴权上传并回传规范化 `AttachmentRef`，同时 `problem_editor` 通过宿主注入接收只读 `dataset_files_summary`，以便在不放宽 `connect-src 'none'` 的前提下支持富交互附件与配置选择。
27. 作为 `Student`、`Problem Maintainer` 或 `Assessment Grader`，我希望当任意自定义 `Plugin UI Slot` 出现资产加载失败、超过 `5s` 握手超时、上报不可恢复 `ERROR`，或我主动点击槽位右上角“切换基础视图”时，宿主立即卸载故障 `iframe`、清晰提示原因并提供“重试加载”入口，同时按槽位确定性降级（`problem_editor` 回退通用 Schema 表单/JSON 编辑器，`answer_input` 回退通用 `answer_payload_schema` 渲染器，`report_viewer` 折叠扩展区并完整保留宿主标准报告与原始 `ArtifactRef` 下载列表），以便任何插件前端故障绝不阻断出题、交卷或评阅。
28. 作为 `Student` 与 `Assessment Grader`，我希望 `plugin.oi_coding` 开箱提供 `mode: "augment"` 的沙箱 `report_viewer` 槽位，在交互题评测完成后经 `MessageChannel` `readArtifact` 分块读取 `interactive-*.log` 附件并结合 `exit_order` / 资源指标直观呈现双进程交互时间线，同时仓库附带覆盖全部 3 类槽位（含 `needs_wasm: true`、附件上传、超时与崩溃降级）的参考测试 `Plugin Package`，以便在真实业务与自动化测试中全面验证沙箱桥接契约。

### 五、轻量化可观测性、5 类红灯与在线排障

29. 作为系统运维者，我希望 `Panel`（默认 `127.0.0.1:2079`）与 `Judge Node`（默认 `127.0.0.1:2080`）均在运维端口暴露标准 Prometheus OpenMetrics `/metrics` 端点（使用独立 Registry），完整导出 `ADR-0010` 规定的队列深度/等待时长、评测计数与耗时、节点在线/Credit、无匹配滞留数、GC 运行计数、数据库连接池、沙箱执行计数与耗时、节点缓存命中/空间及插件重启/熔断状态指标，且严格禁止任何高基数业务 ID 进入标签，以便对接既有 Prometheus/Grafana 而不引发时序爆炸。
30. 作为系统运维者，我希望在将运维端口绑定至非回环内网地址时可通过 `SIMULSYS_OPS_BEARER_TOKEN` 强制要求 `/metrics` 携带 Bearer Token（常数时间校验），同时保持 `/healthz` 与 `/readyz` 默认免鉴权兼容容器编排健康探针，并可通过 `SIMULSYS_LOG_LEVEL` 与 `SIMULSYS_LOG_FORMAT`（`json` | `text`）统一控制双端 `slog` 输出，以便在生产与本地开发间灵活切换。
31. 作为 `Admin`，我希望在内置实时运维页（按 5s 周期刷新对齐心跳）一览集群总体与逐 `Execution Class` 队列深度/最老等待时长、所有 `Judge Node` 在线/`Draining`/Credit/磁盘水位/边车健康/插件熔断状态，并醒目呈现 5 类高危故障红灯横幅：① 无匹配在线节点的 `Work Unit` 滞留 `> 60s`；② 任一在线节点触及磁盘红线致可用 Credit 归零；③ 任一节点外置插件处于 `open` 熔断态；④ 任一节点 `go-judge` 边车失活或活跃节点非预期失联；⑤ 中央 `BlobStore` 后台 GC 连续失败 `≥ 2` 次或 `Panel` 本地 `storage/` 磁盘余量低于阈值（默认 `< 1 GiB` 或 `< 10%`），以便不部署额外监控栈即可一眼发现集群异常。
32. 作为 `Admin`，我希望在后台一站式签发 15 分钟单次 `Enrollment Token`、切换节点 `Draining`、即时吊销异常 `Node Credential`、批量导入（CSV/JSON）与管理用户角色/停用状态、切换自注册开关、检索并导出不可变 `Audit Log`（JSON/NDJSON/CSV），以便脱离命令行完成日常治理。
33. 作为 `Admin`，我希望在 `SystemError` 故障排障页筛选 `Failed` 状态评测并展开完整 `Work Unit` 尝试时间线（含 `stage_id`、`unit_id`、`attempt_no`、`lease_id`、`node_id`、`error_category`、脱敏后的 `DiagnosticSummary` 尾部日志及可选 14 天 TTL 溢出诊断附件查看），同时确认 `Student` 与 `Problem Maintainer`/`Assessment Manager` 在各自视角中依然严格执行三级脱敏裁切，以便快速定位插件崩溃、沙箱异常或节点断连根因且不泄露基础设施隐私。

### 六、`Docker Compose` 一键交付包与开箱首启体验

34. 作为自托管课程教师或社团管理员，我希望在克隆仓库后只需在根目录复制 `.env.example` 为 `.env` 并执行一条 `docker compose up -d`，即可一键拉起 `postgres`（16+）+ `panel` + `judge-node` + `go-judge` 四服务，全部以非 root 身份运行且 `go-judge` 强制独立 `cgroupns: private` 与 `-no-fallback`、严禁挂载宿主机 `docker.sock` 与 `--cgroupns=host`，以便以最小运维门槛获得符合 `ADR-0004` / `ADR-0010` 安全底线的生产级教学环境。
35. 作为自托管课程教师，我希望 `docker compose up -d` 首次启动后无需手工执行数据库或注册命令，即幂等完成首个 `Admin` 账号创建、内置 `builtin.objective`/`builtin.short_answer` 与预装 `plugin.oi_coding`（含其交互回放 `report_viewer` 前端资产）的自动注册启用，以及本地 `Judge Node` 凭单次引导令牌自动换取持久化 `Node Credential` 上线，以便打开浏览器登录后立即可创建并评通客观题、主观简答题与 C/C++/Python 3 OI 编程题。
36. 作为系统安全守护者，我希望 `Docker Compose` 默认使用专用私有桥接子网且不将 `:2078` 控制面端口暴露至宿主机公网接口；当单机容器间启用 `local_insecure_transport=true` 并配置显式私有 CIDR 白名单时，`Judge Node` 在使用服务域名（如 `panel:2078`）建连前必须执行 DNS 解析并校验全部解析结果非空且每一个 IP 均为私有地址并落入显式白名单 CIDR（否则拒绝启动），同时始终执行完整 `Node Credential` 鉴权，以便兼顾一键包零证书摩擦与绝不向公网/局域网明文暴露的铁律。
37. 作为自托管运维者，我希望 `Docker Compose` 默认直出 `:2077` 以便无缝接入校园既有 Nginx/Traefik 反代，同时支持通过 `docker compose --profile tls up -d` 一键拉起 Caddy 自动 HTTPS；本地 `Judge Node` 以 `:ro` 挂载共享 `storage/blobs/` 与 `storage/datasets/`、以读写挂载 `storage/staging/` 并通过 `INTERNAL_DATA_BASE_URL` 规避 Hairpin NAT；所有容器显式配置 `json-file` 日志轮转上限，以便长期稳定运行不打爆宿主机磁盘。

---

## Implementation Decisions

### 1. Web 前端架构、内嵌构建与 Variant A 界面规范
- **前端工程与构建链**：采用 `pnpm` workspace 统一管理宿主 Web SPA 包与零框架依赖的 TypeScript Bridge SDK 包（外加 `plugin.oi_coding` 槽位与测试参考槽位的离线静态构建）。SPA 基于 **React 19 + TypeScript + Vite + Tailwind CSS**，代码编辑器采用 **CodeMirror 6**（按需打包 C/C++/Python/JSON/Verilog 等语法高亮与只读态），Markdown + 数学公式采用 **KaTeX + DOMPurify** 安全渲染，全量静态依赖（含字体与样式）离线自包含，严禁引用任何外部 CDN。
- **Go 二进制静态内嵌与路由回退**：`simulsys-panel` 通过独立内嵌前端资产模块使用 `go:embed` 将构建产物打包进单一静态二进制，并保留极简无阻断占位页面使 `go test ./...` 在无 Node 构建环境时正常通过；HTTP 路由仅对非 `/api/*`、非 `/data/*`、非 `/plugin-assets/*` 的静态缺失 GET 请求回退至 `index.html`，所有未知 API、数据面或插件资产路径强制返回标准 `404`。
- **确认的 Variant A 应用外壳与布局规则**（经交互原型验证）：
  - 固定 `256px` 角色自适应左侧导航栏（按“学习与作答 / 题库与评阅 / 系统运维”分组显示）+ 吸顶面包屑与工具栏 + 全宽响应式主内容区（不设人为窄 `max-width` 限制导致宽屏右侧留白），采用舒适可读的字号与留白尺度（基准正文 `15px`）。
  - **学生端统一三子页**：所有题目页固定提供 **题目与作答**、**评测报告**、**提交历史** 三个子页；提交后自动切换至全宽“评测报告”子页，让 `Grade Report` 表格与 `report_viewer` 自定义槽位获得完整横向视口。
  - **视口等高对齐多栏工作台**：学生双栏作答页、出题人三栏工作台（只读 `Dataset Manifest` 摘要 / `problem_config` 表单与源码 / 实时 `x-student-visible` 考生预览）与评阅人三栏工作台（`AwaitingReview` 队列 / `Answer Payload` 查阅 / 宿主独占 `Review Record` Rubric 面板）统一采用视口锁定等高拉伸容器，栏内独立滚动、顶栏与底栏操作区固定对齐。
  - **纯单语国际化与无卡通图标纪律**：默认 `zh-CN` 并支持一键切换 `en-US`，同一语言下所有 UI 文本严格纯单语（不混排中英文双标），仅保留协议与代码标识符原样；正文按钮、标签与提示禁止使用卡通 Emoji，统一使用文字或极简线性单色 SVG 图标（顶部右侧工具栏提供倒计时单色时钟、Light/Dark 单色日月切换、国旗语言切换与单色登出图标）。
- **声明式 `ui_schema` 契约与 3 类现役题型补齐**：在 `Plugin Manifest` 结构体中新增可选 `ui_schema` 字段，映射宿主 6 类原生内置 Widget（`form`、`code_editor`、`markdown_editor`、`attachment_uploader`、`diff_log_viewer`、`grade_report`），并按原型验证结论纳入 `answer_input.workspace_layout`（`"split" | "inline_sheet"`）与字段联动提示；在 `1.0.0` 就地为 `builtin.objective`、`builtin.short_answer`、`plugin.oi_coding` 补齐 `ui_schema`（并在 `plugin.oi_coding` 增配 `ui_slots.report_viewer`）。以下为原型沉淀的 `ui_schema` 核心结构示例（经裁切保留决策字段）：

```json
// 源自交互原型沉淀的 ui_schema 决策形态（覆盖 3 类现役题型）
{
  "plugin.oi_coding@1.0.0": {
    "answer_input": {
      "widget": "code_editor",
      "workspace_layout": "split",
      "language_field": "language",
      "code_field": "source_code",
      "allowed_languages_from": "public_problem_config.allowed_languages"
    },
    "problem_editor": { "widget": "form" },
    "report_viewer": { "widget": "grade_report" }
  },
  "builtin.objective@1.0.0": {
    "answer_input": {
      "widget": "form",
      "workspace_layout": "inline_sheet",
      "layout": "item_cards"
    },
    "problem_editor": { "widget": "form" },
    "report_viewer": { "widget": "grade_report" }
  },
  "builtin.short_answer@1.0.0": {
    "answer_input": {
      "widget": "markdown_editor",
      "workspace_layout": "split",
      "attachments_widget": "attachment_uploader"
    },
    "problem_editor": { "widget": "form" },
    "report_viewer": { "widget": "grade_report" }
  }
}
```

### 2. 支撑全角色 SPA 的 7 个最小新增后端 API 与 SSE 契约
所有新增端点均接入既有认证中间件（`HumanSession` + `X-CSRF-Token` / `PAT` 作用域 + `ADR-0007` 三类主体硬隔离）：
1. **`GET /api/v1/auth/config`**：公开只读，返回 `{ "self_registration_enabled": bool }`。
2. **`GET /api/v1/plugins/{plugin_id}/ui-descriptor?version=<semver>`**：任意已认证人类用户可读；服务端按 `^major.minor.0` 解析至当前已启用的最高同主版本，**仅返回** `plugin_id`、`requested_version`、`resolved_version`、`display_name`、`execution_mode`、`answer_payload_schema`、`ui_schema`、`ui_slots`、`assets_base_url`（不返回非公开管理信息）；无匹配已启用版本返 `404`。
3. **`GET /api/v1/problems/{problem_id}/dataset/summary?revision_id=<optional>`**：仅限该题 `Problem Maintainer` 与 `Admin`（严格落实 `FP-6`，非维护者的 `Assessment Grader` 返回 `403`）；返回当前草稿或指定 `Problem Revision` 的 `dataset_digest`、`file_count`、`total_bytes` 及规范化文件清单 `{ path, size_bytes, mode, sha256 }`，因不含文件内容不触发“原始数据包下载”审计。
4. **`GET /api/v1/assessments`**：支持游标分页，按角色自动过滤：`Admin` 返回全量；其余用户仅返回自己已加入、任 `Assessment Manager`/`Assessment Grader` 或 `access_mode = public` 的 `Assessment`。
5. **`GET /api/v1/submissions`**：支持游标分页及 `problem_id`、`assessment_id`、`status`、`verdict` 过滤：`Student` 及无目标活动协作权的用户仅见本人提交；`Assessment Manager`/`Assessment Grader` 传入自己有权的 `assessment_id` 时可见该活动提交（支持按 `status=AwaitingReview` 拉取待评队列）；`Admin` 支持全局筛选（驱动 `status=Failed` 排障列表）；响应字段仍经既有可见性裁剪策略过滤。
6. **`GET /api/v1/evaluations/{evaluation_id}/events`**：受鉴权 `text/event-stream` SSE 端点，复用 `GetEvaluation` 的完整权限检查与双阶段可见性裁剪；调度器与评测状态机在每次状态跃迁与内存 `live_progress` 更新时向既有 `EventBroker` 按 `evaluation:<id>` 主题发布轻量事件（零额外数据库写盘）；建连即推首帧裁剪后快照，随后增量转发经相同可见性策略裁剪的事件（若 `during_assessment = none` 则绝不推送隐藏进度/日志/`Verdict`），周期发送 SSE 注释心跳防反代空闲断流，进入终态（`Completed`/`Failed`/`Canceled`/`AwaitingReview`）推送终态帧后主动关闭连接；客户端遇断流自动退回短轮询。
7. **`GET /api/v1/admin/evaluations/{evaluation_id}/work-units`**：仅 `Admin` 可访问，返回该次 `Evaluation` 关联的全部 `Work Unit` 尝试记录（按 `stage_id`、`unit_id`、`attempt_no` 排序），包含 `work_unit_id`、`kind`、`execution_class`、`status`、`node_id`、`lease_id`、`attempt_no`、起止时间、完整脱敏 `DiagnosticSummary` 及可选诊断溢出 `ArtifactRef` 下载引用（同时确保数据面允许 `Admin` 下载该诊断溢出附件，其余角色继续禁止）。

### 3. `Plugin Package` 静态资产托管、CSP/CORS 与 `MessageChannel` Bridge SDK
- **数据库迁移与 `BlobStore` 统一托管**：新增前向 SQL 迁移创建 `plugin_assets` 表，存储 `(plugin_id, version, asset_path) → (blob_sha256, content_type, size_bytes)` 并设复合主键；所有静态资产对象存入 `BlobStore` 并同事务登记 `blob_references(owner_type = 'plugin_asset', owner_id = '<plugin_id>@<version>')`。卸载未被引用的插件版本时同事务删除 `plugin_assets` 并解除对应 `blob_references`，由既有 Mark-and-Sweep GC 延迟回收物理 Blob。
- **双通道 `Plugin Package` 导入与校验**：
  - `POST /api/v1/admin/plugins/packages`（仅 `Admin`）：接收 `multipart/form-data`（支持 `.tar.gz` 与 `.zip`），安全解包校验严禁路径穿越、绝对路径、符号链接与特殊文件；强制总解压体积 `≤ 32 MiB`、文件数 `≤ 500`；要求根目录含合法 `manifest.json`，仅提取 `web/` 下静态文件并**硬性忽略 `runtime.json` 及非 `web/` 文件**；若 `manifest.json` 声明了 `ui_slots`，必须校验每个槽位的 `entry` 相对路径无越界且在 `web/` 中真实存在，同时校验 `mode`（`augment` | `replace`）与 `needs_wasm` 布尔值；导入成功记录 `Audit Log`。
  - 首启目录幂等引导：新增可选配置 `SIMULSYS_BOOTSTRAP_PLUGINS_DIR`；`Panel` 获取单活锁并完成迁移后，幂等注册内置 `builtin.objective` 与 `builtin.short_answer` 清单，并扫描该目录下 `<plugin_id>/<version>/{manifest.json, web/}`（同样硬忽略 `runtime.json`）导入尚未注册的插件与前端资产，已存在版本自动跳过。
- **不可变 `/plugin-assets/{plugin_id}/{version}/{path...}` 响应契约**：
  - 严格规范化并校验相对路径，按 `plugin_assets` 精确查表从 `BlobStore` 流式输出（未注册或不存在返 `404`）；
  - 统一返回准确 `Content-Type`（含 `.html`、`.js`/`.mjs` → `text/javascript; charset=utf-8`、`.css`、`.svg`、`.wasm` → `application/wasm`、`.woff2` 等）、`Cache-Control: public, max-age=31536000, immutable`、`X-Content-Type-Options: nosniff` 与 **`Access-Control-Allow-Origin: *`**（**严禁**返回 `Access-Control-Allow-Credentials`）；
  - 对 HTML 入口响应动态构造精确版本前缀 CSP（Origin 优先取 `PUBLIC_BASE_URL` 源，未配置时基于受 `TRUSTED_PROXIES` 校验的请求协议与 Host 推导）：`default-src 'none'; script-src <origin>/plugin-assets/<id>/<ver>/; style-src <origin>/plugin-assets/<id>/<ver>/ 'unsafe-inline'; img-src <origin>/plugin-assets/<id>/<ver>/ data: blob:; font-src <origin>/plugin-assets/<id>/<ver>/; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'`；仅当对应 `ui_slots` 声明 `needs_wasm: true` 时在 `script-src` 追加 `'wasm-unsafe-eval'`。
- **点对点 `MessageChannel` Bridge SDK 与宿主安全护栏**：
  - 宿主渲染任意自定义 `Plugin UI Slot` 强制设置 `sandbox="allow-scripts"`（绝不附加 `allow-same-origin`），加载后通过 `MessageChannel` 传递专属 `MessagePort` 建立点对点信道，并启动 **`5s` 握手超时定时器**；超时、加载失败、收到 `ERROR` 或用户点击“切换基础视图”立即卸载 `iframe` 并按槽位执行 `ADR-0008` 确定性降级（附错误说明与“重试加载”按钮）。
  - 宿主代理三类数据通道维持 `connect-src 'none'`：① `readArtifact(artifactId, { offset?, length? })` 仅从当前已裁剪 `GradeReport.artifacts[]` 按 `artifact_id`/`name`/`sha256` 映射目标 `sha256`，凭当前会话经 `/data/v1/submissions/{submission_id}/artifacts/{sha256}` 发 HTTP `Range` 请求，强制**单块上限 `4 MiB`**（大产物省略 `length` 直接拒绝）、**每槽位实例并发上限 `4`**、**每槽位会话累计配额 `64 MiB`**，以 `Transferable ArrayBuffer` 零拷贝传回；② `pickAndUploadFile`/`uploadBlob` 自动按自由练习或 `Assessment` 上下文调用对应数据面上传端点并回传 `AttachmentRef`；③ `problem_editor` 仅接收宿主注入的只读 `dataset_files_summary`。
  - `RESIZE` 高度钳制于 `[80px, 4000px]`；所有 `CHANGE` 写回值在保存或提交前由宿主 SPA 独立执行 JSON Schema 二次校验，最终以 `Panel` 服务端强校验为准。
  - 以下为交互原型沉淀并收敛的 Bridge 协议消息契约（裁切保留决策类型）：

```ts
// 源自交互原型沉淀的 MessageChannel Bridge 协议核心消息类型（bridge_protocol_version = "1"）
type HandshakeMessage = {
  type: 'BRIDGE_HANDSHAKE';
  bridge_protocol_version: '1';
  instance_id: string;
}; // 伴随 Transferable [MessagePort]

type HostToPluginMessage =
  | {
      type: 'INIT';
      slot: 'problem_editor' | 'answer_input' | 'report_viewer';
      mode: 'edit' | 'readonly' | 'review';
      report_mode?: 'augment' | 'replace';
      theme: 'light' | 'dark';
      tokens: Record<string, string>;
      locale: 'zh-CN' | 'en-US';
      payload: unknown; // problem_config / answer_payload / redacted GradeReport + dataset_files_summary
    }
  | {
      type: 'UPDATE_CONTEXT';
      theme?: 'light' | 'dark';
      tokens?: Record<string, string>;
      locale?: 'zh-CN' | 'en-US';
      mode?: 'edit' | 'readonly' | 'review';
      payload?: unknown;
    }
  | { type: 'READ_ARTIFACT_RESULT'; request_id: string; ok: true; total_bytes: number; offset: number; buffer: ArrayBuffer } // Transferable [buffer]
  | { type: 'READ_ARTIFACT_RESULT'; request_id: string; ok: false; code: string; message: string }
  | { type: 'UPLOAD_RESULT'; request_id: string; ok: true; attachment: { name: string; sha256: string; size_bytes: number; kind: 'blob'; media_type: string } }
  | { type: 'UPLOAD_RESULT'; request_id: string; ok: false; code: string; message: string };

type PluginToHostMessage =
  | { type: 'READY'; bridge_protocol_version: '1'; instance_id: string }
  | { type: 'CHANGE'; value: unknown; client_errors?: Array<{ path: string; message: string }> }
  | { type: 'RESIZE'; height: number }
  | { type: 'ERROR'; code: string; message: string }
  | { type: 'READ_ARTIFACT'; request_id: string; artifact_id: string; offset?: number; length?: number }
  | { type: 'PICK_AND_UPLOAD_FILE'; request_id: string; accept?: string; max_bytes?: number }
  | { type: 'UPLOAD_BLOB'; request_id: string; name: string; media_type?: string; buffer: ArrayBuffer };
```

- **两套端到端验证载体**：
  1. **`plugin.oi_coding` 真实 `report_viewer` 槽位（`mode: "augment"`）**：随 `plugin.oi_coding@1.0.0` `Plugin Package` 离线预构建，展示交互题各 `Case Run` 的 `exit_order` / 信号 / 耗时概览，并经 `bridge.readArtifact` 分块拉取 `interactive-*.log` 渲染结构化交互对局时间线（标准编程题无交互日志时优雅收起或展示精简附件预览）。
  2. **全槽位参考测试 `Plugin Package`**：独立测试夹具包，覆盖 `problem_editor`（消费 `dataset_files_summary` + 回传 `CHANGE`）、`answer_input`（调用 `uploadBlob` 回传 `AttachmentRef`）与 `report_viewer`（`needs_wasm: true` 执行最小离线 WASM 模块、触发 `readArtifact` 分块、以及可受控触发的 `5s` 超时与运行时 `ERROR` 降级）。

### 4. 双端 Prometheus `/metrics`、第 5 类红灯与结构化日志配置
- **双端低基数 `/metrics`**：引入 `prometheus/client_golang` 并在 `Panel` 与 `Judge Node` 各自创建独立 `prometheus.Registry`（不注册到全局默认 Registry，便于多实例并行测试），挂载于运维端口 `GET /metrics`：
  - **`Panel` 指标族**：`simulsys_queue_depth{execution_class}`、`simulsys_queue_wait_seconds{execution_class}`（Histogram）、`simulsys_evaluations_total{plugin_id, verdict}`、`simulsys_evaluation_duration_seconds{plugin_id}`（Histogram）、`simulsys_node_credits_available{node_id, execution_class}`、`simulsys_node_credits_used{node_id, execution_class}`、`simulsys_node_online{node_id, state}`、`simulsys_pending_unmatchable_evaluations`、`simulsys_blob_gc_runs_total{outcome}`、`simulsys_db_pool_*`（通过 `pgxpool.Stat()` Collector 实时暴露）。
  - **`Judge Node` 指标族**：`simulsys_sandbox_executions_total{sandbox_profile, outcome}`、`simulsys_sandbox_duration_seconds{sandbox_profile}`（Histogram）、`simulsys_cache_bytes_used`、`simulsys_cache_bytes_free`、`simulsys_cache_hits_total`、`simulsys_cache_misses_total`、`simulsys_plugin_restarts_total{plugin_id, plugin_version}`、`simulsys_plugin_circuit_state{plugin_id, plugin_version}`（0=closed, 1=half_open, 2=open）。
  - **严格低基数不变量**：严禁任何 `submission_id`、`evaluation_id`、`work_unit_id`、`problem_id`、`user_id`、`assessment_id`、`lease_id` 进入指标标签。
- **运维端口鉴权与日志配置**：双端支持 `SIMULSYS_OPS_BEARER_TOKEN`；配置非空时，`GET /metrics` 强制校验 `Authorization: Bearer <token>`（常数时间比对，缺省或错令牌返 `401`），`/healthz` 与 `/readyz` 默认保持免鉴权兼容编排探针；双端支持 `SIMULSYS_LOG_LEVEL`（`debug`/`info`/`warn`/`error`，默认 `info`）与 `SIMULSYS_LOG_FORMAT`（`json` 默认 | `text`）。
- **`OpsStatus` 补齐与第 5 类红灯**：扩展 `GET /api/v1/admin/ops/status` 响应，在保留现有全部字段基础上新增：
  - `queues`：按 `lightweight`、`isolated_single`、`heavy_parallel` 汇报实时内存队列 `depth` 与 `oldest_wait_seconds`；
  - `blob_gc`：汇报 `last_run_at`、`last_outcome`、`consecutive_failures`；
  - `storage_free_bytes` 与 `storage_free_percent`；
  - `red_flags` 补齐 `blob_gc_failing`（连续失败 `≥ 2` 置 `true`，一次成功清零）与 `panel_storage_low_space`（`storage/` 所在分区剩余字节低于 `SIMULSYS_MIN_FREE_STORAGE_BYTES` 默认 `1 GiB` 或占比 `< 10%` 置 `true`），与既有的无匹配滞留 `> 60s`、节点磁盘红线、插件熔断、边车失活/活跃节点失联共同构成 `ADR-0010` 完整 5 类红灯。

### 5. `Docker Compose` 一键交付包与私网 DNS 白名单校验
- **仓库交付形态与非 root 镜像**：
  - 仓库根目录提供 `docker-compose.yml` 与 `.env.example`，实现开箱一条命令拉起；Docker 构建文件与反代模板集中置于部署容器目录，包含 3 个多阶段镜像构建与 1 份 Caddy 模板：
    - `Panel` 镜像：Node/pnpm 阶段构建离线 SPA 与预置 `plugin.oi_coding` 前端资产 → Go 阶段静态编译 `simulsys-panel`（内嵌 SPA）→ 非 root 极简运行时镜像；
    - `Judge Node` 镜像：Go 阶段静态编译 `simulsys-node` 与 `simulsys-plugin-oi-coding` → 非 root 运行时镜像，按标准目录结构预装 `plugin.oi_coding@1.0.0`（含 `manifest.json`、`runtime.json` 与 `web/`）；
    - `go-judge` 边车镜像：由既有 CI 边车镜像演进为正式 Tier 1 边车镜像，预装 `gcc`、`g++`、`python3`，强制 `-no-fallback`、`cgroupns: private` 与最小沙箱能力集，**严禁挂载宿主机 `docker.sock` 与 `--cgroupns=host`**；
    - 可选 TLS Profile（`--profile tls`）：Caddy 服务接管 `:80/:443` 自动 HTTPS 并反代至 `panel:2077`（默认不启用时 `:2077` 直出宿主机，兼容校园既有 Nginx/Traefik）。
- **私有网络与 DNS 私网白名单校验**：
  - `docker-compose.yml` 定义独立私有桥接子网（默认 `172.30.0.0/24`），`:2078` 控制面端口默认不映射至宿主机外部接口；
  - 节点配置补齐 `SIMULSYS_ALLOWED_INSECURE_PRIVATE_CIDRS` 环境变量解析，并扩展传输安全校验：当且仅当 `local_insecure_transport=true` 且配置了非空私有 CIDR 白名单时，若 `PanelAddr` 主机部分为服务域名（如 `panel:2078`），通过可注入 DNS 解析函数解析全部 IP 并**硬性要求解析结果非空且每一个 IP 均为私有地址并落入显式白名单 CIDR**，任一地址越界或解析失败一律拒绝启动。
- **零拷贝共享卷、双基址与日志限额**：
  - `panel` 与 `judge-node` 共享 `storage` 与 `plugins` 卷（`judge-node` 对 `storage/blobs/` 与 `storage/datasets/` 强制 `:ro` 只读挂载、对 `storage/staging/` 读写挂载）；配置 `INTERNAL_DATA_BASE_URL=http://panel:2077` 避免内网回环 Hairpin NAT；
  - 首启经环境变量幂等创建首个 `Admin`、经 `SIMULSYS_BOOTSTRAP_PLUGINS_DIR` 幂等注册内置题型与 `plugin.oi_coding`（含前端资产）、经共享单次引导令牌完成本地 `Judge Node` 注册落盘持久化 `Node Credential`；
  - 所有服务显式配置 `json-file` 日志驱动 `max-size` / `max-file` 轮转上限及基于 `/healthz` / `/readyz` 的 `healthcheck`。

---

## Testing Decisions

### 1. 好测试的原则
- **只测外部行为，不测内部实现细节**：断言严格聚焦 HTTP/SSE 响应、可见性裁剪结果、真实浏览器的 DOM/安全边界（`Origin: null`、CSP 拦截、`MessageChannel` 帧与降级 UI）、OpenMetrics 文本输出及容器黑盒端到端评判结果；严禁断言 React 私有组件内部状态、Go 私有字段或内部 SQL 语句。
- **不 mock 核心持久化、协议与浏览器安全引擎**：后端集成测试运行在真实 PostgreSQL 16+、真实 `LocalFS` `BlobStore` 与真实 gRPC 双向流之上；浏览器安全隔离测试必须在真实 Chromium 中验证 Opaque Origin 与 `connect-src 'none'`，绝不以 JSDOM 替代真实浏览器安全模型。
- **跨平台确定性与分层 CI**：常规 Go 集成测试与 Vitest 单元测试在 Windows 与 Linux 均可快速全绿；真实 Chromium Playwright E2E 与真实 `docker compose` 一键包冒烟在 Linux CI 必跑且本地可执行。

### 2. 测试接缝（已确认，共 3 条最高层接缝）
1. **后端 HTTP / SSE / 静态资产 / 可观测性接缝（复用既有最高层接缝）：`PanelHarness` + `NodeHarness`**
   - 直接复用 Slice 1–3 已有的真实 `Panel`（真实 PostgreSQL 16+ 隔离库 + 虚拟 `Clock` + 三端口）与真实 `Judge Node`（双向流 gRPC + 外置 `plugin.oi_coding` 子进程 + 进程内 `fakegojudge`）。
   - 仅保留两处极小 OS 边界注入点（延续既有节点运维 `FreeDiskFn` 惯例）：`Panel` 侧 `FreeDiskFn`（确定性验证第 5 类存储水位红灯）与节点配置侧 `LookupIPFn`（确定性验证 Compose 私有域名 DNS 全量白名单校验）。
2. **浏览器全链路与沙箱隔离接缝（唯一新增浏览器最高层接缝）：Playwright 真实 Chromium 直连真实 `simulsys-panel`（内嵌编译后 SPA）+ 真实 `simulsys-node`**
   - 不 mock 后端 JSON，直接以 Playwright 驱动真实浏览器对接真实运行的 `Panel + Judge Node`，端到端验证全角色主流程、Variant A 布局与交互、纯单语切换及真实浏览器引擎下的沙箱安全边界与 `5s` 超时降级。
   - 配套轻量 **Vitest** 仅覆盖纯前端离线单元契约（Bridge SDK 协议编解码与配额护栏、6 类内置 Widget 的 `ui_schema` 渲染与独立 JSON Schema 二次校验、双语字典键值完整性）。
3. **容器一键包交付接缝（Linux CI 黑盒冒烟）：真实 `docker compose up -d` 外部 HTTP 接缝**
   - 在 Linux CI 真实构建三个生产镜像并执行 `docker compose up -d`，仅经外部 HTTP 与运维端口黑盒验证一键首启、探针与 `/metrics`、客观题与真实 `go-judge` C++/Python OI 编程题端到端评出 `Accepted`。

### 3. 核心可测验收矩阵（按模块/行为）
- **后端新增 API 与 SSE 可见性裁剪**：
  - `GET /api/v1/auth/config` 准确反映自注册开关；
  - `GET /api/v1/plugins/{id}/ui-descriptor?version=1.0.0` 允许 `Student` 读取、按 `^1.0.0` 解析至已启用最高 `1.2.0`、不泄露管理字段；
  - `GET /api/v1/problems/{id}/dataset/summary` 对 `Problem Maintainer`/`Admin` 返回规范清单且不写原始数据包下载审计，对非维护者 `Assessment Grader` 与 `Student` 返回 `403`；
  - `GET /api/v1/assessments` 与 `GET /api/v1/submissions` 严格按角色与权限过滤分页，驱动待评队列与故障排障列表；
  - `GET /api/v1/evaluations/{id}/events` 实时推送状态跃迁与内存 `live_progress` 并在终态关闭；活动进行中 `during_assessment = none` 时 SSE 严禁泄露日志、测点或 `Verdict`；无权用户返回 `403`；
  - `GET /api/v1/admin/evaluations/{id}/work-units` 仅 `Admin` 可访问并返回完整尝试时间线、脱敏 `DiagnosticSummary` 及溢出附件引用，非 `Admin` 返回 `403`。
- **`Plugin Package` 导入、`/plugin-assets/` 托管与安全边界**：
  - `.tar.gz`/`.zip` 上传校验拦截路径穿越、绝对路径、符号链接、超 `32 MiB`、超 `500` 文件与缺失 `ui_slots.*.entry`；存在 `runtime.json` 时自动忽略不入库；
  - `SIMULSYS_BOOTSTRAP_PLUGINS_DIR` 重复重启幂等不报错；卸载未引用插件版本后释放 `blob_references` 并可被 GC 回收；
  - `/plugin-assets/{id}/{ver}/{path}` 返回 `Access-Control-Allow-Origin: *`（无 `Access-Control-Allow-Credentials`）、不可变缓存、`nosniff`、正确 JS/WASM MIME，以及精确版本前缀 CSP（含 `connect-src 'none'`、`form-action 'none'`、`frame-ancestors 'self'`，按 `needs_wasm` 决定是否追加 `'wasm-unsafe-eval'`）；
  - 未知 `/api/*`、`/data/*`、`/plugin-assets/*` 路径严格返 `404`（不回退 SPA `index.html`），前端业务路由正常回退 `index.html`。
- **可观测性与 5 类红灯**：
  - `Panel` 与 `Judge Node` `/metrics` 输出合法 Prometheus OpenMetrics 文本，遍历所有输出指标标签断言绝不含 `submission_id`/`evaluation_id`/`work_unit_id`/`problem_id`/`user_id`/`assessment_id`/`lease_id`；
  - 配置 `SIMULSYS_OPS_BEARER_TOKEN` 时无令牌或错令牌访问 `/metrics` 返 `401`，正确令牌返 `200`，同时 `/healthz` 与 `/readyz` 保持 `200`；
  - `GET /api/v1/admin/ops/status` 准确汇报三类 `Execution Class` 队列深度与最老等待时长，并在模拟连续 2 次 GC 失败或 `FreeDiskFn` 跌破阈值时准确点亮第 5 类红灯（恢复后自动熄灭）。
- **前端单元测试（Vitest）与真实浏览器 E2E（Playwright）**：
  - Vitest：6 类内置 Widget 针对 3 个现役题型 `ui_schema`（含 `split` 与 `inline_sheet`）正确渲染；提交前客户端 JSON Schema 二次校验拦错；Bridge SDK 配额护栏（`> 4 MiB` 块拒绝、并发 `> 4` 拒绝、累计 `> 64 MiB` 拒绝、`RESIZE` 钳制 `[80, 4000]`）；`zh-CN`/`en-US` 字典键 100% 对齐无缺失；
  - Playwright（真实 Chromium + 真实 `Panel` + 真实 `Judge Node`）：
    - 完整走通 `Admin` 首启登录 → 创建 `Instructor`/`Student` → `Instructor` 发布客观题/简答题/OI 编程题并建活动 → `Student` 在三子页完成作答、观察 SSE 实时进度与报告 → `Assessment Grader` 在三栏工作台提交 Rubric `Review Record` → `Admin` 查看运维页 5 类红灯与 `SystemError` 排障时间线；
    - **真实沙箱安全实测**：验证自定义 `Plugin UI Slot` 运行于 `Origin: null`、访问 `window.parent.document` 与 `document.cookie` 抛异常/为空、内部 `fetch('/api/v1/auth/me')` 与外部请求均被 `connect-src 'none'` 拦截、离线 ES Module 与 `needs_wasm: true` WASM 模块正常执行；
    - **真实 Bridge 交互与降级实测**：验证 `plugin.oi_coding` `report_viewer` 经 `MessageChannel` Range 零拷贝读取 `interactive-*.log` 并渲染交互时间线；切换 Light/Dark 主题与 `zh-CN`/`en-US` 语言零重载同步至 `iframe`；参考测试槽位触发 `5s` 超时或 `ERROR` 后自动卸载并确定性降级，且可点击“切换基础视图”与“重试加载”恢复。
- **`Docker Compose` 一键包与私网校验**：
  - 节点配置单元测试（注入 `LookupIPFn`）：`local_insecure_transport=true` + 私网 CIDR 白名单下，全私网解析 IP 的域名放行，含任意公网或未白名单私网 IP 的域名硬拒绝；
  - Linux CI 真实 `docker compose up -d` 黑盒冒烟：等待 `panel`/`judge-node`/`go-judge` 就绪，检查 `/healthz`/`/readyz`/`/metrics`，自动使用引导 `Admin` 登录，验证内置与 `plugin.oi_coding` 已预注册且本地 `Judge Node` 在线，创建并提交客观题与真实 C++/Python 3 OI 编程题均获 `Accepted`。

### 4. 先例（Prior Art）
- 本仓库 Slice 1–3 已沉淀完备的测试底座：`PanelHarness`、`NodeHarness`、`FaultNode`、进程内 `fakegojudge`、以及架构边界守卫测试。
- 已确认的 Variant A 交互原型（`.scratch/slice-4-web-spa-observability-compose/prototype-slice4-ui.html`）直接作为本规格前端信息架构、三子页布局、纯单语体验与沙箱 `MessageChannel` 交互的行为先例。

---

## Out of Scope

以下内容明确排除在本次 Slice 4 实现规格之外，留待 Slice 5 或后续迭代：

- **Slice 5（Tier 2 重型工具链与多机集群）**：`S3` 兼容 `BlobStore` 与 Pre-signed URL 直传、远端 `Judge Node` 多 GB 磁盘 CAS 与双水位异步 LRU 淘汰、`PrefetchDataset` 预热执行、裸机 `systemd` 单元模板与 cgroup v2 slice 配置、Rootless Podman/`crun` + OverlayFS 防锁缓存、Verilog/Chisel 仿真题插件与 FST/VCD 波形 `report_viewer` 槽位。
- **重型监控与链路追踪栈**：不在一键包中捆绑部署 Prometheus Server、Grafana、Loki 或 OpenTelemetry Collector（仅暴露标准 `/metrics` 与结构化 `slog` 供有需要者按需接入）。
- **外部身份源与教务集成**：OIDC/OAuth2 登录对接、校园 CAS/SAML、多租户 SaaS、重型院系/班级教务树。
- **监考、查重与竞赛赛制**：在线防作弊切屏监控、代码查重、双评仲裁流水线、AI 主观题自动批改、ACM/IOI 实时榜单与滚榜引擎。

---

## Further Notes

- **原型文件生命周期**：`.scratch/slice-4-web-spa-observability-compose/prototype-slice4-ui.html` 仅为设计验证期一次性交互原型，供拆票与前端实现参考其确认的 Variant A 视觉与交互结论，不纳入生产构建产物。
- **跨平台本地开发与 CI 协同**：保留 `go:embed` 无阻断占位回退，确保纯后端修改在未安装 Node/pnpm 的环境下仍可执行 `go test ./...`；前端与完整发布构建使用 `pnpm` workspace 统一锁定版本与类型检查，CI 分别运行 Go 集成测试、Vitest、Playwright 真实浏览器 E2E 与 Linux `docker compose` 一键包冒烟。
- **领域文档零冲突**：本规格全部术语严格对齐 `GLOSSARY.md`，全部架构决策严格遵循 `ADR-0001` ～ `ADR-0010`，无需新增词汇表条目或新立 ADR。

## Comments

- **2026-12-08**: All 9 Slice 4 tickets (`01`–`09`) implemented and merged on integration branch `slice-4-web-spa-observability-compose`, followed by two-axis Standards + Spec code review and fixes (`c97f8e5`). Verified end-to-end with `pnpm -r build`, `pnpm -r typecheck`, `pnpm -r test` (64/64 Vitest), `pnpm --filter @simulsys/e2e test:e2e` (2/2 real Chromium specs), `bash ./scripts/compose-smoke.sh`, and `.\scripts\check.ps1 -ProtoCheck`.
