// aiops_candidates_test.go — AI-03/AI-04/AI-06 incident 查询面候选标注测试。
//
// 覆盖目标（对应 docs/ai-design.md AI-03/AI-04/AI-06 接线语义，风格仿
// controlplane 的 alert_noise_annotation_test.go）：
//   - 未启用（OPSMESH_AIOPS_ENABLED 缺省 false）：输入原样返回（同一底层
//     指针、零拷贝、无 ai_candidates 字段）——零行为变化；
//   - 启用：AI-04 预测优先级候选、AI-06 融合候选 + evidenceCoverage 如实
//     标注、AI-03 cmdb 缺源如实标注（rootCauseAvailable=false + note），
//     且**只写在响应副本上**，store 返回的原始 incident 不被触碰；
//   - HTTP 层：启用时响应多出 ai_candidates 字段，禁用时响应逐字节不含
//     该字段；
//   - 纯函数映射：severity 折算表、证据组装与归一化、以及 AI-03 在真实
//     CausalGraph 输入下的候选映射（未来接 cmdb 拓扑的既有语义锚点）。
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/aggregate"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/service"
)

// aiHarness 测试装配：保留 handler / store 引用以便直构与注入。
type aiHarness struct {
	ts    *httptest.Server
	h     *Handler
	store *models.MemoryStore
}

// newAITestServer 组装 AI 候选标注测试服务器：enabled=true 时打开门控。
func newAITestServer(t *testing.T, enabled bool) *aiHarness {
	t.Helper()
	store := models.NewMemoryStore()
	eng := aggregate.NewEngine(5 * time.Minute)
	svc := service.NewService(store, eng)
	h := NewHandler(svc)
	h.SetAIOpsEnabled(enabled)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return &aiHarness{ts: httptest.NewServer(mux), h: h, store: store}
}

// aiTestIncident 构造一条 incident：critical 严重度、两个受影响设备、
// 累计 30 条告警（告警数在归一化区间内）。
func aiTestIncident() *models.Incident {
	now := time.Now()
	return &models.Incident{
		ID:          "inc-ai-1",
		TenantID:    "t1",
		Title:       "AI candidate annotation fixture",
		Description: "fixture",
		Severity:    models.SeverityCritical,
		Status:      models.StatusDetected,
		AlertIDs:    make([]string, 30),
		DeviceIDs:   []string{"d1", "d2"},
		Tags:        map[string]string{},
		DetectedAt:  now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

// TestAnnotateIncidentAICandidatesDisabledReturnsInputUnchanged 守护：未启用
// 时输入原样返回（同一切片、同一指针），无任何拷贝与改写——禁用路径零行为变化。
func TestAnnotateIncidentAICandidatesDisabledReturnsInputUnchanged(t *testing.T) {
	hh := newAITestServer(t, false)
	defer hh.ts.Close()

	inc := aiTestIncident()
	in := []*models.Incident{inc}

	got := hh.h.annotateIncidentAICandidates(context.Background(), in)

	if len(got) != len(in) {
		t.Fatalf("len = %d, want %d", len(got), len(in))
	}
	if got[0] != inc {
		t.Fatal("禁用路径必须原样返回同一指针")
	}
	if got[0].AICandidates != nil {
		t.Fatalf("禁用路径不应有 ai_candidates 标注：%+v", got[0].AICandidates)
	}
}

// TestAnnotateIncidentAICandidatesEnabledFillsCandidates 守护：启用时三个
// 能力的候选标注语义正确。
func TestAnnotateIncidentAICandidatesEnabledFillsCandidates(t *testing.T) {
	hh := newAITestServer(t, true)
	defer hh.ts.Close()

	inc := aiTestIncident()
	got := hh.h.annotateIncidentAICandidates(context.Background(), []*models.Incident{inc})
	ai := got[0].AICandidates
	if ai == nil {
		t.Fatal("启用时应有 ai_candidates 标注")
	}

	// AI-03：cmdb 拓扑在 incident-svc 不可达 → 如实标注缺源，不硬造候选。
	if ai.RootCauseAvailable {
		t.Fatal("cmdb 拓扑未接入时应标注 rootCauseAvailable=false")
	}
	if ai.RootCauseNote == "" || !strings.Contains(ai.RootCauseNote, "cmdb") {
		t.Fatalf("缺源原因说明应注明 cmdb：%q", ai.RootCauseNote)
	}
	if len(ai.RootCauses) != 0 {
		t.Fatalf("缺源时不得产出候选根因：%+v", ai.RootCauses)
	}

	// AI-04：预测优先级候选字段完整，且不触碰真实 Severity。
	if ai.PredictedPriority == "" {
		t.Fatal("AI-04 应产出 predictedPriority 候选")
	}
	switch ai.PredictedPriority {
	case "low", "medium", "high", "critical":
	default:
		t.Fatalf("predictedPriority 取值非法：%q", ai.PredictedPriority)
	}
	if ai.PredictedPriorityScore < 0 || ai.PredictedPriorityScore > 1 {
		t.Fatalf("predictedPriorityScore 应在 [0,1]：%v", ai.PredictedPriorityScore)
	}
	if ai.PredictedPriorityConfidence < 0 || ai.PredictedPriorityConfidence > 1 {
		t.Fatalf("predictedPriorityConfidence 应在 [0,1]：%v", ai.PredictedPriorityConfidence)
	}
	if ai.PredictedPriorityBasis == "" {
		t.Fatal("predictedPriorityBasis 应有依据解释")
	}

	// AI-06：最小证据集（DeviceIDs × metric 源）+ 缺源如实标注。
	if ai.EvidenceCoverage == nil {
		t.Fatal("AI-06 应产出 evidenceCoverage")
	}
	for _, src := range []string{"topology", "log", "change"} {
		if ai.EvidenceCoverage[src] {
			t.Fatalf("证据源 %s 在 incident-svc 不可得，不得标注为 true", src)
		}
	}
	if !ai.EvidenceCoverage["metric"] {
		t.Fatal("metric 源由 incident 自带字段组装，应标注为 true")
	}
	if len(ai.FusedRootCauses) == 0 {
		t.Fatal("AI-06 应产出融合候选")
	}
	seen := map[string]bool{}
	for _, c := range ai.FusedRootCauses {
		if c.Node != "d1" && c.Node != "d2" {
			t.Fatalf("融合候选节点只能是 incident DeviceIDs：%q", c.Node)
		}
		seen[c.Node] = true
		if c.Score < 0 || c.Score > 1 {
			t.Fatalf("融合分应在 [0,1]：%v", c.Score)
		}
		if len(c.Sources) != 1 || c.Sources[0] != "metric" {
			t.Fatalf("佐证源应恰为 [metric]：%v", c.Sources)
		}
	}
	if !seen["d1"] || !seen["d2"] {
		t.Fatalf("两个候选节点都应参与融合：%+v", ai.FusedRootCauses)
	}
}

// TestAnnotateIncidentAICandidatesPriorityRanksBySeverity 守护：AI-04 预测
// 优先级随真实严重度单调（critical 事件的预测分 > low 事件）——候选反映
// 输入而非常量；真实 Severity 字段不改写。
func TestAnnotateIncidentAICandidatesPriorityRanksBySeverity(t *testing.T) {
	hh := newAITestServer(t, true)
	defer hh.ts.Close()

	crit := aiTestIncident()
	low := aiTestIncident()
	low.ID = "inc-ai-2"
	low.Severity = models.SeverityLow

	got := hh.h.annotateIncidentAICandidates(context.Background(), []*models.Incident{crit, low})
	high, lowAnn := got[0].AICandidates, got[1].AICandidates
	if high == nil || lowAnn == nil {
		t.Fatal("启用时两条都应有标注")
	}
	if high.PredictedPriorityScore <= lowAnn.PredictedPriorityScore {
		t.Fatalf("critical 预测分应高于 low：critical=%v low=%v",
			high.PredictedPriorityScore, lowAnn.PredictedPriorityScore)
	}
	if crit.Severity != models.SeverityCritical || low.Severity != models.SeverityLow {
		t.Fatalf("真实 Severity 不得被改写：%q / %q", crit.Severity, low.Severity)
	}
}

// TestAnnotateIncidentAICandidatesDoesNotMutateStoreIncidents 守护：标注只写
// 响应副本，store 返回的原始 incident 指针与内容不被触碰（查询面只读语义）。
func TestAnnotateIncidentAICandidatesDoesNotMutateStoreIncidents(t *testing.T) {
	hh := newAITestServer(t, true)
	defer hh.ts.Close()

	inc := aiTestIncident()
	origPtr, origSeverity, origAlerts := inc, inc.Severity, len(inc.AlertIDs)

	got := hh.h.annotateIncidentAICandidates(context.Background(), []*models.Incident{inc})

	if got[0] == origPtr {
		t.Fatal("启用路径必须返回副本而非原指针")
	}
	if origPtr.AICandidates != nil {
		t.Fatalf("store 原始 incident 被改写：AICandidates = %+v", origPtr.AICandidates)
	}
	if origPtr.Severity != origSeverity || len(origPtr.AlertIDs) != origAlerts {
		t.Fatal("store 原始 incident 内容被改写")
	}
}

// TestAnnotateIncidentAICandidatesEmptyList 守护：空列表原样返回（不 panic）。
func TestAnnotateIncidentAICandidatesEmptyList(t *testing.T) {
	hh := newAITestServer(t, true)
	defer hh.ts.Close()

	in := []*models.Incident{}
	got := hh.h.annotateIncidentAICandidates(context.Background(), in)
	if len(got) != 0 || !hh.h.aiIncidentCandidatesEnabled() {
		t.Fatalf("空列表应原样返回且门控为开：len=%d enabled=%v", len(got), hh.h.aiIncidentCandidatesEnabled())
	}
}

// TestIncidentSeverityToAI 固定映射表：五级严重度 → 算法核三档词汇。
func TestIncidentSeverityToAI(t *testing.T) {
	cases := map[models.Severity]string{
		models.SeverityCritical:  "critical",
		models.SeverityHigh:      "warning",
		models.SeverityMedium:    "warning",
		models.SeverityLow:       "info",
		models.SeverityInfo:      "info",
		models.Severity("bogus"): "",
	}
	for in, want := range cases {
		if got := incidentSeverityToAI(in); got != want {
			t.Fatalf("incidentSeverityToAI(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestPriorityHistoryFromIncident 守护：最小历史记录只用 incident 自带字段
// （OccurredAt 优先、AlertIDs 计数、其余特征置 0），时间轴缺失时不预测。
func TestPriorityHistoryFromIncident(t *testing.T) {
	occ := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	inc := aiTestIncident()
	inc.OccurredAt = &occ
	inc.DetectedAt = occ.Add(3 * time.Minute)

	hist := priorityHistoryFromIncident(inc)
	if len(hist) != 1 {
		t.Fatalf("hist = %d 条, want 1", len(hist))
	}
	if !hist[0].Timestamp.Equal(occ) {
		t.Fatalf("Timestamp = %v, want OccurredAt %v", hist[0].Timestamp, occ)
	}
	if hist[0].Severity != "critical" || hist[0].AlertCount != 30 {
		t.Fatalf("record = %+v", hist[0])
	}
	if hist[0].ZScore != 0 || hist[0].ConcurrentAlerts != 0 || hist[0].RecentChanges != 0 {
		t.Fatalf("incident-svc 不持有的特征必须置 0（缺证据≠伪造）：%+v", hist[0])
	}

	// 时间轴缺失：不预测（不拿 Now 造数据）。
	zero := aiTestIncident()
	zero.OccurredAt, zero.DetectedAt = nil, time.Time{}
	if priorityHistoryFromIncident(zero) != nil {
		t.Fatal("无时间轴时应返回 nil（不预测）")
	}
}

// TestEvidenceFromIncident 守护：最小证据集 = DeviceIDs × metric 源，
// 分值 = 累计告警数归一化，封顶于 aiEvidenceMetricCap。
func TestEvidenceFromIncident(t *testing.T) {
	inc := aiTestIncident() // 30 alerts / 2 devices
	ev := evidenceFromIncident(inc)
	if len(ev) != 2 {
		t.Fatalf("ev = %d 条, want 2", len(ev))
	}
	want := 30.0 / 50.0
	for _, e := range ev {
		if e.Source != aiops.SourceMetric {
			t.Fatalf("source = %q, want metric", e.Source)
		}
		if e.Score != want {
			t.Fatalf("node %s score = %v, want %v", e.Node, e.Score, want)
		}
	}

	// 告警数超上限 → 截断到 1.0。
	capped := aiTestIncident()
	capped.AlertIDs = make([]string, 99)
	for _, e := range evidenceFromIncident(capped) {
		if e.Score != 1 {
			t.Fatalf("封顶后 score = %v, want 1", e.Score)
		}
	}

	// 无设备 → 无证据（不硬造候选节点）。
	if evidenceFromIncident(&models.Incident{AlertIDs: []string{"a"}}) != nil {
		t.Fatal("无 DeviceIDs 时应返回 nil")
	}
}

// TestRootCauseCandidatesFromGraph 守护：AI-03 在真实 CausalGraph 输入下的
// 候选映射正确（未来接 cmdb 拓扑时的既有语义锚点）——上游节点 a 沿因果方向
// 解释全部症状，排名第一，路径为 a→s1。
func TestRootCauseCandidatesFromGraph(t *testing.T) {
	g := aiops.NewCausalGraph()
	if err := g.AddEdge("a", "s1", 1); err != nil {
		t.Fatalf("AddEdge: %v", err)
	}
	if err := g.AddEdge("a", "s2", 2); err != nil {
		t.Fatalf("AddEdge: %v", err)
	}

	cands, err := rootCauseCandidatesFromGraph(g, []string{"s1", "s2"})
	if err != nil {
		t.Fatalf("rootCauseCandidatesFromGraph: %v", err)
	}
	if len(cands) != 1 {
		t.Fatalf("cands = %d 条, want 1（症状自身不参与排名）", len(cands))
	}
	c := cands[0]
	if c.Node != "a" || c.Explains != 2 {
		t.Fatalf("candidate = %+v", c)
	}
	if c.Score <= 0 || c.Score > 1 || c.Confidence <= 0 || c.Confidence > 1 {
		t.Fatalf("score/confidence 应在 (0,1]：%+v", c)
	}
	if len(c.Path) != 2 || c.Path[0] != "a" || c.Path[1] != "s1" {
		t.Fatalf("path = %v, want [a s1]", c.Path)
	}

	// 防御：nil 图拒绝。
	if _, err := rootCauseCandidatesFromGraph(nil, []string{"s1"}); err == nil {
		t.Fatal("nil 图应报错")
	}
}

// TestHandleIncidents_AICandidatesInResponseWhenEnabled HTTP 层：启用时列表
// 与详情响应出现 ai_candidates 字段（只增不改），store incident 仍无标注。
func TestHandleIncidents_AICandidatesInResponseWhenEnabled(t *testing.T) {
	hh := newAITestServer(t, true)
	defer hh.ts.Close()

	if hh.store.CreateIncident(aiTestIncident()) == nil {
		t.Fatal("seed incident 失败")
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	hh.h.handleIncidents(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"ai_candidates"`) {
		t.Fatalf("启用时列表响应应包含 ai_candidates 标注：%s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/incidents/inc-ai-1", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec = httptest.NewRecorder()
	hh.h.handleIncidentDetail(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"ai_candidates"`) {
		t.Fatalf("启用时详情响应应包含 ai_candidates 标注：%s", rec.Body.String())
	}

	// store 数据不被触碰。
	if stored := hh.store.GetIncident("inc-ai-1", "t1"); stored != nil && stored.AICandidates != nil {
		t.Fatalf("store incident 不应被标注：%+v", stored.AICandidates)
	}
}

// TestHandleIncidents_NoAIFieldWhenDisabled HTTP 层：禁用时响应逐字节不含
// ai_candidates 字段（omitempty + 未启用原样返回的双保险）。
func TestHandleIncidents_NoAIFieldWhenDisabled(t *testing.T) {
	hh := newAITestServer(t, false)
	defer hh.ts.Close()

	if hh.store.CreateIncident(aiTestIncident()) == nil {
		t.Fatal("seed incident 失败")
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	hh.h.handleIncidents(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ai_candidates") {
		t.Fatalf("禁用时响应不得包含 ai_candidates 字段：%s", rec.Body.String())
	}
	var arr []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &arr); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(arr) != 1 {
		t.Fatalf("incidents = %d, want 1", len(arr))
	}
	if _, ok := arr[0]["ai_candidates"]; ok {
		t.Fatal("禁用时响应不得出现 ai_candidates 键")
	}
}
