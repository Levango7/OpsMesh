// alert_inhibit_candidates_test.go — AI-05 候选抑制规则（候选接线）测试。
//
// 覆盖目标（对应 docs/ai-design.md AI-05 接线语义）：
//   - 挖掘历史环形上限 + 租户过滤；
//   - GenerateInhibitRules 产出落候选 registry：Status 恒 "candidate"、
//     (source,target) 去重、不自动生效（alertInhibitor 不被触碰）；
//   - 未启用：GET 返回 enabled=false、POST 明确 409——零行为变化；
//   - evaluateAlertsOnce 采样：启用时挖掘历史收到本轮告警事件，且落库
//     告警与未启用场景逐字段一致（触发/通知行为不变）。
package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/alertengine"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// miningStubMetrics 恒定返回超阈值指标，使评估规则必然触发（Duration=0 立即触发）。
type miningStubMetrics struct{}

func (miningStubMetrics) Query(string, string, time.Duration) (float64, error) {
	return 95, nil
}

// TestInhibitMiningHistoryRingCap 守护：挖掘历史有界（环形淘汰最旧）。
func TestInhibitMiningHistoryRingCap(t *testing.T) {
	m := newInhibitMining()
	base := time.Now().Add(-time.Hour)
	evs := make([]*alertengine.AlertEvent, 0, 1100)
	for i := 0; i < 1100; i++ {
		evs = append(evs, &alertengine.AlertEvent{RuleID: "r", DeviceID: "d", TenantID: "t1",
			FiredAt: base.Add(time.Duration(i) * time.Second)})
	}
	m.recordEvents(evs)
	got := m.historyForTenant("")
	if len(got) != inhibitMiningHistoryCap {
		t.Fatalf("history len = %d, want %d（环形上限）", len(got), inhibitMiningHistoryCap)
	}
	// 淘汰的是最旧的 100 条：保留的首条应为 evs[100]。
	if !got[0].FiredAt.Equal(evs[100].FiredAt) {
		t.Fatalf("保留首条应淘汰最旧 100 条后从 evs[100] 起，got %v want %v", got[0].FiredAt, evs[100].FiredAt)
	}
}

// TestInhibitMiningTenantFilter 守护：历史按租户行级隔离。
func TestInhibitMiningTenantFilter(t *testing.T) {
	m := newInhibitMining()
	m.recordEvents([]*alertengine.AlertEvent{
		{RuleID: "r1", DeviceID: "d1", TenantID: "t1"},
		{RuleID: "r2", DeviceID: "d2", TenantID: "t2"},
	})
	if got := len(m.historyForTenant("t1")); got != 1 {
		t.Fatalf("t1 history = %d, want 1", got)
	}
	if got := len(m.historyForTenant("t2")); got != 1 {
		t.Fatalf("t2 history = %d, want 1", got)
	}
	if got := len(m.historyForTenant("")); got != 2 {
		t.Fatalf("all history = %d, want 2", got)
	}
}

// seedPairedMiningHistory 构造 10 台设备各触发 rule-a → rule-b（时序先行）
// 的历史，满足支持度/置信度/因果方向三重判定，应产出 a→b 一条候选。
func seedPairedMiningHistory(m *inhibitMining, tenant string) {
	base := time.Now().Add(-time.Hour)
	var evs []*alertengine.AlertEvent
	for i := 0; i < 10; i++ {
		d := "d" + string(rune('0'+i))
		evs = append(evs,
			&alertengine.AlertEvent{RuleID: "rule-a", DeviceID: d, TenantID: tenant,
				Severity: "critical", FiredAt: base.Add(time.Duration(i) * time.Minute)},
			&alertengine.AlertEvent{RuleID: "rule-b", DeviceID: d, TenantID: tenant,
				Severity: "warning", FiredAt: base.Add(time.Duration(i)*time.Minute + time.Minute)},
		)
	}
	m.recordEvents(evs)
}

// TestGenerateInhibitCandidatesDedupeAndStatus 守护：算法核产出经
// (source,target) 去重落 registry，Status 恒 candidate，重复生成零新增。
func TestGenerateInhibitCandidatesDedupeAndStatus(t *testing.T) {
	m := newInhibitMining()
	seedPairedMiningHistory(m, "t1")

	events := m.historyForTenant("t1")
	rules := alertengine.GenerateInhibitRules(events, alertengine.InhibitGenConfig{})
	if len(rules) != 1 {
		t.Fatalf("GenerateInhibitRules = %d rules, want 1（a→b）: %+v", len(rules), rules)
	}
	if rules[0].SourceMatch["ruleID"] != "rule-a" || rules[0].TargetMatch["ruleID"] != "rule-b" {
		t.Fatalf("因果方向应为 rule-a→rule-b，got %+v", rules[0])
	}
	if added := m.addCandidates("t1", rules); added != 1 {
		t.Fatalf("added = %d, want 1", added)
	}
	cands := m.candidatesForTenant("t1")
	if len(cands) != 1 {
		t.Fatalf("candidates = %d, want 1", len(cands))
	}
	c := cands[0]
	if c.Status != inhibitCandidateStatus {
		t.Fatalf("status = %q, want %q（非生效候选）", c.Status, inhibitCandidateStatus)
	}
	if c.TenantID != "t1" || c.Source != inhibitCandidateSource {
		t.Fatalf("tenant/source = %q/%q, want %q/%q", c.TenantID, c.Source, "t1", inhibitCandidateSource)
	}
	// 再次生成：同 (source,target) 去重，零新增。
	if added := m.addCandidates("t1", rules); added != 0 {
		t.Fatalf("重复生成 added = %d, want 0", added)
	}
	// 其他租户不可见（行级隔离）。
	if got := len(m.candidatesForTenant("t2")); got != 0 {
		t.Fatalf("t2 candidates = %d, want 0", got)
	}
}

// TestHandleInhibitCandidatesDisabled 守护：未启用（无 aiops 引擎/无 mining）
// 时 GET 返回 enabled=false 空列表、POST 明确 409——零行为变化、不 panic。
func TestHandleInhibitCandidatesDisabled(t *testing.T) {
	s := newAlertsTestServer() // aiopsEngine/inhibitMining 均为 nil

	req := httptest.NewRequest(http.MethodGet, "/api/v1/alert-inhibit-candidates", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	s.handleInhibitCandidates(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET disabled = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if enabled, _ := body["enabled"].(bool); enabled {
		t.Fatal("未启用时 enabled 应为 false")
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/alert-inhibit-candidates/generate", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec = httptest.NewRecorder()
	s.handleInhibitCandidateGenerate(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST disabled = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
}

// TestHandleInhibitCandidateGenerateEnabled 守护：启用时 POST 生成候选、
// GET 按租户列举，候选恒为 candidate 状态且 alertInhibitor 不被触碰。
func TestHandleInhibitCandidateGenerateEnabled(t *testing.T) {
	s := newNoiseTestServer(true) // aiopsEngine + inhibitMining 已挂
	seedPairedMiningHistory(s.inhibitMining, "t1")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/alert-inhibit-candidates/generate", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	req.Header.Set("X-User-Id", "u1")
	rec := httptest.NewRecorder()
	s.handleInhibitCandidateGenerate(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST generate = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Generated  int                     `json:"generated"`
		Status     string                  `json:"status"`
		Candidates []*InhibitRuleCandidate `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Generated != 1 {
		t.Fatalf("generated = %d, want 1; body=%s", body.Generated, rec.Body.String())
	}
	if body.Status != inhibitCandidateStatus {
		t.Fatalf("status = %q, want %q", body.Status, inhibitCandidateStatus)
	}
	// 候选只进 registry，绝不注入抑制器（不自动生效）。
	if s.alertInhibitor != nil {
		t.Fatal("生成候选不得构造/触碰 alertInhibitor")
	}

	// GET 按租户隔离：t1 可见，t2 不可见。
	get := func(tenant string) []*InhibitRuleCandidate {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/alert-inhibit-candidates", nil)
		req.Header.Set("X-Tenant-ID", tenant)
		rec := httptest.NewRecorder()
		s.handleInhibitCandidates(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var out struct {
			Enabled    bool                    `json:"enabled"`
			Candidates []*InhibitRuleCandidate `json:"candidates"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !out.Enabled {
			t.Fatal("启用时 enabled 应为 true")
		}
		return out.Candidates
	}
	t1 := get("t1")
	if len(t1) != 1 || t1[0].Status != inhibitCandidateStatus {
		t.Fatalf("t1 candidates = %+v, want 1 条 candidate", t1)
	}
	if t1[0].SourceMatch["ruleID"] != "rule-a" || t1[0].TargetMatch["ruleID"] != "rule-b" {
		t.Fatalf("候选规则应为 rule-a→rule-b，got %+v", t1[0])
	}
	if got := len(get("t2")); got != 0 {
		t.Fatalf("t2 candidates = %d, want 0（租户隔离）", got)
	}
}

// TestEvaluateAlertsOnceSamplesMiningHistory 守护：启用时评估循环把本轮
// 通过静默/抑制过滤的告警事件记入挖掘历史；且触发→落库行为与未启用场景
// 逐字段一致（AI-05 采样不改变既有判定）。
func TestEvaluateAlertsOnceSamplesMiningHistory(t *testing.T) {
	runOnce := func(s *Server) {
		s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{DeviceID: "d1", Segment: "seg-a", TenantID: "t1"})
		if err := s.alertEngine.AddRule(&alertengine.AlertRule{
			ID: "r-cpu", TenantID: "t1", Enabled: true, Severity: "critical",
			Conditions: []alertengine.Condition{{Metric: "cpu_usage", Operator: ">", Threshold: 80}},
		}); err != nil {
			t.Fatalf("AddRule: %v", err)
		}
		s.evaluateAlertsOnce(context.Background())
	}

	// 未启用（mining nil）：行为基线。
	disabled := newAlertsTestServer()
	disabled.alertEngine = alertengine.NewEngine(miningStubMetrics{}, nil, nil)
	runOnce(disabled)
	baseAlerts := disabled.store.Alerts(context.Background(), "t1")
	if len(baseAlerts) != 1 {
		t.Fatalf("基线落库告警 = %d, want 1", len(baseAlerts))
	}

	// 启用（mining 挂上）：同样的触发→落库，外加历史采样。
	enabled := newNoiseTestServer(true)
	enabled.alertEngine = alertengine.NewEngine(miningStubMetrics{}, nil, nil)
	runOnce(enabled)

	history := enabled.inhibitMining.historyForTenant("t1")
	if len(history) != 1 {
		t.Fatalf("挖掘历史 = %d, want 1", len(history))
	}
	if history[0].RuleID != "r-cpu" || history[0].DeviceID != "d1" {
		t.Fatalf("采样事件不符：%+v", history[0])
	}
	// 落库告警与基线逐字段一致（除时间戳/ID 由 notifyAlertGroup 生成的字段外，
	// 触发行为完全相同：同一条规则、同一台设备、同一条告警）。
	gotAlerts := enabled.store.Alerts(context.Background(), "t1")
	if len(gotAlerts) != 1 {
		t.Fatalf("启用后落库告警 = %d, want 1（行为不变）", len(gotAlerts))
	}
	if gotAlerts[0].DeviceID != baseAlerts[0].DeviceID ||
		gotAlerts[0].Severity != baseAlerts[0].Severity ||
		gotAlerts[0].Message != baseAlerts[0].Message {
		t.Fatalf("启用采样后落库告警字段漂移：got %+v, baseline %+v", gotAlerts[0], baseAlerts[0])
	}
}

// TestRecordAlertEventsForMiningNilSafe 守护：mining 为 nil（未启用）时
// 采样零开销、不 panic（向后兼容）。
func TestRecordAlertEventsForMiningNilSafe(t *testing.T) {
	s := newAlertsTestServer()
	s.recordAlertEventsForMining(context.Background(), []*alertengine.AlertEvent{
		{RuleID: "r", DeviceID: "d", TenantID: "t1"},
	})
}
