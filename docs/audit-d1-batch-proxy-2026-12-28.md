# D-1（代理模式 batch/canary 改走 task-svc）独立审计

- 审计线：assurance-audit（owner 2026-12-28 指派）
- 审计基线：`main@34323de0`（D-1 实现本体为 #353 / `f0a10ace`；其后 #358/#359/#361 对 task-svc 的连线改动已在树内）
- 范围：`internal/controlplane/server_batch_proxy.go`（1080 行）、`server_lifecycle.go` 的 D-1 路由 diff、
  task-svc 的 `gateway_batch.go` / `gateway_canary.go` / `service.go` 相关路径、e2e 断言与代理单测。
- 方法：逐行静态阅读 + 对照本地 handler/task-svc 契约 + 运行单测（非仅看 CI）。
  `go test ./internal/controlplane -run 'TestBatchProxy|TestBatchExecProxy|TestBatchStatusProxy|TestBatchCreateTasksProxy|TestCanaryProxy|TestMergeBatchExecItems' -count=1`
  → `ok github.com/Levango7/OpsMesh/internal/controlplane 0.903s`。
- **结论**：未发现 critical / high 缺陷；路由判据、权限、租户、失败语义与 D-1 口径整体一致。
  发现 **1 个 medium（审计归属丢失）**、**2 个 low**、**1 个 low 边界**，建议在 staging 启用前处理或书面接受。

## 一、契约 / 口径 / 边界核对（先说结论）

| 口径 | 实现事实 | 判定 |
|---|---|---|
| 生效判据唯一 | `s.taskSvcProxied()`（`server_lifecycle.go:843` 起）统一给 `registerTaskRoutes` / `registerBatchCreateRoutes` / `registerBatchCanaryRoutes` / `registerCanaryEnhanceAlias` 使用；与 `cutoverRouter.TaskEnabled()` 同源，本机内嵌 task-svc 强制 local | ✅ |
| 默认/本地行为不变 | 非代理路径仍注册原本地 handler，逐条对应；`registerTaskRoutes` 的根路由代理前置未改 | ✅（单测 + 路由表用例） |
| deviceID 是 API 面标识，AgentId 是执行身份 | 前向：`resolveBatchTargetsForProxy` → `resolveBatchTarget`（`batch_targets.go:20`，device→agent，租户校验）；响应：位置映射优先 + `agentDeviceLookup` 反查回映；不改 task-svc schema | ✅（正常单设备场景；多设备见 L2） |
| 权限对齐本地 | batch-exec POST=`task:write`、batch 状态 GET=`task:read`；`POST /tasks/batch`=`task:write`；canary create/advance=`task:write`、status=`task:read`；traffic-split GET/POST=`task:write`（本地也如此，`canary_enhance.go:90`）、metrics GET=`task:read`；GET 字面量 405 | ✅（与本地逐条对照） |
| 租户边界 | 所有代理入口先 `requireTenantContext` 再 `requireProd`；向上游只带 `X-Tenant-ID`/`X-User-Id`（从已校验 actx 取），**不转发 Cookie/Authorization**；task-svc 侧 batch/canary 用 `X-Tenant-ID` 做租户校验（`gateway_batch.go:243-247`） | ✅ |
| 审批强制（#361） | 代理向 task-svc 的 `approvalRequired` 传 `s.taskApprovalRequired(false)`（batch-exec/canary）或 `s.taskApprovalRequired(body.ApprovalRequired)`（batch 创建），task-svc 网关已接收该字段并写入 Task（`gateway_batch.go:106/137`、`gateway_canary.go:68/87`） | ✅ |
| 不假成功 / 失败语义 | 上游非 201/非 200 原样透传；上游 JSON 不可解析或无法回映 → 502；`TASK_SVC_URL` 空/非法 → 503；传输错误 → 502 通用文案；batch 全失败设备本地 201 + failed（同本地）；canary 任一设备无效 → 400（已知差异，更安全） | ✅ |
| 副作用 | `batch_exec` 审计 / bus / SSE 在代理成功项上按本地同口径补发（`server_batch_proxy.go:491-517`）；canary 不补发，依赖 task-svc 自身 | ⚠️ 见 M1；batch 创建族不补发为文件头已声明的差异 |
| 范围 | 不新增端点、不改 schema、不改默认开关；只在 `TASK_SVC_PROXY_ENABLED=true` + 外部 task-svc 时生效 | ✅ |

## 二、Findings

### M1（Medium）代理层转发的 `X-User-Id` 在 task-svc 侧无人消费：`createdBy` 与 `canary_exec` 审计归属丢失

**位置 / 证据**

- 代理设置头：`internal/controlplane/server_batch_proxy.go:84-89`（注释称「身份只注入 X-Tenant-ID / X-User-Id」，向上游实发）。
- task-svc `extractAuth` **只**从签名 JWT 的 `claims.ServiceID` 取 `UserID`（`services/task-svc/internal/http/gateway.go:106-114`）；
  全 `services/task-svc` grep `X-User-Id` 无任何读取。
- task-svc 落库：`gateway_batch.go:159-163` `CreatedBy: actx.UserID`；`gateway_canary.go:86` `UserID: actx.UserID`（advance 也是 `actx.UserID`，`gateway_canary.go:304`）；`service.go:955-997` `execCanaryPhase(... userID ...)` 的 `emitAudit` 用同一 `userID`。
- compose 的 task-svc 不设 JWT secret、代理又不转发 Authorization → 上游 `actx.UserID` 恒空。
- 对照本地：`server_batch.go:343` / `:511` `CreatedBy: actx.UserID`；canary_exec 审计 `server_batch.go:633-642` 用 `actx.UserID`。

**影响**

代理模式下（= D-1 生效后的默认 compose/生产形态）：
1. `GET /api/v1/tasks/batch/{id}` 与 canary 状态里的 `createdBy` 变成 `""`（本地模式非空）；
2. task-svc 的 `canary_exec` 审计事件 `userID` 为空（若 task-svc 部署了 auditSink）；代理层又因「不重复补发」而没有任何带操作者的 canary 审计 → **canary 操作者审计归属整体丢失**。
3. batch 侧代理自己补发的 `batch_exec` 审计仍带 `actx.UserID`（`server_batch_proxy.go:502-515`），所以 batch 只是响应字段/上游记录缺归属，不是全丢。

**建议**

- 让 task-svc 网关读取受信的 `X-User-Id`（仅内网到达，配合已有 `X-Tenant-ID` 信任边界；或在服务间令牌里带 actor）并写入 `actx.UserID`；或
- 代理层对 canary 补发带 `actx.UserID` 的 `canary_exec` 审计并回填 `createdBy`（需与 task-svc 已发审计去重，注意双写）；并给 e2e 加「createdBy 非空」断言（现有 e2e 未断言）。

### L1（Low）task-svc 路径不继承控制面 `OPSMESH_TASK_MAX_RETRIES` 配置（batch/canary 固定回退 3）

- 本地 `handleBatchExec` / 灰度 / 批量创建都带 `MaxRetries: s.cfg.TaskMaxRetries`（`server_batch.go:303`、`:620`、`server_tasks.go:550`；flag 默认 3，可由 `--task-max-retries`= `OPSMESH_TASK_MAX_RETRIES` 改，`internal/config/config.go:706/1006`）。
- 代理的 upReq 没有该字段（`server_batch_proxy.go:295-305 / 679-688 / 819-831`），task-svc 网关结构体也无 `maxRetries` → `service.CreateTask` 把 0 补成 3（`service.go:143-144`）；canary 同理（`service.go:977-978`）。
- 影响：只有把 `OPSMESH_TASK_MAX_RETRIES` 配成 ≠3 的部署才会出现「同一控制面，本地/代理两种重试上限」；默认 3 的 compose/Helm 不受影响。属配置口径漂移，不阻塞 GO。
- 建议：给 task-svc batch/canary HTTP 入参加可选 `maxRetries` 并透传；或在 runbook 写明该配置在代理模式下不生效。

### L2（Low）状态回映的 agent→device 反查在多设备 agent 上有歧义（可能是非请求的那台）

- `agentDeviceLookup`（`server_batch_proxy.go:154-194`）对同 agent 的多个设备按 `!Retired && Managed` 优先、`DeviceID` 字典序最小取一个；`handleBatchStatusProxy` / `handleCanaryStatusProxy` 的状态查询只用它反查（`:575-587`、`:929-955`）。
- 创建响应有请求内 FIFO 映射（`originalTargetQueue`）所以是准的；但跨请求的「状态查询」已丢失原始 deviceID（task-svc 的 batch payload / task 只存 AgentId）。
- 场景：同一 agent 同时有占位设备 `dev-<agentID>` 与 onboard 的真设备（都 managed、未退役），且请求选的是字典序较大的那个 → 状态页回显的是另一台 device。任务实际仍在该 agent 上执行（不影响执行正确性），但 UI 设备列/审计读起来会指错设备。
- 建议：把原始 deviceID 存进 task-svc 的 batch/canary payload 项（或任务字段）供回映；或至少在 runbook 把「一 agent 多设备时状态 deviceID 可能为同 agent 的最小 deviceID」列为已知边界。现有 D-1 测试数据是一 agent 一设备，未覆盖该场景。

### L3（Low）「全失败批次」的本地回落记录在 task-svc 不可达时查不到（502）

- `writeLocalAllFailedBatch` 把全解析失败批次写本地 `s.batches`/TaskRecord（`:454-489`）；但状态查询**先**转发上游，只有收到 404 才回落本地（`:551-563`）。
- task-svc 挂掉时传输错误直接 `writeTaskSvcError` 502（`forwardTaskSvcJSON` `:90-93`），永远不会看本地记录 → 这类只在本地有记录的批次在 task-svc 故障窗里无法查状态（其它正常批次本来也 502，属可接受，但「本地全失败」这一条其实不依赖 task-svc）。
- 建议：状态查询前先看本地是否存在该批次（或 on transport error 再查本地再决定 502）。

### Nit

- `handleBatchExecProxy` 未做本地同款 `s.metrics.SetQueueDepth`（队列深度指标滞后一次）；不影响正确性。
- 文件头「已知差异」可把 M1 的 `createdBy` 为空、L1 的重试上限差异一并列明，避免被当成等价。

## 三、已验证良好的点（抽样）

- `TestBatchProxy_RouteTableNoConflictAndMethodSemantics` 等 11 个 Test 函数（含子测）覆盖：路由表不 panic、GET 方法语义、device→agent 翻译与顺序合并、
  状态回映、全失败回落、上游错误透传/不可达/URL 非法、batch 创建族、canary 全路径、回映退化路径、只读身份 403、校验先于上游。
- 代理单测本次独立运行通过（0.903s，见头部命令）。
- `realstack_ui.spec.js` 第 4 条已升级为 batch 终结态断言（`succeeded`/任务 `done|completed`），不再是只断言 201；
  main `f0a10ace` 的 `E2E (real backend)` / `E2E (security)` / `Race detector` / `build-test` 均为 success（check-runs 实查）。
- 关键安全面：不转发 Cookie/Authorization（只注 X-Tenant-ID/X-User-Id）；所有入口先 `requireTenantContext` + `requireProd`；
  device 解析 `resolveBatchTarget` 做租户/retired/managed 校验；上游不可达/非法响应不伪装成功。

## 四、审计边界（未覆盖）

- 未在本机重启 compose 真栈复跑 UI（本轮为静态+单测；2026-12-25 本线已做过真栈 UI 手验，D-1 后主 CI E2E 绿）。
- 未 fuzz、未做并发压测；未审 task-svc 全部表结构与其它域。
- 未对 #361 引入的审批语义做独立验证（仅确认 `approvalRequired` 字段链路存在）。
- 以上 findings 的「影响」按代码路径推得；M1/L2 建议用真栈 E2E 做一次复现确认后再定性是否升/降级。

## 五、处置记录（2026-12-29）

- **M1 / L1 / L3**：已修并合入 main（PR #378，squash `63746ded`）——`X-User-Id` 落到 `createdBy`/canary 审计 userID（仅无 token 身份时采信，token 身份优先）；`maxRetries` 经 batch-exec / batch 创建 / canary 透传；全失败批次本地回落记录查询本地优先（task-svc 不可达仍可查）。
- **L2 / Nit**：已修（PR #380）——`displayDeviceIDs` 与 `deviceIDs` 等长平行透传并由 task-svc 持久化/回显，控制面代理状态回映优先上游原始 deviceID（旧记录仍回退设备反查）；`handleBatchExecProxy` 成功路径补 `s.metrics.SetQueueDepth(...)`；同批把 task-svc canary service 三处租户校验改 `SameTenant`（空租户归一 default）。
- **文件头已知差异**：M1/L1 差异已随修复消除；`displayDeviceIDs` 为可选字段，直连 task-svc 未传时行为不变。
- 回归测试：`internal/controlplane/server_batch_proxy_audit_test.go`（L1/L2/L3/Nit）、`services/task-svc/internal/http/d1_audit_residuals_test.go`（M1/L1/L2）、`services/task-svc/internal/service/canary_l2_test.go`（空租户归一）；两批修复均做过变异反证（改坏必红）。
