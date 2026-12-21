import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, reactive } from 'vue'

const api = vi.hoisted(() => ({
  devices: vi.fn(async () => ({})),
  exec: vi.fn(async () => ({ s: 201, j: { batchID: 'b1', tasks: [] } })),
  status: vi.fn(async () => ({ batchID: 'b1', tasks: [] })),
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
    async fetchStatus(id) { state.current = await api.status(id); return state.current },
    clearCurrent() { state.current = null },
  }),
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ hasPerm: (p) => state.permissions.includes(p) }) }))
vi.mock('@/api/device', () => ({ getDevices: api.devices }))
vi.mock('@/utils/toast', () => ({ toast: { error: api.toast } }))
vi.mock('vue-router', () => ({ useRoute: () => state.route }))
vi.mock('@/i18n', () => ({ t: (key, params) => params ? `${key}:${JSON.stringify(params)}` : key }))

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
function mountView() {
  return mount(BatchView, {
    global: {
      mocks: { $t: (key, params) => params ? `${key}:${JSON.stringify(params)}` : key },
      stubs: {
        PageShell: { template: '<div><slot /></div>' },
        Input: input,
        Select: input,
        Button: { name: 'Button', template: '<button :disabled="$attrs.disabled" @click="$emit(\'click\')"><slot /></button>' },
        Table: table,
        Modal: true,
        Icon: true,
        ConfirmModal: defineComponent({
          name: 'ConfirmModal',
          props: ['modelValue', 'message'],
          emits: ['confirm', 'update:modelValue'],
          template: '<div v-if="modelValue"><slot /><button @click="$emit(\'confirm\'); $emit(\'update:modelValue\', false)">confirm</button></div>',
        }),
      },
    },
  })
}

async function submitFirstTwo(wrap) {
  const boxes = wrap.findAll('input[type="checkbox"]')
  await boxes[0].setValue(true)
  await boxes[1].setValue(true)
  await wrap.find('form').trigger('submit')
  await wrap.find('[data-testid="batch-submit-confirm"] button').trigger('click')
  await flushPromises()
}

describe('BatchView device target mapping and honest receipts', () => {
  beforeEach(() => {
    Object.assign(state, { current: null, history: [], error: '', permissions: ['task:write', 'task:read'], route: { params: {} } })
    api.devices.mockReset().mockResolvedValue({
      'seg-a': [
        { deviceID: 'dev-10.0.0.1', hostname: 'host-a', ip: '10.0.0.1', agentID: 'agent-a' },
        { deviceID: 'dev-retired', hostname: 'old-host', agentID: 'agent-b', retired: true },
      ],
      'seg-b': [{ deviceID: 'dev-10.0.0.2', hostname: 'host-b', agentID: 'agent-c' }],
    })
    api.exec.mockReset().mockResolvedValue({
      s: 201,
      j: {
        batchID: 'b1',
        tasks: [
          { deviceID: 'dev-10.0.0.1', taskID: 't1', status: 'pending' },
          { deviceID: 'dev-10.0.0.2', taskID: 't2', status: 'pending' },
        ],
      },
    })
    api.status.mockReset().mockResolvedValue({ batchID: 'b1', tasks: [] })
    api.toast.mockClear()
  })
  afterEach(() => { document.body.innerHTML = '' })

  it('lists devices instead of agents and submits real deviceIDs, excluding retired devices', async () => {
    const wrap = mountView()
    await flushPromises()
    expect(api.devices).toHaveBeenCalledTimes(1)
    const boxes = wrap.findAll('input[type="checkbox"]')
    expect(boxes).toHaveLength(2)
    expect(boxes.map((b) => b.element.value)).toEqual(['dev-10.0.0.1', 'dev-10.0.0.2'])
    await submitFirstTwo(wrap)
    expect(api.exec).toHaveBeenCalledTimes(1)
    expect(api.exec.mock.calls[0][0].deviceIDs).toEqual(['dev-10.0.0.1', 'dev-10.0.0.2'])
    expect(api.exec.mock.calls[0][0].deviceIDs).not.toContain('agent-a')
    wrap.unmount()
  })

  it('reports a partial dispatch as an error and shows the per-device failure reason', async () => {
    api.exec.mockResolvedValue({
      s: 201,
      j: {
        batchID: 'b1',
        tasks: [
          { deviceID: 'dev-10.0.0.1', taskID: 't1', status: 'pending' },
          { deviceID: 'dev-10.0.0.2', status: 'failed', error: 'device retired' },
        ],
      },
    })
    api.status.mockResolvedValue({
      batchID: 'b1',
      tasks: [
        { deviceID: 'dev-10.0.0.1', taskID: 't1', status: 'done' },
        { deviceID: 'dev-10.0.0.2', status: 'failed', error: 'device retired' },
      ],
    })
    const wrap = mountView()
    await flushPromises()
    await submitFirstTwo(wrap)
    const msg = wrap.find('[data-testid="batch-result-msg"]')
    expect(msg.classes()).toContain('err')
    expect(msg.text()).toContain('batch.dispatch_partial')
    expect(msg.text()).toContain('device retired')
    expect(msg.text()).toContain('dev-10.0.0.2')
    expect(wrap.find('[data-testid="batch-table"]').text()).toContain('device retired')
    expect(api.status).toHaveBeenCalledWith('b1')
    wrap.unmount()
  })

  it('marks a clean dispatch as success only when every returned task is non-failed', async () => {
    const wrap = mountView()
    await flushPromises()
    await submitFirstTwo(wrap)
    const msg = wrap.find('[data-testid="batch-result-msg"]')
    expect(msg.classes()).toContain('ok')
    expect(msg.text()).toContain('batch.dispatch_success')
    wrap.unmount()
  })

  it('does not claim success when the response has no batchID or task list', async () => {
    api.exec.mockResolvedValue({ s: 201, j: { error: 'created no batch' } })
    const wrap = mountView()
    await flushPromises()
    await submitFirstTwo(wrap)
    const msg = wrap.find('[data-testid="batch-result-msg"]')
    expect(msg.classes()).toContain('err')
    expect(msg.text()).toContain('batch.dispatch_failed')
    expect(api.status).not.toHaveBeenCalled()
    wrap.unmount()
  })
})
