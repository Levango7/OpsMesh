# P1 MySQL 复制延迟评估：指标与预注册负例集（2026-12）

对应计划：OpsMesh [`docs/plans/ai-change-p0-p1-2026-11.md`](../plans/ai-change-p0-p1-2026-11.md) 的 JOINT-P1-02 / OPS-P1-METRIC-01。
预注册清单：[`p1-negative-set-v1.json`](p1-negative-set-v1.json)。

状态：**已预注册，已于 2026-12-19 UTC 在隔离三节点实验室完成首次执行**（结果见 §6，
原始记录/指标快照见 [`runs/2026-12-19/`](runs/2026-12-19/)）。没有执行的格子仍写
`not_measured`，不填 0 冒充已测。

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

| ID | 场景 | 期望 | 预注册时自动化（v1 冻结值） | 首次执行观察（2026-12-19） |
|---|---|---|---|---|
| P1-N1 | 临时抖动，relay 自行追平 | 不产生可执行提案 | manual | 422 `no pending backlog`，outbox 无新增 |
| P1-N2 | 候选新主缺少目标 GTID | 执行前拒绝 | partial | run failed，GTID 覆盖检查拒绝；C 仍指向 A |
| P1-N3 | 目标不是 `super_read_only` | 执行前拒绝 | partial | run failed，`super_read_only=1` 守卫拒绝；C 仍指向 A |
| P1-N4 | 证据过期 | 重新取证或阻止审批 | partial | 422 expired，outbox 无新增 |
| P1-N5 | 执行后验证失败 | 记录失败，不得学习正样本 | partial | 切换已执行（C 指向 B）但 IO 认证失败；resolution `final_state=failed`、`learning_eligible=false` |
| P1-N6 | 回滚成功但业务未恢复 | `alert_resolution=not_resolved` | partial | Resolution 持久化并回读：`rolled_back` / `not_resolved` / `learning_eligible=false` |
| P1-N7 | Resolution 投递失败 | 告警不清除，待重试 | automated | outbox 行 pending（有 last_error、OpsMesh 无 resolution），sweep 投递 1 行、二次 sweep 0 |
| P1-N8 | 同一提案/Resolution 重放 | 不重复执行、不重复写入 | automated | 两次 `/propose` 同一 proposal ID、outbox 1 行；N7 Resolution 重放 `duplicate=true` |

预注册文件 `p1-negative-set-v1.json` 与哈希均未修改；上表最后一列是执行结果，不回写
预注册的 `automation` 字段。

`automation` 的含义（预注册口径）：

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

## 6. 首次执行结果（2026-12-19 UTC）

- 时间窗：2026-12-19 19:52–20:00 UTC（本机 +08:00 为 2026-12-20 03:52–04:00）。
- 环境：WSL2 Ubuntu 24.04 LTS（kernel 6.18.58.1-microsoft-standard-WSL2）、Docker 29.1.3、
  `mysql:8.4` 三节点（A 主 / B 候选 / C 目标，GTID + 独立容器）、真实 OpsMesh 二进制
  （`--demo --aiops-enabled --aiops-model=lab`）、LEVEE 治理驱动（in-process 真实 L2：
  Create→Plan→两人审批→Apply→`mysql.replica_switch`→Resolution）。不使用 AWS，不接触生产或客户环境。
- 执行器：`scripts/drill/p1_eval_lab.py`（3 次正常路径 + P1-N1..N8 各 1 次，按预注册顺序执行），
  指标由 `go run ./scripts/drill/p1eval` 调 `internal/aiops.ComputeP1Metrics` 重算：
  `records.json` 11 条、`cases.json` 11 条、`metrics.json`（快照见
  [`runs/2026-12-19/`](runs/2026-12-19/)）。
- 预注册哈希校验：`go test ./internal/aiops/ -run TestP1NegativeSet` PASS。

### 6.1 指标（`ComputeP1Metrics(records)`，11 条记录）

| 指标 | 值 | 样本/计数 |
|---|---|---|
| `runs` / `invalid_records` | 11 / 0 | — |
| `failed_runs_kept` | 6 | N2、N3、N4、N5、N6、N7 的 `failure_reason` 非空 |
| `diagnosis_duration_samples` | 10 | mean 0.005s / median 0.004s（lab 的 `/propose` 请求往返；N6/N8 无诊断不采样） |
| `offered` / `adopted` / `edited` / `rejected` | 8 / 8 / 0 / 0 | `adoption_rate=1`、`edit_rate=0`、`reject_rate=0` |
| `change_submitted` / `executed` | 8 / 6 | normal×3 + N5 + N6 + N7；N2/N3 提交后被 LEVEE 拒绝（executed=false） |
| `alert_resolved` | 5 | normal×3 + N1（抖动自愈验证）+ N7（重试后证明） |
| `first_fix_rate` | 0.6667 (4/6) | 一次修复成功 = normal×3 + N7；N5/N6 留在分母 |
| `rollback_triggered` / `rollback_succeeded` | 1 / 1 | `rollback_rate=0.1667`、`rollback_success_rate=1` |
| `evidence_records` / `evidence_complete_runs` | 10 / 9 | `evidence_coverage_rate=0.9`、`evidence_complete_rate=0.9`（N4 证据过期计入缺证） |
| `audit_verified` | 5 | `audit_export_pass_rate=0.8333`（5/6 executed；N6 为 Resolution 契约检查、audit_verified=false） |
| `total_cost_usd` / `cost_per_change_usd` | 0 / 0 | lab 无付费模型/人力成本，不估算 |

### 6.2 记录口径说明（诚实边界）

- `diagnosis_*` = lab 中 `/propose` 请求发出到响应返回的实测往返（`--aiops-model=lab`，没有真实
  LLM 诊断耗时）；N6（Resolution 契约边界）与 N8（重放检查）无诊断，时间戳留零、不进入时长样本。
- `verification_passed` / `alert_resolved`：lab 里以真实 MySQL 观察为准——C 切换后跟随 B、且向 B
  写入一行能被 C 收到（正常路径、N7）；N1 以「积压自愈后 C 行数追平、IO/SQL=Yes、lag=0、
  `GTID_SUBSET=1`」为准。不把 LEVEE Resolution 的 `verification.status=unknown` 冒充 passed。
- `audit_verified` 取 Resolution 回读的 `audit.verified`（LEVEE 对审计哈希链的 Verify 结果）；
  N6 的 rolled_back Resolution 是验证 OpsMesh 契约的合成 LEVEE 形状负载，未跑 LEVEE 审计链，故为 false。
- **N6 边界**：`mysql.replica_switch` 不可逆（rollback draft 为 `MANUAL_ROLLBACK_REQUIRED`），
  lab 无法真实回滚拓扑。N6 在 OpsMesh Resolution 边界执行：POST 一份 `final_state=rolled_back`、
  `rollback.status=succeeded`、`alert_resolution=not_resolved` 的 v1 Resolution，验证 OpsMesh
  原样持久化且不提升为 resolved / learning_eligible（真实 HTTP + 持久化回读）。
- 成本记为 0：lab 未使用付费模型/人力，不做估算。

### 6.3 首次执行发现并修复的三个缺陷（修复后重跑通过）

1. **N1 自愈证据仍能生成可执行提案（OpsMesh）**：`SubmitRemediationProposal` 原先没有
   「健康/无积压」守卫，健康证据 + `replicaSwitch` 会得到 200 与高风险可执行提案。修复：
   `MySQLReplicationFacts.HealthyNoBacklog()`（IO/SQL=Yes、lag=0、`GTID_SUBSET(retrieved, executed)=true`）
   + `ErrReplicaSwitchNotNeeded` → HTTP 422；同时补齐 GTID 集合的多行续行解析与本地 GTID
   子集比较（`internal/aiops/gtid_set.go`）。
2. **Resolution 审计证据恒为未验证（LEVEE）**：gRPC 服务写入的 audit 行 `tenant_id` 为空，而
   `opsMeshAuditEvidence` 按租户过滤审计 → 首次运行全部 `audit.verified=false`、`record_hash`
   全零（尽管审计链实际已 Seal）。修复：`ChangeService.recordAudit` 写入时归属 run 的租户、
   缺省 `default`（与迁移回填口径一致）。
3. **`audit_export_pass_rate` 可超过 1（OpsMesh 指标实现）**：分子统计所有 `audit_verified=true`
   的记录，分母只数 `executed`；被拒但带失败 Resolution 的 N2/N3 把比率推到 7/6。修复：
   `audit_verified` 只在 `executed` 内计数（与 §3 公式一致）。修复前未发布任何已执行结果，
   不属于改已公布口径。

### 6.4 复现

在 WSL / GitHub-hosted Linux runner 上：

```bash
go build -o /tmp/opsmesh ./cmd/opsmesh
python3 scripts/drill/p1_eval_lab.py --work-dir /tmp/p1-eval-lab \
  --image mysql:8.4 --opsmesh-bin /tmp/opsmesh --levee-dir <LEVEE checkout> --normal-runs 3
go run ./scripts/drill/p1eval --records /tmp/p1-eval-lab/p1-eval/records.json \
  --out /tmp/p1-eval-lab/p1-eval/metrics.json
```

LEVEE 侧驱动需包含本批的 `LEVEE_LAB_EXPECT`（`completed` / `failure` / `resolution-outage`）
场景模式与结果回执。首次执行的脱敏快照保存在 [`runs/2026-12-19/`](runs/2026-12-19/)
（`records.json`、`cases.json`、`metrics.json`）。

也可用 GitHub Actions 手动工作流 **p1-eval-lab**（`.github/workflows/p1-eval-lab.yml`）运行：
`gh workflow run p1-eval-lab.yml`（可选输入 `mysql_image` / `levee_ref` / `normal_runs`），
artifact `p1-eval-lab-evidence` 包含 `p1-eval/{records,cases,metrics}.json` 与各 lab 证据。

没有客户数据、没有生产库、没有付费试点结论；以上是隔离实验室结果，不是生产 HA 验收。

## 7. 边界

- 不把 `mysql-replication-lab` 的容器结果写成生产 HA 验收；
- 首次执行（2026-12-19）只是 WSL2 Docker 隔离实验室的一次运行（3 正常 + 8 负例），不是多日/多负载统计；
- N6 只验证 OpsMesh Resolution 契约边界（合成 `rolled_back` Resolution），不做真实拓扑回滚
  （`mysql.replica_switch` 不可逆）；
- 不把 OpsMesh 单侧测试写成 JOINT-P1 端到端；
- 不把 `partial`/`manual` 负例写成已通过；
- 不在评估中途删除失败案例或改公式；改公式属于新版本（6.3 第 3 条是首次执行中修正
  §3 定义未被实现满足的实现缺陷，修复前未发布任何结果）；
- 成本只记录可核算的模型/执行/人力费用，不估算未采集的数据。
