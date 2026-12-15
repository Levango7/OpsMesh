package aiops

// playbook.go 实现 AI-09 智能编排「剧本生成」流程中
// 的约束求解与剧本验证两个纯函数算法核。
//
// 背景：docs/ai-design.md §智能编排（AI-09）把「自动生成
// 运维剧本」列为目标，生成流程含「约束求解（生成满足安全/
// 合规/资源约束的 DAG）」与「剧本验证（DAG 合法性 + 参数
// 校验 + 静态分析）」两环。本文件补足这两环的确定性内核。
//
// 范围限定（纯核，不触碰 LLM 与 orchestration 集成）：
//   - 不含自然语言→DAG 的 LLM 生成（AI-08 Copilot / LLM 剧本
//     生成属非 stdlib-pure，跳过）；
//   - 不含剧本保存/执行/监控/回滚/审计等 orchestration 集成
//     （属后续 DISPATCH 工作）；
//   - 本核只对「候选剧本 DAG」做合法性校验、约束可行性判定
//     与确定性拓扑排序，产出执行序或不可满足判定。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入恒定输出。

import (
	"errors"
	"sort"
)

// 剧本错误。
var (
	// ErrPlaybookEmpty 剧本无步骤。
	ErrPlaybookEmpty = errors.New("aiops: playbook requires at least one step")
	// ErrPlaybookInvalidStep 步骤缺少唯一 ID。
	ErrPlaybookInvalidStep = errors.New("aiops: playbook step requires a non-empty ID")
	// ErrPlaybookDuplicateStepID 步骤 ID 重复。
	ErrPlaybookDuplicateStepID = errors.New("aiops: playbook step IDs must be unique")
	// ErrPlaybookUnknownDependency 依赖引用不存在的步骤。
	ErrPlaybookUnknownDependency = errors.New("aiops: playbook step depends on unknown node")
	// ErrPlaybookCycle 剧本 DAG 含环。
	ErrPlaybookCycle = errors.New("aiops: playbook DAG contains a cycle")
	// ErrPlaybookMissingTimeout 步骤未指定正超时。
	ErrPlaybookMissingTimeout = errors.New("aiops: playbook step requires a positive timeout")
	// ErrPlaybookDangerousCommand 步骤命令命中危险模式。
	ErrPlaybookDangerousCommand = errors.New("aiops: playbook step contains a dangerous command")
	// ErrPlaybookInvalidConstraint 约束参数非法。
	ErrPlaybookInvalidConstraint = errors.New("aiops: playbook constraint is invalid")
	// ErrPlaybookUnsatisfiable 约束不可满足。
	ErrPlaybookUnsatisfiable = errors.New("aiops: playbook constraints unsatisfiable")
)

// PlaybookStep 剧本步骤（DAG 节点）。
type PlaybookStep struct {
	// ID 节点唯一标识。
	ID string
	// Name 人读名称。
	Name string
	// Action 动作类型（如 execute_task/restart/scale/notify/verify/rollback）。
	Action string
	// Command shell 命令（Action 不需要命令时可空）。
	Command string
	// DependsOn 前置节点 ID 列表。
	DependsOn []string
	// TimeoutSec 单步超时（秒），须 > 0。
	TimeoutSec int
	// Risk 风险等级（low/medium/high）。
	Risk string
	// IsRollback 是否为回滚节点。
	IsRollback bool
	// RequiresApproval 是否需人工审批。
	RequiresApproval bool
}

// Playbook 剧本（DAG）。
type Playbook struct {
	// Name 剧本名称。
	Name string
	// Steps 步骤列表。
	Steps []PlaybookStep
}

// PlaybookConstraints 剧本约束求解约束。
type PlaybookConstraints struct {
	// MaxSteps 最大步骤数（0 = 不限）。
	MaxSteps int
	// MaxRisk 风险上限（low/medium/high，空 = 不限）。
	MaxRisk string
	// RequireRollback 强制含回滚节点。
	RequireRollback bool
	// MaxTotalTimeoutSec 总超时上限秒（0 = 不限）。
	MaxTotalTimeoutSec int
}

// ValidatePlaybook 校验剧本 DAG 合法性、参数与静态安全。
//
// 校验项：
//   - 非空步骤；
//   - 每步有非空 ID 且 ID 唯一；
//   - 依赖均引用存在步骤；
//   - DAG 无环；
//   - 每步 TimeoutSec > 0；
//   - 命令不命中危险模式（复用 IsDangerousCommand）。
//
// 合法返回 nil，否则返回对应错误。
func ValidatePlaybook(pb *Playbook) error {
	if pb == nil || len(pb.Steps) == 0 {
		return ErrPlaybookEmpty
	}
	ids := make(map[string]struct{}, len(pb.Steps))
	for _, s := range pb.Steps {
		if s.ID == "" {
			return ErrPlaybookInvalidStep
		}
		if _, dup := ids[s.ID]; dup {
			return ErrPlaybookDuplicateStepID
		}
		ids[s.ID] = struct{}{}
	}
	for _, s := range pb.Steps {
		for _, dep := range s.DependsOn {
			if _, ok := ids[dep]; !ok {
				return ErrPlaybookUnknownDependency
			}
		}
		if s.TimeoutSec <= 0 {
			return ErrPlaybookMissingTimeout
		}
		if IsDangerousCommand(s.Command) {
			return ErrPlaybookDangerousCommand
		}
	}
	if hasCycle(pb.Steps) {
		return ErrPlaybookCycle
	}
	return nil
}

// SolvePlaybook 在候选剧本上做约束求解：先校验合法性，再判定
// 约束可行性，满足时返回确定性拓扑执行序（同名节点按 ID 字典序
// 打破平局），不满足时返回 ErrPlaybookUnsatisfiable。
//
// 约束项：
//   - MaxSteps：步骤数上限；
//   - MaxRisk：剧本聚合风险（取各步最高等级）不得超过上限；
//   - RequireRollback：至少含一个回滚节点；
//   - MaxTotalTimeoutSec：各步超时之和上限。
func SolvePlaybook(pb *Playbook, c PlaybookConstraints) ([]string, error) {
	if err := ValidatePlaybook(pb); err != nil {
		return nil, err
	}
	if c.MaxSteps < 0 || c.MaxTotalTimeoutSec < 0 {
		return nil, ErrPlaybookInvalidConstraint
	}
	if c.MaxRisk != "" && c.MaxRisk != RiskLow && c.MaxRisk != RiskMedium && c.MaxRisk != RiskHigh {
		return nil, ErrPlaybookInvalidConstraint
	}
	if c.MaxSteps != 0 && len(pb.Steps) > c.MaxSteps {
		return nil, ErrPlaybookUnsatisfiable
	}
	if c.RequireRollback && !hasRollback(pb.Steps) {
		return nil, ErrPlaybookUnsatisfiable
	}
	if c.MaxRisk != "" && riskRank(PlaybookRisk(pb)) > riskRank(c.MaxRisk) {
		return nil, ErrPlaybookUnsatisfiable
	}
	if c.MaxTotalTimeoutSec != 0 && totalTimeout(pb.Steps) > c.MaxTotalTimeoutSec {
		return nil, ErrPlaybookUnsatisfiable
	}
	return topoOrder(pb.Steps), nil
}

// PlaybookRisk 返回剧本聚合风险等级（取各步最高等级）。
func PlaybookRisk(pb *Playbook) string {
	if pb == nil || len(pb.Steps) == 0 {
		return RiskLow
	}
	agg := pb.Steps[0].Risk
	for _, s := range pb.Steps[1:] {
		agg = maxRiskLevel(agg, s.Risk)
	}
	return normalizeRiskLevel(agg)
}

// hasCycle 用 Kahn 算法检测 DAG 是否含环。
func hasCycle(steps []PlaybookStep) bool {
	indeg := make(map[string]int, len(steps))
	adj := make(map[string][]string, len(steps))
	for _, s := range steps {
		indeg[s.ID] = 0
	}
	for _, s := range steps {
		for _, dep := range s.DependsOn {
			adj[dep] = append(adj[dep], s.ID)
			indeg[s.ID]++
		}
	}
	var queue []string
	for id, d := range indeg {
		if d == 0 {
			queue = append(queue, id)
		}
	}
	sort.Strings(queue)
	visited := 0
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		visited++
		for _, next := range adj[node] {
			indeg[next]--
			if indeg[next] == 0 {
				queue = append(queue, next)
			}
		}
		sort.Strings(queue)
	}
	return visited != len(steps)
}

// topoOrder 返回确定性拓扑序（Kahn + 字典序平局打破）。
// 调用前须已通过 ValidatePlaybook（无环、依赖均存在）。
func topoOrder(steps []PlaybookStep) []string {
	indeg := make(map[string]int, len(steps))
	adj := make(map[string][]string, len(steps))
	for _, s := range steps {
		indeg[s.ID] = 0
	}
	for _, s := range steps {
		for _, dep := range s.DependsOn {
			adj[dep] = append(adj[dep], s.ID)
			indeg[s.ID]++
		}
	}
	var queue []string
	for id, d := range indeg {
		if d == 0 {
			queue = append(queue, id)
		}
	}
	sort.Strings(queue)
	var order []string
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		order = append(order, node)
		for _, next := range adj[node] {
			indeg[next]--
			if indeg[next] == 0 {
				queue = append(queue, next)
			}
		}
		sort.Strings(queue)
	}
	return order
}

// hasRollback 判断步骤集中是否含回滚节点。
func hasRollback(steps []PlaybookStep) bool {
	for _, s := range steps {
		if s.IsRollback {
			return true
		}
	}
	return false
}

// totalTimeout 返回各步超时之和。
func totalTimeout(steps []PlaybookStep) int {
	var sum int
	for _, s := range steps {
		sum += s.TimeoutSec
	}
	return sum
}
