package approval

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// NotifierFunc 审批通知回调。
// 在状态变更后调用（已释放引擎锁，回调内可安全调用 Engine 方法）。
// action 取值：submit / approve / reject / cancel / timeout / step_advance。
type NotifierFunc func(req *ApprovalRequest, action string)

// Option Engine 构造选项。
type Option func(*Engine)

// WithNotifier 注入通知回调。
func WithNotifier(n NotifierFunc) Option {
	return func(e *Engine) { e.notifier = n }
}

// WithNow 注入时间函数（默认 time.Now），便于测试注入虚拟时钟。
func WithNow(fn func() time.Time) Option {
	return func(e *Engine) { e.now = fn }
}

// Engine 审批引擎：管理审批流定义与审批请求的状态机推进。
//
// 线程安全：所有公共方法通过 mu 保护 flows / requests / histories 索引。
// 通知回调在锁外执行，避免回调内再次调用 Engine 方法导致死锁。
type Engine struct {
	flows     map[string]*ApprovalFlow
	requests  map[string]*ApprovalRequest
	histories map[string]*History
	idemIndex map[string]string // 幂等键 → requestID（同租户内键需带租户前缀，见 idemCacheKey）
	mu        sync.RWMutex
	notifier  NotifierFunc
	now       func() time.Time
}

// New 构造审批引擎实例。
func New(opts ...Option) *Engine {
	e := &Engine{
		flows:     make(map[string]*ApprovalFlow),
		requests:  make(map[string]*ApprovalRequest),
		histories: make(map[string]*History),
		idemIndex: make(map[string]string),
		now:       time.Now,
	}
	for _, o := range opts {
		o(e)
	}
	return e
}

// nowTime 返回当前时间（兼容 now 为 nil 的边界情况）。
func (e *Engine) nowTime() time.Time {
	if e.now == nil {
		return time.Now()
	}
	return e.now()
}

// SetNotifier 运行时替换通知回调。线程安全。
func (e *Engine) SetNotifier(n NotifierFunc) {
	e.mu.Lock()
	e.notifier = n
	e.mu.Unlock()
}

// ========== 审批流 CRUD ==========

// ErrFlowNotFound 审批流不存在。
var ErrFlowNotFound = errors.New("approval: flow not found")

// ErrFlowExists 审批流 ID 已存在。
var ErrFlowExists = errors.New("approval: flow already exists")

// ErrRequestNotFound 审批请求不存在。
var ErrRequestNotFound = errors.New("approval: request not found")

// ErrRequestExists 审批请求 ID 已存在。
var ErrRequestExists = errors.New("approval: request already exists")

// ErrFlowInUse 仍有 pending 请求引用该审批流，删除被拒绝（fail-closed）。
var ErrFlowInUse = errors.New("approval: flow has pending requests, delete rejected")

// CreateFlow 创建审批流。
//   - 校验 flow.Validate()。
//   - ID 重复返回 ErrFlowExists。
//   - CreatedAt / UpdatedAt 为零值时填入当前时间。
func (e *Engine) CreateFlow(flow *ApprovalFlow) error {
	if err := flow.Validate(); err != nil {
		return err
	}
	now := e.nowTime()
	cp := cloneFlow(flow)
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now
	}

	e.mu.Lock()
	if _, exists := e.flows[cp.ID]; exists {
		e.mu.Unlock()
		return ErrFlowExists
	}
	e.flows[cp.ID] = cp
	e.mu.Unlock()
	return nil
}

// UpdateFlow 更新审批流。不存在返回 ErrFlowNotFound。
// 不影响已基于该流创建的进行中请求（请求持有创建时的快照）。
//
// 语义注记（2026-12-18，B-2 批次完成）：本副本已统一为**快照语义**——
// applyDecision/CheckTimeout/ListPendingApprovals 只认 Submit 写入请求的
// 创建时快照（RequestStep.Mode/Approvers/Timeout，经 SnapshotStep 还原），
// UpdateFlow/DeleteFlow 不改变在途请求的审批判定；与 task-svc 权威侧
// （services/task-svc/internal/approval）的 RequestStep/SnapshotStep 结构
// 与行为同构，两侧对账以该权威实现为准。无快照的存量请求回退 live flow
// （见 validateDecision 旧数据兼容注释）。
func (e *Engine) UpdateFlow(flow *ApprovalFlow) error {
	if err := flow.Validate(); err != nil {
		return err
	}
	now := e.nowTime()
	cp := cloneFlow(flow)
	cp.UpdatedAt = now

	e.mu.Lock()
	if _, exists := e.flows[cp.ID]; !exists {
		e.mu.Unlock()
		return ErrFlowNotFound
	}
	cp.CreatedAt = e.flows[cp.ID].CreatedAt // 保留原创建时间
	e.flows[cp.ID] = cp
	e.mu.Unlock()
	return nil
}

// DeleteFlow 删除审批流。不存在返回 ErrFlowNotFound。
// fail-closed：仍存在 Status=pending 的请求引用该流时返回 ErrFlowInUse，不落删除，
// 避免留下永远无法推进的孤儿 pending 请求；请求转为终态后可正常删除。
func (e *Engine) DeleteFlow(id string) error {
	e.mu.Lock()
	if _, exists := e.flows[id]; !exists {
		e.mu.Unlock()
		return ErrFlowNotFound
	}
	for _, r := range e.requests {
		if r.FlowID == id && r.Status == StatusPending {
			e.mu.Unlock()
			return ErrFlowInUse
		}
	}
	delete(e.flows, id)
	e.mu.Unlock()
	return nil
}

// GetFlow 按 ID 查询审批流。不存在返回 ErrFlowNotFound。
func (e *Engine) GetFlow(id string) (*ApprovalFlow, error) {
	e.mu.RLock()
	f, ok := e.flows[id]
	e.mu.RUnlock()
	if !ok {
		return nil, ErrFlowNotFound
	}
	return cloneFlow(f), nil
}

// ListFlows 列出指定租户的所有审批流，按 ID 升序。
// tenantID 为空时返回所有流。
func (e *Engine) ListFlows(tenantID string) []*ApprovalFlow {
	e.mu.RLock()
	out := make([]*ApprovalFlow, 0, len(e.flows))
	for _, f := range e.flows {
		if tenantID != "" && f.TenantID != tenantID {
			continue
		}
		out = append(out, cloneFlow(f))
	}
	e.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ========== 审批请求生命周期 ==========

// Submit 提交审批请求。
//   - 校验 req.Validate()。
//   - req.ID 重复返回 ErrRequestExists。
//   - 关联 FlowID 必须存在且 Enabled。
//   - 初始化 Status=pending、CurrentStep=1、各步骤快照。
//   - 触发 submit 通知。
func (e *Engine) Submit(req *ApprovalRequest) error {
	_, _, err := e.submit(req)
	return err
}

// idemCacheKey 把租户与幂等键拼成全局唯一键，避免不同租户使用相同键互相命中。
func idemCacheKey(tenantID, key string) string {
	return tenantID + "\x00" + key
}

// SubmitIdempotent 幂等提交审批请求。返回 (请求副本, 是否新建, error)：
//   - 首次提交：新建请求，created=true；
//   - 同租户同幂等键重复提交：返回首次请求，created=false，err=nil
//     （不新建、不重复通知——网络重试/双击安全）；
//   - 参数/流校验失败：err 非 nil。
//
// 幂等键检查在锁内进行，并发同键只会建一个请求。
func (e *Engine) SubmitIdempotent(req *ApprovalRequest) (*ApprovalRequest, bool, error) {
	return e.submit(req)
}

// submit 是 Submit / SubmitIdempotent 的共用实现，返回 (请求副本, 是否新建, error)。
func (e *Engine) submit(req *ApprovalRequest) (*ApprovalRequest, bool, error) {
	// Status 为空时视为 pending（调用方未显式设置）。
	if req.Status == "" {
		req.Status = StatusPending
	}
	if err := req.Validate(); err != nil {
		return nil, false, err
	}
	now := e.nowTime()

	e.mu.Lock()
	// 幂等键：同租户同键已提交过 → 返回原请求（锁内检查，并发安全）。
	var ikey string
	if req.IdempotencyKey != "" {
		ikey = idemCacheKey(req.TenantID, req.IdempotencyKey)
		if id, ok := e.idemIndex[ikey]; ok {
			if existing := e.requests[id]; existing != nil {
				e.mu.Unlock()
				return cloneRequest(existing), false, nil
			}
		}
	}
	if _, exists := e.requests[req.ID]; exists {
		e.mu.Unlock()
		return nil, false, ErrRequestExists
	}
	flow, ok := e.flows[req.FlowID]
	if !ok {
		e.mu.Unlock()
		return nil, false, ErrFlowNotFound
	}
	if !flow.Enabled {
		e.mu.Unlock()
		return nil, false, errors.New("approval: flow is disabled")
	}

	cp := *req
	cp.FlowName = flow.Name
	cp.Requester = cp.Operator
	cp.ResourceType = cp.TriggerType
	cp.ResourceID = cp.Target
	cp.Status = StatusPending
	cp.CurrentStep = 1
	// 创建时定格：Mode/Approvers/Timeout 从流定义快照进请求步骤，
	// 此后 UpdateFlow/DeleteFlow 不影响在途请求（与 task-svc 权威侧同构）。
	cp.Steps = make([]RequestStep, len(flow.Steps))
	for i := range flow.Steps {
		cp.Steps[i] = RequestStep{
			StepID:    flow.Steps[i].ID,
			Order:     flow.Steps[i].Order,
			Status:    StatusPending,
			Mode:      flow.Steps[i].Mode,
			Approvers: append([]string(nil), flow.Steps[i].Approvers...),
			Timeout:   flow.Steps[i].Timeout,
		}
		if flow.Steps[i].Order == 1 {
			cp.Steps[i].StartedAt = now
		}
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now

	e.requests[cp.ID] = &cp
	if ikey != "" {
		e.idemIndex[ikey] = cp.ID
	}
	hist := &History{RequestID: cp.ID}
	hist.Append(HistoryEntry{
		Timestamp: now,
		Action:    HistorySubmit,
		UserID:    cp.Operator,
		Comment:   "submit approval request",
	})
	e.histories[cp.ID] = hist
	e.mu.Unlock()

	e.notify(&cp, HistorySubmit)
	return &cp, true, nil
}

// VerifyApproved 执行前的二次校验：确认请求已批准，且租户/目标/详情与预期一致。
// 高危操作执行前调用本方法，防止"审批的是 A、执行的是 B"及跨租户越权。
func (e *Engine) VerifyApproved(requestID, tenantID, target, detail string) error {
	req, err := e.GetRequest(requestID)
	if err != nil {
		return err
	}
	if req.TenantID != tenantID {
		return fmt.Errorf("approval: request tenant mismatch (want %s, got %s)", tenantID, req.TenantID)
	}
	if req.Status != StatusApproved {
		return fmt.Errorf("approval: request not approved (status=%s)", req.Status)
	}
	if req.Target != target {
		return fmt.Errorf("approval request target mismatch (want %s, got %s)", target, req.Target)
	}
	if req.Detail != detail {
		return fmt.Errorf("approval request version mismatch (want %s, got %s)", detail, req.Detail)
	}
	return nil
}

// applyDecision 是 Approve / Reject 的共用实现。action ∈ {approve, reject}。
// 返回更新后的请求副本（用于通知）。
func (e *Engine) applyDecision(requestID, userID, comment, action string) (*ApprovalRequest, error) {
	now := e.nowTime()

	e.mu.Lock()
	req, ok := e.requests[requestID]
	if !ok {
		e.mu.Unlock()
		return nil, ErrRequestNotFound
	}
	if req.Status != StatusPending {
		e.mu.Unlock()
		return nil, ErrNotPending
	}
	// flow 传 nil：决策只认 Submit 写入的创建时快照，在途请求不随
	// UpdateFlow/DeleteFlow 改变语义（快照缺失由 validateDecision 兜底报错）。
	// 与 task-svc 权威侧同构。
	step, rs, err := validateDecision(req, nil, userID, now)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}

	// 追加决策。
	rs.Decisions = append(rs.Decisions, Decision{
		UserID:    userID,
		Action:    action,
		Comment:   comment,
		Timestamp: now,
	})
	req.UpdatedAt = now

	histEntry := HistoryEntry{
		Timestamp: now,
		Action:    action,
		UserID:    userID,
		StepID:    step.ID,
		Comment:   comment,
	}

	done, passed := evaluateStep(step, rs)
	notifyAction := action
	if done {
		if passed {
			rs.Status = StatusApproved
			// 推进到下一步或完成。
			if step.Order >= req.LastOrder() {
				req.Status = StatusApproved
				req.CurrentStep = step.Order + 1 // 标记越界=已完成
			} else {
				req.CurrentStep = step.Order + 1
				nextRS := req.StepByOrder(req.CurrentStep)
				if nextRS != nil {
					nextRS.StartedAt = now
				}
				notifyAction = HistoryStepAdvance
				histEntry.Action = HistoryStepAdvance
				histEntry.Comment = "step " + step.ID + " approved, advance to next step"
			}
		} else {
			rs.Status = StatusRejected
			req.Status = StatusRejected
		}
	}

	snapshot := *req
	// 深拷贝 Steps 供锁外通知。
	snapshot.Steps = make([]RequestStep, len(req.Steps))
	for i := range req.Steps {
		snapshot.Steps[i] = req.Steps[i]
		snapshot.Steps[i].Decisions = append([]Decision(nil), req.Steps[i].Decisions...)
	}

	if h := e.histories[requestID]; h != nil {
		h.Append(histEntry)
	}
	e.mu.Unlock()

	e.notify(&snapshot, notifyAction)
	return &snapshot, nil
}

// Approve 同意当前步骤的审批。
func (e *Engine) Approve(requestID, userID, comment string) error {
	_, err := e.applyDecision(requestID, userID, comment, ActionApprove)
	return err
}

// Reject 拒绝当前步骤的审批。任一拒绝即整体拒绝。
func (e *Engine) Reject(requestID, userID, comment string) error {
	_, err := e.applyDecision(requestID, userID, comment, ActionReject)
	return err
}

// Cancel 取消审批请求。仅 pending 状态可取消。
// userID 为取消操作人（通常为发起人）。
func (e *Engine) Cancel(requestID, userID string) error {
	now := e.nowTime()

	e.mu.Lock()
	req, ok := e.requests[requestID]
	if !ok {
		e.mu.Unlock()
		return ErrRequestNotFound
	}
	if req.Status != StatusPending {
		e.mu.Unlock()
		return ErrInvalidTransition
	}
	req.Status = StatusCancelled
	req.UpdatedAt = now
	snapshot := *req
	snapshot.Steps = make([]RequestStep, len(req.Steps))
	for i := range req.Steps {
		snapshot.Steps[i] = req.Steps[i]
		snapshot.Steps[i].Decisions = append([]Decision(nil), req.Steps[i].Decisions...)
	}
	if h := e.histories[requestID]; h != nil {
		h.Append(HistoryEntry{
			Timestamp: now,
			Action:    HistoryCancel,
			UserID:    userID,
			Comment:   "cancel approval request",
		})
	}
	e.mu.Unlock()

	e.notify(&snapshot, HistoryCancel)
	return nil
}

// CheckTimeout 检查请求当前步骤是否超时，超时则标记为 timeout 并整体拒绝。
// 返回 true 表示触发了超时处理。已终态或未超时返回 false。
//
// 调用方应周期性轮询 pending 请求调用此方法，或由外部定时器驱动。
func (e *Engine) CheckTimeout(requestID string) (bool, error) {
	now := e.nowTime()

	e.mu.Lock()
	req, ok := e.requests[requestID]
	if !ok {
		e.mu.Unlock()
		return false, ErrRequestNotFound
	}
	if req.Status != StatusPending {
		e.mu.Unlock()
		return false, nil
	}
	// 整体过期。
	if req.IsExpired(now) {
		req.Status = StatusTimeout
		req.UpdatedAt = now
		e.recordTimeout(req, "", now, "request expired")
		snapshot := *req
		e.mu.Unlock()
		e.notify(&snapshot, HistoryTimeout)
		return true, nil
	}
	// 步骤超时按创建时快照的 Timeout 判定，流定义此后变更不影响在途请求。
	rs := req.StepByOrder(req.CurrentStep)
	if rs == nil {
		e.mu.Unlock()
		return false, nil
	}
	step := rs.SnapshotStep()
	if step == nil {
		e.mu.Unlock()
		return false, nil
	}
	if !stepExpired(step, rs, now) {
		e.mu.Unlock()
		return false, nil
	}

	// 步骤超时 → 步骤 reject → 整体 reject（按任务要求"步骤超时自动 reject"）。
	rs.Status = StatusRejected
	req.Status = StatusRejected
	req.UpdatedAt = now
	e.recordTimeout(req, step.ID, now, "step "+step.ID+" timed out")
	snapshot := *req
	snapshot.Steps = make([]RequestStep, len(req.Steps))
	for i := range req.Steps {
		snapshot.Steps[i] = req.Steps[i]
		snapshot.Steps[i].Decisions = append([]Decision(nil), req.Steps[i].Decisions...)
	}
	e.mu.Unlock()

	e.notify(&snapshot, HistoryTimeout)
	return true, nil
}

// recordTimeout 在历史中追加超时条目。调用方须持锁。
func (e *Engine) recordTimeout(req *ApprovalRequest, stepID string, now time.Time, comment string) {
	if h := e.histories[req.ID]; h != nil {
		h.Append(HistoryEntry{
			Timestamp: now,
			Action:    HistoryTimeout,
			StepID:    stepID,
			Comment:   comment,
		})
	}
}

// GetRequest 按 ID 查询审批请求。不存在返回 ErrRequestNotFound。
func (e *Engine) GetRequest(id string) (*ApprovalRequest, error) {
	e.mu.RLock()
	req, ok := e.requests[id]
	e.mu.RUnlock()
	if !ok {
		return nil, ErrRequestNotFound
	}
	return cloneRequest(req), nil
}

// ListRequests 列出指定租户的审批请求，可选按状态过滤。
// tenantID 为空时返回所有租户；status 为空时返回所有状态。
// 按 CreatedAt 降序（最近优先）。
func (e *Engine) ListRequests(tenantID string, status string) []*ApprovalRequest {
	e.mu.RLock()
	out := make([]*ApprovalRequest, 0, len(e.requests))
	for _, r := range e.requests {
		if tenantID != "" && r.TenantID != tenantID {
			continue
		}
		if status != "" && string(r.Status) != status {
			continue
		}
		out = append(out, cloneRequest(r))
	}
	e.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// ListPendingApprovals 返回指定用户待审批的请求列表。
// 待审批定义：请求 pending 且用户属于当前步骤的 Approvers 且尚未在该步骤决策。
// 按 CreatedAt 升序（先提交先审批）。
func (e *Engine) ListPendingApprovals(userID string) []*ApprovalRequest {
	e.mu.RLock()
	out := make([]*ApprovalRequest, 0)
	for _, r := range e.requests {
		if r.Status != StatusPending {
			continue
		}
		// 待办可见性按创建时快照的审批人与模式判定，流定义此后变更不影响在途请求。
		rs := r.StepByOrder(r.CurrentStep)
		if rs == nil {
			continue
		}
		step := rs.SnapshotStep()
		if step == nil {
			continue
		}
		if !isApprover(step, userID) {
			continue
		}
		if rs.HasDecided(userID) {
			continue
		}
		// sequential 模式：仅当前应审批人可见。
		if step.Mode == StepSequential {
			if next := nextSequentialApprover(step, rs); next != "" && next != userID {
				continue
			}
		}
		out = append(out, cloneRequest(r))
	}
	e.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// GetHistory 返回指定请求的审批历史。不存在请求返回 ErrRequestNotFound。
func (e *Engine) GetHistory(requestID string) (*History, error) {
	e.mu.RLock()
	_, ok := e.requests[requestID]
	if !ok {
		e.mu.RUnlock()
		return nil, ErrRequestNotFound
	}
	h := e.histories[requestID]
	e.mu.RUnlock()
	if h == nil {
		return &History{RequestID: requestID}, nil
	}
	return cloneHistory(h), nil
}

// ========== 内部工具 ==========

// notify 调用通知回调（锁外）。nil 回调为空操作。
func (e *Engine) notify(req *ApprovalRequest, action string) {
	if e.notifier == nil {
		return
	}
	e.notifier(req, action)
}

// cloneRequest 深拷贝请求（含 Steps、Decisions 与快照审批人列表）。
func cloneRequest(r *ApprovalRequest) *ApprovalRequest {
	out := *r
	if r.Steps != nil {
		out.Steps = make([]RequestStep, len(r.Steps))
		for i := range r.Steps {
			out.Steps[i] = r.Steps[i]
			if r.Steps[i].Decisions != nil {
				out.Steps[i].Decisions = append([]Decision(nil), r.Steps[i].Decisions...)
			}
			if r.Steps[i].Approvers != nil {
				out.Steps[i].Approvers = append([]string(nil), r.Steps[i].Approvers...)
			}
		}
	}
	return &out
}

// cloneHistory 深拷贝历史。
func cloneHistory(h *History) *History {
	out := &History{RequestID: h.RequestID}
	if h.Timeline != nil {
		out.Timeline = append([]HistoryEntry(nil), h.Timeline...)
	}
	return out
}
