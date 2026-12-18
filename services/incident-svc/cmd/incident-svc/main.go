package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	applog "github.com/Levango7/OpsMesh/pkg/log"
	"github.com/Levango7/OpsMesh/pkg/metrics"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/aggregate"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/handler"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/incident-svc/internal/store"
	"github.com/Levango7/OpsMesh/services/incident-svc/pkg/config"
)

func main() {
	// P1-6 结构化日志统一：把标准库 log 接入统一 JSON 管道（级别由 OPSMESH_LOG_LEVEL 控制）。
	// 必须最先调用——早于任何日志输出。
	lgr := applog.Init("incident-svc")
	cfg := config.Load()

	metrics.Init("incident-svc")

	// Store 初始化：StoreType=sql 且 DSN 非空时接 MySQL（自动建表）；失败或未配置回退内存。
	var storeImpl models.IncidentStore = models.NewMemoryStore()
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
			storeImpl = ms
			lgr.Info(context.Background(), "MySQL store 已启用")
		}
	}
	eng := aggregate.NewEngine(cfg.AggregationWindow)
	svc := service.NewService(storeImpl, eng)
	h := handler.NewHandler(svc)
	// AI-03/AI-04/AI-06 候选标注开关（OPSMESH_AIOPS_ENABLED，候选建议语义，
	// 只影响查询面响应副本——incident 创建/分级/状态机行为不变）。
	h.SetAIOpsEnabled(cfg.AIOpsEnabled)
	if cfg.AIOpsEnabled {
		lgr.Info(context.Background(), "AIOps incident candidate annotations enabled (OPSMESH_AIOPS_ENABLED)")
	}

	mux := buildMux(h, os.Getenv("INCIDENT_SVC_JWT_SECRET"))

	httpServer := &http.Server{
		ReadHeaderTimeout: 15 * time.Second, // G112 Slowloris 防护
		Addr:              fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:           metrics.HTTPMiddleware(mux),
	}

	go func() {
		lgr.Info(context.Background(), "Starting incident-svc HTTP server", "port", cfg.HTTPPort)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			lgr.Fatalf("HTTP server failed: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	lgr.Info(context.Background(), "Shutting down...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		lgr.Error(context.Background(), "HTTP server shutdown error", err)
	}

	lgr.Info(context.Background(), "Server stopped")
}

// buildMux 装配 incident-svc 的 HTTP 路由，是 main 与回归测试共用的单一装配面。
//
// 关键约束：业务路由（/api/*）经 tenant.RequireTenant；infra 路由
// （/health、/ready、/version、/api/v1/health）与 /metrics 挂在**外层** mux，
// 不进租户校验。探针不带 X-Tenant-ID，一旦被 RequireTenant 包裹就会恒 403，
// 容器永远 unhealthy（tenant pilot 曾把整套路由混挂进 apiMux 而引入此回归）。
func buildMux(h *handler.Handler, authSecret string) *http.ServeMux {
	mux := http.NewServeMux()
	apiMux := http.NewServeMux()
	mux.Handle("/metrics", metrics.GetHandler())
	h.RegisterAPIRoutes(apiMux)
	h.RegisterInfraRoutes(mux)
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready"))
	})
	mux.Handle("/api/", tenant.RequireTenant(authSecret)(apiMux))
	return mux
}
