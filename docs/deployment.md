# 部署与运维指南

本指南供**系统管理员与运维人员**查阅服务参数、裸机和源码部署方式。使用预构建镜像的在线或离线 ZIP 时，请按[部署包指南](distribution.md)安装、管理证书、接入节点和恢复数据，不要混用源码目录的 `.env` 和 Compose 命令。

---

## 1. 部署拓扑

Simulsys 由两个 Go 可执行文件和一个数据库组成，**无需 Redis**：

- **`simulsys-panel`（管理面板）**：单活运行，负责 Web/REST API、文件数据面、任务调度与成绩汇总。
- **`simulsys-node`（测评节点）**：无特权执行节点，主动向面板建立长连接并拉取评测任务；可按需横向扩展多台。
- **PostgreSQL 16+**：唯一持久化数据库（负责业务数据、调度状态、审计日志与单活锁）。

> **单活保护**：`simulsys-panel` 启动时会自动通过 PostgreSQL 会话级锁保证同一数据库同一时刻只有一个活跃实例。如果误启动第二个实例，新实例会直接报错退出，防止调度冲突。

### 单机部署 vs 多节点扩展

| 场景 | 部署方式 | 关键注意点 |
| :--- | :--- | :--- |
| **单机教学/社团起步** | `Panel`、`Judge Node` 与 PostgreSQL 运行在同一台服务器 | 共享同一块磁盘卷下的存储目录，本机节点可直接只读访问 `storage/datasets`；同机回环或 Unix 域套接字（`unix://`）通信时允许显式开启 `--local-insecure-transport` |
| **多节点横向扩展** | 1 台中心 `Panel` + 多台独立 `Judge Node` | 跨主机节点连接（`:2078`）**强制启用 TLS**（可选双向 mTLS）；每台新节点凭管理员签发的一次性 `Enrollment Token` 注册接入 |

---

## 2. 端口规划与防火墙建议

Simulsys 将对外业务、节点控制与本机运维监控在网络端口上物理隔离：

| 组件 | 端口/默认地址 | 用途 | 防火墙与暴露建议 |
| :--- | :--- | :--- | :--- |
| `simulsys-panel` | `:2077`（`--http-addr`） | REST API 与文件数据面（`/api/v1/*`、`/data/v1/*`） | 对外经 Nginx / Caddy 等反向代理提供 HTTPS |
| `simulsys-panel` | `:2078`（`--control-addr`） | 测评节点注册与 gRPC 双向控制流 | **不要暴露到公网**；仅对测评节点所在内网网段开放，跨主机必须启用 TLS |
| `simulsys-panel` | `127.0.0.1:2079`（`--ops-addr`） | 面板存活、就绪探针与低基数 Prometheus 指标（`/healthz`、`/readyz`、`/metrics`） | 默认仅监听本机回环；若绑定内网地址请配置 `SIMULSYS_OPS_BEARER_TOKEN` |
| `simulsys-node` | `127.0.0.1:2080`（`--ops-addr`） | 节点存活、就绪探针与低基数 Prometheus 指标（`/healthz`、`/readyz`、`/metrics`） | 默认仅监听本机回环；若绑定内网地址请配置 `SIMULSYS_OPS_BEARER_TOKEN` |

### 反向代理配置提示

如果 `simulsys-panel` 部署在 Nginx / Caddy 之后，请配置 `TRUSTED_PROXIES`（逗号分隔的反代 IP 或 CIDR，例如 `127.0.0.1`）。仅当直连对端命中受信任反代时，面板才会信任 `X-Forwarded-Proto`（用于正确设置 `Secure` Cookie）与 `X-Forwarded-For` 第一项（用于登录限流与审计日志记录客户端 IP）。请务必只将实际反代地址加入 `TRUSTED_PROXIES`，并在入口反代清理、重写客户端原始携带的转发头，防止伪造来源 IP。

---

## 3. 传输安全与 TLS 配置

### 生产环境（推荐与跨主机强制要求）

跨主机接入测评节点时，`simulsys-panel` 与 `simulsys-node` **默认强制 TLS 1.2+**。

- **面板端**：未配置证书且未开启本机明文开关时面板会拒绝启动。通过 `--control-tls-cert` 与 `--control-tls-key` 配置服务端证书与私钥；如需双向认证（mTLS），额外指定 `--control-tls-client-ca`。
- **节点端**：默认使用系统根 CA 发起 TLS 1.2+ 连接；仅当面板使用自定义/自签 CA 时才需通过 `--tls-ca` 指定 CA 证书（必要时用 `--tls-server-name` 覆写校验域名），开启 mTLS 时额外提供 `--tls-cert` 与 `--tls-key`。

### 本机调试 / 同机部署明文豁免

同机经回环地址（`127.0.0.1` / `localhost`）或 Unix 域套接字（`unix:///path/to/sock`）通信时，允许两端显式传入 `--local-insecure-transport` 免配自签证书。严禁在公网或通配监听地址（如 `:2078` / `0.0.0.0:2078`）上开启该开关。

> 提示：面板侧支持 `SIMULSYS_CONTROL_INSECURE_PRIVATE_CIDRS`，节点侧支持 `SIMULSYS_ALLOWED_INSECURE_PRIVATE_CIDRS`（逗号分隔的受控私有 CIDR，如 Docker Compose 独立私有桥接网段 `172.30.0.0/24`）；节点开启 `--local-insecure-transport` 并配置私网白名单时，若 `SIMULSYS_PANEL_ADDR` 为服务域名，会通过 DNS 解析全部 IP 并硬性要求解析结果非空且全部落入私有白名单 CIDR，否则拒绝启动。跨主机部署仍强烈建议启用 TLS。无论是否启用明文模式，节点注册（`Enrollment Token`）与连接凭证（`Node Credential`）鉴权均全程强制生效。

---

## 4. 新增与管理测评节点

### 4.1 首次引导（单机首启）

当数据库中尚无任何引导令牌记录与测评节点时，可在启动 `simulsys-panel` 时通过 `--bootstrap-enrollment-token "sim_enroll_<随机串>"` 写入该一次性引导令牌（有效期 15 分钟）。该操作仅在首次初始化时生效一次，令牌过期后重启面板不会自动续期，请改用下方接口签发新令牌。

### 4.2 后续扩容新节点

系统已运行后，管理员通过接口签发一次性节点注册令牌（默认及最长有效期均为 15 分钟）：

```bash
curl -s -X POST http://127.0.0.1:2077/api/v1/admin/nodes/enrollment-tokens \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"note": "lab-node-02", "ttl_seconds": 900}'
```

将返回的 `enrollment_token` 传给新启动的 `simulsys-node --enrollment-token ...`。注册成功后，节点会将长期机器凭证写入 `--credential-file`（默认 `<work-dir>/node_credential.json`，权限 `0600`），数据库仅保存凭证哈希。

### 4.3 节点日常运维接口

- `GET /api/v1/admin/nodes`：查看全部已注册节点的状态、插件与资源池容量；
- `GET /api/v1/admin/ops/status`：查看面板内存态运行摘要与告警状态；
- `POST /api/v1/admin/nodes/{node_id}/drain`：将指定节点置为排空（`Draining`）状态，不再接收新任务，等待在途任务完成后安全下线维护；
- `POST /api/v1/admin/nodes/{node_id}/revoke`：立即吊销节点凭证并强制断开其控制流。

---

## 5. 命令行与环境变量参考

所有配置均支持通过环境变量预设，并在需要时由命令行参数覆盖。

### 5.1 `simulsys-panel` 子命令

| 子命令 | 用途 |
| :--- | :--- |
| *（无子命令）* | 启动管理面板服务，默认初始化空库或校验已有库 |
| `migrate` | 初始化空库或校验已有库后退出，不升级旧开发库 |
| `bootstrap-admin` | 幂等创建首个管理员账号（支持 `--database-url`、`--username`、`--email`、`--display-name`、`--password`；若库中已存在管理员则无副作用跳过） |
| `rebuild-datasets` | 根据 PostgreSQL 记录与 `storage/blobs/` 重建 `storage/datasets/` 只读数据集目录 |

#### 开发数据库基线

Alpha 预发布不冻结数据库基线，也不承诺跨版本兼容。面板、`migrate` 和 `bootstrap-admin` 使用内嵌的 `0001_baseline.sql` 初始化专用空库。重复启动会核对登记的版本、文件名、SQL 内容指纹（统一换行符）和当前模式的结构指纹，不会重新执行建表或重置已有数据。即使文件名不变，修改基线也会改变指纹。

看到 `database baseline mismatch` 时，先确认连接的是预期的数据库。旧库缺少指纹、曾应用其他迁移，或表列、约束、索引等定义发生漂移时，程序停止，不会自动清库或转换历史数据。请停止旧面板，手动创建独立空库，将 `DATABASE_URL` 指向新库，执行 `simulsys-panel migrate` 并重新初始化管理员和节点。不要改写 `schema_migrations` 绕过校验。`--skip-auto-migrate` 只跳过初始化，不能绕过已有库的校验。

### 5.2 `simulsys-panel` 启动参数与环境变量

| 命令行参数 | 环境变量 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `--database-url` | `SIMULSYS_DATABASE_URL` / `DATABASE_URL` | *（必填）* | PostgreSQL 16+ 连接串（`SIMULSYS_DATABASE_URL` 优先级更高） |
| `--http-addr` | `SIMULSYS_HTTP_ADDR` | `:2077` | 业务 API 与数据面监听地址 |
| `--control-addr` | `SIMULSYS_CONTROL_ADDR` | `:2078` | 节点控制面 gRPC 监听地址（支持 `unix://`） |
| `--ops-addr` | `SIMULSYS_OPS_ADDR` | `127.0.0.1:2079` | 本机运维探针监听地址 |
| `--storage-dir` | `SIMULSYS_STORAGE_DIR` | `./storage` | 本地文件存储根目录 |
| `--max-submission-attachments` | — | `5` | 单份作答允许的独立附件数量上限（正整数），不含正文图片 |
| `--max-submission-attachment-bytes` | — | `52428800` | 单个作答附件或正文图片的字节上限。设为 `5242880` 并重启面板可收紧为 5 MiB，不改变已提交的文件 |
| `--max-submission-total-bytes` | — | `52428800` | 单份作答全部附件和正文图片的合计字节上限 |
| `--skip-auto-migrate` | `SIMULSYS_SKIP_AUTO_MIGRATE` | `false` | 跳过空库初始化，仍检查已有库的基线 |
| `--local-insecure-transport` | `SIMULSYS_LOCAL_INSECURE_TRANSPORT` | `false` | 仅允许在回环/UDS/受控私网使用明文 gRPC |
| `--control-tls-cert` | `SIMULSYS_CONTROL_TLS_CERT_FILE` | — | 控制面 TLS 服务端证书 PEM 路径 |
| `--control-tls-key` | `SIMULSYS_CONTROL_TLS_KEY_FILE` | — | 控制面 TLS 服务端私钥 PEM 路径 |
| `--control-tls-client-ca` | `SIMULSYS_CONTROL_TLS_CLIENT_CA_FILE` | — | 可选 mTLS 客户端 CA PEM 路径 |
| `--bootstrap-enrollment-token` | `SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN` | — | 首启一次性节点引导令牌（须以 `sim_enroll_` 开头） |
| — | `SIMULSYS_BUNDLED_PLUGINS_DIR` | 仅镜像：`/opt/simulsys/bundled-plugins` | 随附插件目录，勿覆盖或挂载卷。面板先导入随附清单与 `web/`，重启时核对已登记的同版内容。冲突时恢复匹配的发行版本和快照，或为变更后的插件发布新版本，不要改写已登记内容。 |
| `--bootstrap-plugins-dir` | `SIMULSYS_BOOTSTRAP_PLUGINS_DIR` | Compose：`/opt/simulsys/plugins` | 用户插件目录，按 `<plugin_id>/<version>/{manifest.json, web/}` 导入未注册的插件，忽略 `runtime.json`。配置任一插件目录即注册内置 `builtin.objective` 和 `builtin.subjective`。 |
| — | `SIMULSYS_BOOTSTRAP_ADMIN_USERNAME` / `SIMULSYS_BOOTSTRAP_ADMIN_EMAIL` / `SIMULSYS_BOOTSTRAP_ADMIN_DISPLAY_NAME` / `SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD` | — | 首启自动创建管理员（同时设置用户名与密码时生效） |
| — | `PUBLIC_BASE_URL` | — | 对外访问基址（优先用于 `/plugin-assets/` 沙箱 HTML 入口 CSP 的版本前缀 Origin 构造；未设置时经 `TRUSTED_PROXIES` 校验后的请求推导） |
| — | `INTERNAL_DATA_BASE_URL` | — | 可选的节点内部数据面基址（例如 Docker Compose 中设为 `http://panel:2077`），配置后优先下发给测评节点以避免 Hairpin NAT；未设置时由 `--http-addr` 自动推导 |
| — | `TRUSTED_PROXIES` | — | 受信任反向代理 IP 或 CIDR（逗号分隔） |
| — | `SIMULSYS_DATA_TOKEN_SECRET` | 自动随机生成 | 数据面短时签名令牌密钥（建议生产固定） |
| — | `SIMULSYS_CONTROL_INSECURE_PRIVATE_CIDRS` | — | 面板侧允许明文监听的私有网段 CIDR 白名单（逗号分隔） |
| — | `SIMULSYS_UNMATCHABLE_WAIT_TIMEOUT` | `10m` | 无匹配节点任务的排队兜底超时（Go duration 格式，如 `10m`） |
| — | `SIMULSYS_OPS_BEARER_TOKEN` | — | 可选运维端口 `/metrics` Bearer Token；非空时强制常数时间比对校验 `Authorization: Bearer <token>`（`/healthz` 与 `/readyz` 保持免鉴权） |
| — | `SIMULSYS_LOG_LEVEL` | `info` | 结构化日志级别（`debug` / `info` / `warn` / `error`） |
| — | `SIMULSYS_LOG_FORMAT` | `json` | 结构化日志输出格式（`json` 默认 | `text`） |
| — | `SIMULSYS_MIN_FREE_STORAGE_BYTES` | `1073741824` (1 GiB) | 面板 `storage/` 所在磁盘剩余字节低于该阈值（或占比 `< 10%`）时点亮 `OpsStatus` 第 5 类存储空间红灯 |

### 5.3 `simulsys-node` 启动参数与环境变量

| 命令行参数 | 环境变量 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `--panel-addr` | `SIMULSYS_PANEL_ADDR` | `127.0.0.1:2078` | 面板控制面地址（`host:port` 或 `unix:///path`） |
| `--ops-addr` | `SIMULSYS_NODE_OPS_ADDR` | `127.0.0.1:2080` | 节点本机运维探针监听地址 |
| `--work-dir` | `SIMULSYS_NODE_WORK_DIR` | `./node-work` | 节点本地工作目录 |
| `--data-dir` | `SIMULSYS_NODE_DATA_DIR` | — | 可选只读数据集目录（同机部署指向面板 `storage/datasets`） |
| — | `SIMULSYS_BUNDLED_PLUGINS_DIR` | 仅镜像：`/opt/simulsys/bundled-plugins` | 测评节点直接从镜像启动已启用的随附执行器，不从面板复制文件，不依赖共享插件卷。 |
| `--plugins-dir` | `SIMULSYS_PLUGINS_DIR` | Compose：`/opt/simulsys/plugins` | 用户插件目录。面板和节点保留旧卷中的文件；与随附插件标识及主版本相同的包不能覆盖镜像内容。自有插件请使用独立标识或不同主版本。 |
| — | `SIMULSYS_NODE_BLOBS_DIR` | — | 可选只读 Blob 目录（同机部署指向面板 `storage/blobs`）：存在对应摘要的 Blob 时节点直接本地读取，免去 HTTP 下载；同时纳入 `/readyz` 目录可访问性校验（仅环境变量，无命令行参数） |
| `--staging-dir` | `SIMULSYS_NODE_STAGING_DIR` | — | 可选暂存目录（当前内置节点用于 `/readyz` 目录可访问性校验；面板同时提供 `/data/v1/nodes/{node_id}/staging/commit` 原子提交接口） |
| `--node-name` | `SIMULSYS_NODE_NAME` | 本机主机名 | 节点显示名称 |
| `--enrollment-token` | `SIMULSYS_ENROLLMENT_TOKEN` | — | 首次注册用一次性引导令牌 |
| `--credential-file` | `SIMULSYS_NODE_CREDENTIAL_FILE` | `<work-dir>/node_credential.json` | 持久化节点凭证文件路径 |
| — | `SIMULSYS_NODE_ID` / `SIMULSYS_NODE_CREDENTIAL` | — | 可选：直接通过环境变量注入既有节点身份与凭证 |
| `--enabled-plugins` | `SIMULSYS_ENABLED_PLUGINS` | — | 显式启用的插件列表，逗号分隔（如 `builtin.objective,builtin.subjective,plugin.oi_coding`）。使用自有插件时追加其标识。 |
| `--capabilities` | `SIMULSYS_NODE_CAPABILITIES` | — | 节点声明的额外能力标签（逗号分隔）；与自动探测到的 `lang:*` 及插件能力合并，不会被探测结果覆盖或移除 |
| — | `SIMULSYS_GO_JUDGE_ADDR` | — | Tier 1 `criyle/go-judge` 边车 gRPC 地址（如 `127.0.0.1:5051`）；设置后节点启用 `RunProcess`/`RunProcessGroup` 沙箱执行、周期探活并上报 `sandbox:precision_sandbox`（仅环境变量） |
| — | `SIMULSYS_HOST_SERVICE_ADDR` | Linux：`<work-dir>/host.sock`（UDS）；Windows：`127.0.0.1:0` | 节点本机 HostService（插件调用沙箱的 gRPC 入口）监听地址，支持 `unix:///path` 或 `tcp://host:port`（仅环境变量） |
| — | `SIMULSYS_ISOLATED_CPUS` | — | 逗号/区间格式的独占物理核列表（如 `0,2,4-7`），为每个 `isolated_single` 任务独占分配 1 核；核数不得少于 `--isolated-slots`，否则节点拒绝启动；为空则不设 `cpuSetLimit`（仅环境变量） |
| — | `SIMULSYS_PIPE_PROXY_CPU` | — | 交互题双进程管道代理使用的 CPU 核（格式同上）。**尽力而为**：真实 go-judge 当前不识别该自定义元数据，暂不强制生效（见下文 5.4） |
| — | `SIMULSYS_OI_GCC_BIN` / `SIMULSYS_OI_GPP_BIN` / `SIMULSYS_OI_PYTHON3_BIN` | `gcc` / `g++` / `python3` | `plugin.oi_coding` 节点本地编译器与解释器可执行名（例如将 Python 指向 `pypy3`）；同时作为 `lang:*` 自动探测的查找目标 |
| — | `SIMULSYS_OI_LANGUAGES_CONFIG` / `SIMULSYS_OI_LANGUAGES_JSON` | — | `plugin.oi_coding` 节点本地语言配置：前者为 JSON 文件路径，后者为内联 JSON，二者按语言 ID 合并覆盖/扩展默认的 `c`/`cpp`/`python3` 档案（需 `source_filename`、`artifact_name`、`run_argv`；能力标签默认 `lang:<id>`） |
| `--local-insecure-transport` | `SIMULSYS_LOCAL_INSECURE_TRANSPORT` | `false` | 允许连接本地回环/UDS 面板时不使用 TLS |
| — | `SIMULSYS_ALLOWED_INSECURE_PRIVATE_CIDRS` | — | 节点侧允许明文连接面板的受控私有网段 CIDR 白名单（逗号分隔）；仅在 `SIMULSYS_LOCAL_INSECURE_TRANSPORT=true` 时生效，服务域名会解析全部 DNS IP 并要求全部为私有且命中白名单 |
| `--tls-ca` | `SIMULSYS_TLS_CA_FILE` | — | 面板控制面 TLS CA 证书路径 |
| `--tls-cert` / `--tls-key` | `SIMULSYS_TLS_CERT_FILE` / `SIMULSYS_TLS_KEY_FILE` | — | 可选 mTLS 客户端证书与私钥 |
| `--tls-server-name` | `SIMULSYS_TLS_SERVER_NAME` | — | 可选 TLS 服务端证书校验域名覆写 |
| `--drain-timeout-seconds` | `SIMULSYS_DRAIN_TIMEOUT_SECONDS` | `60` | 收到停止信号后等待在途任务排空的超时秒数 |
| `--min-free-disk-bytes` | — | `104857600` (100 MiB) | 低于此可用磁盘空间时 `/readyz` 返回 `503` 未就绪 |
| `--lightweight-slots` | `SIMULSYS_POOL_LIGHTWEIGHT_SLOTS` | `8` | 轻量任务并发槽位（客观题、主观预检、发布校验） |
| `--isolated-slots` / `--isolated-memory-mb` | `SIMULSYS_POOL_ISOLATED_SLOTS` / `SIMULSYS_POOL_ISOLATED_MEMORY_MB` | `1` / `1024` | 独占核执行池槽位与内存上限（MB） |
| `--heavy-cpu-cores` / `--heavy-memory-mb` | `SIMULSYS_POOL_HEAVY_CPU_CORES` / `SIMULSYS_POOL_HEAVY_MEMORY_MB` | `2` / `4096` | 重型并行执行池 CPU 核数与内存上限（MB） |
| — | `SIMULSYS_OPS_BEARER_TOKEN` | — | 可选节点运维端口 `/metrics` Bearer Token；非空时校验 `Authorization: Bearer <token>`（`/healthz` 与 `/readyz` 保持免鉴权） |
| — | `SIMULSYS_LOG_LEVEL` | `info` | 节点结构化日志级别（`debug` / `info` / `warn` / `error`） |
| — | `SIMULSYS_LOG_FORMAT` | `json` | 节点结构化日志输出格式（`json` 默认 | `text`） |

### 5.4 Tier 1 沙箱边车：能力探测与尽力而为项

- **`lang:*` 自动探测**：仅当设置了 `SIMULSYS_GO_JUDGE_ADDR` 时，节点在启动时一次性在本机 `PATH` 中查找 `gcc`、`g++`、`python3`（或 `pypy3`；若设置了 `SIMULSYS_OI_GCC_BIN` / `SIMULSYS_OI_GPP_BIN` / `SIMULSYS_OI_PYTHON3_BIN` 则查找其指定的可执行名），将找到的对应 `lang:c` / `lang:cpp` / `lang:python3` 并入上报能力。探测只增不减：手工配置的 `SIMULSYS_NODE_CAPABILITIES` 始终保留。
- **探测的局限**：这是基于节点本机 `PATH` 的启发式判断，不读取 `SIMULSYS_OI_LANGUAGES_CONFIG` / `SIMULSYS_OI_LANGUAGES_JSON` 声明的额外语言，也无法保证边车容器内同样装有工具链；自定义语言（如 `java`）或工具链仅存在于边车容器内时，请用 `SIMULSYS_NODE_CAPABILITIES` 手工声明。
- **`grace_period_ms` 与 `SIMULSYS_PIPE_PROXY_CPU` 尽力而为**：节点会校验并钳制 `RunProcessGroup` 的宽限期，并通过自定义 gRPC 元数据（`x-simulsys-grace-period-ms`、`x-simulsys-pipe-proxy-cpu`）传给边车；真实 `go-judge` 目前会忽略这些元数据，因此二者**尚未被真实边车强制执行**。硬性保障仍然生效：每个进程的 `clock_limit` 由 `go-judge` 强制，超时后由 cgroup（`cgroup.kill`）清理进程树。
- **沙箱配置限制**：`ProcessSpec.sandbox_profile` 只接受空值或 `precision_sandbox`，`toolchain_image` 必须为空。其他配置会被 HostService 拒绝并返回 `InvalidArgument`。

---

## 6. 健康监控、日志与优雅停机

### 6.1 健康探针

- **`GET /healthz`**：进程存活探针，进程正常即返回 `200 OK`。
- **`GET /readyz`**：业务就绪探针，异常时返回 `503 Service Unavailable` 并列出具体失败项：
  - `simulsys-panel`（默认 `127.0.0.1:2079`）：检查数据库连接、单活锁状态与存储目录可读写；
  - `simulsys-node`（默认 `127.0.0.1:2080`）：检查与面板的控制流连接、是否处于 `Draining` 状态、本地工作/数据目录可访问性以及磁盘剩余空间。

- **Tier 1 边车就绪**：配置 `SIMULSYS_GO_JUDGE_ADDR` 后，节点每 5 秒探测一次边车（`Executor.FileList`），`simulsys-node` 的 `/readyz` 会多出 `sidecar` 检查项；边车不可用时返回 `503`，并从心跳中撤回 `sandbox:precision_sandbox` 能力，恢复后自动补回。

- **`GET /metrics`**：基于双端各自独立 `prometheus.Registry` 导出的标准低基数 OpenMetrics 指标（严格禁止任何高基数业务 ID 标签）。当配置了 `SIMULSYS_OPS_BEARER_TOKEN` 时强制校验 `Authorization: Bearer <token>`（缺省或错误返回 `401`），`/healthz` 与 `/readyz` 默认保持免鉴权。

### 6.2 日志

两个二进制统一通过 Go `log/slog` 将结构化日志输出至标准输出（`stdout`），可通过 `SIMULSYS_LOG_LEVEL`（`debug`/`info`/`warn`/`error`，默认 `info`）与 `SIMULSYS_LOG_FORMAT`（`json` 默认 | `text`）配置，可直接由 `systemd` / `journald` 或容器日志驱动采集轮转。

#### 定位页面加载延迟

1. 在发生卡顿的浏览器标签页中打开开发者工具。刷新前执行 `copy(JSON.stringify(window.simulsysLatency()))`（Chromium 控制台），将剪贴板内容保存为 `latency.json`。最近 250 条导航和 API 记录仅保存在本页内存，不自动上传。`interactive_ms` 是进入页面到列表或作答区可交互的时间；`paper_cached` 表示是否先显示了已确认版本的缓存。
2. 在源码仓库中运行 `pwsh -File scripts/diagnose-latency.ps1 -Since 10m -BrowserFile latency.json`。脚本只读 Compose 面板日志，按 `X-Request-Id` 关联浏览器记录。无浏览器文件时可省略 `-BrowserFile`；仅分析浏览器记录加 `-BrowserOnly`。裸机部署用 `-LogFile panel.jsonl` 读取已截取的 JSON 行日志，`-Since` 仅用于 Compose。`-Json` 输出结构化摘要。
3. 对比 `QueueMs`（请求发出前的浏览器等待，含建连）、`TtfbMs`（发出到首字节）、`ResponseMs`（下载）与 `ServerMs`。`DbMs` 是多次数据库操作的累计耗时，`PoolMs` 是获取连接的累计耗时，并行查询时不能直接相加推算总时长。空值表示未采集。`Source=browser` 的服务端数据取自首批响应头中的 `Server-Timing`；`panel` 和 `both` 使用请求结束时的日志。

默认显示最慢的 15 条匹配记录（`-Top`），包括至少 250 毫秒的请求（`-MinMs`）、错误和取消。`info` 级别不记录普通快速请求，调低脚本阈值不会补回未记录的样本。长连接 SSE 不因连接时间长而触发慢请求告警。

全流量分位数使用面板 `/metrics` 直方图，而不是慢请求样本。例如在 Prometheus 查询 `histogram_quantile(0.95, sum by (le, route, method) (rate(simulsys_http_request_duration_seconds_bucket[5m])))`；将 `0.95` 换成 `0.50` 或 `0.99` 可查看 P50、P99，单位为秒。长连接路由应单独分析。

#### 外置插件启动失败

在测评节点结构化日志中查看 `startup_stage`、`elapsed_ms`、`exit_reason` 和可用时的 `exit_code`，区分进程启动、清单握手、传输验证、清单比对和健康探测。分享诊断时只提供必要的脱敏字段，不附完整日志或凭证。

### 6.3 优雅停机与重启恢复

- **重启 `simulsys-panel`**：收到 `SIGINT` / `SIGTERM` 后优雅关闭监听并释放单活锁。重新启动后，面板自动开启 30 秒对账宽限窗，与重连上来的测评节点核对并续接在途任务；若窗口结束前未被认领，则按重试策略自动重新排队（重试耗尽则标记失败）。
- **重启 `simulsys-node`**：收到 `SIGINT` / `SIGTERM` 后立刻对外停止接收新任务（可用额度归零），在 `--drain-timeout-seconds`（默认 60 秒）内等待在途任务执行完毕再安全退出。

---

## 7. 存储布局、清理与灾备恢复

### 7.1 目录布局

面板 `--storage-dir`（默认 `./storage`）下的核心目录：

- `storage/blobs/`：按内容哈希存储的不可变文件对象（测试数据文件、学生提交附件、评测报告产物等）；
- `storage/datasets/`：按数据集摘要预装配的只读目录视图（供同机测评节点直接读取）；
- `storage/staging/`：面板数据面 `/data/v1/nodes/{node_id}/staging/commit` 接口使用的同卷原子暂存区。

### 7.2 存储空间回收

面板内置后台垃圾回收（默认每 10 分钟扫描一次），安全清理已无业务引用且超过 1 小时宽限期的孤儿文件对象。管理员也可按需手动触发：

- `POST /api/v1/admin/blobs/gc`：立即执行一轮存储垃圾回收；
- `POST /api/v1/admin/blobs/prune-reports`：按策略裁剪历史超大评测报告附件（保留成绩与报告摘要，释放磁盘空间）。

### 7.3 备份与恢复

部署包请使用[成套停机备份和恢复步骤](distribution.md#停机与恢复)。裸机部署也要停写、排空并停止服务，按同一时间点保存匹配版本的程序和以下数据：

1. **PostgreSQL 数据库**（例如使用 `pg_dump`）；
2. **`storage/blobs/` 目录**；
3. **环境变量/配置文件与 TLS 证书密钥**；
4. **所有节点工作目录（包括节点凭证）、用户插件及代理配置**。

恢复时请使用与备份基线一致的面板版本，备份不能用于跨基线升级。还原数据库与 `storage/blobs/` 后，执行以下命令重建 `storage/datasets/` 目录：

```bash
./simulsys-panel rebuild-datasets \
  --database-url "$DATABASE_URL" \
  --storage-dir "./storage"
```
