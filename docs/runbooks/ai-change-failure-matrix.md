# AI 变更治理故障矩阵演练

适用范围：OpsMesh → LEVEE 高危 AI 提案链路的 `JOINT-P0-EXIT` 故障面。
本 runbook 只记录可复现证据与尚未闭合的人工步骤，不把单元测试或实验室结果
当作生产就绪结论。

## 1. 故障面与证据

| 故障面 | 已自动化证据 | 状态 |
| --- | --- | --- |
| AI down | LEVEE `needs_repair` 诚实返回测试（`TestAcceptAIProposalWithoutEngineReportsNeedsRepairHonestly` 等）；OpsMesh 不伪造 `plan_hash` | 单侧自动化 |
| LEVEE down | `ai-change-outage-drill`（真实两进程：停 LEVEE → 提案进 outbox retry → 重启 LEVEE → 恰好投递一次）；`TestProposalOutboxSurvivesLEVEEDownAndDeliversAfterRestart`；`TestProposalOutboxRetryBudgetEndsAsVisibleFailure` | **已实跑** |
| OpsMesh down | LEVEE `TestReportOpsMeshResultOutboxRetainsPendingOnFailure`、`TestSweepResolutionOutboxReplaysAfterRestart`、`TestReportOpsMeshResultOutboxUnsupportedTerminalizesOutbox` | LEVEE 单侧自动化；两仓人工项未跑 |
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

## 3. 尚未自动化的两仓人工项

`OpsMesh down` 的 LEVEE 侧 outbox 已有单测，但“LEVEE 完成变更时 OpsMesh 停机、
重启后补投 Resolution、告警不消失/不伪 resolved”的两仓组合仍需人工演练：

1. 用 `mysql-replica-governance-lab` 起 A/B/C，并让 LEVEE 指向可用的 OpsMesh；
2. 在 apply 前停掉 OpsMesh 进程，确认 LEVEE run 仍能完成终态，Resolution 行
   保持 `pending`；
3. 重启 OpsMesh（持久化 store），确认 LEVEE 的 resolution outbox sweep 补投成功；
4. 在告警详情读取 Resolution，确认 `ack`/`silence` 未被当成处理完成；
5. 保存 LEVEE outbox 行、OpsMesh 回执与告警详情的脱敏证据。

在上述人工项完成前，`JOINT-P0-EXIT` 只能声明“LEVEE down 场景已实跑、其余为单侧自动化或待演练”。

## 4. 安全边界

- 演练只用一次性随机凭据、127.0.0.1 端口和隔离 work-dir；不连接生产。
- 不把 bearer token、证书私钥、数据库口令写入证据或日志。
- 演练证明的是投递与重试语义，不证明审批/执行/回滚在生产环境成立。
