# OpsMesh AI 变更边界：P0/P1 实施计划（2026-11-30）

| 项目 | 内容 |
| --- | --- |
| 状态 | **P0-0 已实施并入 main**；**P0-1 除证书签发/轮换自动化外已实施**（mTLS 客户端证书投递 #224 + LEVEE 侧 URI SAN → 租户 claim 推导均已落地；人工签发/轮换 runbook 见 [`docs/runbooks/aiops-levee-mtls-cert-rotation.md`](../runbooks/aiops-levee-mtls-cert-rotation.md)）；**P0-2 已实施**（Resolution 接收、校验、告警详情展示与"结果待回传"）；**P1 仅证据入口与复制专用 Proposal 已实施**，拓扑/历史引用、审批后执行验证与 Assessment/指标仍未实施。逐项状态见各节实施状态表 |
| 产品决策 | [`docs/ai-product-decision.md`](../ai-product-decision.md) |
| 跨产品 ADR | Levango7/Levee `docs/adr/ADR-010-ai-change-cross-product-contract.md` |
| 契约正本 | Levango7/Levee `contracts/ai-change/v1` |
| 对应 LEVEE 计划 | Levango7/Levee `docs/plans/ai-change-p0-p1-2026-11.md` |
| 本计划边界 | 只收口 AI 执行权、提案/结果契约和 MySQL 延迟切片；不新增通用 AI 功能 |

## 1. 目标

OpsMesh 保持“私有化网段运维自动化控制面”的身份：

- 事实、信号和日常任务执行仍归 OpsMesh；
- AI 只产生诊断和 `ChangeProposal`；
- 高危 AI 变更进入 LEVEE；OpsMesh 不复制第二套高危审批/回滚/审计；
- 当前自动化上限保持 L2，`autoExecute` 不再构成授权；
- AI、LEVEE 或存储不可用时，已有告警/任务/审批链不能因 AI 而失效。

## 2. 当前关键缺口

> **2026-12-10 更新**：缺口 1、2、3、6 已由 P0-0 止血收口；缺口 4、5 已由 P0-2 收口（`POST/GET /api/v1/alerts/{id}/resolution` 已上线，见 §5）。下表保留原始缺口描述作为历史记录。
>
> **2026-12-26 口径订正（AI 提案链路的真实落点，避免把预览当落库）**：`SubmitRemediationProposal` 明确**不调用 `CreateTask`**（`internal/aiops/aiops.go:369`），`ProposalResult.ApprovalRequired` 恒为 true 的语义是「强制审批」，**不是**「已落 `pending_approval`」。按路由判定：高危 `ProposalRouteLEVEE` 写 `ai_change_outbox` 交 LEVEE 审批/执行（`aiops.go:427-433`）；非高危 `opsmesh_local` 仅返回提案预览与 100 条纯内存 `execHistory`（`aiops.go:68,503-506`，不落库、不建审批单、重启即丢）。**原生审批入口尚未接线，属待补缺口**；下文 §3.1 中旧表述「落 `pending_approval`」「结果区显示 `pending_approval`」均按本订正理解，不撤销 P0-0「AI 不得直接下发可领取任务」的止血结论。

1. ~~`internal/aiops.ExecuteRemediation` 可将模型生成的 `RemediationPlan.Commands` 直接写成任务；`ApprovalRequired` 默认为 false，`AutoExecute=true` 就形成执行旁路。~~ **已收口（执行旁路不存在）**：`ExecuteRemediation` 只做预检（不创建任务），`autoExecute=true` 明确报错；`SubmitRemediationProposal` 恒 `ApprovalRequired=true`（强制审批语义，**不直接创建任务**）：LEVEE 路由写 `ai_change_outbox` 交 LEVEE 审批/执行，`opsmesh_local` 路由仅内存预览（见上方 2026-12-26 口径订正）。
2. ~~`internal/controlplane/automation_eval.go` 的 AI 自动化路径以 `AutoExecute: true` 调用，绕过前端确认。~~ **已收口**：直接下发的函数 `executeRemediationPlan` 已**删除**（旁路结构上不存在），改为经同一条提案路径提交强制审批提案（LEVEE 路由交付 outbox；`opsmesh_local` 仅内存预览）+ 落 `automation_executions` 记录（status=`proposed`）。
3. ~~模型提供的 `Safety.RiskLevel`/`RequiresConfirm` 仍参与是否下发的判断；这不是确定性风险裁决。~~ **已收口**：新增 `internal/aiops/risk.go` 确定性裁决器，模型等级只升不降；危险命令直接剔除而非"标高危照发"。
4. ~~告警域目前只有 `ack`/`silence`；LEVEE 的 `/resolution` 调用得到 404，无法闭环。~~ **已收口（P0-2）**：`POST/GET /api/v1/alerts/{id}/resolution` 已上线，`ack`/`silence` 不再被当作处理完成。
5. ~~`feat/alert-resolution` worktree 有未合并的 Resolution 端点草案；字段仍是旧 `success`/`outcome` 语义，需要按 v1 对齐，不能直接宣称完成。~~ **已收口（P0-2）**：v1 契约与存储已落 main（`b6135653`），旧字段仅作兼容映射且永不产生 `learning_eligible`。
6. ~~前端 `autoExecute` 勾选与确认框只是交互，不是可审计审批。~~ **已收口**：勾选框与"自动执行"按钮已移除，改为"提交待审批"；且按钮可用性不再取决于模型输出的 `requiresConfirm`（模型不能自己解除确认要求）。

## 3. P0-0：安全止血

**在契约接线之前完成，目标是缩小权限。**

| ID | 任务 | 验收 |
| --- | --- | --- |
| OPS-AI-P0-01 | AI 修复输出改为 `ChangeProposal`；禁止从 AI 路径调用 `CreateTask` 生成可领取任务 | 代码搜索无 AI→CreateTask 生产路径；单测/集成测试证明请求返回提案，不产生任务 |
| OPS-AI-P0-02 | 自动化规则中的 AI `AutoExecute: true` 改为仅提案/通知，或直接关闭该分支 | 规则命中后无 agent 可领取任务；告警/提案事件可见；可回退但默认安全 |
| OPS-AI-P0-03 | 模型输出不再是授权依据；确定性策略计算 `ApprovalRequired`，AI 源动作默认进入审批 | 模型把 high 改 low 不降低等级；low→high 可升级；现有普通任务行为不变 |
| OPS-AI-P0-04 | API 和 UI 拒绝把 `autoExecute` 作为 L3/审批字段；保留兼容错误码说明 | API 返回明确错误；UI 无“自动执行 AI 修复”按钮/勾选；旧调用方得到可理解失败 |
| OPS-UI-P0-01 | 告警详情显示“AI 提案/证据/待治理”，不显示为已执行 | 用户能区分事实、推断、提案、审批状态 |

P0-0 可用 feature flag 临时兜底，但默认值必须是关闭/仅提案；flag 不得被模型或请求体篡改。

### 3.1 P0-0 实施状态（2026-12-02）

| ID | 实施结果 | 证据 |
| --- | --- | --- |
| OPS-AI-P0-01 | **已实施（AI→可领取任务旁路不存在）**。AI 只有一条落地路径 `SubmitRemediationProposal`：恒 `ApprovalRequired=true`（强制审批语义），**本身不调用 `CreateTask`**——LEVEE 路由写 `ai_change_outbox` 交 LEVEE 审批/执行，`opsmesh_local` 路由仅返回提案预览与 100 条内存历史（`aiops.go:68,427-433,503`，不落库、不建审批单、重启即丢）；因此 agent 领不到任务。`ExecuteRemediation` 降级为预检（不创建任务）；控制面里那个直接下发任务的 `executeRemediationPlan` 函数已**删除**（旁路结构上不存在，而非开关关着）。**非 LEVEE 原生审批入口仍待补**（见 §2 2026-12-26 口径订正）。 | `internal/aiops/risk.go`、`internal/aiops/aiops.go`（`SubmitRemediationProposal`、`recordExecution`）、`internal/controlplane/automation_eval.go`（`submitRemediationProposal`）、测试 `TestP0_01_*`（无 AI→CreateTask 路径）、`internal/aiops/local_route_contract_test.go`（非 LEVEE 路由无 delivery/无任务/无 outbox） |
| OPS-AI-P0-02 | **已实施**。自动化规则的 AI 分支不再下发任何任务，改为提交强制审批提案（LEVEE 写 outbox；`opsmesh_local` 仅内存预览）+ 落 `automation_executions` 记录（status=`proposed`）+ 审计事件 `ai_remediation_proposed`。 | `internal/controlplane/automation_eval.go`、测试 `TestP0_01_NoDirectDispatchHelperRemains`（结构断言：直接下发函数不得复活） |
| OPS-AI-P0-03 | **已实施**。新增确定性裁决器 `internal/aiops/risk.go`：命令内容/类型/目标数由本地模式表判定；**模型等级只升不降**（模型 high 不会被降成 low，模型 low 也不能把确定性判定的高危降级）；`RequiresConfirm` 不再是"放行"条件（此前逻辑倒置：`RequiresConfirm=true` 反而要求 `AutoExecute=true` 才通过）。 | `internal/aiops/risk.go`、`internal/aiops/risk_test.go`（9 例）、测试 `TestP0_03_ModelCannotDowngradeDeterministicRisk` |
| OPS-AI-P0-04 | **已实施**。API 收到 `autoExecute=true` 返回 **400 + 稳定错误码 `auto_execute_removed` + 替代路径 `POST /api/v1/aiops/propose`**（旧调用方得到可理解的失败，而不是静默降级）。前端移除"自动执行"勾选与"执行修复"按钮，改为"提交待审批"；按钮可用性不再依赖模型输出的 `requiresConfirm`。 | `internal/aiops/handler.go`、测试 `TestP0_04_HandlerRejectsAutoExecuteWithStableCode`；`web/enterprise/src/views/AIOpsView.vue`、`src/api/aiops.js` |
| OPS-UI-P0-01 | **已实施**。AIOps 页已区分"方案 / 提案 / 处理结果"：结果区显示 `routing_context.route`（`levee`/`opsmesh_local`）、`delivery` 状态（仅 LEVEE 路由有）与 `blocked` 条目，非 LEVEE 路由明示「仅生成提案预览、未提交审批、未落库、重启即丢」；标题与提示改为"提交待审批"，执行历史按提案呈现。注意：结果区**不显示** `pending_approval` 任务状态（提案不创建任务，见 §2 2026-12-26 口径订正）。告警详情页的"AI 提案/证据/待治理"分区已由 P0-2 的 OPS-RES-P0-03 补齐（`AlertsView.vue` 处理结果抽屉）。 | `web/enterprise/src/views/AIOpsView.vue`、`web/enterprise/src/views/AlertsView.vue`、`src/i18n/locales/{zh,en}/ai.json` |

**新增护栏（超出计划表，作为防回归的门禁）**：

- `TestP0_04_NoAutoExecuteTrueInProductionCode`：源码扫描全仓生产代码，出现 `AutoExecute: true` 即判红 —— 行为测试只覆盖已知调用点，扫描覆盖新增路径。
- `TestP0_01_NoDirectDispatchHelperRemains`：直接下发函数不得复活。
- 前端 `AIOpsView_execute.spec.js`：断言源码里不再出现 `v-model="*autoExecute"` 与 `autoExecute: true`。

**未随 P0-0 一并收口（留给后续）**：`aiops.execute` 端点保留为预检（前端不调用，脚本/外部调用方可用）；`ExecuteRemediations` 统计项恒为 0（保留字段以示"自动执行已退役"），新增 `proposedRemediations` 作为主路径计数。

## 4. P0-1：路由与提案提交

| ID | 任务 | 依赖 | 验收 |
| --- | --- | --- | --- |
| OPS-ROUTE-P0-01 | 确定性路由：输入不可逆性、生产数据、目标数、回滚、健康度；输出 `opsmesh_local` 或 `levee` 与 `risk_floor` | 产品决策/ADR | 表驱动测试覆盖边界；AI 无权改路由 |
| OPS-CTC-P0-01 | 消费 LEVEE `ai-change/v1` 提案 schema；固定契约摘要 | 契约 v1 | 合法提案通过；非法/未知字段拒绝；与 LEVEE 样例一致 |
| OPS-OUT-P0-01 | 持久化 outbox：提交提案、幂等键、重试/退避、状态可观测 | OPS-CTC-P0-01 | LEVEE 5xx/超时重试；4xx 不循环；进程重启不丢；成功前告警未解决 |
| OPS-AUTH-P0-01 | 服务身份：mTLS 或短期服务令牌；租户由身份 claim 推导 | 安全评审 | 跨租户请求 403；密钥不落日志/提案；轮换有文档 |
| OPS-DEDUPE-P0-01 | 同 alert/提案 revision 去重，防止重复提案产生多个 Change | outbox | 重放不产生第二个 Change；revision 变化生成新审批 |

**P0-1 退出**：OpsMesh 只能把 AI 变更作为提案交给 LEVEE，且失败可见、可重试、不丢。

### 4.1 P0-1 第一刀实施状态（2026-12-03）

Proposal 契约与生成已由 #199 合并到 main（`97f6b237`）；本刀直接复用该实现，不再维护第二套 Proposal 类型或校验器，只补持久化 outbox 与创建/查询 API。

| ID | 实施结果与证据 |
| --- | --- |
| OPS-CTC-P0-01 | **已实施（main #199）**：vendor 官方 schema/样例，严格字段、revision/target/route、过期和凭据材料校验；服务端 JCS 摘要。本刀在存储层再次复核 `SHA256(JCS(payload))`，不接受仅格式正确的伪摘要。 |
| OPS-OUT-P0-01 | **已实施**：复用 `ai_change_outbox` 基座，`ClaimNextAIChange` 领取 pending/retry/unknown/过期 sending；5xx/网络/408/425/429 指数退避、其余 4xx（含重定向）终态、重启续投；真实跨进程送达 LEVEE 并得到 `awaiting_approval`。**每租户配额已实施**（#225，`MaxNonTerminalOutboxPerTenant = 100`，超限返回 429 `outbox_quota_exceeded`）；**终态清理已实施**（#220，保留期后删除终态记录）。 |
| OPS-DEDUPE-P0-01 | **已实施**：outbox 内同 `(tenant, kind, key)` 同 revision+摘要重放不产生第二条，不同内容 409；LEVEE intake 同 `proposal_id+revision` 重放返回同一 Change（真实跨进程验证）。 |
| OPS-ROUTE-P0-01 / OPS-AUTH-P0-01 | **路由已实施（#199）**；**服务身份已实施 mTLS claim 路径**：OpsMesh 可配置客户端证书/私钥/CA（`OPSMESH_AIOPS_LEVEE_TLS_CERT|TLS_KEY|TLS_CA`），LEVEE `--http-client-ca` 校验客户端证书并从 URI SAN `spiffe://<trust-domain>/tenant/<id>/service/opsmesh` 推导租户；无/多/非法 claim 403，`X-Tenant-ID` 仅做一致性校验。静态 `service:opsmesh` 令牌保留为实验室替代。客户端证书/CA 支持 `--aiops-levee-tls-reload-interval > 0` 时轮询重载（原子换 transport；过期/损坏保留旧身份），`/metrics` 暴露 `opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds`；证书签发与 CA 轮换仍未自动化（人工步骤见 [`docs/runbooks/aiops-levee-mtls-cert-rotation.md`](../runbooks/aiops-levee-mtls-cert-rotation.md)），客户端证书/CA 配置变更仍需重启 OpsMesh，部署验收仍需覆盖。 |

下一刀顺序：LEVEE `ApprovalManifest` 绑定 → 告警详情投递状态（已由 #227 实施）→ 证书签发/轮换 runbook（已落地 [`docs/runbooks/aiops-levee-mtls-cert-rotation.md`](../runbooks/aiops-levee-mtls-cert-rotation.md)；签发/轮换自动化仍未做）。未通过这些验收前，P0-1 不能退出。

## 5. P0-2：Resolution 与评估

| ID | 任务 | 依赖 | 验收 |
| --- | --- | --- | --- |
| OPS-RES-P0-01 | 将 `feat/alert-resolution` 草案对齐到 v1：独立 Resolution 表/记录，`resolution_id` 幂等、`sequence` 防旧覆盖、`content_digest` 校验 | 契约 v1 | 重复投递不重复写；旧 sequence 不覆盖；租户隔离；ack/silence 状态不变 |
| OPS-RES-P0-02 | 校验成功类不变量：只有 `final_state=succeeded + verification=passed + rollback=not_needed + audit.verified` 才 `learning_eligible` | OPS-RES-P0-01 | 失败/回滚/部分完成不可提升；摘要不一致拒绝 |
| OPS-RES-P0-03 | 告警详情展示 Resolution：结果、验证、回滚、审计、待回传状态 | OPS-RES-P0-01 | 运营能区分“告警已解决”“变更成功”“回滚成功”“结果未知” |
| OPS-RES-P0-04 | Resolution 接收失败/不可用的告警显示“结果待回传”，不消失 | outbox/告警状态 | LEVEE 重试成功后状态更新；无伪 resolved |
| OPS-ASSESS-P1-01 | 人工 RecommendationAssessment 入口；模型只能读，不可写最终评估 | P1 | 只有授权人可提交；评估与变更结果分开 |

**2026-12-15 故障矩阵进展**：LEVEE down 场景已用真实两进程实跑（`ai-change-outage-drill`）：提案在 LEVEE 停机时进入 outbox `retry`，重启后第 2 次尝试投递成功，acceptance 为 `awaiting_approval` 且只创建一个 Change；同 payload 重放仍只有 1 条 outbox、同一 `change_id`。OpsMesh 侧新增 `TestProposalOutboxSurvivesLEVEEDownAndDeliversAfterRestart`、`TestProposalOutboxRetryBudgetEndsAsVisibleFailure`、`TestProposalOutboxAcceptanceIdentityMismatchIsTerminal`。**OpsMesh down 也已有进程级两仓演练**（`ai-change-opsmesh-down-drill`）：OpsMesh 停进程时 LEVEE 完成双人高审批 no-op 变更，Resolution 保持 pending；重启后 sweep 补投，pinned `change_id` 从 404 变为可读回执，重放 `duplicate=true` 且同一 `resolution_id`，告警保持 `firing`、`alert_resolution=unknown`，不伪 resolved。边界：该演练用 demo memory store 且重启后新建 service key，不证明生产 store 的旧 API key 跨重启有效；详见 `docs/runbooks/ai-change-failure-matrix.md`。

**P0-2 退出**：告警结果只由经校验的 Resolution 标记，`ack`/`silence` 不被当作处理完成。

### 5.1 P0-2 实施状态（2026-12-10）

| ID | 实施结果与证据 |
| --- | --- |
| OPS-RES-P0-01 | **已实施**（`b6135653`）：独立 `alert_resolutions` 表（`migrations/042`），`(tenant_id, resolution_id)` 主键、`idempotency_key` 唯一、`(tenant_id, alert_id, change_id, sequence)` 唯一；同内容重放返回首次回执带 `duplicate=true`，不同内容 409；低 sequence 只留痕，响应 `accepted=false, stale=true`。 |
| OPS-RES-P0-02 | **已实施**：`internal/proto/alert_resolution.go` 的 `expectedLearningEligible()` / `validateSemantic()` 校验"成功类不变量"，声明与不变量不一致返回 422 `validation_failed`，服务端不修补；旧 `success`/`outcome` 兼容字段恒映射为 `learning_eligible=false`。 |
| OPS-RES-P0-03 | **已实施**（#223）：`web/enterprise/src/views/AlertsView.vue` 的"处理结果"抽屉展示执行/验证/回滚/审计/学习资格，并明确"确认或静默不代表变更成功"。 |
| OPS-RES-P0-04 | **已实施**（#227）：未收到回执但有 outbox 记录时显示投递状态 chip 与 `attempts`/`lastError`（`resolution_delivery`），不伪造 resolved。 |
| OPS-ASSESS-P1-01 | **已裁决（2026-12-25，四问全选 A）并实施**：`RecommendationAssessment` 以 append-only 记录落地（迁移 `047` / pg `008`、`internal/proto/recommendation_assessment.go`、`POST/GET /api/v1/alerts/{id}/recommendation-assessments`），权限点 `recommendation:assess` 仅 admin（#215，`internal/store/model/perm.go`）。不写 `learning_eligible`、不碰知识库。 |

> **2026-12-23 备注（OPS-ASSESS-P1-01，待产品裁决）**：main 核对仍无 `RecommendationAssessment` 代码，只有 §9 已定的权限边界（`recommendation:assess` 与 `knowledge:curate` 分权、必须是人类 principal、Provider 不可代替）。在下列问题由 owner 拍板前，本条不进入实现队列，也不是可认领的独立修复：
> 1. `RecommendationAssessment` 的字段与状态机（采纳/修改/拒绝、理由、置信度来源、是否与 `Resolution` 绑定或分离）；
> 2. 人工评估能否影响 `learning_eligible` / 候选知识发布（现行口径：`learning_eligible` 只由经校验的 Resolution 给出）；
> 3. 入口形态（API 路由、前端位置、是否只读展示模型建议）与授权 grain（租户/角色）；
> 4. 「评估」与「变更结果」分开展示的边界（§5.1 验收：「评估与变更结果分开」）。
>
> 排期影响：§5.1 其余 P0-2 项均已实施；本项不阻塞已落地的 P0/P1 切片，仅作为 P1 人工评估面的缺口保留。

> **2026-12-25 裁决（owner 确认，四问全选 A；裁决建议稿见本工作区 `deliverables/gstack/ops-assess-p1-01-decision-brief-2026-12-25.md`）**：
> 1. **Q1 → A**：append-only + `supersedes_id`，`disposition` ∈ `adopted/edited/rejected`（沿用 `internal/aiops/p1_eval.go:24-30` 的 `P1Disposition` 词表），`proposal_id` 不另造 id，`reason`/`edit_summary`/`confidence_source` 从提案快照复制。独立表，不与 `Resolution` 绑定——`rejected` 的提案永远不会有 Resolution，若绑定则无法记录。
> 2. **Q2 → A**：评估**不得**写 `learning_eligible`（`internal/proto/alert_resolution.go:242-266` 的 422 不变量），本期不做候选知识发布（无候选表、`knowledge:curate` 零 handler）。
> 3. **Q3 → A**：`POST/GET /api/v1/alerts/{id}/recommendation-assessments`，入口在 `AlertsView.vue` 告警详情建议区，保持 `recommendation:assess` 仅 admin（不改 RBAC 分组）。
> 4. **Q4 → A**：评估区与「处理结果」（Resolution）物理分区、互不派生；三条硬边界：①评估不得把告警置为 resolved ②Resolution 不得显示「已采纳」③「学习资格」字样只出现在 Resolution 区。

## 6. P1：MySQL 复制延迟证据包

**2026-12-04 实现状态（P0-5a 证据入口）**：`POST /api/v1/aiops/propose` 已接受可选 `mysqlReplication` 观测，把真实 `SHOW SLAVE STATUS` 解析为 `mysql-replication-status/v1` 有界事实（Source/Replica 与 Master/Slave 别名、IO/SQL 线程、NULL/数值延迟、relay 位置/空间、GTID、错误号），生成带 SHA-256、机器观测信任和过期时间的 `metric` 证据，并复用现有 Proposal/outbox。原始文本和非白名单字段不进入 Proposal、outbox 或错误响应；相同证据仅在完整内容一致时去重，同 ID 冲突拒绝，多行/重复字段/混合别名 fail closed，调用方请求不被修改。该段记录的是**证据入口**首刀；复制专用 proposal 模板与三节点实验室此后已分别由 #219、#216 补齐（见下），仍缺的是拓扑/历史变更引用、审批后执行/验证与 Resolution，因此仍不宣称 P1 端到端完成。

**2026-12-05 P0-5b 资源方案调整**：AWS 暂不使用，三节点实验室改为 GitHub Actions hosted runner 的手动 `mysql-replication-lab` workflow。A/B/C 三个 MySQL 8.4 容器使用随机凭据、0600 env、独立 network、768MiB/1CPU 限额，成功/失败均自动清理并上传脱敏证据。当前实现覆盖初始 GTID 复制、C 停 SQL 线程形成真实 relay backlog、恢复排空与健康检查；main run `47575313653` 已成功，artifact `15955508626` 已回读验证 pending GTID 非空、恢复标记 true、无密码字段；**不执行 failover，不声称 L2 审批执行或 Resolution 已完成**。后续把该证据接入 Proposal 与 LEVEE 审批执行。

| ID | 任务 | 验收 |
| --- | --- | --- |
**2026-12-07 P0-5c 复制专用 Proposal**：`replicaSwitch={targetHost,newPrimary}` 已接入现有 builder。必须同时提供新鲜复制证据且证据 `resource` 必须就是被切换目标；目标/新主须为合法主机名（LEVEE 同款字符集与长度）、非空且大小写归一后不同。workflow 生成 `mysql.replica_switch`、`irreversible: true`、`confirm: "yes"`，并声明 LEVEE 强制的 `allow_irreversible: [mysql.replica_switch]`（缺此白名单会被 LE082 拒绝），风险强制 high，目标拓扑纳入 Proposal ID；rollback 固定为人工标记，不嵌入调用方 shell。审批执行仍走 LEVEE 既有 L2，不在 OpsMesh 复制第二套高危执行系统。

| OPS-P1-EVID-01 | 从真实监控/DB 采集：`Seconds_Behind_Master`、IO/SQL 线程、`Retrieved/Executed_Gtid_Set`、relay backlog、拓扑、最近变更 | 证据带来源、时间、摘要、过期时间；缺失/过期显式失败 |
| OPS-P1-EVID-02 | 生成有界 EvidenceBundle，不把原始日志全量交给模型；脱敏与租户边界 | 不出现密码/令牌/连接串；跨租户不可见 |
| OPS-P1-PROP-01 | 基于证据生成提案；禁止无证据生成可执行切换 | 证据不足时只诊断不提案；提案带 `risk_floor` |
| OPS-P1-UI-01 | 告警详情按事实→推断→提案→审批→验证→结果展示 | 用户无需跳聊天页重输上下文；置信度标注来源 |
| OPS-P1-METRIC-01 | 指标：诊断时长、采纳/编辑/拒绝、一次修复率、回滚率、证据覆盖、成本 | 每个指标可从持久记录重算；失败案例保留 |

P1 负例必须包含：临时抖动自愈不提案、候选缺少目标 GTID 拒绝、目标非 super_read_only 拒绝、证据过期、执行验证失败、回滚成功但业务未恢复、Resolution 投递失败、重放幂等。

## 7. 验收与门禁

新增/修改代码必须有：

- 单元测试：路由、schema、幂等、sequence、摘要、租户、AI 失败。
- 集成测试：真实 OpsMesh store + LEVEE mock/契约桩；任务状态不被 AI 改变。
- 契约测试：`ai-change/v1` 样例双仓一致；字段/摘要漂移使 CI 红。
- 安全证据：跨租户、重放、未知字段、Prompt 注入、凭据不入日志/提案。
- 回归：普通任务创建/审批/执行、ack/silence 行为不变。
- 真实 MySQL 三节点实验只证明任务/证据/Resolution 链路，不把容器当生产 HA。

## 8. 顺序与依赖

```text
OPS-AI-P0-01..04（止血）
   ↓
ADR-010 + 契约评审
   ↓
OPS-ROUTE + OPS-CTC + OPS-OUT + OPS-AUTH
   ↓
OPS-RES（收敛现有草案）
   ↓
OPS-P1-EVID → 提案 → 审批 → 执行 → Resolution → Assessment
```

未完成 P0-0 前，不得把“AI 自动修复”重新打开；未完成契约测试前，不得新增第二种 API 字段集。

## 9. 实施默认决定（已定）

- API：LEVEE 复用 ChangeService，提案/审批清单走 REST；OpsMesh 继续使用 `/alerts/{id}/resolution`。
- 认证：生产 mTLS，实验室可短期服务令牌；租户来自身份 claim，密钥不入库。
- Outbox：沿用主 SQL 的 `ai_change_outbox`，唯一键 `(tenant_id, kind, idempotency_key)`，同事务写入，fencing epoch 租约，未投递不删除。
- 权限：`recommendation:assess` 与 `knowledge:curate` 分权，必须是人类 principal，Provider 不可代替。
- 证据：默认 `internal`，只传引用、摘要和有界脱敏片段；`restricted` 不出部署边界，`confidential` 需显式 allowlist。

## 10. 明确不做

- 不把 OpsMesh 改成“AI 平台”或独立 Agent 平台。
- 不在 OpsMesh 内复制 LEVEE 的计划哈希、分级审批、回滚与审计链。
- 不对任意模型 shell 开放 L3。
- 不用前端确认替代审批。
- 不与 LEVEE 共享数据库/消息总线。
- 不在本计划中承诺生产多机 HA、故障域和跨机房接管。
