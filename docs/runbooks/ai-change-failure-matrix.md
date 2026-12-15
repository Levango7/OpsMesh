# AI 变更治理故障矩阵演练

适用范围：OpsMesh → LEVEE 高危 AI 提案链路的 `JOINT-P0-EXIT` 故障面。
本 runbook 只记录可复现证据与尚未闭合的人工步骤，不把单元测试或实验室结果
当作生产就绪结论。

## 1. 故障面与证据

| 故障面 | 已自动化证据 | 状态 |
| --- | --- | --- |
| AI down | LEVEE `needs_repair` 诚实返回测试（`TestAcceptAIProposalWithoutEngineReportsNeedsRepairHonestly` 等）；OpsMesh 不伪造 `plan_hash` | 单侧自动化 |
| LEVEE down | `ai-change-outage-drill`（真实两进程：停 LEVEE → 提案进 outbox retry → 重启 LEVEE → 恰好投递一次）；`TestProposalOutboxSurvivesLEVEEDownAndDeliversAfterRestart`；`TestProposalOutboxRetryBudgetEndsAsVisibleFailure` | **已实跑** |
| OpsMesh down | LEVEE `TestReportOpsMeshResultOutboxConnectionRefusedThenSweepDelivers`、`TestSweepResolutionOutboxReplaysAfterRestart`；两仓进程级 `ai-change-opsmesh-down-drill`（真实停/重启 + 补投 + 重放 + 告警不伪 resolved） | **已实跑（demo memory store；生产持久化 API key 未验）** |
| 证据过期 | LEVEE `TestApplyGate_ExpiredManifestRefuses`、`TestAcceptAIProposalExpiredReplayReturnsOriginalReceipt`；OpsMesh evidence 过期拒绝测试 | 单侧自动化 |
| 重放 | 本 runbook 的 drill 断言同 payload 重放仍只有 1 条 outbox、同一 `change_id`；LEVEE `TestAcceptAIProposal_ManifestIsIdempotent` 等 | **已实跑（LEVEE down 场景）** |
| 跨租户 | LEVEE `TestGetAIProposalManifest_CrossTenantReturnsNil` 等；OpsMesh `TestProposalOutboxAcceptanceIdentityMismatchIsTerminal`（租户身份不匹配终态失败） | 单侧自动化 |
| 摘要篡改 | LEVEE manifest/acceptance digest 冲突测试；OpsMesh outbox digest 与 acceptance 校验测试 | 单侧自动化 |
| 审计未验证 | LEVEE `internal/audit/verify_test.go` 全系列、策展审计测试 | 单侧自动化 |

## 2. 运行 LEVEE-down 演练

手动触发 GitHub Actions workflow `ai-change-outage-drill`，或在本机构建两个二进制后运行：

```bash
go build -o /tmp/opsmesh ./cmd/opsmesh
(cd /path/to/LEVEE && go build -o /tmp/levee ./cmd/levee)
python3 scripts/drill/ai_change_outage_drill.py \
  --work-dir /tmp/ai-change-outage \
  --opsmesh-bin /tmp/opsmesh \
  --levee-bin /tmp/levee
```

脚本会：

1. 建 SQLite LEVEE store、导入一个 `channel_type: local` 的 `lab-target`；
2. 启动真实 `levee serve`，确认 `/healthz` 后停掉；
3. 启动 OpsMesh（memory store，仅本次进程）并提交一条 high-risk Proposal；
4. 断言 outbox 进入 `retry`、`attempt_count>=1`、有 `last_error` 和未来
   `next_attempt_at`，且此时没有 Change 被伪造创建；
5. 在同一端口重启 LEVEE，等待 outbox `delivered`（必须经过至少一次重试）；
6. 读取 LEVEE acceptance，断言 `awaiting_approval`、有 `change_id`、有
   `plan_hash`，且状态不是 approved/executing/completed；
7. 重放同一 Proposal，断言 outbox 仍只有 1 条、`change_id` 不变。

脱敏回执写入 `evidence/levee-down-recovery.json`，不包含 token、口令或连接串。
2026-12-14 本机实跑结果：`retry`（attempt=1）→ `delivered`（attempt=2），
`state=awaiting_approval`，`change_id=run-dd65f4460bde8fb6`，重放 1 条 outbox、同一 Change。
同一天 GitHub Actions `ubuntu-latest` 的 run `49340778432` 也通过，
`change_id=run-a4ac5af5998ff255`，artifact `ai-change-outage-drill-evidence` 已回读核对。

## 3. OpsMesh-down 两仓进程级演练（已自动化）

手动触发 GitHub Actions workflow `ai-change-opsmesh-down-drill`，或在本机构建两个二进制后运行：

```bash
go build -o /tmp/opsmesh ./cmd/opsmesh
(cd /path/to/LEVEE && GOWORK=off go build -o /tmp/levee-opsmesh-down ./scripts/drill/opsmesh_down)
python3 scripts/drill/opsmesh_down_resolution_drill.py \
  --work-dir /tmp/opsmesh-down \
  --opsmesh-bin /tmp/opsmesh \
  --levee-driver /tmp/levee-opsmesh-down
```

脚本会：

1. 起真实 OpsMesh（demo memory store），登录、建 `levee:resolution` service key，
   提交一条 high-risk Proposal，确认 demo 告警 `alert-demo-1` 存在且为 `firing`；
2. **停掉 OpsMesh 进程**并确认端口关闭；
3. 由 LEVEE 驱动创建/计划/双人审批/apply 一条本地 no-op 变更，终态
   Resolution 写入 outbox；内联投递得到 connection refused，行保持 `pending`、
   `attempts=1`、`last_error` 可见；
4. 重启 OpsMesh（memory store 重置），重新登录并签发新 service key；
5. 重启后的实例对 pinned `change_id` 读取返回 404（还没有回执）；
6. LEVEE sweep 等真实 30s 退避到期后投递，outbox 转 `delivered`；
7. 回读 Resolution：`schema_version=ai-change/v1`、`final_state=succeeded`、
   `alert_resolution=unknown`、`verification=unknown`、`learning_eligible=false`；
8. 用存储的 payload 原样重放一次，OpsMesh 返回 `duplicate=true` 且同一
   `resolution_id`；告警仍存在且状态保持 `firing`（没有把“变更执行完成”
   伪装成“告警已解决”）。

脱敏回执写入 `evidence/opsmesh-down-resolution.json`。
2026-12-15 本机 WSL 实跑结果：`run-5e714a1340f812cf`，pending(attempt=1) →
delivered，回执 `final_state=succeeded / alert_resolution=unknown`，重放
`duplicate=true`，告警状态 `firing`。

**边界（必须连同结论一起读）**：该演练证明的是进程级 OpsMesh 停机和重启后的
补投；它使用 demo memory store，并在重启后**新建** service key，因此不证明
生产 MySQL/PG store 中旧 API key 跨重启仍然有效。生产持久化形态仍需在真实
部署复跑。`JOINT-P0-EXIT` 的进程级 OpsMesh-down 行现在有自动化证据；生产
存储/密钥持久化不是本演练的结论。

## 4. 安全边界

- 演练只用一次性随机凭据、127.0.0.1 端口和隔离 work-dir；不连接生产。
- 不把 bearer token、证书私钥、数据库口令写入证据或日志。
- 演练证明的是投递与重试语义，不证明审批/执行/回滚在生产环境成立。
