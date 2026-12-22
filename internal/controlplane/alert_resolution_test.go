package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

func validHTTPResolution(sequence ...int64) *proto.AlertResolution {
	seq := int64(1)
	if len(sequence) > 0 {
		seq = sequence[0]
	}
	started := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	r := &proto.AlertResolution{
		SchemaVersion: proto.AIChangeSchemaVersionV1,
		ResolutionID:  fmt.Sprintf("resolution-%d", seq), TenantID: "t1", AlertID: "a1", ChangeID: "c1",
		ProposalID: "p1", SourceSystem: "levee", Sequence: seq,
		FinalState: proto.ResolutionFinalSucceeded, AlertResolution: proto.AlertResolved,
		Execution: proto.ResolutionExecution{StepsTotal: 1, StepsSucceeded: 1, TargetsTotal: 1, TargetsSucceeded: 1, DurationSeconds: 12},
		Verification: proto.ResolutionVerification{Status: proto.ResolutionVerificationPassed,
			Checks: []proto.ResolutionCheck{{Name: "lag", Status: "passed", Observed: "0", Expected: "<=10"}}},
		Rollback: proto.ResolutionRollback{Status: proto.RollbackNotNeeded},
		EvidenceRefs: []proto.ResolutionEvidenceRef{{EvidenceID: "ev-http", SourceSystem: "levee", Kind: "metric",
			Resource: "metric://change/c1/lag", ObservedAt: started.Add(time.Minute), ExpiresAt: started.Add(time.Hour),
			Digest: proto.ResolutionDigest{Alg: "sha256", Value: strings.Repeat("b", 64)}, Trust: "machine_observed", Classification: "internal"}},
		Audit:   proto.ResolutionAudit{ChainID: "chain-http", RecordHash: strings.Repeat("a", 64), Verified: true},
		Summary: "verified", StartedAt: started, CompletedAt: started.Add(time.Minute), LearningEligible: true,
		IdempotencyKey: fmt.Sprintf("resolution-%d", seq),
	}
	if err := r.RefreshContentDigest(); err != nil {
		panic(err)
	}
	return r
}

func refreshHTTPResolution(t *testing.T, r *proto.AlertResolution) {
	t.Helper()
	if err := r.RefreshContentDigest(); err != nil {
		t.Fatal(err)
	}
}

func postResolutionRaw(t *testing.T, s *Server, raw []byte, tenant, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/alerts/"+id+"/resolution", bytes.NewReader(raw))
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-Id", "u1")
	if !s.requireAuth && req.Header.Get("Authorization") == "" {
		key := createTestAPIKey(t, s, tenant, "levee-resolution-test", []string{"levee:resolution"}, true, time.Now().Add(time.Hour))
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	s.handleAlertRouting(rec, req)
	return rec
}

func postResolution(t *testing.T, s *Server, r *proto.AlertResolution, tenant, id string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return postResolutionRaw(t, s, raw, tenant, id)
}

func resolutionTestServer() *Server {
	s := newAPIKeyAuthTestServer()
	s.store.AddAlert(context.Background(), &proto.Alert{AlertID: "a1", TenantID: "t1", Status: proto.AlertStatusFiring})
	return s
}

func decodeResolutionReceipt(t *testing.T, rec *httptest.ResponseRecorder) *proto.ResolutionReceipt {
	t.Helper()
	var receipt proto.ResolutionReceipt
	if err := json.Unmarshal(rec.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	return &receipt
}

func getAlertResolution(t *testing.T, s *Server, key, tenant, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/alerts/"+id+"/resolution", nil)
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-Id", "u1")
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	s.handleAlertRouting(rec, req)
	return rec
}

func TestHandleAlertResolutionV1SuccessReplayAndAckIsolation(t *testing.T) {
	s := resolutionTestServer()
	rec := postResolution(t, s, validHTTPResolution(), "t1", "a1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	receipt := decodeResolutionReceipt(t, rec)
	if !receipt.Accepted || receipt.Stale || receipt.Duplicate || !receipt.Resolution.LearningEligible {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	got := s.store.Resolution(context.Background(), "a1", "c1", "t1")
	if got == nil || got.Audit.RecordHash != strings.Repeat("a", 64) || got.Verification.Checks[0].Observed != "0" {
		t.Fatalf("resolution not persisted completely: %+v", got)
	}
	if alert := s.store.Alert(context.Background(), "a1"); alert.Status != proto.AlertStatusFiring {
		t.Fatalf("resolution changed ack state: %+v", alert)
	}
	replay := postResolution(t, s, validHTTPResolution(), "t1", "a1")
	replayed := decodeResolutionReceipt(t, replay)
	if replay.Code != http.StatusOK || !replayed.Duplicate || !replayed.Accepted || replayed.Stale {
		t.Fatalf("unstable replay: code=%d receipt=%+v", replay.Code, replayed)
	}
}

// The LEVEE client is a service caller: it sends only an om_ key and
// X-Tenant-ID. Default deployments do not trust gateway headers, so requiring a
// JWT here (or requiring trust-gateway-headers) made every real Resolution
// report 401. The validated key is the verifiable credential and its tenant is
// the tenant context; the scope check still gates the endpoint.
func TestHandleAlertResolutionServiceKeyEstablishesTenantWithoutGatewayTrust(t *testing.T) {
	s := resolutionTestServer()
	s.cfg.TrustGatewayHeaders = false
	rec := postResolution(t, s, validHTTPResolution(), "t1", "a1")
	if rec.Code != http.StatusOK {
		t.Fatalf("service-key resolution status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.Resolution(context.Background(), "a1", "c1", "t1"); got == nil {
		t.Fatal("resolution not persisted under the key's tenant")
	}
}

func TestHandleAlertResolutionLegacySuccessDowngrades(t *testing.T) {
	s := resolutionTestServer()
	raw := []byte(`{"alert_id":"a1","success":true,"summary":"legacy unverified","workflow_id":"legacy-wf","duration":1000000000,"steps_total":2,"steps_failed":0,"rollback_used":false,"timestamp":"2026-11-30T09:00:00Z"}`)
	rec := postResolutionRaw(t, s, raw, "t1", "a1")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy status=%d body=%s", rec.Code, rec.Body.String())
	}
	receipt := decodeResolutionReceipt(t, rec)
	got := receipt.Resolution
	if receipt.Compatibility != "legacy_unverified" || got.FinalState != proto.ResolutionFinalPartiallyCompleted ||
		got.Verification.Status != proto.ResolutionVerificationUnknown || got.Audit.Verified || got.LearningEligible {
		t.Fatalf("legacy success was promoted: %+v", got)
	}
	if persisted := s.store.Resolution(context.Background(), "a1", "legacy-wf", "t1"); persisted == nil || persisted.ContentDigest.Value == "" {
		t.Fatal("legacy receipt was not persisted in v1 form")
	}
}

func TestHandleAlertResolutionRollbackAndFailedVerification(t *testing.T) {
	s := resolutionTestServer()
	rollback := validHTTPResolution()
	rollback.FinalState = proto.ResolutionFinalRolledBack
	rollback.AlertResolution = proto.AlertResolutionUnknown
	rollback.Verification = proto.ResolutionVerification{Status: proto.ResolutionVerificationUnknown, Checks: []proto.ResolutionCheck{}}
	rollback.Rollback.Status = proto.RollbackPartial
	rollback.LearningEligible = false
	refreshHTTPResolution(t, rollback)
	if rec := postResolution(t, s, rollback, "t1", "a1"); rec.Code != http.StatusOK {
		t.Fatalf("rollback status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.Resolution(context.Background(), "a1", "c1", "t1"); got.FinalState != proto.ResolutionFinalRolledBack || got.LearningEligible {
		t.Fatalf("rollback mapping: %+v", got)
	}
	failed := validHTTPResolution(2)
	failed.FinalState = proto.ResolutionFinalFailed
	failed.AlertResolution = proto.AlertNotResolved
	failed.Verification.Status = proto.ResolutionVerificationFailed
	failed.Verification.Checks[0].Status = proto.ResolutionVerificationFailed
	failed.LearningEligible = false
	refreshHTTPResolution(t, failed)
	if rec := postResolution(t, s, failed, "t1", "a1"); rec.Code != http.StatusOK {
		t.Fatalf("failed verification status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.Resolution(context.Background(), "a1", "c1", "t1"); got.Sequence != 2 || got.LearningEligible {
		t.Fatalf("verification failure promoted: %+v", got)
	}
}

func TestHandleAlertResolutionStaleDoesNotOverwrite(t *testing.T) {
	s := resolutionTestServer()
	if rec := postResolution(t, s, validHTTPResolution(2), "t1", "a1"); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	rec := postResolution(t, s, validHTTPResolution(1), "t1", "a1")
	receipt := decodeResolutionReceipt(t, rec)
	if rec.Code != http.StatusOK || receipt.Accepted || !receipt.Stale || receipt.Current.Sequence != 2 {
		t.Fatalf("stale response: code=%d receipt=%+v", rec.Code, receipt)
	}
	if got := s.store.Resolution(context.Background(), "a1", "c1", "t1"); got.Sequence != 2 {
		t.Fatalf("stale overwrote current: %+v", got)
	}
	replay := decodeResolutionReceipt(t, postResolution(t, s, validHTTPResolution(1), "t1", "a1"))
	if !replay.Duplicate || replay.Accepted || !replay.Stale || replay.Current.Sequence != 2 {
		t.Fatalf("stale replay changed verdict: %+v", replay)
	}
}

func TestHandleAlertResolutionIdempotencyConflicts(t *testing.T) {
	s := resolutionTestServer()
	if rec := postResolution(t, s, validHTTPResolution(), "t1", "a1"); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	sameID := validHTTPResolution()
	sameID.Summary = "different"
	refreshHTTPResolution(t, sameID)
	if rec := postResolution(t, s, sameID, "t1", "a1"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "idempotency_conflict") {
		t.Fatalf("same ID new content: status=%d body=%s", rec.Code, rec.Body.String())
	}
	sameKey := validHTTPResolution(2)
	sameKey.IdempotencyKey = "resolution-1"
	refreshHTTPResolution(t, sameKey)
	if rec := postResolution(t, s, sameKey, "t1", "a1"); rec.Code != http.StatusConflict {
		t.Fatalf("same key new ID: status=%d body=%s", rec.Code, rec.Body.String())
	}
	competing := validHTTPResolution()
	competing.ResolutionID = "competing"
	competing.IdempotencyKey = "competing"
	refreshHTTPResolution(t, competing)
	if rec := postResolution(t, s, competing, "t1", "a1"); rec.Code != http.StatusConflict {
		t.Fatalf("competing sequence: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleAlertResolutionValidationAndAuth(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*proto.AlertResolution)
		refresh bool
		want    int
	}{
		{"path mismatch", func(r *proto.AlertResolution) { r.AlertID = "other" }, true, http.StatusBadRequest},
		{"missing change", func(r *proto.AlertResolution) { r.ChangeID = "" }, true, http.StatusBadRequest},
		{"bad final state", func(r *proto.AlertResolution) { r.FinalState = "not-a-state" }, true, http.StatusBadRequest},
		{"bad verification", func(r *proto.AlertResolution) { r.Verification.Status = "not-a-verification" }, true, http.StatusBadRequest},
		{"bad steps", func(r *proto.AlertResolution) { r.Execution.StepsFailed = 3 }, true, http.StatusUnprocessableEntity},
		{"bad hash", func(r *proto.AlertResolution) { r.Audit.RecordHash = "bad" }, true, http.StatusBadRequest},
		{"learning invariant", func(r *proto.AlertResolution) { r.LearningEligible = false }, true, http.StatusUnprocessableEntity},
		{"passed without checks", func(r *proto.AlertResolution) {
			r.Verification.Checks = []proto.ResolutionCheck{}
			r.LearningEligible = false
		}, true, http.StatusUnprocessableEntity},
		{"digest drift", func(r *proto.AlertResolution) { r.Summary = "changed" }, false, http.StatusUnprocessableEntity},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := resolutionTestServer()
			r := validHTTPResolution()
			tc.mutate(r)
			if tc.refresh {
				refreshHTTPResolution(t, r)
			}
			if rec := postResolution(t, s, r, "t1", "a1"); rec.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	s := newAPIKeyAuthTestServer()
	if rec := postResolution(t, s, validHTTPResolution(), "t1", "a1"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing alert status=%d", rec.Code)
	}
	s = resolutionTestServer()
	if rec := postResolution(t, s, validHTTPResolution(), "t2", "a1"); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant status=%d", rec.Code)
	}
	if got := s.store.Resolution(context.Background(), "a1", "c1", "t2"); got != nil {
		t.Fatalf("cross-tenant write: %+v", got)
	}
	s = resolutionTestServer()
	s.requireAuth = true
	if rec := postResolution(t, s, validHTTPResolution(), "t1", "a1"); rec.Code != http.StatusForbidden {
		t.Fatalf("missing service credential status=%d", rec.Code)
	}
}

func TestAlertResolutionRejectsMalformedAndOversizedJSON(t *testing.T) {
	valid, err := json.Marshal(validHTTPResolution())
	if err != nil {
		t.Fatal(err)
	}
	trimmed := bytes.TrimSpace(valid)
	tests := []struct {
		name string
		raw  []byte
	}{
		{"unknown field", append(append([]byte{}, trimmed[:len(trimmed)-1]...), []byte(`,"unexpected":true}`)...)},
		{"multiple values", append(append([]byte{}, valid...), []byte(` {}`)...)},
		{"duplicate key", bytes.Replace(valid, []byte(`"sequence":1`), []byte(`"sequence":1,"sequence":2`), 1)},
		{"oversized", bytes.Repeat([]byte("x"), 1<<20+1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := resolutionTestServer()
			if rec := postResolutionRaw(t, s, tc.raw, "t1", "a1"); rec.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestHandleAlertResolutionRequiresScopedServiceCredential(t *testing.T) {
	raw, err := json.Marshal(validHTTPResolution())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("human bearer cannot forge LEVEE", func(t *testing.T) {
		s := resolutionTestServer()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/alerts/a1/resolution", bytes.NewReader(raw))
		req.Header.Set("X-Tenant-ID", "t1")
		req.Header.Set("Authorization", "Bearer a-human-jwt-not-an-api-key")
		rec := httptest.NewRecorder()
		s.handleAlertRouting(rec, req)
		if rec.Code != http.StatusForbidden || s.store.Resolution(context.Background(), "a1", "c1", "t1") != nil {
			t.Fatalf("human credential was accepted: status=%d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("alert write scope is insufficient", func(t *testing.T) {
		s := resolutionTestServer()
		key := createTestAPIKey(t, s, "t1", "alert-writer", []string{"alert:write"}, true, time.Now().Add(time.Hour))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/alerts/a1/resolution", bytes.NewReader(raw))
		req.Header.Set("X-Tenant-ID", "t1")
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		s.handleAlertRouting(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "insufficient scope") {
			t.Fatalf("alert:write bypassed service scope: status=%d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("expired service credential", func(t *testing.T) {
		s := resolutionTestServer()
		key := createTestAPIKey(t, s, "t1", "expired-levee", []string{"levee:resolution"}, true, time.Now().Add(-time.Hour))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/alerts/a1/resolution", bytes.NewReader(raw))
		req.Header.Set("X-Tenant-ID", "t1")
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		s.handleAlertRouting(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expired credential status=%d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestAlertResolutionMethodNotAllowed(t *testing.T) {
	req := httptest.NewRequest(http.MethodPut, "/api/v1/alerts/a1/resolution", nil)
	rec := httptest.NewRecorder()
	s := newExtraTestServer()
	s.handleAlertRouting(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("status=%d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestGetAlertResolutionReadsStoredReceipt(t *testing.T) {
	s := resolutionTestServer()
	if rec := postResolution(t, s, validHTTPResolution(), "t1", "a1"); rec.Code != http.StatusOK {
		t.Fatalf("seed resolution status=%d body=%s", rec.Code, rec.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/alerts/a1/resolution?change_id=c1", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	req.Header.Set("X-User-Id", "u1")
	rec := httptest.NewRecorder()
	s.handleAlertRouting(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("read resolution status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Pinned change_id keeps the raw resolution response used by the lab.
	var got proto.AlertResolution
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ChangeID != "c1" || got.ResolutionID != "resolution-1" || got.TenantID != "t1" {
		t.Fatalf("unexpected resolution: %+v", got)
	}
	// Without change_id the alert drawer gets the newest result across Changes.
	if rec := postResolution(t, s, validHTTPResolution(2), "t1", "a1"); rec.Code != http.StatusOK {
		t.Fatalf("seed newer resolution status=%d body=%s", rec.Code, rec.Body.String())
	}
	latestReq := httptest.NewRequest(http.MethodGet, "/api/v1/alerts/a1/resolution", nil)
	latestReq.Header.Set("X-Tenant-ID", "t1")
	latestReq.Header.Set("X-User-Id", "u1")
	latestRec := httptest.NewRecorder()
	s.handleAlertRouting(latestRec, latestReq)
	if latestRec.Code != http.StatusOK {
		t.Fatalf("latest resolution status=%d body=%s", latestRec.Code, latestRec.Body.String())
	}
	var latest alertResolutionView
	if err := json.Unmarshal(latestRec.Body.Bytes(), &latest); err != nil {
		t.Fatal(err)
	}
	if latest.Resolution == nil || latest.Resolution.Sequence != 2 || latest.Resolution.ResolutionID != "resolution-2" {
		t.Fatalf("unexpected latest resolution: %+v", latest)
	}
	// An alert without a receipt is a valid empty state, not a 404.
	s.store.AddAlert(context.Background(), &proto.Alert{AlertID: "a-empty", TenantID: "t1", Status: proto.AlertStatusFiring})
	emptyReq := httptest.NewRequest(http.MethodGet, "/api/v1/alerts/a-empty/resolution", nil)
	emptyReq.Header.Set("X-Tenant-ID", "t1")
	emptyReq.Header.Set("X-User-Id", "u1")
	emptyRec := httptest.NewRecorder()
	s.handleAlertRouting(emptyRec, emptyReq)
	var empty alertResolutionView
	if emptyRec.Code != http.StatusOK || json.Unmarshal(emptyRec.Body.Bytes(), &empty) != nil || empty.Resolution != nil {
		t.Fatalf("empty state status=%d body=%s", emptyRec.Code, emptyRec.Body.String())
	}
	// A different tenant must not read the receipt, even with the same IDs.
	other := httptest.NewRequest(http.MethodGet, "/api/v1/alerts/a1/resolution?change_id=c1", nil)
	other.Header.Set("X-Tenant-ID", "t2")
	other.Header.Set("X-User-Id", "u2")
	otherRec := httptest.NewRecorder()
	s.handleAlertRouting(otherRec, other)
	if otherRec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant read status=%d body=%s", otherRec.Code, otherRec.Body.String())
	}
}

// enqueueAlertDelivery seeds an outbox proposal for an alert so the read path
// can show pending delivery before a resolution arrives.
func enqueueAlertDelivery(t *testing.T, s *Server, tenant, alertID, key string) {
	t.Helper()
	payload := []byte(`{"schema_version":"ai-change/v1"}`)
	digest, err := proto.ComputeProposalDigest(payload)
	if err != nil {
		t.Fatal(err)
	}
	rec := &model.AIChangeOutboxRecord{
		TenantID: tenant, AlertID: alertID, Kind: model.AIChangeKindProposal,
		IdempotencyKey: key, Revision: 1, ContentDigest: digest, Payload: payload,
	}
	if _, _, err := s.store.EnqueueAIChange(context.Background(), rec); err != nil {
		t.Fatalf("enqueue delivery %s: %v", key, err)
	}
}

func TestHandleAlertResolutionDeliveryStates(t *testing.T) {
	s := resolutionTestServer()
	enqueueAlertDelivery(t, s, "t1", "a1", "delivery-pending")
	key := createTestAPIKey(t, s, "t1", "alert-read", []string{"alert:read"}, true, time.Now().Add(time.Hour))
	rec := getAlertResolution(t, s, key, "t1", "a1")
	if rec.Code != http.StatusOK {
		t.Fatalf("delivery status=%d body=%s", rec.Code, rec.Body.String())
	}
	var view alertResolutionView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode delivery view: %v body=%s", err, rec.Body.String())
	}
	if view.Resolution != nil || view.Delivery == nil || view.Delivery.State != model.AIChangeStatusPending || view.Delivery.Attempts != 0 {
		t.Fatalf("unexpected delivery view: %+v", view)
	}
	// Cross-tenant delivery reads stay isolated.
	otherKey := createTestAPIKey(t, s, "t2", "alert-read-t2", []string{"alert:read"}, true, time.Now().Add(time.Hour))
	cross := getAlertResolution(t, s, otherKey, "t2", "a1")
	if cross.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant delivery status=%d body=%s", cross.Code, cross.Body.String())
	}
	// No outbox record means no delivery projection.
	s.store.AddAlert(context.Background(), &proto.Alert{AlertID: "a-none", TenantID: "t1", Status: proto.AlertStatusFiring})
	none := getAlertResolution(t, s, key, "t1", "a-none")
	if none.Code != http.StatusOK {
		t.Fatalf("no delivery status=%d body=%s", none.Code, none.Body.String())
	}
	var noneView alertResolutionView
	if err := json.Unmarshal(none.Body.Bytes(), &noneView); err != nil || noneView.Delivery != nil {
		t.Fatalf("unexpected no-delivery view: %+v err=%v", noneView, err)
	}
}

func TestHandleAlertResolutionAllowsLegacyEmptyTenant(t *testing.T) {
	s := newAPIKeyAuthTestServer()
	s.store.AddAlert(context.Background(), &proto.Alert{AlertID: "a1", TenantID: "", Status: proto.AlertStatusFiring})
	r := validHTTPResolution()
	r.TenantID = store.DefaultTenantID
	refreshHTTPResolution(t, r)
	rec := postResolution(t, s, r, store.DefaultTenantID, "a1")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy empty tenant status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.store.Resolution(context.Background(), "a1", "c1", store.DefaultTenantID); got == nil {
		t.Fatal("default tenant resolution not found")
	}
}

func TestAckDoesNotCreateResolution(t *testing.T) {
	s := newExtraTestServer()
	s.store.AddAlert(context.Background(), &proto.Alert{AlertID: "a1", TenantID: "t1", Status: proto.AlertStatusFiring})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/alerts/a1/ack", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	s.handleAckAlert(rec, req, "a1")
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	if got := s.store.Resolution(context.Background(), "a1", "c1", "t1"); got != nil {
		t.Fatalf("ack created resolution: %+v", got)
	}
}
