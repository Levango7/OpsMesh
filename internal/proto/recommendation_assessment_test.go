package proto

import (
	"encoding/json"
	"testing"
)

func validAssessment() *RecommendationAssessment {
	return &RecommendationAssessment{
		SchemaVersion:    RecommendationAssessmentSchemaVersionV1,
		AssessmentID:     "a-1",
		TenantID:         "t1",
		AlertID:          "alert-1",
		ProposalID:       "proposal-1",
		Disposition:      DispositionAdopted,
		Reason:           "looks right",
		ModelVersion:     "v1",
		Provider:         "openai",
		ConfidenceSource: "evidence_refs",
		EvidenceRefs:     []string{"e1"},
		AssessedBy:       "human-admin",
		IdempotencyKey:   "idem-1",
	}
}

func TestRecommendationAssessmentValidation(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*RecommendationAssessment)
		wantErr bool
	}{
		{"valid adopted", func(a *RecommendationAssessment) {}, false},
		{"valid edited with reason", func(a *RecommendationAssessment) { a.Disposition = DispositionEdited }, false},
		{"edited missing reason", func(a *RecommendationAssessment) { a.Disposition = DispositionEdited; a.Reason = "" }, true},
		{"rejected missing reason", func(a *RecommendationAssessment) { a.Disposition = DispositionRejected; a.Reason = "" }, true},
		{"bad disposition", func(a *RecommendationAssessment) { a.Disposition = "not_offered" }, true},
		{"missing assessment_id", func(a *RecommendationAssessment) { a.AssessmentID = "" }, true},
		{"missing proposal_id", func(a *RecommendationAssessment) { a.ProposalID = "" }, true},
		{"missing assessed_by", func(a *RecommendationAssessment) { a.AssessedBy = "" }, true},
		{"missing idempotency_key", func(a *RecommendationAssessment) { a.IdempotencyKey = "" }, true},
		{"supersedes self", func(a *RecommendationAssessment) { a.SupersedesID = a.AssessmentID }, true},
		{"bad schema version", func(a *RecommendationAssessment) { a.SchemaVersion = "v2" }, true},
		{"too many evidence refs", func(a *RecommendationAssessment) {
			for i := 0; i < 129; i++ {
				a.EvidenceRefs = append(a.EvidenceRefs, "e")
			}
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := validAssessment()
			tc.mutate(a)
			err := a.ValidateForWrite()
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateForWrite() err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestParseRecommendationAssessmentDefaultsSchemaVersion(t *testing.T) {
	a := validAssessment()
	a.SchemaVersion = ""
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseRecommendationAssessment(raw)
	if err != nil {
		t.Fatalf("ParseRecommendationAssessment: %v", err)
	}
	if got.SchemaVersion != RecommendationAssessmentSchemaVersionV1 {
		t.Fatalf("SchemaVersion=%q want %q", got.SchemaVersion, RecommendationAssessmentSchemaVersionV1)
	}
}

func TestCloneRecommendationAssessmentIsolation(t *testing.T) {
	a := validAssessment()
	cp := CloneRecommendationAssessment(a)
	cp.EvidenceRefs[0] = "mutated"
	if a.EvidenceRefs[0] != "e1" {
		t.Fatal("CloneRecommendationAssessment shared evidence_refs slice")
	}
}
