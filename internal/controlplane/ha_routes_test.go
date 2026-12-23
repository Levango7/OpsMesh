package controlplane

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestHARoutesRegistered 钉死 HA 管理面 4 条路由已挂载（此前 ha.go 实现了 handler 但从未注册 ⇒ 404 dead handler）。
// health 匿名 200；status 无 token 401、admin 200。
func TestHARoutesRegistered(t *testing.T) {
	s := newHATestServer()
	mux := http.NewServeMux()
	s.registerControlplaneHARoutes(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ha/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/ha/health 应匿名 200，got %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ha/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/ha/status 无 token 应 401，got %d", rec.Code)
	}

	auth := loginAsAdmin(t, s)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ha/status", nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/ha/status admin 应 200，got %d body=%s", rec.Code, rec.Body.String())
	}
}

// TestHARoutesRegistered_TrustGatewayHeader 钉死统一 requireProd 后的网关头路径：
// 此前 requirePermission 只认 JWT/Cookie，网关头（X-User-Roles: admin）会被 401。
func TestHARoutesRegistered_TrustGatewayHeader(t *testing.T) {
	s := newHATestServer()
	s.cfg.TrustGatewayHeaders = true
	mux := http.NewServeMux()
	s.registerControlplaneHARoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ha/status", nil)
	req.Header.Set("X-User-Roles", "admin")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("网关头 admin 访问 HA status 应 200，got %d body=%s", rec.Code, rec.Body.String())
	}
}
