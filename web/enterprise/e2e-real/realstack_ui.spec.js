// B2 真栈浏览器 E2E：企业版 UI 登录 → 设备列表 / 设备详情 / 系统运维页 + batch 提交→执行完成闭环。
// 运行前提：CI e2e-real job `docker compose up -d`（controlplane+mysql+redis+task-svc+agent），
// 且 job 已注入运行时一次性企业版 license（OPSMESH_LICENSE_PUBLIC_KEY/KEY，TTL 1h）——
// 未授权时 /enterprise/ 只返回未授权说明页，不会有登录表单。
//
// 登录策略：整个文件只在 beforeAll 做 1 次真实 UI 登录（兼容首登强制改密：新密码 401 时经
// Playwright request 走 admin123 → /auth/change-password → E2E_NEW_PASS，与 core.spec 同款），
// 随后把 context.storageState（含 HttpOnly at/rt Cookie，前端不存 token）写入临时文件，
// 4 条用例各自 newContext({ storageState }) 复用会话，不再重复登录——避免打满 loginGuard
// （每 IP 5 突发 + 每 6s 补 1）。
//
// D-1（2026-12-26 已落地）：代理模式（TASK_SVC_PROXY_ENABLED=true 且
// TASK_SVC_URL=http://task-svc:8081）下 batch/canary 由控制面代理转发 task-svc HTTP 网关；
// 控制面代理层完成 deviceID=dev-<agentID> → agentID 的解析翻译与响应回映，任务经 task-svc
// 入队、agent 领取执行 → 批次进入终态 completed。第 4 条因此升级为 batch 全绿闭环断言：
// 轮询 GET /api/v1/tasks/batch/<id> 直到终态，断言 succeeded>=1 且任务状态 done/completed。
// 如 D-1 未开启或路由回退到控制面本地 handler（任务写本地库、agent 只领 task-svc），批次会
// 停在 running/pending，本断言将按预期失败——不再降级为「只提交冒烟」。
import { test, expect } from '@playwright/test'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'

const ADMIN_USER = process.env.E2E_ADMIN_USER || 'admin'
const ADMIN_PASS = process.env.E2E_ADMIN_PASS || 'admin123'
const E2E_NEW_PASS = process.env.E2E_NEW_PASS || 'E2e-Real-2026!'
const BASE = process.env.E2E_BASE_URL || 'http://127.0.0.1:8080'

const STATE_FILE = path.join(
  os.tmpdir(),
  `opsmesh-e2e-real-${process.pid}-${Date.now()}-storage.json`
)

// 真实栈上下文（beforeAll 填充，用例只读）
const state = {
  deviceID: '',
  hostname: ''
}

// tryApiLogin：走 Playwright request API 登录；429 = loginGuard 限流（每 IP 5 突发 + 每 6s 补 1），
// 最多重试 3 次、每次等 5s（与 core.spec.js 同款）。
async function tryApiLogin(request, password) {
  let resp = await request.post(`${BASE}/api/v1/auth/login`, {
    data: { username: ADMIN_USER, password }
  })
  for (let attempt = 0; attempt < 3 && resp.status() === 429; attempt++) {
    await new Promise((r) => setTimeout(r, 5000))
    resp = await request.post(`${BASE}/api/v1/auth/login`, {
      data: { username: ADMIN_USER, password }
    })
  }
  return resp
}

// ensureAdminPassword：与 core.spec 相同的首登改密流程（仅在新密码登录失败时触发）：
// admin123 登录 → mustChangePassword/changePasswordToken → /auth/change-password → 新密码。
async function ensureAdminPassword(request) {
  let resp = await tryApiLogin(request, E2E_NEW_PASS)
  if ([200, 201].includes(resp.status())) return
  expect(resp.status(), '新密码登录失败应仅因首登未改密（401）').toBe(401)

  resp = await tryApiLogin(request, ADMIN_PASS)
  expect([200, 201]).toContain(resp.status())
  const body = await resp.json()
  if (body.mustChangePassword || body.changePasswordToken) {
    const cpt = body.changePasswordToken
    expect(cpt).toBeTruthy()
    const change = await request.post(`${BASE}/api/v1/auth/change-password`, {
      data: {
        oldPassword: ADMIN_PASS,
        newPassword: E2E_NEW_PASS,
        changePasswordToken: cpt
      }
    })
    expect([200, 201]).toContain(change.status())
  }
  resp = await tryApiLogin(request, E2E_NEW_PASS)
  expect([200, 201]).toContain(resp.status())
}

// loginViaUI：真实 UI 登录（admin + password）。返回是否成功离开 login/change-password。
// 429 时等 5s 重试（最多 3 次），与 core.spec 的 loginGuard 退避同款。
async function loginViaUI(page, password) {
  await page.goto('/enterprise/login', { waitUntil: 'domcontentloaded' })
  await expect(page.locator('[data-testid=login-username]')).toBeVisible({ timeout: 20_000 })
  await page.fill('[data-testid=login-username]', ADMIN_USER)
  await page.fill('[data-testid=login-password]', password)

  let status = 0
  for (let attempt = 0; attempt < 4; attempt++) {
    const respPromise = page.waitForResponse(
      (r) => r.url().includes('/api/v1/auth/login') && r.request().method() === 'POST',
      { timeout: 15_000 }
    )
    await page.click('[data-testid=login-submit]')
    const resp = await respPromise
    status = resp.status()
    if (status !== 429) break
    await new Promise((r) => setTimeout(r, 5000))
  }
  if (status !== 200 && status !== 201) return false

  try {
    await page.waitForURL(
      (url) => !url.pathname.endsWith('/login') && !url.pathname.endsWith('/change-password'),
      { timeout: 15_000 }
    )
    return true
  } catch {
    // 200 但跳到 /change-password（mustChangePassword）：视为未完成登录，由调用方走改密兜底。
    return false
  }
}

// browserFetch：复用浏览器已登录 Cookie 直接打 /api/v1（auth 为 HttpOnly Cookie，前端不存 token）。
async function browserFetch(page, url) {
  return page.evaluate(async (target) => {
    const resp = await fetch(target, { credentials: 'include' })
    const text = await resp.text()
    let body = null
    try { body = text ? JSON.parse(text) : null } catch { body = null }
    return { status: resp.status, body }
  }, url)
}

// flattenDevices：/api/v1/devices 返回按网段分组的对象 {seg: Device[]}，扁平化为设备数组。
function flattenDevices(payload) {
  if (!payload || typeof payload !== 'object') return []
  const groups = Array.isArray(payload) ? [payload] : Object.values(payload)
  return groups.flatMap((arr) => (Array.isArray(arr) ? arr : [])).filter((d) => d && d.deviceID)
}

test.describe('真实后端浏览器 UI（license 注入栈）', () => {
  test.describe.configure({ mode: 'serial', timeout: 120_000 })

  test.beforeAll(async ({ browser, request }) => {
    // beforeAll 需等 agent 注册 + metrics 缓存就绪（预检实测重启后最初几秒 404），放宽到 120s。
    test.setTimeout(120_000)
    const loginContext = await browser.newContext({ baseURL: BASE })
    const loginPage = await loginContext.newPage()
    try {
      // 1) 先用新密码真实 UI 登录（多数场景 agent_lifecycle/core.spec 已改密）。
      let loggedIn = await loginViaUI(loginPage, E2E_NEW_PASS)
      if (!loggedIn) {
        // 2) 兼容首登改密：新密码 401 → 沿 core.spec 的 API 流程 admin123 → 改密 → 新密码，
        //    再用新密码重做一次真实 UI 登录。
        await ensureAdminPassword(request)
        loggedIn = await loginViaUI(loginPage, E2E_NEW_PASS)
      }
      expect(loggedIn, 'UI 登录应离开 login/change-password 进入企业版页面').toBe(true)

      // 3) 等真实设备注册（agent 起栈后需数秒注册+心跳；compose 为 mysql，无 demo 播种设备）。
      let devices = []
      await expect
        .poll(async () => {
          const r = await browserFetch(loginPage, '/api/v1/devices')
          if (r.status !== 200) return 0
          devices = flattenDevices(r.body)
          return devices.length
        }, { timeout: 45_000, intervals: [1000, 2000] })
        .toBeGreaterThan(0)
      // 优先选真实 agent 产生的 dev-<agentID> 设备；无此形态时退回第一个设备。
      const dev = devices.find((d) => String(d.deviceID).startsWith('dev-')) || devices[0]
      state.deviceID = dev.deviceID
      state.hostname = dev.hostname || ''

      // 4) 等 metrics 就绪：controlplane 重启后内存指标缓存最初几秒 404，agent 上报后才 200
      //    （预检实测，不能硬断言进入详情页立即有值）。详情/系统页依赖该缓存。
      await expect
        .poll(async () => {
          const r = await browserFetch(loginPage, `/api/v1/devices/${encodeURIComponent(state.deviceID)}/metrics`)
          return r.status
        }, { timeout: 60_000, intervals: [1000, 2000] })
        .toBe(200)

      // 5) 保存会话（含 HttpOnly Cookie）；后续用例复用，不再登录。
      await loginContext.storageState({ path: STATE_FILE })
      expect(fs.existsSync(STATE_FILE), 'storageState 应已落盘').toBe(true)
    } finally {
      await loginContext.close()
    }
  })

  test.afterAll(async () => {
    try { fs.unlinkSync(STATE_FILE) } catch { /* 临时文件不存在/已删，忽略 */ }
  })

  let testContext = null
  let testPage = null

  test.beforeEach(async ({ browser }) => {
    testContext = await browser.newContext({ baseURL: BASE, storageState: STATE_FILE })
    testPage = await testContext.newPage()
  })

  test.afterEach(async () => {
    if (testContext) await testContext.close()
    testContext = null
    testPage = null
  })

  test('登录 → 设备列表展示真实注册设备', async () => {
    await testPage.goto('/enterprise/devices')
    await expect(testPage.locator('[data-testid=devices]')).toBeVisible({ timeout: 20_000 })
    await expect(testPage.locator('[data-testid=devices-title]')).toBeVisible({ timeout: 20_000 })
    const detailButtons = testPage.locator('[data-testid=device-detail-btn]')
    await expect
      .poll(() => detailButtons.count(), { timeout: 30_000, intervals: [500, 1000] })
      .toBeGreaterThan(0)
    await expect(testPage.locator('[data-testid=devices]')).toContainText(state.deviceID, { timeout: 30_000 })
  })

  test('设备详情页展示监控指标内容（metrics 已就绪）', async () => {
    await testPage.goto(`/enterprise/devices/${encodeURIComponent(state.deviceID)}`)
    await expect(testPage.locator('[data-testid=device-detail]')).toBeVisible({ timeout: 20_000 })
    await expect(testPage.locator('[data-testid=device-detail-title]')).toBeVisible({ timeout: 20_000 })
    await expect(testPage.locator('[data-testid=device-detail-title]')).toContainText(state.deviceID, { timeout: 30_000 })
    await expect(testPage.locator('.info-grid')).toBeVisible({ timeout: 30_000 })
    await expect(testPage.locator('[data-testid=device-detail-error]')).toHaveCount(0)
  })

  test('系统运维页：选设备加载系统清单，系统用户默认折叠', async () => {
    await testPage.goto('/enterprise/system-ops')
    await expect(testPage.locator('[data-testid=systemops]')).toBeVisible({ timeout: 20_000 })
    await expect(testPage.locator('[data-testid=systemops-title]')).toBeVisible({ timeout: 20_000 })

    // 等设备下拉可选项就绪（onMounted fetchDevices → deviceStore.flat → deviceOptions）。
    const trigger = testPage.locator('.select__trigger').first()
    await expect(trigger).toBeVisible({ timeout: 20_000 })
    await trigger.click()
    const optionText = state.hostname || state.deviceID
    const option = testPage.locator('.select__option:not(.select__option--empty)').filter({ hasText: optionText }).first()
    await expect(option).toBeVisible({ timeout: 20_000 })

    const systemRespPromise = testPage.waitForResponse((r) => {
      const p = new URL(r.url()).pathname
      return /^\/api\/v1\/devices\/[^/]+\/system$/.test(p) && r.request().method() === 'GET'
    }, { timeout: 30_000 })
    await option.click()
    const systemResp = await systemRespPromise
    expect(systemResp.status(), `GET /api/v1/devices/<id>/system 应 200（实际 ${systemResp.status()}）`).toBe(200)

    // 默认用户页签（users 卡片，DOM 中第一个 .card--flat）：只显示非系统用户（uid>=1000，如 nobody），
    // root 因 uid<1000 被 showSystemUsers=false 过滤。
    const usersCard = testPage.locator('.card--flat').first()
    await expect(usersCard).toBeVisible({ timeout: 20_000 })
    await expect(usersCard.getByText('nobody', { exact: true })).toBeVisible({ timeout: 20_000 })
    await expect(usersCard.getByText('root', { exact: true })).toHaveCount(0)

    // 勾选「显示系统用户」后系统用户 root 出现。
    const showSystem = testPage.locator('label.chk input[type=checkbox]').first()
    await expect(showSystem).toBeVisible({ timeout: 15_000 })
    await showSystem.check()
    await expect(usersCard.getByText('root', { exact: true })).toBeVisible({ timeout: 20_000 })
  })

  test('batch 提交闭环：201 + 回执 batchID + 任务执行完成（succeeded/completed）', async () => {
    // D-1 生效后 compose 栈 batch-exec 经控制面代理转发 task-svc（device→agent 由代理层翻译），
    // agent 从 task-svc 领取并执行 → 批次终态 completed。若 D-1 未开启/路由回退本地，批次会停在
    // running/pending，下方轮询到 90s 超时失败（明确暴露回归，不再只断言提交成功）。
    await testPage.goto('/enterprise/batch')
    await expect(testPage.locator('[data-testid=batch]')).toBeVisible({ timeout: 20_000 })

    const deviceCheckbox = testPage.locator('.agent-list input[type=checkbox]').first()
    await expect(deviceCheckbox).toBeVisible({ timeout: 30_000 })
    await deviceCheckbox.check()

    // BatchView 的命令输入是 ui/Input 组件：required 是组件 prop（渲染为 aria-required="true"），
    // 不会落成原生 input[required] 属性，故用 aria-required 定位（与语言/placeholder 无关）。
    const commandInput = testPage.locator('form input[aria-required="true"]').first()
    await expect(commandInput).toBeVisible({ timeout: 15_000 })
    await commandInput.fill('echo opsmesh-b2-e2e')

    await testPage.locator('[data-testid=batch-submit-btn]').click()
    await expect(testPage.locator('[data-testid=confirm-modal]')).toBeVisible({ timeout: 15_000 })

    const execRespPromise = testPage.waitForResponse(
      (r) => r.url().includes('/api/v1/tasks/batch-exec') && r.request().method() === 'POST',
      { timeout: 30_000 }
    )
    await testPage.locator('[data-testid=confirm-modal-confirm]').click()
    const execResp = await execRespPromise
    expect(execResp.status(), 'POST /api/v1/tasks/batch-exec 应 201').toBe(201)
    const execBody = await execResp.json()
    expect(execBody.batchID, '回执应含非空 batchID').toBeTruthy()
    expect(Array.isArray(execBody.tasks), '回执 tasks 应为数组').toBe(true)
    expect(execBody.tasks.length).toBeGreaterThan(0)

    const batchID = execBody.batchID
    await expect(testPage.locator('[data-testid=batch-result-msg]')).toContainText(batchID, { timeout: 20_000 })

    // 状态可查询：GET /api/v1/tasks/batch/<id> 200 且回显 batchID 与 tasks 数组。
    const statusResult = await browserFetch(testPage, `/api/v1/tasks/batch/${encodeURIComponent(batchID)}`)
    expect(statusResult.status, 'GET /api/v1/tasks/batch/<id> 应 200').toBe(200)
    expect(statusResult.body?.batchID).toBe(batchID)
    expect(Array.isArray(statusResult.body?.tasks), '状态响应 tasks 应为数组').toBe(true)

    // 等待执行终态：轮询同一状态 API（credentials: include 复用浏览器 Cookie）直到批次/任务进入
    // 终态词表（completed/partial/failed）或全部任务项终态。task-svc 词表：任务 done、批次 completed。
    let finalStatus = null
    await expect
      .poll(async () => {
        const r = await browserFetch(testPage, `/api/v1/tasks/batch/${encodeURIComponent(batchID)}`)
        if (r.status !== 200 || !r.body) return `http-${r.status}`
        finalStatus = r.body
        const tasks = Array.isArray(r.body.tasks) ? r.body.tasks : []
        const terminalTaskStates = ['done', 'completed', 'failed', 'cancelled', 'rejected']
        if (['completed', 'partial', 'failed'].includes(r.body.status)) return 'terminal'
        if (tasks.length > 0 && tasks.every((t) => t && terminalTaskStates.includes(t.status))) return 'terminal'
        return `pending:${r.body.status || 'unknown'}:${r.body.succeeded || 0}/${r.body.total || 0}`
      }, { timeout: 90_000, intervals: [2_000] })
      .toBe('terminal')

    expect(finalStatus, '批次终态响应应已读取').toBeTruthy()
    expect(finalStatus.status, 'D-1 生效后 batch 应全绿（批次 status=completed）').toBe('completed')
    expect(Number(finalStatus.succeeded || 0), '至少 1 个任务成功（succeeded>=1）').toBeGreaterThanOrEqual(1)
    const batchTasks = Array.isArray(finalStatus.tasks) ? finalStatus.tasks : []
    expect(batchTasks.length, '批次应包含任务项').toBeGreaterThan(0)
    expect(
      batchTasks.some((t) => t && ['done', 'completed'].includes(t.status)),
      '至少一个任务的状态为 done/completed'
    ).toBe(true)
    // 回映校验：响应 tasks[].deviceID 应为设备维度（真栈 dev-<agentID>），而不是泄漏 agentID。
    expect(
      batchTasks.every((t) => typeof t?.deviceID === 'string' && t.deviceID.length > 0),
      '状态响应 tasks[].deviceID 应非空（代理层回映为 deviceID）'
    ).toBe(true)
  })
})
