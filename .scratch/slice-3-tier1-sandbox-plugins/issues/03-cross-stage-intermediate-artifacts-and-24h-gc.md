# 03: 跨阶段 intermediate 产物（blob / dir_archive）双模式传输、配额与 24h GC 闭环

**What to build:** 打通 `staged_dag` 跨阶段中间产物（`intermediate`）的完整数据面生产、鉴权、传输、物化与回收闭环：上游 `ExecuteUnit` 导出单文件 `blob` 或确定性 `tar.zst` `dir_archive` 产物（单机同卷零拷贝、跨节点流式秒传/上传），`Panel` 按产物用途实施分层配额与 `Evaluation` 终态后 `24h` 过期 GC 登记，下游 `ExecuteUnit` 仅凭精确授权目标摘要的 `sim_data_` 令牌按单机 `:ro` 零拷贝或跨节点 HTTP 流式拉取并安全解包至本地只读路径，实测跨节点 `build → run` 端到端流转。

**Blocked by:** 01: staged_dag 与 HostService Protobuf 契约重构及最小 staged_dag 探针闭环

**Status:** resolved

- [x] **确定性 `dir_archive` 打包与 `ExportArtifact` 双模式上传**：实现 `Judge Node` 侧产物导出组件（供 `HostService.ExportArtifact` 调用），支持单文件 `blob` 与确定性 `tar.zst` `dir_archive`（按相对路径字典序规范化打包、归零易变元数据、硬拒符号链接与设备/特殊文件），严格执行默认配额（单 `intermediate ≤ 512MB`、单次 `Evaluation` 累计 `≤ 1GB`、单 `report_attachment ≤ 64MB`）；配置了共享本地暂存卷时优先走同卷 `staging/commit` 零拷贝提交，否则走受限 `sim_data_` 令牌的 `HEAD` 秒传探测 + `PUT` 流式上传至 `Panel` 数据面，并执行端到端 SHA-256 与长度校验。
- [x] **`Panel` 数据面配额解绑与按 `purpose` 终态校验**：解除 `Panel` 数据面节点上传对 `64MB` 的单一硬钳制，改为按作用域令牌 `MaxUploadBytes` 放行至 `512MB`（满足 `intermediate` 配额），同时在 `WorkUnitCompleted` 终态落库事务中同时放行 `ARTIFACT_PURPOSE_INTERMEDIATE` 与 `ARTIFACT_PURPOSE_REPORT_ATTACHMENT`，按用途分别强校验单 `report_attachment ≤ 64MB`、单 `intermediate ≤ 512MB` 与同一次 `Evaluation` 中间产物累计 `≤ 1GB`，越界或未由当前活跃租约上传的摘要一律以 `INVALID_ARTIFACT_REF` 拒收。
- [x] **`intermediate_artifact` 引用登记与终态 `24h` TTL GC**：上游 `ExecuteUnit` 终态事务同步将导出的 `intermediate` 登记至 `blob_references`（`owner_type = intermediate_artifact`）；当所属 `Evaluation` 进入任一终态（`Completed` / `AwaitingReview` / `Failed` / `Canceled`）时，同事务将该 `Evaluation` 名下全部 `intermediate_artifact` 引用统一设置 `expires_at = finished_at + 24h`；利用虚拟 `Clock` 推进验证 24 小时内引用受保护、超过 24 小时后被既有两阶段 Mark-and-Sweep GC 物理回收且不影响永久保留的 `report_attachment` 与数据集对象。
- [x] **下游 `sim_data_` 令牌精确收窄与安全物化**：`Panel` 派发声明了 `input_artifacts` 的下游 `ExecuteUnit` 时，仅将其声明引用的上游产出 SHA-256（及提交附件）签入 `AllowedBlobSHA256s`；`Judge Node` 在调用 `ExecuteUnit` 前自动将每个 `input_artifacts` 别名物化为本地只读路径（单机 `:ro` 卷命中零拷贝直读，跨节点按令牌经 HTTP `GET` 流式拉取并校验 SHA-256，对 `dir_archive` 安全解包至 `task_work_dir` 只读输入子目录并硬拒路径穿越、绝对路径、硬链接、设备文件与任何符号链接，强制校验解包文件数与总字节上限）；同时向 `Aggregate` 仅传递所有上游 `ArtifactRef` 元数据描述符而不触发任何大文件下载。
- [x] **双节点跨机流转与越权拦截端到端验收**：在真实 `Panel` + 2 台 `Judge Node`（其中一台无本地共享卷、强制走 HTTP 数据面）上跑通“Node A 执行 `build` 导出 `blob` 与 `dir_archive` → Node B 凭作用域令牌拉取物化并执行 `run` → 隐式 `Aggregate` 零下载汇总报告”，并断言 Node B 尝试用同一 `sim_data_` 令牌读取未声明的其他提交或题目 Blob 时返回 `403 Forbidden`，且恶意构造含 `../` 或符号链接的 `dir_archive` 被节点安全拦截。

## Comments

- 已合入集成分支 `slice-3-tier1-sandbox-plugins`（`0947126`，原始实现 `aa46ea1`；审查去重清理 `2078861`）。完成确定性 `tar.zst` `dir_archive` 与 `blob` 双模式导出/物化、数据面 `512MB`/`1GB` 配额与按用途来源校验、`intermediate_artifact` 终态 `24h` TTL GC 以及双节点跨机流转与 403/路径穿越/符号链接拦截验证。
