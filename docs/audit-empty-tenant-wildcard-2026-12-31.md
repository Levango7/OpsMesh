# 空租户 fail-closed 二期：残余 `tenantID == ""` 通配语义只读审计（2026-12-31）

- 审计线：zcode（owner 2026-12-31 选「1：只读审计」，不先改代码）
- 基线：`main = 3e77ddb6`（#386 已合；v0.18.2 已全绿发布）
- 范围：`#369` 一期收口（`pkg/tenant.SameTenant` / `tenantguard.TenantSame` / `internal/gates/tenant_empty_bypass_gate_test.go`）**之后**仍留在非测试 Go 源码里的
  `tenant... == ""` / `tenant... != ""` 条件，逐类判定「设计用途（system-level 可选过滤 / 归一 default / fail-closed）」还是「HTTP/gRPC 可达的 fail-open」。
- 方式：静态全仓扫描 + 调用链/入口鉴权核对；**只读，不改任何代码、配置、测试**。纯代码路径推得，未起真栈做跨租户打靶。

## 一、结论摘要

1. **`#369` 一期的 HTTP 面空租户结论在现行 main 仍成立**：
   - 控制面所有业务 handler 经 `requireTenantContext`（`internal/controlplane/http_infra.go:127-201`）——头空时回退 token 租户，两者皆无时 400/401，**不会产出空租户上下文**；联邦入站还额外要求非空 `X-Tenant-ID`（`:139-142`）。
   - 12 个 HTTP 服务中 11 个已把 `/api/` 包进 `tenant.RequireTenant`（auth-svc 仍是宽松 `tenant.Middleware`，空租户兜底 `default`；见 §四）。
   - 因而 `#369` 后残留的 store/engine 层「空 = 全租户」通配，**不能从上述 HTTP 入口以空租户身份触达**。
2. **残留规模（全仓非测试 Go，基线 3e77ddb6）**：匹配 `[Tt]enant... !=/== ""` 共 **747 行 / 234 文件**，分类：
   | 类别 | 行数 | 含义 |
   |---|---|---|
   | 过滤/检查仅当非空（`X != "" && ...` 以及 `X == "" || ...` 放行） | **324** | 空值=跳过过滤/通配（本审计核心） |
   | 空值归一 `default`/默认租户（`if tenant == "" { tenant = "default" }`） | **144** | fail-closed 归一口径，安全 |
   | 空值即拒（return/400/401/403/error） | **233** | fail-closed 必填校验，安全 |
   | 其它（多为归一/必填，见 §五清单） | **46** | 逐条已读，安全或设计语义 |
   - 324 行「空=通配」的分布：`internal/store/**` 149、`services/task-svc/internal` 35、`internal/controlplane` 31、`internal/cmdb` 19、`services/device-svc/internal` 15、`services/config-svc/internal` 12、`services/alert-svc/internal` 10、`internal/deploy` 9、`internal/orchestration` 8、`internal/ai` 6、`services/portal-svc/internal` 6、`internal/logstore` 5、`internal/cost` 4、`internal/approval` 2、`pkg/tenant` 2、`services/log-svc/internal` 2、`internal/agent`/`internal/aiops`/`internal/alertengine`/`internal/cron` 各 1。
   - **它们几乎全是 store/engine 层的显式「可选过滤」契约**（如 `ListTasks(ctx, tenantID)` 传空=不过滤；`services/alert-svc/internal/escalation/escalation.go:157-167` 注释即「tenantID 为空返回全部」），与 `docs/semantic-rulings-2026-11-01.md` §2.4 的既有定性一致：**风险不在这一层本身，而在上层 transport 把空值/自报值喂下来**。
3. **本次审计确认两类仍 open 的相邻风险（不是「空租户 HTTP 洞」，但同属租户边界 fail-open，建议单独立项）**：
   - **A（高优先，HTTP 可达）服务面「自报租户覆盖已验签租户」**：多个微服务 handler 在 `tenant.RequireTenant` 之后**不消费上下文租户**，仍从 query/body 取 `tenant_id`/`tenantID` 作为作用域。已验签租户 A 可通过改 query/body 读写租户 B。这**不是新发现**——`docs/semantic-rulings-2026-11-01.md` §1 已立案并等 owner 裁决、`docs/p0-truth-audit-2026-11-27.md` P0-5、`docs/p4-security-audit-2026-11-29.md` P4-1 均有登记；**#369 一期只改了空租户写法，未改自报租户信任，故 2026-12-31 仍在**。逐点证据见 §三。
   - **B（配置边界）gRPC 面在鉴权开关默认关闭时可达空租户/无鉴权**：task-svc `TASK_SVC_GRPC_AUTH_SECRET` 空 ⇒ `skipTenantScope=true`（`services/task-svc/cmd/task-svc/main.go:191-205`）；alert-svc `ALERT_SVC_GRPC_TOKEN` 空 ⇒ gRPC 无鉴权且 `ListRules` 恒 `engine.ListRules("")` 返回全租户（`services/alert-svc/internal/service/service.go:167-176`）；控制面 gRPC 在 `--require-auth=false` 时取消/查询可用请求体租户（`internal/controlplane/grpc/grpc.go:740-763`）。两者均已在 `docs/operations.md:1219-1235` / `docs/task-grpc-auth.md` 声明为显式 opt-in 且出厂只绑 loopback；属**配置边界**，生产应强制开启。
4. **`#369` 门禁有明确盲区**（不是回退，是判据覆盖不足）：
   - 门禁只扫 `internal/controlplane/**` 与 `services/**`，且只匹配字面 `TenantID != "" &&`（`internal/gates/tenant_empty_bypass_gate_test.go:33-46`）。
   - 同一扫描目录里仍漏掉 **113 行**同类 `!= ""` 写法：小写 `tenantID != ""`（store 层为主：task-svc store 26、device store 14、config store 12…）、`req.TenantId != ""`、`tenant != "" &&`、`ci.TenantID != "" &&` 等；仓库其他目录（`internal/approval`、`internal/alertengine`、`internal/ai`、`internal/cmdb`、`internal/store` 等）完全不在扫描面。
   - 但**不建议**直接把 `tenantID != ""` 全量拉红（324 处大多是合法 store 可选过滤；233 处 `== ""` 是 fail-closed 必填校验），会制造大量误报。可行方案见 §六（登记式门禁）。

## 二、入口可达性核对（空租户到底能不能进来）

| 入口 | 空租户可达？ | 证据 |
|---|---|---|
| 控制面 HTTP（`/api/*`） | **否**：`requireTenantContext` 头空回退 JWT，两者皆无 400/401；联邦入站要求非空头 | `internal/controlplane/http_infra.go:127-201`（`:139-142` 联邦非空；`:150-169` 交叉校验） |
| 控制面 gRPC | **配置相关**：`RequireAuth=true` 拒绝空租户；`false` 时 agent 裸注册落 `default`（非空），`CancelTask` 等取请求体租户（可空→store 通配） | `internal/controlplane/grpc/grpc.go:238-275`、`:430-450`、`:740-763` |
| task-svc HTTP（`/api/`） | **否**：`tenant.RequireTenant` 裹 `/api/`；`extractAuth` 初值 `default` 且从未写空 | `services/task-svc/cmd/task-svc/main.go:255-268`；`internal/http/gateway.go:92-137` |
| task-svc gRPC | **配置相关**：`TASK_SVC_GRPC_AUTH_SECRET` 空 ⇒ `skipTenantScope=true`（保留既有部署行为）；`ownedTask` 仍以任务自身租户回填 `req.TenantId`（故 service 层 `req.TenantId != ""` 只是纵深） | `cmd/task-svc/main.go:191-205`；`internal/server/server_ownership.go:15-42`；`internal/server/server.go:119-190` |
| device-svc HTTP | **否**（RequireTenant，`:194` 传入 RegisterRoutes）；但 handler **不读上下文租户**，用 `?tenantID=`（→ §三 A） | `services/device-svc/cmd/device-svc/main.go:162,194,221-233`；`internal/http/gateway.go:125,274,322,385,472,568,689` |
| log-svc HTTP | **否**；且它**正确示范**：`tenantID` 只从 `TenantIDFromContext` 取（忽略 query） | `services/log-svc/cmd/log-svc/main.go:265`；`internal/httpapi/http.go:194-205` |
| config / portal / alert / aio / autoscaler / gpu / incident / runbook HTTP | **否**：`/api/` 均包 `tenant.RequireTenant` | `services/{config,portal,alert,aio,autoscaler,gpu,incident,runbook}-svc/cmd/*/main.go` 各自 `mux.Handle("/api/", tenant.RequireTenant(authSecret)(apiMux))` |
| auth-svc HTTP | **宽松**：仍 `tenant.Middleware`，无租户兜底 `default`（非空），但 auth-svc 的 handler 未纳入本轮 query-tenant 清单 | `services/auth-svc/cmd/auth-svc/main.go:205`；`pkg/tenant/tenant.go:356-369` |
| alert-svc gRPC | **配置相关**：`ALERT_SVC_GRPC_TOKEN` 空 ⇒ trace+ratelimit only，无租户校验；`ListRules` 固定 `engine.ListRules("")` 返回全租户 | `services/alert-svc/cmd/alert-svc/main.go:143-155`；`internal/server/server.go:49-52`；`internal/service/service.go:166-176` |

结论：**空租户 HTTP 面已被 `#369` 收口**；残留的「空=全」是 store/engine 的显式契约，在 HTTP 不可达；真正可被普通已认证调用方利用的是 §三 A 的「自报租户覆盖」与 §四 B 的 gRPC 默认无鉴权边界。

## 三、Finding A（高优先，已在前案登记、现行仍在）：自报租户覆盖已验签租户

> **状态（2026-12-31 当日修）**：owner 拍板后本清单已按前案方案 A 修复（device-svc / portal-svc / alert-svc escalation / aio-svc / gpu-svc / task-svc schedules + 同族按 ID 归属校验），逐服务补「ctx 租户 A + 自报 B ⇒ 403」负例与变异反证；实现与遗留见 `docs/finding-a-tenant-context-fix-2026-12-31.md`。Finding B（gRPC / 部署模板）与登记式门禁未动。

### A1. device-svc（`internal/http/gateway.go`）
- 已挂 `RequireTenant`（`cmd/device-svc/main.go:194`），但 `gateway.go` 全文无 `TenantIDFromContext`，作用域全部来自 query/body：
  - `:125` `ListDevices(q.Get("tenantID"), ...)`（`/api/v1/devices` 列表；传他租户即读他租户设备）
  - `:274-276` provision 用 `?tenantID=` 与设备租户比较后**签发 install token**（未与上下文租户比较）
  - `:322-324` metrics、`:385-387` system 清单：同上
  - `:472-473` agents 列表、`:568` cmdb cis、`:689` discovered devices、`:641/702` auto-provision 请求体 `tenantID`
- 影响：任何持有效租户身份（或开发模式任意 `X-Tenant-ID`）的调用方凭 `?tenantID=B` 可读 B 的设备/指标/系统清单、纳管 B 的设备；`#369` 已把 `SameTenant` 用到 `:275/:323/:386`，但**比较对象仍是 query 值 vs 设备租户，不是 ctx 租户 vs query 值**。
- 对照：同文件 `cmd/device-svc/main.go:221-233` catalog 路由已改为只信 `TenantIDFromContext`——说明修法已有先例。

### A2. portal-svc（`internal/handler/handler.go`）
- 已挂 `RequireTenant`（`cmd/portal-svc/main.go:87`），handler 全部用 query/body `tenant_id`：
  `:182`（create body `tenant_id` 优先于 `tenantFromRequest`）、`:215` listRequests、`:241` approvals、`:487` cost overview、`:501` utilization、`:515` recommendations、`:525` savings、`:537` budget GET、`:546` budget POST body、`:636/:646` allocation report/rules。
- 影响：任意租户可列/建/批他租户资源申请与预算（审批动作同样按 query tenant 作用域，见 `:266-310` 附近）；severe cross-tenant read/write。
- 证据：`handler.go:731-740` `tenantFromRequest` 先看 `X-Tenant-ID` 头——但 handler 先取 query/body，且即使没传 query 也不会读 RequireTenant 注入的 context，而是读请求头（可被直连伪造；经控制面代理时头会被重写为已验签租户，但 query 优先仍可覆盖）。

### A3. alert-svc escalation HTTP（`internal/server/escalation_http.go`）
- 已挂 `RequireTenant`（`cmd/alert-svc/main.go:268-269`），四条路由仍完全用 query/body 租户：
  - `:49-61` `POST /api/v1/escalation/policies`：body `TenantID` 直接入库（可替别租户建策略）；`:59` listPolicies 用 `?tenant_id=`
  - `:82-86` `GET /api/v1/escalation/active`：`ListActiveEscalations()` **无任何租户过滤，返回全租户活动升级**
  - `:107-108` listSchedules 用 `?tenant_id=`；`:122-129` oncall/current 用 `schedule_id` 或 `tenant_id`（不校验归属）
- `docs/operations.md:1222-1228` 仍写着「这两条 POST 没有认证…」——**该描述已过时一半**：`/api/` 现已包 `RequireTenant`（认证有了），但 handler 不消费上下文租户，跨租户仍成立。

### A4. aio-svc / gpu-svc / task-svc 的单点
- aio-svc：`/api/v1/inspection/run` body `tenant_id`（`cmd/aio-svc/main.go:300-315`）、`/api/v1/inspection/risk` query `tenant_id`（`:318-323`）——`RequireTenant` 在 `:117`，handler 未用 ctx。
- gpu-svc：`internal/handler/handler.go:203-204` 请求体 `tenantId` 非空即采信（空才回退 `tenantFromRequest(r)` 读 header/default，`:477-482`）——RequireTenant 在 main `:142`，body 可覆盖。
- task-svc：`internal/http/gateway.go:520-522` `if tid := r.URL.Query().Get("tenantID"); tid != "" && tenantID == "default" { tenantID = tid }` ——当 `actx.TenantID=="default"`（未带头/token，或显式 default 租户）时，query `tenantID` 可读任意租户 schedules；非 default 租户不受影响。`extractAuth` 的 `default` 初值使未认证直连也落入此分支（若部署未要求鉴权）。

### A5. 已有定性与建议
- 前案：`docs/semantic-rulings-2026-11-01.md` §1（「服务面 HTTP 的租户作用域主要由客户端自报值决定」）、§三方案 A（transport 以已验签租户为准，自报仅无身份兼容）、§四给 owner 的 5 个问题；`docs/p0-truth-audit-2026-11-27.md` P0-5；`docs/p4-security-audit-2026-11-29.md` P4-1。
- 本次复核**确认未闭合**；按前案口径，若集群内/宿主机进程视为潜在攻击者 = P0-内网，若内网可信 = P1/纵深。**需 owner 拍威胁模型后按服务分批修**（建议先 device-svc → portal-svc → alert-svc escalation → aio/gpu/task-schedules），每批补「租户 A + query/body 租户 B ⇒ 403/忽略」负例与变异反证；注意 `docs/api-reference.md` 实际仅 3 处租户字段（`tenantID` 1 处 + `tenantId` 2 处，`tenant_id` 0 处；2027-01-01 复核；全 docs 精确匹配 `tenantID` 263 次/239 行，主要在 `docs/sql-persistence-design.md` 101 次）——此前「56 处」系误引，已订正；Finding A 已按 owner 拍板修复（见文首状态与 `docs/finding-a-tenant-context-fix-2026-12-31.md`）。

## 四、Finding B（配置边界）：gRPC 默认无鉴权时的空租户/全租户

> **2027-01-02 补**：完整决策材料见 `docs/finding-b-grpc-auth-decision-2027-01-02.md`（含 task/alert/controlplane 代码行号与 Helm/compose 模板缺口；本节 2026-12-31 快照中「values-production netpol 未开」已过时——现行 `values-production.yaml:345` 已 `networkPolicy.enabled: true` 且模板覆盖微服务；未改任何运行时默认，待 owner 拍板）。

- task-svc gRPC（`:50052`）：`TASK_SVC_GRPC_AUTH_SECRET` 默认空 ⇒ `AuthorizationInterceptor` 不挂，`SetSkipTenantScope(true)`；`ClaimTask` 的 `skipTenantScope` 分支直接放行；`CancelTask/ApproveTask/CancelTask` 经 `ownedTask` 在 skip 时返回任务租户并回填 `req.TenantId`，service 层 `req.TenantId != ""` 校验因此恒真——**service 层写法是纵深不是主防线**；真正的门只在 gRPC 鉴权开关。文档已声明（`docs/task-grpc-auth.md`、`cmd/task-svc/main.go:191-205`）。
- alert-svc gRPC（`:50053`）：`ALERT_SVC_GRPC_TOKEN` 空 ⇒ 仅 trace+ratelimit，`ListRules`/`Evaluate` 等无租户校验；`ListRules` 恒 `engine.ListRules("")`（全租户）。文档已声明并出厂绑 loopback（`docs/operations.md:1219-1235`）。
- controlplane gRPC：`--require-auth=false` 时 `CancelTask` 用 `req.TenantID`（可为空）直通 store（store 空租户跳过过滤）；需生产强制开启 `--require-auth`（现状生产模式默认？由部署参数控制，非本轮代码改动）。
- 建议：helm/compose 生产模板把 `TASK_SVC_GRPC_AUTH_SECRET` / `ALERT_SVC_GRPC_TOKEN` 设为必填（缺失即启动失败或至少 CI 断言）；不在本审计改动。

## 五、分类清单（324 处「空=通配」的归因）

| 区域 | 行数 | 归因（已抽样逐读） | 结论 |
|---|---|---|---|
| `internal/store/{memory,sqlstore,multischema}` + `internal/store/memory_*` | 149 | store 契约：`List*(ctx, tenantID)` 空=不过滤（系统/内部调用、全量统计用）；写侧跨租户保护 `prev.TenantID != "" && ...` 空值不保护 | 设计用途；HTTP 调用方均传非空。写侧 `!= ""` 保护在空租户直写任务/agent 时失效，属纵深（建议保留登记） |
| `services/*/internal/store`（task 26 / device 14 / config 12 / alert 2 / portal 6 / log 2） | 62 | 同 store 可选过滤契约 | 设计用途；同上 |
| `internal/controlplane/**`（31） | 31 | ① 31 行中约 20 行仅在 `requireTenantContext` 后运行（`alert_inhibit_candidates`、`cmdb_approval`、`server_alerts`、`server_devices`、`middleware/os_template_store`）→ 调用方非空、安全；② `http_infra.go`/`grpc.go` 的 `!= ""` 是身份分支/回填逻辑；③ `tenantguard.TenantAgentIn` 的 `tenantID != ""` 是注释声明的 open-mode（仅非 HTTP 内部调用；HTTP 全走 `requireTenantAgent` 且传非空 ctx） | 无现行 HTTP 空租户洞；`TenantAgentIn`/store 式 `tenantID != ""` 保留但建议后续用 SameTenant 或在登记表标明 |
| `internal/cmdb`（19）、`internal/deploy`（9）、`internal/orchestration`（8）、`internal/cost`（4） | 40 | store 可选过滤；cost `tenantID == "" || a.TenantID == tenantID` 只在平台 `scope=all`（`platform:readall` 双门）时传空；HTTP 入口均 `subsystemAuthorize` 非空 | 设计用途；cost 有显式平台双门 |
| `internal/ai`（6） | 6 | `agentCtx.TenantID != "" && dev.TenantID != ...`（QueryDevice/QueryMetrics 工具）：调用方 `HandleExecute` 的 `identity(actx, bodyTenant, bodyUser)` 在 `Authorize != nil` 时取已验签租户；`Authorize==nil` 的独立/测试模式才存在空 | 控制面装配下安全；独立模式为既有兼容边界 |
| `pkg/tenant`（2） | 2 | `tenant.go` 中间件/校验实现本体（`extractTenant` 的 `== ""` 分支等） | 非缺陷 |
| 其余（approval 2、alertengine 1、aiops 1、agent 1、cron 1、alert-svc engine/escalation 等） | 12 | `internal/approval/engine.go:183/549`、`internal/alertengine/engine.go:159` 空=全（HTTP 调用方传非空 actx；见 §二）；`internal/agent/log_push.go:325` 仅控制 Loki 头；`internal/aiops` 入口 `outbox` 空租户直接 400 | 设计用途/纵深；无现行 HTTP 空租户洞 |

**未发现**：「控制面 HTTP / 已挂 RequireTenant 的服务 HTTP 在调用方空租户时仍放行」的新洞。`#369` 一期目标保持成立。

## 六、门禁补强建议（只读结论，未改代码）

1. **不建议**把 `#369` 门禁正则放宽成 `tenant... != ""` 全量匹配（324 处合法 store 契约；另 233 处 `== ""` 是 fail-closed 必填校验）。
2. 推荐 **登记式门禁**（新测试 `internal/gates/tenant_wildcard_registry_gate_test.go` 思路）：
   - 全仓扫非测试 Go 的 `[Tt]enant\w*\s*!=\s*""`（及 SQL/`== "" ||` 通配形），每个**文件路径+模式**必须在白名单表（含理由、owner、复核日期）中，新增未登记即红；存量 324 处按 §五归类入表（store 层可按包粒度登记，controlplane/services 非 store 逐文件）。
   - 白名单条目设过期/复核日期，避免「曾经合理」变永久免检（对齐本仓 `scanSiteExemptions` 棘轮先例）。
   - `#369` 现有 `TenantID != "" &&` 判据保留（防回归）；再补一条「非测试 Go 中新增 `if ...Tenant... != ""` 且同文件非 store/engine 白名单」即红。
3. **Finding A 的修复应配新的跨租户负例测试**（每服务：已认证 A + query/body B ⇒ 403 或忽略），并更新 `docs/api-reference.md` 的 `tenantID` 契约说明（实际仅 3 处租户字段，非 56）与 `docs/semantic-rulings-2026-11-01.md` 状态（owner 拍板后）。
4. **已落地（2027-01-01）**：`internal/gates/tenant_wildcard_registry_gate_test.go` 登记式门禁——全仓扫非测试 Go 的 `tenant... != ""`（neq）与 `tenant... == "" ||`（eqOr）两类命中（单独的 `== ""` fail-closed 必填校验不在判据内），按文件路径/store 包目录登记计数+理由；未登记文件、计数不符、登记过期（存量已清零）、统一复核日 `2027-06-30` 到期均判红。存量基线：118 文件 / 69 条登记（neq 312、eqOr 30）；自检 + 真仓变异探针（新增未登记文件 ⇒ 红）已验。

## 七、复核方法与边界

- 复算：`grep -rnE '[Tt]enant[A-Za-z]*\s*(!=|==)\s*""' --include='*.go' --exclude='*_test.go' .`（排除 `vendor/ web/ deploy/`）→ 747 行/234 文件；分类为脚本按下一 3 行是否含 `"default"`/`DefaultTenantID` 归一或 return/Write/Error 拒收自动分桶 + 逐条人工读 `OTHER` 46 行。
- 入口覆盖：`requireTenantContext`、`tenant.RequireTenant`、`extractAuth`、`grpc` RequireAuth、各服务 `cmd/*/main.go` 中间件挂载逐一读源确认。
- 边界：未起 compose 真栈做跨租户打靶；未审计 `auth-svc` 业务 handler 的 query tenant；未评估第三方网关/反代路径；`docs/api-reference.md` 实际仅 3 处租户字段（此前「56 处」系误引，2027-01-01 已订正；契约兼容影响有限：自报值等于已验签租户/省略的调用不变，跨租户自报按 owner 拍板改 403）；Finding A 已按方案 A 修复。
