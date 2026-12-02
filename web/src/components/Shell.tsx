import {
  Activity, BarChart3, Boxes, CalendarClock, Layers3, LayoutDashboard,
  ListTree, LogOut, Network, Settings, Wifi, WifiOff,
} from 'lucide-react'
import type { ReactNode } from 'react'
import type { HostCredentials } from '../state/useSwarm'
import type { Snapshot } from '../protocol/types'
import type { SocketStatus } from '../protocol/client'
import { Badge, Button } from './ui'

export const NAV = [
  { id: 'overview', label: 'Overview', icon: LayoutDashboard },
  { id: 'cluster', label: 'Cluster', icon: Network },
  { id: 'workloads', label: 'Workloads', icon: Boxes },
  { id: 'jobs', label: 'Jobs', icon: ListTree },
  { id: 'benchmarks', label: 'Benchmarks', icon: BarChart3 },
  { id: 'events', label: 'Event Log', icon: CalendarClock },
  { id: 'settings', label: 'Settings', icon: Settings },
] as const

export type PageID = (typeof NAV)[number]['id']

const navigationGroups = [
  { label: 'Workspace', items: NAV.slice(0, 4) },
  { label: 'Manage', items: NAV.slice(4) },
]

export function SwarmBrand() {
  return (
    <div className="brand">
      <div className="brand-mark"><Layers3 size={21} strokeWidth={2.2} aria-hidden="true" /></div>
      <div className="brand-name">Swarm</div>
    </div>
  )
}

export function Shell({
  page, onNavigate, credentials, snapshot, status, onLeave, children,
}: {
  page: PageID
  onNavigate: (page: PageID) => void
  credentials: HostCredentials | null
  snapshot: Snapshot | null
  status: SocketStatus
  onLeave: () => void
  children: ReactNode
}) {
  const online = status === 'open'
  const activeWorkers = snapshot?.workers.filter((worker) => worker.status === 'READY').length ?? 0
  const activeJobs = snapshot?.jobs.filter((job) => job.state === 'RUNNING' || job.state === 'WAITING_FOR_WORKERS').length ?? 0
  const pageLabel = NAV.find((item) => item.id === page)?.label
  const statusLabel = !credentials ? 'Ready to start' : online ? 'Connected' : status === 'closed' ? 'Disconnected' : 'Connecting'

  return (
    <div className="app-shell">
      <a className="skip-link" href="#main-content" onClick={(event) => {
        event.preventDefault()
        document.getElementById('main-content')?.focus()
      }}>Skip to content</a>
      <aside className="sidebar">
        <SwarmBrand />
        <nav className="nav" aria-label="Main navigation">
          {navigationGroups.map(({ label, items }) => (
            <div className="nav-group" key={label}>
              <span className="nav-group-label">{label}</span>
              {items.map(({ id, label: itemLabel, icon: Icon }) => (
                <button
                  key={id}
                  className={`nav-item ${page === id ? 'nav-active' : ''}`}
                  onClick={() => onNavigate(id)}
                  aria-current={page === id ? 'page' : undefined}
                >
                  <Icon size={18} strokeWidth={1.8} aria-hidden="true" />
                  <span>{itemLabel}</span>
                  {id === 'cluster' && activeWorkers > 0 && <span className="nav-count">{activeWorkers}</span>}
                  {id === 'jobs' && activeJobs > 0 && <span className="nav-count">{activeJobs}</span>}
                </button>
              ))}
            </div>
          ))}
        </nav>
        {credentials && (
          <div className="sidebar-foot">
            <Button variant="ghost" onClick={onLeave} title="Forget this session on this device">
              <LogOut size={16} /> Leave session
            </Button>
          </div>
        )}
      </aside>

      <div className="main-column">
        <header className="topbar">
          <div className="topbar-context"><Network size={17} /> {credentials ? credentials.code : 'Host workspace'}</div>
          <div className="topbar-right">
            {credentials && <span className="topbar-metric"><Activity size={15} /> {activeWorkers} ready</span>}
            <Badge tone={!credentials || online ? 'green' : 'amber'}>
              {!credentials || online ? <Wifi size={14} /> : <WifiOff size={14} />} {statusLabel}
            </Badge>
          </div>
        </header>
        <main className="content" id="main-content" tabIndex={-1}>
          {page !== 'overview' && <div className="page-heading subpage-heading"><h1>{pageLabel}</h1></div>}
          {children}
        </main>
      </div>
    </div>
  )
}
