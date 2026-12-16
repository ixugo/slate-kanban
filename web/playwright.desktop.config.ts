import { defineConfig } from '@playwright/test'
import { mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

if (!process.env.SLATE_DESKTOP_E2E_ROOT) {
  const root = mkdtempSync(join(tmpdir(), 'slate-desktop-browser-'))
  writeFileSync(join(root, '.slate-browser-fixture'), 'temporary test data')
  process.env.SLATE_DESKTOP_E2E_ROOT = root
}
process.env.SLATE_DESKTOP_E2E_PORT ||= '18774'
const baseURL = 'http://127.0.0.1:' + process.env.SLATE_DESKTOP_E2E_PORT
export default defineConfig({
  testDir: './e2e',
  testMatch: process.env.SLATE_DESKTOP_E2E_SETUP === '1' ? 'desktop-setup.e2e.ts' : 'desktop-dispatch.e2e.ts',
  workers: 1,
  fullyParallel: false,
  retries: 0,
  timeout: 60_000,
  reporter: 'list',
  use: {
    baseURL, headless: true, locale: 'en-US',
    launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE },
    trace: 'retain-on-failure',
  },
  webServer: {
    command: 'node scripts/e2e-desktop-server.mjs',
    url: baseURL + '/health',
    reuseExistingServer: false,
    timeout: 300_000,
    gracefulShutdown: { signal: 'SIGTERM', timeout: 15000 },
  },
})
