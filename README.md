# Simulsys

自托管优先的通用测评平台：将中心控制面（`Panel`）与分布式执行面（`Judge Node`）通过结构化 gRPC Protobuf 契约和可扩展的 `Problem Plugin` 接口解耦。

## 架构与当前范围（Slice 1 + Slice 2）

Simulsys 交付两个 Go 二进制程序，底层统一收敛至单一 **PostgreSQL 16+** 数据库（首期零 Redis）与可插拔 `BlobStore`（`LocalFS`）：

- **`simulsys-panel`（`Panel`）**：
  - 启动时通过独立长连接获取 PostgreSQL 会话级 Advisory Lock 强保证单活（锁丢失立即停机 Fail-Closed），支持内嵌前向 SQL 迁移（原生 `UUIDv7` 主键）以及物理三面端口隔离（`:2077` 业务与数据面、`:2078` 节点控制面 gRPC、`127.0.0.1:2079` 本机运维探针 `/healthz` 与 `/readyz`）。
  - 三类主体凭证硬隔离（`HumanSession` Cookie + CSRF + 15 分钟滑动续期防抖、作用域受限 `PersonalAPIToken`、仅存哈希的 `Node Credential`），两层最小 RBAC（全局 `Admin` / `Instructor` / `Student` + 资源级 `Problem Maintainer` / `Assessment Manager` / `Assessment Grader`），以及 Fail-Closed 追加式 `Audit Log`。
  - 文件级 CAS `Dataset Manifest`、单机同卷零拷贝硬链接数据集预装配（`storage/datasets/<digest>/`）与原子暂存提交（`storage/staging/<node_id>/`）、强制鉴权的 `/data/v1/` 数据面网关，以及两阶段 `deleting` Mark-and-Sweep GC。
  - 四级公平优先级调度器（含同级 Per-User 轮转与老化）、Write-Ahead Fencing 租约、5 秒纯内存心跳续约、30 秒重启对账宽限窗、不受 Credit 约束的 `CancelWorkUnit`、独立发布校验 `ValidateProblem`（FP-1）、不可变 `Grade Report` 与 `Review Record` 读取叠加（FP-3）、统一 `Assessment` 策略与成绩册投影，以及带已评阅双阶段保护的单条/批量 `Rejudge`。
- **`simulsys-node`（`Judge Node`）**：
  - 非特权执行二进制，在 `127.0.0.1:2080` 暴露 `/healthz` 与 `/readyz`，收到 `SIGTERM` 时将可用 Credit 置 `0` 并在 `drain_timeout` 内优雅排空。
  - 通过 `NodeControlService`（`Enroll` + `Connect`）接入 `Panel`，维护三类 `Execution Class` 容量池（`lightweight`、`isolated_single`、`heavy_parallel`），并以标准 `ProblemPluginService` 契约挂载需显式配置启用的静态内置插件：
    - `builtin.objective`（客观题：单选、多选、填空）
    - `builtin.short_answer`（主观简答题：自动预检 + `AwaitingReview` + Rubric 人工评阅/改分）

## 前置依赖

- **Go**（`go.mod` 指定 `go 1.27.3`）
- **PostgreSQL 16+**（运行集成测试时，数据库角色需具备 `CREATEDB` 权限以创建隔离测试库）
- **Buf**（`PATH` 中具备 `buf` 可运行 `buf lint`；生成 Protobuf 桩代码还需 `protoc-gen-go` 与 `protoc-gen-go-grpc`）

## 快速开始

### 构建二进制
```powershell
go build ./cmd/simulsys-panel
go build ./cmd/simulsys-node
```

### 启动 Panel（单机本机示例）
```powershell
# 可选：显式执行数据库迁移（默认启动时也会自动迁移，除非传入 --skip-auto-migrate）
.\simulsys-panel.exe migrate --database-url "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable"

# 启动 Panel（回环明文 gRPC 须显式传入 --local-insecure-transport；跨主机必须启用 TLS）
# 首启引导 Enrollment Token 必须以 sim_enroll_ 开头，且仅在数据库尚无引导令牌与 Judge Node 时写入
.\simulsys-panel.exe `
  --database-url "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable" `
  --http-addr "127.0.0.1:2077" `
  --control-addr "127.0.0.1:2078" `
  --ops-addr "127.0.0.1:2079" `
  --storage-dir ".\storage" `
  --local-insecure-transport `
  --bootstrap-enrollment-token "sim_enroll_local_bootstrap_example"
```

`simulsys-panel` 支持的子命令：`migrate`、`bootstrap-admin`、`rebuild-datasets`。

### 启动 Judge Node（单机本机示例）
```powershell
# --data-dir 与 --staging-dir 会纳入 /readyz 可访问性检查；原子暂存提交接口由 Panel 的 /data/v1/ 提供
.\simulsys-node.exe `
  --panel-addr "127.0.0.1:2078" `
  --ops-addr "127.0.0.1:2080" `
  --work-dir ".\node-work" `
  --data-dir ".\storage\datasets" `
  --staging-dir ".\storage\staging" `
  --node-name "local-node-1" `
  --enrollment-token "sim_enroll_local_bootstrap_example" `
  --enabled-plugins "builtin.objective,builtin.short_answer" `
  --local-insecure-transport
```

## 验证与自动化检查

```powershell
# 快速检查（go vet、架构边界守卫，以及 PATH 存在 buf 时执行 buf lint）
.\scripts\check.ps1 -Fast

# 完整验证（快速检查 + 全量构建 + 连接 PostgreSQL 16+ 的全量 go test -race 套件）
.\scripts\check.ps1

# 安装本地 Git pre-commit 钩子
.\scripts\install-hooks.ps1
```

PostgreSQL Docker 容器启动、`TEST_DATABASE_URL` 配置与 Protobuf 代码生成详见 [docs/agents/dev-env.md](docs/agents/dev-env.md)。

## 核心文档导航

- [GLOSSARY.md](GLOSSARY.md) — 项目权威领域词汇表
- [docs/adr/](docs/adr/) — 架构决策记录（`ADR-0001` ～ `ADR-0010`）
- [CODING_STANDARDS.md](CODING_STANDARDS.md) — 代码审查判断准则与 Slice 1–2 已接受豁免清单
- [docs/agents/dev-env.md](docs/agents/dev-env.md) — 本地开发测试环境与校验命令
- [proto/simulsys/v1/](proto/simulsys/v1/) — 已冻结的 `v1` Protobuf 契约（`NodeControlService`、`ProblemPluginService`、`HostService`）
