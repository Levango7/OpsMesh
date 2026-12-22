package sqlstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func sqlResolutionFixture(alertID string, sequence int64) *proto.AlertResolution {
	started := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	r := &proto.AlertResolution{
		SchemaVersion: proto.AIChangeSchemaVersionV1,
		ResolutionID:  fmt.Sprintf("%s-%d", alertID, sequence), TenantID: "t-sql", AlertID: alertID,
		ChangeID: "change-1", ProposalID: "proposal-1", SourceSystem: "levee", Sequence: sequence,
		FinalState: proto.ResolutionFinalSucceeded, AlertResolution: proto.AlertResolved,
		Execution: proto.ResolutionExecution{StepsTotal: 1, StepsSucceeded: 1, TargetsTotal: 1, TargetsSucceeded: 1, DurationSeconds: 4.56},
		Verification: proto.ResolutionVerification{Status: proto.ResolutionVerificationPassed,
			Checks: []proto.ResolutionCheck{{Name: "lag", Status: "passed", Observed: "0", Expected: "<=10"}}},
		Rollback: proto.ResolutionRollback{Status: proto.RollbackNotNeeded},
		EvidenceRefs: []proto.ResolutionEvidenceRef{{EvidenceID: "ev-sql", SourceSystem: "levee", Kind: "metric",
			Resource: "metric://change/change-1/lag", ObservedAt: started.Add(time.Minute), ExpiresAt: started.Add(time.Hour),
			Digest: proto.ResolutionDigest{Alg: "sha256", Value: strings.Repeat("c", 64)}, Trust: "machine_observed", Classification: "internal"}},
		Audit:   proto.ResolutionAudit{ChainID: "chain-sql", RecordHash: strings.Repeat("a", 64), Verified: true},
		Summary: "verified", StartedAt: started, CompletedAt: started.Add(time.Minute),
		LearningEligible: true, IdempotencyKey: fmt.Sprintf("%s-%d", alertID, sequence),
	}
	if err := r.RefreshContentDigest(); err != nil {
		panic(err)
	}
	return r
}

func testAlertResolutionBackend(t *testing.T, dsn string) {
	st, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	alertID := fmt.Sprintf("resolution-alert-%d", time.Now().UnixNano())
	first := sqlResolutionFixture(alertID, 2)
	receipt, err := st.RecordResolution(context.Background(), first)
	if err != nil || !receipt.Accepted || receipt.Stale {
		t.Fatalf("record receipt=%+v err=%v", receipt, err)
	}
	// A second instance proves both migration visibility and complete payload
	// reconstruction rather than in-process caching.
	st2, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.DB().Close() })
	got := st2.Resolution(context.Background(), first.AlertID, first.ChangeID, first.TenantID)
	if got == nil || got.Audit.RecordHash != first.Audit.RecordHash || got.EvidenceRefs[0].Resource != first.EvidenceRefs[0].Resource ||
		got.Verification.Checks[0].Observed != "0" || !got.LearningEligible {
		t.Fatalf("persisted resolution: %+v", got)
	}
	older := sqlResolutionFixture(alertID, 1)
	staleReceipt, err := st.RecordResolution(context.Background(), older)
	if err != nil || staleReceipt.Accepted || !staleReceipt.Stale || staleReceipt.Current.Sequence != 2 {
		t.Fatalf("stale receipt=%+v err=%v", staleReceipt, err)
	}
	if got := st.Resolution(context.Background(), first.AlertID, first.ChangeID, first.TenantID); got.Sequence != 2 {
		t.Fatalf("stale overwrote current: %+v", got)
	}
	staleReplay, err := st.RecordResolution(context.Background(), proto.CloneAlertResolution(older))
	if err != nil || !staleReplay.Duplicate || staleReplay.Accepted || !staleReplay.Stale || staleReplay.Current.Sequence != 2 {
		t.Fatalf("stale replay=%+v err=%v", staleReplay, err)
	}
	newer := sqlResolutionFixture(alertID, 3)
	if _, err := st.RecordResolution(context.Background(), newer); err != nil {
		t.Fatal(err)
	}
	latest, err := st.LatestResolution(context.Background(), alertID, first.TenantID)
	if err != nil || latest == nil || latest.Sequence != 3 {
		t.Fatalf("latest resolution=%+v err=%v", latest, err)
	}
	if other, err := st.LatestResolution(context.Background(), alertID, "other-tenant"); err != nil || other != nil {
		t.Fatalf("cross-tenant latest=%+v err=%v", other, err)
	}
	if missing, err := st.LatestResolution(context.Background(), "missing-"+alertID, first.TenantID); err != nil || missing != nil {
		t.Fatalf("missing latest=%+v err=%v", missing, err)
	}
	firstReplay, err := st.RecordResolution(context.Background(), proto.CloneAlertResolution(first))
	if err != nil || !firstReplay.Duplicate || !firstReplay.Accepted || firstReplay.Stale || firstReplay.Current.Sequence != 3 {
		t.Fatalf("accepted replay verdict changed: %+v err=%v", firstReplay, err)
	}
	competing := sqlResolutionFixture(alertID, 3)
	competing.ResolutionID = "competing-" + alertID
	competing.IdempotencyKey = competing.ResolutionID
	if err := competing.RefreshContentDigest(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordResolution(context.Background(), competing); !errors.Is(err, proto.ErrResolutionConflict) {
		t.Fatalf("competing sequence must conflict: %v", err)
	}
	sameID := proto.CloneAlertResolution(first)
	sameID.Summary = "changed"
	if err := sameID.RefreshContentDigest(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordResolution(context.Background(), sameID); !errors.Is(err, proto.ErrResolutionConflict) {
		t.Fatalf("same ID with new content must conflict: %v", err)
	}
	if other := st.Resolution(context.Background(), first.AlertID, first.ChangeID, "other-tenant"); other != nil {
		t.Fatalf("cross-tenant read: %+v", other)
	}
	legacyRaw := []byte(fmt.Sprintf(`{"alert_id":%q,"success":true,"summary":"legacy unverified","workflow_id":"legacy-change","duration":1000000000,"steps_total":1,"steps_failed":0,"rollback_used":false,"timestamp":"2026-11-30T09:00:00Z"}`, alertID))
	legacy, err := proto.ParseLegacyAlertResolution(legacyRaw, first.TenantID, alertID)
	if err != nil {
		t.Fatal(err)
	}
	legacyReceipt, err := st.RecordResolution(context.Background(), legacy)
	if err != nil || legacyReceipt.Resolution.FinalState != proto.ResolutionFinalPartiallyCompleted || legacyReceipt.Resolution.LearningEligible {
		t.Fatalf("legacy downgrade: %+v err=%v", legacyReceipt, err)
	}
}

func testAlertResolutionConcurrentRetry(t *testing.T, dsn string) {
	st, err := NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	alertID := fmt.Sprintf("resolution-concurrent-%d", time.Now().UnixNano())
	r := sqlResolutionFixture(alertID, 1)
	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	originals := make(chan int, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			receipt, err := st.RecordResolution(context.Background(), proto.CloneAlertResolution(r))
			if err != nil {
				errs <- err
				return
			}
			if !receipt.Duplicate {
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
		t.Fatalf("original receipts=%d, want 1", len(originals))
	}
}

func TestSQLAlertResolutionMySQL(t *testing.T) {
	dsn := os.Getenv("OPSMESH_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_MYSQL_DSN not set")
	}
	testAlertResolutionBackend(t, dsn)
	testAlertResolutionConcurrentRetry(t, dsn)
}

func TestSQLAlertResolutionPostgres(t *testing.T) {
	dsn := os.Getenv("OPSMESH_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_PG_DSN not set")
	}
	testAlertResolutionBackend(t, dsn)
	testAlertResolutionConcurrentRetry(t, dsn)
}
