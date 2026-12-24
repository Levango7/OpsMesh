package controlplane

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/storekit"
)

// assessmentErrorEnvelope 与 resolution 的错误响应同形，便于前端统一处理。
func writeAssessmentError(w http.ResponseWriter, status int, code, field, message string) {
	paginate.WriteJSON(w, status, proto.ResolutionErrorEnvelope{
		SchemaVersion: proto.RecommendationAssessmentSchemaVersionV1,
		Error:         &proto.ResolutionError{Code: code, Field: field, Message: message},
	})
}

// resolveAssessmentAlert 校验告警存在且归属当前租户，返回归一化租户 ID。
func (s *Server) resolveAssessmentAlert(w http.ResponseWriter, r *http.Request, id, tenant string) bool {
	if tenant == "" {
		tenant = store.DefaultTenantID
	}
	alert := s.store.Alert(r.Context(), id)
	if alert == nil {
		writeAssessmentError(w, http.StatusNotFound, "not_found", "alert_id", "alert not found")
		return false
	}
	alertTenant := alert.TenantID
	if alertTenant == "" {
		alertTenant = store.DefaultTenantID
	}
	if tenant != alertTenant {
		writeAssessmentError(w, http.StatusForbidden, "tenant_mismatch", "tenant_id", "alert not found or tenant mismatch")
		return false
	}
	return true
}

// handleCreateRecommendationAssessment 处理 POST /api/v1/alerts/{id}/recommendation-assessments。
// 人工评估只允许持 recommendation:assess（仅 admin）的人类 principal 提交；
// assessed_by 恒取自已认证身份，不接受请求体自报，模型/Provider 不可代替。
// 本端点不写 learning_eligible、不触碰知识库、不改变告警状态。
func (s *Server) handleCreateRecommendationAssessment(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	user, ok := s.requireProd(w, r, "recommendation:assess")
	if !ok {
		return
	}
	tenant := actx.TenantID
	if !s.resolveAssessmentAlert(w, r, id, tenant) {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || len(raw) == 0 {
		writeAssessmentError(w, http.StatusBadRequest, "invalid_request", "", "assessment body must be at most 1 MiB")
		return
	}
	var a proto.RecommendationAssessment
	if err := json.Unmarshal(raw, &a); err != nil {
		writeAssessmentError(w, http.StatusBadRequest, "invalid_request", "", "invalid assessment JSON")
		return
	}
	if a.SchemaVersion == "" {
		a.SchemaVersion = proto.RecommendationAssessmentSchemaVersionV1
	}
	if a.AlertID == "" {
		a.AlertID = id
	}
	if a.AlertID != id {
		writeAssessmentError(w, http.StatusBadRequest, "invalid_request", "alert_id", "alert_id does not match path")
		return
	}
	if a.TenantID != "" && a.TenantID != tenant {
		writeAssessmentError(w, http.StatusForbidden, "tenant_mismatch", "tenant_id", "tenant_id does not match authenticated identity")
		return
	}
	a.TenantID = tenant
	if a.IdempotencyKey == "" {
		a.IdempotencyKey = "idem-" + storekit.RandHex(16)
	}
	if a.AssessmentID == "" {
		// 未指定 assessment_id 时由 idempotency_key 确定性派生，保证合法重放命中同一条记录。
		sum := sha256.Sum256([]byte(tenant + "\x1f" + a.IdempotencyKey))
		a.AssessmentID = "assessment-" + hex.EncodeToString(sum[:16])
	}
	if err := a.ValidateForWrite(); err != nil {
		writeAssessmentError(w, http.StatusUnprocessableEntity, "validation_failed", "", err.Error())
		return
	}
	// assessed_by 由认证身份决定，禁止请求体伪造模型或他人身份。
	assessedBy := actx.UserID
	if assessedBy == "" && user != nil {
		assessedBy = user.ID
	}
	if assessedBy == "" {
		writeAssessmentError(w, http.StatusForbidden, "forbidden", "", "assessment requires a human principal")
		return
	}
	a.AssessedBy = assessedBy

	stored, duplicate, err := s.store.RecordAssessment(r.Context(), &a)
	if errors.Is(err, proto.ErrAssessmentConflict) {
		writeAssessmentError(w, http.StatusConflict, "idempotency_conflict", "", "assessment conflicts with an existing record")
		return
	}
	if err != nil {
		writeAssessmentError(w, http.StatusServiceUnavailable, "dependency_unavailable", "", "assessment store unavailable")
		return
	}
	if !duplicate {
		s.audit(r.Context(), &proto.AuditEvent{
			TenantID: tenant, UserID: assessedBy, Action: "record_recommendation_assessment",
			Target: id, Detail: sanitizeAuditDetail("assessment " + a.Disposition + " proposal=" + a.ProposalID),
		})
	}
	paginate.WriteJSON(w, http.StatusOK, stored)
}

// handleGetRecommendationAssessments 处理 GET /api/v1/alerts/{id}/recommendation-assessments。
// 只读评估列表，与「处理结果」（Resolution）抽屉物理分区。
func (s *Server) handleGetRecommendationAssessments(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:read"); !ok {
		return
	}
	tenant := actx.TenantID
	if !s.resolveAssessmentAlert(w, r, id, tenant) {
		return
	}
	items, err := s.store.Assessments(r.Context(), id, tenant)
	if err != nil {
		writeAssessmentError(w, http.StatusServiceUnavailable, "dependency_unavailable", "", "assessment store unavailable")
		return
	}
	paginate.WriteJSON(w, http.StatusOK, items)
}
