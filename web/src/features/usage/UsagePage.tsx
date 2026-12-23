import { useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import { useBoards } from '@/features/boards/useBoards'
import { Button } from '@/components/ui/button'
import { UsageDays, UsageGroups, UsageMetrics } from './UsageViews'
import { useUsage } from './usageApi'

export default function UsagePage() {
  const { t } = useTranslation()
  const [search, setSearch] = useSearchParams()
  const requestedBoard = Number(search.get('board'))
  const boardId = Number.isSafeInteger(requestedBoard) && requestedBoard > 0 ? requestedBoard : 0
  const boards = useBoards()
  const [all, setAll] = useState(false)
  const [range, setRange] = useState<{ from: string; to: string }>()
  const [draftFrom, setDraftFrom] = useState<string>()
  const [draftTo, setDraftTo] = useState<string>()
  const query = useUsage({ board_id: boardId || undefined, ...range, all: all ? 1 : undefined })
  const data = query.data
  const from = draftFrom ?? range?.from ?? data?.from ?? ''
  const to = draftTo ?? range?.to ?? data?.to ?? ''
  const invalidRange = !from || !to || from > to
  const names = new Map((boards.data ?? []).map(board => [board.id, board.name]))
  return <div className="mx-auto w-full max-w-6xl space-y-5 p-5 sm:p-8">
    <header className="flex flex-wrap items-start justify-between gap-3">
      <div><h1 className="text-display font-semibold tracking-tight">{t('usage.title')}</h1><p className="mt-1 text-ui text-muted-foreground">{t('usage.subtitle')}</p></div>
      <Button type="button" variant="outline" onClick={() => void query.refetch()} disabled={query.isFetching}>{t('usage.refresh')}</Button>
    </header>
    <form className="flex flex-wrap items-end gap-3 rounded-2xl border bg-card p-4" onSubmit={event => { event.preventDefault(); if (!invalidRange) { setAll(false); setRange({ from, to }) } }}>
      <label className="flex min-w-36 flex-col gap-1.5 text-xs text-muted-foreground">{t('nav.boards')}
        <select className="native-select h-9 border bg-field ps-3 text-ui text-foreground" value={boardId} onChange={event => {
          const next = new URLSearchParams(search)
          if (Number(event.target.value)) next.set('board', event.target.value); else next.delete('board')
          setSearch(next, { replace: true })
        }}>
          <option value={0}>{t('nav.allBoards')}</option>
          {boardId > 0 && !names.has(boardId) && <option value={boardId}>#{boardId}</option>}
          {boards.data?.map(board => <option key={board.id} value={board.id}>{board.name}</option>)}
        </select>
      </label>
      <label className="flex flex-col gap-1.5 text-xs text-muted-foreground">{t('usage.from')}
        <input type="date" value={from} onChange={e => setDraftFrom(e.target.value)} className="h-9 rounded-lg border bg-field px-2 text-ui text-foreground" />
      </label>
      <label className="flex flex-col gap-1.5 text-xs text-muted-foreground">{t('usage.to')}
        <input type="date" value={to} onChange={e => setDraftTo(e.target.value)} className="h-9 rounded-lg border bg-field px-2 text-ui text-foreground" />
      </label>
      <Button type="submit" className="h-9" disabled={invalidRange}>{t('usage.apply')}</Button>
      <Button type="button" className="h-9" variant="ghost" onClick={() => { setAll(false); setRange(undefined); setDraftFrom(undefined); setDraftTo(undefined) }}>{t('usage.last30')}</Button>
      <Button type="button" className="h-9" variant={all ? 'secondary' : 'ghost'} aria-pressed={all} onClick={() => { setAll(true); setRange(undefined); setDraftFrom(undefined); setDraftTo(undefined) }}>{t('usage.allTime')}</Button>
    </form>
    {query.isPending && <p role="status" className="text-ui text-muted-foreground">{t('common.loading')}</p>}
    {query.isError && <p role="alert" className="text-ui text-destructive">{t('usage.error')}</p>}
    {data && <>
      <p className="text-xs text-muted-foreground">{all ? t('usage.allPeriod', { to: data.to, timezone: data.timezone }) : t('usage.period', { from: data.from, to: data.to, timezone: data.timezone })} · {t('usage.dailyHint')}</p>
      {!data.total.runs ? <section className="rounded-2xl border bg-card p-5 text-ui text-muted-foreground">{t('usage.empty')}</section> : <>
        <section className="space-y-3"><h2 className="font-semibold">{t('usage.overview')}</h2><UsageMetrics usage={data.total} /></section>
        <section className="space-y-3 rounded-2xl border bg-card p-4"><h2 className="font-semibold">{t('usage.daily')}</h2><UsageDays days={data.days} /></section>
        <section className="space-y-3 rounded-2xl border bg-card p-4"><h2 className="font-semibold">{t('usage.breakdown')}</h2><UsageGroups groups={data.groups} boards={names} /></section>
      </>}
    </>}
  </div>
}
