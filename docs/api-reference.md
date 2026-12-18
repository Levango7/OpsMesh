# OpsMesh Control Plane API Reference (Auto-Generated)

**Generated from**: `docs/api/openapi.yaml`
**Generated at**: 2026-12-11 13:37:18
**OpenAPI Version**: 3.0.3

## API Info

- **Title**: OpsMesh Control Plane API
- **Version**: 1.0.0
- **Description**: OpsMesh 控制面 REST API 规范。
涵盖设备管理、任务编排、告警、CMDB、日志、部署、工作流、AIOps、
联邦、认证授权、系统运维、中间件、数据库、网络、安全、K8s 等核心运维能力。

- **Contact**: OpsMesh Team <opsmesh@example.com>

## Servers

- **本地开发环境**: `http://localhost:8080`
- **生产环境**: `https://api.opsmesh.example.com`
- **集群内部访问**: `http://controlplane:8080`

## Tags

- **health**: 健康检查与版本信息
- **devices**: 设备管理
- **agents**: Agent 管理
- **tasks**: 任务编排与批量操作
- **alerts**: 告警管理
- **events**: 实时事件流
- **admin**: 管理员诊断与配置
- **audits**: 审计日志
- **cmdb**: CMDB 配置管理
- **logs**: 日志检索
- **deploys**: 部署中心
- **workflows**: 作业编排
- **aiops**: AIOps 智能运维
- **federation**: 联邦管理
- **auth**: 认证授权
- **users**: 用户管理
- **roles**: 角色管理
- **permissions**: 权限管理
- **os-templates**: OS 模板管理
- **system**: 系统运维操作
- **middleware**: 中间件运维
- **databases**: 数据库运维
- **storage**: 存储运维
- **monitoring**: 监控运维
- **network**: 网络运维
- **security**: 安全运维
- **k8s**: K8s 集群管理
- **alert-rules**: 告警规则引擎
- **helm**: Helm 应用商店
- **batch-canary**: 批量运维与灰度发布
- **schedules**: 定时任务
- **approval**: 审批流
- **automation**: 自动化闭环
- **gateway**: API 网关
- **webhooks**: Webhook 管理
- **scripts**: 自定义脚本
- **tenants**: 租户管理
- **apikeys**: API Key 管理
- **marketplace**: 插件市场
- **billing**: 计费管理
- **platform**: 平台配置与健康
- **secrets**: 密钥管理
- **cloud**: 云账号与云资源
- **quotas**: 资源配额
- **tickets**: 工单管理
- **slos**: SLO 管理
- **traffic**: 流量治理
- **pipeline**: CI/CD 流水线
- **argocd**: ArgoCD 应用管理
- **flux**: Flux 应用管理
- **canary**: 灰度增强
- **config**: 配置管理
- **compliance**: 合规扫描
- **audit**: 审计查询
- **ha**: HA 管理
- **backup**: 灾备恢复
- **metrics**: Prometheus 指标
- **traces**: 链路追踪
- **provision**: 自动纳管
- **enterprise**: 企业版前端

---

## Endpoints

### GET /api/services

**Summary**: 获取服务列表
**Description**: Jaeger 原生查询路径，不带 /api/v1 前缀
**Operation ID**: handleTraceServices
**Tags**: traces

#### Responses

**200**: 服务列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/TraceServiceListResponse`

---

### GET /api/services/

**Summary**: 服务子路径路由
**Description**: {service}/operations
**Operation ID**: handleServiceRoutingSub
**Tags**: traces

#### Responses

**200**: 子路径处理结果

---

### GET /api/traces

**Summary**: 获取追踪列表
**Operation ID**: handleListTraces
**Tags**: traces

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |
| service | query | No | string |  |

#### Responses

**200**: 追踪列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/TraceListResponse`

---

### GET /api/traces/

**Summary**: 追踪子路径路由
**Description**: {traceID}
**Operation ID**: handleTraceRoutingPath
**Tags**: traces

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/admin/config

**Summary**: 配置转储
**Description**: 需 diagnostics:dump 权限，仅 admin 可访问
**Operation ID**: handleAdminConfig
**Tags**: admin
**Security**: bearerAuth

#### Responses

**200**: 配置详情
  - Content-Type: application/json
  - Type: object
**401**: 
**403**: 

---

### GET /api/v1/admin/diagnostics

**Summary**: 诊断包
**Description**: 需 diagnostics:dump 权限
**Operation ID**: handleAdminDiagnostics
**Tags**: admin
**Security**: bearerAuth

#### Responses

**200**: 诊断包下载
  - Content-Type: application/zip
  - Type: string
**401**: 
**403**: 

---

### GET /api/v1/admin/loglevel

**Summary**: 获取当前日志级别
**Operation ID**: handleAdminLogLevelGet
**Tags**: admin
**Security**: bearerAuth

#### Responses

**200**: 当前日志级别
  - Content-Type: application/json
  - Type: object

---

### POST /api/v1/admin/loglevel

**Summary**: 设置日志级别
**Description**: 运行期日志级别开关，需 diagnostics:execute 权限
**Operation ID**: handleAdminLogLevelSet
**Tags**: admin
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| level | string | Yes |  |

#### Responses

**200**: 设置成功
**400**: 
**401**: 
**403**: 

---

### GET /api/v1/admin/service-routing

**Summary**: 服务路由切流可见性
**Description**: 域 → 实际后端 → 启用状态 → 自检结论
**Operation ID**: handleServiceRoutingAdmin
**Tags**: admin
**Security**: bearerAuth

#### Responses

**200**: 路由状态
  - Content-Type: application/json
  - Type: object

---

### GET /api/v1/admin/service-traffic

**Summary**: 服务流量统计
**Description**: 域 → 自启动以来真实请求数
**Operation ID**: handleAdminServiceTraffic
**Tags**: admin
**Security**: bearerAuth

#### Responses

**200**: 流量统计
  - Content-Type: application/json
  - Type: object

---

### GET /api/v1/admin/store-failures

**Summary**: 存储层失败记录
**Description**: 查看被吞掉的写/读错误
**Operation ID**: handleAdminStoreFailures
**Tags**: admin
**Security**: bearerAuth

#### Responses

**200**: 失败记录列表
  - Content-Type: application/json
  - Type: array

---

### GET /api/v1/agents

**Summary**: 获取 Agent 列表
**Operation ID**: handleAgents
**Tags**: agents

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |
| (ref: #/components/parameters/search) | | | | |

#### Responses

**200**: Agent 列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/AgentListResponse`

---

### GET /api/v1/alert-rules

**Summary**: 获取告警规则列表（旧版）
**Operation ID**: handleAlertRules
**Tags**: alert-rules
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 规则列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/AlertRuleListResponse`

---

### POST /api/v1/alert-rules

**Summary**: 创建告警规则（旧版）
**Operation ID**: handleCreateAlertRule
**Tags**: alert-rules
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/AlertRuleCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/alert-rules-engine

**Summary**: 获取告警规则引擎列表（新版）
**Operation ID**: handleAlertRulesEngine
**Tags**: alert-rules
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 规则列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/AlertRuleEngineListResponse`

---

### POST /api/v1/alert-rules-engine

**Summary**: 创建告警规则引擎（新版）
**Operation ID**: handleCreateAlertRuleEngine
**Tags**: alert-rules
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/AlertRuleEngineCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/alert-rules-engine/

**Summary**: 告警规则引擎子路径路由
**Description**: 处理 {id} GET/PUT/DELETE
**Operation ID**: handleAlertRuleEngineRouting
**Tags**: alert-rules
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/alert-rules/

**Summary**: 告警规则子路径路由（旧版）
**Description**: 处理 {id} DELETE
**Operation ID**: handleAlertRuleRouting
**Tags**: alert-rules
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/alert-silences

**Summary**: 获取静默规则列表
**Operation ID**: handleAlertSilences
**Tags**: alert-rules
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 静默规则列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/AlertSilenceListResponse`

---

### POST /api/v1/alert-silences

**Summary**: 创建静默规则
**Operation ID**: handleCreateAlertSilence
**Tags**: alert-rules
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/AlertSilenceCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/alert-silences/

**Summary**: 静默规则子路径路由
**Description**: 处理 {id} DELETE
**Operation ID**: handleAlertSilenceRouting
**Tags**: alert-rules
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/alerts

**Summary**: 获取活跃告警列表
**Operation ID**: handleAlerts
**Tags**: alerts

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |
| (ref: #/components/parameters/search) | | | | |

#### Responses

**200**: 活跃告警列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/AlertListResponse`

---

### GET /api/v1/alerts/

**Summary**: 告警子路径路由
**Description**: 处理 {id}/ack、{id}/silence 等子路径
**Operation ID**: handleAlertRouting
**Tags**: alerts

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/apikeys

**Summary**: 获取 API Key 列表
**Operation ID**: handleAPIKeys
**Tags**: apikeys
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: API Key 列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/APIKeyListResponse`

---

### POST /api/v1/apikeys

**Summary**: 创建 API Key
**Operation ID**: handleCreateAPIKey
**Tags**: apikeys
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/APIKeyCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/apikeys/

**Summary**: API Key 子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/enable|disable
**Operation ID**: handleAPIKeyRouting
**Tags**: apikeys
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/approval/flows

**Summary**: 获取审批流列表
**Operation ID**: handleApprovalFlows
**Tags**: approval
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 审批流列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/ApprovalFlowListResponse`

---

### POST /api/v1/approval/flows

**Summary**: 创建审批流
**Operation ID**: handleCreateApprovalFlow
**Tags**: approval
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ApprovalFlowCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/approval/flows/

**Summary**: 审批流子路径路由
**Description**: 处理 {id} GET/PUT/DELETE
**Operation ID**: handleApprovalFlowRouting
**Tags**: approval
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/approval/pending

**Summary**: 获取待我审批列表
**Operation ID**: handleApprovalPending
**Tags**: approval
**Security**: bearerAuth

#### Responses

**200**: 待审批列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/ApprovalPendingListResponse`

---

### GET /api/v1/approval/requests

**Summary**: 获取审批请求列表
**Operation ID**: handleApprovalRequests
**Tags**: approval
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 请求列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/ApprovalRequestListResponse`

---

### POST /api/v1/approval/requests

**Summary**: 提交审批请求
**Operation ID**: handleCreateApprovalRequest
**Tags**: approval
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ApprovalRequestCreateRequest`

#### Responses

**201**: 提交成功

---

### GET /api/v1/approval/requests/

**Summary**: 审批请求子路径路由
**Description**: 处理 {id} GET、{id}/approve|reject|cancel|history
**Operation ID**: handleApprovalRequestRouting
**Tags**: approval
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/argocd/apps

**Summary**: 获取 ArgoCD 应用列表
**Operation ID**: handleArgoCDApps
**Tags**: argocd
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 应用列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/ArgoCDAppListResponse`

---

### POST /api/v1/argocd/apps

**Summary**: 创建 ArgoCD 应用
**Operation ID**: handleCreateArgoCDApp
**Tags**: argocd
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ArgoCDAppCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/argocd/apps/

**Summary**: ArgoCD 应用子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/sync
**Operation ID**: handleArgoCDApp
**Tags**: argocd
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/audit/events

**Summary**: 查询审计事件
**Operation ID**: handleAuditEvents
**Tags**: audit
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |
| (ref: #/components/parameters/startTime) | | | | |
| (ref: #/components/parameters/endTime) | | | | |
| (ref: #/components/parameters/userId) | | | | |
| (ref: #/components/parameters/action) | | | | |

#### Responses

**200**: 审计事件列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/AuditEventListResponse`

---

### GET /api/v1/audit/export

**Summary**: 导出审计日志
**Operation ID**: handleAuditExport
**Tags**: audit
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/startTime) | | | | |
| (ref: #/components/parameters/endTime) | | | | |

#### Responses

**200**: 导出文件
  - Content-Type: application/json
  - Type: object

---

### GET /api/v1/audit/high-risk

**Summary**: 高风险审计专项查询
**Operation ID**: handleHighRiskAudits
**Tags**: audit
**Security**: bearerAuth

#### Responses

**200**: 高风险审计列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/HighRiskAuditListResponse`

---

### GET /api/v1/audit/verify

**Summary**: 校验审计哈希链
**Description**: P1-3 防篡改
**Operation ID**: handleAuditVerify
**Tags**: audit
**Security**: bearerAuth

#### Responses

**200**: 校验结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/AuditVerifyResponse`

---

### GET /api/v1/audits

**Summary**: 审计检索
**Operation ID**: handleAudits
**Tags**: audits
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |
| (ref: #/components/parameters/startTime) | | | | |
| (ref: #/components/parameters/endTime) | | | | |
| (ref: #/components/parameters/userId) | | | | |
| (ref: #/components/parameters/action) | | | | |

#### Responses

**200**: 审计记录列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/AuditListResponse`
**401**: 
**403**: 

---

### POST /api/v1/auth/change-password

**Summary**: 修改密码
**Description**: 安全债：预置弱口令强制改密
**Operation ID**: handleAuthChangePassword
**Tags**: auth
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| oldPassword | string | Yes |  |
| newPassword | string | Yes |  |
#### Responses

**200**: 修改成功
**400**: 

**401**: 

---

### POST /api/v1/auth/2fa/enroll

**Summary**: 2FA 绑定开始（TOTP，opt-in）
**Description**: 登录态生成 TOTP 密钥落 pending（不启用），返回一次性 otpauth URI 与 secret（此后不再回传）。实现面在 auth-svc；控制面按切流名册转发。已启用时 409。
**Operation ID**: handleTOTPEnroll
**Tags**: auth
**Security**: bearerAuth

#### Responses

**200**: `{otpauthUri, secret, issuer, account}`
**401**: 未认证
**403**: insufficient permissions
**409**: totp already enabled
**501**: 控制面未配置 auth-svc 对侧（本面不提供）

---

### POST /api/v1/auth/2fa/activate

**Summary**: 2FA 绑定激活
**Description**: 提交一个有效码（对照 pending 密钥）才启用 2FA。
**Operation ID**: handleTOTPActivate
**Tags**: auth
**Security**: bearerAuth

#### Request Body

Content-Type: application/json

**Schema**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| code | string | Yes | 认证器当前 6 位码 |

#### Responses

**200**: `{status: "enabled"}`
**400**: 无 pending / 码错
**401**: 未认证

---

### POST /api/v1/auth/2fa/disable

**Summary**: 2FA 关闭
**Description**: 自服务需当前密码+有效 TOTP 码；持 user:write 的管理员可用 body {userID} 关闭任意用户（救援通道，审计留痕）。
**Operation ID**: handleTOTPDisable
**Tags**: auth
**Security**: bearerAuth

#### Request Body

Content-Type: application/json

**Schema**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| password | string | See desc | 自服务必填 |
| code | string | See desc | 已启用时自服务必填 |
| userID | string | No | 管理员路径目标用户 |

#### Responses

**200**: `{status: "disabled"}`
**401**: 密码或码错
**403**: insufficient permissions
**404**: user not found

---

### POST /api/v1/auth/2fa/verify

**Summary**: 2FA 登录验证（换会话）
**Description**: TOTPEnabled 用户登录时口令通过后收到 403 + {2faRequired, challengeToken}（120s、单次有效）；凭码换会话，响应形状与登录成功一致（双 HttpOnly Cookie + user）。错码计入账号锁定计数。
**Operation ID**: handleTOTPVerify
**Tags**: auth

#### Request Body

Content-Type: application/json

**Schema**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| challengeToken | string | Yes | 登录挑战 token |
| code | string | Yes | 认证器当前 6 位码 |

#### Responses

**200**: 登录成功（同 /auth/login 形状）
**401**: 挑战无效/过期或码错
**429**: 限流

---

### POST /api/v1/auth/login

**Summary**: 用户登录
**Operation ID**: handleAuthLogin
**Tags**: auth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/AuthLoginRequest`

#### Responses

**200**: 登录成功，设置 HttpOnly Cookie
  - Content-Type: application/json
  - Schema: `#/components/schemas/AuthResponse`
**400**: 
**401**: 

> **双轨差异（TD-60 A-4，2026-12-17 定版：有意设计）**：controlplane 入口的登录体带
> `token`（Bearer JWT）；双轨的 auth-svc 入口（`AUTH_SVC_PROXY_ENABLED` 名册用户）
> 登录体**不含 token**，会话仅经 `opsmesh_at`/`opsmesh_rt` HttpOnly Cookie 下发。
> 依赖 Bearer/脚本直连的客户端在名册命中期间需改用 Cookie 会话或走 controlplane
> 入口（切流 100% 后 controlplane 登录入口保留 cutover router 转发，行为同 auth-svc）。

---

### POST /api/v1/auth/logout

**Summary**: 用户登出
**Description**: 清除 HttpOnly Cookie
**Operation ID**: handleAuthLogout
**Tags**: auth

#### Responses

**200**: 登出成功

---

### GET /api/v1/auth/me

**Summary**: 获取当前登录用户
**Operation ID**: handleAuthMe
**Tags**: auth

#### Responses

**200**: 当前用户
  - Content-Type: application/json
  - Schema: `#/components/schemas/User`
**401**: 

---

### POST /api/v1/auth/refresh

**Summary**: 刷新访问令牌
**Description**: 双 Cookie：rt 静默换新 at+rt（旋转）
**Operation ID**: handleAuthRefresh
**Tags**: auth

#### Responses

**200**: 刷新成功
  - Content-Type: application/json
  - Schema: `#/components/schemas/AuthResponse`
**401**: 

---

### POST /api/v1/auth/register

**Summary**: 用户注册
**Operation ID**: handleAuthRegister
**Tags**: auth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/AuthRegisterRequest`

#### Responses

**201**: 注册成功
  - Content-Type: application/json
  - Schema: `#/components/schemas/AuthResponse`
**400**: 

---

### GET /api/v1/automation/executions

**Summary**: 获取自动化执行历史
**Operation ID**: handleAutomationExecutions
**Tags**: automation
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 执行历史
  - Content-Type: application/json
  - Schema: `#/components/schemas/AutomationExecutionListResponse`

---

### GET /api/v1/automation/executions/

**Summary**: 自动化执行子路径路由
**Description**: 处理 {id} GET
**Operation ID**: handleAutomationExecutionRouting
**Tags**: automation
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/automation/rules

**Summary**: 获取自动化规则列表
**Operation ID**: handleAutomationRules
**Tags**: automation
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 规则列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/AutomationRuleListResponse`

---

### POST /api/v1/automation/rules

**Summary**: 创建自动化规则
**Operation ID**: handleCreateAutomationRule
**Tags**: automation
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/AutomationRuleCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/automation/rules/

**Summary**: 自动化规则子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/enable|disable|test POST
**Operation ID**: handleAutomationRuleRouting
**Tags**: automation
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### DELETE /api/v1/backup/

**Summary**: 删除备份
**Description**: 子路径 {id} DELETE
**Operation ID**: handleBackupDeleteRouting
**Tags**: backup
**Security**: bearerAuth

#### Responses

**200**: 删除成功

---

### POST /api/v1/backup/create

**Summary**: 创建备份
**Operation ID**: handleBackupCreate
**Tags**: backup
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/BackupCreateRequest`

#### Responses

**200**: 备份创建成功
  - Content-Type: application/json
  - Schema: `#/components/schemas/BackupCreateResponse`

---

### GET /api/v1/backup/list

**Summary**: 列出备份
**Operation ID**: handleBackupList
**Tags**: backup
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 备份列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/BackupListResponse`

---

### POST /api/v1/backup/restore

**Summary**: 恢复备份
**Operation ID**: handleBackupRestore
**Tags**: backup
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/BackupRestoreRequest`

#### Responses

**200**: 恢复成功

---

### GET /api/v1/billing/invoices

**Summary**: 获取发票列表
**Operation ID**: handleBillingInvoices
**Tags**: billing
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 发票列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/BillingInvoiceListResponse`

---

### GET /api/v1/billing/invoices/

**Summary**: 发票子路径路由
**Description**: 处理 {id} GET
**Operation ID**: handleBillingInvoiceRouting
**Tags**: billing
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/billing/plans

**Summary**: 获取计费方案列表
**Operation ID**: handleBillingPlans
**Tags**: billing
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 方案列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/BillingPlanListResponse`

---

### POST /api/v1/billing/plans

**Summary**: 创建计费方案
**Operation ID**: handleCreateBillingPlan
**Tags**: billing
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/BillingPlanCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/billing/plans/

**Summary**: 计费方案子路径路由
**Description**: 处理 {id} GET/PUT/DELETE
**Operation ID**: handleBillingPlanRouting
**Tags**: billing
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/billing/subscriptions

**Summary**: 获取订阅列表
**Operation ID**: handleBillingSubscriptions
**Tags**: billing
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 订阅列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/BillingSubscriptionListResponse`

---

### POST /api/v1/billing/subscriptions

**Summary**: 创建订阅
**Operation ID**: handleCreateBillingSubscription
**Tags**: billing
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/BillingSubscriptionCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/billing/subscriptions/

**Summary**: 订阅子路径路由
**Description**: 处理 {id} GET/PUT/DELETE
**Operation ID**: handleBillingSubscriptionRouting
**Tags**: billing
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/billing/usage

**Summary**: 获取资源用量统计
**Operation ID**: handleBillingUsage
**Tags**: billing
**Security**: bearerAuth

#### Responses

**200**: 用量统计
  - Content-Type: application/json
  - Schema: `#/components/schemas/BillingUsageResponse`

---

### POST /api/v1/bot/command

**Summary**: ChatOps 命令执行
**Operation ID**: handleBotCommand
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/BotCommandRequest`

#### Responses

**200**: 命令执行结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/BotCommandResponse`

---

### GET /api/v1/bot/history

**Summary**: 获取命令历史
**Operation ID**: handleBotHistory
**Tags**: system
**Security**: bearerAuth

#### Responses

**200**: 历史记录
  - Content-Type: application/json
  - Schema: `#/components/schemas/BotHistoryResponse`

---

### GET /api/v1/bot/platforms

**Summary**: 获取平台列表
**Operation ID**: handleBotPlatforms
**Tags**: system
**Security**: bearerAuth

#### Responses

**200**: 平台列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/BotPlatformListResponse`

---

### GET /api/v1/bot/quick-commands

**Summary**: 获取快捷命令
**Operation ID**: handleBotQuickCommands
**Tags**: system
**Security**: bearerAuth

#### Responses

**200**: 快捷命令列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/BotQuickCommandListResponse`

---

### GET /api/v1/canary/

**Summary**: 灰度增强子路径路由
**Description**: 处理 {id}/traffic-split、{id}/metrics
**Operation ID**: handleCanaryEnhance
**Tags**: canary
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/cloud-accounts

**Summary**: 获取云账号列表
**Operation ID**: handleCloudAccountsGet
**Tags**: cloud
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 云账号列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/CloudAccountListResponse`

---

### POST /api/v1/cloud-accounts

**Summary**: 创建云账号
**Operation ID**: handleCloudAccountsPost
**Tags**: cloud
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/CloudAccountCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/cloud-accounts/

**Summary**: 云账号子路径路由
**Description**: 处理 {id}、{id}/sync、{id}/test、{id}/regions
**Operation ID**: handleCloudAccountRouting
**Tags**: cloud
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/cloud-resources

**Summary**: 获取云资源列表
**Description**: 可按 accountID/resourceType 过滤
**Operation ID**: handleListCloudResources
**Tags**: cloud
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |
| accountID | query | No | string |  |
| resourceType | query | No | string |  |

#### Responses

**200**: 云资源列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/CloudResourceListResponse`

---

### POST /api/v1/cloud-resources

**Summary**: 创建云资源
**Operation ID**: handleCreateCloudResource
**Tags**: cloud
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/CloudResourceCreateRequest`

#### Responses

**201**: 创建成功

---

### DELETE /api/v1/cloud-resources/

**Summary**: 删除云资源
**Operation ID**: handleDeleteCloudResource
**Tags**: cloud
**Security**: bearerAuth

#### Responses

**200**: 删除成功

---

### PUT /api/v1/cloud-resources/

**Summary**: 同步云资源标签
**Operation ID**: handleSyncCloudResourceTags
**Tags**: cloud
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/CloudResourceTagsRequest`

#### Responses

**200**: 同步成功

---

### GET /api/v1/cmdb/changes

**Summary**: 获取 CMDB 变更列表
**Operation ID**: handleCMDBChanges
**Tags**: cmdb
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 变更列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/CMDBChangeListResponse`

---

### POST /api/v1/cmdb/changes

**Summary**: 提交变更申请
**Operation ID**: handleCreateCMDBChange
**Tags**: cmdb
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/CMDBChangeCreateRequest`

#### Responses

**201**: 申请已提交

---

### GET /api/v1/cmdb/changes/

**Summary**: CMDB 变更子路径路由
**Description**: 处理 {id} GET、{id}/approve|reject POST
**Operation ID**: handleCMDBChangeRouting
**Tags**: cmdb
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### POST /api/v1/cmdb/collect

**Summary**: 手动触发全量采集
**Operation ID**: handleCMDBCollect
**Tags**: cmdb
**Security**: bearerAuth

#### Responses

**200**: 采集结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/CMDBCollectResponse`

---

### GET /api/v1/compliance/reports

**Summary**: 获取合规报告列表
**Operation ID**: handleComplianceReports
**Tags**: compliance
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 报告列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/ComplianceReportListResponse`

---

### GET /api/v1/compliance/reports/

**Summary**: 合规报告子路径路由
**Description**: 处理 {id} GET
**Operation ID**: handleComplianceReportRouting
**Tags**: compliance
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/compliance/rules

**Summary**: 获取合规规则列表
**Operation ID**: handleComplianceRules
**Tags**: compliance
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 规则列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/ComplianceRuleListResponse`

---

### POST /api/v1/compliance/rules

**Summary**: 创建合规规则
**Operation ID**: handleCreateComplianceRule
**Tags**: compliance
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ComplianceRuleCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/compliance/rules/

**Summary**: 合规规则子路径路由
**Description**: 处理 {id} GET
**Operation ID**: handleComplianceRuleRouting
**Tags**: compliance
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### POST /api/v1/compliance/scan

**Summary**: 执行合规扫描
**Operation ID**: handleComplianceScan
**Tags**: compliance
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ComplianceScanRequest`

#### Responses

**200**: 扫描结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/ComplianceScanResponse`

---

### POST /api/v1/config/canary

**Summary**: 配置灰度发布
**Operation ID**: handleConfigCanary
**Tags**: config
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ConfigCanaryRequest`

#### Responses

**200**: 发布成功

---

### POST /api/v1/config/hotpush

**Summary**: 配置热推送
**Operation ID**: handleConfigHotpush
**Tags**: config
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ConfigHotpushRequest`

#### Responses

**200**: 推送成功

---

### GET /api/v1/config/versions

**Summary**: 获取配置版本历史
**Operation ID**: handleConfigVersions
**Tags**: config
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 版本历史
  - Content-Type: application/json
  - Schema: `#/components/schemas/ConfigVersionListResponse`

---

### GET /api/v1/devices

**Summary**: 获取设备列表
**Operation ID**: handleDevices
**Tags**: devices

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |
| (ref: #/components/parameters/search) | | | | |

#### Responses

**200**: 设备列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/DeviceListResponse`

---

### POST /api/v1/devices

**Summary**: 创建设备
**Operation ID**: handleCreateDevice
**Tags**: devices

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/DeviceCreateRequest`

#### Responses

**201**: 创建成功
  - Content-Type: application/json
  - Schema: `#/components/schemas/Device`
**400**: 
**401**: 
**403**: 

---

### GET /api/v1/devices/

**Summary**: 设备子路径路由
**Description**: 处理 {id} DELETE 退役、{id}/provision 等子路径
**Operation ID**: handleDeviceRouting
**Tags**: devices

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/events/stream

**Summary**: SSE 实时事件流
**Description**: 替代 5s 轮询的 Server-Sent Events 端点
**Operation ID**: handleEventsStream
**Tags**: events

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| types | query | No | string | 事件类型过滤，逗号分隔 |

#### Responses

**200**: 事件流
  - Content-Type: text/event-stream
  - Type: string

---

### GET /api/v1/federation/devices

**Summary**: 获取联邦设备列表
**Operation ID**: handleFederationDevices
**Tags**: federation
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 联邦设备列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/FederationDeviceListResponse`

---

### POST /api/v1/federation/forward/device-op

**Summary**: 转发设备操作到联邦对端
**Description**: 退役/纳管/指标/系统/netsec/cmdb-discover
**Operation ID**: handleFederationForwardDeviceOp
**Tags**: federation
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/FederationForwardDeviceOpRequest`

#### Responses

**200**: 转发成功

---

### POST /api/v1/federation/forward/task

**Summary**: 转发任务到联邦对端
**Operation ID**: handleFederationForwardTask
**Tags**: federation
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/FederationForwardTaskRequest`

#### Responses

**200**: 转发成功

---

### GET /api/v1/federation/peers

**Summary**: 获取联邦对端列表
**Operation ID**: handleFederationPeers
**Tags**: federation
**Security**: bearerAuth

#### Responses

**200**: 对端列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/FederationPeerListResponse`

---

### GET /api/v1/federation/tasks/

**Summary**: 联邦任务子路径路由
**Description**: 处理 {taskID} GET 查询任务状态
**Operation ID**: handleFederationTaskRouting
**Tags**: federation
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/flux/apps

**Summary**: 获取 Flux 应用列表
**Operation ID**: handleFluxApps
**Tags**: flux
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 应用列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/FluxAppListResponse`

---

### POST /api/v1/flux/apps

**Summary**: 创建 Flux 应用
**Operation ID**: handleCreateFluxApp
**Tags**: flux
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/FluxAppCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/flux/apps/

**Summary**: Flux 应用子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/sync
**Operation ID**: handleFluxApp
**Tags**: flux
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/gateway/routes

**Summary**: 获取网关路由列表
**Operation ID**: handleGatewayRoutes
**Tags**: gateway
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 路由列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/GatewayRouteListResponse`

---

### POST /api/v1/gateway/routes

**Summary**: 创建网关路由
**Operation ID**: handleCreateGatewayRoute
**Tags**: gateway
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/GatewayRouteCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/gateway/routes/

**Summary**: 网关路由子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/enable|disable POST
**Operation ID**: handleGatewayRouteRouting
**Tags**: gateway
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/gateway/stats

**Summary**: 获取网关统计
**Operation ID**: handleGatewayStats
**Tags**: gateway
**Security**: bearerAuth

#### Responses

**200**: 网关统计数据
  - Content-Type: application/json
  - Schema: `#/components/schemas/GatewayStatsResponse`

---

---

### POST /api/v1/ha/failover

**Summary**: 手动切换 Leader
**Operation ID**: handleHAFailover
**Tags**: ha
**Security**: bearerAuth

#### Responses

**501**: Not Implemented
  - Content-Type: application/json
  - Schema:
    type: object
    properties:
      error:
        type: string
        example: ERR_NOT_IMPLEMENTED
    description: 该能力刻意未接线，显式返回 501 以避免假成功

---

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
| `POST /api/v1/deploys/{id}/auto-advance` | 处理器未启用自动推进 | `auto-advance not enabled on this handler` |
| `GET` / `POST /api/v1/deploys/federation` | 联邦未启用 | `federation not enabled` |
| `POST /api/v1/logs` | ES / Loki 后端（按设计只读） | 日志须由 filebeat / promtail / fluent-bit 直推；或把 `log-backend` 配成 `memory` / `sql` |
| `POST /api/v1/ai/agent/execute` | 运行中调用了未接线工具 | 响应带 `notWired`（工具名）与原 `result`；**业务数据不可信**，前端已置灰 |

> TD-60 T-3（2026-12-17）：`POST /api/v1/tasks/{id}/retry` 与 `DELETE /api/v1/tasks/{id}/dead-letter`
> 已不在本清单——task-svc 已补 DLQ retry/purge 真实实现（`POST /api/v1/tasks/{id}/retry` 复位死信
> 重入队；`DELETE /api/v1/tasks/{id}/dead-letter` 删除任务行；`GET /api/v1/tasks/dead-letter` 列表），
> 代理模式转发该实现，不再显式 501（`internal/gates/not_implemented_doc_gate_test.go` 同步摘除两行）。


### GET /api/v1/ha/health

**Summary**: HA 健康检查
**Operation ID**: handleHAHealth
**Tags**: ha
**Security**: bearerAuth

#### Responses

**200**: 健康状态
  - Content-Type: application/json
  - Schema: `#/components/schemas/HAHealthResponse`

---

### GET /api/v1/ha/instances

**Summary**: 获取 HA 实例列表
**Operation ID**: handleHAInstances
**Tags**: ha
**Security**: bearerAuth

#### Responses

**200**: 实例列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/HAInstanceListResponse`

---

### GET /api/v1/ha/status

**Summary**: 获取 HA 状态
**Operation ID**: handleHAStatus
**Tags**: ha
**Security**: bearerAuth

#### Responses

**200**: HA 状态
  - Content-Type: application/json
  - Schema: `#/components/schemas/HAStatusResponse`

---

### GET /api/v1/helm/catalog

**Summary**: 获取预置应用目录
**Operation ID**: handleHelmCatalog
**Tags**: helm
**Security**: bearerAuth

#### Responses

**200**: 应用目录
  - Content-Type: application/json
  - Schema: `#/components/schemas/HelmCatalogResponse`

---

### GET /api/v1/helm/charts/search

**Summary**: 搜索 Chart
**Operation ID**: handleHelmChartSearch
**Tags**: helm
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| q | query | Yes | string |  |

#### Responses

**200**: 搜索结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/HelmChartSearchResponse`

---

### GET /api/v1/helm/releases

**Summary**: 获取 Helm Release 列表
**Operation ID**: handleHelmReleases
**Tags**: helm
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: Release 列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/HelmReleaseListResponse`

---

### POST /api/v1/helm/releases

**Summary**: 创建 Helm Release
**Operation ID**: handleCreateHelmRelease
**Tags**: helm
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/HelmReleaseCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/helm/releases/

**Summary**: Helm Release 子路径路由
**Description**: 处理 {name} PUT/DELETE、{name}/rollback、{name}/history
**Operation ID**: handleHelmReleaseRouting
**Tags**: helm
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/helm/repos

**Summary**: 获取 Helm 仓库列表
**Operation ID**: handleHelmRepos
**Tags**: helm
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 仓库列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/HelmRepoListResponse`

---

### POST /api/v1/helm/repos

**Summary**: 创建 Helm 仓库
**Operation ID**: handleCreateHelmRepo
**Tags**: helm
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/HelmRepoCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/helm/repos/

**Summary**: Helm 仓库子路径路由
**Description**: 处理 {name} DELETE、{name}/charts GET
**Operation ID**: handleHelmRepoRouting
**Tags**: helm
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/k8s/clusters

**Summary**: 获取 K8s 集群列表
**Operation ID**: handleK8sClusters
**Tags**: k8s
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 集群列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/K8sClusterListResponse`

---

### POST /api/v1/k8s/clusters

**Summary**: 创建 K8s 集群
**Operation ID**: handleCreateK8sCluster
**Tags**: k8s
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/K8sClusterCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/k8s/clusters/

**Summary**: K8s 集群子路径路由
**Description**: 处理 {id} 和 {id}/test
**Operation ID**: handleK8sClusterRouting
**Tags**: k8s
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/license

**Summary**: 商业授权状态
**Description**: 社区版与授权版均可查询，需登录
**Operation ID**: handleLicenseStatus
**Tags**: auth

#### Responses

**200**: 授权状态
  - Content-Type: application/json
  - Schema: `#/components/schemas/LicenseStatus`
**401**: 

---

### GET /api/v1/marketplace/plugins

**Summary**: 获取插件列表
**Operation ID**: handleMarketplacePlugins
**Tags**: marketplace
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 插件列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/PluginListResponse`

---

### GET /api/v1/marketplace/plugins/

**Summary**: 插件子路径路由
**Description**: 处理 {id} GET/DELETE、{id}/install|uninstall|enable|disable
**Operation ID**: handleMarketplacePluginRouting
**Tags**: marketplace
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/me

**Summary**: 获取当前用户信息
**Operation ID**: handleMe
**Tags**: auth

#### Responses

**200**: 当前用户详情
  - Content-Type: application/json
  - Schema: `#/components/schemas/User`
**401**: 

---

### POST /api/v1/middleware/kafka/topic

**Summary**: Kafka Topic 管理
**Operation ID**: handleKafkaTopic
**Tags**: middleware
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/KafkaTopicRequest`

#### Responses

**200**: 操作成功

---

### POST /api/v1/network/connectivity

**Summary**: 批量连通性检测
**Description**: 对每个 target 发起 tcping/ping，同步等待最多 5 秒
**Operation ID**: handleNetworkConnectivity
**Tags**: network
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/NetworkConnectivityRequest`

#### Responses

**200**: 检测结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/NetworkConnectivityResponse`

---

### GET /api/v1/network/devices

**Summary**: 获取网络设备列表
**Operation ID**: handleNetworkDevices
**Tags**: network
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 网络设备列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/NetworkDeviceListResponse`

---

### POST /api/v1/network/devices

**Summary**: 创建网络设备
**Operation ID**: handleCreateNetworkDevice
**Tags**: network
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/NetworkDeviceCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/network/devices/

**Summary**: 网络设备子路径路由
**Description**: 处理 {id} GET/DELETE、{id}/metrics GET、{id}/config POST
**Operation ID**: handleNetworkDeviceRouting
**Tags**: network
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### POST /api/v1/network/diagnose

**Summary**: 发起网络诊断
**Description**: 通过下发 shell task 到指定 agent 执行
**Operation ID**: handleNetworkDiagnose
**Tags**: network
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/NetworkDiagnoseRequest`

#### Responses

**200**: 诊断任务已创建
  - Content-Type: application/json
  - Schema: `#/components/schemas/NetworkDiagnoseResponse`

---

### GET /api/v1/network/diagnose/

**Summary**: 获取诊断结果
**Description**: 子路径 {taskId}
**Operation ID**: handleNetworkDiagnoseResult
**Tags**: network
**Security**: bearerAuth

#### Responses

**200**: 诊断结果

---

### POST /api/v1/network/discover

**Summary**: 网络发现
**Operation ID**: handleNetworkDiscover
**Tags**: network
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/NetworkDiscoverRequest`

#### Responses

**200**: 发现任务已创建

---

### GET /api/v1/network/topology

**Summary**: 获取网络拓扑
**Description**: 结果缓存 5 分钟，?refresh=true 强制刷新
**Operation ID**: handleNetworkTopology
**Tags**: network
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| refresh | query | No | boolean |  |

#### Responses

**200**: 拓扑图数据
  - Content-Type: application/json
  - Schema: `#/components/schemas/NetworkTopologyResponse`

---

### GET /api/v1/network/topology/cache

**Summary**: 获取缓存拓扑
**Description**: 不触发探测，直接返回缓存
**Operation ID**: handleNetworkTopologyCache
**Tags**: network
**Security**: bearerAuth

#### Responses

**200**: 缓存拓扑
  - Content-Type: application/json
  - Schema: `#/components/schemas/NetworkTopologyResponse`

---

### GET /api/v1/notify-channels

**Summary**: 获取通知渠道列表
**Operation ID**: handleNotifyChannels
**Tags**: alert-rules
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 渠道列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/NotifyChannelListResponse`

---

### POST /api/v1/notify-channels

**Summary**: 创建通知渠道
**Operation ID**: handleCreateNotifyChannel
**Tags**: alert-rules
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/NotifyChannelCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/notify-channels/

**Summary**: 通知渠道子路径路由
**Description**: 处理 {id} PUT/DELETE、{id}/test POST
**Operation ID**: handleNotifyChannelRouting
**Tags**: alert-rules
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/notify-templates

**Summary**: 获取通知模板列表
**Operation ID**: handleNotifyTemplates
**Tags**: alert-rules
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 模板列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/NotifyTemplateListResponse`

---

### POST /api/v1/notify-templates

**Summary**: 创建通知模板
**Operation ID**: handleCreateNotifyTemplate
**Tags**: alert-rules
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/NotifyTemplateCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/notify-templates/

**Summary**: 通知模板子路径路由
**Description**: 处理 {id} PUT/DELETE
**Operation ID**: handleNotifyTemplateRouting
**Tags**: alert-rules
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/os-templates

**Summary**: 获取 OS 模板列表
**Operation ID**: handleListOSTemplates
**Tags**: os-templates
**Security**: bearerAuth

#### Responses

**200**: 模板列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/OSTemplateListResponse`

---

### GET /api/v1/os-templates/

**Summary**: OS 模板子路径路由
**Description**: 处理 {id} 和 {id}/execute
**Operation ID**: handleOSTemplateRouting
**Tags**: os-templates
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/permissions

**Summary**: 获取权限列表
**Operation ID**: handlePermissions
**Tags**: permissions
**Security**: bearerAuth

#### Responses

**200**: 权限列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/PermissionListResponse`

---

### GET /api/v1/pipeline/runs

**Summary**: 获取流水线运行列表
**Operation ID**: handlePipelineRuns
**Tags**: pipeline
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 运行列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/PipelineRunListResponse`

---

### GET /api/v1/pipeline/runs/

**Summary**: 流水线运行子路径路由
**Description**: 处理 {id} GET
**Operation ID**: handlePipelineRun
**Tags**: pipeline
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/pipeline/templates

**Summary**: 获取流水线模板列表
**Operation ID**: handlePipelineTemplates
**Tags**: pipeline
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 模板列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/PipelineTemplateListResponse`

---

### POST /api/v1/pipeline/templates

**Summary**: 创建流水线模板
**Operation ID**: handleCreatePipelineTemplate
**Tags**: pipeline
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/PipelineTemplateCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/pipeline/templates/

**Summary**: 流水线模板子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/run
**Operation ID**: handlePipelineTemplate
**Tags**: pipeline
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/platform/config

**Summary**: 获取平台配置
**Operation ID**: handlePlatformConfigGet
**Tags**: platform
**Security**: bearerAuth

#### Responses

**200**: 平台配置
  - Content-Type: application/json
  - Schema: `#/components/schemas/PlatformConfig`

---

### PUT /api/v1/platform/config

**Summary**: 更新平台配置
**Operation ID**: handlePlatformConfigPut
**Tags**: platform
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/PlatformConfig`

#### Responses

**200**: 更新成功

---

### GET /api/v1/platform/health

**Summary**: 平台健康检查
**Operation ID**: handlePlatformHealth
**Tags**: platform
**Security**: bearerAuth

#### Responses

**200**: 健康状态
  - Content-Type: application/json
  - Schema: `#/components/schemas/PlatformHealthResponse`

---

### GET /api/v1/platform/metrics

**Summary**: 平台指标汇总
**Operation ID**: handlePlatformMetrics
**Tags**: platform
**Security**: bearerAuth

#### Responses

**200**: 指标汇总
  - Content-Type: application/json
  - Schema: `#/components/schemas/PlatformMetricsResponse`

---

### POST /api/v1/provision/auto

**Summary**: 触发自动纳管
**Operation ID**: handleAutoProvision
**Tags**: provision
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| cidr | string | No |  |
| credentials | object | No |  |

#### Responses

**200**: 自动纳管已触发
  - Content-Type: application/json
  - Type: object

---

### GET /api/v1/quotas

**Summary**: 获取资源配额
**Operation ID**: handleQuotas
**Tags**: quotas
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 配额列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/QuotaListResponse`

---

### POST /api/v1/quotas

**Summary**: 创建/更新配额
**Operation ID**: handleCreateQuota
**Tags**: quotas
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/QuotaCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/quotas/

**Summary**: 配额子路径路由
**Description**: 处理 {tenantID} GET/PUT/DELETE
**Operation ID**: handleQuotaRouting
**Tags**: quotas
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/roles

**Summary**: 获取角色列表
**Operation ID**: handleRoles
**Tags**: roles
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 角色列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/RoleListResponse`
**401**: 

---

### POST /api/v1/roles

**Summary**: 创建角色
**Operation ID**: handleCreateRole
**Tags**: roles
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/RoleCreateRequest`

#### Responses

**201**: 创建成功
  - Content-Type: application/json
  - Schema: `#/components/schemas/Role`

---

### GET /api/v1/roles/

**Summary**: 角色子路径路由
**Description**: 处理 {id} GET/PUT/DELETE 等
**Operation ID**: handleRoleRouting
**Tags**: roles
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/schedules

**Summary**: 获取定时任务列表
**Operation ID**: handleSchedules
**Tags**: schedules
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 定时任务列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/ScheduleListResponse`

---

### POST /api/v1/schedules

**Summary**: 创建定时任务
**Operation ID**: handleCreateSchedule
**Tags**: schedules
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ScheduleCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/schedules/

**Summary**: 定时任务子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/pause、{id}/resume
**Operation ID**: handleScheduleRouting
**Tags**: schedules
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/scripts

**Summary**: 获取脚本列表
**Operation ID**: handleScripts
**Tags**: scripts
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 脚本列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/ScriptListResponse`

---

### POST /api/v1/scripts

**Summary**: 创建脚本
**Operation ID**: handleCreateScript
**Tags**: scripts
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/ScriptCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/scripts/

**Summary**: 脚本子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/execute|executions
**Operation ID**: handleScriptRouting
**Tags**: scripts
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/secrets/keys

**Summary**: 获取密钥 Key 列表
**Description**: 仅返回名称 + provider
**Operation ID**: handleSecretsKeys
**Tags**: secrets
**Security**: bearerAuth

#### Responses

**200**: Key 列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/SecretsKeysResponse`

---

### GET /api/v1/secrets/status

**Summary**: 获取密钥提供商状态
**Description**: 不返回 Vault token 与密钥值
**Operation ID**: handleSecretsStatus
**Tags**: secrets
**Security**: bearerAuth

#### Responses

**200**: 提供商状态
  - Content-Type: application/json
  - Schema: `#/components/schemas/SecretsStatusResponse`

---

### POST /api/v1/secrets/test

**Summary**: 测试 Vault 连接
**Description**: 做 SSRF 校验
**Operation ID**: handleSecretsTest
**Tags**: secrets
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/SecretsTestRequest`

#### Responses

**200**: 测试结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/SecretsTestResponse`

---

### POST /api/v1/secrets/{key}/rotate

**Summary**: 密钥轮换
**Description**: 密钥轮换 + 访问审计
**Operation ID**: handleRotateSecret
**Tags**: secrets
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| key | path | Yes | string |  |

#### Responses

**200**: 轮换成功
  - Content-Type: application/json
  - Schema: `#/components/schemas/SecretsRotateResponse`

---

### GET /api/v1/slos

**Summary**: 获取 SLO 列表
**Operation ID**: handleSLOs
**Tags**: slos
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: SLO 列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/SLOListResponse`

---

### POST /api/v1/slos

**Summary**: 创建 SLO
**Operation ID**: handleCreateSLO
**Tags**: slos
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/SLOCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/slos/

**Summary**: SLO 子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/status GET
**Operation ID**: handleSLORouting
**Tags**: slos
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### POST /api/v1/system/firewall

**Summary**: 添加防火墙规则
**Operation ID**: handleSystemFirewallAdd
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/FirewallRuleRequest`

#### Responses

**200**: 添加成功

---

### DELETE /api/v1/system/firewall

**Summary**: 删除防火墙规则
**Operation ID**: handleSystemFirewallDelete
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/FirewallRuleRequest`

#### Responses

**200**: 删除成功

---

### GET /api/v1/system/firewall/rules

**Summary**: 查询防火墙规则
**Operation ID**: handleListFirewallRules
**Tags**: system
**Security**: bearerAuth

#### Responses

**200**: 防火墙规则列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/FirewallRuleListResponse`

---

### POST /api/v1/system/groups

**Summary**: 创建系统组
**Operation ID**: handleSystemGroupsCreate
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/SystemGroupRequest`

#### Responses

**200**: 创建成功

---

### DELETE /api/v1/system/groups

**Summary**: 删除系统组
**Operation ID**: handleSystemGroupsDelete
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/SystemGroupRequest`

#### Responses

**200**: 删除成功

---

### POST /api/v1/system/journal

**Summary**: journalctl 查询下发
**Operation ID**: handleSystemJournal
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/JournalQueryRequest`

#### Responses

**200**: 查询结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/JournalQueryResponse`

---

### POST /api/v1/system/packages

**Summary**: 安装/升级包
**Operation ID**: handleSystemPackagesInstall
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/PackageRequest`

#### Responses

**200**: 操作成功

---

### DELETE /api/v1/system/packages

**Summary**: 卸载包
**Operation ID**: handleSystemPackagesRemove
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/PackageRequest`

#### Responses

**200**: 操作成功

---

### POST /api/v1/system/services

**Summary**: 系统服务操作
**Description**: start/stop/restart/enable/disable 等操作
**Operation ID**: handleSystemServices
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/SystemServiceRequest`

#### Responses

**200**: 操作成功

---

### POST /api/v1/system/users

**Summary**: 创建系统用户
**Operation ID**: handleSystemUsersCreate
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/SystemUserRequest`

#### Responses

**200**: 创建成功

---

### DELETE /api/v1/system/users

**Summary**: 删除系统用户
**Operation ID**: handleSystemUsersDelete
**Tags**: system
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/SystemUserRequest`

#### Responses

**200**: 删除成功

---

### GET /api/v1/tasks/batch

**Summary**: 批量任务创建（GET 返回 405）
**Description**: 保持既有行为，GET 方法由 handler 内部返回 405
**Operation ID**: handleBatchCreateTasksGet
**Tags**: tasks

#### Responses

**405**: 方法不允许
  - Content-Type: application/json
  - Schema: `#/components/schemas/ErrorResponse`

---

### POST /api/v1/tasks/batch

**Summary**: 批量创建任务
**Operation ID**: handleBatchCreateTasks
**Tags**: tasks

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/BatchCreateTasksRequest`

#### Responses

**200**: 批量创建结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/BatchCreateTasksResponse`
**400**: 
**401**: 
**403**: 

---

### GET /api/v1/tasks/batch-exec

**Summary**: 批量执行状态查询（GET 返回 405）
**Operation ID**: handleBatchExecGet
**Tags**: batch-canary

#### Responses

**405**: 方法不允许

---

### POST /api/v1/tasks/batch-exec

**Summary**: 批量执行
**Operation ID**: handleBatchExec
**Tags**: batch-canary
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/BatchExecRequest`

#### Responses

**200**: 执行结果
  - Content-Type: application/json
  - Schema: `#/components/schemas/BatchExecResponse`

---

### GET /api/v1/tasks/batch/{id}

**Summary**: 获取批量任务状态
**Operation ID**: handleBatchRouting
**Tags**: batch-canary
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| id | path | Yes | string |  |

#### Responses

**200**: 批量任务状态
  - Content-Type: application/json
  - Schema: `#/components/schemas/BatchStatusResponse`

---

### GET /api/v1/tasks/canary

**Summary**: 灰度发布创建（GET 返回 405）
**Operation ID**: handleCanaryCreateGet
**Tags**: batch-canary

#### Responses

**405**: 方法不允许

---

### POST /api/v1/tasks/canary

**Summary**: 创建灰度发布
**Operation ID**: handleCanaryCreate
**Tags**: batch-canary
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/CanaryCreateRequest`

#### Responses

**201**: 创建成功
  - Content-Type: application/json
  - Schema: `#/components/schemas/CanaryResponse`

---

### GET /api/v1/tasks/canary/{id}

**Summary**: 获取灰度状态
**Operation ID**: handleCanaryRouting
**Tags**: batch-canary
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| id | path | Yes | string |  |

#### Responses

**200**: 灰度状态
  - Content-Type: application/json
  - Schema: `#/components/schemas/CanaryStatusResponse`

---

### POST /api/v1/tasks/canary/{id}/advance

**Summary**: 推进灰度
**Operation ID**: handleCanaryAdvance
**Tags**: batch-canary
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| id | path | Yes | string |  |

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/CanaryAdvanceRequest`

#### Responses

**200**: 推进成功

---

### GET /api/v1/tasks/canary/{id}/metrics

**Summary**: 获取灰度指标
**Operation ID**: handleCanaryMetrics
**Tags**: batch-canary
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| id | path | Yes | string |  |

#### Responses

**200**: 灰度指标
  - Content-Type: application/json
  - Schema: `#/components/schemas/CanaryMetricsResponse`

---

### POST /api/v1/tasks/canary/{id}/traffic-split

**Summary**: 流量分割
**Operation ID**: handleCanaryTrafficSplit
**Tags**: batch-canary
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| id | path | Yes | string |  |

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/CanaryTrafficSplitRequest`

#### Responses

**200**: 分割成功

---

### GET /api/v1/tenants

**Summary**: 获取租户列表
**Operation ID**: handleTenants
**Tags**: tenants
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 租户列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/TenantListResponse`

---

### POST /api/v1/tenants

**Summary**: 创建租户
**Operation ID**: handleCreateTenant
**Tags**: tenants
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/TenantCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/tenants/

**Summary**: 租户子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/suspend|activate
**Operation ID**: handleTenantRouting
**Tags**: tenants
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/tickets

**Summary**: 获取工单列表
**Operation ID**: handleTickets
**Tags**: tickets
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 工单列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/TicketListResponse`

---

### POST /api/v1/tickets

**Summary**: 创建工单
**Operation ID**: handleCreateTicket
**Tags**: tickets
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/TicketCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/tickets/

**Summary**: 工单子路径路由
**Description**: 处理 {id} GET/PUT、{id}/close POST
**Operation ID**: handleTicketRouting
**Tags**: tickets
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/traffic/policies

**Summary**: 获取流量策略列表
**Operation ID**: handleTrafficPolicies
**Tags**: traffic
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: 策略列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/TrafficPolicyListResponse`

---

### POST /api/v1/traffic/policies

**Summary**: 创建流量策略
**Operation ID**: handleCreateTrafficPolicy
**Tags**: traffic
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/TrafficPolicyCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/traffic/policies/

**Summary**: 流量策略子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/enable|disable
**Operation ID**: handleTrafficPolicyRouting
**Tags**: traffic
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/users

**Summary**: 获取用户列表
**Operation ID**: handleUsers
**Tags**: users
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |
| (ref: #/components/parameters/search) | | | | |

#### Responses

**200**: 用户列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/UserListResponse`
**401**: 
**403**: 

---

### POST /api/v1/users

**Summary**: 创建用户
**Operation ID**: handleCreateUser
**Tags**: users
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/UserCreateRequest`

#### Responses

**201**: 创建成功
  - Content-Type: application/json
  - Schema: `#/components/schemas/User`
**400**: 
**401**: 
**403**: 

---

### GET /api/v1/users/

**Summary**: 用户子路径路由
**Description**: 处理 {id} GET/PUT/DELETE 等
**Operation ID**: handleUserRouting
**Tags**: users
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /api/v1/webhooks

**Summary**: 获取 Webhook 列表
**Operation ID**: handleWebhooks
**Tags**: webhooks
**Security**: bearerAuth

#### Parameters

| Name | In | Required | Type | Description |
|------|----|----------|------|-------------|
| (ref: #/components/parameters/page) | | | | |
| (ref: #/components/parameters/pageSize) | | | | |

#### Responses

**200**: Webhook 列表
  - Content-Type: application/json
  - Schema: `#/components/schemas/WebhookListResponse`

---

### POST /api/v1/webhooks

**Summary**: 创建 Webhook
**Operation ID**: handleCreateWebhook
**Tags**: webhooks
**Security**: bearerAuth

#### Request Body


Content-Type: application/json

**Schema**: `#/components/schemas/WebhookCreateRequest`

#### Responses

**201**: 创建成功

---

### GET /api/v1/webhooks/

**Summary**: Webhook 子路径路由
**Description**: 处理 {id} GET/PUT/DELETE、{id}/test|deliveries
**Operation ID**: handleWebhookRouting
**Tags**: webhooks
**Security**: bearerAuth

#### Responses

**200**: 子路径处理结果

---

### GET /bin/opsmesh-agent

**Summary**: 分发 Agent 二进制
**Operation ID**: handleServeAgent
**Tags**: provision

#### Responses

**200**: Agent 二进制文件
  - Content-Type: application/octet-stream
  - Type: string

---

### GET /enterprise/

**Summary**: 企业版前端 SPA 入口
**Description**: 静态外壳 + SPA 回退，未内置构建产物返回说明页
**Operation ID**: handleEnterpriseUI
**Tags**: enterprise

#### Responses

**200**: 前端页面
  - Content-Type: text/html
  - Type: string

---

### GET /enterprise/assets/

**Summary**: 企业版前端静态资源
**Description**: 带哈希资源
**Operation ID**: handleEnterpriseAsset
**Tags**: enterprise

#### Responses

**200**: 静态资源
**404**: 资源未找到

---

### GET /gw/

**Summary**: API 网关数据面代理
**Description**: 按 PathPrefix 匹配路由反向代理转发
**Operation ID**: handleGatewayProxy
**Tags**: gateway

#### Responses

**200**: 代理响应
**404**: 路由未找到
**502**: 上游错误

---

### GET /healthz

**Summary**: 健康检查
**Description**: K8s liveness 探针，包含深度检查
**Operation ID**: handleHealthz
**Tags**: health

#### Responses

**200**: 服务健康
  - Content-Type: application/json
  - Type: object

---

### GET /install.sh

**Summary**: 分发安装脚本
**Operation ID**: handleInstallSh
**Tags**: provision

#### Responses

**200**: 安装脚本内容
  - Content-Type: text/plain
  - Type: string

---

### GET /metrics

**Summary**: Prometheus 指标端点
**Operation ID**: handlePrometheusMetrics
**Tags**: metrics

#### Responses

**200**: Prometheus 格式指标
  - Content-Type: text/plain
  - Type: string

---

### GET /readyz

**Summary**: 就绪检查
**Description**: K8s readiness 探针
**Operation ID**: handleReadyz
**Tags**: health

#### Responses

**200**: 服务就绪
  - Content-Type: application/json
  - Type: object

---

### GET /version

**Summary**: 版本信息
**Description**: 构建信息（版本、构建时间、运行时），无需鉴权
**Operation ID**: handleVersion
**Tags**: health

#### Responses

**200**: 版本详情
  - Content-Type: application/json
  - Type: object

---

## Schemas

### APIKeyCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| scopes | array | No |  |
| expiresAt | string | No |  |

---

### APIKeyListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AgentListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AlertListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AlertRuleCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| condition | object | Yes |  |

---

### AlertRuleEngineCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| conditions | array | Yes |  |
| actions | array | Yes |  |

---

### AlertRuleEngineListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AlertRuleListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AlertSilenceCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| matchers | array | Yes |  |
| duration | string | Yes |  |

---

### AlertSilenceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### ApprovalFlowCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| steps | array | Yes |  |

---

### ApprovalFlowListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### ApprovalPendingListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### ApprovalRequestCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| flowId | string | Yes |  |
| resource | object | Yes |  |
| reason | string | No |  |

---

### ApprovalRequestListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### ArgoCDAppCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| repo | string | Yes |  |
| path | string | Yes |  |
| targetRevision | string | No |  |

---

### ArgoCDAppListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AuditEventListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AuditListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AuditVerifyResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| valid | boolean | No |  |
| details | object | No |  |

---

### AuthLoginRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| username | string | Yes |  |
| password | string | Yes |  |

---

### AuthRegisterRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| username | string | Yes |  |
| password | string | Yes |  |
| email | string | Yes |  |

---

### AuthResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| token | string | No |  |
| user | ref: #/components/schemas/User | No |  |

---

### AutomationExecutionListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### AutomationRuleCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| condition | object | Yes |  |
| action | object | Yes |  |
| enabled | boolean | No |  |

---

### AutomationRuleListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### BackupCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| description | string | No |  |

---

### BackupCreateResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| id | string | No |  |
| status | string | No |  |

---

### BackupListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### BackupRestoreRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| backupId | string | Yes |  |

---

### BatchCreateTasksRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| tasks | array | Yes |  |

---

### BatchCreateTasksResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| created | integer | No |  |
| failed | integer | No |  |
| taskIds | array | No |  |

---

### BatchExecRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| templateId | string | Yes |  |
| targets | array | Yes |  |
| params | object | No |  |

---

### BatchExecResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| executionId | string | No |  |

---

### BatchStatusResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| id | string | No |  |
| status | string | No |  |
| results | array | No |  |

---

### BillingInvoiceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### BillingPlanCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| price | number | Yes |  |
| currency | string | Yes |  |
| features | array | No |  |

---

### BillingPlanListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### BillingSubscriptionCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| planId | string | Yes |  |
| tenantId | string | Yes |  |

---

### BillingSubscriptionListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### BillingUsageResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| cpu | number | No |  |
| memory | number | No |  |
| storage | number | No |  |
| network | number | No |  |

---

### BotCommandRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| command | string | Yes |  |
| args | array | No |  |

---

### BotCommandResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| output | string | No |  |
| exitCode | integer | No |  |

---

### BotHistoryResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |

---

### BotPlatformListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |

---

### BotQuickCommandListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |

---

### CMDBChangeCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| type | string | Yes |  |
| resource | object | Yes |  |
| reason | string | No |  |

---

### CMDBChangeListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### CMDBCollectResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| collected | integer | No |  |
| failed | integer | No |  |

---

### CanaryAdvanceRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| action | string | Yes |  |

---

### CanaryCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| taskTemplate | object | Yes |  |
| steps | array | No |  |

---

### CanaryMetricsResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| canary | object | No |  |
| stable | object | No |  |

---

### CanaryResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| id | string | No |  |
| status | string | No |  |

---

### CanaryStatusResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| id | string | No |  |
| currentStep | integer | No |  |
| status | string | No |  |
| metrics | object | No |  |

---

### CanaryTrafficSplitRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| weights | object | Yes |  |

---

### CloudAccountCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| provider | string | Yes |  |
| credentials | object | Yes |  |
| regions | array | No |  |

---

### CloudAccountListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### CloudResourceCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| accountId | string | Yes |  |
| type | string | Yes |  |
| name | string | Yes |  |
| region | string | No |  |
| tags | object | No |  |

---

### CloudResourceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### CloudResourceTagsRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| tags | object | Yes |  |

---

### ComplianceReportListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### ComplianceRuleCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| rules | array | Yes |  |

---

### ComplianceRuleListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### ComplianceScanRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| deviceIds | array | Yes |  |

---

### ComplianceScanResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| results | array | No |  |

---

### ConfigCanaryRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| key | string | Yes |  |
| value | string | Yes |  |
| percentage | integer | Yes |  |
| targets | array | No |  |

---

### ConfigHotpushRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| key | string | Yes |  |
| value | string | Yes |  |
| targets | array | No |  |

---

### ConfigVersionListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### Device

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| id | string | No |  |
| name | string | No |  |
| ip | string | No |  |
| status | string | No |  |
| labels | object | No |  |
| createdAt | string | No |  |
| updatedAt | string | No |  |

---

### DeviceCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| ip | string | Yes |  |
| labels | object | No |  |

---

### DeviceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |
| page | integer | No |  |
| pageSize | integer | No |  |

---

### ErrorResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| error | string | No |  |
| message | string | No |  |
| code | integer | No |  |

---

### FederationDeviceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### FederationForwardDeviceOpRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| peerId | string | Yes |  |
| operation | object | Yes |  |

---

### FederationForwardTaskRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| peerId | string | Yes |  |
| task | object | Yes |  |

---

### FederationPeerListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### FirewallRuleListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### FirewallRuleRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| action | string | Yes |  |
| port | integer | Yes |  |
| protocol | string | Yes |  |
| source | string | No |  |
| comment | string | No |  |

---

### FluxAppCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| repo | string | Yes |  |
| path | string | Yes |  |
| branch | string | No |  |

---

### FluxAppListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### GatewayRouteCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| path | string | Yes |  |
| upstream | string | Yes |  |
| methods | array | No |  |
| plugins | array | No |  |

---

### GatewayRouteListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### GatewayStatsResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| totalRequests | integer | No |  |
| errorRate | number | No |  |
| latencyP99 | integer | No |  |

---

### HAHealthResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| healthy | boolean | No |  |
| checks | array | No |  |

---

### HAInstanceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### HAStatusResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| leader | string | No |  |
| instances | array | No |  |

---

### HelmCatalogResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| apps | array | No |  |

---

### HelmChartSearchResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| charts | array | No |  |

---

### HelmReleaseCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| chart | string | Yes |  |
| namespace | string | Yes |  |
| values | object | No |  |

---

### HelmReleaseListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### HelmRepoCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| url | string | Yes |  |
| username | string | No |  |
| password | string | No |  |

---

### HelmRepoListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### HighRiskAuditListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### JournalQueryRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| unit | string | No |  |
| since | string | No |  |
| until | string | No |  |
| lines | integer | No |  |

---

### JournalQueryResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| entries | array | No |  |

---

### K8sClusterCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| kubeconfig | string | Yes |  |
| description | string | No |  |

---

### K8sClusterListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### KafkaTopicRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| topic | string | Yes |  |
| action | string | Yes |  |
| partitions | integer | No |  |
| replicationFactor | integer | No |  |

---

### LicenseStatus

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| licensed | boolean | No |  |
| customer | string | No |  |
| deviceLimit | integer | No |  |
| expiresAt | string | No |  |

---

### NetworkConnectivityRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| targets | array | Yes |  |

---

### NetworkConnectivityResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| results | array | No |  |

---

### NetworkDeviceCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| ip | string | Yes |  |
| type | string | Yes |  |
| vendor | string | No |  |
| credentials | object | No |  |

---

### NetworkDeviceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### NetworkDiagnoseRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| target | string | Yes |  |
| type | string | Yes |  |
| args | object | No |  |

---

### NetworkDiagnoseResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| taskId | string | No |  |

---

### NetworkDiscoverRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| cidr | string | No |  |
| credentials | object | No |  |

---

### NetworkTopologyResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| nodes | array | No |  |
| edges | array | No |  |
| cached | boolean | No |  |
| timestamp | string | No |  |

---

### NotifyChannelCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| type | string | Yes |  |
| config | object | Yes |  |

---

### NotifyChannelListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### NotifyTemplateCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| template | string | Yes |  |

---

### NotifyTemplateListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### OSTemplateListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### PackageRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| version | string | No |  |
| action | string | No |  |

---

### PermissionListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### PipelineRunListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### PipelineTemplateCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| steps | array | Yes |  |

---

### PipelineTemplateListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### PlatformConfig

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | No |  |
| settings | object | No |  |

---

### PlatformHealthResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| status | string | No |  |
| components | array | No |  |

---

### PlatformMetricsResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| requestsTotal | integer | No |  |
| errorsTotal | integer | No |  |
| latencyAvg | number | No |  |

---

### PluginListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### QuotaCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| tenantId | string | Yes |  |
| resource | string | Yes |  |
| limit | integer | Yes |  |

---

### QuotaListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### Role

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| id | string | No |  |
| name | string | No |  |
| description | string | No |  |

---

### RoleCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| description | string | No |  |

---

### RoleListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### SLOCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| target | number | Yes |  |
| window | string | Yes |  |
| description | string | No |  |

---

### SLOListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### ScheduleCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| cron | string | Yes |  |
| taskTemplate | object | Yes |  |
| timezone | string | No |  |

---

### ScheduleListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### ScriptCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| description | string | No |  |
| content | string | Yes |  |
| language | string | No |  |

---

### ScriptListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### SecretsKeysResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| keys | array | No |  |

---

### SecretsRotateResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| success | boolean | No |  |
| newVersion | integer | No |  |

---

### SecretsStatusResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| provider | string | No |  |
| status | string | No |  |
| configured | boolean | No |  |

---

### SecretsTestRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| provider | string | Yes |  |
| config | object | No |  |

---

### SecretsTestResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| success | boolean | No |  |
| message | string | No |  |

---

### SystemGroupRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| members | array | No |  |

---

### SystemServiceRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| service | string | Yes |  |
| action | string | Yes |  |

---

### SystemUserRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| username | string | Yes |  |
| password | string | No |  |
| groups | array | No |  |

---

### TenantCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| description | string | No |  |
| quota | object | No |  |

---

### TenantListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### TicketCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| title | string | Yes |  |
| description | string | Yes |  |
| priority | string | No |  |

---

### TicketListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### TraceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| traces | array | No |  |

---

### TraceServiceListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| services | array | No |  |

---

### TrafficPolicyCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| rules | array | Yes |  |

---

### TrafficPolicyListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### User

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| id | string | No |  |
| username | string | No |  |
| email | string | No |  |
| roles | array | No |  |
| createdAt | string | No |  |

---

### UserCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| username | string | Yes |  |
| email | string | Yes |  |
| password | string | No |  |

---

### UserListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---

### WebhookCreateRequest

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| name | string | Yes |  |
| url | string | Yes |  |
| events | array | Yes |  |
| secret | string | No |  |

---

### WebhookListResponse

**Type**: object

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| items | array | No |  |
| total | integer | No |  |

---
