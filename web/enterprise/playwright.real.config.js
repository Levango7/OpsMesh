// Playwright 真实后端端到端配置（与 playwright.config.js 的 mock 版本互补）。
// 使用在 CI 中由 docker compose 起整栈后对 http://127.0.0.1:8080 的 /enterprise/ 进行真正联调。
// 本配置不启用任何 mock；只跑专门标记为 real 的 spec（testDir=./e2e-real）。
import { defineConfig, devices } from '@playwright/test'

export default defineConfig({
  testDir: './e2e-real',
  fullyParallel: false,
  forbidOnly: true,
  workers: 1,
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
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }]
})
