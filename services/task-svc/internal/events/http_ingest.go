package events

// http_ingest.go — SSEBridge / AuditSink 的生产实现：把 task-svc 的事件回灌控制面。
//
// 背景（TD-60 #4 方案 A）：
//   - task-svc 成为任务归属侧权威后，前端仍订阅控制面 /api/v1/events/stream，
//     审计仍落在控制面同一条审计链；本实现就是两侧之间的受信通道。
//   - 目标端点：控制面 /internal/v1/events/ingest 与 /internal/v1/audit/ingest，
//     用 pkg/auth 服务令牌（HS256，与 JWT_SECRET 同源）鉴权。
//
// 为什么带队列而不是直接同步 POST：
//   - SSEBridge 的契约是"非阻塞"（见 ssebridge.go）：任务状态推送不能因为
//     控制面慢而拖慢任务主路径；
//   - 但审计比 SSE 重要得多，不能按"慢消费者丢弃"处理：
//     两条独立队列——SSE 满则丢并告警，审计满则回退到日志 sink（留痕不消失），
//     审计 worker 失败会重试一次。
//   - Close 会冲刷队列（优雅停机时由 main defer 调用），尽力把在手事件送出去。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/pkg/auth"
)

const (
	httpIngestSSEQueueSize   = 1024
	httpIngestAuditQueueSize = 4096
	httpIngestTimeout        = 3 * time.Second
	httpIngestPermEvents     = "events:ingest"
	httpIngestPermAudit      = "audit:ingest"
	httpIngestPermHighRisk   = "audit:highrisk"
)

// httpIngestItem 是队列中的一个待发送请求。
type httpIngestItem struct {
	path    string
	payload []byte
}

// HTTPIngest 同时实现 SSEBridge 与 AuditSink。
//
// 构造后立即启动两个后台 worker；不使用时必须调用 Close 以免 goroutine 泄漏。
type HTTPIngest struct {
	baseURL   string
	serviceID string
	secret    string
	client    *http.Client

	sseQ   chan httpIngestItem
	auditQ chan httpIngestItem

	closeOnce sync.Once
	closeMu   sync.RWMutex // 保护 closed 与通道关闭，防止 enqueue 撞上 close 的 send-on-closed panic
	closed    atomic.Bool
	wg        sync.WaitGroup

	// fallback 在审计队列溢出/关闭后兜底：宁可写日志，也不能静默丢审计。
	fallback AuditSink
}

// NewHTTPIngest 构造回灌客户端。baseURL 形如 "http://controlplane:8080"
// （不带路径前缀）。secret 为 HS256 共享密钥，空值直接报错——
// 配置了回灌却没有密钥，等于要么匿名发送（不可接受），要么静默不发送（更难发现）。
func NewHTTPIngest(baseURL, secret, serviceID string) (*HTTPIngest, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return nil, fmt.Errorf("events: 回灌地址为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("events: 回灌地址非法: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("events: 回灌地址必须是 http(s)，当前 %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("events: 回灌地址缺少主机名: %q", raw)
	}
	if strings.TrimSpace(secret) == "" {
		return nil, fmt.Errorf("events: 服务令牌密钥为空（配置了回灌就必须能签发令牌）")
	}
	if strings.TrimSpace(serviceID) == "" {
		serviceID = "task-svc"
	}
	h := &HTTPIngest{
		baseURL:   strings.TrimRight(raw, "/"),
		serviceID: serviceID,
		secret:    secret,
		client:    &http.Client{Timeout: httpIngestTimeout},
		sseQ:      make(chan httpIngestItem, httpIngestSSEQueueSize),
		auditQ:    make(chan httpIngestItem, httpIngestAuditQueueSize),
		fallback:  LogAuditSink{},
	}
	h.wg.Add(2)
	go h.worker(h.sseQ, false)
	go h.worker(h.auditQ, true)
	return h, nil
}

// Forward 实现 SSEBridge：非阻塞入队，队列满则丢弃并告警（与 controlplane
// publishEvent 对慢消费者的取舍一致：保广播延迟，弃个别事件）。
func (h *HTTPIngest) Forward(ctx context.Context, typ string, tenantID string, data interface{}) {
	payload, err := json.Marshal(map[string]interface{}{
		"type":     typ,
		"tenantID": tenantID,
		"data":     data,
	})
	if err != nil {
		logx.Warn(ctx, "[http-ingest] SSE 事件序列化失败，已丢弃",
			"service", "task-svc", "type", typ, "tenantID", tenantID, "err", err.Error())
		return
	}
	h.enqueue(ctx, h.sseQ, httpIngestItem{path: "/internal/v1/events/ingest", payload: payload}, nil)
}

// Audit 实现 AuditSink：入队失败时回退到日志 sink，保证"审计不静默消失"。
func (h *HTTPIngest) Audit(e AuditEvent) {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	payload, err := json.Marshal(e)
	if err != nil {
		logx.Warn(context.Background(), "[http-ingest] 审计事件序列化失败，改走日志 sink",
			"service", "task-svc", "action", e.Action, "err", err.Error())
		h.fallback.Audit(e)
		return
	}
	fallback := func() { h.fallback.Audit(e) }
	h.enqueue(context.Background(), h.auditQ, httpIngestItem{path: "/internal/v1/audit/ingest", payload: payload}, fallback)
}

// enqueue 非阻塞投递；队列关闭或满时调用 onDrop（nil 表示只打日志）。
// 读取端持 RLock：Close 关闭通道前会拿写锁，从而与 send 互斥——
// 只靠 closed 标志检查无法消除"检查后、send 前被关闭"的窗口。
func (h *HTTPIngest) enqueue(ctx context.Context, q chan httpIngestItem, it httpIngestItem, onDrop func()) {
	h.closeMu.RLock()
	if h.closed.Load() {
		h.closeMu.RUnlock()
		h.drop(ctx, it, onDrop, "客户端已关闭")
		return
	}
	select {
	case q <- it:
		h.closeMu.RUnlock()
		return
	default:
		h.closeMu.RUnlock()
		h.drop(ctx, it, onDrop, "队列已满")
	}
}

func (h *HTTPIngest) drop(ctx context.Context, it httpIngestItem, onDrop func(), reason string) {
	logx.Warn(ctx, "[http-ingest] 回灌事件未发送，已降级",
		"service", "task-svc", "path", it.path, "reason", reason)
	if onDrop != nil {
		onDrop()
	}
}

// worker 顺序消费队列。retry=true 时对非 2xx/网络错误再试一次——
// 只给审计用：一次瞬时抖动不值得丢一条审计，但无限重试会把停机期间的队列拖死。
func (h *HTTPIngest) worker(q chan httpIngestItem, retry bool) {
	defer h.wg.Done()
	for it := range q {
		err := h.post(it)
		if err != nil && retry {
			time.Sleep(200 * time.Millisecond)
			err = h.post(it)
		}
		if err != nil {
			logx.Warn(context.Background(), "[http-ingest] 回灌失败",
				"service", "task-svc", "path", it.path, "err", err.Error())
		}
	}
}

// post 发送一条回灌请求。令牌每次现签：HS256 签名开销可忽略，
// 换来的是长驻进程不会拿着已过期令牌反复 401。
func (h *HTTPIngest) post(it httpIngestItem) error {
	token, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID:   h.serviceID,
		ServiceName: h.serviceID,
		Permissions: []string{httpIngestPermEvents, httpIngestPermAudit, httpIngestPermHighRisk},
	}, h.secret)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, h.baseURL+it.path, bytes.NewReader(it.payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10)); err != nil {
			logx.Debug(context.Background(), "HTTPIngest: 排空响应体失败（连接复用受影响，非业务故障）", "err", err.Error())
		}
		return nil
	}
	snippet, readErr := io.ReadAll(io.LimitReader(resp.Body, 256))
	if readErr != nil {
		logx.Debug(context.Background(), "HTTPIngest: 读取审计回灌响应体失败（不影响已写入的审计记录）", "err", readErr.Error())
	}
	return fmt.Errorf("status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(snippet)))
}

// Close 停止接收新事件并等待在手事件发完（带超时上限，避免停机被网络拖死）。
func (h *HTTPIngest) Close() error {
	h.closeOnce.Do(func() {
		h.closeMu.Lock()
		h.closed.Store(true)
		close(h.sseQ)
		close(h.auditQ)
		h.closeMu.Unlock()
	})
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-time.After(httpIngestTimeout):
		// worker 自身有 3s/请求的超时，这里再兜一层：超过一个请求周期仍未排空，
		// 说明网络确实不可达，直接返回，剩余事件按"未发送"处理（审计已在队列里
		// 无法回退到日志，只能依赖控制面侧的重放/告警）。
		return fmt.Errorf("events: 回灌队列未在 %s 内排空", httpIngestTimeout)
	}
}
