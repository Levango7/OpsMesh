package aiops

import (
	"context"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

// ProposalDeliveryView is the safe observability projection of an outbox row.
// The payload and raw acceptance are deliberately omitted: operators need the
// delivery state, not a second copy of the proposal over the API.
type ProposalDeliveryView struct {
	ID              string    `json:"id"`
	ProposalID      string    `json:"proposalId"`
	Revision        int       `json:"revision"`
	ProposalDigest  string    `json:"proposalDigest"`
	State           string    `json:"state"`
	Attempts        int       `json:"attempts"`
	NextAttemptAt   time.Time `json:"nextAttemptAt"`
	LastError       string    `json:"lastError,omitempty"`
	AcceptanceState string    `json:"acceptanceState,omitempty"`
	ChangeID        string    `json:"changeId,omitempty"`
	PlanHash        string    `json:"planHash,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

func ProposalDeliveryViewOf(d *model.ProposalDelivery) ProposalDeliveryView {
	if d == nil {
		return ProposalDeliveryView{}
	}
	return ProposalDeliveryView{
		ID: d.ID, ProposalID: d.ProposalID, Revision: d.Revision, ProposalDigest: d.ProposalDigest,
		State: d.State, Attempts: d.Attempts, NextAttemptAt: d.NextAttemptAt,
		LastError: d.LastError, AcceptanceState: d.AcceptanceState, ChangeID: d.ChangeID,
		PlanHash: d.PlanHash, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}

func (e *Engine) ProposalOutboxAvailable() bool { return e != nil && e.outbox != nil }

func (e *Engine) ProposalDeliveries(ctx context.Context, tenantID string, limit int) ([]ProposalDeliveryView, error) {
	if e == nil || e.outbox == nil {
		return nil, ErrProposalOutboxUnavailable
	}
	rows, err := e.outbox.ListProposalDeliveries(ctx, tenantID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ProposalDeliveryView, 0, len(rows))
	for _, row := range rows {
		out = append(out, ProposalDeliveryViewOf(row))
	}
	return out, nil
}
