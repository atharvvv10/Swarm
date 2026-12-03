import { lazy, Suspense, useEffect, useState } from 'react'
import { AlertTriangle, X } from 'lucide-react'
import { Shell, NAV, type PageID } from './components/Shell'
import { Button, Panel } from './components/ui'
import { Join } from './pages/Join'
import { OperatorLogin } from './pages/OperatorLogin'
import { Overview } from './pages/Overview'
import { Cluster } from './pages/Cluster'
import { Workloads } from './pages/Workloads'
import { Jobs } from './pages/Jobs'
import { Events } from './pages/Events'
import { Settings } from './pages/Settings'
import { useSwarm } from './state/useSwarm'
import { useGuidedBenchmark } from './hooks/useGuidedBenchmark'
import type { WorkloadID } from './lib/workloadCatalog'

// Recharts is only needed on the Benchmarks page. Loading it on demand keeps
// the initial dashboard bundle well below Vite's advisory chunk threshold.
const Benchmarks = lazy(() => import('./pages/Benchmarks').then((m) => ({ default: m.Benchmarks })))

function pageFromHash(): PageID {
  const raw = window.location.hash.replace('#/', '').replace('#', '')
  const found = NAV.find((item) => item.id === raw)
  return found?.id ?? 'overview'
}

export default function App() {
  if (window.location.pathname.startsWith('/join')) return <Join />
  return <HostApp />
}

function HostApp() {
  const [page, setPage] = useState<PageID>(pageFromHash)
  const [busy, setBusy] = useState(false)
  const [initialWorkload, setInitialWorkload] = useState<WorkloadID>('mandelbrot')
  const swarm = useSwarm()
  const guided = useGuidedBenchmark(swarm.credentials, swarm.snapshot, swarm.operatorToken, swarm.submitJob)

  useEffect(() => {
    const handler = () => setPage(pageFromHash())
    window.addEventListener('hashchange', handler)
    return () => window.removeEventListener('hashchange', handler)
  }, [])

  const navigate = (next: PageID) => {
    window.location.hash = `/${next}`
    setPage(next)
    window.scrollTo({ top: 0, behavior: 'auto' })
  }

  if (!swarm.authReady) {
    return swarm.configError ? (
      <main className="operator-login">
        <Panel title="Swarm is unavailable" subtitle="Check that the coordinator is running and try again.">
          <Button variant="primary" onClick={() => window.location.reload()}>Try again</Button>
        </Panel>
      </main>
    ) : <div className="app-loading" role="status">Connecting to Swarm…</div>
  }

  if (swarm.authRequired && !swarm.operatorToken) {
    return <OperatorLogin onUnlock={swarm.signIn} />
  }

  async function run(fn: () => Promise<void>) {
    setBusy(true)
    swarm.clearError()
    try {
      await fn()
    } catch (error) {
      swarm.reportError(error instanceof Error ? error.message : String(error))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <Shell
        page={page}
        onNavigate={navigate}
        credentials={swarm.credentials}
        snapshot={swarm.snapshot}
        status={swarm.status}
        onLeave={() => { swarm.leaveSession(); navigate('overview') }}
      >
        {page === 'overview' && (
          <Overview
            snapshot={swarm.snapshot}
            credentials={swarm.credentials}
            events={swarm.events}
            busy={busy || guided.phase !== null}
            onCreate={async (label) => run(async () => { await swarm.createSession(label) })}
            onNavigate={navigate}
            onRunDemo={() => run(async () => {
              await swarm.submitJob({
                workloadId: 'mandelbrot', scheduler: 'roundrobin', mode: 'distributed', verification: 'sampled',
                label: 'Recovery demo',
                config: { width: 1536, height: 1024, tileSize: 128, maxIter: 10000, zoom: 1, centerX: -0.6, centerY: 0, palette: 'magma' },
              })
              navigate('jobs')
            })}
            onBrowse={(workload = 'mandelbrot') => { setInitialWorkload(workload); navigate('workloads') }}
            status={swarm.status}
          />
        )}
        {page === 'cluster' && <Cluster snapshot={swarm.snapshot} events={swarm.events} />}
        {page === 'workloads' && (
          <Workloads
            snapshot={swarm.snapshot}
            initialWorkload={initialWorkload}
            hasSession={Boolean(swarm.credentials)}
            onStartSession={() => navigate('overview')}
            busy={busy || guided.phase !== null}
            error={swarm.error}
            onUploadImage={(file) => swarm.uploadImage(file)}
            onSubmit={async (payload) => run(async () => {
              await swarm.submitJob(payload)
              navigate('jobs')
            })}
          />
        )}
        {page === 'jobs' && (
          <Jobs
            snapshot={swarm.snapshot}
            events={swarm.events}
            credentials={swarm.credentials}
            operatorToken={swarm.operatorToken}
            onCancel={async (id) => run(async () => { await swarm.cancelJob(id) })}
          />
        )}
        {page === 'benchmarks' && (
          <Suspense fallback={<div className="panel-loading mono">Loading benchmark charts…</div>}>
            <Benchmarks jobs={swarm.snapshot?.jobs ?? []} metrics={swarm.snapshot?.metrics ?? []}
              guided={guided} busy={busy} hasSession={!!swarm.credentials} onOpenOverview={() => navigate('overview')} />
          </Suspense>
        )}
        {page === 'events' && <Events events={swarm.events} />}
        {page === 'settings' && (
          <Settings
            credentials={swarm.credentials}
            snapshot={swarm.snapshot}
            config={swarm.config}
            operatorToken={swarm.operatorToken}
            onSignOut={swarm.signOut}
          />
        )}
      </Shell>
      {swarm.error && (
        <div className="toast" role="alert">
          <AlertTriangle size={16} />
          <span>{swarm.error}</span>
          <button onClick={swarm.clearError} aria-label="Dismiss"><X size={14} /></button>
        </div>
      )}
    </>
  )
}
