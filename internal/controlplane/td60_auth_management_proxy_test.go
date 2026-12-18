// td60_auth_management_proxy_test.go 钉住 TD-60 A-1（2026-12-17 修法）：
// auth 管理面（users/roles/permissions）经双轨前缀转发到 auth-svc 的
// /api/v1/users|roles|permissions（此前 v1 裁决是「保持本地 + 明确 404」，
// 管理端点在双轨前缀下恒 404，docs/td60-consistency-2026-11-17.md A-1）。
package controlplane

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/controlplane/svcproxy"
)

// TestAuthManagementProxyRules 静态面：管理路径命中专属 auth 规则、改写到
// auth-svc 网关的真实管理路径、Cookie 投递与域开关属性齐备。
func TestAuthManagementProxyRules(t *testing.T) {
	cases := map[string]string{
		"/api/v1/auth-svc/users":                "/api/v1/users",
		"/api/v1/auth-svc/users/user-1":         "/api/v1/users/user-1",
		"/api/v1/auth-svc/users/user-1/approve": "/api/v1/users/user-1/approve",
		"/api/v1/auth-svc/roles":                "/api/v1/roles",
		"/api/v1/auth-svc/roles/role-1":         "/api/v1/roles/role-1",
		"/api/v1/auth-svc/permissions":          "/api/v1/permissions",
	}
	for p, want := range cases {
		rule := svcproxy.Lookup(p)
		if rule == nil {
			t.Fatalf("%s 应命中 auth 管理面规则", p)
		}
		if rule.Domain != "auth" || rule.EnvKey != "AUTH_SVC_URL" {
			t.Errorf("%s 命中规则 Domain=%s EnvKey=%s, want auth/AUTH_SVC_URL", p, rule.Domain, rule.EnvKey)
		}
		if !rule.ForwardCookie {
			t.Errorf("%s 规则应透传会话 Cookie（auth-svc 自验 token 模型，剥除即恒 401）", p)
		}
		if got := rule.RewriteProxyPath(p); got != want {
			t.Errorf("rewrite(%s) = %q, want %q", p, got, want)
		}
	}
}

// TestAuthManagementProxyGateFollowsDualTrackSwitch 管理面转发与会话端点同受
// AUTH_SVC_PROXY_ENABLED 门控：开关关闭（默认）时不转发，走本地 /api/v1/users
// handler 的世界（双轨前缀 404，与会话端点关闭时的行为一致）。
func TestAuthManagementProxyGateFollowsDualTrackSwitch(t *testing.T) {
	backendCalled := false
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendCalled = true
		_, _ = w.Write([]byte(`{}`))
	}))
	defer backend.Close()
	t.Setenv("AUTH_SVC_URL", backend.URL)
	// 不设 AUTH_SVC_PROXY_ENABLED（默认 false）。

	s := newServiceProxyTestServer()
	auth := loginAsAdmin(t, s)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth-svc/users", nil)
	req.Header.Set("Authorization", auth)
	req.Header.Set("X-Tenant-ID", "default")
	w := httptest.NewRecorder()
	s.handleServiceProxy(w, req)

	if backendCalled {
		t.Fatalf("双轨开关关闭时管理请求被转发到后端（status=%d）——门控失效", w.Code)
	}
	if w.Code != http.StatusNotFound {
		t.Fatalf("开关关闭时 status = %d, want 404; body=%s", w.Code, w.Body.String())
	}
}

// TestAuthManagementProxyForwardsToList 端到端：开关打开后管理列表请求穿闸转发，
// 路径剥域前缀改写到 auth-svc 真实路径、查询串原样保留、会话 Cookie 透传。
func TestAuthManagementProxyForwardsToList(t *testing.T) {
	var gotPath, gotQuery, gotCookie, gotTenant string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotCookie = r.Header.Get("Cookie")
		gotTenant = r.Header.Get("X-Tenant-ID")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"users": [], "total": 0, "page": 1, "pageSize": 2, "hasMore": false}`))
	}))
	defer backend.Close()

	t.Setenv("AUTH_SVC_PROXY_ENABLED", "true")
	t.Setenv("AUTH_SVC_URL", backend.URL)

	s := newServiceProxyTestServer()
	token := strings.TrimPrefix(loginAsAdmin(t, s), "Bearer ")

	// 模拟浏览器路径：只带 HttpOnly Cookie（auth-svc 网关 bearerOrCookie 的消费形态）。
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth-svc/users?page=1&pageSize=2", nil)
	req.AddCookie(&http.Cookie{Name: accessTokenCookieName, Value: token})
	w := httptest.NewRecorder()
	s.handleServiceProxy(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if gotPath != "/api/v1/users" {
		t.Errorf("后端收到路径 %s, want /api/v1/users（管理面前缀应剥除并落到 auth-svc 真实管理路径）", gotPath)
	}
	if gotQuery != "page=1&pageSize=2" {
		t.Errorf("后端收到 query %q, want page=1&pageSize=2（分页参数须透传，TD-60 A-3）", gotQuery)
	}
	if wantCookie := accessTokenCookieName + "=" + token; gotCookie != wantCookie {
		t.Errorf("后端 Cookie %d 字节, want %d 字节——auth 管理面必须透传会话 Cookie（§9.3 方向 A）",
			len(gotCookie), len(wantCookie))
	}
	if gotTenant != "default" {
		t.Errorf("后端 X-Tenant-ID = %q, want default（Cookie JWT 的租户应被注入转发）", gotTenant)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应非 JSON: %v", err)
	}
	if _, ok := body["users"]; !ok {
		t.Errorf("响应缺 users 字段: %v", body)
	}
}

// TestAuthManagementProxyPermDenied 权限分级在管理面同样生效：viewer（仅 *:read）
// POST 建号需 user:write，聚合层即 403，不触达后端（与本地 handleUsers 的
// requirePermission("user:write") 同一边界）。
func TestAuthManagementProxyPermDenied(t *testing.T) {
	backendCalled := false
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendCalled = true
		_, _ = w.Write([]byte(`{}`))
	}))
	defer backend.Close()

	t.Setenv("AUTH_SVC_PROXY_ENABLED", "true")
	t.Setenv("AUTH_SVC_URL", backend.URL)

	s := newServiceProxyTestServer()
	auth := loginAsViewer(t, s)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth-svc/users", strings.NewReader(
		`{"username":"nope","password":"SomePass123!x"}`))
	req.Header.Set("Authorization", auth)
	req.Header.Set("X-Tenant-ID", "default")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleServiceProxy(w, req)

	if backendCalled {
		t.Fatalf("无 user:write 的请求被转发到后端（status=%d）——管理面权限闸失效", w.Code)
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "user:write") {
		t.Errorf("403 应指明缺失权限点 user:write: %s", w.Body.String())
	}
}

// TestAuthSessionProxyPathsStillRewritten 守护收窄改写后会话端点仍按原规则转发。
func TestAuthSessionProxyPathsStillRewritten(t *testing.T) {
	cases := map[string]string{
		"/api/v1/auth-svc/login":           "/api/v1/auth/login",
		"/api/v1/auth-svc/logout":          "/api/v1/auth/logout",
		"/api/v1/auth-svc/refresh":         "/api/v1/auth/refresh",
		"/api/v1/auth-svc/register":        "/api/v1/auth/register",
		"/api/v1/auth-svc/change-password": "/api/v1/auth/change-password",
		"/api/v1/auth-svc/me":              "/api/v1/auth/me",
	}
	for p, want := range cases {
		rule := svcproxy.Lookup(p)
		if rule == nil {
			t.Fatalf("%s 应命中 auth 前缀规则", p)
		}
		if got := rule.RewriteProxyPath(p); got != want {
			t.Errorf("rewrite(%s) = %q, want %q", p, got, want)
		}
	}
	// 非管理/非会话子路径同样不转发（避免未知路径被盲目改写）。
	if got := svcproxy.Lookup("/api/v1/auth-svc/no-such").RewriteProxyPath("/api/v1/auth-svc/no-such"); got != "" {
		t.Errorf("未知 auth 子路径不应改写，got %q", got)
	}
}
