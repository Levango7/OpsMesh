package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

const (
	AIChangeKindProposal = "change_proposal"

	AIChangeStatusPending   = "pending"
	AIChangeStatusSending   = "sending"
	AIChangeStatusRetry     = "retry"
	AIChangeStatusDelivered = "delivered"
	AIChangeStatusFailed    = "failed"
	AIChangeStatusUnknown   = "unknown"
)

var (
	ErrAIChangeConflict      = errors.New("ai change outbox idempotency conflict")
	ErrAIChangeLeaseConflict = errors.New("ai change outbox lease conflict")
	ErrAIChangeNotFound      = errors.New("ai change outbox record not found")
	ErrAIChangeInvalidRecord = errors.New("invalid ai change outbox record")
)

// AIChangeOutboxRecord is immutable proposal content plus delivery coordination.
// Payload is the complete v1 proposal; ContentDigest is computed by the caller.
type AIChangeOutboxRecord struct {
	TenantID       string          `json:"tenant_id"`
	AlertID        string          `json:"alert_id,omitempty"`
	Kind           string          `json:"kind"`
	IdempotencyKey string          `json:"idempotency_key"`
	Revision       int64           `json:"revision"`
	ContentDigest  string          `json:"content_digest"`
	Payload        json.RawMessage `json:"payload"`
	Status         string          `json:"status"`
	AttemptCount   int             `json:"attempt_count"`
	NextAttemptAt  time.Time       `json:"next_attempt_at,omitempty"`
	LeaseOwner     string          `json:"lease_owner,omitempty"`
	LeaseEpoch     int64           `json:"lease_epoch"`
	LeaseExpiresAt time.Time       `json:"lease_expires_at,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type AIChangeOutcome struct {
	Status        string
	LastError     string
	NextAttemptAt time.Time
}

type AIChangeOutboxStore interface {
	// EnqueueAIChange inserts once. Identical replay returns duplicate=true;
	// the same key with different revision or digest returns ErrAIChangeConflict.
	EnqueueAIChange(ctx context.Context, record *AIChangeOutboxRecord) (*AIChangeOutboxRecord, bool, error)
	AIChangeOutbox(ctx context.Context, tenantID, kind, idempotencyKey string) (*AIChangeOutboxRecord, error)
	// ListAIChangeOutbox is a status projection: Payload is empty. Use
	// AIChangeOutbox for one record when the worker needs the proposal body.
	ListAIChangeOutbox(ctx context.Context, tenantID string, limit int) ([]*AIChangeOutboxRecord, error)
	// LatestAIChangeByAlert returns the newest outbox record for one alert, or
	// (nil, nil) when none exists. Alert detail uses it to show "result pending
	// delivery" before a LEVEE resolution arrives. Tenant mismatch returns nil.
	LatestAIChangeByAlert(ctx context.Context, tenantID, alertID string) (*AIChangeOutboxRecord, error)
	// AcquireAIChangeLease atomically increments epoch only for an idle/expired record.
	AcquireAIChangeLease(ctx context.Context, tenantID, kind, idempotencyKey, owner string, expiresAt time.Time) (*AIChangeOutboxRecord, error)
	// ClaimNextAIChange leases the oldest due pending/retry/unknown record, or a
	// sending record whose lease expired. It is the delivery worker's queue
	// primitive: the worker does not know every tenant/key up front.
	ClaimNextAIChange(ctx context.Context, owner string, now, leaseUntil time.Time) (*AIChangeOutboxRecord, error)
	// CompleteAIChangeAttempt rejects stale owner/epoch writes. Unknown outcomes
	// release the lease and remain persisted for a later retry.
	CompleteAIChangeAttempt(ctx context.Context, tenantID, kind, idempotencyKey, owner string, epoch int64, outcome AIChangeOutcome) (*AIChangeOutboxRecord, error)
	// DeleteTerminalAIChangeBefore removes a tenant's delivered/failed terminal
	// records whose updated_at is older than cutoff. Returns the number of rows
	// deleted. Pending/retry/sending/unknown records are never removed.
	DeleteTerminalAIChangeBefore(ctx context.Context, tenantID string, cutoff time.Time) (int64, error)
	// CountNonTerminalAIChange returns the number of a tenant's records that
	// still occupy delivery capacity (pending/sending/retry/unknown). It is
	// the enqueue-side quota primitive: terminal delivered/failed records do
	// not count.
	CountNonTerminalAIChange(ctx context.Context, tenantID string) (int, error)
}

func CloneAIChangeOutboxRecord(record *AIChangeOutboxRecord) *AIChangeOutboxRecord {
	if record == nil {
		return nil
	}
	cp := *record
	cp.Payload = append(json.RawMessage(nil), record.Payload...)
	return &cp
}

var (
	aiChangeIDPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	aiChangeKeyPattern    = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	aiChangeDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func ValidateAIChangeRecord(record *AIChangeOutboxRecord) error {
	if record == nil {
		return fmt.Errorf("%w: record is required", ErrAIChangeInvalidRecord)
	}
	if !aiChangeIDPattern.MatchString(record.TenantID) {
		return fmt.Errorf("%w: invalid or empty tenant_id", ErrAIChangeInvalidRecord)
	}
	if record.Kind != AIChangeKindProposal {
		return fmt.Errorf("%w: unsupported kind %q", ErrAIChangeInvalidRecord, record.Kind)
	}
	if !aiChangeKeyPattern.MatchString(record.IdempotencyKey) {
		return fmt.Errorf("%w: invalid idempotency_key", ErrAIChangeInvalidRecord)
	}
	if record.Revision < 1 {
		return fmt.Errorf("%w: revision must be positive", ErrAIChangeInvalidRecord)
	}
	if !aiChangeDigestPattern.MatchString(record.ContentDigest) {
		return fmt.Errorf("%w: content_digest must be 64 lowercase hex characters", ErrAIChangeInvalidRecord)
	}
	if len(record.Payload) == 0 || len(record.Payload) > 1<<20 {
		return fmt.Errorf("%w: payload must contain between 1 and 1048576 bytes", ErrAIChangeInvalidRecord)
	}
	digest, err := proto.ComputeProposalDigest(record.Payload)
	if err != nil {
		return fmt.Errorf("%w: compute payload JCS digest: %v", ErrAIChangeInvalidRecord, err)
	}
	if digest != record.ContentDigest {
		return fmt.Errorf("%w: content_digest does not match payload JCS digest", ErrAIChangeInvalidRecord)
	}
	return nil
}

func ValidateAIChangeOutcome(outcome AIChangeOutcome) error {
	switch outcome.Status {
	case AIChangeStatusDelivered, AIChangeStatusFailed, AIChangeStatusRetry, AIChangeStatusUnknown:
	default:
		return fmt.Errorf("invalid outbox outcome %q", outcome.Status)
	}
	if len(outcome.LastError) > 2000 {
		return fmt.Errorf("last_error exceeds 2000 bytes")
	}
	if outcome.Status != AIChangeStatusDelivered && outcome.LastError == "" {
		return fmt.Errorf("last_error is required for %s", outcome.Status)
	}
	if (outcome.Status == AIChangeStatusRetry || outcome.Status == AIChangeStatusUnknown) && outcome.NextAttemptAt.IsZero() {
		return fmt.Errorf("next_attempt_at is required for %s", outcome.Status)
	}
	return nil
}
