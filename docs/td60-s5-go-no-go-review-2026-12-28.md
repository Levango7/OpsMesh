# S5 device Go/No-Go：2026-12-28 独立证据复核（assurance-audit）

- 复核线：assurance-audit（owner 2026-12-28 指派，独立复核，不替代 owner / 域 owner / 观察员 / 门禁签字）
- 复核基线：`main@34323de0`，2026-12-28 12:10–12:30（+08）本机**现跑**（不是抄 12-25/26/27 的历史数字）
- 依据：`docs/projects/TD-60-cutover-schedule.md` §3 / S5、`docs/td60-device-cutover-runbook.md` §6、
  `docs/projects/owner-decisions-2026-12-17.md` D-2
- **结论**：本地机制面证据 **可复现 → 本地材料 GO**；但 **S5 正式的 Go/No-Go 尚不能宣布 GO**——
  三方签字、staging 复核/真栈、P5 七日基线、观察窗/影子读对账仍未见归档。按 owner **D-2（A）**：
  staging 环境就绪 + 三方签字是硬前置；**未就绪即顺延（12-29 不切）**。

## 一、今天独立复跑（本机现跑结果）

| 项 | 命令（workdir 仓库根） | 2026-12-28 实测 | 判定 |
|---|---|---|---|
| P1 一致性门禁 | `python scripts/td60-consistency.py --baseline scripts/td60-consistency-baseline.json` | `TD60 domains=3 surfaces=102 p0=0 p1=0 p2=0`，rc=0；stderr: `stale baseline entries (no current divergence): 1`（12-27 已记录的同一条 stale warning，不阻塞） | ✅ |
| P2 D-1/D-2/D-3 契约 | `go test ./services/device-svc/internal/http/... -run 'TestTD60D[123]' -count=1 -v` | 3 个测试函数 PASS（含 4 子用例）：`TestTD60D1_DeviceListFieldContract` / `TestTD60D2_DeviceDetailFieldContract` / `TestTD60D3_DeviceSystemEndpoint`；`ok … 0.182s` | ✅ |
| P3 device 切流冒烟 | `bash deploy/scripts/smoke-device-cutover.sh` | `PASS=30 FAIL=0`，rc=0 | ✅（**memory 形态**，非真栈） |
| P4 回退演练 | `bash deploy/scripts/smoke-device-rollback.sh` | `PASS=6 FAIL=0 ROLLBACK_MS=21082`（21.082s ≤ 5min 门槛），rc=0 | ✅（本次实测；12-27 为 20.340s，波动正常） |
| P9 federation 下沉 | `go test ./services/device-svc/internal/http/... -run 'TestFederationForwardDeviceOp' -count=1` + `go test ./internal/controlplane -run 'TestFederationDeviceDelegateTarget_GatedByEnv\|TestDelegateFederationDeviceOp_SignsAndRelays' -count=1` | 两条命令均 `ok` | ✅ |
| 旁证：D-1 代理单测 | `go test ./internal/controlplane -run 'TestBatchProxy\|…\|TestMergeBatchExecItems' -count=1` | `ok … 0.903s` | ✅（不属 S5 判据，顺带确认） |
| 端口收尾 | `19700/19701/19780/19781/19782` 无 LISTEN | 无残留 | ✅ |

补充说明：
- 上述跑完后仓库**跟踪文件**无改动（仅本复核新增该文档与 `docs/CLAIMS.md` 的 CLAIM 行）；
  smoke 的二进制/日志在临时目录，脚本自行清理进程。
- 我的 ROLLBACK_MS 与 12-27 记录（20.340s）相差 ~0.7s，属机器噪声；四天记录 19.668→20.281→20.340→21.082s，都远低 5min。
- P1 的 `stale baseline entries: 1` 与 12-27 记录一致（`suppressed 19 known`）；12-27 结论「不阻塞」。

## 二、对照 §3 / S5 检查单：哪些还没齐（不进 GO 结论）

| 项 | 现状（截至 12-28 12:30 文档/仓库证据） | 状态 |
|---|---|---|
| P3 **真栈**（MySQL 8 + Redis 7）device 等价冒烟 | `smoke-device-cutover.sh` 是 **memory** 形态；runbook §6 自述「真栈口径由 staging 复核」。仓库内没有 device 的 MySQL+Redis 真栈 smoke 归档，本轮也未起真栈。 | ⚠️ 未闭合（外部 staging 复核） |
| P5 七日基线（5xx 率 / p99 / 核心动作成功率 / 429 / leader 数 / stale task / batch 计数） | 在 `docs/` 与仓库内**未找到** device 域的 7 个自然日基线快照 / CSV / 看板导出（`td60-device-cutover-runbook.md` §6 S5 表也未列 P5）。责任：观察员（SRE=qoder）。 | ❌ 未见归档 |
| S5 三方签字（项目 owner / 执行 owner / 观察员 / 门禁 owner 按 §8 分离角色） | 截止 12-28 12:30，main 最新提交仍为凌晨的 doc 收口；schedule/runbook 仍写「待 staging/owner」「仍待外部：12-28 S5 device Go/No-Go 三方签字」；未见 12-28 的签字记录 | ❌ 未完成 |
| staging 复核环境 + 观察窗 / 影子读对账 | 12-27 记录「仍待外部」；今日无新证据 | ❌ 未就绪 |
| P10 开关方向 / P11 变更记录模板 | runbook §1 与 §5 有文字与模板（本地可见）；实际切流时仍须执行记录 | ✅（文字）/ 待执行 |
| P7/P8 | auth/task 专属，device S5 不适用 | n/a |

## 三、结论与建议

1. **本地材料 GO（可复现）**：P1、P2、P3（memory）、P4、P9 今天在 `main@34323de0` 全部现跑通过；
   与 12-27 记录一致（数字噪声级别差异）。这份复核可作为 12-28 签字的旁证/抽查记录。
2. **正式 Go/No-Go 仍待外部**：staging 复核（真栈）、P5 七日基线、三方签字、观察窗/影子读对账未见归档。
   按 owner D-2（A）：**这些是硬前置；未就绪就顺延**——不要用「本地复跑全绿」替代 staging 签收；
   今天若签不下，**12-29 的 50% 窗口不切**（不硬切、不跳步、不先删）。
3. 若今天仍要签，建议把以下补进签字记录后再落盘：
   - 本次独立复跑的 4 条数字（consistency p0=0；D1/D2/D3 3/3 PASS；cutover 30/0；rollback 6/0 21.082s）+ 本文件路径；
   - P5 的归档位置（7 日基线快照）或「经 owner 决定豁免并记明理由」；
   - staging 复核环境名称/访问证据、观察窗与影子读对账结果；
   - 签字人（项目 owner、执行 owner、观察员、门禁 owner）与时间。
4. 本复核不替代签字：assurance-audit 没有签字权；此文件只是独立证据复核与缺项清单。
