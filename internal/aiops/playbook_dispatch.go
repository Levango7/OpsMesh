package aiops

import "fmt"

// playbook_dispatch.go 把 AI-09 剧本核与 AI-13 解释核接到控制面
// 的修复方案下发路径上：下发提案前对 RemediationPlan 做剧本可行性
// 门禁（DISPATCH 控制面接线第一刀）。
//
// 范围限定：
//   - 只读 RemediationPlan 的 DAGNodes（优先）或 Steps（线性链），
//     适配为 Playbook 后跑 ValidatePlaybook + SolvePlaybook + ExplainPlaybook；
//   - 非法 DAG / 危险命令 / 约束不可满足一律 fail-closed（返回错误，
//     调用方跳过下发，不生成提案）；
//   - 不接直接下发：控制面结构上仍无绕过审批的执行路径。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入恒定输出。

// RemediationPlanToPlaybook 把修复方案适配为剧本 DAG。
//
// 优先使用 plan.DAGNodes（复杂修复的真实 DAG）：DependsOn 作为硬依赖，
// ThenNodes/ElseNodes 作为条件后继（反向计入依赖）。DAGNodes 为空时
// 回退到 plan.Steps 的线性链（第 i 步依赖第 i-1 步，步骤运行期 Condition
// 分支不作为硬依赖）。
//
// timeoutSec 与 risk 统一套用到每个节点（RemediationStep/DAGNodeSpec
// 本身不携带单步超时与风险等级，由方案级约束提供）。
func RemediationPlanToPlaybook(plan *RemediationPlan, timeoutSec int, risk string) *Playbook {
	if plan == nil {
		return nil
	}
	pb := &Playbook{Name: plan.Title}
	if len(plan.DAGNodes) > 0 {
		steps := make([]PlaybookStep, 0, len(plan.DAGNodes))
		idx := make(map[string]int, len(plan.DAGNodes))
		for i, n := range plan.DAGNodes {
			steps = append(steps, PlaybookStep{
				ID:         n.ID,
				Name:       n.Name,
				Action:     n.Type,
				Command:    n.Command,
				TimeoutSec: timeoutSec,
				Risk:       risk,
			})
			idx[n.ID] = i
		}
		for i, n := range plan.DAGNodes {
			s := &steps[i]
			s.DependsOn = append(s.DependsOn, n.DependsOn...)
			for _, t := range n.ThenNodes {
				if j, ok := idx[t]; ok {
					steps[j].DependsOn = append(steps[j].DependsOn, n.ID)
				}
			}
			for _, t := range n.ElseNodes {
				if j, ok := idx[t]; ok {
					steps[j].DependsOn = append(steps[j].DependsOn, n.ID)
				}
			}
		}
		pb.Steps = steps
		return pb
	}
	for i, st := range plan.Steps {
		id := fmt.Sprintf("step-%d", i)
		s := PlaybookStep{
			ID:         id,
			Name:       st.Title,
			Action:     st.Action,
			Command:    st.Command,
			TimeoutSec: timeoutSec,
			Risk:       risk,
		}
		if i > 0 {
			s.DependsOn = []string{fmt.Sprintf("step-%d", i-1)}
		}
		pb.Steps = append(pb.Steps, s)
	}
	return pb
}

// GateRemediationPlan 在修复方案下发前做剧本可行性门禁。
//
// 返回适配后的剧本与确定性执行序的人读解释；非法 DAG、危险命令或
// 约束不可满足时返回错误（调用方 fail-closed 跳过下发）。
//
// 约束映射：MaxSteps→PlaybookConstraints.MaxSteps；TimeoutSec>0 且
// MaxSteps>0 时 MaxTotalTimeoutSec=MaxSteps*TimeoutSec。风险上限不在
// 此处重复裁决——方案级风险已由 Engine.AssessPlan/FilterBlockedCommands
// 在提案组装时处理，本门禁只负责 DAG 合法性与调度可行性。
func GateRemediationPlan(plan *RemediationPlan, c RemediationConstraints) (*Playbook, *Explanation, error) {
	if plan == nil {
		return nil, nil, ErrPlaybookEmpty
	}
	pb := RemediationPlanToPlaybook(plan, c.TimeoutSec, c.RiskTolerance)
	if pb == nil || len(pb.Steps) == 0 {
		return nil, nil, ErrPlaybookEmpty
	}
	if err := ValidatePlaybook(pb); err != nil {
		return nil, nil, err
	}
	pc := PlaybookConstraints{MaxSteps: c.MaxSteps}
	if c.MaxSteps > 0 && c.TimeoutSec > 0 {
		pc.MaxTotalTimeoutSec = c.MaxSteps * c.TimeoutSec
	}
	if _, err := SolvePlaybook(pb, pc); err != nil {
		return nil, nil, err
	}
	expl, err := ExplainPlaybook(pb)
	if err != nil {
		return nil, nil, err
	}
	return pb, expl, nil
}
