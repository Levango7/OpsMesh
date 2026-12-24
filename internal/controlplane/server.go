// Package controlplane 实现控制面：HTTP(B/S) 仪表盘 + gRPC 注册通道 + metrics。
// 通过 --mode=controlplane 启动。
//   - gRPC 9090：承载 agent 注册/心跳/拉任务/上报结果（真实 gRPC，JSON codec，见 grpc.go）。
//   - HTTP 8080：B/S 仪表盘 + GET /api/v1/devices（人工查看）+ POST /api/v1/tasks（内部下发入口）。
//   - metrics 9091：极简文本指标（观测）。
//
// 持久化后端由 --store 选择（默认 memory，可选 mysql）。
package controlplane

import (
	"context"
	cryptoRand "crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Levango7/OpsMesh/internal/ai/agent"
	aigateway "github.com/Levango7/OpsMesh/internal/ai/gateway"
	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/alertengine"
	"github.com/Levango7/OpsMesh/internal/approval"
	"github.com/Levango7/OpsMesh/internal/cmdb"
	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/controlplane/credentials"
	"github.com/Levango7/OpsMesh/internal/controlplane/cutover"
	"github.com/Levango7/OpsMesh/internal/controlplane/factory"
	"github.com/Levango7/OpsMesh/internal/controlplane/metricscache"
	"github.com/Levango7/OpsMesh/internal/controlplane/pluginhost"
	"github.com/Levango7/OpsMesh/internal/cost"
	"github.com/Levango7/OpsMesh/internal/cron"
	"github.com/Levango7/OpsMesh/internal/dataetl"
	"github.com/Levango7/OpsMesh/internal/deploy"
	"github.com/Levango7/OpsMesh/internal/egress"
	"github.com/Levango7/OpsMesh/internal/events"
	"github.com/Levango7/OpsMesh/internal/governance"
	"github.com/Levango7/OpsMesh/internal/helm"
	"github.com/Levango7/OpsMesh/internal/k8s"
	"github.com/Levango7/OpsMesh/internal/k8slifecycle"
	"github.com/Levango7/OpsMesh/internal/knowledge"
	"github.com/Levango7/OpsMesh/internal/lakehouse"
	"github.com/Levango7/OpsMesh/internal/licensing"
	"github.com/Levango7/OpsMesh/internal/logstore"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/metrics"
	"github.com/Levango7/OpsMesh/internal/notify"
	"github.com/Levango7/OpsMesh/internal/orchestration"
	"github.com/Levango7/OpsMesh/internal/otelx"
	"github.com/Levango7/OpsMesh/internal/platform"
	"github.com/Levango7/OpsMesh/internal/platform/cloudprovider"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/secrets"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
	"github.com/Levango7/OpsMesh/internal/tlsutil"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"

	"github.com/redis/go-redis/v9"
)

// Server 控制面服务（HTTP + gRPC + metrics）。
type Server struct {
	cfg         *config.Config
	httpPort    int
	grpcPort    int
	metricsPort int
	// metricsCounts 缓存 /metrics 的应用级计数（P1-6：每次抓取 5 次全量扫描 → TTL 内合并）。
	// 零值 = 不缓存，故测试里直接 &Server{...} 构造的老路径行为不变。
	metricsCounts metricscache.AppCountsCache
	requireAuth   bool
	tlsCert       string
	tlsKey        string
	clientCA      string
	// securityHeaders 安全响应头配置（nil ⇒ 包级缺省值；NewServer 从环境变量装配）。
	securityHeaders     *securityHeadersConfig
	shutdownWait        time.Duration
	bus                 events.Bus                        // 审计/告警事件总线（默认 noop）
	metrics             *metrics.M                        // 观测指标
	store               store.Store                       // 持久化存储（供 CMDB 等子系统复用）
	cmdbHandler         *cmdb.Handler                     // CMDB 处理器（Phase 1）
	logHandler          *logstore.Handler                 // M6 日志检索处理器
	deployHandler       *deploy.Handler                   // M3 部署中心处理器
	orchHandler         *orchestration.Handler            // M5 作业编排中心处理器
	aiopsHandler        *aiops.Handler                    // AIOps 故障分析与智能修复
	aiopsEngine         *aiops.Engine                     // AIOps 引擎实例（供告警→根因分析集成调用）
	proposalOutbox      store.AIChangeOutboxStore         // 高危提案持久投递队列（复用 #201 基座）
	leveeClient         *aiops.LEVEEClient                // LEVEE 提案接收客户端（nil=未配置端点）
	leveeOutboxInterval time.Duration                     // outbox 派发轮询间隔
	leveeMaxAttempts    int                               // 单条提案最大投递次数
	aiGatewayHandler    *aigateway.AIGatewayHandler       // AI 网关处理器（chat/embed/RAG/prompts）
	agentHandler        *agent.AgentHandler               // AI Agent 编排处理器
	knowledgeHandler    *knowledge.KnowledgeHandler       // 知识库处理器
	costHandler         *cost.CostHandler                 // 成本控制处理器
	governanceStore     *governance.MemoryStore           // 数据治理存储（内存）
	etlMemStore         *dataetl.MemoryStore              // ETL 作业存储（内存）
	lakehouseMemStore   *lakehouse.MemoryStore            // 湖仓存储（内存）
	k8sLifecycleHandler *k8slifecycle.K8sLifecycleHandler // K8s 生命周期处理器
	// 告警推送去重（notifyLoop 防重复）：按告警指纹（AlertID）记录已推送集合，
	// 替代旧版全局单一时间高水位 lastAlertSent——时间水位对乱序插入/跨租户告警/
	// 多副本时钟偏差不免疫（任一租户推送后水位前移，其它租户 CreatedAt 更早的
	// 告警被永久跳过）；指纹去重对上述场景全部免疫。
	// key=AlertID，value=推送成功时间；推送成功才写入（失败不标记，下轮重试）。
	// 条目保留 24h 后由 notifyLoop 周期清理（有界防泄漏；远大于聚合窗口 5min，
	// 足够覆盖任何重试需求）。
	alertSentMu sync.Mutex
	alertSent   map[string]time.Time
	// alertChannelSel：M2 规则"按规则选渠道"的意图登记（AlertID → {ids, at}）。
	// notifyAlertGroup 落库时写入、deliverAlert 读取（proto.Alert 无 RuleID 字段，
	// 选择意图只能随告警 ID 走内存）；自带时间戳、与 alertSent 同 cutoff 清理
	// （pruneAlertChannelSel）。
	alertChannelSelMu sync.Mutex
	alertChannelSel   map[string]alertChannelSelEntry
	// 告警聚合器：同源告警 5 分钟聚合 + 级别抑制（critical 抑制同源 warning）。
	alertAggr *notify.AlertAggregator
	// 告警多通道（Webhook + Email）。NewServer 从 cfg 构造；notifyLoop 每次推送复用。
	alertChannels *notify.Channels
	// SSE 实时推送：订阅者集合与互斥保护。
	// 每个 SSE 连接对应一个 buffered chan，publishEvent 非阻塞广播到所有订阅者。
	// 慢消费者（缓冲满）丢弃事件，避免一个慢客户端拖垮广播（设计取舍）。
	eventMu   sync.RWMutex
	eventSubs map[chan SSEEvent]struct{}

	// 控制面联邦管理器（nil=未启用联邦）。
	// 由 NewServer 在 cfg.FederationPeers 非空时构造；启用后路由层注册 /api/v1/federation/* 端点。
	fed *FederationManager

	// 用户中心 JWT 签发密钥（HS256，来自 config.JWTSecret；空=随机生成）。
	// 用于 auth.go 中登录/注册后签发 token。空时 NewServer 随机生成 32 字节密钥
	// （重启后旧 token 失效，仅开发/单实例适用）。
	jwtSecret []byte

	// apiKeyMgr API Key 管理引擎（H5 认证接入，复用 internal/platform）。
	// 由 NewServer 用 s.store 构造；authorizeByAPIKey 经 ValidateKey（SHA-256 hash 比对 +
	// Enabled/过期校验）与 HasScope（resource:action 与 Scopes 同构直比）完成
	// "Bearer om_*"/X-API-Key 凭据的认证与授权。
	// nil=未构造（部分测试直构 Server 时可能为 nil）：此时 API Key 分支一律按无效 key 拒绝，
	// 绝不因 nil panic 产生 500 而意外绕过认证闸。
	apiKeyMgr *platform.APIKeyManager

	// apiKeyUsage API Key 使用计数（LastUsedAt 内存聚合 MVP）。
	// key=APIKey.ID，value=成功认证累计次数；由 apiKeyUsageMu 保护。
	// 设计约束（FIXPLAN §2.3.3）：仅内存累计、禁止每请求同步写 store（Memory 锁竞争/
	// MultiSchema 跨 schema 路由/SQL 写放大）；后台批量刷写 goroutine 本期不做，
	// 重启丢失计数可接受。nil map 时 recordAPIKeyUsage 静默跳过（容错未初始化的测试 Server）。
	apiKeyUsageMu sync.Mutex
	apiKeyUsage   map[string]int64

	// kubeconfig 静态加密密钥（AES-256-GCM，来自 config.EncryptionKey base64 解码）。
	// k8s_cluster.go 的 encryptKubeconfig/decryptKubeconfig 用此密钥对 kubeconfig 做加解密。
	// 空=未配置（非生产模式），加解密退化为明文透传（保持 demo 兼容）；生产模式由 config.Validate 强制非空。
	encryptionKey []byte

	// loginGuard 登录/注册防爆破 + 限流。
	// 失败计数 + 账号锁定经 SessionStore 共享（多副本 HA 下任一副本触发锁定后其他副本也拒绝）；
	// IP 令牌桶限流保留进程内（多副本各自限流，副本数 N 时实际阈值 N*burst，可接受）。
	loginGuard *loginGuard

	// 会话状态存储（JWT 黑名单/限流计数/改密令牌）。
	// 默认 InProcessSessionStore（单副本/demo）；多副本 HA 配置 --session-store=redis:// 时用 RedisSessionStore。
	// 登出时 jti 加入黑名单，userFromToken 校验时检查；多副本经 Redis 共享使登出全局生效。
	sessionStore store.SessionStore

	// cutoverRouter TD-60 方案 C（按用户群分批切换）的裁决器：名册 + 增量开关 + D 执行开关。
	// 为 nil 或总闸关闭时全部请求按本地处理（与切流前逐字一致）。
	// 见 internal/controlplane/cutover 与 docs/td60-cutover-signal-design.md。
	cutoverRouter *cutover.Router

	// electorClient 任务域选主客户端（TD-60 任务域切流）。
	// nil=使用存根实现（单副本/开发模式）；非 nil=gRPC 调用 task-svc LeaderElectorService。
	// taskServiceClient 任务服务 gRPC 客户端（TD-60 任务域 HTTP 切流）。
	// nil=使用存根实现（单副本/开发模式）；非 nil=gRPC 调用 task-svc TaskService。
	taskServiceClient taskv1.TaskServiceClient
	// resultServiceClient 任务结果服务 gRPC 客户端（TD-60 任务域 HTTP 切流）。
	// nil=使用存根实现（单副本/开发模式）；非 nil=gRPC 调用 task-svc ResultService。
	resultServiceClient taskv1.ResultServiceClient
	electorClient       LeaderElectorClient

	// DeviceFP deadline：超过此时刻签发的 refresh token 必须绑定 DeviceFP（非空）。
	// 零值=不强制（向后兼容）；非零=渐进式强制设备绑定。
	// 由 NewServer 从 cfg.DeviceFPDeadline 初始化。
	deviceFPDeadline time.Time

	// clusterMgr K8s 多集群连接管理器（Phase 3）。
	// 由 NewServer 构造；用户创建/更新集群时 AddCluster，删除时 RemoveCluster，测试连接时 TestCluster。
	clusterMgr *k8s.ClusterManager

	// OTel 链路追踪：TracerProvider 优雅关闭函数。
	// 由 NewServer 调用 otelx.Init 构造；Start 优雅退出时调用以 flush 残留 span。
	// nil=未启用 OTel（endpoint 空且 stdout=false），退出时跳过。
	otelShutdown otelx.ShutdownFunc

	// API 限流器：按 IP 令牌桶限流，超过阈值返回 429 Too Many Requests。
	// nil=禁用限流（CBRateLimitPerSec<=0，向后兼容）。
	rateLimiter *rateLimiter
	// trustedProxyNets 可信反代 CIDR（ADR-2026-11-15 §ADR-1；TrustProxy=true 时非空）。
	trustedProxyNets []*net.IPNet
	// tenantRateLimiter 租户级限流（ADR-2026-11-15 §ADR-1；nil=禁用）。
	tenantRateLimiter *rateLimiter
	// ssePub SSE 跨副本发布的 Redis 客户端（ADR-2026-11-15 §ADR-2；nil=单实例本地广播）。
	ssePub         *redis.Client
	lastSSEPubWarn time.Time

	// M2 集成：告警规则引擎 + 静默器 + 聚合器 + 通知管理器。
	// alertEngine 持有 alertengine.AlertRule 集合，周期评估设备指标触发告警事件；
	// alertSilencer 按标签匹配 + 时间窗口抑制告警事件；
	// alertAggregator 按 groupBy 字段聚合告警事件（避免告警风暴）；
	// alertNotifier 多渠道推送（渠道来自 --notify-channels-config 文件；TD-92 收口前
	// 生产构造从不注入渠道，Notify 恒静默丢弃）+ 模板渲染 + 重试 + 去重。
	// 全部在 NewServer 构造；nil=未启用 M2 告警引擎（向后兼容，仅依赖 notifyLoop 推送）。
	alertEngine     *alertengine.Engine
	alertSilencer   *alertengine.Silencer
	alertAggregator *alertengine.Aggregator
	alertNotifier   *notify.Notifier
	// autoRemediateEnabled 开启后，基础设施预警（CPU/内存/磁盘）触发时，
	// 自动下发对应的 OS 优化模板任务到受影响设备（一键自愈）。默认 false。
	autoRemediateEnabled bool

	// 告警通道密钥外置：SecretProvider 实例（env/file/vault/chain）。
	// 由 NewServer 调用 secrets.FromConfig 构造；nil=未启用密钥外置（向后兼容）。
	// 注入到 alertNotifier 与 buildChannel，使渠道构造支持 ${key} 格式密钥引用解析。
	// 构造失败时：生产模式 fail-fast，非生产模式打 Warning 继续（保持本地体验兼容）。
	secretProvider       secrets.SecretProvider
	cloudProviderFactory *cloudprovider.AdapterFactory

	// 集成：告警抑制器（基于活跃告警状态的动态抑制）。
	// alertInhibitor 持有抑制规则与活跃告警集合，告警评估前检查 IsInhibited 跳过通知，
	// 评估后对 firing 告警调用 TrackActive，告警恢复时调用 RemoveActive。
	// 与 alertSilencer 的区别：
	//   - alertSilencer：基于时间窗口的静态抑制（运维主动配置静默规则）。
	//   - alertInhibitor：基于活跃告警状态的动态抑制（父告警存在时自动抑制子告警）。
	// nil=未启用告警抑制（向后兼容，--inhibit-rules-file 为空时），评估流程跳过抑制检查。
	alertInhibitor *alertengine.AlertInhibitor

	// 异常检测引擎：基于基线偏离的告警规则（滑动窗口 Z-Score + EWMA 突变检测）。
	// 由 NewServer 在 cfg.AnomalyDetection=true 时构造；alertEngineLoop 对设备指标调用 Evaluate，
	// 异常时产生 AnomalyAlert 并转换为 AlertEvent 进入现有告警链（静默/聚合/通知）。
	// nil=未启用异常检测（向后兼容，--anomaly-detection=false 时），评估流程跳过异常检测。
	anomalyEngine *alertengine.AnomalyEngine

	// AI-05 候选抑制规则挖掘状态（见 alert_inhibit_candidates.go）：
	// 告警事件环形历史 + 候选 registry（Status 恒 candidate，不进 alertInhibitor）。
	// 由 NewServer 在 cfg.AIOpsEnabled=true 时构造；nil=未启用（向后兼容），
	// evaluateAlertsOnce 跳过采样、候选 API 返回 enabled=false。
	inhibitMining *inhibitMining

	// M3 集成：Helm 应用商店（仓库管理 + Release 管理 + 预置目录）。
	// helmRepo 管理 Chart 仓库集合（add/remove/list/search），helmRelease 管理 Release 生命周期
	// （install/upgrade/rollback/uninstall/list/history）；两者通过 helm CLI 调用 helm 命令行。
	// nil=未启用 Helm 应用商店（向后兼容）；当前实现总是构造，helm CLI 不存在时 API 返回 503。
	helmRepo    *helm.RepoManager
	helmRelease *helm.ReleaseManager

	// M5 集成：批量运维/灰度发布 + 定时任务管理 + 审批引擎。
	// batches 持有批量/灰度发布的内存索引（重启后丢失，任务实例本身在 store 中持久化）。
	// scheduleMgr 维护定时任务元数据（ScheduleEntry CRUD + 暂停/恢复）。
	// approvalEngine 持有审批流定义与审批请求状态机（来自 internal/approval 包）。
	batches        *batchStore
	scheduleMgr    *cron.Manager
	approvalEngine *approval.Engine

	// abacPolicies ABAC 策略镜像（审计整改批次17：服务端评估用；policy-create 时同步登记）。
	// 批次47：缓存旁路版本/租户索引支撑写穿 + 多副本 5s 刷新（见 abac_persistence.go）：
	//   - abacVersions：(tenantID, policyID) -> store version，刷新时未变即跳过重建；
	//   - abacTenants：本副本见过的租户，限定刷新回读范围；
	//   - abacRev：缓存修订号，刷新应用前校验（期间有本地写则放弃本轮快照）。
	abacMu       sync.RWMutex
	abacPolicies []abacPolicy
	abacVersions map[string]int64
	abacTenants  map[string]struct{}
	abacRev      uint64

	// abacBundle 策略包签发缓存（M1，见 abac_bundle_endpoint.go）。
	// 同一租户、同一策略快照复用同一份已签名 artifact，使 ETag 在策略未变期间保持稳定
	// （bundleID/IssuedAt 不随每次请求抖动）。abacBundleNow 供测试注入固定时钟，nil=time.Now。
	abacBundleMu    sync.Mutex
	abacBundleCache map[string]abacBundleArtifact
	abacBundleNow   func() time.Time

	// M6 集成：网络拓扑缓存。
	// networkTopologyCache 持有最近一次探测的拓扑数据 + 5 分钟过期时间，
	// 由 handleNetworkTopology 在 ?refresh=true 时刷新，handleNetworkTopologyCache 读取。
	// 内存缓存（重启后丢失），不持久化到 store（拓扑数据时效性强，无需持久化）。
	networkTopologyCache *NetworkTopologyCache

	// TLS 证书热重载器（仅当 cfg.TLSWatch=true 且 TLSCert/TLSKey 非空时构造）。
	// buildGRPC 创建并赋值，server_lifecycle.go 的 Start 优雅退出时调用 Close 释放 watcher。
	// nil=未启用热重载（向后兼容，证书更新需重启服务）。
	tlsReloader *tlsutil.CertificateReloader

	// cmdbCollector CMDB 定时采集器：周期从 agent 上报的设备指标采集
	// 主机/服务元信息，更新 CMDB CI。由 NewServer 构造，Start 启动 goroutine 运行 Run(ctx)。
	// nil=未启用（向后兼容，仅手动 POST /api/v1/cmdb/collect 时返回 503）。
	cmdbCollector *CMDBCollector

	// cmdbApprovalMgr CMDB 变更审批管理器：CI 创建/修改/删除走审批流，
	// 审批通过后才执行实际变更。由 NewServer 构造，路由 /api/v1/cmdb/changes/*。
	cmdbApprovalMgr *CMDBApprovalManager

	// 多租户资源配额管理器：租户级资源配额检查 + 用量统计。
	// 由 NewServer 在 cfg.QuotaEnabled=true 时构造；nil=未启用配额检查（向后兼容）。
	// 启用后设备/任务/告警创建路径调用 CheckDevice/CheckTask/CheckAlert 校验是否超额。
	// API 路由 /api/v1/quotas[/{tenantID}] 在 server_lifecycle.go Start 中注册。
	quotaMgr *QuotaManager

	// Phase 5 API 网关运行期状态：路由规则 + 限流器 + 统计。
	// 由 NewServer 构造；nil=未启用网关（向后兼容，handler 调用前由 ensureGateway 兜底）。
	// 路由规则按 tenantID 隔离，进程级内存（重启后丢失，运行期配置）。
	gateway *gatewayState
	// gatewayOnce 保证 ensureGateway 在并发调用下只构造一次 gateway 状态。
	// 即使多个 handler goroutine 同时进入 ensureGateway，也只会赋值一次。
	gatewayOnce sync.Once

	// lic 商业授权状态，启动时定稿（见 license_gate.go）。
	// nil=未初始化；测试直接构造 Server 而不经 NewServer 时为 nil，
	// 此时 licensed() 返回 false、企业版闸门按未授权处理（fail-closed）。
	lic *licenseState

	// deviceQuota 商业授权的设备容量闸（License.Devices 的技术执行点）。
	// 由 NewServer 依据授权凭据与配置构造；nil=未接线（测试直构 Server 时），
	// 此时不做任何容量限制。规则见 license_quota.go 与 internal/licensing。
	deviceQuota *licensing.Quota

	// automationEvalInterval 自动化引擎评估周期（来自 cfg.AutomationEvalInterval）。
	// server_lifecycle.go Start 中 startAutomationEvalLoop(ctx, automationEvalInterval)
	// 周期调用 processAutomationRules 评估 enabled 规则并执行命中动作。
	automationEvalInterval time.Duration

	// backupDir 灾备备份归档目录（NewServer 用 cfg.DataDir + "/backups" 初始化）。
	// handleBackupCreate 后台 goroutine 将 JSON 快照打包为 backup-<ts>-<id>.tar.gz 写入此目录；
	// handleBackupRestore 从该目录读取归档写回 store。空值时回退 os.TempDir()/opsmesh-backups。
	backupDir string
}

// startRefreshSweep 周期清理过期刷新令牌（store 持久化后改为 no-op，
// 过期清理由 consumeRefreshToken 顺带完成；保留 sweep 机制以兼容未来 store 层扩展批量清理）。
//
// 退出机制：goroutine 通过 select 监听 ctx.Done() 与 ticker.C，ctx 取消时优雅退出并 Stop ticker，
// 避免 goroutine 泄漏。调用方（Start）在收到终止信号时取消 ctx 即可让 goroutine 退出。
func (s *Server) startRefreshSweep(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Hour
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.purgeExpiredRefreshTokens()
			}
		}
	}()
}

// shutdownOTel OTel 优雅关闭：flush 残留 span 到导出器。
// 未启用 OTel（otelShutdown 为 nil 或 no-op）时直接返回，零开销。
// 用 5s 超时避免退出窗口耗尽在 OTel flush 上（BatchSpanProcessor 批量上报）。
func (s *Server) shutdownOTel() {
	if s.otelShutdown == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.otelShutdown(ctx); err != nil {
		logx.Error(ctx, "controlplane: OTel shutdown 失败", err)
	}
}

// shutdownTLSReloader TLS 证书热重载器优雅关闭。
// 未启用热重载（tlsReloader 为 nil）时直接返回，零开销。
// 关闭 fsnotify watcher 与退出 watchLoop goroutine，避免资源泄漏。
func (s *Server) shutdownTLSReloader() {
	if s.tlsReloader == nil {
		return
	}
	if err := s.tlsReloader.Close(); err != nil {
		logx.Error(context.Background(), "controlplane: TLS reloader 关闭失败", err)
	}
}

// TD-97 ① 共享预算件：BudgetManager 单实例 + 四个 Gateway 全挂同一份。
//
// 为什么必须共享：本结构体 Literal 里历史上建了 4 个独立 Gateway（AI handler /
// agent orchestrator / agent handler / knowledge handler），各自持一份预算就是
// 四个各算各的账——租户打满 A 实例的额度，B 实例照样放行。计量与执法的口径
// 天然要求进程内唯一计数器，故在此提出来一次注入。
//
// dev/memory 语义（写进契约的口子）：重启归零、多副本各自计数（副本数×额度）。
// SQL 部署使用同一 SQLStore，获得持久化、跨副本、原子硬限。
var (
	sharedBudgets     *cost.BudgetManager
	sharedBudgetsOnce sync.Once
)

// sharedBudgetManager 返回进程内唯一的 BudgetManager（惰性单例）。
// 首个调用方可传入主存储；SQL 部署使用同一 SQLStore，获得持久化、跨副本、原子硬限。
func sharedBudgetManager(st ...store.Store) *cost.BudgetManager {
	sharedBudgetsOnce.Do(func() {
		// issue #98：接上 BudgetStore 实现，预算/告警走统一持久化接口而非裸 map。
		var bs cost.BudgetStore = cost.NewMemoryBudgetStore()
		if len(st) > 0 {
			if ss, ok := st[0].(*sqlstore.SQLStore); ok {
				bs = ss
			}
		}
		sharedBudgets = cost.NewBudgetManager(bs)
	})
	return sharedBudgets
}

// newSharedCostHandler 构造挂在共享预算上的 cost handler（只读展示面同时变真）。
func newSharedCostHandler(st ...store.Store) *cost.CostHandler {
	return cost.NewCostHandler(sharedBudgetManager(st...), cost.NewModelRouter(), cost.NewCostTracker())
}

// aiGatewayOptions 是 NewServer 启动期完成校验的 Provider 装配结果。
// Provider 实例只持有配置与 http.Client，可安全共享给四个 Gateway；
// 熔断/限流仍由各 Gateway 独立持有，预算继续共享。
type aiGatewayOptions struct {
	configs       []aigateway.ProviderConfig
	providers     map[string]aigateway.LLMProvider
	embedProvider string
}

func prepareAIGatewayOptions(cfg *config.Config) (aiGatewayOptions, error) {
	opts := aiGatewayOptions{providers: make(map[string]aigateway.LLMProvider)}
	configs, err := aigateway.ParseProviderConfigs(cfg.AIGatewayProviders)
	if err != nil {
		return opts, err
	}
	opts.configs = configs
	opts.embedProvider = cfg.AIGatewayEmbedProvider
	if opts.embedProvider == "" {
		if len(configs) == 1 {
			opts.embedProvider = configs[0].Name
		} else {
			opts.embedProvider = "openai"
		}
	}
	if len(configs) == 0 && cfg.AIGatewayEmbedProvider != "" {
		return opts, fmt.Errorf("ai-gateway-embed-provider requires at least one configured AI gateway provider")
	}
	for _, pc := range configs {
		provider, err := aigateway.NewProvider(pc)
		if err != nil {
			return opts, fmt.Errorf("construct AI gateway provider %q: %w", pc.Name, err)
		}
		opts.providers[pc.Name] = provider
	}
	if len(configs) > 0 {
		if _, ok := opts.providers[opts.embedProvider]; !ok {
			return opts, fmt.Errorf("ai-gateway-embed-provider %q is not configured", opts.embedProvider)
		}
	}
	return opts, nil
}

// budgetedGateway 建一个挂了共享预算与已装配 Provider 的 Gateway。
func budgetedGateway(opts aiGatewayOptions) *aigateway.Gateway {
	g := aigateway.NewGateway()
	g.SetBudgets(sharedBudgetManager())
	for _, pc := range opts.configs {
		g.RegisterProvider(pc, opts.providers[pc.Name])
	}
	return g
}

func newBudgetedAIGatewayHandler(opts aiGatewayOptions, st ...store.Store) *aigateway.AIGatewayHandler {
	var vs aigateway.VectorStore = aigateway.NewInMemoryVectorStore()
	var ps aigateway.PromptStore
	if len(st) > 0 {
		if ss, ok := st[0].(*sqlstore.SQLStore); ok {
			vs = aigateway.NewSQLVectorStore(ss)
			ps = aigateway.NewSQLPromptTemplateStore(ss)
		}
	}
	h := aigateway.NewAIGatewayHandler(budgetedGateway(opts), vs, 5, ps)
	h.SetEmbedProvider(opts.embedProvider)
	return h
}

// newKnowledgeStore 按持久化后端选择知识库存储。agent 工具（search_knowledge）
// 与 knowledge handler 必须共用同一实例：内存后端不共享就是两份互不可见的文档库，
// SQL 后端则天然同库。
func newKnowledgeStore(st ...store.Store) knowledge.KnowledgeStore {
	if len(st) > 0 {
		if ss, ok := st[0].(*sqlstore.SQLStore); ok {
			return knowledge.NewSQLKnowledgeStore(ss)
		}
	}
	return knowledge.NewInMemoryKnowledgeStore()
}

func newBudgetedAgentHandler(ks knowledge.KnowledgeStore, opts aiGatewayOptions, st ...store.Store) *agent.AgentHandler {
	// agent 包有两处 Gateway（orchestrator + handler 直连），都挂共享预算与同一套 Provider。
	// 只读工具接线（query_device/query_metrics/search_knowledge）挂在依赖判空之后：
	// 有 store 与知识库才接，缺任一则保持 notWired（501 + /tools 置灰）。
	// 副作用工具（execute_command/create_ticket/web_search）刻意不在此接直连——
	// 命令执行须走 aiops 提案 → 原生任务审批，任务/工单创建须走 task-svc 权限路径。
	deps := &agent.ToolDeps{}
	if len(st) > 0 && st[0] != nil {
		deps.Devices = st[0]
	}
	if ks != nil {
		deps.Knowledge = knowledge.NewHybridRetriever(ks, budgetedGateway(opts), 10)
	}
	tools := agent.NewBuiltinToolRegistry(deps)
	o := agent.NewOrchestrator(budgetedGateway(opts), tools, agent.NewMemoryManager())
	return agent.NewAgentHandler(o, budgetedGateway(opts), agent.NewMemoryManager(), tools)
}

func newBudgetedKnowledgeHandler(ks knowledge.KnowledgeStore, opts aiGatewayOptions) *knowledge.KnowledgeHandler {
	return knowledge.NewKnowledgeHandler(ks, budgetedGateway(opts))
}

// securityHeadersFromEnv 从环境变量装配安全响应头配置。
//
// 临时接线：internal/config 尚无 SecurityHeaders/CSPPolicy 字段（另一条线在改
// config.go，本批次不得触碰），故在服务启动时直接读取环境变量：
//   - OPSMESH_SECURITY_HEADERS：总开关，缺省 true；
//   - OPSMESH_CSP_POLICY：CSP 策略，缺省见 defaultSecurityCSPPolicy；显式置空关闭 CSP；
//   - OPSMESH_HSTS：明文 HTTP 也注入 HSTS 的显式开关，缺省 false。
//
// 解析失败保留缺省值，避免一个拼写错误就把安全头整体关掉。
func securityHeadersFromEnv() securityHeadersConfig {
	cfg := defaultSecurityHeadersConfig()
	if v := strings.TrimSpace(os.Getenv("OPSMESH_SECURITY_HEADERS")); v != "" {
		if enabled, err := strconv.ParseBool(v); err == nil {
			cfg.Disabled = !enabled
		}
	}
	if v, ok := os.LookupEnv("OPSMESH_CSP_POLICY"); ok {
		cfg.CSPPolicy = strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(os.Getenv("OPSMESH_HSTS")); v != "" {
		if enabled, err := strconv.ParseBool(v); err == nil {
			cfg.HSTSEnabled = enabled
		}
	}
	return cfg
}

// shouldEnforceInitialCredentials decides whether the seed-credential hardening
// runs. Demo mode keeps the public admin123 for one-click use ONLY when the
// operator supplied no credential channel; an explicit password/file must never
// be ignored.
func shouldEnforceInitialCredentials(cfg *config.Config) bool {
	return !cfg.Demo || cfg.AdminPassword != "" || cfg.AdminPasswordFile != ""
}

// configuredLEVEEClient builds the proposal delivery client from the
// deployment's endpoint, bearer token and mTLS material. A certificate/key
// pair is the production service identity; the bearer token remains the
// laboratory alternative. Misconfigured TLS material fails startup rather
// than silently falling back to unauthenticated (or token-only) delivery.
func configuredLEVEEClient(cfg *config.Config) (*aiops.LEVEEClient, error) {
	if cfg == nil || strings.TrimSpace(cfg.AIOpsLEVEEEndpoint) == "" {
		return nil, nil
	}
	return aiops.NewLEVEEClientWithTLS(cfg.AIOpsLEVEEEndpoint, cfg.AIOpsLEVEEAPIToken,
		time.Duration(cfg.AIOpsLEVEETimeout)*time.Second,
		cfg.AIOpsLEVEETLSCert, cfg.AIOpsLEVEETLSKey, cfg.AIOpsLEVEETLSCA)
}

func NewServer(cfg *config.Config) (*Server, error) {
	// Kafka brokers/topic 经参数传入事件总线（避免 os.Setenv 并发不安全）。
	bus, busErr := events.New(cfg.EventBus, cfg.KafkaBrokers, cfg.KafkaTopic)
	if busErr != nil {
		return nil, fmt.Errorf("event bus construction failed: %w", busErr)
	}
	st, storeErr := factory.SelectStore(cfg, bus)
	if storeErr != nil {
		// 安全加固：静默回退改 fail-fast。
		// 生产模式（cfg.Production == true）：MySQL 初始化失败直接返回错误，避免静默回退 memory
		// 导致数据丢失/分裂（多副本 memory store 各自独立，写入互不可见）。
		if cfg.Production {
			return nil, fmt.Errorf("持久化后端初始化失败（生产模式 fail-fast）: %w", storeErr)
		}
		// 非生产模式（开发/demo/测试）：打 Warning 后回退 memory，保持本地体验兼容。
		logx.Warn(context.Background(), "持久化后端初始化失败，非生产模式回退 memory（生产模式将 fail-fast）", "err", storeErr)
		st = store.NewMemoryStore().WithSecret(cfg.ProvisionSecret).WithBus(bus).WithDemo(cfg.Demo)
	}
	// M3/M5 子存储：与主存储同一策略——生产模式初始化失败即终止启动（P1-8），
	// 非生产模式回退内存并由 subStoreOrFallback 打 Warning。
	deployHandler, err := factory.NewDeployHandler(st, cfg.Production)
	if err != nil {
		return nil, err
	}
	orchHandler, err := factory.NewOrchestrationHandler(st, cfg.Production)
	if err != nil {
		return nil, err
	}
	secHeaders := securityHeadersFromEnv()
	aiGWOpts, err := prepareAIGatewayOptions(cfg)
	if err != nil {
		return nil, fmt.Errorf("AI Gateway Provider 装配失败: %w", err)
	}
	leveeClient, err := configuredLEVEEClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("LEVEE 提案投递客户端配置无效: %w", err)
	}
	// 知识库存储单例：knowledge handler 与 AI Agent 的 search_knowledge 工具
	// 必须共用同一实例（内存后端不共享即两份互不可见的文档库）。
	ks := newKnowledgeStore(st)
	s := &Server{
		cfg:             cfg,
		store:           st,
		httpPort:        cfg.HTTPPort,
		grpcPort:        cfg.GRPCPort,
		metricsPort:     cfg.MetricsPort,
		metricsCounts:   metricscache.AppCountsCache{TTL: cfg.MetricsCacheTTL},
		requireAuth:     cfg.RequireAuth,
		tlsCert:         cfg.TLSCert,
		tlsKey:          cfg.TLSKey,
		clientCA:        cfg.ClientCA,
		securityHeaders: &secHeaders,
		shutdownWait:    cfg.ShutdownTimeout,
		bus:             bus,
		metrics:         metrics.New(),
		cmdbHandler:     factory.NewCMDBHandler(st),
		logHandler:      factory.NewLogHandler(st, cfg),
		deployHandler:   deployHandler,
		orchHandler:     orchHandler,
		aiopsHandler:    aiops.NewHandler(aiops.NewEngine(cfg, st)),
		aiopsEngine:     aiops.NewEngine(cfg, st),
		proposalOutbox: func() store.AIChangeOutboxStore {
			ob, ok := st.(store.AIChangeOutboxStore)
			if !ok {
				return nil
			}
			return ob
		}(),
		leveeClient: leveeClient,
		leveeOutboxInterval: func() time.Duration {
			if cfg.AIOpsLEVEEOutboxInterval <= 0 {
				return 5 * time.Second
			}
			return time.Duration(cfg.AIOpsLEVEEOutboxInterval) * time.Second
		}(),
		leveeMaxAttempts: func() int {
			if cfg.AIOpsLEVEEMaxAttempts <= 0 {
				return 8
			}
			return cfg.AIOpsLEVEEMaxAttempts
		}(),
		costHandler:      newSharedCostHandler(st),
		governanceStore:  governance.NewMemoryStore(),
		aiGatewayHandler: newBudgetedAIGatewayHandler(aiGWOpts, st),
		agentHandler:     newBudgetedAgentHandler(ks, aiGWOpts, st),
		knowledgeHandler: newBudgetedKnowledgeHandler(ks, aiGWOpts),
		k8sLifecycleHandler: func() *k8slifecycle.K8sLifecycleHandler {
			if sqlStore, ok := st.(*sqlstore.SQLStore); ok {
				return k8slifecycle.NewK8sLifecycleHandler(sqlStore)
			}
			// memory 模式同样构造（store=nil）：handler 的持久化调用点全部
			// h.store != nil 守卫（仅跳过作业持久化）；且接线测试
			// （ai_agent / k8s_lifecycle）在 memory 模式断言 handler 非空，
			// 此前返回 nil 直接在 NewServer 接线处 panic（main 自 846208a 连红）。
			return k8slifecycle.NewK8sLifecycleHandler(nil)
		}(),
		cloudProviderFactory: cloudprovider.NewAdapterFactory(),
		eventSubs:            make(map[chan SSEEvent]struct{}), // SSE 订阅者集合
		alertAggr:            notify.NewAlertAggregator(),      // 告警聚合器
		alertChannels: &notify.Channels{ // 多通道（Webhook + Email）
			NotifierType: cfg.AlertNotifierType,
			WebhookURL:   cfg.AlertWebhookURL,
			Email: &notify.EmailConfig{
				Host: cfg.AlertEmailHost,
				Port: cfg.AlertEmailPort,
				User: cfg.AlertEmailUser,
				Pass: cfg.AlertEmailPass,
				From: cfg.AlertEmailFrom,
				To:   cfg.AlertEmailTo,
			},
		},
		// M2 集成：初始化告警规则引擎 + 静默器 + 聚合器 + 通知管理器。
		// 引擎注入基于 store 设备指标的真实 MetricsProvider（#101：此前传 nil ⇒ 降级 Noop
		// ⇒ Query 恒不可用 ⇒ 任何告警规则都不可能触发）。
		// 聚合器按 deviceID + severity 分组，每组最多 100 条。
		// 通知管理器启用 5 分钟去重 + 默认重试策略。
		alertEngine:     newAlertEngine(st),
		alertSilencer:   alertengine.NewSilencer(nil),
		alertAggregator: alertengine.NewAggregator([]string{"deviceID", "severity"}, 100),
		// 此前两处生产构造都不传 WithChannels ⇒ channels 恒空 ⇒ M2/自动化的通知全部
		// 静默丢弃；SecretProvider 重建（下方）也走同一 helper，渠道不再丢失。
		alertNotifier: newAlertNotifier(cfg, nil),
		// H5 认证接入：API Key 管理引擎（复用 store，ValidateKey/HasScope 均为只读操作）。
		apiKeyMgr: platform.NewAPIKeyManager(st),
		// LastUsedAt 内存聚合计数（MVP：仅累计不落库，见 Server.apiKeyUsage 注释）。
		apiKeyUsage: make(map[string]int64),
		// 告警推送去重集合（按 AlertID 指纹；见 Server.alertSent 注释）。
		alertSent: make(map[string]time.Time),
		// 按规则选渠道的意图登记表（与 alertSent 同 cutoff 清理；见 Server.alertChannelSel 注释）。
		alertChannelSel: make(map[string]alertChannelSelEntry),
		// Phase 5 API 网关运行期状态（路由规则 + 限流器 + 统计）。
		gateway: newGatewayState(),
		// 商业授权状态：启动时定稿一次，之后只读（见 license_gate.go）。
		lic: initLicenseState(cfg),
		// 自动化引擎评估周期（startAutomationEvalLoop 消费；<=0 时 loop 内部按 30s 兜底）。
		automationEvalInterval: cfg.AutomationEvalInterval,
		// 灾备备份归档目录：data-dir/backups（与 CLI backup 子命令同源，便于运维统一备份数据目录）。
		backupDir: filepath.Join(cfg.DataDir, "backups"),
	}
	// 批次47：启动时从 store 全量恢复 ABAC 策略镜像（重启不丢；store 为空则保持内存态语义）。
	s.initABACPoliciesFromStore()
	// AI-10 日志模板候选标注开关：与 aiops 引擎同一总开关（--aiops-enabled /
	// OPSMESH_AIOPS_ENABLED）。未开启时日志查询响应逐字节与既有行为一致。
	s.logHandler.SetAIOpsEnabled(cfg.AIOpsEnabled)
	// 商业授权设备容量闸：按已解析的授权凭据（License.Devices）与配置构造。
	// 必须在 s.lic 定稿之后构造（限额来自凭据载荷）。
	s.deviceQuota = newDeviceQuota(cfg, s.lic, st)
	// 默认基础设施预警规则（CPU/内存/磁盘阈值），租户隔离用 "system"。
	// 规则启用后，alertEngineLoop 会对设备指标周期评估并触发告警事件。
	if s.alertEngine != nil {
		defaultAlertRules := []alertengine.AlertRule{
			{
				ID:       "infra-cpu-high",
				Name:     "CPU 使用率过高",
				TenantID: "system",
				Enabled:  true,
				Conditions: []alertengine.Condition{
					{Metric: "cpu_usage", Operator: alertengine.OpGT, Threshold: 90, Window: 0},
				},
				Logic:          alertengine.LogicAnd,
				Duration:       0,
				Severity:       alertengine.SeverityWarning,
				NotifyChannels: nil,
				CreatedAt:      time.Now(),
				UpdatedAt:      time.Now(),
			},
			{
				ID:       "infra-mem-high",
				Name:     "内存使用率过高",
				TenantID: "system",
				Enabled:  true,
				Conditions: []alertengine.Condition{
					{Metric: "mem_usage", Operator: alertengine.OpGT, Threshold: 90, Window: 0},
				},
				Logic:          alertengine.LogicAnd,
				Duration:       0,
				Severity:       alertengine.SeverityWarning,
				NotifyChannels: nil,
				CreatedAt:      time.Now(),
				UpdatedAt:      time.Now(),
			},
			{
				ID:       "infra-disk-high",
				Name:     "磁盘使用率过高",
				TenantID: "system",
				Enabled:  true,
				Conditions: []alertengine.Condition{
					{Metric: "disk_usage", Operator: alertengine.OpGT, Threshold: 90, Window: 0},
				},
				Logic:          alertengine.LogicAnd,
				Duration:       0,
				Severity:       alertengine.SeverityCritical,
				NotifyChannels: nil,
				CreatedAt:      time.Now(),
				UpdatedAt:      time.Now(),
			},
			{
				ID:       "infra-gpu-usage-high",
				Name:     "GPU 核心使用率过高",
				TenantID: "system",
				Enabled:  true,
				Conditions: []alertengine.Condition{
					{Metric: "gpu_usage", Operator: alertengine.OpGT, Threshold: 90, Window: 0},
				},
				Logic:          alertengine.LogicAnd,
				Duration:       0,
				Severity:       alertengine.SeverityWarning,
				NotifyChannels: nil,
				CreatedAt:      time.Now(),
				UpdatedAt:      time.Now(),
			},
			{
				ID:       "infra-gpu-mem-high",
				Name:     "GPU 显存使用率过高",
				TenantID: "system",
				Enabled:  true,
				Conditions: []alertengine.Condition{
					{Metric: "gpu_mem_usage", Operator: alertengine.OpGT, Threshold: 90, Window: 0},
				},
				Logic:          alertengine.LogicAnd,
				Duration:       0,
				Severity:       alertengine.SeverityWarning,
				NotifyChannels: nil,
				CreatedAt:      time.Now(),
				UpdatedAt:      time.Now(),
			},
			{
				ID:       "infra-gpu-temp-high",
				Name:     "GPU 温度过高",
				TenantID: "system",
				Enabled:  true,
				Conditions: []alertengine.Condition{
					{Metric: "gpu_temp", Operator: alertengine.OpGT, Threshold: 80, Window: 0},
				},
				Logic:          alertengine.LogicAnd,
				Duration:       0,
				Severity:       alertengine.SeverityCritical,
				NotifyChannels: nil,
				CreatedAt:      time.Now(),
				UpdatedAt:      time.Now(),
			},
		}
		for _, r := range defaultAlertRules {
			if err := s.alertEngine.AddRule(&r); err != nil {
				logx.Error(context.Background(), "controlplane: register default alert rule failed", err, "ruleID", r.ID)
			}
		}
	}
	// 告警通知出网策略注入（必须在开始接收流量前完成，notify 侧之后只读）。
	//
	// 为什么需要注入：internal/notify 此前用裸 http.DefaultClient 出网，**完全绕过**
	// 了 --webhook-allow-private 这个开关——管理员设了安全基线，通知照样能打内网。
	// 现在 notify 复用 egress 包，与 API 层的通知渠道 CRUD 校验**共用同一条策略**，
	// 消除"保存时一套口径、投递时另一套口径"的自相矛盾。
	notify.SetEgressClient(egress.NewClient(notifyEgressTimeout, cfg.WebhookAllowPrivate))
	// 插件宿主接线（TD-62）：把 internal/plugin 框架接进启动路径。
	//
	// 为什么必须在这里而不是别处：SetPluginManager 此前只有测试调用，
	// 于是"可插拔扩展"在源码里成立、在交付物里不存在。放在 NewServer 里，
	// 配置错误的代价就从"运行期静默无插件"变成"启动期报错"。
	//
	// --plugin-manifest 为空 ⇒ 返回 (nil,0,nil)，**不调用 SetPluginManager**：
	// 保持默认部署零行为变化，也让测试里自行注入的管理器不被覆盖。
	hostMgr, pluginN, pluginErr := pluginhost.InitPluginHost(cfg, s.metrics)
	if pluginErr != nil {
		if cfg.Production {
			return nil, fmt.Errorf("插件宿主初始化失败（生产模式 fail-fast）: %w", pluginErr)
		}
		logx.Warn(context.Background(), "插件宿主初始化失败，非生产模式按未启用继续", "err", pluginErr)
	}
	if pluginN > 0 {
		SetPluginManager(hostMgr)
		s.metrics.SetPluginRemotePlugins(pluginN)
		logx.Info(context.Background(), "插件宿主已启用", "plugins", pluginN, "manifest", cfg.PluginManifest)
	}
	// G1 鉴权修复：给 CMDB/部署/日志/编排子包 handler 注入统一鉴权回调
	// （requireTenantContext + requireProd RBAC 权限闸），堵住全域匿名可达漏洞。
	// 回调内按请求方法映射权限点（各包 RegisterRoutes 已按 read/write 语义包装）。
	s.cmdbHandler.Authorize = s.subsystemAuthorize
	s.logHandler.Authorize = s.subsystemAuthorize
	s.deployHandler.Authorize = s.subsystemAuthorize
	s.orchHandler.Authorize = s.subsystemAuthorize
	// 同款 G1 缺口：k8s 生命周期 9 条路由（含 etcd-restore / node-scale 这类真副作用动作）
	// 此前无任何鉴权闸，匿名即可触发；本文件只做接线，升级/回滚/轮换的占位语义另行裁决。
	if s.k8sLifecycleHandler != nil { // 防御：构造恒非空，此守卫与路由注册处对齐
		s.k8sLifecycleHandler.Authorize = s.subsystemAuthorize
		// P0 修复：此前生产从未装配 SSH 凭证与真实集群信息源 ⇒ execSSH 硬编码空凭证
		// 必报 no auth method provided、预检恒报 cluster info source not configured。
		// 现在：默认凭证取 --k8s-ssh-*，ClusterInfo 从已注册 K8sCluster 的 kubeconfig/server
		// 推导控制面节点 host（NodeSpec 自带凭证优先于默认值）。
		s.k8sLifecycleHandler.SetSSHDefaults(cfg.K8sSSHUser, cfg.K8sSSHKey, cfg.K8sSSHPassword, cfg.K8sSSHPort)
		// 运维节点清单（可选）：多 CP + worker + 逐 CP SSH 凭证；未配置或未命中集群时
		// 回落 kubeconfig/server 单 CP 推导（原行为）。配置了但文件不可读/非法 → 启动 fail-fast
		// （声明了能力就必须真的具备，不静默退化为单 CP）。
		var k8sInventory *k8slifecycle.NodeInventory
		if cfg.K8sNodeInventory != "" {
			inv, invErr := k8slifecycle.LoadNodeInventory(cfg.K8sNodeInventory)
			if invErr != nil {
				return nil, fmt.Errorf("--k8s-node-inventory: %w", invErr)
			}
			k8sInventory = inv
			logx.Info(context.Background(), "k8s 生命周期节点清单已加载",
				"path", cfg.K8sNodeInventory, "clusters", len(inv.Clusters))
		}
		s.k8sLifecycleHandler.SetClusterInfoSource(func(ctx context.Context, clusterID string) (*k8slifecycle.ClusterInfo, error) {
			if k8sInventory != nil {
				if info := k8sInventory.ClusterInfo(clusterID); info != nil {
					return info, nil
				}
			}
			c := st.GetK8sCluster(ctx, clusterID)
			if c == nil {
				return nil, fmt.Errorf("k8s cluster %q not found", clusterID)
			}
			host := k8slifecycle.HostFromKubeconfig(c.Kubeconfig, c.Server)
			if host == "" {
				return nil, fmt.Errorf("k8s cluster %q: cannot derive control-plane host from kubeconfig/server", clusterID)
			}
			return &k8slifecycle.ClusterInfo{
				ClusterID: c.ID,
				CPNodes: []k8slifecycle.NodeSpec{{
					ID:       host,
					Host:     host,
					Port:     cfg.K8sSSHPort,
					User:     cfg.K8sSSHUser,
					SSHKey:   cfg.K8sSSHKey,
					Password: cfg.K8sSSHPassword,
				}},
			}, nil
		})
		// 审计整改批次15：升级审批真实接入（替换 precheck 中的 TODO 占位）。
		// 约定：审批请求 triggerType=k8s_upgrade、target=clusterId、detail=targetVersion。
		// requestID 非空时精确校验该请求；否则在租户已批准请求中按三元组匹配。
		s.k8sLifecycleHandler.SetApprovalChecker(func(ctx context.Context, tenantID, requestID, clusterID, targetVersion string) (bool, string) {
			eng := s.approvalEngine
			if eng == nil {
				return false, "approval engine not initialized"
			}
			if requestID != "" {
				// 执行前二次校验统一走引擎：状态/租户/目标/版本一次判定，
				// 防止"审批的是 A、执行的是 B"。与 ListRequests fallback 共用同一语义。
				if err := eng.VerifyApproved(requestID, tenantID, clusterID, targetVersion); err != nil {
					return false, err.Error()
				}
				return true, requestID
			}
			for _, req := range eng.ListRequests(tenantID, "") {
				if req == nil {
					continue
				}
				if req.TriggerType == "k8s_upgrade" && req.Target == clusterID && req.Detail == targetVersion && req.Status == approval.StatusApproved {
					return true, req.ID
				}
			}
			return false, fmt.Sprintf("no approved approval request for k8s_upgrade %q -> %q (submit via /api/v1/approval-requests or set force=true)", clusterID, targetVersion)
		})
	}
	// 同款 G1 缺口：AI Agent 六条路由（execute/classify/decompose/memory×2/tools）
	// 由此前完全无闸变为按 ai:read/ai:write 把关；execute 还会驱动 execute_command
	// （远程 shell）这类工具，匿名可触发等于把远程执行入口挂在公网上。
	s.agentHandler.Authorize = s.subsystemAuthorize
	// 同款 G1 缺口：AI 网关的 chat/embed/RAG/prompts 共 11 条注册（8 个 handler）。
	// 修复前匿名即可烧模型额度、往共享向量库里投文档、并增删提示词模板。
	s.aiGatewayHandler.Authorize = s.subsystemAuthorize
	// 同款 G1 缺口：知识库 8 条（sync/ingest/删文档是写共享文档库，search/docs/stats/
	// sync-configs 是读文档正文）与成本控制 8 条（预算/路由规则/报表）。
	// cost 族还有第二层：tenantId 此前由查询串与请求体自报，未启用鉴权时才沿用（见
	// cost.scopedTenant）——否则任何拿到 cost:read 的人改个参数就能读别家预算、替别家改额度。
	s.knowledgeHandler.Authorize = s.subsystemAuthorize
	s.costHandler.Authorize = s.subsystemAuthorize
	// aiops 六条此前**完全匿名**：包内早就备好了 SetAuthorize，但全仓没有任何调用点
	// （grep 'SetAuthorize' 只命中定义处），authz==nil 时 authorize() 原样放行。
	// 其中 POST /aiops/execute 会把修复方案直接下发成 agent 任务，等于公网远程执行入口。
	// 权限点 aiops:read/aiops:write 同批进目录，否则接了线就变成对全部角色恒 403。
	s.aiopsHandler.SetAuthorize(s.subsystemAuthorize)
	// 告警通道密钥外置：根据 cfg.SecretProvider 构造 SecretProvider 并注入到 alertNotifier。
	// cfg.SecretProvider 为空时 FromConfig 返回 (nil, nil)，不启用密钥外置（向后兼容）。
	// 构造失败时：生产模式 fail-fast（避免运行期渠道鉴权失败），非生产模式打 Warning 继续。
	secretProvider, spErr := secrets.FromConfig(cfg)
	if spErr != nil {
		if cfg.Production {
			return nil, fmt.Errorf("密钥提供者初始化失败: %w", spErr)
		}
		logx.Warn(context.Background(), "密钥提供者初始化失败，非生产模式继续（告警通道密钥引用将无法解析）", "err", spErr)
	}
	if secretProvider != nil {
		s.secretProvider = secretProvider
		// 重建 alertNotifier 注入 SecretProvider（走 newAlertNotifier 同一入口，
		// 文件渠道随之保留——此前这里是裸 NewNotifier，重建即丢渠道）。
		s.alertNotifier = newAlertNotifier(cfg, secretProvider)
		logx.Info(context.Background(), "告警通道密钥外置已启用", "provider", secretProvider.Name())
	}
	if cfg.Demo {
		// 安全提示（与 JWT 未配置 WARN 同层级）：demo 模式有两处放宽，务必仅本地演示使用。
		// ① 鉴权放行：无任何身份头的请求自动通过（auth.go demo 宽松路径），租户填充 default/demo；
		// ② 弱口令保留：跳过默认 admin 口令随机轮换（下方 !cfg.Demo 分支），admin/admin123 持续可登。
		logx.Warn(context.Background(),
			"警告：demo 模式已启用——无身份请求自动放行且 admin 使用默认弱口令 admin123（口令轮换已跳过），"+
				"任何可达该端口的人都有完整管理员权限；仅限本机演示，切勿暴露到网络或用于生产")
		// 演示模式：主动播种 demo 拓扑，让 6 大模块在无真实 agent 时也能完整演示。
		if ms, ok := st.(*store.MemoryStore); ok {
			ms.SeedDemoTopology()
		}
		// 预置一条示例部署（created），用户点开「部署中心」即可一键「执行」看 fan-out。
		if _, err := s.deployHandler.Store().Create(context.Background(), &deploy.DeployTask{
			Name:      "deploy-nginx-demo",
			Type:      deploy.TypeScript,
			RepoURL:   "https://git.example.com/ops/nginx.git",
			TargetIDs: "dev-demo-01, dev-demo-02",
			TenantID:  "default",
			CreatedBy: "demo",
		}); err != nil {
			logx.Warn(context.Background(), "demo 部署播种失败", err)
		}
	}
	// 控制面联邦：cfg.FederationPeers 非空时构造 FederationManager，启用联邦 API。
	// nil 时路由层跳过 /api/v1/federation/* 注册（向后兼容，不影响未启用联邦的部署）。
	// 硬化：经 FromConfig 装配 per-peer 密钥与本地 peer 身份（出站签名优先用目标 peer 的
	// Secrets[0] 并写 X-Federation-Peer-ID，全局 FederationSecret 仅作兜底）；
	// 出站 mTLS 配置可空（nil 表示明文联邦）。
	fedClientTLS, err := tlsutil.HTTPClientTLSConfig(cfg.FederationTLSCert, cfg.FederationTLSKey, cfg.FederationCA)
	if err != nil {
		return nil, fmt.Errorf("联邦客户端 TLS 配置失败: %w", err)
	}
	s.fed, err = NewFederationManagerFromConfig(cfg, st, fedClientTLS)
	if err != nil {
		return nil, fmt.Errorf("联邦管理器初始化失败: %w", err)
	}
	// 用户中心 JWT 密钥：优先用 config.JWTSecret，空则随机生成 32 字节（重启后旧 token 失效）。
	if cfg.JWTSecret != "" {
		s.jwtSecret = []byte(cfg.JWTSecret)
	} else {
		logx.Warn(context.Background(), "警告：未配置 --jwt-secret，使用随机密钥：重启后所有会话失效；多副本部署会互踢；生产环境请配置 OPSMESH_JWT_SECRET", nil)
		s.jwtSecret = make([]byte, 32)
		if _, err := cryptoRand.Read(s.jwtSecret); err != nil {
			return nil, fmt.Errorf("JWT 密钥随机生成失败: %w", err)
		}
	}
	// kubeconfig 加密密钥：base64 解码 config.EncryptionKey 为 32 字节 AES-256 密钥。
	// 空=未配置（非生产模式，Validate 已保证生产非空），加解密退化为明文透传保持 demo 兼容。
	if cfg.EncryptionKey != "" {
		key, decErr := base64.StdEncoding.DecodeString(cfg.EncryptionKey)
		if decErr != nil {
			return nil, fmt.Errorf("--encryption-key base64 解码失败: %w", decErr)
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("--encryption-key 解码后须为 32 字节（AES-256），实际 %d 字节", len(key))
		}
		s.encryptionKey = key
	} else if !cfg.Production {
		logx.Warn(context.Background(), "未配置 --encryption-key，kubeconfig 将明文存储（仅开发/demo 适用，生产必须配置）", nil)
	}
	// 会话状态存储：根据 --session-store 选择 Redis 或进程内实现。
	// 多副本 HA 须配置 redis://，否则登出/限流/改密令牌不跨副本共享。
	ss, ssErr := factory.SelectSessionStore(cfg)
	if ssErr != nil {
		// Redis 初始化失败：生产模式 fail-fast，非生产回退进程内（保持本地体验兼容）。
		if cfg.Production {
			return nil, fmt.Errorf("会话状态后端初始化失败: %w", ssErr)
		}
		logx.Warn(context.Background(), "会话状态后端初始化失败，非生产模式回退进程内", "err", ssErr)
		ss = store.NewInProcessSessionStore()
	}
	s.sessionStore = ss
	// DeviceFP deadline：从 config 初始化，consumeRefreshToken 据此强制 DeviceFP 非空。
	s.deviceFPDeadline = cfg.DeviceFPDeadline
	// 登录/注册防爆破 + 限流守卫。
	// 失败计数 + 账号锁定经 SessionStore 共享；IP 令牌桶限流保留进程内。
	s.loginGuard = newLoginGuard(ss)
	// 启动守卫回收，防止 ips map 在长运行中无界增长（内存泄漏）。
	s.loginGuard.StartSweep(10 * time.Minute)
	// 切流（TD-60 方案 C）：装载名册。配置非法（来源歧义/文件不可读/含保留账号）即 fail-fast——
	// 静默当空名册会让已迁移用户回落到本地而登录失败，是用户可见事故。
	cutoverRouter, cutErr := initCutoverRouter()
	if cutErr != nil {
		return nil, fmt.Errorf("切流名册装载失败: %w", cutErr)
	}
	s.cutoverRouter = cutoverRouter
	s.selfCheckCutoverRoster()
	// startRefreshSweep 移至 Start() 中调用（需要 ctx 以支持优雅退出，避免 goroutine 泄漏）。
	// Phase 3 K8s 多集群连接管理器：构造空管理器，用户创建集群时 AddCluster。
	s.clusterMgr = k8s.NewClusterManager()
	// 重启恢复连接：控制面重启后 ClusterManager 为空，按库内集群配置重建连接。
	// AddCluster 仅解析 kubeconfig 构造 Clientset，不发起网络请求，启动轻量；
	// 连通性由用户「测试连接」或资源 API 按需刷新，恢复失败仅告警不阻断启动。
	// ：store 中 kubeconfig 为加密存储，恢复连接前需解密为明文传给 AddCluster。
	for _, kc := range st.ListK8sClusters(context.Background(), "") {
		plain, migrate, decErr := s.decryptKubeconfigForLoad(kc.Kubeconfig)
		if decErr != nil {
			logx.Warn(context.Background(), "K8s 集群重启恢复连接解密 kubeconfig 失败", decErr, "clusterID", kc.ID)
			continue
		}
		if migrate {
			// 机会式迁移（TD-88 前置，规格 §4.2）：无前缀的**旧密文**解出来后立即用新格式
			// （enc:v1:）重写回库，存量随进程启动逐条收敛。SaveK8sCluster 是按 ID 幂等 upsert，
			// 失败只告警、不影响本次恢复（下次启动重试）。
			if enc, encErr := s.encryptKubeconfig(plain); encErr == nil && enc != kc.Kubeconfig {
				kc.Kubeconfig = enc
				if saveErr := st.SaveK8sCluster(context.Background(), kc); saveErr != nil {
					logx.Warn(context.Background(), "K8s kubeconfig 机会式迁移回写失败（下次启动重试）", saveErr, "clusterID", kc.ID)
				} else {
					logx.Info(context.Background(), "K8s kubeconfig 已迁移为带前缀格式", "clusterID", kc.ID)
				}
			}
		}
		if err := s.clusterMgr.AddCluster(kc.ID, plain); err != nil {
			logx.Warn(context.Background(), "K8s 集群重启恢复连接失败", err, "clusterID", kc.ID)
		}
	}
	// TD-88：启动扫描 secrets 表的明文存量并告警（方向=只存引用；新写入已在 store 契约层拒绝明文）。
	warnPlaintextSecrets(context.Background(), st)
	// TD-88 全链路 + TD-92 第二批：notify-channels 表自本批起真正参与自动外发，
	// 启动期扫一遍明文存量（写入期那一环在 createNotifyChannel/updateNotifyChannel）。
	warnPlaintextNotifyChannels(context.Background(), st)
	// 启动时将预置 OS/中间件模板幂等写入 store（按 ID 去重，已存在不覆盖）。
	// 使模板支持在线 CRUD；store 为空时 API 回退到内存常量（向后兼容）。
	s.seedPresetOSTemplates()
	s.seedPresetMiddlewareTemplates()
	// 首启凭据加固：非 demo 模式下清除随源码公开的预置弱口令（admin 替换并按
	// --admin-password/--admin-password-file 交付，operator/viewer 替换为随机不可知口令）。
	// demo 模式默认保留 admin123 以维持本地一键体验（上方已打印强告警）；但运维若显式
	// 提供了口令或口令文件，就必须生效——否则 --admin-password 被静默忽略，实验/演练
	// 环境无法在不使用公开弱口令的前提下启动 demo 数据。
	// 生产模式缺少口令交付通道时在此 fail-fast：管理员被静默锁死比启动失败更糟。
	if shouldEnforceInitialCredentials(cfg) {
		if err := credentials.EnforceInitialCredentials(cfg, st); err != nil {
			return nil, err
		}
	}
	// OTel 链路追踪初始化：endpoint 为空且 stdout=false 时 no-op（零开销）。
	// 服务名默认 "opsmesh-controlplane"（未配置时由 otelx 回退 "opsmesh"）。
	// 启用后控制面 HTTP + gRPC 自动埋点，trace_id 贯穿 agent→控制面→store。
	otelShutdown, otelErr := otelx.Init(otelx.Config{
		Endpoint:    cfg.OTELEndpoint,
		ServiceName: factory.FirstNonEmpty(cfg.OTELServiceName, "opsmesh-controlplane"),
		Stdout:      cfg.OTELStdout,
	})
	if otelErr != nil {
		return nil, fmt.Errorf("OTel 初始化失败: %w", otelErr)
	}
	s.otelShutdown = otelShutdown
	if cfg.OTELEndpoint != "" || cfg.OTELStdout {
		logx.Info(context.Background(), "OTel 链路追踪已启用", "endpoint", cfg.OTELEndpoint, "stdout", cfg.OTELStdout, "service", cfg.OTELServiceName)
	}
	// API 限流器：CBRateLimitPerSec>0 时启用，按 IP 令牌桶限流。
	// 超过阈值返回 429 Too Many Requests。禁用时 rateLimiter=nil，中间件透传。
	if cfg.CBRateLimitPerSec > 0 {
		s.rateLimiter = newRateLimiter(cfg.CBRateLimitPerSec, 10*time.Minute)
		logx.Info(context.Background(), "API 限流已启用", "ratePerSec", cfg.CBRateLimitPerSec)
	}
	// ADR-2026-11-15 §ADR-1：可信反代 CIDR 校验 + 租户级限流。
	// --trust-proxy=true 但未给可信 CIDR ⇒ 拒绝启动（配置错误显式失败，不静默信任 XFF）。
	if cfg.TrustProxy && len(cfg.TrustedProxies) == 0 {
		return nil, fmt.Errorf("--trust-proxy=true requires --trusted-proxies (CIDR list, e.g. 10.0.0.0/8)")
	}
	if len(cfg.TrustedProxies) > 0 {
		nets, perr := parseTrustedProxies(cfg.TrustedProxies)
		if perr != nil {
			return nil, fmt.Errorf("invalid --trusted-proxies: %w", perr)
		}
		s.trustedProxyNets = nets
	}
	if cfg.TenantRateLimit > 0 {
		s.tenantRateLimiter = newRateLimiter(cfg.TenantRateLimit, 10*time.Minute)
		logx.Info(context.Background(), "租户级限流已启用", "ratePerSec", cfg.TenantRateLimit)
	}
	// ADR-2026-11-15 §ADR-2：SSE 跨副本扇出（Redis Pub/Sub）。
	// 未配置 Redis ⇒ 单实例本地广播（启动 WARN 一次）；Ping 失败同样降级，不阻断启动。
	if cfg.RedisAddr != "" {
		c := newSSERedisClient(cfg.RedisAddr, cfg.RedisPassword)
		pingCtx, pcancel := context.WithTimeout(context.Background(), 2*time.Second)
		pingErr := c.Ping(pingCtx).Err()
		pcancel()
		if pingErr != nil {
			logx.Warn(context.Background(), "SSE Redis 不可用，跨副本扇出降级为单实例", "err", pingErr)
			_ = c.Close()
		} else {
			s.ssePub = c
			logx.Info(context.Background(), "SSE 跨副本扇出已启用（Redis Pub/Sub）")
		}
	} else {
		logx.Warn(context.Background(), "SSE 仅单实例（未配置 --redis-addr），多副本下事件不跨实例")
	}
	// M3 集成：Helm 应用商店（RepoManager + ReleaseManager）。
	// kubeconfig 留空，helm CLI 使用 KUBECONFIG 环境变量或 ~/.kube/config 默认路径；
	// helm 二进制不存在时构造仍成功，API 调用时返回 503 友好错误（不阻断启动）。
	s.helmRepo = helm.NewRepoManager(nil)
	s.helmRelease = helm.NewReleaseManager("")
	// 启动时从 helm CLI 已配置的仓库同步到内存索引（helm repo list）。
	// helm 未安装/无仓库时返回错误，仅打 Warning 不阻断启动。
	if err := s.helmRepo.LoadFromHelm(); err != nil {
		logx.Warn(context.Background(), "Helm 仓库加载失败（helm 未安装或不可用）", "err", err)
	}
	// M5 集成：批量运维/灰度发布 + 定时任务管理 + 审批引擎。
	// batches 内存索引（重启后丢失，任务实例本身在 store 持久化）。
	// scheduleMgr 维护 ScheduleEntry 元数据；approvalEngine 来自 internal/approval 包。
	// 预置审批流（DefaultFlows）在引擎构造后注入，使新租户开箱可用。
	s.batches = newBatchStore()
	// Wave 4-C：Server 启动时从 TaskRecord 恢复 batch/canary 状态（store 此时已就绪）。
	// 首次运行 store 为空 ⇒ 恢复为空索引，向后兼容。
	if err := s.recoverFromTaskRecords(); err != nil {
		logx.Warn(context.Background(), "批次/灰度状态恢复跳过（索引为空）", "err", err)
	}
	s.scheduleMgr = cron.NewManager()
	s.approvalEngine = approval.New()
	for _, f := range approval.DefaultFlows {
		cp := *f
		cp.TenantID = "default" // 预置流模板实例化为 default 租户
		if err := s.approvalEngine.CreateFlow(&cp); err != nil {
			logx.Warn(context.Background(), "预置审批流注入失败", "err", err, "flowID", f.ID)
		}
	}
	// M6 集成：初始化网络拓扑缓存（空缓存，首次查询时触发探测）。
	s.networkTopologyCache = &NetworkTopologyCache{}
	// CMDB 采集自动化：构造定时采集器（interval 5 分钟，跨租户采集 tenantID=""）。
	// Start 启动 goroutine 运行 Run(ctx) 周期采集；POST /api/v1/cmdb/collect 手动触发。
	// cmdbHandler.Store() 暴露 CiStore 供 collector 直接 CRUD CI（不经过 HTTP 路由层）。
	s.cmdbCollector = NewCMDBCollector(st, s.cmdbHandler.Store(), 5*time.Minute, "")
	// CMDB 变更审批：构造审批管理器，CI 创建/修改/删除走审批流。
	// 路由 /api/v1/cmdb/changes/*；审批通过后调用 cmdbHandler.Store() 执行实际 CRUD。
	s.cmdbApprovalMgr = NewCMDBApprovalManager(st, s.cmdbHandler.Store())
	// 集成：告警抑制器（--inhibit-rules-file 非空时加载规则构造 AlertInhibitor）。
	// 加载失败时 fail-fast（启动期发现问题而非运行期诡异失败）。
	// nil=未启用告警抑制（向后兼容，--inhibit-rules-file 为空时），评估流程跳过抑制检查。
	if cfg.InhibitRulesFile != "" {
		rules, loadErr := alertengine.LoadInhibitRules(cfg.InhibitRulesFile)
		if loadErr != nil {
			return nil, fmt.Errorf("加载告警抑制规则文件失败: %w", loadErr)
		}
		s.alertInhibitor = alertengine.NewAlertInhibitor(rules)
		logx.Info(context.Background(), "告警抑制已启用", "rulesFile", cfg.InhibitRulesFile, "rulesCount", len(rules))
	}
	// 异常检测引擎：--anomaly-detection=true 时构造 AnomalyEngine。
	// 引擎构造后由 alertEngineLoop 在评估周期对设备指标调用 Evaluate，
	// 异常时产生 AnomalyAlert 并转换为 AlertEvent 进入现有告警链。
	// nil=未启用异常检测（向后兼容，--anomaly-detection=false 时），评估流程跳过异常检测。
	// 默认预置两条规则：cpu_usage 与 mem_usage 的 baseline 检测（运维可后续通过 API 增删）。
	// 注意：此段之前已按 cfg.AIOpsEnabled 构造 s.aiopsEngine（见上方 AIOps 引擎构造），
	// AI-05 挖掘状态依赖其 Enabled 开关，故放在其后初始化。
	if cfg.AIOpsEnabled {
		s.inhibitMining = newInhibitMining()
		logx.Info(context.Background(), "AI-05 候选抑制规则挖掘已启用（仅产出候选，不自动生效）")
	}
	if cfg.AnomalyDetection {
		s.anomalyEngine = alertengine.NewAnomalyEngine()
		// 预置默认异常检测规则：cpu_usage 与 mem_usage 的 baseline 检测。
		// WindowSize/Threshold 来自 config，使运维可通过 flag 调参。
		s.anomalyEngine.AddRule(&alertengine.AnomalyRule{
			ID:         "anomaly-cpu-usage-default",
			MetricName: "cpu_usage",
			DeviceID:   "", // 所有设备
			Detector:   "baseline",
			WindowSize: cfg.AnomalyWindowSize,
			Threshold:  cfg.AnomalyThreshold,
			Severity:   "warning",
			TenantID:   "default",
		})
		s.anomalyEngine.AddRule(&alertengine.AnomalyRule{
			ID:         "anomaly-mem-usage-default",
			MetricName: "mem_usage",
			DeviceID:   "",
			Detector:   "baseline",
			WindowSize: cfg.AnomalyWindowSize,
			Threshold:  cfg.AnomalyThreshold,
			Severity:   "warning",
			TenantID:   "default",
		})
		logx.Info(context.Background(), "异常检测已启用",
			"windowSize", cfg.AnomalyWindowSize, "threshold", cfg.AnomalyThreshold)
	}
	// 多租户资源配额：构造 QuotaManager。
	// 始终构造（即使 cfg.QuotaEnabled=false），使 API /api/v1/quotas 可查询用量；
	// enabled 标志由 cfg.QuotaEnabled 控制，false 时 Check 方法直接放行（向后兼容）。
	// 默认配额来自 cfg.QuotaMaxDevices/QuotaMaxTasks/QuotaMaxAlerts（0=不限）。
	s.quotaMgr = NewQuotaManager(st, cfg.QuotaEnabled, &store.QuotaConfig{
		MaxDevices: cfg.QuotaMaxDevices,
		MaxTasks:   cfg.QuotaMaxTasks,
		MaxAlerts:  cfg.QuotaMaxAlerts,
	})
	if cfg.QuotaEnabled {
		logx.Info(context.Background(), "多租户资源配额已启用",
			"defaultMaxDevices", cfg.QuotaMaxDevices,
			"defaultMaxTasks", cfg.QuotaMaxTasks,
			"defaultMaxAlerts", cfg.QuotaMaxAlerts)
	}
	// 注入自动化执行器（真实执行：创建任务/发送通知/扩缩容/重启/隔离）。
	automationEngine.SetExecutor(&automationExecutor{
		store:    st,
		notifier: s.alertNotifier,
		bus:      bus,
	})

	// TD-60 任务域切流：task-svc 的三个 gRPC 客户端延迟到 Start() 里初始化。
	//
	// 修 issue #121：此前在 NewServer 阶段就 grpc.Dial(task-svc)，而控制面自己的 gRPC
	// server 要到 Start() 才 net.Listen/Serve。demo/单副本默认的 task-svc 地址就是本机
	// 9090（与控制面同端口、且只提供 Registration service）⇒ 必然 5s 超时回退存根，
	// 且 agent 注册也因 gRPC server 尚未监听而重试多次。
	//
	// 现在 NewServer 先装存根（保证客户端非 nil、NewServer 后即可用），真正的连接
	// 由 initTaskClients() 在 Start() 的 gRPC Serve 之后完成——消除"客户端早于 server"的
	// 顺序竞态。生产环境（独立 task-svc 已起）连接正常，行为不变。
	s.electorClient = NewStubLeaderElectorClient(true)
	s.taskServiceClient = NewStubTaskServiceClient()
	s.resultServiceClient = NewStubResultServiceClient()

	if s.leveeClient != nil && s.metrics != nil {
		s.leveeClient.SetExpiryObserver(s.metrics.SetLEVEEClientCertExpiry)
	}
	if s.leveeClient != nil {
		// Started here rather than in the lifecycle loop so the rotation
		// machinery is owned by the client construction path; <=0 is a no-op.
		s.leveeClient.StartTLSReload(context.Background(),
			time.Duration(s.cfg.AIOpsLEVEETLSReloadInterval)*time.Second)
	}

	return s, nil
}

// initTaskClients 在 Start() 的 gRPC server 就绪后调用，把 NewServer 阶段预装的存根
// 升级为真实 task-svc gRPC 客户端（issue #121）。
//
// 每个客户端独立做有限重试 + 退避：task-svc 可能与控制面同时启动、稍晚才就绪；
// 一次 5s 超时就永久回退存根会让任务功能在整个进程生命周期内不可用。
// 重试全部失败仍回退存根（单副本/开发模式的正常降级），但不再是启动期顺序竞态的牺牲品。
//
// 注意：本方法只在 Start() 中调用一次；过早调用（NewServer 阶段）会因控制面 gRPC
// server 尚未监听而误判——这正是本方法被延后的原因。
func (s *Server) initTaskClients() {
	target := s.cfg.TaskSvcGRPCAddr
	if target == "" {
		logx.Info(context.Background(), "Task 客户端使用存根实现（task-svc 地址未配置）")
		return
	}
	// 单副本/demo 默认地址与控制面 gRPC 端口相同：此时对侧不提供 task-svc 服务，
	// 连接会得到 Unimplemented。仍尝试一次以覆盖"用户确实在同端口起了 task-svc"的情况，
	// 失败即保留存根，避免多轮无意义重试拖慢启动。
	attempts := 2
	backoff := 200 * time.Millisecond

	{
		var lastErr error
		for i := 0; i < attempts; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			client, err := NewGRPCLeaderElectorClient(ctx, target)
			cancel()
			if err == nil {
				s.electorClient = client
				logx.Info(context.Background(), "Task leader 客户端初始化成功", "target", target)
				lastErr = nil
				break
			}
			lastErr = err
			if i+1 < attempts {
				time.Sleep(backoff)
			}
		}
		if lastErr != nil {
			logx.Warn(context.Background(), "Task leader 客户端初始化失败，保留存根", "err", lastErr)
		}
	}
	{
		var lastErr error
		for i := 0; i < attempts; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			client, err := NewGRPCTaskServiceClient(ctx, target)
			cancel()
			if err == nil {
				s.taskServiceClient = client
				logx.Info(context.Background(), "Task service 客户端初始化成功", "target", target)
				lastErr = nil
				break
			}
			lastErr = err
			if i+1 < attempts {
				time.Sleep(backoff)
			}
		}
		if lastErr != nil {
			logx.Warn(context.Background(), "Task service 客户端初始化失败，保留存根", "err", lastErr)
		}
	}
	{
		var lastErr error
		for i := 0; i < attempts; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			client, err := NewGRPCResultServiceClient(ctx, target)
			cancel()
			if err == nil {
				s.resultServiceClient = client
				logx.Info(context.Background(), "Result service 客户端初始化成功", "target", target)
				lastErr = nil
				break
			}
			lastErr = err
			if i+1 < attempts {
				time.Sleep(backoff)
			}
		}
		if lastErr != nil {
			logx.Warn(context.Background(), "Result service 客户端初始化失败，保留存根", "err", lastErr)
		}
	}
}

// firstNonEmpty 返回第一个非空字符串，全空返回空串。用于服务名默认值回退。
// e 为 nil 时直接返回（与 store.Audit 一致的容错）。
func (s *Server) audit(ctx context.Context, e *proto.AuditEvent) {
	if e == nil {
		return
	}
	if e.TraceID == "" {
		e.TraceID = otelx.TraceIDFromContext(ctx)
	}
	s.store.Audit(ctx, e)
}
