// Package discovery EtcdDiscovery 实现（etcd v3 后端，opt-in）。
//
// 设计依据：docs/projects/discovery-backends-charter.md M1/M3。
//
// 存储模型：
//   - key：<KeyPrefix>/<serviceName>/<addr>:<port>（默认前缀 /opsmesh/services）
//   - value：JSON（etcdRecord：id/name/addr/port/metadata/healthy）
//   - 租约：每个实例一个 lease（默认 TTL 15s）+ KeepAlive 保活；进程退出 lease 到期自动清理。
//
// 语义与 InMemoryDiscovery 一致（共享 conformance 套件断言）：
//   - Register 按 (Name, Addr, Port) 幂等 upsert（同 key 覆盖并换新租约）；
//   - Deregister / MarkHealthy 目标不存在返回 ErrNotRegistered；
//   - List 只返回健康实例、稳定排序、无实例返回空切片 + nil；
//   - Watch 订阅即推全量快照、变更后推全量快照（非增量）、ctx 取消关闭 channel。
//
// 韧性（M3）：
//   - List 带超时（默认 1s）；RPC 失败/超时时回退 last-known-good（若曾成功观察过）；
//   - Watch 断线（流 Canceled/Err 或建流失败）以指数退避 + 抖动（1s→30s）重连，
//     重连后先推一次全量快照；重连次数经 ReconnectCount() 可观测。
//   - etcd clientv3 自身对短断线有内部重连；本循环处理的是 watch 流终止（压缩/取消/致命错误）
//     等需要重建流并重新对账的场景。
//
// 注意：空列表是合法结果（Observe 照常覆盖缓存），只有 RPC 失败才回退 LKG——
// 否则「注销最后一个实例」在调用方看来不会生效（见 resilience.go lkgCache 注释）。
package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Levango7/OpsMesh/internal/logx"
)

const (
	etcdDefaultTTL         = 15 * time.Second
	etcdDefaultListTimeout = 1 * time.Second
	etcdDefaultDialTimeout = 5 * time.Second
	etcdDefaultKeyPrefix   = "/opsmesh/services"
	etcdDefaultMaxBackoff  = 30 * time.Second
)

// EtcdOptions 是 EtcdDiscovery 的可调参数（零值字段使用默认值）。
type EtcdOptions struct {
	TTL         time.Duration // 实例 lease TTL（默认 15s）
	ListTimeout time.Duration // 单次 List 的 RPC 超时（默认 1s；<0 表示不设超时）
	KeyPrefix   string        // key 前缀（默认 /opsmesh/services）
	DialTimeout time.Duration // 建连超时（默认 5s）
	Username    string
	Password    string
}

// etcdRecord 是 etcd 中的实例记录（JSON value）。
type etcdRecord struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Addr     string            `json:"addr"`
	Port     int               `json:"port"`
	Metadata map[string]string `json:"metadata,omitempty"`
	Healthy  bool              `json:"healthy"`
}

// EtcdDiscovery 基于 etcd v3 的服务发现后端。
type EtcdDiscovery struct {
	client      *clientv3.Client
	ttl         time.Duration
	listTimeout time.Duration
	keyPrefix   string

	mu        sync.Mutex
	leases    map[string]clientv3.LeaseID   // key -> 当前 lease
	kaCancels map[string]context.CancelFunc // key -> keepalive goroutine 取消

	lkg           *lkgCache
	reconnects    atomic.Int64
	listFallbacks atomic.Int64
}

var _ ServiceDiscovery = (*EtcdDiscovery)(nil)

// NewEtcdDiscovery 使用默认参数构造 etcd 后端。
func NewEtcdDiscovery(endpoints []string) (*EtcdDiscovery, error) {
	return NewEtcdDiscoveryWithOptions(endpoints, EtcdOptions{})
}

// NewEtcdDiscoveryWithOptions 按 EtcdOptions 构造 etcd 后端。
func NewEtcdDiscoveryWithOptions(endpoints []string, opts EtcdOptions) (*EtcdDiscovery, error) {
	eps := make([]string, 0, len(endpoints))
	for _, e := range endpoints {
		if e != "" {
			eps = append(eps, e)
		}
	}
	if len(eps) == 0 {
		return nil, fmt.Errorf("etcd 后端缺少 endpoints")
	}
	if opts.TTL <= 0 {
		opts.TTL = etcdDefaultTTL
	}
	if opts.ListTimeout == 0 {
		opts.ListTimeout = etcdDefaultListTimeout
	}
	if opts.KeyPrefix == "" {
		opts.KeyPrefix = etcdDefaultKeyPrefix
	}
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = etcdDefaultDialTimeout
	}
	client, err := clientv3.New(clientv3.Config{
		Endpoints:   eps,
		DialTimeout: opts.DialTimeout,
		Username:    opts.Username,
		Password:    opts.Password,
	})
	if err != nil {
		return nil, fmt.Errorf("etcd 客户端创建失败: %w", err)
	}
	return &EtcdDiscovery{
		client:      client,
		ttl:         opts.TTL,
		listTimeout: opts.ListTimeout,
		keyPrefix:   trimTrailingSlash(opts.KeyPrefix),
		leases:      make(map[string]clientv3.LeaseID),
		kaCancels:   make(map[string]context.CancelFunc),
		lkg:         newLkgCache(),
	}, nil
}

// Close 关闭底层 etcd 客户端。
func (d *EtcdDiscovery) Close() error {
	d.mu.Lock()
	for k, c := range d.kaCancels {
		c()
		delete(d.kaCancels, k)
	}
	d.mu.Unlock()
	return d.client.Close()
}

// ReconnectCount 返回 Watch 流重建（重连）次数，供可观测与测试断言。
func (d *EtcdDiscovery) ReconnectCount() int64 { return d.reconnects.Load() }

// ListFallbackCount 返回 List 回退到 last-known-good 的次数。
func (d *EtcdDiscovery) ListFallbackCount() int64 { return d.listFallbacks.Load() }

func trimTrailingSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func (d *EtcdDiscovery) prefixOf(serviceName string) string {
	return d.keyPrefix + "/" + serviceName + "/"
}

func (d *EtcdDiscovery) keyOf(serviceName, addr string, port int) string {
	return d.prefixOf(serviceName) + fmt.Sprintf("%s:%d", addr, port)
}

// Register 注册或更新实例：Grant 新 lease → Put 带 lease → 启动 KeepAlive。
// 同 (Name, Addr, Port) 重复注册幂等：覆盖值并换新 lease，旧 lease 撤销。
func (d *EtcdDiscovery) Register(ctx context.Context, svc Service) error {
	if svc.Name == "" {
		return fmt.Errorf("服务名为空")
	}
	rec := etcdRecord{
		ID:       svc.ID,
		Name:     svc.Name,
		Addr:     svc.Addr,
		Port:     svc.Port,
		Metadata: cloneMeta(svc.Metadata),
		Healthy:  svc.Healthy,
	}
	if rec.ID == "" {
		rec.ID = instanceID(svc.Addr, svc.Port)
	}
	val, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("实例记录序列化失败: %w", err)
	}
	key := d.keyOf(svc.Name, svc.Addr, svc.Port)
	ttlSec := int64(d.ttl / time.Second)
	if ttlSec < 1 {
		ttlSec = 1
	}
	lease, err := d.client.Grant(ctx, ttlSec)
	if err != nil {
		return fmt.Errorf("etcd 申请租约失败: %w", err)
	}
	if _, err := d.client.Put(ctx, key, string(val), clientv3.WithLease(lease.ID)); err != nil {
		if _, rerr := d.client.Revoke(context.WithoutCancel(ctx), lease.ID); rerr != nil {
			logx.Warn(ctx, "etcd 注册写入失败后撤销租约失败", "lease", lease.ID, "error", rerr.Error())
		}
		return fmt.Errorf("etcd 注册写入失败: %w", err)
	}

	// 替换旧 lease / keepalive（先装新的再撤旧的，避免旧 lease 撤销影响新值）。
	d.mu.Lock()
	oldLease, hadOld := d.leases[key]
	if cancel, ok := d.kaCancels[key]; ok {
		cancel()
	}
	kaCtx, kaCancel := context.WithCancel(context.WithoutCancel(ctx))
	d.leases[key] = lease.ID
	d.kaCancels[key] = kaCancel
	d.mu.Unlock()
	if hadOld && oldLease != lease.ID {
		if _, rerr := d.client.Revoke(context.WithoutCancel(ctx), oldLease); rerr != nil {
			logx.Warn(ctx, "etcd 撤销旧租约失败", "lease", oldLease, "error", rerr.Error())
		}
	}
	go d.keepAliveLoop(kaCtx, key, lease.ID) // #nosec G118 -- keepalive must outlive the Register request; kaCtx is canceled explicitly on replace/stop.
	return nil
}

// keepAliveLoop 持续续约；ctx 取消（被替换/注销）或 lease 失效（通道关闭）时退出。
func (d *EtcdDiscovery) keepAliveLoop(ctx context.Context, key string, leaseID clientv3.LeaseID) {
	ch, err := d.client.KeepAlive(ctx, leaseID)
	if err != nil {
		logx.Warn(context.Background(), "etcd KeepAlive 启动失败", "key", key, "error", err.Error())
		return
	}
	for range ch {
		// 只消费通道直到关闭（lease 过期 / ctx 取消）。
	}
}

// Deregister 移除实例；不存在返回 ErrNotRegistered。
func (d *EtcdDiscovery) Deregister(ctx context.Context, serviceName, address string, port int) error {
	key := d.keyOf(serviceName, address, port)
	resp, err := d.client.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("etcd 查询失败: %w", err)
	}
	if len(resp.Kvs) == 0 {
		return ErrNotRegistered
	}
	if _, err := d.client.Delete(ctx, key); err != nil {
		return fmt.Errorf("etcd 注销失败: %w", err)
	}
	d.stopLease(key)
	d.lkg.RemoveInstance(serviceName, address, port)
	return nil
}

// stopLease 停止 key 对应的 keepalive 并撤销 lease（如有）。
func (d *EtcdDiscovery) stopLease(key string) {
	d.mu.Lock()
	cancel, hasCancel := d.kaCancels[key]
	lease, hasLease := d.leases[key]
	delete(d.kaCancels, key)
	delete(d.leases, key)
	d.mu.Unlock()
	if hasCancel {
		cancel()
	}
	if hasLease {
		if _, rerr := d.client.Revoke(context.Background(), lease); rerr != nil {
			logx.Warn(context.Background(), "etcd 撤销租约失败", "lease", lease, "error", rerr.Error())
		}
	}
}

// List 列出健康实例（稳定排序）。RPC 失败/超时回退 last-known-good。
func (d *EtcdDiscovery) List(ctx context.Context, serviceName string) ([]Service, error) {
	qctx := ctx
	var cancel context.CancelFunc
	if d.listTimeout > 0 {
		qctx, cancel = context.WithTimeout(ctx, d.listTimeout)
		defer cancel()
	}
	resp, err := d.client.Get(qctx, d.prefixOf(serviceName), clientv3.WithPrefix())
	if err != nil {
		if snap, ok := d.lkg.Fallback(serviceName); ok {
			d.listFallbacks.Add(1)
			logx.Warn(ctx, "服务发现 etcd List 失败，回退 last-known-good",
				"service", serviceName, "error", err.Error())
			return snap, nil
		}
		return nil, fmt.Errorf("etcd List 失败: %w", err)
	}
	out := make([]Service, 0, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		var rec etcdRecord
		if err := json.Unmarshal(kv.Value, &rec); err != nil {
			continue // 单条脏数据不拖垮整个发现面
		}
		if rec.Name != serviceName || !rec.Healthy {
			continue
		}
		id := rec.ID
		if id == "" {
			id = instanceID(rec.Addr, rec.Port)
		}
		out = append(out, Service{
			ID:       id,
			Name:     rec.Name,
			Addr:     rec.Addr,
			Port:     rec.Port,
			Metadata: cloneMeta(rec.Metadata),
			Healthy:  true,
		})
	}
	sortSnapshot(out)
	d.lkg.Observe(serviceName, out)
	return out, nil
}

// MarkHealthy 更新实例健康状态（重写记录 JSON）；不存在返回 ErrNotRegistered。
func (d *EtcdDiscovery) MarkHealthy(ctx context.Context, serviceName, address string, port int, healthy bool) error {
	key := d.keyOf(serviceName, address, port)
	resp, err := d.client.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("etcd 查询失败: %w", err)
	}
	if len(resp.Kvs) == 0 {
		return ErrNotRegistered
	}
	var rec etcdRecord
	if err := json.Unmarshal(resp.Kvs[0].Value, &rec); err != nil {
		return fmt.Errorf("etcd 注册记录损坏: %w", err)
	}
	rec.Healthy = healthy
	val, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("实例记录序列化失败: %w", err)
	}
	d.mu.Lock()
	leaseID, hasLease := d.leases[key]
	d.mu.Unlock()
	var opts []clientv3.OpOption
	if hasLease {
		opts = append(opts, clientv3.WithLease(leaseID))
	}
	if _, err := d.client.Put(ctx, key, string(val), opts...); err != nil {
		return fmt.Errorf("etcd 健康标记写入失败: %w", err)
	}
	if !healthy {
		d.lkg.RemoveInstance(serviceName, address, port)
	}
	return nil
}

// Watch 订阅实例变更：订阅即推全量快照，变更后推全量快照；ctx 取消关闭 channel。
// 后端不可用时以指数退避+抖动重连（channel 不关闭），恢复后推全量快照。
func (d *EtcdDiscovery) Watch(ctx context.Context, serviceName string) (<-chan []Service, error) {
	out := make(chan []Service, 8)
	go d.watchLoop(ctx, serviceName, out)
	return out, nil
}

func (d *EtcdDiscovery) watchLoop(ctx context.Context, serviceName string, out chan<- []Service) {
	defer close(out)
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		// 每次（重）连先推全量快照：首连给当前视图；重连后追平断线期间的变更。
		if snap, err := d.List(ctx, serviceName); err == nil {
			if !pushSnapshot(ctx, out, snap) {
				return
			}
		} else if ctx.Err() != nil {
			return
		} else {
			logx.Warn(ctx, "etcd Watch 初始快照失败，退避后重试",
				"service", serviceName, "error", err.Error())
		}

		wctx, cancel := context.WithCancel(ctx)
		wch := d.client.Watch(wctx, d.prefixOf(serviceName), clientv3.WithPrefix())
		healthyStream := false
		for resp := range wch {
			if resp.Canceled || resp.Err() != nil {
				break
			}
			healthyStream = true
			if snap, err := d.List(ctx, serviceName); err == nil {
				if !pushSnapshot(ctx, out, snap) {
					cancel()
					return
				}
			}
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		d.reconnects.Add(1)
		if healthyStream {
			backoff = time.Second // 流曾健康，重置退避
		}
		wait := backoffWithJitter(backoff, etcdDefaultMaxBackoff)
		logx.Warn(ctx, "etcd Watch 连接中断，退避后重连",
			"service", serviceName, "wait", wait.String(), "reconnects", d.reconnects.Load())
		if !sleepCtx(ctx, wait) {
			return
		}
		backoff *= 2
		if backoff > etcdDefaultMaxBackoff {
			backoff = etcdDefaultMaxBackoff
		}
	}
}
