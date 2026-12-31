// Package http 提供 task-svc 的 HTTP 业务网关（REST API）。
//
// 设计原则（task-svc P0 切流阻塞项）：
//   - 纯增量：新增 HTTP handler，不改 server.go/service.go/store.go 任何现有代码
//   - 同进程直连 service 层，不经 gRPC——避免 proto 序列化开销
//   - RESTful 路径对齐 controlplane：/api/v1/tasks, /api/v1/tasks/{id}/cancel 等
//   - 错误语义：400 参数错 / 404 不存在 / 500 内部错（与 controlplane 一致）
//   - JSON 契约：camelCase 字段名与 controlplane proto.Task 的 json tag 对齐
//   - 租户隔离：从 request context（tenant.Middleware 注入）或 X-Tenant-ID 头提取
//   - 认证：从 Cookie opsmesh_at 或 Authorization Bearer 提取 token 解析 userID
//   - 头非空 + token 也携带 tenant_id：校验一致，不一致 403（防绕过网关伪造租户头）
//     来源：2026-09-16-multi-tenant-token-header-cross-validation-forgery
package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/pkg/auth"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/approval"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
)

// Cookie 名与 controlplane/auth.go 逐字一致（跨入口互换的前提）。
const accessTokenCookieName = "opsmesh_at"

// 网关层错误（映射到 HTTP 状态码）。
var (
	errInvalidToken   = errors.New("invalid or expired token")
	errTenantMismatch = errors.New("tenant mismatch between header and token")
	errAuthRequired   = errors.New("authentication required")
	errTenantRequired = errors.New("tenant identity required")
)

// Gateway 持有 HTTP handler 依赖的 service 引用。
type Gateway struct {
	svc            *service.Service
	jwtSecret      string           // JWT 验签密钥（空=不校验 token，仅从头/context 提取租户）
	approvalEngine *approval.Engine // 审批引擎实例（由 SetApprovalEngine 注入）
}

// NewGateway 构造 Gateway 实例。
// jwtSecret 非空时启用 token 校验（解析 userID 注入上下文）；空串=仅租户隔离。
func NewGateway(svc *service.Service, jwtSecret string) *Gateway {
	return &Gateway{svc: svc, jwtSecret: jwtSecret}
}

// RegisterRoutes 注册全部 HTTP 路由到给定 mux。
// 鉴权/租户中间件由 main 在 handler 链统一包裹（tenant.Middleware），此处只注册业务路由。
func (g *Gateway) RegisterRoutes(mux *http.ServeMux) {
	// 任务
	mux.HandleFunc("/api/v1/tasks", g.handleTasks)        // GET 列表 / POST 创建
	mux.HandleFunc("/api/v1/tasks/", g.handleTaskRouting) // {id}, {id}/cancel, {id}/result, {id}/approve, {id}/reject
	// 定时任务
	mux.HandleFunc("/api/v1/schedules", g.handleSchedules)        // GET 列表 / POST 创建
	mux.HandleFunc("/api/v1/schedules/", g.handleScheduleRouting) // {id} GET/PUT/DELETE

	// M5 增强：批量运维/灰度发布 + 审批 API（对齐 controlplane server_lifecycle.go L137-152）
	g.RegisterBatchRoutes(mux)    // /api/v1/tasks/batch-exec, /api/v1/tasks/batch/{id}
	g.RegisterCanaryRoutes(mux)   // /api/v1/tasks/canary[/{id}|/{id}/advance]
	g.RegisterApprovalRoutes(mux) // /api/v1/approval/{flows,requests,pending}
}

// ============ 认证 / 租户提取 ============

// authContext 封装从请求提取的认证信息。
type authContext struct {
	TenantID string
	UserID   string
	Roles    []string
}

// extractAuth 从请求提取租户和用户身份。
//
// 租户优先级：
//  1. request context（tenant.Middleware 注入）
//  2. X-Tenant-ID 头
//  3. "default"
//
// 用户身份：从 Cookie opsmesh_at 或 Authorization Bearer 提取 token，jwtSecret 非空时验签解析。
//
// 租户一致性校验（防绕过网关伪造租户头）：
//   - 头非空 + token 也携带 tenant_id → 校验一致，不一致 403
//   - 来源：2026-09-16-multi-tenant-token-header-cross-validation-forgery
func (g *Gateway) extractAuth(r *http.Request) (authContext, error) {
	actx := authContext{TenantID: "default"}

	// 1. 从 context 提取（tenant.Middleware 注入）
	if tid, err := tenant.TenantIDFromContext(r.Context()); err == nil && tid != "" {
		actx.TenantID = tid
	}

	// 2. X-Tenant-ID 头
	headerTenant := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
	if headerTenant != "" {
		actx.TenantID = headerTenant
	}

	// 3. token 校验 + 租户一致性校验
	token := bearerOrCookie(r)
	if token != "" && g.jwtSecret != "" {
		claims, err := auth.ValidateServiceToken(token, g.jwtSecret)
		if err != nil {
			return actx, errInvalidToken
		}
		actx.UserID = claims.ServiceID
		actx.Roles = claims.Permissions
		// 租户一致性校验：头非空 + token 也携带 tenant_id → 必须一致，否则 403
		// 防绕过网关伪造租户头（来源：multi-tenant-token-header-cross-validation-forgery）
		if claims.TenantID != "" {
			if headerTenant != "" && headerTenant != claims.TenantID {
				return actx, errTenantMismatch
			}
			actx.TenantID = claims.TenantID
		}
	}

	// 4. X-User-Id 头：控制面代理层透传的已认证操作者（代理不转发 Authorization/Cookie，
	// 因此代理模式下 token 恒空；不读该头会让 batch/canary 的 createdBy 与 canary_exec
	// 审计 userID 恒空——D-1 代理独立审计 M1）。仅当没有 token 身份时采信，与
	// X-Tenant-ID 的信任边界一致（内网服务间，由控制面代理注入头）；token 身份优先，
	// 头不得覆盖已认证身份。
	if actx.UserID == "" {
		if uid := strings.TrimSpace(r.Header.Get("X-User-Id")); uid != "" {
			actx.UserID = uid
		}
	}

	return actx, nil
}

// bearerOrCookie 优先 Authorization Bearer，回退 at Cookie（与 auth-svc 同语义）。
func bearerOrCookie(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	c, err := r.Cookie(accessTokenCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// ============ 任务 ============

// handleTasks 处理 /api/v1/tasks：GET 列表 / POST 创建。
func (g *Gateway) handleTasks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		g.handleListTasks(w, r)
	case http.MethodPost:
		g.handleCreateTask(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleListTasks 处理 GET /api/v1/tasks?status=&agent_id=&limit=&tenantID=&page=&pageSize=。
//
// TD-60 T-5：page/pageSize 分页已补齐（与 controlplane 同形）——
// 不传 page 返回裸数组（向后兼容）；传 page 返回 {data,total,page,pageSize,hasMore} 信封；
// 参数非整数回 400。语义见 pagination.go（镜像 internal/controlplane/paginate）。
func (g *Gateway) handleListTasks(w http.ResponseWriter, r *http.Request) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	q := r.URL.Query()
	status := q.Get("status")
	agentID := q.Get("agent_id")
	limit := parseInt32(q.Get("limit"))
	// query tenantID 兜底（仅当 context/头未注入时）
	tenantID := actx.TenantID
	if tid := q.Get("tenantID"); tid != "" && tenantID == "default" {
		tenantID = tid
	}
	resp, err := g.svc.ListTasks(r.Context(), &taskv1.ListTasksRequest{
		TenantId: tenantID,
		Status:   status,
		AgentId:  agentID,
		Limit:    limit,
	})
	if err != nil {
		writeInternalError(w, r, "handleListTasks", err)
		return
	}
	out := make([]taskResponse, 0, len(resp.Tasks))
	for _, t := range resp.Tasks {
		out = append(out, taskToResponse(t))
	}
	page, pageSize, pageActive, pageInvalid := parseListPage(q)
	if pageInvalid {
		writeError(w, http.StatusBadRequest, "invalid page/pageSize")
		return
	}
	if !pageActive {
		writeJSON(w, http.StatusOK, out)
		return
	}
	data, hasMore := paginateList(out, page, pageSize)
	writeJSON(w, http.StatusOK, listPageResult{
		Data: data, Total: len(out), Page: page, PageSize: pageSize, HasMore: hasMore,
	})
}

// handleCreateTask 处理 POST /api/v1/tasks。
// 请求体对齐 controlplane handleCreateTask：
//
//	{"agentID":"...","type":"shell","command":"...","tenantID":"可选",
//	 "schedule":"可选","approvalRequired":false,"maxRetries":可选}
func (g *Gateway) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	var body struct {
		AgentID          string   `json:"agentID"`
		Type             string   `json:"type"`
		Command          string   `json:"command"`
		Content          string   `json:"content"`
		Path             string   `json:"path"`
		TenantID         string   `json:"tenantID"`
		Schedule         string   `json:"schedule"`
		ApprovalRequired bool     `json:"approvalRequired"`
		MaxRetries       *int32   `json:"maxRetries"`
		Timeout          int32    `json:"timeout"`
		RetryDelay       int32    `json:"retryDelay"`
		DependsOn        []string `json:"dependsOn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.AgentID == "" || body.Command == "" {
		writeError(w, http.StatusBadRequest, "agentID and command are required")
		return
	}
	if body.Type == "" {
		body.Type = "shell"
	}
	// 认证防御：强制使用头/context 中的租户 ID，忽略 body 中的 tenantID，防 body 覆盖头租户越权。
	targetTenant := actx.TenantID
	task := &taskv1.Task{
		AgentId:          body.AgentID,
		TenantId:         targetTenant,
		Type:             body.Type,
		Command:          body.Command,
		Content:          body.Content,
		Path:             body.Path,
		Schedule:         body.Schedule,
		ApprovalRequired: body.ApprovalRequired,
		Timeout:          body.Timeout,
		RetryDelay:       body.RetryDelay,
		DependsOn:        body.DependsOn,
	}
	if body.MaxRetries != nil {
		task.MaxRetries = *body.MaxRetries
	}
	created, err := g.svc.CreateTask(r.Context(), &taskv1.CreateTaskRequest{Task: task})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, taskToResponse(created))
}

// handleTaskRouting 统一分派 /api/v1/tasks/{id}/... 子路径（对齐 controlplane handleTaskRouting）：
//   - GET    /api/v1/tasks/{id}          → GetTask
//   - POST   /api/v1/tasks/{id}/cancel   → CancelTask
//   - GET    /api/v1/tasks/{id}/result   → GetTaskResult
//   - POST   /api/v1/tasks/{id}/approve  → ApproveTask
//   - POST   /api/v1/tasks/{id}/reject   → RejectTask
//   - GET    /api/v1/tasks/dead-letter   → 死信列表（TD-60 T-3，字面量优先于 {id}）
//   - POST   /api/v1/tasks/{id}/retry    → 死信重入队（TD-60 T-3）
//   - DELETE /api/v1/tasks/{id}/dead-letter → 死信清除（TD-60 T-3）
func (g *Gateway) handleTaskRouting(w http.ResponseWriter, r *http.Request) {

	idAndRest := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/")
	parts := strings.SplitN(idAndRest, "/", 2)
	id := parts[0]
	if id == "" {
		writeError(w, http.StatusBadRequest, "task id required")
		return
	}
	// TD-60 T-3：DLQ 列表（controlplane 侧注册为字面量，优先于 {id} 通配；
	// 本 handler 单入口分派，这里显式让位）。
	if id == "dead-letter" && len(parts) == 1 {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		g.handleListDeadLetterTasks(w, r)
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		g.handleGetTask(w, r, id)
	case len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost:
		g.handleCancelTask(w, r, id)
	case len(parts) == 2 && parts[1] == "result" && r.Method == http.MethodGet:
		g.handleTaskResult(w, r, id)
	case len(parts) == 2 && parts[1] == "approve" && r.Method == http.MethodPost:
		g.handleApproveTask(w, r, id)
	case len(parts) == 2 && parts[1] == "reject" && r.Method == http.MethodPost:
		g.handleRejectTask(w, r, id)
	case len(parts) == 2 && parts[1] == "retry" && r.Method == http.MethodPost:
		g.handleRetryTask(w, r, id)
	case len(parts) == 2 && parts[1] == "dead-letter" && r.Method == http.MethodDelete:
		g.handlePurgeDeadLetterTask(w, r, id)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

// ============================================================================
// 死信队列（DLQ）—— TD-60 T-3（与 controlplane server_tasks.go 同语义/同响应体）
// ============================================================================

// handleListDeadLetterTasks 处理 GET /api/v1/tasks/dead-letter：列出死信任务
// （DeadLetter=true 且 status=failed）。分页同 handleListTasks（page/pageSize opt-in 信封）。
func (g *Gateway) handleListDeadLetterTasks(w http.ResponseWriter, r *http.Request) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	q := r.URL.Query()
	limit := parseInt32(q.Get("limit"))
	tenantID := actx.TenantID
	if tid := q.Get("tenantID"); tid != "" && tenantID == "default" {
		tenantID = tid
	}
	tasks, err := g.svc.ListDeadLetterTasks(r.Context(), tenantID, int(limit))
	if err != nil {
		writeInternalError(w, r, "handleListDeadLetterTasks", err)
		return
	}
	out := make([]taskResponse, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, taskToResponse(t))
	}
	page, pageSize, pageActive, pageInvalid := parseListPage(q)
	if pageInvalid {
		writeError(w, http.StatusBadRequest, "invalid page/pageSize")
		return
	}
	if !pageActive {
		writeJSON(w, http.StatusOK, out)
		return
	}
	data, hasMore := paginateList(out, page, pageSize)
	writeJSON(w, http.StatusOK, listPageResult{
		Data: data, Total: len(out), Page: page, PageSize: pageSize, HasMore: hasMore,
	})
}

// handleRetryTask 处理 POST /api/v1/tasks/{id}/retry：重新入队死信任务。
// 响应体与 controlplane 本地实现逐字一致：{"status":"retry","taskID":id}。
func (g *Gateway) handleRetryTask(w http.ResponseWriter, r *http.Request, id string) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	if _, err := g.svc.RetryDeadLetterTask(r.Context(), id, actx.TenantID); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "retry", "taskID": id})
}

// handlePurgeDeadLetterTask 处理 DELETE /api/v1/tasks/{id}/dead-letter：移除死信任务。
// 响应体与 controlplane 本地实现逐字一致：{"status":"purged","taskID":id}。
func (g *Gateway) handlePurgeDeadLetterTask(w http.ResponseWriter, r *http.Request, id string) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	if err := g.svc.PurgeDeadLetterTask(r.Context(), id, actx.TenantID); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "purged", "taskID": id})
}

// handleGetTask 处理 GET /api/v1/tasks/{id}。
func (g *Gateway) handleGetTask(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := g.extractAuth(r); err != nil {
		writeAuthError(w, err)
		return
	}
	task, err := g.svc.GetTask(r.Context(), &taskv1.GetTaskRequest{TaskId: id})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, taskToResponse(task))
}

// handleCancelTask 处理 POST /api/v1/tasks/{id}/cancel。
func (g *Gateway) handleCancelTask(w http.ResponseWriter, r *http.Request, id string) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	var body struct {
		ExpectedVersion *int64 `json:"expectedVersion"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if err := g.svc.CancelTask(r.Context(), &taskv1.CancelTaskRequest{
		TaskId:          id,
		TenantId:        actx.TenantID,
		ExpectedVersion: body.ExpectedVersion,
	}); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled", "taskID": id})
}

// handleTaskResult 处理 GET /api/v1/tasks/{id}/result。
func (g *Gateway) handleTaskResult(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := g.extractAuth(r); err != nil {
		writeAuthError(w, err)
		return
	}
	res, err := g.svc.GetTaskResult(r.Context(), &taskv1.GetTaskResultRequest{TaskId: id})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resultToResponse(res))
}

// handleApproveTask 处理 POST /api/v1/tasks/{id}/approve。
func (g *Gateway) handleApproveTask(w http.ResponseWriter, r *http.Request, id string) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	var body struct {
		ExpectedVersion *int64 `json:"expectedVersion"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	task, err := g.svc.ApproveTask(r.Context(), &taskv1.ApproveTaskRequest{
		TaskId:          id,
		TenantId:        actx.TenantID,
		ApprovedBy:      actx.UserID,
		ExpectedVersion: body.ExpectedVersion,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, taskToResponse(task))
}

// handleRejectTask 处理 POST /api/v1/tasks/{id}/reject。
// 请求体（可选）：{"reason": "..."}
func (g *Gateway) handleRejectTask(w http.ResponseWriter, r *http.Request, id string) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	// body 可选（reason 仅用于审计，service 层 RejectTask 不消费）
	var body struct {
		Reason          string `json:"reason"`
		ExpectedVersion *int64 `json:"expectedVersion"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body) // best-effort，空 body 兼容
	task, err := g.svc.RejectTask(r.Context(), &taskv1.RejectTaskRequest{
		TaskId:          id,
		TenantId:        actx.TenantID,
		RejectedBy:      actx.UserID,
		ExpectedVersion: body.ExpectedVersion,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, taskToResponse(task))
}

// ============ 定时任务 ============

// handleSchedules 处理 /api/v1/schedules：GET 列表 / POST 创建。
func (g *Gateway) handleSchedules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		g.handleListSchedules(w, r)
	case http.MethodPost:
		g.handleCreateSchedule(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleListSchedules 处理 GET /api/v1/schedules?tenantID=。
func (g *Gateway) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	tenantID := actx.TenantID
	// Finding A：去掉「default 租户时 query tenantID 可覆盖」分支。
	// 已验签租户的作用域不得被自报 query 覆盖；自报他租户一律 403。
	if tid := r.URL.Query().Get("tenantID"); tid != "" && !tenant.SameTenant(tid, tenantID) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return
	}
	resp, err := g.svc.ListSchedules(r.Context(), &taskv1.ListSchedulesRequest{TenantId: tenantID})
	if err != nil {
		writeInternalError(w, r, "handleListSchedules", err)
		return
	}
	out := make([]scheduleResponse, 0, len(resp.Schedules))
	for _, s := range resp.Schedules {
		out = append(out, scheduleToResponse(s))
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": out})
}

// handleCreateSchedule 处理 POST /api/v1/schedules。
func (g *Gateway) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	var body scheduleResponse
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Name == "" || body.CronExpr == "" {
		writeError(w, http.StatusBadRequest, "name and cronExpr are required")
		return
	}
	// 强制使用认证租户，防 body 覆盖越权
	body.TenantID = actx.TenantID
	created, err := g.svc.CreateSchedule(r.Context(), &taskv1.CreateScheduleRequest{
		Schedule: responseToScheduleProto(&body),
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, scheduleToResponse(created))
}

// handleScheduleRouting 处理 /api/v1/schedules/{id}[/pause|/resume]：GET / PUT / DELETE / POST pause / POST resume。
// 对齐 controlplane server_schedules.go handleScheduleRouting。
func (g *Gateway) handleScheduleRouting(w http.ResponseWriter, r *http.Request) {
	idAndRest := strings.TrimPrefix(r.URL.Path, "/api/v1/schedules/")
	parts := strings.SplitN(idAndRest, "/", 2)
	id := parts[0]
	if id == "" {
		writeError(w, http.StatusBadRequest, "schedule id required")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	// 无子路径：/api/v1/schedules/{id}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			sched, err := g.svc.GetSchedule(r.Context(), &taskv1.GetScheduleRequest{Id: id})
			if err != nil {
				writeServiceError(w, err)
				return
			}
			if !checkScheduleTenant(w, actx, sched) {
				return
			}
			writeJSON(w, http.StatusOK, scheduleToResponse(sched))
		case http.MethodPut:
			var body scheduleResponse
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
				return
			}
			existing, err := g.svc.GetSchedule(r.Context(), &taskv1.GetScheduleRequest{Id: id})
			if err != nil {
				writeServiceError(w, err)
				return
			}
			if !checkScheduleTenant(w, actx, existing) {
				return
			}
			body.ID = id                  // 路径 id 优先，防 body 覆盖
			body.TenantID = actx.TenantID // 已验签租户优先，防 body 改归属（Finding A）
			updated, err := g.svc.UpdateSchedule(r.Context(), &taskv1.UpdateScheduleRequest{
				Schedule: responseToScheduleProto(&body),
			})
			if err != nil {
				writeServiceError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, scheduleToResponse(updated))
		case http.MethodDelete:
			existing, err := g.svc.GetSchedule(r.Context(), &taskv1.GetScheduleRequest{Id: id})
			if err != nil {
				writeServiceError(w, err)
				return
			}
			if !checkScheduleTenant(w, actx, existing) {
				return
			}
			if err := g.svc.DeleteSchedule(r.Context(), &taskv1.DeleteScheduleRequest{Id: id}); err != nil {
				writeServiceError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
		default:
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}
	// 有子路径：/api/v1/schedules/{id}/pause 或 /api/v1/schedules/{id}/resume
	switch parts[1] {
	case "pause":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		g.handleSchedulePause(w, r, id)
	case "resume":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		g.handleScheduleResume(w, r, id)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

// checkScheduleTenant 校验定时任务归属与已验签租户一致（Finding A 按 ID 越权防护）。
func checkScheduleTenant(w http.ResponseWriter, actx authContext, sched *taskv1.Schedule) bool {
	if sched == nil || !tenant.SameTenant(actx.TenantID, sched.TenantId) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return false
	}
	return true
}

// handleSchedulePause 处理 POST /api/v1/schedules/{id}/pause — 暂停定时任务。
// 对齐 controlplane schedulePause：设置 Enabled=false 并返回更新后的 schedule。
func (g *Gateway) handleSchedulePause(w http.ResponseWriter, r *http.Request, id string) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	sched, err := g.svc.GetSchedule(r.Context(), &taskv1.GetScheduleRequest{Id: id})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if !checkScheduleTenant(w, actx, sched) {
		return
	}
	sched.Enabled = false
	updated, err := g.svc.UpdateSchedule(r.Context(), &taskv1.UpdateScheduleRequest{Schedule: sched})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, scheduleToResponse(updated))
}

// handleScheduleResume 处理 POST /api/v1/schedules/{id}/resume — 恢复定时任务。
// 对齐 controlplane scheduleResume：设置 Enabled=true 并返回更新后的 schedule。
func (g *Gateway) handleScheduleResume(w http.ResponseWriter, r *http.Request, id string) {
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	sched, err := g.svc.GetSchedule(r.Context(), &taskv1.GetScheduleRequest{Id: id})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if !checkScheduleTenant(w, actx, sched) {
		return
	}
	sched.Enabled = true
	updated, err := g.svc.UpdateSchedule(r.Context(), &taskv1.UpdateScheduleRequest{Schedule: sched})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, scheduleToResponse(updated))
}

// ============ 响应 DTO（camelCase JSON 对齐 controlplane） ============

// taskResponse 是 Task 的 HTTP DTO。相比 model.go Task（25 字段），故意不暴露 LastFiredAt：
// LastFiredAt 是调度内部状态（上次触发时间），不应暴露给 API 客户端。
// controlplane 用 model.go Task 直接序列化暴露了 lastFiredAt 属于过度暴露，task-svc 的做法更合理。
//
// taskResponse 对齐 controlplane proto.Task 的 json tag（camelCase）。
type taskResponse struct {
	TaskID           string    `json:"taskID"`
	AgentID          string    `json:"agentID"`
	TenantID         string    `json:"tenantID"`
	Type             string    `json:"type"`
	Command          string    `json:"command"`
	Content          string    `json:"content"`
	Path             string    `json:"path"`
	Status           string    `json:"status"`
	ClaimedBy        string    `json:"claimedBy"`
	ClaimedAt        time.Time `json:"claimedAt"`
	ClaimEpoch       int64     `json:"claimEpoch"`
	Version          int64     `json:"version"`
	CreatedAt        time.Time `json:"createdAt"`
	RetryCount       int32     `json:"retryCount"`
	MaxRetries       int32     `json:"maxRetries"`
	DeadLetter       bool      `json:"deadLetter"`
	Timeout          int32     `json:"timeout,omitempty"`
	RetryDelay       int32     `json:"retryDelay,omitempty"`
	Schedule         string    `json:"schedule"`
	ParentID         string    `json:"parentID"`
	DependsOn        []string  `json:"dependsOn"`
	ApprovalRequired bool      `json:"approvalRequired"`
	ApprovedBy       string    `json:"approvedBy"`
	ApprovedAt       time.Time `json:"approvedAt"`
	BatchID          string    `json:"batchID,omitempty"`
}

func taskToResponse(t *taskv1.Task) taskResponse {
	if t == nil {
		return taskResponse{}
	}
	r := taskResponse{
		TaskID:           t.TaskId,
		AgentID:          t.AgentId,
		TenantID:         t.TenantId,
		Type:             t.Type,
		Command:          t.Command,
		Content:          t.Content,
		Path:             t.Path,
		Status:           t.Status,
		ClaimedBy:        t.ClaimedBy,
		ClaimEpoch:       t.ClaimEpoch,
		Version:          t.Version,
		RetryCount:       t.RetryCount,
		MaxRetries:       t.MaxRetries,
		DeadLetter:       t.DeadLetter,
		Timeout:          t.Timeout,
		RetryDelay:       t.RetryDelay,
		Schedule:         t.Schedule,
		ParentID:         t.ParentId,
		DependsOn:        t.DependsOn,
		ApprovalRequired: t.ApprovalRequired,
		ApprovedBy:       t.ApprovedBy,
		BatchID:          t.BatchId,
	}
	if t.ClaimedAt != nil {
		r.ClaimedAt = t.ClaimedAt.AsTime()
	}
	if t.CreatedAt != nil {
		r.CreatedAt = t.CreatedAt.AsTime()
	}
	if t.ApprovedAt != nil {
		r.ApprovedAt = t.ApprovedAt.AsTime()
	}
	return r
}

// resultResponse 对齐 controlplane TaskResult 的 json tag。
type resultResponse struct {
	TaskID     string    `json:"taskID"`
	AgentID    string    `json:"agentID"`
	ExitCode   int32     `json:"exitCode"`
	Stdout     string    `json:"stdout"`
	Stderr     string    `json:"stderr"`
	DurationMs int64     `json:"durationMs"`
	FinishedAt time.Time `json:"finishedAt"`
	ClaimEpoch int64     `json:"claimEpoch"`
}

func resultToResponse(r *taskv1.TaskResult) resultResponse {
	if r == nil {
		return resultResponse{}
	}
	out := resultResponse{
		TaskID:     r.TaskId,
		AgentID:    r.AgentId,
		ExitCode:   r.ExitCode,
		Stdout:     r.Stdout,
		Stderr:     r.Stderr,
		DurationMs: r.DurationMs,
		ClaimEpoch: r.ClaimEpoch,
	}
	if r.FinishedAt != nil {
		out.FinishedAt = r.FinishedAt.AsTime()
	}
	return out
}

// scheduleResponse 对齐 controlplane Schedule 的 json tag。
type scheduleResponse struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenantID"`
	Name        string    `json:"name"`
	CronExpr    string    `json:"cronExpr"`
	TaskType    string    `json:"taskType"`
	Command     string    `json:"command"`
	Content     string    `json:"content"`
	Path        string    `json:"path"`
	AgentID     string    `json:"agentID"`
	Enabled     bool      `json:"enabled"`
	LastFiredAt time.Time `json:"lastFiredAt"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func scheduleToResponse(s *taskv1.Schedule) scheduleResponse {
	if s == nil {
		return scheduleResponse{}
	}
	out := scheduleResponse{
		ID:       s.Id,
		TenantID: s.TenantId,
		Name:     s.Name,
		CronExpr: s.CronExpr,
		TaskType: s.TaskType,
		Command:  s.Command,
		Content:  s.Content,
		Path:     s.Path,
		AgentID:  s.AgentId,
		Enabled:  s.Enabled,
	}
	if s.LastFiredAt != nil {
		out.LastFiredAt = s.LastFiredAt.AsTime()
	}
	if s.CreatedAt != nil {
		out.CreatedAt = s.CreatedAt.AsTime()
	}
	if s.UpdatedAt != nil {
		out.UpdatedAt = s.UpdatedAt.AsTime()
	}
	return out
}

func responseToScheduleProto(s *scheduleResponse) *taskv1.Schedule {
	if s == nil {
		return nil
	}
	return &taskv1.Schedule{
		Id:       s.ID,
		TenantId: s.TenantID,
		Name:     s.Name,
		CronExpr: s.CronExpr,
		TaskType: s.TaskType,
		Command:  s.Command,
		Content:  s.Content,
		Path:     s.Path,
		AgentId:  s.AgentID,
		Enabled:  s.Enabled,
	}
}

// ============ 工具 ============

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeInternalError 500 统一出口：原始 err 只写服务端日志，客户端仅收到固定脱敏文案
// （防表名/SQL 片段/内部地址等实现细节随错误体泄露）。
func writeInternalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	logx.Error(r.Context(), "internal error: "+op, err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}

// writeAuthError 将认证错误映射到 HTTP 状态码。
func writeAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errInvalidToken):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, errTenantMismatch):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, errAuthRequired):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, errTenantRequired):
		writeError(w, http.StatusForbidden, err.Error())
	default:
		writeError(w, http.StatusUnauthorized, err.Error())
	}
}

// writeServiceError 将 service 层错误映射到 HTTP 状态码（对齐 gRPC server.go 的映射）。
func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrTaskInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrTaskNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrScheduleNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrResultNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrBatchNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrClaimEpochMismatch):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, service.ErrTaskConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		// 未知 service 错误：原始 err 只进服务端日志，不随响应体外泄。
		logx.Error(context.Background(), "internal error: task-svc writeServiceError", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

// parseInt32 解析查询参数为 int32，空/非法返回 0。
func parseInt32(s string) int32 {
	var n int32
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int32(c-'0')
	}
	return n
}
