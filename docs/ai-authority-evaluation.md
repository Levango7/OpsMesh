# 运维系统中大模型的定位评估：建议者 vs 决策者

> 评估日期：2026-12-09 · 评估范围：OpsMesh 控制面 AI 能力（`internal/aiops`、`internal/controlplane`、`internal/alertengine`）
> 结论先行：**大模型在企业生产运维系统中应定位为「保守的外围建议者」，不得成为「中心决策者」**——尤其对写/执行/变更类动作。OpsMesh 当前实现与此一致。

## 1. 为什么 AI 不能是决策者

- **责任无法归属**：决策者对结果负有可追责的责任。模型输出是概率性的，无主体承担「误判导致的生产损失」。一旦 AI 具备直接执行权，出错后责任链断裂，损失不可估量。
- **可解释性硬约束**：`docs/ai-design.md` L35 原则 2——所有 AI 决策须产出人读解释与置信度，禁止黑盒决策直接触发生产变更。
- **授权依据不可交给模型**：`internal/aiops/risk.go` 文件头明确——授权依据只由确定性规则决定，不由模型输出决定。模型把 high 写成 low 无效（等级只升不降，`maxRiskLevel`）。

## 2. 信任分级矩阵（OpsMesh 口径）

| 能力类型 | 信任等级 | 自动动作 | 依据 |
|---|---|---|---|
| 读/检测类（异常检测、容量预测、日志聚类） | 高 | 可自动触发告警/标记 | `docs/ai-design.md` L36 原则 3 |
| 推荐类（根因推荐、剧本生成、扩容建议） | 中 | 仅产出建议，须人工确认 | 同上 |
| 生成/执行类（修复命令下发、变更执行） | 低 | **一律进审批，AI 无直接执行权** | `internal/aiops/aiops.go` L167/L267 |

## 3. 出错兜底（已落地的四道闸）

1. **确定性风险裁决**：`internal/aiops/risk.go`——命令内容/类型/目标数由模式表判定，未知等级 fail-closed 为 high；模型等级只升不降。
2. **AI 源动作一律待审批**：`internal/controlplane/automation_eval.go` L80 起改为 `RequireApproval:true, AutoExecute:false`，任务落 `pending_approval`，agent 不可领取，须人审批（`internal/controlplane/server_tasks.go` approve/reject + 审计事件）。
3. **危险命令拦截**：`internal/aiops/remediation.go` L10-40（rm -rf/mkfs/dd/fork bomb 等直接丢弃）。
4. **失败降级与审计**：根因解析失败降级为低置信度「未知」（`internal/aiops/analyzer.go` L217）；LLM 仅对网络/429/5xx 重试 2 次（`internal/aiops/llm.go` L121）；设计原则 6 要求 AI 决策 100% 审计留痕。

## 4. 与外部产品的定位对比（未经核实，仅作对照）

- nightingale V9.x、钉钉/飞书把 AI 当核心决策者，是面向**协作/办公/告警降噪**场景的产品取舍。
- 运维**变更执行面**风险不对称（误操作不可逆），OpsMesh 保守定位是有意为之，不是「AI 只跑腿」。
- 注：上述外部产品行为未在本仓库核实，不作事实断言。

## 5. OpsMesh 现状

- **已落地**：根因分析、修复方案生成（带解释+置信度）、提案持久化 outbox（幂等/重试/退避/终态清理 #220/每租户配额 #225）、确定性风险裁决、审批流、审计、危险命令拦截。
- **已收口（P0-0 安全止血）**：`autoExecute` 直发撤销（`ErrAutoExecuteRemoved`），`executeRemediationPlan` 已从生产代码删除（仅存于结构守护测试 `internal/aiops/p0_stopping_test.go`）。
- **规划中**：AI-02 降噪、AI-05 抑制规则自动生成、AI-08 Copilot、CapacityForecaster 真实算法（当前 `capacity_ops.go` 为 echo 占位）。

## 6. 结论

AI 定位为**建议者**是负责任的默认值；对读类能力可适度放权到「自动告警」，对写/执行类能力必须保留「人审批」这一不可让渡的闸口。OpsMesh 当前实现与该定位一致，后续任何「提升 AI 权限」的改动都须先过责任归属与审批闸口评审。
