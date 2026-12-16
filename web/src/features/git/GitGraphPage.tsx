import { useMemo, useState } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { ArrowLeftIcon, GitBranchIcon, GitBranchPlusIcon, RefreshCwIcon, TagIcon } from 'lucide-react'
import { useLocation, useNavigate, useParams } from 'react-router-dom'
import { copyWithToast } from '@/features/agents/copyText'
import { useDesktopApp } from '@/app/desktopApp'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useBoards } from '@/features/boards/useBoards'
import { useTranslation } from '@/i18n/react'
import { layoutGraph, type Commit } from './graph'

interface History {
  commits: Commit[]
  branches: Record<string, string>
  current: string
}
type Action = 'switch' | 'create' | 'rename' | 'delete'
interface Change { action: Action; branch: string; commit: string; current: string }
function useGraphCopy() {
  const { t } = useTranslation()
  return (text: string, element: HTMLElement) => {
    void copyWithToast(text, element, t('common.copied'), t('agents.copyFailed'))
  }
}
const headers = { 'X-Slate-Desktop': 'git-graph' }

export default function GitGraphPage() {
  const { t } = useTranslation()
  const copy = useGraphCopy()
  const { boardId } = useParams()
  const board = useBoards().data?.find(item => item.id === Number(boardId))
  const navigate = useNavigate()
  const location = useLocation()
  const desktop = useDesktopApp()
  const path = window.slateDesktopServer?.graphPath
  const [limit, setLimit] = useState(200)
  const [change, setChange] = useState<Change>()
  const [name, setName] = useState('')
  const url = path + '?board=' + Number(boardId)
  const query = useQuery({
    queryKey: ['desktop-git-graph', boardId, path, limit],
    enabled: desktop && !!path,
    queryFn: async ({ signal }): Promise<History> => {
      const response = await fetch(url + '&limit=' + limit, { method: 'POST', headers, signal })
      if (!response.ok) throw new Error(String(response.status))
      return response.json()
    },
    placeholderData: previous => previous,
    retry: false, gcTime: 0, refetchOnWindowFocus: false,
  })
  const save = useMutation({
    mutationFn: async (request: Change) => {
      const res = await fetch(url + '&action=branch', { method: 'POST', headers, body: JSON.stringify({ ...request, name }) })
      if (!res.ok) throw new Error((await res.text()).trim())
    },
    onSuccess: async () => {
      setChange(undefined)
      await query.refetch()
    },
  })
  const data = query.data
  const [selected, setSelected] = useState('')
  const branch = Object.hasOwn(data?.branches ?? {}, selected) ? selected : data?.current || ''
  function prepare(action: Action, ref = branch, commit = data?.branches[ref]) {
    if (!data || !commit || save.isPending) return
    save.reset()
    setName('')
    setChange({ action, branch: ref, commit, current: data.current })
  }
  const reason = save.error?.message
  const error = reason === 'dirty' || reason === 'invalid' || reason === 'stale' || reason === 'unmerged' ? reason : 'failed'
  const needsName = change?.action === 'create' || change?.action === 'rename'
  return (
    <section className="flex min-h-0 flex-1 flex-col">
      <header className="flex items-center gap-3 px-5 pb-3 pt-2">
        <Button variant="ghost" size="icon-sm" aria-label={t('common.back')}
          onClick={() => location.state?.fromSlate ? navigate(-1) : navigate('/b/' + boardId)}>
          <ArrowLeftIcon />
        </Button>
        <h1 className="min-w-0 flex-1 truncate text-lg font-semibold">Git Graph · {board?.name}</h1>
        <Button variant="ghost" size="icon-sm" aria-label={t('gitGraph.refresh')} disabled={query.isFetching || save.isPending}
          onClick={() => { setChange(undefined); void query.refetch() }}>
          <RefreshCwIcon className={query.isFetching ? 'animate-spin' : ''} />
        </Button>
      </header>
      {data && <div className="flex flex-wrap items-center gap-2 px-5 pb-3 text-sm">
        <GitBranchIcon className="size-4" /><strong className="break-all" onContextMenu={event => {
          if (data.current) { event.preventDefault(); copy(data.current, event.currentTarget) }
        }}>{data.current || 'HEAD'}</strong>
        <select className="native-select h-8 max-w-full border bg-field pl-2" aria-label={t('gitGraph.branch')}
          value={branch} onChange={e => { setSelected(e.target.value); setChange(undefined) }}>
          {!data.current && <option value="">HEAD</option>}
          {Object.keys(data.branches).map(b => <option key={b}>{b}</option>)}
        </select>
        {(['switch', 'create', 'rename', 'delete'] as const).map(action =>
          <Button key={action} size="sm" variant="outline" disabled={!branch || save.isPending || (branch === data.current && (action === 'switch' || action === 'delete'))}
            onClick={() => prepare(action)}>{t(`gitGraph.${action}`)}</Button>)}
        {branch !== data.current && <span className="w-full break-all" onContextMenu={event => { event.preventDefault(); copy(branch, event.currentTarget) }}>{branch}</span>}
      </div>}
      {change && <form className="flex flex-wrap items-center gap-2 border-t bg-muted/50 px-5 py-3 text-sm" onSubmit={e => {
        e.preventDefault()
        if (!save.isPending) save.mutate(change)
      }}>
        <strong className="break-all">{t(`gitGraph.${change.action}`)} · {change.branch} ({change.commit.slice(0,8)})</strong>
        {needsName && <Input required autoFocus className="max-w-xs" value={name} onChange={e => setName(e.target.value)} placeholder={t('gitGraph.branch')} />}
        <Button size="sm" disabled={save.isPending || (needsName && !name.trim())} variant={change.action === 'delete' ? 'destructive' : 'default'}>{t('common.confirm')}</Button>
        <Button type="button" size="sm" variant="ghost" disabled={save.isPending} onClick={() => setChange(undefined)}>{t('common.cancel')}</Button>
        {save.isError && <p className="w-full text-destructive" role="alert">{t(`gitGraph.${error}`)}</p>}
      </form>}
      {data?.commits.length ? <div className="min-h-0 flex-1 overflow-auto border-t dark:bg-[#282c34] dark:text-[#c4c4c4]">
        <Graph commits={data.commits} create={id => prepare('create','',id)} />
        {data.commits.length === limit && limit < 5000 && <Button className="m-3" disabled={query.isFetching} onClick={() => setLimit(limit + 200)}>{t('gitGraph.more')}</Button>}
      </div> : <p className="m-auto p-5 text-sm text-muted-foreground" role="status">
        {!path ? t('gitGraph.error') : query.isPending ? t('common.loading') : query.isSuccess ? t('gitGraph.empty') :
          query.error.message === '422' ? t('gitGraph.missing') : t('gitGraph.error')}
      </p>}
    </section>
  )
}

const colors = ['#0085d9','#d9008f','#00d90a','#d98500','#a300d9','#ff0000','#00d9cc','#e138e8']
const color = (lane: number) => colors[lane % colors.length]
const x = (lane: number) => 18 + lane * 18

function Graph({ commits, create }: { commits: Commit[]; create: (id: string) => void }) {
  const { t } = useTranslation()
  const copy = useGraphCopy()
  const { rows, width } = useMemo(() => layoutGraph(commits), [commits])
  const date = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
  return (
    <table className="w-full border-separate border-spacing-0 text-left text-[13px] whitespace-nowrap">
      <thead className="sticky top-0 z-10 bg-muted dark:bg-[#282c34]">
        <tr className="text-center [&>th]:border-r [&>th]:border-b [&>th]:px-3 [&>th]:py-2 dark:[&>th]:border-white/15">
          <th>{t('gitGraph.graph')}</th><th>{t('gitGraph.description')}</th><th>{t('gitGraph.date')}</th><th>{t('gitGraph.author')}</th><th>Commit</th>
        </tr>
      </thead>
      <tbody>{commits.map((commit, i) => {
        const { lane, incoming, through, outgoing } = rows[i]
        const refs = commit.refs.split(', ').filter(Boolean)
        const head = refs.some(r => r === 'HEAD' || r.startsWith('HEAD -> '))
        const ink = color(lane)
        return <tr className="group hover:bg-foreground/5 [&>td]:p-0" key={commit.id}>
          <td><svg width={width} height="30" fill="none" strokeWidth="2.25" aria-hidden>
            {through.map(n => <path key={n} d={`M${x(n)} 0v30`} stroke={color(n)} />)}
            {incoming && <path d={`M${x(lane)} 0v15`} stroke={ink} />}
            {outgoing.map(n => <path key={n} d={`M${x(lane)} 15C${x(lane)} 26 ${x(n)} 20 ${x(n)} 30`} stroke={through.includes(n) ? ink : color(n)} />)}
            <circle cx={x(lane)} cy="15" r="4.25" stroke={ink} fill={head ? 'var(--background)' : ink} />
          </svg></td>
          <td className="w-full"><div className="flex h-[30px] items-center gap-1 px-1">
            {head && <span className="size-2.5 rounded-full border-2" style={{ borderColor: ink }} />}
            {refs.map(ref => {
              const tag = ref.startsWith('tag: ')
              const Icon = tag ? TagIcon : GitBranchIcon
              const label = ref.replace(/^HEAD -> /, '').replace(/^tag: /, '').replace(/^refs\/(heads|remotes|tags)\//, '')
              return <span key={ref} title={ref} onContextMenu={event => {
                event.preventDefault()
                copy(label, event.currentTarget)
              }} className="inline-flex shrink-0 items-center rounded border border-foreground/25 bg-foreground/5 pr-1.5 text-xs"
                style={ref.startsWith('HEAD') ? { borderColor: ink, fontWeight: 700 } : undefined}>
                <Icon className="mr-1 size-5 p-0.5 text-[#20242a]" style={{ background: ink }} />{label}
              </span>
            })}
            <span className="max-w-[56vw] truncate" title={commit.subject}>{commit.subject}</span>
            <button type="button" className="ml-auto px-2 opacity-0 group-hover:opacity-100 focus:opacity-100" title={t('gitGraph.create')} aria-label={t('gitGraph.create') + ' ' + commit.id.slice(0,8)} onClick={() => create(commit.id)}><GitBranchPlusIcon className="size-4" /></button>
          </div></td>
          <td><span className="px-3">{date.format(commit.timestamp * 1000)}</span></td>
          <td><span className="px-3" title={commit.author}>{commit.author}</span></td>
          <td><button type="button" className="px-3 font-mono hover:underline" title={commit.id}
            aria-label={t('common.copy') + ' ' + commit.id} onClick={event => copy(commit.id, event.currentTarget)}>{commit.id.slice(0,8)}</button></td>
        </tr>
      })}</tbody>
    </table>
  )
}
