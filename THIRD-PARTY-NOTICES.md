# Simulsys 容器发行：许可证和对应源码

Simulsys 按 **AGPL-3.0-only** 分发，全文见部署包和源码根目录的 `LICENSE`。第三方组件保留各自的版权、许可和免责条款；同包分发不把它们改为 AGPL。以下是定位入口，不代替各组件的许可全文、NOTICE、对应源码或特定版本的 SPDX 物料清单（SBOM）。

## 按发行清单取得源码

1. 从 [公开预发布](https://github.com/Badnuker/Simulsys/releases) 取得同版 `release.json`、`SHA256SUMS`、每个目标平台各自建镜像的 SPDX 文件和证明，按部署包 README 核验。用 `commit` 对应的完整 40 位提交号而非浮动标签。在联网工作站下载 `https://github.com/Badnuker/Simulsys/archive/提交号.tar.gz`，或从[源码仓库](https://github.com/Badnuker/Simulsys) 检出该提交，核对版本标签、提交与证明。保留源码中的 `docker/`、`scripts/`、协议、插件、依赖锁文件和构建配置。
2. 对每个镜像使用 `images` 对应平台的摘要，按 SBOM 的版本、包来源和校验值取源码。Go 依赖见 `go.mod`、`go.sum`，Web 依赖见 `pnpm-lock.yaml` 和各工作区清单；按锁定版本从原模块与 npm 包的项目仓库取得源代码和许可，含打入二进制与静态资源的依赖。仅下载 Simulsys 的 Git 归档**不包含**所有镜像依赖。
3. 逐一保留许可证、版权声明、适用的 NOTICE、改动说明、构建脚本和可修改的对应源码。向他人提供二进制、镜像或物理介质时，须按各自条款提供源码或满足其允许的其他交付方式；运行修改后的 AGPL 程序时，向通过网络与之交互的用户显著提供该版本对应源码的免费获取入口。

## 上游组件

| 组件 | 许可与来源 |
| --- | --- |
| go-judge | `release.json` 的 `sidecarSource` 指定[上游](https://github.com/criyle/go-judge)版本及镜像来源。按该标签取得上游 LICENSE、源码及其 Go 依赖（例如 [v1.14.2](https://github.com/criyle/go-judge/tree/v1.14.2)）；本项目 `docker/go-judge/Dockerfile` 另装工具链并配置启动参数，不以定制镜像名代替上游归属。 |
| PostgreSQL | [PostgreSQL License](https://www.postgresql.org/about/licence/)，[版本源码](https://www.postgresql.org/ftp/source/)与 [Docker Official Image 构建文件](https://github.com/docker-library/postgres)。以锁定镜像内实际补丁版本为准。 |
| Caddy | [Apache License 2.0](https://github.com/caddyserver/caddy/blob/master/LICENSE)，[版本源码](https://github.com/caddyserver/caddy/releases)与[镜像构建文件](https://github.com/caddyserver/caddy-docker)。数据和 Web 代理共用该镜像。 |
| Alpine Linux、BusyBox、musl、CA 和时区数据 | 分组件许可（含 BusyBox GPL-2.0-only、musl MIT 等）。用镜像内 `/lib/apk/db/installed` 核对包名、版本、来源、许可及构建提交，从 [Alpine 包索引](https://pkgs.alpinelinux.org/packages)、[aports](https://gitlab.alpinelinux.org/alpine/aports) 对应提交的 `APKBUILD` 和 [distfiles](https://distfiles.alpinelinux.org/) 取得原始源包、补丁和构建配方。 |
| Debian、GCC/G++、glibc、Python 3、procps、curl | 分组件许可，含 [GCC GPL 与运行库例外](https://gcc.gnu.org/onlinedocs/libstdc++/manual/license.html)、glibc LGPL、[Python 许可](https://docs.python.org/3/license.html)、[curl 许可](https://curl.se/docs/copyright.html)。具体以镜像内 `/usr/share/doc/<包名>/copyright`、`/usr/share/common-licenses/` 为准。用 `dpkg-query -W -f='${source:Package} ${source:Version}\n'` 列出源包及精确版本，在 [Debian Sources](https://sources.debian.org/) 或 [Debian Snapshot](https://snapshot.debian.org/) 获取同版本 `.dsc` 及其列出的所有源文件（含 Debian 补丁与规则）。 |

## 离线交付

离线 ZIP 用于安装，**不是完整源码介质**。在进入隔离网前，联网分发者应按上述步骤备齐同一提交、同一平台的全部相关源码、许可、构建材料、清单、证明及校验值，记录每个镜像摘要与源包的对应关系。将已核验材料随介质交付或在接收者可用的内网位置提供，并告知实际路径、版本和校验方法。保留旧发行材料，不用最新版替代不可用的历史包。无法取得所需材料或不能满足再分发条款时，先停止分发；外网链接、SBOM 或镜像本身均不能代替应交付的对应源码。
