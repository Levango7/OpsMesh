package model

import (
	"context"
	"errors"
	"time"
)

// ErrProposalDeliveryInvalid is returned when an outbox record lacks the
// identity fields its primary key is built from. It is a programming error,
// not a transient delivery failure.
var ErrProposalDeliveryInvalid = errors.New("store: invalid proposal delivery record")

// ProposalDelivery states. The outbox owns delivery only; approval and
// execution state live in LEVEE and are copied into the acceptance snapshot.
const (
	ProposalDeliveryPending  = "pending"
	ProposalDeliverySending  = "sending"
	ProposalDeliveryAccepted = "accepted"
	ProposalDeliveryRetry    = "retry"
	ProposalDeliveryDead     = "dead"
)

// ProposalDelivery is one durable OpsMesh→LEVEE proposal submission.
// Payload is the exact proposal JSON submitted; its JCS digest is
// ProposalDigest. AcceptanceJSON is LEVEE's response, kept verbatim for
// restart-safe observability.
type ProposalDelivery struct {
	ID              string     `json:"id"`
	TenantID        string     `json:"tenant_id"`
	ProposalID      string     `json:"proposal_id"`
	Revision        int        `json:"revision"`
	IdempotencyKey  string     `json:"idempotency_key"`
	ProposalDigest  string     `json:"proposal_digest"`
	Payload         string     `json:"payload"`
	State           string     `json:"state"`
	Attempts        int        `json:"attempts"`
	NextAttemptAt   time.Time  `json:"next_attempt_at"`
	LeaseOwner      string     `json:"lease_owner,omitempty"`
	LeaseUntil      *time.Time `json:"lease_until,omitempty"`
	FencingEpoch    int64      `json:"fencing_epoch"`
	LastError       string     `json:"last_error,omitempty"`
	AcceptanceJSON  string     `json:"acceptance_json,omitempty"`
	AcceptanceState string     `json:"acceptance_state,omitempty"`
	ChangeID        string     `json:"change_id,omitempty"`
	PlanHash        string     `json:"plan_hash,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// ProposalOutboxStore is the optional durable delivery capability. Stores that
// cannot provide restart-safe queueing do not implement it, and the AIOps
// engine refuses to claim a high-risk proposal was submitted.
type ProposalOutboxStore interface {
	// EnqueueProposalDelivery inserts one (tenant, proposal, revision) exactly
	// once. The returned record is the existing row when created=false.
	EnqueueProposalDelivery(ctx context.Context, d *ProposalDelivery) (*ProposalDelivery, bool, error)
	// ClaimProposalDelivery leases the oldest due pending/retry item, or a
	// sending item whose lease expired. The returned record carries the new
	// FencingEpoch; only that owner+epoch may complete or fail it.
	ClaimProposalDelivery(ctx context.Context, owner string, now, leaseUntil time.Time) (*ProposalDelivery, error)
	// CompleteProposalDelivery records LEVEE's acceptance. The bool is false
	// when the lease had been superseded.
	CompleteProposalDelivery(ctx context.Context, id, owner string, epoch int64, acceptanceJSON, acceptanceState, changeID, planHash string, now time.Time) (bool, error)
	// FailProposalDelivery records a retry (next non-zero) or terminal dead
	// letter (next zero). The bool is false when the lease was superseded.
	FailProposalDelivery(ctx context.Context, id, owner string, epoch int64, lastError string, next time.Time, now time.Time) (bool, error)
	GetProposalDelivery(ctx context.Context, tenantID, proposalID string, revision int) (*ProposalDelivery, error)
	ListProposalDeliveries(ctx context.Context, tenantID string, limit int) ([]*ProposalDelivery, error)
}
