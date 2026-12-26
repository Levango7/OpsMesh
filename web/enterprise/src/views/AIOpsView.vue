<template>
  <PageShell :title="$t('aiops.title')" :desc="$t('aiops.desc')" testid="aiops" :error="status.error">
    <div v-if="!canWrite" class="muted" data-testid="write-denied-hint">{{ $t('common.write_denied') }}</div>
    <!-- 引擎状态卡片 -->
    <div class="metrics-row metrics-row--four">
      <MetricsCard :title="$t('aiops.status_enabled')" icon="info" accent="--indigo">
        <div class="metric-value">{{ status.enabled ? $t('common.yes') : $t('common.no') }}</div>
        <div class="metric-sub">{{ status.provider }} · {{ status.model }}</div>
      </MetricsCard>
      <MetricsCard :title="$t('aiops.analyzes')" icon="alerts">
        <div class="metric-value">{{ status.stats.analyzesTotal }}</div>
      </MetricsCard>
      <MetricsCard :title="$t('aiops.remediations')" icon="task">
        <div class="metric-value">{{ status.stats.remediations }}</div>
      </MetricsCard>
      <MetricsCard :title="$t('aiops.executed')" icon="play">
        <div class="metric-value">{{ status.stats.executedRemediations }}</div>
      </MetricsCard>
    </div>

    <div class="tabs">
      <Button variant="primary" size="md" :class="{ active: activeTab === 'analyze' }" @click="activeTab = 'analyze'">{{ $t('aiops.tab_analyze') }}</Button>
      <Button variant="primary" size="md" :class="{ active: activeTab === 'remediate' }" @click="activeTab = 'remediate'">{{ $t('aiops.tab_remediate') }}</Button>
      <Button variant="primary" size="md" :class="{ active: activeTab === 'nl' }" @click="activeTab = 'nl'">{{ $t('aiops.tab_nl') }}</Button>
      <Button variant="primary" size="md" :class="{ active: activeTab === 'execute' }" @click="activeTab = 'execute'">{{ $t('aiops.tab_execute') }}</Button>
      <Button variant="primary" size="md" :class="{ active: activeTab === 'history' }" @click="activeTab = 'history'">{{ $t('aiops.tab_history') }}</Button>
    </div>

    <!-- Tab 1: 故障根因分析 -->
    <div v-if="activeTab === 'analyze'" class="card">
      <div class="flowbar">
        <h3 class="card__title">{{ $t('aiops.analyze_title') }}</h3>
        <Button variant="primary" size="sm" @click="runAnalyze" data-testid="aiops-analyze-btn" :disabled="!canWrite" :title="canWrite ? '' : $t('common.write_denied')">{{ $t('aiops.analyze_run') }}</Button>
        <Button variant="ghost" size="sm" @click="loadStatus">↻ {{ $t('common.refresh') }}</Button>
      </div>

      <div class="form-grid">
        <div class="form-field">
          <label>{{ $t('aiops.alert_id') }}</label>
          <input v-model="analyzeReq.alert.alertID" placeholder="al-001" />
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.device_id') }}</label>
          <input v-model="analyzeReq.alert.deviceID" placeholder="dev-web-01" />
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.severity') }}</label>
          <select v-model="analyzeReq.alert.severity">
            <option>critical</option>
            <option>warning</option>
            <option>info</option>
          </select>
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.metric') }}</label>
          <input v-model="analyzeReq.alert.metric" placeholder="cpu_usage" />
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.message') }}</label>
          <textarea v-model="analyzeReq.alert.message" placeholder="CPU 使用率持续超过阈值"></textarea>
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.logs') }}</label>
          <textarea v-model="analyzeLogText" placeholder="每行一条日志：[时间] [级别] [来源] 消息"></textarea>
        </div>
      </div>

      <div v-if="analyzeLoading" class="muted">{{ $t('common.analyzing') }}</div>

      <div v-if="rootCause" class="result-box">
        <h4>{{ $t('aiops.root_cause') }}</h4>
        <div class="result-row"><span>{{ $t('aiops.category') }}:</span> {{ rootCause.category }}</div>
        <div class="result-row"><span>{{ $t('aiops.component') }}:</span> {{ rootCause.component }}</div>
        <div class="result-row"><span>{{ $t('aiops.description') }}:</span> {{ rootCause.description }}</div>
        <div class="result-row"><span>{{ $t('aiops.confidence') }}:</span> {{ (rootCause.confidence * 100).toFixed(0) }}%</div>
        <div class="result-row"><span>{{ $t('aiops.evidence') }}:</span> <ul><li v-for="(e, i) in rootCause.evidence" :key="i">{{ e }}</li></ul></div>
        <Button variant="primary" size="sm" @click="useRootCause(rootCause)" data-testid="aiops-use-root-cause" :disabled="!canWrite" :title="canWrite ? '' : $t('common.write_denied')">{{ $t('aiops.use_for_remediation') }}</Button>
      </div>
    </div>

    <!-- Tab 2: 智能修复方案 -->
    <div v-if="activeTab === 'remediate'" class="card">
      <div class="flowbar">
        <h3 class="card__title">{{ $t('aiops.remediate_title') }}</h3>
        <Button variant="primary" size="sm" @click="runRemediate" data-testid="aiops-remediate-btn" :disabled="!canWrite" :title="canWrite ? '' : $t('common.write_denied')">{{ $t('aiops.remediate_run') }}</Button>
        <Button variant="ghost" size="sm" @click="loadStatus">↻ {{ $t('common.refresh') }}</Button>
      </div>

      <div class="form-grid">
        <div class="form-field">
          <label>{{ $t('aiops.root_cause_desc') }}</label>
          <textarea v-model="remediateReq.rootCause.description" placeholder="nginx 进程异常退出"></textarea>
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.category') }}</label>
          <input v-model="remediateReq.rootCause.category" placeholder="软件" />
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.component') }}</label>
          <input v-model="remediateReq.rootCause.component" placeholder="nginx" />
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.confidence') }}</label>
          <input v-model.number="remediateReq.rootCause.confidence" type="number" min="0" max="1" step="0.1" />
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.risk_tolerance') }}</label>
          <select v-model="remediateReq.constraints.riskTolerance">
            <option>low</option>
            <option>medium</option>
            <option>high</option>
          </select>
        </div>
        <div class="form-field">
          <label>{{ $t('aiops.require_approval') }}</label>
          <input type="checkbox" v-model="remediateReq.constraints.requireApproval" />
        </div>
      </div>

      <div v-if="remediateLoading" class="muted">{{ $t('common.generating') }}</div>

      <div v-if="remediationPlan" class="result-box">
        <h4>{{ $t('aiops.plan_title') }}: {{ remediationPlan.title }}</h4>
        <div class="result-row"><span>{{ $t('aiops.estimated_time') }}:</span> {{ remediationPlan.estimatedTime }}</div>
        <div class="result-row"><span>{{ $t('aiops.risk_level') }}:</span> {{ remediationPlan.safety.riskLevel }}</div>
        <div class="result-row"><span>{{ $t('aiops.requires_confirm') }}:</span> {{ remediationPlan.safety.requiresConfirm ? $t('common.yes') : $t('common.no') }}</div>

        <h5>{{ $t('aiops.steps') }}</h5>
        <ul>
          <li v-for="(s, i) in remediationPlan.steps" :key="i">
            <b>{{ s.order }}.</b> {{ s.title }} — {{ s.action }} <span class="muted">[{{ s.target }}]</span>
            <div class="muted" v-if="s.command">{{ s.command }}</div>
          </li>
        </ul>

        <h5>{{ $t('aiops.commands') }}</h5>
        <ul>
          <li v-for="(c, i) in remediationPlan.commands" :key="i">
            <code>{{ c.command }}</code> <span class="muted">[agent={{ c.agentID }} timeout={{ c.timeout }}s]</span>
          </li>
        </ul>

        <div v-if="remediationPlan.safety.notes.length" class="muted">
          <b>{{ $t('aiops.safety_notes') }}:</b>
          <ul>
            <li v-for="(n, i) in remediationPlan.safety.notes" :key="i">{{ n }}</li>
          </ul>
        </div>

        <Button variant="primary" size="sm" @click="askPropose(remediationPlan)" :disabled="!canWrite || executing" data-testid="aiops-propose-plan-btn" :title="canWrite ? '' : $t('common.write_denied')">
          {{ executing ? $t('aiops.proposing') : $t('aiops.propose_plan') }}
        </Button>
        <div class="muted proposal-hint">{{ $t('aiops.propose_hint') }}</div>
      </div>
    </div>

    <!-- Tab 3: 自然语言任务 -->
    <div v-if="activeTab === 'nl'" class="card">
      <div class="flowbar">
        <h3 class="card__title">{{ $t('aiops.nl_title') }}</h3>
        <Button variant="primary" size="sm" @click="runNL" data-testid="aiops-nl-btn" :disabled="!canWrite" :title="canWrite ? '' : $t('common.write_denied')">{{ $t('aiops.nl_run') }}</Button>
      </div>

      <div class="form-field">
        <label>{{ $t('aiops.nl_input') }}</label>
        <textarea v-model="nlInput" placeholder="例如：重启设备 dev-web-01 的 nginx 服务"></textarea>
      </div>

      <div v-if="nlLoading" class="muted">{{ $t('common.generating') }}</div>

      <div v-if="nlPlan" class="result-box">
        <h4>{{ $t('aiops.nl_plan_title') }}</h4>
        <ul>
          <li v-for="(c, i) in nlPlan.commands" :key="i">
            <code>{{ c.command }}</code> <span class="muted">[agent={{ c.agentID }}]</span>
          </li>
        </ul>
        <Button variant="primary" size="sm" @click="askPropose(nlPlan)" data-testid="aiops-propose-nl-btn" :disabled="!canWrite || executing" :title="canWrite ? '' : $t('common.write_denied')">{{ executing ? $t('aiops.proposing') : $t('aiops.propose_plan') }}</Button>
      </div>
    </div>

    <!-- Tab 4: 自动执行 -->
    <div v-if="activeTab === 'execute'" class="card">
      <div class="flowbar">
        <h3 class="card__title">{{ $t('aiops.execute_title') }}</h3>
        <p class="hint">{{ $t('aiops.execute_hint') }}</p>
      </div>

      <div v-if="proposalResult" class="result-box" data-testid="aiops-change-proposal-result">
        <h4>ChangeProposal: {{ proposalResult.proposal.proposal_id }}</h4>
        <div class="result-row"><span>{{ $t('aiops.proposal_digest') }}:</span> <code>{{ proposalResult.proposal_digest }}</code></div>
        <div class="result-row"><span>{{ $t('aiops.route') }}:</span> {{ proposalResult.proposal.routing_context.route }}</div>
        <div class="result-row"><span>{{ $t('aiops.risk_floor') }}:</span> {{ proposalResult.proposal.routing_context.risk_floor }}</div>
        <div class="result-row"><span>{{ $t('aiops.evidence') }}:</span> {{ proposalResult.proposal.evidence.length }}</div>
        <div class="result-row"><span>{{ $t('aiops.target_count') }}:</span> {{ proposalResult.proposal.target_scope.targets.length }}</div>
        <div class="result-row"><span>{{ $t('aiops.expires_at') }}:</span> {{ proposalResult.proposal.expires_at }}</div>
        <div v-if="proposalResult.delivery" class="result-row" data-testid="aiops-proposal-delivery">
          <span>{{ $t('aiops.delivery_state') }}:</span> {{ proposalResult.delivery.state }}
          <span v-if="proposalResult.delivery.id" class="muted"> · {{ $t('aiops.delivery_id') }}: </span>
          <code v-if="proposalResult.delivery.id">{{ proposalResult.delivery.id }}</code>
          <span v-if="proposalResult.delivery.lastError" class="muted"> · {{ proposalResult.delivery.lastError }}</span>
        </div>
        <div v-else class="result-row warn" data-testid="aiops-proposal-local-preview">
          {{ $t('aiops.proposal_local_preview') }}
        </div>
      </div>

      <div v-if="executeResults.length" class="result-box">
        <h4>{{ $t('aiops.execute_results') }}</h4>
        <div class="result-row"><span>{{ $t('aiops.total') }}:</span> {{ executeResults.length }}</div>
        <div class="result-row"><span>{{ $t('aiops.dispatched') }}:</span> {{ executeStats.dispatched }}</div>
        <ul>
          <li v-for="(r, i) in executeResults" :key="i">
            <b>{{ r.commandID }}</b>: <span :class="{ ok: r.status === 'pending_approval', warn: r.status === 'blocked' }">{{ r.status }}</span>
            <span v-if="r.taskID">taskID={{ r.taskID }}</span>
            <span v-if="r.agentID">agent={{ r.agentID }}</span>
            <span v-if="r.reason" class="muted">— {{ r.reason }}</span>
          </li>
        </ul>
      </div>
      <div v-else class="muted">{{ $t('aiops.execute_no_results') }}</div>
    </div>

    <!-- Tab 5: 执行历史 -->
    <div v-if="activeTab === 'history'" class="card">
      <div class="flowbar">
        <h3 class="card__title">{{ $t('aiops.history_title') }}</h3>
        <Button variant="ghost" size="sm" @click="loadExecutions">↻ {{ $t('common.refresh') }}</Button>
      </div>

      <div v-if="executionsLoading" class="muted">{{ $t('common.loading') }}</div>
      <div v-else-if="executions.length === 0" class="muted">{{ $t('aiops.history_no_data') }}</div>
      <div v-else class="table-scroll">
        <table class="data-table">
          <thead>
            <tr>
              <th>{{ $t('aiops.history_id') }}</th>
              <th>{{ $t('aiops.history_title') }}</th>
              <th>{{ $t('aiops.history_total') }}</th>
              <th>{{ $t('aiops.history_dispatched') }}</th>
              <th>{{ $t('aiops.history_time') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(rec, i) in executions" :key="i">
              <td>{{ rec.id }}</td>
              <td>{{ rec.planTitle }}</td>
              <td>{{ rec.total }}</td>
              <td>{{ rec.dispatched }}</td>
              <td>{{ rec.createdAt }}</td>
            </tr>
          </tbody>
        </table>
        <div class="result-box" v-if="selectedExec">
          <h4>{{ $t('aiops.history_detail') }}: {{ selectedExec.planTitle }}</h4>
          <ul>
            <li v-for="(r, i) in selectedExec.results" :key="i">
              <b>{{ r.commandID }}</b>: <span :class="{ ok: r.status === 'pending_approval', warn: r.status === 'blocked' }">{{ r.status }}</span>
              <span v-if="r.taskID">taskID={{ r.taskID }}</span>
              <span v-if="r.agentID">agent={{ r.agentID }}</span>
              <span v-if="r.reason" class="muted">— {{ r.reason }}</span>
            </li>
          </ul>
        </div>
      </div>
    </div>
    <ConfirmModal
      v-model="executeConfirm.show"
      data-testid="aiops-propose-confirm-modal"
      :title="$t('aiops.propose_plan')"
      :message="$t('aiops.propose_confirm')"
      @confirm="onExecuteConfirm"
    />
  </PageShell>
</template>

<script setup>
import { reactive, ref, computed, onMounted } from 'vue'
import { useAuthStore } from '@/stores/auth'
import PageShell from '@/components/PageShell.vue'
import { getAIOpsStatus, analyzeAIOps, generateRemediation, generateRemediationNL, proposeRemediation, getAIOpsExecutions } from '@/api/aiops'
import { t } from '@/i18n'
import { toast } from '@/utils/toast'
import ConfirmModal from '@/components/ConfirmModal.vue'
import MetricsCard from '@/components/MetricsCard.vue'
import Button from "@/components/ui/Button.vue"

const status = reactive({
  enabled: false,
  provider: '',
  model: '',
  stats: { analyzesTotal: 0, remediations: 0, nlParses: 0, executedRemediations: 0 },
  error: ''
})

const activeTab = ref('analyze')

// 写操作门：分析/修复/执行均需 aiops:write。
const auth = useAuthStore()
const canWrite = computed(() => auth.hasPerm('aiops:write'))

// 分析状态
const analyzeLoading = ref(false)
const analyzeReq = reactive({
  alert: { alertID: '', deviceID: '', severity: 'critical', metric: '', message: '' },
  metrics: {},
  logs: []
})
const analyzeLogText = ref('')
const rootCause = ref(null)

// 修复状态
const remediateLoading = ref(false)
const remediateReq = reactive({
  rootCause: { category: '', component: '', description: '', confidence: 0.9, evidence: [] },
  deviceContext: {},
  constraints: { maxSteps: 5, riskTolerance: 'low', requireApproval: true, timeoutSec: 30 }
})
const remediationPlan = ref(null)

// 自然语言状态
const nlLoading = ref(false)
const nlInput = ref('')
const nlPlan = ref(null)
const proposalResult = ref(null)

// 执行状态
const executeResults = reactive([])
const executeStats = reactive({ dispatched: 0, total: 0 })
// 提案提交期间禁用两个入口，并在函数入口防重入，覆盖确认框连点与程序化重复调用。
const executing = ref(false)

// P0-2：AI 输出统一为 ai-change/v1 ChangeProposal，包含证据、目标、风险路由和摘要，
// 不再把待审批任务当成跨产品提案，也不在页面上伪造 TaskID。
const executeConfirm = reactive({ show: false, plan: null })
function askPropose(plan) {
  executeConfirm.plan = plan
  executeConfirm.show = true
}
async function onExecuteConfirm() {
  const plan = executeConfirm.plan
  executeConfirm.show = false
  if (!plan) return
  await proposePlan(plan)
}

// 执行历史
const executionsLoading = ref(false)
const executions = reactive([])
const selectedExec = ref(null)

async function loadStatus() {
  try {
    Object.assign(status, await getAIOpsStatus())
  } catch (e) {
    status.error = e.j?.error || e.s
  }
}

async function loadExecutions() {
  executionsLoading.value = true
  try {
    const resp = await getAIOpsExecutions()
    executions.splice(0, executions.length, ...resp.executions)
  } catch (e) {
    status.error = e.j?.error || e.s
  } finally {
    executionsLoading.value = false
  }
}

async function runAnalyze() {
  analyzeLoading.value = true
  rootCause.value = null
  try {
    analyzeReq.logs = analyzeLogText.value.split('\n').filter(l => l.trim()).map(l => {
      const parts = l.split(/\s+/, 3)
      return { timestamp: new Date().toISOString(), level: parts[0] || 'INFO', source: parts[1] || 'system', message: parts[2] || l }
    })
    const rc = await analyzeAIOps(analyzeReq)
    rootCause.value = rc
  } catch (e) {
    toast.error((e.j && e.j.error) || t('common.error'))
  } finally {
    analyzeLoading.value = false
  }
}

function useRootCause(rc) {
  remediateReq.rootCause.category = rc.category
  remediateReq.rootCause.component = rc.component
  remediateReq.rootCause.description = rc.description
  remediateReq.rootCause.confidence = rc.confidence
  remediateReq.rootCause.evidence = rc.evidence
  activeTab.value = 'remediate'
}

async function runRemediate() {
  remediateLoading.value = true
  remediationPlan.value = null
  try {
    const plan = await generateRemediation(remediateReq)
    remediationPlan.value = plan
  } catch (e) {
    toast.error((e.j && e.j.error) || t('common.error'))
  } finally {
    remediateLoading.value = false
  }
}

async function runNL() {
  nlLoading.value = true
  nlPlan.value = null
  try {
    const plan = await generateRemediationNL({ input: nlInput.value, devices: [] })
    nlPlan.value = plan
  } catch (e) {
    toast.error((e.j && e.j.error) || t('common.error'))
  } finally {
    nlLoading.value = false
  }
}

// proposePlan 生成 ai-change/v1 ChangeProposal，不创建任务。
// analyzeReq.alert 是机器事实来源，后端据此生成有界证据引用。
async function proposePlan(plan) {
  if (executing.value) return
  executing.value = true
  try {
    const resp = await proposeRemediation({ plan, alert: analyzeReq.alert })
    proposalResult.value = resp
    const proposal = resp.proposal
    executeResults.splice(0, executeResults.length, {
      commandID: proposal.proposal_id,
      taskID: '',
      agentID: '',
      status: proposal.routing_context.route,
      reason: `${resp.risk.level} · ${resp.proposal_digest}`
    })
    executeStats.dispatched = 0
    executeStats.total = 1 + (resp.blocked || 0)
    if (activeTab.value !== 'execute') activeTab.value = 'execute'
    toast.success(t('aiops.propose_success'))
  } catch (e) {
    toast.error((e.j && e.j.error) || t('common.error'))
  } finally {
    executing.value = false
  }
}

onMounted(() => {
  loadStatus()
  loadExecutions()
})
</script>

<style scoped>

.tabs { display: flex; gap: 8px; margin-bottom: 14px; border-bottom: 1px solid var(--border); padding-bottom: 8px; }
.tabs button {
  background: none; border: none; border-bottom: 2px solid transparent;
  padding: 6px 12px; cursor: pointer; font-size: 13px; color: var(--text-2);
}
.tabs button.active { border-bottom-color: var(--accent); color: var(--accent); font-weight: 600; }
.form-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 12px; margin-bottom: 14px; }
.form-field { display: flex; flex-direction: column; gap: 4px; }
.form-field label { display: block; font-size: 12px; color: var(--text-2); }
.form-field input, .form-field select, .form-field textarea {
  padding: 6px 8px; border: 1px solid var(--border); border-radius: var(--radius-sm); font-size: 13px;
}
.form-field textarea { resize: vertical; min-height: 80px; }
.result-box { margin-top: 12px; padding: 12px; background: var(--muted-soft); border-radius: var(--radius-sm); }

/* P0-2：ChangeProposal 的证据与治理语义提示，不创建任务。 */
.proposal-hint { margin-top: 6px; font-size: 12px; color: var(--text-2); }
.result-row { display: flex; justify-content: space-between; margin: 4px 0; font-size: 13px; }
.result-row span:first-child { color: var(--text-2); }
.metric-sub { font-size: 11px; color: var(--text-2); margin-top: 2px; }
.ok { color: var(--ok); }
.warn { color: var(--fail); }
ul { margin: 6px 0; padding-left: 20px; }
code { background: var(--muted); padding: 2px 6px; border-radius: var(--radius-sm); font-size: 12px; }

.data-table th, .data-table td { border: 1px solid var(--border); padding: 6px 8px; text-align: left; }
.data-table th { background: var(--muted); color: var(--text-2); font-size: 12px; }

/* 审计整改批次3：原生表格纳入统一横向滚动容器（此前窄屏撑破卡片）。 */
.table-scroll { overflow-x: auto; }
.table-scroll table { min-width: 560px; }

@media (max-width: 768px) { .metrics-row { grid-template-columns: repeat(2, 1fr); } }
</style>