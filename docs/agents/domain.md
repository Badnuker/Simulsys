# 领域文档约定

本仓库采用单上下文领域布局，探索、设计与修改代码库时统一消费以下权威文档。

## 探索前必读

- **[GLOSSARY.md](../../GLOSSARY.md)**：项目唯一权威术语表。
- **[docs/adr/](../adr/)**：阅读与当前改动区域相关的架构决策记录（ADR）。

## 术语一致性

- 在工单标题、设计方案、假设、类型、API 与测试命名中，统一使用 [GLOSSARY.md](../../GLOSSARY.md) 定义的标准术语，替换掉其中标注为 `_Avoid_` 的同义词。
- 遇到词汇表尚未覆盖的概念时，先审视是否为既有概念的别名；确属新概念缺口时，通过 `/domain-modeling` 补齐。

## 跨边界共享契约位置

- `Panel` 禁止导入 `plugins/` 与 `sdk/go/`，`plugins/` 禁止导入 `internal/`（由 `internal/archguard` 强制）。双方共享的纯数据契约须放在中立顶层包（如 `oicases/`），并同步添加到 `docker/{panel,judge-node}/Dockerfile`。

## 显式标出 ADR 冲突

方案或实现与既有 ADR 存在冲突时，显式标出冲突并给出重新审视的理由，而非静默覆盖：

> _与 ADR-XXXX 存在冲突，但值得重新审视的原因如下……_
