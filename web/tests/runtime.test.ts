import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerRuntime, type RuntimeState } from '../src/runtime/WorkerRuntime'
import type { ComputeRequest, ComputeResponse } from '../src/workers/compute.worker'
import type { Envelope } from '../src/protocol/types'

class FakeWorker {
  static instances: FakeWorker[] = []
  onmessage: ((event: MessageEvent<ComputeResponse>) => void) | null = null
  onerror: ((event: ErrorEvent) => void) | null = null
  posted: ComputeRequest[] = []
  terminated = false
  private listeners = new Set<(event: MessageEvent<ComputeResponse>) => void>()

  constructor(public readonly index: number) {
    FakeWorker.instances.push(this)
  }

  postMessage(msg: ComputeRequest) { this.posted.push(msg) }
  terminate() { this.terminated = true }
  addEventListener(_type: string, cb: (event: MessageEvent<ComputeResponse>) => void) { this.listeners.add(cb) }
  removeEventListener(_type: string, cb: (event: MessageEvent<ComputeResponse>) => void) { this.listeners.delete(cb) }
  emit(msg: ComputeResponse) {
    const event = { data: msg } as MessageEvent<ComputeResponse>
    this.onmessage?.(event)
    for (const cb of this.listeners) cb(event)
  }
}

class FakeSocket {
  static OPEN = 1
  static instances: FakeSocket[] = []
  readyState = 0
  sent: string[] = []
  onopen: (() => void) | null = null
  onmessage: ((event: MessageEvent<string>) => void) | null = null
  onerror: (() => void) | null = null
  onclose: (() => void) | null = null

  constructor(public url: string, public protocol: string) {
    FakeSocket.instances.push(this)
  }

  open() { this.readyState = FakeSocket.OPEN; this.onopen?.() }
  send(data: string) { this.sent.push(data) }
  close() { this.readyState = 3; this.onclose?.() }
  emit(type: string, payload: unknown, id = `${FakeSocket.instances.length}-${Math.random()}`) {
    const env: Envelope = { v: 1, type, id, payload }
    this.onmessage?.({ data: JSON.stringify(env) } as MessageEvent<string>)
  }
}

function envelopes(socket: FakeSocket) {
  return socket.sent.map((raw) => JSON.parse(raw) as Envelope)
}

function sent(socket: FakeSocket, type: string) {
  return envelopes(socket).filter((env) => env.type === type)
}

function assign(socket: FakeSocket, taskId: string, leaseId: string, overrides: Record<string, unknown> = {}) {
  socket.emit('TASK_ASSIGN', {
    taskId, jobId: 'job', leaseId, workloadId: 'mandelbrot', version: '1',
    kind: 'tile', attempt: 0, params: {}, expiresAt: Date.now() + 60_000,
    leaseMs: 60_000, ...overrides,
  })
}

function done(worker: FakeWorker, taskId: string, leaseId: string, bytes: number, computeMs = 10) {
  worker.emit({
    type: 'done', id: `done-${taskId}`, taskId, leaseId,
    data: new ArrayBuffer(bytes), computeMs, bytes,
  })
}

function setup(maxWorkers = 1) {
  const states: RuntimeState[] = []
  const runtime = new WorkerRuntime({
    code: 'CODE', token: 'TOKEN', label: 'Test', profile: 'low', maxWorkers,
    onState: (state) => states.push(state),
    workerFactory: (index) => new FakeWorker(index) as unknown as Worker,
  })
  runtime.start()
  const socket = FakeSocket.instances[0]!
  socket.open()
  socket.emit('JOIN_ACCEPTED', { sessionId: 'sess', role: 'participant', serverTime: 0 })
  socket.emit('JOIN_ACCEPTED', { sessionId: 'sess', workerId: 'worker-1', serverTime: 0 })
  const worker = FakeWorker.instances[0]!
  const calibration = worker.posted.find((msg) => msg.type === 'calibrate')
  if (!calibration || calibration.type !== 'calibrate') throw new Error('calibration was not posted')
  worker.emit({ type: 'calibrated', id: calibration.id, operations: 2000, durationMs: 10 })
  vi.advanceTimersByTime(1)
  return { runtime, socket, worker, states }
}

const last = <T>(values: T[]): T => values[values.length - 1]!

describe('WorkerRuntime', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.stubGlobal('WebSocket', FakeSocket)
    FakeSocket.instances = []
    FakeWorker.instances = []
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('reports compute errors with lease identity and frees the slot', () => {
    const { runtime, socket, worker, states } = setup()
    assign(socket, 't1', 'lease-1')
    worker.emit({ type: 'error', id: 'e1', taskId: 't1', leaseId: 'lease-1', message: 'kernel crashed' })

    const failure = sent(socket, 'TASK_FAILED').at(-1)
    expect(failure?.payload).toEqual({ taskId: 't1', leaseId: 'lease-1', reason: 'kernel crashed' })
    expect(last(states).activeTasks).toEqual([])

    assign(socket, 't2', 'lease-2')
    expect(worker.posted.some((msg) => msg.type === 'task' && msg.taskId === 't2')).toBe(true)
    runtime.stop()
  })

  it('rejects invalid duration and byte metadata, then waits for ACK before reuse', () => {
    const { runtime, socket, worker, states } = setup()

    assign(socket, 'bad-duration', 'lease-a')
    done(worker, 'bad-duration', 'lease-a', 4, Number.NaN)
    expect(sent(socket, 'TASK_FAILED').at(-1)?.payload).toMatchObject({ taskId: 'bad-duration', leaseId: 'lease-a' })

    assign(socket, 'bad-bytes', 'lease-b')
    worker.emit({
      type: 'done', id: 'mismatch', taskId: 'bad-bytes', leaseId: 'lease-b',
      data: new ArrayBuffer(4), computeMs: 4, bytes: 99,
    })
    expect(sent(socket, 'TASK_FAILED').at(-1)?.payload).toMatchObject({ taskId: 'bad-bytes', leaseId: 'lease-b' })

    assign(socket, 'good', 'lease-c')
    done(worker, 'good', 'lease-c', 16)
    expect(sent(socket, 'TASK_RESULT').at(-1)?.payload).toMatchObject({ taskId: 'good', leaseId: 'lease-c' })
    expect(last(states).activeTasks).toEqual(['good'])

    assign(socket, 'queued', 'lease-d')
    expect(last(states).activeTasks).toEqual(['good'])

    socket.emit('TASK_ACK', { taskId: 'good', leaseId: 'lease-c', accepted: true })
    expect(last(states).activeTasks).toEqual(['queued'])
    expect(last(states).completed).toBe(1)
    runtime.stop()
  })

  it('matches cancellation by lease, including retries of the same task ID', () => {
    const { runtime, socket, worker, states } = setup()
    assign(socket, 't1', 'lease-1')
    done(worker, 't1', 'lease-1', 8)

    socket.emit('TASK_CANCEL', { taskId: 't1', leaseId: 'lease-2', reason: 'stale' })
    expect(worker.posted.filter((msg) => msg.type === 'cancel')).toHaveLength(0)
    expect(last(states).activeTasks).toEqual(['t1'])

    socket.emit('TASK_ACK', { taskId: 't1', leaseId: 'lease-1', accepted: true })
    expect(last(states).activeTasks).toEqual([])

    assign(socket, 't1', 'lease-2')
    socket.emit('TASK_CANCEL', { taskId: 't1', leaseId: 'lease-2', reason: 'retry superseded' })
    const cancels = worker.posted.filter((msg) => msg.type === 'cancel')
    expect(cancels.at(-1)).toMatchObject({ taskId: 't1', leaseId: 'lease-2' })
    expect(last(states).activeTasks).toEqual([])
    runtime.stop()
  })

  it('frees a cancelled slot on worker acknowledgement without replacement', () => {
    const { runtime, socket, worker, states } = setup()
    assign(socket, 't1', 'lease-1')
    socket.emit('TASK_CANCEL', { taskId: 't1', leaseId: 'lease-1', reason: 'superseded' })

    worker.emit({
      type: 'cancelled', id: 'c1', taskId: 't1', leaseId: 'lease-1',
    })
    expect(last(states).activeTasks).toEqual([])
    expect(FakeWorker.instances).toHaveLength(1)
    expect(worker.terminated).toBe(false)

    assign(socket, 't2', 'lease-2')
    expect(worker.posted.some((msg) => msg.type === 'task' && msg.taskId === 't2')).toBe(true)
    runtime.stop()
  })

  it('terminates and replaces an unresponsive worker before reusing its slot', () => {
    const { runtime, socket, worker, states } = setup()
    assign(socket, 't1', 'lease-1')
    socket.emit('TASK_CANCEL', { taskId: 't1', leaseId: 'lease-1', reason: 'superseded' })
    expect(last(states).activeTasks).toEqual([])

    // New work must not be handed to the worker still executing the old lease.
    assign(socket, 't2', 'lease-2')
    expect(worker.posted.some((msg) => msg.type === 'task' && msg.taskId === 't2')).toBe(false)

    // A late result from the cancelled lease cannot produce a second TASK_RESULT.
    done(worker, 't1', 'lease-1', 8)
    expect(sent(socket, 'TASK_RESULT')).toHaveLength(0)

    vi.advanceTimersByTime(1500)
    const replacement = FakeWorker.instances[1]!
    expect(worker.terminated).toBe(true)
    expect(replacement.posted.some((msg) => msg.type === 'task' && msg.taskId === 't2')).toBe(true)
    runtime.stop()
  })

  it('returns undispatched work on pause without dropping in-flight leases', () => {
    const { runtime, socket, states } = setup()
    assign(socket, 'running', 'lease-run')
    assign(socket, 'pending', 'lease-pending')

    runtime.pause()
    expect(sent(socket, 'TASK_FAILED').at(-1)?.payload).toMatchObject({ taskId: 'pending', leaseId: 'lease-pending' })
    expect(last(states).status).toBe('paused')
    expect(last(states).activeTasks).toEqual(['running'])

    runtime.resume()
    expect(sent(socket, 'WORKER_RESUME').length).toBeGreaterThan(0)
    expect(last(states).activeTasks).toEqual(['running'])

    socket.emit('TASK_ACK', { taskId: 'running', leaseId: 'lease-run', accepted: true })
    expect(last(states).activeTasks).toEqual([])
    runtime.stop()
  })

  it('abandons local leases on reconnect and re-registers before requesting work', () => {
    const { socket, worker, states } = setup()
    assign(socket, 't1', 'lease-1')
    socket.close()

    expect(worker.posted.filter((msg) => msg.type === 'cancel').at(-1)).toMatchObject({
      taskId: 't1', leaseId: 'lease-1',
    })
    expect(last(states).activeTasks).toEqual([])

    vi.advanceTimersByTime(1000)
    const reconnected = FakeSocket.instances[1]!
    reconnected.open()
    reconnected.emit('JOIN_ACCEPTED', { sessionId: 'sess', workerId: 'worker-1', serverTime: 0 })
    const calibration = worker.posted.filter((msg) => msg.type === 'calibrate').at(-1)
    if (!calibration || calibration.type !== 'calibrate') throw new Error('reconnect calibration missing')
    worker.emit({ type: 'calibrated', id: calibration.id, operations: 2000, durationMs: 10 })
    vi.advanceTimersByTime(1)

    expect(sent(reconnected, 'HELLO').length).toBeGreaterThan(0)
    expect(sent(reconnected, 'CAPABILITIES').length).toBeGreaterThan(0)
    expect(sent(reconnected, 'WORKER_READY').length).toBeGreaterThan(0)
    expect(last(states).activeTasks).toEqual([])
  })

  it('replaces a dead worker and reports its active lease as failed', () => {
    const { runtime, socket, worker } = setup()
    assign(socket, 't1', 'lease-1')

    worker.onerror?.({ message: 'worker crashed', preventDefault() {} } as ErrorEvent)

    expect(sent(socket, 'TASK_FAILED').at(-1)?.payload).toMatchObject({ taskId: 't1', leaseId: 'lease-1' })
    expect(worker.terminated).toBe(true)
    expect(FakeWorker.instances).toHaveLength(2)
    runtime.stop()
  })
})
