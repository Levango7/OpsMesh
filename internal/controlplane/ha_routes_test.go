package controlplane

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestHAStatus_TrustGatewayHeader 钉死统一 requireProd 后的网关头路径：
// 此前 requirePermission 只认 JWT/Cookie，网关头（X-User-Roles: admin）会被 401。
// 路由本身在 server_lifecycle.go 的 Start() Phase 3 路由表注册（e55b64d7 起）。
func TestHAStatus_TrustGatewayHeader(t *testing.T) {
	s := newHATestServer()
	s.cfg.TrustGatewayHeaders = true
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ha/status", nil)
	req.Header.Set("X-User-Roles", "admin")
	rec := httptest.NewRecorder()
	s.handleHAStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("网关头 admin 访问 HA status 应 200，got %d body=%s", rec.Code, rec.Body.String())
	}
}
