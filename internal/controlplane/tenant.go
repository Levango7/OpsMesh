package controlplane

// tenant.go 实现 Phase 6 租户管理 HTTP handler（CRUD + 启停）。
//
// API 端点：
//   - GET    /api/v1/tenants        列出租户
//   - POST   /api/v1/tenants        创建租户
//   - GET    /api/v1/tenants/{id}   租户详情
//   - PUT    /api/v1/tenants/{id}   更新租户
//   - DELETE /api/v1/tenants/{id}   删除租户
//   - POST   /api/v1/tenants/{id}/suspend  暂停租户
//   - POST   /api/v1/tenants/{id}/activate 激活租户
//
// 设计要点（与 webhook.go 风格一致）：
//   - 鉴权：需 tenant:read/tenant:write 权限；
//   - 错误响应统一 {"error": "message"} 格式；
//   - 用 decodeJSONBody 解析请求体。

import (
	"net/http"
	"strings"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// handleTenants 统一处理 /api/v1/tenants：
//   - GET：列出租户
//   - POST：创建租户
func (s *Server) handleTenants(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleListTenants(w, r)
	case http.MethodPost:
		s.handleCreateTenant(w, r)
	default:
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// handleListTenants 处理 GET /api/v1/tenants：列出租户。
func (s *Server) handleListTenants(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requirePermission(w, r, "tenant:read"); !ok {
		return
	}
	tenants := s.store.ListTenants(r.Context())
	// ADR-2026-11-15 §ADR-3：同 users 的分页契约（page 存在时带 total/page/hasMore）。
	page, pageSize := paginate.ParsePagination(r.URL.Query())
	if page == 0 {
		paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{"tenants": tenants})
		return
	}
	total := len(tenants)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"tenants": tenants[start:end], "total": total, "page": page, "pageSize": pageSize, "hasMore": end < total,
	})
}

// handleCreateTenant 处理 POST /api/v1/tenants：创建租户。
func (s *Server) handleCreateTenant(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.requirePermission(w, r, "tenant:write")
	if !ok {
		return
	}
	var body store.Tenant
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	if body.Name == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if body.Status == "" {
		body.Status = store.TenantStatusActive
	}
	created := s.store.CreateTenant(r.Context(), &body)
	if created == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "create tenant failed"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "tenant_create", Target: created.ID, Detail: sanitizeAuditDetail("name=" + created.Name),
	})
	paginate.WriteJSON(w, http.StatusCreated, created)
}

// handleTenantRouting 分派 /api/v1/tenants/{id} 子路径。
func (s *Server) handleTenantRouting(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/tenants/")
	if rest == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "tenant id required"})
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if id == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "tenant id required"})
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			s.handleGetTenant(w, r, id)
		case http.MethodPut:
			s.handleUpdateTenant(w, r, id)
		case http.MethodDelete:
			s.handleDeleteTenant(w, r, id)
		default:
			paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
		return
	}
	action := parts[1]
	switch action {
	case "suspend":
		s.handleSuspendTenant(w, r, id)
	case "activate":
		s.handleActivateTenant(w, r, id)
	default:
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "unknown sub-path: " + action})
	}
}

// handleGetTenant 处理 GET /api/v1/tenants/{id}：租户详情。
func (s *Server) handleGetTenant(w http.ResponseWriter, r *http.Request, id string) {
	if _, ok := s.requirePermission(w, r, "tenant:read"); !ok {
		return
	}
	t, ok := s.store.GetTenant(r.Context(), id)
	if !ok || t == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "tenant not found"})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, t)
}

// handleUpdateTenant 处理 PUT /api/v1/tenants/{id}：更新租户。
func (s *Server) handleUpdateTenant(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "tenant:write")
	if !ok {
		return
	}
	var body store.Tenant
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	body.ID = id
	updated, ok := s.store.UpdateTenant(r.Context(), &body)
	if !ok || updated == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "tenant not found"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "tenant_update", Target: id, Detail: sanitizeAuditDetail("name=" + updated.Name),
	})
	paginate.WriteJSON(w, http.StatusOK, updated)
}

// handleDeleteTenant 处理 DELETE /api/v1/tenants/{id}：删除租户。
//
// L3 级联清理加固：
//   - 平台租户 "default" 拒绝删除（409 Conflict），防止误删平台根租户导致系统瘫痪；
//   - 删除成功后对该租户的 APIKey/Webhook/Script/Task/Device/Alert/Subscription/Invoice
//     七域执行循环 Delete，避免租户删除后子资源成为孤儿；
//   - Plugin 为平台级资源，不按租户隔离，跳过；
//   - Agent 无独立 store 方法（Agent 归属 device，随 Device 级联退役）。
//
// NOTE: 若未来新增租户级域，必须在此追加级联清理。
func (s *Server) handleDeleteTenant(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "tenant:write")
	if !ok {
		return
	}
	// L3 平台租户保护：禁止删除 "default" 租户。
	if id == "default" {
		paginate.WriteJSON(w, http.StatusConflict, map[string]string{"error": "cannot delete platform tenant 'default'"})
		return
	}
	if !s.store.DeleteTenant(r.Context(), id) {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "tenant not found"})
		return
	}
	// L3 全域级联清理：按 tenantID 删除所有租户级资源，避免孤儿与跨租户泄露。
	// store 已有按 tenantID 的 List+Delete 方法，handler 侧聚合调用确保孤儿资源被清。
	for _, k := range s.store.ListAPIKeys(r.Context(), id) {
		if k != nil {
			s.store.DeleteAPIKey(r.Context(), id, k.ID)
		}
	}
	for _, wh := range s.store.ListWebhooks(r.Context(), id) {
		if wh != nil {
			s.store.DeleteWebhook(r.Context(), id, wh.ID)
		}
	}
	for _, sc := range s.store.ListScripts(r.Context(), id) {
		if sc != nil {
			s.store.DeleteScript(r.Context(), id, sc.ID)
		}
	}

	// 级联清理 Task：按 tenantID 删除所有任务。
	for _, t := range s.store.AllTasks(r.Context(), id) {
		if t != nil {
			s.store.DeleteTask(r.Context(), t.TaskID, id)
		}
	}

	// 级联清理 Device：按 tenantID 退役所有设备。
	for _, seg := range s.store.Snapshot(r.Context(), id) {
		for i := range seg {
			d := &seg[i]
			s.store.RetireDevice(r.Context(), d.DeviceID, id)
		}
	}

	// 级联清理 Alert 规则：按 tenantID 删除所有告警规则。
	for _, rule := range s.store.ListAlertRules(r.Context(), id) {
		if rule != nil {
			s.store.DeleteAlertRule(r.Context(), rule.ID, id)
		}
	}

	// 级联清理 Subscription/Invoice：按 tenantID 删除。
	for _, sub := range s.store.ListSubscriptions(r.Context(), id) {
		if sub != nil {
			s.store.DeleteSubscription(r.Context(), sub.ID, id)
		}
	}
	for _, inv := range s.store.ListInvoices(r.Context(), id) {
		if inv != nil {
			s.store.DeleteInvoice(r.Context(), inv.ID, id)
		}
	}

	// 级联清理 SLO。
	for _, slo := range s.store.ListSLOs(r.Context(), id) {
		if slo != nil {
			s.store.DeleteSLO(r.Context(), id, slo.ID)
		}
	}

	// 级联清理 K8sCluster。
	for _, c := range s.store.ListK8sClusters(r.Context(), id) {
		if c != nil {
			s.store.DeleteK8sCluster(r.Context(), c.ID)
		}
	}

	// 级联清理 OSTemplate / MiddlewareTemplate。
	for _, t := range s.store.ListOSTemplates(r.Context(), id) {
		if t != nil {
			s.store.DeleteOSTemplate(r.Context(), t.ID)
		}
	}
	for _, t := range s.store.ListMiddlewareTemplates(r.Context(), id) {
		if t != nil {
			s.store.DeleteMiddlewareTemplate(r.Context(), t.ID)
		}
	}

	// 级联清理 Silence。
	for _, sil := range s.store.ListSilences(r.Context(), id) {
		if sil != nil {
			s.store.DeleteSilence(r.Context(), sil.ID, id)
		}
	}

	// 级联清理 NotifyChannel / NotifyTemplate。
	for _, ch := range s.store.ListNotifyChannels(r.Context(), id) {
		if ch != nil {
			s.store.DeleteNotifyChannel(r.Context(), ch.ID, id)
		}
	}
	for _, nt := range s.store.ListNotifyTemplates(r.Context(), id) {
		if nt != nil {
			s.store.DeleteNotifyTemplate(r.Context(), nt.ID, id)
		}
	}

	// 级联清理 GatewayRoute。
	for _, gr := range s.store.ListGatewayRoutes(r.Context(), id) {
		if gr != nil {
			s.store.DeleteGatewayRoute(r.Context(), id, gr.ID)
		}
	}

	// 级联清理 Config（key 为配置键）。
	for _, cfg := range s.store.ListConfigs(r.Context(), id) {
		if cfg != nil {
			s.store.DeleteConfig(r.Context(), id, cfg.Key)
		}
	}

	// 级联清理 Secret（key 为密钥键）。
	for _, sec := range s.store.ListSecrets(r.Context(), id) {
		if sec != nil {
			s.store.DeleteSecret(r.Context(), id, sec.Key)
		}
	}

	// 级联清理 TrafficPolicy。
	for _, tp := range s.store.ListPolicies(r.Context(), id) {
		if tp != nil {
			s.store.DeletePolicy(r.Context(), id, tp.ID)
		}
	}

	// 级联清理 PipelineTemplate。
	for _, pt := range s.store.ListTemplates(r.Context(), id) {
		if pt != nil {
			s.store.DeleteTemplate(r.Context(), id, pt.ID)
		}
	}

	// 级联清理 ArgoCDApp。
	for _, app := range s.store.ListApps(r.Context(), id) {
		if app != nil {
			s.store.DeleteApp(r.Context(), id, app.ID)
		}
	}

	// 级联清理 ComplianceReport。
	for _, rep := range s.store.ListReports(r.Context(), id) {
		if rep != nil {
			s.store.DeleteReport(r.Context(), id, rep.ID)
		}
	}

	// 级联清理 Backup。
	for _, bk := range s.store.ListBackups(r.Context(), id) {
		if bk != nil {
			s.store.DeleteBackup(r.Context(), id, bk.ID)
		}
	}

	// 级联清理 NetworkDevice。
	for _, nd := range s.store.ListNetworkDevices(r.Context(), id) {
		if nd != nil {
			s.store.DeleteNetworkDevice(r.Context(), id, nd.ID)
		}
	}

	// 级联清理 AutomationRule。
	for _, ar := range s.store.ListAutomationRules(r.Context(), id) {
		if ar != nil {
			s.store.DeleteAutomationRule(r.Context(), id, ar.ID)
		}
	}

	// 级联清理 CloudAccount / CloudResource。
	offset, limit := 0, 1000
	for {
		accounts, total, err := s.store.ListCloudAccounts(r.Context(), id, offset, limit)
		if err != nil {
			break
		}
		for _, a := range accounts {
			if a != nil {
				_ = s.store.DeleteCloudAccount(r.Context(), a.ID) //nolint:errcheck // best-effort 级联清理
			}
		}
		offset += len(accounts)
		if len(accounts) == 0 || offset >= total {
			break
		}
	}
	offset, limit = 0, 1000
	for {
		resources, total, err := s.store.ListCloudResources(r.Context(), id, "", "", offset, limit)
		if err != nil {
			break
		}
		for _, res := range resources {
			if res != nil {
				_ = s.store.DeleteCloudResource(r.Context(), res.ID) //nolint:errcheck // 同上
			}
		}
		offset += len(resources)
		if len(resources) == 0 || offset >= total {
			break
		}
	}

	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "tenant_delete", Target: id,
		Detail: "cascade:apikeys,webhooks,scripts,tasks,devices,alerts,subscriptions,invoices,slos,k8sclusters,ostemplates,middlewaretemplates,silences,notifychannels,notifytemplates,gatewayroutes,configs,secrets,trafficpolicies,pipelinetemplates,argocdapps,compliancereports,backups,networkdevices,automationrules,cloudaccounts,cloudresources",
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleSuspendTenant 处理 POST /api/v1/tenants/{id}/suspend：暂停租户。
func (s *Server) handleSuspendTenant(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "tenant:write")
	if !ok {
		return
	}
	t, ok := s.store.GetTenant(r.Context(), id)
	if !ok || t == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "tenant not found"})
		return
	}
	t.Status = store.TenantStatusSuspended
	updated, ok := s.store.UpdateTenant(r.Context(), t)
	if !ok || updated == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "suspend tenant failed"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "tenant_suspend", Target: id, Detail: "",
	})
	paginate.WriteJSON(w, http.StatusOK, updated)
}

// handleActivateTenant 处理 POST /api/v1/tenants/{id}/activate：激活租户。
func (s *Server) handleActivateTenant(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "tenant:write")
	if !ok {
		return
	}
	t, ok := s.store.GetTenant(r.Context(), id)
	if !ok || t == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "tenant not found"})
		return
	}
	t.Status = store.TenantStatusActive
	updated, ok := s.store.UpdateTenant(r.Context(), t)
	if !ok || updated == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "activate tenant failed"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "tenant_activate", Target: id, Detail: "",
	})
	paginate.WriteJSON(w, http.StatusOK, updated)
}
