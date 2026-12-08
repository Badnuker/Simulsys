# 09: Docker Compose 一键交付包、私网 DNS 白名单校验与 Linux CI 黑盒冒烟

**What to build:** 兑现 `ADR-0010` 默认一键教学交付形态：扩展 `Judge Node` 传输安全校验支持显式私网 CIDR 白名单下的服务域名 DNS 解析校验；交付仓库根目录一键可拉起的 `docker-compose.yml` + `.env.example`、三套非 root 多阶段生产镜像（`Panel` 内嵌离线 SPA、`Judge Node` 预装 `plugin.oi_coding` 与其前端资产、`go-judge` 边车预装 `gcc`/`g++`/`python3` 且强制 `-no-fallback` 与 `cgroupns: private`、严禁 `docker.sock`）与可选 `--profile tls`（Caddy），并在 Linux CI 中跑穿真实 `docker compose up -d` 端到端黑盒冒烟测试，确保开箱一条命令即可创建并评通客观题、主观简答题与 C/C++/Python 3 OI 编程题。

**Blocked by:** 06: 零外联 MessageChannel Bridge SDK、沙箱 Plugin UI Slot 容器与双验证载体落地, 07: 管理员实时运维页（5 类红灯）、治理后台与 SystemError 排障工作台

**Status:** resolved

- [ ] **私网 CIDR 白名单 DNS 解析传输安全扩展**：在 `Judge Node` 配置加载中补齐 `SIMULSYS_ALLOWED_INSECURE_PRIVATE_CIDRS` 解析，并扩展传输安全校验：当且仅当 `local_insecure_transport=true` 且配置了非空私网 CIDR 白名单时，若 `PanelAddr` 主机部分为服务域名（如 `panel:2078`），通过可注入 `LookupIPFn` 解析全部 IP 并**硬性要求解析结果非空且每一个解析 IP 均为私有地址并落入显式白名单 CIDR**，否则启动失败；单测覆盖全私网白名单域名放行、含公网 IP 拒绝、含未白名单私网 IP 拒绝、空解析拒绝与未开启 `local_insecure_transport` 时拒绝。
- [ ] **三套非 root 多阶段生产镜像与 `Caddyfile` 模板**：
  - `Panel` 镜像：Node/pnpm 阶段离线构建 SPA 与预置 `plugin.oi_coding` 前端资产 → Go 阶段静态编译 `simulsys-panel`（内嵌 SPA）→ 非 root 极简运行时镜像；
  - `Judge Node` 镜像：Go 阶段静态编译 `simulsys-node` 与 `simulsys-plugin-oi-coding` → 非 root 运行时镜像，按标准目录布局预装 `plugin.oi_coding@1.0.0`（`manifest.json`、`runtime.json` 与 `web/`）；
  - `go-judge` 边车镜像：由既有 CI 边车镜像收敛为正式 Tier 1 边车镜像，预装 `gcc`、`g++`、`python3`，强制 `-no-fallback` 运行；
  - 提供可选 `--profile tls` 的 Caddy 配置模板（自动 HTTPS 并反代至 `panel:2077`）。
- [ ] **根目录 `docker-compose.yml` 与 `.env.example`**：
  - 四核心服务（`postgres` 16+、`panel`、`judge-node`、`go-judge`）全部非 root 运行，`go-judge` 强制 `cgroupns: private` 与最小沙箱能力集，**硬性禁止挂载 `docker.sock` 与 `--cgroupns=host`**；
  - 声明独立私有桥接子网（默认 `172.30.0.0/24`），`:2078` 控制面端口默认不映射至宿主机外部接口；默认直出 `:2077` 以兼容既有校园反代，启用 `--profile tls` 时由 Caddy 接管 `:80/:443`；
  - 共享卷按 `ADR-0006` / `ADR-0010` 挂载：`judge-node` 对 `storage/blobs/` 与 `storage/datasets/` 强制 `:ro` 只读挂载、对 `storage/staging/` 读写挂载，并配置 `INTERNAL_DATA_BASE_URL=http://panel:2077` 避免 Hairpin NAT；
  - 首启通过环境变量幂等完成首个 `Admin` 创建、`SIMULSYS_BOOTSTRAP_PLUGINS_DIR` 自动注册内置与 `plugin.oi_coding`（含前端资产）以及单次引导令牌自动注册本地 `Judge Node`；所有服务显式配置 `json-file` 日志轮转上限（`max-size`/`max-file`）与健康检查。
- [ ] **Linux CI 真实 `docker compose` 黑盒冒烟门禁**：在 GitHub Actions Linux 工作流中真实构建三镜像并执行 `docker compose up -d`，仅通过外部 HTTP 与运维端口黑盒验证：① 全服务健康就绪（`/healthz`、`/readyz` 返 `200`）；② 根路径正常返回内嵌 SPA HTML，双端 `/metrics` 可抓取且无高基数标签；③ 使用引导 `Admin` 登录确认内置题型与 `plugin.oi_coding` 已自动注册启用且本地 `Judge Node` 在线；④ 端到端创建并提交客观题与真实 `go-judge` C++/Python 3 OI 编程题均获 `Accepted`；测试结束清理容器并确保零宿主机残留。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `bd2f81e`, review polish `c97f8e5` replacing `privileged: true` with minimal `cap_add` + shared `simulsys_plugins` volume + `lease_id` guard). Verified with `bash ./scripts/compose-smoke.sh` and `.\scripts\check.ps1 -ProtoCheck`.
