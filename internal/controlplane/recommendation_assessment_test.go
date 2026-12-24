package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func assessmentTestServer(t *testing.T) *Server {
	t.Helper()
	s, _ := newG1E2EServer(t)
	s.store.AddAlert(context.Background(), &proto.Alert{AlertID: "a1", TenantID: g1Tenant, Status: proto.AlertStatusFiring})
	return s
}

func assessmentCall(t *testing.T, s *Server, token, method, path, body, tenant string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if tenant != "" {
		r.Header.Set("X-Tenant-ID", tenant)
	}
	rec := httptest.NewRecorder()
	s.handleAlertRouting(rec, r)
	return rec
}

func TestRecommendationAssessmentAdminOnlyAndSeparateFromResolution(t *testing.T) {
	s := assessmentTestServer(t)
	admin := g1Token(t, s, "g1-e2e-admin")
	operator := g1Token(t, s, "g1-e2e-operator")

	body := `{"disposition":"rejected","reason":"unsafe command","proposal_id":"p1","idempotency_key":"idem-1"}`
	path := "/api/v1/alerts/a1/recommendation-assessments"

	// operator 不持有 recommendation:assess（仅 admin），写评估 403。
	if rec := assessmentCall(t, s, operator, http.MethodPost, path, body, g1Tenant); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST status=%d want 403 body=%s", rec.Code, rec.Body.String())
	}
	// 匿名 401。
	if rec := assessmentCall(t, s, "", http.MethodPost, path, body, g1Tenant); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous POST status=%d want 401", rec.Code)
	}

	// admin 可写评估；assessed_by 恒取自认证身份，不接受请求体伪造。
	spoof := `{"disposition":"rejected","reason":"unsafe command","proposal_id":"p1","idempotency_key":"idem-1","assessed_by":"model-provider"}`
	rec := assessmentCall(t, s, admin, http.MethodPost, path, spoof, g1Tenant)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin POST status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
	var stored proto.RecommendationAssessment
	if err := json.Unmarshal(rec.Body.Bytes(), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.AssessedBy != "g1-e2e-admin" || stored.Disposition != proto.DispositionRejected {
		t.Fatalf("unexpected stored assessment: %+v", stored)
	}
	if strings.Contains(rec.Body.String(), "learning_eligible") {
		t.Fatal("assessment response must not contain learning_eligible")
	}
	// 评估不得改变告警状态。
	if alert := s.store.Alert(context.Background(), "a1"); alert == nil || alert.Status != proto.AlertStatusFiring {
		t.Fatalf("assessment mutated alert status: %+v", alert)
	}

	// 幂等重放。
	if rec := assessmentCall(t, s, admin, http.MethodPost, path, spoof, g1Tenant); rec.Code != http.StatusOK {
		t.Fatalf("replay status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}

	// GET 返回评估列表。
	getRec := assessmentCall(t, s, admin, http.MethodGet, path, "", g1Tenant)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status=%d want 200 body=%s", getRec.Code, getRec.Body.String())
	}
	var list []*proto.RecommendationAssessment
	if err := json.Unmarshal(getRec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].AssessmentID != stored.AssessmentID {
		t.Fatalf("GET assessments=%+v want 1 record", list)
	}

	// 不支持的方法 → 405 + Allow。
	if rec := assessmentCall(t, s, admin, http.MethodPut, path, "", g1Tenant); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT status=%d want 405", rec.Code)
	}

	// 租户隔离：另一租户不能读评估。
	if rec := assessmentCall(t, s, admin, http.MethodGet, path, "", "other-tenant"); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant GET status=%d want 403", rec.Code)
	}
}

func TestRecommendationAssessmentEditedRequiresReason(t *testing.T) {
	s := assessmentTestServer(t)
	admin := g1Token(t, s, "g1-e2e-admin")
	body := `{"disposition":"edited","proposal_id":"p1"}`
	rec := assessmentCall(t, s, admin, http.MethodPost, "/api/v1/alerts/a1/recommendation-assessments", body, g1Tenant)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("edited without reason status=%d want 422 body=%s", rec.Code, rec.Body.String())
	}
}
