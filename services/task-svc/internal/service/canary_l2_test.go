package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

// TestCanaryTenantEmptyIsFailClosed：空租户调用 GetCanaryStatus/AdvanceCanary/
// SetCanaryTrafficSplit 不再跳过租户校验（SameTenant 把空租户归一为 default）。
func TestCanaryTenantEmptyIsFailClosed(t *testing.T) {
	st := store.NewMemoryStore()
	svc := NewService(st, st, st, st)
	svc.SetCanaryStore(st)
	ctx := context.Background()

	c, err := svc.CreateCanary(ctx, &CanaryCreateRequest{
		DeviceIDs: []string{"agent-1"}, Command: "echo hi", Strategy: "label", TenantID: "t1", UserID: "u1",
	})
	if err != nil {
		t.Fatalf("CreateCanary(t1): %v", err)
	}
	// 空租户（归一为 default）不得读取/推进/改流量 t1 的灰度。
	if _, err := svc.GetCanaryStatus(ctx, c.CanaryID, ""); !errors.Is(err, ErrCanaryNotFound) {
		t.Fatalf("GetCanaryStatus(empty tenant) = %v, want ErrCanaryNotFound", err)
	}
	if _, err := svc.AdvanceCanary(ctx, c.CanaryID, "", "u2"); !errors.Is(err, ErrCanaryNotFound) {
		t.Fatalf("AdvanceCanary(empty tenant) = %v, want ErrCanaryNotFound", err)
	}
	if _, err := svc.SetCanaryTrafficSplit(ctx, c.CanaryID, "", 50); !errors.Is(err, ErrCanaryNotFound) {
		t.Fatalf("SetCanaryTrafficSplit(empty tenant) = %v, want ErrCanaryNotFound", err)
	}

	// 空租户与显式 default 同租户（归一后等价）。
	c2, err := svc.CreateCanary(ctx, &CanaryCreateRequest{
		DeviceIDs: []string{"agent-1"}, Command: "echo hi", Strategy: "label", TenantID: "default", UserID: "u1",
	})
	if err != nil {
		t.Fatalf("CreateCanary(default): %v", err)
	}
	if _, err := svc.GetCanaryStatus(ctx, c2.CanaryID, ""); err != nil {
		t.Fatalf("GetCanaryStatus(default canary, empty tenant) = %v, want nil（SameTenant 归一）", err)
	}
}
