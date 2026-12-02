import { useMemo, useState } from 'react'
import { CalendarClock, Download } from 'lucide-react'
import { EventFeed } from '../components/EventFeed'
import { Button, EmptyState, Panel } from '../components/ui'
import type { ClusterEvent } from '../protocol/types'

export function Events({ events }: { events: ClusterEvent[] }) {
  const [filter, setFilter] = useState('all')
  const types = useMemo(() => [...new Set(events.map((e) => e.type))].sort(), [events])
  const visible = filter === 'all' ? events : events.filter((e) => e.type === filter)

  function download() {
    const lines = ['seq,timestamp,type,sessionId,jobId,taskId,workerId,message']
    for (const e of visible) {
      lines.push([e.seq, e.timestamp, e.type, e.sessionId ?? '', e.jobId ?? '', e.taskId ?? '', e.workerId ?? '', `"${e.message.replaceAll('"', '""')}"`].join(','))
    }
    const blob = new Blob([lines.join('\n')], { type: 'text/csv' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = 'swarm-events.csv'
    a.click()
    URL.revokeObjectURL(url)
  }

  return (
    <div className="page-stack">
      <Panel
        title="Cluster event log"
        subtitle="Append-only record of coordinator observations. Sequence numbers allow resynchronisation after reconnect."
        actions={<Button variant="secondary" onClick={download}><Download size={14} /> Export CSV</Button>}
      >
        <div className="filter-row">
          <select className="input mono" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Filter events">
            <option value="all">all types ({events.length})</option>
            {types.map((type) => <option key={type} value={type}>{type}</option>)}
          </select>
          <span className="micro-note">{visible.length} shown</span>
        </div>
        {visible.length === 0 ? (
          <EmptyState title="No matching events" detail="Events appear as participants join and jobs execute." icon={<CalendarClock size={22} />} />
        ) : (
          <EventFeed events={visible} limit={300} />
        )}
      </Panel>
    </div>
  )
}
