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
	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func proposalOutboxTestRecord() *model.AIChangeOutboxRecord {
	payload := []byte(`{"schema_version":"ai-change/v1","proposal_id":"proposal-1","revision":1}`)
	digest, _ := proto.ComputeProposalDigest(payload)
	return &model.AIChangeOutboxRecord{
		TenantID: "tenant-a", Kind: model.AIChangeKindProposal,
		IdempotencyKey: "proposal-1-v1", Revision: 1,
		ContentDigest: digest, Payload: payload,
	}
}

func proposalAcceptanceBody(rec *model.AIChangeOutboxRecord, state string) map[string]any {
	return map[string]any{
		"schema_version": "ai-change/v1",
		"proposal_id":    "proposal-1",
		"revision":       rec.Revision,
		"tenant_id":      rec.TenantID,
		"proposal_digest": map[string]any{
			"alg": "sha256", "value": rec.ContentDigest,
		},
		"state":          state,
		"change_id":      "run-1",
		"plan_hash":      strings.Repeat("b", 64),
		"approval_state": "pending",
		"errors":         []any{},
		"received_at":    time.Now().UTC().Format(time.RFC3339),
	}
}

func TestOutboxLoopSkipsMultiSchemaWithoutTenantTokens(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	_, _, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	s := &Server{
		cfg:            &config.Config{MultiSchema: true},
		proposalOutbox: st,
		leveeClient:    aiops.NewLEVEEClient("http://levee.invalid", "token", time.Second),
	}
	s.startProposalOutboxLoop(ctx)
	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	assert.Equal(t, model.AIChangeStatusPending, got.Status,
		"a single tenant-bound token must not drain other tenants' records")
}

func TestDrainProposalOutboxMarksDelivered(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	rec, duplicate, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	require.False(t, duplicate)

	var gotAuth, gotTenant, gotPath string
	var gotPayload []byte
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotTenant = r.Header.Get("X-Tenant-ID")
		gotPath = r.URL.Path
		gotPayload, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(proposalAcceptanceBody(rec, "awaiting_approval"))
	}))
	defer levee.Close()

	s := &Server{
		proposalOutbox:      st,
		leveeClient:         aiops.NewLEVEEClient(levee.URL, "service-token", time.Second),
		leveeMaxAttempts:    3,
		leveeOutboxInterval: time.Millisecond,
	}
	s.drainProposalOutbox(ctx)

	assert.Equal(t, "/api/v1/ai-change/proposals", gotPath)
	assert.Equal(t, "Bearer service-token", gotAuth)
	assert.Equal(t, "tenant-a", gotTenant)
	assert.Equal(t, []byte(rec.Payload), gotPayload, "the exact persisted payload must be submitted")

	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	assert.Equal(t, model.AIChangeStatusDelivered, got.Status)
	assert.Equal(t, 1, got.AttemptCount)
	assert.Empty(t, got.LastError)
}

func TestDrainProposalOutboxTerminal4xxBecomesFailed(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	_, duplicate, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	require.False(t, duplicate)
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "proposal rejected", http.StatusUnprocessableEntity)
	}))
	defer levee.Close()

	s := &Server{proposalOutbox: st, leveeClient: aiops.NewLEVEEClient(levee.URL, "token", time.Second),
		leveeMaxAttempts: 3, leveeOutboxInterval: time.Millisecond}
	s.drainProposalOutbox(ctx)

	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	assert.Equal(t, model.AIChangeStatusFailed, got.Status)
	assert.Contains(t, got.LastError, "422")
	assert.Equal(t, 1, got.AttemptCount)
}

// TestCleanupTerminalAIChangeKeepsFreshDelivered 守护 worker 终态清理：
// 保留窗口内的 delivered 记录不被清理（清理只删过期终态，不动在途/新鲜记录）。
func TestCleanupTerminalAIChangeKeepsFreshDelivered(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	rec, duplicate, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	require.False(t, duplicate)

	// 走生产路径送达，使记录进入 delivered 终态。
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(proposalAcceptanceBody(rec, "awaiting_approval"))
	}))
	defer levee.Close()
	s := &Server{proposalOutbox: st, leveeClient: aiops.NewLEVEEClient(levee.URL, "token", time.Second),
		leveeMaxAttempts: 3, leveeOutboxInterval: time.Millisecond}
	s.drainProposalOutbox(ctx)

	// 保留窗口为 7 天，新鲜 delivered 记录不得被清理。
	s.cleanupTerminalAIChange(ctx, "tenant-a")

	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	assert.Equal(t, model.AIChangeStatusDelivered, got.Status,
		"保留窗口内的 delivered 记录不得被清理")

	// 显式 future cutoff 验证清理路径确实会删除终态记录（与存储层测试对账）。
	deleted, err := st.DeleteTerminalAIChangeBefore(ctx, "tenant-a", time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted, "future cutoff 应删除 delivered 终态记录")
}

func TestDrainProposalOutboxRetries5xx(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	_, duplicate, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	require.False(t, duplicate)
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer levee.Close()

	s := &Server{proposalOutbox: st, leveeClient: aiops.NewLEVEEClient(levee.URL, "token", time.Second),
		leveeMaxAttempts: 3, leveeOutboxInterval: time.Millisecond}
	s.drainProposalOutbox(ctx)

	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	assert.Equal(t, model.AIChangeStatusRetry, got.Status)
	assert.True(t, got.NextAttemptAt.After(time.Now()), "retry must be scheduled in the future")
	assert.Equal(t, 1, got.AttemptCount)
}

func TestDrainProposalOutboxRejectsIdentityMismatch(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	rec, _, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	levee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := proposalAcceptanceBody(rec, "draft_created")
		body["proposal_id"] = "some-other-proposal"
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer levee.Close()

	s := &Server{proposalOutbox: st, leveeClient: aiops.NewLEVEEClient(levee.URL, "token", time.Second),
		leveeMaxAttempts: 3, leveeOutboxInterval: time.Millisecond}
	s.drainProposalOutbox(ctx)

	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	assert.Equal(t, model.AIChangeStatusFailed, got.Status)
	assert.Contains(t, got.LastError, "identity")
}

func TestOutboxLoopWithoutTokenLeavesItemsPending(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	_, _, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	s := &Server{proposalOutbox: st, leveeClient: aiops.NewLEVEEClient("http://levee.invalid", "", time.Second)}
	s.startProposalOutboxLoop(ctx)
	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	assert.Equal(t, model.AIChangeStatusPending, got.Status,
		"missing token is a rollout state, not a permanent dead letter")
}
