package events

// http_ingest_test.go — 回灌客户端的行为测试：
//   - SSE/Audit 都能到达控制面端点，且带合法服务令牌与权限
//   - Close 会冲刷队列；关闭后再调用不会 panic
//   - 构造参数缺失时 fail-fast（地址/密钥）
import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Levango7/OpsMesh/pkg/auth"
)

const ingestTestSecret = "0123456789abcdef0123456789abcdef"

type ingestCapture struct {
	path      string
	token     string
	body      []byte
	contentTy string
}

func TestHTTPIngest_DeliversEventsAndAudits(t *testing.T) {
	var mu sync.Mutex
	var got []ingestCapture
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, ingestCapture{
			path:      r.URL.Path,
			token:     r.Header.Get("Authorization"),
			body:      body,
			contentTy: r.Header.Get("Content-Type"),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer ts.Close()

	h, err := NewHTTPIngest(ts.URL, ingestTestSecret, "task-svc")
	if err != nil {
		t.Fatalf("NewHTTPIngest: %v", err)
	}
	h.Forward(context.Background(), "task_status", "t1", map[string]string{"taskID": "task-1", "status": "done"})
	h.Audit(NewAuditEvent(context.Background(), "t1", "u1", "create_task", "task-1", "detail"))
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("收到 %d 个请求, want 2", len(got))
	}
	byPath := map[string]ingestCapture{}
	for _, c := range got {
		byPath[c.path] = c
		if c.contentTy != "application/json" {
			t.Fatalf("%s content-type=%q", c.path, c.contentTy)
		}
		tok := strings.TrimPrefix(c.token, "Bearer ")
		claims, err := auth.ValidateServiceToken(tok, ingestTestSecret)
		if err != nil {
			t.Fatalf("%s 令牌校验失败: %v", c.path, err)
		}
		if claims.ServiceID != "task-svc" {
			t.Fatalf("%s serviceID=%q", c.path, claims.ServiceID)
		}
		perm := map[string]bool{}
		for _, p := range claims.Permissions {
			perm[p] = true
		}
		if !perm["events:ingest"] || !perm["audit:ingest"] || !perm["audit:highrisk"] {
			t.Fatalf("%s 权限不全: %v", c.path, claims.Permissions)
		}
	}

	ev, ok := byPath["/internal/v1/events/ingest"]
	if !ok {
		t.Fatal("缺少事件回灌请求")
	}
	var env struct {
		Type     string                 `json:"type"`
		TenantID string                 `json:"tenantID"`
		Data     map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(ev.body, &env); err != nil {
		t.Fatalf("事件体解析: %v", err)
	}
	if env.Type != "task_status" || env.TenantID != "t1" || env.Data["taskID"] != "task-1" {
		t.Fatalf("事件体=%+v", env)
	}

	au, ok := byPath["/internal/v1/audit/ingest"]
	if !ok {
		t.Fatal("缺少审计回灌请求")
	}
	var audit AuditEvent
	if err := json.Unmarshal(au.body, &audit); err != nil {
		t.Fatalf("审计体解析: %v", err)
	}
	if audit.TenantID != "t1" || audit.Action != "create_task" || audit.CreatedAt.IsZero() {
		t.Fatalf("审计体=%+v", audit)
	}
}

func TestHTTPIngest_CloseIsIdempotentAndSafe(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer ts.Close()

	h, err := NewHTTPIngest(ts.URL, ingestTestSecret, "task-svc")
	if err != nil {
		t.Fatalf("NewHTTPIngest: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("第一次 Close: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("第二次 Close 应幂等: %v", err)
	}
	// 关闭后调用必须走"已关闭"分支而不是向已关闭 channel 发送（panic）。
	h.Forward(context.Background(), "task_status", "t1", map[string]string{"taskID": "late"})
	h.Audit(NewAuditEvent(context.Background(), "t1", "u1", "create_task", "late", ""))
}

func TestHTTPIngest_ConstructorValidation(t *testing.T) {
	if _, err := NewHTTPIngest("", ingestTestSecret, "task-svc"); err == nil {
		t.Fatal("空地址应报错")
	}
	if _, err := NewHTTPIngest("ftp://example.invalid", ingestTestSecret, "task-svc"); err == nil {
		t.Fatal("非 http(s) 应报错")
	}
	if _, err := NewHTTPIngest("http://example.invalid", "", "task-svc"); err == nil {
		t.Fatal("空密钥应报错")
	}
}

// 编译期确认 HTTPIngest 同时满足两个注入接口。
var (
	_ SSEBridge = (*HTTPIngest)(nil)
	_ AuditSink = (*HTTPIngest)(nil)
)
