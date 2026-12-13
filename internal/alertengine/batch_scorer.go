package alertengine

import (
	"sync"
)

// batchScorerDefaultWindow 默认滚动窗口容量。
const batchScorerDefaultWindow = 256

// BatchAnomalyScorer 批量异常评分器。
//
// 为什么有这个文件：LOF（DetectLOF）与 Isolation Forest
// （DetectIsolationForest）都是批量密度/隔离算法，无法适配
// anomaly.go 的单变量流式 detector 接口——流式「只评最新点」
// 在量化指标数据上必然误报（LOF 重复值 lrd 退化、IF 1-D 对
// 双值簇把任何非重复值快速隔离）。本评分器按批量语义对整段
// 滚动窗口重评，产出仅作候选异常建议，不改变告警触发行为。
//
// 线程安全：windows 经 mu 保护。
type BatchAnomalyScorer struct {
	mu      sync.Mutex
	windows map[string][]float64 // key = metric + "\x00" + device
	maxSize int
}

// NewBatchAnomalyScorer 构造批量评分器。
//
// maxSize 为每个 (metric, device) 滚动窗口的容量，<=0 时
// 默认 256。
func NewBatchAnomalyScorer(maxSize int) *BatchAnomalyScorer {
	if maxSize <= 0 {
		maxSize = batchScorerDefaultWindow
	}
	return &BatchAnomalyScorer{
		windows: make(map[string][]float64),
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
