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
- [x] **No-Go / 顺延** —— staging 复核环境 / P5 基线 / 签字未就绪：按 D-2（A）**顺延** 12-29 窗口（不硬切、不跳步、不先删）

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

## 五、2026-12-29 后补充：正式判定与本地 kind 演练结论（kilo，2027-01-02）

- **正式判定：No-Go / 顺延**（按 D-2=A，未硬切、未跳步、未先删；12-29 50% 窗口顺延已由 `TD-60-cutover-schedule.md` 的 D-4 记录）。
- **仍缺（未闭合）**：staging 切流复核环境（#153 OPEN，无长期在线预发机/namespace）、P5 正式七日基线（无看板回溯数据）、三方签收（未发生）。
- **本地 kind staging 演练（2026-12-29 ~ 12-30，2027-01-02 清理，只作演练/不作正式证据）**：
  - 单节点 `kind-opsmesh-staging`：controlplane（MySQL store + device proxy 开启）、device-svc（MySQL store，「MySQL store 已启用」）、mysql:8、redis:7 均 1/1 Running；`smoke-device-realstack.sh` PASS=39 FAIL=0（PR #375）
  - 影子读对账演练：列表/详情 200 一致、字段键一致、404 文案一致（`docs/projects/evidence/device-shadow-read-2026-12-29/`）；**发现**：两侧 `devices` 表 schema 不兼容（需 schema 适配或确认独立库方案）
  - P5 采集演练：`p5-device-baseline-snapshot.sh` 697 行（12-29 05:03Z ~ 12-30 20:57Z，两次 Docker 重启造成断档）；**仅作演练原始样本，不作正式 P5 证据**
  - 宿主/Docker 重启后 kind apiserver 两次失效（EOF/证书校验失败）；2027-01-02 停止采样并删除集群
- **待项目 owner**：☐ 顺延（默认，已按 D-2=A 勾选 No-Go）／☐ 书面豁免 P5 或认可本机演练环境——注明理由并填上方补充记录
- **域 owner（device）/ 执行 owner（kilo）**：本地判据 GO；正式 GO 不成立 → 按 D-2=A **顺延**（确认日期 2027-01-02）
