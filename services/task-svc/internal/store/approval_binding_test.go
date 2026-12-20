package store

import (
	"testing"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestApprovalFingerprintMismatchBlocksClaim(t *testing.T) {
	m := NewMemoryStore()
	mk := func(id string) {
		if _, err := m.CreateTask(&models.Task{
			TaskID: id, AgentID: "agent-a", TenantID: "t-a", Command: "echo ok",
			Status: models.TaskStatusPendingApproval, ApprovalRequired: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mk("bind-ok")
	task := m.GetTask("bind-ok")
	if !m.ApproveTaskVersion("bind-ok", "t-a", "u", 0, approvalFingerprint(task)) {
		t.Fatal("approve with matching hash failed")
	}
	claimed := m.ClaimTaskForTenant("agent-a", "t-a")
	if claimed == nil || claimed.TaskID != "bind-ok" {
		t.Fatalf("normal approved task was not claimable: %+v", claimed)
	}

	mk("bind-tampered")
	task = m.GetTask("bind-tampered")
	if !m.ApproveTaskVersion("bind-tampered", "t-a", "u", 0, approvalFingerprint(task)) {
		t.Fatal("approve tampered-case task failed")
	}
	// Simulate a direct DB content change that bypasses the service (no
	// version increment): the approval snapshot must still block the claim.
	m.tasks["bind-tampered"].Command = "echo evil"
	if got := m.ClaimTaskForTenant("agent-a", "t-a"); got != nil {
		t.Fatalf("approval-mismatched task was claimed: %+v", got)
	}
	if got := m.GetTask("bind-tampered"); got.Status != models.TaskStatusBlocked {
		t.Fatalf("mismatched task status=%s, want blocked", got.Status)
	}
}
