package memory

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testDelivery(proposalID, key string) *model.ProposalDelivery {
	return &model.ProposalDelivery{
		TenantID: "tenant-a", ProposalID: proposalID, Revision: 1,
		IdempotencyKey: key, ProposalDigest: "digest-" + key,
		Payload: `{"proposal_id":"` + proposalID + `"}`,
		State:   model.ProposalDeliveryPending,
	}
}

func TestProposalOutboxEnqueueIsConcurrentOnce(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	const callers = 24
	var createdCount atomic.Int32
	ids := make(chan string, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			rec, created, err := st.EnqueueProposalDelivery(ctx, testDelivery("proposal-1", "key-1"))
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
	assert.Equal(t, int32(1), createdCount.Load())
	want := ""
	for id := range ids {
		if want == "" {
			want = id
		}
		assert.Equal(t, want, id)
	}
}

func TestProposalOutboxUniqueIdempotencyKeyAcrossProposals(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	first, created, err := st.EnqueueProposalDelivery(ctx, testDelivery("proposal-1", "shared"))
	require.NoError(t, err)
	require.True(t, created)
	second, created, err := st.EnqueueProposalDelivery(ctx, testDelivery("proposal-2", "shared"))
	require.NoError(t, err)
	assert.False(t, created)
	require.NotNil(t, second)
	assert.Equal(t, first.ID, second.ID, "the key owner must be returned, not a phantom new delivery")
	assert.Equal(t, "proposal-1", second.ProposalID)
}

func TestProposalOutboxLeaseFencingAndRetry(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	enqueued, created, err := st.EnqueueProposalDelivery(ctx, testDelivery("proposal-lease", "lease-key"))
	require.NoError(t, err)
	require.True(t, created)
	now := time.Now().UTC().Add(time.Second)

	first, err := st.ClaimProposalDelivery(ctx, "owner-1", now, now.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, int64(1), first.FencingEpoch)
	assert.Equal(t, 1, first.Attempts)

	second, err := st.ClaimProposalDelivery(ctx, "owner-2", now.Add(time.Second), now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Nil(t, second, "a live lease must not be stolen")

	done, err := st.CompleteProposalDelivery(ctx, enqueued.ID, "owner-2", first.FencingEpoch,
		`{"state":"draft_created"}`, "draft_created", "run-1", "plan-hash", now)
	require.NoError(t, err)
	assert.False(t, done, "a non-owner must not complete the delivery")

	cur, err := st.GetProposalDelivery(ctx, "tenant-a", "proposal-lease", 1)
	require.NoError(t, err)
	assert.Equal(t, model.ProposalDeliverySending, cur.State)

	expired, err := st.ClaimProposalDelivery(ctx, "owner-2", now.Add(2*time.Minute), now.Add(3*time.Minute))
	require.NoError(t, err)
	require.NotNil(t, expired, "an expired lease must be reclaimable")
	assert.Equal(t, int64(2), expired.FencingEpoch)
	assert.Equal(t, 2, expired.Attempts)

	done, err = st.CompleteProposalDelivery(ctx, expired.ID, "owner-2", expired.FencingEpoch,
		`{"state":"draft_created"}`, "draft_created", "run-1", "plan-hash", now.Add(2*time.Minute))
	require.NoError(t, err)
	require.True(t, done)
	cur, err = st.GetProposalDelivery(ctx, "tenant-a", "proposal-lease", 1)
	require.NoError(t, err)
	assert.Equal(t, model.ProposalDeliveryAccepted, cur.State)
	assert.Equal(t, "run-1", cur.ChangeID)
	assert.Equal(t, "plan-hash", cur.PlanHash)
}

func TestProposalOutboxRetryBackoffAndDeadLetter(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	_, _, err := st.EnqueueProposalDelivery(ctx, testDelivery("proposal-retry", "retry-key"))
	require.NoError(t, err)
	now := time.Now().UTC().Add(time.Second)
	d, err := st.ClaimProposalDelivery(ctx, "owner", now, now.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, d)

	future := now.Add(30 * time.Second)
	done, err := st.FailProposalDelivery(ctx, d.ID, "owner", d.FencingEpoch, "temporary", future, now)
	require.NoError(t, err)
	require.True(t, done)
	early, err := st.ClaimProposalDelivery(ctx, "owner", now.Add(time.Second), now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Nil(t, early, "retry must wait for next_attempt_at")
	due, err := st.ClaimProposalDelivery(ctx, "owner", future.Add(time.Second), future.Add(2*time.Minute))
	require.NoError(t, err)
	require.NotNil(t, due)

	done, err = st.FailProposalDelivery(ctx, due.ID, "owner", due.FencingEpoch, "terminal", time.Time{}, future.Add(2*time.Second))
	require.NoError(t, err)
	require.True(t, done)
	cur, err := st.GetProposalDelivery(ctx, "tenant-a", "proposal-retry", 1)
	require.NoError(t, err)
	assert.Equal(t, model.ProposalDeliveryDead, cur.State)
	assert.Equal(t, "terminal", cur.LastError)
}
