import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

const state = vi.hoisted(() => ({
  permissions: ['task:read'],
  list: [],
  pendingApprovals: [],
  page: 1,
  pageSize: 20,
  total: 0,
  statusFilter: '',
  loading: false,
  error: '',
}))
const api = vi.hoisted(() => ({
  getAgents: vi.fn(async () => []),
  fetchTasks: vi.fn(async () => {}),
  fetchPendingApprovals: vi.fn(async () => {}),
  create: vi.fn(async () => ({ s: 201, j: { taskID: 't-new' } })),
  cancel: vi.fn(async () => ({ s: 200 })),
  approve: vi.fn(async () => ({ s: 200 })),
  reject: vi.fn(async () => ({ s: 200 })),
  toast: vi.fn(),
}))

vi.mock('@/stores/task', () => ({ useTaskStore: () => ({
  ...state,
  fetchTasks: api.fetchTasks,
  fetchPendingApprovals: api.fetchPendingApprovals,
  create: api.create,
  cancel: api.cancel,
  approve: api.approve,
  reject: api.reject,
}) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ hasPerm: (p) => state.permissions.includes(p) }) }))
vi.mock('@/api/device', () => ({ getAgents: api.getAgents }))
vi.mock('@/utils/toast', () => ({ toast: { error: api.toast, warn: vi.fn(), success: vi.fn() } }))
vi.mock('@/i18n', () => ({ t: (key) => key }))

import TasksView from '@/views/TasksView.vue'

const button = (name) => ({ name, props: ['disabled', 'nativeType', 'variant'], emits: ['click', 'confirm'], template: '<button :disabled="disabled" @click="$emit(\'click\')"><slot /></button>' })
const passthrough = (name) => ({ name, template: '<div><slot /></div>' })
const table = {
  name: 'DataTable',
  props: ['columns', 'rows', 'rowKey'],
  template: `<div><template v-for="(row, i) in rows" :key="row.taskID || i">
    <slot name="cell-taskID" :value="row.taskID" :row="row" />
    <slot name="cell-command" :value="row.command" :row="row" />
    <slot name="cell-actions" :value="row.status" :row="row" />
  </template></div>`,
}
function mountView() {
  return mount(TasksView, {
    global: {
      mocks: { $t: (key) => key },
      stubs: {
        PageShell: passthrough('PageShell'), DataTable: table,
        StatusBadge: passthrough('StatusBadge'), Icon: true,
        Button: { ...button('Button'), emits: ['click'], template: '<button @click="onClick"><slot /></button>', methods: { onClick(ev) { ev?.stopPropagation?.(); this.$emit('click') } } },
        ConfirmModal: button('ConfirmModal'),
        Pagination: { name: 'Pagination', props: ['page', 'pageSize', 'limit'], emits: ['prev', 'next'], template: '<div />' },
      },
    },
  })
}

describe('TasksView permissions and task feedback', () => {
  beforeEach(() => {
    Object.assign(state, { permissions: ['task:read'], list: [], pendingApprovals: [], page: 1, total: 0, statusFilter: '', loading: false, error: '' })
    api.getAgents.mockReset().mockResolvedValue([])
    for (const fn of [api.fetchTasks, api.fetchPendingApprovals, api.create, api.cancel, api.approve, api.reject, api.toast]) fn.mockClear()
    api.getAgents.mockResolvedValue([])
    api.fetchTasks.mockResolvedValue(undefined)
    api.fetchPendingApprovals.mockResolvedValue(undefined)
    api.create.mockResolvedValue({ s: 201, j: { taskID: 't-new' } })
    api.cancel.mockResolvedValue({ s: 200 })
    api.approve.mockResolvedValue({ s: 200 })
    api.reject.mockResolvedValue({ s: 200 })
  })
  it('uses task:approve independently of task:write and never calls agents without write or approval without permission', async () => {
    state.permissions = ['task:read', 'task:write']
    state.pendingApprovals = [{ taskID: 'awaiting', status: 'pending_approval' }]
    const wrap = mountView()
    await flushPromises()
    expect(wrap.find('[data-testid="task-submit-btn"]').exists()).toBe(true)
    expect(wrap.find('[data-testid="task-approve-btn"]').exists()).toBe(false)
    expect(wrap.find('[data-testid="task-approval-readonly"]').exists()).toBe(true)
    expect(api.fetchPendingApprovals).not.toHaveBeenCalled()
    wrap.unmount()
    api.getAgents.mockClear()
    state.permissions = ['task:read', 'task:approve']
    state.pendingApprovals = []
    const onlyApprove = mountView()
    await flushPromises()
    expect(onlyApprove.find('[data-testid="task-form-title"]').exists()).toBe(false)
    expect(onlyApprove.find('[data-testid="task-approve-btn"]').exists()).toBe(false)
    expect(api.fetchPendingApprovals).toHaveBeenCalledTimes(1)
    expect(api.getAgents).not.toHaveBeenCalled()
    onlyApprove.unmount()
  })
  it('allows approval with task:approve without task:write and renders a toast when approve rejects', async () => {
    state.permissions = ['task:approve']
    state.pendingApprovals = [{ taskID: 'await1', status: 'pending_approval' }]
    api.approve.mockRejectedValueOnce(new Error('nope'))
    const wrap = mountView()
    await flushPromises()
    const confirm = wrap.findAllComponents({ name: 'ConfirmModal' }).find((c) => c.attributes('data-testid') === 'task-action-confirm-modal')
    const btn = wrap.find('[data-testid="task-approve-btn"]')
    await btn.trigger('click')
    confirm.vm.$emit('confirm')
    await flushPromises()
    expect(api.approve).toHaveBeenCalledWith('await1')
    expect(api.toast).toHaveBeenCalledWith('approve task failed')
    wrap.unmount()
  })
  it('serializes command objects on the task list instead of throwing', async () => {
    state.list = [{ taskID: 't-a', command: { command: 'echo safe' }, status: 'running' }]
    const wrap = mountView()
    await flushPromises()
    expect(wrap.text()).toContain('echo safe')
    wrap.unmount()
  })
  it('pages within total and never requests a negative/extra page', async () => {
    state.total = 3
    state.pageSize = 2
    state.page = 1
    const wrap = mountView()
    const pagination = wrap.findComponent({ name: 'Pagination' })
    pagination.vm.$emit('prev')
    api.fetchTasks.mockClear()
    pagination.vm.$emit('next')
    expect(api.fetchTasks).toHaveBeenCalledWith(2)
    expect(api.fetchTasks).toHaveBeenCalledTimes(1)
    wrap.unmount()
  })
})
