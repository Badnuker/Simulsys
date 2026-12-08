# Simulsys

**专为高校课程作业、实验课、社团训练与校内比赛打造的开源自托管通用测评平台。**

Simulsys 致力于用一套轻量化平台统一承载多种题型的布置、作答、自动评测与人工评阅——现已支持内置的**客观题**（单选、多选、填空）与**主观简答题**（自动预检 + 评分细则人工评阅），以及基于高精度沙箱与外置插件体系的**编程题、Special Judge 与双进程交互题**（`plugin.oi_coding`），并提供官方 **Go / Python 插件 SDK** 以便扩展更多题型与硬件仿真题（如 Verilog / Chisel）。

> **项目当前阶段说明**：Simulsys 现已完成核心服务端（`simulsys-panel` 与 `simulsys-node`）、完整 HTTP API、作业/考试策略、内置双题型、多阶段 DAG 调度（`staged_dag`）、Tier 1 `go-judge` 高精度沙箱、外置插件监督器、官方 Go/Python SDK 与 `plugin.oi_coding` 编程/交互题插件，以及离线内嵌 **Web SPA**、沙箱 `Plugin UI Slot` Bridge SDK、双端低基数 Prometheus `/metrics` 与 5 类红灯运维台、**Docker Compose 一键部署包**；Tier 2 重型容器工具链与对象存储正按路线图推进中（详见[路线图](#当前状态与路线图)）。

---

## 核心特性

- **一库搞定，部署极简**：仅依赖 **PostgreSQL 16+** 与本地文件系统，无需 Redis 或额外消息队列，两个 Go 可执行文件即可运行。
- **单机起步，按需扩容**：管理面板（`Panel`）与测评节点（`Judge Node`）解耦。起步阶段可在单台服务器上运行；业务增长或引入重型题型时，随时接入更多测评节点分担算力。
- **作业与考试一套模型**：通过时间窗口、个人限时、迟交扣分与豁免、提交次数限制、冷却时间、多提交取分规则（取最高分或最新提交）以及分阶段反馈可见性，灵活应对平时作业、随堂测验与正式考试。
- **贴合高校教学的协作权限**：除全局的管理员、教师、学生角色外，还支持按单个题目或单次测评活动（`Assessment`）细分协作权限——例如让某门课的学生担任另一门课的助教评阅人（`Assessment Grader`），互不越权。
- **题目版本固化，评阅全程可溯**：题目每次发布都会生成不可变版本（`Problem Revision`），历史提交始终对应提交当下的题目正文与规则；人工打分、事后改分与高危管理操作均留有完整记录。
- **安全可靠的批量重测**：可对单条或整批提交基于其原绑定的题目版本发起重测（`Rejudge`）；默认保护已有人工评阅记录（单条重测默认拦截冲突、批量重测默认自动跳过），避免误覆盖助教的批改结果。
- **外置插件与高精度沙箱**：支持多阶段并行评测（`staged_dag`）、跨阶段中间产物复用、Tier 1 `criyle/go-judge` 精准隔离沙箱与带熔断保护的外置插件监督器；随仓提供官方外置编程/交互题插件 `plugin.oi_coding`（覆盖 C/C++/Python 批量评测、文件 I/O、`testlib.h` SPJ 与双进程交互题），并提供官方 Go/Python SDK（含离线 `FakeHostService` 单测替身）。
- **开箱即用的安全边界**：考试期间服务端自动裁剪参考答案与隐藏测试点反馈，只向学生下发允许展示的题目与结果信息。

---

## 当前状态与路线图

| 阶段 | 核心内容 | 状态 |
| :--- | :--- | :---: |
| **核心平台与内置题型** | 面板与测评节点、用户/权限/审计、题库与不可变版本、作业与考试策略、成绩册、客观题与主观简答题评测、人工评阅与重测 | ✅ 已可用 |
| **编程题与沙箱执行** | Tier 1 高精度沙箱（`go-judge` 边车）、外置插件监督器与熔断器、`staged_dag` 多阶段并行评测与中间产物、Go/Python 插件 SDK、`plugin.oi_coding`（批量/SPJ/交互题） | ✅ 已可用 |
| **Web 界面与运维体验** | 离线内嵌浏览器前端（学生三子页、出题/评阅三栏工作台、管理员运维与排障后台）、`ui_schema` 6 类内置 Widget、沙箱 `Plugin UI Slot` 与 Bridge SDK、Docker Compose 一键部署、双端低基数 Prometheus `/metrics` 与 5 类红灯 | ✅ 已可用 |
| **重型工具链与多机集群** | 容器化工具链隔离、S3 对象存储、远端节点缓存、Verilog / Chisel 仿真题支持 | 🚧 规划中 |

---

## 快速体验

### 方式一：Docker Compose 一键启动（推荐）

在具备 Docker Compose v2 的 Linux / Docker Desktop 环境中，复制环境变量模板即可一键拉起 `postgres`、`panel`（内嵌 Web SPA）、`judge-node`（预装 `plugin.oi_coding`）与 `go-judge` 边车：

```bash
cp .env.example .env
docker compose up -d --build
# 如需自动 HTTPS，可启用内置 Caddy profile：
# docker compose --profile tls up -d --build
```

启动后直接访问 `http://127.0.0.1:2077` 即可使用内置 Web SPA（默认管理员凭据见 `.env`）；双端健康探针与 Prometheus 指标位于 `http://127.0.0.1:2079/{healthz,readyz,metrics}` 与 `http://127.0.0.1:2080/{healthz,readyz,metrics}`。

### 方式二：本机源码启动

只需准备好 **Go** 与 **PostgreSQL 16+**，几分钟内即可在本机把面板与测评节点跑起来。

### 1. 编译程序

```bash
go build ./cmd/simulsys-panel
go build ./cmd/simulsys-node
```

### 2. 初始化管理员并启动面板

以 Linux / macOS 为例（Windows PowerShell 完整步骤见[快速上手指南](docs/getting-started.md)）：

```bash
# 创建首个管理员账号（数据库表会自动初始化）
./simulsys-panel bootstrap-admin \
  --database-url "postgres://simulsys:simulsys@127.0.0.1:5432/simulsys?sslmode=disable" \
  --username "admin" \
  --email "admin@example.com" \
  --password "ChangeMe123!"

# 启动管理面板（仅本机回环调试时允许使用 --local-insecure-transport）
./simulsys-panel \
  --database-url "postgres://simulsys:simulsys@127.0.0.1:5432/simulsys?sslmode=disable" \
  --http-addr "127.0.0.1:2077" \
  --control-addr "127.0.0.1:2078" \
  --ops-addr "127.0.0.1:2079" \
  --storage-dir "./storage" \
  --local-insecure-transport \
  --bootstrap-enrollment-token "sim_enroll_replace_with_random_secret"
```

### 3. 启动本地测评节点

另开一个终端，启动测评节点并启用内置的客观题与主观简答题插件：

```bash
./simulsys-node \
  --panel-addr "127.0.0.1:2078" \
  --ops-addr "127.0.0.1:2080" \
  --work-dir "./node-work" \
  --data-dir "./storage/datasets" \
  --staging-dir "./storage/staging" \
  --node-name "local-node-1" \
  --enrollment-token "sim_enroll_replace_with_random_secret" \
  --enabled-plugins "builtin.objective,builtin.short_answer" \
  --local-insecure-transport
```

### 4. 检查服务状态

```bash
curl http://127.0.0.1:2079/readyz   # 面板就绪状态（/metrics 暴露 Prometheus 指标）
curl http://127.0.0.1:2080/readyz   # 测评节点就绪状态（/metrics 暴露 Prometheus 指标）
```

两个接口均返回 `"status":"ok"` 即表示部署成功。接下来可参考[快速上手指南](docs/getting-started.md)完成登录、出题、提交与查看成绩的完整流程；如需启用编程题/交互题插件（`cmd/simulsys-plugin-oi-coding`）与 Tier 1 `go-judge` 沙箱边车，请参见[功能与使用指南](docs/user-guide.md#33-编程题与交互题pluginoi_coding外置插件)与[部署与运维指南](docs/deployment.md#53-simulsys-node-启动参数与环境变量)。

---

## 文档导航

### 用户与运维

- [文档中心](docs/README.md) — 按角色快速查找所需文档
- [快速上手指南](docs/getting-started.md) — 从零搭建环境，并亲手跑通第一道题的完整流程
- [功能与使用指南](docs/user-guide.md) — 角色权限、题库管理、内置题型、作业与考试、人工评阅与重测说明
- [部署与运维指南](docs/deployment.md) — 端口规划、TLS 加密、命令行与环境变量配置、监控探针与备份恢复

### 开发者与贡献者

- [贡献指南](CONTRIBUTING.md) — 本地开发环境配置、测试与校验命令、提交规范
- [系统架构概览](docs/architecture.md) — 整体架构、组件职责、评测生命周期与代码结构
- [领域词汇表](GLOSSARY.md) — 项目统一术语定义
- [架构决策记录（ADR）](docs/adr/) — 核心架构选型与权衡说明（`ADR-0001` ～ `ADR-0010`）
