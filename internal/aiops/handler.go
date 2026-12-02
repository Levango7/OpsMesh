package aiops

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Levango7/OpsMesh/internal/authctx"
)

// Handler 是 AIOps HTTP 处理器。
// 路由：
//
//	POST /api/v1/aiops/analyze      告警根因分析
//	POST /api/v1/aiops/remediate    生成修复方案
//	POST /api/v1/aiops/remediate-nl 自然语言转结构化任务
//	POST /api/v1/aiops/execute      修复提案预检（不创建任务）
//	POST /api/v1/aiops/propose      提交修复提案为待审批任务
//	GET  /api/v1/aiops/status        引擎状态（启用/模型/统计）
//	GET  /api/v1/aiops/executions    执行历史（最近 100 条）
type Handler struct {
	eng   *Engine
	authz func(w http.ResponseWriter, r *http.Request, perm string) (authctx.Context, bool)
}

// NewHandler 构造 AIOps HTTP 处理器。
func NewHandler(eng *Engine) *Handler {
	return &Handler{eng: eng}
}

// SetAuthorize 设置鉴权回调。
func (h *Handler) SetAuthorize(authz func(w http.ResponseWriter, r *http.Request, perm string) (authctx.Context, bool)) {
	h.authz = authz
}

// RegisterRoutes 注入 AIOps 路由到 mux。
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/aiops/analyze", h.authorize(h.handleAnalyze, "aiops:read", "aiops:write"))
	mux.HandleFunc("/api/v1/aiops/remediate", h.authorize(h.handleRemediate, "aiops:read", "aiops:write"))
	mux.HandleFunc("/api/v1/aiops/remediate-nl", h.authorize(h.handleRemediateNL, "aiops:read", "aiops:write"))
	mux.HandleFunc("/api/v1/aiops/execute", h.authorize(h.handleExecute, "aiops:write", "aiops:write"))
	mux.HandleFunc("/api/v1/aiops/propose", h.authorize(h.handlePropose, "aiops:write", "aiops:write"))
	mux.HandleFunc("/api/v1/aiops/status", h.authorize(h.handleStatus, "aiops:read", "aiops:write"))
	mux.HandleFunc("/api/v1/aiops/executions", h.authorize(h.handleExecutions, "aiops:read", "aiops:read"))
}

func (h *Handler) authorize(fn http.HandlerFunc, readPerm, writePerm string) http.HandlerFunc {
	if h.authz == nil {
		return fn
	}
	return func(w http.ResponseWriter, r *http.Request) {
		perm := readPerm
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			perm = writePerm
		}
		actx, ok := h.authz(w, r, perm)
		if !ok {
			return
		}
		if actx.TenantID != "" && r.Header.Get("X-Tenant-ID") == "" {
			r.Header.Set("X-Tenant-ID", actx.TenantID)
		}
		fn(w, r)
	}
}

func (h *Handler) respondJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) respondError(w http.ResponseWriter, code int, msg string) {
	h.respondJSON(w, code, map[string]string{"error": msg})
}

// handleAnalyze 执行故障根因分析。
// Body: {"alert":{"alertID":"...","deviceID":"...","severity":"critical","metric":"cpu_usage","message":"..."},"metrics":{"cpu":{"usage":95},"memory":{"usage":80}},"logs":[{"level":"ERROR","source":"nginx","message":"connection refused"}]}
func (h *Handler) handleAnalyze(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.respondError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req AlertContext
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	rc, err := h.eng.Analyze(r.Context(), &req)
	if err != nil {
		if err == ErrDisabled {
			h.respondError(w, http.StatusServiceUnavailable, "aiops engine not enabled")
		} else {
			h.respondError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	h.respondJSON(w, http.StatusOK, rc)
}

// handleRemediate 生成修复方案。
// Body: {"rootCause":{"category":"软件","component":"nginx","description":"nginx 进程异常退出","confidence":0.9},"deviceContext":{...},"constraints":{"maxSteps":5,"riskTolerance":"low","requireApproval":true,"timeoutSec":30}}
func (h *Handler) handleRemediate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.respondError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req RemediationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.RootCause == nil {
		h.respondError(w, http.StatusBadRequest, "rootCause is required")
		return
	}

	plan, err := h.eng.GenerateRemediation(r.Context(), &req)
	if err != nil {
		switch {
		case errors.Is(err, ErrDisabled):
			h.respondError(w, http.StatusServiceUnavailable, "aiops engine not enabled")
		case errors.Is(err, ErrAutoExecuteRemoved):
			h.respondJSON(w, http.StatusBadRequest, map[string]interface{}{
				"error":      err.Error(),
				"code":       "auto_execute_removed",
				"replacedBy": "POST /api/v1/aiops/propose",
				"hint":       "AI 只产出提案；修复命令须提交为待审批任务，由管理员在任务审批页批准后执行",
			})
		default:
			h.respondError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	h.respondJSON(w, http.StatusOK, plan)
}

// handleRemediateNL 自然语言转结构化任务。
// Body: {"input":"重启设备 abc 的 nginx 服务","devices":["abc"]}
func (h *Handler) handleRemediateNL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.respondError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var body struct {
		Input   string   `json:"input"`
		Devices []string `json:"devices"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if body.Input == "" {
		h.respondError(w, http.StatusBadRequest, "input is required")
		return
	}

	plan, err := h.eng.NaturalLanguage(r.Context(), body.Input, body.Devices)
	if err != nil {
		if err == ErrDisabled {
			h.respondError(w, http.StatusServiceUnavailable, "aiops engine not enabled")
		} else {
			h.respondError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	h.respondJSON(w, http.StatusOK, plan)
}

// handleExecute 对修复方案做**预检**（不创建任务）。
// Body: {"plan":{...}}
//
// P0-0 / OPS-AI-P0-04：旧的 {"plan":{...},"autoExecute":true} 语义是
// "把模型命令直接变成可被 agent 领取的任务"，该授权已撤销。
// 传 autoExecute=true 会得到**明确错误**（400）而不是静默降级，
// 错误信息里给出新路径（/aiops/propose），旧调用方得到可理解的失败。
func (h *Handler) handleExecute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.respondError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req ExecuteRemediationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Plan == nil {
		h.respondError(w, http.StatusBadRequest, "plan is required")
		return
	}

	results, err := h.eng.ExecuteRemediation(r.Context(), &req)
	if err != nil {
		switch {
		case err == ErrDisabled:
			h.respondError(w, http.StatusServiceUnavailable, "aiops engine not enabled")
		case errors.Is(err, ErrAutoExecuteRemoved):
			// 明确的兼容性失败：告诉调用方新路径，而不是让它以为"执行了"。
			h.respondJSON(w, http.StatusBadRequest, map[string]interface{}{
				"error":      err.Error(),
				"code":       "auto_execute_removed",
				"replacedBy": "POST /api/v1/aiops/propose",
				"hint":       "AI 只产出提案；修复命令须提交为待审批任务，由管理员在任务审批页批准后执行",
			})
		default:
			h.respondError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	proposed := 0
	blocked := 0
	for _, res := range results {
		switch res.Status {
		case "proposed":
			proposed++
		case "blocked":
			blocked++
		}
	}

	h.respondJSON(w, http.StatusOK, map[string]interface{}{
		"results":  results,
		"proposed": proposed,
		"blocked":  blocked,
		"total":    len(results),
		"notice":   "预检结果：不创建任何任务。提交待审批请用 POST /api/v1/aiops/propose",
	})
}

// handlePropose 提交 AI 修复提案为**待审批任务**。
// Body: {"plan":{...}}
//
// 后端强制 ApprovalRequired=true（不依赖请求体），任务落 pending_approval，
// 不可被 agent 领取；执行只能由人经原生审批接口触发。
func (h *Handler) handlePropose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.respondError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req ProposeRemediationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Plan == nil {
		h.respondError(w, http.StatusBadRequest, "plan is required")
		return
	}
	// 租户只认网关注入/请求上下文；必须覆盖请求体自报值，避免越权写到别的租户。
	req.TenantID = r.Header.Get("X-Tenant-ID")

	result, err := h.eng.SubmitRemediationProposal(r.Context(), &req)
	if err != nil {
		if err == ErrDisabled {
			h.respondError(w, http.StatusServiceUnavailable, "aiops engine not enabled")
		} else {
			h.respondError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	h.respondJSON(w, http.StatusOK, result)
}

// handleStatus 返回 AIOps 引擎状态。
func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.respondError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}

	stats := h.eng.Stats()
	resp := map[string]interface{}{
		"enabled":   stats.Enabled,
		"provider":  stats.Provider,
		"model":     stats.Model,
		"startedAt": stats.StartedAt.Format(time.RFC3339),
		"stats": map[string]int64{
			"analyzesTotal":        stats.AnalyzesTotal,
			"remediations":         stats.Remediations,
			"nlParses":             stats.NLParses,
			"executedRemediations": stats.ExecutedRemediations,
			"proposedRemediations": stats.ProposedRemediations,
		},
		"lastErr": stats.LastErr,
	}
	h.respondJSON(w, http.StatusOK, resp)
}

// handleExecutions 返回执行历史。
// Query: limit（默认 20，最大 100）
func (h *Handler) handleExecutions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.respondError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}

	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}

	history := h.eng.ExecutionHistory(limit)
	h.respondJSON(w, http.StatusOK, map[string]interface{}{
		"executions": history,
		"count":      len(history),
	})
}
