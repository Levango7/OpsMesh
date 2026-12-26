package aiops

import (
	"context"
	"testing"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// TestSubmitRemediationProposal_LocalRouteContract 钉死
// docs/plans/ai-change-p0-p1-2026-11.md §2「2026-12-26 口径订正」描述的行为：
// 非高危 opsmesh_local 提案仅返回预览与内存历史，不创建任务、不写 outbox、
// 不产生 Delivery；ApprovalRequired 恒 true 的语义是「强制审批」，
// 不表示「已落 pending_approval」。
func TestSubmitRemediationProposal_LocalRouteContract(t *testing.T) {
	eng, st := newTestEngine(t)
	ctx := context.Background()
	req := testProposalRequest(testPlan())
	res, err := eng.SubmitRemediationProposal(ctx, &req)
	if err != nil {
		t.Fatalf("提交提案失败：%v", err)
	}
	if res.Proposal.RoutingContext.Route != proto.ProposalRouteOpsMeshLocal {
		t.Fatalf("低危提案路由 = %q, want %q", res.Proposal.RoutingContext.Route, proto.ProposalRouteOpsMeshLocal)
	}
	if !res.ApprovalRequired {
		t.Fatal("ApprovalRequired 必须恒为 true（强制审批语义）")
	}
	if res.Delivery != nil {
		t.Fatalf("opsmesh_local 路由不得生成 LEVEE 投递回执，实际 %+v", res.Delivery)
	}
	if tasks := st.GetTasks(ctx, "a1"); len(tasks) != 0 {
		t.Fatalf("opsmesh_local 路由不得创建任务，实际 %d 条", len(tasks))
	}
	records, err := st.ListAIChangeOutbox(ctx, "t1", 10)
	if err != nil {
		t.Fatalf("读取 outbox 失败：%v", err)
	}
	if len(records) != 0 {
		t.Fatalf("opsmesh_local 路由不得写 outbox，实际 %d 条", len(records))
	}
}

// TestSubmitRemediationProposal_LeveeRouteEnqueuesOutbox 与本地路由形成对照：
// 高危提案必须写入 outbox 并返回 Delivery，但仍不创建本地可领取任务。
func TestSubmitRemediationProposal_LeveeRouteEnqueuesOutbox(t *testing.T) {
	eng, st := newTestEngine(t)
	ctx := context.Background()
	plan := &RemediationPlan{
		Title:    "停服务",
		Commands: []RemediationCommand{{AgentID: "a1", Command: "systemctl stop nginx", Type: "shell"}},
		// 模型自称 low —— 不得成为授权依据。
		Safety: RemediationSafety{RiskLevel: RiskLow, RequiresConfirm: false},
	}
	req := testProposalRequest(plan)
	res, err := eng.SubmitRemediationProposal(ctx, &req)
	if err != nil {
		t.Fatalf("提交提案失败：%v", err)
	}
	if res.Proposal.RoutingContext.Route != proto.ProposalRouteLEVEE {
		t.Fatalf("高危提案路由 = %q, want %q", res.Proposal.RoutingContext.Route, proto.ProposalRouteLEVEE)
	}
	if res.Delivery == nil {
		t.Fatal("LEVEE 路由必须返回 Delivery 回执")
	}
	records, err := st.ListAIChangeOutbox(ctx, "t1", 10)
	if err != nil {
		t.Fatalf("读取 outbox 失败：%v", err)
	}
	if len(records) != 1 {
		t.Fatalf("LEVEE 路由应写 1 条 outbox，实际 %d 条", len(records))
	}
	if tasks := st.GetTasks(ctx, "a1"); len(tasks) != 0 {
		t.Fatalf("LEVEE 路由同样不得创建本地任务，实际 %d 条", len(tasks))
	}
}
