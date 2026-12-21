// conformance_test.go 服务发现后端的共享契约测试（立项书 §6.2）。
//
// 同一套断言跑在多个后端上：inmemory / file 常驻；etcd / consul 需真实实例，
// 由环境变量开启（未设置时显式 t.Skip 并打印原因，绝不静默通过）：
//
//	OPSMESH_TEST_ETCD_ENDPOINTS=127.0.0.1:2379
//	OPSMESH_TEST_CONSUL_ADDR=127.0.0.1:8500
//
// static 不在本套件内：它的 Watch 是「每 30s 周期推送」的模拟语义（无变更通知），
// 与契约「订阅即推快照、变更即推快照」不同构，属设计差异（见 static.go 注释）。
package discovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// waitSnapLen 等待长度等于 wantLen 的快照；期间到达的其他快照（合并/中间态）被跳过。
func waitSnapLen(t *testing.T, ch <-chan []Service, wantLen int, timeout time.Duration) []Service {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case snap, ok := <-ch:
			if !ok {
				t.Fatalf("watch channel 提前关闭（等待长度 %d 的快照）", wantLen)
			}
			if len(snap) == wantLen {
				return snap
			}
		case <-deadline:
			t.Fatalf("等待长度 %d 的 watch 快照超时（%s）", wantLen, timeout)
		}
	}
}

// waitChanClose 等待 channel 关闭（ctx 取消后应发生）。
func waitChanClose(t *testing.T, ch <-chan []Service, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("watch channel 未在 ctx 取消后关闭")
		}
	}
}

// uniqueServiceName 为每个子测试生成唯一服务名（隔离外部后端的残留状态）。
func uniqueServiceName(t *testing.T) string {
	base := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	return fmt.Sprintf("%s-%d", base, time.Now().UnixNano())
}

// confHarness 封装单个后端的契约断言辅助。
type confHarness struct {
	t      *testing.T
	d      ServiceDiscovery
	svc    string
	logged []Service
}

func (h *confHarness) register(svc Service) {
	h.t.Helper()
	if svc.Name == "" {
		svc.Name = h.svc
	}
	h.logged = append(h.logged, svc)
	if err := h.d.Register(context.Background(), svc); err != nil {
		h.t.Fatalf("Register(%+v) 失败: %v", svc, err)
	}
}

func (h *confHarness) list() []Service {
	h.t.Helper()
	out, err := h.d.List(context.Background(), h.svc)
	if err != nil {
		h.t.Fatalf("List(%q) 失败: %v", h.svc, err)
	}
	return out
}

// runDiscoveryConformance 在给定后端工厂上跑共享契约。
func runDiscoveryConformance(t *testing.T, newDisc func(t *testing.T) ServiceDiscovery) {
	t.Helper()

	// ① Register 幂等：同 (Name, Addr, Port) 重复注册不新增实例，更新 Metadata。
	t.Run("RegisterIdempotentAndMetadata", func(t *testing.T) {
		d := newDisc(t)
		h := &confHarness{t: t, d: d, svc: uniqueServiceName(t)}
		t.Cleanup(func() { h.cleanup() })

		h.register(Service{ID: "cp-1", Addr: "10.0.0.1", Port: 9090, Metadata: map[string]string{"v": "1"}, Healthy: true})
		if got := h.list(); len(got) != 1 || got[0].Metadata["v"] != "1" {
			t.Fatalf("首次注册后 List 应 1 个实例且 metadata v=1，得到 %+v", got)
		}
		h.register(Service{ID: "cp-1", Addr: "10.0.0.1", Port: 9090, Metadata: map[string]string{"v": "2"}, Healthy: true})
		got := h.list()
		if len(got) != 1 {
			t.Fatalf("同 (Name,Addr,Port) 重复注册应保持 1 个实例，得到 %d: %+v", len(got), got)
		}
		if got[0].Metadata["v"] != "2" {
			t.Fatalf("重复注册应更新 Metadata 为 v=2，得到 %+v", got[0])
		}
	})

	// ② 健康过滤：不健康实例不出现在 List；MarkHealthy 切换；未知实例返回 ErrNotRegistered。
	t.Run("HealthyFiltering", func(t *testing.T) {
		d := newDisc(t)
		h := &confHarness{t: t, d: d, svc: uniqueServiceName(t)}
		t.Cleanup(func() { h.cleanup() })

		h.register(Service{ID: "cp-1", Addr: "10.0.0.1", Port: 9090, Healthy: false})
		if got := h.list(); len(got) != 0 {
			t.Fatalf("不健康实例不应出现在 List，得到 %+v", got)
		}
		if err := d.MarkHealthy(context.Background(), h.svc, "10.0.0.1", 9090, true); err != nil {
			t.Fatalf("MarkHealthy(true) 失败: %v", err)
		}
		if got := h.list(); len(got) != 1 {
			t.Fatalf("MarkHealthy(true) 后应出现在 List，得到 %+v", got)
		}
		if err := d.MarkHealthy(context.Background(), h.svc, "10.0.0.1", 9090, false); err != nil {
			t.Fatalf("MarkHealthy(false) 失败: %v", err)
		}
		if got := h.list(); len(got) != 0 {
			t.Fatalf("MarkHealthy(false) 后应从 List 消失，得到 %+v", got)
		}
		if err := d.MarkHealthy(context.Background(), h.svc, "10.99.99.99", 1234, true); !errors.Is(err, ErrNotRegistered) {
			t.Fatalf("MarkHealthy 未知实例应返回 ErrNotRegistered，得到 %v", err)
		}
	})

	// ③ Deregister：移除后消失；未知实例 ErrNotRegistered；无实例返回空切片 + nil。
	t.Run("DeregisterAndEmptyList", func(t *testing.T) {
		d := newDisc(t)
		h := &confHarness{t: t, d: d, svc: uniqueServiceName(t)}
		t.Cleanup(func() { h.cleanup() })

		h.register(Service{ID: "cp-1", Addr: "10.0.0.1", Port: 9090, Healthy: true})
		h.register(Service{ID: "cp-2", Addr: "10.0.0.2", Port: 9090, Healthy: true})
		if err := d.Deregister(context.Background(), h.svc, "10.0.0.1", 9090); err != nil {
			t.Fatalf("Deregister 已注册实例失败: %v", err)
		}
		got := h.list()
		if len(got) != 1 || got[0].Addr != "10.0.0.2" {
			t.Fatalf("Deregister 后应只剩 10.0.0.2，得到 %+v", got)
		}
		if err := d.Deregister(context.Background(), h.svc, "10.99.99.99", 1234); !errors.Is(err, ErrNotRegistered) {
			t.Fatalf("Deregister 未知实例应返回 ErrNotRegistered，得到 %v", err)
		}
		if err := d.Deregister(context.Background(), h.svc, "10.0.0.2", 9090); err != nil {
			t.Fatalf("Deregister 最后一个实例失败: %v", err)
		}
		empty, err := d.List(context.Background(), h.svc)
		if err != nil {
			t.Fatalf("无实例时 List 应返回 nil 错误，得到 %v", err)
		}
		if empty == nil || len(empty) != 0 {
			t.Fatalf("无实例时 List 应返回空切片 + nil，得到 %#v", empty)
		}
	})

	// ④ List 顺序稳定：按 Addr 升序（ID 与地址同序，跨后端一致）。
	t.Run("ListStableOrder", func(t *testing.T) {
		d := newDisc(t)
		h := &confHarness{t: t, d: d, svc: uniqueServiceName(t)}
		t.Cleanup(func() { h.cleanup() })

		h.register(Service{ID: "cp-3", Addr: "10.0.0.3", Port: 9090, Healthy: true})
		h.register(Service{ID: "cp-1", Addr: "10.0.0.1", Port: 9090, Healthy: true})
		h.register(Service{ID: "cp-2", Addr: "10.0.0.2", Port: 9090, Healthy: true})
		got := h.list()
		if len(got) != 3 {
			t.Fatalf("应 3 个实例，得到 %d", len(got))
		}
		for i, want := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"} {
			if got[i].Addr != want {
				t.Fatalf("List 顺序不稳定：第 %d 个应为 %s，得到 %+v", i, want, got)
			}
		}
	})

	// ⑤ Watch：订阅即推全量快照；变更后推全量快照（非增量）；ctx 取消 channel 关闭。
	t.Run("WatchSnapshotsAndCancel", func(t *testing.T) {
		d := newDisc(t)
		h := &confHarness{t: t, d: d, svc: uniqueServiceName(t)}
		t.Cleanup(func() { h.cleanup() })

		ctx, cancel := context.WithCancel(context.Background())
		ch, err := d.Watch(ctx, h.svc)
		if err != nil {
			t.Fatalf("Watch 失败: %v", err)
		}
		// 订阅快照（此时无实例 → 长度 0）。
		waitSnapLen(t, ch, 0, 10*time.Second)

		h.register(Service{ID: "cp-1", Addr: "10.0.0.1", Port: 9090, Healthy: true})
		snap := waitSnapLen(t, ch, 1, 10*time.Second)
		if snap[0].Addr != "10.0.0.1" {
			t.Fatalf("Watch 快照应含 10.0.0.1，得到 %+v", snap)
		}

		h.register(Service{ID: "cp-2", Addr: "10.0.0.2", Port: 9090, Healthy: true})
		snap = waitSnapLen(t, ch, 2, 10*time.Second)
		if snap[0].Addr != "10.0.0.1" || snap[1].Addr != "10.0.0.2" {
			t.Fatalf("Watch 第二次快照应为全量（2 个），得到 %+v", snap)
		}

		cancel()
		waitChanClose(t, ch, 10*time.Second)
	})
}

func (h *confHarness) cleanup() {
	for _, s := range h.logged {
		_ = h.d.Deregister(context.Background(), s.Name, s.Addr, s.Port)
	}
}

// splitEndpoints 解析逗号分隔的地址列表（去空白）。
func splitEndpoints(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// TestServiceDiscoveryConformance 对可用后端跑共享契约。
func TestServiceDiscoveryConformance(t *testing.T) {
	t.Run("inmemory", func(t *testing.T) {
		runDiscoveryConformance(t, func(t *testing.T) ServiceDiscovery {
			return NewInMemoryDiscovery()
		})
	})

	t.Run("file", func(t *testing.T) {
		runDiscoveryConformance(t, func(t *testing.T) ServiceDiscovery {
			fd, _ := newTestFileDiscovery(t)
			return fd
		})
	})

	t.Run("etcd", func(t *testing.T) {
		eps := splitEndpoints(os.Getenv("OPSMESH_TEST_ETCD_ENDPOINTS"))
		if len(eps) == 0 {
			t.Skip("未设置 OPSMESH_TEST_ETCD_ENDPOINTS（需真实 etcd v3 实例），显式跳过")
		}
		runDiscoveryConformance(t, func(t *testing.T) ServiceDiscovery {
			d, err := NewEtcdDiscoveryWithOptions(eps, EtcdOptions{
				TTL:         5 * time.Second,
				ListTimeout: 2 * time.Second,
			})
			if err != nil {
				t.Fatalf("构造 etcd 后端失败: %v", err)
			}
			t.Cleanup(func() { _ = d.Close() })
			return d
		})
	})

	t.Run("consul", func(t *testing.T) {
		addr := os.Getenv("OPSMESH_TEST_CONSUL_ADDR")
		if addr == "" {
			t.Skip("未设置 OPSMESH_TEST_CONSUL_ADDR（需真实 Consul agent），显式跳过")
		}
		runDiscoveryConformance(t, func(t *testing.T) ServiceDiscovery {
			d, err := NewConsulDiscoveryWithOptions(addr, ConsulOptions{
				TTL:         5 * time.Second,
				ListTimeout: 2 * time.Second,
			})
			if err != nil {
				t.Fatalf("构造 consul 后端失败: %v", err)
			}
			return d
		})
	})
}
