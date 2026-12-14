import { PlusIcon, CheckIcon, XIcon } from 'lucide-react'
import { useTranslation } from '@/i18n/react'
import { Button } from '@/components/ui/button'
import { observeTitle, fitTitleHeight } from '@/features/card/titleHeight'
import { Textarea } from '@/components/ui/textarea'
import { CARD_TITLE_MAX } from '@/lib/limits'
import type { Board, Column } from '@/lib/api/types'
import type { TaskDraft, Risk } from './chatDrafts'

interface Props {
  boards: Board[]; columns: Column[]; boardId: number; columnId: number
  setBoard: (id: number)=>void; setColumn: (id: number)=>void
  drafts: TaskDraft[]; update: (id:string, patch: Partial<TaskDraft>)=>void
  add:()=>void; remove:(id:string)=>void; approve:()=>void; busy:boolean; onClose:()=>void
}
export function TaskDraftPanel({boards,columns,boardId,columnId,setBoard,setColumn,drafts,update,add,remove,approve,busy,onClose}:Props) {
  const {t}=useTranslation()
  const selected = drafts.filter(d=>d.selected&&!d.createdId)
  const allowed = selected.length>0 && selected.every(d=>d.title.trim() && d.acceptance.trim()) && boardId>0 && columnId>0
  return <aside className="absolute inset-y-0 right-0 z-10 flex min-h-0 w-80 max-w-full flex-col gap-3 border-l bg-background p-4 shadow-lg lg:static lg:shrink-0 lg:shadow-none">
    <div className="flex items-center justify-between">
      <h2 className="font-semibold">{t('chat.drafts')}</h2>
      <div className="flex gap-1"><Button variant="ghost" size="icon" title={t('chat.addDraft')} aria-label={t('chat.addDraft')} onClick={add} disabled={busy}><PlusIcon/></Button><Button variant="ghost" size="icon" aria-label={t('common.close')} onClick={onClose}><XIcon/></Button></div>
    </div>
    <p className="text-xs text-muted-foreground">{t('chat.draftHint')}</p>
    <label className="grid gap-1 text-xs">{t('nav.boards')}
      <select className="native-select h-8 border bg-field ps-2 text-ui" value={boardId} onChange={e=>setBoard(Number(e.target.value))} disabled={busy}>
        <option value={0}>{t('chat.selectProject')}</option>
        {boards.map(b=><option key={b.id} value={b.id}>{b.name}</option>)}
      </select>
    </label>
    <label className="grid gap-1 text-xs">{t('chat.targetColumn')}
      <select className="native-select h-8 border bg-field ps-2 text-ui" value={columnId} onChange={e=>setColumn(Number(e.target.value))} disabled={busy}>
        <option value={0}>{t('chat.selectColumn')}</option>{columns.map(c=><option key={c.id} value={c.id}>{c.name}</option>)}
      </select>
    </label>
    <div className="min-h-0 flex-1 space-y-3 overflow-y-auto">
      {drafts.map(d=><section key={d.id} className="space-y-2 rounded-xl border bg-card p-3">
        <div className="flex items-center justify-between">
          <label className="flex items-center gap-2 text-ui">
            <input type="checkbox" checked={d.selected} disabled={busy||!!d.createdId} onChange={e=>update(d.id,{selected:e.target.checked})}/>
            {d.createdId ? <><CheckIcon className="size-4"/>{t('chat.created')}</> : t('chat.approveDraft')}
          </label>
          {!d.createdId && <Button variant="ghost" size="icon-xs" aria-label={t('common.delete')} onClick={()=>remove(d.id)} disabled={busy}><XIcon/></Button>}
        </div>
        <Textarea rows={1} ref={observeTitle} onInput={e=>fitTitleHeight(e.currentTarget)} className="min-h-0 resize-none overflow-hidden rounded-2xl [field-sizing:fixed]" aria-label={t('chat.taskTitle')} placeholder={t('chat.taskTitle')} value={d.title} maxLength={CARD_TITLE_MAX} disabled={busy||!!d.createdId} onChange={e=>update(d.id,{title:e.target.value})}/>
        <Textarea aria-label={t('chat.taskDescription')} placeholder={t('chat.taskDescription')} rows={3} value={d.description} disabled={busy||!!d.createdId} onChange={e=>update(d.id,{description:e.target.value})}/>
        <Textarea aria-label={t('chat.acceptance')} placeholder={t('chat.acceptance')} rows={3} value={d.acceptance} disabled={busy||!!d.createdId} onChange={e=>update(d.id,{acceptance:e.target.value})}/>
        <label className="grid gap-1 text-xs">{t('chat.risk')}
          <select className="native-select h-8 border bg-field ps-2 text-ui" value={d.risk} disabled={busy||!!d.createdId} onChange={e=>update(d.id,{risk:e.target.value as Risk})}>
            <option value="low">{t('chat.lowRisk')}</option><option value="medium">{t('chat.mediumRisk')}</option><option value="high">{t('chat.highRisk')}</option>
          </select>
        </label>
      </section>)}
      {drafts.length===0&&<p className="rounded-xl border border-dashed p-4 text-center text-ui text-muted-foreground">{t('chat.noDrafts')}</p>}
    </div>
    <Button disabled={!allowed||busy} onClick={approve}>{t('chat.createApproved',{count:selected.length})}</Button>
  </aside>
}
