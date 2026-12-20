package server

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Levango7/OpsMesh/pkg/auth"

	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
)

// ownedTask loads a task and proves it belongs to the signed caller tenant.
// A different tenant's task is indistinguishable from a missing task (NotFound).
func (s *Server) ownedTask(ctx context.Context, taskID string) (*taskv1.Task, string, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, "", status.Error(codes.InvalidArgument, "task id required")
	}
	task, err := s.svc.GetTask(ctx, &taskv1.GetTaskRequest{TaskId: taskID})
	if err != nil || task == nil {
		return nil, "", status.Error(codes.NotFound, "task not found")
	}
	if s.skipTenantScope {
		return task, task.GetTenantId(), nil
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims == nil || strings.TrimSpace(claims.TenantID) == "" {
		return nil, "", status.Error(codes.Unauthenticated, "service identity required")
	}
	if task.GetTenantId() != claims.TenantID {
		return nil, "", status.Error(codes.NotFound, "task not found")
	}
	return task, claims.TenantID, nil
}
