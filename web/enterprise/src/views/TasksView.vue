<template>
  <PageShell
    :title="$t('tasks.title')"
    :desc="$t('tasks.subtitle')"
    testid="tasks"
    :error="store.error"
  >
    <div class="card" v-if="authStore.hasPerm('task:write')">
      <h3 class="card__title" data-testid="task-form-title">{{ $t('tasks.dispatch_form_title') }}</h3>
      <form @submit.prevent="onSubmit">
        <p v-if="!agentItems.length" class="muted" data-testid="task-agents-empty">{{ $t('tasks.please_select') }}</p>
        <div class="row">
          <div class="field field--fixed">
            <label>{{ $t('tasks.agent') }}</label>
            <select v-model="form.agentID" required data-testid="task-agent-select">
              <option value="">{{ $t('tasks.please_select') }}</option>
              <option v-for="a in agentItems" :key="a.agentID" :value="a.agentID">
                {{ a.agentID }} ({{ a.hostname }})
              </option>
            </select>
          </div>
          <div class="field field--fixed">
            <label>{{ $t('tasks.type') }}</label>
            <select v-model="form.type" data-testid="task-type-select">
              <option value="shell">shell</option>
              <option value="file">file</option>
              <option value="service">service</option>
            </select>
          </div>
        </div>
        <div class="field">
          <label>{{ $t('tasks.command') }}</label>
          <input v-model="form.command" :placeholder="$t('tasks.command_placeholder')" style="width: 60%" data-testid="task-command-input" />
        </div>
        <div class="row">
          <div class="field">
            <label>{{ $t('tasks.path') }}</label>
            <input v-model="form.path" :placeholder="$t('tasks.optional')" />
          </div>
          <div class="field">
            <label>{{ $t('tasks.content') }}</label>
            <input v-model="form.content" :placeholder="$t('tasks.content_placeholder')" />
          </div>
        </div>
        <div class="btnbar btnbar--bottom">
          <Button native-type="submit" variant="primary" data-testid="task-submit-btn" :disabled="submitting">
            {{ submitting ? $t('common.loading') : $t('tasks.submit') }}
          </Button>
        </div>
        <p v-if="msg" :class="['msg', msgOk ? 'ok' : 'err']">{{ msg }}</p>
      </form>
    </div>
    <div v-else class="card">
      <p class="muted">{{ $t('tasks.no_permission') }}</p>
    </div>

    <div class="card">
      <div class="flowbar">
        <h3 class="card__title">{{ $t('tasks.task_list_title') }}</h3>
        <div class="field">
          <label>{{ $t('tasks.status_filter') }}</label>
          <select v-model="store.statusFilter" @change="store.fetchTasks()" data-testid="task-status-filter">
            <option value="">{{ $t('common.all') }}</option>
            <option value="pending">pending</option>
            <option value="running">running</option>
            <option value="done">done</option>
            <option value="failed">failed</option>
            <option value="cancelled">cancelled</option>
          </select>
        </div>
        <Button variant="ghost" size="sm" @click="store.fetchTasks()">
          <Icon name="refresh" :size="13" /> {{ $t('common.refresh') }}
        </Button>
      </div>

      <DataTable data-testid="tasks-table" :columns="columns" :rows="pagedList" row-key="taskID" :loading="store.loading" :empty-text="$t('tasks.empty')" scrollable>
        <template #cell-taskID="{ value }"><code>{{ value }}</code></template>
        <template #cell-command="{ value }"><code>{{ truncateCmd(value) }}</code></template>
        <template #cell-status="{ value }">
          <StatusBadge :status="value" :text="value" />
        </template>
        <template #cell-actions="{ row }">
          <div v-if="(row.status === 'pending' || row.status === 'running') && authStore.hasPerm('task:cancel')" class="row-actions">
            <Button variant="ghost" size="sm" @click.stop="onCancel(row.taskID)" data-testid="task-cancel-btn">
              {{ $t('tasks.cancel') }}
            </Button>
          </div>
          <span v-else class="muted">—</span>
        </template>
      </DataTable>
      <!-- 审计整改批次29：服务端分页（页码由 store 维护） -->
      <Pagination
        v-if="store.total > store.pageSize"
        :page="store.page"
        :page-size="store.list.length"
        :limit="store.pageSize"
        @prev="goToPage(store.page - 1)"
        @next="goToPage(store.page + 1)"
      />
    </div>

    <!-- 待审批任务段 -->
    <div class="card" v-if="canApprove || authStore.hasPerm('task:write')">
      <h3 class="card__title" data-testid="task-approval-title">{{ $t('tasks.pending_approval_title') }}</h3>
      <DataTable :loading="store.loading" :columns="approvalColumns" :rows="store.pendingApprovals" row-key="taskID" :empty-text="$t('tasks.empty')">
        <template #cell-taskID="{ value }"><code>{{ value }}</code></template>
        <template #cell-command="{ value }"><code>{{ value }}</code></template>
        <template #cell-status="{ value }">
          <StatusBadge :status="value" :text="value" />
        </template>
        <template #cell-actions="{ row }">
          <div v-if="canApprove" class="row-actions">
            <Button variant="ghost" size="sm" data-testid="task-approve-btn" @click="askAction('approve', row.taskID)">
              {{ $t('tasks.approve') }}
            </Button>
            <Button variant="danger" size="sm" data-testid="task-reject-btn" @click="askAction('reject', row.taskID)">
              {{ $t('tasks.reject') }}
            </Button>
          </div>
          <span v-else class="muted">—</span>
        </template>
      </DataTable>
      <p v-if="!canApprove" class="muted" data-testid="task-approval-readonly">{{ $t('common.write_denied') }}</p>
    </div>

    <!-- 取消确认（替代 confirm） -->
    <ConfirmModal
      v-model="cancelConfirm.show"
      data-testid="task-cancel-confirm-modal"
      :title="$t('tasks.cancel')"
      :message="$t('tasks.confirm_cancel')"
      @confirm="onCancelConfirm"
    />

    <!-- 审批动作确认（替代直达 API） -->
    <ConfirmModal
      v-model="actionConfirm.show"
      data-testid="task-action-confirm-modal"
      :title="actionConfirm.kind === 'approve' ? $t('tasks.approve') : $t('tasks.reject')"
      :message="$t('tasks.confirm_action')"
      @confirm="onActionConfirm"
    />
  </PageShell>
</template>

<script setup>
import PageShell from '@/components/PageShell.vue'

import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useTaskStore } from '@/stores/task'
import { useAuthStore } from '@/stores/auth'
import { getAgents } from '@/api/device'
import { t } from '@/i18n'
import { toast } from '@/utils/toast'
import DataTable from '@/components/DataTable.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import Icon from '@/components/Icon.vue'
import { Button } from '@/components/ui'
import ConfirmModal from '@/components/ConfirmModal.vue'
import Pagination from '@/components/Pagination.vue'

const store = useTaskStore()
const authStore = useAuthStore()
// 与任务 HTTP 网关的 approve/reject 权限一致（task:write 只能创建，不能审批）。
const canApprove = computed(() => authStore.hasPerm('task:approve'))
const agents = ref([])
const agentItems = computed(() => agents.value.filter((a) => a?.agentID))
const form = ref({ agentID: '', type: 'shell', command: '', path: '', content: '' })
const msg = ref('')

// 审计整改批次29（ADR-3）：服务端分页——页码/总数由 store 维护，视图只读。
const pagedList = computed(() => store.list)
function goToPage(page) {
  if (page < 1 || (page - 1) * store.pageSize >= store.total) return
  store.fetchTasks(page)
}
const msgOk = ref(false)
const submitting = ref(false)

// 取消确认弹窗（替代 confirm）
const cancelConfirm = reactive({ show: false, id: null })

// 审批动作确认弹窗（2026-11-06 五维排查批 3）：approve/reject 是审批终态动作，此前
// @click 直达 API——误点不可逆且无确认。复用页内 ConfirmModal 体系（与 cancel 同款）。
const actionConfirm = reactive({ show: false, kind: '', id: null })
function askAction(kind, id) {
  actionConfirm.kind = kind
  actionConfirm.id = id
  actionConfirm.show = true
}
async function onActionConfirm() {
  const id = actionConfirm.id
  const kind = actionConfirm.kind
  actionConfirm.show = false
  if (!id || !canApprove.value) return
  try {
    if (kind === 'approve') await store.approve(id)
    else await store.reject(id)
   } catch { toast.error(kind + ' task failed') }
}

// SSE 事件刷新节流：2s 内多个 task-status 事件只 refetch 一次，
// 最后一次事件必须执行（trailing），避免批量回执时全量 refetch 轰炸。
const SSE_THROTTLE_MS = 2000
let sseLastFetchAt = 0
let sseTimer = null
function scheduleSSEFetch() {
  const now = Date.now()
  const elapsed = now - sseLastFetchAt
  if (elapsed >= SSE_THROTTLE_MS) {
    // 距上次刷新已超过节流窗口：立即执行
    sseLastFetchAt = now
    clearTimeout(sseTimer)
    sseTimer = null
    store.fetchTasks()
  } else if (!sseTimer) {
    // 窗口内首个事件：安排 trailing 执行，保证最后一次事件必然触发刷新
    sseTimer = setTimeout(() => {
      sseTimer = null
      sseLastFetchAt = Date.now()
      store.fetchTasks()
    }, SSE_THROTTLE_MS - elapsed)
  }
}

function truncateCmd(v) {
  const s = v?.command ?? v?.cmd ?? v
  if (!s) return ''
  if (typeof s !== 'string') return '…'
  return s.length > 80 ? s.slice(0, 80) + '…' : s
}

const columns = [
  { key: 'taskID', title: t('tasks.col_task_id'), slot: 'cell-taskID' },
  { key: 'agentID', title: t('tasks.col_agent') },
  { key: 'type', title: t('tasks.col_type') },
  { key: 'command', title: t('tasks.col_command'), slot: 'cell-command' },
  { key: 'status', title: t('tasks.col_status'), slot: 'cell-status' },
  { key: 'actions', title: t('tasks.col_actions'), slot: 'cell-actions', width: '90px' }
]

const approvalColumns = [
  { key: 'taskID', title: t('tasks.col_task_id'), slot: 'cell-taskID' },
  { key: 'agentID', title: t('tasks.col_agent') },
  { key: 'type', title: t('tasks.col_type') },
  { key: 'command', title: t('tasks.col_command'), slot: 'cell-command' },
  { key: 'status', title: t('tasks.col_status'), slot: 'cell-status' },
  { key: 'actions', title: t('tasks.col_actions'), slot: 'cell-actions', width: '120px' }
]

async function onSubmit() {
  if (submitting.value) return
  if (!authStore.hasPerm('task:write')) return
  submitting.value = true
  try {
    const r = await store.create({ ...form.value })
    // 审计整改批次25：不再把后端原始报文 JSON.stringify 上屏
    msgOk.value = r.s < 400
    if (msgOk.value) {
      msg.value = t('tasks.dispatch_success', { id: r.j?.taskID || r.j?.taskId || '—' })
      form.value.command = ''
    } else {
      msg.value = t('tasks.dispatch_failed') + (r.j?.error || '')
    }
  } catch (e) {
    msg.value = t('tasks.dispatch_failed') + (e.j?.error || e.message)
    msgOk.value = false
  } finally {
    submitting.value = false
  }
}
function onCancel(id) {
  cancelConfirm.id = id
  cancelConfirm.show = true
}
async function onCancelConfirm() {
  const id = cancelConfirm.id
  cancelConfirm.show = false
  if (!id) return
   try { await store.cancel(id) } catch { toast.error('cancel task failed') }
}

onMounted(async () => {
  if (authStore.hasPerm('task:write')) {
    try {
      const list = await getAgents()
      agents.value = Array.isArray(list) ? list : (list?.data || list?.agents || [])
    } catch (e) {
      msgOk.value = false
      msg.value = t('tasks.dispatch_failed') + (e?.j?.error || e?.message || '')
    }
  }
  store.fetchTasks()
  // SSE 实时推送：任务状态变更（创建/领取/回执）到达即刷新列表（App.vue 事件总线）。
  window.addEventListener('opsmesh:task-status', onTaskStatus)
  // 任务取消（issue #16 裁决：取消必须即时反映在列表）——独立事件名，复用同一节流刷新。
  window.addEventListener('opsmesh:task-cancel', onTaskStatus)
})
watch(canApprove, (allowed) => {
  if (allowed) {
    store.fetchPendingApprovals()
  } else {
    store.pendingApprovals = []
  }
}, { immediate: true })
onUnmounted(() => {
  window.removeEventListener('opsmesh:task-status', onTaskStatus)
  window.removeEventListener('opsmesh:task-cancel', onTaskStatus)
  clearTimeout(sseTimer)
  sseTimer = null
})

// 状态事件与取消事件共用：节流 refetch 任务列表 + 同步刷新待审批计数。
function onTaskStatus() {
  scheduleSSEFetch()
  if (canApprove.value) store.fetchPendingApprovals()
  else store.pendingApprovals = []
}
</script>

<style scoped>
/* .card / .card__title / .row / .field / .field label / .flowbar / .row-actions /
   .btnbar / .muted / .msg / .msg.ok / .msg.err
   已改用 styles/pages.css 全局原语（含 .field--fixed 用在表单两栏字段上） */
</style>
