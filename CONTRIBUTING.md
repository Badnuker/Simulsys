# 参与开发

报告问题时，请说明运行环境、复现步骤、预期结果和实际结果。请从日志和示例数据中移除账号凭证、学生信息和未公开的试题。

## 开发环境

使用 [go.mod](go.mod) 指定的 Go 版本。Go 和 Python 的 Protobuf 生成文件随代码提供，普通构建不需要 Buf。要运行带有浏览器界面的服务，请先按[快速上手](docs/getting-started.md)构建前端，再编译面板。

- **Web**：Node.js 24 或更高版本，pnpm 版本见 [package.json](package.json)。在根目录执行 `pnpm install --frozen-lockfile`。开发服务器配置见 [Web SPA](web/spa/README.md)。
- **Python SDK**：使用 Python 3.10 或更高版本。运行 `python -m venv sdk/python/.venv`，激活虚拟环境后执行 `python -m pip install -e "./sdk/python[dev]"`。
- **集成测试**：需要 PostgreSQL 16 或更高版本。测试为每个用例创建隔离数据库，因此测试角色必须拥有 `CREATEDB` 权限。不要连接生产数据库。

以下命令启动使用默认测试连接参数的数据库。使用已有实例时，设置 `TEST_DATABASE_URL` 指向测试库。

```sh
docker run -d --name simulsys-pg16 -e POSTGRES_USER=simulsys -e POSTGRES_PASSWORD=simulsys -e POSTGRES_DB=simulsys_test -p 127.0.0.1:55432:5432 postgres:16-alpine
docker exec simulsys-pg16 pg_isready -U simulsys -d simulsys_test
```

## 数据库结构

Alpha 技术预览阶段只维护 [0001_baseline.sql](internal/panel/migrations/0001_baseline.sql)。直接在表、索引和约束定义上修改最终结构，不新增增量迁移，不转换旧数据或保留旧结构读写路径。保留内嵌执行器；`internal/archguard` 检查迁移目录只包含这份 SQL，不锁定文件内容。

结构变更用空库验证初始化、再次启动和不匹配拒绝，见 [面板数据库测试](internal/panel/app/panel_migrations_test.go) 和[部署说明](docs/deployment.md#开发数据库基线)。可重建开发库不等于可改写业务历史：已冻结题目版本、已交作答、评测报告和追加的评阅记录仍须保持不可变。

首次需要跨版本持续保留真实用户数据时，须先作出明确的冻结决策，再切换为严格前向迁移，同时调整自动检查。合并到主干本身不触发冻结。

## 运行检查

在仓库根目录运行与改动相关的检查。Go 竞态检测需要启用 cgo 并安装 C 编译器。

```sh
go vet ./...
go test -short ./...
go build ./...
go test -race -count=1 ./...
```

完整竞态测试默认每包超时 10 分钟。CI 将 `internal/panel/app` 分成两组并行运行，每组限时 10 分钟；真实沙箱用例另在边车就绪后运行，限时 240 秒。`-short` 跳过 PostgreSQL 集成测试。开发 Python SDK 时另运行 `python -m pytest sdk/python/tests`。Web 与浏览器测试使用以下命令，最后一项需要测试数据库：

```sh
pnpm -r build
pnpm run lint:unused
pnpm -r typecheck
pnpm -r test
pnpm --filter @simulsys/e2e exec playwright install chromium
pnpm --filter @simulsys/e2e test:e2e
```

- **同一工作树的构建顺序**：Vite 会先清理并重写 `internal/panel/webui/dist`，Go 通过 `go:embed` 读取该目录。先等 `pnpm -r build` 成功，再启动涉及面板的 Go 构建、测试、架构检查或 Playwright；运行中不要重建前端。需要并行时使用不同工作树。
- **插件产物**：修改槽位或桥接 SDK 后，运行 `pnpm -r build`，将生成的插件资源随源码一起提交。提交后运行 `pnpm run check:slots`，它按 `HEAD` 核对两个插件包的生成文件，包含暂存和未跟踪的差异。`pnpm run test:slots` 检查漂移检测和重复构建的一致性。
- **共享作答行为**：在[浏览器测试](web/e2e/tests/)中按入口选择验收场景。`acceptance-matrix.spec.ts` 覆盖自由练习与测评中的代表性角色和题型组合；试做见 `problem-group-practice.spec.ts`，归档见 `archived-report.spec.ts`。模拟延迟、乱序、失败与取消时，在 Playwright 用 `web/e2e/support/network-gate.ts`，在 Vitest 用 `web/spa/src/test/deferred-response.ts`，按请求到达和完成事件推进。
- **跨语言判定样例**：[共享用例](testdata/subjective/) 的预期值由业务规则和手算例证给出，不从任一端生成。改动字数、模板、作答完整性、附件策略或评分换算时，同时运行 `go test -count=1 -v -run '^TestSubjectiveContract' ./internal/panel/app` 与 `pnpm --filter @simulsys/spa test src/utils/subjectiveContract.test.tsx`。评分走真实 PostgreSQL 和评阅接口，确认未被跳过；角色权限仍由浏览器验收。

- **主观题跨角色验收**：构建前端并启动测试数据库后，执行 `pnpm --filter @simulsys/e2e exec playwright test acceptance-matrix.spec.ts -g "lab report:"`。该场景使用独立教师、考生和测评评阅人账号，覆盖[实验报告示例](docs/user-guide.md#示例同一份实验报告用于练习和测评)中的试做、测评、自由练习及归档回看。只检查页面可见内容不足以验证权限；用 `go test -v -count=1 ./internal/panel/app -run '^(TestProblemImages|TestSelfCheck_|TestSubjectiveRubric_|TestSubjectiveReview_)'` 核对公开接口的响应、图片权限和评分记录，确认数据库用例实际运行。专项检查不替代完整交付门禁。

修改 GitHub Actions 时先运行 `pnpm check:workflows`。需要已安装的工作区依赖和 Go，首次使用 `go run` 需要联网获取固定版本的 actionlint。钩子按路径触发；常规 CI 和 `check.ps1` 的 Web 检查也会运行。执行任务限时 1–90 分钟，下载 Artifact 的步骤另限 1–5 分钟；复用工作流在被调用的任务上设限。演练只读，正式发行只允许受信任仓库的 `main` 手动指定同一提交，写入任务还必须使用 `container-release` 环境。

在支持 cgroup v2 的 Linux 环境中，用 `bash scripts/compose-smoke.sh` 验证 Compose 部署与真实沙箱评测。脚本需要 Docker Compose v2、curl 和 jq。完整环境见 [CI 配置](.github/workflows/ci.yml)。

### PowerShell

```powershell
.\scripts\check.ps1 -Fast        # go vet、架构检查、buf lint（如已安装）
.\scripts\check.ps1 -Short       # 增加构建和短测试
.\scripts\check.ps1              # 完整检查，含 PostgreSQL 集成测试
.\scripts\install-hooks.ps1      # 安装 pre-commit 和 commit-msg；覆盖原 pre-commit
```

`check.ps1` 默认和 `-Short` 模式会在依赖就绪时运行 Python 与 Web 检查；加 `-StrictPython -StrictWeb` 可要求依赖齐备。加 `-GoParallelism 2` 限制 Go 包并行度，不改变测试超时。

完整交付使用 `pwsh -File scripts/check-delivery.ps1 -GoParallelism 2`，依次构建前端、运行完整 `check.ps1`、运行[发行 Docker 测试](#本地候选演练)和全套 Playwright。任一步失败即停止。脱敏后的日志位于 `dist/check-delivery/`，可用 `node scripts/summarize-test-logs.mjs dist/check-delivery/check.log` 单独提取失败信息。Compose 冒烟和冷恢复演练另行运行。

交付脚本和 CI 的 Playwright 允许一次诊断性重试，但首次失败、重试通过的用例仍会阻止交付。可从 `test-results/` 查看失败截图和 trace；修复后用 `pnpm --filter @simulsys/e2e exec playwright test <用例文件> --retries=0` 验证。日常本地运行默认不重试。

## 容器发行验收

源码 Compose 用于开发；[部署包指南](docs/distribution.md)同时作为 ZIP 根目录 README。改动安装或运维命令时同步演练。`node scripts/distribution/compose.mjs stageDir` 生成待打包的角色配置、双脚本、指南和许可文件；其中的镜像位置在打包时由发行清单填充，不能直接把中间目录给用户。

### 本地候选演练

在仓库根目录用 Node.js 24、Git 和锁定版本的 pnpm 运行以下常规 CI 检查。用例跳过、标记待办或缺少测试均不能作为通过依据。

- `pnpm test:distribution`：发行清单、版本、晋级、部署隔离和原生平台检查。不需要 Docker、网络或凭证。`check.ps1` 在运行 Web 检查时也会执行。提交发行脚本、工作流、容器配置或发行清单输入时，钩子用暂存的脚本执行同一组测试；发行清单中的源码摘要按被检查的提交核对。
- `pnpm test:distribution:docker`：另需可用的本地 Linux 容器引擎、Docker Compose v2、Buildx、Python 3.10+、POSIX sh 和 PowerShell 7，Windows 还需 Windows PowerShell 5.1。使用独立测试镜像、临时卷和本机回环端口，检查实际镜像导入、安装脚本和角色配置。用微型 OCI 导出和独立的上游缓存走实际组装命令，解压在线及两个架构的离线 ZIP，检查文档、许可、入口和镜像。它不能证明镜像可运行或 ARM64 受支持。
- `pnpm test:distribution:contracts`：独立的只读 CI 任务。需要 Docker、Python 3、ORAS 1.5.0、已认证的 GitHub CLI（只需读取公开内容），以及访问镜像仓库、GitHub 和 Sigstore 的网络。只向本机临时注册表传输 OCI 内容，验证已发布的证明，不推送远端镜像、不签名、不发布。

实际演练使用同一提交的原生导出。仅在一次性原生 Linux 构建机上运行第一条 `node` 命令，需要 cgroup v2、Docker Buildx、Go 和匿名读取固定上游镜像的网络条件。组装机需要 PowerShell 7（`pwsh`）解析包内脚本；Windows 还检查 Windows PowerShell 5.1。已有导出时直接复用，不重新构建。以下路径均为绝对路径，输出目录必须尚不存在。

```sh
VERSION=v0.1.0-alpha.2
SHA=$(git rev-parse HEAD)
node scripts/distribution/platform.mjs --platform linux/amd64 --version "$VERSION" \
  --revision "$SHA" --output /work/native-amd64
node scripts/distribution/candidate.mjs "$VERSION" "$SHA" /work/candidate \
  /work/native-amd64 --upstream /work/cache
```

`/work/cache` 包含 `postgres/`、`caddy/` 两个 OCI 布局，保留锁定的上游索引及入选平台的清单、配置和层。提供缓存时组装无需联网；省略 `--upstream` 会匿名访问 Docker Hub。双架构时在 `--upstream` 前追加 `/work/native-arm64`。加入 `--qualified` 要求每份原生报告含严格沙箱结果，且各导出目录的 `sboms/` 下有 Syft 从三个 OCI 布局生成的 `组件-linux-架构.spdx.json`，与发行工作流一致。

要在同一次组装中实际部署，在**断网、空引擎的一次性原生 Linux 虚拟机**中给组装命令追加 `--runtime linux/amd64`（或已入选的 `linux/arm64`），必须提供上游缓存。预先备齐 Go 模块、锁定的 pnpm 依赖、Playwright Chromium 和 OpenSSL 3（用于生成临时 mTLS 测试证书）；不要在承载任何用户实例的引擎上运行。命令从该架构的离线 ZIP 运行单机、浏览器、严格沙箱及多节点验收，另用 PowerShell 7 独立安装、在线重入、恢复配置并核对原节点身份，失败即停止。Linux 上的 `pwsh` 结果不能代替 Windows ACL 或 Windows PowerShell 5.1 验收。用后销毁虚拟机；不把同机隔离网络称为物理跨机测试。

检查输出目录中的 `rehearsal.json`：`inspections` 只记录解包检查，`runtime` 仅记录实际运行的离线候选，`pending` 列出未满足的条件。`assets/` 是未签名 ZIP、发行清单和校验和；`sboms/` 与演练记录分开保存，不把本地记录当作签名附件。演练不推送、不签名、不公开。原生报告与 SPDX 的本地内容检查不替代正式验收、匿名在线复验和来源证明。

### 本地恢复演练

手动运行 [Distribution recovery](.github/workflows/distribution-recovery.yml)，或在一次性 Linux 环境中执行以下命令。要求当前默认 Docker 上下文连接本地 Linux 容器引擎，具备 Compose v2、POSIX sh、tar、sha256sum、Go、Node.js 24 和 pnpm。前三步联网准备依赖和本地开发镜像。不要在承载用户实例的引擎上构建或演练。

```sh
go mod download
docker pull postgres:16-alpine
docker compose -p simulsys build panel judge-node go-judge
pnpm test:distribution:recovery
```

演练不拉取镜像。它在随机项目和独立卷上运行包内命令，经管理接口排空，验证停机备份、目标非空拒绝、恢复后登录、节点身份重连、文件保留和不匹配基线拒绝。仅清理本次创建的临时项目。使用开发镜像的恢复演练不替代正式包验收。

### 只读专项诊断

[Distribution diagnostics](.github/workflows/distribution-diagnostics.yml) 进入默认分支后，可在 `main`、`integration/**` 或 `diagnostics/<slug>` 上手动选择一项验证。它没有发行写权限，不是候选或发布成功的证据。`pnpm test:delivery` 在本地和 CI 检查交付、发行、诊断与监控逻辑，不向 GitHub 推送。

- `registry-contract`（仅 AMD64）、`attestation-contract`、`offline-engine`、`installer` 分别检查临时注册表、实际公开的签名、断网引擎执行能力、安装入口。这四项不需要提供附件。
- `standalone` 和 `multinode` 复用指定运行的 `unsigned` 附件。填入成功组装该包的运行编号、原始完整提交号、版本及架构。允许其后续安装失败；拒绝过期、散列不符、来源不符或非诊断代码发生变化的附件。诊断旧包不能证明新构建能通过发行验收。

```powershell
gh workflow run distribution-diagnostics.yml --ref main -f mode=offline-engine
gh workflow run distribution-diagnostics.yml --ref diagnostics/probe -f mode=multinode -f arch=amd64 -f source_run_id=$runId -f source_commit=$sha -f version=$version
```

只修改探针时可从最新 `origin/main` 创建 `diagnostics/<slug>`，运行 `node scripts/check-diagnostic-scope.mjs` 检查工作区、远端基准和每个提交，再运行 `pnpm test:distribution`、相关专项测试和 `pnpm check:workflows`。只有这些检查通过且获得推送授权时，才可以只推送输出的同一 SHA 到该诊断分支。此例外不包括工作流、产品、配置或发布逻辑改动，不适用于候选分支或主干。要交付改动，仍需走完整候选流程。

### 维护者发行条件

- 合入或主干检查成功不等于授权发行。先做无写权限演练。获得明确授权后才可在 `main` 手动指定 `vX.Y.Z-alpha.N` 与预期完整 40 位 SHA，核对同一提交的候选 `CI`、`Main` 和当前主干尖端。打标签前再次核对；同一提交不复用版本号，已发布内容不覆盖。
- 每个入选架构原生构建一次，记录固定上游、缓存来源、耗时、层数及镜像和离线包大小。`linux/amd64` 必须通过，ARM64 仅在原生依赖、cgroup v2 和沙箱验证通过后才纳入。用相同内容生成清单和部署包，不在验收后重建。每个附件小于 2 GiB。按[第三方声明](THIRD-PARTY-NOTICES.md)核对许可、对应源码和离线交付条件。
- 在目标架构空缓存环境，从解压目录验证匿名在线安装、断网离线安装、真实登录与报告、客观题、C/C++/Python、边车内存限制与取消清理、重启持久化、多节点数据与产物传输、扩容、错误证书和重复令牌拒绝。跳过不是通过；隔离网络不等于物理跨机实测。任一入选架构失败即停止。
- 构建、授权写入和证明分离。首发由管理员逐包确认公开权限，匿名按摘要复验。核对精确 Git 标签、三组件同版本标签及 `sha-完整提交号`、每架构 SPDX、镜像来源与 SBOM 证明、附件来源证明和散列。草稿齐备才公开预发布，最后按语义版本单调推进 `alpha`，不用 `latest`。镜像仓库与 Release 之间没有原子切换。
- 中断后用原始提交、清单、附件和摘要恢复，先重新检查主干、标签、草稿和公开状态。`node scripts/distribution/promotion.mjs VERSION COMMIT [DIRECTORY]` 是经授权的手动工作流内的只读决策检查，不是本地发布命令。仅继续缺失的同内容步骤；摘要冲突、权限或证明缺失时停止，修复公开内容另发新版本。

### 发行命令

使用 PowerShell 7.3+、Node.js 24 和已登录的 `gh`。在干净的主干同一提交上操作。`status` 查看远端，`preflight` 只读检查主干和版本占用。参数中的架构必须为 `amd64` 或单个字符串 `amd64,arm64`。

```powershell
$version = 'v0.1.0-alpha.3'  # 示例，替换为本次批准的版本
$sha = git rev-parse HEAD
if ($LASTEXITCODE -ne 0) { throw '无法确定提交' }
$target = @('-Version', $version, '-Commit', $sha, '-Platforms', 'amd64,arm64')
pwsh -File scripts/release.ps1 preflight @target
```

以下命令按需**单独**执行，前一条成功不代表授权下一条：

| 操作 | 命令 |
| --- | --- |
| 手动触发只读演练 | `pwsh -File scripts/release.ps1 rehearse @target` |
| 同版本、提交和架构演练成功后，明确授权发布 | `pwsh -File scripts/release.ps1 publish @target` |
| 查询原运行，尤其是请求中断后 | `pwsh -File scripts/release.ps1 status @target` |
| 仅重跑原发行失败任务，不重新发布 | `pwsh -File scripts/release.ps1 resume @target -RunId $failedRun` |
| 只读复核公开版本、证明、匿名镜像及附件摘要 | `pwsh -File scripts/release.ps1 verify @target` |

触发记录在 Git 公共目录 `simulsys/release.json`，不作为授权凭据。请求结果不明时先查远端，不重复触发。无法从运行名称证明输入的旧运行不可用于自动恢复。发行草稿自动生成中文说明，保留清单标记。`verify` 比对签名、上传摘要和校验和；实际下载 ZIP 后仍应核验本地文件。

## 修改协议

保持 [v1 协议](proto/simulsys/v1/) 向后兼容。安装 Buf、`protoc-gen-go` 和 `protoc-gen-go-grpc` 后运行 `buf lint` 和 `buf generate`。Python 生成器使用 [Buf 远程插件](buf.gen.yaml)，需要网络连接。将 `.proto` 与 `gen/`、`sdk/python/src/simulsys/` 中的生成结果一起提交，不要手改生成文件。

## 提交变更

推送到 `integration/**` 或向 `main` 提交 Pull Request 会触发完整 `CI`。将通过本地完整门禁的候选提交推到集成分支，确认该提交的全部工作流成功后再将 `main` 快进到同一提交。若候选提交改动或主干基准发生变化，重新验证。失败的候选在集成分支修复，不先推主干试跑。

推送到 `main` 只触发 `Main` 工作流，不重跑测试。它核对本仓库同一 SHA 在 `integration/**` 上最近一次 `CI` 推送运行是否成功。仅有 PR 检查或生成了新 SHA 的合并、压缩、变基都不能替代该记录。这个检查在推送后执行，不会阻止主干更新；后续发布任务须依赖 `verify-candidate` 成功。

主干验证通过后，`Main` 自动删除本次核验选中的远端候选分支。若主干或候选分支已移动或不存在，则跳过清理；删除时若候选分支又有新提交，Git 会拒绝删除。其他候选分支和本地分支不受影响。

推荐使用 [delivery.ps1](scripts/delivery.ps1)。在干净的 `integration/**` 工作树中用 PowerShell 7.3+ 执行 `pwsh -File scripts/delivery.ps1 status`，查看本地分支、提交和最后一次回执。确认要交付的 `$branch` 和完整 `$sha` 后分两次授权：

1. `pwsh -File scripts/delivery.ps1 candidate -Branch $branch -Commit $sha`：完整门禁、只推候选、等待全部工作流成功。
2. `pwsh -File scripts/delivery.ps1 merge -Branch $branch -Commit $sha`：保留当前候选检出，确保没有工作树检出 `main`；重跑交付门禁并复核远端基准和候选，然后快进并推送 `main`，等待主干核验。不会自动发行。

中断后保留 Git 公共目录下的 `simulsys/delivery.json`，在原工作树重复对应命令。回执只记录提交、推送窗口与运行定位信息，不替代远端复核。分支移动、取消、超时或查询不完整都不能作为通过依据。

单独查看推送用 `pwsh -File scripts/watch-ci.ps1 -Commit $sha -Branch $branch -Since $beforePush -Progress`，其中 `$beforePush` 是推送前记录的 UTC 时间。已有运行编号则用 `pwsh -File scripts/watch-ci.ps1 -RunId $runId -Progress -Json`。按编号追踪不能代替整次推送验证。`-Json` 逐行输出事件；`-StallSeconds` 默认 300，超时提示和同组步骤时长只用于排错。

修改监控脚本或测试场景时，钩子会运行 `node --test scripts/tests/watch-ci.test.mjs`。这组测试不需要推送分支或使用真实 GitHub 凭证。

### 原子提交

一次提交只解决一个可独立说明的问题。先提交依赖，再提交调用方；实现、回归测试、必要的文档和生成产物随行为一起提交。每个中间版本都应能构建和验证，撤销时不牵连无关行为。可以独立撤销的功能、修复、性能优化和工具变更应分开提交，最后统一推送。

新提交采用 [Conventional Commits](https://www.conventionalcommits.org/zh-hans/v1.0.0/)，本项目要求写明作用域。使用 `type(scope): English description`，例如 `fix(panel): preserve answers when history arrives late`。作用域为小写字母、数字和连字符，描述以英文字母开头，使用英文祈使句。正文前空一行。破坏性变更在冒号前加 `!`，或在页脚用 `BREAKING CHANGE:` 说明。

钩子更新后重新运行 `pwsh -File scripts/install-hooks.ps1`。`pre-commit` 按暂存路径选择检查，重命名计入新旧路径。Go 格式检查和发行脚本测试读取暂存内容，其余检查读取工作树。每次保留架构检查和可用的 Buf lint；按需检查 Go 包及调用方、Web 工作区及其依赖和使用方、Python SDK。无法可靠缩小范围时回退到对应技术栈的完整检查，锁文件和共享配置变更触发完整 Web 检查。提交钩子不替代相关业务测试及完整交付门禁。

- 新功能用 `feat`，缺陷用 `fix`，性能优化用 `perf`。其他类型：`refactor`、`test`、`build`、`ci`、`docs`、`style`、`chore`、`revert`、`license`。
- 安装钩子后，`commit-msg` 用 Node.js 检查格式；如已有不同的同名钩子，安装会停止。CI 对 `f5b7eae` 之后的非合并提交执行同一检查。标题能否准确描述差异、是否应拆分，由审查者判断。

### Pull Request

- 每个 Pull Request 聚焦一个问题，说明行为变化、验证步骤和兼容性影响。修复缺陷时附上能重现问题的测试。
- 使用 `gofmt` 格式化 Go 代码。命名参考[领域术语表](docs/glossary.md)。
- 遵守[组件边界](docs/architecture.md)：面板不得依赖插件实现或插件 SDK；外置插件不能导入 `internal/`。共享数据格式放在双方均可引用的独立包，并确保相应镜像能构建。
- 行为、参数或部署要求改变时，同步更新测试与[相关文档](docs/README.md)。
