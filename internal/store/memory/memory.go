package memory

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Levango7/OpsMesh/internal/cron"
	"github.com/Levango7/OpsMesh/internal/dag"
	"github.com/Levango7/OpsMesh/internal/events"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
	"github.com/Levango7/OpsMesh/internal/store/storekit"
)

// MemoryStore 内存实现：逻辑与原 controlplane.Registry 一致（单机、并发安全）。
// 作为默认后端，不依赖任何外部存储，保证无 MySQL/Redis 也能 go build 并直接起。
type MemoryStore struct {
	mu       sync.RWMutex
	agents   map[string]*proto.AgentInfo
	segments map[string][]*proto.DeviceInfo // segment -> 设备列表
	tasks    map[string][]*proto.Task       // agentID -> 任务列表
	// tasksByID 为 tasks 的辅助索引：taskID -> 任务指针。
	// 用于 ApproveTask/RejectTask/CancelTask/TaskByID 等按 taskID 直查的路径，
	// 避免遍历 m.tasks（O(N) → O(1)）。由 addTaskLocked 在任务入表时同步维护，
	// 任务从不删除（无 delete task 路径），故无需处理索引移除。
	// 与 m.tasks 同由 m.mu 保护并发安全。
	tasksByID map[string]*proto.Task
	// approvals 记录批准时的任务内容指纹（taskID -> sha256 hex）；缺失表示旧审批，兼容放行。
	approvals map[string]string
	results   map[string][]*proto.TaskResult // agentID -> 上报结果
	audits    []*proto.AuditEvent            // 审计事件（留痕）
	alerts    []*proto.Alert                 // 告警事件（M7）
	// resolutions 按 tenantID|resolutionID 保存全部回执；另两个索引分别
	// 定位 Change 的最高 sequence 与租户级 idempotency_key。
	resolutions           map[string]*proto.ResolutionReceipt
	resolutionLatest      map[string]string
	resolutionIdempotency map[string]string
	assessments           map[string]*proto.RecommendationAssessment
	assessmentIdempotency map[string]string
	aiOutbox              map[string]*aiOutboxRecord
	seq                   int        // 自增序号，用于生成 agentID
	bus                   events.Bus // 事件总线；可 nil（测试/默认 noop）
	demo                  bool       // 演示模式：开启时注册预置 uname -a
	// 自动纳管闭环：install token 的 HMAC 签名密钥与已签发 token 登记表。
	// secret 为空时由 NewMemoryStore 随机生成（单实例 MVP）；多副本须一致（经 WithSecret 注入）。
	secret string
	tokens map[string]*tokenMeta // token -> 元数据（一次性、限时）
	// 用户中心（RBAC）：users/roles/permissions 内存表。
	// permissions 为预定义权限（按组分类），初始化时填充，运行期只读。
	// users/roles 支持 CRUD；密码以 bcrypt 哈希存于 User.PasswordHash。
	users       map[string]*User // id -> user
	usersByName map[string]*User // username -> user（登录 O(1) 直查）
	roles       map[string]*Role // id -> role
	permissions []*Permission    // 预定义权限列表（只读）
	// 设备实时监控指标：deviceID -> 环形缓冲（保留最近 N 条历史快照）。
	// 默认 2h/240 条（30s 采样间隔），供 GET /api/v1/devices/{id}/metrics?range=2h 查询历史时序。
	// DeviceMetrics() 返回最新值（向后兼容），DeviceMetricsHistory() 返回历史序列。
	deviceMetrics map[string]*storekit.MetricsRing
	// K8s 集群配置（Phase 3）：clusterID -> 集群配置。
	// 与 deviceMetrics 同样由 m.mu 保护并发安全；Kubeconfig 为敏感内容，API 层负责脱敏。
	k8sClusters map[string]*K8sCluster
	// gRPC agent 身份绑定：agentID -> HMAC 签名密钥（32 字节 hex）。
	// 由 Register 时为每个 agent 随机生成；agent 拉任务/上报/轮询取消时用此密钥签名，
	// 控制面据此验证 agent 身份，不再纯信任 agent 自报的 AgentID。
	agentSecrets map[string]string
	// 告警规则：ruleID -> 规则。由 m.mu 保护并发安全。
	// 控制面告警引擎周期评估 Enabled 规则，按 Metric/Op/Threshold 比对设备最新指标，
	// 持续 ForDuration 满足则产出 Alert（M7）。
	alertRules map[string]*AlertRule
	// OS 安装模板：templateID -> 模板。由 m.mu 保护并发安全。
	// 用于 自动纳管闭环的「裸机→OS→agent」全自动安装链路；Config 为敏感内容，API 层负责脱敏。
	osTemplates map[string]*OSTemplate
	// 中间件部署模板：templateID -> 模板。由 m.mu 保护并发安全。
	// 供「应用编排→中间件实例化」复用；Config 为敏感内容，API 层负责脱敏。
	middlewareTemplates map[string]*MiddlewareTemplate
	// 刷新令牌：tokenHash -> refresh token。由 m.mu 保护并发安全。
	// key 为明文 token 的 SHA-256 摘要（明文不落库）；value 为元信息。
	// 用于 access token 过期后的无感续期；登出/吊销时按摘要删除。
	refreshTokens map[string]*RefreshToken
	// M2 集成：静默规则（按标签匹配 + 时间窗口抑制告警事件）。
	// key 为 SilenceRule.ID；由 m.mu 保护并发安全。
	silences map[string]*SilenceRule
	// M2 集成：通知渠道（钉钉/企业微信/飞书/Slack/邮件/Webhook）。
	// key 为 NotifyChannel.ID；由 m.mu 保护并发安全。Config 为敏感内容，API 层负责脱敏。
	notifyChannels map[string]*NotifyChannel
	// M2 集成：通知模板（标题/正文 text/template 变量替换）。
	// key 为 NotifyTemplate.ID；由 m.mu 保护并发安全。
	notifyTemplates map[string]*NotifyTemplate
	// 多租户资源配额：tenantID -> 配额配置。
	// 由 m.mu 保护并发安全；未设置配额的租户在 QuotaManager 中回退到默认配额。
	quotaConfigs map[string]*QuotaConfig
	// TD-97 ① 预算持久化：tenantID -> TokenBudget。
	// 由 m.mu 保护并发安全。
	budgets map[string]*TokenBudget
	// TD-97 ① 预算告警历史。
	budgetAlerts []BudgetAlert
	// 批次47 ABAC 策略持久化：tenantID -> policyID -> 记录（租户分区，隔离由外层 map 保证）。
	// 由 m.mu 保护并发安全；version 每次 upsert 自增，供控制面多副本刷新比对。
	abacPolicies map[string]map[string]ABACPolicyRecord
	// M3 ABAC 决策审计日志：按追加顺序（≈ ReceivedAt 升序）保存，ID 单调递增。
	// 由 m.mu 保护并发安全；容量上限见 ABACDecisionLogsPerTenantCap / ABACDecisionLogsGlobalCap，
	// 超限时丢弃最旧记录（保留期清理另由 DeleteABACDecisionLogsBefore 负责）。
	abacDecisionLogs []ABACDecisionLog
	abacDecisionSeq  int64
	// agent 日志上报：已落库的 LogReport 批次列表。
	// 按 tenantID + logName 分组检索（线性遍历，MVP 内存后端够用；
	// 生产高频场景应由 logstore.SQLLogStore / Loki / ES 承担检索侧）。
	// 由 m.mu 保护并发安全。
	agentLogs []proto.LogReport
	// agentLogLines 为 agentLogs 当前总行数，用于 O(1) 判定是否超过 storekit.MaxAgentLogLines（P1-4）。
	agentLogLines int
	// P0.3 服务发现 / 配置中心 / 密钥管理 内存表（按 tenantID 隔离）。
	// 由 m.mu 保护并发安全；key 形如 "tenantID|key" 或 serviceID。
	services map[string]*ServiceInstance // serviceID -> 实例
	// TD-66 P1：API 网关路由规则（按 tenantID -> ruleID）。
	gatewayRoutes map[string]map[string]*GatewayRoute
	taskRecords   map[string]map[string]*TaskRecord // TD-60 R6：批量/灰度记录（tenant → kind|id → rec）
	configs       map[string]*ConfigItem            // tenantID|key -> 配置项（当前版本）
	configHistory map[string][]*ConfigItem          // tenantID|key -> 版本历史（升序，最近 N 条）
	// 密钥加密密钥（32 字节 AES-256）；空则不加密，存引用。
	secretKey []byte
	// 密钥管理：secrets 表存 ${provider:key} 引用或 enc:v1: 加密密文。
	secrets          map[string]*SecretItem   // tenantID|key -> 当前版本密钥明文
	secretMetas      map[string]*SecretMeta   // tenantID|key -> 当前版本元信息（脱敏）
	secretVersions   map[string][]*SecretMeta // tenantID|key -> 全部版本元信息（升序）
	secretAccessLogs []*SecretAccessLog       // 密钥访问审计日志（按租户/key 过滤）
	// Phase 1 工单管理：ticketID -> 工单。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	tickets map[string]*Ticket
	// Phase 1 SLO 管理：sloID -> SLO。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	slos map[string]*SLO
	// Phase 2 流量治理：policyID -> 策略。
	trafficPolicies map[string]*TrafficPolicy
	// Phase 2 CI/CD 流水线：templateID -> 模板。
	pipelineTemplates map[string]*PipelineTemplate
	// Phase 2 CI/CD 流水线：runID -> 运行记录。
	pipelineRuns map[string]*PipelineRun
	// Phase 2 ArgoCD 应用：appID -> 应用。
	argocdApps map[string]*ArgoCDApp
	// Phase 3 合规报告：reportID -> 报告。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	complianceReports map[string]*ComplianceReport
	// Phase 3 灾备备份：backupID -> 备份记录。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	backups map[string]*BackupRecord
	// Phase 4 网络管理：networkDeviceID -> 网络设备。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	networkDevices map[string]*NetworkDevice
	// Phase 4 网络设备监控指标历史：deviceID -> 指标列表（最近 N 条）。
	networkMetricsHistory map[string][]*NetworkMetrics
	// Phase 4 自动化闭环：ruleID -> 自动化规则。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	automationRules map[string]*AutomationRule
	// Phase 4 自动化执行记录：executionID -> 执行记录。
	automationExecutions map[string]*AutomationExecution
	// Phase 5 Webhook 配置：webhookID -> Webhook。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	webhooks map[string]*Webhook
	// Phase 5 Webhook 投递记录：deliveryID -> 投递记录。
	webhookDeliveries map[string]*WebhookDelivery
	// Phase 5 自定义脚本：scriptID -> Script。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	scripts map[string]*Script
	// Phase 5 脚本执行记录：executionID -> 执行记录。
	scriptExecutions map[string]*ScriptExecution
	// Phase 6 租户管理：tenantID -> Tenant。
	// 由 m.mu 保护并发安全。
	tenants map[string]*Tenant
	// Phase 6 API Key 管理：apiKeyID -> APIKey。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	apiKeys map[string]*APIKey
	// Phase 6 插件市场：pluginID -> Plugin。
	// 由 m.mu 保护并发安全。
	plugins map[string]*Plugin
	// Phase 6 计费订阅计划：planID -> SubscriptionPlan。
	// 由 m.mu 保护并发安全。
	billingPlans map[string]*SubscriptionPlan
	// Phase 6 计费订阅：subscriptionID -> Subscription。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	subscriptions map[string]*Subscription
	// Phase 6 计费账单：invoiceID -> Invoice。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	invoices map[string]*Invoice
	// Wave 2-B 云账号：accountID -> 云账号。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	cloudAccounts map[string]*CloudAccount
	// Wave 2-B 云资源：resourceID -> 云资源。
	// 由 m.mu 保护并发安全；按 tenantID 隔离。
	cloudResources map[string]*CloudResource
	// Wave 4-B 幂等： "tenantID|idempotencyKey" -> 条目（TTL 24h，内存后端重启即丢）。
	idempotencyKeys map[string]idempotencyEntry
}

// idempotencyEntry 幂等键映射条目。
type idempotencyEntry struct {
	taskID    string
	createdAt time.Time
}

// idempotencyCacheKey 构造幂等键的 map 键。
func idempotencyCacheKey(tenantID, key string) string { return tenantID + "|" + key }

// tokenMeta B1 install token 元数据：一次性、限时，消费后标记 consumed。
type tokenMeta struct {
	deviceID  string
	tenantID  string
	expiresAt time.Time
	consumed  bool
}

// WithBus 注入事件总线（store 构造后由控制面注入，避免改动所有构造调用点）。
// 线程安全：必须在 Start/首次并发访问前调用，非并发安全。
func (m *MemoryStore) WithBus(b events.Bus) *MemoryStore {
	m.bus = b
	return m
}

// WithDemo 设置演示模式：开启时 Register 预置 uname -a 示例任务。
// 线程安全：必须在 Start/首次并发访问前调用，非并发安全。
func (m *MemoryStore) WithDemo(b bool) Store {
	m.demo = b
	// 演示模式：仅 --demo 开启时预置示例告警，避免污染生产。
	// 让 M7 监控告警 tab 在本地预览中即可见、可操作（确认/静默）。
	if b {
		now := time.Now()
		m.addAlertLocked(&proto.Alert{
			AlertID:   "alert-demo-1",
			TenantID:  "default",
			DeviceID:  "dev-demo-01",
			AgentID:   "agent-demo",
			Severity:  "critical",
			Message:   "示例告警：核心服务进程异常退出（demo）",
			CreatedAt: now.Add(-35 * time.Minute),
		})
		m.addAlertLocked(&proto.Alert{
			AlertID:   "alert-demo-2",
			TenantID:  "default",
			DeviceID:  "dev-demo-02",
			AgentID:   "agent-demo",
			Severity:  "warning",
			Message:   "示例告警：磁盘使用率超过 85%（demo）",
			CreatedAt: now.Add(-12 * time.Minute),
		})
	}
	return m
}

// SeedDemoTopology 在 --demo 时主动播种若干 agent / 设备 / 任务，
// 让控制台（运维中枢 / 部署中心 / 监控告警 / 配置库上下文）在无真实 agent 进程时也能完整演示。
// 仅由 controlplane 在 demo 模式调用（selectStore 之后）；单测直接构造 NewMemoryStore 不受影响。
// 幂等：若已存在 agent 则跳过，避免重复播种。
func (m *MemoryStore) SeedDemoTopology() {
	if !m.demo {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.agents) > 0 {
		return // 已播种，跳过
	}
	type spec struct {
		seg, host, ip string
	}
	specs := []spec{
		{"seg-a", "web-01", "10.30.1.11"},
		{"seg-a", "web-02", "10.30.1.12"},
		{"seg-b", "db-01", "10.30.2.21"},
	}
	now := time.Now()
	for i, s := range specs {
		aid := fmt.Sprintf("agent-demo-%d", i+1)
		devID := fmt.Sprintf("dev-demo-0%d", i+1)
		a := &proto.AgentInfo{
			AgentID:     aid,
			Hostname:    s.host,
			Segment:     s.seg,
			TenantID:    "default",
			Addr:        s.ip + ":9090",
			GRPCPort:    9090,
			MetricsPort: 9091,
			Status:      "online",
			Load:        (i + 1) * 11,
			LastSeen:    now,
		}
		m.agents[aid] = a
		m.segments[s.seg] = append(m.segments[s.seg], &proto.DeviceInfo{
			DeviceID:  devID,
			Segment:   s.seg,
			TenantID:  "default",
			IP:        s.ip,
			AgentID:   aid,
			State:     "online",
			TaskState: "idle",
			Managed:   true,
		})
		// 每台预置几条不同状态的任务，演示运维中枢 / 部署 fan-out / 告警联动。
		ts := []*proto.Task{
			{TaskID: fmt.Sprintf("task-%s-1", aid), AgentID: aid, TenantID: "default", Type: "shell", Command: "systemctl status nginx", Status: "done", CreatedAt: now.Add(-2 * time.Hour)},
			{TaskID: fmt.Sprintf("task-%s-2", aid), AgentID: aid, TenantID: "default", Type: "shell", Command: "uname -a", Status: "running", CreatedAt: now.Add(-3 * time.Minute)},
		}
		if i == 0 {
			// 第一台造一个失败+死信任务，演示死信 / 告警联动。
			ts = append(ts, &proto.Task{
				TaskID:     fmt.Sprintf("task-%s-3", aid),
				AgentID:    aid,
				TenantID:   "default",
				Type:       "shell",
				Command:    "deploy.sh --rollback",
				Status:     "failed",
				RetryCount: 3,
				MaxRetries: 3,
				DeadLetter: true,
				CreatedAt:  now.Add(-10 * time.Minute),
			})
		}
		m.tasks[aid] = ts
		// 同步维护 tasksByID 索引（SeedDemoTopology 直接赋值 m.tasks[aid]，
		// 须手动同步索引以保持一致性）。
		for _, t := range ts {
			m.tasksByID[t.TaskID] = t
		}
	}
}

// publish 在总线非空时发布领域事件（审计/告警可接 Kafka）。
func (m *MemoryStore) publish(e events.Event) {
	if m.bus != nil {
		if err := m.bus.Publish(context.Background(), e); err != nil {
			storefail.Record("store: memory 发布事件 %s 失败: %v", e.Action, err)
		}
	}
}

// NewMemoryStore 构造空内存存储。secret 随机生成（单实例 MVP；多副本经 WithSecret 注入一致密钥）。
// 同时预填充用户中心数据：预定义权限（按组分类）、预定义角色（admin/operator/viewer）、
// 预定义用户（admin/admin123、operator/operator123、viewer/viewer123）。
func NewMemoryStore() *MemoryStore {
	m := &MemoryStore{
		agents:                make(map[string]*proto.AgentInfo),
		segments:              make(map[string][]*proto.DeviceInfo),
		tasks:                 make(map[string][]*proto.Task),
		tasksByID:             make(map[string]*proto.Task),
		approvals:             make(map[string]string),
		results:               make(map[string][]*proto.TaskResult),
		tokens:                make(map[string]*tokenMeta),
		users:                 make(map[string]*User),
		usersByName:           make(map[string]*User),
		roles:                 make(map[string]*Role),
		secret:                storekit.MustRandHex(32),
		deviceMetrics:         make(map[string]*storekit.MetricsRing),
		k8sClusters:           make(map[string]*K8sCluster),
		agentSecrets:          make(map[string]string),
		alertRules:            make(map[string]*AlertRule),
		resolutions:           make(map[string]*proto.ResolutionReceipt),
		resolutionLatest:      make(map[string]string),
		resolutionIdempotency: make(map[string]string),
		assessments:           make(map[string]*proto.RecommendationAssessment),
		assessmentIdempotency: make(map[string]string),
		aiOutbox:              make(map[string]*aiOutboxRecord),
		osTemplates:           make(map[string]*OSTemplate),
		middlewareTemplates:   make(map[string]*MiddlewareTemplate),
		refreshTokens:         make(map[string]*RefreshToken),
		silences:              make(map[string]*SilenceRule),
		notifyChannels:        make(map[string]*NotifyChannel),
		notifyTemplates:       make(map[string]*NotifyTemplate),
		quotaConfigs:          make(map[string]*QuotaConfig),
		budgets:               make(map[string]*TokenBudget),
		budgetAlerts:          make([]BudgetAlert, 0),
		abacPolicies:          make(map[string]map[string]ABACPolicyRecord),
		abacDecisionLogs:      make([]ABACDecisionLog, 0),
		services:              make(map[string]*ServiceInstance),
		configs:               make(map[string]*ConfigItem),
		configHistory:         make(map[string][]*ConfigItem),
		secrets:               make(map[string]*SecretItem),
		secretMetas:           make(map[string]*SecretMeta),
		secretVersions:        make(map[string][]*SecretMeta),
		secretAccessLogs:      make([]*SecretAccessLog, 0),
		tickets:               make(map[string]*Ticket),
		slos:                  make(map[string]*SLO),
		trafficPolicies:       make(map[string]*TrafficPolicy),
		pipelineTemplates:     make(map[string]*PipelineTemplate),
		pipelineRuns:          make(map[string]*PipelineRun),
		argocdApps:            make(map[string]*ArgoCDApp),
		complianceReports:     make(map[string]*ComplianceReport),
		backups:               make(map[string]*BackupRecord),
		networkDevices:        make(map[string]*NetworkDevice),
		networkMetricsHistory: make(map[string][]*NetworkMetrics),
		automationRules:       make(map[string]*AutomationRule),
		automationExecutions:  make(map[string]*AutomationExecution),
		webhooks:              make(map[string]*Webhook),
		webhookDeliveries:     make(map[string]*WebhookDelivery),
		scripts:               make(map[string]*Script),
		scriptExecutions:      make(map[string]*ScriptExecution),
		tenants:               make(map[string]*Tenant),
		apiKeys:               make(map[string]*APIKey),
		plugins:               make(map[string]*Plugin),
		billingPlans:          make(map[string]*SubscriptionPlan),
		subscriptions:         make(map[string]*Subscription),
		invoices:              make(map[string]*Invoice),
		cloudAccounts:         make(map[string]*CloudAccount),
		cloudResources:        make(map[string]*CloudResource),
		idempotencyKeys:       make(map[string]idempotencyEntry),
	}
	m.seedRBAC()
	return m
}

// seedRBAC 预填充用户中心数据：权限/角色/用户。
// 在 NewMemoryStore 中调用一次，幂等（重复调用会重置 map，但构造期单线程无并发风险）。
//
// 预定义权限按组分类：device/task/alert/cmdb/deploy/workflow/log/audit/user/role/federation。
// 预定义角色：
//   - admin：所有权限
//   - operator：device/task/alert/cmdb/deploy/workflow/log/audit 的 read+write（不含 delete）
//   - viewer：所有 *:read 权限
//
// 预定义用户（密码 bcrypt 哈希）：
//   - admin/admin123（admin 角色）
//   - operator/operator123（operator 角色）
//   - viewer/viewer123（viewer 角色）
func (m *MemoryStore) seedRBAC() {
	// 1. 预定义权限（按组分类）。
	// 复用 rbacPermSpecs 作为权限单一来源（与 SQLStore 保持一致，杜绝两份定义漂移）。
	m.permissions = make([]*Permission, 0, len(rbacPermSpecs))
	for i, ps := range rbacPermSpecs {
		pid := fmt.Sprintf("perm-%s-%02d", ps.Group, i+1)
		m.permissions = append(m.permissions, &Permission{
			ID:          pid,
			Name:        ps.Name,
			Description: ps.Desc,
			Group:       ps.Group,
		})
	}

	// 2. 预定义角色（复用 RolePermissions() 统一角色→权限映射，与 RBAC 闸保持一致）。
	rp := RolePermissions()
	viewerPerms := rp["viewer"]
	operatorPerms := rp["operator"]
	adminPerms := rp["admin"]

	now := time.Now()
	m.roles["role-admin"] = &Role{
		ID:          "role-admin",
		Name:        "admin",
		Description: "超级管理员，拥有所有权限",
		Permissions: adminPerms,
		CreatedAt:   now,
	}
	m.roles["role-operator"] = &Role{
		ID:          "role-operator",
		Name:        "operator",
		Description: "运维人员，可操作设备/任务/告警/部署等，不含删除权限",
		Permissions: operatorPerms,
		CreatedAt:   now,
	}
	m.roles["role-viewer"] = &Role{
		ID:          "role-viewer",
		Name:        "viewer",
		Description: "只读用户，仅可查看各类资源",
		Permissions: viewerPerms,
		CreatedAt:   now,
	}

	// 3. 预定义用户（密码 bcrypt 哈希）。
	// bcrypt 哈希失败时 panic（构造期失败优于运行期诡异出错）。
	// 安全债：预置弱口令（admin123/operator123/viewer123）首登强制改密，
	// MustChangePassword=true 标记由 auth.go 登录响应返回前端，弹出改密对话框；
	// 改密成功后由 change-password API 清除标记。避免弱口令被遗忘长期可登。
	type userSpec struct {
		id, name, password, email string
		roleIDs                   []string
	}
	specs := []userSpec{
		{"user-admin", "admin", "admin123", "admin@opsmesh.local", []string{"role-admin"}},
		{"user-operator", "operator", "operator123", "operator@opsmesh.local", []string{"role-operator"}},
		{"user-viewer", "viewer", "viewer123", "viewer@opsmesh.local", []string{"role-viewer"}},
	}
	for _, us := range specs {
		hash, err := storekit.BcryptHash(us.password)
		if err != nil {
			// bcrypt 失败属于环境异常（成本因子超限等），构造期 panic 暴露问题。
			// log.Panicf 合理：bcrypt 哈希失败意味着密码哈希算法不可用（如 bcrypt 库损坏），
			// 这是不可恢复的初始化错误。seedRBAC 在构造时调用，失败时程序无法安全启动。
			logx.Error(context.Background(), "store: 预填充用户 bcrypt 哈希失败", err, "user", us.name)
			panic(fmt.Sprintf("bcrypt hash failed for user %q: %v", us.name, err))
		}
		u := &User{
			ID:                 us.id,
			Username:           us.name,
			Email:              us.email,
			TenantID:           DefaultTenantID, // 预置账号归平台租户（与 SQLStore seed 一致）
			PasswordHash:       hash,
			Status:             "active",
			RoleIDs:            us.roleIDs,
			CreatedAt:          now,
			MustChangePassword: true, // 预置弱口令强制改密（安全债）
		}
		m.users[u.ID] = u
		m.usersByName[u.Username] = u
	}
}

// WithSecret 注入 B1 install token 的 HMAC 签名密钥（空则保留构造时随机密钥）。
// 多副本控制面共享同一 MySQL 时须注入一致密钥，否则互不相认。
// 线程安全：必须在 Start/首次并发访问前调用，非并发安全。
func (m *MemoryStore) WithSecret(s string) *MemoryStore {
	if s != "" {
		m.secret = s
	}
	return m
}

// issueTokenLocked 签发一个一次性 install token（HMAC(deviceID|tenantID|expiry|nonce)），
// 调用方须持 m.mu（写锁）。token 格式：hex(hmac) + "." + payload，payload 明文含设备/租户/过期/随机串。
// 库存键为 token 的 SHA-256 摘要（明文不落库）。
func (m *MemoryStore) issueTokenLocked(deviceID, tenantID string, ttl time.Duration) (string, error) {
	if m.secret == "" {
		m.secret = storekit.MustRandHex(32) // 兜底，正常构造时已置随机密钥
	}
	nonce := storekit.RandHex(16)
	expiresAt := time.Now().Add(ttl)
	payload := strings.Join([]string{tenantID, deviceID, strconv.FormatInt(expiresAt.Unix(), 10), nonce}, "|")
	mac := hmac.New(sha256.New, []byte(m.secret))
	mac.Write([]byte(payload))
	tok := hex.EncodeToString(mac.Sum(nil)) + "." + payload
	m.tokens[storekit.HashToken(tok)] = &tokenMeta{deviceID: deviceID, tenantID: tenantID, expiresAt: expiresAt}
	return tok, nil
}

// Register 注册一个 agent：分配 agentID，按 segment 落桶，并预置示例任务。
func (m *MemoryStore) Register(ctx context.Context, a *proto.AgentInfo) *proto.AgentInfo {
	m.mu.Lock()
	defer m.mu.Unlock()

	if a.AgentID == "" {
		m.seq++
		a.AgentID = "agent-" + strconv.Itoa(m.seq)
	}
	if a.Status == "" {
		a.Status = "online"
	}
	// 跨租户重绑定防护（P1-2）：与 SQLStore.Register 同规则（威胁模型见该处注释）。
	// 既有租户非空且与新租户不同 → 拒绝注册（返回 nil，由 gRPC 层映射为 PermissionDenied）。
	if prev, ok := m.agents[a.AgentID]; ok && prev != nil && prev.TenantID != "" && prev.TenantID != a.TenantID {
		logx.Warn(context.Background(), "store: Register 拒绝跨租户重绑定", "agentID", a.AgentID, "existingTenant", prev.TenantID, "requestTenant", a.TenantID)
		return nil
	}
	a.LastSeen = time.Now()
	m.agents[a.AgentID] = a
	// gRPC agent 身份绑定：为每个 agent 生成 HMAC 签名密钥（仅首次注册时生成，复用已有 agent 不重置）。
	// agent 拉任务/上报/轮询取消时用此密钥签名，控制面据此验证 agent 身份，不再纯信任 agent 自报的 AgentID。
	if _, ok := m.agentSecrets[a.AgentID]; !ok {
		m.agentSecrets[a.AgentID] = storekit.MustRandHex(32)
	}

	// 自动纳管闭环：若携带 OnboardDeviceID（由 gRPC Register 校验 install token 后回填），
	// 说明这是「已发现候选设备」经 provision 推送 agent 后回注册——翻转该候选设备为已纳管，
	// 不再新建占位设备。token 校验已在服务侧 ConsumeToken 完成，此处相信已盖章的 OnboardDeviceID。
	// 安全（纵深防御）：翻转前校验候选设备租户与 agent 租户一致（防越权翻转）。
	if a.OnboardDeviceID != "" {
	outer:
		for _, devs := range m.segments {
			for _, d := range devs {
				if d.DeviceID == a.OnboardDeviceID {
					if a.TenantID != "" && d.TenantID != "" && d.TenantID != a.TenantID {
						continue // 租户不一致：拒绝翻转（跨租户设备劫持防护）
					}
					d.Managed = true
					d.State = "online"
					d.AgentID = a.AgentID
					d.TenantID = a.TenantID
					d.Environment = a.Environment // 候选翻转时打上控制面盖章的环境
					break outer
				}
			}
		}
	} else {
		// 把 agent 落到对应 segment 桶（整段网络纳管，自动生成占位设备）。
		exists := false
		for _, d := range m.segments[a.Segment] {
			if d.AgentID == a.AgentID {
				exists = true
				// 已存在则补全主机元信息（旧版 agent 可能未上报 OS/Arch，注册升级时回填）。
				d.Hostname = a.Hostname
				if a.OS != "" {
					d.OS = a.OS
				}
				if a.Arch != "" {
					d.Arch = a.Arch
				}
				break
			}
		}
		if !exists {
			m.segments[a.Segment] = append(m.segments[a.Segment], &proto.DeviceInfo{
				DeviceID:    "dev-" + a.AgentID,
				Segment:     a.Segment,
				TenantID:    a.TenantID,
				IP:          a.Addr,
				AgentID:     a.AgentID,
				State:       "online",
				TaskState:   "idle",
				Managed:     true, // agent 主动注册 = 真正纳管（闭环：discovered 候选才 false）
				Hostname:    a.Hostname,
				OS:          a.OS,
				Arch:        a.Arch,
				Environment: a.Environment, // 控制面盖章的环境标识（授权按环境分别计数）
			})
		}
	}

	// 演示模式：仅 --demo 开启时预置一条 uname -a 示例任务，避免污染生产。
	if m.demo && len(m.tasks[a.AgentID]) == 0 {
		t := &proto.Task{
			TaskID:    "task-" + a.AgentID + "-1",
			AgentID:   a.AgentID,
			TenantID:  a.TenantID,
			Type:      "shell",
			Command:   "uname -a",
			Status:    "pending",
			CreatedAt: time.Now(),
		}
		m.addTaskLocked(t)
	}
	// 事件驱动：注册事件经总线发布（审计/告警可接 Kafka）。
	m.publish(events.Event{Action: "register", Target: a.AgentID, TenantID: a.TenantID, Level: events.LevelInfo})
	// 审计留痕（等保三级：注册 100% 入审计轨迹；统一在存储层产出，避免与 handler 重复）。
	// 此处已持 m.mu 写锁，调用 appendAudit 而非 Audit，避免重入死锁。
	m.appendAudit(&proto.AuditEvent{
		TenantID: a.TenantID,
		Action:   "register",
		Target:   a.AgentID,
	})
	return a
}

// Heartbeat 更新 agent 的在线状态/负载/最近心跳时间。返回是否已知该 agent。
func (m *MemoryStore) Heartbeat(ctx context.Context, agentID, status string, load int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.agents[agentID]
	if !ok {
		return false
	}
	a.LastSeen = time.Now()
	a.Status = status
	a.Load = load
	return true
}

// GetTasks 返回指定 agent 的待执行任务（仅 pending；只读，不改动状态，用于检视/调试）。
func (m *MemoryStore) GetTasks(ctx context.Context, agentID string) []*proto.Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ts := m.tasks[agentID]
	out := make([]*proto.Task, 0, len(ts))
	for _, t := range ts {
		if t.Status != "" && t.Status != "pending" {
			continue
		}
		c := *t
		out = append(out, &c)
	}
	return out
}

// TasksByParent 返回指定 parent_id 的全部任务（跨状态），用于 M5 工作流运行归组 / F4 模板血缘。
func (m *MemoryStore) TasksByParent(ctx context.Context, parentID string) []*proto.Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*proto.Task
	for _, ts := range m.tasks {
		for _, t := range ts {
			if t.ParentID == parentID {
				c := *t
				out = append(out, &c)
			}
		}
	}
	return out
}

// ClaimTask 原子领取该 agent 的下一条 pending 任务（pending→running），返回被领取的任务。
// 并发调用时由同一把锁保证同一任务只被领取一次（HA 协调）。返回值为锁内拷贝。
// 防双跑：领取时 ClaimEpoch++，返回的 Task 带 ClaimEpoch；
// agent 上报结果时携带 ClaimEpoch，SubmitResult 校验持有者是否仍为当前 epoch。
//
// 租户隔离（P0-6，第二道闸）：与 SQLStore.ClaimTask 同语义——任务租户与 agent 自身租户
// 不一致时跳过该任务；任一侧租户为空视为「无租户标记」放行（兼容未标租户的历史数据）。
func (m *MemoryStore) ClaimTask(ctx context.Context, agentID string) *proto.Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	agentTenant := ""
	if a := m.agents[agentID]; a != nil {
		agentTenant = a.TenantID
	}
	candidates := make([]*proto.Task, 0, len(m.tasks[agentID]))
	for _, t := range m.tasks[agentID] {
		// 仅模板任务（ParentID 空且 Schedule 非空）不可被直接领取；
		// 派生实例（ParentID 指向模板）是正常 pending 任务，可被领取。
		if t.ParentID == "" && t.Schedule != "" {
			continue
		}
		if t.TenantID != "" && agentTenant != "" && t.TenantID != agentTenant {
			continue
		}
		if t.Status == "" || t.Status == "pending" {
			candidates = append(candidates, t)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	// Wave 4-B：按优先级降序选取（数字越大越优先）；同优先级保持下发先后顺序（稳定排序）。
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Priority > candidates[j].Priority
	})
	for _, t := range candidates {
		if fp, ok := m.approvals[t.TaskID]; ok && fp != approvalFingerprint(t) {
			t.Status = "blocked"
			continue
		}
		t.Status = "running"
		t.ClaimedAt = time.Now()
		t.ClaimedBy = agentID
		t.ClaimEpoch++
		// 返回锁内拷贝：调用方（gRPC 层）在锁外读取/序列化，避免与 SubmitResult 锁内修改构成 data race。
		c := *t
		return &c
	}
	return nil
}

// UpsertDevice 写入/更新一台纳管设备（真实网段发现 用；按 deviceID 幂等）。
func (m *MemoryStore) UpsertDevice(ctx context.Context, d *proto.DeviceInfo) {
	if d == nil || d.DeviceID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.segments[d.Segment]
	for i, existing := range list {
		if existing.DeviceID == d.DeviceID {
			list[i] = d
			m.segments[d.Segment] = list
			return
		}
	}
	m.segments[d.Segment] = append(m.segments[d.Segment], d)
}

// PendingDepth 返回当前 pending 任务总数（观测队列深度）。
func (m *MemoryStore) PendingDepth(ctx context.Context) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, ts := range m.tasks {
		for _, t := range ts {
			if t.Status == "" || t.Status == "pending" {
				n++
			}
		}
	}
	return n
}

// ReclaimStaleTasks 复位超期未完成的 running 任务为 pending（任务必达）。
// agent 经 ClaimTask 领取（写 ClaimedAt）后若失联、超过 maxAge 仍未上报结果，
// 该任务将永远卡在 running；此处周期性调用把它复位，重新进入调度队列。
// 在持锁下遍历并就地修改切片元素，未增删 map key，并发安全。
//
// 防双跑：增加 agent 心跳校验——仅当任务的 ClaimedBy 对应 agent 心跳也超时
// （LastSeen < cutoff）才回收。心跳正常的 agent 仍可能在执行长任务，不回收避免双跑。
// 计入重试预算：每次回收 RetryCount++，达 MaxRetries 后按 SubmitResult 的死信规则
// 置 failed + DeadLetter（毒任务有限次复活后进死信，可被 dead-letter 端点看到并人工重试）。
// MemoryStore 单进程无 HA，不需要 leader fencing（仅 SQLStore 需要）。
func (m *MemoryStore) ReclaimStaleTasks(ctx context.Context, maxAge time.Duration) int {
	if maxAge <= 0 {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	cutoff := time.Now().Add(-maxAge)
	for _, ts := range m.tasks {
		for _, t := range ts {
			if t.Status != "running" || t.ClaimedAt.IsZero() || !t.ClaimedAt.Before(cutoff) {
				continue
			}
			// 防双跑：agent 心跳正常（LastSeen >= cutoff）则不回收，避免长任务被误回收双跑。
			if a, ok := m.agents[t.ClaimedBy]; ok && !a.LastSeen.Before(cutoff) {
				continue
			}
			// 计入重试预算：每次回收都是一次执行失败的等价事件（agent 失联）。
			// 旧实现只复位不计数，导致 MaxRetries 形同虚设——毒任务无限复活、
			// 永远到不了死信（既不可领取也不是 failed，没有端点能看到它）。
			t.RetryCount++
			// 认领信息在上面的心跳守卫里已经读过，此处先取值再清空（供告警归因）。
			agentID := t.ClaimedBy
			t.ClaimedAt = time.Time{}
			t.ClaimedBy = ""
			if t.RetryCount >= t.MaxRetries {
				// 预算耗尽：与 SubmitResult 的死信规则一致，置 failed + DeadLetter。
				t.Status = "failed"
				t.DeadLetter = true
				m.addAlertLocked(&proto.Alert{
					AlertID:   "alert-" + t.TaskID,
					TenantID:  t.TenantID,
					DeviceID:  "dev-" + agentID,
					AgentID:   agentID,
					Severity:  "critical",
					Message:   fmt.Sprintf("task %s entered dead-letter after %d stale reclaims", t.TaskID, t.RetryCount),
					CreatedAt: time.Now(),
				})
			} else {
				t.Status = "pending"
				t.ClaimedAt = time.Time{}
				t.ClaimedBy = ""
			}
			n++
		}
	}
	return n
}

// CreateTask 下发一个任务给指定 agent（agentID 必填，TaskID 为空时分配；状态置 pending）。
// FireDueSchedules 评估所有模板任务（ParentID=="" 且 Schedule!=""），
// 对到点（cron 匹配 now 且 LastFiredAt 早于本分钟）的模板派生一个 pending 实例并回写 LastFiredAt。
// 返回本批次派生的实例数（F4 定时/周期调度；控制面 scheduleLoop 周期调用）。
func (m *MemoryStore) FireDueSchedules(ctx context.Context, now time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	fired := 0
	minuteStart := now.Truncate(time.Minute)
	for _, tks := range m.tasks {
		for _, t := range tks {
			if t.ParentID != "" || t.Schedule == "" {
				continue // 仅处理模板任务
			}
			ok, err := cron.Match(t.Schedule, now)
			if err != nil || !ok {
				continue
			}
			// 本分钟已触发过则跳过，避免重复派生（调度器周期 < 1 分钟时尤其重要）。
			if !t.LastFiredAt.IsZero() && !t.LastFiredAt.Before(minuteStart) {
				continue
			}
			inst := &proto.Task{
				AgentID:    t.AgentID,
				TenantID:   t.TenantID,
				Type:       t.Type,
				Command:    t.Command,
				Content:    t.Content,
				Path:       t.Path,
				ScriptBody: t.ScriptBody, // 多行脚本体随模板任务继承（与 SQL 后端 FireDueSchedules 一致）
				Status:     "pending",
				ParentID:   t.TaskID,
				MaxRetries: t.MaxRetries,
				Timeout:    t.Timeout,    // 继承模板的节点级超时
				RetryDelay: t.RetryDelay, // 继承模板的重试间隔
				CreatedAt:  now,
			}
			m.seq++
			inst.TaskID = fmt.Sprintf("task-%d-%d", now.UnixNano(), m.seq)
			m.addTaskLocked(inst)
			t.LastFiredAt = now
			fired++
			m.publish(events.Event{Action: "schedule_fire", Target: inst.TaskID, TenantID: t.TenantID,
				Detail: "parent=" + t.TaskID + " cron=" + t.Schedule, Level: events.LevelInfo})
		}
	}
	return fired
}

// CreateTask 下发任务。内存后端无 I/O，除调用方违反前置条件（agentID 为空）外
// 不会失败；error 返回值是 2026-10-12 缺口 3 契约为了一致性保留的（见 model.TaskStore）。
//
// ScriptBody（多行脚本体）与 Command 一并随任务结构体保存：内存后端持有的是
// *proto.Task 指针，字段天然随任务流转（GetTasks / ClaimTask / TaskByID 返回的是
// 结构体拷贝，字符串字段按值复制），无需额外搬运——与 SQL 后端的 script_body 列对应。
func (m *MemoryStore) CreateTask(ctx context.Context, t *proto.Task) (*proto.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.AgentID == "" {
		return t, nil // 调用方需保证 agentID 非空（既有契约，不在此收紧）
	}
	if t.TaskID == "" {
		m.seq++
		t.TaskID = fmt.Sprintf("task-%d-%d", time.Now().UnixNano(), m.seq)
	}
	if t.Status == "" {
		t.Status = "pending"
	}
	// Wave 4-B 幂等：若设置了 IdempotencyKey 且 (tenantID, key) 已映射到任务，
	// 返回已有任务，不重复下发（TTL 24h，由 cleanupIdempotencyLocked 清理过期条目）。
	if t.IdempotencyKey != "" {
		if entry, ok := m.idempotencyKeys[idempotencyCacheKey(t.TenantID, t.IdempotencyKey)]; ok && time.Since(entry.createdAt) <= 24*time.Hour {
			if existing := m.tasksByID[entry.taskID]; existing != nil {
				cp := *existing
				return &cp, nil
			}
		}
	}
	// M5 作业编排：含前置依赖的任务初始为 blocked，待依赖 done 后由 SubmitResult 释放为 pending。
	if len(t.DependsOn) > 0 {
		t.Status = "blocked"
	}
	// 任务审批：高风险任务（ApprovalRequired=true）初始为 pending_approval，
	// 不进入 ClaimTask 队列（ClaimTask 仅领取 pending）；待 ApproveTask 翻转为 pending 后才可下发。
	if t.ApprovalRequired && t.Status == "pending" {
		t.Status = "pending_approval"
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	m.addTaskLocked(t)
	// Wave 4-B：登记幂等键映射（tenantID|idempotencyKey -> taskID，TTL 24h）。
	if t.IdempotencyKey != "" {
		m.idempotencyKeys[idempotencyCacheKey(t.TenantID, t.IdempotencyKey)] = idempotencyEntry{taskID: t.TaskID, createdAt: time.Now()}
		m.cleanupIdempotencyLocked()
	}
	// 事件驱动：下发任务事件经总线发布。
	m.publish(events.Event{Action: "create_task", Target: t.TaskID, TenantID: t.TenantID, Detail: t.Command, Level: events.LevelInfo})
	return t, nil
}

// addTaskLocked 在持锁下将任务追加到 m.tasks 并同步更新 tasksByID 索引。
// 调用方须持 m.mu 写锁。索引一致性：所有任务入表必须经此方法，杜绝漏维护索引。
// 若同 TaskID 已存在（理论上不会发生，TaskID 含纳秒级时间戳+自增序），覆盖旧值以保持索引最新。
func (m *MemoryStore) addTaskLocked(t *proto.Task) {
	m.tasks[t.AgentID] = append(m.tasks[t.AgentID], t)
	m.tasksByID[t.TaskID] = t
}

// cleanupIdempotencyLocked 删除超过 TTL 的幂等键条目（内存后端简易清理，调用方须持锁）。
func (m *MemoryStore) cleanupIdempotencyLocked() {
	const ttl = 24 * time.Hour
	now := time.Now()
	for k, e := range m.idempotencyKeys {
		if now.Sub(e.createdAt) > ttl {
			delete(m.idempotencyKeys, k)
		}
	}
}

// AddIdempotencyKey 登记 (tenantID, key) -> taskID 幂等映射（Wave 4-B）。
func (m *MemoryStore) AddIdempotencyKey(tenantID, key, taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if tenantID == "" || key == "" || taskID == "" {
		return
	}
	m.idempotencyKeys[idempotencyCacheKey(tenantID, key)] = idempotencyEntry{taskID: taskID, createdAt: time.Now()}
	m.cleanupIdempotencyLocked()
}

// GetIdempotencyKey 按 (tenantID, key) 取关联的 taskID（不存在或已过期返回 ok=false）。
func (m *MemoryStore) GetIdempotencyKey(tenantID, key string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entry, ok := m.idempotencyKeys[idempotencyCacheKey(tenantID, key)]
	if !ok {
		return "", false
	}
	if time.Since(entry.createdAt) > 24*time.Hour {
		return "", false
	}
	return entry.taskID, true
}

// GetTaskByIdempotencyKey 按 (tenantID, idempotencyKey) 返回已存在的任务（不存在返回 nil）。
func (m *MemoryStore) GetTaskByIdempotencyKey(ctx context.Context, tenantID, key string) *proto.Task {
	taskID, ok := m.GetIdempotencyKey(tenantID, key)
	if !ok || taskID == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	t := m.tasksByID[taskID]
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

// CreateTaskWithIdempotency 下发任务并做 (tenantID, idempotencyKey) 去重（Wave 4-B）。
// IdempotencyKey 为空时退化为 CreateTask；内存后端无 I/O 超时需求，ctx 保留以满足契约。
func (m *MemoryStore) CreateTaskWithIdempotency(ctx context.Context, t *proto.Task) (*proto.Task, error) {
	_ = ctx
	return m.CreateTask(ctx, t)
}

// ListTasksByPriority 按优先级降序分页列出任务（tenantID 非空时按租户过滤）；
// 返回任务列表与总数（Wave 4-B）。
func (m *MemoryStore) ListTasksByPriority(ctx context.Context, tenantID string, offset, limit int) ([]*proto.Task, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var all []*proto.Task
	for _, ts := range m.tasks {
		for _, t := range ts {
			if tenantID != "" && t.TenantID != tenantID {
				continue
			}
			cp := *t
			all = append(all, &cp)
		}
	}
	total := len(all)
	// 排序键：Priority DESC → CreatedAt ASC → TaskID ASC（对齐 SQL 的 ORDER BY，并补足决胜键）。
	// 旧实现只按 Priority 排序，而同优先级行的相对顺序取自 Go map 迭代（随机），
	// 于是 offset 分页会重复/漏行——必须补 CreatedAt/TaskID 才能在相等优先级上定序。
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.TaskID < b.TaskID
	})
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := total
	if limit > 0 {
		end = offset + limit
		if end > total {
			end = total
		}
		if end < offset {
			end = offset
		}
	}
	return all[offset:end], total, nil
}

// validTaskTransition 状态机允许的转移（Wave 4-B）：
// pending → claimed/running/blocked/pending_approval；claimed → running；
// running → done/failed/cancelled/pending（失败重新入队重试）；
// blocked → pending；pending_approval → pending/rejected；
// 终态（done/failed/cancelled/rejected/dead_letter）不允许任何转移。
func validTaskTransition(from, to string) bool {
	switch from {
	case "pending":
		return to == "claimed" || to == "running" || to == "blocked" || to == "pending_approval"
	case "claimed":
		return to == "running"
	case "running":
		return to == "done" || to == "failed" || to == "cancelled" || to == "pending"
	case "blocked":
		return to == "pending"
	case "pending_approval":
		return to == "pending" || to == "rejected"
	}
	return false
}

// SubmitResult 接收 agent 上报的执行结果，按成功/失败处理任务终态，并同步设备看板。
// F2 失败重试 / 死信：失败且未达上限 → 复位 pending（RetryCount++）重新入队；
// 已达上限 → 置 failed 且标记 DeadLetter（死信，需人工处置）并产出 critical 告警（M7）。
// 状态守卫（幂等）：仅接受任务处于 running 时的上报；其他状态的迟到上报被忽略（结果记录不受影响）。
// 防双跑 + 防伪造：Res.ClaimEpoch 必须与任务当前 ClaimEpoch 精确相等（ClaimTask 领取时 +1）。
// 零值令牌仅在任务从未被领取时才被放行；对已被领取的任务，ClaimEpoch=0 必不匹配而拒绝。
// 旧实现只在 res.ClaimEpoch>0 时校验，等于给 ClaimEpoch:0 开了越权改写他人任务终态的后门
// （标记 done/failed → 触发重试/死信/依赖释放）。
// 本仓库 agent 恒填充 res.ClaimEpoch = t.ClaimEpoch（见 internal/agent/agent.go execute()）。
func (m *MemoryStore) SubmitResult(ctx context.Context, res *proto.TaskResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.results[res.AgentID] = append(m.results[res.AgentID], res)
	success := res.ExitCode == 0

	// 更新任务终态（成功=done；失败=重试或死信）。
	for _, t := range m.tasks[res.AgentID] {
		if t.TaskID != res.TaskID {
			continue
		}
		// 状态机守卫（幂等，Wave 4-B）：仅允许 running → {done, failed, cancelled} 的
		// 上报转移；其余状态（含已终态）的迟到/重复上报一律忽略，防止已取消或已
		// 结束的任务被翻回 done，防重复失败上报反复累计 retry_count 造成假死信。
		next := "done"
		if !success {
			if t.RetryCount < t.MaxRetries {
				next = "pending"
			} else {
				next = "failed"
			}
		}
		if !validTaskTransition(t.Status, next) {
			logx.Warn(context.Background(), "store: memory SubmitResult 状态机拒绝非法转移", "taskID", t.TaskID, "fromStatus", t.Status, "toStatus", next, "exitCode", res.ExitCode)
			return
		}
		// 防双跑 + 防伪造：claim_epoch 校验——上报令牌必须与任务当前 ClaimEpoch 精确相等。
		// ClaimTask 领取时 ClaimEpoch++，故已领取任务的令牌必 >0：
		//   - 攻击者不带头令牌（发 ClaimEpoch=0）⇒ 与已领取任务的 ClaimEpoch>0 不匹配 ⇒ 拒绝；
		//   - 旧持有者（任务被回收重派后 epoch 已 +1）⇒ 令牌过期 ⇒ 拒绝。
		// 仅当任务从未被领取（ClaimEpoch==0，如直接置 Status="running" 的构造路径）时零值令牌
		// 才被放行——此时任务未经任何 agent 认领，不存在"抢占他人任务"的语义。
		// 旧实现是 res.ClaimEpoch>0 才校验，等于给 ClaimEpoch:0 开了越权改写的后门。
		if res.ClaimEpoch != t.ClaimEpoch {
			logx.Warn(context.Background(), "store: memory SubmitResult 拒绝越权上报", "taskID", t.TaskID, "reportEpoch", res.ClaimEpoch, "taskEpoch", t.ClaimEpoch)
			return
		}
		if success {
			t.Status = "done"
		} else if t.RetryCount < t.MaxRetries {
			t.Status = "pending"
			t.ClaimedAt = time.Time{}
			t.ClaimedBy = ""
			t.RetryCount++
			m.publish(events.Event{Action: "task_retry", Target: t.TaskID, TenantID: t.TenantID,
				Detail: fmt.Sprintf("retry %d/%d", t.RetryCount, t.MaxRetries), Level: events.LevelWarn})
		} else {
			t.Status = "failed"
			t.DeadLetter = true
			m.addAlertLocked(&proto.Alert{
				AlertID:   "alert-" + t.TaskID,
				TenantID:  t.TenantID,
				DeviceID:  "dev-" + res.AgentID,
				AgentID:   res.AgentID,
				Severity:  "critical",
				Message:   fmt.Sprintf("task %s entered dead-letter after %d retries (exitCode=%d)", t.TaskID, t.RetryCount, res.ExitCode),
				CreatedAt: time.Now(),
			})
		}
	}

	// M5 作业编排：本任务 done 后释放依赖它的 blocked 任务（依赖全部 done → pending）。
	m.releaseDeps(res.AgentID, res.TaskID)

	// 找到该 agent 所属网段，回写设备 TaskState + LastResult（失败回写看板）。
	seg := ""
	if a, ok := m.agents[res.AgentID]; ok {
		seg = a.Segment
	}
	if devs, ok := m.segments[seg]; ok {
		for _, d := range devs {
			if d.AgentID == res.AgentID {
				if success {
					d.TaskState = "done"
					d.LastResult = "success"
				} else {
					d.TaskState = "idle"
					d.LastResult = "failed"
				}
				d.LastResultAt = time.Now()
			}
		}
	}
	// 事件驱动：结果上报事件经总线发布（按退出码定级别）。
	lvl := events.LevelInfo
	if !success {
		lvl = events.LevelWarn
	}
	m.publish(events.Event{Action: "report_result", Target: res.TaskID, TenantID: "", Detail: fmt.Sprintf("exitCode=%d", res.ExitCode), Level: lvl})
}

// releaseDeps M5 作业编排：任务到达终态后，重新评估同 agent 下依赖它的 blocked 任务。
//   - 前置依赖全部 done ⇒ 释放为 pending（进入可下发队列），与既有语义一致；
//   - 任一前置依赖 failed/cancelled ⇒ 下游置 failed 并标记 DeadLetter，
//     使其进入死信视图（可被 dead-letter 端点看到并人工重试），而不是永久 blocked。
//
// 仅在同 agent 的任务图内生效（任务按 agentID 索引）。
// 调用方需持锁（SubmitResult 已加锁）。
//
// 为什么必须处理非 done 终态：上游失败时 AllDepsDone 恒为 false，下游永远停在 blocked——
// 不可领取、不在死信视图、没有看护路径，等于从系统里静默消失。
func (m *MemoryStore) releaseDeps(agentID, doneTaskID string) {
	byID := make(map[string]*proto.Task, len(m.tasks[agentID]))
	for _, t := range m.tasks[agentID] {
		byID[t.TaskID] = t
	}
	for _, t := range m.tasks[agentID] {
		if t.Status != "blocked" {
			continue
		}
		// 依赖未全部达终态 ⇒ 继续等待（其余任务上报后再次评估）。
		if !dag.AllDepsTerminal(t, byID) {
			continue
		}
		if failedDep, failed := dag.AnyDepFailed(t, byID); failed {
			// 上游失败/取消 ⇒ 下游不可能再执行：置 failed + 死信，使其可见可处置。
			t.Status = "failed"
			t.DeadLetter = true
			t.ClaimedAt = time.Time{}
			t.ClaimedBy = ""
			reason := fmt.Sprintf("upstream dependency %s %s", failedDep, byID[failedDep].Status)
			m.addAlertLocked(&proto.Alert{
				AlertID:   "alert-" + t.TaskID,
				TenantID:  t.TenantID,
				DeviceID:  "dev-" + t.AgentID,
				AgentID:   t.AgentID,
				Severity:  "critical",
				Message:   fmt.Sprintf("task %s failed: %s", t.TaskID, reason),
				CreatedAt: time.Now(),
			})
			m.publish(events.Event{Action: "task_failed", Target: t.TaskID, TenantID: t.TenantID,
				Detail: reason + " (trigger=" + doneTaskID + ", dead-letter)", Level: events.LevelWarn})
			continue
		}
		t.Status = "pending"
		t.ClaimedAt = time.Time{}
		t.ClaimedBy = ""
		m.publish(events.Event{Action: "task_released", Target: t.TaskID, TenantID: t.TenantID,
			Detail: "deps done (trigger=" + doneTaskID + ")", Level: events.LevelInfo})
	}
}

// addAlertLocked 在持锁下追加告警，超 ring 上限（复用 auditCap）截断最旧。
func (m *MemoryStore) addAlertLocked(a *proto.Alert) {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	if a.Status == "" {
		a.Status = proto.AlertStatusFiring
	}
	m.alerts = append(m.alerts, a)
	if len(m.alerts) > auditCap {
		m.alerts = m.alerts[len(m.alerts)-auditCap:]
	}
}

// AddAlert 记录一条告警（M7）。
func (m *MemoryStore) AddAlert(ctx context.Context, a *proto.Alert) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAlertLocked(a)
}

// Alerts 返回活跃告警（M7）；tenantID 非空时按租户过滤。
func (m *MemoryStore) Alerts(ctx context.Context, tenantID string) []*proto.Alert {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*proto.Alert, 0, len(m.alerts))
	for _, a := range m.alerts {
		if tenantID != "" && a.TenantID != tenantID {
			continue
		}
		c := *a
		out = append(out, &c)
	}
	return out
}

// Alert 按 alertID 返回单条告警（M7；供 ack/silence 定位）。
func (m *MemoryStore) Alert(ctx context.Context, id string) *proto.Alert {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, a := range m.alerts {
		if a.AlertID == id {
			c := *a
			return &c
		}
	}
	return nil
}

// AckAlert 确认告警（M7）：置 acknowledged 并记录确认人；tenantID 非空时校验归属，越权返回 false。
func (m *MemoryStore) AckAlert(ctx context.Context, id, tenantID, by string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.alerts {
		if a.AlertID == id && (tenantID == "" || a.TenantID == tenantID) {
			a.Status = proto.AlertStatusAcknowledged
			a.AcknowledgedBy = by
			a.UpdatedAt = time.Now()
			return true
		}
	}
	return false
}

// SilenceAlert 静默告警（M7）：置 silenced 并记录静默截止与备注；tenantID 非空时校验归属，越权返回 false。
// until 为零值时默认静默 24h。
func (m *MemoryStore) SilenceAlert(ctx context.Context, id, tenantID, by string, until time.Time, comment string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if until.IsZero() {
		until = time.Now().Add(24 * time.Hour)
	}
	for _, a := range m.alerts {
		if a.AlertID == id && (tenantID == "" || a.TenantID == tenantID) {
			a.Status = proto.AlertStatusSilenced
			a.AcknowledgedBy = by
			a.SilencedUntil = until
			a.Comment = comment
			a.UpdatedAt = time.Now()
			return true
		}
	}
	return false
}

// TaskResult 按 taskID 返回单条执行结果（A5/F7 结果查询 API）。
func (m *MemoryStore) TaskResult(ctx context.Context, taskID string) *proto.TaskResult {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, rs := range m.results {
		for _, r := range rs {
			if r.TaskID == taskID {
				c := *r
				return &c
			}
		}
	}
	return nil
}

// CancelTask 取消任务（F3）：pending/running -> cancelled；已 done/failed/cancelled 不可取消。
// 取消 pending 后其不会进入 ClaimTask 领取（原子翻转只看 pending），实现运行前拦截。
// 性能：经 tasksByID 索引 O(1) 直查，避免遍历 m.tasks（原 O(N)）。
func (m *MemoryStore) CancelTask(ctx context.Context, id, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasksByID[id]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if t.Status == "pending" || t.Status == "running" {
		t.Status = "cancelled"
		// M5 作业编排：取消也是终态，须重新评估依赖它的 blocked 下游
		// （上游被取消 ⇒ 下游不可能执行，应置 failed + 死信而不是永久 blocked）。
		m.releaseDeps(t.AgentID, t.TaskID)
		return true
	}
	return false
}

// RetireDevice 退役/下线设备（F5）：标记 retired，退出活跃清单（Snapshot 过滤）但仍可查归档。
func (m *MemoryStore) RetireDevice(ctx context.Context, id, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, devs := range m.segments {
		for _, d := range devs {
			if d.DeviceID != id {
				continue
			}
			if tenantID != "" && d.TenantID != tenantID {
				return false
			}
			d.Retired = true
			d.State = "offline"
			return true
		}
	}
	return false
}

// Provision 自动纳管闭环：为「已发现候选设备」签发一次性、限时的 install token
// （HMAC 签名，密钥来自 store 构造时注入的 ProvisionSecret），标记设备 provisioning，
// 并返回 token 与 bootstrap 提示（curl|sh 经 token 安装 agent）。
// deviceID 不存在时返回错误；device 已 managed 也允许重新签发（幂等重推）。
func (m *MemoryStore) Provision(ctx context.Context, deviceID, host, tenantID string) (token, bootstrap string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// 安全（F15）：payload 用 | 分隔，deviceID/tenantID 含 | 导致解析歧义，直接拒绝。
	if strings.Contains(deviceID, "|") || strings.Contains(tenantID, "|") {
		return "", "", fmt.Errorf("deviceID 或 tenantID 含非法字符 |")
	}
	found := false
	for _, devs := range m.segments {
		for _, d := range devs {
			if d.DeviceID == deviceID {
				found = true
				d.State = "provisioning"
				d.IP = host // 记录目标主机（可能与发现 IP 一致）
				break
			}
		}
		if found {
			break
		}
	}
	if !found {
		return "", "", fmt.Errorf("device %s not found", deviceID)
	}
	tok, e := m.issueTokenLocked(deviceID, tenantID, 15*time.Minute)
	if e != nil {
		return "", "", e
	}
	// bootstrap 为占位模板，真实控制面地址由 HTTP handler 按请求 host 重写。
	boot := fmt.Sprintf("curl -sSL http://<control-plane>:8080/install.sh | sh -s -- --token=%s", tok)
	return tok, boot, nil
}

// IssueToken 生成并登记一个一次性 install token（HMAC(deviceID|tenantID|expiry|nonce)，ttl 为有效期）。
func (m *MemoryStore) IssueToken(ctx context.Context, deviceID, tenantID string, ttl time.Duration) (token string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if deviceID == "" {
		return "", fmt.Errorf("deviceID required")
	}
	return m.issueTokenLocked(deviceID, tenantID, ttl)
}

// ConsumeToken 校验并消费 token：限时、未用过才返回设备与租户并置 consumed；否则返回 ok=false。
// 安全（F8）：先验 HMAC 签名（防 DB 写权限伪造），再按摘要查找，最后检查一次性+过期。
func (m *MemoryStore) ConsumeToken(ctx context.Context, token string) (deviceID, tenantID string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !storekit.VerifyTokenMAC(m.secret, token) {
		return "", "", false
	}
	tm, exists := m.tokens[storekit.HashToken(token)]
	if !exists {
		return "", "", false
	}
	if tm.consumed {
		return "", "", false
	}
	if time.Now().After(tm.expiresAt) {
		return "", "", false
	}
	tm.consumed = true
	return tm.deviceID, tm.tenantID, true
}

// auditCap 审计事件环形上限，避免长周期运行无界增长导致 OOM。
const auditCap = 10000

// Audit 记录一条审计事件（等保三级：操作 100% 留痕）。
func (m *MemoryStore) Audit(ctx context.Context, e *proto.AuditEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appendAudit(e)
}

// appendAudit 在已持有 m.mu 时追加审计，供 Register 等持锁路径内部调用，避免重入死锁。
func (m *MemoryStore) appendAudit(e *proto.AuditEvent) {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	m.audits = append(m.audits, e)
	if len(m.audits) > auditCap {
		// 保留最近 auditCap 条（丢弃最旧），防止无限增长。
		m.audits = m.audits[len(m.audits)-auditCap:]
	}
}

// Audits 返回已记录审计事件副本。
func (m *MemoryStore) Audits(ctx context.Context) []*proto.AuditEvent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*proto.AuditEvent, len(m.audits))
	copy(out, m.audits)
	return out
}

// QueryAudits 按租户/动作/时间窗过滤审计事件（审计可查；等保三级留痕必须可检索）。
// tenant/action 为空表示不限；since/until 为零值表示不限；limit<=0 表示不限制（返回全部匹配）。
// 返回按时间倒序（最新在前）。
func (m *MemoryStore) QueryAudits(ctx context.Context, tenant, action string, since, until time.Time, limit int) []*proto.AuditEvent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*proto.AuditEvent, 0, len(m.audits))
	for _, e := range m.audits {
		if tenant != "" && e.TenantID != tenant {
			continue
		}
		if action != "" && e.Action != action {
			continue
		}
		if !since.IsZero() && e.CreatedAt.Before(since) {
			continue
		}
		if !until.IsZero() && e.CreatedAt.After(until) {
			continue
		}
		out = append(out, e)
	}
	// 倒序：最新在前
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// QueryHighRiskAudits 返回指定租户的高风险审计事件（e.HighRisk==true，由 AuditHighRisk 写入时置位）。
// tenant 为空时返回全部租户；since/until 为零值表示不限；limit<=0 表示不限制。
// 返回按时间倒序（最新在前）。
func (m *MemoryStore) QueryHighRiskAudits(ctx context.Context, tenant string, since, until time.Time, limit int) []*proto.AuditEvent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*proto.AuditEvent, 0, len(m.audits))
	for _, e := range m.audits {
		if !e.HighRisk {
			continue
		}
		if tenant != "" && e.TenantID != tenant {
			continue
		}
		if !since.IsZero() && e.CreatedAt.Before(since) {
			continue
		}
		if !until.IsZero() && e.CreatedAt.After(until) {
			continue
		}
		out = append(out, e)
	}
	// 倒序：最新在前
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// VerifyAuditChain 内存态审计没有哈希链可校验：如实回报 Supported=false，
// 而不是伪称「校验通过」（内存后端的定位是开发/测试；生产强制 SQL 后端）。
func (m *MemoryStore) VerifyAuditChain(ctx context.Context, tenant string, limit int) (*AuditChainVerifyResult, error) {
	return &AuditChainVerifyResult{
		Supported: false,
		Note:      "内存存储不维护审计哈希链（防篡改校验仅 SQL 后端提供）",
	}, nil
}

// ArchiveAuditLog 内存态保留策略：直接丢弃早于 retainDays 的审计事件。
// 内存态没有归档表，超龄即删除（SQL 后端是「先入归档表再删」，可追溯）。
// batch 对内存实现无意义（整表线性扫描），保留形参以对齐接口。
func (m *MemoryStore) ArchiveAuditLog(ctx context.Context, retainDays, batch int) (int, error) {
	if retainDays <= 0 {
		return 0, nil // 永久保留
	}
	cutoff := time.Now().AddDate(0, 0, -retainDays)
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.audits
	kept := old[:0]
	removed := 0
	for _, e := range old {
		if e.CreatedAt.Before(cutoff) {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	m.audits = kept
	// 释放被丢弃事件在底层数组中的引用，避免数组持有已删对象。
	for i := len(kept); i < len(old); i++ {
		old[i] = nil
	}
	return removed, nil
}

// AllTasks 返回全部任务（tenantID 非空时按租户过滤；供任务列表端点）。
func (m *MemoryStore) AllTasks(ctx context.Context, tenantID string) []*proto.Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*proto.Task, 0)
	for _, ts := range m.tasks {
		for _, t := range ts {
			if tenantID != "" && t.TenantID != tenantID {
				continue
			}
			c := *t
			out = append(out, &c)
		}
	}
	return out
}

// TaskByID 按 taskID 返回单条任务（不存在返回 nil）。
// 经 tasksByID 索引 O(1) 直查，避免遍历 m.tasks。返回深拷贝避免外部并发修改。
func (m *MemoryStore) TaskByID(ctx context.Context, taskID string) *proto.Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasksByID[taskID]
	if !ok {
		return nil
	}
	c := *t
	return &c
}

// Device 按 deviceID 返回单台设备（供设备详情端点）。
func (m *MemoryStore) Device(ctx context.Context, id string) *proto.DeviceInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, devs := range m.segments {
		for _, d := range devs {
			if d.DeviceID == id {
				c := *d
				return &c
			}
		}
	}
	return nil
}

// Results 返回某 agent 的上报结果（供设备详情端点）。
func (m *MemoryStore) Results(ctx context.Context, agentID string) []*proto.TaskResult {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*proto.TaskResult, len(m.results[agentID]))
	copy(out, m.results[agentID])
	return out
}

// Agents 返回已注册 agent（tenantID 非空时按租户过滤）。
func (m *MemoryStore) Agents(ctx context.Context, tenantID string) []*proto.AgentInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*proto.AgentInfo, 0, len(m.agents))
	for _, a := range m.agents {
		if tenantID != "" && a.TenantID != tenantID {
			continue
		}
		c := *a
		out = append(out, &c)
	}
	return out
}

// Agent 按 agentID 直接返回单台 agent（O(1) 直查；返回深拷贝避免 data race）。
func (m *MemoryStore) Agent(ctx context.Context, id string) *proto.AgentInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.agents[id]
	if !ok {
		return nil
	}
	c := *a
	return &c
}

// RenewLeadership MemoryStore 恒为 leader（单实例；config 已拒绝 memory+replicas>1 的多副本分裂）。
func (m *MemoryStore) RenewLeadership(ctx context.Context, ttl time.Duration) bool { return true }

// IsLeader MemoryStore 恒为 true。
func (m *MemoryStore) IsLeader(ctx context.Context) bool { return true }

// CancelledTaskIDs 返回该 agent 当前 cancelled 状态的任务 ID（F3 取消信号下发用）。
func (m *MemoryStore) CancelledTaskIDs(ctx context.Context, agentID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []string
	for _, t := range m.tasks[agentID] {
		if t.Status == "cancelled" {
			out = append(out, t.TaskID)
		}
	}
	return out
}

// AgentSecret 返回该 agent 的 HMAC 签名密钥（gRPC 身份绑定）。
// agent 不存在或未生成密钥时返回空串（调用方据此判断是否需要签名）。
func (m *MemoryStore) AgentSecret(ctx context.Context, agentID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.agentSecrets[agentID]
}

// RetireStaleDevices F5 离线超龄自动归档：扫描最后心跳早于 maxAge 的 agent 对应设备
// （或已无 agent 的孤儿设备），批量标记 retired。返回归档数。
func (m *MemoryStore) RetireStaleDevices(ctx context.Context, maxAge time.Duration) int {
	if maxAge <= 0 {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := time.Now().Add(-maxAge)
	n := 0
	for _, devs := range m.segments {
		for _, d := range devs {
			if d.Retired {
				continue
			}
			aged := true
			if d.AgentID != "" {
				if a, ok := m.agents[d.AgentID]; ok {
					aged = a.LastSeen.Before(cutoff)
				}
			}
			if aged {
				d.Retired = true
				d.State = "offline"
				n++
			}
		}
	}
	return n
}

// CleanupTokens 清理过期/已消费的 install token（F9 无界增长防护）。
func (m *MemoryStore) CleanupTokens(ctx context.Context, batch int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	n := 0
	for key, tm := range m.tokens {
		if batch > 0 && n >= batch {
			break
		}
		if tm.consumed || now.After(tm.expiresAt) {
			delete(m.tokens, key)
			n++
		}
	}
	return n
}

// Snapshot 返回 segment -> 设备列表的当前视图（tenantID 非空时按租户过滤）。
func (m *MemoryStore) Snapshot(ctx context.Context, tenantID string) map[string][]proto.DeviceInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string][]proto.DeviceInfo, len(m.segments))
	for seg, devs := range m.segments {
		list := make([]proto.DeviceInfo, 0, len(devs))
		for _, d := range devs {
			if tenantID != "" && d.TenantID != tenantID {
				continue
			}
			if d.Retired {
				continue // F5 退役设备不出现在活跃清单
			}
			list = append(list, *d)
		}
		out[seg] = list
	}
	return out
}

// StoreDeviceMetrics 存储设备监控指标（agent 心跳上报，追加到环形缓冲保留最近 N 条历史）。
// deviceID 为空或 metrics 为 nil 时直接返回。深拷贝入参避免外部并发修改。
// 环形缓冲默认容量 240 条（2h * 120 samples/h，30s 采样间隔），满后覆写最旧。
// 设备条目总数受 storekit.MaxTrackedDeviceMetrics 约束（P1-4）：超限淘汰最久未更新设备，防 map 无界膨胀。
func (m *MemoryStore) StoreDeviceMetrics(ctx context.Context, deviceID string, metrics *proto.DeviceMetrics) {
	if deviceID == "" || metrics == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.deviceMetrics[deviceID]
	if !ok || r == nil {
		r = storekit.NewMetricsRing(storekit.MetricsRingDefaultCap)
		m.deviceMetrics[deviceID] = r
	}
	r.Add(metrics) // 在 m.mu 锁内执行，storekit.MetricsRing 自身无锁，由外层 m.mu 统一保护
	storekit.EvictDeviceMetricsIfNeeded(m.deviceMetrics)
}

// DeviceMetrics 返回设备最新监控指标（无数据时返回 nil）。返回深拷贝避免外部并发修改。
func (m *MemoryStore) DeviceMetrics(ctx context.Context, deviceID string) *proto.DeviceMetrics {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.deviceMetrics[deviceID]
	if !ok || r == nil {
		return nil
	}
	return r.Latest()
}

// DeviceMetricsHistory 返回设备监控指标历史时序（环形缓冲查询）。
// since 为零值时返回全部已存储历史；否则返回 CollectedAt >= since 的快照（按时间升序）。
// 无数据时返回 nil。返回深拷贝避免外部并发修改。
func (m *MemoryStore) DeviceMetricsHistory(ctx context.Context, deviceID string, since time.Time) []proto.DeviceMetrics {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.deviceMetrics[deviceID]
	if !ok || r == nil {
		return nil
	}
	return r.Since(since)
}

// ============================================================================
// 任务审批：ApproveTask / RejectTask
// ============================================================================

// ApproveTask 审批通过任务：将 pending_approval 状态翻转回 pending，
// 记录审批人/审批时间。仅 pending_approval 状态可审批；其他状态返回 false。
// tenantID 非空时校验任务归属，越权返回 false。
// 性能：经 tasksByID 索引 O(1) 直查，避免遍历 m.tasks（原 O(N)）。
func (m *MemoryStore) ApproveTask(ctx context.Context, id, tenantID, approvedBy string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasksByID[id]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if t.Status != "pending_approval" {
		return false
	}
	t.Status = "pending"
	t.ApprovedBy = approvedBy
	t.ApprovedAt = time.Now()
	if m.approvals == nil {
		m.approvals = make(map[string]string)
	}
	m.approvals[t.TaskID] = approvalFingerprint(t)
	m.publish(events.Event{Action: "task_approved", Target: t.TaskID, TenantID: t.TenantID,
		Detail: "by=" + approvedBy, Level: events.LevelInfo})
	return true
}

// RejectTask 驳回任务：将 pending_approval 状态置为 rejected，
// 记录审批人/审批时间。被驳回任务永不进入 ClaimTask 队列。仅 pending_approval 状态可驳回。
// tenantID 非空时校验任务归属，越权返回 false。
// 性能：经 tasksByID 索引 O(1) 直查，避免遍历 m.tasks（原 O(N)）。
func (m *MemoryStore) RejectTask(ctx context.Context, id, tenantID, approvedBy string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasksByID[id]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if t.Status != "pending_approval" {
		return false
	}
	t.Status = "rejected"
	t.ApprovedBy = approvedBy
	t.ApprovedAt = time.Now()
	m.publish(events.Event{Action: "task_rejected", Target: t.TaskID, TenantID: t.TenantID,
		Detail: "by=" + approvedBy, Level: events.LevelWarn})
	return true
}

// RetryDeadLetterTask 重新入队死信任务：DeadLetter=false, status=pending, retry_count=0，
// 清除 ClaimedBy/ClaimedAt，使任务可再次被 ClaimTask 领取。仅 DeadLetter=true 且 status=failed 的
// 任务且 tenant 匹配时生效，返回是否更新。
func (m *MemoryStore) RetryDeadLetterTask(ctx context.Context, id, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasksByID[id]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if !t.DeadLetter || t.Status != "failed" {
		return false
	}
	t.DeadLetter = false
	t.Status = "pending"
	t.RetryCount = 0
	t.ClaimedBy = ""
	t.ClaimedAt = time.Time{}
	m.publish(events.Event{Action: "task_retry_dead_letter", Target: t.TaskID, TenantID: t.TenantID,
		Detail: "dead letter requeued", Level: events.LevelInfo})
	return true
}

// DeleteTask 删除任务（死信清理等）：仅 tenant 匹配时生效，返回是否删除。
func (m *MemoryStore) DeleteTask(ctx context.Context, id, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasksByID[id]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	// 从 agent 的任务切片中移除。
	agentTasks := m.tasks[t.AgentID]
	for i, tt := range agentTasks {
		if tt.TaskID == id {
			m.tasks[t.AgentID] = append(agentTasks[:i], agentTasks[i+1:]...)
			break
		}
	}
	delete(m.tasksByID, id)
	m.publish(events.Event{Action: "task_deleted", Target: id, TenantID: t.TenantID,
		Detail: "task purged", Level: events.LevelWarn})
	return true
}

// ============================================================================
// 告警规则：CreateAlertRule / ListAlertRules / DeleteAlertRule
// ============================================================================

// CreateAlertRule 创建告警规则：ID 为空时由 store 分配随机 ID；
// TenantID 为空时归一为 default。返回持久化后的规则（含分配的 ID）。
func (m *MemoryStore) CreateAlertRule(ctx context.Context, r *AlertRule) *AlertRule {
	if r == nil {
		return nil
	}
	if r.TenantID == "" {
		r.TenantID = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.ID == "" {
		r.ID = storekit.RandAlertRuleID()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	// 深拷贝存储，避免调用方继续修改 r 影响 store 内部状态
	// （AlertRule 字段均为值类型，浅拷贝即深拷贝）。
	stored := *r
	m.alertRules[r.ID] = &stored
	ret := *r
	return &ret
}

// ListAlertRules 返回告警规则；tenantID 非空时按租户过滤。
// 按创建时间升序返回深拷贝，避免外部修改破坏内部状态。
func (m *MemoryStore) ListAlertRules(ctx context.Context, tenantID string) []*AlertRule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*AlertRule, 0, len(m.alertRules))
	for _, r := range m.alertRules {
		if tenantID != "" && r.TenantID != tenantID {
			continue
		}
		cp := *r
		out = append(out, &cp)
	}
	// 按创建时间升序（插入排序，与 ListK8sClusters 风格一致）。
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && out[j].CreatedAt.Before(out[j-1].CreatedAt) {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
	return out
}

// DeleteAlertRule 删除告警规则，按 tenantID 校验归属，不存在或越权返回 false。
func (m *MemoryStore) DeleteAlertRule(ctx context.Context, id, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.alertRules[id]
	if !ok {
		return false
	}
	if r.TenantID != tenantID {
		return false
	}
	delete(m.alertRules, id)
	return true
}

// GetAlertRule 按 ID 返回单个告警规则（M2 持久化补全；不存在返回 nil）。
// 返回深拷贝避免外部并发修改破坏内部状态。
func (m *MemoryStore) GetAlertRule(ctx context.Context, id string) *AlertRule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.alertRules[id]
	if !ok {
		return nil
	}
	cp := *r
	return &cp
}

// UpdateAlertRule 更新告警规则（M2 持久化补全）。不存在返回 false。
// 保留原 CreatedAt（与 UpdateNotifyChannel 范式一致）。
func (m *MemoryStore) UpdateAlertRule(ctx context.Context, r *AlertRule) bool {
	if r == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.alertRules[r.ID]
	if !ok {
		return false
	}
	stored := *r
	stored.CreatedAt = old.CreatedAt // 保留原创建时间
	m.alertRules[r.ID] = &stored
	return true
}

// ============================================================================
// OS 安装模板：SaveOSTemplate / ListOSTemplates / GetOSTemplate / DeleteOSTemplate
// ============================================================================

// ============================================================================
// 多租户资源配额：QuotaConfig 存储（quotaConfigs map）
// ============================================================================

// GetQuota 返回租户配额配置（未设置返回 nil + nil error，由调用方回退默认配额）。
// 返回深拷贝避免外部并发修改破坏内部状态。
func (m *MemoryStore) GetQuota(ctx context.Context, tenantID string) (*QuotaConfig, error) {
	if tenantID == "" {
		return nil, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.quotaConfigs[tenantID]
	if !ok {
		return nil, nil
	}
	cp := *cfg
	return &cp, nil
}

// ListQuotas 返回所有租户的配额配置（管理端用，跨租户视图）。
func (m *MemoryStore) ListQuotas(ctx context.Context) ([]*QuotaConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*QuotaConfig, 0, len(m.quotaConfigs))
	for tenantID, cfg := range m.quotaConfigs {
		cp := *cfg
		cp.TenantID = tenantID
		out = append(out, &cp)
	}
	return out, nil
}

// SetQuota 设置或更新租户配额（按 tenantID 幂等 upsert）。cfg 为 nil 时删除。
func (m *MemoryStore) SetQuota(ctx context.Context, tenantID string, cfg *QuotaConfig) error {
	if tenantID == "" {
		return fmt.Errorf("tenantID must not be empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg == nil {
		delete(m.quotaConfigs, tenantID)
		return nil
	}
	stored := *cfg
	stored.TenantID = tenantID
	m.quotaConfigs[tenantID] = &stored
	return nil
}

// ============================================================================
// M2 集成：SilenceRule / NotifyChannel / NotifyTemplate 存储
