package alertengine

import (
	"errors"
	"math"
	"math/rand"
)

// Isolation Forest 检测器（随机划分隔离森林）。
//
// 为什么有这个文件：anomaly.go 的 BaselineDetector（Z-Score）与
// EWMADetector 基于"点与全局/滑动基线的偏差"判异常，lof.go 的 LOF
// 基于"局部密度"判异常——两者都对高维特征空间中的"容易被隔离"的点
// 不敏感。Isolation Forest 通过随机划分把异常点"隔离"出来：异常点
// 通常 few 且 different，在随机树下只需很少次划分就被隔离，路径
// 长度短；正常点需要更多次划分，路径长度长。路径长度经归一化后
// 得到 0..1 的异常分数，越接近 1 越异常。
//
// 纯函数实现，无 I/O、无全局状态、无外部依赖；确定性种子 PRNG 保证
// 相同输入恒定得到相同输出。

// ErrIFNoSamples 输入样本为空。
var ErrIFNoSamples = errors.New("alertengine: isolation forest requires at least one sample")

// ErrIFInvalidTrees 树棵数必须为正。
var ErrIFInvalidTrees = errors.New("alertengine: isolation forest requires at least one tree")

// ErrIFTooFewSamples 样本数不足以构成隔离（需要至少 2 个点，
// 否则无法做一次有效划分）。
var ErrIFTooFewSamples = errors.New("alertengine: isolation forest requires at least 2 samples")

// ErrIFInconsistentDim 所有样本的维度必须一致。
var ErrIFInconsistentDim = errors.New("alertengine: all samples must have the same dimension")

// ErrIFEmptySample 样本向量本身不能为空。
var ErrIFEmptySample = errors.New("alertengine: samples must not be empty vectors")

// IFResult 单个样本的 Isolation Forest 判定结果。
type IFResult struct {
	// Index 样本在输入序列中的下标。
	Index int
	// Score 异常分数，范围 (0,1)。越接近 1 越异常；
	// 正常点通常在 0.5 附近，显著低于异常点。
	Score float64
	// IsAnomaly 是否判为异常（Score > threshold）。
	IsAnomaly bool
}

// ifNode 隔离树节点。内部节点记录划分特征与阈值；叶节点记录
// 子样本量（用于路径长度归一化修正）。
type ifNode struct {
	feature int
	split   float64
	left    *ifNode
	right   *ifNode
	size    int // 叶节点：子样本量
}

// ifDefaultSampleSize 默认子采样大小（标准 Isolation Forest 取 256）。
const ifDefaultSampleSize = 256

// ifEuler Gamma 常数，用于 c(n) 修正项。
const ifEulerGamma = 0.57721566490153286060651209

// ifCFactor 平均路径长度修正项 c(n) = 2H(n-1) - 2(n-1)/n，
// H(i) = ln(i) + γ。c(1)=0，c(2)=1。
func ifCFactor(n int) float64 {
	if n <= 1 {
		return 0
	}
	return 2*(math.Log(float64(n-1))+ifEulerGamma) - 2*float64(n-1)/float64(n)
}

// buildIsolationTree 递归构建隔离树。
//
// height 为当前深度，heightLimit 为高度上限（通常 ceil(log2(sampleSize))）。
// 子样本量 <=1、达到高度上限、或所选特征取值全相同（无法划分）时
// 返回叶节点。
func buildIsolationTree(subsample [][]float64, height, heightLimit int, rng *rand.Rand) *ifNode {
	n := len(subsample)
	if n <= 1 || height >= heightLimit {
		return &ifNode{size: n}
	}
	dim := len(subsample[0])
	f := rng.Intn(dim)
	minV, maxV := subsample[0][f], subsample[0][f]
	for _, s := range subsample {
		if s[f] < minV {
			minV = s[f]
		}
		if s[f] > maxV {
			maxV = s[f]
		}
	}
	if minV == maxV {
		return &ifNode{size: n}
	}
	split := minV + rng.Float64()*(maxV-minV)
	var left, right [][]float64
	for _, s := range subsample {
		if s[f] < split {
			left = append(left, s)
		} else {
			right = append(right, s)
		}
	}
	if len(left) == 0 || len(right) == 0 {
		return &ifNode{size: n}
	}
	return &ifNode{
		feature: f,
		split:   split,
		left:    buildIsolationTree(left, height+1, heightLimit, rng),
		right:   buildIsolationTree(right, height+1, heightLimit, rng),
		size:    n,
	}
}

// ifPathLength 计算样本 x 在树中的路径长度，叶节点处加上
// c(size) 修正项（等价于" unsuccessful search 的期望路径"）。
func ifPathLength(x []float64, node *ifNode, depth int) float64 {
	if node.left == nil && node.right == nil {
		return float64(depth) + ifCFactor(node.size)
	}
	if x[node.feature] < node.split {
		return ifPathLength(x, node.left, depth+1)
	}
	return ifPathLength(x, node.right, depth+1)
}

// DetectIsolationForest 对多维样本做 Isolation Forest 异常检测。
//
// samples 为样本矩阵，每个元素是一个特征向量（所有样本维度须一致）。
// nTrees 为树棵数，sampleSize 为每棵树的子采样大小（<=0 时默认 256，
// 超过样本总数时自动降为样本总数）。threshold 为异常阈值（分数越
// 接近 1 越异常，通常 0.5~0.7）。返回值与输入等长，顺序一致。
//
// 行为约定：
//   - 空样本 → ErrIFNoSamples；
//   - nTrees <= 0 → ErrIFInvalidTrees；
//   - 样本数 < 2 → ErrIFTooFewSamples；
//   - 样本维度不一致 → ErrIFInconsistentDim；
//   - 空向量样本 → ErrIFEmptySample；
//   - 相同输入恒定得到相同输出（确定性种子 PRNG）。
func DetectIsolationForest(samples [][]float64, nTrees int, sampleSize int, threshold float64) ([]IFResult, error) {
	n := len(samples)
	if n == 0 {
		return nil, ErrIFNoSamples
	}
	if nTrees <= 0 {
		return nil, ErrIFInvalidTrees
	}
	if n < 2 {
		return nil, ErrIFTooFewSamples
	}
	dim := len(samples[0])
	if dim == 0 {
		return nil, ErrIFEmptySample
	}
	for _, s := range samples {
		if len(s) != dim {
			return nil, ErrIFInconsistentDim
		}
	}
	if sampleSize <= 0 {
		sampleSize = ifDefaultSampleSize
	}
	if sampleSize > n {
		sampleSize = n
	}

	rng := rand.New(rand.NewSource(42))
	heightLimit := int(math.Ceil(math.Log2(float64(sampleSize))))

	trees := make([]*ifNode, nTrees)
	for t := 0; t < nTrees; t++ {
		perm := rng.Perm(n)
		subsample := make([][]float64, sampleSize)
		for i := 0; i < sampleSize; i++ {
			subsample[i] = samples[perm[i]]
		}
		trees[t] = buildIsolationTree(subsample, 0, heightLimit, rng)
	}

	cN := ifCFactor(sampleSize)
	results := make([]IFResult, n)
	for i, x := range samples {
		var sum float64
		for _, tree := range trees {
			sum += ifPathLength(x, tree, 0)
		}
		avg := sum / float64(nTrees)
		score := 0.5
		if cN > 0 {
			score = math.Pow(2, -avg/cN)
		}
		results[i] = IFResult{
			Index:     i,
			Score:     score,
			IsAnomaly: score > threshold,
		}
	}
	return results, nil
}
