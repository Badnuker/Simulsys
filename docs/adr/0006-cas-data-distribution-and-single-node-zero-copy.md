# 独立数据面、文件级 CAS 数据包、Eager 中间产物与单机只读零拷贝

Status: accepted

测试数据包、`Answer Payload` 附件、跨阶段中间产物与评测报告附件统一基于可插拔 `BlobStore` 抽象（内置 `LocalFS` 与 `S3` 兼容后端）通过独立 HTTP/HTTPS 数据面传输；题目测试包采用文件级内容寻址（CAS）配合不可变 `Dataset Manifest` 实现增量去重与冷拉取批量打包；`staged_dag` 跨阶段中间产物采用 `blob`/`dir_archive` 双态并在上游终态前 Eager 入库；单机零拷贝模式由 `Panel` 预装配只读 `datasets/` 视图供本地 `Judge Node` 以 `:ro` 挂载，同时保留中央存储的分类 TTL 与宽限期 Mark-and-Sweep 垃圾回收机制。

## Considered Options

- **复用 `Panel ↔ Judge Node` 现有 gRPC 双向流分片传输大体积测试包与构建产物**：可省去独立 HTTP 数据面，但会导致大二进制流与心跳/取消控制信令发生队头阻塞，且无法享受 S3 Pre-signed URL 节点直传与 HTTP Range 断点续传。
- **测试数据包按整包 `tar.zst` 归档寻址**：实现简单、单次拉取即可解压，但出题人修改单个测试点或 SPJ 后必须全量重传与重解压数百 MB 数据，且多历史 `Problem Revision` 共存时对象存储与节点磁盘均成倍膨胀。
- **跨阶段中间产物采用 Local-first 节点本地暂存 + 跨节点按需拉取/反向催传**：可省去同节点软亲和命中时的上传开销，但一旦下游溢出至其他节点或源节点重启断连，便需复杂的节点间网络互通或控制面回退重跑上游 `build` 阶段的状态机。
- **单机零拷贝由本地 `Judge Node` 直接对 `:ro` 挂载的 `blobs/` 创建硬链接组装 `dataset_dir`**：在 Linux 生产环境中会触发两大硬限制——跨不同 bind mount 点调用 `link(2)` 返回 `EXDEV`，且在默认 `fs.protected_hardlinks=1` 下非属主用户无权对只读文件创建硬链接（`EPERM`）。
- **中央对象存储靠数据库 `ref_count` 实时增减并在归零时同步删 Blob**：在全库内容去重与高并发秒传场景下极易触发“刚上传秒传尚未落库绑定即被删除”的竞态数据丢失。
- **独立数据面 + 文件级 CAS `Dataset Manifest` + Eager 中间产物 + `Panel` 预装配单机 `:ro` 零拷贝 + 宽限期 Mark-and-Sweep GC（采用）**：兼顾单机零外部依赖与零拷贝、多机 S3 直传扩展、改题增量同步、跨节点容错简洁性及全环境 Linux 文件系统兼容。

## Consequences

- `Panel` 保持为 `LocalFS` `blobs/` 目录的唯一写者：单机零拷贝模式下由 `Panel` 自身同属主硬链接装配只读 `datasets/<dataset_digest>/`，本地 `Judge Node` 仅需 `:ro` 挂载 `blobs/` 与 `datasets/`，并以同卷 `staging/<node_id>/` 交由 `Panel` 校验后原子入库，无缝兼容 ext4/XFS/Btrfs 与 Docker Compose 绑定挂载。
- 远端 `Judge Node` 维护本地同文件系统 CAS 缓存（`blobs/`、`datasets/`、`unpacked/`、`tmp/`），必须实现 `singleflight` 并发防击穿、在途任务内存 Pin 引用计数、双水位异步 LRU 淘汰，以及触及最小剩余磁盘红线时自动将对外可用 Credit 置 `0` 的背压护栏。
- 所有数据面读写强制端到端流式 SHA-256 校验、禁止路径穿越/符号链接/归档炸弹，并仅凭 `Panel` 签发的短时作用域令牌或可见性鉴权网关放行；中央物理删除严格收敛至带 `1 小时` 宽限期的周期性 Mark-and-Sweep GC 任务。
