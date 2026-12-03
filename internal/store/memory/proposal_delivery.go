package memory

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

func proposalDeliveryKey(tenantID, proposalID string, revision int) string {
	return tenantID + "\x00" + proposalID + "\x00" + strconv.Itoa(revision)
}

func cloneProposalDelivery(d *model.ProposalDelivery) *model.ProposalDelivery {
	if d == nil {
		return nil
	}
	cp := *d
	if d.LeaseUntil != nil {
		t := *d.LeaseUntil
		cp.LeaseUntil = &t
	}
	return &cp
}

func (m *MemoryStore) findProposalDeliveryLocked(id string) *model.ProposalDelivery {
	for _, d := range m.proposalDeliveries {
		if d.ID == id {
			return d
		}
	}
	return nil
}

func (m *MemoryStore) EnqueueProposalDelivery(ctx context.Context, d *model.ProposalDelivery) (*model.ProposalDelivery, bool, error) {
	_ = ctx
	if d == nil {
		return nil, false, model.ErrProposalDeliveryInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if d.TenantID == "" {
		d.TenantID = DefaultTenantID
	}
	if d.ProposalID == "" || d.Revision < 1 || d.IdempotencyKey == "" {
		return nil, false, model.ErrProposalDeliveryInvalid
	}
	if m.proposalDeliveries == nil {
		m.proposalDeliveries = make(map[string]*model.ProposalDelivery)
	}
	key := proposalDeliveryKey(d.TenantID, d.ProposalID, d.Revision)
	if existing, ok := m.proposalDeliveries[key]; ok {
		return cloneProposalDelivery(existing), false, nil
	}
	for _, existing := range m.proposalDeliveries {
		if existing.TenantID == d.TenantID && existing.IdempotencyKey == d.IdempotencyKey {
			return cloneProposalDelivery(existing), false, nil
		}
	}
	now := time.Now().UTC()
	if d.ID == "" {
		d.ID = model.RandBillingID("proposal-delivery")
	}
	if d.State == "" {
		d.State = model.ProposalDeliveryPending
	}
	if d.NextAttemptAt.IsZero() {
		d.NextAttemptAt = now
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	cp := cloneProposalDelivery(d)
	m.proposalDeliveries[key] = cp
	return cloneProposalDelivery(cp), true, nil
}

func (m *MemoryStore) ClaimProposalDelivery(ctx context.Context, owner string, now, leaseUntil time.Time) (*model.ProposalDelivery, error) {
	_ = ctx
	m.mu.Lock()
	defer m.mu.Unlock()
	var chosen *model.ProposalDelivery
	for _, d := range m.proposalDeliveries {
		due := (d.State == model.ProposalDeliveryPending || d.State == model.ProposalDeliveryRetry) && !d.NextAttemptAt.After(now)
		expired := d.State == model.ProposalDeliverySending && (d.LeaseUntil == nil || d.LeaseUntil.Before(now))
		if !due && !expired {
			continue
		}
		if chosen == nil || d.NextAttemptAt.Before(chosen.NextAttemptAt) {
			chosen = d
		}
	}
	if chosen == nil {
		return nil, nil
	}
	chosen.State = model.ProposalDeliverySending
	chosen.Attempts++
	chosen.LeaseOwner = owner
	until := leaseUntil
	chosen.LeaseUntil = &until
	chosen.FencingEpoch++
	chosen.UpdatedAt = now
	return cloneProposalDelivery(chosen), nil
}

func (m *MemoryStore) CompleteProposalDelivery(ctx context.Context, id, owner string, epoch int64, acceptanceJSON, acceptanceState, changeID, planHash string, now time.Time) (bool, error) {
	_ = ctx
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.findProposalDeliveryLocked(id)
	if d == nil || d.LeaseOwner != owner || d.FencingEpoch != epoch || d.State != model.ProposalDeliverySending {
		return false, nil
	}
	d.State = model.ProposalDeliveryAccepted
	d.AcceptanceJSON = acceptanceJSON
	d.AcceptanceState = acceptanceState
	d.ChangeID = changeID
	d.PlanHash = planHash
	d.LastError = ""
	d.LeaseOwner = ""
	d.LeaseUntil = nil
	d.UpdatedAt = now
	return true, nil
}

func (m *MemoryStore) FailProposalDelivery(ctx context.Context, id, owner string, epoch int64, lastError string, next, now time.Time) (bool, error) {
	_ = ctx
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.findProposalDeliveryLocked(id)
	if d == nil || d.LeaseOwner != owner || d.FencingEpoch != epoch || d.State != model.ProposalDeliverySending {
		return false, nil
	}
	d.LastError = lastError
	d.LeaseOwner = ""
	d.LeaseUntil = nil
	d.UpdatedAt = now
	if next.IsZero() {
		d.State = model.ProposalDeliveryDead
	} else {
		d.State = model.ProposalDeliveryRetry
		d.NextAttemptAt = next
	}
	return true, nil
}

func (m *MemoryStore) GetProposalDelivery(ctx context.Context, tenantID, proposalID string, revision int) (*model.ProposalDelivery, error) {
	_ = ctx
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneProposalDelivery(m.proposalDeliveries[proposalDeliveryKey(tenantID, proposalID, revision)]), nil
}

func (m *MemoryStore) ListProposalDeliveries(ctx context.Context, tenantID string, limit int) ([]*model.ProposalDelivery, error) {
	_ = ctx
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*model.ProposalDelivery, 0)
	for _, d := range m.proposalDeliveries {
		if tenantID != "" && d.TenantID != tenantID {
			continue
		}
		out = append(out, cloneProposalDelivery(d))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if limit <= 0 {
		limit = 100
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

var _ model.ProposalOutboxStore = (*MemoryStore)(nil)
