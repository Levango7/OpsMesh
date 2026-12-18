// gateway_totp.go — 2FA/TOTP（B1 P0，opt-in）的 HTTP 网关端点。
//
// 密码学内核在 pkg/totp（RFC 6238，stdlib-only）；本文件只做编排与权限。
//
// 端点（全部挂 /api/v1/auth/2fa/，与既有认证流同域）：
//   - POST /api/v1/auth/2fa/enroll    登录态；生成密钥落 pending，返回一次性
//     otpauth URI（扫码绑定），不启用。
//   - POST /api/v1/auth/2fa/activate  登录态；提交一个有效码才激活。
//   - POST /api/v1/auth/2fa/disable   登录态；自服务需当前密码+有效码，
//     或持 user:write 的管理员可关闭任意用户（对齐既有 user:write 语义）。
//   - POST /api/v1/auth/2fa/verify    挑战流；challengeToken + TOTP 码换会话。
//
// 密钥安全（与 store.User 注释同口径）：
//   - secret 本体只在 enroll 响应出现一次（绑定二维码的必需品），此后永不回传；
//   - 登录挑战 token 明文只在 403 响应出现一次，存储侧只存 SHA-256 哈希；
//   - 所有验证码比较经 pkg/totp 的 crypto/subtle 恒定时间路径。
package http

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/pkg/totp"
	authv1 "github.com/Levango7/OpsMesh/services/auth-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/auth"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/cache"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/store"
)

// totpChallengeTTL 登录挑战的有效期。≤120s（任务裁决）——足够一次"看手机→输码"
// 的往返，又把被盗挑战的重放窗口压到最小。挑战**单次有效**（消费即删）。
const totpChallengeTTL = 120 * time.Second

// totpIssuer otpauth URI 的 issuer 段（认证器里展示的应用名）。
const totpIssuer = "OpsMesh"

// issueTOTPChallenge 为已通过口令校验的用户签发一次性登录挑战：
// 32 字节 CSPRNG → hex 明文（响应体）+ SHA-256 哈希（存储，与 refresh token
// 同口径——key 不落明文）。失败即拒绝本次登录（500），绝不降级为"跳过 2FA"。
func (g *Gateway) issueTOTPChallenge(u *store.User) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err // 熵源不可用属系统级故障：宁可不发挑战，不可跳过二因子
	}
	token := hex.EncodeToString(b)
	g.svc.Store().SaveTOTPChallenge(&store.TOTPChallenge{
		TokenHash: auth.HashRefreshToken(token),
		UserID:    u.ID,
		ExpiresAt: time.Now().Add(totpChallengeTTL),
		CreatedAt: time.Now(),
	})
	return token, nil
}

// handleTOTPEnroll POST /api/v1/auth/2fa/enroll：开始 2FA 绑定（opt-in）。
//
// 权限：仅要求有效登录（requirePermission 空权限点语义，同 me/logout）——
// enroll 只能操作调用方自己（userID 取自 token claims，不接受 body 指定目标），
// 租户隔离由"自己的 token 只能指到自己的用户行"结构性保证。
//
// 请求体：空；响应 200 {otpauthUri, secret, issuer, account}。
// secret/URI 只在本响应出现一次；用户未 activate 前账号仍是单因子。
// 已启用 2FA 的用户重复 enroll → 409（防覆盖生效密钥——重绑定须先 disable）。
func (g *Gateway) handleTOTPEnroll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	caller, ok := g.requirePermission(w, r, "")
	if !ok {
		return
	}
	u := g.svc.Store().GetUser(caller.UserId)
	if u == nil || u.Status != "active" {
		writeError(w, http.StatusUnauthorized, "user is not active")
		return
	}
	if u.TOTPEnabled {
		writeError(w, http.StatusConflict, "totp already enabled; disable it first to re-enroll")
		return
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		// 熵源不可用：拒绝 enroll（绝不落空/可预测密钥），与 store 播种同语义。
		writeInternalError(w, r, "handleTOTPEnroll:GenerateSecret", err)
		return
	}
	if err := g.svc.Store().SetTOTPEnrollment(u.ID, secret); err != nil {
		writeInternalError(w, r, "handleTOTPEnroll:SetTOTPEnrollment", err)
		return
	}
	logx.Info(r.Context(), "[gateway] totp enroll started (pending activation)", "service", "auth-svc", "userID", u.ID)
	// secret 与 otpauthUri 一次性下发（扫码绑定必需）；activate 前不生效。
	writeJSON(w, http.StatusOK, map[string]any{
		"otpauthUri": totp.OTPAuthURI(totpIssuer, u.Username, secret),
		"secret":     secret,
		"issuer":     totpIssuer,
		"account":    u.Username,
	})
}

// handleTOTPActivate POST /api/v1/auth/2fa/activate：提交一个有效码才激活。
//
// 权限：有效登录；只激活调用方自己。请求体 {code}。
// 前置：存在 pending enroll（400）；码错 400（不计入登录防爆破计数——
// 调用方已过登录态，激活码只有 ±30s 窗口且绑定 pending 密钥，爆破面由
// activate 自身的登录态门槛与 6 位码空间把守）。
func (g *Gateway) handleTOTPActivate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	caller, ok := g.requirePermission(w, r, "")
	if !ok {
		return
	}
	u := g.svc.Store().GetUser(caller.UserId)
	if u == nil || u.Status != "active" {
		writeError(w, http.StatusUnauthorized, "user is not active")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || totp.NormalizeCode(body.Code) == "" {
		writeError(w, http.StatusBadRequest, "code is required")
		return
	}
	if u.TOTPPendingSecret == "" {
		writeError(w, http.StatusBadRequest, "no pending totp enrollment; call enroll first")
		return
	}
	// 用 pending 密钥验码：确保"能算对码"的是扫码录入了正确密钥的认证器。
	if !totp.Validate(u.TOTPPendingSecret, body.Code, time.Now()) {
		writeError(w, http.StatusBadRequest, "invalid verification code")
		return
	}
	if err := g.svc.Store().ActivateTOTP(u.ID); err != nil {
		// 并发 disable 等导致 pending 消失：如实报 400（幂等竞争，非服务端故障）。
		writeError(w, http.StatusBadRequest, "no pending totp enrollment; call enroll first")
		return
	}
	logx.Info(r.Context(), "[gateway] totp activated", "service", "auth-svc", "userID", u.ID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "enabled"})
}

// handleTOTPDisable POST /api/v1/auth/2fa/disable：关闭 2FA。
//
// 双路（任务裁决"需当前密码+有效码或管理员权限"）：
//   - 自服务（body {password, code}）：验当前密码 + 验当前生效 TOTP 码；
//   - 管理员（body {userID}）：调用方持 user:write（对齐 PUT /users/{id} 的
//     "改这个账号的状态"权限档）即可关闭任意用户，无需码——管理员救援通道
//     （认证器丢失时的合法出口），动作落日志（用户侧审计由 controlplane 代理层补）。
//
// userID 为空 → 自服务路径。自服务路径里 code 在 TOTPEnabled 时必填——
// 只有密码不足以关 2FA（否则"偷到密码"即等于拆除第二因子）。
func (g *Gateway) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	caller, ok := g.requirePermission(w, r, "")
	if !ok {
		return
	}
	var body struct {
		Password string `json:"password"`
		Code     string `json:"code"`
		UserID   string `json:"userID"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	targetID := caller.UserId
	if body.UserID != "" && body.UserID != caller.UserId {
		// 管理员路径：user:write（与 handleUpdateUser 同档；admin 角色天然持有）。
		if !hasPermission(caller, "user:write") {
			writeError(w, http.StatusForbidden, "insufficient permissions")
			return
		}
		targetID = body.UserID
	}
	u := g.svc.Store().GetUser(targetID)
	if u == nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if targetID == caller.UserId {
		// 自服务：必须验当前密码（防会话被劫持后静默拆掉 2FA）。
		if body.Password == "" || !auth.VerifyPassword(u.PasswordHash, body.Password) {
			writeError(w, http.StatusUnauthorized, "password incorrect")
			return
		}
		// 已启用时必须验当前 TOTP 码（双因子完整方可自拆）。
		if u.TOTPEnabled && !totp.Validate(u.TOTPSecret, body.Code, time.Now()) {
			writeError(w, http.StatusUnauthorized, "invalid verification code")
			return
		}
	}
	if err := g.svc.Store().DisableTOTP(targetID); err != nil {
		writeInternalError(w, r, "handleTOTPDisable", err)
		return
	}
	logx.Info(r.Context(), "[gateway] totp disabled", "service", "auth-svc", "userID", targetID,
		"bySelf", targetID == caller.UserId)
	writeJSON(w, http.StatusOK, map[string]string{"status": "disabled"})
}

// handleTOTPVerify POST /api/v1/auth/2fa/verify：用挑战 token + TOTP 码换会话。
//
// 流程：消费挑战（原子读删，单次有效；过期/不存在/重复提交统一 401）→
// 验 TOTP 码（±1 窗口，恒定时间）→ 签发会话（与登录成功同形状）。
//
// 安全要点：
//   - 挑战先消费再验码：同一挑战只允许一次验证尝试——错一次即作废，须重走
//     登录（密码）拿新挑战。把 6 位码的在线爆破面压到"每次密码验证一发"，
//     而非"120 秒内无限发"。
//   - 验码失败计入 loginGuard 账号失败计数（与登录失败同闸——TOTP 码是
//     "第二口令"，必须同受账号锁定保护）；挑战签发侧不计数（密码已验过）。
//   - 响应形状与登录成功一致（user/mustChangePassword/changePasswordToken），
//     前端同一渲染路径即可接管。
func (g *Gateway) handleTOTPVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// IP 令牌桶：verify 与 login 同闸（防绕开 login 端点直接爆破本端点）。
	if !g.guard.allowIP(clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "too many attempts from this IP")
		return
	}
	var body struct {
		ChallengeToken string `json:"challengeToken"`
		Code           string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ChallengeToken == "" {
		writeError(w, http.StatusBadRequest, "challengeToken and code are required")
		return
	}
	// 单次有效：消费即删（过期/不存在/已用 → false）。
	ch, ok := g.svc.Store().ConsumeTOTPChallenge(auth.HashRefreshToken(body.ChallengeToken))
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid or expired challenge")
		return
	}
	u := g.svc.Store().GetUser(ch.UserID)
	if u == nil || u.Status != "active" {
		writeError(w, http.StatusUnauthorized, "invalid or expired challenge")
		return
	}
	if !totp.Validate(u.TOTPSecret, body.Code, time.Now()) {
		// 计入账号失败计数（成功才复位——与 login 同语义），并提示仍需二因子。
		g.guard.recordFail(u.Username)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error":       "invalid verification code",
			"2faRequired": true,
		})
		return
	}
	g.guard.recordSuccess(u.Username)
	// 终局签发：与登录成功同路径（mustChangePassword → 改密专用 token；
	// 否则 at+rt + Cookie + Redis Session + 设备指纹绑定）。
	fp := collectDeviceFP(r)
	resp, err := g.svc.LoginUserWithFP(r.Context(), u, fp)
	if err != nil {
		writeInternalError(w, r, "handleTOTPVerify:issueSession", err)
		return
	}
	g.setCookie(w, accessTokenCookieName, resp.AccessToken, int(resp.ExpiresIn))
	if resp.RefreshToken != "" {
		g.setCookie(w, refreshTokenCookieName, resp.RefreshToken, 7*24*3600)
	}
	if g.sessions != nil && g.sessions.Enabled() && resp.AccessToken != "" {
		sid := sessionIDFromToken(resp.AccessToken)
		if err := g.sessions.Create(&cache.Session{
			SessionID: sid,
			UserID:    resp.User.Id,
			TenantID:  tenantOrDefault(resp.User.TenantId),
			DeviceFP:  fp,
		}); err != nil {
			logx.Error(r.Context(), "[gateway] TOTP verify issueSession: session create 失败", err,
				"service", "auth-svc", "userID", resp.User.Id)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":                g.toPublicUser(resp.User),
		"mustChangePassword":  resp.MustChangePassword,
		"changePasswordToken": resp.ChangePasswordToken,
	})
}

// hasPermission 对 ValidateTokenResponse 的权限展开做点查（requirePermission 的
// 权限判定逻辑的手持形态——disable 的管理员分支需要"先按自服务走、user_id 指向
// 他人时再补权限"的两段式判定，不便直接复用 requirePermission 的先验模式）。
func hasPermission(caller *authv1.ValidateTokenResponse, permission string) bool {
	if caller == nil {
		return false
	}
	for _, p := range caller.Permissions {
		if p == permission {
			return true
		}
	}
	return false
}
