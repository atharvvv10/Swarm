import { LogOut, Server, ShieldCheck } from 'lucide-react'
import { Badge, Button, Code, KeyValue, Panel } from '../components/ui'
import type { HostCredentials } from '../state/useSwarm'
import type { RuntimeConfig, Snapshot } from '../protocol/types'

export function Settings({
  credentials, snapshot, config, operatorToken, onSignOut,
}: {
  credentials: HostCredentials | null
  snapshot: Snapshot | null
  config: RuntimeConfig | null
  operatorToken: string
  onSignOut: () => void
}) {
  return (
    <div className="page-stack">
      <Panel title="Coordinator" subtitle="Runtime configuration reported by the Go server.">
        <div className="settings-grid">
          <KeyValue label="version" value={config?.version ?? '—'} />
          <KeyValue label="protocol version" value={config?.protocol ?? '—'} />
          <KeyValue label="bind address" value={config?.bindAddr ?? '—'} />
          <KeyValue label="network mode" value={config?.networkMode ?? '—'} />
          <KeyValue label="transport security" value={config ? (config.tls ? 'HTTPS / WSS' : 'HTTP / WS') : '—'} />
          <KeyValue label="state snapshots" value={config ? (config.statePersistence ? 'enabled' : 'disabled') : '—'} />
          <KeyValue label="operator auth" value={config ? (config.authRequired ? 'required' : 'disabled') : '—'} />
          <KeyValue label="operator token" value={config?.authRequired ? (operatorToken ? 'unlocked for this tab' : 'locked') : 'not configured'} />
          <KeyValue label="LAN invitation base" value={config?.lanURL || 'not configured'} />
          <KeyValue label="heartbeat timeout" value={`${snapshot?.settings.heartbeatTimeoutMs ?? '—'} ms`} />
          <KeyValue label="lease timeout" value={`${snapshot?.settings.leaseTimeoutMs ?? '—'} ms`} />
          <KeyValue label="max attempts" value={snapshot?.settings.maxAttempts ?? '—'} />
          <KeyValue label="verification mode" value={snapshot?.settings.verificationMode ?? '—'} />
        </div>
      </Panel>

      <Panel
        title="Session credentials"
        subtitle="Stored only in this browser's local storage. Never included in logs or exported reports."
        actions={config?.authRequired && operatorToken ? (
          <Button variant="secondary" onClick={onSignOut}><LogOut size={14} /> Sign out</Button>
        ) : undefined}
      >
        {!credentials ? (
          <p className="micro-note">No active session on this device.</p>
        ) : (
          <div className="settings-grid">
            <KeyValue label="room code" value={credentials.code} />
            <KeyValue label="session id" value={credentials.id} />
            <div className="secret-row"><span className="label-small">HOST TOKEN</span><Code>{credentials.hostToken.slice(0, 8)}…</Code></div>
            <div className="secret-row"><span className="label-small">PARTICIPANT TOKEN</span><Code>{credentials.participantToken.slice(0, 8)}…</Code></div>
          </div>
        )}
      </Panel>

      <Panel title="Trust model" subtitle="Designed for consenting participants on trusted development networks.">
        <ul className="trust-list">
          <li><ShieldCheck size={14} /> Participants approve computation and choose a resource profile before joining the pool.</li>
          <li><Server size={14} /> The coordinator binds to localhost unless explicitly started with <Code>-lan</Code>.</li>
          <li><ShieldCheck size={14} /> Optional operator auth requires a bearer token for privileged host REST calls; session tokens still guard individual sessions.</li>
          <li><ShieldCheck size={14} /> Only bundled, allowlisted kernels execute. No remote code, eval or arbitrary uploads.</li>
          <li><Server size={14} /> Use <Code>-tls-cert</Code> and <Code>-tls-key</Code> for HTTPS/WSS; plain HTTP LAN mode remains for trusted networks only.</li>
          <li><ShieldCheck size={14} /> Optional state snapshots include bearer tokens and result bytes; protect the state directory accordingly.</li>
        </ul>
        <Badge tone="amber">Trusted-network scope</Badge>
      </Panel>
    </div>
  )
}
