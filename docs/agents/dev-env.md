# 本地开发测试环境与校验命令

## 标准校验命令
- **快速检查**（`go vet`、`internal/archguard`，以及 `PATH` 存在 `buf` 时执行 `buf lint`）：
  ```powershell
  .\scripts\check.ps1 -Fast
  ```
- **快速单测检查**（快速检查 + Python SDK `pytest`（具备合格 Python 3.10+ 环境时运行，否则跳过提示）+ Web 校验（存在 `pnpm` 与根目录 `node_modules` 时运行，否则跳过提示）+ 全量构建 + `go test -race -short`；自动跳过依赖 PostgreSQL 的集成测试，适合重构内循环快速反馈，提交验收前仍须跑完整验证）：
  ```powershell
  .\scripts\check.ps1 -Short
  ```
- **完整验证**（快速检查 + Python SDK `pytest`（就绪时自动运行）+ Web 校验（`pnpm` 与根目录 `node_modules` 就绪时自动运行）+ 全量构建 + 连接 PostgreSQL 16+ 的全量 `-race` 集成测试含跨语言 Python 外置插件 E2E）：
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
- **严格 Web 校验**（强制要求本机具备 `pnpm` 与根目录已安装 `node_modules`，执行未引用文件检查、`pnpm -r typecheck` 与 `pnpm -r test`；须在默认完整模式或 `-Short` 下使用，单独与 `-Fast` 组合时脚本会在 Web 校验前退出）：
  ```powershell
  .\scripts\check.ps1 -StrictWeb
  ```
- **Web 工作区、Playwright E2E 与 Docker Compose 黑盒冒烟**（对应 CI `web-unit` / `web-e2e` / `compose-smoke`）：
  ```powershell
  pnpm install --frozen-lockfile   # 新建 git worktree 后须先执行（node_modules 不跨 worktree 共享）
  pnpm -r build
  pnpm run lint:unused
  pnpm -r typecheck
  pnpm -r test
  pnpm --filter @simulsys/e2e test:e2e   # 无头 Chromium，workers: 1，不抢前台焦点
  bash ./scripts/compose-smoke.sh        # 构建三镜像并验证非特权 go-judge + 真实 C++/Python3 评测
  docker compose up -d --no-deps --build --wait panel   # 仅重建本地 Panel（保留数据库与卷）
  ```
- **安装本地 pre-commit 钩子**（写入/覆盖 `git rev-parse --git-path hooks` 下的 `pre-commit`，并在 Windows 自动开启 `git config core.longpaths true`；执行 `go vet`、`internal/archguard`，以及 `PATH` 存在 `buf` 时执行 `buf lint`；暂存区触及 `sdk/python/`、`plugins/python_reference/` 或 `testdata/sdk_conformance/` 且找到 `.venv` 时运行 `pytest`；触及 `web/`、`package.json` 或 `pnpm-workspace.yaml` 且存在 `pnpm` 与 `node_modules` 时运行 `lint:unused`、`pnpm -r typecheck` 与 `pnpm -r test`）：
  ```powershell
  .\scripts\install-hooks.ps1
  ```

## Python SDK 本地虚拟环境
创建主仓共享虚拟环境（已纳入 `.gitignore`；`scripts/check.ps1` 与 `pre-commit` 在任何 git worktree 中均会自动回退复用主仓的 `sdk/python/.venv`）：
```powershell
python -m venv sdk\python\.venv; .\sdk\python\.venv\Scripts\pip install -e "./sdk/python[dev]"
```

## PostgreSQL 16+ 测试数据库
集成测试运行在真实 PostgreSQL 16+ 实例上；`internal/testkit/pg.go` 会为每条测试创建独立隔离库，因此连接角色须具备 `CREATEDB` 权限。
- 默认 DSN（可通过环境变量 `TEST_DATABASE_URL` 覆盖）：`postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable`
- 本地 Docker 容器（`simulsys-pg16`，镜像 `postgres:16-alpine`）：
  - 启动已有容器：`docker start simulsys-pg16`
  - 首次创建容器：`docker run -d --name simulsys-pg16 -e POSTGRES_USER=simulsys -e POSTGRES_PASSWORD=simulsys -e POSTGRES_DB=simulsys_test -p 127.0.0.1:55432:5432 postgres:16-alpine`
  - 就绪检查：`docker exec simulsys-pg16 pg_isready -U simulsys -d simulsys_test`

旧版 17 条迁移已合并为新数据库的单个基线。基线之前的开发数据库须由开发者先备份所需数据，再有意重建并重新初始化；旧迁移名称与新基线不匹配是预期错误（迁移器比较名称而非校验和）。不会自动重置或删除数据库，也不应手动改写 `schema_migrations` 来绕过检查。

## Linux Tier 1 真实 `criyle/go-judge` 边车 E2E（本地 Docker）
默认跨平台测试（`.\scripts\check.ps1`）使用讲真实 `go-judge` gRPC 协议的进程内假边车，未设置 `SIMULSYS_GO_JUDGE_ADDR` 时 `TestPanel_RealGoJudge_E2E_*` 会清晰跳过。本地具备 Linux 容器引擎（Docker Desktop Linux 容器 / Linux 原生 Docker）时，可按以下配方拉起带 C/C++/Python 3 工具链与 `-no-fallback` 的真实 `criyle/go-judge` 边车（严格遵循 `ADR-0010` 使用 `--cgroupns=private`，**严禁** `--cgroupns=host`）并跑穿全套真实 cgroup v2 沙箱、SPJ 与双进程交互题 E2E：

```powershell
# 1. 构建含 gcc / g++ / python3 与 -no-fallback 的确定性边车镜像（与 Compose 共享同一 Dockerfile）
docker build -t simulsys-go-judge-ci:local .\docker\go-judge

# 2. 以私有 cgroup namespace 与最小能力集启动边车（禁用 --privileged；确保 simulsys-pg16 同时运行）
docker run -d --name simulsys-go-judge-e2e --cap-add SYS_ADMIN --cap-add SYS_PTRACE --cap-add SYS_CHROOT --cap-add SETUID --cap-add SETGID --cap-add DAC_OVERRIDE --cap-add MKNOD --cap-add SYS_RESOURCE --cap-add KILL --security-opt apparmor=unconfined --security-opt seccomp=unconfined --security-opt systempaths=unconfined --cgroupns=private --shm-size=256m -p 127.0.0.1:5051:5051 -p 127.0.0.1:5050:5050 simulsys-go-judge-ci:local
# 3. 指向真实边车运行 Linux Tier 1 E2E（置 SIMULSYS_STRICT_GO_JUDGE=1 杜绝静默跳过）
$env:TEST_DATABASE_URL = "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable"
$env:SIMULSYS_GO_JUDGE_ADDR = "127.0.0.1:5051"
$env:SIMULSYS_GO_JUDGE_CONTAINER = "simulsys-go-judge-e2e"
$env:SIMULSYS_STRICT_GO_JUDGE = "1"
go test -race -v -count=1 -timeout 240s -run TestPanel_RealGoJudge_E2E ./internal/panel/app

# 4. 清理临时边车容器与环境变量
Remove-Item Env:SIMULSYS_GO_JUDGE_ADDR, Env:SIMULSYS_GO_JUDGE_CONTAINER, Env:SIMULSYS_STRICT_GO_JUDGE -ErrorAction SilentlyContinue
docker rm -f simulsys-go-judge-e2e
```

### 边车能力边界（尽力而为项）
`RunProcessGroup` 的 `grace_period_ms` 与 `SIMULSYS_PIPE_PROXY_CPU` 通过自定义 gRPC 元数据传给边车，真实 `go-judge` 会忽略它们，目前仅进程内假边车可观察到，**不会被真实边车强制执行**；真实边车上仍然生效的是每进程 `clock_limit` 与 `cgroup.kill` 进程树清理。`sandbox_profile` 仅接受空值或 `precision_sandbox`，`toolchain_image` 必须为空（Tier 2 属后续切片）。

## 验收与回归测试定位

规格变更涉及既有行为时，同步核对可能受影响的集成测试：

### 数据库结构变更
- **直接 SQL fixture**：变更表的列、约束或默认值时，搜索受影响表的直接 `INSERT`/`UPDATE` 测试 fixture，并运行包含这些 fixture 的测试包；使用真实 PostgreSQL，确认测试没有因数据库不可用而跳过。

### 题目与草稿管理
- **真实浏览器验收**：题目编排行为变更在合入前运行 `pnpm --filter @simulsys/e2e test:e2e full-role-loop.spec.ts`（先构建 Web 资产并启动 PostgreSQL）。`check.ps1` 的 Web 校验不包含 Playwright；验收记录区分测试文件已修改与浏览器测试实际运行结果，未运行须说明原因。
- **题目草稿校验行为**: `internal/panel/app/panel_problems_test.go`
  - `TestPanel_ProblemDraftRBAC_SchemaValidation_*` - 草稿创建/更新校验
  - 草稿允许不完整 vs 发布要求完整的边界
  - 题目插件切换、模板应用、数据包绑定

### 评测工作流
- **评测调度与执行**: `internal/panel/app/panel_objective_e2e_test.go` 和 `panel_oi_coding_test.go`
  - 端到端评测流程（提交 → 规划 → 执行 → 汇总）
  - 工作单元调度、租约管理、故障重试
  - 跨节点并行与 fail-fast 组

### 数据平面操作
- **数据包上传与 GC**: `internal/panel/app/panel_dataplane_test.go`
  - 数据集上传、暂存、提交与原子 rename
  - Blob 去重、GC 标记/删除与删除竞态
  - 范围读、流式校验与配额

### 安全与审计
- **审计 fail-closed**: `internal/panel/app/panel_audit_fail_closed_test.go`
  - 高危操作必须审计（创建/删除/权限变更）
  - 审计服务为空或审计落库失败时中止事务
  - 数据集导出审计与下载跟踪

### 认证与权限
- **认证与 RBAC**: `internal/panel/app/panel_auth_test.go` 和 `panel_isolation_test.go`
  - 登录/登出、CSRF 保护、会话管理
  - 三主体（用户/节点/数据面）硬隔离
  - 题目/测评维护者与评阅人权限边界

**原则**: 规格改变 API 语义时，须在同一提交中更新测试断言以反映新行为。避免"实现完成"后的测试失败发现周期。

## 工具链与 Windows 沙箱边界
- **Protobuf**：`buf generate` 同时生成 Go 桩（`gen/`，依赖本地 `protoc-gen-go`、`protoc-gen-go-grpc`）与 Python 桩（`sdk/python/src/simulsys/`，通过 `buf.gen.yaml` 远端插件生成，需联网；无需另装 `protoc`）。
- **Windows PowerShell 5.1 与沙箱边界**：
  - 串联命令使用 `;` 并检查 `$LASTEXITCODE`。
  - 沙箱内只读 `git` 命令加 `-c safe.directory=D:/Documents/code/Simulsys`（或 `-c safe.directory=*`）；列举仓库文件优先用 `git -c safe.directory=* ls-files <dir>`，避免 PowerShell 5.1 的 `Get-ChildItem -Recurse` 扫描 `node_modules/` 产生噪声。
  - 以下操作需在沙箱外执行：写入 `.git/`、连接 PostgreSQL `55432`、调用 Docker、绑定本地回环端口的测试包（`broker`、`pluginhost`、`panel/app`、`sdk/go`、`sdk/python`）以及 `buf generate` 远端插件。
  - 沙箱内 `go` 命令遇到 `AppData\Local\go-build` `Access is denied` 时，`scripts/check.ps1` 会自动回退到已 `.gitignore` 的工作区内 `.gocache-tmp/`；单独调用 `go` 时可指定 `$env:GOCACHE = "D:\Documents\code\Simulsys\.gocache-tmp"`。
