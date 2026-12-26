package aiops

// p1_eval.go computes the JOINT-P1-02 / OPS-P1-METRIC-01 evaluation metrics
// from persisted per-run records. It is deliberately a pure function: no I/O,
// no global state, no filtering of failed runs.
//
// Why a separate record type instead of reusing ChangeProposal or the outbox:
// evaluation is about the *outcome* of one attempt (diagnosis, adoption,
// execution, rollback, resolution, cost), while the proposal/outbox records
// describe delivery. Joining them here would make the metric depend on the
// internal shape of two storage schemas. The evaluation record is the stable
// input contract; a later store/API can project it without changing formulas.
//
// Missing data is not silently dropped: every record contributes to Runs, and
// malformed fields increment InvalidRecords. Rates with a zero denominator are
// reported as 0 and their *_Samples field tells the reader not to interpret
// them as a measured zero.

import (
	"math"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// P1 disposition values. A proposal that was never shown is not_offered; an
// empty value is a malformed record, not an implicit not_offered.
const (
	P1DispositionAdopted    = "adopted"
	P1DispositionEdited     = "edited"
	P1DispositionRejected   = "rejected"
	P1DispositionNotOffered = "not_offered"
)

// P1EvalRecord is one persisted pilot/evaluation attempt. Times are UTC.
// EvidenceRequired/EvidencePresent are IDs or stable fingerprints; the metric
// only compares membership, not evidence payloads.
type P1EvalRecord struct {
	RunID string `json:"run_id"`

	DiagnosisStartedAt  time.Time `json:"diagnosis_started_at"`
	DiagnosisFinishedAt time.Time `json:"diagnosis_finished_at"`

	EvidenceRequired []string `json:"evidence_required"`
	EvidencePresent  []string `json:"evidence_present"`

	Disposition string `json:"disposition"` // adopted | edited | rejected | not_offered

	ChangeSubmitted    bool `json:"change_submitted"`
	Executed           bool `json:"executed"`
	VerificationPassed bool `json:"verification_passed"`
	RollbackTriggered  bool `json:"rollback_triggered"`
	RollbackSucceeded  bool `json:"rollback_succeeded"`
	AlertResolved      bool `json:"alert_resolved"`
	AuditVerified      bool `json:"audit_verified"`

	CostUSD       float64 `json:"cost_usd"`
	FailureReason string  `json:"failure_reason,omitempty"`
}

// P1Metrics is the recomputable JOINT-P1-02 scorecard. Counts next to each
// rate make a zero denominator visible instead of looking like a measured 0%.
type P1Metrics struct {
	Runs           int `json:"runs"`
	InvalidRecords int `json:"invalid_records"`
	FailedRunsKept int `json:"failed_runs_kept"`

	DiagnosisDurationSamples int     `json:"diagnosis_duration_samples"`
	MeanDiagnosisSeconds     float64 `json:"mean_diagnosis_seconds"`
	MedianDiagnosisSeconds   float64 `json:"median_diagnosis_seconds"`

	Offered  int `json:"offered"`
	Adopted  int `json:"adopted"`
	Edited   int `json:"edited"`
	Rejected int `json:"rejected"`

	AdoptionRate float64 `json:"adoption_rate"`
	EditRate     float64 `json:"edit_rate"`
	RejectRate   float64 `json:"reject_rate"`

	ChangeSubmitted int `json:"change_submitted"`
	Executed        int `json:"executed"`
	AlertResolved   int `json:"alert_resolved"`

	FirstFixRate float64 `json:"first_fix_rate"`

	RollbackTriggered   int     `json:"rollback_triggered"`
	RollbackSucceeded   int     `json:"rollback_succeeded"`
	RollbackRate        float64 `json:"rollback_rate"`
	RollbackSuccessRate float64 `json:"rollback_success_rate"`

	EvidenceRecords      int     `json:"evidence_records"`
	EvidenceCompleteRuns int     `json:"evidence_complete_runs"`
	EvidenceCoverageRate float64 `json:"evidence_coverage_rate"`
	EvidenceCompleteRate float64 `json:"evidence_complete_rate"`

	AuditVerified       int     `json:"audit_verified"`
	AuditExportPassRate float64 `json:"audit_export_pass_rate"`

	TotalCostUSD     float64 `json:"total_cost_usd"`
	CostPerChangeUSD float64 `json:"cost_per_change_usd"`
}

// ComputeP1Metrics aggregates records without removing failures. A record with
// an empty/duplicate RunID increments InvalidRecords and is skipped from rate
// denominators so a replay does not double-weight one attempt; it still counts
// in Runs. An unknown disposition, negative/non-finite cost, or a
// finish-before-start timestamp also increments InvalidRecords, while the
// record's valid fields still contribute.
func ComputeP1Metrics(records []P1EvalRecord) P1Metrics {
	m := P1Metrics{Runs: len(records)}
	seenRuns := make(map[string]struct{}, len(records))
	var durations []float64
	var requiredTotal, presentTotal int
	var costTotal float64
	firstFix := 0

	for _, record := range records {
		if record.RunID == "" {
			m.InvalidRecords++
			continue
		}
		if _, seen := seenRuns[record.RunID]; seen {
			m.InvalidRecords++
			continue
		}
		seenRuns[record.RunID] = struct{}{}
		invalid := false

		if record.FailureReason != "" {
			m.FailedRunsKept++
		}

		if !record.DiagnosisStartedAt.IsZero() && !record.DiagnosisFinishedAt.IsZero() {
			d := record.DiagnosisFinishedAt.Sub(record.DiagnosisStartedAt)
			if d < 0 {
				invalid = true
			} else {
				durations = append(durations, d.Seconds())
			}
		}

		if math.IsNaN(record.CostUSD) || math.IsInf(record.CostUSD, 0) || record.CostUSD < 0 {
			invalid = true
		} else {
			costTotal += record.CostUSD
		}

		switch record.Disposition {
		case P1DispositionAdopted:
			m.Offered++
			m.Adopted++
		case P1DispositionEdited:
			m.Offered++
			m.Edited++
		case P1DispositionRejected:
			m.Offered++
			m.Rejected++
		case P1DispositionNotOffered:
			// Not in the adoption denominator: there was no decision to make.
		default:
			invalid = true
		}

		if record.ChangeSubmitted {
			m.ChangeSubmitted++
		}
		if record.Executed {
			m.Executed++
			if record.VerificationPassed && !record.RollbackTriggered && record.AlertResolved {
				firstFix++
			}
			// Audit export is measured over executed changes: a refused run can
			// still carry a verified audit chain (a failed-run Resolution), but
			// it is not in the executed denominator and must not push the pass
			// rate above 1.
			if record.AuditVerified {
				m.AuditVerified++
			}
		}
		if record.AlertResolved {
			m.AlertResolved++
		}
		if record.RollbackTriggered {
			m.RollbackTriggered++
		}
		if record.RollbackSucceeded {
			m.RollbackSucceeded++
		}

		required := uniqueNonEmpty(record.EvidenceRequired)
		present := uniqueNonEmpty(record.EvidencePresent)
		if len(required) > 0 {
			m.EvidenceRecords++
			requiredTotal += len(required)
			complete := true
			for id := range required {
				if _, ok := present[id]; ok {
					presentTotal++
				} else {
					complete = false
				}
			}
			if complete {
				m.EvidenceCompleteRuns++
			}
		}
		if invalid {
			m.InvalidRecords++
		}
	}

	m.DiagnosisDurationSamples = len(durations)
	if len(durations) > 0 {
		sum := 0.0
		for _, d := range durations {
			sum += d
		}
		m.MeanDiagnosisSeconds = sum / float64(len(durations))
		// Percentile copies and sorts its input, so durations stays reusable.
		if p50, err := Percentile(durations, 50); err == nil {
			m.MedianDiagnosisSeconds = p50
		}
	}

	m.AdoptionRate = ratio(m.Adopted+m.Edited, m.Offered)
	m.EditRate = ratio(m.Edited, m.Offered)
	m.RejectRate = ratio(m.Rejected, m.Offered)

	// A first fix is a submitted+executed change that verified, did not need a
	// rollback, and actually resolved the alert. Blocked proposals are not in
	// this denominator; they are visible through ChangeSubmitted vs Executed.
	m.FirstFixRate = ratio(firstFix, m.Executed)

	m.RollbackRate = ratio(m.RollbackTriggered, m.Executed)
	m.RollbackSuccessRate = ratio(m.RollbackSucceeded, m.RollbackTriggered)

	m.EvidenceCoverageRate = ratio(presentTotal, requiredTotal)
	m.EvidenceCompleteRate = ratio(m.EvidenceCompleteRuns, m.EvidenceRecords)
	m.AuditExportPassRate = ratio(m.AuditVerified, m.Executed)

	m.TotalCostUSD = costTotal
	m.CostPerChangeUSD = ratioFloat(costTotal, float64(m.Executed))
	return m
}

func uniqueNonEmpty(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			out[value] = struct{}{}
		}
	}
	return out
}

func ratio(numerator, denominator int) float64 {
	return ratioFloat(float64(numerator), float64(denominator))
}

func ratioFloat(numerator, denominator float64) float64 {
	if denominator == 0 {
		return 0
	}
	return numerator / denominator
}

// AssessmentProjection 把已落库的人工 RecommendationAssessment 投影为
// P1EvalRecord，供 ComputeP1Metrics 统计「采纳 / 修改 / 拒绝」比率（§9 验收指标）。
//
// 语义边界（OPS-ASSESS-P1-01 裁决 Q2）：仅投影人对建议的评价；
// ChangeSubmitted / Executed / VerificationPassed / AlertResolved / AuditVerified
// 一律为 false，不推断任何变更结果，也不参与 learning_eligible 推导。
func AssessmentProjection(assessments []*proto.RecommendationAssessment) []P1EvalRecord {
	out := make([]P1EvalRecord, 0, len(assessments))
	for _, a := range assessments {
		if a == nil {
			continue
		}
		out = append(out, P1EvalRecord{
			RunID:           a.AssessmentID,
			Disposition:     a.Disposition,
			EvidencePresent: append([]string(nil), a.EvidenceRefs...),
		})
	}
	return out
}
