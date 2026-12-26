package controlplane

import (
	"context"
	"encoding/json"
	"math"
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

	// GET 返回评估列表 + ComputeP1Metrics 派生的只读评价统计。
	getRec := assessmentCall(t, s, admin, http.MethodGet, path, "", g1Tenant)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status=%d want 200 body=%s", getRec.Code, getRec.Body.String())
	}
	var resp RecommendationAssessmentsResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Assessments) != 1 || resp.Assessments[0].AssessmentID != stored.AssessmentID {
		t.Fatalf("GET assessments=%+v want 1 record", resp.Assessments)
	}
	if resp.Metrics.Runs != 1 || resp.Metrics.Offered != 1 || resp.Metrics.Rejected != 1 {
		t.Fatalf("GET metrics=%+v want runs=1 offered=1 rejected=1", resp.Metrics)
	}
	if resp.Metrics.Executed != 0 || resp.Metrics.AlertResolved != 0 {
		t.Fatalf("评估统计不得推断变更结果：%+v", resp.Metrics)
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

// TestRecommendationAssessmentMetricsAggregate 验证写入的评估数据被真实消费：
// 三条评估经 ComputeP1Metrics 派生出采纳/修改/拒绝比率，且不推断变更结果、
// 不写 learning_eligible（Q2 裁决边界）。
func TestRecommendationAssessmentMetricsAggregate(t *testing.T) {
	s := assessmentTestServer(t)
	admin := g1Token(t, s, "g1-e2e-admin")
	path := "/api/v1/alerts/a1/recommendation-assessments"
	bodies := []string{
		`{"disposition":"adopted","proposal_id":"p1","idempotency_key":"idem-adopted"}`,
		`{"disposition":"edited","proposal_id":"p2","reason":"narrow scope","idempotency_key":"idem-edited"}`,
		`{"disposition":"rejected","proposal_id":"p3","reason":"unsafe","idempotency_key":"idem-rejected"}`,
	}
	for _, body := range bodies {
		if rec := assessmentCall(t, s, admin, http.MethodPost, path, body, g1Tenant); rec.Code != http.StatusOK {
			t.Fatalf("POST %s status=%d want 200 body=%s", body, rec.Code, rec.Body.String())
		}
	}
	rec := assessmentCall(t, s, admin, http.MethodGet, path, "", g1Tenant)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
	var resp RecommendationAssessmentsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Assessments) != 3 {
		t.Fatalf("GET assessments=%d want 3", len(resp.Assessments))
	}
	m := resp.Metrics
	if m.Runs != 3 || m.Offered != 3 || m.Adopted != 1 || m.Edited != 1 || m.Rejected != 1 {
		t.Fatalf("metrics counts=%+v want runs/offered=3 adopted/edited/rejected=1", m)
	}
	// 沿用 ComputeP1Metrics 既有口径：采纳率分母 = adopted + edited，
	// 编辑率/拒绝率分母 = offered（不另立公式）。
	if math.Abs(m.AdoptionRate-2.0/3.0) > 1e-9 || math.Abs(m.EditRate-1.0/3.0) > 1e-9 || math.Abs(m.RejectRate-1.0/3.0) > 1e-9 {
		t.Fatalf("metrics rates=%+v want adoption=2/3 edit=1/3 reject=1/3", m)
	}
	if m.Executed != 0 || m.AlertResolved != 0 || m.AuditVerified != 0 {
		t.Fatalf("评估统计不得推断变更结果：%+v", m)
	}
	if strings.Contains(rec.Body.String(), "learning_eligible") {
		t.Fatal("assessment GET response must not contain learning_eligible")
	}
}
