# 03: LocalFS BlobStore、文件级 CAS Dataset Manifest 与两阶段 deleting GC

**What to build:** 为平台构建统一的内容寻址二进制存储与单机零拷贝底座：以可插拔 `BlobStore` 抽象落地 `LocalFS` 实现，提供带端到端流式 SHA-256 与长度校验、HTTP Range 支持及安全配额的数据面传输；支持上传文件装配规范化不可变 `Dataset Manifest` 并由 `Panel` 同属主预装配只读硬链接视图 `storage/datasets/<dataset_digest>/` 供本地 `Judge Node` 零拷贝消费（含 `storage/staging/<node_id>/` 写零拷贝与 `rebuild-datasets` 灾备重建命令）；通过 `blob_references` 同步登记、大附件 `pruned_at` 裁剪墓碑以及两阶段 `deleting` Mark-and-Sweep GC 实现防误删、防并发竞态且零 JSONB 扫描的磁盘回收。

**Blocked by:** 02: 用户管理、PAT、三主体凭证隔离与不可变 Audit Log

**Status:** resolved

- [x] **`LocalFS` `BlobStore`、流式校验与鉴权基础设施**：实现可插拔 `BlobStore` 接口的 `LocalFS` 后端（`storage/blobs/<aa>/<bb>/<sha256>`）；所有 `/data/v1/` 读写与上传/暂存提交入口自开放起即强制接入认证与作用域令牌校验引擎（绝不裸奔），执行端到端流式 SHA-256 与字节长度校验，读取支持 HTTP Range；相同内容重复上传自动按 `sha256` 去重秒传；`/readyz` 探针同步校验 `LocalFS` 存储目录可读写。
- [x] **文件级 CAS `Dataset Manifest` 与安全护栏**：从上传文件集合或目录归档构建按相对路径规范化排序的不可变 `Dataset Manifest` 并计算 `dataset_digest`；严格拒绝路径穿越（`..`）、绝对路径、设备/特殊文件、硬链接项及任何符号链接；强制执行默认配额（单 `Dataset` 5000 文件 / 2GB；单 `Submission` 附件 50MB；单 `report_attachment` 64MB），越界直接拒收。
- [x] **单机零拷贝预装配、暂存写回与灾备重建**：`Panel` 作为 `storage/blobs/` 唯一写者，同属主硬链接预装配只读目录 `storage/datasets/<dataset_digest>/`（验证硬链接 inode 一致、不复制字节）；提供 `storage/staging/<node_id>/` 同卷暂存校验后原子 `rename` 入 `blobs/`（跨卷自动降级为流式校验拷贝）；删除 `storage/datasets/` 后运行 `rebuild-datasets` 命令可从 PostgreSQL 与 `storage/blobs/` 完整重建只读视图。
- [x] **同步引用登记与大附件 `pruned_at` 墓碑**：所有受管对象在业务写入事务内同步登记至 `blob_references`（支持按保留策略设置 `expires_at`：已发布数据包永久、草稿 7 天、诊断溢出 14 天、中间产物 24 小时、`Submission`/`report_attachment` 长期保留）；支持对超阈值历史报告附件写入 `pruned_at` 墓碑释放底层引用但保留成绩与报告摘要。
- [x] **两阶段 `deleting` Mark-and-Sweep GC 与并发互斥**：后台周期性 GC 扫描全部 `blob_objects`（含从未写入 `blob_references` 的孤儿上传对象），经可控 `Clock` 推进验证：不足 `1 小时` 宽限期的孤儿对象不被删除；超过 `1 小时` 且无存活未裁剪引用的对象在 `FOR UPDATE SKIP LOCKED` 事务内标记为 `deleting` 后再幂等删盘并删库。
- [x] **GC 并发竞态与崩溃自愈验收**：专门验证两类边界时序——① 对象处于 `deleting` 期间发生同摘要并发秒传复用或重建上传时，系统拒绝复用/覆写同一路径（等待清理或返回可重试错误），绝不出现旧 GC 误删新写入文件；② 模拟 GC 置 `deleting` 后、删磁盘文件前崩溃重启，下一轮 GC 自动续扫 `deleting` 行并完成幂等物理回收。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`3f92b2b`）；审查修复 `3fd8873`。LocalFS、CAS、两阶段 GC、崩溃恢复及数据面集成测试通过；跨卷分支由注入的 `EXDEV` 验证。
- 审查加固：默认开启单机同卷原子 claim-before-verify 零拷贝暂存（`fell_back_to_copy=false`，硬链接 `nlink > 1` 与跨卷 `EXDEV` 自动安全回退校验拷贝）；补齐节点 `PUT`/`HEAD` 对 `deleting` 对象返回 `409 BLOB_DELETING_RETRY`、`sim_data_*` 过期 `401`、以及双连接 PostgreSQL 16 Read Committed 并发引用登记与 GC 互斥回归测试。
