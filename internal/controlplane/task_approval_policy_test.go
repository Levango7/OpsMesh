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

// 生产模式强制任务审批（2026-12-27 评估报告 P0）行为测试：
// 生产模式下，单建 / 批量下发 / 批量执行 / 灰度创建四个本地入口即使客户端传
// approvalRequired=false，任务也必须落 pending_approval；非生产模式保持调用方自选。

func newTaskApprovalPolicyServer(production bool) (*Server, string) {
	s := newBatchTestServer()
	s.cfg.Production = production
	a := s.store.Register(context.Background(), &proto.AgentInfo{
		AgentID: "agent-policy-1", Segment: "seg-policy", TenantID: "default",
	})
	if a == nil {
		panic("register agent failed")
	}
	return s, a.AgentID
}

func decodeCreatedTask(t *testing.T, rec *httptest.ResponseRecorder) *proto.Task {
	t.Helper()
	var task proto.Task
	if err := json.Unmarshal(rec.Body.Bytes(), &task); err != nil {
		t.Fatalf("decode task: %v (body=%s)", err, rec.Body.String())
	}
	return &task
}

// TestCreateTask_ProductionForcesApproval：单建入口生产模式强制审批（客户端只能升不能降）。
func TestCreateTask_ProductionForcesApproval(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prod     bool
		client   string
		wantAppr bool
		wantStat string
	}{
		{"prod-false-forced", true, "false", true, "pending_approval"},
		{"prod-true", true, "true", true, "pending_approval"},
		{"dev-false-kept", false, "false", false, "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, agentID := newTaskApprovalPolicyServer(tc.prod)
			body := `{"agentID":"` + agentID + `","type":"shell","command":"uname -a","approvalRequired":` + tc.client + `}`
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Tenant-ID", "default")
			rec := httptest.NewRecorder()
			s.handleCreateTask(rec, req)
			if rec.Code != http.StatusCreated {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			task := decodeCreatedTask(t, rec)
			if task.ApprovalRequired != tc.wantAppr || task.Status != tc.wantStat {
				t.Fatalf("approvalRequired=%v status=%q, want %v/%q",
					task.ApprovalRequired, task.Status, tc.wantAppr, tc.wantStat)
			}
		})
	}
}

// TestBatchCreateTasks_ProductionForcesApproval：批量下发入口生产模式强制审批。
func TestBatchCreateTasks_ProductionForcesApproval(t *testing.T) {
	s, agentID := newTaskApprovalPolicyServer(true)
	body := `{"targets":["` + agentID + `"],"type":"shell","command":"uname -a","approvalRequired":false}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", "default")
	rec := httptest.NewRecorder()
	s.handleBatchCreateTasks(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	tasks := s.store.AllTasks(context.Background(), "default")
	if len(tasks) != 1 || !tasks[0].ApprovalRequired || tasks[0].Status != "pending_approval" {
		t.Fatalf("batch create must force approval: %+v", tasks)
	}
}

// TestBatchExec_ProductionForcesApproval：批量执行入口（无客户端审批字段）生产模式强制审批。
func TestBatchExec_ProductionForcesApproval(t *testing.T) {
	s, agentID := newTaskApprovalPolicyServer(true)
	body := `{"deviceIDs":["` + agentID + `"],"taskType":"shell","command":"uname -a"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch-exec", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", "default")
	rec := httptest.NewRecorder()
	s.handleBatchExec(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	tasks := s.store.AllTasks(context.Background(), "default")
	if len(tasks) != 1 || !tasks[0].ApprovalRequired || tasks[0].Status != "pending_approval" {
		t.Fatalf("batch-exec must force approval: %+v", tasks)
	}
}

// TestCanaryCreate_ProductionForcesApproval：灰度创建入口生产模式强制审批。
func TestCanaryCreate_ProductionForcesApproval(t *testing.T) {
	s, agentID := newTaskApprovalPolicyServer(true)
	body := `{"deviceIDs":["` + agentID + `"],"taskType":"shell","command":"uname -a","strategy":"percentage","percentage":100}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/canary", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", "default")
	rec := httptest.NewRecorder()
	s.handleCanaryCreate(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	tasks := s.store.AllTasks(context.Background(), "default")
	if len(tasks) != 1 || !tasks[0].ApprovalRequired || tasks[0].Status != "pending_approval" {
		t.Fatalf("canary must force approval: %+v", tasks)
	}
}
