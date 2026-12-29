package controlplane

// server_batch_proxy_audit_test.go — D-1 代理独立审计（docs/audit-d1-batch-proxy-2026-12-28.md）
// 确认项的回归测试：
//   - L1：代理层把控制面 TaskMaxRetries 透传给 task-svc（batch-exec / batch 创建 / canary）；
//   - L3：全失败批次的本地回落记录在 task-svc 不可达时也可查（本地优先，不再被 502 挡住）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBatchProxy_ForwardsTaskMaxRetries(t *testing.T) {
	s, mux, fake := newBatchProxyEnv(t)
	s.cfg.TaskMaxRetries = 7

	check := func(name, path, body string) {
		t.Helper()
		rec := rfDo(t, mux, http.MethodPost, path, body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s = %d, want 201; body=%s", name, rec.Code, rec.Body.String())
		}
		call := fake.lastCall()
		var up struct {
			MaxRetries int `json:"maxRetries"`
		}
		if err := json.Unmarshal(call.Body, &up); err != nil {
			t.Fatalf("%s 上游 body 非 JSON: %v (%s)", name, err, call.Body)
		}
		if up.MaxRetries != 7 {
			t.Fatalf("%s 上游 maxRetries=%d, want 7（控制面 TaskMaxRetries 未透传）body=%s", name, up.MaxRetries, call.Body)
		}
	}

	check("batch-exec", "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-agent-1"],"taskType":"shell","command":"echo hi"}`)
	check("batch-create", "/api/v1/tasks/batch",
		`{"targets":["dev-agent-1"],"type":"shell","command":"echo hi"}`)
	check("canary", "/api/v1/tasks/canary",
		`{"deviceIDs":["dev-agent-1"],"command":"echo hi","strategy":"percentage","percentage":100}`)
}

func TestBatchStatusProxy_LocalFallbackSurvivesTaskSvcOutage(t *testing.T) {
	fake := newFakeBatchProxyTaskSvc()
	ts := httptest.NewServer(fake.handler())
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	t.Setenv("TASK_SVC_URL", ts.URL)
	s := rfServer(t, 0)
	s.cfg.TaskSvcGRPCAddr = "task-svc:50052"
	seedBatchProxyFixtures(t, s)
	mux := batchProxyMux(s)

	// 全失败批次只写本地回落记录，不调用上游。
	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-retired","dev-unmanaged"],"taskType":"shell","command":"echo hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("all-invalid batch-exec = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		BatchID string `json:"batchID"`
	}
	rfDecode(t, rec.Body.String(), &resp)
	if resp.BatchID == "" {
		t.Fatal("all-invalid batch 缺少 batchID")
	}

	// task-svc 停机（传输错误）后，本地回落记录仍应可查（此前会直接 502）。
	ts.Close()
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/batch/"+resp.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("task-svc 停机时本地回落批次应可查: code=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), resp.BatchID) {
		t.Fatalf("响应缺少 batchID %q: %s", resp.BatchID, rec.Body.String())
	}
}
