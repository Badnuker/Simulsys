# 测试数据与构建产物的多节点分发与缓存策略

Type: grilling
Status: resolved
Blocked by: 03, 06

## Question

结合 [主流测评平台协议与分布式架构调研](./03-research-existing-judge-and-assessment-architectures.md) 与 [Panel 与 Judge Node 结构化通信协议及调度架构设计](./06-panel-node-protocol-and-scheduling.md)，设计题目数据包与评测中间产物在单机及多机场景下的分发与缓存机制：

1. **题目测试数据包分发**：大体积 OI 测试点、Special Judge/Interactor 源码、Verilog 测试激励与参考模型如何打包、按内容寻址（哈希/版本号）校验、以及按需同步到异构 `Judge Node`？
2. **本地缓存与一致性**：`Judge Node` 本地缓存的目录布局、容量上限（LRU 淘汰）、多并发任务同时读/拉取同一数据包时的并发防击穿（singleflight）与改题后旧版本安全回收策略。
3. **跨阶段中间产物传输**：若一次评测的不同阶段（如编译产物、生成的网表/仿真可执行文件）被调度到不同节点，中间产物如何暂存、授权拉取与生命周期清理？
4. **单机部署零拷贝优化**：当 `Panel` 与 `Judge Node` 部署在同一台服务器时，如何通过统一抽象直接复用本地存储/硬链接，避免无意义的 HTTP 上传下载和磁盘冗余拷贝？

## Answer

新增领域术语（`Dataset Manifest`、`ArtifactRef`）已同步沉淀至 [GLOSSARY.md](../../../GLOSSARY.md)，高转换成本存储与分发取舍已记录于 [ADR-0006](../../../docs/adr/0006-cas-data-distribution-and-single-node-zero-copy.md)。地图 Fog 中的“持久化与存储引擎选型”现已具备完整前置条件，已毕业为独立票据 [持久化与存储引擎选型](./14-persistence-and-storage-engine-selection.md)。

### 1. 统一二进制存储抽象与独立数据面

- **可插拔 `BlobStore` 抽象**：`Panel` 定义统一内容寻址对象存储接口，内置 **`LocalFS`**（单机零外部中间件默认实现）与 **`S3` 兼容后端**（多机/大流量场景对接 MinIO/RustFS/云对象存储）。
- **独立 HTTP/HTTPS 数据面（彻底解耦控制面）**：所有测试数据包、`Answer Payload` 附件、中间产物与报告附件均走独立 HTTP/HTTPS 数据面传输（支持流式与 Range），严禁复用 `Panel ↔ Judge Node` 控制面 gRPC 双向流。
  - `LocalFS` 后端：经 `Panel` 数据面端点流式代理读写；
  - `S3` 后端：默认由 `Panel` 签发短时 **Pre-signed URL** 让 `Judge Node` 与对象存储直传，同时保留经 `Panel` 代理的回退开关以兼容纯内网无法直连 S3 的节点。

### 2. 题目测试数据包：文件级 CAS + `Dataset Manifest` 与按需/预热分发

- **文件级内容寻址与不可变 `Dataset Manifest`**：
  - 每个测试数据包由规范化排序的不可变 `Dataset Manifest` JSON 描述（含每个相对路径的 `sha256`、`size`、`mode`），其规范化内容 `sha256` 即作为 `Problem Revision` 固化的 `dataset_digest`；所有文件内容按 `sha256` 独立存入 `BlobStore`。
  - 修改单个测试点或 SPJ 发布新 `Problem Revision` 时，对象存储与各 `Judge Node` 仅增量传输变更文件，多版本共存几乎无额外存储膨胀。
- **防小文件冷拉取风暴**：`Judge Node` 对比本地已有 Blob 后仅拉取缺失列表——`S3` 直传模式下采用受限并发拉取；`Panel` 代理模式下支持单次批量流式归档拉取（提交缺失 `sha256` 列表，流式返回 `tar.zst` 一次落盘），随后通过硬链接装配出只读 `dataset_dir`。
- **按需拉取为主 + 可选定向预热**：日常完全按需拉取并配合控制面 `dataset_locality` 软亲和调度，不向全集群盲目广播推送；同时在控制面协议预留低优先级、可忽略的 **`PrefetchDataset(dataset_digest, manifest_ref)`** 指令，供管理员在大型考试/比赛前向匹配 `Node Capability` 的节点子集异步预热。

### 3. `Judge Node` 本地缓存布局、并发防击穿与磁盘背压护栏

- **远端节点同文件系统缓存布局**（全部写入 `tmp/` 校验后再原子 `rename`，杜绝半截脏文件）：
  - `blobs/<aa>/<bb>/<sha256>`：两级散列不可变原始内容块；
  - `datasets/<dataset_digest>/`：按 `Dataset Manifest` 同属主硬链接装配的不可变只读 `dataset_dir` 视图；
  - `unpacked/<artifact_sha256>/`：`dir_archive` 解包后的只读目录视图；
  - `tmp/`：下载、解包与导出临时区。
- **并发防击穿与活跃 Pinning**：
  - 节点进程内按 `dataset_digest` / `blob_sha256` 粒度执行 **`singleflight` 去重**，多任务同拉冷数据集仅触发一次网络传输（单个等待者取消不打断底层拉取）；
  - 任意 `Work Unit` 消费视图/对象前先做内存 **Pin（活跃引用计数）**，至任务终态释放，确保在途任务依赖绝不被淘汰。
- **双水位异步 LRU 淘汰与磁盘红线背压**：
  - 配置 `max_cache_bytes` 与 `min_free_disk_bytes`（默认如 ≥ 2GB 或 10%）：超过高水位（85%）或逼近磁盘红线时后台按 LRU 淘汰未 Pin 项直至低水位（70%）；优先回收**已结束任务的中间产物**（`unpacked/` 及独占 `blobs/`），再回收最久未用的旧 `Problem Revision` 视图及其引用归零的孤儿 `blobs/`。
  - 若淘汰全部未 Pin 缓存后仍触发 `min_free_disk_bytes` 红线，节点自动将受影响资源池可用 **Credit 置 `0`** 并上报磁盘告警，防止接单中途因 `ENOSPC` 大面积报错。

### 4. 跨阶段中间产物传输、中央保留策略与 Mark-and-Sweep GC

- **双态 `ArtifactRef` 与 Eager 立即入库**：
  - `ArtifactRef` 统一支持 `blob`（单文件）与 `dir_archive`（确定性 `tar.zst` 目录归档，消费端自动解包至只读 `unpacked/<sha256>/`）。
  - 上游 `ExecuteUnit` 在上报终态前即通过 `HostService.ExportArtifact` 将产物写入本机 CAS 并 **Eager 上传至中央 `BlobStore`**（先探 `sha256` 已存在则秒传跳过）。下游同节点调度直接命中本机 CAS 零下载；跨节点溢出随时可拉取，上游节点宕机零影响。
- **四类对象中央保留策略与宽限期 Mark-and-Sweep GC**：
  1. **已发布 `Problem Revision` 数据包**：随不可变版本永久保留（遵循 [ADR-0001](../../../docs/adr/0001-core-domain-model-and-evaluation-lifecycle.md)）；
  2. **草稿 / `ValidateProblem` 暂存数据包**：未绑定任何已发布版本且超期无活动（默认 `7 天`）自动解除引用；
  3. **跨阶段中间产物（`purpose=intermediate`）**：所属 `Evaluation` 进入终态后默认保留 **`24 小时`**（可配）供排障，过期自动解除引用；
  4. **`Submission` 附件与 `Grade Report` 产物（`purpose=report_attachment`）**：默认长期保留，同时支持按全局或 `Assessment` 维度配置大体积报告附件裁剪策略（如 `> 10MB` 的波形/日志 `90 天` 后回收 Blob 并在报告元数据标记“已过期归档”，保留成绩与摘要）。
  - 物理清理放弃高并发易竞态误删的实时 `ref_count`，统一由 `Panel` 后台周期性执行 **Mark-and-Sweep GC**——仅物理删除数据库中无存活引用且创建时间早于 **`1 小时`安全宽限期** 的孤儿 Blob（`LocalFS` 与 `S3` 同构）。

### 5. 单机部署零拷贝优化（避开 Linux `EXDEV` 与 `fs.protected_hardlinks`）

- 通过显式可选共享卷配置开启（未配置时透明回落标准 HTTP 数据面，调度与状态机完全同构）：
  - **读零拷贝**：`LocalFS` 模式下由 **`Panel` 自身（`blobs/` 唯一属主）**按需同属主硬链接预装配 `datasets/<dataset_digest>/`；本地 `Judge Node` 同时以 **`:ro` 只读挂载 `blobs/` 与 `datasets/`**，单文件直读 `blobs/`、数据集直传只读 `datasets/<dataset_digest>/`，完全无需节点跨挂载点或跨属主调用 `link(2)`，彻底规避 Linux `EXDEV` 与 `fs.protected_hardlinks=1` `EPERM`（兼容 ext4/XFS/Btrfs 与 Docker Compose）。
  - **写零拷贝**：本地 `Judge Node` 将导出产物写入同卷专属 `staging/<node_id>/` 并计算 `sha256`，经轻量注册请求交由 `Panel` 校验后原子 `rename` 入 `blobs/`（跨挂载/权限不满足时自动透明降级为流式校验拷贝），保持 `Panel` 为 `blobs/` 唯一写者。

### 6. 数据面安全校验、鉴权边界与默认配额基线

- **端到端完整性校验**：所有上传与下载均流式校验 `sha256` 与声明 `size`，不匹配立即丢弃（拉取校验失败按瞬态传输错重试）。
- **路径穿越与归档炸弹防线**：解析 `Dataset Manifest` 与解包 `dir_archive` 严拒绝对路径、`..` 穿越、设备/特殊文件与硬链接项，**默认禁止符号链接**，并强制校验解压后总文件数与总字节数上限。
- **最小权限令牌与可见性网关**：`Judge Node` 仅凭当前有效 `Work Unit` 绑定的短时作用域令牌/Pre-signed URL 访问指定对象，不可跨题遍历；前端下载 `Grade Report` 产物一律先经 `Panel` 校验 `Assessment` 双阶段可见性与产物 `public`/`hidden`/`after_close` 交集，再签发极短时（如 `5 分钟`）Pre-signed URL 或流式代理输出。
- **可配默认配额基线**：单 `Dataset` `5000` 文件 / `2GB`；单 `intermediate` 产物 `512MB`（单次 `Evaluation` 总和 `1GB`）；单 `report_attachment` `64MB`；单 `Submission` 附件 `50MB`。
