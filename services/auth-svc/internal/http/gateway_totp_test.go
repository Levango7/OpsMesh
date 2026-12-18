// gateway_totp_test.go — B1 2FA/TOTP 端到端防回归锚。
//
// 覆盖：enroll→activate→登录挑战→verify 发会话全链路；错码拒绝（activate 与
// verify 两侧）；挑战单次有效；disable（自服务密码+码 / 管理员 user:write）后
// 直登恢复；租户/主体隔离（enroll 只动调用方自己）；未认证拒绝。
package http

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/pkg/totp"
	authv1 "github.com/Levango7/OpsMesh/services/auth-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/auth"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/store"
)

// enrollTOTP 以给定登录态完成 enroll，返回（secret, otpauthUri）。
func enrollTOTP(t *testing.T, mux *http.ServeMux, headers map[string]string) (string, string) {
	t.Helper()
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/enroll", "{}", headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll: got %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OtpauthURI string `json:"otpauthUri"`
		Secret     string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("enroll 响应解析失败: %v", err)
	}
	if resp.Secret == "" || !strings.HasPrefix(resp.OtpauthURI, "otpauth://totp/") {
		t.Fatalf("enroll 响应缺 secret/otpauthUri: %s", rec.Body.String())
	}
	return resp.Secret, resp.OtpauthURI
}

// activateTOTP 用 secret 的当前码完成 activate。
func activateTOTP(t *testing.T, mux *http.ServeMux, headers map[string]string, secret string) {
	t.Helper()
	code, err := totp.TOTP(secret, time.Now())
	if err != nil {
		t.Fatalf("算码失败: %v", err)
	}
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/activate", `{"code":"`+code+`"}`, headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate: got %d, body=%s", rec.Code, rec.Body.String())
	}
}

// TestTOTP_EnrollActivateLoginChallengeVerify 端到端：绑定→登录挑战→验码换会话。
func TestTOTP_EnrollActivateLoginChallengeVerify(t *testing.T) {
	g, mux, svc := newTestGateway()
	headers := loginAsAdmin(t, mux, svc)

	secret, uri := enrollTOTP(t, mux, headers)
	// otpauth URI 指向正确 issuer/账号（认证器扫码即用）。
	// label 经 url.PathEscape：':' 是 path 段合法字符（RFC 3986 pchar），
	// 故保留字面冒号而非 %3A——两种形态认证器均接受，断言按生产实际形态。
	if !strings.Contains(uri, "issuer=OpsMesh") || !strings.Contains(uri, "OpsMesh:admin") {
		t.Errorf("otpauth URI label/issuer 不符: %s", uri)
	}
	activateTOTP(t, mux, headers, secret)

	// 密钥已转正、pending 清空；secret 本体不进任何 JSON（user_leak 同口径的 2FA 面）。
	u := svc.Store().GetUserByUsername("admin")
	if u == nil || !u.TOTPEnabled || u.TOTPSecret == "" || u.TOTPPendingSecret != "" {
		t.Fatalf("activate 后用户态不对: enabled=%v pending=%q", u.TOTPEnabled, u.TOTPPendingSecret)
	}

	// 登录：口令正确但必须走挑战——403 + 2faRequired + challengeToken，无会话 Cookie。
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"admin123"}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("登录应 403 挑战: got %d, body=%s", rec.Code, rec.Body.String())
	}
	var challenge struct {
		Error          string `json:"error"`
		FaRequired     bool   `json:"2faRequired"`
		ChallengeToken string `json:"challengeToken"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &challenge)
	if !challenge.FaRequired || challenge.ChallengeToken == "" {
		t.Fatalf("挑战响应缺 2faRequired/challengeToken: %s", rec.Body.String())
	}
	if findCookie(t, rec, "opsmesh_at") != nil || findCookie(t, rec, "opsmesh_rt") != nil {
		t.Fatal("挑战响应不得下发任何会话 Cookie（第二因子未过）")
	}

	// 错码：401 + 2faRequired，且挑战已被消费（单次有效）——同 token 重放无效。
	badCode, _ := totp.TOTP(secret, time.Now().Add(-5*30*time.Second)) // 窗口外邻码
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/verify",
		`{"challengeToken":"`+challenge.ChallengeToken+`","code":"`+badCode+`"}`, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("错码应 401: got %d, body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/verify",
		`{"challengeToken":"`+challenge.ChallengeToken+`","code":"`+badCode+`"}`, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("已消费挑战重放应 401: got %d", rec.Code)
	}

	// 重走登录拿新挑战，正确码换会话：200 + 双 Cookie + user 体。
	// 先重置 IP 令牌桶：本测试在同一 IP 上已做多次门控请求（登录+验码），
	// 防爆破桶（burst=5）会把后续正确码验证误判为 429。桶语义不变，
	// 仅测试隔离——生产路径的单 IP 限流不受影响。
	g.guard.mu.Lock()
	g.guard.ips = make(map[string]*guardRateRec)
	g.guard.mu.Unlock()
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"admin123"}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("重新挑战应 403: got %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &challenge)
	code, err := totp.TOTP(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/verify",
		`{"challengeToken":"`+challenge.ChallengeToken+`","code":"`+code+`"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("正确码应 200: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if findCookie(t, rec, "opsmesh_at") == nil || findCookie(t, rec, "opsmesh_rt") == nil {
		t.Fatal("verify 成功应写双会话 Cookie")
	}
	var okResp struct {
		User map[string]any `json:"user"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &okResp)
	if okResp.User["id"] != "user-admin" {
		t.Fatalf("verify 响应 user.id = %v, want user-admin", okResp.User["id"])
	}

	// 旧登录面不再直登：再次 login 仍被挑战拦下（二因子持续生效）。
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"admin123"}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("启用 2FA 后 login 应恒 403: got %d", rec.Code)
	}
}

// TestTOTP_ActivateRequiresValidCode activate 错码拒绝；pending 未建立时 400。
func TestTOTP_ActivateRequiresValidCode(t *testing.T) {
	_, mux, svc := newTestGateway()
	headers := loginAsAdmin(t, mux, svc)

	// 未 enroll 直接 activate → 400。
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/activate", `{"code":"123456"}`, headers)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("无 pending 时 activate 应 400: got %d", rec.Code)
	}

	secret, _ := enrollTOTP(t, mux, headers)
	// 错码拒绝（取当前码翻一位，杜绝"恰为真码"的百万分之一巧合），且未误启用。
	wrong, _ := totp.TOTP(secret, time.Now())
	if wrong[len(wrong)-1] == '0' {
		wrong = wrong[:len(wrong)-1] + "1"
	} else {
		wrong = wrong[:len(wrong)-1] + "0"
	}
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/activate", `{"code":"`+wrong+`"}`, headers)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("错码 activate 应 400: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if u := svc.Store().GetUserByUsername("admin"); u.TOTPEnabled {
		t.Fatal("activate 错码后不得启用")
	}
	// 正确码放行（时序上重算一次避免步界翻转）。
	code, _ := totp.TOTP(secret, time.Now())
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/activate", `{"code":"`+code+`"}`, headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("正确码 activate 应 200: got %d, body=%s", rec.Code, rec.Body.String())
	}
}

// TestTOTP_DisableSelfRequiresPasswordAndCode 自服务关闭需密码+当前码；成功后直登。
func TestTOTP_DisableSelfRequiresPasswordAndCode(t *testing.T) {
	_, mux, svc := newTestGateway()
	headers := loginAsAdmin(t, mux, svc)
	secret, _ := enrollTOTP(t, mux, headers)
	activateTOTP(t, mux, headers, secret)

	// 只给密码不给码：401。
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/disable", `{"password":"admin123"}`, headers)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("缺码 disable 应 401: got %d", rec.Code)
	}
	// 密码错：401。
	code, _ := totp.TOTP(secret, time.Now())
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/disable",
		`{"password":"wrong-pass","code":"`+code+`"}`, headers)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("密码错 disable 应 401: got %d", rec.Code)
	}
	// 密码+码齐全：200，三件套清空，随后 login 直发会话（不再挑战）。
	code, _ = totp.TOTP(secret, time.Now())
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/disable",
		`{"password":"admin123","code":"`+code+`"}`, headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("自服务 disable 应 200: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if u := svc.Store().GetUserByUsername("admin"); u.TOTPEnabled || u.TOTPSecret != "" || u.TOTPPendingSecret != "" {
		t.Fatalf("disable 后三件套应清空: %+v", u)
	}
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"admin123"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable 后应直登 200: got %d, body=%s", rec.Code, rec.Body.String())
	}
}

// TestTOTP_DisableByAdmin 管理员（user:write）可关他人 2FA；低权限用户不可。
func TestTOTP_DisableByAdmin(t *testing.T) {
	_, mux, svc := newTestGateway()
	adminHeaders := loginAsAdmin(t, mux, svc)

	// 造一个启用 2FA 的普通用户（viewer 角色，无 user:write）。
	created, err := svc.CreateUser(context.Background(), &authv1.CreateUserRequest{
		Username: "user-bob",
		Password: "Bob-Strong-Pw1!",
	})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	bobHeaders := mustLogin(t, mux, "user-bob", "Bob-Strong-Pw1!")
	secret, _ := enrollTOTP(t, mux, bobHeaders)
	activateTOTP(t, mux, bobHeaders, secret)

	// bob（无 user:write）试图关 admin：403。
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/disable",
		`{"userID":"user-admin"}`, bobHeaders)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无 user:write 的管理员关闭应 403: got %d", rec.Code)
	}
	// admin 关 bob：200；bob 三件套清空。
	rec = doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/disable",
		`{"userID":"`+created.Id+`"}`, adminHeaders)
	if rec.Code != http.StatusOK {
		t.Fatalf("管理员 disable 应 200: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if got := svc.Store().GetUser(created.Id); got.TOTPEnabled {
		t.Fatal("管理员 disable 后 bob 仍启用")
	}
}

// TestTOTP_EnrollIsSelfScoped enroll/activate 只作用调用方自己：无 body 目标参数，
// 且他人账号状态不被触碰（租户/主体隔离的结构性保证）。
func TestTOTP_EnrollIsSelfScoped(t *testing.T) {
	_, mux, svc := newTestGateway()
	headers := loginAsAdmin(t, mux, svc)

	created, err := svc.CreateUser(context.Background(), &authv1.CreateUserRequest{
		Username: "user-carol",
		Password: "Carol-Strong-Pw1!",
	})
	if err != nil {
		t.Fatalf("create carol: %v", err)
	}

	secret, _ := enrollTOTP(t, mux, headers)
	activateTOTP(t, mux, headers, secret)

	// carol 完全未被触碰：无 secret、未启用。
	c := svc.Store().GetUser(created.Id)
	if c == nil || c.TOTPEnabled || c.TOTPSecret != "" || c.TOTPPendingSecret != "" {
		t.Fatalf("enroll 污染了他人账号: %+v", c)
	}
	// enroll 响应只属于 caller：store 里只有 admin 带 pending→生效密钥。
	a := svc.Store().GetUserByUsername("admin")
	if !a.TOTPEnabled || a.TOTPSecret == "" {
		t.Fatal("caller 自身的 2FA 未生效")
	}
}

// TestTOTP_RequiresAuthentication 未认证请求 401（四端点全数）。
func TestTOTP_RequiresAuthentication(t *testing.T) {
	_, mux, _ := newTestGateway()
	for _, ep := range []string{"enroll", "activate", "disable"} {
		rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/"+ep, "{}", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s 未认证应 401: got %d", ep, rec.Code)
		}
	}
	// verify 只需要挑战 token：无/错挑战 401（而非 403）。
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/verify",
		`{"challengeToken":"bogus","code":"123456"}`, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("verify 无效挑战应 401: got %d", rec.Code)
	}
}

// TestTOTP_ChallengeTokenNotStoredInPlaintext 挑战只存哈希：拿到明文 token 后
// 无法在 store 中按明文命中（存储侧口径与 refresh_tokens 一致）。
func TestTOTP_ChallengeTokenNotStoredInPlaintext(t *testing.T) {
	_, mux, svc := newTestGateway()
	headers := loginAsAdmin(t, mux, svc)
	secret, _ := enrollTOTP(t, mux, headers)
	activateTOTP(t, mux, headers, secret)

	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"admin123"}`, nil)
	var ch struct {
		ChallengeToken string `json:"challengeToken"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ch)
	if ch.ChallengeToken == "" {
		t.Fatal("无挑战 token")
	}
	if _, ok := svc.Store().ConsumeTOTPChallenge(auth.HashRefreshToken(ch.ChallengeToken)); !ok {
		t.Fatal("明文 token 应能经哈希命中（哈希口径自洽）")
	}
	// 消费后即删：同一明文第二次不再命中（单次有效在 store 层亦成立）。
	if _, ok := svc.Store().ConsumeTOTPChallenge(auth.HashRefreshToken(ch.ChallengeToken)); ok {
		t.Fatal("挑战应单次有效（store 层读删）")
	}
}

// TestTOTP_ChallengeExpiry 挑战过期拒绝（120s TTL 语义：过期视同不存在）。
func TestTOTP_ChallengeExpiry(t *testing.T) {
	_, mux, svc := newTestGateway()
	// 直接向 store 塞一条已过期挑战（绕开登录流，钉住 store 层过期判定）。
	svc.Store().SaveTOTPChallenge(&store.TOTPChallenge{
		TokenHash: auth.HashRefreshToken("expired-token"),
		UserID:    "user-admin",
		ExpiresAt: time.Now().Add(-time.Second),
		CreatedAt: time.Now().Add(-2 * time.Second),
	})
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/2fa/verify",
		`{"challengeToken":"expired-token","code":"123456"}`, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("过期挑战应 401: got %d", rec.Code)
	}
}

// mustLogin 以指定账号登录拿 Cookie 头（密码已正确的活跃用户）。
func mustLogin(t *testing.T, mux *http.ServeMux, username, password string) map[string]string {
	t.Helper()
	rec := doReq(t, mux, http.MethodPost, "/api/v1/auth/login",
		`{"username":"`+username+`","password":"`+password+`"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s: got %d, body=%s", username, rec.Code, rec.Body.String())
	}
	at := findCookie(t, rec, "opsmesh_at")
	if at == nil {
		t.Fatal("无 opsmesh_at Cookie")
	}
	return map[string]string{"Cookie": "opsmesh_at=" + at.Value}
}
