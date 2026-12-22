package aiops

// p0_stopping_test.go P0-0 安全止血的**验收测试**。
//
// 这组测试是本仓"结构门禁"风格的护栏：它们不只测某个函数的返回值，
// 而是直接断言**不存在能产出可领取任务的 AI 路径**——
// 因为旁路一旦被重新打开，靠人工评审是拦不住的。
//
// 对应计划：docs/plans/ai-change-p0-p1-2026-11.md §3
//   OPS-AI-P0-01 AI 修复输出改为提案；禁止从 AI 路径调用 CreateTask 生成可领取任务
//   OPS-AI-P0-02 自动化规则中的 AI AutoExecute:true 改为仅提案
//   OPS-AI-P0-03 模型输出不再是授权依据
//   OPS-AI-P0-04 API 拒绝把 autoExecute 作为 L3/审批字段

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// newTestEngine 构造一个启用的 AIOps 引擎（带真实 MemoryStore 作为任务存储）。
func newTestEngine(t *testing.T) (*Engine, *store.MemoryStore) {
	t.Helper()
	st := store.NewMemoryStore()
	eng := NewEngine(&config.Config{AIOpsEnabled: true, AIOpsModel: "test-model"}, st)
	return eng, st
}

// testPlan 构造一个只含常规命令的修复方案。
func testPlan() *RemediationPlan {
	return &RemediationPlan{
		Title: "重启 nginx",
		Commands: []RemediationCommand{
			{AgentID: "a1", Command: "systemctl restart nginx", Type: "shell", Timeout: 30},
		},
		Safety:      RemediationSafety{RiskLevel: RiskLow},
		GeneratedAt: time.Now().UTC(),
	}
}

func testProposalRequest(plan *RemediationPlan) ProposeRemediationRequest {
	if plan.GeneratedAt.IsZero() {
		plan.GeneratedAt = time.Now().UTC()
	}
	return ProposeRemediationRequest{
		Plan:     plan,
		TenantID: "t1",
		Alert: &proto.Alert{
			AlertID: "alert-test", TenantID: "t1", CreatedAt: plan.GeneratedAt,
		},
	}
}

// TestP0_01_AutoExecuteIsRejected OPS-AI-P0-04：
// 旧调用方传 autoExecute=true 必须得到**明确失败**，而不是静默变成另一种行为。
func TestP0_01_AutoExecuteIsRejected(t *testing.T) {
	eng, st := newTestEngine(t)

	_, err := eng.ExecuteRemediation(context.Background(), &ExecuteRemediationRequest{
		Plan:        testPlan(),
		AutoExecute: true,
	})
	if err == nil {
		t.Fatal("autoExecute=true 必须被拒绝")
	}
	if !errors.Is(err, ErrAutoExecuteRemoved) {
		t.Fatalf("错误未包装 ErrAutoExecuteRemoved：%v", err)
	}
	// 关键：拒绝的同时**不能**留下任何任务。
	if tasks := st.GetTasks(context.Background(), "a1"); len(tasks) != 0 {
		t.Fatalf("被拒绝的请求不得留下任务，实际 %d 条", len(tasks))
	}
}

// TestP0_01_PreCheckCreatesNoTask 预检只做裁决，不得创建任何任务。
func TestP0_01_PreCheckCreatesNoTask(t *testing.T) {
	eng, st := newTestEngine(t)

	results, err := eng.ExecuteRemediation(context.Background(), &ExecuteRemediationRequest{Plan: testPlan()})
	if err != nil {
		t.Fatalf("预检不应报错：%v", err)
	}
	if len(results) != 1 || results[0].Status != "proposed" {
		t.Fatalf("预检结果异常：%+v", results)
	}
	if tasks := st.GetTasks(context.Background(), "a1"); len(tasks) != 0 {
		t.Fatalf("预检不得创建任务，实际 %d 条", len(tasks))
	}
}

// TestP0_01_ProposalIsNotATask AI 输出是 ChangeProposal，不是任务。
func TestP0_01_ProposalIsNotATask(t *testing.T) {
	eng, st := newTestEngine(t)
	req := testProposalRequest(testPlan())
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if err != nil {
		t.Fatalf("提交提案失败：%v", err)
	}
	if !res.ApprovalRequired || res.Proposal == nil || res.ProposalDigest == "" {
		t.Fatalf("提案结构不完整：%+v", res)
	}
	if res.Proposal.RoutingContext.Route != proto.ProposalRouteOpsMeshLocal {
		t.Fatalf("低危提案路由 = %q", res.Proposal.RoutingContext.Route)
	}
	if len(res.Proposal.TargetScope.Targets) != 1 || len(st.GetTasks(context.Background(), "a1")) != 0 {
		t.Fatalf("AI 提案不得创建任务：targets=%d tasks=%d", len(res.Proposal.TargetScope.Targets), len(st.GetTasks(context.Background(), "a1")))
	}
	if claimed := st.ClaimTask(context.Background(), "a1"); claimed != nil {
		t.Fatalf("AI 提案不得被 agent 领取，实际领到了 %+v", claimed)
	}
}

// TestP0_02_DangerousCommandsNeverEnterTasks 危险命令不得进入任务队列。
// 只标"高危"却仍然下发，等于把风险从"自动执行"换成"诱导人工点击"，并未止血。
func TestP0_02_DangerousCommandsNeverEnterTasks(t *testing.T) {
	eng, st := newTestEngine(t)

	plan := &RemediationPlan{
		Title: "危险方案",
		Commands: []RemediationCommand{
			{AgentID: "a1", Command: "rm -rf /", Type: "shell"},
			{AgentID: "a1", Command: "systemctl restart nginx", Type: "shell"},
		},
		Safety: RemediationSafety{RiskLevel: RiskLow},
	}
	req := testProposalRequest(plan)
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if err != nil {
		t.Fatalf("提交提案失败：%v", err)
	}
	if res.Blocked != 1 {
		t.Fatalf("被拦截命令数 = %d, want 1", res.Blocked)
	}
	if res.Proposal == nil || strings.Contains(res.Proposal.ProposedChange.WorkflowDraft, "rm -rf") {
		t.Fatal("危险命令不得进入 workflow_draft")
	}
	if tasks := st.GetTasks(context.Background(), "a1"); len(tasks) != 0 {
		t.Fatalf("危险命令不得创建任务：%d", len(tasks))
	}
}

// TestP0_03_ModelCannotDowngradeDeterministicRisk OPS-AI-P0-03：
// 模型把 high 写成 low 不得让确定性判定的高危降级。
func TestP0_03_ModelCannotDowngradeDeterministicRisk(t *testing.T) {
	eng, _ := newTestEngine(t)

	plan := &RemediationPlan{
		Title:    "停服务",
		Commands: []RemediationCommand{{AgentID: "a1", Command: "systemctl stop nginx", Type: "shell"}},
		// 模型自称 low —— 不得成为授权依据。
		Safety: RemediationSafety{RiskLevel: RiskLow, RequiresConfirm: false},
	}
	req := testProposalRequest(plan)
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if err != nil {
		t.Fatalf("提交提案失败：%v", err)
	}
	if res.Risk.Level != RiskHigh {
		t.Fatalf("风险等级 = %q, want %q（模型无权降级）", res.Risk.Level, RiskHigh)
	}
	if res.Proposal.RoutingContext.Route != proto.ProposalRouteLEVEE || res.Proposal.RoutingContext.RiskFloor != RiskHigh {
		t.Fatalf("高危提案未路由 LEVEE：%+v", res.Proposal.RoutingContext)
	}
}

// TestP0_04_NoAutoExecuteTrueInProductionCode 是**结构门禁**：
// 全仓生产代码里不得再出现 "AutoExecute: true" —— 那是"请求体即授权"的原语。
//
// 为什么用源码扫描而不是行为测试：行为测试只能覆盖已知的调用点；
// 有人新写一条 AutoExecute:true 的路径时，行为测试不会红，扫描会。
func TestP0_04_NoAutoExecuteTrueInProductionCode(t *testing.T) {
	root := repoRoot(t)
	offenders := []string{}

	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		// 只扫生产代码目录：vendor / docs / .git / node_modules 等不参与，
		// 否则一次 Walk 要扫掉整个 .git（实测 20s → 收敛到 1s 内）。
		skipPrefixes := []string{"vendor", "docs", ".git", "node_modules", "web", "operator", "deploy"}
		for _, p := range skipPrefixes {
			if strings.HasPrefix(rel, p) {
				return nil
			}
		}
		b, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		for i, line := range strings.Split(string(b), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			if strings.Contains(trimmed, "AutoExecute:") && strings.Contains(trimmed, "true") {
				offenders = append(offenders, rel+":"+itoa(i+1)+": "+trimmed)
			}
		}
		return nil
	})

	if len(offenders) > 0 {
		t.Fatalf("生产代码里仍存在 AutoExecute:true（自动执行授权原语）：\n%s",
			strings.Join(offenders, "\n"))
	}
}

// TestP0_01_NoDirectDispatchHelperRemains 结构性断言：控制面里那个"直接下发
// AI 修复任务"的函数必须**不存在**。旁路要靠删函数消除，不能靠开关关着
// —— 开关会被下一个人打开，函数不会自己复活。
func TestP0_01_NoDirectDispatchHelperRemains(t *testing.T) {
	root := repoRoot(t)
	b, err := os.ReadFile(filepath.Join(root, "internal", "controlplane", "automation_eval.go"))
	if err != nil {
		t.Fatalf("读 automation_eval.go 失败：%v", err)
	}
	content := string(b)
	for _, forbidden := range []string{
		"func (s *Server) executeRemediationPlan",
		"// executeRemediationPlan 将 AIOps 修复方案中的 commands 下发为任务",
	} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("automation_eval.go 里仍存在直接下发函数：%q", forbidden)
		}
	}
}

// TestP0_04_HandlerRejectsAutoExecuteWithStableCode OPS-AI-P0-04 的 API 面：
// 旧调用方传 autoExecute=true 必须拿到**明确错误 + 稳定错误码 + 迁移指引**，
// 而不是静默变成另一种行为（静默降级会让调用方以为"执行成功了"）。
func TestP0_04_HandlerRejectsAutoExecuteWithStableCode(t *testing.T) {
	eng, st := newTestEngine(t)
	h := NewHandler(eng)

	body := `{"plan":{"title":"t","commands":[{"agentID":"a1","command":"systemctl status nginx","type":"shell"}],"safety":{"riskLevel":"low"}},"autoExecute":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/aiops/execute", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.handleExecute(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败：%v", err)
	}
	if resp["code"] != "auto_execute_removed" {
		t.Fatalf("错误码 = %v, want auto_execute_removed", resp["code"])
	}
	if resp["replacedBy"] != "POST /api/v1/aiops/propose" {
		t.Fatalf("未给出替代路径：%v", resp["replacedBy"])
	}
	if tasks := st.GetTasks(context.Background(), "a1"); len(tasks) != 0 {
		t.Fatalf("被拒绝的请求不得留下任务，实际 %d 条", len(tasks))
	}
}

func TestP0_04_RemediateRejectsAutoExecuteConstraint(t *testing.T) {
	eng, st := newTestEngine(t)
	llm := &mockLLM{respContent: `{"title":"must not generate","commands":[],"safety":{"riskLevel":"low"}}`}
	eng.gen = NewRemediationGenerator(llm, eng.cfg)
	h := NewHandler(eng)

	body := `{"rootCause":{"category":"软件","component":"nginx","description":"stopped"},"constraints":{"autoExecute":true}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/aiops/remediate", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.handleRemediate(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败：%v", err)
	}
	if resp["code"] != "auto_execute_removed" || resp["replacedBy"] != "POST /api/v1/aiops/propose" {
		t.Fatalf("响应=%v, want stable removal code and migration path", resp)
	}
	if llm.callCount != 0 {
		t.Fatalf("LLM calls=%d, want 0 when autoExecute constraint is rejected", llm.callCount)
	}
	if tasks := st.AllTasks(context.Background(), ""); len(tasks) != 0 {
		t.Fatalf("被拒绝的请求不得留下任务，实际 %d 条", len(tasks))
	}
}

// TestP0_01_ProposeEndpointReturnsChangeProposal 提案端点返回统一契约，不落任务。
func TestP0_01_ProposeEndpointReturnsChangeProposal(t *testing.T) {
	eng, st := newTestEngine(t)
	h := NewHandler(eng)

	body, err := json.Marshal(testProposalRequest(testPlan()))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/aiops/propose", strings.NewReader(string(body)))
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	h.handlePropose(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200，body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败：%v", err)
	}
	if resp["approvalRequired"] != true || resp["proposal"] == nil || resp["proposal_digest"] == "" {
		t.Fatalf("提案响应不完整：%v", resp)
	}
	if _, hasTasks := resp["tasks"]; hasTasks {
		t.Fatalf("响应不得包含任务数组：%v", resp)
	}
	if claimed := st.ClaimTask(context.Background(), "a1"); claimed != nil {
		t.Fatalf("提案不得被 agent 领取，实际领到了 %+v", claimed)
	}
}

func TestP0_01_ProposeEndpointIgnoresBodyTenant(t *testing.T) {
	eng, st := newTestEngine(t)
	h := NewHandler(eng)

	input := testProposalRequest(testPlan())
	input.TenantID = "tenant-b"
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/aiops/propose", strings.NewReader(string(body)))
	req.Header.Set("X-Tenant-ID", "tenant-a")
	rec := httptest.NewRecorder()
	h.handlePropose(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, body=%s", rec.Code, rec.Body.String())
	}
	var result ProposalResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Proposal.TenantID != "tenant-a" {
		t.Fatalf("请求体租户覆盖可信头：got %q", result.Proposal.TenantID)
	}
	if tasks := st.AllTasks(context.Background(), ""); len(tasks) != 0 {
		t.Fatalf("ChangeProposal 不得创建任务：%d", len(tasks))
	}
}

// repoRoot 定位仓库根目录（含 go.mod 的最近祖先）。
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	for i := 0; i < 10; i++ {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatalf("未找到 go.mod，无法定位仓库根目录")
	return ""
}

// itoa 避免为一个小工具引入 strconv 依赖冲突。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
