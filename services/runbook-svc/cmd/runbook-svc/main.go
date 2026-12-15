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
	"github.com/Levango7/OpsMesh/services/runbook-svc/internal/handler"
	"github.com/Levango7/OpsMesh/services/runbook-svc/internal/runner"
	"github.com/Levango7/OpsMesh/services/runbook-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/runbook-svc/internal/store"
	"github.com/Levango7/OpsMesh/services/runbook-svc/pkg/config"
)

func main() {
	// P1-6 结构化日志统一：把标准库 log 接入统一 JSON 管道（级别由 OPSMESH_LOG_LEVEL 控制）。
	// 必须最先调用——早于任何日志输出。
	lgr := applog.Init("runbook-svc")
	cfg := config.Load()

	metrics.Init("runbook-svc")

	// 存储初始化：sql 模式任何失败都 fail-fast——声明了持久化却静默退回内存，
	// runbook 重启即丢（TD-68 同哲学）。
	var st store.RunbookStore = store.NewMemoryStore()
	if cfg.StoreType == "sql" {
		if cfg.DSN == "" {
			lgr.Fatalf("RUNBOOK_SVC_STORE_TYPE=sql 需要 RUNBOOK_SVC_DSN")
		}
		ms, err := store.NewMySQLStore(cfg.DSN)
		if err != nil {
			lgr.Fatalf("MySQL store 初始化失败，停止启动: %v", err)
		}
		st = ms
		lgr.Info(context.Background(), "MySQL store 已启用")
		defer func() { _ = ms.Close() }()
	}
	r := runner.NewRunner()
	svc := service.NewService(st, r)
	h := handler.NewHandler(svc)

	mux := buildMux(h, os.Getenv("RUNBOOK_SVC_JWT_SECRET"))

	httpServer := &http.Server{
		ReadHeaderTimeout: 15 * time.Second, // G112 Slowloris 防护
		Addr:              fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:           metrics.HTTPMiddleware(mux),
	}

	go func() {
		lgr.Info(context.Background(), "Starting runbook-svc HTTP server", "port", cfg.HTTPPort)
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

// buildMux 装配 runbook-svc 的 HTTP 路由，是 main 与回归测试共用的单一装配面。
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
	mux.Handle("/api/", tenant.RequireTenant(authSecret)(apiMux))
	return mux
}
