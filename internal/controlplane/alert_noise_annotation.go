// alert_noise_annotation.go — AI-02 告警降噪候选标注（查询面接线）。
//
// 为什么挂查询面而不是聚合/通知路径：
//   - 聚合路径（evaluateAlertsOnce → notifyAlertGroup）的产出直接决定
//     哪些告警落库与外发，在那里改判定字段（哪怕只加 metadata）都会
//     触碰触发/通知行为边界；且 store 侧 proto.Alert 持久化对象并无
//     注释字段，聚合体内加字段会被整条通知链丢弃（死写入）。
//   - 查询面（GET /api/v1/alerts 返回前）是纯只读路径：标注只写在
//     **响应副本**上，store 数据、触发、抑制、通知指纹去重全部不动；
//     AI 关闭时连副本都不做，响应逐字节与既有行为一致。
//
// 候选语义（与 docs/ai-design.md 接线边界一致）：
//   - aiops.ClusterAlerts（DBSCAN 密度聚类）产出候选簇
//     {代表, 关联[], 平均相似度}，标注到簇内每条告警；
//   - alertengine.SimilarDeduplicator（相似度窗口去重）对同一响应
//     窗口内的告警做近似重复判定，仅标注 SimilarDuplicate；
//   - 二者均为只增标注：不改变哪些告警被触发、被抑制、被推送。
//
// 门控：aiops 引擎 Enabled（--aiops-enabled / OPSMESH_AIOPS_ENABLED）。
// 纯函数核不依赖 LLM，故只看 Enabled 总开关，不要求配置模型。

package controlplane

import (
	"context"
	"sort"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/alertengine"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// 候选降噪标注参数（固定默认值，不走配置——先观测候选质量再谈调参）。
const (
	// noiseClusterThreshold DBSCAN 相似度阈值：≥ 该值互为邻居。
	noiseClusterThreshold = 0.8
	// noiseClusterMinPts DBSCAN 核心点最小邻域点数（含自身，算法要求 ≥2）。
	noiseClusterMinPts = 2
	// aiopsSeverityCritical / aiopsSeverityWarning / aiopsSeverityInfo
	// proto.Alert 字符串严重度 → aiops.AlertPoint 数值严重度的映射值。
	aiopsSeverityCritical = 3
	aiopsSeverityWarning  = 2
	aiopsSeverityInfo     = 1
)

// aiNoiseCandidatesEnabled 返回 AI-02 候选降噪标注是否启用：
// aiops 引擎已构造且 Enabled 总开关打开（--aiops-enabled）。
// 测试直构 Server（aiopsEngine 为 nil）时恒 false，向后兼容。
func (s *Server) aiNoiseCandidatesEnabled() bool {
	return s.aiopsEngine != nil && s.aiopsEngine.Stats().Enabled
}

// annotateAlertNoiseCandidates 在告警列表返回前附加 AI-02 候选降噪标注。
//
// 行为约定：
//   - 未启用（aiopsEngine 为 nil 或 Enabled=false）：原样返回输入切片，
//     不拷贝、不改写、零开销——禁用路径与既有行为逐字节一致；
//   - 启用：对输入做**浅拷贝副本**，仅在副本上填充 AICluster 字段，
//     store 返回的原指针与 store 内部状态完全不被触碰；
//   - 聚类/去重内部失败（理论上常量参数不会触发）时退化为无标注
//     返回副本（fail-open，不打断既有查询）。
func (s *Server) annotateAlertNoiseCandidates(ctx context.Context, alerts []*proto.Alert) []*proto.Alert {
	if !s.aiNoiseCandidatesEnabled() || len(alerts) == 0 {
		return alerts
	}

	// 副本隔离：标注只落在响应副本上，store 数据不动。
	out := make([]*proto.Alert, len(alerts))
	for i, a := range alerts {
		if a == nil {
			continue
		}
		cp := *a
		out[i] = &cp
	}

	// 1. DBSCAN 密度聚类候选簇。
	points := alertPointsFromAlerts(alerts)
	groups, err := aiops.ClusterAlerts(points, noiseClusterThreshold, noiseClusterMinPts)
	if err != nil {
		// 候选标注失败不拖垮查询（失败兜底原则）：降级为无标注。
		logx.Warn(ctx, "AI-02 候选降噪聚类失败，降级为无标注", err)
		return out
	}
	for _, g := range groups {
		repID := g.Representative.ID
		related := make([]string, 0, len(g.Related))
		// 簇内全成员 = 代表 + Related。RelatedAlertIDs 的语义是「簇内其他成员」，
		// 代表与成员对称：代表拿到 [Related...]，成员拿到 [代表, Related 除自身]。
		// （先前只回填代表视角的 Related，成员侧恒为空——
		// TestAnnotateAlertNoiseEnabledClusters 的 a2 关联断言踩中。）
		members := make([]string, 0, 1+len(g.Related))
		members = append(members, g.Representative.ID)
		for _, r := range g.Related {
			related = append(related, r.ID)
		}
		members = append(members, related...)
		for i := range out {
			a := out[i]
			if a == nil || a.AlertID != repID && !containsAlertID(related, a.AlertID) {
				continue
			}
			a.AICluster = &proto.AlertAICluster{
				ClusterID:        repID,
				IsRepresentative: a.AlertID == repID,
				RelatedAlertIDs:  relatedExcludeSelf(members, a.AlertID),
				SimilarityScore:  g.SimilarityScore,
			}
		}
	}

	// 2. 相似度窗口去重标注（先到者优先放行；仅标注，不参与通知去重）。
	//    使用 SimilarDeduplicator 默认参数（5min 窗口 / 0.6 阈值）——传 0
	//    回退默认，与告警引擎内语义一致。
	dupFlags := similarDedupeFlags(alerts)
	for i := range out {
		a := out[i]
		if a == nil {
			continue
		}
		if dup, ok := dupFlags[a.AlertID]; ok && dup {
			if a.AICluster == nil {
				a.AICluster = &proto.AlertAICluster{ClusterID: a.AlertID}
			}
			a.AICluster.SimilarDuplicate = true
		}
	}
	return out
}

// alertPointsFromAlerts 把 proto.Alert 列表转换为 aiops.AlertPoint 输入。
// 指标值向量置空（proto.Alert 不携带数值），相似度仅由文本与标签驱动。
func alertPointsFromAlerts(alerts []*proto.Alert) []aiops.AlertPoint {
	points := make([]aiops.AlertPoint, 0, len(alerts))
	for _, a := range alerts {
		if a == nil {
			continue
		}
		points = append(points, aiops.AlertPoint{
			ID: a.AlertID,
			Labels: map[string]string{
				"deviceID": a.DeviceID,
				"severity": a.Severity,
				"metric":   a.Metric,
			},
			FiredAt:  a.CreatedAt,
			Severity: alertSeverityRank(a.Severity),
		})
	}
	return points
}

// alertSeverityRank 字符串严重度映射为数值（critical 最高，用于代表选择）。
func alertSeverityRank(sev string) int {
	switch sev {
	case "critical":
		return aiopsSeverityCritical
	case "warning":
		return aiopsSeverityWarning
	default:
		return aiopsSeverityInfo
	}
}

// similarDedupeFlags 对告警做相似度窗口去重判定，返回 AlertID → 是否判重。
// 按触发时间升序喂入（先到者优先放行），与通知链"第一条放行"语义对齐。
func similarDedupeFlags(alerts []*proto.Alert) map[string]bool {
	events := make([]*alertengine.AlertEvent, 0, len(alerts))
	for _, a := range alerts {
		if a == nil {
			continue
		}
		events = append(events, &alertengine.AlertEvent{
			RuleID:   a.AlertID,
			DeviceID: a.DeviceID,
			Severity: a.Severity,
			Message:  a.Message,
			FiredAt:  a.CreatedAt,
		})
	}
	if len(events) == 0 {
		return nil
	}
	sort.Slice(events, func(i, j int) bool { return events[i].FiredAt.Before(events[j].FiredAt) })
	d := alertengine.NewSimilarDeduplicator(0, 0)
	flags := d.Dedupe(events)
	out := make(map[string]bool, len(events))
	for i, ev := range events {
		out[ev.RuleID] = flags[i]
	}
	return out
}

// containsAlertID 判断 id 是否在列表中。
func containsAlertID(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// relatedExcludeSelf 返回 related 去掉自身后的副本。
func relatedExcludeSelf(related []string, self string) []string {
	out := make([]string, 0, len(related))
	for _, x := range related {
		if x != self {
			out = append(out, x)
		}
	}
	return out
}
