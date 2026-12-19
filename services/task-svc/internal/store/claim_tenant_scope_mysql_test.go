package store

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

// Opt-in integration test: set TASK_SVC_TEST_MYSQL_DSN to a disposable MySQL
// database (parseTime=true). It runs the real auto-migration and two tenant
// claims on a same-named agent, then leaves only that test's rows behind.
func TestClaimTaskForTenantMySQL(t *testing.T) {
	dsn := os.Getenv("TASK_SVC_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set TASK_SVC_TEST_MYSQL_DSN to run real-MySQL claim verification")
	}
	s, err := NewMySQLStore(dsn)
	if err != nil {
		t.Fatalf("NewMySQLStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	agent := "mysql-agent-" + suffix
	for _, tc := range []struct{ taskID, tenant string }{
		{"mysql-ta-" + suffix, "tenant-a"}, {"mysql-tb-" + suffix, "tenant-b"},
	} {
		if _, err := s.CreateTask(&models.Task{
			TaskID: tc.taskID, AgentID: agent, TenantID: tc.tenant,
			Type: models.TaskTypeShell, Command: "echo hi", Status: models.TaskStatusPending,
		}); err != nil {
			t.Fatalf("CreateTask %s: %v", tc.tenant, err)
		}
	}
	if got := s.ClaimTaskForTenant(agent, ""); got != nil {
		t.Fatalf("empty tenant claimed: %+v", got)
	}
	if got := s.ClaimTaskForTenant(agent, "tenant-b"); got == nil || got.TenantID != "tenant-b" || got.TaskID != "mysql-tb-"+suffix {
		t.Fatalf("tenant-b claimed wrong task: %+v", got)
	}
	if got := s.ClaimTaskForTenant(agent, "tenant-a"); got == nil || got.TenantID != "tenant-a" || got.TaskID != "mysql-ta-"+suffix {
		t.Fatalf("tenant-a claimed wrong task: %+v", got)
	}
	if got := s.ClaimTaskForTenant(agent, "tenant-a"); got != nil {
		t.Fatalf("claimed twice: %+v", got)
	}
}
