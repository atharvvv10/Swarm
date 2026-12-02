import { describe, expect, it } from 'vitest'
import {
  base64ToBytes,
  bytesToBase64,
  calibrate,
  countInside,
  fnv1a32,
  fnv1a64,
  hydrateBatchImageParams,
  imageOutputPixel,
  mulberry32,
  referencePixel,
  renderImageTile,
  renderTile,
  type BatchImageParams,
  type MandelbrotParams,
} from '../src/workloads/kernels'

const tileBytes = (): Uint8Array => new Uint8Array(renderTile(tile))

const tile: MandelbrotParams = {
  width: 128, height: 128, maxIter: 96, zoom: 1,
  centerX: -0.6, centerY: 0, palette: 'viridis',
  tileX: 0, tileY: 0, tileW: 64, tileH: 64, index: 0,
}

describe('browser kernels', () => {
  it('renders deterministic RGBA tiles of the correct size', () => {
    const a = renderTile(tile)
    const b = renderTile(tile)
    expect(a.length).toBe(64 * 64 * 4)
    expect(Array.from(a)).toEqual(Array.from(b))
    expect(a[3]).toBe(255)
    expect(a.every((v) => Number.isInteger(v) && v >= 0 && v <= 255)).toBe(true)
  })

  it('agrees with the reference pixel used by distributed verification', () => {
    const rendered = renderTile(tile)
    for (const [x, y] of [[0, 0], [17, 41], [63, 63]] as const) {
      const expected = referencePixel(tile, x, y)
      const offset = (y * tile.tileW + x) * 4
      expect([rendered[offset], rendered[offset + 1], rendered[offset + 2]]).toEqual(expected)
    }
  })

  it('round-trips binary results through base64', () => {
    const bytes = tileBytes()
    const encoded = bytesToBase64(bytes)
    const decoded = base64ToBytes(encoded)
    expect(decoded.length).toBe(bytes.length)
    expect(Array.from(decoded)).toEqual(Array.from(bytes))
  })

  it('produces a stable decimal uint64 checksum', () => {
    const first = fnv1a64(tileBytes())
    expect(first).toMatch(/^\d+$/)
    expect(fnv1a64(tileBytes())).toBe(first)
    expect(BigInt(first) <= 18446744073709551615n).toBe(true)
    expect(fnv1a32('a')).toBe(0xe40c292c)
  })

  it('matches the Go mulberry32 vector exactly', () => {
    const next = mulberry32(1)
    expect(Array.from({ length: 5 }, () => next())).toEqual([
      0.6270739405881613,
      0.002735721180215478,
      0.5274470399599522,
      0.9810509674716741,
      0.9683778982143849,
    ])
    expect(countInside(1, 10)).toBe(7)
  })

  it('uses reproducible seeded sample generation', () => {
    const a = mulberry32(42)
    const b = mulberry32(42)
    for (let i = 0; i < 32; i++) expect(a()).toBe(b())
    expect(countInside(0xdeadbeef, 256)).toBe(countInside(0xdeadbeef, 256))
    expect(fnv1a32('job|0|42')).toBe(fnv1a32('job|0|42'))
    expect(fnv1a32('job|0|42')).not.toBe(fnv1a32('job|1|42'))
  })

  it('calibrates with bounded work', () => {
    const result = calibrate(2000)
    expect(result.operations).toBe(2000)
    expect(result.durationMs).toBeGreaterThan(0)
    expect(Number.isFinite(result.durationMs)).toBe(true)
  })
})

const imageTile: BatchImageParams = {
  width: 128, height: 128, tileSize: 64, seed: 7,
  source: 'checker', filter: 'blur', tileX: 0, tileY: 0,
  tileW: 64, tileH: 64, halo: 1, index: 0,
}

describe('batch image kernels', () => {
  it('renders deterministic RGBA tiles of the correct size', () => {
    const a = renderImageTile(imageTile)
    const b = renderImageTile(imageTile)
    expect(a.length).toBe(64 * 64 * 4)
    expect(Array.from(a)).toEqual(Array.from(b))
    expect(a[3]).toBe(255)
    expect(a.every((v) => Number.isInteger(v) && v >= 0 && v <= 255)).toBe(true)
  })

  it('matches the Go reference vectors exactly', () => {
    const gradient = { ...imageTile, source: 'gradient' as const, filter: 'invert' as const }
    const checker = { ...imageTile, filter: 'invert' as const, source: 'checker' as const }
    const noise = { ...imageTile, source: 'noise' as const, filter: 'grayscale' as const }
    expect(imageOutputPixel(gradient, 0, 0)).toEqual([255, 255, 255, 255])
    expect(imageOutputPixel(checker, 3, 4)).toEqual([9, 220, 103, 255])
    expect(imageOutputPixel(noise, 3, 4)).toEqual([241, 241, 241, 255])
  })

  it('produces bounded output for every bundled filter', () => {
    for (const filter of ['grayscale', 'invert', 'sepia', 'blur', 'edge'] as const) {
      const tile = renderImageTile({ ...imageTile, filter })
      expect(tile.length).toBe(64 * 64 * 4)
      expect(tile.every((v) => Number.isInteger(v) && v >= 0 && v <= 255)).toBe(true)
    }
  })

  it('hydrates and filters uploaded tile pixels with halo clamping', () => {
    const width = 4
    const height = 4
    const src = new Uint8Array(width * height * 4)
    for (let y = 0; y < height; y++) {
      for (let x = 0; x < width; x++) {
        const o = (y * width + x) * 4
        src[o] = (x * 37 + y * 11) % 256
        src[o + 1] = (x * 7 + y * 41) % 256
        src[o + 2] = (x * 19 + y * 3) % 256
        src[o + 3] = 255
      }
    }
    const tile: BatchImageParams = {
      width, height, tileSize: 2, seed: 0, source: 'upload', filter: 'blur',
      tileX: 1, tileY: 1, tileW: 2, tileH: 2, halo: 1, index: 0,
      pixels: bytesToBase64(src),
    }
    const p = hydrateBatchImageParams(tile)
    let sum = 0
    for (let dy = -1; dy <= 1; dy++) {
      for (let dx = -1; dx <= 1; dx++) {
        const gx = Math.min(width - 1, Math.max(0, 1 + dx))
        const gy = Math.min(height - 1, Math.max(0, 1 + dy))
        sum += src[(gy * width + gx) * 4]!
      }
    }
    expect(imageOutputPixel(p, 0, 0)[0]).toBe(Math.round((sum + 4) / 9))
    expect(() => hydrateBatchImageParams({ ...tile, pixels: bytesToBase64(new Uint8Array(1)) })).toThrow()
  })
})
