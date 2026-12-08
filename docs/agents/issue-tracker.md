# Issue 追踪器：本地 Markdown

本仓库的规格与工单以本地 Markdown 文件存放在 `.scratch/` 下。

## 约定

- 每个特性一个目录：`.scratch/<feature-slug>/`
- 规格文件：`.scratch/<feature-slug>/spec.md`
- 实现工单：每票独立文件 `.scratch/<feature-slug>/issues/<NN>-<slug>.md`，从 `01` 顺序编号，绝不合并为单一汇总文件
- 分诊/进度状态记录在每个工单顶部的 `Status:` 行（角色字符串见 [triage-labels.md](triage-labels.md)）
- 评论与验收记录追加在文件底部的 `## Comments` 标题下

## 技能要求“发布到 issue 追踪器”时

在 `.scratch/<feature-slug>/` 下创建对应文件（目录不存在时自动创建）。

## 技能要求“获取相关工单”时

直接读取引用路径下的对应 Markdown 文件。

## Wayfinding 约定（供 `/wayfinder` 使用）

- **Map**：`.scratch/<effort>/map.md`（包含 Notes / Decisions-so-far / Fog）
- **子工单**：`.scratch/<effort>/issues/NN-<slug>.md`，顶部通过 `Type:` 记录类型（`research`/`prototype`/`grilling`/`task`），`Status:` 记录 `claimed`/`resolved`
- **阻塞关系**：顶部 `Blocked by: NN, NN`；当所列工单全部为 `resolved` 时解除阻塞
- **前沿（Frontier）**：扫描 `.scratch/<effort>/issues/` 中未关闭、未阻塞且未认领的工单，按编号优先
- **认领（Claim）**：开始工作前将 `Status:` 更新为 `claimed` 并保存
- **关闭（Resolve）**：在 `## Answer` 下追加结论、置 `Status: resolved`，并在 `map.md` 的 Decisions-so-far 追加上下文指针（摘要 + 链接）
