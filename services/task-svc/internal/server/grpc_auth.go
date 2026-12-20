package server

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/Levango7/OpsMesh/pkg/auth"
)

// authorizationInterceptor enforces service identity and a per-method
// permission on every task-service RPC except standard gRPC health probes.
// An unset secret disables the data plane (fail closed): it must be a
// task-specific secret, never the user JWT secret, so browser access tokens
// cannot be replayed as service credentials.
func AuthorizationInterceptor(secret string) grpc.UnaryServerInterceptor {
	return authorizationInterceptor(secret)
}

func authorizationInterceptor(secret string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		if healthMethod(info.FullMethod) {
			return handler(ctx, req)
		}
		if secret == "" {
			return nil, status.Error(codes.Unauthenticated, "task-svc gRPC authentication is not configured")
		}
		claims, err := authenticateService(ctx, secret)
		if err != nil {
			return nil, err
		}
		required := grpcPermission(info.FullMethod)
		if required == "" || !hasGRPCPermission(claims.Permissions, required) {
			return nil, status.Error(codes.PermissionDenied, "permission denied for "+info.FullMethod)
		}
		// Where the request carries an explicit tenant scope it must agree with
		// the signed service identity; a tenant-A caller cannot read/approve a
		// tenant-B request merely by putting tenant-B in the body.
		if scoped, ok := req.(interface{ GetTenantId() string }); ok {
			if rt := strings.TrimSpace(scoped.GetTenantId()); rt != "" && rt != claims.TenantID {
				return nil, status.Error(codes.PermissionDenied, "tenant does not match service identity")
			}
		}
		return handler(auth.WithClaims(ctx, claims), req)
	}
}

func healthMethod(fullMethod string) bool {
	return fullMethod == "/grpc.health.v1.Health/Check" || fullMethod == "/grpc.health.v1.Health/Watch"
}

func authenticateService(ctx context.Context, secret string) (*auth.ServiceClaims, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "authentication required")
	}
	token := ""
	if v := md.Get("x-service-token"); len(v) > 0 {
		token = strings.TrimSpace(v[0])
	} else if v := md.Get("authorization"); len(v) > 0 && strings.HasPrefix(strings.ToLower(v[0]), "bearer ") {
		token = strings.TrimSpace(v[0][len("Bearer "):])
	}
	if token == "" {
		return nil, status.Error(codes.Unauthenticated, "authentication required")
	}
	claims, err := auth.ValidateServiceToken(token, secret)
	if err != nil || claims == nil {
		return nil, status.Error(codes.Unauthenticated, "authentication failed")
	}
	// A user access token also carries tenant_id/permissions. Service tokens
	// must identify the calling service (service_id) and a concrete tenant.
	if strings.TrimSpace(claims.ServiceID) == "" || strings.TrimSpace(claims.TenantID) == "" {
		return nil, status.Error(codes.Unauthenticated, "service identity required")
	}
	return claims, nil
}

func hasGRPCPermission(granted []string, required string) bool {
	for _, g := range granted {
		if g == required || g == "*" || g == "admin" || g == "task:*" {
			return true
		}
	}
	return false
}

// grpcPermission maps generated RPC method names to explicit signed-claim
// permissions. Unknown methods are denied (the empty return value).
func grpcPermission(fullMethod string) string {
	name := fullMethod[strings.LastIndex(fullMethod, "/")+1:]
	switch name {
	case "ClaimTask", "ReportResult":
		return "task:agent" // only an enrolled agent may claim / report
	case "ApproveTask", "RejectTask":
		return "task:approve"
	case "IsLeader", "Renew":
		return "task:leader"
	case "GetTask", "ListTasks", "GetTaskStatus", "GetSchedule", "ListSchedules",
		"GetTaskResult", "ListTaskResults", "GetTaskLogs", "GetBatchStatus", "ListBatchTasks":
		return "task:read"
	case "CreateTask", "CancelTask", "CreateSchedule", "UpdateSchedule", "DeleteSchedule",
		"CreateBatchTask":
		return "task:write"
	default:
		return ""
	}
}
