## 代理工作流导航

- **探索、设计、命名或修改代码与文档前**：先阅读 [docs/agents/domain.md](docs/agents/domain.md)（核对 `GLOSSARY.md` 术语与相关 `docs/adr/`，显式标出 ADR 冲突）。
- **编写实现、涉及安全/切片边界、核对已接受例外或代码审查前**：先阅读 [CODING_STANDARDS.md](CODING_STANDARDS.md)。
- **搭建本地环境、安装钩子、运行测试/校验脚本、Web/Playwright E2E、Docker 冒烟、Protobuf 生成或真实 `go-judge` 边车 E2E 前**：先阅读 [docs/agents/dev-env.md](docs/agents/dev-env.md)（含 Windows 沙箱边界）。
- **拆分并行子代理/多 worktree、核验交付、合并分支、引入新外部边车/容器依赖，或用 `gh` / `docker inspect` 排查 CI 与容器冒烟前**：先阅读 [docs/agents/workflow.md](docs/agents/workflow.md)。
- **读写 `.scratch/` 规格与工单、设置分诊状态或执行 `/wayfinder` 前**：先阅读 [docs/agents/issue-tracker.md](docs/agents/issue-tracker.md)（分诊标签映射见 [docs/agents/triage-labels.md](docs/agents/triage-labels.md)）。
