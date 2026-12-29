# Simulsys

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

需要 Docker Compose v2 和支持 cgroup v2 的 Linux 容器环境。在仓库根目录执行：

```sh
cp .env.example .env
```

先编辑 `.env`，分别设置数据库密码、管理员密码、节点注册令牌和数据签名密钥。保留注册令牌的 `sim_enroll_` 前缀。默认 HTTP 端口对所有网卡开放；仅在本机体验时，将 `SIMULSYS_HTTP_PORT` 设为 `127.0.0.1:2077`。

```sh
docker compose up -d --build --wait
```

打开 [http://127.0.0.1:2077](http://127.0.0.1:2077)，使用 `.env` 中的管理员账号登录。运行 `docker compose down` 停止服务并保留数据卷。

## 文档

- [从源码启动并完成第一次评测](docs/getting-started.md)
- [出题、组织考试和评阅](docs/user-guide.md)
- [部署、配置与备份](docs/deployment.md) · [定位页面加载延迟](docs/deployment.md#定位页面加载延迟)
- [系统架构](docs/architecture.md) · [贡献指南](CONTRIBUTING.md) · [全部文档](docs/README.md)

## 许可证

Simulsys 使用 [GNU Affero General Public License v3.0](LICENSE)（`AGPL-3.0-only`）。
