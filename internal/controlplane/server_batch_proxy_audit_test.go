package controlplane

// server_batch_proxy_audit_test.go — D-1 代理独立审计（docs/audit-d1-batch-proxy-2026-12-28.md）
// 确认项的回归测试：
//   - L1：代理层把控制面 TaskMaxRetries 透传给 task-svc（batch-exec / batch 创建 / canary）；
//   - L2：displayDeviceIDs 透传 + 原始 deviceID 优先回显（同 agent 多设备时不靠反查猜）;
//   - L3：全失败批次的本地回落记录在 task-svc 不可达时也可查（本地优先，不再被 502 挡住）；
//   - Nit：batch-exec 代理成功路径刷新队列深度指标（对齐本地 handleBatchExec）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/metrics"
	"github.com/Levango7/OpsMesh/internal/proto"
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

// TestBatchProxy_L2_DisplayDeviceIDsForSameAgentMultiDevice：同一 agent 绑定多台设备时，
// batch-exec / canary 的创建与状态查询必须回显请求里的原始 deviceID，不能退化为
// agentDeviceLookup 的字典序最小设备（D-1 代理审计 L2）。
func TestBatchProxy_L2_DisplayDeviceIDsForSameAgentMultiDevice(t *testing.T) {
	s, mux, fake := newBatchProxyEnv(t)
	ctx := context.Background()
	// 补一个 agent-3 绑两台 managed 设备：dev-a-agent-3 字典序更小（反查默认会选它），
	// 请求故意用 dev-b-agent-3 暴露"靠反查猜"的歧义。
	if a := s.store.Register(ctx, &proto.AgentInfo{
		AgentID: "agent-3", Hostname: "host-agent-3", TenantID: rfTenant, Status: "online", Segment: "seg-rf",
	}); a == nil {
		t.Fatal("register agent-3 failed")
	}
	for _, dev := range []string{"dev-a-agent-3", "dev-b-agent-3"} {
		s.store.UpsertDevice(ctx, &proto.DeviceInfo{
			DeviceID: dev, Segment: "seg-rf", TenantID: rfTenant,
			AgentID: "agent-3", State: "online", Managed: true,
		})
	}

	// --- batch-exec：上游 deviceIDs=agentID，displayDeviceIDs=原始 deviceID ---
	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-b-agent-3"],"taskType":"shell","command":"echo hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch-exec = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		BatchID string          `json:"batchID"`
		Tasks   []batchTaskItem `json:"tasks"`
	}
	rfDecode(t, rec.Body.String(), &created)
	if len(created.Tasks) != 1 || created.Tasks[0].DeviceID != "dev-b-agent-3" {
		t.Fatalf("batch-exec 创建响应 deviceID 异常: %+v", created.Tasks)
	}
	var up struct {
		DeviceIDs        []string `json:"deviceIDs"`
		DisplayDeviceIDs []string `json:"displayDeviceIDs"`
	}
	if err := json.Unmarshal(fake.lastCall().Body, &up); err != nil {
		t.Fatalf("decode upstream batch-exec body: %v", err)
	}
	if strings.Join(up.DeviceIDs, ",") != "agent-3" ||
		strings.Join(up.DisplayDeviceIDs, ",") != "dev-b-agent-3" {
		t.Fatalf("上游 batch-exec 应带 deviceIDs=[agent-3] displayDeviceIDs=[dev-b-agent-3]: %+v", up)
	}
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/batch/"+created.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "dev-a-agent-3") {
		t.Fatalf("batch 状态回显错用了反查的字典序最小设备（L2 未修）: %s", body)
	}
	if strings.Contains(body, "displayDeviceID") {
		t.Fatalf("内部字段 displayDeviceID 不应外泄: %s", body)
	}
	var status struct {
		Tasks []batchTaskItem `json:"tasks"`
	}
	rfDecode(t, body, &status)
	if len(status.Tasks) != 1 || status.Tasks[0].DeviceID != "dev-b-agent-3" {
		t.Fatalf("batch 状态 deviceID 应为请求的 dev-b-agent-3: %+v", status.Tasks)
	}

	// --- canary：两阶段且同 agent 重复出现（FIFO 与 display 对齐）---
	rec = rfDo(t, mux, http.MethodPost, "/api/v1/tasks/canary",
		`{"deviceIDs":["dev-b-agent-3","dev-a-agent-3"],"command":"echo hi","strategy":"percentage","percentage":50}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("canary create = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var canary struct {
		CanaryID string `json:"canaryID"`
		Phases   []struct {
			Phase            int      `json:"phase"`
			DeviceIDs        []string `json:"deviceIDs"`
			DisplayDeviceIDs []string `json:"displayDeviceIDs"`
		} `json:"phases"`
	}
	rfDecode(t, rec.Body.String(), &canary)
	if len(canary.Phases) != 2 {
		t.Fatalf("canary phases = %d, want 2: %+v", len(canary.Phases), canary.Phases)
	}
	if strings.Join(canary.Phases[0].DeviceIDs, ",") != "dev-b-agent-3" ||
		strings.Join(canary.Phases[1].DeviceIDs, ",") != "dev-a-agent-3" {
		t.Fatalf("canary 创建响应 deviceIDs 未按请求回显: %+v", canary.Phases)
	}
	if strings.Contains(rec.Body.String(), "displayDeviceIDs") {
		t.Fatalf("canary 创建响应不应外泄 displayDeviceIDs: %s", rec.Body.String())
	}
	if err := json.Unmarshal(fake.lastCall().Body, &up); err != nil {
		t.Fatalf("decode upstream canary body: %v", err)
	}
	if strings.Join(up.DeviceIDs, ",") != "agent-3,agent-3" ||
		strings.Join(up.DisplayDeviceIDs, ",") != "dev-b-agent-3,dev-a-agent-3" {
		t.Fatalf("上游 canary 应带 deviceIDs=[agent-3,agent-3] displayDeviceIDs=[dev-b-agent-3,dev-a-agent-3]: %+v", up)
	}
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/canary/"+canary.CanaryID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("canary status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	cbody := rec.Body.String()
	if strings.Contains(cbody, "displayDeviceIDs") || strings.Contains(cbody, "displayDeviceID") {
		t.Fatalf("canary 状态响应不应外泄内部 display 字段: %s", cbody)
	}
	var cstatus struct {
		Phases []struct {
			DeviceIDs []string `json:"deviceIDs"`
			Tasks     []struct {
				DeviceID string `json:"deviceID"`
			} `json:"tasks"`
		} `json:"phases"`
	}
	rfDecode(t, cbody, &cstatus)
	if len(cstatus.Phases) != 2 ||
		strings.Join(cstatus.Phases[0].DeviceIDs, ",") != "dev-b-agent-3" ||
		strings.Join(cstatus.Phases[1].DeviceIDs, ",") != "dev-a-agent-3" {
		t.Fatalf("canary 状态阶段 deviceIDs 未按请求回显: %+v", cstatus.Phases)
	}
	if len(cstatus.Phases[0].Tasks) != 1 || cstatus.Phases[0].Tasks[0].DeviceID != "dev-b-agent-3" {
		t.Fatalf("canary 状态任务 deviceID 应为 dev-b-agent-3: %+v", cstatus.Phases[0].Tasks)
	}
}

// TestBatchExecProxy_RefreshesQueueDepthMetric：batch-exec 代理成功后按本地同口径刷新
// opsmesh_task_queue_depth（D-1 代理审计 Nit）。
func TestBatchExecProxy_RefreshesQueueDepthMetric(t *testing.T) {
	s, mux, _ := newBatchProxyEnv(t)
	s.metrics = metrics.New()
	ctx := context.Background()
	if _, err := s.store.CreateTask(ctx, &proto.Task{
		AgentID: "agent-1", TenantID: rfTenant, Type: "shell", Command: "echo hi",
	}); err != nil {
		t.Fatalf("seed pending task: %v", err)
	}
	want := s.store.PendingDepth(ctx)
	if want == 0 {
		t.Fatal("seed 后 pending depth 仍为 0")
	}
	wantLine := fmt.Sprintf("opsmesh_task_queue_depth %d\n", want)
	if got := s.metrics.Render(); strings.Contains(got, wantLine) {
		t.Fatalf("前置条件不成立：指标初值已是 %d（变异判据需要初值不同）: %s", want, got)
	}
	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-agent-1"],"taskType":"shell","command":"echo hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch-exec = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	if got := s.metrics.Render(); !strings.Contains(got, wantLine) {
		t.Fatalf("batch-exec 代理未刷新队列深度指标（want %d）: %s", want, got)
	}
}
