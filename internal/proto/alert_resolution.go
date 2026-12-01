package proto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/gowebpki/jcs"
)

const (
	AIChangeSchemaVersionV1 = "ai-change/v1"

	ResolutionFinalSucceeded          = "succeeded"
	ResolutionFinalFailed             = "failed"
	ResolutionFinalPartiallyCompleted = "partially_completed"
	ResolutionFinalRolledBack         = "rolled_back"
	ResolutionFinalCancelled          = "cancelled"
	AlertResolved                     = "resolved"
	AlertMitigated                    = "mitigated"
	AlertNotResolved                  = "not_resolved"
	AlertResolutionUnknown            = "unknown"
	ResolutionVerificationPassed      = "passed"
	ResolutionVerificationFailed      = "failed"
	ResolutionVerificationNotRun      = "not_run"
	ResolutionVerificationUnknown     = "unknown"
	RollbackNotNeeded                 = "not_needed"
	RollbackSucceeded                 = "succeeded"
	RollbackFailed                    = "failed"
	RollbackPartial                   = "partial"
)

// ErrResolutionConflict marks an idempotency or sequence conflict. Stores wrap
// it so the HTTP layer can return 409 without exposing driver-specific errors.
var ErrResolutionConflict = errors.New("resolution idempotency or sequence conflict")

type ResolutionDigest struct {
	Alg   string `json:"alg"`
	Value string `json:"value"`
}

type ResolutionEvidenceRef struct {
	EvidenceID     string           `json:"evidence_id"`
	SourceSystem   string           `json:"source_system"`
	Kind           string           `json:"kind"`
	Resource       string           `json:"resource"`
	ObservedAt     time.Time        `json:"observed_at"`
	ExpiresAt      time.Time        `json:"expires_at"`
	Digest         ResolutionDigest `json:"digest"`
	Trust          string           `json:"trust"`
	Classification string           `json:"classification,omitempty"`
}

type ResolutionExecution struct {
	StepsTotal       int     `json:"steps_total"`
	StepsSucceeded   int     `json:"steps_succeeded"`
	StepsFailed      int     `json:"steps_failed"`
	TargetsTotal     int     `json:"targets_total"`
	TargetsSucceeded int     `json:"targets_succeeded"`
	TargetsFailed    int     `json:"targets_failed"`
	DurationSeconds  float64 `json:"duration_seconds"`
}

type ResolutionCheck struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Observed string `json:"observed,omitempty"`
	Expected string `json:"expected,omitempty"`
}

type ResolutionVerification struct {
	Status string            `json:"status"`
	Checks []ResolutionCheck `json:"checks"`
}

type ResolutionRollback struct {
	Status       string                  `json:"status"`
	Summary      string                  `json:"summary,omitempty"`
	EvidenceRefs []ResolutionEvidenceRef `json:"evidence_refs,omitempty"`
}

type ResolutionAudit struct {
	ChainID    string `json:"chain_id"`
	RecordHash string `json:"record_hash"`
	Verified   bool   `json:"verified"`
}

// ResolutionError is used both inside ChangeResolution and in the stable error
// envelope. Error text is bounded by the v1 schema and never includes payloads.
type ResolutionError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Field     string `json:"field,omitempty"`
	Retryable bool   `json:"retryable"`
}

func (e *ResolutionError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// AlertResolution mirrors the complete LEVEE ai-change/v1 ChangeResolution.
// Receipt timestamps are persistence metadata and deliberately stay off-wire.
type AlertResolution struct {
	SchemaVersion    string                  `json:"schema_version"`
	ResolutionID     string                  `json:"resolution_id"`
	TenantID         string                  `json:"tenant_id"`
	ChangeID         string                  `json:"change_id"`
	ProposalID       string                  `json:"proposal_id"`
	AlertID          string                  `json:"alert_id"`
	SourceSystem     string                  `json:"source_system"`
	Sequence         int64                   `json:"sequence"`
	FinalState       string                  `json:"final_state"`
	AlertResolution  string                  `json:"alert_resolution"`
	Execution        ResolutionExecution     `json:"execution"`
	Verification     ResolutionVerification  `json:"verification"`
	Rollback         ResolutionRollback      `json:"rollback"`
	EvidenceRefs     []ResolutionEvidenceRef `json:"evidence_refs"`
	Audit            ResolutionAudit         `json:"audit"`
	Summary          string                  `json:"summary"`
	Error            *ResolutionError        `json:"error,omitempty"`
	StartedAt        time.Time               `json:"started_at"`
	CompletedAt      time.Time               `json:"completed_at"`
	LearningEligible bool                    `json:"learning_eligible"`
	ContentDigest    ResolutionDigest        `json:"content_digest"`
	IdempotencyKey   string                  `json:"idempotency_key"`
	CreatedAt        time.Time               `json:"-"`
	UpdatedAt        time.Time               `json:"-"`
}

// ResolutionReceipt preserves the first acceptance decision across retries.
// Current is the highest sequence for the alert/change, not necessarily the
// replayed Resolution. Duplicate suppresses repeated audit and event emission.
type ResolutionReceipt struct {
	Resolution    *AlertResolution `json:"resolution"`
	Current       *AlertResolution `json:"current,omitempty"`
	Accepted      bool             `json:"accepted"`
	Stale         bool             `json:"stale"`
	Duplicate     bool             `json:"duplicate"`
	Compatibility string           `json:"compatibility,omitempty"`
}

type ResolutionErrorEnvelope struct {
	SchemaVersion string           `json:"schema_version"`
	RequestID     string           `json:"request_id,omitempty"`
	Error         *ResolutionError `json:"error"`
}

func CloneAlertResolution(r *AlertResolution) *AlertResolution {
	if r == nil {
		return nil
	}
	cp := *r
	if r.EvidenceRefs != nil {
		cp.EvidenceRefs = append([]ResolutionEvidenceRef{}, r.EvidenceRefs...)
	}
	if r.Verification.Checks != nil {
		cp.Verification.Checks = append([]ResolutionCheck{}, r.Verification.Checks...)
	}
	if r.Rollback.EvidenceRefs != nil {
		cp.Rollback.EvidenceRefs = append([]ResolutionEvidenceRef{}, r.Rollback.EvidenceRefs...)
	}
	if r.Error != nil {
		errCopy := *r.Error
		cp.Error = &errCopy
	}
	return &cp
}

func CloneResolutionReceipt(r *ResolutionReceipt) *ResolutionReceipt {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Resolution = CloneAlertResolution(r.Resolution)
	cp.Current = CloneAlertResolution(r.Current)
	return &cp
}

// CanonicalJSON serializes the complete v1 object using RFC 8785. Persistence
// stores these bytes rather than reducing the result to a success boolean.
func (r *AlertResolution) CanonicalJSON() ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("resolution is required")
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return jcs.Transform(raw)
}

// ResolutionContentDigest computes SHA-256(JCS(object without content_digest)).
// Decoding with UseNumber is required so 92 and 92.0 canonicalize identically.
func ResolutionContentDigest(raw []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value interface{}
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return "", err
	}
	object, ok := value.(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("resolution must be a JSON object")
	}
	delete(object, "content_digest")
	plain, err := json.Marshal(object)
	if err != nil {
		return "", err
	}
	canonical, err := jcs.Transform(plain)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func (r *AlertResolution) RefreshContentDigest() error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	digest, err := ResolutionContentDigest(raw)
	if err != nil {
		return err
	}
	r.ContentDigest = ResolutionDigest{Alg: "sha256", Value: digest}
	return nil
}

func (r *AlertResolution) expectedLearningEligible() bool {
	return r.FinalState == ResolutionFinalSucceeded &&
		r.AlertResolution == AlertResolved &&
		r.Verification.Status == ResolutionVerificationPassed &&
		len(r.Verification.Checks) > 0 &&
		r.Rollback.Status == RollbackNotNeeded &&
		r.Audit.Verified && len(r.EvidenceRefs) > 0
}

func (r *AlertResolution) validateSemantic() error {
	if r.Execution.StepsSucceeded+r.Execution.StepsFailed > r.Execution.StepsTotal ||
		r.Execution.TargetsSucceeded+r.Execution.TargetsFailed > r.Execution.TargetsTotal {
		return &ResolutionError{Code: "validation_failed", Field: "execution", Message: "execution counts exceed totals"}
	}
	if r.StartedAt.IsZero() || r.CompletedAt.IsZero() || r.CompletedAt.Before(r.StartedAt) {
		return &ResolutionError{Code: "validation_failed", Field: "completed_at", Message: "completion must not precede start"}
	}
	if r.Verification.Status == ResolutionVerificationPassed && len(r.Verification.Checks) == 0 {
		return &ResolutionError{Code: "validation_failed", Field: "verification.checks", Message: "passed verification requires checks"}
	}
	if r.FinalState == ResolutionFinalRolledBack && r.Rollback.Status != RollbackSucceeded && r.Rollback.Status != RollbackPartial {
		return &ResolutionError{Code: "validation_failed", Field: "rollback.status", Message: "rolled_back requires a succeeded or partial rollback"}
	}
	if r.LearningEligible != r.expectedLearningEligible() {
		return &ResolutionError{Code: "validation_failed", Field: "learning_eligible", Message: "learning_eligible does not match the v1 invariant"}
	}
	return nil
}

// ValidateForWrite protects direct store callers as well as the HTTP boundary.
func (r *AlertResolution) ValidateForWrite() error {
	raw, err := r.CanonicalJSON()
	if err != nil {
		return err
	}
	_, err = ParseChangeResolution(raw)
	return err
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple JSON values are not allowed")
		}
		return err
	}
	return nil
}
