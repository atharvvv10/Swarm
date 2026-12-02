import { useEffect, useRef, useState } from 'react'

export function InviteCode({ url }: { url: string }) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const [status, setStatus] = useState<'loading' | 'ready' | 'unavailable'>('loading')

  useEffect(() => {
    const target = canvas.current
    if (!target) return
    let cancelled = false
    void import('qrcode').then(async ({ toCanvas }) => {
      if (cancelled) return
      await toCanvas(target, url, { errorCorrectionLevel: 'M', scale: 5 })
      if (!cancelled) setStatus('ready')
    }).catch(() => {
      if (!cancelled) setStatus('unavailable')
    })
    return () => { cancelled = true }
  }, [url])

  return (
    <div className="invite-code">
      <canvas ref={canvas} hidden={status !== 'ready'} role="img" aria-label="QR code for the participant invite" />
      <p className="micro-note" role="status">
        {status === 'ready' ? 'Scan with your phone on the same Wi-Fi.' : status === 'loading' ? 'Preparing QR code…' : 'QR code unavailable. Copy the invite link instead.'}
      </p>
    </div>
  )
}
