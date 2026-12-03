import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// P0-2 后的前端行为：
//   - proposeRemediation 携带真实 Alert 作为证据，返回 ai-change/v1 ChangeProposal；
//   - 页面展示 proposal_id、摘要、治理路由、证据和目标数，不创建或伪造 TaskID；
//   - 提交按钮的防重入语义保持不变（确认框连点只提交一次）。

const { mockPropose, mockSuccess, mockError } = vi.hoisted(() => ({
  mockPropose: vi.fn(),
  mockSuccess: vi.fn(),
  mockError: vi.fn(),
}))

vi.mock('@/api/aiops', () => ({
  getAIOpsStatus: vi.fn().mockResolvedValue({ enabled: true }),
  analyzeAIOps: vi.fn(),
  generateRemediation: vi.fn(),
  generateRemediationNL: vi.fn(),
  proposeRemediation: mockPropose,
  getAIOpsExecutions: vi.fn().mockResolvedValue({ executions: [] }),
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ hasPerm: () => true }) }))
vi.mock('@/i18n', () => ({ t: (key) => key }))
vi.mock('@/utils/toast', () => ({ toast: { success: mockSuccess, error: mockError } }))

import AIOpsView from '@/views/AIOpsView.vue'

const ButtonStub = {
  props: ['disabled'],
  emits: ['click'],
  template: '<button :disabled="disabled" @click="$emit(\'click\')"><slot /></button>',
}
const ConfirmStub = {
  props: ['modelValue'],
  emits: ['confirm'],
  template: '<div v-if="modelValue"><button data-testid="execute-confirm" @click="$emit(\'confirm\')">confirm</button></div>',
}

function mountView() {
  return mount(AIOpsView, {
    global: {
      mocks: { $t: (key) => key },
      stubs: {
        PageShell: { template: '<div><slot /></div>' },
        MetricsCard: { template: '<div><slot /></div>' },
        ConfirmModal: ConfirmStub,
        Button: ButtonStub,
      },
    },
  })
}

async function openNLExecution(wrapper) {
  wrapper.vm.activeTab = 'nl'
  wrapper.vm.nlPlan = { commands: [] }
  await wrapper.vm.$nextTick()
  await wrapper.find('[data-testid="aiops-propose-nl-btn"]').trigger('click')
  await wrapper.vm.$nextTick()
}

describe('AIOps 提案提交防重入', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('确认框连点只提交一次，pending 禁用，完成后恢复并反馈', async () => {
    let resolvePropose
    mockPropose.mockImplementation(() => new Promise((resolve) => { resolvePropose = resolve }))
    const wrapper = mountView()
    await flushPromises()
    await openNLExecution(wrapper)

    const confirm = wrapper.find('[data-testid="execute-confirm"]')
    await confirm.trigger('click')
    await confirm.trigger('click')
    expect(mockPropose).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="aiops-propose-nl-btn"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('aiops.proposing')

    expect(mockPropose).toHaveBeenCalledWith({ plan: wrapper.vm.nlPlan, alert: wrapper.vm.analyzeReq.alert })
    resolvePropose({
      proposal: {
        proposal_id: 'proposal-test-1',
        routing_context: { route: 'levee', risk_floor: 'high' },
        target_scope: { targets: [{ target_id: 'a1' }] },
        evidence: [{ evidence_id: 'ev-alert-test' }],
        expires_at: '2026-12-03T12:00:00Z'
      },
      proposal_digest: 'digest-test-1',
      risk: { level: 'high' },
      approvalRequired: true,
      blocked: 0,
      delivery: { id: 'proposal-delivery-test-1', state: 'pending', attempts: 0 }
    })
    await flushPromises()
    expect(mockSuccess).toHaveBeenCalledWith('aiops.propose_success')
    expect(wrapper.find('[data-testid="aiops-change-proposal-result"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('proposal-test-1')
    expect(wrapper.text()).toContain('digest-test-1')
    expect(wrapper.text()).toContain('levee')
    expect(wrapper.text()).toContain('pending')
    expect(wrapper.find('[data-testid="aiops-proposal-delivery"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('taskID=')
    expect(wrapper.vm.executeStats.dispatched).toBe(0)
    // 成功后视图切到提案结果 tab；切回 NL 验证提交锁已释放。
    wrapper.vm.activeTab = 'nl'
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="aiops-propose-nl-btn"]').attributes('disabled')).toBeUndefined()
  })

  it('失败后也释放提交锁并显示错误', async () => {
    mockPropose.mockRejectedValueOnce({ j: { error: 'denied' } })
    const wrapper = mountView()
    await flushPromises()
    await openNLExecution(wrapper)
    await wrapper.find('[data-testid="execute-confirm"]').trigger('click')
    await flushPromises()

    expect(mockError).toHaveBeenCalledWith('denied')
    expect(wrapper.find('[data-testid="aiops-propose-nl-btn"]').attributes('disabled')).toBeUndefined()
  })
})

// P0-0 的**结构断言**：前端不得再出现「自动执行」开关。
//
// 为什么要写成测试而不是删完就算：autoExecute 曾经同时存在于勾选框与请求体，
// 是"请求体即授权"的原语。删一次容易，回头再加很容易 —— 测试把它钉住。
describe('AIOps 前端无自动执行开关', () => {
  it('源码中不出现 autoExecute 绑定', async () => {
    const src = await import('@/views/AIOpsView.vue?raw')
    expect(src.default).not.toMatch(/v-model="[^"]*autoExecute/)
  })

  it('提交请求体不携带 autoExecute', async () => {
    const src = await import('@/views/AIOpsView.vue?raw')
    expect(src.default).not.toMatch(/autoExecute\s*:\s*true/)
  })
})
