# S7 ABAC kill-switch 本地缩比预演（2026-12-23）

> 定位：这是 **S7 / D7 kill-switch 演练的本地缩比预演（rehearsal）**，用于验证机制与计时路径；
> **不替代** staging 12 台真设备 + 真实配置下发通道 + 逐设备恢复记录的正式验收
> （要求见 `docs/abac-soak-s0-2026-11-19.md` §6 第 6 条：TTR ≤5 min，包括 config delivery 与 agent restart）。

## 范围与机制

- 机制来源：`internal/agent/abac_device_guard.go` 的 `DeviceGuard` + `ABACDeviceMode=enforce`
  + 签名策略包（deny `agent-1 / dev-1 / task:execute`）。
- 预演设备数：3 个独立 guard 实例（模拟 3 台设备；非 12 台 staging）。
- 阶段 1：所有设备在 `enforce` + deny 策略下评估 `task:execute` → 必须 `Allowed=false / Enforced=true / Marker=device`。
- 阶段 2（模拟配置下发 + agent 重启）：每台设备以 `ABACDeviceKillSwitch=true` 重建 guard
  （等价于新一轮配置投递 + 进程重启）→ 首次 `task:execute` 必须 `Allowed=true / Enforced=false / Marker=bypass`；
  逐设备记录 TTR（重建 guard → 放行），预算 5 分钟。
- 生产可用的 kill-switch 杠杆（正式演练时使用）：
  agent 侧 `--abac-device-kill-switch` / `OPSMESH_ABAC_DEVICE_KILL_SWITCH`（一键全局 bypass）、
  `--abac-device-disabled-ids`（per-device bypass）、`--abac-device-mode=off|shadow|enforce`；
  controlplane 侧 `--abac-enforce` / `--abac-enforce-preset` 白名单（默认空 = 不强制，即全局 kill switch）。
  注意：这些配置经环境变量/参数下发时，**生效需要 agent 重启**，TTR 实际由「投递 + 重启 + 首次评估」构成。

## 执行与结果

```bash
go test ./internal/agent/ -run TestKillSwitchScaledDrill -count=1 -v
```

```
=== RUN   TestKillSwitchScaledDrill
    abac_killswitch_drill_test.go:51: kill-switch 恢复 device-1: TTR=1.0188ms
    abac_killswitch_drill_test.go:51: kill-switch 恢复 device-2: TTR=1.0687ms
    abac_killswitch_drill_test.go:51: kill-switch 恢复 device-3: TTR=1.0897ms
    abac_killswitch_drill_test.go:57: KILL-SWITCH DRILL SUMMARY: devices=3 max_ttr=1.0897ms total_ttr=3.1772ms budget=5m
--- PASS: TestKillSwitchScaledDrill (0.02s)
PASS
ok  	github.com/Levango7/OpsMesh/internal/agent	0.273s
```

| 指标 | 结果 |
|---|---|
| 设备数（缩比） | 3 |
| 阶段 1 阻断 | 3/3 enforced |
| 阶段 2 恢复 | 3/3 bypass |
| 逐设备 TTR | 1.0188ms / 1.0687ms / 1.0897ms |
| max TTR | 1.0897ms（预算 5min） |
| 总 TTR | 3.1772ms |

## 解读与缺口（诚实边界）

- 上述毫秒级 TTR 只覆盖「guard 重建 + 首次评估」的**机制路径**；不含真实配置投递延迟
  （SSH/编排/配置中心）、agent 进程启停时间与网络拉取策略包（bundle）耗时。
- 正式 D7 验收仍需：staging 12 台真设备、真实配置下发通道、真实 bundle/策略签名链路、
  逐设备恢复记录与 TTR ≤5 min 的端到端计时。
- 结论：**缩比预演 PASS**；正式 S7 演练按运维排期在 staging 执行。
