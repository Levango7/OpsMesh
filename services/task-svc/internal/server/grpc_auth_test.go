package server

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/Levango7/OpsMesh/pkg/auth"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
)

const testGRPCSecret = "task-grpc-test-secret-0123456789-abcdef"

func invokeWithToken(t *testing.T, secret, method, token string) error {
	t.Helper()
	ctx := context.Background()
	if token != "" {
		ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-service-token", token))
	}
	interceptor := authorizationInterceptor(secret)
	_, err := interceptor(ctx, struct{}{}, &grpc.UnaryServerInfo{FullMethod: method},
		func(context.Context, interface{}) (interface{}, error) { return "ok", nil })
	return err
}

func svcToken(t *testing.T, serviceID, tenant string, perms ...string) string {
	t.Helper()
	tok, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID: serviceID, TenantID: tenant, Permissions: perms,
		ExpiresAt: time.Now().Add(time.Hour),
	}, testGRPCSecret)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestGRPCAuthRejectsAnonymousAndInvalidCallers(t *testing.T) {
	method := "/opsmesh.task.v1.TaskService/ClaimTask"
	if code := status.Code(invokeWithToken(t, testGRPCSecret, method, "")); code != codes.Unauthenticated {
		t.Fatalf("anonymous claim: code=%v, want Unauthenticated", code)
	}
	if code := status.Code(invokeWithToken(t, testGRPCSecret, method, "not-a-token")); code != codes.Unauthenticated {
		t.Fatalf("malformed token: code=%v", code)
	}
	if code := status.Code(invokeWithToken(t, "", method, svcToken(t, "agent-1", "tenant-a", "task:agent"))); code != codes.Unauthenticated {
		t.Fatalf("unconfigured secret must fail closed: code=%v", code)
	}
	otherSecret := "different-secret-0123456789-abcdefgh"
	bad, _ := auth.GenerateServiceToken(auth.ServiceClaims{ServiceID: "agent-1", TenantID: "tenant-a", Permissions: []string{"task:agent"}}, otherSecret)
	if code := status.Code(invokeWithToken(t, testGRPCSecret, method, bad)); code != codes.Unauthenticated {
		t.Fatalf("wrong signature: code=%v", code)
	}
}

func TestGRPCAuthRejectsUserTokenWithoutServiceID(t *testing.T) {
	// A browser token uses sub (not service_id); it must not be replayable here.
	claims := jwt.MapClaims{"sub": "alice", "tenant_id": "tenant-a", "permissions": []string{"task:agent", "task:write"},
		"exp": time.Now().Add(time.Hour).Unix()}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(testGRPCSecret))
	if err != nil {
		t.Fatal(err)
	}
	if code := status.Code(invokeWithToken(t, testGRPCSecret, "/opsmesh.task.v1.TaskService/ClaimTask", tok)); code != codes.Unauthenticated {
		t.Fatalf("user token accepted as service identity: %v", code)
	}
}

func TestGRPCAuthRequiresPerMethodPermission(t *testing.T) {
	agent := svcToken(t, "agent-1", "tenant-a", "task:agent")
	if err := invokeWithToken(t, testGRPCSecret, "/opsmesh.task.v1.TaskService/ClaimTask", agent); err != nil {
		t.Fatalf("agent with task:agent was denied: %v", err)
	}
	if code := status.Code(invokeWithToken(t, testGRPCSecret, "/opsmesh.task.v1.TaskService/CreateTask", agent)); code != codes.PermissionDenied {
		t.Fatalf("agent could create admin task: %v", code)
	}
	writer := svcToken(t, "controlplane", "tenant-a", "task:write", "task:read")
	if code := status.Code(invokeWithToken(t, testGRPCSecret, "/opsmesh.task.v1.TaskService/ApproveTask", writer)); code != codes.PermissionDenied {
		t.Fatalf("task:write alone could approve: %v", code)
	}
	approver := svcToken(t, "controlplane", "tenant-a", "task:approve")
	if err := invokeWithToken(t, testGRPCSecret, "/opsmesh.task.v1.TaskService/ApproveTask", approver); err != nil {
		t.Fatalf("approver was denied: %v", err)
	}
	if code := status.Code(invokeWithToken(t, testGRPCSecret, "/opsmesh.task.v1.TaskService/UnknownRPC", approver)); code != codes.PermissionDenied {
		t.Fatalf("unknown RPC must be denied: %v", code)
	}
}

func TestGRPCAuthRejectsCrossTenantRequestScope(t *testing.T) {
	approver := svcToken(t, "controlplane", "tenant-a", "task:approve")
	interceptor := authorizationInterceptor(testGRPCSecret)
	call := func(tenant string) codes.Code {
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-service-token", approver))
		_, err := interceptor(ctx, &taskv1.ApproveTaskRequest{TaskId: "t-1", TenantId: tenant},
			&grpc.UnaryServerInfo{FullMethod: "/opsmesh.task.v1.TaskService/ApproveTask"},
			func(context.Context, interface{}) (interface{}, error) { return "ok", nil })
		return status.Code(err)
	}
	if code := call("tenant-b"); code != codes.PermissionDenied {
		t.Fatalf("cross-tenant approval passed: %v", code)
	}
	if code := call("tenant-a"); code != codes.OK {
		t.Fatalf("same-tenant approval denied: %v", code)
	}
}

func TestGRPCAuthKeepsHealthProbeOpen(t *testing.T) {
	if err := invokeWithToken(t, "", "/grpc.health.v1.Health/Check", ""); err != nil {
		t.Fatalf("health probe requires auth: %v", err)
	}
}
