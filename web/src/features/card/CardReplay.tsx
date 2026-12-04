import { useEffect,useMemo,useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { getCardChange } from '@/lib/api/endpoints'
import { queryKeys } from '@/lib/queryKeys'
import { ChevronLeftIcon,ChevronRightIcon,PauseIcon,PlayIcon,SkipBackIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/i18n/react'
import { describeEvent,eventActorLabel } from '@/features/activity/describeEvent'
import { ViewChangeLink } from '@/features/activity/ViewChangeLink'
import { Markdown,type CardReferenceRenderer } from '@/lib/markdown'
import { formatDateTime } from '@/lib/format'
import { useLanguage } from '@/i18n/useLanguage'
import { cn } from '@/lib/utils'
import type { BoardEvent,CardDetail,Engineer } from '@/lib/api/types'
import { buildDeliveryReplay,compactDeliveryText } from './deliveryModel'

export function CardReplay({card,events,engineers,renderCardReference,onRaw,loading,truncated}:{card:CardDetail;events:readonly BoardEvent[];engineers:readonly Engineer[];renderCardReference:CardReferenceRenderer;onRaw:(id:number)=>void;loading?:boolean;truncated?:boolean}) {
  const {t}=useTranslation()
  const {lang}=useLanguage()
  const firstChange=events.filter(e=>e.type==='card.updated'&&typeof e.payload.description_change_id==='number').sort((a,b)=>a.id-b.id)[0]
  const changeId=Number(firstChange?.payload.description_change_id??0)
  const original=useQuery({queryKey:queryKeys.cardChange(card.id,changeId),queryFn:({signal})=>getCardChange(card.id,changeId,signal),enabled:changeId>0&&!truncated,staleTime:Infinity})
  const steps=useMemo(()=>{
    const result=buildDeliveryReplay(card,events)
    if(original.data) result[0]={...result[0],text:compactDeliveryText(original.data.old_value||card.title)}
    return result
  },[card,events,original.data])
  const [position,setPosition]=useState(0)
  const [playing,setPlaying]=useState(false)
  const index=Math.min(position,steps.length-1)
  const current=steps[index]
  useEffect(()=>{
    if(!playing)return
    if(index>=steps.length-1){setPlaying(false);return}
    const timer=window.setTimeout(()=>setPosition(i=>i+1),3500)
    return ()=>clearTimeout(timer)
  },[playing,index,steps.length])
  const label=(step:typeof current)=>step.event?describeEvent(step.event,t,engineers).text:t(`delivery.step_${step.kind}`)
  const actor=current.event?eventActorLabel(current.event,engineers,t):current.comment?.author??card.created_by
  const eventDetail=current.event?describeEvent(current.event,t,engineers):null
  function select(i:number){setPlaying(false);setPosition(i)}
  return <section className="space-y-3">
    <div className="flex items-center justify-between gap-2"><h3 className="font-semibold">{t('delivery.replay')}</h3><span className="text-xs tabular-nums text-muted-foreground">{index+1} / {steps.length}</span></div>
    <p className="text-xs text-muted-foreground">{t('delivery.replayHint')}</p>
    {loading&&<p className="text-xs text-muted-foreground">{t('common.loading')}</p>}
    {truncated&&<p className="text-xs text-muted-foreground">{t('delivery.truncated')}</p>}
    <div className="space-y-3 rounded-xl border bg-card p-3">
      <div className="flex items-center gap-2"><Button size="icon-sm" variant="ghost" aria-label={t('delivery.restart')} onClick={()=>select(0)}><SkipBackIcon/></Button>
        <Button size="icon-sm" variant="ghost" aria-label={t('delivery.previous')} disabled={index===0} onClick={()=>select(index-1)}><ChevronLeftIcon/></Button>
        <Button size="icon-sm" aria-label={t(playing?'delivery.pause':'delivery.play')} disabled={steps.length<2} onClick={()=>{if(!playing&&index===steps.length-1)setPosition(0);setPlaying(v=>!v)}}>{playing?<PauseIcon/>:<PlayIcon/>}</Button>
        <Button size="icon-sm" variant="ghost" aria-label={t('delivery.next')} disabled={index===steps.length-1} onClick={()=>select(index+1)}><ChevronRightIcon/></Button>
        <input className="min-w-0 flex-1 accent-primary" type="range" min={0} max={Math.max(0,steps.length-1)} step={1} value={index} aria-label={t('delivery.progress')} disabled={steps.length<2} onChange={e=>select(Number(e.target.value))}/>
      </div>
      <div className="space-y-2 border-t pt-3">
        <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground"><span>{actor}</span><time>{formatDateTime(current.at,lang)}</time></div>
        <h4 className="text-body font-semibold">{label(current)}</h4>
        {current.text&&<Markdown source={current.text} renderCardReference={renderCardReference}/>}
        {eventDetail?.detail&&<p className="text-xs text-muted-foreground">{eventDetail.detail}</p>}
        {eventDetail?.descriptionChangeId!==undefined&&<ViewChangeLink cardId={card.id} changeId={eventDetail.descriptionChangeId}/>}
        {current.comment&&<Button variant="link" size="sm" className="h-auto p-0 text-xs" onClick={()=>onRaw(current.comment!.id)}>{t('delivery.originalComment',{id:current.comment.id})}</Button>}
      </div>
    </div>
    <ol className="space-y-1">
      {steps.map((step,i)=><li key={step.id}><button type="button" onClick={()=>select(i)} aria-current={index===i?'step':undefined} className={cn('flex w-full items-start gap-2 rounded-lg px-2 py-2 text-left text-ui hover:bg-secondary',i===index&&'bg-card border shadow-sm')}>
        <span className={cn('mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-secondary text-xs text-muted-foreground',i===index&&'bg-primary text-primary-foreground')}>{i+1}</span>
        <span className="min-w-0 flex-1"><span className="block font-medium">{label(step)}</span><span className="block truncate text-xs text-muted-foreground">{step.text||formatDateTime(step.at,lang)}</span></span>
      </button></li>)}
    </ol>
  </section>
}
