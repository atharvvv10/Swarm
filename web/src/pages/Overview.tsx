import { useEffect, useRef, useState } from 'react'
import {
  ArrowDown, ArrowRight, ArrowUpRight, Check, CirclePlay, Copy,
  Laptop, Link2, Plus, Radio, Workflow, QrCode,
} from 'lucide-react'
import { Badge, Button, Panel, Stat } from '../components/ui'
import { EventFeed } from '../components/EventFeed'
import { WORKLOADS, WORKLOAD_IDS, type WorkloadID } from '../lib/workloadCatalog'
import type { ClusterEvent, Snapshot } from '../protocol/types'
import type { HostCredentials } from '../state/useSwarm'
import type { PageID } from '../components/Shell'
import type { SocketStatus } from '../protocol/client'
import { InviteCode } from '../components/InviteCode'
import fractal from '../assets/mandelbrot-magma.png'

const steps = [
  { title: 'Create a session', description: 'Name your space and get an invite link.', icon: Plus },
  { title: 'Invite a device', description: 'Open the link on a phone or another browser.', icon: Link2 },
  { title: 'Run a job', description: 'Pick a workload and watch devices share the work.', icon: CirclePlay },
]

export function Overview({
  snapshot, credentials, events, onCreate, onNavigate, onBrowse, onRunDemo, status, busy,
}: {
  snapshot: Snapshot | null
  credentials: HostCredentials | null
  events: ClusterEvent[]
  onCreate: (label: string) => Promise<void>
  onNavigate: (page: PageID) => void
  onBrowse: (workload?: WorkloadID) => void
  onRunDemo: () => void
  status: SocketStatus
  busy: boolean
}) {
  const [label, setLabel] = useState('My cluster')
  const [copyStatus, setCopyStatus] = useState<'idle' | 'copied' | 'selected'>('idle')
  const [showQR, setShowQR] = useState(false)
  const inviteRef = useRef<HTMLInputElement>(null)
  const inviteURL = credentials?.inviteURL
  const inviteHost = inviteURL ? new URL(inviteURL, window.location.origin).hostname : ''
  const localInvite = inviteHost === 'localhost' || inviteHost === '127.0.0.1' || inviteHost === '[::1]'

  useEffect(() => {
    if (copyStatus === 'idle') return
    const timer = window.setTimeout(() => setCopyStatus('idle'), 3500)
    return () => window.clearTimeout(timer)
  }, [copyStatus, inviteURL])

  async function copyInvite() {
    if (!inviteURL) return
    try {
      if (!navigator.clipboard) throw new Error('Clipboard unavailable')
      await navigator.clipboard.writeText(inviteURL)
      setCopyStatus('copied')
      return
    } catch {
      inviteRef.current?.select()
      try {
        setCopyStatus(document.execCommand('copy') ? 'copied' : 'selected')
      } catch {
        setCopyStatus('selected')
      }
    }
  }

  const connected = snapshot?.workers.filter((worker) => worker.status !== 'DISCONNECTED') ?? []
  const ready = connected.filter((worker) => worker.status === 'READY')
  const active = snapshot?.jobs.filter((job) => job.state === 'RUNNING' || job.state === 'WAITING_FOR_WORKERS') ?? []
  const completed = snapshot?.jobs.filter((job) => job.state === 'COMPLETED').length ?? 0
  const online = status === 'open'

  return (
    <div className="page-stack overview-page">
      <div className="page-heading">
        <h1>Overview</h1>
        <p>Set up your cluster and see what your devices are working on.</p>
      </div>

      {!credentials ? (
        <>
          <section className="overview-hero">
            <div className="hero-content">
              <h2>Put your devices<br className="hero-break" /> to work together.</h2>
              <p>Turn phones and laptops into a shared compute cluster. Invite a device with a link and run your first job in the browser.</p>
              <form className="hero-form" onSubmit={(event) => { event.preventDefault(); void onCreate(label.trim()) }}>
                <label className="field">
                  <span className="field-label">Session label</span>
                  <input className="input" value={label} maxLength={64} onChange={(event) => setLabel(event.target.value)} />
                </label>
                <Button variant="primary" type="submit" disabled={busy || !label.trim()}>
                  <Plus size={17} /> {busy ? 'Creating…' : 'Create session'}
                </Button>
              </form>
            </div>
            <figure className="hero-art">
              <img src={fractal} alt="" width="832" height="512" />
              <figcaption><span /> Mandelbrot fractal <span className="hero-art-detail">Sample output</span></figcaption>
            </figure>
          </section>

          <section className="overview-section" aria-labelledby="getting-started">
            <div className="section-heading"><h2 id="getting-started">Get started</h2></div>
            <div className="overview-card-grid">
              {steps.map(({ title, description, icon: Icon }) => (
                <div className="overview-step" key={title}>
                  <span className="overview-icon"><Icon size={20} /></span>
                  <div><h3>{title}</h3><p>{description}</p></div>
                </div>
              ))}
            </div>
          </section>
        </>
      ) : (
        <>
          <section className="session-intro">
            <div className="session-main">
              <div className="session-heading">
                <span className="overview-icon"><Radio size={20} /></span>
                <div><h2>{credentials.label || 'Compute session'}</h2><div className="room-code mono">{credentials.code}</div></div>
                <Badge tone={online ? 'green' : 'amber'} dot>{online ? 'Connected' : 'Connecting'}</Badge>
              </div>
              <label className="field session-link-label" htmlFor="invitation-url">Invite link</label>
              <div className="invite-row">
                <input id="invitation-url" className="input" readOnly value={credentials.inviteURL} aria-label="Invitation URL" ref={inviteRef} onFocus={(event) => event.target.select()} />
                <Button variant="primary" onClick={() => void copyInvite()}>
                  {copyStatus === 'copied' ? <Check size={16} /> : <Copy size={16} />}
                  {copyStatus === 'copied' ? 'Copied' : 'Copy invite'}
                </Button>
              </div>
              <p className="micro-note" role="status">
                {copyStatus === 'selected'
                  ? 'Link selected. Copy it using your browser.'
                  : localInvite
                    ? 'Open this link in a second browser window. Start Swarm in LAN mode to invite a phone.'
                    : 'Open this link on another device on the same Wi-Fi, or in a second browser window.'}
              </p>
              <div className="invite-actions">
                <a className="text-action" href={credentials.inviteURL} target="_blank" rel="noopener noreferrer">Open invite <ArrowUpRight size={16} /></a>
                {!localInvite && <button className="text-action" type="button" aria-expanded={showQR} onClick={() => setShowQR((open) => !open)}>
                  <QrCode size={16} /> {showQR ? 'Hide phone QR code' : 'Show phone QR code'}
                </button>}
              </div>
              {!localInvite && showQR && <InviteCode key={credentials.inviteURL} url={credentials.inviteURL} />}
            </div>
            <div className="session-next">
              <span className="overview-icon">{ready.length ? <CirclePlay size={22} /> : <Laptop size={22} />}</span>
              <h3>{ready.length ? 'Ready to run a job' : 'Waiting for a device'}</h3>
              <p>{ready.length >= 2 ? 'Run the fractal, then close one worker page while tiles are running to see its work get picked up.'
                : ready.length ? 'You can run the fractal now. Add a second device to try recovery.'
                : 'Join from another browser or device to run the demo.'}</p>
              <div className="demo-actions">
                <Button variant="primary" onClick={onRunDemo} disabled={busy || !ready.length || active.length > 0}>Run demo <ArrowRight size={16} /></Button>
                <Button onClick={() => onBrowse()}>Choose workload</Button>
              </div>
            </div>
          </section>

          <div className="overview-card-grid" aria-label="Session summary">
            <Stat label="Connected devices" value={connected.length} detail={`${ready.length} ready to work`} icon={<Laptop size={18} />} />
            <Stat label="Active jobs" value={active.length} detail={active.length ? 'Running or waiting for a device' : 'No jobs in progress'} icon={<Workflow size={18} />} />
            <Stat label="Completed jobs" value={completed} detail="In this session" icon={<Check size={18} />} />
          </div>
        </>
      )}

      <section className="overview-section" aria-labelledby="workload-library">
        <div className="section-heading"><h2 id="workload-library">Workload library</h2></div>
        <div className="overview-card-grid">
          {WORKLOAD_IDS.map((id) => {
            const { title, description, icon: Icon } = WORKLOADS[id]
            return (
              <button className={`overview-library-card workload-${id}`} key={id} onClick={() => onBrowse(id)}>
                <span className="overview-icon"><Icon size={20} /></span>
                <span className="library-copy"><strong>{title}</strong><span>{description}</span></span>
                <ArrowUpRight className="library-arrow" size={17} />
              </button>
            )
          })}
        </div>
      </section>

      {credentials && (
        <Panel title="Latest activity" actions={<Button variant="ghost" onClick={() => onNavigate('events')}>View event log <ArrowDown size={15} /></Button>}>
          <EventFeed events={events} limit={6} />
        </Panel>
      )}
    </div>
  )
}
