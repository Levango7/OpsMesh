// AIOps 相关 API — 故障根因分析 + 智能修复生成 + 自然语言运维 + 提案提交
//
// Endpoint 契约（后端 internal/aiops/handler.go，mux 已在 controlplane server_lifecycle.go 注册）：
//   - POST /api/v1/aiops/analyze      告警根因分析 → {category, component, description, confidence, evidence}
//   - POST /api/v1/aiops/remediate    生成修复方案 → {title, steps[], commands[], dagNodes[], safety}
//   - POST /api/v1/aiops/remediate-nl 自然语言转结构化任务 → {title, steps[], commands[]}
//   - POST /api/v1/aiops/execute      修复方案**预检**（不创建任务） → {results[], proposed, blocked, total, notice}
//   - POST /api/v1/aiops/propose      提交 AI 修复**提案**为待审批任务 → {tasks[], risk, approvalRequired, blocked}
//   - GET  /api/v1/aiops/status        引擎状态 → {enabled, provider, model, stats, lastErr}
//
// P0-0 安全止血（2026-12-02）：AI 不再有任何直达执行的路径。
// 修复命令只能经 propose 提交为**待审批任务**（后端强制 ApprovalRequired=true
// ⇒ pending_approval ⇒ agent 领不到），由管理员在任务审批页批准后才执行。
// execute 端点保留为**预检**（只裁决、不落任务）；旧调用方若仍传 autoExecute=true
// 会收到明确错误（auto_execute_removed）。
import { getJSON, postJSON, LONG_TASK_TIMEOUT } from './request'

export const getAIOpsStatus = () => getJSON('/aiops/status')

// 审计整改批次22：LLM 分析走长超时（120s）
export const analyzeAIOps = (body) => postJSON('/aiops/analyze', body, undefined, { timeout: LONG_TASK_TIMEOUT })

export const generateRemediation = (body) => postJSON('/aiops/remediate', body, undefined, { timeout: LONG_TASK_TIMEOUT })

export const generateRemediationNL = (body) => postJSON('/aiops/remediate-nl', body, undefined, { timeout: LONG_TASK_TIMEOUT })

// executeRemediation 预检修复方案：不创建任何任务，只返回逐条命令的裁决结果。
export const executeRemediation = (body) => postJSON('/aiops/execute', body, undefined, { timeout: LONG_TASK_TIMEOUT })

// proposeRemediation 提交 AI 修复提案为待审批任务（后端强制需审批）。
export const proposeRemediation = (body) => postJSON('/aiops/propose', body, undefined, { timeout: LONG_TASK_TIMEOUT })

export const getAIOpsExecutions = () => getJSON('/aiops/executions')
