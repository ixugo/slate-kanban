import { useEffect, useMemo, useRef, useState } from 'react'
import { useMutation, useInfiniteQuery } from '@tanstack/react-query'
import { ChevronUpIcon, ChevronDownIcon, XIcon, GitBranchIcon, RefreshCwIcon, TagIcon } from 'lucide-react'
import { ContextMenu } from 'radix-ui'
import { windowTitlebar } from '@/app/windowDrag'
import { useLocation, useNavigate, useParams } from 'react-router-dom'
import { copyWithToast } from '@/features/agents/copyText'
import { useDesktopApp } from '@/app/desktopApp'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useBoards } from '@/features/boards/useBoards'
import { useTranslation } from '@/i18n/react'
import { edgePath, laneX, layoutGraph, type Commit } from './graph'

interface History {
  commits: Commit[]
  branches: Record<string, string>
  current: string
}
type Action = 'switch' | 'create' | 'rename' | 'delete'
interface Change { action: Action; branch: string; commit: string; current: string }
function useGraphCopy() {
  const { t } = useTranslation()
  return (text: string, element: HTMLElement, silent = false) => {
    void copyWithToast(text, element, silent ? null : t('common.copied'), t('agents.copyFailed'))
  }
}
const headers = { 'X-Slate-Desktop': 'git-graph' }

const batch = 200
const maxHistory = 5000
const date = new Intl.DateTimeFormat('sv-SE', {
  year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit',
})
const refLabel = (ref: string) => ref.replace(/^HEAD -> /, '').replace(/^tag: /, '').replace(/^refs\/(heads|remotes|tags)\//, '')

function searchPattern(keyword: string) {
  return keyword ? new RegExp('(' + keyword.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + ')', 'iu') : null
}

function highlight(value: string, pattern: RegExp | null) {
  if (!pattern || !pattern.test(value)) return value
  return value.split(pattern).map((part, i) => i % 2
    ? <mark className="rounded-sm bg-yellow-300 text-black" key={i}>{part}</mark> : part)
}

export default function GitGraphPage() {
  const { t } = useTranslation()
  const { boardId } = useParams()
  const board = useBoards().data?.find(item => item.id === Number(boardId))
  const navigate = useNavigate()
  const location = useLocation()
  const desktop = useDesktopApp()
  const path = window.slateDesktopServer?.graphPath
  const [search, setSearch] = useState<string>()
  const keyword = search?.trim() ?? ''
  const [cursor, setCursor] = useState(0)
  const [shown, setShown] = useState(batch)
  const input = useRef<HTMLInputElement>(null)
  const bottom = useRef<HTMLDivElement>(null)
  const viewport = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const keydown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || document.querySelector('[role="dialog"][data-state="open"]')) return
      if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 'f') {
        event.preventDefault()
        setSearch(previous => previous ?? '')
        input.current?.select()
      } else if (event.key === 'Escape' && input.current && !document.querySelector('[role="menu"][data-state="open"]')) {
        event.preventDefault()
        setSearch(undefined)
        setCursor(0)
      }
    }
    window.addEventListener('keydown', keydown)
    return () => window.removeEventListener('keydown', keydown)
  }, [])
  const [change, setChange] = useState<Change>()
  const [name, setName] = useState('')
  const url = path + '?board=' + Number(boardId)
  // Git returns a complete date-ordered prefix each time. Keep the last
  // successful prefix visible while the next one loads, including on error.
  const query = useInfiniteQuery({
    initialPageParam: batch,
    maxPages: 1,
    getNextPageParam: (last: History, _, limit) => last.commits.length === limit && limit < maxHistory
      ? keyword ? maxHistory : limit + batch
      : undefined,
    queryKey: ['desktop-git-graph', boardId, path],
    enabled: desktop && !!path,
    queryFn: async ({ signal, pageParam: limit }): Promise<History> => {
      const response = await fetch(url + '&limit=' + limit, { method: 'POST', headers, signal })
      if (!response.ok) throw new Error(String(response.status))
      return response.json()
    },
    retry: false, gcTime: 0, refetchOnWindowFocus: false,
  })
  const save = useMutation({
    mutationFn: async (request: Change) => {
      const res = await fetch(url + '&action=branch', { method: 'POST', headers, body: JSON.stringify({ ...request, name: request.action === 'switch' ? '' : name }) })
      if (!res.ok) throw new Error((await res.text()).trim())
    },
    onSuccess: async () => {
      setChange(undefined)
      await query.refetch()
    },
  })
  const data = query.data?.pages[0]
  const { hasNextPage, isFetching, isFetchNextPageError, fetchNextPage } = query
  const canLoad = hasNextPage && !isFetching && !isFetchNextPageError && !save.isPending
  const count = data?.commits.length ?? 0
  // A find reads older history once, without adding thousands of DOM rows on every keystroke.
  useEffect(() => {
    if (!keyword || !canLoad) return
    const timer = setTimeout(() => void fetchNextPage({ cancelRefetch: false }), 220)
    return () => clearTimeout(timer)
  }, [keyword, canLoad, fetchNextPage])
  const pattern = useMemo(() => searchPattern(keyword), [keyword])
  const matches = useMemo(() => {
    const result: number[] = []
    if (pattern) data?.commits.forEach((commit, index) => {
      if ([commit.subject, commit.author, commit.id, date.format(commit.timestamp * 1000),
        ...commit.refs.split(', ').map(refLabel)].some(text => pattern.test(text))) result.push(index)
    })
    return result
  }, [data, pattern])
  const position = matches.length ? cursor % matches.length : 0
  const active = matches[position]
  if (active !== undefined && active >= shown) setShown((Math.floor(active / batch) + 1) * batch)
  const visible = useMemo(() => data && count > shown ? {...data, commits: data.commits.slice(0, shown)} : data, [data, count, shown])
  useEffect(() => {
    if (active !== undefined) viewport.current?.querySelectorAll('tbody tr')[active]?.scrollIntoView?.({ block: 'center' })
  }, [active, keyword])
  useEffect(() => {
    const sentinel = bottom.current
    if (!sentinel || !viewport.current || typeof IntersectionObserver === 'undefined') return
    const observer = new IntersectionObserver(entries => {
      if (!entries.some(entry => entry.isIntersecting)) return
      if (count > shown) setShown(shown + batch)
      else if (canLoad) void fetchNextPage({ cancelRefetch: false })
    }, {root: viewport.current, rootMargin: '0px 0px 120px'})
    observer.observe(sentinel)
    return () => observer.disconnect()
  }, [canLoad, count, shown, fetchNextPage])
  function step(direction: number) {
    if (matches.length) setCursor((position + direction + matches.length) % matches.length)
  }
  function prepare(action: Action, branch: string, commit: string) {
    if (!data || save.isPending) return
    if (action !== 'create' && data.branches[branch] !== commit) return
    if ((action === 'switch' || action === 'delete') && data.current === branch) return
    save.reset()
    const request = { action, branch, commit, current: data.current }
    setName(action === 'rename' ? branch : '')
    if (action === 'switch') {
      setChange(undefined)
      save.mutate(request)
    } else {
      setChange(request)
    }
  }
  const reason = save.error?.message
  const error = reason === 'dirty' || reason === 'invalid' || reason === 'stale' || reason === 'unmerged' ? reason : 'failed'
  const needsName = change?.action === 'create' || change?.action === 'rename'
  return (
    <section className="flex min-h-0 min-w-0 flex-1 flex-col bg-background dark:bg-[#282c34]">
      <header {...windowTitlebar} className="graph-toolbar flex shrink-0 flex-wrap items-start gap-3 px-4 pt-4 pb-3 sm:px-6">
        <div className="flex min-h-9 min-w-0 max-w-full items-center gap-2.5">
          <h1 className="max-w-[16rem] truncate text-title font-semibold tracking-tight">{board?.name}</h1>
          <Button variant="ghost" size="icon-sm" className="shrink-0 bg-secondary text-foreground" aria-label={t('common.back')}
            title={t('common.close')} onClick={() => location.state?.fromSlate ? navigate(-1) : navigate('/b/' + boardId)}>
            <XIcon />
          </Button>
        </div>
        <div className="ml-auto flex min-h-9 min-w-0 items-center gap-3">
        {search !== undefined && <div className="flex min-w-0 items-center gap-1" role="search">
          <Input autoFocus ref={input} type="text" className="h-8 w-56 min-w-0" value={search}
            placeholder={t('gitGraph.find')} aria-label={t('gitGraph.find')}
            onChange={event => { setSearch(event.target.value); setCursor(0) }}
            onKeyDown={event => {
              if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
                event.preventDefault()
                step(event.shiftKey ? -1 : 1)
              }
            }} />
          <span className="px-1 text-xs whitespace-nowrap tabular-nums" aria-live="polite">{matches.length ? position + 1 : 0} / {matches.length}</span>
          <Button size="icon-sm" variant="ghost" aria-label={t('gitGraph.previous')} disabled={!matches.length} onClick={() => step(-1)}><ChevronUpIcon /></Button>
          <Button size="icon-sm" variant="ghost" aria-label={t('gitGraph.next')} disabled={!matches.length} onClick={() => step(1)}><ChevronDownIcon /></Button>
          <Button size="icon-sm" variant="ghost" aria-label={t('common.close')} onClick={() => { setSearch(undefined); setCursor(0) }}><XIcon /></Button>
        </div>}
        <Button variant="ghost" size="icon-sm" aria-label={t('gitGraph.refresh')} disabled={query.isFetching || save.isPending}
          onClick={() => { setChange(undefined); save.reset(); void query.refetch() }}>
          <RefreshCwIcon className={query.isFetching ? 'animate-spin' : ''} />
        </Button>
        </div>
      </header>
      {change && <form className="flex flex-wrap items-center gap-2 border-t bg-muted/50 px-5 py-3 text-sm" onSubmit={e => {
        e.preventDefault()
        if (!save.isPending) save.mutate(change)
      }}>
        <strong className="break-all">{t(`gitGraph.${change.action}`)} · {change.branch} ({change.commit.slice(0,8)})</strong>
        {needsName && <Input required autoFocus className="max-w-xs" value={name} onChange={e => setName(e.target.value)} placeholder={t('gitGraph.branch')} />}
        <Button size="sm" disabled={save.isPending || (needsName && !name.trim())} variant={change.action === 'delete' ? 'destructive' : 'default'}>{t('common.confirm')}</Button>
        <Button type="button" size="sm" variant="ghost" disabled={save.isPending} onClick={() => { setChange(undefined); save.reset() }}>{t('common.cancel')}</Button>
      </form>}
      {save.isError && <p className="px-5 py-2 text-sm text-destructive" role="alert">{t(`gitGraph.${error}`)}</p>}
      {visible?.commits.length ? <div ref={viewport} className="min-h-0 flex-1 [container-type:inline-size] overflow-y-auto overflow-x-hidden border-t dark:bg-[#282c34] dark:text-[#c4c4c4]">
        <Graph data={visible} pattern={pattern} active={active} prepare={prepare} busy={save.isPending} />
        <div ref={bottom} className="min-h-px text-center text-sm text-muted-foreground">
          {isFetchNextPageError ? <Button variant="ghost" onClick={() => void fetchNextPage()}>{t('common.retry')}</Button>
            : query.isFetchingNextPage && <p role="status" className="p-2">{t('common.loading')}</p>}
        </div>
      </div> : <p className="m-auto p-5 text-sm text-muted-foreground" role="status">
        {!path ? t('gitGraph.error') : query.isPending ? t('common.loading') : query.isSuccess ? t('gitGraph.empty') :
          query.error.message === '422' ? t('gitGraph.missing') : t('gitGraph.error')}
      </p>}
    </section>
  )
}

const colors = ['#0085d9','#d9008f','#00d90a','#d98500','#a300d9','#ff0000','#00d9cc','#e138e8']
const color = (lane: number) => colors[lane % colors.length]

type MenuTarget = { commit: string; element: HTMLElement; label?: string; local: boolean }
const menuItem = 'cursor-default rounded-lg px-2.5 py-2 outline-none data-highlighted:bg-accent data-disabled:opacity-40'

function Graph({ data, prepare, busy, pattern, active }: {
  pattern: RegExp | null
  active?: number
  data: History
  prepare: (action: Action, branch: string, commit: string) => void
  busy: boolean
}) {
  const { t } = useTranslation()
  const copy = useGraphCopy()
  const { commits } = data
  const { rows, width } = useMemo(() => layoutGraph(commits), [commits])
  const [target, setTarget] = useState<MenuTarget>()
  return (
    <ContextMenu.Root modal={false}>
      <table className="w-full table-fixed border-separate border-spacing-0 text-left text-[13px]">
        <colgroup>
          <col style={{ width: `min(14cqw, ${width}px)` }} />
          <col />
          <col className="w-[clamp(128px,17cqw,172px)]" />
          <col className="w-[clamp(56px,11cqw,150px)]" />
          <col className="w-20" />
        </colgroup>
        <thead className="sticky top-0 z-10 bg-background dark:bg-[#282c34]">
          <tr className="text-center [&>th]:border-r [&>th]:border-b [&>th]:px-1 [&>th]:py-2 dark:[&>th]:border-white/15">
            <th>{t('gitGraph.graph')}</th><th>{t('gitGraph.description')}</th><th>{t('gitGraph.date')}</th><th>{t('gitGraph.author')}</th><th>Commit</th>
          </tr>
        </thead>
        <ContextMenu.Trigger asChild>
          <tbody onContextMenu={event => {
            const el = event.target as Element
            const row = el.closest<HTMLElement>('tr')
            if (!row?.dataset.commit) return
            const badge = el.closest<HTMLElement>('[data-ref]')
            setTarget({ commit: row.dataset.commit, element: badge ?? row,
              label: badge?.dataset.ref, local: badge?.dataset.local === 'true' })
          }}>
            {commits.map((commit, i) => {
              const { lane, above, below } = rows[i]
              const refs = commit.refs.split(', ').filter(Boolean)
              const head = refs.some(r => r === 'HEAD' || r.startsWith('HEAD -> '))
              const ink = color(lane)
              return <tr data-commit={commit.id} aria-current={i === active || undefined} className="aria-current:bg-yellow-400/10 hover:bg-foreground/5 [&>td]:p-0" key={commit.id}>
                <td className="relative [--graph-bg:var(--background)] dark:[--graph-bg:#282c34]">
                  <svg className="absolute inset-0 size-full overflow-hidden" viewBox={`0 0 ${width} 24`} preserveAspectRatio="none" fill="none" strokeWidth="1.8" aria-hidden>
                    {above.map((edge, index) => <path key={'a'+index} d={edgePath(edge, true)} stroke={color(edge.color)} vectorEffect="non-scaling-stroke" />)}
                    {below.map((edge, index) => <path key={'b'+index} d={edgePath(edge, false)} stroke={color(edge.color)} vectorEffect="non-scaling-stroke" />)}
                  </svg>
                  <span className="absolute top-1/2 size-[7px] -translate-x-1/2 -translate-y-1/2 rounded-full border-2"
                    style={{ left: laneX(lane) / width * 100 + '%', borderColor: ink, background: head ? 'var(--graph-bg)' : ink }} />
                </td>
                <td><div className="flex min-h-[24px] flex-wrap items-center gap-1 px-1 py-0.5">
                  {refs.map(ref => {
                    const tag = ref.startsWith('tag: ')
                    const Icon = tag ? TagIcon : GitBranchIcon
                    const label = refLabel(ref)
                    const local = /^(HEAD -> )?refs\/heads\//.test(ref)
                    const canSwitch = local && label !== data.current && !busy
                    const switchBranch = () => { if (canSwitch) prepare('switch', label, commit.id) }
                    return <button type="button" key={ref} title={ref} data-ref={label} data-local={local}
                      onDoubleClick={switchBranch} onKeyDown={e => { if (e.key === 'Enter') switchBranch() }}
                      className="inline-flex max-w-full select-none items-center rounded border border-foreground/25 bg-foreground/5 pr-1.5 text-left text-xs hover:bg-foreground/10"
                      style={ref.startsWith('HEAD') ? { borderColor: ink, fontWeight: 700 } : undefined}>
                      <Icon className="mr-1 size-4 shrink-0 rounded-l p-0.5 text-[#20242a]" style={{ background: ink }} />
                      <span className="min-w-0 break-all">{highlight(label, pattern)}</span>
                    </button>
                  })}
                  <span className={`min-w-0 flex-[1_1_5rem] ${i === active ? 'break-words' : 'truncate'}`} title={commit.subject}>{highlight(commit.subject, pattern)}</span>
                </div></td>
                <td className="text-center text-xs tabular-nums whitespace-nowrap">{highlight(date.format(commit.timestamp * 1000), pattern)}</td>
                <td><span className={`block px-1 text-center ${i === active ? 'break-all' : 'truncate'}`} title={commit.author}>{highlight(commit.author, pattern)}</span></td>
                <td className="text-center"><button type="button" className="break-all font-mono hover:underline" title={commit.id}
                  aria-label={t('common.copy') + ' ' + commit.id} onClick={event => copy(commit.id, event.currentTarget)}>{highlight(pattern?.test(commit.id) && !pattern.test(commit.id.slice(0,8)) ? commit.id : commit.id.slice(0,8), pattern)}</button></td>
              </tr>
            })}
          </tbody>
        </ContextMenu.Trigger>
      </table>
      {target && <ContextMenu.Portal>
        <ContextMenu.Content collisionPadding={8} className="z-50 min-w-40 rounded-xl material-panel p-1 text-ui text-popover-foreground">
          {target.label ? <>
            {target.local && <>
              <ContextMenu.Item className={menuItem} disabled={busy} onSelect={() => prepare('rename', target.label!, target.commit)}>{t('gitGraph.rename')}</ContextMenu.Item>
              <ContextMenu.Item className={menuItem + ' text-destructive'} disabled={busy || target.label === data.current}
                onSelect={() => prepare('delete', target.label!, target.commit)}>{t('gitGraph.delete')}</ContextMenu.Item>
              <ContextMenu.Separator className="my-1 h-px bg-border" />
            </>}
            <ContextMenu.Item className={menuItem} onSelect={() => copy(target.label!, target.element, target.local || target.element.title.startsWith('refs/remotes/'))}>
              {target.local || target.element.title.startsWith('refs/remotes/') ? t('gitGraph.copyBranch') : t('common.copy')}
            </ContextMenu.Item>
          </> : <ContextMenu.Item className={menuItem} disabled={busy} onSelect={() => prepare('create', '', target.commit)}>
            {t('gitGraph.create')}
          </ContextMenu.Item>}
        </ContextMenu.Content>
      </ContextMenu.Portal>}
    </ContextMenu.Root>
  )
}
