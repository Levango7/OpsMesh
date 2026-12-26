// server_alerts.go 告警相关 HTTP handler、后台推送循环与告警规则 CRUD。
//
// 从 server.go 拆分而来（按路由域拆分巨型 server.go）。
// 包含告警列表/确认/静默端点、notifyLoop 推送循环、告警规则 API 与进程内规则存储，
// 逻辑未做任何修改。
package controlplane

import (
	"context"
	cryptoRand "crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/events"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/notify"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// notifyLoop M7/告警通知推送：每 10s 检查是否有新的 firing 告警（critical + warning 均推送），
// 经聚合/抑制后通过多通道（Webhook/Email/Slack/企业微信）推送。
// 启动条件：WebhookURL 非空 或 邮件通道已配置；两者皆空时不启动。
// 防重复：按告警指纹（AlertID）去重——s.alertSent 记录已成功推送的 AlertID，
// 推送成功才标记（失败不标记，下轮重试）。替代旧版全局时间高水位：时间水位在乱序插入/
// 跨租户告警/多副本时钟偏差下会漏推（任一租户推送后水位前移，其它租户 CreatedAt 更早的
// 告警被永久跳过）；指纹去重对上述场景免疫。
// 聚合/抑制：相同 metric+device 在 5 分钟窗口内只推送一次；critical 已触发时抑制同源 warning。
// 修复 7：启动时对 webhook URL 做 SSRF 校验；私网/元数据地址默认拒绝，
// 由 --webhook-allow-private（env OPSMESH_WEBHOOK_ALLOW_PRIVATE）显式放行。
func (s *Server) notifyLoop(ctx context.Context) {
	// 启动条件放宽——Webhook 或 Email 任一配置即启动。
	webhookConfigured := s.cfg.AlertWebhookURL != ""
	emailConfigured := s.alertChannels != nil && s.alertChannels.Email != nil && s.alertChannels.Email.Enabled()
	if !webhookConfigured && !emailConfigured {
		return // 无任何告警通道配置，不启动 notifyLoop
	}
	// 修复 7：SSRF 校验 webhook URL，防告警推送被利用做 SSRF（访问云元数据/内网服务）。
	// 这里必须走 ValidateWebhookURL 而不是 validateURLSSRF：后者是无开关的旧实现，
	// 会把 --webhook-allow-private / OPSMESH_WEBHOOK_ALLOW_PRIVATE 直接忽略掉。
	// 真机语义后果：该开关在 Webhook CRUD 与 notify-channels 上都生效，唯独 M7 外发循环
	// 不认它 ⇒ 客户按文档开了"允许内网收件端"，钉钉/飞书内网网关仍连不上，而且只在日志里
	// 留一行 error（容器照样 healthy）。
	if webhookConfigured {
		if err := s.alertWebhookGuard(); err != nil {
			logx.Error(ctx, "告警 Webhook URL 校验失败，不启动 notifyLoop", err,
				"url", redactURL(s.cfg.AlertWebhookURL),
				"webhookAllowPrivate", s.cfg.WebhookAllowPrivate,
				"hint", "内网收件端（钉钉/飞书网关、集群内 Alertmanager）需显式设 --webhook-allow-private=true 或 OPSMESH_WEBHOOK_ALLOW_PRIVATE=true")
			return
		}
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	// 启动即打印一行：这条通道此前"配了也不知道有没有生效"。
	// 尤其是私网地址被 SSRF 闸拦掉的场景——上面 return 时只有 error 日志，
	// 而部署者通常只看"容器 Up + 健康"，于是"配了推送地址却一条都没发"再次成为静默失效。
	logx.Info(ctx, "notifyLoop 已启动（M7 业务告警外发通道生效）",
		"webhook", redactURL(s.cfg.AlertWebhookURL), "webhookConfigured", webhookConfigured,
		"emailConfigured", emailConfigured)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			// 周期清理聚合器过期条目（防止内存泄漏；保留 2 倍窗口内的条目）。
			s.alertAggr.Cleanup(now.Add(-2 * notify.AggregateWindow))
			// 同步清理已推送指纹集合中早于 now-24h 的条目（有界防泄漏；
			// 24h 远大于聚合窗口 5min，覆盖任何重试需求）。
			s.cleanupAlertSent(now.Add(-24 * time.Hour))
			alerts := s.store.Alerts(ctx, "")
			for _, a := range alerts {
				// 推送所有 firing 状态告警（critical + warning）。
				// 非 firing（acknowledged/silenced）跳过；Status 为空视为 firing（兼容旧告警）。
				if a.Status != "" && a.Status != proto.AlertStatusFiring {
					continue
				}
				// 已成功推送过（按 AlertID 指纹去重，防重复；乱序/跨租户/时钟偏差免疫）。
				if !s.markAlertSent(a.AlertID) {
					continue
				}
				// 聚合/抑制——同源 5 分钟窗口内只推一次，critical 抑制同源 warning。
				if !s.alertAggr.Allow(a, now) {
					continue
				}
				// 外发统一入口（TD-92）：CLI 单通道（alert 形状）+
				// 文件多渠道（message 形状）；任一路失败即整体失败并撤销指纹，
				// 下轮扫描重试（不保留"已推送"标记 ⇒ 偶发失败不会永久丢通知）。
				if err := s.deliverAlert(a); err != nil {
					logx.Error(ctx, "告警推送失败", err, "alertID", a.AlertID)
					// 推送失败不保留指纹标记，下轮扫描重试。
					s.unmarkAlertSent(a.AlertID)
				} else {
					logx.Info(ctx, "告警推送成功", "alertID", a.AlertID, "severity", a.Severity)
				}
			}
		}
	}
}

// alertWebhookGuard 是 M7 外发通道的 URL 准入判定，抽成独立方法只为让"开关键是否真的被读"
// 这件事可被单元测试直接钉住（notifyLoop 本身是无限循环，不便断言）。
//
// 历史：这里曾经叠了一层"再拒绝云元数据段"的逻辑，因为共享校验器在 allowPrivate=true 时
// 是 `return nil`（跳过全部 IP 校验）。那层现已上收到 ValidateWebhookURL 本身
// （见 isRestrictedEvenWhenAllowed），三条外发路径共用同一个底线，不再各写一份。
func (s *Server) alertWebhookGuard() error {
	return ValidateWebhookURL(s.cfg.AlertWebhookURL, s.cfg.WebhookAllowPrivate)
}

// alertSentRetention 已推送指纹条目的保留时长：超过后被 notifyLoop 周期清理。
const alertSentRetention = 24 * time.Hour

// markAlertSent 按告警指纹（AlertID）判断是否首次出现并登记：
// 首次（未记录过）返回 true 并写入记录；重复返回 false。
// notifyLoop 在推送前调用做防重复闸；推送失败时用 unmarkAlertSent 撤销登记。
// map 为 nil（部分测试直构 Server 未初始化）时视为首次（恒 true），
// 保证旧测试 Server 的推送行为不被破坏。
func (s *Server) markAlertSent(alertID string) bool {
	s.alertSentMu.Lock()
	defer s.alertSentMu.Unlock()
	if s.alertSent == nil {
		return true
	}
	if _, ok := s.alertSent[alertID]; ok {
		return false
	}
	s.alertSent[alertID] = time.Now()
	return true
}

// unmarkAlertSent 撤销指纹登记（推送失败时调用，使下轮扫描重试该告警）。
func (s *Server) unmarkAlertSent(alertID string) {
	s.alertSentMu.Lock()
	defer s.alertSentMu.Unlock()
	if s.alertSent == nil {
		return
	}
	delete(s.alertSent, alertID)
}

// cleanupAlertSent 清理早于 cutoff 的已推送指纹条目（notifyLoop 每轮循环末尾调用，有界防泄漏）。
// 连带清理 alertChannelSel（按规则选渠道的意图登记，自带时间戳同 cutoff 清理）。
func (s *Server) cleanupAlertSent(cutoff time.Time) {
	s.alertSentMu.Lock()
	for id, ts := range s.alertSent {
		if ts.Before(cutoff) {
			delete(s.alertSent, id)
		}
	}
	s.alertSentMu.Unlock()

	s.pruneAlertChannelSel(cutoff)
}

// handleAlerts 处理 GET /api/v1/alerts：返回活跃告警（M7 监控告警最小数据源）。
// 租户隔离：requireAuth 时仅返回本租户告警。
// 修复 3：支持 page/pageSize 分页（向后兼容：不传 page 返回全量）。
func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:read"); !ok {
		return
	}
	alerts := s.store.Alerts(r.Context(), actx.TenantID)
	// 空列表必须序列化为 [] 而非 null：nil 切片直出 JSON 是 null，前端列表
	// v-for/.map() 会炸。转正运行时巡检（2026-10-03）与 incident-svc 同款缺陷。
	if alerts == nil {
		alerts = []*proto.Alert{}
	}
	// AI-02 候选降噪标注（接线边界：纯查询面标注）：aiops Enabled 时对返回
	// 副本附加 aiops.ClusterAlerts 密度聚类 + SimilarDeduplicator 近似去重的
	// 候选建议（aiCluster 字段，只增不改）；未启用时原样返回，响应逐字节不变。
	// 不改变哪些告警被触发/抑制/推送——标注仅服务前端展示与人工降噪决策。
	alerts = s.annotateAlertNoiseCandidates(r.Context(), alerts)
	// 修复 3：分页（向后兼容：不传 page 返回全量）。
	page, pageSize := paginate.ParsePagination(r.URL.Query())
	if page == 0 {
		paginate.WriteJSON(w, http.StatusOK, alerts)
		return
	}
	total := len(alerts)
	start := (page - 1) * pageSize
	if start >= total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	paginate.WriteJSON(w, http.StatusOK, paginate.PaginateResult{
		Data: alerts[start:end], Total: total, Page: page, PageSize: pageSize, HasMore: end < total,
	})
}

// alertSubResourceAllow 返回 /api/v1/alerts/{id}[/action] 已识别子资源支持的
// 动词（Allow 头用）；返回空串表示子路径不是已识别动作（调用方应回 404）。
// 注意：本域有 ack/silence/resolution/recommendation-assessments 四个动作，裸 {id}
// 没有详情端点（列表走 /alerts），故裸 {id} 仍是未知子路径（404）而不是「方法用错」。
func alertSubResourceAllow(parts []string) string {
	if len(parts) != 2 {
		return ""
	}
	switch parts[1] {
	case "ack", "silence":
		return http.MethodPost
	case "resolution", "recommendation-assessments":
		// POST records a LEVEE resolution / human assessment; GET reads the stored records back.
		return "GET, POST"
	}
	return ""
}

// handleAlertRouting 统一分派 /api/v1/alerts/{id}/... 子路径：
//   - POST /api/v1/alerts/{id}/ack：确认告警（M7）
//   - POST /api/v1/alerts/{id}/silence：静默告警（M7）
//   - POST /api/v1/alerts/{id}/resolution：记录处理结果（P0-1，独立于 ack/silence）
//   - POST/GET /api/v1/alerts/{id}/recommendation-assessments：人工建议评估（P1，独立于 Resolution）
func (s *Server) handleAlertRouting(w http.ResponseWriter, r *http.Request) {
	idAndRest := strings.TrimPrefix(r.URL.Path, "/api/v1/alerts/")
	parts := strings.SplitN(idAndRest, "/", 2)
	id := parts[0]
	if id == "" {
		paginate.JSONError(w, http.StatusBadRequest, "alert id required")
		return
	}
	switch {
	case len(parts) == 2 && parts[1] == "ack" && r.Method == http.MethodPost:
		s.handleAckAlert(w, r, id)
	case len(parts) == 2 && parts[1] == "silence" && r.Method == http.MethodPost:
		s.handleSilenceAlert(w, r, id)
	case len(parts) == 2 && parts[1] == "resolution" && r.Method == http.MethodPost:
		s.handleAlertResolution(w, r, id)
	case len(parts) == 2 && parts[1] == "resolution" && r.Method == http.MethodGet:
		s.handleGetAlertResolution(w, r, id)
	case len(parts) == 2 && parts[1] == "recommendation-assessments" && r.Method == http.MethodPost:
		s.handleCreateRecommendationAssessment(w, r, id)
	case len(parts) == 2 && parts[1] == "recommendation-assessments" && r.Method == http.MethodGet:
		s.handleGetRecommendationAssessments(w, r, id)
	default:
		// 已知子资源 + 不支持的方法 → 405 + Allow；真正未知的子路径仍 404。
		if allow := alertSubResourceAllow(parts); allow != "" {
			writeMethodNotAllowed(w, allow)
			return
		}
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

// handleAckAlert 处理 POST /api/v1/alerts/{id}/ack：确认告警（M7）。
// 租户隔离：requireAuth 时强制网关注入租户，禁止越权确认他租户告警。
func (s *Server) handleAckAlert(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:ack"); !ok {
		return
	}
	if s.store.Alert(r.Context(), id) == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert not found"})
		return
	}
	if !s.store.AckAlert(r.Context(), id, actx.TenantID, actx.UserID) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "alert not found or tenant mismatch"})
		return
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{TenantID: actx.TenantID, UserID: actx.UserID, Action: "ack_alert", Target: id, Detail: "acknowledged via HTTP"})
	if s.bus != nil {
		s.bus.Publish(r.Context(), events.Event{TenantID: actx.TenantID, UserID: actx.UserID, Action: "ack_alert", Target: id, Level: events.LevelInfo})
	}
	// SSE：通知前端告警状态已变更（告警面板刷新）
	// 租户隔离：携带 actx.TenantID，仅同租户订阅者收到。
	// 携带 ctx 的 trace_id，使 SSE 事件与链路追踪关联。
	s.publishEvent(r.Context(), "alert_new", actx.TenantID, map[string]string{
		"alertID": id,
		"action":  "ack",
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "acknowledged", "alertID": id})
}

// handleSilenceAlert 处理 POST /api/v1/alerts/{id}/silence：静默告警（M7）。
// 请求体（可选）：{"durationMinutes":1440,"comment":"..."}；缺省静默 24h。
func (s *Server) handleSilenceAlert(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:silence"); !ok {
		return
	}
	var body struct {
		DurationMinutes int    `json:"durationMinutes"`
		Comment         string `json:"comment"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil && err != io.EOF {
		logx.Warn(r.Context(), "controlplane: handleSilenceAlert 解析请求体失败", err)
	}
	if s.store.Alert(r.Context(), id) == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert not found"})
		return
	}
	// 缺省静默 24h（与注释一致）；显式指定 DurationMinutes>0 时覆盖。
	until := time.Now().Add(24 * time.Hour)
	if body.DurationMinutes > 0 {
		until = time.Now().Add(time.Duration(body.DurationMinutes) * time.Minute)
	}
	if !s.store.SilenceAlert(r.Context(), id, actx.TenantID, actx.UserID, until, body.Comment) {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "alert not found or tenant mismatch"})
		return
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{TenantID: actx.TenantID, UserID: actx.UserID, Action: "silence_alert", Target: id, Detail: sanitizeAuditDetail("silenced " + strconv.Itoa(body.DurationMinutes) + "m: " + opsSQLString(body.Comment))})
	if s.bus != nil {
		s.bus.Publish(r.Context(), events.Event{TenantID: actx.TenantID, UserID: actx.UserID, Action: "silence_alert", Target: id, Level: events.LevelInfo})
	}
	// SSE：通知前端告警已静默（告警面板刷新）
	// 租户隔离：携带 actx.TenantID，仅同租户订阅者收到。
	// 携带 ctx 的 trace_id，使 SSE 事件与链路追踪关联。
	s.publishEvent(r.Context(), "alert_new", actx.TenantID, map[string]string{
		"alertID": id,
		"action":  "silence",
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "silenced", "alertID": id})
}

// ============================================================================
// 修复 9：告警规则 API
// ============================================================================

// AlertRule 告警规则定义（M7 扩展：可配置的告警触发规则）。
// 用户可定义基于指标的告警规则，由后台评估循环检查并触发告警。
//
// Name（2026-10-21 补）：前端 AlertRulesView.vue 的规则表单首列就是 name（创建/更新
// 都提交 {name, metric, op, threshold, duration, severity, enabled}），此前结构体无
// 该字段 ⇒ 提交被 json 静默丢弃，列表 name 列恒空。**注意持久化缺口**：store 的
// alert_rules 表与 model.AlertRule 都没有 name 列（见 migrations/001_initial.sql），
// 因此 Name 目前只在「创建/更新的即时响应体」里回显，跨列表/详情读取不保留；
// 要彻底落地需补 migration（ADD COLUMN name）+ model 字段 + scanAlertRule/INSERT 列，
// 属存储层迁移、不在本次路由修复范围内（已在交付说明中登记）。
type AlertRule struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenantID"`
	Name        string    `json:"name"`        // 规则展示名（前端表单提交；见上方持久化缺口说明）
	Metric      string    `json:"metric"`      // 指标名（如 cpu.usage、mem.usage）
	Op          string    `json:"op"`          // 比较运算符：> >= < <= ==
	Threshold   float64   `json:"threshold"`   // 阈值
	ForDuration string    `json:"forDuration"` // 持续时间（如 5m），持续满足条件才触发
	Severity    string    `json:"severity"`    // warning / critical
	Message     string    `json:"message"`     // 告警消息模板
	Enabled     bool      `json:"enabled"`     // 是否启用
	CreatedAt   time.Time `json:"createdAt"`
	CreatedBy   string    `json:"createdBy"`
}

// handleAlertRules 处理 /api/v1/alert-rules：GET 列表 / POST 创建。
func (s *Server) handleAlertRules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listAlertRules(w, r)
	case http.MethodPost:
		s.createAlertRule(w, r)
	default:
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// listAlertRules 返回当前租户的告警规则列表。
func (s *Server) listAlertRules(w http.ResponseWriter, r *http.Request) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:read"); !ok {
		return
	}
	rules := s.listAlertRulesForTenant(actx.TenantID)
	// 分页（向后兼容：不传 page 返回全量）。
	page, pageSize := paginate.ParsePagination(r.URL.Query())
	if page == 0 {
		paginate.WriteJSON(w, http.StatusOK, rules)
		return
	}
	total := len(rules)
	start := (page - 1) * pageSize
	if start >= total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	paginate.WriteJSON(w, http.StatusOK, paginate.PaginateResult{
		Data: rules[start:end], Total: total, Page: page, PageSize: pageSize, HasMore: end < total,
	})
}

// createAlertRule 创建一条告警规则。
func (s *Server) createAlertRule(w http.ResponseWriter, r *http.Request) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:write"); !ok {
		return
	}
	var rule AlertRule
	if err := decodeJSONBody(w, r, &rule); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if rule.Metric == "" || rule.Op == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "metric and op are required"})
		return
	}
	// 校验 op 合法。
	switch rule.Op {
	case ">", ">=", "<", "<=", "==":
	default:
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "op must be one of >, >=, <, <=, =="})
		return
	}
	if rule.Severity == "" {
		rule.Severity = "warning"
	}
	ruleBytes := make([]byte, 8)
	if _, err := cryptoRand.Read(ruleBytes); err != nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate rule ID"})
		return
	}
	rule.ID = "ar-" + hex.EncodeToString(ruleBytes)
	rule.TenantID = actx.TenantID
	rule.CreatedAt = time.Now()
	rule.CreatedBy = actx.UserID
	if !s.saveAlertRule(&rule) {
		// 落库失败不再 201：store.CreateAlertRule 失败返回 nil（SQLStore INSERT
		// 失败），client 会拿到一个不会被任何评估循环看到的规则。
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "create alert rule failed"})
		return
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "create_alert_rule", Target: rule.ID,
		Detail: sanitizeAuditDetail("metric=" + opsSQLString(rule.Metric) + " op=" + opsSQLString(rule.Op) + " threshold=" + opsSQLString(strconv.FormatFloat(rule.Threshold, 'f', -1, 64)) + " severity=" + opsSQLString(rule.Severity)),
	})
	paginate.WriteJSON(w, http.StatusCreated, rule)
}

// handleAlertRuleRouting 分派 /api/v1/alert-rules/{id} 子路径：PUT 更新 / DELETE 删除。
func (s *Server) handleAlertRuleRouting(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/alert-rules/")
	if idx := strings.Index(id, "/"); idx >= 0 {
		id = id[:idx]
	}
	if id == "" {
		paginate.JSONError(w, http.StatusBadRequest, "alert rule id required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.getAlertRule(w, r, id)
	case http.MethodPut:
		s.updateAlertRule(w, r, id)
	case http.MethodDelete:
		s.deleteAlertRule(w, r, id)
	default:
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// getAlertRule 获取单条告警规则。
func (s *Server) getAlertRule(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:read"); !ok {
		return
	}
	existing := s.store.GetAlertRule(r.Context(), id)
	if existing == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert rule not found"})
		return
	}
	if actx.TenantID != "" && existing.TenantID != actx.TenantID {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert rule not found"})
		return
	}
	resp := storeAlertRuleToCP(existing)
	paginate.WriteJSON(w, http.StatusOK, resp)
}

// alertRuleUpdateRequest PUT /api/v1/alert-rules/{id} 的请求体。
//
// 字段名与 controlplane.AlertRule 的 json tag 对齐：name/metric/op/threshold/
// forDuration/severity/message/enabled。duration 是前端 AlertRulesView.vue 用的
// 别名（"5m" 形式），与 forDuration 同义；forDuration 缺省时用 duration 兜底
// （两个都缺则清空持续时间）。
type alertRuleUpdateRequest struct {
	Name        string  `json:"name"`
	Metric      string  `json:"metric"`
	Op          string  `json:"op"`
	Threshold   float64 `json:"threshold"`
	ForDuration string  `json:"forDuration"`
	Duration    string  `json:"duration"`
	Severity    string  `json:"severity"`
	Message     string  `json:"message"`
	Enabled     bool    `json:"enabled"`
}

// updateAlertRule 处理 PUT /api/v1/alert-rules/{id}：更新一条告警规则。
//
// 修复（2026-10-21）：此前 handleAlertRuleRouting 只实现 DELETE，PUT 落到 default
// 分支恒 405，前端 AlertRulesView.vue 的"编辑规则 → updateRule → PUT"永远失败。
//
// 语义：全量替换（PUT 语义）——metric/op 必填，op 取值与创建接口一致；
// ID / TenantID / CreatedAt / CreatedBy 沿用存量记录（调用方不得改归属）。
// 审计方式与 createAlertRule 一致（action=update_alert_rule + 脱敏 detail）。
func (s *Server) updateAlertRule(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:write"); !ok {
		return
	}
	var body alertRuleUpdateRequest
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if body.Metric == "" || body.Op == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "metric and op are required"})
		return
	}
	switch body.Op {
	case ">", ">=", "<", "<=", "==":
	default:
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "op must be one of >, >=, <, <=, =="})
		return
	}
	if body.Severity == "" {
		body.Severity = "warning"
	}
	forDuration := body.ForDuration
	if forDuration == "" {
		forDuration = body.Duration
	}
	// 存量规则：不存在或不属于当前租户一律 404。
	existing := s.store.GetAlertRule(r.Context(), id)
	if existing == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert rule not found"})
		return
	}
	if actx.TenantID != "" && existing.TenantID != actx.TenantID {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert rule not found"})
		return
	}
	rule := storeAlertRuleToCP(existing)
	rule.Name = body.Name
	rule.Metric = body.Metric
	rule.Op = body.Op
	rule.Threshold = body.Threshold
	rule.ForDuration = forDuration
	rule.Severity = body.Severity
	rule.Message = body.Message
	rule.Enabled = body.Enabled
	// 归属与创建信息不可由请求体改写。
	rule.ID = id
	rule.TenantID = existing.TenantID
	rule.CreatedAt = existing.CreatedAt
	rule.CreatedBy = existing.CreatedBy
	if !s.store.UpdateAlertRule(r.Context(), cpAlertRuleToStore(rule)) {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert rule not found"})
		return
	}
	// 响应体以「落库后回读」为准：forDuration 等字段与列表/详情接口**逐字一致**
	// （存储层是 int 秒，回读统一格式化为 "600s"；若直接回显请求里的 "10m"，
	// PUT 响应与随后的列表就是两套口径，调用方无从判断哪个是对的）。
	fresh := s.store.GetAlertRule(r.Context(), id)
	if fresh == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert rule not found"})
		return
	}
	resp := storeAlertRuleToCP(fresh)
	// name 无存储列（见 AlertRule.Name 注释的持久化缺口），从请求体回填，
	// 避免「保存成功 → name 却在响应里消失」的假象。
	resp.Name = rule.Name
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "update_alert_rule", Target: rule.ID,
		Detail: sanitizeAuditDetail("metric=" + opsSQLString(rule.Metric) + " op=" + opsSQLString(rule.Op) + " threshold=" + opsSQLString(strconv.FormatFloat(rule.Threshold, 'f', -1, 64)) + " severity=" + opsSQLString(rule.Severity)),
	})
	paginate.WriteJSON(w, http.StatusOK, resp)
}

// deleteAlertRule 删除一条告警规则。
func (s *Server) deleteAlertRule(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:write"); !ok {
		return
	}
	if !s.removeAlertRule(id, actx.TenantID) {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "alert rule not found or tenant mismatch"})
		return
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "delete_alert_rule", Target: id,
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": id})
}

// parseForDurationSecs 把 controlplane.AlertRule.ForDuration 字符串（如 "5m"、"30s"、"1h"）
// 解析为秒数，存入 store.AlertRule.ForDuration（int）。解析失败返回 0（立即触发）。
func parseForDurationSecs(s string) int {
	if s == "" {
		return 0
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0
	}
	return int(d.Seconds())
}

// formatForDurationSecs 把 store.AlertRule.ForDuration（秒）格式化为 controlplane.AlertRule.ForDuration
// 字符串（如 "300s"）。保留秒级精度，避免 "5m0s" 等非简洁格式。
func formatForDurationSecs(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("%ds", n)
}

// cpAlertRuleToStore 把 controlplane.AlertRule 转换为 store.AlertRule。
// ForDuration 字符串 → 秒数；CreatedBy 透传。
func cpAlertRuleToStore(r *AlertRule) *store.AlertRule {
	if r == nil {
		return nil
	}
	return &store.AlertRule{
		ID:          r.ID,
		TenantID:    r.TenantID,
		Metric:      r.Metric,
		Op:          r.Op,
		Threshold:   r.Threshold,
		ForDuration: parseForDurationSecs(r.ForDuration),
		Severity:    r.Severity,
		Message:     r.Message,
		Enabled:     r.Enabled,
		CreatedAt:   r.CreatedAt,
		CreatedBy:   r.CreatedBy,
	}
}

// storeAlertRuleToCP 把 store.AlertRule 转换为 controlplane.AlertRule。
// ForDuration 秒数 → 字符串；CreatedBy 透传。
func storeAlertRuleToCP(r *store.AlertRule) *AlertRule {
	if r == nil {
		return nil
	}
	return &AlertRule{
		ID:          r.ID,
		TenantID:    r.TenantID,
		Metric:      r.Metric,
		Op:          r.Op,
		Threshold:   r.Threshold,
		ForDuration: formatForDurationSecs(r.ForDuration),
		Severity:    r.Severity,
		Message:     r.Message,
		Enabled:     r.Enabled,
		CreatedAt:   r.CreatedAt,
		CreatedBy:   r.CreatedBy,
	}
}

// listAlertRulesForTenant 返回指定租户的告警规则列表。
// M2 持久化：通过 store.ListAlertRules 读取（MemoryStore 内存 / SQLStore MySQL）。
func (s *Server) listAlertRulesForTenant(tenantID string) []*AlertRule {
	storeRules := s.store.ListAlertRules(context.Background(), tenantID)
	out := make([]*AlertRule, 0, len(storeRules))
	for _, sr := range storeRules {
		out = append(out, storeAlertRuleToCP(sr))
	}
	return out
}

// saveAlertRule 保存告警规则，返回是否落库成功。
// M2 持久化：通过 store.CreateAlertRule 写入（MemoryStore 内存 / SQLStore MySQL）。
// 返回 bool 而非 void：create 处理器要能区分"存下去了"与"Insert 失败"
// （SQLStore 失败时返回 nil，此前 void 签名让 handler 无论成败都 201）。
func (s *Server) saveAlertRule(rule *AlertRule) bool {
	return s.store.CreateAlertRule(context.Background(), cpAlertRuleToStore(rule)) != nil
}

// removeAlertRule 删除告警规则（校验租户归属）。
// M2 持久化：通过 store.DeleteAlertRule 删除。
// 注意：store.DeleteAlertRule 不校验租户归属，需先 GetAlertRule 校验。
func (s *Server) removeAlertRule(id, tenantID string) bool {
	existing := s.store.GetAlertRule(context.Background(), id)
	if existing == nil {
		return false
	}
	if tenantID != "" && existing.TenantID != tenantID {
		return false
	}
	return s.store.DeleteAlertRule(context.Background(), id, tenantID)
}
