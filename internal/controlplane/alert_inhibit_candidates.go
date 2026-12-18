// alert_inhibit_candidates.go — AI-05 抑制规则自动生成的候选接线。
//
// 为什么是"候选 registry + 最小 handler"而不是写入既有抑制存储：
//   - 抑制规则现无运行期创建入口：alertInhibitor 只在启动时由
//     --inhibit-rules-file 加载（LoadInhibitRules），没有 store 表、
//     没有创建 API，也没有状态字段可复用"非生效值"；
//   - 因此候选规则落**进程内 registry**，Status 恒为 "candidate"
//     （非生效值，本模块自定义并只此一用）；绝不注入 s.alertInhibitor，
//     不落盘、不参与 IsInhibited 判定——规则生效仍须人工把确认后的
//     规则写入 --inhibit-rules-file 并重启（既有生效路径，人在回路）。
//
// 挖掘数据源：evaluateAlertsOnce 在 aiops Enabled 时把通过静默/抑制
// 过滤的告警事件记入环形历史（只读采样，append-only，不影响聚合/通知）。
// 生成 handler 用该历史调 alertengine.GenerateInhibitRules（AI-05 算法核：
// 频繁 2-项集 + 双向置信度 + 时序因果定向）。
//
// 门控与租户：生成/列举均挂 aiops 引擎 Enabled 开关之后；历史按请求
// 租户过滤（X-Tenant-ID 行级隔离），候选按生成租户存储与列举。

package controlplane

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Levango7/OpsMesh/internal/alertengine"
	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// inhibitCandidateSeq 候选 ID 单调序号：time.Now().UnixNano() 在 Windows
// 计时粒度下同批生成可能同值，叠加序号保证 ID 唯一。
var inhibitCandidateSeq atomic.Uint64

// 候选抑制规则的状态与来源标识（非生效值：仅 "candidate" 一用）。
const (
	// inhibitCandidateStatus 候选状态：未生效，须人工确认后写入
	// --inhibit-rules-file 走既有生效路径。
	inhibitCandidateStatus = "candidate"
	// inhibitCandidateSource 生成来源标识（审计与溯源用）。
	inhibitCandidateSource = "aiops:generate-inhibit-rules"
	// inhibitMiningHistoryCap 挖掘历史环形上限（按条数有界防泄漏）。
	inhibitMiningHistoryCap = 1000
	// inhibitCandidateCap 候选 registry 上限（按条数有界防泄漏）。
	inhibitCandidateCap = 200
)

// InhibitRuleCandidate 待人工确认的候选抑制规则（AI-05 产出）。
//
// Status 恒为 inhibitCandidateStatus（"candidate"）：本结构只是算法核
// 产出的候选快照，不进 AlertInhibitor、不参与任何抑制判定。
type InhibitRuleCandidate struct {
	ID          string            `json:"id"`
	TenantID    string            `json:"tenantID"`
	Status      string            `json:"status"` // 恒 "candidate"（非生效）
	Name        string            `json:"name"`
	SourceMatch map[string]string `json:"sourceMatch"`
	TargetMatch map[string]string `json:"targetMatch"`
	Equal       []string          `json:"equal"`
	Source      string            `json:"source"`
	CreatedAt   time.Time         `json:"createdAt"`
}

// inhibitMining AI-05 挖掘状态：告警事件环形历史 + 候选 registry。
// 由 Server.inhibitMining 持有；nil=未启用（aiops 关闭时），各入口防御返回。
type inhibitMining struct {
	mu         sync.Mutex
	history    []*alertengine.AlertEvent // 挖掘用告警事件历史（环形，上限 inhibitMiningHistoryCap）
	candidates []*InhibitRuleCandidate   // 候选抑制规则（上限 inhibitCandidateCap，超出淘汰最旧）
}

// newInhibitMining 构造挖掘状态。
func newInhibitMining() *inhibitMining {
	return &inhibitMining{}
}

// recordEvents 追加告警事件到挖掘历史（环形，超出淘汰最旧）。
// 事件为引用透传：调用方（evaluateAlertsOnce）产出的事件在此之后
// 只被读取，无共享写风险。
func (m *inhibitMining) recordEvents(evs []*alertengine.AlertEvent) {
	if m == nil || len(evs) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history = append(m.history, evs...)
	if overflow := len(m.history) - inhibitMiningHistoryCap; overflow > 0 {
		m.history = m.history[overflow:]
	}
}

// historyForTenant 返回指定租户的历史快照（tenantID 为空 = 全部）。
func (m *inhibitMining) historyForTenant(tenantID string) []*alertengine.AlertEvent {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*alertengine.AlertEvent, 0, len(m.history))
	for _, ev := range m.history {
		if ev == nil {
			continue
		}
		if tenantID != "" && ev.TenantID != tenantID {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// candidateKey 候选去重键：(source ruleID, target ruleID)。
func candidateKey(r alertengine.InhibitRule) [2]string {
	return [2]string{r.SourceMatch["ruleID"], r.TargetMatch["ruleID"]}
}

// addCandidates 追加候选（同租户内按 (source,target) 去重），返回新增条数。
func (m *inhibitMining) addCandidates(tenantID string, rules []alertengine.InhibitRule) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[[2]string]struct{}, len(m.candidates))
	for _, c := range m.candidates {
		if c.TenantID == tenantID {
			seen[candidateKey(alertengine.InhibitRule{
				SourceMatch: c.SourceMatch,
				TargetMatch: c.TargetMatch,
			})] = struct{}{}
		}
	}
	added := 0
	for _, r := range rules {
		key := candidateKey(r)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		m.candidates = append(m.candidates, &InhibitRuleCandidate{
			ID:          fmt.Sprintf("aic-%d-%d", time.Now().UnixNano(), inhibitCandidateSeq.Add(1)),
			TenantID:    tenantID,
			Status:      inhibitCandidateStatus,
			Name:        r.Name,
			SourceMatch: r.SourceMatch,
			TargetMatch: r.TargetMatch,
			Equal:       r.Equal,
			Source:      inhibitCandidateSource,
			CreatedAt:   time.Now(),
		})
		added++
	}
	if overflow := len(m.candidates) - inhibitCandidateCap; overflow > 0 {
		m.candidates = m.candidates[overflow:]
	}
	return added
}

// candidatesForTenant 返回指定租户的候选快照（tenantID 为空 = 全部）。
func (m *inhibitMining) candidatesForTenant(tenantID string) []*InhibitRuleCandidate {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*InhibitRuleCandidate, 0, len(m.candidates))
	for _, c := range m.candidates {
		if tenantID != "" && c.TenantID != tenantID {
			continue
		}
		out = append(out, c)
	}
	return out
}

// recordAlertEventsForMining AI-05 挖掘数据源登记：aiops Enabled 时把本轮
// 已通过静默/抑制过滤的告警事件记入环形历史。
//
// 只读采样：append 到 mining 内部缓冲，不改变 allEvents/filtered 的内容、
// 顺序与后续聚合/通知行为；未启用（mining 为 nil）时零开销返回。
func (s *Server) recordAlertEventsForMining(ctx context.Context, evs []*alertengine.AlertEvent) {
	if s.inhibitMining == nil {
		return
	}
	s.inhibitMining.recordEvents(evs)
}

// aiInhibitCandidatesEnabled 返回 AI-05 候选生成是否可用：
// aiops Enabled 且挖掘状态已构造。未启用时生成/列举入口均明确拒绝。
func (s *Server) aiInhibitCandidatesEnabled() bool {
	return s.aiNoiseCandidatesEnabled() && s.inhibitMining != nil
}

// handleInhibitCandidates 处理 /api/v1/alert-inhibit-candidates：
// GET 列举当前租户的候选抑制规则（含 Status=candidate）。
func (s *Server) handleInhibitCandidates(w http.ResponseWriter, r *http.Request) {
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
	if !s.aiInhibitCandidatesEnabled() {
		paginate.WriteJSON(w, http.StatusOK, map[string]any{"enabled": false, "candidates": []any{}})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled":    true,
		"candidates": s.inhibitMining.candidatesForTenant(actx.TenantID),
	})
}

// handleInhibitCandidateGenerate 处理 POST /api/v1/alert-inhibit-candidates/generate：
// 用当前租户的挖掘历史跑 alertengine.GenerateInhibitRules，产出追加为
// 候选（Status=candidate，去重）。**不自动生效**：候选只进 registry，
// 抑制器（s.alertInhibitor）不受任何影响。
func (s *Server) handleInhibitCandidateGenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:write"); !ok {
		return
	}
	if !s.aiInhibitCandidatesEnabled() {
		paginate.JSONError(w, http.StatusConflict, "AI-05 candidate generation disabled: requires --aiops-enabled")
		return
	}
	events := s.inhibitMining.historyForTenant(actx.TenantID)
	// 默认阈值（InhibitGenConfig 零值 → 算法核回退 0.1/0.8）。
	rules := alertengine.GenerateInhibitRules(events, alertengine.InhibitGenConfig{})
	added := s.inhibitMining.addCandidates(actx.TenantID, rules)
	// 审计留痕（AI 决策可解释性）：记录挖掘输入规模与新增候选数。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: actx.UserID, Action: "generate_inhibit_candidates",
		Target: inhibitCandidateSource,
		Detail: sanitizeAuditDetail(fmt.Sprintf("historyEvents=%d generatedRules=%d newCandidates=%d status=%s (not effective; manual review required)", len(events), len(rules), added, inhibitCandidateStatus)),
	})
	logx.Info(r.Context(), "AI-05 候选抑制规则已生成（不自动生效）",
		"tenantID", actx.TenantID, "historyEvents", len(events), "generatedRules", len(rules), "newCandidates", added)
	paginate.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled":    true,
		"generated":  added,
		"status":     inhibitCandidateStatus,
		"candidates": s.inhibitMining.candidatesForTenant(actx.TenantID),
	})
}
