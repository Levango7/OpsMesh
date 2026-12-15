package aiops

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestExplainAnomalyAnomalous(t *testing.T) {
	e, err := ExplainAnomaly(160, 100, 10, 3)
	if err != nil {
		t.Fatalf("ExplainAnomaly: %v", err)
	}
	if e.Capability != "anomaly" {
		t.Fatalf("capability=%q want anomaly", e.Capability)
	}
	if !strings.Contains(e.Decision, "异常") {
		t.Fatalf("decision=%q want 异常", e.Decision)
	}
	if got := (160 - 100) / 10.0; math.Abs(got-6) > 1e-9 {
		t.Fatalf("z=%v want 6", got)
	}
	for _, want := range []string{"Z-Score", "标准差", "阈值"} {
		if !strings.Contains(strings.Join(e.Evidence, "|"), want) {
			t.Fatalf("evidence missing %q: %v", want, e.Evidence)
		}
	}
	if e.Confidence < 0.5 || e.Confidence > 1 {
		t.Fatalf("confidence out of range: %v", e.Confidence)
	}
}

func TestExplainAnomalyNormal(t *testing.T) {
	e, err := ExplainAnomaly(105, 100, 10, 3)
	if err != nil {
		t.Fatalf("ExplainAnomaly: %v", err)
	}
	if !strings.Contains(e.Decision, "正常") {
		t.Fatalf("decision=%q want 正常", e.Decision)
	}
	// 远离阈值（Z=0.5，阈值 3）→ 置信度应高于恰达阈值时的 0.5。
	if e.Confidence <= 0.5 {
		t.Fatalf("confidence=%v want >0.5 for clearly-normal", e.Confidence)
	}
}

func TestExplainAnomalyErrors(t *testing.T) {
	if _, err := ExplainAnomaly(1, 0, 0, 3); err != ErrExplainZeroStd {
		t.Fatalf("std=0: got %v want ErrExplainZeroStd", err)
	}
	if _, err := ExplainAnomaly(1, 0, -1, 3); err != ErrExplainZeroStd {
		t.Fatalf("std<0: got %v want ErrExplainZeroStd", err)
	}
	if _, err := ExplainAnomaly(1, 0, 1, 0); err != ErrExplainInvalidThreshold {
		t.Fatalf("threshold=0: got %v want ErrExplainInvalidThreshold", err)
	}
	if _, err := ExplainAnomaly(1, 0, 1, -3); err != ErrExplainInvalidThreshold {
		t.Fatalf("threshold<0: got %v want ErrExplainInvalidThreshold", err)
	}
}

func TestExplainPriority(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	records := []AlertHistoryRecord{
		{Timestamp: base, Severity: "critical", AlertCount: 40, ZScore: 4, ConcurrentAlerts: 15, RecentChanges: 5},
		{Timestamp: base.Add(24 * time.Hour), Severity: "critical", AlertCount: 30, ZScore: 3, ConcurrentAlerts: 10, RecentChanges: 3},
		{Timestamp: base.Add(48 * time.Hour), Severity: "warning", AlertCount: 20, ZScore: 2, ConcurrentAlerts: 5, RecentChanges: 1},
	}
	e, err := ExplainPriority(records)
	if err != nil {
		t.Fatalf("ExplainPriority: %v", err)
	}
	if e.Capability != "priority" {
		t.Fatalf("capability=%q want priority", e.Capability)
	}
	if e.Confidence <= 0 {
		t.Fatalf("confidence=%v want >0", e.Confidence)
	}
	// 特征重要性合计须为 1.0。
	var sum float64
	for _, ev := range e.Evidence {
		if !strings.HasPrefix(ev, "特征重要性 ") {
			continue
		}
		parts := strings.SplitN(ev, ": ", 2)
		if len(parts) != 2 {
			t.Fatalf("malformed importance evidence %q", ev)
		}
		var v float64
		if _, err := fmtSscanFloat(parts[1], &v); err != nil {
			t.Fatalf("parse importance %q: %v", ev, err)
		}
		sum += v
	}
	if math.Abs(sum-1) > 1e-9 {
		t.Fatalf("importance sum=%v want 1.0", sum)
	}
	// 严重度权重最高（0.35）且本组记录偏 critical，严重度重要性应居首。
	if !strings.Contains(strings.Join(e.Evidence, "|"), "特征重要性 严重度") {
		t.Fatalf("evidence missing severity importance: %v", e.Evidence)
	}
}

func TestExplainPriorityErrors(t *testing.T) {
	if _, err := ExplainPriority(nil); err != ErrExplainEmpty {
		t.Fatalf("empty: got %v want ErrExplainEmpty", err)
	}
	// 非法严重度经 PredictPriority 校验转发。
	bad := []AlertHistoryRecord{{Timestamp: time.Now(), Severity: "bogus", AlertCount: 1}}
	if _, err := ExplainPriority(bad); err == nil {
		t.Fatalf("bad severity: want error, got nil")
	}
}

func TestExplainCapacity(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	samples := []MetricSample{
		{Timestamp: base, Value: 10},
		{Timestamp: base.Add(24 * time.Hour), Value: 12},
		{Timestamp: base.Add(48 * time.Hour), Value: 14},
	}
	e, err := ExplainCapacity(samples, "cpu_usage", base.Add(96*time.Hour))
	if err != nil {
		t.Fatalf("ExplainCapacity: %v", err)
	}
	if e.Capability != "capacity" {
		t.Fatalf("capability=%q want capacity", e.Capability)
	}
	joined := strings.Join(e.Evidence, "|")
	for _, want := range []string{"历史趋势", "预测区间", "预测值"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("evidence missing %q: %v", want, e.Evidence)
		}
	}
	if e.Confidence < 0 || e.Confidence > 1 {
		t.Fatalf("confidence out of range: %v", e.Confidence)
	}
}

func TestExplainCapacityErrors(t *testing.T) {
	if _, err := ExplainCapacity(nil, "cpu_usage", time.Now()); err != ErrExplainEmpty {
		t.Fatalf("empty: got %v want ErrExplainEmpty", err)
	}
	// horizon 早于最后采样点 → 转发 ErrForecastHorizonInPast。
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	samples := []MetricSample{{Timestamp: base, Value: 1}}
	if _, err := ExplainCapacity(samples, "cpu_usage", base.Add(-time.Hour)); err == nil {
		t.Fatalf("horizon in past: want error, got nil")
	}
}

func TestExplainRootCause(t *testing.T) {
	g := NewCausalGraph()
	_ = g.AddEdge("a", "b", 1)
	_ = g.AddEdge("b", "c", 1)
	_ = g.AddEdge("a", "c", 5)
	cands, err := RankRootCauses(g, []string{"c"}, nil, 3)
	if err != nil {
		t.Fatalf("RankRootCauses: %v", err)
	}
	e, err := ExplainRootCause(cands)
	if err != nil {
		t.Fatalf("ExplainRootCause: %v", err)
	}
	if e.Capability != "rootcause" {
		t.Fatalf("capability=%q want rootcause", e.Capability)
	}
	joined := strings.Join(e.Evidence, "|")
	if !strings.Contains(joined, "证据链") {
		t.Fatalf("evidence missing 证据链: %v", e.Evidence)
	}
	if !strings.Contains(e.Decision, "根因候选") {
		t.Fatalf("decision=%q want 根因候选", e.Decision)
	}
	if e.Confidence < 0 || e.Confidence > 1 {
		t.Fatalf("confidence out of range: %v", e.Confidence)
	}
}

func TestExplainRootCauseEmpty(t *testing.T) {
	if _, err := ExplainRootCause(nil); err != ErrExplainEmpty {
		t.Fatalf("empty: got %v want ErrExplainEmpty", err)
	}
}

func TestExplainPlaybook(t *testing.T) {
	e, err := ExplainPlaybook(validPlaybook())
	if err != nil {
		t.Fatalf("ExplainPlaybook: %v", err)
	}
	if e.Capability != "playbook" {
		t.Fatalf("capability=%q want playbook", e.Capability)
	}
	joined := strings.Join(e.Evidence, "|")
	if !strings.Contains(joined, "DAG 执行序") {
		t.Fatalf("evidence missing DAG 执行序: %v", e.Evidence)
	}
	if !strings.Contains(joined, "节点 check") {
		t.Fatalf("evidence missing node check: %v", e.Evidence)
	}
	if e.Confidence != 1 {
		t.Fatalf("confidence=%v want 1.0 for valid deterministic DAG", e.Confidence)
	}
}

func TestExplainPlaybookErrors(t *testing.T) {
	if _, err := ExplainPlaybook(nil); err != ErrExplainEmpty {
		t.Fatalf("nil: got %v want ErrExplainEmpty", err)
	}
	if _, err := ExplainPlaybook(&Playbook{}); err != ErrExplainEmpty {
		t.Fatalf("empty: got %v want ErrExplainEmpty", err)
	}
	// 含环剧本 → 转发 ErrPlaybookCycle。
	cyclic := &Playbook{Steps: []PlaybookStep{
		{ID: "a", DependsOn: []string{"b"}, TimeoutSec: 10, Risk: RiskLow},
		{ID: "b", DependsOn: []string{"a"}, TimeoutSec: 10, Risk: RiskLow},
	}}
	if _, err := ExplainPlaybook(cyclic); err != ErrPlaybookCycle {
		t.Fatalf("cycle: got %v want ErrPlaybookCycle", err)
	}
}

func TestExplainLLM(t *testing.T) {
	e, err := ExplainLLM("分析日志并给出根因", "1. 提取错误码 2. 关联变更 3. 定位根因", 0.8)
	if err != nil {
		t.Fatalf("ExplainLLM: %v", err)
	}
	if e.Capability != "llm" {
		t.Fatalf("capability=%q want llm", e.Capability)
	}
	if e.Confidence != 0.8 {
		t.Fatalf("confidence=%v want 0.8", e.Confidence)
	}
	joined := strings.Join(e.Evidence, "|")
	if !strings.Contains(joined, "prompt") || !strings.Contains(joined, "思维链") {
		t.Fatalf("evidence missing prompt/思维链: %v", e.Evidence)
	}
}

func TestExplainLLMErrors(t *testing.T) {
	if _, err := ExplainLLM("", "链", 0.5); err != ErrExplainEmpty {
		t.Fatalf("empty prompt: got %v want ErrExplainEmpty", err)
	}
	if _, err := ExplainLLM("p", "链", 1.5); err != ErrExplainInvalidConfidence {
		t.Fatalf("conf>1: got %v want ErrExplainInvalidConfidence", err)
	}
	if _, err := ExplainLLM("p", "链", -0.1); err != ErrExplainInvalidConfidence {
		t.Fatalf("conf<0: got %v want ErrExplainInvalidConfidence", err)
	}
}

func TestEvaluateFairnessDisparity(t *testing.T) {
	groups := []GroupMetric{
		{Group: "device-a", Value: 0.9, Count: 100},
		{Group: "device-b", Value: 0.4, Count: 100},
	}
	r, err := EvaluateFairness("device", groups, 0.3)
	if err != nil {
		t.Fatalf("EvaluateFairness: %v", err)
	}
	if r.Dimension != "device" {
		t.Fatalf("dimension=%q want device", r.Dimension)
	}
	if math.Abs(r.MaxDiff-0.5) > 1e-9 {
		t.Fatalf("maxDiff=%v want 0.5", r.MaxDiff)
	}
	if math.Abs(r.Ratio-0.4/0.9) > 1e-9 {
		t.Fatalf("ratio=%v want %v", r.Ratio, 0.4/0.9)
	}
	if !r.Disparity {
		t.Fatalf("disparity=false want true (0.5 > 0.3)")
	}
	// 分组按 Group 字典序输出。
	if r.Groups[0].Group != "device-a" || r.Groups[1].Group != "device-b" {
		t.Fatalf("groups not sorted: %v", r.Groups)
	}
}

func TestEvaluateFairnessNoDisparity(t *testing.T) {
	groups := []GroupMetric{
		{Group: "tenant-x", Value: 0.8, Count: 50},
		{Group: "tenant-y", Value: 0.78, Count: 50},
	}
	r, err := EvaluateFairness("tenant", groups, 0.05)
	if err != nil {
		t.Fatalf("EvaluateFairness: %v", err)
	}
	if r.Disparity {
		t.Fatalf("disparity=true want false (0.02 <= 0.05)")
	}
	if math.Abs(r.MaxDiff-0.02) > 1e-9 {
		t.Fatalf("maxDiff=%v want 0.02", r.MaxDiff)
	}
}

func TestEvaluateFairnessAllZero(t *testing.T) {
	groups := []GroupMetric{
		{Group: "a", Value: 0, Count: 0},
		{Group: "b", Value: 0, Count: 0},
	}
	r, err := EvaluateFairness("alert", groups, 0.1)
	if err != nil {
		t.Fatalf("EvaluateFairness: %v", err)
	}
	if r.Ratio != 1 {
		t.Fatalf("ratio=%v want 1.0 for all-zero groups", r.Ratio)
	}
	if r.Disparity {
		t.Fatalf("disparity=true want false for all-zero groups")
	}
}

func TestEvaluateFairnessErrors(t *testing.T) {
	g := []GroupMetric{{Group: "a", Value: 0.5, Count: 1}, {Group: "b", Value: 0.5, Count: 1}}
	if _, err := EvaluateFairness("bogus", g, 0.1); err != ErrExplainInvalidDimension {
		t.Fatalf("bad dimension: got %v want ErrExplainInvalidDimension", err)
	}
	if _, err := EvaluateFairness("device", g[:1], 0.1); err != ErrExplainInsufficientGroups {
		t.Fatalf("one group: got %v want ErrExplainInsufficientGroups", err)
	}
	if _, err := EvaluateFairness("device", g, -0.1); err != ErrExplainInvalidTolerance {
		t.Fatalf("negative tolerance: got %v want ErrExplainInvalidTolerance", err)
	}
	badMetric := []GroupMetric{{Group: "a", Value: 1.5, Count: 1}, {Group: "b", Value: 0.5, Count: 1}}
	if _, err := EvaluateFairness("device", badMetric, 0.1); err != ErrExplainInvalidMetric {
		t.Fatalf("metric>1: got %v want ErrExplainInvalidMetric", err)
	}
	negMetric := []GroupMetric{{Group: "a", Value: -0.5, Count: 1}, {Group: "b", Value: 0.5, Count: 1}}
	if _, err := EvaluateFairness("device", negMetric, 0.1); err != ErrExplainInvalidMetric {
		t.Fatalf("metric<0: got %v want ErrExplainInvalidMetric", err)
	}
	nanMetric := []GroupMetric{{Group: "a", Value: math.NaN(), Count: 1}, {Group: "b", Value: 0.5, Count: 1}}
	if _, err := EvaluateFairness("device", nanMetric, 0.1); err != ErrExplainInvalidMetric {
		t.Fatalf("metric=NaN: got %v want ErrExplainInvalidMetric", err)
	}
	negCount := []GroupMetric{{Group: "a", Value: 0.5, Count: -1}, {Group: "b", Value: 0.5, Count: 1}}
	if _, err := EvaluateFairness("device", negCount, 0.1); err != ErrExplainNegativeCount {
		t.Fatalf("negative count: got %v want ErrExplainNegativeCount", err)
	}
}

// fmtSscanFloat 用 fmt.Sscanf 解析单个浮点数。
func fmtSscanFloat(s string, v *float64) (int, error) {
	return fmt.Sscanf(s, "%f", v)
}
