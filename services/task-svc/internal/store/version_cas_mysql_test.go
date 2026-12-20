package store

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

// Opt-in real MySQL integration test for the version CAS write paths.
func TestVersionCASMySQL(t *testing.T) {
	dsn := os.Getenv("TASK_SVC_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set TASK_SVC_TEST_MYSQL_DSN to run real-MySQL version CAS verification")
	}
	s, err := NewMySQLStore(dsn)
	if err != nil {
		t.Fatalf("NewMySQLStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	mk := func(id, status string, epoch int64) {
		if _, err := s.CreateTask(&models.Task{
			TaskID: id, AgentID: "agent-" + suffix, TenantID: "tenant-a",
			Type: models.TaskTypeShell, Command: "echo hi", Status: status, ClaimEpoch: epoch,
		}); err != nil {
			t.Fatalf("CreateTask %s: %v", id, err)
		}
	}

	approveID := "cas-approve-" + suffix
	mk(approveID, models.TaskStatusPendingApproval, 0)
	if !s.ApproveTaskVersion(approveID, "tenant-a", "u1", 0, "hash-approve") {
		t.Fatal("approve with matching version should win")
	}
	if s.ApproveTaskVersion(approveID, "tenant-a", "u2", 0, "hash-approve") || s.RejectTaskVersion(approveID, "tenant-a", "u2", 0) {
		t.Fatal("stale approval/reject version must lose")
	}
	if got := s.GetTask(approveID); got == nil || got.Status != models.TaskStatusPending || got.Version != 1 || got.ApprovedBy != "u1" {
		t.Fatalf("unexpected approve result: %+v", got)
	}

	rejectID := "cas-reject-" + suffix
	mk(rejectID, models.TaskStatusPendingApproval, 0)
	if !s.RejectTaskVersion(rejectID, "tenant-a", "u1", 0) || s.RejectTaskVersion(rejectID, "tenant-a", "u2", 0) {
		t.Fatal("reject version CAS failed")
	}
	if got := s.GetTask(rejectID); got == nil || got.Status != models.TaskStatusRejected || got.Version != 1 {
		t.Fatalf("unexpected reject result: %+v", got)
	}

	cancelID := "cas-cancel-" + suffix
	mk(cancelID, models.TaskStatusPending, 0)
	if !s.CancelTaskVersion(cancelID, "tenant-a", 0) || s.CancelTaskVersion(cancelID, "tenant-a", 0) {
		t.Fatal("cancel version CAS failed")
	}
	if got := s.GetTask(cancelID); got == nil || got.Status != models.TaskStatusCancelled || got.Version != 1 {
		t.Fatalf("unexpected cancel result: %+v", got)
	}

	reclaimID := "cas-reclaim-" + suffix
	mk(reclaimID, models.TaskStatusRunning, 5)
	if s.ReclaimTask(reclaimID, 4, 0) || s.ReclaimTask(reclaimID, 5, 99) {
		t.Fatal("stale epoch/version must not reclaim")
	}
	if !s.ReclaimTask(reclaimID, 5, 0) {
		t.Fatal("matching epoch+version should reclaim")
	}
	if got := s.GetTask(reclaimID); got == nil || got.Status != models.TaskStatusPending || got.ClaimEpoch != 6 || got.Version != 1 || got.ClaimedBy != "" {
		t.Fatalf("unexpected reclaim result: %+v", got)
	}

	fireID := "cas-fire-" + suffix
	mk(fireID, models.TaskStatusPending, 0)
	base := time.Date(2026, 1, 1, 12, 0, 10, 0, time.UTC)
	if !s.MarkFired(fireID, base, 0) {
		t.Fatal("first scheduled fire should win")
	}
	if s.MarkFired(fireID, base.Add(time.Second), 1) {
		t.Fatal("same-minute second fire must lose")
	}
	if !s.MarkFired(fireID, base.Add(time.Minute+time.Second), 1) {
		t.Fatal("next-minute fire should win")
	}
	if got := s.GetTask(fireID); got == nil || got.Version != 2 {
		t.Fatalf("fire version not incremented: %+v", got)
	}
}
