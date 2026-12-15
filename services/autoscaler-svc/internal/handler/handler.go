package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/version"
	"github.com/Levango7/OpsMesh/services/autoscaler-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/autoscaler-svc/internal/service"
)

// Handler handles HTTP requests for the autoscaler service.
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
// 版本）必须留在租户校验之外，否则探针无租户头会被 403（容器永远 unhealthy）。
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	h.RegisterAPIRoutes(mux)
	h.RegisterInfraRoutes(mux)
}

// RegisterAPIRoutes registers the business routes. 调用方负责在挂载时套上
// tenant.RequireTenant——本函数自身不做租户校验。
func (h *Handler) RegisterAPIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/rules", h.handleRules)
	mux.HandleFunc("/api/v1/rules/", h.handleRuleByID)
	mux.HandleFunc("/api/v1/evaluate", h.handleEvaluate)
	mux.HandleFunc("/api/v1/decisions", h.handleDecisions)
	// 契约约束：聚合层 /api/v1/autoscaler/* 剥域前缀后到 /api/v1/*，
	// 前端 manualScale / cooldowns 两个入口必须在此注册。
	mux.HandleFunc("/api/v1/scale", h.handleScale)
	mux.HandleFunc("/api/v1/cooldowns", h.handleCooldowns)
}

// RegisterInfraRoutes registers the probe/version endpoints.
//
// 这些路由**绝不能**被租户中间件包裹：Docker/compose 与 k8s 探针不带
// X-Tenant-ID，套上 RequireTenant 会让 /health 恒 403，容器永远 unhealthy。
// /api/v1/health 是 TD-77 的历史别名，仍需在租户校验之外可达。
func (h *Handler) RegisterInfraRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/health", h.handleHealth)
	mux.HandleFunc("/ready", h.handleReady)
	mux.HandleFunc("/api/v1/health", h.handleHealth)
	// 版本面（TD-76）：与 controlplane 的 GET /version 对齐。
	mux.HandleFunc("/version", h.handleVersion)
}

// handleReady 报就绪。本服务无外部依赖（Prometheus 是拉取侧依赖，不影响接单），
// 故就绪等价于存活；仍单列一个端点，是为了让探针配置在 12 个服务间可以逐字对齐——
// 统一口径的价值在于「所有服务的 readiness 都指向一个必然存在的路径」。
func (h *Handler) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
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
		"service":   "autoscaler-svc",
		"version":   version.Version,
		"commit":    version.Commit,
		"date":      version.Date,
		"goVersion": runtime.Version(),
		"goos":      runtime.GOOS,
		"goarch":    runtime.GOARCH,
	})
}

func (h *Handler) handleRules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createRule(w, r)
	case http.MethodGet:
		h.listRules(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) handleRuleByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/rules/")
	if id == "" {
		writeError(w, http.StatusBadRequest, "rule ID required")
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.updateRule(w, r, id)
	case http.MethodDelete:
		h.deleteRule(w, r, id)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) createRule(w http.ResponseWriter, r *http.Request) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	rule, err := decodeScaleRule(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	rule.TenantID = tid // 归属以网关注入为准（请求体 tenantId 不作信任来源）
	created, err := h.svc.CreateRule(r.Context(), rule)
	if err != nil {
		// 服务层用 %w 包装 ErrRuleInvalid，必须 errors.Is 而非 ==。
		if errors.Is(err, service.ErrRuleInvalid) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeInternalError(w, r, "createRule", err)
		return
	}

	writeJSON(w, http.StatusCreated, created)
}

// decodeScaleRule 兼容两种创建请求体：
//  1. 前端简化结构 {name,metric,threshold,minReplicas,maxReplicas,cooldown}——
//     threshold 同时作 scaleUp/scaleDown 阈值，cooldown（秒）同时作
//     cooldownUp/cooldownDown，deployment/namespace 缺省 "default"，
//     enabled 缺省为 true（否则规则创建后不出现在评估里）；
//  2. 后端原始 ScaleRule 结构（deployment/namespace/scaleUpThreshold 等）。
//
// 约束：简化结构不区分升降阈值，因此 scaleDownThreshold 取 threshold-1
// 满足 AddRule 的 scaleUpThreshold > scaleDownThreshold 校验。
func decodeScaleRule(body io.Reader) (*models.ScaleRule, error) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(body).Decode(&raw); err != nil {
		return nil, err
	}

	if len(raw) == 0 {
		return nil, errors.New("empty request body")
	}

	rule := &models.ScaleRule{}
	// 两层 decode：先按完整 ScaleRule 尝试（旧结构照常支持）。
	full, _ := json.Marshal(raw)
	if err := json.Unmarshal(full, rule); err != nil {
		return nil, err
	}

	// 简化结构字段覆盖：threshold / cooldown 优先映射到双阈值/双冷却。
	if v, ok := raw["threshold"]; ok {
		var threshold float64
		if err := json.Unmarshal(v, &threshold); err == nil {
			rule.ScaleUpThreshold = threshold
			if rule.ScaleDownThreshold == 0 {
				rule.ScaleDownThreshold = threshold - 1
			}
		}
	}
	if v, ok := raw["cooldown"]; ok {
		var cooldown float64
		if err := json.Unmarshal(v, &cooldown); err == nil {
			d := time.Duration(cooldown * float64(time.Second))
			rule.CooldownUp = d
			rule.CooldownDown = d
		}
	}
	if rule.Deployment == "" {
		rule.Deployment = "default"
	}
	if rule.Namespace == "" {
		rule.Namespace = "default"
	}
	// 简化结构无 enabled 字段时默认启用。
	if _, ok := raw["enabled"]; !ok {
		rule.Enabled = true
	}

	return rule, nil
}

func (h *Handler) listRules(w http.ResponseWriter, r *http.Request) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	rules, err := h.svc.ListRules(r.Context(), tid)
	if err != nil {
		writeInternalError(w, r, "listRules", err)
		return
	}

	writeJSON(w, http.StatusOK, rules)
}

func (h *Handler) updateRule(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	var rule models.ScaleRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rule.ID = id

	updated, err := h.svc.UpdateRule(r.Context(), &rule, tid)
	if err != nil {
		if err == service.ErrRuleNotFound {
			writeError(w, http.StatusNotFound, "rule not found")
			return
		}
		if err == service.ErrRuleInvalid {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeInternalError(w, r, "updateRule", err)
		return
	}

	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) deleteRule(w http.ResponseWriter, r *http.Request, id string) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteRule(r.Context(), id, tid); err != nil {
		if err == service.ErrRuleNotFound {
			writeError(w, http.StatusNotFound, "rule not found")
			return
		}
		writeInternalError(w, r, "deleteRule", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleEvaluate(w http.ResponseWriter, r *http.Request) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req models.EvaluateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	resp, err := h.svc.Evaluate(r.Context(), req.RuleID, tid)
	if err != nil {
		writeInternalError(w, r, "handleEvaluate", err)
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleDecisions(w http.ResponseWriter, r *http.Request) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	decisions := h.svc.GetDecisions(r.Context(), tid)
	writeJSON(w, http.StatusOK, decisions)
}

// handleScale 手动扩缩容（前端契约：POST /api/v1/autoscaler/scale，经聚合层
// 剥域前缀后到 /api/v1/scale，请求体 {target,replicas,reason}，响应 {status,message}）。
func (h *Handler) handleScale(w http.ResponseWriter, r *http.Request) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req service.ScaleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	resp, err := h.svc.Scale(r.Context(), &req, tid)
	if err != nil {
		// 服务层用 %w 包装 ErrRuleInvalid，必须 errors.Is 而非 ==。
		if errors.Is(err, service.ErrRuleInvalid) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeInternalError(w, r, "handleScale", err)
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

// handleCooldowns 冷却状态查询（前端契约：GET /api/v1/autoscaler/cooldowns →
// /api/v1/cooldowns，响应 {cooldowns:[{ruleId,ruleName,remaining,expiresAt}]}）。
func (h *Handler) handleCooldowns(w http.ResponseWriter, r *http.Request) {
	tid, ok := tenantFromRequest(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"cooldowns": h.svc.GetCooldowns(r.Context(), tid),
	})
}

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// tenantFromRequest 取租户：网关注入的 X-Tenant-ID（缺失即 401，不兜底 default）。
// 扩缩容规则/决策是租户级数据（D4 / issue #27 裁决②）。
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

// writeInternalError 500 统一出口：原始 err 只写服务端日志（保留排障能力），
// 客户端仅收到固定脱敏文案，防内部实现细节随错误体泄露。
func writeInternalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	logx.Error(r.Context(), "internal error: "+op, err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}
