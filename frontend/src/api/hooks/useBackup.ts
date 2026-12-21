import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api } from '../client'

export interface RestoreResult {
  rows: Record<string, number>
  backupCreatedAt: string
}

export class ReauthRequiredError extends Error {}

// Fetches the full backup and hands it to the browser as a file download. A
// plain link would work for the happy path, but could not tell "confirm your
// identity first" (401 reauth_required) apart from the file itself.
export async function downloadBackup(): Promise<void> {
  const res = await fetch('/api/backup', { credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } })
  if (res.status === 401) {
    const body = await res.json().catch(() => ({}))
    if (body?.error?.code === 'reauth_required') throw new ReauthRequiredError()
  }
  if (!res.ok) {
    const body = await res.json().catch(() => ({}))
    throw new Error(body?.error?.message ?? `HTTP ${res.status}`)
  }
  const filename = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') ?? '')?.[1] ?? 'home-finance-backup.json'
  const url = URL.createObjectURL(await res.blob())
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

export function useRestoreBackup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (file: File) => {
      const form = new FormData()
      form.append('file', file)
      form.append('replace', 'true')
      return api.postForm<RestoreResult>('/api/restore', form)
    },
    // Every table was replaced, so nothing cached is still true.
    onSuccess: () => qc.invalidateQueries(),
  })
}
