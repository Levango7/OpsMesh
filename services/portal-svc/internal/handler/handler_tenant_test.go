// handler_tenant_test.go — Finding A 跨租户负例（已验签上下文租户 A + 自报租户 B）。
package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/services/portal-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/portal-svc/internal/store"
)

// newTenantTestServer 与 main.go 同挂法：业务路由包 tenant.RequireTenant。
func newTenantTestServer(t *testing.T) (*httptest.Server, *service.Service) {
	t.Helper()
	svc := service.NewService(store.NewMemoryStore())
	h := NewHandler(svc)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	srv := httptest.NewServer(tenant.RequireTenant("")(mux))
	t.Cleanup(srv.Close)
	return srv, svc
}

func doTenantHTTP(t *testing.T, srv *httptest.Server, tenantID, method, path string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestFindingA_Portal_RequestTenantScope(t *testing.T) {
	srv, svc := newTenantTestServer(t)

	// tenant-b 的 pending 请求（直接用 service 造，绕过 HTTP 身份）。
	bReq, err := svc.CreateRequest("tenant-b", "bob", "b-secret", "", "vm", 1, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SubmitRequest(bReq.ID); err != nil {
		t.Fatal(err)
	}
	// tenant-a 自己的请求经 HTTP 建（自报与上下文一致）。
	code, raw := doTenantHTTP(t, srv, "tenant-a", http.MethodPost, "/api/v1/requests", map[string]any{
		"tenant_id": "tenant-a", "requester": "alice", "title": "a-title", "resource_type": "vm", "cpu": 1,
	})
	if code != http.StatusCreated {
		t.Fatalf("create own request: %d %s", code, raw)
	}
	// 替 tenant-b 建请求 → 403。
	code, raw = doTenantHTTP(t, srv, "tenant-a", http.MethodPost, "/api/v1/requests", map[string]any{
		"tenant_id": "tenant-b", "requester": "alice", "title": "forged", "resource_type": "vm",
	})
	if code != http.StatusForbidden {
		t.Fatalf("create cross-tenant request: got %d, want 403; body=%s", code, raw)
	}

	// 列表：默认只返回 tenant-a；自报 tenant-b → 403。
	code, raw = doTenantHTTP(t, srv, "tenant-a", http.MethodGet, "/api/v1/requests", nil)
	if code != http.StatusOK || strings.Contains(string(raw), "b-secret") || !strings.Contains(string(raw), "a-title") {
		t.Fatalf("list requests scope wrong: %d %s", code, raw)
	}
	code, raw = doTenantHTTP(t, srv, "tenant-a", http.MethodGet, "/api/v1/requests?tenant_id=tenant-b", nil)
	if code != http.StatusForbidden {
		t.Fatalf("list other tenant: got %d, want 403; body=%s", code, raw)
	}

	// 按 ID 读/改/删/审批 tenant-b 请求 → 全部 403，且 B 请求状态不变。
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/requests/" + bReq.ID, nil},
		{http.MethodPut, "/api/v1/requests/" + bReq.ID, map[string]any{"title": "pwned"}},
		{http.MethodDelete, "/api/v1/requests/" + bReq.ID, nil},
		{http.MethodPost, "/api/v1/approvals/" + bReq.ID + "/approve", nil},
		{http.MethodPost, "/api/v1/approvals/" + bReq.ID + "/reject", map[string]any{"reason": "x"}},
	} {
		code, raw = doTenantHTTP(t, srv, "tenant-a", tc.method, tc.path, tc.body)
		if code != http.StatusForbidden {
			t.Fatalf("%s %s: got %d, want 403; body=%s", tc.method, tc.path, code, raw)
		}
	}
	if still, _ := svc.GetRequest(bReq.ID); still == nil || string(still.Status) != "pending" {
		t.Fatalf("tenant-b 请求被跨租户改动: %+v", still)
	}

	// 审批队列：自报 tenant-b → 403；默认只看到 A（无 B 的 b-secret）。
	code, raw = doTenantHTTP(t, srv, "tenant-a", http.MethodGet, "/api/v1/approvals?tenant_id=tenant-b", nil)
	if code != http.StatusForbidden {
		t.Fatalf("approvals other tenant: got %d, want 403; body=%s", code, raw)
	}
	code, raw = doTenantHTTP(t, srv, "tenant-a", http.MethodGet, "/api/v1/approvals", nil)
	if code != http.StatusOK || strings.Contains(string(raw), "b-secret") {
		t.Fatalf("approvals leaks tenant-b: %d %s", code, raw)
	}
}

func TestFindingA_Portal_CostBudgetQuotaDashboardScope(t *testing.T) {
	srv, svc := newTenantTestServer(t)
	if _, err := svc.UpdateQuota("tenant-a", 4, 8, 16, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateQuota("tenant-b", 2, 4, 8, 50); err != nil {
		t.Fatal(err)
	}

	// 所有 tenant_id query/body 自报 B → 403。
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/cost?tenant_id=tenant-b", nil},
		{http.MethodGet, "/api/v1/cost/utilization?tenant_id=tenant-b", nil},
		{http.MethodGet, "/api/v1/cost/recommendations?tenant_id=tenant-b", nil},
		{http.MethodGet, "/api/v1/cost/savings?tenant_id=tenant-b", nil},
		{http.MethodGet, "/api/v1/cost/budget?tenant_id=tenant-b", nil},
		{http.MethodPost, "/api/v1/cost/budget", map[string]any{"tenant_id": "tenant-b", "monthly_limit": 1}},
		{http.MethodGet, "/api/v1/dashboard/stats?tenant_id=tenant-b", nil},
		{http.MethodGet, "/api/v1/dashboard/activity?tenant_id=tenant-b", nil},
		{http.MethodGet, "/api/v1/quotas/tenant-b", nil},
		{http.MethodGet, "/api/v1/quotas/tenant-b/usage", nil},
		{http.MethodPut, "/api/v1/quotas/tenant-b", map[string]any{"max_cpu": 99}},
	} {
		code, raw := doTenantHTTP(t, srv, "tenant-a", tc.method, tc.path, tc.body)
		if code != http.StatusForbidden {
			t.Fatalf("%s %s: got %d, want 403; body=%s", tc.method, tc.path, code, raw)
		}
	}
	// 配额未被跨租户改写。
	if q, err := svc.GetQuota("tenant-b"); err != nil || q.MaxCPU != 2 {
		t.Fatalf("tenant-b quota 被改: %+v err=%v", q, err)
	}

	// 同租户 query 仍可用；配额列表只返回本租户。
	code, raw := doTenantHTTP(t, srv, "tenant-a", http.MethodGet, "/api/v1/cost/utilization?tenant_id=tenant-a", nil)
	if code != http.StatusOK {
		t.Fatalf("own utilization: got %d, body=%s", code, raw)
	}
	code, raw = doTenantHTTP(t, srv, "tenant-a", http.MethodGet, "/api/v1/quotas", nil)
	if code != http.StatusOK {
		t.Fatalf("list quotas: got %d, body=%s", code, raw)
	}
	if !strings.Contains(string(raw), "tenant-a") || strings.Contains(string(raw), "tenant-b") {
		t.Fatalf("quota list scope wrong: %s", raw)
	}
	code, raw = doTenantHTTP(t, srv, "tenant-a", http.MethodGet, "/api/v1/quotas/tenant-a", nil)
	if code != http.StatusOK {
		t.Fatalf("own quota detail: got %d, body=%s", code, raw)
	}
}
