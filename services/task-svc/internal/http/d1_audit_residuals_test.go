package http

// d1_audit_residuals_test.go — D-1 代理独立审计（docs/audit-d1-batch-proxy-2026-12-28.md）
// 确认项回归测试：
//   - M1：控制面代理透传的 X-User-Id 写入 createdBy / canary_exec 审计（仅无 token 身份时采信；
//     token 身份优先，头不得覆盖已认证身份）；
//   - L1：batch-exec / batch 创建 / canary 的 maxRetries 透传到创建的任务。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/pkg/auth"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

func doWithHeaders(t *testing.T, mux *http.ServeMux, tenant, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if tenant != "" {
		req.Header.Set("X-Tenant-ID", tenant)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestD1Audit_M1_ProxyUserIDHeaderFlowsToCreatedBy：无 token 的代理调用（控制面不转发
// Authorization）用 X-User-Id 头保留操作者归属：batch createdBy 与 canary createdBy 均非空。
func TestD1Audit_M1_ProxyUserIDHeaderFlowsToCreatedBy(t *testing.T) {
	mux, _ := newTD60Gateway(t)

	rec := doWithHeaders(t, mux, "t-audit", http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["agent-1"],"command":"echo hi"}`, map[string]string{"X-User-Id": "alice"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch-exec = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var execResp struct {
		BatchID string `json:"batchID"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &execResp); err != nil {
		t.Fatal(err)
	}
	rec = doWithHeaders(t, mux, "t-audit", http.MethodGet, "/api/v1/tasks/batch/"+execResp.BatchID, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"createdBy":"alice"`) {
		t.Fatalf("batch createdBy 未取到 X-User-Id：%s", rec.Body.String())
	}

	rec = doWithHeaders(t, mux, "t-audit", http.MethodPost, "/api/v1/tasks/canary",
		`{"deviceIDs":["agent-2"],"command":"echo hi","strategy":"label"}`, map[string]string{"X-User-Id": "bob"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("canary = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var canaryResp struct {
		CanaryID string `json:"canaryID"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &canaryResp); err != nil {
		t.Fatal(err)
	}
	rec = doWithHeaders(t, mux, "t-audit", http.MethodGet, "/api/v1/tasks/canary/"+canaryResp.CanaryID, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("canary status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"createdBy":"bob"`) {
		t.Fatalf("canary createdBy 未取到 X-User-Id：%s", rec.Body.String())
	}
}

// TestD1Audit_M1_TokenIdentityWinsOverHeader：有 token 身份时 ServiceID 优先，X-User-Id 头不得覆盖。
func TestD1Audit_M1_TokenIdentityWinsOverHeader(t *testing.T) {
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	const secret = "test-secret-audit-0123456789"
	g := NewGateway(svc, secret)
	token, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID: "svc-real", ServiceName: "svc", TenantID: "t-audit",
	}, secret)
	if err != nil {
		t.Fatalf("GenerateServiceToken: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch-exec",
		strings.NewReader(`{"deviceIDs":["agent-1"],"command":"echo hi"}`))
	req.Header.Set("X-Tenant-ID", "t-audit")
	req.Header.Set("X-User-Id", "spoofed-header")
	req.Header.Set("Authorization", "Bearer "+token)
	actx, err := g.extractAuth(req)
	if err != nil {
		t.Fatalf("extractAuth: %v", err)
	}
	if actx.UserID != "svc-real" {
		t.Fatalf("token 身份应优先于 X-User-Id 头：got %q, want svc-real", actx.UserID)
	}
}

// TestD1Audit_L1_MaxRetriesPropagatesToTasks：三条批量入口的 maxRetries 必须落到创建的任务上。
func TestD1Audit_L1_MaxRetriesPropagatesToTasks(t *testing.T) {
	mux, st := newTD60Gateway(t)

	// 1) batch-exec
	rec := td60Do(t, mux, "t-audit", http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["agent-1"],"command":"echo hi","maxRetries":7}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch-exec = %d; body=%s", rec.Code, rec.Body.String())
	}
	var execResp struct {
		Tasks []batchTaskItem `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &execResp); err != nil || len(execResp.Tasks) != 1 {
		t.Fatalf("batch-exec tasks 解析失败: %v %s", err, rec.Body.String())
	}
	if got := st.GetTask(execResp.Tasks[0].TaskID); got == nil || got.MaxRetries != 7 {
		t.Fatalf("batch-exec task MaxRetries=%v, want 7", got)
	}

	// 2) batch 创建（/api/v1/tasks/batch）
	rec = td60Do(t, mux, "t-audit", http.MethodPost, "/api/v1/tasks/batch",
		`{"targets":["agent-2"],"command":"echo hi","maxRetries":5}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch create = %d; body=%s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		Created []string `json:"created"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil || len(createResp.Created) != 1 {
		t.Fatalf("batch create 解析失败: %v %s", err, rec.Body.String())
	}
	if got := st.GetTask(createResp.Created[0]); got == nil || got.MaxRetries != 5 {
		t.Fatalf("batch create task MaxRetries=%v, want 5", got)
	}

	// 3) canary
	rec = td60Do(t, mux, "t-audit", http.MethodPost, "/api/v1/tasks/canary",
		`{"deviceIDs":["agent-3"],"command":"echo hi","strategy":"label","maxRetries":9}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("canary = %d; body=%s", rec.Code, rec.Body.String())
	}
	tasks, err := st.ListTasks("t-audit", "", "agent-3", 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("canary tasks=%d err=%v", len(tasks), err)
	}
	if tasks[0].MaxRetries != 9 {
		t.Fatalf("canary task MaxRetries=%d, want 9", tasks[0].MaxRetries)
	}
}
