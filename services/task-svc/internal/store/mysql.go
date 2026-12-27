package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

// MySQLStore is a MySQL-backed implementation of all task-svc stores.
type MySQLStore struct {
	db *sql.DB
}

// NewMySQLStore creates a new MySQLStore with the given DSN.
func NewMySQLStore(dsn string) (*MySQLStore, error) {
	db, err := sql.Open("mysql", ensureParseTime(dsn))
	if err != nil {
		return nil, fmt.Errorf("failed to open mysql connection: %w", err)
	}
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to ping mysql: %w", err)
	}

	s := &MySQLStore{db: db}
	if err := s.migrateTasks(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to migrate mysql tasks: %w", err)
	}
	if err := s.migrateSchedules(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to migrate mysql schedules: %w", err)
	}
	// 任务周边五张表（结果/日志/批次/灰度）此前漏建：SQL 模式下批次视图恒 404、
	// 结果与日志静默不落库（见 migrateRecordTables 文件头）。
	if err := s.migrateRecordTables(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to migrate mysql record tables: %w", err)
	}
	if err := s.migrateApprovalSnapshots(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to migrate task approval snapshots: %w", err)
	}
	return s, nil
}

// Close closes the database connection.
func (s *MySQLStore) Close() error {
	return s.db.Close()
}

// NewStore creates a store based on configuration.
// If dbDSN is non-empty, it returns a MySQLStore; otherwise a MemoryStore.
func NewStore(dbDSN string) (*MySQLStore, error) {
	if dbDSN != "" {
		return NewMySQLStore(dbDSN)
	}
	return nil, nil
}

// jsonStringSlice marshals a string slice to JSON.
func jsonStringSlice(v []string) string {
	if v == nil {
		return "[]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// scanStringSlice scans a JSON string into a string slice.
func scanStringSlice(data []byte) []string {
	var s []string
	if len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, &s); err != nil {
		logx.Warn(context.Background(), "[store] scanStringSlice Unmarshal 失败", "service", "task-svc", "error", err.Error())
	}
	return s
}

// === TaskStore implementation ===

// CreateTask creates a task.
func (s *MySQLStore) CreateTask(t *models.Task) (*models.Task, error) {
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	if t.Status == "" {
		t.Status = models.TaskStatusPending
	}

	_, err := s.db.Exec(
		"INSERT INTO tasks (task_id, agent_id, tenant_id, type, command, content, path, status, claimed_by, claimed_at, claim_epoch, created_at, retry_count, max_retries, dead_letter, timeout, retry_delay, schedule, parent_id, depends_on, approval_required, approved_by, approved_at, batch_id, last_fired_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		t.TaskID, t.AgentID, t.TenantID, t.Type, t.Command, t.Content, t.Path, t.Status,
		t.ClaimedBy, nullTime(t.ClaimedAt), t.ClaimEpoch, t.CreatedAt, t.RetryCount, t.MaxRetries,
		t.DeadLetter, t.Timeout, t.RetryDelay, t.Schedule, t.ParentID,
		jsonStringSlice(t.DependsOn), t.ApprovalRequired, t.ApprovedBy, nullTime(t.ApprovedAt), t.BatchID,
		nullTime(t.LastFiredAt),
	)
	if err != nil {
		return nil, fmt.Errorf("insert task: %w", err)
	}
	return t, nil
}

// GetTask returns a task by ID.
func (s *MySQLStore) GetTask(taskID string) *models.Task {
	row := s.db.QueryRow(
		"SELECT task_id, agent_id, tenant_id, type, command, content, path, status, claimed_by, claimed_at, claim_epoch, created_at, retry_count, max_retries, dead_letter, timeout, retry_delay, schedule, parent_id, depends_on, approval_required, approved_by, approved_at, batch_id, version FROM tasks WHERE task_id = ?",
		taskID,
	)
	return s.scanTask(row)
}

func (s *MySQLStore) scanTask(row *sql.Row) *models.Task {
	var t models.Task
	var dependsOn []byte
	var deadLetter, approvalRequired int
	// NULL 兼容（与 scanTasks 同理由）：content/command/path/claimed_by/approved_by/batch_id/
	// claimed_at/approved_at 允许 NULL，裸承接遇 NULL 返回 nil 导致 GetTask/ClaimTask 404。
	var content, command, path, claimedBy, approvedBy, batchID sql.NullString
	var claimedAt, approvedAt sql.NullTime
	err := row.Scan(&t.TaskID, &t.AgentID, &t.TenantID, &t.Type, &command, &content, &path, &t.Status,
		&claimedBy, &claimedAt, &t.ClaimEpoch, &t.CreatedAt, &t.RetryCount, &t.MaxRetries,
		&deadLetter, &t.Timeout, &t.RetryDelay, &t.Schedule, &t.ParentID, &dependsOn,
		&approvalRequired, &approvedBy, &approvedAt, &batchID, &t.Version)
	if err != nil {
		logx.Warn(context.Background(), "[store] scanTask 失败", "service", "task-svc", "taskID", t.TaskID, "error", err.Error())
		return nil
	}
	if content.Valid {
		t.Content = content.String
	}
	if command.Valid {
		t.Command = command.String
	}
	if path.Valid {
		t.Path = path.String
	}
	if claimedBy.Valid {
		t.ClaimedBy = claimedBy.String
	}
	if claimedAt.Valid {
		t.ClaimedAt = claimedAt.Time
	}
	if approvedBy.Valid {
		t.ApprovedBy = approvedBy.String
	}
	if approvedAt.Valid {
		t.ApprovedAt = approvedAt.Time
	}
	if batchID.Valid {
		t.BatchID = batchID.String
	}
	t.DeadLetter = deadLetter != 0
	t.ApprovalRequired = approvalRequired != 0
	t.DependsOn = scanStringSlice(dependsOn)
	return &t
}

// ListTasks returns tasks with optional filtering.
func (s *MySQLStore) ListTasks(tenantID, status, agentID string, limit int) ([]*models.Task, error) {
	query := "SELECT task_id, agent_id, tenant_id, type, command, content, path, status, claimed_by, claimed_at, claim_epoch, created_at, retry_count, max_retries, dead_letter, timeout, retry_delay, schedule, parent_id, depends_on, approval_required, approved_by, approved_at, batch_id, version FROM tasks WHERE 1=1"
	args := []interface{}{}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}
	if agentID != "" {
		query += " AND agent_id = ?"
		args = append(args, agentID)
	}
	query += " ORDER BY created_at DESC"
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("query tasks: %w", err)
	}
	defer rows.Close()
	return s.scanTasks(rows)
}

func (s *MySQLStore) scanTasks(rows *sql.Rows) ([]*models.Task, error) {
	tasks := make([]*models.Task, 0)
	for rows.Next() {
		var t models.Task
		var dependsOn []byte
		var deadLetter, approvalRequired int
		// NULL 兼容：tasks 表 content/claimed_by/approved_by/batch_id/claimed_at/approved_at
		// 均允许 NULL（controlplane migrations/001 无 NOT NULL；直插种子行实测全 NULL），
		// 裸 string/time 承接遇 NULL 即 Scan 报错——continue 静默丢行导致整表不可见
		//（双轨观察第四次冒烟实测：AllTasks 返回空、影子评估恒 0）。
		// 与 controlplane sql_tasks.go 既有模式一致（content/command/path 用 NullString）。
		var content, command, path, claimedBy, approvedBy, batchID sql.NullString
		var claimedAt, approvedAt sql.NullTime
		if err := rows.Scan(&t.TaskID, &t.AgentID, &t.TenantID, &t.Type, &command, &content, &path, &t.Status,
			&claimedBy, &claimedAt, &t.ClaimEpoch, &t.CreatedAt, &t.RetryCount, &t.MaxRetries,
			&deadLetter, &t.Timeout, &t.RetryDelay, &t.Schedule, &t.ParentID, &dependsOn,
			&approvalRequired, &approvedBy, &approvedAt, &batchID, &t.Version); err != nil {
			return nil, fmt.Errorf("scan task: %w", err)
		}
		if content.Valid {
			t.Content = content.String
		}
		if command.Valid {
			t.Command = command.String
		}
		if path.Valid {
			t.Path = path.String
		}
		if claimedBy.Valid {
			t.ClaimedBy = claimedBy.String
		}
		if claimedAt.Valid {
			t.ClaimedAt = claimedAt.Time
		}
		if approvedBy.Valid {
			t.ApprovedBy = approvedBy.String
		}
		if approvedAt.Valid {
			t.ApprovedAt = approvedAt.Time
		}
		if batchID.Valid {
			t.BatchID = batchID.String
		}
		t.DeadLetter = deadLetter != 0
		t.ApprovalRequired = approvalRequired != 0
		t.DependsOn = scanStringSlice(dependsOn)
		tasks = append(tasks, &t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tasks: %w", err)
	}
	return tasks, nil
}

// ClaimTask atomically claims a pending task for an agent.
//
// 安全语义（Critical 修复）：严格按 agent_id 绑定领取——仅 status='pending' 且
// agent_id 精确等于请求 agent 的任务可被领取。原实现的 `OR agent_id = ”` 兜底
// 使任意 agent 可领取全部租户的"广播任务"（无租户条件的跨租户越权，任务内容可为
// 任意 shell 命令 = RCE 级越权）。task-svc 无 agent→tenant 映射表（schema 中仅有
// tenant_id 列，无 agents 表），调用方无法提供可验证的租户归属，故最严格的
// 可执行修复是移除广播兜底、强制 agent 绑定（消除越权路径）。
func (s *MySQLStore) ClaimTask(agentID string) *models.Task {
	tx, err := s.db.Begin()
	if err != nil {
		return nil
	}
	defer tx.Rollback()

	row := tx.QueryRow(
		"SELECT task_id, agent_id, tenant_id, type, command, content, path, status, claimed_by, claimed_at, claim_epoch, created_at, retry_count, max_retries, dead_letter, timeout, retry_delay, schedule, parent_id, depends_on, approval_required, approved_by, approved_at, batch_id, version FROM tasks WHERE status = 'pending' AND agent_id = ? ORDER BY created_at ASC LIMIT 1 FOR UPDATE",
		agentID,
	)
	t := s.scanTask(row)
	if t == nil {
		return nil
	}

	now := time.Now()
	_, err = tx.Exec(
		"UPDATE tasks SET status = ?, claimed_by = ?, claimed_at = ?, claim_epoch = claim_epoch + 1, version = version + 1 WHERE task_id = ?",
		models.TaskStatusClaimed, agentID, now, t.TaskID,
	)
	if err != nil {
		return nil
	}

	if err := tx.Commit(); err != nil {
		return nil
	}

	t.Status = models.TaskStatusClaimed
	t.ClaimedBy = agentID
	t.ClaimedAt = now
	t.ClaimEpoch++
	t.Version++
	return t
}

// ReportResult reports a task result.
func (s *MySQLStore) ReportResult(result *models.TaskResult) error {
	return s.reportResult(result, nil)
}

// ReportResultVersion reports a result only when the stored version matches
// the caller's expected version (inside the same transaction).
func (s *MySQLStore) ReportResultVersion(result *models.TaskResult, expectedVersion int64) error {
	return s.reportResult(result, &expectedVersion)
}

func (s *MySQLStore) reportResult(result *models.TaskResult, expectedVersion *int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var t models.Task
	var dependsOn []byte
	var deadLetter, approvalRequired int
	// NULL 兼容（与 scanTasks/scanTask 同理由）：content/command/path/claimed_by/approved_by/
	// batch_id/claimed_at/approved_at 允许 NULL，裸承接遇 NULL 返回 ErrTaskNotFound。
	var content, command, path, claimedBy, approvedBy, batchID sql.NullString
	var claimedAt, approvedAt sql.NullTime
	err = tx.QueryRow(
		"SELECT task_id, agent_id, tenant_id, type, command, content, path, status, claimed_by, claimed_at, claim_epoch, created_at, retry_count, max_retries, dead_letter, timeout, retry_delay, schedule, parent_id, depends_on, approval_required, approved_by, approved_at, batch_id, version FROM tasks WHERE task_id = ? FOR UPDATE",
		result.TaskID,
	).Scan(&t.TaskID, &t.AgentID, &t.TenantID, &t.Type, &command, &content, &path, &t.Status,
		&claimedBy, &claimedAt, &t.ClaimEpoch, &t.CreatedAt, &t.RetryCount, &t.MaxRetries,
		&deadLetter, &t.Timeout, &t.RetryDelay, &t.Schedule, &t.ParentID, &dependsOn,
		&approvalRequired, &approvedBy, &approvedAt, &batchID, &t.Version)
	if err != nil {
		return ErrTaskNotFound
	}
	if content.Valid {
		t.Content = content.String
	}
	if command.Valid {
		t.Command = command.String
	}
	if path.Valid {
		t.Path = path.String
	}
	if claimedBy.Valid {
		t.ClaimedBy = claimedBy.String
	}
	if claimedAt.Valid {
		t.ClaimedAt = claimedAt.Time
	}
	if approvedBy.Valid {
		t.ApprovedBy = approvedBy.String
	}
	if approvedAt.Valid {
		t.ApprovedAt = approvedAt.Time
	}
	if batchID.Valid {
		t.BatchID = batchID.String
	}
	t.DeadLetter = deadLetter != 0
	t.ApprovalRequired = approvalRequired != 0

	if result.ClaimEpoch != 0 && result.ClaimEpoch != t.ClaimEpoch {
		return ErrClaimEpochMismatch
	}
	if expectedVersion != nil && t.Version != *expectedVersion {
		return ErrTaskVersionConflict
	}

	if result.FinishedAt.IsZero() {
		result.FinishedAt = time.Now()
	}

	// 幂等去重：该 claim 是否已有失败结果记录（在 upsert 之前查，at-least-once 重试上报防重）。
	var prevFail int
	if qerr := tx.QueryRow(
		"SELECT COUNT(1) FROM task_results WHERE task_id = ? AND claim_epoch = ? AND exit_code != 0",
		result.TaskID, result.ClaimEpoch,
	).Scan(&prevFail); qerr != nil {
		return fmt.Errorf("check prior failure result: %w", qerr)
	}

	_, err = tx.Exec(
		"INSERT INTO task_results (task_id, agent_id, exit_code, stdout, stderr, duration_ms, finished_at, claim_epoch) VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON DUPLICATE KEY UPDATE agent_id = ?, exit_code = ?, stdout = ?, stderr = ?, duration_ms = ?, finished_at = ?, claim_epoch = ?",
		result.TaskID, result.AgentID, result.ExitCode, result.Stdout, result.Stderr, result.DurationMs, result.FinishedAt, result.ClaimEpoch,
		result.AgentID, result.ExitCode, result.Stdout, result.Stderr, result.DurationMs, result.FinishedAt, result.ClaimEpoch,
	)
	if err != nil {
		return fmt.Errorf("insert result: %w", err)
	}

	if result.ExitCode == 0 {
		t.Status = models.TaskStatusDone
	} else if prevFail > 0 {
		// 该 claim 的失败已记录过 ⇒ 这是重复上报，不重复计重试、不改状态（防提前死信）。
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
	}

	_, err = tx.Exec(
		"UPDATE tasks SET status = ?, retry_count = ?, dead_letter = ?, claimed_by = ?, claimed_at = ?, version = version + 1 WHERE task_id = ?",
		t.Status, t.RetryCount, t.DeadLetter, t.ClaimedBy, nullTime(t.ClaimedAt), t.TaskID,
	)
	if err != nil {
		return fmt.Errorf("update task status: %w", err)
	}

	return tx.Commit()
}

// CancelTask cancels a task.
func (s *MySQLStore) CancelTask(taskID, tenantID string) bool {
	query := "UPDATE tasks SET status = ?, version = version + 1 WHERE task_id = ? AND status NOT IN (?, ?)"
	args := []interface{}{models.TaskStatusCancelled, taskID, models.TaskStatusDone, models.TaskStatusFailed}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	if err != nil {
		logx.Warn(context.Background(), "[store] CancelTask RowsAffected 读取失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
	}
	return n > 0
}

// CancelTaskVersion cancels only if the caller's expected version matches.
func (s *MySQLStore) CancelTaskVersion(taskID, tenantID string, expectedVersion int64) bool {
	query := "UPDATE tasks SET status = ?, version = version + 1 WHERE task_id = ? AND status NOT IN (?, ?) AND version = ?"
	args := []interface{}{models.TaskStatusCancelled, taskID, models.TaskStatusDone, models.TaskStatusFailed, expectedVersion}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0
}

// ApproveTask approves a pending_approval task.
func (s *MySQLStore) ApproveTask(taskID, tenantID, approvedBy string) bool {
	now := time.Now()
	query := "UPDATE tasks SET status = ?, approved_by = ?, approved_at = ?, version = version + 1 WHERE task_id = ? AND status = ?"
	args := []interface{}{models.TaskStatusPending, approvedBy, now, taskID, models.TaskStatusPendingApproval}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	if err != nil {
		logx.Warn(context.Background(), "[store] ApproveTask RowsAffected 读取失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
	}
	return n > 0
}

// RejectTask rejects a pending_approval task.
func (s *MySQLStore) RejectTask(taskID, tenantID, rejectedBy string) bool {
	now := time.Now()
	query := "UPDATE tasks SET status = ?, approved_by = ?, approved_at = ?, version = version + 1 WHERE task_id = ? AND status = ?"
	args := []interface{}{models.TaskStatusRejected, rejectedBy, now, taskID, models.TaskStatusPendingApproval}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	if err != nil {
		logx.Warn(context.Background(), "[store] RejectTask RowsAffected 读取失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
	}
	return n > 0
}

// ApproveTaskVersion approves only if the caller's expected version still
// matches the row (optimistic CAS). False means conflict, not necessarily 404.
func (s *MySQLStore) ApproveTaskVersion(taskID, tenantID, approvedBy string, expectedVersion int64, approvalHash string) bool {
	tx, err := s.db.Begin()
	if err != nil {
		return false
	}
	defer tx.Rollback()
	query := "UPDATE tasks SET status = ?, approved_by = ?, approved_at = ?, version = version + 1 WHERE task_id = ? AND status = ? AND version = ?"
	args := []interface{}{models.TaskStatusPending, approvedBy, time.Now(), taskID, models.TaskStatusPendingApproval, expectedVersion}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	res, err := tx.Exec(query, args...)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false
	}
	if _, err := tx.Exec(
		"INSERT INTO task_approvals (task_id, tenant_id, approved_version, fingerprint) VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE tenant_id = VALUES(tenant_id), approved_version = VALUES(approved_version), fingerprint = VALUES(fingerprint)",
		taskID, tenantID, expectedVersion, approvalHash,
	); err != nil {
		return false
	}
	if err := tx.Commit(); err != nil {
		return false
	}
	return true
}

// RejectTaskVersion rejects only if the caller's expected version matches.
func (s *MySQLStore) RejectTaskVersion(taskID, tenantID, rejectedBy string, expectedVersion int64) bool {
	query := "UPDATE tasks SET status = ?, approved_by = ?, approved_at = ?, version = version + 1 WHERE task_id = ? AND status = ? AND version = ?"
	args := []interface{}{models.TaskStatusRejected, rejectedBy, time.Now(), taskID, models.TaskStatusPendingApproval, expectedVersion}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0
}

// GetTaskStatus returns a task by ID (alias for GetTask).
func (s *MySQLStore) GetTaskStatus(taskID string) *models.Task {
	return s.GetTask(taskID)
}

// AllTasks returns all tasks.
//
// 列清单含 last_fired_at（其余 SELECT 不含，故本方法走独立 scanAllTasks 而非
// 共用的 scanTasks）：供 scheduler fire 闭包与 ShadowLoop 只读评估——
// fire 的同分钟去重依赖 LastFiredAt（原 A-1 的 MySQLStore 里 tasks 表缺该列、
// 双轨观察实测影子每 tick 恒报 fire_would_fire=2——controlplane 回写的
// last_fired_at 影子侧读不到；2026-10-07 已把该列补进 task-svc 的 tasks 表，
// 既有库走 migration.go 的 ensureColumns 补列）。NULL 兼容：DATETIME NULL
// 用 sql.NullTime 承接。
func (s *MySQLStore) AllTasks() []*models.Task {
	rows, err := s.db.Query(
		"SELECT task_id, agent_id, tenant_id, type, command, content, path, status, claimed_by, claimed_at, claim_epoch, created_at, retry_count, max_retries, dead_letter, timeout, retry_delay, schedule, parent_id, depends_on, approval_required, approved_by, approved_at, batch_id, last_fired_at, version FROM tasks",
	)
	if err != nil {
		return nil
	}
	defer rows.Close()
	return s.scanAllTasks(rows)
}

// scanAllTasks 扫描含 last_fired_at 尾列的行集（仅 AllTasks 使用；
// 列序与 AllTasks 的 SELECT 严格对齐，与 scanTasks 的 24 列清单不同）。
func (s *MySQLStore) scanAllTasks(rows *sql.Rows) []*models.Task {
	var tasks []*models.Task
	for rows.Next() {
		var t models.Task
		var dependsOn []byte
		var deadLetter, approvalRequired int
		var lastFired sql.NullTime
		// NULL 兼容（与 scanTasks 同理由）：content/claimed_by/approved_by/batch_id/
		// claimed_at/approved_at 允许 NULL，裸承接遇 NULL 静默丢行。
		var content, command, path, claimedBy, approvedBy, batchID sql.NullString
		var claimedAt, approvedAt sql.NullTime
		if err := rows.Scan(&t.TaskID, &t.AgentID, &t.TenantID, &t.Type, &command, &content, &path, &t.Status,
			&claimedBy, &claimedAt, &t.ClaimEpoch, &t.CreatedAt, &t.RetryCount, &t.MaxRetries,
			&deadLetter, &t.Timeout, &t.RetryDelay, &t.Schedule, &t.ParentID, &dependsOn,
			&approvalRequired, &approvedBy, &approvedAt, &batchID, &lastFired, &t.Version); err != nil {
			continue
		}
		if content.Valid {
			t.Content = content.String
		}
		if command.Valid {
			t.Command = command.String
		}
		if path.Valid {
			t.Path = path.String
		}
		if claimedBy.Valid {
			t.ClaimedBy = claimedBy.String
		}
		if claimedAt.Valid {
			t.ClaimedAt = claimedAt.Time
		}
		if approvedBy.Valid {
			t.ApprovedBy = approvedBy.String
		}
		if approvedAt.Valid {
			t.ApprovedAt = approvedAt.Time
		}
		if batchID.Valid {
			t.BatchID = batchID.String
		}
		if lastFired.Valid {
			t.LastFiredAt = lastFired.Time
		}
		t.DeadLetter = deadLetter != 0
		t.ApprovalRequired = approvalRequired != 0
		t.DependsOn = scanStringSlice(dependsOn)
		tasks = append(tasks, &t)
	}
	return tasks
}

// UpdateTask 全字段回写（用于 scheduler fire/reclaim 等内部循环）。
//
// 返回值语义：true = 状态已落库（含「值无变化」的无操作更新）；false = 目标行不存在
// 或写失败。不用裸 RowsAffected>0 作判据的原因见函数末注释。
//
// 列清单含 last_fired_at：fire 闭包读 AllTasks() 时按该列做同分钟去重、内存里改
// t.LastFiredAt 后经本函数回写——清单不含它则去重永远不生效（同一 cron 分钟内每个
// tick 反复触发）。AllTasks() 读侧也含同名尾列，两侧一致性由 schema_drift_test 守住。
func (s *MySQLStore) UpdateTask(t *models.Task) bool {
	if t == nil || t.TaskID == "" {
		return false
	}
	// depends_on 是 JSON 列：空值必须写 "[]" 而不是 ""（后者 MySQL 报 3140 无效 JSON
	// 文本、整条 UPDATE 失败——fire/reclaim 回写因此静默不落库）。与 CreateTask 共用
	// jsonStringSlice，避免两处手搓 marshal 再次跑偏。
	dependsOn := jsonStringSlice(t.DependsOn)
	deadLetter, approvalRequired := 0, 0
	if t.DeadLetter {
		deadLetter = 1
	}
	if t.ApprovalRequired {
		approvalRequired = 1
	}
	res, err := s.db.Exec(
		`UPDATE tasks SET agent_id=?, type=?, command=?, content=?, path=?, status=?, claimed_by=?, claimed_at=?, claim_epoch=?, retry_count=?, max_retries=?, dead_letter=?, timeout=?, retry_delay=?, schedule=?, parent_id=?, depends_on=?, approval_required=?, approved_by=?, approved_at=?, batch_id=?, last_fired_at=?, version=version+1 WHERE task_id=?`,
		t.AgentID, t.Type, t.Command, t.Content, t.Path, t.Status, t.ClaimedBy, nullTime(t.ClaimedAt), t.ClaimEpoch, t.RetryCount, t.MaxRetries,
		deadLetter, t.Timeout, t.RetryDelay, t.Schedule, t.ParentID, dependsOn, approvalRequired, t.ApprovedBy, nullTime(t.ApprovedAt), t.BatchID, nullTime(t.LastFiredAt), t.TaskID,
	)
	if err != nil {
		logx.Error(context.Background(), "[store] UpdateTask 失败", err, "service", "task-svc", "taskID", t.TaskID)
		return false
	}
	n, err := res.RowsAffected()
	if err != nil {
		logx.Warn(context.Background(), "[store] UpdateTask RowsAffected 读取失败", "service", "task-svc", "taskID", t.TaskID, "error", err.Error())
	}
	if n > 0 {
		return true
	}
	// MySQL 对「值无变化的 UPDATE」返回 RowsAffected=0，与「目标行不存在」不可区分。
	// 调用方（main.go 的 fire/reclaim 循环）把 false 计为失败并出
	// task_scheduled_fire_failures 指标——把「无变化」误算成失败会让指标说谎。
	// 故 0 行时补一次存在性判定：false 只表示「行不存在或写失败」。
	var existsID string
	if err := s.db.QueryRow(`SELECT task_id FROM tasks WHERE task_id=?`, t.TaskID).Scan(&existsID); err != nil {
		return false
	}
	return true
}

// RetryDeadLetterTask 重新入队死信任务（TD-60 T-3）：DeadLetter=false、status=pending、
// retry_count=0、claimed_by/claimed_at 置 NULL。仅 DeadLetter=true 且 status=failed 且
// tenant 匹配时生效，返回是否更新。与 controlplane sqlstore RetryDeadLetterTask 同语义
// （claim_epoch 不复位——两侧行为一致）。
func (s *MySQLStore) RetryDeadLetterTask(taskID, tenantID string) bool {
	query := "UPDATE tasks SET status = ?, dead_letter = 0, retry_count = 0, claimed_by = NULL, claimed_at = NULL WHERE task_id = ? AND dead_letter = 1 AND status = ?"
	args := []interface{}{models.TaskStatusPending, taskID, models.TaskStatusFailed}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		logx.Warn(context.Background(), "[store] RetryDeadLetterTask 失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
		return false
	}
	n, err := res.RowsAffected()
	if err != nil {
		logx.Warn(context.Background(), "[store] RetryDeadLetterTask RowsAffected 读取失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
	}
	return n > 0
}

// DeleteTask 删除任务（死信清理等，TD-60 T-3）：仅 tenant 匹配时生效，返回是否删除。
func (s *MySQLStore) DeleteTask(taskID, tenantID string) bool {
	query := "DELETE FROM tasks WHERE task_id = ?"
	args := []interface{}{taskID}
	if tenantID != "" {
		query += " AND tenant_id = ?"
		args = append(args, tenantID)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		logx.Warn(context.Background(), "[store] DeleteTask 失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
		return false
	}
	n, err := res.RowsAffected()
	if err != nil {
		logx.Warn(context.Background(), "[store] DeleteTask RowsAffected 读取失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
	}
	return n > 0
}

// nullTime 把零值 time 序列化为 NULL（MySQL UPDATE 不接受 zero time；Status/Status 字段回写
// 时若 ClaimedAt 是零值需传 NULL）。
func nullTime(t time.Time) any {
	// MySQL TIMESTAMP 最小值为 '1970-01-01 00:00:01' UTC。
	// Go time.Time{} 零值（0001-01-01）和 protobuf Timestamp 零值转换后的
	// time.Unix(0,0)（1970-01-01 00:00:00）都早于此，必须转 NULL。
	if t.IsZero() || t.Unix() <= 0 {
		return nil
	}
	return t
}

// === ScheduleStore implementation ===

// CreateSchedule creates a schedule.
func (s *MySQLStore) CreateSchedule(sch *models.Schedule) (*models.Schedule, error) {
	if sch.CreatedAt.IsZero() {
		sch.CreatedAt = time.Now()
	}
	if sch.UpdatedAt.IsZero() {
		sch.UpdatedAt = time.Now()
	}

	_, err := s.db.Exec(
		"INSERT INTO schedules (id, tenant_id, name, cron_expr, task_type, command, content, path, agent_id, enabled, last_fired_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		sch.ID, sch.TenantID, sch.Name, sch.CronExpr, sch.TaskType, sch.Command, sch.Content,
		sch.Path, sch.AgentID, sch.Enabled, nullTime(sch.LastFiredAt), sch.CreatedAt, sch.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create schedule: %w", err)
	}
	return sch, nil
}

// GetSchedule returns a schedule by ID.
func (s *MySQLStore) GetSchedule(id string) *models.Schedule {
	var sch models.Schedule
	var enabled int
	var command, content sql.NullString
	var lastFired sql.NullTime
	err := s.db.QueryRow(
		"SELECT id, tenant_id, name, cron_expr, task_type, command, content, path, agent_id, enabled, last_fired_at, created_at, updated_at FROM schedules WHERE id = ?",
		id,
	).Scan(&sch.ID, &sch.TenantID, &sch.Name, &sch.CronExpr, &sch.TaskType, &command, &content,
		&sch.Path, &sch.AgentID, &enabled, &lastFired, &sch.CreatedAt, &sch.UpdatedAt)
	if err != nil {
		return nil
	}
	sch.Command, sch.Content = command.String, content.String
	sch.Enabled = enabled != 0
	if lastFired.Valid {
		sch.LastFiredAt = lastFired.Time
	}
	return &sch
}

// UpdateSchedule updates a schedule.
func (s *MySQLStore) UpdateSchedule(sch *models.Schedule) (*models.Schedule, error) {
	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM schedules WHERE id = ?", sch.ID).Scan(&count)
	if err != nil {
		return nil, fmt.Errorf("check schedule: %w", err)
	}
	if count == 0 {
		return nil, ErrScheduleNotFound
	}

	sch.UpdatedAt = time.Now()
	_, err = s.db.Exec(
		"UPDATE schedules SET tenant_id = ?, name = ?, cron_expr = ?, task_type = ?, command = ?, content = ?, path = ?, agent_id = ?, enabled = ?, last_fired_at = ?, updated_at = ? WHERE id = ?",
		sch.TenantID, sch.Name, sch.CronExpr, sch.TaskType, sch.Command, sch.Content,
		sch.Path, sch.AgentID, sch.Enabled, nullTime(sch.LastFiredAt), sch.UpdatedAt, sch.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("update schedule: %w", err)
	}
	return sch, nil
}

// DeleteSchedule deletes a schedule.
func (s *MySQLStore) DeleteSchedule(id string) bool {
	res, err := s.db.Exec("DELETE FROM schedules WHERE id = ?", id)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	if err != nil {
		logx.Warn(context.Background(), "[store] DeleteSchedule RowsAffected 读取失败", "service", "task-svc", "scheduleID", id, "error", err.Error())
	}
	return n > 0
}

// ListSchedules returns schedules, optionally filtered by tenant.
func (s *MySQLStore) ListSchedules(tenantID string) []*models.Schedule {
	query := "SELECT id, tenant_id, name, cron_expr, task_type, command, content, path, agent_id, enabled, last_fired_at, created_at, updated_at FROM schedules"
	args := []interface{}{}
	if tenantID != "" {
		query += " WHERE tenant_id = ?"
		args = append(args, tenantID)
	}
	query += " ORDER BY created_at DESC"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var schedules []*models.Schedule
	for rows.Next() {
		var sch models.Schedule
		// schedules 的 command/content 可空无DEFAULT、last_fired_at 显式 NULL——
		// 「还没触发过的定时任务」正是 last_fired_at 为 NULL 的常态。
		// 裸目标扫描会让这类行整行读不出来（continue 掉），即新建的定时任务在列表里看不到。
		var command, content sql.NullString
		var lastFiredAt sql.NullTime
		var enabled int
		if err := rows.Scan(&sch.ID, &sch.TenantID, &sch.Name, &sch.CronExpr, &sch.TaskType, &command, &content,
			&sch.Path, &sch.AgentID, &enabled, &lastFiredAt, &sch.CreatedAt, &sch.UpdatedAt); err != nil {
			continue
		}
		sch.Command, sch.Content, sch.LastFiredAt = command.String, content.String, lastFiredAt.Time
		sch.Enabled = enabled != 0
		schedules = append(schedules, &sch)
	}
	return schedules
}

// === ResultStore implementation ===

// SaveResult saves a task result.
//
// finished_at 走 nullTime（2026-10-15 真库实测暴露）：本方法无返回值且只留痕，
// 而零值 time.Time 会被 driver 序列化成 '0000-00-00'/'0001-01-01'——MySQL 严格模式
// 报 1292 ⇒ 整行写不进去、执行结果静默不落库（与 UpdateCanary 零值同一坑，
// 本文件 nullTime 的存在理由）。结果未跑完时 FinishedAt 正是零值。
func (s *MySQLStore) SaveResult(r *models.TaskResult) {
	finishedAt := nullTime(r.FinishedAt)
	if _, err := s.db.Exec(
		"INSERT INTO task_results (task_id, agent_id, exit_code, stdout, stderr, duration_ms, finished_at, claim_epoch) VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON DUPLICATE KEY UPDATE agent_id = ?, exit_code = ?, stdout = ?, stderr = ?, duration_ms = ?, finished_at = ?, claim_epoch = ?",
		r.TaskID, r.AgentID, r.ExitCode, r.Stdout, r.Stderr, r.DurationMs, finishedAt, r.ClaimEpoch,
		r.AgentID, r.ExitCode, r.Stdout, r.Stderr, r.DurationMs, finishedAt, r.ClaimEpoch,
	); err != nil {
		logx.Error(context.Background(), "[store] SaveResult best-effort exec 失败", err,
			"service", "task-svc", "taskID", r.TaskID, "agentID", r.AgentID)
	}
}

// GetTaskResult returns a task result by task ID.
func (s *MySQLStore) GetTaskResult(taskID string) *models.TaskResult {
	var r models.TaskResult
	// task_results 的 stdout/stderr 可空无 DEFAULT（命令无输出即无内容），
	// finished_at 显式 NULL（未跑完的任务没有结束时间）。
	// 裸目标扫描会让这类行读不出来——执行结果连退出码一起消失。
	var stdout, stderr sql.NullString
	var finishedAt sql.NullTime
	err := s.db.QueryRow(
		"SELECT task_id, agent_id, exit_code, stdout, stderr, duration_ms, finished_at, claim_epoch FROM task_results WHERE task_id = ?",
		taskID,
	).Scan(&r.TaskID, &r.AgentID, &r.ExitCode, &stdout, &stderr, &r.DurationMs, &finishedAt, &r.ClaimEpoch)
	if err != nil {
		return nil
	}
	r.Stdout, r.Stderr, r.FinishedAt = stdout.String, stderr.String, finishedAt.Time
	return &r
}

// ListTaskResults returns task results with optional filtering.
func (s *MySQLStore) ListTaskResults(tenantID, agentID string, limit int) []*models.TaskResult {
	query := "SELECT r.task_id, r.agent_id, r.exit_code, r.stdout, r.stderr, r.duration_ms, r.finished_at, r.claim_epoch FROM task_results r"
	args := []interface{}{}
	if tenantID != "" {
		query += " JOIN tasks t ON r.task_id = t.task_id WHERE t.tenant_id = ?"
		args = append(args, tenantID)
	}
	if agentID != "" {
		if tenantID != "" {
			query += " AND r.agent_id = ?"
		} else {
			query += " WHERE r.agent_id = ?"
		}
		args = append(args, agentID)
	}
	query += " ORDER BY r.finished_at DESC"
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var results []*models.TaskResult
	for rows.Next() {
		var r models.TaskResult
		// task_results 的 stdout/stderr 可空无 DEFAULT、finished_at 显式 NULL，
		// 与 GetTaskResult 同一组列——列表侧同样不能裸扫。
		var stdout, stderr sql.NullString
		var finishedAt sql.NullTime
		if err := rows.Scan(&r.TaskID, &r.AgentID, &r.ExitCode, &stdout, &stderr, &r.DurationMs, &finishedAt, &r.ClaimEpoch); err != nil {
			continue
		}
		r.Stdout, r.Stderr, r.FinishedAt = stdout.String, stderr.String, finishedAt.Time
		results = append(results, &r)
	}
	return results
}

// SaveLogs saves logs for a task.
func (s *MySQLStore) SaveLogs(taskID string, logs []models.LogLine) {
	if len(logs) == 0 {
		return
	}
	if _, err := s.db.Exec("DELETE FROM task_logs WHERE task_id = ?", taskID); err != nil {
		logx.Warn(context.Background(), "[store] SaveLogs 清理旧日志失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
	}
	for _, line := range logs {
		if _, err := s.db.Exec(
			"INSERT INTO task_logs (task_id, log_timestamp, level, message) VALUES (?, ?, ?, ?)",
			taskID, line.Timestamp, line.Level, line.Message,
		); err != nil {
			logx.Warn(context.Background(), "[store] SaveLogs best-effort exec 失败", "service", "task-svc", "taskID", taskID, "error", err.Error())
		}
	}
}

// GetTaskLogs returns logs for a task.
func (s *MySQLStore) GetTaskLogs(taskID string) []models.LogLine {
	rows, err := s.db.Query(
		"SELECT log_timestamp, level, message FROM task_logs WHERE task_id = ? ORDER BY id ASC",
		taskID,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var logs []models.LogLine
	for rows.Next() {
		var line models.LogLine
		// task_logs.message 可空无DEFAULT（空日志行是合法的）。
		// 裸目标扫描会让这类行整行读不出来——日志丢行，排障时看不到上下文。
		var message sql.NullString
		if err := rows.Scan(&line.Timestamp, &line.Level, &message); err != nil {
			continue
		}
		line.Message = message.String
		logs = append(logs, line)
	}
	return logs
}

// === BatchStore implementation ===

// CreateBatch creates a batch.
// payload 为空时写 NULL（MySQL 列可空），读回统一空串，与 Memory 模式空串语义一致。
func (s *MySQLStore) CreateBatch(b *models.BatchTask) *models.BatchTask {
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	payload := sql.NullString{String: b.Payload, Valid: b.Payload != ""}
	_, err := s.db.Exec(
		"INSERT INTO batches (batch_id, tenant_id, name, total_count, success_count, failed_count, pending_count, status, created_at, payload) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		b.BatchID, b.TenantID, b.Name, b.TotalCount, b.SuccessCount, b.FailedCount, b.PendingCount, b.Status, b.CreatedAt, payload,
	)
	if err != nil {
		return nil
	}
	return b
}

// GetBatch returns a batch by ID.
// payload 列可空（gRPC 批次/历史行）：sql.NullString 承接，NULL 读回空串。
func (s *MySQLStore) GetBatch(batchID string) *models.BatchTask {
	var b models.BatchTask
	var payload sql.NullString
	err := s.db.QueryRow(
		"SELECT batch_id, tenant_id, name, total_count, success_count, failed_count, pending_count, status, created_at, payload FROM batches WHERE batch_id = ?",
		batchID,
	).Scan(&b.BatchID, &b.TenantID, &b.Name, &b.TotalCount, &b.SuccessCount, &b.FailedCount, &b.PendingCount, &b.Status, &b.CreatedAt, &payload)
	if err != nil {
		return nil
	}
	if payload.Valid {
		b.Payload = payload.String
	}
	return &b
}

// UpdateBatch updates a batch.
func (s *MySQLStore) UpdateBatch(b *models.BatchTask) {
	if _, err := s.db.Exec(
		"UPDATE batches SET tenant_id = ?, name = ?, total_count = ?, success_count = ?, failed_count = ?, pending_count = ?, status = ? WHERE batch_id = ?",
		b.TenantID, b.Name, b.TotalCount, b.SuccessCount, b.FailedCount, b.PendingCount, b.Status, b.BatchID,
	); err != nil {
		logx.Error(context.Background(), "[store] UpdateBatch best-effort exec 失败", err,
			"service", "task-svc", "batchID", b.BatchID, "tenantID", b.TenantID)
	}
}

// ListBatches returns batches, optionally filtered by tenant.
func (s *MySQLStore) ListBatches(tenantID string) []*models.BatchTask {
	query := "SELECT batch_id, tenant_id, name, total_count, success_count, failed_count, pending_count, status, created_at FROM batches"
	args := []interface{}{}
	if tenantID != "" {
		query += " WHERE tenant_id = ?"
		args = append(args, tenantID)
	}
	query += " ORDER BY created_at DESC"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var batches []*models.BatchTask
	for rows.Next() {
		var b models.BatchTask
		if err := rows.Scan(&b.BatchID, &b.TenantID, &b.Name, &b.TotalCount, &b.SuccessCount, &b.FailedCount, &b.PendingCount, &b.Status, &b.CreatedAt); err != nil {
			continue
		}
		batches = append(batches, &b)
	}
	return batches
}

// AddTaskToBatch adds a task to a batch.
func (s *MySQLStore) AddTaskToBatch(batchID, taskID string) {
	if _, err := s.db.Exec(
		"INSERT IGNORE INTO batch_tasks (batch_id, task_id) VALUES (?, ?)",
		batchID, taskID,
	); err != nil {
		logx.Error(context.Background(), "[store] AddTaskToBatch best-effort exec 失败", err,
			"service", "task-svc", "batchID", batchID, "taskID", taskID)
	}
}

// GetBatchTasks returns task IDs in a batch.
func (s *MySQLStore) GetBatchTasks(batchID string) []string {
	rows, err := s.db.Query("SELECT task_id FROM batch_tasks WHERE batch_id = ?", batchID)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// === CanaryStore implementation ===

// canaryUpsert 灰度记录写入（建/改同一路径）：整条序列化进 payload。
// ON DUPLICATE 只改 tenant_id/payload，**不动 created_at**——与 MemoryStore 的
// 「已存在保留原创建时间」一致，重复创建不刷新灰度起点。
const canaryUpsert = "INSERT INTO canary_releases (canary_id, tenant_id, payload, created_at) " +
	"VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE tenant_id = ?, payload = ?"

// CreateCanary creates a canary release record.
func (s *MySQLStore) CreateCanary(c *models.CanaryRelease) *models.CanaryRelease {
	if c == nil {
		return nil
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now()
	}
	payload, err := json.Marshal(c)
	if err != nil {
		logx.Error(context.Background(), "[store] canary marshal 失败", err,
			"service", "task-svc", "canaryID", c.CanaryID)
		return nil
	}
	if _, err := s.db.Exec(canaryUpsert,
		c.CanaryID, c.TenantID, payload, c.CreatedAt, c.TenantID, payload,
	); err != nil {
		logx.Error(context.Background(), "[store] CreateCanary best-effort exec 失败", err,
			"service", "task-svc", "canaryID", c.CanaryID)
		return nil
	}
	return c
}

// GetCanary returns a canary release by ID.
//
// 载荷解不出来（存量行版本漂移 / 存储被截断）按「记录不存在」返回 nil——
// 不返回半条记录：半条会让调用方看到一个没有 phases 的灰度，比 404 更误导
// （与 controlplane batch_records.go loadTaskRecord 同口径）。
func (s *MySQLStore) GetCanary(canaryID string) *models.CanaryRelease {
	var payload []byte
	if err := s.db.QueryRow(
		"SELECT payload FROM canary_releases WHERE canary_id = ?",
		canaryID,
	).Scan(&payload); err != nil {
		return nil
	}
	var c models.CanaryRelease
	if err := json.Unmarshal(payload, &c); err != nil {
		logx.Warn(context.Background(), "[store] canary payload 解不出，按不存在处理", "service", "task-svc", "canaryID", canaryID, "error", err.Error())
		return nil
	}
	return &c
}

// UpdateCanary updates a canary release record (whole-record write).
//
// 零值 CreatedAt 必须补齐（CreateCanary 同样处理）：canaryUpsert 的 VALUES 把 c.CreatedAt
// 写进 created_at TIMESTAMP NOT NULL，而 go-sql-driver 会把 time.Time{} 序列化成
// '0001-01-01 00:00:00'——超出 TIMESTAMP 下界，严格模式下 MySQL 直接报 1292（本文件
// nullTime 的注释记的就是这个坑）。本方法无返回值且只留痕，若不补齐，一次推进会在
// 「记录被持久化前的历史行 / 外部构造的载荷」上静默丢失（HTTP 仍回 200），
// 而 MemoryStore.UpdateCanary 对同样入参是成功的——两个后端必须一致。
func (s *MySQLStore) UpdateCanary(c *models.CanaryRelease) {
	if c == nil {
		return
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now()
	}
	payload, err := json.Marshal(c)
	if err != nil {
		logx.Error(context.Background(), "[store] canary marshal 失败", err,
			"service", "task-svc", "canaryID", c.CanaryID)
		return
	}
	if _, err := s.db.Exec(canaryUpsert,
		c.CanaryID, c.TenantID, payload, c.CreatedAt, c.TenantID, payload,
	); err != nil {
		logx.Error(context.Background(), "[store] UpdateCanary best-effort exec 失败", err,
			"service", "task-svc", "canaryID", c.CanaryID)
	}
}

// ListCanaries returns canary releases, optionally filtered by tenant.
// 坏载荷跳过（不返回半条），与 GetCanary 同口径。
func (s *MySQLStore) ListCanaries(tenantID string) []*models.CanaryRelease {
	query := "SELECT payload FROM canary_releases"
	args := []interface{}{}
	if tenantID != "" {
		query += " WHERE tenant_id = ?"
		args = append(args, tenantID)
	}
	query += " ORDER BY created_at DESC"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []*models.CanaryRelease
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			continue
		}
		var c models.CanaryRelease
		if err := json.Unmarshal(payload, &c); err != nil {
			logx.Warn(context.Background(), "[store] canary payload 解不出，跳过该行", "service", "task-svc", "error", err.Error())
			continue
		}
		out = append(out, &c)
	}
	return out
}

// 编译期断言：MySQLStore 实现全部五个 store 接口。
// ReclaimTask conditionally requeues a stale running task. It only succeeds
// when the stored status and claim epoch still match the caller's snapshot;
// a late result from the previous claim epoch then fails the epoch check.
func (s *MySQLStore) ReclaimTask(taskID string, expectedEpoch, expectedVersion int64) bool {
	res, err := s.db.Exec(
		"UPDATE tasks SET status = ?, claimed_by = '', claimed_at = NULL, claim_epoch = claim_epoch + 1, version = version + 1 WHERE task_id = ? AND status = ? AND claim_epoch = ? AND version = ?",
		models.TaskStatusPending, taskID, models.TaskStatusRunning, expectedEpoch, expectedVersion,
	)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0
}

// MarkFired only updates last_fired_at, guarded by the per-minute window. It
// never rewrites the rest of the row from a possibly stale snapshot.
func (s *MySQLStore) MarkFired(taskID string, at time.Time, expectedVersion int64) bool {
	res, err := s.db.Exec(
		"UPDATE tasks SET last_fired_at = ?, version = version + 1 WHERE task_id = ? AND version = ? AND (last_fired_at IS NULL OR last_fired_at < ?)",
		at, taskID, expectedVersion, at.Truncate(time.Minute),
	)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0
}

var (
	_ TaskStore     = (*MySQLStore)(nil)
	_ ScheduleStore = (*MySQLStore)(nil)
	_ ResultStore   = (*MySQLStore)(nil)
	_ BatchStore    = (*MySQLStore)(nil)
	_ CanaryStore   = (*MySQLStore)(nil)
)

// ClaimTaskForTenant selects and claims one pending task for this agent inside
// the given tenant in a single transaction. Empty tenant never claims.
func (s *MySQLStore) ClaimTaskForTenant(agentID, tenantID string) *models.Task {
	if tenantID == "" {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil
	}
	defer tx.Rollback()
	row := tx.QueryRow(
		"SELECT task_id, agent_id, tenant_id, type, command, content, path, status, claimed_by, claimed_at, claim_epoch, created_at, retry_count, max_retries, dead_letter, timeout, retry_delay, schedule, parent_id, depends_on, approval_required, approved_by, approved_at, batch_id, version FROM tasks WHERE status = 'pending' AND agent_id = ? AND tenant_id = ? ORDER BY created_at ASC LIMIT 1 FOR UPDATE",
		agentID, tenantID,
	)
	t := s.scanTask(row)
	if t == nil {
		return nil
	}
	if t.ApprovalRequired {
		var fp string
		qerr := tx.QueryRow("SELECT fingerprint FROM task_approvals WHERE task_id = ?", t.TaskID).Scan(&fp)
		if qerr == nil && fp != approvalFingerprint(t) {
			if _, uerr := tx.Exec("UPDATE tasks SET status = ?, version = version + 1 WHERE task_id = ? AND tenant_id = ?", models.TaskStatusBlocked, t.TaskID, tenantID); uerr == nil {
				if cerr := tx.Commit(); cerr != nil {
					logx.Warn(context.Background(), "[store] claim blocked: commit failed", "service", "task-svc", "taskID", t.TaskID, "error", cerr.Error())
				}
			}
			logx.Warn(context.Background(), "[store] claim refused: approval fingerprint mismatch", "service", "task-svc", "taskID", t.TaskID)
			return nil
		}
		if qerr != nil && qerr != sql.ErrNoRows {
			logx.Warn(context.Background(), "[store] approval snapshot lookup failed; refusing claim", "service", "task-svc", "taskID", t.TaskID, "error", qerr.Error())
			return nil
		}
	}
	now := time.Now()
	if _, err := tx.Exec(
		"UPDATE tasks SET status = ?, claimed_by = ?, claimed_at = ?, claim_epoch = claim_epoch + 1, version = version + 1 WHERE task_id = ? AND tenant_id = ?",
		models.TaskStatusClaimed, agentID, now, t.TaskID, tenantID,
	); err != nil {
		return nil
	}
	if err := tx.Commit(); err != nil {
		return nil
	}
	t.Status = models.TaskStatusClaimed
	t.ClaimedBy = agentID
	t.ClaimedAt = now
	t.ClaimEpoch++
	t.Version++
	return t
}
