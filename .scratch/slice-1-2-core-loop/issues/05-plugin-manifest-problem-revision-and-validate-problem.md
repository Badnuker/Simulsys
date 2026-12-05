# 05: Plugin Manifest 管理、题库、Problem Revision、配置裁剪与 ValidateProblem (FP-1)

**What to build:** 打通“插件双端显式注册启用 → 建题与 CAS 数据包管理 → 节点动态发布校验（`ValidateProblem`） → 冻结不可变 `Problem Revision` → 考生视角最小配置安全裁剪”的完整题库闭环，严守 `Panel` 永不执行插件后端代码、资源级 `Problem Maintainer` 权限隔离与默认拒绝 `x-student-visible` 裁剪红线。

**Blocked by:** 03: LocalFS BlobStore、文件级 CAS Dataset Manifest 与两阶段 deleting GC；04: Protobuf v1 契约、Judge Node 注册接入、双向控制流与节点运维

**Status:** resolved

- [x] **`Plugin Manifest` 双端显式管理与只读摘要**：`Admin` 可在 `Panel` 显式注册、启停与卸载 `Plugin Manifest`（校验 `plugin_api_version` 与 Draft 2020-12 JSON Schema 合法性，全部操作写 `Audit Log`）；`Judge Node` 须通过显式配置启用对应内置插件（编译进二进制不等于自动启用或上报能力）；`Instructor` 仅可只读查看已启用插件及节点 `Node Capability` 摘要，无权管理插件。
- [x] **题库草稿与 `Problem Maintainer` 两层 RBAC**：`Instructor` 创建新 `Problem`（默认 `private`，可切换 `public`）时自动获授该题 `Problem Maintainer`；可授权或撤销其他用户的 `Problem Maintainer` 角色（写 `Audit Log`）；未获授权的其他 `Instructor` 或 `Student` 不可查看或修改私有草稿；保存草稿时 `Panel` 依据 `problem_config_schema` 执行服务端 JSON Schema 强校验。
- [x] **CAS 数据包绑定与原始数据包下载审计**：`Problem Maintainer` 与 `Admin` 可向题目草稿上传并绑定不可变 `Dataset Manifest`（触发单机 `storage/datasets/<dataset_digest>/` 只读硬链接预装配），并在题库编排上下文经鉴权数据面下载原始测试数据包（每次下载强制写入 `Audit Log`）；`Judge Node` 仅凭绑定到当前 `ValidateProblem` 的短时作用域令牌访问目标 `dataset_digest` 清单内对象，严禁跨题遍历。
- [x] **`ValidateProblem` 独立控制面请求（`FP-1`）**：发布 `Problem Revision` 前，`Panel` 锁定当前草稿快照（`draft_version`、`problem_config`、`dataset_digest`）并经 `NodeControlService` 双向流与节点 `lightweight` Credit 下发 `DispatchValidateProblem`（带 `validation_request_id` 与 `deadline_ms`），绝不写入 `evaluations` 与 `work_units` 表，也不走 `Work Unit` 重试循环；本票通过真实 `NodeControlService` gRPC 边界上的可控协议测试节点验证全部 `FP-1` 路径（首个生产内置插件 `builtin.objective` 的真实发版验收随 #06 落地）。
- [x] **`ValidateProblem` 故障与竞态语义验收**：插件返回配置缺陷或 `PROBLEM_CONFIG_INVALID` 时阻断发布并返回结构化诊断（不计入熔断统计）；节点断流、超 `deadline_ms`、返回 `TRANSIENT_INFRA_ERROR` 或崩溃时节点立即取消插件 `Context`、归还 `lightweight` Credit 并由 `Panel` 返回可重试系统错误；超期后的迟到回报绝不得完成发版；校验期间草稿若被并发修改导致 `draft_version` 变更，发布事务以乐观锁拒绝发版，杜绝“校验 A 却发布 B”。
- [x] **不可变 `Problem Revision` 与防硬删归档**：校验通过后冻结生成版本号单调递增的不可变 `Problem Revision`（固化题面、`plugin_id`、`plugin_version`、`problem_config`、`dataset_digest`、默认评分配置，写 `Audit Log`）；已发布版本支持归档，已被引用（预留引用检查）的版本严禁硬删除。
- [x] **`x-student-visible` 递归默认拒绝裁剪**：面向考生视角读取公开 `Problem Revision` 时，`Panel` 服务端严格按 `problem_config_schema` 递归投影标注了 `x-student-visible: true` 的最小 `public_problem_config`；即使父数组/父对象标注可见（如 `items`），其内部未标注的嵌套敏感子字段（如 `items[].answer_key`）仍严格剥离绝不下发。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`8bfdae4`）；审查修复 `3fd8873`。插件清单、题目版本、原始数据包授权和独立发版校验定向回归通过。
