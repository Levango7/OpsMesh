package server

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Levango7/OpsMesh/pkg/auth"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/leader"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

func newOwnedTaskServer(t *testing.T) *Server {
	t.Helper()
	mem := store.NewMemoryStore()
	return NewServer(service.NewService(mem, mem, mem, mem), leader.NewStub())
}

func tenantCtx(tenant string) context.Context {
	return auth.WithClaims(context.Background(), &auth.ServiceClaims{
		ServiceID: "controlplane", TenantID: tenant,
		Permissions: []string{"task:read", "task:write", "task:approve", "task:agent"},
	})
}

func TestTaskIDHandlersEnforceTenantOwnership(t *testing.T) {
	srv := newOwnedTaskServer(t)
	ctx := context.Background()
	taskB, err := srv.svc.CreateTask(ctx, &taskv1.CreateTaskRequest{Task: &taskv1.Task{
		TenantId: "tenant-b", AgentId: "agent-b", Command: "echo b", ApprovalRequired: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	taskA, err := srv.svc.CreateTask(ctx, &taskv1.CreateTaskRequest{Task: &taskv1.Task{
		TenantId: "tenant-a", AgentId: "agent-a", Command: "echo a",
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctxA := tenantCtx("tenant-a")
	if _, err := srv.GetTask(ctxA, &taskv1.GetTaskRequest{TaskId: taskA.GetTaskId()}); err != nil {
		t.Fatalf("same tenant read denied: %v", err)
	}
	for _, check := range []struct {
		name string
		call func() error
	}{
		{"GetTask", func() error { _, e := srv.GetTask(ctxA, &taskv1.GetTaskRequest{TaskId: taskB.GetTaskId()}); return e }},
		{"GetTaskStatus", func() error {
			_, e := srv.GetTaskStatus(ctxA, &taskv1.GetTaskStatusRequest{TaskId: taskB.GetTaskId()})
			return e
		}},
		{"ApproveTask", func() error {
			_, e := srv.ApproveTask(ctxA, &taskv1.ApproveTaskRequest{TaskId: taskB.GetTaskId(), ApprovedBy: "a"})
			return e
		}},
		{"RejectTask", func() error {
			_, e := srv.RejectTask(ctxA, &taskv1.RejectTaskRequest{TaskId: taskB.GetTaskId(), RejectedBy: "a"})
			return e
		}},
		{"CancelTask", func() error {
			_, e := srv.CancelTask(ctxA, &taskv1.CancelTaskRequest{TaskId: taskB.GetTaskId()})
			return e
		}},
		{"GetTaskResult", func() error {
			_, e := srv.GetTaskResult(ctxA, &taskv1.GetTaskResultRequest{TaskId: taskB.GetTaskId()})
			return e
		}},
		{"ReportResult", func() error {
			_, e := srv.ReportResult(ctxA, &taskv1.ReportResultRequest{Result: &taskv1.TaskResult{
				TaskId: taskB.GetTaskId(), AgentId: "agent-b",
			}})
			return e
		}},
	} {
		if code := status.Code(check.call()); code != codes.NotFound {
			t.Errorf("%s across tenants: code=%v, want NotFound", check.name, code)
		}
	}
	b, err := srv.svc.GetTask(ctx, &taskv1.GetTaskRequest{TaskId: taskB.GetTaskId()})
	if err != nil || b == nil || b.GetStatus() != "pending_approval" || b.GetApprovedBy() != "" {
		t.Fatalf("cross-tenant calls mutated task B: %+v", b)
	}
}

func TestClaimAndReportRequireTenantOwnership(t *testing.T) {
	srv := newOwnedTaskServer(t)
	ctx := context.Background()
	if _, err := srv.svc.CreateTask(ctx, &taskv1.CreateTaskRequest{Task: &taskv1.Task{
		TenantId: "tenant-b", AgentId: "agent-b", Command: "echo b",
	}}); err != nil {
		t.Fatal(err)
	}
	if code := status.Code(func() error {
		_, e := srv.ClaimTask(tenantCtx("tenant-a"), &taskv1.ClaimTaskRequest{AgentId: "agent-b"})
		return e
	}()); code != codes.NotFound {
		t.Fatalf("foreign claim: code=%v, want NotFound", code)
	}
	if got, _ := srv.svc.ListTasks(ctx, &taskv1.ListTasksRequest{TenantId: "tenant-b"}); len(got.GetTasks()) != 1 || got.GetTasks()[0].GetStatus() != "pending" {
		t.Fatalf("foreign claim mutated task B: %+v", got.GetTasks())
	}
}

func TestTaskIDHandlersWithoutClaimsFailClosed(t *testing.T) {
	srv := newOwnedTaskServer(t)
	ctx := context.Background()
	task, err := srv.svc.CreateTask(ctx, &taskv1.CreateTaskRequest{Task: &taskv1.Task{
		TenantId: "tenant-a", AgentId: "agent-a", Command: "echo a",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if code := status.Code(func() error {
		_, e := srv.GetTask(ctx, &taskv1.GetTaskRequest{TaskId: task.GetTaskId()})
		return e
	}()); code != codes.Unauthenticated {
		t.Fatalf("unauthenticated handler call: code=%v, want Unauthenticated", code)
	}
}
