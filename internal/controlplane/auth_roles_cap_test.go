// auth_roles_cap_test.go — 角色权限上限（perms ⊆ caller.perms）回归测试。
//
// 背景（2026-12 修复）：原实现允许任何持有 role:write 的调用方创建/修改含任意权限的
// 角色，非管理员角色可借此把自己提权到 admin（创建含 admin 权限的角色再挂到自己名下）。
package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEnsureGrantablePermissions(t *testing.T) {
	held := []string{"role:write", "device:read"}
	if over := ensureGrantablePermissions(held, []string{"role:write", "device:read"}); over != "" {
		t.Fatalf("全部已持有应通过，得到越权权限 %q", over)
	}
	if over := ensureGrantablePermissions(held, []string{"role:write", "device:delete"}); over != "device:delete" {
		t.Fatalf("应返回首个未持有权限 device:delete，得到 %q", over)
	}
	if over := ensureGrantablePermissions(nil, []string{"role:write"}); over != "role:write" {
		t.Fatalf("调用方无权限时应拒绝任意授予，得到 %q", over)
	}
	if over := ensureGrantablePermissions(held, nil); over != "" {
		t.Fatalf("空权限列表应通过，得到 %q", over)
	}
}

// TestHandleCreateRole_RejectsUngrantablePermission 验证调用方不能授予自己未持有的权限（403）。
func TestHandleCreateRole_RejectsUngrantablePermission(t *testing.T) {
	s := newAuthTestServer(t)
	auth := loginAsAdmin(t, s)
	body, _ := json.Marshal(map[string]interface{}{
		"name":        "escalated-role",
		"description": "试图授予调用方未持有的权限",
		"permissions": []string{"role:write", "totally:fake-perm"},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/roles", bytes.NewReader(body))
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	s.handleRoles(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("授予未持有权限应返回 403，得到 %d；body=%s", rec.Code, rec.Body.String())
	}
	// 被拒绝后角色不得落库。
	for _, r := range s.store.ListRoles(context.Background()) {
		if r != nil && r.Name == "escalated-role" {
			t.Fatalf("越权角色不应被创建：%+v", r)
		}
	}
}

// TestHandleCreateRole_AllowsHeldPermissions 验证管理员（持有全部预置权限）正常创建角色仍可用。
func TestHandleCreateRole_AllowsHeldPermissions(t *testing.T) {
	s := newAuthTestServer(t)
	auth := loginAsAdmin(t, s)
	body, _ := json.Marshal(map[string]interface{}{
		"name":        "device-reader",
		"description": "只读设备",
		"permissions": []string{"device:read"},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/roles", bytes.NewReader(body))
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	s.handleRoles(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("管理员创建合法角色应返回 201，得到 %d；body=%s", rec.Code, rec.Body.String())
	}
}
