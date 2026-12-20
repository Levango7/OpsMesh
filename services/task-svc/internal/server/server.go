package server

import (
	"context"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/Levango7/OpsMesh/pkg/auth"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/leader"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
)

// Server implements the gRPC services.
type Server struct {
	taskv1.UnimplementedTaskServiceServer
	taskv1.UnimplementedScheduleServiceServer
	taskv1.UnimplementedResultServiceServer
	taskv1.UnimplementedBatchServiceServer
	taskv1.UnimplementedLeaderElectorServiceServer
	svc     *service.Service
	elector leader.LeaderElector
	// skipTenantScope 关闭按调用方身份的租户范围校验。仅当服务间 gRPC 鉴权未启用
	// （TASK_SVC_GRPC_AUTH_SECRET 为空，调用方不带 service 身份）或直连 handler 单测时置真；
	// 启用鉴权时保持 false，强制 ownedTask/ClaimTask 校验调用方租户。
	skipTenantScope bool
}

// NewServer creates a new gRPC server.
func NewServer(svc *service.Service, elector leader.LeaderElector) *Server {
	return &Server{svc: svc, elector: elector}
}

// SetSkipTenantScope toggles per-caller tenant scoping. main 在 gRPC 鉴权未启用时置真，
// 以保留既有行为；启用鉴权时必须置假。
func (s *Server) SetSkipTenantScope(skip bool) { s.skipTenantScope = skip }

// TaskService methods

func (s *Server) CreateTask(ctx context.Context, req *taskv1.CreateTaskRequest) (*taskv1.Task, error) {
	task, err := s.svc.CreateTask(ctx, req)
	if err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return task, nil
}

func (s *Server) GetTask(ctx context.Context, req *taskv1.GetTaskRequest) (*taskv1.Task, error) {
	task, _, err := s.ownedTask(ctx, req.GetTaskId())
	if err != nil {
		return nil, err
	}
	return task, nil
}

func (s *Server) ListTasks(ctx context.Context, req *taskv1.ListTasksRequest) (*taskv1.ListTasksResponse, error) {
	return s.svc.ListTasks(ctx, req)
}

func (s *Server) ClaimTask(ctx context.Context, req *taskv1.ClaimTaskRequest) (*taskv1.Task, error) {
	var claims *auth.ServiceClaims
	if !s.skipTenantScope {
		var ok bool
		claims, ok = auth.ClaimsFromContext(ctx)
		if !ok || claims == nil || strings.TrimSpace(claims.TenantID) == "" {
			return nil, status.Error(codes.Unauthenticated, "service identity required")
		}
	}
	task, err := s.svc.ClaimTask(ctx, req)
	if err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		if err == service.ErrTaskNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		if err == service.ErrTaskConflict {
			return nil, status.Error(codes.Aborted, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	if claims != nil && task.GetTenantId() != claims.TenantID {
		return nil, status.Error(codes.PermissionDenied, "claimed task is outside service tenant")
	}
	return task, nil
}

func (s *Server) ReportResult(ctx context.Context, req *taskv1.ReportResultRequest) (*taskv1.TaskResult, error) {
	if r := req.GetResult(); r != nil {
		task, _, terr := s.ownedTask(ctx, r.GetTaskId())
		if terr != nil {
			return nil, terr
		}
		if !s.skipTenantScope && r.GetAgentId() != "" && r.GetAgentId() != task.GetAgentId() {
			return nil, status.Error(codes.PermissionDenied, "agent does not own task")
		}
	}
	result, err := s.svc.ReportResult(ctx, req)
	if err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		if err == service.ErrClaimEpochMismatch {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		if err == service.ErrTaskConflict {
			return nil, status.Error(codes.Aborted, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return result, nil
}

func (s *Server) CancelTask(ctx context.Context, req *taskv1.CancelTaskRequest) (*emptypb.Empty, error) {
	_, tenant, terr := s.ownedTask(ctx, req.GetTaskId())
	if terr != nil {
		return nil, terr
	}
	req.TenantId = tenant
	if err := s.svc.CancelTask(ctx, req); err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		if err == service.ErrTaskNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		if err == service.ErrTaskConflict {
			return nil, status.Error(codes.Aborted, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &emptypb.Empty{}, nil
}

func (s *Server) ApproveTask(ctx context.Context, req *taskv1.ApproveTaskRequest) (*taskv1.Task, error) {
	_, tenant, terr := s.ownedTask(ctx, req.GetTaskId())
	if terr != nil {
		return nil, terr
	}
	req.TenantId = tenant
	task, err := s.svc.ApproveTask(ctx, req)
	if err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		if err == service.ErrTaskNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		if err == service.ErrTaskConflict {
			return nil, status.Error(codes.Aborted, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return task, nil
}

func (s *Server) RejectTask(ctx context.Context, req *taskv1.RejectTaskRequest) (*taskv1.Task, error) {
	_, tenant, terr := s.ownedTask(ctx, req.GetTaskId())
	if terr != nil {
		return nil, terr
	}
	req.TenantId = tenant
	task, err := s.svc.RejectTask(ctx, req)
	if err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		if err == service.ErrTaskNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return task, nil
}

func (s *Server) GetTaskStatus(ctx context.Context, req *taskv1.GetTaskStatusRequest) (*taskv1.TaskStatusResponse, error) {
	if _, _, terr := s.ownedTask(ctx, req.GetTaskId()); terr != nil {
		return nil, terr
	}
	resp, err := s.svc.GetTaskStatus(ctx, req)
	if err != nil {
		if err == service.ErrTaskNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return resp, nil
}

// ScheduleService methods

func (s *Server) CreateSchedule(ctx context.Context, req *taskv1.CreateScheduleRequest) (*taskv1.Schedule, error) {
	sched, err := s.svc.CreateSchedule(ctx, req)
	if err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return sched, nil
}

func (s *Server) GetSchedule(ctx context.Context, req *taskv1.GetScheduleRequest) (*taskv1.Schedule, error) {
	sched, err := s.svc.GetSchedule(ctx, req)
	if err != nil {
		if err == service.ErrScheduleNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return sched, nil
}

func (s *Server) UpdateSchedule(ctx context.Context, req *taskv1.UpdateScheduleRequest) (*taskv1.Schedule, error) {
	sched, err := s.svc.UpdateSchedule(ctx, req)
	if err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		if err == service.ErrScheduleNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return sched, nil
}

func (s *Server) DeleteSchedule(ctx context.Context, req *taskv1.DeleteScheduleRequest) (*emptypb.Empty, error) {
	if err := s.svc.DeleteSchedule(ctx, req); err != nil {
		if err == service.ErrScheduleNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &emptypb.Empty{}, nil
}

func (s *Server) ListSchedules(ctx context.Context, req *taskv1.ListSchedulesRequest) (*taskv1.ListSchedulesResponse, error) {
	return s.svc.ListSchedules(ctx, req)
}

// ResultService methods

func (s *Server) GetTaskResult(ctx context.Context, req *taskv1.GetTaskResultRequest) (*taskv1.TaskResult, error) {
	if _, _, terr := s.ownedTask(ctx, req.GetTaskId()); terr != nil {
		return nil, terr
	}
	result, err := s.svc.GetTaskResult(ctx, req)
	if err != nil {
		if err == service.ErrResultNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return result, nil
}

func (s *Server) ListTaskResults(ctx context.Context, req *taskv1.ListTaskResultsRequest) (*taskv1.ListTaskResultsResponse, error) {
	return s.svc.ListTaskResults(ctx, req)
}

func (s *Server) GetTaskLogs(ctx context.Context, req *taskv1.GetTaskLogsRequest) (*taskv1.TaskLogsResponse, error) {
	if _, _, terr := s.ownedTask(ctx, req.GetTaskId()); terr != nil {
		return nil, terr
	}
	return s.svc.GetTaskLogs(ctx, req)
}

// BatchService methods

func (s *Server) CreateBatchTask(ctx context.Context, req *taskv1.CreateBatchTaskRequest) (*taskv1.BatchTask, error) {
	batch, err := s.svc.CreateBatchTask(ctx, req)
	if err != nil {
		if err == service.ErrTaskInvalid {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return batch, nil
}

func (s *Server) GetBatchStatus(ctx context.Context, req *taskv1.GetBatchStatusRequest) (*taskv1.BatchStatusResponse, error) {
	resp, err := s.svc.GetBatchStatus(ctx, req)
	if err != nil {
		if err == service.ErrBatchNotFound {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return resp, nil
}

func (s *Server) ListBatchTasks(ctx context.Context, req *taskv1.ListBatchTasksRequest) (*taskv1.ListBatchTasksResponse, error) {
	return s.svc.ListBatchTasks(ctx, req)
}

// ============================================================================
// LeaderElectorService methods
// ============================================================================

// IsLeader 检查当前实例是否为 leader。
func (s *Server) IsLeader(ctx context.Context, req *taskv1.IsLeaderRequest) (*taskv1.IsLeaderResponse, error) {
	if s.elector == nil {
		return &taskv1.IsLeaderResponse{
			IsLeader:         false,
			LeaderInstanceId: "",
		}, nil
	}
	isLeader := s.elector.IsLeader()
	leaderInstanceID := ""
	return &taskv1.IsLeaderResponse{
		IsLeader:         isLeader,
		LeaderInstanceId: leaderInstanceID,
	}, nil
}

// Renew 续租 leader 租约。
func (s *Server) Renew(ctx context.Context, req *taskv1.RenewRequest) (*taskv1.RenewResponse, error) {
	if s.elector == nil {
		return &taskv1.RenewResponse{
			Success:         false,
			IsLeader:        false,
			LeaseTtlSeconds: 0,
			LeaseUntilUnix:  0,
		}, nil
	}

	ttl := time.Duration(req.TtlSeconds) * time.Second
	if ttl == 0 {
		ttl = 15 * time.Second // 默认 15 秒
	}

	success := s.elector.Renew(ctx, ttl)
	isLeader := s.elector.IsLeader()

	return &taskv1.RenewResponse{
		Success:         success,
		IsLeader:        isLeader,
		LeaseTtlSeconds: int64(ttl.Seconds()),
		LeaseUntilUnix:  time.Now().Add(ttl).Unix(),
	}, nil
}
