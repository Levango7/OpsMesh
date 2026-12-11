package aiops

// rootcause_graph.go 实现 AI-03 告警根因推荐（Phase 2 规划项）的
// 纯函数算法核：拓扑最短路径 + 因果方向判定。
//
// 背景：docs/ai-design.md AI-03 选型为「拓扑最短路径 + 贝叶斯
// 网络」，方法论要求「在 CMDB 拓扑图上找到告警设备到其他告警设备
// 的最短路径，路径起点为候选根因」，并用「时序优先 + 拓扑上下游
// 判定 A 是 B 的根因（而非反之）」。本文件提供确定性的有向图核心：
//   - CausalGraph：节点为设备/CI，边为拓扑因果方向（cause ->
//     effect），边权为正传播代价；
//   - ShortestPath：Dijkstra 最短路；
//   - AncestorsOf / DescendantsOf：可达性，用于因果方向判定；
//   - RankRootCauses：给定症状节点集合与可选先验（贝叶斯概率 /
//     变更关联 / 时序优先分数，由后续接线步骤注入），按传播代价
//     + 先验 + 覆盖度打分，输出 Top-K 候选根因与置信度。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入恒定输出。
// controlplane 派发、cmdb.CiStore / store 数据源接线属于后续工作，
// 本文件不触碰。

import (
	"errors"
	"math"
	"sort"
)

// 根因推荐算法核错误。
var (
	// ErrRootCauseEmptySymptoms 症状节点集合为空。
	ErrRootCauseEmptySymptoms = errors.New("aiops: root cause ranking requires at least one symptom node")
	// ErrRootCauseUnknownNode 引用了图中不存在的节点。
	ErrRootCauseUnknownNode = errors.New("aiops: node not present in causal graph")
	// ErrRootCauseInvalidWeight 边权必须为正数。
	ErrRootCauseInvalidWeight = errors.New("aiops: edge weight must be positive")
	// ErrRootCauseInvalidTopK Top-K 必须为正数。
	ErrRootCauseInvalidTopK = errors.New("aiops: topK must be positive")
	// ErrRootCauseNoPath 两节点间无可达路径。
	ErrRootCauseNoPath = errors.New("aiops: no path between nodes")
	// ErrRootCauseEmptyNode 节点 ID 为空。
	ErrRootCauseEmptyNode = errors.New("aiops: node id must not be empty")
)

// CausalGraph 是有向因果图：边 cause -> effect 表示故障传播方向，
// 边权为传播代价（正数）。
type CausalGraph struct {
	nodes map[string]struct{}
	edges map[string]map[string]float64
}

// NewCausalGraph 返回空因果图。
func NewCausalGraph() *CausalGraph {
	return &CausalGraph{
		nodes: make(map[string]struct{}),
		edges: make(map[string]map[string]float64),
	}
}

// AddNode 添加节点（幂等）。
func (g *CausalGraph) AddNode(id string) error {
	if id == "" {
		return ErrRootCauseEmptyNode
	}
	g.nodes[id] = struct{}{}
	return nil
}

// AddEdge 添加一条 cause -> effect 的有向边，边权 weight 必须为正。
// 端点不存在时自动补建。
func (g *CausalGraph) AddEdge(from, to string, weight float64) error {
	if from == "" || to == "" {
		return ErrRootCauseEmptyNode
	}
	if !(weight > 0) || math.IsNaN(weight) || math.IsInf(weight, 0) {
		return ErrRootCauseInvalidWeight
	}
	g.nodes[from] = struct{}{}
	g.nodes[to] = struct{}{}
	if g.edges[from] == nil {
		g.edges[from] = make(map[string]float64)
	}
	g.edges[from][to] = weight
	return nil
}

// Nodes 返回排序后的全部节点 ID。
func (g *CausalGraph) Nodes() []string {
	out := make([]string, 0, len(g.nodes))
	for n := range g.nodes {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ShortestPath 返回 from -> to 的最短传播路径与代价（Dijkstra）。
// from == to 时返回单节点路径、代价 0。不可达返回 ErrRootCauseNoPath。
func (g *CausalGraph) ShortestPath(from, to string) ([]string, float64, error) {
	if _, ok := g.nodes[from]; !ok {
		return nil, 0, ErrRootCauseUnknownNode
	}
	if _, ok := g.nodes[to]; !ok {
		return nil, 0, ErrRootCauseUnknownNode
	}
	if from == to {
		return []string{from}, 0, nil
	}

	dist := map[string]float64{from: 0}
	prev := map[string]string{}
	visited := map[string]bool{}

	// O(V^2) Dijkstra：拓扑节点规模小，确定性且无需堆。
	for {
		u := ""
		best := math.Inf(1)
		for n, d := range dist {
			if !visited[n] && d < best {
				best = d
				u = n
			}
		}
		if u == "" || u == to {
			break
		}
		visited[u] = true
		for v, w := range g.edges[u] {
			nd := dist[u] + w
			if dv, ok := dist[v]; !ok || nd < dv {
				dist[v] = nd
				prev[v] = u
			}
		}
	}

	d, ok := dist[to]
	if !ok {
		return nil, 0, ErrRootCauseNoPath
	}
	path := []string{to}
	for cur := to; cur != from; {
		p, ok := prev[cur]
		if !ok {
			return nil, 0, ErrRootCauseNoPath
		}
		path = append([]string{p}, path...)
		cur = p
	}
	return path, d, nil
}

// DescendantsOf 返回从 node 出发沿因果方向可达的全部下游节点
// （不含 node 自身），按字典序。
func (g *CausalGraph) DescendantsOf(node string) ([]string, error) {
	if _, ok := g.nodes[node]; !ok {
		return nil, ErrRootCauseUnknownNode
	}
	seen := map[string]bool{node: true}
	stack := []string{node}
	for len(stack) > 0 {
		u := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for v := range g.edges[u] {
			if !seen[v] {
				seen[v] = true
				stack = append(stack, v)
			}
		}
	}
	delete(seen, node)
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// AncestorsOf 返回能到达 node 的全部上游节点（不含 node 自身），
// 按字典序。用于判定「A 是 B 的根因（而非反之）」。
func (g *CausalGraph) AncestorsOf(node string) ([]string, error) {
	if _, ok := g.nodes[node]; !ok {
		return nil, ErrRootCauseUnknownNode
	}
	rev := map[string][]string{}
	for u, outs := range g.edges {
		for v := range outs {
			rev[v] = append(rev[v], u)
		}
	}
	seen := map[string]bool{node: true}
	stack := []string{node}
	for len(stack) > 0 {
		u := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, p := range rev[u] {
			if !seen[p] {
				seen[p] = true
				stack = append(stack, p)
			}
		}
	}
	delete(seen, node)
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// RootCauseCandidate 是一条候选根因及其评分。
type RootCauseCandidate struct {
	// Node 候选根因节点 ID。
	Node string
	// Score 归一化嫌疑度 [0,1]（1 = 最可疑）。
	Score float64
	// Confidence 置信度 [0,1]，由覆盖度与主导度推导。
	Confidence float64
	// Explains 候选能解释的（可达的）症状节点数。
	Explains int
	// Path 候选到其最近症状的最短因果路径。
	Path []string
	// PathCost 该最短路径的传播代价。
	PathCost float64
}

// RankRootCauses 给定症状节点集合与可选先验，为每个非症状节点
// 计算根因嫌疑度并返回 Top-K（按 Score 降序，同分按 Node 升序）。
//
// 打分（确定性）：
//   - 仅考虑能沿因果方向到达至少一个症状的节点（症状的上游祖先）；
//   - raw(c) = Σ_{s∈症状, c→s 可达} prior(c) / (1 + dist(c,s))；
//     prior(c) 缺省 0.5，映射贝叶斯概率 / 变更关联 / 时序优先等
//     外部分数（由接线步骤注入，本核只做纯组合）；
//   - Score = raw(c) / max(raw)，归一化到 [0,1]；
//   - Confidence = 0.4 * 覆盖度 + 0.6 * Score，覆盖度 = 候选解释的
//     症状数 / 症状总数。
//
// 拓扑项本身奖励短而直接的因果链与多症状覆盖；「上游源头偏好」
// 由先验承载（时序优先 / 变更关联），不在本核内硬编码。
// 症状节点自身不参与排名（症状不是自身的根因）。
func RankRootCauses(g *CausalGraph, symptoms []string, priors map[string]float64, topK int) ([]RootCauseCandidate, error) {
	if g == nil {
		return nil, ErrRootCauseUnknownNode
	}
	if len(symptoms) == 0 {
		return nil, ErrRootCauseEmptySymptoms
	}
	if topK <= 0 {
		return nil, ErrRootCauseInvalidTopK
	}

	symptomSet := make(map[string]bool, len(symptoms))
	for _, s := range symptoms {
		if _, ok := g.nodes[s]; !ok {
			return nil, ErrRootCauseUnknownNode
		}
		symptomSet[s] = true
	}
	sortedSymptoms := make([]string, 0, len(symptomSet))
	for s := range symptomSet {
		sortedSymptoms = append(sortedSymptoms, s)
	}
	sort.Strings(sortedSymptoms)

	type rawCandidate struct {
		node     string
		raw      float64
		explains int
		minDist  float64
		path     []string
	}
	var cands []rawCandidate
	for _, n := range g.Nodes() {
		if symptomSet[n] {
			continue
		}
		prior := 0.5
		if p, ok := priors[n]; ok {
			prior = clampPrior(p)
		}
		var rc rawCandidate
		rc.node = n
		rc.minDist = math.Inf(1)
		for _, s := range sortedSymptoms {
			path, cost, err := g.ShortestPath(n, s)
			if err != nil {
				continue
			}
			rc.raw += prior / (1 + cost)
			rc.explains++
			if cost < rc.minDist {
				rc.minDist = cost
				rc.path = path
			}
		}
		if rc.explains == 0 {
			continue
		}
		cands = append(cands, rc)
	}

	maxRaw := 0.0
	for _, c := range cands {
		if c.raw > maxRaw {
			maxRaw = c.raw
		}
	}

	out := make([]RootCauseCandidate, 0, len(cands))
	for _, c := range cands {
		score := 0.0
		if maxRaw > 0 {
			score = c.raw / maxRaw
		}
		coverage := float64(c.explains) / float64(len(symptoms))
		confidence := 0.4*coverage + 0.6*score
		if confidence > 1 {
			confidence = 1
		}
		path := c.path
		if path == nil {
			path = []string{}
		}
		out = append(out, RootCauseCandidate{
			Node:       c.node,
			Score:      score,
			Confidence: confidence,
			Explains:   c.explains,
			Path:       path,
			PathCost:   c.minDist,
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

// clampPrior 把先验分数截断到 [0,1]。
func clampPrior(p float64) float64 {
	if math.IsNaN(p) {
		return 0.5
	}
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}
