package store

import (
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestReclaimTaskCASRejectsStaleSnapshot(t *testing.T) {
	m := NewMemoryStore()
	now := time.Now()
	_, _ = m.CreateTask(&models.Task{TaskID: "t1", AgentID: "a", TenantID: "x", Status: models.TaskStatusRunning, ClaimEpoch: 2, ClaimedAt: now})
	// A concurrent update changes the epoch before the stale reclaim attempt.
	if got := m.ClaimTaskForTenant("a", "x"); got != nil {
		t.Fatalf("running task must not be claimable: %+v", got)
	}
	if m.ReclaimTask("t1", 1, 0) {
		t.Fatal("stale epoch must not reclaim the task")
	}
	if !m.ReclaimTask("t1", 2, 0) {
		t.Fatal("matching epoch should reclaim the task")
	}
	got := m.GetTask("t1")
	if got.Status != models.TaskStatusPending || got.ClaimedBy != "" || !got.ClaimedAt.IsZero() || got.ClaimEpoch != 3 {
		t.Fatalf("reclaim result unexpected: %+v", got)
	}
	if m.ReclaimTask("t1", 2, 1) {
		t.Fatal("second reclaim of pending task must fail")
	}
}

func TestMarkFiredOncePerMinute(t *testing.T) {
	m := NewMemoryStore()
	_, _ = m.CreateTask(&models.Task{TaskID: "tf", Status: models.TaskStatusPending})
	now := time.Date(2026, 1, 1, 12, 0, 10, 0, time.UTC)
	if !m.MarkFired("tf", now, 0) {
		t.Fatal("first fire in window should succeed")
	}
	if m.MarkFired("tf", now.Add(time.Second), 0) {
		t.Fatal("second fire in same minute must fail")
	}
	if !m.MarkFired("tf", now.Add(time.Minute+time.Second), 1) {
		t.Fatal("next minute should fire")
	}
}
