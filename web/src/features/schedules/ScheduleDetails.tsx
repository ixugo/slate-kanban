import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { useTranslation } from '@/i18n/react'
import { useErrorToast } from '@/lib/useErrorToast'
import { formatScheduleDate } from './scheduleFormat'
import { activeStatuses, applyRepair, approveRecipe, cancelRun, getRunDetail, recipeDetail, runStatus, testRecipe, type Recipe, type RunStatus } from './scheduleApi'

export function RunBadge({ status }: {status: RunStatus}) {
  const { t } = useTranslation()
  return <Badge variant={status === 'success' || status === 'repaired' ? 'default' : status === 'failed' || status === 'interrupted' ? 'destructive' : 'secondary'}>
    {t(`schedules.state_${status}`)}
  </Badge>
}

export function RunDetailDialog({ id, onClose, onRecipe }: {id: number; onClose: () => void; onRecipe: (id: number) => void}) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const toastError = useErrorToast()
  const run = useQuery({ queryKey: ['schedule-run', id], queryFn: ({signal}) => getRunDetail(id, signal), refetchInterval: 3000 })
  const cancel = useMutation({ mutationFn: () => cancelRun(id), onSuccess: async () => {
    await Promise.all([client.invalidateQueries({queryKey: ['schedule-run', id]}), client.invalidateQueries({queryKey: ['schedule-runs']})])
  }, onError: toastError })
  const value = run.data
  const date = (v?: string) => formatScheduleDate(v, i18n.language, value?.timezone)
  return <Dialog open onOpenChange={open => !open && onClose()}>
    <DialogContent className="sm:max-w-2xl max-h-[85vh] overflow-y-auto">
      <DialogHeader><DialogTitle>{value?.schedule_name || t('schedules.runDetail')} · #{id}</DialogTitle>
        <DialogDescription>{t('schedules.runDetail')}</DialogDescription></DialogHeader>
      {run.isPending && <p>{t('common.loading')}</p>}
      {run.isError && <p role="alert">{t('schedules.failed')}</p>}
      {value && <div className="space-y-4">
        <div className="flex items-center gap-2"><RunBadge status={runStatus(value)}/>{value.manual && <Badge variant="outline">{t('schedules.manual')}</Badge>}
          {activeStatuses.has(runStatus(value)) && <Button className="ml-auto" size="sm" variant="outline" disabled={cancel.isPending} onClick={() => cancel.mutate()}>{t('schedules.cancelRun')}</Button>}
        </div>
        <dl className="grid grid-cols-2 gap-3 rounded-lg border p-3 text-ui">
          <div><dt className="text-muted-foreground">{t('schedules.planned')}</dt><dd>{date(value.scheduled_at || value.ran_at)}</dd></div>
          <div><dt className="text-muted-foreground">{t('schedules.finished')}</dt><dd>{date(value.finished_at)}</dd></div>
          <div><dt className="text-muted-foreground">{t('schedules.businessResult')}</dt><dd>{value.success === true ? 'true' : value.success === false ? 'false' : '—'}</dd></div>
          <div><dt className="text-muted-foreground">{t('schedules.attempts')}</dt><dd>{value.attempt_count ?? 0}</dd></div>
          {([['execution', value.execution_state], ['validation', value.validation_state], ['delivery', value.delivery_state]] as const).map(([key, status]) =>
            <div key={key}><dt className="text-muted-foreground">{t(`schedules.${key}`)}</dt><dd>{phaseText(status, t)}</dd></div>)}
        </dl>
        {value.error && <p className="rounded-lg bg-destructive/10 p-3 text-ui text-destructive">{value.error}</p>}
        {value.recovery_error && <p role="alert" className="text-ui text-destructive">{value.recovery_error}</p>}
        <div className="flex flex-wrap gap-2">
          {!!value.recipe_id && <Button variant="outline" size="sm" onClick={() => onRecipe(value.recipe_id!)}>{t('schedules.recipe')} #{value.recipe_id}</Button>}
          {!!value.card_id && !!value.board_id && <Button asChild size="sm" variant="outline"><Link to={`/b/${value.board_id}?card=${value.card_id}`}>{t('schedules.openCard')} #{value.card_id}</Link></Button>}
          {!!value.repair_card_id && !!value.board_id && <Button asChild size="sm" variant="outline"><Link to={`/b/${value.board_id}?card=${value.repair_card_id}`}>{t('schedules.repairCard')} #{value.repair_card_id}</Link></Button>}
        </div>
        {value.report && <div className="space-y-2"><h3 className="font-semibold">{t('schedules.report')}</h3><pre className="max-h-60 whitespace-pre-wrap break-words overflow-auto rounded-lg border bg-muted/30 p-3 text-sm">{value.report}</pre></div>}
        <h3 className="font-semibold">{t('schedules.attempts')}</h3>
        {value.attempts?.map(item => <div key={item.id} className="space-y-2 rounded-lg border p-3 text-ui">
          <div className="flex items-center gap-2"><span className="font-medium">#{item.number}</span><RunBadge status={item.status}/><span className="ml-auto text-xs text-muted-foreground">{date(item.started_at)}</span></div>
          <p className="text-xs text-muted-foreground">{t('schedules.recipe')} #{item.recipe_id || '—'} · {t('schedules.businessResult')}: {item.success === true ? 'true' : item.success === false ? 'false' : '—'}</p>
          {item.error && <p className="text-destructive">{item.error}</p>}
          {!!item.evidence?.length && <ul className="list-disc pl-5 text-xs">{item.evidence.map((e,i) => <li key={i}>{e}</li>)}</ul>}
          {item.report && <pre className="max-h-36 whitespace-pre-wrap overflow-auto rounded bg-muted/40 p-2 text-xs">{item.report}</pre>}
        </div>)}
      </div>}
    </DialogContent>
  </Dialog>
}

function phaseText(status: string | undefined, t: ReturnType<typeof useTranslation>['t']) {
  switch (status) {
    case 'pending': return t('schedules.phase_pending')
    case 'completed': return t('schedules.phase_completed')
    case 'passed': return t('schedules.phase_passed')
    case 'stored': return t('schedules.phase_stored')
    case 'failed': return t('schedules.state_failed')
    case 'interrupted': return t('schedules.state_interrupted')
    default: return '—'
  }
}

export function RecipeDetailDialog({ id, onClose }: {id: number; onClose: () => void}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const toastError = useErrorToast()
  const detail = useQuery({queryKey: ['schedule-recipe', id], queryFn: ({signal}) => recipeDetail(id, signal)})
  const action = useMutation({
    mutationFn: async (type: 'approve' | 'test' | 'apply') => {
      if (type === 'approve') return approveRecipe(id)
      if (type === 'test') return testRecipe(id)
      return applyRepair(detail.data!.repair_run_id!, id)
    },
    onSuccess: async (_, type) => {
      await Promise.all([
        client.invalidateQueries({queryKey: ['schedule-recipe', id]}),
        client.invalidateQueries({queryKey: ['schedule-recipes']}),
        client.invalidateQueries({queryKey: ['schedules']}),
        client.invalidateQueries({queryKey: ['schedule-runs']}),
        client.invalidateQueries({queryKey: ['schedule-run']}),
      ])
      if (type === 'apply') onClose()
    },
    onError: toastError,
  })
  const r = detail.data
  const c = r?.contract
  return <Dialog open onOpenChange={open => !open && !action.isPending && onClose()}>
    <DialogContent className="sm:max-w-2xl max-h-[85vh] overflow-y-auto" showCloseButton={!action.isPending}>
      <DialogHeader><DialogTitle>{r?.name ?? t('schedules.recipe')} · #{id}</DialogTitle><DialogDescription>{t('schedules.recipeHint')}</DialogDescription></DialogHeader>
      {detail.isPending && <p>{t('common.loading')}</p>}
      {detail.isError && <p role="alert">{t('schedules.failed')}</p>}
      {r && <div className="space-y-4">
        <div className="flex flex-wrap items-center gap-2"><Badge variant="outline">{t(`schedules.mode_${r.kind}`)}</Badge>
          <Badge variant={r.approved_at ? 'default' : 'secondary'}>{t(r.approved_at ? 'schedules.approved' : 'schedules.notApproved')}</Badge>
          {!!r.repair_run_id && <Badge variant="outline">{t('schedules.repairCandidate')} #{r.repair_run_id}</Badge>}
        </div>
        <dl className="grid gap-2 rounded-lg border p-3 text-ui">
          <div><dt className="text-muted-foreground">{t('schedules.project')}</dt><dd className="break-all">{r.project_path || '#' + r.board_id}</dd></div>
          <div><dt className="text-muted-foreground">{t('schedules.source')}</dt><dd className="break-all">{r.script_path || [r.function, r.source].filter(Boolean).join(' · ')}</dd></div>
          {r.script_digest && <div><dt className="text-muted-foreground">SHA256</dt><dd className="break-all font-mono text-xs">{r.script_digest}</dd></div>}
          <div><dt className="text-muted-foreground">{t('schedules.limits')}</dt><dd>{t('schedules.limitsValue',{seconds:r.timeout_seconds,attempts:r.max_attempts})} · {t(r.allow_repair?'schedules.autoRepair':'schedules.noAutoRepair')}</dd></div>
        </dl>
        <div className="space-y-2"><h3 className="font-semibold">{t('schedules.contract')}</h3><ul className="space-y-1 rounded-lg border p-3 text-ui">
          {c?.required_fields?.map(field => <li key={field}>{t('schedules.requireField',{field})}</li>)}
          {c?.true_field && <li>{c.true_field} = true</li>}
          {c?.items_field && <li>{c.items_field} ≥ {c.min_items}</li>}
          {c?.freshness_field && <li>{t('schedules.freshness',{field:c.freshness_field,seconds:c.max_age_seconds ?? 0})}</li>}
          {c?.report_field && <li>{t('schedules.report')}: {c.report_field}</li>}
        </ul></div>
        {r.script !== undefined && <div className="space-y-2"><h3 className="font-semibold">{t('schedules.scriptVersion')}</h3><p className="text-xs text-muted-foreground">{t('schedules.scriptTrust')}</p><pre className="max-h-48 overflow-auto rounded-lg border bg-muted/30 p-3 text-xs">{r.script}</pre></div>}
        {r.test_passed !== undefined && r.test_passed !== null && <p className={r.test_passed?'text-ui':'text-ui text-destructive'}>{t(r.test_passed?'schedules.testPassed':'schedules.testFailed')} {r.test_error}</p>}
        {!!r.test_evidence?.length && <ul className="list-disc pl-5 text-xs">{r.test_evidence.map((e,i)=><li key={i}>{e}</li>)}</ul>}
        <div className="flex flex-wrap justify-end gap-2">
          {!r.approved_at && <Button disabled={action.isPending} onClick={()=>action.mutate('approve')}>{t('schedules.approve')}</Button>}
          {r.approved_at && <Button variant="outline" disabled={action.isPending} onClick={()=>action.mutate('test')}>{action.isPending?t('common.loading'):t('schedules.testRecipe')}</Button>}
          {!!r.repair_run_id && r.test_passed === true && <Button disabled={action.isPending} onClick={()=>action.mutate('apply')}>{t('schedules.applyRepair')}</Button>}
        </div>
      </div>}
    </DialogContent>
  </Dialog>
}

export function RecipeRow({ recipe, onOpen }: {recipe: Recipe; onOpen: () => void}) {
  const { t }=useTranslation()
  return <button type="button" onClick={onOpen} className="flex w-full items-center gap-3 rounded-lg border bg-card p-3 text-left hover:bg-muted/50">
    <span className="min-w-0 flex-1"><span className="block truncate font-medium">{recipe.name} · #{recipe.id}</span><span className="text-xs text-muted-foreground">{t(`schedules.mode_${recipe.kind}`)}{recipe.repair_run_id ? ' · '+t('schedules.repairCandidate')+' #'+recipe.repair_run_id : ''}</span></span>
    <Badge variant={recipe.approved_at?'default':'secondary'}>{t(recipe.approved_at?'schedules.approved':'schedules.notApproved')}</Badge>
  </button>
}
