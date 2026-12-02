import { PROTOCOL_VERSION, type Envelope } from './types'

export type SocketStatus = 'connecting' | 'open' | 'closed' | 'reconnecting'

interface Options {
  url: string
  onMessage: (env: Envelope) => void
  onStatus?: (status: SocketStatus, attempt: number) => void
  maxBackoffMs?: number
}

/**
 * A small WebSocket client with bounded queued sends and bounded exponential
 * backoff. It never reconnects after an explicit close().
 */
export class SwarmSocket {
  private ws: WebSocket | null = null
  private queue: Envelope[] = []
  private attempt = 0
  private stopped = false
  private retryTimer: number | null = null
  private readonly maxBackoff: number

  constructor(private readonly opts: Options) {
    this.maxBackoff = opts.maxBackoffMs ?? 8000
  }

  get status(): SocketStatus {
    if (this.stopped) return 'closed'
    if (!this.ws) return 'reconnecting'
    return this.ws.readyState === WebSocket.OPEN ? 'open' : 'connecting'
  }

  connect() {
    this.stopped = false
    this.open()
  }

  private open() {
    if (this.stopped) return
    this.opts.onStatus?.(this.attempt === 0 ? 'connecting' : 'reconnecting', this.attempt)
    let ws: WebSocket
    try {
      ws = new WebSocket(this.opts.url, 'swarm.v1')
    } catch {
      this.scheduleReconnect()
      return
    }
    this.ws = ws
    ws.onopen = () => {
      this.attempt = 0
      this.opts.onStatus?.('open', 0)
      const pending = this.queue.splice(0)
      for (const env of pending) this.send(env)
    }
    ws.onmessage = (event: MessageEvent<string>) => {
      if (typeof event.data !== 'string') return
      try {
        const parsed = JSON.parse(event.data) as Envelope
        if (parsed.v !== PROTOCOL_VERSION) return
        this.opts.onMessage(parsed)
      } catch {
        // Malformed frames are ignored; the server also validates its input.
      }
    }
    ws.onerror = () => ws.close()
    ws.onclose = () => {
      if (this.ws === ws) this.ws = null
      if (!this.stopped) this.scheduleReconnect()
    }
  }

  private scheduleReconnect() {
    if (this.stopped || this.retryTimer !== null) return
    this.attempt += 1
    const delay = Math.min(500 * 2 ** Math.min(this.attempt - 1, 4), this.maxBackoff)
    this.opts.onStatus?.('reconnecting', this.attempt)
    this.retryTimer = window.setTimeout(() => {
      this.retryTimer = null
      this.open()
    }, delay)
  }

  send(env: Omit<Envelope, 'v'>) {
    const full: Envelope = { v: PROTOCOL_VERSION, ...env }
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(full))
      return
    }
    if (this.queue.length < 64) this.queue.push(full)
  }

  close() {
    this.stopped = true
    if (this.retryTimer !== null) {
      clearTimeout(this.retryTimer)
      this.retryTimer = null
    }
    this.ws?.close(1000, 'client closed')
    this.ws = null
    this.queue = []
    this.opts.onStatus?.('closed', this.attempt)
  }
}

export function socketURL(): string {
  const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${protocol}//${window.location.host}/ws`
}

export function newID(): string {
  if (globalThis.crypto?.randomUUID) return globalThis.crypto.randomUUID()
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
}
