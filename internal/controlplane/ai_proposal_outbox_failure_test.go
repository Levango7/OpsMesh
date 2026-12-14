package controlplane

// Failure-matrix tests for the OpsMesh -> LEVEE proposal outbox.
//
// JOINT-P0-EXIT rows covered here:
//   - LEVEE down: a refused connection schedules a retry instead of losing the
//     proposal or marking the alert resolved.
//   - restart: a second control-plane instance drains the same store after the
//     backoff, so a process restart is not a dead letter.
//   - retry budget: an unreachable LEVEE eventually becomes a visible failure,
//     not an infinite pending row.

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reserveClosedAddress returns an address that currently refuses connections.
// The listener is closed before returning so a client gets a real connection
// error instead of a timeout against a black hole.
func reserveClosedAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return addr
}

// startAcceptanceServerOn binds a real HTTP server to an address that was
// previously refused. It proves recovery on the same endpoint, not delivery to
// a different URL.
func startAcceptanceServerOn(t *testing.T, addr string, rec *model.AIChangeOutboxRecord, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(proposalAcceptanceBody(rec, "awaiting_approval"))
	}))
	srv.Listener = ln
	srv.Start()
	return srv
}

func TestProposalOutboxSurvivesLEVEEDownAndDeliversAfterRestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	rec, duplicate, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	require.False(t, duplicate)

	addr := reserveClosedAddress(t)
	down := &Server{
		proposalOutbox:      st,
		leveeClient:         aiops.NewLEVEEClient("http://"+addr, "service-token", 300*time.Millisecond),
		leveeMaxAttempts:    4,
		leveeOutboxInterval: time.Millisecond,
	}
	down.drainProposalOutbox(ctx)

	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.AIChangeStatusRetry, got.Status, "a refused connection must schedule a retry, not fail the proposal")
	assert.Equal(t, 1, got.AttemptCount)
	assert.NotEmpty(t, got.LastError)
	assert.True(t, got.NextAttemptAt.After(time.Now()), "retry must respect backoff")

	// Restart: a new control-plane instance owns the same durable store. Start
	// LEVEE on the endpoint that was refusing connections, then let the retry
	// schedule elapse.
	var hits atomic.Int32
	srv := startAcceptanceServerOn(t, addr, rec, &hits)
	defer srv.Close()
	restarted := &Server{
		proposalOutbox:      st,
		leveeClient:         aiops.NewLEVEEClient("http://"+addr, "service-token", time.Second),
		leveeMaxAttempts:    4,
		leveeOutboxInterval: time.Millisecond,
	}
	require.Eventually(t, func() bool {
		restarted.drainProposalOutbox(ctx)
		row, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
		return err == nil && row != nil && row.Status == model.AIChangeStatusDelivered
	}, 8*time.Second, 100*time.Millisecond, "the restarted worker must deliver the retried proposal")

	got, err = st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	assert.Equal(t, 2, got.AttemptCount)
	assert.Empty(t, got.LastError)
	require.Equal(t, int32(1), hits.Load(), "the exact persisted payload must be submitted once")
}

func TestProposalOutboxRetryBudgetEndsAsVisibleFailure(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	_, _, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)

	addr := reserveClosedAddress(t)
	s := &Server{
		proposalOutbox:      st,
		leveeClient:         aiops.NewLEVEEClient("http://"+addr, "service-token", 300*time.Millisecond),
		leveeMaxAttempts:    1,
		leveeOutboxInterval: time.Millisecond,
	}
	s.drainProposalOutbox(ctx)

	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.AIChangeStatusFailed, got.Status)
	assert.Equal(t, 1, got.AttemptCount)
	assert.True(t, strings.Contains(got.LastError, "connection refused") ||
		strings.Contains(got.LastError, "connect") ||
		strings.Contains(got.LastError, "dial"),
		"last_error must explain the transport failure, got %q", got.LastError)
	assert.False(t, got.NextAttemptAt.After(time.Now()), "a terminal failure must not schedule another retry")
}

func TestProposalOutboxAcceptanceIdentityMismatchIsTerminal(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	rec, _, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body := proposalAcceptanceBody(rec, "awaiting_approval")
		body["tenant_id"] = "some-other-tenant"
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()

	s := &Server{
		proposalOutbox:      st,
		leveeClient:         aiops.NewLEVEEClient(srv.URL, "service-token", time.Second),
		leveeMaxAttempts:    4,
		leveeOutboxInterval: time.Millisecond,
	}
	s.drainProposalOutbox(ctx)

	got, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1-v1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.AIChangeStatusFailed, got.Status,
		"a cross-tenant acceptance is a contract violation and must not be retried")
	assert.Contains(t, got.LastError, "identity")
}
