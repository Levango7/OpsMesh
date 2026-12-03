package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

const proposalDeliveryColumns = `id, tenant_id, proposal_id, revision, idempotency_key,
	proposal_digest, payload, state, attempts, next_attempt_at, lease_owner, lease_until,
	fencing_epoch, last_error, acceptance_json, acceptance_state, change_id, plan_hash,
	created_at, updated_at`

func scanProposalDelivery(scanner interface{ Scan(...any) error }) (*model.ProposalDelivery, error) {
	var d model.ProposalDelivery
	var lease sql.NullTime
	err := scanner.Scan(
		&d.ID, &d.TenantID, &d.ProposalID, &d.Revision, &d.IdempotencyKey,
		&d.ProposalDigest, &d.Payload, &d.State, &d.Attempts, &d.NextAttemptAt,
		&d.LeaseOwner, &lease, &d.FencingEpoch, &d.LastError, &d.AcceptanceJSON,
		&d.AcceptanceState, &d.ChangeID, &d.PlanHash, &d.CreatedAt, &d.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if lease.Valid {
		t := lease.Time
		d.LeaseUntil = &t
	}
	return &d, nil
}

func (s *SQLStore) EnqueueProposalDelivery(ctx context.Context, d *model.ProposalDelivery) (*model.ProposalDelivery, bool, error) {
	if d == nil || d.TenantID == "" || d.ProposalID == "" || d.Revision < 1 || d.IdempotencyKey == "" {
		return nil, false, model.ErrProposalDeliveryInvalid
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
	cols := []string{"tenant_id", "proposal_id", "revision", "id", "idempotency_key",
		"proposal_digest", "payload", "state", "attempts", "next_attempt_at", "lease_owner",
		"lease_until", "fencing_epoch", "last_error", "acceptance_json", "acceptance_state",
		"change_id", "plan_hash", "created_at", "updated_at"}
	args := []any{d.TenantID, d.ProposalID, d.Revision, d.ID, d.IdempotencyKey,
		d.ProposalDigest, d.Payload, d.State, d.Attempts, d.NextAttemptAt, d.LeaseOwner,
		nil, d.FencingEpoch, d.LastError, d.AcceptanceJSON, d.AcceptanceState,
		d.ChangeID, d.PlanHash, d.CreatedAt, d.UpdatedAt}
	res, err := s.db.ExecContext(ctx, s.dialect.InsertIgnore("ai_proposal_outbox", cols), args...) // #nosec G701 -- 固定表名/列清单，业务值全部参数化
	if err != nil {
		return nil, false, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	if rows > 0 {
		return d, true, nil
	}
	existing, err := s.GetProposalDelivery(ctx, d.TenantID, d.ProposalID, d.Revision)
	if err != nil || existing != nil {
		return existing, false, err
	}
	// A different proposal may have claimed the unique idempotency key. Return
	// it so the caller can surface a conflict instead of a phantom success.
	existing, err = scanProposalDelivery(s.db.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT `+proposalDeliveryColumns+` FROM ai_proposal_outbox WHERE tenant_id=? AND idempotency_key=?`),
		d.TenantID, d.IdempotencyKey))
	return existing, false, err
}

func (s *SQLStore) ClaimProposalDelivery(ctx context.Context, owner string, now, leaseUntil time.Time) (*model.ProposalDelivery, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, s.dialect.ConvertPlaceholders( // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		`SELECT `+proposalDeliveryColumns+` FROM ai_proposal_outbox
		 WHERE (state IN ('pending','retry') AND next_attempt_at <= ?)
		    OR (state = 'sending' AND lease_until < ?)
		 ORDER BY next_attempt_at ASC LIMIT 1 FOR UPDATE SKIP LOCKED`), now, now)
	d, err := scanProposalDelivery(row)
	if err != nil {
		return nil, err
	}
	if d == nil {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	nextEpoch := d.FencingEpoch + 1
	if _, err := tx.ExecContext(ctx, s.dialect.ConvertPlaceholders( // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		`UPDATE ai_proposal_outbox
		 SET state='sending', attempts=attempts+1, lease_owner=?, lease_until=?,
		     fencing_epoch=?, updated_at=?
		 WHERE id=? AND fencing_epoch=?`),
		owner, leaseUntil, nextEpoch, now, d.ID, d.FencingEpoch); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	d.State = model.ProposalDeliverySending
	d.Attempts++
	d.LeaseOwner = owner
	t := leaseUntil
	d.LeaseUntil = &t
	d.FencingEpoch = nextEpoch
	d.UpdatedAt = now
	return d, nil
}

func (s *SQLStore) CompleteProposalDelivery(ctx context.Context, id, owner string, epoch int64, acceptanceJSON, acceptanceState, changeID, planHash string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.dialect.ConvertPlaceholders( // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		`UPDATE ai_proposal_outbox
		 SET state='accepted', acceptance_json=?, acceptance_state=?, change_id=?, plan_hash=?,
		     last_error='', lease_owner='', lease_until=NULL, updated_at=?
		 WHERE id=? AND lease_owner=? AND fencing_epoch=? AND state='sending'`),
		acceptanceJSON, acceptanceState, changeID, planHash, now, id, owner, epoch)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *SQLStore) FailProposalDelivery(ctx context.Context, id, owner string, epoch int64, lastError string, next, now time.Time) (bool, error) {
	state := model.ProposalDeliveryRetry
	var nextAt any = next
	if next.IsZero() {
		state = model.ProposalDeliveryDead
		nextAt = now
	}
	res, err := s.db.ExecContext(ctx, s.dialect.ConvertPlaceholders( // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		`UPDATE ai_proposal_outbox
		 SET state=?, last_error=?, next_attempt_at=?, lease_owner='', lease_until=NULL, updated_at=?
		 WHERE id=? AND lease_owner=? AND fencing_epoch=? AND state='sending'`),
		state, lastError, nextAt, now, id, owner, epoch)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *SQLStore) GetProposalDelivery(ctx context.Context, tenantID, proposalID string, revision int) (*model.ProposalDelivery, error) {
	if tenantID == "" {
		tenantID = model.DefaultTenantID
	}
	return scanProposalDelivery(s.db.QueryRowContext(ctx, s.dialect.ConvertPlaceholders( // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		`SELECT `+proposalDeliveryColumns+` FROM ai_proposal_outbox
		 WHERE tenant_id=? AND proposal_id=? AND revision=?`), tenantID, proposalID, revision))
}

func (s *SQLStore) ListProposalDeliveries(ctx context.Context, tenantID string, limit int) ([]*model.ProposalDelivery, error) {
	if limit <= 0 {
		limit = 100
	}
	var query string
	var args []any
	if tenantID == "" {
		query = `SELECT ` + proposalDeliveryColumns + ` FROM ai_proposal_outbox ORDER BY updated_at DESC LIMIT ?`
		args = []any{limit}
	} else {
		query = `SELECT ` + proposalDeliveryColumns + ` FROM ai_proposal_outbox WHERE tenant_id=? ORDER BY updated_at DESC LIMIT ?`
		args = []any{tenantID, limit}
	}
	rows, err := s.db.QueryContext(ctx, s.dialect.ConvertPlaceholders(query), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]*model.ProposalDelivery, 0)
	for rows.Next() {
		d, err := scanProposalDelivery(rows)
		if err != nil {
			return nil, fmt.Errorf("scan proposal delivery: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

var _ model.ProposalOutboxStore = (*SQLStore)(nil)
