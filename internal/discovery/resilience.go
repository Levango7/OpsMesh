package discovery

import (
	"context"
	"math/rand/v2"
	"sort"
	"sync"
	"time"
)

// 本文件是 etcd / Consul 两个外部后端共享的韧性原语：
//   - lkgCache：last-known-good 快照缓存（后端 RPC 失败时回退，不因一次失败清空实例表）；
//   - backoffWithJitter：指数退避 + 抖动（1s → 30s），Watch 断线重连用；
//   - sortSnapshot：与 InMemory 一致的稳定排序（ID → Addr → Port），保证 List 顺序稳定。

// lkgCache 按服务名保存「最近一次成功观察到的健康快照」。
//
// 语义（立项书 §6.3 已定）：只在 **RPC 失败/超时** 时回退到 LKG；空列表是合法结果
// （全部实例主动下线时 List 必须返回空——否则「注销最后一个实例」在调用方看来不生效，
// conformance 的 Deregister 用例也会失败），因此 Observe 收到空快照时照常覆盖缓存。
type lkgCache struct {
	mu   sync.RWMutex
	snap map[string][]Service
	seen map[string]bool
}

func newLkgCache() *lkgCache {
	return &lkgCache{snap: make(map[string][]Service), seen: make(map[string]bool)}
}

// Observe 记录一次成功的快照（深拷贝）。
func (c *lkgCache) Observe(name string, snap []Service) {
	out := make([]Service, 0, len(snap))
	for _, s := range snap {
		out = append(out, cloneService(s))
	}
	c.mu.Lock()
	c.snap[name] = out
	c.seen[name] = true
	c.mu.Unlock()
}

// Fallback 返回该服务名的 last-known-good 快照；从未成功观察过则 ok=false。
func (c *lkgCache) Fallback(name string) ([]Service, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.seen[name] {
		return nil, false
	}
	src := c.snap[name]
	out := make([]Service, 0, len(src))
	for _, s := range src {
		out = append(out, cloneService(s))
	}
	return out, true
}

// RemoveInstance 从缓存快照中剔除单个实例（Deregister / MarkHealthy(false) 后调用，
// 避免后端随后的 RPC 失败回退把已下线实例又带回来）。
func (c *lkgCache) RemoveInstance(name, addr string, port int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	src, ok := c.snap[name]
	if !ok {
		return
	}
	dst := make([]Service, 0, len(src))
	for _, s := range src {
		if s.Addr == addr && s.Port == port {
			continue
		}
		dst = append(dst, s)
	}
	c.snap[name] = dst
}

// sortSnapshot 按与 InMemoryDiscovery 相同的稳定顺序排序（ID → Addr → Port）。
func sortSnapshot(out []Service) {
	sortServicesByID(out)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		if out[i].Addr != out[j].Addr {
			return out[i].Addr < out[j].Addr
		}
		return out[i].Port < out[j].Port
	})
}

// backoffWithJitter 计算下一次重连等待：cur*2（封顶 max）±20% 抖动。
// 抖动避免后端恢复瞬间全部 watcher 同时重连（thundering herd）。
func backoffWithJitter(cur, max time.Duration) time.Duration {
	if cur <= 0 {
		cur = time.Second
	}
	next := cur * 2
	if next > max {
		next = max
	}
	if next <= 0 {
		return time.Second
	}
	// ±20% 抖动：next * (0.8 ~ 1.2)
	span := int64(next / 5)
	if span <= 0 {
		return next
	}
	jitter := time.Duration(rand.Int64N(span*2+1)) - time.Duration(span) // #nosec G404 -- reconnect backoff jitter only; not security-sensitive.
	d := next + jitter
	if d <= 0 {
		return next
	}
	return d
}

// sleepCtx 等待 d 或 ctx 取消；ctx 先结束返回 false。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// pushSnapshot 把全量快照非阻塞推给 Watch 消费者（消费者未及时读时阻塞等待或 ctx 取消）。
// 返回 false 表示 ctx 已取消，调用方应退出循环。
func pushSnapshot(ctx context.Context, out chan<- []Service, snap []Service) bool {
	select {
	case out <- snap:
		return true
	case <-ctx.Done():
		return false
	}
}
