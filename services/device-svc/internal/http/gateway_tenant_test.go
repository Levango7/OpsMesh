// gateway_tenant_test.go — Finding A 跨租户负例（已验签上下文租户 A + 自报租户 B）。
//
// 覆盖：列表 query 租户覆盖、请求体租户覆盖、按 ID 访问/改删/心跳/指标/系统清单/
// 纳管/CMDB/发现任务 的跨租户越权全部被 403 拒绝；同租户与不传自报值仍正常。
package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/store"
)

// newTenantGateway 构造挂上严格租户中间件（RequireTenant，与 main.go 同挂法）的网关。
func newTenantGateway(t *testing.T) *http.ServeMux {
	t.Helper()
	ms := store.NewMemoryStore()
	ms.RegisterDevice(&models.Device{ID: "dev-a", TenantID: "tenant-a", Name: "web-a", IP: "10.0.0.1", Status: "online"})
	ms.RegisterDevice(&models.Device{ID: "dev-b", TenantID: "tenant-b", Name: "web-b", IP: "10.0.0.2", Status: "online"})
	ms.RegisterDevice(&models.Device{ID: "disc-a", TenantID: "tenant-a", IP: "10.0.0.31", Status: "discovered"})
	ms.RegisterDevice(&models.Device{ID: "disc-b", TenantID: "tenant-b", IP: "10.0.0.32", Status: "discovered"})
	ms.RegisterAgent(&models.Agent{ID: "ag-a", TenantID: "tenant-a", Hostname: "host-a", Status: "online"})
	ms.RegisterAgent(&models.Agent{ID: "ag-b", TenantID: "tenant-b", Hostname: "host-b", Status: "online"})
	ms.CreateCI(&models.CI{ID: "ci-a", TenantID: "tenant-a", CiType: "host", Name: "web-a", Status: "active"})
	ms.CreateCI(&models.CI{ID: "ci-b", TenantID: "tenant-b", CiType: "host", Name: "web-b", Status: "active"})

	g := NewGateway(ms, ms, ms, ms, ms, "https://opsmesh.example.com:8443")
	mux := http.NewServeMux()
	// authSecret 空=网关头身份模式；严格中间件无头即 403（与 main 的 RequireTenant 同语义）。
	g.RegisterRoutes(mux, tenant.RequireTenant(""))
	return mux
}

func doTenantReq(t *testing.T, mux *http.ServeMux, tenantID, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestFindingA_DeviceSvc_ListScopedByVerifiedTenant(t *testing.T) {
	mux := newTenantGateway(t)

	// 不带自报租户：按已验签租户 A 过滤，不泄漏 B 的设备。
	rec := doTenantReq(t, mux, "tenant-a", http.MethodGet, "/api/v1/devices", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list devices: got %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "dev-b") {
		t.Fatalf("tenant-a 列表泄漏 tenant-b 设备: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "dev-a") {
		t.Fatalf("tenant-a 列表缺自家设备: %s", rec.Body.String())
	}

	// 自报他租户：403（不再允许 query 覆盖已验签租户）。
	for _, path := range []string{
		"/api/v1/devices?tenantID=tenant-b",
		"/api/v1/agents?tenantID=tenant-b",
		"/api/v1/cmdb/cis?tenantID=tenant-b",
		"/api/v1/discovery/devices?tenantID=tenant-b",
	} {
		rec = doTenantReq(t, mux, "tenant-a", http.MethodGet, path, "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: got %d, want 403; body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// 自报同租户或省略：200 且只看到 A。
	for _, path := range []string{
		"/api/v1/devices?tenantID=tenant-a",
		"/api/v1/agents?tenantID=tenant-a",
		"/api/v1/cmdb/cis?tenantID=tenant-a",
	} {
		rec = doTenantReq(t, mux, "tenant-a", http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: got %d, want 200; body=%s", path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), `"tenant-b"`) {
			t.Fatalf("%s 泄漏 tenant-b 数据: %s", path, rec.Body.String())
		}
	}

	// 发现设备列表按已验签租户过滤。
	rec = doTenantReq(t, mux, "tenant-a", http.MethodGet, "/api/v1/discovery/devices", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "disc-b") || !strings.Contains(rec.Body.String(), "disc-a") {
		t.Fatalf("discovered devices 过滤错误: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestFindingA_DeviceSvc_DetailIDORRejected(t *testing.T) {
	mux := newTenantGateway(t)

	cases := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/devices/dev-b", ""},
		{http.MethodPut, "/api/v1/devices/dev-b", `{"name":"pwned"}`},
		{http.MethodDelete, "/api/v1/devices/dev-b", ""},
		{http.MethodPost, "/api/v1/devices/dev-b/heartbeat", `{"status":"offline"}`},
		{http.MethodGet, "/api/v1/devices/dev-b/status", ""},
		{http.MethodPost, "/api/v1/devices/dev-b/provision", ""},
		{http.MethodPost, "/api/v1/devices/dev-b/provision?tenantID=tenant-b", ""},
		{http.MethodGet, "/api/v1/devices/dev-b/metrics", ""},
		{http.MethodGet, "/api/v1/devices/dev-b/system", ""},
		{http.MethodGet, "/api/v1/agents/ag-b", ""},
		{http.MethodPost, "/api/v1/agents/ag-b/heartbeat", `{"status":"offline"}`},
		{http.MethodGet, "/api/v1/cmdb/cis/ci-b", ""},
		{http.MethodPut, "/api/v1/cmdb/cis/ci-b", `{"name":"pwned"}`},
		{http.MethodDelete, "/api/v1/cmdb/cis/ci-b", ""},
	}
	for _, tc := range cases {
		rec := doTenantReq(t, mux, "tenant-a", tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s: got %d, want 403; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 同租户访问仍 200。
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/api/v1/devices/dev-a"},
		{http.MethodGet, "/api/v1/devices/dev-a/status"},
		{http.MethodGet, "/api/v1/agents/ag-a"},
		{http.MethodGet, "/api/v1/cmdb/cis/ci-a"},
	} {
		rec := doTenantReq(t, mux, "tenant-a", tc.method, tc.path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: got %d, want 200; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestFindingA_DeviceSvc_CreateRejectsBodyTenantOverride(t *testing.T) {
	mux := newTenantGateway(t)

	// 自报他租户 → 403。
	rec := doTenantReq(t, mux, "tenant-a", http.MethodPost, "/api/v1/devices", `{"tenantID":"tenant-b","name":"evil"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create device cross-tenant: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	rec = doTenantReq(t, mux, "tenant-a", http.MethodPost, "/api/v1/agents", `{"tenantID":"tenant-b","hostname":"evil"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create agent cross-tenant: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	rec = doTenantReq(t, mux, "tenant-a", http.MethodPost, "/api/v1/cmdb/cis", `{"tenantID":"tenant-b","name":"evil"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create ci cross-tenant: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}

	// 不传租户：强制落已验签租户 A。
	rec = doTenantReq(t, mux, "tenant-a", http.MethodPost, "/api/v1/devices", `{"name":"ok"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create device: got %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var created models.Device
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created device: %v", err)
	}
	if created.TenantID != "tenant-a" {
		t.Fatalf("created tenantID=%q, want tenant-a", created.TenantID)
	}
}

func TestFindingA_DeviceSvc_DiscoveryJobTenantScope(t *testing.T) {
	mux := newTenantGateway(t)

	// 替别租户建发现任务 → 403。
	rec := doTenantReq(t, mux, "tenant-a", http.MethodPost, "/api/v1/discovery/jobs", `{"tenantID":"tenant-b","cidr":"192.168.1.0/24"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create discovery job cross-tenant: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}

	// 不传租户：落 A；B 不能读该任务。
	rec = doTenantReq(t, mux, "tenant-a", http.MethodPost, "/api/v1/discovery/jobs", `{"cidr":"192.168.1.0/24"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create discovery job: got %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var job models.DiscoveryJob
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	if job.TenantID != "tenant-a" {
		t.Fatalf("job tenantID=%q, want tenant-a", job.TenantID)
	}
	if rec = doTenantReq(t, mux, "tenant-b", http.MethodGet, "/api/v1/discovery/jobs/"+job.ID, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant-b read tenant-a job: got %d, want 403", rec.Code)
	}
	if rec = doTenantReq(t, mux, "tenant-a", http.MethodGet, "/api/v1/discovery/jobs/"+job.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("tenant-a read own job: got %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}
