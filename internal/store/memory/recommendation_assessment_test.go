package memory

import (
	"context"
	"errors"
	"testing"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func testAssessment(id, tenant, alert, proposal, idem string) *proto.RecommendationAssessment {
	return &proto.RecommendationAssessment{
		AssessmentID:   id,
		TenantID:       tenant,
		AlertID:        alert,
		ProposalID:     proposal,
		Disposition:    proto.DispositionRejected,
		Reason:         "unsafe command",
		AssessedBy:     "human-admin",
		IdempotencyKey: idem,
	}
}

func TestRecordAssessmentAppendOnlyAndIdempotency(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()
	a := testAssessment("a1", "t1", "alert-1", "proposal-1", "idem-1")

	stored, dup, err := m.RecordAssessment(ctx, a)
	if err != nil || dup || stored.AssessmentID != "a1" || stored.CreatedAt.IsZero() {
		t.Fatalf("first RecordAssessment: stored=%+v dup=%v err=%v", stored, dup, err)
	}
	again, dup, err := m.RecordAssessment(ctx, a)
	if err != nil || !dup || again.AssessmentID != "a1" {
		t.Fatalf("replay RecordAssessment: stored=%+v dup=%v err=%v", again, dup, err)
	}
	conflict := testAssessment("a1", "t1", "alert-1", "proposal-1", "idem-2")
	if _, _, err := m.RecordAssessment(ctx, conflict); !errors.Is(err, proto.ErrAssessmentConflict) {
		t.Fatalf("different content on same assessment_id: err=%v want ErrAssessmentConflict", err)
	}
	conflict2 := testAssessment("a2", "t1", "alert-1", "proposal-1", "idem-1")
	if _, _, err := m.RecordAssessment(ctx, conflict2); !errors.Is(err, proto.ErrAssessmentConflict) {
		t.Fatalf("different assessment_id on same idempotency_key: err=%v want ErrAssessmentConflict", err)
	}

	// supersedes 必须指向同 alert+proposal 的既有评估。
	sup := testAssessment("a2", "t1", "alert-1", "proposal-1", "idem-2")
	sup.SupersedesID = "a1"
	if _, _, err := m.RecordAssessment(ctx, sup); err != nil {
		t.Fatalf("supersedes RecordAssessment: %v", err)
	}
	badSup := testAssessment("a3", "t1", "alert-1", "proposal-1", "idem-3")
	badSup.SupersedesID = "missing"
	if _, _, err := m.RecordAssessment(ctx, badSup); !errors.Is(err, proto.ErrAssessmentConflict) {
		t.Fatalf("unknown supersedes_id: err=%v want ErrAssessmentConflict", err)
	}
	otherAlert := testAssessment("a4", "t1", "alert-2", "proposal-2", "idem-4")
	otherAlert.SupersedesID = "a1"
	if _, _, err := m.RecordAssessment(ctx, otherAlert); !errors.Is(err, proto.ErrAssessmentConflict) {
		t.Fatalf("cross-alert supersedes_id: err=%v want ErrAssessmentConflict", err)
	}

	items, err := m.Assessments(ctx, "alert-1", "t1")
	if err != nil || len(items) != 2 || items[0].AssessmentID != "a1" || items[1].AssessmentID != "a2" {
		t.Fatalf("Assessments: items=%+v err=%v", items, err)
	}
}

func TestAssessmentsTenantIsolation(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()
	if _, _, err := m.RecordAssessment(ctx, testAssessment("a1", "t1", "alert-1", "p1", "i1")); err != nil {
		t.Fatal(err)
	}
	items, err := m.Assessments(ctx, "alert-1", "t2")
	if err != nil || len(items) != 0 {
		t.Fatalf("cross-tenant Assessments leaked: items=%+v err=%v", items, err)
	}
}
