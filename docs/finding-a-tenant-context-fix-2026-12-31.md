# Finding A 修复：服务面 transport 以已验签上下文租户为准（2026-12-31）

- 认领线：zcode（owner 2026-12-31 拍板「那就做吧」= 按 `docs/semantic-rulings-2026-11-01.md` §三方案 A 修复）
- 基线：`main = 2985e51e`（#390 已合）
- 范围：`docs/audit-empty-tenant-wildcard-2026-12-31.md` §三 Finding A 全部条目 + 同族按 ID 访问归属校验（device/portal/alert-svc escalation/gpu/task-svc schedules）
- 不在本批：Finding B（gRPC 鉴权默认关 / Helm 模板强制 env）、auth-svc 宽松 `tenant.Middleware`、登记式门禁（审计 §六，另批）

## 一、语义（统一入口）

新增 `pkg/tenant` 两个 helper（`pkg/tenant/tenant.go`）：

| helper | 语义 |
|---|---|
| `RequestTenant(ctx, selfReported)` | ctx 有已验签租户时以 ctx 为准：自报值（query/body/path）为空或与 ctx 一致 → 返回 ctx 租户；自报他租户 → `ErrTenantScopeMismatch`（调用方映射 403）。ctx 无租户（未挂中间件的单元测试/兼容直调）→ 回退自报值。 |
| `AuthorizedTenant(ctx, resourceTenant)` | 按 ID 访问资源时校验归属：ctx 有租户 → `SameTenant(ctxTenant, resourceTenant)`（空租户归一 `default`，不做空即放行）；ctx 无租户 → 放行（兼容既有直调/测试）。 |

生产 6 个服务的 `/api/` 均挂 `tenant.RequireTenant`（`device/portal/alert/aio/gpu/task` 各自 `cmd/*/main.go`），因此生产路径全部走「ctx 租户权威」；`?tenantID=` / body `tenant_id` / `tenantId` / path 租户仍被接受当且仅当为空或等于已验签租户，跨租户自报由「返回他租户数据」改为 **403**。

## 二、逐服务改动

### 1. device-svc（`services/device-svc/internal/http/gateway.go`）

- 列表/过滤：`GET /api/v1/devices`、`/agents`、`/cmdb/cis`、`/cmdb/relations/{id}`、`/discovery/devices` 的 `?tenantID=` 改为 `RequestTenant`，租户 A 传 `?tenantID=B` → 403。
- 创建/更新：设备/Agent/CI/发现任务/自动纳管的 body `tenantID` 一律经 `RequestTenant` 后落 ctx 租户（冲突 403）；PUT 不允许把资源改到别的租户。
- 按 ID 归属校验（`AuthorizedTenant`，跨租户 → 403）：`GET/PUT/DELETE /api/v1/devices/{id}`、`POST /{id}/heartbeat`、`GET /{id}/status`、`POST /{id}/provision`、`GET /{id}/metrics`、`GET /{id}/system`、`GET /api/v1/agents/{id}` 与 `POST /{id}/heartbeat`、`GET/PUT/DELETE /api/v1/cmdb/cis/{id}`、`GET /api/v1/discovery/jobs/{id}`。
- `provision`/`metrics`/`system` 的归属比较对象由「query 自报 vs 设备租户」改为「已验签 ctx 租户 vs 设备租户」。

### 2. portal-svc（`services/portal-svc/internal/handler/handler.go`）

- `requests`（create/list/detail/update/cancel/approve/reject）、`approvals`（list/approve/reject）、`cost`（overview/utilization/recommendations/savings）、`cost/budget`（GET query / POST body）、`quotas`（列表按 ctx 过滤；`/quotas/{tenant}` 与 `/usage` path 冲突 403）、`dashboard/stats|activity` 全部改为 `RequestTenant`。
- 按 ID 的请求/审批动作新增 `authorizeRequestID`（`AuthorizedTenant(existing.TenantID)`）：跨租户读/改/删/审批他租户申请 → 403，且资源状态保持不变。

### 3. alert-svc escalation HTTP（`services/alert-svc/internal/server/escalation_http.go` + `internal/escalation/escalation.go`）

- `POST/GET /api/v1/escalation/policies`、`POST/GET /api/v1/oncall/schedules`：创建落 ctx 租户，列表按 ctx 租户过滤；自报他租户 403。
- `GET /api/v1/escalation/active`：新增 `Escalator.ListActiveEscalationsForTenant(tenantID)`，按 `PolicyID → Policy.TenantID` 归属过滤（空 tenantID 保持全量契约）；tenant-a 不再看到 tenant-b 的活动升级。
- `GET /api/v1/oncall/current`：`schedule_id` 分支校验排班归属（`AuthorizedTenant(schedule.TenantID)`），跨租户 403；`tenant_id` 分支经 `RequestTenant`。

### 4. aio-svc（`services/aio-svc/cmd/aio-svc/main.go`）

- 将巡检两条路由抽为 `registerInspectionRoutes(apiMux, inspector)`（原 main() 内联无法 HTTP 单测）。
- `POST /api/v1/inspection/run`（body `tenant_id`）、`GET /api/v1/inspection/risk`（query `tenant_id`）改走 `resolveInspectionTenant`（`RequestTenant`）：ctx 租户权威，跨租户自报 403。

### 5. gpu-svc（`services/gpu-svc/internal/handler/handler.go`）

- `POST /api/v1/gpu/workloads`：body `tenantId`/`tenant_id` 经 `RequestTenant` 后落 ctx 租户（冲突 403）；`GET /workloads` 按 ctx 租户过滤。
- `GET/PUT/DELETE /api/v1/gpu/workloads/{id}` 与 `POST /{id}/scale` 新增归属校验（跨租户 403）；PUT 不允许改租户归属。
- `quotas`：GET 列表按 ctx 过滤、POST body `tenant_id` 落 ctx 租户、`GET /quotas/{tenant}` 冲突 403。
- `GET /api/v1/gpu/schedule/queue`：响应按 ctx 租户过滤（`gpu_queue_depth` gauge 仍统计全局）。

### 6. task-svc（`services/task-svc/internal/http/gateway.go`）

- `GET /api/v1/schedules`：删除「`actx.TenantID=="default"` 时 `?tenantID=` 覆盖」分支；自报租户与 `extractAuth` 租户不一致 → 403（default 身份也不能再读他租户）。
- 同族按 ID：`GET/PUT/DELETE /api/v1/schedules/{id}` 与 `POST /{id}/pause|resume` 新增 `checkScheduleTenant`（`SameTenant(actx.TenantID, schedule.TenantId)`，跨租户 403）；PUT 强制 `body.TenantID = actx.TenantID` 防改归属。
- 创建 schedules 原已强制 `body.TenantID = actx.TenantID`，未变。

## 三、测试与变异反证

新增/扩展测试（均用真实 `tenant.RequireTenant("")` 中间件 + `X-Tenant-ID` 头模拟已验签上下文）：

- `pkg/tenant/tenant_identity_test.go`：`TestRequestTenant_FindingA`、`TestAuthorizedTenant_FindingA`
- `services/device-svc/internal/http/gateway_tenant_test.go`：4 个（列表/创建/详情 IDOR/发现任务）
- `services/portal-svc/internal/handler/handler_tenant_test.go`：2 个（requests/approvals、cost/budget/quota/dashboard）
- `services/alert-svc/internal/escalation/escalation_tenant_test.go` + `services/alert-svc/internal/server/escalation_http_tenant_test.go`
- `services/aio-svc/cmd/aio-svc/main_test.go`：`TestFindingA_AioInspectionTenantScope`
- `services/gpu-svc/internal/handler/handler_tenant_test.go`：2 个（workload、quota）
- `services/task-svc/internal/http/gateway_tenant_test.go`：列表 default 覆盖 + 详情/pause/resume/删除越权

本地验证（2026-12-31）：

- `go build ./...` PASS；`gofmt -l` 改动文件为空。
- `go test ./pkg/tenant/... ./services/{device,portal,alert,aio,gpu}-svc/... ./services/task-svc/internal/http/... ./internal/gates/...` 全 PASS。

变异反证（改坏 → 对应测试红，测完即还原）：

| 变异 | 结果 |
|---|---|
| A：`RequestTenant` 忽略 ctx 直接返回自报值 | `pkg/tenant` + device/portal/alert/aio/gpu 的 FindingA 测试全部 FAIL（task-svc 不经 `RequestTenant`，由 D 单独覆盖） |
| B：`AuthorizedTenant` 恒 true | `pkg/tenant` + device（详情/发现任务）+ portal（审批/请求）+ alert（oncall）+ gpu（详情/scale）的负例 FAIL |
| C：`ListActiveEscalationsForTenant` 去掉租户过滤 | escalation/服务端两个 active 测试 FAIL |
| D1：task-svc `handleListSchedules` 还原旧 default 覆盖分支 | `TestFindingA_TaskSvc_ScheduleListTenantScope` FAIL（default 身份读到他租户返回 200 而非 403） |
| D2：task-svc `checkScheduleTenant` 恒放行 | 同测试 FAIL：`GET /api/v1/schedules/{id}` 返回 200（body 含 tenant-b 的 sched-b）而非 403 |

## 四、兼容性与遗留

- 兼容：省略自报租户、或自报值与已验签租户一致的既有调用方行为不变；控制面 `service_proxy`（剥离并重注入 `X-Tenant-ID`）路径不受影响。跨租户自报由「静默读他租户」变为 403，属安全修复的预期行为变更；未改 `docs/api/openapi.yaml`（服务面直连端点不在其文档契约内）。
- 未覆盖/遗留：
  - Finding B（task-svc/alert-svc/controlplane gRPC 鉴权默认关、生产 Helm/compose 强制 env）未动。
  - auth-svc 仍用宽松 `tenant.Middleware`（空租户兜底 default），且其业务 handler 未纳入本批。
  - 登记式空租户通配门禁（审计 §六）未做，建议下一批单独 PR。
  - 本批按审计 Finding A 清单 + 同族按 ID 归属；其他服务的按 ID 路径未全面扩面（另案审计）。
