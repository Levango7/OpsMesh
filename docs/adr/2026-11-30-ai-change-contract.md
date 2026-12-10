# ADR：OpsMesh 接入跨产品 AI 变更契约

| 元信息项 | 内容 |
| --- | --- |
| 日期 | 2026-11-30 |
| 状态 | 提议（Proposed，待与 LEVEE ADR-010 联合评审） |
| 实施状态 | 部分落地（2026-12-09 核对，见 §3.1）。状态保持"提议"是因为跨产品联合评审未完成，不是因为代码未动 |
| 关系 | 落实 `docs/ai-product-decision.md` 与 LEVEE `ADR-009`/`ADR-010` |
| 契约正本 | `https://github.com/Levango7/Levee/blob/master/contracts/ai-change/v1/README.md` |
| 实施计划 | [`docs/plans/ai-change-p0-p1-2026-11.md`](../plans/ai-change-p0-p1-2026-11.md) |

## 1. 背景

`docs/ai-product-decision.md` 已确认：

- OpsMesh 是私有化网段运维自动化控制面，不是通用 AI 平台；
- AI 只做证据理解、诊断、修复/变更提案；
- 高危、不可逆、生产数据变更进入 LEVEE；
- 当前自动化上限为 L2，`autoExecute` 不是审批证明；
- 结果学习必须经人工策展。

本 ADR 只回答 OpsMesh 如何接入 LEVEE 的跨产品契约，不重新定义产品身份。

## 2. 决策

### 2.1 采用单一契约正本

- `ChangeProposal`、`ApprovalManifest`、`ChangeResolution` 的规范形状与语义以 LEVEE 仓库 `contracts/ai-change/v1` 为准。
- OpsMesh 固定契约版本/摘要并做双向契约测试，不复制一套自有字段定义，不在 OpsMesh 内定义“兼容但不同”的第二套。
- 跨产品只通过 HTTPS/JSON API 和持久化 outbox 交互；不共享数据库、消息总线或 Agent 运行时。

### 2.2 AI 输出与执行彻底分离

- 任何 AI 生成的修复/变更先成为 `ChangeProposal`，不得直接调用 `CreateTask` 创建可领取任务。
- `AutoExecute=true` 不构成审批、L3 或风险结论；AI 路径不再读取它作为授权。
- 模型给出的 `riskLevel`、`requiresConfirm`、confidence 和自然语言理由只作为建议材料，不决定审批等级、目标范围或执行。
- OpsMesh 用确定性策略判定本地任务或送 LEVEE；LEVEE 独立计算风险，取更严格者。

### 2.3 复用已有任务审批，不再造第二套

- 日常低风险/确定性任务继续使用 OpsMesh 原生 `ApprovalRequired` → `pending_approval` 状态机。
- 高危 AI 变更进入 LEVEE 的 Change/审批/计划/验证/回滚/审计链。
- 不在 OpsMesh 内新增与 LEVEE 等价的 plan hash、分批验证、补偿账本或哈希链。

### 2.4 事实所有权

| 数据 | 权威归属 |
| --- | --- |
| 设备、告警、指标、日志、拓扑、任务结果 | OpsMesh |
| Change、计划、审批、执行证据、审计链 | LEVEE |
| 原始 Proposal | 发起系统保存；LEVEE 保存接收快照 |
| Resolution | LEVEE 产生；OpsMesh 保存告警侧回执 |

OpsMesh 收到 Resolution 后只能校验、降级或拒绝，不能提升 LEVEE 的失败/回滚结论。`ack` 只表示知晓，`silence` 只表示抑制，均不替代 Resolution。

### 2.5 失败语义

- AI/Provider 不可用：告警、任务、审批、执行、回滚、审计继续；AI 标记不可用。
- LEVEE 不可用：提案进入 outbox，告警保持未解决；禁止回退到 `autoExecute`。
- OpsMesh 存储不可用：不得产生半条 Resolution；恢复后幂等重试。
- 证据过期/摘要变化：不进入自动审批/执行；重新取证或拒绝。
- Resolution 投递失败：保留本地变更结论，OpsMesh 告警显示“待回传”，不以 ack 冒充完成。

### 2.6 自动化上限

- 当前保持 L2：人工审批后执行，确定性验证与回滚。
- L3 不在本 ADR 范围内；未来必须另行决策，只允许预定义低危模板，不接受任意模型 shell。
- `autoExecute` 只能作为普通 API 布尔输入，不能作为自动化等级或审批证据。

## 3. 当前实现与差距

### 现存可复用能力

- 任务审批状态机：`ApprovalRequired=true` 时进入 `pending_approval`，审批后回 `pending`，未审批不可被 agent 领取。
- RBAC、租户隔离、审计、任务重试/取消/死信。
- AI 诊断、RAG、知识库、预算与模型网关。
- 告警详情/任务详情入口。

### 必需改造

- AI 修复路径不再直接 `CreateTask`；改为 Proposal。
- 自动化规则中的 AI `AutoExecute: true` 停止自动下发。
- 模型风险/确认字段不再决定 `ApprovalRequired`。
- 新增 Proposal outbox、LEVEE 服务身份和 Resolution 接收。
- `feat/alert-resolution` 的未合并草案按 v1 契约收敛，不另起格式。
- 前端删除“AI 自动执行”语义，展示提案/审批/Resolution。

### 3.1 实施进度（2026-12-09 核对 main@9832ecdc）

已落地（有代码与测试可指认）：

| 改造项 | 证据 |
| --- | --- |
| `autoExecute` 撤销 | `internal/aiops/aiops.go:167-168` 传 true 直接返回 `ErrAutoExecuteRemoved`；字段注释标明"仅为兼容旧请求体解码保留" |
| Proposal + outbox | `internal/aiops/outbox.go`；按租户配额与终态清理见 #220/#225 |
| Resolution 接收 + LEVEE 服务身份 | `internal/controlplane/server_alert_resolution.go`：写端点要求 `levee:resolution` 作用域的 `om_` key，租户取自 key 而非请求头 |
| 确定性变更提案 | #219 `mysql.replica_switch` 提案（工作流白名单、evidence/target 绑定、主机字符集校验） |
| 实机验证 | `mysql-replica-governance-lab` 在 main 成功（run 47987747648，2026-12-08 04:35） |

未完成：

- 与 LEVEE ADR-010 的联合评审（本 ADR 状态因此仍为提议）。
- 学习准入的人工策展链路（§6.2 `Resolution` 的 `learning_admission` 字段已定义，策展入口未实现）。

## 4. 契约使用方式

- v1 对象严格校验，未知字段拒绝。
- 同一幂等键不同内容返回 `409 idempotency_conflict`。
- 租户从服务身份 claim 推导，不信任请求体。
- Proposal/Resolution 不携带密码、令牌、私钥或原始连接串；只携带证据引用和凭据引用。
- 契约升级：先升级两仓消费者和样例，再启用生产者新字段；删除/改义必须 v2。
- 二进制的发布说明中固定所支持的契约版本；契约测试失败不得发布。

## 4A. 实施默认决定（2026-11-30）

以下默认值与 LEVEE ADR-010 §7A 一致，避免两侧各自发明实现：

1. **API**：LEVEE 复用现有 ChangeService 的授权/状态/审计，REST 路径为 `POST /api/v1/ai-change/proposals`、提案状态查询和 `GET /api/v1/changes/{id}/approval-manifest`；gRPC 仅作后续薄适配。OpsMesh 继续用 `POST /api/v1/alerts/{alert_id}/resolution` 接收结果。
2. **认证**：生产默认 mTLS，租户由证书 service identity claim 推导；短期服务令牌只作实验室替代，必须有过期、租户 scope 和轮换。密钥/证书只从环境变量或密钥服务读取。
3. **Outbox**：沿用各自主 SQL 存储，使用 `ai_change_outbox`，键为 `(tenant_id, kind, idempotency_key)`；状态变更与 outbox 写入同事务，worker 以 fencing epoch 租约防重放。未投递/未知记录不删除，不引入新消息总线。
4. **权限**：人工 `recommendation:assess` 提交建议评估，人工 `knowledge:curate` 发布/回退候选知识；均按租户和人类 principal 校验，Provider service identity 不得写最终评估或发布知识。
5. **证据**：`public/internal/confidential/restricted` 四级，默认 `internal`；只传引用、摘要和有界脱敏片段。`restricted` 不出部署边界，`confidential` 仅在部署 allowlist 与脱敏规则下出网。

## 5. 落地顺序

1. **P0-0 止血**：AI 输出只提案，禁止直接创建可领取任务；停止 `AutoExecute` 旁路。
2. **P0-1 契约**：消费 v1 proposal schema，建 outbox/服务身份，完成契约测试。
3. **P0-2 结果**：收敛 alert-resolution 到 v1，校验摘要/sequence/审计；不改变 ack/silence。
4. **P1 切片**：MySQL 复制延迟的证据→提案→LEVEE 审批→执行→Resolution→人工评估。
5. **P2**：只有真实数据达标后才讨论 L3。

任务、验收和负例见实施计划。

## 6. 不采纳

- 在 OpsMesh 内自建第二套高危审批/回滚/审计。
- 把 `autoExecute` 或前端确认当作审批。
- 由模型决定风险等级、审批人或执行目标。
- 与 LEVEE 共享数据库“简化”协议。
- 将 OpsMesh 改名为 AI 平台，或把独立聊天页作为主工作流。

## 7. 影响

正面：

- AI 自动下发旁路被关闭，告警/任务事实仍由 OpsMesh 拥有；
- 高危变更获得 LEVEE 的审批、回滚和审计能力；
- 两仓可独立部署、独立演进，只维护一个版本化契约。

代价：

- 现有 AI 执行接口需要迁移，旧调用方会收到明确拒绝；
- 需要新增 outbox、服务身份、Resolution 存储与契约测试；
- L2 审批会增加一次人工确认，这是安全边界而非性能回归。
