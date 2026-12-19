package store

import (
	"testing"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestCancelVersionCAS(t *testing.T) {
	m := NewMemoryStore()
	if _, err := m.CreateTask(&models.Task{TaskID: "c1", AgentID: "a", TenantID: "t", Status: models.TaskStatusPending}); err != nil {
		t.Fatal(err)
	}
	if !m.CancelTaskVersion("c1", "t", 0) {
		t.Fatal("cancel with matching version should win")
	}
	if m.CancelTaskVersion("c1", "t", 0) {
		t.Fatal("stale cancel must fail")
	}
	got := m.GetTask("c1")
	if got.Status != models.TaskStatusCancelled || got.Version != 1 {
		t.Fatalf("unexpected after cancel: %+v", got)
	}
}
