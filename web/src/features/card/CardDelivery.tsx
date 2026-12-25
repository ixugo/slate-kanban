import { useState } from 'react'
import { useMutation,useQueryClient } from '@tanstack/react-query'
import { CodeXmlIcon, CheckCircle2Icon, ClipboardCheckIcon, FileCheckIcon, ImageIcon, TriangleAlertIcon, CornerUpLeftIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip'
import { Badge } from '@/components/ui/badge'
import { Textarea } from '@/components/ui/textarea'
import { Dialog,DialogContent,DialogDescription,DialogHeader,DialogTitle,DialogFooter } from '@/components/ui/dialog'
import { useTranslation } from '@/i18n/react'
import { Markdown,type CardReferenceRenderer } from '@/lib/markdown'
import { request } from '@/lib/api/client'
import { queryKeys } from '@/lib/queryKeys'
import { useErrorToast } from '@/lib/useErrorToast'
import type { CardDetail, Column, BoardEvent } from '@/lib/api/types'
import { compactDeliveryText,deliverySummary,isDeliveryReview,latestDeliveryDecision,type DeliveryField } from './deliveryModel'

const icons={result:CheckCircle2Icon,solution:CodeXmlIcon,evidence:FileCheckIcon,risks:TriangleAlertIcon,preview:ImageIcon}
// 分开展示需求和交付证据，预览只使用本轮成果。
export function CardDelivery({card,columns,events,renderCardReference,onRaw,onReviewed}:{onReviewed?:()=>void;card:CardDetail;columns:readonly Column[];events:readonly BoardEvent[];renderCardReference:CardReferenceRenderer;onRaw?:(id:number)=>void}) {
  const {t}=useTranslation()
  const client=useQueryClient()
  const toastError=useErrorToast()
  const modifier = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘' : 'Ctrl'
  const [decision,setDecision]=useState<'approve'|'return'|null>(null)
  const [reason,setReason]=useState('')
  const [reviewVersion,setReviewVersion]=useState(card.version)
  const summary=deliverySummary(card,events)
  const col=columns.find(c=>c.id===card.column_id)
  const decisionState=latestDeliveryDecision(card.comments,events)
  const approved=card.done && !card.pending_acceptance && (card.delivery_approved ?? decisionState==='approved')
  const manualGate=isDeliveryReview(col,columns) && (card.human_only || card.human_gate || col?.human_gate)
  const review=!card.archived_at && !approved && (card.done || card.pending_acceptance || manualGate)
  const merging=!card.done&&!card.pending_acceptance&&card.branch.startsWith('slate/'+card.key.toLowerCase()+'-')
  const manualMerge=merging&&(card.human_only||card.human_gate||!!col?.human_gate)
  const pendingMerge=review&&merging&&decisionState==='approved_pending_merge'
  const mutate=useMutation({
    mutationFn:()=>request<CardDetail>('/cards/'+card.id+'/delivery-review',{method:'POST',body:{decision,reason,version:reviewVersion}}),
    // 退回可能先触发实时移列，保留提交时原列的下一张。
    onMutate:()=>({advance:onReviewed}),
    onSuccess:async (updated,_,context)=>{
      client.setQueryData(queryKeys.card(card.id),updated)
      setDecision(null)
      context?.advance?.()
      await Promise.all([client.invalidateQueries({queryKey:queryKeys.boards}),client.invalidateQueries({queryKey:queryKeys.board(card.board_id)}),client.invalidateQueries({queryKey:queryKeys.card(card.id)})])
    },
    onError:toastError,
  })
  function open(value:'approve'|'return'){setReviewVersion(card.version);setReason('');setDecision(value)}
  return <section className="space-y-3 rounded-2xl border bg-card p-4" aria-label={t('delivery.title')}>
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="flex items-center gap-2 text-body font-semibold"><ClipboardCheckIcon className="size-5"/>{t('delivery.title')}</h3>
      <div className="flex flex-wrap items-center gap-2">
        {card.target_branch&&<code title={card.base_sha} className="text-xs">{card.target_branch} · {card.base_sha?.slice(0,8)}</code>}
        {merging && <Badge variant="outline">{t('delivery.pendingMerge')}</Badge>}
        {approved && <Badge variant="outline">{t('delivery.accepted')}</Badge>}
        {review&&(!merging||manualMerge)&&<TooltipProvider delayDuration={250}>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button size="sm" variant="outline" data-review-action="return" aria-keyshortcuts="Meta+Shift+Enter Control+Shift+Enter" disabled={Boolean(card.peer_lane)||card.claim_active||mutate.isPending} onClick={()=>open('return')}><CornerUpLeftIcon/>{t('delivery.return')}</Button>
            </TooltipTrigger>
            <TooltipContent>{t('delivery.return')} <kbd>{modifier} + Shift + Enter</kbd></TooltipContent>
          </Tooltip>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button size="sm" data-review-action="approve" aria-keyshortcuts="Meta+Enter Control+Enter" disabled={Boolean(card.peer_lane)||card.claim_active||pendingMerge||manualMerge||mutate.isPending} onClick={()=>open('approve')}><ClipboardCheckIcon/>{t('delivery.reviewAction')}</Button>
            </TooltipTrigger>
            <TooltipContent>{t('delivery.reviewAction')} <kbd>{modifier} + Enter</kbd></TooltipContent>
          </Tooltip>
        </TooltipProvider>}
      </div>
    </div>
    {review&&<p className="text-xs text-muted-foreground">{t(card.peer_lane||card.claim_active?'delivery.claimed':manualMerge?'delivery.manualMergeHint':merging?'delivery.mergeHint':'delivery.reviewHint')}</p>}
    <div className="space-y-1 border-b pb-3">
      <h4 className="text-xs font-semibold text-muted-foreground">{t('delivery.goal')}</h4>
      <Markdown source={compactDeliveryText(card.description||card.title,1000)} renderCardReference={renderCardReference}/>
    </div>
    <div className="grid grid-cols-1 gap-2.5 lg:grid-cols-2">
      {(['result','solution','evidence','risks','preview'] as DeliveryField[]).map(field=>{
        const value=summary[field],Icon=icons[field]
        if (field === 'solution' && !value) return null
        const wide = summary.solution && (field === 'result' || field === 'solution' || field === 'preview')
        return <div key={field} data-delivery-preview={field==='preview'||undefined} className={`${wide ? 'lg:col-span-2' : ''} min-w-0 space-y-2 rounded-xl border bg-muted/20 p-3 [&_img]:max-h-36 [&_img]:object-contain`}>
          <h4 className="flex items-center gap-1.5 text-ui font-semibold"><Icon className="size-4 text-muted-foreground"/>{t(`delivery.${field}`)}</h4>
          {value?<><Markdown
              className={field==='preview'?'flex flex-wrap items-center gap-3 space-y-0 [&>p]:min-w-0 [&>p]:max-w-full [&>p:has(a)]:basis-full':undefined}
              source={value.text}
            />
            <div className="flex flex-wrap gap-2">
              {(value.sources??[value.comment]).map(comment=>onRaw?
                <button key={comment.id} type="button" className="text-xs text-muted-foreground hover:text-foreground hover:underline" onClick={()=>onRaw(comment.id)}>{t('delivery.reportedBy',{author:comment.author,id:comment.id})}</button>:
                <p key={comment.id} className="text-xs text-muted-foreground">{t('delivery.reportedBy',{author:comment.author,id:comment.id})}</p>)}
            </div></>
            :field==='result'&&summary.legacy?<><p className="text-xs text-muted-foreground">{t('delivery.legacy')}</p><Markdown source={compactDeliveryText(summary.legacy.body,400)} /></>:
            <p className="text-ui text-muted-foreground">{t('delivery.missing')}</p>}
        </div>
      })}
    </div>
    <p className="text-xs text-muted-foreground">{t('delivery.reportedHint')}</p>
    {decision&&<Dialog open onOpenChange={v=>{if(!v&&!mutate.isPending)setDecision(null)}}>
      <DialogContent className="sm:max-w-md" onKeyDown={event => {
        if (decision !== 'approve' || event.key !== 'Enter' || event.ctrlKey === event.metaKey ||
            event.altKey || event.shiftKey || event.nativeEvent.isComposing || event.defaultPrevented) return
        event.preventDefault()
        event.stopPropagation()
        if (!event.repeat && !mutate.isPending) mutate.mutate()
      }}>
        <DialogHeader><DialogTitle>{t(decision==='approve'?'delivery.approve':'delivery.return')}</DialogTitle><DialogDescription>{t(decision==='approve'?(merging?'delivery.mergeHint':'delivery.reviewHint'):'delivery.returnHint')}</DialogDescription></DialogHeader>
        <Textarea aria-label={t('delivery.reason')} placeholder={t('delivery.reason')} value={reason} onChange={e=>setReason(e.target.value)} maxLength={1000}/>
        <DialogFooter><Button variant="outline" onClick={()=>setDecision(null)} disabled={mutate.isPending}>{t('common.cancel')}</Button><Button aria-keyshortcuts={decision === 'approve' ? 'Meta+Enter Control+Enter' : undefined} disabled={mutate.isPending||(decision==='return'&&!reason.trim())} onClick={()=>mutate.mutate()}>{t(decision==='approve'?'delivery.approve':'delivery.return')}</Button></DialogFooter>
      </DialogContent>
    </Dialog>}
  </section>
}
