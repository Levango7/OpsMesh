package controlplane

// automation_eval.go 实现自动化引擎评估循环：周期扫描 enabled 规则、按触发上下文评估、
// 命中时执行动作并落库执行记录。
//
// 由 server_lifecycle.go Start 中 `go s.startAutomationEvalLoop(ctx, s.automationEvalInterval)`
// 启动（该调用已就位，本文件补齐实现）。与 alertEngineLoop（M2 告警规则）解耦——
// 本循环评估 Phase 4 automation 规则（alert/metric_threshold/schedule/event 触发器），
// 动作经 automation.Executor（server.go NewServer 注入 automationExecutor）真实执行。

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/automation"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

// defaultAutomationEvalInterval 评估周期兜底值（interval<=0 时使用）。
const defaultAutomationEvalInterval = 30 * time.Second

// startAutomationEvalLoop 启动自动化规则评估循环。
//
// 退出机制：goroutine 通过 select 监听 ctx.Done() 与 ticker.C，ctx 取消时优雅退出
// 并 Stop ticker，避免 goroutine 泄漏（与 startRefreshSweep 同范式）。
func (s *Server) startAutomationEvalLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = defaultAutomationEvalInterval
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.processAutomationRules()
			}
		}
	}()
}

// processAutomationRules 扫描全部 enabled 自动化规则并评估/执行。
//
// 规则快照：s.store.ListAutomationRules("") 返回深拷贝（Memory/SQL 后端均保证），
// 遍历期间即使有 handler 并发修改规则也不影响本次评估的一致性。
// 兜底：整体 recover 防止单条规则评估/执行 panic 拖垮循环（后续 tick 继续）。
func (s *Server) processAutomationRules() {
	defer func() {
		if r := recover(); r != nil {
			logx.Error(context.Background(), "controlplane: automation eval loop panic recovered", fmt.Errorf("%v", r))
		}
	}()
	if s.store == nil {
		return
	}
	rules := s.store.ListAutomationRules(context.Background(), "")
	for _, rule := range rules {
		if rule == nil || !rule.Enabled {
			continue
		}
		domain := automationRuleToDomain(rule)
		if domain == nil {
			continue
		}
		ctx := s.buildAutomationEvalContext(domain)
		if !automationEngine.Evaluate(domain, ctx) {
			continue
		}

		// AIOps 增强：alert 类型规则命中时，先用 AIOps 做根因分析 + 智能修复方案生成。
		//
		// P0-0 / OPS-AI-P0-02：此处此前调用 executeRemediationPlan **直接下发任务**
		//（Status=pending ⇒ agent 立即可领取），且完全绕过 aiops 引擎的任何风险检查
		// —— 这是产品决策明令禁止的 L3 旁路。现在改为：**只提交待审批提案**，
		// 任务落 pending_approval，无任何 agent 能直接领取，执行须由人审批。
		//
		// 走 aiops.SubmitRemediationProposal 而非就地实现，是为了让 HTTP 与自动化
		// 规则共用同一套证据、风险裁决和 ChangeProposal builder，不产生第二条任务路径。
		if s.aiopsEngine != nil && s.aiopsEngine.IsEnabled() &&
			domain.Trigger.Type == automation.TriggerTypeAlert {
			if alertID := ctx["alert"]; alertID != "" {
				if alert := s.findAlertByID(rule.TenantID, alertID); alert != nil {
					if _, plan, err := s.aiopsEngine.AnalyzeAndRemediate(
						context.Background(),
						&aiops.AlertContext{
							Alert:   alert,
							Logs:    nil,
							Metrics: s.buildDeviceContext(alert.DeviceID),
						},
						remediationConstraints(),
					); err == nil && plan != nil {
						s.submitRemediationProposal(rule, plan, alert, remediationConstraints())
					}
				}
			}
		}

		exec := automationEngine.Execute(domain)
		if exec == nil {
			continue
		}
		storeExec := automationExecToStore(exec, rule.TenantID)
		if storeExec != nil {
			s.store.CreateAutomationExecution(context.Background(), rule.TenantID, storeExec)
		}
	}
}

// buildAutomationEvalContext 构造规则评估上下文（供 automation.Engine.Evaluate 使用）。
//
// 按触发器类型填充：
//   - alert：租户存在活跃告警时填充 ctx["alert"]（引擎据此触发）；
//   - metric_threshold：从设备最新指标解析 trigger.Params["metric"] 对应值填充 ctx["value"]，
//     引擎按 ctx["value"] >= trigger.Params["threshold"] 判定；
//   - schedule：不需要上下文——引擎直接按 trigger.Params["schedule"] 的 cron 表达式
//     对当前时刻求值（并做 1 分钟去重）。这是修复点：此前引擎对 schedule/event
//     无条件返回 true，而本循环每 30s 遍历全部 enabled 规则，导致定时规则
//     每 30 秒执行一次动作；
//   - event：不填充。本循环是周期扫描而非事件源，不注入 ctx["event"]，
//     该类型在此不会触发（须由事件侧显式调用）。
func (s *Server) buildAutomationEvalContext(rule *automation.Rule) map[string]string {
	if rule == nil || s.store == nil {
		return map[string]string{}
	}
	ctx := make(map[string]string)
	tenantID := rule.TenantID
	if tenantID == "" {
		tenantID = "default"
	}
	switch rule.Trigger.Type {
	case automation.TriggerTypeAlert:
		alerts := s.store.Alerts(context.Background(), tenantID)
		if len(alerts) > 0 {
			ctx["alert"] = alerts[0].AlertID
		}
	case automation.TriggerTypeMetricThreshold:
		if v, ok := s.deviceMetricValue(tenantID, rule.Trigger.Params["metric"]); ok {
			ctx["value"] = strconv.FormatFloat(v, 'f', 2, 64)
		}
	case automation.TriggerTypeSchedule:
		// 无需上下文：引擎自取当前时刻做 cron 求值。
	case automation.TriggerTypeEvent:
		// 本循环非事件源，不注入 ctx["event"]，该类型在此不触发。
	default:
		// 未知触发器类型：留空上下文（引擎 Evaluate 返回 false，不触发）。
	}
	return ctx
}

// deviceMetricValue 从租户设备最新指标中解析指定指标名对应数值。
//
// 支持的指标名映射（与 alert_rules/automation metric_threshold 惯例对齐）：
//   - cpu_usage → CPU.Usage（0-100）
//   - mem_usage / memory_usage → Memory.Usage（0-100）
//   - 其他：返回 (0, false)（无对应映射，规则不触发）。
//
// 多设备时返回首个可解析设备的指标值（MVP 语义：任一设备越线即触发）。
func (s *Server) deviceMetricValue(tenantID, metric string) (float64, bool) {
	if metric == "" {
		return 0, false
	}
	devices := s.store.Snapshot(context.Background(), tenantID)
	for _, list := range devices {
		for _, d := range list {
			m := s.store.DeviceMetrics(context.Background(), d.DeviceID)
			if m == nil {
				continue
			}
			switch metric {
			case "cpu_usage", "cpu", "cpu.usage":
				return m.CPU.Usage, true
			case "mem_usage", "memory_usage", "memory.usage", "mem.usage":
				return m.Memory.Usage, true
			default:
				return 0, false
			}
		}
	}
	return 0, false
}

// findAlertByID 按租户 + AlertID 从活跃告警中查找告警对象。
func (s *Server) findAlertByID(tenantID, alertID string) *proto.Alert {
	if s.store == nil || alertID == "" {
		return nil
	}
	for _, a := range s.store.Alerts(context.Background(), tenantID) {
		if a != nil && a.AlertID == alertID {
			return a
		}
	}
	return nil
}

// buildDeviceContext 从设备最新指标构建 aiops.DeviceContext。
func (s *Server) buildDeviceContext(deviceID string) *aiops.DeviceContext {
	if s.store == nil || deviceID == "" {
		return nil
	}
	m := s.store.DeviceMetrics(context.Background(), deviceID)
	if m == nil {
		return nil
	}
	return &aiops.DeviceContext{
		DeviceInfo: &proto.DeviceInfo{
			DeviceID: m.DeviceID,
			Hostname: m.Hostname,
			OS:       m.OS,
			Arch:     m.Arch,
			State:    "online",
		},
		Metrics: &proto.DeviceMetrics{
			CPU:          m.CPU,
			Memory:       m.Memory,
			Disks:        m.Disks,
			Network:      m.Network,
			ProcessCount: m.ProcessCount,
			Uptime:       m.Uptime,
		},
		Uptime: m.Uptime,
	}
}

// remediationConstraints 返回 AI 源修复方案的统一约束。
// 与下发前剧本门禁（aiops.GateRemediationPlan）共用同一组参数，
// 保证可行性判定与提案组装口径一致。
func remediationConstraints() aiops.RemediationConstraints {
	return aiops.RemediationConstraints{
		MaxSteps:        5,
		RiskTolerance:   aiops.RiskLow,
		RequireApproval: true, // AI 源动作一律需审批
		TimeoutSec:      30,
		AutoExecute:     false, // 自动执行授权已撤销
	}
}

// submitRemediationProposal 用真实 Alert 生成 ai-change/v1 ChangeProposal 并留痕。
//
// P0-2：这里只生成可校验提案、路由和证据，不调用 CreateTask，不生成 TaskID；
// automation_executions(status=proposed) 与审计事件仅表示“生成了提案”，
// 不表示已审批、已执行或已解决。高危提案由 P0-3 送入 LEVEE 治理。
// 直接下发函数仍刻意不存在，旁路必须结构上不存在。
//
// DISPATCH 接线（AI-09/AI-13）：下发提案前先过剧本可行性门禁
// aiops.GateRemediationPlan——把方案适配为剧本 DAG 并校验合法性、
// 危险命令与约束可行性，非法/不可满足即 fail-closed 拦截（不生成提案）；
// 可行则把确定性执行序与人读解释附进提案详情。
func (s *Server) submitRemediationProposal(rule *model.AutomationRule, plan *aiops.RemediationPlan, alert *proto.Alert, c aiops.RemediationConstraints) {
	if s.aiopsEngine == nil || plan == nil {
		return
	}
	tenantID := ""
	ruleID := ""
	ruleName := ""
	if rule != nil {
		tenantID = rule.TenantID
		ruleID = rule.ID
		ruleName = rule.Name
	}

	_, expl, gateErr := aiops.GateRemediationPlan(plan, c)
	if gateErr != nil {
		logx.Error(context.Background(), "controlplane: aiops remediation playbook gate blocked proposal", gateErr,
			"ruleID", ruleID, "title", plan.Title)
		return
	}

	proposal, err := s.aiopsEngine.SubmitRemediationProposal(context.Background(), &aiops.ProposeRemediationRequest{
		Plan:     plan,
		TenantID: tenantID,
		Alert:    alert,
	})
	if err != nil {
		logx.Error(context.Background(), "controlplane: aiops remediation proposal failed", err, "ruleID", ruleID, "title", plan.Title)
		return
	}

	// 可见性：执行历史里能查到"这条规则产生了 AI 提案"。
	// 该 fmt.Sprintf 仅用于生成日志/审计文案（AutomationExecution.Detail），
	// 不涉及 shell 命令执行，无注入风险。shell-injection-audit 应排除此场景。
	detail := fmt.Sprintf("AI ChangeProposal（未执行）：标题=%s 提案=%s 路由=%s 风险=%s 目标数=%d 拦截命令=%d 理由=%s",
		plan.Title, proposal.Proposal.ProposalID, proposal.Proposal.RoutingContext.Route,
		proposal.Risk.Level, len(proposal.Proposal.TargetScope.Targets), proposal.Blocked,
		strings.Join(proposal.Risk.Reasons, "；"))
	if expl != nil {
		detail += fmt.Sprintf("；剧本执行序=%s；解释=%s", expl.Decision, strings.Join(expl.Evidence, "；"))
	}
	if s.store != nil {
		s.store.CreateAutomationExecution(context.Background(), tenantID, &model.AutomationExecution{
			ID:        fmt.Sprintf("aiprop-%d", time.Now().UnixNano()),
			TenantID:  tenantID,
			RuleID:    ruleID,
			RuleName:  ruleName,
			Status:    "proposed",
			Detail:    detail,
			StartedAt: time.Now(),
		})
	}
	s.audit(context.Background(), &proto.AuditEvent{
		TenantID: tenantID,
		Action:   "ai_remediation_proposed",
		Target:   ruleID,
		Detail:   detail,
		HighRisk: proposal.Risk.Level == aiops.RiskHigh,
	})
	logx.Info(context.Background(), "controlplane: aiops ChangeProposal 已生成（未创建任务）",
		"ruleID", ruleID, "title", plan.Title, "proposalID", proposal.Proposal.ProposalID,
		"route", proposal.Proposal.RoutingContext.Route, "risk", proposal.Risk.Level)
}
