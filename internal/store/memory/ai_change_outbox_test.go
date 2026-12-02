package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

func outboxFixture(tenantID string) *model.AIChangeOutboxRecord {
	payload := []byte(`{"schema_version":"ai-change/v1"}`)
	digest, _ := proto.ComputeProposalDigest(payload)
	return &model.AIChangeOutboxRecord{
		TenantID:       tenantID,
		Kind:           model.AIChangeKindProposal,
		IdempotencyKey: "proposal-1",
		Revision:       1,
		ContentDigest:  digest,
		Payload:        payload,
	}
}

func TestAIChangeOutboxMemoryLifecycle(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	first, duplicate, err := st.EnqueueAIChange(ctx, outboxFixture("tenant-a"))
	if err != nil || duplicate {
		t.Fatalf("first enqueue duplicate=%v err=%v", duplicate, err)
	}
	if first.Status != model.AIChangeStatusPending || first.LeaseEpoch != 0 {
		t.Fatalf("unexpected initial state: %+v", first)
	}
	replayed, duplicate, err := st.EnqueueAIChange(ctx, outboxFixture("tenant-a"))
	if err != nil || !duplicate || replayed.CreatedAt != first.CreatedAt {
		t.Fatalf("replay duplicate=%v record=%+v err=%v", duplicate, replayed, err)
	}
	listed, err := st.ListAIChangeOutbox(ctx, "tenant-a", 10)
	if err != nil || len(listed) != 1 || len(listed[0].Payload) != 0 {
		t.Fatalf("list projection=%d records err=%v", len(listed), err)
	}
	if other, err := st.ListAIChangeOutbox(ctx, "tenant-b", 10); err != nil || len(other) != 0 {
		t.Fatalf("cross-tenant list=%d err=%v", len(other), err)
	}
	conflict := outboxFixture("tenant-a")
	conflict.Revision = 2
	if _, _, err := st.EnqueueAIChange(ctx, conflict); !errors.Is(err, model.ErrAIChangeConflict) {
		t.Fatalf("revision conflict=%v", err)
	}
	conflict = outboxFixture("tenant-a")
	conflict.Payload = []byte(`{"schema_version":"ai-change/v1","changed":true}`)
	conflict.ContentDigest, _ = proto.ComputeProposalDigest(conflict.Payload)
	if _, _, err := st.EnqueueAIChange(ctx, conflict); !errors.Is(err, model.ErrAIChangeConflict) {
		t.Fatalf("digest conflict=%v", err)
	}
	if got, err := st.AIChangeOutbox(ctx, "tenant-b", model.AIChangeKindProposal, "proposal-1"); !errors.Is(err, model.ErrAIChangeNotFound) || got != nil {
		t.Fatalf("cross-tenant read record=%+v err=%v", got, err)
	}

	leased, err := st.AcquireAIChangeLease(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "worker-a", time.Now().Add(time.Second))
	if err != nil || leased.Status != model.AIChangeStatusSending || leased.LeaseEpoch != 1 {
		t.Fatalf("lease=%+v err=%v", leased, err)
	}
	if _, err := st.AcquireAIChangeLease(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "worker-b", time.Now().Add(time.Second)); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("active lease was shared: %v", err)
	}
	if _, err := st.CompleteAIChangeAttempt(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "worker-b", 1, model.AIChangeOutcome{Status: model.AIChangeStatusDelivered}); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("stale worker completed attempt: %v", err)
	}
	completed, err := st.CompleteAIChangeAttempt(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "worker-a", 1, model.AIChangeOutcome{
		Status: model.AIChangeStatusRetry, LastError: "temporary", NextAttemptAt: time.Now().Add(1200 * time.Millisecond),
	})
	if err != nil || completed.Status != model.AIChangeStatusRetry || completed.AttemptCount != 1 || completed.LeaseOwner != "" {
		t.Fatalf("retry completion=%+v err=%v", completed, err)
	}
	completed.Payload[0] = 'X'
	stored, err := st.AIChangeOutbox(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1")
	if err != nil || stored.Payload[0] == 'X' {
		t.Fatalf("returned payload aliases stored bytes: %+v", stored)
	}
	if _, err := st.AcquireAIChangeLease(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "worker-b", time.Now().Add(time.Second)); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("retry was acquired before next_attempt_at: %v", err)
	}
	time.Sleep(1400 * time.Millisecond)
	leased, err = st.AcquireAIChangeLease(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "worker-b", time.Now().Add(time.Second))
	if err != nil || leased.LeaseEpoch != 2 {
		t.Fatalf("retry lease=%+v err=%v", leased, err)
	}
	delivered, err := st.CompleteAIChangeAttempt(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "worker-b", 2, model.AIChangeOutcome{Status: model.AIChangeStatusDelivered})
	if err != nil || delivered.Status != model.AIChangeStatusDelivered {
		t.Fatalf("delivered=%+v err=%v", delivered, err)
	}
	if _, err := st.AcquireAIChangeLease(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "worker-c", time.Now().Add(time.Second)); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("terminal record was reacquired: %v", err)
	}
}

func TestAIChangeOutboxMemoryStaleLeaseRecovery(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	if _, _, err := st.EnqueueAIChange(ctx, outboxFixture("tenant-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcquireAIChangeLease(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "old-worker", time.Now().Add(1200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1400 * time.Millisecond)
	recovered, err := st.AcquireAIChangeLease(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "new-worker", time.Now().Add(time.Second))
	if err != nil || recovered.LeaseEpoch != 2 {
		t.Fatalf("expired lease was not recovered: %+v err=%v", recovered, err)
	}
	if _, err := st.CompleteAIChangeAttempt(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "old-worker", 1, model.AIChangeOutcome{Status: model.AIChangeStatusDelivered}); !errors.Is(err, model.ErrAIChangeLeaseConflict) {
		t.Fatalf("stale worker overwrote recovered lease: %v", err)
	}
	unknown, err := st.CompleteAIChangeAttempt(ctx, "tenant-a", model.AIChangeKindProposal, "proposal-1", "new-worker", 2, model.AIChangeOutcome{
		Status: model.AIChangeStatusUnknown, LastError: "timeout", NextAttemptAt: time.Now().Add(time.Minute),
	})
	if err != nil || unknown.Status != model.AIChangeStatusUnknown || unknown.LeaseOwner != "" || unknown.AttemptCount != 1 {
		t.Fatalf("unknown completion=%+v err=%v", unknown, err)
	}
}

func TestAIChangeOutboxMemoryValidation(t *testing.T) {
	st := NewMemoryStore()
	for _, record := range []*model.AIChangeOutboxRecord{
		nil,
		outboxFixture(""),
		outboxFixture("tenant-a"),
	} {
		if record != nil && record.TenantID != "" {
			record.ContentDigest = "not-a-digest"
		}
		if _, _, err := st.EnqueueAIChange(context.Background(), record); err == nil {
			t.Fatalf("invalid record accepted: %+v", record)
		}
	}
}
