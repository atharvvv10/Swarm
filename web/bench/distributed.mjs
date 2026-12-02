import { chromium } from '@playwright/test'
import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'

// This benchmark drives real Chromium workers against a real Go coordinator.
// Every number written here is read from the coordinator's own metrics report;
// nothing is estimated or synthesised by this script.

const baseURL = process.env.SWARM_BASE_URL ?? 'http://127.0.0.1:8080'
const workload = process.env.SWARM_WORKLOAD ?? 'mandelbrot'
const workerCounts = numbers(process.env.SWARM_WORKER_COUNTS ?? process.env.SWARM_WORKERS ?? '1,2,4')
const width = Number(process.env.SWARM_WIDTH ?? 256)
const height = Number(process.env.SWARM_HEIGHT ?? 256)
const schedulerNames = strings(process.env.SWARM_SCHEDULERS ?? process.env.SWARM_SCHEDULER ?? 'roundrobin')
const tileSizes = numbers(process.env.SWARM_TILES ?? process.env.SWARM_TILE ?? '64')
const maxIters = numbers(process.env.SWARM_MAX_ITERS ?? process.env.SWARM_MAX_ITER ?? '128')
const sources = strings(process.env.SWARM_SOURCES ?? process.env.SWARM_SOURCE ?? 'checker')
const filters = strings(process.env.SWARM_FILTERS ?? process.env.SWARM_FILTER ?? 'invert')
const sampleCounts = numbers(process.env.SWARM_SAMPLES_LIST ?? process.env.SWARM_SAMPLES ?? '2000000')
const samplesPerTasks = numbers(process.env.SWARM_SAMPLES_PER_TASK_LIST ?? process.env.SWARM_SAMPLES_PER_TASK ?? '100000')
const seed = Number(process.env.SWARM_SEED ?? 2026)
const outDir = path.resolve('bench/results')
const jobTimeoutMs = Number(process.env.SWARM_JOB_TIMEOUT_MS ?? 180_000)
const reps = Math.max(1, Number(process.env.SWARM_REPS ?? 1))
const warmups = Math.max(0, Number(process.env.SWARM_WARMUPS ?? 0))
const faultCloseWorkers = Math.max(0, Number(process.env.SWARM_FAULT_CLOSE_WORKERS ?? 0))
const verificationMode = process.env.SWARM_VERIFICATION ?? 'sampled'

const SUPPORTED = new Set(['mandelbrot', 'batch-image', 'montecarlo'])
const VERIFICATION_MODES = new Set(['sampled', 'full'])
const SCHEDULERS = new Set(['pull', 'static', 'roundrobin', 'adaptive'])
const SOURCES = new Set(['gradient', 'checker', 'noise'])
const FILTERS = new Set(['grayscale', 'invert', 'sepia', 'blur', 'edge'])

if (!SUPPORTED.has(workload)) throw new Error(`unsupported benchmark workload: ${workload}`)
if (!VERIFICATION_MODES.has(verificationMode)) throw new Error(`unsupported verification mode: ${verificationMode}`)
if (!workerCounts.length) throw new Error('SWARM_WORKER_COUNTS must contain at least one positive integer')
if (faultCloseWorkers > 0 && Math.min(...workerCounts) <= faultCloseWorkers) {
  throw new Error('SWARM_FAULT_CLOSE_WORKERS must be smaller than every worker count')
}
for (const name of schedulerNames) {
  if (!SCHEDULERS.has(name)) throw new Error(`unsupported scheduler: ${name}`)
}
if (workload === 'batch-image') {
  for (const source of sources) if (!SOURCES.has(source)) throw new Error(`unsupported source: ${source}`)
  for (const filter of filters) if (!FILTERS.has(filter)) throw new Error(`unsupported filter: ${filter}`)
}

function strings(raw) {
  return String(raw).split(',').map((v) => v.trim()).filter(Boolean)
}

function numbers(raw) {
  return strings(raw).map((v) => Number(v)).filter((v) => Number.isFinite(v) && v > 0)
}

function variants() {
  const out = []
  for (const scheduler of schedulerNames) {
    if (workload === 'montecarlo') {
      for (const samples of sampleCounts) {
        for (const samplesPerTask of samplesPerTasks) {
          out.push({ scheduler, samples, samplesPerTask })
        }
      }
    } else if (workload === 'batch-image') {
      for (const tileSize of tileSizes) {
        for (const source of sources) {
          for (const filter of filters) out.push({ scheduler, tileSize, source, filter })
        }
      }
    } else {
      for (const tileSize of tileSizes) {
        for (const maxIter of maxIters) out.push({ scheduler, tileSize, maxIter })
      }
    }
  }
  return out
}

function taskCount(variant) {
  if (workload === 'montecarlo') return Math.ceil(variant.samples / variant.samplesPerTask)
  return Math.ceil(width / variant.tileSize) * Math.ceil(height / variant.tileSize)
}

function jobConfig(variant) {
  if (workload === 'batch-image') {
    return { width, height, tileSize: variant.tileSize, seed, source: variant.source, filter: variant.filter }
  }
  if (workload === 'montecarlo') {
    return { samples: variant.samples, samplesPerTask: variant.samplesPerTask, seed, quantity: 'pi' }
  }
  return {
    width, height, maxIter: variant.maxIter, zoom: 1, centerX: -0.5, centerY: 0,
    tileSize: variant.tileSize, palette: 'viridis',
  }
}

const VARIANT_COLUMNS = [
  'scheduler', 'tileSize', 'maxIter', 'source', 'filter', 'samples', 'samplesPerTask',
]

function variantKey(variant) {
  return VARIANT_COLUMNS
    .filter((key) => variant[key] !== '' && variant[key] !== undefined && variant[key] !== null)
    .map((key) => `${key}=${variant[key]}`)
    .join(',')
}

async function api(method, url, body, token) {
  const res = await fetch(baseURL + url, {
    method,
    headers: {
      ...(body ? { 'Content-Type': 'application/json' } : {}),
      ...(token ? { 'X-Swarm-Host-Token': token } : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
  })
  if (!res.ok) throw new Error(`${method} ${url} -> ${res.status}: ${await res.text()}`)
  return res.json()
}

async function poll(label, fn, timeoutMs = 120_000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const value = await fn()
    if (value) return value
    await sleep(100)
  }
  throw new Error(`timed out waiting for ${label}`)
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

async function waitWorkers(created, count) {
  return poll(`${count} ready workers`, async () => {
    const snap = await api('GET', `/api/sessions/${encodeURIComponent(created.code)}/state`, undefined, created.hostToken)
    return snap.workers.filter((w) => w.status === 'READY').length === count ? snap : null
  })
}

async function joinWorkers(browser, created, count) {
  const contexts = []
  for (let i = 0; i < count; i++) {
    const context = await browser.newContext()
    const page = await context.newPage()
    page.on('pageerror', (error) => console.error(`[worker ${i + 1}] ${error.message}`))
    await page.goto(created.inviteURL)
    await page.getByLabel('Device label').fill(`bench-${i + 1}`)
    await page.locator('.consent-box input').check()
    await page.getByRole('button', { name: 'Approve and join' }).click()
    await page.getByText('Contributing to the cluster').waitFor({ timeout: 60_000 })
    contexts.push(context)
  }
  return contexts
}

function median(values) {
  const sorted = [...values].sort((a, b) => a - b)
  const mid = Math.floor(sorted.length / 2)
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2
}
function variability(values) {
  if (values.length < 2) return 0
  const med = median(values)
  const mean = values.reduce((a, b) => a + b, 0) / values.length
  const variance = values.reduce((a, b) => a + (b - mean) ** 2, 0) / (values.length - 1)
  const stddev = Math.sqrt(variance)
  return med === 0 ? 0 : stddev / med
}

async function runSingleJob(browser, count, variant, labelSuffix) {
  const key = variantKey(variant)
  const caseLabel = `bench-${workload}-${count}-${labelSuffix}`
  const created = await api('POST', '/api/sessions', { label: caseLabel })
  const contexts = await joinWorkers(browser, created, count)
  try {
    const ready = await waitWorkers(created, count)
    const job = await api('POST', `/api/sessions/${encodeURIComponent(created.code)}/jobs`, {
      workloadId: workload, mode: 'distributed', scheduler: variant.scheduler,
      verification: verificationMode, label: caseLabel, config: jobConfig(variant),
    }, created.hostToken)

    if (faultCloseWorkers > 0) {
      const targetIDs = Array.from({ length: faultCloseWorkers }, (_, i) => (
        ready.workers.find((w) => w.label === `bench-${i + 1}`)?.id
      ))
      if (targetIDs.some((id) => !id)) {
        throw new Error('could not map fault-injection workers to ready browser contexts')
      }
      await poll(`task assignment to dropped workers for job ${job.id}`, async () => {
        const state = await api('GET', `/api/sessions/${encodeURIComponent(created.code)}/state`, undefined, created.hostToken)
        const assigned = new Set(state.events
          .filter((e) => e.type === 'task.assigned' && e.jobId === job.id)
          .map((e) => e.workerId))
        return targetIDs.every((id) => assigned.has(id)) ? state : null
      }, jobTimeoutMs)
      // Contexts follow join order, which is encoded in each worker label.
      for (let index = 0; index < faultCloseWorkers; index++) {
        await contexts[index].close()
        contexts[index] = null
      }
    }

    let snap
    try {
      snap = await poll(`job ${job.id}`, async () => {
        const state = await api('GET', `/api/sessions/${encodeURIComponent(created.code)}/state`, undefined, created.hostToken)
        const current = state.jobs.find((j) => j.id === job.id)
        return current?.state === 'COMPLETED' ? state : null
      }, jobTimeoutMs)
    } catch (err) {
      const state = await api('GET', `/api/sessions/${encodeURIComponent(created.code)}/state`, undefined, created.hostToken)
      console.error(`diagnostic state for ${key} job ${job.id}:\n${JSON.stringify({
        job: state.jobs.find((j) => j.id === job.id),
        workers: state.workers.map((w) => ({
          id: w.id, status: w.status, activeTasks: w.activeTasks,
          freeSlots: w.freeSlots, completedTasks: w.completedTasks,
        })),
        taskStates: state.tasks.reduce((acc, t) => { acc[t.state] = (acc[t.state] ?? 0) + 1; return acc }, {}),
        metric: state.metrics.find((m) => m.jobId === job.id),
        events: state.events.filter((e) => e.jobId === job.id).slice(-12),
      }, null, 2)}`)
      throw err
    }

    const metric = snap.metrics.find((m) => m.jobId === job.id)
    if (!metric) throw new Error(`no metric for job ${job.id}`)
    if (metric.mismatches !== 0) throw new Error(`verification mismatches: ${metric.mismatches}`)
    const activeWorkers = Object.keys(metric.workerTasks).length
    const minimumWorkers = Math.max(1, count - faultCloseWorkers)
    if (activeWorkers < minimumWorkers || activeWorkers > count) {
      throw new Error(`expected ${minimumWorkers}-${count} contributing workers for ${key}, got ${activeWorkers}`)
    }
    if (faultCloseWorkers > 0 && metric.recoveries < 1) {
      throw new Error(`fault case recorded no task recovery for ${key}`)
    }
    return {
      workload,
      scheduler: variant.scheduler,
      tileSize: variant.tileSize ?? '',
      maxIter: variant.maxIter ?? '',
      source: variant.source ?? '',
      filter: variant.filter ?? '',
      samples: variant.samples ?? '',
      samplesPerTask: variant.samplesPerTask ?? '',
      workers: count,
      verificationMode,
      faultCloseWorkers,
      jobId: job.id,
      tasks: job.totalTasks,
      wallClockMs: metric.wallClockMs,
      computeMsTotal: metric.computeMsTotal,
      queueMsTotal: metric.queueMsTotal,
      resultMsTotal: metric.resultMsTotal,
      verificationMs: metric.verificationMs,
      bytesTotal: metric.bytesTotal,
      unitsVerified: metric.unitsVerified,
      mismatches: metric.mismatches,
      retries: metric.retries,
      recoveries: metric.recoveries,
      activeWorkers,
      throughputUnit: workload === 'montecarlo' ? 'samples' : 'pixels',
      throughputUnits: workload === 'montecarlo' ? variant.samples : width * height,
    }
  } finally {
    for (const context of contexts) if (context) await context.close()
  }
}

async function runCase(browser, count, variant) {
  const key = variantKey(variant)
  for (let i = 0; i < warmups; i++) {
    console.log(`warmup ${i + 1}/${warmups} workload=${workload} ${key} workers=${count}`)
    await runSingleJob(browser, count, variant, `warmup-${i + 1}`)
  }
  const runs = []
  for (let i = 0; i < reps; i++) {
    const row = await runSingleJob(browser, count, variant, `rep-${i + 1}`)
    runs.push(row)
    console.log(`workload=${workload} ${key} workers=${count} rep=${i + 1}/${reps} job=${row.jobId} wall=${row.wallClockMs.toFixed(1)}ms`)
  }
  const wall = runs.map((r) => r.wallClockMs)
  const compute = runs.map((r) => r.computeMsTotal)
  const queue = runs.map((r) => r.queueMsTotal)
  const result = runs.map((r) => r.resultMsTotal)
  const base = runs[Math.floor(runs.length / 2)]
  return {
    ...base,
    reps,
    warmups,
    wallClockMsMedian: median(wall),
    wallClockMsMin: Math.min(...wall),
    wallClockMsMax: Math.max(...wall),
    wallClockMsCV: variability(wall),
    computeMsTotalMedian: median(compute),
    queueMsTotalMedian: median(queue),
    resultMsTotalMedian: median(result),
    allJobIds: runs.map((r) => r.jobId),
    rawRuns: runs,
  }
}

const health = await fetch(baseURL + '/api/health')
if (!health.ok) throw new Error(`coordinator is not healthy at ${baseURL}: ${health.status}`)

const maxWorkers = Math.max(...workerCounts)
const cases = []
for (const variant of variants()) {
  if (taskCount(variant) < maxWorkers) {
    throw new Error(`${variantKey(variant)} creates ${taskCount(variant)} tasks, fewer than ${maxWorkers} workers`)
  }
  for (const count of workerCounts) cases.push({ count, variant })
}

const browser = await chromium.launch({ headless: true })
const rows = []
try {
  for (const testCase of cases) rows.push(await runCase(browser, testCase.count, testCase.variant))
} finally {
  await browser.close()
}

const baselineWorkers = Math.min(...workerCounts)
const enriched = rows.map((row) => {
  const baseline = rows.find((other) => variantKey(other) === variantKey(row) && other.workers === baselineWorkers)
  const baselineWall = baseline?.wallClockMsMedian ?? row.wallClockMsMedian ?? row.wallClockMs
  const wall = row.wallClockMsMedian ?? row.wallClockMs
  return {
    ...row,
    wallClockMs: wall,
    throughputPerSecond: Math.round((row.throughputUnits * 1000) / Math.max(wall, 0.001)),
    speedup: Number((baselineWall / Math.max(wall, 0.001)).toFixed(3)),
  }
})

await mkdir(outDir, { recursive: true })
const stamp = new Date().toISOString().replaceAll(':', '-')
const jsonReport = {
  generatedAt: new Date().toISOString(),
  baseURL, workload, width, height, workerCounts, reps, warmups, faultCloseWorkers, verificationMode,
  methodology: {
    workers: 'real Chromium browser contexts via Playwright',
    verification: verificationMode,
    execution: 'real coordinator + WebSocket + Web Workers',
    timingSource: 'coordinator metrics only',
    aggregation: 'median across measured reps; warmups excluded',
    faultInjection: faultCloseWorkers > 0
      ? `first ${faultCloseWorkers} browser contexts closed after task assignment; job completion requires task recovery`
      : 'none',
  },
  variants: variants().map((variant) => ({ ...variant, tasks: taskCount(variant), config: jobConfig(variant) })),
  rows: enriched,
}
await writeFile(path.join(outDir, `benchmark-${workload}-${stamp}.json`), JSON.stringify(jsonReport, null, 2))

const header = [
  'workload', 'scheduler', 'tileSize', 'maxIter', 'source', 'filter', 'samples', 'samplesPerTask',
  'workers', 'verificationMode', 'faultCloseWorkers', 'reps', 'warmups', 'jobId', 'tasks', 'wallClockMsMedian', 'wallClockMsMin', 'wallClockMsMax', 'wallClockMsCV',
  'computeMsTotalMedian', 'queueMsTotalMedian', 'resultMsTotalMedian', 'verificationMs',
  'bytesTotal', 'unitsVerified', 'activeWorkers', 'recoveries', 'throughputUnit', 'throughputPerSecond', 'speedup',
].join(',')
const csv = [header, ...enriched.map((r) => [
  r.workload, r.scheduler, r.tileSize, r.maxIter, r.source, r.filter, r.samples, r.samplesPerTask,
  r.workers, r.verificationMode, r.faultCloseWorkers ?? 0, r.reps ?? 1, r.warmups ?? 0, r.jobId, r.tasks,
  (r.wallClockMsMedian ?? r.wallClockMs).toFixed(2), (r.wallClockMsMin ?? r.wallClockMs).toFixed(2),
  (r.wallClockMsMax ?? r.wallClockMs).toFixed(2), (r.wallClockMsCV ?? 0).toFixed(4),
  (r.computeMsTotalMedian ?? r.computeMsTotal).toFixed(2), (r.queueMsTotalMedian ?? r.queueMsTotal).toFixed(2),
  (r.resultMsTotalMedian ?? r.resultMsTotal).toFixed(2), r.verificationMs.toFixed(3),
  r.bytesTotal, r.unitsVerified, r.activeWorkers, r.recoveries ?? 0, r.throughputUnit, r.throughputPerSecond, r.speedup,
].join(','))].join('\n')
await writeFile(path.join(outDir, `latest-${workload}.csv`), csv + '\n')
await writeFile(path.join(outDir, 'latest.csv'), csv + '\n')
console.log(`\nwrote ${path.join(outDir, `latest-${workload}.csv`)}`)
