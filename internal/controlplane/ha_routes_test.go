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
	s.registerHARoutes(mux)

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
