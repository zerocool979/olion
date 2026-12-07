const { defineConfig, devices } = require('@playwright/test')

/**
 * Browser E2E configuration.
 *
 * The Next.js server and the Docker Compose stack are started by the caller
 * (locally or in CI). This config only drives the browser against E2E_BASE_URL.
 *
 * PLAYWRIGHT_CHANNEL=msedge can be used on Windows to reuse an installed
 * browser; CI leaves it unset and uses the Playwright-managed Chromium.
 */
module.exports = defineConfig({
  testDir: './e2e',
  fullyParallel: false,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  workers: 1,
  timeout: 90_000,
  expect: { timeout: 20_000 },
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  // When smoke-testing a deployed environment we must NOT start a local
  // Next.js server; the caller points E2E_BASE_URL at the live app.
  webServer:
    process.env.E2E_TARGET === 'production'
      ? undefined
      : {
          command: 'npm start',
          url: 'http://localhost:3000',
          reuseExistingServer: !process.env.CI,
          timeout: 120_000,
        },
  use: {
    baseURL: process.env.E2E_BASE_URL || 'http://localhost:3000',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    video: 'off',
  },
  projects: [
    {
      name: 'chromium',
      use: {
        ...devices['Desktop Chrome'],
        channel: process.env.PLAYWRIGHT_CHANNEL || undefined,
      },
    },
  ],
})
