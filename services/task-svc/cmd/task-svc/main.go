package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/version"
	"github.com/Levango7/OpsMesh/pkg/circuit"
	"github.com/Levango7/OpsMesh/pkg/compress"
	"github.com/Levango7/OpsMesh/pkg/cron"
	applog "github.com/Levango7/OpsMesh/pkg/log"
	"github.com/Levango7/OpsMesh/pkg/metrics"
	"github.com/Levango7/OpsMesh/pkg/ratelimit"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/pkg/trace"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/approval"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/events"
	httpgw "github.com/Levango7/OpsMesh/services/task-svc/internal/http"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/leader"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/scheduler"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/server"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
	"github.com/Levango7/OpsMesh/services/task-svc/pkg/config"
)

// cronMatch 包装 pkg/cron.Match——main.go 不希望每次 fire 闭包都写完整包名。
func cronMatch(expr string, now time.Time) (bool, error) { return cron.Match(expr, now) }

// leaseElectorWithDB 给 K8sLeaseElector 补上自有 sql.DB 的释放：
// K8sLeaseElector.Close 只还租约，不知道后端连接池的存在。
type leaseElectorWithDB struct {
	leader.LeaderElector
	db *sql.DB
}

func (w leaseElectorWithDB) Close() error {
	err := w.LeaderElector.Close()
	if cerr := w.db.Close(); err == nil {
		err = cerr
	}
	return err
}

// buildElector 按配置构造选主器（2026-09-27 补齐多副本安全，TD-60 评估遗留缺陷）。
//   - stub（默认）：永真，仅单副本语义；
//   - mysql：租约真选主（复用 K8sLeaseElector 状态机 + MySQLLeaseOps 后端，
//     私有化部署不依赖 K8s；需 StoreType=sql 且 DSN 非空）。
//
// 声明 mysql 但前置不满足时返回错误由 main fail-fast：声明了 HA 却静默回落
// stub，多副本会重复执行 fire/reclaim——比拒绝启动危险得多（TD-68 同哲学）。
func buildElector(cfg *config.Config) (leader.LeaderElector, error) {
	if cfg.LeaderMode != "mysql" {
		if cfg.LeaderMode != "stub" {
			logx.Warn(context.Background(), "[task-svc] TASK_SVC_LEADER_MODE 无法识别，按 stub（永真）继续",
				"service", "task-svc", "leaderMode", cfg.LeaderMode)
		}
		logx.Info(context.Background(), "[task-svc] 选主=stub（永真，单副本语义）：多副本部署必须设置 TASK_SVC_LEADER_MODE=mysql（需 StoreType=sql）",
			"service", "task-svc", "leaderMode", "stub")
		return leader.NewStub(), nil
	}
	if cfg.StoreType != "sql" || cfg.DSN == "" {
		return nil, fmt.Errorf("TASK_SVC_LEADER_MODE=mysql 需要 TASK_SVC_STORE_TYPE=sql 且 TASK_SVC_DSN 非空（当前 store=%q dsn=%q）",
			cfg.StoreType, cfg.DSN)
	}
	db, err := sql.Open("mysql", cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("open elector db: %w", err)
	}
	// 选主流量极小（每周期一条 UPDATE），独立小连接池，不与业务 store 抢配额。
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(5 * time.Minute)
	ops := leader.NewMySQLLeaseOps(db)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := ops.EnsureTable(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ensure lease table: %w", err)
	}
	logx.Info(ctx, "[task-svc] 选主=mysql", "service", "task-svc",
		"lease", cfg.LeaderLeaseName, "holder", cfg.LeaderHolderID, "ttl", cfg.LeaderTTL.String())
	return leaseElectorWithDB{
		LeaderElector: leader.NewK8sLease(ops, cfg.LeaderLeaseName, cfg.LeaderHolderID),
		db:            db,
	}, nil
}

func main() {
	// P1-6 结构化日志统一：把标准库 log 接入统一 JSON 管道（级别由 OPSMESH_LOG_LEVEL 控制）。
	// 必须最先调用——早于任何日志输出。
	lgr := applog.Init("task-svc")
	cfg := config.Load()

	metrics.Init("task-svc")

	shutdown, err := trace.InitTracer("task-svc", cfg.OTelEndpoint)
	if err != nil {
		lgr.Fatalf("Failed to initialize tracer: %v", err)
	}
	defer shutdown(context.Background())

	// Store 初始化：SQL 模式自动迁移 tasks 表；初始化失败必须阻断启动，不能静默回退内存。
	// MemoryStore / MySQLStore 均实现 TaskStore、ScheduleStore、ResultStore、BatchStore、
	// CanaryStore 五个接口——五个必须同源注入（cs 漏接 svc.SetCanaryStore ⇒ canary API
	// 恒 503 "canary store not available"；D-1 ① 把 /api/v1/tasks/canary 代理到 task-svc
	// 后由真进程冒烟抓出，main_test.go 有接线守卫）。
	memStore := store.NewMemoryStore()
	var (
		ts store.TaskStore     = memStore
		ss store.ScheduleStore = memStore
		rs store.ResultStore   = memStore
		bs store.BatchStore    = memStore
		cs store.CanaryStore   = memStore
	)
	if cfg.StoreType == "sql" {
		// 显式要求 sql 却没配 DSN ⇒ 拒绝启动。
		// 修前的条件是 `StoreType == "sql" && DSN != ""`，于是 STORE_TYPE=sql 而 DSN 漏配时
		// 服务会**静默跑在内存上**：/health 照样 200、指标照常上报，重启即丢全部数据
		// ——这正是本仓反复修过的"假装持久化"形态（对齐 task-svc 与 controlplane 的
		// fail-fast 策略；与"初始化失败不回退内存"是同一条原则的两半）。
		if cfg.DSN == "" {
			lgr.Fatalf("STORE_TYPE=sql 但未配置 DSN：拒绝启动（静默退回内存等于假装持久化）")
		}
		if ms, err := store.NewMySQLStore(cfg.DSN); err != nil {
			lgr.Fatalf("MySQL store 初始化失败，停止启动: %v", err)
		} else {
			ts, ss, rs, bs, cs = ms, ms, ms, ms, ms
			logx.Info(context.Background(), "MySQL store 已启用", "service", "task-svc", "store", "mysql")
			defer func() { _ = ms.Close() }()
		}
	}
	svc := service.NewService(ts, ss, rs, bs)
	svc.SetCanaryStore(cs)

	// A-2 阶段：选主器构造（控制面切流需求）。
	elector, err := buildElector(cfg)
	if err != nil {
		lgr.Fatalf("build elector: %v", err)
	}
	defer func() { _ = elector.Close() }()

	// A-2/#4 阶段：事件总线/审计/SSE 桥接注入（接口注入模式，生产由 main 注入真实实现）。
	// 配置了 TASK_SVC_CONTROLPLANE_URL ⇒ 用 HTTPIngest 把 SSE 与审计回灌控制面
	// （TD-60 #4 方案 A：task-svc 是归属侧权威，控制面只做聚合展示与审计链）。
	// 未配置 ⇒ 保持本地日志实现（开发/单机），并显式告警而不是让前端"悄悄收不到"。
	svc.SetEventBus(events.LogBus{})
	if cfg.ControlplaneURL != "" {
		if cfg.JWTSecret == "" {
			// 配了回灌却没有密钥：要么匿名发送（不可接受），要么静默不发（更难发现）。
			// 与"STORE_TYPE=sql 却没 DSN"同一原则——声明了能力就必须真的具备。
			lgr.Fatalf("TASK_SVC_CONTROLPLANE_URL 已配置但 JWT_SECRET 为空：无法签发服务令牌，拒绝启动")
		}
		ingest, err := events.NewHTTPIngest(cfg.ControlplaneURL, cfg.JWTSecret, "task-svc")
		if err != nil {
			lgr.Fatalf("事件/审计回灌初始化失败: %v", err)
		}
		defer func() { _ = ingest.Close() }()
		svc.SetAuditSink(ingest)
		svc.SetSSEBridge(ingest)
		logx.Info(context.Background(), "[task-svc] 事件/审计回灌已启用",
			"service", "task-svc", "controlplane", cfg.ControlplaneURL)
	} else {
		svc.SetAuditSink(events.LogAuditSink{})
		svc.SetSSEBridge(events.StubSSEBridge{})
		// 审计整改批次2：默认 SSE 桩只写日志、不向 /api/v1/events 转发，
		// 依赖 SSE 的前端会收不到任务状态推送。生产部署必须配置回灌地址。
		logx.Warn(context.Background(), "[task-svc] SSE bridge = stub（仅日志，不转发）——依赖 /api/v1/events 的前端收不到任务状态推送；生产需配置 TASK_SVC_CONTROLPLANE_URL",
			"service", "task-svc", "sseBridge", "stub")
	}

	cb := circuit.New("task-execution", 5, 30*time.Second)
	svc.SetCircuitBreaker(cb)

	srv := server.NewServer(svc, elector)
	// gRPC 鉴权未启用时（无 TASK_SVC_GRPC_AUTH_SECRET），调用方不携带 service 身份，
	// 关闭按身份覆盖的租户校验以保持既有部署行为；启用后强制校验。
	srv.SetSkipTenantScope(cfg.GRPCAuthSecret == "")

	if cfg.GRPCAuthSecret != "" && cfg.GRPCAuthSecret == cfg.JWTSecret {
		lgr.Fatal("TASK_SVC_GRPC_AUTH_SECRET must differ from JWT_SECRET (user access tokens must not authenticate task RPCs)")
	}
	unaryInterceptors := []grpc.UnaryServerInterceptor{ratelimit.GRPCInterceptor()}
	// 服务间 gRPC 鉴权是显式开关：未配置 TASK_SVC_GRPC_AUTH_SECRET 时保持既有部署行为
	// （控制面客户端此时也不携带令牌），避免未启用该密钥的环境整栈被打成 401。
	// 配置后强制校验，并要求客户端以 TASK_SVC_GRPC_TOKEN 传入同一密钥。
	if cfg.GRPCAuthSecret != "" {
		unaryInterceptors = append(unaryInterceptors, server.AuthorizationInterceptor(cfg.GRPCAuthSecret))
	}
	grpcServer := grpc.NewServer(
		grpc.ChainUnaryInterceptor(unaryInterceptors...),
	)
	taskv1.RegisterTaskServiceServer(grpcServer, srv)
	taskv1.RegisterScheduleServiceServer(grpcServer, srv)
	taskv1.RegisterResultServiceServer(grpcServer, srv)
	taskv1.RegisterBatchServiceServer(grpcServer, srv)
	taskv1.RegisterLeaderElectorServiceServer(grpcServer, srv)

	healthServer := health.NewServer()
	grpc_health_v1.RegisterHealthServer(grpcServer, healthServer)
	healthServer.SetServingStatus("opsmesh.task.v1.TaskService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.task.v1.ScheduleService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.task.v1.ResultService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.task.v1.BatchService", grpc_health_v1.HealthCheckResponse_SERVING)

	grpcLis, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.GRPCPort))
	if err != nil {
		lgr.Fatalf("Failed to listen on gRPC port %d: %v", cfg.GRPCPort, err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready"))
	})
	// 版本面（TD-76）：与 controlplane 的 GET /version 对齐——不 exec 进
	// 容器即可确认实例版本。Dockerfile.service 的 -ldflags
	// -X internal/version.Version 注入此前是死注入（服务二进制不引用
	// internal/version，链接器无符号可改）；本端点使其生效。
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"service":   "task-svc",
			"version":   version.Version,
			"commit":    version.Commit,
			"date":      version.Date,
			"goVersion": runtime.Version(),
			"goos":      runtime.GOOS,
			"goarch":    runtime.GOARCH,
		})
	})
	mux.Handle("/metrics", metrics.GetHandler())

	// P0 HTTP 业务网关：将 gRPC service 方法包装为 REST 端点，路径对齐 controlplane。
	// /api/v1/tasks, /api/v1/tasks/{id}/cancel|result|approve|reject, /api/v1/schedules[/{id}]。
	// 鉴权/租户走 tenant.RequireTenant（只包 /api/，infra 路由不受影响）。
	// 默认启用（cfg.HTTPGatewayEnabled）；测试/CI 可经 TASK_SVC_HTTP_GATEWAY_ENABLED=false 关闭。
	if cfg.HTTPGatewayEnabled {
		httpGateway := httpgw.NewGateway(svc, cfg.JWTSecret)
		// M5 增强：初始化审批引擎
		approvalEngine := approval.New()
		httpGateway.SetApprovalEngine(approvalEngine)
		// 业务路由先挂到独立 mux，再以严格租户校验整体挂到 /api/。
		// infra 路由（/health、/ready、/version、/metrics）留在外层 mux，
		// 否则 kubelet 探针与 Prometheus 抓取会被 403（此前整链包 tenant.Middleware
		// 只做宽松兜底，换严格模式必须同时完成这个拆分）。
		apiMux := http.NewServeMux()
		httpGateway.RegisterRoutes(apiMux)
		mux.Handle("/api/", tenant.RequireTenant(cfg.JWTSecret)(apiMux))
		logx.Info(context.Background(), "HTTP 业务网关已启用（/api/v1/tasks, /api/v1/schedules）", "service", "task-svc")
	} else {
		logx.Info(context.Background(), "HTTP 业务网关已关闭（TASK_SVC_HTTP_GATEWAY_ENABLED=false）", "service", "task-svc")
	}

	var handler http.Handler = mux
	handler = metrics.HTTPMiddleware(handler)
	handler = ratelimit.Middleware()(handler)
	handler = compress.Middleware()(handler)
	// 租户中间件不再整链包裹：业务路由已由 /api/ 的 RequireTenant 覆盖，
	// infra 路由（探针/指标）必须保持无租户可访问。
	handler = trace.HTTPMiddleware("github.com/Levango7/OpsMesh/task-svc")(handler)

	httpServer := &http.Server{
		ReadHeaderTimeout: 15 * time.Second, // G112 Slowloris 防护
		Addr:              fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:           handler,
	}

	// schedulerRootCtx 是 scheduler 三循环的共享生命周期上下文：信号触发 cancel
	// 时 3 循环 select 全部退出（与 controlplane 4 循环的 ctx 取消退出行为一致）。
	schedulerRootCtx, cancelScheduler := context.WithCancel(context.Background())
	defer cancelScheduler()

	// A-1 阶段：fire/reclaim 闭包直接读 store 全部任务、按 controlplane 同样规则
	// 派生 pending 实例或回收超期 running——不污染 TaskStore 公开方法集。
	// 派生规则：ParentID=="" + Schedule!="" + cron.Match 命中 + 本分钟未触发过。
	// 回收规则：status=running + ClaimAt 早于 maxAge + 持有者无活跃心跳。
	// A-2 阶段：renew 通过 LeaderElector 接口注入（stub 永真为默认，
	// 生产环境可注入 K8sLeaseElector 实现多副本选主）。
	// ShadowMode=true 时，task-svc 不执行 fire/reclaim（真正只读），只有 controlplane 调度。
	// 这防止共库双调度器并发写 tasks 表。
	var reclaimFn scheduler.ReclaimFunc
	var fireFn scheduler.FireFunc
	if !cfg.ShadowMode {
		reclaimFn = func(ctx context.Context, maxAge time.Duration) int {
			if maxAge <= 0 {
				maxAge = 30 * time.Second
			}
			cutoff := time.Now().Add(-maxAge)
			reclaimed := 0
			reclaimFailed := 0
			for _, t := range ts.AllTasks() {
				if t.Status != "running" || t.ClaimedAt.IsZero() || !t.ClaimedAt.Before(cutoff) {
					continue
				}
				if ts.ReclaimTask(t.TaskID, t.ClaimEpoch, t.Version) {
					reclaimed++
				} else {
					reclaimFailed++
					logx.Warn(ctx, "[reclaim] CAS failed (state/epoch changed since snapshot)", "service", "task-svc", "taskID", t.TaskID)
				}
			}
			// 计数在这里出，不在调度器里出：reclaimed/reclaimFailed 是这一轮的事实来源，
			// 再往上抛一层去重算就是"用派生指标代替判定面"。失败必须单独成序列——
			// 只有 reclaimed 时，"一轮全部更新失败"与"本轮确实无可回收任务"无法区分。
			metrics.AddBusinessMetric("task_reclaimed", float64(reclaimed), nil)
			metrics.AddBusinessMetric("task_reclaim_failures", float64(reclaimFailed), nil)
			return reclaimed
		}
		fireFn = func(ctx context.Context, now time.Time) int {
			fired := 0
			fireFailed := 0
			minuteStart := now.Truncate(time.Minute)
			for _, t := range ts.AllTasks() {
				if t.ParentID != "" || t.Schedule == "" {
					continue
				}
				ok, err := cronMatch(t.Schedule, now)
				if err != nil || !ok {
					continue
				}
				if !t.LastFiredAt.IsZero() && !t.LastFiredAt.Before(minuteStart) {
					continue
				}
				if ts.MarkFired(t.TaskID, now, t.Version) {
					fired++
				} else {
					fireFailed++
					logx.Warn(ctx, "[fire] CAS failed (already fired in this window)", "service", "task-svc", "taskID", t.TaskID)
				}
			}
			// 同 reclaimFn：本轮事实就地成序列，失败单独一列（见上）。
			metrics.AddBusinessMetric("task_scheduled_fired", float64(fired), nil)
			metrics.AddBusinessMetric("task_scheduled_fire_failures", float64(fireFailed), nil)
			return fired
		}
	}
	sched := scheduler.New(
		schedulerRootCtx,
		reclaimFn,
		fireFn,
		func(ctx context.Context, ttl time.Duration) bool {
			ok := elector.Renew(ctx, ttl)
			if !ok {
				// 续租失败（租约被抢/过期）：与 reclaim/fire 同走 business metrics，
				// 告警建议 rate() > 0 持续即多副本竞争或 lease 后端异常。
				metrics.AddBusinessMetric("task_leader_renew_failures", 1, nil)
			}
			return ok
		},
	)
	sched.Start()

	// A-2 影子模式（TASK_SVC_SHADOW_MODE=true 开启）：在常规 scheduler 之外额外启动
	// 只读影子循环，评估 task 派生/回收期望并与现状对比；不写任何 store 状态。
	// 生命周期与 schedulerRootCtx 绑定，cancel 时自动退出。
	if cfg.ShadowMode {
		shadow := scheduler.NewShadowLoop(ts)
		shadow.Start(schedulerRootCtx)
	}

	go func() {
		logx.Info(context.Background(), "Starting gRPC server", "service", "task-svc", "port", cfg.GRPCPort)
		if err := grpcServer.Serve(grpcLis); err != nil {
			lgr.Fatalf("gRPC server failed: %v", err)
		}
	}()

	go func() {
		logx.Info(context.Background(), "Starting HTTP server (health/ready/metrics + business gateway)",
			"service", "task-svc", "port", cfg.HTTPPort)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			lgr.Fatalf("HTTP server failed: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	logx.Info(context.Background(), "Shutting down...", "service", "task-svc")

	healthServer.SetServingStatus("opsmesh.task.v1.TaskService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.task.v1.ScheduleService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.task.v1.ResultService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.task.v1.BatchService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	grpcServer.GracefulStop()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logx.Error(shutdownCtx, "HTTP server shutdown error", err, "service", "task-svc")
	}

	logx.Info(context.Background(), "Server stopped", "service", "task-svc")
}
