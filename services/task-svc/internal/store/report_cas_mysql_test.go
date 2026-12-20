package store

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

func TestReportResultVersionCASMySQL(t *testing.T) {
	dsn := os.Getenv("TASK_SVC_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set TASK_SVC_TEST_MYSQL_DSN to run real-MySQL ReportResult version CAS verification")
	}
	s, err := NewMySQLStore(dsn)
	if err != nil {
		t.Fatalf("NewMySQLStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	agent := "report-agent-" + suffix
	if _, err := s.CreateTask(&models.Task{
		TaskID: "report-cas-" + suffix, AgentID: agent, TenantID: "report-tenant-" + suffix,
		Type: models.TaskTypeShell, Command: "echo hi", Status: models.TaskStatusPending, MaxRetries: 3,
	}); err != nil {
		t.Fatal(err)
	}
	claimed := s.ClaimTaskForTenant(agent, "report-tenant-"+suffix)
	if claimed == nil || claimed.Version != 1 {
		t.Fatalf("claim failed: %+v", claimed)
	}
	res := &models.TaskResult{TaskID: claimed.TaskID, AgentID: agent, ExitCode: 0, ClaimEpoch: claimed.ClaimEpoch}
	if err := s.ReportResultVersion(res, 0); !errors.Is(err, ErrTaskVersionConflict) {
		t.Fatalf("stale version error=%v, want ErrTaskVersionConflict", err)
	}
	if err := s.ReportResultVersion(res, claimed.Version); err != nil {
		t.Fatalf("matching version report: %v", err)
	}
	if got := s.GetTask(claimed.TaskID); got == nil || got.Status != models.TaskStatusDone || got.Version != 2 {
		t.Fatalf("after report: %+v", got)
	}
}
