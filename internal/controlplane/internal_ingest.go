package controlplane

// internal_ingest.go — 服务间事件/审计回灌入口（TD-60 #4 方案 A 的第一块砖）。
//
// 为什么需要：
//   - ADR docs/adr/2026-12-16-task-svc-event-authority.md 选定「归属侧即权威侧」后，
//     任务状态变更与审计事件由 task-svc 产生；但控制面的 SSE 订阅者
//     （前端 /api/v1/events/stream）与审计检索（/api/v1/audit/*）仍在控制面，
//     没有回灌入口，切流就会功能断档：前端收不到任务状态，审计链断成两半。
//   - task-svc 侧早有 SSEBridge/AuditSink 接口（services/task-svc/internal/events），
//     但生产实现一直缺一个可信的落点——本文件就是那个落点。
//
// 鉴权为什么不复用 requireTenantContext：
//   - 调用方是服务，不是用户会话，没有 JWT/租户头；
//   - 用 pkg/auth 的服务令牌（HS256，与 OPSMESH_JWT_SECRET / JWT_SECRET 同源），
//     按 claims 的 permission 白名单收口；租户由 claims 交叉校验，防止 A 租户的
//     服务令牌替 B 租户写事件（水平越权）。
//   - 该端点**不是** /api/v1/*，所以 defaultDenyMiddleware 不会误拦；
//     它自己的中间件就是唯一的鉴权闸，缺 secret 时整体 503（fail-closed）。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/pkg/auth"
)

const (
	// ingestMaxBodyBytes 单条回灌载荷上限：事件/审计都是小 JSON，
	// 64KiB 足够容纳长 detail，又不会让内部端点变成上传通道。
	ingestMaxBodyBytes = 64 << 10

	permIngestEvents = "events:ingest"
	permIngestAudit  = "audit:ingest"
	permHighRisk     = "audit:highrisk"

	// 审计字段截断阈值。选择截断而非拒绝：审计是"必须留痕"，
	// 因为 detail 过长丢整条记录，比留一条带截断标记的记录更糟。
	maxAuditActionLen = 128
	maxAuditUserLen   = 256
	maxAuditTargetLen = 512
	maxAuditDetailLen = 8192
	maxAuditTraceLen  = 64
)

// internalSSEEventTypes 是允许回灌的 SSE 事件类型白名单。
// 与 docs/sse-protocol.md 的事件枚举保持子集关系：不在这里的类型一律 400，
// 防止服务令牌被滥用成任意事件注入（前端按 type 分派，未知类型会静默丢弃，
// 反而难以排查）。
var internalSSEEventTypes = map[string]struct{}{
	"task_status":    {}, // 任务创建/领取/取消/上报结果
	"alert_new":      {}, // 新告警 / ack / silence
	"device_online":  {}, // agent 注册上线
	"device_offline": {}, // 设备退役/离线归档
	"agent_logs":     {}, // agent 日志上报到达
}

// internalEventEnvelope 是事件回灌的信封，字段与 internal/events.Event 对齐。
type internalEventEnvelope struct {
	Type     string          `json:"type"`
	TenantID string          `json:"tenantID"`
	Data     json.RawMessage `json:"data"`
}

// registerInternalIngest 注册服务间回灌路由。
// 路由前缀刻意用 /internal/：它不是对外 API，不该出现在门户/文档的公开端点清单里。
func (s *Server) registerInternalIngest(mux *http.ServeMux) {
	mux.Handle("/internal/v1/events/ingest", s.serviceIngestAuth(http.HandlerFunc(s.handleInternalEventIngest)))
	mux.Handle("/internal/v1/audit/ingest", s.serviceIngestAuth(http.HandlerFunc(s.handleInternalAuditIngest)))
}

// serviceIngestSecret 返回服务令牌验签密钥。
// 与用户 JWT 共用同一把 HS256 密钥（部署上 OPSMESH_JWT_SECRET 与 task-svc 的
// JWT_SECRET 必须同源）；jwtSecret 字段是 NewServer 初始化后的实际密钥，
// cfg.JWTSecret 只是配置来源，测试里可能只设置其中一个。
func (s *Server) serviceIngestSecret() string {
	if s == nil {
		return ""
	}
	if len(s.jwtSecret) > 0 {
		return string(s.jwtSecret)
	}
	if s.cfg != nil {
		return s.cfg.JWTSecret
	}
	return ""
}

// serviceIngestAuth 是回灌端点的唯一鉴权闸。
// 没有配置共享密钥时直接 503：宁可让回灌不可用，也不能出现"无 secret 却放行"的形态。
func (s *Server) serviceIngestAuth(h http.Handler) http.Handler {
	secret := s.serviceIngestSecret()
	if secret == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paginate.JSONError(w, http.StatusServiceUnavailable,
				"service ingest disabled: shared JWT secret is not configured")
		})
	}
	return auth.ServiceAuthMiddleware(secret)(h)
}

// handleInternalEventIngest 接收 task-svc 的 SSE 事件回灌。
// 成功返回 202：事件已进入本实例广播 + 跨副本通道，不承诺订阅者已消费。
func (s *Server) handleInternalEventIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	claims, ok := auth.ClaimsFromRequest(r)
	if !ok || claims == nil {
		paginate.JSONError(w, http.StatusUnauthorized, "service token required")
		return
	}
	if !serviceClaimsAllow(claims, permIngestEvents) {
		paginate.JSONError(w, http.StatusForbidden, "service token lacks "+permIngestEvents)
		return
	}

	var env internalEventEnvelope
	if err := decodeBoundedJSON(w, r, &env, true); err != nil {
		paginate.JSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	typ := strings.TrimSpace(env.Type)
	if _, known := internalSSEEventTypes[typ]; !known {
		paginate.JSONError(w, http.StatusBadRequest, "unsupported event type: "+opsSQLString(typ))
		return
	}
	tenant := strings.TrimSpace(env.TenantID)
	if tenant == "" {
		paginate.JSONError(w, http.StatusBadRequest, "tenantID is required for tenant-scoped events")
		return
	}
	if claims.TenantID != "" && !sameTenant(claims.TenantID, tenant) {
		// 租户级服务令牌只能代表自己写事件：A 的令牌替 B 发 task_status
		// 等于替 B 伪造状态推送。
		paginate.JSONError(w, http.StatusForbidden, "tenant mismatch: token tenant is "+opsSQLString(claims.TenantID))
		return
	}

	data := interface{}(map[string]interface{}{})
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &data); err != nil {
			paginate.JSONError(w, http.StatusBadRequest, "invalid data payload: "+err.Error())
			return
		}
	}
	s.PublishEvent(r.Context(), typ, tenant, data)
	logx.Info(r.Context(), "服务间事件已回灌", "type", typ, "tenantID", tenant,
		"serviceID", claims.ServiceID)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"status":"accepted"}` + "\n"))
}

// handleInternalAuditIngest 接收 task-svc 的审计事件，写入控制面同一条审计链。
// 不建第二张表的原因见 ADR：审计 100% 留痕是产品承诺，两条链无法一起校验/导出。
func (s *Server) handleInternalAuditIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	claims, ok := auth.ClaimsFromRequest(r)
	if !ok || claims == nil {
		paginate.JSONError(w, http.StatusUnauthorized, "service token required")
		return
	}
	if !serviceClaimsAllow(claims, permIngestAudit) {
		paginate.JSONError(w, http.StatusForbidden, "service token lacks "+permIngestAudit)
		return
	}

	var ev proto.AuditEvent
	// 审计载荷按"宽松解析"：proto.AuditEvent 未来加字段时，旧版控制面应忽略而不是拒绝——
	// 拒绝会让升级顺序（先升 task-svc 后升控制面）直接丢审计。
	if err := decodeBoundedJSON(w, r, &ev, false); err != nil {
		paginate.JSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ev.TenantID = strings.TrimSpace(ev.TenantID)
	ev.Action = strings.TrimSpace(ev.Action)
	if ev.Action == "" {
		paginate.JSONError(w, http.StatusBadRequest, "action is required")
		return
	}
	if ev.TenantID == "" {
		// 平台级审计由控制面自身产生；外部回灌必须写明租户，否则审计检索
		// 会把这些行归到"空租户"里，等于绕开租户隔离。
		paginate.JSONError(w, http.StatusBadRequest, "tenantID is required")
		return
	}
	if claims.TenantID != "" && !sameTenant(claims.TenantID, ev.TenantID) {
		paginate.JSONError(w, http.StatusForbidden, "tenant mismatch: token tenant is "+opsSQLString(claims.TenantID))
		return
	}
	// HighRisk 决定 /api/v1/audit/high-risk 是否展示这条记录。允许远端自报，
	// 但必须持 audit:highrisk；否则降级为普通审计（不丢记录，不误报高危）。
	if ev.HighRisk && !serviceClaimsAllow(claims, permHighRisk) {
		ev.HighRisk = false
	}

	now := time.Now()
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = now
	} else if ev.CreatedAt.After(now.Add(5 * time.Minute)) {
		// 未来时间会让"按时间窗检索/链式校验"出现空窗，钳到现在。
		ev.CreatedAt = now
	}
	ev.Action = truncateUTF8(ev.Action, maxAuditActionLen)
	ev.UserID = truncateUTF8(ev.UserID, maxAuditUserLen)
	ev.Target = truncateUTF8(ev.Target, maxAuditTargetLen)
	ev.Detail = truncateUTF8(ev.Detail, maxAuditDetailLen)
	ev.TraceID = truncateUTF8(ev.TraceID, maxAuditTraceLen)

	s.audit(r.Context(), &ev)
	logx.Info(r.Context(), "服务间审计已回灌", "action", ev.Action, "tenantID", ev.TenantID,
		"target", ev.Target, "serviceID", claims.ServiceID, "highRisk", ev.HighRisk)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"status":"created"}` + "\n"))
}

// serviceClaimsAllow 判断服务令牌是否持有指定权限。支持 "*" 通配，
// 便于平台级服务（如管理面自身）一次覆盖全部内部权限。
func serviceClaimsAllow(claims *auth.ServiceClaims, perm string) bool {
	for _, p := range claims.Permissions {
		if p == perm || p == "*" {
			return true
		}
	}
	return false
}

// decodeBoundedJSON 读取受限长度的 JSON body。
// 用 MaxBytesReader：超限时返回明确的 413 语义错误，而不是截断后解析失败。
// strict 为 true 时拒绝未知字段（用于本仓自定义信封，防止拼写错误被静默忽略）。
func decodeBoundedJSON(w http.ResponseWriter, r *http.Request, dst interface{}, strict bool) error {
	body := http.MaxBytesReader(w, r.Body, ingestMaxBodyBytes)
	dec := json.NewDecoder(body)
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errors.New("request body exceeds 64KiB limit")
		}
		if errors.Is(err, io.EOF) {
			return errors.New("empty request body")
		}
		return errors.New("invalid JSON body: " + err.Error())
	}
	// 拒绝尾随垃圾（`{...}{...}` 这类多段载荷），避免只处理第一段而静默丢弃。
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing data after JSON body")
	}
	return nil
}

// truncateUTF8 按字符数（非字节数）截断，并在截断处追加标记。
// 直接按字节切会把中文 detail 切成半个字符，审计导出后是乱码。
func truncateUTF8(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return string(runes[:limit]) + "…[truncated]"
}
