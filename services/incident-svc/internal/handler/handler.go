package handler

import (
	"encoding/json"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/version"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/service"
)

// Handler provides HTTP handlers for the incident service.
type Handler struct {
	svc *service.Service
	// aiopsEnabled AI 候选标注总开关（AI-03/AI-04/AI-06，见
	// aiops_candidates.go）：缺省 false，行为与未接线时逐字节一致。
	aiopsEnabled bool
}

// NewHandler creates a new Handler.
func NewHandler(svc *service.Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers all HTTP routes (business + infra).
//
// 便捷入口：测试与单 mux 场景直接用它。生产装配必须用 RegisterAPIRoutes +
// RegisterInfraRoutes 分开挂载——业务路由经 RequireTenant，infra 路由（探针/
// 版本）必须留在租户校验之外，否则 kubelet/健康检查无租户头会被 403。
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	h.RegisterAPIRoutes(mux)
	h.RegisterInfraRoutes(mux)
}

// RegisterAPIRoutes registers the business routes. 调用方负责在挂载时套上
// tenant.RequireTenant——本函数自身不做租户校验。
func (h *Handler) RegisterAPIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/incidents", h.handleIncidents)
	mux.HandleFunc("/api/v1/incidents/", h.handleIncidentDetail)
	mux.HandleFunc("/api/v1/alerts/ingest", h.handleAlertIngest)
	mux.HandleFunc("/api/v1/metrics/response", h.handleMetrics)
	// 契约约束：前端只走 /api/v1/incidents/* 子树（聚合层代理边界），
	// GET /incidents/metrics 必须在此子树内提供；/api/v1/metrics/response
	// 在子树外，前端不可达。
	mux.HandleFunc("/api/v1/incidents/metrics", h.handleIncidentsMetrics)
}

// RegisterInfraRoutes registers the probe/version endpoints.
//
// 这些路由**绝不能**被租户中间件包裹：Docker/compose 与 k8s 探针不带
// X-Tenant-ID，套上 RequireTenant 会让 /health 恒 403，容器永远 unhealthy。
// 历史上它们和业务路由混在同一个 apiMux 里，tenant pilot 把整个 apiMux 包进
// RequireTenant 时一并被裹进去了——这正是本文件拆分的由来。
//
// /api/v1/health 是 TD-77 的历史别名，仍需在租户校验之外可达（deploy.sh 的
// 运行时健康探测仍打这个路径）。/ready 由 cmd 层注册，同样留在外层 mux。
func (h *Handler) RegisterInfraRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/health", h.handleHealth)
	mux.HandleFunc("/api/v1/health", h.handleHealth)
	// 版本面（TD-76）：与 controlplane 的 GET /version 对齐。
	mux.HandleFunc("/version", h.handleVersion)
}

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleVersion 报构建信息（TD-76）：与 controlplane 的 GET /version 对齐——
// 不 exec 进容器即可确认实例版本。Dockerfile.service 的 -ldflags
// -X internal/version.Version 注入此前是死注入（服务二进制不引用
// internal/version，链接器无符号可改）；本端点使其生效。
func (h *Handler) handleVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"service":   "incident-svc",
		"version":   version.Version,
		"commit":    version.Commit,
		"date":      version.Date,
		"goVersion": runtime.Version(),
		"goos":      runtime.GOOS,
		"goarch":    runtime.GOARCH,
	})
}

func (h *Handler) handleIncidents(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createIncident(w, r)
	case http.MethodGet:
		h.listIncidents(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleIncidentDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/incidents/")
	if path == "" || path == "incidents" {
		h.handleIncidents(w, r)
		return
	}

	parts := strings.SplitN(path, "/", 2)
	id := parts[0]

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			h.getIncident(w, r, id)
		case http.MethodPut:
			h.updateIncident(w, r, id)
		case http.MethodDelete:
			h.deleteIncident(w, r, id)
		default:
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}

	sub := parts[1]
	switch sub {
	case "events":
		switch r.Method {
		case http.MethodPost:
			h.addTimelineEvent(w, r, id)
		default:
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	case "timeline":
		switch r.Method {
		case http.MethodGet:
			h.getTimeline(w, r, id)
		case http.MethodPost:
			// 契约约束：前端 POST timeline 发 {type,content}，写路径与
			// POST {id}/events 复用同一逻辑。
			h.addTimelineEvent(w, r, id)
		default:
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	case "resolve":
		switch r.Method {
		case http.MethodPost:
			h.resolveIncident(w, r, id)
		default:
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	case "close":
		switch r.Method {
		case http.MethodPost:
			h.closeIncident(w, r, id)
		default:
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	case "postmortem":
		switch r.Method {
		case http.MethodGet:
			h.getPostmortem(w, r, id)
		case http.MethodPost:
			// 契约约束：前端 generatePostmortem 调 POST {id}/postmortem，
			// 与 GET 复用同一生成逻辑。
			h.getPostmortem(w, r, id)
		default:
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (h *Handler) createIncident(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Severity    string   `json:"severity"`
		Assignee    string   `json:"assignee"`
		DeviceIDs   []string `json:"device_ids"`
		// OccurredAt 最早已知故障发生时刻（RFC3339，如触发告警的 fired_at）；
		// 提供时计入 MTTD 统计，缺省表示未知。
		OccurredAt string `json:"occurred_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	severity := models.Severity(req.Severity)
	if severity == "" {
		severity = models.SeverityMedium
	}

	in := service.CreateIncidentInput{
		Title:       req.Title,
		Description: req.Description,
		Severity:    severity,
		DeviceIDs:   req.DeviceIDs,
	}
	if req.OccurredAt != "" {
		t, err := time.Parse(time.RFC3339, req.OccurredAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "occurred_at must be RFC3339")
			return
		}
		in.OccurredAt = &t
	}

	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	inc, err := h.svc.CreateIncident(in, tid)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 契约约束：前端创建表单带 assignee，创建成功后落库（CreateIncident 签名
	// 不变，经 UpdateIncident 持久化到同一模型）。
	if req.Assignee != "" {
		inc.Assignee = req.Assignee
		if updated, err := h.svc.UpdateIncident(inc.ID, "", "", req.Assignee, "", tid); err == nil {
			inc = updated
		}
	}

	writeJSON(w, http.StatusCreated, inc)
}

func (h *Handler) listIncidents(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	severity := r.URL.Query().Get("severity")

	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	incidents := h.svc.ListIncidents(status, models.Severity(severity), tid)
	// 空列表必须序列化为 [] 而非 null：nil 切片直出 JSON 是 null，前端列表
	// v-for/.map() 会炸。转正运行时验收（2026-10-03）实测发现——其余域
	// （gpu/runbook/autoscaler）空列表都是 []，仅本域返回 null。
	if incidents == nil {
		incidents = []*models.Incident{}
	}
	// AI-03/AI-04/AI-06 候选标注：只写响应副本，未启用时原样返回。
	incidents = h.annotateIncidentAICandidates(r.Context(), incidents)
	writeJSON(w, http.StatusOK, incidents)
}

func (h *Handler) getIncident(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	inc, err := h.svc.GetIncident(id, tid)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	// AI-03/AI-04/AI-06 候选标注：只写响应副本，未启用时原指针原样返回。
	if out := h.annotateIncidentAICandidates(r.Context(), []*models.Incident{inc}); len(out) == 1 {
		inc = out[0]
	}
	writeJSON(w, http.StatusOK, inc)
}

func (h *Handler) updateIncident(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Assignee    string `json:"assignee"`
		Severity    string `json:"severity"`
		Status      string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	if req.Status != "" {
		if _, err := h.svc.UpdateStatus(id, models.IncidentStatus(req.Status), tid); err != nil {
			if err == service.ErrIncidentNotFound {
				writeError(w, http.StatusNotFound, err.Error())
				return
			}
			// 非法状态迁移（如 resolved 回退 detected）按 409 Conflict。
			writeError(w, http.StatusConflict, err.Error())
			return
		}
	}

	inc, err := h.svc.UpdateIncident(id, req.Title, req.Description, req.Assignee, models.Severity(req.Severity), tid)
	if err != nil {
		if err == service.ErrIncidentNotFound {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		// 本次请求刚完成向 resolved/closed 的合法迁移后，服务层对已结案
		// 事件的字段冻结守卫会拒绝空字段更新——此时返回迁移后的最新事件，
		// 而非 409；不带 status 的纯字段更新撞冻结守卫仍按 409。
		if err == service.ErrIncidentResolved && req.Status != "" {
			if cur, gerr := h.svc.GetIncident(id, tid); gerr == nil {
				writeJSON(w, http.StatusOK, cur)
				return
			}
			writeError(w, http.StatusNotFound, service.ErrIncidentNotFound.Error())
			return
		}
		if err == service.ErrIncidentResolved {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, inc)
}

func (h *Handler) deleteIncident(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteIncident(id, tid); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) addTimelineEvent(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Type        string `json:"type"`
		Description string `json:"description"`
		// 契约约束：前端 POST timeline 发 {type,content}，events 路径
		// 发 {type,description}——两个字段名都提取。
		Content string `json:"content"`
		Author  string `json:"author"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	description := req.Description
	if description == "" {
		description = req.Content
	}

	ev, err := h.svc.AddTimelineEvent(id, req.Type, description, req.Author, tid)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, ev)
}

func (h *Handler) getTimeline(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	events, err := h.svc.GetTimeline(id, tid)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (h *Handler) resolveIncident(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Author string `json:"author"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	inc, err := h.svc.ResolveIncident(id, req.Author, tid)
	if err != nil {
		if err == service.ErrIncidentNotFound {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, inc)
}

func (h *Handler) closeIncident(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Author string `json:"author"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	inc, err := h.svc.CloseIncident(id, req.Author, tid)
	if err != nil {
		if err == service.ErrIncidentNotFound {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, inc)
}

func (h *Handler) getPostmortem(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	pm, err := h.svc.GeneratePostmortem(id, tid)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pm)
}

func (h *Handler) handleAlertIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var alert models.Alert
	if err := json.NewDecoder(r.Body).Decode(&alert); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	// 租户口径（issue #27 裁决②）：ingest 的租户由**上游客体**携带（推送方知道这条告警属于谁）；
	// 若上游暂未带，则回退到网关注入的 X-Tenant-ID；两者都没有 ⇒ 400（不落无主数据）。
	tid := strings.TrimSpace(alert.TenantID)
	if tid == "" {
		if hdr, ok := tenantFromRequest(w, r); ok {
			tid = hdr
		} else {
			writeError(w, http.StatusBadRequest, "missing tenant_id in alert payload")
			return
		}
	}
	inc, err := h.svc.IngestAlert(&alert, tid)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, inc)
}

func (h *Handler) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	metrics := h.svc.GetResponseMetrics(tid)
	writeJSON(w, http.StatusOK, metrics)
}

// handleIncidentsMetrics 前端 GET /incidents/metrics 的契约形状：
// {mttd,mttr,total,open,resolved}（stores/incident.test.js 的 mock 即此形状，
// views 读 data.mttd/data.mttr；内部命名与 /metrics/response 保持不变）。
func (h *Handler) handleIncidentsMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	m := h.svc.GetResponseMetrics(tid)
	open := m.ActiveIncidents
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"mttd":     m.AvgMTTD.String(),
		"mttr":     m.AvgMTTR.String(),
		"total":    m.TotalIncidents,
		"open":     open,
		"resolved": m.ResolvedIncidents,
	})
}

// tenantFromRequest 取租户：网关注入的 X-Tenant-ID（require-auth 模式下由网关剥离客户端自带值后重注入）。
// 缺失即 401——**不兜底 default**：事件单是租户级数据（issue #27 裁决②），无主请求一律拒绝。
func tenantFromRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
	if tid == "" {
		writeError(w, http.StatusUnauthorized, "missing X-Tenant-ID (tenant context required)")
		return "", false
	}
	return tid, true
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
