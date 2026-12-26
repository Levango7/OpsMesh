// contract.go 存储契约：35 个领域小接口 + Store 组合接口（TD-61，原 internal/store/store.go 上段搬迁）。
//
// # 为什么契约在中性包
//
// memory 与 sqlstore 两个后端子包都要「实现」这些接口；而 Store 组合接口的唯一方法
// WithDemo 的签名是 `WithDemo(bool) Store`——后端实现里必须能引用 Store 这个名字。
// 契约若留在父包，子包反向 import 父包即成环（编译期硬失败），故与领域数据结构
// 同处 model（store 的中性层）：接口签名里的裸类型名（*User / *Ticket / *QuotaConfig 等）
// 因此无需任何限定，搬迁即零 diff。
//
// # 过渡期约定
//
// 父包 internal/store 以类型别名回导本文件全部名字（store.Store / store.DeviceStore / ...），
// 外部 import 方与后端实现零感知、零改动；消费方可继续依赖最小子接口。
package model

import (
	"context"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// DeviceStore 设备/Agent 纳管领域：注册、心跳、设备视图、退役归档、监控指标。
// 共 12 个方法，覆盖 真实网段发现、agent 直查、F5 离线归档、监控指标采集。
type DeviceStore interface {
	// Register 注册一个 agent，返回（可能被分配了 agentID 的）agent 信息。
	Register(ctx context.Context, _ *proto.AgentInfo) *proto.AgentInfo
	// Heartbeat 更新 agent 在线状态/负载，返回是否已知该 agent。
	Heartbeat(ctx context.Context, agentID, status string, load int) bool
	// Device 按 deviceID 返回单台设备（供设备详情端点）。
	Device(ctx context.Context, id string) *proto.DeviceInfo
	// Results 返回某 agent 的上报结果（供设备详情端点）。
	Results(ctx context.Context, agentID string) []*proto.TaskResult
	// UpsertDevice 写入/更新一台纳管设备（真实网段发现 用；按 deviceID 幂等）。
	UpsertDevice(ctx context.Context, _ *proto.DeviceInfo)
	// RetireDevice 退役/下线设备（F5）：标记 retired，退出活跃清单但仍可查归档；租户隔离。
	RetireDevice(ctx context.Context, id, tenantID string) bool
	// Snapshot 返回 segment -> 设备列表 的当前视图（tenantID 非空时按租户过滤）。
	Snapshot(ctx context.Context, tenantID string) map[string][]proto.DeviceInfo
	// Agents 返回已注册 agent（tenantID 非空时按租户过滤；空串=全部）。
	Agents(ctx context.Context, tenantID string) []*proto.AgentInfo
	// Agent 按 agentID 直接返回单台 agent（下发入口校验租户归属用，O(1) 直查）。
	Agent(ctx context.Context, id string) *proto.AgentInfo
	// RetireStaleDevices F5 离线超龄自动归档：扫描最后心跳早于 maxAge 的 agent 所对应设备
	// （或已无 agent 的孤儿设备），批量标记 retired（退出活跃清单但仍可查归档）。返回归档数。
	// 仅 leader 周期执行（归档属协调任务，避免多副本重复）。
	RetireStaleDevices(ctx context.Context, maxAge time.Duration) int
	// StoreDeviceMetrics 存储设备最新监控指标（agent 心跳上报，仅保留最新值）。
	// deviceID 为空或 metrics 为 nil 时直接返回。控制面缓存最新值供 GET /api/v1/devices/{id}/metrics 查询。
	StoreDeviceMetrics(ctx context.Context, deviceID string, metrics *proto.DeviceMetrics)
	// DeviceMetrics 返回设备最新监控指标（无数据时返回 nil）。
	DeviceMetrics(ctx context.Context, deviceID string) *proto.DeviceMetrics
	// DeviceMetricsHistory 返回设备监控指标历史时序（环形缓冲查询）。
	// since 为零值时返回全部已存储历史；否则返回 CollectedAt >= since 的快照（按时间升序）。
	// 无数据时返回 nil。控制面 GET /api/v1/devices/{id}/metrics?range=2h 调用此方法。
	DeviceMetricsHistory(ctx context.Context, deviceID string, since time.Time) []proto.DeviceMetrics
	// AgentSecret 返回该 agent 的 HMAC 签名密钥（gRPC 身份绑定）。
	// 由 Register 时为每个 agent 随机生成 32 字节 hex 串并落库；agent 拉任务/上报/轮询取消时
	// 用此密钥计算 HMAC-SHA256(secret, timestamp+agentID) 签名，控制面据此验证 agent 身份，
	// 不再纯信任 agent 自报的 AgentID（防冒领任务/伪造上报）。agent 不存在或未生成密钥时返回空串。
	AgentSecret(ctx context.Context, agentID string) string
}

// TaskStore 任务调度领域：下发、领取、上报、取消、定时派生、失联复位。
// 共 12 个方法，覆盖 任务必达、HA 领取、F3 取消、F4 定时调度、队列深度。
type TaskStore interface {
	// GetTasks 返回指定 agent 的待执行任务（仅 pending；只读，不改动状态，用于检视/调试）。
	GetTasks(ctx context.Context, agentID string) []*proto.Task
	// TasksByParent 返回指定 parent_id 的全部任务（跨状态，用于 M5 工作流运行归组 / F4 模板血缘）。
	TasksByParent(ctx context.Context, parentID string) []*proto.Task
	// ClaimTask 原子领取该 agent 的下一条 pending 任务：翻转 pending→running 并返回。
	// 多副本控制面并发调用时，同一任务只会被一个副本领取（HA 协调）。
	ClaimTask(ctx context.Context, agentID string) *proto.Task
	// CreateTask 下发一个任务给指定 agent（agentID 必填，TaskID 为空时由 store 分配）。
	//
	// 2026-10-12 缺口 3 收口：改为返回 error。此前三个实现的失败路径都是
	// `storefail.Record(...)` 后**返回入参 t 装作成功**（SQLStore INSERT 失败、
	// MultiSchemaStore 租户库路由失败）⇒ 调用方拿 201/深以为任务已下发，实际库里
	// 没有这条任务，agent 永远领不到——静默假成功比响亮失败更坏。现在失败必须
	// 显式传到调用方，由调用方决定 500/跳过/记账。
	//
	// 内存后端（MemoryStore）无 I/O，恒返回 nil error；持久后端把真实失败传出来。
	CreateTask(ctx context.Context, _ *proto.Task) (*proto.Task, error)
	// SubmitResult 接收 agent 上报的执行结果，并把对应 task 标记为 done。
	SubmitResult(ctx context.Context, _ *proto.TaskResult)
	// AllTasks 返回全部任务（tenantID 非空时按租户过滤；供任务列表端点，功能补全）。
	AllTasks(ctx context.Context, tenantID string) []*proto.Task
	// TaskByID 按 taskID 返回单条任务（不存在返回 nil）。
	// 用于按 ID 直查场景（如结果查询的租户归属校验），避免遍历 AllTasks（O(N) → O(1)）。
	// 返回深拷贝避免外部并发修改破坏内部状态。
	TaskByID(ctx context.Context, taskID string) *proto.Task
	// TaskResult 按 taskID 返回单条执行结果（A5/F7 结果查询 API；供 GET /api/v1/tasks/{id}/result）。
	TaskResult(ctx context.Context, taskID string) *proto.TaskResult
	// CancelTask 取消任务（F3）：pending/running -> cancelled；已 done/failed 不可取消。返回是否生效。
	CancelTask(ctx context.Context, id, tenantID string) bool
	// PendingDepth 返回当前 pending 任务总数（观测队列深度）。
	PendingDepth(ctx context.Context) int
	// ReclaimStaleTasks 复位超期未完成的 running 任务为 pending（任务必达）：
	// agent 领取后超过 maxAge 仍未上报结果，视为失联，重新进入调度队列。返回被复位的任务数。
	ReclaimStaleTasks(ctx context.Context, maxAge time.Duration) int
	// CancelledTaskIDs 返回该 agent 当前处于 cancelled 状态的任务 ID 列表（F3 取消信号下发用）。
	// agent 侧 cancelLoop 轮询此接口，命中正在执行的任务即中止本地执行（不回写 store，避免误触重试/死信）。
	CancelledTaskIDs(ctx context.Context, agentID string) []string
	// FireDueSchedules 评估所有模板任务（ParentID=="" 且 Schedule!=""），
	// 对到点（cron 匹配 now 且 LastFiredAt 早于本分钟）的模板派生一个 pending 实例并回写 LastFiredAt。
	// 返回本批次派生的实例数（F4 定时/周期调度；控制面 scheduleLoop 周期调用）。
	FireDueSchedules(ctx context.Context, now time.Time) int
	// ApproveTask 审批通过任务：将 pending_approval 状态翻转回 pending，
	// 记录审批人/审批时间。仅 pending_approval 状态可审批；其他状态返回 false。
	// tenantID 非空时校验任务归属，越权返回 false。
	ApproveTask(ctx context.Context, id, tenantID, approvedBy string) bool
	// RejectTask 驳回任务：将 pending_approval 状态置为 rejected，
	// 记录审批人/审批时间。被驳回任务永不进入 ClaimTask 队列。仅 pending_approval 状态可驳回。
	// tenantID 非空时校验任务归属，越权返回 false。
	RejectTask(ctx context.Context, id, tenantID, approvedBy string) bool
	// RetryDeadLetterTask 重新入队死信任务：DeadLetter=false, status=pending, retry_count=0，
	// 清除 ClaimedBy/ClaimedAt，使任务可再次被 ClaimTask 领取。仅 DeadLetter=true 且 status=failed 的
	// 任务且 tenant 匹配时生效，返回是否更新。
	RetryDeadLetterTask(ctx context.Context, id, tenantID string) bool
	// DeleteTask 删除任务（死信清理等）：仅 tenant 匹配时生效，返回是否删除。
	DeleteTask(ctx context.Context, id, tenantID string) bool
	// CreateTaskWithIdempotency 下发任务并做 (tenantID, idempotencyKey) 去重（Wave 4-B）。
	// IdempotencyKey 为空时退化为 CreateTask；有值且（tenantID, key）已存在则返回已有任务，
	// 不重复下发（调用方据此返回 200 而非 201）。幂等键映射 TTL 24h（具体清理由后端实现）。
	CreateTaskWithIdempotency(ctx context.Context, t *proto.Task) (*proto.Task, error)
	// GetTaskByIdempotencyKey 按 (tenantID, idempotencyKey) 查已存在任务（不存在返回 nil）。
	GetTaskByIdempotencyKey(ctx context.Context, tenantID, key string) *proto.Task
	// ListTasksByPriority 按优先级降序分页列出任务（tenantID 非空时按租户过滤；
	// offset/limit 为分页，返回任务列表与总数）。
	ListTasksByPriority(ctx context.Context, tenantID string, offset, limit int) ([]*proto.Task, int, error)
}

// AlertStore 告警领域（M7）：列表、记录、单查、确认、静默。
type AlertStore interface {
	// Alerts 返回活跃告警（M7）；tenantID 非空时按租户过滤。
	Alerts(ctx context.Context, tenantID string) []*proto.Alert
	// AddAlert 记录一条告警（M7）。
	AddAlert(ctx context.Context, _ *proto.Alert)
	// Alert 按 alertID 返回单条告警（M7；供 ack/silence 定位）。id 为空或不存在时返回 nil。
	Alert(ctx context.Context, id string) *proto.Alert
	// AckAlert 确认告警（M7）：置 acknowledged 并记录确认人；tenantID 非空时校验归属，越权返回 false。
	AckAlert(ctx context.Context, id, tenantID, by string) bool
	// SilenceAlert 静默告警（M7）：置 silenced 并记录静默截止与备注；tenantID 非空时校验归属，越权返回 false。
	// until 为零值时由存储层默认静默 24h。
	SilenceAlert(ctx context.Context, id, tenantID, by string, until time.Time, comment string) bool
	// RecordResolution 校验并保存完整 v1 回执。resolution_id/idempotency_key
	// 同内容重放返回首次接收结果；不同内容或同 Change 同 sequence 返回冲突。
	RecordResolution(ctx context.Context, _ *proto.AlertResolution) (*proto.ResolutionReceipt, error)
	// Resolution 返回 tenant+alert+change 下 sequence 最高的处理结果；
	// 不存在或租户不匹配返回 nil。ack/silence 与该记录互不改写。
	Resolution(ctx context.Context, alertID, changeID, tenantID string) *proto.AlertResolution
	// LatestResolution 返回 tenant+alert 下跨 Change 最近完成（completed_at）
	// 的处理结果，供告警详情读取；不存在返回 (nil, nil)，存储不可用返回 error。
	LatestResolution(ctx context.Context, alertID, tenantID string) (*proto.AlertResolution, error)
	// RecordAssessment 校验并保存一条 append-only 的人工建议评估。
	// 同 assessment_id / idempotency_key 同内容重放返回首次记录（duplicate=true）；
	// 不同内容或引用不存在的 supersedes_id 返回冲突错误。
	RecordAssessment(ctx context.Context, _ *proto.RecommendationAssessment) (*proto.RecommendationAssessment, bool, error)
	// Assessments 返回 tenant+alert 下全部评估记录（按创建时间升序，append-only）。
	Assessments(ctx context.Context, alertID, tenantID string) ([]*proto.RecommendationAssessment, error)
	// CreateAlertRule 创建告警规则：ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的规则（含分配的 ID）。
	CreateAlertRule(ctx context.Context, _ *AlertRule) *AlertRule
	// ListAlertRules 返回告警规则；tenantID 非空时按租户过滤。
	ListAlertRules(ctx context.Context, tenantID string) []*AlertRule
	// DeleteAlertRule 删除告警规则，按 tenantID 校验归属，不存在或越权返回 false。
	DeleteAlertRule(ctx context.Context, id, tenantID string) bool
	// GetAlertRule 按 ID 返回单个告警规则（M2 持久化补全；不存在返回 nil）。
	GetAlertRule(ctx context.Context, id string) *AlertRule
	// UpdateAlertRule 更新告警规则（M2 持久化补全）。不存在返回 false。
	UpdateAlertRule(ctx context.Context, _ *AlertRule) bool
}

// AuditStore 审计领域（等保三级留痕）：记录、全量、按条件检索。
type AuditStore interface {
	// Audit 记录一条审计事件（内核产出审计，等保三级留痕）。
	Audit(ctx context.Context, e *proto.AuditEvent)
	// Audits 返回已记录审计事件（MVP 全量；生产可改分页/时间窗）。
	Audits(ctx context.Context) []*proto.AuditEvent
	// QueryAudits 按租户/动作/时间窗过滤审计事件（审计可查；等保三级留痕必须可检索）。
	// limit<=0 表示不限制（默认建议 100）。
	QueryAudits(ctx context.Context, tenant, action string, since, until time.Time, limit int) []*proto.AuditEvent
	// QueryHighRiskAudits 返回指定租户的高风险审计事件（action 命中 highRiskActions 集合），
	// 供 GET /api/v1/audit/high-risk 专项查询；tenant 为空时返回全部租户（平台级）。
	// limit<=0 表示不限制。返回按时间倒序。
	QueryHighRiskAudits(ctx context.Context, tenant string, since, until time.Time, limit int) []*proto.AuditEvent
	// VerifyAuditChain 校验审计哈希链完整性（P1-3 防篡改），limit 为校验窗口行数。
	// tenant 非空时只校验该租户的可见窗口（多租户隔离，结果不含其他租户信息）；
	// 传空串表示平台级校验（仅服务端内部调用）。结果 Supported=false 表示该存储后端
	// 不提供链式校验（内存态 / 老库未应用迁移 019）；返回 error 仅表示探测/查询本身失败。
	VerifyAuditChain(ctx context.Context, tenant string, limit int) (*AuditChainVerifyResult, error)
	// ArchiveAuditLog 归档超过 retainDays 的审计行（P1-3 保留策略）。
	// retainDays<=0 表示永久保留（不做任何事，返回 0, nil）。返回本次归档行数。
	ArchiveAuditLog(ctx context.Context, retainDays, batch int) (int, error)
}

// TokenStore 自动纳管 install token 领域：签发、登记、消费、清理。
type TokenStore interface {
	// Provision 自动纳管闭环：为「已发现候选设备」发放一次性、限时的 install token
	// （HMAC 签名，密钥来自 store 构造时注入的 ProvisionSecret），返回 token 与 bootstrap 提示；
	// 同时把候选设备标记 provisioning（推送中）。deviceID 不存在或已纳管时返回错误。
	Provision(ctx context.Context, deviceID, host, tenantID string) (token, bootstrap string, err error)
	// IssueToken 生成并登记一个一次性 install token（HMAC(deviceID|tenantID|expiry|nonce)，ttl 为有效期。
	IssueToken(ctx context.Context, deviceID, tenantID string, ttl time.Duration) (token string, err error)
	// ConsumeToken 校验并消费 token：限时、未用过才返回设备与租户并置 consumed；否则返回 ok=false。
	ConsumeToken(ctx context.Context, token string) (deviceID, tenantID string, ok bool)
	// CleanupTokens 清理过期/已消费的 install token（F9 无界增长防护）。
	// batch 为单次最大清理数（<=0 时不限制）。返回清理数。仅 leader 周期执行。
	CleanupTokens(ctx context.Context, batch int) int
}

// LeaderStore 真 HA 领导者选举领域：续租、查询本实例是否为主。
//
// 多副本控制面中仅 leader 执行周期性协调任务（reclaim / schedule / provision / 离线归档），
// 避免重复执行导致任务被多副本重复派生/回收。
// MemoryStore 恒为 leader（单实例，config 已拒绝 memory+replicas>1）；
// SQLStore 经 leader_lease 表原子抢占/续租实现分布式选主。
type LeaderStore interface {
	// RenewLeadership 尝试抢占或续租领导租约，返回本实例当前是否持有租约（即是否为 leader）。
	RenewLeadership(ctx context.Context, ttl time.Duration) bool
	// IsLeader 返回本实例当前是否自认为 leader（租约未过期）。
	IsLeader(ctx context.Context) bool
}

// UserStore 用户领域：注册、查询、创建、更新、删除。
// 密码以 bcrypt 哈希存储（CreateUser 入参 u.PasswordHash 已哈希，store 不再二次哈希）。
type UserStore interface {
	// GetUser 按 ID 返回单用户（不存在返回 nil）。
	GetUser(ctx context.Context, id string) *User
	// GetUserByUsername 按用户名返回单用户（登录用；不存在返回 nil）。
	GetUserByUsername(ctx context.Context, username string) *User
	// ListUsers 返回全部用户（按创建时间升序）。
	ListUsers(ctx context.Context) []*User
	// CreateUser 创建用户。调用方须先 bcrypt 哈希密码填入 u.PasswordHash。
	// 用户名重复时返回 nil（调用方据此判断冲突）。
	CreateUser(ctx context.Context, u *User) *User
	// UpdateUser 更新用户 email/roles/status（按 u.ID 定位）。不存在返回 false。
	UpdateUser(ctx context.Context, u *User) bool
	// DeleteUser 按 ID 删除用户。不存在返回 false。
	DeleteUser(ctx context.Context, id string) bool
	// ChangePassword 改密（安全债）：按 userID 定位，写入新的 bcrypt 哈希，
	// 并清除 MustChangePassword 标记。返回是否成功（用户不存在/哈希失败为 false）。
	// 与 UpdateUser 分离，避免 UpdateUser 误覆盖 PasswordHash。
	ChangePassword(ctx context.Context, userID, newPasswordHash string) bool
}

// RoleStore 角色领域：CRUD。
type RoleStore interface {
	// GetRole 按 ID 返回单角色（不存在返回 nil）。
	GetRole(ctx context.Context, id string) *Role
	// ListRoles 返回全部角色。
	ListRoles(ctx context.Context) []*Role
	// CreateRole 创建角色。角色名重复时返回 nil。
	CreateRole(ctx context.Context, r *Role) *Role
	// UpdateRole 更新角色 description/permissions（按 r.ID 定位）。不存在返回 false。
	UpdateRole(ctx context.Context, r *Role) bool
	// DeleteRole 按 ID 删除角色。不存在返回 false。
	DeleteRole(ctx context.Context, id string) bool
}

// PermissionStore 权限领域：预定义权限列表（只读）。
type PermissionStore interface {
	// ListPermissions 返回全部预定义权限（按组分类）。
	ListPermissions(ctx context.Context) []*Permission
}

// K8sClusterStore K8s 集群配置管理领域（Phase 3）：CRUD。
//
// 与 DeviceStore 等领域解耦，独立小接口组合进 Store。
// Kubeconfig 为敏感内容，调用方（API 层）负责脱敏后再返回前端。
type K8sClusterStore interface {
	// ListK8sClusters 返回 K8s 集群配置（按创建时间升序）；tenantID 非空时仅返回同租户集群（租户隔离）。
	ListK8sClusters(ctx context.Context, tenantID string) []*K8sCluster
	// GetK8sCluster 按 ID 返回单个集群配置（不存在返回 nil）。
	GetK8sCluster(ctx context.Context, id string) *K8sCluster
	// SaveK8sCluster 创建或更新集群配置（按 ID 幂等），返回持久化错误。
	// ID 为空时由 store 分配随机 ID；CreatedAt/UpdatedAt 为空时填当前时间。
	SaveK8sCluster(ctx context.Context, c *K8sCluster) error
	// DeleteK8sCluster 删除集群配置，返回是否删除成功（不存在返回 false）。
	DeleteK8sCluster(ctx context.Context, id string) bool
}

// TemplateStore OS/中间件部署模板领域：CRUD。
//
// 用于 自动纳管闭环的「裸机→OS→agent」全自动安装链路 + 应用编排中间件实例化：
//   - OSTemplate 定义 OS 安装模板（kickstart/preseed），Provision 时按设备元信息匹配推送；
//   - MiddlewareTemplate 定义中间件（MySQL/Redis/Kafka/...）标准化部署配置，供应用编排复用。
//
// 与 K8sClusterStore 同样按租户隔离；Config 为敏感内容（含 root 密码/连接串等），
// 调用方（API 层）负责脱敏后再返回前端。
type TemplateStore interface {
	// SaveOSTemplate 创建或更新 OS 安装模板（按 ID 幂等）。
	// ID 为空时由 store 分配随机 ID；TenantID 为空时归一为 default；
	// CreatedAt 为空时填当前时间；UpdatedAt 始终刷新。
	SaveOSTemplate(ctx context.Context, _ *OSTemplate) error
	// ListOSTemplates 返回 OS 安装模板（按创建时间升序）；tenantID 非空时按租户过滤。
	ListOSTemplates(ctx context.Context, tenantID string) []*OSTemplate
	// GetOSTemplate 按 ID 返回单个 OS 安装模板（不存在返回 nil）。
	GetOSTemplate(ctx context.Context, id string) *OSTemplate
	// DeleteOSTemplate 删除 OS 安装模板，返回是否删除成功（不存在返回 false）。
	DeleteOSTemplate(ctx context.Context, id string) bool
	// SaveMiddlewareTemplate 创建或更新中间件部署模板（按 ID 幂等）。
	// ID 为空时由 store 分配随机 ID；TenantID 为空时归一为 default；
	// CreatedAt 为空时填当前时间；UpdatedAt 始终刷新。
	SaveMiddlewareTemplate(ctx context.Context, _ *MiddlewareTemplate) error
	// ListMiddlewareTemplates 返回中间件部署模板（按创建时间升序）；tenantID 非空时按租户过滤。
	ListMiddlewareTemplates(ctx context.Context, tenantID string) []*MiddlewareTemplate
	// GetMiddlewareTemplate 按 ID 返回单个中间件部署模板（不存在返回 nil）。
	GetMiddlewareTemplate(ctx context.Context, id string) *MiddlewareTemplate
	// DeleteMiddlewareTemplate 删除中间件部署模板，返回是否删除成功（不存在返回 false）。
	DeleteMiddlewareTemplate(ctx context.Context, id string) bool
}

// RefreshTokenStore 刷新令牌领域：access token 过期后的无感续期。
//
// 与 TokenStore（B1 install token，一次性、限时、HMAC 签名）解耦——refresh token
// 生命周期长（如 7d）、可多次使用（直至过期或被主动吊销）、由调用方（auth 层）
// 生成随机串并取 SHA-256 摘要后存库（明文不落库）。
//
// 设计要点：
//   - 按 TokenHash（SHA-256 摘要）为主键，CRUD 均以摘要为键；
//   - DeviceFP 用于校验 refresh token 仅在原签发设备上使用（防跨设备重放）；
//   - 多副本控制面共享同一 MySQL 时，refresh token 落库以实现跨副本续期一致性。
type RefreshTokenStore interface {
	// SaveRefreshToken 保存/更新一个 refresh token（按 TokenHash 幂等 upsert）。
	// 调用方须先对明文 token 取 SHA-256 摘要填入 rt.TokenHash，并填好 UserID/TenantID/
	// DeviceFP/ExpiresAt/CreatedAt。TenantID 为空时归一为 default。返回持久化错误。
	SaveRefreshToken(ctx context.Context, rt *RefreshToken) error
	// GetRefreshToken 按 TokenHash 返回单个 refresh token（不存在返回 nil）。
	// 续期流程：调用方传入明文 token 的摘要，store 据此查回元信息（UserID/TenantID/
	// DeviceFP/ExpiresAt），校验未过期且 DeviceFP 匹配后签发新 access token。
	GetRefreshToken(ctx context.Context, tokenHash string) *RefreshToken
	// DeleteRefreshToken 按 TokenHash 删除 refresh token（登出/吊销/过期清理用）。
	// 返回是否删除成功（不存在返回 false）。
	DeleteRefreshToken(ctx context.Context, tokenHash string) bool
	// ConsumeRefreshToken 原子消费 refresh token：读取并立即删除，返回被消费的 token。
	// 多副本并发下同一 token 只能被消费一次（原子 Get+Delete），防重放。
	// 不存在返回 (nil, false)。调用方拿到后自行校验过期/设备指纹。
	// 原 consumeRefreshToken 的 Get→Delete 两步在并发下可被双消费，
	// 此方法将读取+删除收敛为单次原子操作（MemoryStore 用互斥锁，SQLStore 用事务）。
	ConsumeRefreshToken(ctx context.Context, tokenHash string) (*RefreshToken, bool)
	// CleanupRefreshTokens 清理过期 refresh token（未过期则保留）。
	// 用于登录防爆破等场景：过期 token 已无意义，但需保证幂等安全。
	// 返回清理条数。仅 leader 周期调用。
	CleanupRefreshTokens(ctx context.Context) int
}

// SilenceStore 静默规则领域（M2 集成）：告警事件按标签匹配 + 时间窗口抑制。
//
// 与 AlertStore.SilenceAlert（单条告警静默）解耦——SilenceRule 是基于标签匹配的
// 批量静默规则，可一次抑制同标签的所有告警事件（如"所有 critical 告警静默 1h"）。
type SilenceStore interface {
	// CreateSilence 创建静默规则。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的规则（含分配的 ID）。
	CreateSilence(ctx context.Context, sr *SilenceRule) *SilenceRule
	// DeleteSilence 删除静默规则，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteSilence(ctx context.Context, id, tenantID string) bool
	// ListSilences 返回静默规则；tenantID 非空时按租户过滤。
	ListSilences(ctx context.Context, tenantID string) []*SilenceRule
	// GetSilence 按 ID 返回单个静默规则（M2 持久化补全；不存在返回 nil）。
	GetSilence(ctx context.Context, id string) *SilenceRule
}

// NotifyChannelStore 通知渠道领域（M2 集成）：CRUD。
//
// 渠道定义通知推送目标（钉钉/企业微信/飞书/Slack/邮件/Webhook），
// 告警规则通过 NotifyChannels 引用渠道 ID 列表。
// Config 为敏感内容（含 webhook URL/secret/SMTP 密码等），API 层负责脱敏。
type NotifyChannelStore interface {
	// CreateNotifyChannel 创建通知渠道。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的渠道（含分配的 ID）。
	CreateNotifyChannel(ctx context.Context, c *NotifyChannel) *NotifyChannel
	// UpdateNotifyChannel 更新通知渠道。不存在返回 false。
	UpdateNotifyChannel(ctx context.Context, c *NotifyChannel) bool
	// DeleteNotifyChannel 删除通知渠道，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteNotifyChannel(ctx context.Context, id, tenantID string) bool
	// GetNotifyChannel 按 ID 返回单个通知渠道（不存在返回 nil）。
	GetNotifyChannel(ctx context.Context, id string) *NotifyChannel
	// ListNotifyChannels 返回通知渠道；tenantID 非空时按租户过滤。
	ListNotifyChannels(ctx context.Context, tenantID string) []*NotifyChannel
}

// NotifyTemplateStore 通知模板领域（M2 集成）：CRUD。
//
// 模板定义通知消息的标题/正文（Go text/template 变量替换），
// 渠道推送时按模板渲染产出消息正文。
type NotifyTemplateStore interface {
	// CreateNotifyTemplate 创建通知模板。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的模板（含分配的 ID）。
	CreateNotifyTemplate(ctx context.Context, t *NotifyTemplate) *NotifyTemplate
	// UpdateNotifyTemplate 更新通知模板。不存在返回 false。
	UpdateNotifyTemplate(ctx context.Context, t *NotifyTemplate) bool
	// DeleteNotifyTemplate 删除通知模板，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteNotifyTemplate(ctx context.Context, id, tenantID string) bool
	// GetNotifyTemplate 按 ID 返回单个通知模板（不存在返回 nil）。
	GetNotifyTemplate(ctx context.Context, id string) *NotifyTemplate
	// ListNotifyTemplates 返回通知模板；tenantID 非空时按租户过滤。
	ListNotifyTemplates(ctx context.Context, tenantID string) []*NotifyTemplate
}

// AgentLogStore agent 日志上报领域：agent 经 gRPC ReportLogs 上报的日志批次落库。
//
// 与 logstore.LogStore（M6 日志检索后端）解耦——本接口仅承接 agent 上报的 LogReport 批次，
// 按 agent 归属租户落库（行级隔离，调用方强制赋值 tenantID，禁止 agent 自报覆盖）；
// logstore.LogStore 负责检索侧（Query/Append），两者可经控制面 handler 桥接。
//
// MemoryStore 用内存 slice 暂存（按 tenantID + logName 分组）；
// SQLStore 同样用内存 slice 暂存（agent 上报日志的高频写入不宜直接落 MySQL，
// 检索侧由 logstore.SQLLogStore 走独立表/连接池承担）。
type AgentLogStore interface {
	// SaveLogs 把 agent 上报的日志批次落库。tenantID 为 agent 归属租户（由控制面回填，agent 不可伪造）；
	// report 为上报批次（AgentID/LogName/Lines 等）。report 为 nil 时直接返回。
	SaveLogs(ctx context.Context, tenantID string, report *proto.LogReport) error
	// AgentLogs 查询已落库的 agent 日志；tenantID 非空时按租户过滤，
	// agentID 非空时按 agent 过滤，logName 非空时按日志标识过滤。
	// 供 HTTP API GET /api/v1/agent-logs 检索。返回深拷贝避免外部并发修改。
	AgentLogs(ctx context.Context, tenantID, agentID, logName string) []proto.LogReport
}

// QuotaStore 配额配置存储（多租户资源配额）。
//
// 与 DeviceStore/TaskStore/AlertStore 等领域小接口同构：
//   - GetQuota 返回租户配额配置（未设置返回 nil + nil error，由调用方回退默认配额）；
//   - SetQuota 设置/更新租户配额（按 tenantID 幂等 upsert）。
//
// MemoryStore 用 map 内存存储；SQLStore 用 quota_configs 表持久化（migrations/006_quota_configs.sql）。
// 配额检查（CheckDevice/CheckTask/CheckAlert）在 controlplane.QuotaManager 中实现，
// 结合 QuotaStore 读取配额 + DeviceStore/TaskStore/AlertStore 读取当前用量做比较。
type QuotaStore interface {
	// GetQuota 返回租户配额配置（不存在返回 nil，由调用方回退默认配额）。
	GetQuota(ctx context.Context, tenantID string) (*QuotaConfig, error)
	// SetQuota 设置或更新租户配额（按 tenantID 幂等 upsert）。返回持久化错误。
	SetQuota(ctx context.Context, tenantID string, cfg *QuotaConfig) error
	// ListQuotas 返回所有租户的配额配置（管理端用，跨租户视图）。
	ListQuotas(ctx context.Context) ([]*QuotaConfig, error)
}

// ServiceDiscoveryStore 服务发现领域：注册/反注册/实例查询/心跳/过期清理。
// 按 (TenantID, ServiceID) 唯一标识一个服务实例；ServiceName 用于聚合查询。
// 心跳驱动健康状态：LastHeartbeat 超过阈值由 StaleServices 标记下线。
type ServiceDiscoveryStore interface {
	// RegisterService 注册一个服务实例（按 ServiceID 幂等 upsert）。
	// 已存在则更新 Address/Port/Metadata/Status/LastHeartbeat；不存在则新建。
	RegisterService(ctx context.Context, inst *ServiceInstance) *ServiceInstance
	// DeregisterService 反注册服务实例（按 tenantID + serviceID）。返回是否删除成功。
	DeregisterService(ctx context.Context, tenantID, serviceID string) bool
	// ServiceInstances 返回指定服务名下的全部实例（按 tenantID 隔离）。
	ServiceInstances(ctx context.Context, tenantID, serviceName string) []*ServiceInstance
	// AllServices 返回全部服务实例（按 tenantID 隔离；空串=全部租户）。
	AllServices(ctx context.Context, tenantID string) []*ServiceInstance
	// HeartbeatService 服务实例心跳：刷新 LastHeartbeat 与 Status。返回是否已知该实例。
	HeartbeatService(ctx context.Context, tenantID, serviceID, status string) bool
	// StaleServices 返回最后心跳早于 maxAge 的不健康实例（按 tenantID 隔离）。
	// 控制面周期调用以驱动健康检查 / 自动摘流。
	StaleServices(ctx context.Context, tenantID string, maxAge time.Duration) []*ServiceInstance
}

// GatewayRouteStore API 网关路由规则持久化（TD-66 P1：重启不丢）。
// 按 (TenantID, ID) 唯一标识；规则是租户级资源，查询一律按 tenantID 隔离。
// 与 gatewayState 的关系：store 是**事实源**，进程内 gatewayState 是按租户的缓存。
type GatewayRouteStore interface {
	// ListGatewayRoutes 返回指定租户的全部路由规则（按 ID 升序，稳定输出）。
	ListGatewayRoutes(ctx context.Context, tenantID string) []*GatewayRoute
	// GetGatewayRoute 按租户 + ID 取单条（不存在返回 nil）。
	GetGatewayRoute(ctx context.Context, tenantID, id string) *GatewayRoute
	// SaveGatewayRoute 幂等 upsert 路由规则。返回持久化错误（调用方据此返 5xx 而不是假成功）。
	SaveGatewayRoute(ctx context.Context, rule *GatewayRoute) error
	// DeleteGatewayRoute 按租户 + ID 删除。返回是否删除成功。
	DeleteGatewayRoute(ctx context.Context, tenantID, id string) bool
}

// TaskRecordStore 批量/灰度记录的持久化（TD-60 task 域 R6：重启不丢批次视图）。
// 与内存索引的关系：store 是事实源，进程内 batchStore 是缓存（同 TD-66 P1 路由持久化）。
// 只提供"按 ID 取 + 幂等 upsert"：面板按 batchID/canaryID 查；没有按状态筛选的消费方，
// 故不提供 List（内容整段进 Payload 的设计取舍见 model/task_record.go 头注释）。
type TaskRecordStore interface {
	// GetTaskRecord 按租户 + kind + ID 取单条（不存在/载荷解不出均返回 nil）。
	GetTaskRecord(ctx context.Context, tenantID, kind, id string) *TaskRecord
	// SaveTaskRecord 幂等 upsert。返回持久化错误（调用方据此告警，不假成功）。
	SaveTaskRecord(ctx context.Context, rec *TaskRecord) error
	// ListTaskRecords 返回指定 kind 的全部记录（跨租户），供控制面重启恢复内存索引。
	// 不存在该 kind 时返回空切片、nil error。
	ListTaskRecords(ctx context.Context, kind string) ([]*TaskRecord, error)
}

// ABACPolicyStore ABAC 策略持久化（批次47：策略镜像重启不丢 + 多副本一致）。
//
// 与控制面内存缓存的关系同 GatewayRouteStore：store 是事实源，abacPolicies 是评估缓存。
// 记录按 (TenantID, ID) 唯一；ID 由控制面按 tenantID|action|subject|resource 生成。
// Version 每次写穿自增，供多副本周期刷新只重建版本有变化的租户。
type ABACPolicyStore interface {
	// ListABACPolicyRecords 返回策略记录：tenantID=="" 返回全部租户；
	// 排序确定性（tenant_id, id 升序），供启动装载与周期刷新做稳定比对。
	ListABACPolicyRecords(ctx context.Context, tenantID string) []ABACPolicyRecord
	// UpsertABACPolicyRecord 按 (TenantID, ID) 幂等写穿：已存在则 version+1（CreatedAt 保留），
	// 不存在则 version=1。返回落库后的记录（含真实 Version/CreatedAt/UpdatedAt）与是否成功。
	// bool=false 表示后端失败，调用方不得把策略当作已持久化（也不得更新缓存）。
	UpsertABACPolicyRecord(ctx context.Context, p ABACPolicyRecord) (ABACPolicyRecord, bool)
	// DeleteABACPolicyRecord 按 (tenantID, id) 删除。返回是否删除成功（不存在返回 false）。
	DeleteABACPolicyRecord(ctx context.Context, tenantID, id string) bool
}

// ABACDecisionStore ABAC 决策审计日志持久化（M3：agent 决策回传）。
//
// 与控制面 POST /api/v1/agent/abac-decisions 的关系：handler 完成 per-agent HMAC 认证后
// 按身份回填 TenantID/AgentID，再经本接口批量落库（agent 自报租户一律忽略）。
// tenantID=="" 仅用于平台级运维视图；保留期清理以 ReceivedAt 为准。
type ABACDecisionStore interface {
	// AppendABACDecisionLogs 批量追加决策日志，返回实际接收条数。
	// 实现须对整批负责：返回 error 时调用方按未持久化处理（内存后端无 I/O 恒成功）。
	AppendABACDecisionLogs(ctx context.Context, logs []ABACDecisionLog) (int, error)
	// ListABACDecisionLogs 返回决策日志：tenantID=="" 返回全部租户；
	// 按 ReceivedAt 倒序（最新在前），limit 上限 1000（<=0 时按 1000 处理）。
	ListABACDecisionLogs(ctx context.Context, tenantID string, limit int) []ABACDecisionLog
	// DeleteABACDecisionLogsBefore 删除 ReceivedAt 早于 cutoff 的记录（保留期清理），
	// 返回删除条数。
	DeleteABACDecisionLogsBefore(ctx context.Context, cutoff time.Time) (int, error)
}

// ConfigStore 配置中心领域：Get/Set/Delete/List + 版本历史 + 发布。
// 按 (TenantID, Key) 唯一；每次 SetConfig 产生新版本并写入历史（ConfigHistory 查询）。
// PublishConfig 用于配置变更的灰度/广播触发（MVP 仅标记版本，后续可联动事件总线）。
type ConfigStore interface {
	// GetConfig 按 (tenantID, key) 返回当前配置项；不存在返回 (nil, false)。
	GetConfig(ctx context.Context, tenantID, key string) (*ConfigItem, bool)
	// SetConfig 写入/更新配置（按 key 幂等）。已存在则 Version+1 并写入历史；不存在则 Version=1。
	// 返回更新后的配置项。
	SetConfig(ctx context.Context, item *ConfigItem) *ConfigItem
	// DeleteConfig 删除配置（按 tenantID + key）。返回是否删除成功。
	DeleteConfig(ctx context.Context, tenantID, key string) bool
	// ListConfigs 列出指定租户的全部配置（按 key 升序）。
	ListConfigs(ctx context.Context, tenantID string) []*ConfigItem
	// ConfigHistory 返回指定配置的版本历史（按 version 升序；最多保留最近 N 条，N 由实现决定）。
	ConfigHistory(ctx context.Context, tenantID, key string) []*ConfigItem
	// PublishConfig 发布配置变更（标记当前版本为已发布；MVP 仅返回最新配置，后续可触发事件）。
	// 不存在返回 (nil, false)。
	PublishConfig(ctx context.Context, tenantID, key string) (*ConfigItem, bool)
}

// SecretStore 密钥管理领域：Get/Set/Delete/List + 轮换 + 版本历史。
// 按 (TenantID, Key, Version) 唯一标识一个密钥版本；RotateSecret 产生新版本。
// GetSecret 返回明文值（仅在内部流转；API 层须转为 SecretMeta 脱敏视图）。
type SecretStore interface {
	// GetSecret 按 (tenantID, key) 返回当前版本密钥明文项；不存在返回 (nil, false)。
	GetSecret(ctx context.Context, tenantID, key string) (*SecretItem, bool)
	// SetSecret 写入/轮换密钥（按 key 幂等）。已存在则 Version+1；不存在则 Version=1。
	// 返回更新后的密钥元信息（脱敏视图，不含 Value）。
	SetSecret(ctx context.Context, item *SecretItem, tenantID string) *SecretMeta
	// DeleteSecret 删除密钥（按 tenantID + key，含全部历史版本）。返回是否删除成功。
	DeleteSecret(ctx context.Context, tenantID, key string) bool
	// ListSecrets 列出指定租户的全部密钥元信息（脱敏视图，按 key 升序）。
	ListSecrets(ctx context.Context, tenantID string) []*SecretMeta
	// RotateSecret 轮换密钥：用新值产生新版本，保留已有 KeyType（入参 keyType 优先）。
	// 不存在则等价于 SetSecret（Version=1）。返回新版本元信息；audit 记录 rotate 动作。
	RotateSecret(ctx context.Context, tenantID, key, newValue, keyType, rotatedBy string) (*SecretMeta, error)
	// SecretVersions 返回指定密钥的全部版本元信息（按 version 升序）。
	SecretVersions(ctx context.Context, tenantID, key string) []*SecretMeta
	// AddSecretAccessLog 记录一次密钥访问审计（get/rotate/delete）。
	AddSecretAccessLog(ctx context.Context, tenantID, key, accessedBy, action string) error
	// GetSecretAccessLog 查询指定密钥的访问审计日志（按租户隔离，分页，accessed_at 降序）。
	GetSecretAccessLog(ctx context.Context, tenantID, key string, offset, limit int) ([]*SecretAccessLog, int, error)
}

// TicketStore 工单管理领域：创建/查询/更新/列表/关闭。
type TicketStore interface {
	// CreateTicket 创建工单。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的工单（含分配的 ID）。
	CreateTicket(ctx context.Context, tenantID string, t *Ticket) *Ticket
	// GetTicket 按 (tenantID, id) 返回单个工单（不存在返回 (nil, false)）。
	GetTicket(ctx context.Context, tenantID, id string) (*Ticket, bool)
	// UpdateTicket 更新工单（按 t.ID 定位，校验 tenantID 归属）。不存在或越权返回 (nil, false)。
	UpdateTicket(ctx context.Context, tenantID string, t *Ticket) (*Ticket, bool)
	// ListTickets 返回指定租户的工单列表（按 filter 过滤 + 按创建时间降序）。
	ListTickets(ctx context.Context, tenantID string, filter TicketFilter) []*Ticket
	// CloseTicket 关闭工单：置 Status="closed" + ResolvedAt=now。不存在或越权返回 (nil, false)。
	CloseTicket(ctx context.Context, tenantID, id string) (*Ticket, bool)
}

// TrafficStore 流量治理领域：CRUD + 启用/禁用。
type TrafficStore interface {
	CreatePolicy(ctx context.Context, tenantID string, p *TrafficPolicy) *TrafficPolicy
	GetPolicy(ctx context.Context, tenantID, id string) (*TrafficPolicy, bool)
	UpdatePolicy(ctx context.Context, tenantID string, p *TrafficPolicy) (*TrafficPolicy, bool)
	ListPolicies(ctx context.Context, tenantID string) []*TrafficPolicy
	DeletePolicy(ctx context.Context, tenantID, id string) bool
	EnablePolicy(ctx context.Context, tenantID, id string) (*TrafficPolicy, bool)
	DisablePolicy(ctx context.Context, tenantID, id string) (*TrafficPolicy, bool)
}

// PipelineStore CI/CD 流水线领域：模板 + 运行记录。
type PipelineStore interface {
	CreateTemplate(ctx context.Context, tenantID string, t *PipelineTemplate) *PipelineTemplate
	GetTemplate(ctx context.Context, tenantID, id string) (*PipelineTemplate, bool)
	ListTemplates(ctx context.Context, tenantID string) []*PipelineTemplate
	DeleteTemplate(ctx context.Context, tenantID, id string) bool
	CreateRun(ctx context.Context, tenantID string, r *PipelineRun) *PipelineRun
	GetRun(ctx context.Context, tenantID, id string) (*PipelineRun, bool)
	ListRuns(ctx context.Context, tenantID string, templateID string) []*PipelineRun
	UpdateRun(ctx context.Context, tenantID string, r *PipelineRun) (*PipelineRun, bool)
}

// ArgoCDStore ArgoCD 应用管理领域。
type ArgoCDStore interface {
	CreateApp(ctx context.Context, tenantID string, a *ArgoCDApp) *ArgoCDApp
	GetApp(ctx context.Context, tenantID, id string) (*ArgoCDApp, bool)
	UpdateApp(ctx context.Context, tenantID string, a *ArgoCDApp) (*ArgoCDApp, bool)
	ListApps(ctx context.Context, tenantID string) []*ArgoCDApp
	DeleteApp(ctx context.Context, tenantID, id string) bool
	SyncApp(ctx context.Context, tenantID, id string) (*ArgoCDApp, bool)
}

// ComplianceStore P3 合规报告领域：CRUD。
//
// 由合规检查引擎扫描设备产出 ComplianceReport，按 (TenantID, ID) 唯一标识。
// SaveReport 创建或更新报告（ID 为空时由 store 分配）；ListReports 按租户列出。
type ComplianceStore interface {
	// SaveReport 保存合规报告（ID 为空时由 store 分配随机 ID）。
	// TenantID 为空时归一为 default。返回持久化后的报告（含分配的 ID）。
	SaveReport(ctx context.Context, tenantID string, r *ComplianceReport) *ComplianceReport
	// GetReport 按 (tenantID, id) 返回单个合规报告（不存在返回 (nil, false)）。
	GetReport(ctx context.Context, tenantID, id string) (*ComplianceReport, bool)
	// ListReports 返回指定租户的全部合规报告（按创建时间降序）。
	ListReports(ctx context.Context, tenantID string) []*ComplianceReport
	// DeleteReport 删除合规报告，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteReport(ctx context.Context, tenantID, id string) bool
}

// BackupStore P3 灾备备份领域：CRUD。
//
// 由灾备恢复 API 创建 BackupRecord，按 (TenantID, ID) 唯一标识。
// CreateBackup 创建备份记录（ID 为空时由 store 分配）；ListBackups 按租户列出。
// UpdateBackup 推进备份记录状态机（creating→completed/failed 并回填真实 Size/Path）。
type BackupStore interface {
	// CreateBackup 创建备份记录（ID 为空时由 store 分配随机 ID）。
	// TenantID 为空时归一为 default。返回持久化后的记录（含分配的 ID）。
	CreateBackup(ctx context.Context, tenantID string, b *BackupRecord) *BackupRecord
	// GetBackup 按 (tenantID, id) 返回单个备份记录（不存在返回 (nil, false)）。
	GetBackup(ctx context.Context, tenantID, id string) (*BackupRecord, bool)
	// ListBackups 返回指定租户的全部备份记录（按创建时间降序）。
	ListBackups(ctx context.Context, tenantID string) []*BackupRecord
	// UpdateBackup 更新备份记录的 status/size/path（按 rec.ID 定位，校验 tenantID 归属）。
	// 用于后台归档 goroutine 将 creating 推进为 completed（回填真实 Size/Path）或 failed。
	// 不存在或租户不匹配返回 false。
	UpdateBackup(ctx context.Context, tenantID string, rec *BackupRecord) bool
	// DeleteBackup 删除备份记录，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteBackup(ctx context.Context, tenantID, id string) bool
}

// NetworkStore 网络管理领域（Phase 4）：网络设备 CRUD + 监控指标 + 配置下发。
//
// 与 DeviceStore（纳管主机/agent）解耦——NetworkDevice 是网络拓扑中的网络设备
// （switch/router/firewall/load_balancer），通过 SNMP/CLI 管理而非 agent。
// 按 (TenantID, ID) 唯一标识，按 TenantID 隔离。
type NetworkStore interface {
	// CreateNetworkDevice 创建网络设备（ID 为空时由 store 分配随机 ID）。
	// TenantID 为空时归一为 default。返回持久化后的设备（含分配的 ID）。
	CreateNetworkDevice(ctx context.Context, tenantID string, d *NetworkDevice) *NetworkDevice
	// GetNetworkDevice 按 (tenantID, id) 返回单个网络设备（不存在返回 (nil, false)）。
	GetNetworkDevice(ctx context.Context, tenantID, id string) (*NetworkDevice, bool)
	// ListNetworkDevices 返回指定租户的全部网络设备（按创建时间降序）。
	ListNetworkDevices(ctx context.Context, tenantID string) []*NetworkDevice
	// UpdateNetworkDevice 更新网络设备（按 d.ID 定位，校验 tenantID 归属）。不存在或越权返回 (nil, false)。
	UpdateNetworkDevice(ctx context.Context, tenantID string, d *NetworkDevice) (*NetworkDevice, bool)
	// DeleteNetworkDevice 删除网络设备，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteNetworkDevice(ctx context.Context, tenantID, id string) bool
	// StoreNetworkMetrics 存储网络设备监控指标（按 deviceID 关联，保留最近 N 条历史）。
	StoreNetworkMetrics(ctx context.Context, deviceID string, m *NetworkMetrics)
	// GetNetworkMetrics 返回网络设备最近一次监控指标（不存在返回 nil）。
	GetNetworkMetrics(ctx context.Context, deviceID string) *NetworkMetrics
	// UpdateNetworkConfig 下发网络配置（更新 d.Config 字段，返回更新后的设备）。
	UpdateNetworkConfig(ctx context.Context, tenantID, id, config string) (*NetworkDevice, bool)
	// QueryNetworkMetrics 查询指定租户最近时间窗口内的聚合指标均值。
	QueryNetworkMetrics(ctx context.Context, tenantID string, since time.Time) map[string]float64
}

// AutomationStore 自动化闭环领域（Phase 4）：规则 CRUD + 启用/禁用 + 执行记录。
//
// 规则由触发器（Trigger）+ 动作列表（Actions）组成"条件→动作"闭环。
// 按 (TenantID, ID) 唯一标识，按 TenantID 隔离。
type AutomationStore interface {
	// CreateAutomationRule 创建自动化规则（ID 为空时由 store 分配随机 ID）。
	// TenantID 为空时归一为 default。返回持久化后的规则（含分配的 ID）。
	CreateAutomationRule(ctx context.Context, tenantID string, r *AutomationRule) *AutomationRule
	// GetAutomationRule 按 (tenantID, id) 返回单个规则（不存在返回 (nil, false)）。
	GetAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool)
	// ListAutomationRules 返回指定租户的全部规则（按创建时间降序）。
	ListAutomationRules(ctx context.Context, tenantID string) []*AutomationRule
	// UpdateAutomationRule 更新规则（按 r.ID 定位，校验 tenantID 归属）。不存在或越权返回 (nil, false)。
	UpdateAutomationRule(ctx context.Context, tenantID string, r *AutomationRule) (*AutomationRule, bool)
	// DeleteAutomationRule 删除规则，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteAutomationRule(ctx context.Context, tenantID, id string) bool
	// EnableAutomationRule 启用规则（置 Enabled=true）。不存在或越权返回 (nil, false)。
	EnableAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool)
	// DisableAutomationRule 禁用规则（置 Enabled=false）。不存在或越权返回 (nil, false)。
	DisableAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool)
	// CreateAutomationExecution 创建执行记录（ID 为空时由 store 分配随机 ID）。
	CreateAutomationExecution(ctx context.Context, tenantID string, e *AutomationExecution) *AutomationExecution
	// GetAutomationExecution 按 (tenantID, id) 返回单条执行记录（不存在返回 (nil, false)）。
	GetAutomationExecution(ctx context.Context, tenantID, id string) (*AutomationExecution, bool)
	// ListAutomationExecutions 返回指定租户的执行记录列表（按开始时间降序，limit<=0 时返回全部）。
	ListAutomationExecutions(ctx context.Context, tenantID string, limit int) []*AutomationExecution
}

// SLOStore SLO 管理领域：CRUD + SLI 状态查询。
type SLOStore interface {
	// CreateSLO 创建 SLO。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的 SLO（含分配的 ID）。
	CreateSLO(ctx context.Context, tenantID string, slo *SLO) *SLO
	// GetSLO 按 (tenantID, id) 返回单个 SLO（不存在返回 (nil, false)）。
	GetSLO(ctx context.Context, tenantID, id string) (*SLO, bool)
	// UpdateSLO 更新 SLO（按 slo.ID 定位，校验 tenantID 归属）。不存在或越权返回 (nil, false)。
	UpdateSLO(ctx context.Context, tenantID string, slo *SLO) (*SLO, bool)
	// ListSLOs 返回指定租户的全部 SLO（按创建时间升序）。
	ListSLOs(ctx context.Context, tenantID string) []*SLO
	// DeleteSLO 删除 SLO，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteSLO(ctx context.Context, tenantID, id string) bool
	// SLIStatus 返回指定 SLO 下各 SLI 的当前状态（MVP 返回模拟状态）。
	SLIStatus(ctx context.Context, tenantID, id string) []*SLIStatus
}

// WebhookStore P5 Webhook 管理：CRUD + 投递记录。
type WebhookStore interface {
	// CreateWebhook 创建 Webhook。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的 Webhook（含分配的 ID）。
	CreateWebhook(ctx context.Context, tenantID string, wh *Webhook) *Webhook
	// GetWebhook 按 (tenantID, id) 返回单个 Webhook（不存在返回 (nil, false)）。
	GetWebhook(ctx context.Context, tenantID, id string) (*Webhook, bool)
	// UpdateWebhook 更新 Webhook（按 wh.ID 定位，校验 tenantID 归属）。不存在或越权返回 (nil, false)。
	UpdateWebhook(ctx context.Context, tenantID string, wh *Webhook) (*Webhook, bool)
	// ListWebhooks 返回指定租户的全部 Webhook（按创建时间降序）。
	ListWebhooks(ctx context.Context, tenantID string) []*Webhook
	// DeleteWebhook 删除 Webhook，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteWebhook(ctx context.Context, tenantID, id string) bool
	// ListWebhookDeliveries 返回指定 Webhook 的投递记录（按投递时间降序）。
	ListWebhookDeliveries(ctx context.Context, tenantID, webhookID string) []*WebhookDelivery
	// RecordWebhookDelivery 记录一条 Webhook 投递记录（供 controlplane test handler 调用）。
	// 返回深拷贝的投递记录；后端未持久化时返回 nil（调用方据此降级为模拟响应）。
	// 提升至接口以消除 controlplane/webhook.go 中对 *MemoryStore 的类型断言，
	// 让 SQLStore（桩）/MultiSchemaStore（委托路由）均走统一调用路径（M3）。
	RecordWebhookDelivery(ctx context.Context, tenantID, webhookID, event, payload string, statusCode int, response, errStr string) *WebhookDelivery
}

// ScriptStore P5 自定义脚本：CRUD + 执行记录。
type ScriptStore interface {
	// CreateScript 创建脚本。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的脚本（含分配的 ID）。
	CreateScript(ctx context.Context, tenantID string, s *Script) *Script
	// GetScript 按 (tenantID, id) 返回单个脚本（不存在返回 (nil, false)）。
	GetScript(ctx context.Context, tenantID, id string) (*Script, bool)
	// UpdateScript 更新脚本（按 s.ID 定位，校验 tenantID 归属）。不存在或越权返回 (nil, false)。
	UpdateScript(ctx context.Context, tenantID string, s *Script) (*Script, bool)
	// ListScripts 返回指定租户的全部脚本（按创建时间降序）。
	ListScripts(ctx context.Context, tenantID string) []*Script
	// DeleteScript 删除脚本，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteScript(ctx context.Context, tenantID, id string) bool
	// ListScriptExecutions 返回指定脚本的执行记录（按开始时间降序）。
	ListScriptExecutions(ctx context.Context, tenantID, scriptID string) []*ScriptExecution
	// RecordScriptExecution 记录一条脚本执行记录（供 controlplane execute handler 调用）。
	// ID 为空时由 store 分配随机 ID；StartedAt 为零值时填当前时间。
	// 返回深拷贝的执行记录；后端未持久化时返回 nil（调用方据此降级为模拟响应）。
	// 提升至接口以消除 controlplane/script.go 中对 *MemoryStore 的类型断言，
	// 让 SQLStore（桩）/MultiSchemaStore（委托路由）均走统一调用路径（M3）。
	RecordScriptExecution(ctx context.Context, tenantID, scriptID, deviceID, status, stdout, stderr string, startedAt time.Time, finishedAt *time.Time) *ScriptExecution
}

// TenantStore P6 租户管理：CRUD + 启停。
type TenantStore interface {
	// CreateTenant 创建租户。ID 为空时由 store 分配随机 ID。
	// 返回持久化后的租户（含分配的 ID）。
	CreateTenant(ctx context.Context, tenant *Tenant) *Tenant
	// GetTenant 按 ID 返回单个租户（不存在返回 (nil, false)）。
	GetTenant(ctx context.Context, id string) (*Tenant, bool)
	// UpdateTenant 更新租户（按 tenant.ID 定位）。不存在返回 (nil, false)。
	UpdateTenant(ctx context.Context, tenant *Tenant) (*Tenant, bool)
	// ListTenants 返回全部租户（按创建时间升序）。
	ListTenants(ctx context.Context) []*Tenant
	// DeleteTenant 按 ID 删除租户。不存在返回 false。
	DeleteTenant(ctx context.Context, id string) bool
}

// APIKeyStore P6 API Key 管理：CRUD + 启停。
type APIKeyStore interface {
	// CreateAPIKey 创建 API Key。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。返回持久化后的 API Key（含分配的 ID）。
	CreateAPIKey(ctx context.Context, tenantID string, key *APIKey) *APIKey
	// GetAPIKey 按 (tenantID, id) 返回单个 API Key（不存在返回 (nil, false)）。
	GetAPIKey(ctx context.Context, tenantID, id string) (*APIKey, bool)
	// UpdateAPIKey 更新 API Key（按 key.ID 定位，校验 tenantID 归属）。不存在或越权返回 (nil, false)。
	UpdateAPIKey(ctx context.Context, tenantID string, key *APIKey) (*APIKey, bool)
	// ListAPIKeys 返回指定租户的全部 API Key（按创建时间降序）。
	// tenantID 为空串时返回全部租户的 API Key（供 platform.APIKeyManager.ValidateKey 全租户扫描）。
	ListAPIKeys(ctx context.Context, tenantID string) []*APIKey
	// DeleteAPIKey 删除 API Key，返回是否删除成功（不存在或租户不匹配返回 false）。
	DeleteAPIKey(ctx context.Context, tenantID, id string) bool
}

// PluginStore P6 插件市场：CRUD + 安装/卸载。
type PluginStore interface {
	// CreatePlugin 创建插件。ID 为空时由 store 分配随机 ID。
	// 返回持久化后的插件（含分配的 ID）。
	CreatePlugin(ctx context.Context, plugin *Plugin) *Plugin
	// GetPlugin 按 ID 返回单个插件（不存在返回 (nil, false)）。
	GetPlugin(ctx context.Context, id string) (*Plugin, bool)
	// UpdatePlugin 更新插件（按 plugin.ID 定位）。不存在返回 (nil, false)。
	UpdatePlugin(ctx context.Context, plugin *Plugin) (*Plugin, bool)
	// ListPlugins 返回全部插件（按创建时间升序）。
	ListPlugins(ctx context.Context) []*Plugin
	// DeletePlugin 按 ID 删除插件，按 tenantID 校验归属，不存在或越权返回 false。
	DeletePlugin(ctx context.Context, id, tenantID string) bool
}

// BillingStore P6 计费：计划/订阅/账单 CRUD。
type BillingStore interface {
	// CreateBillingPlan 创建订阅计划。ID 为空时由 store 分配随机 ID。
	CreateBillingPlan(ctx context.Context, plan *SubscriptionPlan) *SubscriptionPlan
	// GetBillingPlan 按 ID 返回单个订阅计划（不存在返回 (nil, false)）。
	GetBillingPlan(ctx context.Context, id string) (*SubscriptionPlan, bool)
	// ListBillingPlans 返回全部订阅计划（按创建时间升序）。
	ListBillingPlans(ctx context.Context) []*SubscriptionPlan
	// UpdateBillingPlan 更新订阅计划（按 plan.ID 定位）。不存在返回 (nil, false)。
	UpdateBillingPlan(ctx context.Context, plan *SubscriptionPlan) (*SubscriptionPlan, bool)
	// DeleteBillingPlan 按 ID 删除订阅计划。不存在返回 false。
	DeleteBillingPlan(ctx context.Context, id string) bool
	// CreateSubscription 创建订阅。ID 为空时由 store 分配随机 ID。
	CreateSubscription(ctx context.Context, sub *Subscription) *Subscription
	// GetSubscription 按 ID 返回单个订阅（不存在返回 (nil, false)）。
	GetSubscription(ctx context.Context, id string) (*Subscription, bool)
	// ListSubscriptions 返回指定租户的全部订阅（按创建时间降序）。
	ListSubscriptions(ctx context.Context, tenantID string) []*Subscription
	// UpdateSubscription 更新订阅（按 sub.ID 定位）。不存在返回 (nil, false)。
	UpdateSubscription(ctx context.Context, sub *Subscription) (*Subscription, bool)
	// DeleteSubscription 按 ID 删除订阅，按 tenantID 校验归属，不存在或越权返回 false。
	DeleteSubscription(ctx context.Context, id, tenantID string) bool
	// CreateInvoice 创建账单。ID 为空时由 store 分配随机 ID。
	CreateInvoice(ctx context.Context, inv *Invoice) *Invoice
	// GetInvoice 按 ID 返回单个账单（不存在返回 (nil, false)）。
	GetInvoice(ctx context.Context, id string) (*Invoice, bool)
	// ListInvoices 返回指定租户的全部账单（按创建时间降序）。
	ListInvoices(ctx context.Context, tenantID string) []*Invoice
	// DeleteInvoice 按 ID 删除账单，按 tenantID 校验归属，不存在或越权返回 false。
	DeleteInvoice(ctx context.Context, id, tenantID string) bool
	// CalculateUsage 计算指定租户的资源用量统计。
	CalculateUsage(ctx context.Context, tenantID string) (*Usage, bool)
}

// Store 控制面注册表的可插拔持久化组合接口。
// 由 36 个领域小接口组合而成（拆分 6 + 用户中心扩展 5 + K8s 集群管理 1 + OS/中间件模板 1 +
// 刷新令牌 1 + 静默/通知 3 + agent 日志 1 + 配额 1 + P0.3 服务发现/配置/密钥 3 +
// P1 工单/SLO 2 + P2 流量/流水线/ArgoCD 3 + P3 合规/灾备 2 + P4 网络/自动化 2 +
// P5 Webhook/脚本 2 + P6 租户/APIKey/插件/计费 4 + AI 提案 outbox 1），
// 方法签名刻意与旧版内存 Registry 保持一致，便于平滑替换。
// 数据本地化，默认 memory；生产可切换 mysql（MySQL/Redis 私有部署）。
//
// 消费方可按需依赖最小子接口（如 provision 只需 TokenStore），当前保留 Store
// 组合接口向后兼容，后续可渐进迁移到小接口以降低耦合。
type Store interface {
	DeviceStore
	TaskStore
	AlertStore
	AIChangeOutboxStore // AI 提案 outbox：幂等、TTL 租约与 fencing epoch
	AuditStore
	TokenStore
	LeaderStore
	UserStore             // 用户中心：注册/登录/CRUD
	RoleStore             // 角色管理：CRUD
	PermissionStore       // 权限列表：只读
	K8sClusterStore       // K8s 集群管理：CRUD（Phase 3）
	TemplateStore         // OS/中间件部署模板：CRUD
	RefreshTokenStore     // 刷新令牌：续期/吊销
	SilenceStore          // 静默规则：标签匹配 + 时间窗口抑制（M2）
	NotifyChannelStore    // 通知渠道：CRUD（M2）
	NotifyTemplateStore   // 通知模板：CRUD（M2）
	AgentLogStore         // agent 日志上报：落库 + 检索
	QuotaStore            // 租户配额：Get/Set（多租户资源配额）
	ServiceDiscoveryStore // P0.3 服务发现：注册/心跳/实例查询
	GatewayRouteStore     // TD-66 P1：API 网关路由规则持久化（重启不丢）
	TaskRecordStore       // TD-60 task 域 R6：批量/灰度记录持久化（重启不丢批次视图）
	ABACPolicyStore       // 批次47：ABAC 策略持久化（重启不丢 + 多副本版本刷新）
	ABACDecisionStore     // M3：ABAC 决策审计日志（agent 决策回传 + 保留期清理）
	ConfigStore           // P0.3 配置中心：Get/Set/版本历史/发布
	SecretStore           // P0.3 密钥管理：Get/Set/轮换/版本历史
	TicketStore           // P1 工单管理：创建/查询/更新/关闭
	SLOStore              // P1 SLO 管理：CRUD + SLI 状态
	TrafficStore          // P2 流量治理：策略 CRUD + 启停
	PipelineStore         // P2 CI/CD 流水线：模板 + 运行记录
	ArgoCDStore           // P2 ArgoCD 应用：CRUD + 同步
	ComplianceStore       // P3 合规报告：CRUD
	BackupStore           // P3 灾备备份：CRUD
	NetworkStore          // P4 网络管理：设备 CRUD + 指标 + 配置下发
	AutomationStore       // P4 自动化闭环：规则 CRUD + 启停 + 执行记录
	WebhookStore          // P5 Webhook：CRUD + 投递记录
	ScriptStore           // P5 自定义脚本：CRUD + 执行记录
	TenantStore           // P6 租户管理：CRUD
	APIKeyStore           // P6 API Key 管理：CRUD
	PluginStore           // P6 插件市场：CRUD
	BillingStore          // P6 计费：计划/订阅/账单 CRUD
	CloudAccountStore     // Wave 2-B 云账号：CRUD + 同步
	CloudResourceStore    // Wave 2-B 云资源：CRUD + 按账号删除

	// WithDemo 设置是否开启演示模式：开启时每个 agent 注册预置 uname -a 示例任务。
	WithDemo(bool) Store
}

// CloudAccountStore 云账号持久化领域（Wave 2-B）：CRUD + 同步状态回写。
// 明文凭据不落库：CredentialsRef 仅指向 SecretItem。
// 按 TenantID 隔离（List/Update/Delete 由调用方按 actx.TenantID 过滤或校验）。
type CloudAccountStore interface {
	// CreateCloudAccount 创建云账号。ID 为空时由 store 分配随机 ID；
	// TenantID 为空时归一为 default。Status 默认 active，SyncStatus 默认 pending。
	CreateCloudAccount(ctx context.Context, acct *CloudAccount) error
	// GetCloudAccount 按 ID 返回单个云账号（不存在返回 (nil, nil error / nil)）。
	GetCloudAccount(ctx context.Context, id string) (*CloudAccount, error)
	// ListCloudAccounts 返回指定租户的云账号列表（分页，总数）。
	ListCloudAccounts(ctx context.Context, tenantID string, offset, limit int) ([]*CloudAccount, int, error)
	// UpdateCloudAccount 按 ID 部分更新（updates 为字段->值映射）。不存在返回 error。
	UpdateCloudAccount(ctx context.Context, id string, updates map[string]interface{}) error
	// DeleteCloudAccount 按 ID 删除云账号，返回是否删除成功（不存在返回 false）。
	DeleteCloudAccount(ctx context.Context, id string) error
	// SyncCloudAccount 回写同步状态（syncStatus/discoveredCount/lastSyncAt/updated_at）。
	SyncCloudAccount(ctx context.Context, id string, syncStatus string, discoveredCount int) error
}

// CloudResourceStore 云资源持久化领域（Wave 2-B 云资源）：CRUD + 按账号批量删除。
// 按 (CloudAccountID, ResourceType, ResourceID) 去重，按 TenantID 隔离。
type CloudResourceStore interface {
	// CreateCloudResource 创建云资源。ID 为空时由 store 分配随机 ID。
	CreateCloudResource(ctx context.Context, res *CloudResource) error
	// GetCloudResource 按 ID 返回单个云资源（不存在返回 (nil, error)）。
	GetCloudResource(ctx context.Context, id string) (*CloudResource, error)
	// UpdateCloudResource 更新云资源（部分字段）。
	UpdateCloudResource(ctx context.Context, id string, updates map[string]interface{}) error
	// ListCloudResources 返回指定租户的云资源列表（可按 accountID / resourceType 过滤，分页，总数）。
	ListCloudResources(ctx context.Context, tenantID string, accountID string, resourceType string, offset, limit int) ([]*CloudResource, int, error)
	// DeleteCloudResource 删除单个云资源。
	DeleteCloudResource(ctx context.Context, id string) error
	// DeleteCloudResourcesByAccount 删除指定云账号下全部云资源，返回删除条数。
	DeleteCloudResourcesByAccount(ctx context.Context, accountID string) error
}
