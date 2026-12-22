// server_audits.go 审计相关 HTTP handler。
//
// 从 server.go 拆分而来（按路由域拆分巨型 server.go）。
// 仅包含审计检索端点 handleAudits，逻辑未做任何修改。
package controlplane

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// AuditHighRisk 记录一条标记为高风险的审计事件。它是高风险操作（用户/组删除、防火墙变更、
// 服务启停重启、包安装卸载升级、任务创建与审批、密钥轮换/删除等）的统一审计入口，
// 除了落库审计事件外，还将 HighRisk 置 true，供高风险审计专项查询与链式防篡改校验使用。
func (s *Server) AuditHighRisk(ctx context.Context, tenantID, userID, action, target, detail, traceID string) {
	s.audit(ctx, &proto.AuditEvent{
		TenantID: tenantID,
		UserID:   userID,
		Action:   action,
		Target:   target,
		Detail:   detail,
		TraceID:  traceID,
		HighRisk: true,
	})
}

// handleAudits 处理 GET /api/v1/audits：按租户/动作/时间窗检索审计事件（审计可查；等保三级留痕必须可检索）。
// 查询参数：tenant（仅平台租户可指定他租户）、action、from/to（RFC3339）、limit（默认 100，上限 1000）。
//
// 租户口径（§3.8 统一，2026-10-14）：与 /api/v1/audit/events 对齐——非平台租户调用者
// 一律只看本租户（actx.TenantID 由 requireTenantContext 从令牌/头解出）；平台租户
// （default）保留跨租户查询能力（运维排障需要，与 handleListUsers 同策）。
// 旧逻辑只在 requireAuth=true 时强制 ⇒ **requireAuth=false 形态（本仓默认部署）**
// 下客户端可用 ?tenant=<他租户> 定向读、不带参则返回全租户（演练人设实测 96 条
// 跨租户审计）——"隔离交给前置网关"的前提在本形态下不成立（控制面自身仍跑 RBAC）。
func (s *Server) handleAudits(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "audit:read"); !ok {
		return
	}
	q := r.URL.Query()
	tenant := q.Get("tenant")
	// 非平台租户：强制本租户（客户端传什么都不看）；平台租户：允许按 tenant 指定。
	if tenantOrDefault(actx.TenantID) != store.DefaultTenantID {
		tenant = actx.TenantID
	}
	action := q.Get("action")
	var since, until time.Time
	if v := q.Get("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			since = t
		}
	}
	if v := q.Get("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			until = t
		}
	}
	limit := 100
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 1000 {
		limit = 1000
	}
	// 分页（opt-in，向后兼容）：不传 page/pageSize 保持裸数组 + limit 语义；
	// 任一存在则返回统一信封，total = 切片前该租户（含 action/时间窗过滤）的全部行数，
	// 此时忽略 legacy limit（limit 仅约束旧形态）。
	page, pageSize, paged, perr := paginate.ParsePaginationOptIn(q)
	if perr != nil {
		paginate.JSONError(w, http.StatusBadRequest, "invalid page/pageSize")
		return
	}
	if !paged {
		evs := s.store.QueryAudits(r.Context(), tenant, action, since, until, limit)
		paginate.WriteJSON(w, http.StatusOK, evs)
		return
	}
	evs := s.store.QueryAudits(r.Context(), tenant, action, since, until, 0)
	// 稳定排序：时间倒序（最新在前），同刻事件按可用的标识/内容字段兜底，
	// 保证翻页之间顺序确定（AuditEvent 无独立 ID；TraceID 为唯一可用关联标识）。
	sort.SliceStable(evs, func(i, j int) bool {
		if !evs[i].CreatedAt.Equal(evs[j].CreatedAt) {
			return evs[i].CreatedAt.After(evs[j].CreatedAt)
		}
		if evs[i].TraceID != evs[j].TraceID {
			return evs[i].TraceID < evs[j].TraceID
		}
		if evs[i].Action != evs[j].Action {
			return evs[i].Action < evs[j].Action
		}
		if evs[i].Target != evs[j].Target {
			return evs[i].Target < evs[j].Target
		}
		return evs[i].Detail < evs[j].Detail
	})
	total := len(evs)
	data, hasMore := paginate.PaginateSlice(evs, page, pageSize)
	paginate.WriteJSON(w, http.StatusOK, paginate.PaginateResult{
		Data: data, Total: total, Page: page, PageSize: pageSize, HasMore: hasMore,
	})
}
