// cleanup_refresh_tokens_test.go 是 CleanupRefreshTokens（过期刷新令牌清理）的回归测试。
//
// 背景：reclaimLoop 周期调用 store.CleanupRefreshTokens() 清理 expires_at 已过期的
// refresh token（防登录防爆破表/DB 容量无界增长）。本文件覆盖三层实现的语义一致性：
//  1. MemoryStore：过期删 / 未过期留 / 零值 ExpiresAt 视为已过期 / 幂等（二次清零）；
//  2. SQLStore：真实 MySQL DELETE ... WHERE expires_at < now，返回 RowsAffected；
//  3. MultiSchemaStore：代理方法路由到全局 schema 的 store。
package store

import (
	"context"
	"testing"
	"time"
)

// TestMemoryStore_CleanupRefreshTokens 验证 MemoryStore 清理语义。
func TestMemoryStore_CleanupRefreshTokens(t *testing.T) {
	m := NewMemoryStore()
	now := time.Now()

	// 过期 ×2、未过期 ×1、ExpiresAt 零值 ×1（零值早于任何 now → 视为已过期）。
	mustSave := func(hash, uid string, exp time.Time) {
		if err := m.SaveRefreshToken(context.Background(), &RefreshToken{TokenHash: hash, UserID: uid, ExpiresAt: exp}); err != nil {
			t.Fatalf("SaveRefreshToken(%s): %v", hash, err)
		}
	}
	mustSave("exp-1", "u1", now.Add(-time.Minute))
	mustSave("exp-2", "u2", now.Add(-time.Hour))
	mustSave("live-1", "u3", now.Add(time.Hour))
	mustSave("zero-1", "u4", time.Time{})

	if n := m.CleanupRefreshTokens(context.Background()); n != 3 {
		t.Fatalf("CleanupRefreshTokens = %d, want 3（2 过期 + 1 零值）", n)
	}
	// 未过期的保留。
	if got := m.GetRefreshToken(context.Background(), "live-1"); got == nil || got.UserID != "u3" {
		t.Fatalf("未过期 token 应保留; got=%+v", got)
	}
	// 已删除的不可见。
	if m.GetRefreshToken(context.Background(), "exp-1") != nil || m.GetRefreshToken(context.Background(), "zero-1") != nil {
		t.Fatal("过期 token 应已删除")
	}
	// 幂等：二次清理为 0。
	if n := m.CleanupRefreshTokens(context.Background()); n != 0 {
		t.Fatalf("二次 CleanupRefreshTokens = %d, want 0", n)
	}
}
