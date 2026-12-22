// leader_lease_test.go — 验证 leaderLeaseLoop 真的会调用 RenewLeadership 并驱动 store.IsLeader()。
//
// 背景（2026-12 修复）：SQLStore.IsLeader() 只读 isLeader 字段，而该字段仅由
// RenewLeadership 置位；此前生产代码 0 次调用 RenewLeadership，SQL 模式下
// IsLeader() 恒为 false，controlplane 十余处 leader 门控的后台循环静默不执行。
package controlplane

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/store"
)

// leaseFakeStore 模拟 SQLStore 的租约语义：初始非 leader，只有 RenewLeadership
// 被调用后才置位；MemoryStore 自身恒为 leader，无法暴露「从未续租」的缺陷。
type leaseFakeStore struct {
	*store.MemoryStore
	mu         sync.Mutex
	leader     bool
	renewCalls int
}

func (f *leaseFakeStore) RenewLeadership(ctx context.Context, ttl time.Duration) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renewCalls++
	f.leader = true
	return true
}

func (f *leaseFakeStore) IsLeader(ctx context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.leader
}

func (f *leaseFakeStore) renewCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.renewCalls
}

// TestLeaderLeaseLoopAcquiresLease 验证 leaderLeaseLoop 启动后会获取租约（IsLeader 转真），
// 并在 ctx 取消后退出。
func TestLeaderLeaseLoopAcquiresLease(t *testing.T) {
	fs := &leaseFakeStore{MemoryStore: store.NewMemoryStore()}
	s := &Server{store: fs}
	if s.store.IsLeader(context.Background()) {
		t.Fatal("前置条件不成立：fake store 初始应为非 leader")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.leaderLeaseLoop(ctx)
		close(done)
	}()

	deadline := time.After(2 * time.Second)
	for !fs.IsLeader(ctx) {
		select {
		case <-deadline:
			t.Fatal("leaderLeaseLoop 启动后未调用 RenewLeadership：SQL 模式下 IsLeader() 恒为 false，leader 门控循环静默不跑")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if fs.renewCount() < 1 {
		t.Fatalf("RenewLeadership 调用次数 = %d，期望 >= 1", fs.renewCount())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("leaderLeaseLoop 在 ctx 取消后未退出")
	}
}

// TestLeaderLeaseLoopNilStore 验证 store 为 nil 时安全返回（不 panic）。
func TestLeaderLeaseLoopNilStore(t *testing.T) {
	s := &Server{}
	done := make(chan struct{})
	go func() {
		s.leaderLeaseLoop(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("store 为 nil 时 leaderLeaseLoop 应立即返回")
	}
}
