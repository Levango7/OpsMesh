package alertengine

import (
	"errors"
	"sort"
	"sync"
)

// batchScorerDefaultWindow 默认滚动窗口容量。
const batchScorerDefaultWindow = 256

// 多变量批量评分错误。
var (
	// ErrMultiNoMetrics 多变量记录至少需要一个指标。
	ErrMultiNoMetrics = errors.New("alertengine: multivariate record requires at least one metric")
	// ErrMultiMetricSetMismatch 多变量窗口的指标集合发生变更。
	ErrMultiMetricSetMismatch = errors.New("alertengine: multivariate metric set changed")
)

// BatchAnomalyScorer 批量异常评分器。
//
// 为什么有这个文件：LOF（DetectLOF）与 Isolation Forest
// （DetectIsolationForest）都是批量密度/隔离算法，无法适配
// anomaly.go 的单变量流式 detector 接口——流式「只评最新点」
// 在量化指标数据上必然误报（LOF 重复值 lrd 退化、IF 1-D 对
// 双值簇把任何非重复值快速隔离）。本评分器按批量语义对整段
// 滚动窗口重评，产出仅作候选异常建议，不改变告警触发行为。
//
// 两类窗口：
//   - 单变量窗口 windows：按 (metric, device) 维护标量序列，
//     供 ScoreLOF / ScoreIsolationForest 批量重评。
//   - 多变量窗口 multi：按 device 维护跨指标的特征向量序列，
//     供 ScoreMultiIsolationForest 做多维联合隔离（捕捉单指标
//     视角下正常、多指标联合视角下异常的样本）。
//
// 线程安全：windows/multi 经 mu 保护。
type BatchAnomalyScorer struct {
	mu      sync.Mutex
	windows map[string][]float64    // key = metric + "\x00" + device
	multi   map[string]*multiWindow // key = device
	maxSize int
}

// multiWindow 多变量滚动窗口：metrics 为规范化后的特征序
// （按指标名升序），rows 中每个向量与 metrics 一一对齐。
type multiWindow struct {
	metrics []string
	rows    [][]float64
	maxSize int
}

// NewBatchAnomalyScorer 构造批量评分器。
//
// maxSize 为每个窗口的容量，<=0 时默认 256。
func NewBatchAnomalyScorer(maxSize int) *BatchAnomalyScorer {
	if maxSize <= 0 {
		maxSize = batchScorerDefaultWindow
	}
	return &BatchAnomalyScorer{
		windows: make(map[string][]float64),
		multi:   make(map[string]*multiWindow),
		maxSize: maxSize,
	}
}

// batchKey 组合 (metric, device) 为窗口键。
func batchKey(metric, device string) string {
	return metric + "\x00" + device
}

// Record 追加一个采样点到对应 (metric, device) 窗口。
//
// 窗口超 maxSize 时淘汰最旧数据（FIFO）。
func (s *BatchAnomalyScorer) Record(metric, device string, value float64) {
	key := batchKey(metric, device)
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[key]
	if len(w) >= s.maxSize {
		w = w[1:]
	}
	s.windows[key] = append(w, value)
}

// Window 返回指定 (metric, device) 窗口的副本。
// 不存在时返回空切片。
func (s *BatchAnomalyScorer) Window(metric, device string) []float64 {
	key := batchKey(metric, device)
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[key]
	out := make([]float64, len(w))
	copy(out, w)
	return out
}

// Reset 清空指定 (metric, device) 窗口。
func (s *BatchAnomalyScorer) Reset(metric, device string) {
	key := batchKey(metric, device)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.windows, key)
}

// ScoreLOF 对窗口整体跑 DetectLOF，返回与窗口等长的逐点结果。
//
// 窗口不足 k+1 个点时返回 (nil, nil)——样本不足以构成 k 近邻，
// 无法评分。调用方应据此跳过而非视为错误。
func (s *BatchAnomalyScorer) ScoreLOF(metric, device string, k int, threshold float64) ([]LOFResult, error) {
	w := s.Window(metric, device)
	if len(w) < k+1 {
		return nil, nil
	}
	return DetectLOF(w, k, threshold)
}

// ScoreIsolationForest 对窗口整体跑 DetectIsolationForest
// （每个采样点视为 1 维样本），返回与窗口等长的逐点结果。
//
// 空窗口返回 (nil, nil)。nTrees/sampleSize 语义同
// DetectIsolationForest（sampleSize<=0 时由核自动取
// min(256, n)）。
func (s *BatchAnomalyScorer) ScoreIsolationForest(metric, device string, nTrees, sampleSize int, threshold float64) ([]IFResult, error) {
	w := s.Window(metric, device)
	if len(w) == 0 {
		return nil, nil
	}
	samples := make([][]float64, len(w))
	for i, v := range w {
		samples[i] = []float64{v}
	}
	return DetectIsolationForest(samples, nTrees, sampleSize, threshold)
}

// ============================================================================
// 多变量批量评分
// ============================================================================

// RecordMulti 追加一个多变量采样点到 device 的多变量窗口。
//
// values 为该 device 本 tick 的指标→值映射。第一次调用确立
// 规范特征序（按指标名升序），后续调用的指标集合必须与
// 规范集合完全一致（集合相等，顺序无关），否则返回
// ErrMultiMetricSetMismatch。空 values 返回 ErrMultiNoMetrics。
//
// 窗口超 maxSize 时淘汰最旧向量（FIFO）。
func (s *BatchAnomalyScorer) RecordMulti(device string, values map[string]float64) error {
	if len(values) == 0 {
		return ErrMultiNoMetrics
	}
	metrics := make([]string, 0, len(values))
	for k := range values {
		metrics = append(metrics, k)
	}
	sort.Strings(metrics)

	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.multi[device]
	if w == nil {
		w = &multiWindow{metrics: metrics, maxSize: s.maxSize}
		s.multi[device] = w
	} else if !equalStrings(w.metrics, metrics) {
		return ErrMultiMetricSetMismatch
	}
	row := make([]float64, len(metrics))
	for i, m := range metrics {
		row[i] = values[m]
	}
	if len(w.rows) >= w.maxSize {
		w.rows = w.rows[1:]
	}
	w.rows = append(w.rows, row)
	return nil
}

// MultiWindow 返回 device 的多变量窗口（规范特征序 + 逐行向量副本）。
// 不存在时返回 (nil, nil)。
func (s *BatchAnomalyScorer) MultiWindow(device string) ([]string, [][]float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.multi[device]
	if w == nil {
		return nil, nil
	}
	metrics := append([]string(nil), w.metrics...)
	rows := make([][]float64, len(w.rows))
	for i, r := range w.rows {
		cp := make([]float64, len(r))
		copy(cp, r)
		rows[i] = cp
	}
	return metrics, rows
}

// ResetMulti 清空 device 的多变量窗口。
func (s *BatchAnomalyScorer) ResetMulti(device string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.multi, device)
}

// ScoreMultiIsolationForest 对 device 的多变量窗口整体跑
// DetectIsolationForest，返回与窗口等长的逐点结果。
//
// 空窗口返回 (nil, nil)。nTrees/sampleSize/threshold 语义同
// DetectIsolationForest。
func (s *BatchAnomalyScorer) ScoreMultiIsolationForest(device string, nTrees, sampleSize int, threshold float64) ([]IFResult, error) {
	_, rows := s.MultiWindow(device)
	if len(rows) == 0 {
		return nil, nil
	}
	return DetectIsolationForest(rows, nTrees, sampleSize, threshold)
}

// equalStrings 比较两个已排序字符串切片是否逐元素相等。
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
