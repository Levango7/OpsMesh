package approval

import (
	"errors"
	"testing"
	"time"
)

// 本文件钉住 B-2 批次统一的「创建时快照」语义，与 task-svc 权威侧
// （services/task-svc/internal/approval）的快照测试同构对齐：
//   - Submit 时把流定义的 Mode/Approvers/Timeout 快照进请求步骤；
//   - 决策/超时/待办只认快照，UpdateFlow/DeleteFlow 不影响在途请求；
//   - 旧数据（无快照）兼容：validateDecision 回退 live flow，引擎决策路径 fail-closed。

// TestSnapshotSemantics_UpdateFlowDoesNotAffectInFlight 钉住「创建时快照」语义：
// Submit 后 UpdateFlow 改审批人/模式/超时，在途请求仍按提交时的快照推进；
// 快照字段（Mode/Approvers/Timeout）随请求携带，不再回查 live flow。
// （与 task-svc engine_test.go 同名用例逐点同构。）
func TestSnapshotSemantics_UpdateFlowDoesNotAffectInFlight(t *testing.T) {
	e, _ := newTestEngine()
	f := newFlow("f1", "t1", TriggerShell, StepAnyOf, "alice")
	f.Steps[0].Timeout = 10 * time.Minute
	if err := e.CreateFlow(f); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}
	if err := e.Submit(newRequest("r1", "f1", "t1", TriggerShell, "ops")); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// 中途改流：换审批人 alice→u9、anyof→sequential、超时 10m→1h。
	uf := newFlow("f1", "t1", TriggerShell, StepSequential, "u9")
	uf.Steps[0].Timeout = time.Hour
	if err := e.UpdateFlow(uf); err != nil {
		t.Fatalf("UpdateFlow: %v", err)
	}

	// 快照外审批人 u9 不能批在途请求。
	if err := e.Approve("r1", "u9", ""); !errors.Is(err, ErrNotApprover) {
		t.Fatalf("snapshot-external approver u9: %v want %v", err, ErrNotApprover)
	}
	// 原快照审批人 alice 仍可批。
	if err := e.Approve("r1", "alice", ""); err != nil {
		t.Fatalf("in-flight request should follow snapshot, alice approve: %v", err)
	}
	got, _ := e.GetRequest("r1")
	if got.Steps[0].Timeout != 10*time.Minute {
		t.Errorf("in-flight step Timeout = %v want snapshot 10m (flow widened to 1h must not apply)", got.Steps[0].Timeout)
	}
	if got.Steps[0].Mode != StepAnyOf {
		t.Errorf("in-flight step Mode = %q want snapshot anyof (flow changed to sequential must not apply)", got.Steps[0].Mode)
	}

	// 更新后提交的请求按新定义快照。
	if err := e.Submit(newRequest("r2", "f1", "t1", TriggerShell, "ops")); err != nil {
		t.Fatalf("Submit r2: %v", err)
	}
	if err := e.Approve("r2", "alice", ""); !errors.Is(err, ErrNotApprover) {
		t.Errorf("new request should follow new flow, alice approve: %v want %v", err, ErrNotApprover)
	}
	if err := e.Approve("r2", "u9", ""); err != nil {
		t.Errorf("new request new approver u9 should be able to approve: %v", err)
	}
}

// TestSnapshotSemantics_PendingApprovalsFollowSnapshot 钉住待办列表的快照口径：
// UpdateFlow 换审批人后，在途请求的待办仍归快照中的原审批人。
func TestSnapshotSemantics_PendingApprovalsFollowSnapshot(t *testing.T) {
	e, _ := newTestEngine()
	if err := e.CreateFlow(newFlow("f1", "t1", TriggerShell, StepSequential, "alice", "bob")); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}
	if err := e.Submit(newRequest("r1", "f1", "t1", TriggerShell, "ops")); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if err := e.UpdateFlow(newFlow("f1", "t1", TriggerShell, StepSequential, "u9")); err != nil {
		t.Fatalf("UpdateFlow: %v", err)
	}
	if got := e.ListPendingApprovals("alice"); len(got) != 1 || got[0].ID != "r1" {
		t.Errorf("after UpdateFlow alice pending = %d want r1 (snapshot approver)", len(got))
	}
	if got := e.ListPendingApprovals("u9"); len(got) != 0 {
		t.Errorf("snapshot-external approver u9 pending = %d want 0", len(got))
	}
}

// TestSubmit_InitializesStateSnapshot 钉住 Submit 定格行为：
// 各步骤快照携带流定义的 Mode/Approvers/Timeout，第一步 StartedAt=提交时刻。
func TestSubmit_InitializesStateSnapshot(t *testing.T) {
	e, _ := newTestEngine()
	f := newMultiStepFlow("f1", "t1", TriggerDeploy, StepSequential, []string{"alice", "bob"}, StepAnyOf, []string{"carol"})
	f.Steps[0].Timeout = 10 * time.Minute
	if err := e.CreateFlow(f); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}
	if err := e.Submit(newRequest("r1", "f1", "t1", TriggerDeploy, "ops")); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	got, err := e.GetRequest("r1")
	if err != nil {
		t.Fatalf("GetRequest: %v", err)
	}
	if len(got.Steps) != 2 {
		t.Fatalf("steps len = %d want 2", len(got.Steps))
	}
	if got.Steps[0].Mode != StepSequential || len(got.Steps[0].Approvers) != 2 ||
		got.Steps[0].Approvers[0] != "alice" || got.Steps[0].Approvers[1] != "bob" ||
		got.Steps[0].Timeout != 10*time.Minute {
		t.Errorf("step1 snapshot = %+v want Mode=sequential Approvers=[alice bob] Timeout=10m", got.Steps[0])
	}
	if got.Steps[1].Mode != StepAnyOf || len(got.Steps[1].Approvers) != 1 || got.Steps[1].Approvers[0] != "carol" || got.Steps[1].Timeout != 0 {
		t.Errorf("step2 snapshot = %+v want Mode=anyof Approvers=[carol] Timeout=0", got.Steps[1])
	}
	if got.Steps[0].StartedAt.IsZero() {
		t.Error("step1 StartedAt should be set at submit time")
	}
	if !got.Steps[1].StartedAt.IsZero() {
		t.Error("step2 not started yet, StartedAt should be zero")
	}
	// 快照审批人是深拷贝：改流定义不影响已提交请求。
	f.Steps[0].Approvers[0] = "tampered"
	if got.Steps[0].Approvers[0] != "alice" {
		t.Error("snapshot approvers should be independent of flow definition")
	}
}

// TestCheckTimeout_FollowsSnapshot 钉住步骤超时按快照 Timeout 判定：
// UpdateFlow 放宽/收紧超时都不影响在途请求的超时节奏。
func TestCheckTimeout_FollowsSnapshot(t *testing.T) {
	e, advance := newTestEngine()
	f := newFlow("f1", "t1", TriggerShell, StepAnyOf, "alice")
	f.Steps[0].Timeout = 10 * time.Minute
	if err := e.CreateFlow(f); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}
	if err := e.Submit(newRequest("r1", "f1", "t1", TriggerShell, "ops")); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// UpdateFlow 把超时放宽到 1h：在途请求仍按快照 10m 超时。
	uf := newFlow("f1", "t1", TriggerShell, StepAnyOf, "alice")
	uf.Steps[0].Timeout = time.Hour
	if err := e.UpdateFlow(uf); err != nil {
		t.Fatalf("UpdateFlow: %v", err)
	}

	advance(9 * time.Minute)
	if fired, _ := e.CheckTimeout("r1"); fired {
		t.Error("should not fire at 9min (snapshot timeout is 10m)")
	}
	advance(2 * time.Minute)
	fired, err := e.CheckTimeout("r1")
	if err != nil {
		t.Fatalf("CheckTimeout: %v", err)
	}
	if !fired {
		t.Error("should fire at 11min by snapshot timeout despite flow widened to 1h")
	}
	got, _ := e.GetRequest("r1")
	if got.Status != StatusRejected {
		t.Errorf("status = %q want rejected", got.Status)
	}
}

// TestLegacyRequest_NoSnapshotCompat 钉住旧数据（无快照）兼容定义：
//   - 包级 validateDecision：请求步骤缺快照（Mode 为零值）时回退 live flow 校验
//     （与 task-svc 权威侧 validateDecision 回退逻辑同构，其 TestValidateDecision
//     用无 Mode 的 RequestStep 走的就是该回退路径）；
//   - 引擎决策路径：applyDecision 固定传 flow=nil（权威实现如此），无快照请求
//     fail-closed 返回 ErrStepNotActive；
//   - CheckTimeout：无快照请求不触发步骤超时（返回 false, nil）。
//
// 引擎为内存态、无持久化，重启即重建，因此生产不存在跨重启的存量无快照请求；
// 该兼容路径服务两类来源：直接构造的 RequestStep（测试/调用方）与回归防御。
func TestLegacyRequest_NoSnapshotCompat(t *testing.T) {
	now := time.Now()

	// ① 包级回退：无快照步骤 → live flow 校验通过。
	flow := &ApprovalFlow{
		ID: "f1", Name: "f", TenantID: "t1", TriggerType: TriggerShell,
		Steps: []ApprovalStep{
			{ID: "s1", Name: "s1", Order: 1, Mode: StepAnyOf, Approvers: []string{"alice"}},
		},
	}
	legacyReq := &ApprovalRequest{
		ID: "r1", FlowID: "f1", TenantID: "t1", TriggerType: TriggerShell,
		Operator: "ops", Status: StatusPending, CurrentStep: 1,
		Steps: []RequestStep{{StepID: "s1", Order: 1, Status: StatusPending, StartedAt: now}},
	}
	step, rs, err := validateDecision(legacyReq, flow, "alice", now)
	if err != nil {
		t.Fatalf("legacy request without snapshot should fall back to live flow: %v", err)
	}
	if step == nil || rs == nil || step.ID != "s1" {
		t.Fatalf("fallback should return live flow step, got step=%+v rs=%+v", step, rs)
	}

	// ② 引擎决策路径 fail-closed：无快照请求不能审批。
	e := New()
	_ = e.CreateFlow(newFlow("f2", "t1", TriggerShell, StepAnyOf, "alice"))
	e.mu.Lock()
	e.requests["legacy"] = &ApprovalRequest{
		ID: "legacy", FlowID: "f2", TenantID: "t1", TriggerType: TriggerShell,
		Operator: "ops", Status: StatusPending, CurrentStep: 1,
		Steps: []RequestStep{{StepID: "s1", Order: 1, Status: StatusPending, StartedAt: now}},
	}
	e.histories["legacy"] = &History{RequestID: "legacy"}
	e.mu.Unlock()
	if err := e.Approve("legacy", "alice", ""); !errors.Is(err, ErrStepNotActive) {
		t.Errorf("engine decision on snapshot-less request: %v want %v (fail-closed, authority semantics)", err, ErrStepNotActive)
	}

	// ③ CheckTimeout：无快照请求不触发步骤超时。
	if fired, err := e.CheckTimeout("legacy"); fired || err != nil {
		t.Errorf("CheckTimeout on snapshot-less request = (%v, %v) want (false, nil)", fired, err)
	}
}

// TestSnapshotStep_MirrorAnchor 钉住两侧同构锚点：
// RequestStep 快照字段与 SnapshotStep 还原行为，与 task-svc 权威侧
// request.go 的 RequestStep/SnapshotStep 逐字段同形（命名/零值语义一致）。
func TestSnapshotStep_MirrorAnchor(t *testing.T) {
	// 非零 Mode → 还原为等价步骤定义。
	rs := RequestStep{
		StepID:    "s1",
		Order:     2,
		Mode:      StepCountersign,
		Approvers: []string{"alice", "bob"},
		Timeout:   5 * time.Minute,
	}
	got := rs.SnapshotStep()
	if got == nil {
		t.Fatal("SnapshotStep should not be nil when Mode is set")
	}
	if got.ID != "s1" || got.Order != 2 || got.Mode != StepCountersign ||
		len(got.Approvers) != 2 || got.Approvers[0] != "alice" || got.Approvers[1] != "bob" ||
		got.Timeout != 5*time.Minute {
		t.Errorf("SnapshotStep = %+v want mirrored step definition", got)
	}
	// Mode 为零值（未携带快照）→ nil，由调用方回退/报错。
	empty := RequestStep{StepID: "s1", Order: 1}
	if empty.SnapshotStep() != nil {
		t.Error("SnapshotStep should return nil when Mode is zero (legacy data)")
	}
}
