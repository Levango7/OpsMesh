package controlplane

// license_quota_test.go 商业授权设备容量闸的控制面侧测试。
//
// 覆盖 internal/licensing 的**接线**语义（计数口径与闸门规则的单测在
// internal/licensing/quota_test.go）：
//  1. 限额取自授权凭据（License.Devices），未授权凭据 ⇒ 不限；
//  2. 强制开关取自配置（--license-enforce-devices）；
//  3. 快照回显的用量与实际纳管设备数一致；
//  4. 存量设备不被破坏（闸门只拦新增）。

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// TestNewDeviceQuota_LimitFromLicense 限额必须来自授权凭据载荷，
// 而不是来自配置或硬编码——凭据是商务承诺的载体。
func TestNewDeviceQuota_LimitFromLicense(t *testing.T) {
	s := newTestServer()
	s.lic = mustEnterprise(t) // devices=50
	q := newDeviceQuota(&config.Config{LicenseEnforceDevices: true}, s.lic, s.store)
	if got := q.Limit(); got != 50 {
		t.Fatalf("限额 = %d, want 50（应取自授权凭据）", got)
	}
}

// TestNewDeviceQuota_CommunityUnlimited 未授权（社区版）不得有任何容量限制。
func TestNewDeviceQuota_CommunityUnlimited(t *testing.T) {
	s := newTestServer()
	s.lic = communityState()
	q := newDeviceQuota(&config.Config{LicenseEnforceDevices: true}, s.lic, s.store)
	if got := q.Limit(); got != 0 {
		t.Fatalf("社区版限额 = %d, want 0（不限）", got)
	}
	if err := q.Admit(); err != nil {
		t.Fatalf("社区版不应被容量闸拦下：%v", err)
	}
}

// enterpriseStateWithDevices 构造带指定设备上限的"已授权"状态。
// 用真实的 SignLicense/VerifyLicense 走生产路径，不手工拼 state。
func enterpriseStateWithDevices(t *testing.T, devices int) *licenseState {
	t.Helper()
	return enterpriseStateWithQuotas(t, devices, nil)
}

// enterpriseStateWithQuotas 构造带通用额度与按环境额度的"已授权"状态。
func enterpriseStateWithQuotas(t *testing.T, devices int, byEnv map[string]int) *licenseState {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("生成密钥对失败: %v", err)
	}
	tok, err := config.SignLicense(config.License{
		Edition:              config.LicenseEditionEnterprise,
		Customer:             "acme-corp",
		Devices:              devices,
		DevicesByEnvironment: byEnv,
		Expires:              time.Now().AddDate(1, 0, 0),
		IssuedAt:             time.Now(),
	}, priv)
	if err != nil {
		t.Fatalf("签发凭据失败: %v", err)
	}
	st := initLicenseState(&config.Config{
		LicenseKey:       tok,
		LicensePublicKey: base64.RawURLEncoding.EncodeToString(pub),
	})
	if !st.licensed {
		t.Fatalf("构造的凭据应通过校验，实际未授权：reason=%q", st.reason)
	}
	return st
}

// TestNewDeviceQuota_PerEnvironmentAllowance 覆盖"灾备单独计"的额度解析：
// 优先用该环境的专属额度，未列出的环境回退通用额度。
func TestNewDeviceQuota_PerEnvironmentAllowance(t *testing.T) {
	st := enterpriseStateWithQuotas(t, 100, map[string]int{"production": 5000, "dr": 2000})
	s := newTestServer()

	cases := []struct {
		env  string
		want int
	}{
		{"production", 5000},
		{"dr", 2000},
		{"staging", 100}, // 未列出 ⇒ 回退通用额度
	}
	for _, c := range cases {
		q := newDeviceQuota(&config.Config{LicenseEnforceDevices: true, Environment: c.env}, st, s.store)
		if got := q.Limit(); got != c.want {
			t.Fatalf("环境 %q 的额度 = %d, want %d", c.env, got, c.want)
		}
		if q.Environment() != c.env {
			t.Fatalf("闸门环境 = %q, want %q", q.Environment(), c.env)
		}
	}
}

// TestNewDeviceQuota_EnvironmentIsolation 覆盖核心语义：
// 灾备侧已满额时，灾备侧被拒；生产侧额度独立，不受影响。
func TestNewDeviceQuota_EnvironmentIsolation(t *testing.T) {
	st := enterpriseStateWithQuotas(t, 100, map[string]int{"production": 2, "dr": 1})
	s := newTestServer()
	// 一台生产设备 + 一台灾备设备。
	s.store.Register(context.Background(), &proto.AgentInfo{AgentID: "p1", TenantID: "t1", Segment: "seg", Environment: "production"})
	s.store.Register(context.Background(), &proto.AgentInfo{AgentID: "d1", TenantID: "t1", Segment: "seg", Environment: "dr"})

	drQuota := newDeviceQuota(&config.Config{LicenseEnforceDevices: true, Environment: "dr"}, st, s.store)
	if err := drQuota.Admit(); err == nil {
		t.Fatal("灾备环境已满额时必须拒绝新增")
	}
	// 生产额度独立：灾备那台设备不占生产额度，生产侧只看到自己的 1 台。
	prodQuota := newDeviceQuota(&config.Config{LicenseEnforceDevices: true, Environment: "production"}, st, s.store)
	if got := prodQuota.Used(); got != 1 {
		t.Fatalf("生产环境已用 = %d, want 1（灾备设备不与生产合并）", got)
	}
	if err := prodQuota.Admit(); err != nil {
		t.Fatalf("灾备满额不得牵连生产额度：%v", err)
	}
}

// TestLicenseSnapshot_ExposesEnvironment 快照必须回显本环境与该环境适用的额度，
// 否则运维无法核对"到底按哪笔额度在算"。
func TestLicenseSnapshot_ExposesEnvironment(t *testing.T) {
	st := enterpriseStateWithQuotas(t, 100, map[string]int{"production": 5000, "dr": 2000})
	s := newTestServer()
	s.lic = st
	s.deviceQuota = newDeviceQuota(&config.Config{LicenseEnforceDevices: true, Environment: "dr"}, st, s.store)

	snap := s.licenseSnapshot()
	if snap["environment"] != "dr" {
		t.Fatalf("快照环境 = %v, want \"dr\"", snap["environment"])
	}
	if snap["devices"] != 2000 {
		t.Fatalf("快照额度 = %v, want 2000（本环境适用额度）", snap["devices"])
	}
	byEnv, ok := snap["devicesByEnvironment"].(map[string]int)
	if !ok || byEnv["production"] != 5000 || byEnv["dr"] != 2000 {
		t.Fatalf("快照应回显按环境额度表，got=%v", snap["devicesByEnvironment"])
	}
}

// TestServer_EnvironmentName_DefaultsToProduction 未配置时必须回退默认值，
// 否则"设备打标 production、闸门按空环境统计"会出现口径错位。
func TestServer_EnvironmentName_DefaultsToProduction(t *testing.T) {
	s := newTestServer()
	if got := s.environmentName(); got != config.DefaultEnvironment {
		t.Fatalf("默认环境 = %q, want %q", got, config.DefaultEnvironment)
	}
	s2 := &Server{cfg: &config.Config{Environment: "dr"}}
	if got := s2.environmentName(); got != "dr" {
		t.Fatalf("环境 = %q, want \"dr\"", got)
	}
}

// TestNewDeviceQuota_EnforceFlagFromConfig 降级开关必须真的降级。
func TestNewDeviceQuota_EnforceFlagFromConfig(t *testing.T) {
	s := newTestServer()
	s.lic = mustEnterprise(t)
	q := newDeviceQuota(&config.Config{LicenseEnforceDevices: false}, s.lic, s.store)
	if q.Enforced() {
		t.Fatal("--license-enforce-devices=false 时不得强制")
	}
	// 造一台已纳管设备，把用量顶到上限之上。
	s.store.Register(context.Background(), &proto.AgentInfo{AgentID: "a1", TenantID: "t1", Segment: "seg"})
	q2 := newDeviceQuota(&config.Config{LicenseEnforceDevices: true}, enterpriseStateWithDevices(t, 1), s.store)
	if err := q2.Admit(); err == nil {
		t.Fatal("强制模式下超限必须被拒绝")
	}
}

// TestDeviceQuota_CountsOnlyManagedDevices 计数口径：只算已纳管设备，
// 候选设备（发现未装 agent）不占名额——否则"扫到 1 万台存活主机"
// 就能吃光配额，而那 1 万台一台都没纳管。
func TestDeviceQuota_CountsOnlyManagedDevices(t *testing.T) {
	st := store.NewMemoryStore()
	st.UpsertDevice(context.Background(), &proto.DeviceInfo{DeviceID: "cand-1", Segment: "seg", Managed: false, State: "discovered"})
	st.UpsertDevice(context.Background(), &proto.DeviceInfo{DeviceID: "cand-2", Segment: "seg", Managed: false, State: "discovered"})
	st.Register(context.Background(), &proto.AgentInfo{AgentID: "a1", TenantID: "t1", Segment: "seg"})

	q := newDeviceQuota(&config.Config{LicenseEnforceDevices: true}, enterpriseStateWithDevices(t, 10), st)
	if got := q.Used(); got != 1 {
		t.Fatalf("已用设备数 = %d, want 1（候选设备不计入）", got)
	}
}

// TestDeviceQuota_ExistingDevicesKeepWorkingAfterLimitReached 存量不因超限失效：
// 闸门只拦新增，不做破坏性锁死（否则扩容到上限后所有 agent 重启即失联）。
func TestDeviceQuota_ExistingDevicesKeepWorkingAfterLimitReached(t *testing.T) {
	st := store.NewMemoryStore()
	st.Register(context.Background(), &proto.AgentInfo{AgentID: "a1", TenantID: "t1", Segment: "seg"})

	q := newDeviceQuota(&config.Config{LicenseEnforceDevices: true}, enterpriseStateWithDevices(t, 1), st)
	if err := q.Admit(); err == nil {
		t.Fatal("容量已满时新增纳管必须被拒绝")
	}
	// 存量设备仍可查（未被锁死）。
	if got := len(st.Snapshot(context.Background(), "t1")["seg"]); got != 1 {
		t.Fatalf("存量设备数 = %d, want 1（超限不得破坏存量）", got)
	}
}
