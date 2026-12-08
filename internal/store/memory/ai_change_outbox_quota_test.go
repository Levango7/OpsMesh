package memory

import (
	"context"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

// TestCountNonTerminalAIChange 守护 outbox 每租户配额的计数原语：
// 只计 pending/sending/retry/unknown 在途记录；delivered/failed 终态
// 不计；跨租户隔离。
func TestCountNonTerminalAIChange(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()

	mustEnqueue := func(tenant string, key string, status string) {
		t.Helper()
		rec := outboxFixture(tenant)
		rec.IdempotencyKey = key
		if _, _, err := st.EnqueueAIChange(ctx, rec); err != nil {
			t.Fatalf("enqueue %s/%s: %v", tenant, key, err)
		}
		st.mu.Lock()
		st.aiOutbox[aiOutboxKey(tenant, rec.Kind, key)].Status = status
		st.aiOutbox[aiOutboxKey(tenant, rec.Kind, key)].UpdatedAt = time.Now().UTC()
		st.mu.Unlock()
	}

	mustEnqueue("tenant-a", "pending", model.AIChangeStatusPending)
	mustEnqueue("tenant-a", "sending", model.AIChangeStatusSending)
	mustEnqueue("tenant-a", "retry", model.AIChangeStatusRetry)
	mustEnqueue("tenant-a", "unknown", model.AIChangeStatusUnknown)
	mustEnqueue("tenant-a", "delivered", model.AIChangeStatusDelivered)
	mustEnqueue("tenant-a", "failed", model.AIChangeStatusFailed)
	mustEnqueue("tenant-b", "pending", model.AIChangeStatusPending)

	count, err := st.CountNonTerminalAIChange(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("count failed: %v", err)
	}
	if count != 4 {
		t.Fatalf("tenant-a count=%d, want 4（pending+send+retry+unknown）", count)
	}

	bCount, err := st.CountNonTerminalAIChange(ctx, "tenant-b")
	if err != nil {
		t.Fatalf("count tenant-b failed: %v", err)
	}
	if bCount != 1 {
		t.Fatalf("tenant-b count=%d, want 1（跨租户隔离）", bCount)
	}

	empty, err := st.CountNonTerminalAIChange(ctx, "tenant-absent")
	if err != nil {
		t.Fatalf("count absent tenant failed: %v", err)
	}
	if empty != 0 {
		t.Fatalf("absent tenant count=%d, want 0", empty)
	}
}
