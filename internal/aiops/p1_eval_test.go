package aiops

import (
	"testing"
	"time"
)

func p1Time(seconds int) time.Time {
	return time.Date(2026, 12, 1, 0, 0, seconds, 0, time.UTC)
}

func TestComputeP1MetricsCountsOutcomesAndFailures(t *testing.T) {
	records := []P1EvalRecord{
		{
			RunID:              "run-1",
			DiagnosisStartedAt: p1Time(0), DiagnosisFinishedAt: p1Time(10),
			EvidenceRequired: []string{"mysql-replication", "topology"},
			EvidencePresent:  []string{"mysql-replication", "topology"},
			Disposition:      P1DispositionAdopted,
			ChangeSubmitted:  true, Executed: true, VerificationPassed: true,
			AlertResolved: true, AuditVerified: true, CostUSD: 1,
		},
		{
			RunID:              "run-2",
			DiagnosisStartedAt: p1Time(0), DiagnosisFinishedAt: p1Time(30),
			EvidenceRequired: []string{"mysql-replication", "topology"},
			EvidencePresent:  []string{"mysql-replication"},
			Disposition:      P1DispositionEdited,
			ChangeSubmitted:  true, Executed: true, VerificationPassed: false,
			RollbackTriggered: true, RollbackSucceeded: true,
			CostUSD: 2, FailureReason: "verification failed",
		},
		{
			RunID: "run-3", Disposition: P1DispositionNotOffered,
			EvidenceRequired: []string{"mysql-replication"},
			EvidencePresent:  []string{"mysql-replication"},
			CostUSD:          0.5, FailureReason: "transient jitter self-healed",
		},
		{
			RunID: "run-4", Disposition: P1DispositionRejected,
		},
		{
			RunID:            "run-5",
			EvidenceRequired: []string{"mysql-replication", "topology"},
			EvidencePresent:  []string{"mysql-replication", "topology"},
			Disposition:      P1DispositionAdopted,
			ChangeSubmitted:  true, Executed: true, VerificationPassed: true,
			AlertResolved: false, AuditVerified: true, CostUSD: 1,
			FailureReason: "rollback succeeded but business did not recover",
		},
		{
			// Replay of run-1: retained in Runs, but must not double-weight rates.
			RunID: "run-1", Disposition: P1DispositionAdopted,
			ChangeSubmitted: true, Executed: true, VerificationPassed: true,
			AlertResolved: true, CostUSD: 100,
		},
		{ // malformed: no RunID
			Disposition: P1DispositionAdopted, Executed: true, CostUSD: 5,
		},
		{
			RunID: "run-8", Disposition: P1DispositionAdopted,
			EvidenceRequired: []string{"mysql-replication"},
			EvidencePresent:  []string{"mysql-replication"},
			CostUSD:          -1,
		},
	}

	m := ComputeP1Metrics(records)
	if m.Runs != 8 {
		t.Fatalf("runs = %d, want 8 (failed and malformed records are retained in the denominator)", m.Runs)
	}
	if m.InvalidRecords != 3 {
		t.Fatalf("invalid records = %d, want 3 (duplicate run, empty run, negative cost)", m.InvalidRecords)
	}
	if m.FailedRunsKept != 3 {
		t.Fatalf("failed runs kept = %d, want 3", m.FailedRunsKept)
	}
	if m.DiagnosisDurationSamples != 2 || m.MeanDiagnosisSeconds != 20 || m.MedianDiagnosisSeconds != 20 {
		t.Fatalf("diagnosis duration = samples %d mean %v median %v", m.DiagnosisDurationSamples, m.MeanDiagnosisSeconds, m.MedianDiagnosisSeconds)
	}
	if m.Offered != 5 || m.Adopted != 3 || m.Edited != 1 || m.Rejected != 1 {
		t.Fatalf("offered/adopted/edited/rejected = %d/%d/%d/%d", m.Offered, m.Adopted, m.Edited, m.Rejected)
	}
	if !approx(m.AdoptionRate, 0.8) || !approx(m.EditRate, 0.2) || !approx(m.RejectRate, 0.2) {
		t.Fatalf("adoption/edit/reject = %v/%v/%v", m.AdoptionRate, m.EditRate, m.RejectRate)
	}
	if m.ChangeSubmitted != 3 || m.Executed != 3 {
		t.Fatalf("submitted/executed = %d/%d", m.ChangeSubmitted, m.Executed)
	}
	if !approx(m.FirstFixRate, 1.0/3.0) {
		t.Fatalf("first fix rate = %v, want 1/3", m.FirstFixRate)
	}
	if m.RollbackTriggered != 1 || m.RollbackSucceeded != 1 ||
		!approx(m.RollbackRate, 1.0/3.0) || !approx(m.RollbackSuccessRate, 1) {
		t.Fatalf("rollback metrics = %+v", m)
	}
	if m.EvidenceRecords != 5 || m.EvidenceCompleteRuns != 4 ||
		!approx(m.EvidenceCoverageRate, 7.0/8.0) || !approx(m.EvidenceCompleteRate, 4.0/5.0) {
		t.Fatalf("evidence metrics = records %d complete %d coverage %v complete-rate %v",
			m.EvidenceRecords, m.EvidenceCompleteRuns, m.EvidenceCoverageRate, m.EvidenceCompleteRate)
	}
	if m.AuditVerified != 2 || !approx(m.AuditExportPassRate, 2.0/3.0) {
		t.Fatalf("audit metrics = %d/%v", m.AuditVerified, m.AuditExportPassRate)
	}
	if !approx(m.TotalCostUSD, 4.5) || !approx(m.CostPerChangeUSD, 1.5) {
		t.Fatalf("cost metrics = total %v per change %v", m.TotalCostUSD, m.CostPerChangeUSD)
	}
}

func TestComputeP1MetricsCountsInvalidRecordOnce(t *testing.T) {
	m := ComputeP1Metrics([]P1EvalRecord{{
		RunID:              "bad-run",
		DiagnosisStartedAt: p1Time(10), DiagnosisFinishedAt: p1Time(0),
		Disposition: "unknown-disposition",
		CostUSD:     -1,
	}})
	if m.InvalidRecords != 1 {
		t.Fatalf("invalid records = %d, want 1 record even with multiple bad fields", m.InvalidRecords)
	}
}

func TestComputeP1MetricsAuditPassRateStaysWithinExecutedDenominator(t *testing.T) {
	m := ComputeP1Metrics([]P1EvalRecord{
		{RunID: "executed-verified", Disposition: P1DispositionAdopted,
			ChangeSubmitted: true, Executed: true, AuditVerified: true},
		// Refused before apply: its failed-run Resolution can still have a
		// verified audit chain, but it is not an executed change.
		{RunID: "refused-but-audited", Disposition: P1DispositionAdopted,
			ChangeSubmitted: true, Executed: false, AuditVerified: true},
		{RunID: "executed-unverified", Disposition: P1DispositionAdopted,
			ChangeSubmitted: true, Executed: true, AuditVerified: false},
	})
	if m.Executed != 2 || m.AuditVerified != 1 {
		t.Fatalf("audit counts = %d verified over %d executed, want 1/2", m.AuditVerified, m.Executed)
	}
	if !approx(m.AuditExportPassRate, 0.5) {
		t.Fatalf("audit export pass rate = %v, want 0.5", m.AuditExportPassRate)
	}
}

func TestComputeP1MetricsZeroDenominatorsAreZero(t *testing.T) {
	m := ComputeP1Metrics(nil)
	if m.Runs != 0 || m.AdoptionRate != 0 || m.FirstFixRate != 0 ||
		m.RollbackRate != 0 || m.RollbackSuccessRate != 0 ||
		m.EvidenceCoverageRate != 0 || m.EvidenceCompleteRate != 0 ||
		m.AuditExportPassRate != 0 || m.CostPerChangeUSD != 0 {
		t.Fatalf("empty input must produce zeroed rates, got %+v", m)
	}

	m = ComputeP1Metrics([]P1EvalRecord{{
		RunID: "run-only", Disposition: P1DispositionNotOffered,
	}})
	if m.Offered != 0 || m.Executed != 0 || m.EvidenceRecords != 0 {
		t.Fatalf("not-offered run must not enter adoption/execution/evidence denominators: %+v", m)
	}
}
