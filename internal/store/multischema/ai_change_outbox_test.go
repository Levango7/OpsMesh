package multischema

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/memory"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

func TestMultiSchemaAIChangeOutboxRoutesByTenant(t *testing.T) {
	created := 0
	m := newMultiSchemaWithFactory(
		func(tenantID string) (string, error) { return "tenant_" + tenantID, nil },
		func(schema string) (Store, error) {
			created++
			return memory.NewMemoryStore(), nil
		},
	)
	payload := []byte(`{"schema_version":"ai-change/v1"}`)
	digest, _ := proto.ComputeProposalDigest(payload)
	record := &model.AIChangeOutboxRecord{
		TenantID: "tenant-a", Kind: model.AIChangeKindProposal, IdempotencyKey: "p1",
		Revision: 1, ContentDigest: digest, Payload: payload,
	}
	if _, duplicate, err := m.EnqueueAIChange(context.Background(), record); err != nil || duplicate {
		t.Fatalf("enqueue duplicate=%v err=%v", duplicate, err)
	}
	if created != 1 {
		t.Fatalf("created stores=%d, want only tenant-a", created)
	}
	if got, err := m.AIChangeOutbox(context.Background(), "tenant-b", model.AIChangeKindProposal, "p1"); !errors.Is(err, model.ErrAIChangeNotFound) || got != nil {
		t.Fatalf("tenant-b read=%+v err=%v", got, err)
	}
	if _, err := m.AcquireAIChangeLease(context.Background(), "tenant-a", model.AIChangeKindProposal, "p1", "worker-a", time.Now().Add(time.Second)); err != nil {
		t.Fatalf("tenant-a lease: %v", err)
	}
	if _, err := m.AcquireAIChangeLease(context.Background(), "tenant-b", model.AIChangeKindProposal, "p1", "worker-b", time.Now().Add(time.Second)); !errors.Is(err, model.ErrAIChangeNotFound) {
		t.Fatalf("tenant-b unexpectedly leased tenant-a record: %v", err)
	}
}
