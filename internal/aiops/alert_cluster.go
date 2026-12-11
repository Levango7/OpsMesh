package aiops

// alert_cluster.go 实现 AI-02 §4.2.2「基于相似度的告警聚合」
// （Phase 2 规划项）的纯函数算法核：DBSCAN 密度聚类。
//
// 背景：docs/ai-design.md §4.2.2 定义相似度聚合算法——
// 输入同一时间窗口内的告警事件列表（含 Message/Labels/
// Values），按 文本相似度（Levenshtein 归一化）+ 标签相似度
// （Jaccard）+ 指标值相似度（欧氏距离核）加权得到综合相似度，
// 再用 DBSCAN 密度聚类把相似度 ≥ 阈值的告警归为同组；每组
// 选最早触发 / 严重度最高的告警作为代表，其余作为关联告警；
// 输出 AlertGroup{Representative, Related[], SimilarityScore}。
//
// 现有 alertengine.Aggregator 是标签精确分组（规则驱动）、
// similar_dedup.go 是阈值去重，均不捕捉密度聚类语义。本文件
// 提供独立纯核心，不触碰 alertengine/notify/store。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入恒定
// 得到相同输出。

import (
	"errors"
	"math"
	"sort"
	"time"
)

// 告警聚类错误。
var (
	// ErrClusterEmpty 告警序列为空。
	ErrClusterEmpty = errors.New("aiops: cluster requires at least one alert")
	// ErrClusterInvalidThreshold 相似度阈值须在 [0,1]。
	ErrClusterInvalidThreshold = errors.New("aiops: cluster threshold must be in [0,1]")
	// ErrClusterInvalidMinPts minPts 须 >= 2。
	ErrClusterInvalidMinPts = errors.New("aiops: minPts must be at least 2")
)

// AlertPoint 是 DBSCAN 密度聚合的输入告警点。
type AlertPoint struct {
	ID       string            // 唯一标识
	Message  string            // 告警文本
	Labels   map[string]string // 标签键值对
	Values   []float64         // 指标值向量
	FiredAt  time.Time         // 触发时刻（越早越优先作为代表）
	Severity int               // 严重度（越大越严重）
}

// ClusterWeights 控制三类相似度的加权权重。
type ClusterWeights struct {
	Text   float64 // 文本相似度权重
	Labels float64 // 标签相似度权重
	Values float64 // 指标值相似度权重
}

// DefaultClusterWeights 返回默认权重（文本 0.5 / 标签 0.3 / 指标 0.2）。
func DefaultClusterWeights() ClusterWeights {
	return ClusterWeights{Text: 0.5, Labels: 0.3, Values: 0.2}
}

// AlertGroup 是密度聚类的输出组。
type AlertGroup struct {
	Representative  AlertPoint   // 代表告警（最早触发/最高严重度）
	Related         []AlertPoint // 关联告警（不含代表）
	SimilarityScore float64      // 组内平均两两相似度
}

// AlertSimilarity 返回两点综合相似度（默认权重）。
func AlertSimilarity(a, b AlertPoint) float64 {
	return AlertSimilarityWeighted(a, b, DefaultClusterWeights())
}

// AlertSimilarityWeighted 返回两点按给定权重的综合相似度。
func AlertSimilarityWeighted(a, b AlertPoint, w ClusterWeights) float64 {
	return w.Text*textSimilarity(a.Message, b.Message) +
		w.Labels*labelSimilarity(a.Labels, b.Labels) +
		w.Values*valueSimilarity(a.Values, b.Values)
}

// ClusterAlerts 对告警点做 DBSCAN 密度聚类，返回分组列表。
//
// 相似度 >= threshold 的点互为邻居；minPts 为核心点邻域
// 最小点数（含自身）。density-reachable 的点归入同一组。
// 噪声点（不可达任何核心点）不入组。若全部为噪声，返回
// 空切片（非 nil），不报错。
//
// 输出按代表告警 ID 升序；组内 Related 按 ID 升序。
func ClusterAlerts(alerts []AlertPoint, threshold float64, minPts int) ([]AlertGroup, error) {
	if len(alerts) == 0 {
		return nil, ErrClusterEmpty
	}
	if threshold < 0 || threshold > 1 {
		return nil, ErrClusterInvalidThreshold
	}
	if minPts < 2 {
		return nil, ErrClusterInvalidMinPts
	}
	w := DefaultClusterWeights()
	n := len(alerts)

	// 邻域：含自身（自身相似度恒为 1 >= threshold）。
	neighbors := make([][]int, n)
	for i := 0; i < n; i++ {
		neighbors[i] = append(neighbors[i], i)
		for j := 0; j < n; j++ {
			if i != j && AlertSimilarityWeighted(alerts[i], alerts[j], w) >= threshold {
				neighbors[i] = append(neighbors[i], j)
			}
		}
	}

	// DBSCAN。
	cluster := make([]int, n)
	for i := range cluster {
		cluster[i] = -1
	}
	visited := make([]bool, n)
	cid := 0
	for i := 0; i < n; i++ {
		if visited[i] {
			continue
		}
		visited[i] = true
		if len(neighbors[i]) < minPts {
			continue // 噪声（暂定）
		}
		cluster[i] = cid
		queue := append([]int(nil), neighbors[i]...)
		for len(queue) > 0 {
			j := queue[0]
			queue = queue[1:]
			if !visited[j] {
				visited[j] = true
				if len(neighbors[j]) >= minPts {
					queue = append(queue, neighbors[j]...)
				}
			}
			if cluster[j] == -1 {
				cluster[j] = cid
			}
		}
		cid++
	}

	// 按簇收集成员。
	groups := make(map[int][]int)
	for i, c := range cluster {
		if c >= 0 {
			groups[c] = append(groups[c], i)
		}
	}

	out := make([]AlertGroup, 0, len(groups))
	for _, members := range groups {
		// 代表：最早触发 -> 最高严重度 -> 最小 ID。
		rep := members[0]
		for _, m := range members[1:] {
			if alerts[m].FiredAt.Before(alerts[rep].FiredAt) ||
				(alerts[m].FiredAt.Equal(alerts[rep].FiredAt) && alerts[m].Severity > alerts[rep].Severity) ||
				(alerts[m].FiredAt.Equal(alerts[rep].FiredAt) && alerts[m].Severity == alerts[rep].Severity && alerts[m].ID < alerts[rep].ID) {
				rep = m
			}
		}
		related := make([]AlertPoint, 0, len(members)-1)
		for _, m := range members {
			if m != rep {
				related = append(related, alerts[m])
			}
		}
		sort.Slice(related, func(i, j int) bool { return related[i].ID < related[j].ID })

		// 组内平均两两相似度。
		var sum float64
		var pairs int
		for x := 0; x < len(members); x++ {
			for y := x + 1; y < len(members); y++ {
				sum += AlertSimilarityWeighted(alerts[members[x]], alerts[members[y]], w)
				pairs++
			}
		}
		score := 0.0
		if pairs > 0 {
			score = sum / float64(pairs)
		}
		out = append(out, AlertGroup{Representative: alerts[rep], Related: related, SimilarityScore: score})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Representative.ID < out[j].Representative.ID })
	return out, nil
}

// textSimilarity 返回归一化 Levenshtein 相似度 [0,1]。
func textSimilarity(a, b string) float64 {
	if a == b {
		return 1
	}
	la := len([]rune(a))
	lb := len([]rune(b))
	maxLen := la
	if lb > maxLen {
		maxLen = lb
	}
	if maxLen == 0 {
		return 1
	}
	return 1 - float64(levenshtein(a, b))/float64(maxLen)
}

// levenshtein 返回编辑距离（rune 级）。
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[lb]
}

// min3 返回三个整数的最小值。
func min3(a, b, c int) int {
	m := a
	if b < m {
		m = b
	}
	if c < m {
		m = c
	}
	return m
}

// labelSimilarity 返回标签键值对的 Jaccard 相似度 [0,1]。
func labelSimilarity(a, b map[string]string) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	setA := make(map[string]struct{}, len(a))
	for k, v := range a {
		setA[k+"="+v] = struct{}{}
	}
	inter := 0
	for k, v := range b {
		if _, ok := setA[k+"="+v]; ok {
			inter++
		}
	}
	union := len(setA) + len(b) - inter
	if union == 0 {
		return 1
	}
	return float64(inter) / float64(union)
}

// valueSimilarity 返回指标值向量相似度 [0,1]。
// 欧氏距离经 1/(1+d) 映射到 (0,1]；维度不一致返回 0。
func valueSimilarity(a, b []float64) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	if len(a) != len(b) {
		return 0
	}
	var sum float64
	for i := range a {
		d := a[i] - b[i]
		sum += d * d
	}
	return 1 / (1 + math.Sqrt(sum))
}
