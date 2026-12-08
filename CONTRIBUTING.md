# 贡献指南

感谢你对 Simulsys 的兴趣！本文档面向参与开发、调试与代码贡献的开发者，说明本地环境搭建、自动化校验与代码规范。

> 若想先了解系统整体设计与目录分工，请阅读[系统架构概览](docs/architecture.md)。

---

## 1. 开发环境要求

- **Go**：版本以 [`go.mod`](go.mod) 为准（当前为 `go 1.27.3`）。
- **PostgreSQL 16+**：运行完整集成测试时，测试脚手架（`internal/testkit/pg.go`）会为每条测试自动创建独立隔离库，因此连接使用的数据库角色须具备 **`CREATEDB`** 权限。
- **Node.js 24+ 与 `pnpm`（开发/构建 Web SPA、Bridge SDK、插件槽位与 Playwright E2E 时必需）**：仓库采用 `pnpm` workspace 管理 `web/` 下的前端与测试包，运行 `pnpm install --frozen-lockfile` 安装依赖。
- **Python 3.10+（可选，开发 Python SDK 或运行跨语言 E2E 时需要）**：推荐在 `sdk/python/.venv` 创建独立虚拟环境并安装 `pip install -e "./sdk/python[dev]"`（详见 [`docs/agents/dev-env.md`](docs/agents/dev-env.md)）。
- **Buf（可选，修改 `.proto` 时必需）**：
  - `PATH` 中具备 `buf` 即可运行 `buf lint`；
  - 修改 `proto/` 后重新生成 Go 桩代码还需安装 `protoc-gen-go` 与 `protoc-gen-go-grpc`（通过 `buf generate` 执行，无需单独安装 `protoc`）。

### 启动本地测试数据库（Docker 示例）

```bash
# 首次创建容器
docker run -d \
  --name simulsys-pg16 \
  -e POSTGRES_USER=simulsys \
  -e POSTGRES_PASSWORD=simulsys \
  -e POSTGRES_DB=simulsys_test \
  -p 127.0.0.1:55432:5432 \
  postgres:16-alpine

# 确认数据库就绪
docker exec simulsys-pg16 pg_isready -U simulsys -d simulsys_test
```

集成测试默认连接串为：

```text
postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable
```

如需指向其他数据库实例，设置环境变量 `TEST_DATABASE_URL` 即可覆盖。

---

## 2. 运行测试与自动化校验

### Windows（PowerShell）

仓库提供了开箱即用的校验脚本与本地 pre-commit 钩子：

```powershell
# 快速检查：go vet、架构边界守卫（internal/archguard），以及 PATH 存在 buf 时执行 buf lint
.\scripts\check.ps1 -Fast

# 快速单测：快速检查 + Python SDK pytest（就绪时）+ 全量构建 + go test -race -short（自动跳过 PostgreSQL 集成测试）
.\scripts\check.ps1 -Short

# 完整验证：快速检查 + Python SDK pytest（环境就绪时自动运行）+ 全量构建 + PostgreSQL 16+ 全量 go test -race
.\scripts\check.ps1

# 严格 Python 验证（强制要求 Python 3.10+ / grpcio / protobuf / pytest 与跨语言 E2E 通过）
.\scripts\check.ps1 -StrictPython

# Protobuf 漂移检查：重新生成 gen/ 与 sdk/python/src/simulsys/ 并确认无未提交差异
.\scripts\check.ps1 -Fast -ProtoCheck

# 安装本地 Git pre-commit 钩子
.\scripts\install-hooks.ps1
```

### Linux / macOS

运行核心 Go 校验命令（完整 CI 流程含 Python SDK `pytest` 与真实 `go-judge` E2E，详见 [`.github/workflows/ci.yml`](.github/workflows/ci.yml)）：

```bash
buf lint                                     # 若已安装 buf
go vet ./...
go test -count=1 ./internal/archguard
go build ./...
TEST_DATABASE_URL="postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable" \
  go test -race -count=1 -timeout 300s ./...
```

### Web 前端、Playwright E2E 与 Docker Compose 黑盒冒烟

与 [`.github/workflows/ci.yml`](.github/workflows/ci.yml) 中的 `web-unit`、`web-e2e` 与 `compose-smoke` 门禁保持一致：

```bash
# 离线构建 Bridge SDK、预置插件槽位与内嵌 Web SPA，并执行类型检查与 Vitest 单元测试
pnpm -r build
pnpm -r typecheck
pnpm -r test

# 真实 Chromium 浏览器 E2E（连接本地 PostgreSQL 16+，驱动真实 simulsys-panel + simulsys-node）
pnpm --filter @simulsys/e2e test:e2e

# Docker Compose 一键包黑盒冒烟（构建三镜像、验证健康/指标/SPA 及客观题+OI 编程题评测后自动清理）
bash ./scripts/compose-smoke.sh
```

---

## 3. 修改 Protobuf 契约

`proto/simulsys/v1/` 下的 `v1` 协议契约已冻结，遵循向后兼容演进原则。若确需扩展字段或消息：

1. 编辑 `proto/simulsys/v1/*.proto`；
2. 运行 `buf lint` 检查规范；
3. 运行 `buf generate` 同步更新 `gen/` 与 `sdk/python/src/simulsys/` 下的生成代码，并与 `.proto` 修改一同提交。

---

## 4. 代码规范与提交前检查清单

提交 Pull Request 前，请确认以下事项：

- **遵循统一术语**：代码命名、注释、测试与文档请严格遵循 [`GLOSSARY.md`](GLOSSARY.md) 中定义的标准术语，避免混用已标注 `_Avoid_` 的同义词。
- **遵守架构守护与审查准则**：阅读 [`CODING_STANDARDS.md`](CODING_STANDARDS.md)，特别是控制面安全边界（Fail-Closed 审计、服务端推导资源归属与可见性）以及 `Panel` 不得导入 `internal/plugins` 的约束。
- **通过完整 CI 校验**：确保 `go vet`、`internal/archguard`、`buf lint`、全量构建及 `-race` 集成测试全部通过。
- **更新对应文档**：若新增/变更命令行参数、环境变量或面向用户的行为，请同步更新 `docs/` 下对应的唯一权威文档。

更多本地开发细节（如 Windows 沙箱边界、并行交付与 CI 排错约定），可参考 [`docs/agents/dev-env.md`](docs/agents/dev-env.md) 与 [`docs/agents/workflow.md`](docs/agents/workflow.md)。
