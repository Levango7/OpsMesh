package aiops

// series_features.go 实现 AI-12 数据管道特征工程（Phase 3 规划项）
// 的纯函数算法核。
//
// 背景：docs/ai-design.md §数据预处理定义了四步：数据清洗
// （IQR + 3σ）、归一化（Min-Max / Z-Score）、特征工程
// （STL 分解 / 滑动统计）、特征选择。本文件提供前两步与
// 滑动统计、趋势、周期估计的确定性纯函数实现；STL 分解
// （季节性分解）与特征选择（PCA）属更大工程，不在本次纯核
// 范围内。controlplane/store/时序库接线属于后续工作，本文件
// 不触碰。
//
// 算法：
//   - 滚动统计：固定窗口在序列上滑动，每窗输出均值/标准差/
//     最小/最大值（窗口不足时跳过）；
//   - 趋势斜率：最小二乘线性回归 y = a + b*x 的 b；
//   - 归一化：Z-Score（(x-μ)/σ）与 Min-Max（(x-min)/(max-min)）；
//   - 清洗：IQR 法剔除 [Q1-k*IQR, Q3+k*IQR] 之外的点（k 默认
//     1.5），3σ 法剔除 μ±k*σ 之外的点（k 默认 3）；
//   - 周期估计：自相关函数首个显著峰值对应的滞后。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入恒定输出。

import (
	"errors"
	"math"
	"sort"
)

// 时序特征错误。
var (
	// ErrSeriesEmpty 序列为空。
	ErrSeriesEmpty = errors.New("aiops: series must contain at least one sample")
	// ErrSeriesWindowInvalid 窗口大小非法（<=0 或大于序列长度）。
	ErrSeriesWindowInvalid = errors.New("aiops: rolling window must be positive and no larger than the series")
	// ErrSeriesTooShort 序列点数不足以完成计算（至少 2 点）。
	ErrSeriesTooShort = errors.New("aiops: series must contain at least two samples")
	// ErrSeriesZeroVariance 序列方差为零，无法做 Z-Score 归一化。
	ErrSeriesZeroVariance = errors.New("aiops: series has zero variance; cannot z-score normalize")
	// ErrSeriesZeroRange 序列极差为零，无法做 Min-Max 归一化。
	ErrSeriesZeroRange = errors.New("aiops: series has zero range; cannot min-max normalize")
	// ErrSeriesNoPeriod 序列过短或无显著周期，无法估计周期。
	ErrSeriesNoPeriod = errors.New("aiops: no significant seasonality period detected")
)

// RollingWindow 是单个滚动窗口的统计量。
type RollingWindow struct {
	// Start 窗口起始下标（含）。
	Start int
	// End 窗口结束下标（含）。
	End int
	// Mean 窗口均值。
	Mean float64
	// Std 窗口标准差（总体标准差，除以 n）。
	Std float64
	// Min 窗口最小值。
	Min float64
	// Max 窗口最大值。
	Max float64
}

// RollingStats 返回序列上固定窗口的滚动统计量。每窗输出
// 均值/标准差/最小/最大值；窗口不足 window 的前缀被跳过
// （首个窗口覆盖下标 [0, window-1]）。
func RollingStats(samples []float64, window int) ([]RollingWindow, error) {
	if len(samples) == 0 {
		return nil, ErrSeriesEmpty
	}
	if window <= 0 || window > len(samples) {
		return nil, ErrSeriesWindowInvalid
	}
	out := make([]RollingWindow, 0, len(samples)-window+1)
	for start := 0; start+window <= len(samples); start++ {
		w := samples[start : start+window]
		mean, std, min, max := summarize(w)
		out = append(out, RollingWindow{
			Start: start,
			End:   start + window - 1,
			Mean:  mean,
			Std:   std,
			Min:   min,
			Max:   max,
		})
	}
	return out, nil
}

// summarize 计算切片的均值/总体标准差/最小/最大值。
func summarize(w []float64) (mean, std, min, max float64) {
	n := float64(len(w))
	sum := 0.0
	min, max = w[0], w[0]
	for _, v := range w {
		sum += v
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	mean = sum / n
	ss := 0.0
	for _, v := range w {
		d := v - mean
		ss += d * d
	}
	std = math.Sqrt(ss / n)
	return mean, std, min, max
}

// TrendSlope 返回序列的最小二乘线性回归斜率 b（y = a + b*x，
// x 取 0..n-1）。斜率为正表示上升趋势，为负表示下降趋势。
func TrendSlope(samples []float64) (float64, error) {
	if len(samples) == 0 {
		return 0, ErrSeriesEmpty
	}
	if len(samples) < 2 {
		return 0, ErrSeriesTooShort
	}
	n := float64(len(samples))
	var sumX, sumY, sumXY, sumXX float64
	for i, y := range samples {
		x := float64(i)
		sumX += x
		sumY += y
		sumXY += x * y
		sumXX += x * x
	}
	denom := n*sumXX - sumX*sumX
	if denom == 0 {
		return 0, nil
	}
	return (n*sumXY - sumX*sumY) / denom, nil
}

// ZScoreNormalize 返回序列的 Z-Score 归一化结果 (x-μ)/σ。
// 常数序列（σ=0）返回 ErrSeriesZeroVariance。
func ZScoreNormalize(samples []float64) ([]float64, error) {
	if len(samples) == 0 {
		return nil, ErrSeriesEmpty
	}
	mean, std, _, _ := summarize(samples)
	if std == 0 {
		return nil, ErrSeriesZeroVariance
	}
	out := make([]float64, len(samples))
	for i, v := range samples {
		out[i] = (v - mean) / std
	}
	return out, nil
}

// MinMaxNormalize 返回序列的 Min-Max 归一化结果，映射到
// [0,1]。常数序列（极差为 0）返回 ErrSeriesZeroRange。
func MinMaxNormalize(samples []float64) ([]float64, error) {
	if len(samples) == 0 {
		return nil, ErrSeriesEmpty
	}
	_, _, min, max := summarize(samples)
	rng := max - min
	if rng == 0 {
		return nil, ErrSeriesZeroRange
	}
	out := make([]float64, len(samples))
	for i, v := range samples {
		out[i] = (v - min) / rng
	}
	return out, nil
}

// CleanIQR 用四分位距法剔除异常值：保留落在
// [Q1-k*IQR, Q3+k*IQR] 之内的点（k 默认 1.5）。返回新切片
// （原切片不被修改）。
func CleanIQR(samples []float64, k float64) ([]float64, error) {
	if len(samples) == 0 {
		return nil, ErrSeriesEmpty
	}
	if k <= 0 {
		return nil, ErrSeriesWindowInvalid
	}
	q1, q3 := quartiles(samples)
	iqr := q3 - q1
	lo := q1 - k*iqr
	hi := q3 + k*iqr
	out := make([]float64, 0, len(samples))
	for _, v := range samples {
		if v >= lo && v <= hi {
			out = append(out, v)
		}
	}
	return out, nil
}

// CleanSigma 用 k 倍标准差法剔除异常值：保留落在 μ±k*σ 之内
// 的点（k 默认 3）。返回新切片（原切片不被修改）。
func CleanSigma(samples []float64, k float64) ([]float64, error) {
	if len(samples) == 0 {
		return nil, ErrSeriesEmpty
	}
	if k <= 0 {
		return nil, ErrSeriesWindowInvalid
	}
	mean, std, _, _ := summarize(samples)
	lo := mean - k*std
	hi := mean + k*std
	out := make([]float64, 0, len(samples))
	for _, v := range samples {
		if v >= lo && v <= hi {
			out = append(out, v)
		}
	}
	return out, nil
}

// quartiles 返回序列的下四分位数 Q1 与上四分位数 Q3
// （线性插值法，排序后按分位位置插值）。
func quartiles(samples []float64) (q1, q3 float64) {
	s := append([]float64(nil), samples...)
	sort.Float64s(s)
	q1 = quantile(s, 0.25)
	q3 = quantile(s, 0.75)
	return q1, q3
}

// quantile 返回排序后序列的 p 分位数（线性插值）。
func quantile(sorted []float64, p float64) float64 {
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := p * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

// SeasonalityPeriod 用自相关函数估计序列的季节性周期：返回
// 使自相关系数最大的最小正滞后（需自相关系数 > 0.5 且序列
// 足够长）。无法估计时返回 ErrSeriesNoPeriod。
func SeasonalityPeriod(samples []float64) (int, error) {
	if len(samples) < 4 {
		return 0, ErrSeriesNoPeriod
	}
	mean, std, _, _ := summarize(samples)
	if std == 0 {
		return 0, ErrSeriesNoPeriod
	}
	n := len(samples)
	// 周期上界取序列长度的一半，避免边界噪声主导。
	half := n / 2
	bestLag := 0
	bestR := 0.5 // 显著性阈值
	for lag := 1; lag <= half; lag++ {
		var num float64
		for i := 0; i+lag < n; i++ {
			num += (samples[i] - mean) * (samples[i+lag] - mean)
		}
		r := num / (float64(n-lag) * std * std)
		if r > bestR {
			bestR = r
			bestLag = lag
		}
	}
	if bestLag == 0 {
		return 0, ErrSeriesNoPeriod
	}
	return bestLag, nil
}

// SeriesFeatures 是单条时序的聚合特征。
type SeriesFeatures struct {
	// Count 样本数。
	Count int
	// Mean 样本均值。
	Mean float64
	// Std 样本标准差（总体）。
	Std float64
	// Min 样本最小值。
	Min float64
	// Max 样本最大值。
	Max float64
	// TrendSlope 最小二乘趋势斜率。
	TrendSlope float64
	// SeasonalityPeriod 自相关估计的周期（0 = 未检出）。
	SeasonalityPeriod int
	// Rolling 各窗口滚动统计量（窗口大小见 ExtractSeriesFeatures）。
	Rolling []RollingWindow
	// CleanedIQR 经 IQR 清洗后的序列。
	CleanedIQR []float64
}

// ExtractSeriesFeatures 聚合提取单条时序的特征：基础统计、
// 趋势斜率、周期估计、滚动统计与 IQR 清洗。window 为滚动
// 窗口大小（须为正且不大于序列长度）。
func ExtractSeriesFeatures(samples []float64, window int) (*SeriesFeatures, error) {
	if len(samples) == 0 {
		return nil, ErrSeriesEmpty
	}
	if window <= 0 || window > len(samples) {
		return nil, ErrSeriesWindowInvalid
	}
	mean, std, min, max := summarize(samples)
	slope, err := TrendSlope(samples)
	if err != nil {
		return nil, err
	}
	rolling, err := RollingStats(samples, window)
	if err != nil {
		return nil, err
	}
	cleaned, err := CleanIQR(samples, 1.5)
	if err != nil {
		return nil, err
	}
	period := 0
	if p, err := SeasonalityPeriod(samples); err == nil {
		period = p
	}
	return &SeriesFeatures{
		Count:             len(samples),
		Mean:              mean,
		Std:               std,
		Min:               min,
		Max:               max,
		TrendSlope:        slope,
		SeasonalityPeriod: period,
		Rolling:           rolling,
		CleanedIQR:        cleaned,
	}, nil
}
