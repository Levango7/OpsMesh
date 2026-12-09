package alertengine

import (
	"errors"
	"math"
	"sort"
)

// LOF 检测器（局部离群因子）。
//
// 为什么有这个文件：anomaly.go 的 BaselineDetector（Z-Score）与
// EWMADetector 都是基于"点与全局/滑动基线的偏差"判异常，对
// "局部密度中的离群点"不敏感——一个点在全局看正常，但落在
// 稀疏区域里就是异常。LOF 通过比较每个点与其 k 近邻的局部
// 可达密度来捕捉这种局部离群。
//
// 纯函数实现，无 I/O、无全局状态、无外部依赖。

// ErrLOFNoSamples 输入序列为空。
var ErrLOFNoSamples = errors.New("alertengine: LOF requires at least one sample")

// ErrLOFInvalidK k 近邻数必须为正。
var ErrLOFInvalidK = errors.New("alertengine: LOF k must be positive")

// ErrLOFTooFewSamples 样本数不足以构成 k 近邻（需要至少 k+1 个点，
// 否则每个点的近邻都包含自身，密度比较失去意义）。
var ErrLOFTooFewSamples = errors.New("alertengine: LOF requires at least k+1 samples")

// LOFResult 单个采样点的 LOF 判定结果。
type LOFResult struct {
	// Index 采样点在输入序列中的下标。
	Index int
	// Value 采样值。
	Value float64
	// Score 局部离群因子。约等于 1 表示与邻域密度相当；
	// 显著大于 1 表示邻域比它稠密，即该点为离群点。
	Score float64
	// IsAnomaly 是否判为异常（Score > threshold）。
	IsAnomaly bool
}

// DetectLOF 对一维采样序列做 LOF 异常检测。
//
// k 为近邻数，threshold 为异常阈值（通常 1.5~2.0）。返回值与输入
// 等长，顺序与输入一致。
//
// 行为约定：
//   - 空序列 → ErrLOFNoSamples；
//   - k <= 0 → ErrLOFInvalidK；
//   - len(values) < k+1 → ErrLOFTooFewSamples；
//   - 相同输入恒定得到相同输出。
func DetectLOF(values []float64, k int, threshold float64) ([]LOFResult, error) {
	if len(values) == 0 {
		return nil, ErrLOFNoSamples
	}
	if k <= 0 {
		return nil, ErrLOFInvalidK
	}
	if len(values) < k+1 {
		return nil, ErrLOFTooFewSamples
	}

	n := len(values)

	// 预计算每个点到其他点的距离排序，得到 k 近邻距离与 k-distance。
	// dist[i] 是点 i 到其余点的升序距离列表。
	dist := make([][]float64, n)
	for i := 0; i < n; i++ {
		d := make([]float64, 0, n-1)
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			d = append(d, math.Abs(values[i]-values[j]))
		}
		sort.Float64s(d)
		dist[i] = d
	}

	// kDistance[i] = 点 i 的第 k 近邻距离（dist[i] 已升序，下标 k-1）。
	kDistance := make([]float64, n)
	for i := 0; i < n; i++ {
		kDistance[i] = dist[i][k-1]
	}

	// reachDist(i, o) = max(kDistance[o], |values[i]-values[o]|)。
	reachDist := func(i, o int) float64 {
		d := math.Abs(values[i] - values[o])
		if kDistance[o] > d {
			return kDistance[o]
		}
		return d
	}

	// 局部可达密度 lrd[i] = 1 / (avg reachDist(o, i) for o in kNN(i))。
	// kNN(i) 取 dist[i] 最小的 k 个点（升序前 k 个对应的原始下标）。
	lrd := make([]float64, n)
	for i := 0; i < n; i++ {
		neighbors := knnIndices(values, i, k)
		var sum float64
		for _, o := range neighbors {
			sum += reachDist(o, i)
		}
		avg := sum / float64(k)
		if avg == 0 {
			// 所有邻点与 i 重合：密度无穷大，用最大有限值兜底，
			// 避免除零；此时 LOF 比较失去意义，记为 1（正常）。
			lrd[i] = math.MaxFloat64
			continue
		}
		lrd[i] = 1 / avg
	}

	results := make([]LOFResult, n)
	for i := 0; i < n; i++ {
		neighbors := knnIndices(values, i, k)
		var sum float64
		for _, o := range neighbors {
			if lrd[i] == 0 {
				sum += math.MaxFloat64
				continue
			}
			sum += lrd[o] / lrd[i]
		}
		score := sum / float64(k)
		results[i] = LOFResult{
			Index:     i,
			Value:     values[i],
			Score:     score,
			IsAnomaly: score > threshold,
		}
	}
	return results, nil
}

// knnIndices 返回点 i 的 k 个最近邻的原始下标（按距离升序；距离
// 相同时按下标升序，保证确定性）。
func knnIndices(values []float64, i, k int) []int {
	n := len(values)
	idx := make([]int, 0, n-1)
	for j := 0; j < n; j++ {
		if j == i {
			continue
		}
		idx = append(idx, j)
	}
	sort.SliceStable(idx, func(a, b int) bool {
		da := math.Abs(values[i] - values[idx[a]])
		db := math.Abs(values[i] - values[idx[b]])
		if da != db {
			return da < db
		}
		return idx[a] < idx[b]
	})
	if k < len(idx) {
		idx = idx[:k]
	}
	return idx
}
