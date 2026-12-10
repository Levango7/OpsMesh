package aiops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

var (
	ErrOutboxTenantRequired = errors.New("outbox tenant is required")
	ErrOutboxTenantMismatch = errors.New("outbox tenant mismatch")
	ErrOutboxSource         = errors.New("outbox source must be opsmesh")
)

// EnqueueChangeProposal validates a complete v1 proposal and persists it without
// creating a task or calling LEVEE. The trusted tenant must match the signed content.
func EnqueueChangeProposal(ctx context.Context, st store.AIChangeOutboxStore, raw []byte, tenantID string) (*model.AIChangeOutboxRecord, bool, error) {
	if st == nil {
		return nil, false, fmt.Errorf("ai change outbox store not available")
	}
	if tenantID == "" {
		return nil, false, ErrOutboxTenantRequired
	}
	proposal, err := proto.ParseChangeProposalForLEVEE(raw, time.Now().UTC())
	if err != nil {
		return nil, false, err
	}
	if proposal.TenantID != tenantID {
		return nil, false, ErrOutboxTenantMismatch
	}
	if proposal.Source.System != "opsmesh" {
		return nil, false, ErrOutboxSource
	}
	digest, err := proto.ComputeProposalDigest(raw)
	if err != nil {
		return nil, false, fmt.Errorf("compute proposal digest: %w", err)
	}
	inFlight, err := st.CountNonTerminalAIChange(ctx, tenantID)
	if err != nil {
		return nil, false, fmt.Errorf("count non-terminal outbox records: %w", err)
	}
	if inFlight >= MaxNonTerminalOutboxPerTenant {
		return nil, false, ErrOutboxQuotaExceeded
	}
	return st.EnqueueAIChange(ctx, &model.AIChangeOutboxRecord{
		TenantID:       proposal.TenantID,
		AlertID:        proposal.Source.AlertID,
		Kind:           model.AIChangeKindProposal,
		IdempotencyKey: proposal.IdempotencyKey,
		Revision:       int64(proposal.Revision),
		ContentDigest:  digest,
		Payload:        raw,
	})
}

func (h *Handler) handleOutbox(w http.ResponseWriter, r *http.Request) {
	if h.outbox == nil {
		h.respondError(w, http.StatusServiceUnavailable, "ai change outbox not available")
		return
	}
	tenantID := r.Header.Get("X-Tenant-ID")
	if tenantID == "" {
		h.respondError(w, http.StatusBadRequest, "X-Tenant-ID is required")
		return
	}
	switch r.Method {
	case http.MethodPost:
		h.handleOutboxEnqueue(w, r, tenantID)
	case http.MethodGet:
		h.handleOutboxList(w, r, tenantID)
	default:
		h.respondError(w, http.StatusMethodNotAllowed, "GET or POST required")
	}
}

func (h *Handler) handleOutboxEnqueue(w http.ResponseWriter, r *http.Request, tenantID string) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		h.respondError(w, http.StatusBadRequest, "proposal body exceeds 1 MiB or is unreadable")
		return
	}
	record, duplicate, err := EnqueueChangeProposal(r.Context(), h.outbox, raw, tenantID)
	if err != nil {
		h.respondOutboxError(w, err)
		return
	}
	status := http.StatusCreated
	if duplicate {
		status = http.StatusOK
	}
	h.respondJSON(w, status, map[string]interface{}{
		"record":    outboxRecordViewOf(record, true),
		"duplicate": duplicate,
		"notice":    "proposal persisted in outbox; not submitted to LEVEE and not executed",
	})
}

func (h *Handler) handleOutboxList(w http.ResponseWriter, r *http.Request, tenantID string) {
	records, err := h.outbox.ListAIChangeOutbox(r.Context(), tenantID, 100)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "outbox list failed")
		return
	}
	items := make([]outboxRecordView, 0, len(records))
	for _, record := range records {
		items = append(items, outboxRecordViewOf(record, false))
	}
	h.respondJSON(w, http.StatusOK, map[string]interface{}{
		"records": items,
		"count":   len(items),
	})
}

// outboxRecordView is the HTTP projection of an outbox record. List responses
// omit Payload: one tenant can hold 100 records of up to 1 MiB each, and a
// status query must not turn into a 100 MiB response. The stored payload stays
// available to the delivery worker through the store interface.
type outboxRecordView struct {
	TenantID       string          `json:"tenant_id"`
	AlertID        string          `json:"alert_id,omitempty"`
	Kind           string          `json:"kind"`
	IdempotencyKey string          `json:"idempotency_key"`
	Revision       int64           `json:"revision"`
	ContentDigest  string          `json:"content_digest"`
	Status         string          `json:"status"`
	AttemptCount   int             `json:"attempt_count"`
	NextAttemptAt  *time.Time      `json:"next_attempt_at,omitempty"`
	LeaseOwner     string          `json:"lease_owner,omitempty"`
	LeaseEpoch     int64           `json:"lease_epoch"`
	LeaseExpiresAt *time.Time      `json:"lease_expires_at,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	Payload        json.RawMessage `json:"payload,omitempty"`
}

func outboxRecordViewOf(record *model.AIChangeOutboxRecord, includePayload bool) outboxRecordView {
	view := outboxRecordView{
		TenantID: record.TenantID, AlertID: record.AlertID, Kind: record.Kind, IdempotencyKey: record.IdempotencyKey,
		Revision: record.Revision, ContentDigest: record.ContentDigest, Status: record.Status,
		AttemptCount: record.AttemptCount, LeaseOwner: record.LeaseOwner, LeaseEpoch: record.LeaseEpoch,
		LastError: record.LastError, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
	}
	if !record.NextAttemptAt.IsZero() {
		next := record.NextAttemptAt
		view.NextAttemptAt = &next
	}
	if !record.LeaseExpiresAt.IsZero() {
		lease := record.LeaseExpiresAt
		view.LeaseExpiresAt = &lease
	}
	if includePayload {
		view.Payload = record.Payload
	}
	return view
}

func (h *Handler) respondOutboxError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrOutboxQuotaExceeded):
		h.respondJSON(w, http.StatusTooManyRequests, map[string]string{"code": "outbox_quota_exceeded", "error": "tenant has too many in-flight outbox proposals; retry after terminal cleanup"})
	case errors.Is(err, model.ErrAIChangeConflict):
		h.respondJSON(w, http.StatusConflict, map[string]string{"code": "idempotency_conflict", "error": "proposal idempotency key already exists with different content"})
	case errors.Is(err, ErrOutboxTenantMismatch):
		h.respondJSON(w, http.StatusForbidden, map[string]string{"code": "tenant_mismatch", "error": "proposal tenant does not match the authenticated tenant"})
	case errors.Is(err, ErrOutboxTenantRequired):
		h.respondError(w, http.StatusBadRequest, "tenant_id is required")
	case errors.Is(err, proto.ErrProposalExpired):
		h.respondJSON(w, http.StatusBadRequest, map[string]string{"code": "proposal_expired", "error": "proposal has expired"})
	case errors.Is(err, proto.ErrEvidenceExpired):
		h.respondJSON(w, http.StatusBadRequest, map[string]string{"code": "evidence_expired", "error": "proposal evidence has expired"})
	case errors.Is(err, proto.ErrProposalSecret):
		h.respondJSON(w, http.StatusBadRequest, map[string]string{"code": "credential_material", "error": "proposal contains credential material"})
	case errors.Is(err, proto.ErrInvalidProposal), errors.Is(err, proto.ErrProposalSemantic), errors.Is(err, ErrOutboxSource), errors.Is(err, model.ErrAIChangeInvalidRecord):
		h.respondJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_proposal", "error": "proposal does not match ai-change/v1 or its routing rules"})
	default:
		h.respondError(w, http.StatusInternalServerError, "outbox enqueue failed")
	}
}
