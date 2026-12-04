# Slice 1 + Slice 2 可测实现规格：单机骨架、控制面调度与客观题/主观简答题闭环

Status: ready-for-agent

> **来源基线**：本规格从总架构规格（`.scratch/universal-assessment-platform/spec.md` v1.0）切分并细化 **Slice 1（基础底座与单机骨架）** 与 **Slice 2（控制面调度与节点核心 + 客观题/主观简答题闭环）**，用于直接拆票编码与自动化验收。  
> **权威词汇表**：`GLOSSARY.md`（全文严格遵循既定术语）  
> **架构决策遵循**：`ADR-0001` ～ `ADR-0010`（无冲突，全部严格遵守）

---

## Problem Statement

高校课程作业、实验课与社团训练的自托管测评往往面临两难：现有开源 OJ 紧耦合编程题与单一判题机模型，难以统一承载客观题（单选/多选/填空）与需要“自动预检 + 人工评阅/Rubric 打分/事后改分”的主观简答题；而重型 LMS 教务系统部署沉重、缺乏面向未来多题型异构执行扩展的统一控制面与执行面协议。

在引入复杂 Linux 沙箱、外置多语言插件与前端 Web UI 之前，平台迫切需要一个**可独立运行、可端到端自动化验证、且严格遵守最终分布式架构不变量的垂直主干**：管理员能够以零 Redis、单 PostgreSQL 数据库独立启动 `Panel` 与本地 `Judge Node` 双二进制；出题人能够安全管理题目草稿、数据包与不可变 `Problem Revision`；教师/助教能够组织 `Assessment` 并按角色边界完成主观题评阅与事后改分；学生能够提交客观题与主观简答题并获得强安全裁剪后的成绩与报告；同时调度与故障恢复机制（Fencing、心跳续约、重启对账、公平队列、数据面鉴权与 GC）从第一天起就在真实协议契约上经受验证，避免单机旁路导致后续 Slice 返工。

---

## Solution

构建由静态二进制 `simulsys-panel`（`Panel`）与 `simulsys-node`（`Judge Node`）组成的单机同构最小闭环系统：

1. **底座与契约冻结（Slice 1）**：定义完整的控制面与插件 Protobuf 契约（`NodeControlService`、`ProblemPluginService`、`HostService`），基于 PostgreSQL 16+ 前向迁移与单活 PG Advisory Lock 构建持久化层，落地三类主体凭证隔离、两层最小 RBAC 与不可变 `Audit Log`，并提供基于 `LocalFS` 的 `BlobStore`、鉴权 HTTP 数据面、文件级 CAS `Dataset Manifest` 与带宽限期的 Mark-and-Sweep GC。
2. **协议驱动调度与双题型闭环（Slice 2）**：实现 `Panel ↔ Judge Node` 双向 gRPC 流与 Credit / Pull-over-Stream 公平调度器、三级 `Execution Class` 资源池、Write-Ahead Fencing Lease、5 秒纯内存心跳续约、30 秒重启对账宽限窗、`ValidateProblem` 独立控制面请求以及单机 `:ro` 零拷贝数据集预装配；在 `Judge Node` 内以完全相同的 `ProblemPluginService` 契约静态内置 `builtin.objective`（客观题）与 `builtin.short_answer`（主观简答题），打通从建题、发版、建活动、提交、自动评测/预检挂起 `AwaitingReview`、人工 `Review Record` 录分与改分、到单条/批量 `Rejudge` 的完整可测闭环。

---

## User Stories

### 一、部署启动、单活护栏与运维基础

1. 作为系统管理员（`Admin`），我希望 `simulsys-panel` 启动时独占获取 PostgreSQL 会话级 Advisory Lock 并在已有活跃实例时立即快速失败，以便杜绝双活导致的内存调度队列、租约定时器与会话缓存脑裂。
2. 作为系统管理员（`Admin`），我希望 `simulsys-panel` 在获取单活锁后自动执行内嵌前向 SQL 迁移，并同时提供显式迁移子命令与跳过自动迁移开关，以便兼顾单机零配置启动与受控发布流程。
3. 作为系统管理员（`Admin`），我希望在数据库尚无管理员账号时能通过幂等引导机制创建首个 `Admin` 账号并签发一次性单机节点引导 `Enrollment Token`（换取 `Node Credential` 后立即作废），以便首次部署无需手工操作数据库且不绕过节点鉴权。
4. 作为系统管理员（`Admin`），我希望 `Panel` 将业务与数据面端口（默认 `:2077`）、节点控制面 gRPC 端口（默认 `:2078`）与运维探针端口（默认 `127.0.0.1:2079`）物理分离，且 `Judge Node` 独立暴露运维端口（默认 `127.0.0.1:2080`），以便最小化内网与公网攻击面。
5. 作为系统管理员（`Admin`），我希望通过 `/healthz` 与 `/readyz` 探针校验 `Panel`（PostgreSQL、单活锁、`LocalFS` 存储可读写）与 `Judge Node`（控制面流状态、本地目录与磁盘余量）的实时就绪状态，以便编排与健康监测准确判断服务可用性。
6. 作为系统管理员（`Admin`），我希望在收到 `SIGTERM` 时 `Panel` 优雅释放单活锁并在重启后依赖 30 秒对账窗无损续接在途 `Work Unit`，同时 `Judge Node` 自动将可用 Credit 置 `0` 并在 `drain_timeout` 内排空在途 `Work Unit`，以便安全滚动重启而不丢失正在执行的评测。
7. 作为系统管理员（`Admin`），我希望通过 `rebuild-datasets` 运维命令从 PostgreSQL 与 `storage/blobs/` 重建 `storage/datasets/` 只读目录视图，以便灾备恢复真源严格收敛为 PostgreSQL、`storage/blobs/`、配置/密钥（以及启用外置插件时的 `plugins/`）。

### 二、认证、三类主体凭证隔离、两层最小 RBAC 与审计

8. 作为任意用户，我希望使用本地账号与密码（`Argon2id` 哈希校验）登录并获得服务端可撤销的不透明 `HumanSession` Cookie（`HttpOnly; Secure; SameSite=Lax` + CSRF 校验），以便安全访问业务 API。
9. 作为系统管理员（`Admin`），我希望活跃会话的滑动续期施加 15 分钟防抖阈值并通过进程内短 TTL `SessionCache` 加速读取，同时在用户改密或被停用时同进程即时驱逐缓存并使全量既有会话立即失效，以便兼顾防写放大与即时撤销安全。
10. 作为系统管理员（`Admin`），我希望支持通过 CSV/JSON 批量导入用户、管理用户全局角色（`Admin` / `Instructor` / `Student`）、停用账号以及控制自注册开关（默认关闭），以便高效初始化高校课程名单。
11. 作为已认证用户，我希望能够创建带过期时间与粗粒度作用域收窄的个人 API Token（PAT）并随时吊销，且 PAT 继承我的权限上限且严禁接入节点控制面，以便安全编写自动化脚本。
12. 作为系统管理员（`Admin`），我希望签发 15 分钟单次有效的 `Enrollment Token` 供 `Judge Node` 通过 `Enroll` 换取持久化 `Node Credential`（数据库仅存哈希），并可随时吊销 `Node Credential` 触发节点即时断流，以便安全管理节点接入生命周期。
13. 作为安全守护者，我希望认证中间件严格隔离 `HumanSession`、`PersonalAPIToken` 与 `NodePrincipal`（凭 `Node Credential` 认证）三类主体——人类凭证永不可访问 `NodeControlService`，`Node Credential` 永不可访问人类业务与管理 API，以便将凭证泄露爆炸半径限制在最小边界。
14. 作为教师（`Instructor`），我希望在创建新 `Problem` 或新 `Assessment` 时自动获授对应资源的 `Problem Maintainer` 或 `Assessment Manager` 角色，且对未获协作授权的其他私有资源无访问权（仅可只读查看已启用插件与节点能力摘要），以便在单实例上自然隔离多门课程。
15. 作为 `Problem Maintainer` 或 `Assessment Manager`，我希望向指定用户授予或撤销所在 `Problem` 的 `Problem Maintainer` 角色、或所在 `Assessment` 的 `Assessment Manager` / `Assessment Grader` 角色，使某门课的 `Student` 可以同时担任另一门课的 `Assessment Grader`，以便贴合高校助教协作场景。
16. 作为系统管理员（`Admin`），我希望所有高危控制面操作与敏感数据访问（账号停用、全局/资源级角色变更、`Problem Plugin` 注册/启停/卸载、`Judge Node` 注册/`Draining`/凭证吊销、`Problem Revision` 发布/归档、单条/批量/强制 `Rejudge`、`Review Record` 写入以及原始测试数据包下载/导出）均强制写入不可变追加式 `Audit Log` 并支持按时间窗导出，以便事后合规追踪。

### 三、`Plugin Manifest` 管理、题库、不可变 `Problem Revision` 与 CAS 数据面

17. 作为系统管理员（`Admin`），我希望在 `Panel` 显式注册、启停与卸载 `Plugin Manifest`（首期覆盖 `builtin.objective` 与 `builtin.short_answer`），同时在 `Judge Node` 侧通过显式配置启用对应内置 `Problem Plugin`（编译进二进制不等于自动启用），并校验 `plugin_api_version` 与 JSON Schema 合法性，以便保持双端显式确认与纯声明式控制面边界。
18. 作为 `Problem Maintainer`，我希望创建与编辑默认可见性为 `private`（可切换 `public`）的 `Problem` 草稿，并在保存配置时由 `Panel` 依据 `Plugin Manifest` 中的 `problem_config_schema` 执行服务端 JSON Schema 强校验，以便尽早拦截格式错误的题目配置。
19. 作为 `Problem Maintainer`，我希望上传测试数据文件并由 `Panel` 规范化生成不可变文件级 CAS `Dataset Manifest`（流式 SHA-256 校验、自动去重、单机预装配只读硬链接目录 `storage/datasets/<dataset_digest>/`），以便修改单个测试文件时不重复存储全量数据包且支持本地 `Judge Node` 零拷贝只读消费。
20. 作为安全守护者，我希望上传与解包测试数据包或目录归档时严拒路径穿越、绝对路径、设备/特殊文件、硬链接项及任何符号链接，并强制执行文件数与字节配额上限，以便阻断归档炸弹与越权文件读取。
21. 作为 `Problem Maintainer`，我希望在发布 `Problem Revision` 时经 `Panel` 路由 `ValidateProblem` 到匹配 `Judge Node` 的 `lightweight` 槽位对当前草稿快照（含精确的 `draft_version`、`problem_config` 与 `dataset_digest`）执行动态校验（不创建 `Evaluation` 与 `Work Unit` 记录、不走 `Work Unit` 重试循环）：当配置或数据有缺陷时直接收到结构化配置错误诊断阻断发布且不计入熔断统计；当节点断流、超过 `deadline_ms`、插件返回 `TRANSIENT_INFRA_ERROR` 或崩溃时取消在途调用、立即归还槽位并返回可重试系统错误（且超期后的迟到回报绝不得完成版本发布）；若校验期间草稿被修改则拒绝直接发布，杜绝“校验 A 却发布 B”。
22. 作为 `Problem Maintainer`，我希望发布 `Problem Revision` 时将实际通过校验的草稿快照冻结为版本号单调递增的不可变快照，且已被任意 `Submission` 或锁定 `Assessment Item` 引用的版本禁止硬删除、仅允许归档，以便保证历史提交的评分与 `Rejudge` 长期可复现。
23. 作为 `Problem Maintainer` 或 `Admin`，我希望在题库编排上下文下载本人维护题目的原始测试数据包并触发 `Audit Log` 留痕；而仅引用他人 `public` 题目的 `Assessment Manager` 或 `Assessment Grader` 无权下载该题原始数据包，以便保护题库原创测试数据资产。
24. 作为系统管理员（`Admin`），我希望所有受管对象（`Dataset Manifest`、草稿数据包、`Submission` 附件、报告附件与溢出对象）在业务写入时同步登记至 `blob_references` 并与 GC 删除保持行级互斥，`Submission` 附件与报告附件支持长期保留及按策略裁剪超大报告附件（写 `pruned_at` 墓碑回收 Blob 但保留成绩与摘要），周期性 Mark-and-Sweep GC 扫描全部 `blob_objects`（含从未写入引用的孤儿上传对象）且仅安全删除无存活未裁剪引用并超过 1 小时宽限期的对象，以便即使旧孤儿 Blob 触发并发秒传复用也绝不误删并零 JSONB 扫描回收磁盘。

### 四、`Assessment` 组织、策略执行与双阶段安全裁剪

25. 作为 `Assessment Manager`，我希望创建统一的 `Assessment`（覆盖作业与考试）并配置准入模式（`public`、`invite_code`、`roster_only`）、时间窗口（`starts_at`、`ends_at`、个人限时 `duration`）、迟交策略（`reject` / `accept_with_penalty` / `accept_no_penalty` 及 `late_deadline` 与扣分规则）、提交配额（`max_submissions` 与冷却间隔）、多提交聚合策略（`best_score` / `latest_submission`）与双阶段可见性（`during_assessment` / `after_assessment`），以便一套模型灵活覆盖平时作业与限时考试。
26. 作为 `Assessment Manager`，我希望向 `Assessment` 添加 `Assessment Item`（仅允许引用自维护的 `private` 题或任意 `public` 题），指定 `Problem Revision` 绑定、分值权重 `max_points` 及题项级策略覆盖，以便同一道归一化评分的题目能在不同活动中按不同分值复用。
27. 作为 `Student`，我希望通过符合准入条件的 `Assessment` 开启 `Assessment Attempt`，系统按 `min(started_at + duration, ends_at)` 严格计算我的个人有效截止时间，并在提交时自动校验时间窗、迟交规则、冷却间隔与剩余配额（且因 `SystemError` 失败的提交不消耗配额），以便获得清晰公平的作答约束。
28. 作为 `Student`，我希望也能够对任意有权限访问的 `public` 题目发起不隶属于任何 `Assessment` 与 `Assessment Attempt` 的自由练习提交，以便课后自主刷题。
29. 作为 `Student`，我希望在拉取题目详情时 `Panel` 服务端严格依据 `problem_config_schema` 中显式标注的 `x-student-visible: true` 字段投影最小 `public_problem_config`，绝不下发客观题 `answer_key` 或主观题 `reference_solution`，以便从服务端根除答案泄露风险。
30. 作为 `Student`，我希望在查看提交记录、评测报告与下载附件时，`Panel` API 与 `/data/v1/` 数据面鉴权网关均强制执行提交访问权校验与可见性裁剪：活动场景按 `during_assessment` / `after_assessment` 四档策略（`none` / `score_and_verdict_only` / `case_summary` / `full_feedback`）与产物/测试点自身可见性标签（`public` / `hidden` / `after_close`）取更严格交集放行，自由练习场景仅放行 `public`（永不放行 `hidden` 与 `after_close`），任何场景永不下发 `Review Record.internal_note`，以便确保评测反馈严守考试保密边界。
31. 作为 `Assessment Manager` 或 `Assessment Grader`，我希望在活动评阅上下文查看该活动全部提交、全量报告与 `public`/`after_close`/`hidden` 报告产物，以及所引用 `Problem Revision` 的非公开评阅参考字段（如 `reference_solution` 与可选 `grading_notes`），以便无障碍完成助教批改且不越权接触跨作者题目的原始测试数据包。
32. 作为 `Assessment Manager`，我希望查询由主事务同步维护的 `assessment_item_scores` 活动成绩册，并在必要时触发基于不可变 `Evaluation` 与 `Review Record` 的全量投影重建，以便快速导出准确成绩且具备可自愈审计真源。

### 五、客观题与主观简答题评测及人工评阅闭环

33. 作为 `Student`，我希望向客观题（`builtin.objective`，支持单选、多选、填空）提交结构化 `Answer Payload`，由 `Panel` 校验 `answer_payload_schema` 后创建不可变 `Submission` 与首条 `Evaluation`（入库即置为 `active_evaluation_id`），经 `Judge Node` `lightweight` 池 1-RTT 执行 `EvaluateSingleShot` 直接返回 `Accepted` / `Partial` / `WrongAnswer`、归一化得分与逐空 `Score Item` 明细，以便获得秒级客观题反馈。
34. 作为 `Student`，我希望向主观简答题（`builtin.short_answer`）提交包含文本与可选托管附件的 `Answer Payload`（统一承载 `{ schema_version, content, attachments[] }` 且 `Submission` 永久绑定提交时刻的 `Problem Revision`），由 `Judge Node` 在 `lightweight` 池执行字数、格式与附件预检：预检通过则返回 `AWAITING_REVIEW` 与预填 Rubric 草案并立即释放节点槽位，使 `Evaluation` 进入 `AwaitingReview`（顶层 `verdict = null`）；预检失败则直接返回终态 `Completed`（`verdict = WrongAnswer`）且不误入 `AwaitingReview`，以便等待人工评阅期间不占用计算资源且尽早反馈不合格提交。
35. 作为 `Assessment Grader`、`Assessment Manager` 或 `Admin`（以及自由练习场景的 `Problem Maintainer`），我希望针对处于 `AwaitingReview` 的主观简答题提交写入 `kind = initial_review` 的不可变 `Review Record`（支持提交完整覆盖冻结 Rubric 的 `score_item_scores[]`，由服务端以冻结 Rubric 的满分与条目集合为真源校验后按总满分归一化对比 `normalized_score` 一致性），将 `Evaluation` 推进至 `Completed`（`verdict = Graded`）并同事务刷新生效得分与成绩册投影，同时保持原始 `evaluation_reports.report_json` 不可变，以便建立可审计的人工评阅链路。
36. 作为有权限的评阅者，我希望在任意题型 `Evaluation` 进入 `Completed` 后追加 `kind = score_override` 的 `Review Record` 进行事后改分；当仅修改顶层总分而未重填 `score_item_scores[]` 时，读取端组装的生效 `Grade Report` 视图保留最近一次 Rubric 明细作为历史参考并显式标注 `score_overridden_by`，以便成绩册、状态与报告视图严格一致。
37. 作为 `Assessment Manager` 或 `Admin`，我希望在写入 `Review Record` 时能够勾选 `waive_late_penalty = true` 豁免该次提交的活动迟交扣分（而 `Assessment Grader` 被服务端拒绝设置此项）；同时系统硬性禁止 `Assessment Grader` 对本人提交自评，且对 `Assessment Manager` / `Admin` 的自评记录强制标记 `self_review = true`，以便防范权限滥用并留存审计标记。

### 六、控制面调度、租约 Fencing、容错自愈与 `Rejudge`

38. 作为 `Panel` 调度用户，我希望 `Judge Node` 通过 `NodeControlService.Connect` 双向流主动上报三类 `Execution Class`（`lightweight`、`isolated_single`、`heavy_parallel`）容量与可用 Credit，且 `Panel` 仅在可用 Credit 内下发 `Work Unit` 并按四级优先级队列（`interactive_realtime` > `normal_submission` > `single_rejudge` > `batch_rejudge`）配合同级 Per-User 公平轮转与低优先级老化调度，以便单用户刷题或批量重测不会饿死正常提交。
39. 作为系统管理员（`Admin`），我希望调度路由严格区分“两步硬过滤”中的静态能力/总容量兼容集与实时剩余容量：兼容节点满载时仅正常排队等待；仅当全集群无任何满足插件版本 `^major.minor.0`、`required_capabilities` 与总容量要求的在线非 `Draining` 非红线节点时才标记 `unmatchable_since`，滞留超 60 秒进入运维红灯告警，超过可配无匹配等待阈值后兜底转 `Failed (SystemError)`（且已 `Running` 的评测绝不回退 `Pending`），以便准确暴露集群能力缺口而不误杀繁忙排队任务。
40. 作为系统运维者，我希望 `Panel` 每次派发 `Work Unit` 前先 Write-Ahead 持久化 `(node_id, attempt_no, lease_id, Dispatched)`，运行期间依赖 5 秒双向流纯内存心跳批量续约（稳态零数据库写盘），在节点断连或 30 秒 Lease 超时时在同一 `Evaluation` 内递增 `attempt_no` 自动重试（默认最多重试 2 次、共 3 次尝试），并对任何过期 `lease_id` 回报一律回复 `WorkUnitAck(STALE_LEASE)` 并下推 `CancelWorkUnit`，以便在不制造数据库写放大的前提下彻底防脑裂与旧结果覆写。
41. 作为系统运维者，我希望 `Panel` 必须在包含 `work_units`、`blob_references`、`evaluations` 终态跃迁、`evaluation_reports` 与得分投影的数据库事务提交成功后才发送 `WorkUnitAck(ACCEPTED)`，节点在收到回执前保留终态重传缓存并在重连时按 `(lease_id, seq_no)` 幂等重传，以便保证至少一次送达与精确一次落库。
42. 作为系统运维者，我希望 `Panel` 重启后自动加载所有未终态 `Evaluation` 关联的全部 `Work Unit` 并开启 30 秒启动对账宽限窗，根据重连节点 `NodeHello` 上报的在途 `lease_id[]` 回复 `keep_lease_ids` 与 `cancel_lease_ids`，以便重启期间正在运行的评测平滑续接而不重复执行或丢失。
43. 作为 `Admin` 或 `Assessment Manager`（以及自由练习的 `Problem Maintainer`），我希望随时取消处于 `Pending`、`Running` 或 `AwaitingReview` 的 `Evaluation`，且 `CancelWorkUnit` 控制指令不受节点 Credit 约束——即使节点池满、`Draining` 或磁盘红线 `Credit = 0` 仍能即时送达取消，以便及时止损。
44. 作为系统运维者，我希望 `Judge Node` 与 `Panel` 双端校验插件产出的结构化输出不变量（如 `normalized_score ∈ [0, 1]`、合法 `Verdict`、`AwaitingReview` 顶层 `verdict = null`、报告体积上限：超 `4MB` 经内部只读 `ArtifactRef` 溢出保护、超 `64MB` 直接拒收），异常响应归因 `Failed (SystemError)` 并持久化 `≤ 16KB` `DiagnosticSummary`，且按 `Student` / `Problem Maintainer & Assessment Manager` / `Admin` 三级脱敏裁切返回，以便隔离故障插件并防止敏感内部细节泄露给考生。
45. 作为 `Admin` 或 `Assessment Manager`（以及自由练习的 `Problem Maintainer`），我希望发起单条或批量 `Rejudge`：新 `Evaluation` 执行期间原 `active_evaluation_id` 保持不变，仅当新单进入 `Completed` 或 `AwaitingReview` 时原子切换（执行期间若 `Failed` 或 `Canceled` 绝不覆写既有正常结果；已合法切入 `AwaitingReview` 后再被显式取消的新单保持 `Canceled` 而不隐式回滚旧单）；批量 `Rejudge` 接口立即返回 `202 Accepted` 并由持久化 `rejudge_batches` 任务按游标 `50–100` 条/事务异步建单（支持重启断点续跑），默认跳过已有 `Review Record` 的提交且在建单与切换两处均防并发人工评阅竞态，仅当显式传入 `force_override_reviewed = true` 与非空 `reason` 时强制新建并永久保留历史评阅记录，以便安全高效地修复题目或批量重判。

---

## Implementation Decisions

### 1. 模块划分与静态二进制边界
- 系统交付两个 Go 静态二进制：控制面 `simulsys-panel`（`Panel`）与执行面 `simulsys-node`（`Judge Node`），严守 `Panel` 永不执行插件后端代码、单机与多机严格复用同一 gRPC Protobuf 契约与 `Node Credential` 鉴权的硬架构不变量。
- 控制面按清晰内聚模块组织：**协议契约层**（共享 Protobuf 定义与类型）、**持久化与迁移层**（PostgreSQL 16+ / `pgx/v5` / `sqlc` / `go:embed` 前向迁移 / 单活锁）、**认证鉴权与审计层**（三类凭证中间件、两层 RBAC 策略判定、`Audit Log`）、**存储与数据面层**（`BlobStore` 抽象 + `LocalFS` 实现、CAS `Dataset Manifest` 装配器、`/data/v1/` 鉴权网关、`blob_references` 登记与 Mark-and-Sweep GC）、**领域业务与 HTTP API 层**（插件注册、题库与版本、测评活动、提交、人工评阅、`Rejudge` 与成绩册投影）、**控制面调度与租约引擎**（`NodeControlService` gRPC 服务端、内存公平队列、两步硬过滤路由、Fencing Lease 与重启对账、`ValidateProblem` 控制面代理）。
- 执行面按清晰内聚模块组织：**节点控制流客户端**（`Enroll` + `Connect` 双向流、5s 心跳与 Credit 上报、本地终态重传缓存与幂等序号管理）、**三级 `Execution Class` 容量池**（`lightweight` / `isolated_single` / `heavy_parallel` 槽位与配额计量、优雅排空）、**本地数据集只读消费与暂存写回组件**（单机零拷贝 `:ro` 消费与同卷 `staging` 原子提交）、**插件路由与内置 `Problem Plugin` 运行时**（按同一 `ProblemPluginService` 契约挂载 `builtin.objective` 与 `builtin.short_answer`，并执行节点侧输出不变量校验）。

### 2. Protobuf 契约全量定义（Slice 1 冻结）
- 在 Slice 1 一次性定义完整且向后兼容的 `v1` 三组 Protobuf 契约：`NodeControlService`、`ProblemPluginService`（6 个无状态幂等 Unary RPC：`GetManifest`、`ValidateProblem`、`EvaluateSingleShot`、`Plan`、`ExecuteUnit`、`Aggregate`，配合标准 `grpc.health.v1.Health`）与 `HostService`（`RunProcess`、`RunProcessGroup`、`StageFile`、`ReportProgress`、`ExportArtifact`）。Slice 2 落地 `NodeControlService` 的核心流控、派发、取消、回执、对账与 `ValidateProblem`（`PrefetchDataset` 在 Slice 1 冻结线格式契约，实际预热执行留待 Slice 5 远端节点缓存），以及 `ProblemPluginService` 的 `single_shot` + `ValidateProblem` 路径，避免 Slice 3/5 改写协议线格式。
- 以下核心控制面消息契约源自端到端走查原型与总架构规格（经精简保留决策骨架）：

```protobuf
// 来自端到端走查原型与协议冻结的精简核心契约
service NodeControlService {
  rpc Enroll(EnrollRequest) returns (EnrollResponse);
  rpc Connect(stream NodeToPanelMessage) returns (stream PanelToNodeMessage);
}

message NodeToPanelMessage {
  oneof payload {
    NodeHello hello = 1;                       // 能力、插件版本、三池总容量、重连在途 lease_id[]
    CreditAndHeartbeat heartbeat = 2;          // 每 5s：三池可用 Credit + 批量续约 + 内存态遥测
    WorkUnitProgress progress = 3;             // 200ms 短窗合并进度与有界 LogChunk (<=64KB)
    WorkUnitCompleted completed = 4;           // 幂等终态回报 (lease_id, seq_no)
    ValidateProblemResponse validate_resp = 5; // [FP-1] 非评测轻量发布校验回报 (validation_request_id)
  }
}

message PanelToNodeMessage {
  oneof payload {
    PanelWelcome welcome = 1;                  // keep_lease_ids[] 与 cancel_lease_ids[] 对账结果
    DispatchWorkUnit dispatch = 2;             // single_shot / plan / execute_unit / aggregate
    CancelWorkUnit cancel = 3;                 // 不受 Credit 限制，立即取消指定 lease_id
    WorkUnitAck work_unit_ack = 4;             // (lease_id, seq_no, ACCEPTED | STALE_LEASE)
    PrefetchDataset prefetch = 5;              // 可选低优先级数据集预热
    DispatchValidateProblem validate_req = 6;  // [FP-1] 独立非评测 ValidateProblem (validation_request_id, deadline_ms)
  }
}
```

- 传输安全基线：跨主机 `Enroll` 与 `Connect` 强制 TLS（支持可选 mTLS）；仅当 `Panel` 与本地 `Judge Node` 同主机部署经 UDS、`127.0.0.1` 或不暴露至宿主机公网/局域网接口的 Compose 内部私有网络通信时，允许通过显式配置 `local_insecure_transport` 豁免 TLS（监听公网/局域网接口时禁止开启），且无论传输是否启用 TLS，均强制完整 `Enrollment Token` / `Node Credential` 鉴权。

### 3. 核心领域状态机、归一化计分与不可变报告叠加（`FP-3`）
- `Submission` 落库不可变，永久绑定提交时刻对应的 `Problem Revision`，统一承载 `Answer Payload = { schema_version, content (JSON), attachments[] (ArtifactRef[]) }`。`Assessment` 双阶段可见性（`during_assessment` / `after_assessment`）均支持 `none` / `score_and_verdict_only` / `case_summary` / `full_feedback` 四档，默认以 `Assessment` 级配置生效并在 `Assessment Item` 显式配置时以题项级覆盖，活动关闭（超过 `ends_at` 或活动显式结束）时切换至 `after_assessment`。
- `Evaluation` 严格执行 6 态生命周期状态机（源自端到端走查原型精简状态定义），规范 `Verdict` 共 11 个枚举（`Accepted`、`Partial`、`WrongAnswer`、`CompileError`、`TimeLimitExceeded`、`MemoryLimitExceeded`、`OutputLimitExceeded`、`RuntimeError`、`SystemError`、`Skipped`、`Graded`）且与生命周期状态正交；其中 `Skipped` 仅用于 `Stage` / `Case Run`，`Graded` 仅由人工首次 `Review Record` 产生（插件自动执行严禁返回顶层 `Skipped` 或 `Graded`）；当状态为 `Pending` / `Running` / `AwaitingReview` 时，顶层 `verdict` 必须为 `null`：

```mermaid
%% 来自端到端走查原型的 Evaluation 6 态生命周期
stateDiagram-v2
    [*] --> Pending
    Pending --> Running: 首个 Work Unit 派发
    Pending --> Canceled: 管理员取消 / Rejudge 抢占
    Pending --> Failed: 无匹配在线节点等待超期兜底
    Running --> Completed: 自动出分终态
    Running --> AwaitingReview: 插件返回 AWAITING_REVIEW (立即释槽)
    Running --> Failed: 不可恢复故障 / 重试耗尽 (SystemError)
    Running --> Canceled: 取消 / Rejudge 抢占
    AwaitingReview --> Completed: 提交首条 Review Record (initial_review -> Graded)
    AwaitingReview --> Canceled: 管理员取消 / 强制 Rejudge
    Completed --> Completed: 追加 Review Record (score_override)
```

- **不可变报告与 `Review Record` 读取叠加（`FP-3`）**：
  - `evaluation_reports.report_json` 在自动评测或预检结束进入 `Completed` 或 `AwaitingReview` 时仅写入一次且永不原地改写。
  - 追加 `Review Record` 时同事务更新 `evaluations`（如 `AwaitingReview → Completed`、置 `verdict = Graded`、更新 `effective_normalized_score` 与 `latest_review_id`）及 `submissions` / `assessment_item_scores` 得分投影。
  - 生效得分公式：`effective_normalized_score = latest(ReviewRecord).normalized_score ?? auto_normalized_score`；活动得分按 `Assessment Item.max_points` 缩放并应用迟交扣减（最低至 0），若该 `Evaluation` 任一有效 `Review Record` 设 `waive_late_penalty = true` 则迟交扣减归零。
  - `Review Record` 支持可选 `score_item_scores[]`（`{ score_item_id, score, max_score, comment? }`），服务端以冻结 `Problem Revision` 的 `rubric` 定义为唯一真源：校验无重复 `score_item_id`、每一项存在于冻结 Rubric 且完整覆盖全部 Rubric 条目（不允许缺项）、请求携带的 `max_score` 与冻结 Rubric 严格一致且 `0 <= score <= max_score`，再将各分项得分之和除以冻结 Rubric 总满分归一化并与 `normalized_score` 在浮点容差内校验一致性（如 `3/4 + 2/6` 对应总归一化得分 `0.5`）。并发追加 `Review Record` 时在目标 `Evaluation` 行级锁下串行落库并分配每 `Evaluation` 严格单调递增的 `review_seq`（对应事务提交序，不依赖 UUIDv7 排序）以唯一确定 `latest_review_id`。读取端组装生效 `Grade Report` 视图时以 `evaluations.verdict` 与 `evaluations.effective_normalized_score` 为顶层权威值，最新 `Review Record` 含 `score_item_scores[]` 时直接叠加回填，若后续纯标量 `score_override` 未传 `score_item_scores[]` 则保留最近一次带分项明细的 Rubric 记录作参考并标注 `score_overridden_by = latest_review_id`。
- **`active_evaluation_id` 切换与 `Rejudge` 规则**：
  - 每条 `Evaluation` 在创建时在目标 `Submission` 行级锁下分配该 `Submission` 内严格单调递增的 `eval_seq`（不依赖 UUIDv7 排序）；`Submission` 创建时的首条 `Evaluation`（`eval_seq = 1`）在入库同事务即置为 `active_evaluation_id`。
  - `Rejudge` 新建的 `Evaluation` 在执行期间（`Pending` / `Running`）不改动原 `active_evaluation_id`；仅当新 `Evaluation` 进入 `Completed` 或 `AwaitingReview` 且其 `eval_seq` 严格大于当前 `active_evaluation.eval_seq` 时原子切换（防止多个并发 `Rejudge` 乱序完成导致旧重测回滚新重测结果）；若新单在执行期间最终 `Failed` 或 `Canceled`，绝不覆写既有正常 `active_evaluation_id`；若新单已合法切换为 `active_evaluation_id` 并进入 `AwaitingReview`，随后被显式取消则停留在 `Canceled`（不再隐式回滚旧单）。
  - 批量 `Rejudge`（默认 `force_override_reviewed = false`）跳过已有 `Review Record` 的提交：为保证与人工评阅严格串行且检查口径一致，评阅写入与 `Rejudge` 切换均按固定锁序对目标 `Submission` 行加锁，不仅在后台分批建单事务内校验该 `Submission` 下任意 `Evaluation` 是否存在 `Review Record`（`has_review_record`），而且在非强制 `Rejudge` 新单就绪尝试切换 `active_evaluation_id` 的同一事务内再次校验该 `Submission` 下任意 `Evaluation` 是否存在 `Review Record`——若已被人工评阅则保留原 `active_evaluation_id` 不覆写，新单仅作为历史记录留存。仅当具备权限的 `Admin` / `Assessment Manager`（或自由练习 `Problem Maintainer`）显式传 `force_override_reviewed = true` 且非空 `reason` 时允许覆写切换，历史 `Evaluation` 与 `Review Record` 永久保留。
  - 批量 `Rejudge` 接口立即落库 `rejudge_batches` 并返回 `202 Accepted`，后台异步按主键游标每事务原子推进游标并创建 `50–100` 条 `Evaluation` 与初始 `Work Unit`，进程重启可断点续跑。

### 4. PostgreSQL 16+ 持久化模型与写放大防护
- 全库统一使用 PostgreSQL 16+，主键采用应用侧生成的原生 `UUIDv7`；首期零 Redis，内存态运行组件（`EventBroker`、`RateLimiter`、`SessionCache`）全部隔离在清晰 Go 接口后，单活由独立长连接会话级 `pg_try_advisory_lock` 强担保。
- 落地完整核心表边界：
  - 主体与凭证：`users`、`user_identities`（预留外部身份解耦）、`user_sessions`（15 分钟滑动防抖）、`api_tokens`、`node_enrollment_tokens`（短时单次）、`judge_nodes`（凭证仅存哈希）；
  - 插件与题库：`plugins`、`problems`、`problem_revisions`、`problem_maintainers`；
  - 测评活动与成绩投影：`assessments`、`assessment_items`、`assessment_attempts`、`assessment_members`、`submissions`（含同事务维护的生效得分投影列）、`assessment_item_scores`（按 `(assessment_id, user_id, assessment_item_id)` 同事务维护且支持全量重建）；
  - 评测执行与调度：`evaluations`（窄行状态主表，不含大 JSON 列）、`evaluation_plans`（1:1 附表，为 Slice 3 `staged_dag` 预留表结构）、`evaluation_reports`（1:1 附表，`report_json` 硬上限 `4MB`，超 `4MB` 且 `≤ 64MB` 时将完整 JSON 存为 `Panel` 内部只读 `ArtifactRef` 并同步登记 `blob_references`、严禁作为普通用户附件直出、仅由 `Panel` 服务端在执行角色可见性裁剪与 `Review Record` 叠加后提供受控查询，同时在 `report_json` 内保留顶层摘要与 `internal_full_report_ref`；超 `64MB` 直接拒收归因 `Failed (SystemError)`）、`work_units`（仅离散状态跃迁写库，含 `attempt_no`、`lease_id`、`unmatchable_since`、`diagnostic_summary ≤ 16KB`，默认 90 天清理策略仅限所属 `evaluation` 已进入终态的行）、`review_records`（追加式不可变永久保留）、`rejudge_batches`；
  - 数据面与审计：`blob_objects`、`blob_references`（含部分索引覆盖 `(expires_at) WHERE expires_at IS NOT NULL AND pruned_at IS NULL`，所有受管对象随业务事务同步登记）、`audit_logs`（应用层严格 Append-Only）。

### 5. 控制面调度、Fencing 租约、重启对账与 `ValidateProblem`（`FP-1`）
- **三级 `Execution Class` 与两步硬过滤路由**：
  - 每个 `Judge Node` 显式上报 `lightweight`（并发槽位）、`isolated_single`（独占核槽位 + 内存上限）、`heavy_parallel`（多维 `cpu_cores, memory_mb`）三类池总容量与当前可用 Credit。
  - 步骤 A（静态/运行条件兼容集）：在线、非 `Draining`、未触发磁盘红线（红线时节点对外全量 Credit 置 `0`；本期调度器消费并遵循节点心跳上报的红线/归零状态，自动磁盘水位采集与 LRU 淘汰留 Slice 5）、目标插件未熔断、满足 `(plugin_id, ^major.minor.0)` 及全部 `required_capabilities`、且目标池总容量可容纳单元 `resource_budget`。
  - 步骤 B（实时可用容量）：在兼容集中筛选剩余 Credit 满足 `resource_budget` 的节点，按软亲和与空闲率择优派发。
  - 仅当步骤 A 兼容集为空时记录 `unmatchable_since`；滞留 `> 60s` 在 `Panel` 运维状态查询端点暴露 `unmatchable_work_units` 红灯告警（供 Slice 4 运维页渲染），超可配无匹配超时阈值后将该 `Evaluation` 转 `Failed (SystemError)`（已 `Running` 不回退 `Pending`）。
- **四级公平优先级队列**：`interactive_realtime` > `normal_submission` > `single_rejudge` > `batch_rejudge`，同级采用 Per-User 公平轮转并对低优先级应用老化防饿死。
- **Write-Ahead Fencing、提交后回执硬不变量与重启对账**：
  - 派发前先落库 `work_units(node_id, attempt_no, lease_id, Dispatched)`，再发 `DispatchWorkUnit`；`Work Unit` 最终成功执行的 `attempt_no` 记入所产出 `Case Run.dispatch_attempt`。
  - 5s 心跳续约纯内存维护 Lease TTL（默认 `30s`），零 DB 写盘；断连或超期仅在同 `Evaluation` 内递增 `attempt_no`（默认最多重试 2 次、共 3 次）重新入队，宏观保持 `Running`。
  - 控制指令 `CancelWorkUnit` 与 `WorkUnitAck` 均不受节点 Credit 约束。
  - 终态回报按 `(lease_id, seq_no)` 幂等处理：
    - 若该 `(lease_id, seq_no)` 已在 `work_units` 中提交落库（即使所属 `Evaluation` 已终态、且期间发生过 `Panel` 重启），`Panel` 必须识别为已提交重复回报并直接重发 `WorkUnitAck(ACCEPTED)`，绝不重复落库，也绝不误判为 `STALE_LEASE`；
    - 真正过期的 `lease_id` 一律返回 `WorkUnitAck(STALE_LEASE)` 并下推 `CancelWorkUnit`，节点收到 `STALE_LEASE` 后清掉该租约本地重传缓存且不覆写新结果；
    - 首次有效终态必须在包含 `work_units`、`blob_references`、`evaluations`、`evaluation_reports`（若通过校验）及得分投影的数据库事务**成功提交后**才发送 `WorkUnitAck(ACCEPTED)`，节点仅收到 `ACCEPTED`（或 `STALE_LEASE`）后释放本地重传缓存。
  - `Panel` 重启时加载所有未终态 `evaluations` 关联的全部 `work_units` 重建内存调度态，并开启等于 Lease TTL（`30s`）的启动对账宽限窗：节点在 `NodeHello` 中仅上报仍在执行中的 `inflight_lease_ids[]`，由 `Panel` 逐一核验数据库记录回复 `keep_lease_ids[]` 或 `cancel_lease_ids[]`；对于本地已执行完毕、仅处于待回执重传缓存中的终态单元，节点不放入 `inflight_lease_ids[]`，而是在 `NodeHello → PanelWelcome` 握手完成后直接重传 `WorkUnitCompleted(lease_id, seq_no)`，并仅在收到 `Panel` 的 `WorkUnitAck(ACCEPTED)` 或 `WorkUnitAck(STALE_LEASE)` 后丢弃缓存；宽限窗结束后仍未被认领的在途 `Work Unit` 按瞬态故障触发重试。
- **`ValidateProblem` 独立控制面生命周期（`FP-1`）**：
  - 复用 `NodeControlService` 双向流与节点 `lightweight` Credit，但以独立 `validation_request_id` 与 `deadline_ms` 追踪，不写入 `evaluations` 与 `work_units`，不走 `Work Unit` 重试循环。
  - 发布校验启动时锁定并绑定待发布草稿快照（含 `draft_version`、`problem_config` 与 `dataset_digest`）；校验通过后在发布事务内以乐观锁核验草稿版本未被并发修改（已变更则拒绝本次发布并要求重新校验），确保冻结发布的 `Problem Revision` 与送检快照严格一致。
  - 节点断流、超过 `deadline_ms`、插件返回 `TRANSIENT_INFRA_ERROR` 或插件崩溃时，节点立即取消插件 `Context`、归还 `lightweight` Credit（崩溃计入监督器熔断统计接口，外置监督器完整实现留 Slice 3），`Panel` 直接向发布 API 返回可重试系统错误，且超时后的迟到回报绝不得完成版本发布；插件返回配置缺陷或 `PROBLEM_CONFIG_INVALID` 时直接作为发布诊断阻断发布，绝不计入熔断统计。

### 6. `LocalFS` `BlobStore`、单机零拷贝与数据面鉴权网关
- 定义可插拔 `BlobStore` 接口并在 Slice 1 实现 `LocalFS` 后端（默认目录布局：`storage/blobs/<aa>/<bb>/<sha256>`、`storage/datasets/<dataset_digest>/`、`storage/staging/<node_id>/`）。
- **单机零拷贝**：`Panel` 作为 `storage/blobs/` 唯一写者，在构建或重建 `Dataset Manifest` 时以同属主硬链接预装配只读目录 `storage/datasets/<dataset_digest>/`；本地 `Judge Node` 仅以只读权限消费 `storage/blobs/` 与 `storage/datasets/`，写入产物时先落同卷 `storage/staging/<node_id>/` 再交 `Panel` 校验 SHA-256 后原子 `rename` 入 `blobs/`（跨卷自动降级为流式校验拷贝）。
- **数据面 `/data/v1/` 强制鉴权门禁与安全配额**：
  - 所有数据面读写支持流式传输与 HTTP Range，执行端到端流式 SHA-256 + 长度校验；强制执行默认配额（单 `Dataset` `5000` 文件 / `2GB`；单 `report_attachment` `64MB`；单 `Submission` 附件 `50MB`）。
  - `Judge Node` 侧仅凭绑定至具体 `Work Unit` / `ValidateProblem` / `PrefetchDataset` 的短时作用域令牌访问目标 `dataset_digest` 清单内对象或指定产物，严禁跨题遍历；
  - 人类浏览器/客户端侧一律执行两步校验：① 提交访问权校验（本人、`Admin`、所属 `Assessment` 的 `Assessment Manager` / `Assessment Grader`、或自由练习题目的 `Problem Maintainer`）；② 按角色可见性裁剪校验（`Admin`、目标 `Assessment` 的 `Assessment Manager` / `Assessment Grader` 与自由练习场景的该题 `Problem Maintainer` 可访问该提交 `public`/`after_close`/`hidden` 全量报告产物，但不扩展至跨作者原始数据包；普通参与者/`Student` 在活动场景按双阶段可见性策略 ∩ 产物可见性标签取更严格交集放行，自由练习场景仅放行 `public`）。
- **保留策略与两阶段 `deleting` Mark-and-Sweep GC（含并发秒传/重建互斥与崩溃自愈）**：已发布 `Problem Revision` 数据包永久保留；草稿/临时数据包 7 天过期；诊断溢出附件 14 天过期；中间产物终态后 24 小时过期；`Submission` 附件与 `report_attachment` 默认长期保留，支持按策略裁剪超大报告附件（置 `pruned_at` 墓碑回收 Blob 并保留成绩与摘要）；后台周期性 GC 扫描全部 `blob_objects`（含从未写入 `blob_references` 的孤儿上传对象）。为彻底消除“旧孤儿 Blob 并发秒传/同摘要重建写入与 GC 删文件竞态”及“删库后删文件前崩溃留下磁盘孤儿”两类风险，`blob_objects` 维护 `active` / `deleting` 状态并执行两阶段清理：① 标记阶段在事务内对候选 `blob_objects` 加 `FOR UPDATE SKIP LOCKED` 锁、二次确认无存活未裁剪引用且 `created_at < now() - 1h`，将其标记为 `deleting` 并提交（期间同摘要的秒传复用或重建上传在行级锁校验下严禁复用或覆写该路径，需等待清理完成或返回可重试错误）；② 清理阶段幂等删除底层磁盘文件（忽略 `ENOENT`），文件删除确认后再从 `blob_objects` 删除该行；若进程在删文件前崩溃，重启后下一轮 GC 自动续扫 `deleting` 行完成幂等回收。

### 7. 权限矩阵、配置裁剪（`FP-6`）与诊断三级脱敏
- 严格实现总规格 §8.2 的全局 3 角色 + 资源级 3 协作角色矩阵及 `FP-6` 上下文拆分：
  - 题库编排上下文：仅 `Admin` 与该题 `Problem Maintainer` 可读写完整 `problem_config` 与上传/下载原始数据包；
  - 活动评阅上下文：`Admin`、该活动 `Assessment Manager` 与 `Assessment Grader` 可读取所引用 `Problem Revision` 的非 `x-student-visible` 评阅参考字段（如 `reference_solution`、可选 `grading_notes`），但跨作者原始数据包下载权严格限于该题 `Problem Maintainer` 与 `Admin`；
  - 考生视角：`Panel` 依据 `problem_config_schema` 递归提取标注 `x-student-visible: true` 的最小投影 `public_problem_config`（默认拒绝未标注字段；即使父对象或数组已标 `x-student-visible: true`，其内部未标注的嵌套子字段仍必须严格剥离）。
- `DiagnosticSummary`（`≤ 16KB`）严格三级裁切：`Student` 仅见 `SystemError` 安全提示与 `evaluation_id`；`Problem Maintainer` / `Assessment Manager` 对 `PROBLEM_CONFIG_INVALID` 见完整题目错误诊断；`Admin` 见完整尝试时间线、`node_id`/`lease_id` 与脱敏诊断明细。

### 8. 静态内置 `Problem Plugin`（Slice 2 双题型）
- 两类内置插件均在非特权 `Judge Node` 侧以标准 `ProblemPluginService` 契约注册并须由节点配置显式启用（`execution_mode = single_shot`，Tier 0 零沙箱、严禁执行不可信代码，通过 SemVer `^1.0.0` 能力上报 `plugin:builtin.objective@^1.0` 与 `plugin:builtin.short_answer@^1.0`），严禁 `Panel` 进程内直调。两类插件均遵循四层失败语义：用户作答失败走正常 `Verdict`、题目配置缺陷返回不重试的 `PROBLEM_CONFIG_INVALID`、基础设施瞬态错返回 `TRANSIENT_INFRA_ERROR` 走 `Work Unit` 重试预算、取消遵循 `Context` 尽快退出。
- 以下核心配置 Schema 与 `x-student-visible` 裁剪边界源自端到端走查原型（经精简保留核心决策字段）：

```json
// 1) builtin.objective (v1.0.0) problem_config_schema 核心字段（源自走查原型）
{
  "type": "object",
  "required": ["items"],
  "properties": {
    "items": {
      "type": "array",
      "x-student-visible": true,
      "items": {
        "type": "object",
        "required": ["item_id", "kind", "prompt", "points", "answer_key"],
        "properties": {
          "item_id": { "type": "string", "x-student-visible": true },
          "kind": { "enum": ["single_choice", "multi_choice", "fill_blank"], "x-student-visible": true },
          "prompt": { "type": "string", "x-student-visible": true },
          "options": { "type": "array", "x-student-visible": true },
          "points": { "type": "number", "x-student-visible": true },
          "partial_credit": { "type": "boolean", "x-student-visible": true },
          "answer_key": { "description": "默认拒绝，不标注 x-student-visible，永不下发考生" }
        }
      }
    }
  }
}
```

```json
// 2) builtin.short_answer (v1.0.0) problem_config_schema 核心字段（源自走查原型）
{
  "type": "object",
  "properties": {
    "min_words": { "type": "integer", "minimum": 0, "x-student-visible": true },
    "max_words": { "type": "integer", "minimum": 1, "x-student-visible": true },
    "allow_attachments": { "type": "boolean", "x-student-visible": true },
    "max_attachments": { "type": "integer", "minimum": 0, "x-student-visible": true },
    "rubric": {
      "type": "array",
      "x-student-visible": true,
      "items": {
        "type": "object",
        "required": ["id", "label", "max_points"],
        "properties": {
          "id": { "type": "string", "x-student-visible": true },
          "label": { "type": "string", "x-student-visible": true },
          "max_points": { "type": "number", "x-student-visible": true }
        }
      }
    },
    "reference_solution": { "type": "string", "description": "默认拒绝，仅评阅/编排上下文授权可见" },
    "grading_notes": { "type": "string", "description": "可选非公开评阅细则说明，默认拒绝下发考生" }
  }
}
```

- **`builtin.objective` 行为契约**：
  - `ValidateProblem` 校验 `items` 非空、`item_id` 唯一、`points > 0`、单选/多选选项与 `answer_key` 匹配、填空答案非空；不合法返回 `PROBLEM_CONFIG_INVALID`。
  - `EvaluateSingleShot` 逐项比对作答（不满足 `answer_payload_schema` 的提交由 `Panel` 服务端直接 4xx 拒收；合法载荷中缺填项记 0 分；单选精确匹配；多选在 `partial_credit = false` 时仅全对满分，在 `partial_credit = true` 时无错选且漏选按 `选对项数 / 标准答案项数` 折算得分、含任意错选记 0 分；填空支持规范化首尾空白与可选大小写忽略规则），产出逐项 `Score Item`、`raw_score / raw_max_score`、`normalized_score ∈ [0, 1]`，顶层 `Verdict` 按全对 `Accepted` / 部分得分 `Partial` / 零分 `WrongAnswer` 判定，以 `completion_mode = COMPLETED` 1-RTT 返回。
- **`builtin.short_answer` 行为契约**：
  - `ValidateProblem` 校验 `min_words <= max_words`、Rubric 条目 ID 唯一且分值 `> 0`；不合法返回 `PROBLEM_CONFIG_INVALID`。
  - `EvaluateSingleShot` 对文本长度（`min_words` / `max_words`）、格式及 `Answer Payload.attachments`（是否允许附件、数量是否超 `max_attachments`、引用有效性）执行自动预检：预检通过产出预检 `Stage` / `Case Run` 明细与按 `rubric` 预填的 `Score Item` 草案（初始未评分），以 `completion_mode = AWAITING_REVIEW` 返回并立即释放 `lightweight` 槽位；任一预检项失败则直接以 `completion_mode = COMPLETED`、`verdict = WrongAnswer`（`normalized_score = 0`，附预检失败 `Case Run` 明细）终结，**绝不误入 `AwaitingReview`**。

---

## Testing Decisions

### 1. 好测试的原则
- **只测外部行为，不测内部实现细节**：测试断言聚焦 HTTP 响应状态码、JSON 载荷、裁剪后的字段集、成绩册与持久化结果、审计日志记录与 gRPC 协议交互效果；严禁断言内部私有结构体、内存 Map 状态或 SQL 写法。
- **不 mock 核心存储与跨进程协议**：所有集成测试运行在真实 PostgreSQL 16+ 测试库与临时 `LocalFS` 目录之上，并走真实 `Panel ↔ Judge Node` gRPC `NodeControlService` 契约，杜绝内存假仓储或单机直调旁路掩盖事务并发与协议问题。
- **确定性与低耗时**：通过构造入口注入可推进的虚拟 `Clock` 接口，确定性验证 `5s` 心跳、`30s` Lease TTL / 重启宽限窗、`60s` 无匹配红灯、`15min` Session 滑动防抖、`1h` GC 宽限期与迟交时间窗，杜绝脆弱的长时 `Sleep`。

### 2. 测试接缝（已确认）
1. **唯一主测试接缝（覆盖约 85% 场景）：`Panel` 外部 HTTP 边界驱动的同构 `Panel + Judge Node` 端到端闭环**
   - 在测试进程内启动完整 `Panel` 实例（真实 PostgreSQL 16+、迁移、PG Advisory Lock、认证/RBAC、调度器、`LocalFS` 数据面）与真实 `Judge Node` 实例（通过真实 gRPC `NodeControlService` 完成 `Enroll` + `Connect`，挂载静态内置 `builtin.objective` 与 `builtin.short_answer`，消费 `Panel` 预装配只读数据集）。
   - 全程仅通过 `Panel` 外部 HTTP REST API、`/data/v1/` 数据面与 `/healthz` / `/readyz` 探针驱动并校验行为。
2. **协议容错测试接缝（复用既有对外 `NodeControlService` gRPC 契约）**
   - 接入同一套真实 `Panel` + PostgreSQL 测试闭环，将正常节点替换为轻量可控协议测试客户端（Fault-Injecting `Judge Node`），仍通过 `Panel` HTTP API 发起提交/发布/取消/重测，但在 gRPC 边界精确注入断连、延迟、过期 `lease_id`、重复 `(lease_id, seq_no)`、非法 `Grade Report` 与 `Credit = 0` 等边界事件并断言外部状态机结果。
3. **辅助契约表驱动测试（直接复用 `ProblemPluginService` 既定契约）**
   - 针对 `builtin.objective` 与 `builtin.short_answer` 的 `ValidateProblem` / `EvaluateSingleShot` 补充高密度计分规则、空白规范化、非法配置码（`PROBLEM_CONFIG_INVALID`）与字数/附件预检边界用例。

### 3. 核心可测验收矩阵（按模块/行为）
- **底座与单活**：同库双启 `Panel` 验证第二个因 PG Advisory Lock 快速失败；前向迁移幂等；首启引导令牌单次失效；`/healthz` 与 `/readyz` 故障探针准确降级。
- **认证、RBAC 与审计**：三类主体凭证交叉越权全拒；改密/停用即时踢出 `SessionCache`；15 分钟滑动防抖不频繁写库；全量 6 角色矩阵正反向断言（含学生兼任他课 `Assessment Grader`、跨作者 `public` 题无权下原始数据包、`FP-6` 活动评阅上下文可读 `reference_solution`）；高危操作与数据包下载必写 `Audit Log`。
- **数据面、CAS 与 GC**：重复上传同内容文件去重；单机 `storage/datasets/<dataset_digest>/` 只读硬链接预装配与 `rebuild-datasets` 重建；路径穿越/符号链接/超配额被拒；`/data/v1/` 按角色与双阶段可见性交集放行或拒收（含自由练习仅放行 `public`、评阅角色可下全量报告产物但无权下跨作者原始数据包、HTTP Range 与流式 SHA-256 校验）；1h 宽限期内孤儿 Blob（含从未登记引用的上传对象）不被误删、超 1h 后被 Mark-and-Sweep 物理清理且保留未过期引用对象、旧孤儿 Blob 在 `deleting` 期间与并发秒传/同摘要重建互斥不误删新文件、以及 `deleting` 状态崩溃重启后幂等续清，和超大报告附件 `pruned_at` 裁剪墓碑。
- **客观题与主观简答题全闭环**：
  - `builtin.objective`：`x-student-visible` 递归剥离嵌套 `items[].answer_key` → 合法提交 1-RTT 产出 `Accepted`/`Partial`/`WrongAnswer` 与逐空 `Score Item`（含多选部分分与错选零分、缺填项零分、空题组 `ValidateProblem` 返 `PROBLEM_CONFIG_INVALID`）→ `submissions` 与 `assessment_item_scores` 同事务一致；
  - `builtin.short_answer`：剥离 `reference_solution` 与 `grading_notes` → 字数越界或非法附件预检失败直返 `Completed (WrongAnswer)` 不误入 `AwaitingReview` → 预检通过转 `AwaitingReview`（`verdict = null`）并立即归还 `lightweight` Credit → `Assessment Grader` 自评被拒、他人评阅写 `initial_review`（校验无重复 ID、完整覆盖冻结 Rubric、`max_score` 与冻结值一致、归一化得分一致及行锁下 `review_seq` 唯一 `latest` 序）推进 `Completed (Graded)` → 追加纯标量 `score_override` 验证 `report_json` 不可变且读取视图保留历史 Rubric 并标 `score_overridden_by` → `Assessment Grader` 设 `waive_late_penalty` 被拒、`Assessment Manager` 设 `waive_late_penalty = true` 迟交扣分归零且 `internal_note` 永不漏给考生。
- **策略、调度、Fencing 与 `Rejudge`**：
  - 有效截止时间、迟交扣分、`max_submissions`（`SystemError` 不扣配额）、冷却间隔、`best_score`/`latest_submission` 聚合、四档可见性与活动关闭阶段切换、题项级覆盖活动默认策略；
  - 四级优先级队列与同级 Per-User 轮转防饿死；
  - 兼容节点满载不触发无匹配超时 vs 无兼容节点滞留 `> 60s` 运维状态端点红灯并超期转 `Failed (SystemError)`；
  - 断连同 `Evaluation` 内部递增 `attempt_no` 重试（成功尝试号记入 `Case Run.dispatch_attempt`）、`STALE_LEASE` 拒收与下推 `CancelWorkUnit`（节点收到后清缓存不覆写新结果）、事务提交后才发 `WorkUnitAck(ACCEPTED)`、以及完整序列“事务已提交但 ACK 丢失 → `Panel` 重启 → `NodeHello` / `PanelWelcome` 握手（待回执终态不入 `inflight_lease_ids`）→ 节点重传同 `(lease_id, seq_no)` → `Panel` 重发 `ACCEPTED` 不重复落库不误报 `STALE_LEASE`”；
  - `Panel` 停机再以新实例接管同库触发 `30s` 宽限窗 `NodeHello` 对账（`keep_lease_ids` / `cancel_lease_ids`）；
  - 池满/`Draining`/`Credit = 0` 下 `CancelWorkUnit` 与 `WorkUnitAck` 不受 Credit 限制即时下推；
  - `ValidateProblem`（`FP-1`）不写 `evaluations`/`work_units`、不自动重试，断流/超时取消在途调用并返可重试错且迟到回报不得发版，校验期间草稿被并发修改则发布被拒，配置缺陷直接返回诊断不计熔断；
  - 非法 `normalized_score` / 顶层非法 `Skipped` 或 `Graded` / 越界 `report_json`（`> 4MB` 内部只读 `ArtifactRef` 溢出保护且禁止作为普通附件直出、`> 64MB` 拒收）与 `DiagnosticSummary` 三级裁切；
  - 单条与批量 `Rejudge`：`active_evaluation_id` 仅在更大 `eval_seq` 新单进入成功/待评阅时原子切换（执行期间失败/取消保活原结果、多并发重测乱序完成不回滚新结果、已合法切入 `AwaitingReview` 后再取消保持 `Canceled`）、批量 `202` 异步游标原子推进与重启续跑、默认跳过已评阅提交（覆盖“建单前”与“建单后切换前”两类与并发评阅的竞态保护）及 `force_override_reviewed = true` 强制重测。

### 4. 先例（Prior Art）
- 本仓库当前为纯绿地项目，尚无既有自动化测试代码。
- 端到端走查原型（`.scratch/universal-assessment-platform/prototype-end-to-end-walkthrough.html`）中的场景 1（客观题）、场景 2（主观简答题与评阅/重测保护）与场景 6（容错、Fencing、诊断脱敏与 `Rejudge` 保活）及其非法不变量探针，直接作为本规格集成测试的行为先例。

---

## Out of Scope

以下内容明确排除在本次 Slice 1 + Slice 2 实现规格之外，留待后续切片：

- **Slice 3（Tier 1 沙箱与外置插件运行时）**：外置常驻 gRPC/UDS 插件进程监督器与指数退避熔断器、`Host Sandbox Broker` 对 `criyle/go-judge` 边车的 `RunProcess` / `RunProcessGroup` / `FileHandle` 实现、`staged_dag` 多阶段编排执行与 `fail_fast_group` 跨节点早停、官方 Go/Python 插件 SDK 与 `FakeHostService`、OI 编程题与 OI 交互题插件。
- **Slice 4（Web SPA、沙箱 `Plugin UI Slot` 与可观测性产品化）**：TypeScript Web 前端 SPA 与 6 类原生内置 Widget、`/plugin-assets/` CSP 静态托管与沙箱 `iframe` `MessageChannel` Bridge SDK 及 5 秒超时降级、内置可视化运维页（5 类红灯面板）、完整低基数 Prometheus `/metrics` 指标体系、`Docker Compose` 一键交付包与可选 Caddy TLS 配置。
- **Slice 5（Tier 2 重型工具链与多机集群扩展）**：`S3` 兼容 `BlobStore` 与 Pre-signed URL 直传、远端 `Judge Node` 本地 CAS/LRU 双水位淘汰与磁盘红线自动采集、裸机 `systemd` + Rootless Podman/`crun` + OverlayFS 防锁缓存、Verilog/Chisel 仿真题插件与 FST 波形查看器。
- **平台长期排除项**：多租户公有云 SaaS、重型高校教务组织树与 CAS/SAML 深度集成、在线监考防作弊/代码查重、双评仲裁阅卷派单池、AI 大模型自动批改主观题、ACM/IOI 竞赛实时榜单引擎。

---

## Further Notes

- **服务端安全能力提前收口说明**：总架构规格 §13 将 Web SPA、`Plugin UI Slot`、运维可视化页与 `x-student-visible` / `DiagnosticSummary` 产品化整合归入 Slice 4；为确保 Slice 1 + Slice 2 的 API 闭环从首日即满足安全不变量，本期提前交付服务端 `x-student-visible` 默认拒绝投影、数据面可见性门禁、`DiagnosticSummary` 三级脱敏裁切以及供告警验收的最小运维状态 JSON 输出，前端渲染与完整监控指标仍后置至 Slice 4。
- **为 Slice 3 零破坏演进预留的契约钩子**：Slice 1 已将 `ProblemPluginService` 全 6 方法、`HostService` 全原语、`evaluation_plans` 附表及三级 `Execution Class` 资源池计量纳入底座，但 Slice 2 仅激活 `single_shot` 与 `ValidateProblem` 的实际执行路径，避免过度实现未测的 `staged_dag` 执行分支。
- **与后续拆票衔接**：本规格已标注 `Status: ready-for-agent`，后续可直接按依赖拆分为独立的垂直实现票（如数据库迁移与单活底座、认证 RBAC 与审计、LocalFS 数据面与 GC、gRPC 控制面与调度租约、内置双题型插件与端到端验收闭环）。
