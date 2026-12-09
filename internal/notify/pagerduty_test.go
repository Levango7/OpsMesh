// pagerduty_test.go PagerDuty 统一渠道单测。
//
// 覆盖：
//   - 信封构造（routing_key / event_action / dedup_key / payload 各字段）
//   - 鉴权方式（Events API v2 走信封内 routing_key，无 HMAC 加签分支）
//   - 重试路径（SendWithRetry：临时失败后重试成功 / 重试耗尽报错）
//   - 去重路径（Notifier + Deduplicator：相同消息只推送一次；
//     信封级 dedup_key 稳定性）
//   - 空 URL / 空 routing_key / nil msg 静默跳过
package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pagerDutyCapture 记录收到的 PagerDuty 请求。
type pagerDutyCapture struct {
	mu     sync.Mutex
	bodies []string
}

func (c *pagerDutyCapture) add(body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bodies = append(c.bodies, body)
}

func (c *pagerDutyCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.bodies)
}

func (c *pagerDutyCapture) body(i int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bodies[i]
}

// startMockPagerDuty 启动 mock PagerDuty Events API 端点。
// status 决定每次响应状态码；capture 记录收到的 body。
func startMockPagerDuty(t *testing.T, status int, capture *pagerDutyCapture) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		b, _ := io.ReadAll(r.Body)
		capture.add(string(b))
		w.WriteHeader(status)
	}))
	return srv
}

// parsePagerDutyEnvelope 解析收到的信封为 map。
func parsePagerDutyEnvelope(t *testing.T, body string) map[string]interface{} {
	t.Helper()
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("json decode: %v\nbody: %s", err, body)
	}
	return parsed
}

// TestPagerDutyChannel_Send 验证 Events API v2 信封构造与 202 成功路径。
func TestPagerDutyChannel_Send(t *testing.T) {
	capture := &pagerDutyCapture{}
	srv := startMockPagerDuty(t, http.StatusAccepted, capture)
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "routing-key-123")
	msg := &Message{
		Title:     "[OpsMesh 告警][critical] dev-1",
		Body:      "CPU 使用率 95%",
		Format:    "markdown",
		Severity:  "critical",
		Source:    "dev-1",
		Timestamp: time.Date(2026, 8, 11, 12, 0, 0, 0, time.UTC),
	}
	if err := ch.Send(msg); err != nil {
		t.Fatalf("Send err = %v", err)
	}
	if capture.count() != 1 {
		t.Fatalf("requests = %d, want 1", capture.count())
	}
	env := parsePagerDutyEnvelope(t, capture.body(0))
	if env["routing_key"] != "routing-key-123" {
		t.Fatalf("routing_key = %v, want routing-key-123", env["routing_key"])
	}
	if env["event_action"] != "trigger" {
		t.Fatalf("event_action = %v, want trigger", env["event_action"])
	}
	if env["event_type"] != nil {
		t.Fatalf("event_type 不应出现在 v2 信封（v2 字段名为 event_action）: %v", env["event_type"])
	}
	dedupKey, _ := env["dedup_key"].(string)
	if dedupKey == "" {
		t.Fatal("dedup_key 为空")
	}
	if dedupKey != messageHash(msg) {
		t.Fatalf("dedup_key = %s, want messageHash(%s)", dedupKey, messageHash(msg))
	}
	payload, ok := env["payload"].(map[string]interface{})
	if !ok {
		t.Fatal("payload missing")
	}
	if payload["summary"] != "[OpsMesh 告警][critical] dev-1" {
		t.Fatalf("summary = %v", payload["summary"])
	}
	if payload["source"] != "dev-1" {
		t.Fatalf("source = %v", payload["source"])
	}
	if payload["severity"] != "critical" {
		t.Fatalf("severity = %v, want critical", payload["severity"])
	}
	details, ok := payload["custom_details"].(map[string]interface{})
	if !ok {
		t.Fatal("custom_details missing")
	}
	if details["body"] != "CPU 使用率 95%" {
		t.Fatalf("custom_details.body = %v", details["body"])
	}
}

// TestPagerDutyChannel_Defaults 验证字段缺省时的默认值。
func TestPagerDutyChannel_Defaults(t *testing.T) {
	capture := &pagerDutyCapture{}
	srv := startMockPagerDuty(t, http.StatusOK, capture)
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "rk")
	msg := &Message{} // 全空字段
	if err := ch.Send(msg); err != nil {
		t.Fatalf("Send err = %v", err)
	}
	env := parsePagerDutyEnvelope(t, capture.body(0))
	payload, _ := env["payload"].(map[string]interface{})
	if payload["summary"] != "OpsMesh 通知" {
		t.Fatalf("summary = %v, want 默认 OpsMesh 通知", payload["summary"])
	}
	if payload["source"] != "OpsMesh" {
		t.Fatalf("source = %v, want 默认 OpsMesh", payload["source"])
	}
	if payload["severity"] != "info" {
		t.Fatalf("severity = %v, want 空级别默认 info", payload["severity"])
	}
	if _, exists := payload["custom_details"]; exists {
		t.Fatalf("空 Body 不应产生 custom_details: %v", payload["custom_details"])
	}
}

// TestPagerDutyChannel_SeverityMapping 验证级别映射到 PagerDuty 枚举。
func TestPagerDutyChannel_SeverityMapping(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"critical", "critical"},
		{"error", "error"},
		{"warning", "warning"},
		{"info", "info"},
		{"", "info"},           // 空=info（Message 字段语义）
		{"unknown", "warning"}, // 未知值兜底 warning
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			if got := pagerDutySeverity(c.in); got != c.want {
				t.Fatalf("pagerDutySeverity(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestPagerDutyChannel_DedupKeyStable 验证相同消息信封 dedup_key 稳定
// （PagerDuty 侧按 dedup_key 归并同一事故的基础）。
func TestPagerDutyChannel_DedupKeyStable(t *testing.T) {
	capture := &pagerDutyCapture{}
	srv := startMockPagerDuty(t, http.StatusOK, capture)
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "rk")
	msg := &Message{Title: "t", Body: "b", Severity: "critical", Source: "dev-1"}
	if err := ch.Send(msg); err != nil {
		t.Fatalf("first Send err = %v", err)
	}
	if err := ch.Send(msg); err != nil {
		t.Fatalf("second Send err = %v", err)
	}
	if capture.count() != 2 {
		t.Fatalf("requests = %d, want 2", capture.count())
	}
	first := parsePagerDutyEnvelope(t, capture.body(0))["dedup_key"]
	second := parsePagerDutyEnvelope(t, capture.body(1))["dedup_key"]
	if first != second {
		t.Fatalf("dedup_key 不稳定: %v vs %v", first, second)
	}
}

// TestPagerDutyChannel_NoSignature 验证 Events API v2 无请求签名：
// 鉴权凭据（routing_key）置于信封体内，不追加签名查询参数，也不带
// Authorization 头（与钉钉/飞书 HMAC 加签渠道区分）。
func TestPagerDutyChannel_NoSignature(t *testing.T) {
	capture := &pagerDutyCapture{}
	var gotAuth string
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotQuery = r.URL.RawQuery
		b, _ := io.ReadAll(r.Body)
		capture.add(string(b))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "rk")
	if err := ch.Send(&Message{Title: "x"}); err != nil {
		t.Fatalf("Send err = %v", err)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization 头不应存在（Events API v2 不签名）: %q", gotAuth)
	}
	if gotQuery != "" {
		t.Fatalf("URL 不应带签名查询参数: %q", gotQuery)
	}
	env := parsePagerDutyEnvelope(t, capture.body(0))
	if env["routing_key"] != "rk" {
		t.Fatalf("routing_key 应在信封体内: %v", env)
	}
}

// TestPagerDutyChannel_EmptyURL 验证空 URL 静默返回 nil（不发请求）。
func TestPagerDutyChannel_EmptyURL(t *testing.T) {
	capture := &pagerDutyCapture{}
	srv := startMockPagerDuty(t, http.StatusOK, capture)
	defer srv.Close()

	ch := NewPagerDutyChannel("", "rk")
	if err := ch.Send(&Message{Title: "x"}); err != nil {
		t.Fatalf("empty URL err = %v", err)
	}
	if capture.count() != 0 {
		t.Fatalf("requests = %d, want 0（空 URL 应静默跳过）", capture.count())
	}
}

// TestPagerDutyChannel_EmptyRoutingKey 验证空 routing_key（secret 角色）
// 静默返回 nil（不发请求）。
func TestPagerDutyChannel_EmptyRoutingKey(t *testing.T) {
	capture := &pagerDutyCapture{}
	srv := startMockPagerDuty(t, http.StatusOK, capture)
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "")
	if err := ch.Send(&Message{Title: "x"}); err != nil {
		t.Fatalf("empty routing key err = %v", err)
	}
	if capture.count() != 0 {
		t.Fatalf("requests = %d, want 0（空 routing_key 应静默跳过）", capture.count())
	}
}

// TestPagerDutyChannel_NilMsg 验证 nil msg 静默返回 nil。
func TestPagerDutyChannel_NilMsg(t *testing.T) {
	capture := &pagerDutyCapture{}
	srv := startMockPagerDuty(t, http.StatusOK, capture)
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "rk")
	if err := ch.Send(nil); err != nil {
		t.Fatalf("nil msg err = %v", err)
	}
	if capture.count() != 0 {
		t.Fatalf("requests = %d, want 0", capture.count())
	}
}

// TestPagerDutyChannel_HTTPError 验证非 2xx 响应返回错误。
func TestPagerDutyChannel_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "rk")
	if err := ch.Send(&Message{Title: "x"}); err == nil {
		t.Fatal("expected error for 500 response")
	}
}

// TestPagerDutyChannel_Retry 验证重试路径：前 2 次 500 后第 3 次 202 成功。
func TestPagerDutyChannel_Retry(t *testing.T) {
	capture := &pagerDutyCapture{}
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		capture.add(string(b))
		if atomic.AddInt32(&calls, 1) <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "rk")
	policy := &RetryPolicy{MaxAttempts: 3, Interval: time.Millisecond, Backoff: 2.0}
	if err := SendWithRetry(ch, &Message{Title: "x", Body: "y", Severity: "critical"}, policy); err != nil {
		t.Fatalf("SendWithRetry err = %v", err)
	}
	if capture.count() != 3 {
		t.Fatalf("requests = %d, want 3（首次 + 2 次重试）", capture.count())
	}
}

// TestPagerDutyChannel_RetryExhausted 验证重试耗尽后返回聚合错误。
func TestPagerDutyChannel_RetryExhausted(t *testing.T) {
	capture := &pagerDutyCapture{}
	srv := startMockPagerDuty(t, http.StatusInternalServerError, capture)
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "rk")
	policy := &RetryPolicy{MaxAttempts: 2, Interval: time.Millisecond, Backoff: 2.0}
	err := SendWithRetry(ch, &Message{Title: "x"}, policy)
	if err == nil {
		t.Fatal("expected error after max attempts")
	}
	if !strings.Contains(err.Error(), "after 2 attempts") {
		t.Fatalf("error should mention attempts: %v", err)
	}
	if capture.count() != 2 {
		t.Fatalf("requests = %d, want 2", capture.count())
	}
}

// TestPagerDutyChannel_Dedup 验证去重路径：Notifier 启用 Deduplicator 后，
// 相同消息第二次 Notify 被跳过，只推送一次。
func TestPagerDutyChannel_Dedup(t *testing.T) {
	capture := &pagerDutyCapture{}
	srv := startMockPagerDuty(t, http.StatusAccepted, capture)
	defer srv.Close()

	ch := NewPagerDutyChannel(srv.URL, "rk")
	n := NewNotifier(WithChannels(ch), WithDedup(5*time.Minute))
	msg := &Message{Title: "alert", Body: "CPU 95%", Severity: "critical"}

	if err := n.Notify(msg); err != nil {
		t.Fatalf("first Notify err = %v", err)
	}
	if err := n.Notify(msg); err != nil {
		t.Fatalf("second Notify err = %v", err)
	}
	if capture.count() != 1 {
		t.Fatalf("requests = %d, want 1（第二次应被去重）", capture.count())
	}
}

// TestPagerDutyChannel_Factory 验证渠道工厂能按 type=pagerduty
// 构造 PagerDutyChannel（配置驱动接入统一调度）。
func TestPagerDutyChannel_Factory(t *testing.T) {
	ch, err := NewChannel(ChannelConfig{Type: "pagerduty", WebhookURL: "https://events.pagerduty.com/v2/enqueue", RoutingKey: "rk"})
	if err != nil {
		t.Fatalf("NewChannel pagerduty err = %v", err)
	}
	if _, ok := ch.(*PagerDutyChannel); !ok {
		t.Fatalf("NewChannel pagerduty returned %T, want *PagerDutyChannel", ch)
	}

	ch2, err := NewChannelWithSecret(ChannelConfig{Type: "pagerduty", WebhookURL: "https://events.pagerduty.com/v2/enqueue", RoutingKey: "rk"}, nil)
	if err != nil {
		t.Fatalf("NewChannelWithSecret pagerduty err = %v", err)
	}
	if _, ok := ch2.(*PagerDutyChannel); !ok {
		t.Fatalf("NewChannelWithSecret pagerduty returned %T, want *PagerDutyChannel", ch2)
	}
}
