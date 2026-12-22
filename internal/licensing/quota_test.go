package licensing

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// fakeDevices 是可控的 DeviceSource 测试替身。
type fakeDevices struct {
	mu    sync.Mutex
	items []proto.DeviceInfo
	calls int
}

func (f *fakeDevices) Snapshot(ctx context.Context, tenantID string) map[string][]proto.DeviceInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	out := map[string][]proto.DeviceInfo{"seg-a": append([]proto.DeviceInfo(nil), f.items...)}
	return out
}

func (f *fakeDevices) set(items ...proto.DeviceInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = items
}

func managed(id string) proto.DeviceInfo {
	return proto.DeviceInfo{DeviceID: id, Managed: true, State: "online"}
}

func candidate(id string) proto.DeviceInfo {
	return proto.DeviceInfo{DeviceID: id, Managed: false, State: "discovered"}
}

// managedInEnv 构造指定环境的已纳管设备。
func managedInEnv(id, env string) proto.DeviceInfo {
	d := managed(id)
	d.Environment = env
	return d
}

func TestCountManagedDevices_CountsOnlyManaged(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{
		managed("d1"), managed("d2"), candidate("d3"), candidate("d4"),
	}}
	if got := CountManagedDevices(src); got != 2 {
		t.Fatalf("已纳管设备数 = %d, want 2（候选设备 Managed=false 不应计入）", got)
	}
}

func TestCountManagedDevices_NilSource(t *testing.T) {
	if got := CountManagedDevices(nil); got != 0 {
		t.Fatalf("nil source 计数 = %d, want 0", got)
	}
}

func TestQuota_Admit_Unlimited(t *testing.T) {
	q := NewQuota(&fakeDevices{}, 0, true)
	if err := q.Admit(); err != nil {
		t.Fatalf("不限容量时不应拒绝：%v", err)
	}
	if q.Remaining() != -1 {
		t.Fatalf("不限容量时 Remaining = %d, want -1", q.Remaining())
	}
}

func TestQuota_Admit_NotEnforcedStillAllows(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{managed("d1"), managed("d2")}}
	q := NewQuota(src, 1, false)
	if err := q.Admit(); err != nil {
		t.Fatalf("enforce=false 时不应拒绝：%v", err)
	}
	if q.Enforced() {
		t.Fatal("Enforced() 应为 false")
	}
}

func TestQuota_Admit_RejectsWhenAtLimit(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{managed("d1"), managed("d2")}}
	q := NewQuota(src, 2, true)
	err := q.Admit()
	if err == nil {
		t.Fatal("已达上限时必须拒绝")
	}
	if !errors.Is(err, ErrDeviceLimitExceeded) {
		t.Fatalf("错误未包装 ErrDeviceLimitExceeded：%v", err)
	}
}

func TestQuota_Admit_AllowsBelowLimit(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{managed("d1")}}
	q := NewQuota(src, 2, true)
	if err := q.Admit(); err != nil {
		t.Fatalf("未达上限时不应拒绝：%v", err)
	}
}

// TestQuota_Admit_OptimisticReservation 覆盖批量涌入场景：
// TTL 窗口内连续 Admit 必须依次看到递增计数，不能整体越过上限。
func TestQuota_Admit_OptimisticReservation(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{managed("d1")}}
	q := NewQuota(src, 3, true)

	if err := q.Admit(); err != nil {
		t.Fatalf("第 1 次放行失败：%v", err)
	}
	if err := q.Admit(); err != nil {
		t.Fatalf("第 2 次放行失败：%v", err)
	}
	// 此时实际库里仍只有 1 台（source 未变），但缓存计数已到 3 ⇒ 第 3 次应被拒。
	if err := q.Admit(); err == nil {
		t.Fatal("第 3 次应被拒（乐观占位必须生效，否则批量注册会越过上限）")
	}
	if !errors.Is(q.Admit(), ErrDeviceLimitExceeded) {
		t.Fatal("拒绝原因应为 ErrDeviceLimitExceeded")
	}
}

func TestQuota_Used_CachesWithinTTL(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{managed("d1")}}
	q := NewQuota(src, 10, true)
	q.ttl = time.Hour // 固定窗口，验证窗口内不重复打 DB

	if got := q.Used(); got != 1 {
		t.Fatalf("首次 Used = %d, want 1", got)
	}
	src.set(managed("d1"), managed("d2"), managed("d3"))
	if got := q.Used(); got != 1 {
		t.Fatalf("TTL 窗口内 Used = %d, want 1（应命中缓存）", got)
	}
	q.ttl = 0 // 强制下一次刷新
	if got := q.Used(); got != 3 {
		t.Fatalf("TTL 过期后 Used = %d, want 3（应重新统计）", got)
	}
}

func TestQuota_Remaining_NeverNegative(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{managed("d1"), managed("d2"), managed("d3")}}
	q := NewQuota(src, 1, true)
	if got := q.Remaining(); got != 0 {
		t.Fatalf("超限后 Remaining = %d, want 0（不得为负）", got)
	}
}

func TestQuota_NilReceiverSafe(t *testing.T) {
	var q *Quota
	if err := q.Admit(); err != nil {
		t.Fatalf("nil Quota 应放行：%v", err)
	}
	if q.Limit() != 0 || q.Enforced() || q.Used() != 0 || q.Remaining() != -1 {
		t.Fatal("nil Quota 的读取方法应返回安全零值")
	}
}

// =============================================================================
// 环境维度：灾备环境单独计，不与生产合并
// =============================================================================

// TestCountManagedDevicesInEnvironment_SeparatesEnvs 是本组最关键的断言：
// 生产与灾备的已纳管设备必须分属两个计数池，互不合并。
func TestCountManagedDevicesInEnvironment_SeparatesEnvs(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{
		managedInEnv("p1", "production"), managedInEnv("p2", "production"),
		managedInEnv("d1", "dr"), managedInEnv("d2", "dr"), managedInEnv("d3", "dr"),
	}}
	if got := CountManagedDevicesInEnvironment(src, "production"); got != 2 {
		t.Fatalf("生产环境计数 = %d, want 2（灾备设备不与生产合并）", got)
	}
	if got := CountManagedDevicesInEnvironment(src, "dr"); got != 3 {
		t.Fatalf("灾备环境计数 = %d, want 3", got)
	}
}

// TestCountManagedDevicesInEnvironment_UnlabeledCountedConservatively 覆盖存量设备：
// 未标注环境的设备无法回溯归属，**保守计入**每个环境——宁可早拦，不可少算。
func TestCountManagedDevicesInEnvironment_UnlabeledCountedConservatively(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{
		managed("legacy1"), managedInEnv("p1", "production"),
	}}
	if got := CountManagedDevicesInEnvironment(src, "production"); got != 2 {
		t.Fatalf("生产环境计数 = %d, want 2（未标注设备保守计入）", got)
	}
	if got := CountManagedDevicesInEnvironment(src, "dr"); got != 1 {
		t.Fatalf("灾备环境计数 = %d, want 1（未标注设备保守计入）", got)
	}
}

// TestCountManagedDevicesInEnvironment_CandidatesNotCounted 候选设备在任何环境都不占名额。
func TestCountManagedDevicesInEnvironment_CandidatesNotCounted(t *testing.T) {
	c := candidate("c1")
	c.Environment = "production"
	src := &fakeDevices{items: []proto.DeviceInfo{c}}
	if got := CountManagedDevicesInEnvironment(src, "production"); got != 0 {
		t.Fatalf("候选设备不应计入，got=%d", got)
	}
}

// TestQuota_EnvironmentScoping_QuotaIsPerEnvironment 验证闸门按环境各算各的额度：
// 灾备侧已用满自己的额度时，灾备侧被拒；生产侧不受影响。
func TestQuota_EnvironmentScoping_QuotaIsPerEnvironment(t *testing.T) {
	src := &fakeDevices{items: []proto.DeviceInfo{
		managedInEnv("p1", "production"),
		managedInEnv("d1", "dr"), managedInEnv("d2", "dr"),
	}}
	drQuota := NewQuotaForEnvironment(src, 2, true, "dr")
	if err := drQuota.Admit(); err == nil {
		t.Fatal("灾备环境已满额时必须拒绝新增")
	}
	if !errors.Is(drQuota.Admit(), ErrDeviceLimitExceeded) {
		t.Fatal("拒绝原因应为 ErrDeviceLimitExceeded")
	}
	prodQuota := NewQuotaForEnvironment(src, 2, true, "production")
	if err := prodQuota.Admit(); err != nil {
		t.Fatalf("灾备满额不得影响生产环境：%v", err)
	}
}

// TestQuota_Environment_ReportsItsEnvironment 环境标识须可读回（快照回显用）。
func TestQuota_Environment_ReportsItsEnvironment(t *testing.T) {
	q := NewQuotaForEnvironment(&fakeDevices{}, 10, true, "dr")
	if q.Environment() != "dr" {
		t.Fatalf("Environment() = %q, want \"dr\"", q.Environment())
	}
	if NewQuota(&fakeDevices{}, 10, true).Environment() != "" {
		t.Fatal("不区分环境的闸门 Environment() 应为空")
	}
}
