package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

const aiChangeOutboxColumns = `tenant_id, alert_id, kind, idempotency_key, revision, content_digest, payload, status, attempt_count, next_attempt_at, lease_owner, lease_epoch, lease_expires_at, last_error, created_at, updated_at`

// aiChangeClaimablePredicate is shared by the candidate read and the fencing
// UPDATE so both evaluate exactly the same eligibility rules.
const aiChangeClaimablePredicate = `((status IN ('pending','retry','unknown') AND (next_attempt_at IS NULL OR next_attempt_at<=?))
	OR (status='sending' AND (lease_expires_at IS NULL OR lease_expires_at<=?)))`

// aiChangeClaimAttempts bounds the optimistic claim loop. A lost race means
// another replica took this row, not that the queue is empty.
const aiChangeClaimAttempts = 8

// aiChangeOutboxListColumns keeps the list query out of the payload column.
// A status query must not read 100 rows of up to 1 MiB each; single-record
// reads still use aiChangeOutboxColumns.
const aiChangeOutboxListColumns = `tenant_id, alert_id, kind, idempotency_key, revision, content_digest, '' AS payload, status, attempt_count, next_attempt_at, lease_owner, lease_epoch, lease_expires_at, last_error, created_at, updated_at`

func scanAIChangeOutbox(scanner rowScanner) (*model.AIChangeOutboxRecord, error) {
	var record model.AIChangeOutboxRecord
	var payload []byte
	var nextAttemptAt, leaseExpiresAt sql.NullTime
	var leaseOwner, lastError sql.NullString
	if err := scanner.Scan(
		&record.TenantID, &record.AlertID, &record.Kind, &record.IdempotencyKey, &record.Revision,
		&record.ContentDigest, &payload, &record.Status, &record.AttemptCount,
		&nextAttemptAt, &leaseOwner, &record.LeaseEpoch, &leaseExpiresAt,
		&lastError, &record.CreatedAt, &record.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, err
	}
	record.Payload = nil
	if len(payload) > 0 {
		record.Payload = append(json.RawMessage(nil), payload...)
	}
	if nextAttemptAt.Valid {
		record.NextAttemptAt = nextAttemptAt.Time
	}
	if leaseOwner.Valid {
		record.LeaseOwner = leaseOwner.String
	}
	if leaseExpiresAt.Valid {
		record.LeaseExpiresAt = leaseExpiresAt.Time
	}
	if lastError.Valid {
		record.LastError = lastError.String
	}
	return model.CloneAIChangeOutboxRecord(&record), nil
}

func (s *SQLStore) AIChangeOutbox(ctx context.Context, tenantID, kind, key string) (*model.AIChangeOutboxRecord, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	record, err := scanAIChangeOutbox(s.db.QueryRowContext(ctx, // #nosec G701 -- fixed columns; business values are bound
		s.dialect.ConvertPlaceholders(`SELECT `+aiChangeOutboxColumns+` FROM ai_change_outbox WHERE tenant_id=? AND kind=? AND idempotency_key=?`),
		tenantID, kind, key))
	if errors.Is(err, model.ErrNotFound) {
		return nil, model.ErrAIChangeNotFound
	}
	return record, err
}

func (s *SQLStore) ListAIChangeOutbox(ctx context.Context, tenantID string, limit int) ([]*model.AIChangeOutboxRecord, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, // #nosec G701 -- fixed columns and ordering; business values are bound
		s.dialect.ConvertPlaceholders(`SELECT `+aiChangeOutboxListColumns+` FROM ai_change_outbox WHERE tenant_id=? ORDER BY created_at ASC, idempotency_key ASC LIMIT ?`),
		tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*model.AIChangeOutboxRecord, 0)
	for rows.Next() {
		record, err := scanAIChangeOutbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, record)
	}
	return out, rows.Err()
}

// LatestAIChangeByAlert returns the newest non-terminal-aware record for one
// alert. Alert detail uses it to distinguish "resolution pending delivery" from
// "no result received"; terminal states are still useful diagnostics, so the
// projection returns them instead of filtering them away.
func (s *SQLStore) LatestAIChangeByAlert(ctx context.Context, tenantID, alertID string) (*model.AIChangeOutboxRecord, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	if tenantID == "" {
		tenantID = model.DefaultTenantID
	}
	if alertID == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	record, err := scanAIChangeOutbox(s.db.QueryRowContext(ctx, // #nosec G701 -- fixed columns; business values are bound
		s.dialect.ConvertPlaceholders(`SELECT tenant_id, alert_id, kind, idempotency_key, revision, content_digest, '' AS payload, status, attempt_count, next_attempt_at, lease_owner, lease_epoch, lease_expires_at, last_error, created_at, updated_at FROM ai_change_outbox WHERE tenant_id=? AND alert_id=? ORDER BY created_at DESC, idempotency_key DESC LIMIT 1`),
		tenantID, alertID))
	if errors.Is(err, model.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		storefail.RecordCtx(ctx, "[store] LatestAIChangeByAlert 查询失败 (tenant=%s alert=%s): %v", tenantID, alertID, err)
		return nil, err
	}
	return record, nil
}

func (s *SQLStore) EnqueueAIChange(ctx context.Context, record *model.AIChangeOutboxRecord) (*model.AIChangeOutboxRecord, bool, error) {
	if s.db == nil {
		return nil, false, fmt.Errorf("database not available")
	}
	if err := model.ValidateAIChangeRecord(record); err != nil {
		return nil, false, err
	}
	cp := model.CloneAIChangeOutboxRecord(record)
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
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for attempt := 0; attempt < 4; attempt++ {
		stored, duplicate, err := s.enqueueAIChangeAttempt(ctx, cp)
		if !isResolutionRetryableLockError(err) || attempt == 3 {
			return stored, duplicate, err
		}
		backoff := time.Duration(10*(1<<attempt)) * time.Millisecond
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-time.After(backoff):
		}
	}
	return nil, false, fmt.Errorf("unreachable outbox enqueue retry")
}

func (s *SQLStore) enqueueAIChangeAttempt(ctx context.Context, cp *model.AIChangeOutboxRecord) (*model.AIChangeOutboxRecord, bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	existing, err := scanAIChangeOutbox(tx.QueryRowContext(ctx, // #nosec G701 -- fixed columns and lock; values are bound
		s.dialect.ConvertPlaceholders(`SELECT `+aiChangeOutboxColumns+` FROM ai_change_outbox WHERE tenant_id=? AND kind=? AND idempotency_key=? FOR UPDATE`),
		cp.TenantID, cp.Kind, cp.IdempotencyKey))
	if err == nil {
		if existing.Revision != cp.Revision || existing.ContentDigest != cp.ContentDigest {
			return nil, false, model.ErrAIChangeConflict
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		return existing, true, nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		return nil, false, err
	}
	insert := s.dialect.ConvertPlaceholders(`INSERT INTO ai_change_outbox (` + aiChangeOutboxColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if _, err := tx.ExecContext(ctx, insert, // #nosec G701 -- fixed columns; all values are bound
		cp.TenantID, cp.AlertID, cp.Kind, cp.IdempotencyKey, cp.Revision, cp.ContentDigest, cp.Payload,
		cp.Status, cp.AttemptCount, nullTime(cp.NextAttemptAt), nullString(cp.LeaseOwner), cp.LeaseEpoch,
		nullTime(cp.LeaseExpiresAt), nullString(cp.LastError), cp.CreatedAt, cp.UpdatedAt); err != nil {
		if isResolutionUniqueViolation(err) {
			_ = tx.Rollback()
			existing, readErr := s.AIChangeOutbox(ctx, cp.TenantID, cp.Kind, cp.IdempotencyKey)
			if readErr == nil && existing.Revision == cp.Revision && existing.ContentDigest == cp.ContentDigest {
				return existing, true, nil
			}
			return nil, false, model.ErrAIChangeConflict
		}
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return cp, false, nil
}

func (s *SQLStore) AcquireAIChangeLease(ctx context.Context, tenantID, kind, key, owner string, expiresAt time.Time) (*model.AIChangeOutboxRecord, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	if owner == "" {
		return nil, fmt.Errorf("lease owner is required")
	}
	now := time.Now().UTC()
	if !expiresAt.After(now) {
		return nil, fmt.Errorf("lease expiry must be in the future")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	existing, err := s.AIChangeOutbox(ctx, tenantID, kind, key)
	if err != nil {
		return nil, err
	}
	expectedEpoch := existing.LeaseEpoch + 1
	nowExpr := s.dialect.NowExpr()
	expiryExpr := s.dialect.TimestampAfterExpr(expiresAt.Sub(now))
	result, err := s.db.ExecContext(ctx, // #nosec G701 -- fixed conditional update; clock expressions are dialect constants and business values are bound
		s.dialect.ConvertPlaceholders(`UPDATE ai_change_outbox SET lease_epoch=lease_epoch+1, lease_owner=?, lease_expires_at=`+expiryExpr+`, status='sending', updated_at=`+nowExpr+` WHERE tenant_id=? AND kind=? AND idempotency_key=? AND lease_epoch=? AND status IN ('pending','retry','unknown','sending') AND (next_attempt_at IS NULL OR next_attempt_at<=`+nowExpr+`) AND (lease_owner IS NULL OR lease_expires_at IS NULL OR lease_expires_at<=`+nowExpr+`)`),
		owner, tenantID, kind, key, expectedEpoch-1)
	if err != nil {
		return nil, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, model.ErrAIChangeLeaseConflict
	}
	record, err := scanAIChangeOutbox(s.db.QueryRowContext(ctx, // #nosec G701 -- fixed owner+epoch read; values are bound
		s.dialect.ConvertPlaceholders(`SELECT `+aiChangeOutboxColumns+` FROM ai_change_outbox WHERE tenant_id=? AND kind=? AND idempotency_key=? AND lease_owner=? AND lease_epoch=?`),
		tenantID, kind, key, owner, expectedEpoch))
	if errors.Is(err, model.ErrNotFound) {
		return nil, model.ErrAIChangeLeaseConflict
	}
	return record, err
}

func (s *SQLStore) ClaimNextAIChange(ctx context.Context, owner string, now, leaseUntil time.Time) (*model.AIChangeOutboxRecord, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	if owner == "" {
		return nil, fmt.Errorf("lease owner is required")
	}
	if !leaseUntil.After(now) {
		return nil, fmt.Errorf("lease expiry must be in the future")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Claim optimistically instead of `SELECT ... ORDER BY ... FOR UPDATE
	// SKIP LOCKED`: MySQL may satisfy the ORDER BY with a filesort, and a
	// locking read locks every candidate row it scans before LIMIT is
	// applied. Concurrent claimers then SKIP all candidates, so a sweep only
	// claims one row. The UPDATE below repeats the eligibility predicate and
	// fences on lease_epoch, so a lost race is retried, never stolen.
	selectStmt := s.dialect.ConvertPlaceholders(
		`SELECT ` + aiChangeOutboxColumns + ` FROM ai_change_outbox WHERE ` + aiChangeClaimablePredicate +
			` ORDER BY created_at ASC, idempotency_key ASC LIMIT 1`)
	updateStmt := s.dialect.ConvertPlaceholders(
		`UPDATE ai_change_outbox
		 SET status='sending', lease_epoch=?, lease_owner=?, lease_expires_at=?, updated_at=?
		 WHERE tenant_id=? AND kind=? AND idempotency_key=? AND lease_epoch=? AND ` + aiChangeClaimablePredicate)
	for attempt := 0; attempt < aiChangeClaimAttempts; attempt++ {
		record, err := scanAIChangeOutbox(s.db.QueryRowContext(ctx, // #nosec G701 -- fixed columns/conditions; values are bound
			selectStmt, now, now))
		if errors.Is(err, model.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		nextEpoch := record.LeaseEpoch + 1
		updated, err := s.db.ExecContext(ctx, updateStmt, // #nosec G701 -- fixed conditional update; values are bound
			nextEpoch, owner, leaseUntil, now, record.TenantID, record.Kind, record.IdempotencyKey, record.LeaseEpoch, now, now)
		if err != nil {
			return nil, err
		}
		affected, err := updated.RowsAffected()
		if err != nil {
			return nil, err
		}
		if affected != 1 {
			// Another claimer won this candidate between the read and the
			// epoch-fenced update; read the next candidate.
			continue
		}
		record.Status = model.AIChangeStatusSending
		record.LeaseEpoch = nextEpoch
		record.LeaseOwner = owner
		record.LeaseExpiresAt = leaseUntil.UTC()
		record.UpdatedAt = now.UTC()
		return record, nil
	}
	return nil, nil
}

func (s *SQLStore) CompleteAIChangeAttempt(ctx context.Context, tenantID, kind, key, owner string, epoch int64, outcome model.AIChangeOutcome) (*model.AIChangeOutboxRecord, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	if err := model.ValidateAIChangeOutcome(outcome); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	nextExpr := "NULL"
	if outcome.Status == model.AIChangeStatusRetry || outcome.Status == model.AIChangeStatusUnknown {
		ttl := outcome.NextAttemptAt.Sub(now)
		if ttl < 0 {
			ttl = 0
		}
		nextExpr = s.dialect.TimestampAfterExpr(ttl)
	}
	nowExpr := s.dialect.NowExpr()
	result, err := s.db.ExecContext(ctx, // #nosec G701 -- fixed owner+epoch conditional update; clock expressions are dialect constants and business values are bound
		s.dialect.ConvertPlaceholders(`UPDATE ai_change_outbox SET attempt_count=attempt_count+1, status=?, last_error=?, next_attempt_at=`+nextExpr+`, lease_owner=NULL, lease_expires_at=NULL, updated_at=`+nowExpr+` WHERE tenant_id=? AND kind=? AND idempotency_key=? AND lease_owner=? AND lease_epoch=? AND status='sending' AND lease_expires_at>`+nowExpr+``),
		outcome.Status, nullString(outcome.LastError), tenantID, kind, key, owner, epoch)
	if err != nil {
		return nil, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, model.ErrAIChangeLeaseConflict
	}
	return s.AIChangeOutbox(ctx, tenantID, kind, key)
}

func (s *SQLStore) DeleteTerminalAIChangeBefore(ctx context.Context, tenantID string, cutoff time.Time) (int64, error) {
	if s.db == nil {
		return 0, fmt.Errorf("database not available")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result, err := s.db.ExecContext(ctx, // #nosec G701 -- fixed terminal-state cleanup; values are bound
		s.dialect.ConvertPlaceholders(`DELETE FROM ai_change_outbox WHERE tenant_id=? AND status IN ('delivered','failed') AND updated_at<?`),
		tenantID, cutoff.UTC())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *SQLStore) CountNonTerminalAIChange(ctx context.Context, tenantID string) (int, error) {
	if s.db == nil {
		return 0, fmt.Errorf("database not available")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var count int
	err := s.db.QueryRowContext(ctx, // #nosec G701 -- fixed status set and tenant; values are bound
		s.dialect.ConvertPlaceholders(`SELECT COUNT(*) FROM ai_change_outbox WHERE tenant_id=? AND status IN ('pending','sending','retry','unknown')`),
		tenantID).Scan(&count)
	if err != nil {
		return 0, err
	}
	return count, nil
}
