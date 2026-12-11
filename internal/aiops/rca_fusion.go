package aiops

// rca_fusion.go 实现 AI-06 根因分析（RCA）多源证据融合
// （Phase 2 规划项）的纯函数算法核。
//
// 背景：docs/ai-design.md §RCA 方法论定义四类证据源及
// 权重（拓扑分析 0.30 / 日志关联 0.25 / 指标异常关联
// 0.25 / 变更关联 0.20），工作流为「多源证据收集 →
// 候选根因生成 → 综合排序（加权评分 + 去重 + Top-K）」。
// 本文件提供确定性的融合排序核心：输入各证据源对候选
// 节点的怀疑度分数，输出加权融合后的 Top-K 候选根因。
// controlplane/cmdb/logstore/store 数据源接线属于后续
// 工作，本文件不触碰。
//
// 算法：
//   - 每个候选节点收集来自若干证据源的分数（各源
//     [0,1]）；
//   - 融合分 = 按源权重加权平均（Σ w·s / Σ w），使
//     不同证据覆盖度的节点可比；
//   - 置信度 = 0.6*融合分 + 0.4*佐证率（佐证源数/总源数），
//     多源交叉佐证提升置信度；
//   - 按融合分降序、同分按节点 ID 升序取 Top-K。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入恒定
// 得到相同输出。

import (
	"errors"
	"math"
	"sort"
)

// EvidenceSource 标识一类 RCA 证据源。
type EvidenceSource string

// 四类证据源（对应 docs/ai-design.md §RCA 证据源表）。
const (
	// SourceTopology 拓扑分析：CMDB 拓扑图上故障传播路径。
	SourceTopology EvidenceSource = "topology"
	// SourceLog 日志关联：故障设备近 5 分钟 ERROR 日志关键词。
	SourceLog EvidenceSource = "log"
	// SourceMetric 指标异常关联：异常检测引擎产出的异常指标。
	SourceMetric EvidenceSource = "metric"
	// SourceChange 变更关联：故障前 30 分钟内的变更操作。
	SourceChange EvidenceSource = "change"
)

// Evidence 是一条单源证据：某证据源对某候选节点的怀疑度。
type Evidence struct {
	// Node 候选节点 ID。
	Node string
	// Source 证据源。
	Source EvidenceSource
	// Score 该源对节点的怀疑度 [0,1]。
	Score float64
}

// FusedCandidate 是一条融合后的候选根因。
type FusedCandidate struct {
	// Node 候选节点 ID。
	Node string
	// Score 融合怀疑度 [0,1]（按源权重加权平均）。
	Score float64
	// Confidence 置信度 [0,1]（融合分 + 佐证率）。
	Confidence float64
	// Sources 佐证该候选的证据源集合（去重，按字典序）。
	Sources []EvidenceSource
	// SourceCount 佐证源数。
	SourceCount int
}

// RCA 融合错误。
var (
	// ErrRCAEmptyEvidence 证据集合为空。
	ErrRCAEmptyEvidence = errors.New("aiops: rca fusion requires at least one evidence")
	// ErrRCAInvalidTopK Top-K 必须为正数。
	ErrRCAInvalidTopK = errors.New("aiops: rca topK must be positive")
	// ErrRCAInvalidWeight 权重必须落在 [0,1]。
	ErrRCAInvalidWeight = errors.New("aiops: evidence source weight must be in [0,1]")
	// ErrRCAInvalidScore 证据分数必须落在 [0,1]。
	ErrRCAInvalidScore = errors.New("aiops: evidence score must be in [0,1]")
	// ErrRCAUnknownSource 证据源不在权重表中。
	ErrRCAUnknownSource = errors.New("aiops: unknown evidence source")
)

// DefaultSourceWeights 返回 docs/ai-design.md 定义的四类
// 证据源默认权重（拓扑 0.30 / 日志 0.25 / 指标 0.25 /
// 变更 0.20）。
func DefaultSourceWeights() map[EvidenceSource]float64 {
	return map[EvidenceSource]float64{
		SourceTopology: 0.30,
		SourceLog:      0.25,
		SourceMetric:   0.25,
		SourceChange:   0.20,
	}
}

// FuseEvidence 融合多源证据并返回 Top-K 候选根因。
//
// weights 为证据源权重（nil 时使用 DefaultSourceWeights）。
// 每条证据的 Score 须在 [0,1]；每个候选节点的融合分为
// 其全部证据的加权平均（Σ w·s / Σ w）。置信度由融合分
// 与佐证率（佐证源数 / 权重表源数）组合推导。
//
// 返回按融合分降序、同分按节点 ID 升序排序，最多 topK 条。
func FuseEvidence(evidence []Evidence, weights map[EvidenceSource]float64, topK int) ([]FusedCandidate, error) {
	if len(evidence) == 0 {
		return nil, ErrRCAEmptyEvidence
	}
	if topK <= 0 {
		return nil, ErrRCAInvalidTopK
	}
	if weights == nil {
		weights = DefaultSourceWeights()
	}
	if len(weights) == 0 {
		return nil, ErrRCAInvalidWeight
	}
	totalSources := len(weights)
	for _, w := range weights {
		if w < 0 || w > 1 {
			return nil, ErrRCAInvalidWeight
		}
	}

	// 按节点聚合：加权平均 + 佐证源去重。
	type acc struct {
		wsum   float64
		swsum  float64
		srcset map[EvidenceSource]bool
	}
	grouped := make(map[string]*acc)
	for _, e := range evidence {
		if e.Score < 0 || e.Score > 1 || math.IsNaN(e.Score) || math.IsInf(e.Score, 0) {
			return nil, ErrRCAInvalidScore
		}
		w, ok := weights[e.Source]
		if !ok {
			return nil, ErrRCAUnknownSource
		}
		a, ok := grouped[e.Node]
		if !ok {
			a = &acc{srcset: make(map[EvidenceSource]bool)}
			grouped[e.Node] = a
		}
		a.wsum += w
		a.swsum += w * e.Score
		a.srcset[e.Source] = true
	}

	out := make([]FusedCandidate, 0, len(grouped))
	for node, a := range grouped {
		if a.wsum <= 0 {
			continue
		}
		score := a.swsum / a.wsum
		corroboration := float64(len(a.srcset)) / float64(totalSources)
		confidence := 0.6*score + 0.4*corroboration
		if confidence > 1 {
			confidence = 1
		}
		srcs := make([]EvidenceSource, 0, len(a.srcset))
		for s := range a.srcset {
			srcs = append(srcs, s)
		}
		sort.Slice(srcs, func(i, j int) bool { return srcs[i] < srcs[j] })
		out = append(out, FusedCandidate{
			Node:        node,
			Score:       score,
			Confidence:  confidence,
			Sources:     srcs,
			SourceCount: len(a.srcset),
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Node < out[j].Node
	})
	if topK < len(out) {
		out = out[:topK]
	}
	return out, nil
}
