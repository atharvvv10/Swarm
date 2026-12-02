import { describe, expect, it } from 'vitest'
import { tileBounds, tileRecoveries } from '../src/lib/tileProgress'
import type { ClusterEvent, TaskView } from '../src/protocol/types'

const job = {
  id: 'job',
  workloadId: 'mandelbrot',
  config: { width: 130, height: 70, tileSize: 64 },
}

const edgeTile: TaskView = {
  id: 'job-m-0005', jobId: 'job', kind: 'tile', size: 12,
  state: 'COMPLETED', workerId: 'new', attempt: 2, computeMs: 4, reassignCount: 1,
}

describe('live tile progress', () => {
  it('places a partial edge tile from either raster workload', () => {
    const expected = { tileX: 128, tileY: 64, tileW: 2, tileH: 6 }
    expect(tileBounds(job, edgeTile)).toEqual(expected)
    expect(tileBounds({ ...job, workloadId: 'batch-image' }, { ...edgeTile, id: 'job-bi-0005' })).toEqual(expected)
    expect(tileBounds(job, { ...edgeTile, id: 'job-m-0006' })).toBeUndefined()
  })

  it('keeps the last actual handoff and falls back to the task count if its event aged out', () => {
    const events: ClusterEvent[] = [
      { seq: 1, timestamp: 1, jobId: job.id, type: 'task.reassigned', taskId: edgeTile.id, workerId: 'old', message: '' },
      { seq: 2, timestamp: 2, jobId: job.id, type: 'task.reassigned', taskId: edgeTile.id, workerId: 'new', message: '', payload: { reserved: true } },
    ]
    expect(tileRecoveries(job.id, [edgeTile], events)).toEqual([{ task: edgeTile, previousWorker: 'old' }])
    const savedTile = { ...edgeTile, previousWorkerId: 'old' }
    expect(tileRecoveries(job.id, [savedTile], [])).toEqual([{ task: savedTile, previousWorker: 'old' }])
  })
})
