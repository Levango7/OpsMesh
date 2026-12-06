package memory

import (
	"context"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

// TestDeleteTerminalAIChangeBefore 守护 outbox 终态清理：
// 仅删除 delivered/failed 且 updated_at 早于 cutoff 的记录；
// pending/retry/sending 与跨租户记录一律保留。
func TestDeleteTerminalAIChangeBefore(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()

	old := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	fresh := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	mustEnqueue := func(tenant string, key string, status string, updated time.Time) {
		t.Helper()
		rec := outboxFixture(tenant)
		rec.IdempotencyKey = key
		if _, _, err := st.EnqueueAIChange(ctx, rec); err != nil {
			t.Fatalf("enqueue %s/%s: %v", tenant, key, err)
		}
		// 直接改写内存态模拟终态与时间（测试夹具，不走生产路径）
		st.mu.Lock()
		st.aiOutbox[aiOutboxKey(tenant, rec.Kind, key)].Status = status
		st.aiOutbox[aiOutboxKey(tenant, rec.Kind, key)].UpdatedAt = updated
		st.mu.Unlock()
	}

	mustEnqueue("tenant-a", "delivered-old", model.AIChangeStatusDelivered, old)
	mustEnqueue("tenant-a", "failed-old", model.AIChangeStatusFailed, old)
	mustEnqueue("tenant-a", "delivered-fresh", model.AIChangeStatusDelivered, fresh)
	mustEnqueue("tenant-a", "pending-old", model.AIChangeStatusPending, old)
	mustEnqueue("tenant-a", "retry-old", model.AIChangeStatusRetry, old)
	mustEnqueue("tenant-a", "sending-old", model.AIChangeStatusSending, old)
	mustEnqueue("tenant-b", "delivered-old", model.AIChangeStatusDelivered, old)

	deleted, err := st.DeleteTerminalAIChangeBefore(ctx, "tenant-a", cutoff)
	if err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted=%d, want 2（tenant-a 的旧 delivered+failed）", deleted)
	}

	remaining, err := st.ListAIChangeOutbox(ctx, "tenant-a", 100)
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if len(remaining) != 4 {
		t.Fatalf("tenant-a remaining=%d, want 4（fresh delivered + pending + retry + sending）", len(remaining))
	}
	for _, r := range remaining {
		switch r.IdempotencyKey {
		case "delivered-old":
			t.Fatal("旧 delivered 应被清理")
		case "failed-old":
			t.Fatal("旧 failed 应被清理")
		}
	}

	// 跨租户隔离：tenant-b 的旧 delivered 必须仍在
	bRemaining, err := st.ListAIChangeOutbox(ctx, "tenant-b", 100)
	if err != nil {
		t.Fatalf("list tenant-b failed: %v", err)
	}
	if len(bRemaining) != 1 {
		t.Fatalf("tenant-b remaining=%d, want 1（跨租户不得被清理）", len(bRemaining))
	}
}
