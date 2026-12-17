package escalation

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestEscalatorAddAndGetPolicy(t *testing.T) {
	e := NewEscalator()
	policy := &EscalationPolicy{
		ID:       "policy-1",
		Name:     "Critical Escalation",
		TenantID: "tenant-1",
		Levels: []EscalationLevel{
			{Level: 0, Timeout: 5 * time.Minute, Channels: []string{"email"}},
			{Level: 1, Timeout: 10 * time.Minute, Channels: []string{"sms", "pagerduty"}},
		},
		Enabled: true,
	}

	if err := e.AddPolicy(policy); err != nil {
		t.Fatalf("AddPolicy failed: %v", err)
	}

	got := e.GetPolicy("policy-1")
	if got == nil {
		t.Fatal("expected policy to be found")
	}
	if got.Name != "Critical Escalation" {
		t.Errorf("expected name 'Critical Escalation', got %q", got.Name)
	}
	if len(got.Levels) != 2 {
		t.Errorf("expected 2 levels, got %d", len(got.Levels))
	}
}

func TestEscalatorListPolicies(t *testing.T) {
	e := NewEscalator()
	_ = e.AddPolicy(&EscalationPolicy{ID: "p1", TenantID: "t1", Enabled: true})
	_ = e.AddPolicy(&EscalationPolicy{ID: "p2", TenantID: "t1", Enabled: true})
	_ = e.AddPolicy(&EscalationPolicy{ID: "p3", TenantID: "t2", Enabled: true})

	all := e.ListPolicies("")
	if len(all) != 3 {
		t.Errorf("expected 3 policies, got %d", len(all))
	}

	filtered := e.ListPolicies("t1")
	if len(filtered) != 2 {
		t.Errorf("expected 2 policies for tenant t1, got %d", len(filtered))
	}
}

func TestEscalatorAddPolicyNil(t *testing.T) {
	e := NewEscalator()
	err := e.AddPolicy(nil)
	if err == nil {
		t.Error("expected error for nil policy")
	}
}

func TestEscalatorAddPolicyNoID(t *testing.T) {
	e := NewEscalator()
	err := e.AddPolicy(&EscalationPolicy{Name: "No ID"})
	if err == nil {
		t.Error("expected error for policy without ID")
	}
}

func TestEscalationFlow(t *testing.T) {
	e := NewEscalator()

	var notifications []int
	e.SetNotificationFunc(func(alertID string, level int, channels []string) error {
		notifications = append(notifications, level)
		return nil
	})

	policy := &EscalationPolicy{
		ID:       "policy-1",
		Name:     "Test Policy",
		TenantID: "tenant-1",
		Levels: []EscalationLevel{
			{Level: 0, Timeout: 0, Channels: []string{"email"}},
			{Level: 1, Timeout: 0, Channels: []string{"sms"}},
			{Level: 2, Timeout: 0, Channels: []string{"pagerduty"}},
		},
		Enabled: true,
	}
	_ = e.AddPolicy(policy)

	state, err := e.StartEscalation("alert-1", "policy-1")
	if err != nil {
		t.Fatalf("StartEscalation failed: %v", err)
	}
	if state.Status != "active" {
		t.Errorf("expected status 'active', got %q", state.Status)
	}

	// Escalate to level 0
	state, err = e.Escalate("alert-1")
	if err != nil {
		t.Fatalf("Escalate to level 0 failed: %v", err)
	}
	if state.CurrentLevel != 0 {
		t.Errorf("expected level 0, got %d", state.CurrentLevel)
	}

	// Escalate to level 1
	state, err = e.Escalate("alert-1")
	if err != nil {
		t.Fatalf("Escalate to level 1 failed: %v", err)
	}
	if state.CurrentLevel != 1 {
		t.Errorf("expected level 1, got %d", state.CurrentLevel)
	}

	// Escalate to level 2 (max)
	state, err = e.Escalate("alert-1")
	if err != nil {
		t.Fatalf("Escalate to level 2 failed: %v", err)
	}
	if state.CurrentLevel != 2 {
		t.Errorf("expected level 2, got %d", state.CurrentLevel)
	}

	// Escalate beyond max - should stay at level 2
	state, err = e.Escalate("alert-1")
	if err != nil {
		t.Fatalf("Escalate beyond max failed: %v", err)
	}
	if state.CurrentLevel != 2 {
		t.Errorf("expected level 2 (max), got %d", state.CurrentLevel)
	}

	if len(notifications) != 3 {
		t.Errorf("expected 3 notifications, got %d", len(notifications))
	}
}

func TestEscalationAckStopsEscalation(t *testing.T) {
	e := NewEscalator()

	block := int32(0)
	e.SetNotificationFunc(func(alertID string, level int, channels []string) error {
		if atomic.LoadInt32(&block) == 1 {
			t.Errorf("notification should not fire after acknowledgment (level %d)", level)
		}
		return nil
	})

	policy := &EscalationPolicy{
		ID:       "policy-1",
		Name:     "Test Policy",
		TenantID: "tenant-1",
		Levels: []EscalationLevel{
			{Level: 0, Timeout: 0, Channels: []string{"email"}},
			{Level: 1, Timeout: 0, Channels: []string{"sms"}},
		},
		Enabled: true,
	}
	_ = e.AddPolicy(policy)

	_, err := e.StartEscalation("alert-1", "policy-1")
	if err != nil {
		t.Fatalf("StartEscalation failed: %v", err)
	}

	// Escalate to level 0
	_, _ = e.Escalate("alert-1")

	// Acknowledge
	err = e.Acknowledge("alert-1")
	if err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}

	atomic.StoreInt32(&block, 1)

	// Try to escalate after acknowledgment - should fail
	_, err = e.Escalate("alert-1")
	if err == nil {
		t.Error("expected error escalating acknowledged alert")
	}

	state := e.GetActiveEscalation("alert-1")
	if state.Status != "acknowledged" {
		t.Errorf("expected status 'acknowledged', got %q", state.Status)
	}
	if state.AcknowledgedAt == nil {
		t.Error("expected AcknowledgedAt to be set")
	}
}

func TestEscalationResolve(t *testing.T) {
	e := NewEscalator()
	policy := &EscalationPolicy{
		ID:      "policy-1",
		Levels:  []EscalationLevel{{Level: 0, Timeout: 0, Channels: []string{"email"}}},
		Enabled: true,
	}
	_ = e.AddPolicy(policy)

	_, err := e.StartEscalation("alert-1", "policy-1")
	if err != nil {
		t.Fatalf("StartEscalation failed: %v", err)
	}

	err = e.Resolve("alert-1")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}

	state := e.GetActiveEscalation("alert-1")
	if state.Status != "resolved" {
		t.Errorf("expected status 'resolved', got %q", state.Status)
	}
	if state.ResolvedAt == nil {
		t.Error("expected ResolvedAt to be set")
	}
}

func TestBackgroundEscalation(t *testing.T) {
	e := NewEscalator()
	e.SetInterval(50 * time.Millisecond)

	var notifications []int
	e.SetNotificationFunc(func(alertID string, level int, channels []string) error {
		notifications = append(notifications, level)
		return nil
	})

	frozen := time.Now()
	counter := int64(0)
	e.SetNow(func() time.Time {
		return frozen.Add(time.Duration(atomic.AddInt64(&counter, 1)) * 10 * time.Millisecond)
	})

	policy := &EscalationPolicy{
		ID:       "policy-1",
		Name:     "BG Test",
		TenantID: "t1",
		Levels: []EscalationLevel{
			{Level: 0, Timeout: 25 * time.Millisecond, Channels: []string{"email"}},
			{Level: 1, Timeout: 25 * time.Millisecond, Channels: []string{"sms"}},
		},
		Enabled: true,
	}
	_ = e.AddPolicy(policy)

	_, err := e.StartEscalation("alert-bg", "policy-1")
	if err != nil {
		t.Fatalf("StartEscalation failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	e.Start(ctx)

	time.Sleep(250 * time.Millisecond)

	cancel()
	e.Stop()

	if len(notifications) < 1 {
		t.Errorf("expected at least 1 background notification, got %d", len(notifications))
	}
}

// TestEscalatorStopIdempotent 验证 Stop 幂等（双调不 panic）+ ticker 被正确停止。
// 原实现：重复 Stop 触发 double-close(stopCh) panic；且不 Stop ticker 导致泄漏。
func TestEscalatorStopIdempotent(t *testing.T) {
	e := NewEscalator()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Start(ctx)

	// 第一次 Stop 正常返回。
	e.Stop()
	// 第二次 Stop 不应 panic（幂等保护）。
	e.Stop()
	// 第三次：即使 Start/Stop 交替也不崩（Start 在 Stop 后会起新 goroutine，
	// 新一轮 Stop 再次安全）。
	e.Start(ctx)
	e.Stop()
}

func TestOnCallRotationDaily(t *testing.T) {
	e := NewEscalator()
	schedule := &OnCallSchedule{
		ID:       "sched-1",
		Name:     "Daily On-Call",
		TenantID: "tenant-1",
		Entries: []OnCallEntry{
			{UserID: "alice", StartTime: time.Date(2024, 1, 1, 9, 0, 0, 0, time.UTC), EndTime: time.Date(2024, 1, 1, 17, 0, 0, 0, time.UTC)},
			{UserID: "bob", StartTime: time.Date(2024, 1, 1, 17, 0, 0, 0, time.UTC), EndTime: time.Date(2024, 1, 1, 9, 0, 0, 0, time.UTC)},
		},
		Rotation: RotationDaily,
	}
	_ = e.AddSchedule(schedule)

	// 12:00 - should be alice
	at := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	entry := e.GetOnCall("sched-1", at)
	if entry == nil {
		t.Fatal("expected on-call entry at 12:00")
	}
	if entry.UserID != "alice" {
		t.Errorf("expected alice at 12:00, got %s", entry.UserID)
	}

	// 20:00 - should be bob
	at = time.Date(2024, 6, 15, 20, 0, 0, 0, time.UTC)
	entry = e.GetOnCall("sched-1", at)
	if entry == nil {
		t.Fatal("expected on-call entry at 20:00")
	}
	if entry.UserID != "bob" {
		t.Errorf("expected bob at 20:00, got %s", entry.UserID)
	}
}

func TestOnCallRotationWeekly(t *testing.T) {
	e := NewEscalator()
	schedule := &OnCallSchedule{
		ID:       "sched-weekly",
		Name:     "Weekly On-Call",
		TenantID: "tenant-1",
		Entries: []OnCallEntry{
			{UserID: "carol", StartTime: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), EndTime: time.Date(2024, 1, 5, 0, 0, 0, 0, time.UTC)},
			{UserID: "dave", StartTime: time.Date(2024, 1, 5, 0, 0, 0, 0, time.UTC), EndTime: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
		},
		Rotation: RotationWeekly,
	}
	_ = e.AddSchedule(schedule)

	// Wednesday (Jan 3, 2024) - should be carol
	at := time.Date(2024, 1, 3, 12, 0, 0, 0, time.UTC)
	entry := e.GetOnCall("sched-weekly", at)
	if entry == nil {
		t.Fatal("expected on-call entry on Wednesday")
	}
	if entry.UserID != "carol" {
		t.Errorf("expected carol on Wednesday, got %s", entry.UserID)
	}

	// Saturday (Jan 6, 2024) - should be dave
	at = time.Date(2024, 1, 6, 12, 0, 0, 0, time.UTC)
	entry = e.GetOnCall("sched-weekly", at)
	if entry == nil {
		t.Fatal("expected on-call entry on Saturday")
	}
	if entry.UserID != "dave" {
		t.Errorf("expected dave on Saturday, got %s", entry.UserID)
	}
}

// TestGetOnCallForTenant_DeterministicAcrossSchedules 钉住同租户多排班时的确定性：
// map 遍历顺序随机，旧实现同一查询可能返回不同排班的在班人；
// 修法为按排班 ID 升序访问，取最小 ID 的活动条目。
func TestGetOnCallForTenant_DeterministicAcrossSchedules(t *testing.T) {
	e := NewEscalator()
	mkSchedule := func(id string) *OnCallSchedule {
		return &OnCallSchedule{
			ID:       id,
			Name:     "sched " + id,
			TenantID: "tenant-1",
			Entries: []OnCallEntry{
				{UserID: "user-" + id, StartTime: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), EndTime: time.Date(2024, 1, 1, 23, 59, 59, 0, time.UTC)},
			},
			Rotation: RotationDaily,
		}
	}
	// 注册顺序与 ID 字典序刻意相反，排除「碰巧按插入序」的假绿。
	for _, id := range []string{"sched-b", "sched-a", "sched-c"} {
		if err := e.AddSchedule(mkSchedule(id)); err != nil {
			t.Fatalf("AddSchedule(%s): %v", id, err)
		}
	}
	// 他租户排班不应参与判定。
	other := mkSchedule("sched-0")
	other.TenantID = "tenant-2"
	if err := e.AddSchedule(other); err != nil {
		t.Fatalf("AddSchedule(sched-0): %v", err)
	}

	at := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 20; i++ {
		entry := e.GetOnCallForTenant("tenant-1", at)
		if entry == nil {
			t.Fatal("同租户三排班均活动，应返回在班条目")
		}
		if entry.UserID != "user-sched-a" {
			t.Fatalf("第 %d 次查询 UserID = %q，期望最小 ID 排班 sched-a 的 user-sched-a", i, entry.UserID)
		}
	}

	// 最小 ID 排班无活动条目（被删）时，结果应落到次小 ID 排班。
	if deleted := e.DeleteSchedule("sched-a"); !deleted {
		t.Fatal("DeleteSchedule(sched-a) = false，期望 true")
	}
	entry := e.GetOnCallForTenant("tenant-1", at)
	if entry == nil || entry.UserID != "user-sched-b" {
		t.Fatalf("删除 sched-a 后应返回 sched-b 的在班条目，得到 %+v", entry)
	}
}

func TestEscalatorDeletePolicy(t *testing.T) {
	e := NewEscalator()
	_ = e.AddPolicy(&EscalationPolicy{ID: "p1", Enabled: true})

	if !e.DeletePolicy("p1") {
		t.Error("expected DeletePolicy to return true")
	}
	if e.GetPolicy("p1") != nil {
		t.Error("expected policy to be deleted")
	}
	if e.DeletePolicy("p1") {
		t.Error("expected DeletePolicy to return false for non-existent policy")
	}
}

func TestEscalatorDeleteSchedule(t *testing.T) {
	e := NewEscalator()
	_ = e.AddSchedule(&OnCallSchedule{ID: "s1", Rotation: RotationDaily})

	if !e.DeleteSchedule("s1") {
		t.Error("expected DeleteSchedule to return true")
	}
	if e.GetSchedule("s1") != nil {
		t.Error("expected schedule to be deleted")
	}
	if e.DeleteSchedule("s1") {
		t.Error("expected DeleteSchedule to return false for non-existent schedule")
	}
}

func TestListActiveEscalations(t *testing.T) {
	e := NewEscalator()
	policy := &EscalationPolicy{
		ID:      "policy-1",
		Levels:  []EscalationLevel{{Level: 0, Timeout: 0, Channels: []string{"email"}}},
		Enabled: true,
	}
	_ = e.AddPolicy(policy)

	_, _ = e.StartEscalation("alert-1", "policy-1")
	_, _ = e.StartEscalation("alert-2", "policy-1")
	_ = e.Resolve("alert-1")

	active := e.ListActiveEscalations()
	if len(active) != 1 {
		t.Errorf("expected 1 active escalation, got %d", len(active))
	}
	if active[0].AlertID != "alert-2" {
		t.Errorf("expected active escalation for alert-2, got %s", active[0].AlertID)
	}
}

func TestEscalatorStartDisabledPolicy(t *testing.T) {
	e := NewEscalator()
	policy := &EscalationPolicy{
		ID:      "policy-1",
		Levels:  []EscalationLevel{{Level: 0, Timeout: 0, Channels: []string{"email"}}},
		Enabled: false,
	}
	_ = e.AddPolicy(policy)

	_, err := e.StartEscalation("alert-1", "policy-1")
	if err == nil {
		t.Error("expected error starting escalation with disabled policy")
	}
}

func TestEscalatorAcknowledgeNotFound(t *testing.T) {
	e := NewEscalator()
	err := e.Acknowledge("nonexistent")
	if err == nil {
		t.Error("expected error acknowledging non-existent escalation")
	}
}

func TestEscalatorResolveNotFound(t *testing.T) {
	e := NewEscalator()
	err := e.Resolve("nonexistent")
	if err == nil {
		t.Error("expected error resolving non-existent escalation")
	}
}

// TestStartForAlertSinglePolicy 钉住生产入口：告警触发时按租户唯一启用策略进入
// 升级状态机（修前 StartEscalation 全仓零调用，escalations 恒空、后台循环空转）。
func TestStartForAlertSinglePolicy(t *testing.T) {
	e := NewEscalator()
	_ = e.AddPolicy(&EscalationPolicy{
		ID: "p1", TenantID: "tenant-1", Enabled: true,
		Levels: []EscalationLevel{{Level: 0, Timeout: time.Minute, Channels: []string{"pagerduty"}}},
	})

	started, err := e.StartForAlert("tenant-1", "alert-1")
	if err != nil {
		t.Fatalf("StartForAlert failed: %v", err)
	}
	if !started {
		t.Fatal("启用策略下应启动升级，却返回未启动")
	}
	active := e.ListActiveEscalations()
	if len(active) != 1 {
		t.Fatalf("应有 1 条进行中升级，实际 %d", len(active))
	}
	if active[0].AlertID != "alert-1" || active[0].PolicyID != "p1" {
		t.Fatalf("升级状态归属不对：%+v", active[0])
	}
}

// TestStartForAlertIdempotent 钉住幂等：同一告警重复触发不得重置/新增升级。
func TestStartForAlertIdempotent(t *testing.T) {
	e := NewEscalator()
	_ = e.AddPolicy(&EscalationPolicy{ID: "p1", TenantID: "tenant-1", Enabled: true,
		Levels: []EscalationLevel{{Level: 0, Timeout: time.Minute}}})

	for i := 0; i < 3; i++ {
		if started, err := e.StartForAlert("tenant-1", "alert-1"); err != nil || !started {
			t.Fatalf("第 %d 次 StartForAlert 应幂等启动：started=%v err=%v", i+1, started, err)
		}
	}
	if n := len(e.ListActiveEscalations()); n != 1 {
		t.Fatalf("重复触发只应有 1 条升级，实际 %d", n)
	}
}

// TestStartForAlertNoEnabledPolicy 钉住：租户无启用策略时不算错误，也不启动。
func TestStartForAlertNoEnabledPolicy(t *testing.T) {
	e := NewEscalator()
	// 仅有别的租户、或已禁用的策略——都不应被选中。
	_ = e.AddPolicy(&EscalationPolicy{ID: "other", TenantID: "tenant-2", Enabled: true})
	_ = e.AddPolicy(&EscalationPolicy{ID: "disabled", TenantID: "tenant-1", Enabled: false})

	started, err := e.StartForAlert("tenant-1", "alert-1")
	if err != nil {
		t.Fatalf("无启用策略不应报错：%v", err)
	}
	if started {
		t.Fatal("无启用策略不应启动升级")
	}
	if n := len(e.ListActiveEscalations()); n != 0 {
		t.Fatalf("不应有进行中升级，实际 %d", n)
	}
}

// TestStartForAlertAmbiguousPolicies 钉住：同租户多启用策略时拒绝臆测，返回错误。
func TestStartForAlertAmbiguousPolicies(t *testing.T) {
	e := NewEscalator()
	_ = e.AddPolicy(&EscalationPolicy{ID: "p1", TenantID: "tenant-1", Enabled: true})
	_ = e.AddPolicy(&EscalationPolicy{ID: "p2", TenantID: "tenant-1", Enabled: true})

	started, err := e.StartForAlert("tenant-1", "alert-1")
	if err == nil {
		t.Fatal("多启用策略属歧义，应返回错误而不是静默选一个")
	}
	if started {
		t.Fatal("歧义时不应启动任何升级")
	}
	if n := len(e.ListActiveEscalations()); n != 0 {
		t.Fatalf("歧义时不应留下升级状态，实际 %d", n)
	}
}
