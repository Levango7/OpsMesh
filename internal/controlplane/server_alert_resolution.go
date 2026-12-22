package controlplane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/events"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// alertResolutionView is the read-only projection for the alert drawer when the
// caller does not pin change_id. It carries the newest resolution plus the
// delivery state of the newest outbox proposal, so the UI can distinguish
// "no result received yet" from "result pending delivery".
type alertResolutionView struct {
	AlertID    string                 `json:"alertID"`
	Resolution *proto.AlertResolution `json:"resolution"`
	Delivery   *alertDeliveryView     `json:"delivery,omitempty"`
	RecordedAt *time.Time             `json:"recordedAt,omitempty"`
}

type alertDeliveryView struct {
	State          string    `json:"state"`
	Attempts       int       `json:"attempts"`
	LastError      string    `json:"lastError,omitempty"`
	IdempotencyKey string    `json:"idempotencyKey,omitempty"`
	Revision       int64     `json:"revision,omitempty"`
	CreatedAt      time.Time `json:"createdAt,omitempty"`
}

func writeResolutionError(w http.ResponseWriter, status int, code, field, message string, retryable bool) {
	paginate.WriteJSON(w, status, proto.ResolutionErrorEnvelope{
		SchemaVersion: proto.AIChangeSchemaVersionV1,
		Error:         &proto.ResolutionError{Code: code, Field: field, Message: message, Retryable: retryable},
	})
}

func writeResolutionContractError(w http.ResponseWriter, err error) {
	var contractErr *proto.ResolutionError
	if !errors.As(err, &contractErr) {
		writeResolutionError(w, http.StatusServiceUnavailable, "dependency_unavailable", "", "resolution validator unavailable", true)
		return
	}
	status := http.StatusBadRequest
	switch contractErr.Code {
	case "validation_failed", "digest_mismatch":
		status = http.StatusUnprocessableEntity
	case "tenant_mismatch":
		status = http.StatusForbidden
	case "idempotency_conflict":
		status = http.StatusConflict
	}
	writeResolutionError(w, status, contractErr.Code, contractErr.Field, contractErr.Message, contractErr.Retryable)
}

// requireLeveeResolutionService requires a tenant-scoped service credential,
// not a human JWT with alert:write. This is what stops a dashboard admin from
// fabricating LEVEE audit evidence and learning eligibility.
//
// It also establishes the tenant context. The normal requireTenantContext path
// rejects X-Tenant-ID without a JWT unless the deployment trusts gateway
// headers, but LEVEE's client is a service caller: it sends only the om_ key
// and the resolution's X-Tenant-ID. authorizeByAPIKey already cross-checks the
// header against the key's tenant, so a validated key is the verifiable
// credential this endpoint should use.
func (s *Server) requireLeveeResolutionService(w http.ResponseWriter, r *http.Request) (tenant, serviceID string, ok bool) {
	key, ok := extractAPIKey(r)
	if !ok {
		writeResolutionError(w, http.StatusForbidden, "forbidden", "", "resolution requires a scoped LEVEE service credential", false)
		return "", "", false
	}
	if _, ok := s.authorizeByAPIKey(w, r, "levee:resolution", key); !ok {
		return "", "", false
	}
	ak, err := s.apiKeyMgr.ValidateKey(key)
	if err != nil || ak == nil {
		writeResolutionError(w, http.StatusUnauthorized, "unauthorized", "", "invalid or expired LEVEE service credential", false)
		return "", "", false
	}
	tenant = ak.TenantID
	if tenant == "" {
		tenant = store.DefaultTenantID
	}
	serviceID = "apikey:levee"
	if ak.Name != "" {
		serviceID = "apikey:" + ak.Name
	}
	return tenant, serviceID, true
}

// handleAlertResolution receives the closed ai-change/v1 ChangeResolution. The
// legacy adapter is deliberately conservative and never creates learning data.
func (s *Server) handleAlertResolution(w http.ResponseWriter, r *http.Request, id string) {
	tenant, serviceID, ok := s.requireLeveeResolutionService(w, r)
	if !ok {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || len(raw) == 0 {
		writeResolutionError(w, http.StatusBadRequest, "invalid_request", "", "resolution body must be at most 1 MiB", false)
		return
	}
	var version struct {
		SchemaVersion string `json:"schema_version"`
	}
	if err := json.Unmarshal(raw, &version); err != nil {
		writeResolutionError(w, http.StatusBadRequest, "invalid_request", "", "invalid resolution JSON", false)
		return
	}
	legacy := version.SchemaVersion == ""
	var resolution *proto.AlertResolution
	switch version.SchemaVersion {
	case proto.AIChangeSchemaVersionV1:
		resolution, err = proto.ParseChangeResolution(raw)
	case "":
		resolution, err = proto.ParseLegacyAlertResolution(raw, tenant, id)
	default:
		writeResolutionError(w, http.StatusBadRequest, "invalid_request", "schema_version", "unsupported resolution schema_version", false)
		return
	}
	if err != nil {
		writeResolutionContractError(w, err)
		return
	}
	if resolution.AlertID != id {
		writeResolutionError(w, http.StatusBadRequest, "invalid_request", "alert_id", "alert_id does not match path", false)
		return
	}
	if resolution.TenantID != tenant {
		writeResolutionError(w, http.StatusForbidden, "tenant_mismatch", "tenant_id", "tenant_id does not match authenticated identity", false)
		return
	}
	alert := s.store.Alert(r.Context(), id)
	if alert == nil {
		writeResolutionError(w, http.StatusNotFound, "not_found", "alert_id", "alert not found", false)
		return
	}
	alertTenant := alert.TenantID
	if alertTenant == "" {
		alertTenant = store.DefaultTenantID
	}
	if tenant != alertTenant {
		writeResolutionError(w, http.StatusForbidden, "tenant_mismatch", "tenant_id", "alert not found or tenant mismatch", false)
		return
	}
	receipt, err := s.store.RecordResolution(r.Context(), resolution)
	if errors.Is(err, proto.ErrResolutionConflict) {
		writeResolutionError(w, http.StatusConflict, "idempotency_conflict", "", "resolution identity, content or sequence conflicts with an existing receipt", false)
		return
	}
	if err != nil {
		var contractErr *proto.ResolutionError
		if errors.As(err, &contractErr) {
			writeResolutionContractError(w, err)
			return
		}
		writeResolutionError(w, http.StatusServiceUnavailable, "dependency_unavailable", "", "resolution store unavailable", true)
		return
	}
	if receipt == nil || receipt.Resolution == nil {
		writeResolutionError(w, http.StatusServiceUnavailable, "dependency_unavailable", "", "resolution store returned no receipt", true)
		return
	}
	if legacy {
		receipt.Compatibility = "legacy_unverified"
	}
	actorID := serviceID
	if !receipt.Duplicate {
		action := "record_alert_resolution"
		if receipt.Stale {
			action = "stale_alert_resolution"
		}
		s.audit(r.Context(), &proto.AuditEvent{TenantID: receipt.Resolution.TenantID, UserID: actorID,
			Action: action, Target: id, Detail: sanitizeAuditDetail("resolution " + opsSQLString(receipt.Resolution.FinalState) + " change=" + opsSQLString(receipt.Resolution.ChangeID))})
	}
	if !receipt.Duplicate && receipt.Accepted {
		if s.bus != nil {
			if err := s.bus.Publish(r.Context(), events.Event{TenantID: receipt.Resolution.TenantID, UserID: actorID,
				Action: "alert_resolution_recorded", Target: id, Detail: receipt.Resolution.FinalState, Level: events.LevelInfo}); err != nil {
				logx.Warn(r.Context(), "alert resolution event publish failed", "alertID", id, "resolutionID", receipt.Resolution.ResolutionID, "err", err)
			}
		}
		s.publishEvent(r.Context(), "alert_new", receipt.Resolution.TenantID, map[string]string{
			"alertID": id, "action": "resolution", "changeID": receipt.Resolution.ChangeID,
			"resolutionID": receipt.Resolution.ResolutionID, "finalState": receipt.Resolution.FinalState,
			"alertResolution": receipt.Resolution.AlertResolution, "verification": receipt.Resolution.Verification.Status,
		})
	}
	paginate.WriteJSON(w, http.StatusOK, receipt)
}

// handleGetAlertResolution reads back a stored resolution. Resolution is an
// independent entity, but the write side was the only surface until now:
// neither operators nor the delivery lab could verify what LEVEE reported
// without inspecting the store. Tenant scoping mirrors the write path (alert
// tenant == authenticated tenant). change_id selects one Change; when omitted
// the newest result across the alert's Changes is returned, and "no result" is
// 200 + null so the drawer can show an empty state instead of an error.
func (s *Server) handleGetAlertResolution(w http.ResponseWriter, r *http.Request, id string) {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "alert:read"); !ok {
		return
	}
	changeID := strings.TrimSpace(r.URL.Query().Get("change_id"))
	alert := s.store.Alert(r.Context(), id)
	if alert == nil {
		writeResolutionError(w, http.StatusNotFound, "not_found", "alert_id", "alert not found", false)
		return
	}
	alertTenant := alert.TenantID
	if alertTenant == "" {
		alertTenant = store.DefaultTenantID
	}
	tenant := actx.TenantID
	if tenant == "" {
		tenant = store.DefaultTenantID
	}
	if tenant != alertTenant {
		writeResolutionError(w, http.StatusForbidden, "tenant_mismatch", "tenant_id", "alert not found or tenant mismatch", false)
		return
	}
	if changeID != "" {
		resolution := s.store.Resolution(r.Context(), id, changeID, tenant)
		if resolution == nil {
			writeResolutionError(w, http.StatusNotFound, "not_found", "change_id", "resolution not found", false)
			return
		}
		paginate.WriteJSON(w, http.StatusOK, resolution)
		return
	}
	// Without change_id the alert drawer needs the newest result across all
	// Changes plus the newest outbox delivery state. This mode returns the
	// drawer projection (not the raw resolution) so the UI can show
	// "result pending delivery"; the pinned change_id mode above keeps its raw
	// response for the governance lab.
	resolution, err := s.store.LatestResolution(r.Context(), id, tenant)
	if err != nil {
		writeResolutionError(w, http.StatusServiceUnavailable, "dependency_unavailable", "", "resolution store unavailable", true)
		return
	}
	view := alertResolutionView{AlertID: id, Resolution: resolution}
	if resolution != nil && !resolution.UpdatedAt.IsZero() {
		recordedAt := resolution.UpdatedAt
		view.RecordedAt = &recordedAt
	}
	if resolution == nil {
		outbox, err := s.store.LatestAIChangeByAlert(r.Context(), tenant, id)
		if err != nil {
			writeResolutionError(w, http.StatusServiceUnavailable, "dependency_unavailable", "", "outbox store unavailable", true)
			return
		}
		if outbox != nil {
			view.Delivery = &alertDeliveryView{
				State:          outbox.Status,
				Attempts:       outbox.AttemptCount,
				LastError:      outbox.LastError,
				IdempotencyKey: outbox.IdempotencyKey,
				Revision:       outbox.Revision,
				CreatedAt:      outbox.CreatedAt,
			}
		}
	}
	paginate.WriteJSON(w, http.StatusOK, view)
}
