import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, reactive } from 'vue'

const api = vi.hoisted(() => ({
  agents: vi.fn(async () => []),
  exec: vi.fn(async () => ({ s: 201, j: { batchID: 'b1', tasks: [] } })),
  status: vi.fn(async () => ({ batchID: 'b1', status: 'running', tasks: [] })),
  toast: vi.fn(),
}))
const state = reactive({
  current: null,
  history: [],
  error: '',
  permissions: ['task:write', 'task:read'],
  route: { params: {} },
})
vi.mock('@/stores/batch', () => ({
  useBatchStore: () => ({
    get current() { return state.current },
    get history() { return state.history },
    get error() { return state.error },
    async exec(body) { return api.exec(body) },
    async fetchStatus(id) { state.current = await api.status(id) },
  }),
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ hasPerm: (p) => state.permissions.includes(p) }) }))
vi.mock('@/api/device', () => ({ getAgents: api.agents }))
vi.mock('@/utils/toast', () => ({ toast: { error: api.toast } }))
vi.mock('vue-router', () => ({ useRoute: () => state.route }))
vi.mock('@/i18n', () => ({ t: (key) => key }))

import BatchView from '@/views/BatchView.vue'

const input = { props: ['modelValue', 'type', 'value'], emits: ['update:modelValue', 'update:model-value'], template: '<label><slot /></label>' }
const table = {
  props: ['data', 'columns', 'rowKey'],
  template: `<div data-testid="batch-table"><template v-for="(row, i) in data" :key="row.deviceID || i">
    <slot v-for="col in columns" :name="'cell-' + col.prop" :row="row" :value="row[col.prop]" />
    <template v-for="col in columns" :key="'format-' + col.prop">
      <span v-if="col.formatter">{{ col.formatter(row[col.prop], row, col) }}</span>
    </template>
  </template></div>`,
}
const originalHidden = Object.getOwnPropertyDescriptor(document, 'hidden')
beforeEach(async () => { Object.defineProperty(document, 'hidden', { value: false, configurable: true }) })
afterEach(() => {
  if (originalHidden) Object.defineProperty(document, 'hidden', originalHidden)
  else delete document.hidden
})
function mountView() {
  return mount(BatchView, {
    attachTo: document.body,
    global: {
      mocks: { $t: (key, params) => params ? `${key}:${JSON.stringify(params)}` : key },
      stubs: {
        PageShell: { template: '<div><slot /></div>' },
        Input: input, Select: input, Button: { name: 'Button', template: '<button :disabled="$attrs.disabled" @click="$emit(\'click\')"><slot /></button>' },
        Table: table, Modal: true, Icon: true,
        ConfirmModal: defineComponent({ name: 'ConfirmModal', props: ['modelValue', 'message'], emits: ['confirm', 'update:modelValue'], template: '<div v-if="modelValue"><slot /><button @click="$emit(\'confirm\'); $emit(\'update:modelValue\', false)">confirm</button></div>' }),
      },
    },
  })
}

describe('BatchView real device mapping and honest result feedback', () => {
  beforeEach(() => {
    Object.assign(state, { current: null, history: [], error: '', permissions: ['task:write', 'task:read'], route: { params: {} } })
    api.agents.mockReset().mockResolvedValue([])
    api.exec.mockReset().mockResolvedValue({ s: 201, j: { batchID: 'b1', tasks: [] } })
    api.status.mockReset().mockResolvedValue({ batchID: 'b1', status: 'completed', tasks: [] })
    api.toast.mockClear()
  })
  afterEach(() => { vi.useRealTimers(); state.current = null; document.body.innerHTML = '' })
  it('maps agent to a distinct device and does not synthesize missing IDs or submit agent IDs', async () => {
    api.agents.mockResolvedValue([{ agentID: 'agent-a', deviceID: 'device-a', hostname: 'host-a' }, { agentID: 'agent-missing' }])
    const wrap = mountView()
    await flushPromises()
    const boxes = wrap.findAll('input[type="checkbox"]')
    expect(boxes).toHaveLength(2)
    expect(boxes[1].attributes('disabled')).toBeDefined()
    await wrap.find('[data-testid="batch-submit-btn"]').trigger('click')
    expect(wrap.find('[data-testid="batch-submit-btn"]').attributes('disabled')).toBeDefined()
    await boxes[0].setValue(true)
    await wrap.find('form').trigger('submit')
    await wrap.find('[data-testid="batch-submit-confirm"] button').trigger('click')
    await flushPromises()
    expect(api.exec.mock.calls[0][0].deviceIDs).toEqual(['device-a'])
    wrap.unmount()
  })
  it('does not mark a batch with failed items as a successful dispatch', async () => {
    api.agents.mockResolvedValue([{ agentID: 'a1', deviceID: 'd1' }, { agentID: 'a2', deviceID: 'd2' }])
    api.exec.mockResolvedValue({ s: 201, j: { batchID: 'b1', tasks: [{ deviceID: 'd1', status: 'pending' }, { deviceID: 'd2', status: 'failed', error: 'quota exceeded' }] } })
    api.status.mockResolvedValue({ batchID: 'b1', status: 'partial', tasks: [{ deviceID: 'd1', status: 'done' }, { deviceID: 'd2', status: 'failed', error: 'quota exceeded' }] })
    const wrap = mountView()
    await flushPromises()
    const boxes = wrap.findAll('input[type="checkbox"]')
    await boxes[0].setValue(true)
    await boxes[1].setValue(true)
    await wrap.find('form').trigger('submit')
    await wrap.find('[data-testid="batch-submit-confirm"] button').trigger('click')
    await flushPromises()
    expect(wrap.find('[data-testid="batch-result-msg"]').classes()).toContain('err')
    expect(wrap.find('[data-testid="batch-result-msg"]').text()).toContain('quota exceeded')
    expect(wrap.find('[data-testid="batch-item-failures"]').text()).toContain('d2')
    expect(wrap.find('[data-testid="batch-item-failures"]').text()).toContain('quota exceeded')
    expect(wrap.find('[data-testid="batch-table"]').text()).toContain('quota exceeded')
    wrap.unmount()
  })
  it('reads nested responses, shows HTTP errors, prevents role-forbidden reads and write confirmation', async () => {
    api.agents.mockResolvedValue({ data: [{ agentID: 'a1', deviceId: 'd1' }] })
    state.permissions = ['task:read']
    const wrap = mountView()
    await flushPromises()
    expect(api.agents).not.toHaveBeenCalled()
    expect(wrap.find('form').exists()).toBe(false)
    state.permissions = ['task:write']
    const writer = mountView()
    await flushPromises()
    expect(writer.findAll('input[type="checkbox"]')).toHaveLength(1)
    await writer.find('input[type="checkbox"]').setValue(true)
    api.exec.mockClear()
    await writer.find('form').trigger('submit')
    state.permissions = []
    api.exec.mockResolvedValue({ s: 403, j: { error: 'task:write denied' } })
    await writer.find('[data-testid="batch-submit-confirm"] button').trigger('click')
    await flushPromises()
    expect(api.exec).not.toHaveBeenCalled()
    writer.unmount()
    state.permissions = ['task:write']
    const bad = mountView()
    await flushPromises()
    await bad.find('input[type="checkbox"]').setValue(true)
    await bad.find('form').trigger('submit')
    await bad.find('[data-testid="batch-submit-confirm"] button').trigger('click')
    await flushPromises()
    expect(bad.find('[data-testid="batch-result-msg"]').classes()).toContain('err')
    expect(bad.find('[data-testid="batch-result-msg"]').text()).toContain('task:write denied')
    expect(api.status).not.toHaveBeenCalled()
    wrap.unmount()
    bad.unmount()
  })
  it('stops polling on a terminal result, on unmount, and while hidden', async () => {
    vi.useFakeTimers()
    api.agents.mockResolvedValue([])
    api.status.mockResolvedValueOnce({ batchID: 'b1', status: 'running', tasks: [] })
      .mockResolvedValueOnce({ batchID: 'b1', status: 'completed', tasks: [] })
    const wrap = mountView()
    await flushPromises()
    state.current = { batchID: 'b1', status: 'running', tasks: [] }
    api.status.mockClear()
    Object.defineProperty(document, 'hidden', { value: true, configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.advanceTimersByTimeAsync(0)
    expect(api.status).not.toHaveBeenCalled()
    Object.defineProperty(document, 'hidden', { value: false, configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.advanceTimersByTimeAsync(0)
    expect(api.status).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1500)
    expect(api.status).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(4500)
    expect(api.status).toHaveBeenCalledTimes(2)
    wrap.unmount()
  })
})
