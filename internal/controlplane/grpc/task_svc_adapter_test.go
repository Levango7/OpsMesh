package grpc

import (
	"context"
	"strings"
	"testing"
	"time"

	grpcgo "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Levango7/OpsMesh/internal/grpcx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
)

// fakeTaskSvcClient TaskSvcAgentClient 的内存 fake：记录请求并返回预设响应/错误。
// 专测适配层字段映射与失败透传，不起真实 gRPC server（编译验证之外零外部依赖）。
type fakeTaskSvcClient struct {
	claimResp *taskv1.Task
	claimErr  error

	reportErr error

	claimReqs  []*taskv1.ClaimTaskRequest
	reportReqs []*taskv1.ReportResultRequest
}

func (f *fakeTaskSvcClient) ClaimTask(ctx context.Context, req *taskv1.ClaimTaskRequest, opts ...grpcgo.CallOption) (*taskv1.Task, error) {
	f.claimReqs = append(f.claimReqs, req)
	return f.claimResp, f.claimErr
}

func (f *fakeTaskSvcClient) ReportResult(ctx context.Context, req *taskv1.ReportResultRequest, opts ...grpcgo.CallOption) (*taskv1.TaskResult, error) {
	f.reportReqs = append(f.reportReqs, req)
	return req.Result, f.reportErr
}

// fullTaskSvcTask 构造全字段 taskv1.Task（覆盖 task_service.go protoFromTask 的全部映射位）。
func fullTaskSvcTask() *taskv1.Task {
	now := timestamppb.New(time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC))
	return &taskv1.Task{
		TaskId: "tsk-1", AgentId: "agent-1", TenantId: "t1",
		Type: "shell", Command: "uname -a", Content: "c", Path: "/p",
		Status: "running", ClaimedBy: "agent-1", ClaimedAt: now,
		ClaimEpoch: 7, CreatedAt: now, RetryCount: 1, MaxRetries: 3,
		DeadLetter: false, Timeout: 60, RetryDelay: 5, Schedule: "", ParentId: "",
		DependsOn: []string{"tsk-0"}, ApprovalRequired: true, ApprovedBy: "boss", ApprovedAt: now,
		BatchId: "b1", LastFiredAt: now, Priority: 9, IdempotencyKey: "idem-1",
		StatusMachine: "v1", ScriptBody: "echo hi",
	}
}

// TestTaskSvcAdapter_ClaimFieldMapping 钉住 pull 方向字段映射：taskv1.Task → proto.Task
// 逐字段对位（含 claim_epoch / approval_required / idempotency_key——文档差异清单要求
// 不得丢失租约与审批语义）。
func TestTaskSvcAdapter_ClaimFieldMapping(t *testing.T) {
	fake := &fakeTaskSvcClient{claimResp: fullTaskSvcTask()}
	adapter := NewTaskSvcAgentRPC(fake)

	got, err := adapter.ClaimTaskRemote(context.Background(), "agent-1")
	if err != nil {
		t.Fatalf("ClaimTaskRemote: %v", err)
	}
	if len(fake.claimReqs) != 1 || fake.claimReqs[0].AgentId != "agent-1" {
		t.Fatalf("agentID 未透传到 task-svc 请求: %+v", fake.claimReqs)
	}
	want := fullTaskSvcTask()
	if got.TaskID != want.TaskId || got.AgentID != want.AgentId || got.TenantID != want.TenantId {
		t.Fatalf("标识字段映射错误: %+v", got)
	}
	if got.ClaimEpoch != want.ClaimEpoch {
		t.Fatalf("claim_epoch 丢失: got %d want %d", got.ClaimEpoch, want.ClaimEpoch)
	}
	if !got.ApprovalRequired || got.ApprovedBy != want.ApprovedBy {
		t.Fatalf("审批语义丢失: %+v", got)
	}
	if got.IdempotencyKey != want.IdempotencyKey || got.StatusMachine != want.StatusMachine || got.ScriptBody != want.ScriptBody {
		t.Fatalf("幂等/状态机/脚本体映射错误: %+v", got)
	}
	if got.Priority != int(want.Priority) || got.BatchID != want.BatchId || got.RetryCount != int(want.RetryCount) || got.MaxRetries != int(want.MaxRetries) {
		t.Fatalf("调度/重试字段映射错误: %+v", got)
	}
	if len(got.DependsOn) != 1 || got.DependsOn[0] != "tsk-0" {
		t.Fatalf("depends_on 映射错误: %+v", got.DependsOn)
	}
	if got.Type != want.Type || got.Command != want.Command || got.Content != want.Content || got.Path != want.Path {
		t.Fatalf("载荷字段映射错误: %+v", got)
	}
	if got.ClaimedBy != want.ClaimedBy || got.DeadLetter || got.Timeout != int(want.Timeout) || got.RetryDelay != int(want.RetryDelay) {
		t.Fatalf("租约/死信/超时字段映射错误: %+v", got)
	}
}

// TestTaskSvcAdapter_ClaimNotFoundIsNoTask：task-svc 的 NotFound 归一为 (nil, nil)，
// 与本地 store.ClaimTask 无任务返回 nil 对 agent 同形（无任务 ≠ 故障）。
func TestTaskSvcAdapter_ClaimNotFoundIsNoTask(t *testing.T) {
	fake := &fakeTaskSvcClient{claimErr: status.Error(codes.NotFound, "no claimable task")}
	adapter := NewTaskSvcAgentRPC(fake)
	got, err := adapter.ClaimTaskRemote(context.Background(), "agent-1")
	if err != nil || got != nil {
		t.Fatalf("NotFound 须映射为 (nil,nil)，got (%v, %v)", got, err)
	}
}

// TestTaskSvcAdapter_ClaimErrorPassthrough：非 NotFound 错误原样透传（保留 gRPC code），
// 绝不吞成"无任务"。
func TestTaskSvcAdapter_ClaimErrorPassthrough(t *testing.T) {
	fake := &fakeTaskSvcClient{claimErr: status.Error(codes.Unavailable, "task-svc down")}
	adapter := NewTaskSvcAgentRPC(fake)
	got, err := adapter.ClaimTaskRemote(context.Background(), "agent-1")
	if got != nil || err == nil {
		t.Fatalf("不可用错误须透传，got (%v, %v)", got, err)
	}
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("gRPC code 须保留，got %v", status.Code(err))
	}
}

// TestTaskSvcAdapter_ClaimEmptyTaskIsNoTask：对侧返回空任务体按无可领任务处理，
// 不向 agent 下发空壳任务。
func TestTaskSvcAdapter_ClaimEmptyTaskIsNoTask(t *testing.T) {
	adapter := NewTaskSvcAgentRPC(&fakeTaskSvcClient{claimResp: &taskv1.Task{}})
	got, err := adapter.ClaimTaskRemote(context.Background(), "agent-1")
	if err != nil || got != nil {
		t.Fatalf("空任务体须映射为 (nil,nil)，got (%v, %v)", got, err)
	}
}

// TestTaskSvcAdapter_ReportFieldMapping 钉住 report 方向字段映射：proto.TaskResult →
// taskv1.TaskResult，claim_epoch 原样透传。
func TestTaskSvcAdapter_ReportFieldMapping(t *testing.T) {
	fake := &fakeTaskSvcClient{}
	adapter := NewTaskSvcAgentRPC(fake)
	fin := time.Date(2026, 12, 18, 8, 1, 0, 0, time.UTC)
	err := adapter.SubmitResultRemote(context.Background(), &proto.TaskResult{
		TaskID: "tsk-1", AgentID: "agent-1", ExitCode: 3,
		Stdout: "out", Stderr: "err", DurationMs: 120, FinishedAt: fin, ClaimEpoch: 7,
	})
	if err != nil {
		t.Fatalf("SubmitResultRemote: %v", err)
	}
	if len(fake.reportReqs) != 1 || fake.reportReqs[0].Result == nil {
		t.Fatalf("report 请求缺失: %+v", fake.reportReqs)
	}
	r := fake.reportReqs[0].Result
	if r.TaskId != "tsk-1" || r.AgentId != "agent-1" || r.ExitCode != 3 ||
		r.Stdout != "out" || r.Stderr != "err" || r.DurationMs != 120 {
		t.Fatalf("结果字段映射错误: %+v", r)
	}
	if r.ClaimEpoch != 7 {
		t.Fatalf("claim_epoch 须原样透传，got %d", r.ClaimEpoch)
	}
	if r.FinishedAt == nil || !r.FinishedAt.AsTime().Equal(fin) {
		t.Fatalf("finished_at 映射错误: %v", r.FinishedAt)
	}
}

// TestTaskSvcAdapter_ReportZeroFinishedAtFilled：FinishedAt 零值时按内嵌 TaskService
// 同一口径补当前时间（两侧口径一致，不向下传零值时间戳）。
func TestTaskSvcAdapter_ReportZeroFinishedAtFilled(t *testing.T) {
	fake := &fakeTaskSvcClient{}
	adapter := NewTaskSvcAgentRPC(fake)
	if err := adapter.SubmitResultRemote(context.Background(), &proto.TaskResult{TaskID: "t", AgentID: "a"}); err != nil {
		t.Fatalf("SubmitResultRemote: %v", err)
	}
	r := fake.reportReqs[0].Result
	if r.FinishedAt == nil || r.FinishedAt.AsTime().IsZero() {
		t.Fatalf("零值 FinishedAt 须补当前时间: %v", r.FinishedAt)
	}
}

// TestTaskSvcAdapter_ReportErrorPassthrough：上报失败原样透传。
func TestTaskSvcAdapter_ReportErrorPassthrough(t *testing.T) {
	fake := &fakeTaskSvcClient{reportErr: status.Error(codes.Unavailable, "task-svc down")}
	adapter := NewTaskSvcAgentRPC(fake)
	err := adapter.SubmitResultRemote(context.Background(), &proto.TaskResult{TaskID: "t", AgentID: "a"})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("report 错误须透传，got %v", err)
	}
}

// TestTaskSvcAdapter_NilClientExplicitError：未接线时显式报错（不是"无任务"，不 panic）。
func TestTaskSvcAdapter_NilClientExplicitError(t *testing.T) {
	adapter := NewTaskSvcAgentRPCFromProvider(func() TaskSvcAgentClient { return nil })
	if got, err := adapter.ClaimTaskRemote(context.Background(), "agent-1"); got != nil || err == nil {
		t.Fatalf("未接线须显式报错，got (%v, %v)", got, err)
	}
	if err := adapter.SubmitResultRemote(context.Background(), &proto.TaskResult{TaskID: "t", AgentID: "a"}); err == nil {
		t.Fatal("未接线时上报须显式报错")
	}
}

// newCutoverTestServer 构造带本地 store 的 PullTasks/ReportResult 测试服务端（不验签/不鉴权）。
func newCutoverTestServer(t *testing.T) (*GrpcServerImpl, store.Store) {
	t.Helper()
	st := store.NewMemoryStore()
	g := &GrpcServerImpl{Store: st, RequireAuth: false}
	return g, st
}

// TestPullTasks_RemoteBranchMappedTask：适配层开启时 PullTasks 走 task-svc，
// 返回字段经映射透传；本地 store 的任务不被消费（领取不回落本地）。
func TestPullTasks_RemoteBranchMappedTask(t *testing.T) {
	g, st := newCutoverTestServer(t)
	if _, err := st.CreateTask(context.Background(), &proto.Task{TaskID: "local-1", AgentID: "agent-1", Status: "pending"}); err != nil {
		t.Fatalf("seed local task: %v", err)
	}
	fake := &fakeTaskSvcClient{claimResp: fullTaskSvcTask()}
	g.TaskRPC = NewTaskSvcAgentRPC(fake)

	resp, err := g.PullTasks(context.Background(), &grpcx.PullTasksReq{AgentID: "agent-1"})
	if err != nil {
		t.Fatalf("PullTasks: %v", err)
	}
	if len(resp.Tasks) != 1 || resp.Tasks[0].TaskID != "tsk-1" || resp.Tasks[0].ClaimEpoch != 7 {
		t.Fatalf("远端任务未按映射返回: %+v", resp.Tasks)
	}
	// 本地 store 任务原封不动：代理路径绝不顺手消费本地队列。
	if local := st.ClaimTask(context.Background(), "agent-1"); local == nil || local.TaskID != "local-1" {
		t.Fatalf("本地任务不应被代理路径消费，got %+v", local)
	}
}

// TestPullTasks_RemoteErrorNoFallback：task-svc 不可用 ⇒ 错显式透传，
// 且**不回落**本地 store 直写（本地任务仍在队列，未被动过）。
func TestPullTasks_RemoteErrorNoFallback(t *testing.T) {
	g, st := newCutoverTestServer(t)
	if _, err := st.CreateTask(context.Background(), &proto.Task{TaskID: "local-1", AgentID: "agent-1", Status: "pending"}); err != nil {
		t.Fatalf("seed local task: %v", err)
	}
	g.TaskRPC = NewTaskSvcAgentRPC(&fakeTaskSvcClient{claimErr: status.Error(codes.Unavailable, "task-svc down")})

	_, err := g.PullTasks(context.Background(), &grpcx.PullTasksReq{AgentID: "agent-1"})
	if err == nil || !strings.Contains(err.Error(), "task-svc down") {
		t.Fatalf("远端错误须显式透传，got %v", err)
	}
	// 本地任务仍在（未被 fallback 领取，也未失败后补偿领取）。
	if local := st.ClaimTask(context.Background(), "agent-1"); local == nil || local.TaskID != "local-1" {
		t.Fatalf("task-svc 不可用时不得回落本地领取，got %+v", local)
	}
}

// TestPullTasks_DefaultPathUnchanged：适配层未接线（默认）时行为与接线前一致——
// 从本地 store 领取。这是"默认关闭零风险"的锚点测试。
func TestPullTasks_DefaultPathUnchanged(t *testing.T) {
	g, st := newCutoverTestServer(t)
	if _, err := st.CreateTask(context.Background(), &proto.Task{TaskID: "local-1", AgentID: "agent-1", Status: "pending"}); err != nil {
		t.Fatalf("seed local task: %v", err)
	}
	resp, err := g.PullTasks(context.Background(), &grpcx.PullTasksReq{AgentID: "agent-1"})
	if err != nil {
		t.Fatalf("PullTasks: %v", err)
	}
	if len(resp.Tasks) != 1 || resp.Tasks[0].TaskID != "local-1" {
		t.Fatalf("默认路径须仍从本地 store 领取: %+v", resp.Tasks)
	}
}

// TestReportResult_RemoteBranchMapped：适配层开启时上报代理到 task-svc（epoch 透传），
// 本地 store 不落结果。
func TestReportResult_RemoteBranchMapped(t *testing.T) {
	g, st := newCutoverTestServer(t)
	if _, err := st.CreateTask(context.Background(), &proto.Task{TaskID: "tsk-1", AgentID: "agent-1", Status: "running"}); err != nil {
		t.Fatalf("seed local task: %v", err)
	}
	fake := &fakeTaskSvcClient{}
	g.TaskRPC = NewTaskSvcAgentRPC(fake)

	if _, err := g.ReportResult(context.Background(), &proto.TaskResult{
		TaskID: "tsk-1", AgentID: "agent-1", ExitCode: 0, ClaimEpoch: 7, FinishedAt: time.Now(),
	}); err != nil {
		t.Fatalf("ReportResult: %v", err)
	}
	if len(fake.reportReqs) != 1 || fake.reportReqs[0].Result.ClaimEpoch != 7 ||
		fake.reportReqs[0].Result.TaskId != "tsk-1" || fake.reportReqs[0].Result.AgentId != "agent-1" {
		t.Fatalf("结果未按映射代理到 task-svc: %+v", fake.reportReqs)
	}
	// 本地 store 未落结果（任务状态未被本地 SubmitResult 改写）。
	if got := st.TaskByID(context.Background(), "tsk-1"); got == nil || got.Status == "done" {
		t.Fatalf("代理开启时本地 store 不应落结果，got %+v", got)
	}
}

// TestReportResult_RemoteErrorNoFallback：task-svc 不可用 ⇒ 错显式透传，本地 store 不落结果。
func TestReportResult_RemoteErrorNoFallback(t *testing.T) {
	g, st := newCutoverTestServer(t)
	if _, err := st.CreateTask(context.Background(), &proto.Task{TaskID: "tsk-1", AgentID: "agent-1", Status: "running"}); err != nil {
		t.Fatalf("seed local task: %v", err)
	}
	g.TaskRPC = NewTaskSvcAgentRPC(&fakeTaskSvcClient{reportErr: status.Error(codes.Unavailable, "task-svc down")})

	_, err := g.ReportResult(context.Background(), &proto.TaskResult{
		TaskID: "tsk-1", AgentID: "agent-1", ExitCode: 0, FinishedAt: time.Now(),
	})
	if err == nil || !strings.Contains(err.Error(), "task-svc down") {
		t.Fatalf("远端错误须显式透传，got %v", err)
	}
	if got := st.TaskByID(context.Background(), "tsk-1"); got == nil || got.Status == "done" {
		t.Fatalf("上报失败不得回落本地 store 落结果，got %+v", got)
	}
}

// TestReportResult_DefaultPathUnchanged：适配层未接线（默认）时上报仍落本地 store。
func TestReportResult_DefaultPathUnchanged(t *testing.T) {
	g, st := newCutoverTestServer(t)
	if _, err := st.CreateTask(context.Background(), &proto.Task{TaskID: "tsk-1", AgentID: "agent-1", Status: "running"}); err != nil {
		t.Fatalf("seed local task: %v", err)
	}
	if _, err := g.ReportResult(context.Background(), &proto.TaskResult{
		TaskID: "tsk-1", AgentID: "agent-1", ExitCode: 0, FinishedAt: time.Now(),
	}); err != nil {
		t.Fatalf("ReportResult: %v", err)
	}
	if got := st.TaskByID(context.Background(), "tsk-1"); got == nil || got.Status != "done" {
		t.Fatalf("默认路径须仍落本地 store（任务置 done），got %+v", got)
	}
}
