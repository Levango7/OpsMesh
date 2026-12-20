package store

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestApprovalFingerprintMySQL(t *testing.T) {
	dsn := os.Getenv("TASK_SVC_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set TASK_SVC_TEST_MYSQL_DSN to run real-MySQL approval fingerprint verification")
	}
	s, err := NewMySQLStore(dsn)
	if err != nil {
		t.Fatalf("NewMySQLStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	for _, tc := range []struct{ id, agent string }{{"bind-ok-" + suffix, "agent-ok-" + suffix}, {"bind-bad-" + suffix, "agent-bad-" + suffix}} {
		if _, err := s.CreateTask(&models.Task{
			TaskID: tc.id, AgentID: tc.agent, TenantID: "t-" + suffix,
			Type: models.TaskTypeShell, Command: "echo ok", Status: models.TaskStatusPendingApproval, ApprovalRequired: true,
		}); err != nil {
			t.Fatalf("CreateTask %s: %v", tc.id, err)
		}
		task := s.GetTask(tc.id)
		if !s.ApproveTaskVersion(tc.id, "t-"+suffix, "u", 0, approvalFingerprint(task)) {
			t.Fatalf("ApproveTaskVersion %s failed", tc.id)
		}
	}
	ok := s.ClaimTaskForTenant("agent-ok-"+suffix, "t-"+suffix)
	if ok == nil || ok.TaskID != "bind-ok-"+suffix {
		t.Fatalf("matching approval was not claimable: %+v", ok)
	}
	// Tamper with the approved command directly in the DB without advancing
	// the version; the snapshot check must still reject the claim.
	if _, err := s.db.Exec("UPDATE tasks SET command = ? WHERE task_id = ?", "echo evil", "bind-bad-"+suffix); err != nil {
		t.Fatal(err)
	}
	if got := s.ClaimTaskForTenant("agent-bad-"+suffix, "t-"+suffix); got != nil {
		t.Fatalf("approval-mismatched task was claimed: %+v", got)
	}
	if got := s.GetTask("bind-bad-" + suffix); got == nil || got.Status != models.TaskStatusBlocked {
		t.Fatalf("tampered task was not blocked: %+v", got)
	}
}
