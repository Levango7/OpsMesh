package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func proposalOutboxTestDelivery() *model.ProposalDelivery {
	return &model.ProposalDelivery{
		TenantID: "tenant-a", ProposalID: "proposal-1", Revision: 1,
		IdempotencyKey: "proposal-1-v1",
		ProposalDigest: strings.Repeat("a", 64),
		Payload:        `{"proposal_id":"proposal-1"}`,
		State:          model.ProposalDeliveryPending,
	}
}

func proposalAcceptanceBody(d *model.ProposalDelivery, state string) map[string]any {
	return map[string]any{
		"schema_version": "ai-change/v1",
		"proposal_id":    d.ProposalID,
		"revision":       d.Revision,
		"tenant_id":      d.TenantID,
		"proposal_digest": map[string]any{
			"alg": "sha256", "value": d.ProposalDigest,
		},
		"state":          state,
		"change_id":      "run-1",
		"plan_hash":      strings.Repeat("b", 64),
		"approval_state": "pending",
		"errors":         []any{},
		"received_at":    time.Now().UTC().Format(time.RFC3339),
	}
}

func TestOutboxLoopWithoutTokenLeavesItemsPending(t *testing.T) {
	st := store.NewMemoryStore()
	_, created, err := st.EnqueueProposalDelivery(context.Background(), proposalOutboxTestDelivery())
	require.NoError(t, err)
	require.True(t, created)
	s := &Server{
		proposalOutbox: st,
		leveeClient:    aiops.NewLEVEEClient("http://levee.invalid", "", time.Second),
	}
	s.startProposalOutboxLoop(context.Background())
	got, err := st.GetProposalDelivery(context.Background(), "tenant-a", "proposal-1", 1)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.ProposalDeliveryPending, got.State,
		"missing token is a rollout state, not a permanent dead letter")
}

func TestDrainProposalOutboxPersistsAcceptance(t *testing.T) {
	st := store.NewMemoryStore()
	d, created, err := st.EnqueueProposalDelivery(context.Background(), proposalOutboxTestDelivery())
	require.NoError(t, err)
	require.True(t, created)

	var gotAuth, gotTenant, gotPath string
	var gotPayload []byte
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotTenant = r.Header.Get("X-Tenant-ID")
		gotPath = r.URL.Path
		gotPayload, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(proposalAcceptanceBody(d, "awaiting_approval"))
	}))
	defer levee.Close()

	s := &Server{
		proposalOutbox:   st,
		leveeClient:      aiops.NewLEVEEClient(levee.URL, "service-token", time.Second),
		leveeMaxAttempts: 3,
	}
	s.drainProposalOutbox(context.Background())

	assert.Equal(t, "/api/v1/ai-change/proposals", gotPath)
	assert.Equal(t, "Bearer service-token", gotAuth)
	assert.Equal(t, "tenant-a", gotTenant)
	assert.Equal(t, d.Payload, string(gotPayload), "the exact persisted payload must be submitted")

	got, err := st.GetProposalDelivery(context.Background(), "tenant-a", "proposal-1", 1)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.ProposalDeliveryAccepted, got.State)
	assert.Equal(t, "awaiting_approval", got.AcceptanceState)
	assert.Equal(t, "run-1", got.ChangeID)
	assert.Equal(t, strings.Repeat("b", 64), got.PlanHash)
	assert.NotEmpty(t, got.AcceptanceJSON)
}

func TestDrainProposalOutboxClassifiesTerminal4xxAsDead(t *testing.T) {
	st := store.NewMemoryStore()
	_, created, err := st.EnqueueProposalDelivery(context.Background(), proposalOutboxTestDelivery())
	require.NoError(t, err)
	require.True(t, created)
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "proposal rejected", http.StatusUnprocessableEntity)
	}))
	defer levee.Close()

	s := &Server{proposalOutbox: st, leveeClient: aiops.NewLEVEEClient(levee.URL, "token", time.Second), leveeMaxAttempts: 3}
	s.drainProposalOutbox(context.Background())

	got, err := st.GetProposalDelivery(context.Background(), "tenant-a", "proposal-1", 1)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.ProposalDeliveryDead, got.State)
	assert.Contains(t, got.LastError, "422")
	assert.Equal(t, 1, got.Attempts)
}

func TestDrainProposalOutboxRetries5xx(t *testing.T) {
	st := store.NewMemoryStore()
	_, created, err := st.EnqueueProposalDelivery(context.Background(), proposalOutboxTestDelivery())
	require.NoError(t, err)
	require.True(t, created)
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer levee.Close()

	s := &Server{proposalOutbox: st, leveeClient: aiops.NewLEVEEClient(levee.URL, "token", time.Second), leveeMaxAttempts: 3}
	s.drainProposalOutbox(context.Background())

	got, err := st.GetProposalDelivery(context.Background(), "tenant-a", "proposal-1", 1)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.ProposalDeliveryRetry, got.State)
	assert.True(t, got.NextAttemptAt.After(time.Now()), "retry must be scheduled in the future")
	assert.Equal(t, 1, got.Attempts)
}

func TestDrainProposalOutboxIdentityMismatchIsTerminal(t *testing.T) {
	st := store.NewMemoryStore()
	d, _, err := st.EnqueueProposalDelivery(context.Background(), proposalOutboxTestDelivery())
	require.NoError(t, err)
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := proposalAcceptanceBody(d, "draft_created")
		body["proposal_id"] = "some-other-proposal"
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer levee.Close()

	s := &Server{proposalOutbox: st, leveeClient: aiops.NewLEVEEClient(levee.URL, "token", time.Second), leveeMaxAttempts: 3}
	s.drainProposalOutbox(context.Background())

	got, err := st.GetProposalDelivery(context.Background(), "tenant-a", "proposal-1", 1)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.ProposalDeliveryDead, got.State)
	assert.Contains(t, got.LastError, "identity")
}
