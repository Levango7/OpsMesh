// Package discovery ConsulDiscovery 实现（Consul 后端，opt-in）。
//
// 设计依据：docs/projects/discovery-backends-charter.md M2/M3。
//
// 语义映射：
//   - 实例注册 = Consul Agent 服务注册（ID = <name>:<addr>:<port>，含 TTL check，默认 15s）；
//     后台 keepalive 每 TTL/3 调 UpdateTTL 续约。
//   - 健康状态以 Consul health 为准：List 用 Health().Service(..., passingOnly=true) 过滤；
//     MarkHealthy(false) = UpdateTTL(critical)（实例即从 List 消失），MarkHealthy(true) 反向。
//   - Deregister 不存在返回 ErrNotRegistered。
//   - Watch = Consul blocking query（Health().Service + WaitIndex）：索引变化推全量快照；
//     查询失败按指数退避+抖动（1s→30s）重试并计 ReconnectCount()，恢复后推全量快照。
//   - List 带超时（默认 1s），失败/超时回退 last-known-good。
//
// 注意：Consul service ID 是 agent 本地唯一；同一 agent 上不同服务名需不同 ID，
// 故 ID 含服务名（<name>:<addr>:<port>），不能只用 addr:port。
package discovery

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	consulapi "github.com/hashicorp/consul/api"

	"github.com/Levango7/OpsMesh/internal/logx"
)

const (
	consulDefaultTTL         = 15 * time.Second
	consulDefaultListTimeout = 1 * time.Second
	consulDefaultMaxBackoff  = 30 * time.Second
	consulWatchWaitTime      = 30 * time.Second
)

// ConsulOptions 是 ConsulDiscovery 的可调参数（零值字段使用默认值）。
type ConsulOptions struct {
	TTL         time.Duration // 服务 TTL check 时长（默认 15s）
	ListTimeout time.Duration // 单次 List 的请求超时（默认 1s；<0 表示不设超时）
	Token       string        // Consul ACL token（可选）
	Datacenter  string        // 可选 datacenter
	WaitTime    time.Duration // Watch blocking query 等待时长（默认 30s）
}

// ConsulDiscovery 基于 Consul HTTP API 的服务发现后端。
type ConsulDiscovery struct {
	client      *consulapi.Client
	ttl         time.Duration
	listTimeout time.Duration
	waitTime    time.Duration

	mu        sync.Mutex
	keepalive map[string]context.CancelFunc // serviceID -> keepalive 取消
	desired   map[string]bool               // serviceID -> 期望健康态（keepalive 按此续 TTL）

	lkg           *lkgCache
	reconnects    atomic.Int64
	listFallbacks atomic.Int64
}

var _ ServiceDiscovery = (*ConsulDiscovery)(nil)

// consulInstanceID 返回 Consul 服务 ID（agent 本地唯一）：<name>:<addr>:<port>。
func consulInstanceID(serviceName, addr string, port int) string {
	return fmt.Sprintf("%s:%s:%d", serviceName, addr, port)
}

// NewConsulDiscovery 使用默认参数构造 Consul 后端。addr 形如 host:port（如 consul:8500）。
func NewConsulDiscovery(addr, token string) (*ConsulDiscovery, error) {
	return NewConsulDiscoveryWithOptions(addr, ConsulOptions{Token: token})
}

// NewConsulDiscoveryWithOptions 按 ConsulOptions 构造 Consul 后端。
func NewConsulDiscoveryWithOptions(addr string, opts ConsulOptions) (*ConsulDiscovery, error) {
	if addr == "" {
		return nil, fmt.Errorf("consul 后端缺少地址")
	}
	if opts.TTL <= 0 {
		opts.TTL = consulDefaultTTL
	}
	if opts.ListTimeout == 0 {
		opts.ListTimeout = consulDefaultListTimeout
	}
	if opts.WaitTime <= 0 {
		opts.WaitTime = consulWatchWaitTime
	}
	cfg := consulapi.DefaultConfig()
	cfg.Address = addr
	if opts.Token != "" {
		cfg.Token = opts.Token
	}
	if opts.Datacenter != "" {
		cfg.Datacenter = opts.Datacenter
	}
	client, err := consulapi.NewClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("consul 客户端创建失败: %w", err)
	}
	return &ConsulDiscovery{
		client:      client,
		ttl:         opts.TTL,
		listTimeout: opts.ListTimeout,
		waitTime:    opts.WaitTime,
		keepalive:   make(map[string]context.CancelFunc),
		desired:     make(map[string]bool),
		lkg:         newLkgCache(),
	}, nil
}

// ReconnectCount 返回 Watch 阻塞查询失败后重试/重连的次数。
func (d *ConsulDiscovery) ReconnectCount() int64 { return d.reconnects.Load() }

// ListFallbackCount 返回 List 回退到 last-known-good 的次数。
func (d *ConsulDiscovery) ListFallbackCount() int64 { return d.listFallbacks.Load() }

// Register 注册或更新实例：Agent.ServiceRegister（带 TTL check）+ keepalive 续约。
func (d *ConsulDiscovery) Register(ctx context.Context, svc Service) error {
	if svc.Name == "" {
		return fmt.Errorf("服务名为空")
	}
	id := consulInstanceID(svc.Name, svc.Addr, svc.Port)
	initial := consulapi.HealthPassing
	if !svc.Healthy {
		initial = consulapi.HealthCritical
	}
	reg := &consulapi.AgentServiceRegistration{
		ID:      id,
		Name:    svc.Name,
		Address: svc.Addr,
		Port:    svc.Port,
		Meta:    cloneMeta(svc.Metadata),
		Check: &consulapi.AgentServiceCheck{
			CheckID:                        "service:" + id,
			TTL:                            d.ttl.String(),
			Status:                         initial,
			DeregisterCriticalServiceAfter: "5m",
		},
	}
	if err := d.client.Agent().ServiceRegister(reg); err != nil {
		return fmt.Errorf("consul 注册失败: %w", err)
	}
	d.mu.Lock()
	if cancel, ok := d.keepalive[id]; ok {
		cancel()
	}
	kaCtx, kaCancel := context.WithCancel(context.Background())
	d.keepalive[id] = kaCancel
	d.desired[id] = svc.Healthy
	d.mu.Unlock()
	// 立刻落一次 TTL 状态（注册响应返回后 check 进入初始态，尽快对齐期望健康态）。
	d.pushTTL(id, svc.Healthy)
	go d.keepaliveLoop(kaCtx, id)
	return nil
}

// keepaliveLoop 每 TTL/3 续约一次（以 desired 为准设置 passing/critical）。
func (d *ConsulDiscovery) keepaliveLoop(ctx context.Context, id string) {
	interval := d.ttl / 3
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.mu.Lock()
			healthy, ok := d.desired[id]
			d.mu.Unlock()
			if !ok {
				return
			}
			d.pushTTL(id, healthy)
		}
	}
}

func (d *ConsulDiscovery) pushTTL(id string, healthy bool) {
	status := consulapi.HealthPassing
	if !healthy {
		status = consulapi.HealthCritical
	}
	if err := d.client.Agent().UpdateTTL("service:"+id, "", status); err != nil {
		logx.Warn(context.Background(), "consul UpdateTTL 失败", "id", id, "error", err.Error())
	}
}

// agentService 查询本地 agent 上的服务注册记录。
// 未知 service ID 时 Consul 返回 404 error（而非 nil,nil）——按「不存在」归一为 (nil, nil)，
// 由调用方转 ErrNotRegistered（与接口契约一致）。
func (d *ConsulDiscovery) agentService(ctx context.Context, id string) (*consulapi.AgentService, error) {
	existing, _, err := d.client.Agent().Service(id, (&consulapi.QueryOptions{}).WithContext(ctx))
	if err != nil {
		if strings.Contains(err.Error(), "unknown service ID") ||
			strings.Contains(err.Error(), "Unexpected response code: 404") {
			return nil, nil
		}
		return nil, fmt.Errorf("consul 查询失败: %w", err)
	}
	return existing, nil
}

// Deregister 注销实例；不存在返回 ErrNotRegistered。
func (d *ConsulDiscovery) Deregister(ctx context.Context, serviceName, address string, port int) error {
	id := consulInstanceID(serviceName, address, port)
	existing, err := d.agentService(ctx, id)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrNotRegistered
	}
	if err := d.client.Agent().ServiceDeregister(id); err != nil {
		return fmt.Errorf("consul 注销失败: %w", err)
	}
	d.mu.Lock()
	if cancel, ok := d.keepalive[id]; ok {
		cancel()
		delete(d.keepalive, id)
	}
	delete(d.desired, id)
	d.mu.Unlock()
	d.lkg.RemoveInstance(serviceName, address, port)
	return nil
}

// MarkHealthy 通过 TTL check 切换实例健康状态；不存在返回 ErrNotRegistered。
func (d *ConsulDiscovery) MarkHealthy(ctx context.Context, serviceName, address string, port int, healthy bool) error {
	id := consulInstanceID(serviceName, address, port)
	existing, err := d.agentService(ctx, id)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrNotRegistered
	}
	d.mu.Lock()
	d.desired[id] = healthy
	d.mu.Unlock()
	status := consulapi.HealthPassing
	if !healthy {
		status = consulapi.HealthCritical
	}
	if err := d.client.Agent().UpdateTTL("service:"+id, "", status); err != nil {
		return fmt.Errorf("consul 健康状态更新失败: %w", err)
	}
	if !healthy {
		d.lkg.RemoveInstance(serviceName, address, port)
	}
	return nil
}

// List 列出健康实例（passingOnly=true，稳定排序）。失败/超时回退 last-known-good。
func (d *ConsulDiscovery) List(ctx context.Context, serviceName string) ([]Service, error) {
	qctx := ctx
	var cancel context.CancelFunc
	if d.listTimeout > 0 {
		qctx, cancel = context.WithTimeout(ctx, d.listTimeout)
		defer cancel()
	}
	entries, _, err := d.client.Health().Service(serviceName, "", true,
		(&consulapi.QueryOptions{}).WithContext(qctx))
	if err != nil {
		if snap, ok := d.lkg.Fallback(serviceName); ok {
			d.listFallbacks.Add(1)
			logx.Warn(ctx, "服务发现 consul List 失败，回退 last-known-good",
				"service", serviceName, "error", err.Error())
			return snap, nil
		}
		return nil, fmt.Errorf("consul List 失败: %w", err)
	}
	out := consulEntriesToServices(serviceName, entries)
	sortSnapshot(out)
	d.lkg.Observe(serviceName, out)
	return out, nil
}

// consulEntriesToServices 把 Consul health 条目转为 Service 列表（全部 Healthy=true）。
func consulEntriesToServices(serviceName string, entries []*consulapi.ServiceEntry) []Service {
	out := make([]Service, 0, len(entries))
	for _, e := range entries {
		if e == nil || e.Service == nil {
			continue
		}
		addr := e.Service.Address
		if addr == "" && e.Node != nil {
			addr = e.Node.Address
		}
		id := e.Service.ID
		if id == "" {
			id = instanceID(addr, e.Service.Port)
		}
		out = append(out, Service{
			ID:       id,
			Name:     serviceName,
			Addr:     addr,
			Port:     e.Service.Port,
			Metadata: cloneMeta(e.Service.Meta),
			Healthy:  true,
		})
	}
	return out
}

// Watch 订阅实例变更（blocking query）：订阅即推全量快照，变更后推全量快照；
// ctx 取消关闭 channel；查询失败按指数退避+抖动重试并计 ReconnectCount。
func (d *ConsulDiscovery) Watch(ctx context.Context, serviceName string) (<-chan []Service, error) {
	out := make(chan []Service, 8)
	go d.watchLoop(ctx, serviceName, out)
	return out, nil
}

func (d *ConsulDiscovery) watchLoop(ctx context.Context, serviceName string, out chan<- []Service) {
	defer close(out)
	var lastIndex uint64
	backoff := time.Second
	first := true
	for {
		if ctx.Err() != nil {
			return
		}
		q := (&consulapi.QueryOptions{
			WaitIndex: lastIndex,
			WaitTime:  d.waitTime,
		}).WithContext(ctx)
		entries, meta, err := d.client.Health().Service(serviceName, "", true, q)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			d.reconnects.Add(1)
			wait := backoffWithJitter(backoff, consulDefaultMaxBackoff)
			logx.Warn(ctx, "consul Watch 阻塞查询失败，退避后重试",
				"service", serviceName, "wait", wait.String(), "reconnects", d.reconnects.Load(), "error", err.Error())
			if !sleepCtx(ctx, wait) {
				return
			}
			backoff *= 2
			if backoff > consulDefaultMaxBackoff {
				backoff = consulDefaultMaxBackoff
			}
			continue
		}
		// 索引倒退（Consul 重启 / 数据恢复）：归零重建基线，避免一直等不到变更。
		if meta.LastIndex < lastIndex {
			lastIndex = 0
		}
		if first || meta.LastIndex != lastIndex {
			lastIndex = meta.LastIndex
			first = false
			backoff = time.Second
			snap := consulEntriesToServices(serviceName, entries)
			sortSnapshot(snap)
			d.lkg.Observe(serviceName, snap)
			if !pushSnapshot(ctx, out, snap) {
				return
			}
		}
	}
}
