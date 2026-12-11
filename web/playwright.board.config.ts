import { defineConfig } from '@playwright/test'

const port = Number(process.env.SLATE_E2E_PORT || 18773)
const baseURL = `http://127.0.0.1:${port}`

/** 看板键盘拖拽回归：临时 SQLite 服务 + 嵌入前端 */
export default defineConfig({
  testDir: './e2e',
  testMatch: 'board-keyboard-search.e2e.ts',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 60_000,
  reporter: 'list',
  use: {
    baseURL,
    headless: true,
    launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE },
    trace: 'retain-on-failure',
    locale: 'en-US',
  },
  webServer: {
    command: 'node scripts/e2e-board-server.mjs',
    url: `${baseURL}/health`,
    reuseExistingServer: false,
    timeout: 300_000,
  },
})