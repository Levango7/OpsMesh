package escalation

import "testing"

// TestListActiveEscalationsForTenant 钉住 Finding A：活动升级按策略归属租户过滤，
// 空 tenantID 保持全量契约；空租户策略归一到 default。
func TestListActiveEscalationsForTenant(t *testing.T) {
	e := NewEscalator()
	t.Cleanup(e.Stop)

	for _, p := range []*EscalationPolicy{
		{ID: "p-a", TenantID: "tenant-a", Enabled: true},
		{ID: "p-b", TenantID: "tenant-b", Enabled: true},
		{ID: "p-default", TenantID: "", Enabled: true},
	} {
		if err := e.AddPolicy(p); err != nil {
			t.Fatalf("AddPolicy(%s): %v", p.ID, err)
		}
	}
	for _, pair := range [][2]string{
		{"alert-a", "p-a"},
		{"alert-b", "p-b"},
		{"alert-default", "p-default"},
	} {
		if _, err := e.StartEscalation(pair[0], pair[1]); err != nil {
			t.Fatalf("StartEscalation(%v): %v", pair, err)
		}
	}

	if got := len(e.ListActiveEscalationsForTenant("")); got != 3 {
		t.Fatalf("empty tenant should return all active escalations: got %d, want 3", got)
	}
	assertOnly := func(tenantID, wantAlert string) {
		t.Helper()
		got := e.ListActiveEscalationsForTenant(tenantID)
		if len(got) != 1 || got[0].AlertID != wantAlert {
			t.Fatalf("tenant %q: got %+v, want only %s", tenantID, got, wantAlert)
		}
	}
	assertOnly("tenant-a", "alert-a")
	assertOnly("tenant-b", "alert-b")
	assertOnly("default", "alert-default")

	// 策略被删除后的孤立升级在过滤模式下不返回。
	e.DeletePolicy("p-a")
	if got := e.ListActiveEscalationsForTenant("tenant-a"); len(got) != 0 {
		t.Fatalf("orphan escalation should be hidden under tenant filter: %+v", got)
	}
}
