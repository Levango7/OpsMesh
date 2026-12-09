package multischema

import (
	"context"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

func (m *MultiSchemaStore) EnqueueAIChange(ctx context.Context, record *model.AIChangeOutboxRecord) (*model.AIChangeOutboxRecord, bool, error) {
	if record == nil {
		return nil, false, fmt.Errorf("ai change outbox record is required")
	}
	s, err := m.storeFor(record.TenantID)
	if err != nil {
		return nil, false, err
	}
	return s.EnqueueAIChange(ctx, record)
}

func (m *MultiSchemaStore) AIChangeOutbox(ctx context.Context, tenantID, kind, key string) (*model.AIChangeOutboxRecord, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	return s.AIChangeOutbox(ctx, tenantID, kind, key)
}

func (m *MultiSchemaStore) ListAIChangeOutbox(ctx context.Context, tenantID string, limit int) ([]*model.AIChangeOutboxRecord, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	return s.ListAIChangeOutbox(ctx, tenantID, limit)
}

func (m *MultiSchemaStore) LatestAIChangeByAlert(ctx context.Context, tenantID, alertID string) (*model.AIChangeOutboxRecord, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	return s.LatestAIChangeByAlert(ctx, tenantID, alertID)
}

func (m *MultiSchemaStore) AcquireAIChangeLease(ctx context.Context, tenantID, kind, key, owner string, expiresAt time.Time) (*model.AIChangeOutboxRecord, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	return s.AcquireAIChangeLease(ctx, tenantID, kind, key, owner, expiresAt)
}

func (m *MultiSchemaStore) ClaimNextAIChange(ctx context.Context, owner string, now, leaseUntil time.Time) (*model.AIChangeOutboxRecord, error) {
	for _, st := range m.allStores() {
		record, err := st.ClaimNextAIChange(ctx, owner, now, leaseUntil)
		if err != nil {
			return nil, err
		}
		if record != nil {
			return record, nil
		}
	}
	return nil, nil
}

func (m *MultiSchemaStore) CompleteAIChangeAttempt(ctx context.Context, tenantID, kind, key, owner string, epoch int64, outcome model.AIChangeOutcome) (*model.AIChangeOutboxRecord, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	return s.CompleteAIChangeAttempt(ctx, tenantID, kind, key, owner, epoch, outcome)
}

func (m *MultiSchemaStore) DeleteTerminalAIChangeBefore(ctx context.Context, tenantID string, cutoff time.Time) (int64, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return 0, err
	}
	return s.DeleteTerminalAIChangeBefore(ctx, tenantID, cutoff)
}

func (m *MultiSchemaStore) CountNonTerminalAIChange(ctx context.Context, tenantID string) (int, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return 0, err
	}
	return s.CountNonTerminalAIChange(ctx, tenantID)
}
