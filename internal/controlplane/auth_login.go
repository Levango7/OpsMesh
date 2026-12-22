// auth_login.go 实现认证 handler：注册/登录/登出/刷新/当前用户/改密。
//
// 从 auth.go 拆分而来（纯代码移动，未修改任何逻辑）。依赖 auth.go 中的核心 helper：
//   - loginGuard（防爆破/限流）、credentials.HashPassword/credentials.VerifyPassword（bcrypt）；
//   - issueUserToken（JWT 签发）、createRefreshToken/consumeRefreshToken/revokeRefreshToken（rt 旋转）；
//   - createChangePasswordToken/consumeChangePasswordToken（首登强制改密令牌）；
//   - setAuthCookies/clearAuthCookies（双 HttpOnly Cookie）、deviceFingerprint（设备绑定）；
//   - userFromToken（Bearer/Cookie 鉴权）、credentials.ValidateStrongPassword（强口令校验）；
//   - randHexID（ID 分配）、authResponse（响应体）。
package controlplane

import (
	"context"
	"net/http"
	"strings"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/controlplane/credentials"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// ============================================================================
// 认证 handler：register / login / me
// ============================================================================

// handleAuthRegister 处理 POST /api/v1/auth/register：用户注册。
// 请求体：{username, password, email?}；密码最短 6 字符，bcrypt 哈希后存库。
//
// 注册安全：
//   - --public-register=false 时返回 403 拒绝公开注册（仅管理员可经 POST /api/v1/users 创建）；
//   - --allow-public-register=true 时新用户 Status="active" 并立即签发 token（仅演示/内网受信环境）；
//   - 否则（默认 --allow-public-register=false）新用户 Status="pending"，不签发 token，
//     返回 201 {"message": "registration submitted, pending admin approval"}，须管理员审批后激活。
//
// 用户名重复返回 409。
func (s *Server) handleAuthRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	// 注册安全：--public-register=false 时关闭公开注册接口。
	if !s.cfg.PublicRegister {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "public registration is disabled"})
		return
	}
	// 限流：按客户端 IP 令牌桶约束注册频率，防滥用/枚举。
	if !s.loginGuard.Allow(s.clientIP(r)) {
		paginate.WriteJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests, slow down"})
		return
	}
	// 切流（TD-60 方案 C）：注册**不做请求级路由**——新账号尚无归属，归属是全局决策
	// （AUTH_SVC_OWNS_NEW_ACCOUNTS；名册管存量、该开关管增量，同时打开才意味着这批切完）。
	// 本地闸（公开注册开关 + IP 限流）先于路由：部署方关掉公开注册就是全 403，不会绕道 auth-svc。
	rawBody := bufferRequestBody(w, r) // 转发前还原用（见 bufferRequestBody 的说明）
	if s.cutoverForwardRegister(w, r, rawBody) {
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Email    string `json:"email"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthRegister 解析请求体失败", err)
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if body.Username == "" || body.Password == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "username and password are required"})
		return
	}
	if msg := credentials.ValidateStrongPassword(body.Password); msg != "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	// 用户名重复校验。
	if existing := s.store.GetUserByUsername(r.Context(), body.Username); existing != nil {
		paginate.WriteJSON(w, http.StatusConflict, map[string]string{"error": "username already exists"})
		return
	}
	// 默认角色存在性校验：注册用户硬编码绑定 role-viewer，须确保该角色已 seed 入库。
	// 若角色缺失（seed 未执行/被误删），继续创建会把无效角色引用写入用户记录，导致后续
	// 权限展开失败（userPermissions 跳过 nil 角色），用户实际无任何权限且难以排查。
	// 此处前置校验快速失败暴露配置问题，返回 500 表明是服务端数据缺陷而非客户端错误。
	if s.store.GetRole(r.Context(), "role-viewer") == nil {
		logx.Warn(r.Context(), "controlplane: handleAuthRegister 默认角色 role-viewer 不存在，注册中止")
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "default role not found"})
		return
	}
	hash, err := credentials.HashPassword(body.Password)
	if err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthRegister 哈希密码失败", err)
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	// 注册安全：只有显式 --allow-public-register=true 时才免审批（Status=active + 立即签发 token）。
	// 否则所有注册（包括 demo 模式）都走 pending 审批流程（默认安全基线）。
	initialStatus := "pending"
	if s.cfg.AllowPublicRegister {
		initialStatus = "active"
	}
	u := &store.User{
		ID:           randHexID("user"),
		Username:     body.Username,
		Email:        body.Email,
		PasswordHash: hash,
		Status:       initialStatus,
		RoleIDs:      []string{"role-viewer"}, // 注册用户默认 viewer 角色
	}
	// 注：store.CreateUser 内部也会校验用户名唯一性（兜底），此处提前检查以提供更友好的错误消息。
	if s.store.CreateUser(r.Context(), u) == nil {
		paginate.WriteJSON(w, http.StatusConflict, map[string]string{"error": "username already exists"})
		return
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: tenantOrDefault(u.TenantID), UserID: u.ID, Action: "user_register", Target: u.ID, Detail: sanitizeAuditDetail("username=" + u.Username + " status=" + initialStatus),
	})
	// 只有 --allow-public-register=true 时才立即签发 token；否则返回 pending 提示。
	if s.cfg.AllowPublicRegister {
		token, err := s.issueUserToken(u)
		if err != nil {
			logx.Error(r.Context(), "controlplane: handleAuthRegister 签发 token 失败", err)
			paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		rt, err := s.createRefreshToken(u.ID, u.TenantID, deviceFingerprint(r))
		if err != nil {
			logx.Error(r.Context(), "controlplane: handleAuthRegister 生成刷新令牌失败", err)
			paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		s.setAuthCookies(w, token, rt) // ：at+rt 双 HttpOnly Cookie 下发
		paginate.WriteJSON(w, http.StatusCreated, authResponse{Token: token, User: s.authUserWithPerms(u)})
		return
	}
	// 默认：不签发 token，返回待审批提示。
	paginate.WriteJSON(w, http.StatusCreated, map[string]string{
		"message": "registration submitted, pending admin approval",
		"userId":  u.ID,
		"status":  u.Status,
	})
}

// handleAuthLogin 处理 POST /api/v1/auth/login：用户登录。
// 请求体：{username, password}；校验 bcrypt 哈希后签发 JWT。
// 成功返回 200 {token, user}；用户名不存在/密码错误返回 401。
func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	// 限流：按客户端 IP 令牌桶约束登录频率，防撞库与 DoS。
	if !s.loginGuard.Allow(s.clientIP(r)) {
		paginate.WriteJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests, slow down"})
		return
	}
	// 切流可能整请求转发（名册命中时）⇒ 先取出 body 快照（转发前还原），见 bufferRequestBody。
	rawBody := bufferRequestBody(w, r)
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthLogin 解析请求体失败", err)
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if body.Username == "" || body.Password == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "username and password are required"})
		return
	}
	// 防爆破：账号处于锁定态时直接拒绝，避免继续尝试。
	if s.loginGuard.Locked(body.Username) {
		paginate.WriteJSON(w, http.StatusTooManyRequests, map[string]string{"error": "account temporarily locked due to too many failed attempts, try later"})
		return
	}
	// 切流（TD-60 方案 C）：名册命中的用户由 auth-svc 处理。位置刻意选在 IP 限流与账号锁定
	// 检查**之后**——本地防护口径对名册用户同样生效；但失败计数在 auth-svc 侧产生，
	// 本地看不到 ⇒ 名册用户的"账号锁定"不对齐（见 auth_cutover.go 顶部，不假装已对齐）。
	if s.cutoverForwardLogin(w, r, body.Username, rawBody) {
		return
	}
	u, lookupErr := s.lookupUserByName(body.Username)
	if lookupErr != nil {
		// §3.6（2026-10-14 演练）：store 读失败是**服务端故障**——绝不记入防爆破
		// 计数、绝不返回 401 冒充凭据错误。演练两个人设独立复现：后端抖动窗口内
		// 任意账号登录 ⇒ "invalid username or password"，且失败**计入** loginGuard
		// ⇒ 活跃用户 5 次后被锁 15 分钟（一次 DB 抖动 = 全体击退 + 全员锁号）。
		// 503 的语义：故障可恢复、与凭据无关、不改变任何计数状态。
		logx.Error(r.Context(), "controlplane: handleAuthLogin 读用户失败（store 故障，按不可用分流）", lookupErr)
		paginate.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "authentication temporarily unavailable, retry shortly"})
		return
	}
	if u == nil {
		// 用户名不存在也计入限流计数窗口（不暴露账号是否存在，同样走锁定逻辑防枚举）。
		s.loginGuard.RecordFail(body.Username)
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid username or password"})
		return
	}
	if !credentials.VerifyPassword(u.PasswordHash, body.Password) {
		s.loginGuard.RecordFail(body.Username)
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid username or password"})
		return
	}
	// 注册安全：密码已校验通过后再检查 Status，根据状态返回差异化提示。
	// 顺序保证：未持正确密码的攻击者无法探测账号状态（防枚举）。
	if u.Status != "active" {
		switch u.Status {
		case "pending":
			paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "account pending admin approval"})
		case "disabled":
			paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "account disabled"})
		case "rejected":
			paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "account registration rejected"})
		default:
			paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "account not active"})
		}
		return
	}
	// 登录成功：清除失败计数（解锁）。
	s.loginGuard.ResetFail(body.Username)
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: tenantOrDefault(u.TenantID), UserID: u.ID, Action: "user_login", Target: u.ID, Detail: sanitizeAuditDetail("username=" + u.Username),
	})
	// ：mustChangePassword=true 时不签发 access token（at），仅签发一次性短时效
	// changePasswordToken（5min），仅可用于 /api/v1/auth/change-password。改密成功后才签发
	// 正式 at+rt。避免弱口令用户持有效 at 长期访问受保护 API。
	if u.MustChangePassword {
		cpt, err := s.createChangePasswordToken(u.ID)
		if err != nil {
			logx.Error(r.Context(), "controlplane: handleAuthLogin 生成改密令牌失败", err)
			paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		paginate.WriteJSON(w, http.StatusOK, authResponse{
			User:                s.authUserWithPerms(u),
			MustChangePassword:  true,
			ChangePasswordToken: cpt,
		})
		return
	}
	token, err := s.issueUserToken(u)
	if err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthLogin 签发 token 失败", err)
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	// 双 Cookie：at（短寿命，JS 不可读）+ rt（长寿命，服务端可吊销/旋转）。
	rt, err := s.createRefreshToken(u.ID, u.TenantID, deviceFingerprint(r))
	if err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthLogin 生成刷新令牌失败", err)
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	s.setAuthCookies(w, token, rt)
	// §3.11（2026-10-14 演练）：零角色账号此前登录成功、permissions 空、**零提示**
	// ⇒ 真实新人会判"系统坏了"（此后每个读取都 403）。登录响应补一条显式指引，
	// 只在零角色时出现（有角色的用户看不到，不制造噪音）。
	resp := authResponse{Token: token, User: s.authUserWithPerms(u)}
	if len(u.RoleIDs) == 0 {
		resp.Notice = "account has no role assigned yet; reads will be denied until an admin assigns a role"
	}
	paginate.WriteJSON(w, http.StatusOK, resp)
}

// handleAuthLogout 处理 POST /api/v1/auth/logout：登出并清除会话 Cookie。
// 登出时将 access token 的 jti 加入吊销黑名单，使 token 立即失效
// （而非等 15min 自然过期）。同时吊销 refresh token 并清除 HttpOnly Cookie。
func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	// 切流（TD-60 方案 C）：登出必须在**签发侧**吊销（jti 黑名单与 rt 删除都是本进程内状态），
	// 按 JWT 的 username 裁决（认证前可读，不查库）。登出无 body ⇒ 快照传 nil。
	if s.cutoverForwardByToken(w, r, "logout", nil) {
		return
	}
	if u, err := s.userFromToken(r); err == nil {
		// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
		s.audit(r.Context(), &proto.AuditEvent{
			TenantID: tenantOrDefault(u.TenantID), UserID: u.ID, Action: "user_logout", Target: u.ID, Detail: sanitizeAuditDetail("username=" + u.Username),
		})
	}
	// 吊销 access token：jti 加入黑名单，使登出后 token 立即失效。
	s.revokeAccessTokenFromRequest(r)
	// 吊销请求携带的 rt，并清除 at+rt Cookie（服务端状态失效 + 浏览器会话终止）。
	if ck, ckErr := r.Cookie(refreshTokenCookieName); ckErr == nil && strings.TrimSpace(ck.Value) != "" {
		s.revokeRefreshToken(ck.Value)
	}
	s.clearAuthCookies(w)
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"message": "logged out"})
}

// handleAuthRefresh 处理 POST /api/v1/auth/refresh：用 rt Cookie 静默换取新 at+rt（旋转）。
// 同源 HttpOnly rt 由浏览器自动携带；成功重置 at（短寿命）+ 新 rt，旧 rt 立即失效（防重放）。
// 缺失/无效/过期 rt → 401 并清除 Cookie（前端据此跳转登录）。
//
// 设备绑定：验证时校验请求的 X-Device-FP 与存储的 DeviceFP 一致，
// 不匹配拒绝刷新（防 token 跨设备重放）；签发新 rt 时绑定当前设备指纹。
func (s *Server) handleAuthRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	ck, err := r.Cookie(refreshTokenCookieName)
	if err != nil || strings.TrimSpace(ck.Value) == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing refresh token"})
		return
	}
	// 切流（TD-60 方案 C）：按 rt 归属侧 + 名册裁决。**非破坏性窥视**——不能先 consume，
	// 那会旋转掉本地会话，随后才发现该转发就晚了（见 cutoverRouteRefresh）。
	if s.cutoverRouteRefresh(w, r, ck.Value) {
		return
	}
	// 设备绑定：consumeRefreshToken 校验请求的 DeviceFP 与存储一致。
	sess, ok := s.consumeRefreshToken(ck.Value, deviceFingerprint(r))
	if !ok {
		s.clearAuthCookies(w)
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired refresh token"})
		return
	}
	u, lookupErr := s.lookupUserByID(sess.UserID)
	if lookupErr != nil {
		// §3.7（2026-10-14 演练）：读失败**不清 Cookie、不毁会话**。旧逻辑把
		// GetUser 的 nil（读失败与查无压成同一个 nil）一律当"user not active" ⇒
		// 清 Cookie + 401 ⇒ 故障期一次 refresh 就销毁活跃会话（演练实测，
		// "能登录、能刷新，偏偏故障窗口刷新一次就被踢下线"）。
		logx.Error(r.Context(), "controlplane: handleAuthRefresh 读用户失败（store 故障，按不可用分流）", lookupErr)
		paginate.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "session service temporarily unavailable, retry shortly"})
		return
	}
	if u == nil || u.Status != "active" {
		s.clearAuthCookies(w)
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "user not active"})
		return
	}
	at, err := s.issueUserToken(u)
	if err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthRefresh 签发 token 失败", err)
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	// 签发新 rt 时绑定当前设备指纹（与 consume 时的 DeviceFP 一致，实现设备绑定旋转）。
	rt, err := s.createRefreshToken(u.ID, u.TenantID, deviceFingerprint(r))
	if err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthRefresh 生成刷新令牌失败", err)
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	s.setAuthCookies(w, at, rt)
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{"user": u})
}

// userLookupErr 是「能区分查无与读失败」的用户查询**可选接口**（§3.6/§3.7，
// 2026-10-14 演练）：SQL 后端实现（sqlstore.GetUserByUsernameErr/GetUserErr），
// 内存后端无读失败路径故不实现——按类型断言选用，零波及 store 主契约
// （model.Store 的 GetUser* 返回值压掉 sql.ErrNoRows 与真错误的差别，正是本次
// 要把故障伪装成凭据错误/身份消失的根因）。
type userLookupErr interface {
	GetUserByUsernameErr(username string) (*store.User, error)
	GetUserErr(id string) (*store.User, error)
}

// lookupUserByName 带故障分辨的用户查询：(nil, nil)=查无此人；(nil, err)=store 读失败
// （调用方必须按服务端故障分流，不得当作"用户不存在"）。
func (s *Server) lookupUserByName(username string) (*store.User, error) {
	if lu, ok := s.store.(userLookupErr); ok {
		return lu.GetUserByUsernameErr(username)
	}
	return s.store.GetUserByUsername(context.Background(), username), nil
}

// lookupUserByID 同上（按 ID 维度）。
func (s *Server) lookupUserByID(id string) (*store.User, error) {
	if lu, ok := s.store.(userLookupErr); ok {
		return lu.GetUserErr(id)
	}
	return s.store.GetUser(context.Background(), id), nil
}

// authUserWithPerms 返回用户的**浅拷贝**并填入角色展开后的有效权限（供响应体使用）。//
// 为什么登录响应也要填（B4，2026-10-12 模拟用户演练）：store.User.EffectivePermissions 的设计
// 意图是「供前端侧栏按权限过滤功能入口，与后端 RBAC 闸同源」（见 model.go 字段注释），而此前
// **只有 /auth/me 填它**——登录响应里是 null ⇒ 用户从登录那一刻起不知道自己能做什么；
// 演练里新人据此误判"viewer 什么都不能读"、审计员据 roles:null 误解自己的权限面。
// 拷贝而非原地填：u 是 store 的共享指针，原地改会污染库内对象（并发下还会被其它请求读到）。
func (s *Server) authUserWithPerms(u *store.User) *store.User {
	if u == nil {
		return nil
	}
	cp := *u
	if len(cp.EffectivePermissions) == 0 {
		cp.EffectivePermissions = s.userPermissions(u)
	}
	return &cp
}

// handleAuthMe 处理 GET /api/v1/auth/me：返回当前登录用户信息。
// 从 Authorization: Bearer <token> 提取用户 ID，查库返回最新用户信息。
// 无 token / token 无效 / 用户不存在 → 401。
func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	// 切流（TD-60 方案 C）：名册用户的 /me 由 auth-svc 回答（否则两侧各答一半）。/me 无 body ⇒ nil。
	if s.cutoverForwardByToken(w, r, "me", nil) {
		return
	}
	u, err := s.userFromToken(r)
	if err != nil {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	// 展开角色 → 有效权限集合，供前端侧栏按权限过滤功能入口（与 requireProd 闸同源）。
	// 取并集去重；role_ids 解析失败或角色不存在时跳过该角色，不阻断主流程。
	eff := make([]string, 0, 16)
	seen := make(map[string]bool, 16)
	for _, rid := range u.RoleIDs {
		role := s.store.GetRole(r.Context(), rid)
		if role == nil {
			continue
		}
		for _, p := range role.Permissions {
			if !seen[p] {
				seen[p] = true
				eff = append(eff, p)
			}
		}
	}
	u.EffectivePermissions = eff
	paginate.WriteJSON(w, http.StatusOK, u)
}

// ============================================================================
// 改密 handler（安全债）：POST /api/v1/auth/change-password
// ============================================================================

// handleAuthChangePassword 处理 POST /api/v1/auth/change-password：用户改密（安全债）。
//
// 支持两种鉴权场景：
//  1. 首登强制改密（mustChangePassword=true）：请求体携带 changePasswordToken（登录时签发的一次性
//     短时效 token），消费后获取用户身份。改密成功后签发正式 at+rt 并下发 Cookie，前端据此进入正常会话。
//  2. 已登录用户主动改密：携带 Authorization: Bearer <token> 或 at Cookie（userFromToken 鉴权）。
//     改密成功后不重新签发 token（现有 at 仍有效）。
//
// 请求体：{oldPassword, newPassword, changePasswordToken?}。
// 流程：鉴权 → 校验旧密码 → 校验新密码强度 → bcrypt 哈希 → 落库 → 清除 mustChangePassword
//
//	→（首登场景）签发正式 at+rt。
//
// 新密码强度：≥12 字符且含大小写字母、数字与特殊字符（与 auth-svc 侧同严）。新旧相同拒绝（防无效改密）。
func (s *Server) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	// 限流：按客户端 IP 令牌桶约束改密频率，防暴力破解旧密码。
	// 复用 loginGuard 的 IP 令牌桶（与登录/注册同维度），避免单独维护限流器。
	if !s.loginGuard.Allow(s.clientIP(r)) {
		paginate.WriteJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests, slow down"})
		return
	}
	// 切流可能整请求转发（改密令牌不属本地时）⇒ 先取出 body 快照（转发前还原），见 bufferRequestBody。
	rawBody := bufferRequestBody(w, r)
	var body struct {
		OldPassword         string `json:"oldPassword"`
		NewPassword         string `json:"newPassword"`
		ChangePasswordToken string `json:"changePasswordToken"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthChangePassword 解析请求体失败", err)
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if body.OldPassword == "" || body.NewPassword == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "oldPassword and newPassword are required"})
		return
	}
	// 鉴权：优先使用 changePasswordToken（首登强制改密场景），否则走 userFromToken（已登录主动改密）。
	var u *store.User
	firstLoginChange := false
	if body.ChangePasswordToken != "" {
		userID, ok := s.consumeChangePasswordToken(body.ChangePasswordToken)
		if !ok {
			// 切流（TD-60 方案 C）：改密令牌是不透明串、只存在于**签发侧**的会话存储；
			// 本地消费不到 ⇒ 不属本地 ⇒ 转 auth-svc。这是首登改密的必经一步
			// （登录被路由后令牌也由 auth-svc 签发）——设计 §2 的端点表未列，此处补齐。
			if s.cutoverRouteChangePasswordToken(w, r, rawBody) {
				return
			}
			paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired change password token"})
			return
		}
		user := s.store.GetUser(r.Context(), userID)
		if user == nil {
			paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired change password token"})
			return
		}
		u = user
		firstLoginChange = true
	} else {
		// 切流（TD-60 方案 C）：已登录主动改密按 JWT 用户名裁决（名册用户的密码本体在对侧）。
		// 本分支**有 body**（oldPassword/newPassword）⇒ 必须带 rawBody 让转发前还原——
		// 漏还原即 502（`ContentLength=… with Body length 0`，2026-10-13 端到端复演实测）。
		if s.cutoverForwardByToken(w, r, "change-password", rawBody) {
			return
		}
		user, err := s.userFromToken(r)
		if err != nil {
			paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		u = user
	}
	// 旧密码校验：与当前 PasswordHash 比对，失败返回 401（防越权改密）。
	if !credentials.VerifyPassword(u.PasswordHash, body.OldPassword) {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "old password incorrect"})
		return
	}
	// 新旧相同拒绝（防无效改密绕过强制改密）。
	if body.OldPassword == body.NewPassword {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "new password must differ from old password"})
		return
	}
	// 新密码强度校验。
	if msg := credentials.ValidateStrongPassword(body.NewPassword); msg != "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	// bcrypt 哈希新密码。
	newHash, err := credentials.HashPassword(body.NewPassword)
	if err != nil {
		logx.Error(r.Context(), "controlplane: handleAuthChangePassword 哈希密码失败", err)
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	// 落库：写入新哈希并清除 must_change_password 标记。
	if !s.store.ChangePassword(r.Context(), u.ID, newHash) {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
		return
	}
	// 2026-11-19 auth 双栈预演 D4：ChangePassword 只改库，`u` 仍是改密前的内存快照
	// ⇒ 首登改密的响应顶层 mustChangePassword=false，嵌套 user 却还是 true，前端据
	// 嵌套对象会继续弹改密框。这里重新读库（SQL store 下 u 不会被动更新）；读失败时
	// 就地置 false 兜底——改密已成功，不能因此把 200 变成 5xx。
	if refreshed, err := s.lookupUserByID(u.ID); err == nil && refreshed != nil {
		u = refreshed
	} else {
		cp := *u
		cp.PasswordHash = newHash
		cp.MustChangePassword = false
		u = &cp
	}
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: tenantOrDefault(u.TenantID), UserID: u.ID, Action: "user_change_password", Target: u.ID, Detail: sanitizeAuditDetail("username=" + u.Username),
	})
	// 首登强制改密场景：改密成功后签发正式 at+rt，前端据此进入正常会话。
	if firstLoginChange {
		token, err := s.issueUserToken(u)
		if err != nil {
			logx.Error(r.Context(), "controlplane: handleAuthChangePassword 签发 token 失败", err)
			paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		rt, err := s.createRefreshToken(u.ID, u.TenantID, deviceFingerprint(r))
		if err != nil {
			logx.Error(r.Context(), "controlplane: handleAuthChangePassword 生成刷新令牌失败", err)
			paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		s.setAuthCookies(w, token, rt)
		paginate.WriteJSON(w, http.StatusOK, authResponse{Token: token, User: s.authUserWithPerms(u)})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"message": "password changed"})
}
