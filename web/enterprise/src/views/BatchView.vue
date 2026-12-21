<template>
  <PageShell :title="$t('batch.title')" :desc="$t('batch.subtitle')" testid="batch" :error="store.error">
    <!-- 批量下发表单（详情页不显示） -->
    <div v-if="!authStore.hasPerm('task:write')" class="muted" data-testid="write-denied-hint">{{ $t('common.write_denied') }}</div>
    <div v-if="!detailId && authStore.hasPerm('task:write')" class="card card--raised">
      <h3>{{ $t('batch.dispatch_form_title') }}</h3>
      <form @submit.prevent="confirmSubmit">
        <div class="field field--fixed">
          <label>{{ $t('batch.agent_select') }}</label>
          <div class="agent-picker">
            <div class="agent-toolbar">
              <Input v-model="deviceFilter" :placeholder="$t('batch.filter_placeholder')" />
              <Button variant="ghost" size="sm" @click="selectAllDevices">{{ $t('batch.select_all') }}</Button>
              <Button variant="ghost" size="sm" @click="deviceIDs = []">{{ $t('batch.clear_selection') }}</Button>
              <span class="muted count">{{ deviceIDs.length }} / {{ filteredDevices.length }}</span>
            </div>
            <div class="agent-list">
              <label v-for="d in filteredDevices" :key="d.deviceID" class="agent-item">
                <input type="checkbox" :value="d.deviceID" v-model="deviceIDs" />
                <span>{{ d.deviceID }}</span>
                <small class="muted">({{ d.hostname || d.ip || '—' }})</small>
              </label>
              <div v-if="!filteredDevices.length" class="muted">{{ $t('batch.no_agents') }}</div>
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
            :disabled="!authStore.hasPerm('task:write') || submitting || !deviceIDs.length"
            data-testid="batch-submit-btn"
          >
            {{ submitting ? $t('common.loading') : $t('batch.submit') }}
          </Button>
        </div>
        <p v-if="msg" :class="['msg', msgOk ? 'ok' : 'err']" data-testid="batch-result-msg">{{ msg }}</p>
      </form>
    </div>

    <!-- 当前批量详情 -->
    <div v-if="store.current" class="card card--raised">
      <div class="flowbar">
        <h3>{{ $t('batch.status_title') }} · {{ store.current.batchID || '—' }}</h3>
        <Button v-if="store.current.batchID" variant="ghost" size="sm" @click="refreshCurrent">
          <Icon name="refresh" :size="13" /> {{ $t('common.refresh') }}
        </Button>
        <Button variant="ghost" size="sm" @click="store.clearCurrent()">{{ $t('common.close') }}</Button>
      </div>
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
        row-key="taskID"
        :empty-text="$t('batch.no_tasks')"
      >
        <template #cell-taskID="{ value }"><code>{{ value }}</code></template>
        <template #cell-status="{ value }">
          <span :class="['status-badge', 'status-' + value]">{{ value }}</span>
        </template>
        <template #cell-error="{ value }">
          <span v-if="value" class="error-text">{{ value }}</span>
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
      :message="$t('batch.confirm_dispatch', { count: deviceIDs.length })"
      @confirm="onSubmit"
    />
  </PageShell>
</template>

<script setup>
import PageShell from '@/components/PageShell.vue'

// 批量运维页 — 选择设备 + 批量下发 + 状态查看
// 路由：/batch | /batch-exec | /batch/:id
import { ref, reactive, computed, onMounted } from 'vue'
import { useRoute } from 'vue-router'
import { useBatchStore } from '@/stores/batch'
import { useAuthStore } from '@/stores/auth'
import { getDevices } from '@/api/device'
import { t } from '@/i18n'
import { toast } from '@/utils/toast'
import { Button, Input, Select, Table, Modal } from '@/components/ui'
import Icon from '@/components/Icon.vue'
import ConfirmModal from '@/components/ConfirmModal.vue'

const route = useRoute()
const store = useBatchStore()
const authStore = useAuthStore()
const devices = ref([])
const deviceIDs = ref([])
const deviceFilter = ref('')
const form = ref({ type: 'shell', command: '', path: '', content: '' })
const msg = ref('')
const msgOk = ref(false)
const submitting = ref(false)

const errorConfirm = reactive({ show: false, message: '' })
// 审计整改批次4：批量下发确认
const submitConfirm = reactive({ show: false })

function confirmSubmit() {
  if (submitting.value || !deviceIDs.value.length) return
  submitConfirm.show = true
}

const detailId = computed(() => route.params.id || '')

const typeOptions = [
  { value: 'shell', label: 'shell' },
  { value: 'file', label: 'file' },
  { value: 'service', label: 'service' }
]

const filteredDevices = computed(() => {
  const q = deviceFilter.value.trim().toLowerCase()
  if (!q) return devices.value
  return devices.value.filter((d) =>
    (d.deviceID && d.deviceID.toLowerCase().includes(q)) ||
    (d.hostname && d.hostname.toLowerCase().includes(q)) ||
    (d.ip && d.ip.toLowerCase().includes(q)) ||
    (d.agentID && d.agentID.toLowerCase().includes(q))
  )
})

function selectAllDevices() {
  deviceIDs.value = filteredDevices.value.map((d) => d.deviceID)
}

const taskColumns = computed(() => [
  { prop: 'deviceID', label: t('batch.col_device') },
  { prop: 'taskID', label: t('batch.col_task_id') },
  { prop: 'status', label: t('batch.col_status') },
  { prop: 'error', label: t('batch.col_error') }
])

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
  if (!deviceIDs.value.length) return
  submitting.value = true
  msg.value = ''
  try {
    const body = {
      deviceIDs: deviceIDs.value,
      taskType: form.value.type,
      command: form.value.command,
      path: form.value.path,
      content: form.value.content
    }
    const r = await store.exec(body)
    const j = r.j || {}
    const tasks = Array.isArray(j.tasks) ? j.tasks : null
    if (!j.batchID || !tasks || tasks.length === 0) {
      msg.value = t('batch.dispatch_failed') + (j.error || 'no tasks returned')
      msgOk.value = false
    } else {
      const failed = tasks.filter((item) => item.status === 'failed' || item.error)
      if (failed.length === 0) {
        msg.value = t('batch.dispatch_success', { id: j.batchID })
        msgOk.value = true
      } else {
        msg.value = t('batch.dispatch_partial', {
          id: j.batchID,
          total: tasks.length,
          succeeded: tasks.length - failed.length,
          failed: failed.length,
          errors: failed.map((item) => `${item.deviceID || '?'}: ${item.error || item.status}`).join('; ')
        })
        msgOk.value = false
      }
      try { await store.fetchStatus(j.batchID) }
      catch (e) {
        errorConfirm.message = e.j?.error || t('batch.fetch_status_failed')
        errorConfirm.show = true
      }
    }
  } catch (e) {
    msg.value = t('batch.dispatch_failed') + (e.j?.error || e.message || '')
    msgOk.value = false
  } finally {
    submitting.value = false
  }
}

async function viewBatch(id) {
  try { await store.fetchStatus(id) }
  catch (e) {
    errorConfirm.message = e.j?.error || t('batch.fetch_status_failed')
    errorConfirm.show = true
  }
}

async function refreshCurrent() {
  if (!store.current?.batchID) return
  try { await store.fetchStatus(store.current.batchID) }
  catch (e) {
    errorConfirm.message = e.j?.error || t('batch.fetch_status_failed')
    errorConfirm.show = true
  }
}

onMounted(async () => {
  if (detailId.value) {
    try { await store.fetchStatus(detailId.value) }
    catch (e) {
      errorConfirm.message = e.j?.error || t('batch.fetch_status_failed')
      errorConfirm.show = true
    }
  }
  try {
    const segments = await getDevices() || {}
    devices.value = Object.values(segments).flatMap((arr) =>
      (Array.isArray(arr) ? arr : []).filter((d) => d && d.deviceID && !d.retired)
    )
  } catch { toast.error('fetch devices failed') }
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
.error-text { color: var(--fail); font-size: 12px; }

@media (max-width: 768px) {
  .stats { grid-template-columns: repeat(2, 1fr); }
  .row-2 { grid-template-columns: 1fr; }
}
</style>
