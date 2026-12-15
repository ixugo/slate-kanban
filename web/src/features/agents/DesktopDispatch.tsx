import { useState } from 'react'
import { Switch } from '@/components/ui/switch'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import { useDispatchSettings } from './useDispatchSettings'
import { Badge } from '@/components/ui/badge'
import { useTranslation } from '@/i18n/react'
import { dispatchErrorText, useDispatchLabels } from './dispatchLabels'
import type { DispatchSettings } from './useDispatchSettings'

/** 可用性独立于启停与执行状态，未选模型的工程师始终显示不可用。 */
export function DispatchAvailability({ available }: { available: boolean }) {
  const label = useDispatchLabels()
  return <Badge variant="outline" className={available ? 'border-green-500/40 text-green-600 dark:text-green-400' : 'text-muted-foreground'}>{available ? label.available : label.unavailable}</Badge>
}

export function DispatchSidebar() {
  const { t } = useTranslation()
  const label = useDispatchLabels()
  const settings = useDispatchSettings(useDesktopDispatch())
  const { state, pending } = settings
  const [problem, setProblem] = useState('')
  if (!settings.bridge) return null
  const canStart = state?.engineers.some(e => state.status[e.id]?.available)
  async function toggle(enabled: boolean) {
    setProblem('')
    try {
      await settings.toggle(enabled)
    } catch (error) {
      setProblem(dispatchErrorText(error, label))
    }
  }
  return <>
    <label className="flex items-center justify-between gap-2 px-3 py-2 text-ui font-medium">
      {t('agents.methods.desktop')}
      <Switch size="sm" checked={state?.config.enabled ?? false} onCheckedChange={toggle}
        disabled={pending || (!state?.config.enabled && !canStart)} />
    </label>
    {(problem || settings.error || state?.failure) && <p role="alert" className="px-3 text-xs text-destructive">{problem || label.error}</p>}
  </>
}

export function DesktopDispatch({ settings }: { settings: DispatchSettings }) {
  const { t } = useTranslation()
  const label = useDispatchLabels()
  const { state } = settings
  const live = state?.config.enabled && !state.failure
  const canStart = state?.engineers.some(e => state.status[e.id]?.available)
  return (
    <section className="space-y-4 rounded-2xl bg-card p-5 shadow-card">
      <header className="flex items-center justify-between gap-3">
        <h2 className="text-body font-semibold tracking-tight">{t('agents.methods.desktop')}</h2>
        <span role="img" aria-label={live ? label.active : label.ready} title={live ? label.active : label.ready} className="relative flex size-2.5 shrink-0">
          {live && <span aria-hidden="true" className="absolute inline-flex size-full animate-ping rounded-full bg-green-500 opacity-75 motion-reduce:animate-none" />}
          <span aria-hidden="true" className={`relative inline-flex size-2.5 rounded-full ${live ? 'bg-green-500' : 'bg-red-500'}`} />
        </span>
      </header>
      {state && !canStart && <p className="text-ui text-muted-foreground">{label.configure}</p>}
    </section>
  )
}
