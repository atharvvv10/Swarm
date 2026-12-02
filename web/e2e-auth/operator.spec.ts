import { expect, test, type Browser, type BrowserContext } from '@playwright/test'
import { E2E_OPERATOR_TOKEN } from './token'

interface Snapshot {
  jobs: Array<{ id: string; state: string; totalTasks: number }>
  tasks: Array<{ id: string; state: string; workerId?: string }>
  workers: Array<{ id: string; status: string; label: string }>
  metrics: Array<{ jobId: string; mismatches: number; unitsVerified: number }>
}

interface ResultRecord {
  metadata: { workerId: string }
}

async function joinParticipant(browser: Browser, inviteURL: string, label: string): Promise<BrowserContext> {
  const context = await browser.newContext()
  const page = await context.newPage()
  page.on('pageerror', (error) => console.error(`[${label}] page error:`, error.message))
  await page.goto(inviteURL)
  await expect(page.getByText('Join compute session')).toBeVisible()
  await page.getByLabel('Device label').fill(label)
  await page.locator('.consent-box input').check()
  await page.getByRole('button', { name: 'Approve and join' }).click()
  await expect(page.getByText('Contributing to the cluster')).toBeVisible({ timeout: 30_000 })
  return context
}

test('operator token gates privileged REST and a real browser job still completes', async ({ page, browser, request }) => {
  page.on('pageerror', (error) => console.error('[host] page error:', error.message))

  const blocked = await request.post('/api/sessions', { data: { label: 'blocked' } })
  expect(blocked.status()).toBe(401)
  expect(blocked.headers()['www-authenticate']).toBe('Bearer')

  const config = await (await request.get('/api/config')).json() as { authRequired: boolean }
  expect(config.authRequired).toBe(true)

  await page.goto('/')
  await expect(page.getByText('Operator access')).toBeVisible()
  await page.getByLabel('Operator token').fill('wrong-operator-token')
  await page.getByRole('button', { name: 'Unlock host controls' }).click()
  await expect(page.getByRole('alert')).toContainText('operator token required')

  await page.getByLabel('Operator token').fill(E2E_OPERATOR_TOKEN)
  await page.getByRole('button', { name: 'Unlock host controls' }).click()
  await expect(page.getByRole('button', { name: 'Create session' })).toBeVisible()

  await page.getByRole('button', { name: 'Create session' }).click()
  await expect(page.locator('.room-code')).toBeVisible()
  const code = (await page.locator('.room-code').textContent())!.trim()
  const inviteURL = await page.getByLabel('Invitation URL').inputValue()
  const hostToken = await page.evaluate(() => JSON.parse(localStorage.getItem('swarm.host.session.v1') ?? '{}').hostToken as string)

  const headers = {
    Authorization: `Bearer ${E2E_OPERATOR_TOKEN}`,
    'X-Swarm-Host-Token': hostToken,
  }
  const participant = await joinParticipant(browser, inviteURL, 'Authenticated Worker')
  try {
    await expect.poll(async () => {
      const res = await request.get(`/api/sessions/${encodeURIComponent(code)}/state`, { headers })
      expect(res.ok()).toBeTruthy()
      return ((await res.json()) as Snapshot).workers.filter((w) => w.status === 'READY').length
    }).toBe(1)

    await page.getByRole('button', { name: 'Workloads' }).click()
    await page.getByLabel('Width (px)').fill('128')
    await page.getByLabel('Height (px)').fill('128')
    await page.getByLabel('Tile size (px)').fill('64')
    await page.getByRole('button', { name: 'Launch workload' }).click()

    let jobID = ''
    await expect.poll(async () => {
      const res = await request.get(`/api/sessions/${encodeURIComponent(code)}/state`, { headers })
      const snap = (await res.json()) as Snapshot
      jobID = snap.jobs.at(-1)?.id ?? ''
      return snap.jobs.at(-1)?.state ?? ''
    }).toBe('COMPLETED')

    const state = await (await request.get(`/api/sessions/${encodeURIComponent(code)}/state`, { headers })).json() as Snapshot
    expect(state.jobs.find((j) => j.id === jobID)?.totalTasks).toBe(4)
    expect(state.tasks).toHaveLength(4)
    expect(state.tasks.every((t) => t.state === 'COMPLETED')).toBe(true)
    expect(state.metrics.find((m) => m.jobId === jobID)?.mismatches).toBe(0)

    const results = await (await request.get(`/api/jobs/${jobID}/results`, { headers })).json() as Record<string, ResultRecord>
    expect(Object.keys(results)).toHaveLength(4)
    expect(new Set(Object.values(results).map((r) => r.metadata.workerId)).size).toBe(1)
  } finally {
    await participant.close()
  }
})
