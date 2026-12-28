// server_approval.go 实现 M5 审批 API：
//   - GET    /api/v1/approval/flows             列表审批流
//   - POST   /api/v1/approval/flows             创建审批流
//   - PUT    /api/v1/approval/flows/{id}        更新审批流
//   - DELETE /api/v1/approval/flows/{id}        删除审批流
//   - GET    /api/v1/approval/requests          列表审批请求（?status=pending）
//   - POST   /api/v1/approval/requests          提交审批请求
//   - GET    /api/v1/approval/requests/{id}     审批请求详情
//   - POST   /api/v1/approval/requests/{id}/approve 审批通过
//   - POST   /api/v1/approval/requests/{id}/reject  审批拒绝
//   - POST   /api/v1/approval/requests/{id}/cancel  取消审批
//   - GET    /api/v1/approval/pending           待我审批列表
//   - GET    /api/v1/approval/requests/{id}/history 审批历史
//
// 依赖 internal/approval 包（Engine/Flow/Request/History）。
// Server 持有 *approval.Engine 实例（在 NewServer 中构造）。
package controlplane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/approval"
	"github.com/Levango7/OpsMesh/internal/events"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// ============================================================================
// 审批流 CRUD
// ============================================================================

// approvalTenantMismatch 统一租户隔离判据：调用方租户与目标对象归属租户均非空且不等
// 即视为跨租户操作（调用方应返回 403 tenant mismatch）。
//
// 本文件审批 handler 的租户校验此前不一致：flow GET / request GET / history 有校验，
// 而 flow PUT/DELETE、request submit/approve/reject/cancel 漏校验（同租户单租户下不可见，
// 跨租户可按 ID 直接改/删/批他租户的审批对象）。统一收口到本函数。
func approvalTenantMismatch(actxTenant, targetTenant string) bool {
	return actxTenant != "" && targetTenant != "" && targetTenant != actxTenant
}

// approvalRequestTenant 返回审批请求的归属租户；请求不存在时返回 ""（交由引擎按原
// 错误路径报错，不改变 not-found 的状态码）。
func approvalRequestTenant(e *approval.Engine, id string) string {
	if e == nil {
		return ""
	}
	if req, err := e.GetRequest(id); err == nil && req != nil {
		return req.TenantID
	}
	return ""
}

// approvalCallerIsHuman 判定审批决策（approve/reject）调用方是否为人类身份：
//   - API Key（Authorization: Bearer om_* / X-API-Key）是服务身份，不得参与审批决策；
//   - 联邦入站（X-Federation-Forwarded）是 peer 控制面的服务身份，不得参与审批决策；
//   - 无 userID（既无人类凭证也未由可信网关注入 X-User-Id）同样拒绝。
//
// 注意：API Key 调用方可同时携带伪造的 X-User-Id 头（demo/trust-gateway 下
// requireTenantContext 只取头不验来源），因此必须先排除 API Key 再取 userID，
// 否则可冒充审批人。审批撤回（cancel）属请求方动作，不受本判据限制。
func approvalCallerIsHuman(r *http.Request, userID string) bool {
	if _, ok := extractAPIKey(r); ok {
		return false
	}
	if r.Header.Get("X-Federation-Forwarded") == "1" {
		return false
	}
	return strings.TrimSpace(userID) != ""
}

// handleApprovalFlows 处理 /api/v1/approval/flows（GET 列表 / POST 创建）。
func (s *Server) handleApprovalFlows(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.approvalListFlows(w, r)
	case http.MethodPost:
		s.approvalCreateFlow(w, r)
	default:
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// approvalListFlows GET /api/v1/approval/flows：列表审批流（按租户过滤）。
func (s *Server) approvalListFlows(w http.ResponseWriter, r *http.Request) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:read"); !ok {
		return
	}
	flows := s.approvalEngine.ListFlows(actx.TenantID)
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"flows": flows,
		"total": len(flows),
	})
}

// approvalCreateFlow POST /api/v1/approval/flows：创建审批流。
func (s *Server) approvalCreateFlow(w http.ResponseWriter, r *http.Request) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:write"); !ok {
		return
	}
	var f approval.ApprovalFlow
	if err := decodeJSONBody(w, r, &f); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if f.TenantID == "" {
		f.TenantID = actx.TenantID
	}
	if approvalTenantMismatch(actx.TenantID, f.TenantID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	if f.ID == "" {
		f.ID = genBatchID("flow")
	}
	if err := s.approvalEngine.CreateFlow(&f); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "approval_flow_create", Target: f.ID,
		Detail: "create approval flow",
	})
	if s.bus != nil {
		s.bus.Publish(r.Context(), events.Event{
			TenantID: actx.TenantID, UserID: actx.UserID,
			Action: "approval_flow_create", Target: f.ID, Level: events.LevelInfo,
		})
	}
	// 返回引擎实际存储的 clone：CreatedAt/UpdatedAt 已填充，避免返回请求里的零时间。
	stored, err := s.approvalEngine.GetFlow(f.ID)
	if err != nil {
		writeInternalError(r.Context(), w, "approval.getFlow", err)
		return
	}
	paginate.WriteJSON(w, http.StatusCreated, stored)
}

// handleApprovalFlowRouting 处理 /api/v1/approval/flows/{id}（GET/PUT/DELETE）。
func (s *Server) handleApprovalFlowRouting(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/approval/flows/")
	if id == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "flow id required"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.approvalGetFlow(w, r, id)
	case http.MethodPut:
		s.approvalUpdateFlow(w, r, id)
	case http.MethodDelete:
		s.approvalDeleteFlow(w, r, id)
	default:
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) approvalGetFlow(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:read"); !ok {
		return
	}
	f, err := s.approvalEngine.GetFlow(id)
	if err != nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if approvalTenantMismatch(actx.TenantID, f.TenantID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, f)
}

func (s *Server) approvalUpdateFlow(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:write"); !ok {
		return
	}
	var f approval.ApprovalFlow
	if err := decodeJSONBody(w, r, &f); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	f.ID = id
	if f.TenantID == "" {
		f.TenantID = actx.TenantID
	}
	// 租户隔离：按 ID 改他租户的流（含 body 里伪报别租户 TenantID）一律 403。
	if existing, err := s.approvalEngine.GetFlow(id); err == nil && approvalTenantMismatch(actx.TenantID, existing.TenantID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	if approvalTenantMismatch(actx.TenantID, f.TenantID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	if err := s.approvalEngine.UpdateFlow(&f); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "approval_flow_update", Target: id,
		Detail: "update approval flow",
	})
	stored, err := s.approvalEngine.GetFlow(id)
	if err != nil {
		writeInternalError(r.Context(), w, "approval.getFlow", err)
		return
	}
	paginate.WriteJSON(w, http.StatusOK, stored)
}

func (s *Server) approvalDeleteFlow(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:write"); !ok {
		return
	}
	// 租户隔离：按 ID 删他租户的流一律 403（流不存在仍走下方 DeleteFlow → 404）。
	if existing, err := s.approvalEngine.GetFlow(id); err == nil && approvalTenantMismatch(actx.TenantID, existing.TenantID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	if err := s.approvalEngine.DeleteFlow(id); err != nil {
		if errors.Is(err, approval.ErrFlowInUse) {
			paginate.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "approval_flow_delete", Target: id,
		Detail: "delete approval flow",
	})
	if s.bus != nil {
		s.bus.Publish(r.Context(), events.Event{
			TenantID: actx.TenantID, UserID: actx.UserID,
			Action: "approval_flow_delete", Target: id, Level: events.LevelInfo,
		})
	}
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": id})
}

// ============================================================================
// 审批请求生命周期
// ============================================================================

// handleApprovalRequests 处理 /api/v1/approval/requests（GET 列表 / POST 提交）。
func (s *Server) handleApprovalRequests(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.approvalListRequests(w, r)
	case http.MethodPost:
		s.approvalSubmitRequest(w, r)
	default:
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) approvalListRequests(w http.ResponseWriter, r *http.Request) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:read"); !ok {
		return
	}
	status := r.URL.Query().Get("status")
	reqs := s.approvalEngine.ListRequests(actx.TenantID, status)
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"requests": reqs,
		"total":    len(reqs),
	})
}

func (s *Server) approvalSubmitRequest(w http.ResponseWriter, r *http.Request) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:write"); !ok {
		return
	}
	var req approval.ApprovalRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.TenantID == "" {
		req.TenantID = actx.TenantID
	}
	if approvalTenantMismatch(actx.TenantID, req.TenantID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	if req.Operator == "" {
		req.Operator = actx.UserID
	}
	if req.ID == "" {
		req.ID = genBatchID("apr")
	}
	if req.Status == "" {
		req.Status = approval.StatusPending
	}
	// 幂等键：body.idempotency_key 或 Idempotency-Key 头；同键重试返回首次请求，
	// 不新建第二个审批（网络重试/双击安全）。
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}
	submitted, _, err := s.approvalEngine.SubmitIdempotent(&req)
	if err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if submitted != nil {
		req = *submitted
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "approval_submit", Target: req.ID,
		Detail: sanitizeAuditDetail("submit approval: " + req.TriggerType + " " + req.Target),
	})
	if s.bus != nil {
		s.bus.Publish(r.Context(), events.Event{
			TenantID: actx.TenantID, UserID: actx.UserID,
			Action: "approval_submit", Target: req.ID, Level: events.LevelInfo,
			Detail: sanitizeAuditDetail("approval: " + req.TriggerType),
		})
	}
	paginate.WriteJSON(w, http.StatusCreated, &req)
}

// handleApprovalRequestRouting 处理 /api/v1/approval/requests/{id}[/approve|/reject|/cancel|/history]。
func (s *Server) handleApprovalRequestRouting(w http.ResponseWriter, r *http.Request) {
	idAndRest := strings.TrimPrefix(r.URL.Path, "/api/v1/approval/requests/")
	if idAndRest == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "request id required"})
		return
	}
	parts := strings.SplitN(idAndRest, "/", 2)
	id := parts[0]
	if len(parts) == 1 {
		// GET /api/v1/approval/requests/{id}
		if r.Method != http.MethodGet {
			paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.approvalGetRequest(w, r, id)
		return
	}
	switch parts[1] {
	case "approve":
		if r.Method != http.MethodPost {
			paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.approvalApproveRequest(w, r, id)
	case "reject":
		if r.Method != http.MethodPost {
			paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.approvalRejectRequest(w, r, id)
	case "cancel":
		if r.Method != http.MethodPost {
			paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.approvalCancelRequest(w, r, id)
	case "history":
		if r.Method != http.MethodGet {
			paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.approvalGetHistory(w, r, id)
	default:
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

func (s *Server) approvalGetRequest(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:read"); !ok {
		return
	}
	req, err := s.approvalEngine.GetRequest(id)
	if err != nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if approvalTenantMismatch(actx.TenantID, req.TenantID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, req)
}

func (s *Server) approvalApproveRequest(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:approve"); !ok {
		return
	}
	if approvalTenantMismatch(actx.TenantID, approvalRequestTenant(s.approvalEngine, id)) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	if !approvalCallerIsHuman(r, actx.UserID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "approval decision requires a human user identity (API keys and service identities cannot approve)"})
		return
	}
	var body struct {
		Comment string `json:"comment"`
	}
	// comment 为可选字段：空 body 视为空注释；非法 JSON 返回 400。
	if derr := decodeJSONBody(w, r, &body); derr != nil && !errors.Is(derr, io.EOF) {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if err := s.approvalEngine.Approve(id, actx.UserID, body.Comment); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "approval_approve", Target: id,
		Detail: sanitizeAuditDetail("approve: " + body.Comment),
	})
	if s.bus != nil {
		s.bus.Publish(r.Context(), events.Event{
			TenantID: actx.TenantID, UserID: actx.UserID,
			Action: "approval_approve", Target: id, Level: events.LevelInfo,
		})
	}
	s.publishEvent(r.Context(), "approval_status", actx.TenantID, map[string]string{
		"requestID": id, "status": "approved",
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "approved", "id": id})
}

func (s *Server) approvalRejectRequest(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:approve"); !ok {
		return
	}
	if approvalTenantMismatch(actx.TenantID, approvalRequestTenant(s.approvalEngine, id)) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	if !approvalCallerIsHuman(r, actx.UserID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "approval decision requires a human user identity (API keys and service identities cannot approve)"})
		return
	}
	var body struct {
		Comment string `json:"comment"`
	}
	// comment 为可选字段：空 body 视为空注释；非法 JSON 返回 400。
	if derr := decodeJSONBody(w, r, &body); derr != nil && !errors.Is(derr, io.EOF) {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if err := s.approvalEngine.Reject(id, actx.UserID, body.Comment); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "approval_reject", Target: id,
		Detail: sanitizeAuditDetail("reject: " + body.Comment),
	})
	if s.bus != nil {
		s.bus.Publish(r.Context(), events.Event{
			TenantID: actx.TenantID, UserID: actx.UserID,
			Action: "approval_reject", Target: id, Level: events.LevelInfo,
		})
	}
	s.publishEvent(r.Context(), "approval_status", actx.TenantID, map[string]string{
		"requestID": id, "status": "rejected",
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "rejected", "id": id})
}

func (s *Server) approvalCancelRequest(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:write"); !ok {
		return
	}
	if approvalTenantMismatch(actx.TenantID, approvalRequestTenant(s.approvalEngine, id)) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	if err := s.approvalEngine.Cancel(id, actx.UserID); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "approval_cancel", Target: id,
		Detail: "cancel approval request",
	})
	s.publishEvent(r.Context(), "approval_status", actx.TenantID, map[string]string{
		"requestID": id, "status": "cancelled",
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "cancelled", "id": id})
}

func (s *Server) approvalGetHistory(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:read"); !ok {
		return
	}
	h, err := s.approvalEngine.GetHistory(id)
	if err != nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	// 租户隔离：通过请求归属校验（GetHistory 已校验请求存在）。
	if approvalTenantMismatch(actx.TenantID, approvalRequestTenant(s.approvalEngine, id)) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return
	}
	// 前端 store.fetchHistory 读取 r.history 数组；不要返回 {RequestID,Timeline} 包装对象。
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{"history": h.Timeline})
}

// ============================================================================
// 待我审批列表
// ============================================================================

// handleApprovalPending 处理 GET /api/v1/approval/pending：待我审批列表。
func (s *Server) handleApprovalPending(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "approval:read"); !ok {
		return
	}
	pending := s.approvalEngine.ListPendingApprovals(actx.UserID)
	// 按租户过滤（ListPendingApprovals 已按用户过滤，但跨租户场景下再过滤一次）。
	// sameTenant 归一空租户为 default：空租户上下文不再跳过过滤（fail-closed）。
	filtered := make([]*approval.ApprovalRequest, 0, len(pending))
	for _, p := range pending {
		if sameTenant(actx.TenantID, p.TenantID) {
			filtered = append(filtered, p)
		}
	}
	pending = filtered
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"pending": pending,
		"total":   len(pending),
	})
}

// suppress unused import warnings (json used in case future expansion).
var _ = json.Marshal
var _ = time.Now
