package multischema

import (
	"context"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

func (m *MultiSchemaStore) outboxFor(tenantID string) (model.ProposalOutboxStore, error) {
	if tenantID == "" {
		tenantID = model.DefaultTenantID
	}
	st, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	outbox, ok := st.(model.ProposalOutboxStore)
	if !ok {
		return nil, fmt.Errorf("multischema: tenant schema does not support proposal outbox")
	}
	return outbox, nil
}

func (m *MultiSchemaStore) EnqueueProposalDelivery(ctx context.Context, d *model.ProposalDelivery) (*model.ProposalDelivery, bool, error) {
	if d == nil {
		return nil, false, model.ErrProposalDeliveryInvalid
	}
	outbox, err := m.outboxFor(d.TenantID)
	if err != nil {
		return nil, false, err
	}
	return outbox.EnqueueProposalDelivery(ctx, d)
}

func (m *MultiSchemaStore) ClaimProposalDelivery(ctx context.Context, owner string, now, leaseUntil time.Time) (*model.ProposalDelivery, error) {
	for _, st := range m.allStores() {
		outbox, ok := st.(model.ProposalOutboxStore)
		if !ok {
			continue
		}
		d, err := outbox.ClaimProposalDelivery(ctx, owner, now, leaseUntil)
		if err != nil {
			return nil, err
		}
		if d != nil {
			return d, nil
		}
	}
	return nil, nil
}

func (m *MultiSchemaStore) CompleteProposalDelivery(ctx context.Context, id, owner string, epoch int64, acceptanceJSON, acceptanceState, changeID, planHash string, now time.Time) (bool, error) {
	for _, st := range m.allStores() {
		outbox, ok := st.(model.ProposalOutboxStore)
		if !ok {
			continue
		}
		done, err := outbox.CompleteProposalDelivery(ctx, id, owner, epoch, acceptanceJSON, acceptanceState, changeID, planHash, now)
		if err != nil {
			return false, err
		}
		if done {
			return true, nil
		}
	}
	return false, nil
}

func (m *MultiSchemaStore) FailProposalDelivery(ctx context.Context, id, owner string, epoch int64, lastError string, next, now time.Time) (bool, error) {
	for _, st := range m.allStores() {
		outbox, ok := st.(model.ProposalOutboxStore)
		if !ok {
			continue
		}
		done, err := outbox.FailProposalDelivery(ctx, id, owner, epoch, lastError, next, now)
		if err != nil {
			return false, err
		}
		if done {
			return true, nil
		}
	}
	return false, nil
}

func (m *MultiSchemaStore) GetProposalDelivery(ctx context.Context, tenantID, proposalID string, revision int) (*model.ProposalDelivery, error) {
	outbox, err := m.outboxFor(tenantID)
	if err != nil {
		return nil, err
	}
	return outbox.GetProposalDelivery(ctx, tenantID, proposalID, revision)
}

func (m *MultiSchemaStore) ListProposalDeliveries(ctx context.Context, tenantID string, limit int) ([]*model.ProposalDelivery, error) {
	if tenantID != "" {
		outbox, err := m.outboxFor(tenantID)
		if err != nil {
			return nil, err
		}
		return outbox.ListProposalDeliveries(ctx, tenantID, limit)
	}
	out := make([]*model.ProposalDelivery, 0)
	for _, st := range m.allStores() {
		outbox, ok := st.(model.ProposalOutboxStore)
		if !ok {
			continue
		}
		rows, err := outbox.ListProposalDeliveries(ctx, "", limit)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	if len(out) > limit && limit > 0 {
		out = out[:limit]
	}
	return out, nil
}

var _ model.ProposalOutboxStore = (*MultiSchemaStore)(nil)
