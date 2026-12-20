package store

import (
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestTaskVersionIncrementsOnTransitions(t *testing.T) {
	m := NewMemoryStore()
	mk := func(id, status string, epoch int64) *models.Task {
		task := &models.Task{TaskID: id, AgentID: "agent", TenantID: "t", Status: status, ClaimEpoch: epoch}
		if _, err := m.CreateTask(task); err != nil {
			t.Fatal(err)
		}
		return m.GetTask(id)
	}
	mk("v-claim", models.TaskStatusPending, 0)
	claimed := m.ClaimTaskForTenant("agent", "t")
	if claimed == nil || claimed.Version != 1 {
		t.Fatalf("claim version=%v, want 1", claimed)
	}
	if err := m.ReportResult(&models.TaskResult{TaskID: claimed.TaskID, ExitCode: 0, ClaimEpoch: claimed.ClaimEpoch}); err != nil {
		t.Fatal(err)
	}
	if got := m.GetTask(claimed.TaskID); got.Version != 2 || got.Status != models.TaskStatusDone {
		t.Fatalf("report version=%d status=%s, want 2/done", got.Version, got.Status)
	}
	mk("v-approve", models.TaskStatusPendingApproval, 0)
	if !m.ApproveTask("v-approve", "t", "u") || m.GetTask("v-approve").Version != 1 {
		t.Fatal("approve did not increment version")
	}
	mk("v-reject", models.TaskStatusPendingApproval, 0)
	if !m.RejectTask("v-reject", "t", "u") || m.GetTask("v-reject").Version != 1 {
		t.Fatal("reject did not increment version")
	}
	mk("v-cancel", models.TaskStatusPending, 0)
	if !m.CancelTask("v-cancel", "t") || m.GetTask("v-cancel").Version != 1 {
		t.Fatal("cancel did not increment version")
	}
	mk("v-reclaim", models.TaskStatusRunning, 3)
	if !m.ReclaimTask("v-reclaim", 3, 0) || m.GetTask("v-reclaim").Version != 1 {
		t.Fatal("reclaim did not increment version")
	}
	mk("v-fire", models.TaskStatusPending, 0)
	if !m.MarkFired("v-fire", time.Now(), 0) || m.GetTask("v-fire").Version != 1 {
		t.Fatal("mark fired did not increment version")
	}
}
