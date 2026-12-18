// Package http 提供 auth-svc 的 HTTP 网关（REST API，方案 B 用户中心后端）。
//
// 设计原则（A1，2026-09-09 方案 V2 风险审核后）：
//   - **默认关闭**：AUTH_SVC_HTTP_ENABLED=false 时网关不注册任何路由——杜绝与
//     controlplane 并存期的双轨 Cookie 互写冲突（R1）；controlplane 仍是唯一登录入口。
//   - **controlplane 零触碰**：方案 B 约束——controlplane 的 121 处 requireProd/
//     ParseHSJWT 本地验签一个字不动；本网关是平行用户中心（数据边界：在 auth-svc
//     注册的用户只在 auth-svc 生效，R8 文档声明）。
//   - Cookie 语义与 controlplane/auth.go setCookie 逐字段对齐（R1/R2）：
//     opsmesh_at / opsmesh_rt，Path=/、HttpOnly、SameSite=Lax、Secure 条件启用。
//   - refresh 只写 Cookie 不返回 token body（R2：前端 request.js refreshing 单飞
//     契约——postEmpty 只查 status，body 不消费）。
//   - change-password 只走 token 模式（R4）：从 Cookie/Authorization 读 token
//     解析 userID，绝不接受 body.user_id 直调（防 HTTP 化后越权改密）。
//   - DeviceFP（R3）：login/refresh 从 X-Device-FP 头读取，签发绑定+刷新校验
//     （空 FP 兼容旧客户端）。
//   - 注册审批（R6）：Register 仅 HTTP 端点（不动 gRPC proto），默认 Status=pending
//     须 admin approve（controlplane --allow-public-register=false 同安全基线）。
package http

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/logx"
	authv1 "github.com/Levango7/OpsMesh/services/auth-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/auth"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/cache"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/store"
)

// Cookie 名与 TTL 与 controlplane/auth.go:56-59 逐字一致（跨入口互换的前提）。
const (
	accessTokenCookieName  = "opsmesh_at"
	refreshTokenCookieName = "opsmesh_rt"
)

// Gateway 持有 HTTP handler 依赖。
type Gateway struct {
	svc            *service.Service
	cookieSecure   bool
	publicRegister bool                // 公开注册闸门（对齐 controlplane --public-register）
	guard          *loginGuard         // A2 防爆破（login/register/change-password 入口）
	deviceFP       *deviceFPManager    // 设备指纹管理（TD-60）
	sessions       *cache.SessionStore // Redis Session 存储（可为 nil=JWT 无状态模式）
}

// NewGateway 构造 Gateway。cookieSecure 由 main 注入（AUTH_SVC_HTTP_COOKIE_SECURE
// 显式配置，或 TLS 推断——与 controlplane cookieSecure 同语义）。
//
// 向后兼容：不带 Redis/DeviceFP 参数的构造走纯内存模式（测试用）。
func NewGateway(svc *service.Service, cookieSecure bool) *Gateway {
	return &Gateway{
		svc:            svc,
		cookieSecure:   cookieSecure,
		publicRegister: true, // 与 controlplane --public-register 默认 true 对齐
		guard:          newLoginGuard(),
		deviceFP:       newDeviceFPManager(nil, false), // 默认关闭设备指纹校验（测试兼容）
	}
}

// GatewayConfig 封装 Gateway 构造的可选安全配置（TD-60）。
type GatewayConfig struct {
	Cache           *cache.Cache        // Redis 缓存（nil=纯内存）
	DeviceFPEnabled bool                // 设备指纹校验开关
	Sessions        *cache.SessionStore // Redis Session 存储（nil=JWT 无状态）
	PublicRegister  bool                // 公开注册闸门（对齐 controlplane --public-register）
}

// NewGatewayWithConfig 构造带安全配置的 Gateway（TD-60 增强）。
//
// cache 非 nil 时：loginGuard 走 Redis 后端（多副本共享失败计数），
// deviceFPManager 走 Redis 存储已知设备集合。
// sessions 非 nil 时：启用 Redis Session 存储；否则降级为 JWT 无状态模式。
func NewGatewayWithConfig(svc *service.Service, cookieSecure bool, gc *GatewayConfig) *Gateway {
	g := &Gateway{
		svc:            svc,
		cookieSecure:   cookieSecure,
		publicRegister: gc.PublicRegister,
		sessions:       gc.Sessions,
	}
	if gc.Cache != nil {
		g.guard = newLoginGuardWithCache(gc.Cache)
		g.deviceFP = newDeviceFPManager(gc.Cache, gc.DeviceFPEnabled)
	} else {
		g.guard = newLoginGuard()
		g.deviceFP = newDeviceFPManager(nil, gc.DeviceFPEnabled)
	}
	return g
}

// clientIP 提取客户端 IP（httptest 场景 RemoteAddr 可靠；代理场景留待部署层
// X-Forwarded-For 处理——与 controlplane 同限制，MVP 直连语义）。
func clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}

// setCookie 与 controlplane setCookie 逐字段对齐（R1：同名 Cookie 语义必须一致）。
func (g *Gateway) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   g.cookieSecure,
	})
}

// clearCookies 清空双 Cookie（logout；与 controlplane 清除语义一致：空值 + MaxAge -1）。
func (g *Gateway) clearCookies(w http.ResponseWriter) {
	g.setCookie(w, accessTokenCookieName, "", -1)
	g.setCookie(w, refreshTokenCookieName, "", -1)
}

// RegisterRoutes 注册全部 HTTP 路由。仅当 HTTP 网关启用（R1 开关）时由 main 调用。
func (g *Gateway) RegisterRoutes(mux *http.ServeMux) {
	// 认证流（Cookie 语义端点——与前端 web/enterprise/src/api/auth.js 契约对齐）。
	mux.HandleFunc("/api/v1/auth/login", g.handleLogin)
	mux.HandleFunc("/api/v1/auth/logout", g.handleLogout)
	mux.HandleFunc("/api/v1/auth/refresh", g.handleRefresh)
	mux.HandleFunc("/api/v1/auth/register", g.handleRegister)
	mux.HandleFunc("/api/v1/auth/change-password", g.handleChangePassword)
	mux.HandleFunc("/api/v1/auth/me", g.handleMe)

	// 2FA/TOTP（B1，opt-in）：注册/激活/关闭走登录态，verify 走一次性挑战 token。
	mux.HandleFunc("/api/v1/auth/2fa/enroll", g.handleTOTPEnroll)
	mux.HandleFunc("/api/v1/auth/2fa/activate", g.handleTOTPActivate)
	mux.HandleFunc("/api/v1/auth/2fa/disable", g.handleTOTPDisable)
	mux.HandleFunc("/api/v1/auth/2fa/verify", g.handleTOTPVerify)

	// 用户/角色/权限管理（与 controlplane /users /roles /permissions 路径一致）。
	// users 列表需要调用方租户（P0-6 同口径的租户隔离），故走带 caller 的包装。
	mux.HandleFunc("/api/v1/users", g.managementHandlerWithCaller("user", g.handleUsers))
	mux.HandleFunc("/api/v1/users/", g.managementHandler("user", g.handleUserDetail))
	mux.HandleFunc("/api/v1/roles", g.managementHandler("role", g.handleRoles))
	mux.HandleFunc("/api/v1/roles/", g.managementHandler("role", g.handleRoleDetail))
	mux.HandleFunc("/api/v1/permissions", g.managementHandler("permission", g.handlePermissions))
}

// managementHandler 统一保护管理路由；认证端点不经过此中间件。
// 角色/权限查询与 controlplane 一致，允许有效登录用户访问。
// auth-svc 已定义 user:approve 权限，审批由 user:approve 门控（对齐 controlplane）。
func (g *Gateway) managementHandler(resource string, next http.HandlerFunc) http.HandlerFunc {
	return g.managementHandlerWithCaller(resource, func(w http.ResponseWriter, r *http.Request, _ *authv1.ValidateTokenResponse) {
		next(w, r)
	})
}

// managementHandlerWithCaller 与 managementHandler 同语义，额外把已验证的
// token claims 传给 handler（列表类端点需要调用方租户做行级隔离）。
func (g *Gateway) managementHandlerWithCaller(resource string, next func(http.ResponseWriter, *http.Request, *authv1.ValidateTokenResponse)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		permission := resource + ":write"
		switch r.Method {
		case http.MethodGet:
			permission = resource + ":read"
			if resource == "role" || resource == "permission" {
				permission = ""
			}
		case http.MethodDelete:
			permission = resource + ":delete"
		}
		caller, ok := g.requirePermission(w, r, permission)
		if !ok {
			return
		}
		next(w, r, caller)
	}
}

// ============ 认证流 ============

// handleLogin POST /api/v1/auth/login {username,password} → 双 HttpOnly Cookie。
//
// 首登 mustChangePassword：与 controlplane 同语义——不签常规 at+rt，签 5min 改密
// 专用 token 进 opsmesh_at Cookie，响应体带 MustChangePassword=true + ChangePasswordToken。
//
// TD-60 增强：
//   - 设备指纹采集（X-Device-FP 头优先，否则 UA+IP+TLS 合成）
//   - 未知设备触发二次验证（响应 needMFA=true，前端引导 MFA/邮箱确认）
//
// B1 2FA 增强：TOTPEnabled 用户口令通过后【不】签发会话——先发一次性挑战
// （403 + 2faRequired + challengeToken，TTL ≤120s），凭码经 /2fa/verify 换会话。
// 语义与首登 mustChangePassword 的"口令过但不发全量 token"同构：第二因子缺失
// 就不落会话凭证。口令校验改为先经 svc.Authenticate 单次完成（不再经
// LoginWithFP 二次 bcrypt），TOTP 未启用用户的后续签发走 LoginUserWithFP，
// Cookie/Session/needMFA 语义逐字段不变。
func (g *Gateway) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Username == "" || body.Password == "" {
		writeError(w, http.StatusBadRequest, "username and password are required")
		return
	}
	// A2 防爆破两道闸（与 controlplane loginGuard 同参数）：
	// IP 令牌桶（429）+ 账号锁定（423 Locked 语义，此处用 429 统一——与
	// controlplane 一致：账号锁定同样以"拒绝"呈现，不区分码，防探测锁定状态）。
	if !g.guard.allowIP(clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "too many attempts from this IP")
		return
	}
	if g.guard.accountLocked(body.Username) {
		writeError(w, http.StatusTooManyRequests, "account temporarily locked")
		return
	}
	u, err := g.svc.Authenticate(r.Context(), body.Username, body.Password)
	if err != nil {
		// 口令已校验通过、仅账号状态阻断：此时才允许透露状态（与 controlplane
		// auth_login.go:208-221 完全同序）。失败/成功计数都不动——controlplane
		// 对该分支同样不 RecordFail、不 ResetFail。
		var inactive *service.AccountInactiveError
		if errors.As(err, &inactive) {
			writeError(w, http.StatusForbidden, accountStatusMessage(inactive.Status))
			return
		}
		// 失败计入账号锁定计数（成功才复位——与 controlplane 同语义）。
		g.guard.recordFail(body.Username)
		// 统一 401（不区分"用户不存在/密码错"——防用户名枚举，controlplane 同语义）。
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	g.guard.recordSuccess(body.Username)

	// B1 2FA：已启用 TOTP 的用户在此止步——发一次性挑战，不发会话凭证。
	// 403（与"口令已过、被状态阻断"的语义一致）；挑战签发不复位也不累计
	// 防爆破计数（recordSuccess 已执行；爆破面由挑战的单次有效 + verify 侧
	// 限流把守，见 handleTOTPVerify）。
	if u.TOTPEnabled {
		challenge, err := g.issueTOTPChallenge(u)
		if err != nil {
			writeInternalError(w, r, "handleLogin:issueTOTPChallenge", err)
			return
		}
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error":              "totp verification required",
			"2faRequired":        true,
			"challengeToken":     challenge,
			"challengeExpiresIn": int(totpChallengeTTL.Seconds()),
		})
		return
	}

	// TD-60 设备指纹采集：X-Device-FP 头优先，否则 UA+IP+TLS 合成。
	fp := collectDeviceFP(r)
	resp, err := g.svc.LoginUserWithFP(r.Context(), u, fp)
	if err != nil {
		// 口令已验证通过才会走到这里；签发失败按服务端故障处理（不记失败计数）。
		writeInternalError(w, r, "handleLogin:issueSession", err)
		return
	}

	// TD-60 设备指纹校验：未知设备触发二次验证。
	// 登录成功后检查设备是否已知；未知设备注册并标记 needMFA。
	// needMFA=true 时仍下发 token（用户已通过密码验证），前端据 needMFA 引导 MFA 确认。
	_, needMFA := g.deviceFP.checkAndRegister(resp.User.Id, fp)

	// at 写 Cookie；rt 仅常规登录写（首登改密流不写 rt——与 controlplane 一致）。
	g.setCookie(w, accessTokenCookieName, resp.AccessToken, int(resp.ExpiresIn))
	if resp.RefreshToken != "" {
		g.setCookie(w, refreshTokenCookieName, resp.RefreshToken, 7*24*3600)
	}
	// TD-60 创建 Redis Session（可用时；降级 no-op）。
	if g.sessions != nil && g.sessions.Enabled() && resp.AccessToken != "" {
		sid := sessionIDFromToken(resp.AccessToken)
		_ = g.sessions.Create(&cache.Session{
			SessionID: sid,
			UserID:    resp.User.Id,
			TenantID:  "default",
			DeviceFP:  fp,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":                g.toPublicUser(resp.User),
		"mustChangePassword":  resp.MustChangePassword,
		"changePasswordToken": resp.ChangePasswordToken,
		"needMFA":             needMFA,
		"deviceFP":            fp != "", // 标记是否绑定了设备指纹
	})
}

// accountStatusMessage 返回与 controlplane auth_login.go:211-220 逐字一致的状态文案。
// 仅可在口令校验成功后调用（见 service.authenticate 的顺序约束）。
func accountStatusMessage(status string) string {
	switch status {
	case "pending":
		return "account pending admin approval"
	case "disabled":
		return "account disabled"
	case "rejected":
		return "account registration rejected"
	default:
		return "account not active"
	}
}

// handleLogout POST /api/v1/auth/logout → 清双 Cookie + 吊销（jti 黑名单 + rt 删除 + Session 撤销）。
func (g *Gateway) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	at := readCookie(r, accessTokenCookieName)
	rt := readCookie(r, refreshTokenCookieName)
	// TD-60 Session 撤销（Redis 可用时即时失效；不可用时 JWT 黑名单兜底）。
	// sessionID = SHA-256(access token)，与 handleLogin 创建时一致。
	// 审计整改批次2：不再静默跳过——未启用时在响应中如实标注 sessionRevocation。
	sessionRevocation := "revoked"
	if g.sessions == nil || !g.sessions.Enabled() {
		sessionRevocation = "unavailable (Redis disabled): access token remains valid until expiry; jti blacklist + refresh-token deletion applied"
	} else if at != "" {
		if err := g.sessions.Revoke(sessionIDFromToken(at)); err != nil {
			sessionRevocation = "failed: " + err.Error()
			logx.Error(r.Context(), "[gateway] logout: session revoke failed", err, "service", "auth-svc")
		}
	}
	// 复用 service.Logout（jti 黑名单 + rt 删除）。
	_, _ = g.svc.Logout(r.Context(), &authv1.LogoutRequest{
		AccessToken:  at,
		RefreshToken: rt,
	})
	g.clearCookies(w)
	// TD-60 A-5：补 "message":"logged out"，与 controlplane auth_login.go 登出响应
	// 逐字对齐（前端不消费体；保留 status/sessionRevocation 诊断键，纯增量）。
	writeJSON(w, http.StatusOK, map[string]string{
		"status":            "ok",
		"message":           "logged out",
		"sessionRevocation": sessionRevocation,
	})
}

// handleRefresh POST /api/v1/auth/refresh → 静默旋转（R2：只写 Cookie，无 token body）。
//
// 前端 request.js 的 refreshing 单飞依赖本端点语义与 controlplane 一致：
// 200 + Set-Cookie×2，body 不被消费。
func (g *Gateway) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	rt := readCookie(r, refreshTokenCookieName)
	if rt == "" {
		writeError(w, http.StatusUnauthorized, "no refresh token")
		return
	}
	resp, err := g.svc.RefreshTokenWithFP(r.Context(), rt, collectDeviceFP(r), "")
	if err != nil {
		// 刷新失败清 Cookie（与 controlplane 同语义：会话终局，防残 Cookie 误导）。
		g.clearCookies(w)
		writeError(w, http.StatusUnauthorized, "refresh failed")
		return
	}
	g.setCookie(w, accessTokenCookieName, resp.AccessToken, int(resp.ExpiresIn))
	g.setCookie(w, refreshTokenCookieName, resp.RefreshToken, 7*24*3600)
	// TD-60 A-5：补 "user"（经 toPublicUser 脱敏），与 controlplane refresh 响应体
	// {"user": …} 对齐（前端 postEmpty 只查状态码，body 不被消费；纯增量无破坏）。
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"user":   g.toPublicUser(resp.User),
	})
}

// handleRegister POST /api/v1/auth/register {username,password,email} → 201 pending。
//
// 安全基线（R6）：注册默认 Status=pending 须 admin 审批（controlplane
// --allow-public-register=false 同语义；立即签发 token 的免审批模式不进 HTTP 层）。
//
// TD-60 A-2 契约对齐（docs/td60-auth-consistency-report.md §2.1）：
//   - 公开注册闸门：PublicRegister=false 时 403（对齐 controlplane
//     auth_login.go:44 的 --public-register=false 语义），仅管理员可建用户；
//   - pending 原子化：创建即定 Status=pending（store.CreateUser 尊重非空 Status），
//     取代原先「CreateUser(默认 active) → 再 UpdateUser 回写 pending」的两步。
//     旧写法的窗口期内账号为 active 且口令已落库，可被登录；新写法下
//     未审批 + 口令尚未写入，登录必然失败（active 校验与口令校验双重挡住）。
func (g *Gateway) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// 公开注册闸门（对齐 controlplane auth_login.go:44）。
	if !g.publicRegister {
		writeError(w, http.StatusForbidden, "public registration is disabled")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Email    string `json:"email"`
		TenantID string `json:"tenant_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Username == "" || body.Password == "" {
		writeError(w, http.StatusBadRequest, "username and password are required")
		return
	}
	// A2 防爆破：注册入口同样过 IP 令牌桶（与 controlplane loginGuard 挂注册端点同语义）。
	if !g.guard.allowIP(clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "too many attempts from this IP")
		return
	}
	// A2 强口令校验（与 controlplane validateStrongPassword 同规则集）。
	if msg := validateStrongPassword(body.Password); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	// 原子创建为 pending：单次落库即终态，无「先 active 再回写」的窗口期。
	// 默认角色 role-viewer（只读）：与 controlplane auth_login.go:103 的注册默认
	// viewer 同语义。先校验角色存在——缺失时拒绝注册并留痕，而不是静默建出
	// 一个无任何权限的孤儿账号（对齐 controlplane auth_login.go:80 的前置校验）。
	if g.svc.Store().GetRole("role-viewer") == nil {
		logx.Error(r.Context(), "[auth-svc] handleRegister 默认角色 role-viewer 不存在，注册中止（seed 未生效）", nil,
			"service", "auth-svc")
		writeError(w, http.StatusInternalServerError, "default role missing, registration refused")
		return
	}
	created, err := g.svc.RegisterUser(r.Context(), &authv1.CreateUserRequest{
		Username: body.Username,
		Password: body.Password,
		Email:    body.Email,
		RoleIds:  []string{"role-viewer"},
		TenantId: body.TenantID,
	})
	if err != nil {
		if err == service.ErrUserExists {
			writeError(w, http.StatusConflict, "username already exists")
			return
		}
		writeInternalError(w, r, "handleRegister", err)
		return
	}
	// userId 一并回给调用方（TD-60 契约对齐 §11.1-③）：控制面默认分支回的是
	// {message, userId, status}，本服务此前只回 {message} ⇒ 审批流要拿新用户 id
	// 只能再查 GET /api/v1/users 按用户名匹配。补字段无兼容风险（纯增）。
	// id 取自 RegisterUser 的返回值而非再查一次库：避免刚建即被删的并发窗口
	// 里对 nil 解引用；万一返回体缺 id，调用方退回查列表即可，不影响 201 语义。
	writeJSON(w, http.StatusCreated, map[string]string{
		"message": "registration submitted, pending admin approval",
		"status":  "pending",
		"userId":  created.GetId(),
	})
}

// handleChangePassword POST /api/v1/auth/change-password（R4：只走 token 模式）。
//
// 双流与 controlplane 对齐：
//   - 首登流：body 带 changePasswordToken（登录响应下发）→ 校验 token 取 userID →
//     验旧密 → 改密 → 清 MustChangePassword；
//   - 常规流：Cookie/Authorization 的 at → ValidateToken 取 userID → 验旧密 → 改密。
//
// 绝不接受 body.user_id 直调（gRPC 内部语义，HTTP 化即越权漏洞）。
func (g *Gateway) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// A2 限流：按客户端 IP 令牌桶约束改密频率，防暴力破解旧密码
	// （对齐 controlplane auth_login.go:366 复用 loginGuard 的 IP 桶）。
	if !g.guard.allowIP(clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "too many attempts from this IP")
		return
	}
	var body struct {
		OldPassword         string `json:"oldPassword"`
		NewPassword         string `json:"newPassword"`
		ChangePasswordToken string `json:"changePasswordToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.OldPassword == "" || body.NewPassword == "" {
		writeError(w, http.StatusBadRequest, "oldPassword and newPassword are required")
		return
	}
	// 新旧相同拒绝（防无效改密绕过强制改密；对齐 controlplane auth_login.go:414）。
	if body.OldPassword == body.NewPassword {
		writeError(w, http.StatusBadRequest, "new password must differ from old password")
		return
	}
	// A2 强口令校验（新密码必须满足强度规则——与 controlplane 改密路径同语义）。
	if msg := validateStrongPassword(body.NewPassword); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	// userID 解析：首登 token 优先，回退常规 at（Cookie → Authorization Bearer）。
	var userID string
	token := body.ChangePasswordToken
	if token == "" {
		token = bearerOrCookie(r)
	}
	if token == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	claims, err := g.svc.ValidateToken(r.Context(), &authv1.ValidateTokenRequest{Token: token})
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid or expired token")
		return
	}
	userID = claims.UserId

	if _, err := g.svc.ChangePassword(r.Context(), &authv1.ChangePasswordRequest{
		UserId:      userID,
		OldPassword: body.OldPassword,
		NewPassword: body.NewPassword,
	}); err != nil {
		if err == service.ErrPasswordMismatch {
			writeError(w, http.StatusUnauthorized, "old password does not match")
			return
		}
		writeInternalError(w, r, "handleChangePassword", err)
		return
	}
	// 会话语义对齐 controlplane auth_login.go 改密 handler 的两条分支：
	//   - 首登改密（带 changePasswordToken）：成功后**签发正式 at+rt**，
	//     前端据此直接进入正常会话，无须再登一次；
	//   - 常规改密（已持有 at）：**保留现有会话**，旧 at 继续有效。
	// 修复前此处两条分支一律 clearCookies ⇒ 客户端丢失全部会话、必须重新
	// 登录（端到端冒烟实测到该差异：改密后 me 401、无任何 Cookie）。
	if body.ChangePasswordToken != "" {
		// 用新口令复用登录签发路径，保证与 login 的会话创建完全一致
		//（at+rt Cookie + Redis Session + 设备指纹登记）。
		u := g.svc.Store().GetUser(userID)
		if u == nil {
			writeError(w, http.StatusUnauthorized, "user not found")
			return
		}
		fp := collectDeviceFP(r)
		resp, loginErr := g.svc.LoginWithFP(r.Context(), &authv1.LoginRequest{
			Username: u.Username,
			Password: body.NewPassword,
		}, fp)
		if loginErr != nil {
			// 口令已改成功但会话签发失败：不得留半成品状态，清 Cookie 让客户端重新登录。
			logx.Error(r.Context(), "[auth-svc] handleChangePassword 首登改密后签发会话失败", loginErr,
				"service", "auth-svc", "userID", u.ID)
			g.clearCookies(w)
			writeError(w, http.StatusInternalServerError, "password changed, but session issue failed; please log in again")
			return
		}
		g.setCookie(w, accessTokenCookieName, resp.AccessToken, int(resp.ExpiresIn))
		if resp.RefreshToken != "" {
			g.setCookie(w, refreshTokenCookieName, resp.RefreshToken, 7*24*3600)
		}
		if g.sessions != nil && g.sessions.Enabled() && resp.AccessToken != "" {
			sid := sessionIDFromToken(resp.AccessToken)
			_ = g.sessions.Create(&cache.Session{
				SessionID: sid,
				UserID:    resp.User.Id,
				TenantID:  "default",
				DeviceFP:  fp,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "password changed",
			"user":   g.toPublicUser(resp.User),
		})
		return
	}
	// 常规改密：保留现有会话（不清 Cookie、不重签），旧 at 继续有效。
	writeJSON(w, http.StatusOK, map[string]string{"status": "password changed"})
}

// guardStatusAdapter 把本包 loginGuard 的只读状态适配给 service 层，
// 实现 service.LoginGuardStatusReader（避免 service 倒置依赖 internal/http）。
type guardStatusAdapter struct {
	guard *loginGuard
}

func (a guardStatusAdapter) Status(username string) service.GuardStatusSnapshot {
	st := a.guard.Status(username)
	return service.GuardStatusSnapshot{
		Username:       st.Username,
		Locked:         st.Locked,
		RetryAfterSecs: st.RetryAfterSecs,
		FailCount:      st.FailCount,
		WindowSecs:     st.WindowSecs,
	}
}

// ServiceGuardStatusProvider 供 cmd 在装配期把本网关的 guard 注入 service，
// 使 gRPC 的 GetLoginGuardStatus 能读到与 HTTP 登录路径同一份计数器。
func (g *Gateway) ServiceGuardStatusProvider() service.LoginGuardStatusReader {
	return guardStatusAdapter{guard: g.guard}
}

// handleMe GET /api/v1/auth/me → 当前用户（at Cookie → ValidateToken）。
func (g *Gateway) handleMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	token := bearerOrCookie(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	resp, err := g.svc.ValidateToken(r.Context(), &authv1.ValidateTokenRequest{Token: token})
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid or expired token")
		return
	}
	u := g.svc.Store().GetUser(resp.UserId)
	if u == nil {
		writeError(w, http.StatusUnauthorized, "user not found")
		return
	}
	// 强制改密门禁（对齐 controlplane `requirePermission` 的同名语义）：标记未清的
	// 用户只允许访问 /auth/change-password，其余受保护端点一律 403——否则「必须先
	// 改密」可被绕过：首登流虽不下发 rt，但 at 仍会在窗口期内有效，而本端点若放行，
	// 用户即可持 at 持续使用（并可反复登录续期），强制改密形同虚设。
	if u.MustChangePassword {
		writeError(w, http.StatusForbidden, "password change required (MUST_CHANGE_PASSWORD)")
		return
	}
	// TD-60 A-2 契约对齐（docs/td60-auth-consistency-report.md §2.5）：
	// controlplane /auth/me 返回 permissions（角色展开后的有效权限集合），
	// 而前端 stores/auth.js:31 以 user.permissions 作为侧栏/操作门控的唯一
	// 数据源——缺失时 hasPerm() 对一切返回 false，侧栏全线隐藏。此处按与
	// internal/controlplane/auth_login.go:323-337 相同的语义补齐。
	//
	// F6 收口（2026-10-13，本线接管裁定）：字段名**收成单一一套**——与控制面
	// /auth/me 本地形态（store.User 的 JSON tag）逐字一致：id / tenantId /
	// roleIDs。此前这里同时回 tenantID+tenantId、userID+id、roles+roleIDs
	// 两套拼写（"两种拼写并存，消费者按需取一"），后果是**切流前后响应形状
	// 不同**：名册用户被切到 auth-svc 后拿到一套键、本地用户拿到另一套——
	// 与 TD-60"两套认证面对同一用户同一响应"的目标正相反，且任一侧删键都会
	// 静默改掉另一侧的契约面（前端只读 permissions，但文档/客户端无从知道
	// 该信哪套）。裁定依据：① 前端唯一功能消费是 permissions（auth.js:31），
	// 其余键无人读；② store.User tag 是控制面 /auth/me 的既有形状，镜像它
	// 即"零差异切流"；③ /api/v1/me（网关注入身份）是另一端点另一方言
	// （tenantID/userID/roles），不受本裁定影响。删键守卫见
	// gateway_me_contract_test.go。
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                 u.ID,
		"username":           u.Username,
		"email":              u.Email,
		"tenantId":           resp.TenantId,
		"roleIDs":            u.RoleIDs,
		"mode":               "self-validated", // auth-svc 自验 JWT（vs controlplane "gateway-injected"）
		"status":             u.Status,
		"mustChangePassword": u.MustChangePassword,
		"permissions":        g.effectivePermissions(u.RoleIDs),
	})
}

// effectivePermissions 按角色 ID 集合展开有效权限并集（去重）。
//
// 语义对齐 controlplane auth_login.go:323-337：取 RoleIDs 命中角色的
// Permissions 并集，角色不存在或无权限时跳过该角色，不因此失败——
// 与「userPermissions 跳过 nil 角色」同源，保证同一用户在两套认证面下
// 得到同一权限集合（双轨对比的前置条件）。
// 顺序按角色出现顺序、权限首次出现顺序，便于对账时逐项比对。
func (g *Gateway) effectivePermissions(roleIDs []string) []string {
	if len(roleIDs) == 0 {
		return nil
	}
	want := make(map[string]bool, len(roleIDs))
	for _, id := range roleIDs {
		want[id] = true
	}
	seen := make(map[string]bool, 16)
	out := make([]string, 0, 16)
	for _, r := range g.svc.Store().ListRoles() {
		if !want[r.ID] {
			continue
		}
		for _, p := range r.Permissions {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// ============ 用户/角色/权限管理 ============

// listUsers GET /api/v1/users：租户隔离 + page/pageSize opt-in 分页。
//
// 契约对齐 controlplane auth_users.go:46-80（TD-60 A-3）：
//   - 非平台租户（default）的调用方仅见本租户用户；平台租户保持全量视图；
//   - 任一 page/pageSize 参数存在 → 返回 {users,total,page,pageSize,hasMore}；
//   - 两参数都缺省 → 保持旧 {users:[…]} 形态（byte-compatible）；
//   - page 缺省 1，pageSize 缺省 20、上限 200；非整数 → 400。
func (g *Gateway) listUsers(w http.ResponseWriter, r *http.Request, caller *authv1.ValidateTokenResponse) {
	resp, err := g.svc.ListUsers(r.Context(), &emptypb.Empty{})
	if err != nil {
		writeInternalError(w, r, "listUsers", err)
		return
	}
	tenant := tenantOrDefault(caller.GetTenantId())
	// F6 字段名收口（板第七十九则）：列表项逐项经 toPublicUser 输出 controlplane
	// store.User 的 JSON 形状（id/username/email/tenantId/status/roleIDs/createdAt/
	// mustChangePassword/permissions）。
	// 2026-11-19 auth 双栈预演 D3：此前还叠加 role_ids / created_at（protobuf
	// {"seconds":…} 对象）/ must_change_password 三组旧拼写，任何严格消费者都会
	// 与规范名冲突（重复语义、类型漂移）。别名已整体删除——前端 UsersView 只读
	// 规范名，故无消费方断裂。
	users := make([]map[string]any, 0, len(resp.Users))
	for _, u := range resp.Users {
		if tenant != defaultTenantID && tenantOrDefault(u.GetTenantId()) != tenant {
			continue
		}
		users = append(users, g.toPublicUser(u))
	}
	page, pageSize, active, err := paginate.ParsePaginationOptIn(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !active {
		writeJSON(w, http.StatusOK, map[string]any{"users": users})
		return
	}
	pageUsers, hasMore := paginate.PaginateSlice(users, page, pageSize)
	writeJSON(w, http.StatusOK, map[string]any{
		"users": pageUsers, "total": len(users), "page": page, "pageSize": pageSize, "hasMore": hasMore,
	})
}

// handleUsers GET 列表 / POST 创建（approve 用 POST {id}/approve）。
func (g *Gateway) handleUsers(w http.ResponseWriter, r *http.Request, caller *authv1.ValidateTokenResponse) {
	switch r.Method {
	case http.MethodGet:
		g.listUsers(w, r, caller)
	case http.MethodPost:
		// 管理员创建用户（区别于注册端点：管理端创建默认 active，无须审批）。
		// 契约对齐 controlplane auth_users.go handleCreateUser：
		//   请求体 {username, password, email, role_ids}；
		//   username+password 必填（400）、强口令校验（400）、
		//   role_ids 须全部指向真实角色（400 unknown role id）。
		// F6 字段名收口（板第七十九则）：规范名 = controlplane 既有契约——**请求 role_ids**
		// （auth_users.go:110 的 json tag；前端 UsersView 也按此发），**响应 roleIDs**
		// （store.User:26 的 json tag）。roleIDs（驼峰）保留为过渡别名：本服务自 TD-60 起
		// 只收它，直接去掉会砸掉按旧拼写写的调用方；两个都出现时以 role_ids 为准。
		// 修复前此处**不接收 password** 也不接角色：service.CreateUser 要求
		// 密码非空 ⇒ 管理员建号 100% 返回 500；且管理员没有任何指派角色的入口
		// （只能建出无角色账号，再靠 PUT /roles/{id} 二次补）。
		var body struct {
			Username           string   `json:"username"`
			Password           string   `json:"password"`
			Email              string   `json:"email"`
			RoleIDs            []string `json:"role_ids"`
			RoleIDsCamel       []string `json:"roleIDs"`
			MustChangePassword bool     `json:"mustChangePassword"`
			TenantID           string   `json:"tenant_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Username == "" || body.Password == "" {
			writeError(w, http.StatusBadRequest, "username and password are required")
			return
		}
		roles := body.RoleIDs
		if roles == nil {
			roles = body.RoleIDsCamel
		}
		// 强口令校验（与注册/改密同规则集；controlplane 建号同样校验）。
		if msg := validateStrongPassword(body.Password); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		// 角色引用校验：避免把不存在的角色 ID 写进用户（对齐 controlplane P3 校验）。
		for _, rid := range roles {
			if rid != "" && g.svc.Store().GetRole(rid) == nil {
				writeError(w, http.StatusBadRequest, "unknown role id: "+rid)
				return
			}
		}
		if _, err := g.svc.CreateUser(r.Context(), &authv1.CreateUserRequest{
			Username:           body.Username,
			Password:           body.Password,
			Email:              body.Email,
			RoleIds:            roles,
			MustChangePassword: body.MustChangePassword,
			TenantId:           body.TenantID,
		}); err != nil {
			if err == service.ErrUserExists {
				writeError(w, http.StatusConflict, "username already exists")
				return
			}
			writeInternalError(w, r, "handleUsers", err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleUserDetail GET {id} / DELETE {id} / POST {id}/approve|reject（注册审批，R6）。
func (g *Gateway) handleUserDetail(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/users/")
	if rest == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	// 吊销子路径：POST {id}/revoke-sessions —— 吊销该用户**全部刷新令牌**（RT）+ Redis 会话。
	// 为什么需要它（TD-60 回退语义）：控制面把用户从切流名册摘除（回退）后，对侧签发的旧会话
	// 必须彻底失效——否则对侧 rt 仍能 refresh（返回 200）而 /me 已按名册走本侧（401），
	// 用户视角是"刷新说还活着、一干正事就报错"的半死态（演练报告 F2）。
	// 鉴权用 user:write（与建号/改用户同档，都是"改这个账号的状态"），不另造权限点。
	if strings.HasSuffix(rest, "/revoke-sessions") {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if _, ok := g.requirePermission(w, r, "user:write"); !ok {
			return
		}
		id := strings.TrimSuffix(rest, "/revoke-sessions")
		u := g.svc.Store().GetUser(id)
		if u == nil {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		n := g.svc.Store().DeleteRefreshTokensByUser(u.ID)
		// Redis 会话（启用时）一并撤；未启用时如实标注（审计整改批次2：
		// 不再让调用方误以为服务端会话已全部撤销）。
		sessionRevocation := "revoked"
		if g.sessions == nil || !g.sessions.Enabled() {
			sessionRevocation = "unavailable (Redis disabled): access tokens remain valid until expiry"
		} else if err := g.sessions.RevokeAllForUser(u.ID); err != nil {
			// 不落原始 user id：它来自路径参数（外部可控），gosec G706 的污点分析不认 %%q，
			// 仓内先例是"修法不落原值"而非加豁免（见 .golangci.services.yml 的 G 规则注释）。
			// 该 id 已在响应体里返回给调用方，日志只需说明"Redis 侧撤销失败"这一事实。
			logx.Error(r.Context(), "[gateway] revoke-sessions: Redis 会话撤销失败（用户 id 见响应体）", err,
				"service", "auth-svc")
			sessionRevocation = "failed: " + err.Error()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "revoked", "userID": u.ID, "username": u.Username,
			"refreshTokensDeleted": n,
			"sessionRevocation":    sessionRevocation,
		})
		return
	}
	// 审批子路径：POST {id}/approve|reject。
	if strings.HasSuffix(rest, "/approve") || strings.HasSuffix(rest, "/reject") {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		// 鉴权：需 user:approve 权限（对齐 controlplane auth_users.go:163,197）。
		if _, ok := g.requirePermission(w, r, "user:approve"); !ok {
			return
		}
		id := strings.TrimSuffix(strings.TrimSuffix(rest, "/approve"), "/reject")
		action := "approve"
		if strings.HasSuffix(rest, "/reject") {
			action = "reject"
		}
		u := g.svc.Store().GetUser(id)
		if u == nil {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		if u.Status != "pending" {
			writeError(w, http.StatusConflict, "only pending users can be approved/rejected")
			return
		}
		if action == "approve" {
			u.Status = "active"
		} else {
			u.Status = "rejected"
		}
		if err := g.svc.Store().UpdateUser(u); err != nil {
			writeInternalError(w, r, "handleUserDetail", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": u.Status})
		return
	}
	switch r.Method {
	case http.MethodPut:
		g.handleUpdateUser(w, r, rest)
	case http.MethodGet:
		u := g.svc.Store().GetUser(rest)
		if u == nil {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeJSON(w, http.StatusOK, toPublicStoreUser(u))
	case http.MethodDelete:
		if _, err := g.svc.DeleteUser(r.Context(), &authv1.DeleteUserRequest{Id: rest}); err != nil {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleUpdateUser 处理 PUT /api/v1/users/{id}：更新用户 email/role_ids/status。
// 鉴权：需 user:write 权限；status 变更（active/rejected）额外要求 user:approve
// （对齐 controlplane auth_users.go:253，防低权限绕过审批流）。
// 请求体：{email?, role_ids?, status?}；仅更新提供的非空字段（与 controlplane
// handleUpdateUser 同语义）。
// F6 字段名收口（板第七十九则）：规范名 role_ids（同 controlplane auth_users.go:303 的
// json tag 与前端 UsersView 的发送形态）；roleIds（本服务自 TD-60 起的旧拼写）保留为
// 过渡别名——**修复前只认它**，而前端/控制面发的是 role_ids ⇒ 切流后"改角色"会被
// 整段静默忽略（200 + 字段没动），属最难发现的一类裂法。两拼写并存时以 role_ids 为准。
func (g *Gateway) handleUpdateUser(w http.ResponseWriter, r *http.Request, id string) {
	if _, ok := g.requirePermission(w, r, "user:write"); !ok {
		return
	}
	var body struct {
		Email        string   `json:"email"`
		RoleIDs      []string `json:"role_ids"`
		RoleIDsCamel []string `json:"roleIds"`
		Status       string   `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	roles := body.RoleIDs
	if roles == nil {
		roles = body.RoleIDsCamel
	}
	// 状态变更需更高权限：仅 user:write 不能激活/禁用账号，须 user:approve
	// （与 controlplane 审批模型一致，防低权限绕过审批流）。
	if body.Status != "" {
		if _, ok := g.requirePermission(w, r, "user:approve"); !ok {
			return
		}
	}
	if _, err := g.svc.UpdateUserFields(r.Context(), id, body.Email, body.Status, roles); err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	// 响应与 GET 分支一致：返回 store.User 的公开视图。
	// P0 安全修复：不得直接序列化 store.User —— PasswordHash 虽已加 json:"-"，
	// 但显式走 toPublicUser 才能保证「将来给 User 加字段」不会重新变成泄露通道。
	writeJSON(w, http.StatusOK, toPublicStoreUser(g.svc.Store().GetUser(id)))
}

// handleRoles GET 列表 / POST 创建。
func (g *Gateway) handleRoles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		resp, err := g.svc.ListRoles(r.Context(), nil)
		if err != nil {
			writeInternalError(w, r, "handleRoles", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"roles": resp.Roles})
	case http.MethodPost:
		var body struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Permissions []string `json:"permissions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		if _, err := g.svc.CreateRole(r.Context(), &authv1.CreateRoleRequest{
			Name:        body.Name,
			Description: body.Description,
			Permissions: body.Permissions,
		}); err != nil {
			if err == service.ErrRoleExists {
				writeError(w, http.StatusConflict, "role already exists")
				return
			}
			writeInternalError(w, r, "handleRoles", err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleRoleDetail GET {id} / DELETE {id}。
func (g *Gateway) handleRoleDetail(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/roles/")
	if rest == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodPut:
		g.handleUpdateRole(w, r, rest)
	case http.MethodGet:
		resp, err := g.svc.GetRole(r.Context(), &authv1.GetRoleRequest{Id: rest})
		if err != nil {
			writeError(w, http.StatusNotFound, "role not found")
			return
		}
		writeJSON(w, http.StatusOK, resp)
	case http.MethodDelete:
		if _, err := g.svc.DeleteRole(r.Context(), &authv1.DeleteRoleRequest{Id: rest}); err != nil {
			writeError(w, http.StatusNotFound, "role not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleUpdateRole 处理 PUT /api/v1/roles/{id}：更新角色 description/permissions。
// 鉴权：需 role:write 权限（admin 角色拥有，与 controlplane requirePermission 同语义）。
// 请求体：{description?, permissions?}；仅更新提供的非空字段（与 controlplane
// handleUpdateRole 同语义）。
func (g *Gateway) handleUpdateRole(w http.ResponseWriter, r *http.Request, id string) {
	if _, ok := g.requirePermission(w, r, "role:write"); !ok {
		return
	}
	var body struct {
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	resp, err := g.svc.UpdateRoleFields(r.Context(), id, body.Description, body.Permissions)
	if err != nil {
		writeError(w, http.StatusNotFound, "role not found")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handlePermissions GET /api/v1/permissions。
func (g *Gateway) handlePermissions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	resp, err := g.svc.ListPermissions(r.Context(), nil)
	if err != nil {
		writeInternalError(w, r, "handlePermissions", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"permissions": resp.Permissions})
}

// ============ 工具 ============

// readCookie 读指定 Cookie（空串=不存在）。
func readCookie(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// bearerOrCookie 优先 Authorization Bearer，回退 at Cookie。
func bearerOrCookie(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return readCookie(r, accessTokenCookieName)
}

// requirePermission 校验请求携带有效 token 且调用方拥有指定权限。
// 返回 ValidateTokenResponse 与 true 表示通过，否则已写入错误响应并返回 false。
// 与 controlplane requirePermission 同语义（权限经 token claims 展开）。
// admin 角色拥有全部权限（seedAdminRole），故 admin 自然通过所有 user:*/role:* 检查。
//
// permission 为空串语义（仅管理路由 GET role/permission 列表使用，对齐 controlplane
// auth_roles.go:40 / auth_perms.go:24 的 userFromToken 语义）：只要求有效登录，
// 不做权限点检查。当前仅 Gateway 内部传入该特殊值；对外仍要求非空权限名。
func (g *Gateway) requirePermission(w http.ResponseWriter, r *http.Request, permission string) (*authv1.ValidateTokenResponse, bool) {
	token := bearerOrCookie(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	resp, err := g.svc.ValidateToken(r.Context(), &authv1.ValidateTokenRequest{Token: token})
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid or expired token")
		return nil, false
	}
	if resp == nil || !resp.Valid {
		writeError(w, http.StatusUnauthorized, "invalid or expired token")
		return nil, false
	}
	u := g.svc.Store().GetUser(resp.UserId)
	if u == nil || u.Status != "active" {
		writeError(w, http.StatusUnauthorized, "user is not active")
		return nil, false
	}
	// 首登 token 仅供改密，不能据其全量权限访问管理端点。
	if u.MustChangePassword {
		writeError(w, http.StatusForbidden, "password change required")
		return nil, false
	}
	if permission == "" {
		return resp, true
	}
	for _, p := range resp.Permissions {
		if p == permission {
			return resp, true
		}
	}
	writeError(w, http.StatusForbidden, "insufficient permissions")
	return nil, false
}

// toPublicUser proto User → 网关公开字段（不含敏感）。
// F6 字段名收口（板第七十九则）：规范名 roleIDs（= controlplane store.User:26 的 json tag，
// 前端 UsersView 读它）。2026-11-19 auth 双栈预演 D2：此前同时输出 roleIds 别名，
// 同一 JSON 对象出现两个等价键，严格解码器（PowerShell ConvertFrom-Json 等）直接拒绝
// ⇒ 已删除别名，只保留前端实际消费的规范名。tenantId 与 /auth/me 同口径归一化（D5）：
// 空租户按 store.DefaultTenantID 输出，不再出现登录 ""、/me "default" 的字节级不一致。
// permissions 与 controlplane 登录/注册响应同形（B4 契约的对侧半边）：前端 stores/auth.js
// 以 user.permissions 作侧栏/操作门控的数据源，缺了它切流后侧栏全线隐藏（/auth/me 可自愈，
// 但首屏会先空一帧，且消费方不得不等第二个请求）。
func (g *Gateway) toPublicUser(u *authv1.User) map[string]any {
	if u == nil {
		return nil
	}
	out := map[string]any{
		"id":                 u.Id,
		"username":           u.Username,
		"email":              u.Email,
		"tenantId":           tenantOrDefault(u.TenantId),
		"status":             u.Status,
		"roleIDs":            u.RoleIds,
		"mustChangePassword": u.MustChangePassword,
		"permissions":        g.effectivePermissions(u.RoleIds),
	}
	// createdAt 对齐 controlplane（store.User 的 time.Time → RFC3339 字符串）。
	// 键必须恒存在（controlplane 侧无 omitempty）；proto 侧空值回退零值时间。
	createdAt := time.Time{}
	if u.CreatedAt != nil {
		createdAt = u.CreatedAt.AsTime()
	}
	out["createdAt"] = createdAt
	return out
}

// toPublicStoreUser store.User → 网关公开字段（显式白名单，绝不透出 PasswordHash）。
//
// P0 安全修复：store.User 此前被直接交给 writeJSON，PasswordHash 未做序列化屏蔽，
// 任何持有 user:read 的调用方都能拉取 cost-12 bcrypt 哈希离线爆破。
// 这里用「显式列出允许字段」而非「序列化整个结构体」：即使将来有人删掉
// store.User 上的 `json:"-"`，本函数也不会跟着一起泄露。
// F6 字段名收口：只输出规范名 roleIDs（2026-11-19 预演 D2 删除 roleIds 重复键）。
func toPublicStoreUser(u *store.User) map[string]any {
	if u == nil {
		return nil
	}
	return map[string]any{
		"id":                 u.ID,
		"username":           u.Username,
		"email":              u.Email,
		"tenantId":           tenantOrDefault(u.TenantID),
		"status":             u.Status,
		"roleIDs":            u.RoleIDs,
		"createdAt":          u.CreatedAt,
		"mustChangePassword": u.MustChangePassword,
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeInternalError 500 统一出口：原始 err 只写服务端日志（保留排障能力），
// 客户端仅收到固定脱敏文案，防表名/SQL 片段/内部地址等实现细节随错误体泄露。
func writeInternalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	logx.Error(r.Context(), "internal error: "+op, err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}

// defaultTenantID 与 controlplane tenantguard.TenantOrDefault 的兜底值一致：
// 空串归属为主租户，主租户调用方保有跨租户全量视图。
const defaultTenantID = store.DefaultTenantID

// tenantOrDefault 把空租户归一化为 default（与 controlplane auth_users.go:52
// 使用的 tenantOrDefault 同语义）。
func tenantOrDefault(tenantID string) string {
	if tenantID == "" {
		return defaultTenantID
	}
	return tenantID
}

// 编译期依赖断言（store 包被 Gateway 经 service.Store() 间接消费）。
var _ = store.NewMemoryStore
var _ = auth.HashRefreshToken

// sessionIDFromToken 由 access token 计算 Session ID（SHA-256 摘要）。
// 用于 Redis SessionStore 的 session 标识：Login 时 Create，Logout 时 Revoke。
// 用 hash 而非明文 token 作 key，避免 token 明文暴露在 Redis key 中。
func sessionIDFromToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
