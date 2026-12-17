package aiops

import (
	"strings"
	"testing"
)

// dagPlan 构造一个含 DAGNodes 的修复方案：a→b、a→c，b→d、c→d。
func dagPlan() *RemediationPlan {
	return &RemediationPlan{
		Title: "restart-dependency",
		DAGNodes: []DAGNodeSpec{
			{ID: "a", Name: "检查", Type: "verify", Command: "curl -f http://localhost/health"},
			{ID: "b", Name: "停止", Type: "restart", Command: "systemctl stop svc", DependsOn: []string{"a"}, ThenNodes: []string{"d"}},
			{ID: "c", Name: "备份", Type: "file", Command: "cp svc.conf svc.conf.bak", DependsOn: []string{"a"}, ElseNodes: []string{"d"}},
			{ID: "d", Name: "启动", Type: "restart", Command: "systemctl start svc", DependsOn: []string{"b", "c"}},
		},
	}
}

// linearPlan 构造一个仅含 Steps 的线性修复方案。
func linearPlan() *RemediationPlan {
	return &RemediationPlan{
		Title: "linear-restart",
		Steps: []RemediationStep{
			{Order: 1, Title: "检查", Action: "verify", Command: "curl -f http://localhost/health"},
			{Order: 2, Title: "重启", Action: "restart", Command: "systemctl restart svc"},
			{Order: 3, Title: "验证", Action: "verify", Command: "curl -f http://localhost/health"},
		},
	}
}

func gateConstraints() RemediationConstraints {
	return RemediationConstraints{
		MaxSteps:        5,
		RiskTolerance:   RiskLow,
		RequireApproval: true,
		TimeoutSec:      30,
		AutoExecute:     false,
	}
}

func TestRemediationPlanToPlaybookDAGNodes(t *testing.T) {
	pb := RemediationPlanToPlaybook(dagPlan(), 30, RiskLow)
	if pb == nil || len(pb.Steps) != 4 {
		t.Fatalf("want 4 steps, got %v", pb)
	}
	byID := map[string]PlaybookStep{}
	for _, s := range pb.Steps {
		byID[s.ID] = s
	}
	// a 无硬依赖；b、c 依赖 a；d 依赖 b、c，且 ThenNodes/ElseNodes 反向计入。
	if len(byID["a"].DependsOn) != 0 {
		t.Errorf("a deps = %v, want none", byID["a"].DependsOn)
	}
	if !hasDep(byID["b"].DependsOn, "a") {
		t.Errorf("b deps = %v, want a", byID["b"].DependsOn)
	}
	if !hasDep(byID["d"].DependsOn, "b") || !hasDep(byID["d"].DependsOn, "c") {
		t.Errorf("d deps = %v, want b and c", byID["d"].DependsOn)
	}
	// 统一超时与风险。
	for _, s := range pb.Steps {
		if s.TimeoutSec != 30 {
			t.Errorf("%s timeout = %d, want 30", s.ID, s.TimeoutSec)
		}
		if s.Risk != RiskLow {
			t.Errorf("%s risk = %s, want low", s.ID, s.Risk)
		}
	}
}

func TestRemediationPlanToPlaybookStepsLinear(t *testing.T) {
	pb := RemediationPlanToPlaybook(linearPlan(), 30, RiskLow)
	if pb == nil || len(pb.Steps) != 3 {
		t.Fatalf("want 3 steps, got %v", pb)
	}
	if len(pb.Steps[0].DependsOn) != 0 {
		t.Errorf("step0 deps = %v, want none", pb.Steps[0].DependsOn)
	}
	if pb.Steps[1].DependsOn[0] != "step-0" || pb.Steps[2].DependsOn[0] != "step-1" {
		t.Errorf("linear chain broken: %v %v", pb.Steps[1].DependsOn, pb.Steps[2].DependsOn)
	}
}

func TestGateRemediationPlanValid(t *testing.T) {
	pb, expl, err := GateRemediationPlan(dagPlan(), gateConstraints())
	if err != nil {
		t.Fatalf("valid plan rejected: %v", err)
	}
	if pb == nil || len(pb.Steps) != 4 {
		t.Fatalf("want 4 steps, got %v", pb)
	}
	if expl == nil {
		t.Fatal("want explanation, got nil")
	}
	if expl.Capability != "playbook" {
		t.Errorf("capability = %q, want playbook", expl.Capability)
	}
	if expl.Confidence != 1.0 {
		t.Errorf("confidence = %v, want 1.0", expl.Confidence)
	}
	if !strings.Contains(expl.Decision, "剧本执行序") {
		t.Errorf("decision missing execution order: %q", expl.Decision)
	}
	if len(expl.Evidence) == 0 || !strings.Contains(expl.Evidence[0], "DAG 执行序") {
		t.Errorf("evidence missing DAG order: %v", expl.Evidence)
	}
}

func TestGateRemediationPlanNilPlan(t *testing.T) {
	if _, _, err := GateRemediationPlan(nil, gateConstraints()); err != ErrPlaybookEmpty {
		t.Fatalf("got %v want ErrPlaybookEmpty", err)
	}
}

func TestGateRemediationPlanEmptySteps(t *testing.T) {
	if _, _, err := GateRemediationPlan(&RemediationPlan{Title: "empty"}, gateConstraints()); err != ErrPlaybookEmpty {
		t.Fatalf("got %v want ErrPlaybookEmpty", err)
	}
}

func TestGateRemediationPlanDangerousCommand(t *testing.T) {
	plan := linearPlan()
	plan.Steps[0].Command = "rm -rf /"
	if _, _, err := GateRemediationPlan(plan, gateConstraints()); err != ErrPlaybookDangerousCommand {
		t.Fatalf("got %v want ErrPlaybookDangerousCommand", err)
	}
}

func TestGateRemediationPlanCycle(t *testing.T) {
	plan := &RemediationPlan{
		Title: "cyclic",
		DAGNodes: []DAGNodeSpec{
			{ID: "a", DependsOn: []string{"b"}},
			{ID: "b", DependsOn: []string{"a"}},
		},
	}
	if _, _, err := GateRemediationPlan(plan, gateConstraints()); err != ErrPlaybookCycle {
		t.Fatalf("got %v want ErrPlaybookCycle", err)
	}
}

func TestGateRemediationPlanUnknownDependency(t *testing.T) {
	plan := &RemediationPlan{
		Title: "dangling",
		DAGNodes: []DAGNodeSpec{
			{ID: "a", DependsOn: []string{"ghost"}},
		},
	}
	if _, _, err := GateRemediationPlan(plan, gateConstraints()); err != ErrPlaybookUnknownDependency {
		t.Fatalf("got %v want ErrPlaybookUnknownDependency", err)
	}
}

func TestGateRemediationPlanUnsatisfiableMaxSteps(t *testing.T) {
	c := gateConstraints()
	c.MaxSteps = 2 // 3 步线性方案超出上限
	if _, _, err := GateRemediationPlan(linearPlan(), c); err != ErrPlaybookUnsatisfiable {
		t.Fatalf("got %v want ErrPlaybookUnsatisfiable", err)
	}
}

func TestGateRemediationPlanMissingTimeout(t *testing.T) {
	c := gateConstraints()
	c.TimeoutSec = 0
	if _, _, err := GateRemediationPlan(linearPlan(), c); err != ErrPlaybookMissingTimeout {
		t.Fatalf("got %v want ErrPlaybookMissingTimeout", err)
	}
}

func hasDep(deps []string, want string) bool {
	for _, d := range deps {
		if d == want {
			return true
		}
	}
	return false
}
