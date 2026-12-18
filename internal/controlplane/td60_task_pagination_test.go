// td60_task_pagination_test.go — TD-60 T-5：任务列表分页（代理根路由侧）。
//
// 契约：docs/td60-consistency-2026-11-17.md T-5 —— controlplane 本地
// GET /api/v1/tasks 的 page/pageSize opt-in 信封 {data,total,page,pageSize,hasMore}
// 必须在代理模式（TASK_SVC_PROXY_ENABLED=true）下同形可用；page 缺省保持裸数组。
// 参数非整数 ⇒ 400（与本地 B1 行为一致）；越界页 ⇒ 空切片 + hasMore=false。
// task-svc 侧同形实现与测试见 services/task-svc/internal/http/pagination.go。
package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc"

	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
)

// fakeListTaskClient 只实现 ListTasks 的假 TaskServiceClient（其余方法由内嵌接口承担，
// 分页测试只走根路由 GET，不会触达）。
type fakeListTaskClient struct {
	TaskServiceClient
	tasks []*taskv1.Task
}

func (f *fakeListTaskClient) ListTasks(ctx context.Context, req *taskv1.ListTasksRequest, opts ...grpc.CallOption) (*taskv1.ListTasksResponse, error) {
	return &taskv1.ListTasksResponse{Tasks: f.tasks}, nil
}

func (f *fakeListTaskClient) Close() error { return nil }

// newPaginationTestServer 构造代理模式 + 假 ListTasks 客户端（n 条任务）。
func newPaginationTestServer(t *testing.T, n int) (*Server, *http.ServeMux) {
	t.Helper()
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	s := rfServer(t, 1)
	s.cfg.TaskSvcGRPCAddr = "task-svc:50052" // 显式外部 task-svc，代理注册才生效
	tasks := make([]*taskv1.Task, 0, n)
	for i := 0; i < n; i++ {
		tasks = append(tasks, &taskv1.Task{
			TaskId:   fmt.Sprintf("pg-task-%d", i),
			AgentId:  "dev-rf-0",
			TenantId: rfTenant,
			Status:   "pending",
		})
	}
	s.taskServiceClient = &fakeListTaskClient{tasks: tasks}
	return s, rfMux(s)
}

// TestParseTaskProxyPage 参数解析矩阵（含越界/非法/仅 pageSize 的 B1 保留行为）。
func TestParseTaskProxyPage(t *testing.T) {
	mk := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	cases := []struct {
		name                string
		q                   url.Values
		wantPage, wantSize  int
		wantActive, wantBad bool
	}{
		{"no-params", mk(), 0, 0, false, false},
		{"only-pageSize-b1-bare-array", mk("pageSize", "5"), 0, 0, false, false},
		{"page-default-size", mk("page", "2"), 2, 20, true, false},
		{"page-and-size", mk("page", "2", "pageSize", "5"), 2, 5, true, false},
		{"page-zero-clamps-to-1", mk("page", "0"), 1, 20, true, false},
		{"page-negative-clamps-to-1", mk("page", "-3"), 1, 20, true, false},
		{"size-zero-defaults", mk("page", "1", "pageSize", "0"), 1, 20, true, false},
		{"size-over-max-clamps", mk("page", "1", "pageSize", "500"), 1, 200, true, false},
		{"page-huge-no-overflow", mk("page", "9223372036854775807", "pageSize", "200"), ((1 << 62) - 1) / 200, 200, true, false},
		{"page-not-int", mk("page", "abc"), 0, 0, true, true},
		{"size-not-int", mk("page", "1", "pageSize", "xyz"), 0, 0, true, true},
	}
	for _, tc := range cases {
		page, size, active, bad := parseTaskProxyPage(tc.q)
		if bad != tc.wantBad {
			t.Errorf("%s: invalid = %v, want %v", tc.name, bad, tc.wantBad)
			continue
		}
		if bad {
			continue
		}
		if active != tc.wantActive {
			t.Errorf("%s: active = %v, want %v", tc.name, active, tc.wantActive)
			continue
		}
		if active && (page != tc.wantPage || size != tc.wantSize) {
			t.Errorf("%s: got page=%d size=%d, want %d/%d", tc.name, page, size, tc.wantPage, tc.wantSize)
		}
	}
}

// TestTaskProxyRoot_PaginationEnvelope 经真实 mux 验证代理根路由的三种形态：
// 分页信封 / 裸数组（向后兼容）/ 越界页空切片。
func TestTaskProxyRoot_PaginationEnvelope(t *testing.T) {
	_, mux := newPaginationTestServer(t, 5)

	// page=2&pageSize=2 → 信封：total=5、本页 2 条、hasMore=true。
	rec := rfDo(t, mux, http.MethodGet, "/api/v1/tasks?page=2&pageSize=2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("page=2: got %d; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data     []json.RawMessage `json:"data"`
		Total    int               `json:"total"`
		Page     int               `json:"page"`
		PageSize int               `json:"pageSize"`
		HasMore  bool              `json:"hasMore"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v; body=%s", err, rec.Body.String())
	}
	if env.Total != 5 || env.Page != 2 || env.PageSize != 2 || !env.HasMore || len(env.Data) != 2 {
		t.Fatalf("envelope = total=%d page=%d size=%d hasMore=%v len(data)=%d",
			env.Total, env.Page, env.PageSize, env.HasMore, len(env.Data))
	}

	// 不传 page → 裸数组（向后兼容；响应必须以 '[' 开头，不是信封对象）。
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("bare list: got %d", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); !strings.HasPrefix(body, "[") {
		t.Fatalf("bare list 应为 JSON 数组（裸数组向后兼容），got: %.40s", body)
	}

	// 越界页 → data=[]、hasMore=false（JSON 序列化为 [] 而非 null）。
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks?page=9&pageSize=2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("over-range page: got %d; body=%s", rec.Code, rec.Body.String())
	}
	var over struct {
		Data    []string `json:"data"`
		Total   int      `json:"total"`
		HasMore bool     `json:"hasMore"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &over); err != nil {
		t.Fatalf("decode over-range: %v; body=%s", err, rec.Body.String())
	}
	if over.Total != 5 || over.HasMore || len(over.Data) != 0 {
		t.Fatalf("over-range = total=%d hasMore=%v data=%v, want total=5 false []", over.Total, over.HasMore, over.Data)
	}

	// 空 page 参数（?page=）→ 视为未传（裸数组，向后兼容）。
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks?page=", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("empty page param: got %d", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); !strings.HasPrefix(body, "[") {
		t.Fatalf("empty page param 应保持裸数组, got: %.40s", body)
	}
}

// TestTaskProxyRoot_PaginationInvalidParams 非整数 page/pageSize ⇒ 400（与本地 B1 一致）。
func TestTaskProxyRoot_PaginationInvalidParams(t *testing.T) {
	_, mux := newPaginationTestServer(t, 1)
	for _, q := range []string{"?page=abc", "?page=1&pageSize=xyz"} {
		rec := rfDo(t, mux, http.MethodGet, "/api/v1/tasks"+q, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400; body=%s", q, rec.Code, rec.Body.String())
		}
	}
}

// TestTaskProxyRoot_BareArrayTruncatedHeader 保留审计批次26的截断头契约：
// 裸数组形态下 >=2000 条仍打 X-Truncated（分页信封形态不需要该头——total 如实表达）。
func TestTaskProxyRoot_BareArrayTruncatedHeader(t *testing.T) {
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	s := rfServer(t, 1)
	s.cfg.TaskSvcGRPCAddr = "task-svc:50052"
	big := make([]*taskv1.Task, 2000)
	for i := range big {
		big[i] = &taskv1.Task{TaskId: fmt.Sprintf("tr-%d", i), TenantId: rfTenant, Status: "pending"}
	}
	s.taskServiceClient = &fakeListTaskClient{tasks: big}
	mux := rfMux(s)
	rec := rfDo(t, mux, http.MethodGet, "/api/v1/tasks", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("bare list: got %d", rec.Code)
	}
	if rec.Header().Get("X-Truncated") != "true" {
		t.Fatal("裸数组形态 2000 条必须打 X-Truncated=true（审计批次26 契约保留）")
	}
	// 分页形态不依赖该头。
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks?page=1&pageSize=100", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("paged list: got %d", rec.Code)
	}
	if rec.Header().Get("X-Truncated") == "true" {
		t.Fatal("分页信封形态不应打 X-Truncated（total/hasMore 已如实表达）")
	}
}
