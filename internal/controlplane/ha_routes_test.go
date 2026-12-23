package controlplane

import (
	"net/http"
	"net/http/httptest"
	"strings"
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

	// 兼容旧单一入口 /api/v1/ha（ha_ops.go handleHA）：必须已注册而非 404。
	// GET 应 405；POST 非法 JSON 应 400（handleHA 先解码后下发任务）。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ha", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v1/ha 应 405（旧路由已挂载），got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/ha", strings.NewReader("{")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/v1/ha 非法 JSON 应 400（旧路由已挂载），got %d", rec.Code)
	}
}
