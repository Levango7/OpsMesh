package aiops

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// Handler 是 AIOps HTTP 处理器。
// 路由：
//
//	POST /api/v1/aiops/analyze      告警根因分析
//	POST /api/v1/aiops/remediate    生成修复方案
//	POST /api/v1/aiops/remediate-nl 自然语言转结构化任务
//	POST /api/v1/aiops/execute      修复方案预检（不创建任务）
//	POST /api/v1/aiops/propose      生成 ai-change/v1 ChangeProposal
//	POST /api/v1/aiops/outbox       v1 Proposal 幂等入队（不出网、不执行）
//	GET  /api/v1/aiops/outbox       当前租户 outbox 状态查询
//	GET  /api/v1/aiops/status        引擎状态（启用/模型/统计）
//	GET  /api/v1/aiops/executions    执行历史（最近 100 条）
type Handler struct {
	eng    *Engine
	outbox store.AIChangeOutboxStore
	authz  func(w http.ResponseWriter, r *http.Request, perm string) (authctx.Context, bool)
}

// NewHandler 构造 AIOps HTTP 处理器。
func NewHandler(eng *Engine) *Handler {
	h := &Handler{eng: eng}
	if eng != nil {
		if outbox, ok := eng.st.(store.AIChangeOutboxStore); ok {
			h.outbox = outbox
		}
	}
	return h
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
	mux.HandleFunc("/api/v1/aiops/outbox", h.authorize(h.handleOutbox, "aiops:read", "aiops:write"))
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

// respondInternalError 500 统一出口：原始 err 只写服务端日志（保留排障能力），
// 客户端仅收到固定脱敏文案，防内部实现细节随错误体泄露。
func (h *Handler) respondInternalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	logx.Error(r.Context(), "internal error: "+op, err)
	h.respondError(w, http.StatusInternalServerError, "internal server error")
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
			h.respondInternalError(w, r, "handleAnalyze", err)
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
			h.respondInternalError(w, r, "handleRemediate", err)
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
			h.respondInternalError(w, r, "handleRemediateNL", err)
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
			h.respondInternalError(w, r, "handleExecute", err)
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

// handlePropose 输出经 ai-change/v1 校验的 ChangeProposal，不创建任务。
// Body: {"plan":{...},"alert":{...},"evidence":[...]}
// Alert/Evidence 至少一项必填；租户以网关注入为准，不能由请求体覆盖。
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
	// 必须覆盖请求体自报租户；空租户归一到 default。
	req.TenantID = r.Header.Get("X-Tenant-ID")
	if req.TenantID == "" {
		req.TenantID = store.DefaultTenantID
	}
	// 请求体自报的 requestedBy 一律丢弃：主体只能从可信凭据/网关头推导。
	req.RequestedBy = proposalPrincipalFromRequest(r)

	result, err := h.eng.SubmitRemediationProposal(r.Context(), &req)
	if err != nil {
		switch {
		case err == ErrDisabled:
			h.respondError(w, http.StatusServiceUnavailable, "aiops engine not enabled")
		case errors.Is(err, ErrProposalEvidenceRequired), errors.Is(err, ErrProposalNoExecutableChange),
			errors.Is(err, ErrReplicaSwitchProposalInvalid), errors.Is(err, ErrReplicaSwitchNotNeeded),
			errors.Is(err, proto.ErrProposalSemantic), errors.Is(err, proto.ErrProposalExpired),
			errors.Is(err, proto.ErrEvidenceExpired), errors.Is(err, proto.ErrProposalSecret), errors.Is(err, proto.ErrInvalidProposal):
			h.respondError(w, http.StatusUnprocessableEntity, err.Error())
		default:
			h.respondInternalError(w, r, "handlePropose", err)
		}
		return
	}

	h.respondJSON(w, http.StatusOK, result)
}

// proposalPrincipalFromRequest 从可信请求凭据推导提案主体（requested_by）。
//
// 安全边界：请求体自报的 requestedBy 不采信（客户端可写 principal_type=human 伪装
// 人类发起的变更）。主体只由鉴权层已校验过的凭据决定，与 controlplane 的认证路径一致：
//   - API Key（X-API-Key 或 Authorization: Bearer om_*）／联邦转发
//     （X-Federation-Forwarded: 1，已由 controlplane 验签）→ service；
//   - 网关/用户中心注入的 X-User-Id → human；
//   - 无任何主体头 → nil，由引擎落到默认服务主体（opsmesh-ai-proposal-service）。
func proposalPrincipalFromRequest(r *http.Request) *proto.ProposalPrincipal {
	userID := strings.TrimSpace(r.Header.Get("X-User-Id"))
	if isServiceCredentialRequest(r) {
		if userID == "" {
			userID = "opsmesh-ai-proposal-service"
		}
		return &proto.ProposalPrincipal{PrincipalID: userID, PrincipalType: "service"}
	}
	if userID != "" {
		return &proto.ProposalPrincipal{PrincipalID: userID, PrincipalType: "human"}
	}
	return nil
}

// isServiceCredentialRequest 判断请求是否携带服务凭据（API Key / 联邦转发）。
func isServiceCredentialRequest(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("X-API-Key")) != "" {
		return true
	}
	const scheme = "Bearer "
	if auth := r.Header.Get("Authorization"); len(auth) > len(scheme) && strings.EqualFold(auth[:len(scheme)], scheme) {
		if strings.HasPrefix(strings.TrimSpace(auth[len(scheme):]), "om_") {
			return true
		}
	}
	return r.Header.Get("X-Federation-Forwarded") == "1"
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
