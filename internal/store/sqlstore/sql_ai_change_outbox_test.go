package sqlstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

func sqlOutboxFixture(tenantID, key string) *model.AIChangeOutboxRecord {
	payload := []byte(`{"schema_version":"ai-change/v1"}`)
	digest, _ := proto.ComputeProposalDigest(payload)
	return &model.AIChangeOutboxRecord{
		TenantID: tenantID, Kind: model.AIChangeKindProposal, IdempotencyKey: key,
		Revision: 1, ContentDigest: digest, Payload: payload,
	}
}

func testAIChangeOutboxBackend(t *testing.T, dsn string) {
	ctx := context.Background()
	st, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	// Keep repeated local/CI runs deterministic: list assertions order by
	// created_at ASC and would otherwise stop seeing this run's key.
	if _, err := st.DB().ExecContext(ctx, "DELETE FROM ai_change_outbox WHERE tenant_id IN ('t-sql','CaseTenant')"); err != nil {
		t.Fatalf("clean outbox test rows: %v", err)
	}
	key := fmt.Sprintf("proposal-%d", time.Now().UnixNano())
	_, duplicate, err := st.EnqueueAIChange(ctx, sqlOutboxFixture("t-sql", key))
	if err != nil || duplicate {
		t.Fatalf("first enqueue duplicate=%v err=%v", duplicate, err)
	}
	st2, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.DB().Close() })
	persisted, err := st2.AIChangeOutbox(ctx, "t-sql", model.AIChangeKindProposal, key)
	if err != nil || persisted.Status != model.AIChangeStatusPending {
		t.Fatalf("second instance read=%+v err=%v", persisted, err)
	}
	listed, err := st2.ListAIChangeOutbox(ctx, "t-sql", 10)
	if err != nil {
		t.Fatalf("list projection: %v", err)
	}
	var listedRecord *model.AIChangeOutboxRecord
	for _, record := range listed {
		if record.IdempotencyKey == key {
			listedRecord = record
			break
		}
	}
	if listedRecord == nil || len(listedRecord.Payload) != 0 {
		t.Fatalf("list projection did not include %s without payload", key)
	}
	if other, err := st2.ListAIChangeOutbox(ctx, "other-tenant", 10); err != nil || len(other) != 0 {
		t.Fatalf("cross-tenant list=%d err=%v", len(other), err)
	}
	if _, duplicate, err := st2.EnqueueAIChange(ctx, sqlOutboxFixture("t-sql", key)); err != nil || !duplicate {
		t.Fatalf("second instance replay duplicate=%v err=%v", duplicate, err)
	}
	conflict := sqlOutboxFixture("t-sql", key)
	conflict.Revision = 2
	if _, _, err := st.EnqueueAIChange(ctx, conflict); !errors.Is(err, model.ErrAIChangeConflict) {
		t.Fatalf("revision conflict=%v", err)
	}
	conflict = sqlOutboxFixture("t-sql", key)
	conflict.Payload = []byte(`{"schema_version":"ai-change/v1","changed":true}`)
	conflict.ContentDigest, _ = proto.ComputeProposalDigest(conflict.Payload)
	if _, _, err := st.EnqueueAIChange(ctx, conflict); !errors.Is(err, model.ErrAIChangeConflict) {
		t.Fatalf("digest conflict=%v", err)
	}
	if got, err := st.AIChangeOutbox(ctx, "other-tenant", model.AIChangeKindProposal, key); !errors.Is(err, model.ErrAIChangeNotFound) || got != nil {
		t.Fatalf("cross-tenant read=%+v err=%v", got, err)
	}

	leased, err := st.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, key, "worker-a", time.Now().Add(time.Second))
	if err != nil || leased.LeaseEpoch != 1 {
		t.Fatalf("lease=%+v err=%v", leased, err)
	}
	if _, err := st2.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, key, "worker-b", time.Now().Add(time.Second)); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("active lease shared across instances: %v", err)
	}
	if _, err := st2.CompleteAIChangeAttempt(ctx, "t-sql", model.AIChangeKindProposal, key, "worker-b", 1, model.AIChangeOutcome{Status: model.AIChangeStatusDelivered}); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("stale worker completed: %v", err)
	}
	completed, err := st.CompleteAIChangeAttempt(ctx, "t-sql", model.AIChangeKindProposal, key, "worker-a", 1, model.AIChangeOutcome{
		Status: model.AIChangeStatusRetry, LastError: "temporary", NextAttemptAt: time.Now().Add(1500 * time.Millisecond),
	})
	if err != nil || completed.Status != model.AIChangeStatusRetry || completed.AttemptCount != 1 {
		t.Fatalf("retry completion=%+v err=%v", completed, err)
	}
	if _, err := st2.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, key, "worker-b", time.Now().Add(time.Second)); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("retry acquired early: %v", err)
	}
	time.Sleep(1700 * time.Millisecond)
	leased, err = st2.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, key, "worker-b", time.Now().Add(time.Second))
	if err != nil || leased.LeaseEpoch != 2 {
		t.Fatalf("retry lease=%+v err=%v", leased, err)
	}
	if _, err := st2.CompleteAIChangeAttempt(ctx, "t-sql", model.AIChangeKindProposal, key, "worker-b", 2, model.AIChangeOutcome{Status: model.AIChangeStatusDelivered}); err != nil {
		t.Fatalf("complete delivered: %v", err)
	}

	recoveryKey := key + "-recovery"
	if _, _, err := st.EnqueueAIChange(ctx, sqlOutboxFixture("t-sql", recoveryKey)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, recoveryKey, "old-worker", time.Now().Add(1200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1400 * time.Millisecond)
	recovered, err := st2.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, recoveryKey, "new-worker", time.Now().Add(time.Second))
	if err != nil || recovered.LeaseEpoch != 2 {
		t.Fatalf("cross-instance recovery=%+v err=%v", recovered, err)
	}
	if _, err := st.CompleteAIChangeAttempt(ctx, "t-sql", model.AIChangeKindProposal, recoveryKey, "old-worker", 1, model.AIChangeOutcome{Status: model.AIChangeStatusDelivered}); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("stale recovery write: %v", err)
	}
	unknown, err := st2.CompleteAIChangeAttempt(ctx, "t-sql", model.AIChangeKindProposal, recoveryKey, "new-worker", 2, model.AIChangeOutcome{
		Status: model.AIChangeStatusUnknown, LastError: "timeout", NextAttemptAt: time.Now().Add(time.Minute),
	})
	if err != nil || unknown.Status != model.AIChangeStatusUnknown || unknown.LeaseOwner != "" {
		t.Fatalf("unknown completion=%+v err=%v", unknown, err)
	}

	expiredKey := key + "-expired"
	if _, _, err := st.EnqueueAIChange(ctx, sqlOutboxFixture("t-sql", expiredKey)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, expiredKey, "same-worker", time.Now().Add(1200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1400 * time.Millisecond)
	if _, err := st.CompleteAIChangeAttempt(ctx, "t-sql", model.AIChangeKindProposal, expiredKey, "same-worker", 1, model.AIChangeOutcome{Status: model.AIChangeStatusDelivered}); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("expired same-owner completion: %v", err)
	}

	failedKey := key + "-failed"
	if _, _, err := st.EnqueueAIChange(ctx, sqlOutboxFixture("t-sql", failedKey)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, failedKey, "worker-f", time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteAIChangeAttempt(ctx, "t-sql", model.AIChangeKindProposal, failedKey, "worker-f", 1, model.AIChangeOutcome{Status: model.AIChangeStatusFailed, LastError: "permanent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcquireAIChangeLease(ctx, "t-sql", model.AIChangeKindProposal, failedKey, "worker-g", time.Now().Add(time.Second)); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("failed record was reacquired: %v", err)
	}

	caseKey := key + "-case"
	if _, _, err := st.EnqueueAIChange(ctx, sqlOutboxFixture("CaseTenant", caseKey)); err != nil {
		t.Fatalf("case-sensitive enqueue: %v", err)
	}
	if _, err := st.AIChangeOutbox(ctx, "casetenant", model.AIChangeKindProposal, caseKey); !errors.Is(err, model.ErrAIChangeNotFound) {
		t.Fatalf("tenant lookup ignored case: %v", err)
	}
	if listed, err := st.ListAIChangeOutbox(ctx, "casetenant", 10); err != nil || len(listed) != 0 {
		t.Fatalf("case-insensitive tenant list=%d err=%v", len(listed), err)
	}
}

func testAIChangeOutboxConcurrentRetry(t *testing.T, dsn string) {
	st, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	key := fmt.Sprintf("concurrent-%d", time.Now().UnixNano())
	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	originals := make(chan int, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, duplicate, err := st.EnqueueAIChange(context.Background(), sqlOutboxFixture("t-sql", key))
			if err != nil {
				errs <- err
				return
			}
			if !duplicate {
				originals <- 1
			}
		}()
	}
	wg.Wait()
	close(errs)
	close(originals)
	for err := range errs {
		t.Error(err)
	}
	if len(originals) != 1 {
		t.Fatalf("originals=%d, want 1", len(originals))
	}
}

func testAIChangeOutboxConcurrentAcquire(t *testing.T, dsn string) {
	st1, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st1.DB().Close() })
	st2, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.DB().Close() })
	key := fmt.Sprintf("lease-%d", time.Now().UnixNano())
	if _, _, err := st1.EnqueueAIChange(context.Background(), sqlOutboxFixture("t-sql", key)); err != nil {
		t.Fatal(err)
	}
	const callers = 8
	start := make(chan struct{})
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func(i int) {
			<-start
			store := st1
			if i%2 == 1 {
				store = st2
			}
			_, err := store.AcquireAIChangeLease(context.Background(), "t-sql", model.AIChangeKindProposal, key, fmt.Sprintf("worker-%d", i), time.Now().Add(2*time.Second))
			results <- err
		}(i)
	}
	close(start)
	successes, conflicts := 0, 0
	for i := 0; i < callers; i++ {
		switch err := <-results; {
		case err == nil:
			successes++
		case errors.Is(err, model.ErrAIChangeLeaseConflict):
			conflicts++
		default:
			t.Errorf("unexpected acquire error: %v", err)
		}
	}
	if successes != 1 || conflicts != callers-1 {
		t.Fatalf("lease winners=%d conflicts=%d", successes, conflicts)
	}
	record, err := st1.AIChangeOutbox(context.Background(), "t-sql", model.AIChangeKindProposal, key)
	if err != nil || record.LeaseEpoch != 1 || record.Status != model.AIChangeStatusSending {
		t.Fatalf("winner record=%+v err=%v", record, err)
	}
}

func testAIChangeOutboxConcurrentClaim(t *testing.T, dsn string) {
	st1, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st1.DB().Close() })
	st2, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.DB().Close() })
	if _, err := st1.DB().Exec(`DELETE FROM ai_change_outbox`); err != nil {
		t.Fatalf("clear outbox: %v", err)
	}
	suffix := time.Now().UnixNano()
	for i := 0; i < 2; i++ {
		rec := sqlOutboxFixture("t-claim", fmt.Sprintf("claim-%d-%d", suffix, i))
		if _, _, err := st1.EnqueueAIChange(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
	}
	const callers = 8
	start := make(chan struct{})
	type result struct {
		record *model.AIChangeOutboxRecord
		err    error
	}
	results := make(chan result, callers)
	for i := 0; i < callers; i++ {
		go func(i int) {
			<-start
			store := st1
			if i%2 == 1 {
				store = st2
			}
			now := time.Now().UTC()
			record, err := store.ClaimNextAIChange(context.Background(), fmt.Sprintf("claim-worker-%d", i), now, now.Add(2*time.Second))
			results <- result{record: record, err: err}
		}(i)
	}
	close(start)
	seen := map[string]struct{}{}
	errs := 0
	for i := 0; i < callers; i++ {
		got := <-results
		if got.err != nil {
			t.Errorf("claim error: %v", got.err)
			errs++
			continue
		}
		if got.record == nil {
			continue
		}
		key := got.record.TenantID + "/" + got.record.IdempotencyKey
		if _, dup := seen[key]; dup {
			t.Errorf("record %s claimed twice", key)
		}
		seen[key] = struct{}{}
	}
	if len(seen) > 2 || errs != 0 {
		t.Fatalf("unique claims=%d errs=%d, want at most 2/0", len(seen), errs)
	}
	// SKIP LOCKED 的合法时序：一个并发调用可以因为另一事务正持有行锁而
	// 返回空，这不等于该记录永久不可领取。生产 worker 会在下一轮继续 drain；
	// 测试也做同样的事，仍要求最终两条都各被领取一次且没有重复。
	for len(seen) < 2 {
		now := time.Now().UTC()
		record, err := st1.ClaimNextAIChange(context.Background(), "claim-drain", now, now.Add(2*time.Second))
		if err != nil {
			t.Fatalf("drain claim error: %v", err)
		}
		if record == nil {
			break
		}
		key := record.TenantID + "/" + record.IdempotencyKey
		if _, dup := seen[key]; dup {
			t.Errorf("record %s claimed twice (concurrent + drain)", key)
		}
		seen[key] = struct{}{}
	}
	if len(seen) != 2 || errs != 0 {
		t.Fatalf("unique claims=%d errs=%d, want 2/0", len(seen), errs)
	}
}

func TestSQLAIChangeOutboxMySQL(t *testing.T) {
	dsn := os.Getenv("OPSMESH_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_MYSQL_DSN not set")
	}
	testAIChangeOutboxBackend(t, dsn)
	testAIChangeOutboxConcurrentRetry(t, dsn)
	testAIChangeOutboxConcurrentAcquire(t, dsn)
	testAIChangeOutboxConcurrentClaim(t, dsn)
	testAIChangeOutboxTerminalCleanup(t, dsn)
	testAIChangeOutboxCount(t, dsn)
	testAIChangeOutboxAlertLink(t, dsn)
}

func TestSQLAIChangeOutboxPostgres(t *testing.T) {
	dsn := os.Getenv("OPSMESH_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_PG_DSN not set")
	}
	testAIChangeOutboxBackend(t, dsn)
	testAIChangeOutboxConcurrentRetry(t, dsn)
	testAIChangeOutboxConcurrentAcquire(t, dsn)
	testAIChangeOutboxConcurrentClaim(t, dsn)
	testAIChangeOutboxTerminalCleanup(t, dsn)
	testAIChangeOutboxCount(t, dsn)
	testAIChangeOutboxAlertLink(t, dsn)
}

// testAIChangeOutboxAlertLink 守护 alert_id 关联列与跨 Change 最新查询：
// 按 tenant+alert 取最新一条，跨租户与缺失告警返回 nil。
func testAIChangeOutboxAlertLink(t *testing.T, dsn string) {
	ctx := context.Background()
	st, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	if _, err := st.DB().ExecContext(ctx, "DELETE FROM ai_change_outbox WHERE tenant_id IN ('t-sql-alert','other-alert')"); err != nil {
		t.Fatalf("clean alert-link rows: %v", err)
	}
	first := sqlOutboxFixture("t-sql-alert", "alert-link-1")
	first.AlertID = "alert-1"
	second := sqlOutboxFixture("t-sql-alert", "alert-link-2")
	second.AlertID = "alert-1"
	other := sqlOutboxFixture("other-alert", "alert-link-other")
	other.AlertID = "alert-1"
	for _, rec := range []*model.AIChangeOutboxRecord{first, second, other} {
		if _, _, err := st.EnqueueAIChange(ctx, rec); err != nil {
			t.Fatalf("enqueue %s: %v", rec.IdempotencyKey, err)
		}
	}
	latest, err := st.LatestAIChangeByAlert(ctx, "t-sql-alert", "alert-1")
	if err != nil || latest == nil || latest.IdempotencyKey != "alert-link-2" {
		t.Fatalf("latest=%+v err=%v", latest, err)
	}
	if got, err := st.LatestAIChangeByAlert(ctx, "other-alert", "alert-1"); err != nil || got == nil || got.IdempotencyKey != "alert-link-other" {
		t.Fatalf("cross-tenant latest=%+v err=%v", got, err)
	}
	if missing, err := st.LatestAIChangeByAlert(ctx, "t-sql-alert", "missing"); err != nil || missing != nil {
		t.Fatalf("missing latest=%+v err=%v", missing, err)
	}
}

// testAIChangeOutboxTerminalCleanup 守护 outbox 终态清理的 SQL 路径：
// 仅删除 delivered/failed 且 updated_at 早于 cutoff 的记录；
// pending/retry/sending 与跨租户记录一律保留。
func testAIChangeOutboxTerminalCleanup(t *testing.T, dsn string) {
	ctx := context.Background()
	st, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	if _, err := st.DB().ExecContext(ctx, "DELETE FROM ai_change_outbox WHERE tenant_id IN ('t-clean-a','t-clean-b')"); err != nil {
		t.Fatalf("clean outbox test rows: %v", err)
	}

	old := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	fresh := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	seed := func(tenant, key, status string, updated time.Time) {
		t.Helper()
		if _, _, err := st.EnqueueAIChange(ctx, sqlOutboxFixture(tenant, key)); err != nil {
			t.Fatalf("enqueue %s/%s: %v", tenant, key, err)
		}
		if _, err := st.DB().ExecContext(ctx,
			st.dialect.ConvertPlaceholders(`UPDATE ai_change_outbox SET status=?, updated_at=? WHERE tenant_id=? AND idempotency_key=?`),
			status, updated, tenant, key); err != nil {
			t.Fatalf("seed %s/%s: %v", tenant, key, err)
		}
	}

	seed("t-clean-a", "delivered-old", model.AIChangeStatusDelivered, old)
	seed("t-clean-a", "failed-old", model.AIChangeStatusFailed, old)
	seed("t-clean-a", "delivered-fresh", model.AIChangeStatusDelivered, fresh)
	seed("t-clean-a", "pending-old", model.AIChangeStatusPending, old)
	seed("t-clean-a", "retry-old", model.AIChangeStatusRetry, old)
	seed("t-clean-a", "sending-old", model.AIChangeStatusSending, old)
	seed("t-clean-b", "delivered-old", model.AIChangeStatusDelivered, old)

	deleted, err := st.DeleteTerminalAIChangeBefore(ctx, "t-clean-a", cutoff)
	if err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted=%d, want 2（t-clean-a 的旧 delivered+failed）", deleted)
	}

	remaining, err := st.ListAIChangeOutbox(ctx, "t-clean-a", 100)
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if len(remaining) != 4 {
		t.Fatalf("t-clean-a remaining=%d, want 4（fresh delivered + pending + retry + sending）", len(remaining))
	}
	for _, r := range remaining {
		switch r.IdempotencyKey {
		case "delivered-old", "failed-old":
			t.Fatalf("终态旧记录 %s 应被清理", r.IdempotencyKey)
		}
	}

	// 跨租户隔离：t-clean-b 的旧 delivered 必须仍在
	bRemaining, err := st.ListAIChangeOutbox(ctx, "t-clean-b", 100)
	if err != nil {
		t.Fatalf("list t-clean-b failed: %v", err)
	}
	if len(bRemaining) != 1 {
		t.Fatalf("t-clean-b remaining=%d, want 1（跨租户不得被清理）", len(bRemaining))
	}
}

// testAIChangeOutboxCount 守护 outbox 每租户配额的计数原语：
// 只计 pending/sending/retry/unknown 在途记录；delivered/failed
// 终态不计；跨租户隔离。
func testAIChangeOutboxCount(t *testing.T, dsn string) {
	ctx := context.Background()
	st, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	if _, err := st.DB().ExecContext(ctx, "DELETE FROM ai_change_outbox WHERE tenant_id IN ('t-count-a','t-count-b')"); err != nil {
		t.Fatalf("clean outbox test rows: %v", err)
	}

	seed := func(tenant, key, status string) {
		t.Helper()
		if _, _, err := st.EnqueueAIChange(ctx, sqlOutboxFixture(tenant, key)); err != nil {
			t.Fatalf("enqueue %s/%s: %v", tenant, key, err)
		}
		if _, err := st.DB().ExecContext(ctx,
			st.dialect.ConvertPlaceholders(`UPDATE ai_change_outbox SET status=? WHERE tenant_id=? AND idempotency_key=?`),
			status, tenant, key); err != nil {
			t.Fatalf("seed %s/%s: %v", tenant, key, err)
		}
	}

	seed("t-count-a", "pending", model.AIChangeStatusPending)
	seed("t-count-a", "sending", model.AIChangeStatusSending)
	seed("t-count-a", "retry", model.AIChangeStatusRetry)
	seed("t-count-a", "unknown", model.AIChangeStatusUnknown)
	seed("t-count-a", "delivered", model.AIChangeStatusDelivered)
	seed("t-count-a", "failed", model.AIChangeStatusFailed)
	seed("t-count-b", "pending", model.AIChangeStatusPending)

	count, err := st.CountNonTerminalAIChange(ctx, "t-count-a")
	if err != nil {
		t.Fatalf("count failed: %v", err)
	}
	if count != 4 {
		t.Fatalf("t-count-a count=%d, want 4（pending+send+retry+unknown）", count)
	}

	bCount, err := st.CountNonTerminalAIChange(ctx, "t-count-b")
	if err != nil {
		t.Fatalf("count t-count-b failed: %v", err)
	}
	if bCount != 1 {
		t.Fatalf("t-count-b count=%d, want 1（跨租户隔离）", bCount)
	}

	empty, err := st.CountNonTerminalAIChange(ctx, "t-count-absent")
	if err != nil {
		t.Fatalf("count absent tenant failed: %v", err)
	}
	if empty != 0 {
		t.Fatalf("absent tenant count=%d, want 0", empty)
	}
}
