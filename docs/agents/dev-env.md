# 本地开发测试环境与校验命令

## 标准校验命令
- **快速检查**（`go vet`、`internal/archguard`，以及 `PATH` 存在 `buf` 时执行 `buf lint`）：
  ```powershell
  .\scripts\check.ps1 -Fast
  ```
- **完整验证**（快速检查 + Python SDK `pytest`（本机有合格 Python 3.10+ 环境时自动运行，否则跳过提示）+ 全量构建 + 连接 PostgreSQL 16+ 的全量 `-race` 集成测试含跨语言 Python 外置插件 E2E）：
  ```powershell
  .\scripts\check.ps1
  ```
- **严格 Python 校验**（强制要求本机具备 Python 3.10+ 与 `grpcio`/`grpcio-health-checking`/`protobuf`/`pytest`，置 `SIMULSYS_STRICT_PYTHON=1`，缺失时直接失败；适用于严格本地验证与 CI 强门禁）：
  ```powershell
  .\scripts\check.ps1 -StrictPython
  ```
- **Protobuf 漂移检查**（要求 `PATH` 存在 `buf`，重新生成 `gen/` 与 `sdk/python/src/simulsys/` 并在 `git status --porcelain` 存在变更时失败）：
  ```powershell
  .\scripts\check.ps1 -Fast -ProtoCheck
  ```
- **安装本地 pre-commit 钩子**（写入/覆盖 `git rev-parse --git-path hooks` 下的 `pre-commit`，执行 `go vet`、`internal/archguard`，以及 `PATH` 存在 `buf` 时执行 `buf lint`）：
  ```powershell
  .\scripts\install-hooks.ps1
  ```

## PostgreSQL 16+ 测试数据库
集成测试运行在真实 PostgreSQL 16+ 实例上；`internal/testkit/pg.go` 会为每条测试创建独立隔离库，因此连接角色须具备 `CREATEDB` 权限。
- 默认 DSN（可通过环境变量 `TEST_DATABASE_URL` 覆盖）：`postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable`
- 本地 Docker 容器（`simulsys-pg16`，镜像 `postgres:16-alpine`）：
  - 启动已有容器：`docker start simulsys-pg16`
  - 首次创建容器：`docker run -d --name simulsys-pg16 -e POSTGRES_USER=simulsys -e POSTGRES_PASSWORD=simulsys -e POSTGRES_DB=simulsys_test -p 127.0.0.1:55432:5432 postgres:16-alpine`
  - 就绪检查：`docker exec simulsys-pg16 pg_isready -U simulsys -d simulsys_test`

## 工具链说明
- **Protobuf**：使用 `buf generate` 生成 Go 桩代码；`PATH` 中需具备 `buf`、`protoc-gen-go` 与 `protoc-gen-go-grpc`（`buf.gen.yaml` 不要求本机另装 `protoc`）。
- **持久化**：统一采用手写 SQL-first 强类型 `pgx/v5` 仓储（按 `ADR-0009`，`sqlc` 为可选）。
- **Windows PowerShell 5.1**：串联命令使用 `;` 并检查 `$LASTEXITCODE`，不要使用 `&&` 或 `||`。
- **跨 Harness 交接**：在 Antigravity 与 `omp` 等不同代理环境间切换前，使用 `/handoff` 技能记录当前基线 SHA、已完成工单与有效豁免项。
