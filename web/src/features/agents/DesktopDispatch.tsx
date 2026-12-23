import { lazy, Suspense, useState } from 'react'
import { Switch } from '@/components/ui/switch'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import { useDispatchSettings, type DispatchSettings } from './useDispatchSettings'
import { Badge } from '@/components/ui/badge'
import { useTranslation } from '@/i18n/react'
import { dispatchErrorText, useDispatchLabels } from './dispatchLabels'

/** 可用性独立于启停与执行状态，未选模型的工程师始终显示不可用。 */
export function DispatchAvailability({ available }: { available: boolean }) {
  const label = useDispatchLabels()
  return <Badge variant="outline" className={available ? 'border-green-500/40 text-green-600 dark:text-green-400' : 'text-muted-foreground'}>{available ? label.available : label.unavailable}</Badge>
}

const Onboarding = lazy(() => import('./Onboarding'))

export function DispatchSidebar() {
  const settings = useDispatchSettings(useDesktopDispatch())
  return <>
    {settings.state?.config.setup && <Suspense fallback={null}><Onboarding settings={settings} progress={settings.state.config.setup} /></Suspense>}
    <DispatchToggle settings={settings}/>
  </>
}

export function DispatchToggle({settings}: {settings: DispatchSettings}) {
  const { t } = useTranslation()
  const label = useDispatchLabels()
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

// The switch reflects the saved preference even while global dispatch is paused.
export function ProjectDispatchToggle({ settings, id, name, showName, compact }: {
  settings: DispatchSettings; id: number; name?: string; showName?: boolean; compact?: boolean
}) {
  const { t } = useTranslation()
  const label = useDispatchLabels()
  const [problem, setProblem] = useState('')
  if (!settings.bridge) return null
  const title = t('agents.methods.desktop')
  return <>
    <label className="flex items-center justify-between gap-2 text-ui" title={t('agents.methods.dispatchHint')}>
      <span className="truncate">{showName ? name : compact ? 'Agent' : title}</span>
      <Switch size="sm" aria-label={name ? `${name} · ${title}` : title}
        disabled={!settings.state || settings.pending}
        checked={!!settings.state && !settings.state.config.disabled_projects?.[id]}
        onCheckedChange={async enabled => {
          setProblem('')
          try { await settings.toggleProject(id, enabled) }
          catch (error) { setProblem(dispatchErrorText(error, label)) }
        }} />
    </label>
    {problem && <span role="alert" className="text-xs text-destructive">{problem}</span>}
  </>
}
