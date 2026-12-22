package sqlstore

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func TestApprovalFingerprintSQLStoreMySQL(t *testing.T) {
	s := fixesTestStore(t)
	defer s.db.Close()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	tenant := "tenant-bind-" + suffix
	agentOK := "agent-bind-ok-" + suffix
	agentBad := "agent-bind-bad-" + suffix
	registerFixAgent(t, s, agentOK, tenant)
	registerFixAgent(t, s, agentBad, tenant)
	okID, badID := "task-bind-ok-"+suffix, "task-bind-bad-"+suffix
	defer func() {
		for _, id := range []string{okID, badID} {
			_, _ = s.db.Exec(`DELETE FROM task_approvals WHERE task_id=?`, id)
			_, _ = s.db.Exec(`DELETE FROM tasks WHERE task_id=?`, id)
		}
		_, _ = s.db.Exec(`DELETE FROM agents WHERE agent_id IN (?, ?)`, agentOK, agentBad)
	}()

	mk := func(id, agent, cmd string) {
		if _, err := s.CreateTask(context.Background(), &proto.Task{
			TaskID: id, AgentID: agent, TenantID: tenant, Type: "shell",
			Command: cmd, ApprovalRequired: true,
		}); err != nil {
			t.Fatalf("CreateTask %s: %v", id, err)
		}
	}
	mk(okID, agentOK, "echo ok")
	if !s.ApproveTask(context.Background(), okID, tenant, "u") {
		t.Fatal("ApproveTask ok failed")
	}
	if got := s.ClaimTask(context.Background(), agentOK); got == nil || got.TaskID != okID {
		t.Fatalf("approved matching task not claimable: %+v", got)
	}

	mk(badID, agentBad, "echo ok")
	if !s.ApproveTask(context.Background(), badID, tenant, "u") {
		t.Fatal("ApproveTask bad failed")
	}
	if _, err := s.db.Exec(`UPDATE tasks SET command=? WHERE task_id=?`, "echo evil", badID); err != nil {
		t.Fatal(err)
	}
	if got := s.ClaimTask(context.Background(), agentBad); got != nil {
		t.Fatalf("approval-tampered task was claimed: %+v", got)
	}
	var status string
	if err := s.db.QueryRow(`SELECT status FROM tasks WHERE task_id=?`, badID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "blocked" {
		t.Fatalf("tampered task status=%q, want blocked", status)
	}
}
