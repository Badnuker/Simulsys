# 代表性题型端到端协议走查与架构 Spec 收敛

Type: prototype
Status: resolved
Blocked by: 08, 09, 11, 12, 13, 14

## Question

在所有核心架构决策落定后，构造一组低成本的**结构化协议与插件契约走查原型**（非生产代码），用 4 类代表性题型端到端检验整体设计是否顺手、自洽、无漏项，并据此收敛出最终可进入拆票编码的架构 Spec：

1. **客观题插件（单选/多选/填空）**：验证最小插件样板代码量、Schema 驱动表单、以及走 `Judge Node` 轻量路径时的协议简洁度。
2. **主观简答题插件**：验证提交 → 自动预检（如字数/格式）→ 挂起待人工评阅 → 人工录分完成的完整状态机与消息流。
3. **OI 编程题 + OI 交互题插件**：验证编译阶段 → 多测试点并发/跨节点执行 → Subtask 汇总，以及交互器双进程沙箱原语的声明方式。
4. **Verilog / Chisel 仿真题插件**：验证异构节点能力路由、依赖缓存挂载、多阶段（Chisel→Verilog→仿真→比对）产物传递与资源配额声明。

通过走查暴露并修补接口契约或协议中的摩擦点，确认无遗留核心决策后产出最终 Architecture & Protocol Spec。

## Answer

### 1. 端到端协议与状态机走查原型
- 可交互单文件纯内存逻辑原型已保存至 [prototype-end-to-end-walkthrough.html](../prototype-end-to-end-walkthrough.html)（含与 UI 壳解耦的纯协议状态机引擎 `SimulsysProtocolEngine`、6 个引导式端到端场景与全套自由探测/非法不变量守卫按钮），覆盖：
  1. **客观题（`builtin.objective`）**：Tier 0、`single_shot` 1-RTT 轻量路径、零自定义前端与 `x-student-visible` 默认拒绝剥离 `answer_key`；
  2. **主观简答题（`builtin.short_answer`）**：自动预检 → 释槽挂起 `AwaitingReview` → Rubric 草案回填与防自评 → 批量 `Rejudge` 默认保护 → `score_override` 与迟交豁免；
  3. **OI 编程题（`plugin.oi_cpp`）**：`Plan` → `build` → 跨节点 `isolated_single` 独占核 `case_batch` 并行 → `fail_fast_group` 跨节点取消 → 隐式 `Aggregate`；
  4. **OI 交互题（`plugin.oi_cpp`）**：`HostService.RunProcessGroup` 双独立沙箱管道拓扑、`exit_order` 区分用户先崩（`RuntimeError`）与交互器 `SIGPIPE`、`report_viewer` 沙箱 `iframe` `5s` 超时降级；
  5. **Verilog / Chisel 仿真题（`plugin.hdl_chisel_verilator`）**：异构硬能力路由（仅 `node-hdl-01` 含 Chisel 工具链）、OverlayFS 离线缓存、`dir_archive` + `blob` 跨阶段产物传递、双 Testbench 跨 `node-hdl-01`/`node-hdl-02` 无缝溢出并行、`Aggregate` 零大文件下载与 `MessageChannel` 分块 `Transferable ArrayBuffer` FST 波形读取；
  6. **异常容错边界**：节点断连同 `Evaluation` 内部重试、`STALE_LEASE` Fencing 拒收、`PROBLEM_CONFIG_INVALID` 三级脱敏诊断且不误熔断健康节点，以及 `Rejudge` 失败保活原 `active_evaluation`。

### 2. 经原型走查暴露并确认收口的 6 项契约细节（`FP-1` ～ `FP-6`）
- **`FP-1`（`ValidateProblem` 独立控制面请求）**：复用同一 gRPC 双向流与 `lightweight` Credit，但在协议与数据库层作为独立非评测控制面请求（携带 `validation_request_id` 与 `deadline_ms`），不进入 `evaluations`/`work_units` 表；断流/超时/瞬态错直接释槽并返回可重试错误，配置缺陷直接反馈给发布流程。
- **`FP-2`（`Aggregate` 产物按描述符传递）**：`Plan` 声明下游 `input_artifacts` 由目标节点在 `ExecuteUnit` 前物化为本地只读 `resolved_inputs[alias]`；`Aggregate` 默认仅接收上游导出的 `ArtifactRef` 元数据描述符（零大文件下载），直接装配 `Grade Report.artifacts[]`。
- **`FP-3`（`Review Record` Rubric 结构化回填与不可变报告叠加）**：`Review Record` 增加可选 `score_item_scores[]` 结构化回填 Rubric 细则，服务端校验分项之和与 `normalized_score` 一致性；`evaluation_reports.report_json` 保持不可变，读取端以 `evaluations.verdict` / `effective_normalized_score` 与 `Review Record` 确定性叠加渲染（纯标量 `score_override` 保留历史 Rubric 明细并标注 `score_overridden_by`）。
- **`FP-4`（交互器/SPJ/测试框架编译策略）**：首期保持插件严格无状态，按提交在 `build` 阶段编译（或允许数据包提供架构匹配的预编译二进制），不引入 `Dataset` 级共享构建缓存及其失效复杂度。
- **`FP-5`（`Docker Compose` 单机档 Tier 2 口径统一）**：统一以 [ADR-0010](../../../docs/adr/0010-single-node-deployment-and-lightweight-observability.md) 为唯一真源——Compose 档严禁挂载 `docker.sock`、仅覆盖 Tier 0/1；Tier 2 统一走裸机/VM `systemd` + Rootless Podman/`crun`。
- **`FP-6`（按上下文拆分 `problem_config` 与原始数据包权限）**：`Problem Maintainer` 在题库编排上下文可读完整 `problem_config` 与原始数据包；在活动评阅上下文，非 `x-student-visible` 字段（如 `reference_solution`/`rubric`）按目标 `Assessment` 授权对 `Admin` / `Assessment Manager` / `Assessment Grader` 可读，而跨作者原始测试数据包下载权严格仅归该题 `Problem Maintainer` / `Admin`。

### 3. 最终收敛的架构与协议规格说明书
- 完整架构与核心协议规格说明书已产出并经跨模型交叉核对修订，保存至 **[spec.md](../spec.md)**（可直接拆票进入编码实现）。
