// internal_ingest_test.go — 服务间回灌端点（/internal/v1/{events,audit}/ingest）的鉴权与语义测试。
//
// 覆盖：
//   - 缺少 secret ⇒ 503（fail-closed，不能变成匿名监听口）
//   - 无令牌/错密钥 ⇒ 401
//   - 权限不足 ⇒ 403（events:ingest / audit:ingest / audit:highrisk）
//   - 事件类型白名单、租户交叉校验 ⇒ 400/403
//   - 成功事件 ⇒ 202 且进入本站 SSE 广播
//   - 成功审计 ⇒ 201 且进入同一条审计存储；HighRisk 需权限、长字段按字符截断
package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/pkg/auth"
)

const ingestTestSecret = "0123456789abcdef0123456789abcdef"

func newIngestTestServer(secret string) *Server {
	s := &Server{
		store: store.NewMemoryStore(),
		cfg:   &config.Config{},
	}
	if secret != "" {
		s.cfg.JWTSecret = secret
		s.jwtSecret = []byte(secret)
	}
	return s
}

func ingestTestMux(s *Server) *http.ServeMux {
	mux := http.NewServeMux()
	s.registerInternalIngest(mux)
	return mux
}

func ingestToken(t *testing.T, secret string, perms ...string) string {
	t.Helper()
	tok, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID:   "task-svc",
		ServiceName: "task-svc",
		Permissions: perms,
	}, secret)
	if err != nil {
		t.Fatalf("GenerateServiceToken: %v", err)
	}
	return tok
}

func postIngest(t *testing.T, mux *http.ServeMux, path, token string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestInternalIngest_DisabledWithoutSecret(t *testing.T) {
	s := newIngestTestServer("")
	rec := postIngest(t, ingestTestMux(s), "/internal/v1/events/ingest", "",
		map[string]interface{}{"type": "task_status", "tenantID": "t1"})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503（无 secret 必须 fail-closed）", rec.Code)
	}
}

func TestInternalIngest_RejectsMissingAndWrongToken(t *testing.T) {
	s := newIngestTestServer(ingestTestSecret)
	mux := ingestTestMux(s)
	body := map[string]interface{}{"type": "task_status", "tenantID": "t1", "data": map[string]string{"taskID": "x"}}

	if rec := postIngest(t, mux, "/internal/v1/events/ingest", "", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("无令牌 status=%d, want 401", rec.Code)
	}
	wrong := ingestToken(t, "another-secret-0123456789abcdef0123", "events:ingest")
	if rec := postIngest(t, mux, "/internal/v1/events/ingest", wrong, body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("错密钥 status=%d, want 401", rec.Code)
	}
}

func TestInternalIngest_RequiresPermission(t *testing.T) {
	s := newIngestTestServer(ingestTestSecret)
	mux := ingestTestMux(s)
	// 令牌有效但只带审计权限，不能写事件。
	tok := ingestToken(t, ingestTestSecret, "audit:ingest")
	rec := postIngest(t, mux, "/internal/v1/events/ingest", tok,
		map[string]interface{}{"type": "task_status", "tenantID": "t1"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d, want 403（缺 events:ingest）", rec.Code)
	}
}

func TestInternalIngest_EventValidation(t *testing.T) {
	s := newIngestTestServer(ingestTestSecret)
	mux := ingestTestMux(s)
	tok := ingestToken(t, ingestTestSecret, "events:ingest")

	cases := []struct {
		name string
		body map[string]interface{}
		want int
	}{
		{"未知类型", map[string]interface{}{"type": "evil_event", "tenantID": "t1"}, http.StatusBadRequest},
		{"缺租户", map[string]interface{}{"type": "task_status"}, http.StatusBadRequest},
		{"未知字段", map[string]interface{}{"type": "task_status", "tenantID": "t1", "extra": 1}, http.StatusBadRequest},
	}
	for _, c := range cases {
		if rec := postIngest(t, mux, "/internal/v1/events/ingest", tok, c.body); rec.Code != c.want {
			t.Fatalf("%s: status=%d, want %d, body=%s", c.name, rec.Code, c.want, rec.Body.String())
		}
	}
}

func TestInternalIngest_TenantScopedTokenCannotWriteOtherTenant(t *testing.T) {
	s := newIngestTestServer(ingestTestSecret)
	// 租户级服务令牌（claims.TenantID=t1）替 t2 发事件 ⇒ 403。
	tok, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID: "task-svc", TenantID: "t1", Permissions: []string{"events:ingest"},
	}, ingestTestSecret)
	if err != nil {
		t.Fatalf("GenerateServiceToken: %v", err)
	}
	rec := postIngest(t, ingestTestMux(s), "/internal/v1/events/ingest", tok,
		map[string]interface{}{"type": "task_status", "tenantID": "t2"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d, want 403（跨租户伪造）", rec.Code)
	}
}

func TestInternalIngest_EventPublishedToSSESubscribers(t *testing.T) {
	s := newIngestTestServer(ingestTestSecret)
	ch := make(chan SSEEvent, 4)
	s.eventMu.Lock()
	if s.eventSubs == nil {
		s.eventSubs = make(map[chan SSEEvent]struct{})
	}
	s.eventSubs[ch] = struct{}{}
	s.eventMu.Unlock()
	defer func() {
		s.eventMu.Lock()
		delete(s.eventSubs, ch)
		s.eventMu.Unlock()
	}()

	tok := ingestToken(t, ingestTestSecret, "events:ingest")
	rec := postIngest(t, ingestTestMux(s), "/internal/v1/events/ingest", tok, map[string]interface{}{
		"type": "task_status", "tenantID": "t1",
		"data": map[string]string{"taskID": "task-1", "status": "running"},
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d, body=%s", rec.Code, rec.Body.String())
	}

	select {
	case ev := <-ch:
		if ev.Type != "task_status" || ev.TenantID != "t1" {
			t.Fatalf("event=%+v", ev)
		}
		m, ok := ev.Data.(map[string]interface{})
		if !ok || m["taskID"] != "task-1" {
			t.Fatalf("data=%#v", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("订阅者未收到回灌事件")
	}
}

func TestInternalIngest_AuditPersistsToSameChain(t *testing.T) {
	s := newIngestTestServer(ingestTestSecret)
	tok := ingestToken(t, ingestTestSecret, "audit:ingest", "audit:highrisk")

	rec := postIngest(t, ingestTestMux(s), "/internal/v1/audit/ingest", tok, proto.AuditEvent{
		TenantID: "t1", UserID: "u1", Action: "create_task", Target: "task-9",
		Detail: "from task-svc", HighRisk: true, TraceID: "trace-1",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d, body=%s", rec.Code, rec.Body.String())
	}
	audits := s.store.Audits(context.Background())
	if len(audits) != 1 {
		t.Fatalf("audits=%d, want 1", len(audits))
	}
	got := audits[0]
	if got.TenantID != "t1" || got.Action != "create_task" || got.Target != "task-9" || !got.HighRisk {
		t.Fatalf("audit=%+v", got)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("CreatedAt 未补零值")
	}
}

func TestInternalIngest_AuditHighRiskNeedsPermission(t *testing.T) {
	s := newIngestTestServer(ingestTestSecret)
	tok := ingestToken(t, ingestTestSecret, "audit:ingest")
	rec := postIngest(t, ingestTestMux(s), "/internal/v1/audit/ingest", tok, proto.AuditEvent{
		TenantID: "t1", Action: "create_task", HighRisk: true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d", rec.Code)
	}
	audits := s.store.Audits(context.Background())
	if len(audits) != 1 {
		t.Fatalf("audits=%d", len(audits))
	}
	if audits[0].HighRisk {
		t.Fatal("缺 audit:highrisk 时不应允许远端把记录标成高危")
	}
}

func TestInternalIngest_AuditValidationAndTruncation(t *testing.T) {
	s := newIngestTestServer(ingestTestSecret)
	mux := ingestTestMux(s)
	tok := ingestToken(t, ingestTestSecret, "audit:ingest")

	if rec := postIngest(t, mux, "/internal/v1/audit/ingest", tok, proto.AuditEvent{TenantID: "t1"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 action status=%d, want 400", rec.Code)
	}
	if rec := postIngest(t, mux, "/internal/v1/audit/ingest", tok, proto.AuditEvent{Action: "x"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("缺租户 status=%d, want 400", rec.Code)
	}

	// 中文长 detail：截断必须按字符，不能切出半个汉字。
	long := strings.Repeat("审计", maxAuditDetailLen)
	rec := postIngest(t, mux, "/internal/v1/audit/ingest", tok, proto.AuditEvent{
		TenantID: "t1", Action: "x", Detail: long,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d, body=%s", rec.Code, rec.Body.String())
	}
	audits := s.store.Audits(context.Background())
	if len(audits) != 1 {
		t.Fatalf("audits=%d", len(audits))
	}
	if !strings.HasSuffix(audits[0].Detail, "…[truncated]") {
		t.Fatalf("detail 未截断: 尾部=%q", audits[0].Detail[len(audits[0].Detail)-12:])
	}
	if !utf8Valid(audits[0].Detail) {
		t.Fatal("截断后不是合法 UTF-8")
	}
}

// utf8Valid 避免测试文件额外引入 unicode/utf8 只为一个断言点。
func utf8Valid(s string) bool {
	for _, r := range s {
		if r == '\uFFFD' {
			return false
		}
	}
	return true
}
