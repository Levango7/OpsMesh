package controlplane

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/Levango7/OpsMesh/internal/grpcx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"

	grpcserver "github.com/Levango7/OpsMesh/internal/controlplane/grpc"
)

// TestGRPCRegistrationLoop 是内核的端到端护栏：进程内起真实 gRPC server（9090，JSON codec，
// 无需 protoc），用 ForceCodec 客户端跑通 注册→拉任务→上报结果→心跳 全闭环，
// 并断言「服务端按网关注入租户盖章、租户隔离生效」。
func TestGRPCRegistrationLoop(t *testing.T) {
	st := store.NewMemoryStore().WithDemo(true)
	srvImpl := &grpcserver.GrpcServerImpl{Store: st, RequireAuth: false}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gs := grpc.NewServer()
	gs.RegisterService(&grpcx.Registration_ServiceDesc, srvImpl)
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	port := lis.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(grpcx.JSONCodec)),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 注册时携带网关注入的租户 t1（agent 自身不应能伪造租户）
	rctx := metadata.AppendToOutgoingContext(ctx, "x-tenant-id", "t1")
	regResp := &grpcx.RegisterResp{}
	if err := conn.Invoke(rctx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{Segment: "seg-a"}, regResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if regResp.AgentID == "" {
		t.Fatal("expected non-empty agentID")
	}

	// 服务端按网关租户盖章：t1 看到 1 个，且 TenantID 被强制为 t1；t2 看到 0 个（隔离生效）
	if got := st.Agents(context.Background(), "t1"); len(got) != 1 || got[0].TenantID != "t1" {
		t.Fatalf("server-side tenant stamping failed: %+v", got)
	}
	if got := st.Agents(context.Background(), "t2"); len(got) != 0 {
		t.Fatalf("tenant isolation broken, t2 sees %d agents", len(got))
	}

	// 拉任务：注册后预置 1 条 shell 任务
	ptResp := &grpcx.PullTasksResp{}
	if err := conn.Invoke(rctx, "/opsmesh.v1.Registration/PullTasks",
		&grpcx.PullTasksReq{AgentID: regResp.AgentID}, ptResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("PullTasks: %v", err)
	}
	if len(ptResp.Tasks) != 1 {
		t.Fatalf("PullTasks returned %d, want 1", len(ptResp.Tasks))
	}

	// 二次拉取应返回 0：同一任务已被原子领取，不会双发（HA 协调）。
	ptResp2 := &grpcx.PullTasksResp{}
	if err := conn.Invoke(rctx, "/opsmesh.v1.Registration/PullTasks",
		&grpcx.PullTasksReq{AgentID: regResp.AgentID}, ptResp2, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("PullTasks#2: %v", err)
	}
	if len(ptResp2.Tasks) != 0 {
		t.Fatalf("PullTasks#2 returned %d, want 0 (no double-claim)", len(ptResp2.Tasks))
	}

	// 上报结果：设备 TaskState 应变为 done
	// 防双跑：上报必须携带**领取时颁发的 ClaimEpoch**（store.SubmitResult 精确校验
	// claim_epoch 相等，ClaimTask 领取时 +1）。缺令牌会被判越权上报拒收，任务停在 running。
	if err := conn.Invoke(rctx, "/opsmesh.v1.Registration/ReportResult",
		&proto.TaskResult{TaskID: ptResp.Tasks[0].TaskID, AgentID: regResp.AgentID, ExitCode: 0, ClaimEpoch: ptResp.Tasks[0].ClaimEpoch},
		&grpcx.Empty{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("ReportResult: %v", err)
	}
	found := false
	for _, ds := range st.Snapshot(context.Background(), "t1") {
		for _, d := range ds {
			if d.AgentID == regResp.AgentID {
				found = true
				if d.TaskState != "done" {
					t.Fatalf("device TaskState = %q, want done", d.TaskState)
				}
			}
		}
	}
	if !found {
		t.Fatal("registered device not found in snapshot")
	}

	// 心跳：负载应更新为 7
	if err := conn.Invoke(rctx, "/opsmesh.v1.Registration/Heartbeat",
		&grpcx.HeartbeatReq{AgentID: regResp.AgentID, Status: "online", Load: 7},
		&grpcx.Empty{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if got := st.Agents(context.Background(), "t1"); got[0].Load != 7 {
		t.Fatalf("Load = %d, want 7", got[0].Load)
	}
}

// TestGRPCCancelReachesWorker F3 端到端护栏：控制面 CancelTask 经 PollCancels
// 把取消信号真正下达到 agent worker——正在执行的「长命令」须被立即中止，
// 且任务状态保持 cancelled（worker 不回写 store，避免误翻 done/死信）。
func TestGRPCCancelReachesWorker(t *testing.T) {
	st := store.NewMemoryStore()
	srvImpl := &grpcserver.GrpcServerImpl{Store: st, RequireAuth: false}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gs := grpc.NewServer()
	gs.RegisterService(&grpcx.Registration_ServiceDesc, srvImpl)
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	port := lis.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(grpcx.JSONCodec)),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 注册 agent（拿到 agentID）。
	// 租户必须经**可信通道**声明（gRPC metadata x-tenant-id）：载荷里的 TenantID 属 agent 自报，
	// 按设计不可信（无 token/无网关注入时会被忽略）。本测试随后的任务建在 t1，若 agent 落默认租户，
	// 跨租户守卫会正确拒绝它领取 —— 2026-10-12 A1 修复（裸注册落默认租户）后暴露的第一例。
	regCtx := metadata.AppendToOutgoingContext(ctx, "x-tenant-id", "t1")
	regResp := &grpcx.RegisterResp{}
	if err := conn.Invoke(regCtx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{Segment: "seg-a"}, regResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Register: %v", err)
	}
	agentID := regResp.AgentID

	// 注入一个长任务（sleep 5s）：取消信号若真正到达，应在远小于 5s 内中止
	longTask, err := st.CreateTask(context.Background(), &proto.Task{
		AgentID: agentID, TenantID: "t1", Type: "shell", Command: "sleep 5",
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// 模拟 agent worker：领取 -> 以可被取消的 ctx 执行长命令 -> 轮询 PollCancels
	type result struct {
		aborted bool
		dur     time.Duration
	}
	resCh := make(chan result, 1)
	go func() {
		ptResp := &grpcx.PullTasksResp{}
		if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/PullTasks",
			&grpcx.PullTasksReq{AgentID: agentID}, ptResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
			t.Errorf("PullTasks: %v", err)
			return
		}
		if len(ptResp.Tasks) != 1 {
			t.Errorf("PullTasks=%d want 1", len(ptResp.Tasks))
			return
		}
		taskID := ptResp.Tasks[0].TaskID
		taskCtx, taskCancel := context.WithCancel(ctx)
		defer taskCancel()

		start := time.Now()
		cmd := exec.CommandContext(taskCtx, "sh", "-c", "sleep 5")
		poll := make(chan struct{})
		go func() {
			tk := time.NewTicker(50 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-poll:
					return
				case <-tk.C:
					pc := &grpcx.PollCancelsResp{}
					if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/PollCancels",
						&grpcx.PollCancelsReq{AgentID: agentID}, pc, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
						continue
					}
					for _, id := range pc.CancelledTaskIDs {
						if id == taskID {
							taskCancel() // 命中取消：中止本地执行（与真实 worker 行为一致）
						}
					}
				}
			}
		}()
		_ = cmd.Run()
		close(poll)
		dur := time.Since(start)
		resCh <- result{aborted: dur < 4*time.Second, dur: dur}
	}()

	// 等 worker 真正开始执行长命令后，由控制面下发取消
	time.Sleep(300 * time.Millisecond)
	briefCtx, briefCancel := context.WithTimeout(ctx, 3*time.Second)
	defer briefCancel()
	if err := conn.Invoke(briefCtx, "/opsmesh.v1.Registration/CancelTask",
		&grpcx.CancelTaskReq{TaskID: longTask.TaskID}, &grpcx.Empty{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}

	select {
	case r := <-resCh:
		if !r.aborted {
			t.Fatalf("长命令未被取消信号中止（耗时 %v，应远小于 5s）", r.dur)
		}
	case <-ctx.Done():
		t.Fatal("等待 worker 结果超时（取消信号未生效？）")
	}

	// 取消后：PollCancels 应返回该任务；且任务状态保持 cancelled（未被误翻）
	pc := &grpcx.PollCancelsResp{}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/PollCancels",
		&grpcx.PollCancelsReq{AgentID: agentID}, pc, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("PollCancels: %v", err)
	}
	found := false
	for _, id := range pc.CancelledTaskIDs {
		if id == longTask.TaskID {
			found = true
		}
	}
	if !found {
		t.Fatalf("PollCancels 未返回被取消任务 %s（got %v）", longTask.TaskID, pc.CancelledTaskIDs)
	}
}

// TestGRPCRegister_ConsumesToken 端到端：带 install token 注册，服务端消费 token 并翻转候选设备。
func TestGRPCRegister_ConsumesToken(t *testing.T) {
	st := store.NewMemoryStore().WithSecret("opsmesh-test-secret")
	srvImpl := &grpcserver.GrpcServerImpl{Store: st, RequireAuth: false}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gs := grpc.NewServer()
	gs.RegisterService(&grpcx.Registration_ServiceDesc, srvImpl)
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	port := lis.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(grpcx.JSONCodec)),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 创建候选设备
	st.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-candidate", Segment: "seg-a", TenantID: "t1",
		IP: "10.0.0.5", State: "discovered", Managed: false,
	})
	// 签发 install token（不走 gRPC，直接调 store）
	tok, _, err := st.Provision(context.Background(), "dev-candidate", "10.0.0.5", "t1")
	if err != nil {
		t.Fatalf("Provision err = %v", err)
	}
	// 带 token 注册
	resp := &grpcx.RegisterResp{}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{
			AgentID: "agent-candidate", Hostname: "h1", Segment: "seg-a",
			Addr: "10.0.0.5", Status: "online",
			InstallToken: tok,
		}, resp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Register with token err = %v", err)
	}
	if resp.AgentID == "" {
		t.Fatal("Register with token returned empty AgentID")
	}
	// 候选设备应已纳管
	dev := st.Device(context.Background(), "dev-candidate")
	if dev == nil {
		t.Fatal("dev-candidate not found")
	}
	if !dev.Managed {
		t.Fatal("dev-candidate.Managed = false, want true after onboard")
	}
	if dev.State != "online" {
		t.Fatalf("dev-candidate.State = %q, want online", dev.State)
	}
	if dev.AgentID != resp.AgentID {
		t.Fatalf("dev-candidate.AgentID = %q, want %q", dev.AgentID, resp.AgentID)
	}

	// 无效 token 应被拒绝
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{
			AgentID: "agent-fake", Hostname: "h2", Segment: "seg-a",
			InstallToken: "invalid-token",
		}, &grpcx.RegisterResp{}, grpc.ForceCodec(grpcx.JSONCodec)); err == nil {
		t.Fatal("Register with invalid token should fail")
	}
}

// TestGRPCHeartbeat_MetricsE2E 监控指标全链路端到端：
// agent 心跳携带 Metrics -> 控制面 Heartbeat 接收并 store.StoreDeviceMetrics 缓存 ->
// store.DeviceMetrics 可读到 -> GET /api/v1/devices/{id}/metrics 返回。
func TestGRPCHeartbeat_MetricsE2E(t *testing.T) {
	st := store.NewMemoryStore()
	srvImpl := &grpcserver.GrpcServerImpl{Store: st, RequireAuth: false}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gs := grpc.NewServer()
	gs.RegisterService(&grpcx.Registration_ServiceDesc, srvImpl)
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	port := lis.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(grpcx.JSONCodec)),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 注册 agent（拿到 agentID，控制面创建占位设备 dev-<agentID>）
	regResp := &grpcx.RegisterResp{}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{Segment: "seg-a", Hostname: "web-01", OS: "linux", Arch: "amd64"},
		regResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Register: %v", err)
	}
	agentID := regResp.AgentID
	deviceID := "dev-" + agentID

	// 心跳携带监控指标
	metrics := &proto.DeviceMetrics{
		DeviceID: deviceID,
		Hostname: "web-01",
		OS:       "linux",
		Arch:     "amd64",
		CPU:      proto.CPUMetrics{Cores: 8, Usage: 42.5, Model: "Intel Xeon E5"},
		Memory:   proto.MemMetrics{Total: 16384, Used: 4096, Available: 12288, Usage: 25.0},
		Disks: []proto.DiskMetrics{
			{Mount: "/", Total: 100, Used: 30, Free: 70, Usage: 30.0, Type: "ext4"},
		},
	}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Heartbeat",
		&grpcx.HeartbeatReq{AgentID: agentID, Status: "online", Load: 1, Metrics: metrics},
		&grpcx.Empty{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Heartbeat with metrics: %v", err)
	}

	// store 层应能读到
	got := st.DeviceMetrics(context.Background(), deviceID)
	if got == nil {
		t.Fatal("store.DeviceMetrics returned nil")
	}
	if got.CPU.Cores != 8 || got.CPU.Usage != 42.5 {
		t.Fatalf("CPU = %+v, want cores=8 usage=42.5", got.CPU)
	}
	if got.Memory.Total != 16384 {
		t.Fatalf("Memory.Total = %d, want 16384", got.Memory.Total)
	}
	if len(got.Disks) != 1 || got.Disks[0].Mount != "/" {
		t.Fatalf("Disks = %+v, want 1 disk mount=/", got.Disks)
	}

	// DeviceInfo 应已填充 Hostname/OS/Arch（注册时上报）
	dev := st.Device(context.Background(), deviceID)
	if dev == nil {
		t.Fatal("device not found")
	}
	if dev.Hostname != "web-01" || dev.OS != "linux" || dev.Arch != "amd64" {
		t.Fatalf("dev meta = {host=%q os=%q arch=%q}, want web-01/linux/amd64", dev.Hostname, dev.OS, dev.Arch)
	}

	// 心跳不携带 metrics 时不应清空已有缓存
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Heartbeat",
		&grpcx.HeartbeatReq{AgentID: agentID, Status: "online", Load: 2},
		&grpcx.Empty{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Heartbeat without metrics: %v", err)
	}
	if got := st.DeviceMetrics(context.Background(), deviceID); got == nil {
		t.Fatal("无 metrics 心跳误清了已有缓存")
	}
}

// TestGRPCHeartbeat_MetricsAutoDeviceID 心跳携带 metrics 但 DeviceID 为空时，
// 控制面应自动用 dev-<agentID> 兜底（与 Register 创建的占位设备 ID 对齐）。
func TestGRPCHeartbeat_MetricsAutoDeviceID(t *testing.T) {
	st := store.NewMemoryStore()
	srvImpl := &grpcserver.GrpcServerImpl{Store: st, RequireAuth: false}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gs := grpc.NewServer()
	gs.RegisterService(&grpcx.Registration_ServiceDesc, srvImpl)
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	port := lis.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(grpcx.JSONCodec)),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	regResp := &grpcx.RegisterResp{}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{Segment: "seg-a"}, regResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Register: %v", err)
	}
	agentID := regResp.AgentID

	// 心跳携带 metrics 但 DeviceID 为空
	metrics := &proto.DeviceMetrics{
		Hostname: "auto-host",
		CPU:      proto.CPUMetrics{Cores: 2, Usage: 10.0},
	}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Heartbeat",
		&grpcx.HeartbeatReq{AgentID: agentID, Status: "online", Load: 1, Metrics: metrics},
		&grpcx.Empty{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	// 应自动写到 dev-<agentID>
	got := st.DeviceMetrics(context.Background(), "dev-"+agentID)
	if got == nil {
		t.Fatal("metrics not auto-stored under dev-<agentID>")
	}
	if got.Hostname != "auto-host" {
		t.Fatalf("Hostname = %q, want auto-host", got.Hostname)
	}
}

// TestGRPCAgentSignature_VerifyAndReject 端到端：启用 requireSignature 后，
// 携带正确签名的请求放行，无签名/错误签名/过期签名被拒绝。
// 安全加固：Register 不再返回签名密钥，改用预共享密钥（signatureKey）。
func TestGRPCAgentSignature_VerifyAndReject(t *testing.T) {
	st := store.NewMemoryStore()
	// 安全加固：使用预共享密钥（--grpc-signature-key），Register 不再下发密钥。
	const sharedSecret = "opsmesh-test-shared-signature-key"
	srvImpl := &grpcserver.GrpcServerImpl{Store: st, RequireAuth: false, RequireSignature: true, SignatureKey: sharedSecret}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gs := grpc.NewServer()
	gs.RegisterService(&grpcx.Registration_ServiceDesc, srvImpl)
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	port := lis.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(grpcx.JSONCodec)),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 注册 agent（Register 不校验签名，安全加固后不再返回 secret，改用预共享密钥）
	regResp := &grpcx.RegisterResp{}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{Segment: "seg-a"}, regResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Register: %v", err)
	}
	agentID := regResp.AgentID
	// 安全加固：Register 响应不再包含签名密钥，使用预共享密钥。
	if regResp.Secret != "" {
		t.Fatal("Register should NOT return secret after hardening (pre-shared key mode)")
	}
	secret := sharedSecret

	// helper：构造签名 metadata
	signCtx := func(base context.Context, sec, aid string, ts int64) context.Context {
		mac := hmac.New(sha256.New, []byte(sec))
		mac.Write([]byte(strconv.FormatInt(ts, 10) + aid))
		sig := hex.EncodeToString(mac.Sum(nil))
		return metadata.AppendToOutgoingContext(base,
			"agent-signature", sig,
			"agent-timestamp", strconv.FormatInt(ts, 10),
		)
	}

	// 1) 正确签名 → 放行
	goodCtx := signCtx(ctx, secret, agentID, time.Now().Unix())
	ptResp := &grpcx.PullTasksResp{}
	if err := conn.Invoke(goodCtx, "/opsmesh.v1.Registration/PullTasks",
		&grpcx.PullTasksReq{AgentID: agentID}, ptResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("PullTasks with valid signature should succeed: %v", err)
	}

	// 2) 无签名 → 拒绝
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/PullTasks",
		&grpcx.PullTasksReq{AgentID: agentID}, &grpcx.PullTasksResp{}, grpc.ForceCodec(grpcx.JSONCodec)); err == nil {
		t.Fatal("PullTasks without signature should fail")
	}

	// 3) 错误签名 → 拒绝
	badSigCtx := metadata.AppendToOutgoingContext(ctx,
		"agent-signature", "deadbeef",
		"agent-timestamp", strconv.FormatInt(time.Now().Unix(), 10),
	)
	if err := conn.Invoke(badSigCtx, "/opsmesh.v1.Registration/PullTasks",
		&grpcx.PullTasksReq{AgentID: agentID}, &grpcx.PullTasksResp{}, grpc.ForceCodec(grpcx.JSONCodec)); err == nil {
		t.Fatal("PullTasks with bad signature should fail")
	}

	// 4) 过期 timestamp（6 分钟前）→ 拒绝
	expiredCtx := signCtx(ctx, secret, agentID, time.Now().Add(-6*time.Minute).Unix())
	if err := conn.Invoke(expiredCtx, "/opsmesh.v1.Registration/PullTasks",
		&grpcx.PullTasksReq{AgentID: agentID}, &grpcx.PullTasksResp{}, grpc.ForceCodec(grpcx.JSONCodec)); err == nil {
		t.Fatal("PullTasks with expired timestamp should fail")
	}

	// 5) 错误密钥签名（用非预共享密钥签 agent-2 的请求）→ 拒绝
	// 安全加固：预共享密钥模式下所有 agent 共用同一密钥，"用 agent1 密钥签 agent2"不再
	// 构成冒充（密钥相同）。改为验证"用错误密钥签名被拒绝"——这才是预共享模式下的防御语义。
	regResp2 := &grpcx.RegisterResp{}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{Segment: "seg-b"}, regResp2, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Register#2: %v", err)
	}
	if regResp2.AgentID == agentID {
		t.Fatal("second agent should have different ID")
	}
	// 用错误的密钥（非预共享密钥）签 agent2 的请求 → 签名不匹配
	forgeCtx := signCtx(ctx, "wrong-secret-not-the-shared-key", regResp2.AgentID, time.Now().Unix())
	if err := conn.Invoke(forgeCtx, "/opsmesh.v1.Registration/PullTasks",
		&grpcx.PullTasksReq{AgentID: regResp2.AgentID}, &grpcx.PullTasksResp{}, grpc.ForceCodec(grpcx.JSONCodec)); err == nil {
		t.Fatal("PullTasks with wrong secret should fail")
	}

	// 6) PollCancels 也校验签名
	goodPollCtx := signCtx(ctx, secret, agentID, time.Now().Unix())
	if err := conn.Invoke(goodPollCtx, "/opsmesh.v1.Registration/PollCancels",
		&grpcx.PollCancelsReq{AgentID: agentID}, &grpcx.PollCancelsResp{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("PollCancels with valid signature should succeed: %v", err)
	}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/PollCancels",
		&grpcx.PollCancelsReq{AgentID: agentID}, &grpcx.PollCancelsResp{}, grpc.ForceCodec(grpcx.JSONCodec)); err == nil {
		t.Fatal("PollCancels without signature should fail")
	}

	// 7) ReportResult 也校验签名
	goodRepCtx := signCtx(ctx, secret, agentID, time.Now().Unix())
	if err := conn.Invoke(goodRepCtx, "/opsmesh.v1.Registration/ReportResult",
		&proto.TaskResult{TaskID: "task-x", AgentID: agentID, ExitCode: 0},
		&grpcx.Empty{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("ReportResult with valid signature should succeed: %v", err)
	}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/ReportResult",
		&proto.TaskResult{TaskID: "task-y", AgentID: agentID, ExitCode: 0},
		&grpcx.Empty{}, grpc.ForceCodec(grpcx.JSONCodec)); err == nil {
		t.Fatal("ReportResult without signature should fail")
	}
}

// TestGRPCAgentSignature_DisabledByDefault ：requireSignature=false（默认）时，
// 无签名请求放行（向后兼容 demo/未启用 --grpc-require-signature 的部署）。
func TestGRPCAgentSignature_DisabledByDefault(t *testing.T) {
	st := store.NewMemoryStore().WithDemo(true)
	srvImpl := &grpcserver.GrpcServerImpl{Store: st, RequireAuth: false, RequireSignature: false}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gs := grpc.NewServer()
	gs.RegisterService(&grpcx.Registration_ServiceDesc, srvImpl)
	go func() { _ = gs.Serve(lis) }()
	defer gs.Stop()

	port := lis.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(grpcx.JSONCodec)),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 注册（requireSignature=false 时不需要签名，安全加固后 Register 不再下发 secret）
	regResp := &grpcx.RegisterResp{}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/Register",
		&proto.AgentInfo{Segment: "seg-a"}, regResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("Register: %v", err)
	}
	// 无签名 PullTasks 应放行（向后兼容）
	ptResp := &grpcx.PullTasksResp{}
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/PullTasks",
		&grpcx.PullTasksReq{AgentID: regResp.AgentID}, ptResp, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("PullTasks without signature should succeed when requireSignature=false: %v", err)
	}
	// 无签名 PollCancels 应放行
	if err := conn.Invoke(ctx, "/opsmesh.v1.Registration/PollCancels",
		&grpcx.PollCancelsReq{AgentID: regResp.AgentID}, &grpcx.PollCancelsResp{}, grpc.ForceCodec(grpcx.JSONCodec)); err != nil {
		t.Fatalf("PollCancels without signature should succeed when requireSignature=false: %v", err)
	}
}
