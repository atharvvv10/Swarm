import { useEffect, useRef, useState } from 'react'
import { Activity, Check, Laptop, LogOut, Pause, Play, ShieldCheck, Wifi } from 'lucide-react'
import { WorkerRuntime, type RuntimeState } from '../runtime/WorkerRuntime'
import { SwarmBrand } from '../components/Shell'
import { Badge, Button, EmptyState, Field, KeyValue, Panel, Stat } from '../components/ui'
import { ms } from '../lib/format'
import type { ResourceProfile } from '../protocol/types'
import { RESOURCE_LIMITS } from '../protocol/types'

const PROFILES: Record<ResourceProfile, string> = {
  low: 'Light',
  balanced: 'Balanced',
  high: 'High',
  custom: 'Custom',
}

export function Join() {
  const params = new URLSearchParams(window.location.search)
  const code = params.get('code') ?? ''
  const token = params.get('token') ?? ''
  const [consent, setConsent] = useState(false)
  const [profile, setProfile] = useState<ResourceProfile>('balanced')
  const [maxWorkers, setMaxWorkers] = useState(RESOURCE_LIMITS.balanced)
  const [label, setLabel] = useState('Participant')
  const [state, setState] = useState<RuntimeState | null>(null)
  const runtimeRef = useRef<WorkerRuntime | null>(null)

  useEffect(() => () => runtimeRef.current?.stop(), [])

  function approve() {
    if (!consent || !code || !token || runtimeRef.current) return
    const runtime = new WorkerRuntime({
      code, token, label: label.trim() || 'Participant', profile, maxWorkers, onState: setState,
    })
    runtimeRef.current = runtime
    runtime.start()
  }

  function leave() {
    runtimeRef.current?.stop()
    runtimeRef.current = null
    setConsent(false)
    setState(null)
  }

  const ready = state?.status === 'ready'
  const status = state ? statusMessage(state.status) : ''
  const hasInvite = Boolean(code && token)

  return (
    <main className="participant-page">
      <header className="participant-header">
        <SwarmBrand />
        {code && <span className="participant-room mono">{code}</span>}
      </header>

      {state ? (
        <div className="participant-grid">
          <Panel className="participant-main">
            <div className="participant-status" role="status">
              <div className={`status-orb ${ready ? 'orb-ready' : ''}`}>{ready ? <Activity size={28} /> : <Wifi size={28} />}</div>
              <h1>{status}</h1>
              <p>{ready ? 'Keep this page visible to receive work from the host.' : state.status === 'paused' ? 'Resume when you’re ready to take more work.' : 'You can leave the session at any time.'}</p>
            </div>
            <div className="participant-metrics">
              <Stat label="Tasks completed" value={state.completed} />
              <Stat label="Tasks in progress" value={state.activeTasks.length} />
            </div>
            {state.lastError && <p className="form-error" role="alert">{state.lastError}</p>}
            <div className="participant-actions">
              {ready ? (
                <Button onClick={() => runtimeRef.current?.pause()}><Pause size={16} /> Pause</Button>
              ) : (
                <Button variant="primary" onClick={() => runtimeRef.current?.resume()} disabled={state.status !== 'paused'}><Play size={16} /> Resume</Button>
              )}
              <Button variant="danger" onClick={leave}><LogOut size={16} /> Leave session</Button>
            </div>
          </Panel>

          <Panel title="Device details" className="participant-details">
            <KeyValue label="Device name" value={label.trim() || 'Participant'} mono={false} />
            <KeyValue label="Power setting" value={PROFILES[state.profile]} mono={false} />
            <KeyValue label="Browser workers" value={state.maxWorkers} />
            <KeyValue label="Connection delay" value={ms(state.rttMs)} />
            <details className="advanced-details">
              <summary>More device statistics</summary>
              <KeyValue label="Tasks assigned" value={state.assigned} />
              <KeyValue label="Reported CPU threads" value={state.logicalConcurrency} />
              <KeyValue label="Calibration time" value={ms(state.calibrationMs)} />
              <KeyValue label="Calibrated operations per second" value={Math.round(state.throughput).toLocaleString()} />
            </details>
          </Panel>
        </div>
      ) : (
        <div className="join-layout">
          <Panel className="participant-main">
            <div className="join-heading">
              <span className="overview-icon"><Laptop size={24} /></span>
              <h1>Join compute session</h1>
              <p>Help this session run jobs from your browser.</p>
            </div>
            {hasInvite ? (
              <form className="join-form" onSubmit={(event) => { event.preventDefault(); approve() }}>
                <Field label="Device label" hint="The host will see this name in the cluster.">
                  <input className="input" value={label} maxLength={64} onChange={(event) => setLabel(event.target.value)} />
                </Field>
                <details className="advanced-details">
                  <summary>Device power <Badge>{PROFILES[profile]}</Badge></summary>
                  <div className="form-grid">
                    <Field label="Resource profile">
                      <select className="input" value={profile} onChange={(event) => {
                        const next = event.target.value as ResourceProfile
                        setProfile(next)
                        setMaxWorkers(RESOURCE_LIMITS[next])
                      }}>
                        {Object.entries(PROFILES).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
                      </select>
                    </Field>
                    <Field label="Concurrent Web Workers" hint="Limits how many tasks can run at once.">
                      <input className="input" type="number" min={1} max={RESOURCE_LIMITS[profile]} value={maxWorkers}
                        onChange={(event) => setMaxWorkers(Math.max(1, Math.min(RESOURCE_LIMITS[profile], Number(event.target.value))))} />
                    </Field>
                  </div>
                </details>
                <label className="consent-box">
                  <input type="checkbox" checked={consent} onChange={(event) => setConsent(event.target.checked)} />
                  <span>
                    <strong>I agree to let this browser run tasks for this session.</strong>
                    <span>Work starts after you approve. You can pause or leave whenever you want.</span>
                  </span>
                </label>
                <Button variant="primary" type="submit" disabled={!consent}><ShieldCheck size={17} /> Approve and join</Button>
              </form>
            ) : (
              <EmptyState title="Invitation unavailable" detail="Ask the host for a new invitation link and open it here." />
            )}
          </Panel>

          {hasInvite && (
            <aside className="join-guide">
              <span className="overview-icon"><ShieldCheck size={23} /></span>
              <h2>What this device shares</h2>
              <ul className="trust-list">
                <li><Check size={17} /> This tab runs Swarm’s built-in fractal, sampling, and image tasks.</li>
                <li><Check size={17} /> The host sees your device label, task results, and performance.</li>
                <li><Check size={17} /> Swarm doesn’t read your files. Image jobs may send small pieces of the host’s image to this browser.</li>
              </ul>
            </aside>
          )}
        </div>
      )}
    </main>
  )
}

function statusMessage(status: RuntimeState['status']): string {
  switch (status) {
    case 'ready': return 'Contributing to the cluster'
    case 'connecting': return 'Connecting to the host'
    case 'registering': return 'Joining the session'
    case 'calibrating': return 'Checking this device’s speed'
    case 'paused': return 'Contribution paused'
    case 'disconnected': return 'Connection lost. Reconnecting…'
    case 'error': return 'Couldn’t join the session'
    case 'left': return 'You left the session'
    default: return 'Getting your device ready'
  }
}
