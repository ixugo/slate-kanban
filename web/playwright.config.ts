import { defineConfig } from '@playwright/test'

/** Playwright 只跑 e2e 目录里的 *.e2e.ts，不会进 vitest */
export default defineConfig({
  testDir: './e2e',
  testMatch: 'ime.e2e.ts',
  fullyParallel: false,
  workers: 1,
  reporter: 'list',
  use: {
    baseURL: 'http://127.0.0.1:5199',
    headless: true,
    launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE },
    trace: 'retain-on-failure',
  },
  webServer: {
    command: 'npx vite --config vite.e2e.config.ts',
    url: 'http://127.0.0.1:5199/e2e/ime.html',
    reuseExistingServer: false,
    timeout: 120_000,
  },
})