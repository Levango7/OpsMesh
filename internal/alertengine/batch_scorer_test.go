package alertengine

import (
	"errors"
	"testing"
)

// ============================================================================
// BatchAnomalyScorer 单元测试
// ============================================================================

// TestBatchScorer_RecordWindowFIFO 窗口 FIFO 淘汰。
func TestBatchScorer_RecordWindowFIFO(t *testing.T) {
	s := NewBatchAnomalyScorer(5)
	for i := 1; i <= 10; i++ {
		s.Record("cpu_usage", "dev-1", float64(i))
	}
	w := s.Window("cpu_usage", "dev-1")
	if len(w) != 5 {
		t.Fatalf("len(window) = %d, want 5", len(w))
	}
	want := []float64{6, 7, 8, 9, 10}
	for i, v := range want {
		if w[i] != v {
			t.Errorf("window[%d] = %v, want %v", i, w[i], v)
		}
	}
}

// TestBatchScorer_DefaultWindow 默认窗口容量。
func TestBatchScorer_DefaultWindow(t *testing.T) {
	s := NewBatchAnomalyScorer(0)
	if s.maxSize != batchScorerDefaultWindow {
		t.Errorf("maxSize = %d, want %d", s.maxSize, batchScorerDefaultWindow)
	}
}

// TestBatchScorer_WindowIsolationPerKey 不同 (metric,device) 窗口隔离。
func TestBatchScorer_WindowIsolationPerKey(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	s.Record("cpu_usage", "dev-1", 1)
	s.Record("cpu_usage", "dev-2", 2)
	s.Record("mem_usage", "dev-1", 3)
	if w := s.Window("cpu_usage", "dev-1"); len(w) != 1 || w[0] != 1 {
		t.Errorf("cpu/dev-1 window = %v, want [1]", w)
	}
	if w := s.Window("cpu_usage", "dev-2"); len(w) != 1 || w[0] != 2 {
		t.Errorf("cpu/dev-2 window = %v, want [2]", w)
	}
	if w := s.Window("mem_usage", "dev-1"); len(w) != 1 || w[0] != 3 {
		t.Errorf("mem/dev-1 window = %v, want [3]", w)
	}
}

// TestBatchScorer_WindowCopy 返回副本，外部修改不影响内部。
func TestBatchScorer_WindowCopy(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	s.Record("cpu_usage", "dev-1", 1)
	s.Record("cpu_usage", "dev-1", 2)
	w := s.Window("cpu_usage", "dev-1")
	w[0] = 999
	if got := s.Window("cpu_usage", "dev-1"); got[0] != 1 {
		t.Errorf("修改返回副本后内部 window[0] = %v, want 1（应隔离）", got[0])
	}
}

// TestBatchScorer_Reset 清空窗口。
func TestBatchScorer_Reset(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	s.Record("cpu_usage", "dev-1", 1)
	s.Reset("cpu_usage", "dev-1")
	if w := s.Window("cpu_usage", "dev-1"); len(w) != 0 {
		t.Errorf("Reset 后 window = %v, want 空", w)
	}
}

// TestBatchScorer_ScoreLOF LOF 批量评分：孤立离群点被判异常。
func TestBatchScorer_ScoreLOF(t *testing.T) {
	s := NewBatchAnomalyScorer(32)
	// 20 个稳定基线 + 1 个孤立离群点
	for i := 0; i < 20; i++ {
		v := 50.0
		if i%2 == 1 {
			v = 50.5
		}
		s.Record("cpu_usage", "dev-1", v)
	}
	s.Record("cpu_usage", "dev-1", 200)

	results, err := s.ScoreLOF("cpu_usage", "dev-1", 3, 1.5)
	if err != nil {
		t.Fatalf("ScoreLOF err: %v", err)
	}
	if len(results) != 21 {
		t.Fatalf("len(results) = %d, want 21", len(results))
	}
	outlier := results[len(results)-1]
	if !outlier.IsAnomaly {
		t.Errorf("离群点 200 IsAnomaly = false, want true")
	}
	if outlier.Score <= 1.5 {
		t.Errorf("离群点 Score = %v, want > 1.5", outlier.Score)
	}
	// 基线点不应被判异常
	for i := 0; i < 20; i++ {
		if results[i].IsAnomaly {
			t.Errorf("基线点[%d] (value=%v) IsAnomaly = true, want false", i, results[i].Value)
		}
	}
}

// TestBatchScorer_ScoreLOFInsufficient 窗口不足 k+1 返回 (nil,nil)。
func TestBatchScorer_ScoreLOFInsufficient(t *testing.T) {
	s := NewBatchAnomalyScorer(32)
	s.Record("cpu_usage", "dev-1", 1)
	s.Record("cpu_usage", "dev-1", 2)
	results, err := s.ScoreLOF("cpu_usage", "dev-1", 5, 1.5) // 需 6 点，仅 2
	if err != nil {
		t.Fatalf("ScoreLOF err = %v, want nil", err)
	}
	if results != nil {
		t.Errorf("results = %v, want nil", results)
	}
}

// TestBatchScorer_ScoreLOFInvalidK k 非法返回错误。
func TestBatchScorer_ScoreLOFInvalidK(t *testing.T) {
	s := NewBatchAnomalyScorer(32)
	for i := 0; i < 10; i++ {
		s.Record("cpu_usage", "dev-1", float64(i))
	}
	if _, err := s.ScoreLOF("cpu_usage", "dev-1", 0, 1.5); !errors.Is(err, ErrLOFInvalidK) {
		t.Errorf("ScoreLOF k=0 err = %v, want ErrLOFInvalidK", err)
	}
}

// TestBatchScorer_ScoreIsolationForest IF 批量评分：孤立离群点被判异常。
func TestBatchScorer_ScoreIsolationForest(t *testing.T) {
	s := NewBatchAnomalyScorer(32)
	for i := 0; i < 20; i++ {
		v := 50.0
		if i%2 == 1 {
			v = 50.5
		}
		s.Record("cpu_usage", "dev-1", v)
	}
	s.Record("cpu_usage", "dev-1", 200)

	results, err := s.ScoreIsolationForest("cpu_usage", "dev-1", 50, 0, 0.6)
	if err != nil {
		t.Fatalf("ScoreIsolationForest err: %v", err)
	}
	if len(results) != 21 {
		t.Fatalf("len(results) = %d, want 21", len(results))
	}
	outlier := results[len(results)-1]
	if !outlier.IsAnomaly {
		t.Errorf("离群点 200 IsAnomaly = false, want true")
	}
	if outlier.Score <= 0.6 {
		t.Errorf("离群点 Score = %v, want > 0.6", outlier.Score)
	}
	// 基线点不应被判异常
	for i := 0; i < 20; i++ {
		if results[i].IsAnomaly {
			t.Errorf("基线点[%d] IsAnomaly = true, want false", i)
		}
	}
}

// TestBatchScorer_ScoreIsolationForestEmpty 空窗口返回 (nil,nil)。
func TestBatchScorer_ScoreIsolationForestEmpty(t *testing.T) {
	s := NewBatchAnomalyScorer(32)
	results, err := s.ScoreIsolationForest("cpu_usage", "dev-1", 50, 0, 0.6)
	if err != nil {
		t.Fatalf("ScoreIsolationForest err = %v, want nil", err)
	}
	if results != nil {
		t.Errorf("results = %v, want nil", results)
	}
}

// TestBatchScorer_ScoreIsolationForestInvalidTrees nTrees 非法返回错误。
func TestBatchScorer_ScoreIsolationForestInvalidTrees(t *testing.T) {
	s := NewBatchAnomalyScorer(32)
	for i := 0; i < 10; i++ {
		s.Record("cpu_usage", "dev-1", float64(i))
	}
	if _, err := s.ScoreIsolationForest("cpu_usage", "dev-1", 0, 0, 0.6); !errors.Is(err, ErrIFInvalidTrees) {
		t.Errorf("ScoreIsolationForest nTrees=0 err = %v, want ErrIFInvalidTrees", err)
	}
}

// ============================================================================
// AnomalyEngine.BatchScorer 集成
// ============================================================================

// TestAnomalyEngine_BatchScorerLazyInit 惰性构造且稳定。
func TestAnomalyEngine_BatchScorerLazyInit(t *testing.T) {
	e := NewAnomalyEngine()
	sc := e.BatchScorer()
	if sc == nil {
		t.Fatalf("BatchScorer() = nil, want non-nil")
	}
	if sc2 := e.BatchScorer(); sc2 != sc {
		t.Errorf("BatchScorer() 多次调用应返回同一实例")
	}
}

// TestAnomalyEngine_BatchScorerDoesNotAffectEvaluate 评分器不改变告警行为。
func TestAnomalyEngine_BatchScorerDoesNotAffectEvaluate(t *testing.T) {
	e := NewAnomalyEngine()
	e.AddRule(&AnomalyRule{
		ID:         "rule-cpu-baseline",
		MetricName: "cpu_usage",
		Detector:   "baseline",
		WindowSize: 20,
		Threshold:  3.0,
		Severity:   "critical",
		TenantID:   "default",
	})
	// 仅通过 BatchScorer 记录（不经 Evaluate），基线检测器不应有任何状态
	sc := e.BatchScorer()
	for i := 0; i < 20; i++ {
		sc.Record("cpu_usage", "dev-1", 50)
	}
	// Evaluate 时 baseline 检测器无历史，200 的 Z-Score 无法计算（stdDev=0）→ 不触发
	if alert := e.Evaluate("cpu_usage", "dev-1", 200); alert != nil {
		t.Errorf("BatchScorer.Record 不应影响 Evaluate 告警行为：alert = %v, want nil", alert)
	}
	// 灌入基线后再经 Evaluate 评估，应正常触发
	for i := 0; i < 20; i++ {
		v := 50.0
		if i%2 == 1 {
			v = 50.5
		}
		e.Evaluate("cpu_usage", "dev-1", v)
	}
	if alert := e.Evaluate("cpu_usage", "dev-1", 200); alert == nil {
		t.Errorf("基线灌入后 Evaluate 应触发异常")
	}
}

// ============================================================================
// BatchAnomalyScorer 多变量批量评分
// ============================================================================

// TestBatchScorer_RecordMultiWindowFIFO 多变量窗口 FIFO 淘汰。
func TestBatchScorer_RecordMultiWindowFIFO(t *testing.T) {
	s := NewBatchAnomalyScorer(5)
	for i := 1; i <= 10; i++ {
		if err := s.RecordMulti("dev-1", map[string]float64{"cpu_usage": float64(i), "mem_usage": float64(i * 2)}); err != nil {
			t.Fatalf("RecordMulti err: %v", err)
		}
	}
	metrics, rows := s.MultiWindow("dev-1")
	if len(metrics) != 2 || metrics[0] != "cpu_usage" || metrics[1] != "mem_usage" {
		t.Fatalf("metrics = %v, want [cpu_usage mem_usage]", metrics)
	}
	if len(rows) != 5 {
		t.Fatalf("len(rows) = %d, want 5", len(rows))
	}
	want := [][]float64{{6, 12}, {7, 14}, {8, 16}, {9, 18}, {10, 20}}
	for i, r := range want {
		if rows[i][0] != r[0] || rows[i][1] != r[1] {
			t.Errorf("rows[%d] = %v, want %v", i, rows[i], r)
		}
	}
}

// TestBatchScorer_RecordMultiCanonicalOrder 特征序按指标名升序规范化，与传入 map 顺序无关。
func TestBatchScorer_RecordMultiCanonicalOrder(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	// 故意以乱序 map 传入（Go map 遍历顺序不定，但排序后应一致）。
	if err := s.RecordMulti("dev-1", map[string]float64{"mem_usage": 3, "cpu_usage": 1, "disk_io": 2}); err != nil {
		t.Fatalf("RecordMulti err: %v", err)
	}
	metrics, rows := s.MultiWindow("dev-1")
	wantMetrics := []string{"cpu_usage", "disk_io", "mem_usage"}
	if len(metrics) != len(wantMetrics) {
		t.Fatalf("metrics = %v, want %v", metrics, wantMetrics)
	}
	for i := range wantMetrics {
		if metrics[i] != wantMetrics[i] {
			t.Fatalf("metrics = %v, want %v", metrics, wantMetrics)
		}
	}
	wantRow := []float64{1, 2, 3}
	for i, v := range wantRow {
		if rows[0][i] != v {
			t.Errorf("rows[0][%d] = %v, want %v", i, rows[0][i], v)
		}
	}
}

// TestBatchScorer_RecordMultiMetricSetMismatch 指标集合变更报错。
func TestBatchScorer_RecordMultiMetricSetMismatch(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	if err := s.RecordMulti("dev-1", map[string]float64{"cpu_usage": 1, "mem_usage": 2}); err != nil {
		t.Fatalf("RecordMulti err: %v", err)
	}
	if err := s.RecordMulti("dev-1", map[string]float64{"cpu_usage": 1, "disk_io": 2}); err != ErrMultiMetricSetMismatch {
		t.Errorf("集合变更 err = %v, want ErrMultiMetricSetMismatch", err)
	}
}

// TestBatchScorer_RecordMultiNoMetrics 空指标集报错。
func TestBatchScorer_RecordMultiNoMetrics(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	if err := s.RecordMulti("dev-1", map[string]float64{}); err != ErrMultiNoMetrics {
		t.Errorf("空指标集 err = %v, want ErrMultiNoMetrics", err)
	}
}

// TestBatchScorer_MultiWindowCopy 返回副本，外部修改不影响内部。
func TestBatchScorer_MultiWindowCopy(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	if err := s.RecordMulti("dev-1", map[string]float64{"cpu_usage": 1, "mem_usage": 2}); err != nil {
		t.Fatalf("RecordMulti err: %v", err)
	}
	_, rows := s.MultiWindow("dev-1")
	rows[0][0] = 999
	if _, got := s.MultiWindow("dev-1"); got[0][0] != 1 {
		t.Errorf("修改返回副本后 rows[0][0] = %v, want 1（应隔离）", got[0][0])
	}
}

// TestBatchScorer_MultiWindowIsolationPerDevice 不同 device 多变量窗口隔离。
func TestBatchScorer_MultiWindowIsolationPerDevice(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	if err := s.RecordMulti("dev-1", map[string]float64{"cpu_usage": 1, "mem_usage": 2}); err != nil {
		t.Fatalf("RecordMulti dev-1 err: %v", err)
	}
	if err := s.RecordMulti("dev-2", map[string]float64{"cpu_usage": 3, "mem_usage": 4}); err != nil {
		t.Fatalf("RecordMulti dev-2 err: %v", err)
	}
	_, r1 := s.MultiWindow("dev-1")
	_, r2 := s.MultiWindow("dev-2")
	if len(r1) != 1 || r1[0][0] != 1 || r1[0][1] != 2 {
		t.Errorf("dev-1 rows = %v, want [[1 2]]", r1)
	}
	if len(r2) != 1 || r2[0][0] != 3 || r2[0][1] != 4 {
		t.Errorf("dev-2 rows = %v, want [[3 4]]", r2)
	}
}

// TestBatchScorer_ResetMulti 清空多变量窗口。
func TestBatchScorer_ResetMulti(t *testing.T) {
	s := NewBatchAnomalyScorer(10)
	if err := s.RecordMulti("dev-1", map[string]float64{"cpu_usage": 1, "mem_usage": 2}); err != nil {
		t.Fatalf("RecordMulti err: %v", err)
	}
	s.ResetMulti("dev-1")
	if _, rows := s.MultiWindow("dev-1"); rows != nil {
		t.Errorf("ResetMulti 后 rows = %v, want nil", rows)
	}
}

// TestBatchScorer_ScoreMultiIsolationForest 多变量 IF 评分：联合离群点被判异常。
func TestBatchScorer_ScoreMultiIsolationForest(t *testing.T) {
	s := NewBatchAnomalyScorer(32)
	// 20 个二维稳定基线 + 1 个联合离群点
	for i := 0; i < 20; i++ {
		cpu := 50.0
		mem := 30.0
		if i%2 == 1 {
			cpu = 50.5
			mem = 30.5
		}
		if err := s.RecordMulti("dev-1", map[string]float64{"cpu_usage": cpu, "mem_usage": mem}); err != nil {
			t.Fatalf("RecordMulti err: %v", err)
		}
	}
	if err := s.RecordMulti("dev-1", map[string]float64{"cpu_usage": 500, "mem_usage": 500}); err != nil {
		t.Fatalf("RecordMulti outlier err: %v", err)
	}

	results, err := s.ScoreMultiIsolationForest("dev-1", 50, 0, 0.6)
	if err != nil {
		t.Fatalf("ScoreMultiIsolationForest err: %v", err)
	}
	if len(results) != 21 {
		t.Fatalf("len(results) = %d, want 21", len(results))
	}
	outlier := results[len(results)-1]
	if !outlier.IsAnomaly {
		t.Errorf("联合离群点 IsAnomaly = false, want true")
	}
	if outlier.Score <= 0.6 {
		t.Errorf("联合离群点 Score = %v, want > 0.6", outlier.Score)
	}
	for i := 0; i < 20; i++ {
		if results[i].IsAnomaly {
			t.Errorf("基线点[%d] IsAnomaly = true, want false", i)
		}
	}
}

// TestBatchScorer_ScoreMultiIsolationForestEmpty 空多变量窗口返回 (nil,nil)。
func TestBatchScorer_ScoreMultiIsolationForestEmpty(t *testing.T) {
	s := NewBatchAnomalyScorer(32)
	results, err := s.ScoreMultiIsolationForest("dev-1", 50, 0, 0.6)
	if err != nil {
		t.Fatalf("ScoreMultiIsolationForest err = %v, want nil", err)
	}
	if results != nil {
		t.Errorf("results = %v, want nil", results)
	}
}

// TestAnomalyEngine_BatchScorerMultiDoesNotAffectEvaluate 多变量评分器不改变告警行为。
func TestAnomalyEngine_BatchScorerMultiDoesNotAffectEvaluate(t *testing.T) {
	e := NewAnomalyEngine()
	e.AddRule(&AnomalyRule{
		ID:         "rule-cpu-baseline",
		MetricName: "cpu_usage",
		Detector:   "baseline",
		WindowSize: 20,
		Threshold:  3.0,
		Severity:   "critical",
		TenantID:   "default",
	})
	// 仅通过多变量评分器记录（不经 Evaluate），基线检测器不应有任何状态
	sc := e.BatchScorer()
	for i := 0; i < 20; i++ {
		if err := sc.RecordMulti("dev-1", map[string]float64{"cpu_usage": 50, "mem_usage": 30}); err != nil {
			t.Fatalf("RecordMulti err: %v", err)
		}
	}
	// Evaluate 时 baseline 检测器无历史，200 的 Z-Score 无法计算（stdDev=0）→ 不触发
	if alert := e.Evaluate("cpu_usage", "dev-1", 200); alert != nil {
		t.Errorf("RecordMulti 不应影响 Evaluate 告警行为：alert = %v, want nil", alert)
	}
	// 灌入基线后再经 Evaluate 评估，应正常触发
	for i := 0; i < 20; i++ {
		v := 50.0
		if i%2 == 1 {
			v = 50.5
		}
		e.Evaluate("cpu_usage", "dev-1", v)
	}
	if alert := e.Evaluate("cpu_usage", "dev-1", 200); alert == nil {
		t.Errorf("基线灌入后 Evaluate 应触发异常")
	}
}
