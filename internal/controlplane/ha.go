package controlplane

// ha.go 实现 Phase 3 控制面 HA 管理 HTTP handler。
//
// API 端点：
//   - GET  /api/v1/ha/status     获取 HA 状态（leader/follower/实例列表）
//   - GET  /api/v1/ha/instances  列出所有控制面实例
//   - POST /api/v1/ha/failover   手动切换 leader
//   - GET  /api/v1/ha/health     健康检查
//
// 设计要点：
//   - 用现有 LeaderStore（s.store.IsLeader）查询 leader 状态；
//   - MVP 简单实现：返回当前实例信息 + leader 状态；
//   - 错误响应统一 {"error": "message"} 格式；
//   - 鉴权：ha:read/ha:write 权限。
//   - failover MVP 仅返回当前状态（实际选主由 leader_lease 表续租驱动，
//     手动切换需运维摘掉当前 leader Pod 触发重新选举）。

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
	"github.com/Levango7/OpsMesh/internal/version"
)

// haInstanceInfo 控制面实例信息（HA 状态查询返回）。
type haInstanceInfo struct {
	InstanceID       string    `json:"instanceId"`
	Hostname         string    `json:"hostname"`
	HTTPPort         int       `json:"httpPort"`
	GRPCPort         int       `json:"grpcPort"`
	Role             string    `json:"role"` // "leader" | "follower"
	IsLeader         bool      `json:"isLeader"`
	LeaderInstanceID string    `json:"leaderInstanceId,omitempty"`
	Version          string    `json:"version,omitempty"`
	LastHeartbeat    time.Time `json:"lastHeartbeat,omitempty"`
}

// haInstanceLister 控制面实例心跳枚举能力（SQLStore 实现；memory 无此能力）。
type haInstanceLister interface {
	ListControlplaneInstances(ctx context.Context, recentSince time.Time) ([]*sqlstore.ControlplaneInstance, error)
}

// haInstanceBeater 实例心跳写入能力（SQLStore 实现）。
type haInstanceBeater interface {
	UpsertControlplaneInstance(ctx context.Context, inst *sqlstore.ControlplaneInstance) error
	DeleteStaleControlplaneInstances(ctx context.Context, before time.Time) (int64, error)
}

// instanceHeartbeatLoop 周期写实例心跳 + 角色，并清理过期行（审计整改批次16）。
// 仅在存储具备心跳能力时运行；memory 模式直接返回（单副本无需枚举）。
func (s *Server) instanceHeartbeatLoop(ctx context.Context) {
	beater, ok := s.store.(haInstanceBeater)
	if !ok {
		return
	}
	startedAt := time.Now()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	beat := func() {
		cur := s.haCurrentInstance()
		if err := beater.UpsertControlplaneInstance(ctx, &sqlstore.ControlplaneInstance{
			InstanceID: cur.InstanceID,
			Hostname:   cur.Hostname,
			HTTPPort:   cur.HTTPPort,
			GRPCPort:   cur.GRPCPort,
			Role:       cur.Role,
			Version:    cur.Version,
			StartedAt:  startedAt,
		}); err != nil {
			logx.Warn(ctx, "实例心跳写入失败", "error", err)
		}
		if _, err := beater.DeleteStaleControlplaneInstances(ctx, time.Now().Add(-time.Minute)); err != nil {
			logx.Warn(ctx, "清理过期实例心跳失败", "error", err)
		}
	}

	beat()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			beat()
		}
	}
}

// recordLeaderGate 记录一个 leader-only 后台循环本轮是否获准执行。
// 只记录、不改变门控行为——门控判据是否该从 store.IsLeader() 改为 electorClient
// 属于 TD-60 切流的 owner 裁决（见 docs/architecture-audit-2026-11-23.md §2.F）。
func (s *Server) recordLeaderGate(loop string, leader bool) {
	if s.metrics == nil {
		return
	}
	result := "skipped"
	if leader {
		result = "ran"
	}
	s.metrics.IncLeaderGatedLoop(loop, result)
}

// leaderLeaseLoop 周期续租 store 层领导租约（SQLStore / MultiSchemaStore）。
//
// 修复：此前生产代码从未调用 RenewLeadership，SQLStore 的 isLeader 从未被置位，
// IsLeader() 恒为 false，导致 10+ 处仅 leader 执行的后台循环（schedule/reclaim/
// archive/audit/deployReconcile/workflowSchedule 等）在 SQL 模式下静默不跑。
// MemoryStore.RenewLeadership 恒 true，本循环对其是 no-op；SQL 模式下每 interval
// 抢占/续租一次 leader_lease，多副本只有租约持有者通过 IsLeader() 门控。
func (s *Server) leaderLeaseLoop(ctx context.Context) {
	const (
		leaseTTL      = 15 * time.Second
		leaseInterval = 5 * time.Second
	)
	if s.store == nil {
		return
	}
	if s.store.RenewLeadership(ctx, leaseTTL) {
		logx.Info(ctx, "leader 租约已获取", "ttl", leaseTTL.String())
	}
	ticker := time.NewTicker(leaseInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.store.RenewLeadership(ctx, leaseTTL) && s.metrics != nil {
				s.metrics.IncLeaderLeaseFailure() // 续租失败（被抢/过期），审计缺口：选主失败原先只在日志不可见
			}
		}
	}
}

// haStatusResponse HA 状态响应。
type haStatusResponse struct {
	Leader      haInstanceInfo   `json:"leader"`
	Current     haInstanceInfo   `json:"current"`
	Instances   []haInstanceInfo `json:"instances"`
	Replicas    int              `json:"replicas"`
	GeneratedAt time.Time        `json:"generatedAt"`
}

// haInstanceID 返回当前实例 ID（hostname:httpPort，MVP 简单方案）。
func (s *Server) haInstanceID() string {
	host, err := os.Hostname()
	if err != nil {
		// 取不到主机名（极端环境）时用稳定占位符，保证实例 ID 非空可展示。
		host = "unknown"
	}
	return host
}

// haCurrentInstance 返回当前实例信息。
func (s *Server) haCurrentInstance() haInstanceInfo {
	isLeader := false
	leaderInstanceID := ""
	leaderKnown := true
	if s.electorClient != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		// errcheck：显式接收 err 并留痕（**不改变 isLeader/leaderInstanceID 的取值**，
		// 只把原先被 `_` 静默丢弃的失败原因记录下来）。
		var lerr error
		isLeader, leaderInstanceID, lerr = s.electorClient.IsLeader(ctx)
		if lerr != nil {
			leaderKnown = false // 选主结论不可确认：指标记 -1，不伪装成 follower
			logx.Warn(ctx, "查询选主状态失败", "error", lerr)
		}
	} else {
		// 回退：使用 store.IsLeader()（单副本/开发模式）
		isLeader = s.store.IsLeader(context.Background())
	}
	// 2026-11-23 审计 §2.F：把选主结论推到 /metrics，使「门控判据与选主脱节」可见。
	if s.metrics != nil {
		s.metrics.SetLeaderStatus(isLeader, leaderKnown)
		if !leaderKnown {
			s.metrics.IncLeaderLeaseFailure() // electorClient RPC 失败：选主结论不可确认
		}
	}
	role := "follower"
	if isLeader {
		role = "leader"
	}
	return haInstanceInfo{
		InstanceID:       s.haInstanceID(),
		Hostname:         s.haInstanceID(),
		HTTPPort:         s.httpPort,
		GRPCPort:         s.grpcPort,
		Role:             role,
		IsLeader:         isLeader,
		LeaderInstanceID: leaderInstanceID,
		Version:          version.Version,
	}
}

// handleHAStatus 处理 GET /api/v1/ha/status：获取 HA 状态。
//
// 审计整改批次16：多副本时经 controlplane_instances 心跳表枚举全部实例，
// 而不是只返回当前实例 + "unknown" leader 占位。
func (s *Server) handleHAStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireProd(w, r, "ha:read"); !ok {
		return
	}
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	current := s.haCurrentInstance()
	instances := s.haListInstances(r.Context(), current)
	leader := current
	for _, inst := range instances {
		if inst.IsLeader {
			leader = inst
			break
		}
	}
	if !leader.IsLeader && !current.IsLeader {
		// 时钟偏差/心跳缺失时兜底：保留占位语义，但带 LeaderInstanceID。
		leader = haInstanceInfo{
			InstanceID:       "unknown",
			Hostname:         "unknown",
			Role:             "leader",
			IsLeader:         true,
			LeaderInstanceID: current.LeaderInstanceID,
		}
	}
	resp := haStatusResponse{
		Leader:      leader,
		Current:     current,
		Instances:   instances,
		Replicas:    len(instances),
		GeneratedAt: time.Now(),
	}
	if s.cfg != nil && s.cfg.Replicas > resp.Replicas {
		resp.Replicas = s.cfg.Replicas
	}
	paginate.WriteJSON(w, http.StatusOK, resp)
}

// haListInstances 通过心跳表枚举存活实例；无该能力（memory/未迁移库）时退回当前实例。
func (s *Server) haListInstances(ctx context.Context, current haInstanceInfo) []haInstanceInfo {
	lister, ok := s.store.(haInstanceLister)
	if !ok {
		return []haInstanceInfo{current}
	}
	rows, err := lister.ListControlplaneInstances(ctx, time.Now().Add(-30*time.Second))
	if err != nil || len(rows) == 0 {
		return []haInstanceInfo{current}
	}
	out := make([]haInstanceInfo, 0, len(rows))
	for _, row := range rows {
		out = append(out, haInstanceInfo{
			InstanceID:    row.InstanceID,
			Hostname:      row.Hostname,
			HTTPPort:      row.HTTPPort,
			GRPCPort:      row.GRPCPort,
			Role:          row.Role,
			IsLeader:      row.Role == "leader",
			Version:       row.Version,
			LastHeartbeat: row.LastHeartbeat,
		})
	}
	return out
}

// handleHAInstances 处理 GET /api/v1/ha/instances：列出所有控制面实例。
//
// 审计整改批次16：经 controlplane_instances 心跳表枚举（30s TTL）；
// 无该能力时退回当前实例。
func (s *Server) handleHAInstances(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireProd(w, r, "ha:read"); !ok {
		return
	}
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	current := s.haCurrentInstance()
	instances := s.haListInstances(r.Context(), current)
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"instances": instances,
		"count":     len(instances),
	})
}

// handleHAFailover 处理 POST /api/v1/ha/failover：手动切换 leader。
//
// 审计整改批次1：原实现返回 200 "accepted"+simulated:false 但**不做任何切换**，
// 属假成功（运维会误以为已触发切主）。选主由 leader_lease 续租驱动、task-svc
// 为权威源，"强制作废当前 leader 租约" 的跨实例操作尚未接线 ⇒ 显式 501，
// 并给出可执行的替代路径（摘掉当前 leader 实例，租约自然过期后重新选主）。
func (s *Server) handleHAFailover(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireProd(w, r, "ha:write"); !ok {
		return
	}
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	paginate.WriteJSON(w, http.StatusNotImplemented, map[string]interface{}{
		"code":        "ERR_NOT_IMPLEMENTED",
		"error":       "手动 leader 切换尚未接线：选主由 leader_lease 续租驱动（权威源 task-svc）",
		"current":     s.haCurrentInstance(),
		"alternative": "摘除当前 leader 实例（滚动重启/缩容）后，租约过期将自动触发重新选主",
	})
}

// handleHAHealth 处理 GET /api/v1/ha/health：健康检查。
//
// 返回当前实例健康状态 + leader 状态，供负载均衡/监控探针使用。
func (s *Server) handleHAHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	current := s.haCurrentInstance()
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"status":    "healthy",
		"instance":  current,
		"timestamp": time.Now(),
	})
}

// registerControlplaneHARoutes 挂载控制面 HA 管理面 4 条路由（与 ha_ops.go 的设备 HA 下发
// registerHARoutes 区分命名：后者注册 POST /api/v1/ha）。
// 审计发现：ha.go 的 handleHAStatus/Instances/Failover/Health 已实现且有单测，但全仓
// 没有任何 mux 注册 ⇒ 线上 /api/v1/ha/* 全 404（dead handler）。这里统一挂载：
// status/instances 需 ha:read、failover 需 ha:write（显式 501）、health 为匿名探针。
// 鉴权统一走 requireProd（兼容 JWT / API Key / 网关头 / demo），与全站授权口径一致
// （此前用 requirePermission 只认 JWT/Cookie，API Key 与网关头部署会被 401）。
func (s *Server) registerControlplaneHARoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/ha/status", s.handleHAStatus)
	mux.HandleFunc("/api/v1/ha/instances", s.handleHAInstances)
	mux.HandleFunc("/api/v1/ha/failover", s.handleHAFailover)
	mux.HandleFunc("/api/v1/ha/health", s.handleHAHealth)
}
