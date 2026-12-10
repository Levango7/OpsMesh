// http_infra.go — HTTP 基础设施：请求体限制与租户上下文解析（防 DoS + 租户隔离）。
package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/logx"
)

// maxBodyBytes 限制请求体大小（防 DoS：拒绝超大 body 直接 413，避免 JSON 解析拖垮内存）。
const maxBodyBytes = 1 << 20 // 1 MiB

// ============================================================================
// 错误信息脱敏（防内部信息泄露）
// ============================================================================

// internalErrorBody 内部错误对外暴露的固定文案。
// store/db/k8s/内部组件返回的 err 可能包含表名、SQL 片段、文件路径、集群内部地址等，
// 直接回吐客户端等于把部署拓扑交给攻击者，因此统一替换为该固定文案。
const internalErrorBody = "internal server error"

// writeInternalError 内部错误统一出口（500）。
//
// 语义：原始 err 只写入服务端日志（带 traceID，保留排障能力），客户端仅收到固定
// 脱敏文案。HTTP 状态码与响应字段名 {"error": ...} 保持不变，不破坏前端与既有测试。
//
// op 为排障定位用的操作名（如 "k8s.listPods"），仅进日志、不进响应。
func writeInternalError(ctx context.Context, w http.ResponseWriter, op string, err error) {
	logx.Error(ctx, "internal error: "+op, err)
	paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": internalErrorBody})
}

// writeSanitizedError 指定状态码 + 指定脱敏文案的错误出口。
//
// 用于「错误来自内部组件，但业务契约上以 4xx/502 表达」的端点：保持既有状态码不变
// （不破坏测试），仅去掉响应体中的内部细节，原始 err 进服务端日志。
func writeSanitizedError(ctx context.Context, w http.ResponseWriter, status int, op, clientMsg string, err error) {
	logx.Error(ctx, "sanitized error: "+op, err)
	paginate.WriteJSON(w, status, map[string]string{"error": clientMsg})
}

// decodeJSONBody 在 MaxBytesReader 约束下解析 JSON 请求体（请求体大小限制）。
// 替换所有裸 json.NewDecoder(r.Body).Decode 调用，统一防超大请求体。
// 注意：仅做大小限制，不启用 DisallowUnknownFields，避免破坏前端多传字段的既有兼容行为。
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	return json.NewDecoder(r.Body).Decode(v)
}

// bufferRequestBody 读出请求体快照（上限同 decodeJSONBody）并还原 r.Body，返回快照。
// 供「本地解析后仍要整请求转发」的切流路径使用（设计 §4：转出必须整请求转发，
// 不能"本地验完再转"）。
//
// 为什么必须在**转发前**再还原一次（restoreRequestBody）：本地 handler 解析用的是
// decodeJSONBody——它把 r.Body 换成自己的 MaxBytesReader；解析完该 reader 已在 EOF，
// 直接转发会发出「Content-Length=N 但 body 为空」的请求 ⇒ 传输层报错、用户拿到 502
// （实测踩到两次：先以为是"没缓冲"，其实缓冲也被这次替换冲掉了）。
// 快照来自受限 reader ⇒ 转发发送的字节仍在同一上限之内。
func bufferRequestBody(w http.ResponseWriter, r *http.Request) []byte {
	if r.Body == nil {
		return nil
	}
	limited := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	b, err := io.ReadAll(limited)
	_ = limited.Close()
	if err != nil && len(b) == 0 {
		b = nil
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	return b
}

// restoreRequestBody 把请求体还原为 bufferRequestBody 的快照（转发前调用）。
func restoreRequestBody(r *http.Request, snapshot []byte) {
	if snapshot == nil {
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(snapshot))
	r.ContentLength = int64(len(snapshot))
}

// sessionExpiredHint 是「身份类失败」响应的统一收尾（§3.10，2026-10-14 演练）：
// 会话过期/未认证时用户撞到的文案曾有三套并存——400 `missing X-Tenant-ID header`、
// 401 `missing identity context`、401 `missing Authorization header`——且**没有一套**
// 提示"该重新登录了"。演练里两个人设在过期后各自撞到其中一套，都先去排查网络与账号
// 状态（真实用户同样会判"系统坏了"）。
//
// 状态码一律不动（各分支的 400/401/403 是既有契约，E2E 与前端 401 链路都依赖），
// 只在身份类失败的 body 上补同一收尾：第一眼就知道该怎么办。新代码请复用本常量，
// 不要再造第四种说法。
const sessionExpiredHint = "session may have expired; please log in again"

// requireTenantContext 提取并校验网关注入的租户身份上下文（认证防御）。
//
// 行为矩阵（修复 1+2 + CI E2E-sec 越权漏洞真修 + 修复 3 用户交叉校验 + 修复 4 头非空强制凭证）：
//   - 头非空（X-Tenant-ID 已注入）：
//   - token 也携带 tenant_id 且一致 → 返回 actx, true
//   - token 也携带 tenant_id 但不一致 → 403 Forbidden（防绕过网关伪造租户头）
//   - 无 token 且 --trust-gateway-headers=true → 返回 actx, true（受信网关模式）
//   - 无 token 且 --trust-gateway-headers=false → 401 Unauthorized（**无论 requireAuth 如何设置**，头非空必须有凭证）
//   - 头为空且 token 携带 tenant_id → 回退到 token 中的 tenant_id，返回 actx, true
//   - 头为空且 token 无 tenant_id 且 requireAuth=true → 401 Unauthorized
//   - 头为空且 token 无 tenant_id 且 requireAuth=false → 400 Bad Request（不再有 demo 自动填充）
//   - X-User-Id 头与 token user 不一致（两者均非空且未开 --trust-gateway-headers）→ 403，
//     在租户分支判定之前执行（租户头空/非空两条路径都覆盖）。
//
// 安全语义：
//   - Bearer token 中的 tenant_id 与 X-Tenant-ID 头交叉校验，防绕过网关伪造租户头；
//   - Bearer token 中的 user（user_id claim）与 X-User-Id 头交叉校验：已认证客户端
//     携本租户有效令牌 + 伪造用户头时下游会记录被伪用户（同租户内审计伪造），故不一致
//     即 403；--trust-gateway-headers 模式跳过（该模式下网关注入头为权威声明）。
//   - **头非空但无任何凭证**：**始终拒绝**（修复 4：无论 requireAuth 如何设置）。
//     攻击者只发 X-Tenant-ID: victim 头即可冒充任意租户的越权漏洞已彻底封堵。
//     仅 --trust-gateway-headers=true 显式声明有可信网关前置认证时才放行。
//   - demo 模式不再自动填充 default/demo 身份，所有环境统一要求可验证凭证。
//
// 调用方应在 ok=false 时直接 return（响应已写入）。
func (s *Server) requireTenantContext(w http.ResponseWriter, r *http.Request) (authctx.Context, bool) {
	actx := authctx.FromHTTPHeader(r.Header)
	// 联邦入站（X-Federation-Forwarded=1）：peer 请求由 HMAC 签名认证，不携带本地 JWT。
	// 验签通过即视为可信身份来源（用户级 RBAC 已在来源控制面执行），仅以 X-Tenant-ID 作为租户边界；
	// 验签失败 / nonce 重放 → 403。verifyFederationRequest 对同一请求幂等（context 标记），
	// 不会因 handler 已提前验签而二次消费 nonce 触发误判重放。
	if r.Header.Get("X-Federation-Forwarded") == "1" {
		if err := s.verifyFederationRequest(r); err != nil {
			logx.Warn(r.Context(), "controlplane: 联邦入站验签失败", err)
			paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "federation signature verification failed"})
			return actx, false
		}
		if actx.TenantID == "" {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "missing X-Tenant-ID header (federation tenant scope required)"})
			return actx, false
		}
		return actx, true
	}
	// 修复 1+2：从 Bearer token/Cookie 提取 tenant_id 作为回退/交叉校验。
	tokenTenant, tokenUser, tokenRoles := s.tenantFromBearer(r)
	trustGateway := s.cfg != nil && s.cfg.TrustGatewayHeaders
	// 修复 3：X-User-Id 与令牌 user 交叉校验（同租户内审计伪造防护）。
	// 置于租户分支之前：租户头空、令牌带租户的回退路径同样覆盖。
	if !trustGateway && tokenUser != "" && actx.UserID != "" && actx.UserID != tokenUser {
		s.auditAuthzDenied(r, "", "user mismatch (X-User-Id vs JWT)")
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "user mismatch between X-User-Id header and JWT claims"})
		return actx, false
	}
	if actx.TenantID != "" {
		// 头非空：若 token 也携带 tenant_id，校验两者一致，防绕过网关伪造租户头。
		if tokenTenant != "" && tokenTenant != actx.TenantID {
			s.auditAuthzDenied(r, "", "tenant mismatch (X-Tenant-ID vs JWT)")
			paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch between X-Tenant-ID header and JWT claims"})
			return actx, false
		}
		// 头非空但无凭证（无 token/cookie）——必须拥有可验证凭证或显式信任网关。
		// 无论 requireAuth 如何设置，只要发了 X-Tenant-ID 头就必须有凭证证明身份。
		// 仅当部署方显式 --trust-gateway-headers=true（声明有可信网关认证后剥离凭证只留头转发）
		// 才允许无本地凭证的头直通。这是防止攻击者伪造 X-Tenant-ID 冒充任意租户的核心防线。
		if tokenTenant == "" && !trustGateway {
			paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "identity header without verifiable credential (enable --trust-gateway-headers if behind a trusted gateway); " + sessionExpiredHint})
			return actx, false
		}
		// A2 修复（2026-10-12 模拟用户演练）：头非空时也要把**令牌里的身份**回填进来。
		// 此前本分支校验完租户一致就 return，从不回填 ⇒ 按文档带上 X-Tenant-ID 的调用方拿到的
		// /api/v1/me 是 `userID:"" / roles:null` 的空壳（**不带该头反而正确**）——同一进程两个
		// me 端点各说各话，用户据此判定"我没登录成功/身份注入没接上"，或误以为 viewer 什么都不能读。
		// 令牌在上方已通过租户一致性校验，回填只是把它本来就持有的身份补上，不放宽任何权限
		//（X-User-Id 与令牌的不一致在上面已单独 403）。
		if actx.UserID == "" && tokenUser != "" {
			actx.UserID = tokenUser
		}
		if len(actx.Roles) == 0 && len(tokenRoles) > 0 {
			actx.Roles = tokenRoles
		}
		return actx, true
	}
	// 头空：回退到 token 中的 tenant_id（支持无网关直连场景）。
	if tokenTenant != "" {
		actx.TenantID = tokenTenant
		if actx.UserID == "" && tokenUser != "" {
			actx.UserID = tokenUser
		}
		if len(actx.Roles) == 0 && len(tokenRoles) > 0 {
			actx.Roles = tokenRoles
		}
		return actx, true
	}
	if s.requireAuth {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing identity context (gateway auth required); " + sessionExpiredHint})
		return actx, false
	}
	// 非生产非 demo 模式：拒绝空租户头，防越权伪造。
	paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "missing X-Tenant-ID header (tenant context required); " + sessionExpiredHint})
	return actx, false
}

// tenantFromBearer 从 Authorization: Bearer <token> 或 HttpOnly Cookie 中提取
// tenant_id / user_id / roles（roles 供身份回填，见 requireTenantContext 的 A2 修复注释）。
// 用于 requireTenantContext 的 token 回退与交叉校验（修复 1+2）。
// token 缺失/无效时返回空串（不阻断，由调用方决定后续行为）。
func (s *Server) tenantFromBearer(r *http.Request) (tenantID, userID string, roles []string) {
	tokenStr, err := extractBearer(r)
	if err != nil {
		// 回退 HttpOnly Cookie（与 userFromToken 一致，双 Cookie 方案）。
		if ck, ckErr := r.Cookie(accessTokenCookieName); ckErr == nil && strings.TrimSpace(ck.Value) != "" {
			tokenStr = ck.Value
		} else {
			return "", "", nil
		}
	}
	claims, err := authctx.ParseHSJWT(tokenStr, s.jwtSecret)
	if err != nil {
		// 本地 HS256 验签失败时，尝试网关 RS256 token——但只取租户声明。
		// 用户/角色永远返回空：身份与权限由本地 RBAC 决定，网关不作为 IdP
		// （docs/ai-product-decision.md §1「客户买权限与审计」、§4.4「不得扩大权限」）。
		// 未配置 --jwt-public-key 时该函数直接返回空串，现有部署行为完全不变。
		return s.gatewayTenantFromBearer(r), "", nil
	}
	return claims.TenantID, claims.UserID, claims.Roles
}
