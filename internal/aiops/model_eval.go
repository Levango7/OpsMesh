package aiops

// model_eval.go 实现 AI-11 模型管理中「模型评估」
// 与「A/B 测试框架」（Phase 5 规划项）的纯函数算法核。
//
// 背景：docs/ai-design.md §模型评估定义分类指标
// （Accuracy/Precision/Recall/F1/FPR/FNR）与回归指标
// （MAPE/RMSE）及推理延迟分位数（P50/P95/P99）；
// §A/B 测试框架定义按 deviceID hash 流量分桶与
// 显著性检验（t 检验 / Mann-Whitney U，p < 0.05 视为
// 显著）。本文件提供确定性的评估与检验核心。
// controlplane/store 模型注册中心接线属于后续工作，
// 本文件不触碰。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入
// 恒定得到相同输出。

import (
	"errors"
	"hash/fnv"
	"math"
	"sort"
)

// 模型评估错误。
var (
	// ErrEvalEmptySamples 样本序列为空。
	ErrEvalEmptySamples = errors.New("aiops: eval requires at least one sample")
	// ErrEvalLengthMismatch 两序列长度不一致。
	ErrEvalLengthMismatch = errors.New("aiops: actual and predicted must have equal length")
	// ErrEvalInvalidPercentile 分位数须在 [0,100]。
	ErrEvalInvalidPercentile = errors.New("aiops: percentile must be in [0,100]")
	// ErrEvalInvalidBuckets 分桶数须为正。
	ErrEvalInvalidBuckets = errors.New("aiops: bucket count must be positive")
	// ErrEvalZeroActual MAPE 遇到实际值为 0（除零未定义）。
	ErrEvalZeroActual = errors.New("aiops: MAPE undefined for zero actual value")
	// ErrEvalInsufficientSamples 显著性检验至少需要 2 个样本。
	ErrEvalInsufficientSamples = errors.New("aiops: significance test requires at least two samples per group")
	// ErrEvalZeroVariance 两组均无变异（标准误为零）。
	ErrEvalZeroVariance = errors.New("aiops: zero standard error; cannot compute test statistic")
)

// ConfusionMatrix 是二分类混淆矩阵。
type ConfusionMatrix struct {
	TP int
	TN int
	FP int
	FN int
}

// ClassificationMetrics 是分类评估指标。
type ClassificationMetrics struct {
	Accuracy  float64
	Precision float64
	Recall    float64
	F1        float64
	FPR       float64
	FNR       float64
}

// MetricsFromConfusionMatrix 由混淆矩阵计算分类指标。
// 分母为零的指标取 0（文档化约定，不报错）。
func MetricsFromConfusionMatrix(cm ConfusionMatrix) ClassificationMetrics {
	total := cm.TP + cm.TN + cm.FP + cm.FN
	m := ClassificationMetrics{}
	if total > 0 {
		m.Accuracy = float64(cm.TP+cm.TN) / float64(total)
	}
	if d := cm.TP + cm.FP; d > 0 {
		m.Precision = float64(cm.TP) / float64(d)
	}
	if d := cm.TP + cm.FN; d > 0 {
		m.Recall = float64(cm.TP) / float64(d)
	}
	if m.Precision+m.Recall > 0 {
		m.F1 = 2 * m.Precision * m.Recall / (m.Precision + m.Recall)
	}
	if d := cm.FP + cm.TN; d > 0 {
		m.FPR = float64(cm.FP) / float64(d)
	}
	if d := cm.FN + cm.TP; d > 0 {
		m.FNR = float64(cm.FN) / float64(d)
	}
	return m
}

// MAPE 返回平均绝对百分比误差
// mean(|actual-predicted| / |actual|)。任一实际值为 0
// 时返回 ErrEvalZeroActual。
func MAPE(actual, predicted []float64) (float64, error) {
	if len(actual) == 0 {
		return 0, ErrEvalEmptySamples
	}
	if len(actual) != len(predicted) {
		return 0, ErrEvalLengthMismatch
	}
	sum := 0.0
	for i, a := range actual {
		if a == 0 {
			return 0, ErrEvalZeroActual
		}
		sum += math.Abs(a-predicted[i]) / math.Abs(a)
	}
	return sum / float64(len(actual)), nil
}

// RMSE 返回均方根误差 sqrt(mean((actual-predicted)²))。
func RMSE(actual, predicted []float64) (float64, error) {
	if len(actual) == 0 {
		return 0, ErrEvalEmptySamples
	}
	if len(actual) != len(predicted) {
		return 0, ErrEvalLengthMismatch
	}
	sum := 0.0
	for i, a := range actual {
		d := a - predicted[i]
		sum += d * d
	}
	return math.Sqrt(sum / float64(len(actual))), nil
}

// Percentile 返回排序后序列的 p 分位数（线性插值，
// p ∈ [0,100]）。输入会被复制并排序，原切片不被修改。
func Percentile(values []float64, p float64) (float64, error) {
	if len(values) == 0 {
		return 0, ErrEvalEmptySamples
	}
	if p < 0 || p > 100 {
		return 0, ErrEvalInvalidPercentile
	}
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	if len(s) == 1 {
		return s[0], nil
	}
	rank := p / 100 * float64(len(s)-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if lo == hi {
		return s[lo], nil
	}
	frac := rank - float64(lo)
	return s[lo]*(1-frac) + s[hi]*frac, nil
}

// BucketByDeviceID 按 deviceID 的 FNV-1a 哈希把设备
// 稳定分入 [0, numBuckets) 桶（A/B 流量分桶）。相同
// deviceID 恒定落入同一桶。
func BucketByDeviceID(deviceIDs []string, numBuckets int) ([]int, error) {
	if numBuckets <= 0 {
		return nil, ErrEvalInvalidBuckets
	}
	out := make([]int, len(deviceIDs))
	for i, id := range deviceIDs {
		h := fnv.New64a()
		h.Write([]byte(id))
		// 取模结果 ∈ [0, numBuckets)，numBuckets > 0 已在函数入口校验，
		// 故必落在 int 值域内（gosec G115 无法从取模推出该上界）。
		out[i] = int(h.Sum64() % uint64(numBuckets)) //nolint:gosec // G115 上界为 numBuckets
	}
	return out, nil
}

// WelchTTest 对两组样本做 Welch's t 检验，返回 t 统计量、
// 双尾 p 值与自由度（Welch-Satterthwaite）。两组各需
// 至少 2 个样本；标准误为零时返回 ErrEvalZeroVariance。
func WelchTTest(a, b []float64) (tStat, pValue, df float64, err error) {
	if len(a) < 2 || len(b) < 2 {
		return 0, 0, 0, ErrEvalInsufficientSamples
	}
	meanA, varA := meanVariance(a)
	meanB, varB := meanVariance(b)
	nA, nB := float64(len(a)), float64(len(b))
	seA := varA / nA
	seB := varB / nB
	se := math.Sqrt(seA + seB)
	if se == 0 {
		return 0, 0, 0, ErrEvalZeroVariance
	}
	tStat = (meanA - meanB) / se
	num := (seA + seB) * (seA + seB)
	den := (seA*seA)/(nA-1) + (seB*seB)/(nB-1)
	if den == 0 {
		return 0, 0, 0, ErrEvalZeroVariance
	}
	df = num / den
	pValue = 2 * (1 - tCDF(math.Abs(tStat), df))
	return tStat, pValue, df, nil
}

// MannWhitneyU 对两组样本做 Mann-Whitney U 检验（双尾，
// 含结的平均秩与正态近似），返回 U 统计量（针对第一组）
// 与 p 值。
func MannWhitneyU(a, b []float64) (u, pValue float64, err error) {
	if len(a) < 2 || len(b) < 2 {
		return 0, 0, ErrEvalInsufficientSamples
	}
	type item struct {
		value float64
		group int // 0 = a, 1 = b
	}
	items := make([]item, 0, len(a)+len(b))
	for _, v := range a {
		items = append(items, item{v, 0})
	}
	for _, v := range b {
		items = append(items, item{v, 1})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].value < items[j].value })

	// 平均秩。
	rank := make([]float64, len(items))
	i := 0
	for i < len(items) {
		j := i
		for j+1 < len(items) && items[j+1].value == items[i].value {
			j++
		}
		avg := float64(i+j+2) / 2 // 秩从 1 起，i..j 的平均秩
		for k := i; k <= j; k++ {
			rank[k] = avg
		}
		i = j + 1
	}

	var rankA float64
	nA, nB := float64(len(a)), float64(len(b))
	for idx, it := range items {
		if it.group == 0 {
			rankA += rank[idx]
		}
	}
	u = rankA - nA*(nA+1)/2

	n := nA + nB
	mu := nA * nB / 2
	// 结校正。
	tieSum := 0.0
	i = 0
	for i < len(items) {
		j := i
		for j+1 < len(items) && items[j+1].value == items[i].value {
			j++
		}
		t := float64(j - i + 1)
		if t > 1 {
			tieSum += t*t*t - t
		}
		i = j + 1
	}
	variance := nA * nB / 12 * ((n + 1) - tieSum/(n*(n-1)))
	if variance <= 0 {
		return 0, 0, ErrEvalZeroVariance
	}
	z := (u - mu) / math.Sqrt(variance)
	pValue = 2 * (1 - normalCDF(math.Abs(z)))
	return u, pValue, nil
}

// meanVariance 返回样本均值与样本方差（n-1 分母）。
func meanVariance(s []float64) (mean, variance float64) {
	n := float64(len(s))
	sum := 0.0
	for _, v := range s {
		sum += v
	}
	mean = sum / n
	ss := 0.0
	for _, v := range s {
		d := v - mean
		ss += d * d
	}
	variance = ss / (n - 1)
	return mean, variance
}

// normalCDF 返回标准正态分布的累积分布函数。
func normalCDF(x float64) float64 {
	return 0.5 * (1 + math.Erf(x/math.Sqrt2))
}

// tCDF 返回自由度为 df 的 t 分布累积分布函数。
func tCDF(t, df float64) float64 {
	x := df / (df + t*t)
	ib := regularizedIncompleteBeta(df/2, 0.5, x)
	if t > 0 {
		return 1 - 0.5*ib
	}
	return 0.5 * ib
}

// regularizedIncompleteBeta 返回正则化不完全 Beta 函数
// I_x(a,b)（数值稳健的连分数实现）。
func regularizedIncompleteBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	lbeta := la + lb - lab
	front := math.Log(x)*a + math.Log(1-x)*b - lbeta
	if x < (a+1)/(a+b+2) {
		return math.Exp(front) * betacf(a, b, x) / a
	}
	return 1 - math.Exp(math.Log(1-x)*b+math.Log(x)*a-lbeta)*betacf(b, a, 1-x)/b
}

// betacf 是正则化不完全 Beta 的连分数项（Modified
// Lentz 算法）。
func betacf(a, b, x float64) float64 {
	const maxIter = 200
	const tiny = 1e-30
	qab := a + b
	qap := a + 1
	qam := a - 1
	c := 1.0
	d := 1 - qab*x/qap
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1; m <= maxIter; m++ {
		mf := float64(m)
		m2 := 2 * mf
		aa := mf * (b - mf) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		h *= d * c
		aa = -(a + mf) * (qab + mf) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		h *= d * c
	}
	return h
}
