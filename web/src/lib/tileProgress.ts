import type { ClusterEvent, JobInfo, TaskView } from '../protocol/types'

export interface TileBounds {
  tileX: number
  tileY: number
  tileW: number
  tileH: number
}

export function tileBounds(job: Pick<JobInfo, 'id' | 'workloadId' | 'config'>, task: TaskView): TileBounds | undefined {
  if (task.kind !== 'tile') return
  const prefix = job.workloadId === 'mandelbrot' ? 'm' : job.workloadId === 'batch-image' ? 'bi' : ''
  if (!prefix) return

  // The Go v1 partitions number tiles row by row in their task spec IDs.
  const taskPrefix = `${job.id}-${prefix}-`
  if (!task.id.startsWith(taskPrefix)) return
  const suffix = task.id.slice(taskPrefix.length)
  if (!/^\d+$/.test(suffix)) return

  const { width, height, tileSize } = job.config ?? {}
  if (typeof width !== 'number' || typeof height !== 'number' || typeof tileSize !== 'number' ||
      width <= 0 || height <= 0 || tileSize <= 0) return

  const index = Number(suffix)
  const columns = Math.ceil(width / tileSize)
  const tileX = (index % columns) * tileSize
  const tileY = Math.floor(index / columns) * tileSize
  if (tileY >= height) return
  return {
    tileX, tileY,
    tileW: Math.min(tileSize, width - tileX),
    tileH: Math.min(tileSize, height - tileY),
  }
}

export function tileRecoveries(jobId: string, tasks: TaskView[], events: ClusterEvent[]): { task: TaskView; previousWorker?: string }[] {
  const taskById = new Map(tasks.map((task) => [task.id, task]))
  const handled = new Set<string>()
  const recent = [...events].reverse().flatMap((event) => {
    if (event.jobId !== jobId || event.type !== 'task.reassigned' || !event.taskId || handled.has(event.taskId)) return []
    const task = taskById.get(event.taskId)
    // Static scheduling can release a reservation that had never been worked on.
    if (!task || (event.payload as { reserved?: boolean } | undefined)?.reserved) return []
    handled.add(task.id)
    return [{ task, previousWorker: task.previousWorkerId ?? event.workerId }]
  })
  return [...recent, ...tasks.filter((task) => task.reassignCount > 0 && !handled.has(task.id))
    .map((task) => ({ task, previousWorker: task.previousWorkerId }))]
}
