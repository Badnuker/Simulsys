# Simulsys

> **Alpha 技术预览**：适用于自托管试用与反馈，不建议用于正式考试。版本间不保证数据库兼容。更换版本前请[停机并成套备份](docs/distribution.md#停机与恢复)。

Simulsys 是一个自托管的在线测评系统，适用于课程作业、考试和程序设计训练。教师可以把编程题、客观题和主观题编入同一份试卷，结合自动评测和人工评阅给出成绩。

## 功能

- **题库**：按版本发布题目和测试数据。题目更新后，历史提交仍关联原版本，可以单独或批量重测。
- **题组**：把多道题编成一份试卷，发布前可按考生视角[试做整组](docs/user-guide.md#试做和发布题组)，发布后统一提交、逐题评测。主观题练习单独对照，不计入自动评测部分。
- **作业与考试**：设置时间窗口、个人限时、提交次数、迟交扣分和反馈范围，按考生打乱题目与选项顺序。
- **编程题**：通过 [go-judge](https://github.com/criyle/go-judge) 沙箱运行 C、C++ 和 Python 3 程序，支持文件输入输出、自定义判题器和交互题。
- **主观题**：从空白主观题、手写解答题、[实验报告题](docs/user-guide.md#示例同一份实验报告用于练习和测评)或文件提交题模板起步，填写题干即可发布。可设置作答要求、可编辑模板、字数限制和附件规则，支持在线、仅文件或混合作答。正文图片不占附件名额。发布前可在草稿上试答和模拟评阅，试答文件不上传。
- **评阅与反馈**：支持整体评分和分项评分，可批量粘贴评分项、换算分值、复制私有评分档位。测评评阅人可全屏阅读图片和 PDF、打包下载附件、按档或手动给分、恢复未提交的评分并连续评阅。成绩按题项分值换算，反馈按策略开放，改分保留记录。自由练习的主观题只做自主对照，不派发评阅、不计分。

管理面板和测评节点可以部署在同一台机器，也可以让多个节点连接同一个面板。业务数据存入 PostgreSQL，文件保存在本地文件系统。新增题型可使用 [Go SDK](sdk/go/pluginsdk/) 或 [Python SDK](sdk/python/)。

## 使用 Docker Compose 启动

### 从部署包安装

在 [Releases](https://github.com/Badnuker/Simulsys/releases) 选择有完整附件的预发布，按[部署包指南](docs/distribution.md)核验并解压在线 ZIP 或本机架构的离线 ZIP。需要 Docker 26+、Compose 2.35+ 和 Linux 容器环境；运行测评节点还需要支持内存限制的 cgroup v2。

在**解压目录**运行 `sh init.sh` 或 PowerShell 的 `.\init.ps1`，无需下载源码。默认单机启动，打开 [本机面板](http://127.0.0.1:2077)，使用 `admin` 和 `config/deployment.env` 中的初始管理员密码登录。独立面板、远程节点和原地扩容见[多机接入](docs/distribution.md#独立面板和远程节点)。

### 开发者从源码构建

仅在**源码仓库根目录**执行，使用独立的开发数据和配置：

```sh
cp .env.example .env
```

先编辑 `.env`，分别设置数据库密码、管理员密码、节点注册令牌和数据签名密钥。保留注册令牌的 `sim_enroll_` 前缀。HTTP 默认只在本机监听；`SIMULSYS_HTTP_BIND` 设置地址，`SIMULSYS_HTTP_PORT` 只填端口号。

```sh
docker compose up -d --build --wait
```

打开 [http://127.0.0.1:2077](http://127.0.0.1:2077)，使用 `.env` 中的管理员账号登录。运行 `docker compose down` 停止服务并保留数据卷。

## 文档

- [从源码启动并完成第一次评测](docs/getting-started.md)
- [出题、组织考试和评阅](docs/user-guide.md)
- [部署包安装、诊断与恢复](docs/distribution.md) · [服务配置与运维](docs/deployment.md) · [定位页面加载延迟](docs/deployment.md#定位页面加载延迟)
- [系统架构](docs/architecture.md) · [贡献指南](CONTRIBUTING.md) · [全部文档](docs/README.md)

## 许可证

Simulsys 使用 [GNU Affero General Public License v3.0](LICENSE)（`AGPL-3.0-only`）。另见[第三方许可和对应源码](THIRD-PARTY-NOTICES.md)。
