import { useEffect, useRef, useState } from 'react'
import { Image as ImageIcon } from 'lucide-react'
import { base64ToBytes } from '../workloads/kernels'
import type { TileResult } from '../hooks/useJobResults'
import type { JobInfo, TaskView } from '../protocol/types'
import { tileBounds } from '../lib/tileProgress'
import { Badge, EmptyState } from './ui'

const OWNER_COLORS = ['#4ade80', '#60a5fa', '#c084fc', '#fbbf24', '#f472b6', '#34d399', '#818cf8', '#fb7185']
const RECOVERY_COLOR = '#fbbf24'

export function FractalCanvas({ job, tasks, results, overlay, workerLabels }: {
  job: JobInfo
  tasks: TaskView[]
  results: Record<string, TileResult>
  overlay: boolean
  workerLabels: Record<string, string>
}) {
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const overlayRef = useRef<HTMLCanvasElement>(null)
  const ownerColors = useRef(new Map<string, number>())
  const [owners, setOwners] = useState<string[]>([])
  const width = Number(job.config?.width) || 256
  const height = Number(job.config?.height) || 256
  const hasResults = Object.keys(results).length > 0
  const hasTasks = tasks.length > 0

  useEffect(() => {
    const ctx = canvasRef.current?.getContext('2d')
    if (!ctx) return
    const image = ctx.createImageData(width, height)
    for (const tile of Object.values(results)) {
      const p = tile.metadata?.params
      if (!p) continue
      const source = base64ToBytes(tile.data)
      for (let y = 0; y < p.tileH; y++) {
        const dst = ((p.tileY + y) * width + p.tileX) * 4
        const src = y * p.tileW * 4
        if (dst < 0 || dst + p.tileW * 4 > image.data.length) continue
        image.data.set(source.subarray(src, src + p.tileW * 4), dst)
      }
    }
    ctx.putImageData(image, 0, 0)
  }, [results, width, height, hasTasks])

  useEffect(() => {
    const ctx = overlayRef.current?.getContext('2d')
    if (!ctx) return
    ctx.clearRect(0, 0, width, height)
    const visibleWorkers = new Set<string>()
    function colorFor(worker: string) {
      visibleWorkers.add(worker)
      if (!ownerColors.current.has(worker)) ownerColors.current.set(worker, ownerColors.current.size)
      return OWNER_COLORS[ownerColors.current.get(worker)! % OWNER_COLORS.length]!
    }

    for (const task of tasks) {
      const p = tileBounds(job, task)
      if (!p) continue
      const { tileX, tileY, tileW, tileH } = p
      const active = task.state === 'RUNNING' || task.state === 'LEASED'
      const recovered = task.reassignCount > 0
      const showWorker = task.workerId && (active || (overlay && task.state === 'COMPLETED'))
      const workerColor = showWorker ? colorFor(task.workerId!) : undefined

      if (workerColor) {
        ctx.fillStyle = workerColor + (active ? '48' : '24')
        ctx.fillRect(tileX, tileY, tileW, tileH)
      }
      if (task.state !== 'COMPLETED' || recovered || workerColor) {
        ctx.setLineDash(recovered ? [5, 3] : [])
        ctx.strokeStyle = recovered ? RECOVERY_COLOR : workerColor ?? '#7682a5'
        ctx.lineWidth = recovered ? 2 : 1
        ctx.strokeRect(tileX + 1, tileY + 1, Math.max(0, tileW - 2), Math.max(0, tileH - 2))
      }
    }

    // Older snapshots can omit task views but still have accepted tiles.
    if (!tasks.length && overlay) {
      for (const tile of Object.values(results)) {
        const p = tile.metadata?.params
        if (!p || !tile.metadata.workerId) continue
        const color = colorFor(tile.metadata.workerId)
        ctx.fillStyle = color + '24'
        ctx.fillRect(p.tileX, p.tileY, p.tileW, p.tileH)
        ctx.strokeStyle = color
        ctx.strokeRect(p.tileX + .5, p.tileY + .5, p.tileW - 1, p.tileH - 1)
      }
    }
    setOwners([...visibleWorkers])
  }, [tasks, job, results, width, height, overlay])

  if (!hasTasks && !hasResults) {
    return <EmptyState title="Waiting for tiles" detail="The grid appears when the coordinator creates the job’s tasks." icon={<ImageIcon size={22} />} />
  }

  return (
    <div className="fractal-wrap">
      <div className="tile-display">
        <canvas ref={canvasRef} className="fractal-canvas" role="img" aria-label="Image assembled from completed tiles" width={width} height={height} />
        <canvas ref={overlayRef} className="tile-overlay" aria-hidden="true" width={width} height={height} />
      </div>
      <div className="tile-key" aria-label="Tile states">
        <span><i className="tile-key-queued" /> Queued</span>
        <span><i className="tile-key-active" /> Assigned or running</span>
        <span><i className="tile-key-recovery" /> Reassigned</span>
      </div>
      {owners.length > 0 && (
        <div className="owner-legend" aria-label="Device colors">
          {owners.map((id) => (
            <Badge key={id}>
              <span className="owner-swatch" style={{ background: OWNER_COLORS[ownerColors.current.get(id)! % OWNER_COLORS.length] }} />
              {workerLabels[id] || `Device ${id.slice(0, 6)}`}
            </Badge>
          ))}
        </div>
      )}
    </div>
  )
}
