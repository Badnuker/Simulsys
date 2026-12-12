# 编码与审查准则（Review Guide）

本文档仅记录 `/code-review` 阶段需要人工/模型把关的**判断准则**。可确定性校验的机械规则已固化在 `internal/archguard/guard_test.go`、`scripts/check.ps1` 与 `.github/workflows/ci.yml` 中。

## 1. 审查修复纪律
- **修复根因不变量，保持规格默认行为完整**：解决安全或并发问题时，不得关闭规格要求的默认行为（例如单机同卷零拷贝暂存原子 `rename`），也不得通过删除既有回归断言来消警。
- **二次复审锚定到修复前提交**：对上一轮审查的修复做复核时，将 `/code-review` 的固定点锚定在修复前单个提交（`<pre-fix>`），确保聚焦验证修复效果与新回归，避免反复全库重审。

## 2. 切片范围纪律
- **未来切片能力仅保留在契约层**：严格遵守各切片规格的 `Out of Scope` 边界。为后续切片预留的线格式、表结构与接口契约保持冻结；运行时入口须显式校验并拒绝未激活枚举或非空取值（返回 `InvalidArgument`/`Unimplemented`），不得静默忽略或回落到当前切片路径。
- **对外文档随切片与能力变更同步**：切片收尾或对外可见能力、题型插件、校验命令与路线图状态发生变更时，同步核对并更新 `README.md`、`docs/user-guide.md`、`docs/architecture.md` 与 `CONTRIBUTING.md`，不得遗留过时的「规划中」描述或旧命令示例（环境变量与目录树/死链已由 `internal/archguard` 机械守护）。

## 3. 控制面安全边界
- **强制审计 Fail-Closed**：高危控制面写操作与原始数据包导出必须要求 `AuditService` 非空，且审计落库失败时立即中止或回滚事务。
- **服务端推导归属与可见性**：节点侧上传、暂存提交与评测完成产物必须由当前存活的已认证租约或评测上下文推导归属与可见性；人类提交附件上传必须由已认证用户主体推导归属并由服务端固定可见性，绝不信任调用方传入的 owner 字段。
- **领域常量统一**：分支判定权限或写入审计事件时，统一使用共享常量（`store.AssessmentRole*`、`rbac.SubmissionRole` 类型的 `rbac.SubmissionRole*`、`auth.AuditAction*`）。
- **系统级故障不伪装为普通 `CaseRun`**：外置或内置插件遭遇不可恢复基础设施/系统异常（如交互器非用户早退所致意外崩溃）时，须返回 `StructuredError` 中止当前单元以驱动 `Evaluation` 进入 `Failed (SystemError)`，不得将其作为正常 `CaseRun` 流入 `Aggregate`。
- **可视化配置编辑器 Schema 保真**：面向 `problem_config_schema` 的可视化表单在 `read -> edit -> serialize` 往返中须无损保留既有字段与互斥错误（保留冲突分支交由校验器提示），对空白草稿 `{}` 缺失的必填项以占位提示呈现而非伪造默认值，并确保所有已配置数据路径（含数据包中已失效路径）均可见可移除。
- **草稿与数据集的跨层一致性**：审查编辑、保存、发布和回滚时，核对事务边界、并发版本来源、失败后的持久状态，以及重新打开和并发编辑时的行为；确保文件与配置不会部分提交或覆盖更新。
- **快照读一致性**：关联读取多文件或保存后刷新摘要时，须锚定同一 `dataset_digest` 并核对返回摘要；摘要加载失败须显式阻断依赖清单的变更操作，而非回落为空集合。
- **导入/导出对称性**：打包导出附加的控制文件（如 `dataset.json`）在导入路径冲突检查与配额边界下必须可无损往返重导。

## 4. 已接受例外与延期清单
- **持久化层（`ADR-0009`）**：Slice 1–2 在 `internal/panel/store/` 统一采用手写 SQL-first 强类型 `pgx/v5` 仓储，`sqlc` 代码生成为可选项而非强制要求。
- **双端低基数 Prometheus `/metrics`**：已在 `Panel`（默认 `127.0.0.1:2079/metrics`）与 `Judge Node`（默认 `127.0.0.1:2080/metrics`）独立 Registry 上线（支持 `SIMULSYS_OPS_BEARER_TOKEN` 常数时间 Bearer 保护），严格禁止 `submission_id`、`evaluation_id`、`work_unit_id`、`problem_id`、`user_id`、`assessment_id`、`lease_id` 等高基数标签（见 `ADR-0010`）。
- **手动触发 GC 端点**：`POST /api/v1/admin/blobs/gc` 为管理运维与确定性 GC 验收有意保留。
- **`internal/node/runner` 包名**：Slice 1–2 保持现有包名不变以避免无谓的跨包导入扰动；后续新增节点子组件须遵循 `GLOSSARY.md` 术语。
- **第一方 `plugin.oi_coding` 原生出题工作台（`ADR-0008` / `ADR-0002` 边界细化）**：因编程题出题深度耦合宿主 `statement_md`、`Dataset Manifest` 自动配对与 `x-student-visible` 预览，宿主 SPA 为第一方 `plugin.oi_coding` 提供专用原生 LibreOJ 风格四标签出题工作台，详见 [ADR-0008](docs/adr/0008-sandboxed-plugin-ui-slots-and-host-proxied-bridge.md) 的 `Amendments / Clarifications`。第三方 `Plugin Package` 自定义 `Plugin UI Slot` 仍严格隔离于 `sandbox="allow-scripts"` `iframe`，且浏览器端编程题提示仅作建议性 UX，`Panel` 仍零执行插件后端代码、`Judge Node` 的 `ValidateProblem` 仍为唯一发布权威门禁。

## 5. 规格变更与测试同步

- **行为改变须同步更新测试断言**：规格明确改变既有 API 语义时（如从"严格校验"改为"宽松草稿校验"），须在同一提交中：
  1. 实现新行为
  2. 更新受影响测试的断言以反映新预期
  3. 保留发布门槛等关键约束的测试覆盖
  
- **测试失败的两类原因**：
  - **回归**：非预期的破坏 → 修复实现
  - **预期变更**：规格要求的行为改变 → 更新测试断言并在提交信息中说明
  
- **查找受影响测试**：规格变更前参考 `docs/agents/dev-env.md` 中"验收与回归测试定位"章节，定位可能受影响的集成测试文件。
