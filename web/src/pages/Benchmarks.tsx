import { useMemo } from 'react'
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { Activity, GitCompareArrows, Timer } from 'lucide-react'
import { Badge, EmptyState, KeyValue, Panel, Stat } from '../components/ui'
import { count, ms } from '../lib/format'
import type { JobInfo, JobMetrics } from '../protocol/types'

export function Benchmarks({ jobs, metrics }: { jobs: JobInfo[]; metrics: JobMetrics[] }) {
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
        workers: Object.keys(metric.workerWork).length,
        configHash: job.configHash,
        state: job.state,
      }]
    })
  }, [jobs, metrics])

  const completed = useMemo(() => rows.filter((row) => row.state === 'COMPLETED'), [rows])

  const comparison = useMemo(() => {
    for (const single of completed) {
      if (single.mode !== 'single' || single.configHash == null) continue
      const distributed = completed.find((row) =>
        row.mode === 'distributed' &&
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
              <p className="micro-note">Conventional efficiency is misleading on heterogeneous devices. See worker contribution on the Jobs page and BENCHMARK_METHODOLOGY.md.</p>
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
