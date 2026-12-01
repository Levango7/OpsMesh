package proto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func readContractFixture(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func officialResolutionJSON(t *testing.T) []byte {
	t.Helper()
	return readContractFixture(t, "contracts/ai-change/v1/examples/change-resolution.json")
}

func officialResolution(t *testing.T) *AlertResolution {
	t.Helper()
	r, err := ParseChangeResolution(officialResolutionJSON(t))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestOfficialResolutionFixtureSchemaDigestAndLearning(t *testing.T) {
	r := officialResolution(t)
	if r.SchemaVersion != AIChangeSchemaVersionV1 || !r.LearningEligible || !r.Audit.Verified {
		t.Fatalf("official fixture was not preserved: %+v", r)
	}
	if r.ContentDigest.Value != "3ff1e8e1a83a66a79baeef49c5161e8015b34c9ee67f83a08c42dbcc619f24bf" {
		t.Fatalf("unexpected official digest: %s", r.ContentDigest.Value)
	}
	if len(r.EvidenceRefs) != 1 || len(r.Verification.Checks) != 1 || r.Execution.StepsSucceeded != 1 {
		t.Fatalf("nested v1 payload was lost: %+v", r)
	}
}

func TestVendoredResolutionSchemasMatchUpstreamPin(t *testing.T) {
	pins := map[string]struct {
		raw []byte
		sha string
	}{
		"change-resolution": {changeResolutionSchemaJSON, "d86e17232ecae8591a8cbd15b66f28cfc93bd8be33d8b2dcc67ae16993e289ea"},
		"common":            {commonSchemaJSON, "178481963dada26d7cb8ce9b4577277098fb460a0cc2cf665f85181e81274430"},
		"error":             {errorResponseSchemaJSON, "f50b3a37fb5e0cda5a4eff452a575bbbaa1c4961bada447425ea6be8ce304db7"},
		"example":           {officialResolutionJSON(t), "5d822382c12a81b9b791a6c91033efa09c019c4c6c0951c0ef86283d73d6d5de"},
	}
	for name, pin := range pins {
		sum := sha256.Sum256(pin.raw)
		if got := hex.EncodeToString(sum[:]); got != pin.sha {
			t.Errorf("%s schema drift: got %s want %s", name, got, pin.sha)
		}
	}
}

func TestResolutionDigestUsesJCSNumbersAndKeyOrder(t *testing.T) {
	raw := bytes.Replace(officialResolutionJSON(t), []byte(`"duration_seconds": 92`), []byte(`"duration_seconds": 92.0`), 1)
	if bytes.Equal(raw, officialResolutionJSON(t)) {
		t.Fatal("numeric mutation did not replace fixture bytes")
	}
	if _, err := ParseChangeResolution(raw); err != nil {
		t.Fatalf("JCS-equivalent number rejected: %v", err)
	}
	var object interface{}
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	reordered, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseChangeResolution(reordered); err != nil {
		t.Fatalf("JCS-equivalent key order rejected: %v", err)
	}
}

func TestResolutionRejectsAmbiguousOrUnknownJSON(t *testing.T) {
	tests := []struct {
		name string
		raw  func(*testing.T) []byte
	}{
		{"duplicate key", func(t *testing.T) []byte {
			return bytes.Replace(officialResolutionJSON(t), []byte(`"sequence": 1,`), []byte(`"sequence": 1, "sequence": 2,`), 1)
		}},
		{"multiple values", func(t *testing.T) []byte {
			return append(officialResolutionJSON(t), []byte(` {}`)...)
		}},
		{"nested unknown field", func(t *testing.T) []byte {
			return bytes.Replace(officialResolutionJSON(t), []byte(`"verification": {`), []byte(`"verification": {"unexpected": true,`), 1)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseChangeResolution(tc.raw(t))
			var contractErr *ResolutionError
			if !errors.As(err, &contractErr) || contractErr.Code != "invalid_request" {
				t.Fatalf("expected invalid_request, got %v", err)
			}
		})
	}
}

func TestResolutionRejectsDigestAndSemanticMutations(t *testing.T) {
	tests := []struct {
		name     string
		old      string
		new      string
		wantCode string
	}{
		{"digest drift", `"summary": "The approved`, `"summary": "Changed without a new digest`, "digest_mismatch"},
		{"learning invariant", `"learning_eligible": true`, `"learning_eligible": false`, "validation_failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := bytes.Replace(officialResolutionJSON(t), []byte(tc.old), []byte(tc.new), 1)
			_, err := ParseChangeResolution(raw)
			var contractErr *ResolutionError
			if !errors.As(err, &contractErr) || contractErr.Code != tc.wantCode {
				t.Fatalf("expected %s, got %v", tc.wantCode, err)
			}
		})
	}
}

func TestLegacyFixtureIsOnlyAnUnverifiedReceipt(t *testing.T) {
	raw := readContractFixture(t, "../../docs/contracts/alert-resolution-legacy.json")
	r, err := ParseLegacyAlertResolution(raw, "tenant-a", "alert-db-lag-1")
	if err != nil {
		t.Fatal(err)
	}
	if r.FinalState != ResolutionFinalPartiallyCompleted || r.AlertResolution != AlertResolutionUnknown ||
		r.Verification.Status != ResolutionVerificationUnknown || r.Audit.Verified || r.LearningEligible {
		t.Fatalf("legacy result was promoted: %+v", r)
	}
	if r.ResolutionID == "" || r.IdempotencyKey == "" || len(r.EvidenceRefs) == 0 || r.ContentDigest.Value == "" {
		t.Fatalf("legacy receipt is incomplete: %+v", r)
	}
	replayed, err := ParseLegacyAlertResolution(raw, "tenant-a", "alert-db-lag-1")
	if err != nil {
		t.Fatal(err)
	}
	if replayed.ResolutionID != r.ResolutionID || replayed.ContentDigest != r.ContentDigest || replayed.Sequence != r.Sequence {
		t.Fatal("identical legacy retry is not idempotent")
	}
}

func TestResolutionErrorEnvelopeMatchesV1Schema(t *testing.T) {
	raw, err := json.Marshal(ResolutionErrorEnvelope{SchemaVersion: AIChangeSchemaVersionV1,
		Error: &ResolutionError{Code: "digest_mismatch", Message: "mismatch", Field: "content_digest", Retryable: false}})
	if err != nil {
		t.Fatal(err)
	}
	if err := validateErrorEnvelope(raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "payload") {
		t.Fatal("error envelope unexpectedly contains a payload")
	}
}

func TestCloneAlertResolutionPreservesEmptyArrays(t *testing.T) {
	r := officialResolution(t)
	r.Verification.Checks = []ResolutionCheck{}
	r.Rollback.EvidenceRefs = []ResolutionEvidenceRef{}
	cp := CloneAlertResolution(r)
	if cp.Verification.Checks == nil || cp.Rollback.EvidenceRefs == nil {
		t.Fatalf("empty arrays became null: checks=%#v rollback_refs=%#v", cp.Verification.Checks, cp.Rollback.EvidenceRefs)
	}
	cp.Verification.Checks = append(cp.Verification.Checks, ResolutionCheck{Name: "new", Status: "passed"})
	if len(r.Verification.Checks) != 0 {
		t.Fatal("clone aliases the source checks slice")
	}
}
