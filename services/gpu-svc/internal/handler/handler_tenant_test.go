// handler_tenant_test.go — Finding A 跨租户负例（已验签上下文租户 A + 自报租户 B）。
package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/pkg/tenant"
)

// newTenantGPUHandler 与 main.go 同挂法：业务路由包 tenant.RequireTenant。
func newTenantGPUHandler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	newTestHandler().RegisterRoutes(mux)
	return tenant.RequireTenant("")(mux)
}

func doTenantGPU(t *testing.T, h http.Handler, tenantID, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFindingA_GPU_WorkloadTenantScope(t *testing.T) {
	h := newTenantGPUHandler(t)

	// body 自报他租户 → 403。
	if rec := doTenantGPU(t, h, "tenant-a", http.MethodPost, "/api/v1/gpu/workloads", `{"name":"evil","tenantId":"tenant-b"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("create workload cross-tenant: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	// 不传租户 → 落 ctx 租户 A。
	rec := doTenantGPU(t, h, "tenant-a", http.MethodPost, "/api/v1/gpu/workloads", `{"name":"wl-a"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create own workload: got %d, body=%s", rec.Code, rec.Body.String())
	}
	var wlA struct {
		ID       string `json:"id"`
		TenantID string `json:"tenant_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wlA); err != nil {
		t.Fatalf("decode workload: %v", err)
	}
	if wlA.TenantID != "tenant-a" {
		t.Fatalf("workload tenant_id=%q, want tenant-a", wlA.TenantID)
	}

	// tenant-b 建自己的负载。
	rec = doTenantGPU(t, h, "tenant-b", http.MethodPost, "/api/v1/gpu/workloads", `{"name":"wl-b"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tenant-b workload: got %d, body=%s", rec.Code, rec.Body.String())
	}
	var wlB struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wlB); err != nil {
		t.Fatalf("decode workload b: %v", err)
	}

	// 列表只返回本租户。
	rec = doTenantGPU(t, h, "tenant-a", http.MethodGet, "/api/v1/gpu/workloads", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "wl-b") || !strings.Contains(rec.Body.String(), "wl-a") {
		t.Fatalf("workload list scope wrong: %d %s", rec.Code, rec.Body.String())
	}
	// 按 ID 访问 tenant-b 负载 → 403（含改/删/scale）。
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/gpu/workloads/" + wlB.ID, ""},
		{http.MethodPut, "/api/v1/gpu/workloads/" + wlB.ID, `{"name":"pwned"}`},
		{http.MethodDelete, "/api/v1/gpu/workloads/" + wlB.ID, ""},
		{http.MethodPost, "/api/v1/gpu/workloads/" + wlB.ID + "/scale", `{"replicas":9}`},
	} {
		rec = doTenantGPU(t, h, "tenant-a", tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s: got %d, want 403; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if rec = doTenantGPU(t, h, "tenant-a", http.MethodGet, "/api/v1/gpu/workloads/"+wlA.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("own workload detail: got %d, body=%s", rec.Code, rec.Body.String())
	}
}

func TestFindingA_GPU_QuotaTenantScope(t *testing.T) {
	h := newTenantGPUHandler(t)

	// 替别租户建配额 → 403。
	if rec := doTenantGPU(t, h, "tenant-a", http.MethodPost, "/api/v1/gpu/quotas", `{"tenant_id":"tenant-b","max_gpus":99}`); rec.Code != http.StatusForbidden {
		t.Fatalf("create quota cross-tenant: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	// 不传租户 → 落 A。
	rec := doTenantGPU(t, h, "tenant-a", http.MethodPost, "/api/v1/gpu/quotas", `{"max_gpus":4}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create own quota: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"tenant_id":"tenant-a"`) {
		t.Fatalf("quota tenant not forced to ctx: %s", rec.Body.String())
	}
	// tenant-b 配额。
	if rec = doTenantGPU(t, h, "tenant-b", http.MethodPost, "/api/v1/gpu/quotas", `{"max_gpus":2}`); rec.Code != http.StatusCreated {
		t.Fatalf("create tenant-b quota: got %d, body=%s", rec.Code, rec.Body.String())
	}
	// 列表只看本租户；路径读他租户 → 403。
	rec = doTenantGPU(t, h, "tenant-a", http.MethodGet, "/api/v1/gpu/quotas", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "tenant-b") || !strings.Contains(rec.Body.String(), "tenant-a") {
		t.Fatalf("quota list scope wrong: %d %s", rec.Code, rec.Body.String())
	}
	if rec = doTenantGPU(t, h, "tenant-a", http.MethodGet, "/api/v1/gpu/quotas/tenant-b", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("quota detail cross-tenant: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if rec = doTenantGPU(t, h, "tenant-a", http.MethodGet, "/api/v1/gpu/quotas/tenant-a", ""); rec.Code != http.StatusOK {
		t.Fatalf("own quota detail: got %d, body=%s", rec.Code, rec.Body.String())
	}
}
