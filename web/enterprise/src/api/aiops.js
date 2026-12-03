// AIOps 相关 API — 故障根因分析 + 智能修复生成 + 自然语言运维 + 提案提交
//
// Endpoint 契约（后端 internal/aiops/handler.go，mux 已在 controlplane server_lifecycle.go 注册）：
//   - POST /api/v1/aiops/analyze      告警根因分析 → {category, component, description, confidence, evidence}
//   - POST /api/v1/aiops/remediate    生成修复方案 → {title, steps[], commands[], dagNodes[], safety}
//   - POST /api/v1/aiops/remediate-nl 自然语言转结构化任务 → {title, steps[], commands[]}
//   - POST /api/v1/aiops/execute      修复方案**预检**（不创建任务） → {results[], proposed, blocked, total, notice}
//   - POST /api/v1/aiops/propose      生成 ai-change/v1 ChangeProposal → {proposal, proposal_digest, risk, approvalRequired, blocked, delivery?}
//   - GET  /api/v1/aiops/deliveries   高危提案的持久投递队列 → {deliveries[], count}
//   - GET  /api/v1/aiops/status        引擎状态 → {enabled, provider, model, stats, lastErr, outbox}
//
// P0-2（2026-12-03）：propose 统一输出 ai-change/v1 ChangeProposal，
// 包含 proposal_id、proposal_digest、证据、目标、风险路由与候选 workflow_draft；
// 不创建任务，也不把 autoExecute 当授权。execute 端点仍只用于预检。
// P0-3：route=levee 的高危提案先写持久 outbox（delivery.state=pending/retry/...），
// 由控制面后台租约投递；delivery 只表示投递事实，不代表审批或执行。
import { getJSON, postJSON, LONG_TASK_TIMEOUT } from './request'

export const getAIOpsStatus = () => getJSON('/aiops/status')

// 审计整改批次22：LLM 分析走长超时（120s）
export const analyzeAIOps = (body) => postJSON('/aiops/analyze', body, undefined, { timeout: LONG_TASK_TIMEOUT })

export const generateRemediation = (body) => postJSON('/aiops/remediate', body, undefined, { timeout: LONG_TASK_TIMEOUT })

export const generateRemediationNL = (body) => postJSON('/aiops/remediate-nl', body, undefined, { timeout: LONG_TASK_TIMEOUT })

// executeRemediation 预检修复方案：不创建任何任务，只返回逐条命令的裁决结果。
export const executeRemediation = (body) => postJSON('/aiops/execute', body, undefined, { timeout: LONG_TASK_TIMEOUT })

// proposeRemediation 提交真实 Alert/Evidence 与 Plan，返回可校验 ChangeProposal。
export const proposeRemediation = (body) => postJSON('/aiops/propose', body, undefined, { timeout: LONG_TASK_TIMEOUT })

export const getAIOpsExecutions = () => getJSON('/aiops/executions')
