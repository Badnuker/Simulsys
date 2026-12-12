# 并行协作、Git 合并与 CI 排错约定

## 多工单并行与子代理核验

- **Worktree**：使用 `/implement-spec` 时，协调者在派发前为每票创建独立分支和 worktree，并确认其基线是集成分支当前提交。没有独立 worktree 时，子代理只做只读调查，不并行编辑。Windows 上派发 `share`/`branch` 子代理前确认已启用 `git config core.longpaths true`（`install-hooks.ps1` 会自动设置），并保持子代理 `Role` 名称简短（2–3 词）以防路径过长。
- **Worktree 归属**：派发前记录主工作树已有的暂存、未暂存及未跟踪路径；向子代理提供其 worktree 的绝对路径，文件工具也使用该路径。若主工作树已有未提交改动且需带入并行 worktree，用 `git diff --binary HEAD | git -C <worktree> apply -` 显式同步基线，避免手工拷贝遗漏。合入前对照记录检查主工作树；意外变更保留并查明归属，无法确认时由用户决定处理方式，不用还原或清理命令覆盖。
- **子代理可用性**：遵循用户的模型限制；派发失败时记录错误，改用已知可用且符合限制的代理重新执行同一任务，不把失败视为审查通过。
- **按域拆分任务**：将跨多技术栈的修复或实现按域拆分为独立任务，保持单个 prompt 范围可控（避免单次塞入 10+ 跨栈子项引发提前收尾）。
- **交付核验门禁**：采信任意实现子代理声称的完成提交前，主协调者必须执行以下命令，确认提交真实存在且 diff 非空：
  ```powershell
  git -C <worktree> rev-parse --short HEAD
  git -C <worktree> diff --stat <base>..HEAD
  ```
- **外部边车/容器早期探针**：新切片引入外部边车或容器依赖时，在探索阶段或首票即补齐最小可复现 `Dockerfile` 真容器探针，尽早以真实容器验证假设。

## 分支合并与主干历史策略

- **合并**：工单分支先 rebase 到最新集成分支，再 `--ff-only` 合入；按票记录验收证据，通过后再关闭工单。集成分支合入 `main` 同样先 rebase、再 `--ff-only`，并在合入前跑受影响的验收测试；题目编排见 [浏览器验收](dev-env.md#验收与回归测试定位)。
- **仅改提交消息**：在临时分支操作；逐一核对新旧提交树和提交数量，用完整消息（`git log --format=%B`）检查标题与正文。改写已发布分支前取得授权，再使用 `--force-with-lease`。

## GitHub Actions 与容器冒烟排错

- **`gh` 查询精确提交与裁剪日志**：`gh run list --commit` 传入 `git rev-parse HEAD` 的 40 位完整 SHA；等待 workflow 出现时使用有界重试（如最多 6 次）；查看失败日志时先用 `--json jobs` 定位失败任务，再对 `--log-failed` 过滤关键报错行或截取尾部，避免拉入完整镜像构建日志。
- 已知 run/job URL 后，如果 `gh` 返回 `EOF` 或超时，直接通过 URL 查询最终状态和步骤时间戳，不重开长轮询。
- **结构化检查容器运行时属性**：冒烟脚本校验容器端口、cgroup 或挂载等运行时属性时，使用 `docker inspect` 读取结构化字段（如 `HostConfig.PortBindings`），与各版本 `docker compose` CLI 的退出码细节解耦。
