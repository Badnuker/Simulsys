## 代理工作流导航

### Issue 追踪器

本仓库的规格与工单均以本地 Markdown 文件保存在 `.scratch/<feature-slug>/` 下。详见 `docs/agents/issue-tracker.md`。

### 分诊标签（Triage labels）

采用五类标准分诊角色标签（`needs-triage`、`needs-info`、`ready-for-agent`、`ready-for-human`、`wontfix`）。详见 `docs/agents/triage-labels.md`。

### 领域文档

采用单上下文布局（仓库根目录的 `GLOSSARY.md` 与 `docs/adr/`）。详见 `docs/agents/domain.md`。

### 开发环境与自动化校验

运行测试、校验脚本或生成 Protobuf 代码前，先阅读 `docs/agents/dev-env.md`。
