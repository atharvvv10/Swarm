import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { SwarmSocket, newID, socketURL, type SocketStatus } from '../protocol/client'
import { clearOperatorToken, loadOperatorToken, operatorHeaders, saveOperatorToken } from '../lib/auth'
import type {
  ClusterEvent,
  CreatedSession,
  Envelope,
  JobInfo,
  RuntimeConfig,
  Snapshot,
  UploadedImage,
} from '../protocol/types'

const STORAGE_KEY = 'swarm.host.session.v1'

export interface HostCredentials extends CreatedSession {}

function loadCredentials(): HostCredentials | null {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    return raw ? (JSON.parse(raw) as HostCredentials) : null
  } catch {
    return null
  }
}

export interface SubmitPayload {
  workloadId: string
  config: Record<string, unknown>
  scheduler: string
  mode: 'distributed' | 'single'
  verification: string
  label?: string
}

export function useSwarm() {
  const [credentials, setCredentialsState] = useState<HostCredentials | null>(loadCredentials)
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null)
  const [status, setStatus] = useState<SocketStatus>('closed')
  const [liveEvents, setLiveEvents] = useState<ClusterEvent[]>([])
  const [error, setError] = useState<string | null>(null)
  const [config, setConfig] = useState<RuntimeConfig | null>(null)
  const [configError, setConfigError] = useState(false)
  const [operatorToken, setOperatorTokenState] = useState(loadOperatorToken)
  const socketRef = useRef<SwarmSocket | null>(null)
  const authRequired = config?.authRequired ?? false
  const events = useMemo(() => {
    const bySequence = new Map<number, ClusterEvent>()
    for (const event of snapshot?.events ?? []) bySequence.set(event.seq, event)
    for (const event of liveEvents) bySequence.set(event.seq, event)
    return [...bySequence.values()].sort((a, b) => a.seq - b.seq).slice(-300)
  }, [snapshot?.events, liveEvents])

  const setCredentials = useCallback((value: HostCredentials | null) => {
    setCredentialsState(value)
    if (value) localStorage.setItem(STORAGE_KEY, JSON.stringify(value))
    else localStorage.removeItem(STORAGE_KEY)
  }, [])

  useEffect(() => {
    let cancelled = false
    void fetch('/api/config')
      .then((res) => (res.ok ? res.json() : Promise.reject(new Error(`config failed: ${res.status}`))))
      .then((value: RuntimeConfig) => { if (!cancelled) setConfig(value) })
      .catch(() => { if (!cancelled) setConfigError(true) })
    return () => { cancelled = true }
  }, [])

  const authHeaders = useCallback((base: Record<string, string> = {}) => ({
    ...base,
    ...operatorHeaders(authRequired ? operatorToken : undefined),
  }), [authRequired, operatorToken])

  const signIn = useCallback(async (token: string) => {
    const res = await fetch('/api/auth/check', { headers: operatorHeaders(token) })
    if (!res.ok) {
      const body = (await res.json()) as { error?: string }
      throw new Error(body.error ?? `operator authentication failed: ${res.status}`)
    }
    setOperatorTokenState(token)
    saveOperatorToken(token)
    setError(null)
  }, [])

  useEffect(() => {
    if (!credentials || (authRequired && !operatorToken)) {
      socketRef.current?.close()
      socketRef.current = null
      setSnapshot(null)
      setStatus('closed')
      return
    }
    const socket = new SwarmSocket({
      url: socketURL(),
      onStatus: setStatus,
      onMessage: (env: Envelope) => {
        if (env.type === 'SESSION_STATE' && env.payload) {
          const next = env.payload as Snapshot
          if (next?.serverAt) setSnapshot(next)
        }
        if (env.type === 'CLUSTER_EVENT' && env.payload) {
          const outer = env.payload as { event?: ClusterEvent }
          const event = outer.event
          if (event && event.seq > 0 && event.timestamp > 0) {
            setLiveEvents((previous) => [...previous.filter((e) => e.seq !== event.seq), event].slice(-300))
          }
        }
      },
    })
    socketRef.current = socket
    socket.connect()
    socket.send({
      type: 'HELLO',
      id: newID(),
      payload: {
        role: 'host',
        sessionId: credentials.id,
        token: credentials.hostToken,
        client: 'swarm-web/0.1',
      },
    })
    // The hub bounds idle read time; a small keepalive avoids needless
    // reconnects for a host that is merely watching the dashboard.
    const ping = window.setInterval(() => {
      socket.send({ type: 'PING', id: newID(), payload: {} })
    }, 10_000)
    return () => {
      clearInterval(ping)
      socket.close()
      if (socketRef.current === socket) socketRef.current = null
    }
  }, [credentials, authRequired, operatorToken])

  const refresh = useCallback(async () => {
    if (!credentials || !config) return
    try {
      const res = await fetch(`/api/sessions/${encodeURIComponent(credentials.code)}/state`, {
        headers: authHeaders({ 'X-Swarm-Host-Token': credentials.hostToken }),
      })
      if (!res.ok) throw new Error(`state request failed: ${res.status}`)
      const next = (await res.json()) as Snapshot
      setSnapshot(next)
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    }
  }, [credentials, config, authHeaders])

  useEffect(() => {
    if (!credentials || !config) return
    void refresh()
    const timer = window.setInterval(() => void refresh(), 1000)
    return () => clearInterval(timer)
  }, [credentials, refresh])

  const createSession = useCallback(async (label: string) => {
    const res = await fetch('/api/sessions', {
      method: 'POST',
      headers: authHeaders({ 'Content-Type': 'application/json' }),
      body: JSON.stringify({ label }),
    })
    if (!res.ok) {
      const body = (await res.json()) as { error?: string }
      throw new Error(body.error ?? `session creation failed: ${res.status}`)
    }
    const created = (await res.json()) as CreatedSession
    setCredentials(created)
    setLiveEvents([])
    return created
  }, [setCredentials, authHeaders])

  const submitJob = useCallback(async (payload: SubmitPayload, signal?: AbortSignal): Promise<JobInfo> => {
    if (!credentials) throw new Error('no active session')
    const res = await fetch(`/api/sessions/${encodeURIComponent(credentials.code)}/jobs`, {
      method: 'POST',
      headers: authHeaders({
        'Content-Type': 'application/json',
        'X-Swarm-Host-Token': credentials.hostToken,
      }),
      body: JSON.stringify(payload),
      signal,
    })
    const body = (await res.json()) as JobInfo & { error?: string }
    if (!res.ok) throw new Error(body.error ?? `job submission failed: ${res.status}`)
    void refresh()
    return body
  }, [credentials, authHeaders, refresh])

  const uploadImage = useCallback(async (file: File): Promise<UploadedImage> => {
    if (!credentials) throw new Error('no active session')
    const res = await fetch(`/api/sessions/${encodeURIComponent(credentials.code)}/image`, {
      method: 'POST',
      headers: authHeaders({
        'Content-Type': file.type || 'application/octet-stream',
        'X-Swarm-Host-Token': credentials.hostToken,
      }),
      body: file,
    })
    const body = (await res.json()) as UploadedImage & { error?: string }
    if (!res.ok) throw new Error(body.error ?? `image upload failed: ${res.status}`)
    return body
  }, [credentials, authHeaders])

  const cancelJob = useCallback(async (jobId: string) => {
    if (!credentials) throw new Error('no active session')
    const res = await fetch(`/api/jobs/${encodeURIComponent(jobId)}/cancel`, {
      method: 'POST',
      headers: authHeaders({ 'X-Swarm-Host-Token': credentials.hostToken }),
    })
    if (!res.ok) {
      const body = (await res.json()) as { error?: string }
      throw new Error(body.error ?? 'cancel failed')
    }
    void refresh()
  }, [credentials, authHeaders, refresh])

  const leaveSession = useCallback(() => {
    setCredentials(null)
    setLiveEvents([])
    setError(null)
  }, [setCredentials])

  const signOut = useCallback(() => {
    clearOperatorToken()
    setOperatorTokenState('')
    setCredentials(null)
    setLiveEvents([])
    setError(null)
  }, [setCredentials])

  return {
    credentials, snapshot, status, events, error,
    config, configError, authRequired, authReady: config !== null, operatorToken,
    signIn, signOut, createSession, submitJob, cancelJob, uploadImage, leaveSession, refresh,
    reportError: setError,
    clearError: () => setError(null),
  }
}
