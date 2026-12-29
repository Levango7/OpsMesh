// gateway_canary.go 实现 task-svc 灰度发布 HTTP API（对齐 controlplane server_batch.go L269-653）：
//   - POST /api/v1/tasks/canary               灰度发布创建
//   - GET  /api/v1/tasks/canary/{id}          灰度发布状态查询
//   - POST /api/v1/tasks/canary/{id}/advance  推进到下一阶段
//   - POST/GET /api/v1/tasks/canary/{id}/traffic-split  流量分割（TD-60 T-8，对齐 canary_enhance.go）
//   - GET  /api/v1/tasks/canary/{id}/metrics            灰度指标（TD-60 T-8，对齐 canary_enhance.go）
//   - /api/v1/canary/{id}/...                 前端别名族（同上两个动作，TD-60 T-8）
//
// 设计原则：
//   - 纯增量：新增 HTTP handler，不改 gateway.go（路由注册由 team leader 统一完成）
//   - 复用现有 writeJSON/writeError/writeAuthError/extractAuth 工具函数
//   - JSON 契约：camelCase 字段名与 controlplane 对齐
//   - 租户隔离：从 extractAuth 提取租户 ID，防 body 覆盖越权
package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
)

// RegisterCanaryRoutes 注册灰度发布路由到给定 mux。
// 路由注册由 team leader 统一完成，此函数供 main 调用。
//
// TD-60 T-8（2026-12-17）：补齐 controlplane 已有的两个 canary 路径族——
//   - /api/v1/tasks/canary/{id}/traffic-split、/{id}/metrics（任务域前缀）；
//   - /api/v1/canary/{id}/...（前端 src/api/canary.js 走该前缀的别名族）。
func (g *Gateway) RegisterCanaryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/tasks/canary", g.handleCanaryCreate)
	mux.HandleFunc("/api/v1/tasks/canary/", g.handleCanaryRouting)
	mux.HandleFunc("/api/v1/canary/", g.handleCanaryEnhanceRouting)
}

// ============================================================================
// 灰度发布 API
// ============================================================================

// handleCanaryCreate 处理 POST /api/v1/tasks/canary：灰度发布。
// 请求体: { deviceIDs: [], taskType, command, strategy: "percentage|group|label", percentage?, groups?, labels? }
// 返回: { canaryID, phases: [{phase, deviceIDs, status}] }
func (g *Gateway) handleCanaryCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	var body struct {
		DeviceIDs  []string          `json:"deviceIDs"`
		TaskType   string            `json:"taskType"`
		Command    string            `json:"command"`
		Content    string            `json:"content"`
		Path       string            `json:"path"`
		Strategy   string            `json:"strategy"`
		Percentage int               `json:"percentage"`
		Groups     []string          `json:"groups"`
		Labels     map[string]string `json:"labels"`
		// ApprovalRequired 生产模式由 controlplane 代理层强制置 true（客户端只能升不能降）。
		ApprovalRequired bool `json:"approvalRequired"`
		// MaxRetries 可选任务最大重试次数（对齐本地路径 MaxRetries: s.cfg.TaskMaxRetries）。
		MaxRetries int `json:"maxRetries"`
		// DisplayDeviceIDs 可选，与 DeviceIDs 等长的原始 deviceID 列表（D-1 代理审计 L2）：
		// 控制面代理把 deviceID 翻成 agentID 送进来后，靠它把原始 deviceID 随阶段持久化/回显。
		DisplayDeviceIDs []string `json:"displayDeviceIDs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	// 强制使用认证租户，防 body 覆盖越权（对齐 handleCreateTask 的防御语义）。
	canary, err := g.svc.CreateCanary(r.Context(), &service.CanaryCreateRequest{
		DeviceIDs:        body.DeviceIDs,
		TaskType:         body.TaskType,
		Command:          body.Command,
		Content:          body.Content,
		Path:             body.Path,
		Strategy:         body.Strategy,
		Percentage:       body.Percentage,
		Groups:           body.Groups,
		Labels:           body.Labels,
		TenantID:         actx.TenantID,
		UserID:           actx.UserID,
		ApprovalRequired: body.ApprovalRequired,
		MaxRetries:       body.MaxRetries,
		DisplayDeviceIDs: body.DisplayDeviceIDs,
	})
	if err != nil {
		writeCanaryError(w, err)
		return
	}
	// 返回阶段摘要（不含每任务详情，前端按需查询）。
	phaseSummary := make([]map[string]interface{}, len(canary.Phases))
	for i, p := range canary.Phases {
		summary := map[string]interface{}{
			"phase":     p.Phase,
			"deviceIDs": p.DeviceIDs,
			"status":    p.Status,
		}
		if len(p.DisplayDeviceIDs) > 0 {
			summary["displayDeviceIDs"] = p.DisplayDeviceIDs
		}
		phaseSummary[i] = summary
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"canaryID": canary.CanaryID,
		"phases":   phaseSummary,
	})
}

// handleCanaryRouting 路由分派 /api/v1/tasks/canary/{id}[/advance|/traffic-split|/metrics]。
//
// GET  /api/v1/tasks/canary/{id}              → handleCanaryStatus
// POST /api/v1/tasks/canary/{id}/advance      → handleCanaryAdvance
// POST /api/v1/tasks/canary/{id}/traffic-split → handleCanaryTrafficSplit（TD-60 T-8）
// GET  /api/v1/tasks/canary/{id}/metrics       → handleCanaryMetrics（TD-60 T-8）
func (g *Gateway) handleCanaryRouting(w http.ResponseWriter, r *http.Request) {
	idAndRest := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/canary/")
	if idAndRest == "" {
		writeError(w, http.StatusNotFound, "canary id required")
		return
	}
	parts := strings.SplitN(idAndRest, "/", 2)
	id := parts[0]
	if len(parts) == 1 {
		g.handleCanaryStatus(w, r, id)
		return
	}
	switch parts[1] {
	case "advance":
		g.handleCanaryAdvance(w, r, id)
	case "traffic-split":
		g.handleCanaryTrafficSplit(w, r, id)
	case "metrics":
		g.handleCanaryMetrics(w, r, id)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

// handleCanaryEnhanceRouting 路由分派 /api/v1/canary/{id}/{action}
// （前端 src/api/canary.js 的 getTrafficSplit/setTrafficSplit/getCanaryMetrics 走该前缀；
// 对齐 controlplane handleCanaryEnhance 的双前缀兼容语义）。
func (g *Gateway) handleCanaryEnhanceRouting(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/canary/")
	if rest == "" {
		writeError(w, http.StatusBadRequest, "canary id required")
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if id == "" {
		writeError(w, http.StatusBadRequest, "canary id required")
		return
	}
	if len(parts) == 1 {
		writeError(w, http.StatusNotFound, "sub-action required (traffic-split or metrics)")
		return
	}
	switch parts[1] {
	case "traffic-split":
		g.handleCanaryTrafficSplit(w, r, id)
	case "metrics":
		g.handleCanaryMetrics(w, r, id)
	default:
		writeError(w, http.StatusNotFound, "unknown sub-path: "+parts[1])
	}
}

// ============================================================================
// 灰度增强（TD-60 T-8）：traffic-split / metrics —— 对齐 controlplane canary_enhance.go
// ============================================================================

// handleCanaryTrafficSplit 处理 POST /api/v1/[tasks/]canary/{id}/traffic-split：
// 设置流量分割百分比（请求体 {"percentage":30}，0-100）；GET 返回当前比例
// （对齐 controlplane 审计整改批次24：前端 getTrafficSplit 用 GET，缺 GET 恒 405）。
func (g *Gateway) handleCanaryTrafficSplit(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	// GET：返回当前比例（与 controlplane 同形：{canaryID, percentage}）。
	if r.Method == http.MethodGet {
		canary, err := g.svc.GetCanaryStatus(r.Context(), id, actx.TenantID)
		if err != nil {
			writeCanaryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"canaryID":   id,
			"percentage": canary.Percentage,
		})
		return
	}
	var body struct {
		Percentage int `json:"percentage"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Percentage < 0 || body.Percentage > 100 {
		writeError(w, http.StatusBadRequest, "percentage must be between 0 and 100")
		return
	}
	if _, err := g.svc.SetCanaryTrafficSplit(r.Context(), id, actx.TenantID, body.Percentage); err != nil {
		writeCanaryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"canaryID":   id,
		"percentage": body.Percentage,
		"updatedAt":  time.Now(),
	})
}

// handleCanaryMetrics 处理 GET /api/v1/[tasks/]canary/{id}/metrics：灰度指标对比。
//
// 响应形状与 controlplane canary_enhance.go 同形（{canaryID,baseline,canary,
// percentage,comparedAt,simulated,note}）。数据源差异如实标注：task-svc 无设备网络
// 指标存储（QueryNetworkMetrics 在 controlplane store），baseline/canary 返回空对象并
// 以 simulated:true + note 说明——与 controlplane「同一份租户级指标 + simulated 标记」
// 同一诚实原则：灰度决策不建立在无差异的伪对比上，也绝不 404 断供前端。
func (g *Gateway) handleCanaryMetrics(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	canary, err := g.svc.GetCanaryStatus(r.Context(), id, actx.TenantID)
	if err != nil {
		writeCanaryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"canaryID":   id,
		"baseline":   map[string]interface{}{},
		"canary":     map[string]interface{}{},
		"percentage": canary.Percentage,
		"comparedAt": time.Now(),
		"simulated":  true,
		"note":       "task-svc 无设备指标数据源：baseline/canary 分组对比需接 controlplane 指标，暂返回空并以 simulated 标记",
	})
}

// handleCanaryStatus 处理 GET /api/v1/tasks/canary/{id}：灰度发布状态。
// 返回灰度发布状态 + 各阶段详情（含每设备任务实时状态）。
func (g *Gateway) handleCanaryStatus(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	canary, err := g.svc.GetCanaryStatus(r.Context(), id, actx.TenantID)
	if err != nil {
		writeCanaryError(w, err)
		return
	}
	// 构建阶段详情响应（含每设备任务状态，对齐 controlplane handleCanaryStatus）。
	phases := make([]map[string]interface{}, len(canary.Phases))
	for i, p := range canary.Phases {
		detail := map[string]interface{}{
			"phase":      p.Phase,
			"deviceIDs":  p.DeviceIDs,
			"status":     p.Status,
			"tasks":      p.Tasks,
			"startedAt":  p.StartedAt,
			"finishedAt": p.FinishedAt,
		}
		if len(p.DisplayDeviceIDs) > 0 {
			detail["displayDeviceIDs"] = p.DisplayDeviceIDs
		}
		phases[i] = detail
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"canaryID":  canary.CanaryID,
		"strategy":  canary.Strategy,
		"taskType":  canary.TaskType,
		"command":   canary.Command,
		"createdAt": canary.CreatedAt,
		"createdBy": canary.CreatedBy,
		"phases":    phases,
	})
}

// handleCanaryAdvance 处理 POST /api/v1/tasks/canary/{id}/advance：推进到下一阶段。
// 返回: { canaryID, phase, status }
func (g *Gateway) handleCanaryAdvance(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	canary, err := g.svc.AdvanceCanary(r.Context(), id, actx.TenantID, actx.UserID)
	if err != nil {
		writeCanaryError(w, err)
		return
	}
	// 找到刚执行的阶段（最后一个 running 阶段，因为阶段顺序执行）。
	phase := 0
	status := ""
	for i := range canary.Phases {
		if canary.Phases[i].Status == "running" {
			phase = canary.Phases[i].Phase
			status = canary.Phases[i].Status
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"canaryID": canary.CanaryID,
		"phase":    phase,
		"status":   status,
	})
}

// ============================================================================
// 错误映射
// ============================================================================

// writeCanaryError 将 canary service 错误映射到 HTTP 状态码。
func writeCanaryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrCanaryStoreNotAvailable):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, service.ErrCanaryNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrCanaryNoPendingPhase):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrTaskInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		// 未知 canary 错误：原始 err 只进服务端日志，不随响应体外泄。
		logx.Error(context.Background(), "internal error: task-svc writeCanaryError", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}
