# 并行协作、Git 合并与 CI 排错约定

## 多工单并行与子代理核验

- **并发控制与目录隔离**：并行重型实现子代理建议控制在 `≤ 2` 个（避免突发限流与跨票合并冲突），所有编辑严格限定在各自 worktree 目录内。
- **按域拆分任务**：将跨多技术栈的修复或实现按域拆分为独立任务，保持单个 prompt 范围可控（避免单次塞入 10+ 跨栈子项引发提前收尾）。
- **交付核验门禁**：采信任意实现子代理声称的完成提交前，主协调者必须执行以下命令，确认提交真实存在且 diff 非空：
  ```powershell
  git -C <worktree> rev-parse --short HEAD
  git -C <worktree> diff --stat <base>..HEAD
  ```
- **外部边车/容器早期探针**：新切片引入外部边车或容器依赖时，在探索阶段或首票即补齐最小可复现 `Dockerfile` 真容器探针，尽早以真实容器验证假设。

## 分支合并与主干历史策略

- **工单合入集成分支**：子代理分支已合入集成分支最新提交、通过全量 `.\scripts\check.ps1` 且集成分支无并发前进时，执行 `--no-ff` 合并并运行 `.\scripts\check.ps1 -Fast -ProtoCheck`；仅在发生真实并发三方合并时重跑全量 `-race` 套件。
- **集成分支合入 `main`**：集成分支保留 `--no-ff` 拓扑且 `main` 未前进时，直接执行 `git merge --ff-only`（保留合并拓扑，避免对含合并节点的集成分支做扁平 `git rebase main` 引发重复解冲突）；若需要严格线性历史，则在每票合入集成分支阶段先 `rebase` 再 `--ff-only`。

## GitHub Actions 与容器冒烟排错

- **`gh` 查询精确提交与裁剪日志**：`gh run list --commit` 传入 `git rev-parse HEAD` 的 40 位完整 SHA；等待 workflow 出现时使用有界重试（如最多 6 次）；查看失败日志时先用 `--json jobs` 定位失败任务，再对 `--log-failed` 过滤关键报错行或截取尾部，避免拉入完整镜像构建日志。
- **结构化检查容器运行时属性**：冒烟脚本校验容器端口、cgroup 或挂载等运行时属性时，使用 `docker inspect` 读取结构化字段（如 `HostConfig.PortBindings`），与各版本 `docker compose` CLI 的退出码细节解耦。
