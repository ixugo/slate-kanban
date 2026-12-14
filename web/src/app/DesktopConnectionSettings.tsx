import { ExternalLinkIcon } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/i18n/react'

interface DesktopServer {
  port: number
  openPath: string
  accessPath?: string
}

declare global {
  interface Window {
    slateDesktopServer?: DesktopServer
  }
}

export function DesktopConnectionSettings() {
  const { t } = useTranslation()
  const [server, setServer] = useState(() => window.slateDesktopServer)
  const [openState, setOpenState] = useState<'idle' | 'pending' | 'failed' | 'timedOut'>('idle')

  useEffect(() => {
    const sync = () => setServer(window.slateDesktopServer)
    window.addEventListener('slate-desktop-server', sync)
    sync()
    return () => window.removeEventListener('slate-desktop-server', sync)
  }, [])

  if (!server) return null

  async function openBrowser(openPath: string) {
    setOpenState('pending')
    try {
      const res = await fetch(openPath, {
        method: 'POST',
        headers: { 'X-Slate-Desktop': 'browser' },
      })
      if (res.status === 504) {
        setOpenState('timedOut')
      } else {
        setOpenState(res.ok ? 'idle' : 'failed')
      }
    } catch {
      setOpenState('failed')
    }
  }

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <dl className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <dt className="font-medium">{t('preferences.listeningPort')}</dt>
          <dd className="font-mono tabular-nums">{server.port}</dd>
        </dl>
        {server.openPath && (
          <Button type="button" variant="outline" disabled={openState === 'pending'} onClick={() => void openBrowser(server.openPath)}>
            <ExternalLinkIcon aria-hidden data-icon="inline-start" />
            {t('preferences.openInBrowser')}
          </Button>
        )}
      </div>
      {server.accessPath && <NetworkAccess key={server.accessPath} path={server.accessPath} />}
      {(openState === 'failed' || openState === 'timedOut') && (
        <p role="alert" className="text-destructive">
          {t(openState === 'timedOut' ? 'preferences.browserOpenTimedOut' : 'preferences.browserOpenFailed')}
        </p>
      )}
    </div>
  )
}

function NetworkAccess({ path }: { path: string }) {
  const { t } = useTranslation()
  const [enabled, setEnabled] = useState<boolean>()
  const [pending, setPending] = useState(false)
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    const controller = new AbortController()
    fetch(path, { headers: { 'X-Slate-Desktop': 'network' }, signal: controller.signal })
      .then(async response => {
        if (!response.ok) throw new Error()
        const value: unknown = await response.json()
        if (typeof value !== 'boolean') throw new Error()
        setEnabled(value)
      })
      .catch(() => { if (!controller.signal.aborted) setFailed(true) })
    return () => controller.abort()
  }, [path])

  async function save(next: boolean) {
    setPending(true)
    setFailed(false)
    try {
      const response = await fetch(path + '?enabled=' + next, {
        method: 'POST', headers: { 'X-Slate-Desktop': 'network' },
      })
      if (!response.ok || await response.json() !== next) throw new Error()
      setEnabled(next)
    } catch {
      setFailed(true)
    } finally {
      setPending(false)
    }
  }

  return (
    <div className="space-y-1.5 pt-1">
      <label className="flex items-center gap-2 font-medium">
        <input type="checkbox" className="size-4 accent-blue-600" checked={enabled ?? false}
          disabled={pending || enabled === undefined} onChange={event => void save(event.target.checked)} />
        {t('preferences.allowNetwork')}
      </label>
      <p className="text-xs text-muted-foreground">{t('preferences.networkHint')}</p>
      {failed && <p role="alert" className="text-xs text-destructive">{t('preferences.networkError')}</p>}
    </div>
  )
}
