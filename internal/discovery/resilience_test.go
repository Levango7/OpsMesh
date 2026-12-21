package discovery

import (
	"context"
	"testing"
	"time"
)

// TestBackoffWithJitterBounds 退避边界：结果 = min(cur*2, max) ±20%，且恒为正。
func TestBackoffWithJitterBounds(t *testing.T) {
	cases := []struct {
		cur, max, minWant, maxWant time.Duration
	}{
		{time.Second, 30 * time.Second, 1600 * time.Millisecond, 2400 * time.Millisecond},
		{8 * time.Second, 30 * time.Second, 12800 * time.Millisecond, 19200 * time.Millisecond},
		{30 * time.Second, 30 * time.Second, 24 * time.Second, 36 * time.Second},
		{60 * time.Second, 30 * time.Second, 24 * time.Second, 36 * time.Second},
	}
	for _, c := range cases {
		for i := 0; i < 50; i++ {
			d := backoffWithJitter(c.cur, c.max)
			if d < c.minWant || d > c.maxWant {
				t.Fatalf("backoffWithJitter(%v,%v)=%v 超出 [%v,%v]", c.cur, c.max, d, c.minWant, c.maxWant)
			}
		}
	}
	if d := backoffWithJitter(0, 30*time.Second); d <= 0 {
		t.Fatalf("cur=0 应返回正时长，得到 %v", d)
	}
}

// TestLkgCacheObserveFallbackRemove LKG 缓存语义：深拷贝隔离、空快照覆盖（空列表是合法结果）、
// 单实例剔除（注销/不健康后不被回退带回来）。
func TestLkgCacheObserveFallbackRemove(t *testing.T) {
	c := newLkgCache()
	if _, ok := c.Fallback("svc"); ok {
		t.Fatal("未见过的服务名 Fallback 应 ok=false")
	}

	orig := []Service{{ID: "a", Name: "svc", Addr: "10.0.0.1", Port: 9090, Metadata: map[string]string{"k": "v"}, Healthy: true}}
	c.Observe("svc", orig)
	// 外部修改原切片/元数据不影响缓存（深拷贝）。
	orig[0].Addr = "mutated"
	orig[0].Metadata["k"] = "mutated"
	got, ok := c.Fallback("svc")
	if !ok || len(got) != 1 || got[0].Addr != "10.0.0.1" || got[0].Metadata["k"] != "v" {
		t.Fatalf("缓存应保存深拷贝，得到 %+v ok=%v", got, ok)
	}

	// 空快照覆盖缓存：注销最后一个实例后，LKG 不能还抱着旧实例不放。
	c.Observe("svc", nil)
	got, ok = c.Fallback("svc")
	if !ok || len(got) != 0 {
		t.Fatalf("Observe(空) 后应覆盖为空，得到 %+v ok=%v", got, ok)
	}

	// RemoveInstance：只剔除匹配 (addr, port) 的实例。
	c.Observe("svc", []Service{
		{Addr: "10.0.0.1", Port: 9090, Healthy: true},
		{Addr: "10.0.0.2", Port: 9090, Healthy: true},
	})
	c.RemoveInstance("svc", "10.0.0.1", 9090)
	got, _ = c.Fallback("svc")
	if len(got) != 1 || got[0].Addr != "10.0.0.2" {
		t.Fatalf("RemoveInstance 后应剩 10.0.0.2，得到 %+v", got)
	}
}

// TestSleepCtx 已取消 ctx 立即返回 false；未取消正常等待后返回 true。
func TestSleepCtx(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepCtx(ctx, time.Second) {
		t.Fatal("已取消 ctx 的 sleepCtx 应返回 false")
	}
	if !sleepCtx(context.Background(), time.Millisecond) {
		t.Fatal("未取消 ctx 的 sleepCtx 应返回 true")
	}
}
