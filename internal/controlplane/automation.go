package controlplane

// automation.go 实现 Phase 4 自动化闭环 HTTP handler（规则 CRUD + 启停 + 测试 + 执行历史）。
//
// API 端点：
//   - GET    /api/v1/automation/rules           列出规则
//   - POST   /api/v1/automation/rules           创建规则
//   - GET    /api/v1/automation/rules/{id}      规则详情
//   - PUT    /api/v1/automation/rules/{id}      更新规则
//   - DELETE /api/v1/automation/rules/{id}      删除规则
//   - POST   /api/v1/automation/rules/{id}/enable  启用规则
//   - POST   /api/v1/automation/rules/{id}/disable 禁用规则
//   - POST   /api/v1/automation/rules/{id}/test    测试规则
//   - GET    /api/v1/automation/executions      执行历史
//   - GET    /api/v1/automation/executions/{id}    执行详情
//
// 设计要点（与 traffic.go 风格一致）：
//   - 用 s.requireTenantContext(w, r) 提取租户；
//   - 错误响应统一 {"error": "message"} 格式；
//   - 用 decodeJSONBody 解析请求体；
//   - 鉴权：需 automation:read/automation:write 权限。
//   - 真实执行：通过 automationExecutor 接口执行动作（execute_task/send_notify/scale/restart/isolate）。

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/automation"
	"github.com/Levango7/OpsMesh/internal/events"
	"github.com/Levango7/OpsMesh/internal/notify"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// automationExecutor 实现 automation.Executor 接口，将动作路由到 store/notifier。
type automationExecutor struct {
	store    store.Store
	notifier *notify.Notifier
	bus      events.Bus
}

// requireTargetAgent 校验动作目标设备属于规则租户（P0-6）。
// 规则的动作参数（device_id）来自用户规则定义，而引擎按规则租户执行；
// 若目标 agent 属他租户，任务队列会按 agent_id 把它交给对方 agent 执行。
// deviceID 为空表示该动作未指定目标设备（既有行为：任务 AgentID 为空、无人领取），
// 此时跳过校验，保持既有语义不回归。
func (a *automationExecutor) requireTargetAgent(tenantID, deviceID string) error {
	if deviceID == "" {
		return nil
	}
	if _, err := tenantAgentIn(a.store, deviceID, tenantID); err != nil {
		return err
	}
	return nil
}

// ExecuteTask 在指定设备上创建并下发 shell 任务。
func (a *automationExecutor) ExecuteTask(tenantID, deviceID, command string, params map[string]string) (string, error) {
	if err := a.requireTargetAgent(tenantID, deviceID); err != nil {
		return "", err
	}
	task := &proto.Task{
		Type:     "shell",
		Command:  command,
		AgentID:  deviceID,
		TenantID: tenantID,
		Status:   "pending",
	}
	created, err := a.store.CreateTask(context.Background(), task)
	if err != nil {
		return "", fmt.Errorf("create task for device %s: %w", deviceID, err)
	}
	if created == nil {
		return "", fmt.Errorf("failed to create task for device %s", deviceID)
	}
	return created.TaskID, nil
}

// SendNotify 发送通知到指定通道。
//
// TD-92 收口：无渠道时**明确报错**而不是静默返回 nil——此前 notifier 生产构造从不
// 注入渠道（channels 恒空，sendToAll 静默 return nil），调用方收到"成功"，
// 实际一条都没发出去。渠道来源：--notify-channels-config 文件（message 形状）。
func (a *automationExecutor) SendNotify(tenantID, channel, message string, params map[string]string) error {
	if a.notifier == nil {
		return fmt.Errorf("notifier not configured")
	}
	if len(a.notifier.Channels()) == 0 {
		return fmt.Errorf("未配置通知渠道：请通过 --notify-channels-config（或 OPSMESH_NOTIFY_CHANNELS_CONFIG）" +
			"提供多渠道配置；配置前自动化通知不会发送（TD-92 起不再静默丢弃）")
	}
	msg := &notify.Message{
		Title:     "自动化规则通知",
		Body:      message,
		Format:    "text",
		Severity:  params["severity"],
		Source:    tenantID,
		Timestamp: time.Now(),
		Data: map[string]string{
			"channel": channel,
			"tenant":  tenantID,
		},
	}
	return a.notifier.Notify(msg)
}

// Scale 扩缩容：创建 scale 任务。
func (a *automationExecutor) Scale(tenantID, service string, replicas int, params map[string]string) (string, error) {
	if err := a.requireTargetAgent(tenantID, params["device_id"]); err != nil {
		return "", err
	}
	task := &proto.Task{
		Type:     "scale",
		Command:  "scale " + opsSQLString(service) + " to " + strconv.Itoa(replicas) + " replicas",
		AgentID:  params["device_id"],
		TenantID: tenantID,
		Status:   "pending",
	}
	created, err := a.store.CreateTask(context.Background(), task)
	if err != nil {
		return "", fmt.Errorf("create scale task for service %s: %w", service, err)
	}
	if created == nil {
		return "", fmt.Errorf("failed to create scale task for service %s", service)
	}
	return created.TaskID, nil
}

// Restart 重启：创建 restart 任务。
func (a *automationExecutor) Restart(tenantID, target string, params map[string]string) (string, error) {
	if err := a.requireTargetAgent(tenantID, params["device_id"]); err != nil {
		return "", err
	}
	task := &proto.Task{
		Type:     "restart",
		Command:  "restart " + opsSQLString(target),
		AgentID:  params["device_id"],
		TenantID: tenantID,
		Status:   "pending",
	}
	created, err := a.store.CreateTask(context.Background(), task)
	if err != nil {
		return "", fmt.Errorf("create restart task for target %s: %w", target, err)
	}
	if created == nil {
		return "", fmt.Errorf("failed to create restart task for target %s", target)
	}
	return created.TaskID, nil
}

// Isolate 隔离：创建 isolate 任务。
func (a *automationExecutor) Isolate(tenantID, deviceID string, params map[string]string) (string, error) {
	if err := a.requireTargetAgent(tenantID, deviceID); err != nil {
		return "", err
	}
	task := &proto.Task{
		Type:     "isolate",
		Command:  "isolate device " + opsSQLString(deviceID),
		AgentID:  deviceID,
		TenantID: tenantID,
		Status:   "pending",
	}
	created, err := a.store.CreateTask(context.Background(), task)
	if err != nil {
		return "", fmt.Errorf("create isolate task for device %s: %w", deviceID, err)
	}
	if created == nil {
		return "", fmt.Errorf("failed to create isolate task for device %s", deviceID)
	}
	return created.TaskID, nil
}

// automationEngine 自动化规则引擎（包级单例，无状态，线程安全）。
// 真实执行器通过 SetExecutor 注入，未注入时返回模拟记录（向后兼容）。
var automationEngine = automation.NewEngine()

// handleAutomationRules 统一处理 /api/v1/automation/rules：
//   - GET：列出规则
//   - POST：创建规则
func (s *Server) handleAutomationRules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleListAutomationRules(w, r)
	case http.MethodPost:
		s.handleCreateAutomationRule(w, r)
	default:
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// handleListAutomationRules 处理 GET /api/v1/automation/rules：列出规则。
func (s *Server) handleListAutomationRules(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requirePermission(w, r, "automation:read"); !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	rules := s.store.ListAutomationRules(r.Context(), actx.TenantID)
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{"rules": rules})
}

// handleCreateAutomationRule 处理 POST /api/v1/automation/rules：创建规则。
func (s *Server) handleCreateAutomationRule(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.requirePermission(w, r, "automation:write")
	if !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	var body store.AutomationRule
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	// 校验规则合法性
	tmp := automationRuleToDomain(&body)
	if err := automation.ValidateRule(tmp); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	created := s.store.CreateAutomationRule(r.Context(), actx.TenantID, &body)
	if created == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "create automation rule failed"})
		return
	}
	// 审计：记录创建人（H9 写路径审计补齐，与 webhook/slo 风格一致）。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "automation_rule_create", Target: created.ID, Detail: sanitizeAuditDetail("name=" + created.Name),
	})
	paginate.WriteJSON(w, http.StatusCreated, created)
}

// handleAutomationRuleRouting 分派 /api/v1/automation/rules/{id} 子路径：
//   - GET    /api/v1/automation/rules/{id}        规则详情
//   - PUT    /api/v1/automation/rules/{id}        更新规则
//   - DELETE /api/v1/automation/rules/{id}        删除规则
//   - POST   /api/v1/automation/rules/{id}/enable  启用
//   - POST   /api/v1/automation/rules/{id}/disable 禁用
//   - POST   /api/v1/automation/rules/{id}/test    测试
func (s *Server) handleAutomationRuleRouting(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/automation/rules/")
	if rest == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "rule id required"})
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if id == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "rule id required"})
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			s.handleGetAutomationRule(w, r, id)
		case http.MethodPut:
			s.handleUpdateAutomationRule(w, r, id)
		case http.MethodDelete:
			s.handleDeleteAutomationRule(w, r, id)
		default:
			paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
		return
	}
	action := parts[1]
	switch action {
	case "enable":
		s.handleEnableAutomationRule(w, r, id)
	case "disable":
		s.handleDisableAutomationRule(w, r, id)
	case "test":
		s.handleTestAutomationRule(w, r, id)
	default:
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "unknown sub-path: " + action})
	}
}

// handleGetAutomationRule 处理 GET /api/v1/automation/rules/{id}：规则详情。
func (s *Server) handleGetAutomationRule(w http.ResponseWriter, r *http.Request, id string) {
	if _, ok := s.requirePermission(w, r, "automation:read"); !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	rule, ok := s.store.GetAutomationRule(r.Context(), actx.TenantID, id)
	if !ok || rule == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "automation rule not found"})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, rule)
}

// handleUpdateAutomationRule 处理 PUT /api/v1/automation/rules/{id}：更新规则。
func (s *Server) handleUpdateAutomationRule(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "automation:write")
	if !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	var body store.AutomationRule
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	body.ID = id
	tmp := automationRuleToDomain(&body)
	if err := automation.ValidateRule(tmp); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	updated, ok := s.store.UpdateAutomationRule(r.Context(), actx.TenantID, &body)
	if !ok || updated == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "automation rule not found"})
		return
	}
	// 审计：记录更新人（H9 写路径审计补齐）。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "automation_rule_update", Target: id, Detail: sanitizeAuditDetail("name=" + updated.Name),
	})
	paginate.WriteJSON(w, http.StatusOK, updated)
}

// handleDeleteAutomationRule 处理 DELETE /api/v1/automation/rules/{id}：删除规则。
func (s *Server) handleDeleteAutomationRule(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "automation:write")
	if !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	if !s.store.DeleteAutomationRule(r.Context(), actx.TenantID, id) {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "automation rule not found"})
		return
	}
	// 审计：记录删除人（H9 写路径审计补齐）。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "automation_rule_delete", Target: id,
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleEnableAutomationRule 处理 POST /api/v1/automation/rules/{id}/enable：启用规则。
func (s *Server) handleEnableAutomationRule(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	caller, ok := s.requirePermission(w, r, "automation:write")
	if !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	rule, ok := s.store.EnableAutomationRule(r.Context(), actx.TenantID, id)
	if !ok || rule == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "automation rule not found"})
		return
	}
	// 审计：记录启用人（H9 写路径审计补齐）。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "automation_rule_enable", Target: id,
	})
	paginate.WriteJSON(w, http.StatusOK, rule)
}

// handleDisableAutomationRule 处理 POST /api/v1/automation/rules/{id}/disable：禁用规则。
func (s *Server) handleDisableAutomationRule(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	caller, ok := s.requirePermission(w, r, "automation:write")
	if !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	rule, ok := s.store.DisableAutomationRule(r.Context(), actx.TenantID, id)
	if !ok || rule == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "automation rule not found"})
		return
	}
	// 审计：记录禁用人（H9 写路径审计补齐）。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "automation_rule_disable", Target: id,
	})
	paginate.WriteJSON(w, http.StatusOK, rule)
}

// handleTestAutomationRule 处理 POST /api/v1/automation/rules/{id}/test：测试规则。
func (s *Server) handleTestAutomationRule(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if _, ok := s.requirePermission(w, r, "automation:write"); !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	rule, ok := s.store.GetAutomationRule(r.Context(), actx.TenantID, id)
	if !ok || rule == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "automation rule not found"})
		return
	}
	// 测试规则（审计整改批次2：TestRule 只做条件匹配、**不执行任何动作**）。
	// 原实现返回 triggered:true 并落一条与真实执行无异的记录，会误导运维。
	// 现在：Status=dry_run、Detail 显式标注、响应 dryRun:true + triggered:false。
	domainRule := automationRuleToDomain(rule)
	exec := automationEngine.TestRule(domainRule)
	storeExec := automationExecToStore(exec, actx.TenantID)
	storeExec.Status = "dry_run"
	if storeExec.Detail == "" {
		storeExec.Detail = "dry run: condition evaluated only, no action executed"
	} else {
		storeExec.Detail = "dry run (no action executed): " + storeExec.Detail
	}
	s.store.CreateAutomationExecution(r.Context(), actx.TenantID, storeExec)
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"execution": storeExec,
		"triggered": false,
		"dryRun":    true,
	})
}

// handleAutomationExecutions 处理 GET /api/v1/automation/executions：执行历史。
func (s *Server) handleAutomationExecutions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if _, ok := s.requirePermission(w, r, "automation:read"); !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	executions := s.store.ListAutomationExecutions(r.Context(), actx.TenantID, 100)
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{"executions": executions})
}

// handleAutomationExecutionRouting 分派 /api/v1/automation/executions/{id}：执行详情。
func (s *Server) handleAutomationExecutionRouting(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if _, ok := s.requirePermission(w, r, "automation:read"); !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/automation/executions/")
	if id == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "execution id required"})
		return
	}
	exec, ok := s.store.GetAutomationExecution(r.Context(), actx.TenantID, id)
	if !ok || exec == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "execution not found"})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, exec)
}

// ============================================================================
// store.AutomationRule ↔ automation.Rule 转换
// ============================================================================

// automationRuleToDomain 把 store.AutomationRule 转为 automation.Rule（用于引擎校验/测试）。
func automationRuleToDomain(r *store.AutomationRule) *automation.Rule {
	if r == nil {
		return nil
	}
	actions := make([]automation.Action, 0, len(r.Actions))
	for _, a := range r.Actions {
		actions = append(actions, automation.Action{
			Type:   automation.ActionType(a.Type),
			Params: a.Params,
		})
	}
	return &automation.Rule{
		ID:          r.ID,
		TenantID:    r.TenantID,
		Name:        r.Name,
		Description: r.Description,
		Trigger: automation.Trigger{
			Type:   automation.TriggerType(r.TriggerType),
			Params: r.TriggerParams,
		},
		Actions: actions,
		Enabled: r.Enabled,
	}
}

// automationExecToStore 把 automation.Execution 转为 store.AutomationExecution（用于落库）。
func automationExecToStore(e *automation.Execution, tenantID string) *store.AutomationExecution {
	if e == nil {
		return nil
	}
	return &store.AutomationExecution{
		ID:        e.ID,
		TenantID:  tenantID,
		RuleID:    e.RuleID,
		RuleName:  e.RuleName,
		Status:    string(e.Status),
		Detail:    e.Detail,
		StartedAt: e.StartedAt,
		EndedAt:   e.EndedAt,
	}
}
