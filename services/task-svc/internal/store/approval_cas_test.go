package store

import (
	"testing"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestApproveRejectVersionCAS(t *testing.T) {
	m := NewMemoryStore()
	for _, id := range []string{"a1", "r1"} {
		if _, err := m.CreateTask(&models.Task{TaskID: id, AgentID: "agent", TenantID: "t", Status: models.TaskStatusPendingApproval}); err != nil {
			t.Fatal(err)
		}
	}
	if !m.ApproveTaskVersion("a1", "t", "u", 0, "hash-a1") {
		t.Fatal("approve with matching version should win")
	}
	if m.ApproveTaskVersion("a1", "t", "u2", 0, "hash-a1") || m.RejectTaskVersion("a1", "t", "u2", 0) {
		t.Fatal("stale approval version must lose")
	}
	if got := m.GetTask("a1"); got.Status != models.TaskStatusPending || got.ApprovedBy != "u" || got.Version != 1 {
		t.Fatalf("approve result wrong: %+v", got)
	}
	if !m.RejectTaskVersion("r1", "t", "u", 0) {
		t.Fatal("reject with matching version should win")
	}
	if m.RejectTaskVersion("r1", "t", "u2", 0) {
		t.Fatal("stale reject version must lose")
	}
}
