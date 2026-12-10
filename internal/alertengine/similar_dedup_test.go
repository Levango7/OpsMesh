package alertengine

import (
	"testing"
	"time"
)

// TestSimilarDedupIdenticalMessage 守护：完全相同的消息在窗口内判重。
func TestSimilarDedupIdenticalMessage(t *testing.T) {
	d := NewSimilarDeduplicator(5*time.Minute, 0.6)
	a := &AlertEvent{Message: "CPU usage high on db01"}
	b := &AlertEvent{Message: "CPU usage high on db01"}
	if d.IsDuplicate(a) {
		t.Fatal("first occurrence must not be duplicate")
	}
	if !d.IsDuplicate(b) {
		t.Fatal("identical message within window must be duplicate")
	}
}

// TestSimilarDedupNearDuplicate 守护：归一化后相近的消息判重
// （大小写/标点/空白差异不影响）。
func TestSimilarDedupNearDuplicate(t *testing.T) {
	d := NewSimilarDeduplicator(5*time.Minute, 0.6)
	a := &AlertEvent{Message: "CPU usage high on db01"}
	b := &AlertEvent{Message: "cpu usage  high on db01!"}
	if d.IsDuplicate(a) {
		t.Fatal("first must not be duplicate")
	}
	if !d.IsDuplicate(b) {
		t.Fatal("near-duplicate must be flagged")
	}
}

// TestSimilarDedupDistinctMessage 守护：语义不同的消息不判重。
func TestSimilarDedupDistinctMessage(t *testing.T) {
	d := NewSimilarDeduplicator(5*time.Minute, 0.6)
	a := &AlertEvent{Message: "CPU usage high on db01"}
	b := &AlertEvent{Message: "disk latency critical on db02"}
	if d.IsDuplicate(a) {
		t.Fatal("first must not be duplicate")
	}
	if d.IsDuplicate(b) {
		t.Fatal("distinct message must not be flagged")
	}
}

// TestSimilarDedupWindowExpiry 守护：超过时间窗后旧签名被清理，
// 相同消息重新放行。
func TestSimilarDedupWindowExpiry(t *testing.T) {
	base := time.Now()
	clock := base
	d := NewSimilarDeduplicator(5*time.Minute, 0.6)
	d.now = func() time.Time { return clock }

	a := &AlertEvent{Message: "CPU usage high on db01"}
	if d.IsDuplicate(a) {
		t.Fatal("first must not be duplicate")
	}
	// 超过窗口：旧签名已清理，重新放行
	clock = base.Add(6 * time.Minute)
	if d.IsDuplicate(&AlertEvent{Message: "CPU usage high on db01"}) {
		t.Fatal("after window expiry must be re-admitted")
	}
}

// TestSimilarDedupSlidingWindow 守护：窗口内重复会刷新放行时刻
// （滑动窗口语义），故窗口从最近一次重复起算。
func TestSimilarDedupSlidingWindow(t *testing.T) {
	base := time.Now()
	clock := base
	d := NewSimilarDeduplicator(5*time.Minute, 0.6)
	d.now = func() time.Time { return clock }

	if d.IsDuplicate(&AlertEvent{Message: "CPU usage high on db01"}) {
		t.Fatal("first must not be duplicate")
	}
	// 窗口内重复（刷新放行时刻）
	clock = base.Add(2 * time.Minute)
	if !d.IsDuplicate(&AlertEvent{Message: "CPU usage high on db01"}) {
		t.Fatal("within window must be duplicate")
	}
	// 距最近一次重复仅 4 分钟，仍在窗口内
	clock = base.Add(6 * time.Minute)
	if !d.IsDuplicate(&AlertEvent{Message: "CPU usage high on db01"}) {
		t.Fatal("sliding window must still flag duplicate")
	}
	// 距最近一次重复（+6min）超过 5 分钟，重新放行
	clock = base.Add(12 * time.Minute)
	if d.IsDuplicate(&AlertEvent{Message: "CPU usage high on db01"}) {
		t.Fatal("after sliding window expiry must be re-admitted")
	}
}

// TestSimilarDedupThresholdBoundary 守护：阈值边界（恰好低于阈值不判重）。
func TestSimilarDedupThresholdBoundary(t *testing.T) {
	d := NewSimilarDeduplicator(5*time.Minute, 0.75)
	// 4 词中 3 词相同 → Jaccard = 3/5 = 0.6 < 0.75 → 不判重
	a := &AlertEvent{Message: "alpha beta gamma delta"}
	b := &AlertEvent{Message: "alpha beta gamma epsilon"}
	if d.IsDuplicate(a) {
		t.Fatal("first must not be duplicate")
	}
	if d.IsDuplicate(b) {
		t.Fatal("below threshold must not be flagged")
	}
	// 阈值降低后判重
	d2 := NewSimilarDeduplicator(5*time.Minute, 0.5)
	d2.IsDuplicate(a)
	if !d2.IsDuplicate(b) {
		t.Fatal("at lower threshold must be flagged")
	}
}

// TestSimilarDedupDedupeOrder 守护：Dedupe 按输入顺序，先放行者优先。
func TestSimilarDedupDedupeOrder(t *testing.T) {
	d := NewSimilarDeduplicator(5*time.Minute, 0.6)
	events := []*AlertEvent{
		{Message: "CPU usage high on db01"},
		{Message: "cpu usage high on db01"},
		{Message: "disk latency critical on db02"},
	}
	got := d.Dedupe(events)
	want := []bool{false, true, false}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Dedupe[%d]=%v, want %v", i, got[i], want[i])
		}
	}
}

// TestSimilarDedupNilAndEmpty 守护：nil 事件与空消息不 panic。
func TestSimilarDedupNilAndEmpty(t *testing.T) {
	d := NewSimilarDeduplicator(5*time.Minute, 0.6)
	if d.IsDuplicate(nil) {
		t.Fatal("nil event must not be duplicate")
	}
	// 两条空消息：归一化后都为空签名，Jaccard 两边空=1 → 判重
	if d.IsDuplicate(&AlertEvent{Message: ""}) {
		t.Fatal("first empty must not be duplicate")
	}
	if !d.IsDuplicate(&AlertEvent{Message: ""}) {
		t.Fatal("second empty must be duplicate")
	}
}

// TestSimilarDedupDefaults 守护：非法参数回退默认值。
func TestSimilarDedupDefaults(t *testing.T) {
	d := NewSimilarDeduplicator(0, 0)
	if d.window != similarDedupDefaultWindow {
		t.Fatalf("window=%v, want default", d.window)
	}
	if d.threshold != similarDedupDefaultThreshold {
		t.Fatalf("threshold=%v, want default", d.threshold)
	}
}
