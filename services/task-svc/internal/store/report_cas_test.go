package store

import (
	"errors"
	"testing"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestReportResultVersionCAS(t *testing.T) {
	m := NewMemoryStore()
	if _, err := m.CreateTask(&models.Task{
		TaskID: "rep-cas", AgentID: "agent", TenantID: "t", Status: models.TaskStatusPending, MaxRetries: 3,
	}); err != nil {
		t.Fatal(err)
	}
	claimed := m.ClaimTaskForTenant("agent", "t")
	if claimed == nil || claimed.Version != 1 {
		t.Fatalf("claim failed: %+v", claimed)
	}
	res := &models.TaskResult{TaskID: claimed.TaskID, AgentID: "agent", ExitCode: 0, ClaimEpoch: claimed.ClaimEpoch}
	if err := m.ReportResultVersion(res, 0); !errors.Is(err, ErrTaskVersionConflict) {
		t.Fatalf("stale version error=%v, want ErrTaskVersionConflict", err)
	}
	if err := m.ReportResultVersion(res, claimed.Version); err != nil {
		t.Fatalf("matching version report: %v", err)
	}
	if got := m.GetTask(claimed.TaskID); got.Status != models.TaskStatusDone || got.Version != 2 {
		t.Fatalf("after report: status=%s version=%d, want done/2", got.Status, got.Version)
	}
}
