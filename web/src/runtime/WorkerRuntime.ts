import { SwarmSocket, newID, socketURL } from '../protocol/client'
import {
  KERNELS,
  RESOURCE_LIMITS,
  type BenchmarkResultPayload,
  type CapabilitiesPayload,
  type Envelope,
  type HeartbeatPayload,
  type ResourceProfile,
  type TaskAckPayload,
  type TaskAssignPayload,
  type TaskCancelPayload,
  type TaskResultPayload,
  type WorkerRegisterPayload,
} from '../protocol/types'
import { bytesToBase64, fnv1a64 } from '../workloads/kernels'
import type { ComputeRequest, ComputeResponse } from '../workers/compute.worker'

export type RuntimeStatus =
  | 'idle' | 'connecting' | 'registering' | 'calibrating'
  | 'ready' | 'paused' | 'disconnected' | 'left' | 'error'

export interface RuntimeState {
  status: RuntimeStatus
  sessionId?: string
  workerId?: string
  profile: ResourceProfile
  maxWorkers: number
  logicalConcurrency: number
  calibrationMs: number
  throughput: number
  rttMs: number
  completed: number
  assigned: number
  activeTasks: string[]
  lastError?: string
}

interface Slot {
  worker: Worker
  busy: boolean
  task?: TaskAssignPayload
  awaitingAck: boolean
  /** A cooperative cancel is in flight; the worker is not available yet. */
  cancelling: boolean
  cancelTimer: number | null
}

const INSTANCE_KEY = 'swarm.worker.instance.v1'
const FALLBACK_POLL_MS = 3000
const MAX_RESULT_BYTES = 8 << 20
const MAX_COMPUTE_MS = 10 * 60 * 1000
const CANCEL_ACK_MS = 1500

// sessionStorage is per-tab: two browser tabs using the same invitation URL
// must become two workers, while one tab keeps its identity across reloads.
function instanceID(): string {
  try {
    const existing = sessionStorage.getItem(INSTANCE_KEY)
    if (existing) return existing
    const value = crypto.randomUUID?.() ?? `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
    sessionStorage.setItem(INSTANCE_KEY, value)
    return value
  } catch {
    return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
  }
}

interface Options {
  code: string
  token: string
  label: string
  profile: ResourceProfile
  maxWorkers: number
  onState: (state: RuntimeState) => void
  /** Test seam; production always uses the bundled module Web Worker. */
  workerFactory?: (index: number) => Worker
}

/**
 * The browser-side participant runtime. Computation runs only in dedicated Web
 * Workers, only after explicit consent, and only while the participant is
 * visible and unpaused. Task identity always includes the lease, so retries and
 * cancellations cannot cross wire.
 */
export class WorkerRuntime {
  private socket: SwarmSocket
  private slots: Slot[] = []
  private pending: TaskAssignPayload[] = []
  private timers: number[] = []
  private requestTimer: number | null = null
  private calibrationTimer: number | null = null
  private workerID = ''
  private sessionID = ''
  private status: RuntimeStatus = 'idle'
  private calibrationMs = 0
  private throughput = 0
  private rttMs = 0
  private completed = 0
  private assigned = 0
  private lastError?: string
  private visibilityPaused = false
  private userPaused = false
  private pauseAnnounced = false
  private readonly maxWorkers: number

  constructor(private readonly opts: Options) {
    this.maxWorkers = Math.max(1, Math.min(opts.maxWorkers, RESOURCE_LIMITS[opts.profile], 16))
    this.socket = new SwarmSocket({
      url: socketURL(),
      onMessage: (env) => this.handle(env),
      onStatus: (status) => {
        if (status === 'reconnecting') {
          this.setStatus('disconnected')
          this.abandonAll()
          this.pauseAnnounced = false
        }
        if (status === 'open' && this.status === 'disconnected') this.handshake()
      },
    })
    document.addEventListener('visibilitychange', this.onVisibility)
  }

  start() {
    this.setStatus('connecting')
    this.createPool()
    this.socket.connect()
    this.handshake()
    // Low-frequency safety net only. Normal capacity changes request work
    // immediately; this covers dropped ASSIGN/ACK frames without a hot poll.
    this.timers.push(window.setInterval(() => this.requestWork(), FALLBACK_POLL_MS))
    this.timers.push(window.setInterval(() => this.heartbeat(), 2000))
  }

  stop() {
    this.setStatus('left')
    for (const timer of this.timers) clearInterval(timer)
    this.timers = []
    this.clearTimer('request')
    this.clearTimer('calibration')
    document.removeEventListener('visibilitychange', this.onVisibility)
    this.abandonAll()
    for (const slot of this.slots) {
      if (slot.cancelTimer !== null) clearTimeout(slot.cancelTimer)
      slot.cancelTimer = null
      slot.worker.terminate()
    }
    this.slots = []
    this.socket.close()
  }

  pause() {
    if (this.userPaused) return
    this.userPaused = true
    this.applyPauseState()
  }

  resume() {
    if (!this.userPaused) return
    this.userPaused = false
    this.applyPauseState()
  }

  private onVisibility = () => {
    if (this.visibilityPaused === document.hidden) return
    this.visibilityPaused = document.hidden
    this.applyPauseState()
  }

  private isPaused() {
    return this.userPaused || this.visibilityPaused
  }

  private applyPauseState() {
    const paused = this.isPaused()
    if (paused) {
      // Assignments that never reached a worker are returned immediately.
      // In-flight leases keep running under the coordinator's "finish" policy.
      for (const task of this.pending.splice(0)) {
        this.send('TASK_FAILED', { taskId: task.taskId, leaseId: task.leaseId, reason: 'worker paused before start' })
      }
    }
    if (paused !== this.pauseAnnounced) {
      this.pauseAnnounced = paused
      if (paused) {
        this.setStatus('paused')
        this.send('WORKER_PAUSE', { paused: true, policy: 'finish' })
      } else if (this.workerID) {
        this.setStatus('ready')
        this.send('WORKER_RESUME', {})
        this.requestWork()
      }
    } else if (this.workerID) {
      this.setStatus(paused ? 'paused' : 'ready')
      if (!paused) this.requestWork()
    }
    this.emit()
  }

  private makeWorker(index: number): Worker {
    const worker = this.opts.workerFactory
      ? this.opts.workerFactory(index)
      : new Worker(new URL('../workers/compute.worker.ts', import.meta.url), {
          type: 'module',
          name: `swarm-compute-${index}`,
        })
    worker.onmessage = (event: MessageEvent<ComputeResponse>) => this.onWorkerMessage(event.data)
    worker.onerror = (event) => {
      event.preventDefault?.()
      const slot = this.slots.find((candidate) => candidate.worker === worker)
      this.setError(`web worker error: ${event.message || 'unknown error'}`)
      if (slot) {
        // Replace before finishing so any queued work is dispatched to a live
        // worker rather than the failed one.
        this.replaceWorker(slot)
        this.failSlot(slot, `web worker error: ${event.message || 'unknown error'}`)
      }
    }
    return worker
  }

  private createPool() {
    for (let i = 0; i < this.maxWorkers; i++) {
      this.slots.push({ worker: this.makeWorker(i), busy: false, awaitingAck: false, cancelling: false, cancelTimer: null })
    }
  }

  private replaceWorker(slot: Slot) {
    const index = this.slots.indexOf(slot)
    if (index < 0) return
    if (slot.cancelTimer !== null) {
      clearTimeout(slot.cancelTimer)
      slot.cancelTimer = null
    }
    const old = slot.worker
    slot.worker = this.makeWorker(index)
    try {
      old.terminate()
    } catch {
      // A worker that already died cannot leak a slot.
    }
  }

  private clearTimer(which: 'request' | 'calibration') {
    const timer = which === 'request' ? this.requestTimer : this.calibrationTimer
    if (timer === null) return
    clearTimeout(timer)
    if (which === 'request') this.requestTimer = null
    else this.calibrationTimer = null
  }

  private handshake() {
    this.send('HELLO', {
      role: 'participant',
      code: this.opts.code,
      token: this.opts.token,
      label: this.opts.label,
      client: 'swarm-web/0.1',
    })
  }

  private send(type: string, payload: unknown, id = newID()) {
    this.socket.send({ type, id, session: this.sessionID || undefined, payload })
  }

  private handle(env: Envelope) {
    switch (env.type) {
      case 'JOIN_ACCEPTED': {
        const p = env.payload as { sessionId: string; workerId?: string; role?: string }
        this.sessionID = p.sessionId
        if (p.workerId) {
          this.workerID = p.workerId
          this.setStatus('calibrating')
          this.sendCapabilities()
          this.runCalibration()
        } else if (p.role === 'participant') {
          // HELLO authenticates the socket but does not create a worker. The
          // explicit registration message is what allocates a worker identity.
          this.sendWorkerRegister()
        }
        break
      }
      case 'JOIN_REJECTED': {
        const p = env.payload as { reason: string }
        this.setError(p.reason)
        this.setStatus('error')
        break
      }
      case 'TASK_ASSIGN': {
        this.onTaskAssign(env.payload as TaskAssignPayload)
        break
      }
      case 'TASK_CANCEL': {
        this.onTaskCancel(env.payload as TaskCancelPayload)
        break
      }
      case 'TASK_ACK': {
        this.onTaskAck(env.payload as TaskAckPayload)
        break
      }
      case 'PONG': {
        const p = env.payload as { echo: number }
        const rtt = Date.now() - p.echo
        if (rtt >= 0 && rtt < 60000) this.rttMs = rtt
        this.emit()
        break
      }
      case 'ERROR': {
        const p = env.payload as { code: string; message: string }
        this.setError(`${p.code}: ${p.message}`)
        break
      }
    }
  }

  private capabilities(): CapabilitiesPayload {
    return {
      logicalConcurrency: navigator.hardwareConcurrency || 2,
      kernels: [...KERNELS],
      wasm: typeof WebAssembly === 'object',
      resourceProfile: this.opts.profile,
      maxWorkers: this.maxWorkers,
    }
  }

  private sendWorkerRegister() {
    this.setStatus('registering')
    const payload: WorkerRegisterPayload = {
      label: this.opts.label,
      credential: this.opts.token,
      instanceId: instanceID(),
      capabilities: this.capabilities(),
    }
    this.send('WORKER_REGISTER', payload)
  }

  private sendCapabilities() {
    this.send('CAPABILITIES', this.capabilities())
  }

  private runCalibration() {
    const worker = this.slots[0]?.worker
    if (!worker) {
      this.setError('no worker available for calibration')
      this.finishRegistration()
      return
    }
    const id = newID()
    let settled = false
    const finish = (operations?: number, durationMs?: number) => {
      if (settled) return
      settled = true
      this.clearTimer('calibration')
      worker.removeEventListener('message', listener)
      if (operations && durationMs && durationMs > 0) {
        this.calibrationMs = durationMs
        this.throughput = operations / Math.max(durationMs / 1000, 0.001)
        this.send('BENCHMARK_RESULT', {
          kernel: 'mandelbrot.v1', durationMs, operations, throughput: this.throughput,
        } satisfies BenchmarkResultPayload)
      } else {
        this.setError('calibration timed out')
      }
      this.finishRegistration()
    }
    const listener = (event: MessageEvent<ComputeResponse>) => {
      const msg = event.data
      if (msg.type === 'calibrated' && msg.id === id) finish(msg.operations, msg.durationMs)
      if (msg.type === 'error' && msg.id === id && !msg.taskId) {
        this.setError(`calibration failed: ${msg.message}`)
        finish()
      }
    }
    worker.addEventListener('message', listener)
    this.calibrationTimer = window.setTimeout(() => finish(), 5000)
    worker.postMessage({ type: 'calibrate', id, iterations: 12000 } satisfies ComputeRequest)
  }

  private finishRegistration() {
    if (this.isPaused()) {
      this.pauseAnnounced = false
      this.applyPauseState()
      return
    }
    this.setStatus('ready')
    this.send('WORKER_READY', { ready: true })
    this.requestWork()
  }

  private slotFor(taskId: string, leaseId?: string): Slot | undefined {
    return this.slots.find((slot) => slot.task?.taskId === taskId && (!leaseId || slot.task.leaseId === leaseId))
  }

  private onTaskAssign(task: TaskAssignPayload) {
    if (!task.taskId || !task.jobId || !task.leaseId || !task.workloadId) {
      this.setError('malformed task assignment')
      return
    }
    this.assigned++
    // Backpressure: never queue more assignments than the pool can hold twice.
    if (this.pending.length >= this.maxWorkers * 2) {
      this.send('TASK_FAILED', { taskId: task.taskId, leaseId: task.leaseId, reason: 'local queue full' })
      this.emit()
      return
    }
    this.pending.push(task)
    this.dispatch()
    this.emit()
  }

  private dispatch() {
    while (this.pending.length > 0) {
      const slot = this.slots.find((candidate) => !candidate.busy && !candidate.cancelling)
      if (!slot) return
      const task = this.pending.shift()!
      if (task.expiresAt && Date.now() > task.expiresAt) {
        this.send('TASK_FAILED', { taskId: task.taskId, leaseId: task.leaseId, reason: 'lease expired before dispatch' })
        continue
      }
      slot.busy = true
      slot.task = task
      slot.awaitingAck = false
      this.send('TASK_STARTED', { taskId: task.taskId, jobId: task.jobId, leaseId: task.leaseId })
      slot.worker.postMessage({
        type: 'task',
        id: newID(),
        taskId: task.taskId,
        leaseId: task.leaseId,
        workloadId: task.workloadId,
        params: task.params,
      } satisfies ComputeRequest)
    }
  }

  private onWorkerMessage(msg: ComputeResponse) {
    if (msg.type === 'progress') {
      const slot = this.slotFor(msg.taskId, msg.leaseId)
      if (!slot || slot.awaitingAck || slot.cancelling) return
      this.send('TASK_PROGRESS', {
        taskId: msg.taskId,
        jobId: slot.task!.jobId,
        leaseId: msg.leaseId,
        progress: msg.progress,
      })
      return
    }
    if (msg.type === 'cancelled') {
      const slot = this.slotFor(msg.taskId, msg.leaseId)
      if (slot && !slot.awaitingAck) {
        if (slot.cancelTimer !== null) clearTimeout(slot.cancelTimer)
        slot.cancelTimer = null
        slot.cancelling = false
        this.finishSlot(slot)
      }
      return
    }
    if (msg.type === 'error') {
      if (!msg.taskId || !msg.leaseId) {
        this.setError(msg.message)
        return
      }
      const slot = this.slotFor(msg.taskId, msg.leaseId)
      // A stale error from a cancelled lease must not fail a task the
      // coordinator has already requeued, nor occupy the slot again.
      if (!slot || slot.cancelling) return
      this.failSlot(slot, msg.message)
      return
    }
    if (msg.type !== 'done') return

    const slot = this.slotFor(msg.taskId, msg.leaseId)
    if (!slot || slot.awaitingAck || slot.cancelling) return
    if (
      !Number.isFinite(msg.computeMs) || msg.computeMs < 0 || msg.computeMs > MAX_COMPUTE_MS ||
      !Number.isInteger(msg.bytes) || msg.bytes <= 0 || msg.bytes > MAX_RESULT_BYTES ||
      !(msg.data instanceof ArrayBuffer) || msg.bytes !== msg.data.byteLength
    ) {
      this.failSlot(slot, 'worker produced invalid result metadata')
      return
    }

    let result: TaskResultPayload
    try {
      const bytes = new Uint8Array(msg.data)
      result = {
        taskId: msg.taskId,
        jobId: slot.task!.jobId,
        leaseId: msg.leaseId,
        data: bytesToBase64(bytes),
        checksum: fnv1a64(bytes),
        computeMs: msg.computeMs,
        bytes: msg.bytes,
      }
    } catch (err) {
      this.failSlot(slot, `result encoding failed: ${err instanceof Error ? err.message : String(err)}`)
      return
    }

    // Keep the slot occupied until TASK_ACK arrives. Otherwise a cancel that
    // overlaps an accepted result can reuse the slot before the lease closes.
    slot.awaitingAck = true
    const observed = msg.bytes > 0 ? (msg.bytes / 4 / 200) / Math.max(msg.computeMs / 1000, 0.001) : 0
    if (observed > 0) this.throughput = 0.75 * this.throughput + 0.25 * observed
    this.send('TASK_RESULT', result)
    this.emit()
  }

  private onTaskAck(msg: TaskAckPayload) {
    const slot = this.slotFor(msg.taskId, msg.leaseId)
    if (!slot) return
    if (slot.cancelTimer !== null) clearTimeout(slot.cancelTimer)
    slot.cancelTimer = null
    slot.cancelling = false
    if (msg.accepted) {
      this.completed++
      this.lastError = undefined
    } else {
      // The coordinator has already requeued a rejected result. Reporting a
      // second failure would be stale; only release local capacity.
      this.setError(msg.reason ?? 'result rejected')
    }
    this.finishSlot(slot)
    this.emit()
  }

  private onTaskCancel(msg: TaskCancelPayload) {
    const slot = this.slotFor(msg.taskId, msg.leaseId)
    if (slot) this.cancelSlot(slot)
    const before = this.pending.length
    this.pending = this.pending.filter((task) =>
      !(task.taskId === msg.taskId && (!msg.leaseId || task.leaseId === msg.leaseId)))
    if (this.pending.length !== before) this.requestWork()
    this.dispatch()
    this.emit()
  }

  private failSlot(slot: Slot, reason: string) {
    const task = slot.task
    if (!task) return
    this.send('TASK_FAILED', {
      taskId: task.taskId,
      leaseId: task.leaseId,
      reason: reason.slice(0, 256),
    })
    this.finishSlot(slot)
  }

  private finishSlot(slot: Slot) {
    if (slot.cancelTimer !== null) clearTimeout(slot.cancelTimer)
    slot.cancelTimer = null
    slot.busy = false
    slot.task = undefined
    slot.awaitingAck = false
    slot.cancelling = false
    this.dispatch()
    this.requestWork()
    this.emit()
  }

  /**
   * Cancel through the worker's cooperative checkpoint, but never reuse the
   * slot until either the worker acknowledges cancellation or the worker is
   * terminated and replaced. A task result from the old lease is ignored while
   * cancellation is in flight.
   */
  private cancelSlot(slot: Slot) {
    const task = slot.task
    if (!task) return
    slot.worker.postMessage({
      type: 'cancel',
      taskId: task.taskId,
      leaseId: task.leaseId,
    } satisfies ComputeRequest)
    if (slot.cancelTimer !== null) clearTimeout(slot.cancelTimer)
    slot.cancelTimer = window.setTimeout(() => {
      slot.cancelTimer = null
      if (slot.task !== task) return
      this.replaceWorker(slot)
      this.finishSlot(slot)
    }, CANCEL_ACK_MS)
    // The coordinator has already closed this lease; do not send TASK_FAILED.
    // Keep the task reference for lease-scoped ack/done matching, but release
    // the slot from active work immediately.
    slot.busy = false
    slot.cancelling = true
    this.emit()
  }

  /** Socket loss is handled by the coordinator; abandon local leases quietly. */
  private abandonAll() {
    for (const slot of this.slots) {
      if (slot.task) {
        this.cancelSlot(slot)
      } else if (slot.cancelTimer !== null) {
        clearTimeout(slot.cancelTimer)
        slot.cancelTimer = null
        slot.cancelling = false
      }
    }
    this.pending = []
    this.emit()
  }

  /**
   * Event-driven capacity signal. Coordinator assignment is the authority;
   * this message merely tells it that a slot became free. Coalesced to avoid
   * one worker draining the queue before other ready workers request.
   */
  private requestWork() {
    if (!this.workerID || this.isPaused() || this.status !== 'ready') return
    const free = this.slots.filter((slot) => !slot.busy && !slot.cancelling).length - this.pending.length
    if (free < 1 || this.requestTimer !== null) return
    this.requestTimer = window.setTimeout(() => {
      this.requestTimer = null
      if (!this.workerID || this.isPaused() || this.status !== 'ready') return
      const capacity = this.slots.filter((slot) => !slot.busy && !slot.cancelling).length - this.pending.length
      if (capacity < 1) return
      this.send('REQUEST_TASK', {
        workerId: this.workerID,
        capacity: 1,
        completed: this.completed,
      })
    }, Math.floor(Math.random() * 40))
  }

  private heartbeat() {
    if (!this.workerID) return
    const payload: HeartbeatPayload = {
      timestamp: Date.now(),
      rttMs: this.rttMs,
      inFlight: this.slots.filter((slot) => slot.busy).length,
      completed: this.completed,
      queueDepth: this.pending.length,
    }
    this.send('HEARTBEAT', payload)
  }

  private setStatus(status: RuntimeStatus) {
    this.status = status
    this.emit()
  }

  private setError(message: string) {
    this.lastError = message
    this.emit()
  }

  private emit() {
    this.opts.onState({
      status: this.status,
      sessionId: this.sessionID || undefined,
      workerId: this.workerID || undefined,
      profile: this.opts.profile,
      maxWorkers: this.maxWorkers,
      logicalConcurrency: navigator.hardwareConcurrency || 2,
      calibrationMs: this.calibrationMs,
      throughput: this.throughput,
      rttMs: this.rttMs,
      completed: this.completed,
      assigned: this.assigned,
      activeTasks: this.slots.filter((slot) => slot.busy).map((slot) => slot.task?.taskId ?? ''),
      lastError: this.lastError,
    })
  }
}
