// auth_roles.go 实现角色管理 handler：/api/v1/roles CRUD。
//
// 从 auth.go 拆分而来（纯代码移动，未修改任何逻辑）。依赖 auth.go 中的
// requirePermission 鉴权中间件、userFromToken、randHexID helper，
// 以及 server.go 中的 writeJSON/decodeJSONBody 响应 helper。
package controlplane

import (
	"net/http"
	"strings"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// ============================================================================
// 角色管理 handler：/api/v1/roles
// ============================================================================

// handleRoles 统一处理 /api/v1/roles：
//   - GET：列出全部角色（需 role:read 权限，但为简化前端展示，登录用户均可查看）
//   - POST：创建角色（需 role:write 权限）
func (s *Server) handleRoles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleListRoles(w, r)
	case http.MethodPost:
		s.handleCreateRole(w, r)
	default:
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// handleListRoles 处理 GET /api/v1/roles：列出全部角色。
// 鉴权：仅需有效 token（登录用户均可查看角色列表，便于前端角色选择下拉框）。
func (s *Server) handleListRoles(w http.ResponseWriter, r *http.Request) {
	if _, err := s.userFromToken(r); err != nil {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{"roles": s.store.ListRoles(r.Context())})
}

// ensureGrantablePermissions 校验「权限上限」：调用方只能授予自己已持有的权限。
// 持有 role:write 的非管理员角色（如自定义运维角色）若可创建/修改含任意权限的角色，
// 再把该角色挂到自己名下即可提权到 admin；此校验堵住该提权路径。
// 返回首个调用方未持有的权限（空串表示全部可授予）。
func ensureGrantablePermissions(callerPerms, requested []string) string {
	held := make(map[string]struct{}, len(callerPerms))
	for _, p := range callerPerms {
		held[p] = struct{}{}
	}
	for _, p := range requested {
		if _, ok := held[p]; !ok {
			return p
		}
	}
	return ""
}

// handleCreateRole 处理 POST /api/v1/roles：创建角色（需 role:write 权限）。
// 请求体：{name, description, permissions[]}。
func (s *Server) handleCreateRole(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.requirePermission(w, r, "role:write")
	if !ok {
		return
	}
	var body struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		logx.Error(r.Context(), "controlplane: handleCreateRole 解析请求体失败", err,
			"userID", caller.ID, "action", "role_create")
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if body.Name == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "role name is required"})
		return
	}
	// 权限上限：调用方不得授予自己未持有的权限（防 role:write 提权）。
	if over := ensureGrantablePermissions(s.userPermissions(caller), body.Permissions); over != "" {
		s.auditAuthzDenied(r, "role:write", "cannot grant unheld permission: "+over)
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "cannot grant permissions caller does not hold: " + over})
		return
	}
	role := &store.Role{
		ID:          randHexID("role"),
		Name:        body.Name,
		Description: body.Description,
		Permissions: body.Permissions,
	}
	if s.store.CreateRole(r.Context(), role) == nil {
		paginate.WriteJSON(w, http.StatusConflict, map[string]string{"error": "role name already exists"})
		return
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "role_create", Target: role.ID, Detail: sanitizeAuditDetail("name=" + role.Name),
	})
	paginate.WriteJSON(w, http.StatusCreated, role)
}

// handleRoleRouting 分派 /api/v1/roles/{id} 子路径：
//   - GET /api/v1/roles/{id}：角色详情（TD-60 A-7，与 auth-svc GET /roles/{id} 对齐；
//     鉴权与列表同口径——仅需有效登录，便于前端角色选择/详情页）
//   - PUT /api/v1/roles/{id}：更新角色（需 role:write 权限）
//   - DELETE /api/v1/roles/{id}：删除角色（需 role:delete 权限）
func (s *Server) handleRoleRouting(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/roles/")
	if idx := strings.Index(id, "/"); idx >= 0 {
		id = id[:idx]
	}
	if id == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "role id required"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.handleGetRole(w, r, id)
	case http.MethodPut:
		s.handleUpdateRole(w, r, id)
	case http.MethodDelete:
		s.handleDeleteRole(w, r, id)
	default:
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// handleGetRole 处理 GET /api/v1/roles/{id}：返回单个角色详情（TD-60 A-7 能力补齐，
// auth-svc 侧同路径 GET 已存在；404 文案与 handleUpdateRole 一致）。
func (s *Server) handleGetRole(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := s.userFromToken(r); err != nil {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	role := s.store.GetRole(r.Context(), id)
	if role == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "role not found"})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, role)
}

// handleUpdateRole 处理 PUT /api/v1/roles/{id}：更新角色 description/permissions（需 role:write 权限）。
func (s *Server) handleUpdateRole(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "role:write")
	if !ok {
		return
	}
	var body struct {
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		logx.Error(r.Context(), "controlplane: handleUpdateRole 解析请求体失败", err,
			"userID", caller.ID, "roleID", id, "action", "role_update")
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	existing := s.store.GetRole(r.Context(), id)
	if existing == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "role not found"})
		return
	}
	if body.Description != "" {
		existing.Description = body.Description
	}
	if body.Permissions != nil {
		// 权限上限：调用方不得授予自己未持有的权限（防 role:write 提权）。
		if over := ensureGrantablePermissions(s.userPermissions(caller), body.Permissions); over != "" {
			s.auditAuthzDenied(r, "role:write", "cannot grant unheld permission: "+over)
			paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "cannot grant permissions caller does not hold: " + over})
			return
		}
		existing.Permissions = body.Permissions
	}
	if !s.store.UpdateRole(r.Context(), existing) {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "role not found"})
		return
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "role_update", Target: id, Detail: "updated via HTTP",
	})
	paginate.WriteJSON(w, http.StatusOK, s.store.GetRole(r.Context(), id))
}

// handleDeleteRole 处理 DELETE /api/v1/roles/{id}：删除角色（需 role:delete 权限）。
func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "role:delete")
	if !ok {
		return
	}
	if s.store.GetRole(r.Context(), id) == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "role not found"})
		return
	}
	if !s.store.DeleteRole(r.Context(), id) {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "role not found"})
		return
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "role_delete", Target: id, Detail: "deleted via HTTP",
	})
	w.WriteHeader(http.StatusNoContent)
}
