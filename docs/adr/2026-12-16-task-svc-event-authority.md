# ADR：task-svc 事件/审计/SSE 与调度权威的接线模型（issue #4）

- 日期：2026-12-16
- 状态：**Accepted（owner 2026-12-16 批准方案 A）**；A1（服务间回灌）与 A2（调度单权威）均已实施
- 关联：deep-dive 第 4 项、`internal/controlplane/cutover/router.go`（切流归属裁决）、`docs/adr/2026-11-25-ai-store-persistence.md`（同类“能力已备但未接线”的先例）、`docs/tech-debt.md`
- 边界：本 ADR 只裁决**权威与接线模型**，不新增通用 AI 功能、不改任务数据契约、不动产品决策。

## 背景与现状（钉在代码上）

task-svc 已具备完整的任务生命周期能力（建/批量/取消/结果/审批、Schedule/Result/Batch 存储接口），并把任务状态的变更通过三个接口对外抛：

- `services/task-svc/internal/events/events.go:56` `type EventBus interface`（+ `:66 LogBus{}` 仅日志实现）
- `services/task-svc/internal/events/events.go:89` `type AuditSink interface`（+ `:99 LogAuditSink{}` 仅日志实现）
- `services/task-svc/internal/events/ssebridge.go:27` `type SSEBridge interface`（+ `:38 StubSSEBridge{}` `:41` 只写日志、不转发）

`services/task-svc/cmd/task-svc/main.go:156-158` 默认注入的就是这三个“空”实现：

```go
svc.SetEventBus(events.LogBus{})
svc.SetAuditSink(events.LogAuditSink{})
svc.SetSSEBridge(events.StubSSEBridge{})
```

`main.go:159-163` 已显式告警：默认 SSE 桩不向 `/api/v1/events` 转发，依赖 SSE 的前端收不到任务状态推送。注入点本身已留好（`internal/service/service.go:65/71/78` 的 `SetEventBus/SetAuditSink/SetSSEBridge`），**只差生产接线**。

同时，调度仍是**双轨**：

- 控制面进程内跑 `scheduleLoop`（F4 定时调度，ticker 触发 `store.FireDueSchedules`）与 `reclaimLoop`（租约回收，`store.ReclaimStaleTasks`），见 `internal/controlplane/loop_m4_test.go:8-10`。
- task-svc 也有自己的 `internal/scheduler`、`internal/leader`（选主，`TASK_SVC_LEADER_MODE`）。
- 切流归属由 `internal/controlplane/cutover/router.go` 表达：`TaskEnabled()`（`TASK_SVC_PROXY_ENABLED`）、`TaskOwnsNewTasks()`（`TASK_SVC_OWNS_NEW_TASKS`，`:74`）。**默认全 false**——即默认状态下控制面仍在自己建/自己调度任务，task-svc 只是“能建、还没让它建”。

## 问题

一旦 `TASK_SVC_OWNS_NEW_TASKS=true`（新任务真交给 task-svc 持有），会出现**三处权威分裂**且**全部静默**：

1. **事件分裂**：任务状态由 task-svc 产生，但 `EventBus=LogBus{}`/`AuditSink=LogAuditSink{}` ⇒ 状态变更既不审计落库、也不广播，控制面 SSE 收不到，前端“任务进度”停滞（无报错，最难查的形态）。
2. **SSE 断点**：`SSEBridge=StubSSEBridge{}` ⇒ task-svc 侧的任务事件到不了 `/api/v1/events`，与控制面自跑时的实时推送行为不一致。
3. **调度双轨**：`TASK_SVC_OWNS_NEW_TASKS` 只裁决“新任务归哪侧建”，**没有裁决“定时调度 + 租约回收由谁执行”**。若两侧都跑（或都不跑），会双触发 FireDueSchedules（重复派生 pending 实例）或都漏触发（定时任务不 fire）；租约回收同理，可能双重复位或都不复位。

根因是同一个：task-svc 的**事件/审计/SSE/调度四个接线点接口齐全，但默认落到 noop**，且归属裁决只覆盖了“建任务”，没覆盖“事件权威”和“调度权威”。

## 目标

- 当 `TASK_SVC_OWNS_NEW_TASKS=true` 时，任务状态变更**恰好**产生一份审计、一份事件广播、一份 SSE 推送，来源唯一、无重复、无静默丢失。
- 定时调度与租约回收在任一时刻**有且仅有一侧**在执行。
- 默认行为（开关全 false）保持现状：控制面自跑、task-svc 单机可见，**向后兼容、不破坏既有部署**。
- 不改任务数据契约、不新增 AI 功能、不触碰产品决策（仍是 L2 自动化上限、AI 只做诊断/提案）。

## 关键决策：事件/审计/SSE 的权威接线模型

**决定（Proposed）：以“归属侧即权威侧”为唯一原则——`TaskOwnsNewTasks()=true` 时，事件/审计/SSE/调度的权威全部落在 task-svc，控制面停止本地执行并改为**只读转发/订阅**；反之权威全在控制面。不允许“两侧都产生”。**

候选：

- **A. 归属侧即权威侧（推荐）**：`main` 里按 `cutover.Router` 的归属标志选择注入真实实现而非 stub，控制面在切流后不再自跑调度。权威单一、与既有 `TaskOwnsNewTasks` 语义同构。
- **B. 控制面始终权威 + task-svc 只落库**：保持事件出口在控制面，task-svc 通过 gRPC/回写把变更送回控制面广播。改动小，但引入控制面↔task-svc 回环时延与新的双写一致性问题，且 task-svc 内部其它服务（agent 直连）拿不到事件。
- **C. 外部消息总线（Kafka）做事件权威**：复用仓内既有 Kafka 基础设施做事件源，两侧都订阅。最强一致性，但引入新运维依赖与顺序/重复语义，超出“接线收口”范围，列为 v2。

选 A 的理由：与 `docs/adr/2026-11-25-ai-store-persistence.md` 同构（先把最小依赖的“不静默丢失”补上，把性能优化/方言解耦到 v2），复用已留好的注入点，零新概念，且和 auth 域 `OwnsNewAccounts` 的“归属开关”心智模型完全一致。

## 各事件的接线要求（归属侧 = task-svc 时）

| 信号 | 当前默认 | 期望（切流后） | 失败语义 |
|---|---|---|---|
| 审计 `AuditSink` | `LogAuditSink{}` 只写日志 | 落库到控制面既有审计链（100% 留痕） | 审计失败必须**拒绝/告警**，不得静默丢（对齐 `main.go:118-136` fail-fast 原则） |
| 事件 `EventBus` | `LogBus{}` 只写日志 | 广播到 `/api/v1/events` 与订阅方 | 广播失败重试一次后落“待重发”，不得吞 |
| SSE `SSEBridge` | `StubSSEBridge{}` 不转发 | 真实 bridge → 控制面 SSE hub | 转发失败不得影响主流程，但要计数告警 |
| 调度（Fire/Reclaim） | 控制面进程内 + task-svc 自身 scheduler | **仅 task-svc 执行**（选主后） | 单实例/leader 唯一触发，避免双 fire |

## 迁移与兼容

- **默认（开关全 false）**：行为不变——控制面自跑调度、task-svc 单机可见。现有部署零影响。
- **切流（`TASK_SVC_PROXY_ENABLED=true` + `TASK_SVC_OWNS_NEW_TASKS=true`）**：task-svc `main` 改注入真实 EventBus/AuditSink/SSEBridge；控制面按归属标志关闭本地 `scheduleLoop/reclaimLoop` 的自触发（保留进程内能力但不再 tick，便于回滚）。
- **回滚**：三个环境变量关掉即回到默认双轨前的控制面权威，数据无迁移（事件/审计是追加流，不反向改状态）。

## 测试计划

- 切流开关矩阵：`TaskEnabled/TaskOwnsNewTasks` 四象限下，验证事件/审计/SSE/调度各**只有权威侧**产生一份。
- 任务状态机回归：建/取消/结果/审批各产生恰好 1 条审计 + 1 次广播（无重复）。
- 调度唯一性：双实例 + leader 选举下，`FireDueSchedules`/`ReclaimStaleTasks` 每 tick 只触发一次。
- 失败语义：审计落库失败时拒绝主操作并告警；SSE 转发失败只告警不影响主流程。
- 门禁对齐 `internal/gates`：把“stub 接线 + 归属为 true”纳入与 `authz_wiring_gate_test.go` 同源的“能力已备但默认 noop 却在权威路径上”检查。

## 不做

- 不引入外部消息总线作为 v1 前提（列 v2）。
- 不改任务数据契约、不动 gRPC/HTTP 契约。
- 不触碰产品决策（AI 能力边界、授权设备数强制）。
- 不在本 ADR 内实现——本 ADR 只定模型与判据，落地需 owner 批准后再开独立分支。

## 待 owner 裁决的问题

1. 事件权威是否采 A（归属侧即权威侧），还是先 B（控制面权威 + 回写）过渡？
2. 审计落库的落点：复用控制面既有审计表，还是 task-svc 独立审计存储后聚合？
3. SSE bridge 的真实实现：task-svc 直连控制面 SSE hub 的传输方式（gRPC stream / HTTP / 共享 Redis pub-sub）——需运维输入。
4. 调度双轨的收口粒度：仅裁决“定时 + 租约”，还是连“批量/canary”的触发权威一并在 `TaskOwnsNewTasks` 下收口？

## 实施状态

- **A1（已实施）**：控制面新增 `/internal/v1/events/ingest` 与 `/internal/v1/audit/ingest`（服务令牌 + 租户交叉校验 + 类型白名单 + 未配密钥 503），task-svc 在 `TASK_SVC_CONTROLPLANE_URL` 设置时注入 `events.HTTPIngest`，任务事件真正到达 `/api/v1/events`，审计写入控制面同一条审计链；未设置时保持桩实现并告警（默认行为不变）。
- **A2（已实施）**：调度单权威——控制面在 `TASK_SVC_OWNS_NEW_TASKS=true` 时不再启动本地 `scheduleLoop`/`reclaimLoop`（启动日志写明移交），定时派生与租约回收只由 task-svc 的 scheduler 执行；`internal/gates/task_ownership_gate_test.go` 把「两条 loop 必须先过归属门控」变成构建期红，`internal/controlplane/task_ownership_test.go` 覆盖开关判定。
