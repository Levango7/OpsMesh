package store

import (
	"context"
	"time"

	"github.com/Levango7/OpsMesh/pkg/taskbind"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

// approvalFingerprint hashes the approval-relevant fields of a task.
func approvalFingerprint(t *models.Task) string {
	return taskbind.Snapshot{
		TaskID: t.TaskID, TenantID: t.TenantID, AgentID: t.AgentID, Type: t.Type,
		Command: t.Command, Content: t.Content, Path: t.Path, Schedule: t.Schedule,
		Timeout: t.Timeout, RetryDelay: t.RetryDelay, MaxRetries: t.MaxRetries,
	}.Fingerprint()
}

func (s *MySQLStore) migrateApprovalSnapshots() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	statement, err := createTableStatement("task_approvals")
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, statement); err != nil {
		return err
	}
	return nil
}

type approvalRecord struct {
	approvedVersion int64
	fingerprint     string
}

func (m *MemoryStore) saveApprovalRecordLocked(taskID string, approvedVersion int64, fingerprint string) {
	if m.approvals == nil {
		m.approvals = make(map[string]approvalRecord)
	}
	m.approvals[taskID] = approvalRecord{approvedVersion: approvedVersion, fingerprint: fingerprint}
}

// approvalMismatchLocked reports whether an approved task's content differs
// from the snapshot written at approval time. Tasks without a snapshot
// (legacy approvals, or local controlplane approvals) are not blocked.
func (m *MemoryStore) approvalMismatchLocked(t *models.Task) bool {
	if !t.ApprovalRequired || t.ApprovedBy == "" {
		return false
	}
	rec, ok := m.approvals[t.TaskID]
	return ok && rec.fingerprint != approvalFingerprint(t)
}
