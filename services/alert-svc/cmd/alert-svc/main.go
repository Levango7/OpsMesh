package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Levango7/OpsMesh/internal/version"
	"github.com/Levango7/OpsMesh/pkg/circuit"
	"github.com/Levango7/OpsMesh/pkg/compress"
	applog "github.com/Levango7/OpsMesh/pkg/log"
	"github.com/Levango7/OpsMesh/pkg/metrics"
	"github.com/Levango7/OpsMesh/pkg/ratelimit"
	"github.com/Levango7/OpsMesh/pkg/security"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/pkg/trace"
	alertv1 "github.com/Levango7/OpsMesh/services/alert-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/engine"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/escalation"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/incident"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/notify"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/rpcauth"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/server"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/store"
	"github.com/Levango7/OpsMesh/services/alert-svc/pkg/config"
)

func main() {
	// P1-6 结构化日志统一：把标准库 log 接入统一 JSON 管道（级别由 OPSMESH_LOG_LEVEL 控制）。
	// 必须最先调用——早于任何日志输出。
	lgr := applog.Init("alert-svc")
	cfg := config.Load()
	// 开了 PagerDuty 却没给 gRPC 凭据 ⇒ 启动即拒（判据在 config.Validate 里，可单测）。
	// 放在最前面：这时还没有创建任何 store/engine，失败不会留下半启动的资源。
	if err := cfg.Validate(); err != nil {
		lgr.Fatalf("alert-svc 启动被拒绝: %v", err)
	}

	metrics.Init("alert-svc")

	shutdown, err := trace.InitTracer("alert-svc", cfg.OTelEndpoint)
	if err != nil {
		lgr.Fatalf("Failed to initialize tracer: %v", err)
	}
	defer shutdown(context.Background())

	// Store 初始化：StoreType=sql 且 DSN 非空时接 MySQL（自动建表）；未配置时用内存。
	// 注意：显式配置了 sql+DSN 却初始化失败 = 直接阻断启动，不回退内存。
	// 资源泄漏修复：MySQL 分支成功后 defer ms.Close() 释放连接池（对齐 task-svc main）。
	var st store.AlertStore = store.NewMemoryStore()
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
			// StoreType=sql 且 DSN 已显式配置 = 运维明确要求持久化存储。此时回退内存会让
			// 服务看起来正常（/health 仍 200）却在重启后丢光数据，属静默数据丢失陷阱；
			// 故直接阻断启动（对齐 controlplane --production 与 task-svc 的 fail-fast 策略）。
			lgr.Fatalf("MySQL store 初始化失败，停止启动: %v", err)
		} else {
			st = ms
			lgr.Info(context.Background(), "MySQL store 已启用")
			defer func() { _ = ms.Close() }()
		}
	}
	eng := engine.NewEngine(nil)

	svc := service.NewService(eng, st)

	// 事件面接线：告警触发后尽力而为转发到 incident-svc（与 PagerDuty 外发相互独立）。
	// 未配置地址时保持旧行为（只落库 + 可选 PagerDuty），不引入隐式依赖。
	if url := strings.TrimSpace(os.Getenv("ALERT_SVC_INCIDENT_URL")); url != "" {
		svc.SetIncidentSink(incident.NewClient(url, 10*time.Second))
		lgr.Info(context.Background(), "incident-svc alert forwarding enabled", "target", url)
	}

	var cb *circuit.Breaker
	var pdNotifier notify.Notifier
	if cfg.PagerDutyEnabled {
		pdClient := notify.NewPagerDutyClient(cfg.PagerDutyRoutingKey, cfg.PagerDutyAPIURL, 10*time.Second, false)
		cb = circuit.New("pagerduty", 5, 30*time.Second)
		pdNotifier = pdClient
		svc.SetNotifier(pdClient)
		svc.SetCircuitBreaker(cb)
		// 通道已启用 ⇒ 先把失败计数的两条序列登记成 0，让"第一次失败"就能被 increase() 看见。
		service.InitNotifyFailureBaseline()
		lgr.Info(context.Background(), "PagerDuty notifications enabled",
			"routingKey", maskRoutingKey(cfg.PagerDutyRoutingKey))
	}

	srv := server.NewServer(svc)

	esc := escalation.NewEscalator()
	escHandler := server.NewEscalationHandler(esc)

	// 升级引擎接线：告警触发（Evaluate）时进入升级状态机——修前 StartEscalation 全仓零调用，
	// 后台 checkEscalations 遍历的 e.escalations 恒空，P1「未确认→升级上级」实际从不工作。
	// 外部通道（PagerDuty）启用时把每个升级级别经 TriggerEvent 外发；未启用则只推进状态不发。
	svc.SetEscalationStarter(esc)
	if pdNotifier != nil {
		esc.SetNotificationFunc(func(alertID string, level int, channels []string) error {
			if !channelsInclude(channels, "pagerduty") {
				// 该级别不要求 PagerDuty（或要求尚未实现的通道）：只推进状态，不外发。
				return nil
			}
			source, summary, severity := "", fmt.Sprintf("alert %s escalated to level %d", alertID, level), "warning"
			if a := st.Alert(alertID); a != nil {
				source = a.DeviceID
				summary = fmt.Sprintf("[升级 L%d] %s", level, a.Message)
				if a.Severity != "" {
					severity = a.Severity
				}
			}
			return pdNotifier.TriggerEvent(source, summary, severity, alertID, map[string]interface{}{
				"escalation_level": level,
				"channels":         channels,
			})
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	esc.Start(ctx)

	grpcServer := grpc.NewServer(
		grpc.ChainUnaryInterceptor(
			trace.GRPCServerInterceptor(),
			ratelimit.GRPCInterceptor(),
			// 鉴权放最后：trace/ratelimit 的观测与限流对未认证请求也应当生效
			// （否则枚举 token 的尝试会绕开速率限制直打鉴权比较）。
			rpcauth.New(cfg.GRPCAuthToken),
		),
	)
	if cfg.GRPCAuthToken == "" {
		lgr.Warn(context.Background(), "gRPC auth: 未配置 ALERT_SVC_GRPC_TOKEN ⇒ 该面无鉴权（出厂只绑 127.0.0.1；"+
			"PAGERDUTY_ENABLED=true 时启动会被拒绝，见 config.Validate）")
	} else {
		lgr.Info(context.Background(), "gRPC auth: 已启用共享密钥鉴权（authorization: Bearer <ALERT_SVC_GRPC_TOKEN>）")
	}
	alertv1.RegisterAlertServiceServer(grpcServer, srv)

	healthServer := health.NewServer()
	grpc_health_v1.RegisterHealthServer(grpcServer, healthServer)
	healthServer.SetServingStatus("opsmesh.alert.v1.AlertService", grpc_health_v1.HealthCheckResponse_SERVING)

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
			"service":   "alert-svc",
			"version":   version.Version,
			"commit":    version.Commit,
			"date":      version.Date,
			"goVersion": runtime.Version(),
			"goos":      runtime.GOOS,
			"goarch":    runtime.GOARCH,
		})
	})
	mux.Handle("/metrics", metrics.GetHandler())

	apiMux := http.NewServeMux()
	escHandler.RegisterRoutes(apiMux)
	mux.Handle("/api/", tenantAPIHandler(apiMux, os.Getenv("ALERT_SVC_JWT_SECRET")))

	corsConfig := security.CORSConfig{
		AllowedOrigins: []string{"https://opsmesh.io", "https://app.opsmesh.io"},
		AllowedMethods: []string{"GET", "POST", "PUT", "DELETE"},
		AllowedHeaders: []string{"Content-Type", "Authorization", "X-User-ID"},
	}

	var handler http.Handler = mux
	handler = metrics.HTTPMiddleware(handler)
	handler = security.SecurityHeadersMiddleware()(handler)
	handler = security.ConnectionLimit(100)(handler)
	handler = security.RequestSizeLimit(1 << 20)(handler)
	handler = security.IPRateLimit(60, time.Minute)(handler)
	handler = security.UserRateLimit(120, time.Minute)(handler)
	handler = ratelimit.Middleware()(handler)
	handler = compress.Middleware()(handler)
	handler = corsConfig.Middleware()(handler)
	handler = trace.HTTPMiddleware("github.com/Levango7/OpsMesh/alert-svc")(handler)

	httpServer := &http.Server{
		Addr:    fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler: handler,
		// G112 Slowloris 防护：ReadHeaderTimeout 必须单独设——ReadTimeout 覆盖
		// 「读整个请求（含体）」，慢速攻击方可把头部以任意低速率拖满 30s 仍占用
		// 连接；只有 ReadHeaderTimeout 约束「等头部读完」这一段。与 device-svc/
		// task-svc 的 15s 取值对齐。
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		lgr.Info(context.Background(), "Starting gRPC server", "port", cfg.GRPCPort)
		if err := grpcServer.Serve(grpcLis); err != nil {
			lgr.Fatalf("gRPC server failed: %v", err)
		}
	}()

	go func() {
		lgr.Info(context.Background(), "Starting HTTP health server", "port", cfg.HTTPPort)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			lgr.Fatalf("HTTP server failed: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	lgr.Info(context.Background(), "Shutting down...")

	cancel()
	esc.Stop()

	healthServer.SetServingStatus("opsmesh.alert.v1.AlertService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer shutdownCancel()

	grpcServer.GracefulStop()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		lgr.Error(context.Background(), "HTTP server shutdown error", err)
	}

	lgr.Info(context.Background(), "Server stopped")
}

// tenantAPIHandler wraps API routes with tenant enforcement; infra routes
// (/health, /ready, /metrics, /version) stay outside the wrapper.
func tenantAPIHandler(api http.Handler, authSecret string) http.Handler {
	return tenant.RequireTenant(authSecret)(api)
}

// maskRoutingKey returns a masked version of the routing key for logging.
func maskRoutingKey(key string) string {
	if len(key) <= 8 {
		return "****"
	}
	return key[:4] + "..." + key[len(key)-4:]
}

// channelsInclude reports whether an escalation level targets the given channel.
// An empty channel list is treated as "use the sole configured external
// channel" so a level that does not name channels is not silently dropped.
func channelsInclude(channels []string, want string) bool {
	if len(channels) == 0 {
		return true
	}
	for _, c := range channels {
		if strings.EqualFold(c, want) {
			return true
		}
	}
	return false
}
