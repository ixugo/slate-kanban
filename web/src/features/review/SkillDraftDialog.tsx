import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogFooter, DialogDescription } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { useTranslation } from '@/i18n/react'
import { createSkill, getCardDetail } from '@/lib/api/endpoints'
import { SKILL_BODY_MAX, SKILL_DESCRIPTION_MAX, SKILL_NAME_MAX } from '@/lib/limits'
import type { DispatchMetric } from '@/features/chat/chatApi'

export function SkillDraftDialog({run,onClose}:{run:DispatchMetric;onClose:()=>void}) {
  const {t}=useTranslation()
  const client=useQueryClient()
  const card=useQuery({queryKey:['card',run.card_id],queryFn:({signal})=>getCardDetail(run.card_id,signal)})
  const [name,setName]=useState(`learn-${run.card_id}-${run.phase}`)
  const [description,setDescription]=useState(t('review.skillDefaultDescription'))
  const [body,setBody]=useState(()=>t('review.skillDefaultBody',{phase:run.phase,state:run.state,outcome:run.outcome??'—'}))
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  async function publish(){
    if(busy||!name.match(/^[a-z0-9]+(?:-[a-z0-9]+)*$/)||!description.trim()||!body.trim())return
    setBusy(true);setError('')
    try {await createSkill({name,description,body});await client.invalidateQueries({queryKey:['skills']});onClose()}
    catch(e){setError(e instanceof Error?e.message:t('chat.failed'))}
    finally{setBusy(false)}
  }
  return <Dialog open onOpenChange={v=>!v&&!busy&&onClose()}>
    <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
      <DialogHeader><DialogTitle>{t('review.skillDraft')}</DialogTitle><DialogDescription>{t('review.skillHint')}</DialogDescription></DialogHeader>
      {card.data&&<div className="space-y-2 rounded-xl bg-secondary p-3 text-ui">
        <p className="font-medium">{card.data.key} · {card.data.title}</p>
        <p className="text-xs whitespace-pre-wrap line-clamp-5">{card.data.comments.at(-1)?.body||card.data.description}</p>
        <Button variant="outline" size="sm" type="button" onClick={()=>setBody(old=>old+'\n\n## '+t('review.observedEvidence')+'\n'+(card.data?.comments.at(-1)?.body||'').slice(0,1500))}>{t('review.includeEvidence')}</Button>
      </div>}
      <label className="grid gap-1 text-ui">{t('app.skills.name')}<Input value={name} onChange={e=>setName(e.target.value)} maxLength={SKILL_NAME_MAX}/></label>
      <label className="grid gap-1 text-ui">{t('app.skills.description')}<Input value={description} onChange={e=>setDescription(e.target.value)} maxLength={SKILL_DESCRIPTION_MAX}/></label>
      <label className="grid gap-1 text-ui">{t('app.skills.body')}<Textarea rows={9} value={body} onChange={e=>setBody(e.target.value)} maxLength={SKILL_BODY_MAX}/></label>
      {error&&<p role="alert" className="text-destructive text-xs">{error}</p>}
      <DialogFooter><Button variant="outline" disabled={busy} onClick={onClose}>{t('common.cancel')}</Button><Button disabled={busy||!name.match(/^[a-z0-9]+(?:-[a-z0-9]+)*$/)||!description.trim()||!body.trim()} onClick={()=>void publish()}>{t('review.publishSkill')}</Button></DialogFooter>
    </DialogContent>
  </Dialog>
}
