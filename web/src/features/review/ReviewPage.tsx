import { useState } from 'react'
import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { ClipboardCheckIcon, ExternalLinkIcon, GaugeIcon, ListChecksIcon } from 'lucide-react'
import { useTranslation } from '@/i18n/react'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { useBoards } from '@/features/boards/useBoards'
import { getSnapshot, updateCard, moveCard } from '@/lib/api/endpoints'
import { queryKeys } from '@/lib/queryKeys'
import { useDesktopChat } from '@/lib/useDesktopChat'
import { pendingDraftCount, useDraftSets } from '@/features/chat/draftStore'
import { chatMetrics, type DispatchMetric } from '@/features/chat/chatApi'
import { modelStats, failureRuns } from './metrics'
import { isDeliveryReview } from '@/features/card/deliveryModel'
import { SkillDraftDialog } from './SkillDraftDialog'
import type { CardView, Snapshot } from '@/lib/api/types'
import { AlertDialog, AlertDialogContent, AlertDialogHeader, AlertDialogTitle, AlertDialogDescription, AlertDialogFooter, AlertDialogCancel, AlertDialogAction } from '@/components/ui/alert-dialog'

const reviewNames = new Set(['审查','審查','review','レビュー','검토'])
export function needsReview(card:CardView,snapshot:Snapshot) {
  if (card.pending_acceptance) return !card.done
  if (card.branch?.startsWith('slate/'+card.key.toLowerCase()+'-')&&!card.human_only&&!card.human_gate) return false
  return !card.done && (card.human_only || !!card.human_gate || snapshot.columns.some(c=>c.id===card.column_id&&(c.human_gate||c.workflow_stage==="review")) || reviewNames.has(card.column.toLowerCase()))
}
export default function ReviewPage(){
  const {t}=useTranslation()
  const client=useQueryClient()
  const boards=useBoards()
  const [boardFilter,setBoardFilter]=useState(0)
  const [confirm,setConfirm]=useState<{card:CardView;next?:number}|null>(null)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const sets=useDraftSets()
  const bridge=useDesktopChat()
  const snapshots=useQueries({queries:(boards.data??[]).filter(b=>!boardFilter||boardFilter===b.id).map(b=>({queryKey:queryKeys.board(b.id),queryFn:({signal}:{signal:AbortSignal})=>getSnapshot(b.id,signal),refetchInterval:15000}))})
  const reviewRows=snapshots.flatMap(s=>s.data?s.data.cards.filter(c=>needsReview(c,s.data!)).map(card=>({card,board:s.data!})):[])
  const drafts=(bridge?Object.entries(sets):[]).filter(([,set])=>pendingDraftCount(set)>0&&(!boardFilter||set.boardId===boardFilter))
  const metrics=useQuery({queryKey:['chat-metrics',bridge],queryFn:({signal})=>chatMetrics(bridge!,signal),enabled:!!bridge,refetchInterval:30000})
  const rows=(metrics.data??[]).filter(r=>!boardFilter||r.board_id===boardFilter)
  const completedCards=new Set(snapshots.flatMap(s=>s.data?.cards.filter(c=>c.done).map(c=>`${c.board_id}/${c.id}`)??[]))
  const stats=modelStats(rows,completedCards)
  const failures=failureRuns(rows)
  const [skill,setSkill]=useState<DispatchMetric|null>(null)
  async function approve(){
    if(!confirm||busy)return
    setBusy(true);setError('')
    try {
      if(confirm.next) await moveCard(confirm.card.id,{column_id:confirm.next})
      else await updateCard(confirm.card.id,{human_only:false,version:confirm.card.version})
      void client.invalidateQueries({queryKey:queryKeys.boards})
      await client.invalidateQueries({queryKey:queryKeys.board(confirm.card.board_id)})
      await client.invalidateQueries({queryKey:queryKeys.card(confirm.card.id)})
      setConfirm(null)
    }catch(e){setError(e instanceof Error?e.message:t('chat.failed'))}
    finally {setBusy(false)}
  }
  return <div className="mx-auto w-full max-w-5xl space-y-6 p-5 sm:p-8">
    <header className="flex flex-wrap items-center justify-between gap-3">
      <div><h1 className="text-display font-semibold">{t('review.title')}</h1><p className="text-ui text-muted-foreground">{t('review.subtitle')}</p></div>
      <select className="native-select h-9 border bg-field ps-3" aria-label={t('nav.boards')} value={boardFilter} onChange={e=>setBoardFilter(Number(e.target.value))}>
        <option value={0}>{t('nav.allBoards')}</option>{boards.data?.map(b=><option key={b.id} value={b.id}>{b.name}</option>)}
      </select>
    </header>
    {boards.isError||snapshots.some(s=>s.isError)?<p className="text-destructive text-ui" role="alert">{t('chat.failed')}</p>:null}
    <section className="space-y-3 rounded-2xl bg-card p-5 shadow-card">
      <h2 className="flex items-center gap-2 font-semibold"><ListChecksIcon className="size-4"/>{t('review.pendingDrafts')} · {drafts.reduce((n,[,s])=>n+pendingDraftCount(s),0)}</h2>
      {!drafts.length&&<p className="text-ui text-muted-foreground">{t('review.empty')}</p>}
      {drafts.map(([id,set])=><Link key={id} className="flex items-center justify-between rounded-lg border p-3 hover:bg-secondary text-ui" to={`/chat?drafts=1&board=${set.boardId}&host=${encodeURIComponent(set.host)}${id==='new'?'':'&session='+encodeURIComponent(id)}`}>
        <span className="min-w-0 truncate">{set.drafts.filter(d=>!d.createdId).map(d=>d.title||t('chat.taskTitle')).join(' · ')}</span>
        <Badge variant="outline">{pendingDraftCount(set)}</Badge>
      </Link>)}
    </section>
    <section className="space-y-3 rounded-2xl bg-card p-5 shadow-card">
      <h2 className="flex items-center gap-2 font-semibold"><ClipboardCheckIcon className="size-4"/>{t('review.pendingCards')} · {reviewRows.length}</h2>
      {snapshots.some(s=>s.isPending)&&<p className="text-ui text-muted-foreground">{t('common.loading')}</p>}
      {!reviewRows.length&&!snapshots.some(s=>s.isPending)&&<p className="text-ui text-muted-foreground">{t('review.empty')}</p>}
      {reviewRows.map(({card,board})=>{
        const col=board.columns.find(c=>c.id===card.column_id)
        const delivery=isDeliveryReview(col,board.columns)
        const next=col?.human_gate&&!delivery?col.next_column_id:undefined
        return <div key={card.id} className="flex flex-wrap items-center gap-3 rounded-xl border p-3 text-ui">
          <Link to={`/b/${board.id}?card=${card.id}`} className="min-w-0 flex-1 hover:underline">
            <p className="[overflow-wrap:anywhere] font-medium">{card.title}</p><p className="text-xs text-muted-foreground">{board.name} · {card.key} · {card.column}</p>
          </Link>
          {card.human_only&&<Badge variant="outline">{t('chat.humanOnly')}</Badge>}
          {col?.human_gate&&<Badge variant="outline">{t('chat.humanGate')}</Badge>}
          {card.human_only&&!card.claim_active&&<Button variant="outline" size="sm" onClick={()=>setConfirm({card})}>{t('review.releaseRisk')}</Button>}
          {delivery&&<Button asChild size="sm" variant="outline"><Link to={`/b/${board.id}?card=${card.id}`}>{t('delivery.title')}</Link></Button>}
          {next&&!card.claim_active&&<Button size="sm" disabled={card.human_only} onClick={()=>setConfirm({card,next})}>{t('review.advance')}</Button>}
          <Button asChild variant="ghost" size="icon-sm" aria-label={t('review.openCard')}><Link to={`/b/${board.id}?card=${card.id}`}><ExternalLinkIcon/></Link></Button>
        </div>
      })}
    </section>
    {bridge&&<section className="space-y-3 rounded-2xl bg-card p-5 shadow-card">
      <h2 className="flex items-center gap-2 font-semibold"><GaugeIcon className="size-4"/>{t('review.metrics')}</h2>
      <p className="text-xs text-muted-foreground">{t('review.metricsHint')}</p>
      {metrics.isError&&<p role="alert" className="text-xs text-destructive">{t('chat.failed')}</p>}
      {metrics.isPending&&<p className="text-ui text-muted-foreground">{t('common.loading')}</p>}
      {!stats.length&&!metrics.isPending&&<p className="text-ui text-muted-foreground">{t('review.empty')}</p>}
      {stats.length>0&&<div className="overflow-auto"><table className="w-full text-left text-ui">
        <thead className="text-xs text-muted-foreground"><tr>{['model','attempts','success','delivered','failures','rework','duration'].map(k=><th key={k} className="p-2 font-medium">{t(`review.${k as 'model'|'attempts'|'success'|'delivered'|'failures'|'rework'|'duration'}`)}</th>)}</tr></thead>
        <tbody>{stats.map(s=><tr key={s.host+s.model} className="border-t"><td className="p-2 font-medium">{s.host} · {s.model||t('chat.modelDefault')}</td><td className="p-2">{s.attempts}</td><td className="p-2">{s.successful}/{s.attempts-s.canceled} ({s.attempts===s.canceled?'—':Math.round(s.successful/(s.attempts-s.canceled)*100)+'%'})</td><td className="p-2">{s.delivered}/{s.tasks}</td><td className="p-2">{s.failed}</td><td className="p-2">{s.rework}/{s.reviewAttempts} ({s.reviewAttempts?Math.round(s.rework/s.reviewAttempts*100)+'%':'—'})</td><td className="p-2">{(s.duration/s.attempts/1000).toFixed(1)}s</td></tr>)}</tbody>
      </table></div>}
      <h3 className="font-medium">{t('review.failureLessons')}</h3>
      {failures.slice(0,30).map((r,i)=><div key={i} className="flex flex-wrap items-center gap-2 rounded-lg border p-3 text-ui">
        <Link to={`/b/${r.board_id}?card=${r.card_id}`} className="min-w-0 flex-1 hover:underline">
          #{r.card_id} · {r.host} · {r.phase} · {r.outcome||r.state}<span className="block text-xs text-muted-foreground">{new Date(r.started_at).toLocaleString()}</span>
        </Link><Button size="sm" variant="outline" onClick={()=>setSkill(r)}>{t('review.skillDraft')}</Button>
      </div>)}
    </section>}
    <AlertDialog open={!!confirm} onOpenChange={v=>!v&&!busy&&setConfirm(null)}>
      <AlertDialogContent>
        <AlertDialogHeader><AlertDialogTitle>{confirm?.card.title}</AlertDialogTitle><AlertDialogDescription>{t(confirm?.next?'review.advanceConfirm':'review.releaseConfirm')}</AlertDialogDescription></AlertDialogHeader>
        {error&&<p role="alert" className="text-destructive text-xs">{error}</p>}
        <AlertDialogFooter><AlertDialogCancel disabled={busy}>{t('common.cancel')}</AlertDialogCancel><AlertDialogAction disabled={busy} onClick={e=>{e.preventDefault();void approve()}}>{t('common.confirm')}</AlertDialogAction></AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
    {skill&&<SkillDraftDialog run={skill} onClose={()=>setSkill(null)}/>}
  </div>
}
