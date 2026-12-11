// 抑制规则自动生成（AI-05 Phase 2 算法核）。
//
// 为什么有这个文件：alertengine 的抑制规则目前需运维手工配置
// （--inhibit-rules-file）。AI-05 旨在从历史告警序列中自动学习
// 「根因告警活跃时抑制其派生告警」的规则。
//
// 本文件只实现纯函数算法核：频繁项集挖掘 + 关联规则生成 +
// 时序因果方向判定 + 规则转换。生成的 InhibitRule 仅为候选，
// 不落库、不生效，须人工审核确认后才进入抑制器（人在回路）。
//
// 纯函数组件：无 I/O、无全局状态、不修改输入；输出确定性
// （相同输入必然得到相同输出，与输入顺序无关）。

package alertengine

import (
	"fmt"
	"sort"
	"time"
)

// 频繁项集挖掘与关联规则的默认阈值。
const (
	// inhibitGenDefaultSupport 默认最小支持度（事务占比）。
	inhibitGenDefaultSupport = 0.1
	// inhibitGenDefaultConfidence 默认最小置信度。
	inhibitGenDefaultConfidence = 0.8
)

// InhibitGenConfig 抑制规则自动生成配置。
type InhibitGenConfig struct {
	// MinSupport 频繁项集最小支持度（[0,1]，共现事务数/总事务数）。
	// <=0 或 >1 时回退默认 0.1。
	MinSupport float64

	// MinConfidence 关联规则最小置信度（[0,1]）。
	// <=0 或 >1 时回退默认 0.8。
	MinConfidence float64
}

// normalized 规范化配置：非法阈值回退默认值，避免除零与空结果抖动。
func (c InhibitGenConfig) normalized() InhibitGenConfig {
	if c.MinSupport <= 0 || c.MinSupport > 1 {
		c.MinSupport = inhibitGenDefaultSupport
	}
	if c.MinConfidence <= 0 || c.MinConfidence > 1 {
		c.MinConfidence = inhibitGenDefaultConfidence
	}
	return c
}

// inhibitGenItem 事务内单个告警项的聚合信息。
type inhibitGenItem struct {
	ruleID   string    // 规则 ID（项的标识）
	severity string    // 严重度（取该事务内最早触发的严重度）
	firstAt  time.Time // 事务内最早触发时刻
}

// GenerateInhibitRules 从历史告警序列挖掘候选抑制规则（AI-05 算法核）。
//
// 算法（对应 ai-design 4.5.2 的步骤 1~4）：
//  1. 事务划分：以 deviceID 为事务，同一设备上触发的规则集合为项集；
//     告警项按 ruleID 标识，严重度随项携带。
//  2. 频繁项集挖掘：统计规则对 {A,B} 的共现支持度，保留
//     support >= MinSupport 的对（Apriori 风格的 2-项集挖掘）。
//  3. 关联规则生成 + 因果方向判定：对每个频繁对计算双向置信度，
//     保留 confidence >= MinConfidence 的方向；方向由时序优先
//     （同一事务内先触发的一方为根因 source）判定，同时刻共现
//     无法定时按规则 ID 字典序确定性选向。
//  4. 规则转换：映射为 InhibitRule{SourceMatch, TargetMatch, Equal}，
//     其中 SourceMatch/TargetMatch 携带 ruleID 与 severity，
//     Equal 固定为 ["deviceID"]（同一设备上成立）。
//
// 行为约定：
//   - events 为 nil/空（或全部被跳过）返回 nil；
//   - ev 为 nil 或 RuleID/DeviceID 为空的事件被跳过（防御式）；
//   - 无频繁项集或无方向通过置信度阈值时返回 nil；
//   - 输出按 (source ruleID, target ruleID) 字典序排序，保证确定性。
//
// 返回的规则仅为候选，不生效；是否应用由人工审核决定。
func GenerateInhibitRules(events []*AlertEvent, cfg InhibitGenConfig) []InhibitRule {
	cfg = cfg.normalized()

	// 确定性预处理：按 device/rule/时间 排序，使"最早触发"
	// 等选择与输入顺序无关。
	sorted := make([]*AlertEvent, 0, len(events))
	for _, ev := range events {
		if ev == nil || ev.RuleID == "" || ev.DeviceID == "" {
			continue
		}
		sorted = append(sorted, ev)
	}
	if len(sorted) == 0 {
		return nil
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].DeviceID != sorted[j].DeviceID {
			return sorted[i].DeviceID < sorted[j].DeviceID
		}
		if sorted[i].RuleID != sorted[j].RuleID {
			return sorted[i].RuleID < sorted[j].RuleID
		}
		return sorted[i].FiredAt.Before(sorted[j].FiredAt)
	})

	// 1. 事务划分：以设备为事务，收集项集（ruleID -> 聚合信息）。
	//    同时记录每个规则的全局严重度（排序后首次出现的严重度）。
	transactions := make(map[string]map[string]*inhibitGenItem)
	ruleSeverity := make(map[string]string)
	for _, ev := range sorted {
		if _, ok := ruleSeverity[ev.RuleID]; !ok {
			ruleSeverity[ev.RuleID] = ev.Severity
		}
		items, ok := transactions[ev.DeviceID]
		if !ok {
			items = make(map[string]*inhibitGenItem)
			transactions[ev.DeviceID] = items
		}
		it, ok := items[ev.RuleID]
		if !ok {
			items[ev.RuleID] = &inhibitGenItem{
				ruleID:   ev.RuleID,
				severity: ev.Severity,
				firstAt:  ev.FiredAt,
			}
			continue
		}
		if ev.FiredAt.Before(it.firstAt) {
			it.firstAt = ev.FiredAt
			it.severity = ev.Severity
		}
	}
	nTx := len(transactions)

	// 2. 频繁项集挖掘：统计单规则支持度计数与规则对共现计数，
	//    以及共现时序（A 先于 B 触发的事务数）。
	singleCount := make(map[string]int)
	pairCount := make(map[[2]string]int)
	pairBefore := make(map[[2]string]int) // [src,tgt]：src 先于 tgt 触发的事务数
	for _, items := range transactions {
		rules := make([]string, 0, len(items))
		for r := range items {
			rules = append(rules, r)
			singleCount[r]++
		}
		sort.Strings(rules)
		for i := 0; i < len(rules); i++ {
			for j := i + 1; j < len(rules); j++ {
				a, b := rules[i], rules[j]
				pairCount[[2]string{a, b}]++
				switch {
				case items[a].firstAt.Before(items[b].firstAt):
					pairBefore[[2]string{a, b}]++
				case items[b].firstAt.Before(items[a].firstAt):
					pairBefore[[2]string{b, a}]++
				}
			}
		}
	}

	// 3. 关联规则生成 + 4. 规则转换。
	type candidate struct{ src, tgt string }
	seen := make(map[candidate]struct{})
	rules := make([]InhibitRule, 0, len(pairCount))
	for pair, co := range pairCount {
		a, b := pair[0], pair[1]
		if float64(co)/float64(nTx) < cfg.MinSupport {
			continue
		}
		// 因果方向：时序优先多数决；同时刻共现按字典序确定性选向。
		src, tgt := a, b
		if pairBefore[[2]string{b, a}] > pairBefore[[2]string{a, b}] {
			src, tgt = b, a
		}
		if float64(co)/float64(singleCount[src]) < cfg.MinConfidence {
			continue
		}
		if _, dup := seen[candidate{src, tgt}]; dup {
			continue
		}
		seen[candidate{src, tgt}] = struct{}{}
		rules = append(rules, InhibitRule{
			Name: fmt.Sprintf("auto-%s-suppress-%s", src, tgt),
			// SourceMatch/TargetMatch 的键与 AlertEvent.Labels
			// 约定一致（ruleID/severity），Equal 固定同一设备。
			SourceMatch: map[string]string{
				"ruleID":   src,
				"severity": ruleSeverity[src],
			},
			TargetMatch: map[string]string{
				"ruleID":   tgt,
				"severity": ruleSeverity[tgt],
			},
			Equal: []string{"deviceID"},
		})
	}

	// 确定性输出：按 (source ruleID, target ruleID) 字典序排序。
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].SourceMatch["ruleID"] != rules[j].SourceMatch["ruleID"] {
			return rules[i].SourceMatch["ruleID"] < rules[j].SourceMatch["ruleID"]
		}
		return rules[i].TargetMatch["ruleID"] < rules[j].TargetMatch["ruleID"]
	})
	return rules
}
