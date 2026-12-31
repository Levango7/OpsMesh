package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Levango7/OpsMesh/internal/logx"
	pkgmetrics "github.com/Levango7/OpsMesh/pkg/metrics"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/services/gpu-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/gpu-svc/internal/service"
)

// Handler handles HTTP requests for the GPU service.
type Handler struct {
	svc *service.Service
}

// NewHandler creates a new HTTP handler.
func NewHandler(svc *service.Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers all HTTP routes.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	// GPU Node Management
	mux.HandleFunc("/api/v1/gpu/nodes", h.handleNodes)
	mux.HandleFunc("/api/v1/gpu/nodes/", h.handleNodeDetail)

	// GPU Resources
	mux.HandleFunc("/api/v1/gpu/resources", h.handleResources)
	mux.HandleFunc("/api/v1/gpu/resources/per-node", h.handlePerNodeResources)

	// GPU Metrics
	// "/api/v1/gpu/metrics"：前端契约（web/enterprise/src/api/gpu.js）GET query 形态；
	// 尾斜杠子树（/api/v1/gpu/metrics/{nodeID}）为旧路径形态，保留兼容。
	mux.HandleFunc("/api/v1/gpu/metrics", h.handleMetrics)
	mux.HandleFunc("/api/v1/gpu/metrics/", h.handleMetrics)

	// Workload Management
	mux.HandleFunc("/api/v1/gpu/workloads", h.handleWorkloads)
	mux.HandleFunc("/api/v1/gpu/workloads/", h.handleWorkloadDetail)

	// Scheduling
	mux.HandleFunc("/api/v1/gpu/schedule", h.handleSchedule)
	mux.HandleFunc("/api/v1/gpu/schedule/policies", h.handleSchedulePolicies)
	mux.HandleFunc("/api/v1/gpu/schedule/queue", h.handleScheduleQueue)

	// Model Management
	mux.HandleFunc("/api/v1/gpu/models", h.handleModels)
	mux.HandleFunc("/api/v1/gpu/models/", h.handleModelDetail)

	// Quota
	mux.HandleFunc("/api/v1/gpu/quotas", h.handleQuotas)
	mux.HandleFunc("/api/v1/gpu/quotas/", h.handleQuotaDetail)
}

func (h *Handler) handleNodes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var node models.GPUNode
		if err := json.NewDecoder(r.Body).Decode(&node); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		registered, err := h.svc.RegisterNode(&node)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, registered)

	case http.MethodGet:
		nodes := h.svc.ListNodes()
		writeJSON(w, http.StatusOK, nodes)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleNodeDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/gpu/nodes/")
	if path == "" || path == "health" {
		writeError(w, http.StatusBadRequest, "node ID required")
		return
	}

	// Handle /api/v1/gpu/nodes/{id}/health
	if strings.HasSuffix(path, "/health") {
		id := strings.TrimSuffix(path, "/health")
		health, err := h.svc.GetNodeHealth(id)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, health)
		return
	}

	id := path
	switch r.Method {
	case http.MethodGet:
		node, err := h.svc.GetNode(id)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, node)

	case http.MethodPut:
		var node models.GPUNode
		if err := json.NewDecoder(r.Body).Decode(&node); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		node.ID = id
		updated, err := h.svc.UpdateNode(&node)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)

	case http.MethodDelete:
		if err := h.svc.UnregisterNode(id); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleResources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	summary := h.svc.GetResourceSummary()
	writeJSON(w, http.StatusOK, summary)
}

func (h *Handler) handlePerNodeResources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	resources := h.svc.GetNodeResources()
	writeJSON(w, http.StatusOK, resources)
}

func (h *Handler) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// 前端契约：nodeId 取 query 参数（web/enterprise/src/api/gpu.js getJSON('/gpu/metrics', {nodeId, range})）。
	query := r.URL.Query()
	nodeID := query.Get("nodeId")
	if nodeID == "" {
		nodeID = query.Get("node_id")
	}
	if nodeID == "" {
		// 旧路径形态 /api/v1/gpu/metrics/{nodeID}
		nodeID = strings.TrimPrefix(r.URL.Path, "/api/v1/gpu/metrics/")
	}
	// range 参数当前后端指标仅为即时采集快照，无时间序列，忽略透传不报错。
	gpuCount := 4
	if gc := query.Get("gpu_count"); gc != "" {
		if n, err := strconv.Atoi(gc); err == nil {
			gpuCount = n
		}
	}
	m, err := h.svc.GetGPUMetrics(nodeID, gpuCount)
	if err != nil {
		writeInternalError(w, r, "handleMetrics", err)
		return
	}
	// 前端消费 {metrics: [...]}（stores/gpu.js fetchMetrics），首元素为节点级聚合。
	writeJSON(w, http.StatusOK, map[string][]*models.GPUMetrics{"metrics": {m}})
}

func (h *Handler) handleWorkloads(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		wl, err := decodeWorkload(body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		// 租户作用域以已验签上下文租户为准（Finding A）：body 自报仅无身份兼容，冲突 403；
		// 前端契约不发 tenant 字段时正文为空，落到上下文租户（无上下文兼容原 header/default）。
		tenantID, ok := requestTenantID(w, r, wl.TenantID)
		if !ok {
			return
		}
		if tenantID == "" {
			tenantID = tenantFromRequest(r)
		}
		wl.TenantID = tenantID
		submitted, err := h.svc.SubmitWorkload(wl)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, submitted)

	case http.MethodGet:
		status := r.URL.Query().Get("status")
		workloads := h.svc.ListWorkloads(status)
		// 已验签上下文租户存在时只返回本租户负载。
		if ctxTenant, err := tenant.TenantIDFromContext(r.Context()); err == nil && ctxTenant != "" {
			filtered := make([]*models.Workload, 0, len(workloads))
			for _, wl := range workloads {
				if wl != nil && tenant.SameTenant(ctxTenant, wl.TenantID) {
					filtered = append(filtered, wl)
				}
			}
			workloads = filtered
		}
		writeJSON(w, http.StatusOK, workloads)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleWorkloadDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/gpu/workloads/")

	// Handle /api/v1/gpu/workloads/{id}/scale
	if strings.HasSuffix(path, "/scale") {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		id := strings.TrimSuffix(path, "/scale")
		wl, getErr := h.svc.GetWorkload(id)
		if getErr != nil {
			writeError(w, http.StatusNotFound, getErr.Error())
			return
		}
		if !authorizeTenant(w, r, wl.TenantID) {
			return
		}
		var req struct {
			Replicas int `json:"replicas"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := h.svc.ScaleWorkload(id, req.Replicas); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	id := path
	switch r.Method {
	case http.MethodGet:
		wl, err := h.svc.GetWorkload(id)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if !authorizeTenant(w, r, wl.TenantID) {
			return
		}
		writeJSON(w, http.StatusOK, wl)

	case http.MethodPut:
		existing, getErr := h.svc.GetWorkload(id)
		if getErr != nil {
			writeError(w, http.StatusNotFound, getErr.Error())
			return
		}
		if !authorizeTenant(w, r, existing.TenantID) {
			return
		}
		var wl models.Workload
		if err := json.NewDecoder(r.Body).Decode(&wl); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		tenantID, ok := requestTenantID(w, r, wl.TenantID)
		if !ok {
			return
		}
		wl.ID = id
		if tenantID != "" {
			wl.TenantID = tenantID
		} else {
			wl.TenantID = existing.TenantID
		}
		updated, err := h.svc.UpdateWorkload(&wl)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)

	case http.MethodDelete:
		existing, getErr := h.svc.GetWorkload(id)
		if getErr != nil {
			writeError(w, http.StatusNotFound, getErr.Error())
			return
		}
		if !authorizeTenant(w, r, existing.TenantID) {
			return
		}
		if err := h.svc.CancelWorkload(id); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleSchedule(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	results := h.svc.TriggerScheduling()
	writeJSON(w, http.StatusOK, results)
}

func (h *Handler) handleSchedulePolicies(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		policies := h.svc.GetSchedulingPolicies()
		writeJSON(w, http.StatusOK, policies)

	case http.MethodPut:
		var policies []models.SchedulingPolicy
		if err := json.NewDecoder(r.Body).Decode(&policies); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := h.svc.SetSchedulingPolicies(policies); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		w.WriteHeader(http.StatusOK)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleScheduleQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	queue := h.svc.GetScheduleQueue()
	// 已验签上下文租户存在时，响应只返回本租户待调度负载（队列深度指标仍统计全局）。
	responseQueue := queue
	if ctxTenant, err := tenant.TenantIDFromContext(r.Context()); err == nil && ctxTenant != "" {
		filtered := make([]*models.Workload, 0, len(queue))
		for _, wl := range queue {
			if wl != nil && tenant.SameTenant(ctxTenant, wl.TenantID) {
				filtered = append(filtered, wl)
			}
		}
		responseQueue = filtered
	}
	// 队列深度顺手记成 gauge（business_metrics{name="gpu_queue_depth"}）。
	//
	// 为什么在这儿更新：gpu-svc 没有后台循环，而这是唯一能拿到 pending 数量的地方；
	// 采集侧（Prometheus 抓取 /metrics）与读队列是同一条链路上的事，不需要为此起 goroutine。
	// 注意 deploy/k8s/hpa/gpu-svc-hpa.yaml 引用的必须是**已产出的**指标名——
	// 它此前写的是 opsmesh_gpu_queue_depth，全仓零命中，那条 HPA 因此永远拿不到目标值。
	pkgmetrics.SetBusinessMetric("gpu_queue_depth", float64(len(queue)), nil)
	writeJSON(w, http.StatusOK, responseQueue)
}

func (h *Handler) handleModels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		// 前端契约：{name,nodeId}（web/enterprise/src/api/gpu.js pullGpuModel），
		// nodeId 需带入返回的模型对象，禁止丢弃。
		var req struct {
			Name   string `json:"name"`
			NodeID string `json:"nodeId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		model, err := h.svc.PullModel(req.Name)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.NodeID != "" {
			model.NodeID = req.NodeID
		}
		writeJSON(w, http.StatusCreated, model)

	case http.MethodGet:
		models := h.svc.ListModels()
		writeJSON(w, http.StatusOK, models)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleModelDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/gpu/models/")

	// Handle /api/v1/gpu/models/{name}/serve
	if strings.HasSuffix(path, "/serve") {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		name := strings.TrimSuffix(path, "/serve")
		var req struct {
			NodeID   string `json:"node_id"`
			Port     int    `json:"port"`
			Replicas int    `json:"replicas"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		model, err := h.svc.ServeModel(name, req.NodeID, req.Port, req.Replicas)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, model)
		return
	}

	// Handle /api/v1/gpu/models/{name}/status
	if strings.HasSuffix(path, "/status") {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		name := strings.TrimSuffix(path, "/status")
		status, err := h.svc.GetModelStatus(name)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, status)
		return
	}

	name := path
	switch r.Method {
	case http.MethodDelete:
		if err := h.svc.RemoveModel(name); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleQuotas(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		quotas := h.svc.ListQuotas()
		// 已验签上下文租户存在时只返回本租户配额。
		if ctxTenant, err := tenant.TenantIDFromContext(r.Context()); err == nil && ctxTenant != "" {
			filtered := make([]*models.GPUQuota, 0, len(quotas))
			for _, q := range quotas {
				if q != nil && tenant.SameTenant(ctxTenant, q.TenantID) {
					filtered = append(filtered, q)
				}
			}
			quotas = filtered
		}
		writeJSON(w, http.StatusOK, quotas)

	case http.MethodPost:
		var q models.GPUQuota
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		tenantID, ok := requestTenantID(w, r, q.TenantID)
		if !ok {
			return
		}
		if tenantID != "" {
			q.TenantID = tenantID
		}
		if err := h.svc.SetQuota(&q); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, q)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleQuotaDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tenantID, ok := requestTenantID(w, r, strings.TrimPrefix(r.URL.Path, "/api/v1/gpu/quotas/"))
	if !ok {
		return
	}
	usage, err := h.svc.GetQuotaUsage(tenantID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

// requestTenantID 解析请求租户作用域（Finding A）：已验签上下文租户优先，
// query/body/path 自报值仅在无上下文身份时兼容，与上下文租户冲突返回 403。
func requestTenantID(w http.ResponseWriter, r *http.Request, selfReported string) (string, bool) {
	tid, err := tenant.RequestTenant(r.Context(), selfReported)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return "", false
	}
	return tid, true
}

// authorizeTenant 校验按 ID 访问的负载租户是否对当前上下文可见。
func authorizeTenant(w http.ResponseWriter, r *http.Request, resourceTenant string) bool {
	if !tenant.AuthorizedTenant(r.Context(), resourceTenant) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// workloadCreateRequest 是前端创建负载的 camelCase 契约形态
// （web/enterprise/src/api/gpu.js createGpuWorkload 发 {name,type,model,gpuCount,nodeId}）。
type workloadCreateRequest struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Model    string `json:"model"`
	GPUCount int    `json:"gpuCount"`
	NodeID   string `json:"nodeId"`
	TenantID string `json:"tenantId"`
}

// tenantFromRequest extracts the tenant ID injected by the upstream gateway.
func tenantFromRequest(r *http.Request) string {
	if tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tid != "" {
		return tid
	}
	return "default"
}

// decodeWorkload 兼容解析两种负载创建请求体：
// 前端 camelCase（gpuCount/nodeId/model/tenantId）与旧 snake_case（models.Workload JSON 形态）。
// 约束：前端形态的 gpu_request 不在请求体中，必须由顶层 camelCase 字段映射，避免零值负载入库。
func decodeWorkload(body []byte) (*models.Workload, error) {
	wl := &models.Workload{}
	if err := json.Unmarshal(body, wl); err != nil {
		return nil, err
	}

	var cr workloadCreateRequest
	if err := json.Unmarshal(body, &cr); err != nil {
		return nil, err
	}

	if cr.GPUCount > 0 {
		wl.GPURequest.Count = cr.GPUCount
	}
	if cr.TenantID != "" {
		wl.TenantID = cr.TenantID
	}
	if cr.Model != "" {
		wl.ModelName = cr.Model
	}
	if cr.NodeID != "" {
		if len(wl.NodeIDs) == 0 {
			wl.NodeIDs = []string{cr.NodeID}
		}
	}
	return wl, nil
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeInternalError 500 统一出口：原始 err 只写服务端日志（保留排障能力），
// 客户端仅收到固定脱敏文案，防内部实现细节随错误体泄露。
func writeInternalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	logx.Error(r.Context(), "internal error: "+op, err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}
