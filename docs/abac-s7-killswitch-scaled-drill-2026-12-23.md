# S7 kill-switch 单测级回归（**非 D7 验收证据**，2026-12-23）

> **定位修正（2026-12-23 复盘）**：本文件记录的是 **unit-level 回归**——把既有
> `TestDeviceGuard_KillSwitchBypassesEnforce` 扩成 3 个设备循环 + 计时；毫秒级 TTR 不含配置投递、
> agent 进程重启、bundle 拉取，**不作为 S7/D7 验收证据**。D7 正式验收要求见
> `docs/abac-soak-s0-2026-11-19.md` §6 第 6 条：staging 12 台真设备 + 真实 config delivery +
> agent restart + 逐设备恢复记录，TTR ≤5 min。

## 内容（回归测试）

- 机制来源：`internal/agent/abac_device_guard.go` 的 `DeviceGuard` + `ABACDeviceMode=enforce`
  + 签名策略包（deny `agent-1 / dev-1 / task:execute`）。
- 阶段 1：3 个独立 guard 实例在 enforce + deny 策略下评估 `task:execute` → 必须
  `Allowed=false / Enforced=true / Marker=device`。
- 阶段 2：以 `ABACDeviceKillSwitch=true` 重建 guard（等价 guard 重建，非真实进程重启/配置投递）
  → 首次 `task:execute` 必须 `Allowed=true / Enforced=false / Marker=bypass`。
- 生产可用的 kill-switch 杠杆（正式演练时使用）：agent 侧 `--abac-device-kill-switch` /
  `OPSMESH_ABAC_DEVICE_KILL_SWITCH`、`--abac-device-disabled-ids`、`--abac-device-mode=off|shadow|enforce`；
  controlplane 侧 `--abac-enforce` / `--abac-enforce-preset`。

## 执行与结果（回归）

```bash
go test ./internal/agent/ -run TestKillSwitchScaledDrill -count=1 -v
```

```
    abac_killswitch_drill_test.go:51: kill-switch 恢复 device-1: TTR=1.0188ms
    abac_killswitch_drill_test.go:51: kill-switch 恢复 device-2: TTR=1.0687ms
    abac_killswitch_drill_test.go:51: kill-switch 恢复 device-3: TTR=1.0897ms
    abac_killswitch_drill_test.go:57: KILL-SWITCH DRILL SUMMARY: devices=3 max_ttr=1.0897ms total_ttr=3.1772ms budget=5m
--- PASS: TestKillSwitchScaledDrill (0.02s)
```

| 指标 | 结果 |
|---|---|
| 设备数（模拟） | 3（复用同一 fixture，同 deviceID/agentID，非差异化多设备） |
| 阶段 1 阻断 | 3/3 enforced |
| 阶段 2 恢复 | 3/3 bypass |
| max TTR | 1.0897ms（仅 guard 重建 + 首评；与 5min 端到端预算不可比） |

## 缺口与后续

- 正式 D7 验收待 staging：12 台真设备、真实配置下发通道、真实 bundle/策略签名链路、agent 进程重启计时、
  逐设备恢复记录。
- 若需本地真预演：按 S0 配方起 2–3 个真 agent 进程 + 真 controlplane/MySQL/Redis（`--session-store=redis://…`）
  + Ed25519 签名 bundle + `OPSMESH_ABAC_DEVICE_KILL_SWITCH` 改 env 重启 + 真实计时；ms 级回归不能替代。
