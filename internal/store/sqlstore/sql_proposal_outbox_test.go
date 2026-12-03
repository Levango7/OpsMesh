package sqlstore

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func proposalOutboxSQLRecord(tenant, proposalID string) *model.ProposalDelivery {
	return &model.ProposalDelivery{
		TenantID: tenant, ProposalID: proposalID, Revision: 1,
		IdempotencyKey: proposalID + "-v1",
		ProposalDigest: strings.Repeat("a", 64),
		Payload:        `{"proposal_id":"` + proposalID + `"}`,
		State:          model.ProposalDeliveryPending,
	}
}

func testProposalOutboxBackend(t *testing.T, st *SQLStore) {
	t.Helper()
	ctx := context.Background()
	tenant := fmt.Sprintf("p03-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = st.DB().ExecContext(ctx, st.dialect.ConvertPlaceholders(
			`DELETE FROM ai_proposal_outbox WHERE tenant_id=?`), tenant)
	})

	const callers = 12
	var createdCount atomic.Int32
	ids := make(chan string, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			rec, created, err := st.EnqueueProposalDelivery(ctx, proposalOutboxSQLRecord(tenant, "proposal-1"))
			if err != nil {
				errs <- err
				return
			}
			if rec == nil {
				errs <- model.ErrProposalDeliveryInvalid
				return
			}
			if created {
				createdCount.Add(1)
			}
			ids <- rec.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, int32(1), createdCount.Load(), "one proposal revision must enqueue exactly once")
	want := ""
	for id := range ids {
		if want == "" {
			want = id
		}
		assert.Equal(t, want, id)
	}

	now := time.Now().UTC().Add(time.Second)
	d, err := st.ClaimProposalDelivery(ctx, "owner-1", now, now.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, tenant, d.TenantID)
	assert.Equal(t, int64(1), d.FencingEpoch)
	assert.Equal(t, 1, d.Attempts)

	none, err := st.ClaimProposalDelivery(ctx, "owner-2", now.Add(time.Second), now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Nil(t, none, "a live lease must not be stolen")

	done, err := st.CompleteProposalDelivery(ctx, d.ID, "owner-2", d.FencingEpoch,
		`{"state":"draft_created"}`, "draft_created", "run-1", strings.Repeat("b", 64), now)
	require.NoError(t, err)
	assert.False(t, done)

	done, err = st.CompleteProposalDelivery(ctx, d.ID, "owner-1", d.FencingEpoch,
		`{"state":"draft_created"}`, "draft_created", "run-1", strings.Repeat("b", 64), now)
	require.NoError(t, err)
	require.True(t, done)
	got, err := st.GetProposalDelivery(ctx, tenant, "proposal-1", 1)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, model.ProposalDeliveryAccepted, got.State)
	assert.Equal(t, "draft_created", got.AcceptanceState)
	assert.Equal(t, "run-1", got.ChangeID)

	// The unique idempotency key returns the owning revision rather than a
	// phantom new row.
	otherRec := proposalOutboxSQLRecord(tenant, "proposal-2")
	otherRec.IdempotencyKey = "proposal-1-v1"
	other, created, err := st.EnqueueProposalDelivery(ctx, otherRec)
	require.NoError(t, err)
	assert.False(t, created)
	require.NotNil(t, other)
	assert.Equal(t, "proposal-1", other.ProposalID, "key conflict must return the owner")

	// Retry scheduling and a dead-letter transition both persist.
	retryRec := proposalOutboxSQLRecord(tenant, "proposal-3")
	retryRec.IdempotencyKey = "proposal-3-v1"
	_, created, err = st.EnqueueProposalDelivery(ctx, retryRec)
	require.NoError(t, err)
	require.True(t, created)
	r, err := st.ClaimProposalDelivery(ctx, "owner-3", now.Add(5*time.Second), now.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, r)
	future := now.Add(30 * time.Second)
	done, err = st.FailProposalDelivery(ctx, r.ID, "owner-3", r.FencingEpoch, "temporary", future, now.Add(5*time.Second))
	require.NoError(t, err)
	require.True(t, done)
	got, err = st.GetProposalDelivery(ctx, tenant, "proposal-3", 1)
	require.NoError(t, err)
	assert.Equal(t, model.ProposalDeliveryRetry, got.State)
	assert.True(t, got.NextAttemptAt.After(now))
	due, err := st.ClaimProposalDelivery(ctx, "owner-3", future.Add(time.Second), future.Add(2*time.Minute))
	require.NoError(t, err)
	require.NotNil(t, due)
	done, err = st.FailProposalDelivery(ctx, due.ID, "owner-3", due.FencingEpoch, "terminal", time.Time{}, future.Add(2*time.Second))
	require.NoError(t, err)
	require.True(t, done)
	got, err = st.GetProposalDelivery(ctx, tenant, "proposal-3", 1)
	require.NoError(t, err)
	assert.Equal(t, model.ProposalDeliveryDead, got.State)
}

func TestSQLProposalOutboxMySQL(t *testing.T) {
	dsn := os.Getenv("OPSMESH_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_MYSQL_DSN not set")
	}
	st, err := NewSQLStore(dsn, "", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.DB().Close() })
	testProposalOutboxBackend(t, st)
}

func TestSQLProposalOutboxPostgres(t *testing.T) {
	st, _, cleanup := newPostgresTestStore(t)
	t.Cleanup(cleanup)
	testProposalOutboxBackend(t, st)
}
