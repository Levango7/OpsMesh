// td60_p2_test.go — TD-60 P2 处置的 controlplane 侧契约测试（2026-12-17 批次）。
//
// 覆盖：
//   - A-7：GET /api/v1/roles/{id} 角色详情（与 auth-svc 同路径 GET 对齐；
//     401 未认证 / 404 不存在 / 200 返回 store.Role）。
package controlplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRoleDetail_GetAlignedWithAuthSvc(t *testing.T) {
	s := newAuthTestServer(t)
	auth := loginAsAdmin(t, s)

	// 200：seed 角色（ID 固定 role-viewer，见 seedRBAC/handleAuthRegister 默认绑定）可直查。
	role := s.store.GetRole(context.Background(), "role-viewer")
	if role == nil {
		t.Fatal("夹具失败：seed 角色 role-viewer 不存在")
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/roles/"+role.ID, nil)
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	s.handleRoleRouting(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET role detail = %d; body=%s", rec.Code, rec.Body.String())
	}

	// 404：不存在的角色（文案与 PUT/DELETE 分支一致）。
	req = httptest.NewRequest(http.MethodGet, "/api/v1/roles/role-no-such", nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	s.handleRoleRouting(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown role = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != `{"error":"role not found"}`+"\n" {
		t.Fatalf("404 文案不符: %s", got)
	}

	// 401：无 token（与列表同口径——仅需有效登录）。
	req = httptest.NewRequest(http.MethodGet, "/api/v1/roles/"+role.ID, nil)
	rec = httptest.NewRecorder()
	s.handleRoleRouting(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET role without token = %d, want 401", rec.Code)
	}
}
