package proto

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gowebpki/jcs"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	changeResolutionSchemaURL = "https://github.com/Levango7/Levee/contracts/ai-change/v1/change-resolution.schema.json"
	commonSchemaURL           = "https://github.com/Levango7/Levee/contracts/ai-change/v1/common.schema.json"
)

//go:embed contracts/ai-change/v1/change-resolution.schema.json
var changeResolutionSchemaJSON []byte

//go:embed contracts/ai-change/v1/common.schema.json
var commonSchemaJSON []byte

//go:embed contracts/ai-change/v1/error-response.schema.json
var errorResponseSchemaJSON []byte

var (
	resolutionSchemaOnce sync.Once
	resolutionSchema     *jsonschema.Schema
	resolutionSchemaErr  error
)

func compiledChangeResolutionSchema() (*jsonschema.Schema, error) {
	resolutionSchemaOnce.Do(func() {
		compiler := jsonschema.NewCompiler()
		compiler.AssertFormat()
		for url, raw := range map[string][]byte{
			changeResolutionSchemaURL: changeResolutionSchemaJSON,
			commonSchemaURL:           commonSchemaJSON,
		} {
			doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
			if err != nil {
				resolutionSchemaErr = err
				return
			}
			if err := compiler.AddResource(url, doc); err != nil {
				resolutionSchemaErr = err
				return
			}
		}
		resolutionSchema, resolutionSchemaErr = compiler.Compile(changeResolutionSchemaURL)
	})
	return resolutionSchema, resolutionSchemaErr
}

// consumeJSONValue rejects duplicate keys at every object level and consumes
// exactly one value. Accepting duplicates would make digest verification depend
// on which decoder happened to win.
func consumeJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("object key must be a string")
			}
			if _, exists := seen[key]; exists {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			seen[key] = struct{}{}
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	case '[':
		for decoder.More() {
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

func validateJSONShape(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := consumeJSONValue(decoder); err != nil {
		return err
	}
	return ensureJSONEOF(decoder)
}

func decodeStrict(raw []byte, target interface{}) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	return ensureJSONEOF(decoder)
}

// ParseChangeResolution validates the closed v1 schema, semantic invariants and
// content digest. It never upgrades a claimed result or repairs a bad digest.
func ParseChangeResolution(raw []byte) (*AlertResolution, error) {
	if err := validateJSONShape(raw); err != nil {
		return nil, &ResolutionError{Code: "invalid_request", Message: "resolution must be one JSON object with unique keys"}
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, &ResolutionError{Code: "invalid_request", Message: "invalid resolution JSON"}
	}
	schema, err := compiledChangeResolutionSchema()
	if err != nil {
		return nil, fmt.Errorf("compile embedded resolution schema: %w", err)
	}
	if err := schema.Validate(instance); err != nil {
		return nil, &ResolutionError{Code: "invalid_request", Message: "resolution does not match ai-change/v1 schema"}
	}
	var resolution AlertResolution
	if err := decodeStrict(raw, &resolution); err != nil {
		return nil, &ResolutionError{Code: "invalid_request", Message: "resolution contains invalid or unknown fields"}
	}
	if err := resolution.validateSemantic(); err != nil {
		return nil, err
	}
	digest, err := ResolutionContentDigest(raw)
	if err != nil {
		return nil, &ResolutionError{Code: "invalid_request", Message: "cannot canonicalize resolution"}
	}
	if resolution.ContentDigest.Alg != "sha256" || resolution.ContentDigest.Value != digest {
		return nil, &ResolutionError{Code: "digest_mismatch", Field: "content_digest", Message: "resolution content digest mismatch"}
	}
	return &resolution, nil
}

// legacyAlertResolution is accepted only at the compatibility boundary. It is
// never used as the persistence model and cannot produce learning evidence.
type legacyAlertResolution struct {
	TenantID      string             `json:"tenant_id,omitempty"`
	AlertID       string             `json:"alert_id"`
	ChangeID      string             `json:"change_id,omitempty"`
	ProposalID    string             `json:"proposal_id,omitempty"`
	Success       bool               `json:"success"`
	Outcome       string             `json:"outcome,omitempty"`
	Verification  string             `json:"verification,omitempty"`
	Summary       string             `json:"summary"`
	WorkflowID    string             `json:"workflow_id,omitempty"`
	Duration      time.Duration      `json:"duration"`
	StepsTotal    int                `json:"steps_total"`
	StepsFailed   int                `json:"steps_failed"`
	RollbackUsed  bool               `json:"rollback_used"`
	EvidenceRefs  []string           `json:"evidence_refs,omitempty"`
	AuditHash     string             `json:"audit_hash,omitempty"`
	MetricsBefore map[string]float64 `json:"metrics_before,omitempty"`
	MetricsAfter  map[string]float64 `json:"metrics_after,omitempty"`
	Timestamp     time.Time          `json:"timestamp"`
	Error         string             `json:"error,omitempty"`
}

// ParseLegacyAlertResolution maps the pre-v1 LEVEE client conservatively. A
// self-reported success becomes partially_completed + unknown verification;
// audit verification and learning eligibility always remain false.
func ParseLegacyAlertResolution(raw []byte, tenantID, pathAlertID string) (*AlertResolution, error) {
	if err := validateJSONShape(raw); err != nil {
		return nil, &ResolutionError{Code: "invalid_request", Message: "legacy resolution must be one JSON object with unique keys"}
	}
	var legacy legacyAlertResolution
	if err := decodeStrict(raw, &legacy); err != nil {
		return nil, &ResolutionError{Code: "invalid_request", Message: "legacy resolution contains invalid or unknown fields"}
	}
	legacy.AlertID = strings.TrimSpace(legacy.AlertID)
	if legacy.AlertID == "" {
		legacy.AlertID = pathAlertID
	}
	if legacy.AlertID != pathAlertID {
		return nil, &ResolutionError{Code: "invalid_request", Field: "alert_id", Message: "alert_id does not match path"}
	}
	if legacy.TenantID != "" && legacy.TenantID != tenantID {
		return nil, &ResolutionError{Code: "tenant_mismatch", Field: "tenant_id", Message: "tenant_id does not match authenticated identity"}
	}
	changeID := strings.TrimSpace(legacy.ChangeID)
	workflowID := strings.TrimSpace(legacy.WorkflowID)
	if changeID != "" && workflowID != "" && changeID != workflowID {
		return nil, &ResolutionError{Code: "validation_failed", Field: "change_id", Message: "change_id and workflow_id disagree"}
	}
	if changeID == "" {
		changeID = workflowID
	}
	if changeID == "" || strings.TrimSpace(legacy.Summary) == "" || legacy.Timestamp.IsZero() {
		return nil, &ResolutionError{Code: "invalid_request", Message: "legacy change_id/workflow_id, summary and timestamp are required"}
	}
	if legacy.Duration < 0 || legacy.StepsTotal < 0 || legacy.StepsFailed < 0 || legacy.StepsFailed > legacy.StepsTotal {
		return nil, &ResolutionError{Code: "validation_failed", Field: "execution", Message: "invalid legacy duration or step counts"}
	}
	sequence := legacy.Timestamp.UnixNano()
	if sequence < 1 || legacy.Timestamp.Year() > 2261 {
		return nil, &ResolutionError{Code: "validation_failed", Field: "timestamp", Message: "legacy timestamp cannot provide a valid sequence"}
	}
	canonicalLegacy, err := jcs.Transform(raw)
	if err != nil {
		return nil, &ResolutionError{Code: "invalid_request", Message: "cannot canonicalize legacy resolution"}
	}
	receiptHash := sha256.Sum256(canonicalLegacy)
	receiptHashHex := hex.EncodeToString(receiptHash[:])
	resolutionID := "legacy-" + receiptHashHex[:48]
	proposalID := strings.TrimSpace(legacy.ProposalID)
	if proposalID == "" {
		proposalID = "legacy-proposal-" + receiptHashHex[:24]
	}
	finalState := ResolutionFinalFailed
	switch legacy.Outcome {
	case "", "failed":
		if legacy.Outcome == "" && legacy.Success && !legacy.RollbackUsed {
			finalState = ResolutionFinalPartiallyCompleted
		}
	case "success":
		if !legacy.RollbackUsed {
			finalState = ResolutionFinalPartiallyCompleted
		}
	case "partial":
		finalState = ResolutionFinalPartiallyCompleted
	case "rolled_back":
		finalState = ResolutionFinalRolledBack
	default:
		return nil, &ResolutionError{Code: "validation_failed", Field: "outcome", Message: "unknown legacy outcome"}
	}
	alertResult := AlertNotResolved
	if finalState == ResolutionFinalPartiallyCompleted || finalState == ResolutionFinalRolledBack {
		alertResult = AlertResolutionUnknown
	}
	verification := ResolutionVerificationUnknown
	switch legacy.Verification {
	case "", "unknown", "passed":
	case "failed":
		verification = ResolutionVerificationFailed
	case "not_run":
		verification = ResolutionVerificationNotRun
	default:
		return nil, &ResolutionError{Code: "validation_failed", Field: "verification", Message: "unknown legacy verification"}
	}
	rollbackStatus := RollbackNotNeeded
	if legacy.RollbackUsed || finalState == ResolutionFinalRolledBack {
		rollbackStatus = RollbackPartial
	}
	evidenceRefs := make([]ResolutionEvidenceRef, 0, len(legacy.EvidenceRefs))
	for i, ref := range legacy.EvidenceRefs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return nil, &ResolutionError{Code: "validation_failed", Field: "evidence_refs", Message: "legacy evidence reference is empty"}
		}
		refHash := sha256.Sum256([]byte(ref))
		evidenceRefs = append(evidenceRefs, ResolutionEvidenceRef{
			EvidenceID:   fmt.Sprintf("legacy-evidence-%d-%s", i, hex.EncodeToString(refHash[:])[:16]),
			SourceSystem: "levee", Kind: "other", Resource: ref,
			ObservedAt: legacy.Timestamp, ExpiresAt: legacy.Timestamp.Add(24 * time.Hour),
			Digest: ResolutionDigest{Alg: "sha256", Value: hex.EncodeToString(refHash[:])},
			Trust:  "external_document", Classification: "internal",
		})
	}
	if len(evidenceRefs) == 0 {
		evidenceRefs = append(evidenceRefs, ResolutionEvidenceRef{
			EvidenceID: "legacy-receipt-" + receiptHashHex[:24], SourceSystem: "levee", Kind: "change_history",
			Resource: "legacy://resolution/" + resolutionID, ObservedAt: legacy.Timestamp,
			ExpiresAt: legacy.Timestamp.Add(24 * time.Hour),
			Digest:    ResolutionDigest{Alg: "sha256", Value: receiptHashHex},
			Trust:     "external_document", Classification: "internal",
		})
	}
	auditHash := strings.ToLower(strings.TrimSpace(legacy.AuditHash))
	if len(auditHash) != 64 {
		auditHash = receiptHashHex
	} else if _, err := hex.DecodeString(auditHash); err != nil {
		return nil, &ResolutionError{Code: "validation_failed", Field: "audit_hash", Message: "legacy audit_hash is not SHA-256"}
	}
	stepsSucceeded := 0
	if legacy.Success {
		stepsSucceeded = legacy.StepsTotal - legacy.StepsFailed
	}
	resolution := &AlertResolution{
		SchemaVersion: AIChangeSchemaVersionV1, ResolutionID: resolutionID, TenantID: tenantID,
		ChangeID: changeID, ProposalID: proposalID, AlertID: pathAlertID, SourceSystem: "levee",
		Sequence: sequence, FinalState: finalState, AlertResolution: alertResult,
		Execution: ResolutionExecution{StepsTotal: legacy.StepsTotal, StepsSucceeded: stepsSucceeded,
			StepsFailed: legacy.StepsFailed, DurationSeconds: legacy.Duration.Seconds()},
		Verification: ResolutionVerification{Status: verification, Checks: []ResolutionCheck{}},
		Rollback:     ResolutionRollback{Status: rollbackStatus, Summary: "Legacy rollback signal is not a verified rollback result."},
		EvidenceRefs: evidenceRefs,
		Audit:        ResolutionAudit{ChainID: "legacy-unverified", RecordHash: auditHash, Verified: false},
		Summary:      legacy.Summary, StartedAt: legacy.Timestamp.Add(-legacy.Duration), CompletedAt: legacy.Timestamp,
		LearningEligible: false, IdempotencyKey: "legacy-" + receiptHashHex,
	}
	if legacy.Error != "" {
		resolution.Error = &ResolutionError{Code: "legacy_error", Message: legacy.Error, Retryable: false}
	}
	if err := resolution.RefreshContentDigest(); err != nil {
		return nil, err
	}
	if err := resolution.ValidateForWrite(); err != nil {
		return nil, err
	}
	return resolution, nil
}

// DecodeErrorEnvelope validates locally generated errors against the same v1
// schema in tests; production responses are constructed without reflection.
func validateErrorEnvelope(raw []byte) error {
	if err := validateJSONShape(raw); err != nil {
		return err
	}
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	for url, data := range map[string][]byte{commonSchemaURL: commonSchemaJSON, commonSchemaURL[:len(commonSchemaURL)-len("common.schema.json")] + "error-response.schema.json": errorResponseSchemaJSON} {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			return err
		}
		if err := compiler.AddResource(url, doc); err != nil {
			return err
		}
	}
	schema, err := compiler.Compile(commonSchemaURL[:len(commonSchemaURL)-len("common.schema.json")] + "error-response.schema.json")
	if err != nil {
		return err
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	return schema.Validate(instance)
}
