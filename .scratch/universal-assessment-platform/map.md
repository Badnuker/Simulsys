# Universal Assessment Platform — 架构与协议寻路地图

## Destination

产出一份可直接拆票进入编码实现的**通用测评平台架构与核心协议规格说明书（Spec）**，完整覆盖核心领域模型、`Panel` 与 `Judge Node` 结构化通信协议、`Problem Plugin` 扩展契约（含多线程/多节点并行抽象）、Linux 沙箱隔离方案、测试数据分发策略，以及代表性题型（客观题、主观简答、OI 编程/交互题、Verilog/Chisel）的端到端落地方案。

## Notes

- **定位与规模**：自托管优先，面向课程作业、实验课与社团/校内比赛；支持单机一键部署（`Panel` 与本地 `Judge Node` 同机）及横向挂载多台异构 `Judge Node`（百到千级并发）。
- **已确认的架构约束**：
  - 所有题型（含轻量客观题）统一通过结构化协议下发至 `Judge Node` 执行，保持调度、日志、重测与插件模型一致。
  - 评测状态机原生支持“自动评测 →（可选）挂起等待人工评阅 → 人工打分完成”，用于承载简答题等主观题。
  - 交互题特指 **OI 交互题**（提交后由 `Judge Node` 在本地沙箱中自主完成用户程序与交互器通信或 grader 链接，不涉及人类实时交互）。
  - `Judge Node` 目标运行环境为 **Linux**；架构原生支持异构节点能力声明与路由，以及多节点间测试数据同步与缓存。
  - `Problem Plugin` 由平台管理员审核安装（受信任代码/容器）；前端优先由插件声明结构化 Schema 驱动渲染，并保留自定义 UI 扩展点。
- **领域术语**：每次会话开始前须阅读 [GLOSSARY.md](../../GLOSSARY.md) 与 `docs/adr/`，严格遵循已定术语（`Panel`、`Judge Node`、`Assessment`、`Problem Plugin`），新术语落定即同步更新。
- **推荐技能**：`grilling`、`domain-modeling`、`codebase-design`、`research`、`prototype`。
- **本地追踪约定**：当前仓库尚未配置远程 Git，调研产出保存在 `.scratch/universal-assessment-platform/research/` 并由对应票据链接引用。

## Decisions so far

<!-- the index: one line per closed ticket, enough to judge relevance, then zoom the link for the detail the ticket holds -->

- [Linux 沙箱隔离与 OI 交互题/重型工具链运行方案调研](./issues/01-research-linux-sandbox-and-interactive-judging.md): `Judge Node` 沙箱建议采用双引擎分层：高频精准计量与 OI 交互题首选 `criyle/go-judge`（cgroup v2 + 原生 `pipeMapping`/`exitOrder`），Verilator/Chisel 等重型 HDL 工具链采用 OCI 容器（优先 `crun` + `--network=none` + 物理内存限额禁用紧绷 `RLIMIT_AS` + OverlayFS 离线缓存与预装 `CHISEL_FIRTOOL_PATH`）。
- [跨语言插件架构与结构化通信方案调研](./issues/02-research-plugin-ipc-and-runtime-models.md): 推荐以**进程外常驻 gRPC + Protobuf（Linux UDS）**配合 `Judge Node` Host Sandbox Broker 作为主插件架构（多语言覆盖、原生流式/取消与崩溃隔离）；WASM 暂受限于 WASI 0.2 异步/子进程约束，OCI 仅作可选工具链 Rootfs 或分发格式而非强制插件运行时。
- [主流测评平台协议与分布式架构调研](./issues/03-research-existing-judge-and-assessment-architectures.md): 综合 PrairieLearn/DMOJ/HydroOJ/DOMjudge/CMS 与 EDA 评测实践，推荐双向长连接上按需拉取（Credit/Pull-over-Stream）+ 能力标签 + Lease 幂等、声明式阶段 DAG（单次 Build 产出不可变 CAS 构件 → 跨节点并行 Fan-out → 聚合），以及 Schema 驱动与统一 `GradeReport` 契约。
- [核心领域模型与评测生命周期设计](./issues/04-core-domain-model-and-evaluation-lifecycle.md): 确立 `Problem`/`Problem Revision`、统一 `Assessment`（含 `Assessment Item`/`Assessment Attempt` 及时间/配额/双阶段可见性策略）、`Submission` 1:N `Evaluation`、执行层（`Stage`/`Case Run`）与评分层（`Score Item`）解耦、11 态正交 `Verdict` 与 `Grade Report`，以及 6 态 `Evaluation` 状态机（`Pending`→`Running`→`AwaitingReview`/`Completed`/`Failed`/`Canceled`）与不可变 `Review Record` 审计链（详见 [ADR-0001](../../docs/adr/0001-core-domain-model-and-evaluation-lifecycle.md)）。
- [核心技术栈与 Problem Plugin 运行形态决策](./issues/05-tech-stack-and-plugin-execution-model.md): 确定 `Panel` 与 `Judge Node` 全 Go 后端 + TypeScript SPA 前端；外置插件走进程外常驻 gRPC+Protobuf over UDS（首期官方 Go/Python SDK）+ Host Sandbox Broker，内置极简题型同契约静态内置；`Panel` 仅持静态 `Plugin Manifest` 永不执行插件代码，通过统一 `Plugin Package` 双端显式安装、`^major.minor` 兼容与 `(plugin_id, major)` 并存、`Pending` 宽容等待超时兜底，以及常驻进程监督/熔断/双端不变量强校验与沙箱孤儿原子回收隔离故障（详见 [ADR-0002](../../docs/adr/0002-tech-stack-and-plugin-execution-model.md)）。
- [Panel 与 Judge Node 结构化通信协议及调度架构设计](./issues/06-panel-node-protocol-and-scheduling.md): 确立 `Judge Node` 主动建连的 gRPC 双向流 + Credit/Pull-over-Stream（单机与多机严格同契约）、基于 `Work Unit` 的 `single_shot` 与 `staged_dag` 双通道编排、三级 `Execution Class` 隔离池（`lightweight`/`isolated_single`/`heavy_parallel`）、硬约束过滤 + 软亲和无缝溢出 + `Draining` + 四级公平优先级队列、流级批量 Lease 心跳与 `lease_id` Fencing 握手对账、双层取消/早停，以及控制面轻量进度流与 `ArtifactRef` 解耦边界（详见 [ADR-0003](../../docs/adr/0003-panel-node-protocol-and-dag-scheduling.md)）。
- [Linux 沙箱隔离分层与执行原语设计](./issues/07-sandbox-isolation-and-toolchain-runtime.md): 确立 Tier 0（插件内无代码沙箱）/ Tier 1（独立边车 `go-judge`）/ Tier 2（按需 OCI+`crun`）三层隔离与抽象 `Sandbox Profile` 解耦；`Host Sandbox Broker` 仅暴露 `RunProcess`（可选受限流式输出）与 `RunProcessGroup`（`clock_limit`+`EOF` 宽限期+`cgroup.kill`+`exit_order` 原始事实）配合 `FileHandle` 复用；统一以 cgroup v2 `memory.max`/`memory.peak`（禁用默认紧绷 `RLIMIT_AS`、Linux ≥5.19 与 `-no-fallback`）、独占核/预算环境变量注入、版本化离线 `Toolchain Image` + OverlayFS 防锁缓存、磁盘配额与 `ArtifactRef` 产物回收，以及两档最小权限与统一零信任沙箱基线（详见 [ADR-0004](../../docs/adr/0004-tiered-sandbox-isolation-and-execution-primitives.md)）。
- [Problem Plugin 接口契约与多线程/多节点并行抽象](./issues/08-plugin-sdk-and-parallelism-contract.md): 确立声明式 `Plugin Manifest`（三份 JSON Schema Draft 2020-12、`base_capabilities`、`ui_slots`）与发布期 `ValidateProblem`；定义无状态幂等 6 方法 Unary gRPC 契约（`GetManifest`/`ValidateProblem`/`EvaluateSingleShot` 与 `Plan`/`ExecuteUnit`/`Aggregate`）；以单次静态展开的 `Execution Plan`（`Stage` 级 DAG 依赖/门控 + 显式 `Stage Unit` 1:1 映射 `Work Unit` + 隐式终结 `Aggregate`）配合**单一并发源原则**统一单机多核与跨节点并行；经统一 `HostService`（`task_token` 绑定）托管沙箱、进度/流式日志桥接与命名产物插槽物化；确立预填 `Grade Report` 草案挂起人工评阅、四层失败语义（区分 `PROBLEM_CONFIG_INVALID` 防误熔断）与官方 Go/Python SDK 杠杆及 `FakeHostService` 离线单测替身（详见 [ADR-0005](../../docs/adr/0005-plugin-interface-contract-and-parallelism-model.md)）。
- [测试数据与构建产物的多节点分发与缓存策略](./issues/09-test-data-and-artifact-distribution.md): 确立 `LocalFS`/`S3` 统一 `BlobStore` 与独立 HTTP/HTTPS 数据面（`S3` 默认短时 Pre-signed URL 直传 + 代理回退）；题目数据包采用文件级 CAS + 不可变 `Dataset Manifest`（支持缺失列表批量流式 `tar.zst` 拉取与可选定向 `PrefetchDataset`）；跨阶段 `ArtifactRef` 支持 `blob`/`dir_archive` 双态并 Eager 入库秒传；远端节点采用同文件系统缓存、`singleflight` 去重、内存 Pin 引用计数、双水位 LRU 与磁盘红线 Credit 置 `0` 背压；单机零拷贝由 `Panel` 预装配只读 `datasets/` 供节点 `:ro` 挂载（避开 Linux `EXDEV` 与 `fs.protected_hardlinks`）配合同卷 `staging/` 原子入库；中央存储采用分类保留策略 + `1 小时` 宽限期 Mark-and-Sweep GC 及端到端 SHA-256/防穿越/可见性鉴权网关（详见 [ADR-0006](../../docs/adr/0006-cas-data-distribution-and-single-node-zero-copy.md)）。
- [基础认证与最小角色权限边界](./issues/11-auth-and-minimal-rbac-boundaries.md): 确立本地 `Argon2id` 认证（批量导入 + 可配自注册 + `user_identities` 预留标准 OIDC）与三类主体凭证物理隔离（服务端可撤销不透明 Cookie 会话、`Enrollment Token`→`Node Credential`+可选 mTLS、个人 API Token）；采用无教务组织树的两层最小 RBAC（全局 `Admin`/`Instructor`/`Student` + 资源级 `Problem Maintainer`/`Assessment Manager`/`Assessment Grader`）及 `Problem`（默认 `private`/`public`）与 `Assessment`（`public`/`invite_code`/`roster_only`）准入模型；落定基础设施运维、跨作者安全引用、`Review Record`（含 `Assessment Grader` 防自评与迟交豁免隔离）、单条/批量/强制 `Rejudge`、服务端双阶段可见性/`ArtifactRef` 裁切及高危操作不可变 `Audit Log` 授权边界（详见 [ADR-0007](../../docs/adr/0007-minimal-auth-principal-isolation-and-two-tier-rbac.md)）。
- [前端自定义插件 UI 加载与安全隔离方案](./issues/13-frontend-plugin-ui-loading-and-isolation.md): 确立双轨前端架构（6 类宿主原生内置 Widget + `ui_schema` 覆盖常规题型，外置自定义 `Plugin UI Slot` 一律走禁用 `allow-same-origin` 的受限沙箱 `iframe`）；静态资产要求离线自包含并经 `/plugin-assets/<plugin_id>/<plugin_version>/` 配合 `Access-Control-Allow-Origin: *` 与精确版本前缀 `connect-src 'none'` CSP 托管（`(plugin_id, major)` 并存、`^major.minor` 解析）；确立点对点 `MessageChannel` 零框架 Bridge SDK（宿主代理 Range 分块 `Transferable ArrayBuffer` 读取 `ArtifactRef`、代理附件上传、`problem_editor` 仅收只读数据包摘要）、宿主独占提交与 `Review Record` 评阅外壳、`problem_config_schema` 默认拒绝 `x-student-visible` 裁剪、`report_viewer` 默认 `augment` 模式及 `5s` 超时确定性按槽位降级与双层 JSON Schema 校验（详见 [ADR-0008](../../docs/adr/0008-sandboxed-plugin-ui-slots-and-host-proxied-bridge.md)）。
- [持久化与存储引擎选型](./issues/14-persistence-and-storage-engine-selection.md): 确立统一 **PostgreSQL（16+）** 与首期**零 Redis**（全平台持久状态收敛至 PostgreSQL + `BlobStore`，`Panel` 启动独占会话级 PG Advisory Lock 防双活脑裂，`pgx/v5`+`sqlc`、内嵌前向 SQL 迁移与原生 `UUIDv7` 主键）；通过状态跃迁写库 + 内存态 5s 租约续约 + 重启 30s 对账宽限窗消除心跳写放大；采用窄表 `evaluations` + 调度粒度 `work_units` + 1:1 `evaluation_reports`（`JSONB` `4MB` 硬上限）、独立 `blob_objects`/`blob_references` 索引驱动零 `JSONB` 扫描 Mark-and-Sweep GC 与大附件墓碑裁剪、`rejudge_batches` 游标分批异步建单 + 同事务 `submissions`/`assessment_item_scores` 生效得分投影、会话 15 分钟滑动更新防抖、`audit_logs` 只追加及终态 `work_units` 可配 90 天清理（详见 [ADR-0009](../../docs/adr/0009-postgresql-only-zero-redis-and-write-amplification-guards.md)）。
- [单机一键部署形态与平台可观测性方案](./issues/12-single-node-deployment-and-observability.md): 确立双静态二进制（`simulsys-panel`/`simulsys-node`）与双轨官方交付（`Docker Compose` 一键 Tier 0/1 档禁用 `--cgroupns=host`/`docker.sock` + 裸机 `systemd` 高精度独占核/Tier 2 生产档）；单机走同协议本地传输保留完整 `Node Credential` 鉴权 + 幂等首启引导 + `storage/`/`plugins/` 共享目录，三面端口隔离（Web/API/Data `:2077`、节点 gRPC `:2078`、本机运维 `127.0.0.1:2079`/`2080`）+ 可选 Caddy TLS Profile 与双基址配置；锁后自动迁移、`SIGTERM` 30s 对账/60s 排空与 PG+`blobs/` 最小双真源备份（`datasets/` 可重建）；独立运维端口暴露 `/healthz`/`/readyz`/低基数 Prometheus `/metrics` + 5s 心跳纯内存遥测驱动 `Panel` 内置运维页与 5 类红灯；`slog` JSON 写 `stdout`（委托容器/`journald` 轮转 + 插件 stderr 截断限流脱敏）与 PG `audit_logs` 分离，失败 `Work Unit` 落盘 `≤ 16KB` `DiagnosticSummary`（90 天清理，溢出 `ArtifactRef` 14 天 TTL）并按 `Student`/`Problem Maintainer & Assessment Manager`/`Admin` 三级服务端裁切（详见 [ADR-0010](../../docs/adr/0010-single-node-deployment-and-lightweight-observability.md)）。
- [代表性题型端到端协议走查与架构 Spec 收敛](./issues/10-representative-plugins-end-to-end-walkthrough.md): 构建四类代表性题型（客观题、主观简答、OI 编程/交互题、Verilog/Chisel）及容错边界单文件离线走查原型（[prototype-end-to-end-walkthrough.html](./prototype-end-to-end-walkthrough.html)），收口 6 项跨模块契约细节（`ValidateProblem` 独立非评测请求、`Aggregate` 按描述符传 `ArtifactRef` 零大文件下载、`Review Record` Rubric 结构化回填与不可变报告叠加、首期按提交编译交互器/SPJ、Compose Tier 0/1 口径统一以 ADR-0010 为准、按上下文拆分 `problem_config` 与原始数据包权限），并完成跨模型复核产出最终架构与核心协议规格说明书（[spec.md](./spec.md)）。

## Not yet specified

- **复杂竞赛赛制与榜单机制**：如 ACM 罚时、封榜/滚榜、IOI 赛制进阶反馈规则、复杂 Subtask 跨组依赖计分组合与实时榜单计算（基础 `best_score`/`latest_submission` 与通用 `Score Item` 已在核心领域模型落定，进阶竞赛机制视需要再展开立票）。

## Out of scope

- **多租户公有云 SaaS 能力**：多租户强隔离、计费、配额商业化与跨集群运营。
- **重型教务管理系统**：选课排课、学籍管理、成绩单教务对接与校园 SSO 深度集成。
- **在线监考与防作弊体系**：切屏监测、摄像头监考、锁屏客户端、代码查重系统。
- **复杂多人协作人工阅卷工作流**：双评仲裁、流水线派单、大规模质检后台（仅在核心状态机保留“挂起待人工评阅 → 人工打分”最小闭环）。
- **AI 自动批改主观题**：大模型评分引擎与提示词管理（未来可作为普通 `Problem Plugin` 接入，不在平台核心规格内）。
- **生产业务代码实现**：本张地图止步于可直接拆票实现的架构与协议 Spec，不在此阶段编写生产代码。
