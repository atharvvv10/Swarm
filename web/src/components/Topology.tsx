import { Server, Cpu } from 'lucide-react'
import type { ClusterEvent, WorkerInfo } from '../protocol/types'
import { Badge } from './ui'

const W = 720
const H = 380
const CX = W / 2
const CY = H / 2

interface NodePosition { id: string; x: number; y: number; worker: WorkerInfo }

function positions(workers: WorkerInfo[]): NodePosition[] {
  const radiusX = 250
  const radiusY = 132
  return workers.map((worker, i) => {
    const angle = (2 * Math.PI * i) / Math.max(workers.length, 1) - Math.PI / 2
    return {
      id: worker.id,
      x: CX + Math.cos(angle) * radiusX,
      y: CY + Math.sin(angle) * radiusY,
      worker,
    }
  })
}

export function Topology({
  workers, events, selected, onSelect,
}: {
  workers: WorkerInfo[]
  events: ClusterEvent[]
  selected?: string
  onSelect?: (id: string) => void
}) {
  const nodes = positions(workers)
  const now = Date.now()
  const pulses = new Map<string, { seq: number; kind: string }>()
  for (const event of events) {
    if (event.type !== 'task.assigned' && event.type !== 'task.completed') continue
    if (!event.workerId) continue
    if (now - event.timestamp > 2000) continue
    const current = pulses.get(event.workerId)
    if (!current || event.seq > current.seq) {
      pulses.set(event.workerId, { seq: event.seq, kind: event.type })
    }
  }

  return (
    <div className="topology-wrap">
      <svg className="topology" viewBox={`0 0 ${W} ${H}`} role="img" aria-label="Cluster topology">
        <defs>
          <pattern id="grid" width="24" height="24" patternUnits="userSpaceOnUse">
            <path d="M 24 0 L 0 0 0 24" fill="none" stroke="#1b2024" strokeWidth="1" />
          </pattern>
        </defs>
        <rect width={W} height={H} fill="url(#grid)" />
        {nodes.map((node) => {
          const ready = node.worker.status === 'READY'
          const paused = node.worker.status === 'PAUSED'
          return (
            <g key={`link-${node.id}`}>
              <line
                x1={CX} y1={CY} x2={node.x} y2={node.y}
                stroke={ready ? '#2f6b4f' : '#2a3036'}
                strokeWidth={ready ? 1.5 : 1}
                strokeDasharray={ready ? undefined : '4 5'}
              />
              {pulses.has(node.id) && ready && (
                <circle key={pulses.get(node.id)!.seq} r="4" fill={pulses.get(node.id)!.kind === 'task.completed' ? '#4ade80' : '#60a5fa'}>
                  <animateMotion
                    dur="0.8s" fill="freeze" repeatCount="1"
                    path={`M ${CX} ${CY} L ${node.x} ${node.y}`}
                  />
                  <animate attributeName="opacity" from="1" to="0" dur="0.8s" fill="freeze" />
                </circle>
              )}
              <g
                className="topology-node"
                onClick={() => onSelect?.(node.id)}
                role="button"
                tabIndex={0}
                onKeyDown={(e) => { if (e.key === 'Enter') onSelect?.(node.id) }}
                aria-label={`${node.worker.label}, ${node.worker.status}`}
              >
                <circle
                  cx={node.x} cy={node.y} r={selected === node.id ? 30 : 26}
                  fill={ready ? '#15231d' : paused ? '#242118' : '#181b1f'}
                  stroke={selected === node.id ? '#4ade80' : ready ? '#3b7a58' : '#3a4148'}
                  strokeWidth={selected === node.id ? 2 : 1}
                />
                <text x={node.x} y={node.y + 4} textAnchor="middle" className="topology-node-text">
                  {node.worker.label.slice(0, 6).toUpperCase()}
                </text>
                <text x={node.x} y={node.y + 44} textAnchor="middle" className="topology-node-sub">
                  {ready ? `${node.worker.freeSlots} slots` : node.worker.status.toLowerCase()}
                </text>
              </g>
            </g>
          )
        })}
        <g>
          <circle cx={CX} cy={CY} r="52" fill="#111a16" stroke="#4ade80" strokeWidth="1.5" />
          <circle cx={CX} cy={CY} r="62" fill="none" stroke="#24382e" strokeWidth="1" strokeDasharray="3 6" />
          <text x={CX} y={CY - 8} textAnchor="middle" className="topology-coordinator">COORDINATOR</text>
          <text x={CX} y={CY + 12} textAnchor="middle" className="topology-coordinator-sub">Go · authoritative</text>
        </g>
      </svg>
      {workers.length === 0 && (
        <div className="topology-empty">
          <Server size={20} />
          <span>No participants connected</span>
        </div>
      )}
      <div className="topology-legend">
        <Badge tone="green" dot>ready</Badge>
        <Badge tone="amber" dot>paused</Badge>
        <Badge tone="neutral" dot>benchmarking</Badge>
        <span className="legend-hint"><Cpu size={12} /> select a node to inspect</span>
      </div>
    </div>
  )
}
