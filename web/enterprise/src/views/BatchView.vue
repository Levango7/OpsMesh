<template>
  <PageShell :title="$t('batch.title')" :desc="$t('batch.subtitle')" testid="batch" :error="store.error">
    <!-- 批量下发表单（详情页不显示） -->
    <div v-if="!canOperate && !canRead" class="muted" data-testid="write-denied-hint">{{ $t('common.write_denied') }}</div>
    <div v-if="!detailId && authStore.hasPerm('task:write')" class="card card--raised">
      <h3>{{ $t('batch.dispatch_form_title') }}</h3>
      <form @submit.prevent="confirmSubmit">
        <div class="field field--fixed">
          <label>{{ $t('batch.agent_select') }}</label>
          <div class="agent-picker">
            <div class="agent-toolbar">
              <Input v-model="agentFilter" :placeholder="$t('batch.filter_placeholder')" />
              <Button variant="ghost" size="sm" :disabled="!selectableAgents.length" @click="selectAllAgents">{{ $t('batch.select_all') }}</Button>
              <Button variant="ghost" size="sm" @click="agentIDs = []">{{ $t('batch.clear_selection') }}</Button>
              <span class="muted count">{{ agentIDs.length }} / {{ selectableAgents.length }}</span>
            </div>
            <div class="agent-list">
              <label v-for="a in filteredAgents" :key="a.agentID" class="agent-item">
                <input
                  type="checkbox"
                  :value="a.agentID"
                  v-model="agentIDs"
                  :disabled="!a.deviceID || Boolean(a.issue)"
                  :aria-label="a.agentID"
                />
                <span>{{ a.agentID }}</span>
                <small class="muted">({{ a.hostname || a.ip || '—' }})</small>
                <small v-if="a.deviceID" class="muted"> · {{ a.deviceID }}</small>
                <small v-if="a.issue" class="msg err">{{ a.issue }}</small>
              </label>
              <div v-if="!filteredAgents.length" class="muted">{{ $t('batch.no_agents') }}</div>
            </div>
          </div>
        </div>

        <div class="row-2">
          <div class="field field--fixed">
            <label>{{ $t('batch.type') }}</label>
            <Select v-model="form.type" :options="typeOptions" placeholder="shell" />
          </div>
          <div class="field field--fixed">
            <label>{{ $t('batch.command') }}</label>
            <Input v-model="form.command" :placeholder="$t('batch.command_placeholder')" required />
          </div>
        </div>
        <div class="row-2">
          <div class="field field--fixed">
            <label>{{ $t('batch.path') }}</label>
            <Input v-model="form.path" :placeholder="$t('batch.optional')" />
          </div>
          <div class="field field--fixed">
            <label>{{ $t('batch.content') }}</label>
            <Input v-model="form.content" :placeholder="$t('batch.optional')" />
          </div>
        </div>
        <div class="btnbar btnbar--bottom">
          <Button
            variant="primary"
            native-type="submit"
            :disabled="!canOperate || submitting || !selectedTargets().length"
            data-testid="batch-submit-btn"
          >
            {{ submitting ? $t('common.loading') : $t('batch.submit') }}
          </Button>
        </div>
        <p v-if="msg" role="status" aria-live="polite" :class="['msg', msgOk ? 'ok' : 'err']" data-testid="batch-result-msg">{{ msg }}</p>
      </form>
    </div>

    <!-- 当前批量详情 -->
    <div v-if="store.current" class="card card--raised">
      <div class="flowbar">
        <h3>{{ $t('batch.status_title') }} · {{ store.current.batchID || '—' }}</h3>
        <Button v-if="store.current.batchID" variant="ghost" size="sm" @click="refreshCurrent">
          <Icon name="refresh" :size="13" /> {{ $t('common.refresh') }}
        </Button>
        <Button variant="ghost" size="sm" @click="closeCurrent">{{ $t('common.close') }}</Button>
      </div>
      <p v-if="failedTasks.length" role="status" data-testid="batch-item-failures">
        {{ $t('batch.stat_failed') }}:
        <template v-for="(task, index) in failedTasks" :key="task.taskID || task.deviceID || index">
          {{ index ? '; ' : '' }}{{ task.agentID || task.deviceID || task.taskID }} — {{ failureText(task) }}
        </template>
      </p>
      <div class="stats">
        <div class="stat indigo">
          <div class="stat-v">{{ store.current.total || 0 }}</div>
          <div class="stat-l">{{ $t('batch.stat_total') }}</div>
        </div>
        <div class="stat teal">
          <div class="stat-v">{{ store.current.succeeded || 0 }}</div>
          <div class="stat-l">{{ $t('batch.stat_succeeded') }}</div>
        </div>
        <div class="stat rose">
          <div class="stat-v">{{ store.current.failed || 0 }}</div>
          <div class="stat-l">{{ $t('batch.stat_failed') }}</div>
        </div>
        <div class="stat amber">
          <div class="stat-v">{{ store.current.status || '—' }}</div>
          <div class="stat-l">{{ $t('batch.stat_status') }}</div>
        </div>
      </div>
      <Table
        :data="store.current.tasks || []"
        :columns="taskColumns"
        row-key="deviceID"
        :empty-text="$t('batch.no_tasks')"
      >
        <template #cell-taskID="{ value }"><code>{{ value || '—' }}</code></template>
        <template #cell-status="{ value, row }">
          <span :class="['status-badge', 'status-' + statusTone(row)]">{{ row.status || value }}</span>
        </template>
      </Table>
    </div>

    <!-- 历史批量 -->
    <div v-if="store.history.length" class="card card--raised">
      <h3>{{ $t('batch.history_title') }}</h3>
      <Table
        :data="store.history"
        :columns="historyColumns"
        row-key="batchID"
        :empty-text="$t('batch.no_history')"
      >
        <template #cell-batchID="{ value }"><code>{{ value }}</code></template>
        <template #cell-status="{ value }">
          <span :class="['status-badge', 'status-' + value]">{{ value }}</span>
        </template>
        <template #cell-actions="{ row }">
          <Button variant="ghost" size="sm" @click="viewBatch(row.batchID)" data-testid="batch-view-btn">{{ $t('batch.view') }}</Button>
        </template>
      </Table>
    </div>

    <!-- 错误提示 -->
    <Modal v-model="errorConfirm.show" :title="$t('common.error')">
      {{ errorConfirm.message }}
    </Modal>

    <!-- 审计整改批次4：跨设备批量下发前补确认（误点代价高）。 -->
    <ConfirmModal
      v-model="submitConfirm.show"
      data-testid="batch-submit-confirm"
      :title="$t('batch.submit')"
      :message="$t('batch.confirm_dispatch', { count: selectedTargets().length })"
      @confirm="onSubmit"
    />
  </PageShell>
</template>

<script setup>
import PageShell from '@/components/PageShell.vue'

// 批量运维页 — 选择设备 + 批量下发 + 状态查看
// 路由：/batch | /batch-exec | /batch/:id
import { ref, reactive, computed, onMounted, onUnmounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useBatchStore } from '@/stores/batch'
import { useAuthStore } from '@/stores/auth'
import { getAgents } from '@/api/device'
import { t } from '@/i18n'
import { toast } from '@/utils/toast'
import { Button, Input, Select, Table, Modal } from '@/components/ui'
import Icon from '@/components/Icon.vue'
import ConfirmModal from '@/components/ConfirmModal.vue'

const route = useRoute()
const store = useBatchStore()
const authStore = useAuthStore()
const canOperate = computed(() => authStore.hasPerm('task:write'))
const canRead = computed(() => authStore.hasPerm('task:read'))
const agents = ref([])
const agentIDs = ref([])
const agentFilter = ref('')
const form = ref({ type: 'shell', command: '', path: '', content: '' })
const msg = ref('')
const msgOk = ref(false)
const submitting = ref(false)

const errorConfirm = reactive({ show: false, message: '' })
// 审计整改批次4：批量下发确认
const submitConfirm = reactive({ show: false })

function confirmSubmit() {
  if (submitting.value || !canOperate.value || !selectedTargets().length) return
  submitConfirm.show = true
}

const detailId = computed(() => route.params.id || '')

const typeOptions = [
  { value: 'shell', label: 'shell' },
  { value: 'file', label: 'file' },
  { value: 'service', label: 'service' }
]

const allAgents = computed(() => {
  const raw = agents.value
  const records = Array.isArray(raw) ? raw : (raw?.data || raw?.agents || [])
  if (!Array.isArray(records)) return []
  const byAgent = new Map()
  for (const a of records) {
    if (!a?.agentID || byAgent.has(a.agentID)) continue
    if (a.deviceID ?? a.deviceId) {
      byAgent.set(a.agentID, { ...a, deviceID: String(a.deviceID ?? a.deviceId) })
    } else {
      // API 的 agentID 不是批量接口所需的 deviceID，不得猜测两者相等。
      byAgent.set(a.agentID, { ...a, deviceID: '', issue: t('batch.col_agent') + ': deviceID?' })
    }
  }
  return [...byAgent.values()]
})
watch(allAgents, (items) => {
  const available = new Set(items.filter((a) => a.deviceID).map((a) => a.agentID))
  agentIDs.value = agentIDs.value.filter((id) => available.has(id) && !items.find((a) => a.agentID === id)?.issue)
})
const selectableAgents = computed(() => filteredAgents.value.filter((a) => a.deviceID && !a.issue))
const filteredAgents = computed(() => {
  const q = agentFilter.value.trim().toLowerCase()
  if (!q) return allAgents.value
  return allAgents.value.filter((a) =>
    [a.agentID, a.hostname, a.ip, a.deviceID, a.issue].some((v) => v && String(v).toLowerCase().includes(q))
  )
})

function selectAllAgents() {
  agentIDs.value = selectableAgents.value.map((a) => a.agentID)
}

function selectedTargets() {
  return allAgents.value.filter((a) => a.deviceID && !a.issue && agentIDs.value.includes(a.agentID))
}
function isFailure(task) {
  const status = String(task?.status || '').toLowerCase()
  return ['failed', 'cancelled', 'partial', 'blocked', 'error'].includes(status) || Boolean(task?.error || task?.failureReason || task?.reason)
}
function failureText(task) {
  return String(task?.error || task?.failureReason || task?.reason || task?.status || 'failed')
}
function statusTone(task) {
  if (String(task?.status || '').toLowerCase() === 'partial') return 'failed'
  return isFailure(task) ? 'failed' : task?.status
}
const failedTasks = computed(() => (store.current?.tasks || []).filter(isFailure))
const taskColumns = computed(() => {
  const base = [
    { prop: 'taskID', label: t('batch.col_task_id'), slot: 'cell-taskID' },
    { prop: 'agentID', label: t('batch.col_agent'), slot: 'cell-agentID' },
    { prop: 'status', label: t('batch.col_status'), slot: 'cell-status' },
    { prop: 'output', label: t('batch.col_output') }
  ]
  return failedTasks.value.length
    ? base.map((c) => c.prop === 'output'
      ? { ...c, formatter: (value, row) => failureText(row) ?? value }
      : c)
    : base
})

let statusTimer = null
let requestGeneration = 0
function stopStatusPolling() {
  if (statusTimer) clearTimeout(statusTimer)
  statusTimer = null
}
function closeCurrent() {
  stopBatchView()
  store.current = null
}
async function fetchCurrent(id) {
  if (!id) return
  const generation = ++requestGeneration
  stopStatusPolling()
  try {
    await store.fetchStatus(id)
    if (generation !== requestGeneration || store.current?.batchID !== id) return
    if (!document.hidden && !['completed', 'failed', 'partial', 'cancelled'].includes(String(store.current.status || '').toLowerCase())) {
      if (statusTimer) clearTimeout(statusTimer)
      statusTimer = setTimeout(() => {
        statusTimer = null
        fetchCurrent(id)
      }, 1500)
    }
  } catch {
    // store 已有页面错误；不自动重试，可手动查询。
  }
}
function stopBatchView() {
  requestGeneration += 1
  stopStatusPolling()
}
function onVisibility() {
  if (!document.hidden && store.current?.batchID) fetchCurrent(store.current.batchID)
}
onMounted(() => document.addEventListener('visibilitychange', onVisibility))
onUnmounted(() => {
  stopBatchView()
  document.removeEventListener('visibilitychange', onVisibility)
})
watch(canOperate, (allowed) => {
  if (!allowed) {
    agentIDs.value = []
    agents.value = []
  }
})

const historyColumns = computed(() => [
  { prop: 'batchID', label: t('batch.col_batch_id') },
  { prop: 'total', label: t('batch.stat_total') },
  { prop: 'succeeded', label: t('batch.stat_succeeded') },
  { prop: 'failed', label: t('batch.stat_failed') },
  { prop: 'status', label: t('batch.stat_status') },
  { prop: 'actions', label: t('batch.col_actions'), width: '80px' }
])

async function onSubmit() {
  if (submitting.value) return
  const targets = selectedTargets()
  if (!canOperate.value || !targets.length) return
  submitting.value = true
  msg.value = ''
  msgOk.value = false
  try {
    const body = {
      deviceIDs: targets.map((a) => a.deviceID),
      taskType: form.value.type,
      command: form.value.command,
      path: form.value.path,
      content: form.value.content
    }
    const r = await store.exec(body)
    const items = Array.isArray(r.j?.tasks) ? r.j.tasks : []
    const failures = items.filter(isFailure)
    if (!r.j?.batchID || r.s >= 400) {
      msg.value = r.j?.error || t('batch.dispatch_failed')
      return
    }
    if (failures.length) {
      msg.value = t('batch.dispatch_failed') + ' ' + failures.length + '/' + items.length + ': ' + failures.map((item) => `${item.agentID || item.deviceID || '—'} — ${failureText(item)}`).join('; ')
    } else {
      msgOk.value = true
      msg.value = t('batch.dispatch_success', { id: r.j.batchID })
    }
    await fetchCurrent(r.j.batchID)
  } catch (e) {
    msg.value = t('batch.dispatch_failed') + (e?.j?.error || e?.message || '')
    msgOk.value = false
  } finally {
    submitting.value = false
  }
}

async function viewBatch(id) {
  try { await fetchCurrent(id) }
  catch (e) {
    errorConfirm.message = e.j?.error || t('batch.fetch_status_failed')
    errorConfirm.show = true
  }
}

async function refreshCurrent() {
  if (!store.current?.batchID) return
  try { await fetchCurrent(store.current.batchID) }
  catch (e) {
    errorConfirm.message = e.j?.error || t('batch.fetch_status_failed')
    errorConfirm.show = true
  }
}

onMounted(async () => {
  if (detailId.value) {
    try { await fetchCurrent(detailId.value) }
    catch (e) {
      errorConfirm.message = e.j?.error || t('batch.fetch_status_failed')
      errorConfirm.show = true
    }
  }
  if (canOperate.value) {
    try { agents.value = await getAgents() || [] }
    catch { toast.error('fetch agents failed') }
  }
})
</script>

<style scoped>
.flowbar h3 { margin: 0; }

.agent-picker { display: flex; flex-direction: column; gap: 8px; }
.agent-toolbar { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.count { font-size: 12px; }
.agent-list {
  display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 6px;
  max-height: 240px; overflow-y: auto;
  border: 1px solid var(--border); border-radius: var(--radius-sm); padding: 8px;
  background: var(--surface-2);
}
.agent-item {
  display: flex; align-items: center; gap: 6px;
  font-size: 12.5px; cursor: pointer; padding: 2px 0;
}
.agent-item small { color: var(--text-3); }

.stats { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; margin-bottom: 14px; }
.stat {
  background: var(--surface); border: 1px solid var(--border);
  border-radius: var(--radius); padding: 12px 14px;
  border-top: 3px solid var(--accent);
}

.status-badge { font-size: 11.5px; font-weight: 600; padding: 2px 8px; border-radius: 999px; }
.status-pending { background: var(--accent-soft); color: var(--accent); }
.status-running { background: var(--accent-soft); color: var(--accent); }
.status-completed { background: var(--ok-soft); color: var(--ok); }
.status-failed { background: var(--fail-soft); color: var(--fail); }
.status-cancelled { background: var(--surface-3); color: var(--text-3); }

@media (max-width: 768px) {
  .stats { grid-template-columns: repeat(2, 1fr); }
  .row-2 { grid-template-columns: 1fr; }
}
</style>
