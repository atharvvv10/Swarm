import { useState } from 'react'
import { Cpu, Network, Radio } from 'lucide-react'
import { Topology } from '../components/Topology'
import { Badge, EmptyState, KeyValue, Panel } from '../components/ui'
import { count, ms, since } from '../lib/format'
import type { ClusterEvent, Snapshot, WorkerInfo } from '../protocol/types'

function statusTone(status: WorkerInfo['status']) {
  if (status === 'READY') return 'green' as const
  if (status === 'PAUSED') return 'amber' as const
  if (status === 'DISCONNECTED') return 'red' as const
  return 'blue' as const
}

export function Cluster({ snapshot, events }: { snapshot: Snapshot | null; events: ClusterEvent[] }) {
  const [selected, setSelected] = useState<string | undefined>()
  const workers = snapshot?.workers ?? []
  const worker = workers.find((w) => w.id === selected)

  return (
    <div className="page-stack">
      <Panel
        title="Cluster topology"
        subtitle="Connections, capacity and data movement reflect live coordinator state."
        actions={<Badge tone={workers.some((w) => w.status === 'READY') ? 'green' : 'neutral'} dot>{workers.length} nodes</Badge>}
      >
        <Topology workers={workers} events={events} selected={selected} onSelect={setSelected} />
      </Panel>

      <div className="two-column">
        <Panel title="Node inspector" subtitle={worker ? `Worker ${worker.id.slice(0, 12)}` : 'Select a node in the topology.'}>
          {!worker ? (
            <EmptyState title="No node selected" detail="Click a device in the topology to inspect its capabilities and live measurements." icon={<Radio size={20} />} />
          ) : (
            <div className="inspector">
              <div className="inspector-head">
                <strong>{worker.label}</strong>
                <Badge tone={statusTone(worker.status)} dot>{worker.status.toLowerCase()}</Badge>
              </div>
              <KeyValue label="worker id" value={worker.id.slice(0, 16)} />
              <KeyValue label="resource profile" value={worker.capabilities.resourceProfile} />
              <KeyValue label="logical concurrency (reported)" value={worker.capabilities.logicalConcurrency} />
              <KeyValue label="configured Web Workers" value={worker.capabilities.maxWorkers} />
              <KeyValue label="kernels" value={worker.capabilities.kernels.join(', ') || '—'} />
              <KeyValue label="WebAssembly available" value={worker.capabilities.wasm ? 'yes' : 'no'} />
              <KeyValue label="calibration" value={ms(worker.calibrationMs)} />
              <KeyValue label="measured ops/s" value={count(Math.round(worker.measuredOpsPerSecond))} />
              <KeyValue label="throughput EWMA" value={count(Math.round(worker.throughputEwma))} />
              <KeyValue label="round-trip latency" value={ms(worker.rttMs)} />
              <KeyValue label="active / free slots" value={`${worker.slotsUsed} / ${worker.freeSlots}`} />
              <KeyValue label="completed tasks" value={worker.completedTasks} />
              <KeyValue label="work units" value={count(worker.workUnits)} />
              <KeyValue label="last heartbeat" value={since(worker.lastHeartbeat)} />
              <KeyValue label="reconnections" value={worker.reconnectCount} />
            </div>
          )}
        </Panel>

        <Panel title="Worker registry" subtitle="Advertised estimates are labelled separately from measured throughput.">
          {workers.length === 0 ? (
            <EmptyState title="No participants" detail="Share the invitation URL from Overview to add devices." icon={<Network size={20} />} />
          ) : (
            <div className="table-scroll">
              <table className="data-table">
                <thead>
                  <tr><th>Device</th><th>Status</th><th>Slots</th><th>Measured</th><th>RTT</th><th>Tasks</th></tr>
                </thead>
                <tbody>
                  {workers.map((w) => (
                    <tr key={w.id} className={selected === w.id ? 'row-selected' : ''} onClick={() => setSelected(w.id)}>
                      <td><span className="device-name">{w.label}</span><span className="device-id mono">{w.id.slice(0, 8)}</span></td>
                      <td><Badge tone={statusTone(w.status)} dot>{w.status.toLowerCase()}</Badge></td>
                      <td className="mono">{w.slotsUsed}/{w.capabilities.maxWorkers}</td>
                      <td className="mono">{count(Math.round(w.throughputEwma))}</td>
                      <td className="mono">{ms(w.rttMs)}</td>
                      <td className="mono">{w.completedTasks}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {workers.length > 0 && (
            <div className="table-note"><Cpu size={13} /> navigator.hardwareConcurrency is an estimate; scheduling uses the measured EWMA.</div>
          )}
        </Panel>
      </div>
    </div>
  )
}
