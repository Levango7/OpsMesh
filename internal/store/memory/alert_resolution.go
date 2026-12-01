package memory

import (
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func resolutionIDKey(tenantID, resolutionID string) string {
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	return tenantID + "\x1f" + resolutionID
}

func resolutionChangeKey(tenantID, alertID, changeID string) string {
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	return tenantID + "\x1f" + alertID + "\x1f" + changeID
}

func resolutionIdempotencyKey(tenantID, key string) string {
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	return tenantID + "\x1f" + key
}

func (m *MemoryStore) latestResolutionLocked(changeKey string) *proto.AlertResolution {
	latestKey := m.resolutionLatest[changeKey]
	if latestKey == "" || m.resolutions[latestKey] == nil {
		return nil
	}
	return m.resolutions[latestKey].Resolution
}

func (m *MemoryStore) receiptWithLatestLocked(receipt *proto.ResolutionReceipt, changeKey string, duplicate bool) *proto.ResolutionReceipt {
	result := proto.CloneResolutionReceipt(receipt)
	result.Duplicate = duplicate
	result.Current = proto.CloneAlertResolution(m.latestResolutionLocked(changeKey))
	return result
}

// RecordResolution stores every distinct receipt while exposing only the
// highest sequence as current. The persisted acceptance decision is stable on
// idempotent retries, so a late retry cannot rewrite the original response.
func (m *MemoryStore) RecordResolution(r *proto.AlertResolution) (*proto.ResolutionReceipt, error) {
	cp := proto.CloneAlertResolution(r)
	if cp == nil {
		return nil, fmt.Errorf("resolution is required")
	}
	if cp.TenantID == "" {
		cp.TenantID = DefaultTenantID
	}
	if err := cp.ValidateForWrite(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	idKey := resolutionIDKey(cp.TenantID, cp.ResolutionID)
	changeKey := resolutionChangeKey(cp.TenantID, cp.AlertID, cp.ChangeID)
	if existing := m.resolutions[idKey]; existing != nil {
		if existing.Resolution.ContentDigest != cp.ContentDigest || existing.Resolution.IdempotencyKey != cp.IdempotencyKey {
			return nil, fmt.Errorf("%w: resolution_id", proto.ErrResolutionConflict)
		}
		return m.receiptWithLatestLocked(existing, changeKey, true), nil
	}
	idemKey := resolutionIdempotencyKey(cp.TenantID, cp.IdempotencyKey)
	if existingID := m.resolutionIdempotency[idemKey]; existingID != "" {
		return nil, fmt.Errorf("%w: idempotency_key", proto.ErrResolutionConflict)
	}
	latest := m.latestResolutionLocked(changeKey)
	if latest != nil && latest.Sequence == cp.Sequence {
		return nil, fmt.Errorf("%w: sequence", proto.ErrResolutionConflict)
	}
	accepted := latest == nil || cp.Sequence > latest.Sequence
	now := time.Now().UTC()
	cp.CreatedAt = now
	cp.UpdatedAt = now
	stored := &proto.ResolutionReceipt{Resolution: proto.CloneAlertResolution(cp), Accepted: accepted, Stale: !accepted}
	m.resolutions[idKey] = stored
	m.resolutionIdempotency[idemKey] = idKey
	if accepted {
		m.resolutionLatest[changeKey] = idKey
	}
	return m.receiptWithLatestLocked(stored, changeKey, false), nil
}

// Resolution returns the highest sequence for the tenant+alert+change tuple.
func (m *MemoryStore) Resolution(alertID, changeID, tenantID string) *proto.AlertResolution {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return proto.CloneAlertResolution(m.latestResolutionLocked(resolutionChangeKey(tenantID, alertID, changeID)))
}
