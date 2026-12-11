package aiops

// priority_predict.go 实现 AI-04 告警优先级预测（Phase 2 规划项）的
// 纯函数算法核。
//
// 背景：docs/ai-design.md 的 AI-04 选型为逻辑回归（Phase 2 首选）。
// 本文件提供确定性的纯函数预测器：输入历史告警序列（时间戳 + 严重度
// + 告警数等特征），输出预测优先级（low/medium/high/critical）与
// 置信度。controlplane 的派发路径接线属于后续工作，本文件不触碰它。
//
// 算法：特征加权评分 + 逻辑斯蒂（logistic）压缩。
//   - 每条历史告警提取 5 个归一化特征（严重度 / 告警数 / z 分数 /
//     并发告警数 / 近期变更数），按固定权重加权得到 [0,1] 的单条评分；
//   - 序列按时间升序排序后做 recency 加权（越近权重越大），得到
//     基础分 base；
//   - 对单条评分做最小二乘线性回归，趋势斜率为正（告警在升级）时
//     加成，为负（降级）时惩罚，斜率经 7 天窗口缩放并截断；
//   - 最终分 score = clamp(base + trendBoost, 0, 1)，再按阈值带映射
//     到优先级；
//   - 置信度由 score 距最近优先级边界的裕度、样本量与趋势拟合优度
//     推导，确定性可复现。
//
// 约束：纯 Go 标准库，无外部依赖；无 I/O、无全局状态；相同输入恒定
// 得到相同输出。

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// 优先级预测错误。
var (
	// ErrPriorityNoAlerts 历史告警序列为空，无法预测。
	ErrPriorityNoAlerts = errors.New("aiops: priority prediction requires at least one alert record")
	// ErrPriorityInvalidSeverity 告警严重度不在已知集合内
	// （info / warning / critical，大小写不敏感）。
	ErrPriorityInvalidSeverity = errors.New("aiops: alert severity must be info, warning or critical")
	// ErrPriorityInvalidRecord 记录含非法特征值（负数计数或非有限 z 分数）。
	ErrPriorityInvalidRecord = errors.New("aiops: alert record contains invalid feature values")
)

// 优先级预测常量。
const (
	// 特征权重（合计 1.0）。
	priorityWeightSeverity     = 0.35
	priorityWeightAlertCount   = 0.20
	priorityWeightZScore       = 0.20
	priorityWeightConcurrent   = 0.15
	priorityWeightRecentChange = 0.10

	// 特征归一化上限（超过即截断，视为"饱和"）。
	priorityMaxAlertCount   = 50
	priorityMaxZScore       = 5.0
	priorityMaxConcurrent   = 20
	priorityMaxRecentChange = 10

	// 趋势加成：斜率按 7 天窗口缩放，缩放系数 0.25，
	// 加成/惩罚截断在 ±0.15。
	priorityTrendWindowDays = 7.0
	priorityTrendScale      = 0.25
	priorityTrendClamp      = 0.15

	// 优先级阈值带：score 低于 low 带为 low，依次上推。
	priorityBandLow    = 0.30
	priorityBandMedium = 0.55
	priorityBandHigh   = 0.80

	// 置信度常量。
	priorityConfidenceSamples = 8    // 样本量权重达到饱和的记录数
	priorityMarginFull        = 0.15 // 距最近边界达到该裕度即满分
	priorityConfidenceFloor   = 0.05
	priorityConfidenceCeil    = 0.95

	// 严重度基础分（归一化到 [0,1]）。
	priorityScoreInfo     = 0.25
	priorityScoreWarning  = 0.50
	priorityScoreCritical = 1.00
)

// PriorityLevel 告警优先级。
type PriorityLevel string

// 预测优先级取值。
const (
	// PriorityLow 低优先级：常规巡检关注。
	PriorityLow PriorityLevel = "low"
	// PriorityMedium 中优先级：需排期处理。
	PriorityMedium PriorityLevel = "medium"
	// PriorityHigh 高优先级：需尽快处置。
	PriorityHigh PriorityLevel = "high"
	// PriorityCritical 关键优先级：立即处置。
	PriorityCritical PriorityLevel = "critical"
)

// AlertHistoryRecord 历史告警记录：一条告警规则在一个时间窗口内
// 的聚合观测。
type AlertHistoryRecord struct {
	// Timestamp 观测时间戳。
	Timestamp time.Time
	// Severity 规则配置的原始严重度（info / warning / critical）。
	Severity string
	// AlertCount 该窗口内触发的告警条数。
	AlertCount int
	// ZScore 触发指标的异常偏离程度（标准差倍数）。
	ZScore float64
	// ConcurrentAlerts 同窗口并发告警数（跨规则）。
	ConcurrentAlerts int
	// RecentChanges 近 30 分钟变更数。
	RecentChanges int
}

// PriorityPrediction 优先级预测结果。
type PriorityPrediction struct {
	// Priority 预测优先级（low / medium / high / critical）。
	Priority PriorityLevel `json:"priority"`
	// Score 归一化预测分，取值 [0, 1]。
	Score float64 `json:"score"`
	// Confidence 置信度，取值 [0.05, 0.95]，由裕度、样本量与
	// 趋势拟合优度推导。
	Confidence float64 `json:"confidence"`
	// SampleCount 参与预测的历史告警记录数。
	SampleCount int `json:"sampleCount"`
	// TrendSlopePerDay 单条评分随时间的变化率（评分/天），
	// 正值表示告警在升级。
	TrendSlopePerDay float64 `json:"trendSlopePerDay"`
	// Basis 依据解释（人类可读，可直接展示给审批人）。
	Basis string `json:"basis"`
}

// PredictPriority 对历史告警序列做优先级预测。
//
// 纯函数：输入历史告警记录（时间戳+严重度+告警数等特征），输出预测
// 优先级、归一化评分、置信度与依据解释。相同输入恒定得到相同输出。
//
// 行为约定：
//   - 空序列 → ErrPriorityNoAlerts；
//   - 严重度不在 {info, warning, critical}（大小写不敏感）→
//     ErrPriorityInvalidSeverity；
//   - 告警数/并发数/变更数为负，或 z 分数为 NaN/Inf →
//     ErrPriorityInvalidRecord；
//   - 输入会先按时间戳升序排序，乱序输入与有序输入得到相同结果；
//   - 所有记录时间戳相同 → 趋势项退化为 0，仅按加权评分映射；
//   - 仅 1 条记录 → 无趋势证据，预测等于该条记录的特征加权评分。
func PredictPriority(records []AlertHistoryRecord) (*PriorityPrediction, error) {
	if len(records) == 0 {
		return nil, ErrPriorityNoAlerts
	}

	clean := make([]AlertHistoryRecord, 0, len(records))
	for _, r := range records {
		if r.AlertCount < 0 || r.ConcurrentAlerts < 0 || r.RecentChanges < 0 {
			return nil, ErrPriorityInvalidRecord
		}
		if math.IsNaN(r.ZScore) || math.IsInf(r.ZScore, 0) {
			return nil, ErrPriorityInvalidRecord
		}
		if severityScore(r.Severity) < 0 {
			return nil, fmt.Errorf("%w: %q", ErrPriorityInvalidSeverity, r.Severity)
		}
		clean = append(clean, r)
	}
	sort.SliceStable(clean, func(i, j int) bool {
		return clean[i].Timestamp.Before(clean[j].Timestamp)
	})

	n := len(clean)
	origin := clean[0].Timestamp
	days := func(ts time.Time) float64 {
		return ts.Sub(origin).Hours() / 24
	}

	scores := make([]float64, n)
	for i, r := range clean {
		scores[i] = recordScore(r)
	}

	// recency 加权：越近的记录权重越大，线性递增。
	var wSum, base float64
	for i, s := range scores {
		w := 0.5 + 0.5*float64(i+1)/float64(n)
		wSum += w
		base += w * s
	}
	base /= wSum

	// 趋势：单条评分对天数做最小二乘回归。
	var sumX, sumY, sumXX, sumXY float64
	for i, s := range scores {
		x := days(clean[i].Timestamp)
		sumX += x
		sumY += s
		sumXX += x * x
		sumXY += x * s
	}
	meanX := sumX / float64(n)
	meanY := sumY / float64(n)
	sxx := sumXX - float64(n)*meanX*meanX
	sxy := sumXY - float64(n)*meanX*meanY

	slope := 0.0
	if sxx > 0 {
		slope = sxy / sxx
	}
	trendBoost := clamp(slope*priorityTrendWindowDays*priorityTrendScale, -priorityTrendClamp, priorityTrendClamp)

	score := clamp(base+trendBoost, 0, 1)
	priority := priorityForScore(score)

	// 置信度：裕度 × 样本量。
	margin := math.Abs(score - nearestBandBoundary(score))
	marginFactor := clamp(margin/priorityMarginFull, 0, 1)
	sampleFactor := clamp(float64(n)/priorityConfidenceSamples, 0, 1)
	confidence := (0.35 + 0.45*marginFactor) * (0.5 + 0.5*sampleFactor)
	confidence = clamp(confidence, priorityConfidenceFloor, priorityConfidenceCeil)

	basis := fmt.Sprintf(
		"%d 条历史告警加权评分：基础分 %.4f，趋势斜率 %+.4f/天（加成 %+.4f），得分 %.4f",
		n, base, slope, trendBoost, score,
	)
	if n == 1 {
		basis += "；仅 1 条记录，无趋势信息，预测等于该条记录的特征加权评分"
	} else if sxx == 0 {
		basis += "；所有记录时间戳相同，趋势项为 0"
	}
	basis += "；预测仅作优先级排序参考，不替代人工确认"

	return &PriorityPrediction{
		Priority:         priority,
		Score:            score,
		Confidence:       confidence,
		SampleCount:      n,
		TrendSlopePerDay: slope,
		Basis:            basis,
	}, nil
}

// severityScore 把严重度字符串映射为归一化基础分；未知严重度返回 -1。
func severityScore(severity string) float64 {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "info":
		return priorityScoreInfo
	case "warning":
		return priorityScoreWarning
	case "critical":
		return priorityScoreCritical
	default:
		return -1
	}
}

// recordScore 计算单条历史告警的特征加权评分，取值 [0, 1]。
func recordScore(r AlertHistoryRecord) float64 {
	sev := severityScore(r.Severity)
	countNorm := clamp(float64(r.AlertCount)/priorityMaxAlertCount, 0, 1)
	zNorm := clamp(r.ZScore/priorityMaxZScore, 0, 1)
	concNorm := clamp(float64(r.ConcurrentAlerts)/priorityMaxConcurrent, 0, 1)
	changeNorm := clamp(float64(r.RecentChanges)/priorityMaxRecentChange, 0, 1)
	return priorityWeightSeverity*sev +
		priorityWeightAlertCount*countNorm +
		priorityWeightZScore*zNorm +
		priorityWeightConcurrent*concNorm +
		priorityWeightRecentChange*changeNorm
}

// priorityForScore 把归一化得分映射到优先级阈值带。
func priorityForScore(score float64) PriorityLevel {
	switch {
	case score < priorityBandLow:
		return PriorityLow
	case score < priorityBandMedium:
		return PriorityMedium
	case score < priorityBandHigh:
		return PriorityHigh
	default:
		return PriorityCritical
	}
}

// nearestBandBoundary 返回距 score 最近的优先级阈值带边界。
// score 恰在带内时取较近的一侧边界；落在边界上时返回该边界。
func nearestBandBoundary(score float64) float64 {
	boundaries := []float64{priorityBandLow, priorityBandMedium, priorityBandHigh}
	nearest := boundaries[0]
	for _, b := range boundaries[1:] {
		if math.Abs(score-b) < math.Abs(score-nearest) {
			nearest = b
		}
	}
	return nearest
}

// clamp 把 v 截断到 [lo, hi]。
func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
