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
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/version"
	"github.com/Levango7/OpsMesh/pkg/compress"
	applog "github.com/Levango7/OpsMesh/pkg/log"
	"github.com/Levango7/OpsMesh/pkg/metrics"
	"github.com/Levango7/OpsMesh/pkg/ratelimit"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/pkg/trace"
	devicev1 "github.com/Levango7/OpsMesh/services/device-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/catalog"
	httpgw "github.com/Levango7/OpsMesh/services/device-svc/internal/http"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/server"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/store"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/taskclient"
	"github.com/Levango7/OpsMesh/services/device-svc/pkg/config"
)

func main() {
	// P1-6 结构化日志统一：把标准库 log 接入统一 JSON 管道（级别由 OPSMESH_LOG_LEVEL 控制）。
	// 必须最先调用——早于任何日志输出。
	lgr := applog.Init("device-svc")
	cfg := config.Load()

	// P0 安全门禁：租户签名密钥必须显式注入且达到最小强度，否则拒绝启动。
	if err := cfg.Validate(); err != nil {
		lgr.Fatalf("[device-svc] 配置校验失败，停止启动: %v", err)
	}

	metrics.Init("device-svc")

	shutdown, err := trace.InitTracer("device-svc", cfg.OTelEndpoint)
	if err != nil {
		lgr.Fatalf("Failed to initialize tracer: %v", err)
	}
	defer shutdown(context.Background())

	// Store 初始化：StoreType=sql 且 DSN 非空时接 MySQL（自动建表）；失败或未配置回退内存。
	// MemoryStore / MySQLStore 均实现 DeviceStore、AgentStore、CiStore、DiscoveryStore 四个接口。
	memStore := store.NewMemoryStore()
	var (
		ds   store.DeviceStore    = memStore
		as   store.AgentStore     = memStore
		cs   store.CiStore        = memStore
		disc store.DiscoveryStore = memStore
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
			// StoreType=sql 且 DSN 已显式配置 = 运维明确要求持久化存储。此时回退内存会让
			// 服务看起来正常（/health 仍 200）却在重启后丢光数据，属静默数据丢失陷阱；
			// 故直接阻断启动（对齐 controlplane --production 与 task-svc 的 fail-fast 策略）。
			lgr.Fatalf("MySQL store 初始化失败，停止启动: %v", err)
		} else {
			ds, as, cs, disc = ms, ms, ms, ms
			logx.Info(context.Background(), "MySQL store 已启用", "service", "device-svc", "store", "mysql")
			defer func() { _ = ms.Close() }()
		}
	}
	// D3 ProvisionStore：独立 MemoryStore + 配置密钥。设备四 store 可切 MySQL，
	// 但 install token 是 15min 一次性短时效凭证——进程内生命周期足够
	//（controlplane 同现状：重启后未消费 token 全部作废是安全特性而非缺陷），
	// 不随设备数据落库（MySQLStore 无 token 表，加表超出 D3 范围）。
	// 独立实例而非复用 memStore：避免 sql 模式下 memStore 只作 fallback 却被
	// token 写入的混淆。ProvisionSecret 空=issueTokenLocked 随机兜底（重启轮换）。
	provisionStore := store.NewMemoryStore()
	if cfg.ProvisionSecret != "" {
		provisionStore.SetSecret(cfg.ProvisionSecret)
	}

	tenantMgr := tenant.NewManager(nil, nil, map[tenant.ResourceType]int{
		tenant.ResourceDevices:  100,
		tenant.ResourceAgents:   50,
		tenant.ResourceTasks:    500,
		tenant.ResourceAlerts:   100,
		tenant.ResourceWebhooks: 10,
		tenant.ResourceAPIKeys:  5,
	})

	svc := service.NewService(ds, as, cs, disc, provisionStore, tenantMgr)
	// D3 自动纳管配置注入（默认关闭；需显式启用 + 配置 SSH 私钥才推送）。
	svc.SetAutoProvisionConfig(&service.AutoProvisionConfig{
		Enabled:           cfg.AutoProvision,
		FallbackAdvertise: fmt.Sprintf("http://127.0.0.1:%d", cfg.HTTPPort),
		SSHKey:            cfg.ProvisionSSHKey,
		SSHUser:           cfg.ProvisionSSHUser,
		SSHKP:             cfg.ProvisionSSHKP,
		SSHKnownHosts:     cfg.ProvisionSSHKnownHosts,
		AdvertiseAddr:     cfg.AdvertiseAddr,
		LoopInterval:      cfg.AutoProvisionInterval,
		LoopMaxBackoff:    cfg.AutoProvisionMaxBackoff,
		SegmentCIDR:       cfg.SegmentCIDR,
	})
	// D2 真实发现配置注入：白名单（空=不校验，生产必配）+ job 超时（默认 60s）。
	svc.SetDiscoverConfig(&service.DiscoverConfig{
		CIDRWhitelist: cfg.CIDRWhitelist,
		Timeout:       cfg.DiscoverTimeout,
	})

	// D3 自动纳管后台循环（TD-60 A-2：device-svc 真实发现/纳管链路）。
	// 仅当 AutoProvisionEnabled=true + LoopInterval>0 + SegmentCIDR 非空时启动。
	provisionCtx, provisionCancel := context.WithCancel(context.Background())
	go svc.AutoProvisionLoop(provisionCtx)
	defer provisionCancel() // 关闭时停止后台循环

	srv := server.NewServer(svc)

	grpcServer := grpc.NewServer(
		grpc.ChainUnaryInterceptor(
			tenant.GRPCInterceptor(),
			ratelimit.GRPCInterceptor(),
		),
	)
	devicev1.RegisterDeviceServiceServer(grpcServer, srv)
	devicev1.RegisterAgentServiceServer(grpcServer, srv)
	devicev1.RegisterCMDBServiceServer(grpcServer, srv)
	devicev1.RegisterDiscoveryServiceServer(grpcServer, srv)

	healthServer := health.NewServer()
	grpc_health_v1.RegisterHealthServer(grpcServer, healthServer)
	healthServer.SetServingStatus("opsmesh.device.v1.DeviceService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.device.v1.AgentService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.device.v1.CMDBService", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus("opsmesh.device.v1.DiscoveryService", grpc_health_v1.HealthCheckResponse_SERVING)

	grpcLis, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.GRPCPort))
	if err != nil {
		lgr.Fatalf("Failed to listen on gRPC port %d: %v", cfg.GRPCPort, err)
	}

	cat := catalog.NewCatalog()
	seedCatalog(cat)

	mux := http.NewServeMux()

	// P0 HTTP 网关：devices/agents/cmdb/discovery 的 REST 端点（直连 store 层）。
	// 鉴权走 tenant.RequireTenant（严格模式，见下方 RegisterRoutes 调用点）。
	advertiseAddr := cfg.AdvertiseAddr
	if advertiseAddr == "" {
		advertiseAddr = fmt.Sprintf("http://127.0.0.1:%d", cfg.HTTPPort)
	}
	httpGateway := httpgw.NewGateway(ds, as, cs, disc, provisionStore, advertiseAddr)
	httpGateway.SetAgentBinDir(cfg.AgentBinDir)
	// TD-60 device federation 下沉：联邦入站设备操作验签（peer HMAC，与 controlplane 同一 pkg/auth 协议）。
	// 未配置任何密钥时端点保持 fail-closed（403）；配置后只接受已验签 peer 请求。
	httpGateway.SetFederation(httpgw.FederationConfig{
		Secret:      cfg.FederationSecret,
		PeerSecrets: cfg.FederationPeerSecrets,
		MaxSkew:     time.Duration(cfg.FederationMaxSkewSeconds) * time.Second,
		NonceTTL:    time.Duration(cfg.FederationNonceTTLSeconds) * time.Second,
	})
	// TD-60 device 域下沉：netsec 端点的任务下发通道（gRPC → task-svc）。
	// TASK_SVC_GRPC_ADDR 为空或连接失败时降级为「未注入」——netsec 端点返回 503
	// （显式失败优先于假装成功），其余端点不受影响。
	if addr := os.Getenv("TASK_SVC_GRPC_ADDR"); addr != "" {
		if tc, err := taskclient.New(context.Background(), addr); err != nil {
			lgr.Warnf(context.Background(), "task-svc 客户端初始化失败（netsec 端点将 503）: %v", err)
		} else {
			httpGateway.SetTaskDispatcher(tc)
			lgr.Infof(context.Background(), "task-svc 客户端已接入（netsec 任务下发，target=%s）", addr)
		}
	}
	// 业务路由的租户校验（严格模式）：RegisterRoutes 内部对 devices/agents/cmdb/
	// discovery/provision-auto 逐个包 auth；bootstrap 三件（/install.sh、
	// /bin/opsmesh-agent、/api/v1/provision/register）刻意不走 auth——agent 自举时
	// 还没有租户身份，改由 provision token 完成租户归属。
	// infra 路由（/health、/ready、/version、/metrics）留在 mux 外层，不包租户，
	// 否则 kubelet 探针与 Prometheus 抓取会被 403。
	requireTenant := tenant.RequireTenant(cfg.JWTSecret)
	httpGateway.RegisterRoutes(mux, requireTenant)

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
			"service":   "device-svc",
			"version":   version.Version,
			"commit":    version.Commit,
			"date":      version.Date,
			"goVersion": runtime.Version(),
			"goos":      runtime.GOOS,
			"goarch":    runtime.GOARCH,
		})
	})
	mux.Handle("/metrics", metrics.GetHandler())
	// catalog 业务面：租户身份取自上下文，不再接受 ?tenantID= 查询参数。
	// 旧写法 `r.URL.Query().Get("tenantID")` 等于让调用方自报租户，与"身份由凭证决定"
	// 相冲突；包上 requireTenant 后，tenantID 只能是 JWT/网关头校验后的值。
	mux.Handle("/api/v1/catalog/topology", requireTenant(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID, err := tenant.TenantIDFromContext(r.Context())
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "tenant: missing tenant identity"})
			return
		}
		graph := cat.BuildTopology(tenantID)
		writeJSON(w, http.StatusOK, graph)
	})))
	mux.Handle("/api/v1/catalog/nodes/", requireTenant(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[len("/api/v1/catalog/nodes/"):]
		node, err := cat.GetNode(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, node)
	})))
	mux.Handle("/api/v1/catalog/relations/", requireTenant(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[len("/api/v1/catalog/relations/"):]
		rels, err := cat.GetRelations(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, rels)
	})))
	mux.Handle("/api/v1/catalog/impact/", requireTenant(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[len("/api/v1/catalog/impact/"):]
		impact, err := cat.GetImpactAnalysis(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, impact)
	})))

	// NOTE: /api/v1/devices/ catch-all 已由 gateway.RegisterRoutes 注册
	// （handleDeviceDetail 处理 {id}/heartbeat|status|provision|metrics + CRUD）。

	var handler http.Handler = mux
	handler = metrics.HTTPMiddleware(handler)
	handler = ratelimit.Middleware()(handler)
	handler = compress.Middleware()(handler)
	// 租户中间件不再整链包裹：业务路由已由 requireTenant 逐个包裹，infra 路由
	// （探针/指标）必须保持无租户可访问。此处保留位置说明，避免后来者又加回全局中间件。
	handler = trace.HTTPMiddleware("github.com/Levango7/OpsMesh/device-svc")(handler)

	httpServer := &http.Server{
		ReadHeaderTimeout: 15 * time.Second, // G112 Slowloris 防护
		Addr:              fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:           handler,
	}

	go func() {
		logx.Info(context.Background(), "Starting gRPC server", "service", "device-svc", "port", cfg.GRPCPort)
		if err := grpcServer.Serve(grpcLis); err != nil {
			lgr.Fatalf("gRPC server failed: %v", err)
		}
	}()

	// D3+ 自动纳管后台循环（与 controlplane autoProvisionLoop 同语义）。
	// 双闸默认关闭（Enabled=false 或 LoopInterval<=0 或 SegmentCIDR="" 时不启动）。
	// ctx 随进程退出取消，循环优雅退出。
	autoprovCtx, autoprovCancel := context.WithCancel(context.Background())
	go svc.AutoProvisionLoop(autoprovCtx)

	go func() {
		logx.Info(context.Background(), "Starting HTTP health server", "service", "device-svc", "port", cfg.HTTPPort)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			lgr.Fatalf("HTTP server failed: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	logx.Info(context.Background(), "Shutting down...", "service", "device-svc")

	autoprovCancel()

	healthServer.SetServingStatus("opsmesh.device.v1.DeviceService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.device.v1.AgentService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.device.v1.CMDBService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	healthServer.SetServingStatus("opsmesh.device.v1.DiscoveryService", grpc_health_v1.HealthCheckResponse_NOT_SERVING)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	grpcServer.GracefulStop()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logx.Error(shutdownCtx, "HTTP server shutdown error", err, "service", "device-svc")
	}

	logx.Info(context.Background(), "Server stopped", "service", "device-svc")
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func seedCatalog(c *catalog.Catalog) {
	c.AddNode(&catalog.CatalogNode{ID: "host-001", Name: "web-server-01", Type: "host", Status: "online", Metadata: map[string]string{"tenantID": "default"}})
	c.AddNode(&catalog.CatalogNode{ID: "svc-001", Name: "auth-service", Type: "service", Status: "running", Metadata: map[string]string{"tenantID": "default"}})
	c.AddNode(&catalog.CatalogNode{ID: "db-001", Name: "postgres-main", Type: "database", Status: "online", Metadata: map[string]string{"tenantID": "default"}})
	c.AddEdge(&catalog.CatalogEdge{From: "svc-001", To: "host-001", RelationType: "runs_on"})
	c.AddEdge(&catalog.CatalogEdge{From: "svc-001", To: "db-001", RelationType: "depends_on"})
}
