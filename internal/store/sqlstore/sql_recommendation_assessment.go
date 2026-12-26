package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

// RecordAssessment 保存 append-only 评估记录。同 assessment_id 或同 idempotency_key
// 的重放返回首次记录（duplicate=true）；不同内容或 supersedes_id 不存在返回冲突。
func (s *SQLStore) RecordAssessment(ctx context.Context, a *proto.RecommendationAssessment) (*proto.RecommendationAssessment, bool, error) {
	if s.db == nil {
		return nil, false, fmt.Errorf("database not available")
	}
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
	now := time.Now().UTC().Truncate(time.Microsecond)
	cp.CreatedAt = now
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	payload, err := json.Marshal(cp)
	if err != nil {
		return nil, false, err
	}
	evidenceRefs := ""
	if len(cp.EvidenceRefs) > 0 {
		b, err := json.Marshal(cp.EvidenceRefs)
		if err != nil {
			return nil, false, err
		}
		evidenceRefs = string(b)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// 幂等重放：同 assessment_id 返回首次记录；内容不同视为冲突。
	var existingPayload []byte
	var existingCreatedAt time.Time
	err = tx.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT payload, created_at FROM recommendation_assessments WHERE tenant_id=? AND assessment_id=?`),
		cp.TenantID, cp.AssessmentID).Scan(&existingPayload, &existingCreatedAt)
	if err == nil {
		var existing proto.RecommendationAssessment
		if err := json.Unmarshal(existingPayload, &existing); err != nil {
			return nil, false, fmt.Errorf("stored assessment payload is invalid: %w", err)
		}
		existing.CreatedAt = existingCreatedAt
		if existing.IdempotencyKey != cp.IdempotencyKey || existing.Disposition != cp.Disposition ||
			existing.Reason != cp.Reason || existing.ProposalID != cp.ProposalID {
			return nil, false, fmt.Errorf("%w: assessment_id", proto.ErrAssessmentConflict)
		}
		return &existing, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	// 幂等键冲突：不同 assessment_id 用了同一个 idempotency_key。
	if cp.IdempotencyKey != "" {
		var otherID string
		err = tx.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
			s.dialect.ConvertPlaceholders(`SELECT assessment_id FROM recommendation_assessments WHERE tenant_id=? AND idempotency_key=?`),
			cp.TenantID, cp.IdempotencyKey).Scan(&otherID)
		if err == nil {
			return nil, false, fmt.Errorf("%w: idempotency_key", proto.ErrAssessmentConflict)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}

	// supersedes_id 必须指向同 alert+proposal 的既有评估。
	if cp.SupersedesID != "" {
		var prevAlert, prevProposal string
		err = tx.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
			s.dialect.ConvertPlaceholders(`SELECT alert_id, proposal_id FROM recommendation_assessments WHERE tenant_id=? AND assessment_id=?`),
			cp.TenantID, cp.SupersedesID).Scan(&prevAlert, &prevProposal)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, fmt.Errorf("%w: supersedes_id not found", proto.ErrAssessmentConflict)
		}
		if err != nil {
			return nil, false, err
		}
		if prevAlert != cp.AlertID || prevProposal != cp.ProposalID {
			return nil, false, fmt.Errorf("%w: supersedes_id belongs to another alert/proposal", proto.ErrAssessmentConflict)
		}
	}

	insert := s.dialect.ConvertPlaceholders(`INSERT INTO recommendation_assessments
		(tenant_id, assessment_id, alert_id, proposal_id, disposition, reason, edit_summary,
		 model_version, provider, confidence_source, evidence_refs, assessed_by, supersedes_id,
		 idempotency_key, payload, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	var evidenceArg interface{}
	if evidenceRefs == "" {
		evidenceArg = nil
	} else {
		evidenceArg = evidenceRefs
	}
	var editSummaryArg interface{}
	if cp.EditSummary == "" {
		editSummaryArg = nil
	} else {
		editSummaryArg = cp.EditSummary
	}
	_, err = tx.ExecContext(ctx, insert,
		cp.TenantID, cp.AssessmentID, cp.AlertID, cp.ProposalID, cp.Disposition, cp.Reason, editSummaryArg,
		cp.ModelVersion, cp.Provider, cp.ConfidenceSource, evidenceArg, cp.AssessedBy, cp.SupersedesID,
		cp.IdempotencyKey, string(payload), cp.CreatedAt)
	if err != nil {
		return nil, false, resolutionUniqueViolationError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return cp, false, nil
}

// Assessments 返回 tenant+alert 下全部评估记录，按创建时间升序。
func (s *SQLStore) Assessments(ctx context.Context, alertID, tenantID string) ([]*proto.RecommendationAssessment, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT payload, created_at FROM recommendation_assessments WHERE tenant_id=? AND alert_id=? ORDER BY created_at ASC, assessment_id ASC`),
		tenantID, alertID)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] Assessments 查询失败 (tenant=%s alert=%s): %v", tenantID, alertID, err)
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]*proto.RecommendationAssessment, 0)
	for rows.Next() {
		var payload []byte
		var createdAt time.Time
		if err := rows.Scan(&payload, &createdAt); err != nil {
			return nil, err
		}
		var a proto.RecommendationAssessment
		if err := json.Unmarshal(payload, &a); err != nil {
			return nil, fmt.Errorf("stored assessment payload is invalid: %w", err)
		}
		a.CreatedAt = createdAt
		out = append(out, &a)
	}
	return out, rows.Err()
}
