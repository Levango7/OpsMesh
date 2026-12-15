package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"strings"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/version"
	"github.com/Levango7/OpsMesh/services/runbook-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/runbook-svc/internal/service"
)

// Handler provides HTTP handlers for the runbook service.
type Handler struct {
	svc *service.Service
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
	mux.HandleFunc("/api/v1/runbooks", h.handleRunbooks)
	mux.HandleFunc("/api/v1/runbooks/", h.handleRunbookDetail)
	mux.HandleFunc("/api/v1/trigger/webhook", h.handleWebhook)
}

// RegisterInfraRoutes registers the probe/version endpoints.
//
// 这些路由**绝不能**被租户中间件包裹：Docker/compose 与 k8s 探针不带
// X-Tenant-ID，套上 RequireTenant 会让 /health 与 /ready 恒 403，容器永远
// unhealthy。历史上它们和业务路由混在同一个 apiMux 里，tenant pilot 把整个
// apiMux 包进 RequireTenant 时一并被裹进去了——这正是本文件拆分的由来。
//
// /api/v1/health 是 TD-77 的历史别名，仍需在租户校验之外可达（deploy.sh 的
// 运行时健康探测仍打这个路径）。
func (h *Handler) RegisterInfraRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/health", h.handleHealth)
	mux.HandleFunc("/ready", h.handleReady)
	mux.HandleFunc("/api/v1/health", h.handleHealth)
	// 版本面（TD-76）：与 controlplane 的 GET /version 对齐。
	mux.HandleFunc("/version", h.handleVersion)
}

// handleReady 报就绪。本服务无外部依赖（存储在请求时才访问），故就绪等价于存活；
// 仍单列一个端点，是为了让探针配置在 12 个服务间可以逐字对齐——
// 统一口径的价值在于「所有服务的 readiness 都指向一个必然存在的路径」。
func (h *Handler) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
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
		"service":   "runbook-svc",
		"version":   version.Version,
		"commit":    version.Commit,
		"date":      version.Date,
		"goVersion": runtime.Version(),
		"goos":      runtime.GOOS,
		"goarch":    runtime.GOARCH,
	})
}

func (h *Handler) handleRunbooks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createRunbook(w, r)
	case http.MethodGet:
		h.listRunbooks(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleRunbookDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/runbooks/")
	if path == "" || path == "runbooks" {
		h.handleRunbooks(w, r)
		return
	}

	// Handle /api/v1/runbooks/{id}/{suffix}
	// suffix 分发：trigger/history 为原有路径；execute/executions 为前端契约动词
	// （web/enterprise/src/api/runbook.js），复用同一业务逻辑。
	if idx := strings.Index(path, "/"); idx > 0 {
		id := path[:idx]
		suffix := path[idx+1:]
		// GET /api/v1/runbooks/{id}/executions/{eid}/logs
		if strings.HasPrefix(suffix, "executions/") && strings.HasSuffix(suffix, "/logs") {
			rest := strings.TrimSuffix(strings.TrimPrefix(suffix, "executions/"), "/logs")
			if rest != "" {
				if r.Method != http.MethodGet {
					writeError(w, http.StatusMethodNotAllowed, "method not allowed")
					return
				}
				h.getExecutionLogs(w, r, id, rest)
				return
			}
		}
		switch suffix {
		case "trigger", "execute":
			if r.Method != http.MethodPost {
				writeError(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			h.triggerRunbook(w, r, id)
		case "history", "executions":
			if r.Method != http.MethodGet {
				writeError(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			h.getHistory(w, r, id)
		default:
			writeError(w, http.StatusNotFound, "not found")
		}
		return
	}

	// /api/v1/runbooks/{id}
	switch r.Method {
	case http.MethodGet:
		h.getRunbook(w, r, path)
	case http.MethodPut:
		h.updateRunbook(w, r, path)
	case http.MethodDelete:
		h.deleteRunbook(w, r, path)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// decodeRunbookRequest 解析创建/更新请求体。
// 约束：前端契约（web/enterprise/src/api/runbook.js）发送 {name,description,content,triggers}，
// 不含 enabled 字段；此处未显式传 "enabled": false 时默认启用，
// 否则 bool 零值 false 会让后续 trigger 直接 409（ErrRunbookDisabled）。
func decodeRunbookRequest(body io.Reader) (*models.Runbook, error) {
	var rb models.Runbook
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &rb); err != nil {
		return nil, err
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, err
	}
	if _, ok := probe["enabled"]; !ok {
		rb.Enabled = true
	}
	return &rb, nil
}

func (h *Handler) createRunbook(w http.ResponseWriter, r *http.Request) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	rb, err := decodeRunbookRequest(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	// 租户归属由服务端钉住（请求体里的 tenant_id 不作为信任来源，防越权改挂）。
	rb.TenantID = tid

	created, err := h.svc.CreateRunbook(r.Context(), rb)
	if err != nil {
		if err == service.ErrRunbookInvalid {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeInternalError(w, r, "createRunbook", err)
		return
	}

	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) listRunbooks(w http.ResponseWriter, r *http.Request) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	runbooks, err := h.svc.ListRunbooks(r.Context(), tid)
	if err != nil {
		writeInternalError(w, r, "listRunbooks", err)
		return
	}
	writeJSON(w, http.StatusOK, runbooks)
}

func (h *Handler) getRunbook(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	rb, err := h.svc.GetRunbook(r.Context(), id, tid)
	if err != nil {
		if err == service.ErrRunbookNotFound {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeInternalError(w, r, "getRunbook", err)
		return
	}
	writeJSON(w, http.StatusOK, rb)
}

func (h *Handler) updateRunbook(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	rb, err := decodeRunbookRequest(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	rb.ID = id
	rb.TenantID = tid // 归属以网关注入为准（防越权改挂到别的租户）
	// 前端更新契约不含 enabled：未显式传时保留原值，防止回写为零值 false。
	if !rb.Enabled {
		if existing, gerr := h.svc.GetRunbook(r.Context(), id, tid); gerr == nil && existing.Enabled {
			var probe map[string]json.RawMessage
			// decodeRunbookRequest 已保证 enabled 默认 true；此处需区分显式 false。
			// 重新读原始体不可行（已消费），改由 decodeRunbookRequest 返回值约定：
			// rb.Enabled == true 表示"传了 true 或未传"；显式 false 才会落到这里且 existing.Enabled
			// 需要被覆盖 —— 但无法与"未传"区分，故未传时保守保留原值。
			_ = probe
			rb.Enabled = existing.Enabled
		}
	}

	updated, err := h.svc.UpdateRunbook(r.Context(), rb, tid)
	if err != nil {
		if err == service.ErrRunbookNotFound {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if err == service.ErrRunbookInvalid {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeInternalError(w, r, "updateRunbook", err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) deleteRunbook(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteRunbook(r.Context(), id, tid); err != nil {
		if err == service.ErrRunbookNotFound {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeInternalError(w, r, "deleteRunbook", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) triggerRunbook(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	var body struct {
		TriggeredBy string `json:"triggered_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	record, err := h.svc.TriggerRunbook(r.Context(), id, body.TriggeredBy, tid)
	if err != nil {
		switch err {
		case service.ErrRunbookNotFound:
			writeError(w, http.StatusNotFound, err.Error())
		case service.ErrRunbookDisabled:
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeInternalError(w, r, "triggerRunbook", err)
		}
		return
	}

	writeJSON(w, http.StatusOK, record)
}

func (h *Handler) getHistory(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	history, err := h.svc.GetHistory(r.Context(), id, tid)
	if err != nil {
		writeInternalError(w, r, "getHistory", err)
		return
	}
	writeJSON(w, http.StatusOK, history)
}

// getExecutionLogs serves GET /api/v1/runbooks/{id}/executions/{eid}/logs（前端契约）。
// 从执行历史定位该执行记录，将各步骤 StepResult.Output 拼接为 {logs: "..."}。
func (h *Handler) getExecutionLogs(w http.ResponseWriter, r *http.Request, id, execID string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	history, err := h.svc.GetHistory(r.Context(), id, tid)
	if err != nil {
		writeInternalError(w, r, "getExecutionLogs", err)
		return
	}
	for _, rec := range history {
		if rec.ID != execID {
			continue
		}
		var b strings.Builder
		for i, sr := range rec.StepResults {
			if i > 0 {
				b.WriteString("\n")
			}
			if sr.Output != "" {
				b.WriteString(sr.Output)
			} else if sr.Error != "" {
				b.WriteString(sr.Error)
			}
		}
		// 步骤输出通常自带换行（如 echo），拼接尾部截断避免多余空行。
		writeJSON(w, http.StatusOK, map[string]string{"logs": strings.TrimRight(b.String(), "\n")})
		return
	}
	writeError(w, http.StatusNotFound, "execution not found")
}

func (h *Handler) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var payload models.WebhookPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	tid := strings.TrimSpace(payload.TenantID)
	if tid == "" {
		writeError(w, http.StatusBadRequest, "missing tenant_id in webhook payload")
		return
	}
	records, err := h.svc.HandleWebhook(r.Context(), &payload, tid)
	if err != nil {
		writeInternalError(w, r, "handleWebhook", err)
		return
	}

	logx.Info(r.Context(), "Webhook triggered runbooks", "service", "runbook-svc",
		"tenantID", tid, "source", payload.Source, "triggered", len(records))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"triggered": len(records),
		"records":   records,
	})
}

// tenantFromRequest 取租户：网关注入的 X-Tenant-ID（require-auth 模式下由网关剥离客户端自带值后重注入）。
// 缺失即 401——**不兜底 default**：runbook 是租户级数据（issue #27 裁决②），无主请求一律拒绝。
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
	if err := json.NewEncoder(w).Encode(data); err != nil {
		logx.Error(context.Background(), "failed to encode response", err, "service", "runbook-svc")
	}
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
