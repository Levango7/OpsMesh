package sqlstore

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func assertAssessmentCreatedAtRecent(t *testing.T, label string, ts time.Time) {
	t.Helper()
	if ts.IsZero() {
		t.Fatalf("%s is zero time", label)
	}
	now := time.Now().UTC()
	if ts.Before(now.Add(-24*time.Hour)) || ts.After(now.Add(time.Minute)) {
		t.Fatalf("%s=%v outside expected window around now=%v", label, ts, now)
	}
}

func assessmentTestFixture(tenantID, alertID, assessmentID, idempotencyKey, supersedesID string) *proto.RecommendationAssessment {
	return &proto.RecommendationAssessment{
		SchemaVersion:    proto.RecommendationAssessmentSchemaVersionV1,
		AssessmentID:     assessmentID,
		TenantID:         tenantID,
		AlertID:          alertID,
		ProposalID:       "proposal-assessment-test",
		Disposition:      proto.DispositionEdited,
		Reason:           "operator adjusted remediation threshold",
		EditSummary:      "threshold 80 -> 85",
		ModelVersion:     "model-v1",
		Provider:         "test-provider",
		ConfidenceSource: "model",
		EvidenceRefs:     []string{"evidence-1"},
		AssessedBy:       "admin@example.com",
		SupersedesID:     supersedesID,
		IdempotencyKey:   idempotencyKey,
	}
}

func TestSQLRecommendationAssessmentMySQL(t *testing.T) {
	st, cleanup := newTestSQLStore(t)
	defer cleanup()

	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	tenantID := "tenant-assessment-mysql"
	alertID := "alert-assessment-" + suffix
	firstID := "assess-1-" + suffix
	secondID := "assess-2-" + suffix

	firstInput := assessmentTestFixture(tenantID, alertID, firstID, "idem-1-"+suffix, "")
	first, duplicate, err := st.RecordAssessment(ctx, firstInput)
	if err != nil {
		t.Fatalf("RecordAssessment first: %v", err)
	}
	if duplicate {
		t.Fatalf("first RecordAssessment duplicate=true, want false")
	}
	assertAssessmentCreatedAtRecent(t, "first.CreatedAt", first.CreatedAt)

	got, err := st.Assessments(ctx, alertID, tenantID)
	if err != nil {
		t.Fatalf("Assessments after first: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Assessments after first: len=%d, want 1", len(got))
	}
	if got[0].AssessmentID != firstID {
		t.Fatalf("Assessments after first: assessment_id=%q, want %q", got[0].AssessmentID, firstID)
	}
	assertAssessmentCreatedAtRecent(t, "Assessments()[0].CreatedAt", got[0].CreatedAt)
	if !got[0].CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("Assessments()[0].CreatedAt=%v, want %v (first RecordAssessment return)", got[0].CreatedAt, first.CreatedAt)
	}

	// 直接检查写入的原始 payload：created_at 必须在序列化前赋值，不能只靠读回回填掩盖写路径缺陷。
	var rawPayload []byte
	if err := st.db.QueryRowContext(ctx, // #nosec G701 -- 固定字面量 SQL，业务值均使用占位符
		`SELECT payload FROM recommendation_assessments WHERE tenant_id=? AND assessment_id=?`,
		tenantID, firstID).Scan(&rawPayload); err != nil {
		t.Fatalf("query raw payload: %v", err)
	}
	var fromPayload proto.RecommendationAssessment
	if err := json.Unmarshal(rawPayload, &fromPayload); err != nil {
		t.Fatalf("unmarshal raw payload: %v", err)
	}
	assertAssessmentCreatedAtRecent(t, "payload.created_at", fromPayload.CreatedAt)
	if !fromPayload.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("payload.created_at=%v, want %v (first RecordAssessment return)", fromPayload.CreatedAt, first.CreatedAt)
	}

	replay, duplicate, err := st.RecordAssessment(ctx, firstInput)
	if err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	if !duplicate {
		t.Fatalf("idempotent replay duplicate=false, want true")
	}
	assertAssessmentCreatedAtRecent(t, "replay.CreatedAt", replay.CreatedAt)
	if !replay.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("replay.CreatedAt=%v, want %v (first RecordAssessment return)", replay.CreatedAt, first.CreatedAt)
	}

	secondInput := assessmentTestFixture(tenantID, alertID, secondID, "idem-2-"+suffix, firstID)
	second, duplicate, err := st.RecordAssessment(ctx, secondInput)
	if err != nil {
		t.Fatalf("RecordAssessment supersedes: %v", err)
	}
	if duplicate {
		t.Fatalf("superseding RecordAssessment duplicate=true, want false")
	}
	assertAssessmentCreatedAtRecent(t, "second.CreatedAt", second.CreatedAt)

	got, err = st.Assessments(ctx, alertID, tenantID)
	if err != nil {
		t.Fatalf("Assessments after supersedes: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Assessments after supersedes: len=%d, want 2", len(got))
	}
	if got[0].AssessmentID != firstID || got[1].AssessmentID != secondID {
		t.Fatalf("Assessments order=[%q,%q], want [%q,%q]", got[0].AssessmentID, got[1].AssessmentID, firstID, secondID)
	}
	assertAssessmentCreatedAtRecent(t, "Assessments()[0].CreatedAt", got[0].CreatedAt)
	assertAssessmentCreatedAtRecent(t, "Assessments()[1].CreatedAt", got[1].CreatedAt)
	if !got[0].CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("Assessments()[0].CreatedAt=%v, want %v", got[0].CreatedAt, first.CreatedAt)
	}
	if !got[1].CreatedAt.Equal(second.CreatedAt) {
		t.Fatalf("Assessments()[1].CreatedAt=%v, want %v", got[1].CreatedAt, second.CreatedAt)
	}
	if got[1].SupersedesID != firstID {
		t.Fatalf("Assessments()[1].SupersedesID=%q, want %q", got[1].SupersedesID, firstID)
	}

	other, err := st.Assessments(ctx, alertID, "other-tenant")
	if err != nil {
		t.Fatalf("Assessments cross-tenant: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("Assessments cross-tenant: len=%d, want 0", len(other))
	}
}
