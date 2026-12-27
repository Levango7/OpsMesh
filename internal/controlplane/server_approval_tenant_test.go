package controlplane

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/approval"
)

// 审批 API 租户隔离统一收口回归。
//
// 此前仅 flow GET / request GET / history 校验租户；flow PUT/DELETE 与
// request submit/approve/reject/cancel 漏校验——跨租户可按 ID 改/删/批他租户的
// 审批对象（同租户单租户部署下不可见）。本文件逐 handler 钉死「他租户一律 403、
// 对象不被改动」，并锁定本租户路径不回退。

// approvalTenantReq 走与生产一致的路由分派发请求（带租户头/用户头）。
func approvalTenantReq(t *testing.T, s *Server, method, path, body, tenant, user string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	if tenant != "" {
		r.Header.Set("X-Tenant-ID", tenant)
	}
	if user != "" {
		r.Header.Set("X-User-ID", user)
	}
	rec := httptest.NewRecorder()
	switch {
	case path == "/api/v1/approval/flows":
		s.handleApprovalFlows(rec, r)
	case strings.HasPrefix(path, "/api/v1/approval/flows/"):
		s.handleApprovalFlowRouting(rec, r)
	case path == "/api/v1/approval/requests":
		s.handleApprovalRequests(rec, r)
	case strings.HasPrefix(path, "/api/v1/approval/requests/"):
		s.handleApprovalRequestRouting(rec, r)
	default:
		t.Fatalf("unexpected path %q", path)
	}
	return rec
}

// TestApprovalDecision_TenantMismatch 覆盖 approve/reject/cancel 三个决策入口：
// 以他租户身份（X-Tenant-ID: other）操作本租户 pending 请求必须 403，且请求保持 pending。
// 注意：approve/reject 带上了合法审批人 X-User-ID alice——修复前租户校验缺失时
// 它会返回 200 并真的把请求批掉，所以本用例能真实判红。
func TestApprovalDecision_TenantMismatch(t *testing.T) {
	for _, tc := range []struct{ name, suffix string }{
		{"approve", "approve"},
		{"reject", "reject"},
		{"cancel", "cancel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := setupApprovalRequest(t)
			rec := approvalTenantReq(t, s, http.MethodPost,
				"/api/v1/approval/requests/apr-1/"+tc.suffix, `{"comment":"x"}`, "other", "alice")
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s cross-tenant: code=%d, want 403; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			req, err := s.approvalEngine.GetRequest("apr-1")
			if err != nil {
				t.Fatalf("GetRequest: %v", err)
			}
			if req.Status != approval.StatusPending {
				t.Fatalf("%s cross-tenant mutated request status=%q, want pending", tc.name, req.Status)
			}
		})
	}
}

// TestApprovalSubmitRequest_TenantMismatch：body 里伪报他租户 TenantID 必须 403，
// 且请求不得落入他租户队列。
func TestApprovalSubmitRequest_TenantMismatch(t *testing.T) {
	s := newApprovalTestServer()
	setup := approvalTenantReq(t, s, http.MethodPost, "/api/v1/approval/flows", sampleFlowBody, "default", "u1")
	if setup.Code != http.StatusCreated {
		t.Fatalf("setup flow: %d body=%s", setup.Code, setup.Body.String())
	}
	body := strings.Replace(submitReqBody, `"TenantID": "default"`, `"TenantID": "other"`, 1)
	rec := approvalTenantReq(t, s, http.MethodPost, "/api/v1/approval/requests", body, "default", "u1")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("submit cross-tenant body: code=%d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if got := s.approvalEngine.ListRequests("other", ""); len(got) != 0 {
		t.Fatalf("cross-tenant submit leaked %d request(s) into tenant other", len(got))
	}
}

// TestApprovalCreateFlow_TenantMismatch：body 伪报他租户 TenantID 创建审批流必须 403，
// 且流不得创建。
func TestApprovalCreateFlow_TenantMismatch(t *testing.T) {
	s := newApprovalTestServer()
	body := strings.Replace(sampleFlowBody, `"TenantID": "default"`, `"TenantID": "other"`, 1)
	rec := approvalTenantReq(t, s, http.MethodPost, "/api/v1/approval/flows", body, "default", "u1")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create flow cross-tenant body: code=%d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if _, err := s.approvalEngine.GetFlow("flow-test"); err == nil {
		t.Fatalf("cross-tenant create persisted flow-test")
	}
}

// TestApprovalUpdateFlow_TenantMismatch：按 ID 改他租户的流 / body 伪报他租户都必须 403，
// 且原流定义不变。
func TestApprovalUpdateFlow_TenantMismatch(t *testing.T) {
	s := newApprovalTestServer()
	setup := approvalTenantReq(t, s, http.MethodPost, "/api/v1/approval/flows", sampleFlowBody, "default", "u1")
	if setup.Code != http.StatusCreated {
		t.Fatalf("setup flow: %d body=%s", setup.Code, setup.Body.String())
	}
	dictBody := `{"ID":"flow-test","Name":"hijacked","TenantID":"default","TriggerType":"shell","Enabled":true,"Steps":[{"ID":"s1","Order":1,"Mode":"sequential","Approvers":["mallory"]}]}`

	t.Run("other-tenant-header", func(t *testing.T) {
		rec := approvalTenantReq(t, s, http.MethodPut, "/api/v1/approval/flows/flow-test", dictBody, "other", "u1")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("update flow cross-tenant: code=%d, want 403; body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("other-tenant-body", func(t *testing.T) {
		body := strings.Replace(dictBody, `"TenantID":"default"`, `"TenantID":"other"`, 1)
		rec := approvalTenantReq(t, s, http.MethodPut, "/api/v1/approval/flows/flow-test", body, "default", "u1")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("update flow cross-tenant body: code=%d, want 403; body=%s", rec.Code, rec.Body.String())
		}
	})
	f, err := s.approvalEngine.GetFlow("flow-test")
	if err != nil {
		t.Fatalf("GetFlow after rejected updates: %v", err)
	}
	if f.Name == "hijacked" || len(f.Steps) != 1 || len(f.Steps[0].Approvers) != 1 || f.Steps[0].Approvers[0] != "alice" {
		t.Fatalf("rejected cross-tenant update mutated flow: %+v", f)
	}
}

// TestApprovalDeleteFlow_TenantMismatch：按 ID 删他租户的流必须 403，且流仍存在。
func TestApprovalDeleteFlow_TenantMismatch(t *testing.T) {
	s := newApprovalTestServer()
	setup := approvalTenantReq(t, s, http.MethodPost, "/api/v1/approval/flows", sampleFlowBody, "default", "u1")
	if setup.Code != http.StatusCreated {
		t.Fatalf("setup flow: %d body=%s", setup.Code, setup.Body.String())
	}
	rec := approvalTenantReq(t, s, http.MethodDelete, "/api/v1/approval/flows/flow-test", "", "other", "u1")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("delete flow cross-tenant: code=%d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if _, err := s.approvalEngine.GetFlow("flow-test"); err != nil {
		t.Fatalf("cross-tenant delete removed flow: %v", err)
	}
}

// TestApprovalSameTenantStillWorks 防回归：本租户 approve 仍 200（新校验不放宽也不算错）。
func TestApprovalSameTenantStillWorks(t *testing.T) {
	s := setupApprovalRequest(t)
	rec := approvalTenantReq(t, s, http.MethodPost, "/api/v1/approval/requests/apr-1/approve", `{"comment":"ok"}`, "default", "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("same-tenant approve: code=%d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}
