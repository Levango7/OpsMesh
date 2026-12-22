// auth_totp.go — 2FA/TOTP（B1 P0）在控制面的接线：登录挑战透传 + verify 代理 +
// 管理面 enable/disable 审计。
//
// 职责边界（与 2FA 实现权分离）：
//   - **TOTP 的实现权在 auth-svc**（services/auth-svc/internal/http/gateway_totp.go +
//     pkg/totp）：密钥生成/验码/挑战存储/用户模型加列全在对侧；
//   - 控制面本地轨（internal/store/model.User）不实现 TOTP——本地用户永不携带
//     totp 字段，本地登录路径零改动（双轨期行为等价：本地用户无二因子可挑战）；
//   - 控制面做的是**转发与可观测**：
//     · login：auth-svc 对 TOTPEnabled 用户返回的 403 + 2fa_required + 挑战 token
//     经 cutoverForwardLogin 的字节级透传原样到达客户端（见 auth_login.go 注释）；
//     · verify：挑战 token 是签发侧的不透明串（对侧 store 的 totp_challenges 行），
//     本地必然消费不到 ⇒ 比照 change-password-token 分支（cutoverRouteChangePasswordToken）
//     恒转发；未配置 auth-svc 后端时如实 501，不伪造"验证失败"；
//     · enroll/activate/disable：按名册裁决（同 cutoverForwardByToken 口径——
//     用户密码与用户状态本体在对侧），2xx 后补控制面侧审计事件。
package controlplane

import (
	"net/http"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// err2FAProvidedByAuthSvc 名册未命中/未配置对侧时的统一说明（501）。
// 语义诚实优先：本地轨没有 TOTP，宁可信地报"本面不提供"，不可落回本地
// 伪造成功——那等于静默跳过二因子（正是 B1 要堵的洞）。
const err2FAProvidedByAuthSvc = "2FA is provided by auth-svc; set AUTH_SVC_URL and AUTH_SVC_PROXY_ENABLED=true (roster users)"

// handleAuth2FAVerify 处理 POST /api/v1/auth/2fa/verify：登录二因子验证代理。
//
// 为什么不做名册裁决：挑战 token 只存在于**签发侧**（本地轨从不签发挑战——
// 本地用户无 TOTP），持有挑战即说明本次登录已在 auth-svc 侧通过口令校验。
// 因此语义同 cutoverRouteChangePasswordToken：转发到 auth-svc 原路径
// （forwardAuthToSvc 的 /api/v1/auth → /api/v1/auth-svc 改写 + 会话规则白名单放行）。
func (s *Server) handleAuth2FAVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if s.forwardAuthToSvc(w, r) {
		return
	}
	paginate.WriteJSON(w, http.StatusNotImplemented, map[string]string{"error": err2FAProvidedByAuthSvc})
}

// handleAuth2FAEnroll / handleAuth2FAActivate / handleAuth2FADisable：
// 管理面（登录态）2FA 端点的名册转发 + 2xx 审计。
// 方法守卫内联在 handler 边界（mux 注册为无方法前缀）：POST-only，与 auth-svc 侧
// 同端点一致；也便于 td60-consistency 静态法推断出 POST（它只跟踪 handle* 调用，
// 不深入 forward2FAWithAudit）。
func (s *Server) handleAuth2FAEnroll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	s.forward2FAWithAudit(w, r, "2fa/enroll", "user_2fa_enroll")
}

func (s *Server) handleAuth2FAActivate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	s.forward2FAWithAudit(w, r, "2fa/activate", "user_2fa_activate")
}

func (s *Server) handleAuth2FADisable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	s.forward2FAWithAudit(w, r, "2fa/disable", "user_2fa_disable")
}

// forward2FAWithAudit 名册裁决 + 转发 + 2xx 审计（已处理 = 恒写出响应）。
func (s *Server) forward2FAWithAudit(w http.ResponseWriter, r *http.Request, endpoint, auditAction string) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rt := s.cutoverRouter
	if rt == nil || !rt.RouteUser(s.tokenUsername(r)) {
		paginate.WriteJSON(w, http.StatusNotImplemented, map[string]string{"error": err2FAProvidedByAuthSvc})
		return
	}
	// 名册命中：整请求转发（forwardAuthToSvc 内做路径改写与身份头剥离；
	// 本 handler 未消费 body，无须快照还原）。
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	if !s.forwardAuthToSvc(rec, r) {
		// 规则不活跃/未配置：不伪造成功，也不写审计（让前端收到如实 501）。
		paginate.WriteJSON(w, http.StatusNotImplemented, map[string]string{"error": err2FAProvidedByAuthSvc})
		return
	}
	if rec.status >= 200 && rec.status < 300 {
		uid := s.tokenUsername(r)
		tenant := ""
		if u := s.store.GetUserByUsername(r.Context(), uid); u != nil {
			uid, tenant = u.ID, tenantOrDefault(u.TenantID)
		}
		// 携带 ctx 的 trace_id，使审计日志与链路追踪关联（与 auth_login.go 同风格）。
		s.audit(r.Context(), &proto.AuditEvent{
			TenantID: tenant, UserID: uid, Action: auditAction, Target: uid,
			Detail: sanitizeAuditDetail("username=" + s.tokenUsername(r) + " via=auth-svc"),
		})
	}
	logx.Info(r.Context(), "切流路由：转 auth-svc", "endpoint", endpoint, "status", rec.status)
}
