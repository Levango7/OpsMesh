package memory

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

type aiOutboxRecord = model.AIChangeOutboxRecord

func aiOutboxKey(tenantID, kind, key string) string {
	return tenantID + "\x1f" + kind + "\x1f" + key
}

func (m *MemoryStore) EnqueueAIChange(_ context.Context, record *aiOutboxRecord) (*aiOutboxRecord, bool, error) {
	if err := model.ValidateAIChangeRecord(record); err != nil {
		return nil, false, err
	}
	cp := model.CloneAIChangeOutboxRecord(record)
	key := aiOutboxKey(cp.TenantID, cp.Kind, cp.IdempotencyKey)
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing := m.aiOutbox[key]; existing != nil {
		if existing.Revision != cp.Revision || existing.ContentDigest != cp.ContentDigest {
			return nil, false, model.ErrAIChangeConflict
		}
		return model.CloneAIChangeOutboxRecord(existing), true, nil
	}
	now := time.Now().UTC()
	cp.Status = model.AIChangeStatusPending
	cp.AttemptCount = 0
	cp.NextAttemptAt = time.Time{}
	cp.LeaseOwner = ""
	cp.LeaseEpoch = 0
	cp.LeaseExpiresAt = time.Time{}
	cp.LastError = ""
	cp.CreatedAt = now
	cp.UpdatedAt = now
	m.aiOutbox[key] = model.CloneAIChangeOutboxRecord(cp)
	return model.CloneAIChangeOutboxRecord(cp), false, nil
}

func (m *MemoryStore) AIChangeOutbox(_ context.Context, tenantID, kind, key string) (*aiOutboxRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	record := m.aiOutbox[aiOutboxKey(tenantID, kind, key)]
	if record == nil {
		return nil, model.ErrAIChangeNotFound
	}
	return model.CloneAIChangeOutboxRecord(record), nil
}

func (m *MemoryStore) ListAIChangeOutbox(_ context.Context, tenantID string, limit int) ([]*aiOutboxRecord, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	matches := make([]*aiOutboxRecord, 0)
	for _, record := range m.aiOutbox {
		if record.TenantID == tenantID {
			matches = append(matches, record)
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].CreatedAt.Equal(matches[j].CreatedAt) {
			return matches[i].IdempotencyKey < matches[j].IdempotencyKey
		}
		return matches[i].CreatedAt.Before(matches[j].CreatedAt)
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	// List is a status projection: clone only the selected rows and never copy
	// their (up to 1 MiB) payloads. A worker that needs the body uses
	// AIChangeOutbox for one key.
	out := make([]*aiOutboxRecord, 0, len(matches))
	for _, record := range matches {
		cp := *record
		cp.Payload = nil
		out = append(out, &cp)
	}
	return out, nil
}

func (m *MemoryStore) LatestAIChangeByAlert(_ context.Context, tenantID, alertID string) (*aiOutboxRecord, error) {
	if tenantID == "" {
		tenantID = model.DefaultTenantID
	}
	if alertID == "" {
		return nil, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var best *aiOutboxRecord
	for _, record := range m.aiOutbox {
		if record.TenantID != tenantID || record.AlertID != alertID {
			continue
		}
		if best == nil || record.CreatedAt.After(best.CreatedAt) ||
			(record.CreatedAt.Equal(best.CreatedAt) && record.IdempotencyKey > best.IdempotencyKey) {
			best = record
		}
	}
	return model.CloneAIChangeOutboxRecord(best), nil
}

func (m *MemoryStore) AcquireAIChangeLease(_ context.Context, tenantID, kind, key, owner string, expiresAt time.Time) (*aiOutboxRecord, error) {
	if owner == "" {
		return nil, fmt.Errorf("lease owner is required")
	}
	now := time.Now().UTC()
	if !expiresAt.After(now) {
		return nil, fmt.Errorf("lease expiry must be in the future")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	record := m.aiOutbox[aiOutboxKey(tenantID, kind, key)]
	if record == nil {
		return nil, model.ErrAIChangeNotFound
	}
	switch record.Status {
	case model.AIChangeStatusPending, model.AIChangeStatusRetry, model.AIChangeStatusUnknown:
		if now.Before(record.NextAttemptAt) {
			return nil, model.ErrAIChangeLeaseConflict
		}
	case model.AIChangeStatusSending:
	default:
		return nil, model.ErrAIChangeLeaseConflict
	}
	if record.LeaseOwner != "" && now.Before(record.LeaseExpiresAt) {
		return nil, model.ErrAIChangeLeaseConflict
	}
	record.LeaseEpoch++
	record.LeaseOwner = owner
	record.LeaseExpiresAt = expiresAt.UTC()
	record.Status = model.AIChangeStatusSending
	record.UpdatedAt = now
	return model.CloneAIChangeOutboxRecord(record), nil
}

func (m *MemoryStore) ClaimNextAIChange(_ context.Context, owner string, now, leaseUntil time.Time) (*aiOutboxRecord, error) {
	if owner == "" {
		return nil, fmt.Errorf("lease owner is required")
	}
	if !leaseUntil.After(now) {
		return nil, fmt.Errorf("lease expiry must be in the future")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var chosen *aiOutboxRecord
	for _, record := range m.aiOutbox {
		due := false
		switch record.Status {
		case model.AIChangeStatusPending, model.AIChangeStatusRetry, model.AIChangeStatusUnknown:
			due = record.NextAttemptAt.IsZero() || !record.NextAttemptAt.After(now)
		case model.AIChangeStatusSending:
			due = record.LeaseExpiresAt.IsZero() || !record.LeaseExpiresAt.After(now)
		}
		if !due {
			continue
		}
		if chosen == nil ||
			record.CreatedAt.Before(chosen.CreatedAt) ||
			(record.CreatedAt.Equal(chosen.CreatedAt) && record.IdempotencyKey < chosen.IdempotencyKey) {
			chosen = record
		}
	}
	if chosen == nil {
		return nil, nil
	}
	chosen.LeaseEpoch++
	chosen.LeaseOwner = owner
	chosen.LeaseExpiresAt = leaseUntil.UTC()
	chosen.Status = model.AIChangeStatusSending
	chosen.UpdatedAt = now.UTC()
	return model.CloneAIChangeOutboxRecord(chosen), nil
}

func (m *MemoryStore) CompleteAIChangeAttempt(_ context.Context, tenantID, kind, key, owner string, epoch int64, outcome model.AIChangeOutcome) (*aiOutboxRecord, error) {
	if err := model.ValidateAIChangeOutcome(outcome); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	record := m.aiOutbox[aiOutboxKey(tenantID, kind, key)]
	if record == nil {
		return nil, model.ErrAIChangeNotFound
	}
	if record.LeaseOwner != owner || record.LeaseEpoch != epoch || !now.Before(record.LeaseExpiresAt) {
		return nil, model.ErrAIChangeLeaseConflict
	}
	record.AttemptCount++
	record.Status = outcome.Status
	record.LastError = outcome.LastError
	record.NextAttemptAt = outcome.NextAttemptAt.UTC()
	if outcome.Status == model.AIChangeStatusDelivered || outcome.Status == model.AIChangeStatusFailed {
		record.NextAttemptAt = time.Time{}
	}
	record.LeaseOwner = ""
	record.LeaseExpiresAt = time.Time{}
	record.UpdatedAt = now
	return model.CloneAIChangeOutboxRecord(record), nil
}

func (m *MemoryStore) DeleteTerminalAIChangeBefore(_ context.Context, tenantID string, cutoff time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var deleted int64
	for key, record := range m.aiOutbox {
		if record.TenantID != tenantID {
			continue
		}
		switch record.Status {
		case model.AIChangeStatusDelivered, model.AIChangeStatusFailed:
		default:
			continue
		}
		if record.UpdatedAt.Before(cutoff) {
			delete(m.aiOutbox, key)
			deleted++
		}
	}
	return deleted, nil
}

func (m *MemoryStore) CountNonTerminalAIChange(_ context.Context, tenantID string) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	count := 0
	for _, record := range m.aiOutbox {
		if record.TenantID != tenantID {
			continue
		}
		switch record.Status {
		case model.AIChangeStatusPending, model.AIChangeStatusSending,
			model.AIChangeStatusRetry, model.AIChangeStatusUnknown:
			count++
		}
	}
	return count, nil
}
