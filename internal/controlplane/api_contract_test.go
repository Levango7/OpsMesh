package controlplane

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestContractAPI_AllEndpointsNot404Or500 对控制面公开端点做冒烟契约：
// 把真实 handler 挂到标准 ServeMux 上逐一请求，断言既不 404（路由未接线）也不 500（内部错误）。
//
// 2026-12-16：原先经 oapi-codegen 生成的 HandlerFromMux/NewClient 探测（api_gen.go，45k 行，
// 生产零调用方），改为直接挂真实 handler —— 测的是生产路由本身，而非生成包装器。
func TestContractAPI_AllEndpointsNot404Or500(t *testing.T) {
	s := newTestServer()
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/readyz", s.handleReadyz)
	mux.HandleFunc("/version", s.handleVersion)
	mux.HandleFunc("/install.sh", s.handleInstallSh)
	mux.HandleFunc("/bin/opsmesh-agent", s.handleServeAgent)
	mux.HandleFunc("/api/v1/devices", s.handleDevices)
	mux.HandleFunc("/api/v1/agents", s.handleAgents)
	mux.HandleFunc("/api/v1/alerts", s.handleAlerts)
	mux.HandleFunc("/api/v1/users", s.handleUsers)
	mux.HandleFunc("/api/v1/roles", s.handleRoles)
	mux.HandleFunc("/api/v1/tenants", s.handleTenants)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	paths := []string{
		"/healthz",
		"/readyz",
		"/version",
		"/install.sh",
		"/bin/opsmesh-agent",
		"/api/v1/devices",
		"/api/v1/agents",
		"/api/v1/alerts",
		"/api/v1/users",
		"/api/v1/roles",
		"/api/v1/tenants",
	}
	client := ts.Client()
	for _, path := range paths {
		req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatalf("new request %s: %v", path, err)
		}
		// demo 模式 + TrustGatewayHeaders：网关头注入租户，让受保护端点走完整 handler 而非 400/401 短路。
		req.Header.Set("X-Tenant-ID", "t1")
		resp, err := client.Do(req)
		if err != nil {
			t.Errorf("GET %s: %v", path, err)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		t.Logf("GET %s -> %d", path, resp.StatusCode)
		if resp.StatusCode == http.StatusNotFound {
			t.Errorf("GET %s returned 404", path)
		}
		if resp.StatusCode == http.StatusInternalServerError {
			t.Errorf("GET %s returned 500: %s", path, body)
		}
	}
}
