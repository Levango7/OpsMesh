# S5 device Go/No-Go 签字记录 — 2026-12-28

- **依据**：`docs/td60-device-cutover-runbook.md` §6、`docs/projects/TD-60-cutover-schedule.md` §3 / §8、`docs/projects/owner-decisions-2026-12-17.md` D-2（A）
- **复核基线**：`main@34323de0`（2026-12-28 本地复跑：kilo + assurance-audit 独立复核）
- **独立复核**：`docs/td60-s5-go-no-go-review-2026-12-28.md`（assurance-audit，不替代签字）
- **角色（§8）**：项目 owner = 用户；域 owner（device）= kilo；执行 owner（开发）= kilo；观察员（SRE）= qoder；回退执行人 = ZCode；门禁 owner = ZCode

## 一、本地判据（2026-12-28 现跑）

| 判据 | 证据 | 结果 |
|---|---|---|
| P1 一致性门禁 | `td60-consistency.py --baseline scripts/td60-consistency-baseline.json` → `domains=3 surfaces=102 p0=0 p1=0 p2=0`（suppressed 19 known） | ✅ |
| P2 契约 (D-1/D-2/D-3) | `go test ./services/device-svc/internal/http -run 'TestTD60D[123]' -count=1 -v` → 3 个测试函数 PASS（4 子用例） | ✅ |
| P3 device 切流冒烟 | `smoke-device-cutover.sh` → PASS=30 FAIL=0（memory 形态） | ✅ |
| P4 回退演练 | `smoke-device-rollback.sh` → PASS=6 FAIL=0，ROLLBACK_MS=20299（20.299s ≤ 5min）；assurance 独立复跑 21.082s | ✅ |
| P9 federation 下沉 | 双端单测 `TestFederationForwardDeviceOp` / `TestFederationDeviceDelegateTarget_*` / `TestDelegateFederationDeviceOp_*` ok | ✅ |
| 环境收尾 | 端口 19700/19701/19780/19781/19782 无残留；仓库无改动 | ✅ |

## 二、外部/待补项（D-2=A 硬前置，未就绪即顺延）

| 项 | 现状 | 状态 |
|---|---|---|
| P3 真栈（MySQL 8 + Redis 7）device 等价冒烟 | `deploy/scripts/smoke-device-realstack.sh` → **PASS=39 FAIL=0，耗时 135s**（2026-12-29 本地复跑，main@90109b79：MySQL 8 + Redis 7 容器、device-svc `DEVICE_SVC_STORE_TYPE=sql` 日志「MySQL store 已启用」、MySQL devices 表落地行、重启 device-svc 后列表/详情仍可读、机制面/契约断言全过） | ✅ |
| P5 七日基线（5xx / p99 / 核心成功率 / 429 / leader / stale task / batch 计数） | 仓库未找到 device 域 7 日基线快照/导出；责任：观察员（qoder）。采集/演练材料已备：`deploy/scripts/p5-device-baseline-snapshot.sh` + `docs/projects/p5-device-baseline-and-shadow-read-plan.md`；数据仍需 staging/看板或 owner 豁免 | ❌ 未见归档（或由 owner 决定豁免并记明理由） |
| staging 复核环境 + 观察窗 / 影子读对账 | 无就绪记录（Issue #153 仍 OPEN）。采集/演练材料已备：`deploy/scripts/p5-device-baseline-snapshot.sh` + `docs/projects/p5-device-baseline-and-shadow-read-plan.md`；数据仍需 staging/看板或 owner 豁免 | ❌ 未就绪 |
| 三方签收（域 owner + 观察员 + 回退执行人，`TD-60-cutover-schedule.md:361`） | 12-29 窗口前置，尚未发生 | ⏳ 待 12-29 窗口 |
| S5 签字 | 本文件即签字页 | ⏳ 待签署 |

## 三、决定（项目 owner 勾选一项）

- [ ] **GO** —— 本地判据 + staging 复核 + P5 基线 + 签字齐备：按排期进入 **12-29 50% device 切流窗口**（执行 `docs/td60-device-cutover-runbook.md` §2/§3；窗口前完成域 owner + 观察员 + 回退执行人三方签收）
- [ ] **No-Go / 顺延** —— staging 复核环境 / P5 基线 / 签字未就绪：按 D-2（A）**顺延** 12-29 窗口（不硬切、不跳步、不先删）

补充记录（若 GO 或豁免，必须填写）：
- staging 复核环境名称 / 访问证据：____________________
- P5 基线归档位置 / owner 豁免理由：____________________
- 观察窗 / 影子读对账结果：____________________

## 四、签字

| 角色 | 签字人 | 日期 | 签字 |
|---|---|---|---|
| 项目 owner | 用户 |  |  |
| 域 owner（device） | kilo |  |  |
| 执行 owner（开发） | kilo |  |  |
| 观察员（SRE） | qoder |  |  |
| 回退执行人 | ZCode |  |  |
| 一致性门禁 owner | ZCode |  |  |

> 注：`TD-60-cutover-schedule.md:361` 的三方签收 = 域 owner（kilo）+ 观察员（qoder）+ 回退执行人（ZCode），缺失任一方视为未签收，不得进入下一阶段。
