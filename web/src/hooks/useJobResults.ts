import { useEffect, useRef, useState } from 'react'
import { operatorHeaders } from '../lib/auth'

export interface TileMetadata {
  specId: string
  kind: string
  workerId: string
  checksum: number
  computeMs: number
  bytes: number
  params: {
    tileX: number
    tileY: number
    tileW: number
    tileH: number
    width: number
    height: number
    index: number
    source?: string
    filter?: string
    seed?: number
  }
}

export interface TileResult {
  data: string
  metadata: TileMetadata
}

/** Fetches one progressive result snapshot at a time, plus a final snapshot on completion. */
export function useJobResults(jobID: string | undefined, running: boolean, hostToken?: string, operatorToken?: string) {
  const [response, setResponse] = useState<{ jobID: string; results: Record<string, TileResult>; size: number }>()
  const [failure, setFailure] = useState<{ jobID: string; message: string }>()
  const reloadRef = useRef<() => void>(() => {})

  useEffect(() => {
    if (!jobID || !hostToken) return
    const id = jobID
    const token = hostToken
    const abort = new AbortController()
    let loading = false

    async function load() {
      if (loading || abort.signal.aborted) return
      loading = true
      try {
        const res = await fetch(`/api/jobs/${encodeURIComponent(id)}/results`, {
          headers: {
            'X-Swarm-Host-Token': token,
            ...operatorHeaders(operatorToken),
          },
          signal: abort.signal,
        })
        if (!res.ok) throw new Error(`Couldn’t load results (HTTP ${res.status}).`)
        const results = (await res.json()) as Record<string, TileResult>
        const size = Object.keys(results).length
        if (abort.signal.aborted) return
        setResponse((previous) => previous && previous.jobID === id && previous.size >= size
          ? previous : { jobID: id, results, size })
        setFailure(undefined)
      } catch (err) {
        if (!abort.signal.aborted) setFailure({ jobID: id, message: err instanceof Error ? err.message : String(err) })
      } finally {
        loading = false
      }
    }

    reloadRef.current = () => void load()
    void load()
    const timer = running ? window.setInterval(() => void load(), 450) : undefined
    return () => {
      abort.abort()
      window.clearInterval(timer)
      reloadRef.current = () => {}
    }
  }, [jobID, running, hostToken, operatorToken])

  return {
    results: response && response.jobID === jobID ? response.results : EMPTY_RESULTS,
    error: failure?.jobID === jobID ? failure?.message : undefined,
    reload: () => reloadRef.current(),
  }
}

const EMPTY_RESULTS: Record<string, TileResult> = {}
