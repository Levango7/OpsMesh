package aiops

// explainability.go 实现 AI-13 AI 安全与治理中「可解释性」
// 与「公平性」（Phase 5 规划项）的纯函数算法核。
//
// 背景：docs/ai-design.md L35 把「可解释性硬约束」列为
// 全局约束——所有 AI 决策（异常判定、根因推荐、容量预测、
// 剧本生成）须产出人读解释与置信度，禁止黑盒决策直接触
// 发生产变更。§可解释性（L1343-1354）按能力逐行列出解释
// 要求：异常检测→Z-Score/均值/标准差；根因推荐→证据链+
// 置信度；优先级预测→特征重要性；容量预测→历史趋势+预测
// 区间；剧本生成→DAG+节点说明；LLM 决策→prompt+思维链。
// §公平性（L1356-1365）要求按设备/租户/时间/告警四维度
// 做分组评估指标差异检测。
//
// 本文件提供确定性的解释与公平性评估核心：统一 Explanation
// 模型承载「决策摘要 + 证据链 + 置信度 + 人读理由」，六类
// Explain* 函数复用既有纯核（PredictPriority / CapacityForecaster
// / RankRootCauses / ValidatePlaybook+SolvePlaybook）产出解释，
// EvaluateFairness 对任意分组评估指标做差异检测。
// controlplane/store 接线与审计落库属于后续工作，本文件不触碰。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入恒定输出。

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// 可解释性与公平性错误。
var (
	// ErrExplainEmpty 解释输入为空（无候选根因/无历史记录/无采样点/空 prompt）。
	ErrExplainEmpty = errors.New("aiops: explainability requires non-empty input")
	// ErrExplainZeroStd 异常解释标准差为零，Z-Score 未定义。
	ErrExplainZeroStd = errors.New("aiops: anomaly explanation requires positive standard deviation")
	// ErrExplainInvalidThreshold 异常判定阈值非法（<= 0）。
	ErrExplainInvalidThreshold = errors.New("aiops: anomaly threshold must be positive")
	// ErrExplainInvalidConfidence 置信度不在 [0,1]。
	ErrExplainInvalidConfidence = errors.New("aiops: confidence must be in [0,1]")
	// ErrExplainInvalidDimension 公平性评估维度不在已知集合内。
	ErrExplainInvalidDimension = errors.New("aiops: fairness dimension must be device, tenant, time or alert")
	// ErrExplainInsufficientGroups 公平性评估至少需要两组。
	ErrExplainInsufficientGroups = errors.New("aiops: fairness requires at least two groups")
	// ErrExplainInvalidTolerance 公平性容忍度为负。
	ErrExplainInvalidTolerance = errors.New("aiops: fairness tolerance must be non-negative")
	// ErrExplainInvalidMetric 分组评估指标越界（须在 [0,1]）。
	ErrExplainInvalidMetric = errors.New("aiops: group metric must be in [0,1]")
	// ErrExplainNegativeCount 分组样本数为负。
	ErrExplainNegativeCount = errors.New("aiops: group count must be non-negative")
)

// Explanation 是统一的 AI 决策解释输出，承载人读解释与
// 置信度，满足可解释性硬约束（L35）。
type Explanation struct {
	// Capability 能力标识（anomaly / rootcause / priority /
	// capacity / playbook / llm）。
	Capability string `json:"capability"`
	// Decision 决策摘要（如预测优先级、根因节点、执行序）。
	Decision string `json:"decision"`
	// Evidence 证据链（人读，按重要性/因果序排列）。
	Evidence []string `json:"evidence"`
	// Confidence 置信度，取值 [0,1]。
	Confidence float64 `json:"confidence"`
	// Reason 完整人读理由（可直接展示给审批人）。
	Reason string `json:"reason"`
}

// ExplainAnomaly 解释一条异常判定：为何该值被判为异常。
//
// 输出 Z-Score / 均值 / 标准差（§可解释性·异常检测行）。
// 置信度由 |Z| 相对阈值的超出程度推导：恰达阈值时 0.5，
// 超出阈值 1 倍及以上时饱和至 1.0；正常判定同理随远离
// 阈值而升高。
//
// 行为约定：
//   - std <= 0 → ErrExplainZeroStd；
//   - threshold <= 0 → ErrExplainInvalidThreshold；
//   - IsAnomaly = |value-mean|/std >= threshold。
func ExplainAnomaly(value, mean, std, threshold float64) (*Explanation, error) {
	if std <= 0 {
		return nil, ErrExplainZeroStd
	}
	if threshold <= 0 {
		return nil, ErrExplainInvalidThreshold
	}
	z := (value - mean) / std
	ratio := math.Abs(z) / threshold
	anomaly := ratio >= 1
	confidence := clamp(0.5+0.5*math.Min(math.Abs(ratio-1), 1), 0.5, 1.0)

	verdict := "正常"
	if anomaly {
		verdict = "异常"
	}
	evidence := []string{
		fmt.Sprintf("样本值 %.4f", value),
		fmt.Sprintf("均值 %.4f", mean),
		fmt.Sprintf("标准差 %.4f", std),
		fmt.Sprintf("Z-Score %.4f", z),
		fmt.Sprintf("阈值 %.2fσ", threshold),
		fmt.Sprintf("判定 %s", verdict),
	}
	reason := fmt.Sprintf(
		"样本值 %.4f 相对均值 %.4f 偏离 %.4f 倍标准差（Z=%.4f），阈值 %.2fσ → 判定%s",
		value, mean, math.Abs(z), z, threshold, verdict,
	)
	if anomaly {
		reason += fmt.Sprintf("；超出阈值 %.2f 倍，置信度 %.4f", ratio-1, confidence)
	} else {
		reason += fmt.Sprintf("；距阈值尚有 %.2f 倍裕度，置信度 %.4f", 1-ratio, confidence)
	}
	return &Explanation{
		Capability: "anomaly",
		Decision:   fmt.Sprintf("异常判定：%s", verdict),
		Evidence:   evidence,
		Confidence: confidence,
		Reason:     reason,
	}, nil
}

// ExplainPriority 解释一条优先级预测：为何此优先级。
//
// 输出特征重要性（§可解释性·优先级预测行）：把五项归一化
// 特征（严重度/告警数/Z 分数/并发告警数/近期变更数）的
// recency 加权贡献归一化为重要性（合计 1.0），并复用
// PredictPriority 得到决策与置信度。
//
// 行为约定：
//   - 空序列 → ErrExplainEmpty（经 PredictPriority 校验
//     转发其 ErrPriorityNoAlerts）；
//   - 非法记录（负计数/非有限 Z/未知严重度）→ 转发
//     PredictPriority 的校验错误。
func ExplainPriority(records []AlertHistoryRecord) (*Explanation, error) {
	if len(records) == 0 {
		return nil, ErrExplainEmpty
	}
	pred, err := PredictPriority(records)
	if err != nil {
		return nil, err
	}

	n := len(records)
	agg := make([]float64, 5)
	names := []string{"严重度", "告警数", "Z 分数", "并发告警数", "近期变更数"}
	weights := []float64{
		priorityWeightSeverity,
		priorityWeightAlertCount,
		priorityWeightZScore,
		priorityWeightConcurrent,
		priorityWeightRecentChange,
	}
	for i, r := range records {
		w := 0.5 + 0.5*float64(i+1)/float64(n)
		sev := severityScore(r.Severity)
		if sev < 0 {
			sev = 0
		}
		countNorm := clamp(float64(r.AlertCount)/priorityMaxAlertCount, 0, 1)
		zNorm := clamp(r.ZScore/priorityMaxZScore, 0, 1)
		concNorm := clamp(float64(r.ConcurrentAlerts)/priorityMaxConcurrent, 0, 1)
		changeNorm := clamp(float64(r.RecentChanges)/priorityMaxRecentChange, 0, 1)
		agg[0] += w * weights[0] * sev
		agg[1] += w * weights[1] * countNorm
		agg[2] += w * weights[2] * zNorm
		agg[3] += w * weights[3] * concNorm
		agg[4] += w * weights[4] * changeNorm
	}
	total := agg[0] + agg[1] + agg[2] + agg[3] + agg[4]
	importance := make([]float64, 5)
	for i := range importance {
		if total > 0 {
			importance[i] = agg[i] / total
		} else {
			importance[i] = 1.0 / float64(len(importance))
		}
	}

	evidence := make([]string, 0, 5)
	for i, name := range names {
		evidence = append(evidence, fmt.Sprintf("特征重要性 %s: %.4f", name, importance[i]))
	}
	reason := fmt.Sprintf(
		"%d 条历史告警预测优先级 %s（得分 %.4f，置信度 %.4f）；特征重要性合计 1.0",
		pred.SampleCount, pred.Priority, pred.Score, pred.Confidence,
	)
	return &Explanation{
		Capability: "priority",
		Decision:   fmt.Sprintf("优先级预测：%s（得分 %.4f）", pred.Priority, pred.Score),
		Evidence:   evidence,
		Confidence: pred.Confidence,
		Reason:     reason,
	}, nil
}

// ExplainCapacity 解释一条容量预测：预测依据。
//
// 输出历史趋势 + 预测区间（§可解释性·容量预测行）：复用
// CapacityForecaster 的斜率、95% 预测区间与依据解释。
//
// 行为约定：
//   - 空序列/非法采样/horizon 不晚于最后采样点 → 转发
//     CapacityForecaster 的校验错误。
func ExplainCapacity(samples []MetricSample, metric string, horizon time.Time) (*Explanation, error) {
	if len(samples) == 0 {
		return nil, ErrExplainEmpty
	}
	fc, err := CapacityForecaster(samples, metric, horizon)
	if err != nil {
		return nil, err
	}
	evidence := []string{
		fmt.Sprintf("历史趋势：斜率 %+.4f/天（%d 个采样点）", fc.SlopePerDay, fc.SampleCount),
		fmt.Sprintf("预测区间：%.4f ~ %.4f（95%%）", fc.LowerBound, fc.UpperBound),
		fmt.Sprintf("预测值：%.4f @ %s", fc.PredictedValue, fc.Horizon.Format(time.RFC3339)),
	}
	return &Explanation{
		Capability: "capacity",
		Decision:   fmt.Sprintf("容量预测：%s = %.4f", metric, fc.PredictedValue),
		Evidence:   evidence,
		Confidence: fc.Confidence,
		Reason:     fc.Basis,
	}, nil
}

// ExplainRootCause 解释一条根因推荐：为何推荐此根因。
//
// 输出证据链 + 置信度（§可解释性·根因推荐行）：取
// RankRootCauses 排序后的首位候选，以最短因果路径作为
// 证据链，以其 Confidence 作为置信度。
//
// 行为约定：
//   - 空候选列表 → ErrExplainEmpty。
func ExplainRootCause(candidates []RootCauseCandidate) (*Explanation, error) {
	if len(candidates) == 0 {
		return nil, ErrExplainEmpty
	}
	top := candidates[0]
	chain := append([]string{}, top.Path...)
	if chain == nil {
		chain = []string{top.Node}
	}
	evidence := []string{
		fmt.Sprintf("证据链：%s", strings.Join(chain, " → ")),
		fmt.Sprintf("传播代价：%.4f", top.PathCost),
		fmt.Sprintf("解释症状数：%d", top.Explains),
	}
	reason := fmt.Sprintf(
		"推荐根因 %s（嫌疑度 %.4f）：沿因果路径 %s 传播代价 %.4f，可解释 %d 个症状；置信度 %.4f",
		top.Node, top.Score, strings.Join(chain, " → "), top.PathCost, top.Explains, top.Confidence,
	)
	return &Explanation{
		Capability: "rootcause",
		Decision:   fmt.Sprintf("根因候选：%s", top.Node),
		Evidence:   evidence,
		Confidence: top.Confidence,
		Reason:     reason,
	}, nil
}

// ExplainPlaybook 解释一个剧本：剧本逻辑。
//
// 输出 DAG + 节点说明（§可解释性·剧本生成行）：复用
// ValidatePlaybook 校验与 SolvePlaybook 求确定性执行序，
// 逐节点给出动作/命令/依赖/风险/回滚标记说明。
//
// 行为约定：
//   - 非法剧本 → 转发 ValidatePlaybook 的校验错误；
//   - 约束不可满足 → 转发 ErrPlaybookUnsatisfiable。
func ExplainPlaybook(pb *Playbook) (*Explanation, error) {
	if pb == nil || len(pb.Steps) == 0 {
		return nil, ErrExplainEmpty
	}
	if err := ValidatePlaybook(pb); err != nil {
		return nil, err
	}
	order, err := SolvePlaybook(pb, PlaybookConstraints{})
	if err != nil {
		return nil, err
	}

	byID := make(map[string]PlaybookStep, len(pb.Steps))
	for _, s := range pb.Steps {
		byID[s.ID] = s
	}
	evidence := make([]string, 0, len(order)+1)
	evidence = append(evidence, fmt.Sprintf("DAG 执行序：%s", strings.Join(order, " → ")))
	for _, id := range order {
		s := byID[id]
		nodeDesc := fmt.Sprintf("节点 %s（%s）", s.ID, s.Name)
		if s.Action != "" {
			nodeDesc += fmt.Sprintf(" 动作=%s", s.Action)
		}
		if s.Command != "" {
			nodeDesc += fmt.Sprintf(" 命令=%q", s.Command)
		}
		if len(s.DependsOn) > 0 {
			nodeDesc += fmt.Sprintf(" 依赖=[%s]", strings.Join(s.DependsOn, ","))
		}
		nodeDesc += fmt.Sprintf(" 风险=%s", s.Risk)
		if s.IsRollback {
			nodeDesc += " 回滚节点"
		}
		evidence = append(evidence, nodeDesc)
	}
	reason := fmt.Sprintf(
		"剧本 %s 含 %d 个节点，确定性拓扑执行序为 %s；逐节点动作/命令/依赖/风险见证据链",
		pb.Name, len(pb.Steps), strings.Join(order, " → "),
	)
	return &Explanation{
		Capability: "playbook",
		Decision:   fmt.Sprintf("剧本执行序：%s", strings.Join(order, " → ")),
		Evidence:   evidence,
		Confidence: 1.0,
		Reason:     reason,
	}, nil
}

// ExplainLLM 解释一条 LLM 决策：LLM 推理过程。
//
// 输出 prompt + 思维链（§可解释性·LLM 决策行）。本函数
// 只是把外部 LLM 调用产出的 prompt 与思维链打包成结构化
// 解释，不发起任何推理（LLM 本身属 AI-08 非纯核范围）。
//
// 行为约定：
//   - 空 prompt → ErrExplainEmpty；
//   - confidence 不在 [0,1] → ErrExplainInvalidConfidence。
func ExplainLLM(prompt, chainOfThought string, confidence float64) (*Explanation, error) {
	if prompt == "" {
		return nil, ErrExplainEmpty
	}
	if confidence < 0 || confidence > 1 {
		return nil, ErrExplainInvalidConfidence
	}
	evidence := []string{
		fmt.Sprintf("prompt：%s", prompt),
	}
	if chainOfThought != "" {
		evidence = append(evidence, fmt.Sprintf("思维链：%s", chainOfThought))
	}
	reason := fmt.Sprintf("LLM 决策由 prompt 与思维链共同支撑；置信度 %.4f", confidence)
	return &Explanation{
		Capability: "llm",
		Decision:   "LLM 决策",
		Evidence:   evidence,
		Confidence: confidence,
		Reason:     reason,
	}, nil
}

// GroupMetric 是一个分组的评估指标值与样本量。
type GroupMetric struct {
	// Group 分组标识（设备/租户/时段/告警来源）。
	Group string
	// Value 评估指标值（须在 [0,1]，如精确率/召回率/F1）。
	Value float64
	// Count 该分组样本量。
	Count int
}

// FairnessReport 是公平性分组评估差异报告。
type FairnessReport struct {
	// Dimension 评估维度（device/tenant/time/alert）。
	Dimension string `json:"dimension"`
	// Groups 参与评估的分组（按 Group 字典序）。
	Groups []GroupMetric `json:"groups"`
	// MaxDiff 分组指标最大差（max-min）。
	MaxDiff float64 `json:"maxDiff"`
	// Ratio 奇偶比（min/max），max>0；全零时为 1。
	Ratio float64 `json:"ratio"`
	// Disparity 是否存在可察觉差异（MaxDiff > tolerance）。
	Disparity bool `json:"disparity"`
}

// EvaluateFairness 按指定维度做分组评估指标差异检测
// （§公平性：设备/租户/时间/告警四维度，分组评估指标差异）。
//
// 奇偶比（min/max）越接近 1 越公平；最大差超过容忍度即
// 判为存在差异。
//
// 行为约定：
//   - 维度不在 {device, tenant, time, alert} →
//     ErrExplainInvalidDimension；
//   - 分组数 < 2 → ErrExplainInsufficientGroups；
//   - tolerance < 0 → ErrExplainInvalidTolerance；
//   - 任一分组 Value 不在 [0,1] → ErrExplainInvalidMetric；
//   - 任一分组 Count < 0 → ErrExplainNegativeCount。
func EvaluateFairness(dimension string, groups []GroupMetric, tolerance float64) (*FairnessReport, error) {
	switch dimension {
	case "device", "tenant", "time", "alert":
	default:
		return nil, ErrExplainInvalidDimension
	}
	if len(groups) < 2 {
		return nil, ErrExplainInsufficientGroups
	}
	if tolerance < 0 {
		return nil, ErrExplainInvalidTolerance
	}
	for _, g := range groups {
		if g.Value < 0 || g.Value > 1 || math.IsNaN(g.Value) || math.IsInf(g.Value, 0) {
			return nil, ErrExplainInvalidMetric
		}
		if g.Count < 0 {
			return nil, ErrExplainNegativeCount
		}
	}

	sorted := append([]GroupMetric(nil), groups...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Group < sorted[j].Group })

	lo, hi := sorted[0].Value, sorted[0].Value
	for _, g := range sorted[1:] {
		if g.Value < lo {
			lo = g.Value
		}
		if g.Value > hi {
			hi = g.Value
		}
	}
	maxDiff := hi - lo
	ratio := 1.0
	if hi > 0 {
		ratio = lo / hi
	}
	return &FairnessReport{
		Dimension: dimension,
		Groups:    sorted,
		MaxDiff:   maxDiff,
		Ratio:     ratio,
		Disparity: maxDiff > tolerance,
	}, nil
}
