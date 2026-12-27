package controlplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/approval"
	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/platform"
	"github.com/Levango7/OpsMesh/internal/store"
)

// 人类专属审批 + 自审回避（评估报告 P0 / 推荐决策 D2+D3）行为测试。
//
// 夹具：非 demo、信任网关头（模拟网关认证场景），带 API Key 管理器；流程 flow-test
// 审批人 alice；请求 apr-1 发起人 u1（正常单），apr-self 发起人 alice（自审单）。

func newApprovalSecurityTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	st := store.NewMemoryStore()
	ss := store.NewInProcessSessionStore()
	s := &Server{
		store:          st,
		cfg:            &config.Config{TaskMaxRetries: 3, TrustGatewayHeaders: true},
		approvalEngine: approval.New(),
		sessionStore:   ss,
		loginGuard:     newLoginGuard(ss),
		apiKeyMgr:      platform.NewAPIKeyManager(st),
		apiKeyUsage:    make(map[string]int64),
	}
	plain, hash, err := platform.GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}
	if st.CreateAPIKey(context.Background(), "default", &store.APIKey{
		Name: "svc-approver", Key: hash,
		Scopes: []string{"approval:approve", "approval:write", "approval:read"}, Enabled: true,
	}) == nil {
		t.Fatal("seed api key failed")
	}
	flow := &approval.ApprovalFlow{
		ID: "flow-test", Name: "flow-test", TenantID: "default",
		TriggerType: approval.TriggerShell, Enabled: true,
		Steps: []approval.ApprovalStep{{ID: "s1", Name: "s1", Order: 1, Mode: approval.StepAnyOf, Approvers: []string{"alice"}}},
	}
	if err := s.approvalEngine.CreateFlow(flow); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}
	submit := func(id, operator string) {
		t.Helper()
		if err := s.approvalEngine.Submit(&approval.ApprovalRequest{
			ID: id, FlowID: "flow-test", TenantID: "default",
			TriggerType: approval.TriggerShell, Operator: operator,
			Target: "restart svc", Risk: approval.RiskHigh,
		}); err != nil {
			t.Fatalf("Submit(%s): %v", id, err)
		}
	}
	submit("apr-1", "u1")
	submit("apr-self", "alice") // 发起人=审批人（用于自审回避）
	return s, plain
}

// TestApprovalDecision_APIKeyRejected：API Key（服务身份）不能审批/拒绝，即便伪造
// X-User-Id=alice 人类审批人头；且请求状态不被改动。
func TestApprovalDecision_APIKeyRejected(t *testing.T) {
	s, plain := newApprovalSecurityTestServer(t)
	for _, action := range []string{"approve", "reject"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/approval/requests/apr-1/"+action, strings.NewReader(`{"comment":"svc"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+plain)
		req.Header.Set("X-Tenant-ID", "default")
		req.Header.Set("X-User-ID", "alice") // 伪造人类审批人头（API Key 不校验该头来源）
		rec := httptest.NewRecorder()
		s.handleApprovalRequestRouting(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s via API key: code=%d want 403; body=%s", action, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "human user identity") {
			t.Fatalf("%s error should mention human user identity: %s", action, rec.Body.String())
		}
	}
	r, err := s.approvalEngine.GetRequest("apr-1")
	if err != nil {
		t.Fatalf("GetRequest: %v", err)
	}
	if r.Status != approval.StatusPending {
		t.Fatalf("API key decision must not mutate request, status=%q", r.Status)
	}
}

// TestApprovalDecision_EmptyUserRejected：无人类 userID（仅角色头过 requireProd）不能审批。
func TestApprovalDecision_EmptyUserRejected(t *testing.T) {
	s, _ := newApprovalSecurityTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approval/requests/apr-1/approve", strings.NewReader(`{}`))
	req.Header.Set("X-Tenant-ID", "default")
	req.Header.Set("X-User-Roles", "admin") // 过 requireProd，但没有人身份
	rec := httptest.NewRecorder()
	s.handleApprovalRequestRouting(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("empty user approve: code=%d want 403; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "human user identity") {
		t.Fatalf("error should mention human user identity: %s", rec.Body.String())
	}
}

// TestApprovalDecision_HumanStillWorks：人类审批人（网关头）路径不被新判据误伤。
func TestApprovalDecision_HumanStillWorks(t *testing.T) {
	s, _ := newApprovalSecurityTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approval/requests/apr-1/approve", strings.NewReader(`{"comment":"lgtm"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", "default")
	req.Header.Set("X-User-ID", "alice")
	req.Header.Set("X-User-Roles", "admin")
	rec := httptest.NewRecorder()
	s.handleApprovalRequestRouting(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("human approve: code=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
}

// TestApprovalDecision_SelfApprovalRejected：发起人不得审批自己的请求（四眼原则）；
// 走 HTTP handler 验证 error 文案与状态不变。
func TestApprovalDecision_SelfApprovalRejected(t *testing.T) {
	s, _ := newApprovalSecurityTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approval/requests/apr-self/approve", strings.NewReader(`{"comment":"self"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", "default")
	req.Header.Set("X-User-ID", "alice")
	req.Header.Set("X-User-Roles", "admin")
	rec := httptest.NewRecorder()
	s.handleApprovalRequestRouting(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("self-approval: code=%d want 400; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "requester cannot decide on own request") {
		t.Fatalf("self-approval error mismatch: %s", rec.Body.String())
	}
	r, err := s.approvalEngine.GetRequest("apr-self")
	if err != nil {
		t.Fatalf("GetRequest: %v", err)
	}
	if r.Status != approval.StatusPending {
		t.Fatalf("self-approval must not mutate status, got %q", r.Status)
	}
}
