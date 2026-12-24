import { useEffect, useState, useSyncExternalStore } from 'react'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/i18n/react'
import type { CardDetail } from '@/lib/api/types'

type CleanupAction = 'cleanup-status' | 'cleanup-retry'
interface CleanupStatus {
  status: 'unknown' | 'pending' | 'blocked' | 'cleaned'
  reason?: string
}

declare global {
  interface Window {
    slateLocalCleanup?: string
  }
}

function subscribe(callback: () => void) {
  window.addEventListener('slate-local-cleanup', callback)
  return () => window.removeEventListener('slate-local-cleanup', callback)
}

function getEndpoint() {
  return window.slateLocalCleanup
}

async function requestCleanup(endpoint: string, cardID: number, action: CleanupAction, signal?: AbortSignal): Promise<CleanupStatus> {
  const response = await fetch(endpoint, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ card_id: cardID, action }),
    signal,
  })
  if (!response.ok) throw new Error((await response.text()).trim())
  return response.json()
}

export function CardCleanup({ card }: { card: Pick<CardDetail, 'id' | 'done' | 'pending_acceptance' | 'merged_commits'> }) {
  const endpoint = useSyncExternalStore(subscribe, getEndpoint)
  const commits = card.merged_commits ?? []
  if ((!card.done && !card.pending_acceptance) || commits.length === 0) return null
  if (!endpoint) return null
  return <LocalCleanup key={card.id} endpoint={endpoint} cardID={card.id} commits={commits} />
}

function MergeCommits({ commits }: { commits: string[] }) {
  const { t } = useTranslation()
  return (
    <div className="flex flex-wrap items-center gap-2">
      <span className="font-medium">{t('card.cleanup.commits')}</span>
      {commits.map((commit) => <code key={commit} className="rounded-sm bg-muted px-1.5 font-mono">{commit}</code>)}
    </div>
  )
}

function LocalCleanup({ endpoint, cardID, commits }: { endpoint: string; cardID: number; commits: string[] }) {
  const { t } = useTranslation()
  const [status, setStatus] = useState<CleanupStatus>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    function refresh() {
      void requestCleanup(endpoint, cardID, 'cleanup-status', controller.signal).then((value) => {
        if (controller.signal.aborted) return
        setStatus(value)
        setError('')
        // A local integration may finish its cleanup after the card event.
        // Stop polling terminal receipts; blocked ones can recover in the background.
        if (value.status !== 'cleaned' && value.status !== 'unknown') timer = setTimeout(refresh, 30_000)
      }).catch((cause: Error) => {
        if (controller.signal.aborted) return
        setError(cause.message)
        timer = setTimeout(refresh, 30_000)
      })
    }
    refresh()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [cardID, endpoint, commits.join(',')])

  async function retry() {
    setBusy(true)
    setError('')
    try {
      setStatus(await requestCleanup(endpoint, cardID, 'cleanup-retry'))
    } catch (cause) {
      setError(String((cause as Error).message))
    } finally {
      setBusy(false)
    }
  }

  if (!error && (!status || status.status === 'cleaned' || status.status === 'unknown')) return null
  return (
    <section className="grid gap-2 rounded-2xl border border-border p-3 text-sm" aria-label={commits.join(', ')} aria-live="polite">
      <MergeCommits commits={commits} />
      <div>{t(`card.cleanup.${status?.status ?? 'blocked'}`)}</div>
      {status?.reason && <p className="wrap-anywhere text-muted-foreground">{status.reason}</p>}
      {error && <p role="alert" className="wrap-anywhere text-destructive">{error}</p>}
      {status && (status.status === 'blocked' || status.status === 'pending') && (
        <Button type="button" variant="secondary" size="sm" onClick={() => void retry()} disabled={busy}>
          {t('card.cleanup.retry')}
        </Button>
      )}
    </section>
  )
}
