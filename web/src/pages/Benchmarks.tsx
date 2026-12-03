import { useMemo } from 'react'
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { Activity, GitCompareArrows, Timer } from 'lucide-react'
import { Badge, Button, EmptyState, KeyValue, Panel, Stat } from '../components/ui'
import { count, ms } from '../lib/format'
import type { JobInfo, JobMetrics } from '../protocol/types'
import type { useGuidedBenchmark } from '../hooks/useGuidedBenchmark'

type GuidedProps = {
  guided: ReturnType<typeof useGuidedBenchmark>
  busy: boolean
  hasSession: boolean
  onOpenOverview: () => void
}

function GuidedBenchmark({ guided, busy, hasSession, onOpenOverview }: GuidedProps) {
  const { phase, result, error, ready, hasActiveJob, start } = guided
  const disabled = !!phase || busy || ready < 2 || hasActiveJob
  const status = phase === 'single' ? '1 of 2 · Rendering on one device'
    : phase === 'distributed' ? '2 of 2 · Rendering across devices'
      : !hasSession ? 'Create a session and invite devices to begin.'
        : hasActiveJob ? 'Wait for the active job to finish.'
          : ready < 2 ? 'Join with at least two ready devices.' : `${ready} devices ready`

  const baselineWorker = result && Object.keys(result.single.workerTasks)[0]
  const sharedWorkers = result ? Object.keys(result.distributed.workerTasks).length : 0
  const recoveries = result ? result.single.recoveries + result.distributed.recoveries : 0
  const mismatches = result ? result.single.mismatches + result.distributed.mismatches : 0
  const comparable = result && baselineWorker && sharedWorkers > 1 &&
    (result.distributed.workerTasks[baselineWorker] ?? 0) > 0 &&
    result.single.wallClockMs > 0 && result.distributed.wallClockMs > 0 &&
    recoveries === 0 && result.reconnects === 0 && mismatches === 0
  const difference = result ? result.single.wallClockMs - result.distributed.wallClockMs : 0

  return (
    <Panel title="Guided benchmark" subtitle="Run the same fractal on one device and then across devices. Both jobs use sampled verification." className="guided-benchmark">
      <div className="guided-controls">
        {hasSession
          ? <Button variant="primary" disabled={disabled} onClick={() => void start()}><Timer size={17} /> Run comparison</Button>
          : <Button variant="primary" onClick={onOpenOverview}>Go to Overview</Button>}
        <span role="status">{status}</span>
      </div>
      {error && <p className="form-error" role="alert">{error}</p>}
      {result && (
        <section className="guided-result" aria-label="Guided comparison results">
          <div className="two-column">
            {([['One device', result.single], ['Shared across devices', result.distributed]] as const).map(([title, metric]) => (
              <div className="guided-result-card" key={title}>
                <Stat label={title} value={ms(metric.wallClockMs)} />
                {Object.entries(metric.workerTasks).map(([id, tasks]) => (
                  <KeyValue key={id} label={result.labels[id] || `Device ${id.slice(0, 6)}`} value={`${tasks} tiles`} />
                ))}
              </div>
            ))}
          </div>
          <p className="guided-outcome" role="status">
            {comparable
              ? `${difference === 0 ? 'Both runs took the same time.' : difference > 0
                ? `Sharing saved ${ms(difference)} in this run.`
                : `Sharing took ${ms(-difference)} longer in this run.`} One-device time ÷ shared time: ${(result.single.wallClockMs / result.distributed.wallClockMs).toFixed(2)}×`
              : recoveries || result.reconnects || mismatches
                ? 'The runs had reconnects, recovery, or verification mismatches. Use the recorded times as observations.'
                : 'The shared run needs the baseline device and at least one other contributor for a comparison.'}
          </p>
          <p className="micro-note">{result.reconnects} reconnects · {recoveries} recovered tasks · {mismatches} sampled mismatches</p>
        </section>
      )}
    </Panel>
  )
}

export function Benchmarks({ jobs, metrics, ...guidedProps }: { jobs: JobInfo[]; metrics: JobMetrics[] } & GuidedProps) {
  const rows = useMemo(() => {
    const byId = new Map(jobs.map((job) => [job.id, job]))
    return metrics.flatMap((metric) => {
      const job = byId.get(metric.jobId)
      if (!job || metric.wallClockMs <= 0 || !['COMPLETED', 'CANCELLED', 'FAILED'].includes(job.state)) return []
      return [{
        id: metric.jobId,
        workload: metric.workloadId,
        version: job.version,
        scheduler: metric.scheduler,
        mode: metric.mode,
        verification: metric.verificationMode,
        wallClockMs: metric.wallClockMs,
        computeMs: metric.computeMsTotal,
        retries: metric.retries,
        recoveries: metric.recoveries,
        mismatches: metric.mismatches,
        workerTasks: metric.workerTasks,
        workers: Object.keys(metric.workerWork).length,
        configHash: job.configHash,
        state: job.state,
      }]
    })
  }, [jobs, metrics])

  const completed = useMemo(() => rows.filter((row) => row.state === 'COMPLETED'), [rows])

  const comparison = useMemo(() => {
    for (const single of completed) {
      if (single.mode !== 'single' || single.configHash == null || single.recoveries || single.mismatches) continue
      const baselineWorker = Object.keys(single.workerTasks)[0]
      if (!baselineWorker) continue
      const distributed = completed.find((row) =>
        row.mode === 'distributed' &&
        !row.recoveries && !row.mismatches && row.workers >= 2 &&
        (row.workerTasks[baselineWorker] ?? 0) > 0 &&
        row.workload === single.workload &&
        row.version === single.version &&
        row.configHash === single.configHash &&
        row.scheduler === single.scheduler &&
        row.verification === single.verification,
      )
      if (!distributed) continue
      const speedup = single.wallClockMs / distributed.wallClockMs
      return { single, distributed, speedup, efficiency: speedup / Math.max(distributed.workers, 1) }
    }
    return null
  }, [completed])

  return (
    <div className="page-stack">
      <GuidedBenchmark {...guidedProps} />
      <div className="stat-grid">
        <Stat label="Measured jobs" value={rows.length} detail="wall-clock recorded" icon={<Timer size={15} />} />
        <Stat label="Schedulers used" value={new Set(rows.map((r) => r.scheduler)).size} detail="from actual jobs" />
        <Stat label="Verification total" value={ms(metrics.reduce((s, m) => s + m.verificationMs, 0))} detail="measured overhead" tone="blue" />
        <Stat label="Bytes transferred" value={count(metrics.reduce((s, m) => s + m.bytesTotal, 0))} detail="accepted results only" />
      </div>

      <Panel title="Single vs distributed" subtitle="Compares completed runs with matching workload, settings, scheduler, and verification.">
        {!comparison ? (
          <EmptyState
            title="No comparable pair measured"
            detail="Run the same setup once on one device and once across devices to see a comparison."
            icon={<GitCompareArrows size={22} />}
          />
        ) : (
          <div className="comparison-grid">
            <div>
              <KeyValue label="single-device wall clock" value={ms(comparison.single.wallClockMs)} />
              <KeyValue label="distributed wall clock" value={ms(comparison.distributed.wallClockMs)} />
              <KeyValue label="speedup" value={`${comparison.speedup.toFixed(2)}×`} />
              <KeyValue label="workers observed" value={comparison.distributed.workers} />
              <KeyValue label="efficiency (homogeneous only)" value={comparison.efficiency.toFixed(2)} />
              <p className="micro-note">For mixed devices, see individual contributions under Jobs.</p>
            </div>
            <div className="comparison-chart">
              <ResponsiveContainer width="100%" height={220}>
                <BarChart data={[comparison.single, comparison.distributed]}>
                  <CartesianGrid stroke="var(--border-soft)" vertical={false} />
                  <XAxis dataKey="mode" stroke="var(--text-dim)" tick={{ fontSize: 11 }} />
                  <YAxis stroke="var(--text-dim)" tick={{ fontSize: 11 }} unit="ms" />
                  <Tooltip contentStyle={{ background: 'var(--panel)', border: '1px solid var(--border)', borderRadius: 8 }} />
                  <Bar dataKey="wallClockMs" fill="var(--accent)" radius={[4, 4, 0, 0]} />
                </BarChart>
              </ResponsiveContainer>
            </div>
          </div>
        )}
      </Panel>

      <Panel title="Measured runs" subtitle="Coordinator timings for finished jobs.">
        {rows.length === 0 ? (
          <EmptyState title="No benchmark runs" detail="Run a workload to populate this table." icon={<Activity size={22} />} />
        ) : (
          <div className="table-scroll">
            <table className="data-table">
              <thead><tr><th>Job</th><th>Workload</th><th>Scheduler</th><th>Mode</th><th>Workers</th><th>Wall clock</th><th>Compute</th><th>Retries</th><th>Status</th></tr></thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={r.id}>
                    <td className="mono">{r.id.slice(0, 8)}</td>
                    <td>{r.workload}</td>
                    <td className="mono">{r.scheduler}</td>
                    <td className="mono">{r.mode}</td>
                    <td className="mono">{r.workers}</td>
                    <td className="mono">{ms(r.wallClockMs)}</td>
                    <td className="mono">{ms(r.computeMs)}</td>
                    <td className="mono">{r.retries}</td>
                    <td><Badge tone={r.state === 'COMPLETED' ? 'green' : 'neutral'}>{r.state.toLowerCase()}</Badge></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>

      <Panel title="Scheduler comparison" subtitle="Aggregated from completed runs.">
        <div className="table-scroll">
          <table className="data-table">
            <thead><tr><th>Scheduler</th><th>Runs</th><th>Median wall clock</th><th>Best</th><th>Worst</th></tr></thead>
            <tbody>
              {[...new Set(completed.map((r) => r.scheduler))].map((name) => {
                const values = completed.filter((r) => r.scheduler === name).map((r) => r.wallClockMs).sort((a, b) => a - b)
                const lower = values[Math.floor((values.length - 1) / 2)]!
                const upper = values[Math.floor(values.length / 2)]!
                const median = (lower + upper) / 2
                return (
                  <tr key={name}>
                    <td className="mono">{name}</td>
                    <td className="mono">{values.length}</td>
                    <td className="mono">{ms(median)}</td>
                    <td className="mono">{ms(values[0])}</td>
                    <td className="mono">{ms(values.at(-1))}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      </Panel>
    </div>
  )
}
