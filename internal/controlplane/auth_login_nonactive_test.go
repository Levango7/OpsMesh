// auth_login_nonactive_test.go 钉住 TD-60 A-2 一致性（controlplane 半边）：
// 口令校验通过但账号非 active 时返回 403 + 按状态分文案（pending/disabled/
// rejected/default）；口令错误时统一 401 且不揭示状态（防枚举）。
// auth-svc 侧的镜像半边见 services/auth-svc/internal/http/gateway_td60_auth_test.go
// 的 TestLogin_NonActiveStatusForbidden / TestLogin_NonActiveWrongPasswordStays401
// （其 accountStatusMessage 注释自称与 auth_login.go 本分支逐字一致，本测试钉住原版）。
package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Levango7/OpsMesh/internal/controlplane/credentials"
	"github.com/Levango7/OpsMesh/internal/store"
)

const nonActiveTestPassword = "NonActive123!"

func createNonActiveLoginUser(t *testing.T, s *Server, username, status string) {
	t.Helper()
	hash, err := credentials.HashPassword(nonActiveTestPassword)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	u := &store.User{
		ID: "user-na-" + username, Username: username, TenantID: store.DefaultTenantID,
		PasswordHash: hash, Status: status, RoleIDs: []string{"role-viewer"},
	}
	if s.store.CreateUser(context.Background(), u) == nil {
		t.Fatalf("CreateUser(%s) failed", username)
	}
}

func loginNonActive(t *testing.T, s *Server, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleAuthLogin(rec, req)
	return rec
}

// TestAuthLogin_NonActiveStatusForbidden403：正确口令 + 非 active 状态 → 403 + 分状态文案。
// 文案必须与 auth-svc accountStatusMessage 逐字一致（TD-60 A-2 对齐基线）。
func TestAuthLogin_NonActiveStatusForbidden403(t *testing.T) {
	s := newAuthTestServer(t)
	cases := []struct{ status, want string }{
		{"pending", "account pending admin approval"},
		{"disabled", "account disabled"},
		{"rejected", "account registration rejected"},
		{"suspended", "account not active"},
	}
	for _, tc := range cases {
		name := "na-" + tc.status
		createNonActiveLoginUser(t, s, name, tc.status)

		rec := loginNonActive(t, s, name, nonActiveTestPassword)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s 登录应 403，实际 %d body=%s", tc.status, rec.Code, rec.Body.String())
			continue
		}
		var resp map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Errorf("%s 响应不是 JSON: %v", tc.status, err)
			continue
		}
		if resp["error"] != tc.want {
			t.Errorf("%s 文案 = %q, want %q（与 auth-svc accountStatusMessage 对齐）", tc.status, resp["error"], tc.want)
		}
		for _, ck := range rec.Result().Cookies() {
			if ck.Name == accessTokenCookieName || ck.Name == refreshTokenCookieName {
				t.Errorf("%s 登录被拒后不得下发会话 Cookie %s", tc.status, ck.Name)
			}
		}
	}
}

// TestAuthLogin_NonActiveWrongPasswordStays401：状态只在口令正确后揭示。
// 口令错误的 disabled 账号与不存在用户必须同为 401 + 同一文案（防枚举），
// 与 auth-svc 侧同语义（其文案为 invalid credentials，本侧历史文案为
// invalid username or password——两侧各自内部自洽，状态揭示顺序一致）。
func TestAuthLogin_NonActiveWrongPasswordStays401(t *testing.T) {
	s := newAuthTestServer(t)
	createNonActiveLoginUser(t, s, "na-disabled", "disabled")

	wrong := loginNonActive(t, s, "na-disabled", "wrong-password")
	ghost := loginNonActive(t, s, "ghost-user", "wrong-password")
	if wrong.Code != http.StatusUnauthorized || ghost.Code != http.StatusUnauthorized {
		t.Fatalf("口令错误应为 401：disabled=%d ghost=%d", wrong.Code, ghost.Code)
	}
	if wrong.Body.String() != ghost.Body.String() {
		t.Fatalf("口令错误响应体必须一致（防枚举）：disabled=%s ghost=%s", wrong.Body.String(), ghost.Body.String())
	}
	if !bytes.Contains(wrong.Body.Bytes(), []byte("invalid username or password")) {
		t.Fatalf("口令错误文案不符: %s", wrong.Body.String())
	}

	// 正确口令才看到状态（403 disabled）。
	correct := loginNonActive(t, s, "na-disabled", nonActiveTestPassword)
	if correct.Code != http.StatusForbidden {
		t.Fatalf("正确口令 + disabled 应 403，实际 %d body=%s", correct.Code, correct.Body.String())
	}
}
