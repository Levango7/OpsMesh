package aiops

import (
	"reflect"
	"testing"
)

// validPlaybook 构造一个合法剧本：A→B→C，D 独立，含回滚节点。
func validPlaybook() *Playbook {
	return &Playbook{
		Name: "restart-service",
		Steps: []PlaybookStep{
			{ID: "check", Name: "检查健康", Action: "verify", Command: "curl -f http://localhost/health", TimeoutSec: 30, Risk: RiskLow},
			{ID: "stop", Name: "停止服务", Action: "restart", Command: "systemctl stop svc", DependsOn: []string{"check"}, TimeoutSec: 60, Risk: RiskMedium},
			{ID: "start", Name: "启动服务", Action: "restart", Command: "systemctl start svc", DependsOn: []string{"stop"}, TimeoutSec: 60, Risk: RiskMedium},
			{ID: "notify", Name: "通知", Action: "notify", TimeoutSec: 10, Risk: RiskLow, DependsOn: []string{"start"}},
			{ID: "rollback", Name: "回滚", Action: "rollback", Command: "systemctl restart svc", TimeoutSec: 60, Risk: RiskHigh, IsRollback: true},
		},
	}
}

func TestValidatePlaybookValid(t *testing.T) {
	if err := ValidatePlaybook(validPlaybook()); err != nil {
		t.Fatalf("valid playbook rejected: %v", err)
	}
}

func TestValidatePlaybookEmpty(t *testing.T) {
	if err := ValidatePlaybook(&Playbook{}); err != ErrPlaybookEmpty {
		t.Fatalf("got %v want ErrPlaybookEmpty", err)
	}
	if err := ValidatePlaybook(nil); err != ErrPlaybookEmpty {
		t.Fatalf("nil playbook: got %v want ErrPlaybookEmpty", err)
	}
}

func TestValidatePlaybookDuplicateStepID(t *testing.T) {
	pb := validPlaybook()
	pb.Steps = append(pb.Steps, PlaybookStep{ID: "check", TimeoutSec: 5, Risk: RiskLow})
	if err := ValidatePlaybook(pb); err != ErrPlaybookDuplicateStepID {
		t.Fatalf("got %v want ErrPlaybookDuplicateStepID", err)
	}
}

func TestValidatePlaybookUnknownDependency(t *testing.T) {
	pb := validPlaybook()
	pb.Steps[1].DependsOn = []string{"nonexistent"}
	if err := ValidatePlaybook(pb); err != ErrPlaybookUnknownDependency {
		t.Fatalf("got %v want ErrPlaybookUnknownDependency", err)
	}
}

func TestValidatePlaybookCycle(t *testing.T) {
	pb := &Playbook{Steps: []PlaybookStep{
		{ID: "a", DependsOn: []string{"b"}, TimeoutSec: 10, Risk: RiskLow},
		{ID: "b", DependsOn: []string{"a"}, TimeoutSec: 10, Risk: RiskLow},
	}}
	if err := ValidatePlaybook(pb); err != ErrPlaybookCycle {
		t.Fatalf("got %v want ErrPlaybookCycle", err)
	}
}

func TestValidatePlaybookMissingTimeout(t *testing.T) {
	pb := validPlaybook()
	pb.Steps[0].TimeoutSec = 0
	if err := ValidatePlaybook(pb); err != ErrPlaybookMissingTimeout {
		t.Fatalf("got %v want ErrPlaybookMissingTimeout", err)
	}
}

func TestValidatePlaybookDangerousCommand(t *testing.T) {
	pb := validPlaybook()
	pb.Steps[0].Command = "rm -rf /var/log"
	if err := ValidatePlaybook(pb); err != ErrPlaybookDangerousCommand {
		t.Fatalf("got %v want ErrPlaybookDangerousCommand", err)
	}
}

func TestSolvePlaybookOrder(t *testing.T) {
	pb := validPlaybook()
	order, err := SolvePlaybook(pb, PlaybookConstraints{RequireRollback: true})
	if err != nil {
		t.Fatalf("SolvePlaybook: %v", err)
	}
	// 依赖序必须满足：check 在 stop 前，stop 在 start 前，start 在 notify 前。
	pos := map[string]int{}
	for i, id := range order {
		pos[id] = i
	}
	if pos["check"] >= pos["stop"] || pos["stop"] >= pos["start"] || pos["start"] >= pos["notify"] {
		t.Fatalf("dependency order violated: %v", order)
	}
	if len(order) != len(pb.Steps) {
		t.Fatalf("order length=%d want %d", len(order), len(pb.Steps))
	}
}

func TestSolvePlaybookDeterministicTies(t *testing.T) {
	// 无依赖的多个独立节点应按 ID 字典序输出。
	pb := &Playbook{Steps: []PlaybookStep{
		{ID: "zeta", TimeoutSec: 10, Risk: RiskLow, IsRollback: true},
		{ID: "alpha", TimeoutSec: 10, Risk: RiskLow},
		{ID: "mid", TimeoutSec: 10, Risk: RiskLow},
	}}
	order, err := SolvePlaybook(pb, PlaybookConstraints{})
	if err != nil {
		t.Fatalf("SolvePlaybook: %v", err)
	}
	want := []string{"alpha", "mid", "zeta"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("got %v want %v", order, want)
	}
}

func TestSolvePlaybookUnsatisfiable(t *testing.T) {
	pb := validPlaybook()
	cases := []struct {
		name string
		c    PlaybookConstraints
	}{
		{"maxStepsTooSmall", PlaybookConstraints{MaxSteps: 2}},
		{"maxRiskTooLow", PlaybookConstraints{MaxRisk: RiskLow}},
		{"requireRollbackUnmet", PlaybookConstraints{RequireRollback: true}},
		{"maxTotalTimeoutTooSmall", PlaybookConstraints{MaxTotalTimeoutSec: 10}},
	}
	// 去掉回滚节点以验证 RequireRollback 不可满足。
	pbNoRollback := validPlaybook()
	pbNoRollback.Steps = pbNoRollback.Steps[:4]
	for _, tc := range cases {
		var got error
		if tc.name == "requireRollbackUnmet" {
			_, got = SolvePlaybook(pbNoRollback, tc.c)
		} else {
			_, got = SolvePlaybook(pb, tc.c)
		}
		if got != ErrPlaybookUnsatisfiable {
			t.Errorf("%s: got %v want ErrPlaybookUnsatisfiable", tc.name, got)
		}
	}
}

func TestSolvePlaybookInvalidConstraint(t *testing.T) {
	pb := validPlaybook()
	if _, err := SolvePlaybook(pb, PlaybookConstraints{MaxSteps: -1}); err != ErrPlaybookInvalidConstraint {
		t.Fatalf("MaxSteps=-1: got %v want ErrPlaybookInvalidConstraint", err)
	}
	if _, err := SolvePlaybook(pb, PlaybookConstraints{MaxRisk: "extreme"}); err != ErrPlaybookInvalidConstraint {
		t.Fatalf("MaxRisk=extreme: got %v want ErrPlaybookInvalidConstraint", err)
	}
	if _, err := SolvePlaybook(pb, PlaybookConstraints{MaxTotalTimeoutSec: -5}); err != ErrPlaybookInvalidConstraint {
		t.Fatalf("MaxTotalTimeoutSec=-5: got %v want ErrPlaybookInvalidConstraint", err)
	}
}

func TestSolvePlaybookInvalidPlaybook(t *testing.T) {
	// 非法剧本优先报合法性错误，而非约束错误。
	pb := validPlaybook()
	pb.Steps[0].TimeoutSec = 0
	if _, err := SolvePlaybook(pb, PlaybookConstraints{MaxSteps: 1}); err != ErrPlaybookMissingTimeout {
		t.Fatalf("got %v want ErrPlaybookMissingTimeout", err)
	}
}

func TestPlaybookRisk(t *testing.T) {
	pb := validPlaybook()
	if got := PlaybookRisk(pb); got != RiskHigh {
		t.Fatalf("PlaybookRisk=%v want high", got)
	}
	lowOnly := &Playbook{Steps: []PlaybookStep{
		{ID: "a", TimeoutSec: 10, Risk: RiskLow},
		{ID: "b", TimeoutSec: 10, Risk: RiskMedium},
	}}
	if got := PlaybookRisk(lowOnly); got != RiskMedium {
		t.Fatalf("PlaybookRisk=%v want medium", got)
	}
}

func TestSolvePlaybookAllConstraintsMet(t *testing.T) {
	pb := validPlaybook()
	order, err := SolvePlaybook(pb, PlaybookConstraints{
		MaxSteps:           10,
		MaxRisk:            RiskHigh,
		RequireRollback:    true,
		MaxTotalTimeoutSec: 300,
	})
	if err != nil {
		t.Fatalf("SolvePlaybook: %v", err)
	}
	if len(order) != 5 {
		t.Fatalf("order length=%d want 5", len(order))
	}
}
