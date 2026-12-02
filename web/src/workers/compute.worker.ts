/// <reference lib="webworker" />
import {
  calibrate,
  hydrateBatchImageParams,
  imageOutputPixel,
  mulberry32,
  type BatchImageParams,
  type MandelbrotParams,
  type MonteCarloParams,
} from '../workloads/kernels'

export type ComputeRequest =
  | { type: 'calibrate'; id: string; iterations: number }
  | { type: 'task'; id: string; taskId: string; leaseId: string; workloadId: string; params: unknown }
  | { type: 'cancel'; taskId: string; leaseId?: string }

export type ComputeResponse =
  | { type: 'calibrated'; id: string; operations: number; durationMs: number }
  | { type: 'progress'; taskId: string; leaseId: string; progress: number }
  | {
      type: 'done'
      id: string
      taskId: string
      leaseId: string
      data: ArrayBuffer
      computeMs: number
      bytes: number
    }
  | { type: 'cancelled'; id: string; taskId: string; leaseId: string }
  | { type: 'error'; id: string; taskId?: string; leaseId?: string; message: string }

// Cancellation is keyed by lease, not only task ID: a retried task reuses its
// task ID with a new lease and must not inherit a stale cancellation.
const cancelled = new Set<string>()
const cancelKey = (taskId: string, leaseId: string) => `${taskId}\u0000${leaseId}`

class TaskCancelled extends Error {}

function post(msg: ComputeResponse, transfer?: Transferable[]) {
  ;(self as DedicatedWorkerGlobalScope).postMessage(msg, transfer ?? [])
}

self.onmessage = (event: MessageEvent<ComputeRequest>) => {
  const msg = event.data
  if (msg.type === 'cancel') {
    cancelled.add(cancelKey(msg.taskId, msg.leaseId ?? ''))
    return
  }
  if (msg.type === 'calibrate') {
    try {
      const result = calibrate(msg.iterations)
      post({ type: 'calibrated', id: msg.id, operations: result.operations, durationMs: result.durationMs })
    } catch (err) {
      post({ type: 'error', id: msg.id, message: err instanceof Error ? err.message : String(err) })
    }
    return
  }
  void runTask(msg)
}

const nextTick = () => new Promise<void>((resolve) => setTimeout(resolve, 0))

function checkCancelled(taskId: string, leaseId: string) {
  if (cancelled.has(cancelKey(taskId, leaseId))) {
    cancelled.delete(cancelKey(taskId, leaseId))
    throw new TaskCancelled('cancelled')
  }
}

async function runTask(msg: Extract<ComputeRequest, { type: 'task' }>) {
  const start = performance.now()
  try {
    checkCancelled(msg.taskId, msg.leaseId)
    let bytes: Uint8Array
    if (msg.workloadId === 'mandelbrot') {
      bytes = await renderTileYielding(msg.params as MandelbrotParams, msg.taskId, msg.leaseId)
    } else if (msg.workloadId === 'montecarlo') {
      bytes = await countInsideYielding(msg.params as MonteCarloParams, msg.taskId, msg.leaseId)
    } else if (msg.workloadId === 'batch-image') {
      const params = hydrateBatchImageParams(msg.params as BatchImageParams)
      bytes = await renderImageTileYielding(params, msg.taskId, msg.leaseId)
    } else {
      throw new Error(`unsupported workload: ${msg.workloadId}`)
    }
    checkCancelled(msg.taskId, msg.leaseId)
    const computeMs = performance.now() - start
    post(
      {
        type: 'done',
        id: msg.id,
        taskId: msg.taskId,
        leaseId: msg.leaseId,
        data: bytes.buffer as ArrayBuffer,
        computeMs,
        bytes: bytes.byteLength,
      },
      [bytes.buffer],
    )
  } catch (err) {
    if (err instanceof TaskCancelled) {
      post({ type: 'cancelled', id: msg.id, taskId: msg.taskId, leaseId: msg.leaseId })
      return
    }
    post({
      type: 'error',
      id: msg.id,
      taskId: msg.taskId,
      leaseId: msg.leaseId,
      message: err instanceof Error ? err.message : String(err),
    })
  }
}

/** Row-wise tile rendering yields so cancellation can interrupt long tiles. */
async function renderTileYielding(
  p: MandelbrotParams,
  taskId: string,
  leaseId: string,
): Promise<Uint8Array> {
  const spanY = 3 / p.zoom
  const spanX = spanY * (p.width / p.height)
  const out = new Uint8Array(p.tileW * p.tileH * 4)
  let o = 0
  for (let y = 0; y < p.tileH; y++) {
    checkCancelled(taskId, leaseId)
    const py = p.tileY + y
    for (let x = 0; x < p.tileW; x++) {
      const px = p.tileX + x
      const cr = p.centerX + (px / p.width - 0.5) * spanX
      const ci = p.centerY + (0.5 - py / p.height) * spanY
      let zr = 0
      let zi = 0
      let i = 0
      for (; i < p.maxIter; i++) {
        const zr2 = zr * zr
        const zi2 = zi * zi
        if (zr2 + zi2 > 4) break
        zi = 2 * zr * zi + ci
        zr = zr2 - zi2 + cr
      }
      if (i >= p.maxIter) {
        out[o++] = 0
        out[o++] = 0
        out[o++] = 0
        out[o++] = 255
        continue
      }
      const mod2 = zr * zr + zi * zi
      let smooth = i + 1 - Math.log(Math.log(Math.sqrt(mod2)) / Math.LN2) / Math.LN2
      if (!Number.isFinite(smooth) || smooth < 0) smooth = i
      let t = Math.log2(smooth + 1) / Math.log2(p.maxIter + 1)
      t = Math.max(0, Math.min(1, t))
      const stops = PALETTES[p.palette] ?? PALETTES.viridis!
      const scaled = t * (stops.length - 1)
      const idx = Math.min(Math.floor(scaled), stops.length - 2)
      const frac = scaled - idx
      const a = stops[idx]!
      const b = stops[idx + 1]!
      out[o++] = Math.round(a[0] + (b[0] - a[0]) * frac)
      out[o++] = Math.round(a[1] + (b[1] - a[1]) * frac)
      out[o++] = Math.round(a[2] + (b[2] - a[2]) * frac)
      out[o++] = 255
    }
    if (y % 16 === 15) {
      post({ type: 'progress', taskId, leaseId, progress: (y + 1) / p.tileH })
      await nextTick()
    }
  }
  return out
}

/** Applies the bundled filter row by row so cancellation and progress work. */
async function renderImageTileYielding(
  p: BatchImageParams,
  taskId: string,
  leaseId: string,
): Promise<Uint8Array> {
  const out = new Uint8Array(p.tileW * p.tileH * 4)
  let o = 0
  for (let y = 0; y < p.tileH; y++) {
    checkCancelled(taskId, leaseId)
    for (let x = 0; x < p.tileW; x++) {
      const c = imageOutputPixel(p, x, y)
      out[o++] = c[0]
      out[o++] = c[1]
      out[o++] = c[2]
      out[o++] = 255
    }
    if (y % 16 === 15) {
      post({ type: 'progress', taskId, leaseId, progress: (y + 1) / p.tileH })
      await nextTick()
    }
  }
  return out
}

/**
 * Monte Carlo was previously a single synchronous loop that ignored cancel
 * messages. The seeded sequence is identical to countInside(); only the yield
 * cadence differs.
 */
async function countInsideYielding(
  p: MonteCarloParams,
  taskId: string,
  leaseId: string,
): Promise<Uint8Array> {
  const next = mulberry32(p.seed)
  const out = new Uint8Array(4)
  let inside = 0
  const chunk = 4096
  for (let i = 0; i < p.count; i++) {
    if (i % chunk === 0) {
      checkCancelled(taskId, leaseId)
      post({ type: 'progress', taskId, leaseId, progress: i / p.count })
      await nextTick()
    }
    const x = next()
    const y = next()
    if (x * x + y * y <= 1) inside++
  }
  new DataView(out.buffer).setUint32(0, inside, true)
  post({ type: 'progress', taskId, leaseId, progress: 1 })
  return out
}

const PALETTES: Record<string, [number, number, number][]> = {
  viridis: [[68, 1, 84], [59, 82, 139], [33, 145, 140], [94, 201, 98], [253, 231, 37]],
  magma: [[0, 0, 4], [81, 18, 124], [183, 55, 121], [251, 136, 97], [252, 253, 191]],
  ember: [[0, 0, 0], [128, 32, 0], [255, 128, 0], [255, 240, 160]],
  ice: [[4, 12, 32], [16, 76, 138], [64, 160, 208], [190, 232, 248]],
}

