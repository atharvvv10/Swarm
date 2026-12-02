import { defineConfig, devices } from '@playwright/test'
import { E2E_OPERATOR_TOKEN } from './e2e-auth/token'

// Separate config so the default e2e suite keeps the original unauthenticated
// prototype behaviour. This suite starts its own coordinator on port 8090.
export default defineConfig({
  testDir: './e2e-auth',
  timeout: 120_000,
  expect: { timeout: 30_000 },
  fullyParallel: false,
  workers: 1,
  reporter: [['list']],
  use: {
    baseURL: 'http://127.0.0.1:8090',
    trace: 'retain-on-failure',
    ...devices['Desktop Chrome'],
  },
  webServer: {
    command: 'swarm.exe -addr 127.0.0.1:8090 -static web/dist -verification sampled',
    cwd: '..',
    env: { SWARM_AUTH_TOKEN: E2E_OPERATOR_TOKEN },
    url: 'http://127.0.0.1:8090/api/health',
    reuseExistingServer: false,
    timeout: 30_000,
  },
})
