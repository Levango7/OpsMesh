# OpsMesh API 参考文档

本文档完整描述 OpsMesh 控制面 HTTP REST API（端口 8080）与 gRPC API（端口 9090），覆盖 `internal/controlplane/` 下所有 `server_*.go` 注册的 HTTP 路由（含 helm、approval、schedules、secrets、quotas、os-templates、middleware-templates、k8s/clusters、k8s/resources、network、notify、alert-rules-engine 等模块）。

- **Base URL**：`http://<controlplane-host>:8080`
- **Metrics 端点**：`http://<controlplane-host>:9091/metrics`（独立端口，非 8080）
- **API 版本**：`v1`（路径前缀 `/api/v1`）
- **内容类型**：`application/json`（除 SSE 流为 `text/event-stream`、二进制下载外）
- **请求体上限**：1 MiB（`http.MaxBytesReader`，超出返回 413）
- **租户隔离**：所有业务接口通过 `X-Tenant-ID` 头做行级隔离；`--require-auth=true` 时缺失该头返回 401
- **认证**：`Authorization: Bearer <jwt>` 或 HttpOnly Cookie `at`（access token）；管理类接口需对应角色
- **权限模型**：写操作普遍要求 `<module>:write`，读操作要求 `<module>:read`，审批类要求 `<module>:approve`；admin 角色拥有 `*` 通配权限

## 目录

- [通用约定](#通用约定)
- [基础端点](#基础端点)
- [认证 API](#认证-api)
- [用户管理 API](#用户管理-api)
- [角色与权限 API](#角色与权限-api)
- [设备 API](#设备-api)
- [Agent API](#agent-api)
- [任务 API](#任务-api)
- [批量运维与灰度发布 API](#批量运维与灰度发布-api)
- [定时任务管理 API](#定时任务管理-api)
- [告警 API](#告警-api)
- [告警规则引擎 API](#告警规则引擎-api)
- [告警静默 API](#告警静默-api)
- [通知渠道 API](#通知渠道-api)
- [通知模板 API](#通知模板-api)
- [部署 API](#部署-api)
- [Helm 应用商店 API](#helm-应用商店-api)
- [作业编排 API](#作业编排-api)
- [审批 API](#审批-api)
- [CMDB API](#cmdb-api)
- [CMDB 采集与变更审批 API](#cmdb-采集与变更审批-api)
- [OS 优化 API](#os-优化-api)
- [中间件部署 API](#中间件部署-api)
- [K8s 管理 API](#k8s-管理-api)
- [网络拓扑与诊断 API](#网络拓扑与诊断-api)
- [密钥管理 API](#密钥管理-api)
- [租户配额 API](#租户配额-api)
- [审计 API](#审计-api)
- [日志 API](#日志-api)
- [联邦 API](#联邦-api)
- [SSE 事件流 API](#sse-事件流-api)
- [纳管 Bootstrap 端点](#纳管-bootstrap-端点)
- [平台化 API（租户 / API Key / 插件市场 / 平台管理）](#平台化-api租户--api-key--插件市场--平台管理)
- [计费 API](#计费-api)
- [成本控制 API](#成本控制-api)
- [网关 API](#网关-api)
- [备份与灾备 API](#备份与灾备-api)
- [合规 API](#合规-api)
- [HA API](#ha-api)
- [工单与 SLO API](#工单与-slo-api)
- [流量治理 API](#流量治理-api)
- [流水线与 ArgoCD API](#流水线与-argocd-api)
- [配置热推送 API](#配置热推送-api)
- [自动化 API](#自动化-api)
- [Webhook 与脚本 API](#webhook-与脚本-api)
- [网络设备 API](#网络设备-api)
- [审计扩展 API](#审计扩展-api)
- [运维能力扩展 API（P3-P7）](#运维能力扩展-apip3-p7)
- [gRPC API](#grpc-api)

---

## 通用约定

### 请求头

| 头 | 必填 | 说明 |
|----|------|------|
| `X-Tenant-ID` | 生产模式必填 | 租户隔离键，行级过滤 |
| `X-User-Id` | 否 | 操作人，写入审计 |
| `X-User-Roles` | 否 | 用户角色（逗号分隔），供 RBAC |
| `Authorization` | 登录后接口必填 | `Bearer <jwt>`，与 Cookie `at` 二选一 |
| `Content-Type` | POST/PUT 必填 | `application/json` |

### 错误响应

所有错误统一 JSON 格式：

```json
{
  "error": "错误描述",
  "trace_id": "可选链路追踪 ID"
}
```

常见状态码：`200` 成功、`201` 创建成功、`400` 参数错误、`401` 未认证、`403` 越权、`404` 不存在、`409` 冲突、`413` 请求体过大、`429` 限流、`500` 内部错误。

### 分页

列表类接口支持 `page` / `pageSize` 查询参数（部分接口用 `limit` / `offset`）。

> **⚠️ 实现状态（2026-11-07 勘误，A2 审计 BB-08；与 api-specification.md §6.1 对齐）**：
> 下方"统一包装"是**设计目标**，实测信封有四套并存（A2/BB-04）：裸数组（logs/deploys/cmdb-ci 等）、
> 领域名键（`{"apiKeys":…}`、`{"tasks":…}` 等 60+ 键）、`{items,…}`（仅 helm）、
> `{data,total,page,pageSize,hasMore}`（仅 tasks/devices/alerts 走 `paginate.ParsePagination` 的 5 处）。
> 且**仅传 page 才分页**：同一端点不传 `page` 返回裸数组、传 `?page=1` 返回信封（BB-01）。
> 对接请以各端点 handler 实测为准；本节不再声称"响应统一包装"。

```json
{
  "data": [],
  "total": 100,
  "page": 1,
  "pageSize": 20,
  "hasMore": false
}
```
（上为 `page/pageSize` 族的实测信封；`items`/`total` 组合当前仅 helm 的 `{items,…}` 存在且无分页键。）

---

## 基础端点

### GET /healthz

深度健康检查（K8s liveness 探针，增强）。含 Store 连接深度检查，2 秒超时保护。

- **响应**：
  - 正常：`200 OK`，`Content-Type: application/json`

```json
{
  "status": "ok",
  "checks": {"store": "ok"}
}
```

  - Store 不可用：`503 Service Unavailable`

```json
{
  "status": "unhealthy",
  "error": "store unavailable"
}
```

### GET /readyz

就绪检查（K8s readiness 探针，新增）。与 liveness 的区别：失败时从 Service endpoints 摘除但不重启容器。
就绪条件：Store 连接可用 + 本实例持有 leader 租约（避免非 leader 副本接写流量造成脑裂/抖动）。2 秒超时保护。

- **响应**：
  - 就绪：`200 OK`，`{"status": "ready"}`
  - 未就绪：`503 Service Unavailable`，`{"status": "not_ready", "reason": "..."}`

### GET /metrics

Prometheus 文本格式指标。**监听在独立端口 9091**（非主 8080 端口），受 `--metrics-allow-cidr` 白名单控制。

- **请求**：`GET http://<controlplane-host>:9091/metrics`
- **响应**：`200 OK`，`Content-Type: text/plain; version=0.0.4`
- **403 Forbidden**：来源不在白名单内；**生产模式（`--production`）未配置白名单时一律 403**（fail-closed，P1-5）。
  响应体含 `hint`，指明应配置 `--metrics-allow-cidr`。抓取端应指向本端口（8080 侧同名端点供冒烟测试，
  同样经白名单准入且每次请求做 4 次全量 store 扫描，不建议用于常规抓取）。
- **基数熔断（P1-5）**：每个 (method, path, status) 时序受硬上限 2000 约束；超限后新路径折叠为
  `path=":other"`，非标准 HTTP 方法折叠为 `method=":other"`，可用
  `opsmesh_http_metrics_series`（当前时序数）与 `opsmesh_http_metrics_series_dropped_total`（被折叠请求数）观测。

### GET /api/v1/me

返回当前请求身份信息（解析 `X-Tenant-ID` / `X-User-Id` / `X-User-Roles` 头；内核不自鉴权，身份由前置网关注入）。

- **响应示例**：

```json
{
  "tenantID": "t1",
  "userID": "u-001",
  "roles": ["admin", "ops"],
  "mode": "gateway-injected"
}
```

---

## 认证 API

### POST /api/v1/auth/register

注册新用户。受 `--public-register` 开关控制（false 时返回 403）。

- **请求体**：

```json
{
  "username": "alice",
  "password": "strong-password",
  "email": "alice@example.com",
  "display_name": "Alice"
}
```

- **响应**：`201 Created`

```json
{
  "user_id": "u-002",
  "username": "alice",
  "status": "pending",
  "message": "注册成功，待管理员审批"
}
```

> `--allow-public-register=true` 时 `status` 为 `active` 并立即签发 token；否则为 `pending` 须管理员激活。

### POST /api/v1/auth/login

登录，签发 JWT（HS256）。受登录限流保护（每 IP 5 突发 / 每 6s 补 1，连续失败 5 次锁 15min）。

- **请求体**：

```json
{
  "username": "admin",
  "password": "password",
  "device_fp": "可选设备指纹"
}
```

- **响应**：`200 OK`，同时设置 HttpOnly Cookie `at`（access token）与 `rt`（refresh token）

```json
{
  "access_token": "eyJ...",
  "refresh_token": "eyJ...",
  "expires_in": 3600,
  "user": {
    "id": "u-001",
    "username": "admin",
    "roles": ["admin"],
    "tenant_id": "t1"
  }
}
```

### GET /api/v1/auth/me

返回当前登录用户信息（基于 Bearer token 或 Cookie）。

- **响应**：`200 OK`

```json
{
  "id": "u-001",
  "username": "admin",
  "email": "admin@opsmesh.local",
  "tenantId": "t1",
  "roleIDs": ["r-admin"],
  "status": "active",
  "mustChangePassword": false,
  "permissions": ["device:read", "task:write"],
  "mode": "self-validated"
}
```

**字段集即契约（F6，2026-10-13 收单名裁定）**：本端点字段集为**单一名套**，与
`store.User` 的 JSON tag 一致（`id` / `username` / `email` / `tenantId` /
`roleIDs` / `status` / `createdAt` / `mustChangePassword` / `permissions`），
auth-svc 侧另回 `mode`（自验标识）。**不再存在同义双返**——历史上曾同时回
`tenantID`+`tenantId`、`userID`+`id`、`roles`+`roleIDs` 两套拼写，导致切流前后
响应形状不同（详见 docs/td60-batch0-drill-2026-10-12.md F6）。新增字段须两侧
同步（auth-svc `gateway_me_contract_test.go` 与控制面
`auth_me_contract_test.go` 各钉一套，任一侧漂移即判红）。

> 注意与 **GET /api/v1/me**（网关注入身份，另一端点）区分：后者回
> `tenantID` / `userID` / `roles` / `mode` 方言，服务对象是仪表盘身份标识，
> 不归本裁定管。

### POST /api/v1/auth/logout

登出，清除 HttpOnly Cookie（`at` / `rt`）并撤销 refresh token。

- **请求体**：无
- **响应**：`200 OK`，`{"message": "已登出"}`

### POST /api/v1/auth/refresh

用 refresh token 静默换发新的 access + refresh token（旋转）。

- **认证**：依赖 Cookie `rt` 或请求体

```json
{
  "refresh_token": "eyJ..."
}
```

- **响应**：`200 OK`，同登录响应格式，刷新 Cookie

### POST /api/v1/auth/change-password

修改当前用户密码（安全债：预置弱口令强制改密）。

- **请求体**：

```json
{
  "old_password": "old",
  "new_password": "new-strong-password"
}
```

- **响应**：`200 OK`，`{"message": "密码已更新"}`

---

## 用户管理 API

### GET /api/v1/users

用户列表（管理员）。

- **查询参数**：`status`（active/pending/locked）、`page`、`pageSize`
- **响应**：`200 OK`

```json
{
  "items": [
    {"id": "u-001", "username": "admin", "status": "active", "roles": ["admin"], "tenant_id": "t1"}
  ],
  "total": 1
}
```

### POST /api/v1/users

创建用户（管理员，`--public-register=false` 时的唯一用户创建途径）。

- **请求体**：同注册接口
- **响应**：`201 Created`

### GET /api/v1/users/{id}

用户详情。

### PUT /api/v1/users/{id}

更新用户（角色绑定、状态激活/锁定等）。

- **请求体**：

```json
{
  "roles": ["ops"],
  "status": "active"
}
```

### DELETE /api/v1/users/{id}

删除用户。

---

## 角色与权限 API

### GET /api/v1/roles

角色列表。

- **响应**：

```json
[
  {"id": "r-001", "name": "admin", "permissions": ["*"]},
  {"id": "r-002", "name": "ops", "permissions": ["task:create", "device:read"]}
]
```

### POST /api/v1/roles

创建角色。

- **请求体**：

```json
{
  "name": "viewer",
  "permissions": ["device:read", "task:read"]
}
```

### GET /api/v1/roles/{id}

角色详情。

### PUT /api/v1/roles/{id}

更新角色（修改权限绑定）。

### DELETE /api/v1/roles/{id}

删除角色。

### GET /api/v1/permissions

权限列表（预置 24 条默认权限）。

- **响应**：

```json
[
  {"code": "device:read", "name": "查看设备"},
  {"code": "task:create", "name": "下发任务"}
]
```

---

## 设备 API

### GET /api/v1/devices

设备清单（按网段分组）。

- **查询参数**：`page`、`pageSize`（不传 `page` 返回全量；无 segment/status/managed 过滤参数）
- **响应**：

```json
{
  "seg-a": [
    {
      "deviceID": "d-001",
      "hostname": "host-1",
      "segment": "seg-a",
      "agentID": "a-001",
      "state": "online",
      "managed": true,
      "lastResult": "success",
      "lastResultAt": "2026-08-07T10:00:00Z",
      "os": "linux",
      "arch": "amd64"
    }
  ]
}
```

说明：实际响应为 `segment → 设备列表` 的分组对象（`store.Snapshot` 返回 `map[string][]proto.DeviceInfo`），而非扁平数组；字段名以 `proto.DeviceInfo` 的 JSON tag 为准。

### GET /api/v1/devices/{id}

设备详情（含该设备 agent 的任务与最近结果）。

- **响应**：`200 OK`

```json
{
  "device": {"deviceID": "d-001", "agentID": "a-001", "state": "online", "...": "..."},
  "tasks": [{"taskID": "t-001", "agentID": "a-001", "status": "done", "...": "..."}],
  "results": [{"taskID": "t-001", "agentID": "a-001", "exitCode": 0, "...": "..."}]
}
```

- `device`：`domain.Device`（字段同设备列表项）
- `tasks`：该设备 agent 名下的任务列表（`domain.Task`）
- `results`：该设备 agent 的任务结果列表（`domain.TaskResult`）

### DELETE /api/v1/devices/{id}

退役/下线设备（`state` → `retired`）。

- **响应**：`200 OK`，`{"status": "retired", "deviceID": "d-001"}`

### POST /api/v1/devices/{id}/provision

**纳管**：签发一次性 install token，返回 bootstrap 安装命令。

- **响应**：

```json
{
  "status": "provisioning",
  "deviceID": "d-001",
  "installToken": "tok-xxxx",
  "bootstrap": "curl -sSL http://controlplane:8080/install.sh | sh -s -- --token=tok-xxxx"
}
```

### POST /api/v1/provision/auto

自动纳管：按网段批量扫描、登记候选设备并签发 install token（配置 SSH 私钥时自动推送 bootstrap）。

- **请求体**：

```json
{
  "cidrs": ["10.30.0.0/24"],
  "tenantID": "t1"
}
```

- `cidrs`：目标网段列表（缺省回退 `--segment-cidr`；受 `--provision-cidr-whitelist` 白名单校验，命中白名单外返回 `403`）
- **响应**：`200 OK`

```json
{
  "scanned": 254,
  "registered": 3,
  "provisioned": 3,
  "sshPushed": 1,
  "failures": ["10.30.0.7: ssh: connect timeout"]
}
```

### GET /api/v1/devices/{id}/metrics

设备监控指标（agent 采集 + 控制面环形缓冲）。由 agent 端 `internal/agent/metrics_collect.go` 每 30s 采集，经心跳上报到控制面，控制面 `store.metricsRing` 保留最近 2h 历史快照。

- **认证**：需 `device:read` 权限
- **租户隔离**：`require-auth` 时仅返回本租户设备指标（经 Device 归属校验）
- **查询参数**：
  - 无 `range`：返回最新值（`proto.DeviceMetrics`，向后兼容）
  - `range=2h`：返回历史时序数据（`proto.MetricsSeries`），支持 `15m` / `1h` / `2h` / `6h` / `24h`
- **响应（最新值）**：`200 OK`（`proto.DeviceMetrics` 结构，指标为嵌套对象）

```json
{
  "deviceID": "d-001",
  "hostname": "host-1",
  "os": "linux",
  "osVersion": "Ubuntu 22.04 LTS",
  "kernel": "5.15.0",
  "arch": "amd64",
  "uptime": 3600,
  "cpu": {
    "cores": 8,
    "usage": 12.5,
    "model": "Intel(R) Xeon(R)"
  },
  "memory": {
    "total": 4096,
    "used": 1843,
    "available": 2253,
    "usage": 45.2
  },
  "disks": [
    {
      "mount": "/",
      "total": 100,
      "used": 60,
      "free": 40,
      "usage": 60.1,
      "type": "ext4"
    }
  ],
  "network": [
    {
      "name": "eth0",
      "ip": "192.168.1.10",
      "mac": "aa:bb:cc:dd:ee:ff",
      "rxBytes": 1234567,
      "txBytes": 765432,
      "status": "up",
      "speed": 1000
    }
  ],
  "processCount": 120,
  "collectedAt": "2026-08-24T10:00:00Z"
}
```

- **响应（历史时序）**：`200 OK`（`proto.MetricsSeries` 结构，`samples` 为 `DeviceMetrics` 快照数组，按 `collectedAt` 升序）

```json
{
  "deviceID": "d-001",
  "range": "2h",
  "samples": [
    {
      "deviceID": "d-001",
      "hostname": "host-1",
      "cpu": {"cores": 8, "usage": 10.2, "model": "Intel(R) Xeon(R)"},
      "memory": {"total": 4096, "used": 1800, "available": 2296, "usage": 44.1},
      "collectedAt": "2026-08-24T08:00:00Z"
    },
    {
      "deviceID": "d-001",
      "hostname": "host-1",
      "cpu": {"cores": 8, "usage": 15.8, "model": "Intel(R) Xeon(R)"},
      "memory": {"total": 4096, "used": 1843, "available": 2253, "usage": 45.0},
      "collectedAt": "2026-08-24T08:30:00Z"
    }
  ]
}
```

- **无数据**：`404 Not Found`（agent 未上报过指标，可能是刚注册尚未到首个 30s 采集周期）
- **说明**：更长历史请查 Prometheus（控制面 `/metrics` 端点暴露 `opsmesh_device_cpu_percent` 等指标）

---

## Agent API

### GET /api/v1/agents

agent 清单。

- **响应**：

```json
[
  {
    "agentID": "a-001",
    "hostname": "host-1",
    "segment": "seg-a",
    "status": "online"
  }
]
```

---

## 任务 API

### GET /api/v1/tasks

任务列表。

- **查询参数**：`status`（pending/running/done/failed/cancelled）、`page`、`pageSize`（不传 `page` 返回全量）
- **响应**：

```json
[
  {
    "taskID": "t-001",
    "agentID": "a-001",
    "tenantID": "t1",
    "type": "shell",
    "command": "uname -a",
    "status": "done",
    "createdAt": "2026-08-07T09:00:00Z",
    "retryCount": 0,
    "maxRetries": 3,
    "schedule": ""
  }
]
```

### POST /api/v1/tasks

下发单条任务（租户隔离 + 审计）。

- **请求体**：

```json
{
  "agentID": "a-001",
  "type": "shell",
  "command": "uname -a",
  "schedule": "*/5 * * * *",
  "maxRetries": 3,
  "approvalRequired": false
}
```

- `type`：`shell` | `service` | `file`
- `schedule`：5 字段 cron 表达式（定时/周期任务，留空为一次性）
- **响应**：`201 Created`，返回完整 Task 对象

### POST /api/v1/tasks/batch

批量下发（逐台查找 agent + 租户校验）。

- **请求体**：

```json
{
  "targets": ["a-001", "a-002"],
  "type": "shell",
  "command": "uptime"
}
```

- **响应**：`201 Created`

```json
{
  "count": 2,
  "created": ["t-001", "t-002"],
  "errors": [{"target": "a-003", "error": "agent not found or tenant mismatch"}]
}
```

### POST /api/v1/tasks/{id}/cancel

取消任务（pending 拦截 / running 强杀）。

- **响应**：`200 OK`，`{"status": "cancelled", "taskID": "t-001"}`

### GET /api/v1/tasks/{id}/result

查询单条任务执行结果。

- **响应**：

```json
{
  "taskID": "t-001",
  "agentID": "a-001",
  "exitCode": 0,
  "stdout": "Linux host-1 5.15.0 ...",
  "stderr": "",
  "durationMs": 1234,
  "finishedAt": "2026-08-07T09:00:02Z",
  "claimEpoch": 1
}
```

---

## 批量运维与灰度发布 API

M5 增强：批量执行（多设备 + 同一任务，返回 batchID + 每设备任务详情）与灰度发布（按比例/分组/标签分阶段执行）。状态仅内存索引（重启后丢失，可通过 batchID 查询活跃批次），任务实例本身持久化在 store 中。

### POST /api/v1/tasks/batch-exec

批量执行同一任务到多台设备。每台设备经 `lookupAgent` 解析 + 租户校验，逐台创建任务并审计。

- **认证**：需 `task:write` 权限
- **请求体**：

```json
{
  "deviceIDs": ["d-001", "d-002"],
  "taskType": "shell",
  "command": "uptime",
  "content": "",
  "path": "",
  "timeout": 120
}
```

- `taskType`：`shell` | `service` | `file`（默认 `shell`）
- `command`：必填；`taskType=shell` 时经 `validateCommand` 校验
- **响应**：`201 Created`

```json
{
  "batchID": "batch-3f2a1b8c9d0e",
  "tasks": [
    {"deviceID": "d-001", "taskID": "t-001", "status": "pending"},
    {"deviceID": "d-002", "status": "failed", "error": "agent not found or tenant mismatch"}
  ]
}
```

### GET /api/v1/tasks/batch/{id}

查询批量任务状态（实时刷新每个子任务状态）。

- **认证**：需 `task:read` 权限
- **响应**：`200 OK`

```json
{
  "batchID": "batch-3f2a1b8c9d0e",
  "taskType": "shell",
  "command": "uptime",
  "createdAt": "2026-08-17T09:00:00Z",
  "createdBy": "u-001",
  "tasks": [
    {"deviceID": "d-001", "taskID": "t-001", "status": "done"}
  ]
}
```

- 不存在：`404`；租户不匹配：`403`

### POST /api/v1/tasks/canary

创建灰度发布。按策略划分阶段，立即执行第一阶段，其余阶段标记 pending（手动 advance 或后续自动推进）。

- **认证**：需 `task:write` 权限
- **请求体**：

```json
{
  "deviceIDs": ["d-001", "d-002", "d-003", "d-004"],
  "taskType": "shell",
  "command": "deploy.sh",
  "strategy": "percentage",
  "percentage": 25
}
```

- `strategy`：`percentage`（按比例分两阶段）/ `group`（按分组多阶段）/ `label`（按标签单阶段）
- `percentage`：1-100，strategy=percentage 时有效，默认 10
- `groups`：string[]，strategy=group 时有效，按组数等分 deviceIDs
- `labels`：map<string,string>，strategy=label 时有效（实际筛选由调用方在 deviceIDs 中完成）
- **响应**：`201 Created`

```json
{
  "canaryID": "canary-1a2b3c4d5e6f",
  "phases": [
    {"phase": 1, "deviceIDs": ["d-001"], "status": "running"},
    {"phase": 2, "deviceIDs": ["d-002", "d-003", "d-004"], "status": "pending"}
  ]
}
```

### GET /api/v1/tasks/canary/{id}

查询灰度发布状态（实时刷新各阶段任务状态）。

- **认证**：需 `task:read` 权限
- **响应**：`200 OK`

```json
{
  "canaryID": "canary-1a2b3c4d5e6f",
  "strategy": "percentage",
  "taskType": "shell",
  "command": "deploy.sh",
  "createdAt": "2026-08-17T09:00:00Z",
  "createdBy": "u-001",
  "phases": [
    {
      "phase": 1,
      "deviceIDs": ["d-001"],
      "status": "done",
      "tasks": [{"deviceID": "d-001", "taskID": "t-001", "status": "done"}],
      "startedAt": "2026-08-17T09:00:00Z",
      "finishedAt": "2026-08-17T09:00:05Z"
    }
  ]
}
```

### POST /api/v1/tasks/canary/{id}/advance

推进灰度到下一 pending 阶段。

- **认证**：需 `task:write` 权限
- **请求体**：无
- **响应**：`200 OK`，`{"canaryID": "canary-...", "phase": 2, "status": "running"}`
- 无 pending 阶段：`400`，`{"error": "no pending phase to advance"}`

---

## 定时任务管理 API

M5 定时任务管理：基于 `internal/cron.Manager`，对已有任务附加 cron 表达式实现周期触发。Server 持有 `*cron.Manager` 实例。

### GET /api/v1/schedules

定时任务列表（按租户过滤）。

- **认证**：需 `schedule:read` 权限
- **查询参数**：`status`（active/paused/error）
- **响应**：`200 OK`

```json
{
  "schedules": [
    {
      "id": "sch-001",
      "taskID": "t-template-001",
      "name": "每5分钟健康检查",
      "cronExpr": "*/5 * * * *",
      "status": "active",
      "tenantID": "t1",
      "createdBy": "u-001"
    }
  ],
  "total": 1
}
```

### POST /api/v1/schedules

创建定时任务（绑定到已有模板任务，模板任务须设置 Schedule 字段）。

- **认证**：需 `schedule:write` 权限
- **请求体**：

```json
{
  "taskID": "t-template-001",
  "name": "每5分钟健康检查",
  "cronExpr": "*/5 * * * *"
}
```

- `taskID`：必填，指向已存在的模板任务
- `cronExpr`：5 字段标准 cron 表达式
- **响应**：`201 Created`，返回完整 `ScheduleEntry`

### GET /api/v1/schedules/{id}

定时任务详情。

- **认证**：需 `schedule:read` 权限
- **响应**：`200 OK`，返回 `ScheduleEntry`
- 不存在：`404`；租户不匹配：`403`

### PUT /api/v1/schedules/{id}

更新定时任务（名称、cron 表达式、状态）。

- **认证**：需 `schedule:write` 权限
- **请求体**：

```json
{
  "name": "每10分钟健康检查",
  "cronExpr": "*/10 * * * *",
  "status": "active"
}
```

- **响应**：`200 OK`，返回更新后的 `ScheduleEntry`

### DELETE /api/v1/schedules/{id}

删除定时任务。

- **认证**：需 `schedule:write` 权限
- **响应**：`200 OK`，`{"status": "deleted", "id": "sch-001"}`

### POST /api/v1/schedules/{id}/pause

暂停定时任务。

- **认证**：需 `schedule:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回状态为 `paused` 的 `ScheduleEntry`
- 同时发布 SSE 事件 `schedule_status`，data: `{"scheduleID":"sch-001","status":"paused"}`

### POST /api/v1/schedules/{id}/resume

恢复定时任务。

- **认证**：需 `schedule:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回状态为 `active` 的 `ScheduleEntry`
- 同时发布 SSE 事件 `schedule_status`，data: `{"scheduleID":"sch-001","status":"active"}`

---

## 告警 API

### GET /api/v1/alerts

活跃告警列表（M7）。

- **查询参数**：`severity`（critical/warning/info）、`status`（active/acked/silenced）
- **响应**：

```json
[
  {
    "id": "al-001",
    "severity": "critical",
    "title": "任务死信",
    "message": "任务 t-001 重试耗尽进入死信",
    "status": "active",
    "created_at": "2026-08-07T09:00:00Z",
    "source": "task"
  }
]
```

### POST /api/v1/alerts/{id}/ack

确认告警。

- **请求体**：`{"note": "已确认，处理中"}`
- **响应**：`200 OK`

### POST /api/v1/alerts/{id}/silence

静默告警（指定时长内不再通知）。

- **请求体**：`{"duration_min": 60}`
- **响应**：`200 OK`

### POST /api/v1/alerts/{id}/resolution

接收 LEVEE `ai-change/v1 ChangeResolution`，独立于 `ack`/`silence`，不会自动改变告警状态。需要带过期时间与租户绑定的 `om_` 服务 API Key，且 `scopes` 必须包含 `levee:resolution`；普通用户 JWT（包括 admin）和仅有 `alert:write` 的凭据均不能伪造 LEVEE 结果。请求头 `X-Tenant-ID`、Key 租户和请求体租户必须一致，路径 ID 必须与 `alert_id` 一致。请求上限 1 MiB。

当前切片实现的是实验室短期服务令牌路径。生产 mTLS 可叠加为传输层保护，但证书 service identity claim 到租户的映射尚未实现，因此本次验收不宣称生产 mTLS 身份链已完成。

契约正本及固定摘要见 `internal/proto/contracts/ai-change/v1/`。必填 `schema_version=ai-change/v1`、`resolution_id`、`idempotency_key`、`tenant_id`、`change_id`、`proposal_id`、`sequence`、执行/验证/回滚/证据/审计结果、起止时间与 `content_digest`。摘要算法为 `SHA-256(JCS(去掉 content_digest 的对象))`，JCS 遵循 RFC 8785。

- **幂等与顺序**：同 `resolution_id` 或 `idempotency_key` 的同内容重放返回首次回执并带 `duplicate=true`；不同内容返回 `409 idempotency_conflict`。同一 Change 的同 sequence 不同回执也冲突。低 sequence 可留痕但不会覆盖当前值，响应为 `accepted=false, stale=true`，`current` 指向最高 sequence。
- **学习不变量**：只有 `final_state=succeeded`、`alert_resolution=resolved`、验证 `passed` 且检查非空、`rollback.status=not_needed`、`audit.verified=true` 且证据非空时，`learning_eligible` 才能为 true。声明与不变量不一致返回 422，不由服务端提升或修补。
- **失败语义**：非法 JSON/schema/未知字段/重复键返回 400；摘要或语义错误返回 422；身份与租户不一致返回 403；告警不存在返回 404；幂等/顺序冲突返回 409；存储不可用返回 503。错误体为 v1 `error-response`。
- **旧客户端兼容**：无 `schema_version` 的 `success/workflow_id/duration/steps_total/steps_failed/rollback_used/timestamp` 等旧字段仍可上报。旧 success 仅映射为 `partially_completed + verification=unknown + alert_resolution=unknown`，审计 `verified=false` 且 `learning_eligible=false`；不会伪造 LEVEE 验证或审批证据。

响应 `200 OK`（以下为字段摘录，完整 `resolution` 遵循 v1 schema）：

```json
{
  "accepted": true,
  "stale": false,
  "duplicate": false,
  "resolution": {
    "resolution_id": "resolution-20261130-orders-01",
    "sequence": 2,
    "final_state": "succeeded",
    "alert_resolution": "resolved",
    "verification": {"status": "passed", "checks": [{"name": "replication-health", "status": "passed"}]},
    "rollback": {"status": "not_needed"},
    "audit": {"chain_id": "audit-chain-orders-db", "record_hash": "9090909090909090909090909090909090909090909090909090909090909090", "verified": true},
    "learning_eligible": true,
    "content_digest": {"alg": "sha256", "value": "3ff1e8e1a83a66a79baeef49c5161e8015b34c9ee67f83a08c42dbcc619f24bf"}
  },
  "current": {"resolution_id": "resolution-20261130-orders-01", "sequence": 2}
}
```

旧格式响应另带 `compatibility=legacy_unverified`。重复投递只返回原回执，不重复写审计或发布结果事件；stale/失败/回滚结果也不会被发布成“告警已解决”。

### GET /api/v1/alerts/{id}/resolution

读取处理结果。`change_id` 可选：

- **指定 `change_id`**：返回该 Change 下 `sequence` 最高的完整 `ai-change/v1` 回执（既有读回语义，供治理实验室使用）。
- **省略 `change_id`**：返回告警详情抽屉投影——该告警跨 Change 最近完成（按 `completed_at`）的一条回执，以及该告警最新 Proposal 的投递状态。

需要 `alert:read` 权限；`X-Tenant-ID` 与告警归属必须一致。该接口不改变 `ack`/`silence` 状态，也不能用于写入结果。

- **响应**：`200 OK`。省略 `change_id` 时响应为 `{"alertID","resolution","delivery?","recordedAt?"}`；没有回执时 `resolution` 为 `null`，没有 outbox 记录时 `delivery` 省略。`delivery.state` 为 `pending` / `retry` / `sending` / `delivered` / `failed` / `unknown`，只表示投递状态，不代表审批通过或变更成功。
- **失败语义**：指定 `change_id` 但不存在返回 404；告警不存在返回 404；跨租户返回 403；resolution/outbox 存储不可用返回 503。

```json
{
  "alertID": "a1",
  "resolution": null,
  "delivery": {
    "state": "pending",
    "attempts": 0,
    "idempotencyKey": "proposal-20261209-01",
    "revision": 1
  }
}
```

### GET /api/v1/alert-rules

告警规则列表（修复 9）。

### POST /api/v1/alert-rules

创建告警规则。

- **请求体**：

```json
{
  "name": "agent 离线告警",
  "metric": "agent_offline",
  "condition": ">",
  "threshold": 0,
  "severity": "critical",
  "duration_sec": 300
}
```

### DELETE /api/v1/alert-rules/{id}

删除告警规则。

---

## 告警规则引擎 API

M2 多条件告警规则引擎：基于 `alertengine.Engine`，支持多条件 + 逻辑组合（AND/OR/NOT）+ 持续时长 + 静默关联。走独立路由 `/api/v1/alert-rules-engine` 以与旧版单条件 `/api/v1/alert-rules` 向后兼容。规则体的 `notifyChannels` 字段（渠道 ID 列表）**参与投递路由**（TD-92 第二批）：配了则只送列表内的** UI 通知渠道**（`notify-channels` 表，租户隔离），没配 = 送该租户全部 enabled 渠道；启动期配置的两类通道（`--alert-*`/`--notify-channels-config`）不受该字段影响。口径详见 docs/operations.md §4.6.0.1。

### GET /api/v1/alert-rules-engine

列出当前租户的多条件告警规则。

- **认证**：需 `alert:read` 权限
- **响应**：`200 OK`，返回 `AlertRule[]`

```json
[
  {
    "id": "ar-eng-3f2a1b8c",
    "tenantID": "t1",
    "name": "CPU 与内存双高",
    "conditions": [
      {"metric": "cpu_usage", "op": ">", "threshold": 0.9},
      {"metric": "mem_usage", "op": ">", "threshold": 0.85}
    ],
    "logic": "AND",
    "duration": 300000000000,
    "severity": "critical",
    "notifyChannels": ["ch-001"],
    "silenceID": "",
    "labels": {"team": "sre"}
  }
]
```

### POST /api/v1/alert-rules-engine

创建多条件告警规则。

- **认证**：需 `alert:write` 权限
- **请求体**：同上 `AlertRule`（`id` 未提供时自动生成 `ar-eng-<8hex>`，`tenantID` 由请求上下文注入）
- **响应**：`201 Created`，返回完整 `AlertRule`

### GET /api/v1/alert-rules-engine/{id}

获取单条规则详情。

- **认证**：需 `alert:read` 权限
- **响应**：`200 OK`，返回 `AlertRule`
- 不存在或跨租户：`404`

### PUT /api/v1/alert-rules-engine/{id}

更新规则。

- **认证**：需 `alert:write` 权限
- **请求体**：完整 `AlertRule`（`id` 取路径参数，`tenantID` 由请求上下文注入）
- **响应**：`200 OK`，返回更新后的 `AlertRule`

### DELETE /api/v1/alert-rules-engine/{id}

删除规则。

- **认证**：需 `alert:write` 权限
- **响应**：`200 OK`，`{"status": "deleted", "id": "ar-eng-3f2a1b8c"}`
- 不存在或跨租户：`404`

---

## 告警静默 API

M2 静默规则：基于标签匹配 + 时间窗口抑制。`store.SilenceRule` 持久化，`alertengine.Silencer` 内存索引同步注入使评估循环立即生效。

### GET /api/v1/alert-silences

列出当前租户的静默规则。

- **认证**：需 `alert:read` 权限
- **响应**：`200 OK`，返回 `SilenceRule[]`

```json
[
  {
    "id": "sil-001",
    "tenantID": "t1",
    "matchLabels": {"severity": "warning"},
    "startAt": "2026-08-17T09:00:00Z",
    "endAt": "2026-08-17T10:00:00Z",
    "createdBy": "u-001",
    "reason": "维护窗口静默"
  }
]
```

### POST /api/v1/alert-silences

创建静默规则（同步注入 `alertengine.Silencer`）。

- **认证**：需 `alert:write` 权限
- **请求体**：同上 `SilenceRule`（`tenantID`、`createdBy` 由请求上下文注入）
- **响应**：`201 Created`，返回完整 `SilenceRule`

### DELETE /api/v1/alert-silences/{id}

删除静默规则（同步从 `alertengine.Silencer` 移除）。

- **认证**：需 `alert:write` 权限
- **响应**：`200 OK`，`{"status": "deleted", "id": "sil-001"}`
- 不存在或跨租户：`404`

---

## 通知渠道 API

M2 通知渠道：支持 webhook / 钉钉 / 飞书 / 企微 / SMTP / Slack 等。`Config` 字段在列表/创建返回时脱敏（`secret/password/token/pass/apiKey/api_key` 替换为 `***`）。Webhook URL 经 SSRF 校验（`validateNotifyChannelWebhook`，受 `--webhook-allow-private` 控制）。

**这些渠道自 TD-92 第二批起参与自动告警外发**（此前只有「测试发送」一个消费方）：`enabled=true` 且租户与告警相同的渠道，经 `notifyLoop` 统一外发；规则配了 `notifyChannels` 则只送列表内的渠道。创建/更新时若敏感字段是明文会打 Warning（TD-88：建议 `${provider:key}` 引用）。

### GET /api/v1/notify-channels

通知渠道列表（Config 脱敏）。

- **认证**：需 `alert:read` 权限
- **响应**：`200 OK`，返回 `NotifyChannel[]`

```json
[
  {
    "id": "ch-001",
    "tenantID": "t1",
    "name": "SRE 钉钉群",
    "type": "dingtalk",
    "enabled": true,
    "config": "{\"token\":\"***\"}"
  }
]
```

### POST /api/v1/notify-channels

创建通知渠道。

- **认证**：需 `alert:write` 权限
- **请求体**：`NotifyChannel`（`tenantID` 由请求上下文注入）
- **响应**：`201 Created`，返回脱敏后的 `NotifyChannel`
- Webhook SSRF 校验失败：`400`，`{"error": "webhook URL SSRF validation failed: ..."}`

### PUT /api/v1/notify-channels/{id}

更新渠道。

- **认证**：需 `alert:write` 权限
- **请求体**：完整 `NotifyChannel`
- **响应**：`200 OK`，返回更新后的 `NotifyChannel`
- 不存在：`404`

### DELETE /api/v1/notify-channels/{id}

删除渠道。

- **认证**：需 `alert:write` 权限
- **响应**：`200 OK`，`{"status": "deleted", "id": "ch-001"}`
- 不存在或跨租户：`404`

### POST /api/v1/notify-channels/{id}/test

测试发送一条通知到指定渠道（不进入聚合 / 静默 / 抑制链路）。

- **认证**：需 `alert:read` 权限
- **请求体**（可选）：

```json
{
  "title": "测试通知",
  "body": "这是一条测试通知"
}
```

- 缺省使用内置测试消息：`title="OpsMesh 测试通知"`，`body="来自渠道 <name>（类型 <type>）的测试通知，发送时间 <now>"`
- **响应**：`200 OK`

```json
{"status": "ok", "message": "test notification sent"}
```

- 发送失败：`200 OK`，`{"status": "fail", "error": "..."}`
- 渠道不存在或跨租户：`404`；渠道配置错误：`400`

---

## 通知模板 API

M2 通知模板：按事件类型 / 严重度定制通知正文（Markdown / 纯文本 / HTML）。

### GET /api/v1/notify-templates

通知模板列表。

- **认证**：需 `alert:read` 权限
- **响应**：`200 OK`，返回 `NotifyTemplate[]`

```json
[
  {
    "id": "tpl-001",
    "tenantID": "t1",
    "name": "critical 告警模板",
    "type": "alert",
    "format": "markdown",
    "titleTmpl": "[CRITICAL] {{.DeviceID}}",
    "bodyTmpl": "设备 {{.DeviceID}} 触发 {{.Metric}} = {{.Value}}"
  }
]
```

### POST /api/v1/notify-templates

创建通知模板。

- **认证**：需 `alert:write` 权限
- **请求体**：同上 `NotifyTemplate`（`tenantID` 由请求上下文注入）
- **响应**：`201 Created`，返回完整 `NotifyTemplate`

### PUT /api/v1/notify-templates/{id}

更新模板。

- **认证**：需 `alert:write` 权限
- **请求体**：完整 `NotifyTemplate`
- **响应**：`200 OK`，返回更新后的 `NotifyTemplate`
- 不存在：`404`

### DELETE /api/v1/notify-templates/{id}

删除模板。

- **认证**：需 `alert:write` 权限
- **响应**：`200 OK`，`{"status": "deleted", "id": "tpl-001"}`
- 不存在或跨租户：`404`

---

## 部署 API

M3 部署中心：计划 + fan-out 执行 + Reconcile + Rollback。

### GET /api/v1/deploys

部署列表。

- **查询参数**：`status`（planning/running/success/failed/rolled_back）、`page`、`pageSize`
- **响应**：

```json
[
  {
    "id": "dp-001",
    "name": "nginx 滚动升级",
    "status": "success",
    "target_agents": ["a-001", "a-002"],
    "created_by": "u-001",
    "created_at": "2026-08-07T09:00:00Z"
  }
]
```

### POST /api/v1/deploys

创建部署计划。

- **请求体**：

```json
{
  "name": "nginx 滚动升级",
  "target_agents": ["a-001", "a-002"],
  "steps": [
    {"name": "拉取镜像", "type": "shell", "command": "docker pull nginx:1.25"},
    {"name": "重启服务", "type": "service", "action": "restart", "unit": "nginx"}
  ],
  "strategy": "rolling",
  "rollback_on_failure": true
}
```

- **响应**：`201 Created`，返回完整 DeployTask

### GET /api/v1/deploys/{id}

部署详情（含各 step 执行状态）。

### POST /api/v1/deploys/{id}/rollback

回滚部署。

- **响应**：`200 OK`，`{"message": "回滚已触发", "rollback_id": "dp-001-rb"}`

### POST /api/v1/deploys/{id}/execute

执行指定部署。

### POST /api/v1/deploys/{id}/promote

灰度晋级，将部署从当前阶段推进到下一阶段。

### POST /api/v1/deploys/{id}/auto-advance

启用灰度自动推进。

### GET /api/v1/deploys/{id}/auto-advance/status

查询灰度自动推进状态。

### GET /api/v1/deploys/federation

列出联邦发布计划（多集群联邦发布，复用 deployMux）。

- **认证**：需 `deploy:read` 权限
- **查询参数**：`status`（planning/running/success/failed/rolled_back）
- **响应**：`200 OK`，返回 `FederationDeploy[]`
- 联邦未启用：`501 Not Implemented`，`{"error": "federation not enabled"}`

### POST /api/v1/deploys/federation

创建联邦发布计划（跨多集群成员的统一部署）。

- **认证**：需 `deploy:write` 权限
- **请求体**：`FederationDeploy`（`tenantID`、`createdBy` 由请求上下文注入）

```json
{
  "name": "nginx 跨集群发布",
  "members": [
    {"clusterID": "k8s-001", "weight": 50},
    {"clusterID": "k8s-002", "weight": 50}
  ],
  "deployID": "dp-001",
  "strategy": "canary"
}
```

- **响应**：`201 Created`，返回完整 `FederationDeploy`

### GET /api/v1/deploys/federation/{id}

查询联邦发布详情。

- **认证**：需 `deploy:read` 权限
- **响应**：`200 OK`，返回 `FederationDeploy`
- 不存在：`404`

### POST /api/v1/deploys/federation/{id}/execute

启动联邦发布（派发首批成员）。

- **认证**：需 `deploy:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回更新后的 `FederationDeploy`

### POST /api/v1/deploys/federation/{id}/promote

推进到下一批成员（按 weight 分批）。

- **认证**：需 `deploy:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回更新后的 `FederationDeploy`

### POST /api/v1/deploys/federation/{id}/rollback

回滚全部已派发成员。

- **认证**：需 `deploy:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回更新后的 `FederationDeploy`

### GET /api/v1/deploys/federation/{id}/status

联邦级状态聚合视图（各成员集群执行状态汇总）。

- **认证**：需 `deploy:read` 权限
- **响应**：`200 OK`

```json
{
  "id": 1,
  "overall": "running",
  "members": [
    {"clusterID": "k8s-001", "status": "success", "progress": 100},
    {"clusterID": "k8s-002", "status": "running", "progress": 50}
  ]
}
```

- 不存在：`404`，`{"error": "federation not found"}`

---

## Helm 应用商店 API

M3 集成：Helm 仓库 / Chart / Release / 预置目录管理。后端依赖 `internal/helm` 包（`RepoManager` / `ReleaseManager` / `DefaultCatalog`），HTTP 层仅做参数解析与错误转换。helm CLI 不存在时各端点返回 `503`，不阻断控制面启动。

### GET /api/v1/helm/repos

列出所有已注册的 Helm 仓库。

- **认证**：需 `helm:read` 权限
- **响应**：`200 OK`

```json
{
  "repos": [
    {"name": "bitnami", "url": "https://charts.bitnami.com/bitnami", "type": "https"}
  ]
}
```

- helm 未初始化：`503`，`{"error": "helm not initialized"}`

### POST /api/v1/helm/repos

添加 Helm 仓库。

- **认证**：需 `helm:write` 权限
- **请求体**：

```json
{
  "name": "bitnami",
  "url": "https://charts.bitnami.com/bitnami",
  "type": "https"
}
```

- `name`、`url`：必填
- `type`：仓库类型（`https` / `oci` / `local`，可空）
- **响应**：`201 Created`，返回 `ChartRepo`

### DELETE /api/v1/helm/repos/{name}

删除 Helm 仓库。

- **认证**：需 `helm:write` 权限
- **响应**：`200 OK`，`{"status": "deleted", "name": "bitnami"}`
- 仓库不存在：`404`；helm CLI 不存在：`503`

### GET /api/v1/helm/repos/{name}/charts

列出指定仓库的所有 chart。

- **认证**：需 `helm:read` 权限
- **响应**：`200 OK`，`{"charts": [...]}`

### GET /api/v1/helm/charts/search

跨仓库搜索 chart。

- **认证**：需 `helm:read` 权限
- **查询参数**：`q`（必填，关键词）
- **响应**：`200 OK`，`{"charts": [...], "query": "nginx"}`
- 缺 `q`：`400`，`{"error": "q parameter required"}`

### GET /api/v1/helm/releases

列出 release。

- **认证**：需 `helm:read` 权限
- **查询参数**：`namespace`（空则列所有 namespace）
- **响应**：`200 OK`，`{"releases": [...]}`

### POST /api/v1/helm/releases

安装 release。

- **认证**：需 `helm:write` 权限
- **请求体**：

```json
{
  "namespace": "default",
  "name": "my-nginx",
  "chart": "bitnami/nginx",
  "values": {"service": {"type": "LoadBalancer"}}
}
```

- `namespace`、`name`、`chart`：必填
- **响应**：`201 Created`，返回 `Release`

### PUT /api/v1/helm/releases/{name}

升级 release。

- **认证**：需 `helm:write` 权限
- **请求体**：

```json
{
  "namespace": "default",
  "chart": "bitnami/nginx",
  "values": {"service": {"type": "ClusterIP"}}
}
```

- `namespace`、`chart`：必填
- **响应**：`200 OK`，返回更新后的 `Release`

### DELETE /api/v1/helm/releases/{name}

卸载 release。

- **认证**：需 `helm:write` 权限
- **查询参数**：`namespace`（必填）
- **响应**：`200 OK`，`{"status": "uninstalled", "name": "my-nginx"}`
- 缺 `namespace`：`400`

### POST /api/v1/helm/releases/{name}/rollback

回滚 release 到指定版本（省略 `revision` 则回滚到上一版本）。

- **认证**：需 `helm:write` 权限
- **请求体**：

```json
{
  "namespace": "default",
  "revision": 2
}
```

- `namespace`：必填
- **响应**：`200 OK`，返回回滚后的 `Release`

### GET /api/v1/helm/releases/{name}/history

获取 release 历史。

- **认证**：需 `helm:read` 权限
- **查询参数**：`namespace`（必填）
- **响应**：`200 OK`，`{"history": [...], "name": "my-nginx"}`

### GET /api/v1/helm/catalog

预置应用目录（`helm.DefaultCatalog` 静态目录）。

- **认证**：需 `helm:read` 权限
- **查询参数**：`category`（按分类过滤）、`q`（搜索关键词）
- **响应**：`200 OK`

```json
{
  "categories": ["web", "database", "queue"],
  "charts": [
    {"name": "nginx", "category": "web", "version": "1.25", "description": "Nginx web server"}
  ]
}
```

---

## 作业编排 API

M5 作业编排：DAG 创建 / 触发 / 状态查询。

### GET /api/v1/workflows

工作流列表。

- **响应**：

```json
[
  {
    "id": 1,
    "name": "发布流水线",
    "status": "active",
    "cron": "0 2 * * *",
    "agentID": "a-001",
    "createdAt": "2026-08-07T09:00:00Z"
  }
]
```

### POST /api/v1/workflows

创建工作流（含 DAG 定义，自动环检测）。

- **请求体**：

```json
{
  "name": "发布流水线",
  "agentID": "a-001",
  "cron": "0 2 * * *",
  "dag": "[{\"id\":\"n1\",\"name\":\"构建\",\"type\":\"shell\",\"command\":\"make build\"},{\"id\":\"n2\",\"name\":\"部署\",\"type\":\"shell\",\"command\":\"make deploy\",\"dependsOn\":[\"n1\"]}]"
}
```

- `dag`：节点数组的 JSON **字符串**（`WorkflowDef.DAG` 为 `json:"dag"` 字符串字段，节点间依赖由各节点 `dependsOn` 表达，非 `{nodes, edges}` 嵌套对象）
- **响应**：`201 Created`，返回完整 `WorkflowDef`（含服务端生成的 `id`、`status` 默认 `draft`）

### GET /api/v1/workflows/{id}

工作流详情。

### POST /api/v1/workflows/{id}/run

运行工作流。

- **响应**：`200 OK`，`{"run_id": "run-001", "status": "running"}`

### GET /api/v1/workflows/{id}/runs

工作流执行历史。

### POST /api/v1/workflows/{id}/runs/{run_id}/replay

重放一次历史执行：以源 run 所属工作流的**当前定义**重新展开执行（与触发同链路），在新 run 记录写入 `originRunID` 血缘（指向被重放的 run；写库后不可变，UpdateRun 不回写该列），源 run 记录不变。

- **认证**：需 `workflow:write` 权限（写操作，与触发同权）
- **路径参数**：`run_id` 为数字 run ID
- **响应**：`201 Created`，返回新 `WorkflowRun`（含 `originRunID`；该字段为 0 时省略，即首次运行）
- 源 run 不存在或不属于该工作流/本租户：`404`（与 `listRuns` 同语义，不泄露他租户存在性）
- 工作流不属于本租户：`403`；`run_id` 非数字：`400`；非 POST 方法：`405`；其他错误：`500`（错误体均为 JSON `{"error": ...}`）

```json
{
  "id": 42,
  "workflowID": 7,
  "tenantID": "t1",
  "startedAt": "2026-11-09T16:30:00Z",
  "finishedAt": "0001-01-01T00:00:00Z",
  "status": "running",
  "nodeStates": {},
  "originRunID": 17
}
```

---

## 审批 API

M5 审批中心：审批流定义 + 审批请求生命周期。依赖 `internal/approval.Engine`，Server 持有 `*approval.Engine` 实例。所有写操作触发审计 + 事件总线发布；审批状态变更同步发布 SSE 事件 `approval_status`。

### GET /api/v1/approval/flows

列出审批流（按租户过滤）。

- **认证**：需 `approval:read` 权限
- **响应**：`200 OK`

```json
{
  "flows": [
    {
      "id": "flow-001",
      "tenantID": "t1",
      "name": "上线审批",
      "steps": [
        {"order": 1, "approver": "u-002", "name": "主管审批"}
      ]
    }
  ],
  "total": 1
}
```

### POST /api/v1/approval/flows

创建审批流。

- **认证**：需 `approval:write` 权限
- **请求体**：`ApprovalFlow`（`id` 未提供时自动生成 `flow-<8hex>`，`tenantID` 由请求上下文注入）
- **响应**：`201 Created`，返回完整 `ApprovalFlow`

### GET /api/v1/approval/flows/{id}

审批流详情。

- **认证**：需 `approval:read` 权限
- **响应**：`200 OK`，返回 `ApprovalFlow`
- 不存在：`404`；跨租户：`403`

### PUT /api/v1/approval/flows/{id}

更新审批流。

- **认证**：需 `approval:write` 权限
- **请求体**：完整 `ApprovalFlow`（`id` 取路径参数）
- **响应**：`200 OK`，返回更新后的 `ApprovalFlow`

### DELETE /api/v1/approval/flows/{id}

删除审批流。

- **认证**：需 `approval:write` 权限
- **响应**：`200 OK`，`{"status": "deleted", "id": "flow-001"}`

### GET /api/v1/approval/requests

列出审批请求。

- **认证**：需 `approval:read` 权限
- **查询参数**：`status`（pending/approved/rejected/cancelled）
- **响应**：`200 OK`，`{"requests": [...], "total": N}`

### POST /api/v1/approval/requests

提交审批请求。

- **认证**：需 `approval:write` 权限
- **请求体**：`ApprovalRequest`（`id` 自动生成 `apr-<8hex>`，`operator` 默认取当前用户，`status` 默认 `pending`）

```json
{
  "flowID": "flow-001",
  "triggerType": "deploy",
  "target": "dp-001",
  "payload": {"name": "nginx 滚动升级"}
}
```

- **响应**：`201 Created`，返回完整 `ApprovalRequest`

### GET /api/v1/approval/requests/{id}

审批请求详情。

- **认证**：需 `approval:read` 权限
- **响应**：`200 OK`，返回 `ApprovalRequest`
- 不存在：`404`；跨租户：`403`

### POST /api/v1/approval/requests/{id}/approve

审批通过（推进到下一审批节点或最终通过）。

- **认证**：需 `approval:approve` 权限
- **请求体**：`{"comment": "同意，可上线"}`
- **响应**：`200 OK`，`{"status": "approved", "id": "apr-001"}`
- 同时发布 SSE 事件 `approval_status`，data: `{"requestID":"apr-001","status":"approved"}`

### POST /api/v1/approval/requests/{id}/reject

审批拒绝。

- **认证**：需 `approval:approve` 权限
- **请求体**：`{"comment": "风险过大，驳回"}`
- **响应**：`200 OK`，`{"status": "rejected", "id": "apr-001"}`
- 同时发布 SSE 事件 `approval_status`，data: `{"requestID":"apr-001","status":"rejected"}`

### POST /api/v1/approval/requests/{id}/cancel

取消审批请求（提交者主动撤销）。

- **认证**：需 `approval:write` 权限
- **请求体**：无
- **响应**：`200 OK`，`{"status": "cancelled", "id": "apr-001"}`
- 同时发布 SSE 事件 `approval_status`，data: `{"requestID":"apr-001","status":"cancelled"}`

### GET /api/v1/approval/requests/{id}/history

审批历史（每步审批节点 + 操作人 + 时间 + 备注）。

- **认证**：需 `approval:read` 权限
- **响应**：`200 OK`，返回 `ApprovalHistory[]`
- 跨租户：`403`

### GET /api/v1/approval/pending

待我审批列表（按当前 `X-User-Id` 过滤，再按租户隔离）。

- **认证**：需 `approval:read` 权限
- **响应**：`200 OK`，`{"pending": [...], "total": N}`

---

## CMDB API

M2 配置库：CI 类型 / CI 实例 / 关系 / 属性模板。

### GET /api/v1/cmdb/types

CI 类型列表。

### POST /api/v1/cmdb/types

创建 CI 类型。

- **请求体**：

```json
{
  "name": "host",
  "display_name": "主机",
  "attributes": [
    {"name": "ip", "type": "string", "required": true},
    {"name": "cpu_cores", "type": "int"}
  ]
}
```

### GET /api/v1/cmdb/ci

CI 实例列表。

- **查询参数**：`type`、`status`（默认 active）

### POST /api/v1/cmdb/ci

创建 CI 实例（进入待审批状态）。

- **请求体**：

```json
{
  "type": "host",
  "name": "web-01",
  "attributes": {"ip": "10.30.0.5", "cpu_cores": 8}
}
```

- **响应**：`201 Created`

### GET /api/v1/cmdb/ci/search

CI 全文检索（2026-10-05 新增）。按相关度降序返回命中项。

- **权限**：`cmdb:read`
- **查询参数**：

| 参数 | 必填 | 说明 |
|---|---|---|
| `q` | 是 | 检索词。中英文混合；按分词**前缀**匹配（`web` 命中 `web-01` 与 `webserver`），中文按字切分 |
| `type` | 否 | 按 CI 类型过滤 |
| `status` | 否 | 按状态过滤，默认 `active` |
| `limit` | 否 | 返回条数上限，默认 50，上限 500 |
| `mode` | 否 | `all`（默认，全部词命中）/ `any`（任一词命中）/ `phrase`（须连续出现在同一字段内） |

- **检索范围**：`name`、`ciType`、`attrs`（键与值）、`id`、`agentID`、`deviceID`、`source`
- **已知限制**：SQL 后端召回窗口上限 1000 条候选，超出部分不参与排序；彻底解决需为 `ci_items` 建 FULLTEXT 索引。

- **响应**：`200 OK`

```json
[
  {
    "id": "ci-1",
    "ciType": "machine",
    "name": "web-01",
    "status": "active",
    "attrs": {"ip": "10.0.0.1"},
    "score": 6.0,
    "matched": ["web"]
  }
]
```

`score` 为字段加权相关度（`name` 3.0 / `attrs` 2.0 / `ciType` 1.5 / 标识类 1.0，词频取对数饱和）；
`matched` 为命中的检索词，供前端高亮。

### GET /api/v1/cmdb/ci/{id}

CI 实例详情。

### PUT /api/v1/cmdb/ci/{id}

更新 CI 实例。

### DELETE /api/v1/cmdb/ci/{id}

删除 CI 实例。

### GET /api/v1/cmdb/ci/pending

待审批 CI 列表。

### POST /api/v1/cmdb/ci/{id}/approve

审批 CI 实例（管理员）。

### GET /api/v1/cmdb/ci/export

导出 CI（CSV）。

- **查询参数**：`type`
- **响应**：`200 OK`，`Content-Type: text/csv`

### POST /api/v1/cmdb/ci/import

导入 CI（CSV）。

- **请求体**：`multipart/form-data`，字段 `file`
- **响应**：`200 OK`，`{"imported": 10, "failed": 0}`

### GET /api/v1/cmdb/relations

关系列表。

### POST /api/v1/cmdb/relations

创建关系（如依赖、包含）。

- **请求体**：

```json
{
  "from_ci_id": "ci-001",
  "to_ci_id": "ci-002",
  "relation_type": "depends_on"
}
```

### GET /api/v1/cmdb/attr-templates

属性模板列表。

### POST /api/v1/cmdb/attr-templates

创建属性模板。

### GET /api/v1/cmdb/attr-templates/{id}

属性模板详情。

---

## CMDB 采集与变更审批 API

M2/M3 增强：CI 自动采集 + 变更审批流。CI 创建/修改/删除走审批，审批通过后才执行实际变更。

### POST /api/v1/cmdb/collect

手动触发全量采集（不经过 leader 校验，适合运维干预场景；定时采集仅 leader 副本执行）。

- **认证**：需 `cmdb:write` 权限
- **请求体**：无
- **响应**：`200 OK`

```json
{
  "collected": 12,
  "failed": 0
}
```

- 采集器未初始化：`503`，`{"error": "cmdb collector not initialized"}`
- 采集失败：`500`

### GET /api/v1/cmdb/changes

列出变更申请。

- **认证**：需 `cmdb:read` 权限
- **查询参数**：`status`（pending/approved/rejected/cancelled，省略返回全部）
- **响应**：`200 OK`

```json
{
  "changes": [
    {
      "id": "chg-001",
      "tenantID": "t1",
      "requester": "u-001",
      "operation": "create",
      "ciType": "host",
      "ciName": "web-01",
      "payload": {"ip": "10.30.0.5"},
      "status": "pending",
      "createdAt": "2026-08-17T09:00:00Z"
    }
  ],
  "total": 1
}
```

### POST /api/v1/cmdb/changes

提交变更申请（CI 创建/修改/删除均经此端点进入审批流）。

- **认证**：需 `cmdb:write` 权限
- **请求体**：`CMDBChangeRequest`（`tenantID`、`requester` 由请求上下文注入）

```json
{
  "operation": "create",
  "ciType": "host",
  "ciName": "web-01",
  "payload": {"ip": "10.30.0.5", "cpu_cores": 8}
}
```

- **响应**：`201 Created`，返回完整 `CMDBChangeRequest`

### GET /api/v1/cmdb/changes/{id}

变更详情。

- **认证**：需 `cmdb:read` 权限
- **响应**：`200 OK`，返回 `CMDBChangeRequest`
- 不存在：`404`；跨租户：`403`

### POST /api/v1/cmdb/changes/{id}/approve

审批通过变更（执行实际 CI 变更）。

- **认证**：需 `cmdb:approve` 权限
- **请求体**：`{"comment": "同意"}`
- **响应**：`200 OK`，`{"status": "approved", "id": "chg-001"}`
- 跨租户：`403`

### POST /api/v1/cmdb/changes/{id}/reject

驳回变更。

- **认证**：需 `cmdb:approve` 权限
- **请求体**：`{"comment": "IP 已被占用"}`
- **响应**：`200 OK`，`{"status": "rejected", "id": "chg-001"}`
- 跨租户：`403`

---

## OS 优化 API

预置 OS 基础环境优化模板（14+ 模板），可在指定 agent 上执行。

### GET /api/v1/os-templates

模板列表。

- **查询参数**：`category`（kernel/network/security/performance）、`risk`（low/medium/high）、`os`
- **响应**：

```json
[
  {
    "id": "tpl-001",
    "name": "内核参数调优",
    "category": "kernel",
    "risk": "low",
    "os": "linux",
    "description": "调整 swappiness 与文件句柄"
  }
]
```

### GET /api/v1/os-templates/{id}

模板详情（含具体执行步骤）。

### POST /api/v1/os-templates/{id}/execute

在指定 agent 上执行优化模板。

- **请求体**：

```json
{
  "agentID": "a-001",
  "paramsMap": {"swappiness": "10"},
  "params": ["--swappiness=10"]
}
```

- `agentID`：必填，目标 agent
- `paramsMap`：模板定义了参数 schema 时使用（占位符替换模式）
- `params`：模板无参数定义时使用（位置参数注入模式）

- **响应**：`201 Created`，`{"task": {...}, "templateID": "tpl-001", "templateName": "内核参数调优"}`

---

## 中间件部署 API

预置中间件部署模板（29 个模板：nginx/redis/mysql/kafka/apache 等），每个模板提供可选版本目录（`versions`），支持部署/卸载/实例查询。

### GET /api/v1/middleware-templates

模板列表。

- **查询参数**：`category`、`risk`
- **响应**：

```json
[
  {
    "id": "mw-001",
    "name": "Nginx 1.25",
    "category": "web",
    "risk": "low",
    "version": "1.25",
    "versions": [
      {"version": "1.25", "dockerImage": "nginx:1.25", "default": true},
      {"version": "1.27", "dockerImage": "nginx:1.27"}
    ]
  }
]
```

### GET /api/v1/middleware-templates/{id}

模板详情（含部署参数 schema 与版本目录 `versions`）。

### POST /api/v1/middleware-templates/{id}/deploy

在指定 agent 上部署中间件。

- **请求体**：

```json
{
  "agentID": "a-001",
  "deployType": "docker",
  "version": "1.25",
  "params": {"port": "80", "workers": "4"}
}
```

- **说明**：`version` 为可选版本号（也可放在 `params.version`），对应模板 `versions[]` 中的一项；
  缺省或未匹配时使用默认版本（`default: true`），docker 脚本中的 `{image}` 占位符按所选版本的
  `dockerImage` 替换。

- **响应**：`201 Created`，`{"task": {...}, "taskID": "t-001", "templateID": "mw-001", "templateName": "Nginx 1.25", "deployType": "docker", "version": "1.25"}`

### GET /api/v1/middleware-instances

已部署中间件实例列表。

- **查询参数**：`agentID`、`category`

### POST /api/v1/middleware-instances/{id}/uninstall

卸载中间件实例。

- **请求体**：`{"agentID": "a-001", "templateID": "mw-001", "deployType": "docker"}`
- **响应**：`201 Created`，`{"task": {...}, "taskID": "t-002", "instanceID": "mi-001", "templateID": "mw-001", "templateName": "Nginx 1.25", "deployType": "docker"}`

---

## K8s 管理 API

Phase 3 K8s 多集群管理（client-go 集成）。

### GET /api/v1/k8s/clusters

集群列表。

- **响应**（`store.K8sCluster` 数组，`kubeconfig` 脱敏为 `***`）：

```json
{
  "clusters": [
    {
      "id": "k8s-001",
      "tenantId": "default",
      "name": "prod-cluster",
      "server": "https://1.2.3.4:6443",
      "kubeconfig": "***",
      "status": "online",
      "createdAt": "2026-08-01T00:00:00Z",
      "updatedAt": "2026-08-01T00:00:00Z"
    }
  ]
}
```

`status` 取值：`online`（连接成功）/ `offline`（连接失败）/ `unknown`（未测试，创建初始态）。

### POST /api/v1/k8s/clusters

注册集群。

- **权限**：需 `k8s:write` 权限，且请求头须带 `X-Tenant-ID`（否则 401）
- **请求体**（`name` 与 `kubeconfig` 必填，`server` 可选）：

```json
{
  "name": "prod-cluster",
  "server": "https://1.2.3.4:6443",
  "kubeconfig": "apiVersion: v1\nkind: Config\n..."
}
```

- **响应**：`201 Created`，返回创建的集群（`tenantId` 取自请求头 `X-Tenant-ID`，`kubeconfig` 已加密存储、响应中脱敏为 `***`；`status` 初始 `unknown`，服务端尝试建立连接后置 `online`/`offline`）

### GET /api/v1/k8s/clusters/{id}

集群详情。

### DELETE /api/v1/k8s/clusters/{id}

删除集群注册。

### POST /api/v1/k8s/clusters/{id}/test

测试集群连接。

- **响应**：`200 OK`，`{"ok": true, "version": "1.28.0", "nodes": 3}`

### K8s 资源管理（经集群代理）

以下端点经指定集群代理操作 K8s 资源，均要求 `k8s:read`（读）/ `k8s:write`（写）权限，并做租户隔离（校验集群归属当前租户，不泄露存在性）。路径中 `{ns}` 为 namespace。

#### Namespace

- `GET /api/v1/k8s/clusters/{id}/namespaces` — Namespace 列表
  - 响应：`{"namespaces": [{"name": "default", "status": "Active", "createdAt": "2026-08-01T00:00:00Z"}]}`

#### Pod

- `GET /api/v1/k8s/clusters/{id}/pods?namespace={ns}` — Pod 列表（`namespace` 为空时跨所有 namespace）
  - 响应：`{"pods": [{"name": "app-xxx", "namespace": "default", "status": "Running", "podIP": "10.244.0.5", "nodeIP": "10.30.0.5", "restarts": 0, "age": "1h"}]}`
- `GET /api/v1/k8s/clusters/{id}/pods/{ns}/{name}/logs?container=&tailLines=` — Pod 日志（`container` 多容器 pod 时必填；`tailLines` 限制返回行数）
  - 响应：`{"logs": "..."}`
- `DELETE /api/v1/k8s/clusters/{id}/pods/{ns}/{name}` — 删除 Pod

#### Deployment

- `GET /api/v1/k8s/clusters/{id}/deployments?namespace={ns}` — Deployment 列表
- `GET /api/v1/k8s/clusters/{id}/deployments/{ns}/{name}` — Deployment 详情
- `POST /api/v1/k8s/clusters/{id}/deployments/{ns}/{name}/scale` — 扩缩容
  - 请求体：`{"replicas": 5}`
- `POST /api/v1/k8s/clusters/{id}/deployments/{ns}/{name}/restart` — 重启（rolling restart）
- `POST /api/v1/k8s/clusters/{id}/deployments/{ns}/{name}/rollback` — 回滚到上一版本

#### Service / ConfigMap / Secret

- `GET /api/v1/k8s/clusters/{id}/services?namespace={ns}` — Service 列表
- `GET /api/v1/k8s/clusters/{id}/configmaps?namespace={ns}` — ConfigMap 列表
- `GET /api/v1/k8s/clusters/{id}/secrets?namespace={ns}` — Secret 列表（仅返回元数据，不返回 `data`）

#### Node

- `GET /api/v1/k8s/clusters/{id}/nodes` — Node 列表（含角色、容量、可调度性）

#### 集群概览

- `GET /api/v1/k8s/clusters/{id}/dashboard` — 集群仪表盘概览（节点数 / Pod 数 / 健康度 / 资源使用率）
- `GET /api/v1/k8s/clusters/{id}/health` — 集群健康检查（控制面 / 数据面 / 调度器 / etcd 状态）

---

## 网络拓扑与诊断 API

M6 集成：网络拓扑发现 + 网络诊断工具 + 批量连通性检测。诊断命令（ping/traceroute/tcping/nslookup/curl）通过下发 shell task 到指定 agent 执行，复用现有任务机制；结果经 `/api/v1/network/diagnose/{taskId}` 或 `/api/v1/tasks/{id}/result` 查询。拓扑探测结果缓存 5 分钟。

### GET /api/v1/network/topology

返回网络拓扑图（节点=设备/agent，边=连通性+延迟）。

- **认证**：需 `device:read` 权限
- **查询参数**：`refresh`（`true` 强制刷新，忽略缓存重新探测）
- **响应**：`200 OK`

```json
{
  "nodes": [
    {"id": "d-001", "hostname": "host-1", "ip": "10.30.0.5", "status": "online", "os": "linux", "segment": "seg-a"}
  ],
  "edges": [
    {"source": "d-001", "target": "d-002", "latencyMs": 0.234, "loss": 0, "alive": true}
  ],
  "generatedAt": "2026-08-17T09:00:00Z",
  "tenantID": "t1"
}
```

- 探测策略：对在线设备两两组合下发 ping，同步等待最多 3 秒收集结果；未完成的不阻塞，下次刷新补齐

### GET /api/v1/network/topology/cache

返回最近一次缓存的拓扑（不触发探测）。

- **认证**：需 `device:read` 权限
- **响应**：`200 OK`

```json
{
  "nodes": [...],
  "edges": [...],
  "generatedAt": "2026-08-17T09:00:00Z",
  "tenantID": "t1",
  "cached": true
}
```

- 无缓存：`200 OK`，`{"nodes": [], "edges": [], "generatedAt": "0001-01-01T00:00:00Z", "cached": false}`

### POST /api/v1/network/diagnose

发起网络诊断任务。

- **认证**：需 `task:write` 权限
- **请求体**：

```json
{
  "agentId": "a-001",
  "tool": "ping",
  "target": "10.30.0.2",
  "options": {"count": 4, "timeout": 5, "port": 0}
}
```

- `agentId`、`target`：必填
- `tool`：`ping` / `traceroute` / `tcping` / `nslookup` / `curl`
- `options.count`：1-100，默认 4
- `options.timeout`：1-30 秒，默认 5
- `options.port`：`tool=tcping` 时必填
- 命令构造按 agent.OS 区分 Linux/Windows（如 Windows ping 用 `-n`/`-w`，traceroute 用 `tracert`，tcping 用 PowerShell `Test-NetConnection`）
- **响应**：`202 Accepted`

```json
{"taskId": "t-001"}
```

- agent 不存在或跨租户：`404`

### GET /api/v1/network/diagnose/{taskId}

查询诊断任务结果（复用 `store.TaskResult`）。

- **认证**：需 `task:read` 权限
- **响应**：`200 OK`

```json
{
  "taskId": "t-001",
  "exitCode": 0,
  "stdout": "PING 10.30.0.2 ... 3 packets transmitted, 3 received, 0% packet loss",
  "stderr": "",
  "durationMs": 2002,
  "finishedAt": "2026-08-17T09:00:02Z",
  "pending": false
}
```

- 任务仍在执行：`200 OK`，`{"taskId": "t-001", "status": "running", "pending": true}`
- 任务不存在：`404`；跨租户：`403`

### POST /api/v1/network/connectivity

批量连通性检测（对每个 target 发起 tcping/ping，同步等待最多 5 秒收集结果）。

- **认证**：需 `task:write` 权限
- **请求体**：

```json
{
  "sourceAgentId": "a-001",
  "targets": [
    {"ip": "10.30.0.2", "port": 22},
    {"ip": "10.30.0.3"}
  ]
}
```

- `targets[].port` > 0 时用 tcping（`nc -zv` / `Test-NetConnection`），否则用 ping
- **响应**：`200 OK`

```json
{
  "results": [
    {"target": "10.30.0.2", "alive": true, "latencyMs": 0},
    {"target": "10.30.0.3", "alive": true, "latencyMs": 0.234}
  ]
}
```

- source agent 不存在或跨租户：`404`

---

## 密钥管理 API

安全增强：密钥 provider（env / file / vault / chain）配置概览 + 连接测试 + key 枚举。所有端点不返回 Vault token 与密钥值（仅 key 名称 + 来源 provider）。

### GET /api/v1/secrets/status

返回当前 provider 配置概览（不包含 Vault token）。

- **认证**：需 `secrets:read` 权限
- **响应**：`200 OK`

```json
{
  "provider": "chain:env,file,vault",
  "enabled": true,
  "addr": "https://vault.example.com:8200",
  "mount": "secret",
  "file": "/etc/opsmesh/secrets.json"
}
```

- `enabled`：`cfg.SecretProvider` 非空时为 true
- `addr` / `mount`：仅 vault/chain:*vault 时非空
- `file`：仅 file/chain:*file 时非空

### POST /api/v1/secrets/test

测试 Vault provider 连接（构造临时 `VaultProvider` 发起一次轻量探测）。

- **认证**：需 `secrets:write` 权限
- **请求体**：

```json
{
  "addr": "https://vault.example.com:8200",
  "token": "s.xxxxxxxx",
  "mount": "secret"
}
```

- `addr`：必填；`token` 为空时回退环境变量 `OPSMESH_VAULT_TOKEN`；`mount` 默认 `secret`
- SSRF 校验：拒绝私网/环回/元数据地址（`validateURLSSRF`）
- **响应**：`200 OK`

```json
{"ok": true, "latencyMs": 42}
```

- SSRF 拦截 / token 缺失 / Vault 不可达：`200 OK`，`{"ok": false, "latencyMs": N, "error": "..."}`
- 注：探测到 404 也视为 Vault 可达（`ok: true`）

### GET /api/v1/secrets/keys

返回密钥 key 列表（仅名称 + 来源 provider，不含值）。

- **认证**：需 `secrets:read` 权限
- **响应**：`200 OK`

```json
[
  {"key": "DB_PASSWORD", "provider": "env"},
  {"key": "a/b", "provider": "file"},
  {"key": "api_key", "provider": "file"}
]
```

- 数据来源：
  - `env` provider：扫描 `OPSMESH_` 前缀环境变量
  - `file` provider：从 `cfg.SecretFile` 加载 JSON 并扁平化 key 路径（如 `{"a":{"b":"v"}}` → `a/b`）
  - `vault` provider：KV v2 不支持全量 list，返回空（前端展示"暂无密钥"）
  - `chain:` 多 provider 合并按 key 去重（优先级高者保留）
- 未配置 provider：`200 OK`，`[]`

---

## 租户配额 API

多租户资源配额：限制每租户的设备数 / 任务数 / 告警数上限，超额拒绝（创建路径返回 `429` 或 `403`）。配额为 0 表示不限；未设置配额的租户使用默认配额（来自 `--quota-max-devices` / `--quota-max-tasks` / `--quota-max-alerts`）。

### GET /api/v1/quotas

列出当前租户配额 + 用量（管理端用）。

- **认证**：需 `quota:read` 权限
- **响应**：`200 OK`

```json
{
  "enabled": true,
  "current": {
    "quota": {"maxDevices": 100, "maxTasks": 1000, "maxAlerts": 50},
    "usage": {"devices": 12, "tasks": 34, "alerts": 3}
  }
}
```

- 未启用配额检查：`200 OK`，`{"enabled": false, "quotas": []}`

### GET /api/v1/quotas/{tenantID}

获取指定租户配额 + 当前用量。

- **认证**：需 `quota:read` 权限；非 admin 用户仅能查看自己租户的配额（跨租户访问返回 `403`）
- **响应**：`200 OK`，返回 `QuotaUsage`

```json
{
  "quota": {"maxDevices": 100, "maxTasks": 1000, "maxAlerts": 50},
  "usage": {"devices": 12, "tasks": 34, "alerts": 3}
}
```

### PUT /api/v1/quotas/{tenantID}

设置租户配额（仅 admin 角色可跨租户设置）。

- **认证**：需 `quota:write` 权限 + admin 角色
- **请求体**：

```json
{
  "maxDevices": 200,
  "maxTasks": 2000,
  "maxAlerts": 100
}
```

- 各字段为 0 表示不限；负数返回 `400`
- **响应**：`200 OK`，返回更新后的 `QuotaConfig`
- 非 admin：`403`，`{"error": "admin role required to set quota"}`

### DELETE /api/v1/quotas/{tenantID}

清除租户配额（回退到默认配额）。

- **认证**：需 `quota:write` 权限 + admin 角色
- **响应**：`200 OK`，`{"status": "deleted", "tenantID": "t1"}`

---

## 审计 API

### GET /api/v1/audits

审计事件检索（100% 留痕）。

- **查询参数**：
  - `tenant` — 租户过滤
  - `action` — 动作类型（如 `task:create`、`device:delete`、`auth:login`）
  - `from` — 起始时间（RFC3339）
  - `to` — 结束时间（RFC3339）
  - `limit` — 上限（默认 100）
- **响应**：

```json
[
  {
    "id": "au-001",
    "tenant_id": "t1",
    "user_id": "u-001",
    "action": "task:create",
    "resource": "t-001",
    "detail": "下发 shell 任务 uname -a",
    "ip": "10.0.0.1",
    "created_at": "2026-08-07T09:00:00Z"
  }
]
```

---

## 日志 API

M6 日志检索：双后端（Memory/SQL/Loki/ES）+ offset 分页。

### GET /api/v1/logs

日志检索。

- **查询参数**：
  - `deviceID`、`agentID` — 来源过滤
  - `level` — 日志级别（debug/info/warn/error）
  - `source` — 来源
  - `keyword` — 关键词
  - `from`、`to` — 时间范围（RFC3339）
  - `limit`、`offset` — 分页
- **响应**：

```json
[
  {
    "id": "log-001",
    "tenantID": "default",
    "deviceID": "d-001",
    "agentID": "a-001",
    "taskID": "t-001",
    "level": "info",
    "source": "task",
    "message": "任务执行完成",
    "timestamp": "2026-08-07T09:00:00Z"
  }
]
```

### POST /api/v1/logs

追加日志（agent 经 gRPC 上报时由控制面代写入）。

> **ES / Loki 后端下返回 `501 Not Implemented`**：这两种后端按设计只读，日志须由
> filebeat / promtail / fluent-bit 直推，控制面不写入。此前该场景返回 `200/201` 却什么都没落
> （`Append` 是 `return nil` 的 noop），属静默丢数据；现改为显式能力错误。
> 要让 OpsMesh 写入日志，请把 `log-backend` 配成 `memory` 或 `sql`。
> 同样地，agent 日志上报的 M6 检索桥接在只读后端下**整轮跳过**并只打一条 WARN，
> 日志仍进 `SaveLogs`（`GET /api/v1/agent-logs` 可查），只是不进 `/api/v1/logs` 检索面。

- **请求体**：

```json
{
  "deviceID": "d-001",
  "agentID": "a-001",
  "level": "info",
  "source": "task",
  "message": "自定义日志条目"
}
```

---

## 联邦 API

控制面联邦：仅当 `--federation-peers` 非空时注册。联邦通道硬化为 mTLS + HMAC 签名。

### GET /api/v1/federation/peers

联邦 peer 列表（含可达性状态）。

- **响应**：

```json
[
  {"address": "http://peer1:8080", "reachable": true, "latency_ms": 5},
  {"address": "http://peer2:8080", "reachable": false, "latency_ms": 0}
]
```

### POST /api/v1/federation/forward/task

跨网段转发任务到 peer 控制面执行。

- **请求体**：标准 Task 对象
- **响应**：`200 OK`，`{"forwarded_to": "http://peer1:8080", "task_id": "t-001"}`

### GET /api/v1/federation/devices

联邦设备视图（聚合所有 peer 的设备清单）。

- **响应**：

```json
[
  {"peer": "http://peer1:8080", "devices": [...]},
  {"peer": "http://peer2:8080", "devices": [...], "error": "unreachable"}
]
```

---

## SSE 事件流 API

### GET /api/v1/events/stream

SSE 实时推送（替代 5s 轮询）。推送设备状态变更、任务状态变更、告警产出等事件。

- **响应**：`Content-Type: text/event-stream`，长连接

```
event: task_status
data: {"task_id":"t-001","status":"done","exit_code":0}

event: device_state
data: {"device_id":"d-001","state":"online"}

event: alert
data: {"id":"al-001","severity":"critical","title":"任务死信"}
```

---

## 纳管 Bootstrap 端点

### GET /install.sh

agent bootstrap 安装脚本（curl 管道执行）。

- **响应**：`200 OK`，`Content-Type: text/x-shellscript`

```bash
# 用法
curl -fsSL http://controlplane:8080/install.sh | sh -s -- --token=<tok> --control-addr=http://controlplane:8080
```

### GET /bin/opsmesh-agent

agent 二进制下载（纳管 bootstrap 拉取）。

- **响应**：`200 OK`，`Content-Type: application/octet-stream`

---

## 平台化 API（租户 / API Key / 插件市场 / 平台管理）

Phase 6 平台化：多租户管理 + 程序化访问（API Key）+ 插件市场 + 平台配置/健康/指标。
除租户与插件市场为平台级资源外，API Key 按租户隔离（`X-Tenant-ID` 必填）。

### GET /api/v1/tenants

列出租户（平台级，跨租户可见）。

- **认证**：需 `tenant:read` 权限
- **响应**：`200 OK`

```json
{
  "tenants": [
    {
      "id": "t1",
      "name": "tenant-a",
      "displayName": "租户 A",
      "status": "active",
      "quota": {"maxDevices": 100, "maxTasks": 0, "maxActiveTasks": 0, "maxAlerts": 50, "maxAgents": 0, "maxWebhooks": 0, "maxAPIKeys": 0},
      "usage": {"devices": 12, "tasks": 34, "activeTasks": 2, "alerts": 3, "agents": 12, "webhooks": 1, "apiKeys": 2},
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/tenants

创建租户。

- **认证**：需 `tenant:write` 权限
- **请求体**：`Tenant` 对象（`name` 必填；`status` 缺省为 `active`）

```json
{
  "name": "tenant-a",
  "displayName": "租户 A",
  "quota": {"maxDevices": 100}
}
```

- `name`：必填
- `status`：`active` | `suspended` | `disabled`，缺省 `active`
- **响应**：`201 Created`，返回完整 `Tenant`

### GET /api/v1/tenants/{id}

租户详情。

- **认证**：需 `tenant:read` 权限
- **响应**：`200 OK`，返回 `Tenant`
- 不存在：`404`，`{"error": "tenant not found"}`

### PUT /api/v1/tenants/{id}

更新租户（请求体为完整 `Tenant`，`id` 取路径参数）。

- **认证**：需 `tenant:write` 权限
- **请求体**：同创建接口
- **响应**：`200 OK`，返回更新后的 `Tenant`
- 不存在：`404`

### DELETE /api/v1/tenants/{id}

删除租户。平台根租户 `default` 拒绝删除（409）；删除成功后级联清理该租户的
APIKey / Webhook / Script 三域子资源（其余域暂未级联）。

- **认证**：需 `tenant:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 删除 `default`：`409`，`{"error": "cannot delete platform tenant 'default'"}`
- 不存在：`404`

### POST /api/v1/tenants/{id}/suspend

暂停租户（`status` → `suspended`）。

- **认证**：需 `tenant:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回状态为 `suspended` 的 `Tenant`
- 不存在：`404`

### POST /api/v1/tenants/{id}/activate

激活租户（`status` → `active`）。

- **认证**：需 `tenant:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回状态为 `active` 的 `Tenant`
- 不存在：`404`

### GET /api/v1/apikeys

列出当前租户的 API Key（按 `X-Tenant-ID` 隔离）。

- **认证**：需 `apikey:read` 权限
- **响应**：`200 OK`

```json
{
  "apiKeys": [
    {
      "id": "ak-001",
      "tenantID": "t1",
      "name": "ci-bot",
      "scopes": ["device:read", "task:write"],
      "rateLimitPerSec": 0,
      "expiresAt": "0001-01-01T00:00:00Z",
      "lastUsedAt": "0001-01-01T00:00:00Z",
      "enabled": true,
      "createdAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

> Key 仅为 SHA-256 hash，JSON 序列化时不输出（`json:"-"`），明文只在创建时返回一次。

### POST /api/v1/apikeys

创建 API Key。服务端生成明文 key（仅此一次返回）+ SHA-256 hash 落库，`enabled` 强制为 true。

- **认证**：需 `apikey:write` 权限
- **请求体**：

```json
{
  "name": "ci-bot",
  "scopes": ["device:read", "task:write"],
  "rateLimitPerSec": 10
}
```

- `name`：必填
- **响应**：`201 Created`

```json
{
  "apiKey": {"id": "ak-001", "name": "ci-bot", "scopes": ["device:read", "task:write"], "enabled": true},
  "plainKey": "omk-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
}
```

> `plainKey` 仅本次响应返回，之后不可再获取。

### GET /api/v1/apikeys/{id}

API Key 详情。

- **认证**：需 `apikey:read` 权限
- **响应**：`200 OK`，返回 `APIKey`
- 不存在：`404`，`{"error": "api key not found"}`

### PUT /api/v1/apikeys/{id}

更新 API Key。白名单字段合并（仅允许更新 `Name` 与 `Scopes`）：
`Enabled` 必须走 `/enable|/disable` 端点；`Key`（hash）/ `ID` / `TenantID` / `CreatedAt` 强制保留原值。
`scopes` 不允许清空（防提权）。

- **认证**：需 `apikey:write` 权限
- **请求体**：

```json
{
  "name": "ci-bot-v2",
  "scopes": ["device:read", "task:write", "alert:read"]
}
```

- `scopes` 为空数组：`400`，`{"error": "scopes must not be empty"}`
- **响应**：`200 OK`，返回更新后的 `APIKey`
- 不存在：`404`

### DELETE /api/v1/apikeys/{id}

删除 API Key。

- **认证**：需 `apikey:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/apikeys/{id}/enable

启用 API Key（`enabled` → true）。

- **认证**：需 `apikey:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回更新后的 `APIKey`
- 不存在：`404`

### POST /api/v1/apikeys/{id}/disable

禁用 API Key（`enabled` → false）。

- **认证**：需 `apikey:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回更新后的 `APIKey`
- 不存在：`404`

### GET /api/v1/marketplace/plugins

列出插件市场全部插件（平台级）。

- **认证**：需 `plugin:read` 权限
- **响应**：`200 OK`

```json
{
  "plugins": [
    {
      "id": "plg-001",
      "name": "mysql-exporter",
      "version": "1.2.0",
      "description": "MySQL 指标采集插件",
      "author": "opsmesh",
      "type": "data",
      "downloadURL": "https://plugins.opsmesh.io/mysql-exporter-1.2.0.tar.gz",
      "checksum": "sha256:...",
      "installed": true,
      "enabled": true,
      "createdAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/marketplace/plugins

注册插件到市场。

- **认证**：需 `plugin:write` 权限
- **请求体**：

```json
{
  "name": "mysql-exporter",
  "version": "1.2.0",
  "description": "MySQL 指标采集插件",
  "author": "opsmesh",
  "type": "data",
  "downloadURL": "https://plugins.opsmesh.io/mysql-exporter-1.2.0.tar.gz",
  "checksum": "sha256:..."
}
```

- `name`、`version`、`type`：必填
- `type`：白名单 `data` | `logic` | `integration`
- `downloadURL`：可空（内嵌插件）；非空时仅允许 `http` / `https` scheme（拒绝 `file://` 等）
- **响应**：`201 Created`，返回完整 `Plugin`

### GET /api/v1/marketplace/plugins/{id}

插件详情。

- **认证**：需 `plugin:read` 权限
- **响应**：`200 OK`，返回 `Plugin`
- 不存在：`404`，`{"error": "plugin not found"}`

### DELETE /api/v1/marketplace/plugins/{id}

删除插件。

- **认证**：需 `plugin:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/marketplace/plugins/{id}/install

安装插件。`downloadURL` 非空时真实下载（SSRF 校验拒绝私网地址）→ SHA-256 校验
（`checksum` 非空时）→ 保存到 `data/plugins/<id>/plugin.bin`；已安装时幂等直接返回。

- **认证**：需 `plugin:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回 `installed=true, enabled=true` 的 `Plugin`
- 下载/校验失败：`500`，`{"error": "plugin download/verify failed: ..."}`
- 不存在：`404`

### POST /api/v1/marketplace/plugins/{id}/uninstall

卸载插件（删除 `data/plugins/<id>/` 目录，`installed=false, enabled=false`）。

- **认证**：需 `plugin:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回更新后的 `Plugin`
- 不存在：`404`

### POST /api/v1/marketplace/plugins/{id}/enable

启用插件。

- **认证**：需 `plugin:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回 `enabled=true` 的 `Plugin`
- 不存在：`404`

### POST /api/v1/marketplace/plugins/{id}/disable

禁用插件。

- **认证**：需 `plugin:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回 `enabled=false` 的 `Plugin`
- 不存在：`404`

### GET /api/v1/platform/config

查询平台配置。优先读 store（tenant=`default`，key=`platform/config`），
未设置时回退出厂默认值。

- **认证**：需 `platform:read` 权限
- **响应**：`200 OK`

```json
{
  "version": "0.6.0",
  "buildTime": "2026-08-17",
  "goVersion": "go1.22",
  "defaultTenant": "default",
  "maxTenants": 100,
  "enableMarketplace": true,
  "enableBilling": true,
  "updatedAt": "2026-08-17T09:00:00Z"
}
```

### PUT /api/v1/platform/config

更新平台配置（真实持久化：序列化为 JSON 写入 ConfigStore，`updatedAt` 由服务端覆盖）。

- **认证**：需 `platform:write` 权限
- **请求体**：同上 `PlatformConfig`
- **响应**：`200 OK`，返回实际保存的配置
- 落库失败：`500`

### GET /api/v1/platform/health

平台健康检查（组件级状态视图）。

- **认证**：需 `platform:read` 权限
- **响应**：`200 OK`

```json
{
  "status": "ok",
  "components": {"store": "ok", "agent": "ok", "task": "ok", "alert": "ok", "billing": "ok"},
  "timestamp": "2026-08-17T09:00:00Z"
}
```

### GET /api/v1/platform/metrics

平台指标汇总（各域资源计数）。

- **认证**：需 `platform:read` 权限
- **响应**：`200 OK`

```json
{
  "tenants": 5,
  "devices": 120,
  "tasks": 3,
  "alerts": 2,
  "apiKeys": 8,
  "plugins": 10,
  "subscriptions": 5,
  "invoices": 12
}
```

---

## 计费 API

Phase 6 计费：订阅计划（平台级）+ 订阅（按租户隔离）+ 账单 + 资源用量。
金额单位均为分（int，避免浮点精度问题）。

### GET /api/v1/billing/plans

列出全部订阅计划。

- **认证**：需 `billing:read` 权限
- **响应**：`200 OK`

```json
{
  "plans": [
    {
      "id": "plan-001",
      "name": "专业版",
      "price": 29900,
      "interval": "monthly",
      "features": ["无限设备", "工单系统"],
      "resourceLimits": {"maxDevices": 500, "maxTasks": 0, "maxActiveTasks": 0, "maxAlerts": 200, "maxAgents": 0, "maxWebhooks": 20, "maxAPIKeys": 10},
      "createdAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/billing/plans

创建订阅计划。

- **认证**：需 `billing:write` 权限
- **请求体**：

```json
{
  "name": "专业版",
  "price": 29900,
  "interval": "monthly",
  "features": ["无限设备", "工单系统"],
  "resourceLimits": {"maxDevices": 500}
}
```

- `name`：必填；`interval` 缺省 `monthly`（取值 `monthly` | `yearly`）
- **响应**：`201 Created`，返回完整 `SubscriptionPlan`

### GET /api/v1/billing/plans/{id}

计划详情。

- **认证**：需 `billing:read` 权限
- **响应**：`200 OK`，返回 `SubscriptionPlan`
- 不存在：`404`，`{"error": "plan not found"}`

### PUT /api/v1/billing/plans/{id}

更新计划（请求体为完整 `SubscriptionPlan`，`id` 取路径参数）。

- **认证**：需 `billing:write` 权限
- **响应**：`200 OK`，返回更新后的计划
- 不存在：`404`

### DELETE /api/v1/billing/plans/{id}

删除计划。

- **认证**：需 `billing:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### GET /api/v1/billing/subscriptions

列出当前租户的订阅（按 `X-Tenant-ID` 隔离）。

- **认证**：需 `billing:read` 权限
- **响应**：`200 OK`

```json
{
  "subscriptions": [
    {
      "id": "sub-001",
      "tenantID": "t1",
      "planID": "plan-001",
      "status": "active",
      "startedAt": "2026-08-17T09:00:00Z",
      "expiresAt": "2026-09-17T09:00:00Z",
      "createdAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/billing/subscriptions

为当前租户创建订阅。

- **认证**：需 `billing:write` 权限
- **请求体**：

```json
{
  "planID": "plan-001",
  "expiresAt": "2026-09-17T09:00:00Z"
}
```

- `planID`：必填；`tenantID` 由请求上下文注入；`status` 缺省 `active`
- **响应**：`201 Created`，返回完整 `Subscription`

### GET /api/v1/billing/subscriptions/{id}

订阅详情。

- **认证**：需 `billing:read` 权限
- **响应**：`200 OK`，返回 `Subscription`
- 不存在：`404`，`{"error": "subscription not found"}`

### PUT /api/v1/billing/subscriptions/{id}

更新订阅（`id` 取路径参数）。

- **认证**：需 `billing:write` 权限
- **请求体**：完整 `Subscription`
- **响应**：`200 OK`，返回更新后的订阅
- 不存在：`404`

### DELETE /api/v1/billing/subscriptions/{id}

删除订阅。

- **认证**：需 `billing:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### GET /api/v1/billing/invoices

列出当前租户的账单（按创建时间降序）。

- **认证**：需 `billing:read` 权限
- **响应**：`200 OK`

```json
{
  "invoices": [
    {
      "id": "inv-001",
      "tenantID": "t1",
      "subscriptionID": "sub-001",
      "amount": 29900,
      "periodStart": "2026-08-01T00:00:00Z",
      "periodEnd": "2026-08-31T00:00:00Z",
      "status": "paid",
      "items": [{"name": "专业版月费", "quantity": 1, "unitPrice": 29900, "amount": 29900}],
      "createdAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### GET /api/v1/billing/invoices/{id}

账单详情。

- **认证**：需 `billing:read` 权限
- **响应**：`200 OK`，返回 `Invoice`
- 不存在：`404`，`{"error": "invoice not found"}`

### GET /api/v1/billing/usage

当前租户资源用量统计（实时计算）。

- **认证**：需 `billing:read` 权限
- **响应**：`200 OK`

```json
{
  "tenantID": "t1",
  "deviceCount": 12,
  "taskCount": 34,
  "alertCount": 3,
  "metricsCount": 120,
  "calculatedAt": "2026-08-17T09:00:00Z"
}
```

- 计算失败：`500`，`{"error": "failed to calculate usage"}`

---

## 成本控制 API

AI Token 用量与预算：预算（日/月窗口，按租户时区切分）+ 越限告警 + 成本报表 + 模型路由。
八条端点由 `internal/cost/handler.go` 的 `RegisterCostRoutes` 注册，权限点为 `cost:read`（六条读）
与 `cost:write`（两条写：改预算、改路由规则）。`cost` 组在 operator 的只读集里，因此 operator 只到
`cost:read`；`cost:write` 按最小权限留给 admin（是否下放属产品语义，未决）。

**四条容易被误判的口径**：

- **额度是进程内计数**：控制面重启即归零；多副本部署时每个副本各自计数，有效额度 ≈ 单副本额度 × 副本数。
  跨重启/跨副本的持久化硬限**未实现**。执法发生在 AI 网关的补全入口（`internal/ai/gateway`）：入口判定越限
  即拒（明确报错，不静默降级），出口按租户计量，语义缓存命中**不重复计量**。
- **租户作用域以已验签上下文为准**：`tenantId`（查询串或请求体）仅在**未启用鉴权**时才生效；启用鉴权后改
  参数既读不到、也改不动别家的额度与报表。
- **窗口按租户自己的时区切**：日/月窗口按该租户 `timezone`（IANA 名，出厂 `UTC`）的自然日/自然月零点切，
  不按服务器时区——否则异地租户每月会凭空损失数小时额度。
- **改额度不清用量**：已发生的消耗是事实，提额不会顺带抹掉历史（否则可反复清零套利）。

### GET /api/v1/cost/budget

读当前租户的预算与窗口用量。

- **认证**：需 `cost:read` 权限
- **查询参数**：`tenantId`（可选，仅在未启用鉴权时生效）
- **响应**：`200 OK`

```json
{
  "tenantId": "t-a",
  "dailyLimit": 100000,
  "monthlyLimit": 1000000,
  "usedToday": 1200,
  "usedMonth": 34000,
  "alertThreshold": 0.8,
  "lastReset": "2026-11-05T00:00:00+08:00",
  "timezone": "Asia/Shanghai"
}
```

- **未登记的租户不返回 404**：返回出厂默认额度（日 `100000` / 月 `1000000` / 阈值 `0.8` / `UTC`），
  用量从 0 起算。同一次消耗首次落到某租户时也会按这套默认值建档，不是无限额。
- 读侧同样做窗口归一：跨过零点/月初后立刻读到追平后的用量，不必等下一次写入才「追平」。

### POST /api/v1/cost/budget

设置额度、告警阈值与窗口时区。

- **认证**：需 `cost:write` 权限
- **请求体**：`tenantId`（口径同上）、`daily`、`monthly`、`threshold`（0-1 小数，`0.8` = 80%）、
  `timezone`（IANA 名；空串归一为 `UTC`）
- **`daily` / `monthly` 传 0 = 不设该窗口上限**（既不拦截也不告警，不是「额度为 0」）
- **响应**：`200 OK` `{"status": "updated"}`
- **`timezone` 非法时在改额度之前就被拒绝**（`400`），不会出现「额度已改、窗口仍按旧时区切」的半应用。

### GET /api/v1/cost/alerts

本租户的越限告警历史。

- **认证**：需 `cost:read` 权限
- **响应**：`200 OK`

```json
{
  "alerts": [
    {"tenantId": "t-a", "type": "daily", "threshold": 0.8, "used": 81200, "limit": 100000, "timestamp": "2026-11-05T09:12:03Z"}
  ],
  "count": 1
}
```

- `type` 为 `daily` 或 `monthly`，两个窗口各自独立判定（日额度先触发不会吞掉月度告警）。
- 同一窗口内同一「类型:阈值」**只记一次**，不会每次写入都追加同样一条；窗口切换后重新计。

### GET /api/v1/cost/report

本租户的成本报表。

- **认证**：需 `cost:read` 权限
- **查询参数**：`since`（RFC3339；**非法即 `400`**，不会静默忽略过滤条件让调用方误读成全量）、
  `format`（`markdown` 时直接回 `text/markdown` 正文）
- **响应**：`200 OK`

```json
{
  "totalCost": 1.2345,
  "totalInputTokens": 120000,
  "totalOutputTokens": 48000,
  "byProvider": {"openai": 1.1},
  "byModel": {"gpt-4o-mini": 1.1},
  "byTenant": {"t-a": 1.2345},
  "byTaskType": {"classify": 0.3},
  "recordCount": 42
}
```

- 报表按租户聚合，`byTenant` 在单租户查询里通常只有一项；跨租户汇总需平台级入口，不属于本端点。

### GET /api/v1/cost/routes

列出模型路由规则。

- **认证**：需 `cost:read` 权限
- **响应**：`200 OK`

```json
{
  "rules": [
    {"taskType": "classify", "tier": "small", "provider": "openai", "model": "gpt-4o-mini", "maxTokens": 2048}
  ]
}
```

- `tier` 取 `small` / `medium` / `large`；`taskType` 常见 `classify` / `extract` / `reason` / `chat` / `code`。
- 规则是**全局**的（不分租户），因此读它也要显式权限，不能匿名。

### POST /api/v1/cost/routes

替换模型路由规则。

- **认证**：需 `cost:write` 权限
- **请求体**：`{"rules": [...]}`——**全量替换**，不是增量合并；漏传的条目会直接消失。
- **响应**：`200 OK` `{"status": "updated"}`

### POST /api/v1/cost/route

查询「某个任务类型会走哪个模型」，不改任何状态。

- **认证**：需 `cost:read` 权限
- **请求体**：`{"taskType": "classify"}`
- **响应**：`200 OK`，返回命中的规则。
- **未知 `taskType` 不回 `null`，而是回落默认规则**：
  `{"taskType": <所询>, "tier": "medium", "provider": "openai", "model": "gpt-4o-mini", "maxTokens": 2048}`。
  调用方若要区分「命中规则」与「回落默认」，需自行与 `GET /api/v1/cost/routes` 比对。

### POST /api/v1/cost/report/generate

把调用方给的段落渲染成 markdown 报表。

- **认证**：需 `cost:read` 权限
- **请求体**：`title`（空则用 `OpsMesh Report`）、`sections`（每项含 `title` / `content`，可选 `table`
  二维字符串数组与 `footer`）、`format`
- **响应**：`format` 为空或 `markdown` → `200 OK` + `Content-Type: text/markdown`（正文即报表）；
  其他 `format` → `200 OK` `{"markdown": "..."}`
- **本端点不查任何用量数据**（纯渲染调用方给的内容）。要带真实成本数字的 markdown，用
  `GET /api/v1/cost/report?format=markdown`。

## 网关 API

Phase 5 API 网关：路由规则 CRUD + 启停 + 统计 + `/gw/` 数据面反向代理。
路由规则保存在内存（`Server.gateway`，按租户隔离），**不持久化**——控制面重启后重置；
统计为进程级计数器，多副本各自统计未做跨副本聚合。

### GET /api/v1/gateway/routes

列出当前租户的路由规则。

- **认证**：需 `gateway:read` 权限
- **响应**：`200 OK`

```json
{
  "routes": [
    {
      "id": "gw-route-3f2a1b8c9d0e1f2a",
      "tenantID": "t1",
      "name": "device-api",
      "pathPrefix": "/api/v1/devices",
      "targetBackend": "http://backend:8080",
      "methods": ["GET", "POST"],
      "rateLimitPerSec": 100,
      "enabled": true,
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/gateway/routes

创建路由规则。

- **认证**：需 `gateway:write` 权限
- **请求体**：

```json
{
  "name": "device-api",
  "pathPrefix": "/api/v1/devices",
  "targetBackend": "http://backend:8080",
  "methods": ["GET", "POST"],
  "rateLimitPerSec": 100,
  "enabled": true
}
```

- `name`、`pathPrefix`、`targetBackend`：必填
- `targetBackend`：格式 `scheme://host:port`，scheme ∈ {`http`, `https`, `grpc`}
- `methods`：空数组表示允许全部方法
- `rateLimitPerSec`：0 表示不限流
- **响应**：`201 Created`，返回完整 `RouteRule`（`id` 自动生成 `gw-route-<16hex>`）

### GET /api/v1/gateway/routes/{id}

路由规则详情。

- **认证**：需 `gateway:read` 权限
- **响应**：`200 OK`，返回 `RouteRule`
- 不存在：`404`，`{"error": "route not found"}`

### PUT /api/v1/gateway/routes/{id}

更新路由规则（`id` / `tenantID` / `createdAt` 保留原值，`updatedAt` 服务端覆盖）。

- **认证**：需 `gateway:write` 权限
- **请求体**：完整 `RouteRule`（同创建接口）
- **响应**：`200 OK`，返回更新后的 `RouteRule`
- 不存在：`404`

### DELETE /api/v1/gateway/routes/{id}

删除路由规则。

- **认证**：需 `gateway:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/gateway/routes/{id}/enable

启用路由。

- **认证**：需 `gateway:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回 `enabled=true` 的 `RouteRule`
- 不存在：`404`

### POST /api/v1/gateway/routes/{id}/disable

禁用路由。

- **认证**：需 `gateway:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回 `enabled=false` 的 `RouteRule`
- 不存在：`404`

### GET /api/v1/gateway/stats

网关统计（进程级聚合）。

- **认证**：需 `gateway:read` 权限
- **响应**：`200 OK`

```json
{
  "totalRequests": 1024,
  "totalErrors": 3,
  "avgLatencyMs": 12.5,
  "activeRoutes": 2
}
```

- `activeRoutes` 为当前租户的 enabled 路由数；`totalRequests` / `totalErrors` / `avgLatencyMs` 为全进程统计

### /gw/（数据面反向代理）

网关最小数据面：挂载 `/gw/` 前缀（任意方法），剥前缀后按 PathPrefix + Methods 匹配
全部租户的 enabled 路由（跨租户，最小数据面不做租户鉴权），用 `httputil.ReverseProxy`
反向代理转发到 `targetBackend`。

- **匹配**：`GET/POST/PUT/DELETE http://<controlplane>:8080/gw/api/v1/devices` →
  剥 `/gw` 后以 `/api/v1/devices` 匹配路由规则，命中后转发到后端（后端按 PathPrefix 语义接收原始路径）
- **转发**：仅支持 `http` / `https` 后端；`grpc://` 及非法 scheme 返回 `502`
- **限流**：`rateLimitPerSec > 0` 时按路由令牌桶限流，超出返回 `429`
- **错误码**：
  - 无命中路由：`404`，`{"error": "no gateway route matches <path>"}`
  - 路由限流超出：`429`，`{"error": "rate limit exceeded for route <id>"}`
  - 后端不支持：`502`，`{"error": "unsupported targetBackend: ..."}`
- **统计**：每次请求计入 `totalRequests`；404 / 429 / >=500 计入 `totalErrors`；平均延迟增量更新

---

## 备份与灾备 API

Phase 3 灾备恢复（真实备份/恢复，非模拟）。归档内容与 CLI 同源：导出 store 领域数据
JSON 快照 + metadata.json 打包为 `tar.gz` 写入 `data/backups/`（Server.backupDir）。
创建为异步归档（落库 `creating` 后后台 goroutine 执行，完成后更新 `completed` + 真实
`Size`/`Path`，失败置 `failed`）。

### POST /api/v1/backup/create

创建备份（异步归档）。

- **认证**：需 `backup:write` 权限
- **请求体**：

```json
{"type": "full"}
```

- `type`：必填，`full` | `config` | `devices` | `tasks`
- **响应**：`201 Created`（status 为 `creating`，归档在后台完成后变为 `completed`）

```json
{
  "id": "bk-001",
  "tenantID": "t1",
  "type": "full",
  "status": "creating",
  "size": 0,
  "path": "",
  "createdAt": "2026-08-17T09:00:00Z"
}
```

### GET /api/v1/backup/list

列出当前租户的备份记录。

- **认证**：需 `backup:read` 权限
- **响应**：`200 OK`

```json
{
  "backups": [
    {"id": "bk-001", "tenantID": "t1", "type": "full", "status": "completed", "size": 20480, "path": "data/backups/backup-20260817-090000-bk-001.tar.gz", "createdAt": "2026-08-17T09:00:00Z"}
  ]
}
```

### POST /api/v1/backup/restore

恢复备份（真实恢复：读归档 `snapshot.json` 按字段写回 store 接口，返回各类恢复计数）。

- **认证**：需 `backup:write` 权限
- **请求体**：`{"id": "bk-001"}`
- `id`：必填
- **响应**：`200 OK`

```json
{
  "status": "restored",
  "backup": {"id": "bk-001", "status": "completed", "path": "data/backups/..."},
  "restored": {"configs": 12, "devices": 8, "agents": 8, "tasks": 3, "alertRules": 2, "templates": 1, "automationRules": 1},
  "completedAt": "2026-08-17T09:05:00Z"
}
```

- 备份记录不存在：`404`，`{"error": "backup not found"}`
- 归档路径为空 / 归档文件缺失：`404`（`"backup archive missing (path empty)"` / `"backup archive file not found: ..."`）
- 归档解析失败：`500`

### DELETE /api/v1/backup/{id}

删除备份记录。

- **认证**：需 `backup:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`，`{"error": "backup not found"}`

---

## 合规 API

Phase 3 安全合规：预置 CIS Benchmark 基线规则（12 条，只读）+ 扫描聚合 + 报告查询。
引擎本身不执行 `CheckScript`（避免控制面直接 shell），实际执行由 agent 侧任务下发完成，
控制面聚合结果生成 `ComplianceReport` 落库。

### GET /api/v1/compliance/rules

列出全部预置合规规则。

- **认证**：需 `compliance:read` 权限
- **响应**：`200 OK`

```json
{
  "rules": [
    {
      "id": "cis-ssh-01",
      "name": "SSH 禁用 root 登录",
      "category": "cis",
      "severity": "high",
      "description": "PermitRootLogin 应为 no，禁止 root 直接 SSH 登录",
      "checkScript": "grep -qE \"^PermitRootLogin\\s+no\" /etc/ssh/sshd_config",
      "remediation": "编辑 /etc/ssh/sshd_config 设置 PermitRootLogin no 并重启 sshd"
    }
  ]
}
```

- `category`：`cis` | `pci_dss` | `hipaa` | `custom`；`severity`：`high` | `medium` | `low`

### GET /api/v1/compliance/rules/{id}

规则详情。

- **认证**：需 `compliance:read` 权限
- **响应**：`200 OK`，返回单条 `ComplianceRule`
- 不存在：`404`，`{"error": "rule not found"}`

### POST /api/v1/compliance/scan

提交设备合规检查结果（agent 上报格式），聚合生成报告落库。

- **认证**：需 `compliance:write` 权限
- **请求体**：

```json
{
  "deviceID": "d-001",
  "results": [
    {"ruleId": "cis-ssh-01", "passed": true, "output": "ok", "checkedAt": "2026-08-17T09:00:00Z"}
  ]
}
```

- `deviceID`：必填
- `results`：可空——为空时用引擎规则生成全 failed 占位结果（`output: "not checked"`，供测试/演示）
- 评分规则：`passed 数 / 总规则数 * 100` 向下取整
- **响应**：`201 Created`

```json
{
  "id": "rpt-001",
  "tenantID": "t1",
  "deviceID": "d-001",
  "results": [{"ruleId": "cis-ssh-01", "passed": true, "output": "ok", "checkedAt": "2026-08-17T09:00:00Z"}],
  "score": 100,
  "createdAt": "2026-08-17T09:00:00Z"
}
```

### GET /api/v1/compliance/reports

列出当前租户的合规报告。

- **认证**：需 `compliance:read` 权限
- **响应**：`200 OK`，`{"reports": [...]}`（元素同上扫描响应）

### GET /api/v1/compliance/reports/{id}

报告详情。

- **认证**：需 `compliance:read` 权限
- **响应**：`200 OK`，返回 `ComplianceReport`
- 不存在：`404`，`{"error": "report not found"}`

---

## HA API

Phase 3 控制面高可用管理。基于现有 LeaderStore（leader_lease 表续租）查询 leader 状态。
MVP 限制：非 leader 实例无法得知 leader 详情（返回占位 `unknown`）；实例列表仅含当前实例
（多副本需经 leader_lease 表查询全部活跃实例）。

### GET /api/v1/ha/status

获取 HA 状态（leader / 当前实例 / 实例列表 / 副本数）。

- **认证**：需 `ha:read` 权限
- **响应**：`200 OK`

```json
{
  "leader": {"instanceId": "host-1", "hostname": "host-1", "httpPort": 8080, "grpcPort": 9090, "role": "leader", "isLeader": true},
  "current": {"instanceId": "host-1", "hostname": "host-1", "httpPort": 8080, "grpcPort": 9090, "role": "leader", "isLeader": true},
  "instances": [{"instanceId": "host-1", "role": "leader", "isLeader": true}],
  "replicas": 3,
  "generatedAt": "2026-08-17T09:00:00Z"
}
```

- `replicas` 来自 `--replicas` 配置（内存 store 不支持多副本）
- 非 leader 实例查询时 `leader` 为占位：`{"instanceId": "unknown", "hostname": "unknown", "role": "leader", "isLeader": true}`

### GET /api/v1/ha/instances

列出控制面实例（MVP 仅返回当前实例）。

- **认证**：需 `ha:read` 权限
- **响应**：`200 OK`

```json
{
  "instances": [{"instanceId": "host-1", "hostname": "host-1", "httpPort": 8080, "grpcPort": 9090, "role": "leader", "isLeader": true}],
  "count": 1
}
```

### GET /api/v1/ha/health

实例健康检查（当前实例状态 + leader 状态，供负载均衡/监控探针使用）。

- **响应**：`200 OK`

```json
{
  "status": "healthy",
  "instance": {"instanceId": "host-1", "role": "leader", "isLeader": true},
  "timestamp": "2026-08-17T09:00:00Z"
}
```

### POST /api/v1/ha/failover

手动切换 leader —— **当前返回 `501 Not Implemented`**。

选主由 `leader_lease` 表续租驱动（权威源 task-svc），"强制作废当前 leader 租约"的
跨实例操作尚未接线。原实现曾返回 `200 {"status":"accepted"}` 但**不做任何切换**，
属假成功（审计整改批次 1 已改为显式 501，避免运维误以为已触发切主）。

- **认证**：需 `ha:write` 权限
- **请求体**：无
- **响应**：`501 Not Implemented`

```json
{
  "code": "ERR_NOT_IMPLEMENTED",
  "error": "手动 leader 切换尚未接线：选主由 leader_lease 续租驱动（权威源 task-svc）",
  "current": {"instanceId": "host-1", "role": "leader", "isLeader": true},
  "alternative": "摘除当前 leader 实例（滚动重启/缩容）后，租约过期将自动触发重新选主"
}
```

> **可执行的替代路径**：摘除当前 leader 实例（滚动重启 / 缩容），租约过期后自动重新选主。
> "一键强制切主"属未接线能力，实现见 `internal/controlplane/ha.go` 的 `handleHAFailover`。

---

## 未接线能力（显式 501 清单）

控制面有一批能力是**刻意未接线**的：不是 bug，而是"尚未实现 / 本后端不支持 / 本模式无此语义"。
统一口径是**显式 `501 Not Implemented`**，并尽可能在响应体里给 `alternative`（可执行的替代路径）。
目的是消除**假成功**：早期多处回 `200` 却不干活（`ha/failover` 回 `accepted`、任务 `retry`
只取消不重建、代理模式 `dead-letter` 清除回 200），运维会据此误判。

> 本清单由 `internal/gates/not_implemented_doc_gate_test.go` 钉住：清单里每条路由必须在场，
> 且对应实现仍返回 501 —— 任一侧漂移即判红。

| 端点 | 触发条件 | 说明 / 替代路径 |
|---|---|---|
| `POST /api/v1/ha/failover` | 恒 501 | 选主由 `leader_lease` 续租驱动（权威源 task-svc）；**摘除当前 leader 实例**（滚动重启 / 缩容），租约过期自动重选 |
| `GET /api/v1/audit/verify` | 存储后端不支持链式校验 | 内存态 / 未迁移库（`supported=false`）；SQL 后端可用 |
| `POST /api/v1/tasks/{id}/retry` | 恒 501（代理模式） | 需按原任务参数重建（含 `claim_epoch` / 审批语义）；当前只有死信队列的 retry 语义 |
| `DELETE /api/v1/tasks/{id}/dead-letter` | 代理模式 | task-svc 无 purge 接口，`CancelTask` 不等于清除死信；走本地 controlplane |
| `POST /api/v1/deploys/{id}/auto-advance` | 处理器未启用自动推进 | `auto-advance not enabled on this handler` |
| `GET` / `POST /api/v1/deploys/federation` | 联邦未启用 | `federation not enabled` |
| `POST /api/v1/logs` | ES / Loki 后端（按设计只读） | 日志须由 filebeat / promtail / fluent-bit 直推；或把 `log-backend` 配成 `memory` / `sql` |
| `POST /api/v1/ai/agent/execute` | 运行中调用了未接线工具 | 响应带 `notWired`（工具名）与原 `result`；**业务数据不可信**，前端已置灰 |

### AI Agent API（`/api/v1/ai/agent/*`）

这六个端点此前在本文件里**没有条目**（2026-11-16 补）：

| 端点 | 权限 | 说明 |
|---|---|---|
| `POST /execute` | `ai:write` | 执行 Agent 推理；命中未接线工具 ⇒ **501** + `notWired` + 原 `result`（推理过程仍可看，业务数据不再冒充事实） |
| `POST /classify` | `ai:read` | 意图分类（只回标签文本，不改状态，但会打 LLM 故不能匿名） |
| `POST /decompose` | `ai:read` | 任务分解为子任务计划文本 |
| `GET /memory` | `ai:read` | 取会话记忆（一律按**已验签租户**作用域，`sessionId` 由客户端自报） |
| `DELETE /memory?sessionId=` | `ai:write` | 清空会话记忆（破坏性动作；后端只注册 GET / DELETE 两条） |
| `GET /tools` | `ai:read` | 工具清单；未接线的工具带 `implemented:false` + `notImplementedReason`（前端置灰判据） |

---

## 工单与 SLO API

Phase 1 服务台：工单管理 + SLO 管理，均按租户隔离（`X-Tenant-ID` 必填）。

### GET /api/v1/tickets

列出工单（支持过滤参数）。

- **认证**：需 `ticket:read` 权限
- **查询参数**：`status`（open/in_progress/resolved/closed）、`priority`（low/medium/high/urgent）、
  `category`（incident/change/request/problem）、`assigneeID`（空串表示不过滤）
- **响应**：`200 OK`

```json
{
  "tickets": [
    {
      "id": "tk-001",
      "tenantID": "t1",
      "title": "CPU 告警处理",
      "description": "host-1 CPU 持续 90%+",
      "status": "open",
      "priority": "high",
      "category": "incident",
      "assigneeID": "u-002",
      "creatorID": "u-001",
      "relatedDevice": "d-001",
      "relatedTask": "",
      "tags": ["cpu"],
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/tickets

创建工单。

- **认证**：需 `ticket:write` 权限
- **请求体**：

```json
{
  "title": "CPU 告警处理",
  "description": "host-1 CPU 持续 90%+",
  "priority": "high",
  "category": "incident",
  "assigneeID": "u-002",
  "relatedDevice": "d-001",
  "relatedTask": "",
  "tags": ["cpu"]
}
```

- `title`：必填；`creatorID` 缺省填充为当前调用者（防伪造创建人）
- **响应**：`201 Created`，返回完整 `Ticket`

### GET /api/v1/tickets/{id}

工单详情。

- **认证**：需 `ticket:read` 权限
- **响应**：`200 OK`，返回 `Ticket`
- 不存在：`404`，`{"error": "ticket not found"}`

### PUT /api/v1/tickets/{id}

更新工单（含 `status` 字段，可推进 open → in_progress → resolved）。

- **认证**：需 `ticket:write` 权限
- **请求体**：同创建接口附加 `status` 字段
- **响应**：`200 OK`，返回更新后的 `Ticket`
- 不存在：`404`

### POST /api/v1/tickets/{id}/close

关闭工单（置 `closed`）。

- **认证**：需 `ticket:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回关闭后的 `Ticket`
- 不存在：`404`

### GET /api/v1/slos

列出 SLO。

- **认证**：需 `slo:read` 权限
- **响应**：`200 OK`

```json
{
  "slos": [
    {
      "id": "slo-001",
      "tenantID": "t1",
      "name": "api CPU 水位",
      "description": "核心 API 宿主 CPU 使用率不超过 0.8",
      "serviceName": "api-gateway",
      "target": 99.9,
      "window": "30d",
      "slis": [{"name": "cpu-low", "metric": "cpu_usage", "target": 0.8, "operator": "<"}],
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/slos

创建 SLO。

- **认证**：需 `slo:write` 权限
- **请求体**：

```json
{
  "name": "api CPU 水位",
  "description": "核心 API 宿主 CPU 使用率不超过 0.8",
  "serviceName": "api-gateway",
  "target": 99.9,
  "window": "30d",
  "slis": [{"name": "cpu-low", "metric": "cpu_usage", "target": 0.8, "operator": "<"}]
}
```

- `name`：必填；`target` 如 99.9 表示 99.9%；`window` 如 `30d` / `7d`
- **响应**：`201 Created`，返回完整 `SLO`
- SLI 引用了无真实数据来源的指标：`400`，
  `{"error": "unsupported SLI metric(s): up（受支持：…）"}`

#### SLI 指标支持集（重要）

`slis[].metric` 只能是**存储里有取值路径**的指标，权威清单见
`internal/store/model/slo_eval.go`（`SupportedSLIMetrics()`）：

| metric（含别名） | 含义 | 内存后端 | SQL 后端 |
|---|---|---|---|
| `cpu_usage` / `cpu` | CPU 使用率（0–1） | ✅ | ✅ |
| `memory_usage` / `mem_usage` / `memory` | 内存使用率（0–1） | ✅ | ✅ |
| `temperature` / `temp` | 设备温度 | ✅ | ✅ |
| `uptime` | 设备在线时长 | ❌（无聚合来源 ⇒ `nodata`） | ✅ |

- 清单外的写法（如早期文档示例里的 `up`、或 `latency`）在**创建/更新时即被 400 拒绝**。
  此前它们会被 201 静默接受，然后状态永远算不出来——"配置成功、结果造假"比直接报错危险得多。
- ⚠️ **数据面现状**：`network_metrics` 在出厂部署里**没有采集方**（控制面与 agent 都无写入路径，
  仅存储层的 `StoreNetworkMetrics` 可供内部/测试调用）。因此真实栈里 SLI 状态通常恒为 `nodata`，
  直到接入采集链路为止。这是能力边界而非隐藏缺陷：宁可对客户显示"没有数据"，
  也不给一份算出来是 99.5、状态恒为 `met` 的假达标报告。

### GET /api/v1/slos/{id}

SLO 详情。

- **认证**：需 `slo:read` 权限
- **响应**：`200 OK`，返回 `SLO`
- 不存在：`404`，`{"error": "slo not found"}`

### PUT /api/v1/slos/{id}

更新 SLO。

- **认证**：需 `slo:write` 权限
- **请求体**：同创建接口
- **响应**：`200 OK`，返回更新后的 `SLO`
- 不存在：`404`

### DELETE /api/v1/slos/{id}

删除 SLO。

- **认证**：需 `slo:delete` 权限（注意与其他端点不同，删除单独使用 `slo:delete`）
- **响应**：`204 No Content`（无响应体）
- 不存在：`404`

### GET /api/v1/slos/{id}/status

获取 SLO 各 SLI 当前状态。

- **认证**：需 `slo:read` 权限
- **响应**：`200 OK`

```json
{
  "statuses": [
    {"sliName": "cpu-low", "currentValue": 0.62, "targetValue": 0.8, "status": "met", "lastEvaluated": "2026-08-17T09:00:00Z"},
    {"sliName": "mem", "currentValue": -1, "targetValue": 0.9, "status": "nodata", "lastEvaluated": "2026-08-17T09:00:00Z"}
  ]
}
```

- `status`：`met` | `breached` | `nodata`
- `currentValue` 为该租户最近 5 分钟窗口的**真实均值**；`-1` 是"没有可观测样本"的哨兵值，
  不是测出来的 0。判定方向由 `operator` 决定（如 CPU 这类越低越好，`< 0.8` 达标即 `met`）。
- 早期实现在内存后端把 `currentValue` 硬编码为 `99.5`、`status` 恒为 `met`
  （注释自认"MVP 模拟值"）——那份"永远达标"的报告不再存在，2026-10-04 起改为真实聚合。
- SLO 不存在：`404`，`{"error": "slo not found"}`

---

## 流量治理 API

Phase 2 微服务治理：流量策略 CRUD + 启停（canary / timeout / retry / circuit_breaker / mirror），
按租户隔离。

### GET /api/v1/traffic/policies

列出流量策略。

- **认证**：需 `traffic:read` 权限
- **响应**：`200 OK`

```json
{
  "policies": [
    {
      "id": "tp-001",
      "tenantID": "t1",
      "name": "api-canary",
      "serviceName": "api-gateway",
      "type": "canary",
      "canaryWeights": {"v1": 90, "v2": 10},
      "mirrorPercent": 0,
      "timeout": "",
      "retries": 0,
      "retryTimeout": "",
      "maxConns": 0,
      "maxRequests": 0,
      "status": "active",
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/traffic/policies

创建流量策略。

- **认证**：需 `traffic:write` 权限
- **请求体**：`TrafficPolicy`（`name` 必填）

```json
{
  "name": "api-canary",
  "serviceName": "api-gateway",
  "type": "canary",
  "canaryWeights": {"v1": 90, "v2": 10}
}
```

- `type`：`canary` | `timeout` | `retry` | `circuit_breaker` | `mirror`
- **响应**：`201 Created`，返回完整 `TrafficPolicy`

### GET /api/v1/traffic/policies/{id}

策略详情。

- **认证**：需 `traffic:read` 权限
- **响应**：`200 OK`，返回 `TrafficPolicy`
- 不存在：`404`，`{"error": "policy not found"}`

### PUT /api/v1/traffic/policies/{id}

更新策略（`id` 取路径参数）。

- **认证**：需 `traffic:write` 权限
- **请求体**：完整 `TrafficPolicy`
- **响应**：`200 OK`，返回更新后的策略
- 不存在：`404`

### DELETE /api/v1/traffic/policies/{id}

删除策略。

- **认证**：需 `traffic:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/traffic/policies/{id}/enable

启用策略（`status` → `active`）。

- **认证**：需 `traffic:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回更新后的策略
- 不存在：`404`

### POST /api/v1/traffic/policies/{id}/disable

禁用策略（`status` → `inactive`）。

- **认证**：需 `traffic:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回更新后的策略
- 不存在：`404`

---

## 流水线与 ArgoCD API

Phase 2 CI/CD：流水线模板 CRUD + 触发运行 + 运行记录查询；ArgoCD 应用 CRUD + 同步。

### GET /api/v1/pipeline/templates

列出流水线模板。

- **认证**：需 `pipeline:read` 权限
- **响应**：`200 OK`

```json
{
  "templates": [
    {
      "id": "tpl-001",
      "tenantID": "t1",
      "name": "build-and-deploy",
      "description": "构建并部署",
      "type": "tekton",
      "yaml": "steps:\n  - name: build\n    command: make build",
      "agentID": "a-001",
      "parameters": [{"name": "env", "description": "目标环境", "default": "dev", "required": true}],
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/pipeline/templates

创建流水线模板。

- **认证**：需 `pipeline:write` 权限
- **请求体**：`PipelineTemplate`（`name` 必填）
- **响应**：`201 Created`，返回完整模板
- 说明：`agentID` 为执行该流水线的默认 agent，为空时 run 会推进失败（记录 `template agentID not set`）

### GET /api/v1/pipeline/templates/{id}

模板详情。

- **认证**：需 `pipeline:read` 权限
- **响应**：`200 OK`，返回 `PipelineTemplate`
- 不存在：`404`，`{"error": "template not found"}`

### PUT /api/v1/pipeline/templates/{id}

更新模板（`id` / `tenantID` / `createdAt` 保留原值；实现为 Delete + Create，保留原 ID）。

- **认证**：需 `pipeline:write` 权限
- **请求体**：完整 `PipelineTemplate`
- **响应**：`200 OK`，返回更新后的模板
- 不存在：`404`

### DELETE /api/v1/pipeline/templates/{id}

删除模板。

- **认证**：需 `pipeline:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/pipeline/templates/{id}/run

触发运行：创建 `pending` 状态的 run 记录，由后台 pipeline 执行器（10s 周期）推进为
`running` 并下发执行任务（从模板 YAML 提取首行非注释命令构造 shell task，`ParentID`
关联到 run 供状态对账）。

- **认证**：需 `pipeline:write` 权限
- **请求体**（可选，可无参数触发）：

```json
{"parameters": {"env": "prod"}}
```

- **响应**：`201 Created`

```json
{
  "id": "run-001",
  "tenantID": "t1",
  "templateID": "tpl-001",
  "templateName": "build-and-deploy",
  "status": "pending",
  "parameters": {"env": "prod"},
  "startedAt": "2026-08-17T09:00:00Z",
  "createdAt": "2026-08-17T09:00:00Z"
}
```

- 模板不存在：`404`

### GET /api/v1/pipeline/runs

列出运行记录（查询时按子任务状态对账，派生 run.Status）。

- **认证**：需 `pipeline:read` 权限
- **查询参数**：`templateID`（按模板过滤）
- **响应**：`200 OK`

```json
{
  "runs": [
    {"id": "run-001", "templateID": "tpl-001", "templateName": "build-and-deploy", "status": "succeeded", "logs": "execution task created: t-001", "createdAt": "2026-08-17T09:00:00Z"}
  ]
}
```

- `status` 对账规则：任一子任务 failed/cancelled → `failed`；全部 done → `succeeded`；否则 `running`

### GET /api/v1/pipeline/runs/{id}

运行详情（同上按子任务状态对账派生 status）。

- **认证**：需 `pipeline:read` 权限
- **响应**：`200 OK`，返回 `PipelineRun`
- 不存在：`404`，`{"error": "run not found"}`

### GET /api/v1/argocd/apps

列出 ArgoCD 应用。

- **认证**：需 `argocd:read` 权限
- **响应**：`200 OK`

```json
{
  "apps": [
    {
      "id": "app-001",
      "tenantID": "t1",
      "name": "my-app",
      "namespace": "default",
      "repoURL": "https://github.com/org/manifests",
      "path": "overlays/prod",
      "targetRevision": "main",
      "clusterURL": "https://k8s.example.com:6443",
      "syncPolicy": "manual",
      "status": "synced",
      "healthStatus": "healthy",
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/argocd/apps

创建 ArgoCD 应用。

- **认证**：需 `argocd:write` 权限
- **请求体**：`ArgoCDApp`（`name` 必填）
- **响应**：`201 Created`，返回完整 `ArgoCDApp`

### GET /api/v1/argocd/apps/{id}

应用详情。

- **认证**：需 `argocd:read` 权限
- **响应**：`200 OK`，返回 `ArgoCDApp`
- 不存在：`404`，`{"error": "app not found"}`

### PUT /api/v1/argocd/apps/{id}

更新应用（`id` 取路径参数）。

- **认证**：需 `argocd:write` 权限
- **请求体**：完整 `ArgoCDApp`
- **响应**：`200 OK`，返回更新后的应用
- 不存在：`404`

### DELETE /api/v1/argocd/apps/{id}

删除应用。

- **认证**：需 `argocd:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/argocd/apps/{id}/sync

同步应用（真实执行：调用 `argocd` CLI 执行 `app sync`，60 秒超时；
带 `namespace` / `targetRevision` 参数）。

- **认证**：需 `argocd:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回同步后的 `ArgoCDApp`（`status=synced`）
- 同步失败：`500`，`{"error": "argocd sync failed: ..."}`（应用状态置 `outofsync`）
- 应用不存在：`404`

### POST /api/v1/canary/{id}/traffic-split

设置灰度发布流量分割百分比（针对经 `POST /api/v1/tasks/canary` 创建的灰度发布）。

- **认证**：需 `task:write` 权限
- **请求体**：`{"percentage": 30}`（0-100 整数，表示灰度版本流量占比）
- **响应**：`200 OK`

```json
{
  "canaryID": "canary-1a2b3c4d5e6f",
  "percentage": 30,
  "updatedAt": "2026-08-17T09:00:00Z"
}
```

- 灰度发布不存在或跨租户：`404`，`{"error": "canary release not found"}`

### GET /api/v1/canary/{id}/metrics

获取灰度指标对比（真实指标：从 network_metrics 表查询最近 5 分钟均值）。

- **认证**：需 `task:read` 权限
- **响应**：`200 OK`

```json
{
  "canaryID": "canary-1a2b3c4d5e6f",
  "baseline": [...],
  "canary": [...],
  "percentage": 30,
  "comparedAt": "2026-08-17T09:00:00Z",
  "simulated": false
}
```

> `simulated: false` 表示返回的是真实查询指标（旧版本的模拟数据占位 `simulated:true` 已替换为真实实现）。
- 灰度发布不存在或跨租户：`404`

---

## 配置热推送 API

Phase 2 配置管理：热推送 / 灰度配置发布 / 版本历史（复用 `cmdb:read` / `cmdb:write` 权限）。

### POST /api/v1/config/hotpush

热推送配置到指定设备。先 `SetConfig` 保存配置版本，再下发 `file` 类型任务写配置文件到目标路径。

- **认证**：需 `cmdb:write` 权限
- **请求体**：

```json
{
  "agentID": "a-001",
  "key": "app/config",
  "value": "log_level=info\n",
  "path": "/etc/app/config.ini",
  "format": "text",
  "description": "应用配置"
}
```

- `agentID`、`key`、`path`：必填；`format` 缺省 `text`
- **响应**：`200 OK`

```json
{
  "configKey": "app/config",
  "configVersion": 3,
  "taskID": "t-001",
  "agentID": "a-001",
  "status": "pushed"
}
```

### POST /api/v1/config/canary

灰度配置发布：保存配置版本后向指定设备列表批量下发 `file` 类型任务。

- **认证**：需 `cmdb:write` 权限
- **请求体**：

```json
{
  "agentIDs": ["a-001", "a-002"],
  "key": "app/config",
  "value": "log_level=debug\n",
  "path": "/etc/app/config.ini",
  "format": "text",
  "percentage": 50
}
```

- `agentIDs`（非空）、`key`、`path`：必填；`percentage`：0-100
- **响应**：`200 OK`

```json
{
  "configKey": "app/config",
  "configVersion": 4,
  "percentage": 50,
  "tasks": [
    {"agentID": "a-001", "taskID": "t-001"},
    {"agentID": "a-002", "taskID": "t-002"}
  ],
  "status": "canary_pushed"
}
```

### GET /api/v1/config/versions

查询配置版本历史。

- **认证**：需 `cmdb:read` 权限
- **查询参数**：`key`（必填）
- **响应**：`200 OK`

```json
{
  "key": "app/config",
  "versions": [...]
}
```

- 缺 `key`：`400`，`{"error": "key query parameter is required"}`

---

## 自动化 API

Phase 4 自动化闭环：规则 CRUD + 启停 + 测试 + 执行历史。规则为「触发器 + 动作列表」
（TriggerType: alert/metric_threshold/schedule/event；ActionType:
execute_task/send_notify/scale/restart/isolate），由后台评估循环（`automationEvalInterval`）
周期评估 enabled 规则并执行命中动作。

### GET /api/v1/automation/rules

列出自动化规则。

- **认证**：需 `automation:read` 权限
- **响应**：`200 OK`

```json
{
  "rules": [
    {
      "id": "ar-001",
      "tenantID": "t1",
      "name": "CPU 高自动重启",
      "description": "CPU > 90% 时重启服务",
      "triggerType": "metric_threshold",
      "triggerParams": {"metric": "cpu", "op": ">", "threshold": "90"},
      "actions": [{"type": "restart", "params": {"target": "nginx"}}],
      "enabled": true,
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/automation/rules

创建自动化规则（经 `automation.ValidateRule` 校验合法性）。

- **认证**：需 `automation:write` 权限
- **请求体**：`AutomationRule`（同上结构）
- **响应**：`201 Created`，返回完整规则
- 规则校验失败：`400`，`{"error": "<校验错误详情>"}`

### GET /api/v1/automation/rules/{id}

规则详情。

- **认证**：需 `automation:read` 权限
- **响应**：`200 OK`，返回 `AutomationRule`
- 不存在：`404`，`{"error": "automation rule not found"}`

### PUT /api/v1/automation/rules/{id}

更新规则（`id` 取路径参数，更新前同样经 `ValidateRule` 校验）。

- **认证**：需 `automation:write` 权限
- **请求体**：完整 `AutomationRule`
- **响应**：`200 OK`，返回更新后的规则
- 校验失败：`400`；不存在：`404`

### DELETE /api/v1/automation/rules/{id}

删除规则。

- **认证**：需 `automation:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/automation/rules/{id}/enable

启用规则。

- **认证**：需 `automation:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回 `enabled=true` 的规则
- 不存在：`404`

### POST /api/v1/automation/rules/{id}/disable

禁用规则。

- **认证**：需 `automation:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回 `enabled=false` 的规则
- 不存在：`404`

### POST /api/v1/automation/rules/{id}/test

测试规则（dry-run：经引擎 `TestRule` 执行，不实际下发动作），执行记录落库。

- **认证**：需 `automation:write` 权限
- **请求体**：无
- **响应**：`200 OK`

```json
{
  "execution": {"id": "exec-001", "tenantID": "t1", "ruleID": "ar-001", "ruleName": "CPU 高自动重启", "status": "succeeded", "detail": "...", "startedAt": "2026-08-17T09:00:00Z"},
  "triggered": true
}
```

- 规则不存在：`404`

### GET /api/v1/automation/executions

执行历史（最近 100 条）。

- **认证**：需 `automation:read` 权限
- **响应**：`200 OK`，`{"executions": [...]}`（元素为 `AutomationExecution`）

### GET /api/v1/automation/executions/{id}

执行详情。

- **认证**：需 `automation:read` 权限
- **响应**：`200 OK`，返回 `AutomationExecution`
- 不存在：`404`，`{"error": "execution not found"}`

---

## Webhook 与脚本 API

Phase 5 扩展能力：Webhook 管理（CRUD + 测试投递 + 投递记录）与自定义脚本
（CRUD + 执行 + 执行记录），均按租户隔离。

### GET /api/v1/webhooks

列出 Webhook。

- **认证**：需 `webhook:read` 权限
- **响应**：`200 OK`

```json
{
  "webhooks": [
    {
      "id": "wh-001",
      "tenantID": "t1",
      "name": "告警推送",
      "url": "https://hooks.example.com/alert",
      "events": ["alert.created"],
      "headers": {"X-Token": "xxx"},
      "bodyTemplate": "{\"title\": \"{{.Title}}\"}",
      "enabled": true,
      "retryCount": 3,
      "retryIntervalSec": 30,
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/webhooks

创建 Webhook。

- **认证**：需 `webhook:write` 权限
- **请求体**：`Webhook`（`name`、`url` 必填）
- SSRF 校验：`url` 复用 `ValidateWebhookURL`（协议白名单 + 私网/loopback/链路本地/云元数据
  拦截 + DNS rebinding 防护；`--webhook-allow-private` 显式放行私网）
- **响应**：`201 Created`，返回完整 `Webhook`
- SSRF 校验失败：`400`，`{"error": "invalid webhook url: ..."}`

### GET /api/v1/webhooks/{id}

Webhook 详情。

- **认证**：需 `webhook:read` 权限
- **响应**：`200 OK`，返回 `Webhook`
- 不存在：`404`，`{"error": "webhook not found"}`

### PUT /api/v1/webhooks/{id}

更新 Webhook（`url` 非空时同样过 SSRF 校验，防止经 PUT 绕过创建期防护）。

- **认证**：需 `webhook:write` 权限
- **请求体**：完整 `Webhook`
- **响应**：`200 OK`，返回更新后的 `Webhook`
- 不存在：`404`

### DELETE /api/v1/webhooks/{id}

删除 Webhook。

- **认证**：需 `webhook:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/webhooks/{id}/test

测试投递：真实 HTTP POST 到 webhook URL（10 秒超时，记录真实响应）。
事件为 `test.event`，payload 为 `{"event":"test.event","message":"webhook test delivery"}`。

- **认证**：需 `webhook:write` 权限
- **请求体**：无
- **响应**：`200 OK`，返回本次投递记录（含真实 `statusCode` / `response`）
- 投递失败：`502 Bad Gateway`，`{"webhookID": "...", "event": "test.event", "error": "delivery failed: ..."}`
- Webhook 不存在：`404`

### GET /api/v1/webhooks/{id}/deliveries

投递记录（每次推送含重试产生一条记录）。

- **认证**：需 `webhook:read` 权限
- **响应**：`200 OK`

```json
{
  "deliveries": [
    {"id": "dlv-001", "tenantID": "t1", "webhookID": "wh-001", "event": "test.event", "payload": "...", "statusCode": 200, "response": "ok", "error": "", "deliveredAt": "2026-08-17T09:00:00Z"}
  ]
}
```

### GET /api/v1/scripts

列出脚本。

- **认证**：需 `script:read` 权限
- **响应**：`200 OK`

```json
{
  "scripts": [
    {
      "id": "sc-001",
      "tenantID": "t1",
      "name": "清理日志",
      "language": "shell",
      "content": "find /var/log -name '*.gz' -mtime +30 -delete",
      "params": "",
      "timeoutSec": 60,
      "enabled": true,
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/scripts

创建脚本。

- **认证**：需 `script:write` 权限
- **请求体**：

```json
{
  "name": "清理日志",
  "language": "shell",
  "content": "find /var/log -name '*.gz' -mtime +30 -delete",
  "params": "",
  "timeoutSec": 60
}
```

- `name`、`content`：必填；`language`：`shell` | `python`（空则不限）
- `timeoutSec`：clamp 至 [1, 600] 秒（<1 视为 1，>600 截断为 600）
- 新建脚本默认 `enabled=true`（禁用需显式 PUT `enabled=false`）
- **响应**：`201 Created`，返回完整 `Script`

### GET /api/v1/scripts/{id}

脚本详情。

- **认证**：需 `script:read` 权限
- **响应**：`200 OK`，返回 `Script`
- 不存在：`404`，`{"error": "script not found"}`

### PUT /api/v1/scripts/{id}

更新脚本（`id` 取路径参数，`timeoutSec` 同样 clamp 至 [1, 600]）。

- **认证**：需 `script:write` 权限
- **请求体**：完整 `Script`
- **响应**：`200 OK`，返回更新后的 `Script`
- 不存在：`404`

### DELETE /api/v1/scripts/{id}

删除脚本。

- **认证**：需 `script:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### POST /api/v1/scripts/{id}/execute

执行脚本（真实执行：创建 `type=shell` 任务下发到指定 agent，同时记录 `pending` 状态
的 ScriptExecution；agent 执行完毕后回写）。

- **认证**：需 `script:write` 权限
- **请求体**：

```json
{
  "deviceID": "d-001",
  "params": ""
}
```

- `deviceID`：必填
- **响应**：`202 Accepted`

```json
{
  "executionID": "exec-001",
  "taskID": "t-001",
  "scriptID": "sc-001",
  "deviceID": "d-001",
  "status": "pending",
  "message": "script execution task created, waiting for agent to execute",
  "startedAt": "2026-08-17T09:00:00Z"
}
```

- 脚本已禁用：`409`，`{"error": "script is disabled, enable it before execution"}`
- 脚本不存在：`404`；缺 `deviceID`：`400`

### GET /api/v1/scripts/{id}/executions

脚本执行记录。

- **认证**：需 `script:read` 权限
- **响应**：`200 OK`

```json
{
  "executions": [
    {"id": "exec-001", "tenantID": "t1", "scriptID": "sc-001", "deviceID": "d-001", "status": "succeeded", "stdout": "...", "stderr": "", "startedAt": "2026-08-17T09:00:00Z", "finishedAt": "2026-08-17T09:00:05Z"}
  ]
}
```

---

## 网络设备 API

Phase 4 网络设备管理：网络设备（switch/router/firewall/load_balancer，经 SNMP/CLI
管理而非 agent）CRUD + 监控指标 + 配置下发 + 子网发现。与「网络拓扑与诊断 API」
（`/api/v1/network/topology` 等）互补。

### GET /api/v1/network/devices

列出网络设备。

- **认证**：需 `network:read` 权限
- **响应**：`200 OK`

```json
{
  "devices": [
    {
      "id": "nd-001",
      "tenantID": "t1",
      "name": "core-switch-1",
      "type": "switch",
      "vendor": "cisco",
      "model": "C9300",
      "ip": "10.30.0.1",
      "mask": "255.255.255.0",
      "mac": "aa:bb:cc:dd:ee:ff",
      "location": "机房 A",
      "snmpCommunity": "public",
      "status": "up",
      "createdAt": "2026-08-17T09:00:00Z",
      "updatedAt": "2026-08-17T09:00:00Z"
    }
  ]
}
```

### POST /api/v1/network/devices

添加网络设备。

- **认证**：需 `network:write` 权限
- **请求体**：`NetworkDevice`（`name` 必填）

```json
{
  "name": "core-switch-1",
  "type": "switch",
  "vendor": "cisco",
  "model": "C9300",
  "ip": "10.30.0.1",
  "snmpCommunity": "public"
}
```

- `type` 非空时须为 `switch` | `router` | `firewall` | `load_balancer`
- **响应**：`201 Created`，返回完整 `NetworkDevice`

### GET /api/v1/network/devices/{id}

设备详情。

- **认证**：需 `network:read` 权限
- **响应**：`200 OK`，返回 `NetworkDevice`
- 不存在：`404`，`{"error": "network device not found"}`

### DELETE /api/v1/network/devices/{id}

删除设备。

- **认证**：需 `network:write` 权限
- **响应**：`200 OK`，`{"status": "deleted"}`
- 不存在：`404`

### GET /api/v1/network/devices/{id}/metrics

设备监控指标（SNMP 采集的 CPU / 内存 / 温度 / uptime）。

- **认证**：需 `network:read` 权限
- **响应**：`200 OK`

```json
{
  "deviceID": "nd-001",
  "metrics": [
    {"deviceID": "nd-001", "tenantID": "t1", "timestamp": "2026-08-17T09:00:00Z", "cpuUsage": 12.5, "memoryUsage": 45.0, "temperature": 38.2, "uptime": 86400}
  ]
}
```

- 设备不存在：`404`

### POST /api/v1/network/devices/{id}/config

下发网络配置（配置文本经 `network.ValidateConfig` 校验后写入设备 `config` 字段）。

- **认证**：需 `network:write` 权限
- **请求体**：

```json
{"config": "interface GigabitEthernet0/1\n description uplink"}
```

- **响应**：`200 OK`，返回更新后的 `NetworkDevice`
- 配置校验失败：`400`；设备不存在：`404`

### POST /api/v1/network/discover

网络发现：对指定子网做 TCP Connect 扫描（端口 22/80/443/3306/6379/8080/9090，
500ms/地址超时，单次最多 254 地址）发现存活设备。

- **认证**：需 `network:write` 权限
- **请求体**：`{"subnet": "192.168.1.0/24"}`
- **响应**：`200 OK`

```json
{
  "subnet": "192.168.1.0/24",
  "devices": [
    {"id": "", "name": "192.168.1.1", "type": "router", "ip": "192.168.1.1", "status": "up"}
  ],
  "scanned": 254,
  "found": 1
}
```

- 缺 `subnet` / CIDR 非法：`400`，`{"error": "subnet is required"}` / `{"error": "invalid CIDR: ..."}`

---

## 审计扩展 API

Phase 3 审计查询：事件检索与导出（与 `GET /api/v1/audits` 互补，按租户隔离 + 更细过滤）。

### GET /api/v1/audit/events

查询审计事件（支持 action/user/from/to/limit 过滤）。

- **认证**：需 `audit:read` 权限
- **查询参数**：
  - `action` — 按动作过滤（空=不限）
  - `user` — 按用户过滤（内存过滤，匹配 UserID）
  - `from` / `to` — 起止时间（RFC3339，空=不限）
  - `limit` — 返回上限（默认 100，上限 1000）
- **响应**：`200 OK`

```json
{
  "events": [
    {
      "id": "au-001",
      "tenantID": "t1",
      "userID": "u-001",
      "action": "ticket_create",
      "target": "tk-001",
      "detail": "title=CPU 告警处理",
      "timestamp": "2026-08-17T09:00:00Z"
    }
  ],
  "count": 1
}
```

- `from` / `to` 格式非法：`400`，`{"error": "invalid 'from' time (use RFC3339): ..."}`

### GET /api/v1/audit/export

导出审计日志（纯 JSON 数组，非 `{events:[]}` 包装，便于外部工具直接消费）。
查询参数同 `/api/v1/audit/events`（不含 `user`），`limit` 默认 1000、上限 10000。

- **认证**：需 `audit:read` 权限
- **响应**：`200 OK`

```json
[
  {"id": "au-001", "tenantID": "t1", "userID": "u-001", "action": "ticket_create", "target": "tk-001", "timestamp": "2026-08-17T09:00:00Z"}
]
```

### GET /api/v1/audit/verify

校验审计日志哈希链完整性（P1-3 防篡改）。校验窗口按调用方租户过滤；响应只含行号区间、哈希与计数，**不含其他租户的任何行内容**。

- **认证**：需 `audit:read` 权限 + 有效租户上下文（缺 `X-Tenant-ID` 或 token 租户为空 → `401`）
- **查询参数**：
  - `limit` — 校验窗口行数（默认 1000，上限 10000；非法值回落默认）
- **响应状态码**：
  - `200 OK` — 校验完成且无异常（`ok=true`）
  - `409 Conflict` — 校验完成但发现不一致（`ok=false`，`firstBadID`/`reason` 指出首个坏行）——用非 2xx 让 `curl -f` 与网关健康检查直接告警
  - `501 Not Implemented` — 当前存储后端不提供链式校验（内存态 / 老库未应用迁移 019；`supported=false`）
  - `500 Internal Server Error` — 探测本身失败（DB 故障）；响应体为脱敏错误，原始错误仅进服务端日志

```json
{
  "supported": true,
  "scope": "tenant",
  "ok": true,
  "checked": 1000,
  "fromID": 21,
  "toID": 1020,
  "chainHeadID": 1020,
  "chainHeadHash": "9f2c…",
  "headConsistent": true,
  "tailCovered": true,
  "legacyRows": 0,
  "note": ""
}
```

字段说明：

| 字段 | 含义 |
|------|------|
| `supported` | 后端是否提供链式校验（内存 `false` → 501） |
| `scope` | `platform`（内部/leader 自检，逐行严格链接校验）或 `tenant`（租户窗口，隔离视角） |
| `checked` | 本次实际校验的行数 |
| `fromID`/`toID` | 校验窗口的行号区间（倒序表内取最近 `limit` 行后正序） |
| `firstBadID`/`reason` | 首个不一致行的 id 与原因（仅 `ok=false` 时出现） |
| `chainHeadID`/`chainHeadHash` | 链头（在线链尾）指向的行与哈希 |
| `tailCovered` | 窗口是否覆盖到链尾；`false` 时链头一致性无法判定（租户视角标注，平台视角直接判失败＝尾部被删） |
| `headConsistent` | 链头是否与在线最新链式行一致（`false` 表示尾部行被删或链头被改） |
| `legacyRows` | 迁移 019 上线前写入、未纳入链的行数（如实计数，不假装完整） |
| `archivedThroughID`/`archivedBoundaryHash` | 归档边界（超出保留期的行已搬入 `audit_log_archive`）时给出，用于跨段链接判定 |

> 边界说明：链为无密钥 SHA-256 链，能发现局部篡改/删除，无法对抗「全链重写」；对抗全链重写需外部不可变锚定（WORM）。详见 [security-mechanism.md §7.7](./security-mechanism.md)。

---

## 微服务代理域

以下 API 端点通过 controlplane 的 service_proxy 反向代理转发到独立微服务进程。
前端通过 baseURL=/api/v1 调用，controlplane 按前缀匹配并代理转发。

### GPU 管理（代理到 gpu-svc）

- `GET /api/v1/gpu/metrics` — GPU 监控指标
- `GET /api/v1/gpu/models` — GPU 型号列表
- `GET /api/v1/gpu/models/{id}` — GPU 型号详情
- `GET /api/v1/gpu/nodes` — GPU 节点列表
- `GET /api/v1/gpu/quotas` — GPU 配额
- `GET /api/v1/gpu/workloads` — GPU 工作负载列表
- `GET /api/v1/gpu/workloads/{id}` — GPU 工作负载详情

### 事件管理（代理到 incident-svc）

- `GET /api/v1/incidents` — 事件列表
- `GET /api/v1/incidents/metrics` — 事件统计指标
- `GET /api/v1/incidents/{id}` — 事件详情
- `GET /api/v1/incidents/{id}/timeline` — 事件时间线
- `GET /api/v1/incidents/{id}/postmortem` — 事件复盘

### Runbook（代理到 runbook-svc）

- `GET /api/v1/runbooks` — Runbook 列表
- `GET /api/v1/runbooks/{id}` — Runbook 详情
- `POST /api/v1/runbooks/{id}/execute` — 执行 Runbook
- `GET /api/v1/runbooks/{id}/executions` — Runbook 执行历史
- `GET /api/v1/runbooks/{id}/executions/{execId}/logs` — 执行日志

### 告警服务（alert-svc，gRPC `:50053`）

alert-svc 只有 gRPC 面（`AlertService`：CreateRule/UpdateRule/DeleteRule/ListRules/Evaluate/
GetAlert/ListAlerts/AckAlert/SilenceAlert…），**没有 REST 路由**；出厂 compose 里宿主端口
`ALERT_SVC_GRPC_PORT`（默认 50053，只绑 127.0.0.1，且该面无身份鉴权）。

#### `Evaluate` 的读数与结论口径（必读）

请求：`{tenant_id, device_id, metrics}` —— **`metrics` 是判定唯一的读数来源**，
键就是规则 `condition.metric` 的名字。修前引擎根本不读它
（`operator==">" && threshold<100` 即算命中），所以"按阈值触发"这个能力实际不存在（#60）。

响应除 `alerts` 外还回评估面本身：

| 字段 | 含义 |
|---|---|
| `evaluated_rules` | 真正拿到读数并完成判定的规则条数 |
| `pending_rules` | 已命中但仍在 `duration`（"for"）窗口内，或处于重复触发抑制期 |
| `no_data_rules` | 规则引用的指标本次**没有读数**，因此无法判定 |
| `invalid_rules` | 规则本身配错（未知操作符、没有条件） |
| `metrics_supplied` | 本次请求带来的读数条数（为 0 且有规则 ⇒ 结论必然全是 `no_data`） |

五态语义里最关键的一条：**"没读数"不等于"没命中"**。断采/忘传指标时引擎不会
按 0 参与比较（那会让 `temperature > 100` 永远正常、`disk_free < 10` 误报），
而是落到 `no_data_rules`。同样，操作符写错（如 `=>`）落 `invalid_rules`，
不会被悄悄当成"条件不成立"。

- `duration`（"for"）与重复抑制是**进程内状态**，键为 `(device_id, rule_id)`：
  多副本部署下每个副本各自计时，同一条规则在两台设备上互不影响。
- 命中状态未翻转且在重复间隔内不再产出新告警（间隔 = 规则的 `duration`，
  无 `duration` 时默认 5 分钟），否则每轮评估都会新增一条告警并各发一次通知。
- 触发告警的 `message` 带现场值（如 `High CPU: cpu_usage=95 > 80`），`values`
  带各指标的实测值；`alert.metric` 是**指标名**（修前被误填成 rule_id，
  于是"按指标查告警"整条口径是错的）。
- ✅ `alert.rule_id` 现在会回读（2026-10-04 补列）：`alerts` 表新增 `rule_id VARCHAR(64)`，
  写侧（`Evaluate` 落库）与读侧（`GetAlert`/`ListAlerts`）都接上，存量库由启动期的
  幂等 `ALTER`（`information_schema` 判缺才加）补列。实测：`GetAlert` 回到的 `rule_id`
  与 `CreateRule` 返回的规则 ID 逐字相同。
  真机顺带暴露的另一件事：`alerts` 表除 `alert_id`/`tenant_id` 外**全部可空**，而读侧曾把
  这些列 Scan 进 `string`/`time.Time` —— 一列 NULL 就让整行读不出来（`GetAlert` 恒 NotFound、
  `ListAlerts` 恒空）。现在读侧全列走 `sql.Null*`，并由真库回归 + 三条静态对账门禁钉住。
- ⚠️ `alert.rule_name` **不回填**，请由 `rule_id` 调 `GetRule` 反查。刻意不在告警行里冗余
  规则名：规则改名后历史告警会显示新名字（而不是"当时那条规则叫什么"），这种"看起来对、
  其实是错的"信息比缺字段更糟；`message` 里已经带了触发时的规则名与实测值。
- 评估器读数来源仍是"调用方推"：服务**不会**自己去 Prometheus 拉指标。
  要自动按指标告警，请用出厂 Prometheus + Alertmanager 那条链路
  （见 `docs/operations.md` §4.3/§4.6.0）。

#### 外发通道：PagerDuty Events API v2 的载荷形状

`PAGERDUTY_ENABLED=true` 且配了 `PAGERDUTY_ROUTING_KEY` 时，三条 RPC 会向外发事件
（`AckAlert`/`ResolveAlert` 反向同步 + `Evaluate` 命中时的正向推送）：

| 触发动作 | `event_action` | 必填字段 | `payload.severity` |
|---|---|---|---|
| 规则命中并落库 | `trigger` | `routing_key`、`event_action`、`dedup_key`、`payload.{summary,source,severity}` | 规则的 severity 映射，缺省 `warning` |
| `AckAlert` | `acknowledge` | `routing_key`、`event_action`、`dedup_key` | **不发这个键** |
| `ResolveAlert` | `resolve` | 同上 | **不发这个键** |

三个容易踩的点（2026-10-04 活体实测）：

- `dedup_key` 三条都用**同一个告警 ID**，这是 PagerDuty 把 acknowledge/resolve 关联回原
  incident 的唯一线索；换成别的值就等于"每次确认都开一个新事件"。
- `severity` 是枚举（`critical|error|warning|info`）。ack/resolve 不填它，早先的序列化会发出
  `"severity":""`——空字符串**是非法值**而不是"字段缺省"，真实端点会判 400。现在这个键
  在 ack/resolve 的载荷里整个不出现（`services/alert-svc/internal/notify/pagerduty_payload_contract_test.go`
  按"原始 JSON 里有没有这个键"断言，因为按 struct 反序列化看不出这个差别）。
- `payload.source` 取告警的 `device_id`。它曾因读侧丢行而恒为空（见上一节），
  实测修复后带回真实设备名。

> 诚实边界：以上契约按 PagerDuty 公开文档
> （docs.pagerduty.com/developer/api/reference/events-v2/send-event/create-v2-event，2026-10-04 取读）
> 复述并在自建校验端点上验证；**没有打过真实 SaaS 端点**（仓库内无集成密钥），
> 因此"PagerDuty 侧确实建了 incident、确实叫醒了人"这一段仍未被证明。

### AIOps 智能引擎（aio-svc，直连 `:8100`）

aio-svc 的 5 个引擎（异常检测 / 根因 / 降噪 / 预测 / 巡检）+ GPU 异常 + Prometheus 取数：

- `POST /api/v1/anomaly/detect`、`POST /api/v1/anomaly/batch`
- `POST /api/v1/rootcause/analyze`
- `POST /api/v1/noise/cluster`、`/noise/flapping`、`/noise/compress`
- `POST /api/v1/prediction/capacity`、`/prediction/trend`
- `POST /api/v1/inspection/run`
- `GET /api/v1/prometheus/status` — 数据来源自检（`available` / `simulated`）
- `GET /api/v1/prometheus/{cpu,memory,disk,gpu}?node_id=` — 取数
- `POST /api/v1/prometheus/query` — 自定义 PromQL

#### 取数端点的来源标注（必读）

`/cpu|/memory|/disk|/gpu` 四条响应固定带来源：

```json
{
  "samples": [{"labels": {}, "value": 0.42, "time": "2026-10-04T09:00:00Z"}],
  "source": "simulated",
  "simulated": true,
  "note": "samples 由 aio-svc 生成（PROMETHEUS_URL 未配置或 Prometheus 不可达），不是观测值，勿用于容量与告警决策"
}
```

- `PROMETHEUS_URL` 未配置或 `/-/healthy` 探不通时，`source=simulated`：**这些数值是本包生成的曲线，形状与真实指标一样**。此前响应只有 `{"samples": [...]}`，调用方无从分辨"节点真实 CPU"与"客户端编出来的一条曲线"（2026-10-04 修）。
- `source=prometheus` 时无 `note` 字段，样本来自真实查询。
- 引擎类端点（anomaly/rootcause/…）的输入由调用方在 body 里给，不经过这条模拟路径。
- ⚠️ 控制面的服务代理**没有** aio 域规则（`service_proxy.go` 的 `serviceProxyRules` 里无 aio），
  所以这些端点只能直连 `aio-svc:8100`，企业版前端也没有调用它们的视图。

#### `POST /api/v1/aiops/propose`：生成 ChangeProposal（ai-change/v1）

根据 `plan` 与真实 `alert`（或显式 `evidence`）生成统一 `ChangeProposal`，**不创建 OpsMesh 任务，也不返回 TaskID**。请求可含 `tenantID`、`incidentID`、`environment`；`X-Tenant-ID` 会覆盖请求体租户，`X-User-Id` 记录为请求主体。

- **证据必填**：`alert` 与 `evidence` 至少一项；没有证据、证据/提案过期、目标为空、所有命令被禁止、包含连接串凭据/私钥等情况返回 `422`，不是可忽略的内部错误。
- **MySQL 复制观测（P0-5a）**：可选 `mysqlReplication={rawStatus,resource,observedAt,expiresAt?}` 接收一份真实 `SHOW SLAVE STATUS` 输出，支持 `Master_/Slave_` 与 `Source_/Replica_` 两套字段名。系统只保留源主机、IO/SQL 线程、延迟（`NULL` 不等于 0）、relay 位置/空间、GTID 集合、错误号等有界机器事实，生成 `kind=metric`、`trust=machine_observed`、带 SHA-256 与过期时间的证据引用；原始状态文本、`Master_Password` 等未白名单字段不进入 Proposal、outbox 或错误信息。过期证据仍被拒绝；同 evidence ID 只有完整内容一致才去重，冲突返回 422；多行、重复字段或 Source/Master 混合别名 fail closed，不拼接多 Channel 状态。
- **复制专用切换（P0-5c）**：可选 `replicaSwitch={targetHost,newPrimary}` 时，必须同时提供新鲜 `mysqlReplication` 证据且证据 `resource` 必须就是 `targetHost`；目标与新主须为合法主机名（LEVEE 同款字符集与长度）、非空且大小写归一后不同，否则 422。workflow 使用确定性的 `mysql.replica_switch`、`irreversible: true`、`confirm: "yes"` 和 `allow_irreversible: [mysql.replica_switch]`，风险强制 `high`，不再生成 `shell.exec`；rollback 为人工标记；目标/新主纳入 Proposal ID，复用既有高危 outbox。
- **响应**：`proposal`（完整 v1 对象）、`proposal_digest`、确定性 `risk`、`approvalRequired=true` 与被拦截命令数 `blocked`；提供复制观测时另含 `mysqlReplication` 有界事实，供页面/调用方核对证据。`proposal_digest=SHA-256(JCS(proposal))`，不是可伪造的执行授权。
- **路由**：高危输出 `routing_context.route=levee`、`risk_floor=high`；其他为 `opsmesh_local`。高危提案自动进入持久 outbox；响应的 `delivery={id,state,attempts,lastError?}` 描述投递事实，不代表审批或执行。
- **投递 worker**：配置 `OPSMESH_AIOPS_LEVEE_ENDPOINT` 后，控制面用租约 + fencing 领取 outbox 记录并提交 LEVEE；5xx/网络/408/425/429 指数退避，其余 4xx（含 302 重定向）终态失败。生产认证优先 `OPSMESH_AIOPS_LEVEE_TLS_CERT|TLS_KEY`（客户端证书，必须同时提供，且端点须为 `https://`）并可用 `OPSMESH_AIOPS_LEVEE_TLS_CA` 覆盖服务端校验根；此时 `OPSMESH_AIOPS_LEVEE_API_TOKEN` 可空，LEVEE 从证书 URI SAN `spiffe://<trust-domain>/tenant/<tenant>/service/opsmesh` 推导租户。实验室仍可用命名 Bearer 令牌；二者都无时 worker 不启动，记录保持 `pending`。可用 `OPSMESH_AIOPS_LEVEE_TIMEOUT|OUTBOX_INTERVAL|MAX_ATTEMPTS` 调整。**multi-schema 模式暂不启动 worker**：当前只有一个租户绑定的 LEVEE 身份，跨租户领取会把其他租户记录打成失败；需按租户身份支持后再开启，记录保持 pending，不会丢。
- **审批人不许模型编造**：只有配置 `OPSMESH_AIOPS_LEVEE_APPROVERS=alice,bob`（至少两个人类身份）时，高危 workflow 才声明 `approval.level=high`；未配置时 LEVEE 返回 `needs_repair/approval_floor_unmet`，不会落成默认单人标准审批。
- **草稿**：`workflow_draft` 仅含确定性过滤后的命令，`rollback_draft` 未提供可信回滚时明确为 `MANUAL_ROLLBACK_REQUIRED`，不会伪造可自动回滚能力。
- **兼容**：`POST /api/v1/aiops/execute` 仍只做预检，`autoExecute=true` 返回 `auto_execute_removed`，不会被解释成审批或 L3。

#### `POST /api/v1/aiops/outbox`：持久化 v1 Proposal（入队，worker 异步出网）

把一份已生成的 `ai-change/v1` Proposal 写入当前租户的持久 outbox。**只入队**：不创建 OpsMesh 任务、不调用 LEVEE、不接受 `autoExecute` 或任何执行授权字段。请求体上限 1 MiB，必须是完整 Proposal；`X-Tenant-ID` 必须与提案 `tenant_id` 一致，且 `source.system` 必须为 `opsmesh`。当前只接收 `routing_context.route=levee` 的提案，`opsmesh_local` 提案不进入 LEVEE outbox。

- **去重**：以 `(tenant_id, kind, idempotency_key)` 为唯一键。同 revision 且同 `SHA-256(JCS(proposal))` 的重放返回 `200` + `duplicate=true`，不会产生第二条；同键但 revision 或内容摘要不同返回 `409 idempotency_conflict`。
- **状态**：首次写入返回 `201`，记录初始为 `pending`；worker 领取时为 `sending`，成功后 `delivered`（LEVEE 返回合法 Acceptance，不等于审批/执行），不可重试错误或达到最大尝试次数为 `failed`，可重试错误为 `retry`，结果不确定为 `unknown` 并可在下一次租约后重试。HTTP 重定向一律拒绝，避免 bearer/body 被转发。
- **错误**：租户不匹配 `403 tenant_mismatch`；过期/证据过期/凭据材料/契约不合法/超出 1 MiB `400`；outbox 未接线 `503`，数据库故障 `500`。错误响应不回显提案正文或数据库细节。

#### `GET /api/v1/aiops/outbox`：查询当前租户投递状态

返回 `{"records":[...],"count":N}`，只包含 `X-Tenant-ID` 对应租户的记录，按创建时间升序，最多 100 条。记录含 `status`、`attempt_count`、`lease_epoch`、`next_attempt_at`、`last_error` 与摘要，供运维确认提案是否仍在排队、等待重试或已终结；**列表不返回完整 `payload`**（避免 100×1 MiB 的状态查询变成巨型响应），正文只由投递 worker 从存储读取。不返回其他租户记录。

### 自动扩缩容（代理到 autoscaler-svc）

- `GET /api/v1/autoscaler/rules` — 扩缩容规则列表
- `GET /api/v1/autoscaler/rules/{id}` — 扩缩容规则详情
- `POST /api/v1/autoscaler/scale` — 手动扩缩容
- `GET /api/v1/autoscaler/decisions` — 扩缩容决策历史
- `GET /api/v1/autoscaler/cooldowns` — 冷却期列表

#### `POST /api/v1/autoscaler/scale` 的执行器语义（必读）

响应体除 `{status,message}` 外固定带两个字段：

```json
{
  "status": "ok",
  "message": "scaled default/web to 4 replicas（执行器 memory-simulated：未改动任何集群，重启即丢）",
  "executor": "memory-simulated",
  "simulated": true
}
```

| `executor` | 含义 | 触发条件 |
|---|---|---|
| `memory-simulated` | 只改 autoscaler-svc **进程内**的副本数账本，集群没有任何变化 | 默认（未设置 `AUTOSCALER_K8S_EXECUTOR`） |
| `k8s-in-cluster` | 真实 patch 本集群 Deployment 的 `spec.replicas` | `AUTOSCALER_K8S_EXECUTOR=in-cluster`（需 Pod ServiceAccount 有 `apps/deployments` 的 patch 权限） |
| `k8s-kubeconfig` | 真实 patch 远端集群的 Deployment | `AUTOSCALER_K8S_EXECUTOR=kubeconfig` + `AUTOSCALER_KUBECONFIG=<路径>` |

- 决策历史（`/autoscaler/decisions`）每条也带 `executor`，因此"这次扩容有没有真的发生"
  在审计里是可判定的，而不是只能靠 `action=scale_up` 猜。
- 选了真实模式而凭据不可用（路径为空 / kubeconfig 解析失败 / 不在集群内）时
  **服务启动即失败**，不会静默退回 `memory-simulated`。
- 另有一条彼此独立的真实扩容入口：控制面的 K8s 集群 API
  `POST /api/v1/k8s/clusters/{id}/deployments/{ns}/{name}/scale`（用纳管集群时登记的
  kubeconfig）。它不经过 autoscaler-svc，也就**不会**产生上面的决策历史记录。

### 门户（代理到 portal-svc）

- `GET /api/v1/portal/approvals` — 门户审批列表
- `POST /api/v1/portal/approvals/{id}/approve` — 批准门户审批
- `POST /api/v1/portal/approvals/{id}/reject` — 驳回门户审批
- `GET /api/v1/portal/cost` — 门户成本分析
- `GET /api/v1/portal/requests` — 门户请求列表

### Bot（直接注册）

- `POST /api/v1/bot/command` — 执行 Bot 命令
- `GET /api/v1/bot/history` — Bot 命令历史
- `GET /api/v1/bot/platforms` — Bot 平台列表
- `GET /api/v1/bot/quick-commands` — Bot 快捷命令列表

---

## 运维能力扩展 API（P3-P7）

> 2026-10-17 增补。统一设计：**查询走结构化 API，执行走 shell 模板下发**（返回 `Task`，经 `GET /api/v1/tasks/{id}/result` 取输出，见「任务 API」）。
> 执行类接口要求 `system:write`（状态/查询类要求 `device:read`）；参数经白名单/正则校验；配置类写改先语法校验（named-checkzone/testparm/dnsmasq --test）、失败回滚；5xx 不回吐内部错误。

### 包管理 API（yum/dnf/apt）

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v1/system/packages` | 安装/升级/卸载 `{deviceID, package, action: install\|upgrade\|remove, manager: auto\|yum\|apt}`（自动探测包管理器，幂等） |

### 中间件运维 API（Kafka / Redis / Zookeeper / RabbitMQ / ActiveMQ）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/middleware/{deviceID}` | 中间件状态查询 |
| POST | `/api/v1/middleware/deploy` | 部署 `{type, mode, version}`（Redis 支持 standalone/master-slave/sentinel/cluster） |
| POST | `/api/v1/middleware/{type}/{action}` | 启停 `action: start/stop/restart/status` |
| POST | `/api/v1/middleware/kafka/topic` | Kafka Topic `{action: list/create/delete, topic, partitions, replicas}` |
| POST | `/api/v1/middleware/kafka/consumer-group` | 消费组 `{action: list/describe, group}` |
| POST | `/api/v1/middleware/redis/sentinel` | Sentinel `{action: monitor/failover, master, host}` |
| POST | `/api/v1/middleware/redis/cluster` | Cluster `{action: nodes/slots/rebalance, host}` |
| POST | `/api/v1/middleware/zookeeper/cmd` | 四字命令 `{cmd: stat/ruok/mntr/cons/envi/conf/dump/wchs..., host}` |
| POST | `/api/v1/middleware/rabbitmq/{vhost\|queue\|exchange}` | RabbitMQ 资源 `{action: list/create/delete, name, vhost}` |
| POST | `/api/v1/middleware/activemq/{queue\|topic}` | ActiveMQ `{action: list/create/delete, name}` |

Kafka CLI 参数按主版本自动切换（2.x `--zookeeper`；3.x/4.x `--bootstrap-server`，4.x 为 KRaft 默认）。

### 数据库运维 API（PostgreSQL / Oracle / TiDB / OceanBase / MongoDB）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/db/{deviceID}` | 数据库状态 |
| POST | `/api/v1/db/deploy` | 部署 `{type, mode, version}`（mode: single/ha/rac/cluster） |
| POST | `/api/v1/db/{type}/{action}` | 启停 `action: start/stop/restart/status` |
| POST | `/api/v1/db/{type}/instance` | 实例管理 `{action: list/create/drop, name}` |
| GET | `/api/v1/mongo/{deviceID}` | MongoDB 状态 |
| POST | `/api/v1/mongo/deploy` | 部署 `{mode: single/replicaSet/sharded, version, port}` |
| POST | `/api/v1/mongo/lifecycle` | 启停 `{action: start/stop/restart/status}` |
| POST | `/api/v1/mongo/database` | 库管理 `{action: list/create/delete, database}` |
| POST | `/api/v1/mongo/collection` | 集合管理 `{action: list/create/delete, database, collection}` |
| POST | `/api/v1/mongo/query` | 查询 `{database, collection, filter, limit}` |
| POST | `/api/v1/mongo/backup` | 备份/恢复 `{action: export/import, database, path}` |

### OLAP 分析引擎 API（ClickHouse / Doris / Trino）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/olap/{deviceID}` | OLAP 状态 |
| POST | `/api/v1/olap/deploy` | 部署 `{type, mode: single/cluster, version}` |
| POST | `/api/v1/olap/{type}/{action}` | 启停 `action: start/stop/restart/status` |
| POST | `/api/v1/olap/{type}/database` | 库管理 `{action: list/create/delete, name}` |
| POST | `/api/v1/olap/{type}/table` | 表管理 `{action: list/create/delete, database, table, schema}` |
| POST | `/api/v1/olap/{type}/query` | SQL 查询 `{database, query}` |

### 时序存储 API（InfluxDB / TDengine / VictoriaMetrics）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/tsdb/{deviceID}` | 时序库状态 |
| POST | `/api/v1/tsdb/deploy` | 部署 `{type, version}` |
| POST | `/api/v1/tsdb/{type}/{action}` | 启停 `action: start/stop/restart/status` |
| POST | `/api/v1/tsdb/{type}/database` | 库/桶管理 `{action: list/create/delete, name}` |
| POST | `/api/v1/tsdb/{type}/write` | 写入 `{database, measure, line}`（line protocol / SQL VALUES / remote-write 文本） |
| POST | `/api/v1/tsdb/{type}/query` | 查询 `{database, query}`（InfluxQL / SQL / PromQL） |

### 向量数据库 API（Milvus / Qdrant / pgvector）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/vector/{deviceID}` | 向量库状态 |
| POST | `/api/v1/vector/deploy` | 部署 `{type, mode, version}` |
| POST | `/api/v1/vector/{type}/{action}` | 启停/扩缩容 `action: start/stop/restart/status/scale, replicas` |
| POST | `/api/v1/vector/{type}/collection` | 集合管理 `{action: list/create/delete, collection, dimension, metric}` |
| POST | `/api/v1/vector/{type}/write` | 向量写入 `{collection, id, vector: [], payload}` |
| POST | `/api/v1/vector/{type}/search` | 相似检索 `{collection, vector: [], topK}` |
| POST | `/api/v1/vector/{type}/index` | 索引管理 `{action: list/create/delete, collection}` |
| POST | `/api/v1/vector/{type}/migrate` | 迁移 `{action: export/import, collection}` |

### 图数据库 API（Neo4j / NebulaGraph）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/graph/{deviceID}` | 图库状态 |
| POST | `/api/v1/graph/deploy` | 部署 `{type, mode, version}` |
| POST | `/api/v1/graph/{type}/{action}` | 启停 `action: start/stop/restart/status` |
| POST | `/api/v1/graph/{type}/database` | 库/图空间管理 `{action: list/create/delete, name}` |
| POST | `/api/v1/graph/{type}/cypher` | 查询 `{database, query}`（Cypher / nGQL；拒绝 NUL/换行） |
| POST | `/api/v1/graph/{type}/backup` | 备份/恢复 `{action: export/import, database}` |

### 负载均衡 API（HaProxy / LVS / keepalived）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/lb/{deviceID}` | 负载均衡状态 |
| POST | `/api/v1/lb/deploy` | 部署 `{type, mode}`（LVS: nat/dr/tun；keepalived: vrrp） |
| POST | `/api/v1/lb/{type}/{action}` | 启停 `action: start/stop/restart/status` |
| POST | `/api/v1/lb/{type}/backend` | 后端管理 `{action: list/add/delete/enable/disable, backend: host:port, weight}` |
| POST | `/api/v1/lb/haproxy/frontend` | 前端监听 `{action: list/add/delete, frontend: host:port}` |

### 对象存储 API（Amazon S3 / Aliyun OSS / MinIO）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/storage/{deviceID}` | 对象存储状态 |
| POST | `/api/v1/storage/deploy` | 部署 MinIO `{type, mode}` |
| POST | `/api/v1/storage/{type}/bucket` | 桶管理 `{action: list/create/delete, bucket}` |
| POST | `/api/v1/storage/{type}/object` | 对象管理 `{action: list/upload/download/delete, bucket, object, local}` |

凭证经 agent 环境变量注入（`OPSMESH_S3_ACCESS_KEY`/`OPSMESH_OSS_ACCESS_KEY_ID` 等），不经 shell 参数明文传递。

### 镜像仓库 API（Harbor）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/harbor/{deviceID}` | Harbor 状态 |
| POST | `/api/v1/harbor/deploy` | 部署 `{mode, version}` |
| POST | `/api/v1/harbor/{action}` | 启停 `action: start/stop/restart/status` |
| POST | `/api/v1/harbor/project` | 项目管理 `{action: list/create/delete, project}` |
| POST | `/api/v1/harbor/repository` | 仓库管理 `{action: list/delete, project, repository}` |
| POST | `/api/v1/harbor/artifact` | artifact 管理 `{action: list/delete, project, repository, reference}` |

凭证经环境变量 `HARBOR_ADMIN_USER`/`HARBOR_ADMIN_PASSWORD` 注入。

### 监控系统兼容 API（Zabbix / 夜莺 / SkyWalking）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/monitor/{deviceID}` | 监控系统状态 |
| POST | `/api/v1/monitor/deploy` | 部署 `{type, mode, version}` |
| POST | `/api/v1/monitor/{type}/{action}` | 启停 `action: start/stop/restart/status` |
| POST | `/api/v1/monitor/zabbix/host` | Zabbix 主机 `{action: list/create/delete, host, hostIP}` |
| POST | `/api/v1/monitor/zabbix/item` | Zabbix 监控项检索 `{host, search}` |
| POST | `/api/v1/monitor/nightingale/query` | 夜莺查询（PromQL 兼容）`{query, start, end, step}` |
| POST | `/api/v1/monitor/skywalking/trace` | SkyWalking 链路 `{traceID, serviceID}`（GraphQL） |

### 内核运维 API（Kernel）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/kernel/{deviceID}` | 内核信息（版本/OS/架构） |
| POST | `/api/v1/kernel/param` | sysctl `{action: query/set, name, value}`（set 持久化 `/etc/sysctl.d/99-opsmesh.conf`） |
| POST | `/api/v1/kernel/module` | 模块 `{action: list/load/unload, name}`（load 持久化 `/etc/modules-load.d/`） |
| POST | `/api/v1/kernel/upgrade` | 内核升级 `{action: list/install, version}` |
| POST | `/api/v1/kernel/grub` | GRUB `{action: list/set-default, index}` |

### 安全运维 API（CVE / 基线 / 组件更新）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/security/{deviceID}` | 安全态势（OS/内核/主机名） |
| POST | `/api/v1/security/scan` | 漏洞扫描 `{cve?}`（yum/dnf updateinfo --security；按 CVE 检索） |
| POST | `/api/v1/security/baseline` | 基线检查/修复 `{fix: bool, ruleIDs?: []}`（14 条 CIS 规则；修复为内置映射脚本） |
| POST | `/api/v1/security/patch` | 组件更新 `{action: check/update, packages?: [], securityOnly?: bool}` |
| POST | `/api/v1/security/rollback` | 更新回滚 `{transactionID}`（yum history undo） |

### 虚拟化 API（KVM / vSphere / OpenStack / Proxmox）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/virt/{deviceID}` | 虚拟化平台状态 |
| POST | `/api/v1/virt/deploy` | 部署/配置 `{type, mode: host/client}` |
| POST | `/api/v1/virt/{type}/{action}` | 平台启停/连接测试 `action: start/stop/restart/status` |
| POST | `/api/v1/virt/{type}/vm` | VM 管理 `{action: list/start/stop/restart/delete, name}` |
| POST | `/api/v1/virt/{type}/snapshot` | 快照 `{action: list/create/revert/delete, name, snapshot}`（kvm/proxmox） |

### Ansible 自动化 API

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/ansible/{deviceID}` | Ansible 状态 |
| POST | `/api/v1/ansible/deploy` | 安装 ansible-core |
| POST | `/api/v1/ansible/adhoc` | ad-hoc `{pattern, module, args}`（模块白名单） |
| POST | `/api/v1/ansible/playbook` | playbook `{action: run/check/syntax, name, content?}`（写入 `/etc/ansible/playbooks/`） |
| POST | `/api/v1/ansible/inventory` | inventory `{action: list/sync, hosts?}` |

### K8s 一键部署 API（kubeadm / kind / k3s）

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v1/k8s/provision` | 部署集群 `{tool, mode, version, clusterName, podCIDR, nodes}` |
| POST | `/api/v1/k8s/provision/lifecycle` | 集群启停/删除 `{tool, action: start/stop/delete/status, clusterName}` |
| POST | `/api/v1/k8s/provision/join` | 加入节点 `{tool, role, masterAddr, token, certHash}` |
| POST | `/api/v1/k8s/provision/kubeconfig` | 导出 kubeconfig `{tool, clusterName}` |

（与「K8s 管理 API」不同：此处为"从零部署/引导集群"，K8s 管理 API 为"连接与管理已有集群"。）

### 环境依赖 API（运行时 / fd-limit / IPVS）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/v1/env/{deviceID}` | 环境查询（运行时版本 + fd-limit） |
| POST | `/api/v1/env/install` | 安装运行时 `{type: java/nodejs/python2/python3/go, version}` |
| POST | `/api/v1/env/{type}/version` | 版本查询 |
| POST | `/api/v1/env/fdlimit` | fd-limit `{action: query/set, limit}` |
| POST | `/api/v1/env/ipvs` | IPVS `{action: list/add/del, vip, port, protocol}` |

### SSH 互信 API

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v1/ssh-trust/keygen` | 生成密钥对 `{user, keyType: ed25519/rsa/ecdsa}`（已存在幂等跳过，输出公钥） |
| POST | `/api/v1/ssh-trust/authorize` | 分发公钥 `{user, publicKey}`（严格格式校验，幂等写入 authorized_keys） |
| POST | `/api/v1/ssh-trust/revoke` | 撤销公钥 `{user, publicKey}` |
| POST | `/api/v1/ssh-trust/list` | 授权清单（指纹 + 本机公钥 + known_hosts 计数） |
| POST | `/api/v1/ssh-trust/test` | 免密测试 `{user, host, port}`（BatchMode，5s 超时） |

### NTP 时间同步 API

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v1/ntp/status` | 时间状态（timedatectl + chronyc tracking/sources） |
| POST | `/api/v1/ntp/sync` | 立即校时（chronyc makestep / ntpdate 回退） |
| POST | `/api/v1/ntp/config` | 时间源配置 `{servers: []}`（drop-in + 重启 chronyd） |
| POST | `/api/v1/ntp/timezone` | 时区 `{timezone}`（如 Asia/Shanghai） |
| POST | `/api/v1/ntp/deploy` | 时间服务端部署 `{servers: [], allowCIDR}`（allow 网段 + 防火墙放行） |
| POST | `/api/v1/ntp/service` | 服务管理 `{service: status/start/stop/restart}` |

### DNS 服务 API（bind / dnsmasq）

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v1/dns/status` | 服务与托管记录状态 `{zone}` |
| POST | `/api/v1/dns/deploy` | 部署 `{type: bind/dnsmasq, zone, forwarders: []}` |
| POST | `/api/v1/dns/record` | 记录管理 `{type, op: list/add/delete, zone, name, recordType: A/AAAA/CNAME/MX/TXT, value, ttl}`（托管文件 + 语法校验 + 失败回滚） |
| POST | `/api/v1/dns/query` | 解析测试 `{name, recordType, server}`（dig/nslookup） |
| POST | `/api/v1/dns/service` | 服务管理 `{service: status/start/stop/restart}` |

### 文件共享 API（NFS / Samba / vsftpd）

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/v1/fileshare/status` | 服务与托管共享状态 |
| POST | `/api/v1/fileshare/deploy` | 部署 `{type: nfs/samba/vsftpd, anonymousOK?}` |
| POST | `/api/v1/fileshare/share` | 共享管理 `{type, op: list/add/delete, name, path, options}`（NFS 导出/Samba 共享段，校验回滚） |
| POST | `/api/v1/fileshare/mount` | NFS 挂载 `{op: list/mount/umount, server, exportPath, mountPoint, mountOpts}`（fstab 持久化） |
| POST | `/api/v1/fileshare/service` | 服务管理 `{type, service: status/start/stop/restart}` |

### 通用结果约定

以上执行类接口统一返回 `Task`（`{id, state, ...}`）。任务由目标 agent 异步拉取执行，输出经 `GET /api/v1/tasks/{id}/result` 获取（stdout/stderr/exitCode）。前端「基础设施运维台」（`/infra-console`）按统一动作目录（`web/enterprise/src/api/infra-ops.js`，21 个 domain）动态渲染表单并展示结果。

---

## gRPC API

gRPC 服务监听 9090 端口（JSON codec），agent 通过此通道注册/心跳/拉任务/上报/取消。

### 服务 opsmesh.v1.Registration

| 方法 | 请求 | 响应 | 说明 |
|------|------|------|------|
| `Register` | `{hostname, segment, tenantID, installToken, os, arch}`（`proto.AgentInfo`） | `{agentID, controlConfig, secret}`（`RegisterResp`） | 注册 agent；携带 installToken 时可自动纳管候选设备 |
| `Heartbeat` | `{agentID, status, load, cmdbReport?, metrics?}`（`HeartbeatReq`） | `{}`（`Empty`） | 上报在线状态与负载（每 10s） |
| `PullTasks` | `{agentID}`（`PullTasksReq`） | `{tasks: []Task}`（`PullTasksResp`） | 原子领取下一条 pending 任务（多副本安全） |
| `ReportResult` | `{taskID, agentID, exitCode, stdout, stderr, durationMs, finishedAt, claimEpoch}`（`proto.TaskResult`） | `{}`（`Empty`） | 上报任务执行结果（成功/失败/重试/死信） |
| `CancelTask` | `{taskID, tenantID}`（`CancelTaskReq`，无 agent 字段） | `{}`（`Empty`） | 取消指定任务（服务端按租户隔离） |
| `PollCancels` | `{agentID}`（`PollCancelsReq`） | `{cancelledTaskIDs: []}`（`PollCancelsResp`） | agent 轮询本机被取消的任务 ID（每 2s） |
| `ReportLogs` | `{report: {agentID, logName, lines[], collectedAt}}`（`ReportLogsReq`，`proto.LogReport`） | `{}`（`Empty`） | agent 上报任务执行日志（日志采集，含 timestamp/level/message） |

说明：字段名以 JSON codec（默认传输路径，`internal/grpcx`）实际序列化的 Go JSON tag 为准（camelCase）。proto IDL（`proto/opsmesh/v1/registration.proto`，protobuf codec 灰度路径）中为 snake_case（`agent_id` 等），由 `grpcx.*ToProto/Legacy` 防腐层互转，两条路径并行兼容。

### gRPC 安全

- **TLS/mTLS**：`--tls-cert` / `--tls-key` / `--client-ca` 启用服务端证书与客户端证书校验
- **HMAC 签名**：`--grpc-require-signature=true` 时 agent 请求须携带 `agent-signature` / `agent-timestamp` metadata（HMAC-SHA256(secret, timestamp + agentID)，密钥为注册时下发的 secret 或 `--grpc-signature-key` 预共享密钥），时间戳偏差 ±5min 防重放
- **Recovery 拦截器**：`grpcRecoveryInterceptor` 捕获 handler panic，返回 `codes.Internal`，单处 panic 不拖垮整个控制面