// AdminConsoleView 视图单元测试
// 覆盖：
//   - 组件挂载与基本结构（日志级别 select + 诊断包下载）
//   - 切换日志级别调用 setLogLevel（此前模板引用未定义的
//     onLogLevelChange，切换实际无效——本测试钉住接线）
//   - setLogLevel 失败时回滚到上一级别并暴露错误
//
// mock 策略：
//   - @/i18n：t 返回键
//   - @/api/admin：getAdminConfig/getStoreFailures/getServiceRouting/
//     getServiceTraffic 用 vi.fn 解析空数据；setLogLevel 用 vi.fn
//   - @/utils/toast：stub
//   - Icon.vue：stub
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

const { mockSetLogLevel } = vi.hoisted(() => ({
  mockSetLogLevel: vi.fn(),
}))

vi.mock('@/i18n', () => ({
  t: (key) => key,
  currentLang: { value: 'zh' },
  setLang: vi.fn(),
  initLang: vi.fn(),
  default: {},
}))

vi.mock('@/api/admin', () => ({
  getAdminConfig: vi.fn().mockResolvedValue({}),
  downloadDiagnostics: vi.fn().mockResolvedValue(),
  getStoreFailures: vi.fn().mockResolvedValue({ total: 0, topOps: [], recentFailures: [] }),
  getServiceRouting: vi.fn().mockResolvedValue({ domains: [] }),
  getServiceTraffic: vi.fn().mockResolvedValue({ domains: [], window: '' }),
  setLogLevel: mockSetLogLevel,
}))

vi.mock('@/utils/toast', () => ({
  toast: { error: vi.fn(), warn: vi.fn(), success: vi.fn() },
  default: {},
}))

vi.mock('@/components/Icon.vue', () => ({
  default: { name: 'Icon', props: ['name', 'size'], template: '<span class="icon-mock" />' },
}))

import AdminConsoleView from '@/views/AdminConsoleView.vue'

function mountView() {
  return mount(AdminConsoleView, {
    global: { mocks: { $t: (k) => k } },
  })
}

describe('AdminConsoleView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('渲染日志级别 select 与诊断按钮', () => {
    const w = mountView()
    expect(w.find('[data-testid="admin-log-level"]').exists()).toBe(true)
    expect(w.find('[data-testid="admin-diagnostics-link"]').exists()).toBe(true)
  })

  it('切换日志级别调用 setLogLevel 并清空错误', async () => {
    mockSetLogLevel.mockResolvedValueOnce({ level: 'debug' })
    const w = mountView()
    const select = w.find('[data-testid="admin-log-level"]')
    await select.setValue('debug')
    await flushPromises()
    expect(mockSetLogLevel).toHaveBeenCalledTimes(1)
    expect(mockSetLogLevel).toHaveBeenCalledWith({ level: 'debug' })
    expect(w.vm.loadError).toBe('')
  })

  it('setLogLevel 失败时回滚到上一级别并暴露错误', async () => {
    mockSetLogLevel.mockRejectedValueOnce(new Error('boom'))
    const w = mountView()
    const select = w.find('[data-testid="admin-log-level"]')
    await select.setValue('debug')
    await flushPromises()
    expect(w.vm.logLevel).toBe('info')
    expect(w.vm.loadError).toContain('boom')
  })
})
