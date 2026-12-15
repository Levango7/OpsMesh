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
	"strconv"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/version"
	applog "github.com/Levango7/OpsMesh/pkg/log"
	"github.com/Levango7/OpsMesh/pkg/metrics"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/pkg/trace"
	configv1 "github.com/Levango7/OpsMesh/services/config-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/config-svc/internal/drift"
	"github.com/Levango7/OpsMesh/services/config-svc/internal/rotation"
	"github.com/Levango7/OpsMesh/services/config-svc/internal/server"
	"github.com/Levango7/OpsMesh/services/config-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/config-svc/internal/store"
	"github.com/Levango7/OpsMesh/services/config-svc/pkg/config"
)

func main() {
	// P1-6 结构化日志统一：把标准库 log 接入统一 JSON 管道（级别由 OPSMESH_LOG_LEVEL 控制）。
	// 必须最先调用——早于任何日志输出。
	lgr := applog.Init("config-svc")
	cfg := config.Load()

	// P0 安全门禁：密文加密密钥必须显式注入且达到最小强度，否则拒绝启动。
	if err := cfg.Validate(); err != nil {
		lgr.Fatalf("[config-svc] 配置校验失败，停止启动: %v", err)
	}

	metrics.Init("config-svc")

	shutdown, err := trace.InitTracer("config-svc", cfg.OTelEndpoint)
	if err != nil {
		lgr.Fatalf("Failed to initialize tracer: %v", err)
	}
	defer shutdown(context.Background())

	// Store 初始化：StoreType=sql 且 DSN 非空时接 MySQL（自动建表）；失败或未配置回退内存。
	// 两种后端使用同一 cfg.EncryptionKey/MaxHistorySize——secret 加密行为跨后端一致，
	// 杜绝 MySQL 模式退化为固定默认 key（安全修复，原实现硬编码 deriveKey("default-key")）。
	var st store.Store = store.NewMemoryStore(cfg.EncryptionKey, cfg.MaxHistorySize)
	if cfg.StoreType == "sql" {
		// 显式要求 sql 却没配 DSN ⇒ 拒绝启动。
		// 修前的条件是 `StoreType == "sql" && DSN != ""`，于是 STORE_TYPE=sql 而 DSN 漏配时
		// 服务会**静默跑在内存上**：/health 照样 200、指标照常上报，重启即丢全部数据
		// ——这正是本仓反复修过的"假装持久化"形态（对齐 task-svc 与 controlplane 的
		// fail-fast 策略；与"初始化失败不回退内存"是同一条原则的两半）。
		if cfg.DSN == "" {
			lgr.Fatalf("STORE_TYPE=sql 但未配置 DSN：拒绝启动（静默退回内存等于假装持久化）")
		}
		if ms, err := store.NewMySQLStore(cfg.DSN, cfg.EncryptionKey, cfg.MaxHistorySize); err != nil {
			// StoreType=sql 且 DSN 已显式配置 = 运维明确要求持久化存储。此时回退内存会让
			// 服务看起来正常（/health 仍 200）却在重启后丢光数据，属静默数据丢失陷阱；
			// 故直接阻断启动（对齐 controlplane --production 与 task-svc 的 fail-fast 策略）。
			lgr.Fatalf("MySQL store 初始化失败，停止启动: %v", err)
		} else {
			st = ms
			logx.Info(context.Background(), "MySQL store 已启用", "service", "config-svc", "store", "mysql")
		}
	}
	svc := service.NewService(st)
	srv := server.NewServer(svc)
	det := drift.NewDetector(st)
	rot := rotation.NewManager(st)

	grpcServer := grpc.NewServer()
	configv1.RegisterConfigServiceServer(grpcServer, srv)
	configv1.RegisterSecretServiceServer(grpcServer, srv)
	configv1.RegisterNotifyChannelServiceServer(grpcServer, srv)
	configv1.RegisterTemplateServiceServer(grpcServer, srv)

	healthServer := health.NewServer()
	grpc_health_v1.RegisterHealthServer(grpcServer, healthServer)
	healthServer.SetServingStatus("opsmesh.config.v1.ConfigService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.config.v1.SecretService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.config.v1.NotifyChannelService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.config.v1.TemplateService", grpc_health_v1.HealthCheckResponse_SERVING)

	grpcLis, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.GRPCPort))
	if err != nil {
		lgr.Fatalf("Failed to listen on gRPC port %d: %v", cfg.GRPCPort, err)
	}

	mux := http.NewServeMux()
	apiMux := http.NewServeMux()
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
		writeJSON(w, http.StatusOK, map[string]string{
			"service":   "config-svc",
			"version":   version.Version,
			"commit":    version.Commit,
			"date":      version.Date,
			"goVersion": runtime.Version(),
			"goos":      runtime.GOOS,
			"goarch":    runtime.GOARCH,
		})
	})
	mux.Handle("/metrics", metrics.GetHandler())

	authSecret := os.Getenv("CONFIG_SVC_JWT_SECRET")
	mux.Handle("/api/", tenant.RequireTenant(authSecret)(apiMux))

	registerDriftHandlers(apiMux, det)
	registerRotationHandlers(apiMux, rot)

	var handler http.Handler = mux
	handler = metrics.HTTPMiddleware(handler)
	handler = trace.HTTPMiddleware("github.com/Levango7/OpsMesh/config-svc")(handler)

	httpServer := &http.Server{
		ReadHeaderTimeout: 15 * time.Second, // G112 Slowloris 防护
		Addr:              fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:           handler,
	}

	go func() {
		logx.Info(context.Background(), "Starting gRPC server", "service", "config-svc", "port", cfg.GRPCPort)
		if err := grpcServer.Serve(grpcLis); err != nil {
			lgr.Fatalf("gRPC server failed: %v", err)
		}
	}()

	go func() {
		logx.Info(context.Background(), "Starting HTTP health server", "service", "config-svc", "port", cfg.HTTPPort)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			lgr.Fatalf("HTTP server failed: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	logx.Info(context.Background(), "Shutting down...", "service", "config-svc")

	healthServer.SetServingStatus("opsmesh.config.v1.ConfigService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.config.v1.SecretService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.config.v1.NotifyChannelService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.config.v1.TemplateService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	grpcServer.GracefulStop()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logx.Error(shutdownCtx, "HTTP server shutdown error", err, "service", "config-svc")
	}

	logx.Info(context.Background(), "Server stopped", "service", "config-svc")
}

func registerDriftHandlers(apiMux *http.ServeMux, det *drift.Detector) {
	apiMux.HandleFunc("/api/v1/drift/rules", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			var req struct {
				ConfigKey     string `json:"configKey"`
				ExpectedValue string `json:"expectedValue"`
				Comparison    string `json:"comparison"`
				TenantID      string `json:"tenantId"`
				Description   string `json:"description"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
				return
			}
			if req.ConfigKey == "" || req.TenantID == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "configKey and tenantId are required"})
				return
			}
			compType := drift.ComparisonType(req.Comparison)
			if compType == "" {
				compType = drift.ComparisonExact
			}
			rule := det.RegisterRule(req.ConfigKey, req.ExpectedValue, compType, req.TenantID, req.Description)
			writeJSON(w, http.StatusCreated, rule)

		case http.MethodGet:
			rules := det.ListRules()
			writeJSON(w, http.StatusOK, rules)

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	apiMux.HandleFunc("/api/v1/drift/rules/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/drift/rules/")
		if id == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "rule ID is required"})
			return
		}
		if !det.UnregisterRule(id) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "rule not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	})

	apiMux.HandleFunc("/api/v1/drift/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		results, err := det.ScanAll()
		if err != nil {
			writeInternalError(w, r, "registerDriftHandlers", err)
			return
		}
		writeJSON(w, http.StatusOK, results)
	})

	apiMux.HandleFunc("/api/v1/drift/history", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		history := det.GetDriftHistory()
		writeJSON(w, http.StatusOK, history)
	})

	apiMux.HandleFunc("/api/v1/drift/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		status := det.GetStatus()
		writeJSON(w, http.StatusOK, status)
	})
}

func registerRotationHandlers(apiMux *http.ServeMux, rot *rotation.Manager) {
	apiMux.HandleFunc("/api/v1/rotation/policies", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			var req struct {
				TenantID  string `json:"tenantId"`
				SecretKey string `json:"secretKey"`
				Interval  string `json:"interval"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
				return
			}
			if req.TenantID == "" || req.SecretKey == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tenantId and secretKey are required"})
				return
			}
			interval := 24 * time.Hour
			if req.Interval != "" {
				d, err := time.ParseDuration(req.Interval)
				if err != nil {
					if hours, err2 := strconv.Atoi(req.Interval); err2 == nil {
						d = time.Duration(hours) * time.Hour
					} else {
						writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid interval format"})
						return
					}
				}
				interval = d
			}
			policy, err := rot.RegisterPolicy(req.TenantID, req.SecretKey, interval)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusCreated, policy)

		case http.MethodGet:
			policies := rot.ListPolicies()
			writeJSON(w, http.StatusOK, policies)

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	apiMux.HandleFunc("/api/v1/rotation/policies/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/rotation/policies/")
		if id == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "policy ID is required"})
			return
		}
		if !rot.UnregisterPolicy(id) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "policy not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	})

	apiMux.HandleFunc("/api/v1/rotation/rotate/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/rotation/rotate/")
		if id == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "policy ID is required"})
			return
		}
		result, err := rot.RotateSecret(id)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, result)
	})

	apiMux.HandleFunc("/api/v1/rotation/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		status := rot.GetStatus()
		writeJSON(w, http.StatusOK, status)
	})

	apiMux.HandleFunc("/api/v1/rotation/due", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		secrets := rot.ListSecretsDueForRotation()
		writeJSON(w, http.StatusOK, secrets)
	})
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// writeInternalError 500 统一出口：原始 err 只写服务端日志（保留排障能力），
// 客户端仅收到固定脱敏文案，防内部实现细节随错误体泄露。
func writeInternalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	logx.Error(r.Context(), "internal error: "+op, err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
}
