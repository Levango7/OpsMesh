package server

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Levango7/OpsMesh/pkg/auth"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/leader"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

func startAuthTaskServer(t *testing.T, secret string) (string, *Server) {
	t.Helper()
	mem := store.NewMemoryStore()
	svc := service.NewService(mem, mem, mem, mem)
	srv := NewServer(svc, leader.NewStub())
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer(grpc.ChainUnaryInterceptor(authorizationInterceptor(secret)))
	taskv1.RegisterTaskServiceServer(gs, srv)
	taskv1.RegisterResultServiceServer(gs, srv)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	return lis.Addr().String(), srv
}

func dialTaskClient(t *testing.T, addr, token string) (taskv1.TaskServiceClient, *grpc.ClientConn) {
	t.Helper()
	conn, err := grpc.NewClient(addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithChainUnaryInterceptor(auth.UnaryClientInterceptor(token)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return taskv1.NewTaskServiceClient(conn), conn
}

func issueTransportToken(t *testing.T, secret, serviceID, tenant string, perms ...string) string {
	t.Helper()
	tok, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID: serviceID, TenantID: tenant, Permissions: perms,
		ExpiresAt: time.Now().Add(time.Hour),
	}, secret)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestGRPCTransportAuthChainAcrossRealServer(t *testing.T) {
	secret := "transport-test-task-grpc-secret-0123456789"
	addr, _ := startAuthTaskServer(t, secret)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// The control plane mints its own short-lived token and creates a task.
	cp := issueTransportToken(t, secret, "controlplane", "tenant-a", "task:read", "task:write", "task:approve", "task:leader")
	control, _ := dialTaskClient(t, addr, cp)
	created, err := control.CreateTask(ctx, &taskv1.CreateTaskRequest{Task: &taskv1.Task{
		TenantId: "tenant-a", AgentId: "agent-01", Command: "echo hi",
	}})
	if err != nil {
		t.Fatalf("controlplane CreateTask over gRPC: %v", err)
	}

	// An agent presents its own token; the transport interceptor must forward
	// x-service-token and the handler must allow ClaimTask/ReportResult only.
	agent := issueTransportToken(t, secret, "agent-01", "tenant-a", "task:agent")
	agentClient, _ := dialTaskClient(t, addr, agent)
	claimed, err := agentClient.ClaimTask(ctx, &taskv1.ClaimTaskRequest{AgentId: "agent-01"})
	if err != nil {
		t.Fatalf("agent ClaimTask over gRPC: %v", err)
	}
	if claimed.GetTaskId() != created.GetTaskId() || claimed.GetTenantId() != "tenant-a" {
		t.Fatalf("claimed wrong task: %+v", claimed)
	}
	if _, err := agentClient.ReportResult(ctx, &taskv1.ReportResultRequest{Result: &taskv1.TaskResult{
		TaskId: claimed.GetTaskId(), AgentId: "agent-01", ClaimEpoch: claimed.GetClaimEpoch(),
		FinishedAt: timestamppb.Now(),
	}}); err != nil {
		t.Fatalf("agent ReportResult over gRPC: %v", err)
	}
	if code := status.Code(func() error {
		_, e := agentClient.CreateTask(ctx, &taskv1.CreateTaskRequest{Task: &taskv1.Task{
			TenantId: "tenant-a", AgentId: "agent-01", Command: "echo no",
		}})
		return e
	}()); code != codes.PermissionDenied {
		t.Fatalf("agent CreateTask over gRPC: code=%v, want PermissionDenied", code)
	}

	// Another tenant's control plane cannot read the task by ID.
	cpB := issueTransportToken(t, secret, "controlplane", "tenant-b", "task:read", "task:write")
	controlB, _ := dialTaskClient(t, addr, cpB)
	if code := status.Code(func() error {
		_, e := controlB.GetTask(ctx, &taskv1.GetTaskRequest{TaskId: created.GetTaskId()})
		return e
	}()); code != codes.NotFound {
		t.Fatalf("cross-tenant GetTask over gRPC: code=%v, want NotFound", code)
	}

	// No credential at all never reaches a handler.
	anon, _ := dialTaskClient(t, addr, "")
	if code := status.Code(func() error {
		_, e := anon.GetTask(ctx, &taskv1.GetTaskRequest{TaskId: created.GetTaskId()})
		return e
	}()); code != codes.Unauthenticated {
		t.Fatalf("anonymous GetTask over gRPC: code=%v, want Unauthenticated", code)
	}
}
