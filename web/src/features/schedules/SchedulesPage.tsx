import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { CalendarClockIcon, ClockIcon, CheckCircle2Icon, AlertCircleIcon, FolderIcon, Trash2Icon } from 'lucide-react'
import { request } from '@/lib/api/client'
import { useTranslation } from '@/i18n/react'
import { Badge } from '@/components/ui/badge'
import { Switch } from '@/components/ui/switch'
import { Button } from '@/components/ui/button'
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from '@/components/ui/alert-dialog'
import { useErrorToast } from '@/lib/useErrorToast'
import { useBoards } from '@/features/boards/useBoards'
import { Link } from 'react-router-dom'
import { describeSchedule, formatScheduleDate, type ScheduleTiming } from './scheduleFormat'

type Task = ScheduleTiming & {
  id: number; name: string; board_id: number; title: string; description: string; enabled: boolean
  next_run: string; last_run?: string; fired_at?: string; last_error: string; updated_by: string
}
type Run = { id: number; schedule_id: number; schedule_name?: string; timezone?: string; ran_at: string; card_id: number; error: string }
type ScheduleAction = { kind: 'toggle'; id: number; enabled: boolean } | { kind: 'delete'; id: number }

export default function SchedulesPage() {
  const { t, i18n } = useTranslation()
  const lang = i18n.language
  const client = useQueryClient()
  const toastError = useErrorToast()
  const [deleting, setDeleting] = useState<Task | null>(null)
  const { data: boards = [] } = useBoards()
  const tasks = useQuery({ queryKey: ['schedules'], queryFn: ({ signal }) => request<Task[]>('/schedules', { signal }), refetchInterval: 30000 })
  const runs = useQuery({ queryKey: ['schedule-runs'], queryFn: ({ signal }) => request<Run[]>('/schedule-runs', { signal }), refetchInterval: 30000 })

  const action = useMutation({
    mutationFn: async (input: ScheduleAction) => {
      if (input.kind === 'toggle') {
        const task = await request<Task>('/schedules/' + input.id + '/enabled', { method: 'PATCH', body: { enabled: input.enabled } })
        return { kind: 'toggle' as const, task }
      }
      await request('/schedules/' + input.id, { method: 'DELETE' })
      return { kind: 'delete' as const, id: input.id }
    },
    onSuccess: async result => {
      if (result.kind === 'toggle') {
        client.setQueryData<Task[]>(['schedules'], old => old?.map(task => task.id === result.task.id ? result.task : task))
      } else {
        setDeleting(null)
        client.setQueryData<Task[]>(['schedules'], old => old?.filter(task => task.id !== result.id))
      }
      await Promise.all([
        client.invalidateQueries({ queryKey: ['schedules'] }),
        client.invalidateQueries({ queryKey: ['schedule-runs'] }),
      ])
    },
    onError: toastError,
  })

  return <div className="flex-1 overflow-auto px-5 py-6 sm:px-8">
    <div className="mx-auto max-w-4xl space-y-6">
      <header className="space-y-2">
        <h1 className="text-title font-semibold">{t('nav.schedules')}</h1>
        <p className="text-ui text-muted-foreground">{t('schedules.hint')}</p>
      </header>
      {(tasks.isPending || runs.isPending) && <p className="text-ui text-muted-foreground">{t('common.loading')}</p>}
      {(tasks.isError || runs.isError) && <p role="alert" className="text-destructive">{t('schedules.failed')}</p>}
      {tasks.data?.length === 0 && <div className="rounded-xl border border-dashed py-12 text-center text-muted-foreground">
        <CalendarClockIcon className="mx-auto mb-3 size-8" aria-hidden />
        {t('schedules.empty')}
      </div>}
      {!!tasks.data?.length && <div className="divide-y overflow-hidden rounded-xl border bg-card">
        {tasks.data?.map(task => {
          const board = boards.find(b => b.id === task.board_id)
          const expired = !task.enabled && !!task.run_at && (!!task.fired_at || Date.parse(task.run_at) <= Date.now())
          return <article key={task.id} className="flex flex-wrap items-start gap-3 p-4 sm:flex-nowrap sm:p-5">
            <div className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-secondary text-muted-foreground">
              <CalendarClockIcon className="size-5" aria-hidden />
            </div>
            <div className="min-w-0 flex-1 space-y-2">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <h2 className="font-semibold">{task.name}</h2>
                <Badge variant={task.enabled ? 'default' : 'secondary'}>{task.fired_at ? t('schedules.fired') : task.enabled ? t('schedules.enabled') : t('schedules.disabled')}</Badge>
              </div>
              <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                <span className="text-body font-medium">{describeSchedule(task, lang, t)}</span>
                <span className="text-xs text-muted-foreground">{task.timezone}</span>
              </div>
              <p className="text-ui">{task.title}</p>
              {task.description && <p className="whitespace-pre-wrap break-words text-ui text-muted-foreground">{task.description}</p>}
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-xs text-muted-foreground">
                <Link to={'/b/' + task.board_id} className="flex items-center gap-1 hover:text-foreground hover:underline">
                  <FolderIcon className="size-3.5" />{board?.name ?? t('schedules.project') + ' #' + task.board_id}
                </Link>
                <span>{t('schedules.by')}: {task.updated_by}</span>
              </div>
              {task.last_error && <p role="alert" className="text-ui text-destructive">{task.last_error}</p>}
            </div>
            <div className="ml-[3.25rem] flex w-[calc(100%-3.25rem)] shrink-0 flex-wrap items-start gap-x-6 gap-y-3 sm:ml-0 sm:block sm:w-44 sm:space-y-3">
              <div className="flex items-center gap-3 sm:justify-end">
                <Switch checked={task.enabled} disabled={action.isPending || expired}
                  aria-label={t('schedules.toggle', { name: task.name })}
                  title={expired ? t('errors.ErrScheduleExpired') : t(task.enabled ? 'schedules.pause' : 'schedules.resume')}
                  onCheckedChange={enabled => action.mutate({ kind: 'toggle', id: task.id, enabled })} />
                <Button variant="ghost" size="icon-sm" disabled={action.isPending}
                  className="text-muted-foreground hover:text-destructive"
                  aria-label={t('schedules.deleteNamed', { name: task.name })} title={t('schedules.deleteNamed', { name: task.name })}
                  onClick={() => setDeleting(task)}><Trash2Icon aria-hidden /></Button>
              </div>
              <dl className="flex flex-wrap gap-x-6 gap-y-2 text-xs sm:block sm:space-y-3">
                <div><dt className="text-muted-foreground">{t('schedules.next')}</dt><dd className="mt-1 font-medium tabular-nums">{formatScheduleDate(task.next_run, lang, task.timezone)}</dd></div>
                <div><dt className="text-muted-foreground">{t('schedules.last')}</dt><dd className="mt-1 tabular-nums">{formatScheduleDate(task.last_run, lang, task.timezone)}</dd></div>
              </dl>
            </div>
          </article>
        })}
      </div>}
      <section className="space-y-3">
        <h2 className="text-body font-semibold">{t('schedules.runs')}</h2>
        {runs.data?.length === 0 && <div className="rounded-xl border border-dashed p-6 text-center text-sm text-muted-foreground">
          <ClockIcon className="mx-auto mb-2 size-5" aria-hidden />{t('schedules.noRuns')}
        </div>}
        {runs.data?.map(run => {
          const task = tasks.data?.find(t => t.id === run.schedule_id)
          return <div key={run.id} className="flex items-start gap-3 rounded-lg border p-3 text-ui">
            {run.error ? <AlertCircleIcon className="mt-0.5 size-4 text-destructive" /> : <CheckCircle2Icon className="mt-0.5 size-4 text-muted-foreground" />}
            <div className="flex-1"><p className="font-medium">{run.schedule_name || task?.name || '#' + run.schedule_id}</p><p className={run.error ? 'text-destructive' : 'text-muted-foreground'}>{run.error || t('schedules.runSuccess', { id: run.card_id })}</p></div>
            <span className="text-xs tabular-nums text-muted-foreground">{formatScheduleDate(run.ran_at, lang, run.timezone || task?.timezone)}</span>
          </div>
        })}
      </section>
    </div>
    <AlertDialog open={deleting !== null} onOpenChange={open => { if (!open && !action.isPending) setDeleting(null) }}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t('schedules.deleteTitle')}</AlertDialogTitle>
          <AlertDialogDescription>{t('schedules.deleteBody', { name: deleting?.name ?? '' })}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={action.isPending}>{t('common.cancel')}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" disabled={action.isPending} onClick={event => {
            event.preventDefault()
            if (deleting) action.mutate({ kind: 'delete', id: deleting.id })
          }}>{action.isPending ? t('common.deleting') : t('common.delete')}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  </div>
}
