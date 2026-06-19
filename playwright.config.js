const { defineConfig, devices } = require('@playwright/test');

const baseURL = process.env.TASK_CENTER_BASE_URL || 'http://127.0.0.1:5030';

module.exports = defineConfig({
  testDir: './tests',
  timeout: 60_000,
  expect: { timeout: 10_000 },
  outputDir: 'artifacts/task-center/playwright-results',
  use: {
    baseURL,
    actionTimeout: 15_000,
    navigationTimeout: 30_000,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure'
  },
  webServer: process.env.TASK_CENTER_BASE_URL
    ? undefined
    : {
        command: 'powershell -NoProfile -ExecutionPolicy Bypass -File scripts/start-task-center-audit-server.ps1',
        url: `${baseURL}/health`,
        reuseExistingServer: true,
        timeout: 120_000
      },
  projects: [
    {
      name: 'desktop',
      use: { ...devices['Desktop Chrome'], viewport: { width: 1366, height: 900 } }
    },
    {
      name: 'mobile',
      use: { ...devices['Pixel 5'], viewport: { width: 390, height: 844 } }
    }
  ],
  reporter: [['list'], ['html', { outputFolder: 'artifacts/task-center/playwright-report', open: 'never' }]]
});
