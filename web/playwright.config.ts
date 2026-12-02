import { defineConfig, devices } from '@playwright/test'

// End-to-end tests exercise a real Go coordinator and real Chromium workers.
// Build swarm.exe and web/dist before running, or let verify.ps1 do it.
export default defineConfig({
  testDir: './e2e',
  timeout: 120_000,
  expect: { timeout: 30_000 },
  fullyParallel: false,
  workers: 1,
  reporter: [['list']],
  use: {
    baseURL: process.env.SWARM_BASE_URL ?? 'http://127.0.0.1:8080',
    trace: 'retain-on-failure',
  },
  projects: [
    { name: 'chromium', use: { ...devices['Desktop Chrome'] } },
    { name: 'firefox', use: { ...devices['Desktop Firefox'] } },
    { name: 'webkit', use: { ...devices['Desktop Safari'] } },
    { name: 'mobile-webkit', use: { ...devices['iPhone 13'] } },
  ],
  webServer: {
    command: 'swarm.exe -addr 127.0.0.1:8080 -static web/dist -verification sampled',
    cwd: '..',
    url: 'http://127.0.0.1:8080/api/health',
    reuseExistingServer: Boolean(process.env.SWARM_BASE_URL),
    timeout: 30_000,
  },
})
