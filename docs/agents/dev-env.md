# 本地开发测试环境与校验命令

## 标准校验命令
- **快速检查**（`go vet`、`internal/archguard`，以及 `PATH` 存在 `buf` 时执行 `buf lint`）：
  ```powershell
  .\scripts\check.ps1 -Fast
  ```
- **快速单测检查**（快速检查 + Python SDK `pytest` + 全量构建 + `go test -race -short`；自动跳过依赖 PostgreSQL 的集成测试，适合重构内循环快速反馈，提交验收前仍须跑完整验证）：
  ```powershell
  .\scripts\check.ps1 -Short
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
- **严格 Web 校验**（强制要求本机具备 `pnpm` 与已安装 `node_modules`，执行未引用文件检查、`pnpm -r typecheck` 与 `pnpm -r test`；默认模式在 `node_modules` 存在时自动运行，缺失时跳过提示）：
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
  ```
- **安装本地 pre-commit 钩子**（写入/覆盖 `git rev-parse --git-path hooks` 下的 `pre-commit`，执行 `go vet`、`internal/archguard`、`buf lint`；暂存区触及 Python SDK 时运行 `pytest`，触及 `web/` 时运行 `lint:unused` 与 `pnpm -r typecheck`）：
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

## 工具链与代理协作说明
- **Protobuf**：`buf generate` 同时生成 Go 桩（`gen/`，依赖本地 `protoc-gen-go`、`protoc-gen-go-grpc`）与 Python 桩（`sdk/python/src/simulsys/`，通过 `buf.gen.yaml` 远端插件生成，需联网；不要求另装 `protoc`）。
- **持久化**：统一采用手写 SQL-first 强类型 `pgx/v5` 仓储（按 `ADR-0009`，`sqlc` 为可选）。
- **Windows PowerShell 5.1 与沙箱边界**：串联命令使用 `;` 并检查 `$LASTEXITCODE`（不要使用 `&&` 或 `||`）；沙箱内只读 `git` 命令须加 `-c safe.directory=D:/Documents/code/Simulsys`（或 `-c safe.directory=*`）；写入 `.git/`、连接 PostgreSQL `55432`、调用 Docker、绑定本地回环端口的测试包（如 `broker`、`pluginhost`、`panel/app`、`sdk/go`、`sdk/python`）以及 `buf generate` 远端插件需在沙箱外执行；若沙箱内执行 `go` 命令遇到 `AppData\Local\go-build` `Access is denied`，直接切到沙箱外运行或临时指定工作区内 `GOCACHE`。
- **多工单并行与合并纪律**：
  - 并行重型实现子代理建议控制在 `≤ 2` 个，避免触发突发限流与跨票合并冲突；所有编辑严格限定在各自 worktree 目录内。
  - **子代理交付核验**：采信任意实现子代理声称的完成提交前，主协调者必须运行 `git -C <worktree> rev-parse --short HEAD` 与 `git -C <worktree> diff --stat <base>..HEAD` 核实提交真实存在且非空；避免在单个修复 prompt 中打包跨多技术栈的 10+ 子项，按域拆分以防上下文过载引发提前收尾。
  - **合并与主干历史策略**：若实现子代理已合入当前集成分支最新提交并通过全量 `.\scripts\check.ps1`、且集成分支未产生并发前进，合并阶段执行 `--no-ff` 与 `.\scripts\check.ps1 -Fast -ProtoCheck` 即可；仅在发生真实并发三方合并时重跑全量 `-race` 套件。最终合入 `main` 时，若集成分支保留了 `--no-ff` 拓扑且 `main` 未前进，直接 `git merge --ff-only` 合入（不要对含合并节点的集成分支做扁平 `git rebase main` 以免重复解冲突）；若需要严格线性历史，则在每票合入集成分支时即先 `rebase` 再 `--ff-only`。
  - 后续切片引入新的外部边车/容器依赖时，在探索阶段或首票即补齐最小可复现 Dockerfile 真容器探针，避免将假边车假设延续到收尾阶段。
- **GitHub Actions 与容器冒烟注意事项**：
  - `gh run list --commit` 仅接受 40 位完整 SHA（使用 `git rev-parse HEAD`，勿传短 SHA）；等待运行出现使用有界重试（如最多 6 次），查看失败日志时先按 `--json jobs` 定位失败任务，再对 `--log-failed` 过滤关键报错行或截取尾部，避免灌入完整镜像构建日志。
  - 冒烟脚本校验容器端口、cgroup 或挂载等运行时属性时，优先使用 `docker inspect` 读取结构化字段（如 `HostConfig.PortBindings`），不依赖不同版本 `docker compose` CLI 的退出码细节。
