import { useEffect, useState } from 'react'
import { ArrowRight, Check, ImageUp, Laptop, Rocket } from 'lucide-react'
import { Button, Field, Panel } from '../components/ui'
import { WORKLOADS, WORKLOAD_IDS, type WorkloadID } from '../lib/workloadCatalog'
import type { Snapshot, UploadedImage } from '../protocol/types'
import type { SubmitPayload } from '../state/useSwarm'

const DEFAULTS: Record<WorkloadID, Record<string, unknown>> = {
  mandelbrot: {
    width: 768, height: 512, maxIter: 220, zoom: 1,
    centerX: -0.6, centerY: 0, tileSize: 96, palette: 'viridis',
  },
  montecarlo: { samples: 20_000_000, samplesPerTask: 500_000, seed: 2026, quantity: 'pi' },
  'batch-image': {
    width: 512, height: 384, tileSize: 96, seed: 2026,
    source: 'checker', filter: 'blur',
  },
}

const CONSTRAINTS: Record<WorkloadID, string[]> = {
  mandelbrot: ['width / height: 64–4096 px', 'maxIter: 32–10000', 'tileSize: 32–512 px', '≤ 12 megapixels'],
  montecarlo: ['samples: 1,000–2,000,000,000', 'samplesPerTask: 1,000–5,000,000', 'seed: uint32', 'quantity: pi'],
  'batch-image': ['width / height: 64–4096 px', 'tileSize: 32–512 px', '≤ 12 megapixels', 'source: gradient / checker / noise / upload', 'upload: PNG or JPEG, ≤ 10 MiB', 'filter: grayscale / invert / sepia / blur / edge'],
}

const SCHEDULERS: Record<string, string> = {
  pull: 'On demand',
  static: 'Fixed assignments',
  roundrobin: 'Take turns',
  adaptive: 'Adjust to device speed',
}

export function Workloads({
  snapshot, initialWorkload, hasSession, onStartSession, onSubmit, onUploadImage, busy, error,
}: {
  snapshot: Snapshot | null
  initialWorkload: WorkloadID
  hasSession: boolean
  onStartSession: () => void
  onSubmit: (payload: SubmitPayload) => Promise<void>
  onUploadImage: (file: File) => Promise<UploadedImage>
  busy: boolean
  error: string | null
}) {
  const [selected, setSelected] = useState(initialWorkload)
  const [config, setConfig] = useState<Record<string, unknown>>(DEFAULTS[initialWorkload])
  const [scheduler, setScheduler] = useState('pull')
  const [mode, setMode] = useState<'distributed' | 'single'>('distributed')
  const [verification, setVerification] = useState('sampled')
  const [uploadBusy, setUploadBusy] = useState(false)
  const [uploadError, setUploadError] = useState<string | null>(null)
  const [uploadInfo, setUploadInfo] = useState<UploadedImage | null>(null)
  const [preview, setPreview] = useState<string | null>(null)

  const readyWorkers = snapshot?.workers.filter((w) => w.status === 'READY').length ?? 0
  const uploadPending = selected === 'batch-image' && config.source === 'upload' && !config.inputHash

  useEffect(() => () => { if (preview) URL.revokeObjectURL(preview) }, [preview])

  function clearUpload() {
    setUploadInfo(null)
    setPreview(null)
  }

  function choose(id: WorkloadID) {
    setSelected(id)
    setConfig(DEFAULTS[id])
    setUploadError(null)
    clearUpload()
  }

  function set(key: string, value: unknown) {
    setConfig((prev) => ({ ...prev, [key]: value }))
  }

  function numeric(key: string): number {
    const value = Number(config[key])
    return Number.isFinite(value) ? value : 0
  }

  function chooseSource(source: string) {
    if (source !== 'upload') {
      setConfig((prev) => {
        const next: Record<string, unknown> = { ...prev, source }
        delete next.inputHash
        return next
      })
      setUploadError(null)
      clearUpload()
      return
    }
    set('source', 'upload')
    if (!config.inputHash) setUploadError(null)
  }

  async function pickFile(file: File | null) {
    if (!file) return
    if (file.type && file.type !== 'image/png' && file.type !== 'image/jpeg') {
      setUploadError('Choose a PNG or JPEG image.')
      return
    }
    if (file.size > 10 * 1024 * 1024) {
      setUploadError('Choose an image smaller than 10 MiB.')
      return
    }
    setUploadBusy(true)
    setUploadError(null)
    try {
      const uploaded = await onUploadImage(file)
      setUploadInfo(uploaded)
      setConfig((prev) => ({
        ...prev,
        source: 'upload',
        width: uploaded.width,
        height: uploaded.height,
        inputHash: uploaded.inputHash,
      }))
      setPreview(URL.createObjectURL(file))
    } catch (err) {
      setUploadInfo(null)
      setConfig((prev) => {
        const next: Record<string, unknown> = { ...prev, source: 'upload' }
        delete next.inputHash
        return next
      })
      setUploadError(err instanceof Error ? err.message : String(err))
    } finally {
      setUploadBusy(false)
    }
  }

  async function submit() {
    if (!hasSession || uploadPending) return
    await onSubmit({ workloadId: selected, config, scheduler, mode, verification })
  }

  return (
    <div className="page-stack">
      {!hasSession && (
        <div className="workload-notice">
          <span>Create a session to run a workload or upload an image.</span>
          <Button onClick={onStartSession}>Go to session setup <ArrowRight size={16} /></Button>
        </div>
      )}
      <div className="workload-cards" aria-label="Choose a workload">
        {WORKLOAD_IDS.map((id) => {
          const { title, description, icon: Icon } = WORKLOADS[id]
          return (
            <button key={id} className={`workload-card workload-${id} ${selected === id ? 'workload-selected' : ''}`}
              aria-pressed={selected === id} disabled={uploadBusy} onClick={() => { if (selected !== id) choose(id) }}>
              <div className="workload-card-head">
                <span className="workload-icon"><Icon size={21} /></span>
                {selected === id && <Check className="workload-check" size={18} aria-hidden="true" />}
              </div>
              <strong>{title}</strong>
              <p>{description}</p>
            </button>
          )
        })}
      </div>

      <div className="two-column">
        <Panel title="Workload settings">
          {selected === 'batch-image' ? (
            <>
            <div className="form-grid">
              <Field label="Width (px)" hint={config.source === 'upload' ? 'Set from the uploaded image.' : undefined}>
                <input className="input mono" type="number" value={numeric('width')} onChange={(e) => set('width', Number(e.target.value))} disabled={config.source === 'upload'} />
              </Field>
              <Field label="Height (px)" hint={config.source === 'upload' ? 'Set from the uploaded image.' : undefined}>
                <input className="input mono" type="number" value={numeric('height')} onChange={(e) => set('height', Number(e.target.value))} disabled={config.source === 'upload'} />
              </Field>
              <Field label="Tile size (px)" hint="Smaller tiles: finer scheduling, more overhead.">
                <input className="input mono" type="number" value={numeric('tileSize')} onChange={(e) => set('tileSize', Number(e.target.value))} />
              </Field>
              <Field label="Seed (uint32)" hint={config.source === 'upload' ? 'Not used by uploaded sources.' : undefined}>
                <input className="input mono" type="number" value={numeric('seed')} onChange={(e) => set('seed', Number(e.target.value))} disabled={config.source === 'upload'} />
              </Field>
              <Field label="Source pattern" hint="Generate locally from the seed, or use your own PNG/JPEG.">
                <select className="input mono" value={String(config.source)} disabled={uploadBusy} onChange={(e) => chooseSource(e.target.value)}>
                  {['gradient', 'checker', 'noise', 'upload'].map((s) => <option key={s} value={s}>{s}</option>)}
                </select>
              </Field>
              <Field label="Filter">
                <select className="input mono" value={String(config.filter)} onChange={(e) => set('filter', e.target.value)}>
                  {['grayscale', 'invert', 'sepia', 'blur', 'edge'].map((f) => <option key={f} value={f}>{f}</option>)}
                </select>
              </Field>
            </div>
            {config.source === 'upload' && (
              <div className="upload-block">
                <div className="upload-row">
                  <ImageUp size={16} />
                  <input
                    className="input mono"
                    type="file"
                    aria-label="Upload source image"
                    accept=".png,.jpg,.jpeg,image/png,image/jpeg"
                    onChange={(e) => void pickFile(e.target.files?.[0] ?? null)}
                    disabled={!hasSession || uploadBusy}
                  />
                </div>
                <p className="upload-consent">
                  This image is split into tile fragments and sent to participants in this session.
                  Do not upload anything you would not share with them.
                </p>
                {uploadBusy && <p className="micro-note">Uploading and decoding on the coordinator…</p>}
                {!uploadBusy && !!config.inputHash && (
                  <p className="micro-note">
                    {String(config.width)} × {String(config.height)} px
                    {uploadInfo ? ` · ${(uploadInfo.bytes / (1024 * 1024)).toFixed(2)} MiB decoded` : ''}
                    {' '}· hash {String(config.inputHash).slice(0, 12)}…
                    {' '}Each worker receives only its own tile plus a 1px halo.
                  </p>
                )}
                {!uploadBusy && !config.inputHash && !uploadError && (
                  <p className="micro-note">Choose a PNG or JPEG between 64 and 4096 px per side.</p>
                )}
                {uploadError && <p className="form-error">{uploadError}</p>}
                {preview && <img className="upload-preview" src={preview} alt="Uploaded source preview" />}
              </div>
            )}
            </>
          ) : selected === 'mandelbrot' ? (
            <div className="form-grid">
              <Field label="Width (px)"><input className="input mono" type="number" value={numeric('width')} onChange={(e) => set('width', Number(e.target.value))} /></Field>
              <Field label="Height (px)"><input className="input mono" type="number" value={numeric('height')} onChange={(e) => set('height', Number(e.target.value))} /></Field>
              <Field label="Max iterations"><input className="input mono" type="number" value={numeric('maxIter')} onChange={(e) => set('maxIter', Number(e.target.value))} /></Field>
              <Field label="Zoom"><input className="input mono" type="number" step="0.1" value={numeric('zoom')} onChange={(e) => set('zoom', Number(e.target.value))} /></Field>
              <Field label="Centre X"><input className="input mono" type="number" step="0.01" value={numeric('centerX')} onChange={(e) => set('centerX', Number(e.target.value))} /></Field>
              <Field label="Centre Y"><input className="input mono" type="number" step="0.01" value={numeric('centerY')} onChange={(e) => set('centerY', Number(e.target.value))} /></Field>
              <Field label="Tile size (px)" hint="Smaller tiles: finer scheduling, more overhead.">
                <input className="input mono" type="number" value={numeric('tileSize')} onChange={(e) => set('tileSize', Number(e.target.value))} />
              </Field>
              <Field label="Palette">
                <select className="input mono" value={String(config.palette)} onChange={(e) => set('palette', e.target.value)}>
                  {['viridis', 'magma', 'ember', 'ice'].map((p) => <option key={p} value={p}>{p}</option>)}
                </select>
              </Field>
            </div>
          ) : (
            <div className="form-grid">
              <Field label="Total samples"><input className="input mono" type="number" value={numeric('samples')} onChange={(e) => set('samples', Number(e.target.value))} /></Field>
              <Field label="Samples per task"><input className="input mono" type="number" value={numeric('samplesPerTask')} onChange={(e) => set('samplesPerTask', Number(e.target.value))} /></Field>
              <Field label="Seed (uint32)"><input className="input mono" type="number" value={numeric('seed')} onChange={(e) => set('seed', Number(e.target.value))} /></Field>
              <Field label="Quantity"><input className="input mono" value={String(config.quantity)} readOnly /></Field>
            </div>
          )}
          <details className="advanced-details">
            <summary>Input limits and configuration</summary>
            {CONSTRAINTS[selected].map((item) => <div className="constraint" key={item}>{item}</div>)}
            <pre className="code-block mono">{JSON.stringify(config, null, 2)}</pre>
          </details>
        </Panel>

        <div className="page-stack">
          <Panel title="Run this workload" className="run-panel">
            <div className="run-status">
              <Laptop size={19} />
              <span>{readyWorkers ? `${readyWorkers} ${readyWorkers === 1 ? 'device' : 'devices'} ready` : 'No devices ready yet'}</span>
            </div>
            <div className="form-grid">
              <Field label="Scheduler" hint="How devices get their tasks.">
                <select className="input mono" value={scheduler} onChange={(e) => setScheduler(e.target.value)}>
                  {(snapshot?.schedulers ?? ['pull', 'static', 'roundrobin', 'adaptive']).map((s) => (
                    <option key={s} value={s}>{SCHEDULERS[s] ?? s}</option>
                  ))}
                </select>
              </Field>
              <Field label="Mode">
                <select className="input mono" value={mode} onChange={(e) => setMode(e.target.value as 'distributed' | 'single')}>
                  <option value="distributed">Share across devices</option>
                  <option value="single">One device only</option>
                </select>
              </Field>
              <Field label="Verification">
                <select className="input mono" value={verification} onChange={(e) => setVerification(e.target.value)}>
                  <option value="structural">Check result format</option>
                  <option value="sampled">Recheck a sample</option>
                  <option value="full">Recheck all results</option>
                </select>
              </Field>
            </div>
            <Button variant="primary" onClick={() => void submit()} disabled={!hasSession || busy || uploadBusy || uploadPending}>
              <Rocket size={17} /> {busy ? 'Launching…' : 'Launch workload'}
            </Button>
            {!readyWorkers && hasSession && <p className="micro-note">Your job will wait until a compatible device joins.</p>}
            {uploadPending && !uploadBusy && <p className="micro-note">Upload an image before launching this source.</p>}
            {error && <p className="form-error">{error}</p>}
          </Panel>

        </div>
      </div>

    </div>
  )
}
