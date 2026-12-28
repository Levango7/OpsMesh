package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func batchTargetTestAgent(t *testing.T, s *Server, id, tenant string) *proto.AgentInfo {
	t.Helper()
	a := s.store.Register(context.Background(), &proto.AgentInfo{AgentID: id, Segment: "seg-batch", TenantID: tenant})
	if a == nil {
		t.Fatal("register agent failed")
	}
	return a
}

func TestBatchExec_ResolvesDeviceToBoundAgent(t *testing.T) {
	s := newBatchTestServer()
	const tenant = "tenant-batch-bind"
	a := batchTargetTestAgent(t, s, "agent-batch-bind", tenant)
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-10.20.0.5", Segment: "seg-batch", TenantID: tenant,
		AgentID: a.AgentID, State: "online", Managed: true,
	})
	body := `{"deviceIDs":["dev-10.20.0.5"],"command":"echo hi","taskType":"shell"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch-exec", strings.NewReader(body))
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-ID", "u1")
	rec := httptest.NewRecorder()
	s.handleBatchExec(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		BatchID string          `json:"batchID"`
		Tasks   []batchTaskItem `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tasks) != 1 || resp.Tasks[0].TaskID == "" || resp.Tasks[0].Status == "failed" {
		t.Fatalf("device was not dispatched: %+v", resp.Tasks)
	}
	task := s.store.TaskByID(context.Background(), resp.Tasks[0].TaskID)
	if task == nil || task.AgentID != a.AgentID {
		t.Fatalf("task AgentID=%v, want bound agent %q (device ID must not become agent ID)", task, a.AgentID)
	}
	if task.AgentID == "dev-10.20.0.5" {
		t.Fatal("device ID leaked into task.AgentID")
	}
}

func TestBatchExec_RejectsUnmanagedRetiredAndCrossTenantDevices(t *testing.T) {
	s := newBatchTestServer()
	const tenant = "tenant-batch-check"
	a := batchTargetTestAgent(t, s, "agent-batch-check", tenant)
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-unmanaged", TenantID: tenant, State: "discovered", Managed: false,
	})
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-retired", TenantID: tenant, AgentID: a.AgentID, Managed: true, Retired: true,
	})
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-other-tenant", TenantID: "tenant-other", AgentID: a.AgentID, Managed: true,
	})
	body := `{"deviceIDs":["dev-unmanaged","dev-retired","dev-other-tenant"],"command":"echo hi","taskType":"shell"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch-exec", strings.NewReader(body))
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-ID", "u1")
	rec := httptest.NewRecorder()
	s.handleBatchExec(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Tasks []batchTaskItem `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tasks) != 3 {
		t.Fatalf("tasks=%d, want 3", len(resp.Tasks))
	}
	for _, item := range resp.Tasks {
		if item.Status != "failed" || item.Error == "" || item.TaskID != "" {
			t.Errorf("device %q should fail without a task: %+v", item.DeviceID, item)
		}
	}
	if tasks := s.store.AllTasks(context.Background(), tenant); len(tasks) != 0 {
		t.Fatalf("invalid devices created tasks: %+v", tasks)
	}
}

func TestBatchCanary_ResolvesDeviceToBoundAgent(t *testing.T) {
	s := newBatchTestServer()
	const tenant = "tenant-canary-bind"
	a := batchTargetTestAgent(t, s, "agent-canary-bind", tenant)
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-canary-1", TenantID: tenant, AgentID: a.AgentID, Managed: true, State: "online",
	})
	body := `{"deviceIDs":["dev-canary-1"],"command":"echo hi","taskType":"shell","strategy":"percentage","percentage":100}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/canary", strings.NewReader(body))
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-ID", "u1")
	rec := httptest.NewRecorder()
	s.handleCanaryCreate(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	tasks := s.store.AllTasks(context.Background(), tenant)
	if len(tasks) != 1 {
		t.Fatalf("canary created %d tasks, want 1", len(tasks))
	}
	if tasks[0].AgentID != a.AgentID {
		t.Fatalf("canary task AgentID=%q, want %q", tasks[0].AgentID, a.AgentID)
	}
}

func TestBatchCreateTasks_ResolvesDeviceToBoundAgent(t *testing.T) {
	s := newBatchTestServer()
	const tenant = "tenant-batch-create"
	a := batchTargetTestAgent(t, s, "agent-batch-create", tenant)
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-create-1", TenantID: tenant, AgentID: a.AgentID, Managed: true, State: "online",
	})
	body := `{"targets":["dev-create-1"],"type":"shell","command":"echo hi"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", strings.NewReader(body))
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-ID", "u1")
	rec := httptest.NewRecorder()
	s.handleBatchCreateTasks(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	tasks := s.store.AllTasks(context.Background(), tenant)
	if len(tasks) != 1 || tasks[0].AgentID != a.AgentID {
		t.Fatalf("batch-create task AgentID mismatch: %+v, want %q", tasks, a.AgentID)
	}
}

// TestResolveBatchTarget_EmptyTenantIsFailClosed：空调用方租户不再跳过归属校验——
// 空租户归一 default，只能命中 default 租户设备；他租户设备即使调用方租户为空也拒绝。
func TestResolveBatchTarget_EmptyTenantIsFailClosed(t *testing.T) {
	s := newBatchTestServer()
	a := batchTargetTestAgent(t, s, "agent-empty-tenant", "tenant-owned")
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-owned", TenantID: "tenant-owned", AgentID: a.AgentID, Managed: true, State: "online",
	})
	if _, reason := s.resolveBatchTarget("dev-owned", ""); reason == "" {
		t.Fatal("空租户调用方命中了 tenant-owned 设备（空租户 bypass 回归）")
	}
	if _, reason := s.resolveBatchTarget("dev-owned", "tenant-owned"); reason != "" {
		t.Fatalf("同租户应解析成功，reason=%q", reason)
	}
	// default 租户设备 + 空租户调用方：空租户归一 default，同域应放行。
	b := batchTargetTestAgent(t, s, "agent-default-tenant", "default")
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: "dev-default", TenantID: "default", AgentID: b.AgentID, Managed: true, State: "online",
	})
	if _, reason := s.resolveBatchTarget("dev-default", ""); reason != "" {
		t.Fatalf("空租户→default 设备应放行，reason=%q", reason)
	}
}
