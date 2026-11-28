import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { useTranslation } from '@/i18n/react'
import { dispatchErrorText, dispatchProfileText, useDispatchLabels } from './dispatchLabels'
import type { DispatchSettings } from './useDispatchSettings'

/** 可用性独立于启停与执行状态，未选模型的工程师始终显示不可用。 */
export function DispatchAvailability({ available }: { available: boolean }) {
  const label = useDispatchLabels()
  return <Badge variant="outline" className={available ? 'border-green-500/40 text-green-600 dark:text-green-400' : 'text-muted-foreground'}>{available ? label.available : label.unavailable}</Badge>
}

/** 全局调度面板：按工程师展示可用和运行状态，一个按钮启停所有工程师。 */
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
  const runtimeLabel = (value?: string) => ({ working: label.working, unstable: label.unstable, blocked: label.blocked } as Record<string, string>)[value ?? ''] ?? label.idle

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
      {state && state.engineers.length > 0 && (
        <div className="divide-y border-y">
          {state.engineers.map((engineer) => {
            const status = state.status[engineer.id]
            return (
              <div key={engineer.id} className="flex flex-wrap items-center justify-between gap-3 py-2.5 text-ui">
                <div className="min-w-0">
                  <p className="font-medium">{engineer.name} <span className="font-normal text-muted-foreground">· {engineer.kind === 'review' ? label.review : label.tech}</span></p>
                  <p className="wrap-anywhere text-muted-foreground">{dispatchProfileText(state.config.profiles?.[engineer.id], state.hosts, label)}</p>
                  {state.config.enabled && status?.available && (
                    <p className="text-muted-foreground">
                      {runtimeLabel(status.state)}{status.card_key ? ` · ${status.card_key}` : ''}
                      {status.retry_at ? ` · ${new Date(status.retry_at).toLocaleTimeString()}` : ''}
                    </p>
                  )}
                </div>
                <DispatchAvailability available={Boolean(status?.available)} />
              </div>
            )
          })}
        </div>
      )}
      {(problem || settings.error || state?.failure) && <p role="alert" className="text-ui text-destructive">{problem || label.error}</p>}
    </section>
  )
}
