import { useMemo, useState } from 'react'
import { Ban, Download, Layers3, RefreshCw, RotateCcw } from 'lucide-react'
import { operatorHeaders } from '../lib/auth'

async function downloadReport(jobID: string, format: 'csv' | 'json', hostToken?: string, operatorToken?: string) {
  if (!hostToken) return
  const res = await fetch(`/api/jobs/${encodeURIComponent(jobID)}/report${format === 'csv' ? '?format=csv' : ''}`, {
    headers: {
      'X-Swarm-Host-Token': hostToken,
      ...operatorHeaders(operatorToken),
    },
  })
  if (!res.ok) throw new Error(`report request failed: ${res.status}`)
  const blob = await res.blob()
  const href = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = href
  a.download = `swarm-${jobID.slice(0, 8)}-report.${format}`
  a.click()
  URL.revokeObjectURL(href)
}
import { FractalCanvas } from '../components/FractalCanvas'
import { Badge, Button, EmptyState, KeyValue, Panel, Progress } from '../components/ui'
import { useJobResults } from '../hooks/useJobResults'
import { bytes, count, ms, since } from '../lib/format'
import { WORKLOADS, type WorkloadID } from '../lib/workloadCatalog'
import { tileBounds, tileRecoveries } from '../lib/tileProgress'
import type { ClusterEvent, JobInfo, JobMetrics, Snapshot, TaskView } from '../protocol/types'
import type { HostCredentials } from '../state/useSwarm'

function stateTone(state: JobInfo['state']) {
  if (state === 'COMPLETED') return 'green' as const
  if (state === 'RUNNING') return 'blue' as const
  if (state === 'WAITING_FOR_WORKERS') return 'amber' as const
  if (state === 'CANCELLED' || state === 'FAILED') return 'red' as const
  return 'neutral' as const
}

function jobName(id: string) {
  return WORKLOADS[id as WorkloadID]?.title ?? id
}

function jobStatus(state: JobInfo['state']) {
  if (state === 'WAITING_FOR_WORKERS') return 'Waiting for devices'
  return state.charAt(0) + state.slice(1).toLowerCase()
}

export function Jobs({
  snapshot, events, credentials, operatorToken, onCancel,
}: {
  snapshot: Snapshot | null
  events: ClusterEvent[]
  credentials: HostCredentials | null
  operatorToken: string
  onCancel: (id: string) => Promise<void>
}) {
  const jobs = snapshot?.jobs ?? []
  const [selectedID, setSelectedID] = useState<string | undefined>()
  const [overlay, setOverlay] = useState(false)
  const job = jobs.find((j) => j.id === selectedID) ?? jobs[jobs.length - 1]
  const tasks = (snapshot?.tasks ?? []).filter((t) => t.jobId === job?.id)
  const metric = snapshot?.metrics.find((m) => m.jobId === job?.id)
  const running = job?.state === 'RUNNING' || job?.state === 'WAITING_FOR_WORKERS' || job?.state === 'SUBMITTED'
  const { results, reload, error: resultError } = useJobResults(job?.id, running, credentials?.hostToken, operatorToken)

  const counts = useMemo(() => {
    const out: Record<string, number> = {}
    for (const t of tasks) out[t.state] = (out[t.state] ?? 0) + 1
    return out
  }, [tasks])

  if (jobs.length === 0) {
    return <EmptyState title="No jobs yet" detail="Submit a workload from the Workloads page to begin distributed execution." icon={<Layers3 size={24} />} />
  }

  const completed = counts.COMPLETED ?? 0
  const progress = job ? completed / Math.max(job.totalTasks, 1) : 0
  const tileSize = Number(job?.config?.tileSize)
  const isRaster = job?.workloadId === 'mandelbrot' || job?.workloadId === 'batch-image'
  const summary = job?.summary as { estimate?: number; samplesProcessed?: number; absoluteError?: number } | undefined
  const workerLabels = Object.fromEntries((snapshot?.workers ?? []).map((worker) => [worker.id, worker.label]))
  const recoveries = job && isRaster ? tileRecoveries(job.id, tasks, events).slice(0, 4) : []

  return (
    <div className="page-stack">
      <Panel title="Job history">
        <div className="job-list">
          {[...jobs].reverse().map((j) => (
            <button key={j.id} className={`job-row ${job?.id === j.id ? 'job-row-active' : ''}`} onClick={() => setSelectedID(j.id)}>
              <Badge tone={stateTone(j.state)} dot>{jobStatus(j.state)}</Badge>
              <span className="job-row-workload">{j.label || jobName(j.workloadId)}</span>
              <span className="job-row-scheduler mono">{j.scheduler}</span>
              <span className="job-row-time mono">{since(j.createdAt)}</span>
            </button>
          ))}
        </div>
      </Panel>

      {job && (
        <>
          <Panel
            title={job.label || jobName(job.workloadId)}
            subtitle={`Job ${job.id.slice(0, 12)} · ${job.mode === 'single' ? 'One device' : 'Shared across devices'}`}
            actions={<Badge tone={stateTone(job.state)}>{jobStatus(job.state)}</Badge>}
          >
            <div className="job-progress-row">
              <Progress value={progress} tone={job.state === 'CANCELLED' ? 'blue' : 'green'} />
              <strong className="mono">{(progress * 100).toFixed(1)}%</strong>
            </div>
            <div className="stat-grid compact">
              <KeyValue label="completed" value={`${completed} / ${job.totalTasks}`} />
              <KeyValue label="running" value={counts.RUNNING ?? 0} />
              <KeyValue label="queued" value={counts.QUEUED ?? 0} />
              <KeyValue label="reassigned" value={tasks.reduce((s, t) => s + t.reassignCount, 0)} />
              <KeyValue label="failed attempts" value={tasks.reduce((s, t) => s + Math.max(0, t.attempt - 1), 0)} />
              <KeyValue label="elapsed" value={job.completedAt ? ms(new Date(job.completedAt).getTime() - new Date(job.startedAt ?? job.createdAt).getTime()) : ms(Date.now() - new Date(job.createdAt).getTime())} />
            </div>
            <div className="job-actions">
              <Button variant="secondary" onClick={() => void reload()}><RefreshCw size={14} /> Refresh results</Button>
              {isRaster && <Button variant="secondary" onClick={() => setOverlay((v) => !v)}>{overlay ? 'Hide device colors' : 'Color tiles by device'}</Button>}
              {credentials && (job.state === 'RUNNING' || job.state === 'WAITING_FOR_WORKERS') && (
                <Button variant="danger" onClick={() => void onCancel(job.id)}><Ban size={14} /> Cancel job</Button>
              )}
              <Button variant="secondary" onClick={() => void downloadReport(job.id, 'csv', credentials?.hostToken, operatorToken)}><Download size={14} /> Export CSV</Button>
              <Button variant="secondary" onClick={() => void downloadReport(job.id, 'json', credentials?.hostToken, operatorToken)}><Download size={14} /> Export JSON</Button>
            </div>
            {resultError && <p className="form-error" role="alert">{resultError}</p>}
          </Panel>

          <div className="two-column">
            <Panel
              title={isRaster ? 'Live tile view' : 'Result'}
            >
              {isRaster ? (
                <>
                  <FractalCanvas key={job.id} job={job} tasks={tasks} results={results} overlay={overlay} workerLabels={workerLabels} />
                  {recoveries.length > 0 && (
                    <section className="recovery-feed" aria-label="Tile recovery">
                      <h3><RotateCcw size={16} /> Tile recovery</h3>
                      <ul>
                        {recoveries.map(({ task, previousWorker }) => {
                          const tile = tileBounds(job, task)
                          const name = tile && tileSize
                            ? `Tile ${tile.tileX / tileSize + 1}, ${tile.tileY / tileSize + 1}`
                            : `Tile ${task.id.slice(-4)}`
                          const from = previousWorker && workerLabels[previousWorker]
                          const to = task.workerId && workerLabels[task.workerId]
                          const outcome = task.state === 'COMPLETED' ? 'Finished'
                            : task.state === 'FAILED' ? 'Failed'
                            : task.state === 'CANCELLED' ? 'Cancelled'
                            : task.workerId ? 'Picked up' : 'Back in the queue'
                          return <li key={task.id}>
                            <strong>{name}</strong>{from ? ` left ${from}. ` : '. '}
                            <span>{outcome}{to && task.state !== 'FAILED' && task.state !== 'CANCELLED' ? ` by ${to}` : ''}.</span>
                          </li>
                        })}
                      </ul>
                    </section>
                  )}
                </>
              ) : summary ? (
                <div className="result-summary">
                  <div className="big-result mono">{summary.estimate?.toFixed(8)}</div>
                  <span className="label-small">ESTIMATE OF π</span>
                  <KeyValue label="samples processed" value={count(summary.samplesProcessed)} />
                  <KeyValue label="absolute error" value={summary.absoluteError?.toExponential(4)} />
                  <KeyValue label="accepted tiles" value={Object.keys(results).length} />
                </div>
              ) : (
                <EmptyState title="Waiting for results" detail="The estimate appears once every task has an accepted result." />
              )}
            </Panel>

            <Panel title="Measured execution" subtitle="Coordinator-side clocks only; no cross-device timestamp subtraction.">
              {metric ? (
                <>
                  <div className="metric-grid">
                    <KeyValue label="wall clock" value={ms(metric.wallClockMs)} />
                    <KeyValue label="compute total" value={ms(metric.computeMsTotal)} />
                    <KeyValue label="queue total" value={ms(metric.queueMsTotal)} />
                    <KeyValue label="result transfer" value={ms(metric.resultMsTotal)} />
                    <KeyValue label="bytes transferred" value={bytes(metric.bytesTotal)} />
                    <KeyValue label="verification" value={ms(metric.verificationMs)} />
                    <KeyValue label="verified units" value={metric.unitsVerified} />
                    <KeyValue label="mismatches" value={metric.mismatches} />
                    <KeyValue label="retries" value={metric.retries} />
                    <KeyValue label="recoveries" value={metric.recoveries} />
                  </div>
                  <h3 className="subhead">Worker contribution</h3>
                  <div className="contrib-list">
                    {Object.entries(metric.workerWork).map(([id, work]) => (
                      <div className="contrib-row" key={id}>
                      <span className="contrib-device" title={workerLabels[id]}>{workerLabels[id] || id.slice(0, 8)}</span>
                        <div className="contrib-bar"><div style={{ width: `${(work / Math.max(...Object.values(metric.workerWork), 1)) * 100}%` }} /></div>
                        <span className="mono">{count(work)} units</span>
                        <span className="mono">{metric.workerTasks[id] ?? 0} tasks</span>
                      </div>
                    ))}
                  </div>
                </>
              ) : (
                <EmptyState title="No measurements yet" detail="Metrics are recorded as accepted results arrive." />
              )}
            </Panel>
          </div>

          <Panel title="Task timeline" subtitle="Attempts, ownership and reassignments are recorded per task.">
            <TaskTable tasks={tasks} />
          </Panel>
        </>
      )}
    </div>
  )
}

function TaskTable({ tasks }: { tasks: TaskView[] }) {
  if (tasks.length === 0) return <EmptyState title="No tasks" detail="Tasks appear after job submission." />
  return (
    <div className="table-scroll">
      <table className="data-table">
        <thead><tr><th>Task</th><th>Kind</th><th>Size</th><th>State</th><th>Worker</th><th>Attempt</th><th>Reassigned</th><th>Compute</th></tr></thead>
        <tbody>
          {tasks.map((t) => (
            <tr key={t.id}>
              <td className="mono">{t.id.slice(-12)}</td>
              <td>{t.kind}</td>
              <td className="mono">{count(t.size)}</td>
              <td><Badge tone={t.state === 'COMPLETED' ? 'green' : t.state === 'FAILED' ? 'red' : t.state === 'RUNNING' ? 'blue' : 'neutral'}>{t.state}</Badge></td>
              <td className="mono">{t.workerLabel ?? t.workerId?.slice(0, 8) ?? '—'}</td>
              <td className="mono">{t.attempt}</td>
              <td className="mono">{t.reassignCount}</td>
              <td className="mono">{t.computeMs ? ms(t.computeMs) : '—'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export type { JobMetrics }
