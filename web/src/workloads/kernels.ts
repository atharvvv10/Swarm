/**
 * Browser computational kernels. These are bundled with the application; no
 * arbitrary or remote code is ever executed. Numerical behaviour mirrors the
 * Go reference implementations used for sampled verification.
 */

export type Palette = 'viridis' | 'magma' | 'ember' | 'ice'

const PALETTES: Record<Palette, [number, number, number][]> = {
  viridis: [[68, 1, 84], [59, 82, 139], [33, 145, 140], [94, 201, 98], [253, 231, 37]],
  magma: [[0, 0, 4], [81, 18, 124], [183, 55, 121], [251, 136, 97], [252, 253, 191]],
  ember: [[0, 0, 0], [128, 32, 0], [255, 128, 0], [255, 240, 160]],
  ice: [[4, 12, 32], [16, 76, 138], [64, 160, 208], [190, 232, 248]],
}

export interface MandelbrotParams {
  width: number
  height: number
  maxIter: number
  zoom: number
  centerX: number
  centerY: number
  palette: Palette
  tileX: number
  tileY: number
  tileW: number
  tileH: number
  index: number
}

export function paletteColor(name: Palette, t: number): [number, number, number] {
  const stops = PALETTES[name] ?? PALETTES.viridis!
  const scaled = t * (stops.length - 1)
  const idx = Math.floor(scaled)
  if (idx >= stops.length - 1) return stops[stops.length - 1]!
  const frac = scaled - idx
  const a = stops[idx]!
  const b = stops[idx + 1]!
  return [
    Math.round(a[0] + (b[0] - a[0]) * frac),
    Math.round(a[1] + (b[1] - a[1]) * frac),
    Math.round(a[2] + (b[2] - a[2]) * frac),
  ]
}

export function referencePixel(p: MandelbrotParams, px: number, py: number): [number, number, number] {
  const spanY = 3 / p.zoom
  const spanX = spanY * (p.width / p.height)
  const cr = p.centerX + (px / p.width - 0.5) * spanX
  const ci = p.centerY + (0.5 - py / p.height) * spanY
  let zr = 0
  let zi = 0
  let i = 0
  for (; i < p.maxIter; i++) {
    const zr2 = zr * zr
    const zi2 = zi * zi
    if (zr2 + zi2 > 4) break
    zi = 2 * zr * zi + ci
    zr = zr2 - zi2 + cr
  }
  if (i >= p.maxIter) return [0, 0, 0]
  const mod2 = zr * zr + zi * zi
  let smooth = i + 1 - Math.log(Math.log(Math.sqrt(mod2)) / Math.LN2) / Math.LN2
  if (!Number.isFinite(smooth) || smooth < 0) smooth = i
  let t = Math.log2(smooth + 1) / Math.log2(p.maxIter + 1)
  t = Math.max(0, Math.min(1, t))
  return paletteColor(p.palette, t)
}

/** Renders one tile as tightly packed RGBA bytes. */
export function renderTile(p: MandelbrotParams): Uint8ClampedArray {
  const out = new Uint8ClampedArray(p.tileW * p.tileH * 4)
  let o = 0
  for (let y = 0; y < p.tileH; y++) {
    for (let x = 0; x < p.tileW; x++) {
      const c = referencePixel(p, p.tileX + x, p.tileY + y)
      out[o++] = c[0]
      out[o++] = c[1]
      out[o++] = c[2]
      out[o++] = 255
    }
  }
  return out
}

// --- Deterministic batch image filters -------------------------------------

export type ImageSource = 'gradient' | 'checker' | 'noise' | 'upload'
export type ImageFilter = 'grayscale' | 'invert' | 'sepia' | 'blur' | 'edge'

export interface BatchImageParams {
  width: number
  height: number
  tileSize: number
  seed: number
  source: ImageSource
  filter: ImageFilter
  tileX: number
  tileY: number
  tileW: number
  tileH: number
  halo: number
  index: number
  inputHash?: string
  /** Base64 RGBA of this tile plus halo, present only for uploaded sources. */
  pixels?: string
}

export interface HydratedBatchImageParams extends BatchImageParams {
  uploaded?: Uint8Array
}

/** Decodes an uploaded tile payload once per task before the pixel loop. */
export function hydrateBatchImageParams(p: BatchImageParams): HydratedBatchImageParams {
  if (!p.pixels) return p
  const uploaded = base64ToBytes(p.pixels)
  const want = (p.tileW + 2 * p.halo) * (p.tileH + 2 * p.halo) * 4
  if (uploaded.length !== want) {
    throw new Error(`tile pixels have ${uploaded.length} bytes, expected ${want}`)
  }
  return { ...p, uploaded }
}

function clamp(value: number, max: number): number {
  return Math.max(0, Math.min(value, max))
}

function clampByte(value: number): number {
  return Math.max(0, Math.min(255, Math.floor(value)))
}

function luma(c: [number, number, number, number]): number {
  return Math.floor((299 * c[0]! + 587 * c[1]! + 114 * c[2]! + 500) / 1000)
}

/** Regenerates one source pixel, clamping halo reads at the image boundary. */
export function imageSourcePixel(
  p: HydratedBatchImageParams,
  x: number,
  y: number,
): [number, number, number, number] {
  const gx = clamp(x, p.width - 1)
  const gy = clamp(y, p.height - 1)
  if (p.uploaded) {
    const bufW = p.tileW + 2 * p.halo
    const bx = gx - (p.tileX - p.halo)
    const by = gy - (p.tileY - p.halo)
    const o = (by * bufW + bx) * 4
    return [p.uploaded[o]!, p.uploaded[o + 1]!, p.uploaded[o + 2]!, p.uploaded[o + 3]!]
  }
  if (p.source === 'checker') {
    const bx = Math.floor(gx / 32)
    const by = Math.floor(gy / 32)
    const h = fnv1a32(`${p.seed}|${bx}|${by}`)
    let r = h & 0xff
    let g = (h >>> 8) & 0xff
    let b = (h >>> 16) & 0xff
    if ((bx + by) % 2 !== 0) {
      r = 255 - r
      g = 255 - g
      b = 255 - b
    }
    return [r, g, b, 255]
  }
  if (p.source === 'noise') {
    const h = fnv1a32(`${p.seed}|${gx}|${gy}`)
    return [h & 0xff, (h >>> 8) & 0xff, (h >>> 16) & 0xff, 255]
  }
  return [
    Math.floor((gx * 255) / (p.width - 1)),
    Math.floor((gy * 255) / (p.height - 1)),
    Math.floor(((gx + gy) * 255) / (p.width + p.height - 2)),
    255,
  ]
}

/** Deterministic integer filter with a one-pixel halo for neighbourhood kernels. */
export function imageOutputPixel(
  p: HydratedBatchImageParams,
  localX: number,
  localY: number,
): [number, number, number, number] {
  const gx = p.tileX + localX
  const gy = p.tileY + localY
  if (p.filter === 'invert') {
    const c = imageSourcePixel(p, gx, gy)
    return [255 - c[0]!, 255 - c[1]!, 255 - c[2]!, 255]
  }
  if (p.filter === 'grayscale') {
    const v = luma(imageSourcePixel(p, gx, gy))
    return [v, v, v, 255]
  }
  if (p.filter === 'sepia') {
    const c = imageSourcePixel(p, gx, gy)
    return [
      clampByte((393 * c[0]! + 769 * c[1]! + 189 * c[2]!) / 1000),
      clampByte((349 * c[0]! + 686 * c[1]! + 168 * c[2]!) / 1000),
      clampByte((272 * c[0]! + 534 * c[1]! + 131 * c[2]!) / 1000),
      255,
    ]
  }
  if (p.filter === 'blur') {
    const sum = [0, 0, 0]
    for (let dy = -1; dy <= 1; dy++) {
      for (let dx = -1; dx <= 1; dx++) {
        const c = imageSourcePixel(p, gx + dx, gy + dy)
        sum[0]! += c[0]!
        sum[1]! += c[1]!
        sum[2]! += c[2]!
      }
    }
    return [
      Math.floor((sum[0]! + 4) / 9),
      Math.floor((sum[1]! + 4) / 9),
      Math.floor((sum[2]! + 4) / 9),
      255,
    ]
  }
  if (p.filter === 'edge') {
    const l: number[][] = []
    for (let dy = -1; dy <= 1; dy++) {
      const row: number[] = []
      for (let dx = -1; dx <= 1; dx++) row.push(luma(imageSourcePixel(p, gx + dx, gy + dy)))
      l.push(row)
    }
    const gxv = -l[0]![0]! + l[0]![2]! - 2 * l[1]![0]! + 2 * l[1]![2]! - l[2]![0]! + l[2]![2]!
    const gyv = -l[0]![0]! - 2 * l[0]![1]! - l[0]![2]! + l[2]![0]! + 2 * l[2]![1]! + l[2]![2]!
    const v = clampByte(Math.abs(gxv) + Math.abs(gyv))
    return [v, v, v, 255]
  }
  return [0, 0, 0, 255]
}

/** Renders one filtered output tile as tightly packed RGBA bytes. */
export function renderImageTile(p: BatchImageParams): Uint8ClampedArray {
  const out = new Uint8ClampedArray(p.tileW * p.tileH * 4)
  let o = 0
  for (let y = 0; y < p.tileH; y++) {
    for (let x = 0; x < p.tileW; x++) {
      const c = imageOutputPixel(p, x, y)
      out[o++] = c[0]!
      out[o++] = c[1]!
      out[o++] = c[2]!
      out[o++] = 255
    }
  }
  return out
}

export interface MonteCarloParams { count: number; seed: number; start: number; index: number }

export function fnv1a32(input: string): number {
  let h = 2166136261 >>> 0
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i) & 0xff
    h = Math.imul(h, 16777619) >>> 0
  }
  return h >>> 0
}

export function mulberry32(seed: number): () => number {
  let a = seed >>> 0
  return () => {
    a = (a + 0x6d2b79f5) | 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), 1 | t)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

export function countInside(seed: number, count: number): number {
  const next = mulberry32(seed)
  let inside = 0
  for (let i = 0; i < count; i++) {
    const x = next()
    const y = next()
    if (x * x + y * y <= 1) inside++
  }
  return inside
}

/** FNV-1a 64-bit as a decimal string, matching Go's hash/fnv.New64a. */
export function fnv1a64(bytes: Uint8Array): string {
  let h = 0xcbf29ce484222325n
  const prime = 0x100000001b3n
  const mask = 0xffffffffffffffffn
  for (let i = 0; i < bytes.length; i++) {
    h ^= BigInt(bytes[i]!)
    h = (h * prime) & mask
  }
  return h.toString(10)
}

export function bytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk))
  }
  return btoa(binary)
}

export function base64ToBytes(value: string): Uint8Array {
  const binary = atob(value)
  const out = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i)
  return out
}

/** Bounded calibration kernel: same escape-time recurrence, fixed input. */
export function calibrate(iterations: number): { operations: number; durationMs: number } {
  const start = performance.now()
  let sink = 0
  for (let i = 0; i < iterations; i++) {
    const cr = -0.75 + (i % 512) / 4096
    const ci = -0.2 + (i % 256) / 4096
    let zr = 0
    let zi = 0
    let n = 0
    for (; n < 64; n++) {
      const zr2 = zr * zr
      const zi2 = zi * zi
      if (zr2 + zi2 > 4) break
      zi = 2 * zr * zi + ci
      zr = zr2 - zi2 + cr
    }
    sink += n
  }
  const durationMs = Math.max(performance.now() - start, 0.001)
  // Prevent dead-code elimination from changing the measured work.
  if (sink === -1) console.log(sink)
  return { operations: iterations, durationMs }
}
