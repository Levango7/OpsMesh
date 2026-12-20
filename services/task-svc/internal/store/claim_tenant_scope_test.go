package store

import (
	"testing"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestClaimTaskForTenantSameAgentAcrossTenants(t *testing.T) {
	m := NewMemoryStore()
	for _, tc := range []struct{ id, tenant string }{{"ta", "tenant-a"}, {"tb", "tenant-b"}} {
		if _, err := m.CreateTask(&models.Task{
			TaskID: tc.id, AgentID: "same-agent", TenantID: tc.tenant,
			Type: models.TaskTypeShell, Command: "echo hi", Status: models.TaskStatusPending,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// The agent identity string is identical in two tenants. A tenant-b token
	// must only see and claim tenant-b's task.
	got := m.ClaimTaskForTenant("same-agent", "tenant-b")
	if got == nil || got.TenantID != "tenant-b" || got.TaskID != "tb" {
		t.Fatalf("tenant-b claimed wrong task: %+v", got)
	}
	// Empty tenant must never claim anything, even if pending tasks remain.
	if got := m.ClaimTaskForTenant("same-agent", ""); got != nil {
		t.Fatalf("empty tenant claimed: %+v", got)
	}
	// Tenant-a still gets its own remaining task after tenant-b's claim.
	got = m.ClaimTaskForTenant("same-agent", "tenant-a")
	if got == nil || got.TenantID != "tenant-a" || got.TaskID != "ta" {
		t.Fatalf("tenant-a claimed wrong task: %+v", got)
	}
	if got := m.ClaimTaskForTenant("same-agent", "tenant-a"); got != nil {
		t.Fatalf("claimed twice: %+v", got)
	}
	if a := m.GetTask("ta"); a == nil || a.Status != models.TaskStatusClaimed {
		t.Fatalf("tenant-a task not claimed: %+v", a)
	}
	if b := m.GetTask("tb"); b == nil || b.Status != models.TaskStatusClaimed {
		t.Fatalf("tenant-b task not claimed: %+v", b)
	}
}
