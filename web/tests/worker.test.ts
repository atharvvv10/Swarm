import { afterEach, describe, expect, it, vi } from 'vitest'
import '../src/workers/compute.worker'
import type { ComputeRequest, ComputeResponse } from '../src/workers/compute.worker'

type MessageHandler = (event: MessageEvent<ComputeRequest>) => void

const handler = () => (self as unknown as { onmessage: MessageHandler }).onmessage

function postRequest(msg: ComputeRequest) {
  handler()({ data: msg } as MessageEvent<ComputeRequest>)
}

async function waitFor(predicate: () => boolean, timeoutMs = 500) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (predicate()) return
    await new Promise((resolve) => setTimeout(resolve, 1))
  }
  throw new Error('timed out waiting for worker response')
}

const mandelbrot = {
  width: 128, height: 128, maxIter: 128, zoom: 1, centerX: -0.5, centerY: 0,
  palette: 'viridis', tileX: 0, tileY: 0, tileW: 64, tileH: 64, index: 0,
}
const image = {
  width: 128, height: 128, tileSize: 64, seed: 7, source: 'checker', filter: 'blur',
  tileX: 0, tileY: 0, tileW: 64, tileH: 64, halo: 1, index: 0,
}

describe('compute worker cancellation', () => {
  afterEach(() => vi.restoreAllMocks())

  const workloads: Array<{ name: string; workloadId: string; params: unknown }> = [
    { name: 'mandelbrot', workloadId: 'mandelbrot', params: mandelbrot },
    { name: 'montecarlo', workloadId: 'montecarlo', params: { seed: 1, count: 5_000_000 } },
    { name: 'batch image', workloadId: 'batch-image', params: image },
  ]

  for (const tc of workloads) {
    it(`interrupts ${tc.name} by lease without emitting a result`, async () => {
      const post = vi.spyOn(self as unknown as { postMessage: (...args: unknown[]) => void }, 'postMessage')
        .mockImplementation(() => undefined)
      const taskId = `${tc.name}-task`
      const leaseId = `${tc.name}-lease`
      postRequest({
        type: 'task', id: `${taskId}-request`, taskId, leaseId,
        workloadId: tc.workloadId, params: tc.params,
      })

      await waitFor(() => post.mock.calls.some((call) => (call[0] as ComputeResponse).type === 'progress'))

      // A cancellation for a different lease of the same task must be ignored.
      postRequest({ type: 'cancel', taskId, leaseId: `${leaseId}-stale` })
      await new Promise((resolve) => setTimeout(resolve, 5))

      postRequest({ type: 'cancel', taskId, leaseId })
      await waitFor(() => post.mock.calls.some((call) => (call[0] as ComputeResponse).type === 'cancelled'))

      const messages = post.mock.calls.map((call) => call[0] as ComputeResponse)
      expect(messages.find((msg) => msg.type === 'cancelled')).toMatchObject({ taskId, leaseId })
      expect(messages.some((msg) => msg.type === 'done')).toBe(false)
    })
  }
})
