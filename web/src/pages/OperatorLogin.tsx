import { useState, type FormEvent } from 'react'
import { LockKeyhole, ShieldCheck } from 'lucide-react'
import { Button, Field, Panel } from '../components/ui'
import { SwarmBrand } from '../components/Shell'

export function OperatorLogin({
  onUnlock,
}: {
  onUnlock: (token: string) => Promise<void>
}) {
  const [token, setToken] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (!token.trim() || busy) return
    setBusy(true)
    setError(null)
    try {
      await onUnlock(token.trim())
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="operator-login">
      <SwarmBrand />
      <Panel
        title="Operator access"
        subtitle="Enter the operator token to open the host dashboard."
      >
        <form className="operator-login-form" onSubmit={(event) => void submit(event)}>
          <Field label="Operator token" hint="Configured by the coordinator operator through SWARM_AUTH_TOKEN or -auth-token-file.">
            <input
              className="input mono"
              type="password"
              autoComplete="current-password"
              value={token}
              maxLength={512}
              onChange={(event) => setToken(event.target.value)}
            />
          </Field>
          {error && <p className="form-error" role="alert">{error}</p>}
          <Button variant="primary" type="submit" disabled={busy || !token.trim()}>
            <LockKeyhole size={15} /> {busy ? 'Checking…' : 'Unlock host controls'}
          </Button>
        </form>
        <div className="micro-note">
          <ShieldCheck size={13} /> The token stays in this browser tab's session storage and is sent only to this coordinator's privileged REST API.
        </div>
      </Panel>
    </div>
  )
}
