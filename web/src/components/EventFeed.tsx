import { shortID } from '../lib/format'
import type { ClusterEvent } from '../protocol/types'
import { EmptyState } from './ui'
import { ListTree } from 'lucide-react'

const TONE: Record<string, string> = {
  'session.created': 'neutral',
  'worker.joined': 'green',
  'worker.reconnected': 'blue',
  'worker.ready': 'green',
  'worker.disconnected': 'red',
  'worker.paused': 'amber',
  'worker.resumed': 'blue',
  'job.submitted': 'blue',
  'job.running': 'green',
  'job.waiting_for_workers': 'amber',
  'job.completed': 'green',
  'job.cancelled': 'red',
  'task.assigned': 'blue',
  'task.completed': 'green',
  'task.lease_expired': 'amber',
  'task.reassigned': 'amber',
  'result.rejected': 'red',
}

export function EventFeed({ events, limit = 12 }: { events: ClusterEvent[]; limit?: number }) {
  const visible = events.slice(-limit).reverse()

  if (events.length === 0) {
    return <EmptyState title="No events recorded" detail="Coordinator events stream here in real time." icon={<ListTree size={22} />} />
  }

  return (
    <div className="event-feed">
      {visible.map((event) => (
        <div className="event-row" key={event.seq}>
          <span className={`event-dot event-${TONE[event.type] ?? 'neutral'}`} />
          <div className="event-main">
            <div className="event-line">
              <span className="event-type mono">{event.type}</span>
              <span className="event-time mono">{new Date(event.timestamp).toLocaleTimeString()}</span>
            </div>
            <div className="event-message">{event.message}</div>
            {(event.workerId || event.taskId) && (
              <div className="event-meta mono">
                {event.workerId && `worker ${shortID(event.workerId)}`}
                {event.workerId && event.taskId && ' · '}
                {event.taskId && `task ${shortID(event.taskId, 12)}`}
              </div>
            )}
          </div>
        </div>
      ))}
    </div>
  )
}
