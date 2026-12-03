import { useEffect, useRef, useState } from 'react'
import { operatorHeaders } from '../lib/auth'
import type { JobInfo, JobMetrics, Snapshot } from '../protocol/types'
import type { HostCredentials, SubmitPayload } from '../state/useSwarm'

const workload: Omit<SubmitPayload, 'mode' | 'label'> = {
  workloadId: 'mandelbrot',
  scheduler: 'roundrobin',
  verification: 'sampled',
  config: { width: 768, height: 512, tileSize: 64, maxIter: 1800, zoom: 1, centerX: -0.6, centerY: 0, palette: 'magma' },
}

function readyWorkers(snapshot: Snapshot | null) {
  return snapshot?.workers.filter((worker) =>
    worker.status === 'READY' && worker.capabilities.kernels.includes('mandelbrot.v1'),
  ) ?? []
}

type Phase = 'single' | 'distributed'
type Result = {
  single: JobMetrics
  distributed: JobMetrics
  reconnects: number
  labels: Record<string, string>
}

export function useGuidedBenchmark(
  session: HostCredentials | null,
  snapshot: Snapshot | null,
  operatorToken: string,
  submit: (payload: SubmitPayload, signal?: AbortSignal) => Promise<JobInfo>,
) {
  const [phase, setPhase] = useState<Phase | null>(null)
  const [result, setResult] = useState<Result | null>(null)
  const [error, setError] = useState<string | null>(null)
  const active = useRef<AbortController | null>(null)
  const sessionID = session?.id

  useEffect(() => {
    setPhase(null)
    setResult(null)
    setError(null)
    return () => {
      active.current?.abort()
      active.current = null
    }
  }, [sessionID])

  const current = snapshot?.session.id === sessionID ? snapshot : null
  const ready = readyWorkers(current).length
  const hasActiveJob = !!current?.jobs.some(job =>
    job.state === 'SUBMITTED' || job.state === 'RUNNING' || job.state === 'WAITING_FOR_WORKERS',
  )

  async function start() {
    if (!session || ready < 2 || hasActiveJob || active.current) return
    const controller = new AbortController()
    active.current = controller
    let timedOut = false
    const timeout = window.setTimeout(() => {
      timedOut = true
      controller.abort()
    }, 90_000)
    setPhase('single')
    setResult(null)
    setError(null)

    const headers = { ...operatorHeaders(operatorToken), 'X-Swarm-Host-Token': session.hostToken }
    const stateURL = `/api/sessions/${encodeURIComponent(session.code)}/state`
    async function read<T>(url: string): Promise<T> {
      const response = await fetch(url, { headers, signal: controller.signal })
      if (!response.ok) throw new Error(`Couldn't load benchmark data (HTTP ${response.status}).`)
      return response.json() as Promise<T>
    }

    async function run(mode: Phase, label: string) {
      if (controller.signal.aborted) throw new Error('Benchmark stopped.')
      const job = await submit({ ...workload, mode, label }, controller.signal)
      const reportURL = `/api/jobs/${encodeURIComponent(job.id)}/report`
      while (!controller.signal.aborted) {
        const { job: currentJob, metrics } = await read<{ job: JobInfo; metrics: JobMetrics }>(reportURL)
        if (currentJob.state === 'COMPLETED') return metrics
        if (currentJob.state === 'FAILED' || currentJob.state === 'CANCELLED') {
          throw new Error(`The ${mode === 'single' ? 'one-device' : 'shared'} job was ${currentJob.state.toLowerCase()}.`)
        }
        await new Promise(resolve => window.setTimeout(resolve, 500))
      }
      throw new Error('Benchmark stopped.')
    }

    try {
      const before = await read<Snapshot>(stateURL)
      if (readyWorkers(before).length < 2) throw new Error('Wait for at least two devices to be ready.')
      const single = await run('single', 'Guided benchmark · one device')
      const between = await read<Snapshot>(stateURL)
      if (readyWorkers(between).length < 2) throw new Error('A device stopped participating. Rejoin it before running another comparison.')
      if (controller.signal.aborted) return
      setPhase('distributed')
      const distributed = await run('distributed', 'Guided benchmark · shared')
      const after = await read<Snapshot>(stateURL)
      const baseline = new Map(before.workers.map(worker => [worker.id, worker.reconnectCount]))
      const participants = new Set([
        ...readyWorkers(before).map(worker => worker.id),
        ...readyWorkers(between).map(worker => worker.id),
        ...Object.keys(single.workerTasks),
        ...Object.keys(distributed.workerTasks),
      ])
      const reconnects = after.workers.reduce((sum, worker) => participants.has(worker.id)
        ? sum + Math.max(0, worker.reconnectCount - (baseline.get(worker.id) ?? 0))
        : sum, 0)
      if (active.current === controller) {
        setResult({ single, distributed, reconnects, labels: Object.fromEntries(after.workers.map(worker => [worker.id, worker.label])) })
      }
    } catch (caught) {
      if (active.current === controller) {
        setError(timedOut ? 'The comparison timed out. Check Jobs for the current render.' : caught instanceof Error ? caught.message : String(caught))
      }
    } finally {
      window.clearTimeout(timeout)
      if (active.current === controller) {
        active.current = null
        setPhase(null)
      }
    }
  }

  return { phase, result, error, ready, hasActiveJob, start }
}
