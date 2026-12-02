package aiops

import (
	"context"
	"testing"
)

// planWith 构造一个只含给定命令的修复方案（模型等级由 modelLevel 指定）。
func planWith(modelLevel string, requiresConfirm bool, cmds ...RemediationCommand) *RemediationPlan {
	return &RemediationPlan{
		Title:    "test",
		Commands: cmds,
		Safety: RemediationSafety{
			RiskLevel:       modelLevel,
			RequiresConfirm: requiresConfirm,
		},
	}
}

// TestAssessPlan_ModelHighNotDowngraded 是本组最关键的断言：
// 模型把 high 写成 low 可以降级，但反过来不行 —— 确定性判 low 而模型说 high，
// 必须仍按 high 处理（模型的信息不丢）。
func TestAssessPlan_ModelHighNotDowngraded(t *testing.T) {
	plan := planWith(RiskHigh, true,
		RemediationCommand{AgentID: "a1", Command: "systemctl status nginx"},
	)
	res := AssessPlan(plan, 5)
	if res.Level != RiskHigh {
		t.Fatalf("Level = %q, want %q（模型等级不得被确定性判定降级）", res.Level, RiskHigh)
	}
}

// TestAssessPlan_ModelLowCannotDowngradeDeterministicHigh 覆盖另一半：
// 确定性规则判 high（systemctl stop）时，模型说 low 也不能把风险降下来。
func TestAssessPlan_ModelLowCannotDowngradeDeterministicHigh(t *testing.T) {
	plan := planWith(RiskLow, false,
		RemediationCommand{AgentID: "a1", Command: "systemctl stop nginx"},
	)
	res := AssessPlan(plan, 5)
	if res.Level != RiskHigh {
		t.Fatalf("Level = %q, want %q（模型无权把确定性判定的高危降级）", res.Level, RiskHigh)
	}
}

// TestAssessPlan_DangerousCommandBlocked 绝不允许的命令必须被拦下并给出理由。
func TestAssessPlan_DangerousCommandBlocked(t *testing.T) {
	plan := planWith(RiskLow, false,
		RemediationCommand{AgentID: "a1", Command: "rm -rf /"},
		RemediationCommand{AgentID: "a1", Command: "systemctl status nginx"},
	)
	res := AssessPlan(plan, 5)
	if len(res.BlockedCommands) != 1 {
		t.Fatalf("被拦截命令数 = %d, want 1", len(res.BlockedCommands))
	}
	if res.BlockedCommands[0].CommandID != "cmd-0" {
		t.Fatalf("拦截的应是 cmd-0，got=%q", res.BlockedCommands[0].CommandID)
	}
	if res.Level != RiskHigh {
		t.Fatalf("Level = %q, want %q", res.Level, RiskHigh)
	}
}

// TestFilterBlockedCommands_RemovesDangerous 关键性质：被拦截的命令不得进入任务队列。
// 只标"高危"却仍然下发，等于把风险从"自动执行"换成"诱导人工点击"，并未止血。
func TestFilterBlockedCommands_RemovesDangerous(t *testing.T) {
	plan := planWith(RiskLow, false,
		RemediationCommand{AgentID: "a1", Command: "rm -rf /"},
		RemediationCommand{AgentID: "a1", Command: "systemctl restart nginx"},
	)
	kept, blocked := FilterBlockedCommands(plan)
	if len(blocked) != 1 {
		t.Fatalf("被拦截数 = %d, want 1", len(blocked))
	}
	if len(kept) != 1 {
		t.Fatalf("保留命令数 = %d, want 1", len(kept))
	}
	if kept[0].Command == "rm -rf /" {
		t.Fatal("危险命令不得保留")
	}
}

// TestAssessPlan_NoTargetAgent 无法核对影响面 ⇒ 至少 medium。
func TestAssessPlan_NoTargetAgent(t *testing.T) {
	plan := planWith(RiskLow, false,
		RemediationCommand{AgentID: "", Command: "systemctl status nginx"},
	)
	res := AssessPlan(plan, 5)
	if res.Level != RiskMedium {
		t.Fatalf("Level = %q, want %q", res.Level, RiskMedium)
	}
}

// TestAssessPlan_CrossDevice 跨设备批量变更 ⇒ 至少 medium。
func TestAssessPlan_CrossDevice(t *testing.T) {
	plan := planWith(RiskLow, false,
		RemediationCommand{AgentID: "a1", Command: "systemctl status nginx"},
		RemediationCommand{AgentID: "a2", Command: "systemctl status redis"},
	)
	res := AssessPlan(plan, 5)
	if res.Level != RiskMedium {
		t.Fatalf("Level = %q, want %q", res.Level, RiskMedium)
	}
}

// TestAssessPlan_TooManyCommands 命令数超限 ⇒ 至少 medium 并提示拆分。
func TestAssessPlan_TooManyCommands(t *testing.T) {
	plan := planWith(RiskLow, false,
		RemediationCommand{AgentID: "a1", Command: "systemctl status nginx"},
		RemediationCommand{AgentID: "a1", Command: "systemctl status redis"},
		RemediationCommand{AgentID: "a1", Command: "systemctl status mysql"},
	)
	res := AssessPlan(plan, 2)
	if res.Level != RiskMedium {
		t.Fatalf("Level = %q, want %q", res.Level, RiskMedium)
	}
	if len(res.Reasons) == 0 {
		t.Fatal("必须给出裁决理由")
	}
}

// TestAssessPlan_ModelRequiresConfirmRaisesLevel 模型要求确认 ⇒ 至少 medium。
func TestAssessPlan_ModelRequiresConfirmRaisesLevel(t *testing.T) {
	plan := planWith(RiskLow, true,
		RemediationCommand{AgentID: "a1", Command: "systemctl status nginx"},
	)
	res := AssessPlan(plan, 5)
	if res.Level != RiskMedium {
		t.Fatalf("Level = %q, want %q", res.Level, RiskMedium)
	}
}

// TestAssessPlan_NilPlan 不 panic。
func TestAssessPlan_NilPlan(t *testing.T) {
	res := AssessPlan(nil, 5)
	if res.Level != RiskLow || len(res.Reasons) == 0 {
		t.Fatalf("nil 方案裁决结果异常：%+v", res)
	}
}

// TestAssessPlan_SafeCommandIsLow 常规只读命令不应被误判为高危（避免审批噪音）。
func TestAssessPlan_SafeCommandIsLow(t *testing.T) {
	plan := planWith(RiskLow, false,
		RemediationCommand{AgentID: "a1", Command: "systemctl status nginx"},
	)
	res := AssessPlan(plan, 5)
	if res.Level != RiskLow {
		t.Fatalf("Level = %q, want %q（常规只读命令不应升级）", res.Level, RiskLow)
	}
	if len(res.BlockedCommands) != 0 {
		t.Fatalf("常规命令不应被拦截：%+v", res.BlockedCommands)
	}
	if !res.ApprovalRequired {
		t.Fatal("AI 源动作的 risk.approvalRequired 必须恒为 true")
	}
}

func TestAssessPlan_MissingOrUnknownRiskFailsClosed(t *testing.T) {
	for _, level := range []string{"", "  ", "harmless"} {
		t.Run(level, func(t *testing.T) {
			res := AssessPlan(planWith(level, false,
				RemediationCommand{AgentID: "a1", Command: "systemctl status nginx"},
			), 5)
			if res.Level != RiskHigh {
				t.Fatalf("Level=%q, want high for missing/unknown model risk %q", res.Level, level)
			}
		})
	}
}

func TestGenerateRemediationMissingRiskFailsClosed(t *testing.T) {
	llm := &mockLLM{respContent: `{"title":"status","commands":[{"agentID":"a1","command":"systemctl status nginx"}],"safety":{}}`}
	gen := NewRemediationGenerator(llm, DefaultConfig())
	plan, err := gen.Generate(context.Background(), &RemediationRequest{RootCause: &RootCause{Description: "nginx stopped"}})
	if err != nil {
		t.Fatalf("Generate() error=%v", err)
	}
	if plan.Safety.RiskLevel != RiskHigh {
		t.Fatalf("RiskLevel=%q, want high when model omits risk", plan.Safety.RiskLevel)
	}
}
