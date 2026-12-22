// license_quota_test.go — 商业授权设备容量闸在 agent 注册入口的执行测试。
//
// 背景：License.Devices（授权设备数上限）此前没有任何执行点，
// 合同条款不可执行（D-9=A 按设备数分档定价后这是硬缺口）。
// 执行点落在 agent 注册：注册会新增一台**已纳管**设备（Managed=true），
// 故是唯一需要占用授权名额的入口。
//
// 覆盖重点（按业务风险排序）：
//  1. 超限必须拒绝，且 gRPC 状态码可被 agent 侧精确识别（ResourceExhausted）；
//  2. 存量 agent 重注册**不得**被拦（拦了 = agent 重启即失联 = 事故）；
//  3. 未达上限必须放行（闸门不能误伤正常纳管）；
//  4. 未接线容量闸（社区版）行为不变。
package grpc

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/licensing"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// quotaServer 构造带设备容量闸的 agent 数据面服务端。
func quotaServer(t *testing.T, limit int, enforce bool) (*GrpcServerImpl, *store.MemoryStore) {
	t.Helper()
	st := store.NewMemoryStore()
	g := &GrpcServerImpl{
		Store:       st,
		RequireAuth: false,
		Cfg:         nil,
	}
	g.DeviceQuota = licensing.NewQuota(st, limit, enforce)
	return g, st
}

// TestRegister_DeviceQuotaExceeded_NewAgentRejected 是本组最关键的断言：
// 容量已满时，新的纳管必须被拒绝，且错误码可被 agent 侧区分处理。
func TestRegister_DeviceQuotaExceeded_NewAgentRejected(t *testing.T) {
	g, st := quotaServer(t, 1, true)
	// 预置一台已纳管设备（占用满额）。
	st.Register(context.Background(), &proto.AgentInfo{AgentID: "a-existing", TenantID: "t1", Segment: "seg"})

	_, err := g.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "a-new", TenantID: "t1", Segment: "seg"})
	if err == nil {
		t.Fatal("容量已满时新 agent 注册必须被拒绝")
	}
	if code := status.Code(err); code != codes.ResourceExhausted {
		t.Fatalf("错误码 = %v, want ResourceExhausted（agent 侧需据此区分容量问题与网络故障）", code)
	}
}

// TestRegister_DeviceQuotaExceeded_ReregisterAllowed 覆盖最容易出事故的边界：
// 存量 agent 重启重注册**不新增设备**，因此不得被容量闸拦下——
// 拦下即意味着"扩容到上限后所有 agent 重启即失联"。
func TestRegister_DeviceQuotaExceeded_ReregisterAllowed(t *testing.T) {
	g, st := quotaServer(t, 1, true)
	st.Register(context.Background(), &proto.AgentInfo{AgentID: "a-existing", TenantID: "t1", Segment: "seg"})

	if _, err := g.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "a-existing", TenantID: "t1", Segment: "seg"}); err != nil {
		t.Fatalf("存量 agent 重注册不得被容量闸拒绝：%v", err)
	}
}

// TestRegister_DeviceQuota_BelowLimitAllowed 确认闸门不误伤正常纳管。
func TestRegister_DeviceQuota_BelowLimitAllowed(t *testing.T) {
	g, st := quotaServer(t, 2, true)
	st.Register(context.Background(), &proto.AgentInfo{AgentID: "a-1", TenantID: "t1", Segment: "seg"})

	if _, err := g.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "a-2", TenantID: "t1", Segment: "seg"}); err != nil {
		t.Fatalf("未达上限时注册应放行：%v", err)
	}
}

// TestRegister_DeviceQuota_NotEnforcedAllowsOverLimit 覆盖降级开关：
// --license-enforce-devices=false 时只观测不拦截。
func TestRegister_DeviceQuota_NotEnforcedAllowsOverLimit(t *testing.T) {
	g, st := quotaServer(t, 1, false)
	st.Register(context.Background(), &proto.AgentInfo{AgentID: "a-existing", TenantID: "t1", Segment: "seg"})

	if _, err := g.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "a-new", TenantID: "t1", Segment: "seg"}); err != nil {
		t.Fatalf("enforce=false 时超限注册应放行：%v", err)
	}
}

// TestRegister_DeviceQuota_Unlimited 覆盖社区版/未写设备数的凭据。
func TestRegister_DeviceQuota_Unlimited(t *testing.T) {
	g, st := quotaServer(t, 0, true)
	st.Register(context.Background(), &proto.AgentInfo{AgentID: "a-existing", TenantID: "t1", Segment: "seg"})

	if _, err := g.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "a-new", TenantID: "t1", Segment: "seg"}); err != nil {
		t.Fatalf("不限容量时注册应放行：%v", err)
	}
}

// TestRegister_NoDeviceQuota_UnchangedBehavior 确认未接线容量闸时行为不变。
func TestRegister_NoDeviceQuota_UnchangedBehavior(t *testing.T) {
	g, st := newTestServer(t, false, false)
	st.Register(context.Background(), &proto.AgentInfo{AgentID: "a-existing", TenantID: "t1", Segment: "seg"})

	if _, err := g.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "a-new", TenantID: "t1", Segment: "seg"}); err != nil {
		t.Fatalf("未接线容量闸时注册应放行：%v", err)
	}
}

// =============================================================================
// 环境维度：灾备单独计，不与生产合并
// =============================================================================

// envServer 构造带环境标识与设备容量闸的 agent 数据面服务端。
func envServer(t *testing.T, environment string, limit int) (*GrpcServerImpl, *store.MemoryStore) {
	t.Helper()
	st := store.NewMemoryStore()
	g := &GrpcServerImpl{
		Store:       st,
		RequireAuth: false,
		Cfg:         &config.Config{Environment: environment},
	}
	g.DeviceQuota = licensing.NewQuotaForEnvironment(st, limit, true, environment)
	return g, st
}

// TestRegister_StampsEnvironment 设备必须被打上**控制面配置**的环境标识。
func TestRegister_StampsEnvironment(t *testing.T) {
	g, st := envServer(t, "dr", 10)
	if _, err := g.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "a1", TenantID: "t1", Segment: "seg"}); err != nil {
		t.Fatalf("注册应成功：%v", err)
	}
	devs := st.Snapshot(context.Background(), "t1")["seg"]
	if len(devs) != 1 {
		t.Fatalf("设备数 = %d, want 1", len(devs))
	}
	if devs[0].Environment != "dr" {
		t.Fatalf("设备环境 = %q, want \"dr\"", devs[0].Environment)
	}
}

// TestRegister_IgnoresAgentReportedEnvironment 覆盖防规避：
// agent 自报的环境必须被控制面覆盖——否则被纳管主机可以自称属于别的环境，
// 把自己的用量挪出本环境的额度。
func TestRegister_IgnoresAgentReportedEnvironment(t *testing.T) {
	g, st := envServer(t, "production", 10)
	if _, err := g.Register(tenantCtx("t1"), &proto.AgentInfo{
		AgentID: "a1", TenantID: "t1", Segment: "seg", Environment: "dr",
	}); err != nil {
		t.Fatalf("注册应成功：%v", err)
	}
	devs := st.Snapshot(context.Background(), "t1")["seg"]
	if len(devs) != 1 || devs[0].Environment != "production" {
		t.Fatalf("设备环境应被控制面覆盖为 production，got=%+v", devs)
	}
}

// TestRegister_DeviceQuota_PerEnvironmentIsolation 覆盖核心语义：
// 灾备侧已满额时，灾备侧新增被拒；生产侧额度独立，不受影响。
func TestRegister_DeviceQuota_PerEnvironmentIsolation(t *testing.T) {
	dr, drStore := envServer(t, "dr", 1)
	// 灾备侧预置一台已纳管设备（占满额度）。
	drStore.Register(context.Background(), &proto.AgentInfo{AgentID: "d-existing", TenantID: "t1", Segment: "seg", Environment: "dr"})

	if _, err := dr.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "d-new", TenantID: "t1", Segment: "seg"}); err == nil {
		t.Fatal("灾备环境已满额时新注册必须被拒绝")
	} else if code := status.Code(err); code != codes.ResourceExhausted {
		t.Fatalf("错误码 = %v, want ResourceExhausted", code)
	}

	// 生产侧：同一台设备不在生产额度里（共享同一 store，验证环境隔离生效）。
	prod, _ := envServer(t, "production", 1)
	prod.Store = drStore
	prod.DeviceQuota = licensing.NewQuotaForEnvironment(drStore, 1, true, "production")
	if _, err := prod.Register(tenantCtx("t1"), &proto.AgentInfo{AgentID: "p-new", TenantID: "t1", Segment: "seg"}); err != nil {
		t.Fatalf("灾备满额不得牵连生产额度：%v", err)
	}
}
