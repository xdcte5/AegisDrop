export class ApiError extends Error {
  constructor(readonly status: number, message: string) {
    super(message)
  }
}

async function request<T>(method: string, path: string, options: { key?: string; body?: unknown } = {}): Promise<T> {
  let response: Response
  try {
    response = await fetch('/api/v1/vaults' + path, {
      method,
      headers: {
        'Content-Type': 'application/json',
        ...(options.key && { Authorization: `Bearer ${options.key}` }),
      },
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
    })
  } catch {
    throw new ApiError(0, 'Could not reach the server.')
  }
  if (response.status === 204) return undefined as T
  const body = await response.json().catch(() => null)
  if (!response.ok) throw new ApiError(response.status, body?.error ?? `Server error (${response.status}).`)
  return body
}

export interface NewVault {
  filename: string
  size_bytes: number
  ttl_seconds: number
  max_downloads: number
  passphrase: string
}

export interface VaultInfo {
  filename: string
  size_bytes: number
  requires_passphrase: boolean
  remaining_downloads: number
  expires_at: number
}

export const createVault = (key: string, vault: NewVault) =>
  request<{ vault_id: string; upload_url: string }>('POST', '', { key, body: vault })

export const commitVault = (key: string, id: string) =>
  request<{ share_url: string; expires_at: number }>('POST', `/${id}/commit`, { key })

export const revokeVault = (key: string, id: string) => request<void>('DELETE', `/${id}`, { key })

export const getVault = (id: string) => request<VaultInfo>('GET', `/${id}`)

export const requestDownload = (id: string, passphrase: string) =>
  request<{ download_url: string }>('POST', `/${id}/download`, { body: { passphrase } })

// XMLHttpRequest because fetch does not report upload progress.
export function uploadFile(url: string, file: File, onProgress: (percent: number) => void): Promise<void> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('PUT', url)
    // Part of the URL's signature: S3 refuses to overwrite an existing file.
    xhr.setRequestHeader('If-None-Match', '*')
    xhr.upload.onprogress = (e) => onProgress(Math.round((100 * e.loaded) / e.total))
    xhr.onload = () =>
      xhr.status === 200 ? resolve() : reject(new ApiError(xhr.status, `Storage refused the upload (${xhr.status}).`))
    xhr.onerror = () => reject(new ApiError(0, 'The upload was interrupted.'))
    xhr.send(file)
  })
}

export function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 ** 2) return `${(bytes / 1024).toFixed(1)} KiB`
  return `${(bytes / 1024 ** 2).toFixed(1)} MiB`
}

export const formatTime = (unixSeconds: number) =>
  new Date(unixSeconds * 1000).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
