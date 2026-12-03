import { expect, test, type Browser, type BrowserContext } from '@playwright/test'

interface Snapshot {
  jobs: Array<{
    id: string
    state: string
    totalTasks: number
    workloadId: string
    mode?: string
    config?: Record<string, unknown>
    output?: { source?: string; filter?: string; format?: string }
  }>
  tasks: Array<{ id: string; state: string; workerId?: string; previousWorkerId?: string }>
  workers: Array<{ id: string; status: string; label: string; completedTasks: number }>
  metrics: Array<{
    jobId: string
    mismatches: number
    unitsVerified: number
    resultMsTotal: number
    recoveries: number
    workerTasks: Record<string, number>
  }>
  events: Array<{ type: string; workerId?: string; jobId?: string }>
}

interface ResultRecord {
  metadata: { workerId: string; params: { tileX: number; tileY: number; filter?: string; source?: string } }
}

const hostState = (request: any, code: string, hostToken: string) =>
  request.get(`/api/sessions/${encodeURIComponent(code)}/state`, { headers: { 'X-Swarm-Host-Token': hostToken } })

async function joinParticipant(
  browser: Browser, inviteURL: string, label: string,
  prepare?: (context: BrowserContext) => Promise<void>,
): Promise<BrowserContext> {
  const context = await browser.newContext()
  await prepare?.(context)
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

test('two real browser workers execute and reconstruct a distributed fractal', async ({ page, browser, request }) => {
  page.on('pageerror', (error) => console.error('[host] page error:', error.message))
  await page.goto('/')
  await page.getByRole('button', { name: 'Create session' }).click()
  await expect(page.locator('.room-code')).toBeVisible()
  const inviteURL = await page.getByLabel('Invitation URL').inputValue()
  const code = (await page.locator('.room-code').textContent())!.trim()
  const hostToken = await page.evaluate(() => JSON.parse(localStorage.getItem('swarm.host.session.v1') ?? '{}').hostToken as string)

  await joinParticipant(browser, inviteURL, 'Alpha')
  await joinParticipant(browser, inviteURL, 'Bravo')

  await expect.poll(async () => {
    const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
    return snap.workers.filter((w) => w.status === 'READY').length
  }).toBe(2)

  await page.getByRole('button', { name: 'Workloads' }).click()
  await page.getByLabel('Width (px)').fill('128')
  await page.getByLabel('Height (px)').fill('128')
  await page.getByLabel('Tile size (px)').fill('64')
  await page.getByLabel('Scheduler').selectOption('roundrobin')
  await page.getByRole('button', { name: 'Launch workload' }).click()

  let jobID = ''
  await expect.poll(async () => {
    const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
    const job = snap.jobs.at(-1)
    jobID = job?.id ?? ''
    return job?.state ?? ''
  }).toBe('COMPLETED')

  const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
  const job = snap.jobs.find((j) => j.id === jobID)!
  expect(job.totalTasks).toBe(4)
  expect(snap.tasks).toHaveLength(4)
  expect(snap.tasks.every((t) => t.state === 'COMPLETED')).toBe(true)

  const assignedWorkers = new Set(
    snap.events.filter((e) => e.type === 'task.assigned' && e.jobId === jobID).map((e) => e.workerId),
  )
  expect(assignedWorkers.size).toBe(2)

  const results = await (await request.get(`/api/jobs/${jobID}/results`, { headers: { 'X-Swarm-Host-Token': hostToken } })).json() as Record<string, ResultRecord>
  expect(Object.keys(results)).toHaveLength(4)
  const resultWorkers = new Set(Object.values(results).map((r) => r.metadata.workerId))
  expect(resultWorkers.size).toBe(2)
  const tiles = new Set(Object.values(results).map((r) => `${r.metadata.params.tileX},${r.metadata.params.tileY}`))
  expect(tiles).toEqual(new Set(['0,0', '64,0', '0,64', '64,64']))

  const metric = snap.metrics.find((m) => m.jobId === jobID)!
  expect(metric.mismatches).toBe(0)
  expect(metric.unitsVerified).toBeGreaterThan(0)
  expect(metric.resultMsTotal).toBeGreaterThanOrEqual(0)
  expect(metric.resultMsTotal).toBeLessThan(10_000)
  expect(Object.keys(metric.workerTasks)).toHaveLength(2)
  expect(snap.events.some((e) => e.type === 'task.started' && e.jobId === jobID)).toBe(true)

  // The host reconstructs the image from accepted tiles only.
  await page.getByRole('button', { name: 'Jobs' }).click()
  await expect(page.locator('canvas.fractal-canvas')).toBeVisible()
  await expect.poll(async () => page.locator('canvas.fractal-canvas').evaluate((canvas: HTMLCanvasElement) => {
    const data = canvas.getContext('2d')!.getImageData(0, 0, canvas.width, canvas.height).data
    let count = 0
    for (let i = 0; i < data.length; i += 4) {
      if (data[i]! > 8 || data[i + 1]! > 8 || data[i + 2]! > 8) count++
    }
    return count
  })).toBeGreaterThan(1000)

  const report = await request.get(`/api/jobs/${jobID}/report?format=csv`, { headers: { 'X-Swarm-Host-Token': hostToken } })
  expect(report.ok()).toBeTruthy()
  const csv = await report.text()
  expect(csv).toContain('wallClockMs')
  expect(csv).toContain(jobID)
})

test('two real browser workers execute a distributed image filter batch', async ({ page, browser, request }) => {
  page.on('pageerror', (error) => console.error('[host] page error:', error.message))
  await page.goto('/')
  await page.getByRole('button', { name: 'Create session' }).click()
  const inviteURL = await page.getByLabel('Invitation URL').inputValue()
  const code = (await page.locator('.room-code').textContent())!.trim()
  const hostToken = await page.evaluate(() => JSON.parse(localStorage.getItem('swarm.host.session.v1') ?? '{}').hostToken as string)

  await joinParticipant(browser, inviteURL, 'Filter Alpha')
  await joinParticipant(browser, inviteURL, 'Filter Bravo')

  await expect.poll(async () => {
    const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
    return snap.workers.filter((w) => w.status === 'READY').length
  }).toBe(2)

  await page.getByRole('button', { name: 'Workloads' }).click()
  await page.getByRole('button', { name: 'Batch image filters' }).click()
  await page.getByLabel('Width (px)').fill('128')
  await page.getByLabel('Height (px)').fill('128')
  await page.getByLabel('Tile size (px)').fill('64')
  await page.getByLabel('Seed (uint32)').fill('7')
  await page.getByLabel('Source pattern').selectOption('checker')
  await page.getByLabel('Filter').selectOption('invert')
  await page.getByLabel('Scheduler').selectOption('roundrobin')
  await page.getByRole('button', { name: 'Launch workload' }).click()

  let jobID = ''
  await expect.poll(async () => {
    const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
    const job = snap.jobs.at(-1)
    jobID = job?.id ?? ''
    return job?.state ?? ''
  }).toBe('COMPLETED')

  const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
  const job = snap.jobs.find((j) => j.id === jobID)!
  expect(job.workloadId).toBe('batch-image')
  expect(job.totalTasks).toBe(4)
  expect(job.output).toMatchObject({ format: 'rgba8', source: 'checker', filter: 'invert' })
  expect(snap.tasks).toHaveLength(4)
  expect(snap.tasks.every((t) => t.state === 'COMPLETED')).toBe(true)

  const assignedWorkers = new Set(
    snap.events.filter((e) => e.type === 'task.assigned' && e.jobId === jobID).map((e) => e.workerId),
  )
  expect(assignedWorkers.size).toBe(2)

  const results = await (await request.get(`/api/jobs/${jobID}/results`, { headers: { 'X-Swarm-Host-Token': hostToken } })).json() as Record<string, ResultRecord>
  expect(Object.keys(results)).toHaveLength(4)
  expect(new Set(Object.values(results).map((r) => r.metadata.workerId)).size).toBe(2)
  expect(Object.values(results).every((r) => r.metadata.params.filter === 'invert')).toBe(true)

  const metric = snap.metrics.find((m) => m.jobId === jobID)!
  expect(metric.mismatches).toBe(0)
  expect(metric.unitsVerified).toBeGreaterThan(0)
  expect(Object.keys(metric.workerTasks)).toHaveLength(2)

  await page.getByRole('button', { name: 'Jobs' }).click()
  await expect(page.locator('canvas.fractal-canvas')).toBeVisible()
  await expect.poll(async () => page.locator('canvas.fractal-canvas').evaluate((canvas: HTMLCanvasElement) => {
    const data = canvas.getContext('2d')!.getImageData(0, 0, canvas.width, canvas.height).data
    let count = 0
    for (let i = 0; i < data.length; i += 4) {
      if (data[i]! > 8 || data[i + 1]! > 8 || data[i + 2]! > 8) count++
    }
    return count
  })).toBeGreaterThan(1000)
})

test('guided benchmark runs the same workload on one worker and then on two', async ({ page, browser, request }) => {
  await page.goto('/')
  await page.getByRole('button', { name: 'Create session' }).click()
  const invite = await page.getByLabel('Invitation URL').inputValue()
  expect(new URL(invite).pathname).toMatch(/^\/j\/[a-z2-7]{16}$/)
  const code = (await page.locator('.room-code').textContent())!.trim()
  const hostToken = await page.evaluate(() => JSON.parse(localStorage.getItem('swarm.host.session.v1')!).hostToken as string)
  await page.getByRole('button', { name: 'Benchmarks', exact: true }).click()
  const run = page.getByRole('button', { name: 'Run comparison' })
  await expect(run).toBeDisabled()
  const first = await joinParticipant(browser, invite, 'Benchmark Alpha')
  await expect(run).toBeDisabled()
  const second = await joinParticipant(browser, invite, 'Benchmark Bravo')
  try {
    await expect(run).toBeEnabled()
    await run.click()
    const result = page.getByRole('region', { name: 'Guided comparison results' })
    await expect(result).toContainText('One-device time ÷ shared time', { timeout: 60_000 })
    await expect(result).toContainText('Benchmark Alpha')
    await expect(result).toContainText('Benchmark Bravo')
    await expect(result).toContainText('0 reconnects · 0 recovered tasks · 0 sampled mismatches')
    const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
    expect(snap.jobs.map(job => [job.mode, job.state])).toEqual([['single', 'COMPLETED'], ['distributed', 'COMPLETED']])
    expect(snap.jobs[0]!.config).toEqual(snap.jobs[1]!.config)
    expect(snap.jobs.map(job => Object.keys(snap.metrics.find(metrics => metrics.jobId === job.id)!.workerTasks).length)).toEqual([1, 2])
  } finally {
    await first.close()
    await second.close()
  }
})

test('worker loss reassigns tasks and the job still completes', async ({ page, browser, request }) => {
  page.on('pageerror', (error) => console.error('[host] page error:', error.message))
  await page.goto('/')
  await page.getByRole('button', { name: 'Create session' }).click()
  const inviteURL = await page.getByLabel('Invitation URL').inputValue()
  const code = (await page.locator('.room-code').textContent())!.trim()
  const hostToken = await page.evaluate(() => JSON.parse(localStorage.getItem('swarm.host.session.v1') ?? '{}').hostToken as string)

  const contexts = [
    await joinParticipant(browser, inviteURL, 'Recovery Alpha', context =>
      context.routeWebSocket('**/ws', worker => {
        const coordinator = worker.connectToServer()
        worker.onMessage(message => {
          // Keep Alpha's leases outstanding until its real socket closes.
          if (typeof message === 'string' && JSON.parse(message).type === 'TASK_RESULT') return
          coordinator.send(message)
        })
      }),
    ),
    await joinParticipant(browser, inviteURL, 'Recovery Bravo'),
  ]
  try {
    await expect.poll(async () => {
      const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
      return snap.workers.filter((w) => w.status === 'READY').length
    }).toBe(2)

    const submitted = page.waitForResponse((response) =>
      response.request().method() === 'POST' && response.url().endsWith('/jobs'),
    )
    await page.getByRole('button', { name: 'Run demo' }).click()
    const response = await submitted
    expect(response.status()).toBe(202)
    const { id: jobID, totalTasks } = await response.json() as { id: string; totalTasks: number }

    let droppedWorkerID = ''
    await expect.poll(async () => {
      const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
      droppedWorkerID = snap.workers.find((w) => w.label === 'Recovery Alpha')?.id ?? ''
      return droppedWorkerID !== '' &&
        snap.tasks.some(t => t.id.startsWith(`${jobID}-`) && t.state === 'RUNNING' && t.workerId === droppedWorkerID)
    }, { intervals: [10, 25, 50], timeout: 30_000 }).toBe(true)

    await contexts[0].close()

    await expect.poll(async () => {
      const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
      return snap.jobs.find((j) => j.id === jobID)?.state ?? ''
    }, { timeout: 60_000 }).toBe('COMPLETED')

    const snap = await (await hostState(request, code, hostToken)).json() as Snapshot
    expect(snap.tasks).toHaveLength(totalTasks)
    expect(snap.tasks.every((t) => t.state === 'COMPLETED')).toBe(true)
    const metric = snap.metrics.find((m) => m.jobId === jobID)!
    expect(metric.mismatches).toBe(0)
    expect(metric.recoveries).toBeGreaterThan(0)
    expect(Object.keys(metric.workerTasks).length).toBeGreaterThanOrEqual(1)
    expect(snap.tasks.some((t) => t.previousWorkerId === droppedWorkerID && t.workerId !== droppedWorkerID)).toBe(true)

    const results = await (await request.get(`/api/jobs/${jobID}/results`, {
      headers: { 'X-Swarm-Host-Token': hostToken },
    })).json() as Record<string, unknown>
    expect(Object.keys(results)).toHaveLength(totalTasks)
    await expect(page.getByRole('heading', { name: 'Recovery demo' })).toBeVisible()
    await expect(page.getByRole('heading', { name: 'Live tile view' })).toBeVisible()
    await expect(page.locator('.tile-overlay')).toBeVisible()
    await expect(page.getByRole('region', { name: 'Tile recovery' })).toContainText('Finished by Recovery Bravo')
    await expect(page.getByRole('region', { name: 'Tile recovery' })).toContainText('left Recovery Alpha')
    await expect.poll(() => page.locator('.tile-overlay').evaluate((canvas: HTMLCanvasElement) => {
      const pixels = canvas.getContext('2d')!.getImageData(0, 0, canvas.width, canvas.height).data
      for (let i = 0; i < pixels.length; i += 4) {
        if (pixels[i] === 251 && pixels[i + 1] === 191 && pixels[i + 2] === 36 && pixels[i + 3] === 255) return true
      }
      return false
    })).toBe(true)
  } finally {
    await Promise.all(contexts.map(context => context.close()))
  }
})

test('cancelling a running task leaves the browser worker usable for the next job', async ({ browser, request }) => {
  const created = await (await request.post('/api/sessions', { data: { label: 'cancel regression' } })).json() as {
    code: string
    inviteURL: string
    hostToken: string
  }
  const participant = await joinParticipant(browser, created.inviteURL, 'Cancel Worker')
  try {
    await expect.poll(async () => {
      const snap = await (await hostState(request, created.code, created.hostToken)).json() as Snapshot
      return snap.workers.filter((w) => w.status === 'READY').length
    }).toBe(1)

    const headers = { 'X-Swarm-Host-Token': created.hostToken }
    const longJob = await request.post(`/api/sessions/${encodeURIComponent(created.code)}/jobs`, {
      headers,
      data: {
        workloadId: 'mandelbrot', mode: 'distributed', scheduler: 'pull',
        verification: 'sampled', label: 'cancel-long-task',
        config: {
          width: 512, height: 512, maxIter: 10000, zoom: 1,
          centerX: -0.5, centerY: 0, tileSize: 512, palette: 'viridis',
        },
      },
    })
    expect(longJob.status()).toBe(202)
    const longJobID = (await longJob.json() as { id: string }).id

    await expect.poll(async () => {
      const snap = await (await hostState(request, created.code, created.hostToken)).json() as Snapshot
      return snap.tasks.some((t) => t.state === 'RUNNING')
    }, { intervals: [10, 25, 50], timeout: 30_000 }).toBe(true)

    const cancelled = await request.post(`/api/jobs/${longJobID}/cancel`, { headers })
    expect(cancelled.status()).toBe(200)
    await expect.poll(async () => {
      const snap = await (await hostState(request, created.code, created.hostToken)).json() as Snapshot
      return snap.jobs.find((j) => j.id === longJobID)?.state ?? ''
    }).toBe('CANCELLED')

    const shortJob = await request.post(`/api/sessions/${encodeURIComponent(created.code)}/jobs`, {
      headers,
      data: {
        workloadId: 'mandelbrot', mode: 'distributed', scheduler: 'pull',
        verification: 'sampled', label: 'cancel-follow-up',
        config: {
          width: 64, height: 64, maxIter: 32, zoom: 1,
          centerX: -0.5, centerY: 0, tileSize: 32, palette: 'viridis',
        },
      },
    })
    expect(shortJob.status()).toBe(202)
    const shortJobID = (await shortJob.json() as { id: string }).id
    await expect.poll(async () => {
      const snap = await (await hostState(request, created.code, created.hostToken)).json() as Snapshot
      return snap.jobs.find((j) => j.id === shortJobID)?.state ?? ''
    }, { timeout: 30_000 }).toBe('COMPLETED')

    const snap = await (await hostState(request, created.code, created.hostToken)).json() as Snapshot
    expect(snap.workers.some((w) => w.status === 'READY')).toBe(true)
    expect(snap.tasks.filter((t) => t.state === 'COMPLETED')).toHaveLength(4)
  } finally {
    await participant.close()
  }
})

test('REST rejects cross-role credentials and unknown workloads', async ({ request }) => {
  const created = await (await request.post('/api/sessions', { data: { label: 'auth test' } })).json() as {
    code: string
    hostToken: string
    participantToken: string
  }
  const badHost = await request.post(`/api/sessions/${created.code}/jobs`, {
    headers: { 'X-Swarm-Host-Token': created.participantToken },
    data: { workloadId: 'mandelbrot', config: {}, scheduler: 'pull', mode: 'distributed' },
  })
  expect(badHost.status()).toBe(401)

  const badConfig = await request.post(`/api/sessions/${created.code}/jobs`, {
    headers: { 'X-Swarm-Host-Token': created.hostToken },
    data: { workloadId: 'unknown', config: {}, scheduler: 'pull', mode: 'distributed' },
  })
  expect(badConfig.status()).toBe(400)

  const health = await (await request.get('/api/health')).json() as { ok: boolean; protocol: number }
  expect(health).toMatchObject({ ok: true, protocol: 1 })
})
