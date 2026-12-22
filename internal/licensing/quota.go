// Package licensing 实现商业授权在**设备容量**维度的技术执行。
//
// 背景：License.Devices 字段（授权设备数上限）自签发起就存在，但长期只有
// "告知性"语义——license_gate.go 的 licenseSnapshot 里显式写着
// devicesEnforced=false，注释的理由是"强制策略需先定义超限后降级什么，
// 那是产品决策不是技术决策"。
//
// 决策落地（D-9=A 定价按设备数分档）后，这个理由不再成立：
// 合同上写"授权 N 台设备"、实际签出去 N 台后还能继续纳管任意多台，
// 计价与交付脱钩 ⇒ 商业条款不可执行。本包给出：
//   - 计数口径（CountManagedDevices）：只算**已纳管**设备（Managed=true）；
//   - 闸门（Quota.Admit）：超限时拒绝**新增**纳管，不动存量（无破坏性锁死）。
//
// 口径为何是"已纳管"而不是"发现到的候选"：
// 网段发现产出的是 Managed=false / State="discovered" 的候选设备
// （发现 ≠ 纳管，需经 provision 推送 agent 才真正纳管），见
// internal/proto/model.go 的 DeviceInfo 注释与 server_bootstrap.go 的
// autoProvision 路径。若把候选计入，则"扫到 1 万台存活主机"就会吃光配额，
// 而这些主机一台都没纳管——这是错误的计价口径，也会被恶意利用来挤占配额。
//
// 计数范围为**整个安装**（Snapshot("") 跨全部租户）：license 是安装级的
// 授权凭据，不按租户切分。
package licensing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// DeviceSource 是设备计数的最小依赖面。
//
// 只依赖 store.DeviceStore 的 Snapshot 子集，而非 store.Store 大接口：
// 这样本包可被 controlplane 与 controlplane/grpc 两处独立引用而不产生
// 循环依赖（grpc 包不能 import controlplane 父包）。
type DeviceSource interface {
	// Snapshot 返回 segment -> 设备列表 的当前视图。
	// tenantID 为空时返回全部租户；已退役设备（retired）不在其中。
	Snapshot(ctx context.Context, tenantID string) map[string][]proto.DeviceInfo
}

// ErrDeviceLimitExceeded 表示已纳管设备数已达授权上限。
// 用哨兵错误而非字符串，便于调用方 errors.Is 判定，
// 且不把内部细节透给 HTTP/gRPC 响应体。
var ErrDeviceLimitExceeded = errors.New("licensed device limit exceeded")

// DefaultCountTTL 是设备计数的缓存有效期。
//
// 为什么要缓存：agent 注册是批量涌入的场景（恢复供电、批量扩容），
// 每次注册都全量扫描设备表会把 DB 打成热点。
//
// 为什么 5s：缓存窗口内允许的"超额"由 Admit 的乐观占位补偿——
// 每放行一个就先把缓存计数 +1，因此同一窗口内的批量注册会依次看到
// 递增的计数，不会整体越过上限；窗口过期后重新对账修正漂移。
const DefaultCountTTL = 5 * time.Second

// CountManagedDevices 统计已纳管设备数（Managed=true）。
//
// 退役设备（retired）不在结果内——store 的 Snapshot 已按 retired 过滤，
// 退役是"下线"而非"占用授权"。
//
// src 为 nil 时返回 0（调用方未接线设备源，如测试构造的裸 Server）。
func CountManagedDevices(src DeviceSource) int {
	return CountManagedDevicesInEnvironment(src, "")
}

// CountManagedDevicesInEnvironment 统计**指定环境**内的已纳管设备数。
//
// environment 为空时等价于"不按环境过滤"（数全部），供不需要环境维度的
// 调用方与测试使用。
//
// environment 非空时的口径：
//   - 设备环境 == 本环境 → 计入；
//   - 设备环境为空（未标注，字段引入前的存量设备）→ **保守计入**。
//     为什么计入：存量设备无法回溯它属于生产还是灾备（两个控制面可能共用
//     同一个库），少算等于让客户在超过购买量时仍能纳管——那是"承诺没实现"。
//     宁可早拦（客户需扩容或等设备重新注册打标），不可少算。
//
// 这条口径同时保证：生产控制面与灾备控制面各自只统计自己那一侧，
// 灾备的已纳管设备**不与生产合并**。
func CountManagedDevicesInEnvironment(src DeviceSource, environment string) int {
	if src == nil {
		return 0
	}
	n := 0
	for _, devs := range src.Snapshot(context.Background(), "") {
		for i := range devs {
			d := &devs[i]
			if !d.Managed {
				continue
			}
			if environment == "" || d.Environment == environment || d.Environment == "" {
				n++
			}
		}
	}
	return n
}

// Quota 是设备容量闸。
//
// 零值不可用，必须用 NewQuota 构造（src/limit/enforce 均有语义）。
type Quota struct {
	src     DeviceSource
	limit   int
	enforce bool
	ttl     time.Duration
	// environment 本实例的环境标识（生产/灾备等）；空=不按环境过滤。
	environment string

	mu       sync.Mutex
	cached   int
	cachedAt time.Time
	valid    bool
}

// NewQuota 构造设备容量闸（不区分环境）。
//
// limit：授权设备数上限；<=0 表示不限（社区版、或凭据未写设备数）。
// enforce：true=超限拒绝新增纳管；false=只观测不拦截（供存量客户平滑切换）。
func NewQuota(src DeviceSource, limit int, enforce bool) *Quota {
	return &Quota{src: src, limit: limit, enforce: enforce, ttl: DefaultCountTTL}
}

// NewQuotaForEnvironment 构造**按环境**计数的设备容量闸。
//
// environment 为本实例的环境标识（见 config.Config.Environment）。
// 计数只覆盖本环境内的已纳管设备（未标注的存量设备保守计入），
// 灾备环境的设备不与生产合并。
func NewQuotaForEnvironment(src DeviceSource, limit int, enforce bool, environment string) *Quota {
	q := NewQuota(src, limit, enforce)
	q.environment = environment
	return q
}

// Environment 返回本闸门的环境标识（空=不区分环境）。
func (q *Quota) Environment() string {
	if q == nil {
		return ""
	}
	return q.environment
}

// Limit 返回授权设备数上限（<=0 表示不限）。
func (q *Quota) Limit() int {
	if q == nil {
		return 0
	}
	return q.limit
}

// Enforced 返回是否强制拦截超限。
func (q *Quota) Enforced() bool {
	if q == nil {
		return false
	}
	return q.enforce
}

// Used 返回当前已纳管设备数（带 TTL 缓存）。
func (q *Quota) Used() int {
	if q == nil {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.usedLocked()
}

// usedLocked 取缓存计数；过期或未初始化时重新统计。
// 调用方必须持有 q.mu。
func (q *Quota) usedLocked() int {
	if q.valid && time.Since(q.cachedAt) < q.ttl {
		return q.cached
	}
	q.cached = CountManagedDevicesInEnvironment(q.src, q.environment)
	q.cachedAt = time.Now()
	q.valid = true
	return q.cached
}

// Remaining 返回剩余可纳管名额（不限时返回 -1）。
func (q *Quota) Remaining() int {
	if q == nil {
		return -1
	}
	if q.limit <= 0 {
		return -1
	}
	r := q.limit - q.Used()
	if r < 0 {
		return 0
	}
	return r
}

// Admit 判断本次纳管是否放行。
//
// 语义：
//   - q 为 nil / limit<=0（不限）/ enforce=false（只观测）→ 一律放行；
//   - 已纳管设备数 >= 上限 → 返回包装了 ErrDeviceLimitExceeded 的错误；
//   - 放行时**乐观占用一个名额**（缓存计数 +1），使同一 TTL 窗口内的
//     并发批量注册依次看到递增计数，不会整体越过上限。
//
// 乐观占位的漂移（注册随后失败）会在 TTL 过期后的重新统计中自愈，
// 不需要额外的回滚通道——回滚本身会在"注册失败但名额已占"时造成
// 计数与实际反向偏离，比漂移更难排查。
func (q *Quota) Admit() error {
	if q == nil || q.limit <= 0 || !q.enforce {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	used := q.usedLocked()
	if used >= q.limit {
		return fmt.Errorf("%w: 已纳管设备 %d 台，已达授权上限 %d 台；请扩容授权后继续纳管",
			ErrDeviceLimitExceeded, used, q.limit)
	}
	// 乐观占用：把本次纳管计入缓存计数，避免同一窗口内的批量注册越过上限。
	q.cached = used + 1
	q.valid = true
	return nil
}
