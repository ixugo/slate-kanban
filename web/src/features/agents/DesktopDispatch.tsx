import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { useTranslation } from '@/i18n/react'
import { dispatchErrorText, useDispatchLabels } from './dispatchLabels'
import type { DispatchSettings } from './useDispatchSettings'

/** 可用性独立于启停与执行状态，未选模型的工程师始终显示不可用。 */
export function DispatchAvailability({ available }: { available: boolean }) {
  const label = useDispatchLabels()
  return <Badge variant="outline" className={available ? 'border-green-500/40 text-green-600 dark:text-green-400' : 'text-muted-foreground'}>{available ? label.available : label.unavailable}</Badge>
}

/** 全局调度面板：只展示全局状态和启停操作。 */
export function DesktopDispatch({ settings }: { settings: DispatchSettings }) {
  const { t } = useTranslation()
  const label = useDispatchLabels()
  const { state, pending } = settings
  const [problem, setProblem] = useState('')
  const live = state?.config.enabled && !state.failure
  const canStart = state?.engineers.some((engineer) => state.status[engineer.id]?.available)

  const toggle = async (enabled: boolean) => {
    setProblem('')
    try {
      await settings.toggle(enabled)
    } catch (error) {
      setProblem(dispatchErrorText(error, label))
    }
  }
  return (
    <section className="space-y-4 rounded-2xl bg-card p-5 shadow-card">
      <header className="flex items-center justify-between gap-3">
        <h2 className="text-body font-semibold tracking-tight">{t('agents.methods.desktop')}</h2>
        <span role="img" aria-label={live ? label.active : label.ready} title={live ? label.active : label.ready} className="relative flex size-2.5 shrink-0">
          {live && <span aria-hidden="true" className="absolute inline-flex size-full animate-ping rounded-full bg-green-500 opacity-75 motion-reduce:animate-none" />}
          <span aria-hidden="true" className={`relative inline-flex size-2.5 rounded-full ${live ? 'bg-green-500' : 'bg-red-500'}`} />
        </span>
        <div className="ml-auto shrink-0">
          {state?.config.enabled ? (
            <Button type="button" variant="outline" size="sm" className="text-destructive hover:text-destructive" disabled={pending} onClick={() => void toggle(false)}>{label.stop}</Button>
          ) : (
            <Button type="button" size="sm" disabled={pending || !canStart} onClick={() => void toggle(true)}>{label.start}</Button>
          )}
        </div>
      </header>
      {state && !canStart && <p className="text-ui text-muted-foreground">{label.configure}</p>}
      {(problem || settings.error || state?.failure) && <p role="alert" className="text-ui text-destructive">{problem || label.error}</p>}
    </section>
  )
}
