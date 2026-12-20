// Package taskbind computes a deterministic digest of the task fields that an
// approval authorizes. The digest lets a claim verify that the task content is
// still exactly what was approved, independently of status transitions.
package taskbind

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// Snapshot is the approval-relevant immutable part of a task.
type Snapshot struct {
	TaskID, TenantID, AgentID, Type, Command, Content, Path, Schedule string
	Timeout, RetryDelay, MaxRetries                                   int
}

// Fingerprint returns the hex SHA-256 of all approval-relevant fields.
func (s Snapshot) Fingerprint() string {
	parts := []string{
		s.TaskID, s.TenantID, s.AgentID, s.Type, s.Command, s.Content, s.Path, s.Schedule,
		strconv.Itoa(s.Timeout), strconv.Itoa(s.RetryDelay), strconv.Itoa(s.MaxRetries),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}
