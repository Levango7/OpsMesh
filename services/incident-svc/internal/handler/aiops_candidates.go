// aiops_candidates.go — AI-03 根因推荐 + AI-04 优先级预测 + AI-06 RCA 证据
// 融合的 incident 查询面候选接线。
//
// 为什么挂 incident-svc 查询面而不是写入既有 incident 路径：
//   - incident 的创建（createIncident/IngestAlert）、分级（IngestAlert 的
//     ShouldEscalate 只升不降链）与状态机（UpdateStatus）直接决定落库数据，
//     在那里改判定字段（哪怕只加标注）都会触碰触发/升级/状态迁移行为边界；
//   - 查询面（GET /api/v1/incidents[/] 返回前）是纯只读路径：标注只写在
//     **响应副本**上，store 返回的原指针与内部状态完全不动；AI 关闭时连
//     副本都不做，响应逐字节与既有行为一致。
//
// 候选语义（与 docs/ai-design.md 接线边界一致）：
//   - AI-03 aiops.RankRootCauses（拓扑最短路径 + 因果方向）：候选根因。
//     cmdb.CiStore 在 incident-svc 不可达（独立微服务，未接线 CI 拓扑源），
//     图输入暂为 nil 并如实标注 rootCauseAvailable=false；incidentCausalGraph
//     是未来接 cmdb 拓扑的唯一扩展点（届时本文件其余逻辑零改动）。
//   - AI-04 aiops.PredictPriority（特征加权 + 趋势）：预测优先级候选字段，
//     只标注不写真实 Severity；单条历史记录由 incident 自带字段组装
//     （Severity 按固定映射表折算 + AlertIDs 计数），不硬造数据。
//   - AI-06 aiops.FuseEvidence（四源加权融合）：最小证据集 = incident 自带
//     DeviceIDs × 指标源（累计告警数归一化），evidenceCoverage 如实标注
//     topology/log/change 缺源，不硬造假数据。
//
// 门控：OPSMESH_AIOPS_ENABLED（与控制面 --aiops-enabled 的 env 同名，跨服务
// 统一开关）。纯函数核不依赖 LLM，只看该开关。
package handler

import (
	"context"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/models"
)

// 候选标注参数（固定默认值，不走配置——先观测候选质量再谈调参）。
const (
	// aiRootCauseTopK / aiFusedTopK 候选根因 Top-K 上限。
	aiRootCauseTopK = 3
	aiFusedTopK     = 3
	// aiEvidenceMetricCap 指标源怀疑度归一化上限：累计告警数达到该值记
	// 满分 1.0（镜像 aiops 优先级预测的 priorityMaxAlertCount=50 口径）。
	aiEvidenceMetricCap = 50.0
)

// SetAIOpsEnabled 设置 AI 候选标注总开关（OPSMESH_AIOPS_ENABLED）。
// 缺省 false：未显式开启时所有标注入口原样返回，行为与接线前逐字节一致。
func (h *Handler) SetAIOpsEnabled(v bool) { h.aiopsEnabled = v }

// aiIncidentCandidatesEnabled 返回 AI 候选标注是否启用。
func (h *Handler) aiIncidentCandidatesEnabled() bool { return h.aiopsEnabled }

// annotateIncidentAICandidates 在 incident 列表/详情返回前附加
// AI-03/AI-04/AI-06 候选标注。
//
// 行为约定：
//   - 未启用：原样返回输入切片，不拷贝、不改写、零开销——禁用路径与
//     既有行为逐字节一致；
//   - 启用：对输入做**浅拷贝副本**，仅在副本上填充 AICandidates 字段，
//     store 返回的原指针与 store 内部状态完全不被触碰（共享的
//     AlertIDs/DeviceIDs/Tags 只读，无写风险）；
//   - 单个算法核内部失败时退化为该子项无标注（fail-open，不打断既有
//     查询），其余子项照常标注。
func (h *Handler) annotateIncidentAICandidates(ctx context.Context, incidents []*models.Incident) []*models.Incident {
	if !h.aiIncidentCandidatesEnabled() || len(incidents) == 0 {
		return incidents
	}

	// 副本隔离：标注只落在响应副本上，store 数据不动。
	out := make([]*models.Incident, len(incidents))
	for i, inc := range incidents {
		if inc == nil {
			out[i] = inc
			continue
		}
		cp := *inc
		h.annotateOneIncident(ctx, &cp)
		out[i] = &cp
	}
	return out
}

// annotateOneIncident 为单个响应副本填充 AI 候选标注（只增 AICandidates）。
func (h *Handler) annotateOneIncident(ctx context.Context, inc *models.Incident) {
	ai := &models.IncidentAICandidates{}

	// ── AI-03：候选根因推荐 ──
	g := incidentCausalGraph(inc)
	if g == nil {
		// cmdb 拓扑在 incident-svc 不可达：保持 nil 图输入并注明，
		// 不硬造拓扑（诚实缺源优于伪候选）。
		ai.RootCauseAvailable = false
		ai.RootCauseNote = "cmdb topology unavailable in incident-svc: CausalGraph input nil, RankRootCauses skipped"
	} else {
		cands, err := rootCauseCandidatesFromGraph(g, inc.DeviceIDs)
		if err != nil {
			// 候选标注失败不拖垮查询（失败兜底原则）：降级为无候选。
			logx.Warn(ctx, "AI-03 候选根因推荐失败，降级为无候选", "incidentID", inc.ID, "error", err)
		} else {
			ai.RootCauseAvailable = true
			ai.RootCauses = cands
		}
	}

	// ── AI-04：优先级预测候选 ──
	if hist := priorityHistoryFromIncident(inc); hist != nil {
		if pred, err := aiops.PredictPriority(hist); err != nil {
			logx.Warn(ctx, "AI-04 优先级预测失败，降级为无标注", "incidentID", inc.ID, "error", err)
		} else {
			ai.PredictedPriority = string(pred.Priority)
			ai.PredictedPriorityScore = pred.Score
			ai.PredictedPriorityConfidence = pred.Confidence
			ai.PredictedPriorityBasis = pred.Basis
		}
	}

	// ── AI-06：多源证据融合候选 ──
	if ev := evidenceFromIncident(inc); len(ev) > 0 {
		fused, err := aiops.FuseEvidence(ev, nil, aiFusedTopK)
		if err != nil {
			logx.Warn(ctx, "AI-06 证据融合失败，降级为无标注", "incidentID", inc.ID, "error", err)
		} else {
			out := make([]models.IncidentFusedCandidate, 0, len(fused))
			for _, c := range fused {
				srcs := make([]string, 0, len(c.Sources))
				for _, s := range c.Sources {
					srcs = append(srcs, string(s))
				}
				out = append(out, models.IncidentFusedCandidate{
					Node:       c.Node,
					Score:      c.Score,
					Confidence: c.Confidence,
					Sources:    srcs,
				})
			}
			ai.EvidenceCoverage = evidenceCoverageFromIncident(inc)
			ai.FusedRootCauses = out
		}
	}

	inc.AICandidates = ai
}

// incidentCausalGraph 为 AI-03 构建因果图（cmdb CI 拓扑 → CausalGraph）。
//
// 现状：incident-svc 是独立微服务，未接线 cmdb.CiStore（也无到 device-svc
// cmdb 面的 HTTP 客户端），拿不到 CI 关系拓扑——保持返回 nil，由调用方
// 如实标注 rootCauseAvailable=false。这是本能力接通真实拓扑的**唯一扩展点**：
// 未来在此把 incident.DeviceIDs 映射到 CI、经 cmdb.CiStore.GetCIRelations
// 展开为 cause→effect 边即可，其余标注逻辑零改动。
func incidentCausalGraph(_ *models.Incident) *aiops.CausalGraph {
	return nil
}

// rootCauseCandidatesFromGraph 用真实因果图跑 aiops.RankRootCauses 并映射为
// 线上形状（nil 输入防御 + Path 非 nil 化，保证 JSON 稳定）。
func rootCauseCandidatesFromGraph(g *aiops.CausalGraph, symptoms []string) ([]models.IncidentRootCauseCandidate, error) {
	if g == nil || len(symptoms) == 0 {
		return nil, aiops.ErrRootCauseEmptySymptoms
	}
	ranked, err := aiops.RankRootCauses(g, symptoms, nil, aiRootCauseTopK)
	if err != nil {
		return nil, err
	}
	out := make([]models.IncidentRootCauseCandidate, 0, len(ranked))
	for _, c := range ranked {
		path := c.Path
		if path == nil {
			path = []string{}
		}
		out = append(out, models.IncidentRootCauseCandidate{
			Node:       c.Node,
			Score:      c.Score,
			Confidence: c.Confidence,
			Explains:   c.Explains,
			Path:       path,
		})
	}
	return out, nil
}

// priorityHistoryFromIncident 用 incident 自带字段组装 AI-04 的最小历史记录
// （单条）：Severity 按固定映射表折算到算法核的 {info,warning,critical} 词汇，
// AlertCount 取累计告警数；z 分数/并发/变更等 incident-svc 不持有的特征
// 置 0（缺证据 ≠ 伪造证据）。时间戳取 OccurredAt（最早故障时刻），缺省
// DetectedAt；两者皆零时返回 nil（无法定时间轴 → 不预测，不拿 Now 造数据）。
func priorityHistoryFromIncident(inc *models.Incident) []aiops.AlertHistoryRecord {
	if inc == nil {
		return nil
	}
	ts := inc.DetectedAt
	if inc.OccurredAt != nil && !inc.OccurredAt.IsZero() {
		ts = *inc.OccurredAt
	}
	if ts.IsZero() {
		return nil
	}
	sev := incidentSeverityToAI(inc.Severity)
	if sev == "" {
		// 未知严重度：算法核会拒绝该记录，与其报错不如不预测。
		return nil
	}
	return []aiops.AlertHistoryRecord{{
		Timestamp:  ts,
		Severity:   sev,
		AlertCount: len(inc.AlertIDs),
	}}
}

// incidentSeverityToAI 把 incident 五级严重度折算到 aiops.PredictPriority
// 的三档词汇（{info, warning, critical}，大小写不敏感）。固定映射表：
// critical→critical；high/medium→warning；low/info→info；未知→""（不预测）。
func incidentSeverityToAI(s models.Severity) string {
	switch s {
	case models.SeverityCritical:
		return "critical"
	case models.SeverityHigh, models.SeverityMedium:
		return "warning"
	case models.SeverityLow, models.SeverityInfo:
		return "info"
	default:
		return ""
	}
}

// evidenceFromIncident 用 incident 自带字段组装 AI-06 的最小证据集：
// 候选节点 = DeviceIDs，唯一可组装的证据源 = 指标源（incident 由指标告警
// 聚合而来，累计告警数是真实的指标异常强度代理），分值 = 累计告警数 /
// aiEvidenceMetricCap 截断到 [0,1]。topology/log/change 三源在 incident-svc
// 不可得，不进证据集（缺源由 evidenceCoverage 如实标注，不硬造分值）。
func evidenceFromIncident(inc *models.Incident) []aiops.Evidence {
	if inc == nil || len(inc.DeviceIDs) == 0 {
		return nil
	}
	n := float64(len(inc.AlertIDs))
	if n > aiEvidenceMetricCap {
		n = aiEvidenceMetricCap
	}
	score := n / aiEvidenceMetricCap
	ev := make([]aiops.Evidence, 0, len(inc.DeviceIDs))
	for _, d := range inc.DeviceIDs {
		if d == "" {
			continue
		}
		ev = append(ev, aiops.Evidence{Node: d, Source: aiops.SourceMetric, Score: score})
	}
	return ev
}

// evidenceCoverageFromIncident 如实标注各证据源是否参与融合：
// incident-svc 自带字段只能组装 metric 源；topology/log/change 恒缺。
func evidenceCoverageFromIncident(_ *models.Incident) map[string]bool {
	return map[string]bool{
		string(aiops.SourceTopology): false,
		string(aiops.SourceLog):      false,
		string(aiops.SourceMetric):   true,
		string(aiops.SourceChange):   false,
	}
}
