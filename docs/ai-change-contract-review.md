# AI 变更执行 ↔ LEVEE 跨产品契约一致性评审（2026-12-18）

> 基线：`origin/main` @ `3087e553`（#303 合入前）。对照文档：
> [`docs/plans/ai-change-p0-p1-2026-11.md`](./plans/ai-change-p0-p1-2026-11.md)、
> LEVEE `docs/adr/ADR-010-ai-change-cross-product-contract.md`、
> 契约正本 `Levee/contracts/ai-change/v1`（`types.go`）。
>
> 说明：计划文档的「当前关键缺口」写于 2026-11-30，P0-0 之后的多个 PR 已填补其中大部分。
> 本评审**以当前 main 源码为准**逐项复核，不直接采信计划文档的状态列。

## 结论（TL;DR）

- 计划列出的 **P0-2（Resolution 回执对齐 v1）已基本完成**，不是空白。
- **P1-03（每租户 outbox 配额）已完成**。
- 真正仍缺、且可直接判定为「未实现」的只有 **ApprovalManifest 绑定**（全仓 0 命中）。
- 其余为运维性质或需 owner 确认链路归属，不宜当作纯代码缺口盲补。

## 逐项复核

### 已对齐（有源码证据）

| 契约点 | 证据 | 状态 |
| --- | --- | --- |
| LEVEE→OpsMesh 回执 v1 结构 | `internal/proto/alert_resolution.go`：`ResolutionEvidenceRef`/`ResolutionExecution`/`ResolutionCheck`/`ResolutionVerification`/`ResolutionRollback`/`ResolutionAudit`/`ResolutionDigest`，字段与 `contracts/ai-change/v1/types.go` 的 `ChangeResolution` 对应 | ✅ |
| 回执落库校验（幂等/摘要） | `internal/store/model/contract.go` `RecordResolution` 校验 `resolution_id`/`idempotency_key`/`content_digest` | ✅ |
| 序号守卫 + 摘要冲突 | `internal/store/memory/alert_resolution.go:63/67/138`：同 `resolution_id` 新摘要判冲突、`sequence` 单调守卫 | ✅ |
| 每租户 outbox 配额 | `internal/aiops/outbox_quota.go`：`MaxNonTerminalOutboxPerTenant = 100`、`ErrOutboxQuotaExceeded` | ✅ |
| 审批门 | `ApprovalRequired` 全仓 20 处引用；提案路径恒 `ApprovalRequired=true`（P0-0） | ✅ |
| 复制证据回执 | `ReplicationEvidence`/`replication evidence` 命中 5 文件 | ✅ |
| 服务间 mTLS 客户端证书 | `internal/aiops/levee_client.go` `LoadClientCertificate` | ✅ |

> 结论：计划文档 §2「缺口 4、5」中的 Resolution 侧已由后续 PR 收口；评审不应再按「Resolution 完全缺失」描述。

### 真实缺口（已判定未实现）

| 项 | 证据 | 影响 | 建议 |
| --- | --- | --- | --- |
| **ApprovalManifest 绑定** | `git grep -E 'ApprovalManifest|approval_manifest'` 全仓 **0 命中** | 提案↔审批↔回执缺少可校验的清单绑定，跨产品审计一致性有断点 | 需 owner 先裁 manifest 内容与签发流程（对齐 ADR-010），再实现；不宜自行发明格式 |

### 需 owner 确认 / 运维性质（非纯代码缺口）

| 项 | 现状 | 需确认 |
| --- | --- | --- |
| 证书签发 / CA 轮换自动化 | 仅客户端证书加载（4 文件命中），无自动签发/轮换流程 | 是否由部署侧/密钥管理体系负责，还是 OpsMesh 须内建；属运维排期而非功能 bug |
| 审批通过后的执行 + 验证回传闭环 | `ApprovalRequired` 与 `Resolution` 都已存在，但「谁执行、结果如何回传成 Resolution」的串联在 OpsMesh 侧未见明确入口 | 执行应归 LEVEE（OpsMesh 只接收回执），需 owner 确认，避免在 OpsMesh 侧重复实现高危审批/回滚 |

## 建议优先级

1. **ApprovalManifest 绑定**：唯一确定缺失项，直接关系跨产品审计一致性；先请 owner 定格式与签发流程。
2. **证书轮换 / 审批后执行闭环**：归 owner 排期，明确归属（LEVEE vs OpsMesh vs 部署侧）后再动手。

## 附：为何不做"顺手补齐"

- 契约是**跨产品正本**，格式/语义变更需与 LEVEE 同步，单方面实现会造成第二套事实源——正是 ADR-010 要避免的。
- 因此本评审只做**对齐核对与缺口定位**，不擅自新增契约字段或审批链路。
