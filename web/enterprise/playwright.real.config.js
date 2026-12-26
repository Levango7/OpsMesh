// Playwright 真实后端端到端配置（与 playwright.config.js 的 mock 版本互补）。
// 使用在 CI 中由 docker compose 起整栈后对 http://127.0.0.1:8080 的 /enterprise/ 进行真正联调。
// 本配置不启用任何 mock；只跑专门标记为 real 的 spec（testDir=./e2e-real）。
import { defineConfig, devices } from '@playwright/test'

export default defineConfig({
  testDir: './e2e-real',
  fullyParallel: false,
  forbidOnly: true,
  workers: 1,
  // 浏览器进程偶发崩溃（如 SIGSEGV）属环境性问题：CI 重试 1 次，避免单次抖动把 main 打红；
  // 确定性失败仍会两次都红。本地保持 0 次，便于立刻暴露问题。
  retries: process.env.CI ? 1 : 0,
  // B2 绑定验收「产物与 trace 归档」：HTML 报告落到 playwright-report-real/，由
  // .github/workflows/ci.yml 的 e2e-real job 用 upload-artifact 归档（always）；
  // 失败时的 trace.zip / 截图在默认 test-results/ 下同批上传。open:'never' 防止
  // CI 里尝试自动打开报告。本地 `npx playwright show-report playwright-report-real` 可读。
  reporter: [['list'], ['html', { outputFolder: 'playwright-report-real', open: 'never' }]],
  timeout: 60_000,
  expect: { timeout: 15_000 },
  use: {
    // 真实后端：控制面 8080 + 同路径托管的企业版前端
    baseURL: process.env.E2E_BASE_URL || 'http://127.0.0.1:8080',
    headless: true,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure'
  },
  // 2026-12-26 根因：Chromium headless shell 151（playwright chromium-headless-shell v1234）在
  // e2e-real 真栈 UI spec（realstack_ui.spec.js）beforeAll 完成 UI 登录并落 storageState 后，
  // 关闭上下文 / 下一次 newContext 时发生 SIGSEGV（signal 11 SEGV_MAPERR）崩溃，浏览器进程退出，
  // 后续 browser.newContext 必报 "Target page, context or browser has been closed"。
  // 用 Playwright 1.62 支持的 channel:'chromium' 改走完整 Chromium（chromium-1234）的新 headless
  // 模式，不再使用 chromium-headless-shell；CI 两个 e2e job 的 `npx playwright install chromium`
  // 均已同时下载完整 Chromium（chromium-1234，Chrome for Testing 151），无需额外安装步骤。
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'], channel: 'chromium' } }]
})
