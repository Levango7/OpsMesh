// auth_totp_test.go — B1 2FA 控制面接线的防回归锚（501 语义 + 白名单 + 转发审计）。
//
// 覆盖口径：TOTP 实现权在 auth-svc，控制面只在"未配置对侧/名册未命中"时如实
// 501、绝不伪造"验证失败"或"已启用"；转发路径复用 cutoverTestServer 既有夹具
// （httptest 假 auth-svc + 名册 env），断言管理面 2FA 动作到达对侧并补审计。
package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/controlplane/svcproxy"
)

// Test2FA_NoBackend501 未配置 auth-svc（规则不活跃）时：verify 与管理面端点
// 一律 501 + 指向配置的说明——不伪造 401（那会诱导前端误判"验证码错误"），
// 也不落回本地（本地轨无 TOTP，落回即静默跳过二因子，正是 B1 要堵的洞）。
func Test2FA_NoBackend501(t *testing.T) {
	t.Setenv("AUTH_SVC_PROXY_ENABLED", "")
	s := &Server{}
	for _, path := range []string{
		"/api/v1/auth/2fa/verify",
		"/api/v1/auth/2fa/enroll",
		"/api/v1/auth/2fa/activate",
		"/api/v1/auth/2fa/disable",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		switch path {
		case "/api/v1/auth/2fa/verify":
			s.handleAuth2FAVerify(rec, req)
		case "/api/v1/auth/2fa/enroll":
			s.handleAuth2FAEnroll(rec, req)
		case "/api/v1/auth/2fa/activate":
			s.handleAuth2FAActivate(rec, req)
		case "/api/v1/auth/2fa/disable":
			s.handleAuth2FADisable(rec, req)
		}
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("%s 未配置对侧应 501: got %d, body=%s", path, rec.Code, rec.Body.String())
		}
		var resp struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Error == "" {
			t.Fatalf("%s 501 响应缺 error 说明: %s", path, rec.Body.String())
		}
	}
}

// Test2FA_MethodNotAllowed 非 POST 拒绝（405）。
func Test2FA_MethodNotAllowed(t *testing.T) {
	t.Setenv("AUTH_SVC_PROXY_ENABLED", "")
	s := &Server{}
	rec := httptest.NewRecorder()
	s.handleAuth2FAVerify(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/2fa/verify", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("verify GET 应 405: got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.handleAuth2FAEnroll(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/2fa/enroll", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("enroll GET 应 405: got %d", rec.Code)
	}
}

// Test2FA_SessionRuleWhitelistCovers2FA 聚合代理的会话规则白名单必须放行 2FA
// 子路径——否则控制面原生 /api/v1/auth/2fa/* 的转发（forwardAuthToSvc 经
// RewriteProxyPath 改写）被白名单掐成空路径，verify 全断。
func Test2FA_SessionRuleWhitelistCovers2FA(t *testing.T) {
	rule := svcproxy.Lookup("/api/v1/auth-svc/2fa/verify")
	if rule == nil {
		t.Fatal("auth 会话规则应覆盖 /api/v1/auth-svc/2fa/verify 前缀")
	}
	for _, sub := range []string{"/2fa/enroll", "/2fa/activate", "/2fa/disable", "/2fa/verify"} {
		got := rule.RewriteProxyPath("/api/v1/auth-svc" + sub)
		if got != "/api/v1/auth"+sub {
			t.Errorf("RewriteProxyPath(/api/v1/auth-svc%s) = %q, want /api/v1/auth%s", sub, got, sub)
		}
	}
}

// Test2FA_EnrollForwardRosterAndAudit 名册用户的管理面 2FA 动作转发到对侧并在
// 2xx 后补审计（user_2fa_enroll）；verify 恒转发（挑战 token 只存在于签发侧）。
func Test2FA_EnrollForwardRosterAndAudit(t *testing.T) {
	const name = "cutover-totp"
	s, hits, _ := cutoverTestServer(t, name)
	rosterUser(t, s, name)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/2fa/enroll", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+signedRosterToken(t, s, name))
	s.handleAuth2FAEnroll(rec, req)

	if hits.Load() == 0 {
		t.Fatalf("名册用户的 enroll 未到达对侧: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("对侧 200 时 enroll 应 200: got %d, body=%s", rec.Code, rec.Body.String())
	}
	// 2xx 后补控制面侧审计事件。
	audits := s.store.QueryAudits(context.Background(), "", "user_2fa_enroll", time.Time{}, time.Time{}, 0)
	if len(audits) == 0 {
		t.Fatalf("2xx 后应写 user_2fa_enroll 审计事件（got 0）")
	}

	// verify：挑战 token 是签发侧的不透明串，控制面恒转发（不做名册裁决也到达）。
	hits.Store(0)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/2fa/verify",
		strings.NewReader(`{"challengeToken":"opaque","code":"123456"}`))
	s.handleAuth2FAVerify(rec, req)
	if hits.Load() == 0 {
		t.Fatalf("verify 应恒转发到签发侧: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// Test2FA_NonRoster501 非名册（本地轨）用户的管理面 2FA 请求：501 如实说明——
// 本地轨没有 TOTP，不伪造成功也不转发（转发过去对侧也没有该用户）。
func Test2FA_NonRoster501(t *testing.T) {
	const roster = "cutover-totp-b"
	s, _, _ := cutoverTestServer(t, roster)
	rosterUser(t, s, roster)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/2fa/enroll", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+signedRosterToken(t, s, "not-in-roster"))
	s.handleAuth2FAEnroll(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("非名册用户 enroll 应 501: got %d, body=%s", rec.Code, rec.Body.String())
	}
}

// signedRosterToken 用测试 jwtSecret 签一个名册用户身份 token（tokenUsername 可读）。
func signedRosterToken(t *testing.T, s *Server, username string) string {
	t.Helper()
	tok, err := authctx.SignJWT(authctx.JWTClaims{
		UserID: "test-user", Username: username, Roles: []string{"role-admin"},
		TenantID: "default", ExpiresAt: time.Now().Add(time.Hour),
	}, s.jwtSecret)
	if err != nil {
		t.Fatalf("签 token: %v", err)
	}
	return tok
}
