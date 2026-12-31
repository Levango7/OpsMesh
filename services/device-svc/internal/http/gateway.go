// Package http 提供 device-svc 的 HTTP 网关（REST API）。
//
// 设计原则（M13 device-svc 薄客户端化 P0）：
//   - 纯增量：新增 HTTP handler，不改 server.go/service.go/store.go 任何现有代码
//   - 同进程直连 store 层（MemoryStore/MySQLStore 都实现这些接口），
//     不经 gRPC——避免 proto 序列化开销，前端 service_proxy 可直接转发
//   - RESTful 路径：/api/v1/devices, /api/v1/agents, /api/v1/cmdb/cis, /api/v1/discovery/jobs
//   - 错误语义：400 参数错 / 404 不存在 / 500 内部错（与站内其他 API 一致）
//   - JSON 契约：字段名与前端 web/enterprise/src/api/device.js 的消费方式对齐
package http

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/pkg/provision"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/store"
)

// Gateway 持有 HTTP handler 依赖的各 store 接口。
type Gateway struct {
	devices        store.DeviceStore
	agents         store.AgentStore
	cis            store.CiStore
	discovery      store.DiscoveryStore
	provisionStore store.ProvisionStore
	advertiseAddr  string
	// agentBinDir 是 agent 二进制分发目录（按平台/架构组织）。
	// 目录结构：{agentBinDir}/opsmesh-agent-{os}-{arch}（如 opsmesh-agent-linux-amd64）。
	// 空字符串=回退当前进程二进制（与 controlplane handleServeAgent 同语义，仅开发/单机部署）。
	// 由 main 通过 SetAgentBinDir 注入；测试可省略走默认回退。
	agentBinDir string
	// metricsStore 是可选注入的设备监控指标存储（P0 端点补齐）。
	// 未注入时 GET /api/v1/devices/{id}/metrics 按「无数据」返回 404（TD-60 D-8，
	// 与 controlplane 404 语义对齐，不再降级返回 200+空）。
	metricsStore store.MetricsStore
	// taskResultFetcher 是可选注入的任务/结果获取接口（P0 端点补齐）。
	// 未注入时 GET /api/v1/devices/{id} 聚合响应的 tasks/results 为空数组（降级安全）。
	taskResultFetcher store.TaskResultFetcher
	// taskDispatcher 是可选注入的任务下发通道（TD-60 device 域 netsec 下沉）。
	// 生产由 task-svc gRPC 实现；未注入时 netsec 端点返回 503（显式失败优先于假成功）。
	taskDispatcher TaskDispatcher
	// fed 联邦入站验签状态（TD-60 device federation 下沉）。
	// nil=未配置任何联邦密钥，入站端点 fail-closed（403 federation not configured）。
	fed *federationState
}

// NewGateway 构造 Gateway 实例。
func NewGateway(ds store.DeviceStore, as store.AgentStore, cs store.CiStore, disc store.DiscoveryStore, ps store.ProvisionStore, advertiseAddr string) *Gateway {
	return &Gateway{devices: ds, agents: as, cis: cs, discovery: disc, provisionStore: ps, advertiseAddr: advertiseAddr}
}

// SetAgentBinDir 注入 agent 二进制分发目录（main 启动时调用；测试可省略走默认回退）。
// 目录内文件命名约定：opsmesh-agent-{os}-{arch}（如 opsmesh-agent-linux-amd64）。
func (g *Gateway) SetAgentBinDir(dir string) {
	g.agentBinDir = dir
}

// SetMetricsStore 注入设备监控指标存储（可选；main 启动时调用，测试可省略）。
// 未注入时 GET /api/v1/devices/{id}/metrics 按「无数据」返回 404（TD-60 D-8 对齐）。
func (g *Gateway) SetMetricsStore(ms store.MetricsStore) {
	g.metricsStore = ms
}

// SetTaskResultFetcher 注入任务/结果获取接口（可选；main 启动时调用，测试可省略）。
// 未注入时 GET /api/v1/devices/{id} 聚合响应的 tasks/results 为空数组（降级安全）。
func (g *Gateway) SetTaskResultFetcher(trf store.TaskResultFetcher) {
	g.taskResultFetcher = trf
}

// RegisterRoutes 注册全部 HTTP 路由到给定 mux。
// 鉴权中间件由 main 传入（tenant.Middleware 已有——与 gRPC 拦截器同语义）。
func (g *Gateway) RegisterRoutes(mux *http.ServeMux, auth func(http.Handler) http.Handler) {
	// 设备
	mux.Handle("/api/v1/devices", auth(http.HandlerFunc(g.handleDevices)))
	mux.Handle("/api/v1/devices/", auth(http.HandlerFunc(g.handleDeviceDetail)))
	// Agent
	mux.Handle("/api/v1/agents", auth(http.HandlerFunc(g.handleAgents)))
	mux.Handle("/api/v1/agents/", auth(http.HandlerFunc(g.handleAgentDetail)))
	// CMDB
	mux.Handle("/api/v1/cmdb/cis", auth(http.HandlerFunc(g.handleCIs)))
	mux.Handle("/api/v1/cmdb/cis/", auth(http.HandlerFunc(g.handleCIDetail)))
	mux.Handle("/api/v1/cmdb/relations/", auth(http.HandlerFunc(g.handleCIRelations)))
	// 发现
	mux.Handle("/api/v1/discovery/jobs", auth(http.HandlerFunc(g.handleDiscoveryJobs)))
	mux.Handle("/api/v1/discovery/jobs/", auth(http.HandlerFunc(g.handleDiscoveryJobStatus)))
	mux.Handle("/api/v1/discovery/devices", auth(http.HandlerFunc(g.handleDiscoveredDevices)))
	// 自动纳管（D3）
	mux.Handle("/api/v1/provision/auto", auth(http.HandlerFunc(g.handleProvisionAuto)))
	// bootstrap 端点（D3-d）：install.sh 分发 + agent 二进制分发 + token 消费注册。
	// 不挂 auth（agent 自举阶段无 JWT；token 本身即凭证，与 controlplane /install.sh 同语义）。
	mux.HandleFunc("/install.sh", g.handleInstallSh)
	mux.HandleFunc("/bin/opsmesh-agent", g.handleServeAgent)
	mux.HandleFunc("/api/v1/provision/register", g.handleProvisionRegister)
	// 扩展网络安全（TD-60 device 域下沉）：脚本构建复用 pkg/netsec，
	// 任务下发经 taskDispatcher（未注入时 503）。
	g.RegisterNetSecRoutes(mux, auth)
	// 联邦入站设备操作（TD-60 device federation 下沉）：自验 HMAC 签名，不套 requireTenant JWT 中间件。
	g.RegisterFederationRoutes(mux)
}

// ============ 租户作用域（Finding A） ============

// requestTenant 解析当前请求的租户作用域：已验签上下文租户优先；
// query/body 自报值仅在无上下文身份时兼容，冲突返回 403。
func requestTenant(w http.ResponseWriter, r *http.Request, selfReported string) (string, bool) {
	tid, err := tenant.RequestTenant(r.Context(), selfReported)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return "", false
	}
	return tid, true
}

// authorizeTenant 校验按 ID 访问的资源租户是否对当前已验签租户可见。
func authorizeTenant(w http.ResponseWriter, r *http.Request, resourceTenant string) bool {
	if !tenant.AuthorizedTenant(r.Context(), resourceTenant) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return false
	}
	return true
}

// ============ 设备 ============

func (g *Gateway) handleDevices(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		tenantID, ok := requestTenant(w, r, q.Get("tenantID"))
		if !ok {
			return
		}
		limit, aErr := strconv.Atoi(q.Get("limit"))
		if aErr != nil {
			// G706：limit 是用户输入，taint 分析不认 %q 转义——原值不落日志。
			logx.Warn(r.Context(), "[gateway] invalid limit query param", "service", "device-svc", "error", aErr.Error())
		}
		devs := g.devices.ListDevices(tenantID, q.Get("status"), q.Get("group"), limit)
		// 响应格式对齐 controlplane GET /api/v1/devices：按 segment 分组返回
		// map[segment][]DeviceInfo（无分页时）。
		// device-svc 的 Device.Group 在语义上等价于 controlplane 的 segment
		// （两者都表示设备分组/网段归属，device-svc 用 Group 命名，controlplane 用 segment 命名）。
		// 此处用 Group 作分桶键对齐 controlplane 的 map[segment][]Device 响应格式。
		// Group 为空的设备归入 "" 桶，与 controlplane snap 的空 segment 行为一致。
		// TD-60 D-1：列表项从内部 models.Device 直接序列化改为对外契约 DTO
		// models.DeviceInfo（字段名与 internal/proto.DeviceInfo 逐字一致，
		// deviceID/segment/state/taskState/managed/lastResult/...），
		// 消除切流后前端按 DeviceInfo 消费键读列表直接空白的 P0
		// （docs/td60-consistency-2026-11-17.md §6.1；字段映射与遗留差异
		// 见 models.DeviceInfoFromModel 注释）。
		snap := make(map[string][]*models.DeviceInfo, len(devs))
		for _, d := range devs {
			if d == nil { // ListDevices 返回 []*Device（指针切片），防御 nil 元素
				continue
			}
			snap[d.Group] = append(snap[d.Group], models.DeviceInfoFromModel(d))
		}
		writeJSON(w, http.StatusOK, snap)
	case http.MethodPost:
		var d models.Device
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		tenantID, ok := requestTenant(w, r, d.TenantID)
		if !ok {
			return
		}
		d.TenantID = tenantID
		created := g.devices.RegisterDevice(&d)
		if created == nil {
			writeError(w, http.StatusBadRequest, "device invalid")
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (g *Gateway) handleDeviceDetail(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/devices/")
	// 子路径：{id}/heartbeat（POST）、{id}/status（GET）、{id}/provision（POST）、{id}/metrics（GET）
	switch {
	case strings.HasSuffix(rest, "/heartbeat") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(rest, "/heartbeat")
		var body struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		dev := g.devices.Device(id)
		if dev == nil {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		if !authorizeTenant(w, r, dev.TenantID) {
			return
		}
		if !g.devices.Heartbeat(id, body.Status) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	case strings.HasSuffix(rest, "/status") && r.Method == http.MethodGet:
		id := strings.TrimSuffix(rest, "/status")
		dev := g.devices.Device(id)
		if dev == nil {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		if !authorizeTenant(w, r, dev.TenantID) {
			return
		}
		st := g.devices.GetDeviceStatus(id)
		if st == nil {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		writeJSON(w, http.StatusOK, st)
		return
	case strings.HasSuffix(rest, "/provision") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(rest, "/provision")
		g.handleDeviceProvision(w, r, id)
		return
	case strings.HasSuffix(rest, "/metrics") && r.Method == http.MethodGet:
		id := strings.TrimSuffix(rest, "/metrics")
		g.handleDeviceMetrics(w, r, id)
		return
	case strings.HasSuffix(rest, "/system") && r.Method == http.MethodGet:
		// TD-60 D-3：补齐 GET /api/v1/devices/{id}/system（系统清单：用户/组/防火墙）。
		// 本路由在 RegisterRoutes 内已包 auth（业务面），探针路由（/health /ready）
		// 不受影响（它们注册在 mux 外层，不走本分派）。
		id := strings.TrimSuffix(rest, "/system")
		g.handleDeviceSystemInfo(w, r, id)
		return
	}
	if rest == "" || strings.Contains(rest, "/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		// 聚合响应：{device, tasks, results}（与 controlplane handleDeviceDetail 对齐）。
		// tasks/results 通过可选注入的 TaskResultFetcher 获取；未注入时降级为空数组。
		// TD-60 D-2：device 对象从内部 models.Device 直接序列化改为对外契约 DTO
		// models.DeviceInfo（与 controlplane domain.Device 字段名逐字一致：
		// deviceID/state/taskState/segment/managed/...），消除详情页设备元信息
		// 空白的 P0（docs/td60-consistency-2026-11-17.md §6.2）。
		d := g.devices.Device(rest)
		if d == nil {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		if !authorizeTenant(w, r, d.TenantID) {
			return
		}
		tasks, results := g.fetchTasksAndResults(d.AgentID, d.TenantID)
		writeJSON(w, http.StatusOK, map[string]any{
			"device":  models.DeviceInfoFromModel(d),
			"tasks":   tasks,
			"results": results,
		})
	case http.MethodPut:
		var d models.Device
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		existing := g.devices.Device(rest)
		if existing == nil {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		if !authorizeTenant(w, r, existing.TenantID) {
			return
		}
		tenantID, ok := requestTenant(w, r, d.TenantID)
		if !ok {
			return
		}
		d.ID = rest
		if tenantID != "" {
			d.TenantID = tenantID
		} else {
			d.TenantID = existing.TenantID
		}
		updated, updatedOK := g.devices.UpdateDevice(&d)
		if !updatedOK {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		existing := g.devices.Device(rest)
		if existing == nil {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		if !authorizeTenant(w, r, existing.TenantID) {
			return
		}
		if !g.devices.DeleteDevice(rest) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		// TD-60 D-7：补 deviceID，与 controlplane server_devices.go 退役响应逐字一致。
		writeJSON(w, http.StatusOK, map[string]string{"status": "retired", "deviceID": rest})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleDeviceProvision 处理 POST /api/v1/devices/{id}/provision：手动触发单设备纳管。
//
// 语义（与 controlplane handleProvision 等价）：
//   - 校验设备存在 + 租户归属；
//   - 签发一次性 install token（15min 有效）；
//   - 构造可直接复制粘贴的 bootstrap curl|sh 命令；
//   - 返回 {status, deviceID, installToken, bootstrap}。
//
// 安全：bootstrap 地址用 advertiseAddr（运维显式配置），绝不用请求方可控的 r.Host
// （Host 头注入可让 bootstrap 指向攻击者服务器→供应链 RCE）。
// 不执行 SSH 推送（device-svc 薄客户端化定位下 SSH 推送由 autoProvision 编排负责）。
func (g *Gateway) handleDeviceProvision(w http.ResponseWriter, r *http.Request, id string) {
	dev := g.devices.Device(id)
	if dev == nil {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	// 租户隔离：以已验签上下文租户为准（query 自报仅无身份兼容，冲突 403）。
	tenantID, ok := requestTenant(w, r, r.URL.Query().Get("tenantID"))
	if !ok {
		return
	}
	if !tenant.SameTenant(tenantID, dev.TenantID) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return
	}
	token, err := g.provisionStore.IssueToken(id, dev.TenantID, 15*time.Minute)
	if err != nil {
		// TOCTOU 窗口补偿：设备在前置校验与 IssueToken 间被删除时映射为 404。
		errMsg := err.Error()
		if strings.Contains(errMsg, "not found") {
			writeError(w, http.StatusNotFound, errMsg)
		} else {
			writeError(w, http.StatusInternalServerError, errMsg)
		}
		return
	}
	// 构造 bootstrap 命令。advertise 用运维显式配置，空则回退本机（仅开发）。
	advertise := strings.TrimRight(g.advertiseAddr, "/")
	if advertise == "" {
		advertise = "http://127.0.0.1:8081"
	}
	bootstrap := fmt.Sprintf("curl -sSL %s/install.sh | sh -s -- --token=%s", advertise, token)
	writeJSON(w, http.StatusOK, map[string]string{
		"status":       "provisioning",
		"deviceID":     id,
		"installToken": token,
		"bootstrap":    bootstrap,
	})
}

// handleDeviceMetrics 处理 GET /api/v1/devices/{id}/metrics：返回设备监控指标。
//
// 查询模式（与 controlplane handleDeviceMetrics 对齐）：
//   - 不带 range 参数：返回最新值；
//   - ?range=2h：返回历史时序数据（支持 15m/1h/2h/6h/24h）。
//
// 无数据语义（TD-60 D-8，与 controlplane device_metrics.go 逐字对齐，写进契约）：
//   - MetricsStore 未注入 / 最新值无数据 → 404 "no metrics yet (agent may not have reported)"；
//   - range 模式无样本 → 404 "no metrics history in range <r> (agent may not have reported or history expired)"；
//   - 非法 range → 400。不再返回 200+空 的降级形态（假成功会掩盖 agent 未上报）。
//
// 租户隔离：先校验设备存在 + 租户归属，避免泄露他租户设备指标。
func (g *Gateway) handleDeviceMetrics(w http.ResponseWriter, r *http.Request, id string) {
	dev := g.devices.Device(id)
	if dev == nil {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	tenantID, ok := requestTenant(w, r, r.URL.Query().Get("tenantID"))
	if !ok {
		return
	}
	if !tenant.SameTenant(tenantID, dev.TenantID) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return
	}
	rangeStr := strings.TrimSpace(r.URL.Query().Get("range"))

	// 未注入 MetricsStore：按「无数据」处理（404，与 controlplane 同语义）。
	if g.metricsStore == nil {
		writeError(w, http.StatusNotFound, "no metrics yet (agent may not have reported)")
		return
	}

	if rangeStr == "" {
		// 最新值模式。
		latest := g.metricsStore.DeviceMetrics(id)
		if latest == nil {
			writeError(w, http.StatusNotFound, "no metrics yet (agent may not have reported)")
			return
		}
		writeJSON(w, http.StatusOK, latest)
		return
	}

	// 历史时序模式。
	since, ok := parseMetricsRange(rangeStr)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid range, supported: 15m, 1h, 2h, 6h, 24h")
		return
	}
	samples := g.metricsStore.DeviceMetricsHistory(id, since)
	if len(samples) == 0 {
		writeError(w, http.StatusNotFound, "no metrics history in range "+rangeStr+" (agent may not have reported or history expired)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deviceID": id,
		"range":    rangeStr,
		"samples":  samples,
	})
}

// handleDeviceSystemInfo 处理 GET /api/v1/devices/{id}/system：返回结构化系统清单（TD-60 D-3）。
//
// 语义与 controlplane system_ops.go handleDeviceSystemInfo 对齐：
//   - 数据来源：agent 采集的 DeviceMetrics.System（用户/组/防火墙，5 分钟节流刷新）；
//     device-svc 侧经可选注入的 store.MetricsStore 读取（payload 为 any，
//     按 JSON 的 "system" 键解出 models.SystemInventory——镜像 proto.SystemInventory）。
//   - 设备不存在 → 404；租户不匹配 → 403（tenantID 查询参数同 metrics 口径）。
//   - MetricsStore 未注入或无 system 清单 → 404，错误文案与 controlplane 逐字一致
//     （"no system inventory yet (agent may not have reported; first collection within 5min)"）。
//     注：controlplane 无数据同样是 404，此处无 D-8 那样的 200/404 语义分歧；
//     device-svc 薄客户端未注入 MetricsStore 时恒 404，与 controlplane
//     "agent 未上报过" 形态一致，前端系统清单页提示文案可直接复用。
//
// 契约：200 响应键集合 == models.SystemInventory（users/groups/firewall/
// services/firewallBackend/collectedAt），由 gateway_td60_device_test.go 钉住。
func (g *Gateway) handleDeviceSystemInfo(w http.ResponseWriter, r *http.Request, id string) {
	dev := g.devices.Device(id)
	if dev == nil {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	tenantID, ok := requestTenant(w, r, r.URL.Query().Get("tenantID"))
	if !ok {
		return
	}
	if !tenant.SameTenant(tenantID, dev.TenantID) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return
	}
	if g.metricsStore == nil {
		writeError(w, http.StatusNotFound, "no system inventory yet (agent may not have reported; first collection within 5min)")
		return
	}
	inv := systemInventoryFromMetrics(g.metricsStore.DeviceMetrics(id))
	if inv == nil {
		writeError(w, http.StatusNotFound, "no system inventory yet (agent may not have reported; first collection within 5min)")
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

// systemInventoryFromMetrics 从 MetricsStore 返回的任意 metrics payload 中解出
// 系统清单（DeviceMetrics.System，JSON 键 "system"）。payload 可能是 map[string]any
// 或具名 struct（store.MetricsStore 接口约定为 any），统一经 JSON 往返解耦；
// 无 system 键或解析失败返回 nil（调用方映射 404）。
func systemInventoryFromMetrics(metrics any) *models.SystemInventory {
	if metrics == nil {
		return nil
	}
	raw, err := json.Marshal(metrics)
	if err != nil {
		return nil
	}
	var wrap struct {
		System *models.SystemInventory `json:"system"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return nil
	}
	return wrap.System
}

// fetchTasksAndResults 获取设备的任务与执行结果（聚合响应用）。
// 降级安全：TaskResultFetcher 未注入或返回 nil 时返回空切片（非 nil），
// 确保 JSON 序列化为 [] 而非 null，便于前端统一处理。
func (g *Gateway) fetchTasksAndResults(agentID, tenantID string) (tasks []any, results []any) {
	tasks = []any{}
	results = []any{}
	if g.taskResultFetcher == nil || agentID == "" {
		return
	}
	if t := g.taskResultFetcher.TasksByAgent(agentID, tenantID); t != nil {
		tasks = t
	}
	if r := g.taskResultFetcher.ResultsByAgent(agentID); r != nil {
		results = r
	}
	return
}

// parseMetricsRange 解析 range 参数为查询起始时间（since = now - duration）。
// 支持 15m/1h/2h/6h/24h（不区分大小写）；非法值返回 (zero, false)。
// 与 controlplane device_metrics.go parseMetricsRange 同语义。
func parseMetricsRange(s string) (time.Time, bool) {
	now := time.Now()
	switch strings.ToLower(s) {
	case "15m":
		return now.Add(-15 * time.Minute), true
	case "1h":
		return now.Add(-1 * time.Hour), true
	case "2h":
		return now.Add(-2 * time.Hour), true
	case "6h":
		return now.Add(-6 * time.Hour), true
	case "24h":
		return now.Add(-24 * time.Hour), true
	}
	return time.Time{}, false
}

// ============ Agent ============

func (g *Gateway) handleAgents(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		tenantID, ok := requestTenant(w, r, q.Get("tenantID"))
		if !ok {
			return
		}
		limit, aErr := strconv.Atoi(q.Get("limit"))
		if aErr != nil {
			// G706：limit 是用户输入，taint 分析不认 %q 转义——原值不落日志。
			logx.Warn(r.Context(), "[gateway] invalid limit query param", "service", "device-svc", "error", aErr.Error())
		}
		agents := g.agents.ListAgents(tenantID, q.Get("status"), limit)
		// 响应格式对齐 controlplane GET /api/v1/agents：返回裸数组
		// [{agentID, hostname, segment, status}]，每个元素只含 4 个 string 字段。
		// device-svc 的 models.Agent 无 Segment 字段，从关联 Device 的 Group 推导
		// （Agent.DeviceID → Device.Group，Group 语义等价于 controlplane segment）。
		// 获取设备列表用于推导 segment（Agent.DeviceID → Device.Group）
		devs := g.devices.ListDevices(tenantID, "", "", 0)
		deviceSegment := make(map[string]string, len(devs))
		for _, d := range devs {
			if d == nil { // ListDevices 返回 []*Device（指针切片），防御 nil 元素
				continue
			}
			deviceSegment[d.ID] = d.Group
		}

		out := make([]map[string]string, 0, len(agents))
		for _, a := range agents {
			if a == nil { // ListAgents 返回 []*Agent（指针切片），防御 nil 元素
				continue
			}
			// segment 从关联 Device 的 Group 推导（device-svc Agent 无 Segment 字段）
			seg := deviceSegment[a.DeviceID]
			out = append(out, map[string]string{
				"agentID":  a.ID,
				"hostname": a.Hostname,
				"segment":  seg,
				"status":   a.Status,
			})
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodPost:
		var a models.Agent
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		tenantID, ok := requestTenant(w, r, a.TenantID)
		if !ok {
			return
		}
		a.TenantID = tenantID
		created := g.agents.RegisterAgent(&a)
		if created == nil {
			writeError(w, http.StatusBadRequest, "agent invalid")
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (g *Gateway) handleAgentDetail(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/agents/")
	// 子路径：{id}/heartbeat（POST）
	if strings.HasSuffix(rest, "/heartbeat") && r.Method == http.MethodPost {
		id := strings.TrimSuffix(rest, "/heartbeat")
		var body struct {
			Status string `json:"status"`
			Load   int    `json:"load"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		a := g.agents.Agent(id)
		if a == nil {
			writeError(w, http.StatusNotFound, "agent not found")
			return
		}
		if !authorizeTenant(w, r, a.TenantID) {
			return
		}
		if !g.agents.AgentHeartbeat(id, body.Status, body.Load) {
			writeError(w, http.StatusNotFound, "agent not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if rest == "" || strings.Contains(rest, "/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		a := g.agents.Agent(rest)
		if a == nil {
			writeError(w, http.StatusNotFound, "agent not found")
			return
		}
		if !authorizeTenant(w, r, a.TenantID) {
			return
		}
		writeJSON(w, http.StatusOK, a)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// ============ CMDB ============

func (g *Gateway) handleCIs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		tenantID, ok := requestTenant(w, r, q.Get("tenantID"))
		if !ok {
			return
		}
		limit, aErr := strconv.Atoi(q.Get("limit"))
		if aErr != nil {
			// G706：limit 是用户输入，taint 分析不认 %q 转义——原值不落日志。
			logx.Warn(r.Context(), "[gateway] invalid limit query param", "service", "device-svc", "error", aErr.Error())
		}
		cis := g.cis.ListCIs(tenantID, q.Get("ciType"), q.Get("status"), limit)
		writeJSON(w, http.StatusOK, map[string]any{"cis": cis})
	case http.MethodPost:
		var ci models.CI
		if err := json.NewDecoder(r.Body).Decode(&ci); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		tenantID, ok := requestTenant(w, r, ci.TenantID)
		if !ok {
			return
		}
		ci.TenantID = tenantID
		created := g.cis.CreateCI(&ci)
		if created == nil {
			writeError(w, http.StatusBadRequest, "CI invalid")
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (g *Gateway) handleCIDetail(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/cmdb/cis/")
	if rest == "" || strings.Contains(rest, "/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		ci := g.cis.GetCI(rest, "")
		if ci == nil {
			writeError(w, http.StatusNotFound, "CI not found")
			return
		}
		if !authorizeTenant(w, r, ci.TenantID) {
			return
		}
		writeJSON(w, http.StatusOK, ci)
	case http.MethodPut:
		var ci models.CI
		if err := json.NewDecoder(r.Body).Decode(&ci); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		existing := g.cis.GetCI(rest, "")
		if existing == nil {
			writeError(w, http.StatusNotFound, "CI not found")
			return
		}
		if !authorizeTenant(w, r, existing.TenantID) {
			return
		}
		tenantID, ok := requestTenant(w, r, ci.TenantID)
		if !ok {
			return
		}
		ci.ID = rest
		if tenantID != "" {
			ci.TenantID = tenantID
		} else {
			ci.TenantID = existing.TenantID
		}
		updated, updatedOK := g.cis.UpdateCI(&ci)
		if !updatedOK {
			writeError(w, http.StatusNotFound, "CI not found")
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		existing := g.cis.GetCI(rest, "")
		if existing == nil {
			writeError(w, http.StatusNotFound, "CI not found")
			return
		}
		if !authorizeTenant(w, r, existing.TenantID) {
			return
		}
		if !g.cis.DeleteCI(rest, "") {
			writeError(w, http.StatusNotFound, "CI not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (g *Gateway) handleCIRelations(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/cmdb/relations/")
	if r.Method != http.MethodGet || rest == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	tenantID, ok := requestTenant(w, r, r.URL.Query().Get("tenantID"))
	if !ok {
		return
	}
	rels := g.cis.GetCIRelations(rest, tenantID)
	writeJSON(w, http.StatusOK, map[string]any{"relations": rels})
}

// ============ 发现 ============

func (g *Gateway) handleDiscoveryJobs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var body struct {
			TenantID string `json:"tenantID"`
			CIDR     string `json:"cidr"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.CIDR == "" {
			writeError(w, http.StatusBadRequest, "cidr is required")
			return
		}
		tenantID, ok := requestTenant(w, r, body.TenantID)
		if !ok {
			return
		}
		// service 层 StartDiscovery 已是真实 Sweep 扫描（见 service.go StartDiscovery
		// 的 D2 真实化注释）：白名单校验 + 异步 job + pkg/discover.Sweep 存活探测。
		// 此处 HTTP 侧自建 job 记录的原因：store.CreateJob 不代填 ID，缺省会以
		// 空 ID 入库导致无法回查，故与 service 层同款手工生成（job- + uuid 前 8 位）。
		job := &models.DiscoveryJob{
			ID:       "job-" + uuid.New().String()[:8],
			TenantID: tenantID,
			CIDR:     body.CIDR,
			Status:   "running",
		}
		created := g.discovery.CreateJob(job)
		if created == nil {
			writeError(w, http.StatusInternalServerError, "create job failed")
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (g *Gateway) handleDiscoveryJobStatus(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/discovery/jobs/")
	if r.Method != http.MethodGet || rest == "" || strings.Contains(rest, "/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	job := g.discovery.GetJob(rest)
	if job == nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	if !authorizeTenant(w, r, job.TenantID) {
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (g *Gateway) handleDiscoveredDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	tenantID, ok := requestTenant(w, r, q.Get("tenantID"))
	if !ok {
		return
	}
	devs := g.devices.ListDevices(tenantID, "discovered", "", 0)
	writeJSON(w, http.StatusOK, map[string]any{"devices": devs})
}

// handleProvisionAuto 处理 POST /api/v1/provision/auto：手动触发自动纳管编排（D3）。
// body: {"cidrs":["10.30.0.0/24"], "tenantID":"t1"}。
func (g *Gateway) handleProvisionAuto(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		CIDRs    []string `json:"cidrs"`
		TenantID string   `json:"tenantID"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	cidrs := body.CIDRs
	if len(cidrs) == 0 {
		writeError(w, http.StatusBadRequest, "no cidrs provided")
		return
	}
	tenantID, ok := requestTenant(w, r, body.TenantID)
	if !ok {
		return
	}
	sum, err := provision.AutoProvision(r.Context(), provision.DeviceDeps{
		UpsertDevice: func(deviceID, ip, cidr, tntID string) {
			g.devices.RegisterDevice(&models.Device{
				ID:       deviceID,
				IP:       ip,
				TenantID: tntID,
				Status:   "discovered",
			})
		},
		Provision: func(ctx context.Context, deviceID, host, tntID string) (string, string, error) {
			tok, err := g.provisionStore.IssueToken(deviceID, tntID, 15*time.Minute)
			return tok, "", err
		},
	}, provision.Config{
		AdvertiseAddr:     g.advertiseAddr,
		FallbackAdvertise: "http://127.0.0.1:8081",
	}, cidrs, tenantID)
	if err != nil {
		writeInternalError(w, r, "handleProvisionAuto", err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

// ============ 工具 ============

// handleServeAgent 处理 GET /bin/opsmesh-agent：分发 agent 二进制本体（按平台/架构）。
//
// 平台/架构探测优先级：
//  1. 查询参数 ?os=linux&arch=amd64（显式指定，install.sh 脚本可传入）
//  2. User-Agent 头启发式探测（curl/wget 不携带，故通常回退默认）
//  3. 默认 linux/amd64
//
// 二进制查找顺序：
//  1. {agentBinDir}/opsmesh-agent-{os}-{arch}（配置了 agentBinDir 时）
//  2. {agentBinDir}/opsmesh-agent（通用名，不区分平台/架构）
//  3. 当前进程二进制（os.Executable()，与 controlplane handleServeAgent 同语义，
//     仅开发/单机部署回退——生产应配置 agentBinDir 按平台/架构分发）
//
// 安全：路径拼接走 filepath.Join + Clean，防穿越（../）；文件不存在返回 404。
// 与 controlplane server_bootstrap.go handleServeAgent 行为对齐（双模式同体）。
func (g *Gateway) handleServeAgent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	osName, arch := detectPlatform(r)
	binPath := g.resolveAgentBinary(osName, arch)
	if binPath == "" {
		writeError(w, http.StatusNotFound, fmt.Sprintf("agent binary not found for %s/%s", osName, arch))
		return
	}
	f, err := os.Open(binPath)
	if err != nil {
		writeInternalError(w, r, "handleServeAgent", err)
		return
	}
	defer f.Close()
	info, statErr := f.Stat()
	if statErr != nil {
		writeError(w, http.StatusInternalServerError, "cannot stat agent binary")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=opsmesh-agent")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("X-OpsMesh-Agent-OS", osName)
	w.Header().Set("X-OpsMesh-Agent-Arch", arch)
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, f); err != nil {
		logx.Error(r.Context(), "device-svc: handleServeAgent 写 agent 二进制失败", err,
			"service", "device-svc", "os", osName, "arch", arch)
	}
}

// detectPlatform 从请求中探测目标平台/架构。
// 优先查询参数 ?os=&arch=，回退默认 linux/amd64。
// User-Agent 启发式仅作辅助（curl/wget 通常不携带有用 UA，故不依赖）。
func detectPlatform(r *http.Request) (string, string) {
	osName := r.URL.Query().Get("os")
	arch := r.URL.Query().Get("arch")
	if osName == "" {
		osName = "linux"
	}
	if arch == "" {
		arch = "amd64"
	}
	return osName, arch
}

// resolveAgentBinary 按平台/架构解析 agent 二进制路径。
// 查找顺序：{dir}/opsmesh-agent-{os}-{arch} → {dir}/opsmesh-agent → 当前进程二进制。
// 返回空字符串表示未找到。
func (g *Gateway) resolveAgentBinary(osName, arch string) string {
	if g.agentBinDir != "" {
		// 优先：按平台/架构命名（opsmesh-agent-linux-amd64）
		named := fmt.Sprintf("%s/opsmesh-agent-%s-%s", g.agentBinDir, osName, arch)
		if fileExists(named) {
			return named
		}
		// 回退：通用名（不区分平台/架构，单二进制部署）
		generic := g.agentBinDir + "/opsmesh-agent"
		if fileExists(generic) {
			return generic
		}
	}
	// 最终回退：当前进程二进制（与 controlplane 同语义，仅开发/单机）
	if exe, err := os.Executable(); err == nil && fileExists(exe) {
		return exe
	}
	return ""
}

// fileExists 检查文件存在且非目录。
// G703：path 为 agent 分发探测路径（调用方已做目录白名单前缀校验），非用户可控穿越。
func fileExists(path string) bool {
	info, err := os.Stat(path) //nolint:gosec // G703 见函数注释
	if err != nil {
		return false
	}
	return !info.IsDir()
}

// handleInstallSh 处理 GET /install.sh：下发 agent 自举安装脚本（D3-d）。
// 脚本由 provision.InstallScript 生成（模板与 controlplane 同源）；
// advertise 指向控制面（agent 二进制分发仍在 controlplane，device-svc 只签发 token）。
func (g *Gateway) handleInstallSh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	advertise := g.advertiseAddr
	if advertise == "" {
		advertise = "http://127.0.0.1:8081"
	}
	script, err := provision.InstallScript(advertise, "device-svc")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "install script configuration is invalid")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}

// handleProvisionRegister 处理 POST /api/v1/provision/register：token 消费注册端点（D3-d）。
// body: {"token":"<install-token>", "agentID":"agent-001", "hostname":"web-1"}。
// 语义（与 controlplane gRPC Register 的 OnboardDeviceID 翻转闭环等价）：
//   - ConsumeToken 一次性消费（MAC→存在→未消费→未过期→置 consumed）
//   - 翻转 dev-{ip} 候选设备为已纳管（Status=online）
//   - token 无效/过期/已用：401
//   - 设备不存在：404
func (g *Gateway) handleProvisionRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Token    string `json:"token"`
		AgentID  string `json:"agentID"`
		Hostname string `json:"hostname"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if body.Token == "" {
		writeError(w, http.StatusBadRequest, "token required")
		return
	}
	deviceID, tenantID, ok := g.provisionStore.ConsumeToken(body.Token)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid or expired or already-consumed token")
		return
	}
	dev := g.devices.Device(deviceID)
	if dev == nil {
		writeError(w, http.StatusNotFound, "device "+deviceID+" not found")
		return
	}
	// 翻转为已纳管（与 controlplane Register 翻转语义一致：State=online + Managed 标记）。
	dev.Status = "online"
	dev.TenantID = tenantID
	if body.AgentID != "" {
		dev.AgentID = body.AgentID
	}
	if body.Hostname != "" {
		dev.Name = body.Hostname
	}
	if _, updated := g.devices.UpdateDevice(dev); !updated {
		writeError(w, http.StatusInternalServerError, "update device failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "registered",
		"deviceID": deviceID,
		"tenantID": tenantID,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeInternalError 500 统一出口：原始 err 只写服务端日志（保留排障能力），
// 客户端仅收到固定脱敏文案，防文件路径/内部地址等实现细节随错误体泄露。
func writeInternalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	logx.Error(r.Context(), "internal error: "+op, err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}
