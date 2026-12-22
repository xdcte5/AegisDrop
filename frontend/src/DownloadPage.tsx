import { useEffect, useState, type FormEvent } from 'react'
import { ApiError, formatSize, formatTime, getVault, requestDownload, type VaultInfo } from './api'

type State =
  | { step: 'loading' }
  | { step: 'ready'; vault: VaultInfo; busy?: boolean; error?: string }
  | { step: 'started'; url: string }
  | { step: 'closed'; title: string; detail: string }

function closed(e: ApiError): State {
  if (e.status === 410) {
    return { step: 'closed', title: 'Link no longer available', detail: 'It has expired, been revoked or been used up.' }
  }
  if (e.status === 404) return { step: 'closed', title: 'Link not found', detail: 'Check that you copied the whole link.' }
  return { step: 'closed', title: 'Something went wrong', detail: e.message }
}

export function DownloadPage({ id }: { id: string }) {
  const [state, setState] = useState<State>({ step: 'loading' })

  useEffect(() => {
    getVault(id).then(
      (vault) => setState({ step: 'ready', vault }),
      (e: ApiError) => setState(closed(e)),
    )
  }, [id])

  async function download(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (state.step !== 'ready') return
    const passphrase = new FormData(event.currentTarget).get('passphrase')
    setState({ ...state, busy: true, error: undefined })
    try {
      const { download_url } = await requestDownload(id, String(passphrase ?? ''))
      setState({ step: 'started', url: download_url })
      // S3 sends the file as an attachment, so the page stays where it is.
      location.assign(download_url)
    } catch (e) {
      const error = e as ApiError
      if (error.status === 410 || error.status === 404) setState(closed(error))
      else setState({ ...state, busy: false, error: message(error) })
    }
  }

  switch (state.step) {
    case 'loading':
      return <p role="status">Loading…</p>
    case 'closed':
      return (
        <>
          <h1>{state.title}</h1>
          <p>{state.detail}</p>
        </>
      )
    case 'started':
      return (
        <>
          <h1>Download started</h1>
          <p>
            If nothing happened, <a href={state.url}>download the file here</a>. This address works for 60 seconds.
          </p>
        </>
      )
    case 'ready':
      return (
        <form onSubmit={download}>
          <h1>{state.vault.filename}</h1>
          <p>
            {formatSize(state.vault.size_bytes)}. Expires {formatTime(state.vault.expires_at)}. Uses left:{' '}
            {state.vault.remaining_downloads}.
          </p>
          {state.vault.requires_passphrase && (
            <label>
              Passphrase
              <input name="passphrase" type="password" required autoFocus autoComplete="off" />
            </label>
          )}
          {state.error && <p role="alert">{state.error}</p>}
          <button disabled={state.busy}>Download</button>
        </form>
      )
  }
}

function message(e: ApiError): string {
  if (e.status === 403) return 'Wrong passphrase.'
  if (e.status === 429) return 'Too many attempts. Try again in a minute.'
  return e.message
}
