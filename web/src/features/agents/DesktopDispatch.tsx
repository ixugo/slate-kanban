import { lazy, Suspense, useState } from 'react'
import { Switch } from '@/components/ui/switch'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import { useDispatchSettings, type DispatchSettings } from './useDispatchSettings'
import { Button } from '@/components/ui/button'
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


// This is a saved per-project preference for future tasks, not a live protocol switch.
export function ProjectDualSessionToggle({ settings, id, name }: {
  settings: DispatchSettings; id: number; name: string
}) {
  const label = useDispatchLabels()
  const [problem, setProblem] = useState('')
  const eligibility = settings.state?.dual_session_eligible_projects
  // Older bridges must never receive the unknown PATCH selector.
  if (!eligibility) return null
  const eligible = !settings.error && eligibility[id] === true
  const saved = settings.state?.config.dual_session_projects?.[id] === true
  async function toggle(enabled: boolean) {
    setProblem('')
    try {
      const result = await settings.toggleDualSession(id, enabled)
      if (!result.dual_session_eligible_projects ||
        (result.config.dual_session_projects?.[id] === true) !== enabled ||
        (enabled && result.dual_session_eligible_projects[id] !== true)) {
        setProblem(label.dualSessionUnavailable)
      }
    } catch (error) {
      setProblem(dispatchErrorText(error, label))
    }
  }
  return <div className="mt-2 space-y-1 border-l pl-3">
    <label className="flex items-center justify-between gap-2 text-ui text-muted-foreground">
      {label.dualSession}
      <Switch size="sm" aria-label={`${name} · ${label.dualSession}`}
        disabled={!eligible || settings.pending}
        checked={eligible && saved}
        onCheckedChange={toggle} />
    </label>
    <p className="text-xs text-muted-foreground">{eligible ? label.dualSessionHint : label.dualSessionUnavailable}</p>
    {!eligible && saved && <Button type="button" size="sm" variant="outline" disabled={settings.pending || settings.error}
      onClick={() => void toggle(false)}>{label.dualSessionClear}</Button>}
    {problem && <span role="alert" className="text-xs text-destructive">{problem}</span>}
  </div>
}
