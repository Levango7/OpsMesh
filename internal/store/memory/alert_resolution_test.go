package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func testResolution(sequence int64) *proto.AlertResolution {
	started := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	r := &proto.AlertResolution{
		SchemaVersion: proto.AIChangeSchemaVersionV1,
		ResolutionID:  fmt.Sprintf("resolution-%d", sequence), TenantID: "t1", AlertID: "a1",
		ChangeID: "c1", ProposalID: "p1", SourceSystem: "levee", Sequence: sequence,
		FinalState: proto.ResolutionFinalSucceeded, AlertResolution: proto.AlertResolved,
		Execution: proto.ResolutionExecution{StepsTotal: 1, StepsSucceeded: 1, TargetsTotal: 1, TargetsSucceeded: 1, DurationSeconds: 12},
		Verification: proto.ResolutionVerification{Status: proto.ResolutionVerificationPassed,
			Checks: []proto.ResolutionCheck{{Name: "lag", Status: "passed", Observed: "0", Expected: "<=10"}}},
		Rollback: proto.ResolutionRollback{Status: proto.RollbackNotNeeded},
		EvidenceRefs: []proto.ResolutionEvidenceRef{{EvidenceID: "ev-1", SourceSystem: "levee", Kind: "metric",
			Resource: "metric://change/c1/lag", ObservedAt: started.Add(time.Minute), ExpiresAt: started.Add(time.Hour),
			Digest: proto.ResolutionDigest{Alg: "sha256", Value: strings.Repeat("b", 64)}, Trust: "machine_observed", Classification: "internal"}},
		Audit:   proto.ResolutionAudit{ChainID: "chain-1", RecordHash: strings.Repeat("a", 64), Verified: true},
		Summary: "verified", StartedAt: started, CompletedAt: started.Add(time.Minute),
		LearningEligible: true, IdempotencyKey: fmt.Sprintf("resolution-%d", sequence),
	}
	if err := r.RefreshContentDigest(); err != nil {
		panic(err)
	}
	return r
}

func TestRecordResolutionPersistsCompletePayloadAndClones(t *testing.T) {
	s := NewMemoryStore()
	r := testResolution(1)
	receipt, err := s.RecordResolution(context.Background(), r)
	if err != nil || !receipt.Accepted || receipt.Stale || receipt.Duplicate {
		t.Fatalf("record receipt=%+v err=%v", receipt, err)
	}
	receipt.Resolution.EvidenceRefs[0].Resource = "mutated"
	receipt.Resolution.Verification.Checks[0].Observed = "mutated"
	r.Summary = "caller mutation"
	got := s.Resolution(context.Background(), "a1", "c1", "t1")
	if got == nil || got.EvidenceRefs[0].Resource != "metric://change/c1/lag" ||
		got.Verification.Checks[0].Observed != "0" || got.Summary != "verified" || !got.LearningEligible {
		t.Fatalf("storage alias or payload loss: %+v", got)
	}
	if other := s.Resolution(context.Background(), "a1", "c1", "t2"); other != nil {
		t.Fatalf("cross-tenant read: %+v", other)
	}
}

func TestRecordResolutionIdempotencyAndConflicts(t *testing.T) {
	s := NewMemoryStore()
	r := testResolution(1)
	first, err := s.RecordResolution(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.RecordResolution(context.Background(), proto.CloneAlertResolution(r))
	if err != nil || !replay.Duplicate || replay.Accepted != first.Accepted || replay.Stale != first.Stale {
		t.Fatalf("unstable replay: first=%+v replay=%+v err=%v", first, replay, err)
	}
	sameID := proto.CloneAlertResolution(r)
	sameID.Summary = "different content"
	if err := sameID.RefreshContentDigest(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordResolution(context.Background(), sameID); !errors.Is(err, proto.ErrResolutionConflict) {
		t.Fatalf("same resolution_id with new digest must conflict: %v", err)
	}
	sameKey := proto.CloneAlertResolution(r)
	sameKey.ResolutionID = "another-resolution"
	sameKey.Sequence++
	if err := sameKey.RefreshContentDigest(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordResolution(context.Background(), sameKey); !errors.Is(err, proto.ErrResolutionConflict) {
		t.Fatalf("same idempotency_key with another ID must conflict: %v", err)
	}
}

func TestRecordResolutionStaleDoesNotOverwriteAndReplayStaysStale(t *testing.T) {
	s := NewMemoryStore()
	newer := testResolution(2)
	if _, err := s.RecordResolution(context.Background(), newer); err != nil {
		t.Fatal(err)
	}
	older := testResolution(1)
	receipt, err := s.RecordResolution(context.Background(), older)
	if err != nil || receipt.Accepted || !receipt.Stale || receipt.Current.Sequence != 2 {
		t.Fatalf("stale receipt=%+v err=%v", receipt, err)
	}
	if got := s.Resolution(context.Background(), "a1", "c1", "t1"); got.Sequence != 2 {
		t.Fatalf("stale overwrote current: %+v", got)
	}
	replay, err := s.RecordResolution(context.Background(), proto.CloneAlertResolution(older))
	if err != nil || !replay.Duplicate || replay.Accepted || !replay.Stale || replay.Current.Sequence != 2 {
		t.Fatalf("stale replay changed its original verdict: %+v err=%v", replay, err)
	}
}

func TestRecordResolutionRejectsCompetingSequenceAndBadDigest(t *testing.T) {
	s := NewMemoryStore()
	first := testResolution(1)
	if _, err := s.RecordResolution(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	competing := proto.CloneAlertResolution(first)
	competing.ResolutionID = "competing-resolution"
	competing.IdempotencyKey = "competing-resolution"
	if err := competing.RefreshContentDigest(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordResolution(context.Background(), competing); !errors.Is(err, proto.ErrResolutionConflict) {
		t.Fatalf("same change+sequence must conflict: %v", err)
	}
	badDigest := testResolution(3)
	badDigest.Summary = "not rehashed"
	if _, err := s.RecordResolution(context.Background(), badDigest); err == nil {
		t.Fatal("digest mismatch must fail before storage")
	}
}

func TestLatestResolutionAcrossChangesAndTenants(t *testing.T) {
	s := NewMemoryStore()
	first := testResolution(1)
	second := testResolution(4)
	second.ChangeID = "c2"
	if err := second.RefreshContentDigest(); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*proto.AlertResolution{first, second} {
		if _, err := s.RecordResolution(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LatestResolution(context.Background(), "a1", "t1")
	if err != nil || got == nil || got.Sequence != 4 || got.ChangeID != "c2" {
		t.Fatalf("latest=%+v err=%v", got, err)
	}
	if other, err := s.LatestResolution(context.Background(), "a1", "t2"); err != nil || other != nil {
		t.Fatalf("cross-tenant latest=%+v err=%v", other, err)
	}
	if missing, err := s.LatestResolution(context.Background(), "missing", "t1"); err != nil || missing != nil {
		t.Fatalf("missing latest=%+v err=%v", missing, err)
	}
}

func TestRecordResolutionConcurrentRetryHasSingleOriginal(t *testing.T) {
	s := NewMemoryStore()
	r := testResolution(1)
	const callers = 20
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	originals := make(chan int, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			receipt, err := s.RecordResolution(context.Background(), proto.CloneAlertResolution(r))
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
