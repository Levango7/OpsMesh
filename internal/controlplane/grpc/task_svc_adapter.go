package grpc

import (
	"context"

	grpcgo "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Levango7/OpsMesh/internal/proto"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
)

// TaskSvcAgentClient 是适配层所需的 task-svc 最小 gRPC 面（窄接口）。
//
// 为什么是窄接口而不是直接依赖控制面的 TaskServiceClient：
//   - internal/controlplane/grpc 不能 import internal/controlplane（后者构造本包的
//     GrpcServerImpl，反向 import 会成环），只能用结构化类型解耦；
//   - 本包不关心 CreateTask/Approve/Cancel 等管理面方法——适配层只代理 agent 的
//     领取/上报两个 RPC（TD-60 D+C：agent 通道只切领取与上报，其余域保持本地）。
//
// *controlplane.GRPCTaskServiceClient（internal/controlplane/task_service_client.go）
// 与 *controlplane.StubTaskServiceClient 天然满足本接口，零适配代码；测试用内存 fake。
type TaskSvcAgentClient interface {
	ClaimTask(ctx context.Context, req *taskv1.ClaimTaskRequest, opts ...grpcgo.CallOption) (*taskv1.Task, error)
	ReportResult(ctx context.Context, req *taskv1.ReportResultRequest, opts ...grpcgo.CallOption) (*taskv1.TaskResult, error)
}

// TaskCutoverRPC 是 TD-60 agent 切流开启后 PullTasks/ReportResult 的远程执行面。
//
// 为什么不复用 AgentService 接口（grpc.go）直接换实现：
// AgentService.ClaimTask(agentID) 只返回 *proto.Task、SubmitResult 无返回——
// 接口形状表达不了"task-svc 不可用"这一失败。切流语义要求**显式失败**：
// 远程不可用时 agent 必须拿到错误并重试，绝不能静默回落本地 store 直写
// （切流后本地 store 不再持有新任务，静默回落 = 领取空转、结果丢失，
// 即 TD-60 排期风险 R2）。因此失败语义通过本接口的 error 显式上抛，
// 由 PullTasks/ReportResult handler 透传给 agent。
//
// 默认（配置开关关闭）时 GrpcServerImpl.TaskRPC == nil，两条路径都不经过本接口，
// 行为与接线前逐字节一致。
type TaskCutoverRPC interface {
	// ClaimTaskRemote 领取下一条任务。
	// 返回 (nil, nil) = 当前无可领任务（与 store.ClaimTask 无任务返回 nil 同形，
	// task-svc 的 codes.NotFound 也归一为该形态，agent 感知一致）；
	// 返回 (nil, err) = task-svc 不可用/拒绝，错误原样透传（保留 gRPC status code）。
	ClaimTaskRemote(ctx context.Context, agentID string) (*proto.Task, error)
	// SubmitResultRemote 上报执行结果；错误原样透传，不吞、不重试（由 agent 侧重试）。
	SubmitResultRemote(ctx context.Context, result *proto.TaskResult) error
}

// taskSvcAgentRPC TaskCutoverRPC 的 task-svc gRPC 实现（rpcAgentService）。
// client 经 provider 惰性取用：控制面 Start() 顺序是 buildGRPC → Serve → initTaskClients，
// 构造 buildGRPC 时真实 gRPC 客户端可能尚未就绪（彼时是 StubTaskServiceClient），
// provider 闭包保证 initTaskClients 升级客户端后适配层自动跟随，无需重装。
type taskSvcAgentRPC struct {
	client func() TaskSvcAgentClient
}

// NewTaskSvcAgentRPC 用固定客户端构造适配层（测试 / 客户端已就绪场景）。
func NewTaskSvcAgentRPC(client TaskSvcAgentClient) TaskCutoverRPC {
	return &taskSvcAgentRPC{client: func() TaskSvcAgentClient { return client }}
}

// NewTaskSvcAgentRPCFromProvider 用 provider 闭包构造适配层（生产装配）。
// provider 返回 nil 时调用显式失败（见 clientOf），不 panic、不回落本地。
func NewTaskSvcAgentRPCFromProvider(provider func() TaskSvcAgentClient) TaskCutoverRPC {
	return &taskSvcAgentRPC{client: provider}
}

// clientOf 取当前客户端；nil 时返回带明确语义的错误（未接线 ≠ 无任务）。
func (r *taskSvcAgentRPC) clientOf() (TaskSvcAgentClient, error) {
	if r == nil || r.client == nil {
		return nil, status.Error(codes.Internal, "task-svc agent rpc not wired")
	}
	c := r.client()
	if c == nil {
		return nil, status.Error(codes.Internal, "task-svc agent client not available (TASK_SVC_AGENT_RPC enabled but gRPC client not wired)")
	}
	return c, nil
}

// ClaimTaskRemote 实现 TaskCutoverRPC：代理 task-svc TaskService.ClaimTask。
//
// 字段映射（taskv1.Task → proto.Task）复用 task_service.go 的 protoFromTask——
// 与内嵌 TaskService 同一套映射，claim_epoch / approval_required / idempotency_key
// 等全部字段逐一对位，不丢审批与租约语义。
func (r *taskSvcAgentRPC) ClaimTaskRemote(ctx context.Context, agentID string) (*proto.Task, error) {
	c, err := r.clientOf()
	if err != nil {
		return nil, err
	}
	t, err := c.ClaimTask(ctx, &taskv1.ClaimTaskRequest{AgentId: agentID})
	if err != nil {
		// 无可领任务：task-svc 以 NotFound 表达，归一为 (nil, nil)——
		// 与本地 store.ClaimTask 无任务返回 nil 对 agent 同形（无任务 ≠ 故障）。
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, err // 其余错误原样透传（Unavailable/Internal/…，保留 gRPC status）
	}
	if t == nil || t.TaskId == "" {
		// 防御：对侧返回空任务体视为无可领任务，不向 agent 下发空壳任务。
		return nil, nil
	}
	return protoFromTask(t), nil
}

// SubmitResultRemote 实现 TaskCutoverRPC：代理 task-svc TaskService.ReportResult。
//
// 字段映射（proto.TaskResult → taskv1.TaskResult）为 protoFromResult 的逆变换，
// claim_epoch 原样透传（task-svc 以该 epoch 做租约一致性判定，丢失即结果被拒）。
// FinishedAt 为零值时按内嵌 TaskService.ReportResult 同一口径补当前时间。
func (r *taskSvcAgentRPC) SubmitResultRemote(ctx context.Context, result *proto.TaskResult) error {
	c, err := r.clientOf()
	if err != nil {
		return err
	}
	req := &taskv1.TaskResult{
		TaskId:     result.TaskID,
		AgentId:    result.AgentID,
		ExitCode:   int32(result.ExitCode),
		Stdout:     result.Stdout,
		Stderr:     result.Stderr,
		DurationMs: result.DurationMs,
		FinishedAt: timestamppb.New(result.FinishedAt),
		ClaimEpoch: result.ClaimEpoch,
	}
	if result.FinishedAt.IsZero() {
		req.FinishedAt = timestamppb.Now()
	}
	_, err = c.ReportResult(ctx, &taskv1.ReportResultRequest{Result: req})
	return err
}
