# Universal Assessment Platform — 架构与核心协议规格说明书（Spec）

> **版本**：v1.0（Architecture & Protocol Freeze）  
> **适用范围**：可直接拆票进入编码实现的控制面（`Panel`）、执行面（`Judge Node`）、`Problem Plugin` SDK/契约、沙箱代理、数据面、前端 SPA 桥接、持久化与部署规格。  
> **权威词汇表**：[GLOSSARY.md](../../GLOSSARY.md)  
> **架构决策记录**：[ADR-0001](../../docs/adr/0001-core-domain-model-and-evaluation-lifecycle.md) ～ [ADR-0010](../../docs/adr/0010-single-node-deployment-and-lightweight-observability.md)  
> **端到端走查原型**：[prototype-end-to-end-walkthrough.html](./prototype-end-to-end-walkthrough.html)

---

## 1. 定位、约束与范围边界

### 1.1 系统定位与规模目标
- **自托管优先**：面向高校课程作业、实验课、社团训练与校内比赛。
- **双部署形态同构**：支持单机一键部署（`Panel` 与本地 `Judge Node` 同机运行）及横向挂载多台异构 `Judge Node`（百节点、千级并发 `Work Unit`）。
- **核心技术栈**（[ADR-0002](../../docs/adr/0002-tech-stack-and-plugin-execution-model.md)、[ADR-0009](../../docs/adr/0009-postgresql-only-zero-redis-and-write-amplification-guards.md)）：
  - `Panel` 后端 & `Judge Node`：**Go**（输出 `simulsys-panel` 与 `simulsys-node` 两个静态二进制）。
  - Web 前端：**TypeScript SPA**（内嵌于 `simulsys-panel` 静态资产）。
  - 持久化存储：**PostgreSQL 16+**（`pgx/v5` + `sqlc` + `go:embed` 前向迁移）+ 可插拔 `BlobStore`（`LocalFS` / `S3`），**首期零 Redis**。
  - `Judge Node` 目标宿主环境：**Linux（推荐内核 ≥ 5.19，启用 cgroup v2）**。

### 1.2 硬架构不变量
1. **全题型统一走 `Judge Node`**：所有题型（含客观题、主观简答预检）统一经结构化协议下发至 `Judge Node` 执行，保持调度、日志、`Rejudge` 与插件模型完全一致。
2. **`Panel` 永不执行插件后端代码**：`Panel` 仅持有静态 `Plugin Manifest` 与前端静态资产，利用通用 JSON Schema 引擎校验与渲染；任何需执行插件代码的动态校验（`ValidateProblem`）均路由至 `Judge Node`。
3. **单机与多机严格同契约**：单机部署复用同一套 `Panel ↔ Judge Node` gRPC Protobuf 契约与 `Node Credential` 鉴权，严禁设立进程内直调旁路或单机免鉴权后门。
4. **单一并发源原则**：跨用例、跨阶段的单机多核与多节点并发统一通过 `Execution Plan` 拆分多个 `Stage Unit` 交由 `Panel` 调度，禁止插件在单次 `ExecuteUnit` 内自建多线程并发起多个独立沙箱。

### 1.3 明确排除范围（Out of Scope）
- 多租户公有云 SaaS（租户强隔离、计费、商业化配额）；
- 重型教务管理系统（院系/选课/排课/学籍树、校园 CAS/SAML 深度集成）；
- 在线监考与防作弊（切屏监控、摄像头、锁屏客户端、代码查重）；
- 复杂多人协作阅卷流水线（双评仲裁、派单池、质检后台）；
- AI 大模型自动批改主观题（未来可作为普通 `Problem Plugin` 接入）；
- 复杂竞赛赛制与实时榜单引擎（ACM 罚时、封榜/滚榜、IOI 进阶反馈策略，留作后续独立寻路）。

---

## 2. 系统总体架构与信任边界

```mermaid
flowchart LR
    Browser["Web Browser (TS SPA + Sandboxed Plugin UI Slot iframe)"]
    subgraph PanelHost["Panel (simulsys-panel, 单活 PG Advisory Lock)"]
        HTTP["Web / REST / SSE / Data Plane (:2077)"]
        GRPC["Node Control Stream gRPC (:2078)"]
        OPS_P["Ops /healthz /readyz /metrics (127.0.0.1:2079)"]
        SCHED["In-Memory Fair Scheduler & DAG Engine"]
    end
    PG[("PostgreSQL 16+")]
    BLOB[("BlobStore: LocalFS / S3")]

    subgraph NodeHost["Judge Node (simulsys-node, 非特权)"]
        AGENT["Stream Client / CAS Cache / Credit Pool"]
        SUP["Plugin Supervisor (gRPC over UDS)"]
        BROKER["Host Sandbox Broker (HostService UDS)"]
        OPS_N["Ops /healthz /readyz /metrics (127.0.0.1:2080)"]
    end
    PLUG["Problem Plugin (常驻外置进程 / 静态内置)"]
    T1["Tier 1: go-judge 独立边车 (cgroup v2)"]
    T2["Tier 2: OCI crun / Rootless Podman (按需)"]

    Browser -->|"HTTPS + HttpOnly Cookie / PAT"| HTTP
    HTTP <--> PG
    HTTP <--> BLOB
    SCHED <--> PG
    GRPC <--> SCHED
    AGENT <-->|"双向 gRPC Stream + Node Credential (+mTLS)"| GRPC
    AGENT <-->|"HTTP/HTTPS Data Plane / S3 Pre-signed / 单机 :ro"| BLOB
    AGENT <--> SUP
    SUP <-->|"gRPC over UDS"| PLUG
    PLUG -->|"HostService (task_token)"| BROKER
    BROKER -->|"UDS"| T1
    BROKER -->|"OCI CLI/Socket"| T2
```

### 2.1 三面端口与网络边界
| 监听面 | 默认地址 | 承载流量 | 访问建议 |
| :--- | :--- | :--- | :--- |
| `Panel` 业务与数据面 | `:2077` | Web SPA、REST/SSE、`/plugin-assets/`、`/data/v1/` | 对外经反代或可选 Caddy `--profile tls` 暴露 HTTPS |
| `Panel` 节点控制面 | `:2078` | `Judge Node` 注册（`Enroll`）与 gRPC 双向流（HTTP/2） | 仅对内网/校园节点网段放行；跨主机连接（含 `Enroll`）强制 TLS（可选 mTLS）；仅单机同机 UDS / `127.0.0.1` / Compose 内部私有网络（不暴露至宿主机公网/局域网接口）允许显式开启 `local_insecure_transport`，且始终强制 `Enrollment Token` / `Node Credential` 完整鉴权 |
| `Panel` / `Judge Node` 运维面 | `127.0.0.1:2079` / `127.0.0.1:2080` | `/healthz`、`/readyz`、Prometheus `/metrics` | 仅本机回环或受内网/Bearer Token 保护 |

### 2.2 双端显式审核安装（`Plugin Package`）
- 单个 `Problem Plugin` 以统一 **`Plugin Package`** 交付（标准目录/归档，兼容 OCI Artifact），包含不可变 `Plugin Manifest`、可选离线自包含前端静态资产与执行器定义。
- 管理员在 `Panel` 导入注册 `Plugin Manifest` 与前端资产，并在目标 `Judge Node` 插件目录显式安装启用（单机部署可共享 `plugins/` 目录，但仍保留双端显式确认语义）。**严禁 `Panel` 自动向 `Judge Node` 远程热推送任意可执行二进制**。
- 版本解析规则：`Problem Revision` 固化 `(plugin_id, plugin_version)`；调度路由与前端资产加载均按 SemVer **`^major.minor.0`** 匹配，`Judge Node` 与 `Panel` 支持按 `(plugin_id, major)` 并存多个主版本。

---

## 3. 核心领域模型与评测生命周期状态机

核心取舍见 [ADR-0001](../../docs/adr/0001-core-domain-model-and-evaluation-lifecycle.md)。

### 3.1 实体与不可变性约束
- **`Problem` & `Problem Revision`**：
  - `Problem` 维护稳定逻辑身份、可见性（`private` 默认 / `public`）与可编辑草稿。
  - 显式发布（Publish）时先触发 `ValidateProblem`（可选），冻结生成版本号单调递增的不可变 `Problem Revision`（固化题面、`plugin_id`、`plugin_version`、`problem_config`、`dataset_digest`、默认评分配置）。
  - 已被任意 `Submission` 或锁定 `Assessment Item` 引用的 `Problem Revision` 严禁硬删除，仅允许归档。
- **`Assessment`、`Assessment Item` & `Assessment Attempt`**：
  - 统一建模作业与考试，`Assessment` 准入模式支持 `public`、`invite_code`、`roster_only`；`Submission` 的 `Assessment` / `Assessment Attempt` 可为空以承载开放题库自由练习。
  - 统一策略旋钮（可按 `Assessment Item` 覆盖）：
    1. **时间与迟交**：`starts_at`、`ends_at`、个人限时 `duration`（有效截止 `min(started_at + duration, ends_at)`）；迟交模式 `reject` | `accept_with_penalty`（在 `late_deadline` 前按固定/阶梯扣减比例，最低至 0）| `accept_no_penalty`。
    2. **配额与取分**：`max_submissions`（**`SystemError` 不消耗配额**）、提交冷却间隔；多提交聚合 `best_score` | `latest_submission`。
    3. **双阶段可见性**：`during_assessment` 与 `after_assessment` 分别配置 `none` | `score_and_verdict_only` | `case_summary` | `full_feedback`，与测试点/产物自身 `public` | `hidden` | `after_close` 标签**取更严格交集生效**。
- **`Submission` & `Answer Payload`**：
  - `Submission` 落库不可变，永久绑定提交时刻对应的 `Problem Revision`，承载 `Answer Payload = { schema_version, content (JSON), attachments[] (ArtifactRef[]) }`。
  - `Submission` 与 `Evaluation` 为 **1:N** 关系，由 `active_evaluation_id` 指向当前对外生效的 `Evaluation`。

### 3.2 执行层与评分层解耦、`Verdict` 与 `Grade Report`
- **执行层**：`Evaluation → Stage (kind: precheck | build | run | aggregate) → Case Run`。
- **评分拆分层**：`Score Item` 统一承载编程题 Subtask、客观题逐空明细与主观题 Rubric 细则。
- **归一化分值**：插件产出 `normalized_score ∈ [0, 1]`（附可选 `raw_score / raw_max_score`）；活动得分由 `Panel` 按 `Assessment Item.max_points` 缩放并应用迟交策略。
- **规范 `Verdict`（11 个，与生命周期状态正交）**：
  - 通用自动判定：`Accepted`、`Partial`、`WrongAnswer`、`CompileError`、`TimeLimitExceeded`、`MemoryLimitExceeded`、`OutputLimitExceeded`、`RuntimeError`、`SystemError`；
  - 执行单元专用：`Skipped`（仅用于 `Stage` / `Case Run`）；
  - 主观人工评阅专用：`Graded`。
  - `Evaluation` 处于 `Pending` / `Running` / `AwaitingReview` 时，顶层 `verdict` 必须为 `null`。
- **统一 `Grade Report`**：包含顶层 `verdict`、`normalized_score`、`raw_score`/`raw_max_score`、`summary`、`stages[]`（含 `case_runs[]`）、`score_items[]`、扩展 `metrics`（含标准耗时/峰值内存与题型自定义指标）及带可见性标签的 `artifacts[]`（`ArtifactRef`）。

### 3.3 `Evaluation` 6 态生命周期状态机

```mermaid
stateDiagram-v2
    [*] --> Pending
    Pending --> Running: 首个 Work Unit 派发
    Pending --> Canceled: 管理员取消 / Rejudge 抢占
    Pending --> Failed: 无匹配节点排队超期兜底
    Running --> Completed: 自动出分终态
    Running --> AwaitingReview: 插件返回 AWAITING_REVIEW（立即释放节点槽位）
    Running --> Failed: 不可恢复故障 / 重试耗尽 (SystemError)
    Running --> Canceled: 取消 / Rejudge 抢占
    AwaitingReview --> Completed: 提交首条 Review Record (initial_review -> Graded)
    AwaitingReview --> Canceled: 管理员取消 / 强制 Rejudge
    Completed --> Completed: 追加 Review Record (score_override)
```

### 3.4 核心不变量：`Review Record`、`active_evaluation_id` 与 `Rejudge`
1. **瞬态故障内聚于单条 `Evaluation` 与尝试计数语义**：节点断连、Lease 超时仅在同一 `Evaluation` 内递增受影响 `Work Unit.attempt_no` 重新排队（默认最多重试 2 次、共 3 次尝试），`Evaluation` 宏观保持 `Running`，不回退 `Pending`、不新建 `Evaluation`。`Work Unit` 作为原子重试边界，其最终成功执行的 `attempt_no` 记入所产出 `Case Run` 的 `dispatch_attempt` 字段，`Stage` 级尝试计数取该 `Stage` 下所有 `Stage Unit` 的 `max(attempt_no)`（不在失联节点上推测未回报用例的局部执行次数，也不为单用例拆表）。
2. **首条 `Evaluation` 与 `Rejudge` 的 `active_evaluation_id` 切换规则**：
   - 某份 `Submission` 创建时的首条 `Evaluation` 在入库时即设为 `Submission.active_evaluation_id`（便于前端实时展示当前进度与状态）。
   - 后续由 `Rejudge` 新建的不可变 `Evaluation` 在执行期间不修改 `active_evaluation_id`（保留旧结果对外可见，辅以“重测进行中”提示）；仅当新 `Evaluation` 进入 `Completed` 或 `AwaitingReview` 时原子切换 `active_evaluation_id`；若新运行最终 `Failed` 或 `Canceled`，绝不覆写既有正常 `active_evaluation_id`。
   - 批量 `Rejudge` 默认跳过已有 `Review Record` 的提交；仅当具备权限的管理员/管理者显式传入 `force_override_reviewed = true` 与非空 `reason` 时新建 `Evaluation`，历史 `Evaluation` 与 `Review Record` 永久留存。
3. **追加式不可变 `Review Record` 与不可变 `Grade Report` 读取叠加（含 `FP-3`）**：
   - 统一承载主观题首次评阅（`kind = initial_review`）与全题型事后改分（`kind = score_override`）。
   - 字段包含：`review_id`、`evaluation_id`、`kind`、`reviewer_user_id`、`self_review`、`normalized_score`、可选 **`score_item_scores[]`（`{ score_item_id, score, max_score, comment? }`，用于结构化回填 Rubric 细则，服务端校验分项之和与 `normalized_score` 一致性）**、`waive_late_penalty`、`comment`、`internal_note`（永不下发考生）、`reason`、`created_at`。
   - **不可变报告落盘与生效视图叠加规则**：`evaluation_reports.report_json` 在自动执行结束时（`EvaluateSingleShot` 或 `Aggregate` 完成进入 `Completed` 或 `AwaitingReview` 草案）仅写入一次且保持不可变；追加 `Review Record` 时绝不原地改写 `report_json`，而是由 `Panel` 同事务更新 `evaluations`（如 `AwaitingReview → Completed`、置 `evaluations.verdict = Graded`、更新 `effective_normalized_score` 与 `latest_review_id`）及得分投影列。读取端组装生效 `Grade Report` 视图时，统一以 `evaluations.verdict` 与 `evaluations.effective_normalized_score` 为顶层权威值；对于 Rubric `score_items[]`，若最新 `Review Record` 携带 `score_item_scores[]` 则直接叠加回填，若后续 `score_override` 仅修改顶层标量总分而未提供 `score_item_scores[]`，则保留最近一次带分项明细的 Rubric 记录作历史参考，并在视图中显式标注 `score_overridden_by = latest_review_id`，确保状态、成绩册与报告视图严格一致。
   - 生效得分公式：`effective_normalized_score = latest(ReviewRecord).normalized_score ?? auto.normalized_score`；若任一有效评阅记录设 `waive_late_penalty = true`，则活动迟交扣分归零。

---

## 4. `Panel` 与 `Judge Node` 结构化通信协议及调度架构

核心取舍见 [ADR-0003](../../docs/adr/0003-panel-node-protocol-and-dag-scheduling.md)。

### 4.1 传输与流控模型
- **节点主动建连的 gRPC 双向流**：`Judge Node` 凭 `Node Credential` 连接 `Panel` `:2078`，复用 HTTP/2 长连接双向流 `NodeControlService.Connect`。传输安全基线遵循 [ADR-0003](../../docs/adr/0003-panel-node-protocol-and-dag-scheduling.md) 与 [ADR-0010](../../docs/adr/0010-single-node-deployment-and-lightweight-observability.md)：所有跨主机节点连接（含 `Enroll` 与 `Connect`）强制 TLS（可选叠加 mTLS）；仅当 `Panel` 与本地 `Judge Node` 同机部署经 UDS、`127.0.0.1` 或仅容器内可见的 Compose 私有桥接网络通信时，允许通过显式配置 `local_insecure_transport` 豁免自签证书（严禁在监听局域网/公网的端口启用），且始终执行完整 `Enrollment Token` / `Node Credential` 鉴权。
- **Credit / Pull-over-Stream**：节点依据本机三类 `Execution Class` 资源池剩余容量主动申报可用 Credit，`Panel` **仅在可用 Credit 内下发新任务**（`DispatchWorkUnit` / `DispatchValidateProblem`）；控制指令（如 `CancelWorkUnit`、`WorkUnitAck`）**不受 Credit 限制**，即使节点处于池满、`Draining` 或磁盘红线 `Credit = 0` 状态仍可随时立即下推取消。

### 4.2 控制面 Protobuf 服务接口（规范摘要）
```protobuf
service NodeControlService {
  // 凭短时 Enrollment Token 换取持久化 Node Credential
  rpc Enroll(EnrollRequest) returns (EnrollResponse);
  // 常驻双向控制流：握手对账、Credit 申报、心跳遥测、任务派发/取消/回报
  rpc Connect(stream NodeToPanelMessage) returns (stream PanelToNodeMessage);
}

message NodeToPanelMessage {
  oneof payload {
    NodeHello hello = 1;                       // 节点能力、插件列表、重连在途 lease_id[] 对账
    CreditAndHeartbeat heartbeat = 2;          // 每 5s：三池可用 Credit + 批量续约 + 内存态遥测
    WorkUnitProgress progress = 3;             // 短窗合并(200ms)进度事件与受限 LogChunk(≤64KB)
    WorkUnitCompleted completed = 4;           // 幂等终态回报 (lease_id, seq_no)
    ValidateProblemResponse validate_resp = 5; // [FP-1] 非评测轻量发布校验回报 (validation_request_id)
  }
}

message PanelToNodeMessage {
  oneof payload {
    PanelWelcome welcome = 1;                  // 对账结果：keep_lease_ids[] 与 cancel_lease_ids[]
    DispatchWorkUnit dispatch = 2;             // 4 类 Evaluation Work Unit 下发
    CancelWorkUnit cancel = 3;                 // 取消指定 lease_id（不受 Credit 约束，触发插件 Context 取消 + cgroup.kill）
    WorkUnitAck work_unit_ack = 4;             // 终态/进度回执 (lease_id, seq_no, status: ACCEPTED | STALE_LEASE)
    PrefetchDataset prefetch = 5;              // 可选低优先级数据集预热指令
    DispatchValidateProblem validate_req = 6;  // [FP-1] 独立非评测 ValidateProblem 请求 (validation_request_id, deadline_ms)
  }
}
```
> **`FP-1` 规格收口（`ValidateProblem` 独立生命周期）**：发布期 `ValidateProblem` 复用同一控制面双向流与节点 `lightweight` Credit，但在协议与数据库层作为独立非评测控制面请求（携带唯一 `validation_request_id` 与调用超时 `deadline_ms`），不写入 `evaluations` 与 `work_units` 表。若节点断流、超过 `deadline_ms`、插件返回 `TRANSIENT_INFRA_ERROR` 或插件进程崩溃，节点立即取消插件 Context、归还 `lightweight` Credit（并将崩溃计入监督器熔断统计），`Panel` 直接向发布 API 返回可重试系统错误（不走 `Work Unit` 重试循环、不创建 `Evaluation`）；若插件返回配置校验失败（或 `PROBLEM_CONFIG_INVALID`），直接作为发布拦截诊断反馈给出题人，不触发节点熔断。`Work Unit` 严格保持 4 类归属于 `Evaluation` 的负载：`single_shot`、`plan`、`execute_unit`、`aggregate`。

### 4.3 三级 `Execution Class`、路由与公平调度
| `Execution Class` | 资源计量方式 | 适用负载 | 隔离保证 |
| :--- | :--- | :--- | :--- |
| `lightweight` | 并发槽位计数 | 客观题、主观预检、`ValidateProblem`、`plan`、`aggregate` | 独立槽位，不被重型队列阻塞 |
| `isolated_single` | 独占核槽位 + 内存上限 | OI 编程测试点批次、OI 交互题 | 独占物理 CPU 核（`cpuset`）精准计时 |
| `heavy_parallel` | 多维 `(cpu_cores, memory_mb)` | C++/HDL 编译、Chisel、Verilator 多核仿真 | cgroup 硬限额 + 预算环境变量注入 |

- **路由策略**：
  1. **两步硬过滤（静态能力/上限匹配 vs 实时容量可用分离）**：
     - **步骤 A（静态/运行条件兼容集）**：筛选在线、非 `Draining`、未触发磁盘红线（触发时节点全量对外可用 Credit 置 `0`）、对应插件未熔断、满足 `(plugin_id, ^major.minor.0)` 及全部 `required_capabilities`（沙箱引擎、`Toolchain Image` 等），**且目标 `Execution Class` 资源池的总容量（总槽位 / 总核数 / 总内存上限）足以容纳该单元的 `resource_budget`** 的节点集合。
     - **步骤 B（实时容量过滤）**：在兼容集中筛选目标 `Execution Class` 当前剩余可用 Credit 满足 `resource_budget` 的候选节点。
     - **无匹配在线节点宽容等待与超时兜底**：**仅当步骤 A 兼容集为空时**（含全集群无节点具备所需能力或任何兼容节点总容量均小于 `resource_budget`；而兼容节点暂时满载排队属于步骤 B 正常等待，不触发无匹配超时），才判定该 `Work Unit` 为“无匹配在线节点”并记录 `unmatchable_since`；无论所属 `Evaluation` 处于 `Pending` 还是已进入 `Running`，均保持当前状态（`Running` 绝不回退 `Pending`），滞留超过 `> 60s` 触发运维页红灯，超可配无匹配等待超时阈值后兜底转 `Failed (SystemError)` 并取消同单其余在途单元。
  2. **软亲和择优（无空闲即刻跨节点无缝溢出）**：`artifact_locality`（输入 `ArtifactRef` 已在本机 CAS） > `dataset_locality`（`dataset_digest` 已在本机缓存） > 目标资源池空闲率。
  3. **四级公平优先级队列**：`interactive_realtime` > `normal_submission` > `single_rejudge` > `batch_rejudge`；同级按用户轮转（Per-User Fair Queuing）+ 低优先级老化防饿死。

### 4.4 租约 Fencing、对账与双层早停
- **Fencing Token 与回执持久化边界**：每次派发单调递增 `attempt_no` 并签发全局唯一 `lease_id`；`Panel` 必须先 Write-Ahead 持久化 `work_units(node_id, attempt_no, lease_id, Dispatched)` 再发 gRPC。所有回报按 `(lease_id, seq_no)` 幂等去重并由 `Panel` 通过 `WorkUnitAck` 回执；过期 `lease_id` 一律在 `WorkUnitAck` 返回 `STALE_LEASE` 并同步下推 `CancelWorkUnit`。**终态持久化硬不变量**：`Panel` 必须在包含 `work_units` 终态结果、`blob_references` 以及对应 `evaluations` 终态跃迁的数据库事务**成功提交之后**，才向 `Judge Node` 发送 `WorkUnitAck(ACCEPTED)`（其中对通过校验被接受的 `single_shot`/`aggregate` 终态，事务同时包含 `evaluation_reports` 与得分投影；对因不变量校验拒收或系统故障失败的终态，事务包含 `evaluations` 的 `Failed (SystemError)` 状态与 `DiagnosticSummary`，提交后同样回执 `ACCEPTED` 以确认终态回报已持久化落库）；节点仅在收到 `ACCEPTED` 后方可丢弃本地终态重传缓存。
- **心跳续约与重启 DAG 自愈对账**：流上每 `5s` 批量续约全部在途 `Work Unit`（Lease TTL 默认 `30s`，**稳态零 DB 写盘**）。`Panel` 在独立 1:1 附表 `evaluation_plans` 中一次持久化 `Execution Plan` 拓扑与各阶段门控规则（不膨胀 `evaluations` 窄主表），并在 `work_units` 表中持久化各单元自身的 `unit_payload_json` 以及终态产出的完整 `UnitResult`（`unit_outcome`、`named_outputs_json`、`unit_metadata` 与全量 `case_runs[]`，供 `Aggregate` 消费）。`Panel` 重启时加载所有**未终态 `evaluations` 关联的全部 `work_units`（含已完成的全部上游单元）**及对应 `evaluation_plans` 重建完整内存 DAG 就绪态，同时开启 `30s` 启动对账宽限窗，接收重连节点在 `NodeHello` 上报的在途 `lease_id[]` 并回复 `keep_lease_ids` / `cancel_lease_ids` 统合自愈。
- **双层早停**：单 `case_batch` 内节点可就地短路跳过剩余 `Case Run`；跨节点 `fail_fast_group` 由 `Panel` 在收到 `unit_outcome = FAILED` 时将未派发单元标 `Skipped`，并向同组在途 `lease_id` 广播 `CancelWorkUnit`。
- **控制面轻量化边界**：双向流仅传短窗合并（`200ms`）的 `ProgressEvent` 与有界滚动 `LogChunk`（单 `Work Unit` 上限 `64KB`），严禁传大日志/波形。

---

## 5. Linux 沙箱隔离分层与 `Host Sandbox Broker` 执行原语

核心取舍见 [ADR-0004](../../docs/adr/0004-tiered-sandbox-isolation-and-execution-primitives.md) 与 [ADR-0010](../../docs/adr/0010-single-node-deployment-and-lightweight-observability.md)。

### 5.1 三层隔离模型与 `Sandbox Profile` 解耦
| 层级 | `Sandbox Profile` | 底层实现 | 典型负载 |
| :--- | :--- | :--- | :--- |
| **Tier 0** | 无（纯插件内执行） | 宿主插件进程监督器 + 进程 cgroup 护栏 | 客观题、主观预检、`ValidateProblem`、`plan`、`aggregate`（严禁执行不可信代码） |
| **Tier 1** | `precision_sandbox` | 独立边车 **`criyle/go-judge`**（本地 UDS） | OI 编译/测点/SPJ、OI 双进程交互题、轻量单线程工具 |
| **Tier 2** | `toolchain_container` | 按需 OCI 容器（优先 **Rootless Podman / `crun`**） | Verilator 多核编译仿真、Chisel（JVM/Mill/sbt/`firtool`） |

### 5.2 `Host Sandbox Broker` 正交执行原语
插件不直接操作 cgroup/namespace/seccomp，仅经本地 `HostService` 调用 2 个执行原语 + 1 组本地句柄：
1. **`RunProcess`**：单进程/单容器受限执行，声明 `sandbox_profile`、可选 `toolchain_image`、命令/参数/环境变量、资源配额、输入输出映射及可选 `stream_output = true`（自动桥接有界 `LogChunk`）。
2. **`RunProcessGroup`**：单次请求声明 `2..N` 个拥有独立沙箱与独立 cgroup 的进程，通过 `pipe_mappings` 互连标准流或高编号 fd（覆盖 Codeforces 交互器与 CMS 通信题）：
   - 强制必填 `clock_limit`（受节点上限封顶）；
   - 任一关键进程提前退出或超限时，立即关闭其管道写端向对端传递 `EOF`，经可配宽限期（默认 `2s`）后以 `cgroup.kill` 原子清空全部进程树；
   - 宿主仅回传每个进程的原始事实（`exit_code`、`signal`、`oom_killed`、`ole`、资源计量与严格单调 **`exit_order`**），由插件自行完成业务裁决（例如识别用户 `exit_order=1` 崩溃致交互器 `exit_order=2` 收 `SIGPIPE` 为 `RuntimeError` 而非 `SystemError`）。
3. **`StageFile` / `FileHandle`**：将编译产物或只读数据文件句柄化，在同批次 `case_batch` 内零拷贝复用，随任务 Context 自动回收。

### 5.3 资源计量红线与重型 HDL 适配
- **内核与内存计量**：推荐宿主机 Linux **≥ 5.19**（`cgroup.kill` + `memory.peak`），生产环境强制启用 `go-judge -no-fallback`。统一以 **cgroup v2 `memory.max` + `memory.peak`**（`memory.swap.max=0`）为唯一真源；**默认禁用紧绷 `RLIMIT_AS`**（防误杀 JVM/Chisel 与现代编译器），仅在插件显式要求 `strict_address_space_limit=true` 时开启。
- **独占核与预算注入**：`isolated_single` 将独占物理核透传至 `go-judge` `cpuSetLimit`（交互题 pipe proxy 绑独立管理核）；`heavy_parallel` 强制注入 **`SIMULSYS_CPU_CORES`** 与 **`SIMULSYS_MEMORY_MB`** 供插件换算 `--build-jobs` 与 JVM `-Xmx`/`-XX:ActiveProcessorCount`，`pids.max` 默认放宽至 ≥ 256–512。
- **离线 `Toolchain Image` 与 OverlayFS 防锁缓存**：重型节点预置不可变离线 `Toolchain Image`（含 `CHISEL_FIRTOOL_PATH` 等，上报为 `toolchain:<name>@<version>`）；运行期强制 `--network=none` + `COURSIER_MODE=offline` + `mill --no-server`。宿主机共享只读预热依赖缓存由 Broker 通过 **OverlayFS（只读 `lowerdir` + 任务临时 `upperdir`）**挂载，隔离 `.lock` 写入且零污染。
- **磁盘/输出防爆**：强制约束标准流大小（超限标 `OutputLimitExceeded`）、工作区/tmpfs 配额与 `--shm-size`（防无限 VCD 写爆磁盘）。

### 5.4 零信任基线与部署权限收口（`FP-5` 统一口径）
- **Tier 1 & Tier 2 共同强制零信任**：`--network=none`、非 root UID/GID、`--cap-drop=ALL`、`no-new-privileges`、分层 Seccomp、严禁挂载宿主机敏感路径/容器 socket/插件 UDS。
- **`FP-5` 规格收口（以 [ADR-0010](../../docs/adr/0010-single-node-deployment-and-lightweight-observability.md) 为唯一真源）**：
  - **`Docker Compose` 一键开箱档**：仅覆盖 **Tier 0 / Tier 1**（非特权 `panel` + `judge-node` + 独立 `--cgroupns=private` `go-judge` 边车），**硬性禁止 `--cgroupns=host` 与挂载宿主机 `docker.sock`（杜绝 Docker-in-Docker）**；
  - **裸机 / 独立 VM `systemd` 生产档**：承载高精度独占核 `isolated_single` 与 **Tier 2** 重型容器（优先 Rootless Podman/`crun`）。Compose 部署如需重型 HDL 能力，通过独立裸机/VM 运行远端 `Judge Node` 接入同一 `Panel`。

---

## 6. `Problem Plugin` 扩展契约与并行抽象

核心取舍见 [ADR-0005](../../docs/adr/0005-plugin-interface-contract-and-parallelism-model.md)。

### 6.1 `Plugin Manifest` 静态契约
```json
{
  "plugin_id": "plugin.hdl_chisel_verilator",
  "version": "1.0.0",
  "plugin_api_version": "v1",
  "execution_mode": "staged_dag",
  "base_capabilities": ["plugin:plugin.hdl_chisel_verilator@^1.0"],
  "problem_config_schema": { "$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object", "properties": {} },
  "answer_payload_schema": { "$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object", "properties": {} },
  "report_extension_schema": { "$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object", "properties": {} },
  "ui_schema": {},
  "ui_slots": {
    "report_viewer": { "entry": "fst-wave-viewer.html", "mode": "augment", "needs_wasm": true }
  }
}
```
- `problem_config_schema` 中凡允许暴露给考生前端的字段，**必须显式标注 `x-student-visible: true`**（默认拒绝）。

### 6.2 6 方法无状态幂等 Unary gRPC 契约（外置进程与静态内置共用）
1. `GetManifest()`：启动握手核验 `plugin_api_version` 与静态清单一致性。
2. `ValidateProblem(req)`：发布期深度校验 `problem_config` 与只读 `dataset_dir`，可返回只读推导摘要（预估测试点数、所需重型能力提示）。
3. `EvaluateSingleShot(req)`：`execution_mode = single_shot` 题型一步返回 `Grade Report` 与 `completion_mode (COMPLETED | AWAITING_REVIEW)`。
4. `Plan(req)`：`staged_dag` 题型在 `lightweight` 池读取 `problem_config`、只读 `dataset_dir` 与 `Answer Payload`，**单次静态展开**完整 `Execution Plan`（两级 `Stage → Stage Unit`，含 `depends_on[]`、`gate_policy: all_units_passed | any_unit_passed | always`、`Execution Class`、`required_capabilities`、`Toolchain Image`、`resource_budget`、`input_artifacts`、`fail_fast_group` 与轻量 `unit_payload ≤ 64KB`）。
5. `ExecuteUnit(req)`：执行单个 `Stage Unit`（承载单步构建、单组仿真或顺序 `case_batch`），返回 `Case Run[]`、`unit_outcome (PASSED | FAILED)`、`named_outputs` 与 `unit_metadata (≤ 64KB)`。
6. `Aggregate(req)`：**隐式终结阶段**（插件无需手工连边，除整单取消或不可恢复系统故障外始终派发），接收全量前置阶段结果、`unit_metadata` 与 **`ArtifactRef` 描述符列表**，汇总产出最终 `Grade Report` 与 `completion_mode`。
7. 标准 `grpc.health.v1.Health`：供监督器周期探活与熔断恢复。

> **`FP-2` 规格收口（`Aggregate` 产物按描述符传递）**：跨阶段产物消费依赖（`input_artifacts`）由 `Plan` 在 `Execution Plan` 中声明，并由目标 `Judge Node` 在调用 `ExecuteUnit` 前自动物化到本地只读路径 `resolved_inputs[alias]`；而运行在 `lightweight` 池的 `Aggregate` **默认仅接收所有上游导出的 `ArtifactRef` 元数据描述符（零大文件下载）**，直接按引用装配 `Grade Report.artifacts[]`（避免 50MB 波形下载拖垮轻量池）。仅当极少数插件显式请求读取小体积文本产物时才按需拉取。

> **`FP-4` 规格收口（交互器 / SPJ / 测试框架编译策略）**：首期明确遵循严格无状态原则——数据包内的 `interactor.cpp`、SPJ 或 Verilator 公共测试框架默认在 `build` 阶段按提交编译（或允许出题人在数据包直接提供与节点架构匹配的预编译二进制），不引入跨提交的 `Dataset` 级共享构建缓存及其失效复杂度，留作 v2 性能优化项。

### 6.3 统一 `HostService` 本地回调面（`task_token` 绑定）
- 沙箱执行：`RunProcess`、`RunProcessGroup`、`StageFile`；
- 进度与日志：`ReportProgress(completed_cases, total_cases, log_chunk?)`；
- 托管产物导出：`ExportArtifact(name, source_path | file_handle, kind: blob | dir_archive, purpose: intermediate | report_attachment, visibility: public | hidden | after_close)`。

### 6.4 四层失败语义、监督熔断与 SDK 杠杆
| 失败层级 | 表达方式 | `Panel` & 节点行为 |
| :--- | :--- | :--- |
| 1. 用户作答失败 | 正常返回 `Case Run` / `Verdict` + `unit_outcome=FAILED` | 驱动 `gate_policy` 与 `fail_fast_group` 早停，绝不报 RPC 错 |
| 2. 题目配置/数据缺陷 | 结构化错误码 `PROBLEM_CONFIG_INVALID` | **不重试、不触发插件熔断**；在 `Evaluation` 中直接转 `Failed (SystemError)`，在独立 `ValidateProblem` 中直接向发布流程返回配置错误诊断 |
| 3. 基础设施瞬态错 | `TRANSIENT_INFRA_ERROR` / 崩溃 / 超时 | 在 `Evaluation` 中走单 `Work Unit` 内部重试（默认最多 2 次）并计入熔断统计；在独立 `ValidateProblem` 中释放 `lightweight` Credit、计入熔断统计并直接向发布调用方返回可重试错误 |
| 4. 任务取消 | gRPC `Context` 取消 | 插件尽早退出 + `Host Sandbox Broker` 按 `task_token` `cgroup.kill` 兜底 |

- **进程监督与双端校验**：外置插件按 `(plugin_id, major)` 单常驻进程多路复用、指数退避重启，连续崩溃超阈值进入 `Circuit Open` 摘除能力上报；`Judge Node` 与 `Panel` 双端校验输出不变量（`normalized_score ∈ [0, 1]`、合法 `Verdict`、ID 有效）。
- **官方 SDK（Go / Python）**：封装 UDS 脚手架、`BatchCases` 分批器、`RunWithChecker`（内置文本比对/`testlib.h` 兼容）、`RunInteractive`（`exit_order`/`SIGPIPE` 规范），以及脱离 `Panel` 与 Linux 沙箱的 **`FakeHostService` 离线单元测试替身**。

---

## 7. 测试数据与产物分发、CAS 存储与单机零拷贝

核心取舍见 [ADR-0006](../../docs/adr/0006-cas-data-distribution-and-single-node-zero-copy.md)。

### 7.1 统一 `BlobStore` 与独立 HTTP/HTTPS 数据面
- `Panel` 抽象可插拔 `BlobStore`（内置 `LocalFS` 默认单机后端与 `S3` 兼容后端），全部大二进制走独立 HTTP/HTTPS 数据面（支持流式与 HTTP Range）：`LocalFS` 由 `Panel` `/data/v1/` 代理流式传输；`S3` 默认签发短时 Pre-signed URL 供节点直传（保留代理回退开关）。
- **强制数据面鉴权门禁**：每一次数据面读写均须通过鉴权：
  - **`Judge Node` 侧**：仅凭当前有效 `Work Unit`、在途 `ValidateProblem` 请求或已下发的 `PrefetchDataset` 指令绑定的短时作用域令牌 / Pre-signed URL 访问指定对象（严格限定至目标 `dataset_digest` 及其清单内 Blob 或该任务声明的产物集合），严禁跨题遍历；
  - **浏览器侧**（无论直接下载、UI 槽位降级下载还是经宿主 SPA `MessageChannel` 代理 Range 拉取）：一律先经 `Panel` 数据面鉴权网关依次执行两步校验——① **提交访问权校验**（请求者为提交本人、`Admin`、所属 `Assessment` 的 `Assessment Manager` / `Assessment Grader`，或自由练习 `Assessment = null` 时的 `Problem Maintainer`）；② **按角色可见性裁剪校验**（`Admin`、目标 `Assessment` 的 `Assessment Manager` / `Assessment Grader` 及自由练习场景的该题 `Problem Maintainer` 有权访问该提交的 `public`/`after_close`/`hidden` 全量报告产物；普通参与者/`Student` 仅在活动场景按 `Assessment` 当前阶段策略 ∩ 产物可见性标签取更严格交集放行，自由练习场景仅放行 `public` 且永不放行 `hidden`）。两步均通过后方可执行流式输出或签发极短时（如 `5 分钟`）Pre-signed URL。

### 7.2 文件级 CAS 数据包与 Eager 中间产物
- **测试数据包**：规范化排序的不可变 `Dataset Manifest`（相对路径、`sha256`、`size`、`mode`），其摘要 `dataset_digest` 固化于 `Problem Revision`。冷拉取时对比本地缓存仅拉缺失 `sha256` 列表（`Panel` 代理模式支持单次批量流式 `tar.zst` 拉取，避免小文件风暴）；控制面预留可选低优先级 `PrefetchDataset` 供大型考试赛前预热。
- **跨阶段 `ArtifactRef`**：支持 `blob`（单文件）与 `dir_archive`（确定性 `tar.zst` 目录归档）。上游 `ExecuteUnit` 上报终态前通过 `ExportArtifact` 写本机 CAS 并 **Eager 上传至中央 `BlobStore`**（先探 `sha256` 秒传跳过），确保下游跨节点无缝溢出与上游节点宕机零影响。

### 7.3 远端节点缓存与单机只读零拷贝
- **远端节点同文件系统布局**（写 `tmp/` 校验后原子 `rename`）：`blobs/<aa>/<bb>/<sha256>`、`datasets/<dataset_digest>/`（同属主硬链接）、`unpacked/<artifact_sha256>/`、`tmp/`。
  - 并发去重：`singleflight` 防冷拉击穿；内存 Pin 引用计数保护在途任务依赖；
  - 容量治理：`max_cache_bytes` 双水位（85%→70%）异步 LRU（优先淘汰已结束中间产物），触及 `min_free_disk_bytes`（默认 ≥ 2GB 或 10%）红线时自动将节点**全量对外可用 Credit 置 `0`**（停止接新单）并上报磁盘红灯告警。
- **单机零拷贝（规避 `EXDEV` 与 `fs.protected_hardlinks=1`）**：
  - **读零拷贝**：`LocalFS` 下由 **`Panel` 自身（唯一属主）**预装配硬链接只读目录 `storage/datasets/<dataset_digest>/`，本地 `Judge Node` 仅以 **`:ro`** 挂载 `storage/blobs/` 与 `storage/datasets/`；
  - **写零拷贝**：本地 `Judge Node` 写同卷 `storage/staging/<node_id>/` 并交由 `Panel` 校验后原子 `rename` 入 `blobs/`（跨卷自动降级为流式校验拷贝）。

### 7.4 中央保留策略、安全基线与配额
- **保留与 1h 宽限期 Mark-and-Sweep GC**：
  1. 已发布 `Problem Revision` 数据包：永久保留；
  2. 草稿 / `ValidateProblem` 暂存数据包：无活动 `7 天` 过期；
  3. 跨阶段中间产物（`intermediate`）：`Evaluation` 终态后保留 `24 小时`；
  4. `Submission` 附件与 `report_attachment`：默认长期保留，支持按策略裁剪超大报告附件（如 `> 10MB` `90 天`后置 `pruned_at` 墓碑回收 Blob，保留成绩与摘要）；
  5. 诊断溢出附件：短 TTL `14 天`。
  - **同步引用登记与 1h 宽限期 Mark-and-Sweep GC**：所有受管对象（`Dataset Manifest`、草稿数据包、`Submission` 附件、中间产物、`report_attachment`、报告超限溢出附件、诊断溢出附件）在业务提交或产物导出完成前必须**同步登记至 `blob_references`**；放弃实时 `ref_count` 同步删对象，后台周期性 Mark-and-Sweep GC 仅物理删除无存活未裁剪引用且 `created_at < now() - 1h` 的孤儿对象。
- **安全与默认配额**：端到端流式 SHA-256 + 长度校验；解析 `Dataset Manifest` 与解包 `dir_archive` 严拒路径穿越、绝对路径、设备/特殊文件、硬链接项并**硬性禁止符号链接**，强制校验解包总文件数与总字节上限。默认配额：单 `Dataset` `5000` 文件 / `2GB`；单 `intermediate` `512MB`（单次 `Evaluation` 总和 `1GB`）；单 `report_attachment` `64MB`；单 `Submission` 附件 `50MB`。

---

## 8. 认证、两层最小 RBAC 与安全裁剪边界

核心取舍见 [ADR-0007](../../docs/adr/0007-minimal-auth-principal-isolation-and-two-tier-rbac.md)。

### 8.1 认证与三类主体凭证隔离
- 本地 `Argon2id` 密码认证，支持管理员批量导入（CSV/JSON）与可配自注册开关（默认关闭）；数据模型解耦 `users` 与 `user_identities` 预留标准 OIDC/OAuth2 扩展点。
- **三类凭证中间件硬隔离**：
  1. `HumanSession`：服务端可撤销不透明 Cookie（`HttpOnly; Secure; SameSite=Lax` + CSRF），改密/停用即时全量失效；
  2. `Node Credential`：经 `15 分钟` 单次有效 `Enrollment Token` 换取（库中仅存哈希，可选 mTLS），仅限节点控制面与受限数据面，严禁访问人类 API；吊销即时断流；
  3. 个人 API Token（PAT）：可吊销、带过期与粗粒度作用域收窄，继承用户权限上限，严禁充当节点凭证。

### 8.2 两层最小 RBAC、授权矩阵与高危审计范围
- **全局 3 角色**：`Admin`、`Instructor`（可创建 `Problem` 与 `Assessment`，**创建时自动获授所创建资源的 `Problem Maintainer` 或 `Assessment Manager` 角色**；对未获协作授权的其他资源仅可只读查看已启用插件及能力摘要）、`Student`。
- **资源级 3 协作角色**：`Problem Maintainer`（`Problem` 级）、`Assessment Manager`（`Assessment` 级）、`Assessment Grader`（`Assessment` 级，支持某课学生兼任他课助教）。

| 核心操作 | `Admin` | `Instructor`（非协作者） | `Problem Maintainer` | `Assessment Manager` | `Assessment Grader` | `Student` |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| 插件/节点运维、用户与全局角色管理 | ✅ | ❌（仅只读插件与能力摘要） | ❌ | ❌ | ❌ | ❌ |
| 创建新 `Problem` / 新 `Assessment`（创建者自动获得对应资源管理角色） | ✅ | ✅ | — | — | — | ❌ |
| 题库编排上下文：编辑题目、读取完整 `problem_config`、发布/归档 `Problem Revision`、**上传/下载原始测试数据包** | ✅ | ❌ | ✅（该题） | ❌ | ❌ | ❌ |
| 向目标 `Assessment` 添加 `Assessment Item` 引用某 `Problem` | ✅ | ❌ | ❌（须同时为目标活动 `Assessment Manager`） | ✅（须对目标活动具管理权；可引用自维护 `private` 题或任意 `public` 题，引用他人 `public` 题不获题库维护权） | ❌ | ❌ |
| 活动评阅上下文：查看目标活动全部提交、隐藏反馈及所引用 `Problem Revision` 的 **`problem_config` 非公开字段（参考答案/Rubric）** | ✅ | ❌ | ❌（除非同时为目标活动协作者） | ✅（该活动） | ✅（该活动，**`FP-6`**，不含原始数据包下载权） | ❌（仅本人且强裁剪） |
| 写入 `Review Record` | ✅（自测留痕） | ❌ | ✅（仅自由练习） | ✅（自测标 `self_review=true`） | ✅（**硬禁止自评**） | ❌ |
| `Review Record` 豁免迟交（`waive_late_penalty`） | ✅ | ❌ | ❌ | ✅ | ❌ | ❌ |
| 单条/批量/强制 `Rejudge` 与取消在途 `Evaluation` | ✅ | ❌ | ✅（仅自由练习） | ✅ | ❌ | ❌ |

> **`FP-6` 规格收口（按上下文拆分权限边界）**：`Problem Maintainer` 仅在**题库编排上下文**下读取本人维护题目的完整 `problem_config` 与原始测试数据包；在**活动评阅上下文**下，读取所引用 `Problem Revision` 的非 `x-student-visible` 评阅参考字段（如主观题 `reference_solution`、`rubric`）严格按目标 `Assessment` 授权给 `Admin`、`Assessment Manager` 与 `Assessment Grader`，而跨作者题目的原始测试数据包（`Dataset`）下载权严格仅归该题 `Problem Maintainer` 与 `Admin`。
- **强制不可变安全审计（`Audit Log`）**：以下高危控制面操作与数据访问必须强制写入追加式 `audit_logs`——账号停用、全局/资源级角色变更、`Problem Plugin` 注册/启停/卸载、`Judge Node` 注册/`Draining`/凭证吊销、`Problem Revision` 发布/归档、单条/批量/强制 `Rejudge`、`Review Record` 写入，以及**原始测试数据包下载/导出**。

---

## 9. 前端架构与沙箱化 `Plugin UI Slot` 桥接协议

核心取舍见 [ADR-0008](../../docs/adr/0008-sandboxed-plugin-ui-slots-and-host-proxied-bridge.md)。

### 9.1 双轨渲染与宿主独占外壳
- **6 类宿主原生内置 Widget**（配合 JSON Schema + `ui_schema` 零自定义代码覆盖客观题、简答题、OI 编程题与基础 Verilog 题）：① 基础表单与选项组、② 多语言代码编辑器、③ Markdown+LaTeX 安全编辑/预览、④ 托管多附件上传器、⑤ 只读 Diff 与滚动日志查看器、⑥ 通用 `Grade Report` 视图。
- **宿主独占控制外壳**：题目发布、提交确认、考试倒计时、数据包管理及 **`Review Record` 人工评阅表单**始终由宿主 SPA 原生独占掌控；`report_viewer` 严格纯只读，默认 `mode: "augment"` 嵌入宿主标准报告（可选 `mode: "replace"` 替换报告主体但保留宿主外框与评阅区）。
- **默认拒绝考生配置裁剪**：`Panel` 服务端依据 `problem_config_schema` 的 `x-student-visible: true` 投影最小 `public_problem_config` 下发考生浏览器，杜绝标准答案泄露。

### 9.2 零外联沙箱 `iframe` 与静态资产托管
- 所有自定义 `Plugin UI Slot`（`problem_editor`、`answer_input`、`report_viewer`）强制运行于 **`sandbox="allow-scripts"`（禁用 `allow-same-origin`，`Origin: null`）**的 `iframe` 内。
- 前端静态资产须离线自包含（零外部 CDN），由 `Panel` 经不可变路径 `/plugin-assets/<plugin_id>/<plugin_version>/<path>` 只读托管，显式返回 `Access-Control-Allow-Origin: *`（严禁 `Access-Control-Allow-Credentials`）、`Cache-Control: public, max-age=31536000, immutable`，以及锁定至该版本前缀的 CSP（声明 `needs_wasm: true` 时追加 `'wasm-unsafe-eval'`）且强制 **`connect-src 'none'`** 与 `form-action 'none'`。

### 9.3 点对点 `MessageChannel` Bridge SDK 与超时降级
- 宿主与每个插件实例经单次握手建立专属 `MessagePort`（防同页多实例串音），标准事件包含 `READY` / `CHANGE` / `RESIZE`（高度钳制）/ `ERROR` 与 `INIT` / `UPDATE_CONTEXT`。
- **宿主代理数据通道**（维持 `connect-src 'none'`）：
  1. `bridge.readArtifact(artifact_id, { offset?, length? })`：宿主 SPA 凭当前用户会话经 `Panel` 数据面可见性鉴权网关发起 Range 拉取，并以 **`Transferable ArrayBuffer` 零拷贝**回传。**大产物强制分块有界读取**：宿主强制施加单块长度上限（默认/硬上限如 `4MB`）、每实例并发上限与累计内存配额；若调用方省略 `length`，仅允许对小于单块上限的小产物一次返回，超出单块上限的产物（如大 FST 波形）拒绝整文件无界读取并要求显式传 `{ offset, length }` 分块拉取（或引导用户走宿主原文件下载，同样经过同一服务端可见性鉴权网关）；
  2. `bridge.pickAndUploadFile` / `bridge.uploadBlob`：宿主完成鉴权上传后返回 `AttachmentRef`；
  3. `problem_editor` 仅接收只读 `dataset_files_summary`。
- **确定性按槽位降级与双端校验**：加载失败、握手超过 **`5s` 超时**或不可恢复 `ERROR` 时，宿主立即卸载故障 `iframe` 并无缝降级（`problem_editor`→通用 Schema 表单/JSON 编辑器，`answer_input`→通用 `answer_payload_schema` 表单，`report_viewer`→折叠扩展区保留标准报告与原始文件下载）；宿主 SPA 与 `Panel` 服务端始终独立执行 JSON Schema 强校验。

---

## 10. 持久化模型（PostgreSQL 16+ / 零 Redis）与写放大防护

核心取舍见 [ADR-0009](../../docs/adr/0009-postgresql-only-zero-redis-and-write-amplification-guards.md)。

### 10.1 单活锁与运行态边界
- **单活防脑裂**：`simulsys-panel` 启动在独立长连接独占获取会话级 `pg_try_advisory_lock` 并持至退出；检测到已有活跃实例立即快速失败。
- **主键与访问层**：全库主键采用原生 `uuid`（应用侧生成 **UUIDv7**）；采用 `pgx/v5` + `sqlc` + `go:embed` 纯前向 SQL 迁移。
- **进程内运行态（接口隔离）**：调度队列、SSE/WS 广播（`EventBroker`）、登录退避限流（`RateLimiter`）与 `60s` 短 TTL 会话读缓存（`SessionCache`，改密/停用同进程同步驱逐）驻留内存。

### 10.2 核心表边界与防写放大设计
| 数据表 | 定位与防写放大契约 |
| :--- | :--- |
| `users` / `user_identities` / `user_sessions` / `api_tokens` / `judge_nodes` | 主体隔离；`user_sessions` 滑动更新施加 **`15 分钟`防抖阈值** |
| `plugins` / `problems` / `problem_revisions` / `problem_maintainers` | 不可变 `Problem Revision` 与资源级协作者 |
| `assessments` / `assessment_items` / `assessment_attempts` / `assessment_members` | 统一作业/考试、`Assessment Manager` / `Assessment Grader` 与名单 |
| `submissions` | 不可变作答 + `active_evaluation_id` + **同事务生效得分投影列**（`effective_status`/`verdict`/`normalized_score`/`points`/`has_review_record`/`late_waived`） |
| `assessment_item_scores` | 按 `(assessment_id, user_id, assessment_item_id)` 同事务维护的成绩册投影表（支持基于不可变审计源全量重建） |
| `evaluations` | **窄行状态主表**（状态机、`verdict`、`auto_normalized_score`、`effective_normalized_score`、起止时间、`latest_review_id`、短摘要；不含大 JSON 列） |
| `evaluation_plans` | **1:1 附表**（仅 `staged_dag` 写入）：在 `Plan` 接受后一次持久化 `Execution Plan` 拓扑与阶段门控规则（不含各单元载荷），随所属终态 `evaluations` 的 `work_units` 同周期（默认 90 天）可配清理 |
| `evaluation_reports` | **1:1 附表**存完整不可变自动 `report_json`（`JSONB`，**`4MB` 硬上限**、软目标 `< 256KB`）。超长编译输出/diff/日志须优先溢出为 `ArtifactRef`；若因海量 `case_runs[]`、`score_items[]` 或扩展 `metrics` 仍超 `4MB` 但未超 `64MB` 单对象硬上限，须将完整自动报告 JSON 存为 **`Panel` 内部只读 `ArtifactRef`**（同步登记 `blob_references`，**严禁作为普通用户附件直出**，仅由 `Panel` 服务端在执行角色可见性裁剪与 `Review Record` 叠加后提供分页/过滤查询），并在 `report_json` 内落盘保留顶层 `verdict`/得分/`score_items[]` 摘要及 `internal_full_report_ref`；若完整报告 JSON 仍超 `64MB` 硬上限，则直接由双端不变量校验拒收并归因该次 `Evaluation` 为 `Failed (SystemError)`（异常失控插件防护） |
| `work_units` | 调度与 Fencing 表（含 `stage_id`、`unit_id`、`attempt_no`、`lease_id`、`unit_payload_json`、`unit_outcome`、`named_outputs_json`、完整 `unit_result_json`、`unmatchable_since` 与 `diagnostic_summary ≤ 16KB`）；**仅离散跃迁写库**，5s 续约纯内存；须在终态事务提交后再发 `WorkUnitAck(ACCEPTED)`；重启加载所有**未终态 `evaluations` 下的全部 `work_units`**恢复 DAG；默认 **`90 天`**分批清理**仅限所属 `evaluation` 已进入终态的行** |
| `review_records` | 追加式不可变评阅记录（含 `score_item_scores JSONB`、`waive_late_penalty`、`internal_note`），永久保留 |
| `rejudge_batches` | 批量重测持久化任务表，接口立即返回 `202 Accepted`，后台按主键游标 **`50–100` 条/事务**异步建单，支持重启断点续跑 |
| `blob_objects` & `blob_references` | 独立 GC 索引表（含 `(expires_at) WHERE expires_at IS NOT NULL AND pruned_at IS NULL` 部分索引）；**所有受管对象引用随业务写入同步登记**，驱动**零 `JSONB` 扫描** Mark-and-Sweep GC 与大附件 `pruned_at` 墓碑 |
| `audit_logs` | 应用层严格 Append-Only 安全审计表（记录 §8.2 列出的全部高危控制面操作与原始数据包导出），永久保留并支持按时间窗导出 |

---

## 11. 部署交付形态、运维与轻量化可观测性

核心取舍见 [ADR-0010](../../docs/adr/0010-single-node-deployment-and-lightweight-observability.md)。

### 11.1 双轨交付与单机首启引导
- **双轨官方交付**：
  1. **`Docker Compose`（默认一键教学档，Tier 0/1）**：拉起 `postgres`（16+）+ `panel` + `judge-node` + `go-judge`（独立 cgroupns）四服务；提供可选 `--profile tls`（Caddy）与 `PUBLIC_BASE_URL` / `INTERNAL_DATA_BASE_URL` / `TRUSTED_PROXIES`。
  2. **裸机 `systemd`（生产高精度/重型 Tier 2 档）**：提供 `simulsys-panel.service`、`simulsys-node.service`、`go-judge.service` 及 cgroup v2 slice 模板，支持 `isolated_single` 独占核与 Rootless Podman/`crun`。
- **幂等首启与共享目录**：支持无管理员时环境变量/CLI 幂等创建首个 `Admin` 及单次引导令牌自动注册本地 `Judge Node`（换取持久化 `Node Credential` 后立即作废）。共享目录默认布局：`/var/lib/simulsys/{storage/blobs, storage/datasets, storage/staging/<node_id>, plugins}`。
- **启动迁移、优雅停机与最小灾备**：`Panel` 获单活锁后自动执行前向迁移（支持 `migrate` 子命令与 `--skip-auto-migrate`）；`SIGTERM` 下 `Panel` 释放锁依赖 `30s` 对账窗无损续接，`Judge Node` 将 Credit 置 `0` 并按 `drain_timeout`（默认 `60s`）排空后 `cgroup.kill`。**最小灾备真源仅为 PostgreSQL（`pg_dump`）+ `storage/blobs/`（或 S3）+ 配置/密钥/`plugins/`**（`datasets/` 与节点缓存均可惰性或通过 `simulsys-panel rebuild-datasets` 重建）。

### 11.2 可观测性与三级脱敏排障链路
- **探针与低基数指标**：`/healthz`、`/readyz`（检查 PG/锁/`BlobStore` 或 `go-judge`/磁盘/控制流）、Prometheus `/metrics`（严禁 `submission_id`/`evaluation_id`/`problem_id`/`user_id` 入标签）。
- **5s 心跳随路内存遥测**：节点上报 CPU/内存/磁盘水位、`go-judge` 健康与插件熔断态，仅驻留 `Panel` 内存，驱动内置运维页与 **5 类故障红灯**（存在无匹配在线节点的 `Pending` 或 `Running` 阶段 `Work Unit` 滞留 `> 60s`、磁盘红线 Credit 归零、插件熔断、边车失活/节点失联、GC 失败或存储告警）。
- **双轨日志与 `DiagnosticSummary` 三级裁切**：
  - 运行日志统一走 Go `log/slog` JSON 到 `stdout`/`stderr`（交 Docker `json-file` 限额或 `journald` 轮转，携带完整 `submission_id`/`evaluation_id`/`work_unit_id`/`attempt_no`/`lease_id`/`node_id`/`plugin_id` 关联字段；插件输出 `4KB` 单行截断+令牌桶限流+凭证脱敏）；
  - 失败 `Work Unit` 持久化 `≤ 16KB` `DiagnosticSummary`（溢出附件 14 天 TTL），由 `Panel` 服务端严格三级裁切：`Student` 仅见 `SystemError` 安全提示与 `evaluation_id`；`Problem Maintainer`/`Assessment Manager` 对 `PROBLEM_CONFIG_INVALID` 见完整题目错误说明；`Admin` 见完整尝试时间线、`node_id`/`lease_id` 与脱敏 `stderr` 尾部。

---

## 12. 四类代表性题型端到端落地方案

以下四类题型已在 [prototype-end-to-end-walkthrough.html](./prototype-end-to-end-walkthrough.html) 中完成状态机、路由、沙箱原语、产物传递与多角色裁剪端到端走查：

| 维度 | 1. 客观题（单选/多选/填空） | 2. 主观简答题 | 3. OI 编程题 / OI 交互题 | 4. Verilog / Chisel 仿真题 |
| :--- | :--- | :--- | :--- | :--- |
| **`Problem Plugin` 形态** | 静态内置（同契约） | 静态内置（同契约） | 外置进程 gRPC/UDS | 外置进程 gRPC/UDS |
| **`execution_mode`** | `single_shot` | `single_shot` | `staged_dag` | `staged_dag` |
| **执行路径与 `Execution Class`** | `lightweight` 1-RTT 直返 `Completed` | `lightweight` 预检 → 返 `AWAITING_REVIEW` 立即释槽 → 人工 `Review Record` 定分 | `plan (lightweight)` → `build (heavy_parallel)` → `run Stage` 的多个 `Stage Unit` (`isolated_single` 独占核并行) → 隐式 `aggregate (lightweight)` | `plan (lightweight)` → `chisel_gen (heavy_parallel)` → `verilator_build (heavy_parallel)` → 多组 `sim_run` `Stage Unit` (`heavy_parallel` 跨节点并行) → 隐式 `aggregate` |
| **沙箱与执行原语** | Tier 0（零沙箱） | Tier 0（字数/格式/附件预检） | Tier 1 (`precision_sandbox` / `go-judge`)：`RunProcess` + `FileHandle` 复用；交互题用 `RunProcessGroup` (`pipe_mappings` + `clock_limit` + `exit_order`) | Tier 2 (`toolchain_container` / `oci-crun`)：离线 `Toolchain Image` + OverlayFS Coursier 缓存 + 禁用紧绷 `RLIMIT_AS` + `SIMULSYS_CPU_CORES`/`SIMULSYS_MEMORY_MB` |
| **产物与缓存** | 无数据包/产物 | `Answer Payload` 附件 (`blob`) | 编译产出 `compiled_bin`（或双二进制）Eager 入 CAS；交互日志 `report_attachment` | `chisel_gen` 导出 `dir_archive` → `verilator_build` 导出 `blob` → `sim_run` 导出 FST 波形 `ArtifactRef`；`Aggregate` 仅收描述符零下载 |
| **评分与控制流** | 逐空 `Score Item`、`Accepted`/`Partial`/`WrongAnswer` | 预填 Rubric `Score Item` 草案 → `Review Record` (`score_item_scores[]`) → `Graded`；受批量 `Rejudge` 保护 | 执行层以 `Stage.depends_on` 与 `fail_fast_group` 跨节点早停 + 批次内短路；评分层汇总为 OI `Subtask` `Score Item` | 独立 Testbench 并行汇总 + `public`/`after_close` 双阶段可见性交集裁剪 |
| **前端 UI 与安全裁剪** | 零自定义 UI（内置选项/填空 Widget）；`answer_key` 默认拒绝剥离 | 零自定义 UI（内置 Markdown+LaTeX/上传器 + 宿主独占 `Review Record` 表单）；`reference_solution` 题库编排按 `Problem Maintainer`/`Admin`、活动评阅按 `Admin`/`Assessment Manager`/`Assessment Grader` 授权可见 | 内置代码编辑器；交互题可选 `report_viewer` 沙箱 `iframe` 回放器（`5s` 超时降级） | 内置工程上传器；可选 `report_viewer` 沙箱 `iframe` FST 波形查看器（`needs_wasm: true` + `MessageChannel` Range `Transferable ArrayBuffer`） |

---

## 13. 建议实施切片路线（供后续拆票编码参考）

1. **Slice 1 — 基础底座与单机骨架**：Protobuf 契约定义（`NodeControlService`、`ProblemPluginService`、`HostService`）、PostgreSQL 16+ 前向迁移与 `sqlc` 仓储、单活 PG Advisory Lock、本地认证与两层 RBAC、`LocalFS` `BlobStore` + HTTP 数据面。
2. **Slice 2 — 控制面调度与节点核心**：gRPC 双向流 Credit 调度器、三级 `Execution Class` 池、Fencing Lease + 5s 内存心跳 + 30s 重启对账、单机零拷贝 `:ro` 数据集预装配、静态内置客观题与主观简答题插件（含 `AwaitingReview` 与 `Review Record` 闭环）。
3. **Slice 3 — Tier 1 沙箱与外置插件运行时**：外置插件进程监督器与熔断器、`Host Sandbox Broker`（`go-judge` 边车 `RunProcess` / `RunProcessGroup` / `FileHandle`）、`staged_dag` 编排与 `fail_fast_group` 早停、官方 Go/Python SDK + `FakeHostService`、OI 编程/交互题插件落地。
4. **Slice 4 — Web SPA、沙箱 `Plugin UI Slot` 与可观测性**：6 类原生内置 Widget、`x-student-visible` 裁剪、`MessageChannel` 沙箱 `iframe` Bridge SDK 与超时降级、`DiagnosticSummary` 三级裁切、内置运维页（5 类红灯）与 Prometheus `/metrics`、`Docker Compose` 一键包。
5. **Slice 5 — Tier 2 重型工具链与多机集群**：`S3` `BlobStore` + 远端节点 CAS/LRU/红线背压、裸机 `systemd` + Rootless Podman/`crun` + OverlayFS 防锁缓存、Verilog/Chisel 插件及 FST 波形 `report_viewer` 槽位。
