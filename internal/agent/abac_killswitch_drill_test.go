package agent

import (
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/config"
)

// TestKillSwitchScaledDrill 是 S7 kill-switch 演练的**本地缩比预演**（3 个模拟设备实例，
// 非 staging 12 台验收）：
//
//	Phase 1：3 个 enforce 设备在 deny-task 策略下评估 task:execute → 全部被阻断（enforced）。
//	Phase 2：模拟「配置下发 + agent 重启」——每个设备以 ABACDeviceKillSwitch=true 重建 guard
//	         （config 投递 + 进程重启的等价物）→ 首次 task:execute 立即 bypass 放行，
//	         记录逐设备 TTR 与总 TTR，预算 5 分钟。
//
// 正式 D7 验收仍要求 staging 12 台真设备 + 真实配置投递通道与逐设备恢复记录；
// 本预演只证明 kill-switch 机制与计时路径。
func TestKillSwitchScaledDrill(t *testing.T) {
	const devices = 3

	// Phase 1: enforce + deny → 全部阻断
	guards := make([]*DeviceGuard, devices)
	for i := 0; i < devices; i++ {
		g, _, _ := newDeviceGuardFixture(t, config.ABACDeviceModeEnforce, denyTaskPolicy(), nil)
		got := g.Decide("task:execute", taskResource())
		if got.Allowed || !got.Enforced || got.Marker != DeviceMarkerDevice {
			t.Fatalf("device-%d phase1 应 enforce 阻断，got %+v", i+1, got)
		}
		guards[i] = g
	}

	// Phase 2: 模拟 kill-switch 配置下发 + 重启（重建 guard）→ bypass 放行，记录逐设备 TTR
	var maxTTR time.Duration
	flipStart := time.Now()
	for i := 0; i < devices; i++ {
		t0 := time.Now()
		g, _, _ := newDeviceGuardFixture(t, config.ABACDeviceModeEnforce, denyTaskPolicy(), func(c *config.Config) {
			c.ABACDeviceKillSwitch = true
		})
		_ = guards[i] // 旧 guard 丢弃 = 进程重启的等价物
		got := g.Decide("task:execute", taskResource())
		if !got.Allowed || got.Enforced || got.Marker != DeviceMarkerBypass {
			t.Fatalf("device-%d kill-switch 后应 bypass 放行，got %+v", i+1, got)
		}
		ttr := time.Since(t0)
		if ttr > maxTTR {
			maxTTR = ttr
		}
		t.Logf("kill-switch 恢复 device-%d: TTR=%s", i+1, ttr)
	}
	total := time.Since(flipStart)
	if maxTTR > 5*time.Minute {
		t.Fatalf("kill-switch TTR 超过 5 分钟预算: %s", maxTTR)
	}
	t.Logf("KILL-SWITCH DRILL SUMMARY: devices=%d max_ttr=%s total_ttr=%s budget=5m", devices, maxTTR, total)
}
