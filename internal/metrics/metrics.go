// Package metrics 提供零依赖的可观测指标（计数器/直方图/仪表盘），
// 以 Prometheus 文本格式暴露于控制面 metrics 端口。
// 刻意不引入 prometheus 客户端，避免 go.sum 负担（沙箱无 Go，默认构建须干净）。
//
// 扩充：
//   - HTTP 请求延迟直方图（opsmesh_http_request_duration_seconds_bucket/sum/count）
//   - HTTP 请求计数器（opsmesh_http_requests_total）
//   - Go runtime 指标（go_goroutines / go_memstats_* / go_gc_duration_seconds / process_start_time_seconds）
//
// 所有新增指标沿用零依赖手写风格，桶边界与 prometheus.DefBuckets 一致，
// runtime 指标在 Render 时实时采集 runtime.MemStats，无需外部 collector 注册。
package metrics

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// defBuckets 与 prometheus.DefBuckets 一致（秒）。
// 用于 HTTP 请求延迟直方图桶边界。
var defBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// processStartTime 进程启动时间（Unix 秒），用于 process_start_time_seconds 指标。
// 包初始化时采集一次，等价于 prometheus process collector 的 start_time。
var processStartTime = float64(time.Now().UnixNano()) / 1e9

// maxHTTPSeries HTTP 指标时序基数硬上限（P1-5 基数熔断）。
// 未鉴权/半开放入口上的任意 URL 都会成为一个 (method,path,status) 时序；无上限意味着
// 扫描器遍历随机路径即可让 httpReqs/httpHist 无限增长直至 OOM（内存耗尽型 DoS）。
// 达到上限后新路径折叠到 path=":other"，方法折叠到标准方法集合，见 httpSeriesKey。
const maxHTTPSeries = 2000

// otherPathLabel 基数超限后的折叠路径标签值。
// 命名与 Prometheus 生态惯例一致（如 nginx-ingress 的 path=":other"），
// 便于告警区分"真实路径"与"被折叠的长尾"。
const otherPathLabel = ":other"

// httpHistStats 单个 (method,path,status) 维度的直方图统计。
// bucketCounts[i] 表示落在 (defBuckets[i-1], defBuckets[i]] 区间内的观测数；
// bucketCounts[len(defBuckets)] 为 +Inf 桶（> 最大有限桶上界）。
// 渲染时按 Prometheus 累积桶语义输出（bucket{le=bi} = sum(counts[0..i])）。
type httpHistStats struct {
	bucketCounts []uint64 // len == len(defBuckets)+1，末位为 +Inf 桶
	sum          float64
	count        uint64
}

// M 是线程安全的指标注册表。
type M struct {
	mu     sync.Mutex
	agents int64
	tasks  map[string]int64 // status -> count
	depth  int64            // 待执行队列深度（pending 任务数）
	durN   int64
	durSum float64
	durMax float64

	// 应用级仪表值（快照 gauge，见 app_gauges.go）。8080 与 9091 共用同一渲染器，
	// 因此这些值只需一份来源——把"两个端口指标集合不同"从根上消掉。
	devices        int64
	devicesOnline  int64
	devicesOffline int64
	alertsActive   int64
	ticketsOpen    int64
	// leveeClientCertExpiry 是 OpsMesh→LEVEE 客户端证书的 NotAfter（Unix 秒）；
	// 0=未配置 mTLS。作为 gauge 暴露，供证书到期告警直接使用。
	leveeClientCertExpiry int64
	// TD-66 P3：API 网关路由级时序（每实例一份——包级 map 会让不同 M 实例/测试
	// 互相污染，间隔期断言读到别人的计数）。
	gatewayReqs    map[string]int64          // "route|tenant|status" -> count
	gatewayLat     map[string]float64        // "route|tenant" -> 最近一次延迟毫秒
	gatewayLatHist map[string]*httpHistStats // "route|tenant" -> 延迟直方图（秒，桶边界同 defBuckets）
	gatewayCircuit map[string]string         // "route|tenant" -> 熔断器最近状态（closed/open/half-open）

	// storeFailures 自进程启动以来被存储层吞掉的错误累计数（见 internal/store/failures.go）。
	// 它是"静默数据丢失"从不可见变为可告警的关键序列：counter 单调递增，
	// 配 rate() > 0 即可在数据库开始拒绝写入时立刻报警，而不必等业务方反馈数据丢了。
	storeFailures uint64

	// HTTP 指标。
	// httpReqs: (method|path|status) -> count；httpHist: 同 key -> 直方图统计。
	// key 形如 "GET|/api/v1/devices|200"，避免高基数（路径已归一化）。
	httpReqs map[string]uint64
	httpHist map[string]*httpHistStats

	// httpSeries 已分配的时序键集合（基数计量与上限判定），
	// httpSeriesDropped 因基数超限被折叠到 :other 的请求数。
	httpSeries        map[string]struct{}
	httpSeriesDropped uint64

	// 审计链自检状态（P1-3）：由 leader 周期校验后写入。
	// auditChainOK 1=链完整 / 0=不一致或不可校验；auditChainUnsupported 1=后端不提供链式校验
	// （内存态 / 老库未应用迁移 019），用于区分「校验失败」与「无法校验」。
	auditChainOK          int64
	auditChainUnsupported int64
	auditChainCheckedRows int64
	auditChainChecks      int64

	// agent 验签指标（P1-2）：sigVerifs 键为 "alg|result"，sigKeySrc 键为密钥来源。
	// 与 httpSeries 不同，这里的标签取值是**固定小集合**（见 sanitizeSigAlg/Result/KeySource），
	// 且 agentID 绝不出现在标签里——算法声明由 agent 自选，入标签等于把基数控制权交给对方。
	sigVerifs map[string]uint64
	sigKeySrc map[string]uint64

	// 插件扩展点调用指标（TD-62）：pluginHooks 键为 "hook|outcome"，两侧标签都是固定集合
	// （见 plugin.go）；pluginRemoteCount 为当前注册的独立进程插件数。
	pluginRemoteCount int64
	pluginHooks       map[string]uint64

	// ABAC 影子模式决策计数（批次50）：键为 "decision|method"，标签均为固定小集合
	// （见 abac_shadow.go）。只在 --abac-shadow 开启时增长。
	abacShadow map[string]uint64

	// ABAC 定向强制决策计数（批次53）：键为 "decision|method"，标签均为固定小集合
	// （见 abac_enforce.go）。只在白名单命中时增长。
	abacEnforce map[string]uint64

	// leader 判据与受其门控的循环可见性（2026-11-23 审计发现）：
	// TD-60 后控制面本地 leader_lease 不再续租，SQL 模式下 store.IsLeader() 恒 false，
	// 而多数后台循环仍以它为门控——静默失效。这两个序列让「谁是 leader」与
	// 「每个循环本轮到底跑了没有」在 /metrics 上可见（见 leader_metrics.go）。
	leaderStatus     int64             // -1=未知；0=follower；1=leader
	leaderGatedLoops map[string]uint64 // "loop|result" -> count

	// 生命周期事件指标（2026-11-23 审计「指标名清单缺口」，见 lifecycle_metrics.go）：
	// 续租失败、租约回收、定时派生累计数与死信任务数快照。
	leaderLeaseFailures uint64
	taskReclaimed       uint64
	scheduleDerived     uint64
	deadLetterSize      int64
}

// 验签指标的固定标签取值。渲染时按这些取值全量输出（计数为 0 也输出），
// 使仪表盘与告警无需处理「时序缺失」与「计数为 0」两种语义（absent() 陷阱）。
var (
	sigAlgValues    = []string{"v1", "v2", "none", "unknown"}
	sigResultValues = []string{"ok", "rejected"}
	sigKeySources   = []string{"per_agent", "fleet"}
)

// New 构造空指标注册表。
func New() *M {
	return &M{
		tasks:            make(map[string]int64),
		httpReqs:         make(map[string]uint64),
		httpHist:         make(map[string]*httpHistStats),
		httpSeries:       make(map[string]struct{}),
		sigVerifs:        make(map[string]uint64),
		sigKeySrc:        make(map[string]uint64),
		pluginHooks:      make(map[string]uint64),
		abacShadow:       make(map[string]uint64),
		abacEnforce:      make(map[string]uint64),
		leaderGatedLoops: make(map[string]uint64),
		leaderStatus:     leaderStatusUnknown,
		gatewayReqs:      make(map[string]int64),
		gatewayLat:       make(map[string]float64),
		gatewayLatHist:   make(map[string]*httpHistStats),
		gatewayCircuit:   make(map[string]string),
	}
}

// SetAgents 设置 agent 总数（仪表盘指标）。
func (m *M) SetAgents(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.agents = int64(n)
}

// IncTask 累加某状态任务数（done/failed/...）。
func (m *M) IncTask(status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tasks[status]++
}

// SetQueueDepth 设置待执行队列深度（pending 任务数）。
func (m *M) SetQueueDepth(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.depth = int64(n)
}

// ObserveDuration 记录一次任务执行耗时（秒），更新概要（计数/总和/最大）。
func (m *M) ObserveDuration(seconds float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.durN++
	m.durSum += seconds
	if seconds > m.durMax {
		m.durMax = seconds
	}
}

// SetAuditChainStatus 记录一次审计链自检结果（P1-3）。
// ok=链完好；checked=本次校验行数；supported=false 表示该后端不提供链式校验。
// 告警建议：opsmesh_audit_chain_ok == 0 且 opsmesh_audit_chain_supported == 1 → 有篡改迹象。
func (m *M) SetAuditChainStatus(ok bool, checked int, supported bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.auditChainChecks++
	m.auditChainCheckedRows = int64(checked)
	if supported {
		m.auditChainUnsupported = 0
	} else {
		m.auditChainUnsupported = 1
	}
	if ok && supported {
		m.auditChainOK = 1
	} else {
		m.auditChainOK = 0
	}
}

// IncAgentSignature 记录一次 agent gRPC 验签结果（P1-2）。
// alg：v1 / v2（v2 覆盖载荷）/ none（未携带签名或时间戳）/ unknown（算法声明不在支持集）；
// result：ok / rejected。标签取值经收敛，未知输入归入 unknown，agentID 不入标签。
// 告警建议：{result="rejected"} 持续增长 = agent 配置错误或伪造尝试；
// {alg="v1",result="ok"} 长期增长 = 仍有 agent 未升级到覆盖载荷的 v2（滚动升级未收尾）。
func (m *M) IncAgentSignature(alg, result string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sigVerifs == nil {
		m.sigVerifs = make(map[string]uint64)
	}
	m.sigVerifs[sanitizeSigAlg(alg)+"|"+sanitizeSigResult(result)]++
}

// IncAgentSignatureKeySource 记录一次验签**通过**所用密钥的来源（P1-2）。
// source：per_agent（该 agent 独立密钥）/ fleet（全舰队预共享兜底）；未知值归入 fleet
// （兜底是弱路径，宁可把异常计入弱路径也不要凭空造标签值）。
func (m *M) IncAgentSignatureKeySource(source string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sigKeySrc == nil {
		m.sigKeySrc = make(map[string]uint64)
	}
	m.sigKeySrc[sanitizeSigKeySource(source)]++
}

// sanitizeSigAlg 把算法标签收敛到固定集合（v1/v2/none/unknown）。
func sanitizeSigAlg(alg string) string {
	for _, v := range sigAlgValues {
		if alg == v {
			return v
		}
	}
	return "unknown"
}

// sanitizeSigResult 把结果标签收敛到固定集合（ok/rejected）。
func sanitizeSigResult(result string) string {
	for _, v := range sigResultValues {
		if result == v {
			return v
		}
	}
	return "rejected"
}

// sanitizeSigKeySource 把密钥来源标签收敛到固定集合（per_agent/fleet）。
func sanitizeSigKeySource(source string) string {
	for _, v := range sigKeySources {
		if source == v {
			return v
		}
	}
	return "fleet"
}

// httpKey 构造 HTTP 指标维度键（method|path|status）。
func httpKey(method, path, status string) string {
	return method + "|" + path + "|" + status
}

// httpSeriesKey 解析/分配 HTTP 指标时序键，带硬基数上限（P1-5）。
// 调用方须持有 m.mu。
//
// 语义：
//   - 已登记的键直接复用（既有真实路径不会因超限而丢失计数连续性）；
//   - 未达上限：登记真实键；
//   - 已达上限：折叠为 (标准方法|:other|status)，累加 httpSeriesDropped。
//
// 折叠键空间有界：方法经 collapseHTTPMethod 收敛到 7 个标准方法 + :other，
// 状态码由控制面自身产生（有限集），故折叠本身不会重新引入无界增长。
func (m *M) httpSeriesKey(method, path, status string) string {
	k := httpKey(method, path, status)
	if _, ok := m.httpSeries[k]; ok {
		return k
	}
	if len(m.httpSeries) < maxHTTPSeries {
		m.httpSeries[k] = struct{}{}
		return k
	}
	m.httpSeriesDropped++
	k = httpKey(collapseHTTPMethod(method), otherPathLabel, status)
	m.httpSeries[k] = struct{}{}
	return k
}

// collapseHTTPMethod 把非标准 HTTP 方法收敛为 :other，防止攻击者用任意方法文本
// （method 由请求方自选）撑大折叠键空间。
func collapseHTTPMethod(method string) string {
	switch method {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
		return method
	default:
		return ":other"
	}
}

// IncHTTPRequest 累加 HTTP 请求计数。
// method/path/status 由中间件归一化后传入（路径已替换数字 ID 为 :id）。
func (m *M) IncHTTPRequest(method, path, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.httpReqs[m.httpSeriesKey(method, path, status)]++
}

// ObserveHTTPRequestDuration 记录一次 HTTP 请求耗时（秒），更新直方图桶。
// 桶边界与 prometheus.DefBuckets 一致；耗时 > 最大桶上界落入 +Inf 桶。
func (m *M) ObserveHTTPRequestDuration(method, path, status string, seconds float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.observeHTTPLocked(m.httpSeriesKey(method, path, status), seconds)
}

// RecordHTTP 记录一次 HTTP 请求（计数器 + 延迟直方图），时序键只解析一次。
// 中间件走本方法：省一次加锁与键解析，且基数熔断的折叠计数按"请求"精确计一次
// （先 Inc 再 Observe 的写法会让同一请求在超限后重复累加折叠计数）。
func (m *M) RecordHTTP(method, path, status string, seconds float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.httpSeriesKey(method, path, status)
	m.httpReqs[k]++
	m.observeHTTPLocked(k, seconds)
}

// observeHTTPLocked 更新直方图桶（调用方须持锁）。
func (m *M) observeHTTPLocked(k string, seconds float64) {
	h, ok := m.httpHist[k]
	if !ok {
		h = &httpHistStats{bucketCounts: make([]uint64, len(defBuckets)+1)}
		m.httpHist[k] = h
	}
	// 找到第一个 bucket >= seconds，落入该桶（累积语义在 Render 时展开）。
	idx := len(defBuckets) // 默认 +Inf 桶
	for i, b := range defBuckets {
		if seconds <= b {
			idx = i
			break
		}
	}
	h.bucketCounts[idx]++
	h.sum += seconds
	h.count++
}

// Render 以 Prometheus 文本格式输出所有指标。
func (m *M) Render() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b []byte
	b = append(b, "# HELP opsmesh_agents_total 已注册 agent 数\n"...)
	b = append(b, "# TYPE opsmesh_agents_total gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_agents_total %d\n", m.agents)...)

	b = append(b, "# HELP opsmesh_tasks_total 任务总数（按状态）\n"...)
	b = append(b, "# TYPE opsmesh_tasks_total counter\n"...)
	statuses := make([]string, 0, len(m.tasks))
	for s := range m.tasks {
		statuses = append(statuses, s)
	}
	sort.Strings(statuses)
	for _, s := range statuses {
		b = append(b, fmt.Sprintf("opsmesh_tasks_total{status=%q} %d\n", s, m.tasks[s])...)
	}

	b = append(b, "# HELP opsmesh_task_queue_depth 待执行任务深度\n"...)
	b = append(b, "# TYPE opsmesh_task_queue_depth gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_task_queue_depth %d\n", m.depth)...)

	b = append(b, "# HELP opsmesh_task_duration_seconds_sum 任务执行耗时总和（秒）\n"...)
	b = append(b, "# TYPE opsmesh_task_duration_seconds_sum gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_task_duration_seconds_sum %f\n", m.durSum)...)
	b = append(b, "# HELP opsmesh_task_duration_seconds_count 任务执行次数\n"...)
	b = append(b, "# TYPE opsmesh_task_duration_seconds_count gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_task_duration_seconds_count %d\n", m.durN)...)
	b = append(b, "# HELP opsmesh_task_duration_seconds_max 任务执行最大耗时（秒）\n"...)
	b = append(b, "# TYPE opsmesh_task_duration_seconds_max gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_task_duration_seconds_max %f\n", m.durMax)...)

	b = m.appendHTTPMetrics(b)
	b = m.appendAuditChainMetrics(b)
	b = m.appendLeaderMetrics(b)
	b = m.appendLifecycleMetrics(b)
	b = m.appendAgentSignatureMetrics(b)
	b = m.appendPluginMetrics(b)
	b = m.appendABACShadowMetrics(b)
	b = m.appendABACEnforceMetrics(b)
	b = m.appendGatewayMetrics(b)
	b = m.appendAppGaugeMetrics(b)
	b = m.appendRuntimeMetrics(b)
	return string(b)
}

// appendAuditChainMetrics 输出审计链自检状态（P1-3）。调用方已持锁。
func (m *M) appendAuditChainMetrics(b []byte) []byte {
	b = append(b, "# HELP opsmesh_audit_chain_ok 审计哈希链最近一次校验是否完好（1=完好；0=不一致或不可校验，需结合 opsmesh_audit_chain_supported 判断）\n"...)
	b = append(b, "# TYPE opsmesh_audit_chain_ok gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_audit_chain_ok %d\n", m.auditChainOK)...)
	b = append(b, "# HELP opsmesh_audit_chain_supported 当前存储后端是否提供审计链式校验（1=支持；0=内存态/未迁移/尚未校验）\n"...)
	b = append(b, "# TYPE opsmesh_audit_chain_supported gauge\n"...)
	supported := int64(0)
	if m.auditChainChecks > 0 && m.auditChainUnsupported == 0 {
		supported = 1
	}
	b = append(b, fmt.Sprintf("opsmesh_audit_chain_supported %d\n", supported)...)
	b = append(b, "# HELP opsmesh_audit_chain_checked_rows 最近一次校验覆盖的审计行数\n"...)
	b = append(b, "# TYPE opsmesh_audit_chain_checked_rows gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_audit_chain_checked_rows %d\n", m.auditChainCheckedRows)...)
	b = append(b, "# HELP opsmesh_audit_chain_checks_total 审计链自检执行次数\n"...)
	b = append(b, "# TYPE opsmesh_audit_chain_checks_total counter\n"...)
	b = append(b, fmt.Sprintf("opsmesh_audit_chain_checks_total %d\n", m.auditChainChecks)...)
	return b
}

// appendAgentSignatureMetrics 输出 agent gRPC 验签指标（P1-2）。调用方已持锁。
//
// 固定全量输出（含 0 值）：标签取值是小集合，全量输出让
// 「时序缺失（从未有 agent 流量）」与「计数为 0」在 PromQL 下语义一致，
// 避免 absent() 与 == 0 两套写法并存导致的误告警。
func (m *M) appendAgentSignatureMetrics(b []byte) []byte {
	b = append(b, "# HELP opsmesh_agent_signature_verifications_total agent gRPC 请求验签次数（按算法/结果）\n"...)
	b = append(b, "# TYPE opsmesh_agent_signature_verifications_total counter\n"...)
	for _, alg := range sigAlgValues {
		for _, res := range sigResultValues {
			b = append(b, fmt.Sprintf("opsmesh_agent_signature_verifications_total{alg=%q,result=%q} %d\n",
				alg, res, m.sigVerifs[alg+"|"+res])...)
		}
	}
	b = append(b, "# HELP opsmesh_agent_signing_key_source_total 验签通过的密钥来源次数（per_agent=该 agent 独立密钥；fleet=全舰队预共享兜底，属待迁移的弱路径）\n"...)
	b = append(b, "# TYPE opsmesh_agent_signing_key_source_total counter\n"...)
	for _, src := range sigKeySources {
		b = append(b, fmt.Sprintf("opsmesh_agent_signing_key_source_total{source=%q} %d\n", src, m.sigKeySrc[src])...)
	}
	return b
}

// appendHTTPMetrics 输出 HTTP 请求计数器与延迟直方图。
// 调用方已持锁，无需再锁。
func (m *M) appendHTTPMetrics(b []byte) []byte {
	// 0. 基数熔断自观测：当前时序数 + 因超限被折叠的请求数。
	// 告警建议：series_dropped_total 持续增长说明本端点正在被扫描（或路径归一化规则需补全）。
	b = append(b, "# HELP opsmesh_http_metrics_series 当前 HTTP 指标时序数（基数上限内）\n"...)
	b = append(b, "# TYPE opsmesh_http_metrics_series gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_http_metrics_series %d\n", len(m.httpSeries))...)
	b = append(b, "# HELP opsmesh_http_metrics_series_dropped_total 因基数超限被折叠到 :other 标签的请求数\n"...)
	b = append(b, "# TYPE opsmesh_http_metrics_series_dropped_total counter\n"...)
	b = append(b, fmt.Sprintf("opsmesh_http_metrics_series_dropped_total %d\n", m.httpSeriesDropped)...)

	// 1. HTTP 请求计数器（按 key 排序保证输出稳定，便于测试断言）。
	b = append(b, "# HELP opsmesh_http_requests_total HTTP 请求总数（按方法/路径/状态）\n"...)
	b = append(b, "# TYPE opsmesh_http_requests_total counter\n"...)
	reqKeys := make([]string, 0, len(m.httpReqs))
	for k := range m.httpReqs {
		reqKeys = append(reqKeys, k)
	}
	sort.Strings(reqKeys)
	for _, k := range reqKeys {
		method, path, status := splitHTTPKey(k)
		b = append(b, fmt.Sprintf("opsmesh_http_requests_total{method=%q,path=%q,status=%q} %d\n",
			method, path, status, m.httpReqs[k])...)
	}

	// 2. HTTP 请求延迟直方图（累积桶语义）。
	b = append(b, "# HELP opsmesh_http_request_duration_seconds HTTP 请求延迟（秒）\n"...)
	b = append(b, "# TYPE opsmesh_http_request_duration_seconds histogram\n"...)
	histKeys := make([]string, 0, len(m.httpHist))
	for k := range m.httpHist {
		histKeys = append(histKeys, k)
	}
	sort.Strings(histKeys)
	for _, k := range histKeys {
		method, path, status := splitHTTPKey(k)
		h := m.httpHist[k]
		// 累积桶：bucket{le=bi} = sum(bucketCounts[0..i])，最后 +Inf 桶 = count。
		var cumulative uint64
		for i, le := range defBuckets {
			cumulative += h.bucketCounts[i]
			b = append(b, fmt.Sprintf("opsmesh_http_request_duration_seconds_bucket{method=%q,path=%q,status=%q,le=%q} %d\n",
				method, path, status, formatBucketLabel(le), cumulative)...)
		}
		// +Inf 桶（必须输出，Prometheus histogram 协议要求）。
		cumulative += h.bucketCounts[len(defBuckets)]
		b = append(b, fmt.Sprintf("opsmesh_http_request_duration_seconds_bucket{method=%q,path=%q,status=%q,le=\"+Inf\"} %d\n",
			method, path, status, cumulative)...)
		b = append(b, fmt.Sprintf("opsmesh_http_request_duration_seconds_sum{method=%q,path=%q,status=%q} %f\n",
			method, path, status, h.sum)...)
		b = append(b, fmt.Sprintf("opsmesh_http_request_duration_seconds_count{method=%q,path=%q,status=%q} %d\n",
			method, path, status, h.count)...)
	}
	return b
}

// splitHTTPKey 拆分 "method|path|status" 键回三元组。
// path 自身可能含 '|' 极罕见（归一化后不会），此处按最后两个 '|' 切分以稳健处理。
func splitHTTPKey(k string) (method, path, status string) {
	// 格式固定为 method|path|status，path 不含 '|'（归一化后为 /api/v1/.../:id）。
	first := strings.IndexByte(k, '|')
	if first < 0 {
		return k, "", ""
	}
	last := strings.LastIndexByte(k, '|')
	if last == first {
		return k[:first], k[first+1:], ""
	}
	return k[:first], k[first+1 : last], k[last+1:]
}

// formatBucketLabel 格式化桶上界为 Prometheus 标签值（去尾零，与 client_golang 一致）。
func formatBucketLabel(le float64) string {
	return strconv.FormatFloat(le, 'g', -1, 64)
}

// appendRuntimeMetrics 输出 Go runtime 与 process 指标。
// 等价于 prometheus.NewGoCollector() + NewProcessCollector()，但零依赖：
// 实时采集 runtime.MemStats + runtime.NumGoroutine + os.Getpid。
// 调用方已持锁，无需再锁。
func (m *M) appendRuntimeMetrics(b []byte) []byte {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	nGo := runtime.NumGoroutine()

	// --- go_* 指标（等价 prometheus GoCollector 默认集） ---
	b = append(b, "# HELP go_goroutines 当前 goroutine 数\n"...)
	b = append(b, "# TYPE go_goroutines gauge\n"...)
	b = append(b, fmt.Sprintf("go_goroutines %d\n", nGo)...)

	b = append(b, "# HELP go_memstats_alloc_bytes 已分配且仍在使用的字节数\n"...)
	b = append(b, "# TYPE go_memstats_alloc_bytes gauge\n"...)
	b = append(b, fmt.Sprintf("go_memstats_alloc_bytes %d\n", ms.Alloc)...)

	b = append(b, "# HELP go_memstats_sys_bytes 从 OS 获取的总内存（字节）\n"...)
	b = append(b, "# TYPE go_memstats_sys_bytes gauge\n"...)
	b = append(b, fmt.Sprintf("go_memstats_sys_bytes %d\n", ms.Sys)...)

	b = append(b, "# HELP go_memstats_heap_alloc_bytes 堆已分配字节数\n"...)
	b = append(b, "# TYPE go_memstats_heap_alloc_bytes gauge\n"...)
	b = append(b, fmt.Sprintf("go_memstats_heap_alloc_bytes %d\n", ms.HeapAlloc)...)

	b = append(b, "# HELP go_memstats_heap_inuse_bytes 堆在用字节数\n"...)
	b = append(b, "# TYPE go_memstats_heap_inuse_bytes gauge\n"...)
	b = append(b, fmt.Sprintf("go_memstats_heap_inuse_bytes %d\n", ms.HeapInuse)...)

	b = append(b, "# HELP go_memstats_next_gc_bytes 下次 GC 目标堆大小（字节）\n"...)
	b = append(b, "# TYPE go_memstats_next_gc_bytes gauge\n"...)
	b = append(b, fmt.Sprintf("go_memstats_next_gc_bytes %d\n", ms.NextGC)...)

	b = append(b, "# HELP go_memstats_gc_cpu_fraction GC 占 CPU 时间比例\n"...)
	b = append(b, "# TYPE go_memstats_gc_cpu_fraction gauge\n"...)
	b = append(b, fmt.Sprintf("go_memstats_gc_cpu_fraction %f\n", ms.GCCPUFraction)...)

	// GC 耗时概要（sum/count/max，等价 prometheus go_gc_duration_seconds summary）。
	b = append(b, "# HELP go_gc_duration_seconds GC 耗时（秒）\n"...)
	b = append(b, "# TYPE go_gc_duration_seconds summary\n"...)
	b = append(b, fmt.Sprintf("go_gc_duration_seconds_sum %f\n", float64(ms.PauseTotalNs)/1e9)...)
	b = append(b, fmt.Sprintf("go_gc_duration_seconds_count %d\n", ms.NumGC)...)

	// --- process_* 指标（等价 prometheus ProcessCollector 子集） ---
	b = append(b, "# HELP process_start_time_seconds 进程启动时间（Unix 秒）\n"...)
	b = append(b, "# TYPE process_start_time_seconds gauge\n"...)
	b = append(b, fmt.Sprintf("process_start_time_seconds %f\n", processStartTime)...)

	// 进程 RSS/VMS 通过 runtime.MemStats 近似（Go 无 libc getrusage 零依赖封装）。
	// Sys 等价 VMS（向 OS 申请总量），HeapInuse 近似 RSS（实际驻留堆）。
	// 注：真实 process_resident_memory_bytes 需读 /proc/self/status（Linux）或 GetProcessMemoryInfo（Win），
	// 此处用 HeapInuse 近似以保持零依赖跨平台；如需精确值可在 Render 调用方覆盖。
	b = append(b, "# HELP process_resident_memory_bytes 进程驻留内存近似值（字节，用 heap_inuse 近似）\n"...)
	b = append(b, "# TYPE process_resident_memory_bytes gauge\n"...)
	b = append(b, fmt.Sprintf("process_resident_memory_bytes %d\n", ms.HeapInuse)...)

	b = append(b, "# HELP process_virtual_memory_bytes 进程虚拟内存近似值（字节，用 sys 近似）\n"...)
	b = append(b, "# TYPE process_virtual_memory_bytes gauge\n"...)
	b = append(b, fmt.Sprintf("process_virtual_memory_bytes %d\n", ms.Sys)...)

	// 进程 PID（便于多实例区分）。
	b = append(b, "# HELP process_pid 进程 PID\n"...)
	b = append(b, "# TYPE process_pid gauge\n"...)
	b = append(b, fmt.Sprintf("process_pid %d\n", os.Getpid())...)

	// 累计 CPU 秒（Linux 读 /proc/self/stat）。非 Linux **不输出该序列**：
	// 输一个假的 0 会让 rate(process_cpu_seconds_total) 得到 0，读起来像"CPU 空闲"，
	// 比缺序列更误导人（缺数据在 Grafana 里显式为 No data）。
	if cpuSec, ok := readProcessCPUTimeSeconds(); ok {
		b = append(b, "# HELP process_cpu_seconds_total 本进程累计 CPU 时间（秒，user+system）\n"...)
		b = append(b, "# TYPE process_cpu_seconds_total counter\n"...)
		b = append(b, fmt.Sprintf("process_cpu_seconds_total %f\n", cpuSec)...)
	}

	return b
}
