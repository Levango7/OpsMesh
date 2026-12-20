package memory

import (
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/pkg/taskbind"
)

// approvalFingerprint hashes the fields that an approval authorizes against
// the current task content.
func approvalFingerprint(t *proto.Task) string {
	return taskbind.Snapshot{
		TaskID: t.TaskID, TenantID: t.TenantID, AgentID: t.AgentID, Type: t.Type,
		Command: t.Command, Content: t.Content, Path: t.Path, Schedule: t.Schedule,
		Timeout: t.Timeout, RetryDelay: t.RetryDelay, MaxRetries: t.MaxRetries,
	}.Fingerprint()
}
