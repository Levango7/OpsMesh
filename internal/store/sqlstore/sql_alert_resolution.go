package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/model"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

func scanAlertResolution(scanner rowScanner) (*proto.ResolutionReceipt, error) {
	var payload []byte
	var accepted, stale bool
	var createdAt, updatedAt time.Time
	if err := scanner.Scan(&payload, &accepted, &stale, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, err
	}
	resolution, err := proto.ParseChangeResolution(payload)
	if err != nil {
		return nil, fmt.Errorf("stored resolution payload is invalid: %w", err)
	}
	resolution.CreatedAt = createdAt
	resolution.UpdatedAt = updatedAt
	return &proto.ResolutionReceipt{Resolution: resolution, Accepted: accepted, Stale: stale}, nil
}

func (s *SQLStore) resolutionBool(v bool) interface{} {
	if s.dialect.DriverName() == "pgx" {
		return v
	}
	return boolToInt(v)
}

func isResolutionUniqueViolation(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1062
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func resolutionUniqueViolationError(err error) error {
	if isResolutionUniqueViolation(err) {
		return model.ErrConflict
	}
	return err
}

func (s *SQLStore) resolutionByID(ctx context.Context, tenantID, resolutionID string) (*proto.ResolutionReceipt, error) {
	return scanAlertResolution(s.db.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT payload, accepted, stale, created_at, updated_at FROM alert_resolutions WHERE tenant_id=? AND resolution_id=?`),
		tenantID, resolutionID))
}

func (s *SQLStore) resolutionByIdempotencyKey(ctx context.Context, tx *sql.Tx, tenantID, key string) (*proto.ResolutionReceipt, error) {
	return scanAlertResolution(tx.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT payload, accepted, stale, created_at, updated_at FROM alert_resolutions WHERE tenant_id=? AND idempotency_key=?`),
		tenantID, key))
}

func isResolutionRetryableLockError(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1213 || mysqlErr.Number == 1205
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40P01" || pgErr.Code == "55P03")
}

func (s *SQLStore) RecordResolution(ctx context.Context, r *proto.AlertResolution) (*proto.ResolutionReceipt, error) {
	if r == nil {
		return nil, fmt.Errorf("resolution is required")
	}
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	cp := proto.CloneAlertResolution(r)
	if cp.TenantID == "" {
		cp.TenantID = DefaultTenantID
	}
	if err := cp.ValidateForWrite(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var receipt *proto.ResolutionReceipt
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		receipt, err = s.recordResolutionAttempt(ctx, cp)
		if !isResolutionRetryableLockError(err) || attempt == 3 {
			return receipt, err
		}
		backoff := time.Duration(10*(1<<attempt)) * time.Millisecond
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
	}
	return receipt, err
}

func (s *SQLStore) recordResolutionAttempt(ctx context.Context, cp *proto.AlertResolution) (*proto.ResolutionReceipt, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	receipt, err := s.recordResolutionTx(ctx, tx, cp, time.Now().UTC())
	if err == nil {
		return receipt, nil
	}
	if uniqueErr := resolutionUniqueViolationError(err); uniqueErr != nil {
		// A concurrent identical insert may win between the initial read and the
		// unique constraint. Re-read outside the rolled-back transaction and return
		// its original verdict; all other unique conflicts return ErrConflict.
		_ = tx.Rollback()
		existing, readErr := s.resolutionByID(ctx, cp.TenantID, cp.ResolutionID)
		if readErr == nil && existing.Resolution.ContentDigest == cp.ContentDigest && existing.Resolution.IdempotencyKey == cp.IdempotencyKey {
			existing.Current = s.Resolution(ctx, cp.AlertID, cp.ChangeID, cp.TenantID)
			existing.Duplicate = true
			return existing, nil
		}
		return nil, uniqueErr
	}
	return nil, err
}

func (s *SQLStore) recordResolutionTx(ctx context.Context, tx *sql.Tx, cp *proto.AlertResolution, now time.Time) (*proto.ResolutionReceipt, error) {
	latestRow := tx.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT payload, accepted, stale, created_at, updated_at FROM alert_resolutions WHERE tenant_id=? AND alert_id=? AND change_id=? ORDER BY sequence DESC LIMIT 1 FOR UPDATE`),
		cp.TenantID, cp.AlertID, cp.ChangeID)
	latest, err := scanAlertResolution(latestRow)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			latest = nil
		} else {
			return nil, err
		}
	}
	existing, err := scanAlertResolution(tx.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT payload, accepted, stale, created_at, updated_at FROM alert_resolutions WHERE tenant_id=? AND resolution_id=?`),
		cp.TenantID, cp.ResolutionID))
	if err == nil {
		if existing.Resolution.ContentDigest != cp.ContentDigest || existing.Resolution.IdempotencyKey != cp.IdempotencyKey {
			return nil, fmt.Errorf("%w: resolution_id", proto.ErrResolutionConflict)
		}
		existing.Duplicate = true
		if latest != nil {
			existing.Current = proto.CloneAlertResolution(latest.Resolution)
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return existing, nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		return nil, err
	}
	byKey, err := s.resolutionByIdempotencyKey(ctx, tx, cp.TenantID, cp.IdempotencyKey)
	if err == nil && byKey != nil {
		return nil, fmt.Errorf("%w: idempotency_key", proto.ErrResolutionConflict)
	}
	if !errors.Is(err, model.ErrNotFound) {
		return nil, err
	}
	if latest != nil && latest.Resolution.Sequence == cp.Sequence {
		return nil, fmt.Errorf("%w: sequence", proto.ErrResolutionConflict)
	}
	accepted := latest == nil || cp.Sequence > latest.Resolution.Sequence
	payload, err := cp.CanonicalJSON()
	if err != nil {
		return nil, err
	}
	cp.CreatedAt = now
	cp.UpdatedAt = now
	insert := s.dialect.ConvertPlaceholders(`INSERT INTO alert_resolutions (tenant_id, resolution_id, idempotency_key, alert_id, change_id, proposal_id, sequence, final_state, alert_resolution, verification_status, rollback_status, learning_eligible, content_digest, payload, accepted, stale, started_at, completed_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if _, err := tx.ExecContext(ctx, insert, // #nosec G701 -- 固定列清单，所有业务值均参数化
		cp.TenantID, cp.ResolutionID, cp.IdempotencyKey, cp.AlertID, cp.ChangeID, cp.ProposalID, cp.Sequence,
		cp.FinalState, cp.AlertResolution, cp.Verification.Status, cp.Rollback.Status,
		s.resolutionBool(cp.LearningEligible), cp.ContentDigest.Value, string(payload),
		s.resolutionBool(accepted), s.resolutionBool(!accepted), cp.StartedAt.UTC(), cp.CompletedAt.UTC(), now, now); err != nil {
		return nil, err
	}
	receipt := &proto.ResolutionReceipt{Resolution: proto.CloneAlertResolution(cp), Accepted: accepted, Stale: !accepted}
	if accepted {
		receipt.Current = proto.CloneAlertResolution(cp)
	} else if latest != nil {
		receipt.Current = proto.CloneAlertResolution(latest.Resolution)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return receipt, nil
}

// Resolution returns the highest sequence without exposing another tenant's
// receipts. Query errors fail closed to a nil result and are recorded.
func (s *SQLStore) Resolution(ctx context.Context, alertID, changeID, tenantID string) *proto.AlertResolution {
	if s.db == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	receipt, err := scanAlertResolution(s.db.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT payload, accepted, stale, created_at, updated_at FROM alert_resolutions WHERE tenant_id=? AND alert_id=? AND change_id=? ORDER BY sequence DESC LIMIT 1`),
		tenantID, alertID, changeID))
	if errors.Is(err, model.ErrNotFound) {
		return nil
	}
	if err != nil {
		storefail.RecordCtx(ctx, "[store] Resolution 查询失败 (tenant=%s alert=%s change=%s): %v", tenantID, alertID, changeID, err)
		return nil
	}
	return receipt.Resolution
}

// LatestResolution returns the most recently completed accepted result across
// all Changes for one tenant+alert without exposing another tenant's receipts.
// sequence is only monotonic inside a Change, so cross-Change ordering uses
// completed_at, then updated_at. A missing row is (nil, nil); query failures are
// returned so the HTTP layer can fail closed.
func (s *SQLStore) LatestResolution(ctx context.Context, alertID, tenantID string) (*proto.AlertResolution, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	receipt, err := scanAlertResolution(s.db.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		s.dialect.ConvertPlaceholders(`SELECT payload, accepted, stale, created_at, updated_at FROM alert_resolutions WHERE tenant_id=? AND alert_id=? AND accepted=? ORDER BY completed_at DESC, updated_at DESC, sequence DESC LIMIT 1`),
		tenantID, alertID, s.resolutionBool(true)))
	if errors.Is(err, model.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		storefail.RecordCtx(ctx, "[store] LatestResolution 查询失败 (tenant=%s alert=%s): %v", tenantID, alertID, err)
		return nil, err
	}
	return proto.CloneAlertResolution(receipt.Resolution), nil
}
