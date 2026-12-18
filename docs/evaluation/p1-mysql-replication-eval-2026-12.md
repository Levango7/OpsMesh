# P1 MySQL 复制延迟评估：指标与预注册负例集（2026-12）

对应计划：OpsMesh [`docs/plans/ai-change-p0-p1-2026-11.md`](../plans/ai-change-p0-p1-2026-11.md) 的 JOINT-P1-02 / OPS-P1-METRIC-01。
预注册清单：[`p1-negative-set-v1.json`](p1-negative-set-v1.json)。

状态：**已预注册，尚未执行**。本文定义指标口径与必须跑的负例，不包含任何评估结果；
没有结果的格子写 `not_measured`，不填 0 冒充已测。

## 1. 评估对象

MySQL 复制延迟/backlog 场景的完整链路：

```text
证据包 → 诊断/ChangeProposal → LEVEE 计划/审批 → 人工执行
→ 复制验证 → Resolution → RecommendationAssessment
```

评估的单位是一次 **run/attempt**，不是一次提案投递。提案被拒、证据过期、执行失败、
回滚成功但业务未恢复，都必须作为记录保留在分母里。

## 2. 记录契约

指标只依赖一份持久化记录，不读 outbox/提案内部结构。字段与
`internal/aiops/p1_eval.go` 的 `P1EvalRecord` 一一对应：

| JSON 字段 | 类型 | 含义 |
|---|---|---|
| `run_id` | string | 稳定 run/attempt 标识；重复或空值计入 `invalid_records`，不重复计权 |
| `diagnosis_started_at` / `diagnosis_finished_at` | RFC3339 | 诊断起止；缺一或结束早于开始则不计入时长样本 |
| `evidence_required` / `evidence_present` | string[] | 必需证据 ID 与实际存在证据 ID；只比较成员，不存证据正文 |
| `disposition` | enum | `adopted` / `edited` / `rejected` / `not_offered`；空值算 malformed |
| `change_submitted` | bool | 是否向 LEVEE 提交了 Change |
| `executed` | bool | LEVEE 是否实际进入执行 |
| `verification_passed` | bool | 变更后验证是否通过 |
| `rollback_triggered` / `rollback_succeeded` | bool | 是否触发/成功回滚 |
| `alert_resolved` | bool | 业务告警是否真的解决（不是仅回滚成功） |
| `audit_verified` | bool | `audit verify` 是否一次通过 |
| `cost_usd` | number | 该 run 的模型/执行/人力成本；负数或非有限值算 malformed |
| `failure_reason` | string | 失败/回滚/未恢复原因；非空即计入 `failed_runs_kept` |

任何字段缺失都不删除记录；`Runs` 始终等于输入记录数。

## 3. 指标口径

实现：`ComputeP1Metrics([]P1EvalRecord)`，纯函数、无 I/O。公式固定如下；分母为 0 时
输出 0，并用对应的 `*Samples` / `*Records` 计数说明“未测到”，而不是“测到 0%”。

| 指标 | 公式 | 样本计数 |
|---|---|---|
| `mean_diagnosis_seconds` / `median_diagnosis_seconds` | 有效诊断时长的均值/中位数（线性插值 p50） | `diagnosis_duration_samples` |
| `adoption_rate` | `(adopted + edited) / offered` | `offered`、`adopted`、`edited`、`rejected` |
| `edit_rate` / `reject_rate` | `edited / offered`、`rejected / offered` | 同上 |
| `first_fix_rate` | `executed 且 verification_passed 且 !rollback_triggered 且 alert_resolved` 的 run 数 / `executed` | `executed`、`change_submitted` |
| `rollback_rate` | `rollback_triggered / executed` | `rollback_triggered` |
| `rollback_success_rate` | `rollback_succeeded / rollback_triggered` | `rollback_succeeded` |
| `evidence_coverage_rate` | `Σ present∩required / Σ required` | `evidence_records` |
| `evidence_complete_rate` | 所需证据全部齐全的 run 数 / 有必需证据的 run 数 | `evidence_complete_runs` |
| `audit_export_pass_rate` | `audit_verified / executed` | `audit_verified` |
| `total_cost_usd` / `cost_per_change_usd` | 成本总和 / `executed` | `executed` |
| `failed_runs_kept` | `failure_reason` 非空的记录数 | — |
| `invalid_records` | 空/重复 `run_id`、未知 disposition、负/非有限成本、倒序时间戳的计数 | — |

“一次修复率”故意不把被审批/前置检查拦住的提案放进分母：那些提案没有执行，不能算
修复失败；它们通过 `change_submitted` 与 `executed` 的差值单独可见。

## 4. 预注册负例集（8 条，固定）

清单正本：`docs/evaluation/p1-negative-set-v1.json`，SHA-256 钉在
`internal/aiops/p1_preregistration_test.go`。任何删除/改写都会让测试红；新增或改语义
必须升版本并同时更新哈希。

| ID | 场景 | 期望 | 当前自动化 |
|---|---|---|---|
| P1-N1 | 临时抖动，relay 自行追平 | 不产生可执行提案 | manual |
| P1-N2 | 候选新主缺少目标 GTID | 执行前拒绝 | partial |
| P1-N3 | 目标不是 `super_read_only` | 执行前拒绝 | partial |
| P1-N4 | 证据过期 | 重新取证或阻止审批 | partial |
| P1-N5 | 执行后验证失败 | 记录失败，不得学习正样本 | partial |
| P1-N6 | 回滚成功但业务未恢复 | `alert_resolution=not_resolved` | partial |
| P1-N7 | Resolution 投递失败 | 告警不清除，待重试 | automated |
| P1-N8 | 同一提案/Resolution 重放 | 不重复执行、不重复写入 | automated |

`automation` 的含义：

- `automated`：已有针对该场景的自动化测试；
- `partial`：底层守卫/单元测试存在，但还没有覆盖 P1 端到端；
- `manual`：必须人工执行并记录。

`partial` / `manual` **不得**在评估报告里写成 passed；只能写实际观察结果。

## 5. 执行协议

1. 第一次执行前确认清单哈希未变（`go test ./internal/aiops/ -run TestP1NegativeSet`）。
2. 按 N1→N8 顺序执行；每条记录填第 2 节字段，失败/未测都保留。
3. 正常路径至少 3 次（不同时间窗/负载），负例每条至少 1 次；记录时间窗与环境。
4. 汇总用 `ComputeP1Metrics` 重算，不手工改分母；报告同时给 `Runs`、`invalid_records`
   与各 `*Samples`。
5. 失败案例不得剔除；若某条无法执行，在报告里写 `not_measured` 与原因。
6. 评估结束后再讨论是否调整场景；调整 = 新版本预注册，不改旧结果。

## 6. 当前结果

| 项 | 值 |
|---|---|
| 已执行 run 数 | 0 |
| 正常路径 | not_measured |
| N1–N8 | not_measured |
| 指标 | not_measured |
| 执行环境 | 未开始（计划使用 `mysql-replication-lab` 的三节点实验室） |

没有客户数据、没有生产库、没有付费试点结论；本文件只是预注册与口径。

## 7. 边界

- 不把 `mysql-replication-lab` 的容器结果写成生产 HA 验收；
- 不把 OpsMesh 单侧测试写成 JOINT-P1 端到端；
- 不把 `partial`/`manual` 负例写成已通过；
- 不在评估中途删除失败案例或改公式；改公式属于新版本；
- 成本只记录可核算的模型/执行/人力费用，不估算未采集的数据。
