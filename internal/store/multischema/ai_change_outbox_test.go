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
	first, err := m.ClaimNextAIChange(context.Background(), "worker-a", time.Now(), time.Now().Add(time.Second))
	if err != nil || first == nil || first.TenantID != "tenant-a" {
		t.Fatalf("tenant-a claim=%+v err=%v", first, err)
	}
	second, err := m.ClaimNextAIChange(context.Background(), "worker-b", time.Now(), time.Now().Add(time.Second))
	if err != nil || second != nil {
		t.Fatalf("tenant-b unexpectedly claimed tenant-a record: second=%+v err=%v", second, err)
	}
}
