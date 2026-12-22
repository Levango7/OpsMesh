// auth_users_tenant_test.go 锁定用户写路径的租户隔离（WorkBuddy 审查 P1 的回归钉）。
//
// 读路径 getUser 早已有「他租户 = 404」判定，但 approve/reject/update/delete
// 四个写路径只经 requirePermission（权限、不含租户），修复前可用本租户管理员
// 直接操作他租户账号。这里同时钉住三件事：
//   - 非平台租户对他租户目标一律 404，且状态/数据不被改动；
//   - 本租户目标仍可正常操作（不是一刀切全拒）；
//   - 平台租户（default）保留跨租户管理能力。
package controlplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Levango7/OpsMesh/internal/controlplane/credentials"
	"github.com/Levango7/OpsMesh/internal/store"
)

func createUserForWriteTest(t *testing.T, s *Server, id, username, tenantID, status string) *store.User {
	t.Helper()
	hash, err := credentials.HashPassword("Tenant123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	u := &store.User{
		ID: id, Username: username, TenantID: tenantID,
		PasswordHash: hash, Status: status, RoleIDs: []string{"role-viewer"},
	}
	if s.store.CreateUser(context.Background(), u) == nil {
		t.Fatalf("CreateUser(%s) failed", id)
	}
	return u
}

func TestUserWriteHandlers_CrossTenantReturns404(t *testing.T) {
	s := newAuthTestServer(t)
	auth := createTenantAdmin(t, s, "acme")
	target := createUserForWriteTest(t, s, "user-other-pending", "other-pending", "other", "pending")

	// approve：不得把他租户 pending 用户激活。
	req := doWithAuth(http.MethodPost, "/api/v1/users/"+target.ID+"/approve", auth, nil)
	rec := httptest.NewRecorder()
	s.handleApproveUser(rec, req, target.ID)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant approve = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.GetUser(context.Background(), target.ID); got == nil || got.Status != "pending" {
		t.Fatalf("cross-tenant approve 不得改变状态: %+v", got)
	}

	// reject：同样不得把他租户用户置为 rejected。
	req = doWithAuth(http.MethodPost, "/api/v1/users/"+target.ID+"/reject", auth, nil)
	rec = httptest.NewRecorder()
	s.handleRejectUser(rec, req, target.ID)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant reject = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.GetUser(context.Background(), target.ID); got == nil || got.Status != "pending" {
		t.Fatalf("cross-tenant reject 不得改变状态: %+v", got)
	}

	// update：不得改写他租户用户的邮箱/角色/状态。
	req = doWithAuth(http.MethodPut, "/api/v1/users/"+target.ID, auth, map[string]interface{}{
		"email": "attacker@example.com", "role_ids": []string{"role-admin"},
	})
	rec = httptest.NewRecorder()
	s.handleUpdateUser(rec, req, target.ID)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant update = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.GetUser(context.Background(), target.ID); got == nil || got.Email == "attacker@example.com" {
		t.Fatalf("cross-tenant update 不得改写目标: %+v", got)
	}

	// delete：不得删除他租户账号。
	req = doWithAuth(http.MethodDelete, "/api/v1/users/"+target.ID, auth, nil)
	rec = httptest.NewRecorder()
	s.handleDeleteUser(rec, req, target.ID)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant delete = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if s.store.GetUser(context.Background(), target.ID) == nil {
		t.Fatal("cross-tenant delete 不得删除目标")
	}
}

func TestUserWriteHandlers_SameTenantStillWorks(t *testing.T) {
	s := newAuthTestServer(t)
	auth := createTenantAdmin(t, s, "acme")
	target := createUserForWriteTest(t, s, "user-acme-pending", "acme-pending", "acme", "pending")

	req := doWithAuth(http.MethodPost, "/api/v1/users/"+target.ID+"/approve", auth, nil)
	rec := httptest.NewRecorder()
	s.handleApproveUser(rec, req, target.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-tenant approve = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.GetUser(context.Background(), target.ID); got == nil || got.Status != "active" {
		t.Fatalf("same-tenant approve 未生效: %+v", got)
	}

	req = doWithAuth(http.MethodPut, "/api/v1/users/"+target.ID, auth, map[string]interface{}{
		"email": "ops@acme.example",
	})
	rec = httptest.NewRecorder()
	s.handleUpdateUser(rec, req, target.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-tenant update = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.GetUser(context.Background(), target.ID); got == nil || got.Email != "ops@acme.example" {
		t.Fatalf("same-tenant update 未生效: %+v", got)
	}

	req = doWithAuth(http.MethodDelete, "/api/v1/users/"+target.ID, auth, nil)
	rec = httptest.NewRecorder()
	s.handleDeleteUser(rec, req, target.ID)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("same-tenant delete = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if s.store.GetUser(context.Background(), target.ID) != nil {
		t.Fatal("same-tenant delete 未生效")
	}
}

func TestUserWriteHandlers_PlatformAdminMayCrossTenant(t *testing.T) {
	s := newAuthTestServer(t)
	auth := loginAsAdmin(t, s)
	target := createUserForWriteTest(t, s, "user-other-platform", "other-platform", "other", "pending")

	req := doWithAuth(http.MethodPost, "/api/v1/users/"+target.ID+"/approve", auth, nil)
	rec := httptest.NewRecorder()
	s.handleApproveUser(rec, req, target.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("platform approve = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	req = doWithAuth(http.MethodDelete, "/api/v1/users/"+target.ID, auth, nil)
	rec = httptest.NewRecorder()
	s.handleDeleteUser(rec, req, target.ID)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("platform delete = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
}
