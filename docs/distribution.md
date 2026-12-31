# Simulsys 部署包：安装与维护

**Alpha 仅供自托管试用，不建议用于正式考试。** 一个部署只用同一版本、同一 CPU 架构的一套镜像。版本之间不保证数据库兼容。已有数据先看[停机与恢复](#停机与恢复)，不要直接更换标签。

## 选择与核验下载

从 [Simulsys Releases](https://github.com/Badnuker/Simulsys/releases) 选择附件齐全的公开预发布，记下完整版本和提交号。没有对应 Release 时，不把仓库中的候选镜像当发行版。安装无需源码、编译器或仓库账号。

- **在线**：`simulsys-deploy-版本.zip`，安装时按角色匿名访问 GHCR 和 Docker Hub。受限网络、限流或不能访问仓库时改用离线包。
- **离线**：`simulsys-offline-版本-linux-架构.zip`，如架构 `amd64`。包含面板、测评节点、go-judge（含 C/C++/Python 3 工具链）、PostgreSQL、Caddy；只导入所需镜像，不拉取。另备 Docker、解压工具、系统补丁和可信时钟。离线不提供公信证书签发、外部 DNS、外部插件及其依赖。
- 先看 `docker info --format '{{.OSType}}/{{.Architecture}} {{.CgroupVersion}} {{.MemoryLimit}}'`。要求本机 Linux 容器引擎 Docker 26+（API 1.45+）、Compose 2.35+ 和使用引擎、绑定目录的权限。`x86_64` 对应 `linux/amd64`；`aarch64` 仅在该版 `release.json` 列出 `linux/arm64` 且提供对应离线包时可选。不以模拟运行认定支持。运行测评节点的引擎必须显示 `2 true`，支持私有 cgroup v2、嵌套内存限制和进程清理。Windows 用 Docker 的 Linux 容器模式，不用 Windows 容器。

下载 ZIP、同版 `release.json` 和 `SHA256SUMS`。先在可信联网机核对来源，离线搬运后再核对散列。SHA-256 只能检测与**可信**清单的差异；ZIP 和校验文件一起被替换时单靠散列无效。下面用已认证的 [GitHub CLI](https://cli.github.com/manual/gh_attestation_verify) 做额外的来源审计，不是普通安装的依赖。将 `ZIP`、`SHA` 设为下载文件名和**独立核对的 40 位 Git 提交号**，检查证明中的仓库、工作流、源码提交与版本标签一致。

```sh
for asset in "$ZIP" release.json SHA256SUMS; do
  gh attestation verify "$asset" --repo Badnuker/Simulsys --source-digest "$SHA" || exit 1
done
sha256sum "$ZIP" release.json
```

Windows 用 `Get-FileHash -Algorithm SHA256 -Path $zip,release.json`。逐个比对 `SHA256SUMS` 的同名行。核对 `release.json` 的 `version`、`commit`、`platforms`，解压至**新的专用目录**，核对包内清单与外置清单一致。不要覆盖旧目录，不要在共享可写目录执行安装脚本。

**镜像审计**：发行清单的 `images` 给出每个仓库、标签、索引 `indexDigest`、各平台子清单 `digest`、配置 `id` 和离线别名 `alias`；`sidecarSource` 是定制边车使用的上游，`baseline` 和 `plugins` 标明数据库 SQL、随附插件版本与清单散列。`images.txt` 各列依次为平台、服务、引用、配置 ID、归档 SHA-256（在线为 `-`）、子清单摘要、索引摘要。同架构两种包的内容身份应一致。在线引用包含标签和摘要；离线本地标签本身不是身份证明。不要用浮动 `alpha` 或上游 `latest` 代替。

按自建组件逐一核验来源和该架构 SPDX 物料清单（SBOM）；将 `image` 设为 `oci://` 加清单中的仓库名、`@` 和受证明的摘要（索引或平台子清单，按附件对应对象选择）。核对证明主题、平台、SBOM 附件及其中的包版本。PostgreSQL 和 Caddy 使用上游仓库，不套用本项目签名。许可证、对应源码及离线交付见包根目录 `LICENSE`、`THIRD-PARTY-NOTICES.md`。

```sh
gh attestation verify "$image" --repo Badnuker/Simulsys --source-digest "$SHA"
# 根据对应附件的 spdxVersion 选择版本，以下示例为 SPDX-2.3。
gh attestation verify "$image" --repo Badnuker/Simulsys --source-digest "$SHA" --predicate-type https://spdx.dev/Document/v2.3
```

## 单机启动

在解压根目录，Linux 使用 POSIX sh（标准工具、`stty`、`sha256sum`），Windows 使用 Windows PowerShell 5.1 或 PowerShell 7。两种包命令相同，任选一行：

```sh
sh init.sh
```

```powershell
.\init.ps1
```

默认 `standalone`：面板、PostgreSQL、本地测评节点和独立沙箱边车。首次启动自动生成独立的数据库密码、管理员密码、注册令牌和数据签名密钥。看到 `Deployment … is ready` 后，打开 [本机 Web](http://127.0.0.1:2077)，用 `admin` 登录。用本机私密编辑器查看 `config/deployment.env` 的 `SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD` 值（不含外层引号），首次登录后改密。核对 `/admin/nodes` 的节点在线、能力和可用槽位，再实际提交客观题和小程序，查看评测报告；操作示例见[使用指南](https://github.com/Badnuker/Simulsys/blob/main/docs/user-guide.md)。

- 要自行指定密码，仅**第一次**加 `--ask-password` / `-AskPassword`，隐藏输入 8–1024 字节 UTF-8，不含控制字符、单引号或反斜杠。自动化可用 `--password-stdin` / `-PasswordStdin` 或 `--token-stdin` / `-TokenStdin`，从受保护的标准输入重定向一行 UTF-8；不要把秘密放进参数、命令历史、日志或环境覆盖。
- `--config-only` / `-ConfigOnly` 仍准备镜像、生成并检查配置，不启动服务。复核后去掉此选项和首次秘密输入选项重跑。`--action check` / `-Action check` 检查已有配置和镜像，不做在线就绪检查。检查和导出均不启动服务。
- 默认为 `config/`；`.simulsys-id` 将默认路径绑定到部署。`deployment.id` 与 `deployment.env` 内的项目名标识卷，`deployment.started` 在首次创建卷后、服务启动前写入，不表示已经就绪。若中断后只剩部分卷，先恢复匹配的整套快照，不要删除标记或补建空卷。换解压目录或显式配置路径时，每次传 `--config-dir /srv/simulsys/site-a` / `-ConfigDir 'D:\Simulsys\site-a'` 指向**原目录**。同一引擎另建部署要显式选择独立空目录、端口和网段。每次启动保持原角色、配置目录、网络覆盖和 Web TLS 选择，不重复输入首次凭据。
- 限配置目录仅运行账号可访问，保护 Windows ACL、Linux 目录权限、备份副本和 Docker 管理权限。不要编辑生成文件、复制他人的配置、创建 `.env`，也不要把 `deployment.env` 当 shell 脚本执行。检查进程环境，移除旧的 `COMPOSE_*`、`POSTGRES_*` 和冲突的 `SIMULSYS_*` 等变量。不要公开 `docker inspect` 全文、完整 `compose config` 或未经脱敏的日志。

## 开放 Web 与调整网络

默认只发布回环 Web 2077 和运维端口（面板 2079、节点 2080），单机不发布控制面。不要映射数据库或沙箱端口。各角色目录的 `.env.example` 仅列可选覆盖，**不复制成 `.env`**。在调用前设置环境变量并在每次运维时复用。例如，`SIMULSYS_HTTP_PORT=2177 sh init.sh`；PowerShell 用 `$env:SIMULSYS_HTTP_PORT='2177'; .\init.ps1`。端口只填数字。

- 需要局域网直连时设 `SIMULSYS_HTTP_BIND` 为指定接口 IP，先限制防火墙来源；HTTP 无加密，只宜用于回环或受保护的反向代理后端。优先保持 HTTP 回环，用 `--tls` / `-Tls` 启用独立 `caddy-web`（Compose `--profile tls`），设 `SIMULSYS_TLS_BIND`、`SIMULSYS_TLS_DOMAIN` 与 `PUBLIC_BASE_URL`。例如在已配置 DNS 和入口的主机上：

  ```sh
  SIMULSYS_TLS_BIND=10.20.0.5 SIMULSYS_TLS_DOMAIN=exam.example.edu \
    PUBLIC_BASE_URL=https://exam.example.edu sh init.sh --tls
  ```

  HTTPS 默认 TCP 80/443 和 UDP 443，覆盖见 `SIMULSYS_TLS_HTTP_PORT`、`SIMULSYS_TLS_HTTPS_PORT`。公网自动签发需要可达的验证入口；`localhost` 使用 Caddy 内部 CA，须独立核对并信任根证书。仅将实际反向代理地址加入 `TRUSTED_PROXIES`，确保代理重写转发头。不要把学生网络加入信任范围。
- 单机默认 Docker 网段 `172.30.0.0/24`，面板 IP `172.30.0.10`。若与 VPN、局域网或另一部署重叠，首次安装前一起调整 `SIMULSYS_SUBNET` 和网段内空闲的 `SIMULSYS_PANEL_PRIVATE_IP`。不要把节点接入端口用作 Web。

## 独立面板和远程节点

只允许节点网段访问面板指定私网 IP 的 TCP 2078（gRPC TLS 1.2+ 控制）和 2081（HTTPS 数据）。远程数据入口 `caddy` **必需**，仅代理节点与数据集传输路径，不开放管理界面。它和可选 `caddy-web` 使用同一 Caddy 镜像但相互独立。不要向公网开放这些端口，也不要关闭证书校验。

1. **新建独立面板**（不运行沙箱），或**扩容已有单机**（先备份、停写并排空，沿用本地节点、数据库和原卷）。下列两条只选一条。把示例 IP 换成本机实际私网 IP；`--host` 可省略，默认按该 IP 验证。如使用域名，所有节点容器（包括同机节点）都要能解析到该接口并连通两个入口。可在首次启用时用 `--control-port`、`--data-port` 设置不同的端口。

   ```sh
   sh init.sh --role panel --bind 10.20.0.5 --host judge.example.edu
   sh init.sh --action remote --bind 10.20.0.5 --host judge.example.edu
   ```

   ```powershell
   .\init.ps1 -Role panel -Bind 10.20.0.5 -ServerName judge.example.edu
   .\init.ps1 -Action remote -Bind 10.20.0.5 -ServerName judge.example.edu
   ```

   PowerShell 端口参数为 `-ControlPort`、`-DataPort`。扩容后仍是 `standalone`，本地节点也改用 TLS。若排空使节点未就绪，面板启动后先在管理页解除排空，再重跑原角色启动命令。
2. **导出节点接入配置**。在独立面板执行 `sh init.sh --role panel --action export` / `.\init.ps1 -Role panel -Action export`。扩容单机省略角色参数。仅把配置目录的 `node-profile.json` 经可信渠道传给各节点并另行核对散列。它含版本、控制和数据地址、公开 CA 与服务器证书链，不含注册令牌、节点凭证或私钥。
3. **每台新节点**在各自的同版本、同架构部署包中运行以下命令之一。仅准备测评节点和边车，无需共享面板卷。

   ```sh
   sh init.sh --role node --profile /secure/node-profile.json
   ```

   ```powershell
   .\init.ps1 -Role node -NodeProfile 'D:\Transfer\node-profile.json'
   ```

   等镜像准备结束、出现隐藏输入提示，再由管理员在面板 `/admin/nodes` 为该节点签发**一个** 15 分钟有效、仅展示一次的节点注册令牌。分开安全传递，粘贴后清空剪贴板。若未注册即过期、已用或被拒，重新签发；已有配置用 `sh init.sh --role node --action token` / `.\init.ps1 -Role node -Action token`，尚无配置则重跑首次命令。单机本地节点首注过期时省略 `node` 角色。成功后节点凭证持久化，重启只用 `sh init.sh --role node` / `.\init.ps1 -Role node`。不要复制身份或删除凭证卷来重新注册。遗失身份先在面板吊销原节点，再独立新建。
4. **验证与维护证书**。默认离线生成私有 CA 和服务端证书，不是 Web 的 CA。自备证书时首次启用远程接入加 `--import-dir DIR` / `-ImportDir DIR`，仅提供 `ca.crt`（单个可信根）、`server.crt`（叶证书在前，随后为中间链，SAN 匹配通告地址）和 `server.key`（匹配的未加密 PEM），不要提供外部 CA 私钥。检查和显式续签示例：

   ```sh
   sh init.sh --role panel --action check
   sh init.sh --role panel --action renew
   ```

   PowerShell 用 `-Role panel -Action check` / `-Role panel -Action renew`。关注 `ca_expires`、`server_expires`（UTC）。续签前备份，外部证书须另加导入目录提供**同一 CA** 的新证书及私钥；本地 CA 保留原密钥。续签后检查服务、重导接入配置给未来节点；既有节点信任 CA 不固定叶证书。根 CA 失效或信任变更不属于叶证书续签，提前规划重新建立信任。

### 可选：控制面双向 TLS（mTLS）

mTLS 额外验证每个节点的客户端证书，不替代节点注册令牌或持久节点凭证，不改变 HTTPS 数据入口。部署包不签发客户端证书。由运维人员在外部签发，限制导入目录仅本人可读，**不要提供 CA 私钥**：

- 独立面板仅需 `client-ca.crt`（单个受信任的客户端 CA，PEM）。
- 每个独立节点都要有同一份 `client-ca.crt`、各自独立的 `client.crt`（允许客户端认证，叶在前、随后为中间链）和匹配的 `client.key`（未加密 PEM）。不要共用私钥。
- 扩容单机同时承担两种角色，也需上述三个文件，使用本地节点自己的证书。客户端 CA 可与服务端 CA 不同。

首次部署独立面板、独立节点或单机启用远程接入时，在上面的相应命令末尾加 `--mtls-dir /secure/client` 或 `-MtlsDir 'D:\Secure\client'`。节点接入配置不带客户端身份，另行安全交付。启用后脚本保存配置，每次重启和检查都会验证证书，无需重复传参。`check` 同时显示 `client_ca_expires` 及节点的 `client_expires`。

已有远程接入要启用 mTLS 或换发客户端证书，先排空并备份，先配置所有独立节点，再配置面板（扩容单机含本地节点）；保持原角色、目录和网络参数。例如独立节点运行 `sh init.sh --role node --action mtls --mtls-dir /secure/client` 或 `.\init.ps1 -Role node -Action mtls -MtlsDir 'D:\Secure\client'`。换根需协调停机；只续签服务端证书仍用 `renew`。备份须包含 `mtls-*` 私有目录。

## 日常操作

### 选择部署

以下 POSIX sh 命令在包根目录的独立维护 shell 运行。先设 `cfg` 为实际配置目录（默认 `config`），`snap` 为**配置目录以外**的独立备份路径（默认 `snapshot`），复用安装时的非秘密环境覆盖，粘贴下面的定义。普通操作用 `mode=live`，不要让测试设置留在环境中。

```sh
set -eu
umask 077
unset CDPATH
cfg=${cfg:-config}
snap=${snap:-snapshot}
mode=${mode:-live}
select_project() {
  cfg=$(cd -P "$cfg" && pwd)
  id=$(cat "$cfg/deployment.id")
  printf '%s\n' "$id" | grep -Eq '^simulsys-[0-9a-f]{24}$'
  test "${#id}" = 33
  grep -Fxq "COMPOSE_PROJECT_NAME=$id" "$cfg/deployment.env"
  case "$mode" in live) project=$id ;; drill) project=$id-drill ;; *) exit 1 ;; esac
  role=$(sed -n 's/^SIMULSYS_ROLE=//p' "$cfg/deployment.env")
  case "$role" in
    standalone|panel) tool=panel ;;
    node) tool=judge-node ;;
    *) exit 1 ;;
  esac
  file=$role/compose.yaml
  if grep -q '^SIMULSYS_MTLS_DIR=' "$cfg/deployment.env"; then
    file=$role/compose.mtls.yaml
  elif test "$role" = standalone && grep -Fxq SIMULSYS_REMOTE=true "$cfg/deployment.env"; then
    file=standalone/compose.remote.yaml
  fi
}
dc() {
  SIMULSYS_CONFIG_DIR="$cfg" docker compose --env-file "$cfg/deployment.env" \
    -p "$project" -f "$file" "$@"
}
```

运行 `select_project`，核对 `echo "$project $file"` 后用 `dc ps -a`、`dc images`、`dc logs --tail 60 panel`（或 `judge-node`）。开启 Web HTTPS 时用 `dc --profile tls ps -a`。检查对应主机的 `http://127.0.0.1:2079/readyz`、`http://127.0.0.1:2080/readyz`；`/healthz` 只表示进程存活，`/metrics` 含指标。停机前见下节。重启用原安装命令，不用 `down -v` 或卷清理。

PowerShell 示例（按实际角色和扩容状态选择文件；启用 mTLS 用相应角色的 `compose.mtls.yaml`，使用 Web HTTPS 加 `--profile tls`）。只在直接调用 Compose 时临时设置绝对路径，调用初始化脚本前移除。

```powershell
$env:SIMULSYS_CONFIG_DIR = (Resolve-Path .\config).Path
try {
  docker compose --env-file "$env:SIMULSYS_CONFIG_DIR\deployment.env" -f .\standalone\compose.yaml ps -a
} finally { Remove-Item Env:SIMULSYS_CONFIG_DIR }
```

用户插件放在各自部署的 `simulsys_plugins` 卷，容器内只读路径 `/opt/simulsys/plugins/<plugin_id>/<version>/`。停机后分别在面板安装清单和前端、节点安装可信执行器及运行配置，设 `SIMULSYS_EXTRA_PLUGINS` 为额外插件 ID（英文逗号分隔），重启核对管理页实际插件版本和节点能力。不挂载或替换 `/opt/simulsys/bundled-plugins`。旧卷不能覆盖随附执行器；自有插件用独立 ID 或不同主版本。同版内容冲突时恢复匹配快照，修改内容应发新版本，不篡改登记记录。

## 停机与恢复

**先排空，再停机。** 关闭提交、重测和管理写入，等队列清空。在 `/admin/nodes` 对所有节点启用排空，不要吊销。以管理员身份检查 `GET /api/v1/admin/nodes`，每个节点 `draining=true` 且 `active_lease_count=0`，核对在途报告和上传已完成。先停所有独立节点，再停面板所在主机。停写持续到全套快照完成；禁止并发安装、后台运维或外部容器写卷。

### 冷备份

在每台主机按[选择部署](#选择部署)定义函数，设置独立的 `snap`，同一维护窗口执行。需要 `tar`、`sha256sum` 和足够空间。该例保存干净停机的 PostgreSQL **物理卷**、完整存储（含 `blobs` 原始对象、数据集和暂存）、用户插件、节点工作卷（含凭证）、已有 Caddy 数据及配置卷、配置目录（含历史配置、TLS 和 CA 私钥）。校验后的原 ZIP、发行清单、校验和、镜像与额外环境设置也要保留，按主机、角色和同一时间点登记。

```sh
select_project
test "$mode" = live
test "$(cat "$cfg/deployment.started")" = "$id"
mkdir "$snap"
helper=$(docker inspect -f '{{.Image}}' "$(dc ps -a -q "$tool")")
dc --profile tls stop -t 120
running=$(dc --profile tls ps -q)
test -z "$running"
if test "$role" != node; then
  state=$(docker inspect -f '{{.State.ExitCode}}' "$(dc ps -a -q postgres)")
  test "$state" = 0
fi
volumes=$(docker volume ls -q --filter "name=^${id}_")
for key in simulsys_plugins simulsys_storage simulsys_pgdata simulsys_node_work; do
  case "$role:$key" in panel:simulsys_node_work|node:simulsys_storage|node:simulsys_pgdata) continue ;; esac
  printf '%s\n' "$volumes" | grep -Fxq "${id}_$key"
done
for volume in $volumes; do
  key=${volume#*_}
  owner=$(docker volume inspect -f '{{index .Labels "com.docker.compose.project"}} {{index .Labels "com.docker.compose.volume"}}' "$volume")
  test "$owner" = "$id $key"
  users=$(docker ps -q --filter "volume=$volume")
  test -z "$users"
  docker run --rm --network none --pull never --user 0 --read-only \
    --mount "type=volume,src=$volume,dst=/snapshot,readonly" --entrypoint tar \
    "$helper" -C /snapshot --numeric-owner -cf - . > "$snap/$key.tar"
done
tar -C "$cfg" -cf "$snap/config.tar" .
printf '%s\n' "$helper" > "$snap/helper"
sha256sum "$file" > "$snap/compose.sha256"
(cd "$snap" && sha256sum helper compose.sha256 *.tar > SHA256SUMS && sha256sum -c SHA256SUMS)
```

任何失败都停止，保留原卷，不使用不完整快照。加密、异地保管备份并单独认证 `SHA256SUMS`；未加密的归档等同于管理员和节点密钥。定期在隔离主机做恢复演练。仅备份、不更换版本时，按下面的启动顺序恢复服务。

### 恢复到空环境

恢复只用**原版本、同架构、同一时点整套**。在独立的空引擎和隔离网络中解压已核验的原包，不要先初始化。离线用 `docker image load -i images/panel.tar` 等逐个载入该角色的已校验归档，在线按 `images.txt` 对应平台的完整摘要引用 `docker pull`。确认与快照相同的配置 ID 或引擎所用内容 ID 可用，尤其是 `helper` 记录的面板或节点镜像。恢复时保持引擎独占，核对原主机不会连接副本。不要将不受信任的归档以 root 解包。

在新 shell 先按[选择部署](#选择部署)定义函数，`snap` 指向已认证的备份，`cfg` 必须是**不存在**的新路径，`mode=live` 使用原部署身份。仅离线演练可在定义前设 `mode=drill`，卷和项目使用 `-drill` 后缀；此模式只用 `dc` 管理隔离副本，绝不对副本执行 `init`，也不能让两套节点身份同时上线。

```sh
expected=$(cat "$snap/SHA256SUMS")
actual=$(cd "$snap" && sha256sum helper compose.sha256 *.tar)
if test "$actual" != "$expected"; then echo 'snapshot checksum mismatch' >&2; exit 1; fi
mkdir "$cfg"
tar -C "$cfg" -xf "$snap/config.tar"
select_project
test "$(cat "$cfg/deployment.started")" = "$id"
sha256sum -c "$snap/compose.sha256"
existing=$(docker volume ls -q --filter "name=^${project}_")
if test -n "$existing"; then echo 'existing volumes: use a fresh engine' >&2; exit 1; fi
containers=$(docker ps -aq --filter "label=com.docker.compose.project=$project")
test -z "$containers"
helper=$(cat "$snap/helper")
test "$(docker image inspect -f '{{.Id}}' "$helper")" = "$helper"
for archive in "$snap"/*.tar; do
  key=${archive##*/}; key=${key%.tar}
  case "$key" in
    config) continue ;;
    simulsys_plugins|simulsys_node_work|simulsys_storage|simulsys_pgdata|caddy_data|caddy_config) ;;
    *) exit 1 ;;
  esac
  volume=${project}_$key
  docker volume create --label "com.docker.compose.project=$project" \
    --label "com.docker.compose.volume=$key" "$volume"
  docker run --rm -i --network none --pull never --user 0 --read-only \
    --mount "type=volume,src=$volume,dst=/snapshot,volume-nocopy" --entrypoint sh \
    "$helper" -ec 'cd /snapshot; test -z "$(ls -A)"; tar --numeric-owner -xkf -' < "$archive"
done
```

恢复失败不重用半成品，先找出原因并换空环境。Windows 管理员可用 Docker 主机的离线卷快照工具执行同一停机流程，连同受限配置目录及 ACL 一起恢复；不要让 Windows PowerShell 5.1 用文本管道中转二进制 tar。

### 启动与验收

先在面板主机 `select_project`，执行 `dc up -d --no-build --pull never --wait postgres`，然后 `dc run --rm --no-deps --pull never -T panel migrate` 校验非空库。若出现 `database baseline mismatch`，停止恢复：检查包版本、卷、SQL 和模式指纹；不改 `schema_migrations`，不自动迁移、跳过检查或清空旧库。换回匹配发行版和对应快照，或另建全新环境试用新版本。**恢复到旧快照会丢失快照后的写入**；切换前单独保留现状，切勿仅降镜像标签。

校验通过后 `dc up -d --no-build --pull never --wait panel`，登录核对旧账号、历史提交、报告及附件，解除节点排空。正式恢复用原 `init` 命令，显式指定恢复的配置目录，先面板所在主机、再独立节点；隔离演练改用 `dc up -d --no-build --pull never --wait`（需要时加 Web TLS 配置）。核对两个就绪探针、原节点 ID 重连、插件版本、实际取数和编程题报告；通过后再开放写入，保留旧环境直到确认无需回退。

## 故障定位

| 现象 | 先做什么 |
| --- | --- |
| 拉取、架构、归档或镜像身份错误 | 核对引擎平台、匿名访问、磁盘空间、ZIP 和清单散列；重新取得同版本同架构的完整包。不要重打标签或允许离线拉取。 |
| 端口占用、网络重叠、配置冲突 | 查 `dc ps -a`、端口映射、`docker network ls`、主机路由及环境覆盖。修复冲突后按原参数重跑；不要删除其他项目网络或卷。 |
| 目录移动、缺卷、身份不符、初始化中断 | 先查是否有安装进程。确认无写入者后才可移除遗留的空 `.writer` 目录。恢复对应配置和卷；若配置已完整，用原目录和角色重试，不重置密码。 |
| 未就绪或无匹配节点 | 先看 `/readyz` 和对应服务日志。检查数据库、单活锁、余量、卷权限、排空状态、插件与语言能力。边车异常核对 cgroup v2 内存控制器、宿主策略和 Docker 能力；不要用特权模式、宿主 cgroup、Docker socket 或允许沙箱回退来绕过。 |
| 控制面在线但数据失败，或 TLS 错误 | 分别检查节点容器到两个入口的路由、防火墙、时钟、DNS、SAN、可信 CA 和证书到期日。确认远程 `caddy` 在运行，不要改用 Web 地址绕过。 |
| 版本或来源疑似混用 | 用 `dc images`、`docker image inspect --format '{{.Os}}/{{.Architecture}} {{.Id}}' 镜像引用` 对照清单。不同引擎可显示配置、平台子清单或索引 ID。记录版本、平台、服务、摘要、错误码和脱敏日志；不要附配置、令牌、试题或学生资料。 |
