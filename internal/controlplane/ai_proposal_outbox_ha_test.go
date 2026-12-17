package controlplane

// HA tests for the persisted AI proposal outbox.
//
// The outbox is the only path from an accepted high-risk proposal to LEVEE, so
// a second control-plane replica must be able to take over without producing a
// duplicate change proposal. These tests exercise the worker loop, not just the
// store primitives: two Server instances share one durable store, drain
// concurrently, and must submit the exact persisted payload exactly once.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/model"
	"github.com/Levango7/OpsMesh/internal/store/sqlstore"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// haOutboxServer builds a control-plane replica whose outbox loop and LEVEE
// client point at the shared test resources. The fields mirror NewServer's
// production wiring; only the scheduler is omitted because the test drives
// drainProposalOutbox directly.
func haOutboxServer(st store.AIChangeOutboxStore, leveeURL string) *Server {
	return &Server{
		proposalOutbox:      st,
		leveeClient:         aiops.NewLEVEEClient(leveeURL, "service-token", 2*time.Second),
		leveeMaxAttempts:    4,
		leveeOutboxInterval: time.Millisecond,
	}
}

// blockingAcceptanceServer counts submissions and holds the first request until
// the test releases it, making it possible to prove that a second replica does
// not redeliver while the lease is live.
func blockingAcceptanceServer(t *testing.T, rec *model.AIChangeOutboxRecord) (*httptest.Server, *atomic.Int32, <-chan struct{}, func()) {
	t.Helper()
	var hits atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releaseNow := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(entered)
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(proposalAcceptanceBody(rec, "awaiting_approval"))
	}))
	// LIFO: release the handler before Close waits for outstanding requests.
	t.Cleanup(srv.Close)
	t.Cleanup(releaseNow)
	return srv, &hits, entered, releaseNow
}

// acceptanceServer returns a LEVEE stand-in that accepts every submission and
// counts how many times the proposal was delivered.
func acceptanceServer(t *testing.T, rec *model.AIChangeOutboxRecord) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(proposalAcceptanceBody(rec, "awaiting_approval"))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestProposalOutboxTwoReplicasDeliverExactlyOnce(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	rec, duplicate, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)
	require.False(t, duplicate)

	srv, hits, entered, release := blockingAcceptanceServer(t, rec)
	replicaA := haOutboxServer(st, srv.URL)
	replicaB := haOutboxServer(st, srv.URL)

	doneA := make(chan struct{})
	go func() {
		replicaA.drainProposalOutbox(ctx)
		close(doneA)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("replica A never submitted the pending proposal")
	}

	// While A holds an unexpired lease, B must not claim the same row. B is
	// allowed to observe no work and return; it must not block on A's lease.
	doneB := make(chan struct{})
	go func() {
		replicaB.drainProposalOutbox(ctx)
		close(doneB)
	}()
	select {
	case <-doneB:
	case <-time.After(5 * time.Second):
		t.Fatal("replica B blocked on another replica's live outbox lease")
	}
	assert.Equal(t, int32(1), hits.Load(), "a live lease must prevent the second replica from submitting")

	// Release A; it must record the delivery using its original lease epoch.
	release()
	select {
	case <-doneA:
	case <-time.After(5 * time.Second):
		t.Fatal("replica A did not finish after LEVEE accepted the proposal")
	}

	got, err := st.AIChangeOutbox(ctx, rec.TenantID, rec.Kind, rec.IdempotencyKey)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.AIChangeStatusDelivered, got.Status)
	assert.Equal(t, 1, got.AttemptCount, "one accepted delivery is one attempt")
	assert.Equal(t, int32(1), hits.Load(), "no duplicate submission")

	// A completed row is not claimable again by either replica.
	replicaA.drainProposalOutbox(ctx)
	replicaB.drainProposalOutbox(ctx)
	assert.Equal(t, int32(1), hits.Load(), "terminal delivery must not be replayed")
}

func TestProposalOutboxReclaimsExpiredLeaseAndFencesStaleWorker(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	rec, _, err := st.EnqueueAIChange(ctx, proposalOutboxTestRecord())
	require.NoError(t, err)

	// Simulate a replica that claimed the row and then died without completing
	// its attempt. The short lease keeps the test fast; production uses two
	// minutes.
	now := time.Now().UTC()
	stale, err := st.ClaimNextAIChange(ctx, "dead-replica", now, now.Add(30*time.Millisecond))
	require.NoError(t, err)
	require.NotNil(t, stale)
	require.Equal(t, model.AIChangeStatusSending, stale.Status)
	time.Sleep(60 * time.Millisecond)

	srv, hits := acceptanceServer(t, rec)
	live := haOutboxServer(st, srv.URL)
	live.drainProposalOutbox(ctx)

	got, err := st.AIChangeOutbox(ctx, rec.TenantID, rec.Kind, rec.IdempotencyKey)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.AIChangeStatusDelivered, got.Status)
	assert.Equal(t, 1, got.AttemptCount, "the reclaimed attempt is the first completed attempt")
	assert.Equal(t, int32(1), hits.Load())

	// The dead replica's old epoch must not be able to overwrite the new
	// owner's result after takeover.
	_, err = st.CompleteAIChangeAttempt(ctx, rec.TenantID, rec.Kind, rec.IdempotencyKey,
		"dead-replica", stale.LeaseEpoch, model.AIChangeOutcome{Status: model.AIChangeStatusDelivered})
	require.ErrorIs(t, err, model.ErrAIChangeLeaseConflict,
		"fencing must reject a stale owner after the lease was reclaimed")
}

func TestProposalOutboxMySQLTwoReplicasExactlyOnce(t *testing.T) {
	dsn := os.Getenv("OPSMESH_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_MYSQL_DSN not set; run in the integration job to exercise the SQL lease")
	}
	ctx := context.Background()
	replicaAStore, err := sqlstore.NewSQLStore(dsn, "", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = replicaAStore.DB().Close() })
	replicaBStore, err := sqlstore.NewSQLStore(dsn, "", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = replicaBStore.DB().Close() })

	tenantID := fmt.Sprintf("outbox-ha-%d", time.Now().UnixNano())
	// ClaimNextAIChange selects the oldest due row across tenants. This step is
	// the only controlplane test in its CI invocation, so clear stale rows from
	// earlier store-package runs; otherwise they could occupy the batch and make
	// the exact-once assertion depend on test order.
	if _, err := replicaAStore.DB().ExecContext(ctx, `DELETE FROM ai_change_outbox`); err != nil {
		t.Fatalf("clear ai_change_outbox: %v", err)
	}
	t.Cleanup(func() {
		_, _ = replicaAStore.DB().ExecContext(ctx, `DELETE FROM ai_change_outbox WHERE tenant_id=?`, tenantID)
	})
	rec := proposalOutboxTestRecord()
	rec.TenantID = tenantID
	enqueued, duplicate, err := replicaAStore.EnqueueAIChange(ctx, rec)
	require.NoError(t, err)
	require.False(t, duplicate)

	srv, hits := acceptanceServer(t, enqueued)
	replicaA := haOutboxServer(replicaAStore, srv.URL)
	replicaB := haOutboxServer(replicaBStore, srv.URL)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	for _, replica := range []*Server{replicaA, replicaB} {
		go func(s *Server) {
			defer wg.Done()
			<-start
			s.drainProposalOutbox(ctx)
		}(replica)
	}
	close(start)
	wg.Wait()

	got, err := replicaBStore.AIChangeOutbox(ctx, tenantID, model.AIChangeKindProposal, rec.IdempotencyKey)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.AIChangeStatusDelivered, got.Status)
	assert.Equal(t, 1, got.AttemptCount)
	assert.Equal(t, int32(1), hits.Load(), "two replicas sharing MySQL must submit the proposal once")

	// A later drain from the other replica sees a terminal row and stays quiet.
	replicaA.drainProposalOutbox(ctx)
	assert.Equal(t, int32(1), hits.Load())
}
