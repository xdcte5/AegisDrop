import { useState, type FormEvent } from 'react'
import { commitVault, createVault, formatTime, revokeVault, uploadFile } from './api'

const HOUR = 3600

type State =
  | { step: 'form'; error?: string }
  | { step: 'uploading'; percent: number }
  | { step: 'shared'; key: string; id: string; url: string; expiresAt: number; busy?: boolean; error?: string }
  | { step: 'revoked' }

export function UploadPage() {
  const [state, setState] = useState<State>({ step: 'form' })

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const key = form.get('key') as string
    const file = form.get('file') as File
    setState({ step: 'uploading', percent: 0 })
    try {
      const vault = await createVault(key, {
        filename: file.name,
        size_bytes: file.size,
        ttl_seconds: Number(form.get('ttl')),
        max_downloads: Number(form.get('uses')),
        passphrase: form.get('passphrase') as string,
      })
      await uploadFile(vault.upload_url, file, (percent) => setState({ step: 'uploading', percent }))
      const link = await commitVault(key, vault.vault_id)
      setState({ step: 'shared', key, id: vault.vault_id, url: link.share_url, expiresAt: link.expires_at })
    } catch (e) {
      setState({ step: 'form', error: (e as Error).message })
    }
  }

  async function revoke() {
    if (state.step !== 'shared') return
    setState({ ...state, busy: true, error: undefined })
    try {
      await revokeVault(state.key, state.id)
      setState({ step: 'revoked' })
    } catch (e) {
      setState({ ...state, busy: false, error: (e as Error).message })
    }
  }

  if (state.step === 'shared') {
    return (
      <>
        <h1>File shared</h1>
        <label>
          Share link
          <input readOnly value={state.url} onFocus={(e) => e.target.select()} />
        </label>
        <p>Expires {formatTime(state.expiresAt)}. This link is shown only once.</p>
        {state.error && <p role="alert">{state.error}</p>}
        <div className="actions">
          <button onClick={() => setState({ step: 'form' })}>Share another file</button>
          <button className="secondary" disabled={state.busy} onClick={revoke}>
            Revoke link
          </button>
        </div>
      </>
    )
  }

  if (state.step === 'revoked') {
    return (
      <>
        <h1>Link revoked</h1>
        <p>The file has been deleted.</p>
        <button onClick={() => setState({ step: 'form' })}>Share another file</button>
      </>
    )
  }

  // The form stays mounted while uploading, so a failed attempt keeps its input.
  const uploading = state.step === 'uploading'
  return (
    <form onSubmit={submit}>
      <h1>Share a file</h1>
      <fieldset disabled={uploading}>
        <label>
          Uploader API key
          <input name="key" type="password" required autoComplete="current-password" />
        </label>
        <label>
          File (up to 500 MiB)
          <input name="file" type="file" required />
        </label>
        <label>
          Expires after
          <select name="ttl" defaultValue={24 * HOUR}>
            <option value={HOUR}>1 hour</option>
            <option value={24 * HOUR}>1 day</option>
            <option value={3 * 24 * HOUR}>3 days</option>
            <option value={6 * 24 * HOUR}>6 days</option>
          </select>
        </label>
        <label>
          Number of uses (1 to 10)
          <input name="uses" type="number" min={1} max={10} defaultValue={1} required />
          <small>Each use gives the recipient a download address that works for 60 seconds.</small>
        </label>
        <label>
          Passphrase (optional)
          <input name="passphrase" type="password" maxLength={72} autoComplete="new-password" />
        </label>
      </fieldset>
      {state.step === 'form' && state.error && <p role="alert">{state.error}</p>}
      {uploading ? (
        <label>
          Uploading, {state.percent}%
          <progress max={100} value={state.percent} />
        </label>
      ) : (
        <button>Upload and create link</button>
      )}
    </form>
  )
}
