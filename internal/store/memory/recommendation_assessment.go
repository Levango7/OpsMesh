package memory

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func assessmentKey(tenantID, assessmentID string) string {
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	return tenantID + "\x1f" + assessmentID
}

func assessmentIdempotencyKey(tenantID, key string) string {
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	return tenantID + "\x1f" + key
}

// RecordAssessment 保存 append-only 评估记录。同 assessment_id 或同 idempotency_key
// 的重复提交返回首次记录（duplicate=true），不同内容视为冲突；supersedes_id 必须存在。
func (m *MemoryStore) RecordAssessment(ctx context.Context, a *proto.RecommendationAssessment) (*proto.RecommendationAssessment, bool, error) {
	cp := proto.CloneRecommendationAssessment(a)
	if cp == nil {
		return nil, false, fmt.Errorf("assessment is required")
	}
	if cp.TenantID == "" {
		cp.TenantID = DefaultTenantID
	}
	if cp.SchemaVersion == "" {
		cp.SchemaVersion = proto.RecommendationAssessmentSchemaVersionV1
	}
	if err := cp.ValidateForWrite(); err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	idKey := assessmentKey(cp.TenantID, cp.AssessmentID)
	idemKey := assessmentIdempotencyKey(cp.TenantID, cp.IdempotencyKey)
	if existing := m.assessments[idKey]; existing != nil {
		if existing.IdempotencyKey != cp.IdempotencyKey || existing.Disposition != cp.Disposition ||
			existing.Reason != cp.Reason || existing.ProposalID != cp.ProposalID {
			return nil, false, fmt.Errorf("%w: assessment_id", proto.ErrAssessmentConflict)
		}
		return proto.CloneRecommendationAssessment(existing), true, nil
	}
	if existingID := m.assessmentIdempotency[idemKey]; existingID != "" {
		return nil, false, fmt.Errorf("%w: idempotency_key", proto.ErrAssessmentConflict)
	}
	if cp.SupersedesID != "" {
		prev := m.assessments[assessmentKey(cp.TenantID, cp.SupersedesID)]
		if prev == nil {
			return nil, false, fmt.Errorf("%w: supersedes_id not found", proto.ErrAssessmentConflict)
		}
		if prev.AlertID != cp.AlertID || prev.ProposalID != cp.ProposalID {
			return nil, false, fmt.Errorf("%w: supersedes_id belongs to another alert/proposal", proto.ErrAssessmentConflict)
		}
	}
	cp.CreatedAt = time.Now().UTC()
	m.assessments[idKey] = cp
	m.assessmentIdempotency[idemKey] = idKey
	return proto.CloneRecommendationAssessment(cp), false, nil
}

// Assessments 按创建时间升序返回 tenant+alert 下全部评估记录。
func (m *MemoryStore) Assessments(ctx context.Context, alertID, tenantID string) ([]*proto.RecommendationAssessment, error) {
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*proto.RecommendationAssessment, 0)
	for _, a := range m.assessments {
		if a.TenantID == tenantID && a.AlertID == alertID {
			out = append(out, proto.CloneRecommendationAssessment(a))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].AssessmentID < out[j].AssessmentID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}
