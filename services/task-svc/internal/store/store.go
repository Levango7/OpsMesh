package store

import (
	"sync"
	"time"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

// TaskStore is the interface for task persistence.
type TaskStore interface {
	CreateTask(t *models.Task) (*models.Task, error)
	GetTask(taskID string) *models.Task
	ListTasks(tenantID, status, agentID string, limit int) ([]*models.Task, error)
	ClaimTask(agentID string) *models.Task
	ReportResult(result *models.TaskResult) error
	CancelTask(taskID, tenantID string) bool
	ApproveTask(taskID, tenantID, approvedBy string) bool
	RejectTask(taskID, tenantID, rejectedBy string) bool
	GetTaskStatus(taskID string) *models.Task
	AllTasks() []*models.Task
	// UpdateTask 更新任务全字段（用于 scheduler fire/reclaim 等内部循环回写 LastFiredAt/状态）。
	// 按 TaskID 匹配；不存在返回 false。A-1 阶段仅 task-svc scheduler 闭包使用。
	//
	// 返回值契约（两后端必须一致，2026-10-09 对齐）：true = 行存在且状态已落库，
	// **含「值无变化」的无操作更新**；false 只表示「行不存在或写失败」。
	// 不要用 SQL 的 RowsAffected>0 直接当判据——MySQL 对无变化 UPDATE 返回 0，
	// 会让调用方把无操作误计为失败（main.go 的 fire/reclaim 失败计数与
	// task_scheduled_fire_failures 指标直接吃这个布尔）。
	UpdateTask(t *models.Task) bool
	// Scheduler CAS operations（乐观并发）：以 expectedEpoch/expectedVersion 等预期值做条件更新，
	// 避免 fire/reclaim 的陈旧全行回写覆盖并发状态变更。
	ReclaimTask(taskID string, expectedEpoch, expectedVersion int64) bool
	MarkFired(taskID string, at time.Time, expectedVersion int64) bool
	// RetryDeadLetterTask 重新入队死信任务（TD-60 T-3）：DeadLetter=false、status=pending、
	// retry_count=0、清除 ClaimedBy/ClaimedAt。仅 DeadLetter=true 且 status=failed 且
	// tenant 匹配时生效，返回是否更新。与 controlplane store 契约（model/contract.go）同形。
	RetryDeadLetterTask(taskID, tenantID string) bool
	// DeleteTask 删除任务（死信清理等，TD-60 T-3）：仅 tenant 匹配时生效，返回是否删除。
	// 与 controlplane store.DeleteTask 同语义（不校验 DeadLetter 位——由 HTTP 层决定暴露口径）。
	DeleteTask(taskID, tenantID string) bool
}

// ScheduleStore is the interface for schedule persistence.
type ScheduleStore interface {
	CreateSchedule(s *models.Schedule) (*models.Schedule, error)
	GetSchedule(id string) *models.Schedule
	UpdateSchedule(s *models.Schedule) (*models.Schedule, error)
	DeleteSchedule(id string) bool
	ListSchedules(tenantID string) []*models.Schedule
}

// ResultStore is the interface for result persistence.
type ResultStore interface {
	SaveResult(r *models.TaskResult)
	GetTaskResult(taskID string) *models.TaskResult
	ListTaskResults(tenantID, agentID string, limit int) []*models.TaskResult
	SaveLogs(taskID string, logs []models.LogLine)
	GetTaskLogs(taskID string) []models.LogLine
}

// BatchStore is the interface for batch persistence.
type BatchStore interface {
	CreateBatch(b *models.BatchTask) *models.BatchTask
	GetBatch(batchID string) *models.BatchTask
	UpdateBatch(b *models.BatchTask)
	ListBatches(tenantID string) []*models.BatchTask
	AddTaskToBatch(batchID string, taskID string)
	GetBatchTasks(batchID string) []string
}

// CanaryStore is the interface for canary release persistence (in-memory index).
type CanaryStore interface {
	CreateCanary(c *models.CanaryRelease) *models.CanaryRelease
	GetCanary(canaryID string) *models.CanaryRelease
	UpdateCanary(c *models.CanaryRelease)
	ListCanaries(tenantID string) []*models.CanaryRelease
}

// MemoryStore is an in-memory implementation of all stores.
type MemoryStore struct {
	mu        sync.RWMutex
	tasks     map[string]*models.Task
	results   map[string]*models.TaskResult
	logs      map[string][]models.LogLine
	schedules map[string]*models.Schedule
	batches   map[string]*models.BatchTask
	batchTask map[string][]string
	canaries  map[string]*models.CanaryRelease
	approvals map[string]approvalRecord
}

// NewMemoryStore creates a new MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		tasks:     make(map[string]*models.Task),
		results:   make(map[string]*models.TaskResult),
		logs:      make(map[string][]models.LogLine),
		schedules: make(map[string]*models.Schedule),
		batches:   make(map[string]*models.BatchTask),
		batchTask: make(map[string][]string),
		canaries:  make(map[string]*models.CanaryRelease),
		approvals: make(map[string]approvalRecord),
	}
}

// CreateTask creates a task.
func (m *MemoryStore) CreateTask(t *models.Task) (*models.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	if t.Status == "" {
		t.Status = models.TaskStatusPending
	}
	cp := *t
	m.tasks[t.TaskID] = &cp
	return t, nil
}

// GetTask returns a task by ID.
func (m *MemoryStore) GetTask(taskID string) *models.Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return nil
	}
	cp := *t
	return &cp
}

// ListTasks returns tasks with optional filtering.
func (m *MemoryStore) ListTasks(tenantID, status, agentID string, limit int) ([]*models.Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*models.Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		if tenantID != "" && t.TenantID != tenantID {
			continue
		}
		if status != "" && t.Status != status {
			continue
		}
		if agentID != "" && t.AgentID != agentID {
			continue
		}
		cp := *t
		out = append(out, &cp)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// ClaimTask atomically claims a pending task for an agent.
//
// 安全语义（Critical 修复）：严格按 AgentID 绑定领取——仅 status=pending 且
// t.AgentID 精确等于请求 agent 的任务可被领取。原实现的 `|| t.AgentID == ""`
// 兜底使任意 agent 可领取全部租户的"广播任务"（无租户条件的跨租户越权，
// 任务内容可为任意 shell 命令 = RCE 级越权），与 MySQLStore.ClaimTask 同步移除。
func (m *MemoryStore) ClaimTask(agentID string) *models.Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.Status == models.TaskStatusPending && t.AgentID == agentID {
			if m.approvalMismatchLocked(t) {
				t.Status = models.TaskStatusBlocked
				t.Version++
				continue
			}
			t.Status = models.TaskStatusClaimed
			t.ClaimedBy = agentID
			t.ClaimedAt = time.Now()
			t.ClaimEpoch++
			t.Version++
			cp := *t
			return &cp
		}
	}
	return nil
}

// ClaimTaskForTenant is ClaimTask scoped inside one tenant. The filter is part
// of the same locked selection, so a same-named agent in another tenant can
// never be claimed by this call.
func (m *MemoryStore) ClaimTaskForTenant(agentID, tenantID string) *models.Task {
	if tenantID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.Status == models.TaskStatusPending && t.AgentID == agentID && t.TenantID == tenantID {
			if m.approvalMismatchLocked(t) {
				t.Status = models.TaskStatusBlocked
				t.Version++
				continue
			}
			t.Status = models.TaskStatusClaimed
			t.ClaimedBy = agentID
			t.ClaimedAt = time.Now()
			t.ClaimEpoch++
			t.Version++
			cp := *t
			return &cp
		}
	}
	return nil
}

// ReclaimTask requeues a stale running task only if the caller's snapshot
// still matches the task's status and claim epoch. It bumps the epoch so a
// report from the old execution cannot be accepted after requeue.
func (m *MemoryStore) ReclaimTask(taskID string, expectedEpoch, expectedVersion int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.Status != models.TaskStatusRunning || t.ClaimEpoch != expectedEpoch || t.Version != expectedVersion {
		return false
	}
	t.Status = models.TaskStatusPending
	t.ClaimedAt = time.Time{}
	t.ClaimedBy = ""
	t.ClaimEpoch++
	t.Version++
	return true
}

// MarkFired records a scheduled fire only once per minute window, without
// rewriting any other column (no stale full-row overwrite).
func (m *MemoryStore) MarkFired(taskID string, at time.Time, expectedVersion int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.Version != expectedVersion {
		return false
	}
	if !t.LastFiredAt.IsZero() && !t.LastFiredAt.Before(at.Truncate(time.Minute)) {
		return false
	}
	t.LastFiredAt = at
	t.Version++
	return true
}

// ReportResult reports a task result.
func (m *MemoryStore) ReportResult(result *models.TaskResult) error {
	return m.reportResult(result, nil)
}

// ReportResultVersion reports a result only when the task version still
// matches the caller's expected version.
func (m *MemoryStore) ReportResultVersion(result *models.TaskResult, expectedVersion int64) error {
	return m.reportResult(result, &expectedVersion)
}

func (m *MemoryStore) reportResult(result *models.TaskResult, expectedVersion *int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[result.TaskID]
	if !ok {
		return ErrTaskNotFound
	}
	if result.ClaimEpoch != 0 && result.ClaimEpoch != t.ClaimEpoch {
		return ErrClaimEpochMismatch
	}
	if expectedVersion != nil && t.Version != *expectedVersion {
		return ErrTaskVersionConflict
	}
	prev := m.results[result.TaskID]
	m.results[result.TaskID] = result
	if result.ExitCode == 0 {
		t.Status = models.TaskStatusDone
		t.Version++
	} else if prev != nil && prev.ClaimEpoch == result.ClaimEpoch && prev.ExitCode != 0 {
		// 该 claim 的失败已记录过 ⇒ 这是重复上报（at-least-once 重试上报），
		// 不重复计重试、不改状态，防止「一次真失败 + 一次重复上报」被误判多次重试而提前死信。
	} else {
		t.RetryCount++
		if t.RetryCount >= t.MaxRetries {
			t.Status = models.TaskStatusFailed
			t.DeadLetter = true
		} else {
			t.Status = models.TaskStatusPending
			t.ClaimedBy = ""
			t.ClaimedAt = time.Time{}
		}
		t.Version++
	}
	return nil
}

// CancelTask cancels a task.
func (m *MemoryStore) CancelTask(taskID, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if t.Status == models.TaskStatusDone || t.Status == models.TaskStatusFailed {
		return false
	}
	t.Status = models.TaskStatusCancelled
	t.Version++
	return true
}

// CancelTaskVersion is CancelTask with an optimistic version check.
func (m *MemoryStore) CancelTaskVersion(taskID, tenantID string, expectedVersion int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.Version != expectedVersion {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if t.Status == models.TaskStatusDone || t.Status == models.TaskStatusFailed {
		return false
	}
	t.Status = models.TaskStatusCancelled
	t.Version++
	return true
}

// ApproveTask approves a pending_approval task.
func (m *MemoryStore) ApproveTask(taskID, tenantID, approvedBy string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if t.Status != models.TaskStatusPendingApproval {
		return false
	}
	t.Status = models.TaskStatusPending
	t.ApprovedBy = approvedBy
	t.ApprovedAt = time.Now()
	t.Version++
	return true
}

// ApproveTaskVersion is ApproveTask with an optimistic version check.
func (m *MemoryStore) ApproveTaskVersion(taskID, tenantID, approvedBy string, expectedVersion int64, approvalHash string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.Version != expectedVersion || t.Status != models.TaskStatusPendingApproval {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	t.Status = models.TaskStatusPending
	t.ApprovedBy = approvedBy
	t.ApprovedAt = time.Now()
	t.Version++
	m.saveApprovalRecordLocked(taskID, expectedVersion, approvalHash)
	return true
}

// RejectTask rejects a pending_approval task.
func (m *MemoryStore) RejectTask(taskID, tenantID, rejectedBy string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if t.Status != models.TaskStatusPendingApproval {
		return false
	}
	t.Status = models.TaskStatusRejected
	t.ApprovedBy = rejectedBy
	t.ApprovedAt = time.Now()
	t.Version++
	return true
}

// RejectTaskVersion is RejectTask with an optimistic version check.
func (m *MemoryStore) RejectTaskVersion(taskID, tenantID, rejectedBy string, expectedVersion int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.Version != expectedVersion || t.Status != models.TaskStatusPendingApproval {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	t.Status = models.TaskStatusRejected
	t.ApprovedBy = rejectedBy
	t.ApprovedAt = time.Now()
	t.Version++
	return true
}

// GetTaskStatus returns a task by ID (alias for GetTask).
func (m *MemoryStore) GetTaskStatus(taskID string) *models.Task {
	return m.GetTask(taskID)
}

// AllTasks returns all tasks.
func (m *MemoryStore) AllTasks() []*models.Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*models.Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		cp := *t
		out = append(out, &cp)
	}
	return out
}

// UpdateTask 全字段回写（用于 scheduler fire/reclaim 等内部循环回写 LastFiredAt/状态）。
// 按 TaskID 匹配；不存在返回 false。A-1 阶段仅 task-svc scheduler 闭包使用。
func (m *MemoryStore) UpdateTask(t *models.Task) bool {
	if t == nil || t.TaskID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.tasks[t.TaskID]
	if !ok {
		return false
	}
	_ = existing
	m.tasks[t.TaskID] = t
	return true
}

// RetryDeadLetterTask 重新入队死信任务（TD-60 T-3）：DeadLetter=false、status=pending、
// retry_count=0、清除 ClaimedBy/ClaimedAt。仅 DeadLetter=true 且 status=failed 且
// tenant 匹配时生效，返回是否更新（与 controlplane memory store 同语义、锁内完成）。
func (m *MemoryStore) RetryDeadLetterTask(taskID, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	if !t.DeadLetter || t.Status != models.TaskStatusFailed {
		return false
	}
	t.DeadLetter = false
	t.Status = models.TaskStatusPending
	t.RetryCount = 0
	t.ClaimedBy = ""
	t.ClaimedAt = time.Time{}
	return true
}

// DeleteTask 删除任务（死信清理等，TD-60 T-3）：仅 tenant 匹配时生效，返回是否删除。
// 结果/日志记录不级联删除——与 controlplane store.DeleteTask 同口径（任务行消失即
// DLQ 不可见；历史结果是否保留由调用方语义决定，本删除路径不扩大影响面）。
func (m *MemoryStore) DeleteTask(taskID, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return false
	}
	if tenantID != "" && t.TenantID != tenantID {
		return false
	}
	delete(m.tasks, taskID)
	return true
}

// CreateSchedule creates a schedule.
func (m *MemoryStore) CreateSchedule(s *models.Schedule) (*models.Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now()
	}
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = time.Now()
	}
	cp := *s
	m.schedules[s.ID] = &cp
	return s, nil
}

// GetSchedule returns a schedule by ID.
func (m *MemoryStore) GetSchedule(id string) *models.Schedule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.schedules[id]
	if !ok {
		return nil
	}
	cp := *s
	return &cp
}

// UpdateSchedule updates a schedule.
func (m *MemoryStore) UpdateSchedule(s *models.Schedule) (*models.Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.schedules[s.ID]; !ok {
		return nil, ErrScheduleNotFound
	}
	s.UpdatedAt = time.Now()
	cp := *s
	m.schedules[s.ID] = &cp
	return s, nil
}

// DeleteSchedule deletes a schedule.
func (m *MemoryStore) DeleteSchedule(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.schedules[id]; !ok {
		return false
	}
	delete(m.schedules, id)
	return true
}

// ListSchedules returns schedules, optionally filtered by tenant.
func (m *MemoryStore) ListSchedules(tenantID string) []*models.Schedule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*models.Schedule, 0, len(m.schedules))
	for _, s := range m.schedules {
		if tenantID != "" && s.TenantID != tenantID {
			continue
		}
		cp := *s
		out = append(out, &cp)
	}
	return out
}

// SaveResult saves a task result.
func (m *MemoryStore) SaveResult(r *models.TaskResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.results[r.TaskID] = r
}

// GetTaskResult returns a task result by task ID.
func (m *MemoryStore) GetTaskResult(taskID string) *models.TaskResult {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.results[taskID]
	if !ok {
		return nil
	}
	cp := *r
	return &cp
}

// ListTaskResults returns task results with optional filtering.
func (m *MemoryStore) ListTaskResults(tenantID, agentID string, limit int) []*models.TaskResult {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*models.TaskResult, 0, len(m.results))
	for _, r := range m.results {
		if agentID != "" && r.AgentID != agentID {
			continue
		}
		cp := *r
		out = append(out, &cp)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// SaveLogs saves logs for a task.
func (m *MemoryStore) SaveLogs(taskID string, logs []models.LogLine) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs[taskID] = logs
}

// GetTaskLogs returns logs for a task.
func (m *MemoryStore) GetTaskLogs(taskID string) []models.LogLine {
	m.mu.RLock()
	defer m.mu.RUnlock()
	logs, ok := m.logs[taskID]
	if !ok {
		return nil
	}
	out := make([]models.LogLine, len(logs))
	copy(out, logs)
	return out
}

// CreateBatch creates a batch.
func (m *MemoryStore) CreateBatch(b *models.BatchTask) *models.BatchTask {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	cp := *b
	m.batches[b.BatchID] = &cp
	return b
}

// GetBatch returns a batch by ID.
func (m *MemoryStore) GetBatch(batchID string) *models.BatchTask {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.batches[batchID]
	if !ok {
		return nil
	}
	cp := *b
	return &cp
}

// UpdateBatch updates a batch.
func (m *MemoryStore) UpdateBatch(b *models.BatchTask) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.batches[b.BatchID] = b
}

// ListBatches returns batches, optionally filtered by tenant.
func (m *MemoryStore) ListBatches(tenantID string) []*models.BatchTask {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*models.BatchTask, 0, len(m.batches))
	for _, b := range m.batches {
		if tenantID != "" && b.TenantID != tenantID {
			continue
		}
		cp := *b
		out = append(out, &cp)
	}
	return out
}

// AddTaskToBatch adds a task to a batch.
func (m *MemoryStore) AddTaskToBatch(batchID, taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.batchTask[batchID] = append(m.batchTask[batchID], taskID)
}

// GetBatchTasks returns task IDs in a batch.
func (m *MemoryStore) GetBatchTasks(batchID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids, ok := m.batchTask[batchID]
	if !ok {
		return nil
	}
	out := make([]string, len(ids))
	copy(out, ids)
	return out
}

// ============================================================================
// CanaryStore 实现（内存索引，对齐 controlplane batchStore.canaries）
// ============================================================================

// CreateCanary creates a canary release record.
func (m *MemoryStore) CreateCanary(c *models.CanaryRelease) *models.CanaryRelease {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now()
	}
	cp := *c
	m.canaries[c.CanaryID] = &cp
	return c
}

// GetCanary returns a canary release by ID.
func (m *MemoryStore) GetCanary(canaryID string) *models.CanaryRelease {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.canaries[canaryID]
	if !ok {
		return nil
	}
	cp := *c
	return &cp
}

// UpdateCanary updates a canary release record.
func (m *MemoryStore) UpdateCanary(c *models.CanaryRelease) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.canaries[c.CanaryID] = c
}

// ListCanaries returns canary releases, optionally filtered by tenant.
func (m *MemoryStore) ListCanaries(tenantID string) []*models.CanaryRelease {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*models.CanaryRelease, 0, len(m.canaries))
	for _, c := range m.canaries {
		if tenantID != "" && c.TenantID != tenantID {
			continue
		}
		cp := *c
		out = append(out, &cp)
	}
	return out
}
