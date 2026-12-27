# TD-60 task 域切流真进程冒烟证据

> 配套 `docs/td60-task-cutover-runbook.md`（机制与运维步骤）与
> `docs/td60-task-contract-audit.md`（后端两侧逐字段契约）。
> 本文档只记录**真进程冒烟**的实测证据，不复述 runbook。

## 1. 是什么

`deploy/scripts/smoke-task-cutover.sh` 在本机起两个真实二进制
（控制面 `cmd/opsmesh` + task-svc `services/task-svc/cmd/task-svc`，均 memory 后端），
在真链路上验证 task 域切流的四个机制面：

1. **基线**：全开关默认时两侧都能建任务（双写形态，正是切流要消掉的）。
2. **代理面**：`/api/v1/task-svc/tasks` 经聚合层落到 task-svc（201）；`/api/v1/admin/service-routing` 如实报告 task 域转发状态。
3. **增量开关**（`TASK_SVC_OWNS_NEW_TASKS=true`，总闸 `TASK_SVC_PROXY_ENABLED=true`）：
   新任务归 task-svc 持有——单建经根路由代理透明落到 task-svc（201）；批量下发/批量执行/灰度创建
   与读路径（GET 列表）同判据（`taskSvcProxied()`，D-1 ① 2026-12-26 起 batch/canary 也走代理）
   经代理落到 task-svc（201/200，代理层做 device→agent 解析与响应 deviceID 回映），不再有 409 闸门。
4. **域停用**（`OPSMESH_SERVICE_PROXY=task`）：停用列表只停 `/api/v1/task-svc/*` 别名（404），
   不停主代理（任务根路由/批量/灰度仍经代理落到 task-svc）；两个开关都打开时建任务入口不得 409
   （否则单体"读得到任务、建不了任务"自伤式停摆）。
5. **回退**：总闸与增量开关都关回 `false`（重启）后本地建任务恢复 201。

task 域**没有名册**——名册的键是用户名，而"任务归谁"是新任务的全局决策
（存量任务在某一侧的 tasks 表里，没有按请求路由的键）。故 task 域切流 =
整域开关 + 增量开关，不存在 `cutover-migrate`/`cutover-unroute` 这类搬号 job。

## 2. 怎么跑

```bash
bash deploy/scripts/smoke-task-cutover.sh        # 约 1 分钟；需 go 工具链与 curl
```

端口：控制面 19680(HTTP)/19681(gRPC)/19682(metrics)，task-svc 19690(HTTP)/19691(gRPC)
（刻意避开本机 dev 栈与 auth 冒烟端口）。**未接入 CI**（需两个空闲端口、起两个进程）；
切流批次执行前建议本地复跑一次。

## 3. 实测结果（2026-12-20，D-1 ① 之前，退出码 0）

```
== 0. 双进程在听 ==
  [PASS] task-svc 健康检查 200
  [PASS] 控制面在听（任务列表 HTTP 400）
== 1. 基线（全开关关）：两侧都能建任务 ==
  [PASS] 控制面本地建任务 201（基线）
  [PASS] task-svc 建任务 201（基线；双写形态成立）
== 2. 代理面：/api/v1/task-svc/tasks 经聚合层落到 task-svc ==
  [PASS] 代理前缀 /api/v1/task-svc/tasks 落到 task-svc（201）
  [PASS] service-routing 报告 task 域状态
== 3. 增量开关打开：单建经根路由代理归 task-svc，批量三入口 409 + 指引 ==
  [PASS] 单建入口经根路由代理落到 task-svc（201，新任务归对侧持有）
  [PASS] task-svc 侧可取回 b0eae2f1-7236-4a77-bba0-3e7c1c113798（归属对侧确认）
  [PASS] 入口 /api/v1/tasks/batch 409（归属闸门）
  [PASS] 入口 /api/v1/tasks/batch-exec 409（归属闸门）
  [PASS] 入口 /api/v1/tasks/canary 409（归属闸门）
  [PASS] 批量入口 409 文案指引去 task-svc 侧
  [PASS] 读路径不受归属闸门拦截（GET /api/v1/tasks 200，经根路由代理读 task-svc）
== 4. 联锁：域停用（OPSMESH_SERVICE_PROXY=task）时不得 409 ==
  [PASS] 域停用时单建未被 409（联锁生效，实得 201）
  [PASS] 域停用时批量下发落回本地 201（联锁：域停用优先于增量开关）
== 5. 回退：域恢复 + 增量开关关回 false（重启）后本地可建 ==
  [PASS] 回退后本地建任务 201（域恢复 + 开关关）

===================================================
  task 域切流冒烟：PASS=16  FAIL=0
===================================================
```

**结论：PASS=16 / FAIL=0，退出码 0。**

### 3.1 2026-12-27 复跑（D-1 ① 落地后，PASS=21 / FAIL=0，退出码 0）

> 触发：12-27 本地 TD-60 预演时本脚本报 4 个 FAIL——根因不是功能回归，而是 D-1 ①
> （PR #353，2026-12-26 合入）把 batch/batch-exec/canary 从「409 归属闸门」改为「代理到
> task-svc」，§3 的旧期望过期。按 D-1 语义重写 §3：batch `targets` → 201（`created` 非空）、
> batch-exec `deviceIDs` → 201（回显 `batchID` + deviceID 回映原设备）、canary
> `deviceIDs`+`strategy:"percentage"` → 201（回显 `canaryID` + deviceIDs 回映）、缺 strategy → 400。
> 同时把 §4 的「落回本地」断言改为可判别实测：别名 404 + 批量 201 且 `ts_get`=200 证落在 task-svc。
>
> 复跑又抓出一个真缺陷：task-svc `main.go` 从未调用 `svc.SetCanaryStore(...)`（注释声明五个 store
> 同源但只接了四个）⇒ 真进程 `POST /api/v1/tasks/canary` 恒 503 `canary store not available`。
> 此前 canary 留在控制面本地 handler 且 gateway 单测自己调了 `SetCanaryStore`，缺口被掩盖；
> D-1 ① 把 canary 代理到 task-svc 后暴露。已修：main.go 补 `cs store.CanaryStore` 同源赋值
> （memory=`memStore` / SQL=`ms`）+ `svc.SetCanaryStore(cs)`，新增 AST 接线守卫
> `services/task-svc/cmd/task-svc/main_test.go`（变异：移除该调用 → 判红；恢复 → 过）。

```
== 3. 增量开关打开：单建与批量/灰度入口都经代理落到 task-svc（D-1 ①），读走代理 ==
  [PASS] 单建入口经根路由代理落到 task-svc（201，新任务归对侧持有）
  [PASS] task-svc 侧可取回 0a128bc9-ee35-46d8-8781-58199a36f211（归属对侧确认）
  [PASS] 批量下发经代理落到 task-svc（201，created 非空）
  [PASS] 批量执行经代理落到 task-svc（201，batchID + deviceID 回映）
  [PASS] 灰度创建经代理落到 task-svc（201，canaryID + deviceIDs 回映）
  [PASS] 灰度创建缺 strategy 被拒 400（代理校验与本地同口径）
  [PASS] 读路径不受归属闸门拦截（GET /api/v1/tasks 200，经根路由代理读 task-svc）
== 4. 域停用（OPSMESH_SERVICE_PROXY=task）：别名 404、主代理仍在、建任务入口不得 409 ==
  [PASS] 域停用后 /api/v1/task-svc/* 别名 404（停用列表生效）
  [PASS] 域停用时单建 201（主代理仍落 task-svc，不被 409）
  [PASS] 域停用时批量下发 201 且落 task-svc（主代理不受停用列表影响，不被 409）
== 5. 回退：总闸关回 false + 增量开关关回 false（重启）后本地可建 ==
  [PASS] 回退后本地建任务 201（总闸 + 增量开关均关）

===================================================
  task 域切流冒烟：PASS=21  FAIL=0
===================================================
```

**结论：PASS=21 / FAIL=0，退出码 0。**

## 4. 关键判读

- **归属验证取回的是真实 UUID**（`b0eae2f1-…`），而非存根伪造的 `task-<纳秒>` 号：
  证明单建确实经根路由代理落到**真 task-svc** 并入库，而非控制面本地 store 或存根。
  这是"新任务归 task-svc 持有"不变式的直接证据。
- 归属验证用 `ts_get` 直读 task-svc REST 网关（`$TS/api/v1/tasks/{id}`）取回，
  与代理路径独立，交叉确认任务归属对侧。

## 5. 本次冒烟为对齐当前代码所做的三处修正（均有实测依据）

1. **身份信任硬化适配**：控制面已拒绝裸 `X-User-Id`/`X-Tenant-ID` 头
   （`internal/controlplane/http_infra.go` `requireTenantContext`：头非空但无凭证一律 401，
   除非 `--trust-gateway-headers`）。冒烟在**可信本地网关**后运行，故给控制面启动加
   `--trust-gateway-headers`（错误文案自证的 seam，不削弱鉴权；demo 非生产模式不受
   生产强制 false 约束）。修正前 9 项全红（401），修正后鉴权全通。
2. **gRPC 接线**：根路由代理（`/api/v1/tasks` GET/POST）经 task-svc gRPC，
   控制面需 `OPSMESH_TASK_SVC_GRPC_ADDR=127.0.0.1:19691` 指向 task-svc gRPC 端口
   （compose/helm 同款 env）。未接线时客户端留存根，单建 201 与读 503 都是存根行为，
   冒烟失去"真进程"意义。接线后 `Task service 客户端初始化成功`，单建/读均打到真 task-svc。
3. **task-svc 全程存活**：第 3/4/5 节只重启控制面翻转开关。原脚本 `purge` 连 task-svc
   一起杀，导致控制面 gRPC dial 打空留存根。改为 `purge_cp`（只杀控制面），task-svc 全场存活。

## 6. 与 runbook 的关系

runbook §2.4 抽验表已按 2026-12-27 复跑订正（D-1 ①）：总闸开启时单建 POST `/api/v1/tasks`、
批量下发 `/api/v1/tasks/batch`、批量执行 `/api/v1/tasks/batch-exec`、灰度创建
`/api/v1/tasks/canary` 全部经代理落到 task-svc（**201**），GET 列表 **200**（代理读）。
旧版 runbook/冒烟曾把批量三入口期望写成 409（那是归属闸门只在本地 handler 生效时的形态；
2026-12-20 版本的单建期望 409 更是根路由代理 `registerTaskRoutes`→`handleTaskProxy` 加入前的心智模型）。
409 闸门只存在于本地 handler（非代理模式 / 绕过 mux 直调 handler 的单测
`task_ownership_gate_test.go`），真实 HTTP 路径下代理模式已被代理。
