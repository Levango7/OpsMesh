// td60_task_proxy_dlq_test.go — TD-60 T-3：代理模式 DLQ retry/purge 真实转发（撤 501）。
//
// 契约：docs/td60-consistency-2026-11-17.md T-3 —— 代理模式（TASK_SVC_PROXY_ENABLED=true）
// 下 POST /api/v1/tasks/{id}/retry 与 DELETE /api/v1/tasks/{id}/dead-letter 必须转发到
// task-svc 的真实实现（2026-12-17 已在 task-svc 接线），不再显式 501；DLQ 列表
// GET /api/v1/tasks/dead-letter 同批改为转发（本地 store 在切流后已停写，读它会显示陈旧死信）。
//
// 门禁对账：internal/gates/not_implemented_doc_gate_test.go 与 docs/api-reference.md
// 的 501 清单已同步摘除这两行（双向对账，少一侧都会红）。
package controlplane

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeTaskSvcGateway 模拟 task-svc REST 网关的 DLQ 面：记录 (method, path, tenant) 并回 200。
type fakeTaskSvcGateway struct {
	mu      sync.Mutex
	request []fakeTaskSvcRequest
}

type fakeTaskSvcRequest struct {
	Method, Path, RawQuery, Tenant string
}

func (f *fakeTaskSvcGateway) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.request = append(f.request, fakeTaskSvcRequest{
			Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery,
			Tenant: r.Header.Get("X-Tenant-ID"),
		})
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/retry"):
			// /api/v1/tasks/{id}/retry —— taskID 在倒数第二段（末段是动作名）。
			segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			id := segs[len(segs)-2]
			_, _ = w.Write([]byte(`{"status":"retry","taskID":"` + id + `"}`))
		case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/dead-letter"):
			// /api/v1/tasks/{id}/dead-letter —— 同上，taskID 在倒数第二段。
			segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			id := segs[len(segs)-2]
			_, _ = w.Write([]byte(`{"status":"purged","taskID":"` + id + `"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/dead-letter":
			_, _ = w.Write([]byte(`{"data":[],"total":0,"page":1,"pageSize":20,"hasMore":false}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	})
}

func (f *fakeTaskSvcGateway) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.request)
}

func (f *fakeTaskSvcGateway) last() fakeTaskSvcRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.request[len(f.request)-1]
}

// newDLQProxyTestServer 构造代理模式 + 假 task-svc HTTP 网关（TASK_SVC_URL 指向它）。
func newDLQProxyTestServer(t *testing.T) (*Server, *http.ServeMux, *fakeTaskSvcGateway) {
	t.Helper()
	gw := &fakeTaskSvcGateway{}
	ts := httptest.NewServer(gw.handler())
	t.Cleanup(ts.Close)
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	t.Setenv("TASK_SVC_URL", ts.URL)
	s := rfServer(t, 1)
	s.cfg.TaskSvcGRPCAddr = "task-svc:50052"
	return s, rfMux(s), gw
}

// TestTaskProxy_DLQRetryForwardsToTaskSvc retry 走真实转发，撤掉 501。
func TestTaskProxy_DLQRetryForwardsToTaskSvc(t *testing.T) {
	_, mux, gw := newDLQProxyTestServer(t)
	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/tk-dlq-1/retry", "")
	if rec.Code == http.StatusNotImplemented {
		t.Fatal("代理模式 retry 不得再回 501（T-3：task-svc 已接线，假失败也是假）")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("retry = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Status string `json:"status"`
		TaskID string `json:"taskID"`
	}
	rfDecode(t, rec.Body.String(), &resp)
	if resp.Status != "retry" || resp.TaskID != "tk-dlq-1" {
		t.Fatalf("响应体与 task-svc 契约不符: %+v", resp)
	}
	if gw.count() != 1 {
		t.Fatalf("上游请求数 = %d, want 1", gw.count())
	}
	got := gw.last()
	if got.Method != http.MethodPost || got.Path != "/api/v1/tasks/tk-dlq-1/retry" {
		t.Fatalf("上游请求 = %s %s, want POST /api/v1/tasks/tk-dlq-1/retry", got.Method, got.Path)
	}
	if got.Tenant != rfTenant {
		t.Fatalf("X-Tenant-ID 未注入上游: %q", got.Tenant)
	}
}

// TestTaskProxy_DLQPurgeForwardsToTaskSvc purge 走真实转发，撤掉 501。
func TestTaskProxy_DLQPurgeForwardsToTaskSvc(t *testing.T) {
	_, mux, gw := newDLQProxyTestServer(t)
	rec := rfDo(t, mux, http.MethodDelete, "/api/v1/tasks/tk-dlq-2/dead-letter", "")
	if rec.Code == http.StatusNotImplemented {
		t.Fatal("代理模式 purge 不得再回 501（T-3：task-svc 已接线）")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("purge = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Status string `json:"status"`
		TaskID string `json:"taskID"`
	}
	rfDecode(t, rec.Body.String(), &resp)
	if resp.Status != "purged" || resp.TaskID != "tk-dlq-2" {
		t.Fatalf("响应体与 task-svc 契约不符: %+v", resp)
	}
	if got := gw.last(); got.Method != http.MethodDelete || got.Path != "/api/v1/tasks/tk-dlq-2/dead-letter" {
		t.Fatalf("上游请求 = %s %s", got.Method, got.Path)
	}
}

// TestTaskProxy_DLQListForwardsQuery DLQ 列表转发（查询串透传，分页参数到 task-svc）。
func TestTaskProxy_DLQListForwardsQuery(t *testing.T) {
	_, mux, gw := newDLQProxyTestServer(t)
	rec := rfDo(t, mux, http.MethodGet, "/api/v1/tasks/dead-letter?page=1&pageSize=10", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DLQ list = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Total int `json:"total"`
	}
	rfDecode(t, rec.Body.String(), &env)
	if env.Total != 0 {
		t.Fatalf("total = %d, want 0（假网关回空列表）", env.Total)
	}
	got := gw.last()
	if got.Path != "/api/v1/tasks/dead-letter" || !strings.Contains(got.RawQuery, "page=1") || !strings.Contains(got.RawQuery, "pageSize=10") {
		t.Fatalf("上游请求/查询串未透传: %s%s", got.Path, got.RawQuery)
	}
}

// TestTaskProxy_DLQUpstreamUnavailable 上游不可达 ⇒ 502（不假成功、不静默回落本地）。
func TestTaskProxy_DLQUpstreamUnavailable(t *testing.T) {
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	t.Setenv("TASK_SVC_URL", "http://127.0.0.1:1") // 无监听端口
	s := rfServer(t, 1)
	s.cfg.TaskSvcGRPCAddr = "task-svc:50052"
	mux := rfMux(s)
	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/tk-dlq-3/retry", "")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("上游不可达 retry = %d, want 502（writeTaskSvcError 口径）; body=%s", rec.Code, rec.Body.String())
	}
}

// TestTaskProxy_DLQUpstreamUnconfigured TASK_SVC_URL 非法 ⇒ 503（与聚合代理自环/配置错同口径，不假成功）。
func TestTaskProxy_DLQUpstreamUnconfigured(t *testing.T) {
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	t.Setenv("TASK_SVC_URL", "http://[::bad") // url.Parse 失败 → UpstreamBase nil
	s := rfServer(t, 1)
	s.cfg.TaskSvcGRPCAddr = "task-svc:50052"
	mux := rfMux(s)
	rec := rfDo(t, mux, http.MethodDelete, "/api/v1/tasks/tk-dlq-4/dead-letter", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("上游地址非法 purge = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
}

// TestTaskProxy_DLQNotRegisteredWithoutProxyFlag 总闸关闭（默认）⇒ 本地路径不变：
// retry/dead-letter 仍走本地 handleTaskRouting（本地 store 语义），不得被代理劫持。
func TestTaskProxy_DLQNotRegisteredWithoutProxyFlag(t *testing.T) {
	t.Setenv("TASK_SVC_PROXY_ENABLED", "false")
	s := rfServer(t, 1)
	mux := rfMux(s)
	// 本地路径：不存在的任务 retry → 404（本地 store 判定），而不是转发/501。
	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/tk-no-such/retry", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("默认模式 retry = %d, want 404（本地路径）; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Error string `json:"error"`
	}
	rfDecode(t, rec.Body.String(), &resp)
	if !strings.Contains(resp.Error, "dead letter task not found") {
		t.Fatalf("默认模式应走本地 handler（错误文案来自本地 store 判定）: %q", resp.Error)
	}
}
