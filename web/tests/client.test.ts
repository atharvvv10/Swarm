import { afterEach, describe, expect, it, vi } from 'vitest'
import { SwarmSocket } from '../src/protocol/client'
import type { Envelope } from '../src/protocol/types'

class FakeWebSocket {
  static OPEN = 1
  static instances: FakeWebSocket[] = []
  readyState = 0
  sent: string[] = []
  onopen: (() => void) | null = null
  onmessage: ((event: MessageEvent<string>) => void) | null = null
  onerror: (() => void) | null = null
  onclose: (() => void) | null = null

  constructor(public url: string, public protocol: string) {
    FakeWebSocket.instances.push(this)
  }

  open() {
    this.readyState = FakeWebSocket.OPEN
    this.onopen?.()
  }

  send(data: string) { this.sent.push(data) }
  close() { this.readyState = 3; this.onclose?.() }
}

describe('SwarmSocket', () => {
  afterEach(() => {
    vi.useRealTimers()
    FakeWebSocket.instances = []
    vi.stubGlobal('WebSocket', undefined)
  })

  it('queues messages until open, then flushes them with the protocol version', () => {
    vi.stubGlobal('WebSocket', FakeWebSocket)
    const statuses: string[] = []
    const socket = new SwarmSocket({
      url: 'ws://localhost/ws',
      onMessage: () => undefined,
      onStatus: (s) => statuses.push(s),
    })
    socket.connect()
    socket.send({ type: 'HELLO', id: '1', payload: {} })
    const ws = FakeWebSocket.instances[0]!
    expect(ws.sent).toHaveLength(0)
    ws.open()
    expect(ws.sent).toHaveLength(1)
    expect(JSON.parse(ws.sent[0]!)).toEqual({ v: 1, type: 'HELLO', id: '1', payload: {} })
    expect(statuses).toContain('open')
    socket.close()
  })

  it('bounds the outbound queue and ignores messages with a mismatched version', () => {
    vi.stubGlobal('WebSocket', FakeWebSocket)
    const received: Envelope[] = []
    const socket = new SwarmSocket({
      url: 'ws://localhost/ws',
      onMessage: (env) => received.push(env),
    })
    socket.connect()
    for (let i = 0; i < 100; i++) socket.send({ type: 'HEARTBEAT', id: String(i) })
    FakeWebSocket.instances[0]!.open()
    expect(FakeWebSocket.instances[0]!.sent).toHaveLength(64)
    const ws = FakeWebSocket.instances[0]!
    ws.onmessage?.({ data: JSON.stringify({ v: 99, type: 'JUNK' }) } as MessageEvent<string>)
    ws.onmessage?.({ data: 'not json' } as MessageEvent<string>)
    expect(received).toHaveLength(0)
    socket.close()
  })

  it('does not reconnect after an explicit close', () => {
    vi.stubGlobal('WebSocket', FakeWebSocket)
    vi.useFakeTimers()
    const socket = new SwarmSocket({ url: 'ws://localhost/ws', onMessage: () => undefined })
    socket.connect()
    socket.close()
    vi.advanceTimersByTime(60_000)
    expect(FakeWebSocket.instances).toHaveLength(1)
  })
})
