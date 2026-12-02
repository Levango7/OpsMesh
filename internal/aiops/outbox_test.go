package aiops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

func validOutboxBody(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../proto/contracts/ai-change/v1/examples/change-proposal.json")
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]interface{}
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	value["source"].(map[string]interface{})["created_at"] = now.Add(-30 * time.Minute).Format(time.RFC3339)
	inference := value["inference"].(map[string]interface{})
	inference["generated_at"] = now.Add(-20 * time.Minute).Format(time.RFC3339)
	inference["model"].(map[string]interface{})["generated_at"] = now.Add(-20 * time.Minute).Format(time.RFC3339)
	for _, item := range value["evidence"].([]interface{}) {
		evidence := item.(map[string]interface{})
		evidence["observed_at"] = now.Add(-15 * time.Minute).Format(time.RFC3339)
		evidence["expires_at"] = now.Add(15 * time.Minute).Format(time.RFC3339)
	}
	value["expires_at"] = now.Add(time.Hour).Format(time.RFC3339)
	raw, err = json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func outboxRequest(t *testing.T, mux *http.ServeMux, method, path, tenantID string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("X-Tenant-ID", tenantID)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func newOutboxMux() (*http.ServeMux, *store.MemoryStore) {
	st := store.NewMemoryStore()
	eng := NewEngine(&config.Config{AIOpsEnabled: true, AIOpsModel: "test-model"}, st)
	mux := http.NewServeMux()
	NewHandler(eng).RegisterRoutes(mux)
	return mux, st
}

func TestOutboxEndpointEnqueueAndList(t *testing.T) {
	mux, st := newOutboxMux()
	body := validOutboxBody(t)
	first := outboxRequest(t, mux, http.MethodPost, "/api/v1/aiops/outbox", "tenant-acme", body)
	if first.Code != http.StatusCreated {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	var created struct {
		Duplicate bool `json:"duplicate"`
		Record    struct {
			Status        string `json:"status"`
			ContentDigest string `json:"content_digest"`
		} `json:"record"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Duplicate || created.Record.Status != model.AIChangeStatusPending || created.Record.ContentDigest == "" {
		t.Fatalf("unexpected first response: %+v", created)
	}

	replayed := outboxRequest(t, mux, http.MethodPost, "/api/v1/aiops/outbox", "tenant-acme", body)
	if replayed.Code != http.StatusOK {
		t.Fatalf("replay status=%d body=%s", replayed.Code, replayed.Body.String())
	}
	var replay struct {
		Duplicate bool `json:"duplicate"`
	}
	if err := json.Unmarshal(replayed.Body.Bytes(), &replay); err != nil || !replay.Duplicate {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}

	changed := validOutboxBody(t)
	var value map[string]interface{}
	if err := json.Unmarshal(changed, &value); err != nil {
		t.Fatal(err)
	}
	value["intent"].(map[string]interface{})["summary"] = "changed content"
	changed, _ = json.Marshal(value)
	conflict := outboxRequest(t, mux, http.MethodPost, "/api/v1/aiops/outbox", "tenant-acme", changed)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflict status=%d body=%s", conflict.Code, conflict.Body.String())
	}

	listed := outboxRequest(t, mux, http.MethodGet, "/api/v1/aiops/outbox", "tenant-acme", nil)
	if listed.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
	var list struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &list); err != nil || list.Count != 1 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	if strings.Contains(listed.Body.String(), `"payload"`) {
		t.Fatalf("list response returned proposal payloads: %s", listed.Body.String())
	}
	if strings.Contains(listed.Body.String(), "0001-01-01") {
		t.Fatalf("list response serialized zero timestamps: %s", listed.Body.String())
	}
	if listed.Body.Len() > 4096 {
		t.Fatalf("list response grew to %d bytes for one record", listed.Body.Len())
	}
	other := outboxRequest(t, mux, http.MethodGet, "/api/v1/aiops/outbox", "other-tenant", nil)
	if other.Code != http.StatusOK || !strings.Contains(other.Body.String(), `"count":0`) {
		t.Fatalf("cross-tenant list status=%d body=%s", other.Code, other.Body.String())
	}
	if tasks := st.AllTasks(""); len(tasks) != 0 {
		t.Fatalf("outbox created %d executable tasks", len(tasks))
	}
}

func TestOutboxEndpointAcceptsContractKeyWithLeadingPunctuation(t *testing.T) {
	body := validOutboxBody(t)
	var value map[string]interface{}
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatal(err)
	}
	value["idempotency_key"] = "-leading-punctuation"
	body, _ = json.Marshal(value)
	mux, _ := newOutboxMux()
	rec := outboxRequest(t, mux, http.MethodPost, "/api/v1/aiops/outbox", "tenant-acme", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("schema-valid key rejected status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestOutboxEndpointWiringAndTenantRequirement(t *testing.T) {
	unwired := http.NewServeMux()
	NewHandler(nil).RegisterRoutes(unwired)
	rec := outboxRequest(t, unwired, http.MethodPost, "/api/v1/aiops/outbox", "tenant-acme", validOutboxBody(t))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired outbox status=%d body=%s", rec.Code, rec.Body.String())
	}
	mux, _ := newOutboxMux()
	rec = outboxRequest(t, mux, http.MethodPost, "/api/v1/aiops/outbox", "", validOutboxBody(t))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing tenant status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestOutboxEndpointUsesReadAndWritePermissions(t *testing.T) {
	st := store.NewMemoryStore()
	eng := NewEngine(&config.Config{AIOpsEnabled: true, AIOpsModel: "test-model"}, st)
	h := NewHandler(eng)
	var perms []string
	h.SetAuthorize(func(w http.ResponseWriter, r *http.Request, perm string) (authctx.Context, bool) {
		perms = append(perms, perm)
		return authctx.Context{TenantID: "tenant-acme", UserID: "tester"}, true
	})
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	if rec := outboxRequest(t, mux, http.MethodPost, "/api/v1/aiops/outbox", "", validOutboxBody(t)); rec.Code != http.StatusCreated {
		t.Fatalf("authorized enqueue status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := outboxRequest(t, mux, http.MethodGet, "/api/v1/aiops/outbox", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("authorized list status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(perms) != 2 || perms[0] != "aiops:write" || perms[1] != "aiops:read" {
		t.Fatalf("permissions seen=%v", perms)
	}
}

func TestOutboxEndpointRejectsTenantMismatchExpiryAndAutoExecute(t *testing.T) {
	mismatchBody := validOutboxBody(t)
	var mismatch map[string]interface{}
	if err := json.Unmarshal(mismatchBody, &mismatch); err != nil {
		t.Fatal(err)
	}
	mismatch["idempotency_key"] = "mismatch-1"
	mismatchBody, _ = json.Marshal(mismatch)
	muxMismatch, st := newOutboxMux()
	rec := outboxRequest(t, muxMismatch, http.MethodPost, "/api/v1/aiops/outbox", "tenant-b", mismatchBody)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tenant mismatch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := st.AIChangeOutbox(context.Background(), "tenant-acme", model.AIChangeKindProposal, "mismatch-1"); !errors.Is(err, model.ErrAIChangeNotFound) {
		t.Fatalf("mismatched tenant record persisted: %v", err)
	}

	expiredBody := validOutboxBody(t)
	var expired map[string]interface{}
	if err := json.Unmarshal(expiredBody, &expired); err != nil {
		t.Fatal(err)
	}
	expired["expires_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	expiredBody, _ = json.Marshal(expired)
	muxExpired, _ := newOutboxMux()
	rec = outboxRequest(t, muxExpired, http.MethodPost, "/api/v1/aiops/outbox", "tenant-acme", expiredBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expired status=%d body=%s", rec.Code, rec.Body.String())
	}

	autoBody := validOutboxBody(t)
	var auto map[string]interface{}
	if err := json.Unmarshal(autoBody, &auto); err != nil {
		t.Fatal(err)
	}
	auto["autoExecute"] = true
	autoBody, _ = json.Marshal(auto)
	muxAuto, _ := newOutboxMux()
	rec = outboxRequest(t, muxAuto, http.MethodPost, "/api/v1/aiops/outbox", "tenant-acme", autoBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("autoExecute status=%d body=%s", rec.Code, rec.Body.String())
	}
}
